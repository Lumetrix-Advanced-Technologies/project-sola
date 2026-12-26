# Meta (Facebook, Instagram, WhatsApp) — one-click connect, catalog and Conversions API

> Status: **Built; simulator end to end, live dormant** (live gate F-2) · Updated 2026-12-05 (minor fixes: §2 version table and guard, Embedded Signup v27.0 assessed, §12.1 user hash keyed with OWLETLY_PII_PEPPER; review: §2 Marketing API lifetimes; simulator webhook secret only in dev / test) · 2026-12-04 (data deletion callback, message-tag policy, one Meta app, landing links) · Owner: `closer` module team (Meta messaging, ADR-0013) with `connect` (Apps & channels) · Written 2026-12-04 by engineering (Meta integration)
> Decisions: [D-739 to D-746](../../decisions/decision-log.md) (D-744 Meta) · Design: [ADR-0025](../../adr/0025-owletly-connect-commerce-platforms.md) §3-§4, [ADR-0013](../../adr/0013-official-meta-cloud-apis-only.md) · Modules: [`closer.md`](../modules/closer.md) §14, [`connect.md`](../modules/connect.md)
> Code: `services/core/internal/modules/closer/meta_*.go`, `capi.go`, migration `0004_meta_connect.sql` · `services/core/internal/modules/connect/meta.go` (owner API) · `services/core/internal/contracts/metachannels.go` (port) · `services/core/internal/integrations/channel/meta_connect*.go` (Graph onboarding + simulator) · `services/core/internal/integrations/ads/capi.go` (Conversions API) · `services/core/internal/integrations/commerce/meta_catalog.go` (catalog adapter) · SDK `packages/sdk/src/modules/connectMeta.ts`
>
> Source tags: **[P]** Meta's own documentation (list in §16, read 2026-12-04); **[S]** secondary source; **[U]** unconfirmed — built to the most likely shape and isolated so a correction is one line. Nothing here has run against Meta: no credentials exist.

## 1. What the founders asked and the answer

> "We can integrate this with the seller's Facebook page and the seller can control chat interactions of Meta platforms via our system, right?"

