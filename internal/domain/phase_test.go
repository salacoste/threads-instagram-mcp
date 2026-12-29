package domain_test

import (
	"testing"

	"github.com/salacoste/threads-instagram-mcp/internal/domain"
)

// T-01-06-12
// NFR-PROC-1 (seam contract)
func TestPhase_AllPhasesOrderAndNames(t *testing.T) {
	// Hand-written from STORY-01-06 / architecture section 9.2, in this order.
	want := []struct {
		phase domain.Phase
		name  string
	}{
		{domain.PREPARED, "PREPARED"},
		{domain.APPROVED, "APPROVED"},
		{domain.SCHEDULED, "SCHEDULED"},
		{domain.CONTAINER_CREATED, "CONTAINER_CREATED"},
		{domain.CONTAINER_READY, "CONTAINER_READY"},
		{domain.PUBLISHING, "PUBLISHING"},
		{domain.PUBLISHED, "PUBLISHED"},
		{domain.FAILED, "FAILED"},
		{domain.CANCELLED, "CANCELLED"},
		{domain.EXPIRED, "EXPIRED"},
		{domain.OUTCOME_UNKNOWN, "OUTCOME_UNKNOWN"},
		{domain.MISSED, "MISSED"},
	}

	got := domain.AllPhases()
	if len(got) != len(want) {
		t.Fatalf("AllPhases() has %d phases, want %d: %v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i] != w.phase {
			t.Errorf("AllPhases()[%d] = %q, want %q", i, got[i], w.phase)
		}
		if s := got[i].String(); s != w.name {
			t.Errorf("AllPhases()[%d].String() = %q, want %q", i, s, w.name)
		}
		if string(w.phase) != w.name {
			t.Errorf("constant %s has underlying value %q, want its own name", w.name, string(w.phase))
		}
	}
}

// fsmAllowedPairs is the literal 23-edge transition expectation table
// (19 from STORY-05-01 AC1 + SCHEDULED->MISSED from STORY-21-02 +
// SCHEDULED->CONTAINER_CREATED, CONTAINER_READY->CANCELLED, CONTAINER_READY->MISSED from STORY-29-04).
func fsmAllowedPairs() map[domain.Transition]bool {
	return map[domain.Transition]bool{
		{From: domain.PREPARED, To: domain.APPROVED}:  true,
		{From: domain.PREPARED, To: domain.CANCELLED}: true,
		{From: domain.PREPARED, To: domain.EXPIRED}:   true,

		{From: domain.APPROVED, To: domain.SCHEDULED}:         true,
		{From: domain.APPROVED, To: domain.CONTAINER_CREATED}: true,
		{From: domain.APPROVED, To: domain.PUBLISHING}:        true,
		{From: domain.APPROVED, To: domain.FAILED}:            true,
		{From: domain.APPROVED, To: domain.CANCELLED}:         true,

		{From: domain.SCHEDULED, To: domain.APPROVED}:          true,
		{From: domain.SCHEDULED, To: domain.CONTAINER_CREATED}: true,
		{From: domain.SCHEDULED, To: domain.CANCELLED}:         true,
		{From: domain.SCHEDULED, To: domain.MISSED}:            true,

		{From: domain.CONTAINER_CREATED, To: domain.CONTAINER_READY}: true,
		{From: domain.CONTAINER_CREATED, To: domain.FAILED}:          true,

		{From: domain.CONTAINER_READY, To: domain.PUBLISHING}: true,
		{From: domain.CONTAINER_READY, To: domain.CANCELLED}:  true,
		{From: domain.CONTAINER_READY, To: domain.MISSED}:     true,

		{From: domain.PUBLISHING, To: domain.PUBLISHED}:       true,
		{From: domain.PUBLISHING, To: domain.FAILED}:          true,
		{From: domain.PUBLISHING, To: domain.OUTCOME_UNKNOWN}: true,

		{From: domain.OUTCOME_UNKNOWN, To: domain.PUBLISHED}:       true,
		{From: domain.OUTCOME_UNKNOWN, To: domain.FAILED}:          true,
		{From: domain.OUTCOME_UNKNOWN, To: domain.OUTCOME_UNKNOWN}: true,
	}
}

