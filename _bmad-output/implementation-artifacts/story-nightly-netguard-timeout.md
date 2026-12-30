---
id: story-nightly-netguard-timeout
title: Isolate the nil result at the netguard deadline
status: done
ready: true
complexity: M
depends: []
scope:
  - scripts/nightly/netguard.sh
  - scripts/nightly/netguard.md
touches:
  - scripts/nightly/netguard.sh
  - scripts/nightly/netguard.md
---

# Netguard timeout outcome

As the maintainer, I need to distinguish a late successful response from
a misclassified transport error before changing deadline behavior.

## Evidence

Run 52719773295, job 163162335994 at `b86d0eb` reported two nil errors at
`internal/netguard/redirect_store_test.go:198` in the 80 ms loopback stall
case. PR #24 already changed error classification
before cancellation in `guardedRoundTripper.RoundTrip`. Its change applies
when the underlying call returns an error. The nil result needs separate
evidence. The test server can leave the stall when its context ends.

## Allowed changes

Write the probe in `scripts/nightly/netguard.sh` and its sanitized result
in `scripts/nightly/netguard.md`. Omit raw logs, local paths, machine
identifiers and personal data. In this story, only the YAML `status` field
may change after verification. Leave the body and checkboxes unchanged.

## Tasks and acceptance criteria

- [ ] AC1. Provide a bounded, local-only shell probe. From the repository
  root run `go test -mod=readonly -json -race -count=100 -timeout=90s -shuffle=1798624105272762258 -run '^TestNetguard_SizeAndTimeoutLimits$/^timeout$' ./internal/netguard`.
  Use `GOPROXY=off GOTOOLCHAIN=local GOWORK=off`. The seed records package
  order in CI. Filtering cannot reproduce the full scheduling conditions.
- [ ] AC2. Verify shell syntax and execute once. Count target subtest starts,
  passes, nil-error failures and other failures from the event stream.
  Require 100 completed subtests for a complete sample. Preserve Go failure
  status and reject missing, skipped or truncated runs. Print only counts
  and a classification. Include the revision, Go version and outcome in
  the report.
- [ ] AC3. Trace the existing stall handler, context deadline, transport
  return and response-body ownership in `internal/netguard/netguard.go`.
  State which branch a nil result excludes and what remains unobserved.
  Describe the smallest next check to distinguish cancellation timing
  from an on-time response. Preserve blocked-URL precedence, close any
  discarded body and preserve size limits in any proposed fix.

## Stop

Accept the probe when counts and exit behavior are verified and the outcome
is explained. A matching failure is a reproduction. A clean sample is
inconclusive. Stop on incomplete evidence or a different failure and report
it. Do not repeat PR #24, change production code or alter timeouts in tests.
No dependencies, protected edits, live settings, Meta calls, CI dispatch
or release.
