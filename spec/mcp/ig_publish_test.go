package mcp_test

import (
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/netguard"
	"github.com/salacoste/threads-instagram-mcp/metafake"
)

func stageFixture(t *testing.T, c *conn, fixtureName string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "media", fixtureName))
	if err != nil {
		t.Fatalf("read fixture %s: %v", fixtureName, err)
	}
	res := c.call("media_stage", map[string]any{
		"base64": base64.StdEncoding.EncodeToString(raw),
	})
	if res.IsError {
		t.Fatalf("media_stage(%s) failed: %+v", fixtureName, res.StructuredContent)
	}
	id, _ := structured(t, res)["staged_media_id"].(string)
	if id == "" {
		t.Fatalf("media_stage(%s) returned empty staged_media_id", fixtureName)
	}
	return id
}

// T-16-06-14
// FR-112 AC1
func TestMCP_Modern_IgPublish_MRTRApproveImage(t *testing.T) {
	want := loadJSONGolden(t, "testdata/ig_publish/image_published.golden.json")

	ts := newServer(t,
		withWave2(),
		withMetafakeSeed("ig-unified-one"),
		withToolsets("ops", "media", "ig.read", "ig.write"),
	)
	seedIGAccountDirect(t, ts,
		metafake.IGUnifiedAccountID,
		metafake.IGUnifiedUsername,
		domain.AuthUnified,
		metafake.IGUnifiedToken,
		[]string{"instagram_basic", "instagram_content_publish"},
	)

	c := connect(t, ts, eraModern, tpStdio, withManualRoundTrips(), withFormCapability())
	stagedID := stageFixture(t, c, "ok_640x480.jpg")

	formReq, res := mrtrApprove(t, c, "ig_publish", map[string]any{
		"kind":     "image",
		"caption":  "sunset over bay",
		"alt_text": "orange clouds over water",
		"media":    []map[string]any{{"staged_media_id": stagedID}},
	})
	if res.IsError {
		t.Fatalf("ig_publish returned isError: %+v", res.StructuredContent)
	}

	// Verify preview contains structured Instagram metadata (platform, kind, caption, item details).
	for _, substr := range []string{`"platform":"instagram"`, `"kind":"image"`, "sunset over bay", stagedID, `"width":640`, `"height":480`} {
		if !strings.Contains(formReq.Message, substr) {
			t.Errorf("MRTR preview missing %q:\n%s", substr, formReq.Message)
		}
	}

	got := normalize(t, res.StructuredContent)
	got = substituteSentinels(t, "$", got, want)
	if !reflect.DeepEqual(got, want) {
		gb, _ := json.MarshalIndent(got, "", "  ")
		wb, _ := json.MarshalIndent(want, "", "  ")
		t.Errorf("image publish output differs from golden\n--- got ---\n%s\n--- want ---\n%s", gb, wb)
	}

	// Verify 1 IG media in metafake.
	igMedia := ts.mf.Inspect().IGMedia(metafake.IGUnifiedAccountID)
	if len(igMedia) != 1 {
		t.Fatalf("metafake IGMedia count = %d, want 1", len(igMedia))
	}

	// Verify exact event sequence and PUBLISHING before first ig_media_publish call.
	opID, _ := structured(t, res)["op_id"].(string)
	rows, err := ts.db.SQL().Query(`SELECT to_phase, at FROM operation_events WHERE op_id = ? ORDER BY id ASC`, opID)
	if err != nil {
		t.Fatalf("query operation_events: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var phases []domain.Phase
	var publishingAt time.Time
	for rows.Next() {
		var p, atStr string
		if err := rows.Scan(&p, &atStr); err != nil {
			t.Fatalf("scan event: %v", err)
		}
		ph := domain.Phase(p)
		phases = append(phases, ph)
		if ph == domain.PUBLISHING {
			for _, layout := range []string{"2006-01-02T15:04:05.000000000Z", time.RFC3339Nano, time.RFC3339} {
				if parsed, pErr := time.Parse(layout, atStr); pErr == nil {
					publishingAt = parsed.UTC()
					break
				}
			}
		}
	}
	wantPhases := []domain.Phase{
		domain.PREPARED,
		domain.APPROVED,
		domain.CONTAINER_CREATED,
		domain.CONTAINER_READY,
		domain.PUBLISHING,
		domain.PUBLISHED,
	}
	if !slices.Equal(phases, wantPhases) {
		t.Errorf("operation events = %v, want %v", phases, wantPhases)
	}

	var firstPubAt time.Time
	for _, call := range ts.mf.Inspect().Calls() {
		if call.Endpoint == "ig_media_publish" {
			firstPubAt = call.At
			break
		}
	}
	if firstPubAt.IsZero() {
		t.Fatalf("no ig_media_publish call recorded")
	}
	if publishingAt.After(firstPubAt) {
		t.Errorf("PUBLISHING event time %v is after first ig_media_publish call %v", publishingAt, firstPubAt)
	}
}

// T-16-06-15
// FR-112 AC1
func TestMCP_Legacy_IgPublish_ElicitationApproveCarousel(t *testing.T) {
	want := loadJSONGolden(t, "testdata/ig_publish/carousel_published.golden.json")

	ts := newServer(t,
		withWave2(),
		withMetafakeSeed("ig-unified-one"),
		withToolsets("ops", "media", "ig.read", "ig.write"),
	)
	seedIGAccountDirect(t, ts,
		metafake.IGUnifiedAccountID,
		metafake.IGUnifiedUsername,
		domain.AuthUnified,
		metafake.IGUnifiedToken,
		[]string{"instagram_basic", "instagram_content_publish"},
	)

	c := connect(t, ts, eraLegacy, tpHTTPStateful, elicitationApproveOpt())

	// Capture quota before publishing.
	qBefore := c.call("ig_get_quota", map[string]any{})
	if qBefore.IsError {
		t.Fatalf("ig_get_quota before failed: %+v", qBefore.StructuredContent)
	}
	usedBefore := int(structured(t, qBefore)["used"].(float64))

	// Stage 20 JPEGs and publish as ordered carousel.
	mediaItems := make([]map[string]any, 20)
	for i := 0; i < 20; i++ {
		id := stageFixture(t, c, "320x320.jpg")
		mediaItems[i] = map[string]any{"staged_media_id": id}
	}

	var childCount, parentCount, publishCount int
	ts.mf.Faults().Add(metafake.Fault{
		Endpoint: "ig_media_create",
		OnRequest: func(req metafake.Request) {
			if req.Form.Get("is_carousel_item") == "true" {
				childCount++
			} else if req.Form.Get("media_type") == "CAROUSEL" {
				parentCount++
				if ch := strings.Split(req.Form.Get("children"), ","); len(ch) != 20 {
					t.Errorf("parent children count = %d, want 20", len(ch))
				}
			}
		},
	})
	ts.mf.Faults().Add(metafake.Fault{
		Endpoint: "ig_media_publish",
		OnRequest: func(_ metafake.Request) {
			publishCount++
		},
	})

	res := c.call("ig_publish", map[string]any{
		"kind":    "carousel",
		"caption": "twenty photos",
		"media":   mediaItems,
	})
	if res.IsError {
		t.Fatalf("ig_publish(carousel) returned isError: %+v", res.StructuredContent)
	}

	got := normalize(t, res.StructuredContent)
	got = substituteSentinels(t, "$", got, want)
	if !reflect.DeepEqual(got, want) {
		gb, _ := json.MarshalIndent(got, "", "  ")
		wb, _ := json.MarshalIndent(want, "", "  ")
		t.Errorf("carousel publish output differs from golden\n--- got ---\n%s\n--- want ---\n%s", gb, wb)
	}

	if childCount != 20 || parentCount != 1 || publishCount != 1 {
		t.Errorf("counts = (children=%d, parent=%d, publish=%d), want (20, 1, 1)", childCount, parentCount, publishCount)
	}

	qAfter := c.call("ig_get_quota", map[string]any{})
	if qAfter.IsError {
		t.Fatalf("ig_get_quota after failed: %+v", qAfter.StructuredContent)
	}
	usedAfter := int(structured(t, qAfter)["used"].(float64))
	if usedAfter != usedBefore+1 {
		t.Errorf("ig_get_quota used grew from %d to %d, want %d", usedBefore, usedAfter, usedBefore+1)
	}
}

// T-16-06-16
// FR-112 AC1
func TestMCP_Both_IgPublish_RejectReleasesQuota(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-limit-50"),
				withToolsets("ops", "media", "ig.read", "ig.write"),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGUnifiedAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				[]string{"instagram_basic", "instagram_content_publish"},
			)

			var c *conn
			if era == eraModern {
				c = connect(t, ts, era, tpStdio, withManualRoundTrips(), withFormCapability())
			} else {
				c = connect(t, ts, era, tpHTTPStateful, elicitationDeclineOpt())
			}

			stagedID := stageFixture(t, c, "ok_640x480.jpg")

			// Read quota before: caches fresh snapshot so reject path makes 0 Meta calls.
			qBefore := c.call("ig_get_quota", map[string]any{})
			if qBefore.IsError {
				t.Fatalf("ig_get_quota before failed: %+v", qBefore.StructuredContent)
			}
			beforeMap := structured(t, qBefore)
			callsBefore := len(ts.mf.Inspect().Calls())

			args := map[string]any{
				"kind":    "image",
				"caption": "reject me",
				"media":   []map[string]any{{"staged_media_id": stagedID}},
			}

			var res *mcp.CallToolResult
			if era == eraModern {
				_, res = mrtrReject(t, c, "ig_publish", args)
			} else {
				res = c.call("ig_publish", args)
			}
			if res.IsError {
				t.Fatalf("ig_publish reject returned isError: %+v", res.StructuredContent)
			}
			body := structured(t, res)
			if body["phase"] != "CANCELLED" {
				t.Errorf("phase = %v, want CANCELLED", body["phase"])
			}

			// Zero Meta calls happened during rejected ig_publish.
			if callsAfter := len(ts.mf.Inspect().Calls()); callsAfter != callsBefore {
				t.Errorf("metafake calls grew from %d to %d during rejected ig_publish", callsBefore, callsAfter)
			}

			// Quota before and after reject must be equal.
			qAfter := c.call("ig_get_quota", map[string]any{})
			if qAfter.IsError {
				t.Fatalf("ig_get_quota after failed: %+v", qAfter.StructuredContent)
			}
			afterMap := structured(t, qAfter)
			for _, field := range []string{"used", "reserved", "remaining"} {
				if beforeMap[field] != afterMap[field] {
					t.Errorf("quota.%s before=%v after=%v, want equal", field, beforeMap[field], afterMap[field])
				}
			}
		})
	}
}

