# pulse — owlERP · Profit module (ad attribution and net realised profit)

> Status: Living · Owner: pulse team · Created 2026-11-21 · Last reviewed 2026-11-21
> Manifest: `services/core/internal/modules/pulse/module.go` · Version: 0.2.0 · Tier: suite

## 1. Purpose

A Bangladeshi social-commerce merchant pays Meta for every click and keeps only the parcels a customer actually accepts.
Ad dashboards report "purchases" and ROAS on orders that were later refused at the door, and nobody subtracts the courier
that carried the parcel there and back, the COD collection fee, the wallet fee or the packaging. pulse answers the question
that decides whether the ads should keep running: **after everything, how much did we keep?** It does so per order, per
campaign, per channel and per day (the **net realised profit**, NRP), shows where the money was lost (RTO cost, unallocated
spend), and raises alerts when a campaign stops paying.

pulse is **self-contained**: it never reads another module's tables and never calls another module for the numbers it
reports. Sales orders, courier fees, advance payments, stock cost, conversations, ad touches and checkout links arrive
as events; ad spend comes from the Meta Marketing API (integration kind `ads`, owned here). Ports are used only by the
seeder and as a cost-of-goods fallback.

Out of scope: the ledger (books: pulse does not post journal entries and does not reconcile with them — see §12), the
ad creative / budget management (pulse reads spend, it never changes a campaign), customer-level lifetime value, and
tax reporting.

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `pulse` / `erp` / `owlERP · Profit` |
| Colour | `#BE185D` |
| DependsOn | `sales` (orders are what pulse measures), `books` (D-027: initialisation and seed order; pulse reads nothing from it). `closer`, `shield`, `stock`, `checkout`, `crm` are event producers / lazy ports, not dependencies. |
| Permissions | `pulse.read` (every role, via the viewer rule), `pulse.settings.manage` (owner, admin, marketer) |
| Settings | 21 keys, §8. The secret (`meta_ads_access_token`) is `writeOnly` and masked in every response; Owletly's Meta app secret is `OWLETLY_META_APP_SECRET` in the server environment, no setting since CRED-2 (the settings view's `secrets_set.meta_app_secret` reports its presence). |
| Flags | `pulse.ads_sync` (on), `pulse.profit_dashboard` (on) |
| Actions | `pulse.sync_ads_now {ad_account_id?, days?}`, `pulse.rebuild_economics {from?, to?}`, `pulse.recompute_kpis {from?, to?}` — all tenant scope, none dangerous (idempotent, derived data only) |
| Publishes | `pulse.ad_spend.synced`, `pulse.attribution.recorded`, `pulse.profit.recomputed`, `pulse.alert.raised` |
| Consumes | `sales.order.{created,pending_verification,voice_confirming,advance_required,ready_for_dispatch,dispatched,delivered,refused,returned,cancelled,amended}`, `closer.conversation.{started,attributed,closed}`, `checkout.link.{issued,opened,completed}`, `shield.parcel.{booked,delivered,returned,settled}`, `shield.advance_fee.{paid,refunded}`, `stock.move.completed`, `payments.payment.{captured,refunded}`, `payments.dispute.closed` (`pulse__online_payment_fees`) |
| Integrations | `ads.meta` (live adapter + deterministic simulator, `internal/integrations/ads`) |
| Metrics | `pulse_orders_projected_total{status}`, `pulse_attributions_total{model}`, `pulse_ads_sync_runs_total{status}`, `pulse_ads_spend_rows_total`, `pulse_kpi_days_recomputed_total`, `pulse_alerts_total{kind}`, `pulse_events_ignored_total{reason}` |

## 3. Domain model

### 3.1 Net realised profit

```
NRP = Σ revenue ex VAT   (orders delivered)
    − Σ cost of goods    (orders delivered)
    − Σ ad spend         (everything Meta billed, attributed or not)
    − Σ forward courier fee (every dispatched parcel: delivered, refused, returned, in flight)
    − Σ return courier fee  (refused / returned parcels)
    − Σ COD fee          (orders delivered: cod_fee_bps of the cash the courier collected, or the courier's own figure)
    − Σ gateway fee      (the providers' real fees of online payments, else gateway_fee_bps of prepaid / advance money)
    − Σ packaging        (every dispatched parcel)
```

A refused parcel therefore earns nothing and still costs the courier both ways, the packaging and the ad spend that
brought it: that is the "RTO cost" every COD seller feels and pulse makes visible. Revenue is `total − tax`, so the
delivery charge the customer paid counts as revenue and offsets the courier fee.

Per order (`order_economics.net_profit_minor`) the same formula applies with the order's **allocated** ad cost in place of
the global spend. Two accounting identities tie the views together and are checked by the integration tests
(`assertProfitInvariant`):

