# play — owlKEEPER · Vouchers & games module

> Status: Living · Owner: play team · Created 2026-11-20 · Last reviewed 2026-11-20
> Manifest: `services/core/internal/modules/play/module.go` · Version: 0.2.0 · Tier: extension

## 1. Purpose

play turns a chat into a game. A merchant creates a **spin-the-wheel** or **scratch-card** campaign with prizes
(percent off, amount off, free delivery, a gift product, "try again"), issues a **signed public link** to a customer
(closer sends it in Messenger / Instagram / WhatsApp), and the customer plays on a mobile page. The outcome is drawn
**on the server**, fairly and auditably, within stock and budget limits; a win becomes a **voucher** with a short,
unambiguous code that checkout and sales apply to the next order. play also **provides `contracts.Vouchers`**
(validate, redeem, release) and a few lookups closer needs to deliver codes and send game links.

Out of scope: the game page itself (a public SPA route `/play/<token>` that does not exist yet, see §12), delivering
the code in chat (closer consumes `play.voucher.issued` and calls `Vouchers.GetVoucher`), pricing orders (sales),
loyalty points, referral rewards.

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `play` / `keeper` / `owlKEEPER · Vouchers & games` |
| Colour | `#CA8A04` |
| DependsOn | `crm` (D-027: a link is issued to a contact and eligibility reads the contact). `sales`, `stock` and `closer` are never imported: sales calls play through `contracts.Vouchers`; stock's `Catalog` (gift products) and sales' `Orders` (seed only) are resolved lazily and are optional |
| Permissions | `play.read` (every role incl. viewer; voucher codes are **masked**) · `play.campaign.manage` (marketer, admin, owner: every change, issuing links, seeing full voucher codes) |
| Settings | `default_voucher_validity_days` 14 · `voucher_code_length` 8 · `max_daily_budget_minor` 0 (no cap) · `allow_anonymous_play` false · `link_ttl_hours` 72 · `max_plays_per_device_per_day` 20 · `max_play_attempts_per_link_per_hour` 30 · `assumed_order_value_minor` 250000 · `assumed_delivery_cost_minor` 12000 · `public_base_url` "" · `link_path_prefix` "/play" (§8) |
| Flags | `play.spin_wheel` (default on) · `play.scratch_card` (default on) |
| Actions | `play.pause_all_campaigns` (tenant, **dangerous**) · `play.expire_vouchers` `{campaign_id?, dry_run?}` (tenant) · `play.simulate_distribution` `{campaign_id, n?, respect_limits?}` (tenant) |
| Publishes | `play.campaign.started`, `play.campaign.ended`, `play.game.played`, `play.voucher.issued`, `play.voucher.redeemed`, `play.voucher.released`, `play.voucher.expired` ([catalog §3.13](../event-catalog.md)) |
| Consumes | `sales.order.cancelled` → `play__release_on_cancel` · `sales.order.pending_verification`, `sales.order.amended` → `play__sync_discount` · `crm.contact.merged` → `play__repoint_contact` · `crm.contact.archived` → `play__erase_contact` |
| Integrations | None |
| Metrics | `play_games_played_total{kind,outcome}`, `play_vouchers_issued_total{type}`, `play_vouchers_redeemed_total{result}`, `play_plays_rejected_total{reason}` |

## 3. Domain model

### 3.1 Campaigns

```mermaid
stateDiagram-v2
    [*] --> draft
    draft --> active: activate
    paused --> active: activate
    active --> paused: pause
    draft --> ended: end
    active --> ended: end or ends_at passes
    paused --> ended: end or ends_at passes
    ended --> [*]
```

`status` is stored; **`phase`** is the time-aware view the API also returns: an `active` campaign is `scheduled`
before `starts_at` and `ended` from `ends_at` on (the hourly tick records the end a little later; play is blocked
immediately). `started_at` is set when the window actually opens (activation after `starts_at`, or the tick when
`starts_at` passes) and drives `play.campaign.started`; `play.campaign.ended` is only sent for a campaign that
started, so the two always pair. Resuming a paused campaign is not a new start.