// T-16-06-17
// FR-112 AC1
func TestMCP_Both_IgPublish_PNGRejectedBeforeUpload(t *testing.T) {
	pngBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "fixtures", "media", "ok_1080x1350.png"))
	if err != nil {
		t.Fatalf("read ok_1080x1350.png: %v", err)
	}

	pngSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		if r.Method != http.MethodHead {
			_, _ = w.Write(pngBytes)
		}
	}))
	defer pngSrv.Close()

	pool := x509.NewCertPool()
	pool.AddCert(pngSrv.Certificate())

	for _, era := range bothEras {
		t.Run(era+"/staged_png", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-unified-one"),
				withToolsets("ops", "media", "ig.read", "ig.write"),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGUnifiedAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				[]string{"instagram_basic", "instagram_content_publish"},
			)

			c := connect(t, ts, era, tpStdio)
			// Stage a PNG (allowed for Threads) then attempt ig_publish.
			pngStagedID := stageFixture(t, c, "ok_1080x1350.png")
			objsBefore := len(ts.memHost.Objects())

			res := c.call("ig_publish", map[string]any{
				"kind":  "image",
				"media": []map[string]any{{"staged_media_id": pngStagedID}},
			})
			if !res.IsError {
				t.Fatalf("expected isError for staged PNG on ig_publish")
			}
			errObj, _ := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != "media_invalid" {
				t.Errorf("error.kind = %v, want media_invalid", errObj["kind"])
			}
			details, _ := errObj["details"].(map[string]any)
			if details["reason"] != "jpeg_only" {
				t.Errorf("details.reason = %v, want jpeg_only", details["reason"])
			}
			if len(ts.memHost.Objects()) != objsBefore {
				t.Errorf("unexpected MediaHost upload during ig_publish PNG rejection")
			}
			if calls := ts.mf.Inspect().Calls(); len(calls) != 0 {
				t.Errorf("metafake calls = %d, want 0", len(calls))
			}
			var opCount int
			if err := ts.db.SQL().QueryRow(`SELECT COUNT(1) FROM operations`).Scan(&opCount); err != nil {
				t.Fatalf("count operations: %v", err)
			}
			if opCount != 0 {
				t.Errorf("operations count = %d, want 0", opCount)
			}
		})

		t.Run(era+"/url_png", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-unified-one"),
				withToolsets("ops", "media", "ig.read", "ig.write"),
				withNetguardOptions(
					netguard.WithAllowCIDRs("127.0.0.1/32"),
					netguard.WithRootCAs(pool),
				),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGUnifiedAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				[]string{"instagram_basic", "instagram_content_publish"},
			)

			c := connect(t, ts, era, tpStdio)
			res := c.call("ig_publish", map[string]any{
				"kind":  "image",
				"media": []map[string]any{{"url": pngSrv.URL + "/photo.png"}},
			})
			if !res.IsError {
				t.Fatalf("expected isError for PNG URL on ig_publish")
			}
			errObj, _ := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != "media_invalid" {
				t.Errorf("error.kind = %v, want media_invalid", errObj["kind"])
			}
			details, _ := errObj["details"].(map[string]any)
			if details["reason"] != "jpeg_only" {
				t.Errorf("details.reason = %v, want jpeg_only", details["reason"])
			}
			if len(ts.memHost.Objects()) != 0 {
				t.Errorf("MediaHost uploaded %d objects, want 0", len(ts.memHost.Objects()))
			}
			if calls := ts.mf.Inspect().Calls(); len(calls) != 0 {
				t.Errorf("metafake calls = %d, want 0", len(calls))
			}
			var opCount int
			if err := ts.db.SQL().QueryRow(`SELECT COUNT(1) FROM operations`).Scan(&opCount); err != nil {
				t.Fatalf("count operations: %v", err)
			}
			if opCount != 0 {
				t.Errorf("operations count = %d, want 0", opCount)
			}
		})
	}
}

