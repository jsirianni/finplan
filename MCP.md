# Connect an app to Finplan

Finplan can serve five read-only [Model Context Protocol tools](MCP-TOOLS.md) at `https://plans.example.org/mcp`. A connected app can identify a saved plan, read its annual spending and phase dates, run a projection, compare two scenarios and estimate Social Security benefits. Finplan calculates the results and signed differences locally. No model, OpenAI API key, additional database or separate service is required.

**MCP is off by default.** Offline local use and the [REST API](README.md#rest-api) work independently. Only enable it for clients you trust to receive private financial information.

## Grant, review or revoke access

1. Start the connection in an app registered by the Finplan operator. Check the Finplan hostname and sign in with Google if asked.
2. Check your displayed account and the client ID. Choose the requested permissions you want to share. `plans:read` covers names, IDs, current revisions, spending and timing across **all current and future plans**. `projections:run` permits benefit estimates. Together they allow projections and [scenario comparisons](MCP-TOOLS.md#compare_scenarios), including temporary spending changes. These reveal starting age, inflation, net worth, FI milestones and shortfalls derived from saved inputs. Apps cannot inspect earlier revisions, restore them or edit plans.
3. Choose 15 minutes, 1 hour, 1 day, 7 days, **30 days** (default) or 90 days. Select **Allow access** or **Cancel**. A successful exchange replaces your previous connection to this client. To change permissions or renew consent, reconnect.
4. In Finplan open **… → Connected apps** to review each connection's ID, permissions, last use and expiration. Select **Activity** to review recent calls. Match the connection ID even if the same app has been authorized more than once.
5. To revoke access, choose **Disconnect** and confirm. The next request or renewal fails. Already authorized work may finish. Remove the connection on the client side as well. Revocation cannot erase results the client already received.

Signing out of the browser leaves approved connections active. Suspending an owner revokes all connections, including their refresh tokens. Restoring access requires a new sign-in and consent.

## Initialize a development database

This pre-GA change edits `internal/storage/migrations/00001_initial.sql` in place for plan history and the expanded activity records, including `compare_scenarios`. It affects every installation, even with MCP disabled. An older database already marked Goose version 1 lacks these changes. There is no conversion, backfill or automatic reset.

Stop the server and preserve the old database and sidecars privately. For a disposable SQLite installation select a new filename with `--database-path`. For PostgreSQL create a fresh empty database or an empty schema owned by the application role and configure the URL's `search_path`. See [database setup](DATABASE.md). Start Finplan to initialize it, restart with the same settings to verify persistence, then sign in, recreate test plans, reissue REST keys and reconnect clients. Keep the previous database separate.

## Configure the server

First configure [Google sign-in](AUTHENTICATION.md#google-setup-and-local-smoke-test) with a production HTTPS origin. Google redirects back to Finplan at `/auth/callback`. A separate registration below identifies each client that may request Finplan data. The operator supplies the client ID, a fresh cryptographically random secret and the client's exact HTTPS callback. Give those credentials only to the client's secure OAuth configuration.

This example uses placeholders. Replace them before starting `finplan --config config.yaml`. Restrict file access to the service account or inject the secret settings through a secret manager.

```yaml
server:
  public_url: https://plans.example.org
auth:
  mode: google
  google:
    client_id: "<Google web client ID>"
    client_secret: "<Google web client secret>"
mcp:
  enabled: true
  clients: |-
    [{"id":"analysis-app","secret":"<random base64url value without padding>","redirect_uri":"https://client.example.org/callback"}]
```

| YAML | Environment | CLI |
| --- | --- | --- |
| `mcp.enabled` | `FINPLAN_MCP_ENABLED` | `--mcp-enabled=true` |
| `mcp.clients` | `FINPLAN_MCP_CLIENTS` | `--mcp-clients` |

The client list is a JSON **string** in each configuration source. Avoid passing secrets on the command line. Register 1–100 confidential clients, up to 256 KiB total. IDs have 1–128 ASCII letters, digits, underscores or hyphens. Secrets accept the same characters and require 32–128 characters. Use at least 32 random bytes before encoding. Each entry needs a unique ID and one exact HTTPS callback including a path, up to 2,048 bytes. Queries, fragments, user information and wildcards are rejected. Use a separate registration for each callback. There is no dynamic registration or client metadata URL fetch.

Run one Finplan process behind a trusted TLS proxy. Keep the plaintext listener private. Serve at the origin root, preserve Host, Origin, Authorization, Accept, Content-Type, `Mcp-*`, `WWW-Authenticate`, Location and Retry-After. Overwrite `X-Finplan-Client-IP` with the actual peer IP for `/auth/login`, `/oauth/authorize` and `/oauth/consent`. Set `FINPLAN_AUTH_LOGIN_PROXY` if the proxy's upstream IPv4 address differs from `127.0.0.1`. Disable caching and request tracing. Omit query strings, callback locations, headers, cookies and bodies from logs. Never expose the upstream directly.

Set `mcp.enabled` to `false` and restart to remove the MCP endpoint, OAuth routes and Connected apps controls. Disabling pauses access. Existing grants keep their deadlines and can work again if re-enabled. Rotating a secret alone also leaves existing grants in place. Disconnect first for permanent revocation. At enabled startup Finplan removes expired grants, grants for removed client IDs and grants for a different resource. Never assign a previous ID to a different app.

## Client protocol

Finplan uses the [official Go SDK v1.9.1](https://github.com/modelcontextprotocol/go-sdk/releases/tag/v1.9.1) for Streamable HTTP, JSON-RPC, version negotiation, typed tools and client tests. [JSON Schema for Go](https://github.com/google/jsonschema-go) supplies its schema types and generation with Finplan bounds. [go-oauth2 v4](https://github.com/go-oauth2/oauth2) validates authorization and token requests, verifies S256 challenges and formats responses. Finplan handles consent and uses its existing owner transactions for issuance, rotation and revocation so suspension cannot race an independent token store.

### Authorization

1. Follow the `401` Bearer challenge to `/.well-known/oauth-protected-resource/mcp`, then read `/.well-known/oauth-authorization-server` at the advertised issuer. Confirm the issuer equals the configured public origin and the protected resource is exactly that origin plus `/mcp`. Only these metadata documents are public discovery. Even tool listing requires a token.
2. Navigate the browser to `GET /oauth/authorize` with `response_type=code`, `client_id`, `redirect_uri`, `resource`, a space-separated `scope`, random `state`, `code_challenge` and `code_challenge_method=S256`. Request only the scopes in the [tool table](MCP-TOOLS.md). Keep the PKCE verifier private. Finplan binds consent to the browser, its current session view and a one-use ticket. Verify the returned `state` and `iss` before exchanging the code.
3. Send a form-encoded `POST /oauth/token` with `grant_type=authorization_code`, `code`, `code_verifier` and the same `resource`. If supplied, `redirect_uri` must still match exactly. Authenticate the client using HTTP Basic or `client_secret_post`, never both. The owner may have narrowed the requested scopes. Check the returned `scope`.
4. Send one `Authorization: Bearer <access token>` header on each MCP request. Omit cookies, browser view headers and query parameters. Credentials must stay out of tool arguments and prompts. Browser cookies, Google tokens and REST keys cannot authorize MCP. MCP tokens have no REST access.
5. Access lasts up to 15 minutes, capped by consent expiry. Renew at the token endpoint with client authentication, `grant_type=refresh_token`, the current `refresh_token` and `resource`. Omit `scope`. Serialize refreshes and replace **both** tokens. Reusing a spent refresh token revokes the connection. After a lost refresh response, reconnect. Refresh never extends consent and a connection allows at most 32,768 rotations.

Google authenticates the owner using verified provider, issuer and subject. Email is a display label. Finplan issues opaque credentials and persists only token verifiers. Each request must match the configured resource including issuer origin, a registered client, live deadlines, the approved scopes and the owner's active access generation. Finplan checks each tool against its fixed permission requirements before reading data or reserving projection capacity. Tool annotations and `_meta.securitySchemes` describe permissions to the client.

An approval records the connection version for that owner and client. Token exchange checks it under the owner lock. Finplan retains the last connection ID after disconnect so an earlier approval cannot restore access, even if the app had no active connection when approved. A restart discards pending approvals and clears inactive version records when MCP starts.

### Requests and limits

Use `POST /mcp`, `Content-Type: application/json` and `Accept: application/json, text/event-stream`. Send one JSON-RPC object per request. Use a string or a signed 64-bit integer for the ID. Omit it for notifications. The SDK serves stateless JSON responses with no persistent MCP session or standalone event stream. Origin, when present, must match the public origin. There is no cross-origin browser API.

| [MCP revision](https://modelcontextprotocol.io/specification/latest/basic/versioning) | How to connect |
| --- | --- |
| `2026-07-28` | Use `server/discover` and per-request protocol metadata. Send matching `Mcp-Protocol-Version`, `Mcp-Method` and, for tool calls, `Mcp-Name` headers. |
| `2025-11-25` | Use `initialize` and `notifications/initialized`. Send the negotiated `Mcp-Protocol-Version` on subsequent requests. |

The SDK handles missing headers during legacy negotiation. Clients must read `structuredContent`. Results have no duplicate financial text block. Use `tools/list` for the exact schemas and `tools/call` for operations. The [worked examples](MCP-TOOLS.md) cover resolving a duplicate name, signed deltas for individual phases, stale revisions, benefit estimates and interpreting the final balance.

- Requests have a 1 MiB limit, with 4 KiB for tool arguments. Responses are capped at 2 MiB, list pages at 100 plans. No batches, household exports or annual projection rows.
- Browser, REST and MCP share four projection slots. Finplan reads the requested revisions in one owner-scoped snapshot, releases storage resources and applies temporary changes to a copy. A comparison runs both projections sequentially in one slot under the same 25-second request deadline. Closing the request cancels work. There is no session for a later cancellation message to address.
- Authorization queries are limited to 8 KiB and form bodies to 16 KiB. A pending authorization lasts five minutes, with 32 per source and 4,096 total. One-use codes expire after one minute with at most 4,096 outstanding. A restart clears pending flows and sessions. Completed connections survive restart.
- Connected apps records only the connection ID, time, known tool and outcome of authenticated calls. Unknown operations omit the supplied name. Up to 10,000 events per owner are visible for 30 days, separate from REST key history. Recording is best effort. SDK logging is disabled and protocol errors use fixed messages. Neither financial data nor credentials belong in telemetry. A connected app can retain results under its own policies.

### Troubleshooting

| Symptom | Action |
| --- | --- |
| No discovery or consent | Confirm the feature is enabled, check the proxy paths, HTTPS origin and trusted source header, then compare the registered callback byte for byte. |
| `401` or `invalid_grant` | Verify issuer, resource, client and token type. Refresh once if eligible, otherwise reconnect. After suspension, obtain fresh consent. |
| `403 insufficient_scope` | Check `WWW-Authenticate` and reconnect with the required scopes and owner consent. Finplan uses the MCP HTTP challenge. Clients that require a tool-level `_meta["mcp/www_authenticate"]` result may need manual reconnection. A foreign Origin or Host also gives 403. |
| `401 invalid_client`, `unsupported_grant_type` or `unsupported_response_type` | Verify the client authentication method and credentials. Use the code flow and only the advertised grant types. |
| `503` during authentication | Keep the token and retry with backoff once storage is available. |
| `400`, `405`, `413` or `415` | Check the version, matching headers, POST method, JSON object, media types and size. Inspect `isError` for tool-specific guidance. |
| `429`, `503` or `504` | Let pending sign-ins expire, retry busy projections after `Retry-After: 1` with backoff, or discard a timed-out result and retry the same revision. |

## Verification

Run `go test -count=1 ./internal/web -run 'MCP|Compare'` for the local TLS workflow, direct wire tests, comparisons and permission matrix. `TestCompareScenarios` checks both transports against ordinary projections and verifies saved inputs, revision history and preferences stay unchanged. `TestMCPCompareAdmission` checks overload and recovery. Run [the complete suite](README.md#build-and-verify) with disposable PostgreSQL for both database engines, race detection and strict application coverage. [Browser checks](BROWSER-CHECKS.md) exercise consent and Connected apps. All use synthetic data. Statement coverage measures Finplan code and cannot establish third-party interoperability or model behavior.

### Optional ChatGPT check

Follow [OpenAI's connection guide](https://developers.openai.com/plugins/deploy/connect-chatgpt) and [authentication guidance](https://developers.openai.com/plugins/build/auth) in a workspace that permits custom apps with preconfigured OAuth credentials. Use a disposable owner. Select OAuth, enter the public HTTPS `/mcp` URL and use the exact callback shown for that app when registering it with the operator. Supply the matching client ID and secret in secure configuration. The client must support [MCP authorization](https://modelcontextprotocol.io/specification/latest/basic/authorization), including S256 and resource indicators on token requests. Clients requiring dynamic registration, public-client authentication or automatic refresh without `resource` cannot use this setup.

Connect, approve the requested scopes and ask for a baseline and a $5,000 annual accumulation spending increase on one identified plan. Compare both balances against Finplan, check that the saved revision stayed fixed, then disconnect in Finplan and confirm further access fails. This optional exercise is separate from the automated tests. No live ChatGPT integration or tool selection has been verified.
