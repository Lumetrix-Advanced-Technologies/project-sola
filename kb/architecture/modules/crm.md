# crm — owlKEEPER · CRM module

> Status: Living · Owner: crm team · Created 2026-11-18 · Last reviewed 2026-11-19
> Manifest: `services/core/internal/modules/crm/module.go` · Version: 0.2.0 · Tier: core

## 1. Purpose

crm is the merchant's single record of **who the customer is**: one contact per person or company, however they
arrive (Messenger PSID, Instagram IGSID, WhatsApp number, checkout form, manual entry, import), de-duplicated by
phone, with order-derived stats (orders, deliveries, refusals, lifetime value), a lifecycle (lead → customer), a
unified timeline, shield risk tags, and rule-based segments for campaigns. It also runs the small **B2B / wholesale
pipeline** (pipelines, stages, deals, kanban) with activities and tasks.

Out of scope: orders and quotes (sales), messages and conversations (closer), risk scoring (shield), campaign
sending (closer / play). crm only *reads* those through events and ports.

## 2. Manifest summary

| Field | Value |
|---|---|
| ID / Product / Name | `crm` / `keeper` / `owlKEEPER · CRM` |
| Colour | `#F26B0F` |
| DependsOn | `identity` (tenants exist; users own deals/tasks). Other modules are reached lazily (`contracts.Orders` for the assessment fallback) or through events. |
| Permissions | `crm.read` (every role incl. viewer) · `crm.contact.manage` · `crm.deal.manage` · `crm.activity.manage` · `crm.segment.manage` (sales, admin, owner — rbac grants `crm.*` to sales) |
| Settings | `default_pipeline` "Sales Pipeline" · `dedupe_by_phone` true · `auto_create_deal_from_conversation` false · `stale_deal_days` 14 · `risk_tagging` true · `risk_tag_min_score` 70 · `require_lost_reason` false · `default_currency` "BDT" · `max_merge_batch` 20 (§8) |
| Flags | `crm.segments` (default on) · `crm.deal_automation` (default on) |
| Actions | `crm.merge_contacts` (dangerous) · `crm.recompute_stats` · `crm.anonymize_contact` (dangerous) · `crm.ensure_default_pipeline` — tenant-scoped; `crm.rewrap_pepper` — global (every workspace) |
| Publishes | `crm.contact.created`, `crm.contact.updated`, `crm.contact.merged`, `crm.contact.archived`, `crm.channel_identity.linked`, `crm.deal.created`, `crm.deal.stage_changed`, `crm.deal.won`, `crm.deal.lost` ([catalog §3.3](../event-catalog.md)) |
| Consumes | `sales.order.*` → `crm__order_stats` · `sales.quote.*` → `crm__quote_activity` · `shield.assessment.completed` → `crm__risk_tag` · `closer.conversation.started`, `closer.conversation.handed_off` → `crm__conversation_activity` · `identity.tenant.created`, `ops.tenant.created` → `crm__provision_tenant` |
| Integrations | None (channels and couriers belong to closer / shield) |
| Metrics | `crm_contacts_created_total{source}`, `crm_contacts_merged_total`, `crm_deal_stage_moves_total{status}`, `crm_events_consumed_total{type,result}` |

## 3. Domain model

**Contact** (`kind` person | company). Invariants, each with its test:

| Invariant | Enforced by | Test |
|---|---|---|
| At most one *live* contact per phone per tenant (E.164) | `UNIQUE (tenant_id, phone_e164) WHERE phone_e164 IS NOT NULL`; merges and erasure free the phone | `TestContactsCRUDSearchAndIsolation`, `TestContactsPortUpsertsIdentitiesAndDedupe` |
| `phone_hmac = HMAC(OWLETLY_PII_PEPPER, phone_e164)` whenever a phone is set; kept after erasure | `service.setPhone`, `store.anonymize` | `TestMergeAndErasure` |
| `pepper_version` is the version of the pepper `phone_hmac` was derived with (`config.PIIPepperVersion`; 1 for a plain `OWLETLY_PII_PEPPER`); after a rotation the rewrap job moves every contact with a phone to the current version, an erased contact keeps its old pseudonym | `service.setPhone`, `pepper.go` | `TestPepperRotationRewrapsContacts` |
| Exactly one default address when the list is non-empty; `district` = district of the default | `normalizeAddresses` / `fixDefault` | `TestAddressesKeepExactlyOneDefault` |
| Tags are lower-case, `-` for spaces, ≤ 50 chars, no commas/quotes, ≤ 50 per contact | `normalizeTags` | `TestNormalizeTags` |
| Stats are a pure function of `crm.order_facts` (never incremented blindly) | `store.recomputeStats` (SQL) | `TestOrderEventsDriveStatsLifecycleAndTimeline` |
| `marketing_opt_in` ⇒ `opted_in_at` set | `CHECK contacts_opt_in_time` | `TestDiffContactAndOptional` |
| A merged duplicate is a tombstone (`merged_into_id`, archived, no phone); every lookup follows the chain (≤ 10 hops) | `mergeTx`, `store.resolveContactID` | `TestMergeAndErasure` |

