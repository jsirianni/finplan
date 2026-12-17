#!/usr/bin/env bash
# Runs only inside the booted guest.
set -euo pipefail
cd /artifacts
if command -v dpkg >/dev/null; then
  dpkg -i ./finplan_*_linux_amd64.deb
  remove() { dpkg --remove finplan; }
else
  rpm -i ./finplan_*_linux_amd64.rpm
  remove() { rpm -e finplan; }
fi

audit=/opt/cinc-auditor/bin/cinc-auditor
unit=finplan.service
url=http://127.0.0.1:8080
db=/var/lib/finplan/data/finplan.db
log=/var/log/finplan/finplan.log
property() { systemctl show "$unit" -p "$1" --value; }
ready() {
  curl -fsS --retry-connrefused --retry 10 --retry-delay 1 --max-time 3 "$url/" -o /tmp/ui
  grep -q app.js /tmp/ui
  systemctl is-active "$unit"
  [[ $(systemctl is-enabled "$unit") == "$1" ]]
  [[ $(ss -Hltpn 'sport = :8080' | awk '{print $4}') == 127.0.0.1:8080 ]]
  ss -Hltpn 'sport = :8080' | grep -F "pid=$(property MainPID),"
}
gone() {
  [[ ! -d /proc/$1 && -z $(ss -Hltn 'sport = :8080') ]]
  grep -q '"msg":"shutdown complete"' "$log"
}
private() {
  [[ -f $1 && ! -L $1 && $(stat -c '%U:%G:%a' "$1") == finplan:finplan:600 ]]
}
files() {
  private "$db"
  private "$db.migrate.lock"
  private "$log"
  for sidecar in "$db"-{journal,wal,shm}; do
    if [[ -e $sidecar || -L $sidecar ]]; then private "$sidecar"; fi
  done
}

[[ $(property LoadState) == loaded && $(property ActiveState) == inactive ]]
[[ $(property UnitFileState) == disabled && $(property MainPID) == 0 ]]
systemctl start "$unit"
ready disabled
"$audit" exec /tests/inspec/service.rb
curl -fsS -H "Origin: $url" -H 'Content-Type: application/json' \
  -d '{"Name":"Systemd fixture"}' "$url/api/v1/plans" > /tmp/plan
id=$(jq -er 'select(.Name == "Systemd fixture") | .ID' /tmp/plan)
files

systemctl enable "$unit"
pid=$(property MainPID)
systemctl stop "$unit"
gone "$pid"
# Fill the existing service-owned file while the process is stopped.
sed -i 's/max_size_mb: 100/max_size_mb: 1/' /etc/finplan/config.yaml
truncate -s 1M "$log"
systemctl start "$unit"
ready enabled
for attempt in {1..50}; do
  if gzip -t /var/log/finplan/finplan-*.log.gz 2>/dev/null; then break; fi
  sleep 0.1
done
for archive in /var/log/finplan/finplan-*.log.gz; do
  gzip -t "$archive"
  private "$archive"
done

pid=$(property MainPID)
systemctl restart "$unit"
ready enabled
active_pid=$(property MainPID)
[[ $active_pid != "$pid" && ! -d /proc/$pid ]]
curl -fsS "$url/api/v1/plans/$id" | jq -e --slurpfile expected /tmp/plan '. == $expected[0]'
files

systemctl disable "$unit"
stops=$(grep -c '"msg":"shutdown complete"' "$log")
remove
gone "$active_pid"
[[ $(grep -c '"msg":"shutdown complete"' "$log") == $((stops + 1)) ]]
[[ $(property LoadState) == not-found && ! -e /usr/lib/systemd/system/finplan.service ]]
[[ -s $db && -s $log && -s $archive ]]
files
