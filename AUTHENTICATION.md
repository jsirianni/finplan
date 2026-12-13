# Sign-in and plan ownership

## Choose how to run

By default, Finplan listens on IPv4 loopback for one local user. Any process or person able to access that listener can work with the local plans. Keep it private. Local mode needs no network connection. Keep the listener private or restrict access at a trusted proxy.

Hosted mode requires Google sign-in. Anonymous visitors can see the sign-in page, stylesheet and sign-in routes. A signed-in user can run calculations, change their own settings and manage their own plans. There are no administrator, sharing or cross-account access permissions. Anyone Google permits to sign in to this OAuth client can create their own account. Use the Google app's audience settings to limit who can sign in.

## Environment

All five settings are read at startup. Omit unused variables. Empty authentication values or surrounding whitespace fail startup. See [server configuration](CONFIGURATION.md) for the listener and database settings. Local mode also supports `FINPLAN_PUBLIC_URL` for container port mapping.

| Variable | Type and allowed values | Default and requirement | Example |
| --- | --- | --- | --- |
| `FINPLAN_AUTH_MODE` | Enum, `local` or `google` | Defaults to `local`. Set `google` to enable all settings below. | `google` |
| `FINPLAN_PUBLIC_URL` | Browser origin, HTTPS without credentials, path, query, fragment or trailing slash. HTTP only on localhost or 127.0.0.1. | Required with Google. Use the browser's exact host and non-default port. | `https://plans.example.com` |
| `FINPLAN_GOOGLE_CLIENT_ID` | Nonempty Google web client ID | Required with Google | `123-example.apps.googleusercontent.com` |
| `FINPLAN_GOOGLE_CLIENT_SECRET` | Nonempty secret from the same client | Required with Google. Inject from your secret store. | `<secret from Google>` |
| `FINPLAN_SESSION_TTL` | Go duration from `1m` to `168h` | Absolute session lifetime, defaults to `12h` | `8h` |

An incomplete Google configuration, Google credentials or a session lifetime in local mode, or failed discovery stops startup. Invalid credentials will fail during sign-in. There is no fallback to local plans.

## Google setup and local smoke test

1. Follow [Google's OpenID Connect setup](https://developers.google.com/identity/openid-connect/openid-connect) to configure the consent screen and audience in Google Cloud. Add test users if the app is in testing. Create an OAuth client of type **Web application**. Finplan uses the `openid` and `email` scopes.
2. Register the public origin followed by `/auth/callback`. Finplan lowercases the host and omits the default port (443 for HTTPS or 80 for HTTP) in both the browser origin and the redirect URI. For this local smoke test, use `http://localhost:9090/auth/callback`. For production, use a separate client and register the production URL, for example `https://plans.example.com/auth/callback`.
3. Set the client ID and secret using the environment or your secret store. With both already injected, start a test instance from the repository in PowerShell.

   ```powershell
   $env:FINPLAN_AUTH_MODE = 'google'
   $env:FINPLAN_PUBLIC_URL = 'http://localhost:9090'
   $env:FINPLAN_SESSION_TTL = '10m'
   go run ./cmd/finplan --port 9090 --db ':memory:'
   ```

4. Visit [the local test instance](http://localhost:9090/). Choose **Sign in with Google**, approve consent and check the displayed address under **…**. Create a named plan, switch to dark mode and open the planner in another tab.
5. Select **… → Sign out**. Both tabs should show sign-in. Choose a different Google account. Verify it starts with only Baseline, light theme and future dollars. Sign out, return as the first account and verify the saved plan and settings. Leave a session open to verify expiry. Stop the server to discard the in-memory test data.

## Deployment

Run one Finplan process behind a TLS reverse proxy on the same host. Set the public HTTPS origin, preserve the browser's Host and Origin headers, and proxy all routes to the private loopback listener. Forwarded headers cannot change the trusted origin. Disable caching. Do not record callback query strings, cookies, authorization headers or request bodies in proxy logs. Allow outbound HTTPS for Google discovery, token exchange and signing keys. Use a dedicated hostname for the app.

Login uses a one-use, five-minute browser-bound state, a nonce, PKCE and verified ID tokens. The server uses an opaque HttpOnly, SameSite=Lax session cookie scoped to the host and root path. HTTPS adds Secure and the `__Host-` prefix. HTTP is reserved for loopback tests. Sessions live in memory. A restart signs everyone out. Signing out revokes that session and cancels any pending sign-in from that browser, including verification already in progress. Sign-out does not sign the user out of Google. Use a single process until sessions and pending logins can be shared.

Each process retains up to 4,096 pending sign-ins and 4,096 sessions. A full pool returns HTTP 429 for new sign-ins. Login attempts trigger cleanup at most once per minute. Each request still checks expiry immediately.

Authenticated API clients first GET `/api/v1/session` and send the returned public `View` value in `X-Finplan-View` on subsequent API calls. This lets the server reject requests from a stale page after account changes. The session cookie authenticates the request. Use the server's `RemainingMS` for expiry timers and recheck the session when a tab becomes visible. Include the exact public Origin on writes, including POST `/api/v1/logout`. Missing credentials or a stale view return 401. A foreign plan ID gives the same 404 as an unknown ID.

## Development data

Use a fresh SQLite file via `--db` in a private, persistent directory or an empty [PostgreSQL schema](DATABASE.md). The app initializes schema version 2 on startup. Back up any existing v1 database before upgrading. Startup refuses v1 files because their plans have no owner. Keep the backup separate and use the old version offline to inspect it if needed. There is no automatic assignment or import to the first account. Local mode has its own separate owner even in a v2 file.

The database stores a stable internal user ID for each provider, issuer and subject combination. Email is used only as a display label. Every new user receives an independent Baseline, selected plan, theme and dollar display mode.

## Automated checks without Google

Run `go test ./...` to exercise local signed ID tokens, rejected callbacks, logout, expiry and ownership. For the Chromium test, use Node 24 and Go 1.25 or later. From the repository root run these commands.

```sh
cd browser
npm install --ignore-scripts --no-save --no-package-lock @playwright/test@1.66.0
npx playwright install --only-shell chromium
npx playwright test auth.spec.mjs --reporter=list
```

The browser test builds a test-only server with a local identity fixture, disposable SQLite storage and dynamically allocated loopback ports. The production binary includes no test sign-in route.
