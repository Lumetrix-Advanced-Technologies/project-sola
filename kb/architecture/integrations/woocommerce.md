# WooCommerce — live adapter for Owletly connect (integration research and adapter notes)

> Status: **Living** · Owner: `connect` module team · Written 2026-12-04 with the adapter · **Research, not legal advice**
> Decisions: [ADR-0025](../../adr/0025-owletly-connect-commerce-platforms.md) (D-739..D-746), D-587 (Owletly never holds buyer money), D-743 (official APIs only)
> Code: `services/core/internal/integrations/commerce/woocommerce.go` (+ shared helpers in `shopify_common.go`) · Contract tests: `woocommerce_test.go`, fixtures
> `testdata/woocommerce/` · Module: [`modules/connect.md`](../modules/connect.md) · Live gate: **none** beyond an HTTPS shop (ADR-0025 §3)
>
> Source tags: **[P]** = WooCommerce's own documentation (section 11, accessed 2026-12-04); **[U]** = unconfirmed or inferred by us. Nothing here has run against a real
> shop: every contract test replays documented request and response shapes against an `httptest` server.

Contents: 1 Summary · 2 What is synced · 3 API version · 4 Connect flow · 5 Webhooks · 6 Status mapping · 7 Money · 8 Rate limits and errors · 9 Security (SSRF) ·
10 Going live · 11 Known limits · 12 Sources

---

## 1. Summary

1. **Why it matters in Bangladesh.** Many Bangladeshi small brands run their own WordPress + WooCommerce shop with cash on delivery, bKash and SSLCOMMERZ plugins.
   WooCommerce needs no app review: any shop owner can connect today.
2. **Auth.** The application key grant `/wc-auth/v1/authorize`: the owner approves in wp-admin and the shop POSTs a consumer key and secret to Owletly's callback
   [P: W1]. Keys do not expire; they are sealed by the vault.
3. **API.** REST API **v3** (`/wp-json/wc/v3`), HTTP Basic auth over HTTPS [P: W1]. Requires WooCommerce 3.5+, WordPress 4.4+ and pretty permalinks [P: W1];
   the incremental order scan uses `modified_after`, available from WooCommerce **5.8** [U: older shops ignore the filter, which only costs re-reads].
4. **Merchant-supplied URL.** The shop URL is the owner's input, so every request goes through the SSRF guard (§9).

## 2. What is synced, and in which direction

| Data | Direction | Calls | Notes |
|---|---|---|---|
| Shop | ← | `GET /wp-json/` (name, informational), `GET /wp-json/wc/v3/settings/general` (currency, country) | account id = lower-case host + path of the URL the owner entered (`shop.example.com/store`) |
| Catalog | ⇄ | `GET /products?orderby=id&order=asc&page=` (+ `modified_after`), `GET /products/<id>/variations`; `POST /products`, `PUT /products/<id>`, `POST /products/<id>/variations/batch` | one variant without options = **simple** product, otherwise **variable** with attributes; a retried create finds the product by SKU (simple) or by title + `_owletly_ref` meta (variable); variations added on WooCommerce are never deleted |
| Listing status | → | `PUT /products/<id> {status}` | paused = `private` (not purchasable, kept), active = `publish` |
| Stock | → | `POST /products/batch` (simple) and `POST /products/<parent>/variations/batch` (`manage_stock: true, stock_quantity`) | ≤ 100 per call; per-item errors from the batch answer; one stock location (a `location_id` is refused) |
| Orders | ← | `GET /orders?modified_after=&dates_are_gmt=true&orderby=id&order=asc&per_page=&page=`, `GET /orders/<id>` | pages until `X-WP-TotalPages` [P: W2] |
| Fulfillment | → | `POST /orders/<id>/notes {note, customer_note}`, `PUT /orders/<id> {status: "completed", meta_data}` | the note carries carrier, tracking number and link (visible to the buyer when notify is on); idempotent through the `_owletly_fulfillment_ref` meta |
| Webhooks | → | `GET/POST /webhooks`, `DELETE /webhooks/<id>?force=true` | created on connect, deleted on disconnect (§5) |