A campaign has `kind` (`spin_wheel` | `scratch_card`), optional window, an **expected-cost budget**
(`budget_minor`: null = unlimited, 0 = free prizes only), `spent_minor`, `max_plays_per_contact` (default 1),
`eligibility` and a typed `theme` (the only look-and-feel data the public API ever returns).
Activation needs a prize that can be drawn **and** one that gives a voucher (`no_prizes`, `no_winning_prize`) and the
game kind's flag on. An ended campaign is immutable; a draft that never ran can be deleted, anything else is ended.

### 3.2 Prizes and the draw

A prize has a `type`, a `value` (percent_off: basis points; amount_off: minor units; gift_product: the gift's cost
for budgeting), a relative `weight`, optional stock `max_awards` with `awarded_count`, `min_order_minor`,
`validity_days`, `max_discount_minor` (cap for percent_off), an optional `cost_minor` override and display fields.
`awarded_count` counts every time the prize came up, including "nothing". Once a prize has been awarded its type and
terms are frozen (`prize_locked`); weight, stock, labels, colour and `active` stay editable.

**Expected cost** (what is charged to the budget per award): `cost_minor` if set; else percent_off =
value% of max(`assumed_order_value_minor`, `min_order_minor`) capped by `max_discount_minor`; amount_off = value;
free_delivery = `assumed_delivery_cost_minor`; gift_product = value; nothing = 0.

**Selection** (`DrawPrize` in `domain.go`, one code path for plays and the simulation):

1. Candidates = active prizes with weight > 0, stock left (`awarded_count < max_awards`) and expected cost ≤ the
   campaign budget remaining and ≤ the tenant's daily budget remaining (cost 0 always fits). Excluded prizes are
   recorded with a reason (`zero_weight`, `stock`, `budget`, `daily_budget`).
2. `roll = crypto/rand` uniform in `[0, Σ weights)` (rejection sampling, no modulo bias); the winner is the first
   candidate, in display order, whose running weight total exceeds the roll.
3. If nothing can be drawn the play is **refused** (`campaign_exhausted`) and not counted.

Probabilities therefore renormalise over what is left: when expensive prizes run out of stock or budget the free
"try again" segment becomes likelier. That is deliberate and is what `play.simulate_distribution` with
`respect_limits` shows. The public page lists only prizes that can currently be drawn.

### 3.3 The play transaction

```mermaid
sequenceDiagram
    participant P as Customer page
    participant S as play service
    participant DB as Postgres
    P->>S: POST /public/v1/play/games/{token}/play
    S->>S: verify token, module enabled, attempts throttle
    S->>DB: read link and campaign (read-only)
    S->>S: flag, eligibility via contacts port (before the write tx)
    S->>DB: BEGIN, then lock campaign, link, daily budget, prizes
    S->>DB: limits, candidates, draw, stock, spend, voucher, play, events
    DB-->>S: COMMIT
    S-->>P: prize, segment_index, voucher_code
```

Everything that decides the outcome happens in **one transaction holding `SELECT … FOR UPDATE` on the campaign row**
(lock order: campaign → link → tenant advisory lock for the daily budget → prizes by id, so there are no deadlocks).
Plays on one campaign serialise; plays on different campaigns only meet at the daily-budget advisory lock, and only
when `max_daily_budget_minor > 0`. Ports (contacts, flags) are called **before** the transaction so a slow
dependency never holds the campaign lock and the pool cannot starve itself.

Each `plays` row stores the **audit**: algorithm name, `roll`, `total_weight`, the candidates (prize id, weight,
cost) in order, the exclusions with reasons and the budget remaining. `PlayAudit.Replay()` re-derives the winner from
it (`audit_replay_ok` in the API). The client only animates to `segment_index`.

### 3.4 Vouchers

```mermaid
stateDiagram-v2
    [*] --> active: play wins
    active --> redeemed: Redeem (order)
    redeemed --> active: Release (order cancelled)
    active --> expired: expires_at passes
    active --> voided: staff void or contact erased
    expired --> [*]
    voided --> [*]
```

