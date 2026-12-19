# Evaluation of PRD v1, architecture and brand: "Project SOLA Draft"

> **Naming note (2026-12-04).** Written before the product was named Owletly ([ADR-0023](../adr/0023-rebrand-to-owletly.md), D-661 to D-664). Names and identifiers in this record were updated mechanically by the full rename ([ADR-0024](../adr/0024-full-rename-to-owletly.md), D-738); nothing else was edited. Older product names such as "Owletly books" or "Owletly closer" map to owlERP, owlKEEPER and the rest (glossary). **2026-12-05:** the mechanical rename had also rewritten statements about the former name itself; the title and E-VIS-04 again quote the original document ("Project SOLA Draft"), and E-BRA-07, the name-clearance finding about the former name Sola, is restored to its original wording.

> **Status:** Accepted · **Owner:** Product strategy · **Date:** 2026-11-17
> **Input reviewed:** `Project SOLA Draft.docx` (the dated Word file keeps the former name), converted to [`prd-v1-original.md`](prd-v1-original.md) with diagrams in
> [`prd-v1-assets/`](prd-v1-assets/). The fraud equations were OMML objects that the conversion dropped; they were
> re-extracted from the `.docx` XML and are reproduced verbatim in §5. Also reviewed: brand references
> `sola-brand-family.png` and `sola-gradient-logo.png` (the retired identity, now archived in `brand/legacy-sola/`).
> **Outputs:** [`prd-v2.md`](prd-v2.md) · [`roadmap.md`](roadmap.md) · [`competitive-analysis-odoo.md`](competitive-analysis-odoo.md) ·
> [`glossary.md`](glossary.md) · [`../brand/brand-guidelines.md`](../brand/brand-guidelines.md) · ADRs 0001–0020 in [`../adr/`](../adr/)
> **Citation convention:** web sources are linked inline. All were accessed on **2026-11-17**. Figures marked *(est.)* are estimates.

Section references to the original use these abbreviations: **PRD §n** (Product Requirement Document), **ARCH §n**
(System Architecture), **SDN §n** (System Design Notes).

---

## 1. Executive verdict

**The thesis is strong. The plan is not ready to build.** Version 1 identifies a real problem in an underserved
market: Bangladeshi social sellers lose margin to cash-on-delivery (COD) refusals and to running sales by hand in
chat apps. The proposed wedge (conversational selling plus COD risk gating plus courier and wallet integration) is
sharper than anything Odoo offers. The pieces we can keep:

- conversation-first selling across Messenger, Instagram and WhatsApp in Bengali, English and Banglish
- a COD risk gate with voice confirmation and an advance-fee option
- seasonal and festival pricing
- live commerce
- profit measured *after* refusals

The draft is a feature brief, not an engineering plan, and five defects would have caused expensive rework or real harm:

1. **The fraud formula is mathematically broken.** It cannot reach its stated 0–100 range (the maximum is 85.15). The blacklist
   adds at most **0.15 points**. Every first-time customer scores 50 and gets a robocall. Loyal customers get penalised.
   (§5, [ADR-0009](../adr/0009-shield-risk-score-v2.md))
2. **The privacy design is reversible.** A salted SHA-256 hash of a Bangladeshi mobile number can be brute-forced in well under
   a second *(est.)*. The schema also contradicts the design: it keys the telemetry table on the **raw** phone number and
   makes `customers.phone_number` globally unique, which leaks data across merchants. (§6, [ADR-0010](../adr/0010-phone-pseudonymisation-hmac.md))
3. **The data model cannot carry an ERP.** It has no order lines, ledger, inventory, tenancy, audit trail or currency.
   (§4, [ADR-0003](../adr/0003-postgres-schema-per-module-forced-rls.md), [ADR-0007](../adr/0007-money-integer-minor-units.md), [ADR-0008](../adr/0008-immutable-double-entry-ledger.md))
4. **"ERP" and "Odoo competitor" are claims, not scope.** Module A has three bullet points. There is no purchasing, CRM pipeline,
   returns accounting, helpdesk, POS, HR or customisation story. (§2, [competitive analysis](competitive-analysis-odoo.md))
5. **The phasing puts the gate before the door.** Phase 1 builds fraud scoring before any order system exists to produce the
   inputs (orders, outcomes) or to act on the score (dispatch gating). (§7, [roadmap](roadmap.md))

The brand has an excellent master system: the flat **s●la** family. A second, weaker identity (the gradient sun)
competes with it, and five of the nine products had no brand home (§8).

**Overall: 2.1 / 5. A promising thesis that was not build-ready.** After the remediations below, which are already
adopted in PRD v2, the contract and ADRs 0001–0020, we consider the plan **build-ready for Genesis v0.1**.

## 2. Scorecard

Scores are out of 5, where 5 means build-ready with no material gaps.
Severity: **S1 Critical** (wrong money, data leak, legal exposure or launch blocker) · **S2 High** (major rework
or material business harm) · **S3 Medium** · **S4 Low**.

| Area | Score | Verdict | Findings (S1/S2/S3/S4) | Headline remediation |
|---|:-:|---|:-:|---|
| Vision & positioning | **4** | Right problem, right market, sharp wedge. Missing a thesis, metrics and an honest comparison with Odoo. | 0/2/3/0 | PRD v2 §1–3, §9 |
| Scope | **2** | Rich front office, thin ERP. No CRM pipeline, purchasing or returns. XR is over-weighted. | 1/5/4/0 | Product family + Horizons; [competitive analysis](competitive-analysis-odoo.md) |
| Architecture | **2** | The Go/Python split is sensible. But the design is distributed by default, the bus is ambiguous, and there is no outbox, tenancy or ops plane. | 2/8/6/1 | [ADR-0002](../adr/0002-go-modular-monolith.md), [0005](../adr/0005-transactional-outbox-nats-jetstream.md), [0006](../adr/0006-postgres-skip-locked-job-queue.md), [0014](../adr/0014-manifest-driven-ops-control-plane.md) |
| Data model | **1** | Not shippable as written. | 5/8/5/0 | Contract §5, [ADR-0003](../adr/0003-postgres-schema-per-module-forced-rls.md), [0007](../adr/0007-money-integer-minor-units.md), [0008](../adr/0008-immutable-double-entry-ledger.md) |
| Algorithms | **1** | The fraud score is structurally broken. Seasonal and event pricing precedence is undefined. | 3/10/3/0 | [ADR-0009](../adr/0009-shield-risk-score-v2.md), [`fraud-scoring.md`](../architecture/fraud-scoring.md) |
| Security & privacy | **2** | Good instincts (official WhatsApp API, vaulted credentials). But the hashing is brute-forceable, the schema contradicts the design, and there is no legal basis for data sharing. | 2/6/3/0 | [ADR-0010](../adr/0010-phone-pseudonymisation-hmac.md), [0013](../adr/0013-official-meta-cloud-apis-only.md), [0015](../adr/0015-rest-json-api-conventions.md) |
| Phasing | **2** | The gate comes before the door. No exit criteria. Ledger, ops and observability are absent. | 1/3/2/0 | [Roadmap](roadmap.md) |
| Brand | **3** | The flat family is excellent. The gradient logo is off-system, five products have no brand home, and two colours fail contrast. | 0/3/4/1 | [ADR-0017](../adr/0017-brand-system-flat-family.md), [brand guidelines](../brand/brand-guidelines.md) |
| **Total** | **2.1** | | **14 / 45 / 30 / 2 (91)** | |

