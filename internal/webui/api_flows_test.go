package webui_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/webui"
)

type fakeFlowService struct {
	mu       sync.Mutex
	seq      int
	flows    map[string]webui.CRMFlow
	sessions map[string][]webui.CRMFlowSession
}

func newFakeFlowService() *fakeFlowService {
	return &fakeFlowService{
		flows:    make(map[string]webui.CRMFlow),
		sessions: make(map[string][]webui.CRMFlowSession),
	}
}

func (f *fakeFlowService) ListFlows(_ context.Context, principalID string) ([]webui.CRMFlow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []webui.CRMFlow
	for _, fl := range f.flows {
		if fl.PrincipalID == principalID {
			out = append(out, fl)
		}
	}
	return out, nil
}

func (f *fakeFlowService) GetFlow(_ context.Context, principalID, flowID string) (webui.CRMFlow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.flows[flowID]
	if !ok || fl.PrincipalID != principalID {
		return webui.CRMFlow{}, errs.New(errs.CodeNotFound, "flow not found")
	}
	return fl, nil
}

func (f *fakeFlowService) CreateFlow(_ context.Context, principalID string, in webui.CRMFlowUpsert) (webui.CRMFlow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	id := fmt.Sprintf("flw_%03d", f.seq)
	fl := webui.CRMFlow{
		ID:             id,
		PrincipalID:    principalID,
		AccountID:      in.AccountID,
		Name:           in.Name,
		TriggerKind:    in.TriggerKind,
		TriggerConfig:  in.TriggerConfig,
		Enabled:        false,
		HourlyCap:      in.HourlyCap,
		CurrentVersion: 1,
		EntryNodeID:    in.EntryNodeID,
		DAG:            in.DAG,
		CreatedAt:      "2026-12-29T12:00:00Z",
		UpdatedAt:      "2026-12-29T12:00:00Z",
	}
	f.flows[id] = fl
	return fl, nil
}

func (f *fakeFlowService) UpdateFlow(_ context.Context, principalID, flowID string, in webui.CRMFlowUpsert) (webui.CRMFlow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.flows[flowID]
	if !ok || fl.PrincipalID != principalID {
		return webui.CRMFlow{}, errs.New(errs.CodeNotFound, "flow not found")
	}
	fl.Name = in.Name
	fl.AccountID = in.AccountID
	fl.TriggerKind = in.TriggerKind
	fl.TriggerConfig = in.TriggerConfig
	fl.HourlyCap = in.HourlyCap
	fl.EntryNodeID = in.EntryNodeID
	fl.DAG = in.DAG
	fl.CurrentVersion++
	fl.UpdatedAt = "2026-12-29T12:05:00Z"
	f.flows[flowID] = fl
	return fl, nil
}

func (f *fakeFlowService) DeleteFlow(_ context.Context, principalID, flowID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.flows[flowID]
	if !ok || fl.PrincipalID != principalID {
		return errs.New(errs.CodeNotFound, "flow not found")
	}
	delete(f.flows, flowID)
	return nil
}

func (f *fakeFlowService) ValidateFlow(_ context.Context, principalID, flowID string, _ json.RawMessage) (webui.CRMFlowValidationResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.flows[flowID]
	if !ok || fl.PrincipalID != principalID {
		return webui.CRMFlowValidationResult{}, errs.New(errs.CodeNotFound, "flow not found")
	}
	return webui.CRMFlowValidationResult{
		Valid:  true,
		Issues: []webui.CRMFlowValidationIssue{},
	}, nil
}