Status is derived from columns and the clock (voided > redeemed > expired > active); nothing is "flipped" at expiry.
**Codes** use a 30-symbol alphabet without `0 1 I L O U` (`voucher_code_length` symbols, default 8 ≈ 39 bits), are
unique per tenant (`UNIQUE (tenant_id, code)`, regenerated on collision), shown grouped (`K7M2-9QXT`) and
normalised on input (case, spaces, hyphens ignored). Codes are **bearer secrets**: events carry `voucher_id` only,
read-only roles see them masked, searching by code needs `play.campaign.manage`.

`Validate` is read-only and checks, in order: unknown or voided → `ErrVoucherNotFound`, redeemed →
`ErrVoucherUsed`, expired → `ErrVoucherExpired`, wrong customer → `ErrVoucherWrongContact` (a voucher bound to a
contact needs that contact; a bearer voucher from anonymous play fits anyone), subtotal below `min_order_minor` →
`ErrVoucherMinOrder`. The quote: percent_off = banker's-rounded % of the subtotal capped by `max_discount_minor` and
the subtotal; amount_off = min(value, subtotal); free_delivery sets `FreeDelivery`; gift_product returns
`GiftProductID`. The quote's currency is the voucher's, so a caller pricing in another currency can reject it.
`Redeem` locks the voucher row: idempotent for the same order, `ErrVoucherUsed` for another, so two simultaneous
redemptions cannot both succeed. `Release` frees a voucher only when that order holds it; replays and strangers are
no-ops. Both join the caller's transaction when `ctx` carries one (`db.WithTx`), so a voucher is redeemed iff the
order commits.

### 3.5 Links and tokens

A link is a row in `play_links`; its token is checkout's scheme (D-056, `platform/linktoken`): 71 base64url characters,
`HMAC-SHA256(OWLETLY_LINK_SECRET)` with its own key domain (`owletly/play/link/…`, so a checkout token never opens a
game), tenant id masked by a per-link keystream, expiry inside the MAC. The token is a pure function of
(link id, tenant, expiry): never stored (only its sha256), re-derivable, no PII. It is verified with
`OWLETLY_LINK_SECRET`, then each `OWLETLY_LINK_SECRET_PREVIOUS`, and a link re-derived with a new secret is accepted for
its own id, tenant and expiry, so a rotation keeps live links working (BUG-1001). `link_not_found` /
`link_expired` / `link_revoked` are 404 with the same shape, so a caller cannot probe which part was wrong.
Issuing is idempotent per (campaign, contact): a live link is returned again (HTTP 200, `reused: true`).
A link is **not** capped by the campaign window: after the campaign ends it still opens and shows the customer's
own prize and code (state `already_played` / `ended`) but cannot play.

### 3.6 Eligibility, limits and anonymity

Checked when a link is issued **and** on every play: blocked contacts never; `new_customers_only` excludes crm
lifecycle `customer`; `tags_any` needs one of the tags; `segment_id` is enforced when the crm provider offers
`InSegment` (optional capability, §12). Per-player limit: `max_plays_per_contact` per (contact, campaign) across all
links. Per device: a peppered, tenant-scoped hash of IP + user agent (`client_fingerprint_hash`) is capped at
`max_plays_per_device_per_day` over 24 h, and one link accepts `max_play_attempts_per_link_per_hour` attempts.
With `allow_anonymous_play` a contact-less shareable link may be issued; the player is then identified by device
fingerprint, vouchers are bearer vouchers, and turning the setting off stops play on those links.

### 3.7 Invariants (and the test that checks each)

