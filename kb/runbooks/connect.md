# Runbook — Owletly connect (Apps & channels: stores, marketplaces, catalogs, sourcing)

> Status: **Living** · Owner: Ops with the platform team (`connect`) · Created 2026-12-04 · Design:
> [ADR-0025](../adr/0025-owletly-connect-commerce-platforms.md), [ADR-0012](../adr/0012-integration-ports-and-simulators.md),
> [ADR-0014](../adr/0014-manifest-driven-ops-control-plane.md), D-587 (Owletly never holds buyer money) · Module:
> [`connect`](../architecture/modules/connect.md) · Adapters: [`integrations/README.md`](../architecture/integrations/README.md) §1.1 ·
> Simulator: [`integrations-simulator.md`](integrations-simulator.md) · Jobs: [`jobs.md`](jobs.md) · Kill switches: [`kill-switch.md`](kill-switch.md)
>
> Updated 2026-12-05 (minor fixes: §9 connecting again cancels a pending disconnect erasure, §11 the console's credential origins and WooCommerce dev addresses, §14, §17 the Meta version guard and the user hash key, §21 rolling deploys (BUG-0657); final pass: §3 token refresh, §7 what the console offers on channel-fulfilled orders, §11 key-creation refusals, §14 and §17 the Meta Marketing API version lifetime; run 4: §5 dismiss and run errors, §7 hand-to-courier refusal, §17 the catalog review, §18 simulator persistence, §19 reconnect, §20 ops reads; money review: §6 partial refunds, channel-cancelled items, facilitator tax; §19 connecting an account again).
>
> **Read first:** every platform runs on the commerce simulator unless `OWLETLY_INTEGRATIONS_MODE=live`; no live
> adapter has ever been run against a real platform (no credentials exist). Sections 9 and 10 are the procedures for
> the day a gate (F-1..F-6) opens.

Contents: 1 The model in one page · 2 Connect flows · 3 Health and what "degraded" means · 4 Stock: pushes, channel-held
listings, oversell and push-failure alerts · 5 Orders: failed / skipped imports, replay · 6 Money: payouts, fees,
clearing, manual settlement · 7 Channel logistics: ready to ship · 8 Sourcing (AliExpress) orders · 9 Privacy:
disconnect, redact, data requests · 10 Going live per platform · 11 Secrets: app credentials, rewrap, API keys ·
12 Webhooks: registration, origin change, dead letters · 13 Kill switches · 14 Limitations · 15 Catalog landing links ·
16 "Sync now", listing jobs and the open platform's health · 17 Meta: one app, data deletion requests · 18 Dev data hygiene ·
19 Reconnecting a connection · 20 Ops read views (what to look at first)

---

## 1. The model in one page

| Data | Leader | What Owletly does |
|---|---|---|
| Stock | **Owletly, always** | pushes `available − buffer` (capped, 0 while paused) to every linked listing — never to **channel-held** ones (Amazon FBA, Daraz FBD) |
| Catalog | Owletly (default) or the channel | publish with per-channel listing data and, for Meta / Google, the product's Owletly checkout link; catalog pull links by SKU, barcode, then a proposed title |
| Orders | the channel | imported idempotently into sales (channel `marketplace`); channel tax kept; merchant-shipped COD orders go through shield's COD checks |
| Money | the channel | recorded on the connection's clearing account `1158.<id>`, **never held** (D-587); payouts booked when paid; fees booked per order where the channel keeps them at payment |

Everything is visible in **ops → Modules → connect** (health per connection, actions) and in the console's Apps &
channels page (`/v1/connect/*`).

## 2. Connect flows

| Flow | Platforms | Steps |
|---|---|---|
| OAuth / OAuth 2.1 + PKCE | Shopify, Daraz, Amazon, Google, Meta catalog, AliExpress; Whop (PKCE) | `POST /v1/connect/connections {platform, shop_domain?, settings?}` → browser to `authorize_url` → platform consent → `/public/v1/connect/oauth/callback` → console `?connect=connected&connection=<id>` |
| Key grant | WooCommerce | the shop POSTs its keys to the callback; keys are accepted only after they work against the shop URL stored with the state, and are **kept pending** until the owner's browser comes back (binding cookie) or the owner confirms (§2.1); a failed key POST answers 422 with the code, which WooCommerce shows the shop owner |
| Account API key | Whop (`api_key_paste`) | `POST /v1/connect/connections/api-key {platform: "whop", api_key, account_id: "biz_…"}`; the key is checked and sealed; `credential_kind: api_key` (no refresh — the owner revokes it in Whop's dashboard) |
| Simulator | every platform in simulator mode | the TEST consent page at `/public/v1/connect/simulator/consent` (show the TEST badge) |

After the connection exists connect registers the platform's webhooks where the platform's API does it per shop
(WooCommerce, Shopify; §12), then queues the first catalog and order pulls. **Platform settings** (Amazon `region` /
`marketplace_ids`, Google `feed_label` / `content_language` / `country`, AliExpress `ship_to` / `currency`, Daraz
`country`) can be given at start (`settings.platform`) or later (`PATCH /connections/{id} {"platform": {...}}`); they
reach the adapter on every call. `shop_domain`: Shopify domains are lower-cased; every other platform's account id keeps
its case (Whop business ids are case-sensitive and scope the token with `company_id`).

### 2.1 "Confirm this connection" (consent binding, 2026-12-05)

Start (`POST /connections`, `/reconnect`) puts an HttpOnly cookie on the owner's browser; only a callback carrying it
completes the connection at once (security.md §3.7: nobody can send someone else's shop owner a consent link and get
the shop). Without it the callback lands on the console with `?connect=confirm&confirm=<token>`: the grant waits,
sealed, for **15 minutes**, and only the person who clicked Connect, signed in to the same workspace, can confirm it
(`POST /v1/connect/consent/confirm {confirm}`; `/pending` shows the account, `/decline` drops it).

Why an owner sees the confirmation instead of "connected":
- the consent page was opened on another device or browser (a phone, a colleague's laptop) — expected: confirm on the
  console where you started;
- the console calls the API **cross-origin** (`VITE_OWLETLY_API_URL` on another host than the callback base URL), so
  the cookie never reached the browser — every connection then needs the confirmation; serve `/v1` and
  `/public/v1/connect/oauth/callback` from the same host to avoid it;
- cookies blocked for the API host.

Errors: 404 (token unknown, already answered, or another workspace — a shop owner who received someone else's link
sees this, which is the point), 403 `not_the_starter`, 409 `consent_expired` (start again). Unanswered grants are
dropped after 15 minutes. WooCommerce: the first browser to come back settles the request; a later return gets 409
`state_used`.

## 3. Health and what "degraded" means

`GET /ops/v1/modules/connect` and `GET /v1/connect/connections/{id}/health`: last success, lag, runs / failures over
24 h, error rate, rate-limit state, dead webhooks, dirty links, open alerts. `degraded` = failures, throttling, dead
webhooks or error rate > 20 %; `down` = error / disconnected; `paused` = owner pause or kill switch. A connection in
`error` with `reconnect_required` / `app_uninstalled` needs the owner to **reconnect it in place** (§19: nothing is
lost); `too_many_failures`: read
`last_error_code`, fix, `POST /connections/{id}/resume`. `webhooks_error` on the connection = the last webhook
registration failed (the tick retries every 10 minutes).

Token refreshes are serialised per connection (2026-12-05: an advisory lock `connect:refresh:<connection>`, the
credential re-read under it), so jobs racing to refresh a Shopify or Whop token no longer put a healthy connection into
`reconnect_required`. A `reconnect_required` seen now means the platform refused the token that is still stored:
reconnect it (§19). One that appeared before that fix on a Whop or Shopify connection was most likely the race.

## 4. Stock: pushes, channel-held listings, oversell and push-failure alerts

- **Stock wrong on a channel:** `connect.rebuild_inventory_push {connection_id?}` (re-sends every linked quantity).
- **Channel-held listings** (`channel_held: true` on the link): Amazon reports FBA SKUs (catalog pull or a push result)
  and the owner can mark Daraz FBD stock (`PATCH /v1/connect/links/{id} {"channel_held": true}`). They are never pushed:
  the channel's count is the truth. Clear the mark when the stock moves back to the merchant.
- **Oversell** (alert `source: import`): an imported order could not be reserved; every listing of the product is
  paused on every channel. Restock or cancel, `PATCH /links/{id} {"paused": false}` on each, then
  `POST /alerts/{id}/resolve`.
- **Push failure** (alert `source: push_failed` = the channel refused the listing for good, or `push` = it failed
  `push_failures_before_guard` times): **only that listing** is paused (`paused_reason` push_failed / push), with
  `link_id` on the alert and `connect.listing.push_failed` published. Typical causes: the listing was deleted on the
  channel, the variant id changed, a channel-side validation. Fix on the channel or relink
  (`PATCH /links/{id} {"product_id": …}` / `{"unlink": true}`), then resume the link (clears its failure count) and
  resolve the alert. The product keeps selling elsewhere.

## 5. Orders: failed / skipped imports, replay

- `GET /v1/connect/orders?state=failed`: `import_error` `unlinked_listing` (link the variant — failed imports are
  retried automatically, or `connect.resync_connection {retry_failed: true}`), `variant_required`, `invalid_order`.
  The sync run that tried it says why (`GET /v1/connect/connections/{id}/runs?status=failed`: `error` "n of m items
  failed: <code> <message> (<order>)" and `detail.item_errors`, each failed order named "<number> (<external id>)" with
  its `order_link_id`, webhook runs too; ops: `GET /ops/v1/tenants/{tid}/connect/connections/{cid}/runs?status=failed`).
  Paging: `?limit=&cursor=` (`next_cursor`); one sales order's link: `?order_id=`. The exact number not imported is
  `health.failed_imports` (2026-12-05; not the first page). **Ops** lists them with
  `GET /ops/v1/tenants/{tid}/connect/connections/{cid}/order-links` (failed by default; audited) and dismisses one on the
  owner's request with `connect.dismiss_import`.
- **A failed import that will never import** (a test order, an order the simulator forgot after a restart, one handled
  outside Owletly): the owner dismisses it (`POST /v1/connect/order-links/{id}/dismiss {reason}`) or ops runs
  `connect.dismiss_import {order_link_id, reason}` — state skipped, `skip_reason dismissed`, who / why / when, audited;
  it is never imported later. Nothing is booked or reversed: money a payout already paid out for it stays unexplained in
  the clearing view (reconcile in books).
- `invalid_tax` now means only a tax larger than the order's items and shipping together (a channel bug). An inclusive
  tax that does not fit the items (small lines, taxed shipping) imports tax-exclusive with the shipping net of the tax
  (`source.marketplace.shipping_tax_minor`, [sales.md](../architecture/modules/sales.md) §13).
- `state=skipped` with `skip_reason`: `history_closed` (closed before the connection), `history_too_old` (placed more
  than 30 days before it). This is the **history policy** and is expected; such orders stay out even if they change later.
- A merchant-shipped **COD** marketplace order sitting in `pending_verification` is waiting for shield (COD checks);
  switch the sales setting `marketplace_cod_verification` off for a workspace that does not want them.
- Webhooks are hints: `connect.replay_webhook {inbox_id | event_id}` pulls the object again (bodies are not needed).
  Read the answer's `outcome` / `note` (2026-12-05): `processed`; `ignored` with why ("the channel no longer has this
  order", "connection not syncing" — a paused / killed connection or a switched-off stream, "connection disconnected"); `processed` with "order not imported:
  <code>: …" (fix the import, see above); `failed` / `dead` with the error. Before, a replay could say processed for a
  webhook that was ignored.

## 6. Money: payouts, fees, clearing, manual settlement

- **Payouts** (`GET /v1/connect/payouts`, `GET /v1/connect/payouts/{id}` with lines): `posting_status` `pending`
  (scheduled / in transit: not booked — nothing reached the bank), `posted` (`posting_version` n), `reversed` (it was
  booked, then failed on the channel), `failed` (books refused — `posting_error`; retried by the next pull). A payout
  whose amounts change after posting is reversed and posted again automatically (`reversal_entry_ids`). Never post or
  reverse a connect payout by hand in books.
- **Fees per order** (`fee_minor`, `fee_entry_id` on the order link): channels that keep their fee at payment (Whop)
  are booked Dr platform fees / Cr clearing when the money is recorded; a payout that lists the same fee per order is
  netted (`prebooked_fees_minor`); when the payout posts first (the order imported later), the payout's fee line is the
  booking and the late import neither books the fee again nor leaves the order owed. Shopify Payments fees arrive in the payout (not per order); Shopify's own transaction
  fee for third-party gateways is billed on the Shopify invoice and is not a channel fee.
- **Clearing** (`GET /v1/connect/clearing[?connection_id=]`): the clearing account's ledger balance, the outstanding
  part explained by unsettled collected orders (oldest settled first when a payout does not list its orders), aged
  buckets and the split by payment method. Money collected through a **third-party gateway** (a bKash or SSLCOMMERZ app
  on Shopify, a WooCommerce gateway) never arrives in a channel payout: when the gateway pays the merchant, book it —
  `POST /v1/connect/connections/{id}/clearing/settle {"external_order_ids": [...], "fees_minor": …, "reference": "<gateway ref>"}`
  (Dr bank + fees / Cr clearing; idempotent per orders + reference; refuses orders already settled).
- **Partial refunds and channel-cancelled items** (2026-12-05): the order link's `reduced_minor` is what the channel took
  off after import. Before dispatch the sales order is lowered (cancelled lines leave and their stock is released,
  the rest is discount); after dispatch the invoice is credited (a credit note, source `connect`). An order link with
  `status_sync_error` `order_not_invoiced: …` is waiting for the dispatch's invoice: it is retried by itself; if books
  never invoices the order (enabled after the dispatch), issue the invoice (`auto_invoice_on_delivery`) and sync.
- **Amazon marketplace-facilitator tax** (US sales tax, UK / EU deemed-supplier VAT) is never the merchant's: those
  orders are imported untaxed (`source.marketplace.channel_remitted_tax_minor` records it; since the last leftovers of
  2026-12-05 the order link carries it too, `channel_remitted_tax_minor` on `GET /v1/connect/orders`, in the link's
  currency and outside `total_minor` / `tax_minor`; links imported before migration 0014 show 0) and the settlement nets
  the withheld tax out of the sale. Orders imported before 2026-12-05 carry it as `CHANNEL` output tax and the payout
  expensed it again as misc (`6900`): reverse both with the adviser.
- `unexplained_minor` ≠ 0: adjustments, refunds or history before the connection; reconcile in books. Channels whose
  payouts list their orders keep every unsettled order outstanding even when the balance is negative (2026-12-05). A **negative**
  balance usually means a payout paid out orders whose import failed (`GET /v1/connect/orders?state=failed`): the
  payout credited clearing but the order's money was never recorded. Fix the import (link the listing, then
  `POST /v1/connect/connections/{id}/sync {"retry_failed": true}`): recording its payment debits clearing and the
  difference disappears.

## 7. Channel logistics: ready to ship

A channel-fulfilled order (Daraz delivery) is never booked with a courier (shield refuses: `409 channel_fulfilled`) and,
since 2026-12-05, the merchant cannot hand it to a courier either (`POST /v1/sales/orders/{id}/transition {to:
dispatched}` → 409 `channel_fulfilled`). A Daraz COD order shows nothing due from the buyer (`due_minor` 0) and what
Daraz owes (`channel_due_minor`); the cash Daraz collects arrives in its payout through the clearing account.
When the owner has packed it: `POST /v1/connect/orders/{order_id}/ready-to-ship` → connect asks the channel to pack it
and set it ready to ship (Daraz: pack with TFS, then RTS), and stores `channel_carrier`, `channel_tracking`,
`channel_label_ref` (print the label in the seller centre by that package id); the tracking is attached to the order.
Idempotent. `202 {queued: true, order}` = the channel was unavailable; a job retries. Since 2026-12-05 the order link
keeps that state: `rts_pending` true (with `rts_requested_at`) until it is ready to ship, `rts_error` says why it is
waiting; after a refusal or 8 failed attempts `rts_pending` is false and `rts_error` says "not ready to ship: …" /
"gave up after retries: …" — ask again. `health.rts_pending` counts them. Then the channel's statuses move the
order (shipped → dispatched, delivered). The merchant cannot add tracking to, or mark delivered, a channel-fulfilled
order in sales either (409 `channel_fulfilled`): the channel reports both. The console's order page offers neither
(no hand-off, no "Mark delivered", no "Add tracking"; the Delivery card says the tracking comes from the channel), so a
409 here means an API or MCP client tried it.

**Merchant-shipped channel orders: the tracking owed to the channel** (2026-12-05). Dispatching a Shopify /
WooCommerce / Daraz-own-shipping order with tracking marks its order link `fulfillment_due_at`; connect pushes it to the
channel. If it cannot (connection paused or killed, platform switched off, fulfillment sync off, channel outage) the
link shows `fulfillment_error` ("waiting: the connection is paused", the channel's error) and `fulfillment_retry_at`,
and the tick sends it then — at once after a resume or an ops un-kill. A refusal (the channel does not know the order,
the tracking is invalid) waits for the owner: attach new tracking, or "Sync now" with `{"streams": ["fulfillment"]}`
(ops: `connect.resync_connection {streams: ["fulfillment"]}`). `health.fulfillments_due` / `fulfillment_errors` count
them. Before, a push skipped while paused or dead after a few minutes of outage was lost: the channel never got the
tracking (check old Daraz orders for auto-cancellation).

## 8. Sourcing (AliExpress) orders

1. Products imported from offers carry `supplier_offer` (`POST /v1/connect/sourcing/import`).
2. `POST /v1/connect/sourcing/orders {connection_id, order_id}` drafts one supplier order per offer (or pass `lines`).
3. The owner reviews and **confirms** (`POST /sourcing/orders/{id}/confirm`); a job places it with the buyer's address.
   **Owletly never pays the supplier**: the order waits for payment in the owner's own AliExpress account (D-587).
4. A job polls every 2 hours and attaches carrier + tracking to the Owletly order when the supplier ships.
`failed` = the supplier refused (see `error`; draft again after fixing). Cancel is possible only before placing.
A **confirmed** order that is not placed (2026-12-05) shows why in `error` ("waiting: the connection is paused", the
supplier's temporary error): the tick places it again by itself (5 minutes while the connection does not sync, 10
after a failure; at once after a resume), or "Sync now" with `{"streams": ["sourcing"]}`.

## 9. Privacy: disconnect, redact, data requests

`GET /v1/connect/privacy?connection_id=` lists requests (ids and counts only).

| Kind | Trigger | What happens |
|---|---|---|
| `disconnect_erasure` | `DELETE /connections/{id}` or `connect.disconnect_connection` | crm erases the contacts whose every order came from this channel and that have no other footprint (identity, deal, activity, notes); sales anonymises their orders when they finish; orders without a crm contact are redacted. Orders, amounts, payouts and books stay |
| `customer_redact` | Shopify `customers/redact` (10 days after the request) | the listed orders' customer data is erased (in-flight orders when they finish) and the channel-only contacts erased |
| `shop_redact` | Shopify `shop/redact` (48 h after uninstall) | the same for every order of the connection |
| `customer_data_request` | Shopify `customers/data_request` | `export_ready`: a manager downloads `GET /v1/connect/privacy/{id}/export` (customer data of the listed orders; no-store) and sends it to the store owner; the download completes the request |

**Connected again before the erasure ran** (2026-12-05): connecting the same account again cancels a
`disconnect_erasure` still `received` (status `cancelled`, `cancelled_at`, audit `connect.privacy.cancelled`): the
channel shares those buyers again. Nothing to do; `GET /v1/connect/privacy?status=cancelled` lists them. An erasure
that already ran is never undone (the buyers come back as new contacts with their next orders). If the owner wants the
channel-only buyers erased after all, disconnect again (a new erasure is queued) or erase the contacts in crm.

Deadline: 30 days (`due_at`). A request stuck with `error` is retried by its job; `privacy_body_gone` means the webhook
body was pruned before processing (ask the platform to resend; shop redact does not need a body).

**Compliance webhooks after a disconnect** (2026-12-05). Owletly's disconnect uninstalls the Shopify app, so Shopify's
`shop/redact` always arrives (48 h later) when the connection is already disconnected, and `customers/redact` can come
months later. They now reach every connection of that shop, in every workspace, disconnected ones included, and are
recorded and acted on like any other (before, they were answered 200 "ignored" and nothing was redacted: if a shop was
disconnected before 2026-12-05, ask Shopify support to resend its shop/redact, or erase it by hand through sales'
redaction with the order ids of that connection). A compliance webhook for a shop Owletly never connected is logged
(`connect: compliance webhook for an unknown account`).

**Marketplace retention (Amazon, 2026-12-05).** Amazon buyer data (name, e-mail, phone, address on the order snapshot
and the crm contacts that came only from Amazon) is erased **30 days after the order closed** (delivered, cancelled,
returned, refunded) or 90 days after it was placed without a final status, on disconnected connections too — job
`connect.pii_retention`, audit `connect.privacy.retention`, order link `pii_redacted_at`. Nothing to do; the order,
amounts and books stay. The Amazon PII role (`pii_role`) is never used without this retention.

## 10. Going live per platform

For each platform, after its gate (F-1 Shopify, F-3 Amazon, F-4 Daraz, F-5 Google, F-6 Whop; AliExpress app approval):

1. Register Owletly's app with the platform; set `callback_base_url` (global connect setting) to the public origin.
2. Put the app's id and secrets in the server's `.env` as `OWLETLY_<PLATFORM>_*` (D-1676; the exact names and words:
   `deploy/prod/.env.example` §5.7 — Shopify `CLIENT_ID` / `CLIENT_SECRET`, Daraz and AliExpress `APP_KEY` / `APP_SECRET`,
   Amazon `APP_ID` / `CLIENT_ID` / `CLIENT_SECRET`, Whop and Google `CLIENT_ID` / `CLIENT_SECRET` (Whop also the `ws_…`
   `WEBHOOK_SECRET` shown once when its webhook is created, optional until then), WooCommerce `WEBHOOK_SECRET`, Meta
   `APP_ID` / `APP_SECRET` / `VERIFY_TOKEN`), run `deploy/prod/gen-secrets.sh --check` and restart `core-api` and
   `core-worker`. `GET /ops/v1/connect/app-credentials` then shows the platform as `source: platform_env` and
   `GET /ops/v1/credentials` the whole environment's presence. Public extras, where a platform has them, go
   through `connect.set_app_extras {platform, extra?, api_version?}` (Amazon: `application_id` is the environment's
   `OWLETLY_AMAZON_APP_ID`, `version` beta|"", `pii_role` true only with the granted role; Meta: `config_id`,
   `whatsapp_config_id`). The action has no credential field at all: `client_id` and every `*_env` field are refused by
   its schema (400 `validation_failed`). The pre-D-1676 sealing flow (`connect.set_app_credentials` reading
   `OWLETLY_CONNECT_*` variables) was removed on 2026-12-22 (CRED-2); migration connect 0053 dropped the columns that
   held a client id or a sealed secret.
3. Register `<callback_base_url>/public/v1/connect/oauth/callback` as the redirect URI. Webhooks: Shopify compliance
   topics in the app configuration (`shopify.app.toml`) pointing at `<callback_base_url>/hooks/connect/shopify`; the
   order / product / inventory / uninstall topics are created per shop by connect; WooCommerce webhooks are created per
   shop; Daraz and Whop webhooks in their consoles; Amazon and Google poll.
4. Switch `connect.<platform>.enabled` on (global, then watch §3).

## 11. Secrets: app credentials, rewrap, API keys

- **Owletly's app at each platform lives in the server's `.env`** (D-1676, 2026-12-22): `OWLETLY_<PLATFORM>_*`, read once
  at start, never sealed, never typed into ops. `GET /ops/v1/connect/app-credentials` shows such an app as `source:
  platform_env` with each secret's variable name and hint (no vault key: nothing is sealed), and `GET
  /ops/v1/credentials` every provider's presence (System page → Platform credentials). Rotation: change the
  value in the file, `gen-secrets.sh --check`, restart both core containers; nothing to re-seal.
- There is no sealed fallback any more (CRED-2, 2026-12-22): `connect.app_credentials` keeps a platform's public extras
  and `api_version` only (`connect.set_app_extras`); nothing of the app itself is in the database, so a vault key
  rotation never touches it.
- Vault key rotation: move the old key to `OWLETLY_VAULT_OLD_KEYS`, set a new `OWLETLY_VAULT_KEY`, restart, run
  **`connect.rewrap_secrets`** — since 2026-12-04 the one platform-wide rewrap: connection credentials,
  webhook-endpoint secrets, closer's Meta login / asset tokens and WhatsApp PINs, and merchants' payment
  credentials (the same sweep as the job `payments.seal_credentials`). Check the answer: `modules` lists `closer` and
  `payments` with `installed: true` and no `error`; the action **fails** if any value cannot be opened — then keep
  the old key, find the value (the error names the module) and run it again. Drop the old key only after a clean run;
  a second run answers `rewrapped: 0` everywhere.
- Merchants' payment credentials are stored sealed too (the job `payments.seal_credentials`, run at worker start and
  every 10 minutes for values written through the ops settings editor; the ops action of that name went with CRED-2,
  since no platform secret is stored any more).
- Pasted API keys (Whop): sealed like tokens; disconnecting deletes them; the owner revokes the key in Whop.
- Owletly API keys and webhook signing secrets are shown once and never kept anywhere else — not even by the
  idempotency layer (a repeated create with the same `Idempotency-Key` answers 409 `idempotent_secret_not_replayable`;
  the key / endpoint exists, revoke or rotate it). A key can create keys only within its own scopes and roles (403
  `scope_exceeds_key` / `role_exceeds_key` otherwise), and revoking a key revokes every key it created, transitively
  (`created_by_key`).
- Outbound webhooks to http or private addresses work only in `OWLETLY_ENV` dev / test with the simulator; a
  simulator-mode staging deployment refuses them (`unsafe_url`) like live. The same rule holds for **WooCommerce shop
  addresses** since 2026-12-05 (BUG-0699): `http://` or a private / loopback shop is refused at Start (422 `unsafe_url`)
  unless the simulator **and** `OWLETLY_ENV` dev / test.
- **The console on its own origin** (2026-12-05): when the console is served from another origin than the API
  (`VITE_OWLETLY_API_URL`), set **`OWLETLY_CORS_CREDENTIAL_ORIGINS`** on owletly-core to the console's exact origin(s)
  (`https://app.owletly.com`; comma separated; https in prod; `*` refused; unset in prod = none — the dev default
  `http://localhost:5173` never applies there). Only those origins get credentialed CORS, so connect's consent-binding
  cookie reaches the browser on Start and the owner is not asked to confirm each connection. Prefer the console and
  the API under one registrable domain (`app.` / `api.`): the cookie is then first-party. A console on another *site*
  gets a `SameSite=None; Secure` cookie, which browsers that block third-party cookies drop — those owners confirm in
  the console instead (safe, one more click). Symptom of a missing origin: every connection lands on
  `?connect=confirm`, and the browser console shows a CORS error on `POST /v1/connect/connections`.

## 12. Webhooks: registration, origin change, dead letters

- Changing `callback_base_url` re-registers WooCommerce and Shopify webhooks automatically (tick, within ~10 minutes;
  Owletly's subscriptions on the old origin are removed, other apps' are left alone). Force it per connection:
  `connect.ensure_webhooks {connection_id}`. `webhooks_url` on the connection shows the current target.
- Dead webhooks (`dead_webhooks` in health): `connect.replay_webhook`. The orders poll catches up anyway.

## 13. Kill switches

Module kill switch (all of connect; hooks answer 503 so platforms retry), platform flag `connect.<platform>.enabled`
(new connections refused, syncs paused, cursors kept), per connection `connect.kill_connection {connection_id, killed}`.

## 14. Limitations

See [module doc §13](../architecture/modules/connect.md): no live run yet; Shopify App Store install / token exchange
(F-1); Amazon SQS notifications; FBA stock reserved in Owletly on import; the Daraz create payload to confirm in the
console at F-4; Google wants landing pages on the merchant's verified domain (F-5). ~~Nothing warns before the Meta
Marketing API version expires~~ — since 2026-12-05 the daily check and closer's health warn at 90 / 30 / 7 days (§17).
A console on another *site* than the API binds consent only in browsers that accept third-party cookies (§11).

## 15. Catalog landing links (Meta catalog, Google)

- What the channel shows: `<callback_base_url>/public/v1/connect/l/<slug>?v=<variant id>` per variant — stable, never
  expires. Each visit gets that visitor's own checkout link (48 h, one unit of the variant) and a 303 to it;
  `connect.landing_links.visits` counts visits (crawlers included).
- A listing published before 2026-12-04 carries a single-use checkout link: the sweep `connect.landing_sweep` (every
  15 minutes) re-publishes it; force it per connection with `POST /v1/connect/connections/{id}/publish`.
- A shopper sees "This product is not available here any more" (410): the connection was disconnected or the product
  is gone; "checkout is not available right now" (503): checkout is killed or disabled for the workspace. 429: more
  than 60 visits a minute from one address.
- Changing `callback_base_url` changes every landing URL: re-publish the catalog connections afterwards.

## 16. "Sync now", listing jobs and the open platform's health

- **"Sync now" / `connect.resync_connection` while a sync runs** is not lost (2026-12-04): the stream runs once more
  right after the running one (one follow-up however many clicks); a stream waiting for a retry runs at once. If an
  owner says the click "did nothing", look at `GET /v1/connect/connections/{id}/runs` (trigger `manual` / `ops`).
- **Listing jobs** (AI listing writer for several products or with an LLM): `GET /v1/connect/listing-jobs/{id}` shows
  `done / total`, `failed` and per-product `errors`. A job stuck `running` after a worker crash resumes by itself (the
  platform job retries; finished products are skipped). `failed` with `listing_ai_disabled`: the flag was switched off.
- **Open platform health**: `GET /ops/v1/modules/connect` → `details.open_platform`: per workspace webhook endpoints
  failing / disabled (`problem_endpoints` shows the host only), deliveries pending / failed in 24 h, MCP requests,
  tool calls, errors, refusals and rate-limited requests over 24 h. A high `mcp_errors_24h` usually means an assistant
  calling with bad arguments or a key without rights (refusals) — the owner's to fix; a workspace's flood is held by
  the per-key limit (`mcp_rate_per_minute`) and, before authentication, by `mcp_ip_rate_per_minute` (global).

## 17. Meta: one app, data deletion requests

- **One Meta app**: `OWLETLY_META_APP_ID`, `OWLETLY_META_APP_SECRET` and `OWLETLY_META_VERIFY_TOKEN` in the server's
  `.env` (D-1676), plus the public configuration ids with `connect.set_app_extras {platform: meta_catalog, extra:
  {config_id, whatsapp_config_id}}` ([meta.md](../architecture/integrations/meta.md) §12 step 3). `GET /v1/connect/meta`
  → `app_source` must say `platform_env` (`closer_settings` = closer's own development `meta_app_id`, never ready without
  the environment's secret). closer, live, pulse and the catalog all read the one environment app for every workspace:
  since CRED-2 (2026-12-22) no settings layer carries a Meta app secret or verify token.
- **Data deletion requests** arrive at `/public/v1/closer/meta/data-deletion` (and `/deauthorize`); each has a
  confirmation code and a public status page `/public/v1/closer/meta/data-deletion/{code}`. `status: failed` (the
  page says "needs attention") = the erasure job ran out of attempts: read the job's `last_error` in ops
  (`closer.meta_data_deletion`), fix, retry the job. The person's catalog connection is **not** matched
  automatically: when the status page lists a workspace with a `meta_catalog` connection, disconnect it
  (`connect.disconnect_connection`) and note it in the privacy log. **Since 2026-12-05 the catalog is matched**: a
  meta_catalog connection keeps closer's HMAC of the Facebook user who granted it, and the erasure job flags that
  person's catalog connections for review (`catalog_flagged` on the request; `privacy_review` on the connection; the
  status page tells the person). **Since P2i (2026-12-07)** each flagged catalog is also disconnected at once
  (connect setting `meta_deletion_auto_disconnect`, default on — keep it on: the public data-deletion page and the status
  page say so) and the review is due within `meta_deletion_review_days` (7, at most what the public page promises). Review queue: `GET /ops/v1/connect/meta/data-deletions` (each request with its
  `catalog_reviews`) or `GET /ops/v1/connect/privacy-reviews`. Decide in one action:
  `connect.resolve_privacy_review {tenant_id, connection_id, decision: "disconnect" | "keep", reason}` — disconnect
  (usually; `catalog_management` revoked, credentials deleted, the hash cleared) or keep (the shop reconnected the
  catalog with another admin: the flag is cleared). Catalogs connected before 2026-12-05, or before a Meta app-secret
  rotation, carry no matching hash: match those by hand as before. Since 2026-12-05 (minor fixes) the hash is keyed
  with `OWLETLY_PII_PEPPER`, not the app secret, so **rotating the Meta app secret keeps matching** every catalog
  connected since; catalogs connected before keep an app-secret hash, matched while that secret is configured
  (`legacy_user_hash`). Before rotating the Meta app secret, have those shops reconnect their catalog (or note their
  connections for a manual match).
- 400 `invalid_signed_request` in the logs: a request not signed with Owletly's app secret (or the secret changed).
- **Version pin, once a year.** The pinned Meta version (v26.0) serves the Graph API (messaging, about two years) and
  the **Marketing API** (Conversions API, catalog `items_batch`, pulse insights: about 12-13 months; v24.0 expired
  2026-11-10, v25.0 expires 2027-02-23, v26.0 not announced — estimated 2027-07-29). Since 2026-12-05 Owletly warns:
  the daily job `closer.meta_api_versions` emits **`closer.meta_api_version.expiry_warned`** (and a `warn` log line)
  once per version, family and threshold — **90, 30 and 7 days** before the expiry and at it — and closer's health
  (`details.meta_api_versions`, ops → Modules → closer) lists every version in use with its expiry, days left and where
  it is configured; closer is **degraded** from 30 days before. On the 90-day notice: add Meta's newer version to the
  table (`metaapi/versions.go`, [meta.md §2](../architecture/integrations/meta.md)), move the pin in code, and move the
  platform-wide overrides (closer `graph_api_version` and `marketing_api_version`, pulse `meta_graph_api_version`, the
  `api_version` of `connect.set_app_extras` for `meta_catalog`). The settings refuse an unknown version and one
  whose announced expiry passed (400 naming the date and the newest version), so a workspace can no longer be set to
  a dead version; an override that expires later is reported (with a workspace count) by the health and the event.
  Symptoms of a missed move: CAPI events, catalog pushes and pulse ad spend fail together while messaging works.

## 18. Dev data hygiene (2026-12-04)

Agents' test runs leave data in the **dev** database; the demo tenant (`dhaka-threads`) is recreated by `make seed`.
- The probe workspace **`E2E Probe e2e-probe-26043`** (an agent's manual probe, 2026-12-04) was cleaned through the
  audited ops paths: its Facebook login erased by a live run of the Meta data deletion callback (confirmation code
  `JVFKRX365J4QAR6BEQWK`), both simulated connections disconnected (`connect.disconnect_connection`), its remaining
  Meta assets disconnected (`closer.meta_disconnect {all}`), its flag override `shield.auto_dispatch` cleared and the
  workspace archived (`PATCH /ops/v1/tenants/{id} {"status": "archived"}`). Clean any new probe the same way.
- The `E2E <scenario> <run>` workspaces are created by `make e2e` on purpose (each run uses fresh workspaces,
  [e2e.md](e2e.md)); they are not leftovers.
- Failed channel imports in the demo tenant whose order the simulator no longer has (it keeps orders in memory; a
  restart loses them) cannot be re-pulled: `retry_failed` skips them (verified 2026-12-04: attempts unchanged). On
  2026-12-04 the demo tenant has five, all created by agents' simulator probes after the seed: four `unlinked_listing`
  (Shopify `…-V-s4`, `…-V-s5`; Daraz `…-V-s1` twice) and one `invalid_tax` (Shopify `…-O-mx8rqegy-1`, tax 50.00 on a
  110.00 order "without amounts"). They were **left in place and documented**: the `invalid_tax` one was paid out by a
  posted simulator payout (`settled_payout_id` set), so deleting its order link would leave the Shopify clearing
  account's negative balance unexplained in books; the others are the demo's "link your listings" state. They
  disappear with a fresh dev database (`make down` + volume reset, `make migrate seed`). **2026-12-05:** a failed
  import can now be dismissed (§5: `POST /v1/connect/order-links/{id}/dismiss` or `connect.dismiss_import`); the
  `invalid_tax` shape of `…-O-mx8rqegy-1` (a ৳0 line, ৳60 shipping, ৳50 tax on top) imports now (sales
  `TestChannelTaxPartlyInShippingImports`), but that particular order can only be dismissed: the simulator of the time
  forgot it on restart.
- **Simulator persistence (2026-12-05).** The commerce simulator keeps its simulated channels across owletly-core
  restarts in dev: one JSON file per simulated account under `OWLETLY_SIM_STATE_DIR` (default `tmp/commerce-sim` under
  `services/core`, git-ignored; `""` = memory only; ignored in live mode and prod) plus the cursor epoch, written when an
  operation changes an account and on exit. Ready-to-ship, refunds and status changes find orders imported before a
  restart; published variants keep their prices. To reset the simulated channels: stop owletly-core, delete the
  directory (connections made before then rehydrate from their tokens with the seeded catalog, and the listings Owletly
  published come back from connect's links). The files hold simulated data only, never tokens. A core left running
  through the deletion (or alpha graduation) takes it as a purge since 2026-12-18 (BUG-0997): it locks the new
  `<dir>/.lock`, follows or starts the epoch, so connect's cursors restart from the beginning, and an account whose file
  is gone starts again from its seeded catalog instead of being written back.
  **Demo orders at ৳0 per line ("Rehydrated listing", BUG-0802, fixed 2026-12-05):** variants the simulator no longer
  knew had become price-0 stubs; files written before the `rehydrated` flag kept them unflagged, and a catalog pull had
  copied the stubs' title and price 0 into connect's links. Now a price-0 variant on a `…-L-r…` stub listing is a stub
  whatever its flag, a restored listing is named after its linked Owletly product (template name, variant labels), and
  a link re-read from a stub also takes the product's price (the link is repaired too). Nothing to do by hand: restart owletly-core; the first provider of each simulated connection
  restores it (core.log `connect: simulator listings restored from links`), and the next simulated order carries the
  real amounts. A listing restored by an earlier build may still be titled after one of its variants ("… (L)"):
  re-publish the product (`POST /v1/connect/connections/{id}/publish`) to put the template's name back.
  **`make seed` next to a running server (2026-12-05):** both processes share the directory safely — every simulator
  operation holds `<dir>/.lock` (flock), reads an account again when the other process changed it and writes it before
  releasing the lock, and both flush on exit. Before, the server kept a stale copy and overwrote the CLI's (published
  listings paused with `push_failed`, ready-to-ship answering 404). On a non-Unix machine run one process at a time.
- **Old E2E workspaces**: `owletly dev prune-e2e --older-than=7` ([e2e.md](e2e.md) §3; dev only, name + slug pattern).

## 19. Reconnecting a connection (2026-12-05)

`POST /v1/connect/connections/{id}/reconnect` (console: the connection's "Reconnect" button) renews a connection's
credentials **in place**: the same connection id, listing links, settings, sync cursors, order links, payouts and crm
contacts. It is the answer to `reconnect_required`, `app_uninstalled` and an expiring login (Meta catalog).
- OAuth platforms: the owner goes through the platform's consent again; the callback accepts only the **same platform
  account** (Shopify shop domain case-insensitively, every other account id exactly). Signing in to another account
  lands on `?connect=error&code=account_mismatch&connection=<id>` and changes nothing — connect that account as a new
  connection instead. Success: `?connect=reconnected`, status `active` (an owner's pause stays paused), errors and
  failure counters cleared, `reconnected_at` set, catalog and orders pulled, webhooks registered again; audited
  `connect.connection.reconnected`.
- Pasted-key platforms (Whop): `{"api_key": "…"}` — a key of the same business; the old key can then be revoked in
  Whop's dashboard.
- Disconnected connections cannot be reconnected (409 `connection_disconnected`): disconnecting already erased their
  channel-only buyers; connect the account again. Signing in to the **same account** in the same workspace brings the
  disconnected connection back (2026-12-05: same id, order links, listings, payouts, clearing account) — its open orders
  are status-synced, never imported a second time. Before that fix, an account connected again re-imported every open
  order of the last 30 days: look for two sales orders with the same `source.marketplace.external_order_id` on two
  connections of one account and cancel the newer one.
- Simulator: the TEST consent page offers "Sign in to the same account" (default) and "a different simulated account"
  (to see the refusal).

## 20. Ops read views (what to look at first)

All under `/ops/v1`, read-only, every workspace read audited with your access reason (pass `?reason=INC-…`):
- **A shop says a channel stopped syncing**: `GET /tenants/{tid}/connect/connections` (disconnected ones included) →
  `…/connections/{cid}` (health, counts, `last_error_code`) → `…/{cid}/runs?status=failed` (the error text) →
  `…/{cid}/webhooks?status=failed` / `…/{cid}/dead-letters` (replay with `connect.replay_webhook`, retry a dead job with
  `POST /jobs/{id}/retry`).
- **Going live / a secret rotated**: `GET /connect/platforms` (live adapter registered? flag? app configured?),
  `GET /credentials` (which `OWLETLY_<PLATFORM>_*` variables the environment holds) and
  `GET /connect/app-credentials` (`source: platform_env` = the environment's app, each secret with its variable name
  and hint; `source: none` = not set — a half-set section lists the missing variable in `env`).
- **Meta**: `GET /tenants/{tid}/connect/meta` (token expiry, subscription and WhatsApp registration state per asset),
  `GET /connect/meta/data-deletions` (requests and the catalogs they flagged).
- **API keys of a workspace**: `GET /tenants/{tid}/api-keys` (prefix, scopes, last used, revoked).
- **Which workspaces have a platform / errors across workspaces** (2026-12-05): `GET /connect/connections?platform=&status=`
  (every workspace, disconnected included; ids, status, last error code, kill switch, failed imports; not audited:
  no workspace data). Then the audited workspace reads above.
- **Failed imports the owner wants gone**: `GET /tenants/{tid}/connect/connections/{cid}/order-links` (failed by
  default) → `connect.dismiss_import {order_link_id, reason}`. In the ops console: *Connect → Connections*, the
  connection's drawer, tab **Imports** (failed imports with their error; *Dismiss…* asks for a reason the owner sees in
  Apps & channels; the read and the action are audited). The *Connections* table shows each connection's failed
  imports, and *Status: Disconnected* lists every workspace's disconnected connections without a workspace read.

## 21. Rolling deploys: deploy order and old workers (BUG-0657, 2026-12-05)

A release that adds keys to a stored JSON document (run 5: sales' `source.marketplace`) can lose them while the old
release still runs: an old worker re-saves a row with its older structs and drops what it does not know. Since
2026-12-05 sales keeps unknown `source` keys (`TestSourceKeepsUnknownKeys`), and an **old process steps aside**:

- **Readiness.** Every owletly-core process checks `platform.schema_migrations` against the migrations it embeds
  (`migrate.Unknown`). A database migrated by a **newer** release makes the old process **not ready** (`/readyz`
  component `schema` down, "the database schema is newer than this binary (sales 0007_…): this is an old process of
  a rolling deploy"), so the load balancer drains it. It still answers requests already routed to it.
- **Workers.** An old worker **refuses to start** against a newer schema, and a running one re-checks every 30 s and
  **stops** (exits with that error) once the new release has migrated — it no longer takes jobs or events, so it
  cannot re-save rows with older structs. A process started with `--role=all` (development, a single-process
  deployment) stops entirely (its API with it): start the new release.

**Deploy order (every release):**

1. Build and push the new image.
2. Run **`owletly migrate up`** once (the migrations are forward-only and additive: the old release keeps working on
   the new schema for the few seconds until its processes step aside; nothing it needs is dropped).
3. Start the new **workers** and **API servers** (any order); wait for `/readyz` ok on the new ones.
4. The old processes go unready / stop by themselves within 30 s; stop them (or let the orchestrator replace them).
   Do not restart an old image after step 2: it refuses to run its worker.
5. Check: no `worker: refusing to start` / `schema is newer than this binary` in the logs of the **new** release (that
   would mean the new image is older than the database — wrong tag).

Rollback: the migrations are additive, so roll back by deploying the previous image **and** keeping the database; the
previous image's workers will refuse to start (the schema is ahead). Roll forward with a fix instead, or, if a rollback
is unavoidable, have an engineer confirm that the newer migrations are additive and remove their rows from
`platform.schema_migrations` by hand (the schema objects stay) — never drop the new columns.

The check counts every applied migration this binary does not embed, a new module's included. So a release that
**removes** a module must also delete that module's rows from `platform.schema_migrations` (in its own migration),
or every process of that release would refuse to run its worker.

Development: `make migrate` while an old owletly-core runs stops it within 30 s with the same message (it is the old
process now); rebuild (`make build`, or the binary you run) and start it again. Tests:
`TestOldProcessStepsAsideWhenTheSchemaIsNewer` (app), `TestUnknownMigrationsMeanANewerRelease` (migrate).

## 22. Alpha Phase 2 operations (2026-12-07)

Details: [modules/connect.md](../architecture/modules/connect.md) §15.

| Situation | What to do |
|---|---|
| A Meta data deletion request disconnected a shop's catalog | The owner was told and reconnects in one click (same catalog → same connection). Review it before `due_at` (`GET /ops/v1/connect/privacy-reviews`, `overdue`); close with `connect.resolve_privacy_review {connection_id, decision: disconnect \| keep, reason}`. To decide by hand again, set `meta_deletion_auto_disconnect` false |
| An owner asked to dismiss a failed import the channel may have paid out | List the open requests of every workspace: `connect.list_dismiss_requests` (global). The order link carries `dismiss_requested_at / _by / dismiss_request_reason`. Check the channel's payouts; dismiss with `connect.dismiss_import {order_link_id, reason}` or leave it for a retry |
| A store was sold / re-registered and must move to another account | `connect.allow_account_move {connection_id, reason, hours}` (≤ 72); the owner reconnects with the other account (Shopify / WooCommerce: `reconnect {shop_domain}`) within the window |
| A merchant asked for help connecting a shop ("assist me") | `connect.list_assist_requests {status: open}`, then `connect.handle_assist_request {request_id, status, note}` (the merchant sees the note). To connect a WooCommerce shop for them by hand, switch the workspace's `woocommerce_shop_code` off for the session and back on afterwards |
| Two channels sold the last unit | Automatic on Shopify / WooCommerce (cancel AND refund on the channel); Daraz, Amazon and Whop wait for the owner (`GET /v1/connect/last-unit?status=pending_approval`). Flag `connect.last_unit_auto_cancel` off sends every losing order to the owner. Tie window, channel order and auto-cancel channels are settings; do not list a channel whose adapter cannot cancel and refund (Whop, Daraz, Amazon): it would only be handed back |
| A last-unit decision is `failed` | Owletly could not cancel the losing order on its channel (refused; no cancel API; a WooCommerce gateway without API refunds) and cancelled nothing, not even in Owletly; the owner was told to cancel and refund it on the channel. Once done, the owner (or support with them) approves it: `POST /v1/connect/last-unit/{id}/approve` records it (`by_hand`). Never cancel the Owletly order alone while the buyer's payment is still with the channel |
| A gateway settlement did not book | Across workspaces: `connect.list_reconciliation_items {status: open}` (global). In the workspace (owner / accountant): `GET /v1/connect/reconciliation?status=open`: accept, ignore or retry; `POST /v1/connect/settlements/{id}/rerun` after fixing the cause (a failed import, an unrecorded refund) |
| Automatic supplier orders must stop | Flag `connect.sourcing_auto_order` off (per workspace or globally): every supplier order waits for the owner again |

