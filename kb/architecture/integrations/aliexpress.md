# AliExpress (Open Platform, dropshipping) — live sourcing connector for Owletly connect

> Status: **Built, dormant** (live gate: AliExpress Open Platform app approval) · Owner: `connect` module team · Written 2026-12-04 by engineering (integration research + adapter) · Updated 2026-12-05 (§5 placement caught up)
> Decisions: [D-739 to D-746](../../decisions/decision-log.md) (D-743: Alibaba.com B2B deferred) · Design: [ADR-0025](../../adr/0025-owletly-connect-commerce-platforms.md) §3 · Module: [`modules/connect.md`](../modules/connect.md)
> Code: `services/core/internal/integrations/commerce/aliexpress.go`, tests `aliexpress_test.go`, fixtures `testdata/aliexpress/`
>
> Source tags: **[P]** AliExpress Open Platform documentation (openservice.aliexpress.com, API docs and developer guides); **[U]** unconfirmed. Nothing here has run against AliExpress.

## 1. What it does (capability `sourcing`)

A one-person shop finds a supplier product on AliExpress, imports it into Owletly as a **draft product with its supplier cost**, sells it on any channel, and places the **dropship order** with the buyer's address when a sale comes in; tracking flows back.

| Step | API (protocol) |
|---|---|
| connect | consent `https://api-sg.aliexpress.com/oauth/authorize`; `/auth/token/create`, `/auth/token/refresh` (GOP, `/rest`) |
| search | `aliexpress.ds.text.search` (TOP, `/sync`) |
| offer detail + supplier cost | `aliexpress.ds.product.get`; cheapest delivery `aliexpress.ds.freight.query` |
| dropship order | `aliexpress.ds.order.create` |
| status + tracking | `aliexpress.trade.ds.order.get`, `aliexpress.ds.order.tracking.get` |

**Alibaba.com (B2B)** has no open API suitable for a seller tool and stays deferred (D-743). AliExpress is the workable sourcing integration.

## 2. Gateway, protocols and signing

- Gateway `https://api-sg.aliexpress.com`. APIs migrated from the old TOP platform are called at `/sync?method=<api name>&…`; APIs registered on the new platform (GOP) at `/rest<api path>?…` [P: X1].
- Common parameters: `app_key`, `timestamp` (milliseconds; within 7200 s of UTC), `sign_method=sha256`, `sign`, `access_token` (business APIs), `simplify=true` (the simplified response format; some APIs no longer support the full one) [P: X2, X3].
- **Signature (verified):** take every parameter except `sign` (and `byte[]` parameters), drop empty values, sort by name in ASCII order, concatenate `name+value`; for **GOP** APIs prefix the API path (`/auth/token/create…`); for **TOP** APIs `method` is a parameter and takes part in the sort; **HMAC-SHA256** with the app secret over the UTF-8 bytes; **uppercase hex** [P: X4]. Both worked examples of the official "HTTP request example" page (secret `helloworld`: TOP → `D72D4339…7CD2`, GOP → `0B409A35…CBEA`) are reproduced byte for byte in `TestAliExpressSignatureMatchesTheDocumentedExamples` [P: X2]. MD5 is not used.
- Requests are `POST` with a form body (all APIs accept POST [P: X2]), so the access token never sits in a URL.

## 3. Connect

- Consent: `https://api-sg.aliexpress.com/oauth/authorize?response_type=code&force_auth=true&redirect_uri=<callback>&client_id=<app key>&state=<connect state>` [P: X5] (`state` is standard OAuth; confirm AliExpress echoes it — [U]).
- `/auth/token/create {code}` → `access_token`, `refresh_token`, `expires_in`, `refresh_expires_in`, `user_id`, `seller_id`, `havana_id`, `user_nick`, `account` (the login e-mail: not kept), `account_platform` [P: X5, X6]. The grant keeps `user_id` as the account and `refresh_expires_at` (sealed).
- `/auth/token/refresh {refresh_token}` works only while `refresh_expires_in > 0`; it resets the access token's validity but **not** the refresh token's; afterwards the owner authorises again. Old and new tokens point at the same authorisation [P: X5]. Validity depends on the app category: self-developed apps 365 days (refresh 730), commercial ISV apps 1 day in testing, then tied to the service-market order [P: X7].
- No revocation API: disconnect deletes the sealed tokens.

