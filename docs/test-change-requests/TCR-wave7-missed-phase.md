# Test change request

## Test ID
`T-01-06-12` (`TestPhase_AllPhasesOrderAndNames`), `T-05-01-1` (`TestFSM_AllPhasePairs`), `T-05-01-2` (`TestPhase_TerminalSet`) in `internal/domain/phase_test.go`

## Problem
`internal/domain/phase_test.go` freezes the operation FSM at 11 phases and 19 transitions from `v1.0.3`. Wave 7 (`v1.1.0`, `FR-203` / `STORY-21-02`) introduces late-job grace enforcement (`scheduler.missed_grace_minutes`) for both Threads and Instagram scheduled operations: when a `SCHEDULED` job is claimed after `schedule_at + missed_grace_minutes`, the operation must transition to an explicit terminal phase `domain.MISSED` rather than publishing late or reusing `EXPIRED` (which is reserved for unconfirmed `PREPARED` TTL timeouts).

## Evidence
- `EPICS-PRD.md` `FR-203` (`EPIC-21`): "For both Threads and Instagram scheduled jobs, if the scheduler claims a job past `schedule_at + missed_grace_minutes`, it MUST transition the operation/job to terminal phase `MISSED` (audit-logged) and never publish late."
- `STORIES-AND-TASKS.md` Section 1.5 Risk #6 & `STORY-21-02` `TASK-21-02-1`: explicitly adds terminal phase `domain.MISSED` and `{From: domain.SCHEDULED, To: domain.MISSED}` transition (keeping `EXPIRED` distinct for unconfirmed `PREPARED` timeouts).
- Additive change only: all 11 existing phases remain at indices `0..10` of `domain.AllPhases()`, and all 19 existing transitions remain unchanged.

## Proposed diff
```diff
--- a/internal/domain/phase_test.go
+++ b/internal/domain/phase_test.go
@@ -23,6 +23,7 @@ func TestPhase_AllPhasesOrderAndNames(t *testing.T) {
 		{domain.CANCELLED, "CANCELLED"},
 		{domain.EXPIRED, "EXPIRED"},
 		{domain.OUTCOME_UNKNOWN, "OUTCOME_UNKNOWN"},
+		{domain.MISSED, "MISSED"},
 	}
 
 	got := domain.AllPhases()
@@ -43,7 +44,7 @@ func TestPhase_AllPhasesOrderAndNames(t *testing.T) {
 	}
 }
 
-// fsmAllowedPairs is the literal 19-edge transition expectation table from STORY-05-01 AC1.
+// fsmAllowedPairs is the literal 20-edge transition expectation table (19 from STORY-05-01 AC1 + SCHEDULED->MISSED from STORY-21-02).
 func fsmAllowedPairs() map[domain.Transition]bool {
 	return map[domain.Transition]bool{
 		{From: domain.PREPARED, To: domain.APPROVED}:  true,
@@ -58,6 +59,7 @@ func fsmAllowedPairs() map[domain.Transition]bool {
 
 		{From: domain.SCHEDULED, To: domain.APPROVED}:  true,
 		{From: domain.SCHEDULED, To: domain.CANCELLED}: true,
+		{From: domain.SCHEDULED, To: domain.MISSED}:    true,
 
 		{From: domain.CONTAINER_CREATED, To: domain.CONTAINER_READY}: true,
 		{From: domain.CONTAINER_CREATED, To: domain.FAILED}:          true,
@@ -78,16 +80,16 @@ func fsmAllowedPairs() map[domain.Transition]bool {
 // FR-031 AC1
 func TestFSM_AllPhasePairs(t *testing.T) {
 	wantAllowed := fsmAllowedPairs()
-	if len(wantAllowed) != 19 {
-		t.Fatalf("expected 19 allowed pairs in test table, got %d", len(wantAllowed))
+	if len(wantAllowed) != 20 {
+		t.Fatalf("expected 20 allowed pairs in test table, got %d", len(wantAllowed))
 	}
-	if len(domain.Transitions) != 19 {
-		t.Fatalf("domain.Transitions has %d entries, want 19", len(domain.Transitions))
+	if len(domain.Transitions) != 20 {
+		t.Fatalf("domain.Transitions has %d entries, want 20", len(domain.Transitions))
 	}
 
 	phases := domain.AllPhases()
-	if len(phases) != 11 {
-		t.Fatalf("AllPhases() has %d phases, want 11", len(phases))
+	if len(phases) != 12 {
+		t.Fatalf("AllPhases() has %d phases, want 12", len(phases))
 	}
 
 	allowedCount := 0
@@ -104,8 +106,8 @@ func TestFSM_AllPhasePairs(t *testing.T) {
 			})
 		}
 	}
-	if allowedCount != 19 {
-		t.Fatalf("total allowed transitions across 11x11 = %d, want 19", allowedCount)
+	if allowedCount != 20 {
+		t.Fatalf("total allowed transitions across 12x12 = %d, want 20", allowedCount)
 	}
 }
 
@@ -117,6 +119,7 @@ func TestPhase_TerminalSet(t *testing.T) {
 		domain.FAILED:    true,
 		domain.CANCELLED: true,
 		domain.EXPIRED:   true,
+		domain.MISSED:    true,
 	}
 
 	phases := domain.AllPhases()
```

## Status
proposed