| Invariant | Test |
|---|---|
| A prize's stock is never over-awarded, whatever the interleaving | `TestStockIsNeverOverAwardedUnderConcurrency` |
| One link plays at most `max_plays_per_contact` times even when hammered | `TestOneLinkPlaysOnceEvenWhenHammered`, `TestSeveralPlaysPerContact` |
| Campaign budget and daily budget are never exceeded; daily cap is exact across campaigns and resets at the workspace's midnight (Dhaka in Bangladesh) | `TestCampaignBudgetGatesExpensivePrizes`, `TestDailyBudgetIsSharedAcrossCampaignsAndResetsAtDhakaMidnight`, `TestDailyBudgetFollowsTheWorkspaceDay` |
| The roll alone decides the prize (cumulative weights, display order); every play replays from its audit | `TestPlayMapsRollsToPrizesInDisplayOrder`, `TestAuditTrailReplaysEveryPlay`, `TestAuditReplayReproducesEveryOutcome` |
| The distribution matches the weights; a biased generator is detected | `TestDrawPrizeMatchesWeightsStatistically`, `TestSimulationMatchesConfiguredWeights`, `TestSimulationDetectsABiasedGenerator` |
| A failed play leaves no trace (no play, counters, voucher or event) | `TestFailedPlayLeavesNoTrace` |
| A refused play (exhausted, ineligible, limits) is not recorded | `TestExhaustedCampaignRefusesWithoutConsumingAPlay`, `TestEligibility` |
| Redeem is atomic, idempotent per order, and commits with the caller's transaction | `TestVoucherRedeemIsAtomicUnderRaces`, `TestVoucherRedeemAndRelease`, `TestVoucherRedeemJoinsTheCallersTransaction` |
| Codes are unambiguous and unique; events and read-only roles never see a code | `TestGenerateCodeUsesOnlyUnambiguousSymbolsUniformly`, `TestStockIsNeverOverAwardedUnderConcurrency`, `TestRBAC`, `TestVoucherRedeemAndRelease` |
| Tenants are isolated (RLS, forced; links resolve their own tenant only) | `TestPlaysAreIsolatedPerTenant` |

## 4. Data

| Table | Purpose | Notes (RLS enrolled? unique keys, volume) |
|---|---|---|
| `play.campaigns` | campaign definition, counters, `spent_minor`, window, `version` | RLS. A handful per tenant |
| `play.prizes` | segments / outcomes with weight, stock, terms | RLS. ≤ 24 per campaign (CHECK on type/value) |
| `play.play_links` | signed link rows (token hash only) | RLS. `UNIQUE (tenant_id, token_hash)`. One per contact per campaign, re-issued after expiry |
| `play.plays` | one row per play + the audit JSON | RLS. Never updated except by contact erasure / merge (`contact_id`); ~300 B + 60 B per candidate. Indexed by campaign, contact, device hash, day |
| `play.vouchers` | issued prizes | RLS. `UNIQUE (tenant_id, code)`; partial indexes for contact, order and the expiry sweep |

Migrations: `0001_schema.sql` (the schema), `0002_core.sql` (all tables, CHECKs, indexes, RLS). Forward-only:
**0002 is applied on shared dev databases, so further changes go into `0003_*.sql`.** No timestamp uses the
database `now()`: every time comes from `Deps.Clock`, which keeps tests and replays deterministic. Cross-module ids
(`contact_id`, `order_id`, `gift_product_id`) are soft references (no foreign keys across schemas). Conventions:
[data-model §3](../data-model.md); the table summary in [data-model §4.12](../data-model.md) predates the build
(it names `probability_bp`, `stock` and `rules`; the real columns are above).
Retention: nothing is purged yet (§12); plays and vouchers are small and indexed by day.

## 5. API

