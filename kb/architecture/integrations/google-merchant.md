# Google Merchant Center (Merchant API) — live connector for Owletly connect

> Status: **Built, dormant** (live gate F-5) · Owner: `connect` module team · Written 2026-12-04 by engineering (integration research + adapter)
> Decisions: [D-739 to D-746](../../decisions/decision-log.md) · Design: [ADR-0025](../../adr/0025-owletly-connect-commerce-platforms.md) §3 · Module: [`modules/connect.md`](../modules/connect.md)
> Code: `services/core/internal/integrations/commerce/google.go`, tests `google_test.go`, fixtures `testdata/google_merchant/`
>
> Source tags: **[P]** Google's documentation or discovery documents; **[S]** secondary; **[U]** unconfirmed. Nothing here has run against Google.

## 1. What it does

Puts the owner's Owletly products on Google (Shopping ads, free listings, local inventory) and keeps their availability current. Google sends shoppers to the shop's own page, so there are **no orders, payouts or webhooks** on this channel.

| Capability (profile) | Merchant API v1 | Direction |
|---|---|---|
| connect | Google OAuth 2.0 (offline), `accounts_v1 accounts.list`, `datasources_v1` find-or-create | owner → Google consent → Owletly |
| `catalog.read` | `products_v1 accounts.products.list` / `.get` (processed products with status and issues) | Google → Owletly |
| `catalog.write` | `products_v1 accounts.productInputs:insert`, `.patch` | Owletly → Google |
| `inventory.write` | `productInputs.patch` (online `availability`), `inventories_v1 localInventories:insert` (per store) | Owletly → Google |

## 2. Versions

- **Merchant API v1** sub-APIs `products_v1`, `inventories_v1`, `accounts_v1`, `datasources_v1` at `https://merchantapi.googleapis.com` (discovery revision 20261202) [P: G1].
- The **Content API for Shopping was sunset on 2026-08-18**; this adapter never calls it [P: G2; S: G3]. The v1beta `channel~language~label~offer` product names are not used (v1 names are `content_language~feed_label~offer_id`) [P: G1].

## 3. Connect (Google OAuth)

- Consent: `https://accounts.google.com/o/oauth2/v2/auth?response_type=code&client_id=…&redirect_uri=…&scope=https://www.googleapis.com/auth/content&state=…&access_type=offline&prompt=consent&include_granted_scopes=true` — `access_type=offline` + `prompt=consent` make Google issue a refresh token [P: G4].
- Token: `POST https://oauth2.googleapis.com/token` (form, client id and secret). The adapter refuses a grant whose `scope` lacks the content scope (granular consent: the owner can untick it) and one without a refresh token. Refresh keeps the refresh token. Revoke on disconnect: `POST https://oauth2.googleapis.com/revoke` (`token=<refresh token>`; a 400 `invalid_token` means already revoked) [P: G4].
- Account: `GET /accounts/v1/accounts` lists the Merchant Center accounts the user can reach; the first non-test account is connected. `languageCode` gives the products' content language and feed label (`en-GB` → `en`, `GB`; no region → `BD`).
- Data source: products must be inserted into an **API primary data source** [P: G1]. The adapter reuses one named `Owletly` (input `API`; any casing, the ones created before D-1081 are `owletly`) or creates it with `POST /datasources/v1/accounts/{a}/dataSources {displayName: Owletly, primaryProductDataSource: {}}` (no feed label or language: it accepts every label and language Owletly sends). Its name is kept sealed in the grant.

## 4. Products and status

- One Owletly variant = one Google product: `offerId` = SKU (≤ 50 characters), `itemGroupId` = the Owletly template id when there are several variants, `contentLanguage`, `feedLabel`. Insert: `POST /products/v1/accounts/{a}/productInputs:insert?dataSource=…` with `productAttributes{title ≤ 150, description (plain text ≤ 5000), link, imageLink, additionalImageLinks (≤ 10), price{amountMicros, currencyCode}, salePrice, availability, gtins, identifierExists=false when there is no GTIN or brand, itemGroupId, color, size, condition NEW}`. An insert with the same offer id, language and data source **replaces** the input: create and update are the same call (idempotent) [P: G1].
- Money: `amountMicros` = minor units × 10^(6 − currency exponent), exact integers both ways.
- Processing is asynchronous ("several minutes"); a published listing starts as `draft` [P: G1].
- Status of a processed product (`productStatus.destinationStatuses`):

| Google | Owletly listing status |
|---|---|
| `archived` | `archived` |
| `pause = ALL` | `paused` |
| approved in any country | `active` |
| only disapproved | `paused` (the owner sees the issues) |
| pending / no status yet | `draft` |

- **Disapprovals reach the owner**: `ProductIssues(ctx, ids)` returns each `itemLevelIssues` entry (`code`, `severity` NOT_IMPACTED / DEMOTED / DISAPPROVED, `attribute`, description, detail, documentation link, countries, fixable when `resolution = merchant_action`), disapprovals first, as `commerce.GoogleProductIssue`. The `Listing` contract has no issue field yet, so connect reaches it with a type assertion (gap).
- Pause / resume: `PATCH …/productInputs/{id}?dataSource=…&updateMask=productAttributes.pause` with `pause: ALL`; resume sends the mask without a value (an attribute in the mask without a value is removed) [P: G1, G5]. Ids in paths use the unpadded base64url form the API accepts, so offer ids with `/` work [P: G1].
- A listing's external id is its product ids joined by commas.

