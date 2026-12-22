# Amazon (Selling Partner API) — live connector for Owletly connect

> Status: **Built, dormant** (live gate F-3) · Owner: `connect` module team · Written 2026-12-04 by engineering (integration research + adapter)
> Decisions: [D-739 to D-746](../../decisions/decision-log.md) · Design: [ADR-0025](../../adr/0025-owletly-connect-commerce-platforms.md) §3 · Module: [`modules/connect.md`](../modules/connect.md)
> Code: `services/core/internal/integrations/commerce/amazon.go` (connect, orders, shipments), `amazon_catalog.go` (listings, stock), `amazon_finance.go` (payouts), tests `amazon_test.go`, fixtures `testdata/amazon/`
>
> Source tags: **[P]** Amazon's own documentation or published API models; **[S]** secondary source; **[U]** unconfirmed — check in the SP-API sandbox or with Amazon before relying on it. Nothing here has run against Amazon: the contract tests replay documented shapes on an `httptest` server.

## 1. What it does

| Capability (profile) | SP-API operation | Direction |
|---|---|---|
| connect | Login with Amazon **website authorization workflow** → LWA token exchange; Sellers `getMarketplaceParticipations` | owner → Amazon consent → Owletly |
| `orders.read` | Orders API **v2026-01-01** `searchOrders` (`lastUpdatedAfter` + `paginationToken`), `getOrder` | Amazon → Owletly (poll) |
| `customers.read` | the same, `includedData=BUYER,RECIPIENT` (PII only with a PII role) | Amazon → Owletly |
| `fulfillment.write` | Orders API v0 `confirmShipment` (merchant-fulfilled orders) | Owletly → Amazon |
| `catalog.read` | Listings Items **2021-08-01** `searchListingsItems` | Amazon → Owletly |
| `catalog.write` | Listings Items `putListingsItem` (offer-only on an existing ASIN), `patchListingsItem` (price) | Owletly → Amazon |
| `inventory.write` | Listings Items `patchListingsItem` `fulfillment_availability` (merchant-fulfilled quantity) | Owletly → Amazon |
| `inventory.read` | FBA Inventory **v1** `getInventorySummaries` (fulfillable units) | Amazon → Owletly |
| `payouts.read` | Finances **v0** `listFinancialEventGroups` + `listFinancialEventsByGroupId` | Amazon → Owletly → books |

Amazon collects the buyer's money; Owletly records it as `platform_collected` and reconciles the settlement in books (D-587, D-742). Orders that Amazon ships (FBA) are marked `fulfilled_by_channel`, so no courier is booked.

## 2. Versions and endpoints (pinned 2026-12-04)

- Orders API **v2026-01-01** for reading [P: A2, A3]. Amazon deprecated the v0 `getOrders`, `getOrder`, `getOrderItems`, `getOrderAddress`, `getOrderBuyerInfo` and `getOrderItemsBuyerInfo`; integrations **must migrate by 2027-03-27** [P: A3]. `confirmShipment` stays on v0 (it is not in the deprecation list) [P: A3, A4].
- Listings Items **2021-08-01**, FBA Inventory **v1**, Finances **v0**, Sellers **v1** [P: A4].
- Regional endpoints [P: A5]: North America `https://sellingpartnerapi-na.amazon.com` (us-east-1), Europe `https://sellingpartnerapi-eu.amazon.com` (eu-west-1; also Middle East, India, Africa), Far East `https://sellingpartnerapi-fe.amazon.com` (us-west-2).
- Every call carries `x-amz-access-token` (the LWA access token), `x-amz-date` and a `user-agent` naming the app [P: A6]. AWS Signature Version 4 is no longer required (removed by Amazon in October 2023) [S; U: re-check before go-live].
- Marketplace ids and Seller Central URLs: the table in `amazon.go` is copied from the SP-API "Marketplace IDs" and "Seller Central URLs" pages [P: A7, A8]. Bangladesh is not an Amazon marketplace; a Bangladeshi seller sells on one of these (commonly US, UK, DE, IN, AE).

## 3. Connect (authorization)

```mermaid
sequenceDiagram
    participant O as Owner (console)
    participant C as connect
    participant SC as Seller Central
    participant LWA as api.amazon.com (LWA)
    participant SP as SP-API (region)
    O->>C: POST /v1/connect/connections {platform: amazon, region: GB}
    C-->>O: authorize_url
    O->>SC: /apps/authorize/consent?application_id=…&state=…&redirect_uri=…[&version=beta]
    SC-->>C: GET /public/v1/connect/oauth/callback?state&selling_partner_id&spapi_oauth_code
    C->>LWA: POST /auth/o2/token grant_type=authorization_code (code valid 5 min)
    LWA-->>C: access_token (1 h) + refresh_token
    C->>SP: GET /sellers/v1/marketplaceParticipations (NA, EU, FE until one accepts the token)
    C->>C: seal tokens + {region, marketplace_ids, currency} (vault)
```

