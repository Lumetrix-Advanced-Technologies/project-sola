# connect — Owletly connect, "Apps & channels" (Owletly platform family)

> Status: Living · Owner: platform team · Created 2026-12-04 · Updated 2026-12-05 (last leftovers: §4 migration 0014 `order_links.channel_remitted_tax_minor`, §5 order links, §8 demo simulator prices restored from linked products; minor fixes: §4 migration 0013, §5 Shopify shop forms, §9 connecting again cancels a pending disconnect erasure, §10 cross-origin consent binding and the WooCommerce development exception, `contracts.Connect` removed; final verification pass: console consent confirmation and channel-fulfilled actions, migration list; reliability, money and security reviews: §2, §4, §5, §8, §10, §12-§14; run 4: in-place reconnect, ops read APIs, channel locations, dismissed imports, failed runs' error text, the Meta catalog privacy review, simulator persistence; run 2: settlement, privacy, sourcing; follow-ups: landing links, coalesced resync, one Meta app, platform-wide rewrap, open-platform health, listing jobs)
> Manifest: `services/core/internal/modules/connect/module.go` · Version: 0.6.0 · Tier: suite · Product `owletly`
> Alpha Phase 2 (2026-12-07, founders' answers D-1068..D-1119, alpha-plan §5 P2g-P2o): §15.
> Decision: [ADR-0025](../../adr/0025-owletly-connect-commerce-platforms.md) (Accepted 2026-12-04), D-739..D-746.
> Related: ADR-0012 (ports and simulators), ADR-0013 (official Meta APIs, extended to every platform by D-743),
> ADR-0014 (control plane), ADR-0021 / D-587 (Owletly never holds buyer money).
> Integration kind: `services/core/internal/integrations/commerce` · Vault: `services/core/internal/platform/vault`
> SDK: `packages/sdk/src/modules/connect.ts` · Runbook: [`runbooks/connect.md`](../../runbooks/connect.md) ·
> Adapters: [`integrations/README.md`](../integrations/README.md) §1.1

## 1. Purpose

One cockpit over every store, marketplace and catalog a small business sells on, so one owner works as a
"supercharged one-person army" (founders, 2026-12-04): catalog, stock, orders and money from Shopify, WooCommerce,
Daraz, Amazon, Whop, the Meta catalog, Google Merchant Center and AliExpress sourcing land in Owletly, and Owletly keeps
every channel's stock right. Official APIs only (D-743): no scraping and no automated seller-centre sessions.

Every platform runs end to end on the **commerce simulator** (default, `OWLETLY_INTEGRATIONS_MODE=simulator`); a live
adapter is one file in the commerce kind (§11) and goes live per platform behind its flag once its gate (F-1..F-6) is
cleared.

## 2. Who leads what (ADR-0025 §2, binding)

| Data | Leader | Rule in code |
|---|---|---|
| Catalog | Owletly by default; per connection `catalog_source: owletly \| channel` | Owletly: `POST …/publish` pushes templates + variants (price from `Catalog.QuotePrice`), with the product's **per-channel listing data** (§5.2: category, attributes, SKU attributes) and, for platforms whose profile has `landing_link` (Meta catalog, Google), the variant's **landing link** `<callback_base_url>/public/v1/connect/l/<slug>?v=<variant>` (follow-up 2026-12-04, `landing.go`: stable and non-expiring per (connection, product); each visit issues that visitor's own checkout link through `contracts.Links.IssueOrderLink`, 48 h, one unit of the variant, and answers 303 — before, one single-use checkout link was published, so after the first buyer's order every later shopper landed on that buyer's order page, and it expired after checkout's 90-day cap; without checkout installed no link is published and the channel reports it); product edits re-publish (debounced 30 s). channel: the catalog pull links listings and, with `create_missing_products`, creates Owletly products. Matching: SKU (exact) → barcode (exact) → a **proposed** title match the owner confirms. The channel's review findings (`Listing.Issues`: Google / Meta disapprovals) are stored on the links |
| Stock | **always Owletly** | `available − buffer`, capped by `max_qty`, never negative, whole units, `0` while paused, pushed to every linked listing (`pushQty`) — **except channel-held listings** (Amazon FBA, Daraz FBD: `channel_held`, never pushed; set from the catalog, from a push result, or by the owner). Debounced after `stock.reservation.*` / `stock.move.completed`, reconciled every `inventory_reconcile_minutes`. A channel order reserves stock on import (no expiry) |
| Orders | the channel | `contracts.Orders.ImportOrder`: idempotent per (connection, external order id), channel prices **and the channel's tax** kept as charged (sales tax lines code `CHANNEL`, the order total equals the channel's; on free or fully discounted items with taxed shipping an exclusive tax sits on the first line at 0 bp and an inclusive one is taken out of the shipping price), channel `marketplace`. Channel-prepaid and channel-fulfilled orders skip COD verification and land in `ready_for_dispatch`; a **merchant-shipped COD** order (e.g. WooCommerce COD) waits in `pending_verification` for shield's COD checks (sales setting `marketplace_cod_verification`, default on). **History policy** (every platform, the simulator included): open orders placed up to 30 days before the connection are imported, orders already closed before it never are (`skip_reason history_closed` / `history_too_old`) |
| Fulfillment | Owletly | a merchant-shipped marketplace order dispatched by Owletly's courier pushes carrier + tracking back. A **channel-fulfilled** order is never booked with a courier (shield refuses, 409 `channel_fulfilled`) and, since 2026-12-05, never handed to a courier by the merchant either (sales refuses `POST /v1/sales/orders/{id}/transition {to: dispatched}` with 409 `channel_fulfilled`; the channel's status sync moves it through the Orders port); the owner marks it packed (`POST /orders/{order_id}/ready-to-ship`) and connect asks the channel to pack it and set it ready to ship (Daraz: pack with TFS + RTS), storing the carrier, tracking and label (package) reference the channel allocated |
| Money | the channel | channel-collected money (`platform_collected`) is recorded, never held. **Daraz COD** (run 4, 2026-12-05): Daraz collects the cash on delivery, so the order is `platform_collected` with `source.marketplace.payment_method = cod`; sales shows nothing due from the buyer to the merchant (`due_minor` 0, never courier COD) and the total owed by Daraz (`channel_due_minor`), paid out through the clearing account — before, the order showed "prepaid" and "to collect" at once (BUG-0704). The money is recorded: sales `RecordPayment` + books `RecordPayment` (method `platform`, Dr the connection's clearing account `1158.<id>` / Cr customer advances → AR). **Channel fees** kept at payment (`ExternalOrder.ChannelFee`: Whop) are booked per order: Dr fees `6330` / Cr clearing. **Payouts** are upserted by external id and booked only when **final (paid)**: Dr bank (net), Dr fees `6330` (minus order fees already booked), Dr shipping `6110`, ± adjustments, Cr clearing (gross minus refunds minus order fees already booked — the refunds were booked per order against the clearing account, never against `2320`); a posted payout that changes is reversed and posted again (`posting_version`), one that fails is reversed; sale lines settle their orders. **Order of arrival does not matter:** a payout that posts before one of its orders imported (a failed import fixed later, or an order first pulled after it) has booked that order's fee line and paid it out, so the late import settles the order from the posted payout and does not book the fee again; order-fee bookings and payout postings serialise on a per-connection lock (`connect:fees:<id>`) and post to books inside that transaction The **clearing view** (§5.3) shows what each channel or gateway still owes, aged; settlements outside a payout are booked by hand (`…/clearing/settle`). **A channel that pays the buyer back before its payout** (an order cancelled / refunded on the channel with `payment_status refunded`): the recorded channel payment is refunded out of the clearing account (books `contracts.PaymentRefunds`: Dr customer advances / Cr clearing, reference `<platform>:<order>:refund`, idempotent) and the order link is settled `refunded` — the clearing account no longer claims it and sales shows nothing paid and nothing to refund (E2E finding, 2026-12-04). Money already paid out comes back as a refund line of a later payout. **A channel that lowers an order after import** (2026-12-05 review, `reductions.go`): items it cancelled while the rest still ships (Daraz) and **partial refunds** (`ExternalOrder.Refunded`: Shopify `totalRefundedSet`, WooCommerce `refunds`, Whop `refunded_amount`) are applied per order — the recorded payment is refunded by the amount (Dr customer advances or the receivable / Cr clearing; what is left re-settles the invoice), and the order is lowered before dispatch (`contracts.MarketplaceOrderReducer`: cancelled lines leave with their stock, the rest becomes discount) or its invoice credited after (`contracts.OrderCredits`); `order_links.reduced_minor` keeps the cumulative amount (§5.3). **Marketplace-facilitator tax** (Amazon US / UK / EU deemed supplier, `ExternalOrder.TaxRemittedByChannel`): imported net of the tax and untaxed (lines `CHANNEL_REMITTED`, `source.marketplace.channel_remitted_tax_minor`), and the payout nets the withheld tax out of the sale |
| Customers | the channel | through sales → crm (`UpsertByPhone`, source channel `marketplace`) only when the channel shares a phone; masked buyers keep a name only. connect itself stores no buyer contact details. Disconnect and the platforms' privacy requests erase the buyers that came only from the channel (§9) |

**Oversell guard.** An import whose stock cannot be reserved is still recorded (the channel sold it) and every listing
of the product is paused on **every** channel (push 0), an `oversell_alerts` row (`source import`) is opened and
`connect.oversell.detected` is published (setting `auto_pause_on_oversell`, default on; a connection may override it).
**A push failure is not an oversell:** a listing whose push the channel refuses for good (`push_failed`) or again and
again (`push_failures_before_guard`, alert source `push`) is paused **alone** (no push), an alert with `link_id` is
opened and `connect.listing.push_failed` is published; the product keeps selling everywhere else. The owner resumes a
listing (`PATCH /links/{id} {"paused": false}`, which also clears its failure count) and resolves the alert.

## 3. Domain model

- **Connection** — tenant ↔ platform account (`platform`, `external_account_id`, unique across Owletly while not
  disconnected), `mode`, `status` active | paused | error | disconnected, `capabilities`, `settings` (§3.1),
  `credential_kind` oauth | api_key, the clearing account code, health counters, poll times, webhook registration
  state (`webhooks_url`, `webhooks_at`, `webhooks_error`). `ops_killed` is the per-connection kill switch.
- **Credentials** — sealed access / refresh tokens and platform extras (vault, purpose `connect:<connection>:<field>`,
  bound to the tenant), token hint, key id, scopes, expiry. Deleted on disconnect or `app.uninstalled`.
- **OAuth state** — SHA-256 of the state, sealed PKCE verifier, redirect URI, return URL, initial settings; single use,
  15 minutes.
- **Listing link** — channel listing / variant ↔ Owletly product (a variant or standalone product; never a template)
  with `buffer_qty`, `max_qty`, `paused`, dirty flag, last push, failures, `channel_held`, `issues`.
- **Channel listing data** — per (connection, product template): channel `category`, `attributes`, per-variant SKU
  `variant_attributes`.
- **Sync cursor** per stream (orders, payouts, catalog) — opaque, from the adapter.
- **Order link** — channel order ↔ sales order, state imported | failed | skipped (`skip_reason`: history_closed,
  history_too_old, or **dismissed** — a failed import the owner or ops gave up on, with who / why / when), payment,
  `payment_method`, tax, channel fee (+ its books entry), collection and settlement, the channel's own shipment.
- **Webhook inbox** — idempotent per platform event id; raw body kept only until processed.
- **Sync run** — kind, trigger, status (succeeded | partial | failed | rate_limited), counts, error, detail. A failed or
  partial run always says why (run 4): `error` "n of m items failed: <code> <message> (<ref>)" and `detail.item_errors`.
- **Privacy review** (run 4) — a connection flagged for an operator (`privacy_review {reason meta_data_deletion, ref}`):
  a Meta data deletion request of the Facebook user who granted a Meta catalog connection (matched by
  `meta_user_hash`, closer's HMAC of that user; never the id).
- **Alert** (oversell / push failure), **payout** + **payout lines** (with its books posting versions).
- **Privacy request** — customer redact | shop redact | customer data request | disconnect erasure; ids only.
- **Sourcing order** — one supplier (dropship) order per offer of an Owletly order; draft → confirmed → placed →
  shipped / delivered (cancelled, failed).

### 3.1 Connection settings (`PATCH /v1/connect/connections/{id}`)

`catalog_source`, `sync` {orders, inventory, catalog, payouts, fulfillment} (only capabilities the platform declares
may be on), `default_buffer`, `auto_pause_on_oversell` (absent = module setting), `warehouse_id`, `location_map`,
`create_missing_products`, `display_name`, **`platform`** (run 2: the platform's own settings, declared in its profile
`settings` and validated against it; `""` removes one), `version` (optimistic locking).

| Platform | `platform` settings (→ `commerce.Config.Settings`; the `region` one → `Config.Region`) |
|---|---|
| Amazon | `region` (na \| eu \| fe), `marketplace_ids` (comma-separated, first = primary) |
| Google Merchant | `feed_label`, `content_language`, `country` (region) |
| AliExpress | `ship_to` (region), `currency` |
| Daraz | `country` (BD \| PK \| LK \| NP, region) |

They may also be passed at `POST /connections` (`settings.platform`) and reach the adapter at the consent callback
(the Authorizer) and on every call (the Provider). Adapters prefer them over what they discovered at connect time.

## 4. Data (schema `connect`)

Migrations `0001_init.sql`, `0002_open_platform.sql` (the open platform, [open-platform.md](../open-platform.md) §8), `0004_settlement_privacy_sourcing.sql` (run 2), `0005_channel_refunds.sql` (2026-12-04: `order_links.settlement` may be `refunded`), the follow-ups of 2026-12-04: `0006_mcp_usage.sql` (open platform, [open-platform.md](../open-platform.md) §7), `0007_landing_links.sql`, `0008_listing_jobs.sql`, and run 4's `0009_reconnect_review_dismiss.sql` (2026-12-05: reconnect state, the Meta catalog privacy review, dismissed imports, app secrets' source variables; no new table). Tenant tables, all with **forced RLS**
(`TestConnectRLSIsolation`, `TestConnectRun2RLSIsolation`; follow-ups: `TestCatalogLandingLinks`, `TestOpenPlatformHealthAndMCPLimiter`, `TestListingDraftJobs`): `connections`, `credentials`, `oauth_states`,
`listing_links`, `sync_cursors`, `order_links`, `webhook_inbox`, `sync_runs`, `oversell_alerts`, `payouts`,
`payout_lines`, `channel_listings`, `privacy_requests`, `sourcing_orders`, `landing_links` (slug, published listing, visits), `mcp_usage`, `listing_jobs`. Global: `app_credentials` (Owletly's app per
platform; secrets and secret extras sealed). Table by table: [data-model.md §4.17](../data-model.md).

SECURITY DEFINER functions (ids and counters only): `route_account`, `route_state`, `due_connections`, `health_rows`, `route_landing` (slug → tenant, connection, product), `landing_due` (published listings without an accepted landing link), and (run 4) `flag_meta_user` (flags the live meta_catalog connections of a Facebook user's hash) and `review_rows` (flagged connections for ops).

Run 5 (2026-12-05 review) `0010_run5_hardening.sql` adds, among the order-link columns of the settlement fixes, the
**consent binding** columns of `oauth_states` (§10, [security.md §3.7](../security.md)): `bind_hash` (digest of the
starting browser's cookie nonce), `sealed_pending` (a grant waiting for that browser or the starter's confirmation,
sealed by the vault), `pending_at`, `pending_account` (what the confirmation shows), `confirm_hash` (digest of the
one-time confirmation token).

`0010` also adds `route_account_any` and `ops_connection_rows` (wired by the 2026-12-05 reliability review). `0011_channel_reductions.sql`
(money review): `order_links.reduced_minor`. **`0012_reliability_policies.sql`** (2026-12-05 reliability review):
`order_links.closed_at` (when the channel order reached delivered / cancelled / returned / refunded; backfilled), the
`sourcing_orders.place_retry_at` column, and the SECURITY DEFINER functions `route_account_all` (every connection of
an account, any workspace, disconnected included: compliance webhooks), `catchup_due` (connections with fulfillments
or sourcing orders to retry now) and `pii_retention_due` (connections whose orders hold buyer data past the
platform's retention). The `0010` order-link columns are now wired: `fulfillment_due_at` / `fulfillment_retry_at` /
`fulfillment_error` (§8 fulfillment catch-up), `pii_redacted_at` (§8 retention), `rts_requested_at` / `rts_error`
(server-side ready-to-ship pending state).

**`0013_erasure_cancel.sql`** (2026-12-05 minor fixes): `privacy_requests.status` may be `cancelled` and
`privacy_requests.cancelled_at` records when a disconnect erasure that had not run was cancelled because the owner
connected the same account again (§9).

**`0014_order_link_remitted_tax.sql`** (2026-12-05 last leftovers): `order_links.channel_remitted_tax_minor` (bigint,
default 0, ≥ 0) — tax the channel charged the buyer and collects and remits itself (Amazon marketplace facilitator), in
the link's `currency`. The order was imported net of it and untaxed, so it is in neither `total_minor` nor `tax_minor`
(the sales order's `source.marketplace.channel_remitted_tax_minor` records the same amount). Filled at import and on a
failed import; 0 for every other order and for links imported before the migration.

**Reserved migration numbers:** `0002_*` open platform, `0003_*` Meta connect (unused: Meta connect lives in closer). connect's next own migration is `0015_*`.

## 5. API (`/v1/connect`, tenant from the credential)

| Route | Permission | |
|---|---|---|
| `GET /platforms` | read | profiles (+ `landing_link`, `api_key_paste`, `fees_at_payment`, `settings` specs) + `enabled`, `available`, `reason`, `live_available`, `connections` |
| `GET /connections[?include_disconnected=true]` | read | with health |
| `POST /connections` `{platform, shop_domain?, display_name?, region?, return_path?, settings?}` | manage | 201 `{authorize_url, expires_at, mode, platform}` and the **consent-binding cookie** (`owletly_connect_<hash>`, HttpOnly, path = the callback, 15 min; SameSite=Lax, or SameSite=None; Secure when the console calls from another site — §10). `shop_domain`: **Shopify** accepts the forms an owner has at hand — the store name (`my-store`), its address (`my-store.myshopify.com`, with or without `https://` or a path) or the admin link (`admin.shopify.com/store/my-store/…`) — and always keeps `<name>.myshopify.com` (lower case); anything else (a custom domain, another host, a port, credentials) is 400 with a sentence naming the accepted forms (BUG-0698, 2026-12-05). **WooCommerce** URLs pass the SSRF guard (https, public address; http / private addresses only in simulator mode with `OWLETLY_ENV` dev / test, BUG-0699). **Any other platform's account id keeps its case** (Whop `biz_…`) |
| `POST /consent/pending` · `/consent/confirm` · `/consent/decline` `{confirm}` | manage | **run 5 (consent.go):** a callback that came back **without** the starting browser's binding cookie created nothing and sent the browser to `?connect=confirm&platform=…&confirm=<token>[&connection=<id> for a reconnect]`. `pending` → `{platform, platform_name, account, display_name, shop_domain, connection_id, reconnect, started_at, expires_at}` (never a credential); `confirm` → `{outcome: connected \| reconnected, connection}`; `decline` → 204. Only the actor that started the request, in its workspace (404 otherwise: RLS), within 15 minutes (409 `consent_expired`); 403 `not_the_starter`; single use |
| `POST /connections/api-key` `{platform, api_key, account_id, display_name?, settings?}` | manage | **run 2**: platforms with `api_key_paste` (Whop): the key is checked (`Account`), sealed, never returned; 201 connection (`credential_kind api_key`); 422 `api_key_not_supported` / `api_key_invalid` / `api_key_account_mismatch`, 409 `account_already_connected` |
| `GET /connections/{id}` | read | detail: `credentials` {token_hint, key_id, scopes, expires_at, refreshable}, `health`, webhook state |
| `PATCH /connections/{id}` | manage | settings (§3.1) |
| `DELETE /connections/{id}` | manage | disconnect (§9) — queues the disconnect erasure |
| `POST /connections/{id}/pause` · `/resume` | manage | |
| `POST /connections/{id}/reconnect` `{return_path?, api_key?}` | manage | **run 4 (reconnect.go):** renew the credentials **in place** — the connection id, listing links, settings, sync cursors, order links and crm contacts stay. OAuth platforms: 201 `{authorize_url, connection_id, reconnect: true, …}`; the consent comes back to the usual callback, which accepts only the **same platform account** (Shopify domains case-insensitively, every other id exactly) and lands on `?connect=reconnected&connection=<id>`; another account → `?connect=error&code=account_mismatch&connection=<id>`, nothing stored. Success replaces the sealed credentials, clears `error` (reconnect_required, app_uninstalled, too_many_failures) back to active (an owner's pause stays), sets `reconnected_at`, publishes `connect.connection.resumed` (reason `reconnected`) when it was in error, audits `connect.connection.reconnected` and queues the catalog / orders pulls. Pasted-key platforms (Whop): `{api_key}` of the same account → 200 the connection (422 `api_key_invalid`, 409 `account_mismatch`). 409 `connection_disconnected` for a disconnected connection: connect the account again through the usual Start — signing in to the **same account** brings that connection back (2026-12-05, `revive.go`: same id, order links, listing links, payouts, clearing account and payment references; new credentials, consent and capabilities; settings chosen at Start over the owner's earlier ones; `connected_at` restarts, cursors kept; audited `connect.connection.connected` with `revived: true`, event `connect.connection.connected` reason `connected again`). Only a predecessor of the same workspace and mode is revived. The simulator's TEST page signs in to the same account by default and offers "a different account" to try the refusal |
| `POST /connections/{id}/sync` `{streams?, full?, retry_failed?}` | manage | 202 `{queued}`. Streams `orders`, `inventory`, `catalog`, `payouts` and (2026-12-05) **`fulfillment`** (every shipment still owed to the channel is sent again now) and **`sourcing`** (confirmed supplier orders not placed yet are placed again now); none = all the connection's capabilities allow |
| `GET /connections/{id}/locations` | read | **run 4 (locations.go):** the channel's stock locations (`commerce.LocationLister`: Shopify `QueryRoot.locations`, active and inactive; the simulator plays a primary warehouse and a pickup point for Shopify only, like live) with `warehouse_id` from the connection's `location_map` and the connection's `default_warehouse_id`; `supported: false` and no rows on platforms without locations; 409 `connection_disconnected`, 503 `connection_killed` / `platform_disabled` |
| `GET /connections/{id}/health` · `/runs` · `/webhooks` · `/links?status=` | read | links carry `channel_held`, `issues`; every one answers 404 for a connection the caller cannot see (`/webhooks` answered an empty 200 before 2026-12-04). 2026-12-05: `/runs?status=running\|succeeded\|partial\|failed\|rate_limited\|skipped` (400 otherwise; with `kind`, `limit`, `cursor`); a failed channel order in `detail.item_errors` is named `"<number> (<external id>)"` with its `order_link_id` (webhook runs too); `health` carries **exact** counts `failed_imports` (not dismissed), `fulfillments_due` / `fulfillment_errors` (shipments owed to the channel) and `rts_pending` |
| `POST /connections/{id}/publish` `{product_ids}` | manage | 1–50 products |
| `GET · PUT /connections/{id}/listings/{product_id}` `{category, attributes, variant_attributes}` | read · manage | **run 2**: per-channel listing data (stored on the template; keys are the channel's own names) |
| `POST /connections/{id}/clearing/settle` `{external_order_ids, fees_minor?, reference, settled_at?}` | manage | **run 2**: book a settlement outside a payout (Dr bank + fees / Cr clearing); 422 `nothing_to_settle` |
| `POST /connections/{id}/simulate` | manage | simulator only: `order` (+ `phone`, `name`, `placed_days_ago`, `status`, `tax_minor`, `tax_remitted_by_channel`, `channel_fee_minor`, `fulfilled_by_channel`), `status`, **`refund`** `{external_order_id, amount_minor}` (a partial refund on the channel; refunds add up, the last one makes it `refunded`), **`cancel_line`** `{external_order_id, external_variant_id}` (the channel cancels one line, the rest still ships), `payout` (+ `status` scheduled \| in_transit \| paid: a payout not final yet), **`payout_status`** `{external_payout_id, status}` (the channel moves a payout; no webhook, the payouts poll reads it), **`inventory`** `{external_variant_ids}` (the quantity the channel shows, read only, 1–100 ids), `auto_orders` (2026-12-04: the levers the E2E scenario needs) |
| `PATCH /links/{id}` `{buffer_qty?, max_qty?, paused?, product_id?, unlink?, clear_buffer?, clear_max?, channel_held?}` · `POST /links/{id}/confirm` · `/reject` | manage | |
| `GET /orders?connection_id=&state=&order_id=&limit=&cursor=` | read | order links (tax, fee, settlement, channel shipment, skip reason, dismissal; 2026-12-05: `channel_remitted_tax_minor`, the marketplace-facilitator tax the channel remits itself, outside `total_minor` and `tax_minor` — SDK `OrderLink.channel_remitted_tax_minor`, `channelRemittedTax`), newest first; run 4: `order_id` (a sales order's link), keyset paging `{data, next_cursor}` (`limit` 1–200, default 100; before, the list stopped at 100) |
| `POST /order-links/{id}/dismiss` `{reason}` | manage | **run 4 (dismiss.go):** give up on a **failed** import: state skipped, `skip_reason dismissed`, `dismissed_by` / `dismissed_reason` / `dismissed_at`, audited (`connect.order.import_dismissed`); never imported later (retries and webhooks skip it). Nothing is booked or reversed. 409 `not_failed`, 400 without a reason |
| `POST /orders/{order_id}/ready-to-ship` | manage | **run 2**: channel-fulfilled order packed → channel pack + RTS; 200 order link (202 `{queued: true, order}` when the channel is temporarily unavailable; SDK `ReadyToShipResult`, `isReadyToShipQueued`, `readyToShipLink`); 422 `not_channel_fulfilled`, 404. 2026-12-05: the queued state is **kept on the order link** — `rts_requested_at`, `rts_pending` (true until `rts_at`), `rts_error` (why it waits; after a refusal or exhausted retries `rts_pending` is false and the error stays) — so every later read shows it, not only the browser that asked |
| `GET /payouts?connection_id=` · `GET /payouts/{id}` | read | the detail carries the settlement `lines` |
| `GET /clearing[?connection_id=]` | read | **run 2**: per connection: ledger balance of the clearing account, outstanding (channels whose payouts list their orders (`per_order`): every unsettled collected order, whatever the balance — a negative balance shows as `unexplained_minor`; otherwise FIFO over the unsettled collected orders; each order counts `total − fee − reduced`), buckets 0_7 / 8_14 / 15_30 / 31_60 / 61_plus days, by payment method, oldest days, the outstanding orders |
| `GET /alerts?status=` · `POST /alerts/{id}/resolve` | read / manage | |
| `GET /privacy?connection_id=&status=` · `GET /privacy/{id}/export` | manage | **run 2**: privacy requests; the export package of a customer data request (contains the customer's data: managers only, `Cache-Control: no-store`; downloading completes it) |
| `GET /sourcing/offers?connection_id=&q=` · `POST /sourcing/import?connection_id=` `{offer_id, sku, price_minor, currency?}` | manage | AliExpress-style sourcing → an Owletly product (attributes `supplier_offer`, `source`). The selling price is in the `currency` the owner names, else the **workspace's** (stock's default) — never the connection's currency, which is the one the supplier quotes offers in (AliExpress `currency` setting, USD by default), nor an assumed BDT (BUG-0490, 2026-12-12). A product created from a channel listing (`create_missing_products`) takes the listing's currency, else the connection's, else the workspace's |
| `POST /sourcing/orders` `{connection_id, order_id, lines?}` · `GET /sourcing/orders?order_id=&connection_id=` · `POST /sourcing/orders/{id}/confirm` · `/cancel` | manage / read / manage | **run 2**: drafts per offer (409-free: one active per offer), confirm → placed by a job (Owletly never pays the supplier, D-587), tracking imported onto the Owletly order; cancel only before placing (409 `sourcing_order_placed`) |

**Console (apps/console, D-847, D-880):** `/apps` (Apps & channels home: platforms, connections, the consent return
`?connect=connected|reconnected|error`, and `?connect=confirm&confirm=<token>` — the **ConsentConfirmDialog** shows the
account and the start and expiry times and offers "Yes, connect …" or "No, I did not start this"; an expired, answered,
foreign or other-workspace request is explained with OK only; a viewer sees a notice and nothing is sent), `/apps/channels` (alias of the home, the Meta return path), `/apps/meta` (Meta
one-click connect: Pages, Instagram, WhatsApp, catalog), `/apps/connections/:id` (one connection: overview, listings,
orders, money, sync runs, privacy, settings; disconnected ones read-only), `/developer` (API keys; `/developer/webhooks`,
`/developer/mcp`), the product editor's Channels tab (`?tab=channels`) and the marketplace card on a sales order.

Public (`/public/v1/connect`): `GET|POST /oauth/callback` (GET: the browser; completes at once only with the
starting browser's binding cookie, otherwise parks the grant and asks the starter to confirm — `?connect=confirm`;
POST: WooCommerce's server-to-server key delivery, always parked until the browser's return or the confirmation, a
failure answers 422 with the code so WooCommerce shows it), `GET|POST /simulator/consent` (simulator only), **`GET /l/{slug}?v=<variant id>`** (catalog landing links, 2026-12-04: 303 to a fresh checkout link for one unit of the variant — an unknown or foreign variant gets the product's first; 404 unknown slug, 410 disconnected connection or product gone, 503 checkout unavailable, 429 above 60 requests a minute per address; the pages present the shop by name, `Cache-Control: no-store`, `Referrer-Policy: no-referrer`).
Hooks: `POST /hooks/connect/{platform}` (live) and `POST /hooks/connect/simulator` (simulator mode). The verifier gets
Owletly's app secrets **and the app client id** (`WebhookRequest.ClientID`; Daraz signs app_key + body).

Ports: `contracts.Connect` (`ListConnections`, `ListingsForProduct`) was **removed** on 2026-12-05 (minor fixes): no other module called it. owlKEEPER's agent quotes Owletly's own stock and price whatever channel the buyer writes on (one stock pool) and sends buyers to Owletly's checkout, so "where else is this listed" is not a fact its facts-only guardrail should offer (it would send a chat buyer to a marketplace that charges the shop a commission, and connect keeps the channels' listing ids, not buyer-facing URLs); where a product is listed stays with the owner (Apps & channels, the product editor's Channels tab) and the owner's own assistant (MCP tool `list_product_listings`), both inside connect. A future caller asks for a port shaped to its need. connect provides, since 2026-12-04, **`contracts.MetaApp`** (Owletly's one Meta app: app id, secret and verify token from the server environment `OWLETLY_META_*` through the integrations hub (D-1676), the public `config_id` / `whatsapp_config_id` extras and `api_version` from the `meta_catalog` row of `connect.set_app_extras`, and the public origin; cached 30 s, dropped on `connect.set_app_extras`; closer reads it, [meta.md](../integrations/meta.md) §10);
uses `Orders.ImportOrder / RecordPayment / Transition / AttachTracking / GetOrder`, `OrderRedaction.RedactOrders`,
`ChannelContactErasure.EraseChannelContacts`, `Inventory.AvailableMany / GetReservation`, `Catalog.*`,
`Links.IssueOrderLink`, `Ledger.EnsureAccount / Post / ReverseEntry / BalanceOf`, `Invoicing.RecordPayment`, `PaymentRefunds.RefundRecordedPayment`,
`Workspace.Profile`, and for `connect.rewrap_secrets` the new `contracts.MetaSealedSecrets` (closer) and `contracts.PaymentsSealedSecrets` (payments).

## 6. Events

Published (payloads in `internal/contracts/connect.go`; never tokens or buyer PII; catalog
[event-catalog.md §3.17](../event-catalog.md)): `connect.connection.connected | disconnected | paused | resumed | errored`,
`connect.order.imported`, `connect.listing.linked | paused | resumed | push_failed`, `connect.oversell.detected`,
`connect.sync.failed`, `connect.payout.recorded | reversed`, `connect.privacy.completed`,
`connect.sourcing.order_updated`, `connect.order.ready_to_ship`, and `connect.listing_draft.approved` (a person
approved an AI listing draft: ids and the language only, never its text; the autopilot's rule `publish_approved_draft`
reads it, public beta track C4, [pilot.md](pilot.md) §7).

Consumed: `stock.reservation.created | released | expired`, `stock.move.completed` (→ dirty links, debounced push;
channel-held links never become dirty), `stock.product.updated` (→ re-publish), `sales.order.dispatched`,
`sales.order.tracking_attached` (→ fulfillment push, skipped for channel-fulfilled orders).

## 7. Settings, flags and actions (ops)

Settings: as before (`orders_poll_interval_seconds`, `payouts_poll_interval_minutes`, `inventory_debounce_seconds`,
`inventory_reconcile_minutes`, `default_buffer`, `auto_pause_on_oversell`, `max_push_per_minute`,
`push_failures_before_guard` (now: failures before **that listing** is paused), `webhook_replay_window_seconds`,
`webhook_body_retention_hours`, `run_retention_days`, `failures_before_error`, `token_refresh_skew_minutes`,
`callback_base_url` (operator: the public origin of `/public` **and** `/hooks`; a change re-registers webhooks),
`console_url`, `simulator_auto_order_minutes`, `accounts`). Related sales setting: `marketplace_cod_verification`.
Since 2026-12-28 (hosting-topology EDGE-7) `callback_base_url` and `console_url` left at their development defaults
(`http://localhost:5173`, `…/apps`) resolve on a production server to the deployment's origins: config `APIBaseURL`
(`OWLETLY_PUBLIC_API_URL`) and `ConsoleBaseURL` + `/apps` (`OWLETLY_CONSOLE_URL`; also outside prod once that is set).
An operator's value wins; one left on localhost in production degrades the health (`unreachable_urls`), and so does a
`console_url` on another origin than `OWLETLY_CONSOLE_URL` once that is set (`stale_console_urls`: a value set by hand
before the console moved, [deploy §1.7](../../runbooks/deploy.md#17-public-origins-the-api-the-web-apps-and-cors)).

Flags: `connect.<platform>.enabled` for all eight platforms (on in simulator mode; off in live mode until the gate).

Actions: `connect.resync_connection`, `connect.replay_webhook` (run 4: answers `{webhook, outcome, note}` — the inbox
row's state AFTER the replay: `processed`, `ignored` with its reason (e.g. "the channel no longer has this order",
"connection not syncing", "connection disconnected"), `failed`, `dead`; an order whose import failed is `processed` with the note "order not
imported: <code>: <message>"), **`connect.dismiss_import`** {order_link_id, reason} (run 4), **`connect.resolve_privacy_review`**
{connection_id, decision disconnect | keep, reason} (run 4, dangerous: the operator's one action on a flagged Meta catalog
connection), `connect.rebuild_inventory_push`,
`connect.disconnect_connection` (dangerous), `connect.kill_connection`, `connect.set_app_extras` (global, dangerous;
**since D-1676 (2026-12-22) Owletly's app itself — id and secrets — lives in the server environment as
`OWLETLY_<PLATFORM>_*`, read by `appCreds` through the integrations hub (`applyPlatformApp`, `platformProvider`), and
this action keeps only what is not a credential**: `extra` {name → value} for public extras such as Amazon `version` /
`pii_role`, Meta `config_id` / `whatsapp_config_id`, Google `token_url` (`""` removes one; they merge into the stored
ones) and the `api_version` override; its schema has no `client_id`, `client_secret_env`, `webhook_secret_env` or
`extra_secret_env` (400 `validation_failed`). It replaced `connect.set_app_credentials` on 2026-12-22 (CRED-2), whose
sealing flow read `OWLETLY_CONNECT_*` variables into the row; migration 0053 dropped the `client_id`,
`sealed_client_secret`, `sealed_webhook_secret`, `client_secret_hint`, `sealed_extra` and `secret_envs` columns, so
nothing of the app is in the database), `connect.rewrap_secrets` (global; **since 2026-12-04 the one platform-wide
rewrap**: connect's connection credentials, webhook-endpoint secrets, closer's Meta login / asset tokens and WhatsApp PINs, merchants' payment credentials; the answer lists each module (`modules: [{module, installed, rewrapped, error?}]`) and the action fails if any value cannot be opened, so the old key is kept until it succeeds), **`connect.ensure_webhooks`** {connection_id} (run 2: register the platform's webhooks again).

Global-only settings: `open_platform.mcp_ip_rate_per_minute` carries `"x-global-only": true` in the schema; since run 4
the settings store refuses it on a workspace layer (422 `settings_invalid`, field code `global_only`) and ops' settings
view lists it in `global_only_paths` (SDK `SettingsView.global_only_paths`). A workspace layer still holding a value
stored before is cleared with `null` (2026-12-05: the null itself is not stored, so the workspace keeps the platform-wide
value; a stored null would have hidden it); until then every write of that layer is refused.

Health (`GET /ops/v1/modules/connect`): per connection counters; since 2026-12-04 also `open_platform`: per workspace its webhook endpoints (failing, disabled, auto-disabled), deliveries waiting / failed in 24 h and MCP requests, tool calls, errors, refusals and rate-limited requests over 24 h, plus the failing and disabled endpoints (host only) — owner-side problems, never `degraded` ([open-platform.md](../open-platform.md) §7).

### 7.1 Ops read APIs (run 4, `ops_reads.go` → ops `connect_reads.go`)

connect provides `contracts.ConnectOps`; ops relays it at `/ops/v1` (platform administrators; read-only operators
included) and audits every read of one workspace's data as `ops.tenant_data.viewed` with the operator's access reason
(`?reason=` or `X-Ops-Reason`, de-duplicated per operator, workspace and resource within the window) — exactly like the
other tenant reads. Nothing here returns a token, a secret, a buyer's contact details or the Facebook user behind a
login. Before, the ops console rebuilt most of this from audit entries (D-869) and could not see disconnected
connections (BUG-0701).

| Route | Permission | Answer |
|---|---|---|
| `GET /connect/platforms` | `ops.integration.read` | every profile (pinned `api_version`, `live_gate`, `docs`, capabilities, `rate_limit` notes, scopes, settings specs), `live_adapter` (a live adapter is registered), `app_configured`, `api_version_override`, the platform flag (`key`, `default`, `global`, `effective`), live `connections` and `errors` across workspaces |
| `GET /connect/app-credentials` | `ops.integration.read` | per platform: `configured` (the environment holds the app), `client_id`, `api_version` (the override), `client_secret` / `webhook_secret` `{set, hint ••••last4, source platform_env, env}` (`env` = the `OWLETLY_<PLATFORM>_*` variable, D-1676; nothing is sealed since CRED-2), `extras` (the row's public extras `source: db` and the environment's `application_id` / `verify_token` `source: platform_env`, all masked), `source` platform_env \| none, `env` `{provider, configured, variables, set}` (the environment's section, names only; a half-set section shows which variable is missing), `updated_at` / `updated_by` of the extras row, `meta_app` for Owletly's one Meta app |
| `GET /connect/meta/data-deletions?status=&code=&before=&limit=` | `ops.integration.read` | Meta data deletion requests (closer, `contracts.MetaPrivacy`): code, kind, status, workspace ids, counters, `catalog_flagged`, attempts, last error, and the `catalog_reviews` (connections flagged for that code); `next_before` pages |
| `GET /connect/privacy-reviews?ref=` | `ops.integration.read` | connections waiting for a privacy review across workspaces (ids, platform, status, reason, reference) |
| `GET /tenants/{tid}/connect/connections[?include_disconnected=false]` | `ops.tenant.read` (audited) | the workspace's connections with health — **disconnected ones included by default** |
| `GET /tenants/{tid}/connect/connections/{cid}` | `ops.tenant.read` (audited) | the connection (credentials view: hints only; health; settings; privacy review) and `counts` (order links by state, listing links by status, webhooks by state, open alerts, open privacy requests, runs / failed runs in 24 h) |
| `GET /tenants/{tid}/connect/connections/{cid}/runs?status=&kind=&limit=&cursor=` | `ops.tenant.read` (audited) | sync runs with error text and `detail.item_errors`, keyset-paged |
| `GET /tenants/{tid}/connect/connections/{cid}/webhooks?status=&topic=&limit=&cursor=` | `ops.tenant.read` (audited) | webhook inbox rows (status, topic, object, attempts, error, body retained) with `replayable` / `replay_blocked` (connection_disconnected, pending, privacy_body_gone, uninstall_is_final) |
| `GET /tenants/{tid}/connect/connections/{cid}/dead-letters` | `ops.tenant.read` (audited) | dead webhooks (8 attempts) and this connection's dead `connect.*` jobs, with how to replay each |
| `GET /tenants/{tid}/connect/connections/{cid}/order-links?status=failed\|imported\|skipped\|all&limit=&cursor=` | `ops.tenant.read` (audited, resource `connect.order_links`) | 2026-12-05: the connection's order links, **failed imports by default** (import error, attempts, dismissal, fulfillment and ready-to-ship state; never buyer data), keyset-paged; dismiss one on the owner's request with `connect.dismiss_import` |
| `GET /connect/connections?platform=&status=&limit=` | `ops.integration.read` | 2026-12-05: connections of **every workspace, disconnected ones included**, newest first (`ops_connection_rows`): tenant and connection ids, platform, status, mode, connected / disconnected at, last error code, `ops_killed`, `failed_imports` — no names (the audited workspace read has them); `limit` 1–500 (default 100) |
| `GET /tenants/{tid}/connect/meta` | `ops.tenant.read` (audited) | the workspace's Meta logins (kind, token hint, expiry, status — **no name, a masked id**), assets (token expiry and validity, subscribed fields, subscription and WhatsApp registration state), CAPI counters, app source, and its Meta catalog connections |
| `GET /tenants/{tid}/api-keys` | `ops.tenant.read` (audited) | identity's API keys (`contracts.APIKeyDirectory`): name, prefix, scopes, roles, created by / at, last used, `expires_at` (always null: keys are revoked, never expire), revoked |

## 8. Sync engine (jobs, `sync.go`, `settlement.go`, `jobs.go`)

`connect.tick` (every 30 s, cluster-wide) enqueues `pull_orders`, `pull_payouts`, `push_inventory` (reconcile),
`refresh_token` from `due_connections`, applies `simulator_auto_order_minutes`, prunes, and (run 2) **sweeps webhook
registrations**: an active connection whose `webhooks_url` is not under the current `callback_base_url` (or whose last
registration failed, at most every 10 minutes) gets `connect.ensure_webhooks`. Other jobs: `push_inventory`,
`pull_catalog`, `push_catalog`, `process_webhook` (8 attempts, then `dead`), `push_fulfillment`, `retry_imports`, and
run 2's `ensure_webhooks`, `privacy_request`, `ready_to_ship`, `place_sourcing_order`, `track_sourcing_order`
(re-queues itself every 2 hours until delivered / cancelled, at most 300 checks), and (2026-12-05) `catch_up`
(per connection: due fulfillments / sourcing orders, queued by the tick from `catchup_due`) and `pii_retention` (per
connection: buyer data past its platform's retention, queued by the tick at most every 10 minutes).

**"Sync now" is never dropped** (follow-up 2026-12-04). The owner's `POST /connections/{id}/sync` and the ops actions `connect.resync_connection` / `connect.rebuild_inventory_push` enqueue with the platform queue's new **coalesce** mode (`jobs.Job.Coalesce`, platform migration `0002_job_rerun.sql`): a queued or retrying job of the same stream takes the request and runs now; a **running** one runs **exactly once more** when it ends, however many clicks came in (the latest request's payload wins; a run that fails carries it in its retry). A full resync asked during a run still starts its follow-up from an empty cursor (`connJob.Full` is reset at the start of each run, so the cursor the running pull saves does not undo it). Before, those requests were silently deduplicated into the running or retrying job (`TestResyncWhileRunningQueuesOneFollowUp`, `TestCoalescedRerun`).

**Landing links are swept** (`connect.landing_sweep`, every 15 minutes): listings on landing-link platforms whose landing link the channel has not accepted yet — those published with the old single-use checkout link — are re-published (≤ 50 products per connection per sweep).

**Pushes never lose a change.** A push records what it sent only for links that did not change while it ran (`linkPushed` compares the link's `updated_at` with the one it read): a reservation, release or oversell pause that lands mid-push keeps the link dirty and another push is queued (`pushAgainIfDirty`). Before 2026-12-04 the push cleared the dirty flag with a stale quantity and the channel showed more stock than Owletly had until the reconcile (E2E finding).

Every run passes the gate (active, not killed, capability declared, stream on, not rate limited), records a
`sync_runs` row and the connection's outcome; throttling defers the job without counting a failure;
`ErrUnauthorized` → `error` (`reconnect_required`).

**Token refresh is serialised per connection** (2026-12-05 reliability review). Whop and Shopify's expiring offline
tokens rotate the refresh token on every use, and several jobs of one connection (orders, payouts, a webhook, the
tick's `refresh_token`) can find the token expiring at the same moment. `refresh` takes a transaction-scoped advisory
lock (`connect:refresh:<connection>`) across goroutines and processes, reads the sealed credential again under it and,
when another refresh (or a reconnect) already replaced the grant, uses the stored one instead of spending a refresh
token that no longer works. Only a refusal of the token that is still the stored one marks the connection
`reconnect_required` (before, every loser of the race got `invalid_grant` and a healthy connection stopped syncing).
The simulator rotates refresh tokens per consent chain like Whop (`TestConcurrentTokenRefreshKeepsConnectionHealthy`).

**Shipments owed to a channel are caught up** (2026-12-05 reliability review). When a merchant-shipped marketplace
order is dispatched with tracking (`sales.order.dispatched` / `tracking_attached`), its order link is marked
`fulfillment_due_at` in the same transaction as the `push_fulfillment` job. The push records why it did not happen in
`fulfillment_error` and when it is tried again in `fulfillment_retry_at`: paused / ops-killed connection, platform
switched off or fulfillment sync off → `waiting: …`, again in 5 minutes; a transient channel failure → the error, again
in 10 minutes (the job's own 8 attempts come first); a refusal (unknown order, invalid tracking, credentials) → the
error and no retry until the owner attaches new tracking (marks it due again) or asks "Sync now" with the
`fulfillment` stream. The tick (`catchup_due` → `connect.catch_up` per connection, ≤ 50 links a run) pushes every due
link whose retry time has come; resuming a connection, releasing its ops kill switch, an in-place reconnect and "Sync
now" make them due at once and (since 2026-12-05, minor fixes) **queue the catch-up themselves** — before, a resume
waited for the next tick, up to 30 s (`TestResumeQueuesTheCatchUpAtOnce`). Courier and tracking come from the sales
order. Pushed → `fulfillment_pushed_at`, error and retry cleared; `fulfillment_due_at` stays as the record of when the
shipment became owed (a shipment is owed while `fulfillment_due_at` is set and `fulfillment_pushed_at` is not). Before,
the push was a one-shot job: skipped (done) while paused and dead after ~4 minutes of outage, and the channel never
got the tracking. **Sourcing orders** follow the same rule: a confirmed order that cannot be placed now stays
`confirmed` with its `error` ("waiting: the connection is paused", the supplier's error) and `place_retry_at`; the
tick re-queues `place_sourcing_order` (a refusal still fails it for good) (`TestFulfillmentPushIsCaughtUp`,
`TestSourcingPlacementIsCaughtUp`).

**Marketplace buyer-data retention** (2026-12-05 reliability review; `retention.go`). A platform whose policy limits
how long buyer data may be kept declares it (`commerce.Profile.PIIRetentionDays`; Amazon: **30 days** after the order
is delivered or cancelled, SP-API Data Protection Policy). At most every 10 minutes the tick looks for connections of
such a platform — **disconnected ones included** — with imported orders due (`closed_at` older than the retention, or
placed more than 90 days ago without a final status) and queues `connect.pii_retention` (≤ 500 orders a run, then it
runs once more): the orders' buyer data is erased in sales (`OrderRedaction`), the crm contacts that came only from
those orders are erased (`ChannelContactErasure`; the merchant's own contacts stay), `pii_redacted_at` is set and the
run is audited (`connect.privacy.retention`, counts only). Orders, amounts and books entries stay. **Binding:** the
Amazon adapter asks for buyer PII (`BUYER`, its PII role) only when `Config.PIIRetentionDays` is set within 1..30 —
connect always passes the profile's value, so the role is never used without the retention
(`TestAmazonBuyerDataRetention`, commerce `TestAmazonListOrdersPagesAndMaps`).

**Compliance webhooks reach disconnected connections** (2026-12-05 reliability review). `customers/data_request`,
`customers/redact` and `shop/redact` route through `route_account_all` to **every** connection of the account in every
workspace, disconnected ones included (Owletly's own disconnect uninstalls the Shopify app, and Shopify sends
shop/redact 48 hours later and customers/redact up to months later), and are recorded and acted on as privacy requests
(a shop/redact redacts every order of the shop, including those the disconnect erasure kept because the buyer is also
the merchant's own contact). `app/uninstalled` routes to the account's most recent connection (`route_account_any`), so
it is recorded too. A compliance topic for an account Owletly never connected is still acknowledged 200 and logged
(`TestComplianceWebhooksReachDisconnectedConnections`).

**Simulator state shared by processes** (2026-12-05 reliability review). The CLI (`owletly seed`) and the running
server use one `OWLETLY_SIM_STATE_DIR`. Every simulator operation that touches an account holds the directory's
cross-process lock (`<dir>/.lock`, flock), reads the account again when another process changed its file, and writes
it before releasing the lock; owletly-core and the CLI close the integrations hub on exit, which flushes the rest.
The directory emptied under a running process (alpha graduation, a reset) is a purge (BUG-0997, 2026-12-18): each
operation checks that its lock is still the file at `<dir>/.lock` and locks the new one when it is not, follows (or
starts) the epoch in the directory, and an account whose file is gone starts again from its seeded catalog, its order
and payout counters continuing, instead of the old copy being written back (`TestSimulatorProcessesAfterAPurge`).
Variants published before the accounts were kept on disk (or after the directory was wiped) are restored from
connect's links (listing, title, SKU, price, last pushed quantity) the first time a process builds the connection's
provider (`SimControl.RestoreListings`), instead of coming back as price-0 stubs (commerce
`TestSimulatorProcessesShareState`, `TestSimulatorRestoreListings`). Last leftovers (2026-12-05, BUG-0802: the demo
workspace's simulated Shopify and Daraz orders came in at ৳0 per line): a price-0 variant on a stub listing
(`<account>-L-r…`, title `commerce.SimStubTitle` "Rehydrated listing") counts as a stub when a state file is read even
without the `rehydrated` flag (files written before the flag existed), so it is restored; a restored listing is named
after its **linked Owletly product's** template and each variant gets its label, as Publish does (a listing of several
variants came back named after its first link, "… (L)" on an XL order); a link that a catalog pull re-read from a stub
(price 0 or the stub title) also takes the product's price (`QuotePrice` now, else the base price — what Publish sends)
and the link is repaired with it; restoring into the stub's own listing gives that listing the published title (commerce
`TestSimulatorRestoresStubsSavedWithoutTheFlag`, `TestSimulatorRestoreIntoTheStubListing`; connect
`TestSimulatedOrdersUseTheLinkedProductPrice`, `TestRestoredListingTakesTheTemplateName`).

## 9. Failure modes and runbook (FAQ)

Operator runbook: [`runbooks/connect.md`](../../runbooks/connect.md). Highlights:

- **A channel order did not import.** `GET /orders?state=failed` (`import_error`; the run that tried it says why in
  `GET /connections/{id}/runs`), or `state=skipped` with `skip_reason history_closed | history_too_old` (the history
  policy: closed before the connection — expected) or `dismissed` (given up on: `POST /order-links/{id}/dismiss`).
- **The platform stopped accepting the connection** (`error`, `reconnect_required` / `app_uninstalled`): reconnect it in
  place (`POST /connections/{id}/reconnect`) with the same account; nothing is lost. Signing in to another account is
  refused (`account_mismatch`): that account is a new connection.
- **A listing is paused with `push_failed`.** The channel refuses that listing (removed, wrong id): fix it on the
  channel or relink (`PATCH /links/{id} {"product_id": …}`), then resume and resolve the alert. Other channels are
  unaffected.
- **Stock on an FBA listing looks wrong.** `channel_held` listings are never pushed: the channel's count is the truth.
- **A payout changed / bounced.** Nothing to do: the posting is reversed (and reposted when still paid); `GET
  /payouts/{id}` shows `posting_version` and `reversal_entry_ids`.
- **Money stuck in clearing.** `GET /clearing`: gateway-paid orders (a bKash app on Shopify) sit there until the
  gateway pays out; book that with `POST /connections/{id}/clearing/settle`.
- **Disconnect.** Revokes the token where the platform allows, deletes credentials and stored webhook bodies, disarms
  pushes, and queues the **disconnect erasure**: the crm contacts that came only from this channel are erased (crm
  data-subject erasure; sales anonymises their orders when they finish) and orders without a crm contact are redacted.
  Orders, payouts, books entries and order links stay. **Connecting the same account again** revives this connection
  (§5, `revive.go`): its open orders are recognised, never imported a second time.
- **Connected again within seconds of a disconnect** (2026-12-05 minor fixes). What the owner is promised on
  disconnect: "Owletly erases the buyers who came only from it and records that here" — a promise about a channel the
  owner has *left*. When the owner connects the **same account** again before the erasure job ran, the revive cancels
  the pending disconnect erasure in the same transaction (`cancelDisconnectErasure`: status `cancelled`,
  `cancelled_at`, error "cancelled: the account was connected again before the erasure ran", audit
  `connect.privacy.cancelled`, ids only): the channel shares those buyers again, and erasing them seconds later would
  delete contacts (and their Owletly history) the next pull brings back bare. A job already picked up re-checks the
  connection inside its transaction and cancels instead of erasing. The erasure job runs in **one transaction** that
  locks the connection (`FOR SHARE`) and then the request (`FOR UPDATE`), in the revive's lock order, with the crm and
  sales erasure calls joined to it (2026-12-05 review): a revive that commits while an erasure runs waits for it (the
  erasure stays done), or the erasure waits for the revive and finds the request cancelled — before, a revive landing
  mid-erasure was overwritten with `completed` after the buyers were erased (`TestDisconnectErasureWaitsForAConcurrentRevive`).
  A failed erasure rolls back whole and records its error for the retry. An erasure that **has run** is never undone or
  re-queued: those contacts come back only as new contacts when the channel sends their orders again. The *Privacy*
  tab and `GET /privacy?status=cancelled` show the cancelled request; disconnecting again queues a new erasure.
- **Privacy webhooks** (`customer.redact`, `shop.redact`, `customer.data_request`): recorded as privacy requests and
  acted on (customer / shop redact: the orders' customer data is erased in sales — in-flight orders when they finish —
  and the channel-only contacts in crm; data request: the owner downloads the export package and sends it on).
  Platforms give 30 days (`due_at`). Since 2026-12-05 they reach **disconnected** connections too (and every workspace
  the shop was connected from): a shop/redact after a disconnect redacts every order of the shop (§8).
- **A shipment did not reach the channel.** The order link shows `fulfillment_due_at` with `fulfillment_error` (why)
  and `fulfillment_retry_at` (when it is tried again); `health.fulfillments_due` counts them. Waiting ones go out by
  themselves as soon as the connection runs again (resume / un-kill / reconnect queue the catch-up); a refused one goes out after new tracking, or "Sync now" with the
  `fulfillment` stream (§8).
- **The channel order is shipped and delivered by the channel** (Daraz delivery, FBA): the merchant cannot hand it to a
  courier, add tracking or mark it delivered in sales (409 `channel_fulfilled`); the channel's statuses move it. The
  console's order page offers none of the three (2026-12-05) and says the tracking comes from the channel.

## 10. Security

Tokens, secrets and secret app extras sealed by `platform/vault` and never returned, logged or published. Pasted API
keys are checked against the platform before anything is stored and sealed like tokens (`TestConnectAPIKeyPaste`).
Webhooks verified on the raw body in constant time with a replay window before anything is parsed or stored; the
privacy decoders return ids only (the customer's email / phone never leave the adapter). OAuth: hashed single-use
state, PKCE S256, console-only return paths, and since run 5 **consent binding** (`consent.go`, [security.md
§3.7](../security.md)): a round trip completes at once only in the browser that started it (an HttpOnly, SameSite=Lax
cookie whose nonce digest is on the state); a callback from anywhere else parks the grant sealed and only the starter,
signed in to the starting workspace, can confirm it — so a consent link sent to someone else's shop owner (consent
phishing) never puts that shop in the sender's workspace. WooCommerce keys (server-to-server) always wait for the
first browser return or the confirmation.

**A console on another origin than the API** (2026-12-05 minor fixes; `VITE_OWLETLY_API_URL` on another host or port
than `callback_base_url`). Before, the binding cookie never reached the browser (a cross-origin fetch neither sends
nor stores cookies) and every connection needed the owner's confirmation. Now:

1. The SDK's `startConnect` and `reconnect` (only these) send `credentials: 'include'` when the client's `baseUrl` is
   another origin than the page (`isCrossOrigin`, `bindingCredentials`); every other call stays `same-origin` (the API
   authenticates by bearer token, never by cookie).
2. The API answers **credentialed CORS** (`Access-Control-Allow-Credentials: true`, the exact origin echoed, never
   `*`) to the origins in **`OWLETLY_CORS_CREDENTIAL_ORIGINS`** only (comma separated, exact origins; default the dev
   console `http://localhost:5173`; ops and checkout never get it). They are allowed CORS origins too.
3. The cookie stays **HttpOnly** and scoped to the callback path (no `/v1` request ever carries it), and is
   **`SameSite=None; Secure`** when the Start came from another *site* (`Sec-Fetch-Site: cross-site`, or — for a
   browser without fetch metadata — an `Origin` other than the callback's), when the callback is https; otherwise
   `SameSite=Lax` (same origin behind a proxy, a same-site console such as `app.owletly.com` → `api.owletly.com`, http
   development). The platform's redirect back to the callback is a top-level navigation, which carries either.
4. The callback expires the cookie (single use) with the attributes Start set it with (2026-12-28, hosting-topology
   EDGE-12): `Path` the path of the state's redirect URI, `Secure` when that redirect URI is https, `SameSite=None`
   when Secure (so the deletion matches a cookie a cross-site Start set). Before, it used the request path and
   `r.TLS`, so behind a TLS-terminating load balancer (no `r.TLS`) or a path-rewriting proxy the deletion did not
   match and the browser kept the cookie until its 15 minutes ran out (harmless, the nonce is single use, but untidy).
   `expireBindCookie` (`consent.go`); tests `TestExpireBindCookieKeepsTheSetAttributes`, `TestCrossOriginConsentBinding`.

Limits: a browser that blocks third-party cookies (Safari, Firefox strict, Chrome with third-party cookies off) does
not store a cookie set by a cross-*site* response; the callback then asks the owner to confirm (the safe fallback, as
before). Same-site deployments are first-party and always bind: host the console and the API under one registrable
domain (`app.` / `api.`). A console origin **missing** from `OWLETLY_CORS_CREDENTIAL_ORIGINS` makes the browser refuse
the credentialed preflight (a network error, the request never reaches the API); the SDK then repeats the call once
without cookies (2026-12-05 review), so Start still works and the callback asks the owner to confirm. Test:
`TestCrossOriginConsentBinding` (Go), SDK `client.test.ts` / `connect.test.ts`.

**WooCommerce shop addresses** (BUG-0699, 2026-12-05): an http or private-address shop is accepted only as a
development exception — simulator mode **and** `OWLETLY_ENV` dev / test (`Config.DevExceptions`, the rule of the other
D-831 exceptions); a simulator-mode staging deployment (`OWLETLY_ENV=prod`) refuses them at Start with 422
`unsafe_url` (`TestWooCommerceShopDevExceptionNeedsDevEnv`). Merchant URLs go through `ValidateMerchantURL` + `SafeHTTPClient`;
registered webhook targets must be https (live). Privacy exports are managers-only and `no-store`; their audit rows
carry counts only. Platform data serves the merchant only and is never used to train models (D-746).

## 11. Adding a platform

1. Profile in `integrations/commerce/provider.go` (capabilities, auth, scopes, API version, docs, live gate, rate
   limit; run 2: `landing_link`, `api_key_paste`, `fees_at_payment`, `settings` specs).
2. Adapter file `integrations/commerce/<platform>.go` calling `commerce.Register`; embed `Unsupported`; honour
   `Config.Settings` / `Region`; implement `WebhookRegistrar` when webhooks are registered per shop through the API and
   `PrivacyDecoder` when the platform sends privacy requests; report `Variant.ChannelHeld` /
   `InventoryResult.ChannelHeld`, `Listing.Issues`, `ExternalOrder.Tax` and `ChannelFee` where the platform has them.
3. Contract tests `<platform>_test.go` against official request / response shapes (httptest only).
4. Live gate: register the app, set `OWLETLY_<PLATFORM>_*` in the server's `.env` (D-1676; `connect.set_app_extras`
   only for public `extra`s where needed), register `<callback_base_url>/public/v1/connect/oauth/callback`, switch the
   flag on.

## 12. Testing

`connect`: `TestConnect`, `TestConnectRLSIsolation`, `TestConnectAuthz`, `TestConnectWebhookSecurity`,
`TestConnectCallbackSafety`, `TestConnectKillSwitchesAndPause`, `TestConnectRefreshThrottleAndRevocation`,
`TestConnectCatalogMatching`, `TestConnectAppExtrasAndRewrap` (`TestConnectAppCredentialsAndRewrap` went with the sealing flow, D-1676), `TestConnectSeedDemoIsIdempotent`; run 2:
`TestConnectPayoutLifecycle`, `TestConnectChannelTaxAndFees`, `TestConnectChannelHeldAndFailedPush`,
`TestConnectHistoryPolicy`, `TestConnectPlatformSettingsAndShopIDs`, `TestConnectAPIKeyPaste`,
`TestConnectWebhookRegistration`, `TestConnectReadyToShip`, `TestConnectSourcingOrders`, `TestConnectPrivacyRequests`,
`TestConnectClearingView`, `TestConnectLateImportAfterPayout`, `TestConnectChannelListingsAndIssues`, `TestConnectAppCredentialExtras`,
`TestConnectRun2RLSIsolation`, `TestConnectRun2Authz`; run 4: `TestConnectInPlaceReconnect`, `TestConnectReconnectAPIKey`,
`TestConnectLocations`, `TestConnectOrderLinksDismissAndRunErrors`, `TestConnectMetaCatalogPrivacyReview`,
`TestConnectOpsReadPort`, `TestOpenPlatformIPLimitIsGlobalOnly`, `TestConnectDarazCODImport`; run 5 (security review):
`TestConsentBindingRefusesAnotherBrowser`, `TestConsentBindingDeclineAndExpiry`, `TestConsentBindingReconnect`,
`TestConsentBindingKeyGrantReturn`, `TestWebhookSecretIsNotKeptForReplay`, `TestStagingKeepsTheWebhookSSRFGuard`,
`TestStagingRefusesTheSimulatorMetaSecret`; reliability review (2026-12-05, `reliability_review_integration_test.go`):
`TestComplianceWebhooksReachDisconnectedConnections`, `TestConcurrentTokenRefreshKeepsConnectionHealthy`,
`TestFulfillmentPushIsCaughtUp`, `TestSourcingPlacementIsCaughtUp`, `TestAmazonBuyerDataRetention`,
`TestReadyToShipPendingIsServerSide`, `TestRunsFilterCountsAndWebhookRefs`, `TestOpsOrderLinksAndAllConnections`,
`TestStaleGlobalOnlySettingClearedWithNull` (+ commerce `TestSimulatorProcessesShareState`,
`TestSimulatorRestoreListings`, `TestShopifyTestOrdersAndLongOrders`; closer `TestOutboundRule` (window capped at 24 h);
payments `TestLongSecretsAndSweepPastFailures`; vault `TestSealedLen`; sales
`TestChannelFulfilledOrderRefusesMerchantDispatch` (also tracking and delivered)) (+ commerce
`TestSimulatorStateSurvivesRestart`, `TestSimulatorReconnectConsent`, `TestShopifyListLocations`; ops
`TestOpsConnectReads`; closer `TestMetaDeletionFlagsCatalogConnections`; sales `TestChannelFulfilledOrderRefusesMerchantDispatch`,
`TestPlatformCollectedCODOwesNothingFromTheBuyer`, `TestChannelTaxPartlyInShippingImports`,
`TestListOrdersByChannelPlatformAndConnection`; settings `TestGlobalOnlySettings`; devprune `TestPruneE2EWorkspaces`); E2E findings (2026-12-04): `TestConnectSimulateLevers`, `TestConnectSubResourcesOfUnknownConnection`, `TestConnectChannelRefundBeforePayout`, `TestInventoryPushKeepsAChangeThatLandedDuringIt`; follow-ups (2026-12-04): `TestResyncWhileRunningQueuesOneFollowUp`, `TestCatalogLandingLinks`, `TestRewrapSecretsCoversEveryModule`, `TestOneMetaAppConfiguration`, `TestOpenPlatformHealthAndMCPLimiter`, `TestListingDraftJobs`, `TestGenerateAsJobDecision` (+ platform `TestCoalescedRerun`, commerce `TestGoogleVariantLandingLink` / `TestMetaCatalogVariantLandingLink`); unit tests in `domain_test.go`. Black-box: the E2E scenario **`TestConnect`** (`services/core/e2e/connect_test.go`, [runbooks/e2e.md](../../runbooks/e2e.md)) drives a running stack end to end (TEST consent pages, SKU / title matching, publish, an order delivered twice + polled, cancellation, oversell on two channels, a payout booked once and only when final, COD vs channel-fulfilled, Meta, flags and kill switch, disconnect, isolation). commerce kind: per-adapter
contract tests and `simulator_contract_test.go`. Sales: `TestImportOrderCODVerificationAndChannelTax`,
`TestRedactOrders`, `TestSourceKeepsUnknownKeys`; crm: `TestEraseChannelContacts`, `TestUpsertByPhoneConcurrentNewPhone`; books: `TestRefundRecordedPayment`; shield:
`TestChannelFulfilledOrdersAreNeverBooked`; payments: `TestStoredCredentialsAreSealedBySweep`. Money review (2026-12-05,
`money_review_integration_test.go`): `TestConnectAgainRevivesTheDisconnectedConnection`,
`TestConnectMarketplaceFacilitatorTaxIsNotTheMerchants`, `TestClearingViewKeepsUnpaidOrdersWhenTheBalanceIsNegative`,
`TestConnectPartialRefundsAreBookedPerOrder`, `TestConnectChannelCancelledItemsLeaveTheOrder` (+ commerce
`TestAmazonMarketplaceFacilitatorTaxIsNotTheSellers`, `TestAmazonFacilitatorOrderWithoutTaxIsStillTheChannels`,
`TestRemitTaxInclusiveAndExclusive`, `TestAmazonPayoutNetsWithheldTax`, `TestAdaptersReportTheRefundedAmount`; sales
`TestReduceImportedOrder`; books `TestCreditOrderAfterAPartialChannelRefund`, `TestReportCacheBumpWaitsForTheCallersCommit`).
Minor fixes (2026-12-05, `minors_*_test.go`): `TestShopifyShopForms` and `TestShopifyShopFieldExplainsAcceptedForms`
(BUG-0698), `TestWooCommerceShopDevExceptionNeedsDevEnv` (BUG-0699), `TestReconnectCancelsPendingDisconnectErasure`
(cancelled before it ran, a late job that re-checks, an erasure that ran stays), `TestResumeQueuesTheCatchUpAtOnce`,
`TestCrossOriginConsentBinding`
(SameSite per Start origin, the bound round trip from another site, credentialed CORS to the console only; httpx
`TestCORSCredentialsOnlyForConsoleOrigins`, config `TestCORSCredentialOrigins`, `TestCORSCredentialOriginsProdDefault`); closer `TestMetaUserHashSurvivesAppSecretRotation`; app
`TestOldProcessStepsAsideWhenTheSchemaIsNewer` (BUG-0657); E2E `TestConnect` steps `m`-`p` ([runbooks/e2e.md](../../runbooks/e2e.md)).
Last leftovers (2026-12-05, `leftovers_integration_test.go`): `TestSimulatedOrdersUseTheLinkedProductPrice` and
`TestRestoredListingTakesTheTemplateName` (BUG-0802), `TestOrderLinkRecordsChannelRemittedTax` (+ commerce `simulator_stub_test.go`: `TestSimulatorRestoresStubsSavedWithoutTheFlag`,
`TestSimulatorRestoreIntoTheStubListing`; SDK `connect.test.ts` "marketplace-facilitator tax on the order link").

## 13. Known limitations

- No live adapter is exercised against a real platform (no credentials; gates F-1..F-6). Shopify installs started
  from the App Store / admin and embedded token exchange are not supported (needed before an App Store listing, F-1).
- Amazon SQS / EventBridge notifications are not built (polling only, D-764).
- ~~FBA orders reserve Owletly stock on import although Amazon holds that stock~~ — since 2026-12-07 (P2l, §15.6)
  channel-held lines never reserve the merchant's stock; the channel's own count is kept per listing.
- ~~Catalog landing links expire after 90 days~~ — resolved 2026-12-04 (stable landing links, §2). Each landing visit
  creates a checkout link row (48 h); crawlers (Googlebot, Meta's) count as visits, bounded by the per-address limit.
  Google requires the landing page on the merchant's verified domain: `callback_base_url` (Owletly's API origin) is
  not the merchant's site — part of gate F-5 (founders' question).
- The Daraz product-create payload follows the Lazada-family CreateProduct XML; confirm it in the Daraz console during
  the F-4 gate.
- Meta connect, the open platform and the AI listing writer are their engineers' extension points (`meta.go`,
  `open_platform.go`, `listing_ai.go`); the listing writer receives `ListingInput.Category` / `Attributes` to fill.
- The coalesced "Sync now" is a platform queue feature: a request made while a job runs waits for that run (a
  15-minute catalog pull delays the follow-up by as long).
- **Deploy order.** Since 2026-12-04 sales keeps unknown `source` keys on re-save; workers running code from before
  that still drop them. Migrate, stop old workers, start new ones.
- ~~The simulator keeps orders, payouts and published listings in memory~~ — since run 4 (dev / test only) the commerce
  simulator keeps every simulated account (listings with prices, variants and stock, orders, payouts, fulfillments,
  sourcing orders, refresh-token chains, webhook registration) and its cursor epoch under `OWLETLY_SIM_STATE_DIR` (dev
  default `tmp/commerce-sim`, relative to owletly-core's working directory; `""` = memory only; never in live mode or
  prod): one JSON file per account, written when an operation changes it (atomic rename, under the directory's
  cross-process lock) and on exit. An account without a file is still rehydrated from its token (seeded catalog);
  published variants it no longer knows are restored from connect's links (§8). Non-Unix machines have no flock: one
  process per state directory there.
- ~~Ops cannot yet act on a dead `connect.*` job from the connection view itself~~ — the ops console's connection drawer
  (*Dead letters*) retries a dead job (`POST /ops/v1/jobs/{id}/retry`) and replays a dead webhook; since 2026-12-05 its
  *Imports* tab lists failed imports and dismisses one (`connect.dismiss_import`).
- ~~Channel refunds: only a full refund before the payout is booked~~ — since the 2026-12-05 money review partial
  refunds and channel-cancelled items are booked per order (§2 Money, `reductions.go`). A fee the channel kept at
  payment (Whop) on a refunded order is still left to the next payout's lines or to the owner (the clearing view shows
  the difference as unexplained). Gateway fees kept on refunds are booked from settlement reports since 2026-12-07
  (§15.2). A channel that **raises** an order after import (an item added by an order edit) is
  not followed.
- Marketplace-facilitator tax is recognised from Amazon's TAX dataset (`taxCollections.model MARKETPLACE_FACILITATOR`,
  order or item) and, without that dataset, for Amazon.com only; other channels' tax stays the merchant's.

## 14. Change history

- 2026-12-25 — Public beta D5 part 1 (D-746, D-1685, CF-06): `connect.listing_drafts.provenance`
  (`contracts.ListingDraftProvenance`: the platform a draft's product facts were imported from — a product created from
  a channel listing, one of a connection whose catalog the channel leads, a supplier offer's product with the attribute
  `source` — else `model:<writer>` when a model Owletly does not run wrote it, else `owletly`) and `training_consent`
  (CHECK: consent only on `owletly` rows), written once with the draft (consent from closer's `contracts.TrainingPolicy`
  as it is written; `training.go`), migration 0054 (backfill: platform → never, and no historic draft `owletly`); `contracts.ListingTrainingSource`
  offers the consented first-party drafts (not rejected or superseded, the copy de-identified) to ops' export
  ([closer.md](closer.md) §15). Test: `TestListingDraftTrainingProvenance`.
- 2026-12-25 — Beta D5a review (CF-06): `PATCH /listing-drafts/{id}` by anything but a person signed in as themselves
  (an API key, an OAuth or MCP client, an agent) turns a first-party draft into `model:api` with consent `never`
  (`contracts.EditedProvenance`), so a rewritten draft leaves the training source; a person's edit keeps the draft's
  provenance and consent, and a platform's draft keeps its platform. The 0054 backfill now fails closed: a historic
  draft is labelled with the platform of a link on its product itself, else `model:<writer>`, else `unknown`. It is
  never `owletly`, because the links on the product's variants and the supplier attribute live in stock's schema,
  which a connect migration does not read. Tests `TestListingDraftEditedByAnOutsideClient`,
  `TestListingDraftBackfillFailsClosed` (runs the migration's statement).
- 2026-12-25 — Public beta D1 (D-1686): the Owletly shopper notice a WooCommerce checkout showed reaches the order.
  Owletly's snippet (shield `GET /v1/shield/network-notice`) writes order meta `_owletly_network_notice_version`; the
  WooCommerce adapter reads it into `ExternalOrder.NoticeVersion` (the simulator's `notice_version` order lever, WooCommerce
  only), and the import puts it on `contracts.MarketplaceRef.NoticeVersion` (the sales order's
  `source.marketplace.notice_version`, which keeps only a version the shopper pages have shown), where shield decides
  per order whether the shop's order may reach the network. Tests `TestWooOrderCarriesItsShopperNotice` (a malformed
  meta value included), commerce `TestWooOrderCarriesTheShopperNotice`.
- 2026-12-18 — BUG-0490 (international checkout, founders' default under D-1097): a channel order shipped outside
  Bangladesh is imported with its international address (`line2`, `city`, `region`, the channel's country) instead of
  a district and division made from its city and state (`toAddress`), and a dropshipped order of a workspace outside
  Bangladesh reaches the supplier with its own second line, city and region (`toCommerceAddress`). Bangladeshi
  addresses (or ones without a country) map as before. Tests `TestImportedAddressOfInternationalOrders`,
  `TestCommerceAddressOfInternationalOrders`.
- 2026-12-12 — BUG-0490: products created from a supplier offer without a currency are priced in the workspace's
  currency (they were in the connection's offer currency, USD on a live AliExpress connection, else BDT); products
  created from a channel listing with no currency on a connection with none (Meta catalog, Google) leave the currency
  to stock instead of BDT (`priceIn`). The console's "Add to my products" sends no currency and labels the price in the
  workspace's currency. Tests `TestSourcedProductsTakeTheWorkspaceCurrency`, `TestPriceInLeavesAnUnknownCurrencyToTheCatalog`.
- 2026-12-08 — money review of the alpha's phases 1-2 (§15): a losing last-unit order is never cancelled only in
  Owletly (Whop off the default auto-cancel list; a channel that cannot cancel and refund hands the decision back to
  the owner as `failed`); WooCommerce's cancellation refunds a paid order through its gateway first; a last-unit
  contest needs another connection's order holding the shortfall; accepting a settlement line no longer expenses the
  payment-time fee twice; decisions carry both orders' channel numbers; reconciliation details in major units; the
  privacy review's `overdue` on the owner's connection; ops lists open reconciliation items and dismissal requests
  across workspaces (`connect.list_reconciliation_items`, `connect.list_dismiss_requests`, migration
  `0052_ops_money_queues.sql`); a guard test lists the MCP write tools reviewed for the money confirmation (NEW-18).
- 2026-12-07 — 0.6.0, alpha Phase 2 (§15): the last unit (P2g), gateways' settlement reports and the reconciliation
  queue (P2h), automatic disconnect on a Meta data deletion request (P2i), the per-connection courier-booking switch
  (P2j), the WooCommerce shop code and "assist me" (P2k), channel-held stock (P2l), automatic supplier orders for
  trusted suppliers (P2m), ops decisions on paid-out dismissals and account moves, and the explicit default location
  (P2n). Migration `0016_alpha_phase2.sql`; sales `ImportLine.ChannelHeld` and `contracts.MarketplaceReservations`;
  `contracts.ConnectPolicies`; shield honours the courier switch.

- 2026-12-07 — D-851 adapted to the alpha on the production system (A-01 option 2, NEW-21): the TEST tools (TEST orders
  and payouts through `simulate`, the TEST seller centre, the payment simulator's TEST page) follow the integrations
  mode, not `OWLETLY_ENV`: they work on `OWLETLY_ENV=prod` with the simulators and answer 404 in live mode
  (`TestTestToolsFollowTheIntegrationsMode`). `connect.rewrap_secrets` also re-seals identity's two-step login secrets
  (`contracts.IdentitySealedSecrets`). Running-text strings say "Owletly" (B-01); identifiers, stored values, hash domains
  and the names other platforms match on (WooCommerce webhook names, the Shopify metafield namespace, the Google data
  source, the Meta catalog, the MCP server name) stay lower-case.
- 2026-12-05 — last leftovers: demo simulator orders carry real prices again (BUG-0802; §8: flagless stubs in older
  state files are restored, restored listings are named after their linked Owletly products, links re-read from stubs
  are restored and repaired with the product's price);
  `order_links.channel_remitted_tax_minor` (migration `0014_order_link_remitted_tax.sql`, API `GET /orders`, SDK
  `OrderLink.channel_remitted_tax_minor` + `channelRemittedTax`) records the marketplace-facilitator tax per order
  (`TestOrderLinkRecordsChannelRemittedTax`).

- 2026-12-05 — minor fixes ("resolve all the minor issues as well"): the Shopify shop field accepts the store name,
  its myshopify.com address and the admin link, and its error names them (BUG-0698); http / private WooCommerce shop
  addresses only with the simulator **and** `OWLETLY_ENV` dev / test (BUG-0699); connecting the same account again
  cancels a disconnect erasure that has not run (migration `0013_erasure_cancel.sql`, status `cancelled`,
  `cancelled_at`, §9); resume / un-kill / reconnect queue the owed shipments' and supplier orders' catch-up at once
  (an E2E finding: they waited for the next tick); consent binding works with a console on another origin (SDK `credentials: 'include'` on Start
  and reconnect, credentialed CORS to `OWLETLY_CORS_CREDENTIAL_ORIGINS`, `SameSite=None; Secure` when cross-site, §10);
  the Meta catalog's user hash is keyed with `OWLETLY_PII_PEPPER` (closer; [meta.md](../integrations/meta.md) §12.1);
  the Meta app's `api_version` is checked against Meta's version table ([meta.md](../integrations/meta.md) §2);
  `contracts.Connect` removed (no caller, §5 Ports); an old worker of a rolling deploy steps aside once the schema is
  newer (BUG-0657, [runbooks/connect.md](../../runbooks/connect.md) §21); E2E steps `m`-`p`.

- 2026-12-05 — reliability and platform policies review: compliance webhooks reach every connection of the account,
  disconnected ones included (`route_account_all`); per-connection serialised token refresh (advisory lock, re-read;
  the simulator rotates refresh tokens); shipments owed to a channel and confirmed sourcing orders are caught up by the
  tick (`connect.catch_up`, `catchup_due`, `fulfillment_*` columns, `place_retry_at`; streams `fulfillment` /
  `sourcing`; re-armed on resume and un-kill); Amazon buyer-data retention (30 days after the order closes,
  `connect.pii_retention`, `closed_at`, `pii_redacted_at`; the adapter uses its PII role only with the retention in
  force); simulator state shared safely by the CLI and the server (flock, reload, write-through, flush on exit) and
  lost published variants restored from links; ready-to-ship pending state on the order link; `/runs?status=`, exact
  attention counts in `health`, failed orders in runs named with their order link; ops reads of a connection's order
  links and of every workspace's connections; migration `0012_reliability_policies.sql`.

- 2026-12-05 — money review: connecting a disconnected account again **revives its connection** (`revive.go`: same
  id, order links, listing links, payouts, clearing account and payment references; the 30-day history counts from the
  new `connected_at`, cursors kept) — before, every open order of the last 30 days was imported a second time;
  marketplace-facilitator tax (Amazon) imported untaxed and netted out of payouts; partial refunds and channel-cancelled
  items applied per order (`reductions.go`, migration 0011 `order_links.reduced_minor`, sales
  `MarketplaceOrderReducer`, books `OrderCredits`); a refund that is not the last one re-applies the rest of the
  payment to the invoice; simulator levers `refund`, `cancel_line`, `tax_remitted_by_channel`.

- 2026-12-05 — run 5 (security review): consent binding of the OAuth / key-grant callbacks (`consent.go`; binding
  cookie on Start and reconnect, parked grants, `POST /consent/pending|confirm|decline`; SDK `pendingConsent`,
  `confirmConsent`, `declineConsent`, `parseConsentConfirm`); WooCommerce key POST failures answer 422; outbound webhook
  secrets are never kept by the idempotency layer (`httpx.NoReplay` on create and rotate-secret); the SSRF development
  exception needs `OWLETLY_ENV` dev / test (`Config.DevExceptions`), not just the simulator.

- 2026-12-05 — 0.5.0 (run 5, adversarial review): consent bound to the starting browser (binding cookie, owner confirmation otherwise), scoped keys cannot mint broader keys, secrets never kept for idempotent replay, reconnect revives the earlier connection, Amazon facilitator tax, partial refunds and reduced lines, Shopify compliance webhooks after disconnect, Amazon PII retention, refresh-race fix, fulfillment catch-up, manifest Consumes de-duplicated (44 types). Details: changelog v0.6 and BUG-0751 onward.
- 2026-12-05 — 0.4.0 (run 4): in-place reconnect (`reconnect.go`, migration 0009); ops read port
  `contracts.ConnectOps` (+ ops routes §7.1, identity `contracts.APIKeyDirectory`, closer `contracts.MetaPrivacy`);
  `GET /connections/{id}/locations` (`commerce.LocationLister`: Shopify, simulator); order links filtered by `order_id`
  and keyset-paged; dismissing a failed import (`POST /order-links/{id}/dismiss`, `connect.dismiss_import`); failed and
  partial runs carry their error text; a webhook replay reports `ignored` (object gone) and failed imports truthfully;
  the Meta catalog privacy review (`meta_user_hash`, `contracts.MetaCatalogReview`, `connect.resolve_privacy_review`);
  `source.marketplace.payment_method` (Daraz COD = `cod`); listing drafts' `attributes` editable (fill only the owner's
  empty channel attributes on publish); the MCP endpoint announced as an absolute URL (config `OWLETLY_PUBLIC_API_URL`);
  `open_platform.mcp_ip_rate_per_minute` global-only; commerce simulator persistence (`OWLETLY_SIM_STATE_DIR`) and the
  `tax_inclusive` simulate lever; `owletly dev prune-e2e`.

- 2026-12-04 — 0.3.0 (follow-ups): stable catalog landing links (`landing.go`, migration 0007, sweep, per-variant
  `VariantInput.CheckoutURL` in the Google and Meta adapters); "Sync now" / ops resync coalesced instead of dropped
  (platform `jobs.Job.Coalesce`); `contracts.MetaApp` (one Meta app); `connect.rewrap_secrets` covers closer and
  payments; open-platform health (`mcp_usage`, migration 0006) and the pre-authentication limit on `/mcp`; the AI
  listing writer as a job (migration 0008, `/listing-jobs`).

- 2026-12-04 — 0.1.0: module created (ADR-0025).
- 2026-12-04 — 0.2.0 (run 2): payouts by status (upsert, post when paid, reverse / repost, payout lines, order
  settlement); channel tax into sales tax lines; per-order channel fees; clearing view and manual settlement;
  channel-held listings and per-listing push-failure pause; one history policy; platform settings (Config.Settings /
  Region); shop ids keep their case; Whop API key paste and business-scoped tokens; app-credential extras;
  `WebhookRequest.ClientID` (Daraz registry removed); `EnsureWebhooks` (WooCommerce, Shopify) on connect and on origin
  change; listing category / attributes / issues and landing links; Daraz product create and ready-to-ship from
  Owletly; AliExpress sourcing orders; privacy requests (Shopify compliance webhooks, disconnect erasure) with the crm
  and sales erasure ports; shield never books couriers for channel-fulfilled orders; payments credentials sealed.
  Run 2 follow-up: an order imported after the payout that paid it out is settled by that payout and its fee is not
  booked twice (fee lock); channel tax on free / fully discounted items (taxed shipping) no longer fails the import.
- 2026-12-04 — E2E `TestConnect` (black-box, running stack): simulator levers `payout` status / `payout_status` /
  `inventory`; channel refunds before a payout leave the clearing account (migration 0005, books `PaymentRefunds`);
  a push never clears a change that landed while it ran; `/webhooks` of an unknown connection is 404; the module
  wears the Owletly product colour (`#0E2E32`); crm's concurrent upsert of a new phone no longer loses the contact.

## 15. Alpha Phase 2 (2026-12-07)

Founders' answers of 2026-12-07 (decision log D-1068..D-1119; [alpha-plan](../../product/alpha-plan.md) §5 P2g-P2o,
§11 CF-14, CF-17, CF-18, CF-19, CF-29). Migration **`0016_alpha_phase2.sql`** adds the tenant tables
`last_unit_decisions`, `product_safety_buffers`, `settlement_imports`, `reconciliation_items`, `assist_requests`,
`channel_stock_corrections` (all FORCED RLS, `TestPhase2TablesAreIsolated`), columns on `connections`
(`review_due_at`, `review_disconnected_at`, `account_move_until` / `_by` / `_reason`, `moved_from_account`),
`oauth_states` (`verify_hash`, `verify_attempts`, `verify_where`, `verify_ref`, `verify_error`), `listing_links`
(`channel_qty`, `channel_qty_at`, `channel_qty_source`), `sourcing_orders` (`supplier`, `auto`) and `order_links`
(`dismiss_requested_at` / `_by` / `dismiss_request_reason`; settlement may be `gateway`), and the SECURITY DEFINER
functions `review_rows` (now with the deadline) and `assist_rows`. Routes: `TestPhase2Authz` (every role reads, owner
and admin act). Wiring: `phase2.go`.

### 15.1 The last unit (P2g, NEW-10, D-1074, CF-18) — `lastunit.go`

| Step | Rule |
|---|---|
| Arrival | Importing an order reserves its stock atomically and conditionally (stock `Reserve`: quants locked `FOR UPDATE`, all or nothing), so the import that commits first keeps the unit; the next is recorded without stock (Oversold) and the oversell guard pauses the product on every channel (push 0) in the same transaction as its alert |
| Contest | Opened only when another **channel's** order (another connection) imported within `last_unit_lookback_hours` (24) holds enough of the product that the shortfall is its reservation (this order's quantity ≤ available + what that order holds) — two channels sold the last unit. An order that finds no stock for another reason (an Owletly order or an earlier order of the **same** channel holds it, Owletly's count was lowered by hand, a larger order) is never cancelled: pause + alert, the owner decides (as before; money review 2026-12-08) |
| Tie-break | Imports within `last_unit_tie_window_seconds` (120) of each other are simultaneous: the earlier order time **on its own channel** wins; equal → `last_unit_channel_order` (default amazon, daraz, shopify, woocommerce, whop: a marketplace wins a perfect tie because cancelling there hurts the seller rating); then the external id. When the order holding the unit loses, the winner gets the freed stock once the loser is cancelled (sales `contracts.MarketplaceReservations.ReserveImportedOrder`) |
| Losing order | Channels in `last_unit_auto_cancel` (default **shopify, woocommerce** — the adapters that cancel AND refund; flag `connect.last_unit_auto_cancel`): cancelled automatically on the channel (`commerce.OrderCanceller`: Shopify `orderCancel` with refund and restock; WooCommerce refunds a paid order through its gateway first — `POST /orders/{id}/refunds` with `api_refund` for what is not refunded yet — then sets cancelled; the simulator plays both and Daraz) and in Owletly (job `connect.cancel_losing_order`). The channel restocks the cancelled order's units, so after a cancellation on the channel the product's listing there forgets the quantity last pushed and is pushed again at once (no debounce): Owletly's 0 replaces the restored unit instead of waiting up to `inventory_reconcile_minutes` (2026-12-11, found by E2E TestConnect; test TestLastUnitDecisions). **Owletly never cancels a paid channel order only on its own side**: when the channel cannot be cancelled that way (no `OrderCanceller` — Whop —, `ErrUnsupported` — a WooCommerce gateway without API refunds —, the connection gone, a refusal) the decision becomes `failed` (`cancel_on_channel: failed`, `error` says why), nothing is cancelled, and the owner is told to cancel and refund it on the channel ("Cancel an order on … yourself"); they may then approve it in the queue (recorded `by_hand`). Daraz, Amazon and Whop (**CF-18 interim**, the founders decide whether to accept the rating risk): the owner's approval queue — `GET /last-unit?status=pending_approval`, `POST /last-unit/{id}/approve` (cancel; where the channel has no cancel API — Amazon, Whop — `cancel_on_channel: by_hand`: the owner cancels there) or `POST /last-unit/{id}/keep {note}` (both orders stay; Owletly tries to hold stock for the second). A decision names both orders as their channels number them (`loser_order_number`, `winner_platform`, `winner_external_order_id`, `winner_order_number`). The owner is told (`contracts.Notifier`, generic_alert) |
| Safety buffer | `GET · PUT /products/{product_id}/safety-buffer {safety_qty}` (0 removes it; audited): withheld from slower channels — connection setting `withhold_safety_buffer` (absent = marketplaces) — so the last units sell where Owletly hears of orders first |
| Instant zero | A stock change that brings a product to its safety buffer or 0 is pushed to every channel at once, without the debounce, in one transaction (`ProductsChanged` → `schedulePush(…, 0)`) |

Tests: `TestLastUnitDecisions` (arrival, channel time with the stock moving to the winner, owner approval on Daraz,
flag off → keep, no competitor → no decision), `TestSafetyBufferAndInstantZero`; money review 2026-12-08:
`TestLastUnitAutoCancelNeverCancelsOnlyInOwletly` (Whop waits for the owner; a listed channel without a canceller is
handed back, then approved by hand), `TestLastUnitContestNeedsAnotherChannelsHolder` (same channel; a shortfall the
holder does not explain), commerce `TestWooCancelRefundsAPaidOrder`.

### 15.2 Gateways' settlement reports and reconciliation (P2h, NEW-12, D-1075) — `settlement_reports.go`

Orders a payment gateway collects on a channel stay in the clearing account until the gateway settles them. A
**settlement report** (one gateway settlement; lines sale / refund / fee / adjustment per order) arrives from the
adapter where the gateway has an API (`commerce.SettlementReporter`, pulled after an orders poll at most every
`payouts_poll_interval_minutes`; the simulator plays it, lever `simulate {action: settlement}`) or as a CSV
(`POST /connections/{id}/settlements/import {csv}`; header `settlement_id, external_order_id, type, amount, currency,
settled_at, description`; amounts in major units; refunds and fees count as money out whatever their sign).
Idempotent per (connection, settlement id). Matching under the connection's fee lock: the report's sale less refunds
must equal what the channel collected (total − reduced), the order collected, recorded and unsettled. Matched orders
post one entry — Cr clearing (less fees booked at payment), Dr fees, Dr / Cr bank (the net), adjustments to other
income / misc expense — and settle (`settlement: gateway`). **Fees kept on refunds**: an order refunded before
(settlement `refunded`) whose report keeps the gateway's fee books that fee as an expense automatically, in the same
entry. Everything else is a **reconciliation item** (`no_order`, `amount_mismatch`, `refund_unrecorded`,
`already_settled`, `not_collected`, `currency_mismatch`, `unknown_line`; the item's `detail` states money in major
units, "the report settles ৳1,234.00, Owletly expected ৳1,244.00", the amounts themselves are the item's `*_minor`
fields); the owner is told. Human in the loop:
`GET /reconciliation?status=&connection_id=`, `POST /reconciliation/{id}/accept {note}` (booked as reported, the
difference to other income / misc expense; for an order whose fee was booked at payment only the report's fee beyond
it is expensed — as matching does — never the whole fee again; refused for `already_settled` / `currency_mismatch`), `…/ignore {note}`,
`…/retry`; recovery: `POST /settlements/{id}/rerun` and every API pull retry the open items (a failed import fixed, a
refund recorded). `GET /connections/{id}/settlements`. Flag `connect.settlement_reports` (default on) switches the
adapters' pull off (CSV imports still work). Live gateways' report APIs are not adapted yet (CSV meanwhile).
Ops sees the open items of every workspace with action `connect.list_reconciliation_items {status?}` (global; open by
default; ids, platform, reason, amounts, times — never the report's text; SECURITY DEFINER `connect.recon_rows`,
migration `0052_ops_money_queues.sql`).
Tests: `TestGatewaySettlementsAndReconciliation`, `TestAcceptedSettlementDoesNotBookTheFeeTwice`,
`TestOpsListsMoneyQueuesAcrossWorkspaces`.

### 15.3 Meta data deletion disconnects the catalog (P2i, NEW-16, D-1068, CF-29) — `privacy_review.go`

closer erases the requester's own data at once (as built). connect now **disconnects** the person's Meta catalog
connections at once (`disconnect` without the kill-switch refusal: an erasure is not postponed), stamps
`privacy_review.disconnected_at` and a deadline `due_at` (`meta_deletion_review_days`, 7), and tells the owners
(one-click reconnect: connecting the same catalog again revives the connection with its links and history). The
owner's connection view carries `privacy_review.due_at` and `privacy_review.overdue` (Owletly's clock). Ops sees
the review (deadline first, `overdue`) in `contracts.ConnectOps.OpsPrivacyReviews` and closes it with
`connect.resolve_privacy_review` (`disconnect` confirms; `keep` clears the flag and, after an automatic disconnect,
tells the owner again to reconnect). Setting `meta_deletion_auto_disconnect` off falls back to the operator deciding by
hand. Test: `TestMetaDeletionDisconnectsTheCatalog` (and `TestConnectMetaCatalogPrivacyReview` for the manual mode).

### 15.4 Automatic courier booking is the merchant's switch (P2j, NEW-20, D-1077) — `policies.go`

Connection setting `auto_courier_booking` (off by default; `PATCH /connections/{id}`). `contracts.ConnectPolicies`
(`AutoCourierBooking(tenant, connection)`) answers shield's auto-dispatch: an imported order is booked automatically
only when the switch is on (shield `marketplaceAutoBooking`; without connect, never). Tests: `TestAutoCourierBookingSwitch`,
shield `TestChannelFulfilledOrdersAreNeverBooked`.

### 15.5 WooCommerce self-serve connect (P2k, NEW-22, D-1078, CF-17) — `woo_verify.go`

As soon as WooCommerce's keys arrive, Owletly places an **8-digit one-time code** in the shop where only its
administrators can read it (`commerce.ShopVerifier`: a *disabled* webhook named "Owletly verification code NNNNNNNN"
under WooCommerce → Settings → Advanced → Webhooks) and parks the keys. Every WooCommerce connect request then lands on
`?connect=confirm&…&verify=1`, even in the starting browser: the starter types the code (`POST /consent/confirm
{confirm, code}`; `PendingConsent.verification` says where to look, never the code). 422 `shop_code_required` /
`shop_code_invalid`; the fifth wrong code drops the request (409 `shop_code_failed`); a code that could not be placed
answers 409 `shop_code_unavailable`. The code is removed from the shop once connected. Reconnects need no code.
Setting `woocommerce_shop_code` (default on) is switched off by an operator only for a workspace it connects by hand.
**Assist me** (human in the loop): `POST /assist-requests {platform, shop?, message?}` (one open request per platform),
`GET /assist-requests`, `POST /assist-requests/{id}/cancel`; ops actions `connect.list_assist_requests` (all workspaces;
ids, platform, status) and `connect.handle_assist_request {request_id, status, note}` (the merchant sees the note and
is told). Test: `TestWooCommerceShopCodeAndAssist`.

### 15.6 Channel-held stock (P2l, NEW-23, D-1079) — `channel_stock.go`

A channel-held listing (Amazon FBA, Daraz FBD) ships from the channel's stock: its order lines are imported with
`contracts.ImportLine.ChannelHeld` and sales records them untracked, so they never reserve or move the merchant's own
stock. Owletly keeps the channel's count per listing (`channel_qty`, source channel / order / owner): from catalog
pulls, `POST /connections/{id}/channel-stock/refresh` (the channel's inventory), lowered by each imported order, and
corrected by the owner (`PUT /links/{id}/channel-stock {qty, reason}`; audited, history `GET
/links/{id}/channel-stock/history`). `GET /connections/{id}/channel-stock` presents it as a location ("Amazon
fulfilment (FBA)"). Test: `TestChannelHeldStock`.

### 15.7 Automatic supplier orders for trusted suppliers (P2m, NEW-32, D-1114) — `autosource.go`

Connection setting `auto_order_suppliers` (sourcing platforms only; the supplier as recorded on the product,
attribute `supplier`). When an Owletly order is ready for dispatch (`sales.order.ready_for_dispatch`), its lines from a
trusted supplier's offers are drafted, confirmed (`auto: true`, actor `system:connect (trusted supplier)`) and placed
by the usual job on the **merchant's own AliExpress account**, where the merchant pays; **Owletly never pays a
supplier** (D-587: the commerce kind has no supplier payment call; the order stays `placed` until the supplier reports
it paid). Other suppliers wait for the owner (as built). Kill switch: flag `connect.sourcing_auto_order`. Test:
`TestAutoSupplierOrders`.

### 15.8 Ops decisions and the default location (P2n) — `ops_decisions.go`, `sync.go`

- **NEW-33 (D-1115):** the owner dismisses a failed import, except when the channel may already have paid it out (it
  collects the buyer's money, or a payout line names the order): then the owner's dismissal is a request (202
  `{requested: true, order_link}`, `dismiss_requested_*` on the link, audited) and ops decides with
  `connect.dismiss_import`. Ops lists the open requests of every workspace with action
  `connect.list_dismiss_requests` (global; link, platform, order, who asked, why, when; SECURITY DEFINER
  `connect.dismiss_request_rows`, migration `0052_ops_money_queues.sql`).
- **NEW-35 (D-1117):** ops opens a move window (`connect.allow_account_move {connection_id, reason, hours ≤ 72}`,
  dangerous, audited, the owner is told); within it the owner's reconnect may sign in to another account (Shopify /
  WooCommerce: `reconnect {shop_domain}`); the connection keeps its id, links, orders, payouts and books,
  `moved_from_account` keeps the old one, the window closes (`account_already_connected` when the target is connected
  elsewhere).
- **NEW-37 (D-1118, CF-19):** connection setting `default_location_id`: the one unmapped channel location that also
  gets stock — the default warehouse (`warehouse_id`) or, without one, every warehouse minus what the mapped locations
  show. A warehouse shown at two locations, or a default location that is mapped or shows a mapped warehouse, is
  refused (400 `duplicate_warehouse` / `mapped`): one quantity is never shown twice (the channel would add them up).
- **NEW-38 (D-1119):** the four small defaults are as built — separate "Meta catalog" and "Facebook & Instagram" cards
  (console Apps & channels), "Renew access" on healthy connections (connection detail), API keys only on the
  Developer page (`/developer`), per-workspace platform pilots set in ops (tenant flags `connect.<platform>.enabled`).

Test: `TestOpsDecisionsAndDefaultLocation`; `TestConnectOrderLinksDismissAndRunErrors` (a Daraz COD import goes to ops).

### 15.9 NEW-17: a reason before ops' connect, Meta and API-key views (P2o, CF-14)

Verified 2026-12-07: ops audits every such read with the operator's access reason (`?reason=` / `X-Ops-Reason`), but
the reason is **optional** server-side (an empty one is recorded as "ops console") and the ops console sends it only
when the operator has set one. The interim reading (a reason is required) needs ops' `tenantRead` to refuse an empty
reason for the connect, Meta and API-key resources and the ops console to ask for it first — both in the ops module
and app, outside connect (handed to their owners).

### 15.10 Console (apps/console, 2026-12-08)

The merchant's side of §15.1-§15.8 in Apps & channels (`apps/console/src/modules/connect`):

| Screen | What the owner sees and does | Code |
|---|---|---|
| Apps & channels home | "Your decisions": two cards with what waits (last units waiting for the owner, open reconciliation lines); "Help connecting": the "Assist me" requests (open, in progress and the last finished ones with the team's note), an open one can be withdrawn | `components/Queues.tsx` |
| `/apps/last-unit` | Waiting / all decisions: which channel's order lost the last unit and which kept it, by the numbers the owner looks up on the channels (`loser_order_number`, `winner_*`; the channel's order id when it has no number), why (the rule in words), links to both orders, what happened or what is left to do; on Daraz and Amazon "Cancel the … order" (approve) or "Keep both" (a note on how both are fulfilled is required); "Safety buffers": pick a product, set the units withheld from slower channels (0 removes it) | `pages/LastUnit.tsx`, `components/SafetyBufferDialog.tsx`, `lib/decisions.ts` |
| `/apps/reconciliation` | Open / all lines, filtered by channel: the reason in words, the amounts (sale, fee, refund, what Owletly expected), the server's note as a sentence (not its minor-unit amounts); Book as reported / Ignore (note required), Match again (only where the line names an order); actions the server refuses (409 `not_acceptable` / `not_retryable`) are not offered | `pages/Reconciliation.tsx` |
| Connection → Money | "Settlement reports": each imported report (lines, net, fees, refunds, matched / waiting), Match again (re-run), Import a report (CSV file or paste; the header is checked first), a link to the queue for that channel | `components/Settlements.tsx` |
| Connection → Channel-held stock (Amazon, Daraz) | The channel location ("Daraz fulfilment (FBD)"), each listing's count and where it came from, Read counts now, Correct (whole number and a reason, audited), the history of corrections | `pages/detail/ChannelStock.tsx` |
| Connection → Settings | Book the courier automatically (off by default), Last units (withhold safety buffers: default / on / off), one unmapped location that sells the rest (only unmapped locations offered; the same quantity never at two locations), Trusted suppliers on sourcing connections | `pages/detail/Settings.tsx` |
| Connection → Supplier orders | Who places orders (trusted suppliers without asking, the rest wait), the supplier per order, "Placed automatically (trusted supplier)"; the owner always pays on their own AliExpress account | `pages/detail/Sourcing.tsx` |
| Connection header | A catalog disconnected after a Meta data-deletion request: what happened, that listings and history are kept, "Reconnect the catalog"; an account-move window opened by ops: "Reconnect" with the new shop's address (Shopify, WooCommerce) | `pages/ConnectionDetail.tsx`, `components/ReconnectDialog.tsx` |
| Connect and consent confirmation | WooCommerce: the 8-digit shop code (tries left, 422 / 409 codes in words), "Assist me" when the code could not be placed; Connect dialog: "Assist me" for any platform | `components/ConsentConfirmDialog.tsx`, `components/ConnectDialog.tsx` |
| Connection → Orders | A dismissal answered 202 (the channel may have paid it out): "sent to Owletly's team", and the row says the dismissal was asked, by whom and why, until ops decides | `components/DismissImportDialog.tsx`, `pages/detail/Orders.tsx` |

Tests: `pages/phase2.test.tsx` (words, last unit, safety buffer, reconciliation, settlement import, home queues and
assist requests, P2i notice, account move, channel-held stock, trusted suppliers), `pages/pages.test.tsx` and
`pages/channels.test.tsx` (202 dismissal, unmapped locations, the WooCommerce shop code and "Assist me"), `lib/lib.test.ts` (settings patch). Browser walk at 1280 and 375 px (2026-12-08).
- 2026-12-22 — D-1676 (platform credentials in the server environment): `appCreds` applies the hub's
  `OWLETLY_<PLATFORM>_*` app over the sealed row — with no row at all the environment alone configures the platform
  (`TestPlatformEnvConfiguresWithoutSealedRow`: the MetaApp port, `GET /v1/connect/meta` `app_source: platform_env`,
  the platforms list, the ops read views); `OWLETLY_META_APP_ID` is required with the secret (the environment holds
  the whole app); since CRED-2 (2026-12-22) `connect.set_app_extras` keeps public extras and `api_version` only for
  every platform (no credential field exists: `TestSetAppExtrasHasNoCredentialFields`, `TestConnectAppExtrasAndRewrap`;
  migration 0053 dropped the credential columns: `TestAppCredentialsMigrationDropsSecrets`); `GET /ops/v1/connect/app-credentials` reports `source: platform_env`
  with variable names and hints and an `env` section per platform. Whop's webhook secret (`ws_…`) is
  `OWLETLY_WHOP_WEBHOOK_SECRET` (optional in the `whop` block; `TestPlatformEnvWhopWebhookSecret`), closed with the
  review of the same day.
