#!/usr/bin/env bash
# Runs as root only inside a disposable distribution container.
set -euo pipefail
cd /artifacts
if command -v dpkg >/dev/null; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y --no-install-recommends systemd passwd util-linux curl gzip
  package=(finplan_*_linux_amd64.deb)
  install_package() { dpkg --force-confold -i "$package"; }
  remove_package() { dpkg -r finplan; }
else
  dnf -y --setopt=install_weak_deps=False install systemd util-linux shadow-utils gzip diffutils
  package=(finplan_*_linux_amd64.rpm)
  install_package() { rpm -Uvh --replacepkgs "$package"; }
  remove_package() { rpm -e finplan; }
fi

install_package
unit=/usr/lib/systemd/system/finplan.service
config=/etc/finplan/config.yaml
db=/var/lib/finplan/data/finplan.db
log=/var/log/finplan/finplan.log
systemd-analyze verify "$unit"
grep -Fx 'ExecStart=/usr/bin/finplan --config /etc/finplan/config.yaml' "$unit"
[[ $(id -u finplan) != 0 && $(id -gn finplan) == finplan ]]
getent passwd finplan | grep -q '/nologin$'
getent shadow finplan | grep -q '^finplan:[!*]'
[[ ! -e $db && ! -e $log ]]
mode() { [[ $(stat -c '%U:%G:%a' "$1") == "$2" ]] || { stat "$1"; exit 1; }; }
if command -v dpkg >/dev/null; then
  dpkg-query -W -f='${Conffiles}\n' finplan | grep -Fq "$config"
else
  rpm -q --qf '[%{FILENAMES} %{FILEFLAGS:fflags}\n]' finplan | grep -E "^$config .*n"
fi
mode /usr/bin/finplan root:root:755
mode "$unit" root:root:644
mode /etc/finplan root:finplan:750
mode "$config" root:finplan:640
mode /var/lib/finplan finplan:finplan:700
mode /var/lib/finplan/data finplan:finplan:700
mode /var/log/finplan finplan:finplan:750

url=http://127.0.0.1:8080
start() {
  setpriv --reuid=finplan --regid=finplan --init-groups /usr/bin/finplan --config "$config" &
  pid=$!
  curl -fsS --retry-connrefused --retry 10 --retry-delay 1 --max-time 3 "$url/" -o /tmp/page
  grep -q app.js /tmp/page
}
stop() {
  kill -TERM "$pid"
  wait "$pid"
  grep -q '"msg":"shutdown complete"' "$log"
}

start
curl -fsS -H "Origin: $url" -H 'Content-Type: application/json' -d '{"Name":"Package smoke"}' "$url/api/v1/plans" -o /tmp/created
grep -q 'Package smoke' /tmp/created
stop
mode "$db" finplan:finplan:600
mode "$log" finplan:finplan:600

# Reinstall over operator changes and trigger rollover on the next write.
sed -i 's/max_size_mb: 100/max_size_mb: 1/' "$config"
cp "$config" /tmp/edited.yaml
truncate -s 1M "$log"
install_package
cmp "$config" /tmp/edited.yaml
mode "$config" root:finplan:640
start
curl -fsS "$url/api/v1/plans" -o /tmp/plans
grep -q 'Package smoke' /tmp/plans
for attempt in {1..50}; do
  if gzip -t /var/log/finplan/finplan-*.log.gz 2>/dev/null; then break; fi
  sleep 0.1
done
gzip -t /var/log/finplan/finplan-*.log.gz
stop

remove_package
[[ ! -e /usr/bin/finplan && ! -e $unit && -s $db && -s $log ]]
id finplan
