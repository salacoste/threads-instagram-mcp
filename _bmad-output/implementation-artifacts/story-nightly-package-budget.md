---
id: story-nightly-package-budget
title: Measure the Nightly package time budget
status: open
ready: true
complexity: M
depends: []
scope:
  - scripts/nightly/budget.sh
  - scripts/nightly/budget.md
touches:
  - scripts/nightly/budget.sh
  - scripts/nightly/budget.md
---

# Package runtime and the 600-second limit

As the maintainer, I need to know whether repeated package work can exhaust
the default Go test timeout before proposing a different Nightly budget.

## Evidence

Run 52719773295, job 163162335994 at `b86d0eb` timed out 17 package binaries
under `-race -count=100 -shuffle=on`. The running-test labels at timeout
identify samples in progress. They do not prove that those tests hung.
Use two internal packages with different workloads and the analyzer as a
tooling comparison. Exclude root spec and netguard from this experiment.

## Allowed changes

Write the probe in `scripts/nightly/budget.sh` and its sanitized result
in `scripts/nightly/budget.md`. Omit raw logs, local paths, machine
identifiers and personal data. In this story, only the YAML `status` field
may change after verification. Leave the body and checkboxes unchanged.

## Tasks and acceptance criteria

- [ ] AC1. Add a shell probe for exactly `./internal/accounts`,
  `./internal/store` and `./tools/freeze/analyzer` with respective seeds
  `1798622391945101053`, `1798624364652309718`, `1798625068312226729`.
  Use `GOPROXY=off GOTOOLCHAIN=local GOWORK=off` from the repository root.
  For each package run serial samples of N=1 and N=3 via
  `go test -mod=readonly -json -race -count=N -shuffle=SEED -timeout=90s PACKAGE`
  with the indicated values. No full stress run.
- [ ] AC2. Check shell syntax and execute once. Require six package results
  with top-level test executions, counts for skips and failures, elapsed
  seconds from the terminal package events and preserved exit failures.
  Reject empty or incomplete samples. Distinguish assertion failure, race
  and timeout. Print only module-relative labels and numeric summaries.
- [ ] AC3. Include the revision, Go version and six measurements in the report.
  Compare `(elapsed3 - elapsed1) / 2` with the nominal 6 seconds per
  repetition. Treat nonpositive slopes and noisy samples as inconclusive.
  Label projections as estimates and explain serial versus shared-runner
  contention. Do not extrapolate findings to the other 14 packages.
- [ ] AC4. Propose a measured per-package budget or a follow-up measurement
  with an explicit decision threshold. Explain why splitting parallel
  packages alone may leave a single binary over budget. Preserve 100
  repetitions, race detection, shuffle and failure propagation. Specify
  the owner-only workflow change, verification and rollback if warranted.

## Stop

Finish after the six valid samples and recommendation. Stop and report
a partial matrix on missing cache, failed execution or timeout. No retries
to obtain a green sample. No protected files, tests, CI changes, dependencies,
live settings, external services or release. Apply the queue completion
rules in `story-nightly-scope-and-fix-plan.md` before proposing more work.
