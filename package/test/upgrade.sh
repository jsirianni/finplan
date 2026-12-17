#!/usr/bin/env bash
# Runs in a fresh, booted guest with all package dependencies available offline.
set -euo pipefail
cd /artifacts
unit=finplan.service
config=/etc/finplan/config.yaml
log=/var/log/finplan/finplan.log
url=http://127.0.0.1:9081
api=$url/api/v1

if command -v apt-get >/dev/null; then
  export DEBIAN_FRONTEND=noninteractive
  install_version() {
    apt-get -y -o Dpkg::Options::=--force-confold install "./$1/finplan_${1}_linux_amd64.deb"
    [[ $(dpkg-query -W -f='${Version}' finplan) == "$1" ]]
  }
  incoming=$config.dpkg-dist
else
  install_version() {
    dnf -y --disablerepo='*' install "./$1/finplan_${1}_linux_amd64.rpm"
    [[ $(rpm -q --qf '%{VERSION}' finplan) == "$1" ]]
  }
  incoming=$config.rpmnew
fi

pid() { systemctl show -P MainPID "$unit"; }
ready() {
  curl -fsS --max-time 3 --retry-connrefused --retry 10 --retry-delay 1 "$url/" -o /tmp/ui
  grep -q app.js /tmp/ui
}
write_json() {
  curl -fsS -H "Origin: $url" -H 'Content-Type: application/json' \
    -X "$1" --data-binary "$3" "$api/$2"
}
read_back() {
  curl -fsS "$api/plans/$id" | jq -e --slurpfile saved /tmp/saved '. == $saved[0]'
  curl -fsS "$api/preferences" | jq -e --slurpfile prefs /tmp/prefs '. == $prefs[0]'
}

install_version 0.0.1
cmp "$config" 0.0.1.yaml
sed -i 's/port: 8080/port: 9081/' "$config"
cp "$config" /tmp/operator
systemctl start "$unit"
ready
write_json POST plans '{"Name":"Saved across an upgrade"}' > /tmp/created
id=$(jq -er '.ID' /tmp/created)
jq '.Spending = 123456 | .Assets[0].Amount = 987654' /tmp/created > /tmp/edit
write_json PUT "plans/$id" @/tmp/edit > /tmp/saved
jq -e '.Revision == 2 and .Spending == 123456 and .Assets[0].Amount == 987654' /tmp/saved
jq -n --arg id "$id" '{Selected: $id, Real: true, Theme: "dark"}' > /tmp/prefs
write_json PUT preferences @/tmp/prefs
read_back

case $(cat state) in
  active) systemctl enable "$unit" ;;
  inactive) systemctl stop "$unit" ;;
  *) exit 1 ;;
esac
old_pid=$(pid)
cp /usr/bin/finplan /tmp/old-binary
id -u finplan > /tmp/old-uid
id -g finplan > /tmp/old-gid
sha256sum /var/lib/finplan/data/finplan.db "$log" > /tmp/before

install_version 0.0.2
cmp "$config" /tmp/operator
cmp "$incoming" 0.0.2.yaml
grep -q 'max_backups: 8' "$incoming"
[[ $(stat -c '%U:%a' "$incoming") == root:640 ]]
# dpkg can unpack a dynamically allocated group as root. RPM resolves
# the group by name while installing the new defaults.
if [[ $incoming == *.rpmnew ]]; then
  [[ $(stat -c '%G' "$incoming") == finplan ]]
else
  [[ $(stat -c '%G' "$incoming") =~ ^(root|finplan)$ ]]
fi
[[ $(pid) == "$old_pid" ]]
[[ $(sha256sum < /usr/bin/finplan) != "$(sha256sum < /tmp/old-binary)" ]]
/opt/cinc-auditor/bin/cinc-auditor exec /tests/inspec/upgrade.rb
if [[ $(cat state) == active ]]; then
  cmp "/proc/$old_pid/exe" /tmp/old-binary
  read_back
fi

# Only the operator restart should activate the new binary and write a new
# startup record. Both installation states must still use the edited port.
systemctl restart "$unit"
ready
[[ $(pid) != "$old_pid" ]]
cmp "/proc/$(pid)/exe" /usr/bin/finplan
read_back
jq -se '[.[] | select(.msg == "listening" and .address == "127.0.0.1:9081")] | length == 2' "$log"
systemctl stop "$unit"
