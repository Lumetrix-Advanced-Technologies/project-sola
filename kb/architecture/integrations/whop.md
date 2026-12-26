# Whop — live connector for Owletly connect (digital products and memberships)

> Status: **Built, dormant** (live gate F-6) · Owner: `connect` module team · Written 2026-12-04 by engineering (integration research + adapter)
> Decisions: [D-739 to D-746](../../decisions/decision-log.md) · Design: [ADR-0025](../../adr/0025-owletly-connect-commerce-platforms.md) §3 · Module: [`modules/connect.md`](../modules/connect.md)
> Code: `services/core/internal/integrations/commerce/whop.go`, tests `whop_test.go`, fixtures `testdata/whop/`
>
> Source tags: **[P]** Whop's own documentation or OpenAPI document; **[U]** unconfirmed. Nothing here has run against Whop (production or sandbox).

## 1. What it does

Whop sells digital products, memberships and (newer) physical goods, and **collects the buyer's money**. Owletly records each paid Whop payment as a sales order with `platform_collected` and books Whop's withdrawals (D-587, D-742).

| Capability (profile) | Whop API (REST `https://api.whop.com/api/v1`) | Direction |
|---|---|---|
| connect | OAuth 2.1 + PKCE (`/oauth/authorize`, `/oauth/token`, `/oauth/revoke`), `GET /accounts` | owner → Whop consent → Owletly |
| `catalog.read` | `GET /products`, `GET /variants?product_ids=…` | Whop → Owletly |
| `catalog.write` | `POST/PATCH /products`, `POST/PATCH /variants` | Owletly → Whop |
| `orders.read` + `customers.read` | `GET /payments` (paid, then refunded), `GET /payments/{id}`, `GET /refunds/{id}` | Whop → Owletly |
| `payouts.read` | `GET /payouts` (completed withdrawals) | Whop → Owletly → books |
| webhooks | Standard Webhooks (`payment.*`, `refund.*`, `membership.*`, `payout.*`, `product.*`, `app_installation.deleted`) | Whop → `/hooks/connect/whop` |