Lifecycle: `lead → customer` on the **first delivered order** (automatic, leads only); `vendor` and `blocked` are set by
people and never changed by order outcomes. Merges keep the strongest lifecycle (blocked > vendor > customer > lead).

```mermaid
stateDiagram-v2
    [*] --> lead
    lead --> customer: first delivered order
    lead --> blocked: manual
    customer --> blocked: manual
    blocked --> customer: manual
    lead --> vendor: manual
```

**Order facts.** Each `sales.order.*` event is folded into one `crm.order_facts` row per order by `mergeOrderFact`,
which is commutative and idempotent: the highest-ranked status wins (terminal outcomes share the top rank, ties go
to the newest `occurred_at`), the newest total wins (`sales.order.amended` → `total_after_minor`), and the earliest
placed/delivered times stick. Late, duplicate and out-of-order deliveries therefore converge
(`TestMergeOrderFactIsCommutativeAndIdempotent`). Imported pre-Owletly history uses the same table with `source = 'import'`.

**Deals.** `status` is derived from the stage: a won stage ⇒ `won`, a lost stage ⇒ `lost`, else `open`; entering a
closed stage sets `closed_at` and publishes `crm.deal.won|lost`; moving back to an open stage reopens the deal. A
deal is **stale** when open and untouched (no stage move, no activity) for `stale_deal_days`.

```mermaid
stateDiagram-v2
    [*] --> open: created in first open stage
    open --> open: move between open stages
    open --> won: move to is_won stage
    open --> lost: move to is_lost stage
    won --> open: move to open stage
    lost --> open: move to open stage
```

**Pipelines.** At least one open stage per pipeline, at most 20 stages, unique stage names per pipeline, at least one
active pipeline per tenant. The default pipeline (New 10 % → Qualified 30 % → Quoted 50 % → Negotiation 70 % →
Won 100 % / Lost 0 %) is provisioned lazily on first use, on tenant creation and by `crm.ensure_default_pipeline`.

