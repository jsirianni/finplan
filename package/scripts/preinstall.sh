#!/bin/sh
set -eu

if ! getent group finplan >/dev/null; then
    groupadd --system finplan
fi
if ! getent passwd finplan >/dev/null; then
    useradd --system --gid finplan --home-dir /var/lib/finplan --no-create-home \
        --shell "$(command -v nologin)" finplan
fi

# Refuse to reuse an unrelated login account or grant it access to plan data.
getent passwd finplan | awk -F: '
    $3 != 0 && $4 != 0 && $6 == "/var/lib/finplan" && $7 ~ /^\/(usr\/)?sbin\/nologin$/ { ok=1 }
    END { exit !ok }'
getent shadow finplan | awk -F: '$2 ~ /^[!*]/ { ok=1 } END { exit !ok }'
test "$(id -gn finplan)" = finplan
