#!/usr/bin/env bash
set -euo pipefail
image=${1:?pass the assistant image}
test "$(docker image inspect "$image" --format '{{.Config.User}}')" = 65532:65532
# No network or credentials. Verify the entrypoint runs and rejects empty config.
status=0
output=$(timeout 30s docker run --rm --network none --read-only --cap-drop ALL "$image" 2>&1) || status=$?
[[ $status == 1 && $output == *'missing '* ]] || { echo "$output" >&2; exit 1; }
docker image inspect "$image" --format 'Runtime image size: {{.Size}} bytes'
