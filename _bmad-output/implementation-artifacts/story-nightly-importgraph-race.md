---
id: story-nightly-importgraph-race
title: Separate the import graph race from the spec timeout
status: open
ready: true
complexity: M
depends: []
scope:
  - scripts/nightly/importgraph.sh
  - scripts/nightly/importgraph.md
touches:
  - scripts/nightly/importgraph.sh
  - scripts/nightly/importgraph.md
---

# Import graph race isolation

As the maintainer, I need a bounded race-detector replay of the exact
architecture check that loads types for internal and command packages.

## Evidence

Run 52719773295, job 163162335994 at `b86d0eb` reported a read in
`go/types.(*Checker).isComplete` and a write in `go/types.(*Named).unpack`
via `golang.org/x/tools/go/packages` during
`TestImportGraph_IGPublishOnlyFromExecutor`. Root spec later reached its
600-second limit in another test. This trace alone cannot assign fault to
the compiler, dependency or application.

## Allowed changes

Write the probe in `scripts/nightly/importgraph.sh` and its sanitized result
in `scripts/nightly/importgraph.md`. Omit raw logs, local paths, machine
identifiers and personal data. In this story, only the YAML `status` field
may change after verification. Leave the body and checkboxes unchanged.

## Tasks and acceptance criteria

- [ ] AC1. Add a shell probe using `GOPROXY=off GOTOOLCHAIN=local GOWORK=off`
  from the repository root. Read the local Go and x/tools versions from
  Go and the module graph. Baseline versions are Go 1.27.5 and x/tools
  v0.54.0. Report drift separately. Inspect `spec/arch_test.go` read-only.
- [ ] AC2. Check shell syntax and execute
  `go test -mod=readonly -json -race -count=3 -timeout=120s -shuffle=1798625026692094505 -run '^TestImportGraph_IGPublishOnlyFromExecutor$' ./spec`
  once. Count starts and completions, classify a matching pair of race
  frames separately from another race, ordinary failure or deadline.
  Preserve the test exit status. Missing or skipped cases and incomplete
  streams cannot pass. Emit only sanitized counts and frame categories.
- [ ] AC3. In the report, record the revision, versions, result and confidence.
  Identify the `packages.Load` call and selected type information. Give
  a specific next comparison that changes one variable and preserves
  race detection. State what evidence would justify an upstream report
  or owner review. No upstream submission.

## Stop

Finish with a verified classifier and complete bounded replay. Three clean
passes mean no local reproduction. A matching detector report remains a
failure even if spec selection changes. Stop on missing inputs, truncation
or unrelated failure.
No protected edits, dependency changes, race suppression, live settings,
raw logs, local identities, network access, workflow runs or release.
