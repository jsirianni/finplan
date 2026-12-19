# Finplan contributor instructions

## Local checks

Always run `go fix ./...` locally from the repository root before committing.
Review and include any resulting changes. CI fails if `go fix ./...` leaves
a diff.

## Breaking changes

Apply this rule to all compatibility boundaries, including public APIs, CLI
behavior, configuration, database schemas and persisted data.

A breaking change is permitted only when **both** conditions hold.

1. The exact tag `v1.0.0` has never been pushed to the upstream repository.
2. The introducing PR title ends with the exact, case-sensitive suffix
   `(Breaking)`. For example, `Adopt Goose for database migrations (Breaking)`.

Before introducing a break and again during PR review, verify that `origin`
points to `jsirianni/finplan` and run
`git ls-remote --tags --refs origin refs/tags/v1.0.0`. An empty result from a
successful query indicates the tag is absent. A failed query leaves GA status
unknown. Resolve that uncertainty before proceeding. Local tags alone are
insufficient. Prerelease tags do not trigger GA.

Review the actual diff for breaks, including those in unmarked PRs. Require
the suffix before merging and explain the impact and any manual steps in the
PR description. Before GA, prefer removing obsolete compatibility paths when
that simplifies the design.

## From GA onward

Pushing `v1.0.0` permanently closes the exception. Deleting the tag cannot
reopen it. Reject breaking changes even if the PR title carries the suffix.
Preserve existing data across supported upgrades without requiring database
recreation. Never edit, reorder or squash released migrations. Add a new
forward migration and upgrade tests for each schema change.
