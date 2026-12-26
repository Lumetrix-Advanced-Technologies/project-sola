# try — owlXR · Try-on & 3D module (WebAR try-on and 3D viewers)

> Status: Living · Owner: try team · Created 2026-11-21 · Last reviewed 2026-11-21
> Manifest: `services/core/internal/modules/try/module.go` · Version: 0.2.0 · Tier: extension

## 1. Purpose

try lets a merchant show a product in 3D, 360° or augmented reality and measure whether that helps sell it. The
merchant registers **assets by URL** (a `.glb` / `.usdz` model, a 360° image, a face / ear / wrist overlay) per
product, then issues a **signed, expiring share link** to a customer in chat. The customer opens it on a mobile page
and sees the product, its **live price from the stock module (owlERP)**, the viewers its assets allow, and an **order button backed
by the checkout module (owlKEEPER)**. Every visit is recorded without personal data (views, AR launches, rotations, button taps,
orders), so the console can show which products win with try-on (PRD §5.8).

Out of scope: the customer page itself (a public SPA route `/try/<token>` in `apps/checkout`, see §12), file upload and
storage (assets live on the merchant's CDN; there is no `storage_key`), the WebAR runtime for face / wrist tracking
(the horizon behind flag `try.face_ar`: the module stores, validates and serves the overlay assets, the browser renders
them), pricing (stock) and creating orders (checkout / sales).

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `try` / `xr` / `owlXR · Try-on & 3D` |
| Colour | `#6E56CF` |
| DependsOn | `stock` (D-027: the page shows a catalog product and its price). `checkout` (cart links) and `crm` (contacts) are used through ports resolved at call time; the module works without them (the order button turns off, links lose their contact) |
| Permissions | `try.read` (every role incl. viewer) · `try.asset.manage` (marketer, admin, owner) · `try.link.manage` (marketer, admin, owner; **not** sales, see §12) |
| Settings | `max_asset_mb` 20 · `enabled_kinds` all six · `share_link_ttl_hours` 168 · `max_share_link_ttl_hours` 720 · `viewer_theme` (brand, colours, CTA label en/bn, price, auto-rotate, shadow, exposure, environment) · `max_assets_per_product` 12 · `probe_assets` true · `probe_timeout_seconds` 8 · `asset_host_allowlist` [] · `cta_enabled` true · `cta_link_ttl_hours` 24 · `cta_prefetch` true · `events_per_link_per_hour` 600 · `sessions_per_link_per_hour` 120 · `session_window_minutes` 30 · `max_session_minutes` 120 · `expired_link_retention_days` 30 · `session_retention_days` 365 · `public_base_url` "" · `link_path_prefix` "/try" (§8) |
| Flags | `try.viewer_3d` (default on) · `try.face_ar` (default **off**, horizon) |
| Actions | `try.purge_expired_links` `{older_than_days?, dry_run?}` (tenant, **dangerous**) · `try.validate_assets` `{product_id?, statuses?, limit?, dry_run?}` (tenant) |
| Publishes | `try.asset.published`, `try.asset.failed`, `try.share_link.created`, `try.session.converted` ([catalog §3.12](../event-catalog.md)) |
| Consumes | `stock.product.archived` → `try__revoke_links_on_product_archived` · `checkout.link.completed` → `try__mark_session_converted` · `crm.contact.merged` → `try__repoint_contact` · `crm.contact.archived` → `try__erase_contact` |
| Integrations | None (the URL checker is module-internal, §9) |
| Metrics | `try_assets_probed_total{result}`, `try_share_links_created_total{how}`, `try_experiences_total{state}`, `try_events_total{type}`, `try_cta_links_total{result}`, `try_conversions_total{device}` |

## 3. Domain model

Aggregates: **asset** (one file of one product), **share link** (a signed customer URL for one product, optionally for
one contact) and **session** (one visit of a link). All three belong to a tenant; products and contacts are referenced
by id only (no cross-schema foreign keys).

### 3.1 Asset status

```mermaid
stateDiagram-v2
    [*] --> processing: POST /assets (probe_assets on)
    [*] --> ready: POST /assets (probe_assets off)
    processing --> ready: check passed (try.asset.published)
    processing --> failed: permanent failure, or the last retry of a transient one (try.asset.failed)
    ready --> processing: URL edited
    failed --> processing: URL edited
    ready --> failed: re-check failed (action, endpoint) (try.asset.failed)
    failed --> ready: re-check passed (try.asset.published)
```

### 3.2 Share link state (derived, never stored)

`active` while `now < expires_at` and not revoked; `expired` after; `revoked` wins over `expired`.

### 3.3 Invariants

| Invariant | Enforced by | Test |
|---|---|---|
| Only `ready` assets whose kind is enabled and whose family flag is on reach customers (`try.viewer_3d` for glb / usdz / 360, `try.face_ar` for overlays) | `servedAssets` | `TestExperienceFlagsAndKinds` |
| An asset URL is https, port 443, a public DNS name (no IP literal, no `localhost` / `.local` / `.internal`), inside the tenant allowlist when one is set, with an extension that fits the kind | `ValidateAssetURL` | `TestValidateAssetURL`, `TestAssetValidationRejects` |
| The server never connects to a non-public address while checking a URL (checked on the socket address after DNS, for every hop) | `httpProber` dial hook | `TestProbeRefusesPrivateAddresses`, `TestIsPublicIP`, `TestProbeRedirects` |
| A probe verdict about an old URL never marks the new URL ready; an asset edited during a probe is re-checked at once | version guard + re-probe in `validateAsset` | `TestAssetEditedWhileProbing` |
| One product has at most one asset per (kind, URL) | unique index `assets_url_uq` (409 `asset_exists`) | `TestAssetUniquenessLimitsAndKinds` |
| A link token is a pure function of (link id, tenant, expiry) and `OWLETLY_LINK_SECRET`; any single flipped bit invalidates it; a token of another module's key domain is rejected | `linktoken.Signer` (`newSigner`, domain `try`) | `TestTokenRejectsTampering`, `TestTokenOfAnotherDomain` (platform/linktoken) |
| A link signed before an `OWLETLY_LINK_SECRET` rotation verifies while the old secret is in `OWLETLY_LINK_SECRET_PREVIOUS`; a link re-derived with the new secret is accepted for the row's own id, tenant and expiry only (BUG-1001) | `linktoken.Signer.Verify`, `.Derives`, `loadActiveLink` | `TestTokenVerifiesWithPreviousSecret` (platform/linktoken), `TestExperienceTheRowWinsOverTheToken` |
| The row decides: a revoked, shortened or deleted link stops working even though its token still verifies | `loadActiveLink` | `TestExperienceTheRowWinsOverTheToken`, `TestExperienceBadTokens` |
| A visit's duration never shrinks and never exceeds wall-clock time since the visit started (+5 s slack) nor `max_session_minutes`; counters only grow; a repeated `view` changes nothing | `applyEvent`, `clampDuration` | `TestApplyEvent`, `TestClampDuration`, `TestVisitLifecycle` |
| A visit converts at most once; only a cart link issued from a try page can convert one; advance-fee payments never convert | `onLinkCompleted`, `conversionCandidate` | `TestConversionAttributionRules` |
| No IP address, User-Agent or fingerprint is stored; the device class and OS are the only derived fields | schema, `ClassifyUserAgent` | `TestVisitDeviceClassification` |
| A link's URL / token (bearer secrets) are never in an event, an audit record or a list answer for a caller without `try.link.manage` | `decorate`, payload structs | `TestShareLinkCreate`, `TestShareLinkListAndSecretVisibility`, `TestIdempotencyAndAudit` |
| Tenant isolation: every table is under forced RLS; the public tenant comes only from the signed token | `platform.enable_tenant_rls`, `InTenantTx` | `TestAssetsAreTenantIsolated`, `TestPublicRoutesNeverTrustTheBodyForTheTenant` |

## 4. Data

| Table | Purpose | Notes |
|---|---|---|
| `try.assets` | one row per 3D / 360 / overlay file of a product | RLS. `kind` glb · usdz · image360 · face_overlay · wrist_overlay · ear_overlay; `status` ready · processing · failed (+ `status_reason`, `size_bytes`, `content_type`, `checked_at`); `metadata jsonb` `{anchor, scale, offset, rotation, frames, ar_scale, credit, license, source, note}`; `position`; `version` for optimistic locking. Unique `(tenant, product, kind, md5(url))` |
| `try.share_links` | the signed links | RLS. Stores only `token_hash` (sha256), never the token (it is re-derived to show the URL again). `expires_at`, `revoked_at/reason`, `contact_id?`, `channel`, `label`, `opened_at`, `last_viewed_at`, `views_count` |
| `try.sessions` | one row per visit | RLS. `started_at`, `last_event_at`, `duration_ms`, `ar_launched/ar_launches`, `rotations`, `cta_clicked/cta_clicks`, `converted/converted_at`, `device`, `os`. **No foreign key to links**: purging dead links must not erase the product's analytics. Expected volume: tens of rows per link, kept `session_retention_days` |

Migrations: `0001_schema.sql` creates the schema; `0002_core.sql` the three tables, their indexes and RLS enrolment.
Conventions followed: [data-model §3](../data-model.md): UUIDv7 keys from Go, `tenant_id` after `id`, timestamps written
from `Deps.Clock` (no DB defaults). Dates are grouped by the calendar day of the workspace's zone (D-024; `tenant.timezone` through
`contracts.Workspace`, Asia/Dhaka in Bangladesh and while the profile cannot be read; BUG-1043), and `GET /analytics`
names it in `timezone`.