All 91 findings are listed below. Each has evidence quoted from the original and the remediation we adopted.

---

## 3. Vision, positioning and scope

### 3.1 Vision and positioning

| ID | Sev | Finding | Evidence (v1) | Remediation adopted |
|---|:-:|---|---|---|
| E-VIS-01 | S2 | No investment thesis. There is no *why now*, no *why us* and no *why Odoo loses here*. The document lists features without a strategy that ranks them. | PRD §1 describes *what* (an "ERP and Conversational Commerce platform") but never *why it wins*. | PRD v2 §1 (thesis, why now, why Odoo is beatable) and §2 (positioning statement). |
| E-VIS-02 | S2 | No measurable outcomes: no KPIs, North Star metric, service-level objectives (SLOs) or targets. "Mitigating COD fraud loss" cannot be verified. | No metric appears anywhere in the PRD. | PRD v2 §9: North Star = **Delivered GMV**, plus per-product KPIs and NFR SLOs (§8). |
| E-VIS-03 | S3 | The target persona does not match the real customer. The PRD leads with an "Enterprise Administrator", but the beachhead is SME social sellers with roughly 3–50 staff. | PRD §2, first persona: "Enterprise Administrator / Operations Manager". | PRD v2 §3: ICP tiers and eight personas, with the owner, ops lead and inbox agent first. |
| E-VIS-04 | S3 | The name is inconsistent. The PRD says "Project SOLA" but the architecture section says "Project X Mark 2", a copy-paste error that signals the documents were never reconciled. | ARCH §1: "Project X Mark 2 utilizes an event-driven modular architecture." | One name, **Owletly**, across all documents. The brand family is defined in [ADR-0017](../adr/0017-brand-system-flat-family.md). |
| E-VIS-05 | S3 | No competitive frame. Odoo, Zoho, ERPNext and the local players (Pathao Commerce, launched September 2026, plus courier-ratio checkers and chat-bot startups) are not analysed. | Absent. | [Competitive analysis](competitive-analysis-odoo.md). |

### 3.2 Scope

