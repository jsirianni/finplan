# Finplan

A financial independence planner with local and Google sign-in modes. Create standalone scenarios for one person or a couple, project annual balances in USD, and compare assumptions by switching between named plans. A single binary includes the UI, tax assumptions, migrations and both SQLite and PostgreSQL drivers. The default local mode works offline. See [Sign-in and plan ownership](AUTHENTICATION.md) for Google setup and deployment. [API keys](AUTHENTICATION.md#api-keys) let trusted tools work with your plans over HTTPS.

Hosted operators can enable [read-only MCP access](MCP.md). With your approval, a connected app can [compare a baseline with a temporary $5,000 spending increase](MCP-TOOLS.md#compare-two-runs-with-run_projection) without changing the saved plan. Local mode stays offline.

Read [Initial goals and design decisions](DECISIONS.md) for the reasons behind named plans, annual accounting, local storage and the scope of the first release.

## Run

On Windows, launch `finplan.exe` or use PowerShell.

```powershell
.\finplan.exe
```

On Linux, [install a DEB or RPM with a systemd service](RELEASING.md#linux-packages) or run `./finplan` from the archive. Use `--config config.yaml` for a [YAML configuration file and the complete environment and flag mapping](CONFIGURATION.md#sources-and-precedence). Open [127.0.0.1:8080](http://127.0.0.1:8080/) in a browser on the same computer. Keep the process running while editing. Press Ctrl+C after the status says **Saved** to stop the server. If the port is busy, use `--server-port 9090` or `--server-port 0` for a free port and follow the printed address.

The database path defaults to `%APPDATA%\finplan\finplan.db` on Windows and `$XDG_CONFIG_HOME/finplan/finplan.db` (usually `~/.config/finplan/finplan.db`) on Linux. Override with `--database-path "D:\Finance\finplan.db"`. To back up, stop the app and copy that file. To review a backup, run with `--database-path` pointing at a separate copy.

For an external PostgreSQL server, see [Database setup and integration testing](DATABASE.md). Set `FINPLAN_DATABASE_DRIVER=postgres` and `FINPLAN_DATABASE_URL` together. In the release image, also clear the inherited SQLite path with `-e FINPLAN_DATABASE_PATH=`. SQLite remains the default.

**Development database reset.** Revision history and the new activity constraints change the initial schema even with MCP disabled. Stop Finplan, preserve the previous disposable database and start with a [fresh SQLite file or empty PostgreSQL schema](MCP.md#initialize-a-development-database). Goose skips an already applied version 1. Finplan never resets or converts an existing database. Sign in and issue new [API keys](AUTHENTICATION.md#api-keys) with explicit permissions and a lifetime. Update issuance clients to send `LifetimeSeconds`.

**Privacy.** SQLite stores inputs unencrypted. Use a private folder on a trusted computer. The server defaults to IPv4 loopback and checks host and origin. Local mode has no login, so other local processes and users on the computer could access the data while it runs. See [environment configuration and safe container deployment](CONFIGURATION.md) before changing the listener or using a proxy.

## Runtime logs

Each runtime line is a JSON object with UTC time, level and message. By default, standard output carries startup, the listening URL and graceful shutdown. Standard error carries startup failures, HTTP server diagnostics and one error per 5xx response. Each 5xx record includes the status, method and route pattern. Ordinary 4xx responses stay out of the logs. A fatal error exits with status 1. Use `--help` for plain-text usage.

```json
{"time":"2026-01-01T12:00:00Z","level":"INFO","msg":"listening","address":"127.0.0.1:8080","url":"http://127.0.0.1:8080/","database":"SQLite"}
{"time":"2026-01-01T12:01:00Z","level":"ERROR","msg":"startup failed","reason":"cannot bind listener"}
```

For [rotating file logs](CONFIGURATION.md#server-logging), set `logging.output` to `file` and configure `logging.file.path`. The logger omits the database path and raw errors. Server diagnostics report their source without request data or panic text. Ctrl+C and SIGTERM trigger graceful shutdown.

## REST API

With Finplan running, open the [Swagger UI reference](http://127.0.0.1:8080/docs/) or fetch the [OpenAPI 3.1 document](http://127.0.0.1:8080/openapi.json). Use the running server origin followed by `/docs/` or `/openapi.json` if the port or host differs. Paste the address directly into the browser if a cross-site link returns 403. Both are public in local and hosted modes. Fetch them without credentials. The read-only reference loads the same JSON and all assets from the binary, including when offline.

For automation on a hosted HTTPS deployment, create a [scoped API key](AUTHENTICATION.md#api-keys). Select a fixed lifetime and [review activity or rotate the key](AUTHENTICATION.md#investigate-key-activity). The default **Analyze** preset reads plans and runs calculations without editing saved data. For the asset example, select only `plans:read` and `plans:write`. Follow the [Node.js walkthrough](AUTHENTICATION.md#add-an-asset-from-nodejs) to run [the example client](scripts/add-asset.mjs) against a disposable plan. It discovers the operations by ID, fetches the current plan, submits a targeted $100 cash addition and checks that all other inputs survived. On HTTP 409, review the latest revision and reapply only changes that are still needed.

### Updating the API reference

Edit the descriptions, examples and schemas in the [OpenAPI source directory](internal/web/openapi). Targeted edits, history and comparisons use dedicated operation files. Comparison schemas come from the shared MCP types. Use the registered Go method and path for each operation. The generator derives paths and authentication rules from the router and runs the projection, comparison and benefit handlers to calculate their response examples.

Run `make generate-api` (or `go generate ./internal/web` with Go alone) and commit [the generated document](internal/web/static/openapi.json) with the source changes. Swagger UI reads this same file. The **API documentation** CI job runs `make check-api` to regenerate and compare it to the committed version. Ordinary Go tests check the document without writing to disk.

## Edit, compare and recover

Use [targeted edits](EDITS.md) to change one asset, liability, income or spending assumption. The browser still saves a complete plan after a pause in editing. Both paths check the revision, validate the full projection and record one recoverable version per save.

Open **Plan actions → Revision history** to preview any of the latest 32 saves. The browser finishes pending valid edits first. Correct invalid inputs before continuing. Each preview shows the current and earlier inputs by position, including inactive values. Changed rows are highlighted. Confirming a restore creates a new revision with the earlier financial inputs and the current plan name. A conflict requires a new preview. If your tab contains unsaved work, copy it somewhere safe before reloading.

History belongs to the local owner or authenticated browser session. Duplicating starts a separate history. Permanent deletion removes all saved revisions for that plan. See [database storage and backups](DATABASE.md).

Use `POST /api/v1/compare` or the read-only MCP tool `compare_scenarios` for a temporary alternative. For example, increase accumulation spending by $5,000 a year with `{"mode":"nominal","baseline":{"plan_id":"plan-example","revision":2},"annual_spending_delta_cents":{"accumulation":500000}}`. Replace the example ID and revision with the current ones. Differences subtract the baseline from the alternative. For unequal horizons, look for the last shared annual close. Neither call saves changes.

## Your first two plans

1. Fill in **Baseline**. Enter current age, annual take-home income and spending. For gross income toggle **Use gross income** and choose the state. Joint plans use separate earnings and phase ages, with shared spending following the first person's age.
2. Enter a budget for each enabled phase. The optional FI phase starts at your chosen age even if the projected portfolio falls short. Disabling it keeps your entries and sends you directly from accumulation to retirement.
3. In **Assets**, edit General investments or add accounts. Use **Start year** or **At age** for future balances. Add any related borrowing and cash expenses separately in **Liabilities**. Enter only the remaining balance and term of an existing loan. Avoid counting loan payments again in annual living expenses.
4. Switch between net worth, balances and cash flow. Expand any year for taxes, individual accounts, loan principal, interest, debt and FI progress. Toggle **Today’s dollars** to compare purchasing power.
5. After **Saved**, open **… → Duplicate** and name the copy. Try changing retirement age on the copy. Use the selector to return to Baseline. **New plan** starts with zero amounts. Renaming and deleting are in the same menu. Deletion requires confirmation and at least one plan must remain.

Changes are automatically saved after a brief pause. An invalid edit stays in the browser until corrected. If another tab saved first, copy any unsaved values somewhere safe, reload and reapply them. The app rejects stale saves. Reopening a plan preserves the saved start year. If moving the start year forward, update the opening amounts, ages, remaining loan terms and start years as well.

## How the projections work

See [Calculation notes](CALCULATIONS.md) for annual timing, inflation, returns, tax assumptions, reference examples and limitations. Treat projections as estimates. Pay particular attention to assumed property liquidity and the difference between **FI readiness** and the optional FI phase.

## Go benchmarks

Run `make -s benchmark > candidate.txt` to collect ten samples of the
plan preview, bearer activity and SQLite storage benchmarks. The packages
run sequentially to avoid competing for CPU and disk. Each sample reports
time, bytes and allocations per operation.

The **Go benchmarks** workflow runs nightly and on manual dispatch. Its
`go-benchmarks-<commit>` artifact includes the raw output, commit, Go
version and runner details. Missing measurements fail the collection step.
Performance changes are informational.

The job compares the candidate with its first parent on the same runner
using the same Go toolchain and benchmark flags. The job summary shows
both commits and benchstat comparisons of time, bytes and allocations per
operation. A `~` means the difference was not statistically significant.
Without a first parent (including a shallow checkout), the summary says
the baseline is unavailable and the candidate results are still saved.

To reproduce from a clean checkout with the Go version in `go.mod` on
your PATH, use a fresh results directory and a quiet machine. The script
creates and removes a temporary worktree for the baseline.

```sh
export GOTOOLCHAIN=local
mkdir results
make -s benchmark > results/candidate.txt
bash scripts/compare-benchmarks.sh
```

## Build and verify

Use the Go version in [go.mod](go.mod). The direct database dependencies are `modernc.org/sqlite` and `github.com/jackc/pgx/v5`. Building the first time needs access to the Go module cache or proxy. The shipped application has no C runtime, JavaScript build system, hosted fonts, AI or analytics.

```powershell
$env:CGO_ENABLED = "0"
go test -count=1 ./...
go build -trimpath -o finplan.exe ./cmd/finplan
```

Run `go test -count=1 ./...` with no service for SQLite alone. For both backends, set [FINPLAN_TEST_POSTGRES_URL](DATABASE.md#integration-tests) to a disposable database. Then run `.\scripts\check.ps1` for vet, uncached tests and strict statement coverage of every application package.

Finplan uses the standard `testing` package. Keep `testifylint` disabled while no tests use Testify assertions. If a change introduces `testify/assert` or `testify/require`, enable `testifylint` in the shared golangci-lint configuration in that change. Review the findings and confirm that a deliberately reversed expected and actual value, such as `assert.Equal(t, got, 42)`, fails both local and CI checks before correcting it.

The PostgreSQL CI job summarizes coverage by package and lists every missed source range in the job log. Both CI and the local check require statement records for every application package in the binary and fail on any unexecuted statement. The test-only `internal/pgtest` helper is outside the binary. The CI profile stays on the runner.

Coverage depends on the host. Linux CI uses the race detector and builds Unix SQLite ownership and link checks in `permissions_unix.go`. Windows builds `permissions_other.go` and the PowerShell check disables cgo. Run the following on Linux to check coverage and see the CI summary.

```sh
export CGO_ENABLED=0
go vet ./...
packages=$(go list -deps -f '{{if .Module}}{{if .Module.Main}}{{.ImportPath}}{{end}}{{end}}' ./cmd/finplan)
go test -count=1 -covermode=atomic -coverprofile=coverage.out $packages
bash scripts/test-coverage-summary.sh
awk -v expected="$packages" -f scripts/coverage-summary.awk coverage.out
go build -trimpath -o finplan ./cmd/finplan
```

Ordinary Go tests run synthetic seeds for cash conservation, taxes, plan validation, replacement JSON and server port parsing. Run `bash scripts/fuzz.sh` to match CI's ten seconds per target with two workers. To focus on one target, run `go test ./internal/finance -run='^$' -fuzz='^FuzzCashConservation$' -fuzztime=10s -fuzzminimizetime=5s -parallel=2`.

The **Extended Go fuzzing** workflow runs nightly at 04:37 UTC and can also be started manually in Actions. It runs the same targets sequentially for five minutes each with a 40-minute job timeout. Run `bash scripts/fuzz.sh 5m` locally to match it.

If Go saves a failing input, extract the `fuzz-inputs` artifact at the repository root and run the replay command from the job summary. Keep private plans, settings and credentials out of the corpus.

Review [browser acceptance checks](BROWSER-CHECKS.md) against a disposable database after changing the UI.

The **Repeated Go tests** workflow runs `go test -count=10 ./...` nightly
and on manual dispatch with temporary SQLite fixtures and PostgreSQL disabled.
Every failure counts even if later repetitions pass. Check the job summary
for failing packages and tests and the test step log for the original output.
To reproduce one failure, unset `FINPLAN_TEST_POSTGRES_URL` and substitute
the reported name and package in
`go test -count=10 -run '^TestMappedPort$' ./cmd/finplan`.

### Reproduce CI

Every pull request, merge group and push to `main` runs the full workflow, including changes confined to the embedded UI. From the repository root, use GNU Make with a POSIX shell and the Go version in `go.mod`. The race detector needs a C compiler on a supported host such as Linux amd64. Install Node.js 24.17.0 with npm for the browser tests only.

```sh
make check                 # gofmt, go mod tidy -diff, Revive, gosec and vet
make test-race             # all packages, uncached and shuffled
make build ARCH=amd64      # dist/finplan-linux-amd64
make build ARCH=arm64      # dist/finplan-linux-arm64
make browser               # build a native binary, install Playwright and test in Chromium
```

On a fresh Ubuntu runner use `make browser PLAYWRIGHT_FLAGS=--with-deps` to install Chromium's system dependencies. The Makefile pins golangci-lint v2 and runs it through Go. Both `make check` and `make lint` use the explicit list in [the lint configuration](.golangci.yml), including Revive, gosec and vet. Run `make security` for gosec alone. Findings include the file and line and fail the Go checks job. Playwright and its dependencies are locked in `browser/package-lock.json`. The browser tests start a separate server on a free loopback port with a temporary database for each test. The browser suite also validates the embedded specification and its examples, loads the offline reference and tests the asset workflow. Go tests compare registered routes and authentication requirements with the specification. PostgreSQL CI runs the full application coverage check above with the race detector.

The Go checks job uses gotestsum for a failure summary and uploads the
`go-race-junit` artifact even when tests fail. The separate PostgreSQL job
keeps the verbose migration checks and coverage report.

To replay a race job failure, find the package on the `FAIL` line and its
`-test.shuffle <seed>` line in the same output block. For example, run
`CGO_ENABLED=1 go test -race -count=1 -shuffle=12345 ./internal/web`
with the reported seed and package on the same commit and Go version.
Keep the full package to reproduce the order of tests leading up to the failure.

## Internal interfaces

- `internal/finance` is independent of storage and HTTP. `Project(Plan)` returns the annual records and summary or a validation error. `Projection.Today` converts a fresh nominal result once. The Go engine uses integer cents and basis points. Browser inputs use dollars and percentages.
- `internal/storage` owns SQL, embedded Goose migrations, optimistic revisions and transactional updates. It stores identities, plan inputs and preferences. SQLite and PostgreSQL share the same queries, ordered child records and ownership checks.
- `internal/web` serves the embedded files and a JSON API. [Hosted sessions](AUTHENTICATION.md#deployment) require additional headers. JSON uses the exported Go field names. Under `/api/v1`, use GET/POST `plans`, GET/PUT/DELETE `plans/{id}`, POST `plans/{id}/duplicate`, GET/PUT `preferences` and POST `project?real=true` for a preview without saving. GET `benefit?earnings=5000000&years=35&age=67` estimates annual Social Security in cents. POST, PATCH and PUT with request bodies require JSON. Stale revisions return 409.

## Go vulnerability scanning

Run `make govulncheck` from the repository root with Go, GNU Make, a POSIX shell and network access. The target installs a pinned scanner in a temporary directory and checks reachable code against the Go vulnerability database. CI runs it on pull requests, merge groups, pushes to `main` and daily at 06:23 UTC.

For a finding, review the affected symbols, call paths and fixed versions in the report. Update the affected dependency or Go toolchain and rerun the target. An installation or scan error also fails the job and means the check did not complete.