// T-16-06-18
// FR-112 AC1
func TestMCP_Both_IgPublish_ToolDisabled(t *testing.T) {
	for _, era := range bothEras {
		t.Run(era+"/readonly", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withReadonly(),
				withToolsets("ops", "ig.read", "ig.write"),
			)
			c := connect(t, ts, era, tpStdio)
			if slices.Contains(c.listNames(), "ig_publish") {
				t.Errorf("ig_publish should not appear in tools/list when READONLY=1")
			}
			res := c.call("ig_publish", map[string]any{
				"kind":  "image",
				"media": []map[string]any{{"url": "https://cdn.example.com/a.jpg"}},
			})
			if !res.IsError {
				t.Fatalf("expected tool_disabled error under READONLY=1")
			}
			errObj, _ := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != "tool_disabled" {
				t.Errorf("error.kind = %v, want tool_disabled", errObj["kind"])
			}
		})

		t.Run(era+"/ig_read_only", func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withToolsets("ops", "ig.read"),
			)
			c := connect(t, ts, era, tpStdio)
			if slices.Contains(c.listNames(), "ig_publish") {
				t.Errorf("ig_publish should not appear in tools/list when only ig.read is enabled")
			}
			res := c.call("ig_publish", map[string]any{
				"kind":  "image",
				"media": []map[string]any{{"url": "https://cdn.example.com/a.jpg"}},
			})
			if !res.IsError {
				t.Fatalf("expected tool_disabled error when ig.write is not enabled")
			}
			errObj, _ := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != "tool_disabled" {
				t.Errorf("error.kind = %v, want tool_disabled", errObj["kind"])
			}
		})
	}
}

