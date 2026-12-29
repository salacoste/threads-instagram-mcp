package intel

import (
	"context"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/clock"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
	"github.com/salacoste/threads-instagram-mcp/internal/store"
)

type staticResolver struct {
	addrs map[string][]netip.Addr
}

func (r staticResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if ips, ok := r.addrs[strings.ToLower(host)]; ok {
		return ips, nil
	}
	return nil, errors.New("no such host")
}

type mockVaultReader struct {
	items   map[string][]byte
	queried []string
}

func (m *mockVaultReader) Get(_ context.Context, name string) ([]byte, error) {
	m.queried = append(m.queried, name)
	v, ok := m.items[name]
	if !ok {
		return nil, secrets.ErrNotFound
	}
	cp := make([]byte, len(v))
	copy(cp, v)
	return cp, nil
}

func TestNewHTTPBYOKProvider_FailClosedValidation(t *testing.T) {
	cases := []struct {
		name     string
		cfg      BYOKConfig
		wantCode errs.Code
	}{
		{
			name: "disabled fail-closed",
			cfg: BYOKConfig{
				Enabled:    false,
				Ack:        true,
				BaseURL:    "https://enrich.example.com",
				AllowHosts: []string{"enrich.example.com"},
				Mode:       "local",
			},
			wantCode: errs.CodePolicyViolation,
		},
		{
			name: "missing ack fail-closed",
			cfg: BYOKConfig{
				Enabled:    true,
				Ack:        false,
				BaseURL:    "https://enrich.example.com",
				AllowHosts: []string{"enrich.example.com"},
				Mode:       "local",
			},
			wantCode: errs.CodePolicyViolation,
		},
		{
			name: "empty allowlist fail-closed",
			cfg: BYOKConfig{
				Enabled:    true,
				Ack:        true,
				BaseURL:    "https://enrich.example.com",
				AllowHosts: nil,
				Mode:       "local",
			},
			wantCode: errs.CodePolicyViolation,
		},
		{
			name: "host not in allowlist fail-closed",
			cfg: BYOKConfig{
				Enabled:    true,
				Ack:        true,
				BaseURL:    "https://evil.example.com",
				AllowHosts: []string{"enrich.example.com"},
				Mode:       "local",
			},
			wantCode: errs.CodeURLBlocked,
		},
		{
			name: "remote mode loopback rejected",
			cfg: BYOKConfig{
				Enabled:       true,
				Ack:           true,
				BaseURL:       "http://127.0.0.1:8080",
				AllowHosts:    []string{"127.0.0.1"},
				AllowLoopback: true,
				Mode:          "remote",
			},
			wantCode: errs.CodePolicyViolation,
		},
		{
			name: "http rejected for non-loopback even when allow_loopback is true",
			cfg: BYOKConfig{
				Enabled:       true,
				Ack:           true,
				BaseURL:       "http://enrich.example.com",
				AllowHosts:    []string{"enrich.example.com"},
				AllowLoopback: true,
				Mode:          "local",
			},
			wantCode: errs.CodeURLBlocked,
		},
		{
			name: "embedded URL credentials rejected",
			cfg: BYOKConfig{
				Enabled:    true,
				Ack:        true,
				BaseURL:    "https://user:pass@enrich.example.com",
				AllowHosts: []string{"enrich.example.com"},
				Mode:       "local",
			},
			wantCode: errs.CodeURLBlocked,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, err := NewHTTPBYOKProvider(tc.cfg, nil)
			if err == nil {
				t.Fatalf("expected error, got provider %+v", p)
			}
			de, ok := errs.As(err)
			if !ok {
				t.Fatalf("expected domain error, got %T: %v", err, err)
			}
			if de.Code != tc.wantCode {
				t.Fatalf("error code = %q, want %q (err=%v)", de.Code, tc.wantCode, err)
			}
		})
	}
}

func TestHTTPBYOKProvider_BlocksRedirect302(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://other.example.com/v1/profile/lookup", http.StatusFound)
	}))
	defer srv.Close()

	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}

	p, err := NewHTTPBYOKProvider(BYOKConfig{
		Enabled:       true,
		Ack:           true,
		BaseURL:       srv.URL,
		AllowHosts:    []string{u.Hostname()},
		AllowLoopback: true,
		Mode:          "local",
	}, nil)
	if err != nil {
		t.Fatalf("NewHTTPBYOKProvider: %v", err)
	}

	_, err = p.LookupProfile(context.Background(), "default", PlatformInstagram, "creator_one")
	if err == nil {
		t.Fatal("expected 302 redirect to fail closed, got nil")
	}
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodeURLBlocked {
		t.Fatalf("expected CodeURLBlocked for 302 redirect, got %v", err)
	}
}