## 5. Stock

- Online: `PATCH …/productInputs/{id}?dataSource=…&updateMask=productAttributes.availability` with `IN_STOCK` / `OUT_OF_STOCK` [P: G5]. Google holds no quantity for online offers.
- In-store (`location_map` of the connection → Business Profile store codes): `POST /inventories/v1/accounts/{a}/products/{id}/localInventories:insert {storeCode, localInventoryAttributes{availability (IN_STOCK, LIMITED_AVAILABILITY below 3, OUT_OF_STOCK), quantity}}` [P: G1].
- Only inputs in Owletly's **API** data source can be patched; products that come from a file or Merchant Center UI feed can be read and linked but not updated (`dataSource`: "Only API data sources are supported") [P: G1].

## 6. Notifications

Merchant API product-status push notifications (`notificationsubscriptions`, event `PRODUCT_STATUS_CHANGE`) POST `{"message":{"data": base64}}` to a public HTTPS callback; the documentation describes **no signature or token to authenticate them** [P: G6]. A webhook Owletly cannot verify is not accepted (ADR-0025), so status is polled (`products.list`) and no verifier is registered.

## 7. Limits

- Per-method quotas per minute (rolling window) and per day, adjusted automatically for growing accounts. Exceeding them returns HTTP 429 `RESOURCE_EXHAUSTED` ("Quota per minute exceeded…", reason `quotaExceeded`) [P: G7]. The adapter maps any `RESOURCE_EXHAUSTED` to `*RateLimitError` with 60 s when there is no `Retry-After`; 403 `PERMISSION_DENIED` → `channel_forbidden`; 401 → reconnect.
- `products.list` page size ≤ 1000 (default 25) [P: G1].

## 8. Go-live steps (team)

1. Google Cloud project owned by Owletly; enable the **Merchant API**; OAuth consent screen (external, production); OAuth client (web) with the redirect URI `<callback_base_url>/public/v1/connect/oauth/callback`.
2. **OAuth app verification**: `https://www.googleapis.com/auth/content` is a sensitive scope, so Google verifies the app (privacy policy, homepage on owletly.com, demo video of the consent and use) before other users can connect without the "unverified app" screen; until then only test users (≤ 100) work — **founders' question F-5** (approve the verification submission and the public privacy policy wording) [P: G4; U: confirm the scope's classification at submission].
3. Register the GCP project with Merchant Center if Google asks for developer registration on first call [U].
4. `OWLETLY_GOOGLE_CLIENT_ID` and `OWLETLY_GOOGLE_CLIENT_SECRET` in the server's `.env` (D-1676; `deploy/prod/.env.example` §5.7, `gen-secrets.sh --check`, restart `core-api` and `core-worker`). Switch `connect.google_merchant.enabled` on.

## 9. Known limits and gaps

- **Closed 2026-12-04 (run 2):** connect sets `ListingInput.CheckoutURL` to the product's Owletly checkout link (`contracts.Links`, profile `landing_link`) and the adapter sends it as `link`; without the checkout module the link is empty and Google's disapproval reaches the owner as `Listing.Issues` on the link. `ListingInput.Category` → `googleProductCategory`; attributes `brand` and `condition` (NEW, USED, REFURBISHED).
- The feed label / content language / target country come from the connection's platform settings (`feed_label`, `content_language`, `country`) first, then what was recorded at connect.
- Checkout links live at most checkout's `max_link_ttl_hours` (90 days); a re-publish refreshes them (nothing re-publishes on a schedule yet).
- Variants of one item group split across `products.list` pages show as two listings.
- Shopping ads targeting Bangladesh may not be available; free listings and other target countries work [U].

## 10. Sources (all read 2026-12-04)

- G1 [P] Merchant API discovery documents `products_v1`, `inventories_v1`, `accounts_v1`, `datasources_v1`, `notifications_v1` — `https://merchantapi.googleapis.com/$discovery/rest?version=<sub-api>` ; reference — https://developers.google.com/merchant/api/reference/rest/products_v1/accounts.productInputs/insert
- G2 [P] Content API for Shopping deprecation and sunset — https://developers.google.com/shopping-content/guides/sunset
- G3 [S] Search Engine Land, "Google's new Merchant API replaces Content API for Shopping" — https://searchengineland.com/google-content-api-shopping-new-merchant-api-460937
- G4 [P] Using OAuth 2.0 for web server applications — https://developers.google.com/identity/protocols/oauth2/web-server (the app-verification requirements for sensitive scopes are in Google Cloud's OAuth consent-screen help; not re-read for this document [U])
- G5 [P] Make frequent updates to your products (updateMask `productAttributes.availability`) — https://developers.google.com/merchant/api/guides/products/frequent-updates
- G6 [P] Notifications overview — https://developers.google.com/merchant/api/guides/notifications/overview
- G7 [P] Quotas — https://developers.google.com/merchant/api/guides/quotas-limits/quotas
