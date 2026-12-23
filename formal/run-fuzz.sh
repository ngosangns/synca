#!/usr/bin/env bash
# Run every Go fuzz target for FUZZTIME each (default 30s). Targets are found in
# the sources, so a new one is picked up without editing this file. Corpus
# findings are written under testdata/fuzz and fail the run.
set -euo pipefail
cd "$(dirname "$0")/../go"

time=${FUZZTIME:-30s}
found=0
status=0
while IFS=: read -r file name; do
  found=$((found + 1))
  pkg="./$(dirname "$file")"
  if go test "$pkg" -run '^$' -fuzz "^${name}\$" -fuzztime "$time" >/dev/null 2>&1; then
    echo "ok    $name ($pkg, $time)"
  else
    echo "FAIL  $name ($pkg); reproduce: go test $pkg -fuzz '^${name}\$' -fuzztime $time"
    status=1
  fi
done < <(grep -rhoE --include='*_test.go' '^func Fuzz[A-Za-z0-9_]+' internal | sed 's/^func //' | while read -r name; do
  echo "$(grep -rlE --include='*_test.go' "^func ${name}\(" internal | head -1):$name"
done)
[ "$found" -gt 0 ] || { echo "no fuzz targets found"; exit 1; }
exit $status
