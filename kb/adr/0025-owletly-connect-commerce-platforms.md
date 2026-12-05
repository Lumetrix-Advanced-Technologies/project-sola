---
status: "accepted"
date: 2026-12-04
accepted: 2026-12-04
decision-makers: ["Founders", "Platform architect"]
consulted: ["Backend lead", "Frontend lead", "AI lead", "Payments lead", "Security reviewer", "Ops lead"]
informed: ["All engineers", "Product", "Support"]
tags: [integrations, connectors, marketplaces, meta, shopify, amazon, daraz, whop, mcp, one-person-business]
---

# ADR-0025: owletly connect — one cockpit over every platform a small business sells on

## Context and Problem Statement

The founders want owletly to integrate with "any business platform — Shopify, Amazon, Whop, Alibaba, the Meta ecosystem
and anything else" so that a small business owner works as a "supercharged one-person army" (2026-12-04, D-739). They
also asked whether a seller can connect their Facebook Page and run Meta chats from owletly.

What exists today: owlKEEPER's inbox (`closer`) already runs Messenger, Instagram Direct and the WhatsApp Cloud API: one
inbox, the AI agent with human takeover, comment → private reply, and broadcasts inside Meta's rules (ADR-0013). But a
seller connects by pasting a page token into settings. No connection exists to any store or marketplace.

Facts that shape the design (checked 2026-12-04):

* **Meta**: checkout inside Facebook and Instagram Shops ended on 2025-09-04, and Graph API v26.0 blocks the Commerce
  Order Management endpoints. Shops now send buyers to the seller's own website. Catalogs, Conversions API and
  messaging remain. Apps need App Review (Advanced Access) and Business Verification. WhatsApp onboarding for
  customers' numbers goes through **Embedded Signup** as a Tech Provider (v2 retires 2026-10-15; use v4). An app uses
  either Instagram Login or Facebook Login, not both.
* **Shopify**: App Store apps must charge through Shopify App Pricing or the Billing API (off-platform billing is not
  allowed in the App Store). Developers keep 100 % of the first USD 1 M lifetime app revenue, then 85 %. Since 2026-02-27
  the API terms forbid training AI on merchant or customer data without written consent. New apps use the GraphQL
  Admin API, and the mandatory compliance webhooks are required.
* **Amazon SP-API**: Amazon planned developer fees for 2026 and **cancelled them in May 2026**. Public apps need
  Solution Provider Portal registration; buyer PII needs restricted roles and a data-protection review.
* **Daraz** (Bangladesh's largest marketplace, Alibaba group): the Daraz Open Platform (Lazada-style, HMAC-SHA256
  signed, seller OAuth) covers products, orders, shipment and finance.
* **Whop**: REST API with OAuth 2.1 + PKCE, apps, webhooks (payments, memberships). It is the platform for digital
  products and memberships.
* **Alibaba**: Alibaba.com (B2B) has no general open seller/buyer API for this use. The workable sourcing integration is
  the **AliExpress Open Platform** dropshipping APIs (product import, order placement, tracking).
* **Google**: the Content API for Shopping sunset on 2026-08-18; the **Merchant API** replaces it.
* **TikTok Shop** is not available to Bangladeshi sellers; it is a later market.

## Decision Drivers

* One cockpit: catalog, stock, orders, messages, money and ads from every channel in one place, with AI doing the
  repetitive work.
* owletly is the owner's manager layer and never takes buyer money (D-587). Platform-collected money is recorded, not held.
* Official APIs only (extends ADR-0013 to every platform). No scraping and no automated seller-centre sessions.
* Simulator first (ADR-0012): every connector runs end to end offline. Live mode is gated per platform.
* Operable (ADR-0014): every connector, connection and sync is visible and switchable from owletly ops.
* Adding a platform must be cheap: an adapter file, a simulator profile and contract tests.

## Considered Options

1. **A connector platform in core** (`connect` module + `commerce` integration kind), with owletly as system of record
   for catalog and stock (chosen).
