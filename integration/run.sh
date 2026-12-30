#!/usr/bin/env bash
# Set TENTURA_DIR to exercise a separate configured Tentura worktree.
set -euo pipefail
cd "$(dirname "$0")/.."
tentura=$(cd "${TENTURA_DIR:-../tentura}" && pwd)
work=$(mktemp -d)
trap 'rm -f -- "$work/peer" "$work/peer.log" "$work/tentura" "$work/assistant/integration/tentura_test.dart"; rmdir -- "$work/assistant/integration" "$work/assistant" "$work"' EXIT
mkdir -p "$work/assistant/integration"
ln -s "$tentura" "$work/tentura"
cp integration/tentura_test.dart "$work/assistant/integration/"
export GO_PEER="$work/peer"
go test -c ./internal/tentura -o "$GO_PEER"
target="$work/assistant/integration/tentura_test.dart"
cd "$tentura/packages/server"
../../scripts/run_with_test_cleanup.sh --timeout 5m -- dart test -t pg -r expanded "$target" | tee "$GO_PEER.log"
grep -q -- '--- PASS: TestTenturaPeer' "$GO_PEER.log"