func TestHTTPBYOKProvider_BlocksMetadataAndPrivateIPs(t *testing.T) {
	targets := []struct {
		name string
		host string
		ip   string
	}{
		{"aws_metadata_169_254_169_254", "meta-rebind.example.com", "169.254.169.254"},
		{"rfc1918_10_0_0_1", "private-rebind.example.com", "10.0.0.1"},
	}

	for _, tc := range targets {
		t.Run(tc.name, func(t *testing.T) {
			res := staticResolver{
				addrs: map[string][]netip.Addr{
					tc.host: {netip.MustParseAddr(tc.ip)},
				},
			}
			p, err := NewHTTPBYOKProvider(BYOKConfig{
				Enabled:    true,
				Ack:        true,
				BaseURL:    "https://" + tc.host,
				AllowHosts: []string{tc.host},
				Mode:       "remote",
			}, nil, WithBYOKNetguardOptions(netguard.WithResolver(res)))
			if err != nil {
				t.Fatalf("NewHTTPBYOKProvider: %v", err)
			}

			_, err = p.LookupProfile(context.Background(), "default", PlatformInstagram, "creator_one")
			if err == nil {
				t.Fatalf("expected %s (%s) to be blocked", tc.host, tc.ip)
			}
			de, ok := errs.As(err)
			if !ok || de.Code != errs.CodeURLBlocked {
				t.Fatalf("expected CodeURLBlocked, got %v", err)
			}
		})
	}
}

