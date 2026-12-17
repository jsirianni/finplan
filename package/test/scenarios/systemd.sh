#!/usr/bin/env bash
set -euo pipefail
bash package/test/boot.sh "$1" systemd "$PWD/dist/release"