**Segments.** `SegmentRules` (all present rules AND; list rules OR, except `tags_all`): `tags_any`, `tags_all`,
`tags_none`, `lifecycle`, `kinds`, `districts`, `source_channels`, `last_order_before|after` (dates of the workspace's zone, BUG-1043),
`last_order_before_days|after_days` (relative to now — "Lapsed 90d" never goes stale), `min_ltv_minor`, `min_orders`,
`opt_in_only`. Merged, archived and erased contacts never match; blocked contacts only when `lifecycle` lists
`blocked`. `compileRules` emits SQL from constants only, every value is a `$N` parameter
(`TestCompileRulesIsParameterised`).

## 4. Data

All tables are tenant tables: `tenant_id` first after `id`, enrolled with `platform.enable_tenant_rls`, accessed only
via `InTenantTx` / `InTenantReadTx`.

| Table | Purpose | Notes |
|---|---|---|
| `crm.contacts` | people and companies, stats, latest risk | `UNIQUE (tenant_id, phone_e164) WHERE phone_e164 IS NOT NULL`; indexes on hmac, email, merged_into, last_order_at; GIN on `tags` and trigram on `name` |
| `crm.channel_identities` | PSID / IGSID / wa_id → contact, last profile | `UNIQUE (tenant_id, channel, external_id)` |
| `crm.pipelines` / `crm.stages` | pipelines and kanban columns | unique active name per tenant / per pipeline (case-insensitive) |
| `crm.deals` | B2B / wholesale opportunities | `value_minor` + `currency`; `UNIQUE (tenant_id, source_ref)` makes automated deals idempotent |
| `crm.deal_stage_history` | every stage move (actor, time) | append-only |
| `crm.activities` | calls, notes, tasks, meetings, messages | partial index on open tasks per user; `UNIQUE (tenant_id, source_ref)` for automated tasks |
| `crm.timeline_events` | system facts on a contact (orders, risk, merges, conversations, quotes, deals) | `UNIQUE (tenant_id, dedupe_key)` = consumer idempotency |
| `crm.order_facts` | projection of sales orders + imported history | `id` = sales order id (no cross-schema FK, D-048); source of the stats |
| `crm.segments` | saved rules | unique name per tenant (case-insensitive) |

Migrations: `0001_schema.sql` creates the schema; `0002_init.sql` creates every table, index and RLS enrolment.

Deviations from [data-model §3](../data-model.md), on purpose:

* **C4** — `contacts_tags_gin` and `contacts_name_trgm` do not lead with `tenant_id` (GIN cannot without
  `btree_gin`). RLS still filters every query; revisit with `btree_gin` if the planner misbehaves at scale.
* **C5** — `created_at` / `updated_at` have no DB default or touch trigger: they are written from `Deps.Clock` so
  fixed-clock tests (stale deals, segments by recency) are deterministic.
* **§4.4** lists `address jsonb`; crm stores `addresses jsonb` (a list of `contracts.Address` + `label` +
  `is_default`) and denormalises the default's `district` for segment filters.

Volume: contacts and identities grow with customers (10⁴–10⁶ per tenant); timeline rows ≈ 3–5 per order; order
facts 1 per order. No partitioning needed in v0.x.

## 5. API

All routes are under `/v1/crm` (tenant from the credential). Creating POSTs honour `Idempotency-Key` (platform).

| Method and path | Permission | Purpose |
|---|---|---|
| `GET /summary` | `crm.read` | contacts, open deals, open tasks, default-pipeline value and weighted value |
| `GET /contacts` | `crm.read` | search: `q` (phone in any format or ≥ 4 digits, name, email, exact tag), `tags` (comma, all), `lifecycle`, `kind`, `owner_id`, `channel`, `include_archived`; cursor paged |
| `POST /contacts` | `crm.contact.manage` | create (409 `phone_taken` with meta `contact_id`) |
| `POST /contacts/upsert` | `crm.contact.manage` | `UpsertByPhone` over HTTP (imports) |
| `POST /contacts/merge` | `crm.contact.manage` | `{primary_id, duplicate_ids}` |
| `GET /contacts/{id}` | `crm.read` | detail with identities (tombstones show `merged_into_id`) |
| `PATCH /contacts/{id}` | `crm.contact.manage` | partial update; `null` clears; optional `version` (409 `version_conflict`) |
| `DELETE /contacts/{id}` · `POST /contacts/{id}/restore` | `crm.contact.manage` | archive / un-archive |
| `POST /contacts/{id}/tags` | `crm.contact.manage` | atomic `{add, remove}` |
| `GET /contacts/{id}/timeline` | `crm.read` | activities + system events, newest first, cursor paged |
| `GET /contacts/{id}/orders` | `crm.read` | crm's order projection |
| `GET /contacts/{id}/identities` · `POST` · `DELETE …/{identity_id}` | read / `crm.contact.manage` | list, link (`move=true` to steal; else 409 `identity_linked`), unlink |
| `GET /identities?channel=&external_id=` | `crm.read` | resolve a channel id |
| `GET /tags` | `crm.read` | tags in use with counts |
| `GET /pipelines` · `POST` · `GET/PATCH/DELETE /pipelines/{id}` | read / `crm.deal.manage` | pipelines with stages (DELETE = archive; 409 `pipeline_has_open_deals`, `last_pipeline`) |
| `GET /pipelines/{id}/board?per_stage=` | `crm.read` | kanban columns with count, value, weighted value, `truncated` |
| `POST /pipelines/{id}/stages` · `PUT /pipelines/{id}/stages/order` · `PATCH/DELETE /stages/{id}?move_to=` | `crm.deal.manage` | stage CRUD and reorder |
| `GET /deals` · `POST` · `GET/PATCH/DELETE /deals/{id}` | read / `crm.deal.manage` | deal CRUD; filters `pipeline_id`, `stage_id`, `contact_id`, `owner_id`, `status`, `q` |
| `POST /deals/{id}/move` | `crm.deal.manage` | `{stage_id, lost_reason?, version?}` (kanban drag) |
| `GET /activities` · `POST` · `GET/PATCH/DELETE /activities/{id}` | read / `crm.activity.manage` | activities; `user_id` absent = caller, `null` = team queue; `PATCH {done}` completes/reopens |
| `GET /tasks/mine?scope=&include_unassigned=` | `crm.read` | the caller's tasks (`open`, `overdue`, `today`, `upcoming`, `done`, `all`; "today" ends at the workspace's midnight, BUG-1043); 403 `user_required` for API keys |
| `GET /segments?counts=` · `POST` · `GET/PATCH/DELETE /segments/{id}` | read / `crm.segment.manage` | saved segments with live counts |
| `POST /segments/preview` | `crm.read` | count + 10-row sample for unsaved rules |
| `GET /segments/{id}/members` | `crm.read` | members, cursor paged |

