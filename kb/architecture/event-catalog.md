# Sola — Event catalog

> Status: **Living** · Owner: Architecture (conventions) + each module team (its own section) · Created 2026-11-18
> Binding rules: contract §6, [ADR-0005](../adr/0005-transactional-outbox-nats-jetstream.md), D-028, D-047, D-054.
>
> **Every event is `planned` today.** The platform (outbox, relay, inbox, dead letters) is implemented; no module
> publishes yet. Per D-054 an entry becomes `implemented` only when the producer lists the type in
> `Manifest.Publishes` **and** has a test that publishes it; from that moment its payload sketch is **binding**
> for consumers. Until then, payloads here are the architecture's proposal and the producing team may refine
> them in the same PR that implements them (and must update this file in that PR).

Contents: 1 Envelope and delivery · 2 Conventions · 3 Catalog by module · 4 Consumption matrix · 5 Volume and
what is *not* an event · 6 Evolution and versioning · 7 Adding or changing an event

---

## 1. Envelope and delivery

Every event is the envelope below (`internal/platform/events`, as implemented), written to `platform.outbox` in the
producer's transaction by `Bus.PublishTx` and relayed to NATS JetStream stream `SOLA` on subject `sola.<type>`
(`Nats-Msg-Id` = event id for broker-side de-duplication), or dispatched in-process when `SOLA_NATS_URL` is empty.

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
11. **Status legend.** `planned` → `implemented` (D-054) → `deprecated` (still published, new consumers must not use it).

Notation below: *payload* lists the `data` fields (`?` = optional); **ev** = event, **→** = consumers as
`module (handler)`. Handler names are proposals following `<module>__<handler>`.

## 3. Catalog by module

### 3.1 platform and ops (`ops.*`)

The `ops` module (platform tier) emits events for control-plane changes. Module guards and workers consume them to
refresh caches and pause or resume work (overview.md §6.4).

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `ops.kill_switch.engaged` | operator engages a kill switch | `module_id, scope ("global"\|"tenant"), tenant_id?, reason, incident_code?, engaged_by, engaged_at` | every API replica (guard cache), workers (pause consumers/jobs/Starters of the module) | planned |
| `ops.kill_switch.released` | switch released | `module_id, scope, tenant_id?, released_by, released_at` | same (resume; backlog drains, inbox dedupes) | planned |
| `ops.setting.updated` | module settings changed | `module_id, tenant_id? (null = global), version, changed_keys[]` — **never values** (may be secrets) | modules caching settings (invalidate) | planned |
| `ops.flag.changed` | feature flag override changed | `key, tenant_id?, enabled` | flag cache | planned |
| `ops.module.enabled` / `ops.module.disabled` | tenant module enablement changed | `tenant_id, module_id, by` | guard cache, console navigation | planned |
| `ops.action.executed` | an ops action ran | `module_id, action_key, scope, tenant_id?, dangerous, actor, outcome ("ok"\|"failed")` | audit/security monitoring | planned |
| `ops.tenant.created` | tenant provisioned | `tenant_id, slug, country, currency, timezone, plan` | identity (default company, owner invite), stock (default warehouse), sales (number series), crm (default pipeline) — seeding handlers | planned |
| `ops.tenant.status_changed` | suspended / reactivated / archived | `tenant_id, from, to, reason` | guard cache, closer (stop automated replies), checkout (invalidate links) | planned |
| `ops.incident.opened` / `ops.incident.updated` / `ops.incident.resolved` | incident lifecycle | `code, severity, status, module_id?` | notifications (planned integrations) | planned |
| `ops.tenant_data.viewed` | an operator read tenant data through ops | `tenant_id, actor, resource, resource_id?, reason` | audit (security.md §2.2, §10) | planned |

### 3.2 identity (`identity.*`)

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `identity.user.created` | user account created | `user_id, tenant_id? (via membership), invited_by?` | — (audit) | planned |
| `identity.user.deactivated` | user disabled | `user_id, by` | sessions revoked by identity itself; audit | planned |
| `identity.user.locked_out` | repeated failed logins | `user_id, window_minutes, attempts` | ops alerts | planned |
| `identity.membership.changed` | roles granted/changed/revoked | `user_id, roles_before[], roles_after[], by` | audit; console (nav refresh) | planned |
| `identity.api_key.created` / `identity.api_key.revoked` | API key lifecycle | `key_id, prefix, roles[], created_by` | audit | planned |
| `identity.company.created` / `identity.company.updated` | legal entity added/changed | `company_id, name, country, currency, bin?` | books (`books__seed_chart_of_accounts` — COA from the country pack on `created`) | planned |