func (f *fakeFlowService) SimulateFlow(_ context.Context, principalID, flowID string, _ json.RawMessage, events []webui.CRMFlowSimEvent) (webui.CRMFlowSimResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.flows[flowID]
	if !ok || fl.PrincipalID != principalID {
		return webui.CRMFlowSimResult{}, errs.New(errs.CodeNotFound, "flow not found")
	}
	steps := make([]webui.CRMFlowSimStep, 0, len(events))
	for i, ev := range events {
		steps = append(steps, webui.CRMFlowSimStep{
			Step:        i + 1,
			NodeID:      fmt.Sprintf("n%d", i+1),
			NodeType:    ev.Kind,
			Status:      "ok",
			PolicyCheck: "standard_24h_open",
		})
	}
	return webui.CRMFlowSimResult{
		FinalStatus:     "completed",
		Steps:           steps,
		WebhookJSON:     []json.RawMessage{json.RawMessage(`{"event":"lead.captured","flow_id":"` + flowID + `"}`)},
		MetaCalls:       0,
		OutboxHTTPCalls: 0,
	}, nil
}

func (f *fakeFlowService) SetFlowEnabled(_ context.Context, principalID, flowID string, enabled bool) (webui.CRMFlow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.flows[flowID]
	if !ok || fl.PrincipalID != principalID {
		return webui.CRMFlow{}, errs.New(errs.CodeNotFound, "flow not found")
	}
	fl.Enabled = enabled
	f.flows[flowID] = fl
	return fl, nil
}

func (f *fakeFlowService) ListFlowSessions(_ context.Context, principalID, flowID string, _ int) ([]webui.CRMFlowSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fl, ok := f.flows[flowID]
	if !ok || fl.PrincipalID != principalID {
		return nil, errs.New(errs.CodeNotFound, "flow not found")
	}
	return f.sessions[flowID], nil
}

func TestWebUI_Flows_DoubleOptInGate404(t *testing.T) {
	cases := []struct {
		name           string
		enableIGDM     bool
		enableIGAutoDM bool
		nilSvc         bool
	}{
		{name: "both_disabled", enableIGDM: false, enableIGAutoDM: false},
		{name: "dm_only", enableIGDM: true, enableIGAutoDM: false},
		{name: "autodm_only", enableIGDM: false, enableIGAutoDM: true},
		{name: "nil_service", enableIGDM: true, enableIGAutoDM: true, nilSvc: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newStudioHarness(t, harnessOpts{mode: "daemon"})
			var svc webui.CRMFlowService
			if !tc.nilSvc {
				svc = newFakeFlowService()
			}
			h.srv.RegisterCRMFlowRoutes(h.mux, svc, webui.CRMRouteConfig{
				EnableIGDM:     tc.enableIGDM,
				EnableIGAutoDM: tc.enableIGAutoDM,
			})
			cookie, csrf := h.daemonLogin()

			rec := h.doJSON(http.MethodGet, "http://127.0.0.1:8765/api/v1/flows", nil, cookie, csrf, "")
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET /api/v1/flows status = %d, want 404", rec.Code)
			}
			recPost := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/flows", map[string]any{
				"name": "Test", "trigger_kind": "comment_keyword",
			}, cookie, csrf, "")
			if recPost.Code != http.StatusNotFound {
				t.Fatalf("POST /api/v1/flows status = %d, want 404", recPost.Code)
			}
		})
	}
}