```
Σ daily_kpis.net_profit  =  Σ order.net_profit  +  Σ order.ad_cost_allocated  −  Σ ad_spend
campaign.net_profit      =  Σ live-order.net_profit  −  (campaign spend − Σ allocated)
```

### 3.2 Where each figure comes from (and how good it is)

| Figure | Best source → fallback | Source label (`*_source`) |
|---|---|---|
| Cost of goods | `stock.move.completed` (Σ outgoing − Σ return of the order) → unit costs snapshotted on the sales order lines → `Catalog.UnitCost × qty` (delivered orders only, needs the stock port) | `stock` / `order_lines` / `catalog` / `none` |
| Courier fee | `shield.parcel.settled` (courier invoice; zero is real) → `parcel.delivered` / `parcel.returned` → `parcel.booked` → zone estimate (`shipping_cost_inside/outside_dhaka_minor`; none for a pickup order or the merchant's own shipping outside Bangladesh, sales zones `pickup` / `shipping`, BUG-0490) | `settled` / `delivered` / `booked` / `estimate` |
| Return fee | `parcel.returned.return_fee_minor` → `return_shipping_ratio_bp` of the forward fee | — |
| COD fee | courier settlement `cod_fee_minor` → `cod_fee_bps` of (courier-reported collected cash → sales `cod_collected_minor` → total − prepaid) | — |
| Gateway fee (`gateway_fee_minor`) | the providers' actual fees from `payments.payment.captured` / `.refunded` (`fee`, kept even when the money is refunded) + `gateway_fee_bps` of the paid money no reported fee covers: `max(sales paid_minor, shield net advance, online money still held) − captured money with a known fee` (ADR-0021, 2026-12-01; `order_costs.online`) | — |
| Packaging | `packaging_cost_minor` per dispatched parcel | — |

Courier fees of `0` mean "not reported" (the courier contract says so) except in a settlement. A better source always
replaces a weaker one and never the reverse; a late `booked` report cannot undo a `settled` one.

### 3.3 Order projection (`order_economics`)

One row per order, written only by `mutateOrder` (single write path). Inputs are merged from events; the derived columns
are recomputed from the inputs and the current settings every time, so they are always rebuildable
(`pulse.rebuild_economics`).

* **Stale-event rule.** Amounts, lines and status follow the **order version** (`order_version`); an event with a lower
  version never overwrites them. Timeline timestamps are facts: the event that entered a status sets that status's
  timestamp, whatever the arrival order.
* **Stage** (`0` cart · `1` placed · `2` verified · `3` dispatched · `4` delivered) only moves forward; `cancelled` keeps
  the stage the order had. Refused and returned orders end at stage 3.
* **The workspace's days** (D-024, BUG-1043). Every `*_on` column is the calendar day of the timestamp in the
  workspace's time zone (`tenant.timezone` through `contracts.Workspace`, cached 10 min with the currency; Asia/Dhaka
  for a Bangladeshi workspace, whose days never moved; a profile that cannot be read retries the event rather than
  guess Dhaka). A milestone no event reported is estimated from the next known one (placed → created day, dispatched →
  delivered/failed day) so the order still lands on a sensible day; the `*_at` columns hold only what was reported.
  `pulse.day_zones` records the zone a workspace's stored days are counted in; when it differs from the workspace's
  zone (every row before 2026-12-19 was a Dhaka day; ops may correct a zone later) the `pulse.rezone` job recomputes
  them (§9).

```mermaid
stateDiagram-v2
    [*] --> cart: sales.order.created
    cart --> placed: pending_verification (confirmed_at)
    placed --> verified: ready_for_dispatch
    verified --> dispatched: dispatched
    dispatched --> delivered: delivered
    dispatched --> dispatched: refused / returned (stage stays 3)
    cart --> cancelled: cancelled
    placed --> cancelled: cancelled
    verified --> cancelled: cancelled
```

### 3.4 Attribution

An order is credited to an ad in this order of evidence (`ChooseAttribution`, pure and table-tested):

1. **`ref_code`** — the order itself carries an ad or campaign reference (sales `attribution.ad_ref` / `campaign_ref` or
   `snapshot.source.ad_id`, copied by closer / checkout from the conversation). Always wins.
2. **Touches** — ad touches (`closer.conversation.started` with an ad, `closer.conversation.attributed`) of the order's
   own conversation, else of the same contact, inside `attribution_window_days` before the order (and up to one hour
   after, for clock skew). `last_touch` takes the most recent, `first_touch` the earliest (ties break on ad, then
   campaign reference, so the result is deterministic).
3. Otherwise the order is **organic** (no attribution row).

Meta ids are stored as references (`ad_ref`, `campaign_ref`) and resolved to pulse's `ads` / `campaigns` rows once the
ad is synced; until then the order shows as `unmatched_orders` in the campaigns report and joins the campaign when the
spend lands. Events race, so a touch arriving *after* its order re-attributes the order. Sandbox conversations
("Try the agent") never count (D-158).

