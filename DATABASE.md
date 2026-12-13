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

If startup reports unsafe permissions, stop all users of the database and back up the database and its sidecars together in a private location. Verify the path, owner and link count with `ls -ld` on the directory and each file. Reject unexpected links. Move the files to a private directory if necessary. After verifying each file is a regular file owned by the service user, run `chmod 600` on that file. Include any existing `-journal`, `-wal` and `-shm` files. Do not delete recovery files or change permissions on a shared parent. Restart with the verified path.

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

Back up the database before upgrading. At startup Finplan reads `schema_migrations`, creates the shared schema and initial local Baseline in one transaction on a new database, and records schema version 4. Version 4 adds an owner suspension flag and a session generation. Owners from versions 2 and 3 start enabled. See [owner suspension](AUTHENTICATION.md#suspend-or-restore-a-hosted-owner). Existing version 2 databases gain the `api_keys` table without changing owners, plans or preferences. Both drivers store only a SHA-256 verifier of each random key, its ID, owner, name and creation time. Restoring an old backup can reactivate keys revoked since the backup. Review and revoke them before reopening public access. PostgreSQL serializes concurrent migrations with a transaction-scoped advisory lock. If setup fails, correct the database permissions or schema conflict and restart. A failed transaction rolls back schema changes and seed data.

**Version 1 development databases contain unowned data.** Finplan rejects them and unknown versions. Preserve the old file or take a database backup, then select a new SQLite path or an empty PostgreSQL schema. Each verified identity receives a separate Baseline and preferences. No existing data is assigned to a first login. Changing the driver selects a different database and does not copy data.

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

[PostgreSQL CI](.github/workflows/postgres.yml) runs both database suites against a fresh service on pull requests, merges to main and merge groups. Tests exercise startup, reconnects, rollback, concurrent changes, ownership boundaries, exact integer amounts and HTTP requests.
