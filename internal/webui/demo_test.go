package webui_test

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/testkit"
	"github.com/salacoste/threads-instagram-mcp/internal/webui"
)

func TestValidateDemoMode(t *testing.T) {
	if err := webui.ValidateDemoMode("remote", true); err == nil {
		t.Fatalf("ValidateDemoMode(remote, true) = nil, want policy_violation")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodePolicyViolation {
		t.Fatalf("ValidateDemoMode(remote, true) err = %v, want %s", err, errs.CodePolicyViolation)
	}

	if err := webui.ValidateDemoMode("REMOTE", true); err == nil {
		t.Fatalf("ValidateDemoMode(REMOTE, true) = nil, want policy_violation")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodePolicyViolation {
		t.Fatalf("ValidateDemoMode(REMOTE, true) err = %v, want %s", err, errs.CodePolicyViolation)
	}

	for _, tc := range []struct {
		mode string
		demo bool
	}{
		{"remote", false},
		{"daemon", true},
		{"local-daemon", true},
		{"local", true},
		{"daemon", false},
	} {
		if err := webui.ValidateDemoMode(tc.mode, tc.demo); err != nil {
			t.Errorf("ValidateDemoMode(%q, %v) = %v, want nil", tc.mode, tc.demo, err)
		}
	}
}

type demoHarness struct {
	t      *testing.T
	clk    *testkit.Clock
	deps   webui.Deps
	mux    *http.ServeMux
	srv    *webui.Server
	bearer string
	cookie *http.Cookie
	csrf   string
}

func newDemoHarness(t *testing.T) *demoHarness {
	t.Helper()
	clk := testkit.FixedClock(testkit.T0)
	deps, err := webui.NewDemoDeps(clk)
	if err != nil {
		t.Fatalf("NewDemoDeps: %v", err)
	}
	t.Cleanup(func() {
		if deps.DB != nil {
			_ = deps.DB.Close()
		}
	})
	deps.DaemonPort = 8765

	mux := http.NewServeMux()
	srv := webui.Mount(mux, deps)
	if srv == nil {
		t.Fatalf("webui.Mount(demoDeps) returned nil")
	}

	bearer := string(deps.DaemonBearer())
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8765/studio/auth/exchange", nil)
	req.Host = "127.0.0.1:8765"
	req.Header.Set("Authorization", "Bearer "+bearer)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("demo exchange status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal exchange: %v", err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("demo exchange returned no cookie")
	}

	return &demoHarness{
		t:      t,
		clk:    clk,
		deps:   deps,
		mux:    mux,
		srv:    srv,
		bearer: bearer,
		cookie: cookies[0],
		csrf:   out.CSRFToken,
	}
}

func (h *demoHarness) doJSON(method, path string, body any, cookie *http.Cookie, csrf, bearer string) *httptest.ResponseRecorder {
	h.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			h.t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:8765"+path, &buf)
	req.Host = "127.0.0.1:8765"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	h.mux.ServeHTTP(rec, req)
	return rec
}

func TestDemoDeps_EndToEndStudioWorkflows(t *testing.T) {
	h := newDemoHarness(t)

	// 1. Session exposes demo_mode & crm_flows feature flags.
	sessRec := h.doJSON(http.MethodGet, "/api/v1/session", nil, h.cookie, "", "")
	if sessRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/session status = %d body=%s", sessRec.Code, sessRec.Body.String())
	}
	var sessOut struct {
		Features map[string]bool `json:"features"`
	}
	if err := json.Unmarshal(sessRec.Body.Bytes(), &sessOut); err != nil {
		t.Fatalf("unmarshal session: %v", err)
	}
	if !sessOut.Features["demo_mode"] || !sessOut.Features["crm_flows"] || !sessOut.Features["pdf"] {
		t.Fatalf("expected demo_mode, crm_flows, pdf features enabled; got %+v", sessOut.Features)
	}

	// 2. Calendar GET (>= 6 items across Threads & Instagram) + PATCH reschedule.
	calRec := h.doJSON(http.MethodGet, "/api/v1/calendar", nil, h.cookie, "", "")
	if calRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/calendar status = %d body=%s", calRec.Code, calRec.Body.String())
	}
	var calOut struct {
		Items []struct {
			ID       string `json:"id"`
			Kind     string `json:"kind"`
			Platform string `json:"platform"`
		} `json:"items"`
		Unscheduled []struct {
			ID string `json:"id"`
		} `json:"unscheduled_drafts"`
	}
	if err := json.Unmarshal(calRec.Body.Bytes(), &calOut); err != nil {
		t.Fatalf("unmarshal calendar: %v", err)
	}
	if len(calOut.Items) < 6 {
		t.Fatalf("calendar items = %d, want >= 6", len(calOut.Items))
	}
	if len(calOut.Unscheduled) < 1 {
		t.Fatalf("unscheduled drafts = %d, want >= 1", len(calOut.Unscheduled))
	}
	var draftItemID string
	for _, it := range calOut.Items {
		if it.Kind == "draft" {
			draftItemID = it.ID
			break
		}
	}
	if draftItemID == "" {
		t.Fatalf("no scheduled draft item found on calendar")
	}
	newSched := h.clk.Now().Add(96 * time.Hour).UTC().Format(time.RFC3339)
	reschedRec := h.doJSON(http.MethodPatch, "/api/v1/calendar/items/"+draftItemID+"/reschedule", map[string]any{
		"kind":        "draft",
		"schedule_at": newSched,
	}, h.cookie, h.csrf, "")
	if reschedRec.Code != http.StatusOK {
		t.Fatalf("PATCH reschedule status = %d body=%s", reschedRec.Code, reschedRec.Body.String())
	}

	// 3. Approvals GET (3 pending ops) + Bearer 403 + CSRF enforcement + Approve & Reject.
	appListRec := h.doJSON(http.MethodGet, "/api/v1/approvals", nil, h.cookie, "", "")
	if appListRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/approvals status = %d body=%s", appListRec.Code, appListRec.Body.String())
	}
	var appList struct {
		Items []struct {
			OpID          string `json:"op_id"`
			Kind          string `json:"kind"`
			PayloadDigest string `json:"payload_digest"`
		} `json:"items"`
	}
	if err := json.Unmarshal(appListRec.Body.Bytes(), &appList); err != nil {
		t.Fatalf("unmarshal approvals: %v", err)
	}
	if len(appList.Items) != 3 {
		t.Fatalf("pending approvals = %d, want 3", len(appList.Items))
	}

	// Bearer token MUST still be rejected with 403 on approvals decision in demo mode!
	bearerDeny := h.doJSON(http.MethodPost, "/api/v1/approvals/"+appList.Items[0].OpID+"/decision", map[string]any{
		"decision":        "approve",
		"expected_digest": appList.Items[0].PayloadDigest,
	}, nil, "", h.bearer)
	if bearerDeny.Code != http.StatusForbidden {
		t.Fatalf("bearer approval status = %d body=%s, want 403", bearerDeny.Code, bearerDeny.Body.String())
	}

	// Cookie without CSRF MUST be rejected with 403.
	noCSRF := h.doJSON(http.MethodPost, "/api/v1/approvals/"+appList.Items[0].OpID+"/decision", map[string]any{
		"decision":        "approve",
		"expected_digest": appList.Items[0].PayloadDigest,
	}, h.cookie, "", "")
	if noCSRF.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF approval status = %d, want 403", noCSRF.Code)
	}

	// Cookie + CSRF approve succeeds in memory.
	approveRec := h.doJSON(http.MethodPost, "/api/v1/approvals/"+appList.Items[0].OpID+"/decision", map[string]any{
		"decision":        "approve",
		"expected_digest": appList.Items[0].PayloadDigest,
	}, h.cookie, h.csrf, "")
	if approveRec.Code != http.StatusOK {
		t.Fatalf("approve status = %d body=%s", approveRec.Code, approveRec.Body.String())
	}

	// Cookie + CSRF reject succeeds in memory.
	rejectRec := h.doJSON(http.MethodPost, "/api/v1/approvals/"+appList.Items[1].OpID+"/decision", map[string]any{
		"decision":        "reject",
		"expected_digest": appList.Items[1].PayloadDigest,
	}, h.cookie, h.csrf, "")
	if rejectRec.Code != http.StatusOK {
		t.Fatalf("reject status = %d body=%s", rejectRec.Code, rejectRec.Body.String())
	}

	// 4. Drafts CRUD + Lint + Promote (creates a new PREPARED approval).
	dListRec := h.doJSON(http.MethodGet, "/api/v1/drafts", nil, h.cookie, "", "")
	if dListRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/drafts status = %d", dListRec.Code)
	}
	var dList struct {
		Drafts []struct {
			ID string `json:"id"`
		} `json:"drafts"`
	}
	_ = json.Unmarshal(dListRec.Body.Bytes(), &dList)
	if len(dList.Drafts) != 4 {
		t.Fatalf("seeded drafts = %d, want 4", len(dList.Drafts))
	}

	createDraftRec := h.doJSON(http.MethodPost, "/api/v1/drafts", map[string]any{
		"platform": "threads",
		"account":  "acc_demo_threads",
		"status":   "ready",
		"title":    "Demo Created Draft",
		"payload":  map[string]any{"text": "Testing demo mode draft lifecycle!"},
	}, h.cookie, h.csrf, "")
	if createDraftRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/drafts status = %d body=%s", createDraftRec.Code, createDraftRec.Body.String())
	}
	var createdDraft struct {
		Draft struct {
			ID string `json:"id"`
		} `json:"draft"`
	}
	_ = json.Unmarshal(createDraftRec.Body.Bytes(), &createdDraft)

	updateRec := h.doJSON(http.MethodPut, "/api/v1/drafts/"+createdDraft.Draft.ID, map[string]any{
		"platform": "threads",
		"account":  "acc_demo_threads",
		"status":   "ready",
		"title":    "Demo Updated Draft",
		"payload":  map[string]any{"text": "Updated demo mode draft copy."},
	}, h.cookie, h.csrf, "")
	if updateRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/drafts status = %d body=%s", updateRec.Code, updateRec.Body.String())
	}

	lintRec := h.doJSON(http.MethodPost, "/api/v1/drafts/"+createdDraft.Draft.ID+"/lint", map[string]any{}, h.cookie, h.csrf, "")
	if lintRec.Code != http.StatusOK {
		t.Fatalf("POST /lint status = %d body=%s", lintRec.Code, lintRec.Body.String())
	}

	promoRec := h.doJSON(http.MethodPost, "/api/v1/drafts/"+createdDraft.Draft.ID+"/promote", map[string]any{}, h.cookie, h.csrf, "")
	if promoRec.Code != http.StatusCreated {
		t.Fatalf("POST /promote status = %d body=%s", promoRec.Code, promoRec.Body.String())
	}
	var promoOut struct {
		OpID  string `json:"op_id"`
		Phase string `json:"phase"`
	}
	_ = json.Unmarshal(promoRec.Body.Bytes(), &promoOut)
	if promoOut.OpID == "" || promoOut.Phase != "PREPARED" {
		t.Fatalf("promote response = %+v, want PREPARED op", promoOut)
	}

	delDraftRec := h.doJSON(http.MethodDelete, "/api/v1/drafts/"+createdDraft.Draft.ID, nil, h.cookie, h.csrf, "")
	if delDraftRec.Code != http.StatusOK {
		t.Fatalf("DELETE /api/v1/drafts status = %d body=%s", delDraftRec.Code, delDraftRec.Body.String())
	}

	// 5. Analytics growth (30-day series), best-time heatmap, snapshot trigger, and real pure-Go PDF Media Kit.
	growthRec := h.doJSON(http.MethodGet, "/api/v1/analytics/growth?days=30", nil, h.cookie, "", "")
	if growthRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/analytics/growth status = %d body=%s", growthRec.Code, growthRec.Body.String())
	}
	var growthOut struct {
		Series []struct {
			Date string `json:"date"`
		} `json:"series"`
	}
	_ = json.Unmarshal(growthRec.Body.Bytes(), &growthOut)
	if len(growthOut.Series) < 25 {
		t.Fatalf("analytics 30d series len = %d, want >= 25", len(growthOut.Series))
	}

	btRec := h.doJSON(http.MethodGet, "/api/v1/analytics/best-time?timezone=UTC", nil, h.cookie, "", "")
	if btRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/analytics/best-time status = %d", btRec.Code)
	}

	snapRec := h.doJSON(http.MethodPost, "/api/v1/analytics/snapshot", map[string]any{}, h.cookie, h.csrf, "")
	if snapRec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/v1/analytics/snapshot status = %d, want 202", snapRec.Code)
	}

	pdfRec := h.doJSON(http.MethodGet, "/api/v1/analytics/media-kit?format=pdf", nil, h.cookie, "", "")
	if pdfRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/analytics/media-kit?format=pdf status = %d body=%s", pdfRec.Code, pdfRec.Body.String())
	}
	if ct := pdfRec.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Fatalf("PDF Content-Type = %q, want application/pdf", ct)
	}
	if !bytes.HasPrefix(pdfRec.Body.Bytes(), []byte("%PDF-")) {
		t.Fatalf("PDF response does not start with %%PDF- header (len=%d)", pdfRec.Body.Len())
	}
	if pdfRec.Body.Len() < 1024 {
		t.Fatalf("PDF size = %d bytes, expected real rendered PDF > 1024 bytes", pdfRec.Body.Len())
	}

	// 6. CRM Flows: 3 templates, validate, simulate, toggle, sessions.
	flowsRec := h.doJSON(http.MethodGet, "/api/v1/flows", nil, h.cookie, "", "")
	if flowsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/flows status = %d body=%s", flowsRec.Code, flowsRec.Body.String())
	}
	var flowsOut struct {
		Flows []webui.CRMFlow `json:"flows"`
	}
	_ = json.Unmarshal(flowsRec.Body.Bytes(), &flowsOut)
	if len(flowsOut.Flows) != 3 {
		t.Fatalf("seeded flows = %d, want 3", len(flowsOut.Flows))
	}

	valRec := h.doJSON(http.MethodPost, "/api/v1/flows/flw_demo_lead_magnet/validate", map[string]any{}, h.cookie, h.csrf, "")
	if valRec.Code != http.StatusOK {
		t.Fatalf("POST /validate status = %d body=%s", valRec.Code, valRec.Body.String())
	}
	var valOut webui.CRMFlowValidationResult
	_ = json.Unmarshal(valRec.Body.Bytes(), &valOut)
	if !valOut.Valid {
		t.Fatalf("expected seeded lead_magnet flow to validate cleanly, issues=%+v", valOut.Issues)
	}

	simRec := h.doJSON(http.MethodPost, "/api/v1/flows/flw_demo_lead_magnet/simulate", map[string]any{
		"events": []map[string]any{
			{"kind": "quick_reply", "payload": "tim_qr:followed"},
			{"kind": "text", "text": "example_sim@example.test"},
		},
	}, h.cookie, h.csrf, "")
	if simRec.Code != http.StatusOK {
		t.Fatalf("POST /simulate status = %d body=%s", simRec.Code, simRec.Body.String())
	}
	var simOut webui.CRMFlowSimResult
	_ = json.Unmarshal(simRec.Body.Bytes(), &simOut)
	if len(simOut.Steps) == 0 || simOut.MetaCalls != 0 || simOut.OutboxHTTPCalls != 0 {
		t.Fatalf("unexpected simulate output: %+v", simOut)
	}

	toggleRec := h.doJSON(http.MethodPost, "/api/v1/flows/flw_demo_vip_support/toggle", map[string]any{
		"enabled": true,
		"confirm": true,
	}, h.cookie, h.csrf, "")
	if toggleRec.Code != http.StatusOK {
		t.Fatalf("POST /toggle status = %d body=%s", toggleRec.Code, toggleRec.Body.String())
	}

	sessListRec := h.doJSON(http.MethodGet, "/api/v1/flows/flw_demo_lead_magnet/sessions", nil, h.cookie, "", "")
	if sessListRec.Code != http.StatusOK {
		t.Fatalf("GET /sessions status = %d", sessListRec.Code)
	}

	// 7. CRM Leads: 5 EXAMPLE_* leads, tag add/remove, CSV export, GDPR erase, DLQ list & replay.
	leadsRec := h.doJSON(http.MethodGet, "/api/v1/leads", nil, h.cookie, "", "")
	if leadsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/leads status = %d body=%s", leadsRec.Code, leadsRec.Body.String())
	}
	var leadsOut webui.CRMLeadPage
	_ = json.Unmarshal(leadsRec.Body.Bytes(), &leadsOut)
	if len(leadsOut.Items) != 5 {
		t.Fatalf("seeded leads = %d, want 5", len(leadsOut.Items))
	}
	for _, l := range leadsOut.Items {
		if !strings.HasPrefix(l.Handle.Text, "EXAMPLE_") {
			t.Errorf("demo lead handle %q should use EXAMPLE_ prefix", l.Handle.Text)
		}
	}

	addTagRec := h.doJSON(http.MethodPost, "/api/v1/leads/cnt_demo_001/tags", map[string]any{"tag": "demo_vip"}, h.cookie, h.csrf, "")
	if addTagRec.Code != http.StatusOK {
		t.Fatalf("POST /tags status = %d body=%s", addTagRec.Code, addTagRec.Body.String())
	}
	rmTagRec := h.doJSON(http.MethodDelete, "/api/v1/leads/cnt_demo_001/tags", map[string]any{"tag": "demo_vip"}, h.cookie, h.csrf, "")
	if rmTagRec.Code != http.StatusOK {
		t.Fatalf("DELETE /tags status = %d body=%s", rmTagRec.Code, rmTagRec.Body.String())
	}

	csvRec := h.doJSON(http.MethodGet, "/api/v1/leads/export.csv", nil, h.cookie, "", "")
	if csvRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/leads/export.csv status = %d", csvRec.Code)
	}
	csvRows, err := csv.NewReader(bytes.NewReader(csvRec.Body.Bytes())).ReadAll()
	if err != nil || len(csvRows) != 6 { // header + 5 leads
		t.Fatalf("CSV rows = %d err=%v, want 6", len(csvRows), err)
	}

	// GDPR erase rejects Bearer 403 and succeeds with Cookie + CSRF + DELETE phrase.
	gdprBearer := h.doJSON(http.MethodDelete, "/api/v1/leads/cnt_demo_005", map[string]any{"confirm_phrase": "DELETE"}, nil, "", h.bearer)
	if gdprBearer.Code != http.StatusForbidden {
		t.Fatalf("GDPR erase with bearer status = %d, want 403", gdprBearer.Code)
	}
	gdprOK := h.doJSON(http.MethodDelete, "/api/v1/leads/cnt_demo_005", map[string]any{"confirm_phrase": "DELETE"}, h.cookie, h.csrf, "")
	if gdprOK.Code != http.StatusOK {
		t.Fatalf("GDPR erase status = %d body=%s", gdprOK.Code, gdprOK.Body.String())
	}

	dlqListRec := h.doJSON(http.MethodGet, "/api/v1/outbox/dlq", nil, h.cookie, "", "")
	if dlqListRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/outbox/dlq status = %d", dlqListRec.Code)
	}
	var dlqList struct {
		Items []webui.CRMOutboxDLQItem `json:"items"`
	}
	_ = json.Unmarshal(dlqListRec.Body.Bytes(), &dlqList)
	if len(dlqList.Items) != 1 {
		t.Fatalf("DLQ items = %d, want 1", len(dlqList.Items))
	}

	replayRec := h.doJSON(http.MethodPost, "/api/v1/outbox/dlq/dlq_demo_001/replay", map[string]any{}, h.cookie, h.csrf, "")
	if replayRec.Code != http.StatusOK {
		t.Fatalf("POST /dlq/replay status = %d body=%s", replayRec.Code, replayRec.Body.String())
	}
	var replayed webui.CRMOutboxDLQItem
	_ = json.Unmarshal(replayRec.Body.Bytes(), &replayed)
	if replayed.Status != "pending" {
		t.Fatalf("replayed DLQ status = %q, want pending", replayed.Status)
	}
}