No public routes and no hooks. TypeScript client: `packages/sdk/src/modules/crm.ts` (`crm`, `crmKeys`).

Problem codes introduced: `phone_taken`, `version_conflict`, `contact_inactive`, `identity_linked`, `retry`,
`feature_disabled` (segments flag off), `user_required`, `pipeline_exists`, `pipeline_archived`,
`pipeline_has_open_deals`, `last_pipeline`, `stage_exists`, `stage_has_deals`, `last_open_stage`, `no_open_stage`,
`too_many_stages`, `invalid_move_target`, `deal_archived`, `lost_reason_required`, `segment_exists`.

## 6. Ports and integrations

| Port / integration | Direction | Notes |
|---|---|---|
| `contracts.Contacts` | provides | `UpsertByPhone`, `UpsertByChannelIdentity`, `GetContact` (follows merges; the returned id may differ), `FindByPhone` (no create; `ErrContactNotFound` / `ErrInvalidPhone`), `TagContact` (atomic). Upserts fill empty fields only, never overwrite; a returning customer revives an archived contact. |
| `contracts.Orders` | consumes, lazily | only to map a `shield.assessment.completed` order to its contact when crm has not seen the order yet (retried while the port is absent) |

`UpsertByChannelIdentity` rules: a known identity resolves to its (surviving) contact and merges the profile; an
unknown identity whose profile phone matches a contact is linked to it (`dedupe_by_phone`); a known chat-only contact
that later reveals a phone belonging to another contact is **folded into that contact** (merge, reason
`identity_phone_match`). With `dedupe_by_phone=false` the identity keeps its own contact without the phone.

## 7. Events

Payloads live only in the [event catalog §3.3](../event-catalog.md). Payloads carry ids and `phone_hmac` +
`pepper_version` (the version the pseudonym was derived with, ADR-0010 §4), never raw phones or names.

| Event | Meaning |
|---|---|
| `crm.contact.created` | new contact (`source` channel / checkout / manual) |
| `crm.contact.updated` | `changed_fields` (incl. `lifecycle` on promotion, `tags` on risk tagging, `archived_at` on revive) |
| `crm.contact.merged` | `winner_id`, `merged_ids` — consumers re-point their contact ids |
| `crm.contact.archived` | `reason` `archived` or `erasure` (one per erased id, tombstones included) |
| `crm.channel_identity.linked` | identity attached to a contact |
| `crm.deal.created` / `stage_changed` / `won` / `lost` | pipeline changes (`deal_id, contact_id, pipeline_id, stage_id, from_stage?, to_stage?, status, value_minor, currency`) |

