#!/usr/bin/env bash
# Runs as root only inside a disposable distribution container.
set -euo pipefail
cd /artifacts
package="./${1:?missing package filename}"
arch=${2:?missing distribution architecture}
[[ -f $package ]]

# Let the distribution resolve runtime dependencies before adding test tools.
if command -v dpkg >/dev/null; then
  [[ $(dpkg --print-architecture) == "$arch" ]]
  export DEBIAN_FRONTEND=noninteractive
  # Debian slim normally skips documentation. Keep the guide for both
  # the initial APT transaction and the direct dpkg reinstall below.
  printf '%s\n' 'path-include=/usr/share/doc/finplan' \
    'path-include=/usr/share/doc/finplan/CONFIGURATION.md' > /etc/dpkg/dpkg.cfg.d/zz-finplan
  apt-get update -qq
  apt-get install -y --no-install-recommends "$package"
  [[ $(dpkg-query -W -f='${Architecture} ${db:Status-Status}' finplan) == "$arch installed" ]]
  apt-get install -y --no-install-recommends systemd curl gzip jq
  reinstall_package() { dpkg --force-confold -i "$package"; }
  remove_package() { dpkg -r finplan; }
else
  [[ $(rpm --eval '%{_arch}') == "$arch" ]]
  dnf -y --setopt=install_weak_deps=False install "$package"
  [[ $(rpm -q --qf '%{ARCH}' finplan) == "$arch" ]]
  dnf -y --setopt=install_weak_deps=False install systemd gzip diffutils jq
  reinstall_package() { rpm -Uvh --replacepkgs "$package"; }
  remove_package() { rpm -e finplan; }
fi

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
mode /usr/share/doc/finplan/CONFIGURATION.md root:root:644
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
id=$(jq -er 'select(.Name == "Package smoke") | .ID' /tmp/created)
jq '.People[0].Income = 9200000 | .Spending = 5200000' /tmp/created > /tmp/edit
curl -fsS -X PUT -H "Origin: $url" --json @/tmp/edit "$url/api/v1/plans/$id" -o /tmp/saved
jq -e '.Revision == 2 and .People[0].Income == 9200000 and .Spending == 5200000' /tmp/saved
stop
mode "$db" finplan:finplan:600
mode "$log" finplan:finplan:600

# Reinstall over operator changes and trigger rollover on the next write.
sed -i 's/max_size_mb: 100/max_size_mb: 1/' "$config"
cp "$config" /tmp/edited.yaml
truncate -s 1M "$log"
reinstall_package
cmp "$config" /tmp/edited.yaml
mode "$config" root:finplan:640
mode /usr/share/doc/finplan/CONFIGURATION.md root:root:644
start
curl -fsS "$url/api/v1/plans" -o /tmp/plans
grep -q 'Package smoke' /tmp/plans
curl -fsS "$url/api/v1/plans/$id" -o /tmp/restored
jq -es 'length == 2 and .[0] == .[1]' /tmp/saved /tmp/restored
for attempt in {1..50}; do
  if gzip -t /var/log/finplan/finplan-*.log.gz 2>/dev/null; then break; fi
  sleep 0.1
done
gzip -t /var/log/finplan/finplan-*.log.gz
stop

remove_package
[[ ! -e /usr/bin/finplan && ! -e $unit && -s $db && -s $log ]]
mode "$db" finplan:finplan:600
mode "$log" finplan:finplan:600
id finplan
