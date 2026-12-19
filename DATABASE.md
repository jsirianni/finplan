# Database setup

Finplan uses a local SQLite file by default. Run `./finplan` with no variables for a new local installation. The [README](README.md#run) lists default file paths and backup steps.

## Configuration

Empty database settings clear lower-priority values. See the [YAML and flag mapping](CONFIGURATION.md#sources-and-precedence). The server validates the selection before it starts listening. Invalid configuration, connection failures and failed migrations stop startup. PostgreSQL never falls back to SQLite.

| Environment variable | Type and allowed values | Default and requirements | Example |
| --- | --- | --- | --- |
| `FINPLAN_DATABASE_DRIVER` | String, `sqlite` or `postgres` | `sqlite` | `postgres` |
| `FINPLAN_DATABASE_PATH` | SQLite file path | User configuration directory plus `finplan/finplan.db`. The `--database-path` flag takes precedence. Both are forbidden with PostgreSQL. | `/data/finplan.db` |
| `FINPLAN_DATABASE_URL` | PostgreSQL connection URL | Required only for PostgreSQL. Forbidden with SQLite. | `postgres://USER:PASSWORD@db.example.org:5432/finplan?sslmode=verify-full` |
| `FINPLAN_TEST_POSTGRES_URL` | PostgreSQL connection URL for **tests only** | Unset. Enables PostgreSQL integration tests. Use a disposable database. | `postgres://finplan:disposable@127.0.0.1:55432/finplan_test?sslmode=disable` |

## SQLite file permissions

Specify the SQLite file directly without `..` path components. Finplan rejects these components before creating directories or files because a symbolic link followed by `..` can refer to a different database after path cleaning. Verify the intended file location before changing a configured path.

On Unix, use an application-owned directory with trusted ancestors and no group or other write access. Finplan creates new directories with mode `0700` and new database files with mode `0600` before SQLite opens them. The mounted `/data` directory must allow access by container UID 65532. Existing directories and file modes are left unchanged. Windows deployments should restrict the directory ACL to the service account.

If startup reports unsafe permissions, stop all users of the database and back up the database and its sidecars together in a private location. Verify the path, owner and link count with `ls -ld` on the directory and each file. Reject unexpected links. Move the files to a private directory if necessary. After verifying each file is a regular file owned by the service user, run `chmod 600` on that file. Include any existing `-journal`, `-wal`, `-shm` and `.migrate.lock` files. Do not delete recovery files or change permissions on a shared parent. Restart with the verified path.

## External PostgreSQL

Create a dedicated database and role. In `psql` as a database administrator, run the following commands. The password command prompts for the new role's password.

```sql
CREATE ROLE finplan LOGIN;
\password finplan
CREATE DATABASE finplan OWNER finplan;
\connect finplan
CREATE SCHEMA finplan AUTHORIZATION finplan;
```

The application role must be able to connect, use the schema, create and alter its own tables and indexes, and read and write rows. It needs no superuser privileges. The test role also needs permission to create schemas in its disposable database.

Supply these settings to the application container. Replace the hostname and password placeholder, percent-encode reserved characters in credentials, and mount the database CA certificate at the indicated path. Inject the URL through your deployment's secret manager. Keep it out of source control, command arguments and logs.

The release image sets `FINPLAN_DATABASE_PATH=/data/finplan.db` for SQLite. Clear that value explicitly when switching to PostgreSQL. Startup rejects a nonempty path or a `--database-path` flag with this driver.

```dotenv
FINPLAN_DATABASE_PATH=
FINPLAN_DATABASE_DRIVER=postgres
FINPLAN_DATABASE_URL=postgres://finplan:PASSWORD@db.example.org:5432/finplan?sslmode=verify-full&sslrootcert=/run/secrets/db-ca.pem&search_path=finplan
```

For Docker, export `FINPLAN_DATABASE_URL` through your secret manager. Set `FINPLAN_TAG` to the release tag and `DB_CA` to the absolute path of your CA certificate on the host.

```sh
docker run --rm -p 127.0.0.1:8080:8080 \
  -e FINPLAN_AUTH_MODE=local -e FINPLAN_DATABASE_PATH= -e FINPLAN_DATABASE_DRIVER=postgres -e FINPLAN_DATABASE_URL \
  -v "$DB_CA:/run/secrets/db-ca.pem:ro" "ghcr.io/jsirianni/finplan:$FINPLAN_TAG"
```

A `postgres://` or `postgresql://` URL must identify a user, host and database. The usual port is 5432. The password can be omitted for a server configured for another authentication method. The pool allows ten connections, with a five-second connection timeout and a 30-second statement timeout. API requests have a 25-second deadline including time spent waiting for a connection. The JSON listening log identifies PostgreSQL in the `database` field and omits the connection URL.

Finplan accepts each of the following URL parameters once, with a nonempty value.

- `sslmode` defaults to `verify-full`, which verifies the certificate chain and hostname. Use this mode for remote databases. `require` requires encryption but does not check the hostname. Reserve `disable` for isolated local tests. See [PostgreSQL TLS modes](https://www.postgresql.org/docs/17/libpq-ssl.html#LIBPQ-SSL-PROTECTION).
- `sslrootcert` is the path to a trusted CA bundle inside the container. If the issuer is already trusted, omit the parameter. For client certificates supply both `sslcert` and `sslkey` paths.
- `search_path` selects an existing schema such as `finplan`. If omitted, PostgreSQL uses its configured search path.

The database connection does not change HTTP access. Both drivers support [local mode and Google sign-in](AUTHENTICATION.md). Keep the listener private in local mode.

## Initialization and upgrades

**A fresh development database is required.** Revision snapshots and the new REST and MCP activity constraints are part of `00001_initial.sql`. Goose skips an already applied version 1. There is no conversion or history backfill. Finplan never resets a database automatically.

1. Stop all instances. Preserve the old database and matching binary if you need access to the old data.
2. For disposable SQLite installations, select an unused file in a private directory with `--database-path`. For PostgreSQL, create a new, empty schema owned by the application role and set `search_path` in the connection URL to that schema.
3. Start Finplan and check that the new Baseline has revision 1. Sign in again for hosted use, reissue any necessary API keys with explicit grants and lifetimes, and reconnect MCP clients.

The server and owner commands use the same embedded Goose migrations. Goose records applied versions in `goose_db_version` in the selected database or schema. No external migration command is required. Finplan takes a lock before reading the version and holds it through migrations and local owner initialization, even when no changes are pending. A waiting instance checks the version after acquiring the lock. Finplan refuses a newer schema and never falls back to another database driver.

- File-backed SQLite uses an operating system lock on a private sidecar next to the database, for example `finplan.db.migrate.lock`. Startup waits up to 30 seconds for the lock. The empty file stays in place after the lock is released. Leave it in place while any instance may be starting. All instances must use the same database path on a filesystem that supports file locking.
- PostgreSQL reserves one pool connection for a transaction-scoped advisory lock. Goose and owner initialization use a separate connection. The startup budget is 30 seconds.

Each forward migration commits independently. Finplan then creates the local owner, preferences and selected Baseline in a separate transaction if the owner is missing. Reopening preserves existing plans and preferences. Each hosted identity receives its own data on first login.

### Plan revisions

Finplan keeps **the latest 32 revisions per plan, including the current one**. The initial Baseline, each new plan and each duplicate start at 1. A duplicate copies only the current inputs and starts its own history. The `plan_revisions` table holds a complete JSON copy of the saved plan and ordered inputs, including inactive values and zeroes. There are no calculated results, preferences or credentials in the JSON. Separate columns record the UTC save time, source and, when applicable, the public API key ID or the revision restored. The ID can remain visible after the key and its activity have expired. Local saves use `local` (Local owner) because a local browser and a script share the same identity. Hosted sessions use `browser` and API key edits use `apiKey`.

Each successful save, including an autosave, full replacement, targeted edit or restore, advances the revision once. The current plan, ordered rows, snapshot, pruning and any API key success event commit together. Starting at revision 33, an indexed delete removes revisions at or below the new revision minus 32. A rollback keeps the prior history intact. The limit gives 31 earlier recovery points with one new snapshot and normally one removal per save at capacity. Rapid edits can use up those points quickly. There is no time limit on retained revisions of an idle plan.

Each complete JSON snapshot must fit in **1 MiB**, including the ID and JSON escaping. The size check budgets for a 256-byte plan name that expands to 1,536 bytes plus quotes and a 19-digit revision. This keeps saved inputs restorable after a rename or a change in the revision's digit count. The existing limits of two people, 256 assets and 256 liabilities still apply. With a typical 4 KiB snapshot, 32 saves use about 128 KiB per plan. At the size limit, allow up to 32 MiB of snapshot payload per plan, or 1,600 MiB at the default hosted quota of 50 plans. Local owners have no plan count quota. Budget additional space for current rows, metadata, indexes, transaction logs and backups. SQLite can retain freed pages for reuse and PostgreSQL retains old row versions until cleanup. Pruning bounds live history, without guaranteeing immediate disk reclamation or secure erasure.

Protect databases, logs used for database recovery, replicas and backups as sensitive financial data. They can retain older or deleted values. **Permanent deletion removes the plan and all its revisions.** Revision history cannot undelete a plan. Maintain separate backups and apply a retention policy to them.

### Recovering a saved edit

Use **Plan actions → Revision history** as the local owner or through the hosted owner's signed-in browser. Review the selected revision against the current inputs and confirm the restore. For example, restoring 7 while viewing 8 creates 9 and leaves 8 available. This keeps the current plan name, ID, owner, other plans, selection, display preferences and credentials. The source revision number stays on the restore even if its original snapshot is subsequently pruned.

The browser lists ten revisions at a time through `GET /api/v1/plans/{id}/revisions`. Pass a non-null `NextBefore` as `?before=` to continue with strictly older revisions. Append `/{revision}` to preview both plans from one database snapshot. Send `POST /api/v1/plans/{id}/revisions/{revision}/restore` with the previewed current revision, for example `{"Revision":8}`. Hosted requests require the session and current view header. Writes also require the configured origin. REST API keys and MCP tokens have no history access.

Finplan validates the candidate and projects it before opening the write transaction. The write checks the expected revision again. If another save wins, refresh the preview after a 409. A pruned revision returns 404. If the inputs fail current validation, the existing plan remains unchanged. Review the earlier inputs and make the necessary edits manually. After a timeout, check the latest history before attempting another restore.

### Recovery

Back up the database before upgrading. If a migration fails, its changes roll back and previously committed versions remain. Fix the conflict or permissions and restart. If initial owner creation fails, restart after correcting the cause to retry that transaction. Startup stops before serving requests on either failure.

For rollback, stop all instances and restore the pre-upgrade backup with the matching binary. Finplan does not run down migrations. Review [owner suspensions](AUTHENTICATION.md#suspend-or-restore-a-hosted-owner) and revoked API keys before reopening access. A backup can restore access that was revoked later. Verify owner state and reapply any missing suspensions or revocations before exposing a restored service. Keep server clocks synchronized. Investigate a clock rollback before accepting credentials.

Both drivers store the public key ID, owner, name, SHA-256 verifier, grant mask (1–63, Analyze is 3), creation, end time and reason, and nullable last use. Times are UTC Unix milliseconds. Revocation and suspension erase live fields and replace the future deadline with the actual closure. Expiration needs no job. Issuance, expiration and early closures are projected from retained rows. Activity stores only the owner, sequence, public ID, admission time, registered operation ID and status. It excludes names, secrets, concrete request targets, headers, bodies, financial data and network identifiers.

The 30-day visibility window applies on read. Each hosted owner has at most 2,000 key rows and 10,000 recorded uses. Issuance evicts the oldest ended key at capacity. Cleanup on authenticated traffic attempts at most one batch per minute per process, removing up to 64 old uses and 64 old keys and erasing up to 64 expired verifiers. Idle databases, busy installations, backups and replicas can retain older data. Protect them with the same access controls. See [OWASP logging guidance](https://cheatsheetseries.owasp.org/cheatsheets/Logging_Cheat_Sheet.html).

Bearer activity adds a serialized owner update, insert and conditional last-use update, plus an indexed delete after the count limit. Monitor database latency and disk space, especially on single-connection SQLite. Configure request throttling at the trusted proxy to bound sustained I/O and protect history from churn. Optional recording and cleanup share a 500 ms context. Driver lock waits can outlast cancellation. A missing optional record cannot be reconstructed. Investigate `activity_unavailable`, `activity_invariant`, `cleanup_failed` or `commit_unknown` warnings. Repeated warnings are counted for one minute. Check database health, locks, available disk space and clocks without logging request details. Verify uncertain writes before retry. If a suspension or revocation failed, restrict traffic at the proxy until closure is confirmed.

### Adding a migration

After the `v1.0.0` release, add the next sequential SQL file in `internal/storage/migrations`, for example `00002_add_feature.sql`. Start it with `-- +goose Up` and terminate each statement with a semicolon. Use transactional SQL supported by both SQLite and PostgreSQL. The binary embeds these files at build time. Keep dynamic application defaults out of historical migrations.

For every post-GA schema change, test a fresh installation and an upgrade from a populated prior version on both engines. Verify data, constraints and idempotent restarts. Use the test-only migration filesystem to exercise failures and retries. Preserve all released migrations unchanged under the [compatibility policy](AGENTS.md).

## Integration tests

`go test -count=1 ./...` runs SQLite and the PostgreSQL configuration checks with no database service. The PostgreSQL tests opt in through `FINPLAN_TEST_POSTGRES_URL`. They create randomly named schemas and drop them on completion. They never read `FINPLAN_DATABASE_URL` for a test connection.

The following shell example starts a disposable PostgreSQL 17.12 container on loopback. The password is a test fixture. Wait for readiness before running the tests. Stop the container to discard its data.

```sh
docker run --rm -d --name finplan-pg-test -p 127.0.0.1:55432:5432 \
  -e POSTGRES_USER=finplan -e POSTGRES_PASSWORD=disposable \
  -e POSTGRES_DB=finplan_test postgres:17.12-bookworm
until docker exec finplan-pg-test pg_isready -h 127.0.0.1 -U finplan -d finplan_test; do sleep 1; done
export FINPLAN_TEST_POSTGRES_URL='postgres://finplan:disposable@127.0.0.1:55432/finplan_test?sslmode=disable'
go test -race -count=1 -v ./...
docker stop finplan-pg-test
unset FINPLAN_TEST_POSTGRES_URL
```

In PowerShell, set `$env:FINPLAN_TEST_POSTGRES_URL` to the same URL before running `.\scripts\check.ps1`. The strict coverage check uses all packages linked into Finplan. The shared test fixture package is outside the application binary.

[PostgreSQL CI](.github/workflows/postgres.yml) runs both database suites against a fresh service on pull requests, merges to main and merge groups. Tests cover migration ordering, retries, locking, concurrent changes, ownership boundaries and exact integer amounts. `TestMigrationLifecycle` builds a CGO-disabled binary, starts and stops it against each driver and verifies saved data and projections through HTTP. Run it alone with `go test -count=1 -v -run TestMigrationLifecycle ./cmd/finplan`.

### Verified TLS smoke test

Run `bash scripts/postgres-tls-smoke.sh` from the project root on Linux with Go, Docker, OpenSSL and GNU coreutils. The [verified TLS workflow](.github/workflows/postgres-tls.yml) runs this command independently of the dual-driver suite. It creates a disposable PostgreSQL container bound to a random loopback port, a temporary CA and a server certificate for loopback. It removes the container, volume and temporary certificates on exit.

The script passes only a randomly generated application credential to the focused Go test. That role owns the `plans` schema and has only usage rights on `restricted`. The test checks verified TLS, migrations, Baseline and saved plan persistence, then checks that startup fails with an unrelated CA or a schema where the role cannot create tables. No deployment settings or live database are required.