Tenant API at `/v1/play` (reads `play.read`, writes `play.campaign.manage`). POSTs honour `Idempotency-Key`.

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /meta` | read | kinds, prize types, effective settings, flags, code alphabet, `can_see_codes` |
| `GET /stats` | read | tenant overview: campaigns by status, today's plays and spend vs daily cap, voucher funnel |
| `GET /campaigns?status=&kind=` | read | list, newest first, keyset pagination |
| `POST /campaigns` | manage | create a draft, optionally with `prizes[]` |
| `GET /campaigns/{id}` | read | campaign with prizes (always present, possibly empty) |
| `PATCH /campaigns/{id}` | manage | edit; `budget_minor` / `starts_at` / `ends_at` accept null; optional `version` (409 `version_conflict`); `eligibility` and `theme` replace the whole object |
| `DELETE /campaigns/{id}` | manage | only a draft that never ran |
| `POST /campaigns/{id}/activate` · `/pause` · `/end` | manage | lifecycle (§3.1) |
| `GET /campaigns/{id}/stats` | read | plays, unique contacts, wins; **distribution** (configured vs actual basis points, stock left); voucher funnel and **redemption rate**; **cost** (budget, expected spent, realised discount); link funnel |
| `GET·POST /campaigns/{id}/prizes` · `PATCH·DELETE /campaigns/{id}/prizes/{prizeId}` | read / manage | prize CRUD; delete only if never awarded |
| `POST /campaigns/{id}/links` | manage | issue (or get back) a link for `contact_id`; 201 new, 200 reused |
| `POST /links/{id}/revoke` | manage | revoke a link (idempotent) |
| `GET /plays?campaign_id=&contact_id=&outcome=` | read | plays with prize, audit and `audit_replay_ok` |
| `GET /vouchers?campaign_id=&contact_id=&status=&code=` | read (`code=` needs manage) | vouchers; codes masked without manage |
| `GET /vouchers/{id}` · `POST /vouchers/{id}/void` | read / manage | detail; void an unredeemed voucher (idempotent; redeemed → 409 `voucher_redeemed`) |

Public API at `/public/v1/play` (no credentials; per-IP rate limit and global kill switch from the platform; the
tenant comes from the token; `Cache-Control: no-store`, `Referrer-Policy: no-referrer`):

| Method and path | Purpose |
|---|---|
| `GET /games/{token}` | page config: `merchant {name, initials, logo_color, show_powered_by}` (the seller header the shop's checkout pages show, via `contracts.MerchantBrand` on the Links port; without checkout the workspace's name with `show_powered_by` true; the theme's `brand_name`, `logo_url` and `primary` override it on the page, BUG-0625), campaign header and theme, **segments** (labels, type, value, min order, validity, colour, `index`; no weights, stock or costs), `state`, `can_play`, `plays_remaining`, and `result` (the customer's last prize and voucher) when there is one. States: `ready`, `already_played`, `not_started`, `ended`, `inactive`, `exhausted`, `game_disabled` |
| `POST /games/{token}/play` | play once: `{play_id, outcome, prize, segment_index, voucher_code?, expires_at?, voucher?, plays_remaining}`. `Idempotency-Key` makes a retried tap replay the stored answer |

Error codes (problem+json `code`): public 404 `link_not_found` · `link_expired` · `link_revoked`; 409 `already_played` ·
`campaign_not_active` · `campaign_not_started` · `campaign_ended` · `campaign_exhausted`; 422 `not_eligible` ·
`game_disabled` · `contact_required`; 429 `rate_limited`. Tenant: 400 `validation_failed` (field paths such as
`prizes[0].value`); 409 `version_conflict` · `invalid_transition` · `campaign_not_deletable` · `prize_has_history` ·
`voucher_redeemed`; 422 `no_prizes` · `no_winning_prize` · `prize_locked` · `kind_locked` · `too_many_prizes`;
403 `code_search_forbidden`; 503 `crm_unavailable`. Typed voucher errors (`voucher_not_found` …) are
`contracts.ErrVoucher*` values returned by the port; sales maps them to 422.

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Vouchers` | **provides** | `Validate`, `Redeem`, `Release` (sales) plus additive `GetVoucher`, `ContactVouchers`, `IssueGameLink`, `ActiveCampaigns` (closer: deliver the code after `play.voucher.issued`, send a game link, list what is playable) |
| `contracts.Contacts` | consumes (lazy) | `GetContact` when issuing a link and when eligibility needs the contact; `FindByPhone` in the seeder. Missing → 503 `crm_unavailable` (link issuing) |
| `contracts.Catalog` | consumes (lazy, optional) | `GetProduct` validates `gift_product_id`; skipped when the stock module (owlERP) is not installed |
| `contracts.Orders` | consumes (lazy, optional) | `ListOrdersByContact` in the seeder only, so redeemed demo vouchers point at real orders |

