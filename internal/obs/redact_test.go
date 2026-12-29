package obs_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/obs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
)

type testStringer struct {
	text string
}

func (s testStringer) String() string { return s.text }

func decodeSingleLogLine(t *testing.T, buf *bytes.Buffer) map[string]any {
	t.Helper()
	raw := strings.TrimSpace(buf.String())
	var rec map[string]any
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		t.Fatalf("failed to unmarshal log line %q: %v", raw, err)
	}
	return rec
}

// T-03-02-1
// FR-011 AC1
func TestRedactHandler_DenyListKeys(t *testing.T) {
	deniedKeys := []string{
		"token",
		"access_token",
		"refresh_token",
		"client_secret",
		"app_secret",
		"appsecret_proof",
		"secret",
		"password",
		"authorization",
		"code",
		"approval_code",
		"kek",
		"dek",
		"hmac_key",
		"pepper",
		// Mixed-case variants
		"Authorization",
		"Access_Token",
		"CLIENT_SECRET",
		"Token",
	}

	for _, key := range deniedKeys {
		t.Run("key/"+key, func(t *testing.T) {
			var buf bytes.Buffer
			reg := obs.NewSecretRegistry()
			h := obs.NewRedactingHandler(slog.NewJSONHandler(&buf, nil), reg)
			logger := slog.New(h)

			secretVal := "sensitive-value-for-" + key
			logger.Info("event", slog.String(key, secretVal), slog.String("safe_key", "keep-me"))

			if strings.Contains(buf.String(), secretVal) {
				t.Errorf("log output leaked value for key %q: %s", key, buf.String())
			}
			rec := decodeSingleLogLine(t, &buf)
			if rec[key] != obs.RedactedValue {
				t.Errorf("rec[%q] = %v, want %q", key, rec[key], obs.RedactedValue)
			}
			if rec["safe_key"] != "keep-me" {
				t.Errorf("rec[safe_key] = %v, want keep-me", rec["safe_key"])
			}
		})
	}

	t.Run("nested_group_and_with", func(t *testing.T) {
		var buf bytes.Buffer
		reg := obs.NewSecretRegistry()
		h := obs.NewRedactingHandler(slog.NewJSONHandler(&buf, nil), reg)
		logger := slog.New(h).
			With(slog.String("Authorization", "Bearer top-secret")).
			WithGroup("meta").
			With(slog.String("client_secret", "cs-val"))

		logger.Info("nested",
			slog.Group("auth",
				slog.String("access_token", "nested-tok"),
				slog.String("account_id", "acc_1"),
			),
			slog.String("status", "ok"),
		)

		out := buf.String()
		for _, leaked := range []string{"Bearer top-secret", "cs-val", "nested-tok"} {
			if strings.Contains(out, leaked) {
				t.Errorf("log output leaked %q: %s", leaked, out)
			}
		}

		rec := decodeSingleLogLine(t, &buf)
		if rec["Authorization"] != obs.RedactedValue {
			t.Errorf("Authorization = %v, want %q", rec["Authorization"], obs.RedactedValue)
		}
		meta, ok := rec["meta"].(map[string]any)
		if !ok {
			t.Fatalf("meta group missing or wrong type: %T (%v)", rec["meta"], rec["meta"])
		}
		if meta["client_secret"] != obs.RedactedValue {
			t.Errorf("meta.client_secret = %v, want %q", meta["client_secret"], obs.RedactedValue)
		}
		if meta["status"] != "ok" {
			t.Errorf("meta.status = %v, want ok", meta["status"])
		}
		auth, ok := meta["auth"].(map[string]any)
		if !ok {
			t.Fatalf("meta.auth group missing or wrong type: %T (%v)", meta["auth"], meta["auth"])
		}
		if auth["access_token"] != obs.RedactedValue {
			t.Errorf("meta.auth.access_token = %v, want %q", auth["access_token"], obs.RedactedValue)
		}
		if auth["account_id"] != "acc_1" {
			t.Errorf("meta.auth.account_id = %v, want acc_1", auth["account_id"])
		}
	})
}