## 4. Sourcing flow

- **Search** `aliexpress.ds.text.search {keyWord, local: en_US, countryCode: <ship-to, BD>, currency: USD, pageSize, pageIndex}` → `data{totalCount, products[itemId, title, itemMainPic, itemUrl, targetSalePrice(+Currency) | salePrice(+Currency)]}`; cursor = page index [P: X8].
- **Offer** `aliexpress.ds.product.get {product_id, ship_to_country, target_currency, target_language}` → base info (subject, HTML detail → plain text), SKUs (`sku_attr`, `sku_id`, `offer_sale_price` / `sku_price`, `sku_available_stock`, EAN, properties → variant options), images (`image_urls` separated by `;`), store (supplier name, ship-from country), `delivery_time` [P: X9]. The supplier cost is the cheapest SKU.
- **Freight** (best effort) `aliexpress.ds.freight.query {queryDeliveryReq: {quantity: 1, shipToCountry, productId, selectedSkuId, currency, language, locale}}` → cheapest `delivery_options` (`shipping_fee_cent`, free shipping, `max_delivery_days`) as the offer's shipping cost and delivery days [P: X10]. A caller error there does not fail the import; throttling or an invalid token does.
- **Order** `aliexpress.ds.order.create {param_place_order_request4_open_api_d_t_o: {out_order_id: <owletly ref>, logistics_address{address, address2, city, province, country, zip, full_name, contact_person, mobile_no, phone_country, locale}, product_items[{product_id, product_count, sku_attr, order_memo}]}, ds_extend_request: {payment: {pay_currency: USD}}}` → `result{is_success, order_list, error_code, error_msg}` [P: X11]. `out_order_id` makes it idempotent (`REPEATED_ORDER_ERROR` → `aliexpress_duplicate_order`); address errors (`B_DROPSHIPPER_DELIVERY_ADDRESS_VALIDATE_FAIL`, …) reach the owner. **Owletly does not set `try_to_pay`**: the order is placed and the owner pays the supplier in AliExpress (Owletly moves no money, D-587).
- **Status** `aliexpress.trade.ds.order.get {single_order_query: {order_id}}` (status, amount, logistics numbers) and **tracking** `aliexpress.ds.order.tracking.get {ae_order_id, language}` (`mail_no`, `carrier_name`, events) [P: X12, X13].

### Status mapping (official FAQ "订单状态", docId 712 [P: X14])

| AliExpress `order_status` | sourcing order status |
|---|---|
| `PLACE_ORDER_SUCCESS` (awaiting payment) | `placed` |
| `PAYMENT_PROCESSING`, `WAIT_SELLER_EXAMINE_MONEY`, `RISK_CONTROL`, `RISK_CONTROL_HOLD`, `WAIT_SELLER_SEND_GOODS` | `paid` |
| `SELLER_PART_SEND_GOODS`, `WAIT_BUYER_ACCEPT_GOODS`, `FUND_PROCESSING` | `shipped` |
| `IN_ISSUE`, `IN_FROZEN` (dispute, frozen) | `shipped` with a tracking number, else `paid` |
| `IN_CANCEL` | `cancelled` |
| `FINISH`, `ARCHIVE` | `delivered`; `cancelled` when a child order has an end reason and nothing shipped |

### 4.1 Trusted suppliers (2026-12-07; NEW-32, D-1114)

The owner may list trusted suppliers on the AliExpress connection (`auto_order_suppliers`, the supplier as recorded on
the imported product). For an Owletly order ready for dispatch, the trusted suppliers' lines are drafted, confirmed
automatically and placed with `aliexpress.ds.order.create` on the **merchant's own account**, where the merchant pays.
Owletly never pays a supplier on a merchant's behalf (D-587): no payment API is called; the order stays `placed`
until AliExpress reports it paid. Other suppliers wait for the owner's confirmation. Kill switch
`connect.sourcing_auto_order` ([connect.md](../modules/connect.md) §15.7).

## 5. Errors and limits

