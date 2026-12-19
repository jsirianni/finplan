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

## Connected apps

An operator can [enable MCP](MCP.md) for registered apps on a hosted HTTPS server. This adds public OAuth discovery and allows a cross-site GET to `/oauth/authorize`. Overwrite `X-Finplan-Client-IP` at the proxy for that route and `/oauth/consent` as for `/auth/login`. Consent requires a signed-in owner and a same-origin form submission.

Review the requested scopes and duration before approving. In **… → Connected apps**, check permissions, expiration and **Activity**, or choose **Disconnect** to revoke a connection. Browser sign-out leaves approved connections active. Each app uses its own owner-bound OAuth tokens for [five read-only tools](MCP-TOOLS.md). Keep REST keys, Google credentials and browser cookies out of MCP requests.

## Hosted collection limits

Set `FINPLAN_LIMITS_MAX_PLANS` (default 50 including Baseline) and `FINPLAN_LIMITS_MAX_API_KEYS` (default 10 active keys) to integers from 1 through 1000. Restart to apply changes. Local plans have no creation quota. Browser and bearer writes share each hosted owner's quota. Plan creation, duplication and key issuance return HTTP 409 with a JSON `error` at the limit. Delete plans or revoke keys to get below the limit before retrying. Lowering a limit leaves existing data and credentials intact.

The plan and key lists return up to 100 items. Request `?offset=100`, then `?offset=200` and so on until a page has fewer than 100 items. Restart from the first page after changes that may reorder entries. The browser offers more results on demand, including for accounts already above a limit.

## API keys

Use keys only with Google sign-in and an HTTPS `FINPLAN_SERVER_PUBLIC_URL`. The proxy must accept API traffic exclusively over TLS, preserve Host and Authorization, and keep the backend listener private. The configured origin determines transport policy. Finplan ignores forwarded headers. Exclude credentials and response bodies from proxy traces and logs.

1. Sign in, open **… → API keys** and name the tool. Choose a lifetime from 15 minutes to 90 days. The form starts at 30 days. **Analyze** starts with **Read plans** and **Run projections and estimate benefits**. Review what the key can do before selecting **Create key**. Permissions apply to every current and future plan you own. Each change requires an explicit choice.
2. Copy the secret into a secret manager before dismissing it. Finplan displays it once and stores only its SHA-256 verifier alongside the metadata. Inject the secret into the tool's environment. Keep it out of URLs, command arguments, shell history, source files, prompts and logs.
3. Review the grants, name, masked prefix and creation date in the same menu. Select **Revoke** to block the next request. Other keys remain active. Keys survive sign-out and restart. Revoke a lost or exposed key immediately. To rotate a key or change its permissions, create and test a replacement, switch the tool and revoke the old one. Suspending an owner revokes all their keys.

### Choosing permissions

