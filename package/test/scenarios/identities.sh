#!/usr/bin/env bash
# Build one dependency layer, then start a fresh network-isolated account
# database for every case. Never alter the runner's passwd or group files.
set -euo pipefail
bash package/test/auditor.sh
base=$(docker build --quiet --platform linux/amd64 --build-arg "BASE=$1" - <<'EOF'
ARG BASE
FROM ${BASE}
RUN if command -v apt-get >/dev/null; then \
      apt-get update -qq && apt-get install -y --no-install-recommends passwd util-linux; \
    else \
      dnf -y install shadow-utils util-linux libxcrypt-compat; \
    fi
EOF
)
for fixture in exclusive group-only user-only login-shell unlocked wrong-home \
               wrong-group root-uid root-gid supplementary primary alias child-links; do
  echo "Testing $fixture on $1"
  docker run --rm --network=none \
    -v "$PWD/dist/release:/artifacts:ro" \
    -v "$PWD/dist/auditor/opt/cinc-auditor:/opt/cinc-auditor:ro" \
    -v "$PWD/package/test:/tests:ro" \
    "$base" bash /tests/identities.sh "$fixture"
done