2. Embed an iPaaS (Zapier, Make, n8n) and build no connectors.
3. Point-to-point integrations inside each module (stock talks to Shopify, sales talks to Daraz, …).

Option 2 cannot hold stock consistent across channels, cannot reconcile payouts, and puts merchant tokens in a third
party. We still support iPaaS tools through the open platform. Option 3 duplicates OAuth, rate limiting, webhooks and
mapping in every module.

## Decision Outcome

Chosen option: **1**.

### 1. Shape

* **Integration kind `commerce`** (`internal/integrations/commerce`): one `Provider` interface with declared
  **capabilities**: `catalog.read`, `catalog.write`, `inventory.write`, `inventory.read`, `orders.read`,
  `fulfillment.write`, `payouts.read`, `customers.read`, `messages` and `sourcing`. It also defines normalised types
  (Listing, Variant, InventoryLevel, ExternalOrder, Fulfillment, PayoutLine, SourcingOffer), an OAuth 2.0 / 2.1 (PKCE)
  helper, per-platform webhook verification, cursors and rate-limit hints. A **simulator** plays any platform profile with
  deterministic data and signed webhooks. Live adapters are added as files that call `commerce.Register` (ADR-0012).
* **Module `connect`** (owletly parent family; shown as "owletly connect" → *Apps & channels*). It owns connections
  (tenant ↔ platform account), sealed credentials, listing links (owletly product/variant ↔ external ids), sync cursors,
  a webhook inbox, sync runs and the outbound open platform (§6). It talks to `stock`, `sales`, `crm`, `books` and `closer`
  only through `contracts` (contract §2).
* **Vault** (`internal/platform/vault`): AES-256-GCM envelope encryption for every third-party token and secret
  (`OWLETLY_VAULT_KEY`, key ids for rotation). Tokens are never returned to any client, logged or included in events.

### 2. Who leads what

| Data | Leader | Rule |
|---|---|---|
| Catalog (title, description, images, price) | owletly by default; per connection `catalog_source: owletly \| channel` | Push on change; a pull imports and links (match by SKU, then barcode, then a proposed match the owner confirms) |
| Stock | **always owletly** (`stock` is the single pool) | Push `available − buffer` (capped by `max_qty`) to every linked listing, debounced. A channel order reserves stock on import |
| Orders | the channel | Imported idempotently into `sales` (channel `marketplace`, `source = {connection_id, platform, external_order_id}`). Status changes flow in. Cancellations release stock |
| Fulfillment | owletly | Courier booking (Pathao, Steadfast, RedX) or the channel's own logistics; tracking is pushed back |
| Money | the channel | Payouts and settlement lines go into `books` (gross, platform fees, shipping, refunds, net payout) through a clearing account per connection. Payment marked `platform_collected`; owletly never holds it (D-587) |
| Customers | the channel | Into `crm` with source and consent flags; PII minimised. Amazon buyer PII only with a granted restricted role |
| Messages | the channel | Meta channels in `closer` today; marketplace buyer messaging only where an official API exists |

Oversell guard: if a push fails or an import finds negative availability, the listing is paused on every channel
(setting `auto_pause_on_oversell`, default on) and the owner is alerted.

### 3. Connectors in this build