func TestWebUI_Flows_CSRFAndBearerRejectionOnToggleAndDelete(t *testing.T) {
	// Daemon mode checks.
	h := newStudioHarness(t, harnessOpts{mode: "daemon"})
	svc := newFakeFlowService()
	h.srv.RegisterCRMFlowRoutes(h.mux, svc, webui.CRMRouteConfig{EnableIGDM: true, EnableIGAutoDM: true})
	cookie, csrf := h.daemonLogin()

	// Missing CSRF on POST /api/v1/flows -> 403.
	noCSRF := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/flows", map[string]any{
		"name": "Lead Magnet", "trigger_kind": "comment_keyword", "account_id": "acc_1",
	}, cookie, "", "")
	if noCSRF.Code != http.StatusForbidden {
		t.Fatalf("POST without CSRF status = %d, want 403", noCSRF.Code)
	}

	// Create flow with valid cookie + CSRF -> 201, enabled=false.
	createdRec := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/flows", map[string]any{
		"name": "Lead Magnet", "trigger_kind": "comment_keyword", "account_id": "acc_1", "entry_node_id": "n1",
	}, cookie, csrf, "")
	if createdRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/flows status = %d body=%s, want 201", createdRec.Code, createdRec.Body.String())
	}
	var created webui.CRMFlow
	if err := json.Unmarshal(createdRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}
	if created.Enabled {
		t.Fatalf("expected newly created flow to default enabled=false")
	}

	// Daemon Bearer token MUST be rejected with 403 on /toggle and DELETE.
	bearerToggle := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/flows/"+created.ID+"/toggle", map[string]any{
		"enabled": true, "confirm": true,
	}, nil, "", h.daemonTok)
	if bearerToggle.Code != http.StatusForbidden {
		t.Fatalf("daemon bearer /toggle status = %d, want 403", bearerToggle.Code)
	}
	bearerDel := h.doJSON(http.MethodDelete, "http://127.0.0.1:8765/api/v1/flows/"+created.ID, map[string]any{
		"confirm_phrase": "DELETE",
	}, nil, "", h.daemonTok)
	if bearerDel.Code != http.StatusForbidden {
		t.Fatalf("daemon bearer DELETE flow status = %d, want 403", bearerDel.Code)
	}

	// Cookie without confirm=true -> 403.
	noConfirm := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/flows/"+created.ID+"/toggle", map[string]any{
		"enabled": true, "confirm": false,
	}, cookie, csrf, "")
	if noConfirm.Code != http.StatusForbidden {
		t.Fatalf("toggle without confirm status = %d, want 403", noConfirm.Code)
	}

	// Cookie + CSRF + confirm=true -> 200 enabled=true.
	okToggle := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/flows/"+created.ID+"/toggle", map[string]any{
		"enabled": true, "confirm": true,
	}, cookie, csrf, "")
	if okToggle.Code != http.StatusOK {
		t.Fatalf("toggle status = %d body=%s, want 200", okToggle.Code, okToggle.Body.String())
	}
	var toggled webui.CRMFlow
	_ = json.Unmarshal(okToggle.Body.Bytes(), &toggled)
	if !toggled.Enabled {
		t.Fatalf("expected toggled flow enabled=true")
	}

	// Remote OAuth Bearer token MUST also be rejected with 403 on /toggle.
	hRemote := newStudioHarness(t, harnessOpts{mode: "remote"})
	svcRemote := newFakeFlowService()
	hRemote.srv.RegisterCRMFlowRoutes(hRemote.mux, svcRemote, webui.CRMRouteConfig{EnableIGDM: true, EnableIGAutoDM: true})
	flR, _ := svcRemote.CreateFlow(context.Background(), "prn_alice", webui.CRMFlowUpsert{
		Name: "Remote Flow", TriggerKind: "dm_keyword", HourlyCap: 200,
	})
	remoteBearerToggle := hRemote.doJSON(http.MethodPost, "https://studio.example.test/api/v1/flows/"+flR.ID+"/toggle", map[string]any{
		"enabled": true, "confirm": true,
	}, nil, "", "oauth_bearer_alice")
	if remoteBearerToggle.Code != http.StatusForbidden {
		t.Fatalf("remote OAuth bearer /toggle status = %d, want 403", remoteBearerToggle.Code)
	}
}

