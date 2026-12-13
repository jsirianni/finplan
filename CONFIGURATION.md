# Server configuration

Run `go run ./cmd/finplan` and open http://127.0.0.1:8080/ for a local session. At startup a nonempty flag overrides a nonempty environment variable, then the default applies. Empty strings count as unset for the settings in this table. See [authentication settings](AUTHENTICATION.md) for Google sign-in, session lifetime and stricter origin requirements. Restart after changing settings. SQLite is the default. See [database configuration](DATABASE.md) for PostgreSQL settings and the release image override.

| Variable | Type and purpose | Default and requirements | Example |
| --- | --- | --- | --- |
| `FINPLAN_BIND` | IPv4 address to listen on | Optional, `127.0.0.1` | `0.0.0.0` inside a container |
| `FINPLAN_PORT` | Decimal TCP port 0–65535, 0 picks a free port | Optional, `8080`. Flag `--port` | `8081` |
| `FINPLAN_DB_PATH` | SQLite file path in a writable directory. Avoid URI syntax and query parameters. `:memory:` is temporary. | Optional if the OS user config directory is available. Defaults to `finplan/finplan.db` under that directory. Flag `--db` | `/data/finplan.db` |
| `FINPLAN_PUBLIC_URL` | Browser HTTP or HTTPS origin with optional port and trailing slash. No credentials, paths, query or fragment. | Required for any bind address other than `127.0.0.1`. Otherwise accepts HTTP on localhost or 127.0.0.1 at the actual port. Setting this replaces both defaults. | `http://127.0.0.1:9090` |

## Run in a container

The image binds to all IPv4 interfaces. For any non-loopback listener choose `FINPLAN_AUTH_MODE=google` with [Google settings](AUTHENTICATION.md), or explicitly accept a shared account with `FINPLAN_AUTH_MODE=local`. The latter logs a warning at startup. Set `IMAGE` to that image reference. Mount a directory writable by the container user and reuse the volume when replacing the container.

```sh
docker run --rm -p 127.0.0.1:9090:8080 -v finplan-data:/data \
  -e FINPLAN_AUTH_MODE=local -e FINPLAN_BIND=0.0.0.0 -e FINPLAN_PORT=8080 \
  -e FINPLAN_DB_PATH=/data/finplan.db \
  -e FINPLAN_PUBLIC_URL=http://127.0.0.1:9090 "$IMAGE"
```

Open http://127.0.0.1:9090/. Save a plan, stop the container and run the same command again to confirm persistence.

**This example uses unauthenticated local mode.** Any client that can reach the listener can supply matching headers and read or change every local plan. Keep the network private, including access from other containers. SQLite files contain unencrypted financial data.

## Projection capacity

Each server admits four concurrent previews and plan replacements in total, including request reading, calculation and response encoding. Excess requests receive HTTP 503 with `Retry-After: 1` before any save. Wait at least one second and back off on repeated failures. Plan reads, session requests and other operations do not use these slots.

Run `go test ./internal/web -run '^$' -bench BenchmarkFullPlanPreview -benchmem` to measure a 103-row inflation-adjusted preview with 256 assets and 256 liabilities.

## Reverse proxy

For a protected proxy at `https://plans.example.org`, set `FINPLAN_PUBLIC_URL=https://plans.example.org`. Terminate TLS at the proxy and configure [Google sign-in](AUTHENTICATION.md) for separate user accounts. In local mode the proxy must enforce access and all clients share one account. Preserve the browser Host (including a nonstandard port) and Origin, serve at the root path and restrict upstream traffic to the proxy. Forwarded headers do not override validation. The upstream speaks HTTP. Requests without Origin still require the allowed Host. Cross-site browser requests are rejected.

For future server settings, use the same `FINPLAN_` prefix and startup parser. Add the type, allowed values, default, requirements and an example to this table. Keep secret values out of errors and examples.