// T-03-02-2
// FR-011 AC1
func TestRedactHandler_RegisteredValues(t *testing.T) {
	markers := testkit.MarkerSecrets()
	reg := obs.NewSecretRegistry()
	reg.Register("") // must be ignored
	for _, m := range markers.All() {
		reg.Register(m)
	}
	if len(reg.Values()) != len(markers.All()) {
		t.Fatalf("registry has %d values, want %d", len(reg.Values()), len(markers.All()))
	}

	cases := []struct {
		name string
		log  func(l *slog.Logger)
	}{
		{
			name: "message",
			log: func(l *slog.Logger) {
				l.Info("upstream rejected token " + markers.MetaToken + " for app " + markers.AppSecret)
			},
		},
		{
			name: "string_attr",
			log: func(l *slog.Logger) {
				l.Info("request failed", slog.String("detail", "using "+markers.MetaTokenB+" and "+markers.MCPToken))
			},
		},
		{
			name: "error_attr",
			log: func(l *slog.Logger) {
				l.Error("api call", slog.Any("err", fmt.Errorf("call failed: %s (hmac=%s)", markers.MetaToken, markers.HMACKey)))
			},
		},
		{
			name: "stringer_attr",
			log: func(l *slog.Logger) {
				l.Info("confirm", slog.Any("payload", testStringer{text: "approval=" + markers.ApprovalCode + " pepper=" + markers.Pepper}))
			},
		},
		{
			name: "nested_group_attr",
			log: func(l *slog.Logger) {
				l.Info("nested", slog.Group("ctx", slog.String("raw", "val="+markers.MetaToken)))
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			h := obs.NewRedactingHandler(slog.NewJSONHandler(&buf, nil), reg)
			tc.log(slog.New(h))

			testkit.ScanForMarkers(t, tc.name, buf.Bytes())
			if !strings.Contains(buf.String(), obs.RedactedValue) {
				t.Errorf("%s: expected %q in output: %s", tc.name, obs.RedactedValue, buf.String())
			}
		})
	}
}

// T-03-02-3
// FR-011 AC1
func TestRedactHandler_URLQuerySecrets(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		forbidden []string
		wantKeep  []string
	}{
		{
			name:      "access_token_single_param",
			input:     "https://graph.threads.net/me?access_token=live_tok_987654",
			forbidden: []string{"live_tok_987654"},
			wantKeep:  []string{"https://graph.threads.net/me?access_token=[REDACTED]"},
		},
		{
			name:      "client_secret_and_code_multi_param",
			input:     "https://graph.threads.net/oauth/access_token?client_id=app123&client_secret=cs_secret_99&code=oauth_code_77&grant_type=authorization_code",
			forbidden: []string{"cs_secret_99", "oauth_code_77"},
			wantKeep:  []string{"client_id=app123", "client_secret=[REDACTED]", "code=[REDACTED]", "grant_type=authorization_code"},
		},
		{
			name:      "url_with_fragment_and_benign_code_suffix",
			input:     "GET https://example.com/cb?error_code=500&code=abc123#done",
			forbidden: []string{"abc123"},
			wantKeep:  []string{"error_code=500", "code=[REDACTED]#done"},
		},
		{
			name:      "appsecret_proof_query_param",
			input:     "https://graph.facebook.com/v22.0/me?fields=id&appsecret_proof=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			forbidden: []string{"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"},
			wantKeep:  []string{"fields=id", "appsecret_proof=[REDACTED]"},
		},
		{
			name:      "appsecret_proof_first_param_uppercase",
			input:     "https://graph.instagram.com/v22.0/me?APPSECRET_PROOF=deadbeefcafebabe&limit=10",
			forbidden: []string{"deadbeefcafebabe"},
			wantKeep:  []string{"APPSECRET_PROOF=[REDACTED]", "limit=10"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			// Empty registry proves URL scrubbing works independently of SecretRegistry.
			h := obs.NewRedactingHandler(slog.NewJSONHandler(&buf, nil), obs.NewSecretRegistry())
			logger := slog.New(h)

			logger.Info(tc.input,
				slog.String("url", tc.input),
				slog.Any("err", fmt.Errorf("fetch %s failed", tc.input)),
			)

			rec := decodeSingleLogLine(t, &buf)
			for _, field := range []string{"msg", "url", "err"} {
				val, _ := rec[field].(string)
				for _, bad := range tc.forbidden {
					if strings.Contains(val, bad) {
						t.Errorf("field %q leaked %q: %s", field, bad, val)
					}
				}
				for _, keep := range tc.wantKeep {
					if !strings.Contains(val, keep) {
						t.Errorf("field %q = %q, want substring %q", field, val, keep)
					}
				}
			}
		})
	}
}
