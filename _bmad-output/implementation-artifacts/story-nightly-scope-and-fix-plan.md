---
id: story-nightly-scope-and-fix-plan
title: Reconstruct the Nightly package set and propose a fix
status: open
ready: true
complexity: L
depends: []
scope:
  - scripts/nightly/inventory.sh
  - scripts/nightly/inventory.md
touches:
  - scripts/nightly/inventory.sh
  - scripts/nightly/inventory.md
---

# Nightly package selection and fix plan

As the maintainer, I need a reproducible offline comparison of the packages
selected by Nightly and the intended L1–L3 coverage before proposing any change.

## Evidence and boundaries

Run 52719773295 at `b86d0eb798061668ebb322bb12936136b01ebb39`, job
163162335994, failed in `flaky`. Mutation, fuzz and vuln passed. Push CI and
Studio QA passed at the same revision. Nightly calls for 100 shuffled
race-enabled L1–L3 repetitions.
Import checks belong to L0. Verify the current command against
`.github/workflows/nightly.yml` and `TestCI_NightlyFlakyFuzzMutation`
in `spec/ci_test.go`. That check only validates configuration.

- 17 package binaries hit 600 seconds. The 15 internal packages were
  accounts, audit, authserver, confirm, crm, intel, jobs, mcpserver, media,
  ops, publish, quota, store, webhook and webui. The other two were the
  root spec package and tools/freeze/analyzer.
- The root spec package also reported a race during
  `TestImportGraph_IGPublishOnlyFromExecutor`.
- Netguard separately failed the timeout assertion twice with a nil error
  after PR #24. This makes 18 distinct failed packages.

A separate local race-enabled suite at this revision observed one
`TestProber_AnswerTable/ok` timeout in media. The focused case and fresh
package rerun passed. This was an expected-success request with an 80 ms
limit, distinct from the netguard stall and the 600-second package limit.
Keep it under observation. Revisit only with new reproduction evidence.

## Backlog boundary at the incident revision

The repository had no open issues or pull requests at planning time.
Waves 7–13 landed through PRs #10, #13–17 and #21. PRs #22–24 already
cover demo sign-in, manifest alignment and Studio QA. The Wave 7 and 8
change requests still say proposed, but the MISSED transitions and upload
host allowance exist in `internal/domain/phase_test.go` and
`spec/internal/archcheck/archcheck.go`. Do not reimplement them or change
their approval status. SDK task support stays deferred under
`docs/spikes/S-tasks-go-sdk.md` pending upstream SDK issue #626 and the
documented capability checks. No feature or release work is admitted here.

## Allowed changes

Write the probe in `scripts/nightly/inventory.sh` and its sanitized result
in `scripts/nightly/inventory.md`. Omit raw logs, local paths, machine
identifiers and personal data. In this story, only the YAML `status` field
may change after verification. Leave the body and checkboxes unchanged.

## Tasks and acceptance criteria

- [ ] AC1. Implement a read-only shell inventory from the repository root.
  Use local Go, `GOPROXY=off GOTOOLCHAIN=local GOWORK=off` and
  `go list -mod=readonly ./...`. Compare the exact `grep -v /spec/`
  selection in `.github/workflows/nightly.yml` with a segment-aware
  exclusion of root spec and descendants. Print sorted module-relative
  differences and counts. Check the selector still matches the workflow.
  Fail on drift, missing cache, failed listing or an empty result.
- [ ] AC2. Run `sh -n scripts/nightly/inventory.sh` and run the script twice.
  Require byte-identical results at the same revision. The observed baseline
  is 72 total, 63 selected and 62 with the proposed filter. Only root
  `spec` leaves. Confirm descendants were already absent, the analyzer
  remains and all 15 internal timeout packages plus netguard stay selected.
  Explain any platform or revision delta before accepting it.
- [ ] AC3. In the report, give the exact proposed selector, the counts, and
  a plan with one decision per signal. Preserve separate spec coverage in
  CI and demonstrate where the analyzer still runs. Keep `-race`, `-count=100`
  and `-shuffle=on` per intended package as checked by
  `spec/internal/cicheck/workflow.go`. Require timings before changing the
  package budget, a deadline trace before changing netguard, and a separate
  race investigation even if root spec leaves this job. Name the affected
  targets, required owner decisions, verification commands and rollback
  for each recommendation. No stress runs in this inventory.
- [ ] AC4. Confirm a second clean inventory run changes no tracked files.
  Include the revision and aggregate results in the report. Verify that
  the diff stays within the allowed changes.

## Stop and completion rules

Work offline. No protected files, tests, workflows, runtime settings, new
dependencies, external calls, publication or release. Leave all fixes as
proposals. Stop for review if the source changed enough to invalidate the
incident or a required input is unavailable. Never weaken a check.

Finish this story on verified inventory and plan. The other three stories
measure separate signals independently. After their verified results,
continue only for a reproducible, unresolved problem with a bounded,
authorized remedy. Check current main and merged work before admitting it.
If only owner decisions, unavailable evidence or upstream gates remain,
stop with those blockers. Do not refill the queue with repeats.

Close the incident only on a subsequent successful Nightly at the reviewed
revision with all intended packages covered, no missing repetitions, races,
timeouts or failed assertions, and separate passing race coverage for spec.
Require normal project checks and verified delivery of approved changes.
Project completion additionally requires no unresolved in-scope acceptance
criteria or open actionable work. Report deferred items separately. An empty
queue or green local sample alone cannot establish completion.