### 3.5 Ad-cost allocation (the documented method)

> The spend of a campaign on a day is split **evenly** across the **live** orders attributed to that campaign that
> day. Live = placed and not cancelled. The split is exact (largest remainder: the earliest orders carry the extra
> paisa) and re-done whenever an order joins, leaves, is cancelled, or the spend changes.

* The day of an order is the day it was **placed** (created day for carts), not the day it was delivered, so spend and the
  orders it bought line up.
* Spend on a (campaign, day) without live orders stays **unallocated** and is reported as such per campaign. It is still in
  the global NRP.
* Allocation is by campaign, not by ad; per-ad spend, orders and delivered counts are shown in the campaign detail.
* Equal split is deliberate: with no per-order click data from Meta, any weighting would be invented precision.

### 3.6 Funnel, KPIs, alerts

* **Funnel** (cohort of orders *created* in the range): conversations (closer) → carts (checkout links issued,
  purpose `order`) → orders created → confirmed by the customer → verified for dispatch → dispatched → delivered, plus
  cancelled / refused / in-flight counts.
* **Daily KPIs** (`daily_kpis`, one row per day of the workspace's zone): event-day aggregation (§3.1). Event handlers only mark days dirty;
  a debounced job (`pulse.kpi_flush`, one per tenant per 5 s) recomputes them and `GET /overview` flushes before reading,
  so a read always reflects every event delivered so far. `pulse.profit.recomputed` is published only when a day's
  figures changed.
* **Alerts** (evaluated after every ads sync and by `pulse.recompute_kpis`, idempotent per kind / campaign / day):
  `roas_below_threshold` (7-day booked ROAS under `alert_min_roas`), `spend_spike` (yesterday ≥ `alert_spend_spike_ratio` ×
  the average of the 7 days before), `negative_profit` (yesterday's NRP < 0). Each threshold is a setting; 0 / false disables.

### 3.7 Concurrency model

Handlers are at-least-once, unordered and may run concurrently. Every write goes through `mutateOrder`, which takes locks
in one fixed order — the order's advisory lock, then the ad-cost groups the order leaves / joins (sorted by day, campaign) —
re-reads the allocation after the locks, recomputes, saves, and re-splits the groups. Ads sync and rebuild take group locks
in the same order. Test: `TestConcurrentEventsKeepAllocationConsistent` (56 shuffled events + a sync in flight, repeated
under `-race`).

The global lock order every transaction follows (`store.go`): at most one order lock, then group locks ascending by
(day, campaign), then rows, then `kpi_dirty` days ascending. A transaction never holds the locks of two orders: code
that re-derives several orders (a late touch re-attributing a contact's orders, the rebuild, the orders an ads sync
resolves) runs one transaction per order (`mutateEach`), and the ads sync transaction itself takes group locks only;
the attributions that waited for the synced ads are re-derived after it commits (a failure there leaves them for the
next sync). Until BUG-0113 the sync re-resolved pending orders inside its own transaction before locking the window's
groups, which inverted the order against a concurrent order event. Tests: `TestSpendSyncTakesGroupLocksInGlobalOrder`,
`TestLateTouchAndRebuildLockOneOrderPerTransaction`, `TestSpendSyncAndOrderEventsDoNotDeadlock` (they record every
lock request per transaction through the test-only `ObserveLocks` seam and fail on any inversion).

## 4. Data

Schema `pulse`; every table is tenant-owned (`tenant_id` after `id`, `platform.enable_tenant_rls`). Money is `bigint` minor
units; `*_on` columns are days of the workspace's zone (`day_zones`); there are no cross-schema foreign keys except `platform.tenants`.

| Table | Purpose | Notes |
|---|---|---|
| `ad_accounts` | connected Meta ad accounts | unique `(tenant, external_id)`; `status` active / paused (disconnected) / error; `synced_through` |
| `campaigns`, `adsets`, `ads` | Meta hierarchy (external ids, names, status, boosted `post_id`) | upserted by external id |
| `ad_spend_daily` | spend per ad per day (the ad account's days, as Meta reports them; asked for in the workspace's days) | unique `(tenant, ad_id, date)`; `spend_minor` in the account currency, `spend_base_minor` in the reporting currency (after `fx_rates`); impressions, clicks, messages |
| `sync_runs` | one row per sync attempt (ok / failed, rows, spend, error) | audit of the Meta sync |
| `conversations` | every non-sandbox conversation closer started (funnel top) | unique `(tenant, conversation_id)`; `seeded` marks demo rows |
| `touches` | ad touches that can earn orders | unique `(tenant, conversation, ad_ref, campaign_ref)` |
| `carts` | checkout links issued / opened / completed | unique `(tenant, jti)` |
| `attributions` | at most one per order: `model` ref_code / last_touch / first_touch, ad/campaign refs and resolved ids, `order_on` (allocation day), `weight_bp` | unique `(tenant, order_id)` |
| `order_costs` | shield cost facts per order: courier fees with source rank, return fee, COD fee, advance payments / refunds (keyed by `advance_fee_id`) | kept apart so events commute |
| `stock_moves` | `stock.move.completed` outgoing / return operations of orders | unique `(tenant, operation_id)` |
| `order_economics` | the projection: inputs, timeline, derived economics, `ad_cost_allocated_minor`, `net_profit_minor`, `branch_id` (the order's branch from its events, else the workspace's default branch; public beta B1) | unique `(tenant, order_id)`; rebuildable |
| `daily_kpis` | pre-aggregated KPIs per day of the workspace's zone | unique `(tenant, date)`; rebuildable |
| `kpi_dirty` | days awaiting recomputation | primary key `(tenant, date)` |
| `alerts` | raised alerts | unique `NULLS NOT DISTINCT (tenant, kind, campaign, date)` |
| `day_zones` | the IANA zone the workspace's stored days are counted in (BUG-1043) | primary key `tenant_id`; written on the first check and by `pulse.rezone` |

Migrations: `0001_schema.sql` (schema), `0002_core.sql` (all tables, RLS, indexes), `0003_cancelled_index.sql`
(`cancelled_on` index for the KPI aggregation), `0004_online_payments.sql`, `0005_workspace_days.sql` (`day_zones`; every
workspace with stored days starts at Asia/Dhaka, and the ones in another zone get `pulse.rezone` queued at deploy),
`0006_meta_secret_env_only.sql`, `0007_branch.sql` (2026-12-23, B1: `order_economics.branch_id`, backfilled to
`platform.default_branch_id(tenant_id)`; `daily_kpis` keeps no branch dimension — a branch's overview is aggregated from
the orders on read). Conventions: [data-model §3](../data-model.md); the data-model §4.10
sketch names `profit_daily`, implemented as `daily_kpis`.
Volume: one `order_economics` row per order (+ one attribution, ≤ one costs row), one `ad_spend_daily` row per ad per day,
one `daily_kpis` row per day. A merchant with 10 k orders/month and 40 live ads stores ≈ 10 k + 1.2 k rows/month; no
partitioning needed. `conversations`, `touches` and `carts` grow with traffic (≈ 1 row per chat) and can be pruned after
the attribution window plus the longest delivery time if ever needed.

## 5. API

Base `/v1/pulse`. Ranges are `?from=YYYY-MM-DD&to=YYYY-MM-DD` (inclusive days of the workspace's zone, default last 30,
max 366; 400 with field errors otherwise); every `range` echo names its `timezone` (BUG-1043).

| Method and path | Permission | `Idempotency-Key`? | Purpose |
|---|---|---|---|
| `GET /overview` | `pulse.read` | n/a | KPI tiles, previous-period tiles, zero-filled daily series, data freshness. `branch_id` (B1) narrows it to one branch's orders, aggregated from `order_economics` with computeKPI's day roles: carts and conversations are 0 (a chat is not an outlet's) and `ad_spend_minor` is the ad cost allocated to the branch's orders on their placed day, not the account's billed spend; the response echoes `branch_id` |
| `GET /campaigns` | `pulse.read` | n/a | per campaign: spend, impressions, clicks, conversations, orders, delivered, refused, ROAS, true ROAS, CPA, true CPA, net profit; organic and unmatched |
| `GET /campaigns/{id}` | `pulse.read` | n/a | one campaign: ads and the daily spend / order series |
| `GET /funnel` | `pulse.read` | n/a | conversations → carts → orders → confirmed → verified → dispatched → delivered |
| `GET /channels` | `pulse.read` | n/a | orders, delivery rate, AOV, profit per sales channel |
| `GET /orders` | `pulse.read` | n/a | order economics list (`status`, `channel`, `campaign_id`, `branch_id`, cursor paging; rows carry `branch_id`); needs the profit flag |
| `GET /orders/{id}/economics` | `pulse.read` | n/a | one order's waterfall, attribution, timeline and source labels; needs the profit flag |
| `GET /alerts` | `pulse.read` | n/a | raised alerts, newest first |
| `GET /ad-accounts`, `GET /sync-runs` | `pulse.read` | n/a | connected accounts with sync state; recent sync attempts |
| `GET /settings` | `pulse.read` | n/a | effective settings (secrets masked) + `secrets_set` + overridden keys |
| `POST /ad-accounts` | `pulse.settings.manage` | yes (idempotent by account id anyway) | connect `{external_id, name?, access_token?}`: stores the id in `ad_account_ids` and the token as the write-only setting, queues the first sync |
| `POST /ad-accounts/{id}/sync?days=` | `pulse.settings.manage` | n/a | sync one account now (synchronous) |
| `DELETE /ad-accounts/{id}` | `pulse.settings.manage` | n/a | stop syncing (history is kept; account is `paused`) |
| `PUT /settings` | `pulse.settings.manage` | n/a | partial update; masked secret echoed back = unchanged, `""` clears, `null` removes the tenant override |

Error codes: `feature_disabled` (403/422: a flag is off), `setting_operator_only` (403: `meta_graph_api_base`),
`invalid_settings` (422), `fx_rate_missing` / `fx_rate_invalid` (422: ad account or order in a foreign currency without
`fx_rates`), `ads_auth_failed` / `ads_rejected` / `ads_request_failed` (Meta errors, recorded on the account, never with the token),
plus platform validation (`errors[]`) and 404. No public routes, no hooks.

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Catalog` | consumes (lazy, optional) | `UnitCost` — cost-of-goods fallback of delivered orders whose lines carry no cost; absent → source `none` |
| `contracts.Contacts`, `contracts.Orders` | consumes (lazy, **seeder only**) | `FindByPhone` (demo contacts), `ListOrdersByContact` to discover sales' seeded orders |
| `ads.meta` | owns | **Live**: `GET /{version}/act_<id>/campaigns` and `/insights?level=ad&time_increment=1&time_range=…` (spend, impressions, clicks, `onsite_conversion.messaging_conversation_started`), cursor paging (the `paging.next` URL is never followed because Meta embeds the token in it), token only in the `Authorization` header, optional `appsecret_proof`, spend parsed from decimal strings without floats, Meta error codes mapped to retryable (rate limits, 5xx) vs permanent (auth, rejected). **Simulator** (default): three campaigns per account with hash-derived daily spend ৳500–৳4,999; the demo account `act_dt_demo` mirrors the "Dhaka Threads" seed: campaigns `dt-winter-collection`, `dt-hijab-ctwa`, ads `dt-ad-01…06`, ≈ ৳220/day. `SetSpend`, `FailWith` for tests. |

Credentials come from the tenant's settings (`meta_ads_access_token`, `meta_graph_api_version`) and from the server
environment for Owletly's Meta app secret (`OWLETLY_META_APP_SECRET`, D-1676: every call's `appsecret_proof` is the one
platform app's; the per-workspace `meta_app_secret` setting went with CRED-2 on 2026-12-22);
`meta_graph_api_base` is operator-only (a tenant must not point the server at another host). In `live` integration mode a
missing token is `integration_not_configured`, recorded on the account.

## 7. Events

Payloads: [event catalog](../event-catalog.md) §3.3–3.11 (producers' rows) and §3.11 (pulse's own).

**Published**

* `pulse.ad_spend.synced` — one per account per successful sync: `{ad_account_id, from, to, spend_minor, currency, spend_base_minor, rows}`.
* `pulse.attribution.recorded` — when an order is attributed or its attribution changes (not on every order event):
  `{order_id, campaign_id|null, ad_id?, model, weight, campaign_ref?, ad_ref?}`. `campaign_id` is null until the ad is synced.
* `pulse.profit.recomputed` — a day's KPIs changed (a day of the workspace's zone): `{date, revenue_minor, cogs_minor, delivery_minor, refusal_loss_minor, ad_spend_minor, fees_minor, packaging_minor, net_profit_minor, currency, orders, delivered}`.
* `pulse.alert.raised` — `{kind, campaign_id?, date, detail}`.

**Consumed** (durable consumers `pulse__<handler>`)

| Handler | Events | Effect |
|---|---|---|
| `project_order` | `sales.order.*` (11 types) | order economics; attribution; allocation |
| `funnel_conversation` | `closer.conversation.started` / `attributed` / `closed` | funnel top, ad touches, order ↔ conversation link (sandbox ignored) |
| `funnel_cart` | `checkout.link.issued` / `opened` / `completed` | carts (purpose `order` only) |
| `courier_costs` | `shield.parcel.booked` / `delivered` / `returned` / `settled` | courier fees (ranked), return fee, COD fee, COD collected |
| `advance_fees` | `shield.advance_fee.paid` / `refunded` | prepaid money for the wallet fee |
| `cogs_from_stock` | `stock.move.completed` | outgoing / return cost (other kinds ignored) |

Idempotency and ordering: every handler is **commutative and idempotent** — cost facts are keyed by their own ids
(`advance_fee_id`, stock `operation_id`, cart `jti`, conversation id), orders are merged by version, attributions are keyed
by order, KPI days are recomputed from state. Cost facts arriving before their order wait in `order_costs` / `stock_moves`.
Tested with shuffled, duplicated, stale and concurrent deliveries.

## 8. Settings, flags and actions

| Key | Kind | Default | Effect | Safe range / danger |
|---|---|---|---|---|
| `cod_fee_bps` | setting | 100 | courier COD charge, % of collected cash, until a settlement reports it | 0–1000 |
| `gateway_fee_bps` | setting | 150 | wallet fee on prepaid / advance money | 0–1000 |
| `packaging_cost_minor` | setting | 2000 | packaging per dispatched parcel (paisa) | 0–100 000 |
| `shipping_cost_inside_dhaka_minor` / `…outside_dhaka_minor` | setting | 6000 / 11000 | courier fee assumed until the courier reports one | |
| `return_shipping_ratio_bp` | setting | 5000 | return fee as % of the forward fee when unreported | 0–30000 |
| `reporting_currency` | setting | BDT | currency of every KPI; when no operator sets it (tenant or global layer) it follows the **workspace's currency** (`contracts.Workspace`, cached 10 min) — an AU workspace reports in AUD instead of failing every order projection with `fx_rate_missing` | ISO 4217 |
| `fx_rates` | setting | `{}` | ৳ per 1 foreign unit (`{"USD": "122.50"}`); required for foreign ad accounts / orders | decimal strings |
| `attribution_window_days` | setting | 7 | how far before an order a touch still earns it | 1–90 |
| `attribution_model` | setting | `last_touch` | `last_touch` or `first_touch` for touch-based attribution (`ref_code` always wins) | |
| `ads_sync_interval_minutes` | setting | 60 | minutes between scheduled syncs | 5–1440 |
| `ads_backfill_days` / `ads_lookback_days` | setting | 60 / 3 | history on first sync / days re-read on every sync (Meta restates recent spend) | lookback ≤ backfill |
| `ad_account_ids` | setting | `[]` | accounts to sync (added by `POST /ad-accounts`) | ≤ 20 |
| `meta_ads_access_token` | setting (secret) | `""` | the workspace's own Marketing API token; write-only, masked. Owletly's Meta app secret (`appsecret_proof`) is `OWLETLY_META_APP_SECRET` in the server environment (D-1676), never a setting since CRED-2 (migration 0006 cleared the old `meta_app_secret` values) | never logged |
| `meta_graph_api_version`, `meta_graph_api_base` | setting | `v26.0` (the pin, D-793), `https://graph.facebook.com` | Marketing API version of ads insights and campaigns (about 12-month lifetimes): since 2026-12-05 a version Owletly does not know or one whose Marketing API expiry Meta announced is refused, and closer's daily check warns before it expires ([meta.md](../integrations/meta.md) §2); base is operator-only and must be https (loopback http for tests) | |
| `alert_min_roas`, `alert_spend_spike_ratio`, `alert_negative_profit`, `alert_min_spend_minor` | setting | 1.0, 2.5, true, 50000 | alert thresholds; 0 / false disables | |
| `pulse.ads_sync` | flag | on | off: scheduled chain ends, manual syncs refused (422) | |
| `pulse.profit_dashboard` | flag | on | off: every profit field omitted, `/orders*` answers 403 | |
| `pulse.sync_ads_now` | action | — | syncs every connected account (or one), re-reads `days`; returns per-account results | needs the flag on |
| `pulse.rebuild_economics` | action | — | re-derives every order created in the range from stored facts + current settings (incl. re-attribution), re-splits ad cost, recomputes KPIs; default last 90 days | run after changing cost or attribution settings; changing a setting alone never rewrites history |
| `pulse.recompute_kpis` | action | — | rebuilds the KPI rows of the range and re-evaluates alerts | |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| How do I know it is healthy? | `Health()`: db ping, integration mode, `ads.meta` adapter registered in live mode. Per workspace: `GET /overview` → `freshness` (`ads_synced_at`, `ad_account_errors`), `GET /sync-runs`, `GET /ad-accounts` (`status`, `last_error`). Metrics: `pulse_ads_sync_runs_total{status="failed"}` rising, `pulse_events_ignored_total`. |
| Spend is zero / stale | Account `status=error` → read `last_error` (token expired = `ads_auth_failed`: reconnect with a new token; Meta rate limit = retried by the next slot). `pulse.ads_sync` flag off or no `ad_account_ids` ends the chain: turn it back on and trigger `pulse.sync_ads_now` (the chain restarts on the next order event, connect, or settings save). |
| Foreign-currency ad account fails with `fx_rate_missing` | Set `fx_rates` (`{"USD": "122.50"}`), then `pulse.sync_ads_now`. Order events in a foreign currency are retried until the rate exists (then dead-lettered; replay from ops). |
| Orders show as `unmatched` | The ad they cite is not synced yet; sync (or wait one interval). They join the campaign automatically and their ad cost is allocated then. |
| Profit looks wrong after changing a cost setting | Settings do not rewrite history: run `pulse.rebuild_economics`. For a single day: `pulse.recompute_kpis`. |
| Numbers marked `estimate` | Courier fee not reported yet (shield `parcel.*` events pending / courier silent) — they improve by themselves when the courier or the settlement reports. |
| Kill switch | API answers 503 `module_killed`; consumers and jobs pause (D-059); events backlog in the outbox and drain on release (handlers are idempotent). |
| Replay / repair | Dead-lettered events: replay from ops (`outbox/replay`). Derived data is fully rebuildable: `pulse.rebuild_economics` + `pulse.recompute_kpis`. |
| Jobs | `pulse.ads_sync` — per tenant, self-rescheduling every `ads_sync_interval_minutes`, enqueues its successor *before* syncing (a failure never ends the chain), 4 attempts, 5 min timeout. `pulse.kpi_flush` — per tenant, ≤ 1 per 5 s, 6 attempts, 2 min timeout. `pulse.rezone` (BUG-1043) — per tenant, unique key `pulse.rezone:<tenant>`, 8 attempts, 30 min timeout: recomputes the stored days in the workspace's zone (conversations and carts in SQL, every order through the normal write path, so its allocation group follows it), re-splits every attributed group, rebuilds the KPI days and records the zone in `day_zones`; then runs once more 11 min later (`…:sweep`) for rows a process with the old zone cached still wrote. Queued by migration 0005 and by any pulse call that finds `day_zones` ≠ the workspace's zone. → [jobs runbook](../../runbooks/jobs.md) |
| A workspace's zone was corrected (ops) | Nothing to run: within 10 min (the profile cache) the next pulse call queues `pulse.rezone`; the days move and the KPIs follow. Ad spend days and raised alerts are facts and stay. Check with `SELECT timezone FROM pulse.day_zones` (tenant transaction). |
| What can wake someone up? | Nothing pages: pulse is reporting, not money movement. Persistent `ads_sync` failures for a paying tenant are an ops ticket (SEV4). |

## 10. Security and privacy

* **PII**: none. pulse stores ids (`order_id`, `contact_id`, `conversation_id`), channels and amounts — no names, phones or
  addresses (events carry none, catalog §2.5). Erasure of a contact needs no pulse action beyond the contact id being a
  dangling reference.
* **Secrets**: the Meta token and app secret are `writeOnly` settings: never returned (masked `••••1234` + `secrets_set`), never
  logged, redacted from stored sync errors, never in the audit entry (`pulse.settings.updated` lists keys only), never in a URL
  (Authorization header; `appsecret_proof` HMAC when an app secret is set).
* **SSRF**: `meta_graph_api_base` is operator-only; a tenant cannot make the server call another host.
* **RLS**: every table forced (`TestTenantIsolation`: another tenant sees 404 / zeros; the runtime pool sees no rows outside a
  tenant transaction). SQL is parameterised everywhere.
* **Authorisation**: every route behind `httpx.Require`; `TestEveryRouteIsProtected` walks the real router and fails on an
  unexpected or unprotected route.
* STRIDE rows: [security.md](../security.md) §2.4–2.5 (owletly-core api / worker), §3.3 (tenant isolation).

## 11. Testing

`cd services/core && OWLETLY_TEST_DATABASE_URL='postgres://owletly:owletly@localhost:55432/postgres?sslmode=disable' go test -p 2 ./internal/modules/pulse/... ./internal/integrations/ads/...`

* Domain table tests (`domain_test.go`): the cost model (14 cases), allocation, attribution (15 cases), FX, ranges, sync
  windows, merge rules, timeline fallbacks, settings validation.
* Branch scoping (public beta B2, 2026-12-24; [identity.md](modules/identity.md) §8): `TestBranchScopedPulseIsolation` —
  a branch manager of CTG reads CTG's order economics and CTG's overview (unasked: the lone branch; MAIN's is 403
  `branch_forbidden`); scoped to two branches the overview asks which one and the orders list spans both.
* Integration (`testkit.NewDB`, real Postgres): `economics_` (every formula to the paisa, ranked courier sources, stock
  moves, advances, commutativity / duplicates / stale), `ads_` (allocation, restated spend, FX, failures, connect /
  disconnect, the self-rescheduling chain), `attribution_` (last / first touch, late touch, window, sandbox, ref code),
  `api_` (manifest consistency incl. catalog check of published events, route protection, roles, RLS, overview, funnel,
  channels, pagination, settings API, flags, actions, alerts, published payloads), `concurrency_` (shuffled concurrent
  events + sync; passes under `-race`), `seed_` (idempotent, ports-only, live-vs-seeded override).
* The Meta adapter has its own HTTP tests with a fake Graph server (`internal/integrations/ads/ads_test.go`).

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking |
|---|---|---|---|
| NRP is event-based; pulse does not reconcile with the books ledger (`books.journal_entry.posted` is not consumed) | A merchant comparing pulse to the P&L sees timing and policy differences (e.g. books recognises revenue on dispatch, pulse on delivery) | pulse / books | catalog row `pulse__profit_from_ledger` stays planned |
| Allocation is per campaign/day, equal split | Ad-level and creative-level profit is not available, only spend/orders per ad | pulse | §3.5 |
| Touches follow conversation, else contact: a customer who clicked an ad but chats under a different contact is organic | Under-attribution | pulse | — |
| `crm.contact.merged` is not consumed | After a merge, touches of the loser contact no longer match the winner's orders | pulse | add a `repoint_contact` handler when crm publishes the merge map |
| Meta insights are read per ad; "purchase" conversions reported by Meta are ignored on purpose | pulse measures what was *delivered*, not what Meta claims | pulse | — |
| Live adapter is verified against a fake Graph server only | Field names (`onsite_conversion.messaging_conversation_started`) follow Meta's docs but are untested against production | pulse | needs a sandbox ad account |
| Seeded history estimates the status timeline from the snapshot (order version 0) and uses zone-based courier estimates | Demo only; real events override | pulse | §3.3 |
| Funnel `carts` counts checkout links, so merchants selling only through in-chat orders see carts < orders | Cosmetic | pulse | — |

### 12.1 Changes from the UI review (2026-12-01)

- **COGS.** A stock move valued at zero no longer hides a known cost: with order-line or catalog cost > 0 the
  economics use it (`cogs_source` `order_lines` / `catalog`); a stock cost of 0 stands only when nothing else knows a
  cost.
- **`GET /channels`** answers `ad_spend_minor` and `unallocated_ad_spend_minor` (spend of the range no placed order
  carries); Σ channel `net_profit_minor` − unallocated = the range's net profit on a placed-date basis. Campaigns
  already report it per row and in `totals.unallocated_spend_minor`.
- **Sandbox links** (`checkout.link.*` with `sandbox: true`) are not carts.

### 12.x Card contingency fees (2026-12-03)

The `online_payment_fees` consumer is provider-agnostic: a card payment through the merchant's own SSLCommerz store
(the dormant Bangladesh card contingency, D-585 / D-586) brings SSLCommerz's real fee (2.5 % published; amount −
`store_amount`) into `gateway_fee_minor` like any provider's fee, replacing the 1.5 % `gateway_fee_bps` wallet
estimate, and keeps it after a refund. No code change was needed; test `online_payments_sslcommerz_integration_test.go`.

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-12-23 | Public beta, track B1: `order_economics.branch_id` (migration 0007) from the order events' `branch_id` (the default branch under `contracts.DefaultBranchID` when none is named, also for seeded snapshots without one); `GET /orders?branch_id`, `GET /overview?branch_id` (aggregated from the orders, no carts or conversations, allocated ad cost as spend); console branch filter and column on Order economics and the Profit overview; `TestOrderEconomicsCarryTheBranch` | §4, §5 |
| 2026-12-22 | D-1676 / CRED-2: `OWLETLY_META_APP_SECRET` (with `_APP_ID`, through the integrations hub) is the only source of the `appsecret_proof` secret in `loadSettings` (`applyPlatformMeta`); the `meta_app_secret` setting was removed (400 `validation_failed` on any layer; migration 0006 cleared stored values, workspace layers included) and the settings view reports its presence from the environment (`secrets_set.meta_app_secret`); `TestApplyPlatformMeta`, `TestMetaSecretsClearedByMigration` (in `internal/modules/all` since the compaction's R1) | §6, §8 |
| 2026-11-21 | v0.2.0: full module — order economics projection, attribution (ref code / last / first touch), ad-cost allocation, Meta live adapter + simulator, daily KPIs, funnel, channels, alerts, actions, seeder, SDK client | — |
| 2026-12-01 | UI review: zero stock cost falls back to line cost, channel ad-spend reconciliation, sandbox links ignored | §12.1 |
| 2026-12-01 | Online payments (ADR-0021): `payments.*` consumer `online_payment_fees`, the providers' real fees replace the `gateway_fee_bps` estimate in `gateway_fee_minor` and net profit (`order_costs.online`, migration 0004; lost chargebacks counted once) | §3.2 |
| 2026-12-03 | Card contingency (dormant): SSLCommerz's real fee feeds `gateway_fee_minor` through the existing consumer (test added; no code change) | §12.x, D-585 / D-586 |
| 2026-12-19 | BUG-1043: days are the workspace's (tenant.timezone) everywhere: `*_on` columns, KPI days, report ranges and "today" (`ParseRange`, the ads sync window, alerts' "yesterday"); every range names its `timezone`; `day_zones` + `pulse.rezone` recompute stored days of a workspace in another zone (migration 0005 queues it at deploy); Dhaka workspaces unchanged (`workspace_days_integration_test.go`) | §3.3, §4, §9 |
| 2026-12-18 | BUG-0490: the courier-fee estimate is Bangladesh's zones only; a pickup order and an order of the merchant's own shipping outside Bangladesh (sales zones `pickup` / `shipping`) assume no courier fee instead of the outside-Dhaka taka figure (`ShippingEstimate`, `TestShippingEstimateByZone`) | §3 |
