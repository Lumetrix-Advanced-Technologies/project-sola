# Owletly as a platform — API-key scopes, outbound webhooks, the MCP server and the AI listing writer

> Status: Living · Owner: platform team (open-platform engineer) · Created 2026-12-04 · Updated 2026-12-07 (alpha-plan P2p
> NEW-18 key policy and console confirmation above an amount, §2.1 and §4.5; P2q AI-assistant sign-in, Owletly as an
> OAuth 2.1 authorization server for /mcp, §4.4; P2r official Zapier, Make and n8n app scaffolds, §6; keys stop with their
> creator's access) · Updated 2026-12-05 (minor fixes: §4 credentialed CORS is the console's only; final pass: §4.3 the console Developer area, §10; security review: keys cannot mint broader keys, one-time secrets never replayed; absolute MCP endpoint, global-only IP limit, editable draft attributes, ops reads of API keys; 2026-12-04: MCP limiter and usage, ops health, listing jobs)
> Decision: [ADR-0025](../adr/0025-owletly-connect-commerce-platforms.md) §5-§6 (D-746). Module: [connect](modules/connect.md)
> (`services/core/internal/modules/connect/`: `open_platform.go`, `webhook_out*.go`, `mcp*.go`, `listing_ai.go`,
> migration `0002_open_platform.sql`) · scopes: identity (`identity/scopes.go`, migration `0002_api_key_scopes.sql`) ·
> brain: `POST /v1/listing/write` (`services/brain/src/owletly_brain/listing.py`; Go client
> `integrations/brain/listing.go`) · SDK: `packages/sdk/src/modules/developer.ts` · security: [security.md §3.6](security.md)

## 1. Purpose

The "one-man army" layer: the owner's own tools and AI assistants work on Owletly's data with keys the owner controls.

* **Scoped API keys** — a key says *what* (roles) and *where* (scopes: REST read / write, webhooks, MCP).
* **Outbound webhooks** — Owletly pushes signed events (orders, stock, payments, channels, inbox) to the owner's
  HTTPS endpoints: Zapier, Make, n8n or their own code.
* **MCP server** at `/mcp` — Claude, ChatGPT or any MCP client reads and runs the shop through 14 curated tools.
* **AI listing writer** — one product becomes channel-ready copy for every connected channel, in English and Bangla,
  reviewed by the owner before it is published.

Every write goes through the same module code, RBAC, kill switches and audit trail as the console.

## 2. API-key scopes

`POST /v1/identity/api-keys {name, roles, scopes?}` → `201 {api_key: {…, scopes}, secret}` (the secret once — also
for an idempotent retry: the idempotency layer never stores it, so a repeat with the same `Idempotency-Key` answers
409 `idempotent_secret_not_replayable`; `httpx.NoReplay`, 2026-12-05).

| Scope | Grants | Implies |
|---|---|---|
| `read` | REST: the key's roles' read permissions (`*.read`, `*.list`, `*.view`, `*.export`, `*_read`) | — |
| `write` | REST: every permission of the key's roles, except managing webhook endpoints | `read` |
| `webhooks:manage` | REST: `connect.webhook.read` + `connect.webhook.manage` (if the roles have them) | — |
| `mcp:read` | `/mcp`: read tools | — |
| `mcp:write` | `/mcp`: write tools | `mcp:read` |

* No scopes given → `{read, write}` (the REST API as before). Keys created before scopes existed keep the full set
  (migration default, dev-era backward compatibility).
* Enforcement (identity `authn.go`, `scopes.go`): the REST principal of a scoped key carries only the permissions its
  scopes allow and **never the owner wildcard**, so every `httpx.Require` route enforces scopes. Owner-only permissions
  (`identity.owner.*`, `billing.manage`) never travel on a scoped key. An MCP-only key gets 403 on every `/v1` route.
* `/mcp` resolves keys through identity's `APIKeyScopesFunc` port: scopes + the key's role permissions **narrowed to
  what its creator may do now** (demote the creator → the key loses the same rights; disable or remove the creator →
  the key stops working on `/mcp`).
* Presets in the SDK (`SCOPE_PRESETS`): `rest`, `readonly`, `zapier` (`read, write, webhooks:manage`),
  `assistant_read` (`mcp:read`), `assistant` (`mcp:write`).
* **A key that creates keys** (its roles hold `identity.api_key.manage` and its scopes `write`) creates them only
  within its own power (2026-12-05 review): every requested scope must be one it has (403 `scope_exceeds_key`) and the
  requested roles may grant only permissions its own roles grant (403 `role_exceeds_key`). The new key inherits the
  calling key's creator (`created_by`) and records `created_by_key`; revoking a key revokes every key it created,
  transitively. A `read`+`write` key handed to Zapier therefore cannot mint itself a `webhooks:manage` or MCP key.

### 2.1 Key policy for owners' AI assistants (NEW-18, D-1080; 2026-12-07)

* **Sales by default.** A key created without roles gets `sales` (orders, customers, the inbox, checkout links). Admin
  (needed to publish listings) is an explicit choice; the console preselects Sales (assistant "look and act") or
  Viewer ("look only") — SDK `PRESET_DEFAULT_ROLE`.
* **No full-access keys.** Refused with 422: a key holding every scope at once (`full_access_key_refused`: REST, webhooks
  and MCP on one key — split it), and an AI-assistant (MCP) key with the owner role (`assistant_key_owner_refused`).
  A REST-only owner key stays possible (owners only). `GET /v1/identity/api-keys` flags existing ones (`full_access`,
  `full_access_reason`); the ops action **`identity.reissue_full_access_keys`** lists them (dry run, the default) and
  revokes them (and the keys they created); the live gate `identity.no_full_access_keys` (reported, not blocking)
  and the [go-live checklist](../runbooks/alpha-go-live-checklist.md) carry "no full-access development keys".
* **A key stops with its creator's access, on REST too** (the safe default for testers' keys, phase-1 review): every
  request re-checks the creator (cached 30 s): disabled, removed from the workspace, or — while the access list is on,
  always during the alpha — taken off it → `401 api_key_creator_lost_access` / `api_key_creator_not_allowlisted`; the
  key works again when the creator is listed again. Its REST permissions are its scopes' share of its roles **∩ the
  creator's current permissions**, and an owner key whose creator is no longer an owner loses the owner role. Keys
  without a recorded creator (operator tools) are not narrowed.
