#!/usr/bin/env bash
set -uo pipefail

mkdir -p .velocity
next=1
for f in .velocity/run-*.json; do
  [ -e "$f" ] || break
  base="${f##*/run-}"
  num="${base%.json}"
  case "$num" in
    ''|*[!0-9]*) continue ;;
  esac
  n=$((10#$num + 1))
  if [ "$n" -gt "$next" ]; then
    next="$n"
  fi
done
out=$(printf ".velocity/run-%04d.json" "$next")

if [ "$#" -gt 0 ]; then
  go test -json "$@" | tee "$out"
else
  go test -json ./internal/spikes2/... | tee "$out"
fi
exit "${PIPESTATUS[0]}"
