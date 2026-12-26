# Shopify — live adapter for Owletly connect (integration research and adapter notes)

> Status: **Living** · Owner: `connect` module team · Written 2026-12-04 with the adapter · **Research, not legal advice**
> Decisions: [ADR-0025](../../adr/0025-owletly-connect-commerce-platforms.md) (D-739..D-746), D-587 (Owletly never holds buyer money), D-743 (official APIs only)
> Code: `services/core/internal/integrations/commerce/shopify.go` (+ shared helpers in `shopify_common.go`) · Contract tests: `shopify_test.go`, fixtures `testdata/shopify/`
> Module: [`modules/connect.md`](../modules/connect.md) · Founders' gate: **F-1** (App Store billing model)
>
> Source tags: **[P]** = Shopify's own documentation (section 12, accessed 2026-12-04); **[U]** = unconfirmed or inferred by us. Nothing here has run against a real shop:
> every contract test replays documented request and response shapes against an `httptest` server.

Contents: 1 Summary · 2 What is synced · 3 API version · 4 Connect flow and scopes · 5 Webhooks · 6 Status mapping · 7 Money and payouts · 8 Rate limits and errors ·
9 Security · 10 Going live · 11 Known limits · 12 Sources

---

## 1. Summary

1. **Auth.** OAuth authorization code grant for an **expiring offline token** (`expiring=1`): 1 hour access token, 90-day refresh token, both rotated on every refresh.
   Apps created on or after 2026-12-01 must use expiring offline tokens; public apps since 2026-04-01; public apps still on non-expiring tokens are delisted
   2027-01-01 and rejected from 2027-04-01 [P: S2]. Owletly's app is new, so it is built expiring from day one; connect refreshes 10 minutes before expiry.
2. **API.** GraphQL Admin API only (no REST), pinned to **2026-10**, the latest stable version on 2026-12-04, supported until 2027-10-16 [P: S3]. Operators can pin
   another version per platform (`AppCredentials.APIVersion`, set with `connect.set_app_extras`).
3. **Leaders (ADR-0025 §2).** Owletly leads stock (absolute `available` sets) and, by default, the catalog; Shopify leads orders and Shopify Payments payouts.
4. **Money.** Owletly never collects. A Shopify order paid online is `platform_collected` (recorded, never held); a cash-on-delivery order is collected by the
   merchant's courier through Owletly's courier booking.

## 2. What is synced, and in which direction

| Data | Direction | Calls | Notes |
|---|---|---|---|
| Shop | ← | `shop { name myshopifyDomain currencyCode ianaTimezone billingAddress }` | account id = the `*.myshopify.com` domain (webhooks route on `X-Shopify-Shop-Domain`) |
| Catalog | ⇄ | `products(sortKey: ID, query: "updated_at:>=…")` with variants and media; create `productSet(synchronous: true)`; update `productUpdate` + `productVariantsBulkUpdate` / `productVariantsBulkCreate` | a retried create finds the product by SKU (`productVariants(query: "sku:…")`); an update never deletes a variant added on Shopify; Owletly's ids are stored in the `owletly.ref` metafield |
| Listing status | → | `productUpdate(product: {id, status})` | paused = `DRAFT`, active = `ACTIVE` |
| Stock | → | `inventorySetQuantities` with `@idempotent(key:)`, `name: "available"`, `reason: "correction"`, `changeFromQuantity: null` | absolute set (Owletly leads); the primary location (`location { id }`) unless connect maps channel locations; ≤ 100 per call; a refused item is reported per variant and the rest of the (atomic) batch is sent again once |
| Orders | ← | `orders(sortKey: ID, query: "updated_at:>='…'")`, `order(id:)` | see §6; line discounts include Shopify's order-level allocations |
| Fulfillment | → | `order.fulfillmentOrders` then `fulfillmentCreate` with `trackingInfo {company, number, url}` | idempotent: a retry with the same tracking number returns the existing fulfillment; a subset of lines is fulfilled through `fulfillmentOrderLineItems` |
| Payouts | ← | `shopifyPaymentsAccount.payouts(query: "issued_at:>='…'")` | **PAID** payouts only (§7); `null` account (no Shopify Payments, every Bangladeshi shop) = empty |
| Disconnect | → | `appUninstall` | the token dies and Shopify deletes our webhook subscriptions |

## 3. API version