## 5. API

Tenant API, `/v1/try` (JSON, cursor pagination `?limit=&cursor=`, `Idempotency-Key` honoured on POST by the platform):

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /meta` | `try.read` | kinds, statuses, anchors per kind, effective settings, flag state, what the caller may manage |
| `GET /assets` · `GET /assets/{id}` | `try.read` | filters `product_id`, `kind`, `status`; newest first |
| `POST /assets` | `try.asset.manage` | register by URL; answers 201 `processing` (or `ready` with `probe_assets` off) and queues the check |
| `PATCH /assets/{id}` | `try.asset.manage` | name, url, poster_url (`null` clears), metadata (replaces the document), position; `version` optional lock; a new URL restarts the check |
| `DELETE /assets/{id}` | `try.asset.manage` | hard delete (the audit log keeps the record) |
| `POST /assets/{id}/validate` | `try.asset.manage` | HEAD-check now; answers the asset and what the check saw |
| `GET /share-links` · `GET /share-links/{id}` | `try.read` | filters `product_id`, `contact_id`, `state`; `url` / `token` only for `try.link.manage` and only while active |
| `POST /share-links` | `try.link.manage` | `{product_id, contact_id?, ttl_hours?, label?, channel?}`; 201 new, **200 when that contact already has a live link for the product with at least half its life left** |
| `POST /share-links/{id}/revoke` | `try.link.manage` | `{reason?}`, idempotent |
| `GET /sessions` | `try.read` | visits, filters `product_id`, `link_id`, `device`, `converted` |
| `GET /analytics` | `try.read` | `from`, `to` (a date of the workspace's zone or RFC 3339, default last 30 days, max 366), `product_id`, `limit`: totals, per product, per day (zero-filled), per device, per OS; rates in basis points |

Public API, `/public/v1/try` (no credentials, per-IP rate limit by the platform; responses are `no-store`, `noindex`,
`no-referrer`). The token is the only credential and carries the tenant:

| Method and path | Purpose |
|---|---|
| `GET /experiences/{token}` | `{state, link, merchant {name, initials, logo_color, show_powered_by}, product (name, SKU, live price quote), assets, viewer {theme, modes, default_mode, ar}, checkout {available, label, url, reason}}`; records nothing. `merchant` is the seller header the shop's checkout pages show (`contracts.MerchantBrand` on the Links port; without checkout: the workspace's name, `show_powered_by` true), so "Powered by Owletly" follows checkout's `show_powered_by` (B-08); the theme's `brand_name`, `logo_url` and `primary` override it on this page (BUG-0625) |
| `POST /experiences/{token}/events` | `{type: view\|ar_launch\|rotate\|cta_click\|heartbeat, duration_ms?, session_id?}` → `{session_id, recorded, started}`; a `view` without `session_id` starts a visit, other events join the latest visit fresher than `session_window_minutes` |
| `POST /experiences/{token}/checkout` | the order button when `checkout.url` is null: records the tap, issues the single-use cart link |

Error codes introduced (`problem+json` `code`): `link_not_found`, `link_expired`, `link_revoked`, `session_not_found`
(404) · `asset_exists`, `version_conflict` (409) · `asset_limit`, `product_unavailable`, `probe_disabled`,
`cta_disabled` (422) · `not_available` (403, bots cannot get cart links) · `catalog_unavailable`,
`checkout_unavailable` (503). Field errors on assets: `url_scheme`, `url_credentials`, `url_port`, `url_host`,
`url_host_not_allowed`, `url_extension`, `kind_disabled`, `out_of_range`, `not_allowed`, `too_large`.
Typed client: `packages/sdk/src/modules/try.ts` (`tryOn`, plus `createVisitTracker` for the page).

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Catalog` (stock) | consumes | product name / SKU / images, `QuotePrice` for the live price (season, event, off-season, pre-order). A quote failure never takes the page down: the product is shown as available without a price. Resolved at call time. Without it: assets cannot be created (503 `catalog_unavailable`) |
| `contracts.Links` (checkout) | consumes, lazily | `IssueOrderLink` for the cart behind the order button; the link carries `ConversationID = "try:<link id>[:<session id>]"`, which checkout echoes on `checkout.link.completed` (D-122). Without it: `checkout.reason = links_unavailable` |
| `contracts.Contacts` (crm) | consumes, lazily | a contact id is validated when a link is issued for it, and a merged duplicate resolves to the survivor |
| provides | none | nobody calls try synchronously; `contracts.Product.TryOnURL` therefore stays stock's concern (§12) |
| URL checker | module-internal (`Prober`) | `httpProber` is SSRF-safe: https only, port 443, the dial hook refuses loopback / private / link-local / CGNAT / metadata / multicast addresses after DNS resolution for every attempt, redirects (max 3) must stay on https public DNS names, no proxy, only response headers are read (HEAD, then a 1-byte ranged GET when the server refuses HEAD), verdict text never echoes server content. `try.NewWithProber` swaps it (tests, air-gapped installs) |

