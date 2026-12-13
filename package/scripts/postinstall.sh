#!/bin/sh
set -eu

# dpkg may unpack the numeric root group for a dynamically allocated group.
chown root:finplan /etc/finplan
chmod 0750 /etc/finplan
if [ -f /etc/finplan/config.yaml ]; then
    chown root:finplan /etc/finplan/config.yaml
    chmod 0640 /etc/finplan/config.yaml
fi

# Create persistent state outside package ownership. Never recursively chown
# existing data or follow a service-controlled child path as root.
install -d -o finplan -g finplan -m 0700 /var/lib/finplan
install -d -o finplan -g finplan -m 0750 /var/log/finplan
runuser -u finplan -- mkdir -p -m 0700 /var/lib/finplan/data
if command -v systemctl >/dev/null 2>&1; then
    systemctl daemon-reload || true
fi