Variant ids: a simple product is its own variant (`"93"`); a variation is `"<product>:<variation>"` (`"22:23"`), because the stock push needs the parent.

## 3. API version

`wc/v3` (`Profile.APIVersion`). Fields used: products (`id, name, type, status, description, sku, price, regular_price, sale_price, manage_stock, stock_quantity,
images, attributes, meta_data, date_modified_gmt, permalink`), orders (`id, number, status, currency, date_created_gmt, date_modified_gmt, date_paid_gmt,
shipping_total, total_tax, total, customer_id, customer_note, payment_method, billing, shipping, line_items, refunds, meta_data`) [P: W2, W3].

## 4. Connect flow (key grant)

1. The owner enters the shop URL; connect validates it (`ValidateMerchantURL`: https, public address).
2. Consent URL: `https://<shop>/wc-auth/v1/authorize?app_name=<client id, "Owletly" by default (D-1081)>&scope=read_write&user_id=<state>&return_url=<callback>?state=<state>&callback_url=<callback>`.
   `callback_url` **must be https** [P: W1]: with the default `callback_base_url` (`http://localhost:5173`) the adapter refuses (`callback_not_https`).
3. The shop POSTs `{"key_id": 1, "user_id": "<state>", "consumer_key": "ck_…", "consumer_secret": "cs_…", "key_permissions": "read_write"}` to the callback
   (server to server) [P: W1]; connect finds the state in `user_id`. The adapter checks the state, the `ck_` / `cs_` shapes and `read_write`, then **proves the keys
   against the shop the owner named** (`GET settings/general` with Basic auth) before accepting them: a forged POST with someone else's keys fails.
   Since run 5 (2026-12-05, consent binding, [security.md §3.7](../security.md)) the accepted keys are **kept pending**,
   sealed on the state — no connection yet — and the POST answers 200; a refused POST answers 422 with the code, which
   WooCommerce shows the shop owner (it then does not send the browser back).
4. The browser returns to `return_url` with `success=1|0&user_id=` [P: W1]. The **first** return settles the request:
   the browser that started it (its binding cookie) gets the connection at once (`?connect=connected`); any other
   browser gets `?connect=confirm&confirm=<token>` and the starter confirms in the console; a later return is refused
   (`state_used`). `success=0` → `access_denied`.
5. Owletly's webhooks are created once the connection exists (best effort; a failure leaves the connection on polling).

### 4.1 Shop code (self-serve, 2026-12-07; NEW-22, CF-17)

Once the keys arrive, Owletly creates a **disabled** webhook named "Owletly verification code NNNNNNNN"
(`POST /wp-json/wc/v3/webhooks`, status `disabled`: it never delivers) and keeps the keys parked; the person who
started the connection reads the code under WooCommerce → Settings → Advanced → Webhooks and types it in Owletly
(five tries). The webhook is deleted once connected. This closes the documented gap where a starter returning to the
callback before the shop owner's browser got the shop ([connect.md](../modules/connect.md) §15.5). Cancelling an
order that lost the last unit (§15.1): `GET /orders/{id}`; a **paid** order (`date_paid` set, not cash on delivery) is
first refunded through its gateway — `POST /orders/{id}/refunds {amount: total − refunds so far, api_refund: true,
api_restock: false}` — because moving it to `cancelled` alone refunds nobody; then `PUT /orders/{id}` status `cancelled`
plus a private order note. A gateway that cannot refund through the API (HTTP 500
`woocommerce_rest_cannot_create_order_refund`) is `ErrUnsupported`: the order is left as it is and the owner cancels
and refunds it in the shop. A retry refunds only what is still unrefunded; an order already cancelled is done (money
review 2026-12-08, `TestWooCancelRefundsAPaidOrder`).

## 5. Webhooks

Topics registered: `order.created`, `order.updated`, `order.deleted`, `product.updated`, `product.deleted` [P: W4], each named `Owletly <topic>` (D-1081; the ones created before 2026-12-22 as `owletly <topic>` are still recognised, the prefix is matched without case), delivered to
`https://<public origin>/hooks/connect/woocommerce?account=<account id>`.

