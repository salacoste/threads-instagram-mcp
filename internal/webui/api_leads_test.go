package webui_test

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
	"github.com/salacoste/threads-instagram-mcp/internal/webui"
)

type fakeLeadService struct {
	mu         sync.Mutex
	leads      map[string]webui.CRMLead
	exportRows map[string][]webui.CRMLeadExportRow
	dlq        map[string]struct {
		principalID string
		item        webui.CRMOutboxDLQItem
	}
}

func newFakeLeadService() *fakeLeadService {
	return &fakeLeadService{
		leads:      make(map[string]webui.CRMLead),
		exportRows: make(map[string][]webui.CRMLeadExportRow),
		dlq: make(map[string]struct {
			principalID string
			item        webui.CRMOutboxDLQItem
		}),
	}
}

func (f *fakeLeadService) seedLead(lead webui.CRMLead) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.leads[lead.ContactID] = lead
}

func (f *fakeLeadService) seedDLQ(principalID string, item webui.CRMOutboxDLQItem) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dlq[item.ID] = struct {
		principalID string
		item        webui.CRMOutboxDLQItem
	}{principalID: principalID, item: item}
}

func (f *fakeLeadService) ListLeads(_ context.Context, principalID string, filter webui.CRMLeadFilter) (webui.CRMLeadPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var items []webui.CRMLead
	for _, l := range f.leads {
		if l.PrincipalID != principalID {
			continue
		}
		if filter.Account != "" && l.AccountID != filter.Account {
			continue
		}
		if filter.Tag != "" && !slices.Contains(l.Tags, filter.Tag) {
			continue
		}
		if filter.HasEmail != nil && l.HasEmail != *filter.HasEmail {
			continue
		}
		if filter.ConsentOnly && l.ConsentAt == "" {
			continue
		}
		items = append(items, l)
	}
	return webui.CRMLeadPage{Items: items, Total: len(items)}, nil
}

func (f *fakeLeadService) GetLead(_ context.Context, principalID, contactID string) (webui.CRMLead, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.leads[contactID]
	if !ok || l.PrincipalID != principalID {
		return webui.CRMLead{}, errs.New(errs.CodeNotFound, "contact not found")
	}
	return l, nil
}

func (f *fakeLeadService) EraseContactGDPR(_ context.Context, principalID, contactID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.leads[contactID]
	if !ok || l.PrincipalID != principalID {
		return errs.New(errs.CodeNotFound, "contact not found")
	}
	delete(f.leads, contactID)
	return nil
}

func (f *fakeLeadService) AddContactTag(_ context.Context, principalID, contactID, tag string) (webui.CRMLead, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.leads[contactID]
	if !ok || l.PrincipalID != principalID {
		return webui.CRMLead{}, errs.New(errs.CodeNotFound, "contact not found")
	}
	if !slices.Contains(l.Tags, tag) {
		l.Tags = append(l.Tags, tag)
	}
	f.leads[contactID] = l
	return l, nil
}

func (f *fakeLeadService) RemoveContactTag(_ context.Context, principalID, contactID, tag string) (webui.CRMLead, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.leads[contactID]
	if !ok || l.PrincipalID != principalID {
		return webui.CRMLead{}, errs.New(errs.CodeNotFound, "contact not found")
	}
	var kept []string
	for _, existing := range l.Tags {
		if existing != tag {
			kept = append(kept, existing)
		}
	}
	l.Tags = kept
	f.leads[contactID] = l
	return l, nil
}

func (f *fakeLeadService) ListLeadsForExport(_ context.Context, principalID string, _ webui.CRMLeadFilter) ([]webui.CRMLeadExportRow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exportRows[principalID], nil
}

func (f *fakeLeadService) ListOutboxDLQ(_ context.Context, principalID string, _ int) ([]webui.CRMOutboxDLQItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []webui.CRMOutboxDLQItem
	for _, entry := range f.dlq {
		if entry.principalID == principalID {
			out = append(out, entry.item)
		}
	}
	return out, nil
}

