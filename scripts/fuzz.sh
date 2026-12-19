#!/usr/bin/env bash
set -euo pipefail

duration=${1:-10s}
status=0

fuzz() {
    local package=$1 target=$2 input
    echo "Fuzzing $package $target for $duration"
    if go test "$package" -run='^$' -fuzz="^$target$" -fuzztime="$duration" -fuzzminimizetime=5s -parallel=2; then
        return
    fi

    status=1
    {
        echo "### Failed: $package $target"
        for input in "$package/testdata/fuzz/$target/"*; do
            [[ -f "$input" ]] || continue
            printf 'Replay `%s` with `go test %s -run=^%s$/^%s$`\n\n' "$input" "$package" "$target" "${input##*/}"
        done
    } | tee -a "${GITHUB_STEP_SUMMARY:-/dev/null}"
}

fuzz ./internal/finance FuzzCashConservation
fuzz ./internal/finance FuzzEstimateTaxes
fuzz ./internal/finance FuzzPlanValidation
fuzz ./internal/web FuzzReplacementJSON
fuzz ./internal/config FuzzServerPort
exit "$status"
