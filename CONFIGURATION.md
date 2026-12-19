# Server configuration

Run `finplan` with no arguments to serve http://127.0.0.1:8080/ using local SQLite. Run `finplan --help` for a list of flags. Restart after changing settings.

## Sources and precedence

Use `finplan --config /path/to/config.yaml` or set `FINPLAN_CONFIG`. The flag selects the file when both are present. Without a path Finplan skips file loading. Use one YAML mapping with unique, known keys. Quote strings that could look like YAML nulls. Relative paths resolve from the working directory.

Finplan resolves each setting independently. An explicit flag wins over the environment, which wins over YAML, followed by the built-in default. An empty string clears a lower-priority value. Server and database settings then use their defaults. Empty authentication and quota settings fail validation. Use an explicit `server.port` of 0 to select an available port.

```yaml
server:
  bind: 127.0.0.1
  port: 8080
database:
  driver: sqlite
  path: ./data/finplan.db
limits:
  max_plans: 50
  max_api_keys: 10
```

For example, `FINPLAN_SERVER_PORT=9090 finplan --config config.yaml --server-port 8081` serves on port 8081. Keep credentials out of command histories and process listings. Prefer a secret manager or a restricted configuration file. The `owner` commands accept the same file and database options and require an explicit existing SQLite database or PostgreSQL settings.

**Upgrading** — The old `--port`, `--db` and ungrouped runtime variable names have been removed. Update service files, environment variables, container manifests and scripts together. In particular, check the database path and authentication settings before starting an upgraded deployment.

| YAML key | Flag | Environment variable |
| --- | --- | --- |
| `server.bind` | `--server-bind` | `FINPLAN_SERVER_BIND` |
| `server.port` | `--server-port` | `FINPLAN_SERVER_PORT` |
| `server.public_url` | `--server-public-url` | `FINPLAN_SERVER_PUBLIC_URL` |
| `database.driver` | `--database-driver` | `FINPLAN_DATABASE_DRIVER` |
| `database.path` | `--database-path` | `FINPLAN_DATABASE_PATH` |
| `database.url` | `--database-url` | `FINPLAN_DATABASE_URL` |
| `auth.mode` | `--auth-mode` | `FINPLAN_AUTH_MODE` |
| `auth.google.client_id` | `--auth-google-client-id` | `FINPLAN_AUTH_GOOGLE_CLIENT_ID` |
| `auth.google.client_secret` | `--auth-google-client-secret` | `FINPLAN_AUTH_GOOGLE_CLIENT_SECRET` |
| `auth.session_ttl` | `--auth-session-ttl` | `FINPLAN_AUTH_SESSION_TTL` |
| `auth.login_proxy` | `--auth-login-proxy` | `FINPLAN_AUTH_LOGIN_PROXY` |
| `mcp.enabled` | `--mcp-enabled` | `FINPLAN_MCP_ENABLED` |
| `mcp.clients` | `--mcp-clients` | `FINPLAN_MCP_CLIENTS` |
| `limits.max_plans` | `--limits-max-plans` | `FINPLAN_LIMITS_MAX_PLANS` |
| `limits.max_api_keys` | `--limits-max-api-keys` | `FINPLAN_LIMITS_MAX_API_KEYS` |

The hosted key limit counts active keys and damaged keys with uncertain deadlines. Expiration frees a slot immediately. Session lifetime is independent of the fixed lifetime selected at issuance. Activity retention and cleanup use fixed bounds.

See [authentication and quotas](AUTHENTICATION.md) for Google sign-in, session lifetime, limits and origin requirements. See [database setup](DATABASE.md) for PostgreSQL settings and the release image override.

