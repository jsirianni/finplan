#!/bin/sh
set -eu

# Use the module's selected Go toolchain for the scanner's package loading too.
goroot=$(go env GOROOT)
gobin=$(cd "$goroot/bin" && pwd)
export PATH="$gobin:$PATH"
bin=$(mktemp -d)
trap 'rm -rf "$bin"' EXIT

# go run masks the scanner's exit code. Run the pinned binary directly.
GOBIN="$bin" go install golang.org/x/vuln/cmd/govulncheck@v1.11.0 || {
    echo 'govulncheck installation failed' >&2
    exit 1
}
"$bin/govulncheck" ./... || {
    status=$?
    case "$status" in
        3) echo 'govulncheck found reachable vulnerabilities' >&2 ;;
        *) echo "govulncheck scan failed (exit $status)" >&2 ;;
    esac
    exit "$status"
}
