# Nightly package inventory and proposed fixes

At `00bf217b098654ed21ded3ef42785dd81820565a` with Go 1.27.5 on
darwin/arm64, the current Nightly command includes root `spec` in the
L1–L3 repetitions. Its import checks belong to L0. The only changes since
incident revision `b86d0eb798061668ebb322bb12936136b01ebb39` were four
stories and the queue. The counts agree with the incident baseline.

## Offline evidence

Run from the repository root with a populated local Go module cache.

```sh
export GOPROXY=off GOTOOLCHAIN=local GOWORK=off
sh -n scripts/nightly/inventory.sh
scratch=$(mktemp -d) || exit 1
trap 'rm -f "$scratch/first" "$scratch/second" "$scratch/before" "$scratch/after" && rmdir "$scratch"' EXIT
git diff --binary HEAD >"$scratch/before" || exit 1
sh scripts/nightly/inventory.sh >"$scratch/first" || exit 1
sh scripts/nightly/inventory.sh >"$scratch/second" || exit 1
git diff --binary HEAD >"$scratch/after" || exit 1
cmp "$scratch/first" "$scratch/second" || exit 1
cmp "$scratch/before" "$scratch/after" || exit 1
cat "$scratch/second"
go test -mod=readonly -race -count=1 -run '^TestCI_NightlyFlakyFuzzMutation$' ./spec
```

The two inventory outputs were byte-identical. Both runs left tracked
files unchanged. The probe checks the literal run step in `jobs.flaky.steps`
and rejects continuations. It resolves imports offline with
`go list -mod=readonly -deps -test ./...` before counting packages with
`go list -mod=readonly ./...`. Neither command executes tests.
An independent comparison by path segments confirmed the following sets.

| Selection | Packages | Root spec | Descendants of spec |
| --- | ---: | ---: | ---: |
| All packages | 72 | 1 | 9 |
| Current `grep -v /spec/` | 63 | 1 | 0 |
| Proposed segment filter | 62 | 0 | 0 |

Only `spec` leaves. Nothing enters. The current pattern needs a trailing
slash, so it already omits all nine descendants. Both selections retain
`tools/freeze/analyzer`, `internal/netguard` and all 15 internal packages
that timed out under `internal/` — `accounts`, `audit`, `authserver`,
`confirm`, `crm`, `intel`, `jobs`, `mcpserver`, `media`, `ops`, `publish`,
`quota`, `store`, `webhook` and `webui`.

On a temporary copy, the probe rejected an empty module cache, changed
selector with a decoy in another job, a decoy outside the steps, a folded
command continuation, a duplicate command, a missing flaky job,
failed listing with partial output, empty listing and either empty
selection. A synthetic list confirmed sorted differences and retention of
similarly named segments. Shell syntax, ShellCheck, the focused CI test,
documentation tests and both freeze checks passed.

## Decisions for owner review

These are proposals only. No stress runs or signal replays were performed.
Nightly run 52719773295, job 163162335994, recorded 17 package timeouts,
a race in one of those packages and a separate netguard failure, for 18
distinct failed packages. Changing selection alone leaves 16 of the
timed-out packages and netguard in scope.

### 1. Correct the Nightly selection

Ask the workflow owner to change only the selector in
`.github/workflows/nightly.yml` under `flaky`. The exact proposed selector
is `grep -Ev '/spec(/|$)'`. For a future reviewed run, check each command
before expanding the package list so an empty result cannot run a default
package or conceal a failed listing.

```sh
packages=$(go list ./...) || exit 1
selected=$(printf '%s\n' "$packages" | grep -Ev '/spec(/|$)') || exit 1
test -n "$selected" || exit 1
go test -race -count=100 -shuffle=on $selected
```

Keep `.github/workflows/ci.yml` unchanged. Its blocking `spec` job runs
`go test -race -json ./spec/...` through `freeze check-ran`, covering the
root and descendants. Its `unit` job also includes root spec today and
runs the analyzer via `go list ./... | grep -v /spec/`. The analyzer
remains in the proposed Nightly set for all 100 repetitions.

For an approved change, update the inventory's expected command and
comparison together with the reviewed workflow and follow the frozen-file
review process. Rerun the inventory, the focused test above,
`go run ./tools/freeze verify` and `go run ./tools/freeze apisnap -check`.
Verify the separate spec race job and actual Nightly package results.
`TestCI_NightlyFlakyFuzzMutation` delegates to
`spec/internal/cicheck/workflow.go`, which checks the three flags on a
`go test` line. It cannot prove membership, execution or completion.
Revert the selector and its matching inventory and freeze updates together
if any intended package or repetition is lost.

### 2. Measure the 600-second package budget

Keep the current budget pending timings. The package-budget story should
measure `./internal/accounts`, `./internal/store` and
`./tools/freeze/analyzer` serially with their recorded seeds, using
`go test -mod=readonly -json -race -count=N -shuffle=SEED -timeout=90s PACKAGE`
for N=1 and N=3. Compare the incremental seconds per repetition
`(elapsed3 - elapsed1) / 2` with 6 seconds. Noisy samples or a test name
at timeout cannot establish the cause. Require representative timings
before the owner approves a bounded Nightly timeout for affected binaries.
Splitting jobs alone cannot extend a single binary's deadline. Verify
all intended binaries complete 100 shuffled race repetitions with failure
propagation. Revert any budget change to the original 600-second default
if it masks a stall or fails to resolve the measured limit.

### 3. Trace the netguard deadline

Keep `internal/netguard/netguard.go` and the 80 ms stall assertion in
`redirect_store_test.go` unchanged. PR #24 covers transport errors.
A nil error twice requires evidence of the stall exit, context deadline,
transport return and response-body ownership before the owner can choose
a remedy. The netguard story's bounded check is
`go test -mod=readonly -json -race -count=100 -timeout=90s -shuffle=1798624105272762258 -run '^TestNetguard_SizeAndTimeoutLimits$/^timeout$' ./internal/netguard`.
Require all 100 outcomes and a deadline trace. A clean replay alone is
inconclusive. Revert any later transport change if blocked-URL precedence,
body closure, size limits or deadline behavior regress.

### 4. Investigate the import graph race independently

Keep the race investigation open even if root spec leaves Nightly.
The import-graph story should run
`go test -mod=readonly -json -race -count=3 -timeout=120s -shuffle=1798625026692094505 -run '^TestImportGraph_IGPublishOnlyFromExecutor$' ./spec`.
Compare detector frames around `packages.Load` in `spec/arch_test.go`
and `go/types` before the owner chooses a loader change or upstream
investigation. Require separate `go test -race ./spec/...` coverage.
Revert a later change if it reduces type coverage or leaves the race
unresolved. Keep detection enabled throughout.

### 5. Observe the isolated media success-case timeout

Keep the 80 ms limit in `internal/media/prober_store_test.go`. The local
expected-success case and fresh package rerun passed after one timeout.
Only new reproduction evidence should trigger owner review using
`go test -race -count=1 -run '^TestProber_AnswerTable$/^ok$' ./internal/media`
and `go test -race -count=1 ./internal/media`. Observation changes nothing
to roll back. Keep this signal separate from the stall and package budget.

Incident closure requires a subsequent successful Nightly at the reviewed
revision with all intended repetitions, no races, timeouts or failed
assertions, separate passing spec race coverage, normal project checks
and verified delivery of approved changes.
