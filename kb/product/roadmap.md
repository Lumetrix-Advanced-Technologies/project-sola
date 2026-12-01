# Sola roadmap: Genesis v0.1 and the Horizons

> **Status:** Accepted · **Owner:** Product strategy · **Date:** 2026-11-18 · **Review:** monthly, and at every horizon gate
> **Related:** [PRD v2](prd-v2.md) · [evaluation of v1](evaluation-v1.md) · [competitive analysis](competitive-analysis-odoo.md) ·
> [glossary](glossary.md) · [architecture contract](../architecture/00-architecture-contract.md) · [architecture overview](../architecture/overview.md)
> **Conventions:** *(hyp.)* marks a target or date to validate, and *(est.)* marks an estimate. Horizons are gated by **exit criteria, not
> dates**. The calendar windows are planning hypotheses. Changes to this roadmap are recorded in `kb/decisions/decision-log.md`.

---

## 1. The shape of the plan

Sola is sequenced in four stages. Each one has to earn the next.

| Stage | Name | Question it answers | Window *(hyp.)* | Gate |
|---|---|---|---|---|
| **Genesis v0.1** | *The spine* | Can one event spine carry an order from the first chat message to the last ledger line, safely and operably, for every product in the family? | Nov 2026 – Feb 2027 | §2.5 exit criteria |
| **Horizon 1** | *Launch in Bangladesh* | Will merchants pay for measurably fewer refusals and faster replies on live Meta, courier and wallet rails? | Feb – Oct 2027 | §3.3 exit criteria |
| **Horizon 2** | *The suite and a second market* | Does the spine let us add breadth (procure, pos, desk, flow) and a second country faster than Odoo can add conversation and COD? | Q4 2027 – Q4 2028 | §4.3 exit criteria |
| **Horizon 3** | *The platform* | Can partners and customers build on Sola (studio, marketplace), and can a country pack open a market without a fork? | 2029 onward | §5.2 exit criteria |