func TestHTTPBYOKProvider_RejectsResponseOver2MiB(t *testing.T) {
	oversized := strings.Repeat("a", int(BYOKMaxResponseBytes)+1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"biography":"` + oversized + `"}`))
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	p, err := NewHTTPBYOKProvider(BYOKConfig{
		Enabled:       true,
		Ack:           true,
		BaseURL:       srv.URL,
		AllowHosts:    []string{u.Hostname()},
		AllowLoopback: true,
		Mode:          "local",
	}, nil)
	if err != nil {
		t.Fatalf("NewHTTPBYOKProvider: %v", err)
	}

	_, err = p.LookupProfile(context.Background(), "default", PlatformInstagram, "creator_one")
	if err == nil {
		t.Fatal("expected >2 MiB response to be rejected")
	}
	de, ok := errs.As(err)
	if !ok || de.Code != errs.CodeURLBlocked {
		t.Fatalf("expected CodeURLBlocked for oversized body, got %v", err)
	}
}

func TestHTTPBYOKProvider_SanitizesCapsAndTagsResponses(t *testing.T) {
	var gotAuth string
	longBio := "<script>alert(1)</script><b>Hello</b> " + strings.Repeat("b", BYOKMaxBioBytes+300)
	longCaption := "<style>body{}</style><p>Caption &lt;img src=x&gt;</p> " + strings.Repeat("c", BYOKMaxCaptionBytes+500)
	likes := 120
	comments := 15

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/profile/lookup":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"platform":        "instagram",
				"handle":          "@Creator_One",
				"external_id":     "ext_42",
				"name":            "<b>Creator One</b>",
				"biography":       longBio,
				"website":         "https://example.com",
				"followers_count": 12500,
				"follows_count":   300,
				"media_count":     88,
				"verified":        true,
				"captured_at":     "2026-12-29T12:00:00Z",
			})
		case "/v1/posts/recent":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"platform": "instagram",
				"handle":   "creator_one",
				"posts": []map[string]any{
					{
						"id":              "post_1",
						"platform":        "instagram",
						"author_username": "<i>creator_one</i>",
						"media_type":      "REELS",
						"caption":         longCaption,
						"permalink":       "https://example.com/p/1",
						"timestamp":       "2026-12-28T10:00:00Z",
						"like_count":      likes,
						"comments_count":  comments,
					},
				},
				"next_cursor": "cur_next_1",
			})
		case "/v1/topic/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"platform": "threads",
				"query":    "creator economy",
				"posts": []map[string]any{
					{
						"id":              "th_1",
						"platform":        "threads",
						"author_username": "author_a",
						"caption":         "<div>Rising <b>topic</b></div>",
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	u, _ := url.Parse(srv.URL)
	keyProv := func(_ context.Context, principalID string) (string, error) {
		if principalID != "agency_1" {
			return "", errors.New("unexpected principal")
		}
		return "EXAMPLE_BYOK_KEY_TEST_001", nil
	}
	p, err := NewHTTPBYOKProvider(BYOKConfig{
		Enabled:       true,
		Ack:           true,
		BaseURL:       srv.URL,
		AllowHosts:    []string{u.Hostname()},
		AllowLoopback: true,
		Mode:          "local",
	}, keyProv)
	if err != nil {
		t.Fatalf("NewHTTPBYOKProvider: %v", err)
	}

	// 1. Profile lookup
	prof, err := p.LookupProfile(context.Background(), "agency_1", PlatformInstagram, "@Creator_One")
	if err != nil {
		t.Fatalf("LookupProfile: %v", err)
	}
	if gotAuth != "Bearer EXAMPLE_BYOK_KEY_TEST_001" {
		t.Fatalf("Authorization header = %q", gotAuth)
	}
	if prof.Source != SourceBYOKEnrichment || prof.Untrusted.Source != SourceBYOKEnrichment || !prof.Untrusted.Untrusted {
		t.Fatalf("profile missing byok_enrichment untrusted tags: %+v", prof)
	}
	if prof.ComplianceNotice != BYOKComplianceNotice {
		t.Fatalf("missing compliance_notice: %q", prof.ComplianceNotice)
	}
	if strings.Contains(prof.Untrusted.Biography, "<script>") || strings.Contains(prof.Untrusted.Biography, "<b>") {
		t.Fatalf("HTML not stripped from biography: %q", prof.Untrusted.Biography)
	}
	if len(prof.Untrusted.Biography) > BYOKMaxBioBytes {
		t.Fatalf("biography length %d exceeds cap %d", len(prof.Untrusted.Biography), BYOKMaxBioBytes)
	}
	if prof.Untrusted.Name != "Creator One" {
		t.Fatalf("name = %q, want %q", prof.Untrusted.Name, "Creator One")
	}

	// 2. Recent posts
	page, err := p.ListRecentPosts(context.Background(), "agency_1", PlatformInstagram, "creator_one", 10, "")
	if err != nil {
		t.Fatalf("ListRecentPosts: %v", err)
	}
	if page.Source != SourceBYOKEnrichment || page.ComplianceNotice != BYOKComplianceNotice {
		t.Fatalf("posts page missing source/compliance_notice: %+v", page)
	}
	if len(page.Posts) != 1 {
		t.Fatalf("posts len = %d, want 1", len(page.Posts))
	}
	post := page.Posts[0]
	if post.Source != SourceBYOKEnrichment || post.Untrusted.Source != SourceBYOKEnrichment || !post.Untrusted.Untrusted {
		t.Fatalf("post missing untrusted tags: %+v", post)
	}
	if strings.Contains(post.Untrusted.Caption, "<style>") || strings.Contains(post.Untrusted.Caption, "<p>") || strings.Contains(post.Untrusted.Caption, "<img") {
		t.Fatalf("HTML not stripped from caption: %q", post.Untrusted.Caption)
	}
	if len(post.Untrusted.Caption) > BYOKMaxCaptionBytes {
		t.Fatalf("caption length %d exceeds cap %d", len(post.Untrusted.Caption), BYOKMaxCaptionBytes)
	}
	if post.Untrusted.AuthorUsername != "creator_one" {
		t.Fatalf("author_username = %q, want creator_one", post.Untrusted.AuthorUsername)
	}

	// 3. Topic search
	topic, err := p.SearchTopic(context.Background(), "agency_1", PlatformThreads, "creator economy", 5, "")
	if err != nil {
		t.Fatalf("SearchTopic: %v", err)
	}
	if topic.Source != SourceBYOKEnrichment || topic.ComplianceNotice != BYOKComplianceNotice {
		t.Fatalf("topic page missing source/compliance_notice")
	}
	if len(topic.Posts) != 1 || topic.Posts[0].Untrusted.Caption != "Rising topic" {
		t.Fatalf("unexpected topic posts: %+v", topic.Posts)
	}
}

func TestBYOKFirewall_MetaVaultKeysUnreachable(t *testing.T) {
	// 1. Structural AST test: internal/intel/byok_http.go MUST NEVER import internal/meta,
	// internal/accounts, or internal/secrets.
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	byokFile := filepath.Join(filepath.Dir(thisFile), "byok_http.go")
	fset := token.NewFileSet()
	astFile, err := parser.ParseFile(fset, byokFile, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse %s: %v", byokFile, err)
	}
	forbidden := []string{
		"/internal/meta",
		"/internal/accounts",
		"/internal/secrets",
	}
	for _, imp := range astFile.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		for _, bad := range forbidden {
			if strings.Contains(path, bad) {
				t.Fatalf("Meta-Credential Firewall violation: byok_http.go imports forbidden package %q", path)
			}
		}
	}

	// 2. Runtime test: NewVaultBYOKKeyProvider ONLY queries vault:intel.byok.<principal>,
	// even when Meta tokens exist in the vault.
	mv := &mockVaultReader{
		items: map[string][]byte{
			"meta.ad_library_token": []byte("EXAMPLE_META_ADLIB_SECRET"),
			"account.acc_1.token":   []byte("EXAMPLE_META_OAUTH_SECRET"),
			"intel.byok.tenant_a":   []byte("EXAMPLE_BYOK_KEY_TENANT_A"),
		},
	}
	kp := NewVaultBYOKKeyProvider(mv)

	key, err := kp(context.Background(), "tenant_a")
	if err != nil {
		t.Fatalf("kp(tenant_a): %v", err)
	}
	if key != "EXAMPLE_BYOK_KEY_TENANT_A" {
		t.Fatalf("key = %q, want EXAMPLE_BYOK_KEY_TENANT_A", key)
	}
	if len(mv.queried) != 1 || mv.queried[0] != "intel.byok.tenant_a" {
		t.Fatalf("queried vault keys = %v, want [intel.byok.tenant_a]", mv.queried)
	}

	// Missing BYOK key for another principal fails closed without touching Meta keys.
	_, err = kp(context.Background(), "tenant_b")
	if err == nil {
		t.Fatal("expected missing key error for tenant_b")
	}
	for _, q := range mv.queried {
		if !strings.HasPrefix(q, VaultKeyBYOKPrefix) {
			t.Fatalf("BYOK key provider touched non-BYOK vault key %q", q)
		}
	}
}

func TestStore_InsertBYOKSnapshot_TagsSourceBYOKEnrichment(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "byok_snap.db")
	db, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	if err := store.Migrate(ctx, db); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}

	st := NewStore(db, WithClock(clock.Real{}))
	wl, err := st.AddWatchlist(ctx, Watchlist{
		PrincipalID:    "default",
		AccountID:      "acc_ig_1",
		Platform:       PlatformInstagram,
		TargetUsername: "rival_creator",
	})
	if err != nil {
		t.Fatalf("AddWatchlist: %v", err)
	}

	likes := 50
	snap, err := st.InsertBYOKSnapshot(ctx, "default", wl.ID, &EnrichedProfile{
		Platform:       PlatformInstagram,
		Handle:         "rival_creator",
		FollowersCount: 9000,
		FollowsCount:   120,
		MediaCount:     44,
		Source:         SourceBYOKEnrichment,
		Untrusted: EnrichedProfileUntrusted{
			Untrusted: true,
			Source:    SourceBYOKEnrichment,
			Name:      "Rival Creator",
			Biography: "Clean bio",
		},
	}, []EnrichedPost{
		{
			ID:        "p1",
			Platform:  PlatformInstagram,
			MediaType: "REELS",
			LikeCount: &likes,
			Source:    SourceBYOKEnrichment,
			Untrusted: EnrichedPostUntrusted{
				Untrusted: true,
				Source:    SourceBYOKEnrichment,
				Caption:   "Sample post",
			},
		},
	})
	if err != nil {
		t.Fatalf("InsertBYOKSnapshot: %v", err)
	}
	if snap.ID == "" || snap.FollowersCount != 9000 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	// Verify stored JSON explicitly tags source = "byok_enrichment".
	var metricsRaw, profileRaw string
	if err := db.SQL().QueryRowContext(ctx,
		`SELECT metrics_json, profile_text_json FROM competitor_snapshots WHERE id = ?`,
		snap.ID,
	).Scan(&metricsRaw, &profileRaw); err != nil {
		t.Fatalf("query snapshot: %v", err)
	}
	if !strings.Contains(metricsRaw, `"source":"byok_enrichment"`) {
		t.Fatalf("metrics_json missing source=byok_enrichment: %s", metricsRaw)
	}
	if !strings.Contains(profileRaw, `"source":"byok_enrichment"`) {
		t.Fatalf("profile_text_json missing source=byok_enrichment: %s", profileRaw)
	}
}