| Platform | Capabilities | Auth | Live gate (founders / team) |
|---|---|---|---|
| Shopify | catalog ⇄, inventory →, orders ←, fulfillment →, payouts ← (Shopify Payments), customers ← | OAuth (offline token), GraphQL Admin API, HMAC webhooks + compliance webhooks | Partner account, app review, App Store billing model (F-1), protected-customer-data request |
| WooCommerce | catalog ⇄, inventory →, orders ←, fulfillment → | `/wc-auth/v1/authorize` key grant, REST v3, HMAC webhooks | none (HTTPS shop) |
| Daraz (BD, PK, LK, NP) | catalog ⇄, inventory →, orders ←, fulfillment → (ready-to-ship), payouts ← | Open Platform seller OAuth, HMAC-SHA256 signing | Open Platform ISV app approval (F-4) |
| Amazon | listings ⇄, inventory → (merchant-fulfilled), orders ←, fulfillment → (confirm shipment), settlements ←, FBA stock ← | Login with Amazon website authorization, SP-API | Solution Provider Portal registration; PII roles optional (F-3) |
| Whop | products/plans ⇄, payments + memberships ← (digital orders), payouts ← | OAuth 2.1 + PKCE, webhooks | Whop app approval if listed (F-6) |
| Meta | Page, Instagram and WhatsApp **connect flows** for `closer` (Facebook Login for Business; WhatsApp Embedded Signup v4); catalog → (offsite checkout to the shop's owletly checkout link); Conversions API events → | Facebook Login for Business config, Embedded Signup | App Review (Advanced Access), Business Verification, Tech Provider (F-2) |
| Google | Merchant Center products → and local inventory → | Google OAuth, Merchant API | OAuth app verification (F-5) |
| AliExpress | sourcing: import a supplier product as a draft, place the dropship order →, tracking ← | Open Platform app + seller authorization | Open Platform app approval |
| Anything else | CSV / Google-Sheets import-export, inbound webhook with field mapping, outbound webhooks, REST API, MCP | owletly API keys with scopes | — |

Alibaba.com B2B sourcing and TikTok Shop are recorded as **later**: no suitable API for the first, and the market is
unavailable for the second.

### 4. Meta: connect your Page and run every chat from owletly

The seller clicks **Connect Facebook & Instagram** and signs in with Facebook Login for Business (configuration with
`pages_show_list`, `pages_manage_metadata`, `pages_messaging`, `pages_read_engagement`, `instagram_basic`,
`instagram_manage_messages`, `instagram_manage_comments`, `business_management`, `catalog_management`; exact set per App
Review). They pick Pages and Instagram accounts. owletly stores the page tokens sealed, subscribes the webhooks
(`/{page-id}/subscribed_apps`) and fills `closer`'s channel accounts. WhatsApp uses Embedded Signup v4: the shop's own
WABA and number, registered within 14 days, with billing on the shop's WhatsApp account. Meta's rules stay enforced in
code: the 24-hour window, the HUMAN_AGENT tag (7 days), one private reply per comment within 7 days, and templates
outside the window (closer settings). Pasting tokens remains as a developer fallback.

### 5. AI that makes one person enough

* **Listing writer** (brain): one product → channel-specific title, bullets and description within each channel's
  limits, in English and Bangla, reviewed by the owner before publishing.
* **Cross-channel answers**: owlKEEPER's agent quotes live stock and price from owletly whatever channel the buyer used.
* **Autopilot rules**: owner-set triggers and actions (e.g. "when stock < 5, raise the Daraz buffer", "when a Shopify
  order is paid, book Pathao"). These are planned on top of connect events; not in this build.
* Platform data is used only to serve that merchant at inference time and **never to train models** (Shopify API terms
  2026-02-27, Amazon data-protection policy).

### 6. owletly as a platform: the open side

* **Outbound webhooks**: the owner subscribes an HTTPS endpoint to event types. Deliveries are signed
  (`X-Owletly-Signature`, timestamped HMAC-SHA256), retried with backoff, replayable from the console, and auto-disabled
  after sustained failure.
* **MCP server** at `/mcp` (Streamable HTTP), authenticated with an owletly API key. Read tools (orders, stock, contacts,
  sales summary, listings) need scope `mcp:read`. Write tools (create order, adjust stock, reply in inbox, publish a
  listing) need `mcp:write`, are audited, and respect every module's rules and kill switches. The owner's own AI
  assistant (Claude, ChatGPT and others) can then run the shop through owletly. Zapier, Make and n8n use the REST API with
  the same keys and webhooks.

### 7. Control plane (manifest)

* Flags `connect.<platform>.enabled` (on in simulator mode; off in live mode until that platform's gate is cleared and
  an operator switches it on). Kill switches per platform and per connection pause sync without losing cursors.
* Settings: poll intervals, inventory debounce, default buffer, `auto_pause_on_oversell`, max push rate, webhook
  replay window and outbound retry policy.
* Actions: resync a connection, replay a webhook, rebuild the inventory push, disconnect (revokes the platform token
  where the API allows, deletes sealed credentials and buyer PII that came only from that channel; orders and books
  entries stay).
* Health per connection (last success, lag, error rate, rate-limit state) on the ops tenant page and the connector panel.

### Consequences

* Good: one stock pool kills overselling across channels. Every order and payout lands in books. Adding a platform is
  an adapter plus a simulator profile.
* Good: the Meta question gets a real answer: one-click connect instead of pasted tokens.
* Bad, accepted: each live platform needs a developer account, an app review or approval, and for Shopify a billing
  decision (F-1 to F-6). Until then connectors run in simulator mode.
* Bad, accepted: the platforms' API versions move (Meta quarterly, Shopify quarterly). Adapters pin a version, and the
  ops panel shows the version in use.

### Confirmation

Contract tests per adapter against recorded request/response shapes (httptest). A simulator-backed e2e scenario
(`TestConnect`) covers: connect two channels, import an order idempotently, push stock to both, pause on oversell, a
payout reaching books, an outbound webhook delivery, an MCP read and write with scopes, and disconnect. RLS isolation
tests cover every new table. Independent security review: token sealing, webhook verification, SSRF guard on
merchant-supplied URLs (WooCommerce), scope checks.


#### As built (2026-12-05)

Status stays **accepted**. Built in simulator mode on the branch `feat/owletly-connect` in five build-and-review runs
(2026-12-04 / 05); nothing is deployed and no adapter has called a real platform (every live gate F-1..F-6 is open).
As built: [`overview.md` §10.11](../architecture/overview.md), [`modules/connect.md`](../architecture/modules/connect.md),
[`open-platform.md`](../architecture/open-platform.md), [`integrations/`](../architecture/integrations/README.md) §1.1,
[`runbooks/connect.md`](../runbooks/connect.md). Where the build refines or departs from the text above:

* **§1 Shape.** As decided: `connect` (suite tier, 17th module, manifest 0.4.0), the `commerce` kind with eight live
  adapters (Shopify, WooCommerce, Daraz, Amazon, Whop, Google Merchant, Meta catalog, AliExpress) and one simulator
  that plays them all, and `platform/vault`, which also seals closer's Meta tokens and WhatsApp PINs, outbound-webhook
  secrets and payments' provider credentials (one platform-wide `connect.rewrap_secrets`).
* **§2 Who leads what.** Refined: **channel-held** listings (Amazon FBA, Daraz FBD) are never pushed; a listing whose
  push the channel refuses is paused **alone** (an oversell still pauses the product everywhere); channel-fulfilled
  orders cannot be dispatched, tracked or marked delivered by the merchant (409 `channel_fulfilled`) — the channel's
  statuses move them; one **history policy** (open orders up to 30 days before connecting). Money: a clearing account
  **per connection** (`1158.<id>`), payouts booked only when paid and reversed / reposted when they change, channel
  fees per order, refunds and **reductions** (partial refunds, cancelled lines) per order, Amazon
  **marketplace-facilitator tax** kept out of the merchant's revenue, Daraz COD owed by the channel, and a clearing view.
  Customers: Amazon buyer PII is requested only with a **30-day retention** sweep in force; Shopify compliance
  webhooks reach disconnected connections too.
* **§3 Connectors.** As in the table; Whop also accepts a pasted account API key; Amazon SQS / EventBridge
  notifications are not built (polling only). Reconnecting **in place** keeps a connection's id, links and history,
  and signing in to the same account after a disconnect **revives** the old connection (no second import).
* **§4 Meta.** Built in **closer** (the owner of Meta messaging), not in `connect/meta.go` + a connect migration:
  `connect` mounts the owner API `/v1/connect/meta/*` on `contracts.MetaChannels`, and owletly's one Meta app comes
  from connect's app credentials (`contracts.MetaApp`). Added: the data deletion callback (with a privacy review of
  the person's Meta catalog connections) and the Conversions API. The messaging window is capped at Meta's 24 hours.
  **Caveat found 2026-12-05:** the one pinned version (v26.0) serves the Graph API (about two-year lifetime) and the
  Marketing API (CAPI, catalog, insights: about 12-13 months); since 2026-12-05 a version table refuses unknown or
  retired versions in the settings and a daily check warns ops 90 / 30 / 7 days before either family's expiry
  ([meta.md §2](../architecture/integrations/meta.md)).
* **§5 AI.** The listing writer is built (owletly-brain `POST /v1/listing/write`, facts-only, English and Bangla,
  synchronous or as a job). Cross-channel answers come from the one stock pool (the agent quotes owletly's own stock
  and price whatever channel the buyer used); `contracts.Connect` (where a product is listed) had no cross-module
  caller and was **removed on 2026-12-05**: the agent's facts-only guardrail sends buyers to owletly's own checkout,
  never to another channel (connect.md §5 Ports). **Autopilot rules are not built** (as planned).
* **§6 Open platform.** Built: API-key scopes `read`, `write`, `webhooks:manage`, `mcp:read`, `mcp:write`; signed, retried, auto-disabled
  outbound webhooks; the MCP server at `/mcp` (Streamable HTTP, per-address limit before authentication). Not built:
  OAuth for `/mcp`.
* **§7 Control plane.** Flags `connect.<platform>.enabled` plus `connect.open_platform.webhooks`,
  `connect.open_platform.mcp` and `connect.listing_ai`; 12 actions (including `dismiss_import`,
  `resolve_privacy_review`, `ensure_webhooks`, `rewrap_secrets`); read-only ops views through `contracts.ConnectOps`,
  every per-workspace read audited.
* **Security review (2026-12-05), beyond the text above.** **Consent binding** of the OAuth and key-grant callbacks
  (a consent link sent to another shop owner cannot land that shop in the sender's workspace; [security.md
  §3.7](../architecture/security.md)); an API key can only create keys narrower than itself; secrets shown once are
  never stored for idempotent replay (`httpx.NoReplay`); the SSRF and simulator-secret exceptions apply only under
  `OWLETLY_ENV` dev / test.
* **Confirmation.** `TestConnect` and `TestOpenPlatform` (E2E, running stack) cover the scenario listed above; per-adapter
  contract tests, RLS isolation tests for every connect table and the review regressions are in
  [`modules/connect.md`](../architecture/modules/connect.md) §12. Verified 2026-12-05: `make test` (uncached), `make e2e`,
  owletly-brain tests and the web workspaces' typecheck, lint, tests and build.

## More Information

Decisions: D-739 to D-746, and the build and review decisions that followed (decision log, from D-747). Founders' questions F-1 to F-6 are in the decision report. Related: ADR-0012 (ports and
simulators), ADR-0013 (official Meta APIs), ADR-0014 (control plane), ADR-0021 (payments, D-587), ADR-0024 (names).

**Note (2026-12-05, minor fixes).** The Meta caveat under *As built* §4 is answered: a version guard now refuses an
unknown or expired Graph or Marketing API version in settings and warns 90, 30 and 7 days before a version in use
expires (job `closer.meta_api_versions`, ops health; [meta.md §2](../architecture/integrations/meta.md)); moving the pin
stays a yearly manual step. The response headers the console's CSP leaves to the host (`frame-ancestors`, COOP, HSTS)
are rendered per host kind from `deploy/web/` ([runbooks/web-hosting.md](../runbooks/web-hosting.md)). The ops
connection drawer lists and dismisses failed imports. The product view of this decision is PRD v2 §5.12
([prd-v2.md](../product/prd-v2.md)), its status [roadmap](../product/roadmap.md) §3.8 and its terms
[glossary](../product/glossary.md) §5.1.
