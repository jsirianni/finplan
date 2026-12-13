#!/bin/sh
set -eu

if getent group finplan >/dev/null; then
    if ! getent passwd finplan >/dev/null; then
        echo "Refusing to reuse an existing finplan group without its service account" >&2
        exit 1
    fi
else
    if getent passwd finplan >/dev/null; then
        echo "Refusing to reuse an existing finplan account without its service group" >&2
        exit 1
    fi
    groupadd --system finplan
    useradd --system --gid finplan --home-dir /var/lib/finplan --no-create-home \
        --shell "$(command -v nologin)" finplan
fi

# Refuse to reuse an unrelated login account or grant it access to plan data.
getent passwd finplan | awk -F: '
    $3 != 0 && $4 != 0 && $6 == "/var/lib/finplan" && $7 ~ /^\/(usr\/)?sbin\/nologin$/ { ok=1 }
    END { exit !ok }'
getent shadow finplan | awk -F: '$2 ~ /^[!*]/ { ok=1 } END { exit !ok }'
test "$(id -gn finplan)" = finplan

# The group can read credentials in config.yaml. Reject supplementary members,
# aliases of this GID, and other users with this primary group on every upgrade.
gid=$(id -g finplan)
getent group | awk -F: -v gid="$gid" '
    $3 == gid {
        if ($1 != "finplan" || ($4 != "" && $4 != "finplan")) bad=1
        found=1
    }
    END { exit (bad || !found) }'
getent passwd | awk -F: -v gid="$gid" '
    $4 == gid {
        if ($1 != "finplan") bad=1
        found=1
    }
    END { exit (bad || !found) }'
