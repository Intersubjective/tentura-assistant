#!/usr/bin/env bash
# Place the assistant next to a configured Tentura checkout named "tentura".
set -euo pipefail
cd "$(dirname "$0")/.."
work=$(mktemp -d)
trap 'rm -f -- "$work/peer" "$work/peer.log"; rmdir -- "$work"' EXIT
export GO_PEER="$work/peer"
go test -c ./internal/tentura -o "$GO_PEER"
target="$PWD/integration/tentura_test.dart"
cd ../tentura/packages/server
../../scripts/run_with_test_cleanup.sh --timeout 5m -- dart test -t pg -r expanded "$target" | tee "$GO_PEER.log"
grep -q -- '--- PASS: TestTenturaPeer' "$GO_PEER.log"
