#!/usr/bin/env bash
set -euo pipefail
finish() {
  if [[ $? != 0 ]]; then journalctl -u finplan.service --no-pager || true; fi
  systemctl poweroff --no-block
}
trap finish EXIT
[[ $(cat /proc/1/comm) == systemd ]]
ip link set lo up
bash "/tests/$1.sh"
touch /package-check-passed
