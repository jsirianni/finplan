#!/usr/bin/env bash
# Inside a fresh container only. The first transaction must resolve all deps.
set -euo pipefail
cd /artifacts
shopt -s nullglob
config=/etc/finplan/config.yaml
if command -v apt-get >/dev/null; then
  packages=(./finplan_*_linux_amd64.deb)
  [[ ${#packages[@]} == 1 ]]
  version=$(dpkg-deb -f "$packages" Version)
  [[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+ ]]
  apt-get update -qq
  # Debian slim excludes documentation by default. Keep the package guide
  # for this transaction so the audit can check the actual installed file.
  apt-get install -y --no-install-recommends \
    -o 'Dpkg::Options::=--path-include=/usr/share/doc/finplan' \
    -o 'Dpkg::Options::=--path-include=/usr/share/doc/finplan/CONFIGURATION.md' "$packages"
  [[ $(dpkg-query -W -f='${Package} ${Version} ${Architecture}' finplan) == "finplan $version amd64" ]]
  depends=$(dpkg-query -W -f='${Depends}' finplan | tr -d ' ')
  for dep in passwd util-linux; do [[ ,$depends, == *,"$dep",* ]]; done
  dpkg-query -W -f='${Conffiles}\n' finplan | grep -F " $config "
  remove() { apt-get remove -y finplan; }
  retained=$config
else
  packages=(./finplan_*_linux_amd64.rpm)
  [[ ${#packages[@]} == 1 ]]
  version=$(rpm -qp --qf '%{VERSION}-%{RELEASE}' "$packages")
  [[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+ ]]
  dnf -y --setopt=install_weak_deps=False install "$packages"
  [[ $(rpm -q --qf '%{NAME} %{VERSION}-%{RELEASE} %{ARCH}' finplan) == "finplan $version x86_64" ]]
  for dep in shadow-utils util-linux; do rpm -qR finplan | grep -Fx "$dep"; done
  rpm -q --qf '[%{FILENAMES} %{FILEFLAGS:fflags}\n]' finplan | grep -E '^/etc/finplan/config\.yaml (cn|nc)$'
  # The Ubuntu auditor's Ruby needs libcrypt.so.1. Install only after Finplan.
  dnf -y install libxcrypt-compat
  remove() { dnf -y --setopt=clean_requirements_on_remove=False remove finplan; }
  retained=$config.rpmsave
fi

audit=/opt/cinc-auditor/bin/cinc-auditor
"$audit" exec /tests/inspec/installed.rb
echo '# retained operator change' >> "$config"
cp "$config" /tmp/operator.yaml
runuser -u finplan -- sh -ec '
  umask 077
  echo "saved data" > /var/lib/finplan/data/finplan.db
  echo "saved log" > /var/log/finplan/finplan.log
'
remove
[[ $(sha256sum < "$retained") == "$(sha256sum < /tmp/operator.yaml)" ]]
if [[ $retained != "$config" ]]; then [[ ! -e $config ]]; fi
"$audit" exec /tests/inspec/removed.rb