func (f *fakeLeadService) ReplayOutboxDLQ(_ context.Context, principalID, itemID string) (webui.CRMOutboxDLQItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	entry, ok := f.dlq[itemID]
	if !ok || entry.principalID != principalID {
		return webui.CRMOutboxDLQItem{}, errs.New(errs.CodeNotFound, "dlq item not found")
	}
	entry.item.Status = "pending"
	entry.item.Attempts = 0
	f.dlq[itemID] = entry
	return entry.item, nil
}

func TestWebUI_Leads_DoubleOptInGate404(t *testing.T) {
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
			var svc webui.CRMLeadService
			if !tc.nilSvc {
				svc = newFakeLeadService()
			}
			h.srv.RegisterCRMLeadRoutes(h.mux, svc, webui.CRMRouteConfig{
				EnableIGDM:     tc.enableIGDM,
				EnableIGAutoDM: tc.enableIGAutoDM,
			})
			cookie, _ := h.daemonLogin()

			for _, path := range []string{"/api/v1/leads", "/api/v1/leads/export.csv", "/api/v1/outbox/dlq"} {
				rec := h.doJSON(http.MethodGet, "http://127.0.0.1:8765"+path, nil, cookie, "", "")
				if rec.Code != http.StatusNotFound {
					t.Errorf("GET %s status = %d, want 404", path, rec.Code)
				}
			}
		})
	}
}