- Error shapes: TOP `{"error_response":{code, msg, sub_code, sub_msg}}`, GOP `{"type":"ISV|ISP","code","message"}`; a TOP envelope `{"<method>_response": …}` and wrapped lists (`{"x_d_t_o": [...]}`) are unwrapped when present.
- Throttling: error **7 "App Call Limited"** (`accesscontrol.limited-by-app-access-count`, `…-by-api-access-count`, `…-by-app-api-access-count` for apps not yet online) with "This ban will last for N more seconds" → `*RateLimitError` with N seconds (10 s default). Going online lifts the pre-launch limit [P: X15].
- `IllegalAccessToken`, invalid session (27), `IllegalRefreshToken` → reconnect; `isp.*` and service-unavailable → retryable; `isv.*` (caller errors) → shown to the owner, not retried.
- Placement that cannot happen now (2026-12-05, connect `sourcing.go`): a confirmed order stays `confirmed` with the reason in `error` ("waiting: the connection is paused", a retryable supplier error) and `place_retry_at`; connect's tick places it again (5 minutes while the connection does not sync, 10 after a transient failure, at once after a resume; "Sync now" with the `sourcing` stream). Only a refusal (`isv.*`) fails it ([`modules/connect.md`](../modules/connect.md) §8).

## 6. Go-live steps (team)

1. Open Platform developer account (Dropshipping developer type, individual or corporation) at openservice.aliexpress.com; create the app; read the **Open Platform Developer Residency Rules** [P: X7].
2. Request the dropshipping API permissions; set the callback URL `<callback_base_url>/public/v1/connect/oauth/callback`.
3. App approval / going online (lifts the pre-launch call limits). If Owletly is a commercial ISV for many merchants, the authorisation is tied to an **AliExpress service-market** listing that merchants order; as a self-developed tool, authorisation is limited to accounts with a business relationship [P: X7] — founders' question (see report).
4. `OWLETLY_ALIEXPRESS_APP_KEY` and `OWLETLY_ALIEXPRESS_APP_SECRET` in the server's `.env` (D-1676; `deploy/prod/.env.example` §5.7, `gen-secrets.sh --check`, restart `core-api` and `core-worker`). Switch `connect.aliexpress.enabled` on.

## 7. Known limits and gaps

- **Closed 2026-12-04 (run 2):** connect drafts supplier orders from Owletly orders (`POST /v1/connect/sourcing/orders`), places them only after the owner confirms (job, ref `owletly:<sourcing order id>` = `out_order_id`), never pays (D-587), and polls tracking back onto the Owletly order every 2 hours.
- Ship-to country and currency: the connection's platform settings `ship_to` / `currency` (`Config.Settings`), then the grant's extras, then the region; defaults BD / USD.
- The freight query is for one unit to the country (no province / city codes).
- Buyer phone numbers are split for a short list of country prefixes (BD +880, IN, PK, LK, NP, US, GB, AE, SA, MY, SG); others go unsplit.
- Payment of supplier orders is the owner's, in AliExpress.

## 8. Sources (all read 2026-12-04; openservice.aliexpress.com documents fetched through the site's own document service)

- X1 [P] API call entry (API调用入口), docId 636
- X2 [P] HTTP request example (HTTP请求示例), docId 633 — worked signature examples
- X3 [P] Request parameters (请求参数), docId 635; common parameters on every API page (app_key, timestamp, access_token, sign_method, sign)
- X4 [P] Signature algorithm (签名算法), docId 634 — https://openservice.aliexpress.com/doc/doc.htm?nodeId=27493&docId=118729#/?docId=634
- X5 [P] User authorization in detail (用户授权详解), docId 989
- X6 [P] API `/auth/token/create`, `/auth/token/refresh` — https://openservice.aliexpress.com/doc/api.htm#/api?cid=3&path=/auth/token/create&methodType=GET/POST
- X7 [P] Configure seller authorization (配置商家授权), docId 639; Developer Residency Rules, docId 1992
- X8 [P] API `aliexpress.ds.text.search`
- X9 [P] API `aliexpress.ds.product.get`
- X10 [P] API `aliexpress.ds.freight.query`
- X11 [P] API `aliexpress.ds.order.create` (with its error codes)
- X12 [P] API `aliexpress.trade.ds.order.get`
- X13 [P] API `aliexpress.ds.order.tracking.get`
- X14 [P] FAQ order statuses (订单状态), docId 712
- X15 [P] FAQ "App Call Limited", docId 801

(API pages: `https://openservice.aliexpress.com/doc/api.htm#/api?path=<api name>&methodType=GET/POST`.)
