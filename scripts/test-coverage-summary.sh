#!/usr/bin/env bash
set -euo pipefail

packages='finplan/internal/storage
finplan/internal/web'
storage='mode: atomic
finplan/internal/storage/migrate.go:11.2,12.1 1 1'
web='finplan/internal/web/mcp.go:18.2,19.1'

summary() {
  awk -v expected="$packages" -f scripts/coverage-summary.awk
}

summary <<< "$storage
$web 1 1" >/dev/null

# All remaining statements ran, but a whole application package is absent.
if output=$(summary <<< "$storage"); then
  echo 'Coverage passed without the web package' >&2
  exit 1
fi
grep -Fq 'Missing coverage records for `internal/web`' <<< "$output"

if summary <<< "$storage
$web 1 0" >/dev/null 2>&1; then
  echo 'Coverage passed with an unexecuted statement' >&2
  exit 1
fi