Consumers (all idempotent; the platform inbox dedupes per consumer, and crm's own keys make replays harmless):

* `crm__order_stats` (`sales.order.*`): advisory lock per order, `mergeOrderFact`, stats recompute, lead → customer
  promotion (+ `crm.contact.updated`), timeline row keyed `order:<order_id>:<kind>`. Contact resolution: payload
  `contact_id` (following merges) → `phone_hmac` (live, **never erased** contacts) → the contact already on the fact.
* `crm__risk_tag` (`shield.assessment.completed`): newest assessment wins (older ones only add a timeline row); score
  ≥ `risk_tag_min_score` adds `risk:high`, a later lower score removes it. Unknown order → retried until the order
  fact or `contracts.Orders` can map it.
* `crm__conversation_activity`: timeline rows; with flag `crm.deal_automation` a hand-off creates one task
  (`handoff:<event id>`) and, with `auto_create_deal_from_conversation`, a conversation opens one deal
  (`conversation:<conversation_id>`).
* `crm__quote_activity` (`sales.quote.*`): timeline rows.
* `crm__provision_tenant`: default pipeline.

Ordering: none assumed (facts are commutative; risk uses `occurred_at`).

## 8. Settings, flags and actions

| Key | Kind | Default | Effect | Safe range / danger |
|---|---|---|---|---|
| `default_pipeline` | setting | `Sales Pipeline` | name (case-insensitive) or id of the pipeline new deals go to; created with default stages when missing | any; unknown name ⇒ first pipeline |
| `dedupe_by_phone` | setting | `true` | channel identities link/merge into the contact owning the phone | turning off creates duplicates |
| `auto_create_deal_from_conversation` | setting | `false` | open a deal per new conversation (needs flag `crm.deal_automation`) | noisy for B2C shops |
| `stale_deal_days` | setting | `14` | staleness threshold; drives the follow-up task | 1–365 |
| `risk_tagging` / `risk_tag_min_score` | setting | `true` / `70` | `risk:high` from shield scores | 0–100 |
| `require_lost_reason` | setting | `false` | moving to a lost stage needs `lost_reason` | — |
| `default_currency` | setting | `BDT` | currency of new deals and LTV | ISO 4217 |
| `max_merge_batch` | setting | `20` | duplicates per merge call | 1–100 |
| `crm.segments` | flag | on | segment endpoints (403 `feature_disabled` when off) | — |
| `crm.deal_automation` | flag | on | stale-deal follow-up tasks, hand-off tasks, conversation deals | — |
| `crm.merge_contacts {primary_id, duplicate_ids}` | action | — | fold duplicates into the primary; emits `crm.contact.merged` | **dangerous, irreversible** |
| `crm.recompute_stats {}` | action | — | rebuild every contact's stats from `crm.order_facts`; announces promotions | safe, repeatable |
| `crm.anonymize_contact {contact_id}` | action | — | data-subject erasure (§10) | **dangerous, irreversible** |
| `crm.ensure_default_pipeline {}` | action | — | provision the default pipeline if none | safe, repeatable |
| `crm.rewrap_pepper {}` | action (global) | — | after a pepper rotation (`OWLETLY_PII_PEPPER=2:<new>,1:<old>`): re-derives `phone_hmac` of every contact still at an older `pepper_version`, all workspaces, in batches of 500; returns `current_version`, `rewrapped`, `remaining`, `kept_old_version` (erased contacts: no phone to derive from) | safe, repeatable; the hourly job does the same |

## 9. Operations (runbook)

| Question | Answer |
|---|---|
| How do I know it is healthy? | `Health()`: `tables` (expects 10), `contacts_port`, `orders_port`; `degraded` when tables are missing. Watch `crm_events_consumed_total{result="error"}` and dead letters for consumers `crm__*`. |
| Usual failure modes | Stats look wrong → run `crm.recompute_stats`. Contact "missing" after a merge → `GET /contacts/{id}` shows `merged_into_id`; the port follows it. Risk tag not applied → `crm__risk_tag` retries until the order is known (check `orders_port` and dead letters). Duplicate contacts for one person (chat-only + phone) → `dedupe_by_phone` on, or merge them. |
| What does the kill switch do here? | `/v1/crm` returns `503 module_killed`; `crm__*` consumers and the `crm.deal_stale_check` job pause and resume from the inbox/queue on release (D-059). The `Contacts` port keeps serving other modules (D-064 open question). |
| How do I replay or repair? | Replay `sales.order.*` via ops outbox replay — order facts converge; timeline keys prevent duplicates. Then `crm.recompute_stats`. |
| Which jobs run? | `crm.deal_stale_check` — one per deal touch, scheduled at the stale time (unique key `crm:stale:<deal>:<unix>`), 5 attempts, 1 min timeout; superseded checks find the deal fresh and re-schedule. `crm.pepper_rewrap` — global, at every worker start and hourly: moves contacts to the current pepper version in batches (a 5-minute budget per run, a follow-up enqueued when more remains), idle when every row carries it; a system write (no `version` bump, no event); metric `crm_pepper_rewrapped_total`, a log line per run that did something. |
| What can wake someone up? | Dead letters on `crm__order_stats` (stats drift, SEV3); any cross-tenant read (SEV1, never expected — RLS forced). |

## 10. Security and privacy

* PII (name, phone, email, addresses, notes, channel profiles) lives only in RLS-forced tenant tables; events, jobs
  and audit rows carry ids and `phone_hmac` only ([security.md §5](../security.md), §6.4).
* **Erasure** (`crm.anonymize_contact`, [security.md §6.5](../security.md)): name → "Erased contact"; phone, email,
  addresses, district, tags, notes, avatar, locale, opt-in and owner cleared; channel identities deleted; activity,
  deal and timeline text blanked; tombstones merged into the contact are erased too. Kept: `phone_hmac` (shield
  network continuity), aggregate stats, risk score, order numbers. Erased contacts are never matched again by
  `phone_hmac`; the same phone later starts a new contact. Emits `crm.contact.archived` (`reason: erasure`) per id so
  shield and closer erase their copies. Idempotent; audited without PII.
* Segment rules are compiled to parameterised SQL only (injection tests in `TestSegmentsCompileAgainstPostgres`).
* Channel profiles are sanitised (lengths, URL scheme, locale/email/phone validation); a malformed profile never
  fails message intake.

## 11. Testing

* Unit (`domain_test.go`, package `crm`): manifest validity (defaults validate against the settings schema), tag /
  email / locale / address normalisation, order-fact merge commutativity, stats and lifecycle, order observation
  parsing, segment rule validation, SQL compiler ≡ Go matcher on random contacts, risk tags, stages, staleness, task
  scopes, PATCH `Optional`, `ActivityInput` absent-vs-null `user_id`, API-key "my tasks", seed data consistency.
* Integration (`*_integration_test.go`, package `crm_test`, `testkit`): contacts CRUD/search/RLS isolation, port
  upserts and identity dedupe, merge and erasure (incl. HMAC non-relinking), order events → stats/lifecycle/timeline,
  shield tagging, conversations/quotes/tenant events, pipelines/deals/kanban/RBAC, activities/tasks/stale-deal job,
  segments against Postgres, seeder richness and idempotency.
* Run: `cd services/core && OWLETLY_TEST_DATABASE_URL='postgres://owletly:owletly@localhost:55432/postgres?sslmode=disable' go test -p 2 ./internal/modules/crm/...`

### Demo data (seeder, tenant "Dhaka Threads Ltd.")

40 contacts (Bangla and English names, 18 districts, 4 companies incl. a vendor, loyal customers, new leads, 5
refusers tagged `risk:high` — one of them a blocked prank buyer), 43 channel identities, 82 imported historical orders
(`order_facts.source = 'import'`), the default pipeline with 12 deals (2 won, 1 lost), 25 activities (overdue,
today and upcoming tasks, meetings, calls) and 3 segments: **Winter buyers**, **Dhaka VIPs**, **Lapsed 90d**.
Coordination keys for other seeders (`seed.go`; the other modules derive them with `platform/seed`'s `demo.go`,
since modules never import each other):

* phone of demo contact `NN` (01–40): `SeedPhone(n)` = `seed.Phone(n)` = `+880` + operator (17, 18, 19, 15, 16, 13
  cycling) + `115000` + `NN` — e.g. 01 → `+8801711500001`, 02 → `+8801811500002`. Contacts 22, 25, 30 have no phone.
* contact id: `uuid.NewSHA1(crm.SeedNamespace, "<tenant_id>:contact:NN")` = `seed.ContactID(tenant, n)`
  (`crm.SeedNamespace` is `seed.CRMNamespace`).
* Messenger PSID `24` + 14 digits (`7310000000 + NN·7919`, `seed.PSID`), Instagram IGSID `17841` + 11 digits
  (`40000000000 + NN·104729`, `seed.IGSID`), WhatsApp `wa_id` = phone digits without `+`.
* Other modules resolve these through `contracts.Contacts.FindByPhone` / `UpsertByPhone` (their seeders run after
  crm in `DependsOn` order).

## 12. Known limitations and open questions

| Limitation / question | Impact | Owner | Tracking |
|---|---|---|---|
| No identity "directory" port: seeded tasks and deals are unassigned (team queue) because demo user ids are random | "My tasks" is empty for demo users unless `include_unassigned=true` | identity / platform | platform request in the crm report |
| ~~`pepper_version` is a constant 1 (config has no pepper version yet)~~ **Resolved 2026-12-23** (beta E10): `OWLETLY_PII_PEPPER` is a versioned ring, crm reads `config.PIIPepperVersion` and rewraps (`pepper.go`) | sales' events and shield's network ledger still label version 1 (reported) | sales / shield | beta E10 report |
| `identity.tenant.created` is consumed but missing from catalog §3.2 (identity publishes it) | doc gap only | identity / architecture | crm report |
| Assessment payload has no `contact_id` in catalog v1; crm accepts it as an optional additive field | faster mapping when shield adds it | shield | crm report |
| ~~Contacts port does not refuse mutations while crm is killed~~ **Resolved 2026-12-01** (D-064, §12.1) | D-064 open question | platform | D-064 |
| Segment member counts are computed live (no materialisation) | fine to ~10⁵ contacts per tenant | crm | — |

### 12.1 Changes from the UI review (2026-12-01)

- **Returns.** crm consumes `sales.return.*` (`crm__return_activity`): a timeline row per state; a refunded return
  subtracts its refund from the contact's lifetime value (`crm.order_refunds`, one row per return id, migration 0003;
  `ltv_minor` = Σ delivered totals − refunds of those orders).