`2026-10` (constant `shopifyAPIVersion`, also `Profile.APIVersion`). Endpoint `https://{shop}/admin/api/2026-10/graphql.json`, header `X-Shopify-Access-Token` [P: S4].
Shopify releases quarterly; each version is supported at least 12 months [P: S3]. **Upgrade by 2027-10**: re-run the contract tests against the new version's documented shapes,
then change the constant (or pin with `connect.set_app_extras`). Version-sensitive points used here: `inventorySetQuantities` needs `@idempotent` and
`changeFromQuantity` since 2026-04 [P: S5]; `ProductVariantSetInput.barcode` is deprecated in favour of `barcodes` [P: S6].

## 4. Connect flow and scopes

1. The owner enters the shop (`dhaka-threads` or `dhaka-threads.myshopify.com`); connect validates it against `^[a-zA-Z0-9][a-zA-Z0-9\-]*\.myshopify\.com$` [P: S1].
2. Consent URL: `https://{shop}/admin/oauth/authorize?client_id=…&scope=<comma list>&redirect_uri=<callback_base_url>/public/v1/connect/oauth/callback&state=<256-bit>`.
3. Callback checks, **before any network call**: the hex HMAC-SHA256 of the query (every parameter except `hmac`, sorted, `k=v` joined by `&`, client secret) in
   constant time; the shop domain format **and** that it is the shop the owner started with; the state (connect's hashed single-use state, plus the query's `state`);
   the signed `timestamp` within 1 hour [P: S1].
4. Token: `POST https://{shop}/admin/oauth/access_token` JSON `{client_id, client_secret, code, expiring: 1}` → `{access_token, scope, expires_in: 3600,
   refresh_token, refresh_token_expires_in: 7776000}`. Refresh: same endpoint, `{client_id, client_secret, grant_type: "refresh_token", refresh_token}`; both tokens
   rotate [P: S1, S2]. A refused refresh puts the connection in `error` (`reconnect_required`). Because the refresh token rotates, connect serialises refreshes
   per connection (advisory lock, credential read again under it; 2026-12-05): two jobs never spend the same refresh token, and a refusal marks the connection
   only when the refused token is still the stored one.

Scopes requested (profile + adapter): `read_products`, `write_products`, `read_inventory`, `write_inventory`, `read_orders`, `write_fulfillments`,
`read_merchant_managed_fulfillment_orders`, `write_merchant_managed_fulfillment_orders`, `read_shopify_payments_payouts`, `read_customers`, plus **`read_locations`**
(added by the adapter: setting stock needs a location id; the profile in `provider.go` lacks it — reported). Orders older than 60 days need `read_all_orders`, which
Owletly does not request (the first backfill is 30 days).

## 5. Webhooks

Declared in the app configuration (`shopify.app.toml`, `[webhooks] api_version = "2026-10"`), delivered to `https://<public origin>/hooks/connect/shopify`:

| Topic | Normalised | Object |
|---|---|---|
| `orders/create` | `order.created` | order GID |
| `orders/updated`, `orders/paid`, `orders/fulfilled`, `orders/edited` | `order.updated` | order GID |
| `orders/cancelled` | `order.cancelled` | order GID |
| `products/create`, `products/update` / `products/delete` | `listing.updated` / `listing.deleted` | product GID |
| `inventory_levels/update` | `inventory.updated` | inventory item GID (connect re-pulls the catalog; Owletly stays the stock leader) |
| `app/uninstalled` | `app.uninstalled` | — (connect deletes the credentials and marks the connection `error`) |
| `customers/data_request`, `customers/redact`, `shop/redact` (**mandatory compliance topics**, `compliance_topics` in the toml) | `customer.data_request`, `customer.redact`, `shop.redact` | customer GID / — |

Verification [P: S7]: `X-Shopify-Hmac-Sha256` = base64(HMAC-SHA256(raw body, **app client secret**)), compared in constant time before the body is parsed; any of the
secrets connect passes verifies (rotation). A compliance payload's `shop_domain` must equal `X-Shopify-Shop-Domain`. Idempotency key: `X-Shopify-Webhook-Id`
(then `X-Shopify-Event-Id`, then the body hash). **Replay window:** Shopify retries a failed delivery 8 times over 4 hours with the original `X-Shopify-Triggered-At`
[P: S7], so the window on that (unsigned) header is the 4-hour retry horizon plus 15 minutes, not the 5-minute default; replay safety comes from the body signature,
the inbox's idempotency and connect's rule that a webhook is a hint (the object is pulled again). A refused webhook answers 401, as the compliance documentation requires
[P: S8].

