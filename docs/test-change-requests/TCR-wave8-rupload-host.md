# Test change request

## Test ID
- `R3` (`TestImportGraph` / `archcheck.MetaHostAllowlist`) in `spec/internal/archcheck/archcheck.go`
- `T-05-01-1` (`TestFSM_AllPhasePairs`), `T-05-01-7` (`TestFSM_KindRuleForDirectActions`) in `internal/domain/phase_test.go`

## Problem
1. **R3 Meta Host Allowlist (`spec/internal/archcheck/archcheck.go`):** `MetaHostAllowlist` currently permits 7 Meta hosts (`graph.threads.net`, `threads.net`, `graph.instagram.com`, `api.instagram.com`, `www.instagram.com`, `graph.facebook.com`, `www.facebook.com`). Wave 8B (`v1.2.0`, `STORY-29-04`) adds direct local MP4/MOV video upload for Instagram Reels/videos via Meta's official resumable upload endpoint on `rupload.facebook.com` (`POST https://rupload.facebook.com/ig-api-upload/{apiVersion}/{containerID}`), which requires allowlisting `rupload.facebook.com` under `internal/meta/**` while keeping R3 strict outside `internal/meta/**`.
2. **Operation FSM Transitions (`internal/domain/phase.go`, `internal/domain/phase_test.go`):** `internal/domain/phase_test.go` freezes the operation FSM at 20 transitions from Wave 7. Wave 8B (`STORY-29-04`) introduces 3-phase scheduled container pre-creation for Instagram videos, Reels, and carousels:
   - At `T - PrecreateLead` (default 10 minutes before `schedule_at`), a `SCHEDULED` container-backed operation transitions `SCHEDULED -> CONTAINER_CREATED`, creates and polls containers until `FINISHED`, and transitions `CONTAINER_CREATED -> CONTAINER_READY`.
   - Between `T - PrecreateLead` and `T`, a user may still cancel the pre-created operation (`CONTAINER_READY -> CANCELLED`).
   - If the daemon wakes after `schedule_at + missed_grace_minutes`, the pre-created operation must transition cleanly to terminal `MISSED` (`CONTAINER_READY -> MISSED`) without calling `media_publish`.

## Evidence
- `STORY-29-04`: 3-Phase Scheduled Container Pre-Creation & Direct Local Video Upload via `rupload.facebook.com`.
- `NFR-29-1`: `rupload.facebook.com` client enforces `CheckRedirect` refusal (preventing `Authorization: OAuth <token>` leakage) and a 120s read/write stall timeout.
- `NFR-29-2`: Local file path / `rupload` uploads are strictly rejected in `--mode=remote` with `errs.InvalidArgument` before any filesystem or Meta API call.
- Additive changes only: all 12 phases remain unchanged in order and name, all 20 existing FSM transitions remain unchanged, `SCHEDULED -> CONTAINER_CREATED` is restricted to container-backed kinds in `CanTransitionFor`, and `rupload.facebook.com` is permitted exclusively inside `internal/meta/**`.

## Proposed diff
```diff
--- a/spec/internal/archcheck/archcheck.go
+++ b/spec/internal/archcheck/archcheck.go
@@ -54,7 +54,7 @@ func (v Violation) String() string {
 // MetaHostAllowlist is the set of host literals that internal/meta/** may contain (R3).
 var MetaHostAllowlist = []string{
 	"graph.threads.net", "threads.net", "graph.instagram.com", "api.instagram.com",
-	"www.instagram.com", "graph.facebook.com", "www.facebook.com",
+	"www.instagram.com", "graph.facebook.com", "www.facebook.com", "rupload.facebook.com",
 }
```

```diff
--- a/internal/domain/phase_test.go
+++ b/internal/domain/phase_test.go
@@ -58,12 +58,15 @@ func fsmAllowedPairs() map[domain.Transition]bool {
 		{From: domain.APPROVED, To: domain.FAILED}:            true,
 		{From: domain.APPROVED, To: domain.CANCELLED}:         true,
 
-		{From: domain.SCHEDULED, To: domain.APPROVED}:  true,
-		{From: domain.SCHEDULED, To: domain.CANCELLED}: true,
-		{From: domain.SCHEDULED, To: domain.MISSED}:    true,
+		{From: domain.SCHEDULED, To: domain.APPROVED}:          true,
+		{From: domain.SCHEDULED, To: domain.CONTAINER_CREATED}: true,
+		{From: domain.SCHEDULED, To: domain.CANCELLED}:         true,
+		{From: domain.SCHEDULED, To: domain.MISSED}:            true,
 
 		{From: domain.CONTAINER_CREATED, To: domain.CONTAINER_READY}: true,
 		{From: domain.CONTAINER_CREATED, To: domain.FAILED}:          true,
 
 		{From: domain.CONTAINER_READY, To: domain.PUBLISHING}: true,
+		{From: domain.CONTAINER_READY, To: domain.CANCELLED}:  true,
+		{From: domain.CONTAINER_READY, To: domain.MISSED}:     true,
 
 		{From: domain.PUBLISHING, To: domain.PUBLISHED}:       true,
@@ -80,11 +83,11 @@ func fsmAllowedPairs() map[domain.Transition]bool {
 func TestFSM_AllPhasePairs(t *testing.T) {
 	wantAllowed := fsmAllowedPairs()
-	if len(wantAllowed) != 20 {
-		t.Fatalf("expected 20 allowed pairs in test table, got %d", len(wantAllowed))
+	if len(wantAllowed) != 23 {
+		t.Fatalf("expected 23 allowed pairs in test table, got %d", len(wantAllowed))
 	}
-	if len(domain.Transitions) != 20 {
-		t.Fatalf("domain.Transitions has %d entries, want 20", len(domain.Transitions))
+	if len(domain.Transitions) != 23 {
+		t.Fatalf("domain.Transitions has %d entries, want 23", len(domain.Transitions))
 	}
@@ -106,8 +109,8 @@ func TestFSM_AllPhasePairs(t *testing.T) {
 			})
 		}
 	}
-	if allowedCount != 20 {
-		t.Fatalf("total allowed transitions across 12x12 = %d, want 20", allowedCount)
+	if allowedCount != 23 {
+		t.Fatalf("total allowed transitions across 12x12 = %d, want 23", allowedCount)
 	}
 }
@@ -211,6 +214,9 @@ func TestFSM_KindRuleForDirectActions(t *testing.T) {
 				if from == domain.APPROVED && to == domain.CONTAINER_CREATED {
 					want = wantContainer
 				}
+				if from == domain.SCHEDULED && to == domain.CONTAINER_CREATED {
+					want = wantContainer
+				}
 				t.Run(string(kind)+"/"+string(from)+"->"+string(to), func(t *testing.T) {
```

## Status
proposed
