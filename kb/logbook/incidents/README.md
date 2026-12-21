# Incidents

> Status: **Living** · Owner: Ops (process) / Architecture (this document) · Created 2026-11-18
> Conventions: [`../../README.md`](../../README.md) §4.4 · How to run one: [`../../runbooks/incident-response.md`](../../runbooks/incident-response.md)

An **incident** is an unplanned event that degrades, or threatens to degrade, a service our merchants or their
customers depend on, or that puts their data or money at risk. We handle incidents in the ops console
(`/ops/v1/incidents`, table `platform.incidents`), and we learn from them in a blameless postmortem stored
here. This directory holds the index, the severity matrix, the postmortem template and the postmortems.

Contents: 1 Index · 2 Severity matrix · 3 Examples for owletly · 4 Lifecycle and numbering · 5 Postmortem rules · 6 Metrics

---

## 1. Index

One row per incident, newest first. Add the row when the incident is opened and complete it at resolution.
`INC-NNNN` is allocated by the ops console (`platform.incidents.code`, a database sequence), so the number
exists from the first minute. The file is `INC-NNNN-short-slug.md`, copied from [`TEMPLATE.md`](TEMPLATE.md).

| ID | Opened (Asia/Dhaka) | Sev | Module(s) | Title | Status | Postmortem | Bugs |
|---|---|---|---|---|---|---|---|
| — | — | — | — | *No incidents recorded yet (as of 2026-11-18). owletly has not been deployed to production.* | — | — | — |

Incident numbers that appear in other KB documents (for example `INC-0007` in the kill-switch sequence diagram of
[`../../architecture/overview.md`](../../architecture/overview.md) §6.4) are **illustrative**.

## 2. Severity matrix

Severity is decided by **impact on merchants and their customers right now**, not by how hard the fix is. When
in doubt, declare the higher severity and downgrade later; downgrading is free, discovering late that it was
SEV1 is not. The incident commander (IC) owns the classification and may change it at any time with a timeline note.

| | **SEV1 — critical** | **SEV2 — major** | **SEV3 — minor** | **SEV4 — low** |
|---|---|---|---|---|
| **Impact** | Core commerce is down or wrong for most tenants; money or data integrity is at risk; confirmed large-scale breach | A core flow is down or badly degraded for many tenants, or a security/privacy event is confirmed; a fallback exists or the blast radius is bounded | One tenant or one non-critical flow affected; a fallback keeps merchants selling | Cosmetic, internal or single-user issue; no merchant impact |
| **Tenants affected** | All, or a large share | Several or a whole segment (one channel, one courier) | One or a few | None or one |
| **Money / data** | Wrong postings or prices at scale; ledger imbalance; cross-tenant read; customer PII exfiltrated | Delayed postings; payments not credited; personal data exposed to a limited party | Isolated wrong value, correctable by the merchant | None |
| **Acknowledge (target)** | 15 min | 30 min | 4 business hours | next business day |
| **Update cadence to merchants / status page** | every 30 min | every 60 min | at resolution | none |
| **Who is paged** | on-call engineer + engineering lead + ops lead; founders informed within 30 min | on-call engineer + module owner | module owner (ticket) | none (ticket) |
| **Postmortem** | **Mandatory**, within 5 business days | **Mandatory**, within 5 business days | Optional (recommended when a new failure class appeared) | No |
| **Work pattern** | All hands on this until mitigated; freeze deploys | Dedicated responders; deploys only as the fix | Normal working hours | Backlog |

Targets are commitments to ourselves, not to merchants (merchant SLAs are in PRD v2 §8.1). The on-call
rotation and paging integration are roadmap items ([`../../product/roadmap.md`](../../product/roadmap.md), H1 runbooks); until then
the ops lead names the responders by hand.

## 3. Examples for owletly

Classify by the **symptom the merchant sees**. Rows are examples, not an exhaustive list.