[MCP](MCP.md) defaults to disabled. Set `mcp.enabled` to `true` only with Google sign-in, an HTTPS public origin and a secret JSON string in `mcp.clients` listing the allowed clients. See [the configuration example and proxy requirements](MCP.md#configure-the-server). Use `false` and restart to disable it.

## Listener and SQLite defaults

| Variable | Type and purpose | Default and requirements | Example |
| --- | --- | --- | --- |
| `FINPLAN_SERVER_BIND` | IPv4 address to listen on | Optional, `127.0.0.1` | `0.0.0.0` inside a container |
| `FINPLAN_SERVER_PORT` | Decimal TCP port 0–65535, 0 picks a free port | Optional, `8080`. Flag `--server-port` | `8081` |
| `FINPLAN_DATABASE_PATH` | SQLite file path in a writable directory. Avoid URI syntax and query parameters. `:memory:` is temporary. | Optional if the OS user config directory is available. Defaults to `finplan/finplan.db` under that directory. Flag `--database-path` | `/data/finplan.db` |
| `FINPLAN_SERVER_PUBLIC_URL` | Browser HTTP or HTTPS origin with optional port and trailing slash. No credentials, paths, query or fragment. | Required for any bind address other than `127.0.0.1`. Otherwise accepts HTTP on localhost or 127.0.0.1 at the actual port. Setting this replaces both defaults. | `http://127.0.0.1:9090` |

## Server logging

Finplan sends lifecycle events to stdout and failures and warnings to stderr by default. To write all server events to one rotating file, set `logging.output` to `file` and supply a path. The standalone application has no default log file path. Use a private directory and a separate log file for each running server. Keep configuration and database files separate from logs and backups.

```yaml
logging:
  output: file
  file:
    path: /var/log/finplan/finplan.log
    rotation:
      max_size_mb: 100
      max_backups: 7
      max_age_days: 30
      compress: true
```

| YAML key | Flag | Environment variable | Default |
| --- | --- | --- | --- |
| `logging.output` | `--logging-output` | `FINPLAN_LOGGING_OUTPUT` | `stdio` |
| `logging.file.path` | `--logging-file-path` | `FINPLAN_LOGGING_FILE_PATH` | Required for file output |
| `logging.file.rotation.max_size_mb` | `--logging-file-rotation-max-size-mb` | `FINPLAN_LOGGING_FILE_ROTATION_MAX_SIZE_MB` | 100 MiB |
| `logging.file.rotation.max_backups` | `--logging-file-rotation-max-backups` | `FINPLAN_LOGGING_FILE_ROTATION_MAX_BACKUPS` | 7 files |
| `logging.file.rotation.max_age_days` | `--logging-file-rotation-max-age-days` | `FINPLAN_LOGGING_FILE_ROTATION_MAX_AGE_DAYS` | 30 days |
| `logging.file.rotation.compress` | `--logging-file-rotation-compress` | `FINPLAN_LOGGING_FILE_ROTATION_COMPRESS` | `true` |

Rotation uses UTC timestamps. Size and backup count accept positive integers through 2,147,483,647. Retention accepts 1–106,751 days. Backups exceeding either limit are removed asynchronously. Compression accepts `true` or `false` and uses gzip. Finplan creates missing parent directories. The account running the service needs permission to create, rename and remove files in the log directory.

Choose a log destination separate from the configuration file, SQLite database and its sidecars, including `.migrate.lock`. Rotating the migration lock file could let two instances run migrations at once.

A configuration or file initialization failure is reported on stderr and stops startup. Later write failures produce a sanitized stderr diagnostic. CLI help and the `owner` commands always use the console.

## Run in a container

The image binds to all IPv4 interfaces. For any non-loopback listener choose `FINPLAN_AUTH_MODE=google` with [Google settings](AUTHENTICATION.md), or explicitly accept a shared account with `FINPLAN_AUTH_MODE=local`. The latter logs a warning at startup. Set `IMAGE` to that image reference. Mount a directory writable by the container user and reuse the volume when replacing the container.

```sh
docker run --rm -p 127.0.0.1:9090:8080 -v finplan-data:/data \
  -e FINPLAN_AUTH_MODE=local -e FINPLAN_SERVER_BIND=0.0.0.0 -e FINPLAN_SERVER_PORT=8080 \
  -e FINPLAN_DATABASE_PATH=/data/finplan.db \
  -e FINPLAN_SERVER_PUBLIC_URL=http://127.0.0.1:9090 "$IMAGE"
```

Open http://127.0.0.1:9090/. Save a plan, stop the container and run the same command again to confirm persistence.

**This example uses unauthenticated local mode.** Any client that can reach the listener can supply matching headers and read or change every local plan. Keep the network private, including access from other containers. SQLite files contain unencrypted financial data.

## Projection capacity

Each server shares four slots across projections, full replacements, targeted edits, restores and comparisons. A comparison runs both projections sequentially in one slot under one deadline. Each slot stays occupied through calculation and response writing.

- REST reserves a slot before reading the JSON body. The comparison body limit is 4 KiB including whitespace.
- MCP authenticates the token, buffers and validates the JSON-RPC envelope (up to 1 MiB), then checks tool scopes and the 4 KiB argument limit before attempting to reserve a slot for `run_projection` or `compare_scenarios`. The four slots do not limit concurrent MCP request buffering. A busy server can read the full envelope before returning HTTP 503.

Excess requests receive HTTP 503 with `Retry-After: 1` before any save. Wait at least one second and back off on repeated failures. Plan reads, session requests and other operations do not use these slots.

Run `go test ./internal/web -run '^$' -bench BenchmarkFullPlanPreview -benchmem` to measure a 103-row inflation-adjusted preview with 256 assets and 256 liabilities.

## Reverse proxy

For a protected proxy at `https://plans.example.org`, set `FINPLAN_SERVER_PUBLIC_URL=https://plans.example.org`. Terminate TLS at the proxy and configure [Google sign-in](AUTHENTICATION.md) for separate user accounts. In local mode the proxy must enforce access and all clients share one account. Preserve the browser Host (including a nonstandard port) and Origin, serve at the root path and restrict upstream traffic to the proxy. Forwarded headers do not override validation. The upstream speaks HTTP. Requests without Origin still require the allowed Host. Cross-site browser navigation is limited to the Google callback and the optional MCP authorization entry point.
