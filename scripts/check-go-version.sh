#!/usr/bin/env bash
set -euo pipefail

expected=$(go list -m -f 'go{{.GoVersion}}')
actual=$(go version -m "$1" | awk 'NR == 1 { print $NF }')
if [[ "$actual" != "$expected" ]]; then
  echo "$1 was built with ${actual:-an unknown compiler}, expected $expected from go.mod" >&2
  exit 1
fi
echo "$1 was built with $actual"
