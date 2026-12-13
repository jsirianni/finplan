# Sign-in and plan ownership

## Choose how to run

By default, Finplan listens on IPv4 loopback for one local user. Any process or person able to access that listener can work with the local plans. Keep it private. Local mode needs no network connection. Keep the listener private or restrict access at a trusted proxy.

Hosted mode requires Google sign-in. Anonymous visitors can see the sign-in page, stylesheet, sign-in routes and [API reference](README.md#rest-api). A signed-in user can run calculations, change their own settings and manage their own plans. There are no administrator, sharing or cross-account access permissions. Anyone Google permits to sign in to this OAuth client can create their own account. Use the Google app's audience settings to limit who can sign in.

## Environment

All settings are read at startup. Omit unused variables. Empty authentication values or surrounding whitespace fail startup. See [server configuration](CONFIGURATION.md) for the listener and database settings. Local mode also supports `FINPLAN_SERVER_PUBLIC_URL` for container port mapping.

| Variable | Type and allowed values | Default and requirement | Example |
| --- | --- | --- | --- |
| `FINPLAN_AUTH_MODE` | Enum, `local` or `google` | Defaults to `local` on loopback only. Required on other listeners, including the release image. Set `google` to enable all settings below. | `google` |
| `FINPLAN_SERVER_PUBLIC_URL` | Browser origin, HTTPS without credentials, path, query, fragment or trailing slash. HTTP only on localhost or 127.0.0.1. | Required with Google. Use the browser's exact host and non-default port. | `https://plans.example.com` |
| `FINPLAN_AUTH_GOOGLE_CLIENT_ID` | Nonempty Google web client ID | Required with Google | `123-example.apps.googleusercontent.com` |
| `FINPLAN_AUTH_GOOGLE_CLIENT_SECRET` | Nonempty secret from the same client | Required with Google. Inject from your secret store. | `<secret from Google>` |
| `FINPLAN_AUTH_SESSION_TTL` | Go duration from `1m` to `168h` | Absolute session lifetime, defaults to `12h` | `8h` |
| `FINPLAN_AUTH_LOGIN_PROXY` | IPv4 peer address of the only trusted TLS proxy | Defaults to `127.0.0.1`. Only set for hosted HTTPS. | `10.0.0.2` |

An incomplete Google configuration, Google credentials or a session lifetime in local mode, or failed discovery stops startup. Invalid credentials will fail during sign-in. There is no fallback to local plans.

## Google setup and local smoke test

1. Follow [Google's OpenID Connect setup](https://developers.google.com/identity/openid-connect/openid-connect) to configure the consent screen and audience in Google Cloud. Add test users if the app is in testing. Create an OAuth client of type **Web application**. Finplan uses the `openid` and `email` scopes.
2. Register the public origin followed by `/auth/callback`. Finplan lowercases the host and omits the default port (443 for HTTPS or 80 for HTTP) in both the browser origin and the redirect URI. For this local smoke test, use `http://localhost:9090/auth/callback`. For production, use a separate client and register the production URL, for example `https://plans.example.com/auth/callback`.
3. Set the client ID and secret using the environment or your secret store. With both already injected, start a test instance from the repository in PowerShell.

   ```powershell
   $env:FINPLAN_AUTH_MODE = 'google'
   $env:FINPLAN_SERVER_PUBLIC_URL = 'http://localhost:9090'
   $env:FINPLAN_AUTH_SESSION_TTL = '10m'
   go run ./cmd/finplan --server-port 9090 --database-path ':memory:'
   ```

4. Visit [the local test instance](http://localhost:9090/). Choose **Sign in with Google**, approve consent and check the displayed address under **…**. Create a named plan, switch to dark mode and open the planner in another tab.
5. Select **… → Sign out**. Both tabs should show sign-in. Choose a different Google account. Verify it starts with only Baseline, light theme and future dollars. Sign out, return as the first account and verify the saved plan and settings. Leave a session open to verify expiry. Stop the server to discard the in-memory test data.

## Deployment

Run one Finplan process behind a TLS reverse proxy on the same host. Set the public HTTPS origin, preserve the browser's Host and Origin headers, and proxy all routes to the private loopback listener. Forwarded headers cannot change the trusted origin. Disable caching. Do not record callback query strings, cookies, authorization headers or request bodies in proxy logs. Allow outbound HTTPS for Google discovery, token exchange and signing keys. Use a dedicated hostname for the app.

Login uses a one-use, five-minute browser-bound state, a nonce, PKCE and verified ID tokens. The server uses an opaque HttpOnly, SameSite=Lax session cookie scoped to the host and root path. HTTPS adds Secure and the `__Host-` prefix. HTTP is reserved for loopback tests. Sessions live in memory. A restart signs everyone out. Signing out revokes that session and cancels any pending sign-in from that browser, including verification already in progress. Sign-out does not sign the user out of Google. Use a single process until sessions and pending logins can be shared.

For HTTPS, restrict backend access to the trusted proxy. On every login start the proxy must **overwrite** `X-Finplan-Client-IP` with the single client IP it observed. For example, at an nginx edge directly serving clients, use `proxy_set_header X-Finplan-Client-IP $remote_addr;` in the proxied location. Never copy a browser-supplied value. If the proxy connects from another address, set `FINPLAN_AUTH_LOGIN_PROXY` to its exact IPv4 address. A missing or invalid address or unexpected peer on the plaintext HTTPS upstream returns 403 on login starts. Direct HTTP loopback tests use the TCP peer. Standard forwarded headers are ignored.

One IPv4 address or IPv6 /64 may hold up to 32 pending sign-ins. New attempts over the limit return 429 until a callback finishes or a five-minute flow expires. Existing sessions and callbacks remain usable. A browser can replace its own pending flow. Each process retains up to 4,096 pending sign-ins and 4,096 sessions. A full pool returns HTTP 429 for new sign-ins. Login attempts trigger cleanup at most once per minute. Each request still checks expiry immediately.

Browser sessions first GET `/api/v1/session` and send the returned public `View` value in `X-Finplan-View` on subsequent API calls. This lets the server reject requests from a stale page after account changes. The session cookie authenticates the request. Use the server's `RemainingMS` for expiry timers and recheck the session when a tab becomes visible. Include the exact public Origin on writes, including POST `/api/v1/logout`. Missing credentials or a stale view return 401. A foreign plan ID gives the same 404 as an unknown ID.

## Hosted collection limits

Set `FINPLAN_LIMITS_MAX_PLANS` (default 50 including Baseline) and `FINPLAN_LIMITS_MAX_API_KEYS` (default 10 active keys) to integers from 1 through 1000. Restart to apply changes. Local plans have no creation quota. Browser and bearer writes share each hosted owner's quota. Plan creation, duplication and key issuance return HTTP 409 with a JSON `error` at the limit. Delete plans or revoke keys to get below the limit before retrying. Lowering a limit leaves existing data and credentials intact.

The plan and key lists return up to 100 items. Request `?offset=100`, then `?offset=200` and so on until a page has fewer than 100 items. Restart from the first page after changes that may reorder entries. The browser offers more results on demand, including for accounts already above a limit.

## API keys

Use keys only with Google sign-in and an HTTPS `FINPLAN_SERVER_PUBLIC_URL`. The proxy must accept API traffic exclusively over TLS, preserve Host and Authorization, and keep the backend listener private. The configured origin determines transport policy. Finplan ignores forwarded headers. Exclude credentials and response bodies from proxy traces and logs.

1. Sign in, open **… → API keys** and enter a name for one trusted tool. Select **Create key**. Each key has **full access to all your financial data**, including future plans, edits, deletions and preferences. There are no scopes or per-plan grants.
2. Copy the secret into a secret manager before dismissing it. Finplan displays it once. Inject it into the tool's environment. Keep it out of URLs, command arguments, shell history, source files, prompts and logs. If you lose the key, revoke it and create a replacement.
3. Select **Revoke** next to the matching name, masked prefix and creation date to block its next request. Other keys remain active. Keys survive sign-out and restart. Revoke an exposed key immediately. For routine rotation, create and test its replacement before revoking the old one.

Send one `Authorization: Bearer <api-key>` header on [v1 data requests](README.md#rest-api) for plans, preferences, projections and benefits. Omit browser cookies and `X-Finplan-View`. No Origin is required. Invalid, revoked or mixed credentials return 401. A valid key cannot start a login, access browser sessions or manage keys (403). Another owner's plan or key ID looks missing (404).

Only a signed-in HTTPS browser session with the normal view and origin checks can use `/api/v1/api-keys`. GET lists `ID`, `Name`, `Masked` and `CreatedAt` (UTC). POST JSON `{"Name":"Import"}` with a 1–80 character name returns the metadata plus `Secret`. DELETE `/api/v1/api-keys/{id}` revokes the key. Use the public ID for deletion.

### Add an asset from Node.js

From the repository root with Node 24 or later, inject `FINPLAN_API_KEY` from your secret manager for this shell. Set `FINPLAN_SERVER_PUBLIC_URL` to the exact HTTPS origin. Leave `FINPLAN_PLAN_ID` unset for the first run. The [example](scripts/add-asset.mjs) lists plan IDs and names. Choose a disposable plan for the second run, which adds a real $100 cash asset named **Example cash**.

```sh
export FINPLAN_SERVER_PUBLIC_URL=https://plans.example.com
unset FINPLAN_PLAN_ID
node scripts/add-asset.mjs
export FINPLAN_PLAN_ID='replace-with-your-plan-id'
node scripts/add-asset.mjs
unset FINPLAN_API_KEY FINPLAN_PLAN_ID
```

The script fetches the complete plan, appends to `Assets`, sends the whole document including its original `Revision` to PUT `/api/v1/plans/{id}`, and reads it back to verify the revision and all fields. On HTTP 409, fetch the latest plan and review the concurrent changes. Reapply just the intended addition to the new document if still missing, then PUT with that document's revision. Never copy a newer revision onto a stale plan. If a request times out, check the saved plan before retrying.

## Suspend or restore a hosted owner

Changing Google's app audience affects Google sign-in. Existing Finplan sessions and API keys have their own lifetimes. When offboarding someone, suspend the owner in Finplan and remove their Google access. Use a trusted administrative shell with this deployment's `FINPLAN_DATABASE_PATH` set to the existing SQLite file, or its PostgreSQL driver and URL settings. You can also pass `--config /path/to/config.yaml` or the [database flags](CONFIGURATION.md#sources-and-precedence). The command runs migrations and exits without starting a listener or contacting Google.

Verify the exact Google subject against your identity records. You can inspect the stored subjects with `SELECT subject, suspended FROM users WHERE provider='google' AND issuer='https://accounts.google.com'`. Email is a display label and cannot identify an owner here.

```sh
finplan owner suspend "$GOOGLE_SUBJECT"
```

Suspension preserves plans and preferences. It revokes all keys and invalidates sessions in one transaction. New logins are denied. Running servers check access on each authenticated request. Work already authorized may finish, and key creation checks access again in its transaction.

To restore access, run `finplan owner enable "$GOOGLE_SUBJECT"` and confirm Google permits sign-in. The owner must sign in again and create replacement keys. Unknown subjects fail without creating an account. Reapply suspensions after restoring an older backup.

## Development data

Use a fresh SQLite file via `--database-path` in a private, persistent directory or an empty [PostgreSQL schema](DATABASE.md). The app initializes schema version 4 on startup and automatically upgrades versions 2 and 3 while preserving owners, plans and preferences. Back up any existing v1 database before upgrading. Startup refuses v1 files because their plans have no owner. Keep the backup separate and use the old version offline to inspect it if needed. There is no automatic assignment or import to the first account. Local mode has its own separate owner in the same database.

The database stores a stable internal user ID for each provider, issuer and subject combination. Email is used only as a display label. Every new user receives an independent Baseline, selected plan, theme and dollar display mode.

## Automated checks without Google

Run `go test ./...` to exercise local signed ID tokens, rejected callbacks, logout, expiry and ownership. For the Chromium test, use Node 24 and the Go version in [go.mod](go.mod). From the repository root run these commands.

```sh
cd browser
npm install --ignore-scripts --no-save --no-package-lock @playwright/test@1.66.0
npx playwright install --only-shell chromium
npx playwright test auth.spec.mjs example.spec.mjs --reporter=list
```

The browser test builds a test-only server with a local identity fixture, disposable SQLite storage and dynamically allocated loopback ports. The production binary includes no test sign-in route.