func TestWebUI_Leads_GDPRDeletePhraseBearerAndReadOnly(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "daemon"})
	svc := newFakeLeadService()
	svc.seedLead(webui.CRMLead{
		ContactID:   "cnt_001",
		PrincipalID: "local",
		AccountID:   "ig_1",
		MaskedEmail: "alice@example.com",
		HasEmail:    true,
		ConsentAt:   "2026-12-29T10:00:00Z",
		Tags:        []string{"vip"},
	})
	svc.seedDLQ("local", webui.CRMOutboxDLQItem{
		ID:          "obx_001",
		TargetURL:   "https://hooks.example.test/leads",
		EventType:   "lead.captured",
		Status:      "dead_letter",
		Attempts:    8,
		MaxAttempts: 8,
		LastError:   "502 bad gateway",
	})
	h.srv.RegisterCRMLeadRoutes(h.mux, svc, webui.CRMRouteConfig{EnableIGDM: true, EnableIGAutoDM: true})
	cookie, csrf := h.daemonLogin()

	// Bearer token rejected (403) on GDPR delete and DLQ replay.
	bearerDel := h.doJSON(http.MethodDelete, "http://127.0.0.1:8765/api/v1/leads/cnt_001", map[string]any{
		"confirm_phrase": "DELETE",
	}, nil, "", h.daemonTok)
	if bearerDel.Code != http.StatusForbidden {
		t.Fatalf("bearer GDPR delete status = %d, want 403", bearerDel.Code)
	}
	bearerReplay := h.doJSON(http.MethodPost, "http://127.0.0.1:8765/api/v1/outbox/dlq/obx_001/replay", nil, nil, "", h.daemonTok)
	if bearerReplay.Code != http.StatusForbidden {
		t.Fatalf("bearer DLQ replay status = %d, want 403", bearerReplay.Code)
	}

	// Missing or wrong confirmation phrase -> 403.
	badPhrase := h.doJSON(http.MethodDelete, "http://127.0.0.1:8765/api/v1/leads/cnt_001", map[string]any{
		"confirm_phrase": "delete",
	}, cookie, csrf, "")
	if badPhrase.Code != http.StatusForbidden {
		t.Fatalf("wrong phrase GDPR delete status = %d, want 403", badPhrase.Code)
	}

	// Exact phrase "DELETE" -> 200 and contact erased.
	okDel := h.doJSON(http.MethodDelete, "http://127.0.0.1:8765/api/v1/leads/cnt_001", map[string]any{
		"confirm_phrase": "DELETE",
	}, cookie, csrf, "")
	if okDel.Code != http.StatusOK {
		t.Fatalf("GDPR delete status = %d body=%s, want 200", okDel.Code, okDel.Body.String())
	}
	afterGet := h.doJSON(http.MethodGet, "http://127.0.0.1:8765/api/v1/leads/cnt_001", nil, cookie, "", "")
	if afterGet.Code != http.StatusNotFound {
		t.Fatalf("GET erased contact status = %d, want 404", afterGet.Code)
	}

	// Readonly mode rejects mutations.
	hRO := newStudioHarness(t, harnessOpts{mode: "daemon", readOnly: true})
	hRO.srv.RegisterCRMLeadRoutes(hRO.mux, svc, webui.CRMRouteConfig{EnableIGDM: true, EnableIGAutoDM: true, ReadOnly: true})
	cookieRO, csrfRO := hRO.daemonLogin()
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodDelete, "/api/v1/leads/cnt_001", map[string]any{"confirm_phrase": "DELETE"}},
		{http.MethodPost, "/api/v1/leads/cnt_001/tags", map[string]any{"tag": "new"}},
		{http.MethodDelete, "/api/v1/leads/cnt_001/tags", map[string]any{"tag": "vip"}},
		{http.MethodPost, "/api/v1/outbox/dlq/obx_001/replay", nil},
	} {
		rec := hRO.doJSON(tc.method, "http://127.0.0.1:8765"+tc.path, tc.body, cookieRO, csrfRO, "")
		if rec.Code != http.StatusForbidden {
			t.Errorf("readonly %s %s status = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}
}

func TestWebUI_Leads_CSVFormulaNeutralizationTagsDLQAndCrossPrincipal404(t *testing.T) {
	h := newStudioHarness(t, harnessOpts{mode: "remote"})
	svc := newFakeLeadService()
	svc.seedLead(webui.CRMLead{
		ContactID:   "cnt_alice",
		PrincipalID: "prn_alice",
		AccountID:   "ig_alice",
		MaskedEmail: "alice@example.com",
		HasEmail:    true,
		ConsentAt:   "2026-12-29T10:00:00Z",
		Tags:        []string{"guide"},
	})
	svc.exportRows["prn_alice"] = []webui.CRMLeadExportRow{
		{
			ContactID:     "cnt_alice",
			AccountID:     "ig_alice",
			Handle:        "=CMD()|' /C calc'!A0",
			Email:         "+attacker@example.com",
			ConsentAt:     "2026-12-29T10:00:00Z",
			ConsentSource: "dm_flow",
			ConsentFlowID: "flw_001",
			Tags:          []string{"-danger", "@sum(A1)"},
			CreatedAt:     "2026-12-29T10:00:00Z",
		},
	}
	svc.seedDLQ("prn_alice", webui.CRMOutboxDLQItem{
		ID:          "obx_alice",
		TargetURL:   "https://hooks.example.test/n8n",
		EventType:   "lead.captured",
		Status:      "dead_letter",
		Attempts:    8,
		MaxAttempts: 8,
	})
	h.srv.RegisterCRMLeadRoutes(h.mux, svc, webui.CRMRouteConfig{EnableIGDM: true, EnableIGAutoDM: true})

	cookieAlice, csrfAlice := h.remoteLogin("prn_alice", "alice")
	cookieBob, csrfBob := h.remoteLogin("prn_bob", "bob")

	// List leads masks raw email and marks handle untrusted.
	listRec := h.doJSON(http.MethodGet, "https://studio.example.test/api/v1/leads?consent_only=true&has_email=true", nil, cookieAlice, "", "")
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/leads status = %d, want 200", listRec.Code)
	}
	var page webui.CRMLeadPage
	_ = json.Unmarshal(listRec.Body.Bytes(), &page)
	if len(page.Items) != 1 || page.Items[0].MaskedEmail != "a***@example.com" || !page.Items[0].Handle.Untrusted {
		t.Fatalf("unexpected leads page: %+v", page)
	}

	// Tag add & remove.
	addTag := h.doJSON(http.MethodPost, "https://studio.example.test/api/v1/leads/cnt_alice/tags", map[string]any{"tag": "hot"}, cookieAlice, csrfAlice, "")
	if addTag.Code != http.StatusOK {
		t.Fatalf("POST tag status = %d, want 200", addTag.Code)
	}
	var afterAdd webui.CRMLead
	_ = json.Unmarshal(addTag.Body.Bytes(), &afterAdd)
	if !slices.Contains(afterAdd.Tags, "hot") {
		t.Fatalf("expected tag 'hot' added, got %v", afterAdd.Tags)
	}

	rmTag := h.doJSON(http.MethodDelete, "https://studio.example.test/api/v1/leads/cnt_alice/tags", map[string]any{"tag": "hot"}, cookieAlice, csrfAlice, "")
	if rmTag.Code != http.StatusOK {
		t.Fatalf("DELETE tag status = %d, want 200", rmTag.Code)
	}
	var afterRm webui.CRMLead
	_ = json.Unmarshal(rmTag.Body.Bytes(), &afterRm)
	if slices.Contains(afterRm.Tags, "hot") {
		t.Fatalf("expected tag 'hot' removed, got %v", afterRm.Tags)
	}

	// CSV export headers & formula neutralization.
	csvRec := h.doJSON(http.MethodGet, "https://studio.example.test/api/v1/leads/export.csv", nil, cookieAlice, "", "")
	if csvRec.Code != http.StatusOK {
		t.Fatalf("GET export.csv status = %d, want 200", csvRec.Code)
	}
	if ct := csvRec.Header().Get("Content-Type"); ct != "text/csv; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want text/csv; charset=utf-8", ct)
	}
	if cd := csvRec.Header().Get("Content-Disposition"); cd != `attachment; filename="crm-leads.csv"` {
		t.Fatalf("Content-Disposition = %q, want attachment; filename=\"crm-leads.csv\"", cd)
	}
	records, err := csv.NewReader(strings.NewReader(csvRec.Body.String())).ReadAll()
	if err != nil || len(records) != 2 {
		t.Fatalf("parse CSV: err=%v rows=%d", err, len(records))
	}
	row := records[1]
	if !strings.HasPrefix(row[2], "'=CMD()") {
		t.Errorf("handle cell not neutralized: %q", row[2])
	}
	if !strings.HasPrefix(row[3], "'+attacker@example.com") {
		t.Errorf("email cell not neutralized: %q", row[3])
	}
	if !strings.HasPrefix(row[7], "'-danger;@sum(A1)") {
		t.Errorf("tags cell not neutralized: %q", row[7])
	}

	// DLQ list & replay happy path.
	dlqList := h.doJSON(http.MethodGet, "https://studio.example.test/api/v1/outbox/dlq", nil, cookieAlice, "", "")
	if dlqList.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/outbox/dlq status = %d, want 200", dlqList.Code)
	}
	dlqReplay := h.doJSON(http.MethodPost, "https://studio.example.test/api/v1/outbox/dlq/obx_alice/replay", nil, cookieAlice, csrfAlice, "")
	if dlqReplay.Code != http.StatusOK {
		t.Fatalf("POST replay status = %d body=%s, want 200", dlqReplay.Code, dlqReplay.Body.String())
	}
	var replayed webui.CRMOutboxDLQItem
	_ = json.Unmarshal(dlqReplay.Body.Bytes(), &replayed)
	if replayed.Status != "pending" {
		t.Fatalf("expected replayed status=pending, got %q", replayed.Status)
	}

	// Cross-principal 404 isolation for Bob.
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/leads/cnt_alice", nil},
		{http.MethodDelete, "/api/v1/leads/cnt_alice", map[string]any{"confirm_phrase": "DELETE"}},
		{http.MethodPost, "/api/v1/leads/cnt_alice/tags", map[string]any{"tag": "x"}},
		{http.MethodDelete, "/api/v1/leads/cnt_alice/tags", map[string]any{"tag": "guide"}},
		{http.MethodPost, "/api/v1/outbox/dlq/obx_alice/replay", nil},
	} {
		rec := h.doJSON(tc.method, "https://studio.example.test"+tc.path, tc.body, cookieBob, csrfBob, "")
		if rec.Code != http.StatusNotFound {
			t.Errorf("cross-principal %s %s status = %d, want 404", tc.method, tc.path, rec.Code)
		}
	}
}
