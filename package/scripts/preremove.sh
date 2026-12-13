#!/bin/sh
set -eu

# dpkg passes "remove" and RPM passes the number of instances remaining.
case "${1:-}" in
    remove|0)
        if command -v systemctl >/dev/null 2>&1; then
            systemctl stop finplan.service || true
        fi
        ;;
esac