## 7. Events

Payloads: [event catalog §3.13](../event-catalog.md) (the producer-side additions are listed in §12).

| Event | Meaning |
|---|---|
| `play.campaign.started` / `.ended` | the window opened / the campaign ended (`kind` is the catalog's `spin` / `scratch`; `game_kind` is the API's) |
| `play.game.played` | a customer played (`outcome` win / nothing) |
| `play.voucher.issued` | a win became a voucher: `value_minor` (amount_off) or `percent_bp` (percent_off), `min_order_minor`, `expires_at`; **no code** |
| `play.voucher.redeemed` | Redeem committed; `discount_minor` is the last quote (the exact figure is on the sales order) |
| `play.voucher.released` | an order let the voucher go (added by play; pulse should reverse the promotion cost) |
| `play.voucher.expired` | announced once by the sweep |

Consumed: `sales.order.cancelled` → release every voucher the order holds (sales also releases through the port at
cancel time; this is the safety net). `sales.order.pending_verification` and `.amended` → store the exact applied
discount (`voucher_discount_minor`) on the voucher, which is what cost reports use. `crm.contact.merged` → re-point
vouchers, plays and links to the winner. `crm.contact.archived` with `reason = "erasure"` → void the person's unredeemed
vouchers, detach them from every record, revoke their links; other archives change nothing. All handlers are
idempotent (state checks, not event ids); malformed payloads are dead-lettered (`events.Permanent`). No ordering
assumption beyond "the order was redeemed before its event".

## 8. Settings, flags and actions

| Key | Kind | Default | Effect | Safe range / danger |
|---|---|---|---|---|
| `default_voucher_validity_days` | setting | 14 | voucher lifetime when the prize has no `validity_days` | 1–365 |
| `voucher_code_length` | setting | 8 | symbols per new code | 6–16; shorter = easier to guess |
| `max_daily_budget_minor` | setting | 0 | cap on the expected cost awarded per day of the workspace's zone (Asia/Dhaka in Bangladesh; BUG-1043) across all campaigns (0 = none) | ≥ 0; lowering it mid-day stops awards at once |
| `allow_anonymous_play` | setting | false | shareable links; bearer vouchers | turn on only for campaigns you can afford to be farmed |
| `link_ttl_hours` | setting | 72 | default lifetime of an issued link | 1–720 |
| `max_plays_per_device_per_day` | setting | 20 | per device fingerprint and 24 h; 0 = off | shared Wi-Fi + same phone model share a fingerprint: do not set it to 1 |
| `max_play_attempts_per_link_per_hour` | setting | 30 | throttle on one link; 0 = off | |
| `assumed_order_value_minor` / `assumed_delivery_cost_minor` | settings | 250000 / 12000 | cost model for percent_off / free_delivery prizes | affects budget accounting only |
| `public_base_url` / `link_path_prefix` | settings | "" / "/play" | the URL of issued links: `<origin><prefix>/<token>` | must match the route the public app serves |
| `play.spin_wheel` / `play.scratch_card` | flags | on | the game kind can be activated and played; off → page state `game_disabled` | issued vouchers keep working |
| `play.pause_all_campaigns` | action, **dangerous** | | pauses every active campaign of the tenant; returns the ids | the quickest stop for a mispriced prize; resume campaign by campaign |
| `play.expire_vouchers` | action | | announce expired vouchers once; `dry_run` counts first; `campaign_id` narrows | harmless; the hourly tick does the same |
| `play.simulate_distribution` | action | | Monte-Carlo: `n` (≤ 1 000 000, default 10 000) draws with the production selection code; empirical vs configured per prize, 4σ tolerance, χ²; `respect_limits` plays the campaign forward with stock and budgets depleting. Writes nothing | 1 M draws take ≈ 1.5 s with limits |

