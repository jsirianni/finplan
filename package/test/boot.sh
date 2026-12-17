#!/usr/bin/env bash
# Prepare a distribution root with Docker, then boot its real init with nspawn.
# Requires an ephemeral amd64 Ubuntu runner. No host services or ports are used.
set -euo pipefail
image=$1
scenario=$2
artifacts=$3
bash package/test/auditor.sh
if ! command -v systemd-nspawn >/dev/null; then
  sudo apt-get update -qq
  sudo apt-get install -y systemd-container
fi

work=$(mktemp -d)
root=$work/root
mkdir "$root"
name=finplan-$(basename "$work" | tr -d .)
cleanup() {
  docker rm -f "$name" >/dev/null || true
  sudo rm -rf -- "$work"
}
trap cleanup EXIT
docker run --name "$name" --platform linux/amd64 "$image" bash -euc '
  if command -v apt-get >/dev/null; then
    export DEBIAN_FRONTEND=noninteractive
    apt-get update -qq
    apt-get install -y --no-install-recommends systemd-sysv dbus passwd util-linux curl jq gzip iproute2 procps
  else
    dnf -y install systemd dbus shadow-utils util-linux curl-minimal jq gzip iproute procps-ng diffutils libxcrypt-compat
  fi
'
docker export "$name" | sudo tar --numeric-owner -xpf - -C "$root"
sudo tee "$root/etc/systemd/system/package-check.service" >/dev/null <<EOF
[Unit]
Description=Exercise the packaged Finplan service
[Service]
Type=oneshot
ExecStart=/bin/bash /tests/guest.sh $scenario
StandardOutput=journal+console
StandardError=journal+console
TimeoutStartSec=4min
[Install]
WantedBy=multi-user.target
EOF
sudo systemctl --root="$root" enable package-check.service
sudo timeout --kill-after=20s 5m systemd-nspawn --boot --quiet --console=pipe \
  --machine="$name" --directory="$root" --private-network --settings=no --capability=CAP_SYS_PTRACE \
  --bind-ro="$PWD/dist/auditor/opt/cinc-auditor:/opt/cinc-auditor" \
  --bind-ro="$PWD/package/test:/tests" --bind-ro="$artifacts:/artifacts"
# A boot failure, missing manager, timeout or early shutdown cannot pass.
sudo test -f "$root/package-check-passed"
