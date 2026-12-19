#!/usr/bin/env bash
# Run from the candidate checkout after collecting results/candidate.txt.
set -euo pipefail

echo '### Go benchmark comparison (informational)'
echo "Candidate: $(git rev-parse HEAD)"
echo
if ! baseline=$(git rev-parse --verify --quiet HEAD^1); then
  echo 'No first parent available. Only candidate measurements were collected.'
  exit 0
fi
echo "Baseline: $baseline"
echo

# Reuse the candidate's Makefile so both checkouts get the same flags.
checkout=$(mktemp -d)
git worktree add --detach "$checkout" "$baseline" >&2
trap 'git worktree remove "$checkout"' EXIT
if ! make -s -C "$checkout" -f "$PWD/Makefile" benchmark > results/baseline.txt; then
  echo 'Baseline benchmarks failed. See the raw output for diagnostics.'
  exit 1
fi
if ! grep -q '^Benchmark' results/baseline.txt; then
  echo 'The first parent contains no matching benchmarks. Comparison skipped.'
  exit 0
fi

echo 'A tilde indicates no statistically significant difference.'
echo
echo '```text'
go run golang.org/x/perf/cmd/benchstat@v0.0.0-20261209194708-331cfee220ce \
  -filter '.unit:(sec/op OR B/op OR allocs/op)' results/baseline.txt results/candidate.txt
echo '```'