```mermaid
gantt
  title Sola sequencing (windows are hypotheses; gates are exit criteria)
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
  BD general availability                    :milestone, 2027-08, 0d
  H1 gate                                    :milestone, 2027-10, 0d
  section Horizon 2
  procure, pos, desk, flow, SRS-3            :h2a, 2027-10, 2028-10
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

## 2. Genesis v0.1: the spine (in build)

**Status on 2026-11-18:** in build. Engineers are working in parallel against the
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

The waves follow the module dependency graph in [architecture overview §4](../architecture/overview.md). `sola-brain` and the
three front-end apps (console, ops, checkout) are built in parallel from Wave 0, against simulators and the SDK.

### 2.2 Genesis scope by product

| Product (modules) | In Genesis v0.1 | Explicitly *not* in Genesis |
|---|---|---|
| **sola** platform (`identity`) | Tenants → companies → users; seven roles; JWT and `sola_sk_` API keys; per-tenant module enablement; settings and flags; audit log; RLS on every tenant table | SSO/SAML, MFA (H1), custom roles (H2) |
| **sola ops** (`ops`, `apps/ops`) | Manifest-driven module list, health, settings (JSON-Schema validated, audited), flags, actions with confirmation, **kill switches**, tenants and their modules, jobs and retry, outbox lag and replay, recent events, audit, incidents, read-only KB, system status, metrics summary (contract §11) | Paging or alerting integrations; on-call rotation (H1 runbooks) |
| **sola books** (`books`) | Chart of accounts (BD template); journals; **immutable, balanced** double-entry ledger; multi-company; currencies and FX rates; VAT codes (15% standard, exempt, reduced, SD slots); invoices from orders; credit notes; payments; automatic journals from sales, stock and shield events; trial balance, P&L, balance sheet | Mushak 6.3 printout and BIN capture, remittance auto-match, bank import, period close (H1); 9.1 return (H2) |
| **sola stock** (`stock`) | Catalog with variants; seasonal months **with wrap-around**; in-season and off-season prices; off-season behaviour (hide, show off-season price, pre-order); festival **event overlays** with overlap rejection; `QuotePrice` in Asia/Dhaka; warehouses, locations, stock moves; **reservations with TTL**; lots and serials; reorder rules; basic purchase orders | Barcode and QR pick and pack (H1); landed cost, transfers, forecasting (H2) |
| **sola closer** (`crm`, `sales`, `closer`, `checkout`) | Contacts with channel identities; pipeline; quote → order → invoice; the binding **order state machine** (contract §7); unified inbox (simulated Messenger, Instagram and WhatsApp); AI agent on the closed intent set; catalog RAG (pgvector); price and stock guardrail; human handoff; **signed, expiring checkout links** | Live Meta channels, voice notes, CTWA/CTM entry points (H1); image search (H2) |
| **sola shield** (`shield`) | **SRS-2** with reason codes and the network ledger keyed on `phone_hmac` (simulated data); courier telemetry provider; verification state machine; disclosed Bengali voice-confirmation script with quiet hours and retries; advance-fee gateway (bKash and Nagad simulators); courier booking and tracking (Steadfast, Pathao, RedX simulators); dispatch queue; audited override; outcome capture | Live couriers, wallets and telephony; network ledger on real data with consent; calibration dashboard (H1); SRS-3 (H2) |
| **sola live** (`live`) | Live sessions; comment-code parser (Bengali and Latin digits); timed holds; **one private-reply checkout link per comment**; waitlists; auto-release; session summary | Live Meta webhooks and host overlay (H1); TikTok and AI co-host (H2) |
| **sola pulse** (`pulse`) | Ad-spend import (simulator); ad → chat → order → outcome attribution; **net realised profit read from the ledger**; KPI tiles and trends | Live Marketing API and delivered ROAS by campaign (H1); Conversions API feedback (H2) |
| **sola try** (`try`) | 3D/360 asset registry per SKU; shareable viewer links in chat; usage events | Browser WebAR try-on (H2, gated on H1 data) |
| **sola play** (`play`) | Voucher engine with budgets and odds; spin-the-wheel and scratch-card links; single-use codes redeemable in closer and checkout; one play per contact per campaign | Festival templates (H1); loyalty tiers and referral games (H2) |
| **sola-brain** | `understand`, `reply`, `embed`, `voice/script`; offline deterministic fallback; Claude when `ANTHROPIC_API_KEY` is set | Speech-to-text and text-to-speech providers (H1); image embeddings (H2) |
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
10. An operator opens sola ops, sees every module from its manifest, changes a shield threshold (validated and audited), engages the
    **kill switch** on `live` (API returns `503 module_killed`), and replays a failed outbox event.

### 2.4 Genesis build risks

| Risk | Signal | Response |
|---|---|---|
| Parallel module builds drift from the contract | Port signatures or event names differ between modules | Contract §7 names are binding; `internal/contracts` compiles first; module docs and the event catalog are reviewed per change ([ADR-0020](../adr/0020-knowledge-base-as-code.md)) |
| Ledger and stock invariants break under concurrent events | Unbalanced trial balance; negative availability | Property tests; idempotent consumers (`platform.inbox`); optimistic locking |
| AI quality on Banglish is below the bar | Intent accuracy below target on the seed test set | The deterministic fast path ships regardless; the LLM is an enhancement ([ADR-0011](../adr/0011-sola-brain-ai-service.md)) |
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
| G9 | **Operability:** every module renders in sola ops from its manifest; settings validated and audited; the kill switch takes effect on the next request; job retry and outbox replay work | E2E test |
| G10 | **Accessibility:** console and checkout text meets WCAG 2.2 AA, including the token fixes A-01 to A-05 ([evaluation §12](evaluation-v1.md)) | axe or manual audit |
| G11 | **Knowledge base:** a doc for every module, the event catalog, ADRs, runbooks and the bug log are current | KB review |
| G12 | **Performance smoke (measured, not guaranteed):** `QuotePrice` p95 ≤ 50 ms and `Assess` p95 ≤ 300 ms on a seeded dataset | Benchmark output |

### 2.6 Honest gaps at the Genesis gate

These are *expected* at Genesis and are not defects. They must be stated in every demo:

- Every external integration is a **simulator**. No real message, parcel, payment or call leaves the system.
- There is no speech-to-text, no Mushak 6.3 printout, no Bangladesh-hosted deployment and no external penetration test yet.
- SRS-2 runs on **default, uncalibrated** parameters (μ₀ = 0.18 is an industry estimate; see [evaluation §5.4](evaluation-v1.md)).
- SLOs in [PRD v2 §8.1](prd-v2.md) are measured, not guaranteed.

---

## 3. Horizon 1: launch in Bangladesh

### 3.1 Outcomes

1. Real merchants run real orders on live Meta, courier, wallet and telephony rails.
2. We **prove the wedge**: a measured drop in refusals and faster replies on a pilot cohort, shown in money from the ledger.
3. Sola is legally and operationally ready for paying customers: the PDPO programme, security baseline and support.

### 3.2 Scope

| Track | Deliverables |
|---|---|
| **Live rails** | Messenger, Instagram DM and WhatsApp Cloud API; private replies and live-comment webhooks; Steadfast, Pathao and RedX adapters; bKash tokenised checkout and Nagad; a licensed telephony partner with Bengali text-to-speech; Meta Marketing API spend; CTWA and CTM referral capture |
| **closer** | Voice-note understanding (Bengali speech-to-text); saved replies; agent performance; Bengali UI complete |
| **shield** | Network ledger live **with consent** (give-to-get, merchant data-sharing agreement, shopper notice); calibration dashboard (weekly Brier score, reliability diagram); contest flow; a decision on R-SRS-01 ([evaluation §5.4](evaluation-v1.md)) |
| **books** | Mushak 6.3 invoice fields and BIN capture; **courier COD-remittance and wallet-settlement auto-matching**; bank statement import; period close |
| **stock** | Mobile barcode and QR pick and pack; returns restock flow; season-start alerts |
| **live / play / pulse** | Live host overlay; festival campaign templates (Eid, Boishakh, 11.11); delivered ROAS by campaign |
| **Platform** | MFA for owners and operators; outbound webhooks; installable PWA with push; full data export; importers (Excel, Shopify, WooCommerce, Odoo; [competitive analysis §6](competitive-analysis-odoo.md)); Bangladesh-hosted deployment option |
| **Trust** | PDPO programme (records of processing, DPIA for the network ledger, data-subject request flows, retention schedule, breach runbook, processor agreement), finished before the transition ends (about May 2027, *confirm with counsel*); external penetration test; responsible-disclosure policy |
| **Go-to-market** | 20 design-partner merchants *(hyp.)* → private pilot → BD general availability; courier and wallet partnerships; Meta Business Partner application; RTO report as the sales asset |

### 3.3 H1 exit criteria *(targets are hypotheses, set before the pilot starts)*

| # | Criterion | Target | Floor (below this, re-plan) |
|---|---|---|---|
| H1-1 | Paying tenants | ≥ 200 | ≥ 100 |
| H1-2 | Relative refusal/RTO reduction for the shield cohort vs each tenant's pre-Sola baseline (≥ 30 tenants with ≥ 90 days of data) | −30% | −15% |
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
| Nagad merchant API | shield advance fee | 4–12 weeks | bKash only |
| Courier API keys (Steadfast, Pathao, RedX) | shield booking and tracking | Days to weeks | Simulator; CSV booking export |
| Courier **customer-history data terms** (contractual, with consent wording) | SRS-2 courier telemetry | Months, and may never be granted | Sola's own network ledger and merchant-local history ([PRD v2 R2](prd-v2.md)) |
| Telephony partner (licensed gateway, Bengali TTS, calling rules) | Voice confirmation | 4–12 weeks | Manual call queue in the console |
| Counsel: PDPO, Digital Commerce Guidelines, data-sharing agreements | Network ledger, advance fees | 4–8 weeks | Network ledger stays merchant-local only |
| Trademark search in Bangladesh (DPDT) and target markets | Brand at GA | 4–12 weeks | Descriptor lock-ups ([brand guidelines §2.4](../brand/brand-guidelines.md)) |
| Bangladesh hosting partner | Residency option | 8–16 weeks | Nearest-region cloud ([PRD v2 §8.5](prd-v2.md)) |

---

## 4. Horizon 2: the suite and a second market

### 4.1 Outcomes

1. Sola becomes the system of record for omnichannel SMEs (ICP-2), not only for social sellers.
2. Shield moves from rules plus a prior to a **learned model** with the same explainability.
3. A **second country** goes live through a country pack, with no fork ([ADR-0019](../adr/0019-country-packs.md)).

### 4.2 Scope (each product starts only when its PRD v2 §7 entry criterion is met)

| Track | Deliverables | Entry criterion |
|---|---|---|
| **sola procure** | RFQs, vendor quotes and bills, three-way match, landed cost, supplier scorecards | ≥ 30% of ICP-2 tenants raising POs in stock |
| **sola pos** | Offline-tolerant point of sale; shared stock and books; bKash and Nagad QR | ≥ 100 ICP-2 tenants with a physical outlet |
| **sola desk** | Helpdesk on the closer inbox: tickets, SLAs, returns and exchanges, CSAT | Post-purchase intents > 25% of conversations |
| **sola flow** | No-code triggers → conditions → actions over the event catalog, with dry run | Event catalog stable for two quarters |
| **shield SRS-3** | Gradient-boosted model with SHAP-style reason codes; must beat SRS-2 on held-out Brier score and ECE | ≥ 50,000 labelled outcomes ([fraud-scoring.md](../architecture/fraud-scoring.md) §11) |
| **closer / pulse** | Image search; policy-compliant re-engagement; Conversions API feedback of *delivered* events; cohort LTV | — |
| **try** | Browser WebAR face and wrist try-on | H1 data shows try-on sessions improve conversion or returns |
| **books / stock** | Mushak 9.1 return pack; fixed assets; budgets; consolidation; multi-warehouse transfers; forecasting | — |
| **Platform** | Custom roles; tamper-evident audit export; marketplace and SDK **preview**; native mobile shells; Odoo **coexistence bridge**; read replicas and partitioning | — |
| **Second country pack** | Pakistan *or* Egypt, chosen in Q3 2027 by the [PRD v2 §11](prd-v2.md) scoring | Pack-readiness checklist ([PRD v2 §11](prd-v2.md)) |

### 4.3 H2 exit criteria *(hyp.)*

- Net revenue retention ≥ 110%. Suite attach (≥ 3 products) ≥ 40%.
- SRS-3 adopted by ADR **or** a documented decision to stay on SRS-2.
- The second country pack has ≥ 50 paying tenants with the same RTO-reduction method applied.
- At least two H2 suite products each reach their own adoption KPI.

---

## 5. Horizon 3: the platform

### 5.1 Scope

- **sola studio**: custom fields, views, reports and approval steps without code.
- **sola people** (HR, attendance, payroll with Bangladesh rules, agent and host commissions), **sola make** (light and
  made-to-order manufacturing) and **sola projects**, each behind its entry criterion.
- **Marketplace GA**: partner SDK, app manifest, review and revenue share.
- **Scale and residency**: cell-based architecture (tenant shards per region), dedicated-database tier, supported on-premise.
- **More country packs**: MENA, SEA and Africa candidates; cross-country shield networks under each pack's consent rules.
- **The open-source decision executed** ([competitive analysis §7](competitive-analysis-odoo.md), Q1).

### 5.2 H3 exit criteria *(hyp.)*

- At least 25% of new tenants install one or more marketplace apps.
- At least three country packs live.
- Partners deliver at least 30% of new ARR.

---

## 6. Where each v1 promise lands

| PRD v1 element (phase) | v2 home | When |
|---|---|---|
| Courier history and fraud scoring (Phase 1) | shield, SRS-2 | **Genesis** (simulated) → H1 (live) |
| Bengali AI voice confirmation (Phase 1) | shield verification | Genesis script and simulator → H1 telephony |
| bKash and Nagad advance delivery fee (Phase 1) | shield advance-fee gateway, posted to books | Genesis simulator → H1 live |
| Omnichannel NLP agent (Phase 2) | closer and sola-brain | Genesis (simulated channels) → H1 live; voice notes H1; images H2 |
| Seasonal catalog and dual pricing (Phase 2) | stock pricing | **Genesis** |
| Mobile order landing page and courier booking sync (Phase 2) | checkout; shield courier booking | **Genesis** |
| Live stream code parser and stock reservation (Phase 3) | live and stock reservations | **Genesis** (simulated) → H1 live |
| Ad attribution and net realised profit (Phase 3) | pulse, read from the books ledger | Genesis (simulated spend) → H1 live |
| WebAR try-on and 3D viewers (Phase 4) | try | 3D/360 links in Genesis → WebAR in H2, gated |
| Spin-the-wheel and scratch cards (Phase 4) | play | **Genesis** foundations → H1 templates |
| Core ERP: ledger, inventory, invoicing (Module A, never phased) | books, stock, sales | **Genesis** |
| *Not in v1:* ops control plane, tenancy, audit, observability, importers, compliance | sola ops and platform | Genesis (ops, tenancy, audit) → H1 (importers, PDPO) |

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
