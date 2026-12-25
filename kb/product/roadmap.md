# Owletly roadmap: Genesis v0.1 and the Horizons

> **Renamed to Owletly (2026-12-03, [ADR-0023](../adr/0023-rebrand-to-owletly.md)).** This roadmap was written under the product's former code name; product names in the tables and headings below are the current ones (owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR, Owletly ops). Dates, scope and delivery statements keep their original wording. The rebrand's own status is §3.7.

> **Status:** Accepted · **Owner:** Product strategy · **Date:** 2026-11-18 · **Updated:** 2026-12-25 (the owner-controlled autopilot added to Horizon 1 with the public beta's track C, [ADR-0030](../adr/0030-agent-runtime-and-owner-policies.md): §3.2, §4.2; branches and owlERP POS moved from Horizon 2 to Horizon 1 with the public beta's track B, [ADR-0029](../adr/0029-branches-branch-scoped-roles-and-pos.md): §1, §3.2, §4.2); 2026-12-05 (v0.6 Owletly connect built in simulator mode, status in §3.8, including the minor fixes of the same day; platform approvals added to §3.4; the Word edition of PRD v2 regenerated, §3.7); 2026-12-04 (v0.5 Owletly rebrand and owlEDU, status in §3.7); 2026-12-03 (v0.4 Bangladesh card contingency built dormant: SSLCommerz for shoppers, Stripe for Bangladeshi subscriptions while an operator switch is on, status in §3.6; earlier 2026-12-02: v0.3 Tax, revenue & advance fee built in simulator mode: country-locked tax, revenue per holder and settlement account, shield's advance fee on payments, Nagad first-class, status in §3.6; earlier 2026-12-02: Payments track built in simulator mode; earlier 2026-12-01: Genesis v0.1 built, honest delivery status in §2.7, §3.5, §4.4, §5.3, Payments added to Horizon 1) · **Review:** monthly, and at every horizon gate
> **Related:** [PRD v2](prd-v2.md) · [evaluation of v1](evaluation-v1.md) · [competitive analysis](competitive-analysis-odoo.md) ·
> [glossary](glossary.md) · [architecture contract](../architecture/00-architecture-contract.md) · [architecture overview](../architecture/overview.md)
> **Conventions:** *(hyp.)* marks a target or date to validate, and *(est.)* marks an estimate. Horizons are gated by **exit criteria, not
> dates**. The calendar windows are planning hypotheses. Changes to this roadmap are recorded in `kb/decisions/decision-log.md`.

---

## 1. The shape of the plan

Owletly is sequenced in four stages. Each one has to earn the next.

| Stage | Name | Question it answers | Window *(hyp.)* | Gate |
|---|---|---|---|---|
| **Genesis v0.1** | *The spine* | Can one event spine carry an order from the first chat message to the last ledger line, safely and operably, for every product in the family? | Nov 2026 – Feb 2027 (**built 2026-11-17 → 2026-11-28**; gate review pending) | §2.5 exit criteria, status in §2.7 |
| **Horizon 1** | *Launch in Bangladesh* | Will merchants pay for measurably fewer refusals and faster replies on live Meta, courier and wallet rails, and can they pay us and be paid by their shoppers by card and wallet? | Feb – Oct 2027 | §3.3 exit criteria |
| **Horizon 2** | *The suite and a second market* | Does the spine let us add breadth (procure, desk, flow; POS moved to Horizon 1 on 2026-12-25) and a second country faster than Odoo can add conversation and COD? | Q4 2027 – Q4 2028 | §4.3 exit criteria |
| **Horizon 3** | *The platform* | Can partners and customers build on Owletly (studio, marketplace), and can a country pack open a market without a fork? | 2029 onward | §5.2 exit criteria |

```mermaid
gantt
  title Owletly sequencing (windows are hypotheses, gates are exit criteria)
  dateFormat YYYY-MM
  axisFormat %b %Y
  section Genesis v0.1
  Platform + records + orders (build)       :g1, 2026-11, 2027-01
  Shield, closer, live, pulse, try, play     :g2, 2026-12, 2027-02
  Genesis gate                               :milestone, 2027-02, 0d
  section Horizon 1
  Live rails: Meta, couriers, wallets, voice :h1a, 2027-02, 2027-06
  Design-partner pilots (20 merchants)       :h1b, 2027-03, 2027-07
  PDPO programme complete                    :milestone, 2027-05, 0d
  Branches and owlERP POS (public beta)      :h1c, 2026-12, 2027-04
  BD general availability                    :milestone, 2027-08, 0d
  H1 gate                                    :milestone, 2027-10, 0d
  section Horizon 2
  procure, desk, flow, SRS-3                 :h2a, 2027-10, 2028-10
  Second country pack                        :h2b, 2028-01, 2028-10
  section Horizon 3
  studio, people, make, projects, marketplace GA :h3, 2029-01, 2029-12
```

### 1.1 Sequencing principles

1. **Door before gate, gate in the same release.** Orders, stock and the ledger come before the risk gate, but the gate (shield)
   ships in the *same* release. We never sell an unprotected order flow, and we never build a gate with no door (§2.1).
2. **Simulators first, live rails second** ([ADR-0012](../adr/0012-integration-ports-and-simulators.md)). Every integration is built
   and tested against a deterministic simulator in Genesis. Partner onboarding (Meta, bKash, Nagad, couriers, telephony) runs in
   parallel and lands in H1. Partner lead times never block engineering.
3. **Breadth on the spine, behind entry criteria.** A future product starts only when its entry criteria in [PRD v2 §7](prd-v2.md) are met.
   This is our defence against the Odoo breadth trap (risk R8).
4. **Outcomes over output.** Each horizon is closed by measured merchant outcomes (refusal rate, conversion, close time), not by a feature count.
5. **Never cut the invariants.** Tenant isolation (RLS), ledger balance, outbox delivery, audit and shield explainability are never
   descoped to hit a date (§7).

---

## 2. Genesis v0.1: the spine (built, gate review pending)

**Status on 2026-12-01:** the build target below was delivered in the Genesis v0.1 commit (13 modules, three apps, owletly-brain, the ops
control plane and this KB; see [changelog](../changelog.md)). It is **not yet gate-reviewed**: §2.7 states honestly which exit
criteria are evidenced and which are open. The original wording follows.

**Status on 2026-11-18 (original):** in build. Engineers are working in parallel against the
[architecture contract](../architecture/00-architecture-contract.md). Nothing below has shipped yet. This section is the build
target and the definition of done.

### 2.1 Why the original Phase 1 was re-sequenced, and why fraud is still the wedge

PRD v1 put the **Fraud Protection Engine** in Phase 1 and "Conversational AI & Core ERP Integration" in Phase 2
([`prd-v1-assets/image3.png`](prd-v1-assets/image3.png)). That order cannot work, for four reasons.

| A risk gate needs… | Where v1 put it | Consequence of fraud-first |
|---|---|---|
| **An order to assess**: amount, lines, delivery charge, customer identity | Phase 2 ("Mobile Order Landing Page", catalog) | Phase 1 would have to invent a throwaway order model, then migrate it. |
| **A place to act**: hold, voice-confirm or ask for an advance, *then* release to a courier | Phase 2 ("Courier Automated Booking Sync") | v1's own sequence diagram ends with the fraud engine calling "Book Order" ([`image2.png`](prd-v1-assets/image2.png)), a capability scheduled one phase later. |
| **Outcomes to learn from**: delivered, refused, returned per parcel | Never specified | Without an order state machine and tracking, the score can never be measured or recalibrated (E-ALG-15). |
| **A ledger to prove the saving**: courier fees, refusal losses, advance fees as liabilities | Never phased (no phase lists accounting or inventory) | The ROI claim ("fewer refusals save money") could not be shown in money. |

Built alone, Phase 1 would have been a "courier ratio checker". That category is already crowded with free WordPress,
Laravel and PyPI plugins ([competitive analysis §3](competitive-analysis-odoo.md)).

**Fraud is still the launch wedge.** The re-sequencing changes the *build* order, not the *selling* order:

- **shield ships in Genesis v0.1**, in the same release as the order spine, with SRS-2 ([ADR-0009](../adr/0009-shield-risk-score-v2.md)),
  voice confirmation, the advance-fee gateway and courier booking, all on simulators.
- **H1 lands merchants with shield plus closer** ([PRD v2 §11](prd-v2.md)). The first sales asset is a 30-day **RTO report**
  built from the merchant's own data.
- **A "shield-first" package exists without fraud-first architecture.** Per-tenant module enablement (contract §11) lets a
  merchant who does not want the AI agent use `sales + crm + shield + books` only. Orders arrive through the checkout page, the
  API or a CSV import, and the merchant gets risk decisions, voice confirmation, advance fees and courier booking. Same spine, smaller surface.

```mermaid
flowchart LR
  subgraph v1["PRD v1 order (rejected)"]
    direction TB
    a1["Phase 1: fraud scoring,<br/>voice calls, advance fee"] --> a2["Phase 2: AI agent, catalog,<br/>landing page, courier booking"] --> a3["Phase 3: live, attribution,<br/>profit"] --> a4["Phase 4: XR, games"]
  end
  subgraph v2["Genesis v0.1 build waves (adopted)"]
    direction TB
    w0["Wave 0: platform<br/>identity · tenancy/RLS · outbox · jobs · settings/flags · audit"] --> w1["Wave 1: records<br/>books · stock · crm"]
    w1 --> w2["Wave 2: orders<br/>sales · checkout"]
    w2 --> w3["Wave 3: protection + conversation<br/>shield · closer"]
    w3 --> w4["Wave 4: extensions<br/>live · pulse · try · play"]
    w0 --> ops["ops control plane<br/>(grows with every wave)"]
  end
```

The waves follow the module dependency graph in [architecture overview §4](../architecture/overview.md). `owletly-brain` and the
three front-end apps (console, ops, checkout) are built in parallel from Wave 0, against simulators and the SDK.

### 2.2 Genesis scope by product

| Product (modules) | In Genesis v0.1 | Explicitly *not* in Genesis |
|---|---|---|
| **Owletly** parent (`identity`) | Tenants → companies → users; seven roles; JWT and `owletly_sk_` API keys; per-tenant module enablement; settings and flags; audit log; RLS on every tenant table | SSO/SAML, MFA (H1), custom roles (H2) |
| **Owletly ops** (`ops`, `apps/ops`) | Manifest-driven module list, health, settings (JSON-Schema validated, audited), flags, actions with confirmation, **kill switches**, tenants and their modules, jobs and retry, outbox lag and replay, recent events, audit, incidents, read-only KB, system status, metrics summary (contract §11) | Paging or alerting integrations; on-call rotation (H1 runbooks) |
| **owlERP · Books** (`books`) | Chart of accounts (BD template); journals; **immutable, balanced** double-entry ledger; multi-company; currencies and FX rates; VAT codes (15% standard, exempt, reduced, SD slots); invoices from orders; credit notes; payments; automatic journals from sales, stock and shield events; trial balance, P&L, balance sheet | Mushak 6.3 printout and BIN capture, remittance auto-match, bank import, period close (H1); 9.1 return (H2) |
| **owlERP · Stock** (`stock`) | Catalog with variants; seasonal months **with wrap-around**; in-season and off-season prices; off-season behaviour (hide, show off-season price, pre-order); festival **event overlays** with overlap rejection; `QuotePrice` in Asia/Dhaka; warehouses, locations, stock moves; **reservations with TTL**; lots and serials; reorder rules; basic purchase orders | Barcode and QR pick and pack (H1); landed cost, transfers, forecasting (H2) |
| **owlKEEPER** (`crm`, `sales`, `closer`, `checkout`) | Contacts with channel identities; pipeline; quote → order → invoice; the binding **order state machine** (contract §7); unified inbox (simulated Messenger, Instagram and WhatsApp); AI agent on the closed intent set; catalog RAG (pgvector); price and stock guardrail; human handoff; **signed, expiring checkout links** | Live Meta channels, voice notes, CTWA/CTM entry points (H1); image search (H2) |
| **owlERP · Order risk** (`shield`) | **SRS-2** with reason codes and the network ledger keyed on `phone_hmac` (simulated data); courier telemetry provider; verification state machine; disclosed Bengali voice-confirmation script with quiet hours and retries; advance-fee gateway (bKash and Nagad simulators); courier booking and tracking (Steadfast, Pathao, RedX simulators); dispatch queue; audited override; outcome capture | Live couriers, wallets and telephony; network ledger on real data with consent; calibration dashboard (H1); SRS-3 (H2) |
| **owlLIVE** (`live`) | Live sessions; comment-code parser (Bengali and Latin digits); timed holds; **one private-reply checkout link per comment**; waitlists; auto-release; session summary | Live Meta webhooks and host overlay (H1); TikTok and AI co-host (H2) |
| **owlERP · Profit** (`pulse`) | Ad-spend import (simulator); ad → chat → order → outcome attribution; **net realised profit read from the ledger**; KPI tiles and trends | Live Marketing API and delivered ROAS by campaign (H1); Conversions API feedback (H2) |
| **owlXR** (`try`) | 3D/360 asset registry per SKU; shareable viewer links in chat; usage events | Browser WebAR try-on (H2, gated on H1 data) |
| **owlKEEPER · Games and vouchers** (`play`) | Voucher engine with budgets and odds; spin-the-wheel and scratch-card links; single-use codes redeemable in closer and checkout; one play per contact per campaign | Festival templates (H1); loyalty tiers and referral games (H2) |
| **owletly-brain** | `understand`, `reply`, `embed`, `voice/script`; offline deterministic fallback; Claude when `ANTHROPIC_API_KEY` is set | Speech-to-text and text-to-speech providers (H1); image embeddings (H2) |
| **Surfaces** | `apps/console` (all products, bn and en), `apps/ops`, `apps/checkout` (mobile, light JavaScript); `packages/ui` on brand tokens; `packages/sdk` | PWA push (H1); native shells (H2) |

### 2.3 The Genesis golden path (the demo that defines "done")

Every step below runs end to end against simulators, in one tenant, from a seeded database. It is automated as a test.

1. A shopper writes in Banglish on (simulated) Messenger: *"apu ei dress ta L size e ache? dam koto?"*.
2. closer understands it (`product_inquiry`, size L). It asks stock for `QuotePrice` during an **Eid overlay** and replies with the
   overlay price and availability. The reply contains no price that was not in `facts`.
3. The shopper opens the signed checkout link and submits a name, phone and address. sales creates the order (`draft →
   pending_verification`) and stock **reserves** the lines with a TTL.
4. shield assesses the order. A new customer gets **18 → auto-approve**. A second, seeded customer with a blacklist report and
   velocity gets **voice confirm**. The simulated call is declined, so the order escalates to **advance fee**. The simulated bKash
   payment is verified server-side and posted to books as a **customer advance (liability)**.
5. shield books a simulated Steadfast parcel, and sales moves the order to `dispatched`.
6. The simulator returns **refused** for one parcel and **delivered** for another. books posts COD receivable, the courier fee and
   the refusal loss. stock receives the returned item.
7. pulse shows **net realised profit** for the campaign that brought both shoppers, read from the ledger.
8. A live session: three comments with code `L-23` produce three holds and three private-reply links. The fourth commenter is
   waitlisted, and an unpaid hold auto-releases to them.
9. play issues a single-use voucher that closer redeems. try sends a 360° viewer link.
10. An operator opens Owletly ops, sees every module from its manifest, changes a shield threshold (validated and audited), engages the
    **kill switch** on `live` (API returns `503 module_killed`), and replays a failed outbox event.

### 2.4 Genesis build risks

| Risk | Signal | Response |
|---|---|---|
| Parallel module builds drift from the contract | Port signatures or event names differ between modules | Contract §7 names are binding; `internal/contracts` compiles first; module docs and the event catalog are reviewed per change ([ADR-0020](../adr/0020-knowledge-base-as-code.md)) |
| Ledger and stock invariants break under concurrent events | Unbalanced trial balance; negative availability | Property tests; idempotent consumers (`platform.inbox`); optimistic locking |
| AI quality on Banglish is below the bar | Intent accuracy below target on the seed test set | The deterministic fast path ships regardless; the LLM is an enhancement ([ADR-0011](../adr/0011-owletly-brain-ai-service.md)) |
| Scope creep in try and play | Work beyond the foundations listed in §2.2 | They are scope valves (§7): cut first |

### 2.5 Genesis exit criteria (all required)

| # | Criterion | Evidence |
|---|---|---|
| G1 | The golden path (§2.3) passes as an automated end-to-end test on simulators | CI run |
| G2 | Contract §13 quality bar: `go vet` clean, `gofmt`, Go unit and integration tests, `pytest` and `ruff`, `tsc --noEmit`, `vite build`, vitest | CI run |
| G3 | **Tenant isolation:** an automated test shows that tenant A cannot read or write any row of tenant B in every tenant table (RLS forced) | Test report |
| G4 | **Ledger invariants:** every posted entry balances; the trial balance nets to zero; posted lines cannot be updated or deleted | Property tests |
| G5 | **Pricing:** wrap-around seasons, overlapping-event rejection and precedence are tested in Asia/Dhaka | Unit tests |
| G6 | **Order state machine:** every legal transition in contract §7 is covered, and illegal transitions are rejected | Unit tests |
| G7 | **SRS-2:** all test vectors T01–T29 in [fraud-scoring.md](../architecture/fraud-scoring.md) §7 reproduce exactly | Unit tests |
| G8 | **AI guardrail:** no reply states a price or stock level absent from `facts` (adversarial test set); the offline fallback works with no API key | pytest |
| G9 | **Operability:** every module renders in Owletly ops from its manifest; settings validated and audited; the kill switch takes effect on the next request; job retry and outbox replay work | E2E test |
| G10 | **Accessibility:** console and checkout text meets WCAG 2.2 AA, including the token fixes A-01 to A-05 ([evaluation §12](evaluation-v1.md)) | axe or manual audit |
| G11 | **Knowledge base:** a doc for every module, the event catalog, ADRs, runbooks and the bug log are current | KB review |
| G12 | **Performance smoke (measured, not guaranteed):** `QuotePrice` p95 ≤ 50 ms and `Assess` p95 ≤ 300 ms on a seeded dataset | Benchmark output |

### 2.6 Honest gaps at the Genesis gate

These are *expected* at Genesis and are not defects. They must be stated in every demo:

- Every external integration is a **simulator**. No real message, parcel, payment or call leaves the system.
- There is no speech-to-text, no Mushak 6.3 printout, no Bangladesh-hosted deployment and no external penetration test yet.
- SRS-2 runs on **default, uncalibrated** parameters (μ₀ = 0.18 is an industry estimate; see [evaluation §5.4](evaluation-v1.md)).
- SLOs in [PRD v2 §8.1](prd-v2.md) are measured, not guaranteed.

### 2.7 Delivery status at 2026-12-01 (what Genesis actually delivered)

**By product.** "Delivered" means built, tested against simulators and demonstrable from the seeded tenant "Dhaka Threads Ltd.".

| Product (modules) | Delivered | Still open (carried into H1 unless noted) |
|---|---|---|
| **Owletly** parent (`identity`) | Tenants, companies, users, roles, JWT and `owletly_sk_` API keys, per-tenant module enablement, settings and flags, audit log, forced RLS on every tenant table (108 of 127 tables forced, 6 fenced, 13 global or platform) | MFA, SSO, custom roles (as planned); `identity.md` module document; events carry a PII exception ([event catalog §3.2](../architecture/event-catalog.md)) |
| **Owletly ops** (`ops`, `apps/ops`) | Everything in §2.2 and more: manifest-driven modules, settings, flags, actions, kill switches with per-port refusal, tenants and enablement, jobs, outbox replay, audit, incidents, maintenance mode, KB viewer, system status ([overview §10.5](../architecture/overview.md)) | BUG-0131 (audit retention, BUG-0132, and the tenant-creation crash window, BUG-0133, closed 2026-12-12) |
| **owlERP · Books** (`books`) | BD chart, journals, immutable balanced ledger, multi-currency with fixed document rates, VAT, invoices, credit notes, vendor bills, payments and allocations, bank statement import and reconciliation, period locks, automatic postings from sales, stock and shield events, reports | Mushak 6.3 print format and BIN capture beyond the `mushak_code` field; courier remittance auto-matching rules; realised FX gain / loss review |
| **owlERP · Stock** (`stock`) | Catalog with variants, seasonal wrap-around pricing and event overlays (EXCLUDE constraint), reservations with TTL, double-entry stock moves, lots, reorder rules and draft POs, purchasing and receipts, season-starting alerts, hybrid search (pgvector, hash embeddings) | Barcode / QR pick and pack, HNSW index, e5 embeddings by default |
| **owlKEEPER** (`crm`, `sales`, `closer`, `checkout`) | Contacts, merges, segments, pipeline and deals; the binding order state machine with returns; unified inbox, AI agent, quick replies, broadcasts, hand-off, "Try the agent" sandbox; signed checkout links and mobile checkout | Live Meta traffic; voice-note STT; agent performance reports; Bengali UI coverage not audited |
| **owlERP · Order risk** (`shield`) | SRS-2 with all spec vectors, verification state machine, voice-call escalation, advance fee through bKash / Nagad adapters, courier booking, tracking and settlement, local and **network** ledgers (HMAC keys, `SECURITY DEFINER` only), blacklist moderation | Calibration dashboard and weekly job (`shield.calibration.snapshot_computed` is still `planned`), contest flow, consent and data-sharing wording, R-SRS-01 decision, BUG-0189 (simulate bypassed give-to-get) |
| **owlLIVE** (`live`) | Sessions, code parser (Bengali and Latin digits), timed locks, one checkout link per comment, auto-release, SSE control room | Meta live webhooks against a real page, host overlay |
| **owlERP · Profit** (`pulse`) | Ad hierarchy and spend sync (simulator and Meta adapter), attribution, order economics, daily KPIs, alerts | Delivered-ROAS by campaign on live data; profit is read from source events plus costs, not from `books.journal_entry.posted` |
| **owlXR** (`try`) · **owlKEEPER · Games and vouchers** (`play`) | try: assets, share links, viewer pages, analytics. play: campaigns, odds, spin and scratch pages, vouchers redeemed in checkout and closer | try WebAR (H2); play festival templates (H1) |
| **owletly-brain** | `understand`, `reply`, `embed`, `voice/script`; offline deterministic path; guardrail; Claude optional | STT / TTS providers, image embeddings |
| **Surfaces** | `apps/console`, `apps/ops`, `apps/checkout`, `packages/ui`, `packages/sdk` | Accessibility findings BUG-0271 and BUG-0373; PWA push (H1) |

**Exit criteria status (§2.5).**

| # | Status | Evidence and gap |
|---|---|---|
| G1 golden path as one automated test | **Open** | Every leg runs in module integration tests against simulators, but no single end-to-end test spans chat to ledger; a black-box suite (`services/core/e2e`, `make e2e`) is being built on 2026-12-01 and does not compile yet |
| G2 quality bar | **Partly evidenced** | Verified 2026-12-01: `gofmt` clean, `ruff` check and format clean, pytest 432 tests pass, vitest 290 tests pass (sdk 46, ui 66, checkout 42, console 119, ops 17), 812 top-level Go test functions (805 under `internal/`, 7 in the in-progress `e2e/` package); `go vet` reports only the in-progress `e2e` package. `tsc` and `vite build` were not re-run for this update (BUG-0272 notes a console typecheck failure from parallel work) |
| G3 tenant isolation | **Met per module** | `TestRLSTenantIsolation` in the platform, and isolation tests in checkout, sales, shield, stock, crm and closer. A single sweep over all 127 tables does not exist |
| G4 ledger invariants | **Met** | `TestBalanceTriggerRejectsUnbalancedEntryAtCommit`, `TestPostedEntriesAreImmutable`, balance and split tests; integration tests rather than randomised property tests |
| G5 pricing | **Met** | stock `pricing_test.go` (wrap-around, overlap, precedence) in Asia/Dhaka |
| G6 order state machine | **Met** | sales `domain_test.go` and transition integration tests |
| G7 SRS-2 vectors | **Met** | `TestSRS2Vectors` reproduces every row of fraud-scoring.md §7 |
| G8 AI guardrail | **Met on the offline path** | brain tests (reply guardrail, 147 tests); the Claude path is not exercised in CI |
| G9 operability | **Met** | ops integration tests: manifest rendering, audited settings, kill switch (guard snapshot TTL 5 s), job retry, outbox replay |
| G10 accessibility | **Open** | UI review passes fixed many findings; BUG-0271 (focus rings below 3:1) and BUG-0373 (dark-mode wordmark) remain open |
| G11 knowledge base | **Met with gaps** | module documents for 12 modules, reconciled event catalog and data model, 20 accepted ADRs plus ADR-0021 (proposed), seven runbooks, bug log; **missing**: `identity.md`; `scripts/kb-lint` not built |
| G12 performance smoke | **Open** | no benchmark exists in the repository; SLOs remain targets |

**Honest gaps at the gate** (as in §2.6, updated): every external integration is still a simulator or an adapter proven only against
local fakes; the network ledger holds simulated data only; **production deployment is blocked by BUG-0015**; no Mushak 6.3 print,
no speech-to-text, no external penetration test; SRS-2 runs on uncalibrated defaults.

---

## 3. Horizon 1: launch in Bangladesh

### 3.1 Outcomes

1. Real merchants run real orders on live Meta, courier, wallet and telephony rails.
2. We **prove the wedge**: a measured drop in refusals and faster replies on a pilot cohort, shown in money from the ledger.
3. Owletly is legally and operationally ready for paying customers: the PDPO programme, security baseline and support.

### 3.2 Scope

| Track | Deliverables |
|---|---|
| **Live rails** | Messenger, Instagram DM and WhatsApp Cloud API; private replies and live-comment webhooks; Steadfast, Pathao and RedX adapters; bKash tokenised checkout and Nagad; a licensed telephony partner with Bengali text-to-speech; Meta Marketing API spend; CTWA and CTM referral capture |
| **closer** | Voice-note understanding (Bengali speech-to-text); saved replies; agent performance; Bengali UI complete |
| **shield** | Network ledger live **with consent** (give-to-get, merchant data-sharing agreement, shopper notice); calibration dashboard (weekly Brier score, reliability diagram); contest flow; a decision on R-SRS-01 ([evaluation §5.4](evaluation-v1.md)) |
| **books** | Mushak 6.3 invoice fields and BIN capture; **courier COD-remittance and wallet-settlement auto-matching**; bank statement import; period close |
| **stock** | Mobile barcode and QR pick and pack; returns restock flow; season-start alerts |
| **live / play / pulse** | Live host overlay; festival campaign templates (Eid, Boishakh, 11.11); delivered ROAS by campaign |
| **Platform** | MFA for owners and operators; outbound webhooks (**built in v0.6**, §3.8); installable PWA with push; full data export; importers (Excel, Shopify, WooCommerce, Odoo — Shopify and WooCommerce **live sync built in v0.6**, simulator only, §3.8; [competitive analysis §6](competitive-analysis-odoo.md)); Bangladesh-hosted deployment option |
| **Trust** | PDPO programme (records of processing, DPIA for the network ledger, data-subject request flows, retention schedule, breach runbook, processor agreement), finished before the transition ends (about May 2027, *confirm with counsel*); external penetration test; responsible-disclosure policy |
| **Payments** *(added 2026-12-01, founders' request; [ADR-0021](../adr/0021-payment-providers.md), **Accepted 2026-12-01; built in simulator and fake-provider mode on 2026-12-02, live traffic gated**, status in §3.6)* | A general `payment` integration kind and `payments.Provider` port (authorise, capture, refund, void, signed webhooks, idempotency, 3-D Secure through hosted pages, settlement and gateway fees posted to books, multi-currency), with **rails selected by country pack**: **Bangladesh via bKash** (cash on delivery stays the default at checkout) and **the rest of the world via international processors** (Stripe first). **Flow A** platform billing in a new `billing` module (Bangladesh: bKash invoices into the team's bKash merchant account, held by patiHash; international: Stripe Billing on the team's Stripe account, held by Lumetrix); **Flow B** shopper checkout payments in a new `payments` module with merchant-owned credentials (merchants' own bKash in Bangladesh; Stripe Connect for merchants in Stripe-supported countries; more processors per country pack). No card payments for Bangladeshi shoppers at launch (a BD card gateway can be added later as one adapter; **2026-12-03: built as a dormant contingency, off until an operator switches it on if bKash or Nagad rejects Owletly**, §3.6). SAQ A only: Owletly never touches a card number; ops per-tenant provider enablement, masked credentials, kill switch. Blocked on counsel items (cross-border indirect tax per rail, revenue attribution across the team's two settlement accounts, bKash terms for subscription collection). **Follow-up of 2026-12-02 (v0.3, [ADR-0022](../adr/0022-tax-per-market-country-locked.md), built):** tax per market locked to the workspace's country (Bangladesh VAT, Australian GST, an explicit unconfigured regime), Owletly's own revenue per holder entity and settlement account, Bangladeshi law researched into country-locked configuration ([`kb/legal/`](../legal/README.md)), shield's advance fee on `payments`, and **Nagad as a first-class Bangladesh provider next to bKash** (founders' decision) |
| **Branches and POS** *(moved from Horizon 2 on 2026-12-25: the founder's public beta with every feature, [beta plan](beta-plan.md) track B, [ADR-0029](../adr/0029-branches-branch-scoped-roles-and-pos.md))* | **Branches** as a dimension of orders, stock operations and the ledger, with a branch filter on profit and the P&L; **branch-scoped roles** (`cashier`, `branch_manager`); **owlERP POS** (module `pos`): registers, cash sessions, counter sales that are sales orders (one stock, one ledger), returns, an offline-first till on Android, tablets and Chrome that replays its queue in order and flags an oversell (D-1680), barcodes, ESC/POS printing, receipts with the Mushak-6.3 fields; counter payments **record-only** against the merchant's own bKash QR or card terminal (D-587, D-1679; Nagad built and off, D-1120); branch transfers through transit and branch prices and promotions (behind flags); POS outlets counted for billing (warn-first). **No fiscal device** in the beta (D-1689): the [retail VAT question pack](../legal/research/retail-vat-and-efd.md) decides whether an EFD/SDC adapter (8-10 days) follows. Status: built on `feat/beta-pos` (B1-B9) |
| **Autopilot** *(added on 2026-12-25: the founder's public beta with every feature, [beta plan](beta-plan.md) track C, [ADR-0030](../adr/0030-agent-runtime-and-owner-policies.md))* | **owlKEEPER · Autopilot** (module `pilot`): the suite runs parts of the business for the owner — confirming orders, booking couriers, sending reorder purchase orders, publishing approved listings — only through a **closed catalogue** of seven existing commands, as the workspace's agent principal (`pilot@<workspace>`, audited as `agent`), within **owner policies** per action and branch (off, dry run, suggest, ask first, act; limits and quiet hours); **every action ships off** and acts on its own only after seven dry-run days (D-1681); approvals by email and SMS with a signed link, money out above Tk 5,000 only with two-step login; a daily digest with a one-tap stop, an anomaly stop and an actions red team as a live gate; **no token per autopilot action**, the approvals inbox on every plan, acting on its own on ERP and above. The flag `pilot.enabled` is **off at launch**. WhatsApp approvals and web push follow the beta. Status: built on `feat/beta-pilot` (C1-C10) |
| **Go-to-market** | 20 design-partner merchants *(hyp.)* → private pilot → BD general availability; courier and wallet partnerships; Meta Business Partner application; RTO report as the sales asset |

### 3.3 H1 exit criteria *(targets are hypotheses, set before the pilot starts)*

| # | Criterion | Target | Floor (below this, re-plan) |
|---|---|---|---|
| H1-1 | Paying tenants | ≥ 200 | ≥ 100 |
| H1-2 | Relative refusal/RTO reduction for the shield cohort vs each tenant's pre-owletly baseline (≥ 30 tenants with ≥ 90 days of data) | −30% | −15% |
| H1-3 | AI containment (conversations resolved without a human) | ≥ 60% | ≥ 40% |
| H1-4 | First-response time p50 | ≤ 10 s | ≤ 60 s |
| H1-5 | Core API availability, trailing 60 days | 99.9% | 99.5% |
| H1-6 | SRS-2 Brier skill score against a base-rate predictor | > 0 and improving | > 0 |
| H1-7 | Activation: first delivered order within 7 days | ≥ 60% | ≥ 40% |
| H1-8 | Monthly logo churn | < 3% | < 5% |
| H1-9 | Open S1 security or privacy findings | 0 | 0 (hard gate) |
| H1-10 | PDPO controls reviewed by counsel | Done | Done (hard gate) |

### 3.4 External dependencies and lead times

Each starts on **day one of H1** (or earlier) because none is in our control. Lead times are estimates.

| Dependency | Needed for | Lead time *(est.)* | Fallback while waiting |
|---|---|---|---|
| Meta Business verification, app review (messaging and Instagram permissions), WhatsApp Business Account | closer, live, pulse | 2–8 weeks; repeated per new permission | Simulators; a small set of test pages |
| bKash merchant onboarding (tokenised checkout) | shield advance fee | 4–8 weeks | Simulator; manual "advance received" with audit |
| Nagad merchant API for merchants' own accounts, **and a Nagad merchant account for patiHash** (Owletly's own subscriptions; founders, 2026-12-02: Nagad is first-class next to bKash). **Nagad's merchant terms, fees, limits and refund rules are not researched** | shield advance fee, checkout, Payments Flow A | 4–12 weeks | bKash only |
| Courier API keys (Steadfast, Pathao, RedX) | shield booking and tracking | Days to weeks | Simulator; CSV booking export |
| bKash merchant set-up for platform subscriptions (team account held by patiHash; recurring / agreement terms) | Payments Flow A, Bangladesh | 2–8 weeks | Manual bKash invoice links; ops-managed plan |
| Stripe set-up on the team's Stripe account (held by Lumetrix): Billing, Connect, acceptable-use review, tax set-up | Payments Flow A and B, international | 2–8 weeks | Stripe test mode; manual invoicing |
| Counsel: cross-border indirect tax per rail, revenue attribution across the two settlement accounts, bKash subscription terms ([ADR-0021](../adr/0021-payment-providers.md) open items) | Payments, billing | 4–8 weeks | Billing stays operator-managed in ops (`platform.tenants.plan`) |
| **Only if bKash or Nagad rejects Owletly (the card contingency, D-585 / D-586):** (a) a sandbox store and written answers from **SSLCommerz** (consent for a software provider to operate a merchant's store, website review of Owletly-hosted pages, settlement and proof of delivery; [research §15](../architecture/integrations/sslcommerz.md)), and **each merchant's own** SSLCommerz application (documents, published setup fee ৳ 25,500 and 2.5 % per transaction); (b) **counsel's written clearance** for Bangladeshi businesses paying Lumetrix by card (legal Q14, Q19, Q20; decision report P1-16) | Card payments for Bangladeshi shoppers and for Bangladeshi subscriptions | **Not researched** (SSLCommerz's own onboarding is reported at 1–2 business days, unconfirmed); counsel as the row above | The contingency stays off; Bangladeshi shoppers keep cash on delivery and the working wallet; Bangladeshi merchants keep paying invoices by the wallet that works |
| **Tax advisers: a Bangladeshi VAT adviser (rate and service code for Owletly's subscription, patiHash's registration, VAT withheld at source) and an Australian registered tax agent (Lumetrix's GST and export treatment)** to review the research in [`kb/legal/`](../legal/README.md) ([ADR-0022](../adr/0022-tax-per-market-country-locked.md) gates G1 to G7) | Live tax invoices, filing, a new country's regime | 2–6 weeks per country *(est.)* | Tax is computed from sourced, unverified configuration in simulator mode; billing can issue plain "Invoice" documents (`tax_registered: false`) |
| Courier **customer-history data terms** (contractual, with consent wording) | SRS-2 courier telemetry | Months, and may never be granted | Owletly's own network ledger and merchant-local history ([PRD v2 R2](prd-v2.md)) |
| Telephony partner (licensed gateway, Bengali TTS, calling rules) | Voice confirmation | 4–12 weeks | Manual call queue in the console |
| Counsel: PDPO, Digital Commerce Guidelines, data-sharing agreements | Network ledger, advance fees | 4–8 weeks | Network ledger stays merchant-local only |
| Trademark search in Bangladesh (DPDT) and target markets | Brand at GA | 4–12 weeks | Descriptor lock-ups ([brand guidelines §12](../brand/brand-guidelines.md)) |
| **Owletly connect platform approvals** ([ADR-0025](../adr/0025-owletly-connect-commerce-platforms.md) §3, founders' questions F-1 to F-6): Shopify Partner app and review, billing model and protected customer data (F-1); Meta App Review (Advanced Access), Business Verification and Tech Provider for WhatsApp (F-2); Amazon Solution Provider Portal and PII roles (F-3); Daraz Open Platform ISV approval (F-4); Google OAuth app verification and the merchant-domain landing page (F-5); Whop app approval (F-6); AliExpress Open Platform app | Selling channels, Meta one-click connect, catalogs, sourcing | 2–12 weeks each; Meta repeated per permission | The commerce simulator; Meta's pasted-token fallback; CSV import / export |
| Bangladesh hosting partner | Residency option | 8–16 weeks | Nearest-region cloud ([PRD v2 §8.5](prd-v2.md)) |

### 3.5 Where H1 starts from (status at 2026-12-01)

Nothing in H1 has started in the sense of the gate: **no paying tenant, no real Meta, courier, wallet or telephony traffic, no pilot**.
Genesis left these foundations in place and these gaps open.

| Track | Already in place from Genesis | Open |
|---|---|---|
| Live rails | Adapters exist for Steadfast, Pathao, RedX, bKash, Nagad, a generic telephony gateway, Meta Graph (Messenger, Instagram, WhatsApp) and the Meta Marketing API, each tested against local fake servers; referral capture is parsed (`closer.conversation.attributed`) | partner onboarding (§3.4), a recorded sandbox run per adapter, Bengali TTS and STT |
| closer | quick replies, hand-off, broadcasts, "Try the agent" sandbox | voice notes, agent performance, Bengali UI audit |
| shield | network tables and functions, give-to-get, k-threshold, blacklist moderation | consent and data-sharing wording, calibration dashboard, contest flow, BUG-0189 |
| books | `mushak_code` on taxes, bank statement import and reconciliation, period locks | Mushak 6.3 print, BIN capture, COD-remittance auto-match rules |
| stock | bulk product import, season alerts | barcode and QR pick and pack |
| live / play / pulse | the engines and simulators | host overlay, festival templates, delivered ROAS on live data |
| Platform | settings, flags, audit, maintenance, KB viewer | MFA, outbound webhooks, PWA push, full data export, importers, Bangladesh-hosted option, BUG-0015 (production role) |
| Trust | RLS everywhere, HMAC phones, signed links, webhook verification, masked secrets, 373 logged bugs with adversarial review rounds | PDPO programme, penetration test, disclosure policy |
| Payments | **Built since 2026-12-02** (§3.6): the `payment` kind with bKash, Nagad and Stripe adapters and simulators, the `payments` and `billing` modules, country-pack rails, pay-first checkout, books and pulse integration, ops views, **shield's advance fee on `payments`**, **country-locked tax per market**, **revenue per holder entity and settlement account** | live traffic: counsel items, a recorded sandbox run per adapter, the go-live switches; adviser verification of every tax value |

### 3.6 Payments track: status at 2026-12-03 (built versus gated)

[ADR-0021](../adr/0021-payment-providers.md) was accepted by the founders on 2026-12-01 and built the next day **for simulator mode and against HTTP fakes of the providers**. "Built" below means
implemented, tested and demonstrable from the seeded tenant; it does **not** mean live. No payment, subscription or payout has touched a real provider, and no sandbox or test-mode run is recorded.
Evidence and the per-item Confirmation status: [ADR-0021 implementation status](../adr/0021-payment-providers.md) and its v0.3 note; procedures: [payments runbook](../runbooks/payments.md) and [tax runbook](../runbooks/tax.md); numbers: [changelog v0.2 and v0.3](../changelog.md). The v0.3 follow-up (tax, revenue, advance fee, Nagad) and the v0.4 follow-up (the Bangladesh card contingency, built dormant on 2026-12-03) are in the rows marked below.

| Item (Payments row of §3.2) | Status | Notes |
|---|---|---|
| `payment` integration kind, `Provider` port with capability flags, idempotency keys, simulator | **Built** | contract tests per behaviour; the hub never builds a live client in simulator mode |
| bKash adapter (re-homed from `wallet`), unsigned callbacks pulled to verify | **Built, fake-tested** | no void, no payout API, no recurring (a pay link per cycle); sandbox run open |
| Stripe adapter: hosted Checkout (SAQ A), Billing, Connect onboarding of the merchant's **own full Stripe account** (Standard-equivalent since 2026-12-03, D-587; Express was replaced because it makes the platform liable for losses), no application fee, refunds, payouts, disputes, signed webhooks | **Built, fake-tested** | an `httptest` fake of Stripe's HTTP API; Stripe test mode never run (including the Standard controller request); no SDK |
| Rails by country pack (`BD` → bKash and Nagad, cash on delivery default; every other country → Stripe) | **Built** | two packs; adding a market is a pack entry plus, if needed, an adapter; Nagad first-class since 2026-12-02 (adapter built and fake-tested; **its merchant terms are not researched**) |
| **Flow B** `payments` module: merchants' own bKash in Bangladesh, Stripe Connect elsewhere, refunds, chargebacks, settlements | **Built** | merchant is merchant of record; Owletly never holds money |
| Pay-first checkout (draft order, stock hold, hosted page, confirm on capture, retry, cash-on-delivery fallback) | **Built** | shield approves fully paid orders as PREPAID |
| Posting to books (clearing, refunds, chargebacks, payouts with fees) and real fees in pulse | **Built** | scenario-tested; a randomised ledger property test is still owed |
| **Flow A** `billing` module: plans, trial, gapless invoices, bKash or Nagad pay links and Stripe Billing, dunning, suspension through `tenant_suspended`, entitlements | **Built** | prices for non-Bangladesh markets are placeholders; tax is computed since v0.3 (next rows) |
| Ops: per-tenant provider enablement and readiness, masked credentials, per-provider kill flags, billing actions, MRR | **Built** | **auto-drafted incident on provider error rate: not built** |
| SAQ A evidence in code (no card field in any app, no card number in logs or settings) | **Built** | confirmation by a QSA is a counsel item |
| Recorded sandbox run per adapter (bKash sandbox, **SSLCommerz sandbox**, Stripe test mode) | **Open** | the procedure is [runbook §9](../runbooks/payments.md); blocks every live switch |
| Counsel items: indirect tax and invoice issuer per rail, revenue attribution across the two settlement accounts, bKash terms, licensing, PCI, chargeback liability | **Open (gating)** | listed in the ADR; lead times in §3.4 |
| Live enablement per rail (credential mode, `payments.live_mode` / `billing.live_mode`, `live_enabled`) | **Gated, all off** | order: Stripe platform keys, one internal merchant, then widen ([runbook §5](../runbooks/payments.md)) |
| Migrate shield's advance fee to `payments`; retire the `wallet` kind | **Built 2026-12-02; the wallet kind is deprecated, not retired** | ADR-0021 staged plan step 4; in-flight wallet advances finish on the old path until `shield.migrate_advance_payments` has moved them |
| **Tax per market, country-locked** ([ADR-0022](../adr/0022-tax-per-market-country-locked.md)): `taxpack` regimes for Bangladesh and Australia, an explicit unconfigured regime, the lock in the API, the settings schema and the database; books, sales, checkout and billing follow it | **Built (v0.3), every value unverified by an adviser** | other countries compute no tax; stored books codes are not migrated on a rate change; a country change is not guarded |
| **Revenue per holder entity and settlement account** (bKash · patiHash, Nagad · patiHash, Stripe · Lumetrix), net of tax, with a reporting-currency total and VAT / GST summary for filing support | **Built (v0.3)** | ops Revenue and Tax pages and CSV; the converted total is a management view; entity attribution is counsel item G4 |
| Bangladeshi law and the bKash terms researched into configuration ([`kb/legal/`](../legal/README.md)): advance-fee rules, VAT, bKash subscription and refund terms | **Researched and encoded; not reviewed by counsel** | shield's rules are country-locked settings; bKash auto-debit stays off (a pay link per cycle) |
| Tax-adviser review of every rate and rule; Nagad merchant terms | **Open (gating live tax invoices)** | [ADR-0022](../adr/0022-tax-per-market-country-locked.md) gates G1 to G7; [`runbooks/tax.md`](../runbooks/tax.md) §10 |
| **Bangladesh card contingency, shopper side (Flow B; v0.4, D-585 / D-586):** SSLCommerz on the merchant's own store, Visa / Mastercard (and the wallets it carries) at checkout and on shield's advance page, flag `payments.bd_card_contingency` | **Built, dormant (off by default); fake-tested; never run against SSLCommerz's sandbox** | [`sslcommerz.md`](../architecture/integrations/sslcommerz.md), [`modules/payments.md`](../architecture/modules/payments.md) §14, runbook §3.2; the merchant applies to SSLCommerz itself; live needs the sandbox run and counsel |
| **Bangladesh card contingency, subscription side (Flow A; v0.4):** a Bangladeshi merchant pays Owletly by Visa / Mastercard through Stripe Billing on Lumetrix's account (the subscription moves to that rail, USD, AU GST export only with evidence), flag `billing.bd_card_contingency`, counsel gate in code | **Built, dormant; fake-tested; never run in Stripe test mode** | [`stripe-bd-cardholders.md`](../architecture/integrations/stripe-bd-cardholders.md), [`modules/billing.md`](../architecture/modules/billing.md) §3.10, runbook §10.5; supersedes D-508 only while the switch is on |
| **Ops "Bangladesh contingency" panel** (ops → Payments): every switch on one page, the counsel gate, a per-workspace pilot, guided procedures; console screens (Plan & billing → "Pay by card", Payments → Providers → SSLCommerz); checkout and advance copy that says who is paid | **Built** | `GET /ops/v1/payments/contingency`; runbook §3.3 |
| **Owletly's role as software, not a payment party** (D-587): Standard-equivalent Stripe accounts, no application fee, shopper copy naming the owner as seller, a per-transaction fee refused (decision report P2-06) | **Built (Stripe side fake-tested only)** | [ADR-0021 v0.4 note](../adr/0021-payment-providers.md) |
| Open on the contingency | **Open (gating live use)** | counsel Q14, Q19 to Q22 and P1-16; SSLCommerz Q-S1 to Q-S7; the sandbox run (runbook §9); founders' questions in [integrations README §4](../architecture/integrations/README.md); the Owletly checkout page lacks the merchant's terms, refund policy, delivery times and consent checkbox that SSLCommerz's website review lists (research §3.3); `risk_level = 1` payments are not held for review; no dispute or settlement feed from SSLCommerz |
| Further international processors per country pack; a **second** Bangladesh card gateway (ShurjoPay, aamarPay, a bank acquirer) | **Not started / not chosen** | one adapter and one gated pack entry each; T4 itself is built as above |
| Backlog found while building | **Open** | `UpdateSubscription` for Stripe plan changes; bKash automatic renewals through Subscription Payment or Direct Charge (needs bKash enablement and terms; an agreement alone still needs the payer's PIN each cycle, BUG-0500); `payments.webhook_events` retention job; dispute evidence in the console; a console for suspended workspaces; `kid`-based rotation of `OWLETLY_LINK_SECRET` for payment links; moving payment amounts in events to `_minor` pairs or declaring the exception in the contract |

**Gate to enable a rail for real money** (all required, per rail): (1) the counsel items for that rail are closed; (2) the sandbox run for its adapter is recorded in the logbook with no open S1 or S2; for a rail that issues tax invoices, the go-live checklist of [`runbooks/tax.md`](../runbooks/tax.md) §10 (registrations entered, the rate code confirmed by an adviser) is complete;
(3) the team's accounts are set up (bKash merchant account held by patiHash; Stripe account held by Lumetrix, with Billing and Connect, acceptable-use review and tax set-up, §3.4);
(4) live webhook endpoints and secrets are in place; (5) the flag is turned on for one internal tenant first, then widened; (6) the runtime database role is fixed (BUG-0015), because production deployment is blocked.

### 3.7 Brand and owlEDU track: status at 2026-12-04 (v0.5 Owletly rebrand, built versus open)

The founders renamed the product on 2026-12-03 (D-661 to D-664, [ADR-0023](../adr/0023-rebrand-to-owletly.md)); the rename and owlEDU were built the next day on the branch
`feat/owletly-rebrand`, in simulator mode, with nothing deployed. "Built" means implemented and covered by the tests named in ADR-0023 Confirmation; the full-suite result is the build's, not asserted here.

| Item | Status | Notes |
|---|---|---|
| The owl identity: wordmark, parent mark, app icon, favicons, tokens, palette with measured contrast | **Built** | `brand/` (generated from `tokens.json`), [brand guidelines](../brand/brand-guidelines.md); the retired Sola art is in `brand/legacy-sola/` |
| The five-product family on the 16 modules, in manifests, ops and the console | **Built** | [contract §1](../architecture/00-architecture-contract.md); module ids unchanged |
| Design system: brand marks and the owl motion language (CSS and SVG only) | **Built** | [motion](../brand/motion.md); checkout critical path 98.1 KB gzipped JS against the 100 KB budget (measured 2026-12-03) |
| Merchant console, Owletly ops and checkout apps rebranded | **Built** | Shopper pages present the merchant; optional "Powered by Owletly" footer, a merchant setting, default on |
| The AI agent speaks as the shop | **Built** | `persona_name` empty means "<shop name> assistant"; owletly-brain guardrail `vendor_named` |
| **owlEDU** academy: the `edu` module, ops authoring, console academy and contextual tips, starter content in Bangla and English | **Built** | [`modules/edu.md`](../architecture/modules/edu.md). Open: an owner's team progress view, images in lessons, a native-speaker review of the Bangla starter text |
| Docs: KB, README, runbooks, event catalog, data model | **Built** | Dated records keep the former name Sola with a note |
| Internal identifiers (Go module path, schemas, `OWLETLY_*`, `@owletly/*`, subjects, headers, service names) | **Renamed** 2026-12-04 | [ADR-0024](../adr/0024-full-rename-to-owletly.md) (D-738); dated records keep the old name |
| Trademark clearance for "owletly" and the five product names (Bangladesh classes 9, 35, 42), domains and handles | **Open** | Founders and counsel; see the founders' questions Q76 onward |
| The two Word files at the repository root | **Done** 2026-12-05 (BUG-0650) | The Word edition of PRD v2 is regenerated from the Markdown as `owletly PRD v2.docx` by `kb/product/tools/prd_docx.py` (the hand-made `Project SOLA PRD v2.docx` was removed); `Project SOLA Draft.docx`, the founders' original input, stays as the dated record under the former name ([ADR-0024](../adr/0024-full-rename-to-owletly.md)) |
| Mono-ink logo variants for thermal receipts and labels; a custom-drawn wordmark | **Open** | [brand guidelines §12](../brand/brand-guidelines.md) |

### 3.8 Owletly connect track: status at 2026-12-05 (v0.6, built versus gated)

The founders asked on 2026-12-04 for integration with "any business platform" (D-739, [ADR-0025](../adr/0025-owletly-connect-commerce-platforms.md)). It was built
in five build-and-review runs on the branch `feat/owletly-connect`, **in simulator mode**, with nothing deployed and no call to any real platform. As built:
[`overview.md` §10.11](../architecture/overview.md), [`modules/connect.md`](../architecture/modules/connect.md).

| Item | Status | Notes |
|---|---|---|
| `connect` module, `commerce` integration kind, the vault (sealed tokens and secrets everywhere) | **Built** | 17th module; one simulator plays every platform end to end |
| Shopify, WooCommerce, Daraz, Amazon, Whop, Google Merchant, Meta catalog, AliExpress sourcing adapters | **Built, dormant** | Contract-tested against recorded official shapes; live per platform behind `connect.<platform>.enabled` once its gate (F-1 to F-6) clears |
| One stock pool pushed to every channel; oversell guard; channel-held (FBA / FBD) listings | **Built** | |
| Channel orders imported once into sales; channel tax, fees, COD collected by Daraz, partial refunds, cancelled lines, marketplace-facilitator tax | **Built** | Owletly records channel money, never holds it (D-587) |
| Payouts and clearing accounts in books; the clearing view; manual settlement | **Built** | |
| Channel fulfilment: ready to ship (Daraz), tracking pushed back and caught up after outages | **Built** | |
| Privacy: disconnect erasure, Shopify compliance webhooks (also after a disconnect), Amazon 30-day buyer-data retention | **Built** | Not reviewed by counsel |
| Meta one-click connect (Pages, Instagram, WhatsApp Embedded Signup v4), data deletion callback, Conversions API | **Built, dormant** | Gate F-2. Since 2026-12-05 a version guard refuses unknown or expired Graph and Marketing API versions in settings and warns 90, 30 and 7 days before a version in use expires ([`meta.md`](../architecture/integrations/meta.md) §2); moving the pin each year stays a manual step |
| Open platform: scoped API keys, signed outbound webhooks, MCP server for the owner's AI assistant, AI listing writer | **Built** | No OAuth for `/mcp` yet (Claude.ai web connectors need a bridge) |
| Console *Apps & channels* and *Developer*; ops connect pages and reads; the ops connection drawer retries dead jobs, replays dead webhooks and lists or dismisses failed imports | **Built** | |
| Security review fixes: consent binding of connect callbacks, keys cannot mint broader keys, secrets never replayed by idempotency, dev-only exceptions | **Built** | [`security.md`](../architecture/security.md) §3.6, §3.7 |
| Response headers for the three web apps (CSP with `frame-ancestors`, opener policy, HSTS), rendered for each kind of host from one source (`deploy/web/`) | **Built** 2026-12-05 | [`runbooks/web-hosting.md`](../runbooks/web-hosting.md); the production host is not chosen yet (founders' question) |
| Shopify App Store install and embedded token exchange; Amazon notifications; FBA as a channel warehouse; autopilot rules; orders a channel raises after import; a Whop fee kept on a refunded order; OAuth for `/mcp`; the deploy order for sales' `source` keys (BUG-0657) | **Open** | [`modules/connect.md`](../architecture/modules/connect.md) §13 |
| Live runs against each platform | **Gated** | F-1 to F-6 (founders), §3.4 |

---

## 4. Horizon 2: the suite and a second market

### 4.1 Outcomes

1. Owletly becomes the system of record for omnichannel SMEs (ICP-2), not only for social sellers.
2. Shield moves from rules plus a prior to a **learned model** with the same explainability.
3. A **second country** goes live through a country pack, with no fork ([ADR-0019](../adr/0019-country-packs.md)).

### 4.2 Scope (each product starts only when its PRD v2 §7 entry criterion is met)

| Track | Deliverables | Entry criterion |
|---|---|---|
| **Procure** | RFQs, vendor quotes and bills, three-way match, landed cost, supplier scorecards | ≥ 30% of ICP-2 tenants raising POs in stock |
| ~~**POS**~~ | **Moved to Horizon 1 on 2026-12-25** (§3.2, "Branches and POS"): offline-tolerant point of sale on shared stock and books, counter payments record-only against the merchant's own bKash QR (Nagad held, D-1120). What stays here: a fiscal-device adapter only if the retail VAT research makes it necessary, and customer-facing displays and kiosk mode | ~~≥ 100 ICP-2 tenants with a physical outlet~~ (waived by the founder's public-beta scope, 2026-12-22) |
| **Desk** | Helpdesk on the closer inbox: tickets, SLAs, returns and exchanges, CSAT | Post-purchase intents > 25% of conversations |
| **Flow** | No-code triggers → conditions → actions over the event catalog, with dry run (the beta's autopilot, §3.2, is not Flow: a closed catalogue of reviewed commands with deterministic rules; Flow would let the owner compose their own) | Event catalog stable for two quarters |
| **shield SRS-3** | Gradient-boosted model with SHAP-style reason codes; must beat SRS-2 on held-out Brier score and ECE | ≥ 50,000 labelled outcomes ([fraud-scoring.md](../architecture/fraud-scoring.md) §11) |
| **closer / pulse** | Image search; policy-compliant re-engagement; Conversions API feedback of *delivered* events; cohort LTV | — |
| **try** | Browser WebAR face and wrist try-on | H1 data shows try-on sessions improve conversion or returns |
| **books / stock** | Mushak 9.1 return pack; fixed assets; budgets; consolidation; multi-warehouse transfers (branch-to-branch transfers through transit were built in Horizon 1, beta B6); forecasting | — |
| **Platform** | Custom roles; tamper-evident audit export; marketplace and SDK **preview**; native mobile shells; Odoo **coexistence bridge**; read replicas and partitioning | — |
| **Second country pack** | Pakistan *or* Egypt, chosen in Q3 2027 by the [PRD v2 §11](prd-v2.md) scoring | Pack-readiness checklist ([PRD v2 §11](prd-v2.md)) |

### 4.3 H2 exit criteria *(hyp.)*

- Net revenue retention ≥ 110%. Suite attach (≥ 3 products) ≥ 40%.
- SRS-3 adopted by ADR **or** a documented decision to stay on SRS-2.
- The second country pack has ≥ 50 paying tenants with the same RTO-reduction method applied.
- At least two H2 suite products each reach their own adoption KPI.

### 4.4 Status at 2026-12-01

**Not started.** Genesis laid only these foundations: country-pack structure (ADR-0019) with the Bangladesh pack, the stable event
catalog (123 types) that **flow** will need, an SDK and manifest-driven ops (the base of the marketplace preview), and `try` assets
(the base of WebAR). No H2 product has met its entry criterion.

---

## 5. Horizon 3: the platform

### 5.1 Scope

- **Studio**: custom fields, views, reports and approval steps without code.
- **People** (HR, attendance, payroll with Bangladesh rules, agent and host commissions), **Make** (light and
  made-to-order manufacturing) and **Projects**, each behind its entry criterion.
- **Marketplace GA**: partner SDK, app manifest, review and revenue share.
- **Scale and residency**: cell-based architecture (tenant shards per region), dedicated-database tier, supported on-premise.
- **More country packs**: MENA, SEA and Africa candidates; cross-country shield networks under each pack's consent rules.
- **The open-source decision executed** ([competitive analysis §7](competitive-analysis-odoo.md), Q1).

### 5.2 H3 exit criteria *(hyp.)*

- At least 25% of new tenants install one or more marketplace apps.
- At least three country packs live.
- Partners deliver at least 30% of new ARR.

### 5.3 Status at 2026-12-01

**Not started.** No work or design beyond the open-source question in the competitive analysis.

---

## 6. Where each v1 promise lands

| PRD v1 element (phase) | v2 home | When |
|---|---|---|
| Courier history and fraud scoring (Phase 1) | shield, SRS-2 | **Genesis** (simulated) → H1 (live) |
| Bengali AI voice confirmation (Phase 1) | shield verification | Genesis script and simulator → H1 telephony |
| bKash and Nagad advance delivery fee (Phase 1) | shield advance-fee gateway, posted to books | Genesis simulator → H1 live |
| Omnichannel NLP agent (Phase 2) | closer and owletly-brain | Genesis (simulated channels) → H1 live; voice notes H1; images H2 |
| Seasonal catalog and dual pricing (Phase 2) | stock pricing | **Genesis** |
| Mobile order landing page and courier booking sync (Phase 2) | checkout; shield courier booking | **Genesis** |
| Live stream code parser and stock reservation (Phase 3) | live and stock reservations | **Genesis** (simulated) → H1 live |
| Ad attribution and net realised profit (Phase 3) | pulse, read from the books ledger | Genesis (simulated spend) → H1 live |
| WebAR try-on and 3D viewers (Phase 4) | try | 3D/360 links in Genesis → WebAR in H2, gated |
| Spin-the-wheel and scratch cards (Phase 4) | play | **Genesis** foundations → H1 templates |
| Core ERP: ledger, inventory, invoicing (Module A, never phased) | books, stock, sales | **Genesis** |
| *Not in v1:* ops control plane, tenancy, audit, observability, importers, compliance | Owletly ops and the parent platform | Genesis (ops, tenancy, audit) → H1 (importers, PDPO) |
| *New 2026-12-01:* card and gateway payments, platform subscription billing (Stripe, bKash, Visa, Mastercard) | `payments` and `billing` modules, [ADR-0021](../adr/0021-payment-providers.md) (accepted) | **built in simulator mode 2026-12-02**; live in H1 behind the gate (Payments track, §3.2, §3.6) |

*As of 2026-12-01 every "Genesis" cell above is delivered (simulated where marked); no "H1" cell has started.*

---

## 7. Scope valves: what we cut first, and what we never cut

If a gate is at risk, we cut in this order and record each cut in the decision log:

1. try: the 3D/360 viewer becomes a plain image gallery link.
2. play: scratch cards (spin-the-wheel stays).
3. pulse: trend charts (the net-realised-profit tile stays).
4. live: waitlists (holds and auto-release stay).
5. stock: lots and serials (reservations stay).

**Never cut:** RLS tenant isolation · ledger balance and immutability · outbox and idempotent consumers · audit log · shield reason
codes and the override audit · signed, expiring public links · webhook signature verification · the AI price and stock guardrail.

## 8. Governance

- **Gate reviews** are run by the founders with product, platform and shield owners. Evidence for every criterion is linked from the
  gate record in `kb/decisions/decision-log.md`.
- A missed **floor** in §3.3 triggers a re-plan, not a quiet date slip.
- Every roadmap change that alters scope, sequencing or a gate is a decision-log entry. Changes that alter the architecture also need an ADR.