func TestStudioDarkCSSAndThemeModule(t *testing.T) {
	darkCSS, err := os.ReadFile(filepath.Join("static", "studio_dark.css"))
	if err != nil {
		t.Fatalf("read static/studio_dark.css: %v", err)
	}
	if len(darkCSS) >= 4096 {
		t.Fatalf("studio_dark.css len = %d bytes, want < 4096", len(darkCSS))
	}
	for _, token := range []string{`[data-theme="dark"]`, "#16171a", "#1f2126", "#2b2e36", "#f3f4f6", "#9ca3af", "#ffdd2d"} {
		if !strings.Contains(string(darkCSS), token) {
			t.Errorf("studio_dark.css missing expected token %q", token)
		}
	}

	themeJS, err := os.ReadFile(filepath.Join("static", "app", "theme.mjs"))
	if err != nil {
		t.Fatalf("read static/app/theme.mjs: %v", err)
	}
	src := string(themeJS)
	for _, sym := range []string{"initStudioTheme", "getStudioTheme", "toggleStudioTheme", "ThemeToggleButton", "timcp_studio_theme", "prefers-color-scheme: dark", "setAttribute"} {
		if !strings.Contains(src, sym) {
			t.Errorf("static/app/theme.mjs missing expected symbol %q", sym)
		}
	}
}