func makeBMFFBox(typ string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], typ)
	copy(out[8:], payload)
	return out
}

func buildTestMP4WithAAC(durationSec uint32, width, height uint16) []byte {
	ftypPayload := []byte("isom\x00\x00\x00\x00isomiso2avc1mp41")
	ftyp := makeBMFFBox("ftyp", ftypPayload)

	mvhdPayload := make([]byte, 100)
	binary.BigEndian.PutUint32(mvhdPayload[12:16], 1000)
	binary.BigEndian.PutUint32(mvhdPayload[16:20], durationSec*1000)
	mvhd := makeBMFFBox("mvhd", mvhdPayload)

	// Video track (avc1).
	tkhdPayload := make([]byte, 84)
	binary.BigEndian.PutUint32(tkhdPayload[76:80], uint32(width)<<16)
	binary.BigEndian.PutUint32(tkhdPayload[80:84], uint32(height)<<16)
	tkhd := makeBMFFBox("tkhd", tkhdPayload)

	videHdlrPayload := make([]byte, 25)
	copy(videHdlrPayload[8:12], "vide")
	videHdlr := makeBMFFBox("hdlr", videHdlrPayload)

	avcEntryPayload := make([]byte, 78)
	binary.BigEndian.PutUint16(avcEntryPayload[24:26], width)
	binary.BigEndian.PutUint16(avcEntryPayload[26:28], height)
	avcEntry := makeBMFFBox("avc1", avcEntryPayload)

	videStsdPayload := make([]byte, 8+len(avcEntry))
	binary.BigEndian.PutUint32(videStsdPayload[4:8], 1)
	copy(videStsdPayload[8:], avcEntry)
	videStsd := makeBMFFBox("stsd", videStsdPayload)
	videTrak := makeBMFFBox("trak", append(tkhd, makeBMFFBox("mdia", append(videHdlr, makeBMFFBox("minf", makeBMFFBox("stbl", videStsd))...))...))

	// Audio track (mp4a / AAC).
	sounHdlrPayload := make([]byte, 25)
	copy(sounHdlrPayload[8:12], "soun")
	sounHdlr := makeBMFFBox("hdlr", sounHdlrPayload)

	mp4aEntry := makeBMFFBox("mp4a", make([]byte, 28))
	sounStsdPayload := make([]byte, 8+len(mp4aEntry))
	binary.BigEndian.PutUint32(sounStsdPayload[4:8], 1)
	copy(sounStsdPayload[8:], mp4aEntry)
	sounStsd := makeBMFFBox("stsd", sounStsdPayload)
	sounTrak := makeBMFFBox("trak", makeBMFFBox("mdia", append(sounHdlr, makeBMFFBox("minf", makeBMFFBox("stbl", sounStsd))...)))

	moovBody := append(mvhd, videTrak...)
	moovBody = append(moovBody, sounTrak...)
	moov := makeBMFFBox("moov", moovBody)
	mdat := makeBMFFBox("mdat", []byte{0x00, 0x00, 0x00, 0x01})

	out := append(ftyp, moov...)
	out = append(out, mdat...)
	return out
}

