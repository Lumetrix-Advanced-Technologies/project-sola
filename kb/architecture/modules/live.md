# live — owlLIVE · Live selling module

> Status: Living · Owner: live team · Created 2026-11-21 · Last reviewed 2026-11-21
> Manifest: `services/core/internal/modules/live/module.go` · Version: 0.2.0 · Tier: suite

## 1. Purpose

Facebook / Instagram **live selling**, the way Bangladeshi f-commerce merchants actually sell: a presenter holds up
a product, viewers comment its code ("A12", "#a-12 2ta", "A2 M kalo"), the first ones get it. live parses each
comment (Bangla digits, Banglish quantities, sizes and colours), **locks the stock for a few minutes**, finds or
creates the viewer in crm, issues a **private checkout link** whose order adopts the lock, and sends it as a Meta
**private reply**. Questions ("dam koto?") are answered with the price and never lock stock. Unconverted locks expire
and the stock goes back on sale. A live console follows the session over Server-Sent Events.

Out of scope: video streaming itself (Meta hosts it), checkout pages and order capture (checkout, sales), payment,
ad attribution (pulse consumes our events), messaging policy (closer owns the Messenger port and the 24 h rules).

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `live` / `live` / `owlLIVE · Live selling` |
| Colour | `#D9363E` |
| DependsOn | `stock` (Catalog + Inventory: codes, variants, quotes, reservations), `sales` (Orders: conversion check, order events), `checkout` (Links: live checkout links), `closer` (Messenger: private replies). crm (Contacts) is resolved lazily (D-027 keeps it out of the list; best effort). |
| Permissions | `live.read` (every role incl. viewer: sessions, comments, claims **without checkout links**, stats, stream) · `live.session.manage` (sales, admin, owner: create/start/end, featured, simulate, manual claim, release, replay) |
| Settings | see §8 (spec: `lock_ttl_minutes` 15, `max_qty_per_comment` 5, `code_pattern`, `private_reply_template` {bn,en}, `public_reply_template`, `reply_publicly` false; plus 15 more — Owletly's Meta app secret and verify token are `OWLETLY_META_*` in the server environment, no settings since CRED-2) |
| Flags | `live.auto_claim` (default **on**): lock stock automatically from claim comments · `live.public_replies` (default off): allow public replies |
| Actions | `live.end_session` {session_id, release_locked?} — dangerous — tenant · `live.release_expired_claims` {session_id?} — tenant · `live.replay_comments` {session_id, limit?} — tenant |
| Publishes | `live.session.started`, `live.session.ended`, `live.lock.created`, `live.lock.converted`, `live.lock.expired`, `live.lock.released` ([event catalog §3.10](../event-catalog.md)) |
| Consumes | `sales.order.pending_verification` (`live__convert_lock`), `sales.order.cancelled` (`live__cancel_lock`), `stock.reservation.expired` + `stock.reservation.released` (`live__sync_lock`), `crm.contact.merged` (`live__repoint_contact`) |
| Integrations | `channel.messenger`, `channel.instagram` (inbound comment webhooks parsed with closer's `channel.ParseMetaWebhook`; outbound only through the Messenger port) |
| Metrics | `live_comments_total{action}`, `live_claims_total{status}`, `live_replies_total{kind,status}`, `live_webhooks_total{result}`, `live_stream_connections`, `live_lock_latency_seconds` |

Naming: the spec calls a stock lock a **claim** (`live.claims`, API `/claims`); the event catalog calls it a
**lock** (`live.lock.*`, `lock_id` = claim id). "ordered" in the API is "converted" in events. The catalog wins
for event names (the spec's `live.claim.created` / `live.claim.expired` are `live.lock.created` / `live.lock.expired`).

## 3. Domain model

**Session** `scheduled → live → ended` (ended is terminal; a scheduled session can also be ended = cancelled, or
deleted while it has no comments). Featured products (`live.code_mappings`) map a session code to a stock product
(template or standalone); `current_code` is the product on screen, used by code-less claims ("nibo") and price
questions ("dam koto?"). `lock_ttl_minutes` and `code_pattern` override the settings per session.
`live_price_minor` is **display only** (stream overlay): orders are always priced by `Catalog.QuotePrice`
(sales rejects any other price), so a live-only discount is a stock price event for the session window.

**Comment pipeline** (`claims.go`):

```
webhook / simulate ─► live.comments (action=pending) + job live.process_comment   [one tx, dedup by Meta comment id]
                         │
                         ▼  Parse (pure, parser.go) → intent claim | price | none
   none  ─► action none (not_a_claim)            price ─► action none (price_question) + price reply
   claim ─► resolve: featured codes → catalog code (A12, A-12) → variant (PickVariant: size/colour/bare "40";
            if several match and exactly one is in stock, that one) → quote (not sellable / pre-order → out_of_stock)
         ─► crm Contacts.UpsertByChannelIdentity (best effort; blocked contact → ignored)
         ─► ONE tenant tx: session FOR SHARE (no claim after end) · advisory lock viewer+code ·
            dedupe (open claim of the same viewer + product → duplicate, link re-sent) · max_per_customer (all sizes
            of the code) · Inventory.Reserve(ref live:<comment_id>, TTL = lock + grace; partial when allowed) ·
            Links.IssueOrderLink(live_checkout, cart prefilled, live_session_id, reservation_ref, TTL = lock) ·
            insert claim · classify comment · publish live.lock.created · enqueue live.reply + live.expire_claim
```

Stock and checkout join the transaction through `db.WithTx`, each port call in a SAVEPOINT, so a failed link never
loses the lock (reply kind `claimed_no_link`) and a failed reservation never leaves a half-written claim. Meta calls
never run inside the transaction: the reply job sends after commit, so hot stock rows are locked for milliseconds.

**Claim state machine** (`domain.go claimTransitions`, `TestClaimTransitions`):

```mermaid
stateDiagram-v2
  [*] --> locked: comment claimed (stock reserved)
  locked --> ordered: order adopted the reservation (pinned)
  locked --> expired: TTL + grace elapsed (stock released)
  locked --> released: staff / session end / stock released it
  expired --> ordered: late conversion (order was placed)
  released --> ordered: staff order for the session
  locked --> cancelled
  ordered --> cancelled: the order was cancelled
  expired --> cancelled
  released --> cancelled
```

**Reservation handover — stock is held exactly once** (the hard part of the spec):

1. The claim reserves `live:<comment_id>` with TTL = `lock_ttl_minutes` + `expiry_grace_seconds`; the checkout link
   expires at `lock_ttl_minutes`. The grace means an order submitted in the last second is converted before the
   reservation can lapse.
2. Checkout submits the order with `CreateOrderOptions.ReservationRef = live:<comment_id>`: sales **adopts** the
   reservation (D-087, `ResAdopted`) instead of reserving again.
3. `live__convert_lock` (on `sales.order.pending_verification` whose `reservation_ref` is the claim's) marks the
   claim ordered and **pins** the reservation in the same transaction: `Release` + `Reserve(same ref, same lines and
   warehouses, TTL 0)` under the quant row locks the release took, so no other transaction can take the stock in
   between and the reservation can no longer expire under the order. If pinning fails, the reservation keeps its
   TTL and sales re-reserves at dispatch (`commitReservation`). Sales commits or releases the same ref afterwards.
4. Before expiring a claim, the expiry job asks `Orders.ListOrdersByContact` whether an order adopted the ref (the
   conversion event may still be in flight) and converts instead of releasing. Otherwise it ends the reservation
   through `contracts.ReservationExpirer.ExpireReservation` (state `expired`, reason `ttl_elapsed`, event
   `stock.reservation.expired`), exactly as stock's own TTL job (due at the same moment) would: the end state no
   longer depends on which job runs first (BUG-0561; `Release` is kept for staff release and pinning).
5. An order taken for the session **another way** (staff order with `source.live_session_id`, its own reservation
   `order:<id>`) converts the viewer's open claims of the ordered products and **releases their live
   reservations in the same transaction** — never two holds for one sale.
6. Out of order: `sales.order.cancelled` before `pending_verification` → the claim is cancelled, never pinned
   (the convert handler re-reads the order through `Orders.GetOrder`).
7. `stock.reservation.expired/released` for a live ref whose claim is still `locked` (stock's own sweep, an ops
   release) → the claim follows (expired / released by `stock`); an active reservation under the ref (a pin) wins.

Invariants and the tests that check them: one open claim per viewer + product + session (partial unique index
`claims_open_dedupe_uq`, `TestClaimFlow/same viewer`); questions never lock (`TestClaimFlow/questions…`); an ordered
claim's reservation is never released by expiry (`TestExpiryConversionAndRelease/checkout order…`); no double hold
(`…/staff order…`); per-code cap across sizes (`TestClaimFlow/variants…`).

**Parser** (`parser.go`, pure, `parser_test.go` ~90 table cases): codes `A12 #A12 a12 A 12 A-12 a–12` (configurable RE2
per session/tenant, every capture group joined; spaced candidates like "M 2" / "XL 3" rejected); quantities `x2 ×2
*2 2x 2 2ta "2 ta" ২টা ২ টা 2টি duita "dui ta" দুইটা two "3 pcs" "qty 4"` (but "2টাকা" is a price); sizes `S…XXXL 2xl
"size 40" "free size" 4y 12m`; colours English/Banglish/Bangla (kalo, লাল, navy blue…); questions (`?`, dam, koto, price,
ache, available, দাম, কত) → price intent; claim keywords (nibo, chai, done, নিবো…) for code-less claims of the product
on screen; negation (na, না, lagbe na, don't) → never a claim; bare numbers are decided against the product's
variants (a panjabi "40" is a size, a hoodie "2" is a quantity). Bangla digits are normalised first.

**Replies** (`reply.go`): one private reply per comment (Meta rule) through `Messenger.ReplyToComment`, rendered
from the bn/en template (`reply_language` auto picks Bangla for Bangla script or Banglish words). A comment that was
already answered and is claimed later (replay) is followed up with `Messenger.SendToContact` in the conversation the
first reply opened. Replies whose claim is no longer open are skipped (no dead links). Public replies need the
setting, the flag **and** an optional `PublicReplyToComment` capability on the Messenger port (not in the contract
yet → status `unsupported`).

## 4. Data

| Table | Purpose | Notes |
|---|---|---|
| `live.sessions` | sessions; `stats` jsonb snapshot frozen at end | RLS; unique open session per (tenant, platform, video id); `version` optimistic lock; `rev`/`changed_at` trigger for the stream |
| `live.code_mappings` | featured products (spec `featured jsonb`, normalised) | RLS; unique (tenant, session, code) |
| `live.comments` | every comment, parsed (`parsed` jsonb), classified (`action`), reply status | RLS; unique (tenant, platform, external_comment_id) = webhook dedupe; high volume, **not published per item** (D-063) |
| `live.claims` | timed stock locks | RLS; unique (tenant, comment_id), (tenant, reservation_ref); partial unique open dedupe; `checkout_url` is a bearer secret, cleared when the claim leaves `locked` |
| `live.video_routes` | (platform, video key) → tenant/session for tenant-less Meta webhooks | cross-tenant by design: RLS enabled, no policies, `SECURITY DEFINER` functions `live.route_claim/route_release/route_lookup` only |

Functions: `live.touch_rev()` trigger; `live.due_claim_tenants(cutoff, limit)` and `live.health_counts(overdue_before)`
(SECURITY DEFINER with a function-scoped `SET app.bypass_rls = 'on'`; ids and counts only).
Migrations: `0001_schema.sql` (schema), `0002_core.sql` (everything above). Money `bigint` minor + `char(3)`;
quantities `numeric(18,4)`; no cross-schema FKs (product, contact, order ids are snapshots, D-048).
Volume: a busy live is ~2 000 comments/hour; comments are retained with the session (purge job: limitation §12).

## 5. API

All under `/v1/live`, tenant from the credential; POSTs honour `Idempotency-Key`.

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /sessions` `?status&platform&q&limit&cursor` | `live.read` | list (with counts) |
| `POST /sessions` | `live.session.manage` | create (scheduled) with `featured[]` ({product_id \| sku \| code, code?, live_price_minor?, max_per_customer?}) |
| `GET /sessions/{id}` · `PATCH` · `DELETE` | read · manage · manage | get · edit (`version` optional) · delete (scheduled, no comments) |
| `POST /sessions/{id}/start` · `/end` {release_locked?} | manage | lifecycle (start is idempotent) |
| `GET/PUT/POST /sessions/{id}/featured`, `DELETE …/featured/{code}` | read / manage | featured products |
| `GET /sessions/{id}/comments` `?action&author_id&order&limit&cursor` | read | comments |
| `POST /sessions/{id}/simulate-comment` {text, author_id?, author_name?, comment_id?} | manage | console rehearsal: stored as if Meta sent it, processed now |
| `POST /sessions/{id}/replay` {limit?} | manage | re-parse comments without a claim |
| `GET /sessions/{id}/claims` · `GET /claims` `?session_id&status&contact_id&product_id` · `GET /claims/{id}` | read | claims (`checkout_url` only for manage) |
| `POST /claims/{id}/release` {reason?} | manage | release a locked claim (revokes the link) |
| `GET /comments/{id}` · `POST /comments/{id}/claim` {product_id?, code?, qty?, size?, color?} | read · manage | comment + claim · manual claim (works with auto-claim off) |
| `GET /sessions/{id}/stats` · `GET /stats?from&to` | read | session numbers (claims, conversion_bp, revenue_minor, top products, …) · tenant overview (`from`/`to`: RFC 3339 or dates of the workspace's zone, BUG-1043; the answer's `timezone` names the zone used, Asia/Dhaka with a warning logged while the profile cannot be read) |
| `GET /sessions/{id}/stream` `?snapshot_only` (+ `Last-Event-ID` or `?since=`) | read | **SSE**: `snapshot`, `session`, `comment`, `claim`, `stats`, `end` |
| `GET /sessions/{id}/feed?cursor=` | read | JSON polling alternative (same payloads) |
| `POST /parse` {text, code_pattern?, session_id?} | read | parser preview ("test your code pattern") |

Stream semantics: event id = cursor (unix ns of the DB clock); each poll re-reads a 3 s overlap window (late commits)
and the connection drops (id, rev) pairs it already sent; a reconnect with `Last-Event-ID` (or `?since=`, read when
the header is absent) gets newer changes, and rows inside the overlap may repeat (clients dedupe by id + rev). The SDK
sends the cursor as the header on the same origin and as `?since=` when the API is on another origin (the console on
`app.` against `api.`), so a reconnect's CORS preflight asks for no header beyond `Authorization`; the platform's CORS
allows `Last-Event-ID` as well (2026-12-28, hosting-topology WEB-1/EDGE-2: before that every cross-origin reconnect
failed its preflight and the live console retried for ever). Same-process changes wake connections immediately;
other instances are polled every `stream_poll_ms`. Connections end after `stream_max_minutes` or when the session ends.

Hooks: `GET /hooks/live/meta` (subscription handshake with Owletly's verify token: `OWLETLY_META_VERIFY_TOKEN`, D-1676;
nothing else answers), `POST /hooks/live/meta` (feed/comments/live_comments changes; tenant from
`live.route_lookup` by video id; `X-Hub-Signature-256` verified in constant time, before anything is stored, with
Owletly's app secret `OWLETLY_META_APP_SECRET` for every workspace's videos (the per-workspace "own Meta app" layer went
with CRED-2, 2026-12-22); disabled workspace → dropped; killed
module → stored with action `pending`, no processing, replay later). Unknown videos get 200 `ignored`.

Error codes: `video_in_use` 409, `version_conflict` 409, `session_ended` 409, `session_has_history` 409,
`comment_claimed` 409, `claim_not_locked` 409, `claim_converted` 409, `claim_not_possible` 422 (meta.comment),
`catalog_unavailable` / `inventory_unavailable` 503, `invalid_cursor` 400, `verification_failed` 403.

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Catalog` | consumes (declared dep stock) | `GetProduct`, `GetProductBySKU`, `GetProductByCode` (as typed, then `A-12`), `ListVariants`, `QuotePrice` |
| `contracts.Inventory` | consumes (stock) | `Reserve`/`Release`/`Available`/`GetReservation`, and the optional `contracts.ReservationExpirer.ExpireReservation` at lock expiry (BUG-0561); ref `live:<comment_id>` |
| `contracts.Links` | consumes (checkout) | `IssueOrderLink(live_checkout)`, `ResolveLink` (jti), `RevokeLinksFor` on release; optional |
| `contracts.Messenger` | consumes (closer) | `ReplyToComment`, `SendToContact`; optional `PublicReplyToComment` (type-asserted) |
| `contracts.Contacts` | consumes (crm, lazy) | `UpsertByChannelIdentity` (best effort), `FindByPhone` (seed) |
| `contracts.Orders` | consumes (sales) | `GetOrder`, `ListOrdersByContact` (conversion check before expiry, seed) |
| `channel.*` | inbound only | `channel.ParseMetaWebhook`, `channel.VerifyMetaSignature` (closer's package, read-only use) |

live provides no port.

## 7. Events

Payloads only in the [event catalog §3.10](../event-catalog.md) (live adds fields: see `domain.go` event structs,
marked "additive"). `live.session.started/ended` (pulse live ROI), `live.lock.created` (checkout may tie link
expiry), `live.lock.converted` (pulse), `live.lock.expired` / `live.lock.released` (checkout `revoke_link`, closer).
History written by the seeder is silent. Consumers are idempotent by claim state (row taken FOR UPDATE) and tolerate
redelivery and the cancelled → pending_verification order (tests in `TestExpiryConversionAndRelease`). A cancelled
claim publishes nothing (the catalog has no `live.lock.cancelled`; sales' `sales.order.cancelled` already says it).

## 8. Settings, flags and actions

| Key | Kind | Default | Effect |
|---|---|---|---|
| `lock_ttl_minutes` | setting | 15 | lock + link lifetime (session override 1..1440) |
| `max_qty_per_comment` | setting | 5 | cap per comment (featured `max_per_customer` caps per viewer across all sizes of a code) |
| `code_pattern` | setting | `(?i)#?([a-z]{1,3})[ \t]*[-–_.]?[ \t]*([0-9]{1,4})` | RE2; capture groups joined; a broken session pattern falls back to the default |
| `private_reply_template` / `public_reply_template` | setting | bn + en | `{name} {product} {variant} {code} {qty} {price} {total} {link} {minutes} {expires} {options}` |
| `reply_templates` | setting | bn + en per outcome | `claimed_no_link`, `duplicate`, `out_of_stock`, `price`, `needs_variant`, `unknown_code` |
| `reply_on` | setting | claimed, duplicate, out_of_stock, price, needs_variant | outcomes that get a private reply |
| `reply_language` | setting | auto | auto / bn / en |
| `reply_publicly` | setting | false | public reply under claims (also flag `live.public_replies`) |
| ~~`meta_app_secret`, `meta_verify_token`~~ | removed 2026-12-22 (CRED-2) | — | Owletly's Meta app secret (webhook HMAC key) and verify token are `OWLETLY_META_APP_SECRET` / `OWLETLY_META_VERIFY_TOKEN` in the server environment (D-1676), read through the integrations hub (`applyPlatformMeta`); the schema refuses the keys on any layer and migration 0003 cleared stored values. `GET /v1/live/settings` still reports `meta_app_secret_set` / `meta_verify_token_set` |
| `claim_keywords` / `price_keywords` | setting | Banglish + Bangla + English lists | parser vocabulary |
| `expiry_grace_seconds` | setting | 60 | reservation outlives the link by this much |
| `allow_partial_claims` | setting | true | lock what is left instead of refusing |
| `auto_start_on_comment` | setting | true | a webhook comment on a scheduled session's video starts it |
| `release_on_end` | setting | false | ending releases claims still locked |
| `stream_poll_ms` / `stream_heartbeat_seconds` / `stream_max_minutes` | setting | 2000 / 15 / 30 | live console stream |
| `live.auto_claim` | flag | on | off: comments are classified, staff claim by hand (`POST /comments/{id}/claim`) |
| `live.public_replies` | flag | off | allow public replies |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| How do I know it is healthy? | `Health()`: down without catalog/inventory ports; degraded without links/messenger/contacts/orders, with locked claims overdue > 10 min (expiry pipeline stuck) or comments pending > 10 min (worker not processing). Details: `live_sessions`, `locked_claims`, `overdue_claims`, `stale_pending_comments`, `public_replies_supported`, `stream_connections`. Metrics §2; `live_lock_latency_seconds` p95 should stay < 1 s. |
| Usual failure modes | Viewers get no reply → `reply_status=failed`, `reply_error` (no_channel_identity, outside_messaging_window, not_configured) → closer channel account / page token. Comments stay `pending` → worker down or module killed → start worker / release kill switch, then `live.replay_comments`. Everything `unknown_code` → wrong `code_pattern` or featured list → fix, then replay. Webhook 401 → `OWLETLY_META_APP_SECRET` is not the app's secret (D-1676; System page → Platform credentials). Webhook `ignored` → session has no / wrong `external_video_id`. |
| Kill switch | API/hooks return 503 `module_killed`; webhooks still verify and **store** comments (action pending, not processed); locks keep their expiry jobs. After release: `live.replay_comments`. |
| Replay / repair | `live.replay_comments` (re-parse claim-less comments; live sessions lock and reply, others re-classify only); `live.release_expired_claims` (expire overdue locks; converts when an order adopted them); `live.end_session`. All idempotent. |
| Jobs | `live.process_comment` (6 attempts, 1 min), `live.reply` (6, 45 s), `live.expire_claim` (10, at expires_at + grace; re-schedules itself if early), `live.sweep_expired` (every minute, cluster-wide safety net). |
| What can wake someone up? | Sustained `overdue_claims` > 0 (stock held for nobody during a live) → SEV-3; webhook `bad_signature` spikes → possible spoofing, SEV-3. |

## 10. Security and privacy

PII: author name and platform-scoped id (PSID/IGSID) in `live.comments` / `live.claims` (tenant tables, forced RLS);
no phone numbers. Contact ids link to crm. Checkout links are bearer secrets: stored only while the claim is locked,
never logged or published, hidden from read-only roles. Webhooks: HMAC-SHA256 constant-time verification before any
write, 1 MiB body cap, tenant resolution through SECURITY DEFINER functions without exposing other tenants' rows,
the module/tenant enablement check (`httpx.CheckModuleFor`). Code patterns are RE2 (linear time; empty-matching or
> 200-char patterns rejected), so a merchant regex cannot hang the worker. Abuse: one open claim per viewer + product,
`max_qty_per_comment`, `max_per_customer`, blocked crm contacts are ignored, partial claims never over-reserve.

## 11. Testing

`go test -p 2 ./internal/modules/live/...` (integration tests need `OWLETLY_TEST_DATABASE_URL`; `-short` runs unit tests only).

* Unit: `parser_test.go` (table of ~90 comments, custom patterns, keyword options, tokenizer), `resolve_test.go`
  (variant picking, quantity resolution, template rendering, claim state machine), `domain_test.go` (manifest validity,
  defaults satisfy the schema, reply rendering bn/en, stream cursor + dedupe, broker, settings helpers).
* Integration (`live_integration_test.go`, fakes in `fakes_test.go` embed the port interfaces): claim flow (lock, link,
  reply, duplicate, partial, sold out, variants, per-code cap, questions, flag off + manual claim, RBAC + link
  redaction, tenant isolation, stats); expiry with grace; conversion + pin; cancellation in and out of order; staff
  order releasing the claim hold; manual release; stock sync; end with release; lifecycle rules + pagination + parser
  preview; signed webhook routing, handshake, redelivery, auto-start; SSE snapshot, live push and feed cursor; public
  replies; actions (replay with DM follow-up, sweep, end) and health; idempotent seed.

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking |
|---|---|---|---|
| Meta sends page webhooks to one callback per app: if the Owletly app's page callback is closer's `/hooks/closer/meta`, live never sees comments unless the app subscribes `/hooks/live/meta` for live videos or closer forwards comments on routed videos | live comments missed in production wiring | platform + closer | platform request |
| closer's `comment_private_reply` may also answer a live comment privately (one private reply per comment) | live's reply could fail `already replied` | closer | platform request |
| No public-reply capability on `contracts.Messenger` | `public_reply_status=unsupported` | closer | platform request |
| Conversion check before expiry needs a contact (`ListOrdersByContact`); without crm the grace window is the only guard | rare early release; sales re-reserves at dispatch | live | — |
| `live_videos` status webhooks (live / live_stopped) are not used to start/end sessions | merchant presses Start/End (or a comment auto-starts) | live | backlog |
| No comment retention / purge job | table growth (~2k rows per busy live) | live | backlog |
| Feed endpoint may repeat rows inside the 3 s overlap | clients dedupe by id + rev (documented) | — | by design |

### 12.1 Changes from the UI review (2026-12-01)

- **Stream lifetime.** Each SSE write pushes the connection's write deadline 30 s ahead (`http.ResponseController`),
  so the server's 60 s `WriteTimeout` no longer cuts streams; they end at `stream_max_minutes`.
- **End of session.** A stream that sees the session end keeps reading until no change arrives for 1.5 s, so the
  end-of-session releases (committed after the status change) reach clients before `end`; `EndSession` with
  `release_locked` re-freezes the stats snapshot after releasing (the `live.session.ended` event keeps the at-end
  figures).
- **Stream snapshot** sessions carry `effective_lock_ttl_minutes`; `GET /sessions` returns `featured` like
  `GET /sessions/{id}`.
- **`GET /v1/live/settings`** (live.read): effective settings for the console's reference (reply templates,
  keywords, TTLs, stream tuning); Meta secrets are reported as `*_set` booleans.
- **Rehearsals.** Contacts created by simulated comments are tagged `sandbox` in crm (same marker as closer's
  sandbox); they remain real contacts because claims need one for the checkout link.
- **Code parsing.** With the default pattern a spaced candidate whose letters are a word — three letters ("hey 65")
  or a common two-letter chat word ("ok 2", "tk 500") — is not a code; "A 12", "AB 12" and tight forms ("HEY65",
  "hey-65") still are; merchant patterns are trusted as written.

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-11-21 | v0.2.0: full module — parser, claim engine with reservation handover, replies, webhooks, SSE console stream, stats, actions, seed, SDK `live.ts` | — |
| 2026-12-22 | D-1676 / CRED-2: Owletly's Meta app (`OWLETLY_META_APP_ID` / `_APP_SECRET` / `_VERIFY_TOKEN`, through the integrations hub) is the only source of the webhook secret and the verify token (`applyPlatformMeta`); the `meta_app_secret` / `meta_verify_token` settings were removed (400 `validation_failed` on any layer; migration 0003 cleared stored values) and with them the per-workspace "own Meta app" layer; `TestApplyPlatformMeta`, `TestPlatformEnvMetaApp`, `TestMetaSecretsClearedByMigration` (in `internal/modules/all` since the compaction's R1) | §5, §8 |
| 2026-12-01 | UI review: SSE write deadline, end-of-session drain and re-frozen stats, featured in list, settings route, sandbox-tagged rehearsal viewers, stricter spaced codes | §12.1 |
| 2026-12-12 | BUG-0561: lock expiry ends the reservation through `contracts.ReservationExpirer.ExpireReservation` (state `expired`, reason `ttl_elapsed`), as stock's own TTL job does, instead of `Release` (state `released`): the end state no longer depends on which job runs first | BUG-0561 |
