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
    if [ "$go_status" -ne 0 ]; then
        exit "$go_status"
    fi
    exit 1
fi

python3 -I - "$events" "$go_status" <<'PY'
import json
import sys

events_path = sys.argv[1]
go_status = int(sys.argv[2])
expected_pkg = "github.com/salacoste/threads-instagram-mcp/internal/netguard"
parent_target = "TestNetguard_SizeAndTimeoutLimits"
target = f"{parent_target}/timeout"
expected = 100

starts = 0
passes = 0
skips = 0
nil_failures = 0
other_failures = 0
parent_starts = 0
parent_completed = 0

pkg_started = False
pkg_ended = False
pkg_terminal = None
pkg_failed = False
pkg_skipped = False
parent_in_flight = False
parent_failed = False
parent_skipped = False
child_state = None
current_output = []
malformed = False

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
            pkg = ev.get("Package")
            action = ev.get("Action")
            if not isinstance(pkg, str) or pkg != expected_pkg:
                malformed = True
                break
            if not isinstance(action, str):
                malformed = True
                break
            if "Test" in ev and not isinstance(ev["Test"], str):
                malformed = True
                break
            test_name = ev.get("Test")

            if test_name is None:
                if action == "start":
                    if pkg_started or pkg_ended:
                        malformed = True
                        break
                    pkg_started = True
                elif action == "output":
                    if not pkg_started or pkg_ended:
                        malformed = True
                        break
                elif action in ("pass", "fail", "skip"):
                    if (
                        not pkg_started
                        or pkg_ended
                        or parent_in_flight
                        or child_state == "in_flight"
                    ):
                        malformed = True
                        break
                    pkg_ended = True
                    pkg_terminal = action
                    if action == "fail":
                        pkg_failed = True
                    elif action == "skip":
                        pkg_skipped = True
                else:
                    malformed = True
                    break
            elif test_name == parent_target:
                if not pkg_started or pkg_ended:
                    malformed = True
                    break
                if action == "run":
                    if parent_in_flight:
                        malformed = True
                        break
                    parent_in_flight = True
                    parent_starts += 1
                    child_state = None
                    current_output = []
                elif action == "output":
                    if not parent_in_flight:
                        malformed = True
                        break
                elif action == "pass":
                    if not parent_in_flight or child_state not in ("pass", "skip"):
                        malformed = True
                        break
                    parent_in_flight = False
                    parent_completed += 1
                    child_state = None
                elif action == "skip":
                    if not parent_in_flight or child_state not in ("skip", None):
                        malformed = True
                        break
                    parent_in_flight = False
                    parent_completed += 1
                    parent_skipped = True
                    child_state = None
                elif action == "fail":
                    if not parent_in_flight or child_state == "in_flight":
                        malformed = True
                        break
                    parent_in_flight = False
                    parent_completed += 1
                    parent_failed = True
                    child_state = None
                else:
                    malformed = True
                    break
            elif test_name == target:
                if not pkg_started or pkg_ended or not parent_in_flight:
                    malformed = True
                    break
                if action == "run":
                    if child_state is not None:
                        malformed = True
                        break
                    child_state = "in_flight"
                    starts += 1
                    current_output = []
                elif action == "output":
                    if child_state != "in_flight":
                        malformed = True
                        break
                    out = ev.get("Output")
                    if isinstance(out, str):
                        current_output.append(out)
                elif action == "pass":
                    if child_state != "in_flight":
                        malformed = True
                        break
                    child_state = "pass"
                    passes += 1
                    current_output = []
                elif action == "skip":
                    if child_state != "in_flight":
                        malformed = True
                        break
                    child_state = "skip"
                    skips += 1
                    current_output = []
                elif action == "fail":
                    if child_state != "in_flight":
                        malformed = True
                        break
                    child_state = "fail"
                    joined = "".join(current_output)
                    if "got err=<nil>" in joined:
                        nil_failures += 1
                    else:
                        other_failures += 1
                    current_output = []
                else:
                    malformed = True
                    break
            else:
                malformed = True
                break
except OSError:
    malformed = True

completed = passes + nil_failures + other_failures

if malformed:
    classification = "malformed_stream"
elif skips > 0 or pkg_skipped or parent_skipped:
    classification = "skipped"
elif starts == 0:
    classification = "missing"
elif (
    not pkg_started
    or not pkg_ended
    or parent_in_flight
    or child_state == "in_flight"
    or parent_starts != expected
    or parent_completed != expected
    or starts != expected
    or completed != expected
):
    classification = "truncated"
elif nil_failures > 0 and other_failures == 0:
    classification = "reproduced_nil_error"
elif other_failures > 0:
    classification = "other_failure"
elif (
    passes == expected
    and go_status == 0
    and pkg_terminal == "pass"
    and not pkg_failed
    and not parent_failed
):
    classification = "clean_inconclusive"
else:
    classification = "go_failed_after_passes"

exit_code = 0 if classification == "clean_inconclusive" else (go_status if go_status != 0 else 1)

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