- **Stale order projection** was a sales bug (live transitions of seeded orders were not evented); fixed in sales.
- **Timeline wording.** `contact.created` titles say "Contact created from a Messenger chat" / "at checkout" /
  "Contact added by your team" (the source enum stays in `data`).
- **Optional Contacts capabilities** (not in `contracts.Contacts`; consumers probe by type assertion):
  `SegmentMembers(ctx, tenant, segment, limit) ([]uuid.UUID, error)` (closer segment broadcasts) and
  `InSegment(ctx, tenant, contact, segment) (bool, error)` (play `eligibility.segment_id`). Both honour the
  `crm.segments` flag and the live rules.
- **D-064.** `UpsertByPhone`, `UpsertByChannelIdentity` and `TagContact` refuse with `module_killed` while crm is
  killed (row below resolved); reads keep working.

## 13. Change history

| Date | Change | PR / ADR |
|---|---|---|
| 2026-11-18 | Module implemented: contacts, identities, dedupe/merge/erasure, order-fact stats, timeline, pipelines/deals/kanban, activities/tasks, stale-deal automation, segments, seeder | — |
| 2026-11-19 | Fix: explicit `user_id: null` keeps a task unassigned; erased contacts are never re-linked by `phone_hmac`; module doc and TS client | — |
| 2026-12-01 | UI review: returns on timeline and LTV, segment capabilities on the port, timeline wording, D-064 | §12.1 |
| 2026-12-04 | Port `contracts.ChannelContactErasure` (`EraseChannelContacts`): Owletly connect erases the contacts that came only from a disconnected channel (or a Shopify redact request): every order in the set, source `marketplace`, no identity, deal, activity or notes; erasure is `Anonymize` | [connect.md](connect.md), ADR-0025 |
| 2026-12-23 | Pepper versions (beta E10, ADR-0010 §4): `pepper_version` from `config.PIIPepperVersion`, the rewrap job `crm.pepper_rewrap` and the global action `crm.rewrap_pepper`; `TestPepperRotationRewrapsContacts` | ADR-0010 |

### Merchant-facing erasure (beta E7, 2026-12-23)

`erase.go`: `POST /v1/crm/contacts/{id}/erase` (`crm.contact.manage`) is a shopper's erasure request handled by the
shop: refused with the reason (409 `contact_in_use`, the orders and invoices named) while an order of the contact is
not finished or an invoice is not settled (the invoicing port), otherwise `Anonymize` plus the `crm.contact.archived`
reason=erasure event that closer and shield act on; the shop's reason is audited (`crm.contact.erased`), the person's
details never. `crm.anonymize_contact` stays the operators' unconditional action.
[security.md §6.7](../security.md#67-privacy-requests-as-built-beta-e7-2026-12-23), [runbooks/privacy.md §3](../../runbooks/privacy.md).
