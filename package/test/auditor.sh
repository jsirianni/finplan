#!/usr/bin/env bash
# Extract the self-contained auditor for read-only use inside amd64 test hosts.
set -euo pipefail
cd dist
url=https://packages.cinc.sh/files/stable/cinc-auditor/4.56.58/ubuntu/22.04
if [[ ! -f cinc.deb ]]; then
  curl -fsSL --retry 3 "$url/cinc-auditor_4.56.58-1_amd64.deb" -o cinc.deb
fi
echo '8568732697161926e2016f1900fc248ed4114865a9852c9ded2d99536e9c10f6  cinc.deb' | sha256sum -c -
dpkg-deb -x cinc.deb auditor