**Per-shop secret.** WooCommerce signs `X-WC-Webhook-Signature` = base64(HMAC-SHA256(raw body, the webhook's secret)) [P: W4], and a shop owner can read their
webhooks' secrets in wp-admin. A single Owletly-wide secret would let one shop forge webhooks for another, so each shop's secret is
`base64url(HMAC-SHA256(<app webhook secret>, "owletly:woocommerce:webhook:" + account))`; the verifier derives it from the account in `?account=` (or
`X-WC-Webhook-Source`) and compares in constant time **before** parsing. The master is `OWLETLY_WOOCOMMERCE_WEBHOOK_SECRET` in the server's `.env` (D-1676; read once into the integrations hub); without
one, no webhooks are created and the connection polls.

Normalised topics: `order.created` → `order.created`; `order.updated`, `order.restored`, `order.deleted` → `order.updated` (the order is pulled again: a trashed
order reads `cancelled`, a deleted one is not found); `product.created/updated/restored` → `listing.updated`; `product.deleted` → `listing.deleted`. Idempotency key:
`X-WC-Webhook-ID` + `X-WC-Webhook-Delivery-ID`.

**Replay window.** WooCommerce has no signed timestamp header; the body's `date_modified_gmt` is signed. WooCommerce delivers from its action queue, which runs on
WP-Cron and can lag for hours on a quiet shop, and a delivery refused as stale counts towards the shop **disabling the webhook** after repeated failures [U: the
exact threshold]. The window is therefore 24 hours on `date_modified_gmt`. WooCommerce's unsigned ping (`webhook_id=<id>`) is refused.

## 6. Status mapping (WooCommerce → Owletly)

| WooCommerce `status` | Owletly `status` |
|---|---|
| `pending` (awaiting payment), `on-hold`, `checkout-draft` | `pending` |
| `processing` (paid, or cash on delivery placed) | `paid` (ready to fulfil) |
| `completed` (core's "fulfilled") | `shipped` |
| `cancelled`, `failed`, `trash` | `cancelled` |
| `refunded` | `refunded` |
| custom statuses from shipping plugins, by name: `*deliver*` / `*return*` / `*ship*`, `*dispatch*`, `*transit*` / `*pack*`, `*ready*` | `delivered` / `returned` / `shipped` / `processing` |
| anything else | `pending` |

Payment status: `refunded` → `refunded`; refunds present → `partially_refunded` (their totals, summed, → `ExternalOrder.Refunded`: connect books each partial refund per order, 2026-12-05); `date_paid_gmt` set and not cash on delivery → `paid`; cash on delivery → `cod`;
otherwise `pending`. **Platform collected** = the payment method is not `cod` (the money moved outside Owletly's courier: bKash, SSLCOMMERZ, bank transfer);
cash-on-delivery orders are collected by the merchant's courier through Owletly.

**Lines and totals.** Unit price = ⌈line `subtotal` / quantity⌉ in minor units; line discount = unit × quantity − line `total` (the rounding residual of an uneven
subtotal lands in the discount, never negative). Shipping = `shipping_total`, tax = `total_tax`, total = `total`. Fee lines (a "COD charge", a bKash fee) are not
lines in Owletly: the reconciliation adds what the buyer paid on top to shipping, and an unallocated discount becomes order discount (`balanceOrder`).

**First backfill and history:** 30 days; orders already closed before the connection's first scan began are never imported (as for every live adapter),
open orders are, and an order that closes later flows.

## 7. Money

WooCommerce itself never holds money: the shop's gateway pays the merchant. Owletly records an online-paid order as `platform_collected` so its courier never collects
it again; that amount sits in the connection's clearing account in books until the gateway pays the merchant: the clearing view shows it aged and the owner books the
settlement with `POST /v1/connect/connections/{id}/clearing/settle` (run 2; WooCommerce has no payouts API). WooCommerce does not declare `payouts.read`.
Webhooks are created by `EnsureWebhooks` once the connection exists (run 2, moved out of the key exchange) and moved when `callback_base_url` changes (Owletly's
webhooks on another delivery URL are deleted; other plugins' webhooks are left alone). Merchant-shipped COD orders go through shield's COD checks (sales setting
`marketplace_cod_verification`).

## 8. Rate limits and errors

WooCommerce core does not rate-limit the REST API; the shop's host, WAF or CDN may [U]. HTTP 429 (and 503 with Retry-After) → `*RateLimitError` honouring
Retry-After; 5xx and transport errors → retryable; 401 → `channel_unauthorized` (the key was deleted or revoked: reconnect); 403 →
`channel_scope_missing`; `rest_no_route` → `woo_api_unavailable` (permalinks, an old WooCommerce, or a plugin blocking the REST API); 404 / `*_invalid_id` → not
found; other 4xx → `woo_error`; an HTML answer (a security plugin or a CDN challenge in front of the API) → `woo_bad_response`.

## 9. Security: the shop URL is merchant-supplied (SSRF guard)

- `ValidateMerchantURL` at consent, at the key POST and at every provider construction: `https` only, no credentials in the URL, no `localhost` / `.local` /
  `.internal` / bare host names, and every resolved address public (no private, loopback, link-local incl. `169.254.169.254`, CGNAT, multicast or reserved ranges).
- Every request goes through **one shared `SafeHTTPClient`**: its dialer re-checks the address it actually connects to (DNS rebinding), redirects must stay https,
  no proxy from the environment. The contract tests prove a URL that passes the structural check still cannot reach `127.0.0.1`.
- The development exception (http, private addresses) is connect's simulator mode only; the live adapter never relaxes it (tests replace the policy explicitly).
- The consumer key and secret are sealed by the vault, sent only as Basic auth over https, never logged or put in errors.

## 10. Going live (team checklist)

1. Nothing to apply for at WooCommerce. Set `callback_base_url` to the public **https** origin (the key POST goes there).
2. Operators: set `OWLETLY_WOOCOMMERCE_WEBHOOK_SECRET` in the server's `.env` (the master for per-shop webhook secrets; D-1676, `deploy/prod/.env.example` §5.7,
   `gen-secrets.sh --check`, restart `core-api` and `core-worker`); WooCommerce needs no client id (the app name the owner sees is Owletly's); then switch
   `connect.woocommerce.enabled` on (live mode).
3. Owner prerequisites (show them in the console): WooCommerce 5.8+ over https, pretty permalinks, the REST API not blocked by a security plugin, WP-Cron running (or a
   real cron) so webhooks are delivered.
4. On disconnect the owner deletes the key under WooCommerce → Settings → Advanced → REST API (no API can revoke it; the adapter deletes Owletly's webhooks and
   connect reports `not_supported`).
5. Before the first live shop: one staging shop end to end (connect, publish simple and variable products, stock push, a COD order and a bKash order, fulfil,
   webhook delivery, disconnect).

## 11. Known limits

- One stock location (WooCommerce core). Multi-warehouse plugins are not supported.
- No shipment-tracking extension API is used; tracking goes into an order note and Owletly's meta. A shop using the official Shipment Tracking extension does not see
  it in that extension's box.
- Marking an order `completed` sends WooCommerce's completed-order email (shop setting), whatever `notify_customer` says.
- More than 20 × 100 variations per product are not read.
- Payouts are not available (the gateways settle outside WooCommerce).

## 12. Sources (accessed 2026-12-04)

- W1 REST API keys, `/wc-auth/v1/authorize`, callback body, authentication over HTTPS — https://woocommerce.github.io/woocommerce-rest-api-docs/#rest-api-keys and
  https://woocommerce.github.io/woocommerce-rest-api-docs/#authentication-over-https
- W2 Orders (list parameters, properties, pagination headers) — https://woocommerce.github.io/woocommerce-rest-api-docs/#list-all-orders and #pagination
- W3 Products, variations, batch endpoints, order notes — https://woocommerce.github.io/woocommerce-rest-api-docs/#batch-update-products ,
  #batch-update-product-variations , #create-an-order-note
- W4 Webhooks (properties, topics, delivery headers, signature) — https://woocommerce.github.io/woocommerce-rest-api-docs/#webhooks
- Developer documentation hub — https://developer.woocommerce.com/docs/