**Yes.** The seller clicks **Connect Facebook & Instagram** (Facebook Login for Business) or **Connect WhatsApp** (WhatsApp Embedded Signup v4, Owletly as Tech Provider) in Owletly connect → *Apps & channels*. Owletly stores the tokens sealed, subscribes its Meta app to the webhooks and creates owlKEEPER's channel accounts, so the inbox, the AI agent with human takeover, comment → private reply and broadcasts work **without pasting a token**. The same login can put the shop's products into its Meta catalog (Facebook & Instagram Shops, offsite checkout to the shop's Owletly checkout link) and Owletly reports sales that came from Meta through the **Conversions API**. Everything runs today on the simulator; live needs Meta's App Review, Business Verification and Tech Provider enrolment (§12, founders' question F-2).

| What | How | Where |
|---|---|---|
| Pages + Messenger | Facebook Login for Business → page tokens (sealed per page) → `POST /{page-id}/subscribed_apps` → closer channel account `messenger/<page id>` | closer `meta_connect.go` |
| Instagram DMs + comments | the professional account linked to a granted page (`instagram_business_account`), messaged with the page token (Instagram API with Facebook Login) → channel account `instagram/<ig id>` | same |
| WhatsApp | Embedded Signup v4 → business token → `POST /{waba-id}/subscribed_apps`, `POST /{phone-number-id}/register` (PIN, within 14 days) → channel account `whatsapp/<phone number id>`; the shop's own WABA pays for its conversations | same |
| Catalog | commerce platform `meta_catalog`: Catalog Batch API items with variants (item groups), stock, price, images, `link` = Owletly checkout link; product sets | `commerce/meta_catalog.go` via connect's generic engine |
| Conversions API | Purchase / InitiateCheckout / LeadSubmitted for orders and chats that came from Meta, hashed customer data, `event_id` dedup | closer `capi.go` + `ads/capi.go` |

## 2. Version pin and the version guard

Graph API **v26.0** everywhere (D-793; `metaapi.Pinned`, used by `channel.MetaGraphVersion`, `ads.DefaultGraphVersion`
and the commerce profile `meta_catalog`). v26.0 was released 2026-07-29; v27.0 (2026-11-04) is the newest. Nothing
Owletly calls changed between v26.0 and v27.0 for these endpoints [U].

**Two lifetimes behind one version string.** Meta numbers the Graph API and the Marketing API together, but they live
differently:

| Family | Calls Owletly makes with it | Lifetime | Setting (2026-12-05) |
|---|---|---|---|
| Graph API | messaging and onboarding: Send API, `subscribed_apps`, `debug_token`, `/me/accounts`, WhatsApp register, the Facebook Login dialog and code exchange | "at least 2 years"; in practice until two years after the **next** version's release | closer `graph_api_version` |
| **Marketing API** | the **Conversions API** (`/{dataset}/events`, closer `capi.go` → `ads.SendEvents`), the **catalog** `items_batch` / product sets (`commerce/meta_catalog.go`), pulse **ads insights** and campaigns (`ads/meta.go`) | about **12-13 months**; 90 days of grace after a new version, then the old one stops (or, since May 2024, unaffected endpoints are moved up a version) | closer `marketing_api_version` (CAPI), pulse `meta_graph_api_version` (insights) |

The catalog's login (Graph) and its `items_batch` (Marketing) share the `api_version` of Owletly's Meta app
(`connect.set_app_extras` for `meta_catalog`), so that one setting is checked against both families.

**Version table** (code: `services/core/internal/integrations/metaapi/versions.go`, sources in its package comment;
read from Meta's pages on 2026-12-05):

| Version | Released | Graph API available until | Marketing API available until |
|---|---|---|---|
| v20.0 | 2024-05-21 | 2026-09-24 (expired) | no longer listed: expired by 2026-11-10 |
| v21.0 | 2024-10-02 | 2027-01-21 | no longer listed: expired by 2026-11-10 |
| v22.0 | 2025-01-21 | 2027-05-20 | no longer listed: expired by 2026-11-10 |
| v23.0 | 2025-05-29 | 2027-10-08 | no longer listed: expired by 2026-11-10 |
| v24.0 | 2025-10-08 | 2028-02-18 | 2026-11-10 (expired) |
| v25.0 | 2026-02-18 | 2028-07-29 | **2027-02-23** |
| **v26.0** (pinned) | 2026-07-29 | TBD (estimate 2028-07-29) | TBD (**estimate 2027-07-29**) |
| v27.0 | 2026-11-04 | TBD (estimate 2028-11-04) | TBD (estimate 2027-11-04) |

Sources: Graph API changelog https://developers.facebook.com/docs/graph-api/changelog · Graph API versioning
https://developers.facebook.com/docs/graph-api/guides/versioning · Marketing API changelog
https://developers.facebook.com/docs/marketing-api/marketing-api-changelog · Marketing API versioning
https://developers.facebook.com/docs/marketing-api/overview/versioning. Where Meta's table says TBD Owletly uses a
conservative estimate (Graph: release + 2 years, the policy's floor; Marketing: release + 12 months, the shortest
lifetime seen) so the warnings come early, never late; an estimate is labelled "estimated" everywhere it is shown.

**The guard (built 2026-12-05).**

* **Settings validation** (`settings` "x-check", `metaapi/settings_check.go`): closer `graph_api_version` (Graph),
  closer `marketing_api_version` (Marketing; new, default the pin — CAPI used the Graph setting before), pulse
  `meta_graph_api_version` (Marketing) and the Meta app's `api_version` in `connect.set_app_extras` (both
  families) refuse a version that is not in the table ("v99.0 is not a Meta API version Owletly knows (…); add a newer
  version to Owletly's version table first") and one whose **announced** expiry has passed for a family it serves
  ("Meta's Marketing API … v24.0 expired on 2026-11-10 …; move to v27.0"), with a 400 field error. The check runs on
  a write that sets or changes the value: a stored value that expires later never blocks an unrelated edit of the same
  layer (ops PATCH merges the layer) — the daily check and health report it instead. A version whose *estimated*
  expiry passed is accepted (Meta has not announced it) and reported as critical.
* **Daily check** (job `closer.meta_api_versions`, every 24 h): grades every version in use — the pins, closer's two
  settings and pulse's (platform-wide, and the workspaces that override them, counted, never named) and the Meta app's
  `api_version` — per family. Each threshold it reaches, **90, 30 and 7 days** before the expiry and the expiry itself,
  is announced **once** (`closer.meta_api_version_warnings`, keyed by version, family, threshold and expiry date — an
  estimate replaced by Meta's date warns again): event **`closer.meta_api_version.expiry_warned`** (platform-wide:
  version, family, expiry, announced, days left, threshold, level, sentence, newest, sources) and a `warn` log line.
* **Ops health**: closer `Health().details.meta_api_versions` (`pinned`, `newest`, `worst`, every version in use with
  its family, expiry, days left, level `ok | notice | warning | critical | expired | unknown`, a plain sentence and
  where it is configured, and `warnings`); the module is **degraded** from 30 days before an expiry of a version in use
  (and for an expired or unknown one). `details.meta_connect` shows `graph_version` and `marketing_version`.

**Moving the pin.** Once a year, before the Marketing expiry Meta announces for the pinned version (the 90-day notice is
the reminder): add any newer version Meta released to the table (one row here and in `versions.go`), move
`metaapi.Pinned` (or `GraphPin` / `MarketingPin` alone — they are separate constants), read the changelog of every
version in between for the endpoints in the table above, run the Meta contract tests, and update platform-wide
overrides. Workspace overrides are reported by the daily check.

**Embedded Signup sample uses v27.0 (assessed 2026-12-05).** Meta's WhatsApp Embedded Signup implementation page
(M9) sets the JavaScript SDK's `FB.init({version})` to "the latest API version: v27.0". The page names no minimum
version, and the Embedded Signup flow version (v4, the `extras` of `FB.login`) is independent of the Graph API
version. Owletly's console initialises the SDK with the `graph_version` that `POST /v1/connect/meta/start` returns
(closer `graph_api_version`, v26.0), a supported Graph version (expiry TBD, estimated 2028). **Outcome: keep v26.0;
no change needed.** The token exchange, `subscribed_apps` and `register` calls work the same on both versions [U: not
yet run against Meta]. Move Embedded Signup with the pin at the next yearly move (to v27.0 or newer), not separately.

## 3. Where the code lives (and why)

ADR-0025 §1 makes connect the owner of connections and sealed credentials, and reserved `connect/meta.go` + migration `0003_*` for Meta. connect's Meta extension point is **HTTP only** (`metaRoutes`): connect's manifest, `Init`, jobs, event subscriptions, actions and health have no Meta hook, and the shared connect files must not change for Meta work. Token health needs a periodic job, CAPI needs order events, and the send path needs per-page tokens on every message — so the engine lives in **closer** (the owner of Meta messaging since ADR-0013, whose manifest this work owns), exposed through a contracts port:

* `contracts.MetaChannels` (new file `contracts/metachannels.go`, provided by closer): status, start, complete Facebook / WhatsApp, re-subscribe, token check, disconnect, simulated inbound. No method returns a token.
* `connect/meta.go` mounts the owner API `/v1/connect/meta/*` on that port (permissions `connect.read` / `connect.manage`), so the seller sees Meta next to every other platform in *Apps & channels*.
* Tokens are sealed by `platform/vault` in closer's tables with **one purpose per login and per asset** (`closer:meta_login:<id>:token`, `closer:meta_asset:<id>:token`, `closer:meta_asset:<id>:pin`), so a page token never opens as another page's. Migration `connect/0003_*` stays unused (connect's next migration remains `0004_*`).
* The catalog is a normal connect connection of platform `meta_catalog` (the commerce adapter + connect's engine), with its own login (`catalog_management`, `business_management`).

## 4. Facebook & Instagram connect

**Live** [P: M1, M2, M3, M5, M6, M7]

1. `POST /v1/connect/meta/facebook/start` → `{state, app_id, config_id, graph_version, login_options}`. The console loads the Facebook JS SDK and calls `FB.login(cb, {config_id, response_type: 'code', override_default_response_type: true})` (Facebook Login for Business: the **configuration** replaces `scope`; the seller picks Pages and Instagram accounts in Meta's dialog).
2. `POST /v1/connect/meta/facebook/complete {state, code, page_ids?, instagram_ids?}`: the state must be this workspace's open session (hashed, single use, 15 minutes).
3. `GET /oauth/access_token?client_id&client_secret&code` (no `redirect_uri` for JS SDK codes) → token. `GET /debug_token?input_token=` with the **app token** (`app_id|app_secret`) checks `is_valid`, the app id, `type`, `expires_at` (0 = never), `data_access_expires_at`, `scopes` and `granular_scopes`; missing `pages_show_list`, `pages_manage_metadata` or `pages_messaging` → 422 `meta_permission_missing` naming them. A user token expiring within 24 h is exchanged for a long-lived one (`grant_type=fb_exchange_token`, ~60 days); a business integration system user token (`SYSTEM_USER`) never expires and is kept as is.
4. `GET /me`, then `GET /me/accounts?fields=id,name,category,tasks,access_token,instagram_business_account{id,username,name}` (paged with the `after` cursor; `paging.next` is never followed because it embeds the token). Page tokens derived from a long-lived user token **do not expire** [P: M2]. A page whose `tasks` lack MESSAGING / MANAGE / MODERATE is refused (the person cannot message as the page).
5. Per page: `POST /{page-id}/subscribed_apps?subscribed_fields=messages,messaging_postbacks,messaging_referrals,message_deliveries,message_reads,feed` with the page token [P: M4, M5]; the asset records the fields and the state (`subscribed` | `partial` | `failed` | `unsubscribed`).
6. closer's channel account (`messenger/<page id>`, `instagram/<ig id>`) is created or reconnected in the same transaction as the asset; the webhook route is claimed (a page another workspace holds is refused with a warning, the rest still connects).

Instagram: one app uses one login type; Owletly uses **Instagram API with Facebook Login** (the IG professional account linked to a Page, messaged with that Page's token) [P: M7, M8]. Instagram DMs ride on the Page subscription; Instagram **comments** need the app-level `instagram` webhook object with `comments` (and Advanced Access) [P: M7] — an App Dashboard step (§12). The IG asset stores the page token sealed under its own purpose.

**Simulator**: `start` returns `consent_url` = `<callback_base_url>/public/v1/closer/meta/consent?state=…` (closer setting `meta_public_base_url` overrides). The **TEST consent page** lists the workspace's simulated world — two Pages (one with a linked Instagram account) and a WhatsApp Business account with two numbers, ids deterministic from the tenant id (`channel.SimulatedMetaWorld`) — and answers with a 303 to the console: `?meta=facebook&state=…&code=SIMCODE.…` (or `?meta=…&error=access_denied`). The code encodes what was picked; closer stores its hash with the session and refuses any other code (a forged grant does not work). The simulator's tokens encode the same grant, so every step is stateless across processes. Strict headers: `Content-Security-Policy: default-src 'none'; …; frame-ancestors 'none'`, `no-store`, `no-referrer`; it never asks for a password and says TEST on every line. Simulated webhooks are signed with `channel.SimulatorAppSecret` when `OWLETLY_META_APP_SECRET` is not set (the app secret is a platform credential of the server environment since D-1676 / CRED-2, never a setting) (simulator mode with `OWLETLY_ENV` dev / test only; a simulator-mode staging deployment, `OWLETLY_ENV=prod`, derives its own secret from `OWLETLY_LINK_SECRET` because the simulator secret is in the public source — 2026-12-05 review).

## 5. WhatsApp Embedded Signup v4 (Tech Provider)

[P: M9, M10, M11, M12]

1. `POST /v1/connect/meta/whatsapp/start` → `{state, app_id, config_id, login_options: {config_id, response_type: 'code', override_default_response_type: true, extras: {setup: {}}}}`. The console runs `FB.login` and listens for the `WA_EMBEDDED_SIGNUP` message event; `event: 'FINISH'` carries `waba_id`, `phone_number_id`, `business_id` (`CANCEL` carries `current_step`).
2. `POST /v1/connect/meta/whatsapp/complete {state, code, waba_id, phone_number_id, business_id?, pin?}`.
3. Code → business token (`GET /oauth/access_token`). `debug_token` must show `whatsapp_business_management` and `whatsapp_business_messaging`; when granular target ids are reported the WABA must be among them (**the browser's ids are not trusted**: `GET /{waba-id}/phone_numbers` must contain the number, too).
4. `POST /{waba-id}/subscribed_apps` (webhooks for the shop's WABA).
5. `POST /{phone-number-id}/register {messaging_product: "whatsapp", pin}` — "a phone number must be registered up to 14 days after going through the Embedded Signup flow" [P: M11]. The PIN is the number's two-step verification PIN: the owner may give one; otherwise Owletly generates 6 random digits and keeps it sealed (`closer:meta_asset:<id>:pin`; the owner can reset it in WhatsApp Manager). A failed registration is retried by every check inside the window (`register_by` = signup + 14 days is shown); after it the state is `expired` (re-run the signup).
6. Billing: the number lives in **the shop's own WABA**; the shop adds its payment method in WhatsApp Manager and Meta bills the shop for its conversations [P: M10 step 6]. Owletly never pays for or holds any of it (D-587).

Embedded Signup v2 is deprecated on 2026-10-15 [P: search result of M11]; only v4 is implemented.

## 6. Token health, re-authorisation, re-subscription, disconnect

* **Check** (`POST /meta/check`, action `closer.meta_refresh_tokens`, hourly sweep `closer.meta_sweep` → per-workspace `closer.meta_check` every `meta_check_interval_hours`, default 6): `debug_token` per login; invalid or past `expires_at` → login and its assets `reauth_required`, closer channel accounts `needs_attention` (the console asks the owner to connect again). Valid → re-seal with the current vault key (this is also the vault rotation path for Meta tokens), re-derive page tokens from `/me/accounts` (a page no longer granted → `reauth_required`), read `GET /{page-id}/subscribed_apps` / `GET /{waba-id}/subscribed_apps` and **repair** a missing subscription, refresh the number's quality rating, retry a pending registration. A recovered asset brings its channel account back to `connected`.
* **Re-subscribe** (`POST /meta/resubscribe {asset_id?}`, action `closer.meta_resubscribe {channel_account_id?}`).
* **Disconnect** (`POST /meta/disconnect {asset_id | login_id | all}`, dangerous action `closer.meta_disconnect`): `DELETE /{page-id}/subscribed_apps` / `DELETE /{waba-id}/subscribed_apps` (a WABA only when none of its numbers stays connected), sealed tokens and PIN deleted, channel accounts disconnected (webhook routes released: later webhooks for that page are acknowledged and dropped). A page takes its Instagram account along. Conversations, messages and orders stay. Owletly does **not** call `DELETE /me/permissions`: it would also cut the same person's Meta catalog connection (same app); the owner can remove Owletly in Meta Business Integrations.
* **Pasted tokens** (`meta_page_access_token`, `whatsapp_access_token`, `whatsapp_phone_number_id`) remain as the **developer** fallback: a send uses the one-click asset's token when the conversation's account is a one-click asset; without one, **live mode refuses the pasted settings** (`pasted_token_refused`, the message stored as failed and the owner asked to connect with one click; `channel_not_connected` when there is no pasted token either) unless the operator-only flag `closer.pasted_token_fallback` allows them for the workspace (2026-12-22, beta plan A6; the simulators never need it). A thread without a page id (comment replies started by another module) uses the channel's only active asset; with several it falls back the same way. Closer's health reports `meta_pasted_tokens` (workspaces holding a pasted token, their active one-click assets, whether the fallback is allowed, the global layer) and is degraded in live while any is left. Test: `TestMetaPastedTokenFallbackRefusedInLive`.

## 7. The Meta catalog (platform `meta_catalog`)

[P: M1, M15, M16, M17, M18, M19]

* **Connect**: connect's standard flow (`POST /v1/connect/connections {"platform": "meta_catalog"}`) with the Facebook Login for Business dialog `https://www.facebook.com/v26.0/dialog/oauth` (`config_id` + `response_type=code` + `override_default_response_type=true` when the app credentials carry a configuration id; otherwise `scope=catalog_management,business_management`). Code exchange as in §4, short-lived user tokens made long-lived; no refresh token (`Refresh` → `ErrUnsupported`; an expired login errors the connection with `reconnect_required`).
* **Catalog select / create**: `GET /me/businesses` → first business; `GET /{business-id}/owned_product_catalogs` → a commerce catalog named `Owletly` (any casing: the ones created before D-1081 are `owletly`), else the first commerce catalog, else `POST /{business-id}/owned_product_catalogs {name: Owletly, vertical: commerce}`. The connection's account id is the catalog id.
* **Items**: `POST /{catalog-id}/items_batch {item_type: PRODUCT_ITEM, allow_upsert, requests: [{method: UPDATE, data}]}`, one item per Owletly variant: `id` = SKU (the retailer id, ≤ 100), `title` (≤ 200; "Title - Variant"), `description` (plain text ≤ 9,999; HTML stripped), `availability` in stock / out of stock, `condition` new, `price` "1850.00 BDT" (`sale_price` when a compare-at price is higher; exact from minor units), `link` = **the variant's Owletly landing link** `<callback_base_url>/public/v1/connect/l/<slug>?v=<variant>` (since 2026-12-04: a stable, non-expiring URL that gives each visitor their own fresh checkout link for that variant; before, one single-use checkout link was published, which broke after the first order and after 90 days — [connect.md](../modules/connect.md) §2) (Shops checkout on Facebook/Instagram ended 2025-09-04; buyers check out on the seller's own pages [S: S1]), `image_link` + `additional_image_link` [U: comma-separated as in feeds], `brand` (variant option or the business name), `item_group_id` = Owletly template id when there are variants, `quantity_to_sell_on_facebook`, `color`, `size`, `gtin` (8-14 digits), `status` active / archived. Partial updates (stock, pause) use `allow_upsert: false` so an unknown item is never created with stock fields only.
* **Batch status / issues**: one `GET /{catalog-id}/check_batch_request_status?handle=` right after the upsert; `validation_status` and processing errors per retailer id become `MetaItemIssue`s: all variants refused → 422 `meta_catalog_rejected` with Meta's messages; some refused → the listing without them; still processing → `draft`. `BatchStatus(ctx, handle)` is callable through a type assertion (the commerce `Listing` has no issues field yet: §15).
* **Stock**: `SetInventory` → `quantity_to_sell_on_facebook` + `availability` per item, 1,000 per call (Meta allows 5,000, recommends < 3,000); an unknown item is a permanent failure (connect's oversell guard counts it). Pause / resume → `status: archived / active`.
* **Read**: `GET /{catalog-id}/products` (fields incl. `retailer_product_group_id`, formatted `price` parsed exactly), grouped into listings; paging by `after`.
* **Product sets**: `UpsertProductSet(existingID, name, retailerIDs)` → `POST /{catalog-id}/product_sets {name, filter: {"retailer_id": {"is_any": [...]}}}` or `POST /{product-set-id}` (type assertion).
* **Errors and limits**: 190/102/463/467 → `ErrUnauthorized`; 4/17/32/613/80000-80014 and 429 → `*RateLimitError` with `estimated_time_to_regain_access` (minutes) from `X-Business-Use-Case-Usage`, default 60 s; 1/2/5xx → retryable; 10/3/200-299/294/403 → `channel_forbidden`; `100/33` → `ErrNotFound`. Every call carries `appsecret_proof`; tokens never appear in errors.
* **Revoke** on disconnect: `DELETE /me/permissions/catalog_management` only (the person's Page/WhatsApp connections keep working) [U]; a system user token cannot be revoked this way (→ `ErrUnsupported`, credentials are still deleted).

## 8. Conversions API

[P: M20, M21, M22, M23]

* **Events**: `Purchase` when an order from Meta is confirmed (`sales.order.ready_for_dispatch`; setting `capi_purchase_on: placed` uses `pending_verification`), `InitiateCheckout` when the agent sends a checkout link in a Meta conversation (cart value when quoted), `LeadSubmitted` when a click-to-message ad starts a conversation.
* **Consent per workspace** (setting `capi_mode`): `off`; `meta_sources` (**default**: only orders whose source is a Meta ad or post — `source.ad_id` / `post_id` — or a Meta conversation, and leads/checkouts in Meta conversations); `all_orders` (every Owletly order). Orders imported from another marketplace are **never** sent (another platform's buyers are not shared with Meta). Ops flag `closer.capi` switches it off platform-wide or per workspace.
* **action_source** (documented values): Messenger / Instagram / WhatsApp conversations → `business_messaging` with `messaging_channel` and the documented ids (`page_id` + `page_scoped_user_id`; `instagram_business_account_id` + `ig_sid`; `whatsapp_business_account_id` + `ctwa_clid` — WhatsApp only when the chat came from a click-to-WhatsApp ad, which carries `ctwa_clid`); other Meta-sourced orders → `system_generated`. `website` would need `event_source_url` and `client_user_agent`, which Owletly does not hold for an order [P: M21].
* **Customer data**: normalised then SHA-256 (lowercase hex) at send time and never stored: `ph` (digits, leading zeros dropped, country code added — `capi_default_country_code` 880 for national numbers), `em` (trimmed, lowercase), `fn`/`ln` (lowercase, no punctuation, UTF-8), `ct` (district), `zp`, `country` (lowercase ISO 3166), `external_id` (the crm contact id) [P: M22]. `ads.ValidateEvent` refuses any customer-information value that is not a SHA-256 digest, so raw PII cannot leave even by mistake; ids Meta wants unhashed (page id, PSID, IGSID, ctwa_clid) stay as they are.
* **Dedup and retries**: `event_id` = `owletly.purchase.<order id>` / `owletly.checkout.<conversation>.<cart digest>` / `owletly.lead.<conversation>.<ad id>`; one row per event in `closer.capi_events` (no customer data); Meta counts an `event_name` + `event_id` once, so `closer.capi_resend {order_id? | since_hours ≤ 168, failed_only?}` is always safe. Job `closer.capi_send`: 8 attempts with backoff for outages and throttling; 4xx → `failed` with Meta's message; older than 7 days → `skipped` (Meta rejects the whole request) [P: M20].
* **Dataset and token**: a messaging event goes to its page's (or WABA's) dataset — `POST /{page-id}/dataset` returns the existing dataset or creates one [P: M23] (`/{waba-id}/dataset` [U]) — cached in the asset; other events to `capi_dataset_id` or the first connected page's dataset. Sent with that asset's sealed token (needs `page_events`, `instagram_manage_events`, `whatsapp_business_manage_events`), `partner_agent: owletly`, `appsecret_proof`. `test_event_code`: setting `capi_test_event_code` (dev); in simulator mode always `TEST_OWLETLY_SIM`.

## 9. Meta's messaging policy, enforced in code

| Rule | Where |
|---|---|
| 24-hour customer-service window: free-form replies only while it is open | `OutboundRule` (closer `window.go`), `messaging_window_hours` (24) |
| Outside the window on Messenger / Instagram: **only a person's reply** with the `HUMAN_AGENT` tag, within **7 days** of the customer's last message [P: M14, M25]; marketing never | `OutboundRule` (`OutboundHuman`): a staff member typing in the inbox. An API key (automations, an AI assistant over MCP), the AI agent and other modules' notices are **automated**: refused (`outside_messaging_window`, with what to do instead). A person after 7 days: refused ("ask the customer to message the page again") |
| `POST_PURCHASE_UPDATE` (and `ACCOUNT_UPDATE`, `CONFIRMED_EVENT_UPDATE`): **retired by Meta on 27 April 2026** — "all API requests containing the Message Tags … will receive error code 100" [P: M25]. Their replacement, Messenger utility messages, is not offered in Bangladesh | `OutboundRule` (`OutboundOrderUpdate`): an order update generated from an order event used the tag on Messenger only before `PostPurchaseTagRetiredAt`; since then order updates outside 24 h are refused and not retried (`notifyErr`); Instagram never had it. Owletly never sends the tag on anything else (before 2026-12-04 every late transactional message — vouchers, other modules' notices, late AI replies — was tagged `POST_PURCHASE_UPDATE`, a policy risk) |
| WhatsApp outside the window: approved templates only | `OutboundRule` → `ModeTemplate`; broadcasts and order updates use `season_broadcast_template` / `order_update_template` |
| **One private reply per comment, within 7 days of the comment** [P: M13] | `PrivateReplyRule` in closer's delivery (new 2026-12-04): a second private reply → 422 `private_reply_used`; after 7 days → 422 `private_reply_window_closed`; the agent job does not retry these |
| Marketing needs opt-in | broadcasts / `contracts.Messenger` (crm consent) |

## 10. Manifest controls (ops)

| Kind | Key | Default | Effect |
|---|---|---|---|
| flag | `closer.meta_connect` | on | one-click connect available; off → `start` / `complete` refuse (503 `meta_connect_disabled`); connected accounts keep working |
| flag | `connect.meta_catalog.enabled` (connect) | on in simulator; off in live until F-2 | catalog sync of Meta (connect's per-platform flag) |
| flag | `closer.capi` | on | Conversions API events (each workspace's `capi_mode` still applies) |
| app credentials | **server environment `OWLETLY_META_APP_ID`, `OWLETLY_META_APP_SECRET`, `OWLETLY_META_VERIFY_TOKEN`** (D-1676, 2026-12-22; `deploy/prod/.env.example` §5.7; `gen-secrets.sh --check`) plus the public configuration ids `connect.set_app_extras {platform: "meta_catalog", extra: {config_id, whatsapp_config_id}, api_version?}` | — | **Owletly's one Meta app** (2026-12-04): the catalog login, one-click Pages / Instagram / WhatsApp connect, webhook signatures and handshake, the Conversions API, pulse's `appsecret_proof` and the data deletion callback all read it (`contracts.MetaApp`, provided by connect from the integrations hub's credentials, cached 30 s; closer, live and pulse read the same hub). The ops health / `GET /v1/connect/meta` shows `app_source: platform_env`. Since CRED-2 (2026-12-22) the environment is the **only** source of the id and secret: the sealed connect row of the pre-D-1676 flow (`connect.set_app_credentials`, `OWLETLY_CONNECT_*`, `app_source: connect_app_credentials`) is gone — migration connect 0053 dropped its columns — and no settings layer holds the secret or the verify token |
| setting | `meta_app_id`, `meta_login_config_id`, `whatsapp_signup_config_id`, `meta_public_base_url`, `meta_check_interval_hours` (6), `graph_api_version` (v26.0), `graph_api_base_url` | — | closer's public ids: `meta_app_id` is **the development fallback for the app id alone** while `OWLETLY_META_APP_ID` is unset (`app_source: closer_settings`, never ready without the environment); the configuration ids yield to connect's extras when set. `meta_app_secret` and `meta_verify_token` are **no longer settings** (CRED-2: the schema refuses them, migration closer 0012 cleared stored values); `meta_public_base_url`, the check interval and the Graph version/base stay closer settings |
| setting | `capi_mode` (meta_sources), `capi_purchase_on` (confirmed), `capi_dataset_id`, `capi_test_event_code`, `capi_default_country_code` (880) | — | Conversions API (per workspace) |
| action | `closer.meta_resubscribe {channel_account_id?}` | — | subscribe the webhooks again |
| action | `closer.meta_refresh_tokens {login_id?}` | — | token health, re-derive / re-seal, repair subscriptions, retry registration |
| action (dangerous) | `closer.meta_disconnect {channel_account_id? \| login_id? \| all?, reason?}` | — | §6 |
| action | `closer.capi_resend {order_id? \| since_hours?, failed_only?}` | — | resend events (dedup by `event_id`) |
| health | closer `Health().details.meta_connect` | — | per workspace: assets, invalid tokens, tokens expiring within 7 days, subscription problems, WhatsApp registrations pending / overdue (> 12 days), CAPI sent / failed in 24 h; module **degraded** while any token is invalid, a subscription is broken or a registration is overdue. Since 2026-12-05 also `details.meta_api_versions` (every Meta API version in use graded per family, §2; degraded from 30 days before an expiry) |

The catalog's own health (lag, errors, rate limit) is connect's per-connection health.

## 11. Data (closer migration `0004_meta_connect.sql`)

All tenant tables with **forced RLS** (`TestMetaConnectRLSIsolation`): `closer.meta_sessions` (state hashed, single use, 15 min; simulator: code hash + picks), `closer.meta_logins` (sealed token, hint, key id, type, scopes, expiry, status), `closer.meta_assets` (channel, account id, parent page / WABA, sealed token, subscription and registration state, sealed PIN, `next_check_at`; linked to `closer.channel_accounts`), `closer.capi_events` (no customer data). SECURITY DEFINER (ids and counters only): `closer.meta_session_route(state_hash, now)` (the consent page carries only the state), `closer.meta_due_tenants(now, limit)` (sweep), `closer.meta_health(now)` (ops).

## 12. App Review checklist and go-live (founders' question F-2)

Every permission needs **Advanced Access** through App Review (screencast + use-case text per permission) after **Business Verification** of Owletly's business portfolio [P: M12].

| Permission | Feature that uses it |
|---|---|
| `pages_show_list` | list the Pages the seller granted (`/me/accounts`) |
| `pages_manage_metadata` | subscribe / read / remove Owletly's webhooks on a Page (`/{page-id}/subscribed_apps`); create the page's CAPI dataset |
| `pages_messaging` | Messenger inbox: Send API replies, the AI agent, broadcasts within policy, Private Replies to comments |
| `pages_read_engagement` | Page feed webhooks (comments → private replies) and post context in the inbox |
| `instagram_basic` | read the Instagram professional account linked to a Page (id, username) |
| `instagram_manage_messages` | Instagram Direct inbox through the Page token |
| `instagram_manage_comments` | Instagram comment webhooks and private replies to them |
| `business_management` | business portfolios and catalogs; system-user tokens of Facebook Login for Business; WABA access from Embedded Signup |
| `catalog_management` | Meta catalog: items_batch, batch status, product sets (`meta_catalog`) |
| `whatsapp_business_management` | Embedded Signup: WABA phone numbers, `/{waba-id}/subscribed_apps`, `/{phone-number-id}/register` |
| `whatsapp_business_messaging` | WhatsApp Cloud API sends (inbox, agent, templates outside the window) |
| `page_events` | Conversions API business-messaging events on Messenger (dataset of the Page) [P: M23] |
| `instagram_manage_events` | Conversions API events on Instagram [P: M23] |
| `whatsapp_business_manage_events` | Conversions API events on WhatsApp (click-to-WhatsApp) [P: M23] |
| `ads_read` | pulse's ad spend (Insights), already built; needed only when a workspace uses pulse's Meta spend |
| `ads_management` | only if `capi_dataset_id` points at an ad-account pixel the page token cannot reach (otherwise not requested) |
| Human Agent (Messenger feature) | `HUMAN_AGENT` message tag for human replies 24 h – 7 days after the customer's message |

**Go-live steps** (in order; each is an operator / founder action, not code):

1. **Business Verification** of Owletly's business portfolio (2-5 business days) [P/S: M12].
2. Create Owletly's Meta app (Business type); set its **privacy policy URL**, terms URL, app icon, and the two callbacks of §12.1 (**Data Deletion Request URL** — Facebook Login requirement for App Review — and **Deauthorize Callback URL**).
3. **Facebook Login for Business configurations**: (a) "Pages + Instagram" with the messaging, Instagram and catalog permissions above, token type *system-user access token* (never expires) or user token; (b) "WhatsApp Embedded Signup" (v4). Configure the app **once**, in the server's `.env` (D-1676): `OWLETLY_META_APP_ID=<app id>`, `OWLETLY_META_APP_SECRET`, `OWLETLY_META_VERIFY_TOKEN` (`deploy/prod/.env.example` §5.7; `gen-secrets.sh --check`; restart `core-api` and `core-worker`), then the public configuration ids with `connect.set_app_extras {"platform": "meta_catalog", "api_version": "v26.0", "extra": {"config_id": "<configuration (a) id>", "whatsapp_config_id": "<configuration (b) id>"}}`. closer, live, pulse and the catalog all read the one app (the catalog login uses `config_id`); `GET /v1/connect/meta` must show `app_source: platform_env`. Nothing of the app's secret is typed into ops or stored in the database any more (CRED-2, 2026-12-22): the former sealed row and the `meta_app_secret` / `meta_verify_token` settings were removed; closer's `meta_app_id` remains a development fallback for the public id only.
4. **Webhooks** in the App Dashboard: object `page` (messages, messaging_postbacks, messaging_referrals, message_deliveries, message_reads, feed) and `instagram` (messages, messaging_postbacks, comments, …) → `https://<api origin>/hooks/closer/meta`; object `whatsapp_business_account` (messages) → `https://<api origin>/hooks/closer/whatsapp`; verify token = the app's `verify_token` extra (§12 step 3).
5. **App Review** with Advanced Access for the table above (+ Human Agent feature).
6. **Tech Provider** enrolment for WhatsApp, then **Access Verification** (~5 business days); Meta then allows onboarding up to **200 new WhatsApp customers per rolling 7 days** [S: M12 search summary].
7. Switch live: `OWLETLY_INTEGRATIONS_MODE=live`, flags `closer.meta_connect` and `connect.meta_catalog.enabled` on (catalog off by default in live), `closer.capi` on; set the console's JS SDK to load `https://connect.facebook.net/en_US/sdk.js` with `app_id` from `start`.
8. Smoke test with a test page and a test WhatsApp number of the team's own business (Events Manager → Test events with `capi_test_event_code`).

### 12.1 Data deletion and deauthorize callbacks (App Dashboard fields)

Built 2026-12-04 (closer `meta_data_deletion.go`, migration `0005_meta_data_deletion.sql`). Fill these in the App
Dashboard:

| App Dashboard field | Value |
|---|---|
| App settings → Basic → **Data deletion** → "Data deletion callback URL" (Facebook Login → Settings shows the same field as **Data Deletion Request URL**) | `https://<api origin>/public/v1/closer/meta/data-deletion` |
| Facebook Login (for Business) → Settings → **Deauthorize callback URL** | `https://<api origin>/public/v1/closer/meta/deauthorize` |
| App settings → Basic → Privacy policy URL | Owletly's privacy policy (it must describe the deletion below) |

* **Request** [P: M26]: Meta POSTs the form field `signed_request` = `<base64url HMAC-SHA256 signature>.<base64url JSON payload>`, payload `{"algorithm": "HMAC-SHA256", "user_id": "<app-scoped user id>", "issued_at": …, "expires": …}`. Owletly verifies the HMAC of the encoded payload with **Owletly's Meta app secret** (`OWLETLY_META_APP_SECRET` through the integrations hub, D-1676 / CRED-2 — no settings fallback exists any more; the simulated app's secret only in simulator mode with none configured and `OWLETLY_ENV` dev / test — staging derives its own) in constant time, checks the algorithm, and refuses anything else with 400 `invalid_signed_request` (no detail). Pre-authentication limit: 30 requests per minute per address. Live without an app secret: 503 `meta_app_not_configured`.
* **Answer** (data deletion): `200 {"url": "<public origin>/public/v1/closer/meta/data-deletion/<code>", "confirmation_code": "<20 characters A-Z2-7>"}`. The deauthorize callback answers `200 {"status": "ok"}`. The public origin is closer's `meta_public_base_url`, else connect's `callback_base_url`.
* **What is erased** — in every workspace where that Facebook user connected Owletly (Facebook Login logins, looked up when the request arrives), by the job `closer.meta_data_deletion` (8 attempts): the login's sealed token; the Pages / Instagram accounts / WhatsApp numbers connected with it are **disconnected** (sealed tokens and PINs deleted, webhook subscriptions removed where Meta still allows, closer channel accounts disconnected); the login's **name and Facebook id are replaced** (`erased:<login id>`). An erasure is not postponed by a kill switch. **What stays**: conversations customers had with the shop and the shop's orders — that business's records (the status page says so and how to ask the shop).
* **Idempotent and private**: the request row (`closer.meta_data_deletions`, global, no RLS) holds an HMAC of the user id, the confirmation code (derived from the request, so Meta's retry of the same signed request gets the same code), the workspace / login ids and counters — never the user id. Each erased login is audited (`closer.meta_login.erased` with the code and counts). Since 2026-12-04 the audit log never records a person's Facebook id or name for Meta logins (`loginAuditView`).
* **Status page** `GET /public/v1/closer/meta/data-deletion/{code}`: HTML in plain English (received / completed / needs attention, what was deleted, what stays and why) with strict headers (CSP `default-src 'none'`, `no-store`, `no-referrer`); JSON with `Accept: application/json` (SDK `metaDataDeletionStatus`). Unknown code: 404.
* **The Meta catalog of the same person** (2026-12-05, run 4): a `meta_catalog` connection keeps the HMAC of the Facebook
  user who granted it (`connect.connections.meta_user_hash` — closer's own user hash, `contracts.MetaPrivacy.MetaUserHash`,
  keyed since 2026-12-05 with **`OWLETLY_PII_PEPPER`** — HMAC-SHA256(pepper, `owletly:meta:user:v1|` + app-scoped id),
  the server-side pepper of ADR-0010 that also keys the phone hashes, never stored in the database; the catalog adapter
  reads the app-scoped id from `GET /me?fields=id` at the code exchange and never stores it). The erasure job calls `contracts.MetaCatalogReview.FlagMetaCatalogUser(hash, code)`:
  each live catalog connection of that person is **flagged for an operator's review** (`privacy_review {reason
  meta_data_deletion, ref <confirmation code>}`, audited in its workspace; the request counts them in `catalog_flagged`).
  **Since P2i (NEW-16, 2026-12-07)** connect also **disconnects the catalog at once** (setting
  `meta_deletion_auto_disconnect`, on by default; the owners are told and reconnect in one click) with the operator's
  review due within `meta_deletion_review_days` (7); the status page says the access was disconnected straight away and
  the shop can reconnect through another administrator (review 2026-12-08: it still said "our team reviews it", and the
  public data-deletion page described a 30-day review — both corrected). The operator reads
  `GET /ops/v1/connect/meta/data-deletions` (each request with its `catalog_reviews`) and decides in **one action**, `connect.resolve_privacy_review {connection_id, decision: disconnect | keep, reason}`
  (disconnect = the usual disconnect: `catalog_management` revoked, credentials deleted, the hash cleared; keep = the
  flag cleared, e.g. the shop reconnected the catalog with another admin). **Rotating the Meta app secret no longer
  changes the hash** (2026-12-05 minor fixes; before, it was keyed with the app secret and every catalog connected
  before a rotation became unmatchable). Catalogs connected before 2026-12-05 keep a hash keyed with the app secret of
  that time: each deletion request also stores that **legacy** hash (`meta_data_deletions.legacy_user_hash`, keyed with
  the app secret configured when the request arrives) and the erasure job flags connections matching either (the
  pepper hash first). A legacy hash stops matching once that app secret is rotated: reconnect such a catalog (its hash
  becomes a pepper hash) before rotating. The pepper itself rotates by ADR-0010's procedure (`pepper_version`); the
  WhatsApp business token belongs to the business (its WABA), not to the person.

## 13. Security

* Tokens, PINs and the app secret never leave sealed form except inside the Graph call: not in API answers (`TestMetaConnectFacebookSimulator` asserts it), events, audit entries (`assertAuditClean` checks the audit log and the outbox), logs or errors (Graph errors are redacted; transport errors drop the URL). Hints (`••••abcd`) and expiries only.
* Consent sessions: 256-bit state, stored as SHA-256 only, single use, 15 minutes, bound to the workspace (another workspace cannot complete it) and the kind; simulator codes bound by hash; the TEST page refuses decided, expired and unknown states; return URLs are console paths only (connect's `returnURL`: no other origin).
* The browser-reported WABA and number are verified against the token's grant and the WABA's numbers. Pages without the messaging task are refused.
* Webhooks: X-Hub-Signature-256 over the raw body with Owletly's app secret (`OWLETLY_META_APP_SECRET`, D-1676), constant time, before parsing (unchanged closer path); the simulator secret applies only in simulator mode with no secret configured and `OWLETLY_ENV` dev / test (staging derives a per-deployment secret).
* Graph base URL: https only (http only for a loopback mock, settings pattern + adapter check); every call carries `appsecret_proof`. No merchant-supplied URL is fetched (the catalog's links and images are Owletly's own URLs passed to Meta).
* RLS forced on every new table; cross-tenant reads see nothing and writes fail (`TestMetaConnectRLSIsolation`); authz on every route (`TestConnectMetaRoutes`).

### 12.2 What ops sees (2026-12-05)

`GET /ops/v1/tenants/{tid}/connect/meta` (audited with the operator's access reason) answers one workspace's Meta
state: logins (kind, token hint, expiry, status, last error — **no name, a masked id**), assets (token expiry and
validity, subscribed fields, subscription state, WhatsApp registration state and deadline), CAPI counters, the app
source, and its `meta_catalog` connections (with any privacy review). `GET /ops/v1/connect/meta/data-deletions` lists
the deletion requests (ids, counters, workspace ids, `catalog_flagged`, the flagged connections). `GET
/ops/v1/connect/app-credentials` shows Owletly's Meta app (`meta_catalog`, `meta_app: true`): app id, masked secret and
verify-token hints and the variable each comes from (`source: platform_env`, `env: OWLETLY_META_APP_SECRET` / `OWLETLY_META_VERIFY_TOKEN`,
D-1676) and the `env` section listing every `OWLETLY_META_*` variable, set or not; `source: none` when the environment has no app. `GET
/ops/v1/credentials` shows the presence of every `OWLETLY_<PROVIDER>_*` variable. The ops console no longer
rebuilds these from audit entries ([connect.md](../modules/connect.md) §7.1).

Since 2026-12-12 (N-08) the ops Meta tab's workspaces table and the tenant page's Meta card list every channel connected
to the inbox (closer `Health().details.channels`, from `closer.channel_accounts`: one-click, pasted token, demo seed or
simulator) next to the one-click counters of `details.meta_connect`, which count `closer.meta_assets` only. Either list
that closer could not read (its `{error}`, a timed-out health check, or an owletly-core without closer migration 0011)
is shown as "could not be read", never as "none connected".

## 14. API (`/v1/connect/meta`, tenant from the credential)

| Route | Permission | |
|---|---|---|
| `GET /meta` | `connect.read` | status: logins, assets (token hint / expiry / validity, subscription, registration, `register_by`), CAPI counters, mode, flag, app readiness, Graph version |
| `POST /meta/{facebook\|whatsapp}/start {return_path?}` | `connect.manage` | 201 `MetaStart`; 503 `meta_connect_disabled`, 422 `meta_app_not_configured` (live) |
| `POST /meta/facebook/complete {state, code, page_ids?, instagram_ids?}` | `connect.manage` | status (+ `warnings`); 422 `meta_session_invalid` / `_expired` / `meta_consent_mismatch` / `meta_permission_missing` / `meta_asset_not_granted`, 409 `meta_session_used` |
| `POST /meta/whatsapp/complete {state, code, waba_id, phone_number_id, business_id?, pin?}` | `connect.manage` | status; 400 invalid ids / PIN |
| `POST /meta/resubscribe {asset_id?}` · `POST /meta/check {login_id?}` · `POST /meta/disconnect {asset_id \| login_id \| all, reason?}` | `connect.manage` | status (+ `warnings`) |
| `POST /meta/simulate {asset_id, text, kind?, sender_id?, sender_name?, ad_id?}` | `connect.manage` | simulator only (404 live): a signed Meta webhook through closer's real hook path → `{stored, conversation_id, …}` |
| `GET\|POST /public/v1/closer/meta/consent?state=` | none (state) | the simulator's TEST consent page (404 in live mode) |
| `POST /public/v1/closer/meta/data-deletion` · `POST /public/v1/closer/meta/deauthorize` | none (Meta's `signed_request`) | §12.1 |
| `GET /public/v1/closer/meta/data-deletion/{code}` | none (the code) | the deletion status page (HTML / JSON) |

SDK: `@owletly/sdk/modules/connectMeta` (`connectMeta.*`, `metaLoginOptions`, `parseMetaReturn`, `metaNeedsAttention`).

## 15. Gaps and open questions

* ~~Data deletion callback~~ — built 2026-12-04 (§12.1), with the deauthorize callback; since 2026-12-05 the catalog connection of the same person is matched and flagged for ops review (§12.1). Open: audit rows written before 2026-12-04 hold the Facebook id and name of logins (the audit log is append-only); Messenger utility messages (Meta's replacement for the retired order-update tags) are not built (not offered in Bangladesh).
* The commerce `Listing` contract has no issues / batch-handle field: Meta item issues surface as the upsert error or a dropped variant, and `BatchStatus` / `UpsertProductSet` need a type assertion from connect (no connect UI yet). Request: `Listing.Issues []ListingIssue` and a "poll pending batch" hook in provider.go / connect.
* ~~No `extra` map on connect's app credentials~~ — resolved (D-811): the catalog login uses `config_id` when the app credentials carry it.
* ~~`connect.rewrap_secrets` does not cover closer's Meta tables~~ — resolved 2026-12-04: it re-wraps every sealed value of every module (closer's login / asset tokens and PINs through `contracts.MetaSealedSecrets`, payments' credentials through `contracts.PaymentsSealedSecrets`).
* ~~One Meta app is configured twice~~ — resolved 2026-12-04: one app in connect's app credentials (§10, §12 step 3); closer's settings are the development fallback.
* `InitiateCheckout` value comes from the link turn's quote; checkout links sent by humans are not reported.
* Instagram comments need the app-level `instagram` webhook object (App Dashboard); Owletly cannot subscribe it per page [U].
* Unconfirmed shapes [U]: `additional_image_link` as a comma-separated string in items_batch; `GET /{waba-id}/subscribed_apps` → `whatsapp_business_api_data.id`; `POST /{waba-id}/dataset`; `DELETE /me/permissions/catalog_management`.

## 16. Sources (developers.facebook.com unless noted; read 2026-12-04)

* M1 Facebook Login for Business — configurations, `config_id`, `response_type=code`, `override_default_response_type`, code exchange: https://developers.facebook.com/docs/facebook-login/facebook-login-for-business
* M2 Long-lived access tokens (`fb_exchange_token`, ~60 days; page tokens from long-lived user tokens do not expire): https://developers.facebook.com/docs/facebook-login/guides/access-tokens/get-long-lived
* M3 `debug_token`: https://developers.facebook.com/docs/graph-api/reference/debug_token/
* M4 Page `subscribed_apps` (read, create, delete): https://developers.facebook.com/docs/graph-api/reference/page/subscribed_apps/
* M5 Messenger Platform webhooks (fields, `X-Hub-Signature-256`): https://developers.facebook.com/docs/messenger-platform/webhooks
* M6 Page node (`instagram_business_account`): https://developers.facebook.com/docs/graph-api/reference/page/
* M7 Instagram webhooks for Facebook Login (`/{page-id}/subscribed_apps`, comments need Advanced Access): https://developers.facebook.com/documentation/instagram-platform/webhooks/setup
* M8 Instagram Messaging — getting started (`instagram_basic`, `instagram_manage_messages`, `pages_manage_metadata`): https://developers.facebook.com/documentation/business-messaging/instagram-messaging/get-started
* M9 WhatsApp Embedded Signup — implementation (v4, `WA_EMBEDDED_SIGNUP`, `FINISH` / `CANCEL`): https://developers.facebook.com/docs/whatsapp/embedded-signup/implementation
* M10 Onboarding business customers as a Tech Provider (exchange, `subscribed_apps`, `register`, payment method): https://developers.facebook.com/docs/whatsapp/embedded-signup/onboarding-customers-as-a-tech-provider
* M11 Registering phone numbers / client phone numbers (`register`, 14-day window, v2 deprecation 2026-10-15): https://developers.facebook.com/documentation/business-messaging/whatsapp/solution-providers/registering-phone-numbers/ and https://developers.facebook.com/documentation/business-messaging/whatsapp/solution-providers/manage-phone-numbers
* M12 Become a Tech Provider (Business Verification, App Review, Access Verification, onboarding limits): https://developers.facebook.com/documentation/business-messaging/whatsapp/solution-providers/get-started-for-tech-providers
* M13 Private Replies (one message, within 7 days): https://developers.facebook.com/docs/messenger-platform/discovery/private-replies
* M14 Messenger policy overview (24-hour window, Human Agent 7 days): https://developers.facebook.com/docs/messenger-platform/policy/policy-overview
* M15 Catalog Batch API (`items_batch`, ≤ 5,000 requests, `allow_upsert`): https://developers.facebook.com/docs/marketing-api/catalog-batch/reference
* M16 `check_batch_request_status`: https://developers.facebook.com/docs/marketing-api/reference/product-catalog/check_batch_request_status/
* M17 Catalog fields (availability, price format, `item_group_id`, `quantity_to_sell_on_facebook`, status): https://developers.facebook.com/docs/commerce-platform/catalog/fields
* M18 Product sets (`filter` with `retailer_id` `is_any`): https://developers.facebook.com/docs/marketing-api/reference/product-catalog/product_sets/
* M19 Business `owned_product_catalogs`: https://developers.facebook.com/docs/marketing-api/reference/business/owned_product_catalogs/
* M20 Conversions API — using the API (`/{dataset}/events`, ≤ 1,000 events, `test_event_code`, 7-day limit): https://developers.facebook.com/docs/marketing-api/conversions-api/using-the-api
* M21 Server event parameters (`action_source` values, `event_id`): https://developers.facebook.com/docs/marketing-api/conversions-api/parameters/server-event
* M22 Customer information parameters (normalisation, hashing, unhashed ids): https://developers.facebook.com/docs/marketing-api/conversions-api/parameters/customer-information-parameters
* M23 Conversions API for business messaging (`business_messaging`, `messaging_channel`, per-channel ids, `/{page-id}/dataset`, permissions): https://developers.facebook.com/docs/marketing-api/conversions-api/business-messaging
* M24 Graph API changelog (versions and expiry dates): https://developers.facebook.com/docs/graph-api/changelog
* M25 Messenger Platform — Send a message (message tags; "Effective April 27th, 2026, all API requests containing the Message Tags CONFIRMED_EVENT_UPDATE, ACCOUNT_UPDATE, and POST_PURCHASE_UPDATE will receive error code 100"; Human Agent 7 days; utility messages), read 2026-12-04: https://developers.facebook.com/documentation/business-messaging/messenger-platform/send-messages
* M26 Data Deletion Request Callback (`signed_request`, HMAC-SHA256 with the app secret, `{url, confirmation_code}`, the status URL, HTTPS), read 2026-12-04: https://developers.facebook.com/docs/development/create-an-app/app-dashboard/data-deletion-callback
* S1 Shops checkout ended 2025-09-04, buyers sent to the seller's website [S]: ADR-0025 "Facts"; developers.facebook.com commerce-platform deprecation note (via search) and https://www.bigcommerce.com/blog/updates-to-meta-shops-checkout-for-bigcommerce/

## 17. Testing

* Graph onboarding contract tests (`channel/meta_connect_test.go`, httptest replaying M1-M4, M9-M11 shapes): exchange (no redirect URI, app credentials in the query, no bearer), long-lived, `debug_token` with the app token, foreign-app tokens invalid, `/me/accounts` paging and Instagram, page subscriptions (POST / GET by app id / DELETE), WABA subscribe / read, register body, dataset, error mapping (190 → auth, 5xx retryable, code and secret never in errors); simulator world, grants, revocation, WABA isolation.
* CAPI (`ads/capi_test.go`): normalisation and SHA-256 (Meta's documented example digest), event validation (raw PII, 7 days, documented action sources, per-channel ids), live request shape (path, bearer, `appsecret_proof`, `partner_agent`, `test_event_code`), error mapping, simulator dedup.
* Catalog (`commerce/meta_catalog_test.go`): login URL (config_id vs scopes), exchange → long-lived → business → catalog select / create, items_batch body, partial and total refusal, batch status, stock (`allow_upsert: false`), pause, listing read with price parsing and paging (never following `paging.next`), product sets, BUC throttling, 190 / 5xx / 403, revoke.
* closer integration: `TestMetaConnectFacebookSimulator`, `TestMetaConnectWhatsAppSimulator`, `TestMetaConnectSessionSafety`, `TestMetaTokenHealthResubscribeAndDisconnect`, `TestMetaConnectRLSIsolation`, `TestMetaConnectLiveGraph` (live mode against a fake Graph: the Send API call carries the sealed page token, no pasted token), `TestCAPIEventsFromMeta`, `TestPrivateReplyPolicyEnforced`, unit `meta_unit_test.go`.
* connect: `TestConnectMetaRoutes` (authz of every route, both flows through the TEST consent page, a simulated Messenger message in closer's inbox, isolation, disconnect).
* 2026-12-04 follow-ups: `TestParseSignedRequest` (channel: Meta's encoding with and without padding, wrong secret, swapped payload, algorithm none / SHA1, odd user ids, oversized), `TestMetaDataDeletionCallback` (closer: refusals, `{url, confirmation_code}`, idempotent retries, erasure across workspaces, another user untouched, conversations kept, no user id stored or audited, status page HTML / JSON, deauthorize), `TestOutboundRule` (every window / tag / channel case, the tag before and after Meta retired it) and `TestMessagingPolicyOutsideTheWindow` (closer: API key vs person, HUMAN_AGENT on the wire, order update refused and not retried, the Messenger port, after 7 days, WhatsApp templates, the window reopening); connect `TestOneMetaAppConfiguration` (live start, fallback, handshake, signatures), `TestRewrapSecretsCoversEveryModule`, `TestMCPInboxTools` (an assistant's Messenger reply outside 24 h is refused); commerce `TestMetaCatalogVariantLandingLink`.
* 2026-12-05 minor fixes: `metaapi` `TestVersionTable` (Meta's dates, estimates, newest), `TestAssessThresholds` (90 / 30 / 7 / expired, estimates never "expired"), `TestCheck`, `TestSettingsChecks`; settings `TestXCheckRunsOnChangedValuesOnly`; closer `TestMetaAPIVersionGuard` (refusals per family and scope, health grading and degradation, one event per threshold, an unrelated edit of a layer holding an expired value, moving the pin) and `TestCAPIUsesTheMarketingAPIVersion`; `TestMetaUserHashSurvivesAppSecretRotation` (pepper-keyed hash, rotation, legacy fallback, no app secret).
