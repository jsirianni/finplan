#!/usr/bin/env bash
# Synthetic IDs and fixtures, only inside the scenario's disposable container.
set -euo pipefail
[[ -f /.dockerenv && -d /artifacts ]]
export LC_ALL=C
cd /artifacts
if command -v dpkg >/dev/null; then
  transaction() { dpkg --force-confold -i ./finplan_*_linux_amd64.deb; }
  rejection='pre-installation script'
else
  transaction() { rpm -Uvh --replacepkgs ./finplan_*_linux_amd64.rpm; }
  rejection='%pre(in)?\(finplan'
fi

# Require a preinstall failure, not a broken artifact or missing dependency.
# Compare bytes and numeric metadata so an aliased ID can't hide a chown.
refuse() {
  local before
  before=$(snapshot "$@")
  if transaction > /tmp/result 2>&1; then
    cat /tmp/result
    echo "Unexpected transaction success" >&2
    exit 1
  fi
  cat /tmp/result
  grep -E "$rejection" /tmp/result
  [[ $(snapshot "$@") == "$before" ]]
}
snapshot() {
  stat -c '%n %u:%g:%a' "$@"
  sha256sum "$@"
}
extra_member() { useradd -r -M -g fixturegroup -G finplan extra; }

fixture=$1
config=/etc/finplan/config.yaml
state=/var/lib/finplan
logs=/var/log/finplan
unit=/usr/lib/systemd/system/finplan.service
groupadd -r fixturegroup
case $fixture in
  user-only) ;;
  root-gid) groupadd -r -o -g 0 finplan ;;
  *) groupadd -r -g 852 finplan ;;
esac

gid=finplan
home=$state
shell=$(command -v nologin)
uid=(-u 851)
case $fixture in
  user-only|wrong-group) gid=fixturegroup ;;
  wrong-home) home=/srv/unrelated ;;
  login-shell) shell=/bin/bash ;;
  root-uid) uid=(-o -u 0) ;;
esac
if [[ $fixture != group-only ]]; then
  useradd -r -N -M -l -g "$gid" -d "$home" -s "$shell" "${uid[@]}" finplan
fi

case $fixture in
  # Non-lock marker, deliberately not a usable password hash.
  unlocked) usermod -p synthetic-placeholder finplan ;;
  supplementary) extra_member ;;
  primary) useradd -r -M -g finplan extra ;;
  alias) groupadd -r -o -g 852 shared ;;
  exclusive)
    transaction
    [[ $(id -u finplan) == 851 && $(id -g finplan) == 852 ]]
    echo '# operator edit' >> "$config"
    extra_member
    refuse "$config" "$unit" /usr/bin/finplan
    /opt/cinc-auditor/bin/cinc-auditor exec /tests/inspec/identity.rb
    exit 0
    ;;
  child-links)
    install -d -o finplan -g finplan -m 0700 "$state" "$logs"
    install -d -m 0755 /srv/unrelated
    echo 'operator data' > /srv/unrelated/protected
    chmod 0600 /srv/unrelated/protected
    before=$(snapshot /srv/unrelated/protected)
    runuser -u finplan -- ln -s /srv/unrelated "$state/data"
    runuser -u finplan -- ln -s /srv/unrelated/protected "$logs/finplan.log"
    transaction
    [[ $(snapshot /srv/unrelated/protected) == "$before" ]]
    [[ $(stat -c '%u:%g:%a' /srv/unrelated) == 0:0:755 ]]
    [[ $(readlink "$state/data") == /srv/unrelated ]]
    [[ $(readlink "$logs/finplan.log") == /srv/unrelated/protected ]]
    exit 0
    ;;
esac

install -d -m 0700 /etc/finplan "$state/data" "$logs"
files=("$config" "$state/data/finplan.db" "$logs/finplan.log")
for path in "${files[@]}"; do
  echo "existing $path" > "$path"
  chown root:fixturegroup "$path"
  chmod 0600 "$path"
done
refuse "${files[@]}"
[[ ! -e /usr/bin/finplan && ! -e $unit ]]
