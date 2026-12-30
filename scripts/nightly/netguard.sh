#!/bin/sh
# Run from the repository root. Bounded, local-only probe for the netguard deadline subtest.
set -eu
export LC_ALL=C GOPROXY=off GOTOOLCHAIN=local GOWORK=off GOFLAGS='' GONOPROXY=none

fail() {
    echo "netguard-probe: $1" >&2
    exit 1
}

[ -r go.mod ] && [ -r internal/netguard/redirect_store_test.go ] ||
    fail "missing repository inputs"

scratch=$(mktemp -d) || fail "cannot create temporary directory"
trap 'rm -f "$scratch/events" "$scratch/stderr" && rmdir "$scratch"' EXIT

events="$scratch/events"
stderr="$scratch/stderr"

go_status=0
go test -mod=readonly -json -race -count=100 -timeout=90s \
    -shuffle=1798624105272762258 \
    -run '^TestNetguard_SizeAndTimeoutLimits$/^timeout$' \
    ./internal/netguard >"$events" 2>"$stderr" || go_status=$?

if [ ! -s "$events" ]; then
    echo "starts 0"
    echo "passes 0"
    echo "skips 0"
    echo "nil_error_failures 0"
    echo "other_failures 0"
    echo "completed 0"
    echo "go_exit $go_status"
    echo "classification missing"
    exit 1
fi

python3 -I - "$events" "$go_status" <<'PY'
import json
import sys

events_path = sys.argv[1]
go_status = int(sys.argv[2])
target = "TestNetguard_SizeAndTimeoutLimits/timeout"
expected = 100

starts = 0
passes = 0
skips = 0
nil_failures = 0
other_failures = 0

in_flight = False
current_output = []
malformed = False
pkg_failed = False
pkg_skipped = False

try:
    with open(events_path, "r", encoding="utf-8", errors="replace") as fh:
        for raw_line in fh:
            line = raw_line.strip()
            if not line:
                continue
            try:
                ev = json.loads(line)
            except json.JSONDecodeError:
                malformed = True
                break
            if not isinstance(ev, dict):
                malformed = True
                break
            action = ev.get("Action")
            test_name = ev.get("Test")
            if test_name == target:
                if action == "run":
                    if in_flight:
                        malformed = True
                        break
                    in_flight = True
                    starts += 1
                    current_output = []
                elif action == "output":
                    out = ev.get("Output")
                    if isinstance(out, str):
                        current_output.append(out)
                elif action == "pass":
                    if not in_flight:
                        malformed = True
                        break
                    in_flight = False
                    passes += 1
                    current_output = []
                elif action == "skip":
                    if not in_flight:
                        malformed = True
                        break
                    in_flight = False
                    skips += 1
                    current_output = []
                elif action == "fail":
                    if not in_flight:
                        malformed = True
                        break
                    in_flight = False
                    joined = "".join(current_output)
                    if "got err=<nil>" in joined:
                        nil_failures += 1
                    else:
                        other_failures += 1
                    current_output = []
            elif test_name is None:
                if action == "fail":
                    pkg_failed = True
                elif action == "skip":
                    pkg_skipped = True
except OSError:
    malformed = True

completed = passes + nil_failures + other_failures

if malformed:
    classification = "malformed_stream"
    exit_code = 1
elif skips > 0 or pkg_skipped:
    classification = "skipped"
    exit_code = 1
elif starts == 0:
    classification = "missing"
    exit_code = 1
elif in_flight or starts != expected or completed != expected:
    classification = "truncated"
    exit_code = 1
elif nil_failures > 0 and other_failures == 0:
    classification = "reproduced_nil_error"
    exit_code = go_status if go_status != 0 else 1
elif other_failures > 0:
    classification = "other_failure"
    exit_code = go_status if go_status != 0 else 1
elif passes == expected and go_status == 0 and not pkg_failed:
    classification = "clean_inconclusive"
    exit_code = 0
else:
    classification = "go_failed_after_passes"
    exit_code = go_status if go_status != 0 else 1

print(f"starts {starts}")
print(f"passes {passes}")
print(f"skips {skips}")
print(f"nil_error_failures {nil_failures}")
print(f"other_failures {other_failures}")
print(f"completed {completed}")
print(f"go_exit {go_status}")
print(f"classification {classification}")
sys.exit(exit_code)
PY