// T-05-01-1
// FR-031 AC1
func TestFSM_AllPhasePairs(t *testing.T) {
	wantAllowed := fsmAllowedPairs()
	if len(wantAllowed) != 23 {
		t.Fatalf("expected 23 allowed pairs in test table, got %d", len(wantAllowed))
	}
	if len(domain.Transitions) != 23 {
		t.Fatalf("domain.Transitions has %d entries, want 23", len(domain.Transitions))
	}

	phases := domain.AllPhases()
	if len(phases) != 12 {
		t.Fatalf("AllPhases() has %d phases, want 12", len(phases))
	}

	allowedCount := 0
	for _, from := range phases {
		for _, to := range phases {
			want := wantAllowed[domain.Transition{From: from, To: to}]
			if want {
				allowedCount++
			}
			t.Run(string(from)+"->"+string(to), func(t *testing.T) {
				got := domain.CanTransition(from, to)
				if got != want {
					t.Errorf("CanTransition(%s, %s) = %v, want %v", from, to, got, want)
				}
			})
		}
	}
	if allowedCount != 23 {
		t.Fatalf("total allowed transitions across 12x12 = %d, want 23", allowedCount)
	}
}

// T-05-01-2
// FR-031 AC1
func TestPhase_TerminalSet(t *testing.T) {
	wantTerminal := map[domain.Phase]bool{
		domain.PUBLISHED: true,
		domain.FAILED:    true,
		domain.CANCELLED: true,
		domain.EXPIRED:   true,
		domain.MISSED:    true,
	}

	phases := domain.AllPhases()
	for _, p := range phases {
		want := wantTerminal[p]
		if got := p.IsTerminal(); got != want {
			t.Errorf("%s.IsTerminal() = %v, want %v", p, got, want)
		}
		if want {
			for _, to := range phases {
				if domain.CanTransition(p, to) {
					t.Errorf("terminal phase %s unexpectedly transitions to %s", p, to)
				}
			}
		}
	}
	if domain.Phase("UNKNOWN").IsTerminal() {
		t.Errorf("unknown phase reported IsTerminal() = true")
	}
}

// T-05-01-5
// FR-031 AC1
func TestParsePhase_RoundTripAndRejects(t *testing.T) {
	for _, p := range domain.AllPhases() {
		got, err := domain.ParsePhase(p.String())
		if err != nil {
			t.Errorf("ParsePhase(%q) returned unexpected error: %v", p.String(), err)
			continue
		}
		if got != p {
			t.Errorf("ParsePhase(%q) = %q, want %q", p.String(), got, p)
		}
	}

	rejects := []string{"published", "", "DRAFT", "PREPARED ", "unknown"}
	for _, raw := range rejects {
		got, err := domain.ParsePhase(raw)
		if err == nil {
			t.Errorf("ParsePhase(%q) succeeded with %q, want error", raw, got)
		}
	}
}

// T-05-01-7
// FR-031 AC1
func TestFSM_KindRuleForDirectActions(t *testing.T) {
	containerKinds := map[domain.Kind]bool{
		domain.KindPost:  true,
		domain.KindReply: true,
		domain.KindQuote: true,
		domain.KindChain: true,
	}
	directKinds := map[domain.Kind]bool{
		domain.KindRepost:      true,
		domain.KindHideReply:   true,
		domain.KindUnhideReply: true,
		domain.KindDeletePost:  true,
		domain.KindReviewReply: true,
		domain.KindDisconnect:  true,
	}

	allKinds := domain.AllKinds()
	if len(allKinds) != 10 {
		t.Fatalf("AllKinds() has %d kinds, want 10", len(allKinds))
	}

	baseAllowed := fsmAllowedPairs()
	phases := domain.AllPhases()

	for _, kind := range allKinds {
		wantContainer := containerKinds[kind]
		if !wantContainer && !directKinds[kind] {
			t.Fatalf("unexpected kind %q in AllKinds()", kind)
		}
		if got := kind.NeedsContainer(); got != wantContainer {
			t.Errorf("%s.NeedsContainer() = %v, want %v", kind, got, wantContainer)
		}

		for _, from := range phases {
			for _, to := range phases {
				want := baseAllowed[domain.Transition{From: from, To: to}]
				if from == domain.APPROVED && to == domain.PUBLISHING {
					want = !wantContainer
				}
				if from == domain.APPROVED && to == domain.CONTAINER_CREATED {
					want = wantContainer
				}
				if from == domain.SCHEDULED && to == domain.CONTAINER_CREATED {
					want = wantContainer
				}
				t.Run(string(kind)+"/"+string(from)+"->"+string(to), func(t *testing.T) {
					got := domain.CanTransitionFor(kind, from, to)
					if got != want {
						t.Errorf("CanTransitionFor(%s, %s, %s) = %v, want %v", kind, from, to, got, want)
					}
				})
			}
		}
	}
}