func stageBytes(t *testing.T, c *conn, data []byte) string {
	t.Helper()
	res := c.call("media_stage", map[string]any{
		"base64": base64.StdEncoding.EncodeToString(data),
	})
	if res.IsError {
		t.Fatalf("media_stage failed: %+v", res.StructuredContent)
	}
	id, _ := structured(t, res)["staged_media_id"].(string)
	if id == "" {
		t.Fatalf("media_stage returned empty staged_media_id")
	}
	return id
}

// T-16-07-9
// FR-112 AC1
func TestMCP_Modern_IgPublish_MRTRApproveReel(t *testing.T) {
	want := loadJSONGolden(t, "testdata/ig_publish/reel_published.golden.json")

	ts := newServer(t,
		withWave2(),
		withMetafakeSeed("ig-unified-one"),
		withToolsets("ops", "media", "ig.read", "ig.write"),
	)
	seedIGAccountDirect(t, ts,
		metafake.IGUnifiedAccountID,
		metafake.IGUnifiedUsername,
		domain.AuthUnified,
		metafake.IGUnifiedToken,
		[]string{"instagram_basic", "instagram_content_publish"},
	)

	c := connect(t, ts, eraModern, tpStdio, withManualRoundTrips(), withFormCapability())
	videoID := stageBytes(t, c, buildTestMP4WithAAC(30, 1080, 1920))
	coverID := stageFixture(t, c, "ok_640x480.jpg")

	formReq, res := mrtrApprove(t, c, "ig_publish", map[string]any{
		"kind":           "reel",
		"caption":        "golden hour reel",
		"cover_media_id": coverID,
		"media":          []map[string]any{{"staged_media_id": videoID}},
	})
	if res.IsError {
		t.Fatalf("ig_publish(reel) returned isError: %+v", res.StructuredContent)
	}

	for _, substr := range []string{`"platform":"instagram"`, `"kind":"reel"`, "golden hour reel", videoID, coverID, `"share_to_feed":true`} {
		if !strings.Contains(formReq.Message, substr) {
			t.Errorf("MRTR preview missing %q:\n%s", substr, formReq.Message)
		}
	}

	got := normalize(t, res.StructuredContent)
	got = substituteSentinels(t, "$", got, want)
	if !reflect.DeepEqual(got, want) {
		gb, _ := json.MarshalIndent(got, "", "  ")
		wb, _ := json.MarshalIndent(want, "", "  ")
		t.Errorf("reel publish output differs from golden\n--- got ---\n%s\n--- want ---\n%s", gb, wb)
	}

	igMedia := ts.mf.Inspect().IGMedia(metafake.IGUnifiedAccountID)
	if len(igMedia) != 1 || igMedia[0].MediaProductType != "REELS" {
		t.Fatalf("metafake IGMedia = %+v, want 1 REELS item", igMedia)
	}
}