A settings write replaces that tenant's whole override layer (platform behaviour), so send every key you want to keep.

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| How do I know it is healthy? | `Health()`: `db`, `contacts`, `catalog`, `vouchers` port flags; `degraded` when the contacts port is missing. Metrics: `play_games_played_total`, `play_plays_rejected_total{reason}` (a spike of `rate_limited` or `already_played` means farming or a broken page), `play_vouchers_redeemed_total{result}` (`released` = cancelled orders) |
| Usual failure modes? | 503 `crm_unavailable` when issuing links: crm not registered. Everyone gets `campaign_exhausted`: budget or stock used up: raise `budget_minor` / `max_awards` or end the campaign. A customer says "link expired": issue a new link (same contact, same campaign: a fresh one is minted after expiry). `rate_limited` for one customer: shared device limit (`max_plays_per_device_per_day`) |
| Kill switch? | `/public/v1/play` answers 503 `module_killed` and `/v1/play` too; nothing is deleted. The `contracts.Vouchers` port is **not** refused while killed (open question D-064): checkout and sales keep honouring issued vouchers |
| Is a play fair? | `play.simulate_distribution` for the odds; `GET /plays` shows `audit_replay_ok` and the stored candidates and roll for any single play |
| Replay or repair? | `play.expire_vouchers`; re-delivering `sales.order.cancelled` / `crm.contact.merged` is safe. A voucher stuck "redeemed" by a dead order: cancel the order in sales (it releases) |
| Which jobs run? | `play.tick`, **per tenant**, a self-rescheduling chain (like sales' stale sweep): enqueued on activation, on window edits and when a voucher is issued, for the next full hour or the exact start/end instant; each run opens windows, ends campaigns past `ends_at`, announces expired vouchers once, and reschedules while there is time-driven work. 5 attempts, 2 min timeout ([jobs runbook](../../runbooks/jobs.md)) |
| What can wake someone up? | Nothing pages on its own; a budget overrun is impossible by construction (§3.2). Treat a sudden wave of `play.voucher.issued` as a marketing incident (`play.pause_all_campaigns`) |

## 10. Security and privacy

* **Tenant isolation:** every table is under forced RLS; all access is through `InTenantTx` / `InTenantReadTx`; public handlers learn the tenant from the MAC-verified token and call `httpx.CheckModuleFor`.
* **Randomness:** `crypto/rand` for draws and codes, rejection sampling, never `math/rand` (the simulation action uses the same generator).
* **Bearer secrets:** voucher codes and link tokens are never logged, never in events or audit entries, masked for read-only roles; code search is manage-only (otherwise a viewer could rebuild masked codes by exact-match probing). Link tokens are stored as sha256 only.
* **PII:** `contact_id` only. The device fingerprint is `HMAC-SHA256(OWLETLY_PII_PEPPER, "play/device/v1|tenant|ip|user-agent")`: no raw IP or user agent is stored, and fingerprints cannot be correlated across tenants. Erasure requests (`crm.contact.archived` reason `erasure`) detach the person and void what they hold.
* **Abuse:** per-IP platform rate limit; per-link hourly attempt cap; per-device daily cap; one play per contact; budgets and stock bound the loss; anonymous play is off by default. Voucher guessing: 39-bit codes, throttled upstream by checkout's per-link quote limits.
* **STRIDE:** spoofing/tampering of links: MAC + constant-time compare, uniform 404; repudiation: audit JSON per play and audit-log entries for every staff change; information disclosure: public config exposes labels and terms only (a test asserts no weights, stock, budgets or costs leak); denial of service: the campaign lock serialises plays per campaign by design (~ms each).

## 11. Testing

Unit (no DB): `domain_test.go` — codes, `CryptoIntn` bias, candidate building, expected cost, draw boundaries, audit replay, statistical weight check, voucher quote and usability tables, phases, prize/campaign/theme validation, `Opt` JSON, tokens (tamper every character), manifest and settings schema, simulation (fair, biased, limits).
Integration (`testkit`, isolated database per package): `campaign_test.go` (CRUD, lifecycle, prize rules, RBAC, links, eligibility), `engine_test.go` (concurrency, budgets, daily budget across campaigns and days, audit, phases, limits, anonymous play, flags, kill switch, link failures, revoke, tenant isolation), `vouchers_test.go` (port semantics, races, transaction joining, void, filters, closer extras, all subscriptions), `jobs_test.go` (tick, expiry, actions, health), `seed_test.go` (seeder idempotency and consistency), `engine_internal_test.go` (roll → prize mapping, failed play leaves no trace).
SDK: `packages/sdk/src/modules/play.test.ts`. Run: `cd services/core && OWLETLY_TEST_DATABASE_URL=… go test -p 2 ./internal/modules/play/...` (coverage ≈ 88%).

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking |
|---|---|---|---|
| The public game page (`/play/<token>`) does not exist: apps/checkout (or a new app) must add the route and animate to `segment_index` | links 404 in a browser until built; the API is complete | frontend | SDK `play.getGame` / `playGame` |
| ~~`contracts.Contacts` has no segment membership~~ **Resolved 2026-12-01**: crm implements the optional `InSegment`, so `eligibility.segment_id` is enforced | a segment-targeted campaign is not restricted yet (tags and new-customers rules are) | crm | request to add the method to the port |
| ~~Event catalog needs: `play.voucher.released` (new); `play.voucher.issued` / `redeemed` / `campaign.*` / `game.played` payload additions (§7); play as consumer of `sales.order.cancelled`, `sales.order.pending_verification`, `sales.order.amended`, `crm.contact.merged`, `crm.contact.archived`; `kind` vocabulary (`spin`/`scratch` in events vs `spin_wheel`/`scratch_card` in the API)~~ **Resolved** (checked 2026-12-12, BUG-0482): [event catalog](../event-catalog.md) §3.13 lists every play event with the additions (`play.campaign.*` carry `kind` and `game_kind`) and §4 lists play's five subscriptions | none | architecture | consolidated by the orchestrator |
| `play.voucher.redeemed.discount_minor` is the last quote (cached 7 days) or the amount_off value; the exact discount arrives later via the sales order events and is stored on the voucher | pulse should prefer `voucher_discount_minor` on `sales.order.*` for promotion cost | pulse | §7 |
| Business modules cannot enumerate tenants, so the tick is a per-tenant self-rescheduling chain; if the job table is wiped it restarts at the next activation or voucher issue | expiry announcements may be late, never wrong | platform | same note as sales' stale sweep |
| D-064: a killed module's ports still answer | vouchers keep working during a play kill switch (intended here), mutating calls are not refused | ops / platform | D-064 |
| No retention: plays, links and vouchers are kept forever | small rows; revisit at scale (partition `plays` by month) | play | |
| Redemption does not re-check the minimum order or contact (sales validates first) | a caller that skips `Validate` can over-apply | sales | contract: Validate then Redeem |
| Reaching a customer who won but closed the page: only closer's reaction to `play.voucher.issued` | none if closer is installed | closer | `Vouchers.GetVoucher` |

### 12.1 Changes from the UI review (2026-12-01)

- **`POST /v1/play/campaigns/{id}/simulate`** `{n?, respect_limits?}` (play.read; n ≤ 100 000, default 10 000):
  the Monte-Carlo fairness check of the ops action `play.simulate_distribution` for the console. Writes nothing.
- **Segment eligibility is enforced**: crm's Contacts provider now implements `InSegment` (row below resolved).
- **Voucher rejection codes on the wire** (from `contracts.ErrVoucher*`): `voucher_not_found`, `voucher_expired`,
  `voucher_already_redeemed` (ErrVoucherUsed), `voucher_min_order_not_met` (ErrVoucherMinOrder),
  `voucher_not_for_this_customer` (ErrVoucherWrongContact); 503 `vouchers_unavailable` when play fails.
- **D-064**: play's `Vouchers` port intentionally keeps answering while play is killed (a voucher a customer already
  holds is honoured); every other provider refuses mutating port calls when killed.

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-11-20 | Module built: campaigns, prizes, signed links, fair server-side draw with audit, vouchers port, subscriptions, tick job, three ops actions, seeder, SDK client | — |
| 2026-12-01 | UI review: tenant simulate route, segment eligibility live, wire codes documented | §12.1 |