Send one `Authorization: Bearer <api-key>` header on [v1 data requests](README.md#rest-api). Omit cookies and `X-Finplan-View`. Bearer requests do not require Origin. All grants in each row are required together. Routes below are relative to `/api/v1/`. HEAD follows GET.

| Operation | Required grants | Effect |
| --- | --- | --- |
| GET `plans`, GET `plans/{id}` | `plans:read` | List names, IDs and revisions or read all saved inputs. |
| POST `project`, GET `benefit` | `projections:run` | Calculate from submitted inputs only. |
| [Targeted edits](EDITS.md) | `plans:read` + `plans:write` | Return item information or position. Removing an item leaves the plan intact. Internal projection validation needs no separate grant. |
| POST `compare` | `plans:read` + `projections:run` | Compare requested revisions or apply temporary spending changes. MCP requires the same two scopes. |
| GET revision list and details, POST restore | Browser only | Local owner or hosted owner with session, view and origin checks. Unavailable to API keys and MCP, even with all permissions. |
| PUT `plans/{id}` | `plans:write` | Replace all inputs at the supplied revision. Validation returns no projection and leaves selection unchanged. |
| POST `plans` | `plans:write` + `preferences:write` | Create and select a new default plan. |
| POST `plans/{id}/duplicate` | `plans:read` + `plans:write` + `preferences:write` | Read the source, return a copy and select it. |
| DELETE `plans/{id}` | `plans:delete` + `preferences:write` | Permanently remove a plan. Deleting the active plan selects a fallback. Both grants apply even to inactive plans. |
| GET `preferences` | `preferences:read` | Read the selected ID, theme and real terms setting. |
| PUT `preferences` | `preferences:write` | Replace all three settings, including selection. |

For a what-if analysis, use Analyze to list plans, fetch one by ID, change a copy in memory and POST it to `project?real=true`. Discard the copy afterward. A save would return 403. No grant implies another. In particular, saving can erase child inputs but cannot delete a plan. Allowing a tool to create, copy or delete plans also lets it change your display settings.

An untrusted host or origin gets 403. Invalid, expired, revoked, damaged or mixed credentials get 401. A valid key without all required permissions gets a generic 403 before input validation, calculation or resource lookup. Keys cannot start a login, use a browser session, manage keys or read activity. With sufficient rights, a well-formed request targeting another owner's plan gets the same 404 as a missing plan.

### Managing keys over HTTPS

Only a signed-in browser with the usual session, view and origin checks can use `/api/v1/api-keys`. POST a single UTF-8 JSON object with content type `application/json` and no query string. For example, this request grants Analyze access.

```json
{"Name":"Scenario review","Grants":["plans:read","projections:run"],"LifetimeSeconds":2592000}
```

Include exactly `Name`, `Grants` and `LifetimeSeconds` once each. Choose a JSON integer from 900, 3600, 86400, 604800, 2592000 or 7776000 (15 minutes, 1 hour, 1 day, 7 days, 30 days or 90 days). Fractions and exponents are invalid. Each day is exactly 24 hours. Names must have 1–80 characters after trimming and no control characters. Supply one to six distinct grant strings exactly as shown above. Omitted or null fields, duplicate members or grants, unknown fields or grants, wrong case, extra whitespace in a grant, malformed JSON and wrong types return 400. An empty `Grants` array also returns 400. Rejected requests issue no secret and use no quota slot.

GET returns up to 100 keys per page, newest first. Increase `offset` by 100 until a page has fewer than 100 items. Restart after changes. Check the full public `ID` alongside `Name`, `Masked`, `CreatedAt`, `ExpiresAt`, `LastUsedAt`, `Status` and canonical `Grants`. Only POST returns `Secret`. Dates are UTC. An unreadable date is null. Damaged permissions have `InvalidPermissions` and empty grants. An unreadable last use has `InvalidLastUse` and displays as unavailable.

The server accepts a key from creation up to but excluding its expiration millisecond. Use never extends it. At expiration a slot becomes available immediately, even before cleanup. Requests already admitted may finish. DELETE `/api/v1/api-keys/{id}` returns 204 for confirmed removal of an active or invalid key. Expired, already closed, unknown and foreign IDs return the same 404. Expired keys remain visible for up to 30 days. Revoke a damaged key with an uncertain deadline to free its slot.

When a lookup finds an expired key, the server erases its verifier. Once erased, a slower server clock cannot restore access or change the recorded expiry to a revocation or suspension. If erasure fails, the lookup still denies access. Keep server clocks synchronized and investigate `cleanup_failed` warnings.

If the proposed lifetime elapses before commit, issuance fails with 400. If it elapses during commit, a 409 reports expiration before delivery and the committed history remains. Quota also returns 409. On a timeout, connection loss or server error, refresh before retrying any write. If the secret was lost, revoke the unwanted ID before replacing it.

### Investigate key activity

Open **API keys → Activity** and refresh. Compare the full ID with the key list, even when two labels or masked prefixes match. Check the time, operation and status against your tool and its grants. A 403 can indicate a missing grant or an attempt to call a browser-only endpoint. Revoke a suspected leak immediately. For planned rotation, issue a least-privilege replacement, save the new secret, test it, switch the tool, verify activity for the new ID and revoke the old ID. At quota, wait for expiry or schedule a gap to revoke first.

The HTTPS browser session and view are required for GET `/api/v1/api-key-activity`. Each page contains `Items` and a nullable `NextCursor`. Pass it unchanged as the sole `cursor` parameter to read up to 100 older events. Refresh from the beginning for new events. The feed shows issuance, expiration, revocation, suspension and attempted operations. Times are UTC and operations use the authentication instant. HEAD appears under GET. The status describes the server outcome, including a committed change whose response never arrived.

Last use includes recorded denials and failures. An ordinary null means no recorded use. Invalid credentials, rejected origins, redirects and session traffic do not count. A bearer change to a plan or preferences commits with its successful activity record. Reads, calculations, denials and failed requests can have gaps if recording fails. The feed covers up to 30 days, the latest 10,000 recorded operations per owner and lifecycle events for up to 2,000 retained keys. Older uses may disappear while a key still shows its last use. Uses can also outlive removed keys. Times and IDs are sensitive. [Protect the database and logs](DATABASE.md#initialization-and-upgrades).

### Add an asset from Node.js

Use just `plans:read` and `plans:write` for this example. From the repository root with Node 24 or later, inject `FINPLAN_API_KEY` from your secret manager for this shell. Set `FINPLAN_SERVER_PUBLIC_URL` to the exact HTTPS origin. Leave `FINPLAN_PLAN_ID` unset for the first run. The [example](scripts/add-asset.mjs) lists plan IDs and names. Choose a disposable plan for the second run, which adds a real $100 cash asset named **Example cash**.

```sh
export FINPLAN_SERVER_PUBLIC_URL=https://plans.example.com
unset FINPLAN_PLAN_ID
node scripts/add-asset.mjs
export FINPLAN_PLAN_ID='replace-with-your-plan-id'
node scripts/add-asset.mjs
unset FINPLAN_API_KEY FINPLAN_PLAN_ID
```

The [example client](scripts/add-asset.mjs) discovers the targeted append operation through OpenAPI. It sends the original revision and one cash asset worth 10,000 cents, then checks the saved plan. After a conflict or uncertain response, read the latest inputs and review the intended addition before doing anything else. A matching asset does not prove which writer added it. Never repeat an uncertain append with a newer revision automatically.

## Suspend or restore a hosted owner

Changing Google's app audience affects Google sign-in. Existing Finplan sessions and API keys have their own lifetimes. When offboarding someone, suspend the owner in Finplan and remove their Google access. Use a trusted administrative shell with this deployment's `FINPLAN_DATABASE_PATH` set to the existing SQLite file, or its PostgreSQL driver and URL settings. You can also pass `--config /path/to/config.yaml` or the [database flags](CONFIGURATION.md#sources-and-precedence). The command runs migrations and exits without starting a listener or contacting Google.

Verify the exact Google subject against your identity records. You can inspect the stored subjects with `SELECT subject, suspended FROM users WHERE provider='google' AND issuer='https://accounts.google.com'`. Email is a display label and cannot identify an owner here.

```sh
finplan owner suspend "$GOOGLE_SUBJECT"
```

Suspension preserves plans and preferences. It revokes all keys and MCP connections and invalidates sessions in one transaction. New logins are denied. Running servers check access on each authenticated request. Work already authorized may finish. Key issuance, MCP code exchange and refresh check access again in their transactions. Restoration requires fresh credentials and consent.

To restore access, run `finplan owner enable "$GOOGLE_SUBJECT"` and confirm Google permits sign-in. The owner must sign in again and create replacement keys. Unknown subjects fail without creating an account. Reapply suspensions after restoring an older backup.

## Development data

When switching to expiring keys, [start with a fresh SQLite file or empty PostgreSQL schema](DATABASE.md#initialization-and-upgrades). Earlier development databases can already have Goose version 1 without expiration and activity fields. Goose will skip the edited initial schema. Sign in, issue a new key with a lifetime and explicit grants for each tool and replace the secret in its secret manager. Finplan does not import old plans, accounts or keys. Local mode has its own separate owner in the same database.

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