// T-16-07-10
// FR-112 AC1
func TestMCP_Legacy_IgPublish_ElicitationApproveStory(t *testing.T) {
	want := loadJSONGolden(t, "testdata/ig_publish/story_published.golden.json")

	for _, tc := range []struct {
		name  string
		video bool
	}{
		{name: "jpeg", video: false},
		{name: "video", video: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-unified-one"),
				withToolsets("ops", "media", "ig.read", "ig.write"),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGUnifiedAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				[]string{"instagram_basic", "instagram_content_publish"},
			)

			var gotMediaType string
			ts.mf.Faults().Add(metafake.Fault{
				Endpoint: "ig_media_create",
				OnRequest: func(req metafake.Request) {
					gotMediaType = req.Form.Get("media_type")
				},
			})

			c := connect(t, ts, eraLegacy, tpHTTPStateful, elicitationApproveOpt())

			var stagedID string
			if tc.video {
				stagedID = stageBytes(t, c, buildTestMP4WithAAC(15, 1080, 1920))
			} else {
				stagedID = stageFixture(t, c, "ok_640x480.jpg")
			}

			res := c.call("ig_publish", map[string]any{
				"kind":  "story",
				"media": []map[string]any{{"staged_media_id": stagedID}},
			})
			if res.IsError {
				t.Fatalf("ig_publish(story/%s) returned isError: %+v", tc.name, res.StructuredContent)
			}
			if gotMediaType != "STORIES" {
				t.Errorf("container media_type = %q, want STORIES", gotMediaType)
			}

			got := normalize(t, res.StructuredContent)
			got = substituteSentinels(t, "$", got, want)
			if !reflect.DeepEqual(got, want) {
				gb, _ := json.MarshalIndent(got, "", "  ")
				wb, _ := json.MarshalIndent(want, "", "  ")
				t.Errorf("story/%s publish output differs from golden\n--- got ---\n%s\n--- want ---\n%s", tc.name, gb, wb)
			}
		})
	}
}

