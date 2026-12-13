#!/usr/bin/env bash
# Test scriptlet arguments and service policy without touching the host.
set -euo pipefail

record() { printf '%s\n' "$*"; }
groupadd() { record groupadd "$@"; }
useradd() { record useradd "$@"; }
chown() { record chown "$@"; }
chmod() { record chmod "$@"; }
install() { record install "$@"; }
runuser() { record runuser "$@"; }
systemctl() { record systemctl "$@"; return 1; } # no running systemd
nologin() { return 1; }
id() { if [[ $1 == -g ]]; then echo 300; else echo finplan; fi; }
getent() {
  case "$1" in
    group)
      if [[ $state == fresh && $# == 2 ]]; then return 2; fi
      echo "finplan:x:300:$members"
      if [[ $state == alias ]]; then echo "staff:x:300:alice"; fi
      ;;
    passwd)
      if [[ $state == orphan || ($state == fresh && $seen == 0) ]]; then seen=1; return 2; fi
      if [[ $state == shared && $# == 1 ]]; then echo "alice:x:400:300::/home/alice:/bin/bash"; fi
      echo "finplan:x:300:300::/var/lib/finplan:$shell"
      ;;
    shadow) echo "finplan:$password:1:0:99999:7:::" ;;
  esac
}
shell=/usr/sbin/nologin
password='!'
state=fresh
seen=0
members=
created=$(source package/scripts/preinstall.sh)
[[ $created == *groupadd* && $created == *useradd* ]]
state=upgrade
[[ -z $(source package/scripts/preinstall.sh) ]]
# Run failures in independent shells so set -e still applies.
reject_account() {
  set +e
  ( source package/scripts/preinstall.sh )
  rc=$?
  set -e
  [[ $rc != 0 ]]
}
shell=/bin/bash
reject_account
shell=/sbin/nologin
password=unlocked
reject_account
password='!'
members=alice
reject_account
members=finplan
[[ -z $(source package/scripts/preinstall.sh) ]]
for state in orphan alias shared; do
  reject_account
done

for action in configure 1 2; do
  output=$(source package/scripts/postinstall.sh "$action")
  [[ $output == *'/var/lib/finplan/data'* && $output == *'/var/log/finplan'* ]]
  [[ $(grep '^systemctl' <<<"$output") == 'systemctl daemon-reload' ]]
done
for action in upgrade deconfigure 1 2; do
  [[ -z $(source package/scripts/preremove.sh "$action") ]]
done
for action in remove 0; do
  [[ $(source package/scripts/preremove.sh "$action") == 'systemctl stop finplan.service' ]]
  [[ $(source package/scripts/postremove.sh "$action") == 'systemctl daemon-reload' ]]
done

for setting in User=finplan Group=finplan WorkingDirectory=/var/lib/finplan \
    UMask=0077 StateDirectory=finplan LogsDirectory=finplan \
    NoNewPrivileges=yes CapabilityBoundingSet= AmbientCapabilities= \
    ProtectSystem=strict ProtectHome=yes PrivateTmp=yes PrivateDevices=yes \
    ProtectKernelTunables=yes ProtectKernelModules=yes ProtectKernelLogs=yes \
    ProtectControlGroups=yes RestrictSUIDSGID=yes RestrictRealtime=yes \
    RestrictNamespaces=yes LockPersonality=yes MemoryDenyWriteExecute=yes \
    'RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6'; do
  grep -Fxq "$setting" package/finplan.service
done
