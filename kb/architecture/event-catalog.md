# Owletly — Event catalog

> **Renamed to Owletly (2026-12-03, [ADR-0023](../adr/0023-rebrand-to-owletly.md); internal identifiers 2026-12-04, [ADR-0024](../adr/0024-full-rename-to-owletly.md)).** Event types are named by module id and never changed with the brand; since the full rename the NATS stream is `OWLETLY` and the subject prefix `owletly.` (D-738). The rebrand added the `edu.*` events of owlEDU (§3.16); Owletly connect added the `connect.*` events (§3.17).

> Status: **Living** · Owner: Architecture (conventions) + each module team (its own section) · Created 2026-11-18 · Reconciled with the module manifests 2026-12-01 (Genesis v0.1) and again 2026-12-02 (v0.2 Payments: `payments.*`, `billing.*` and their consumers; v0.3 Tax, revenue & advance fee: `billing.credit_note.issued`, shield's refund clock, advance fee on payments) and 2026-12-03 (v0.4 Bangladesh card contingency: **no new event type**; payload notes in §3.14 and §3.15) and 2026-12-04 (v0.5 Owletly rebrand: **two new event types**, `edu.lesson.completed` and `edu.course.completed`, §3.16) and 2026-12-05 (v0.6 Owletly connect: **18 `connect.*` types**, §3.17; connect's outbound webhooks consume the events they relay) and 2026-12-19 (BUG-1061: notify's **4 `notify.*` types**, §3.18, and the **4 `billing.tokens.*` types** of the action tokens, §3.15, with their consumers; since then `services/core/internal/modules/all/kb_events_test.go` checks the rows, the statuses against the manifests, the counts and the diagram of §3)
> Binding rules: contract §6, [ADR-0005](../adr/0005-transactional-outbox-nats-jetstream.md), D-028, D-047, D-054, D-063.
>
> **As built (2026-12-26): 186 event types are published by 19 modules, 187 consumed patterns** (since 2026-12-05: checkout's consumer of `crm.contact.archived`, which forgets an erased contact's device pseudonyms at once, the review of public beta track D6, 2026-12-26; shield's `shield.calibration.snapshot_computed`, the daily calibration snapshot, which nothing consumes yet, public beta track D6, 2026-12-25; connect's `connect.listing_draft.approved` and pilot's 4 consumed types, the source events of the autopilot's rules, public beta track C4, 2026-12-25 — 6 until its review dropped the rules on `shield.verification.review_requested` and `closer.conversation.handed_off`, pilot.md §7; pos's `pos.session.restated`, the restated figures of a closed session after a late sale, which nothing consumes yet, BUG-1334, 2026-12-25; stock's 2 `stock.transfer.*` types of the branch transfers, which nothing consumes yet, public beta track B6, 2026-12-25; pos's 2 `pos.*` types, which nothing consumes yet, ADR-0029, 2026-12-25; notify's 4 `notify.*` types and its 11 consumed types, ADR-0026, 2026-12-07; the action tokens' 4 `billing.tokens.*` types and billing's 2 metering consumers, ADR-0027, 2026-12-11; `shield.advance_fee.allocated` and its 2 consumers, 2026-12-18, BUG-1009; shield's consumer of `ops.setting.updated`, BUG-1014; this header said 168 and 170 on 2026-12-05, when the §3 totals said 167 and 166; the 2026-12-05 minor fixes added `closer.meta_api_version.expiry_warned`; v0.6 Owletly connect added 18 `connect.*` types, connect's 48 consumed entries and closer's `sales.order.ready_for_dispatch` for the Conversions API; 149 and 121 at 2026-12-04; 147 and 121 at 2026-12-03, unchanged by v0.4; the rebrand's `edu` module added 2 types and no consumer) (`Manifest.Publishes`; `go run ./cmd/owletly modules --json`
> from `services/core` prints every manifest; 123 types and 13 modules at Genesis v0.1, plus 11 `payments.*` and 10 `billing.*` from ADR-0021 and, in v0.3, `billing.credit_note.issued`,
> `shield.advance_fee.refund_due` and `shield.advance_fee.refund_overdue`; in v0.5, 2 `edu.*`). Per D-054 an entry is `implemented` when the producer lists the type in
> `Manifest.Publishes` **and** a test publishes it — from that moment its payload sketch is **binding** for consumers.
> Entries that are published and listed but not yet asserted by any test are marked `implemented†` (payload provisional).
> Entries no manifest lists stay `planned`. The **Consumers** column is the *actual* subscription set (`Manifest.Consumes`
> + `Subscriptions()`); a consumer that was designed but is not built yet is written in *italics* with "planned".

Contents: 1 Envelope and delivery · 2 Conventions · 3 Catalog by module · 4 Consumption matrix · 5 Volume and
what is *not* an event · 6 Evolution and versioning · 7 Adding or changing an event

---

## 1. Envelope and delivery

Every event is the envelope below (`internal/platform/events`, as implemented), written to `platform.outbox` in the
producer's transaction by `Bus.PublishTx` and relayed to NATS JetStream stream `OWLETLY` on subject `owletly.<type>`
(`Nats-Msg-Id` = event id for broker-side de-duplication), or dispatched in-process when `OWLETLY_NATS_URL` is empty.

```json
{
  "id": "0192f3a0-...-uuidv7",
  "type": "sales.order.dispatched",
  "tenant_id": "0192f39e-...",
  "source": "sales",
  "subject": "0192f3a0-...-order-id",
  "occurred_at": "2026-11-18T09:12:44.318Z",
  "version": 1,
  "correlation_id": "req_8f2c...",
  "causation_id": "0192f3a0-...-event-or-request-id",
  "data": { }
}
```

| Field | Rule |
|---|---|
| `id` | UUIDv7, assigned by the bus if empty; the inbox key |
| `type` | `<module>.<entity>.<past_tense_verb>` matching `^[a-z][a-z0-9]*(\.[a-z][a-z0-9_]*){2,}$` (checked by `PublishTx`) |
| `tenant_id` | the tenant; `00000000-0000-0000-0000-000000000000` (stored as NULL in the outbox) for platform-wide events. **Never repeated inside `data`.** |
| `source` | emitting module id (defaults to the first token of `type`) |
| `subject` | the main entity id (the order id for `sales.order.*`); used for tracing and per-entity filtering |
| `version` | **payload schema version** (§6), default 1 |
| `correlation_id` / `causation_id` | `X-Request-Id` of the originating request / id of the event or request that caused this one; filled from `ctx` by `PublishTx` |
| `data` | JSON object; field rules in §2 |

Delivery semantics (ADR-0005): **at-least-once, idempotent consumers, no global ordering.** Each subscription is a
durable consumer `<module>__<handler>`; `platform.inbox(consumer, event_id)` makes handlers idempotent; a handler
failing `MaxAttempts` (default 8) times is dead-lettered (`platform.inbox.status='dead'`) and can be replayed from ops
([`../runbooks/outbox-and-events.md`](../runbooks/outbox-and-events.md)). Subscriptions may use `*` (one token) and `>` (any suffix) patterns,
for example `sales.order.*`.

## 2. Conventions

1. **Naming.** `<module>.<entity>.<past_tense_verb>`; entity and verb in `snake_case`. One accepted exception
   (D-047): order events are `sales.order.<status>` for each status entered (`sales.order.pending_verification`,
   `sales.order.delivered`, …) because contract §7 binds them.
2. **Past tense, facts not commands.** An event states something that happened and is already committed. It never
   asks a consumer to do something; consumers decide their reaction.
3. **Publish inside the business transaction** (`Bus.PublishTx`). Never publish from outside a transaction and
   never publish an event whose state change was rolled back.
4. **Amounts.** Money is `<name>_minor` (integer minor units) plus `currency` (ISO 4217) — never floats, never a
   bare decimal (ADR-0007). Quantities are decimal strings (`"2"`, `"1.5"`). Rates in basis points (`rate_bp`).
5. **No PII.** Payloads carry ids and snapshots needed for the consumer's decision — **not** names, raw phone
   numbers, addresses or free text. Where a consumer needs a network key use `phone_hmac` + `pepper_version`
   (ADR-0010). A consumer that needs the person's details reads them through a port, inside the tenant
   transaction (e.g. `Orders.GetOrder`, `Contacts.GetContact`).
6. **Consumers must be self-sufficient on amounts.** books never reads the `sales`, `stock` or `shield` schemas
   (contract §4 rule 2), so events that books consumes carry every figure books needs to post (overview.md §6.3).
7. **Timestamps** are RFC 3339 UTC; business dates `YYYY-MM-DD` in the tenant time zone (D-023).
8. **Size.** Aim for ≤ 8 KiB, hard limit 64 KiB. No blobs, no base64, no lists that grow with data (cap lists, or
   send an id and let the consumer fetch).
9. **Idempotency keys for effects.** A consumer that creates a record or a posting derives its key from the event,
   for example books `(source_module = "sales", source_ref = "order:<id>:invoice")`; the inbox protects the handler
   but the effect's own unique key is the last line of defence (data-model §3 C17).
10. **Ordering.** Events of one entity are inserted into the outbox in order, but retries and redelivery can reorder
    delivery. Handlers must be **commutative**: check current state, use `occurred_at`/`version` to ignore stale
    events, never assume the previous event was seen.
11. **Status legend.** `planned` (in no manifest) → `implemented` (in `Manifest.Publishes` and a test publishes it, D-054) → `deprecated` (still published, new consumers must not use it). `implemented†` = published but no test asserts it yet; its payload is provisional until one does.
12. **Sandbox.** Events caused by the closer "Try the agent" sandbox carry an additive `sandbox: true`; funnel and attribution consumers (pulse) skip them.

Notation below: *payload* lists the `data` fields (`?` = optional); **ev** = event, **→** = consumers as
`module (handler)`. Handler names are proposals following `<module>__<handler>`.

## 3. Catalog by module

Legend: **Status** — `implemented` (manifest + code + a test, D-054; payload binding) · `implemented†` (manifest + code, no
test asserts it yet; payload provisional) · `planned` (in no manifest). **Payload** lists the `data` fields; `?` = optional;
a trailing `+` marks fields that exist as built in addition to the original design sketch (additive, same `version`).
Handler names are the durable consumer names `<module>__<handler>`.

Producer totals as built (re-derived from the manifests on 2026-12-25): identity 6 · books 10 · **stock 17** (the two `stock.branch.*` of the public beta's track B1 and the two `stock.transfer.*` of track B6 included) · crm 9 · sales 16 · checkout 6 · **payments 11** · **shield 23** (`shield.calibration.snapshot_computed` of the public beta's track D6 the 23rd) · closer 11 ·
live 6 · pulse 4 · try 4 · play 7 · ops 13 · **billing 15** (the 4 `billing.tokens.*` of ADR-0027 included) · **edu 2** · **connect 19** (§3.17, ADR-0025; `connect.webhook_endpoint.disabled` of the open platform is the 18th, `connect.listing_draft.approved` of the autopilot's track C4 the 19th) · **notify 4** (§3.18, ADR-0026) · **pos 3** (§3.19, ADR-0029; `pos.session.restated` since the phase 3b follow-ups) = **186** published types (each row below carries its own status; the split was last counted at v0.2, when 121 of 144 were `implemented` and 23 `implemented†`; 7 more designed types are `planned`
and appear in no manifest), **187** consumed type patterns across 15 modules (`identity`, `payments`, `ops`, `edu` and `pos` consume nothing). connect lists 44 since 0.5.0 (de-duplicated): 7 for the sync engine (`stock.reservation.*`, `stock.move.completed`, `stock.product.updated`, `sales.order.dispatched`, `sales.order.tracking_attached`) and 41 for the outbound webhooks (the event types an owner can subscribe an endpoint to, [open-platform.md](open-platform.md) §3.4), four of them used by both, listed once; closer gained `sales.order.ready_for_dispatch` (Conversions API Purchase); notify consumes 11 (five `connect.*`, four `billing.*` and shield's two refund deadlines, §4); pilot consumes 4, one per rule of the autopilot's runtime (track C4, §4) and billing two more for the action-token meter (`shield.assessment.completed`, `live.session.started`, ADR-0027). The ADR-0021 additions
(2026-12-01) are §3.14 `payments.*` and §3.15 `billing.*`; the consumers they added are books +5, sales +3, checkout +4, pulse +3 and billing +1
(§4).

```mermaid
flowchart LR
    identity --> stock
    identity --> crm
    ops --> stock
    ops --> crm
    ops --> sales
    sales --> books
    sales --> shield
    sales --> stock
    sales --> crm
    sales --> pulse
    sales --> closer
    sales --> live
    sales --> play
    sales --> checkout
    shield --> sales
    shield --> books
    shield --> pulse
    shield --> checkout
    shield --> crm
    books --> sales
    stock --> books
    stock --> sales
    stock --> live
    stock --> pulse
    stock --> closer
    stock --> try
    crm --> sales
    crm --> shield
    crm --> closer
    crm --> live
    crm --> play
    crm --> try
    crm --> checkout
    closer --> crm
    closer --> pulse
    live --> checkout
    checkout --> pulse
    checkout --> try
    play --> closer
    payments --> sales
    payments --> checkout
    payments --> books
    payments --> pulse
    identity --> billing
    stock --> connect
    sales --> connect
    payments --> connect
    closer --> connect
    payments --> shield
    ops --> shield
    identity --> books
    shield --> billing
    live --> billing
    connect --> notify
    billing --> notify
    shield --> notify
    sales --> pilot
    stock --> pilot
    connect --> pilot
```

*Edges are "producer → consumer module" as built (derived from the manifests' `Consumes`; `kb_events_test.go` checks
them). Every edge goes through the outbox; no module reads another module's tables (contract §4 rule 2). `sales` is the
hub: it feeds eleven consumer modules. `identity → books` is a dead subscription (§4: `identity.company.created` has no
producer yet).*

### 3.1 platform and ops (`ops.*`)

The `ops` module (platform tier) emits events for control-plane changes. **No module subscribes to them for correctness**:
the module guard reads kill switches, module enablement and tenant status from the database through a snapshot cache with a
5-second TTL (`tenancy.DefaultTTL`), so a switch takes effect on every replica within seconds without an event
(overview.md §6.4, D-059). The events exist for audit, notifications and `apps/ops`; the exceptions are `ops.tenant.created`
(seeding) and `ops.module.enabled` / `ops.module.disabled` (sales tracks shield enablement, D-081).

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `ops.kill_switch.engaged` | operator engages a kill switch | `module_id, scope ("global"\|"tenant"), tenant_id?, reason, incident_code?, engaged_by, engaged_at` | — (guard cache polls; audit and console banner) | implemented |
| `ops.kill_switch.released` | switch released (the row is deleted, D-064) | `module_id, scope, tenant_id?, released_by, released_at` | — | implemented |
| `ops.setting.updated` | module or ops settings changed | `module_id, tenant_id? (null = global), version, changed_keys[], reset+` — **never values** (may be secrets) | shield (`advance_recheck_settings`: shield's settings with a not-ready cap key changed re-check the open advances, BUG-1014); the settings store invalidates by version | implemented |
| `ops.flag.changed` | feature flag override changed or cleared | `key, tenant_id?, enabled, cleared+` | — | implemented |
| `ops.module.enabled` / `ops.module.disabled` | tenant module enablement changed | `tenant_id, module_id, by` | sales (`track_modules` — peer-module enablement, D-081) | implemented |
| `ops.action.executed` | an ops action ran | `module_id, action_key, scope, tenant_id?, dangerous, actor, outcome ("ok"\|"failed")` | — (audit) | implemented |
| `ops.tenant.created` | tenant provisioned by an operator (once per tenant; if the process died before announcing it, `ops.finish_tenant_creation` publishes it about 15 minutes later, BUG-0133) | `tenant_id, slug, country, currency, timezone, plan` | stock, crm (`provision_tenant`: default warehouse, default pipeline) | implemented |
| `ops.tenant.status_changed` | suspended / reactivated / archived | `tenant_id, from, to, reason` | — (guard reads `tenant_status`); *planned: closer stop replies, checkout invalidate links* | implemented |
| `ops.incident.opened` / `ops.incident.updated` / `ops.incident.resolved` | incident lifecycle (opened by an operator, a kill switch's draft, or a module through `contracts.Incidents`: the autopilot's anomaly stop, public beta C7) | `code, severity, status, module_id?, draft+, dismissed+` | — *planned: notifications integration* | implemented |
| `ops.tenant_data.viewed` | an operator read tenant data through ops | `tenant_id, actor, resource, resource_id?, reason` | — (audit, security.md §2.2, §10) | implemented |

### 3.2 identity (`identity.*`)

Built differently from the first design: sign-up publishes `identity.tenant.created` + `identity.user.created` +
`identity.membership.created` in one transaction; a role change or a disable publishes `identity.membership.updated`.
The designed `identity.membership.changed`, `identity.user.deactivated` (= `identity.membership.updated` with
`disabled: true`) and `identity.company.updated` (company edits are audit rows only) were **not built under those names**.

> **Convention exception closed (flagged 2026-12-01, fixed 2026-12-13, BUG-0422).** `identity.user.created` used to carry
> the member's `email` and `name`, which broke §2 rule 5 (no PII in payloads). It now carries `user_id` only (sign-up and
> invite alike; `TestUserCreatedEventCarriesNoPII`); a consumer that needs the person's details reads them through a port.

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `identity.tenant.created` | a workspace is created by self-service sign-up | `tenant_id, slug, name, country, currency, timezone` | stock, crm (`provision_tenant`), billing (`on_tenant_created`: starts the trial) | implemented |
| `identity.user.created` | user account created (sign-up or invite) | `user_id` (no PII, BUG-0422) | — | implemented |
| `identity.membership.created` | owner membership on sign-up, or invite accepted | `user_id, roles[], branch_ids[]+` (`branch_ids` null = every branch; beta B2, 2026-12-24) | — | implemented |
| `identity.membership.updated` | roles changed, member disabled / re-enabled, or branches re-assigned | `user_id, roles[], disabled, branch_ids[]+` (beta B2) | — (audit) | implemented |
| `identity.api_key.created` / `identity.api_key.revoked` | API key lifecycle | `api_key_id, name, roles[], scopes[]+, kind+, branch_ids[]+` (`kind: "oauth"` on an OAuth grant, `kind: "agent"` on the autopilot's agent principal, beta C2; `branch_ids` the key's branch limit, beta B2) (`revoked`: `api_key_id, reason+` — `reason: "full_access_reissue"` when ops re-issue full-access keys) — **never the key**; `scopes` additive 2026-12-04 ([open-platform.md](open-platform.md) §2) | — (audit) | implemented |
| `identity.company.created` | legal entity added | `company_id, name, country, currency, bin?` | books subscribes (`seed_chart_of_accounts`) — **dead subscription: nothing publishes it yet**; books creates its company lazily and via the `books.provision_chart_of_accounts` action | planned |
| `identity.user.locked_out` | repeated failed logins | `user_id, window_minutes, attempts` | ops alerts | planned |

### 3.3 crm (`crm.*`)

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `crm.contact.created` | new contact | `contact_id, source ("channel"\|"checkout"\|"manual"\|"import"), channel?, phone_hmac?, pepper_version?` | — *planned: closer (link open conversations), play (eligibility)* | implemented |
| `crm.contact.updated` | fields changed | `contact_id, changed_fields[]` | — | implemented |
| `crm.contact.merged` | duplicate contacts merged (tombstones, D-072) | `winner_id, merged_ids[]` | closer, live, play, sales, shield, try (`repoint_contact`) | implemented |
| `crm.contact.archived` | archived / erased (data-subject request) | `contact_id, reason ("archived"\|"erasure")` | closer, play, sales, shield, try (`erase_contact`); checkout (`forget_erased_devices`) | implemented |
| `crm.channel_identity.linked` | a channel identity attached to a contact | `contact_id, channel, external_id` | — | implemented |
| `crm.deal.created` / `crm.deal.stage_changed` / `crm.deal.won` / `crm.deal.lost` | B2B/wholesale pipeline | `deal_id, contact_id, pipeline_id+, stage_id, from_stage?, to_stage?, status+, value_minor, currency` | — *planned: pulse (pipeline value)* | implemented |

### 3.4 stock (`stock.*`)

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `stock.product.created` / `stock.product.archived` | catalog change | `product_id, sku, changed_fields[], parent_id+, type+, active+` | `archived`: try (`revoke_links_on_product_archived`); *planned: closer (invalidate catalog facts), live* | implemented |
| `stock.product.updated` | catalog change (also each variant a template edit is copied to; an edit that changes nothing publishes nothing), a variant added to a template (on the template, `changed_fields: ["variants"]`), a restore (`["archived_at"]`; archiving is `stock.product.archived`) | same payload (`changed_fields[]` lists what changed) | — | implemented |
| `stock.price_rule.changed` | seasonal/event price rule added, edited, removed; a product's price at a branch set or removed (public beta, track B7) | `product_id, rule_id, kind ("season"\|"event"\|"branch_price"), effective_from?, effective_to?, change ("created"\|"updated"\|"deleted"), scope+, category_id+, code+, active_months+, branch_ids+ (the branches a branch-limited event or a branch price applies at)` | — *planned: closer (invalidate quote cache)* | implemented |
| `stock.season.starting` | a seasonal product's season is about to start (daily job, D-097) | `product_id, sku, category_id, season_starts_on, season_ends_on (inclusive), active_months[], days_until, list_price_minor, currency, variant_count, codes[]` | closer (`season_reengage` — broadcast to past buyers) | implemented |
| `stock.reservation.created` | `Inventory.Reserve` succeeded | `reservation_id, ref, lines[{product_id, variant_id?, warehouse_id, qty}], expires_at` | — | implemented |
| `stock.reservation.committed` | reservation became an outgoing move | `reservation_id, ref, move_id, operation_ids+` | — | implemented |
| `stock.reservation.released` | released explicitly (once: a second release is a no-op) | `reservation_id, ref, reason` | live (`sync_lock`) | implemented |
| `stock.reservation.expired` | TTL elapsed | `reservation_id, ref, reason` | live (`sync_lock`), sales (`reservation_expired` — flags orders whose hold lapsed before confirmation) | implemented |
| `stock.move.completed` | a valued stock move was done | `move_id, operation_id+, kind ("receipt"\|"outgoing"\|"return"\|"adjustment"\|"transfer"\|"write_off"), ref, order_id?, branch_id+ (the operation's branch, B1), warehouse_id, lines[{product_id, variant_id?, qty, unit_cost_minor, line_cost_minor}], total_cost_minor, currency, done_at, purchase_order_id+, reservation_id+, direction+` (multi-warehouse commits publish one event with `move_ids[]`, `operation_ids[]`, `warehouse_ids[]`+) | books (`cogs_on_stock_move`, under the branch), pulse (`cogs_from_stock`) | implemented |
| `stock.branch.created` / `stock.branch.updated` | a branch was created (the default branch at provisioning included) or edited, made the default, archived or restored (public beta, track B1) | `branch_id, code, name, is_default, default_warehouse_id, timezone, archived` | — (the console re-reads `/v1/stock/branches`) | implemented |
| `stock.transfer.dispatched` / `stock.transfer.received` | a branch transfer left its source for transit, or its destination counted it in (public beta, track B6; flag `stock.branch_transfers`). The quantities move in ordinary operations, each with its own `stock.move.completed` (dispatch and receipt kind `transfer`; a short count a `write_off`, a long count an `adjustment`, both under the destination branch) | `transfer_id, number, state, source_branch_id, source_warehouse_id, destination_branch_id, destination_warehouse_id, dispatch_operation_id, lines[{product_id, sku, requested_qty, dispatched_qty, received_qty?, discrepancy_qty?}], dispatched_at`; `received` adds `receive_operation_id?, write_off_operation_id?, adjustment_operation_id?, short_qty, surplus_qty, received_at` | — (the console re-reads `/v1/stock/transfers`) | implemented |
| `stock.reorder.triggered` | on-hand fell to the reorder point (a draft PO may follow, D-092) | `product_id, sku+, warehouse_id, on_hand, reserved+, available+, incoming+, reorder_point, suggested_qty, source+, rule_id+, purchase_order_id+` | — | implemented |
| `stock.purchase_order.created` / `stock.purchase_order.received` | purchasing (a reorder PO's `created` goes once its reorder tick has put every line on the draft; a later tick may still top the draft up and announces nothing, so `lines` and `total_minor` are the PO as created — read `contracts.PurchaseOrders` for its current total, BUG-1411) | `po_id, number+, supplier_id, supplier_name+, warehouse_id+, lines[{product_id, sku+, qty, unit_cost_minor, line_cost_minor+}], total_minor, currency, expected_on+, origin+, operation_id+, receipt_id+, received_at+, fully_received+` | `received`: books (`goods_received`); `created`: pilot (`send_reorder_po`, origin `reorder` only) | implemented |

### 3.5 sales (`sales.*`)

Order lifecycle (contract §7): `draft → pending_verification → (voice_confirming | advance_required) →
ready_for_dispatch → dispatched → delivered | refused | returned`, plus `cancelled` from any pre-dispatch state, and
the D-044 transition `voice_confirming → advance_required`. Sales validates every transition in a state machine and
emits one event per status entered (D-047). There is **no** `sales.order.confirmed` event (BUG-0016): the
confirmation milestone is `sales.order.pending_verification`, whose payload carries `confirmed_at`.
Demo-seeded orders (`seeded: true`) keep their history quiet only while the seed walks them; every live transition
of a seeded order afterwards (shield, staff, workers) is evented like any other (fixed 2026-12-01: a seeded order
that shield moved to `advance_required` published nothing, so crm's projection stayed at `pending_verification`).

**Common order payload** (`OrderEvent`, version 1) used by every `sales.order.<status>` event. The sketch below is the
design payload; the as-built payload is a superset (D-086: PII removed, `snapshot` is the full `contracts.OrderSnapshot`):

```json
{
  "order_id": "uuid", "number": "ORD-2026-000123",
  "from_status": "draft", "to_status": "pending_verification", "reason": null,
  "actor": { "type": "customer|user|system|api_key|platform_admin", "id": "uuid-or-null" },
  "contact_id": "uuid", "channel": "messenger",
  "phone_hmac": "hex", "pepper_version": 1,
  "currency": "BDT",
  "subtotal_minor": 200000, "discount_minor": 0, "tax_minor": 30000,
  "delivery_charge_minor": 10000, "total_minor": 240000, "paid_minor": 0,
  "lines": [
    { "line_id": "uuid", "product_id": "uuid", "variant_id": "uuid-or-null", "sku": "PJ-12-M",
      "qty": "2", "unit_price_minor": 100000, "discount_minor": 0,
      "tax_rule_code": "VAT15", "tax_minor": 30000, "line_total_minor": 200000, "price_rule": "eid_2027" }
  ],
  "reservation_ref": "order:0192f3a0-...", "voucher_code_id": null,
  "courier": null, "tracking_id": null,
  "attribution": { "source": "ad|organic|live|referral", "campaign_ref": null, "ad_ref": null },
  "confirmed_at": "2026-11-18T09:10:02Z"
}
```

Additive fields as built (`+`): `status` (= `to_status`), `vat_inclusive`, `payment_method`, `items_total_minor`,
`voucher_discount_minor`, `voucher_applied`, `advance_paid_minor`, `due_minor`, `taxes[]` (per-rule summary), `branch_id` (the
order's branch, `stock.branches`; books posts the order's entries and pulse projects its economics under it; public beta, track B1), `delivery_zone`
(`inside_dhaka` / `outside_dhaka`; outside Bangladesh `shipping` / `pickup`, 2026-12-18, BUG-0490), `shipping_district`, `has_pre_order`, `created_at`, `order_version` / `version`, `seeded`, `forced` (manual force
transition), `snapshot`; per line `name, parent_product_id, unit_cost_minor, order_discount_minor, tax_rate_bp, pre_order,
tracked, warehouse_id` (variants are products: `variant_id` = `product_id` and `parent_product_id` is the template, D-082).
`lines` is capped at 100 entries (larger orders carry `lines_truncated: true`, `snapshot_lines_truncated: true`
and consumers fetch via `Orders.GetOrder`; BUG fixed after payloads exceeded the 64 KiB limit).

| Event | Emitted when | Extra payload | Consumers | Status |
|---|---|---|---|---|
| `sales.order.created` | draft created | — | crm (`order_stats`), pulse (`project_order`), pilot (`confirm_new_draft`) | implemented |
| `sales.order.pending_verification` | customer confirmed; `confirmed_at` set; stock reserved | `confirmed_at` | **shield** (`assess_order` → `contracts.Risk.Assess`), live (`convert_lock` when `reservation_ref` starts `live:`), play (`sync_discount`), closer (`on_order`), crm, pulse | implemented |
| `sales.order.voice_confirming` | shield chose a voice call | — | crm, pulse; *planned: closer (tell the customer a call is coming)* | implemented |
| `sales.order.advance_required` | shield chose advance fee / voice escalated | `advance_fee_minor?` | crm, pulse; the advance link is issued by shield + checkout, not by a closer subscription | implemented |
| `sales.order.ready_for_dispatch` | verification passed or approved | — | shield (`book_parcel`), crm, pulse, pilot (`book_ready_order`) | implemented |
| `sales.order.dispatched` | parcel handed over; stock committed | `courier, tracking_id, dispatched_at` | **books** (`invoice_on_dispatch` → `Invoicing.InvoiceFromOrder`, D-050), closer (`on_order`), crm, pulse | implemented |
| `sales.order.delivered` | courier confirmed delivery | `delivered_at, cod_collected_minor?` (what the courier collected: shield's parcel through `contracts.OrderDelivery`, else total − paid; BUG-1010) | **books** (`cod_collected`: Dr courier receivable / Cr AR), **shield** (`record_outcome`), closer (`on_order`), crm, pulse | implemented |
| `sales.order.refused` | customer refused at the door | `refused_at, refusal_reason?` | **books** (`credit_on_refusal`), **stock** (`return_on_refusal`), **shield** (`record_outcome`), closer, crm, pulse | implemented |
| `sales.order.returned` | parcel came back for another reason | `returned_at, reason` | same consumers as `refused` | implemented |
| `sales.order.cancelled` | cancelled before dispatch | `reason, cancel_reason+, cancelled_by?, advance_paid_minor` | stock (`release_or_rereserve`), books (`advance_on_cancel`), shield (`close_verification`), live (`cancel_lock`), play (`release_on_cancel`), checkout (`revoke_for_cancelled_order`), closer, crm, pulse | implemented |
| `sales.order.amended` | pre-dispatch edit | `order_id, version, changed ("address"\|"lines"\|"discount"\|"delivery"\|"delivery_method"\|"total"\|"recalculated"\|"customer"\|"notes"), total_before_minor, total_after_minor, reason?` | shield (`reassess_amended`: every change but `customer` / `notes`, and any change of the total, BUG-1014), play (`sync_discount`), crm, pulse | implemented |
| `sales.order.tracking_attached` | `Orders.AttachTracking` (not when the same courier and tracking id are attached again) | `courier, tracking_id` | — | implemented |
| `sales.return.requested` / `sales.return.received` / `sales.return.refunded` | customer-return lifecycle (D-089: no delete; reject keeps the trail) | `return_id, number, order_id, order_number, state, origin, reason, restock, currency, refund_minor, contact_id, lines[{order_line_id, product_id, sku, qty, warehouse_id, refund_minor}], occurred_at` | `received`: stock (`restock_return`); `refunded`: books (`credit_on_return`); all: crm (`return_activity`) | implemented |
| `sales.return.rejected` | a requested return was rejected | same payload as above (`reason` is the customer's; the rejection reason is on the return only) | crm (`return_activity`) | implemented |
| `sales.quote.created` / `sales.quote.sent` / `sales.quote.accepted` / `sales.quote.expired` | quote lifecycle | `quote_id, contact_id, total_minor, currency, valid_until` | crm subscribes (`quote_activity` on `sales.quote.*`) — **dead subscription: sales has no quote entity yet** | planned |

### 3.6 books (`books.*`)

Account codes in examples are from the illustrative BD COA (overview.md §6.3). Posting consumers always use
the idempotency key `(source_module, source_ref)` (the inbox protects the handler; the unique key is the last line of defence).

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `books.invoice.issued` | customer invoice posted (gapless number) | `invoice_id, number, order_id?, order_number+, contact_id, currency, subtotal_minor, tax_minor, total_minor, issued_at, issue_date+, due_date+, journal_entry_id` | sales (`attach_invoice`); *planned: closer (send invoice)* | implemented |
| `books.invoice.paid` | invoice fully settled | `invoice_id, number+, order_id+, paid_at, total_minor, currency+` | — *planned: sales* | implemented |
| `books.credit_note.issued` | credit note (refusal, return) | `credit_note_id, number+, invoice_id, order_id?, contact_id+, reason, subtotal_minor+, tax_minor+, total_minor, currency, journal_entry_id` | — | implemented |
| `books.payment.recorded` | `Invoicing.RecordPayment` / manual payment | `payment_id, number+, direction+ ("in"\|"out"), method ("cod_courier"\|"bkash"\|"nagad"\|"bank"\|"cash"\|"card"…), amount_minor, currency, invoice_id?, order_id?, contact_id+, external_ref?, paid_at+, payment_date+, journal_entry_id+, refund_of+, source_module+ ("payments" for online payments, 2026-12-01), source_ref?+ (the posting key, e.g. "advance:<id>" for a wallet advance and "advance:<id>:refund" for its refund; added 2026-12-18, BUG-1009)` | sales (`apply_payment`; outbound refunds do not count as money received, BUG-0121; a wallet advance shield holds and its refunds stay out of `paid_minor`) | implemented |
| `books.journal_entry.posted` | an entry committed | `entry_id, entry_number+, journal+, entry_date, source_module, source_type+, source_ref, source_id+, currency (= **base** currency), transaction_currency+, fx_rate+, total_minor+, reversal_of+, lines[{account_code, account_type, debit_minor, credit_minor}] (capped, `lines_truncated`), totals_by_type+` | — (*pulse does not consume it; net profit comes from the source events*) | implemented |
| `books.journal_entry.reversed` | reversal posted | `entry_id, entry_number+, reversal_entry_id, reversal_entry_number+, reason` | — | implemented |
| `books.posting.rejected` | a posting request failed validation (deterministic failures are dead-lettered at once) | `source_module, source_ref, reason ("unbalanced"\|"period_closed"\|"account_missing"\|"currency_mismatch"…), detail` | — *planned: ops alert (SEV rules: incidents/README.md §3)* | implemented |
| `books.period.closed` / `books.period.reopened` | fiscal period locked / reopened (a lock date inside a period announces `period_id: null`) | `company_id, period_id?, name+, starts_on?, ends_on, by, reason+ (reopened)` | — | implemented |
| `books.fx_rate.updated` | exchange rate stored | `base, quote, rate (decimal string), as_of` | — | implemented |

### 3.7 checkout (`checkout.*`)

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `checkout.link.issued` | signed link created (`Links.IssueOrderLink`) | `jti, purpose ("checkout"\|"live_checkout"\|"advance_fee"\|"order_status", D-113), ref, expires_at` — **never the token**; `contact_id?+, parent_jti?+, channel+, conversation_id?+, live_session_id?+, amount_minor?+, currency?+, lines+`; additive `sandbox: true` on test links from closer's "Try the agent" (every `checkout.link.*` / `checkout.submission.received` of such a link carries it; funnels skip them) | pulse (`funnel_cart`; skips `sandbox`) | implemented |
| `checkout.link.opened` | first open | `jti, opened_at, user_agent_class ("mobile"\|"desktop"), channel+` | pulse (`funnel_cart`) | implemented |
| `checkout.link.completed` | submission accepted / advance paid | `jti, order_id, outcome+ ("order_created"\|"order_updated"\|"advance_paid"), completed_at+, opened_at?+, channel+` | pulse (`funnel_cart`), try (`mark_session_converted`) | implemented |
| `checkout.link.expired` | TTL elapsed unused (the sweep announces each expiry once) | `jti, purpose, ref, opened+, expires_at+, channel+` | — *planned: closer (`closer__follow_up_unopened`)* | implemented |
| `checkout.link.revoked` | revoked by `jti` | `jti, ref+, reason` | — | implemented |
| `checkout.submission.received` | form submitted (before/while creating the order) | `submission_id, link_jti, order_id?, outcome ("order_created"\|"order_updated"\|"rejected"), reject_code?, payment_method?+, submitted_at+, channel+` | — | implemented |

### 3.8 shield (`shield.*`)

Verification states and timers: [`fraud-scoring.md`](fraud-scoring.md) §10–11. Assessments never include raw phone
numbers; the inputs snapshot stays in `shield.assessments`.

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `shield.assessment.completed` | SRS-2 produced an assessment | `assessment_id, order_id, contact_id+, model_version ("srs-2"), score, decision, decision_basis, probability, confidence, reasons[{code, points}], settings_version, settings_hash+, trigger+, advance_fee_minor?+, currency+` | crm (`risk_tag`, D-071), sales (`record_assessment`), billing (`meter_shield_check`: a full check, decision `voice_confirm` or `advance_fee`, costs action tokens where the workspace's Shield tier sells it per order; ADR-0027) | implemented |
| `shield.voice_call.scheduled` | call job enqueued | `verification_id, order_id, attempt, scheduled_for` | — | implemented |
| `shield.voice_call.completed` | provider result received | `verification_id, order_id, attempt, outcome ("confirmed"\|"declined"\|"no_answer"\|"unclear"\|"failed"), duration_s, address_changed+` | — | implemented |
| `shield.verification.review_requested` | needs a human | `verification_id, order_id, reason` | — (no autopilot rule: a review is what shield's own flow could not settle by a call, [modules/pilot.md](modules/pilot.md) §7) | implemented |
| `shield.verification.overridden` | audited manual override | `verification_id, order_id, from_decision, to_decision, actor` (reason stays in audit) | — | implemented |
| `shield.advance_fee.requested` | fee requested | `advance_fee_id, order_id, attempt+, amount_minor, currency, mode ("delivery_charge"\|"percent"\|"prepayment"), expires_at, link_jti, wallet_provider+, rail+ ("payments"\|"wallet"), provider+` — `rail` and `provider` additive 2026-12-02 (the provider is empty until the shopper chooses one) | — | implemented |
| `shield.advance_fee.paid` | the advance was paid: `payments.payment.captured` of the attempt shield created (rail `payments`, since 2026-12-02), or a wallet payment verified server-side (D-057; deprecated rail `wallet`) | `advance_fee_id, order_id, amount_minor, currency, wallet_provider, trx_id, paid_at, unallocated+, rail+, provider+, payment_attempt_id?+` — `rail`, `provider`, `payment_attempt_id` additive 2026-12-02. `unallocated: true` = a late, duplicate or mismatching payment shield **holds to refund** (owed back to the shopper until reinstated, `shield.advance_fee.allocated`) | **books** (`advance_received`: Dr wallet clearing / Cr customer advances — **only for rail `wallet`**; rail `payments` is posted once from `payments.payment.captured`; an `unallocated` one is held on either rail: a customer advance never applied to the order's invoice nor forfeited, BUG-1009), sales (`apply_payment`: skips rail `payments` for the same reason; an `unallocated` one is held on either rail: left out of `paid_minor` / `due_minor`, shown as `held_minor`, BUG-1009), checkout (`complete_advance_link`), pulse (`advance_fees`) | implemented |
| `shield.advance_fee.allocated` | a held advance (late, duplicate, mismatching) was reinstated: the merchant overrode the order to approved and the payment now pays it | `advance_fee_id, order_id, amount_minor (what it still holds, net of refunds), currency, wallet_provider, trx_id, rail, provider, payment_attempt_id? (rail payments), allocated_at, reason` — added 2026-12-18 (BUG-1009) | sales (`release_advance_hold`: the money counts in `paid_minor` again), books (`advance_allocated`: the customer advance settles the order's open invoice) | implemented |
| `shield.advance_fee.expired` | TTL elapsed unpaid | `advance_fee_id, order_id, action ("manual_review"\|"cancel")` | sales (`advance_fee_expired`; cancels only if `action = cancel`), checkout (`revoke_expired_advance_link`) | implemented |
| `shield.advance_fee.refunded` | fee refunded to the payer (to the original payment; this refund's amount), or a refund the merchant made outside Owletly and recorded (`recorded_outside`) | `advance_fee_id, order_id, amount_minor, currency, wallet_provider+, trx_id+, refund_ref, rail+, provider+, payment_attempt_id?+, refunded_total_minor?+, recorded_outside?+` — additive 2026-12-02; `recorded_outside` additive 2026-12-18 (BUG-1021: `POST /v1/shield/advance-payments/{id}/record-refund`; no payments refund exists, books does not book it, the merchant records it in Books) | books (`advance_refunded`: **only rail `wallet`**; rail `payments` is posted from `payments.payment.refunded`), pulse (`advance_fees`) | implemented |
| `shield.advance_fee.refund_due` | money must go back to the shopper by a deadline: a paid advance's order was cancelled, or a late, duplicate or mismatching payment arrived (Bangladeshi rules: due in `advance_refund_due_days`, 72 h for force majeure; [`modules/shield.md`](modules/shield.md) §3.1) | `advance_fee_id, order_id, order_number?+, amount_minor, currency, due_at, reason, automatic (a refund job was scheduled), rail, provider, payment_attempt_id?, failure_code?+, payment_refund_id?+, refund_mode?+` — published again with `automatic: false` and `failure_code` when a refund is refused for good: at once (the automatic refund), or found by shield's refund check (`shield.advance_refund_check`) after payments answered it as pending and its retry failed (`payment_refund_id` names that payments refund); `failure_code: refund_manual_required` when payments handed the refund to the merchant (a pending manual refund, made in the provider's merchant panel and confirmed under Payments), with `refund_mode?+`, the provider's refund mode (`manual`: no refund API, Nagad; `api`: payments lost the provider's answer, so the refund may be made already, BUG-1002; also on the deprecated wallet rail when shield's own bKash refund call lost its answer, never sent again, recorded through record-refund, BUG-1092 / BUG-1108); `order_number`, `failure_code`, `payment_refund_id` additive 2026-12-12 (BUG-0503), `refund_mode` additive 2026-12-19 | notify (`shield_refunds`: tells the owners when not `automatic`, once per advance and deadline, again on a refusal and for each payments refund that failed or waits for the merchant) — *planned: ops* | implemented (added 2026-12-02) |
| `shield.advance_fee.refund_overdue` | `due_at` passed and money is still held | same without `automatic`, `failure_code` and `payment_refund_id`; `due_at` always present | notify (`shield_refunds`: urgent alert to the owners, once per advance and deadline) — *planned: ops, pulse* | implemented (added 2026-12-02) |
| `shield.dispatch_sla.breached` | advance-paid order not dispatched within `dispatch_sla_hours` | `order_id, paid_at, sla_hours` | — *planned: console alert, ops* | implemented |
| `shield.parcel.booked` | courier parcel created | `parcel_id, order_id, courier, tracking_id, consignment_id+, cod_amount_minor, delivery_fee_minor+, currency, source+` | pulse (`courier_costs`) | implemented |
| `shield.parcel.status_changed` | courier status update (also a booking cancelled before pickup: `to_status = "cancelled"`) | `parcel_id, order_id, courier, tracking_id, from_status, to_status, at+` | sales (`parcel_cancelled`: clears the cancelled parcel's tracking id from the order); *planned: closer (customer updates)* | implemented |
| `shield.parcel.delivered` | courier confirmed delivery | `parcel_id, order_id, courier, tracking_id, cod_amount_minor, cod_collected_minor, delivery_fee_minor, currency, delivered_at` | pulse (`courier_costs`) | implemented |
| `shield.parcel.returned` | parcel returned to sender | `parcel_id, order_id, courier, tracking_id+, return_fee_minor, delivery_fee_minor+, currency, returned_at, reason+` | **books** (`return_fee`: return-fee expense, credited to the courier receivable by default, D-103), pulse (`courier_costs`) | implemented |
| `shield.parcel.settled` | one parcel included in a courier payout | `settlement_id, parcel_id, order_id, courier, tracking_id+, currency, cod_amount_minor, delivery_fee_minor, cod_fee_minor, net_minor, settled_at, bank_ref?` — one event per parcel | **books** (`settle_parcel`: Dr bank, Dr delivery expense, Dr COD charge / Cr courier receivable), pulse (`courier_costs`) | implemented |
| `shield.blacklist.reported` | merchant reported a customer | `report_id, order_id?, reason_code, verified+` — **no phone, no hmac** | — | implemented |
| `shield.blacklist.verified` / `shield.blacklist.rejected` / `shield.blacklist.withdrawn` | moderation outcome (`by`: `ops` for trust & safety, the merchant's actor for a withdrawal) | `report_id, status, by` | — | implemented |
| `shield.calibration.snapshot_computed` | a workspace's calibration snapshot of the day was computed (the daily job `shield.calibration_snapshot` or its ops action; fraud-scoring §9; public beta D6, 2026-12-25) | `snapshot_id, day, window_start, window_end, labelled, refused, brier, brier_skill, ece, auc, ready` — aggregates only (the per-model figures stay in the snapshot, `GET /v1/shield/calibration`; the first sketch's `n` is `labelled`, `base_rate` is `refused / labelled`) | — (the console and ops read the snapshot) | implemented |

### 3.9 closer (`closer.*`)

Test conversations from the "Try the agent" sandbox carry `sandbox: true` (additive) and are skipped by pulse's funnel.

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `closer.channel_account.connected` / `closer.channel_account.disconnected` / `closer.channel_account.needs_attention` | Meta page/WABA/IG account state (token expired, webhook disabled); `needs_attention` once per lapse, and an account Meta accepts again is announced `connected` with `detail: "recovered"` (2026-12-12) | `channel_account_id, channel, status, detail` (`detail` of `connected`: `""` by hand, `meta_connect` one-click, `recovered`) | — *planned: ops alerts, console banner* | implemented |
| `closer.conversation.started` | first inbound message of a conversation | `conversation_id, contact_id, channel, source ("organic"\|"ad"\|"live_reply"), ad_id?+, campaign_id?+, sandbox+` | crm (`conversation_activity`), pulse (`funnel_conversation`) | implemented |
| `closer.conversation.attributed` | an ad referral was attached to a conversation (once per ad) | `conversation_id, contact_id, channel, ad_id, campaign_id, source, sandbox` | pulse (`funnel_conversation` — ad attribution) | implemented |
| `closer.conversation.handed_off` | bot hands over to a human | `conversation_id, contact_id, channel+, reason ("low_confidence"\|"customer_request"\|"complaint"\|"policy"), detail+, assigned_user_id?, sandbox+` | crm (`conversation_activity`) (no autopilot rule: the handoff's own message already tells the customer a person will answer, [modules/pilot.md](modules/pilot.md) §7) | implemented |
| `closer.conversation.closed` | conversation ended | `conversation_id, contact_id+, channel+, outcome ("ordered"\|"abandoned"\|"resolved"\|"handed_off"), order_id?, sandbox+` | pulse (`funnel_conversation`) | implemented |
| `closer.quote.sent` | the agent quoted a price | `conversation_id, product_ids[], quoted_minor, currency, rule, sandbox+` | — | implemented |
| `closer.brain.degraded` / `closer.brain.recovered` | owletly-brain/LLM unavailable → deterministic fallback, and back | `reason ("brain_down"), fallback ("deterministic")` — `recovered` carries the reason of the outage it ends; `"llm_error"\|"budget_exhausted"` are designed, not built. Published only when `OWLETLY_BRAIN_URL` is set, once per change | — *planned: ops alert (ai.md §9)* | implemented |
| `closer.meta_api_version.expiry_warned` | the daily job `closer.meta_api_versions` finds a Meta API version in use (the pin, closer / pulse settings, the Meta app's `api_version`) 90, 30 or 7 days before its Graph or Marketing API expiry, or past it — once per version, family, threshold and expiry date (2026-12-05, [meta.md §2](integrations/meta.md)) | platform-wide (no tenant): `version, family ("graph"\|"marketing"), expires_on, announced (Meta's date vs owletly's estimate), days_left, threshold (90\|30\|7\|0), level ("notice"\|"warning"\|"critical"\|"expired"), sentence, newest, sources[]` (setting names and workspace counts, never tenant ids) | — *ops alerting (closer health `meta_api_versions` shows the same)* | implemented† |

### 3.10 live (`live.*`)

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `live.session.started` / `live.session.ended` | merchant starts/ends a live sale | `session_id, channel_account_id, video_id, platform+, title+, started_at+`; on `ended` also `ended_at+, stats{comments, locks, conversions, expired, released+, revenue_minor+, currency+}` | billing (`meter_live_session`, `.started` only: a session after the month's free one costs action tokens; ADR-0027) — *planned: pulse (live ROI)* | implemented |
| `live.lock.created` | stock locked for a viewer | `lock_id, session_id, comment_id, product_id, variant_id?, qty, reservation_ref, expires_at, contact_id+, unit_price_minor+, currency+, link_issued+, link_id+, platform+` | — (the checkout link is issued synchronously through the `Links` port, not by subscription) | implemented |
| `live.lock.converted` | the viewer completed checkout | `lock_id, order_id, session_id+, reservation_ref+, order_total_minor+, currency+, pinned+` | — | implemented |
| `live.lock.expired` | TTL elapsed, stock released | `lock_id, reservation_ref, session_id+, reason+` | checkout (`revoke_link`) | implemented |
| `live.lock.released` | merchant released manually | `lock_id, reservation_ref, by, session_id+, reason+` | checkout (`revoke_link`) | implemented |

### 3.11 pulse (`pulse.*`)

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `pulse.ad_spend.synced` | Meta spend imported | `ad_account_id, from, to, spend_minor, currency, spend_base_minor+, rows+` | — | implemented |
| `pulse.attribution.recorded` | order attributed to a campaign/ad (once per order, BUG-fixed) | `order_id, campaign_id, ad_id?, model ("ref_code"\|"last_touch"), weight, campaign_ref+, ad_ref+` | — | implemented |
| `pulse.profit.recomputed` | daily net-profit rebuild | `date, revenue_minor, cogs_minor, delivery_minor, refusal_loss_minor, ad_spend_minor, fees_minor+, packaging_minor+, net_profit_minor, currency, orders+, delivered+` | — | implemented |
| `pulse.alert.raised` | threshold crossed | `kind ("roas_below_threshold"\|"spend_spike"\|"negative_profit"), campaign_id?, date+, detail` | — *planned: console notification* | implemented |

### 3.12 try (`try.*`)

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `try.asset.published` | 3D/360/AR asset ready | `asset_id, product_id, kind ("glb"\|"usdz"\|"image360"), size_bytes+` | — *planned: closer (send the viewer link)* | implemented |
| `try.asset.failed` | processing failed | `asset_id, product_id, kind+, reason, detail+` | — | implemented |
| `try.share_link.created` | a 3D/AR share link was issued for a contact | `link_id, product_id, contact_id?, channel, expires_at` | — | implemented |
| `try.session.converted` | a viewing session ended in an order (via `checkout.link.completed`) | `session_id, link_id, product_id, contact_id?, order_id, device, ar_launched` | — | implemented |

### 3.13 play (`play.*`)

Voucher **codes are bearer secrets**: events carry `voucher_id` only.

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `play.campaign.started` / `play.campaign.ended` | campaign window | `campaign_id, kind ("spin"\|"scratch"), game_kind+, name+, plays_count?+, awards_count?+, spent_minor?+, currency?+` | — *planned: pulse* | implemented |
| `play.game.played` | a customer played | `play_id, campaign_id, contact_id?, prize_id?, outcome+, voucher_id?+, kind+` | — | implemented |
| `play.voucher.issued` | prize issued | `voucher_id, campaign_id, contact_id, play_id?+, prize_id?+, type+, value_minor?, percent_bp?, gift_product_id?+, min_order_minor, currency+, expires_at` | closer (`deliver_voucher` — the code is delivered in chat through the `Vouchers` port) | implemented |
| `play.voucher.redeemed` | applied to an order | `voucher_id, order_id, discount_minor, currency, campaign_id+, contact_id+` | — *planned: pulse (promotion cost)* | implemented |
| `play.voucher.released` | a redeemed voucher was freed because its order was cancelled | `voucher_id, order_id, campaign_id+` | — | implemented |
| `play.voucher.expired` | expiry job | `voucher_id, campaign_id+` | — | implemented |

### 3.14 payments (`payments.*`) — Flow B of [ADR-0021](../adr/0021-payment-providers.md)

Payloads are `contracts.PaymentEvent` / `DisputeEvent` / `SettlementEvent` / `ProviderEvent` (`internal/contracts/payments.go`):
ids, purpose, reference, provider, mode, status and amounts — **never PII, never card data**. **Convention exception (§2 rule 4):** every
amount in a `payments.*` payload is a `money.Amount` object `{"minor": 125000, "currency": "BDT"}` (as the `contracts.Payments` port returns it), not a
`<name>_minor` plus `currency` pair; `billing.*` payloads keep the pair. Consumers decode with `money.Amount`; tracked as a convention follow-up (report 2026-12-02). An attempt reaches `captured`
only from a verified provider webhook or a server-side pull (D-057), never from the shopper's redirect. Subject = attempt
id (dispute: attempt id; settlement: settlement id; provider: provider name). Consumers key idempotency on the attempt /
refund / dispute / settlement id (sales `payments:<attempt>` dedupe keys, books `(payments, attempt:<id>:captured |
refund:<id> | dispute:<id>:<step> | settlement:<id>)`).

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `payments.payment.created` | a hosted payment session was opened | `attempt_id, number, purpose ("order_prepayment"\|"advance_fee"), ref_type ("sales.order"…), ref_id, provider ("bkash"\|"nagad"\|"stripe"\|"sslcommerz"), mode ("simulator"\|"test"\|"live"), status, amount, amount_captured, amount_refunded, application_fee, fee?, net?, settlement?, failure_code?` | — | implemented |
| `payments.payment.captured` | money captured (pulled from the provider) | same; `fee?, net?` once the provider reports them; `settlement? {gross, fee, net, exchange_rate}` for a foreign-currency capture; `late_capture?` when captured after Owletly closed the attempt | sales (`apply_online_payment`: prepaid / advance row on the order), checkout (`online_payment`: confirm the pay-first order already paid), books (`online_payments`: Dr provider clearing / Cr customer advances; **the only posting of an advance fee shield collected through payments**), **shield** (`advance_payment_result`: purpose `advance_fee`, attempts shield created: pays the advance), pulse (`online_payment_fees`) | implemented |
| `payments.payment.failed` / `.expired` / `.cancelled` | the attempt closed without money (`cancelled` also covers a void) | same + `failure_code?` | checkout (`online_payment`: release the stock hold, offer a retry / cash on delivery), **shield** (`advance_payment_result`: closes only that attempt; the shopper can try again) | implemented |
| `payments.payment.refunded` | a refund succeeded (Owletly's or one made in the provider's dashboard) | same + `refund {id, attempt_id, amount, status, reason, created_at}`; amounts cumulative | sales (`apply_online_payment`: refund row, `paid_minor` down), books (`online_payments`: pay the open credit note, else Dr customer advances / Cr clearing), **shield** (`advance_payment_result`: cumulative refunded amounts, so a redelivery never counts twice), pulse (`online_payment_fees`) | implemented |
| `payments.dispute.opened` / `payments.dispute.closed` | a chargeback was opened / decided (verified events only) | `dispute_id, attempt_id, purpose, ref_type, ref_id, provider, status, outcome ("" \| "won" \| "lost" \| "closed"), reason?, amount` | books (`online_payments`: Dr disputes held / Cr clearing; won → back to clearing; lost → paid back from the hold), sales (`apply_online_payment`, closed + lost: refund row), pulse (`online_payment_fees`, closed + lost) | implemented |
| `payments.settlement.recorded` | a provider payout was recorded | `settlement_id, provider, provider_settlement_id, status, gross, fees, net, arrival_date?, lines` | books (`online_payments`: Dr bank + Dr payment gateway fees / Cr clearing) | implemented |
| `payments.provider.connected` / `.disconnected` | a rail starts / stops being able to take charges for the tenant | `provider, mode, status, external_account_id? (Stripe acct_…, not a secret), reason?` | — | implemented |

**v0.4 (2026-12-03), Bangladesh card contingency: no new event type, no payload shape change.** `provider` can now be `"sslcommerz"` (SSLCommerz on the merchant's own store; offered to Bangladeshi workspaces only while the dormant flag `payments.bd_card_contingency` is on, [`modules/payments.md`](modules/payments.md) §14), with `mode` `simulator`, `test` or `live` as for every provider.
What the existing events mean for it: `payments.payment.captured` is published only after payments queried SSLCommerz by `tran_id` and its Order Validation API (an IPN or a browser return is a hint, D-057), and its `fee` is SSLCommerz's own (amount minus `store_amount`), which books posts **at capture** (Dr 6310 / Cr 1155, setting `capture_fee_providers`) and pulse reads as the real gateway fee;
`payments.payment.refunded` is published **only once SSLCommerz reports the refund done** (the refund is `pending` until the reconcile job's status query says `refunded`, so shield's advance keeps its refund claim until then); SSLCommerz has no dispute or settlement API, so `payments.dispute.*` and `payments.settlement.recorded` are never published for it (the merchant handles chargebacks and payouts in its SSLCommerz panel, books reconciles `1155` against the bank).
`application_fee` is **always zero** since 2026-12-03 (D-587: Owletly takes no cut of buyer payments; the field stays for compatibility). `payments.provider.connected` / `.disconnected` stay Stripe-account events: connecting an SSLCommerz store or a wallet's credentials publishes nothing.

### 3.15 billing (`billing.*`) — Flow A of [ADR-0021](../adr/0021-payment-providers.md)

Platform billing (the merchant pays Owletly). No PII: notifications store owner user ids. Payload types `SubscriptionEvent`,
`InvoiceEvent`, `PaymentFailedEvent` and (v0.3) `CreditNoteEvent` in `internal/modules/billing/events.go`, and (ADR-0027, 2026-12-11) `TokenBucketEvent` and `TokenBalanceEvent` of the action tokens in `tokens_grants.go` ([modules/billing.md](modules/billing.md) §3.14 and §7). Money fields here are
`amount_minor` + `currency` (ADR-0007); `payments.*` events instead carry `money.Amount` objects (`{minor, currency}`, §3.14). Status as of 2026-12-02:
`billing.subscription.updated` and `billing.invoice.voided` are published (plan changes, cancel / resume, trial extension, grace, voiding a superseded or
forgiven invoice) but **no test asserts them yet**, so they are `implemented†` and their payload is provisional (D-054). *2026-12-13 (BUG-0478):* both
payloads are now asserted (billing `bd_integration_test.go`: cancel / resume, trial extended, ops set plan and ops void; `contingency_integration_test.go`:
`reason: "superseded_by_card"`), so both are `implemented`.

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `billing.subscription.started` | trial created; a paid plan starts | `subscription_id, plan, previous_plan, pending_plan, status, previous_status, rail ("bkash"\|"stripe"), collection ("owletly_managed"\|"provider_managed"), currency, amount_minor, interval, current_period_end, trial_end, cancel_at_period_end, past_due_since, reason` | — | implemented |
| `billing.subscription.updated` | plan scheduled / changed, renewal, trial extended, cancel scheduled / resumed, grace, dunning cleared, Stripe mirror | same | — | implemented (asserted 2026-12-13, BUG-0478) |
| `billing.subscription.past_due` | an invoice is overdue / a card renewal failed | same | notify (`billing_reminders`: email and SMS to the owners, once a day per subscription) — *planned: ops notification* | implemented |
| `billing.subscription.suspended` | grace ended (flag `billing.suspend_on_nonpayment`); the tenant enters `tenant_suspended` | same (`reason: nonpayment`) | notify (`billing_reminders`: email and SMS to the owners) | implemented |
| `billing.subscription.reactivated` | a payment / ops lifted a billing suspension | same | — | implemented |
| `billing.subscription.cancelled` | the paid plan ended | same | — | implemented |
| `billing.invoice.issued` / `.paid` | platform invoice lifecycle | `invoice_id, subscription_id, number, kind, plan, rail, status, currency, amount_minor, period_start, period_end, due_at, paid_at?, reason?`; tax, additive 2026-12-02: `net_minor, tax_minor, tax_status ("legacy"\|"computed"\|"not_registered"\|"unconfigured"\|"provider")?, tax_regime? ("BD_VAT"\|"AU_GST"…), tax_code?, tax_rate_bps?, vat_withheld_minor?` (`net_minor + tax_minor = amount_minor`; the amount stays the total the customer is invoiced) | notify (`billing_reminders`, `.issued` only: the invoice email to the owners for an open invoice not mirrored from Stripe) | implemented |
| `billing.invoice.voided` | an open invoice was voided (superseded by a plan change, forgiven by ops, or its checkout expired) | same | — | implemented (asserted 2026-12-13, BUG-0478) |
| `billing.payment.failed` | a provider attempt failed / mismatched, or a Stripe invoice failed | `invoice_id, subscription_id, rail, provider ("bkash"\|"nagad"\|"stripe"), failure_code, currency, amount_minor` | notify (`billing_reminders`: email to the owners) | implemented |
| `billing.credit_note.issued` | a refund was recorded against a paid invoice (action `billing.record_refund`; the refund itself is made on the provider) | `credit_note_id, invoice_id, number ("OWL-BD-CN-2026-000001"; credit notes issued before the v0.5 rebrand read `OWL-BD-CN-…`), invoice_number, rail, currency, amount_minor, tax_minor, off_platform` | — *planned: ops notification* | implemented (added 2026-12-02; asserted by billing `tax_integration_test.go`) |
| `billing.tokens.granted` | a bucket of action tokens was created: the free start, a plan period's tokens, a token pack paid for, an operator's or the alpha grant (ADR-0027) | `TokenBucketEvent{bucket_id, source ("free_start"\|"plan"\|"pack"\|"grant"), product?, tier?, pack?, grant_kind?, tokens, expires_at, reason?}` — counts and ids only; subject = the bucket | — | implemented (added 2026-12-11; asserted by billing `tokens_integration_test.go`) |
| `billing.tokens.expired` | a bucket reached `expires_at` with tokens left (job `billing.tokens_expire`; the breakage leaves the liability) | same, `tokens` = the tokens that expired, `reason: "expired"` | — | implemented (added 2026-12-11; asserted by billing `tokens_integration_test.go`) |
| `billing.tokens.low` / `.empty` | the workspace's balance fell under its low mark (`max(tokens.low_percent` of the allowance, `tokens.low_floor_tokens)`) / to zero, after a charge or at the hourly `billing.tokens_low_check`; with the owner notice `tokens_low` / `tokens_empty`, once per level and newest bucket | `TokenBalanceEvent{mode ("shadow"\|"enforce"), available, low_at, allowance}`; subject = the workspace | — | implemented (added 2026-12-11; asserted by billing `tokens_integration_test.go`) |

billing consumes `identity.tenant.created` (starts the trial) and, for the action-token meter (ADR-0027, §4), `shield.assessment.completed` (`meter_shield_check`) and `live.session.started` (`meter_live_session`). Owletly's own revenue is never booked in a tenant's books; it is reported by `contracts.Billing.Revenue` and `TaxSummary` (ops `/billing/revenue`, `/billing/tax-summary`: per settlement account and holder entity, net of VAT / GST), not by events.

**v0.4 (2026-12-03), Bangladesh card contingency: no new event type.** A Bangladeshi workspace that pays Owletly's subscription by card (dormant flag `billing.bd_card_contingency`, [`modules/billing.md`](modules/billing.md) §3.10) is published exactly like an international one: `billing.subscription.*` carry `rail: "stripe"`, `collection: "provider_managed"` and `currency: "USD"` (a Bangladeshi workspace is otherwise only ever `bkash` and `owletly_managed`),
`billing.invoice.issued` / `.paid` carry an invoice mirrored from Stripe (`OWL-INT-<year>-…` since the v0.5 rebrand, `OWL-INT-<year>-…` before it; `tax_regime: "AU_GST"`, `tax_code: "GST_EXPORT"`), and adopting the card voids the workspace's open BDT invoices with `billing.invoice.voided` (`reason: "superseded_by_card"`). The `billing.subscription.cancelled` that ends a card subscription is the same transition in which the workspace returns to its own rail, so its payload already carries `rail: "bkash"`, `collection: "owletly_managed"` and `currency: "BDT"` (free plan; `previous_plan` and `previous_status` show what ended).
**Not events** (audit rows and owner notices, queryable in ops audit): `billing.card_contingency.checkout`, `.adopted` and `.ended`, `billing.invoice.action_required` (a renewal waiting for 3-D Secure, BUG-0567, with the dunning kind `action_required` and the notice `payment_action_required`), `ops.flag.refused` (the counsel gate refused to switch the contingency on in live mode), `payments.refund.manual_required`, `.manual_confirmed` and `.manual_cancelled`, `payments.provider.account_refused` and `.account_replaced` (a Stripe connected account that is not the merchant's own was refused and replaced, D-587).

### 3.16 edu (`edu.*`) — owlEDU, the merchant academy ([ADR-0023](../adr/0023-rebrand-to-owletly.md))

Both events are published **inside the transaction that completed the lesson** (one per person and lesson, one per person and course), so a repeated or racing completion
never publishes twice (the row is locked; D-678). They carry the learner's `user_id` and no name, email or phone; the tenant is on the envelope. Payload types `LessonCompletedEvent` and
`CourseCompletedEvent` in `internal/modules/edu/events.go` ([modules/edu.md](modules/edu.md) §2). A learner's own progress is deliberately **not** an audit row (D-677); these events are its trace.
**No module consumes them yet.** They exist for a future owner-level learning view and for ops metrics.

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `edu.lesson.completed` | a person completes a lesson, by the Complete action or by passing its quiz; once per person and lesson | `user_id, lesson_id, lesson_slug, course_id, course_slug, product, minutes, quiz_passed, completed_at` | — | implemented (asserted by `edu_integration_test.go` and the e2e scenario `TestOwlEDU`) |
| `edu.course.completed` | the last published lesson of a course is completed; once per person and course (lessons added later do not undo it) | `user_id, course_id, course_slug, product, lessons, completed_at` | — | implemented |

### 3.17 connect (`connect.*`) — Owletly connect, Apps & channels ([ADR-0025](../adr/0025-owletly-connect-commerce-platforms.md))

Payload types are in `internal/contracts/connect.go`. **No event carries a token, a secret or buyer PII** (contact
details of channel buyers reach sales through `Orders.ImportOrder`, never through events). `connect.order.imported` is
published only when the import created the sales order (a re-import is silent). Module doc: [modules/connect.md](modules/connect.md) §6.
notify alerts the owners on five of them (`notify__connect_alerts`, `notify__privacy_confirmations`, §4; 2026-12-07); they
also exist for the open platform's outbound webhooks (ADR-0025 §6), the console and autopilot rules.

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `connect.connection.connected` / `.disconnected` / `.paused` / `.resumed` / `.errored` | a connection is created, disconnected (credentials deleted), paused or resumed (owner, ops kill switch), or put in error (reconnect needed, too many failures) | `ConnectionEvent{connection_id, platform, mode, status, display_name, reason?, occurred_at}` | notify (`connect_alerts`, `.errored` only: email and SMS to the owners to reconnect) | implemented |
| `connect.order.imported` | a channel order became a sales order | `OrderImportedEvent{connection_id, platform, order_id, order_number, external_order_id, external_number?, total_minor, currency, platform_collected, fulfilled_by_channel, oversold[]?}` | — | implemented |
| `connect.listing.linked` / `.paused` / `.resumed` | a channel variant was linked to an Owletly product (sku, barcode, manual, published, created); a listing was paused (oversell, owner, push failure) or resumed | `ListingEvent{link_id, connection_id, platform, product_id?, external_listing_id, external_variant_id, reason?}` | — | implemented |
| `connect.listing.push_failed` | the channel refused a stock push for good (or again and again): that listing alone is paused, an alert opened | `ListingEvent` (reason `push_failed` \| `push`) | — | implemented (run 2) |
| `connect.listing_draft.approved` | a person approved an AI listing draft (`POST /v1/connect/listing-drafts/{id}/approve`; superseding the listing's earlier approved draft) | `ListingDraftEvent{draft_id, connection_id, platform, product_id, language}` — ids and the language only, never the draft's text | pilot (`publish_approved_draft`) | implemented (2026-12-25, public beta track C4) |
| `connect.oversell.detected` | an imported order could not be reserved: the product is paused on every channel | `OversellEvent{alert_id, product_id, connection_id?, order_id?, source ("import"), links_paused, detail}` | notify (`connect_alerts`: urgent email and SMS to the owners) | implemented |
| `connect.sync.failed` | a sync run failed (not throttling) | `SyncFailedEvent{connection_id, platform, kind, error_code, consecutive_failures}` | notify (`connect_alerts`: email and SMS to the owners from `sync_failure_alert_after` failures, once a day per connection) | implemented |
| `connect.payout.recorded` | a final (paid) payout version was posted to books | `PayoutRecordedEvent{connection_id, platform, external_payout_id, currency, gross_minor, fees_minor, shipping_minor, refunds_minor, net_minor, journal_entry_id}` | — | implemented |
| `connect.payout.reversed` | a posted payout changed (amounts) or stopped being final (failed): its posting was reversed | `PayoutRecordedEvent` (`journal_entry_id` = the reversal) | — | implemented (run 2) |
| `connect.privacy.completed` | a privacy request was acted on (customer / shop redact, disconnect erasure) or its export downloaded | `PrivacyEvent{request_id, connection_id, platform, kind, orders_redacted, contacts_erased, contacts_kept}` — ids and counts only | notify (`privacy_confirmations`: the owners' confirmation email) | implemented (run 2) |
| `connect.sourcing.order_updated` | a supplier (dropship) order was drafted, confirmed, placed, shipped, cancelled or failed | `SourcingOrderEvent{sourcing_order_id, connection_id, platform, order_id, status, external_order_id?, carrier?, tracking_number?}` | — | implemented (run 2) |
| `connect.order.ready_to_ship` | a channel-fulfilled order was packed and set ready to ship on the channel's logistics | `ReadyToShipEvent{connection_id, platform, order_id, external_order_id, carrier?, tracking_number?, label_ref?}` | — | implemented (run 2) |
| `connect.webhook_endpoint.disabled` | an outbound webhook endpoint was disabled after sustained failure (or by ops): the owner notice | `WebhookEndpointDisabledEvent{endpoint_id, reason ("failures" \| "ops"), consecutive_failures, failing_since?}` — never the URL ([open-platform.md](open-platform.md) §3.3) | notify (`connect_alerts`: the owner notice by email) (outbound webhooks: subscribable) | implemented (2026-12-04) |

### 3.18 notify (`notify.*`) — Owletly's own email, SMS and in-app feedback ([ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md))

notify (platform tier, 2026-12-07) is the one module that sends email or SMS for Owletly and takes the in-app feedback
([modules/notify.md](modules/notify.md) §2). Each event is published in the transaction that records the change
(`service.go` for the failed message, `feedback.go` for a report, `triage_service.go` for the triage and the escalation).
Payloads carry ids and codes, never an address, a phone number or a report's text. The envelope's tenant is the
workspace; a platform message (an operator's invitation) or an operator's report from ops has none, and an escalation
never does (a cluster spans workspaces). **No module consumes them yet**; they exist for ops metrics and alerting.
notify itself consumes eleven types of connect, billing and shield (§4).

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `notify.message.failed` | a message failed for good: a permanent refusal, or the last of `max_attempts` (8) temporary failures | `message_id, channel ("email"\|"sms"), template, category, attempts, reason` (the transport's last error, at most 200 characters) | — | implemented (asserted by notify `notify_integration_test.go`) |
| `notify.feedback.submitted` | a signed-in person sent a report with the "Send feedback" button (A-19) | `feedback_id, kind ("bug"\|"idea"\|"question"\|"praise"\|"other"), severity ("low"\|"normal"\|"high"\|"blocker"), app ("console"\|"ops"\|"checkout"\|"api")` | — | implemented† |
| `notify.feedback.triaged` | the automatic triage sorted a report (D-1127: area, team, cluster, duplicate) | `feedback_id, kind, severity, area, team, duplicate, cluster_id?` | — | implemented† |
| `notify.feedback.escalated` | a cluster reached high or blocker and went to the on-call (once per cluster and severity) | `cluster_id, severity, team, area, reports` — a platform event, no tenant | — | implemented† |

### 3.19 pos (`pos.*`) — owlERP POS, the counter ([ADR-0029](../adr/0029-branches-branch-scoped-roles-and-pos.md))

pos (suite, public beta track B3, 2026-12-25) publishes each event **inside the transaction that records the fact**: a
sale and its event commit together, so a till that sends the same `client_id` again (a retry, an offline replay) gets
the first sale back and publishes nothing. Payloads carry ids, amounts and methods, **never the customer's name or
phone** (the contact id only; the customer is the order's). Payload types `saleRecordedEvent`, `sessionClosedEvent` and `sessionRestatedEvent`
in `internal/modules/pos` ([modules/pos.md](modules/pos.md) §7). What a counter sale causes downstream (books' invoice,
COGS and payment allocation, stock's moves, pulse's profit) travels on the order's own `sales.order.*`, stock's and
books' events. **No module consumes them yet**: they exist for the manager's oversell alerts of the POS app (B4) and for ops metrics.

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `pos.sale.recorded` | a counter sale was recorded at a register (its order created, paid and delivered) | `sale_id, number, register_id, session_id, branch_id, order_id, order_number, contact_id?, currency, total_minor, tax_minor, change_minor, payments[{method, amount_minor}], oversold, oversold_product_ids[], late, cashier_id?, sold_at` (`late`: synced after its session closed, the session's cash restated; B4) | — | implemented (asserted by `pos_integration_test.go`, `app_integration_test.go`) |
| `pos.session.closed` | a cashier's session was counted and closed (the variance posted to books) | `session_id, register_id, branch_id, currency, opening_float_minor, expected_cash_minor, counted_cash_minor, variance_minor, sales_count, sales_total_minor, refunds_minor, oversold_sales, variance_entry_id?, opened_at, closed_at, closed_by?` | — | implemented (asserted by `pos_integration_test.go`) |
| `pos.session.restated` | a late sale (an offline sale synced after its session closed) restated the closed session's figures, superseding those `pos.session.closed` carried (BUG-1334; once per late sale that took cash) | `session_id, register_id, branch_id, currency, sale_id, sale_number, late_cash_minor, expected_cash_minor, counted_cash_minor, variance_minor, late_entry_id?, restated_at` | — | implemented (asserted by `app_integration_test.go` `TestOfflineSaleReplay`) |

## 4. Consumption matrix

Who reacts to what (the inverse of §3), **as built**: every row is a `Subscription{Name, Types, Handler}` declared by the
consuming module's `Subscriptions()` and listed in its `Manifest.Consumes`; the durable consumer is `<module>__<handler>`.
The first column is the consumer module. Handlers are idempotent (inbox + the effect's own unique key) and commutative.

| Consumer | Event(s) | Handler (`<module>__…`) | Effect |
|---|---|---|---|
| connect | `stock.reservation.created`, `stock.reservation.released`, `stock.reservation.expired`, `stock.move.completed` | `stock_changed` | mark the product's linked listings dirty (never channel-held ones) and queue the debounced inventory push |
| connect | `stock.product.updated` | `product_updated` | re-publish the product on connections whose catalog Owletly leads (30 s debounce) |
| connect | `sales.order.dispatched`, `sales.order.tracking_attached` | `order_shipped` | push carrier + tracking to the channel order (skipped for channel-fulfilled orders) |
| connect | `sales.order.ready_for_dispatch` | `auto_sourcing` | 2026-12-07 (P2m, NEW-32): draft, confirm and place the supplier orders of trusted suppliers on the merchant's own AliExpress account (flag `connect.sourcing_auto_order`; Owletly never pays a supplier) |
| shield | `sales.order.pending_verification` | `assess_order` | build inputs, score (SRS-2), emit `shield.assessment.completed`, transition the order |
| shield | `sales.order.amended` | `reassess_amended` | re-assess when amount or address changed |
| shield | `sales.order.ready_for_dispatch` | `book_parcel` | create the courier parcel (job, idempotent per order); an order imported from a channel only when the merchant switched automatic courier booking on for its connection (2026-12-07, P2j, `contracts.ConnectPolicies`) |
| shield | `sales.order.delivered`, `sales.order.refused`, `sales.order.returned` | `record_outcome` | write the merchant-local outcome and, for orders taken on Owletly's own surfaces only (2026-12-07, P2v: never a platform channel's order), the network outcome (`phone_hmac`, contributor) |
| shield | `sales.order.cancelled` | `close_verification` | abort the open verification (and any pending advance fee) when the order is cancelled |
| shield | `crm.contact.merged`, `crm.contact.archived` | `repoint_contact`, `erase_contact` | keep local history consistent; erasure (security.md §6.5) |
| shield | `payments.payment.captured`, `.failed`, `.expired`, `.cancelled`, `.refunded` (purpose `advance_fee` or `order_prepayment`, only attempts shield created) | `advance_payment_result` | captured → advance paid, order `ready_for_dispatch`, other open attempts cancelled (unallocated when the advance had closed or the amount mismatches); failed / expired / cancelled → close that attempt only; refunded → refunded, cumulative — added 2026-12-02 (ADR-0021 step 4) |
| books | `sales.order.dispatched` | `invoice_on_dispatch` | `Invoicing.InvoiceFromOrder`; applies customer advance if any |
| books | `sales.order.delivered` | `cod_collected` | Dr courier receivable / Cr AR |
| books | `sales.order.refused`, `sales.order.returned` | `credit_on_refusal` | credit note / reversal of the invoice |
| books | `sales.order.cancelled` | `advance_on_cancel` | closes the order's books state; a paid advance is refunded or forfeited by policy (D-051) |
| books | `sales.return.refunded` | `credit_on_return` | customer-return credit note, revenue and VAT reversal |
| books | `stock.move.completed` | `cogs_on_stock_move` | COGS and inventory valuation |
| books | `stock.purchase_order.received` | `goods_received` | Dr Inventory / Cr GRNI (+ draft vendor bill, D-104) |
| books | `shield.advance_fee.paid`, `shield.advance_fee.refunded` | `advance_received`, `advance_refunded` | customer advance liability — **deprecated wallet-kind advances only** (rail `wallet` or no rail); an advance collected through payments (`rail: "payments"` or a `payment_attempt_id`) is skipped here and posted once from `payments.payment.captured` / `.refunded` (decision 2026-12-02, BUG-0518). An `unallocated` paid advance is **held** on either rail (`books.payment_holds`, `payments.held_for_refund`): never applied to the order's invoice, un-applied if it already was, never forfeited (BUG-1009) |
| books | `shield.advance_fee.allocated` | `advance_allocated` | releases a held advance: it settles the order's open invoice like any customer advance — added 2026-12-18 (BUG-1009) |
| books | `shield.parcel.returned`, `shield.parcel.settled` | `return_fee`, `settle_parcel` | return-fee expense; payout net of fees |
| books | `identity.company.created` | `seed_chart_of_accounts` | COA from the country pack (ADR-0019) — **never fires: no producer yet** |
| books | `payments.payment.captured`, `.refunded`, `payments.dispute.opened`, `.closed`, `payments.settlement.recorded` | `online_payments` | provider clearing (1150 bKash / 1156 card processor) vs customer advances; refunds, chargeback hold (1157), payouts with gateway fees (6310) — added 2026-12-01 (ADR-0021 §9) |
| stock | `sales.order.refused`, `sales.order.returned` | `return_on_refusal` | return move (or write-off when damaged) |
| stock | `sales.order.cancelled` | `release_or_rereserve` | belt-and-braces for reservations (primary path is the `Inventory` port) |
| stock | `sales.return.received` | `restock_return` | restock the returned lines |
| stock, crm | `identity.tenant.created`, `ops.tenant.created` | `provision_tenant` | default warehouse (stock) / default pipeline (crm) |
| sales | `books.invoice.issued` | `attach_invoice` | invoice id and number on the order |
| sales | `books.payment.recorded`, `shield.advance_fee.paid` | `apply_payment` | `paid_minor` (a `books.payment.recorded` with `source_module: "payments"` is books' echo of an online payment and is skipped — sales records it from `payments.*`; a `shield.advance_fee.paid` of rail `payments` is skipped too: recorded once from `payments.payment.captured`). An `unallocated` advance is **held** (`sales.payment_holds`, keyed by its payments attempt or, on the wallet rail, the advance): its capture, refunds and lost chargebacks stay out of `paid_minor` / `due_minor` and show as `held_minor` / `Totals.Held` (BUG-1009) |
| sales | `shield.advance_fee.allocated` | `release_advance_hold` | releases the hold (final): the reinstated advance counts in `paid_minor` — added 2026-12-18 (BUG-1009) |
| sales | `payments.payment.captured`, `payments.payment.refunded`, `payments.dispute.closed` (lost) | `apply_online_payment` | online money on the order (`order_payments` rows `payments:<attempt>` / `payments:refund:<id>` / `payments:dispute:<id>`), `paid_minor`, `payment_method` — added 2026-12-01 (ADR-0021) |
| sales | `shield.advance_fee.expired` | `advance_fee_expired` | cancel only when `action = cancel` (D-046, D-083) |
| sales | `shield.parcel.status_changed` (`to_status = cancelled`) | `parcel_cancelled` | clears `courier` / `tracking_id` when they are the cancelled parcel's (the order stays `dispatched` awaiting re-booking under `dispatch_on = booking`) — added 2026-12-01 |
| sales | `shield.assessment.completed` | `record_assessment` | latest risk score and decision on the order (stale or duplicate assessments ignored) |
| sales | `stock.reservation.expired` | `reservation_expired` | flag orders whose hold lapsed |
| sales | `crm.contact.merged`, `crm.contact.archived` | `repoint_contact`, `erase_contact` | re-point / erase customer data |
| sales | `ops.module.enabled`, `ops.module.disabled` | `track_modules` | peer-module enablement copy (D-081) |
| crm | `sales.order.*` | `order_stats` | fold into `crm.order_facts`, recompute stats (D-068) |
| crm | `sales.return.*` | `return_activity` | timeline row per return state; `sales.return.refunded` subtracts the refund from the contact's lifetime value (`crm.order_refunds`, once per return) — added 2026-12-01 |
| crm | `shield.assessment.completed` | `risk_tag` | `risk:high` tag (D-071) |
| crm | `closer.conversation.started`, `closer.conversation.handed_off` | `conversation_activity` | timeline |
| crm | `sales.quote.*` | `quote_activity` | timeline — **never fires: no producer yet** |
| live | `sales.order.pending_verification` | `convert_lock` | lock → converted |
| live | `sales.order.cancelled` | `cancel_lock` | release the lock |
| live | `stock.reservation.expired`, `stock.reservation.released` | `sync_lock` | lock state follows the reservation |
| live, play, try, closer | `crm.contact.merged` | `repoint_contact` | re-point contact ids (try, closer, live, play) |
| play, try, closer | `crm.contact.archived` | `erase_contact` | erasure |
| checkout | `live.lock.expired`, `live.lock.released` | `revoke_link` | invalidate the signed link by `jti` |
| checkout | `sales.order.cancelled` | `revoke_for_cancelled_order` | revoke actionable links (the order-status link stays) |
| checkout | `shield.advance_fee.paid` | `complete_advance_link` | mark the advance-fee link completed |
| checkout | `shield.advance_fee.expired` | `revoke_expired_advance_link` | revoke the stale link |
| checkout | `crm.contact.archived` (reason `erasure`) | `forget_erased_devices` | blank the device pseudonym (beta D6) on the consents of the contact's orders at once, so no re-assessment hands it to shield again — added 2026-12-26 |
| checkout | `payments.payment.captured`, `.failed`, `.expired`, `.cancelled` (purpose `order_prepayment`, orders checkout created pay-first) | `online_payment` | captured → record the payment on the order, pin the stock hold and confirm the draft (`pending_verification`, already paid); closed → release the hold, offer a retry or cash on delivery — added 2026-12-01 (ADR-0021) |
| closer | `sales.order.pending_verification`, `.dispatched`, `.delivered`, `.cancelled`, `.refused`, `.returned` | `on_order` | outbound customer messages through the channel port (rate-limited, 24-hour window rules; skips `seeded` orders) |
| closer | `stock.season.starting` | `season_reengage` | re-engagement broadcast to past buyers |
| closer | `play.voucher.issued` | `deliver_voucher` | deliver the code in chat |
| play | `sales.order.cancelled` | `release_on_cancel` | release the voucher |
| play | `sales.order.pending_verification`, `sales.order.amended` | `sync_discount` | keep the redeemed discount in step with the order |
| try | `stock.product.archived` | `revoke_links_on_product_archived` | revoke share links |
| try | `checkout.link.completed` | `mark_session_converted` | emit `try.session.converted` |
| pulse | `sales.order.*` (all eleven built statuses) | `project_order` | order projection, attribution, profit inputs |
| pulse | `closer.conversation.started`, `.attributed`, `.closed` | `funnel_conversation` | funnel and ad attribution (skips `sandbox`) |
| pulse | `checkout.link.issued`, `.opened`, `.completed` | `funnel_cart` | cart funnel |
| pulse | `shield.parcel.booked`, `.delivered`, `.returned`, `.settled` | `courier_costs` | delivery, COD fee and return costs |
| pulse | `shield.advance_fee.paid`, `shield.advance_fee.refunded` | `advance_fees` | prepaid advances in order economics; a refund counts `refunded_total_minor` when present (partial refunds add up, never lowered by a late event; 2026-12-18) |
| pulse | `stock.move.completed` | `cogs_from_stock` | COGS |
| pulse | `payments.payment.captured`, `.refunded`, `payments.dispute.closed` (lost) | `online_payment_fees` | the provider's real fee replaces the `gateway_fee_bps` estimate (`gateway_fee_minor`, net profit) — added 2026-12-01 |
| billing | `identity.tenant.created` | `on_tenant_created` | start the workspace's trial (a 14-day trial on the trial plan; idempotent: one subscription per tenant; ADR-0021 Flow A) |
| billing | `shield.assessment.completed` | `meter_shield_check` | action tokens (ADR-0027): a full check (decision `voice_confirm` or `advance_fee`, never a seeded order) is charged once per order when the workspace's Shield tier sells it per order |
| billing | `live.session.started` | `meter_live_session` | action tokens: a live session is charged once, after the month's free one |
| notify | `connect.oversell.detected`, `connect.sync.failed`, `connect.connection.errored`, `connect.webhook_endpoint.disabled` | `connect_alerts` | email (and SMS, but not for a disabled webhook endpoint) to the workspace's owners, category alerts: an oversell (urgent, once per alert), a sync failing `sync_failure_alert_after` times (once a day per connection), a connection to reconnect, a webhook endpoint switched off |
| notify | `connect.privacy.completed` | `privacy_confirmations` | the owners' email that a privacy request was acted on (category privacy; once per request and kind) |
| notify | `billing.invoice.issued`, `billing.subscription.past_due`, `billing.subscription.suspended`, `billing.payment.failed` | `billing_reminders` | Owletly's own billing messages to the owners, category billing: an open invoice not mirrored from Stripe (email), the first overdue day and the suspension (email and SMS), a failed payment (email) |
| notify | `shield.advance_fee.refund_due` (not `automatic`, or with a `failure_code`), `shield.advance_fee.refund_overdue` | `shield_refunds` | email and SMS to the workspace's owners (category alerts; overdue is urgent): a refund to make by hand before its deadline, or a deadline passed with the money still held — once per advance and deadline, again on a refusal and per payments refund that failed or waits for the merchant — added 2026-12-12 (BUG-0503) |
| pilot | `sales.order.created` | `confirm_new_draft` | the autopilot's rule (track C4, [modules/pilot.md](modules/pilot.md) §7): a new draft order (not seeded, not a counter sale, not a channel import, still a draft through `Orders.GetOrder`) → a proposal of `sales.order.confirm`, weighed at the order's total in the order's branch as sales holds them (`Orders.GetOrder`, never the event's `total_minor` and `branch_id`; task C9); the owner policy decides; nothing at all while the policy is off or `pilot.enabled` is off |
| pilot | `sales.order.ready_for_dispatch` | `book_ready_order` | → a proposal of `shield.courier.book` when shield's own `shield.auto_dispatch` is off, the merchant ships the order and it has no parcel yet, weighed as sales holds the order (its total and branch) (a channel order too: sales imports it straight into `ready_for_dispatch`, so pilot does not read `connect.order.imported`) |
| pilot | `stock.purchase_order.created` (origin `reorder`) | `send_reorder_po` | → a proposal of `stock.purchase_order.send` in the branch of the PO's warehouse, read with its origin and state from stock (`contracts.PurchaseOrders`, never the event's copy); money out of an amount the proposal does not know: never `act`, a person approves it |
| pilot | `connect.listing_draft.approved` | `publish_approved_draft` | → a proposal of `connect.listing_draft.publish` |
| ops / platform | *(none)* | — | the guard reads kill switches, module enablement and tenant status from the database through a 5-second snapshot cache; `ops.*` events are for audit and notifications |

**Kill switches and in-process ports (D-064, implemented 2026-12-01).** A provider module whose kill switch is
engaged (globally or for the tenant) refuses the *mutating* methods of the ports it provides with 503
`module_killed` (`module.Deps.RefuseIfKilled`; reads keep working; play's `Vouchers` stays open by design). A
consumer or job whose handler fails with `module_killed` is **paused, not failing**: the relay retries it with
backoff past `MaxAttempts` and never dead-letters it for that error; the job queue re-runs it after
`jobs.KilledRetryDelay` (1 min) without spending an attempt. Deliveries resume on their own after the release.

**Dead subscriptions** (a handler exists, no producer does): `books__seed_chart_of_accounts` on
`identity.company.created`, and `crm__quote_activity` on `sales.quote.*`. They are harmless (they never fire) and are listed
here so nobody assumes the paths work; each becomes live when its producer ships (§3.2, §3.5).

## 5. Volume and what is *not* an event

The outbox is durable and transactional, so every event costs a write in the producing transaction, a relay
round trip and a row that is retained for 7 days (data-model §6). Therefore:

* **High-volume facts are not published per item.** `closer.messages` (PRD v2 target burst 300 msg/s) and
  `live.comments` are persisted in their own tables; consumers that need them read through the owning module's
  port or aggregate. What is published are lifecycle events (`closer.conversation.*`, `live.lock.*`,
  `live.session.ended` with counters).
* **Audit entries are not events** (`platform.audit_log`, written in the same transaction by `Audit.Record`).
  Events that duplicate an audit fact (`ops.action.executed`) exist only to trigger reactions.
* **Metrics are not events.** Counters and histograms go to Prometheus.
* **Commands are not events.** "Please book a parcel" is a job (`platform.jobs`) or a port call, not an event.
* **Provider webhooks are inputs, not events.** They are verified, persisted and translated into events by the
  owning module after verification.

## 6. Evolution and versioning

1. **Additive changes** (new optional field, new enum value consumers must already tolerate) stay on the same
   `version`. Consumers ignore unknown fields and unknown enum values (treat as "other").
2. **Breaking changes** (rename, remove, change meaning or type) require `version: 2` of the payload. The producer
   publishes **both** versions for at least one release (the type is the same; consumers branch on `version`),
   announces it in the changelog, then drops v1. Do not reuse a field name with a new meaning.
3. **Renaming an event type** = publish the new type, keep the old one `deprecated` for a release, then remove.
4. **Removing an event** requires proof that no consumer lists it (`Manifest.Consumes` search) and a changelog entry.
5. **Replays** re-deliver the original event unchanged (original `id`, `version`); consumers must tolerate old
   versions for the JetStream retention window (7 days by default, `StreamMaxAge`) and for anything in the
   dead-letter table.
6. **Contract alignment.** One contract example differs from this catalog and is tracked as a follow-up to the
   contract owner: §6 names `sales.order.confirmed`, which is not an event (BUG-0016); the `platform/events`
   package comment repeats that example and should be updated by Platform.
7. **Reconciliation of 2026-12-01 (Genesis v0.1).** The catalog was written before the code; it was re-derived from
   the 13 manifests and the module sources. What drifted:
   * **Renamed / reshaped in code:** `identity.membership.changed` → `identity.membership.created` and
     `identity.membership.updated`; `identity.user.deactivated` → `identity.membership.updated` with `disabled: true`;
     `identity.company.updated` is an audit row, not an event; `identity.tenant.created` is new (self-service sign-up,
     distinct from the operator-driven `ops.tenant.created`).
   * **Built but missing from the first catalog (added):** `closer.conversation.attributed`, `sales.return.requested`,
     `sales.return.received`, `sales.return.refunded`, `sales.return.rejected`, `shield.parcel.delivered`,
     `stock.season.starting`, `play.voucher.released`, `try.share_link.created`, `try.session.converted`,
     `identity.tenant.created`, `identity.membership.created`, `identity.membership.updated`.
   * **Designed, not built (stay `planned`):** `identity.company.created` (books subscribes — dead subscription),
     `identity.user.locked_out`, `sales.quote.*` (crm subscribes — dead subscription), `shield.calibration.snapshot_computed` (built 2026-12-25, public beta D6).
   * **Consumers corrected:** `books.journal_entry.posted` has no consumer (pulse reads source events, not the ledger);
     `books.invoice.issued` is consumed by sales only; `ops.*` events have no subscriber (the guard polls a 5 s snapshot);
     `shield.advance_fee.paid` is also consumed by checkout and pulse; `shield.advance_fee.expired` by checkout and sales;
     `live.lock.*` reaches checkout only; closer reacts to six order statuses, `stock.season.starting` and
     `play.voucher.issued` — not to advance-fee, parcel, `try` or `checkout` events (planned).
   * **Convention exception found:** `identity.user.created` carries `email` and `name` (§2 rule 5). Fix pending in identity.
     *2026-12-13 (BUG-0422):* fixed, the payload is `user_id` only.
   * **Untested publishers (`implemented†`):** 21 types — all six `identity.*`, `books.period.*`, `stock.product.updated`,
     `stock.reservation.released`, `sales.order.tracking_attached`, `sales.return.rejected`, `shield.voice_call.scheduled`,
     the three `shield.blacklist.*` moderation outcomes, `closer.brain.*` and `closer.channel_account.*`. Each needs one test
     that publishes it and asserts the payload before the payload becomes binding (D-054).
     *2026-12-12 (BUG-0424):* 20 of the 21 now have that test (`published_events_integration_test.go` in identity, books,
     stock, sales, shield and closer) and are `implemented`; `identity.user.created` stayed `implemented†` until its
     payload dropped `email` and `name` (BUG-0422, fixed 2026-12-13: `user_id` only, asserted by
     `TestUserCreatedEventCarriesNoPII`), so all 21 are now `implemented`.

8. **Reconciliation of 2026-12-02 (v0.2 Payments, ADR-0021).** Re-derived from the 15 manifests: +21 published types (§3.14, §3.15), +16
   consumed patterns (§4: books 5, sales 3, checkout 4, pulse 3, billing 1). `payments.*` and `billing.*` are the first events that (a) are produced
   from provider webhooks only after signature verification or a server-side pull (§5 last bullet, D-057) and (b) are consumed by modules that are not
   declared dependencies of the producer (sales, checkout, books and pulse reach `payments` through events and the lazily resolved
   `contracts.Payments` port). Asserted by a test: all 11 `payments.*` types and 8 of the 10 `billing.*` types; the two that are not are marked
   `implemented†` (`billing.subscription.updated`, `billing.invoice.voided`). Deviation recorded in §3.14: `money.Amount` objects instead of
   `_minor` pairs. Untested publishers are now 23 (the 21 above plus these two).

## 7. Adding or changing an event

1. Choose the name by §2 and check it against `events.ValidType`.
2. Add a row (or edit a row) in the producing module's section, status `planned`, with payload, consumers.
3. Implement: add the type to `Manifest.Publishes`, publish with `Bus.PublishTx` inside the transaction, and write a
   test that publishes it and asserts the payload (this flips the entry to `implemented`, D-054).
4. For every consumer, add the `Subscription` and list the type in its `Manifest.Consumes`; handlers must be
   idempotent and commutative (§2.9–2.10) and tested with a duplicate and an out-of-order delivery.
5. Update §4, the module doc (`modules/<id>.md` §7) and the changelog. Breaking change? Follow §6.
6. Update the counts: the "As built" header and the §3 producer totals, and the §3 diagram when a module starts to
   consume from a new producer. `services/core/internal/modules/all/kb_events_test.go` (`make test`, since 2026-12-19,
   BUG-1061) fails when a type in a manifest's `Publishes` has no row or two, when a row of a published type says
   `planned` (or of an unpublished one does not), when a count differs from the manifests, or when a diagram edge is
   missing or has no consumer behind it. It does not read the Consumers column or §4 yet: keep them by hand.