* **Console confirmation above an amount** (§4.5) for the write tool that moves money's worth: `create_manual_order`.
* The terms clause is in the draft terms §4.3 (P1-19).

## 3. Outbound webhooks

### 3.1 API (`/v1/connect`, tenant from the credential)

| Route | Permission (+ key scope) | |
|---|---|---|
| `GET /webhook-events` | `connect.webhook.read` (`read` or `webhooks:manage`) | the event catalog (type, group, description, delivered fields) and the signature scheme |
| `GET /webhook-endpoints` · `GET /webhook-endpoints/{id}` | read | endpoints (`secret_hint` only), health, `notice` when disabled |
| `POST /webhook-endpoints` `{url, event_types, description?}` | `connect.webhook.manage` (`webhooks:manage`) | `201 {endpoint, secret}` — **the secret once**, `Cache-Control: no-store`, never kept for an idempotent replay (409 `idempotent_secret_not_replayable`); 422 `unsafe_url`, 400 unknown type, 409 `too_many_endpoints` |
| `PATCH /webhook-endpoints/{id}` `{url?, event_types?, description?, enabled?, version?}` | manage | `enabled: true` re-enables (counters reset); 409 `version_conflict` |
| `DELETE /webhook-endpoints/{id}` | manage | 204; its delivery log goes with it |
| `POST /webhook-endpoints/{id}/rotate-secret` | manage | `{endpoint, secret}` once (never replayed); the previous secret keeps signing 24 h |
| `POST /webhook-endpoints/{id}/test` | manage | 202, a `connect.webhook_endpoint.tested` delivery |
| `GET /webhook-endpoints/{id}/deliveries?status=&limit=&cursor=` · `GET /webhook-deliveries/{id}` | read | the delivery log (detail: payload + last 20 attempts) |
| `POST /webhook-deliveries/{id}/replay` | manage | 201, a new delivery with the **same event id**; 409 `endpoint_disabled` |

