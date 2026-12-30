#!/bin/sh
# Run from the repository root. Never execute commands read from the workflow.
set -eu
export LC_ALL=C GOPROXY=off GOTOOLCHAIN=local GOWORK=off GOFLAGS='' GONOPROXY=none

fail() {
    echo "inventory: $1" >&2
    exit 1
}

workflow=.github/workflows/nightly.yml
[ -r go.mod ] && [ -r "$workflow" ] || fail "missing repository inputs"
module=$(awk '$1 == "module" {print $2}' go.mod)
[ -n "$module" ] || fail "missing module path"

# Require the single run step in jobs.flaky, ignoring lookalikes elsewhere.
expected="        run: go test -race -count=100 -shuffle=on \$(go list ./... | grep -v /spec/)"
awk -v expected="$expected" '
    /^[^ #]/ { jobs = ($0 == "jobs:"); flaky = 0 }
    jobs && /^  [^ #]/ { flaky = ($0 == "  flaky:"); if (flaky) seen++ }
    !flaky || /^ *($|#)/ { next }
    /^    [^ ]/ { steps = ($0 == "    steps:"); if (steps) lists++ }
    # An indented continuation can append packages to the same YAML scalar.
    after_run && /^         / { drift = 1 }
    { after_run = 0 }
    steps && /^      - / { step = 1 }
    steps && step && /^      (- |  )run:/ {
        runs++
        if ($0 == expected) { matches++; after_run = 1 }
    }
    END { exit !(seen == 1 && lists == 1 && runs == 1 && matches == 1 && !drift) }
' "$workflow" || fail "Nightly flaky command drift"

# Listing package names alone can succeed with uncached imports.
go list -mod=readonly -deps -test ./... >/dev/null 2>&1 ||
    fail "cannot resolve dependencies from the local cache"

# A failed go list can still print a complete-looking list. Check it before sorting.
packages=$(go list -mod=readonly ./... 2>/dev/null) ||
    fail "go list failed; check the local Go toolchain and module cache"
[ -n "$packages" ] || fail "empty package list"
packages=$(printf '%s\n' "$packages" | sort)
current=$(printf '%s\n' "$packages" | grep -v /spec/) || fail "empty or failed current selection"
proposed=$(printf '%s\n' "$packages" | grep -Ev '/spec(/|$)') || fail "empty or failed proposed selection"

# These section markers cannot be Go import paths. Keep input order for the diff.
printf '%s\n' "$packages" :current "$current" :proposed "$proposed" |
    awk -v module="$module" '
        /^:current$/  { section = 1; next }
        /^:proposed$/ { section = 2; next }
        section == 1 { old[$0] = 1; nc++; next }
        section == 2 { candidate[$0] = 1; np++; next }
        $0 != module && index($0, module "/") != 1 { invalid = 1; exit }
        { paths[++total] = $0 }
        END {
            if (invalid || !total || !nc || !np) exit 1
            print "total", total
            print "current", nc
            print "proposed", np
            for (i = 1; i <= total; i++) {
                path = paths[i]
                name = (path == module ? "." : substr(path, length(module) + 2))
                if ((path in old) && !(path in candidate)) print "removed", name
                if ((path in candidate) && !(path in old)) print "added", name
            }
        }
    ' || fail "invalid package inventory"
