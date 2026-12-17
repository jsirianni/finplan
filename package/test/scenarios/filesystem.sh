#!/usr/bin/env bash
# Run from the checkout after a snapshot build, passing the CI image tag.
set -euo pipefail
bash package/test/auditor.sh
docker run --rm --platform linux/amd64 \
  -v "$PWD/dist/release:/artifacts:ro" \
  -v "$PWD/dist/auditor/opt/cinc-auditor:/opt/cinc-auditor:ro" \
  -v "$PWD/package/test:/tests:ro" \
  "$1" bash /tests/filesystem.sh