URLs pass the SSRF guard (`commerce.ValidateMerchantURL`: https, public addresses, no credentials, no internal names)
and every delivery uses `commerce.SafeHTTPClient` (the address is re-checked when dialling: DNS rebinding) with
**redirects not followed** (a 3xx is a failed attempt). Path and query are kept (Zapier's hook id lives there).
**Development exception:** with `OWLETLY_ENV` dev or test **and** the simulator (`Config.DevExceptions`) http and
private addresses are accepted, so a local receiver works; live mode never, and since 2026-12-05 never a
simulator-mode staging deployment either (`OWLETLY_ENV=prod`, D-026: reachable from the internet, so the guard stays —
`TestStagingKeepsTheWebhookSSRFGuard`).

### 3.2 Wire format

```http
POST https://hooks.example.com/owletly
Content-Type: application/json
User-Agent: owletly-webhooks/1
X-Owletly-Event-Id: 01a240be-9c48-748e-8fdc-0c3498a51a1a
X-Owletly-Event-Type: sales.order.dispatched
X-Owletly-Delivery-Id: 01a240be-9c5b-777e-a6e5-521320a806c1
X-Owletly-Signature: t=1764846000,v1=5f1c…e9   (a second v1 for 24 h after a rotation)

{"id":"01a240be-…","type":"sales.order.dispatched","created_at":"2026-12-04T11:09:23Z","api_version":"2026-12-04",
 "workspace_id":"01a23fac-…","delivery_id":"01a240be-…","data":{"order_id":"…","number":"DT-2026-000123",
 "status":"dispatched","courier":"pathao","tracking_id":"PTH123","total_minor":245000,"currency":"BDT","lines":[…]}}
```

* `v1 = hex(HMAC-SHA256(key = the whole secret string "whsec_…", message = "<t>.<raw body>"))`.
* Receivers must verify on the **raw body**, compare in constant time, refuse `|now − t| > 5 min`, answer any 2xx
  within 10 s (setting `webhook_timeout_seconds`) and **dedupe on `X-Owletly-Event-Id`** (retries and replays reuse it).

```js
// Node 20+ / edge (also exported by @owletly/sdk as verifyWebhookSignature)
import { createHmac, timingSafeEqual } from 'node:crypto'
function verify(secret, header, rawBody, toleranceS = 300) {
  const parts = header.split(','), t = parts.find(p => p.startsWith('t='))?.slice(2)
  if (!t || Math.abs(Date.now() / 1000 - Number(t)) > toleranceS) return false
  const want = Buffer.from(createHmac('sha256', secret).update(`${t}.${rawBody}`).digest('hex'))
  return parts.filter(p => p.startsWith('v1=')).some(p => { const got = Buffer.from(p.slice(3)); return got.length === want.length && timingSafeEqual(got, want) })
}
```

```python
import hashlib, hmac, time
def verify(secret: str, header: str, raw_body: bytes, tolerance: int = 300) -> bool:
    parts = [p.split("=", 1) for p in header.split(",") if "=" in p]
    t = next((v for k, v in parts if k == "t"), "")
    if not t.isdigit() or abs(time.time() - int(t)) > tolerance:
        return False
    want = hmac.new(secret.encode(), t.encode() + b"." + raw_body, hashlib.sha256).hexdigest()
    return any(hmac.compare_digest(v, want) for k, v in parts if k == "v1")
```

Go: `connect.VerifyWebhookSignature(secret, header, body, 5*time.Minute, time.Now())`.

### 3.3 Delivery, retries, auto-disable

* The fan-out (`connect__webhooks_out` subscription) creates one delivery per active endpoint subscribed to the
  event's type, **idempotent per (endpoint, event)**, and a SKIP LOCKED job `connect.deliver_webhook`.
* A failed attempt (non-2xx, timeout, network, refused address) is retried after `base·2^(n−1)` capped at `max`, plus
  a deterministic jitter ≤ 10 % (defaults 30 s … 6 h, 12 attempts ≈ 1 day); then the delivery is `failed` (replayable).
  `connect.open_platform_sweep` (every minute) re-queues overdue pending deliveries and prunes the log.
* **Auto-disable:** when an endpoint has failed `webhook_disable_after_failures` times in a row (default 15) **and**
  has been failing for `webhook_disable_after_hours` (default 72; 0 = the count alone), it is disabled
  (`disabled_reason: failures`), its pending deliveries are cancelled, **the owner is told** (`notice` on the
  endpoint for the console banner, event `connect.webhook_endpoint.disabled`, audit entry). Enabling it again resets
  the counters; failed and cancelled deliveries can be replayed.
* Flag `connect.open_platform.webhooks` off: no new deliveries; pending ones wait. The connect kill switch pauses
  everything (nothing is lost).

### 3.4 Event catalog and payload minimisation

Only events that exist in [event-catalog.md](event-catalog.md) are subscribable, and each has an explicit **field
allowlist** (`webhook_out_catalog.go`, `GET /webhook-events` lists them): ids, statuses, amounts, timestamps,
courier/tracking. Never delivered: customer names, phones, e-mails, addresses, `phone_hmac`, the order `snapshot`,
staff or customer free text (`reason`, `detail`), unit costs. A field added to a domain event is not delivered until
it is added to the allowlist. Events of the "Try the agent" sandbox (`sandbox: true`) are never delivered.

| Group | Types |
|---|---|
| orders | `sales.order.created`, `.pending_verification`, `.ready_for_dispatch`, `.dispatched`, `.delivered`, `.refused`, `.returned`, `.cancelled`, `.amended`, `.tracking_attached` — order id, number, status (from / to), channel, contact id, money (`*_minor`, currency), payment method, courier, tracking id, timestamps; lines: line id, product / variant id, sku, qty, unit price, discount, tax, line total |
| returns | `sales.return.requested`, `.received`, `.refunded` — return id, number, order id / number, state, origin, restock, refund, lines (product, sku, qty, refund) |
| stock | `stock.product.created`, `.updated`, `.archived` (product id, sku, changed fields), `stock.reorder.triggered` (low stock: product, sku, warehouse, on hand, available, reorder point, suggested qty), `stock.move.completed` (move, kind, order, warehouse, lines: product, variant, qty), `stock.purchase_order.received` |
| payments | `payments.payment.captured`, `.failed`, `.refunded` (attempt id, purpose, reference, provider, mode, status, amounts as `{minor, currency}`), `payments.settlement.recorded`, `payments.dispute.opened` |
| connect | `connect.connection.connected`, `.disconnected`, `.errored`, `connect.order.imported`, `connect.listing.paused`, `.resumed`, `.push_failed`, `connect.oversell.detected`, `connect.sync.failed`, `connect.payout.recorded`, `.reversed`, `connect.order.ready_to_ship`, `connect.sourcing.order_updated`, `connect.webhook_endpoint.disabled` |
| inbox | `closer.conversation.started`, `.handed_off` (awaits a person), `.closed` — conversation id, contact id, channel, source, reason / outcome, order id |

## 4. MCP server (`/mcp`)

### 4.1 Protocol

Specification: <https://modelcontextprotocol.io/specification/2026-07-28> (fetched 2026-12-04). Owletly is a
**dual-era** server (versioning §"Backward Compatibility"):

| Era | Versions | What the server does |
|---|---|---|
| modern (pinned) | `2026-07-28` | stateless; every request carries `_meta["io.modelcontextprotocol/protocolVersion"]` and `clientCapabilities`, mirrored in `MCP-Protocol-Version`, `Mcp-Method`, `Mcp-Name` (validated, `-32020 HeaderMismatch`, HTTP 400); `server/discover`, `tools/list`, `tools/call`; results carry `resultType: "complete"` and `_meta["io.modelcontextprotocol/serverInfo"]`; `ttlMs` / `cacheScope: "private"` on discover and tools/list; unknown method 404 `-32601`; other version 400 `-32022 UnsupportedProtocolVersion {supported, requested}` |
| legacy | `2025-11-25`, `2025-06-18`, `2025-03-26` | `initialize` (echoes a supported version, else `2025-11-25`), `notifications/initialized` (202), `ping`, `tools/list`, `tools/call`; the `MCP-Protocol-Version` header names the version after the handshake (absent = `2025-03-26`); **no session id is minted** (stateless) |

Transport: Streamable HTTP, POST only (GET / DELETE → 405: no standalone SSE stream, no sessions), one JSON-RPC
message per POST (batches → 400), answers `application/json`, body ≤ 1 MiB. A present `Origin` header must be an
allowed console origin (`OWLETLY_CORS_ORIGINS`) or the request is refused 403 (DNS-rebinding guard). API keys and the MCP
server authenticate by bearer token only and never need cookies: credentialed CORS
(`OWLETLY_CORS_CREDENTIAL_ORIGINS`, 2026-12-05) exists only so the console, on its own origin, receives connect's
consent-binding cookie on Start ([connect.md](modules/connect.md) §10); `/mcp` checks `Origin` against
`OWLETLY_CORS_ORIGINS` alone.

Auth: `Authorization: Bearer owletly_sk_…` (an API key) **or `Bearer owletly_at_…`** (an OAuth access token from the
AI-assistant sign-in, §4.4). Every 401 carries the RFC 9728 challenge `WWW-Authenticate: Bearer realm="owletly",
[error="invalid_token",] resource_metadata="<api>/.well-known/oauth-protected-resource/mcp", scope="mcp:read
mcp:write"` and every 403 `insufficient_scope` the same `resource_metadata` with the scope the call needs (step-up).
Errors use Owletly codes outside the JSON-RPC reserved range: `-31001` 401 (`WWW-Authenticate: Bearer`),
`-31003` 403 (no MCP scope, `insufficient_scope` for a write tool with `WWW-Authenticate: Bearer error="insufficient_scope",
scope="mcp:write"`, `mcp_disabled`), `-31029` 429 (`Retry-After`), `-31503` 503 (connect killed).

### 4.2 Tools

Read tools (`mcp:read`): `sales_summary`, `list_orders`, `get_order`, `search_products` (live price, availability and
variants), `list_low_stock`, `list_conversations_awaiting_reply`, `list_connections` (with health), `payout_summary`
(clearing balances + recent payouts), `list_product_listings`.
Write tools (`mcp:write`): `adjust_stock` (reason required), `create_manual_order` (idempotency key required),
`reply_to_conversation` (closer's rules: Meta window, human takeover), `publish_product`, `set_listing_paused`.

* `tools/list` shows only the tools the key's scopes allow (deterministic order); a write tool called with an
  `mcp:read` key is refused 403 before anything runs (and audited).
* Each tool is a curated call into Owletly's **own REST API in process** (`mcp.go` `rest`): the full router with the
  module guard (enablement, kill switches, ops maintenance), `httpx.Require` RBAC with the key's role permissions ∩ its
  creator's, validation, `Idempotency-Key` (`mcp:<tool>:<key>`, scoped to the key) and the module's own audit, with
  the API key as the actor. Business refusals come back as tool results with `isError: true` and the module's code
  (`variant_required`, `outside_messaging_window`, `module_killed`, …) so the model can correct itself.
* Every write call is audited (`connect.mcp.tool_called`: tool, outcome, error code, idempotency key, protocol
  version, request id, actor = the key) — never its inputs, which may hold customer data.
* Data minimisation: no full customer phone (masked `+8801••••••678`) or street address (district only) is returned.
* Rate limit per key: `mcp_rate_per_minute` (default 120). Flag `connect.open_platform.mcp` closes the server per
  workspace. The console lists the tools at `GET /v1/connect/mcp/tools`, which also announces the server's
  **absolute** URL (`endpoint`, 2026-12-05; `endpoint_path` = `/mcp`): `OWLETLY_PUBLIC_API_URL` (the public origin of
  owletly-core's API, e.g. `https://api.owletly.com`; must be https in prod) + `/mcp`; when unset, dev and test announce
  `http://localhost:<port of OWLETLY_HTTP_ADDR>/mcp`; prod refuses to start without it (2026-12-28, EDGE-8 of
  [hosting-topology.md](hosting-topology.md); before, prod fell back to `OWLETLY_PUBLIC_BASE_URL`, the checkout's host,
  whose edge does not proxy `/mcp`). Before, it
  answered the relative `/mcp`, which an assistant outside the browser cannot resolve (and the console's dev proxy does
  not forward).
* **Pre-authentication limit per client address** (2026-12-04): `mcp_ip_rate_per_minute` (global, default 300) is checked
  before the key is resolved: 429 `-31029` with `Retry-After`, so guessing keys or flooding `/mcp` costs no database work.
  It is **global only** (2026-12-05): its schema carries `"x-global-only": true` and the settings store refuses a
  workspace value (422 `settings_invalid`, field code `global_only`); before, a workspace layer could set it although
  the limit runs before any workspace is known.
* **Usage** (2026-12-04): every authenticated request is counted per workspace, key and hour in `connect.mcp_usage`
  (requests, tool calls, errors = JSON-RPC errors and `isError` results, refusals = 403, rate limited = 429; never
  inputs or outputs; kept 30 days) and shown in the ops health (§7).
* `reply_to_conversation` replies as the **key**, which Meta's policy treats as automated: outside the 24-hour window it
  is refused on Messenger and Instagram too (the `HUMAN_AGENT` tag is for a person typing in the inbox), as on WhatsApp.

### 4.3 Connecting an assistant

Create a key: Console → **Developer** (`/developer`) → *Create key* → access "AI assistant: look only" (scope
`mcp:read`) or "AI assistant: look and act" (`mcp:write`), or Console → Developer → *AI assistants (MCP)*
(`/developer/mcp`) → *Create an assistant key* (the page then shows the endpoint and a ready-made client
configuration); or `POST /v1/identity/api-keys {"name":"Claude","scopes":["mcp:write"]}` (role Sales by default; `"roles":["admin"]` to
publish listings; never owner, §2.1). The secret
is shown once; a repeated create with the same `Idempotency-Key` answers 409 `idempotent_secret_not_replayable` instead
of the secret ([security.md §3.6](security.md)), and the console then refreshes the list so the new key can be revoked. Assistant keys are never owner keys (§2.1); Sales covers orders and the inbox. Assistants that support OAuth
connectors (Claude.ai, ChatGPT) need no key at all: they sign in (§4.4).

**Claude Code** (<https://code.claude.com/docs/en/mcp>):

```bash
claude mcp add --transport http owletly https://api.owletly.com/mcp --header "Authorization: Bearer $OWLETLY_API_KEY"
```

or `.mcp.json` (the SDK's `mcpConfig(baseUrl)` produces it):

```json
{"mcpServers": {"owletly": {"type": "http", "url": "https://api.owletly.com/mcp",
  "headers": {"Authorization": "Bearer ${OWLETLY_API_KEY}"}}}}
```

**Claude Desktop** and other stdio-only clients, through the `mcp-remote` bridge (<https://github.com/geelen/mcp-remote>):

```json
{"mcpServers": {"owletly": {"command": "npx",
  "args": ["mcp-remote", "https://api.owletly.com/mcp", "--header", "Authorization:${OWLETLY_AUTH}"],
  "env": {"OWLETLY_AUTH": "Bearer owletly_sk_..."}}}}
```

**Any MCP client** that speaks Streamable HTTP with a custom header (Cursor, ChatGPT developer mode connectors that
allow headers, the official SDKs): URL `https://<api host>/mcp`, header `Authorization: Bearer owletly_sk_…`.

**curl** (modern):

```bash
curl -s https://api.owletly.com/mcp -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -H 'MCP-Protocol-Version: 2026-07-28' -H 'Mcp-Method: tools/call' -H 'Mcp-Name: search_products' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_products","arguments":{"query":"panjabi"},
       "_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}'
```

### 4.4 AI-assistant sign-in: Owletly as an OAuth 2.1 authorization server (NEW-27, P2q; 2026-12-07)

Founders: "build the AI-assistant login before launch" (D-1109). Claude.ai and ChatGPT connectors (and any MCP client
that follows the specification) connect with the URL `https://api.owletly.com/mcp` alone: no pasted key, no bridge.
Specification pinned: **MCP authorization 2026-07-28** (<https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization>,
fetched 2026-12-07), the revision the MCP server speaks. Code: identity `oauth.go`, `oauth_register.go`,
`oauth_authorize.go`, `oauth_token.go`, migration `0005_oauth_and_key_policy.sql`; connect `oauth_resource.go`, `mcp.go`.

```
assistant ──POST /mcp (no token)──▶ 401 WWW-Authenticate: resource_metadata=…/.well-known/oauth-protected-resource/mcp
          ──GET  /.well-known/oauth-protected-resource/mcp──▶ {resource: <api>/mcp, authorization_servers: [<api>]}
          ──GET  /.well-known/oauth-authorization-server──▶ RFC 8414 metadata (S256, iss, registration, CIMD)
          ──POST /oauth/register (RFC 7591)  or  client_id = https URL of its metadata document (CIMD)
browser   ──GET  /oauth/authorize?response_type=code&client_id&redirect_uri&code_challenge&S256&scope&state&resource
          ──302▶ console /oauth/consent?request=<id>  (sign in if needed; the console renders the consent screen)
console   ──GET  /v1/identity/oauth/requests/<id>   ──POST /v1/identity/oauth/requests/<id> {approve, scopes, role}
          ◀── {redirect_to: <redirect_uri>?code=owletly_ac_…&state&iss}   (the console navigates there)
assistant ──POST /oauth/token (code + code_verifier [+ resource])──▶ {access_token owletly_at_…, refresh_token owletly_rt_…}
          ──POST /mcp  Authorization: Bearer owletly_at_…   (refresh: grant_type=refresh_token, rotated; /oauth/revoke)
```

| Endpoint | Notes |
|---|---|
| `GET /.well-known/oauth-authorization-server` | issuer = `OWLETLY_PUBLIC_API_URL` (no path); `code_challenge_methods_supported: ["S256"]`, `authorization_response_iss_parameter_supported: true`, `client_id_metadata_document_supported`, `registration_endpoint` (when `oauth.dynamic_registration`), `scopes_supported: [mcp:read, mcp:write]`, token auth `none` / `client_secret_basic` / `client_secret_post`; CORS `*` |
| `GET /.well-known/oauth-protected-resource[/mcp]` | RFC 9728 (connect): `resource` = `<api>/mcp`, `authorization_servers`, `scopes_supported`, `bearer_methods_supported: [header]` |
| `POST /oauth/register` | RFC 7591: redirect URIs https or http on localhost (1-10), grant types `authorization_code` / `refresh_token`, `token_endpoint_auth_method` (RFC default `client_secret_basic`: a secret `owletly_cs_…` is returned once, stored hashed); 30/min per address and `oauth.registrations_per_ip_per_hour`; audited |
| `GET /oauth/authorize` | unknown client or unregistered redirect URI → an Owletly error page (never a redirect); every other error before consent → the same page (400, no `Location`) with a plain "Return to <host>" link carrying `error`, `state`, `iss`, never an automatic redirect, since anyone can register a client and so choose its redirect URI (RFC 9700 §4.11.2; CodeQL alert 32, 2026-12-28); a blocked client gets the page with no link; PKCE S256 required; `resource` must name the MCP server or the API origin (`invalid_target`); the request is kept 10 minutes and the browser goes to the console |
| `GET / POST /v1/identity/oauth/requests/{id}` | the consent screen's API: a **person** (never an API key) with `identity.api_key.manage` (owner, admin) in the workspace of their session; shows client name, kind, domain (metadata documents), redirect host, a localhost warning, scopes, roles (default Sales to act / Viewer to look, never Owner, never more than the approver has); decided once; approval replaces this person's earlier grant to the same client in the workspace |
| `POST /oauth/token` | `authorization_code` (single-use 60 s code, same client and redirect URI, PKCE, same resource; a reused code revokes what it issued) and `refresh_token` (rotation, optional narrowing `scope`; reuse revokes the family); `Cache-Control: no-store` |
| `POST /oauth/revoke` | RFC 7009; an access token ends at once; a refresh token disconnects the assistant (its grant and every token); unknown tokens answer 200 |

**The grant is an API key without a secret** (`identity.api_keys.oauth_client_id`, `kind: "oauth"`, prefix
`owletly_oauth`): listed under Developer → API keys with the assistant's name, revoked there like any key (its tokens
stop on the next request: token lookups are not cached), narrowed to its approver's current access and stopped with it
(§2.1), audited as the actor of every MCP call. Tokens are opaque (`owletly_at_` 60 min, `owletly_rt_` 30 days),
stored as SHA-256 digests (`identity.oauth_tokens`, `identity.oauth_codes`: forced RLS), valid only for the MCP server
(their `resource`) — `/v1` refuses them. Controls: flag `identity.oauth` (global and per workspace), settings
`identity.oauth.*` (global only), actions `identity.oauth_clients` and `identity.oauth_block_client`, job
`identity.oauth_prune` (hourly). Threats and controls: [security.md §3.8](security.md).

**Console contract (stage 2):** route `/oauth/consent?request=<id>` in `apps/console`; when signed out, sign in first and
come back; render `ConsentRequest` (SDK `identity.getConsentRequest`), post `identity.decideConsent`, then
`window.location.assign(result.redirect_to)`; a 404 `oauth_request_expired` says "start again from your assistant".

**Connecting** (once live): Claude.ai → Settings → Connectors → *Add custom connector* → `https://api.owletly.com/mcp`;
ChatGPT → Settings → Connectors (developer mode) → the same URL. Owletly's sign-in and the consent screen open; the
assistant then lists the tools its scopes allow.

### 4.5 Console confirmation above an amount (NEW-18; 2026-12-07)

`create_manual_order` creates the order as a **draft** first. When its total (delivery included) is above
`open_platform.mcp_confirm_above[<currency>]` (default BDT 1,000,000 = Tk 10,000, USD 10,000 = US$100, AUD 15,000 =
A$150; 0 = every assistant order waits; a currency not listed always waits — **the founders set the amounts**), the
draft stays and a `connect.mcp_confirmations` row (forced RLS) records it; the tool answers `awaiting_owner_confirmation:
true` with the confirmation id and tells the model not to create it again. Below the amount, the assistant's `submit`
confirms it at once (`POST /v1/sales/orders/{id}/confirm` with its own idempotency key), as before.

| Route | Access | |
|---|---|---|
| `GET /v1/connect/mcp/confirmations?status=pending\|approved\|rejected\|expired\|failed\|all` | `sales.read` | newest first, 200 |
| `POST /v1/connect/mcp/confirmations/{id}/approve` | `sales.order.manage`, a **person** (an API key gets 403 `person_required`) | confirms the draft in that person's name; 409 `confirmation_decided`; 422 `confirmation_failed` when the order changed meanwhile (status `failed`) |
| `POST /v1/connect/mcp/confirmations/{id}/reject {reason?}` | same | cancels the draft |

Unanswered requests expire after `open_platform.mcp_confirm_hours` (48): the open-platform sweep cancels the draft
(`connect.due_mcp_confirmations`, SECURITY DEFINER, ids only). Audited: `connect.mcp.confirmation_requested`,
`_approved`, `_rejected`, `_expired`, `_failed`.

**Which tools need it** (reviewed 2026-12-08): of the write tools only `create_manual_order` moves money (an order the
buyer owes); `adjust_stock`, `reply_to_conversation`, `publish_product` and `set_listing_paused` change counts,
listings or a conversation and need no amount confirmation. `TestMCPWriteToolsReviewedForMoneyConfirmation` lists every
write tool with that verdict and fails when a new one is added until someone decides.

## 5. AI listing writer

### 5.1 Flow

1. `POST /v1/connect/listing-drafts/generate {product_ids, connection_ids, languages?: [en, bn], tone?, async?}` (manage) —
   connect loads the product's **facts** (name, Bangla name, description, brand, category, attributes, variant
   options; never prices or stock) and asks owletly-brain `POST /v1/listing/write` for every channel × language; one
   draft per connection × language is stored (`connect.listing_drafts`), earlier unreviewed drafts are superseded.
   **As a job** (2026-12-04): several products, `async: true`, or a brain that writes with an LLM (its `/readyz` names
   one; cached a minute) answer **202 `{data: [], job}`** and the job `connect.generate_listings` writes product by
   product, saving progress after each (`connect.listing_jobs`: total, done, failed, drafts, errors per product; a
   retried job resumes where it stopped; a product that fails is recorded and the others go on; the writer switched
   off while it waits fails the job with `listing_ai_disabled`). Mistakes — unknown products, languages, connections
   — are still answered at once (4xx). One product with the deterministic writer stays synchronous: 201 `{data}`.
   `GET /v1/connect/listing-jobs[?status=]` (the 20 most recent) and `GET /v1/connect/listing-jobs/{id}` (read) show
   the progress (`progress` 0..1); the SDK's `listingJobFinished` says when to stop polling.
2. The owner edits (`PATCH /listing-drafts/{id}` {title, bullets, description, category_hint, **attributes**},
   validated against the channel's limits; an edit goes back to review), approves (`/approve`; one approved draft per
   listing) or rejects (`/reject`). `attributes` (2026-12-05) replaces the draft's per-channel attributes (the
   channel's own names, at most 30, values ≤ 500 characters, "" drops one).
3. `POST /listing-drafts/{id}/publish` runs connect's publish path (`Publish → publishOne`), whose `listingWriter()`
   applies the approved draft: title, description (HTML paragraphs + a bullet list on Shopify / WooCommerce; Daraz
   bullets go to `short_description` unless the owner set one; plain text with "• " lines on Amazon, Meta, Google,
   Whop). The owner's channel category and attributes are never overwritten; the draft's attributes fill only the
   attributes the listing's channel details leave empty (2026-12-05). Later re-publishes of that listing
   (price change, product edit, `publish_product`) keep the approved copy; with nothing approved the product's own
   title and description are published, as before.
4. Drafts show `stale: true` when the product's facts changed since they were written.

Flag `connect.listing_ai` off: no drafts are generated and publishing ignores drafts. Settings: `listing_ai.max_products`
(10), `listing_ai.max_connections` (8).

### 5.2 Channel limits

| Channel | Title | Bullets × chars | Description | Source |
|---|---|---|---|---|
| Shopify | 255 | 5 × 200 (in `descriptionHtml`) | 5000 (HTML) | Shopify product title limit (255 characters) |
| WooCommerce | 200 | 6 × 200 | 5000 (HTML) | WooCommerce REST has no hard limit: Owletly default |
| Daraz | 150 | 6 × 150 (`short_description`) | 3000 (HTML) | Daraz seller guidance (name ≤ 150); confirm in the console during gate F-4 |
| Amazon | 200 | 5 × 200 | 2000 | [Product title requirements](https://sellercentral.amazon.com/gp/help/external/GYTR6SYGFA5E3EQC) (≤ 200, no `! $ ? _ { } ^ ¬ ¦`, effective 2025-01-21); [detail page rules](https://sellercentral.amazon.com/help/hub/reference/external/G202024200) |
| Meta catalog | 200 | 5 × 150 | 5000 (Meta allows 9999, plain text) | [Catalog fields](https://developers.facebook.com/docs/commerce-platform/catalog/fields/) |
| Google Merchant | 150 | 6 × 150 | 5000 | [Product data specification](https://support.google.com/merchants/answer/7052112) (title 150, description 5000, highlight 150; no promotional text, no all caps, no prices) |
| Whop | 100 | 5 × 150 | 3000 | no documented limit: Owletly default |

### 5.3 Facts-only guardrail

* Without an LLM (no `ANTHROPIC_API_KEY`) the brain's deterministic writer arranges the facts (brand + name + colour /
  material / size in the title, one bullet per attribute and per variant option, the description stripped of HTML)
  — nothing is invented. Bangla drafts use Bangla labels and the product's Bangla name; facts are not translated
  (`bn_translation_unavailable`). If owletly-brain is unreachable, owletly-core's own copy of the writer
  (`brain.LocalListings`, provider `core-template`) is used.
* With an LLM every draft is checked (`check_facts`): a number not in the facts, a price / currency / promotional claim
  (৳, Tk, টাকা, price, দাম, discount, sale, free shipping, 100 %…) or a link / e-mail not in the facts rejects that
  draft, which is replaced by the deterministic one (`fallback_reason: guardrail`, the violations logged). Limits are
  re-applied in owletly-core. Platform data serves only that merchant and is never used to train models (D-746).

## 6. Zapier, Make and n8n

All three use the REST API with a scoped key and receive events as webhooks. **Official app scaffolds** (founders'
NEW-27 "publish official apps", P2r, 2026-12-07) are in [`integrations/apps/`](../../integrations/apps/README.md): a Zapier
Platform CLI app, a Make custom app (Apps SDK layout) and the n8n community node `n8n-nodes-owletly`, each with REST-hook
triggers that check `X-Owletly-Signature`, idempotent create actions and `node --test` suites (CI). Nothing is submitted;
the README lists each vendor's review requirements and what Lumetrix must provide first.

**Zapier** (REST hooks: [hook trigger](https://docs.zapier.com/platform/build/hook-trigger),
[CLI hook trigger](https://docs.zapier.com/platform/build/cli-hook-trigger)) — an Owletly Zapier app (planned) or a
private one:

```js
// authentication: API key field → header Authorization: Bearer {{bundle.authData.api_key}} (scopes read, write, webhooks:manage)
const performSubscribe = async (z, bundle) => (await z.request({ method: 'POST',
  url: 'https://api.owletly.com/v1/connect/webhook-endpoints',
  body: { url: bundle.targetUrl, event_types: ['sales.order.dispatched'], description: 'Zapier' } })).data
// keep the returned endpoint.id in subscribeData; the secret lets the Zap verify X-Owletly-Signature
const performUnsubscribe = (z, bundle) => z.request({ method: 'DELETE',
  url: `https://api.owletly.com/v1/connect/webhook-endpoints/${bundle.subscribeData.endpoint.id}` })
const perform = (z, bundle) => [bundle.cleanedRequest]              // the envelope; dedupe on its id
const performList = async (z) => (await z.request('https://api.owletly.com/v1/sales/orders?limit=3')).data.data
// actions: POST /v1/sales/orders (Idempotency-Key header), POST /v1/stock/moves, …
```

**Make** ([Webhooks app](https://apps.make.com/gateway)): add *Webhooks → Custom webhook*, copy its URL, then
`POST /v1/connect/webhook-endpoints {"url": "<make url>", "event_types": ["connect.order.imported"]}` with a
`webhooks:manage` key (or the console's Developer page). Enable *Get request headers* to read `X-Owletly-Signature`.
Actions: the *HTTP → Make a request* module with header `Authorization: Bearer owletly_sk_…`.

**n8n** ([Webhook node](https://docs.n8n.io/integrations/builtin/core-nodes/n8n-nodes-base.webhook/),
[HTTP Request credentials](https://docs.n8n.io/integrations/builtin/credentials/httprequest/)): a *Webhook* node (POST,
production URL) registered as above; verify the signature in a *Code* node with the Node snippet of §3.2 on the raw
body; call Owletly with an *HTTP Request* node using a *Header Auth* credential (`Authorization` = `Bearer owletly_sk_…`).

Copy-paste (any tool):

```bash
# a key for automations (secret shown once)
curl -s https://api.owletly.com/v1/identity/api-keys -H "Authorization: Bearer $OWNER_SESSION" -H 'Content-Type: application/json' \
  -d '{"name":"Zapier","roles":["admin"],"scopes":["read","write","webhooks:manage"]}'
# subscribe a hook (secret shown once)
curl -s https://api.owletly.com/v1/connect/webhook-endpoints -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
  -d '{"url":"https://hooks.zapier.com/hooks/catch/123/abc/","event_types":["sales.order.created","stock.reorder.triggered"]}'
# send yourself a test event
curl -s -X POST https://api.owletly.com/v1/connect/webhook-endpoints/$ENDPOINT/test -H "Authorization: Bearer $KEY"
```

## 7. Control plane (connect manifest)

| Kind | Key | |
|---|---|---|
| Flag | `connect.open_platform.webhooks` (on) | off: no new deliveries, pending ones wait |
| Flag | `connect.open_platform.mcp` (on) | off: `/mcp` answers 403 for the workspace |
| Flag | `connect.listing_ai` (on) | off: no drafts; publishing ignores drafts |
| Setting | `open_platform.mcp_confirm_above` {BDT 1000000, USD 10000, AUD 15000} · `mcp_confirm_hours` 48 | assistant orders above the amount wait for a person (§4.5) |
| Routes | `GET /v1/connect/mcp/confirmations`, `POST …/{id}/approve`, `…/{id}/reject` | §4.5 |
| Root routes | `/.well-known/oauth-protected-resource[/mcp]` (connect); `/.well-known/oauth-authorization-server`, `/oauth/register`, `/oauth/authorize`, `/oauth/token`, `/oauth/revoke` (identity) | §4.4 |
| Flag (identity) | `identity.oauth` (on) | AI-assistant sign-in; off globally: no registration or new connection and every assistant token refused; off for a workspace: its assistants refused |
| Setting (identity, global) | `oauth.access_token_minutes` 60 · `refresh_token_days` 30 · `dynamic_registration` true · `client_metadata_documents` true · `consent_url` "" (= the console's origin: `OWLETLY_CONSOLE_URL`, else derived) · `registrations_per_ip_per_hour` 20 | §4.4 |
| Action (identity) | `identity.reissue_full_access_keys {dry_run, tenant_id?}` · `identity.oauth_clients` · `identity.oauth_block_client {client_id, blocked, reason}` | §2.1, §4.4 |
| Job (identity) | `identity.oauth_prune` (hourly) | spent codes, expired / revoked tokens after 7 days, unused dynamic clients after 30 days |
| Setting | `open_platform.webhook_max_attempts` 12 · `webhook_backoff_base_seconds` 30 · `webhook_backoff_max_seconds` 21600 · `webhook_timeout_seconds` 10 | retry policy |
| Setting | `open_platform.webhook_disable_after_failures` 15 · `webhook_disable_after_hours` 72 | auto-disable threshold |
| Setting | `open_platform.webhook_max_endpoints` 20 · `delivery_retention_days` 30 | |
| Setting | `open_platform.mcp_rate_per_minute` 120 · `mcp_max_results` 50 | MCP rate limit, page size |
| Setting | `open_platform.mcp_ip_rate_per_minute` 300 (**global only**: a workspace value is refused) | MCP requests per client address per minute, before authentication |
| Health | `GET /ops/v1/modules/connect` → `open_platform` | per workspace: webhook endpoints (failing, disabled, auto-disabled), deliveries pending / failed 24 h, MCP requests / tool calls / errors / refusals / rate limited over 24 h, last call; the failing and disabled endpoints with their **host only**; totals. Owner-side: never makes the module degraded |
| Setting | `listing_ai.max_products` 10 · `max_connections` 8 | |
| Action | `connect.replay_webhook_delivery {delivery_id}` | tenant |
| Action | `connect.disable_webhook_endpoint {endpoint_id, reason?}` | tenant (`disabled_reason: ops`) |
| Ops read | `GET /ops/v1/tenants/{tid}/api-keys` (2026-12-05; audited with the access reason) | a workspace's API keys from identity (`contracts.APIKeyDirectory`): name, prefix, scopes, roles, created by / at, last used, `expires_at` (null: keys do not expire), revoked — never the secret or its hash. Before, the ops console rebuilt keys from `identity.api_key.*` audit entries |
| Action | `connect.rewrap_secrets` | also re-seals endpoint secrets |
| Jobs | `connect.deliver_webhook`, `connect.open_platform_sweep` (every minute; prunes `mcp_usage` after 30 days), `connect.generate_listings` (listing jobs, 5 attempts, 30 min) | |
| Event | `connect.webhook_endpoint.disabled` | owner notice |

## 8. Data

Follow-ups (2026-12-04): `connect/0006_mcp_usage.sql` (`mcp_usage`: counters per workspace, key and UTC hour; forced
RLS, `TestOpenPlatformHealthAndMCPLimiter`) and `connect/0008_listing_jobs.sql` (`listing_jobs`: forced RLS,
`TestListingDraftJobs`).

Migration `connect/0002_open_platform.sql` (forced RLS on all three; `TestOpenPlatformAuthzAndIsolation`):
`webhook_endpoints` (url, event types, sealed secret + sealed previous secret until `previous_secret_expires_at`,
hint, status, failure counters), `webhook_deliveries` (minimised payload, attempts, last status / latency / error,
attempt log ≤ 20, replay link; unique per (endpoint, event) for fan-out), `listing_drafts` (copy, warnings, provider,
source hash, review status; one approved / published per (connection, product)). SECURITY DEFINER sweeps (ids only):
`due_webhook_deliveries`, `webhook_delivery_tenants`, `webhook_secrets_to_rewrap`. Identity `0002_api_key_scopes.sql`:
`api_keys.scopes` (CHECK: known values).

Added 2026-12-07: identity `0005_oauth_and_key_policy.sql` (`oauth_clients` global like users; `oauth_codes` and
`oauth_tokens` forced RLS; `api_keys.oauth_client_id`) and connect `0041_mcp_confirmations.sql` (`mcp_confirmations`,
forced RLS, `due_mcp_confirmations`).

## 9. Testing

Go: `TestOpenPlatformWebhooks` (signing, delivery, backoff, auto-disable + notice + event, enable, replay, rotation
with two signatures, test delivery, ops actions, flag), `TestOpenPlatformAuthzAndIsolation` (scope / role matrix, RLS
and FORCE on the three tables, tenant B), `TestMCPServer` (a real JSON-RPC client over HTTP: modern + legacy eras,
header and version validation, scopes, every read tool, write tools, idempotent retry, PII masking, audit, kill
switch, flag, rate limit), `TestMCPInboxTools` (closer's window rules), `TestMCPWithOpsDecoratedAuthenticator`,
`TestListingAIDrafts`, **2026-12-07:** identity `TestAPIKeyPolicyNEW18`, `TestAPIKeyFollowsItsCreatorOnREST`,
`TestAccessAllowlist` (keys stop with their creator), `TestOAuthAuthorizationServer`, `TestOAuthFollowsTheApproverAndTheSwitches`,
`TestOAuthClientMetadataDocument`, `TestOAuthTablesAreIsolated`; connect `TestMCPWithOAuth`, `TestMCPConfirmationAboveAmount`;
SDK `identity.test.ts`, `developer.test.ts`; `node --test 'integrations/apps/*/test/*.test.*'`; unit tests (`open_platform_unit_test.go`: signature, backoff, projection, catalog vs
event-catalog.md, tool definitions, limits, manifest); identity `TestAPIKeyScopesAreEnforced`, `TestAPIKeyCreatorRBAC`,
`TestAPIKeyCannotMintBroaderKey`, `TestAPIKeySecretIsNotKeptForReplay`; connect `TestWebhookSecretIsNotKeptForReplay`,
`TestStagingKeepsTheWebhookSSRFGuard`; httpx `TestIdempotencyNeverStoresSecrets`;
brain client `listing_test.go`; brain `tests/test_listing.py`; SDK `developer.test.ts`; e2e `TestOpenPlatform`.
Follow-ups (2026-12-04): `TestOpenPlatformHealthAndMCPLimiter` (usage counters, endpoint problems by host, RLS, the
per-address limit before authentication), `TestListingDraftJobs` and `TestGenerateAsJobDecision` (sync vs job,
resume, isolation, the flag), brain client `TestListingLLMProbe`, `TestMCPInboxTools` (an assistant's Messenger reply
outside 24 h is refused); the e2e `TestOpenPlatform` accepts a job when the brain has an LLM and runs a two-product job.

## 10. Known limitations

* OAuth for `/mcp` is built (§4.4) but its consent screen is the console's (stage 2): until it ships, assistants that
  only support OAuth connectors cannot finish the sign-in. No pre-registered clients and no domain trust policy for
  metadata documents yet; no per-tool consent (scopes are read / act, narrowed by the role).
* No `subscriptions/listen`, resources or prompts; tool results are not streamed (SSE not used).
* Webhook endpoints are per workspace, not per key; Zapier unsubscribes by endpoint id.
* The console's Developer area (`/developer`: keys, `/developer/webhooks` endpoints and their delivery log,
  `/developer/mcp`) is built on the SDK module (D-880). Listing drafts have no list of their own there: they are
  generated, reviewed and published from the product editor's Channels tab and the Publish dialog of a connection.
* The Daraz limits are from seller guidance, not an API document; the Whop and WooCommerce limits are Owletly defaults.
* Without an LLM, Bangla drafts keep the facts in their original language.