Compliance obligations: answer 200 and act within **30 days**. `shop/redact` arrives 48 hours after uninstall [P: S8]. connect stores no buyer PII of its own and
records a **privacy request** (run 2) from the payload, ids only (`DecodePrivacy`: orders as GIDs, the customer GID; email and phone never leave the adapter), and acts
on it: customers/redact and shop/redact erase the orders' customer data in sales (`OrderRedaction`) and the contacts that came only from Shopify in crm
(`ChannelContactErasure`); customers/data_request is exported for the owner (`GET /v1/connect/privacy/{id}/export`). Runbook: [`runbooks/connect.md`](../../runbooks/connect.md) §9.
The three compliance topics reach **every** Owletly connection of the shop, in every workspace and **disconnected ones included** (2026-12-05 review:
Owletly's own disconnect uninstalls the app, so shop/redact always arrives after the connection is disconnected, and was answered 200 "ignored"); a shop/redact
redacts every order of the shop. `app/uninstalled` is recorded on the shop's most recent connection. A compliance webhook for a shop Owletly never connected is
acknowledged and logged.

## 6. Status mapping (Shopify → Owletly)

Order status, first match wins:

| Shopify | Owletly `status` |
|---|---|
| `cancelledAt` set and `displayFinancialStatus = REFUNDED` | `refunded` |
| `cancelledAt` set | `cancelled` (`cancel_reason` lower-cased) |
| `displayFinancialStatus = REFUNDED` | `refunded` |
| `displayFinancialStatus` `VOIDED` / `EXPIRED` | `cancelled` |
| `displayFulfillmentStatus = FULFILLED` (all fulfillments `DELIVERED`) | `shipped` (`delivered`) |
| `displayFulfillmentStatus` `PARTIALLY_FULFILLED` / `IN_PROGRESS` / `PENDING_FULFILLMENT` / `OPEN` | `processing` |
| `displayFulfillmentStatus = RESTOCKED` | `returned` |
| `PAID` / `PARTIALLY_REFUNDED`, or a cash-on-delivery gateway | `paid` (ready to fulfil) |
| anything else (`PENDING`, `AUTHORIZED`, `PARTIALLY_PAID`, …) | `pending` |

Payment status: `PAID` → `paid`; `PARTIALLY_REFUNDED` → `partially_refunded`; `REFUNDED` → `refunded`; otherwise `cod` for a cash-on-delivery gateway, else `pending`. `totalRefundedSet` → `ExternalOrder.Refunded` (2026-12-05): connect books each partial refund per order (the payment refunded out of clearing, the order lowered before dispatch or its invoice credited after; connect module doc §2 Money). A partially refunded order is still a paid order (its money is recorded).
**Platform collected** = the gateway is not cash on delivery ("Cash on Delivery (COD)", `cod`, `cash_on_delivery`). Bangladeshi Shopify shops cannot use Shopify Payments
[U]; prepaid orders there go through gateway apps (bKash, SSLCOMMERZ) or manual methods, and are still `platform_collected` because Owletly's courier must not collect
them again. That money sits in the connection's clearing account until the gateway pays the merchant: the clearing view (`GET /v1/connect/clearing`) shows it aged and by
gateway, and the owner books the gateway's settlement with `POST /v1/connect/connections/{id}/clearing/settle` (run 2). Shopify's transaction fee for third-party
gateways is billed on the Shopify invoice, not deducted from the order money, so `ExternalOrder.ChannelFee` stays 0 (Shopify Payments fees arrive in the payout).

**Webhook subscriptions (run 2).** Besides the compliance topics (app configuration only), connect registers shop-level subscriptions through
`webhookSubscriptionCreate` (`WebhookSubscriptionInput.uri`, GraphQL Admin API 2026-10) for ORDERS_CREATE, ORDERS_UPDATED, ORDERS_CANCELLED, PRODUCTS_UPDATE,
PRODUCTS_DELETE, INVENTORY_LEVELS_UPDATE and APP_UNINSTALLED on `<callback_base_url>/hooks/connect/shopify`; Owletly's subscriptions on another origin are deleted
(`webhookSubscriptionDelete`). Declare only the compliance topics in `shopify.app.toml` to avoid duplicate deliveries (the inbox dedupes per webhook id; processing is
idempotent anyway). `read_locations` is part of the profile's scopes (run 2).

Fulfillment `displayStatus`: `DELIVERED` → delivered; `CANCELED` / `FAILURE` / `LABEL_VOIDED` → cancelled; `LABEL_*` / `SUBMITTED` / `CONFIRMED` / `READY_FOR_PICKUP` →
pending; otherwise shipped. Listing status: `ACTIVE` → active, `DRAFT` → draft, `ARCHIVED` → archived, anything else (`UNLISTED`) → paused.

**First backfill and history.** The first orders scan reads 30 days. Orders already **closed** (shipped, delivered, cancelled, returned or refunded) before the
connection's first scan began are history: they already moved stock and money outside Owletly and are never imported, even when a later scan re-reads them at a
boundary (the cursor keeps that instant). Open orders import, and an order that closes after the connection started flows normally. Payouts issued before the
connection are skipped too.

**Totals.** Unit price = `originalUnitPriceSet`, line discount = `totalDiscountSet` (includes order-level allocations), shipping = `totalShippingPriceSet`, tax =
`totalTaxSet`, total = `totalPriceSet`. What does not add up is reconciled against the authoritative total: a shortfall (an unallocated shipping discount) becomes
order discount, an excess (tips, duties) becomes shipping (`balanceOrder`). Amounts are parsed from decimal strings into integer minor units (never floats).

**Protected customer data.** Without Level 2 approval Shopify returns name, email, phone and address as `null` with a field-level `ACCESS_DENIED` error and HTTP 200
[P: S9]. The adapter accepts such a partial answer (only when every error is a field-level denial and data is present); the buyer then reads as `masked` and the order
still imports.

## 7. Money and payouts (Shopify Payments)

Only payouts with status **PAID** are returned; `SCHEDULED` / `IN_TRANSIT` hold the next scan at their issue date so books only ever sees money that reached the bank;
`FAILED` / `CANCELED` are skipped. Mapping: gross = `chargesGross`; fees = `chargesFee + refundsFee + adjustmentsFee + reservedFundsFee + retriedPayoutsFee`;
refunds = |`refundsFeeGross`|; adjustments = net − (gross − fees − refunds) (adjustments, reserves, retried payouts); net = `net` (negated for a `WITHDRAWAL`).
`Payout.Validate()` therefore always holds and net is exactly the bank amount.

## 8. Rate limits and errors

GraphQL cost buckets: Standard 100 points/s, Advanced 200, Plus 1,000, Enterprise 2,000 restore rate; single query max cost 1,000 [P: S10]. Every answer's
`extensions.cost.throttleStatus {maximumAvailable, currentlyAvailable, restoreRate}` is remembered; a `THROTTLED` error becomes `*RateLimitError` with
RetryAfter = (requested − available) / restoreRate, and while the projected bucket is below max(50, last query cost) the adapter refuses the next call up front
(connect defers the job; no busy retry). HTTP 429 / 503 + Retry-After → `*RateLimitError`; 5xx and transport errors → retryable; 401 → `channel_unauthorized`
(reconnect); 403 / `ACCESS_DENIED` without data → `channel_scope_missing`; 402 / 404 / 423 → `shop_unavailable` (frozen, closed or locked shop); `userErrors` →
`shopify_user_error` (422). Error messages never contain the token.

## 9. Security

The access and refresh tokens are sealed by the vault (connect); the adapter never logs them and never puts them in errors. Callback HMAC and webhook HMAC are
compared with `hmac.Equal`. The shop domain is validated at every entry (consent, callback, provider construction), so the token is only ever sent to a
`*.myshopify.com` host. Platform data serves the merchant only and is **never used to train models** (Shopify API terms of 2026-02-27, ADR-0025 §5, D-746).

## 10. Going live (team checklist)

1. **Partner account** and an app in the Shopify Dev Dashboard; app URLs: redirect `<callback_base_url>/public/v1/connect/oauth/callback`, webhooks
   `https://<public origin>/hooks/connect/shopify` (topics of §5 and the three `compliance_topics` in `shopify.app.toml`, `api_version = "2026-10"`).
2. **Founders' question F-1:** App Store apps must charge through a Shopify-provided billing solution (Shopify App Pricing or the Billing API) [P: S11]; off-platform
   billing is not allowed in the App Store (ADR-0025). Decide: list Owletly in the App Store and bill Shopify merchants through Shopify, or distribute unlisted
   (custom / direct install) and keep Owletly's own billing.
3. **Protected customer data** request in the Dev Dashboard (Level 2 for name, phone, address; data-protection review) [P: S9]. Until it is granted, buyers are masked
   (orders still import; Owletly's courier booking then lacks the phone).
4. **App review** for a public listing (mandatory compliance webhooks verified, uninstall clean-up, no AI training on merchant data per the 2026-02-27 API terms).
5. Operators: put the app in the server's `.env` — `OWLETLY_SHOPIFY_CLIENT_ID`, `OWLETLY_SHOPIFY_CLIENT_SECRET` (D-1676; `deploy/prod/.env.example` §5.7, `gen-secrets.sh --check`, restart
   `core-api` and `core-worker`; the client secret also signs Shopify's webhooks, so no separate webhook variable), optionally pin a version with `connect.set_app_extras`
   (`api_version`), set `callback_base_url` to the public https origin, then switch `connect.shopify.enabled` on (live mode).
6. Before the first live shop: run one development store end to end (install, publish a product, set stock, place a test order, fulfil it, uninstall) and record the
   real request ids in this document.

## 11. Known limits

- App Store-initiated installs (the merchant starts from the Shopify App Store / admin, Shopify calls the app URL first) and embedded-app token exchange are not
  supported: connect only knows owner-initiated connects from the Owletly console. Needed before an App Store listing (reported gap).
- More than 100 variants per product are truncated (`first: 100`). Orders with more than 100 line items are read completely (follow-up pages of 250 through
  `order.lineItems(after:)`, 2026-12-05); an order whose lines still cannot all be read is refused with an item error (`LinesIncomplete`) and retried, never
  imported with the gap booked as shipping.
- Multi-location: one push per location only when connect's `location_map` names Shopify location GIDs; otherwise the primary location. A variant not stocked at
  the location is reported permanent (`inventoryActivate` is not called).
- An update cannot add new option *names* to an existing product (Shopify's option structure is edited on Shopify).
- Shopify Payments payouts are statement-level: lines are not matched to individual orders (ADR gap). Other gateways' settlements are outside Shopify.
- `read_all_orders` is not requested: orders older than 60 days cannot be pulled.

## 12. Sources (accessed 2026-12-04)

- S1 Authorization code grant — https://shopify.dev/docs/apps/build/authentication-authorization/access-tokens/authorization-code-grant
- S2 Offline access tokens (expiring tokens, dates, lifetimes) — https://shopify.dev/docs/apps/build/authentication-authorization/access-tokens/offline-access-tokens ;
  refresh request — https://shopify.dev/docs/apps/build/authentication-authorization/manage-credentials
- S3 API versioning and release schedule — https://shopify.dev/docs/api/usage/versioning
- S4 GraphQL Admin API 2026-10 — https://shopify.dev/docs/api/admin-graphql/2026-10 (queries `orders`, `order`, `products`, `productVariants`, `location`, `nodes`,
  `shopifyPaymentsAccount`; mutations `productSet`, `productUpdate`, `productVariantsBulkUpdate`, `productVariantsBulkCreate`, `fulfillmentCreate`, `appUninstall`)
- S5 `inventorySetQuantities` — https://shopify.dev/docs/api/admin-graphql/2026-10/mutations/inventorySetQuantities
- S6 `ProductVariantSetInput`, `BarcodeInput` — https://shopify.dev/docs/api/admin-graphql/2026-10/input-objects/ProductVariantSetInput
- S7 HTTPS webhook delivery and verification — https://shopify.dev/docs/apps/build/webhooks/subscribe/https
- S8 Privacy law compliance webhooks — https://shopify.dev/docs/apps/build/compliance/privacy-law-compliance
- S9 Protected customer data — https://shopify.dev/docs/apps/launch/protected-customer-data
- S10 GraphQL Admin API rate limits — https://shopify.dev/docs/apps/build/apis/graphql-admin/rate-limits
- S11 App Store billing — https://shopify.dev/docs/apps/launch/billing ; uninstall API — https://shopify.dev/docs/apps/build/authentication-authorization/app-installation/uninstall-app-api-request