- Consent URL: `<Seller Central of the chosen marketplace>/apps/authorize/consent?application_id=<SP-API app id>&state=<connect state>` plus `version=beta` while the app is a draft [P: A1]. The owner picks the marketplace with `region` (a country code; default US).
- Amazon returns `state`, `selling_partner_id` and `spapi_oauth_code` (not `code`) to the redirect URI; the adapter reads `spapi_oauth_code` from the callback query [P: A1].
- Token exchange: `POST https://api.amazon.com/auth/o2/token`, form `grant_type=authorization_code, code, redirect_uri, client_id, client_secret`; answer `access_token, token_type=bearer, expires_in=3600, refresh_token` [P: A1]. Refresh: `grant_type=refresh_token`; the refresh token does not rotate [P: A6].
- The refresh token is issued for one selling region; the adapter finds it by calling `getMarketplaceParticipations` on each regional endpoint (the requested marketplace's region first) and keeps the region and the participating marketplaces in the sealed `Grant.Extra`.
- **Revocation:** the SP-API has no token-revocation endpoint. Disconnect deletes the sealed tokens; the owner removes the app in Seller Central (Apps and Services → Manage Your Apps). `Revoke` returns `capability_not_supported`.
- **Roles (scopes):** SP-API permissions are roles granted to the app in the Solution Provider Portal, not OAuth scopes. Needed: *Inventory and Order Tracking*, *Product Listing*, *Amazon Fulfillment*, *Finance and Accounting*; optional restricted *Direct-to-Consumer Shipping* (buyer name and full address for merchant-fulfilled orders) or *Tax Invoicing / Tax Remittance* [P: A9].

## 4. Orders

- `GET /orders/2026-01-01/orders?marketplaceIds=…&lastUpdatedAfter=…&maxResultsPerPage=100&includedData=PROCEEDS,FULFILLMENT,PACKAGES,CANCELLATION,RECIPIENT,TAX[,BUYER]` [P: A2] (`TAX` since 2026-12-05: who remits the tax).
- Cursor (opaque to connect): `{window start, paginationToken, newest lastUpdatedTime seen}`. A page with `pagination.nextToken` keeps the window and the token (Amazon requires the same parameters with the token; the token lives 24 h). The last page moves the window to Amazon's `lastUpdatedBefore`, or to the newest update seen. An expired token (HTTP 400) restarts the window; imports are idempotent. The first sync looks back 30 days.
- **PII.** v2026-01-01 needs **no Restricted Data Token**: buyer name, email and the full address come back only when the app holds a PII role [P: A3, A9]. Without one, `city`, `districtOrCounty`, `postalCode` and `countryCode` are always returned [P: A9], the customer is `masked`, and connect keeps no buyer PII. The adapter asks for `BUYER` only when the operator says the role is granted (`pii_role=true` in the app or connection extras; see §9) **and** the buyer-data retention below is in force. This replaces the RDT path the task described (decision proposed, §10).
- **Retention (binding, 2026-12-05 review).** Amazon's Data Protection Policy allows buyer PII only until about 30 days after the order is delivered (or cancelled). connect enforces it for **every** Amazon order, with or without the PII role (`RECIPIENT` addresses too): `commerce.Profile.PIIRetentionDays = 30`; the retention sweep ([connect.md](../modules/connect.md) §8, `retention.go`) erases the order snapshot's buyer data in sales and the crm contacts that came only from those orders 30 days after `order_links.closed_at` (the channel reported delivered / cancelled / returned / refunded), or 90 days after the order was placed when no final status came, on disconnected connections too, and records `pii_redacted_at` (audit `connect.privacy.retention`). The adapter refuses to use the PII role unless `Config.PIIRetentionDays` is set within 1..30 (`amzPIIAllowed`): `pii_role=true` without the retention asks for no `BUYER`. Orders, amounts and books entries stay.
- Amounts: `proceeds.breakdowns` (`ITEM`, `SHIPPING`, `GIFT_WRAP`, `COD_FEE`, `TAX`, `DISCOUNT`, `DELIVERY_TIP`, `OTHER`) as exact decimal strings, converted to minor units (half-even). Line unit price = ITEM subtotal ÷ quantity (a remainder becomes line discount), item `DISCOUNT` → line discount, `SHIPPING + GIFT_WRAP + COD_FEE + OTHER + DELIVERY_TIP` → shipping, `TAX` → tax, `grandTotal` → total.
- **Marketplace-facilitator tax** (2026-12-05 review). The TAX dataset's `tax.taxCollections[].model` (order or item level; schema `orders_2026-01-01.json`) is `MARKETPLACE_FACILITATOR` when Amazon collects and remits the tax itself (every US state with a sales tax; UK / EU deemed supplier for sellers established elsewhere — Owletly's Bangladeshi merchants). Such an order is **not taxed for the merchant**: `ExternalOrder.RemitTax` takes the tax out of the amounts (exclusive breakdowns: out of the total; an inclusive one: out of the lines and shipping in proportion), `TaxRemittedByChannel` + `ChannelRemittedTax` record it, and connect imports the order untaxed (sales lines `CHANNEL_REMITTED`, 0 bp — never the workspace's own VAT either). Without the dataset, Amazon.com orders (`ATVPDKIKX0DER`) are treated the same; other marketplaces keep the tax as the seller's. Before, the tax was booked as the workspace's VAT output and the settlement's withheld amount was expensed again (misc).

### Status mapping

| `fulfillment.fulfillmentStatus` | order status | payment status | note |
|---|---|---|---|
| `PENDING`, `PENDING_AVAILABILITY` | `pending` | `pending` | not yet confirmed; nothing reserved by Amazon |
| `UNSHIPPED` | `paid` | `paid` | ready to ship (Amazon charges at shipment; recorded as channel-collected) |
| `PARTIALLY_SHIPPED` | `processing` | `paid` | |
| `SHIPPED` | `shipped` (`delivered` when every package is `DELIVERED`) | `paid` | |
| `CANCELLED` | `cancelled` | `pending` | connect skips it or cancels the Owletly order |
| `UNFULFILLABLE` | `pending` | `pending` | multi-channel FBA edge case; no action |
| `fulfilledBy = AMAZON` | — | — | `fulfilled_by_channel = true` (FBA) |

## 5. Shipments, listings and stock

- **confirmShipment** (`POST /orders/v0/orders/{id}/shipmentConfirmation`, 204): `marketplaceId`, `packageDetail{packageReferenceId (positive number), carrierCode, carrierName when Other, trackingNumber, shipDate, orderItems[{orderItemId, quantity}]}` [P: A4]. Known carriers map to Amazon's carrier codes; Bangladeshi couriers (Pathao, Steadfast, RedX) go as `Other` with the name. A retry with a tracking number already on the order returns that package (idempotent). FBA orders are refused (`channel_fulfils`).
- **Listings.** Owletly never creates a new Amazon catalog item (that needs the full product-type schema and often brand approval). It puts an **offer** on an existing ASIN: `PUT /listings/2021-08-01/items/{sellerId}/{sku}` with `productType: PRODUCT`, `requirements: LISTING_OFFER_ONLY` and attributes `condition_type`, `externally_assigned_product_identifier` (the variant's GTIN/EAN/UPC) or `merchant_suggested_asin` (an `asin` product attribute), `purchasable_offer` (price as an exact decimal) and `fulfillment_availability` (`DEFAULT` = merchant-fulfilled quantity) [P: A4; U: confirm the generic PRODUCT type in the sandbox]. An `INVALID` submission returns Amazon's first ERROR issue to the owner (`listing_invalid`). A variant without GTIN or ASIN is refused (`amazon_needs_asin`).
- One variant = one seller SKU. A multi-variant Owletly listing's external id is its SKUs joined by commas (SKUs with commas are refused).
- **Stock.** `patchListingsItem` replaces `/attributes/fulfillment_availability` with `{fulfillment_channel_code: DEFAULT, quantity}`. **FBA guard:** writing a DEFAULT quantity to an FBA SKU would convert the offer to merchant-fulfilled, so every quantity write first reads the SKU's fulfillment availability and leaves FBA SKUs alone (the push is reported applied: a failure would make connect pause the product on every channel). Price updates on FBA SKUs omit the quantity. Pausing sets the merchant quantity to 0 (Amazon has no pause switch for an offer); resuming is the next inventory push.
- **FBA stock read** (`inventory.read`): `GET /fba/inventory/v1/summaries?details=true&granularityType=Marketplace&granularityId=…&marketplaceIds=…&sellerSkus=…` in batches of 50 SKUs; `fulfillableQuantity` is returned as the level at location `FBA:<marketplace id>` [P: A4].

## 6. Payouts (settlements)

A financial event group is one settlement period. Only **Closed** groups become payouts (connect books a payout once; open groups still change). For each closed group the adapter reads its events and builds:

| Payout field | From |
|---|---|
| `net` | the group's `OriginalTotal` (what Amazon disbursed, or charged when negative) |
| `gross` | item charges of `ShipmentEventList` (Principal, ShippingCharge, Tax, GiftWrap, …) **net of `ItemTaxWithheldList`** (the marketplace-facilitator tax Amazon keeps to remit; 2026-12-05) |
| `fees` | every fee (`ItemFeeList`, `ShipmentFeeList`, `OrderFeeList`, `ServiceFeeEventList`), minus fees Amazon returned on refunds |
| `shipping` | fees whose type names shipping (e.g. `ShippingHB`, `ShippingChargeback`), not FBA fulfilment fees |
| `refunds` | item charge adjustments of `RefundEventList`, net of the withheld tax Amazon gives back |
| `adjustments` | the remainder (promotions, reserves, reimbursements, …) so that net = gross − fees − shipping − refunds + adjustments exactly |

Payout lines are per Amazon order (sale, fee, shipping, refund) plus one adjustment line. `FundTransferStatus` `Succeeded` → `paid`, `Failed` → `failed`, anything else → `in_transit`. The window starts 90 days back and then follows the oldest still-open group.

## 7. Notifications and polling

Amazon delivers notifications (`ORDER_CHANGE`, `LISTINGS_ITEM_STATUS_CHANGE`, `FBA_INVENTORY_AVAILABILITY_CHANGES`, …) to an **Amazon SQS queue or Amazon EventBridge**, not to an HTTPS webhook [P: A10]. Owletly has no AWS account in this build, so the adapter registers **no webhook verifier** and connect polls (`orders_poll_interval_seconds`, default 300 s). Later option: an SQS consumer (needs an AWS account and the queue policy that lets SP-API publish).

## 8. Limits and throttling

- Token bucket per operation per seller and app [P: A11]; defaults: `searchOrders` 0.0056 req/s burst 20; `getOrder` 0.5/30; `confirmShipment` 2/10; listings PUT/PATCH 5/10 and 5/5; `searchListingsItems` 5/5; FBA summaries 2/2; finances 0.5/30; `getMarketplaceParticipations` 0.016/15 [P: A2, A4].
- HTTP 429 → `*RateLimitError` with `RetryAfter = ⌈1 / x-amzn-RateLimit-Limit⌉` seconds (for `searchOrders` that is 179 s), else 2 s; connect defers the job. 5xx → retryable outage. 403 with an expired or invalid token → `channel_unauthorized` (reconnect); other 403 (a missing role) → `channel_forbidden`.
- **Fees.** Amazon announced SP-API developer fees for 2026 (an annual fee and per-call charges), postponed them in March 2026 and **cancelled them on 2026-05-12** ("will not move forward with SP-API usage and annual fees at this time") [P: A12; S: A13]. No SP-API cost is planned; watch for a new proposal.

## 9. Go-live steps (team)

1. **Solution Provider Portal** registration as a public developer (Owletly as a solution provider), developer profile and the **data-protection questionnaire**; request the roles of §3. A PII role (*Direct-to-Consumer Shipping*) triggers Amazon's **Data Protection Policy** review (encryption at rest and in transit, access control, incident response within 24 h, retention limits — Owletly's 30-day retention is built in (§4), annual assessment) — **founders' question F-3**: do we want buyer PII at all, or ship with masked buyers?
2. Create the app (draft), set the **OAuth redirect URI** `<callback_base_url>/public/v1/connect/oauth/callback` and the log-in URI (the console).
3. Put Owletly's app in the server's `.env` (D-1676): `OWLETLY_AMAZON_APP_ID` (the SP-API application id, `amzn1.sp.solution…`), `OWLETLY_AMAZON_CLIENT_ID` and `OWLETLY_AMAZON_CLIENT_SECRET` (Login with Amazon); connect passes the application id as `AppCredentials.Extra["application_id"]` (the older `"<application id>|<LWA client id>"` form in the client id still parses). While the app is a draft, `version=beta` must be added to the consent URL: `connect.set_app_extras {platform: amazon, extra: {version: "beta"}}` (public extras `pii_role`, `lwa_token_url` the same way).
4. Test with a seller in the SP-API **sandbox** (`https://sandbox.sellingpartnerapi-{region}.amazon.com`: set the adapter's base URL override with `{region}`) and with a real test seller using the draft app.
5. Publish the app (Selling Partner Appstore listing optional), switch `connect.amazon.enabled` on.

## 10. Decisions taken here (proposed for the log)

- Read orders with **Orders API v2026-01-01**, not v0 (v0 reads must be gone by 2027-03-27). PII comes by role, not by Restricted Data Token; `BUYER` is requested only when the role is declared granted and the 30-day retention is in force (2026-12-05).
- Offer-only listings on existing ASINs (GTIN or ASIN required); no new catalog items.
- Never write a merchant quantity to an FBA SKU.
- Only closed settlement groups are payouts; the residual goes to adjustments so books always balance.
- Poll by default; no SQS/EventBridge in this build.

## 11. Known limits and gaps

- **Closed 2026-12-04 (run 2):** operators set `AppCredentials.Extra` (`version`, `pii_role`, `lwa_token_url`; since CRED-2, 2026-12-22, with `connect.set_app_extras`, while `application_id` comes from `OWLETLY_AMAZON_APP_ID`); the `app|client` form in `client_id` still works. Per-connection platform settings `region` and `marketplace_ids` (`Config.Settings`) override what was discovered at connect. FBA SKUs are reported `Variant.ChannelHeld` / `InventoryResult.ChannelHeld`: connect marks the link and never pushes to it.
- One connection = one region; the payout and listing reads use the first participating marketplace of that region (multi-marketplace sellers in EU see one marketplace's listings and payouts in its currency).
- Payout lines are stored by connect (`connect.payout_lines`) and sale lines settle their orders (clearing view); fee lines net per-order fees connect booked (none for Amazon: fees come in the settlement).
- `UNFULFILLABLE` orders are left pending. Cancelled items with quantity 0 are dropped; a fully cancelled order carries one zero line so connect can record the skip.
- Order-item tax is ignored in favour of the order-level TAX breakdown; tax-inclusive marketplaces validate through the tax-inclusive branch of `ExternalOrder.Validate`. A facilitator order is facilitator as a whole (one item's `taxCollections` is enough).

## 12. Sources (all read 2026-12-04)

- A1 [P] Website authorization workflow — https://developer-docs.amazon.com/sp-api/docs/website-authorization-workflow
- A2 [P] Orders API v2026-01-01 model `orders_2026-01-01.json` — https://github.com/amzn/selling-partner-api-models/tree/main/models/orders-api-model ; reference https://developer-docs.amazon.com/sp-api/reference/searchorders
- A3 [P] Orders API migration guide and changelog "Introducing the Orders API v2026-01-01" — https://developer-docs.amazon.com/sp-api/docs/orders-api-migration-guide , https://developer-docs.amazon.com/sp-api/changelog/new-introducing-the-orders-api-v2026-01-01
- A4 [P] Models `ordersV0.json`, `listingsItems_2021-08-01.json`, `fbaInventory.json`, `financesV0.json`, `sellers.json` — https://github.com/amzn/selling-partner-api-models
- A5 [P] SP-API endpoints — https://developer-docs.amazon.com/sp-api/docs/sp-api-endpoints
- A6 [P] Connecting to the Selling Partner API — https://developer-docs.amazon.com/sp-api/docs/connecting-to-the-selling-partner-api
- A7 [P] Marketplace IDs — https://developer-docs.amazon.com/sp-api/docs/marketplace-ids
- A8 [P] Seller Central URLs — https://developer-docs.amazon.com/sp-api/docs/seller-central-urls
- A9 [P] Access Orders PII — https://developer-docs.amazon.com/sp-api/docs/access-orders-pii ; roles — https://developer-docs.amazon.com/sp-api/docs/roles-in-the-selling-partner-api
- A10 [P] Notifications API (SQS / EventBridge destinations) — https://developer-docs.amazon.com/sp-api/docs/notifications-api
- A11 [P] Usage plans and rate limits — https://developer-docs.amazon.com/sp-api/docs/usage-plans-and-rate-limits
- A12 [P] Cancellation of third-party developer SP-API fees (2026-05-12) — https://developer.amazonservices.com/cancellation-of-sp-api-fees
- A13 [S] Adweek, "Amazon scraps planned API fees after backlash" — https://www.adweek.com/commerce/exclusive-amazon-scraps-planned-api-fees-after-backlash-from-tech-firms/ ; ppc.land — https://ppc.land/amazon-drops-sp-api-fees-after-developer-pushback

(The docs host `developer-docs.amazon.com` now redirects to `developer-docs.amazon`.)