### 3.3 crm (`crm.*`)

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `crm.contact.created` | new contact | `contact_id, source ("channel"\|"checkout"\|"manual"\|"import"), channel?, phone_hmac?, pepper_version?` | closer (link open conversations), play (eligibility) | planned |
| `crm.contact.updated` | fields changed | `contact_id, changed_fields[]` | closer (profile cache) | planned |
| `crm.contact.merged` | duplicate contacts merged | `winner_id, merged_ids[]` | sales, closer, shield, play, live (`<module>__repoint_contact` — re-point contact ids) | planned |
| `crm.contact.archived` | archived / erased (data-subject request) | `contact_id, reason ("archived"\|"erasure")` | shield (drop local rows), closer (erase messages when `erasure`) | planned |
| `crm.channel_identity.linked` | a channel identity attached to a contact | `contact_id, channel, external_id` | closer | planned |
| `crm.deal.created` / `crm.deal.stage_changed` / `crm.deal.won` / `crm.deal.lost` | B2B/wholesale pipeline | `deal_id, contact_id, stage_id?, from_stage?, to_stage?, value_minor, currency` | pulse (pipeline value), console notifications | planned |

### 3.4 stock (`stock.*`)

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `stock.product.created` / `stock.product.updated` / `stock.product.archived` | catalog change | `product_id, sku, changed_fields[]` | closer (invalidate catalog facts, re-embed job is stock's own), live (mapping validity), try | planned |
| `stock.price_rule.changed` | seasonal/event price rule added, edited, removed | `product_id, rule_id, kind ("season"\|"event"), effective_from?, effective_to?, change ("created"\|"updated"\|"deleted")` | closer (invalidate quote cache) | planned |
| `stock.reservation.created` | `Inventory.Reserve` succeeded | `reservation_id, ref, lines[{product_id, variant_id?, warehouse_id, qty}], expires_at` | — | planned |
| `stock.reservation.committed` | reservation became an outgoing move | `reservation_id, ref, move_id` | — | planned |
| `stock.reservation.released` / `stock.reservation.expired` | released explicitly / TTL elapsed | `reservation_id, ref, reason` | live (`live__sync_lock` for refs `live:<comment_id>`), sales (flag orders whose reservation expired before confirmation) | planned |
| `stock.move.completed` | a valued stock move was done | `move_id, kind ("receipt"\|"outgoing"\|"return"\|"adjustment"\|"transfer"\|"write_off"), ref, order_id?, warehouse_id, lines[{product_id, variant_id?, qty, unit_cost_minor, line_cost_minor}], total_cost_minor, currency, done_at` | books (`books__cogs_on_stock_move`: outgoing → Dr COGS / Cr Inventory; return → reverse; write_off → Dr write-off / Cr Inventory), pulse (COGS) | planned |
| `stock.reorder.triggered` | on-hand fell to the reorder point | `product_id, warehouse_id, on_hand, reorder_point, suggested_qty` | console notification | planned |
| `stock.purchase_order.created` / `stock.purchase_order.received` | purchasing | `po_id, supplier_id, lines[{product_id, qty, unit_cost_minor}], total_minor, currency` | books (`stock.purchase_order.received` → goods-received posting; books team decides GRNI treatment) | planned |

### 3.5 sales (`sales.*`)

Order lifecycle (contract §7): `draft → pending_verification → (voice_confirming | advance_required) →
ready_for_dispatch → dispatched → delivered | refused | returned`, plus `cancelled` from any pre-dispatch state, and
the D-044 transition `voice_confirming → advance_required`. Sales validates every transition in a state machine and
emits one event per status entered (D-047). There is **no** `sales.order.confirmed` event (BUG-0016): the
confirmation milestone is `sales.order.pending_verification`, whose payload carries `confirmed_at`.

**Common order payload** (`OrderEvent`, version 1) used by every `sales.order.<status>` event:

```json
{
  "order_id": "uuid", "number": "ORD-2026-000123",
  "from_status": "draft", "to_status": "pending_verification", "reason": null,
  "actor": { "type": "customer|user|system", "id": "uuid-or-null" },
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

`lines` is capped at 100 entries (larger orders carry `lines_truncated: true` and consumers fetch via `Orders.GetOrder`).

| Event | Emitted when | Extra payload | Consumers | Status |
|---|---|---|---|---|
| `sales.order.created` | draft created | — | checkout, live (analytics), pulse (funnel) | planned |
| `sales.order.pending_verification` | customer confirmed; `confirmed_at` set; stock reserved | `confirmed_at` | **shield** (`shield__assess_order` → `contracts.Risk.Assess`), live (`live__convert_lock` when `reservation_ref` starts `live:`), pulse (`pulse__attribute_order`), closer (`closer__notify_received`) | planned |
| `sales.order.voice_confirming` | shield chose a voice call | — | closer (tell the customer a call is coming) | planned |
| `sales.order.advance_required` | shield chose advance fee / voice escalated | `advance_fee_minor?` | closer (`closer__send_advance_link`) | planned |
| `sales.order.ready_for_dispatch` | verification passed or approved | — | shield (`shield__book_parcel`), console (dispatch queue) | planned |
| `sales.order.dispatched` | parcel handed over; stock committed | `courier, tracking_id, dispatched_at` | **books** (`books__invoice_on_dispatch` → `Invoicing.InvoiceFromOrder`, v0.1 default recognition point, D-050), closer (`closer__send_tracking`), pulse | planned |
| `sales.order.delivered` | courier confirmed delivery | `delivered_at, cod_collected_minor?` | **books** (`books__cod_collected`: Dr courier receivable / Cr AR), **shield** (`shield__record_outcome`: network + local outcome `delivered`), pulse, crm (last purchase), play (voucher eligibility), closer (thanks) | planned |
| `sales.order.refused` | customer refused at the door | `refused_at, refusal_reason?` | **books** (`books__credit_on_refusal`: credit note = reversal of the invoice), **stock** (`stock__return_on_refusal`: return move), **shield** (`shield__record_outcome`: `refused`), pulse | planned |
| `sales.order.returned` | parcel came back for another reason (undeliverable, wrong address) | `returned_at, reason` | same consumers as `refused`; shield records outcome `returned` | planned |
| `sales.order.cancelled` | cancelled before dispatch | `reason, cancelled_by, advance_paid_minor` | stock (release reservation if still held), books (advance refund/forfeit policy), shield (close verification), live (release lock), closer, pulse | planned |
| `sales.order.amended` | pre-dispatch edit | `order_id, version, changed ("address"\|"lines"\|"discount"\|"delivery"), total_before_minor, total_after_minor` | shield (re-assess when amount or address changed), stock (re-reserve) | planned |
| `sales.order.tracking_attached` | `Orders.AttachTracking` | `courier, tracking_id` | closer, console | planned |
| `sales.quote.created` / `sales.quote.sent` / `sales.quote.accepted` / `sales.quote.expired` | quote lifecycle | `quote_id, contact_id, total_minor, currency, valid_until` | crm (activity), closer | planned |

### 3.6 books (`books.*`)

Account codes in examples are from the illustrative BD COA (overview.md §6.3). Posting consumers always use
the idempotency key `(source_module, source_ref)`.

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `books.invoice.issued` | invoice created (gapless number) | `invoice_id, number, order_id?, contact_id, currency, subtotal_minor, tax_minor, total_minor, issued_at, journal_entry_id` | sales (`sales__attach_invoice`: sets invoice id/number), closer (send invoice), pulse | planned |
| `books.invoice.paid` | invoice fully settled | `invoice_id, paid_at, total_minor` | sales | planned |
| `books.credit_note.issued` | credit note (refusal, return) | `credit_note_id, invoice_id, order_id?, reason, total_minor, currency, journal_entry_id` | sales (refund state), pulse | planned |
| `books.payment.recorded` | `Invoicing.RecordPayment` | `payment_id, method ("cod_courier"\|"bkash"\|"nagad"\|"bank"\|"cash"), amount_minor, currency, invoice_id?, order_id?, external_ref?` | sales (`paid_minor`), pulse | planned |
| `books.journal_entry.posted` | an entry committed | `entry_id, entry_date, source_module, source_ref, currency, lines[{account_code, account_type, debit_minor, credit_minor}]` (lines capped; large entries send totals) | pulse (`pulse__profit_from_ledger`: revenue/COGS/expense by account type), ops (ledger monitoring) | planned |
| `books.journal_entry.reversed` | reversal posted | `entry_id, reversal_entry_id, reason` | pulse | planned |
| `books.posting.rejected` | a posting request failed validation | `source_module, source_ref, reason ("unbalanced"\|"period_closed"\|"account_missing"\|"currency_mismatch"), detail` | ops alert (SEV rules: incidents/README.md §3) | planned |
| `books.period.closed` / `books.period.reopened` | fiscal period | `company_id, period_id, starts_on, ends_on, by` | console, audit | planned |
| `books.fx_rate.updated` | exchange rate stored | `base, quote, rate (decimal string), as_of` | — | planned |

### 3.7 checkout (`checkout.*`)

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `checkout.link.issued` | signed link created (`Links.IssueOrderLink`) | `jti, purpose ("order"\|"advance_fee"\|"live_lock"), ref, expires_at` — **never the token** | pulse (funnel) | planned |
| `checkout.link.opened` | first open | `jti, opened_at, user_agent_class ("mobile"\|"desktop")` | pulse | planned |
| `checkout.link.completed` | submission accepted | `jti, order_id` | live, pulse | planned |
| `checkout.link.expired` | TTL elapsed unused | `jti, purpose, ref` | closer (`closer__follow_up_unopened` — optional nudge) | planned |
| `checkout.link.revoked` | revoked by `jti` | `jti, reason` | — | planned |
| `checkout.submission.received` | form submitted (before/while creating the order) | `submission_id, link_jti, order_id?, outcome ("order_created"\|"rejected"), reject_code?` | pulse | planned |

### 3.8 shield (`shield.*`)

Verification states and timers: [`fraud-scoring.md`](fraud-scoring.md) §10–11. Assessments never include raw phone
numbers; the inputs snapshot stays in `shield.assessments`.

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `shield.assessment.completed` | SRS-2 produced an assessment | `assessment_id, order_id, model_version ("srs-2"), score, decision, decision_basis, probability, confidence, reasons[{code, points}], settings_version` | console (shield queue), calibration job (shield) | planned |
| `shield.voice_call.scheduled` | call job enqueued | `verification_id, order_id, attempt, scheduled_for` | — | planned |
| `shield.voice_call.completed` | provider result received | `verification_id, order_id, attempt, outcome ("confirmed"\|"declined"\|"no_answer"\|"unclear"\|"failed"), duration_s` | closer (inform customer), pulse (telephony cost) | planned |
| `shield.verification.review_requested` | needs a human | `verification_id, order_id, reason` | console notifications | planned |
| `shield.verification.overridden` | audited manual override | `verification_id, order_id, from_decision, to_decision, actor` (reason stays in audit) | pulse (calibration slice) | planned |
| `shield.advance_fee.requested` | fee requested | `advance_fee_id, order_id, amount_minor, currency, mode ("delivery_charge"\|"percent"), expires_at, link_jti` | closer (send link), console | planned |
| `shield.advance_fee.paid` | wallet payment verified server-side | `advance_fee_id, order_id, amount_minor, currency, wallet_provider, trx_id, paid_at` | **books** (`books__advance_received`: Dr bKash clearing / Cr customer advances), sales (`paid_minor`), closer | planned |
| `shield.advance_fee.expired` | TTL elapsed unpaid | `advance_fee_id, order_id, action ("manual_review"\|"cancel")` | sales (cancel only if `action = cancel`), console | planned |
| `shield.advance_fee.refunded` | fee refunded to the wallet | `advance_fee_id, order_id, amount_minor, currency, refund_ref` | books (Dr customer advances or AR / Cr clearing) | planned |
| `shield.dispatch_sla.breached` | advance-paid order not dispatched within `dispatch_sla_hours` | `order_id, paid_at, sla_hours` | console alert, ops | planned |
| `shield.parcel.booked` | courier parcel created | `parcel_id, order_id, courier, tracking_id, cod_amount_minor, currency` | pulse | planned |
| `shield.parcel.status_changed` | courier status update | `parcel_id, order_id, courier, tracking_id, from_status, to_status` | closer (customer updates) | planned |
| `shield.parcel.returned` | parcel returned to sender | `parcel_id, order_id, courier, return_fee_minor, currency, returned_at` | **books** (`books__return_fee`: Dr refusal and return losses / Cr courier receivable), pulse | planned |
| `shield.parcel.settled` | one parcel included in a courier payout | `settlement_id, parcel_id, order_id, courier, currency, cod_amount_minor, delivery_fee_minor, cod_fee_minor, net_minor, settled_at, bank_ref?` — one event per parcel | **books** (`books__settle_parcel`: Dr bank, Dr delivery expense, Dr COD charge / Cr courier receivable), pulse | planned |
| `shield.blacklist.reported` | merchant reported a customer | `report_id, order_id?, reason_code` — **no phone, no hmac** | console (moderation queue) | planned |
| `shield.blacklist.verified` / `shield.blacklist.rejected` / `shield.blacklist.withdrawn` | moderation outcome | `report_id, status, by` | ops | planned |
| `shield.calibration.snapshot_computed` | weekly job | `model_version, window_start, window_end, n, brier, base_rate` | ops dashboards | planned |

### 3.9 closer (`closer.*`)

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `closer.channel_account.connected` / `closer.channel_account.disconnected` / `closer.channel_account.needs_attention` | Meta page/WABA/IG account state (token expired, webhook disabled) | `channel_account_id, channel, status, detail` | ops alerts, console banner | planned |
| `closer.conversation.started` | first inbound message of a conversation | `conversation_id, contact_id, channel, source ("organic"\|"ad"\|"live_reply")` | pulse (CTWA/ad attribution), crm (activity) | planned |
| `closer.conversation.handed_off` | bot hands over to a human | `conversation_id, contact_id, reason ("low_confidence"\|"customer_request"\|"complaint"\|"policy"), assigned_user_id?` | console notification, crm | planned |
| `closer.conversation.closed` | conversation ended | `conversation_id, outcome ("ordered"\|"abandoned"\|"resolved"\|"handed_off"), order_id?` | pulse | planned |
| `closer.quote.sent` | the agent quoted a price | `conversation_id, product_ids[], quoted_minor, currency, rule` | pulse (funnel) | planned |
| `closer.brain.degraded` / `closer.brain.recovered` | sola-brain/LLM unavailable → deterministic fallback, and back | `reason ("llm_error"\|"brain_down"\|"budget_exhausted"), fallback ("deterministic")` | ops alert (ai.md §9) | planned |

### 3.10 live (`live.*`)

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `live.session.started` / `live.session.ended` | merchant starts/ends a live sale | `session_id, channel_account_id, video_id`; on `ended` also `stats{comments, locks, conversions, expired}` | pulse (live ROI), closer | planned |
| `live.lock.created` | stock locked for a viewer | `lock_id, session_id, comment_id, product_id, variant_id?, qty, reservation_ref, expires_at` | checkout (`checkout__link_for_lock` — link expires with the lock) | planned |
| `live.lock.converted` | the viewer completed checkout | `lock_id, order_id` | pulse | planned |
| `live.lock.expired` | TTL elapsed, stock released | `lock_id, reservation_ref` | checkout (`checkout__revoke_link`), closer (optional "sold out/waitlist" message) | planned |
| `live.lock.released` | merchant released manually | `lock_id, reservation_ref, by` | checkout (`checkout__revoke_link`) | planned |

### 3.11 pulse (`pulse.*`)

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `pulse.ad_spend.synced` | Meta spend imported | `ad_account_id, from, to, spend_minor, currency` | — | planned |
| `pulse.attribution.recorded` | order attributed to a campaign/ad | `order_id, campaign_id, ad_id?, model ("ref_code"\|"last_touch"), weight` | — | planned |
| `pulse.profit.recomputed` | daily net-profit rebuild | `date, revenue_minor, cogs_minor, delivery_minor, refusal_loss_minor, ad_spend_minor, net_profit_minor, currency` | console | planned |
| `pulse.alert.raised` | threshold crossed | `kind ("roas_below_threshold"\|"spend_spike"\|"negative_profit"), campaign_id?, detail` | console notification | planned |

### 3.12 try (`try.*`)

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `try.asset.published` | 3D/360/AR asset ready | `asset_id, product_id, kind ("glb"\|"usdz"\|"image360")` | closer (can send the viewer link) | planned |
| `try.asset.failed` | processing failed | `asset_id, product_id, reason` | console | planned |

### 3.13 play (`play.*`)

Voucher **codes are bearer secrets**: events carry `voucher_id` only.

| Event | Emitted when | Payload | Consumers | Status |
|---|---|---|---|---|
| `play.campaign.started` / `play.campaign.ended` | campaign window | `campaign_id, kind ("spin"\|"scratch")` | pulse | planned |
| `play.game.played` | a customer played | `play_id, campaign_id, contact_id, prize_id?` | closer (announce the prize) | planned |
| `play.voucher.issued` | prize issued | `voucher_id, campaign_id, contact_id, value_minor?, percent_bp?, min_order_minor, expires_at` | closer (deliver the code in chat) | planned |
| `play.voucher.redeemed` | applied to an order | `voucher_id, order_id, discount_minor, currency` | pulse (promotion cost) | planned |
| `play.voucher.expired` | expiry job | `voucher_id` | — | planned |

## 4. Consumption matrix

Who reacts to what (the inverse of §3). Each row will be a `Subscription{Name, Types, Handler}` declared by the
consuming module and listed in its `Manifest.Consumes`. The first column is the consumer module.

| Consumer | Event(s) | Handler (durable consumer `<module>__<handler>`) | Effect |
|---|---|---|---|
| shield | `sales.order.pending_verification`, `sales.order.amended` | `assess_order` | build inputs, score (SRS-2), emit `shield.assessment.completed`, transition the order |
| shield | `sales.order.ready_for_dispatch` | `book_parcel` | create the courier parcel (job, idempotent per order) |
| shield | `sales.order.delivered`, `sales.order.refused`, `sales.order.returned` | `record_outcome` | write network outcome (`phone_hmac`, contributor) and merchant-local outcome |
| shield | `crm.contact.merged`, `crm.contact.archived` | `repoint_contact`, `erase_contact` | keep local history consistent; erasure (security.md §6.5) |
| books | `sales.order.dispatched` | `invoice_on_dispatch` | `Invoicing.InvoiceFromOrder`; applies customer advance if any |
| books | `sales.order.delivered` | `cod_collected` | Dr courier receivable / Cr AR |
| books | `sales.order.refused`, `sales.order.returned` | `credit_on_refusal` | credit note / reversal of the invoice |
| books | `stock.move.completed` | `cogs_on_stock_move` | COGS and inventory valuation |
| books | `shield.advance_fee.paid`, `shield.advance_fee.refunded` | `advance_received`, `advance_refunded` | customer advance liability |
| books | `shield.parcel.returned`, `shield.parcel.settled` | `return_fee`, `settle_parcel` | return-fee expense; payout net of fees |
| books | `identity.company.created` | `seed_chart_of_accounts` | COA from the country pack (ADR-0019) |
| stock | `sales.order.refused`, `sales.order.returned` | `return_on_refusal` | return move (or write-off when damaged) |
| stock | `sales.order.cancelled`, `sales.order.amended` | `release_or_rereserve` | belt-and-braces for reservations (primary path is the `Inventory` port) |
| sales | `books.invoice.issued`, `books.payment.recorded`, `shield.advance_fee.paid` | `attach_invoice`, `apply_payment` | invoice number, `paid_minor` |
| live | `sales.order.pending_verification`, `stock.reservation.expired` | `convert_lock`, `sync_lock` | lock state |
| checkout | `live.lock.expired`, `live.lock.released` | `revoke_link` | invalidate the signed link by `jti` |
| closer | `sales.order.*` (selected), `shield.advance_fee.requested`, `shield.parcel.status_changed`, `play.voucher.issued`, `try.asset.published` | `notify_customer` | outbound messages through the channel port (rate-limited, 24-hour window rules) |
| pulse | `sales.order.*`, `books.journal_entry.posted`, `shield.parcel.*`, `closer.conversation.started`, `live.session.*`, `checkout.link.*` | `attribute_order`, `profit_from_ledger`, `funnel` | attribution, net realised profit, funnel |
| ops/platform | `ops.kill_switch.*`, `ops.setting.updated`, `ops.flag.changed`, `ops.module.*` | `guard_cache`, `pause_resume` | caches, consumer/job pausing |
| identity, stock, sales, crm | `ops.tenant.created` | `provision_tenant` | default company, warehouse, number series, pipeline |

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

## 7. Adding or changing an event

1. Choose the name by §2 and check it against `events.ValidType`.
2. Add a row (or edit a row) in the producing module's section, status `planned`, with payload, consumers.
3. Implement: add the type to `Manifest.Publishes`, publish with `Bus.PublishTx` inside the transaction, and write a
   test that publishes it and asserts the payload (this flips the entry to `implemented`, D-054).
4. For every consumer, add the `Subscription` and list the type in its `Manifest.Consumes`; handlers must be
   idempotent and commutative (§2.9–2.10) and tested with a duplicate and an out-of-order delivery.
5. Update §4, the module doc (`modules/<id>.md` §7) and the changelog. Breaking change? Follow §6.
6. Planned CI check (`kb-lint`, README §7): every type in a manifest `Publishes` list exists in this file.