No inventory and no fulfillment capability (digital goods; Whop's shipment API is not wired, see §8).

## 2. Version

- REST API v1, **pinned with `Api-Version-Date: 2026-12-04-1`** (the version the OpenAPI document described on 2026-12-04). Without the header Whop serves the original `2025-01-01` shapes; an unknown date is a 400 listing the supported versions [P: W3]. An operator may override the pin with `connect.set_app_extras` `api_version` (a `YYYY-MM-DD[-n]` value).
- Webhook envelope `api_version: v1` (Standard Webhooks). The legacy `v2` / `v5` webhook formats do not use Standard Webhooks signatures and **stop receiving events after 2026-12-06** [P: W2]. The provider profile pins the same version (`2026-12-04-1`, run 2).
- Sandbox: `https://sandbox-api.whop.com/api/v1`, separate accounts, keys and webhooks, no real money [P: W1]. The adapter's base-URL override points at it.

## 3. Connect (OAuth 2.1 + PKCE)

- Authorize: `https://api.whop.com/oauth/authorize?response_type=code&client_id=app_…&redirect_uri=…&scope=…&state=…&nonce=…&code_challenge=…&code_challenge_method=S256` [P: W1]. connect creates the PKCE verifier (sealed) and the state.
- Scopes: `openid` plus the permissions of the endpoints Owletly calls (OpenAPI `security` requirements): `company:basic:read`, `access_pass:basic:read`, `access_pass:create`, `access_pass:update`, `plan:basic:read`, `plan:create`, `plan:update`, `payment:basic:read`, `member:basic:read`, `member:email:read`, `payout:withdrawal:read` [P: W3, W4]. The profile's placeholder scopes (`read_products`, …) are not Whop permissions; the adapter replaces them.
- Token: `POST /oauth/token` with a **JSON** body `{grant_type: authorization_code, code, redirect_uri, client_id, code_verifier}` (public client: no secret) → `access_token` (1 hour), `refresh_token`, `id_token` [P: W1].
- Refresh: `{grant_type: refresh_token, refresh_token, client_id[, company_id]}`. **Refresh tokens rotate on every use**: the new one replaces the old (connect re-seals the whole grant). `invalid_grant` → reconnect [P: W1]. connect serialises refreshes per connection (advisory lock, the credential read again under it; 2026-12-05 review): concurrent jobs never spend the same refresh token, so the `invalid_grant` a lost race used to produce no longer marks a healthy connection `reconnect_required`. The simulator rotates refresh tokens the same way (per consent chain).
- The business: `GET /accounts` lists the user's business accounts (`biz_…`); the one the owner named in `shop_domain` (case kept) is matched exactly, else the first; a named business also scopes the token with `company_id` (run 2). Every API call is scoped by `account_id`.
- Revoke on disconnect: `POST /oauth/revoke {token: <refresh token>, client_id}`; access tokens expire within the hour and cannot be revoked [P: W1].
- Single-business fallback: an **Account API key** works as the bearer (`Grant.Extra.credential = api_key`; no refresh, revoked in the Whop dashboard). connect's route: `POST /v1/connect/connections/api-key` (run 2).

## 4. Catalog

- `GET /products?account_id=…&first=…&after=…` (`data` + `page_info{end_cursor, has_next_page}`), then one `GET /variants?account_id=…&product_ids=a&product_ids=b…` per page (repeated parameter) [P: W3].
- Product `visibility`: `visible` / `quick_link` → active, `hidden` → paused, `archived` → archived. Variant price: `initial_price_due` (exact `Money{amount: "29.00", currency, decimals}`), or `renewal_price` for a renewal variant; `stock` when not `unlimited_stock`.
- Publish: `POST /products {account_id, title ≤ 80, description ≤ 1500, visibility, metadata.owletly_ref}` and `POST /variants {account_id, product_id, title ≤ 30, billing_type: one_time, initial_price (exact decimal), currency, sku, unlimited_stock: true, visibility, metadata.owletly_ref}`, each with an **`Idempotency-Key`** derived from the Owletly ref so a retried create returns the same object [P: W3]. Updates `PATCH` the product and variants without `billing_type` (a membership keeps its billing). `/plans` is deprecated since 2026-09-24 in favour of `/variants` [P: W3].

## 5. Orders (payments)

- Pass 1: `GET /payments?account_id=…&statuses=paid&created_after=…&order=created_at&direction=asc`; pass 2: `refunded_after=…` (refunds and partial refunds of older payments). Cursor `{phase, created watermark, refunded watermark, page cursor}`; watermarks never pass *now − 1 h* (a payment created open and paid minutes later is still read without its webhook). First sync: 30 days back.
- `GetOrder` accepts the ids webhooks name: `pay_…`, `mem_…` (the membership's latest payment) and `rf_…` (the refund's payment). A payment of another business is not found.
- Lines from `line_items` (`subtotal`, `discount_amount`, `quantity`, `variant_id`, `sku`); older payments without item snapshots become one line from the variant. `tax_amount` (exclusive or inclusive), `total` = account-facing total; what the lines do not explain becomes the order discount.
- Customer: `user` (id, name or username) and `customer_email` (needs `member:email:read`); masked when neither is returned.
- A payment with a `shipping_address` is a physical order (`paid`, Owletly ships it); otherwise Whop delivers the digital access at payment (`delivered`, `fulfilled_by_channel`).

### Status mapping

| Whop `status` / `substatus` | order | payment |
|---|---|---|
| `paid` / `succeeded` (digital) | `delivered` | `paid` |
| `paid` / `succeeded` (with shipping address) | `paid` | `paid` |
| `paid` / `partially_refunded` | `delivered` (or `paid` if physical) | `partially_refunded` (`refunded_amount` → `ExternalOrder.Refunded`, booked per order by connect, 2026-12-05) |
| `paid` / `refunded`, `auto_refunded`, `dispute_lost`, `resolution_lost` | `refunded` | `refunded` |
| `draft`, `open`, `pending`, `authorized`, `unresolved` | `pending` | `pending` |
| `void`, `uncollectible` | `cancelled` | `pending` |

## 6. Payouts

`GET /payouts?account_id=…&created_after=…` (newest first). Only **completed** withdrawals are returned (connect books a payout once): gross = `amount`, fees = `fee_amount + markup_fee` when `fee_paid_by = self`, net = `net_amount`, any difference → adjustment. Pending ones (`requested`, `in_review`, `processing`) keep the window open until they complete; `failed`, `canceled`, `denied`, `reversed` never reach books [P: W3].

## 7. Webhooks (Standard Webhooks)

- Headers `webhook-id`, `webhook-timestamp` (Unix seconds), `webhook-signature` (`v1,<base64>`, space separated when several) — contractually frozen across versions [P: W2].
- Signature: HMAC-SHA256 over `"{webhook-id}.{webhook-timestamp}.{raw body}"`, key = the **`ws_…` secret as given** (a Standard Webhooks `whsec_…` secret is base64 key material and is also accepted), compared in constant time; reject timestamps more than 5 minutes off (connect's `webhook_replay_window_seconds`) [P: W2]. Secrets tried: the app's webhook secret (`OWLETLY_WHOP_WEBHOOK_SECRET`, D-1676), then the client secret (rotation); without the environment's app every delivery is refused 401 (`TestPlatformEnvWhopWebhookSecret`).
- Envelope `{id, type, api_version, api_version_date, timestamp, account_id | company_id (older pins), data}`; routing by `account_id`. Deliveries are at least once (dedupe by `webhook-id`), retried ~3 days, unordered; endpoints failing 72 h are disabled [P: W2].

| Whop event | normalised topic | object pulled |
|---|---|---|
| `payment.succeeded`, `membership.activated` | `order.created` | the payment / the membership's latest payment |
| `payment.created/pending/failed/canceled/authorized`, `membership.updated` | `order.updated` | same |
| `refund.created/updated`, `dispute.created/updated` | `order.updated` | `data.payment_id` |
| `payout.created/updated/reversed` | `payout.created` | payouts pulled again |
| `product.created/updated/published/unpublished` / `product.deleted` | `listing.updated` / `listing.deleted` | catalog pull |
| `app_installation.deleted` | `app.uninstalled` | credentials dropped |
| anything else | `whop.<type>` | stored, not acted on |

## 8. Limits and known gaps

- Rate limits are not published as numbers; 429 (or `rate_limit_exceeded`) with `Retry-After` → `*RateLimitError` [P: W1].
- **Closed 2026-12-04 (run 2):** Whop's fee per payment (`total − amount_after_fees`, Payment object) is `ExternalOrder.ChannelFee`; connect books it per order (Dr platform fees / Cr clearing) so a withdrawal (which carries what is left) nets the clearing account to zero. Profile: `fees_at_payment`.
- Physical Whop orders: the shipment API (`/shipments`) is not wired (profile has no `fulfillment.write`).
- New Owletly variants are one-time with unlimited stock; creating renewal (membership) plans from Owletly needs billing fields the Owletly product does not have.
- **Closed 2026-12-04 (run 2):** connect keeps the case of `shop_domain` for Whop; a `biz_…` id scopes the token with `company_id` on authorize ("tokens are scoped to that account for the user", OAuth guide [P: W1]) and the grant remembers it for refresh; the named business is matched exactly. A single business may connect with an **Account API key** (`POST /v1/connect/connections/api-key`, checked with `GET /accounts/{id}`, sealed, `credential_kind api_key`). The profile now pins API version `2026-12-04-1` and lists the real Whop permissions (the adapter no longer replaces placeholders).

## 9. Go-live steps (team)

1. Create the **Whop app** in the developer dashboard; add the redirect URI `<callback_base_url>/public/v1/connect/oauth/callback` (exact match) and the permissions of §3 with a justification each (required for the App Store listing) [P: W4].
2. Test end to end in the **sandbox** (separate dashboard and keys).
3. Create the webhook with `api_version: v1` and `api_version_date` pinned, URL `<public base>/hooks/connect/whop`, events of §7; store the `ws_…` secret (shown once) [P: W2].
4. `OWLETLY_WHOP_CLIENT_ID` = `app_…`, `OWLETLY_WHOP_CLIENT_SECRET` and the `ws_…` webhook signing secret as `OWLETLY_WHOP_WEBHOOK_SECRET` in the server's `.env` (D-1676; `deploy/prod/.env.example` §5.7; the webhook secret is optional in the block, so the app polls until step 3 is done), optional `api_version` with `connect.set_app_extras`. `gen-secrets.sh --check` refuses a webhook secret that is neither `ws_…` nor `whsec_…`.
5. If Owletly is listed in the Whop App Store: app review against the listing requirements — **founders' question F-6** (list publicly, or connect only Owletly's own merchants?). Then switch `connect.whop.enabled` on.

## 10. Sources (all read 2026-12-04)

- W1 [P] OAuth guide — https://docs.whop.com/developer/guides/oauth ; auth and API keys — https://docs.whop.com/developer/guides/auth-scoping
- W2 [P] Webhooks guide — https://docs.whop.com/developer/guides/webhooks
- W3 [P] OpenAPI document (version 2026-12-04-1) — https://api.whop.com/api/v1/openapi.json ; API overview — https://docs.whop.com/api-reference/overview ; versions — https://docs.whop.com/developer/api/versioning
- W4 [P] App permissions — https://docs.whop.com/developer/guides/permissions
