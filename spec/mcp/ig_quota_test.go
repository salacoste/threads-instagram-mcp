package mcp_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/mcpserver"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func publishMetafakeIGImage(t *testing.T, ts *testServer, imageURL string) {
	t.Helper()
	rt := ts.mf.RoundTripper()
	base := "https://graph.facebook.com/v22.0/" + metafake.IGUnifiedAccountID
	form := url.Values{"image_url": {imageURL}}

	req, err := http.NewRequest(http.MethodPost, base+"/media", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("new media request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+metafake.IGUnifiedToken)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := rt.RoundTrip(req)
	if err != nil {
		t.Fatalf("create media: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var cr struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&cr); err != nil {
		t.Fatalf("decode create media: %v", err)
	}
	if resp.StatusCode != http.StatusOK || cr.ID == "" {
		t.Fatalf("create media failed: status=%d id=%q", resp.StatusCode, cr.ID)
	}

	ts.mf.Clock().Advance(61 * time.Second)
	pubForm := url.Values{"creation_id": {cr.ID}}
	pubReq, err := http.NewRequest(http.MethodPost, base+"/media_publish", strings.NewReader(pubForm.Encode()))
	if err != nil {
		t.Fatalf("new publish request: %v", err)
	}
	pubReq.Header.Set("Authorization", "Bearer "+metafake.IGUnifiedToken)
	pubReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	pubResp, err := rt.RoundTrip(pubReq)
	if err != nil {
		t.Fatalf("publish media: %v", err)
	}
	defer func() { _ = pubResp.Body.Close() }()
	if pubResp.StatusCode != http.StatusOK {
		t.Fatalf("publish media status = %d, want 200", pubResp.StatusCode)
	}
}

// T-16-05-7
// FR-113 AC1
func TestMCP_Both_IgGetQuota_Golden(t *testing.T) {
	want50 := loadJSONGolden(t, "testdata/ig_get_quota/limit50.golden.json")
	want100 := loadJSONGolden(t, "testdata/ig_get_quota/limit100.golden.json")

	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			t.Run("limit50", func(t *testing.T) {
				ts := newServer(t,
					withWave2(),
					withMetafakeSeed("ig-limit-50"),
					withToolsets("ops", "ig.read"),
				)
				seedIGAccountDirect(t, ts,
					metafake.IGUnifiedAccountID,
					metafake.IGUnifiedUsername,
					domain.AuthUnified,
					metafake.IGUnifiedToken,
					[]string{"instagram_basic", "instagram_content_publish"},
				)
				for i := 0; i < 3; i++ {
					publishMetafakeIGImage(t, ts, fmt.Sprintf("https://cdn.example.com/q50_%d.jpg", i))
				}

				c := connect(t, ts, era, tpStdio)
				res := c.call("ig_get_quota", map[string]any{})
				if res.IsError {
					t.Fatalf("ig_get_quota returned isError: %+v", res.StructuredContent)
				}
				got := normalize(t, res.StructuredContent)
				if !reflect.DeepEqual(got, want50) {
					gb, _ := json.MarshalIndent(got, "", "  ")
					wb, _ := json.MarshalIndent(want50, "", "  ")
					t.Errorf("limit50 differs from golden\n--- got ---\n%s\n--- want ---\n%s", gb, wb)
				}
			})

			t.Run("limit100", func(t *testing.T) {
				ts := newServer(t,
					withWave2(),
					withMetafakeSeed("ig-limit-100"),
					withToolsets("ops", "ig.read"),
				)
				seedIGAccountDirect(t, ts,
					metafake.IGUnifiedAccountID,
					metafake.IGUnifiedUsername,
					domain.AuthUnified,
					metafake.IGUnifiedToken,
					[]string{"instagram_basic", "instagram_content_publish"},
				)

				c := connect(t, ts, era, tpStdio)
				res := c.call("ig_get_quota", map[string]any{})
				if res.IsError {
					t.Fatalf("ig_get_quota returned isError: %+v", res.StructuredContent)
				}
				got := normalize(t, res.StructuredContent)
				if !reflect.DeepEqual(got, want100) {
					gb, _ := json.MarshalIndent(got, "", "  ")
					wb, _ := json.MarshalIndent(want100, "", "  ")
					t.Errorf("limit100 differs from golden\n--- got ---\n%s\n--- want ---\n%s", gb, wb)
				}
			})
		})
	}
}

// T-16-05-8
// FR-113 AC1
func TestMCP_Both_QuotaResource_IGAccount(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("one-account"),
				withToolsets("ops", "threads.read", "ig.read"),
			)
			thAcct := ts.seedAccount("local", metafake.OneAccountID, metafake.OneAccountHandle, metafake.OneAccountToken, testkit.T0.Add(60*24*time.Hour), allThreadsScopes())

			ts.mf.Seed("ig-limit-50")
			igAcct := seedIGAccountDirect(t, ts,
				metafake.IGUnifiedAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				[]string{"instagram_basic", "instagram_content_publish"},
			)
			for i := 0; i < 3; i++ {
				publishMetafakeIGImage(t, ts, fmt.Sprintf("https://cdn.example.com/res_%d.jpg", i))
			}

			c := connect(t, ts, era, tpStdio)

			// 1. IG quota tool vs threads-instagram-mcp://quota/{ig-account} resource.
			igRes := c.call("ig_get_quota", map[string]any{"account": igAcct.Handle})
			if igRes.IsError {
				t.Fatalf("ig_get_quota isError: %+v", igRes.StructuredContent)
			}

			for _, uri := range []string{
				mcpserver.QuotaResourceURI + "/" + igAcct.ID,
				mcpserver.QuotaResourceURI + "/" + igAcct.Handle,
			} {
				readRes, err := c.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{URI: uri})
				if err != nil || len(readRes.Contents) != 1 {
					t.Fatalf("ReadResource(%s): err=%v res=%+v", uri, err, readRes)
				}
				var fromRes any
				if err := json.Unmarshal([]byte(readRes.Contents[0].Text), &fromRes); err != nil {
					t.Fatalf("unmarshal resource %s: %v", uri, err)
				}
				if !reflect.DeepEqual(normalize(t, igRes.StructuredContent), fromRes) {
					t.Errorf("resource %s differs from ig_get_quota\nres:  %+v\ntool: %+v", uri, fromRes, igRes.StructuredContent)
				}
			}

			// 2. Threads quota resource continues returning Threads quota payload.
			thTool := c.call("threads_get_quota", map[string]any{"account": thAcct.ID})
			if thTool.IsError {
				t.Fatalf("threads_get_quota isError: %+v", thTool.StructuredContent)
			}
			thRes, err := c.cs.ReadResource(opCtx(t), &mcp.ReadResourceParams{URI: mcpserver.QuotaResourceURI + "/" + thAcct.ID})
			if err != nil || len(thRes.Contents) != 1 {
				t.Fatalf("ReadResource(threads): err=%v res=%+v", err, thRes)
			}
			var fromThRes any
			if err := json.Unmarshal([]byte(thRes.Contents[0].Text), &fromThRes); err != nil {
				t.Fatalf("unmarshal threads resource: %v", err)
			}
			if !reflect.DeepEqual(normalize(t, thTool.StructuredContent), fromThRes) {
				t.Errorf("threads resource differs from threads_get_quota\nres:  %+v\ntool: %+v", fromThRes, thTool.StructuredContent)
			}
		})
	}
}
