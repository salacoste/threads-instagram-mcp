package webui_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/confirm"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/drafts"
	"github.com/salacoste/threads-instagram-mcp/internal/jobs"
	"github.com/salacoste/threads-instagram-mcp/internal/ops"
)

func TestWebUI_Calendar_DraftAndScheduledOpReschedule(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "daemon"})
	cookie, csrf := h.daemonLogin()
	ctx := context.Background()

	// Seed a local draft.
	d, err := h.draftStore.Save(ctx, drafts.Draft{
		PrincipalID: "local",
		Platform:    drafts.PlatformThreads,
		Account:     "acc_1",
		Status:      drafts.StatusReady,
		Title:       "Launch Thread",
		Payload:     json.RawMessage(`{"text":"Launching v1.4.0 soon!"}`),
	})
	if err != nil {
		t.Fatalf("draftStore.Save: %v", err)
	}

	// Seed a SCHEDULED operation via StudioDecider.
	op, err := h.opsSvc.Prepare(ctx, ops.PrepareInput{
		Principal: "local",
		AccountID: "acc_1",
		Intent:    domain.PostIntent{Text: "Scheduled announcement"},
		Preview:   "Scheduled announcement",
	})
	if err != nil {
		t.Fatalf("ops.Prepare: %v", err)
	}
	schedAt1 := h.clk.Now().Add(4 * time.Hour)
	_, oldJobID, err := h.decider.Decide(ctx, confirm.StudioDecision{
		OpID:           op.ID,
		PrincipalID:    "local",
		SessionID:      "sess_init",
		ExpectedDigest: op.PayloadDigest,
		Decision:       "schedule",
		ScheduleAt:     schedAt1,
	})
	if err != nil {
		t.Fatalf("StudioDecider.Decide(schedule): %v", err)
	}

	// 1. GET /api/v1/calendar returns scheduled op in items and unscheduled draft in unscheduled_drafts.
	calRec := h.doJSON(http.MethodGet, "http://127.0.0.1:8765/api/v1/calendar", nil, cookie, "", "")
	if calRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/calendar status = %d body=%s", calRec.Code, calRec.Body.String())
	}
	var calOut struct {
		Items             []map[string]any `json:"items"`
		UnscheduledDrafts []map[string]any `json:"unscheduled_drafts"`
	}
	if err := json.Unmarshal(calRec.Body.Bytes(), &calOut); err != nil {
		t.Fatalf("unmarshal calendar: %v", err)
	}
	if len(calOut.Items) != 1 || len(calOut.UnscheduledDrafts) != 1 {
		t.Fatalf("calendar counts: items=%d unscheduled=%d, want 1 & 1", len(calOut.Items), len(calOut.UnscheduledDrafts))
	}

	// 2. Drag-and-drop reschedule draft -> updates target_schedule_at.
	newDraftTime := h.clk.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	draftResched := h.doJSON(http.MethodPatch, "http://127.0.0.1:8765/api/v1/calendar/items/"+d.ID+"/reschedule", map[string]any{
		"kind":        "draft",
		"schedule_at": newDraftTime,
	}, cookie, csrf, "")
	if draftResched.Code != http.StatusOK {
		t.Fatalf("reschedule draft status = %d body=%s", draftResched.Code, draftResched.Body.String())
	}
	reloadedDraft, err := h.draftStore.Get(ctx, "local", d.ID)
	if err != nil || reloadedDraft.TargetScheduleAt != newDraftTime {
		t.Fatalf("reloaded draft target_schedule_at = %q, want %q (err=%v)", reloadedDraft.TargetScheduleAt, newDraftTime, err)
	}

	// 3. Bearer token CANNOT reschedule a SCHEDULED operation (403 human_session_required).
	newOpTime := h.clk.Now().Add(72 * time.Hour).UTC().Format(time.RFC3339)
	bearerOpResched := h.doJSON(http.MethodPatch, "http://127.0.0.1:8765/api/v1/calendar/items/"+op.ID+"/reschedule", map[string]any{
		"kind":            "operation",
		"schedule_at":     newOpTime,
		"expected_digest": op.PayloadDigest,
	}, nil, "", h.daemonTok)
	if bearerOpResched.Code != http.StatusForbidden {
		t.Fatalf("bearer reschedule op status = %d, want 403", bearerOpResched.Code)
	}

	// 4. Exceeding 60-day Threads horizon -> 400 invalid_argument.
	tooFar := h.clk.Now().Add(65 * 24 * time.Hour).UTC().Format(time.RFC3339)
	horizonRec := h.doJSON(http.MethodPatch, "http://127.0.0.1:8765/api/v1/calendar/items/"+op.ID+"/reschedule", map[string]any{
		"kind":            "operation",
		"schedule_at":     tooFar,
		"expected_digest": op.PayloadDigest,
	}, cookie, csrf, "")
	if horizonRec.Code != http.StatusBadRequest {
		t.Fatalf("beyond horizon reschedule status = %d body=%s, want 400", horizonRec.Code, horizonRec.Body.String())
	}

	// 5. Valid human cookie+CSRF+digest reschedule cancels old job & enqueues fresh job with new ScheduledGrant.
	okResched := h.doJSON(http.MethodPatch, "http://127.0.0.1:8765/api/v1/calendar/items/"+op.ID+"/reschedule", map[string]any{
		"kind":            "operation",
		"schedule_at":     newOpTime,
		"expected_digest": op.PayloadDigest,
	}, cookie, csrf, "")
	if okResched.Code != http.StatusOK {
		t.Fatalf("reschedule op status = %d body=%s, want 200", okResched.Code, okResched.Body.String())
	}
	var resOut struct {
		JobID       string `json:"job_id"`
		ScheduledAt string `json:"scheduled_at"`
	}
	_ = json.Unmarshal(okResched.Body.Bytes(), &resOut)
	if resOut.JobID == "" || jobs.JobID(resOut.JobID) == oldJobID {
		t.Fatalf("expected new distinct job_id, got %q (old=%q)", resOut.JobID, oldJobID)
	}
	oldRec, err := h.sched.Get(ctx, oldJobID)
	if err != nil || oldRec.State != jobs.StateCancelled {
		t.Fatalf("old job state = %s err=%v, want cancelled", oldRec.State, err)
	}
}