## 7. Events

Published (payloads: [event catalog §3.12](../event-catalog.md); ids and codes only, never a URL, token or name):

| Event | Meaning |
|---|---|
| `try.asset.published` | an asset became `ready` (first check, a URL edit, a re-check that healed it) |
| `try.asset.failed` | an asset check failed for good (`reason` is the stable probe code) |
| `try.share_link.created` | a link was issued (not for a reused one); closer can use it to know a viewer went out |
| `try.session.converted` | a visit ended in an order (once per visit) |

Per-visit analytics are deliberately **not** events (catalog §5: high volume); they are rows in `try.sessions`.
Consumers (all idempotent, redelivery changes nothing): `stock.product.archived` revokes the product's working links
(`revoked_reason = product_archived`, other reasons are kept); `checkout.link.completed` converts the visit named by
the conversation reference, or else the link's latest visit that tapped the order button; `crm.contact.merged`
re-points links to the survivor; `crm.contact.archived` with `reason = erasure` clears `contact_id` and `label` and
revokes the link (`contact_erased`), a plain archive keeps them. A malformed payload is dead-lettered
(`events.Permanent`). Ordering: none assumed.

## 8. Settings, flags and actions

| Key | Kind | Default | Effect | Safe range / danger |
|---|---|---|---|---|
| `max_asset_mb` | setting | 20 | the check refuses larger files (`too_large`); phones struggle above ~20 MiB | 1–200 |
| `enabled_kinds` | setting | all | kinds that may be created and are served; turning one off hides existing assets | |
| `share_link_ttl_hours` / `max_share_link_ttl_hours` | setting | 168 / 720 | default and cap of a link's life | up to 8760 |
| `viewer_theme` | setting | `primary` "" (no accent: neutral ink on mist, never an Owletly colour, BUG-0624), "Order now" / "অর্ডার করুন" | how the customer page looks and behaves; merged key by key into the defaults | colours are `#RRGGBB`; `primary` may also be empty |
| `max_assets_per_product` | setting | 12 | 422 `asset_limit` beyond | |
| `probe_assets` | setting | true | check URLs in the background before they go live; off = assets are ready at once and never re-checked | off removes the only guard against dead links |
| `probe_timeout_seconds` | setting | 8 | one check's budget | 1–30 |
| `asset_host_allowlist` | setting | [] | only these hosts (`cdn.shop.com`, `*.shop.com`) may serve assets | empty = any public host |
| `cta_enabled` / `cta_link_ttl_hours` / `cta_prefetch` | setting | true / 24 / true | the order button; lifetime of its cart link (0 = checkout's default); with prefetch `GET experiences` carries the cart link (at most one per share link per 10 minutes, cached), without it the page calls `POST …/checkout` on tap | prefetch creates a checkout link per page load window |
| `events_per_link_per_hour` / `sessions_per_link_per_hour` | setting | 600 / 120 | abuse caps per share link (fixed window, fails open when the cache is down); 429 `rate_limited` | 0 = off |
| `session_window_minutes` / `max_session_minutes` | setting | 30 / 120 | when an event without a session id joins the latest visit; cap of a recorded visit | |
| `expired_link_retention_days` / `session_retention_days` | setting | 30 / 365 | the nightly clean-up deletes links dead for longer / visits older | visits ≥ 7 days |
| `public_base_url` / `link_path_prefix` | setting | "" (= `OWLETLY_PUBLIC_BASE_URL`) / `/try` | share URL = origin + prefix + `/` + token; the prefix must match the route the page app serves | |
| `try.viewer_3d` | flag | on | off: glb / usdz / 360 are hidden (the page keeps product, price and order button) | the spec calls it `try.3d_viewer`; platform flag keys cannot start a segment with a digit |
| `try.face_ar` | flag | **off** | on: face / ear / wrist overlays are served | horizon feature |
| `try.purge_expired_links` | action | — | deletes links dead for more than N days; visits are kept; always `dry_run` first | **dangerous** (needs `confirm`) |
| `try.validate_assets` | action | — | queues a re-check job per matching asset (least recently checked first, default 500) | a sweep makes outbound HTTP requests |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| How do I know it is healthy? | `Health()`: database ping, `catalog_port` (needed: degraded without), `links_port` and `contacts_port` (optional). Metrics: `try_assets_probed_total{result="failed"}` rising = a CDN problem; `try_cta_links_total{result="error"}` = checkout trouble |
| Assets stay `processing` | jobs are not running (worker role down: `owletly jobs list`, kind `try.validate_asset`), or `probe_assets` was switched off (queued jobs then promote them). Transient failures retry with backoff (4 attempts); the last attempt fails the asset with `timeout` / `http_5xx` so nothing stays processing forever |
| Customer says "link is not valid" | 404 `link_expired` (TTL), `link_revoked` (staff, product archived, contact erased) or `link_not_found` (tampered, mistyped, purged). Issue a new link; a contact's live link is reused when it has more than half its life left |
| The page shows no 3D | `state = no_assets`: no `ready` asset, kind disabled, or `try.viewer_3d` off. Check `GET /v1/try/assets?product_id=…&status=failed` for `status_reason` |
| What does the kill switch do? | public and tenant routes answer 503 `module_killed`; consumers and jobs pause until it is revived (D-059). Nothing is lost: rows stay, queued events and jobs are processed after the release |
| How do I replay or repair? | `try.validate_assets` re-checks; redelivering `checkout.link.completed` is safe (a visit converts once); the seeder is idempotent |
| Which jobs run? | `try.validate_asset` (per asset, unique while pending, 4 attempts, 1 min timeout); `try.maintenance` (per tenant, a self-rescheduling chain started by the first share link: 03:00 Asia/Dhaka daily, deletes dead links and old visits, ends when the tenant has neither) → [jobs runbook](../../runbooks/jobs.md) |
| What can wake someone up? | nothing page-worthy on its own; a sustained `failed` probe ratio or `try_cta_links_total{result="error"}` is a warning-level alert |

## 10. Security and privacy

* **Bearer links.** A token is 71 URL-safe characters: `version | link id | tenant id XOR per-link mask | expiry | 16-byte MAC`
  (the checkout / play scheme, D-056 / D-112, with its own key labels `owletly/try/link/*`). The tenant must be known before the first
  query (forced RLS) yet must not be readable. The token is never stored (only its sha256, as a second check) and no
  PII or product id is inside. Constant-time verification. The share URL is a secret: it is returned only to
  `try.link.manage`, never put in events, audit records or logs, and pages send `Referrer-Policy: no-referrer`.
* **SSRF.** Merchant-supplied URLs are fetched by the server only by the checker (§6); the address policy is applied to
  the socket, not the text, so DNS rebinding and redirect tricks do not help. Rejected: credentials in URLs, odd ports,
  IP literals, private names, redirects off https.
* **Privacy.** Visits store a coarse device class and OS from the User-Agent; no IP, no fingerprint, no cookie. Contact
  links are erased on a data-subject erasure; link-preview and crawler fetches are not counted as customers.
* **Abuse.** Per-IP limit (platform), per-link event and visit budgets, forged durations clamped, a visit id of another
  link answers 404 `session_not_found`. STRIDE: [security.md §2](../security.md) and §4.3 (spoofing → signed tokens; tampering → MAC plus row check;
  information disclosure → opaque tokens; DoS → rate limits; elevation → public routes never read a tenant or role from the request).
* **Content.** The module never hosts files: a customer's browser loads the merchant's CDN URL directly, so the CDN must
  allow CORS for the page origin (model-viewer needs it).

## 11. Testing

`go test -p 2 ./internal/modules/try/...` (integration tests need `OWLETLY_TEST_DATABASE_URL`; they skip without it):
104 tests, 91% statement coverage.

* Domain table tests: URL rules (40 cases), metadata, content types, event validation, duration clamping, session
  counters, User-Agent classification, bot detection, conversation references, ranges, funnel rates, settings schema
  validates its own defaults, manifest validity.
* Token tests: round trip, every single-bit flip, malformed and non-canonical encodings, wrong secret and key domain,
  expiry, nil ids.
* Probe tests against a local TLS server (redirect policy, HEAD → ranged GET, status classes, size and type limits,
  timeouts, untrusted certificates) and the production prober's refusal of loopback servers.
  `OWLETLY_TRY_NETWORK_TESTS=1 go test ./internal/modules/try -run RealNetwork` probes the seeder's real sample URLs.
* Integration tests (`testkit`, fake stock / checkout / crm ports, scripted checker): asset lifecycle and races, share
  links, the public page with flags, prices and every dead-link state, visits and rate limits, checkout and conversion
  attribution, consumers, analytics, actions, maintenance chain, seeder (idempotent, renews lapsed demo links),
  RBAC matrix, RLS, idempotency and audit.
* SDK: `packages/sdk/src/modules/try.test.ts` (12 tests), `tsc --noEmit` clean.

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking |
|---|---|---|---|
| The customer page (`/try/<token>`, model-viewer, AR launchers) is not built | links point at a route that 404s until apps/checkout adds it | frontend | apps/checkout backlog |
| ~~`try.link.manage` is not granted to the `sales` role~~ **Resolved 2026-12-01**: rbac grants `try.link.*` to sales | sales agents cannot issue try links from the console; marketer, admin and owner can | platform | platform request in the module report |
| closer cannot create links (try provides no port); it learns of new assets from `try.asset.published` | the AI agent cannot send a viewer link by itself yet; a `contracts.TryOn` port (and filling `Product.TryOnURL`) would close this | closer / architecture | open |
| iPadOS 13+ sends a macOS desktop User-Agent | iPads are counted as desktop | try | accepted |
| Analytics are per product, not per asset or per viewer mode | cannot tell glb from usdz usage | try | accepted for genesis |
| The seeded models are public placeholders (an astronaut for a puffer jacket) | demo only; every demo asset carries a "replace me" note | try | by design |
| A link cannot be extended; issue a new one | an expiry is part of the token | try | by design |
| A unique-keyed job that is *running* swallows a re-enqueue with the same key | try re-probes in-process after an edit during a probe; other modules enqueueing after a change may be affected | platform | platform request in the module report |

### 12.1 Changes from the UI review (2026-12-01)

- **`POST /share-links`** answers `reused: true|false` in the body (the 200 vs 201 status is hidden by the SDK).
- **Sales role** holds `try.link.*` (rbac): sales agents send try-on viewer links in chat like checkout links;
  assets stay with marketers (row below resolved).

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-11-21 | Module implemented: assets, SSRF-safe checker, share links, public page API, visits and conversion attribution, analytics, actions, maintenance chain, seeder, SDK client | — |
| 2026-12-01 | UI review: `reused` flag, sales role manages try links | §12.1 |
| 2026-12-12 | BUG-0624: `viewer_theme.primary` defaults to "" (neutral ink) instead of owlXR indigo `#5048E0`; the schema accepts an empty accent; the demo seed uses the shop's checkout colour `#F26B0F` | BUG-0624 |