func TestWebUI_Flows_ReadOnlyRejected(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "daemon", readOnly: true})
	svc := newFakeFlowService()
	fl, _ := svc.CreateFlow(context.Background(), "local", webui.CRMFlowUpsert{
		Name: "Existing", TriggerKind: "comment_keyword", HourlyCap: 100,
	})
	h.srv.RegisterCRMFlowRoutes(h.mux, svc, webui.CRMRouteConfig{EnableIGDM: true, EnableIGAutoDM: true, ReadOnly: true})
	cookie, csrf := h.daemonLogin()

	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/flows", map[string]any{"name": "New", "trigger_kind": "dm_keyword"}},
		{http.MethodPut, "/api/v1/flows/" + fl.ID, map[string]any{"name": "Edit", "trigger_kind": "dm_keyword"}},
		{http.MethodPost, "/api/v1/flows/" + fl.ID + "/toggle", map[string]any{"enabled": true, "confirm": true}},
		{http.MethodDelete, "/api/v1/flows/" + fl.ID, map[string]any{"confirm_phrase": "DELETE"}},
	} {
		rec := h.doJSON(tc.method, "http://127.0.0.1:8765"+tc.path, tc.body, cookie, csrf, "")
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s %s in readonly mode status = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}
}

func TestWebUI_Flows_CRUDValidateSimulateSessionsAndCrossPrincipal404(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "remote"})
	svc := newFakeFlowService()
	h.srv.RegisterCRMFlowRoutes(h.mux, svc, webui.CRMRouteConfig{EnableIGDM: true, EnableIGAutoDM: true})

	cookieAlice, csrfAlice := h.remoteLogin("prn_alice", "alice")
	cookieBob, csrfBob := h.remoteLogin("prn_bob", "bob")

	// Alice creates flow.
	createRec := h.doJSON(http.MethodPost, "https://studio.example.test/api/v1/flows", map[string]any{
		"name":          "Reels Guide",
		"account_id":    "ig_alice",
		"trigger_kind":  "comment_keyword",
		"hourly_cap":    150,
		"entry_node_id": "n1",
		"dag":           map[string]any{"nodes": []any{map[string]any{"id": "n1", "type": "send"}}},
	}, cookieAlice, csrfAlice, "")
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body=%s, want 201", createRec.Code, createRec.Body.String())
	}
	var fl webui.CRMFlow
	_ = json.Unmarshal(createRec.Body.Bytes(), &fl)

	// Alice updates flow -> version bumps to 2.
	updRec := h.doJSON(http.MethodPut, "https://studio.example.test/api/v1/flows/"+fl.ID, map[string]any{
		"name":          "Reels Guide v2",
		"account_id":    "ig_alice",
		"trigger_kind":  "comment_keyword",
		"hourly_cap":    200,
		"entry_node_id": "n1",
	}, cookieAlice, csrfAlice, "")
	if updRec.Code != http.StatusOK {
		t.Fatalf("update status = %d, want 200", updRec.Code)
	}
	var upd webui.CRMFlow
	_ = json.Unmarshal(updRec.Body.Bytes(), &upd)
	if upd.CurrentVersion != 2 {
		t.Fatalf("updated version = %d, want 2", upd.CurrentVersion)
	}

	// Validate happy path.
	valRec := h.doJSON(http.MethodPost, "https://studio.example.test/api/v1/flows/"+fl.ID+"/validate", map[string]any{}, cookieAlice, csrfAlice, "")
	if valRec.Code != http.StatusOK {
		t.Fatalf("validate status = %d, want 200", valRec.Code)
	}
	var valOut webui.CRMFlowValidationResult
	_ = json.Unmarshal(valRec.Body.Bytes(), &valOut)
	if !valOut.Valid {
		t.Fatalf("expected valid=true, got %+v", valOut)
	}

	// Simulate happy path (0 Meta calls, 0 outbox HTTP calls).
	simRec := h.doJSON(http.MethodPost, "https://studio.example.test/api/v1/flows/"+fl.ID+"/simulate", map[string]any{
		"events": []map[string]any{
			{"kind": "comment", "text": "GUIDE"},
			{"kind": "quick_reply", "payload": "tim_qr:flw_001:n2:yes"},
		},
	}, cookieAlice, csrfAlice, "")
	if simRec.Code != http.StatusOK {
		t.Fatalf("simulate status = %d body=%s, want 200", simRec.Code, simRec.Body.String())
	}
	var simOut webui.CRMFlowSimResult
	_ = json.Unmarshal(simRec.Body.Bytes(), &simOut)
	if simOut.FinalStatus != "completed" || len(simOut.Steps) != 2 || simOut.MetaCalls != 0 || simOut.OutboxHTTPCalls != 0 {
		t.Fatalf("unexpected simulate output: %+v", simOut)
	}

	// Sessions happy path: raw email is defense-in-depth masked and handle marked untrusted.
	svc.mu.Lock()
	svc.sessions[fl.ID] = []webui.CRMFlowSession{{
		ID:              "sess_1",
		FlowID:          fl.ID,
		FlowVersion:     2,
		ContactID:       "cnt_1",
		MaskedEmail:     "jane@example.com",
		CurrentNodeID:   "n2",
		Status:          "active",
		WindowExpiresAt: "2026-12-30T12:00:00Z",
	}}
	svc.mu.Unlock()

	sessRec := h.doJSON(http.MethodGet, "https://studio.example.test/api/v1/flows/"+fl.ID+"/sessions", nil, cookieAlice, "", "")
	if sessRec.Code != http.StatusOK {
		t.Fatalf("sessions status = %d, want 200", sessRec.Code)
	}
	var sessOut struct {
		Sessions []webui.CRMFlowSession `json:"sessions"`
	}
	_ = json.Unmarshal(sessRec.Body.Bytes(), &sessOut)
	if len(sessOut.Sessions) != 1 || sessOut.Sessions[0].MaskedEmail != "j***@example.com" || !sessOut.Sessions[0].ContactHandle.Untrusted {
		t.Fatalf("unexpected sessions output: %+v", sessOut.Sessions)
	}

	// Cross-principal isolation: Bob gets 404 on every endpoint for Alice's flow.
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/flows/" + fl.ID, nil},
		{http.MethodPut, "/api/v1/flows/" + fl.ID, map[string]any{"name": "Hijack", "trigger_kind": "dm_keyword"}},
		{http.MethodPost, "/api/v1/flows/" + fl.ID + "/validate", map[string]any{}},
		{http.MethodPost, "/api/v1/flows/" + fl.ID + "/simulate", map[string]any{"events": []map[string]any{{"kind": "dm", "text": "hi"}}}},
		{http.MethodPost, "/api/v1/flows/" + fl.ID + "/toggle", map[string]any{"enabled": true, "confirm": true}},
		{http.MethodGet, "/api/v1/flows/" + fl.ID + "/sessions", nil},
		{http.MethodDelete, "/api/v1/flows/" + fl.ID, map[string]any{"confirm_phrase": "DELETE"}},
	} {
		rec := h.doJSON(tc.method, "https://studio.example.test"+tc.path, tc.body, cookieBob, csrfBob, "")
		if rec.Code != http.StatusNotFound {
			t.Errorf("cross-principal %s %s status = %d, want 404", tc.method, tc.path, rec.Code)
		}
	}

	// Alice deletes flow with exact confirmation phrase -> 200.
	delBad := h.doJSON(http.MethodDelete, "https://studio.example.test/api/v1/flows/"+fl.ID, map[string]any{
		"confirm_phrase": "wrong",
	}, cookieAlice, csrfAlice, "")
	if delBad.Code != http.StatusForbidden {
		t.Fatalf("delete with wrong phrase status = %d, want 403", delBad.Code)
	}
	delOK := h.doJSON(http.MethodDelete, "https://studio.example.test/api/v1/flows/"+fl.ID, map[string]any{
		"confirm_phrase": "DELETE",
	}, cookieAlice, csrfAlice, "")
	if delOK.Code != http.StatusOK {
		t.Fatalf("delete with DELETE phrase status = %d body=%s, want 200", delOK.Code, delOK.Body.String())
	}
}