| Situation | Typical sev | Why | First mitigations (details in the runbooks) |
|---|---|---|---|
| **Checkout down**: `apps/checkout` or `/public/v1/checkout` failing for all tenants (> 5 min) | SEV1 | Merchants cannot take orders; live-sale links in flight are lost | Roll back the last deploy; check the edge; verify `SOLA_LINK_SECRET`/`kid` configuration; [`kill-switch.md`](../../runbooks/kill-switch.md) is not the right tool here |
| Checkout failing for **one tenant** (bad settings, expired credentials) | SEV3 | Bounded blast radius; merchant can use the console order form | Revert the tenant's settings change (audited in `platform.audit_log`) |
| **Ledger imbalance**: a journal entry or trial balance does not sum to zero, or a posting is wrong at scale | SEV1 | Financial truth is wrong; every report downstream is wrong; the deferred constraint trigger should make this impossible, so it means the control itself is broken | Kill-switch `books` posting; stop consumers that post; take a snapshot; reconcile by **reversal**, never by editing ([ADR-0008](../../adr/0008-immutable-double-entry-ledger.md)) |
| Books posting consumers **lagging** (events queued, ledger behind by hours) but every entry correct | SEV2 | Reports are stale; no wrong data | [`outbox-and-events.md`](../../runbooks/outbox-and-events.md), [`jobs.md`](../../runbooks/jobs.md) |
| **Meta webhook backlog / ingest failing**: `/hooks/closer` or `/hooks/live` not acknowledging within seconds, queue growing | SEV2 (SEV1 if all channels, > 30 min) | Meta retries then **disables the webhook subscription**; conversations and live comments are lost | Keep ingest fast (verify, persist, ack); scale workers; kill-switch `closer` processing but keep webhooks persisting ([D-059](../../decisions/decision-log.md)); re-subscribe the app if Meta disabled it |
| closer replies wrong or hallucinated **prices/stock** (guardrail breached) | SEV1 if reaching customers at scale, else SEV2 | Commercial and legal exposure; the facts-only guardrail is a core promise ([ADR-0011](../../adr/0011-owletly-brain-ai-service.md)) | Flag to force deterministic mode; kill-switch `closer` automated replies |
| LLM provider outage; owletly-brain on deterministic fallback | SEV3 | Replies degrade in quality but stay correct and available | None needed; watch fallback ratio; communicate if prolonged |
| **Mass false-positive fraud decisions**: shield routes a large share of orders to advance fee or voice (e.g. after a bad settings push, courier-telemetry bug or pepper rotation error) | SEV2 (SEV1 if orders are auto-cancelled or all tenants) | Real customers are asked to pay or are phoned; conversions drop; merchants lose sales and trust | Revert shield settings; set `new_customer_policy=auto`; kill-switch shield (orders then proceed to manual review, never auto-cancel); re-assess affected orders ([`fraud-scoring.md`](../../architecture/fraud-scoring.md) §13) |
| Shield **under-blocks** (risk signals ignored, refusals spike) | SEV3 → SEV2 if sustained | Merchants carry avoidable RTO losses | Check courier telemetry freshness, network thresholds; calibration dashboard |
| **PII exposure — suspected**: unexplained access pattern, log line containing phones, misrouted export | SEV2 until disproved | Cannot yet scope the harm; treat as real until cleared | Preserve logs, restrict access, assign a security lead |
| **PII exposure — confirmed**: personal data of customers visible to a party that should not see it | **At least SEV2**; SEV1 if cross-tenant at scale or public | PDPO-style breach duties (notification clocks — confirm with counsel; [`../../architecture/security.md`](../../architecture/security.md) §6.5) | Contain (revoke keys, kill-switch the module, rotate secrets), preserve evidence, notify per counsel |
| **Cross-tenant read** (an RLS bypass or a query returning another tenant's rows) | SEV1 | Violates the central isolation promise | Kill-switch the module; confirm app role/`FORCE RLS` state; [ADR-0003](../../adr/0003-postgres-schema-per-module-forced-rls.md) |
| `OWLETLY_PII_PEPPER` or `OWLETLY_JWT_SECRET` compromise | SEV2 (SEV1 if exploited) | Pseudonyms re-derivable / tokens forgeable | Rotate with `pepper_version` / `kid` ([`security.md`](../../architecture/security.md) §5, §7) |
| **Outbox relay stuck**: lag > 60 s for 5 min ([D-061](../../decisions/decision-log.md)) | SEV2 | Every downstream reaction (invoices, risk, notifications) is delayed | [`outbox-and-events.md`](../../runbooks/outbox-and-events.md) |
| Courier API failing: parcels cannot be booked | SEV2 if a major courier, else SEV3 | Orders stuck in `ready_for_dispatch` | Retry (jobs), switch the tenant's default courier, communicate ETA |
| Wallet (bKash/Nagad) verification failing: advance fees paid but not credited | SEV2 | Customers have paid; orders blocked; refund risk | Pull-to-verify manually via provider portal; replay callbacks ([D-057](../../decisions/decision-log.md)) |
| Telephony provider down: voice confirmations not placed | SEV3 (SEV2 if long) | Orders wait in `voice_confirming`; escalation per settings | Switch provider/simulate; `voice_exhausted_action` policy applies |
| Postgres primary failover / restore | SEV1 if user-visible > 5 min | Data tier outage | Follow managed-service procedure; verify RPO ≤ 5 min |
| Ops console unavailable; platform unaffected | SEV3 | Operators blind but merchants unaffected | Break-glass CLI (`sola …`) |
| A typo in a Bengali message template | SEV4 | Cosmetic | Ticket |

## 4. Lifecycle and numbering

```mermaid
stateDiagram-v2
    [*] --> investigating: opened (INC-NNNN allocated)
    investigating --> identified: cause or trigger known
    identified --> monitoring: mitigation applied
    monitoring --> resolved: stable for the agreed window
    monitoring --> investigating: regression
    resolved --> [*]: postmortem scheduled (SEV1/SEV2)
```

Statuses are exactly those in `platform.incidents.status` (`investigating`, `identified`, `monitoring`,
`resolved`); severity values are `sev1`–`sev4` in the database and `SEV1`–`SEV4` in prose. Timeline entries are
appended in the ops console (`timeline jsonb`) and copied into the postmortem.

## 5. Postmortem rules

* **Blameless.** Describe what the systems and decisions allowed, not who was careless. People did the best they
  could with the information and tools they had; the postmortem fixes the tools and the information.
* **Mandatory** for SEV1/SEV2, published within **5 business days** of resolution, reviewed in a 30-minute
  meeting. Optional for SEV3/SEV4.
* **Timelines use Asia/Dhaka time with an explicit offset** (`2026-11-18 14:05 +06:00`) — D-053.
* **Root cause by 5 whys** until you reach a missing control, decision or piece of information, not a person.
* **Every action item has an owner and a date**, and one of three types: *prevent* (stops recurrence), *detect*
  (finds it sooner), *mitigate* (reduces impact). Track them to completion; incomplete action items are reported
  at the next review.
* **Bugs found** during the incident are logged in [`../bugs.md`](../bugs.md) and linked both ways; decisions that
  came out of it go into the decision log, and significant ones into an ADR.
* **No PII, secrets or customer identifiers** in postmortems. Use tenant slugs and order numbers only when needed.
* **Customer-facing note.** For SEV1/SEV2 a short plain-language note (Bengali and English) goes to affected
  merchants; the postmortem links to it.

## 6. Metrics we review quarterly

| Metric | Definition |
|---|---|
| MTTA | open → first acknowledgement |
| MTTM | open → mitigation applied (status `monitoring`) |
| MTTR | open → `resolved` |
| Detection source | alert vs merchant report vs engineer — the share found by alerts should rise |
| Recurrence | incidents sharing a root-cause class in the last 12 months |
| Action-item completion | closed on time / total |