// T-16-07-11
// FR-112 AC1
func TestMCP_Both_IgPublish_StoryCaptionRejected(t *testing.T) {
	rawErrCatalog, err := os.ReadFile("testdata/errors.golden.json")
	if err != nil {
		t.Fatalf("read testdata/errors.golden.json: %v", err)
	}
	var errCatalog []errs.CodeInfo
	if err := json.Unmarshal(rawErrCatalog, &errCatalog); err != nil {
		t.Fatalf("decode errors.golden.json: %v", err)
	}
	var (
		wantInvalidArg errs.CodeInfo
		found          bool
	)
	for _, entry := range errCatalog {
		if entry.Code == errs.CodeInvalidArgument {
			wantInvalidArg = entry
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("errors.golden.json missing invalid_argument")
	}

	for _, era := range bothEras {
		t.Run(era, func(t *testing.T) {
			ts := newServer(t,
				withWave2(),
				withMetafakeSeed("ig-unified-one"),
				withToolsets("ops", "media", "ig.read", "ig.write"),
			)
			seedIGAccountDirect(t, ts,
				metafake.IGUnifiedAccountID,
				metafake.IGUnifiedUsername,
				domain.AuthUnified,
				metafake.IGUnifiedToken,
				[]string{"instagram_basic", "instagram_content_publish"},
			)

			c := connect(t, ts, era, tpStdio)
			stagedID := stageFixture(t, c, "ok_640x480.jpg")

			res := c.call("ig_publish", map[string]any{
				"kind":    "story",
				"caption": "stories cannot have captions",
				"media":   []map[string]any{{"staged_media_id": stagedID}},
			})
			if !res.IsError {
				t.Fatalf("expected isError when story includes caption")
			}

			errObj, _ := structured(t, res)["error"].(map[string]any)
			if errObj["kind"] != string(wantInvalidArg.Code) {
				t.Errorf("error.kind = %v, want %q", errObj["kind"], wantInvalidArg.Code)
			}
			if errObj["hint"] != wantInvalidArg.Hint {
				t.Errorf("error.hint = %v, want %q", errObj["hint"], wantInvalidArg.Hint)
			}
			details, _ := errObj["details"].(map[string]any)
			if details["field"] != "caption" {
				t.Errorf("details.field = %v, want caption", details["field"])
			}

			if calls := ts.mf.Inspect().Calls(); len(calls) != 0 {
				t.Errorf("metafake calls = %d, want 0", len(calls))
			}
			var opCount int
			if err := ts.db.SQL().QueryRow(`SELECT COUNT(1) FROM operations`).Scan(&opCount); err != nil {
				t.Fatalf("count operations: %v", err)
			}
			if opCount != 0 {
				t.Errorf("operations count = %d, want 0", opCount)
			}
		})
	}
}
