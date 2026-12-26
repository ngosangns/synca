#!/bin/sh
# Go tests with coverage across packages. Fails below the floor.
#
#   scripts/coverage.sh [floor]
set -eu
floor=${1:-85}
cd "$(dirname "$0")/../go"
profile=$(mktemp)
trap 'rm -f "$profile"' EXIT
go test -count=1 -shuffle=on -coverpkg=./... -coverprofile="$profile" ./...
total=$(go tool cover -func="$profile" | awk '/^total:/ {sub("%", "", $NF); print $NF}')
echo "statement coverage: $total% (floor $floor%)"
awk -v t="$total" -v f="$floor" 'BEGIN { exit !(t + 0 >= f + 0) }'