| ID | Sev | Finding | Evidence (v1) | Remediation adopted |
|---|:-:|---|---|---|
| E-SCO-01 | S1 | **The ERP breadth cannot support "direct competitor to Odoo".** Module A is three bullets: ledger, inventory and invoicing. There is no purchasing or procurement, CRM pipeline, POS, manufacturing, HR/payroll, projects, helpdesk, subscriptions, website, or no-code customisation. Odoo 20 has **880 top-level Enterprise modules**, according to a source diff of the 20.0 pre-release branch ([Octura Solutions, Odoo 20 guide](https://octurasolutions.com/resources/whats-new-in-odoo-20-every-app-feature-guide), accessed 2026-11-17). | PRD §3 Module A. | PRD v2 §5–7: a product family of nine products mapped to contract §1, plus named **Horizons** (people, pos, make, desk, projects, procure, flow, studio) with entry criteria. Genesis includes the CRM pipeline (closer/crm) and purchase orders (stock). |
| E-SCO-02 | S2 | The localisation claim is vague and points at the wrong problem. It mentions "automatic tax localization (e.g., VAT)" and "automated bank reconciliation". For Bangladeshi social sellers, the real reconciliation is **courier COD remittances and MFS settlements**, not bank feeds. Mushak 6.3 (the VAT invoice), BIN, the 15% VAT rate and supplementary duty are absent. | PRD §3 Module A, bullet 1. | `books` scope: VAT codes, Mushak 6.3 invoice data, COD remittance and wallet settlement matching (Horizon 1). Country packs per [ADR-0019](../adr/0019-country-packs.md). |
| E-SCO-03 | S2 | Return-to-origin (RTO) losses are named but not modelled. Net profit "after… refused COD return losses" needs ledger events for refusal, return-shipping fee, restock and write-off, and none are specified. | PRD §3 Module D vs SDN §1 (no ledger tables). | The sales lifecycle includes `refused` and `returned`. `books` posts refusal and return journals. `pulse` derives profit from the ledger, never from ad-hoc sums. |
| E-SCO-04 | S2 | Customer identity is modelled as a phone number only. Shoppers arrive as a Messenger PSID, an Instagram-scoped ID or a WhatsApp `wa_id`, and often give a phone number only at checkout. Without identity resolution the AI cannot recognise a returning buyer. | SDN §1 `customers(phone_number UNIQUE …)`. | `crm` contacts plus channel identities. `contracts.Contacts.UpsertByChannelIdentity` (contract §7). |
| E-SCO-05 | S2 | Module E (XR, 3D and gamification) gets equal weight with the revenue engine. WebAR is costly to build and has unproven ROI for COD fashion and cosmetics in Bangladesh. | PRD §3 Module E; PHASE 4 in the phasing diagram. | `try` and `play` ship as **foundations** in Genesis (asset registry plus 3D/360 viewer link; voucher-game engine with budgets). Full AR is gated on Horizon 2 KPIs. |
| E-SCO-06 | S2 | No platform-operator product. There is no tenant management, module enablement, kill switch, job or event replay, or incident tooling. The user asked explicitly for a module-by-module operations dashboard. | Absent from PRD and ARCH. | `ops` module plus `apps/ops`, manifest-driven ([ADR-0014](../adr/0014-manifest-driven-ops-control-plane.md), contract §11). |
| E-SCO-07 | S3 | "Outside Bangladesh out of scope" is written like an architectural limit, not a go-to-market (GTM) choice. Hard-coding BDT, Bengali and BD couriers would make expansion a rewrite. | PRD §4 Out-of-Scope, bullet 3. | GTM sequencing only. Currency, tax, couriers, wallets, language and residency come from **country packs** ([ADR-0019](../adr/0019-country-packs.md)). |
| E-SCO-08 | S3 | "Languages other than Bengali and English" excluded at the platform level. The next COD markets need Urdu/Roman Urdu, Arabic (RTL), Bahasa and Hindi. | PRD §4 Out-of-Scope, bullet 4. | i18n-ready from day one. Bengali, English and Banglish ship first; other languages arrive via country packs. |
| E-SCO-09 | S3 | Multimodal photo matching is assumed, but no image-embedding pipeline is specified. The contract's `/v1/embed` is text-only (384-dimensional). | PRD §3 Module B ("customer-submitted product photo matches"). | Text RAG in Genesis. Image search moved to Horizon 2 with an explicit dependency (an image embedding model in owletly-brain). |
| E-SCO-10 | S3 | "Re-engagement broadcasts to historic buyers" ignores Meta messaging policy: the 24-hour window, paid marketing templates on WhatsApp, and opt-in for Messenger marketing messages. | PRD §3 Module B, "Automated Restock & Season Alerts". | Broadcasts only through policy-compliant channels, with costs surfaced in `pulse` ([ADR-0013](../adr/0013-official-meta-cloud-apis-only.md)). |

---

## 4. Architecture

| ID | Sev | Finding | Evidence (v1) | Remediation adopted |
|---|:-:|---|---|---|
| E-ARC-01 | S1 | **No transactional-outbox or idempotency design.** Writing an order and then publishing to a bus is a dual write: a crash in between loses the event. An order could be confirmed but never sent to the courier, or booked twice on retry. | ARCH §1 diagram: services publish to the "Core Event Bus". No outbox, inbox or idempotency keys. | Transactional outbox, idempotent consumers (`platform.inbox`) and `Idempotency-Key` on creating POSTs ([ADR-0005](../adr/0005-transactional-outbox-nats-jetstream.md), contract §6, §10). |
| E-ARC-02 | S1 | **No multi-tenancy design** for what is clearly a multi-merchant SaaS (it has a `merchants` table). | SDN §1: nullable `merchant_id` and no isolation mechanism. | PostgreSQL schema per module plus **forced RLS** on every tenant table. The tenant always comes from the credential ([ADR-0003](../adr/0003-postgres-schema-per-module-forced-rls.md)). |
| E-ARC-03 | S2 | The event bus is ambiguous: "NATS / Redis". These have different delivery semantics. Redis pub/sub is at-most-once and non-durable; NATS JetStream is durable with acknowledgements. Leaving the choice open invites lost events. | ARCH §1 diagram: "Core Event Bus (NATS / Redis)". | NATS JetStream behind an outbox, with an in-process bus for dev. Redis is cache and rate-limit only ([ADR-0005](../adr/0005-transactional-outbox-nats-jetstream.md)). |
| E-ARC-04 | S2 | Redundant moving parts: Asynq (on Redis), NATS and Redis together means three queueing and eventing systems to operate, monitor and back up. | SDN §3B: "task queues (Asynq/Redis)". | Postgres `SKIP LOCKED` job queue. No Asynq ([ADR-0006](../adr/0006-postgres-skip-locked-job-queue.md)). |
| E-ARC-05 | S2 | Distributed by default. Four services (ERP Core, AI Agent, Fraud, XR) turn order → reservation → ledger into cross-service sagas before product-market fit. | ARCH §1 diagram; ARCH §2. | Go **modular monolith** with enforced module boundaries (ports and events). Only `owletly-brain` (Python ML) is separate ([ADR-0002](../adr/0002-go-modular-monolith.md), [ADR-0011](../adr/0011-owletly-brain-ai-service.md)). |
| E-ARC-06 | S2 | No operations or control plane. Envoy at the edge controls traffic but cannot enable a module for a tenant, change a setting, flip a flag, replay an event or retry a job. | ARCH §2A lists gateway functions only. | Manifest-driven ops console ([ADR-0014](../adr/0014-manifest-driven-ops-control-plane.md)). Envoy is an optional production edge ([ADR-0018](../adr/0018-edge-and-ingress.md)). |
| E-ARC-07 | S2 | No observability: no metrics, structured logs, correlation IDs, SLOs or audit trail. | Absent. | Prometheus `/metrics`, `slog` JSON, correlation and causation IDs in every event, `platform.audit_log`. SLOs in PRD v2 §8. |
| E-ARC-08 | S2 | No integration-testing strategy. Meta app review, bKash merchant onboarding, courier API keys and a telephony partner all take weeks. Building against live APIs would block development and make CI non-deterministic. | Absent. | **Simulators first.** Every integration kind ships a deterministic simulator. Live adapters are selected by `OWLETLY_INTEGRATIONS_MODE` ([ADR-0012](../adr/0012-integration-ports-and-simulators.md)). |
| E-ARC-09 | S2 | Meta platform-policy risk is not addressed. Since **15 January 2026**, WhatsApp Business Platform terms bar *general-purpose* AI chatbots. Business-specific assistants (sales, support, order tracking) remain allowed ([TechCrunch, 2025-10-18](https://techcrunch.com/2025/10/18/whatssapp-changes-its-terms-to-bar-general-purpose-chatbots-from-its-platform/); [respond.io](https://respond.io/blog/whatsapp-general-purpose-chatbots-ban), accessed 2026-11-17). | ARCH §2B covers official-API compliance but not AI-use policy. | `closer` is a *business-specific* sales and support agent with a closed intent set and human handoff. No open-ended assistant mode ([ADR-0013](../adr/0013-official-meta-cloud-apis-only.md), contract §9). |
| E-ARC-10 | S2 | Live-commerce ingestion is misdescribed. Comments arrive as **webhooks** (page feed and `live_comments`), and private replies are capped at **one message per comment within 7 days**; on Instagram Live, replies are allowed only during the broadcast ([Meta: Private Replies](https://developers.facebook.com/docs/messenger-platform/discovery/private-replies), accessed 2026-11-17). WebSockets matter only for our own console UI. | ARCH §2A: "WebSockets (for Live Commerce streaming and chat)". | `live` consumes webhook comments and issues **one** private-reply checkout link per comment. Console updates go over server-push. |
| E-ARC-11 | S3 | "Go for low-latency" targets the wrong bottleneck. End-to-end chat latency is dominated by LLM inference and Meta round-trips (hundreds of milliseconds to seconds), not by the core language. Go is still the right choice, for correctness, a single static binary and operability. | ARCH §1: "Go for low-latency concurrency". | Latency budget in PRD v2 §8. A deterministic fast path, caching and LLM only when needed ([ADR-0011](../adr/0011-owletly-brain-ai-service.md)). |
| E-ARC-12 | S3 | A separate "Vector DB" is extra infrastructure that isn't needed at this scale. (Odoo 20 itself embeds knowledge sources with pgvector, per the Octura analysis linked above.) | ARCH §1 persistence layer. | pgvector inside the same Postgres ([ADR-0004](../adr/0004-pgvector-for-embeddings.md)). |
| E-ARC-13 | S3 | "Fine-tuned small language models for Bengali" as a v1 requirement. There is no labelled training data yet, and fine-tuning is costly and slow to iterate. | ARCH §2C. | A hosted LLM with guardrails plus a deterministic rule-based fallback that always works offline. Fine-tuning becomes a Horizon 2 option once consented transcripts exist ([ADR-0011](../adr/0011-owletly-brain-ai-service.md)). |
| E-ARC-14 | S3 | No API conventions: error format, pagination, versioning, idempotency and auth scheme are unspecified. | ARCH §2A: "JWT/OAuth authentication" only. | RFC 9457 errors, cursor pagination, `/v1`, API keys and JWT ([ADR-0015](../adr/0015-rest-json-api-conventions.md), contract §10). |
| E-ARC-15 | S3 | No frontend or design-system decision, even though there are three surfaces (merchant console, ops plane, public checkout). | Absent. | React + Vite + TypeScript + Tailwind on brand tokens ([ADR-0016](../adr/0016-frontend-react-vite-three-apps.md)). |
| E-ARC-16 | S3 | No knowledge-management discipline (ADRs, bug log, incident log). The v1 inconsistencies (E-VIS-04, E-SEC-02) are what that absence looks like. | n/a | KB as code, updated in the same change ([ADR-0020](../adr/0020-knowledge-base-as-code.md), contract §12). |
| E-ARC-17 | S4 | Host hardening (systemd sandboxing, AppArmor) is specified before basic application security (RBAC, webhook verification, signed links). The priorities are inverted. | SDN §3C. | Application security first (contract §13). Host hardening goes in the deployment runbook. |

---

## 5. Algorithms

### 5.1 The v1 fraud formula, reproduced verbatim from the `.docx`

```
S ∈ [0,100]
S = w1·(1 − D_success/(D_total + ε))·100 + w2·min(100, R_count×25) + w3·B_flag
ε = 1.0 ;  B_flag ∈ {0,1} ;  w1 = 0.50, w2 = 0.35, w3 = 0.15
Low: S < 30 → auto-dispatch · Medium: 30 ≤ S < 70 → AI voice call · High: S ≥ 70 → advance fee
```

### 5.2 Worked cases

All numbers below were computed by hand and checked with a script. The SRS-2 column applies the default settings
of [`fraud-scoring.md`](../architecture/fraud-scoring.md) §4 and treats the history as courier telemetry, the same
convention the spec's §7 test vectors use (order ৳1,500, address quality 0.8, not prepaid). The script reproduces the
spec's vectors T01, T02, T05, T12, T15, T16, T26 and T27 exactly.

| Case | D_success / D_total / R_count / B | v1 score | v1 decision | SRS-2 score → decision | Assessment |
|---|---|---:|---|---|---|
| Theoretical maximum (never delivered, ≥4 refusals, blacklisted) | 0 / n / ≥4 / 1 | **85.15** | High | 100 → advance fee (spec T26) | v1's stated 0–100 range is unreachable. |
| **New customer** (no history) | 0 / 0 / 0 / 0 | **50.00** | Medium → **robocall** | **18** → auto-approve (T01) | Use the population base rate. Most f-commerce buyers are new, so v1 calls nearly everyone. |
| **New customer, blacklisted by 3 merchants** | 0 / 0 / 0 / 1 | **50.15** | Medium | 58 → **advance fee** (hard rule: ≥2 reports) | Correct now. In v1 the blacklist adds only 0.15. |
| **Loyal customer**: 96 delivered, 4 refused, 100 booked | 96 / 100 / 4 / 0 | **37.48** | Medium → robocall | **5** → auto-approve (T02) | Correct now: a 4% refusal rate is low risk. |
| **Serial refuser**: 2 booked, 2 refused | 0 / 2 / 2 / 0 | **67.50** | Medium | 39 → voice confirm (T27; confidence 0.25) | **A deliberate trade-off, not a fix.** Two observations are weak evidence, so SRS-2 routes to the cheap filter (the call), and an unanswered or declined call escalates to advance fee. v1 jumps to 76.25 (advance) on the third refusal; SRS-2 needs 11 courier or 7 merchant-local refusals with no deliveries to reach the advance-fee band on score alone. See §5.4. |
| Active repeat buyer: 3 delivered, 5 in transit, 0 refused | 3 / 8 / 0 / 0 | **33.33** | Medium → robocall | 12 → auto-approve | Correct now. In-transit parcels are not counted. |
| First delivery completed | 1 / 1 / 0 / 0 | 25.00 | Low | 15 → auto-approve | OK in both. |

### 5.3 Algorithm findings

| ID | Sev | Finding | Evidence | Remediation adopted |
|---|:-:|---|---|---|
| E-ALG-01 | S1 | **The blacklist is ineffective.** `B_flag ∈ {0,1}` multiplied by w3 = 0.15 on a 0–100 scale contributes at most +0.15 points. | SDN §2. | In SRS-2, a verified blacklist report adds **+20 (capped at +40)**, and two or more reports trigger a *hard rule*: advance fee required. Logged as BUG-0001. |
| E-ALG-02 | S1 | **Cold start sends every new customer to a voice call.** With D_total = 0 the ratio term is at its maximum (50). Each call costs telephony and speech-AI fees, delays dispatch and loses impulse orders. | SDN §2, "Smoothing factor… to handle cold-start cases". | A Beta prior centred on the base refusal rate (μ₀ = 0.18, strength k = 6). A new customer gets **Base 18 → auto-approve**, with a tenant-level `new_customer_policy` floor. Logged as BUG-0002. |
| E-ALG-03 | S1 | **The stated range is false.** "S ∈ [0,100]" and "probability of… refusal", but the maximum is 85.15 and the value is a weighted index, not a probability. It cannot be calibrated or measured with a Brier score. | SDN §2, first line. | SRS-2 outputs `probability` (a posterior mean), a `confidence` and a clamped 0–100 `score` ([fraud-scoring.md](../architecture/fraud-scoring.md)). |
| E-ALG-04 | S2 | **Loyal customers are penalised.** Absolute `R_count×25` saturates at 4 refusals and ignores volume. A customer with 96 delivered and 4 refused scores ≈37.5 and gets a voice call. | SDN §2. | Proportional evidence only. 96/4 scores **5 → auto-approve** under SRS-2 (Base 4.79). Separately, a LOYAL_CUSTOMER −10 adjustment rewards customers with ≥3 deliveries and **zero** refusals *at this merchant* (it does not apply to the 96/4 case). Logged as BUG-0003. |
| E-ALG-05 | S2 | **Double counting.** One refusal lowers the success ratio *and* adds to `R_count`, so the same signal is counted twice with different weights. | SDN §2. | A single Beta-Binomial posterior over delivered and refused outcomes. |
| E-ALG-06 | S2 | **Decisions ignore the strength of evidence.** v1 treats 2 refusals out of 2 as near-certain (67.5, one refusal short of an advance fee) while treating 4 refusals in 100 orders as suspicious (37.5). The score has no notion of how much evidence stands behind it. | SDN §2 thresholds. | SRS-2 reports a `confidence` with every score. Thin histories go to the cheap filter (voice confirm), with automatic escalation to advance fee when the call fails (`voice_exhausted_action`). All thresholds are tenant-tunable. The residual risk is documented in §5.4. |
| E-ALG-07 | S2 | `D_total` counts parcels *booked*, including in-transit and cancelled ones, so they are treated as failures. Active buyers look risky. | SDN §2: "Total parcels booked for this phone number". | Only **resolved outcomes** (delivered, refused, returned) count. |
| E-ALG-08 | S2 | ε = 1 is not a calibrated prior. It shrinks toward "100% failure" for thin histories. | SDN §2. | A Beta(α, β) prior with α = μ₀·k and β = (1−μ₀)·k, recalibrated from outcomes ([fraud-scoring.md](../architecture/fraud-scoring.md) §9). |
| E-ALG-09 | S2 | No recency decay. A refusal from three years ago weighs the same as yesterday's. Operators also reassign numbers after prolonged inactivity, so old evidence may describe a different person *(confirm per operator)*. | SDN §2. | Network outcomes are recency-weighted with a 180-day half-life. |
| E-ALG-10 | S2 | No explanation. A merchant can't justify asking for an advance fee, and a customer can't contest a decision. This is an automated decision about a person with no recourse. | SDN §2 and §3A. | **Reason codes** with points on every assessment, an audited manual override, and a customer-contest flow (PRD v2 §5.5). |
| E-ALG-11 | S2 | Weights and thresholds are global constants. Merchants differ widely in margin, average order value and category risk. | SDN §2. | All parameters are tenant settings in shield's manifest, controllable from ops (contract §4, rule 4). |
| E-ALG-12 | S2 | **Seasonal months need wrap-around handling.** Thermal wear is active November–February, so start = 11 and end = 2. A naive `month BETWEEN start AND end` is false for every month. "System date" is also not pinned to a timezone. | PRD §3 Module B; SDN §1 `active_start_month`, `active_end_month`. | `stock` pricing treats start > end as a wrap-around, evaluated in **Asia/Dhaka** through the injectable clock. Covered by unit tests. |
| E-ALG-13 | S2 | **Event-pricing precedence and overlap are undefined.** Two overlapping events (Ramadan and Eid, for example) give an ambiguous price. It's unclear whether an event price applies during off-season "hide" behaviour. Eid and Puja dates move every year. | SDN §1 `product_event_pricing` has no overlap guard and no priority. | Overlap is rejected at write time, with an explicit precedence: event overlay → in-season price → off-season behaviour. `Quote.Rule` names the rule applied (contract §7 `QuotePrice`). |
| E-ALG-14 | S3 | Order-level signals are ignored: order value against the customer's history, address quality, ordering velocity across shops, and prepaid versus COD. | SDN §2. | SRS-2 adjustments: HIGH_VALUE_NEW, POOR_ADDRESS, VELOCITY, PREPAID ([ADR-0009](../adr/0009-shield-risk-score-v2.md)). |
| E-ALG-15 | S3 | No feedback loop. Voice-call outcomes and delivery results never flow back to measure or improve the score. | ARCH §3 sequence ends at "Book Order". | Every assessment stores `model_version` and an input snapshot. A calibration dashboard (Brier score by week) lives in ops. ML (`srs-3`) is planned after 50k labelled outcomes. |
| E-ALG-16 | S3 | The data source is assumed: "courier APIs (e.g., Steadfast, Pathao)". The availability and terms of courier customer-history endpoints vary and must be confirmed contractually. Today's ecosystem relies on a crowd of unofficial "courier ratio checker" plugins ([EasyLife Courier Check](https://wordpress.org/plugins/easylife-courier-check/); [Fraud-Checker-BD-Courier-Laravel](https://github.com/AbiruzzamanMolla/Fraud-Checker-BD-Courier-Laravel), accessed 2026-11-17). | PRD §3 Module C. | Courier telemetry is a pluggable provider behind a simulator ([ADR-0012](../adr/0012-integration-ports-and-simulators.md)). The durable asset is **Owletly's own consented network ledger** ([ADR-0010](../adr/0010-phone-pseudonymisation-hmac.md)). |

**Shield Risk Score v2 (SRS-2) summary.** The binding math lives in [`../architecture/fraud-scoring.md`](../architecture/fraud-scoring.md)
and [ADR-0009](../adr/0009-shield-risk-score-v2.md), and is deliberately not duplicated here. SRS-2 computes a **Bayesian Beta-smoothed
refusal probability**. Its inputs are recency-weighted network outcomes (counted only above a minimum-merchant threshold),
courier telemetry, and the merchant's own history weighted ×1.5. Explicit, capped, **reason-coded** adjustments are
added on top: blacklist, velocity, high-value-new, poor address, loyal, prepaid. Two hard rules apply (two or more blacklist
reports means advance fee; prepaid means auto-approve). The result maps to auto-approve, voice-confirm or advance-fee bands
that every tenant can tune. Each assessment returns `{score, decision, probability, confidence, reasons[], model_version}`.

### 5.4 Residual risks in SRS-2

We audited the remediation as hard as the original. These are honest limits of SRS-2, not defects to hide. They are
raised with the shield owner and tracked through the calibration programme ([fraud-scoring.md](../architecture/fraud-scoring.md) §8 and §11).

| ID | Risk | Evidence (computed) | Mitigation in place | Proposed next step |
|---|---|---|---|---|
| R-SRS-01 | **Pure refusers reach the advance-fee band slowly.** With prior strength k = 6, the posterior needs strong evidence to cross 0.695. | 0/2 → 39, 0/3 → 45, 0/10 → 69, **0/11 → 71** (courier). Merchant-local evidence, weighted ×1.5: 6 refusals → 67, **7 → 70**. | The voice call filters intent: a customer who means to refuse tends not to confirm, and `voice_exhausted_action = advance_fee` escalates. Merchants can lower `high_threshold`. | Measure the share of 0-delivery, ≥2-refusal customers who pass the call and then refuse. If it is above about 30% *(hyp.)*, propose `srs-2.1` with a reason-coded `SERIAL_REFUSER` adjustment, through a new ADR. |
| R-SRS-02 | **Overlapping sources over-count evidence.** A parcel can appear in local history, courier telemetry and the network ledger at once. | Spec §8.2. | Effect is over-confidence, not directional bias. | Calibration measures it. `srs-3` may de-duplicate per courier. |
| R-SRS-03 | **Address quality measures completeness, not deliverability.** A complete but fake address scores well. | Spec §8.3. | The voice call verifies the address. | An address-deliverability model (Horizon 2, [roadmap](roadmap.md)). |
| R-SRS-04 | **Thresholds are uncalibrated at launch.** μ₀ = 0.18 is an industry estimate, not measured on Owletly's own data. | Spec §4 default; RTO estimates range from 20% to 40% *(est.)*. | Tenant-tunable settings; a weekly Brier score. | Re-estimate μ₀ monthly from resolved outcomes once there are at least 2,000 *(hyp.)*. |

---

## 6. Data model (SDN §1)

| ID | Sev | Finding | Evidence | Remediation adopted |
|---|:-:|---|---|---|
| E-DAT-01 | S1 | **No order-lines table.** Without lines there is no stock reservation per SKU, no COGS, no VAT per line, no partial returns and no invoice lines. | `orders(total_amount …)` only. | `sales` order lines. `contracts.Line` is shared by Catalog, Inventory and Invoicing. |
| E-DAT-02 | S1 | **`customers.phone_number` is globally `UNIQUE` and has no merchant column.** Merchant B can't create a customer that Merchant A already has. Whichever merchant writes last overwrites the other's name and address, which is a **cross-tenant data leak** and the wrong model. | `customers(phone_number VARCHAR(20) UNIQUE NOT NULL, …)`. | `crm.contacts` is tenant-scoped with `UNIQUE (tenant_id, phone_e164)` under RLS. Cross-tenant signals use only `phone_hmac` ([ADR-0010](../adr/0010-phone-pseudonymisation-hmac.md)). |
| E-DAT-03 | S1 | **The telemetry table keys on the raw phone number**, contradicting the privacy section's promise to hash before aggregating across merchants. | `customer_fraud_telemetry(phone_number VARCHAR(20) PRIMARY KEY …)` vs SDN §3A. | The network ledger keys on `phone_hmac = HMAC-SHA256(pepper, E.164)`. Raw phone numbers live only in tenant tables (contract §5). |
| E-DAT-04 | S1 | **No double-entry ledger tables** (accounts, journals, entries, lines, taxes, periods), although Module A promises a multi-company, multi-currency ledger. | SDN §1 vs PRD §3 Module A. | `books`: an immutable, balanced double-entry ledger ([ADR-0008](../adr/0008-immutable-double-entry-ledger.md)). |
| E-DAT-05 | S1 | **No inventory tables** (warehouses, locations, stock moves, reservations, lots/serials), although both the live stock-lock and multi-warehouse inventory need them. | SDN §1 vs PRD §3 Module A and live engine. | `stock` module and `contracts.Inventory` with time-limited `Reserve`. |
| E-DAT-06 | S2 | **Money stored as `NUMERIC(10,2)` with no currency column.** NUMERIC is exact, so the issue isn't float error. The issues are: (a) no currency, despite a "multi-currency ledger"; (b) an 8-digit integer cap that is fine for one order but too small for ledger aggregates and for low-denomination currencies in future country packs; (c) every service will parse it differently (float64 in Go and JS). | `base_price NUMERIC(10, 2)`, `total_amount NUMERIC(10, 2)`. | `bigint` minor units plus `currency char(3)`. API fields are `<name>_minor`. Never floats ([ADR-0007](../adr/0007-money-integer-minor-units.md)). |
| E-DAT-07 | S2 | **No tenant isolation.** `products.merchant_id` and `orders.merchant_id` are nullable, and `product_event_pricing` has no tenant column at all (only reachable through a join). | SDN §1. | `tenant_id uuid NOT NULL` on every tenant table plus `platform.enable_tenant_rls()` ([ADR-0003](../adr/0003-postgres-schema-per-module-forced-rls.md)). |
| E-DAT-08 | S2 | **The order status set is incomplete and has no state machine.** It lacks `draft`, `cancelled` and `returned`. "Paid" is a separate dimension and belongs to invoicing and payment, not order status. No transition timestamps or reasons. | `status CHECK (status IN ('pending_verification', …, 'delivered'))`. | The lifecycle in contract §7, validated by a state machine, with `sales.order.<status>` events. Payment status lives in `books`. The voice → advance escalation is added per ADR-0009. |
| E-DAT-09 | S2 | **No audit log.** Who changed a price, overrode a risk decision or changed a setting? | Absent. | `platform.audit_log` via `Audit.Record` inside the business transaction. |
| E-DAT-10 | S2 | **The score is stored without its inputs, version or reasons**, so it can be neither explained nor recalibrated. | `orders.fraud_risk_score NUMERIC(5,2)`. | `shield` assessments store score, probability, confidence, reasons, `model_version` and an input snapshot. |
| E-DAT-11 | S2 | **The advance fee is a boolean.** It has no amount paid, provider, transaction ID, refund state or timestamps. | `advance_fee_paid BOOLEAN`. | Wallet payment records (bKash/Nagad `trxID`) posted to `books`. |
| E-DAT-12 | S2 | **Modules B, C and D have no tables**: no conversations, messages, channel identities, live sessions, courier parcels or ad spend and attribution. | SDN §1. | `closer`, `live`, `shield` and `pulse` schemas (module docs in `kb/architecture/modules/`). |
| E-DAT-13 | S2 | **`ON DELETE CASCADE` from products into event pricing**, with no soft delete. Deleting a SKU silently rewrites pricing history, and it would orphan order history once lines exist. | `REFERENCES products(id) ON DELETE CASCADE`. | `archived_at` soft delete for catalog items. No cascades from master data into history. |
| E-DAT-14 | S3 | Random UUIDv4 primary keys fragment B-tree indexes on large, append-heavy tables. | `uuid_generate_v4()`. | UUIDv7 generated in Go (contract §5). |
| E-DAT-15 | S3 | No `updated_at` and no `version` column for optimistic locking where edits race (two agents editing the same order). | All tables. | `updated_at` plus `version int` where needed (contract §5). |
| E-DAT-16 | S3 | `merchants.phone_number` is `UNIQUE`, and there is no users or roles model. One owner phone can't run two brands, and staff can't have their own logins. | `merchants(… phone_number UNIQUE …)`. | `identity`: tenants → companies → users with roles (contract §10). |
| E-DAT-17 | S3 | The channel CHECK constraint hard-codes four channels. Web checkout, phone, walk-in or POS, and TikTok each need a migration. | `orders.channel CHECK (…)`. | `contracts.Channel` value type, extended through module manifests. |
| E-DAT-18 | S3 | `is_seasonal` isn't constrained to require both months. An event's `end_date ≥ start_date` isn't checked. | `products`, `product_event_pricing`. | Validated in the domain layer and as DB CHECKs. |

---

## 7. Security and privacy

### 7.1 Why salted SHA-256 fails for phone numbers

Bangladeshi mobile numbers follow the pattern `01[3-9]XXXXXXXX`: seven operator prefixes followed by eight free digits,
so there are **7 × 10⁸ ≈ 700 million candidates**. Public hashcat benchmarks put a single consumer GPU on the order of
**10¹⁰ SHA-256 hashes per second** *(est.)*, so the entire space hashes in under **0.1 s**. Even a laptop CPU at
roughly 10⁷ hashes per second finishes in about 70 s *(est.)*.

A salt doesn't help:

- If the salt is shared, so that hashes can be joined across merchants, the attacker computes the space once with that salt.
- If the salt is per record, cross-merchant joins become impossible, which defeats the purpose.

The fix is a **keyed** function whose key never leaves the server side: `HMAC-SHA256(pepper, E.164)`. The pepper is held in a
secret store or KMS and rotated with dual-keying. Two further controls are needed:

- **k-anonymity release thresholds.** A network signal is returned only once at least *k* distinct merchants and at least *n* outcomes contributed.
- **Oracle controls.** Lookups happen only for real orders, with per-tenant rate limits, an audit trail, and coarse output (reason codes, never per-merchant counts).

Without those, the lookup API is itself an enumeration oracle ([ADR-0010](../adr/0010-phone-pseudonymisation-hmac.md)).

### 7.2 Findings

| ID | Sev | Finding | Evidence | Remediation adopted |
|---|:-:|---|---|---|
| E-SEC-01 | S1 | **Salted SHA-256 phone pseudonymisation is reversible** (see §7.1). | SDN §3A: "phone numbers are hashed using SHA-256 with a salt". | HMAC-SHA256 with a server-side pepper (`OWLETLY_PII_PEPPER`), plus k-anonymity thresholds and oracle controls ([ADR-0010](../adr/0010-phone-pseudonymisation-hmac.md)). |
| E-SEC-02 | S1 | **The design contradicts itself.** The privacy section promises hashing, but the schema stores raw phone numbers as the cross-merchant key and as a globally unique customer key (E-DAT-02, E-DAT-03). | SDN §1 vs §3A. | Contract §5 PII rule. Contradictions like this are now caught by KB review ([ADR-0020](../adr/0020-knowledge-base-as-code.md)). |
| E-SEC-03 | S2 | **No legal basis for cross-merchant sharing.** Bangladesh's **Personal Data Protection Ordinance 2025** was gazetted on 6 November 2025 and amended in February 2026, and was reportedly enacted by Parliament in April 2026 (*confirm with counsel*). It requires informed, specific, withdrawable consent, makes the data fiduciary liable for its processors, and sets fines of 1–5% of turnover, with an **18-month transition (to about May 2027)** ([BD-SCL compliance note](https://bd-scl.com/insights/personal-data-protection-ordinance-2025-compliance.html); [Digital Policy Alert](https://digitalpolicyalert.org/event/38601-president-implemented-personal-data-protection-amendment-ordinance-2026-ordinance-no-23-of-2026), accessed 2026-11-17). | SDN §3A cites "privacy" without any legal framing. | PRD v2 §8.4: network opt-in with give-to-get, a merchant data-sharing agreement, shopper notice at checkout, contest and erasure flows, and a privacy programme to finish before the transition ends. |
| E-SEC-04 | S2 | **Data residency is not considered.** The PDPO and the Cyber Security Ordinance 2025 require a Bangladesh copy for *restricted* personal data and for Critical Information Infrastructure. The February 2026 amendment narrowed the scope from all user data ([TechWorldBD, 2026-01-10](https://en.techworldbd.com/news/325), accessed 2026-11-17). | Absent. | Residency is a country-pack setting. A Bangladesh-region deployment option is in Horizon 1 (PRD v2 §8.5). |
| E-SEC-05 | S2 | **No authorisation model.** "JWT/OAuth authentication" is mentioned, but there are no roles, permissions, API keys or least privilege. | ARCH §2A. | Roles and permissions plus `httpx.Require(...)`. API keys use the `owletly_sk_` prefix (contract §10). |
| E-SEC-06 | S2 | **Webhook verification is unspecified.** Meta signs payloads with `X-Hub-Signature-256` (HMAC-SHA256). Wallet callbacks must be confirmed by a server-side query, never trusted from redirect parameters. | ARCH §2A: "webhook validation". | Constant-time HMAC verification per provider. Payments are confirmed through the wallet's verify API (contract §13). |
| E-SEC-07 | S2 | **Public links are unspecified.** Checkout and private-reply links carry order context; if unsigned or permanent, they can be enumerated or replayed. | PRD §3 Module B (landing page), live engine. | Signed, expiring links (`OWLETLY_LINK_SECRET`) with no PII in the URL (`contracts.Links`). |
| E-SEC-08 | S2 | **Automated voice calls lack consent, disclosure and calling-hours rules.** A synthesized voice must say it is automated, name the merchant, and respect quiet hours and retry limits. | PRD §3 Module C; ARCH §2D. | Shield settings: calling window (default 09:00–21:00 Asia/Dhaka), maximum attempts, and a mandatory disclosure line in the voice script. Operator and telecom-regulator rules are confirmed with the telephony partner. |
| E-SEC-09 | S3 | **LLM-specific risks are missing**: prompt injection from customer text, hallucinated prices or discounts, and PII sent to third-party models. | ARCH §2C. | Guardrail: the LLM never states a price or stock level it was not given. The intent set is closed. PII is minimised. A deterministic fallback always exists ([ADR-0011](../adr/0011-owletly-brain-ai-service.md), contract §9). |
| E-SEC-10 | S3 | Per-tenant credential storage, rotation and masking are unspecified. | SDN §3C. | Credentials are never logged and shown masked in ops (contract §8). Rotation is covered by a runbook. |
| E-SEC-11 | S3 | **Advance-payment rules are not considered.** Bangladesh's Digital Commerce Operation Guidelines 2021, which apply to online pages *including social-media sellers*, limit advances and set delivery and refund deadlines (for example a 10% advance unless the product is ready to ship within 48 hours, 5- and 10-day delivery windows, and refund timelines) ([The Daily Star](https://www.thedailystar.net/node/3171656); [TBS](https://www.tbsnews.net/economy/e-commerce-cos-must-deliver-products-within-5-days-268159), accessed 2026-11-17; *verify the current text with counsel*). | PRD §3 Module C, advance-fee gateway. | The advance fee defaults to the **delivery charge only**. A country-pack cap applies. A **48-hour dispatch SLA timer** and an auto-refund workflow run on every advance-paid order. Escrow integration is a Horizon 2 option. |

**Kept from v1 (good instincts):** official Meta APIs only, with no QR-linking or unofficial WhatsApp clients
([ADR-0013](../adr/0013-official-meta-cloud-apis-only.md)); vaulted, scoped integration credentials; Redis caching for hot catalog and pricing
answers; asynchronous heavy work off the webhook path.

---

## 8. Phasing

| ID | Sev | Finding | Evidence | Remediation adopted |
|---|:-:|---|---|---|
| E-PHA-01 | S1 | **Phase 1 builds the gate before the door.** Fraud scoring needs an order (value, lines, customer identity), outcomes (courier tracking: delivered, refused, returned), a place to act (the dispatch state machine) and a ledger to prove savings. Built alone, it is a "courier ratio checker", a crowded and commoditised category (E-ALG-16). | Phasing diagram: PHASE 1 is the Fraud Protection Engine; PHASE 2 is Core ERP Integration. | **Genesis v0.1** builds platform, books, stock, crm and sales first, and ships shield **in the same release** as the launch wedge ([roadmap](roadmap.md) §2). |
| E-PHA-02 | S2 | **Dependencies are inverted.** The net-realised-profit dashboard (Phase 3) needs COGS, courier fees and refusal losses from a ledger, but the ledger is never explicitly phased. | PHASE 2–3 boxes. | `books` is in Genesis, and `pulse` reads from the ledger. |
| E-PHA-03 | S2 | **No exit criteria, outcomes, time boxes or owners** for any phase. | Phasing diagram. | Every Horizon has outcomes, exit criteria and dependencies ([roadmap](roadmap.md)). |
| E-PHA-04 | S2 | **Operations, observability, security hardening, importers and compliance are missing from every phase.** | Phasing diagram. | Ops console and telemetry in Genesis. Security review, PDPO programme and importers in Horizon 1. |
| E-PHA-05 | S3 | Gamification (cheap, and drives conversion) sits behind WebAR (expensive) in Phase 4. | PHASE 4. | `play` foundations in Genesis. AR depth gated to Horizon 2. |
| E-PHA-06 | S3 | No migration story. Odoo competitors win deals by importing; v1 assumes greenfield merchants. | Absent. | Odoo, Shopify, WooCommerce and CSV importers in Horizon 1 ([competitive analysis](competitive-analysis-odoo.md) §6). |

---

## 9. Brand

The full rationale and the measured contrast table are in [`../brand/brand-guidelines.md`](../brand/brand-guidelines.md).

| ID | Sev | Finding | Evidence | Remediation adopted |
|---|:-:|---|---|---|
| E-BRA-01 | S2 | **Two competing identities.** The flat **s●la** family is systematic, scalable and ownable. The gradient-sun logo has glossy 2010s styling, a lens flare that cannot reproduce in one colour, poor legibility at favicon size, and custom letterforms that clash with Poppins. | `owletly-brand-family.png` vs `sola-gradient-logo.png`. | The flat family is the **master identity**. The gradient sun is **demoted to marketing hero art only** (website hero, decks, launch video), never in product UI, favicons, invoices, receipts or labels ([ADR-0017](../adr/0017-brand-system-flat-family.md); [brand guidelines](../brand/brand-guidelines.md) §2). |
| E-BRA-02 | S2 | **Five products had no brand home.** The family covers only closer, books, live and try. PRD Modules C (fraud and logistics) and D (marketing and profit), plus inventory, games and the control plane, have no name. | Family image vs PRD §3. | New products: **Owletly shield** (`#2563EB`), **Owletly pulse** (`#BE185D`), **Owletly stock** (`#4D7C0F`), **Owletly play** (`#CA8A04`), **Owletly ops** (ink with orange dot). |
| E-BRA-03 | S2 | **Contrast failures** (measured with WCAG 2.x relative luminance on cream `#FBF8F2`). Closer orange is **2.88:1** and play gold **2.77:1**, both failing even the 3:1 large-text threshold. Books teal is 3.91:1 and live red 4.36:1, which pass for large text only. On ink `#1C1917`: pulse is **2.90:1**, try 3.24:1, shield 3.38:1, stock 3.50:1. | Measured; see the brand guidelines §4. | Text-safe variants for light and dark surfaces. Product colour is an *accent*, never body text below AA. |
| E-BRA-04 | S3 | **No naming grammar**: closer is an agent noun, books a noun, live an adjective, try a verb. | Family image. | Rule: one short lowercase English word naming the *outcome or object*, readable by Bangla speakers (brand guidelines §3). |
| E-BRA-05 | S3 | **No Bengali typography.** Poppins has no Bengali glyphs. | n/a | Hind Siliguri (Bengali, from Poppins' foundry, ITF), with Noto Sans Bengali as fallback. Already in `brand/tokens.json`. |
| E-BRA-06 | S3 | **No voice and tone guidance**, especially for sensitive moments: asking a shopper for an advance fee, or an automated call. | n/a | Voice and tone section in English and Bengali, with microcopy for each moment. |
| E-BRA-07 | S3 | **Name-clearance risk.** A US payments company has traded as **"Sola"** since October 2024 (Fidelity Payment Services and Cardknox rebrand, [Business Wire](https://www.businesswire.com/news/home/20241023615823/en/), accessed 2026-11-17). "Sola" also means "alone" (feminine) in Spanish and Italian, and in South Asia evokes the colonial *sola topi* pith helmet. Positive associations include *sol* (sun) and Bengal's শোলা (shola) pith craft. | n/a | A trademark search in Bangladesh (DPDT) and target markets for Nice classes 9, 35, 36 and 42. Always pair the mark with a descriptor in conflicting markets ("sola, business OS"). |
| E-BRA-08 | S4 | No monochrome or one-colour logo variants for stamps, receipts and thermal printers (relevant for courier labels and POS). | n/a | Mono variants requested from the brand pipeline (brand guidelines §6.4). |

---

## 10. Remediation map (finding → decision record)

| Decision record | Resolves |
|---|---|
| [ADR-0002](../adr/0002-go-modular-monolith.md) Go modular monolith | E-ARC-05, E-ARC-11 |
| [ADR-0003](../adr/0003-postgres-schema-per-module-forced-rls.md) Postgres schema-per-module + forced RLS | E-ARC-02, E-DAT-02, E-DAT-07 |
| [ADR-0004](../adr/0004-pgvector-for-embeddings.md) pgvector | E-ARC-12 |
| [ADR-0005](../adr/0005-transactional-outbox-nats-jetstream.md) Outbox + NATS JetStream | E-ARC-01, E-ARC-03 |
| [ADR-0006](../adr/0006-postgres-skip-locked-job-queue.md) Postgres job queue | E-ARC-04 |
| [ADR-0007](../adr/0007-money-integer-minor-units.md) Money in integer minor units | E-DAT-06 |
| [ADR-0008](../adr/0008-immutable-double-entry-ledger.md) Immutable double-entry ledger | E-DAT-04, E-SCO-03, E-PHA-02 |
| [ADR-0009](../adr/0009-shield-risk-score-v2.md) Shield Risk Score v2 | E-ALG-01…11, E-ALG-14, E-ALG-15, E-DAT-10 |
| [ADR-0010](../adr/0010-phone-pseudonymisation-hmac.md) HMAC phone pseudonymisation | E-SEC-01, E-SEC-02, E-DAT-03, E-ALG-16 |
| [ADR-0011](../adr/0011-owletly-brain-ai-service.md) owletly-brain AI service | E-ARC-13, E-SEC-09, E-ARC-11 |
| [ADR-0012](../adr/0012-integration-ports-and-simulators.md) Simulators-first integrations | E-ARC-08, E-ALG-16 |
| [ADR-0013](../adr/0013-official-meta-cloud-apis-only.md) Official Meta APIs only | E-ARC-09, E-SCO-10 |
| [ADR-0014](../adr/0014-manifest-driven-ops-control-plane.md) Manifest-driven ops control plane | E-ARC-06, E-SCO-06 |
| [ADR-0015](../adr/0015-rest-json-api-conventions.md) API conventions | E-ARC-14, E-SEC-05 |
| [ADR-0016](../adr/0016-frontend-react-vite-three-apps.md) Frontend stack | E-ARC-15 |
| [ADR-0017](../adr/0017-brand-system-flat-family.md) Brand system | E-BRA-01…08, E-VIS-04 |
| [ADR-0018](../adr/0018-edge-and-ingress.md) Edge / Envoy | E-ARC-06, E-ARC-17 |
| [ADR-0019](../adr/0019-country-packs.md) Country packs | E-SCO-07, E-SCO-08, E-SCO-02, E-SEC-04, E-SEC-11 |
| [ADR-0020](../adr/0020-knowledge-base-as-code.md) KB as code | E-ARC-16, E-SEC-02 |
| [PRD v2](prd-v2.md) · [roadmap](roadmap.md) · [competitive analysis](competitive-analysis-odoo.md) | E-VIS-*, E-SCO-*, E-PHA-*, E-SEC-03 |

## 11. What v1 got right, and v2 keeps

- **The wedge.** Conversational selling plus COD risk gating plus courier and wallet integration is a combination incumbent ERPs don't offer.
- **Bengali, English and Banglish as first-class languages**, voice notes included.
- **Seasonal, off-season and festival pricing.** This is how Bangladeshi merchants actually price, and the AI must quote correctly.
- **Live commerce** with timed stock locks and private checkout links.
- **Profit after RTO.** The metric merchants actually feel.
- **Official Meta APIs only.** This avoids the account-ban risk of QR-linking tools.
- **A Go core plus a Python ML sidecar.** The right languages for each job.

## 12. Audit of our own remediation (2026-11-18)

A remediation that nobody checks becomes the next v1. We re-measured the brand tokens and generated logos adopted under
[ADR-0017](../adr/0017-brand-system-flat-family.md), and the fraud model adopted under [ADR-0009](../adr/0009-shield-risk-score-v2.md).
These findings are **not** counted in the v1 scorecard. The files belong to other owners, so each fix is specified here and
in the [brand guidelines](../brand/brand-guidelines.md) §4.4 and handed over as a follow-up.

| ID | Sev | Finding | Evidence (WCAG 2.x relative luminance, computed) | Required fix | Owner |
|---|:-:|---|---|---|---|
| A-01 | S2 | Light-theme `accent-strong` `#C2540A` is used for text and links but fails AA. | 4.34:1 on cream; 4.12:1 on `surface-2`; 3.91:1 on `sunken`. | `#AF4B08`, the closer text-safe orange (5.17:1 on cream, ≥4.6:1 on every light surface, OKLCH hue preserved). One token for both roles. | `brand/tokens.json`, `packages/ui` |
| A-02 | S2 | Light-theme focus ring `#F26B0F` fails the 3:1 non-text minimum (WCAG 2.2 SC 1.4.11). | 2.88:1 on cream. | Focus ring uses `accent-strong` (fixed) or a 2 px ink inner ring plus an orange outer ring. | `brand/tokens.json` |
| A-03 | S2 | White labels on closer-orange and play-gold fills fail AA. | White on `#F26B0F` is 3.05:1; on `#CA8A04` 2.94:1. | Ink labels on orange and gold (5.73:1 and 5.95:1), or text-safe fills. | `packages/ui` |
| A-04 | S3 | `-dark` lockups reuse the light product colour for the product name. On ink, pulse falls below 3:1, and shield, try and stock look dim. | Product word on ink: pulse 2.90, try 3.24, shield 3.38, stock 3.50. | Product name on dark uses the on-dark tint from the brand guidelines §4.3; the dot keeps the master colour. | `brand/scripts/build_logos.py` |
| A-05 | S3 | Light `text-subtle` `#78716C` passes on cream (4.53) but not on tinted surfaces. | 4.30:1 on `surface-2`; 4.08:1 on `sunken`. | `#6F6863`, or restrict `text-subtle` to `bg` and `surface`. | `brand/tokens.json` |
| A-06 | S4 | No one-colour (mono) lockups yet for thermal receipts and courier labels. E-BRA-08 is still open. | `brand/logos/svg/` has light, dark, dot and app icons only. | `*-mono-ink.svg` and `*-mono-white.svg` per the brand guidelines §6.4. | `brand/scripts/build_logos.py` |
| A-07 | S3 | SRS-2 escalates pure refusers to advance fee slowly. | See §5.4, R-SRS-01. | Calibration gate, then possibly `srs-2.1`. | shield |
