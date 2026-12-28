# Owletly knowledge base

> Owner: Architecture · Created 2026-11-17 · Last reviewed 2026-12-25 (public beta track C: [ADR-0030](adr/0030-agent-runtime-and-owner-policies.md), [`modules/pilot.md`](architecture/modules/pilot.md) and [`runbooks/autopilot.md`](runbooks/autopilot.md) are mapped; track B: [ADR-0029](adr/0029-branches-branch-scoped-roles-and-pos.md), [`modules/pos.md`](architecture/modules/pos.md), [`runbooks/pos.md`](runbooks/pos.md) and the retail VAT and fiscal-device research [`legal/research/retail-vat-and-efd.md`](legal/research/retail-vat-and-efd.md) are mapped); 2026-12-22 (dev merged: Vercel for the owletly.com site and the demo, see [web-hosting §3.2](runbooks/web-hosting.md#32-vercel)); 2026-12-11 (**v0.7 alpha**: [ADR-0026](adr/0026-alpha-on-production-and-sovereign-stack.md), the alpha plan, the pricing proposal, the outreach and legal drafts, the identity and notify module documents and seven runbooks for the deploy, backups, monitoring, email and SMS, AI models, accounts and the go-live checklist are mapped); earlier review 2026-12-05 (**v0.6 Owletly connect**: [ADR-0025](adr/0025-owletly-connect-commerce-platforms.md) is mapped with the connect module, the open platform, eight platform documents and the connect runbook; the same day's minor fixes added the web-hosting runbook, the name-casing inventory and the generated Word edition of PRD v2; every file below exists and every relative link in this index resolves; earlier review 2026-12-04, **v0.5 Owletly rebrand**: [ADR-0023](adr/0023-rebrand-to-owletly.md) is mapped, the living documents say Owletly, dated records keep the former name Sola with a note, every file below exists and every relative link resolves; earlier reviews 2026-12-03 v0.4 Bangladesh card contingency, 2026-12-02 v0.3 Tax, revenue & advance fee and v0.2 Payments, and 2026-12-01 Genesis v0.1)
>
> **Renamed to Owletly (2026-12-03, D-661 to D-664, [ADR-0023](adr/0023-rebrand-to-owletly.md); internal names 2026-12-04, D-738, [ADR-0024](adr/0024-full-rename-to-owletly.md)).**
> Living documents use the current names (owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR) and identifiers (`owletly-core`, `owletly-brain`, `OWLETLY_*`,
> `@owletly/*`, stream `OWLETLY`). **Append-only records keep the old name as written:** the decision log, the logbook, changelog entries before v0.5.1,
> the PRD v1 mirror, the superseded brand ADR-0017 and ADR-0023 itself. Other dated records (ADR bodies, research, the v1 evaluation, the founders' questions)
> were renamed mechanically by D-738 and carry a naming note; that rename is the one sanctioned edit of accepted ADR bodies (§4.1).
>
> This directory is Owletly's institutional memory: what we are building, how it is built, why it is built
> that way, what went wrong and how to operate it. It lives in the monorepo so it changes in the same pull
> request as the code (ADR-0020) and is served read-only in the ops console (`GET /ops/v1/kb`).

Contents: 1 Start here · 2 Map of the KB · 3 ADR index · 4 Conventions · 5 How to contribute ·
6 Ownership · 7 Tooling

---

## 1. Start here

A new engineer (human or agent) should read these in order. Allow about half a day.

| Step | Read | Why | Time |
|---|---|---|---|
| 1 | [`architecture/00-architecture-contract.md`](architecture/00-architecture-contract.md) | **Binding.** Module system, data rules, events, ports, API and security bar. Everything else explains or extends it. | 45 min |
| 2 | [`product/prd-v2.md`](product/prd-v2.md) §1–5 | What Owletly is for and the product family (owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR, and the Owletly parent with its ops console). | 45 min |
| 3 | [`architecture/overview.md`](architecture/overview.md) | C4 context/containers/components, module dependency graph, the four key runtime flows. | 45 min |
| 4 | ADRs [0002](adr/0002-go-modular-monolith.md), [0003](adr/0003-postgres-schema-per-module-forced-rls.md), [0005](adr/0005-transactional-outbox-nats-jetstream.md), [0012](adr/0012-integration-ports-and-simulators.md), [0014](adr/0014-manifest-driven-ops-control-plane.md) | The five decisions every module depends on: monolith + ports, RLS tenancy, outbox events, simulators, manifest-driven ops. | 60 min |
| 5 | [`architecture/data-model.md`](architecture/data-model.md), [`architecture/event-catalog.md`](architecture/event-catalog.md) | The real schema (238 tables in 20 schemas, recounted 2026-12-25) and the real events (every published type, who consumes what), plus the conventions you will apply in your first migration and first event. | 40 min |
| 6 | [`architecture/security.md`](architecture/security.md) §1–4 | Trust boundaries, tenancy, webhook and link verification — the mistakes that become incidents. | 30 min |
| 7 | [`runbooks/local-dev.md`](runbooks/local-dev.md) | Get the stack running with the demo tenant; log in as `owner@dhakathreads.test`. | 30 min |
| 8 | [`architecture/modules/README.md`](architecture/modules/README.md) and your module's doc | The template every module documents itself with. | 15 min |
| 9 | [`logbook/bugs.md`](logbook/bugs.md) (skim), [`changelog.md`](changelog.md) (Genesis v0.1, v0.2 Payments, v0.3 Tax, revenue & advance fee, v0.4, v0.5 Owletly rebrand and v0.6 Owletly connect entries), [`product/roadmap.md`](product/roadmap.md) §2.7 and §3.6 | What has already gone wrong, what Genesis and the payments phase delivered and what is still open. | 20 min |

Working on a specific area? Add: **Owletly connect** (stores, marketplaces, catalogs, Meta one-click connect, the open platform) → [ADR-0025](adr/0025-owletly-connect-commerce-platforms.md), [`modules/connect.md`](architecture/modules/connect.md), [`open-platform.md`](architecture/open-platform.md) (API-key scopes, outbound webhooks, MCP, the AI listing writer), the platform documents in [`integrations/`](architecture/integrations/README.md) §1.1 (Meta: [`meta.md`](architecture/integrations/meta.md)), [`runbooks/connect.md`](runbooks/connect.md), [`security.md`](architecture/security.md) §3.6 and §3.7 and [`overview.md` §10.11](architecture/overview.md); the brand, the product family or motion → [ADR-0023](adr/0023-rebrand-to-owletly.md), [`brand/brand-guidelines.md`](brand/brand-guidelines.md) and [`brand/motion.md`](brand/motion.md); how the name is written ("Owletly" in text; the founders answered B-01 with D-1081, the logo wordmark waits on CF-16) → [`product/name-casing-inventory.md`](product/name-casing-inventory.md); owlEDU (the merchant academy) → [`modules/edu.md`](architecture/modules/edu.md); payments and billing → [ADR-0021](adr/0021-payment-providers.md) (accepted; read its implementation status and the v0.3 and v0.4 notes), [`modules/payments.md`](architecture/modules/payments.md),
[`modules/billing.md`](architecture/modules/billing.md), [`runbooks/payments.md`](runbooks/payments.md) and [ADR-0019](adr/0019-country-packs.md) (rails follow the country pack); a payment provider's own API, fees and limits, or the **Bangladesh card contingency** (if bKash or Nagad rejects Owletly) → [`architecture/integrations/`](architecture/integrations/README.md) and runbook §3.3; tax, VAT / GST, revenue reporting or anything
legal → [ADR-0022](adr/0022-tax-per-market-country-locked.md), [`runbooks/tax.md`](runbooks/tax.md) and the research in [`legal/`](legal/README.md) (**not legal or tax advice, not reviewed by counsel**); shield → [`architecture/fraud-scoring.md`](architecture/fraud-scoring.md) (binding spec, test
vectors); closer/brain → [`architecture/ai.md`](architecture/ai.md); books → ADR-0007, ADR-0008 and
[`overview.md` §6.3](architecture/overview.md); ops/on-call → [`runbooks/`](#2-map-of-the-kb) and
[`logbook/incidents/README.md`](logbook/incidents/README.md).

## 2. Map of the KB

Every file that exists in `kb/` is listed here (151 files at 2026-12-25: 141 Markdown documents, six of them the onboarding pages of §2.8, 3 JSON files, 2 Python scripts with their `requirements.txt` and `ruff.toml`, and 3 PRD-v1 images; 136 files at 2026-12-22; 100 files at 2026-12-05; the
source and generated brand art live outside `kb/`, in the repo-root `brand/`). Status: **binding** (changes need an ADR), **living** (kept current by its owner),
**historical**.

### 2.1 Product (`product/`, owner Product)

| File | Contents | Status |
|---|---|---|
| [`product/prd-v2.md`](product/prd-v2.md) | PRD v2: strategy, product family (Owletly, owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR), requirements, NFRs and SLOs, pricing hypothesis, risks, Owletly connect (§5.12); carries the v0.5 rename note. Its Word edition, `owletly PRD v2.docx` at the repository root, is generated from it (`product/tools/prd_docx.py`) | current |
| [`product/roadmap.md`](product/roadmap.md) | Genesis v0.1 and the horizons, exit criteria, **delivery status at 2026-12-01**, Payments track and its built-versus-gated status (§3.6), the rebrand (§3.7) and **Owletly connect** built versus gated (§3.8) | living |
| [`product/evaluation-v1.md`](product/evaluation-v1.md) | Evaluation of PRD v1: findings and the v2 response (written under the former name Sola; rename note on top) | historical |
| [`product/competitive-analysis-odoo.md`](product/competitive-analysis-odoo.md) | Owletly (formerly Sola) versus Odoo; dated 2026-11-17, with a rename note | living |
| [`product/glossary.md`](product/glossary.md) | Terms used across the KB, including Owletly connect's (§5.1: connection, listing link, channel-held, clearing, `platform_collected`, consent binding, scoped API key, MCP server) | living |
| [`product/name-casing-inventory.md`](product/name-casing-inventory.md) | How the name is written ("owletly", "Owletly") across product strings, invoices, manifests and documents, counted per group and file, the change each answer to founders' question B-01 needs, and answer C (D-1081, "Owletly" everywhere) as applied to the KB on 2026-12-19 (BUG-0651) | living (a snapshot; the tool refreshes it) |
| [`product/alpha-plan.md`](product/alpha-plan.md) | The alpha and launch plan from the founders' answers of 2026-12-07 (D-1019..D-1119, later answers D-1120..D-1128): phases 1-5 with tasks (P1-*, P2a-P2w), testers and data, the public-launch gates, accounts Lumetrix needs, the 31 conflicts and proposals (§11), the draft letter to bKash | living |
| [`product/beta-plan.md`](product/beta-plan.md) | the public beta with every feature (founder's ask of 2026-12-22): scope, where the code stands, six engineering tracks with sizes, founder gates with lead times, the critical path and date range, the decisions (resolved by their defaults on 2026-12-22, D-1677 to D-1694) | draft |
| [`product/pricing.md`](product/pricing.md) | Pricing v2 (2026-12-11, D-1121, D-1124): action tokens, Free start, Pay as you go and monthly plans per product, token packs and bundles, against the market and Owletly's own cost; replaces the per-module list of 2026-12-07; **approved** by the founders on 2026-12-11 (D-1130 to D-1136) and fixed by them on 2026-12-12 (v2.2, §8.1) | approved |
| [`product/pricing-v2.json`](product/pricing-v2.json) | The machine-readable pricing v2 catalogue billing loads (actions and their tokens, products and tiers, packs, bundles; `status: "approved"`); embedded in core as `pricing_v2.json` and kept equal by `TestPricingV2MatchesKB` | approved |
| [`product/outreach/bkash-email-2026-12.md`](product/outreach/bkash-email-2026-12.md), [`product/outreach/nagad-note-2026-12.md`](product/outreach/nagad-note-2026-12.md) | Drafts for the founders to send: the written questions to bKash (P1-14) and the Nagad note (P1-15, Nagad for Owletly's own subscriptions only) | draft |
| [`product/tools/prd_docx.py`](product/tools/prd_docx.py) (with [`prd_docx_word.py`](product/tools/prd_docx_word.py)), [`product/tools/name_casing_scan.py`](product/tools/name_casing_scan.py) | Generators: the Word edition of PRD v2 from `prd-v2.md` (python-docx), and the name-casing scanner with `--plan` / `--apply` for B-01 (answer `C` is the founders' D-1081; `--under` limits it to some paths; standard library only) | living |
| [`product/prd-v1-original.md`](product/prd-v1-original.md) and [`prd-v1-assets/`](product/prd-v1-assets/) (3 diagrams) | The original PRD, mirrored from `Project SOLA Draft.docx` (the dated Word file keeps the former name) | historical |

### 2.2 Architecture (`architecture/`)

| File | Contents | Owner | Status |
|---|---|---|---|
| [`architecture/00-architecture-contract.md`](architecture/00-architecture-contract.md) | The binding contract: module system, data, events, ports, API, security bar | Platform | **binding** (changes need an ADR) |
| [`architecture/overview.md`](architecture/overview.md) | C4 L1–L3, dependency graph, runtime flows (including payments Flow A and Flow B, §6.5 and §6.6), deployment, scaling, quality targets, and **§10 as built** (modules, ports, integrations live versus simulated, ops control plane, **§10.7 payments rails and adapters**, **§10.9 the Bangladesh card contingency**, **§10.11 Owletly connect**) | Architecture | living |
| [`architecture/data-model.md`](architecture/data-model.md) | Platform schema and **every module schema as built**: 238 tables in 20 schemas (recounted 2026-12-25; with `payments` and `billing`, the v0.3 tax, revenue and advance-fee tables, owlEDU's `edu` and Owletly connect's `connect`), RLS status, cross-module uuid references, per-module diagrams | Architecture + module teams | living |
| [`architecture/event-catalog.md`](architecture/event-catalog.md) | Every published event type and consumed pattern, with the counts the manifests give (checked by `kb_events_test.go`; including `payments.*`, `billing.*`, shield's refund clock, owlEDU's `edu.*` and Owletly connect's `connect.*`): producer, actual consumers, payload, status (`implemented`, `implemented†`, `planned`) | Architecture + module teams | living |
| [`architecture/security.md`](architecture/security.md) | STRIDE per container (§2.1.1: the console's CSP as built), tenancy and RLS, the open platform (§3.6: API-key scopes, outbound webhooks, MCP) and connect's consent binding (§3.7), webhook and link verification (including payment processors and commerce platforms), PII and card-data scope, secrets, LLM prompt injection, rate limits, audit, supply chain | Architecture / Security | living |
| [`architecture/data-protection/README.md`](architecture/data-protection/README.md) and the five documents beside it: [records of processing](architecture/data-protection/records-of-processing.md), [retention schedule](architecture/data-protection/retention-schedule.md), [DPIA of the shield network](architecture/data-protection/dpia-shield-network.md), [data-subject-request runbook](architecture/data-protection/dsr-runbook.md), [processors](architecture/data-protection/processors.md) | The data-protection artefacts (beta E16, 2026-12-23; no legal conclusions): what each module processes and why, every retention period with the code that enforces it (checked by `TestRetentionScheduleMatchesTheCode`) and the mismatches found, the network ledger's impact assessment, the rights mapped to the E7 flows, and every processor the code can reach with what it receives | Architecture / Security | living |
| [`architecture/ai.md`](architecture/ai.md) | `owletly-brain` design (the AI service behind owlKEEPER), intents, guardrails, retrieval, evaluation, provider strategy and cost, Bengali voice pipeline | AI | living |
| [`architecture/open-platform.md`](architecture/open-platform.md) | Owletly as a platform (ADR-0025 §5-§6): API-key scopes, signed outbound webhooks (wire format, retries, auto-disable, event catalog), the MCP server at `/mcp` (tools, connecting Claude and other assistants), the AI listing writer and its channel limits, Zapier / Make / n8n | Platform (connect) | living |
| [`architecture/compaction.md`](architecture/compaction.md) | The line-of-code reduction without a change in behaviour (D-1695): the rules, the proof (the API-shape snapshot `TestAPIShape`: routes, handlers, manifests, roles, subscriptions, migrations, events, errors and `config.txt`; `TestAPIShapeAnswers`' `answers.txt`, what the running server answers; the SDK and UI surface snapshots and the SDK's `api-requests.txt`; the brain's `api_shape.json` and the telephony gateway's `apishape.txt`) with the routes it does not reach named, the method of measuring, the scc baseline at K0 per area, what deadcode, staticcheck, knip, jscpd, ruff and vulture report, the repeated shapes with their line counts, the shared kits and the generated SDK of K1 to K5, the splits of every file over 800 lines and the guards of K6 (the code budgets per area, the file-length limit, knip and jscpd at their counts, golangci-lint's `dupl` and `gocyclo`, staticcheck's `unused`; [ADR-0033](adr/0033-compaction-and-code-budgets.md)) and the result per area against K0 | Platform | living |
| [`architecture/hosting-topology.md`](architecture/hosting-topology.md) | The hosting-topology audit (2026-12-28): what already lets the web apps and the API run on separate servers, what blocks running backend modules on separate servers (shared transactions, all modules in every process), the staged target topology and the plan; every finding's status and the log of the batches that hosted the front end apart ([ADR-0034](adr/0034-front-end-and-back-end-hosted-apart.md)) | Architecture | audit; front-end split done |
| [`architecture/fraud-scoring.md`](architecture/fraud-scoring.md) | Shield Risk Score v2 (SRS-2): formulas, parameters, test vectors, verification state machine, calibration | Architecture (spec) / Shield (impl.) | **binding** (ADR-0009) |
| [`architecture/integrations/README.md`](architecture/integrations/README.md) | Index of the **provider research** (one document per external provider: API, verify-before-trust sequence, limits, fees, what we could not confirm), the Bangladesh card contingency at a glance with Owletly's role, the open questions it raises and how to add a document | Architecture + module teams | living |
| [`architecture/integrations/sslcommerz.md`](architecture/integrations/sslcommerz.md) | SSLCommerz, a Bangladeshi card gateway on the merchant's own store (Flow B contingency): session, hosted page, IPN, Order Validation API, refunds, limits, fees, PCI posture, verify-before-trust, adapter shape as built, questions Q-S1 to Q-S7 | Payments | living; research, not legal advice; never run against SSLCommerz |
| [`architecture/integrations/stripe-bd-cardholders.md`](architecture/integrations/stripe-bd-cardholders.md) | Stripe and Bangladeshi cardholders paying Owletly on Lumetrix's account (Flow A contingency): currency, 3-D Secure, restrictions, Bangladesh Bank limits as cited; Stripe Connect account types and liability (Flow B) | Billing + Payments | living; research, not legal or tax advice; never run in Stripe test mode |
| [`architecture/integrations/shopify.md`](architecture/integrations/shopify.md) | Shopify for Owletly connect: GraphQL Admin API, expiring offline tokens, cost-based throttling, HMAC and compliance webhooks, refunds, locations | connect | living; research and adapter notes; never run against Shopify (gate F-1) |
| [`architecture/integrations/woocommerce.md`](architecture/integrations/woocommerce.md) | WooCommerce: the key grant (`/wc-auth/v1/authorize`, consent-bound), REST wc/v3, per-shop webhook secrets, the SSRF guard | connect | living; never run against a shop |
| [`architecture/integrations/daraz.md`](architecture/integrations/daraz.md) | Daraz Open Platform (BD, PK, LK, NP): HMAC-SHA256 signing, seller OAuth, orders (COD collected by Daraz), pack and ready-to-ship, statements | connect | living; never run against Daraz (gate F-4) |
| [`architecture/integrations/amazon.md`](architecture/integrations/amazon.md) | Amazon SP-API: orders, listings, FBA inventory, finances, marketplace-facilitator tax, buyer-data roles and the 30-day retention | connect | living; never run against Amazon (gate F-3) |
| [`architecture/integrations/whop.md`](architecture/integrations/whop.md) | Whop: OAuth 2.1 + PKCE or a pasted key, payments and memberships as orders, channel fees, refunds, payouts | connect | living; never run against Whop (gate F-6) |
| [`architecture/integrations/google-merchant.md`](architecture/integrations/google-merchant.md) | Google Merchant API v1: one product per variant, local inventory, product issues, landing links | connect | living; never run against Google (gate F-5) |
| [`architecture/integrations/aliexpress.md`](architecture/integrations/aliexpress.md) | AliExpress dropshipping: signed calls, product import, supplier order placement (Owletly never pays), tracking | connect | living; never run against AliExpress |
| [`architecture/integrations/meta.md`](architecture/integrations/meta.md) | Meta: one-click connect of Pages, Instagram and WhatsApp, the Meta catalog, the Conversions API, data deletion, messaging policy, and the Graph / Marketing API version lifetimes (§2) | closer + connect | living; simulator end to end, never run against Meta (gate F-2) |

### 2.3 Module documents (`architecture/modules/`, owner: each module team)

The template and rules are in [`architecture/modules/README.md`](architecture/modules/README.md). One document per module:

| Module | Document | Product / tier |
|---|---|---|
| `books` | [`modules/books.md`](architecture/modules/books.md) | owlERP · core |
| `stock` | [`modules/stock.md`](architecture/modules/stock.md) | owlERP · core |
| `shield` | [`modules/shield.md`](architecture/modules/shield.md) | owlERP · suite |
| `pulse` | [`modules/pulse.md`](architecture/modules/pulse.md) | owlERP · suite |
| `crm` | [`modules/crm.md`](architecture/modules/crm.md) | owlKEEPER · core |
| `sales` | [`modules/sales.md`](architecture/modules/sales.md) | owlKEEPER · core |
| `checkout` | [`modules/checkout.md`](architecture/modules/checkout.md) | owlKEEPER · suite |
| `closer` | [`modules/closer.md`](architecture/modules/closer.md) | owlKEEPER · suite |
| `play` | [`modules/play.md`](architecture/modules/play.md) | owlKEEPER · extension |
| `live` | [`modules/live.md`](architecture/modules/live.md) | owlLIVE · suite |
| `edu` | [`modules/edu.md`](architecture/modules/edu.md) | owlEDU · suite (new in v0.5) |
| `try` | [`modules/try.md`](architecture/modules/try.md) | owlXR · extension |
| `payments` | [`modules/payments.md`](architecture/modules/payments.md) | Owletly (parent) · core |
| `billing` | [`modules/billing.md`](architecture/modules/billing.md) | Owletly (parent) · platform |
| `ops` | [`modules/ops.md`](architecture/modules/ops.md) | Owletly ops · platform |
| `connect` | [`modules/connect.md`](architecture/modules/connect.md) | Owletly (parent, "Owletly connect") · suite (new in v0.6) |
| `identity` | [`modules/identity.md`](architecture/modules/identity.md) | Owletly (parent) · platform |
| `notify` | [`modules/notify.md`](architecture/modules/notify.md) (Owletly's own email and SMS, owners' alerts, in-app feedback) | Owletly (parent) · platform (new in v0.7) |
| `pos` | [`modules/pos.md`](architecture/modules/pos.md) (counter sales per branch, cash sessions, record-only counter payments, returns; 20 modules are registered in all since pilot) | owlERP · suite (new in the public beta, [ADR-0029](adr/0029-branches-branch-scoped-roles-and-pos.md)) |
| `pilot` | [`modules/pilot.md`](architecture/modules/pilot.md) (the owner-controlled autopilot: the closed action catalogue, the agent principal, the in-process executor, owner policies, the runtime's rules, approvals on the owner's phone, dry run and the digest, the safety stops, the live gates and the plan; runbook [`runbooks/autopilot.md`](runbooks/autopilot.md)) | owlKEEPER · suite (new in the public beta, [ADR-0030](adr/0030-agent-runtime-and-owner-policies.md)) |

The product column follows the family map of [ADR-0023](adr/0023-rebrand-to-owletly.md) and [contract §1](architecture/00-architecture-contract.md) (D-662). Module ids never change with the brand, so a module document is named after its id, not its product. `connect` was added by [ADR-0025](adr/0025-owletly-connect-commerce-platforms.md). `payments` and `billing` were added by [ADR-0021](adr/0021-payment-providers.md) and carry no product brand of their own (functional names inside the parent family, [brand guidelines §3.1](brand/brand-guidelines.md)).

### 2.4 Decisions, logbook and history

| File | Contents | Owner | Status |
|---|---|---|---|
| [`adr/`](adr/) | 30 files: template [`0000`](adr/0000-template.md) and ADRs 0001–0029 (MADR 4), indexed in §3 | Architecture | see §3 |
| [`decisions/decision-log.md`](decisions/decision-log.md) | One row per decision, large (→ ADR) or small (D-NNN) | Architecture (orchestrator) | living |
| [`decisions/decision-log-renumbering-2026-12-12.md`](decisions/decision-log-renumbering-2026-12-12.md) | The old-to-new table for the 283 decision rows renumbered D-1138 to D-1420 on 2026-12-12 (D-1421) | Architecture | historical |
| [`logbook/bugs.md`](logbook/bugs.md) | Every bug found, by anyone, including by tests and review (BUG-NNNN) | everyone (orchestrator) | living |
| [`logbook/incidents/README.md`](logbook/incidents/README.md), [`TEMPLATE.md`](logbook/incidents/TEMPLATE.md) | Incident index, severity matrix and the blameless postmortem template (INC-NNNN; none recorded yet) | Ops | living |
| [`changelog.md`](changelog.md) | Keep-a-Changelog record, from the Genesis v0.1 entry to v0.7 Owletly connect (entries before v0.5.1 keep the former name) | everyone | living |

### 2.5 Runbooks (`runbooks/`, owner Platform / Ops)

| Runbook | Use it to |
|---|---|
| [`runbooks/local-dev.md`](runbooks/local-dev.md) | get the stack and the demo tenant running locally |
| [`runbooks/migrations.md`](runbooks/migrations.md) | write, review and deploy database migrations |
| [`runbooks/outbox-and-events.md`](runbooks/outbox-and-events.md) | inspect lag, dead letters and replays of the event spine |
| [`runbooks/jobs.md`](runbooks/jobs.md) | operate the `SKIP LOCKED` job queue |
| [`runbooks/kill-switch.md`](runbooks/kill-switch.md) | engage and release a kill switch safely |
| [`runbooks/integrations-simulator.md`](runbooks/integrations-simulator.md) | drive the provider simulators and switch to live mode |
| [`runbooks/payments.md`](runbooks/payments.md) | enable bKash or Nagad for a Bangladesh merchant, shield's advance fee on payments (refunds, deadlines, in-flight wallet advances), tax, revenue by settlement account and holder entity and the bKash and Nagad collection rules for Owletly's own invoices (§10),  connect Stripe for an international one, test versus live, webhook endpoints and secret rotation, reconciliation, refunds, disputes, provider kill flags, the sandbox-run gate (bKash, SSLCommerz, Stripe), billing dunning, suspension and manual invoice reconciliation, and **if bKash or Nagad rejects Owletly: the Bangladesh card contingency** (shoppers through SSLCommerz §3.2, the operator procedure §3.3, Owletly's subscription by card §10.5; all dormant until switched on) |
| [`runbooks/tax.md`](runbooks/tax.md) | operate country-locked VAT / GST: who may change what, answer "which tax does this workspace use?", change a country's rate, set Owletly's own issuer, code and price basis, handle workspaces in a country with no regime, add a new country regime, export revenue and tax summaries for the adviser, VAT withheld at source and credit notes, the go-live checklist and recording an adviser's review |
| [`runbooks/connect.md`](runbooks/connect.md) | operate Owletly connect: platform gates and app credentials, a channel that stopped syncing, reconnect and consent confirmation, failed imports, oversell and push-failure pauses, payouts and the clearing account, refunds and reductions, privacy requests and retention, shipments owed to a channel, the kill switches, rewrapping secrets, outbound webhooks and MCP |
| [`runbooks/autopilot.md`](runbooks/autopilot.md) | operate the owner-controlled autopilot: stop it (one tap, the digest's link, the operators' switches), release a stop, an action that paused itself, the actions red team and its live gate, graduation's gates and the rehearsed approval, the daily digest |
| [`runbooks/pos.md`](runbooks/pos.md) | run owlERP POS at the counter: set a register up (methods, the merchant's own bKash number and QR, receipt paper, selling past the stock), a day's close, the offline rules (the queue, sessions, prices, stock), receipt printers and barcode scanners, and what to do with a sale held for the manager |
| [`runbooks/e2e.md`](runbooks/e2e.md) | run the black-box end-to-end suite against the running stack |
| [`runbooks/alpha.md`](runbooks/alpha.md) | run the internal alpha on the production system (prod + simulators with `OWLETLY_ALPHA=1`): configuration refusals, the runtime database role (BUG-0015), operators with two-step login, the console access list, tester workspaces and the demo shop, TEST tools, and `owletly alpha graduate` before going live |
| [`runbooks/alpha-go-live-checklist.md`](runbooks/alpha-go-live-checklist.md) | take the alpha live on the Singapore VPS step by step, then graduate it to live (one-shot) |
| [`runbooks/deploy.md`](runbooks/deploy.md) | provision the server, generate secrets, deploy a signed release, roll back, rehearse the production stack locally (`deploy/prod/`) |
| [`runbooks/backups.md`](runbooks/backups.md) | run, check and restore the restic backups, and read the automated restore test |
| [`runbooks/monitoring.md`](runbooks/monitoring.md) | read the VictoriaMetrics / vmalert / Alertmanager / VictoriaLogs / Grafana stack and answer its alerts |
| [`runbooks/email-and-sms.md`](runbooks/email-and-sms.md) | run Owletly's own mail server and SMS routes, bounces and opt-outs, and the in-app feedback queue |
| [`runbooks/voice.md`](runbooks/voice.md) | run Owletly's voice gateway (Asterisk and owletly-voice-gateway, beta A13): its secrets, settings and network, the trunk questions for gate G2, the softphone end-to-end test and the recorded call, turning automated calls on once a trunk exists, troubleshooting, the Bangla voice and recogniser (self-hosted speech servers, the word-accuracy gates; A13 part 2, [ADR-0032](adr/0032-telephony-gateway-and-bangla-speech.md)) |
| [`runbooks/ai-models.md`](runbooks/ai-models.md) | choose, serve and score the self-hosted model and the cheap API fallbacks (budgets, breakers, may-train policy) |
| [`runbooks/accounts-and-secrets.md`](runbooks/accounts-and-secrets.md) | list every account, key and secret the alpha and the public launch need (no values), who holds each, and how to rotate it |
| [`runbooks/web-hosting.md`](runbooks/web-hosting.md) | host the console, ops and checkout builds with their security headers (CSP, `frame-ancestors`, COOP, HSTS) on Vercel (the owletly.com site, §3.2), Netlify / Cloudflare Pages, nginx, Caddy or Envoy, and verify a deploy |
| [`runbooks/git-workflow.md`](runbooks/git-workflow.md) | branches (`master` production, `dev` integration, `release/*`, topic branches), the flow of a change, releases and tags, the protection rules to configure once the plan allows them (`.github/rulesets/`), hotfixes |
| [`runbooks/demo.md`](runbooks/demo.md) | build, deploy (Vercel §4.4, or Netlify), refresh and take down the shareable static demo (`apps/demo`): the four web apps on recorded answers of the "Dhaka Threads" sample shop, no server, no sign-in, nothing saved; for the team while the server is set up |
| [`runbooks/incident-response.md`](runbooks/incident-response.md) | run an incident from page to postmortem |
| [`runbooks/security-testing.md`](runbooks/security-testing.md) | run the OWASP ZAP baseline against a rehearsal stack (by hand in CI, never a gate), the scope and rules of engagement of the external penetration test, the disclosure channel (`security@`, `/.well-known/security.txt`, `/legal/security`) and the NEW-18 full-access key check |

### 2.6 Legal and regulatory research (`legal/`, owner: the founders with counsel; drafted by engineering)

**Not legal or tax advice.** Research written by engineers and an AI assistant, **not reviewed by counsel or a tax adviser** (each document's *Counsel status* section is empty). It records what public sources say (URL and access date, a confidence level on every
finding), how sure we are and what the product does about it; product code reads it as sourced, country-locked, operator-editable configuration (`verified_by_adviser: false` until an adviser signs it off). Conventions and the list of what is planned but not written are in
the folder README.

| File | Contents | Status |
|---|---|---|
| [`product/founder-questions-v0.3.md`](product/founder-questions-v0.3.md) | The open questions the builds raised for the founders: the 65 of v0.3 (registrations, VAT code for Owletly's subscriptions, advisers, advance-fee policy, bKash auto-debit, Nagad terms, FX source), Q66 to Q75 of the v0.4 card contingency and Q76 to Q87 of the v0.5 rename (how the name is written, trademark, invoice series, provider listings, the internal rename, owlEDU content); tick each as it is decided | open |
| [`product/decision-bank-v0.3.json`](product/decision-bank-v0.3.json) | The machine-readable bank behind the consolidated "Decisions Needed from the patiHash Team" report (47 prioritised questions, adviser packets, accounts, decisions already made, and a coverage map from every earlier question to its report id: P1-16, P2-06 and the others cited in the legal research); it predates the 2026-12-03 contingency, whose questions are in [`architecture/integrations/README.md`](architecture/integrations/README.md) §4, and the 2026-12-04 rename, whose questions (Q76 to Q87) are at the end of [`product/founder-questions-v0.3.md`](product/founder-questions-v0.3.md); written before the rename; the full rename ([ADR-0024](adr/0024-full-rename-to-owletly.md)) updated its names mechanically and nothing else (it is generated data) | open |
| [`legal/README.md`](legal/README.md) | Why the folder exists, the document list, confidence codes (`P`, `S`, `W`, `C`), the rule that rates and limits are configuration with source and `verified_by_adviser`, when to re-research | living |
| [`legal/drafts/README.md`](legal/drafts/README.md) and the drafts beside it: [terms of service](legal/drafts/terms-of-service.md), [privacy policy](legal/drafts/privacy-policy.md), [acceptable use](legal/drafts/acceptable-use.md), [data deletion](legal/drafts/data-deletion.md), [alpha tester agreement](legal/drafts/alpha-tester-agreement.md), [shopper-page footer](legal/drafts/shopper-page-footer.md) | Drafts for the alpha and the launch, rendered on owletly.com under /legal/ with a "Draft for review" note; **not legal advice, not reviewed by a lawyer** | draft |
| [`legal/bangladesh-payments-and-bkash.md`](legal/bangladesh-payments-and-bkash.md) | bKash merchant products and subscription terms, the Payment and Settlement Systems Act 2024, MFS limits, the Digital Commerce Operation Guidelines 2021 and escrow rules (shield's advance fee), consumer, VAT, income-tax, foreign-exchange, data and records law; implications table (finding → product constraint); questions for counsel and bKash (**Q19 to Q22, 2026-12-03: the Bangladesh card contingency**) | research, not reviewed by counsel |
| [`legal/tax-per-market.md`](legal/tax-per-market.md) | Country-locked VAT / GST: Bangladesh VAT (Mushak-6.3, VAT withheld at source, Owletly's own subscription), Australia GST (Lumetrix), the `UNCONFIGURED` catch-all; product constraints C-LOCK, C-BD, C-AU, C-REV; uncertainties; questions for advisers | research, proposed, not reviewed by an adviser |
| [`legal/tax-regimes.proposed.json`](legal/tax-regimes.proposed.json) | The machine-readable seed of the same regimes; `internal/platform/taxpack` is tested against it (`TestParityWithResearchJSON`) | research, proposed |
| [`legal/research/retail-vat-and-efd.md`](legal/research/retail-vat-and-efd.md) | Retail VAT and fiscal devices for owlERP POS (beta track B8, D-1689): what the Act and the NBR's EFD / SDC orders say (the 2018 categories, the EFDMS and Genex, a merchant's own POS through an SDC), what the beta does meanwhile (no device; the Mushak-6.3 fields when the branch has a BIN, the seller kept as sold), the question pack Q1 to Q22 (EFD obligations and thresholds, EFDMS integration or coexistence, the receipt under the BIN threshold, what the receipt must carry) and the sized fiscal-device adapter (8-10 days, a port with a simulator) if integration is confirmed | research, not reviewed by an adviser; no legal conclusions |

Design: [ADR-0022](adr/0022-tax-per-market-country-locked.md); operating it: [`runbooks/tax.md`](runbooks/tax.md); the payment-rail ADR [0021](adr/0021-payment-providers.md) names the counsel items these documents answer to.

### 2.7 Brand and this index

| File | Contents | Owner | Status |
|---|---|---|---|
| [`brand/brand-guidelines.md`](brand/brand-guidelines.md) | The Owletly brand: story and mascot, the five-product family and naming grammar, colour and measured contrast, type, logo construction, voice, shopper-facing rules (source art, generated logos and `tokens.json` live in the repo-root [`brand/`](../brand/) directory; the retired Sola identity is in [`brand/legacy-sola/`](../brand/legacy-sola/)) | Brand | living |
| [`brand/motion.md`](brand/motion.md) | The owl-mascot motion language: states, components, tokens, budgets, reduced motion, where motion is not allowed | Brand + Frontend | living |
| [`README.md`](README.md) | This index and the KB conventions | Architecture | living |

### 2.8 Onboarding (`onboarding/`)

A guided path for a new developer (human or agent) to set up, find their way and get a first change on a pull request within one working day. The pages link to the documents above instead of copying them; when they disagree, the linked document wins.

| File | Contents | Owner | Status |
|---|---|---|---|
| [`onboarding/README.md`](onboarding/README.md) | Start here: what to arrange before day one (access, `gh`, machine, contacts), Owletly in five sentences, who uses it, the one-day plan hour by hour, the one table of standing rules (RLS tenancy, no cross-module imports, the outbox, migrations, money, secrets, D-587, D-746, D-1120, D-1081), what to read in the first week, who owns what, where to ask | Architecture | living |
| [`onboarding/setup.md`](onboarding/setup.md) | Set up your machine: the tools and their pinned versions, clone, `.env`, infrastructure, migrate and seed, core, brain and the web apps, dev logins (development only), the whole-stack check, the tests, the demo site, every day, troubleshooting | Platform | living |
| [`onboarding/codebase-tour.md`](onboarding/codebase-tour.md) | The repository map, the modules, crm file by file, the platform pieces a module relies on, one shopper order traced from the browser through checkout, sales, stock and the outbox to the console (file and symbol pointers, with a script that re-checks them), the web side, where the tests are, the rules in the code | Platform | living |
| [`onboarding/how-we-work.md`](onboarding/how-we-work.md) | Branches and stacked pull requests, the description's sections, commits with a `Verified:` line, CI and the day-one gate, the one pull-request checklist (and who writes the bug and decision logs during a fix round), code style, security and privacy, writing in the KB | Architecture | living |
| [`onboarding/first-tasks.md`](onboarding/first-tasks.md) | A guided first change worked end to end (BUG-0983: failing test, fix, KB, commit, pull request), the check that nobody else is fixing an issue, good first issues and the ones to avoid | Architecture | living |
| [`onboarding/cheat-sheet.md`](onboarding/cheat-sheet.md) | One page to keep open: start, stop and reset, ports, dev logins, everyday commands, the gates, environment variables, simulator outcomes, database recipes, where to find things, the ten questions newcomers ask | Architecture | living |

## 3. ADR index

All ADRs follow [MADR 4](adr/0000-template.md). Every file in `kb/adr/` must appear here (ADR-0001).

| ADR | Title | Status | Date | Supersedes (PRD v1) |
|---|---|---|---|---|
| [0000](adr/0000-template.md) | Template (MADR 4) | — | — | — |
| [0001](adr/0001-record-architecture-decisions.md) | Record architecture decisions as MADR 4 documents in `kb/adr/` | Accepted | 2026-11-17 | — |
| [0002](adr/0002-go-modular-monolith.md) | Go modular monolith ("owletly-core") with extractable modules | Accepted | 2026-11-17 | microservice topology |
| [0003](adr/0003-postgres-schema-per-module-forced-rls.md) | PostgreSQL system of record — schema per module, FORCED RLS, non-superuser app role | Accepted | 2026-11-17 | — |
| [0004](adr/0004-pgvector-for-embeddings.md) | pgvector instead of a separate vector database | Accepted | 2026-11-17 | separate vector DB |
| [0005](adr/0005-transactional-outbox-nats-jetstream.md) | Transactional outbox + NATS JetStream, idempotent consumers, in-process fallback | Accepted | 2026-11-17 | "NATS / Redis" bus |
| [0006](adr/0006-postgres-skip-locked-job-queue.md) | Postgres `SKIP LOCKED` job queue instead of Asynq/Redis | Accepted | 2026-11-17 | Asynq/Redis |
| [0007](adr/0007-money-integer-minor-units.md) | Money as integer minor units + ISO-4217 currency | Accepted | 2026-11-17 | `NUMERIC(10,2)` |
| [0008](adr/0008-immutable-double-entry-ledger.md) | Immutable double-entry ledger; reversal corrections; DB-enforced balance | Accepted | 2026-11-17 | — |
| [0009](adr/0009-shield-risk-score-v2.md) | Shield Risk Score v2 replaces the PRD-v1 fraud formula | Accepted | 2026-11-17 | fraud formula |
| [0010](adr/0010-phone-pseudonymisation-hmac.md) | Phone pseudonymisation via HMAC-SHA256 + server-side pepper; min-merchant thresholds | Accepted | 2026-11-17 | salted SHA-256 |
| [0011](adr/0011-owletly-brain-ai-service.md) | owletly-brain Python AI service: provider abstraction, Claude primary, deterministic fallback, guardrails | Accepted | 2026-11-17 | fine-tuned SLMs |
| [0012](adr/0012-integration-ports-and-simulators.md) | Integration ports with simulators as first-class (simulator default in dev/test) | Accepted | 2026-11-17 | — |
| [0013](adr/0013-official-meta-cloud-apis-only.md) | Official Meta Cloud APIs only; `X-Hub-Signature-256` verification | Accepted | 2026-11-17 | — |
| [0014](adr/0014-manifest-driven-ops-control-plane.md) | Manifest-driven operations control plane | Accepted | 2026-11-17 | — |
| [0015](adr/0015-rest-json-api-conventions.md) | REST/JSON API conventions (RFC 9457, cursor pagination, Idempotency-Key, `/v1`) | Accepted | 2026-11-17 | — |
| [0016](adr/0016-frontend-react-vite-three-apps.md) | Frontend: React + Vite + TS + Tailwind; console / ops / checkout + `@owletly/ui` + `@owletly/sdk` | Accepted | 2026-11-17 | — |
| [0017](adr/0017-brand-system-flat-family.md) | Brand system: flat `s●la` family is the master identity | **Superseded by [ADR-0023](adr/0023-rebrand-to-owletly.md)** (2026-12-03) | 2026-11-17 | "Project X Mark 2" naming |
| [0018](adr/0018-edge-and-ingress.md) | Edge: Envoy/managed LB in production only; auth, rate limits, webhook verification in core | Accepted | 2026-11-17 | Envoy API gateway |
| [0019](adr/0019-country-packs.md) | Country packs — Bangladesh first, not Bangladesh only | Accepted | 2026-11-17 | BD-only constraint |
| [0020](adr/0020-knowledge-base-as-code.md) | Knowledge base as code, rendered read-only in the ops console | Accepted | 2026-11-17 | — |
| [0021](adr/0021-payment-providers.md) | Market-based payment rails (bKash and Nagad in Bangladesh, international processors elsewhere) behind one payment-provider port; new `payments` and `billing` modules | Accepted (built in simulator mode; live gated; v0.3 note: advance fee on payments, Nagad first-class; v0.4 note: Bangladesh card contingency built dormant) | 2026-12-01 | — (extends ADR-0012; rails follow ADR-0019 country packs) |
| [0022](adr/0022-tax-per-market-country-locked.md) | Tax per market, country-locked: Bangladesh VAT, Australian GST and an explicit `UNCONFIGURED` regime; rates as sourced, operator-editable configuration; Owletly's own revenue per holder entity and settlement account | Accepted (built in simulator mode; every rate unverified by an adviser; live tax invoices gated; v0.4 note: the one dormant exception for the card contingency) | 2026-12-02 | — (extends ADR-0019 and ADR-0021) |
| [0023](adr/0023-rebrand-to-owletly.md) | Rebrand to Owletly: the owl identity, a five-product family (owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR) with the new owlEDU academy, an owl-mascot motion language, shopper pages that present the merchant, and a user-facing rename that keeps internal identifiers | Accepted (built on `feat/owletly-rebrand`, simulator mode) | 2026-12-03 | — (supersedes ADR-0017) |
| [0024](adr/0024-full-rename-to-owletly.md) | Full rename: every internal identifier moves to Owletly (Go module path, `OWLETLY_` settings, services and CLI, packages, database and roles, events, credentials, headers, storage keys); append-only records keep the old name | Accepted (built on `chore/rename-sola-to-owletly`) | 2026-12-04 | — (amends ADR-0023 §6) |
| [0025](adr/0025-owletly-connect-commerce-platforms.md) | Owletly connect: one cockpit over every platform a small business sells on — a `connect` module and `commerce` integration kind (Shopify, WooCommerce, Daraz, Amazon, Whop, Meta, Google Merchant, AliExpress), Owletly as system of record for catalog and stock, sealed credentials (vault), Meta one-click connect, and the open platform (scoped API keys, outbound webhooks, MCP) | Accepted (built in simulator mode on `feat/owletly-connect`, as-built note 2026-12-05; every live platform gated, F-1..F-6) | 2026-12-04 | — (extends ADR-0012 and ADR-0013) |
| [0026](adr/0026-alpha-on-production-and-sovereign-stack.md) | The alpha runs on the production deployment (simulator integrations, `OWLETLY_ALPHA=1`) on one self-managed VPS in Singapore, then graduates to live by a one-shot procedure; a self-managed (sovereign) stack; Lumetrix the only public entity; per-module billing; branches; the owner-as-proxy direction | Accepted | 2026-12-07 | — |
| [0027](adr/0027-action-tokens.md) | Usage-based billing with prepaid action tokens: one token balance per workspace, every metered action tracked, Free start / Pay as you go / monthly plans per product, packs, buckets and an append-only ledger, modes off / shadow / enforce, never blocking a sale; tokens are not money or stored value (D-587) | Accepted (prices approved D-1130 to D-1136; founders' fixes 2026-12-12) | 2026-12-11 | — |
| [0028](adr/0028-lumetrix-sole-owner.md) | Lumetrix is Owletly's sole owner, seller of record and invoice issuer; settlement accounts hang off one holder | Accepted (D-1675) | 2026-12-22 | — (replaces the two-holder model of D-545 to D-548) |
| [0029](adr/0029-branches-branch-scoped-roles-and-pos.md) | Branches as a dimension owned by stock and denormalised onto orders, operations, the ledger and order economics; branch-scoped roles (`httpx.BranchScope`); owlERP POS as a sales channel: counter sales are sales orders, counter payments record-only (D-1679), offline replay by the till's `client_id` with oversells flagged (D-1680), no fiscal device until the retail VAT question pack is answered (D-1689); the 19th module `pos` | Accepted (built in the public beta's track B1-B9) | 2026-12-25 | — |
| [0030](adr/0030-agent-runtime-and-owner-policies.md) | The owner-controlled autopilot: actor type `agent`, a closed action catalogue run through the in-process REST router as a per-workspace agent principal (`pilot@<workspace>`, never Owner), owner policies (`off` / `dry_run` / `suggest` / `approve` / `act`, every one off, seven dry-run days before `act`, money out above Tk 5,000 never `act`), deterministic rules ("AI proposes, core disposes"), approvals on the owner's phone, the safety stops, no token per action with `act` on ERP and above (D-1681), and three live gates; the 20th module `pilot` | Proposed (built in the public beta's track C1-C10; acceptance requested) | 2026-12-25 | — |
| [0031](adr/0031-device-reuse-signal-and-calibration.md) | The device-reuse signal and the calibration programme: a random per-browser code on Owletly's own checkout page, kept only as a pseudonym for 30 days and only under a notice that names it, counted across distinct other phone numbers in a window with the network k-threshold, as the bounded reason code `DEVICE_REUSE` of `srs-2.1` behind `shield.device_reuse` (off by default); daily calibration snapshots (Brier skill, reliability, ROC-AUC per workspace and model version) measured before weights change | Proposed (built in the public beta's track D6; acceptance requested) | 2026-12-25 | — (extends ADR-0009 and ADR-0010) |
| [0032](adr/0032-telephony-gateway-and-bangla-speech.md) | Owletly's own telephony gateway and Bangla speech: Asterisk 22 driven over ARI by `owletly-voice-gateway` (signed webhooks, idempotency, DTMF, caps, quiet hours; no port published, tested against a softphone, no trunk until G2) and owletly-brain's self-hosted TTS and STT adapters (the OpenAI audio dialect to servers Owletly runs; no vendor URL; simulators for tests; espeak-ng as the fallback), switched on only after a committed word-accuracy run passes (≥ 0.85 on the synthetic Bangla set through the phone line); `shield.voice_enabled` stays off (D-1683) | Proposed (built in the public beta's task A13; acceptance requested) | 2026-12-26 | — (extends ADR-0026) |
| [0033](adr/0033-compaction-and-code-budgets.md) | The compaction and the code budgets (D-1695): snapshot-proven batches (K0 the API-shape proof, K1 to K5 one repeated shape each, K6 the split of every hand-written file over 800 lines), then CI guards set at the K6 tree: code budgets per area (`scripts/compaction/budget.sh`, +2 % margin), no hand-written file over 800 lines, knip and jscpd at their counts, golangci-lint `dupl` (150 tokens) and `gocyclo` (128), staticcheck U1000 for `unused` | Proposed (built in batch K6; acceptance requested) | 2026-12-26 | — |

| [0034](adr/0034-front-end-and-back-end-hosted-apart.md) | The front end and the back end hosted apart (the founder, 2026-12-28): the web apps as a web stack of their own (`deploy/web/stack`: the owletly-web image's own files on an edge of their own, pointed at the API at deploy time) on another server, as a second compose project on the API's host (`OWLETLY_EDGE_<APP>=web`) or on a static host; the API stack without web apps; the console's and ops' gate asked over https (`OWLETLY_GATE_REMOTE`); ops same-origin on the API's edge by default, or on the web stack through the gated `ops-api.<domain>`; the backend stays one process group | Accepted | 2026-12-28 | — (amends ADR-0002's extraction path; builds on ADR-0016, ADR-0018, ADR-0026) |

Next free number: **0035**.

## 4. Conventions

### 4.1 ADR lifecycle

```mermaid
stateDiagram-v2
    [*] --> Proposed: PR opened with status proposed
    Proposed --> Accepted: PR merged with status accepted
    Proposed --> Rejected: decided against (file kept)
    Accepted --> Deprecated: no longer relevant, nothing replaces it
    Accepted --> Superseded: a newer ADR replaces it
    Superseded --> [*]
    Deprecated --> [*]
    Rejected --> [*]
```

1. **Numbering.** `kb/adr/NNNN-kebab-title.md`, sequential, never reused; take the next free number in §3
   in your PR (if two PRs collide, the later one renumbers before merge).
2. **Proposed.** Copy [`0000-template.md`](adr/0000-template.md), fill every section, `status: "proposed"`.
   Discussion happens on the PR. The **Confirmation** section must name a concrete mechanism (test, lint,
   CI check, alert, review checklist item).
3. **Accepted.** Merged with `status: "accepted"` and `date` set to the merge date (Asia/Dhaka calendar
   day). From the first merge the body is **immutable**.
4. **Superseded / Deprecated.** A new ADR states `supersedes: ["ADR-NNNN"]`; in the old ADR edit **only**
   the front matter (`status: "superseded by ADR-MMMM"`, `superseded-by`), plus, where a reader could be misled, one dated
   note at the top that points to the new ADR (ADR-0017 carries one). Deprecation without replacement
   edits only `status`.
5. **Rejected.** Kept in the directory with its reasoning: "why not" is knowledge too.
6. **Implementation notes.** After acceptance an ADR may gain a dated `Implementation note` (or an `Implementation status` block under Confirmation) that records what the code now does
   and which Confirmation items the tests prove. It never changes a decision, a rule or a rejected option; ADR-0019 and ADR-0021 carry the first ones (2026-12-02) and a second one each for v0.3 (tax regimes per country; advance fee on payments, Nagad, settlement accounts).
   A real change of decision is still a new ADR.
7. **Pre-merge corrections.** Until the first merge an ADR may be corrected in place. The genesis set
   0001–0020 was corrected this way on 2026-11-18 before the first commit (decision D-045; changelog).
   After merge, the only permitted in-place edits are broken-link fixes, typos that do not change meaning and the
   dated implementation notes of rule 6, each with a changelog line; anything else is a new ADR.
8. **Every ADR** also gets a decision-log row (D-NNN pointing to it) and a changelog line.
9. **Contract changes** (`00-architecture-contract.md`) always require an ADR (contract header).

### 4.2 Decision log

[`decisions/decision-log.md`](decisions/decision-log.md) holds one row per decision: `D-NNN · date · decision ·
rationale · ADR/link · owner`. Use it for decisions too small for an ADR (a default value, a naming rule,
a port extension) and for the summary row of every ADR. Rows are append-only; a reversed decision gets a
new row that says "supersedes D-NNN".

### 4.3 Bugs (`logbook/bugs.md`)

* **Every bug found is logged**, including those caught by your own tests, by review, or in a spec.
  A bug fixed in the same PR it was found in is still logged (status `Fixed`), because the log is how we learn.
* **Numbering:** `BUG-NNNN`, four digits, global across modules, strictly increasing, never reused.
  Take the next number at the bottom of the log in your PR; on a merge conflict, the later PR renumbers.
* **Severity:** `S1` critical · `S2` major · `S3` moderate · `S4` minor (definitions in the log header).
* **Status:** `Open` → `In progress` → `Fixed` | `Fixed in design (ADR-NNNN)` | `Won't fix` | `Duplicate of BUG-NNNN`.
* Link the bug from the commit/PR, the test that reproduces it and, if relevant, the incident.

### 4.4 Incidents (`logbook/incidents/`)

* **Numbering:** `INC-NNNN`, allocated by the ops console (`platform.incidents.code`, a database
  sequence), so the number exists from the first minute of the incident. The postmortem file is
  `logbook/incidents/INC-NNNN-short-slug.md`, copied from [`TEMPLATE.md`](logbook/incidents/TEMPLATE.md).
* **Severity:** `SEV1`–`SEV4`, matrix and response times in [`incidents/README.md`](logbook/incidents/README.md).
* **Blameless**: describe systems and decisions, never blame people. Postmortems are mandatory for SEV1 and
  SEV2 (within 5 business days), optional for SEV3/SEV4.
* Bugs found during an incident get BUG numbers and are linked both ways.

### 4.5 Changelog

[`changelog.md`](changelog.md) follows [Keep a Changelog 1.1](https://keepachangelog.com/en/1.1.0/): new entries go
under `[Unreleased]` in `Added / Changed / Deprecated / Removed / Fixed / Security`; a release moves them under
a dated version heading.

### 4.6 Identifiers, dates and references

| Thing | Format | Example |
|---|---|---|
| ADR | `ADR-NNNN` | ADR-0009 |
| Decision | `D-NNN` | D-044 |
| Bug | `BUG-NNNN` | BUG-0011 |
| Incident | `INC-NNNN` | INC-0001 |
| Test vector (shield) | `TNN` | T27 |
| Section reference | `file.md §N` | fraud-scoring.md §10 |
| Event type | `<module>.<entity>.<past_tense_verb>` | `shield.assessment.completed` |

* **Dates** are ISO 8601 (`2026-11-18`). Timestamps in docs are either UTC with `Z` or Asia/Dhaka with an
  explicit offset (`2026-11-18T14:05+06:00`); incident timelines use Asia/Dhaka (D-053).
* **Links** are relative Markdown links so they work on GitHub, in IDEs and in the ops console.
* **Money** in prose is written `৳1,234.50` and, where precision matters, also in minor units (`123450`).

### 4.7 Diagrams and style

* Diagrams are Mermaid, limited to `flowchart`, `sequenceDiagram` and `stateDiagram-v2` (ADR-0020, D-060)
  so they render identically on GitHub and in `apps/ops`. Keep labels on one line; avoid `;` and `#` inside labels.
* Each document starts with a status line: **Binding** (changes need an ADR), **Living** (kept current by
  its owner) or **Historical** (kept for reference).
* Write for the reader who arrives during an incident: concrete commands, exact names, no "TBD" without an owner.
* No secrets, real customer data or production identifiers in the KB (it ships inside container images).
  Dev credentials shown here are deliberately fake and documented in `.env.example`.

## 5. How to contribute

Rule from contract §12: **whoever changes behaviour updates the KB in the same change.**

| You are… | Update |
|---|---|
| Changing behaviour of a module | its `architecture/modules/<id>.md`; `changelog.md` |
| Adding/renaming an event | `architecture/event-catalog.md` (status → implemented when it ships), the module manifest |
| Adding a table or migration | `architecture/data-model.md` (module section), module doc |
| Adding a setting, flag or action | module doc §Settings/flags/actions (ops renders it automatically from the manifest) |
| Making a decision | `decisions/decision-log.md` row; an ADR if it is significant or changes the contract |
| Finding a bug (anywhere) | `logbook/bugs.md` entry, even if you fixed it immediately |
| Running an incident | ops console incident + `logbook/incidents/INC-NNNN-*.md` postmortem |
| Changing how something is operated | the relevant `runbooks/*.md` |

Review checklist (copy into PR descriptions):

- [ ] Contract clause changed or significant decision made → ADR + decision-log row present
- [ ] KB updated (module doc / data model / event catalog / runbook) in this PR
- [ ] Bugs found while working are logged in `logbook/bugs.md`
- [ ] `changelog.md` updated under `[Unreleased]`
- [ ] No secrets or real customer data in docs

## 6. Ownership

| Area | Owner |
|---|---|
| KB structure, ADRs, decision log, architecture docs (except module docs), logbook format, runbooks | Architecture |
| `architecture/00-architecture-contract.md` | Platform (changes via ADR) |
| `architecture/modules/<id>.md`, module sections of data-model and event catalog | the module team |
| `product/` | Product |
| `brand/` | Brand owner |
| Incident postmortems | the incident commander of that incident |

## 7. Tooling

* **Ops console:** `GET /ops/v1/kb` lists this tree; `GET /ops/v1/kb/*path` serves raw Markdown, rendered with
  Mermaid by `apps/ops` (ADR-0020).
* **Planned `scripts/kb-lint` (CI):** relative links and anchors resolve; ADR front matter valid and every ADR listed in
  §3; BUG/INC/D numbers unique and increasing; every event type in a manifest `Publishes` list appears in the
  event catalog; Mermaid blocks parse. **It does not exist yet**, so reviewers check these by hand (D-067). The checks
  that were run for Genesis v0.1 (2026-12-01) and re-run for v0.2 Payments and v0.3 Tax, revenue & advance fee (2026-12-02), for v0.4 Bangladesh card contingency (2026-12-03) and for the v0.5 Owletly rebrand (2026-12-04):
  * **Links:** every relative Markdown link and `#anchor` in `kb/**` and the root `README.md` (2,158 links, 79 files on 2026-12-04, after v0.5, none broken; 1,975 links in 76 files on 2026-12-03, after v0.4; 1,747 links in 72 files on 2026-12-02),
    skipping code fences; GitHub-style heading slugs.
  * **Mermaid:** every block parsed with the repo's package (`node_modules/mermaid`, `mermaid.parse` under jsdom); only
    `flowchart`, `sequenceDiagram` and `stateDiagram-v2` are used (D-060). The one exception is the `gantt` block in
    `product/roadmap.md` §1, which parses but predates the rule and is outside the D-060 subset. On 2026-12-04 (after v0.5) 78 blocks were checked (77 on 2026-12-03, 69 on 2026-12-02) and the same one failed: the second block of
    [`modules/play.md`](architecture/modules/play.md) §3.3 had a `;` inside a sequence label (`BEGIN; lock campaign, …`), which Mermaid reads as a statement separator.
    Fixed on 2026-12-12 (BUG-0425), with [`architecture/ai.md`](architecture/ai.md) §7.3 (a flowchart node named `call`, a Mermaid keyword) and two
    `;` that parsed but broke §4.7 (`modules/books.md` §3, `product/roadmap.md` §1): all 83 blocks parse. **Automated since 2026-12-12:**
    `packages/ui/src/markdown/kb-diagrams.test.ts` (`npm test -w @owletly/ui`) parses every block with the mermaid the ops console renders
    with and fails on a type outside D-060 or a `;` / `#` in a block.
  * **Events:** the catalog was re-derived from `go run ./cmd/owletly modules --json` (every `Publishes` type has exactly one row;
    status from the D-054 rule) and the consumers from each module's `Subscriptions()` (147 published types and 121 consumed patterns on 2026-12-02 and again on 2026-12-03: v0.4 added no event; 149 and 121 on 2026-12-04: v0.5 added the two `edu.*` events and no consumer; every `Publishes` type is in the catalog, some through the `/ .expired / .cancelled` shorthand rows).
  * **Schema:** the table list in `data-model.md` was compared with a database migrated from the migration files
    (147 tables from 50 files on 2026-12-02, again 147 tables from 53 files on 2026-12-03, and 155 tables in 17 schemas from 55 files on 2026-12-04 (the eight `edu` tables added) against the dev database migrated by `migrate up`, 55 migrations applied, no differences; foreign keys checked on 2026-12-02: none across module schemas).
  * **Module index** (automated 2026-12-12, BUG-0482 / BUG-0649): `services/core/internal/modules/all/kb_docs_test.go` checks that
    [`modules/README.md`](architecture/modules/README.md) has one row per registered module with its manifest's brand product, tier and
    dependencies, and that each module document's title and "ID / Product / Name" row quote the manifest.
  * **Tables, ADR citations, module counts** (automated 2026-12-13, BUG-0601 / BUG-0642 / BUG-0795):
    `services/core/internal/modules/all/kb_consistency_test.go` checks that every table in `kb/**` and the root
    `README.md` renders as written on GitHub (each row has its header's cell count, a pipe inside code is escaped as
    `\|`, no text glued under a table; `logbook/bugs.md` is skipped), that no document except the decision log, the
    changelog and the logbook cites an existing ADR as "to be written", and that the root `README.md` and
    [`architecture/overview.md`](architecture/overview.md) §10.2 count and list the modules `all.go` registers.
  * **Ports** (automated 2026-12-19, BUG-1063): `services/core/internal/modules/all/kb_ports_test.go` reads the modules'
    `ports.Provide` / `ProvideAs` and `ports.Get` / `MustGet` / `Has` calls (tests left out) and checks that
    [`architecture/overview.md`](architecture/overview.md) §10.3 has a row for every provided port, names its provider and every
    module that resolves it, lists no port that nothing provides and counts the `internal/contracts` ports as they are.
  * **How the name is written** (automated 2026-12-19, BUG-0651): `kb_docs_test.go` (`TestLivingDocsWriteTheNameAsDecided`)
    fails on "owletly" or "OWLETLY" as a word in the prose of a living document, the root and `brand/` READMEs (the records,
    ADR-0017, ADR-0023 and the casing inventory keep their spelling), Mermaid labels included, and on the internal entity
    written as the invoice issuer; identifiers, code, Mermaid node ids, quoted spellings and the drawn wordmark are left
    alone (D-1081, [`product/name-casing-inventory.md`](product/name-casing-inventory.md) §5.2).
  * **Events** (automated 2026-12-19, BUG-1061): `services/core/internal/modules/all/kb_events_test.go` checks that
    [`architecture/event-catalog.md`](architecture/event-catalog.md) §3 has exactly one row for every type a manifest
    publishes (the `/ .paid` shorthand included), that only the types no manifest publishes are `planned`, that the
    "As built" header and the §3 producer totals give the manifests' counts, and that the §3 diagram draws every
    producer → consumer edge of the manifests' `Consumes`. The Consumers column and §4 are still kept by hand.
  * **Contract module lists** (automated 2026-12-19, BUG-1057 / BUG-1060): `kb_contract_test.go` checks that the
    [contract](architecture/00-architecture-contract.md) lists every registered module once in the §1 product map (in
    its manifest Product's row, quoted names equal to the manifest Name) and once in the §4 tier table, whose last
    "N since ADR-…" count is the registered count.
  Writing `scripts/kb-lint` for the checks still run by hand (links, schema) is the first KB tooling task.
