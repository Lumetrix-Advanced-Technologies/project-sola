# Daraz — live adapter for Owletly connect (integration research and adapter notes)

> Status: **Living** · Owner: `connect` module team · Written 2026-12-04 with the adapter · **Research, not legal advice**
> Decisions: [ADR-0025](../../adr/0025-owletly-connect-commerce-platforms.md) (D-739..D-746), D-587 (Owletly never holds buyer money), D-743 (official APIs only)
> Code: `services/core/internal/integrations/commerce/daraz.go` (+ shared helpers in `shopify_common.go`) · Contract tests: `daraz_test.go`, fixtures `testdata/daraz/`
> Module: [`modules/connect.md`](../modules/connect.md) · Founders' gate: **F-4** (Daraz Open Platform ISV app approval)
>
> Source tags: **[P]** = the Daraz Open Platform documentation (open.daraz.com, section 12, accessed 2026-12-04 through the site's documentation API); **[U]** =
> unconfirmed or inferred by us (the Daraz documentation is Lazada-derived and some samples are Lazada's). Nothing here has run against Daraz: every contract test
> replays the documented request and response shapes against an `httptest` server, and the two worked signature examples of the documentation are known-answer tests.

Contents: 1 Summary · 2 Ventures and endpoints · 3 Connect flow · 4 Request signing · 5 What is synced · 6 Status mapping · 7 Money and statements · 8 Webhooks ·
9 Rate limits, errors and masking · 10 Going live · 11 Known limits · 12 Sources

---

## 1. Summary

1. Daraz is Bangladesh's largest marketplace (Alibaba group); Pakistan, Sri Lanka and Nepal run on the same Open Platform. **Bangladesh is the default venture.**
2. **Auth:** seller OAuth "code for token" per venture; tokens expire and refresh [P: D2].
3. **Every call is signed** with HMAC-SHA256 over the API path and the sorted parameters (uppercase hex) [P: D3, D4].
4. **Daraz collects every buyer payment** (prepaid and cash on delivery) and settles the seller through statements: every Daraz order is `platform_collected`
   (recorded by Owletly, never held, D-587). Standard orders ship with **Daraz logistics** (`fulfilled_by_channel`): Owletly books no courier for them.
5. **Masked data:** Daraz masks prices, order details, buyer contact and statements until the app passes the **DataMoat sensitive-data review** [P: D7]. The adapter
   refuses masked amounts (`daraz_data_masked`) instead of importing zeros, and treats masked phones (`017****001`) as a masked buyer.

## 2. Ventures and endpoints

| Venture | Consent page | API base | Currency | Statement time zone |
|---|---|---|---|---|
| Bangladesh (BD, default) | `https://api.daraz.com.bd/oauth/authorize` | `https://api.daraz.com.bd/rest` | BDT | UTC+06:00 |
| Pakistan (PK) | `https://api.daraz.pk/oauth/authorize` | `https://api.daraz.pk/rest` | PKR | UTC+05:00 |
| Sri Lanka (LK) | `https://api.daraz.lk/oauth/authorize` | `https://api.daraz.lk/rest` | LKR | UTC+05:30 |
| Nepal (NP) | `https://api.daraz.com.np/oauth/authorize` | `https://api.daraz.com.np/rest` | NPR | UTC+05:45 |

Token creation and refresh run on `https://api.daraz.com/rest` (the documentation's SDK sample) [P: D2]. Myanmar (`api.shop.com.mm`) is listed by Daraz but not
supported by Owletly (not in the profile's regions). API version: the profile pins `open-platform-2024`; the Open Platform has no version parameter, the APIs used
here were last modified 2023-07 (the `/order/fulfill/pack` and `/order/package/rts` pair 2024-05) [P].

## 3. Connect flow

1. The owner picks the venture (`region`, default BD). Consent URL:
   `https://api.daraz.com.bd/oauth/authorize?response_type=code&force_auth=true&redirect_uri=<callback>&client_id=<app key>&state=<256-bit>&country=bd` (`country`
   limits the venture drop-down) [P: D2]. The redirect URI must equal the callback URL registered for the app [P: D2].
2. The code expires in 30 minutes. `POST /auth/token/create` (signed, `code`) answers `access_token`, `refresh_token`, `expires_in`, `refresh_expires_in`,
   `country`, `user_info {country, seller_id, short_code}` (or `country_user_info[]`), `account` (an email: **not stored**) [P: D2, D5].
3. The account id is `<venture>:<seller_id>` (`bd:1001`); the venture and seller id are kept in the sealed grant extras.
4. Refresh: `POST /auth/token/refresh` (`refresh_token`) returns new tokens; the refresh token's own lifetime is **not** reset, so the seller re-authorizes when it
   ends; `refresh_expires_in = 0` means the token cannot be refreshed (no refresh token is kept) [P: D2]. Daraz recommends refreshing 30 minutes before expiry
   [P: D2]; connect's skew is 10 minutes (setting `token_refresh_skew_minutes`).
5. There is no token revocation API: on disconnect connect reports `not_supported`; the seller removes the authorization in Seller Center.

## 4. Request signing

System parameters on every call: `app_key`, `timestamp` (milliseconds; within 7,200 s of UTC), `sign_method=sha256`, `access_token` (seller calls), `sign`
[P: D4]. The signature [P: D3]:

1. sort every parameter except `sign` (system and business, not byte arrays) by name in ASCII order; empty values are skipped (as the SDKs do);
2. concatenate `name` + `value` pairs and prepend the API path: `/order/get` + `access_tokentestapp_key123456order_id1234sign_methodsha256timestamp1517820392000`;
3. HMAC-SHA256 with the app secret, uppercase hex: `4190D32361CFB9581350222F345CB77F3B19F0E31D162316848A2C1FFD5FAB4A` for app secret `helloworld` (the
   documentation's worked example [P: D5], a known-answer test in `daraz_test.go`).

Reads are `GET` with every parameter in the query. Writes are `POST` with the system parameters and `sign` in the query and the business parameters in a
form-encoded body (the official SDK's shape); the signature covers both. The access token is in the query string by protocol: no URL is ever logged.

## 5. What is synced, and in which direction

| Data | Direction | Calls | Notes |
|---|---|---|---|
| Seller | ← | `GET /seller/get` | name, seller id, short code |
| Catalog | ← | `GET /products/get` (`filter=all`, `limit` ≤ 50, `offset`, `update_after`), `GET /product/item/get` (`item_id` or `seller_sku`) | variant id = `<item_id>:<SkuId>`; `special_price` below `price` = sale price (compare-at = `price`); `images` is an array in one API and a JSON string in the other |
| Catalog | → | `POST /product/update` (XML `payload`: `ItemId`, `Attributes/name`, `description`, `Skus/Sku {SkuId, SellerSku, price, special_price}`) | **update only** (see §11); a retried publish finds the product by seller SKU |
| Listing status | → | `POST /product/deactivate` (`apiRequestBody`, `ItemId`) / `POST /product/update` (`Skus/Sku/Status = active`) | paused = deactivated |
| Stock | → | `POST /product/price_quantity/update` (XML `payload`, `ItemId` + `SkuId` + `Quantity`, or `MultiWarehouseInventories` per warehouse code) | 20 SKUs per call (Daraz allows 50, recommends 20); `detail[]` errors are matched to SKUs (permanent), the rest of the batch reports the batch error |
| Orders | ← | `GET /orders/get` (`update_after`, `sort_by=created_at`, `sort_direction=ASC`, `offset`, `limit`) + `GET /orders/items/get` (`order_ids=[…]`, ≤ 50) ; `GET /order/get` + `GET /order/items/get` | one order-item row per unit: rows of the same SKU become one line with a quantity |
| Fulfillment | → | own courier: `POST /order/rts` (`delivery_type=dropship`, `order_item_ids=[…]`, `shipment_provider`, `tracking_number`); Daraz logistics: `POST /order/fulfill/pack` (`packReq` JSON, `shipping_allocate_type=TFS`) then `POST /order/package/rts` (`readyToShipReq`) | idempotent: items already packed / ready to ship return their package |
| Statements | ← | `GET /finance/payout/status/get` (`created_after` = date in the venture's time zone) | paid statements only (§7) |

## 6. Status mapping (Daraz → Owletly)

Order-item statuses [P: D6 status filter values; others U]:

| Daraz item status | Owletly |
|---|---|
| `unpaid` | `pending` |
| `pending`, `topack` | `paid` (confirmed, to pack) |
| `packed`, `ready_to_ship`, `ready_to_ship_pending`, `repacked`, `toship` | `processing` |
| `shipped` | `shipped` |
| `lost_by_3pl`, `damaged_by_3pl` | `shipped` (the goods left the seller; Daraz settles the loss in the statement, stock is not returned) |
| `delivered` | `delivered` |
| `canceled` | `cancelled` |
| `returned`, `failed` (failed delivery), `shipped_back`, `shipped_back_success`, `shipped_back_failed`, `package_scrapped`, `back_to_shipper` | `returned` |
| anything else | `pending` |

An order is `cancelled` only when every item is; otherwise it takes the **least advanced** status of its live items, and `returned` only when every live item came
back. Cancelled items are left out of the lines (and the total) of an order that still has live items: connect lowers the
imported order to them (2026-12-05 review: before dispatch the cancelled lines leave the sales order and their stock is
released — never committed when Daraz ships the rest — and the recorded payment is refunded by their amount out of the
clearing account; after dispatch the invoice is credited).

Payment: `pending` while the order is unpaid; `refunded` for returned orders (and paid orders cancelled); cash on delivery (`payment_method` `COD`) → `cod` until
delivered, then `paid` (Daraz collected it); every other method → `paid`. `payment_method` is kept as `daraz_<method>`.

**Fulfilled by channel** unless an item is "seller own fleet" (`delivery_option_sof = 1`). Fulfillments are read from the items' `tracking_code`,
`shipment_provider` and `package_id`.

**First backfill and history:** 30 days; orders already closed before the connection's first scan began are never imported (even when re-read at a scan
boundary), open orders are, and an order that closes later flows. The scan pages by `offset` in **creation order** with a fixed `update_after`, so an
order changing during a scan never pushes an unread one off a page; the next scan starts at min(latest `updated_at` seen, scan start − 10 minutes).

## 7. Money and statements

**Order totals (the seller's side).** Unit price = `item_price`; line discount = the items' `voucher_seller` (seller-funded vouchers); `voucher_platform` is funded by
Daraz and settled in the statement, so it is not a discount; shipping = the order's `shipping_fee` (paid by the buyer and credited back in the statement as
`shipment_fee_credit`); tax 0 (prices are VAT-inclusive [U]); total = lines + shipping.

**Statements.** `GET /finance/payout/status/get` returns weekly statements: `statement_number`, `created_at`, `item_revenue`, `other_revenue_total`, `fees_total`,
`fees_on_refunds_total`, `refunds`, `shipment_fee`, `shipment_fee_credit`, `guarantee_deposit`, `opening_balance`, `closing_balance`, `payout` (`"8300.00 BDT"`),
`paid` [P: D6]. Mapping: gross = item revenue + shipping credits + positive other revenue; fees = |fees| + |fees on refunds|; shipping = |shipment fee|; refunds =
|refunds|; net = the payout amount; adjustments = net − (gross − fees − shipping − refunds) (balances carried between statements, deposits, negative other revenue).
`Payout.Validate()` therefore holds and net is the bank amount.

Only **paid** statements are returned (`paid` read as a flag `1/true/yes` or a non-zero amount [U: the documentation's sample shows `"0"` without defining it]);
an unpaid statement holds the next scan at its date so books never sees money that has not been paid; statements created before the connection are skipped.
Statement lines are not matched to orders (the `/finance/transaction/details/get` API could, later: reported gap).

## 8. Webhooks (Daraz Webhook / push messages)

Configured in the App Console (Message Service: callback URL, verify, subscribe message types) [P: D8]. Delivered to `https://<public origin>/hooks/connect/daraz`.

- **Signature:** header `Authorization` = hex(HMAC-SHA256(key = app secret, message = app key + raw body)) [P: D8]; the documentation's worked example
  (`f3d2ca94…` for app key `123456`) is a known-answer test. Verified in constant time before the body is parsed.
- **The app key.** Since 2026-12-04 (run 2) connect passes the app client id with the webhook (`WebhookRequest.ClientID` = Owletly's Daraz **App Key**); the
  process registry and the App-Key-in-the-webhook-secret-slot workaround are removed. Operators set `OWLETLY_DARAZ_APP_KEY` (the client id) and `OWLETLY_DARAZ_APP_SECRET` in the server's `.env` (D-1676).
- **Body:** `{"seller_id", "message_type", "data": {"trade_order_id", "status", …}, "timestamp", "site": "daraz_bd"}`; account = `bd:<seller_id>`. A message with a
  `trade_order_id` (trade and reverse order messages, fulfilment updates) → `order.updated` (the order is pulled again); with an `item_id` → `listing.updated`; others
  are recorded as `unhandled.daraz_<type>`.
- **Retries and replay window:** Daraz expects HTTP 200 within 500 ms and retries every 30 minutes, up to 12 times [P: D8]. The signed `timestamp` must be within
  that 6.5-hour horizon; the idempotency key is the body hash, so a retried push is dropped by the inbox.
- The callback URL must be https with an **OV or EV** certificate (DV is not accepted) [P: D8]: a Let's Encrypt certificate on the hooks origin will not pass Daraz's
  verification.

## 9. Rate limits, errors and masking

| Daraz answer | Adapter error |
|---|---|
| `code` containing `CallLimit` (`ApiCallLimit`), `901` / E901 "The request is too frequent", or "exceeded the limit" | `*RateLimitError`; the wait is read from the message ("released after N seconds") else 5 s; never busy-retried |
| `IllegalAccessToken` and other `*AccessToken*`, `IllegalRefreshToken` | `channel_unauthorized` (reconnect) |
| `6`, `15`, `1000`, type `ISP`, `ServiceTimeout`, HTTP 5xx | retryable outage |
| `16` / `207` / `208` / `E0002` (invalid order id, SKU or item does not exist) | not found |
| `IncompleteSignature`, `MissingParameter`, `InvalidApiPath`, `InvalidAppKey` | internal (Owletly's bug or configuration) |
| any other code (`E073` item status, …) | `daraz_error` (422) with the code and message |
| masked amount (`1***`) in an order or statement | `daraz_data_masked` |

Per-app QPS and daily limits are set by the app category [P: D9]; an app with no API call for 90 days, or not online 90 days after creation, hibernates at 1 call per
day; low success rates can lead to limited calls (1,000 per day) or no new seller authorizations [P: D10].

## 10. Going live (team checklist — founders' gate F-4)

1. Daraz Open Platform developer account; create the app under the category **ERP System** (reviewed by Daraz) [P: D9]; register the callback URL
   `<callback_base_url>/public/v1/connect/oauth/callback`.
2. **Sensitive data (DataMoat):** apply for unmasking (App Overview → Sensitive Data Privilege → Apply Unmask); Daraz runs a security review including a
   **penetration test, at most 3 attempts per app** [P: D7, D10]. Without it, amounts are masked and orders cannot import (`daraz_data_masked`).
3. Webhooks: an **OV/EV** certificate on the public hooks origin; App Console → Message Service → callback `https://<origin>/hooks/connect/daraz`, verify, subscribe
   the trade order, reverse order and fulfilment messages [P: D8].
4. Operators: `OWLETLY_DARAZ_APP_KEY` (the **App Key**, also what signs webhooks, §8) and `OWLETLY_DARAZ_APP_SECRET` in the server's `.env` (D-1676;
   `deploy/prod/.env.example` §5.7, `gen-secrets.sh --check`, restart `core-api` and `core-worker`); switch `connect.daraz.enabled` on (live mode).
5. Accept the Developer Agreement, Data Protection Policy and Authorization Notification; buyer data serves the seller only and is never used to train models
   (D-746).
6. Before the first live seller: one BD test seller end to end (authorize, product link by SKU, stock push, a COD order, Daraz-logistics pack + ready to ship, a
   statement, a webhook) and record the real answers here, especially the statement `paid` field and the amount signs (§7, [U]).

## 11. Known limits

- **Product creation (run 2).** With the product's Daraz category set (`PUT /v1/connect/connections/{id}/listings/{product_id}` `category` = the numeric primary
  category, `attributes` brand / warranty_type / short_description…, `variant_attributes` package_weight / package_length / … and sale properties) a product not yet
  on Daraz is created: https images are migrated first (`/image/migrate`, at most 8), then `/product/create` with the Lazada-family CreateProduct XML payload
  (PrimaryCategory, Images, Attributes, Skus). The payload shape is the Lazada Open Platform's published example [U: confirm in the Daraz console at F-4]. Without a
  category it still answers `daraz_category_required`; new variations of an existing product still `daraz_variation_missing`.
- **Ready to ship from Owletly (run 2).** The owner marks a channel-fulfilled order packed (`POST /v1/connect/orders/{order_id}/ready-to-ship`): connect calls
  `CreateFulfillment` without a tracking number (pack with TFS, then RTS) and stores the carrier, tracking and package id Daraz allocated.
- The venture comes from the connection's platform setting `country` first, then the grant.
- Seller-own-fleet delivery confirmations (`/order/sof/*`), returns and reverse-order APIs, invoices and shipping labels (`/order/document/get`) are not built.
- Statement lines are not matched to orders; the meaning of the statement `paid` field and the sign convention of fee amounts are unconfirmed.
- One order-item row per unit is assumed [U: Lazada-style]; a `quantity` field, if Daraz adds one, is not read.
- Cross-border sellers (one token for several ventures) are not supported: the first venture of the token is used.
- Unconfirmed parameter details to check on the first live call [U]: GetOrders' page size is documented as `limt` (sample code and parameter table) while its error
  is "E019 Invalid Limit"; the adapter sends `limit` (the Lazada name). Pack's `order_item_list` is sent as an array of strings (the documented sample's shape).

## 12. Sources (open.daraz.com, accessed 2026-12-04)

- D1 Documentation home — https://open.daraz.com/doc/doc.htm and API reference https://open.daraz.com/doc/api.htm
- D2 Seller authorization introduction (consent URLs per venture, token create / refresh, lifetimes) — https://open.daraz.com/doc/doc.htm#/?docId=490 ; configure seller
  authorization — docId=491
- D3 Signature algorithm — https://open.daraz.com/doc/doc.htm#/?docId=502
- D4 Calling parameters (system parameters, timestamp window) — https://open.daraz.com/doc/doc.htm#/?docId=501
- D5 HTTP request sample (worked signature) — https://open.daraz.com/doc/doc.htm#/?docId=503 ; GenerateAccessToken `/auth/token/create`, RefreshAccessToken
  `/auth/token/refresh` — https://open.daraz.com/doc/api.htm (API reference pages)
- D6 API reference pages: GetOrders `/orders/get`, GetOrder `/order/get`, GetOrderItems `/order/items/get`, GetMultipleOrderItems `/orders/items/get`,
  SetStatusToReadyToShip `/order/rts`, SetStatusToPackedByMarketplace `/order/pack`, Pack `/order/fulfill/pack`, ReadyToShip `/order/package/rts`, GetProducts
  `/products/get`, GetProductItem `/product/item/get`, UpdateProduct `/product/update`, UpdatePriceQuantity `/product/price_quantity/update`, DeactivateProduct
  `/product/deactivate`, GetSeller `/seller/get`, GetPayoutStatus `/finance/payout/status/get`, QueryTransactionDetails `/finance/transaction/details/get` —
  https://open.daraz.com/doc/api.htm (each page's parameters, endpoints per venture and response sample)
- D7 Request sensitive data access (DataMoat) — https://open.daraz.com/doc/doc.htm#/?docId=492
- D8 Daraz Webhook onboarding (signature, retries, certificate requirement) — https://open.daraz.com/doc/doc.htm#/?docId=653
- D9 Register an application (categories, call-limit strategy) — https://open.daraz.com/doc/doc.htm#/?docId=485
- D10 Platform rules and penalty — https://open.daraz.com/doc/doc.htm#/?docId=510 ; error messages — docId=505 ; API migration and name mapping — docId=506
