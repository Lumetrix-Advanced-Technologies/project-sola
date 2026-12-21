# owletly: the AI-native business operating system

## Product Requirements Document, v2

> **Renamed to owletly (2026-12-03, D-661 to D-664, [ADR-0023](../adr/0023-rebrand-to-owletly.md); internal identifiers 2026-12-04, [ADR-0024](../adr/0024-full-rename-to-owletly.md), D-738).**
> This PRD was written in November 2026 under the former code name Sola. Product names, colours and diagrams below now describe the current family:
> **owletly** (parent), **owlERP**, **owlKEEPER**, **owlLIVE**, **owlEDU** (new, §5.11) and **owlXR**. Requirements, personas, the Genesis scope and the
> figures are unchanged and keep their original dates; owletly connect (§5.12) was added on 2026-12-05.
> The Word edition at the repository root, `owletly PRD v2.docx`, is generated from this file by `kb/product/tools/prd_docx.py` (last run 2026-12-05).
> Edit this Markdown, never the Word file, and run the generator again after every change.

> **Status:** Accepted for Genesis v0.1 · **Owner:** Product strategy · **Date:** 2026-11-17 · **Revised:** 2026-12-05 (owletly connect, §5.12); 2026-12-04 (rebrand)
> **Supersedes:** [`prd-v1-original.md`](prd-v1-original.md) ("Project SOLA Draft", the PRD under the former name). The reasons for every change are in [`evaluation-v1.md`](evaluation-v1.md).
> **Binding technical companion:** [`../architecture/00-architecture-contract.md`](../architecture/00-architecture-contract.md). Where this PRD and
> the contract disagree on a technical point, the contract wins until it is changed by ADR.
> **Related:** [roadmap](roadmap.md) · [competitive analysis](competitive-analysis-odoo.md) · [glossary](glossary.md) · [brand guidelines](../brand/brand-guidelines.md)
> **Conventions:** web sources are linked inline and were accessed on **2026-11-17**. *(est.)* marks an estimate. *(hyp.)* marks a hypothesis to validate.

---

## 1. Vision and thesis

### 1.1 Vision

> **owletly runs a business from the first chat message to the last ledger entry, in the language its customers speak and
> the way they actually pay.**

owletly is one system for the whole loop:

- **Sell** in conversations: chat, comments and live video.
- **Protect** every cash-on-delivery order before it leaves the shelf.
- **Fulfil** the order through any courier.
- **Account** for every taka automatically, including refusals and returns.
- **Learn** which ads, products and customers actually make money.

ERP and CRM are not separate products bolted together. They are two views of the same events.

### 1.2 Why now

1. **Commerce in many fast-growing markets happens in chats, not carts.** Roughly **200,000 merchants account for more than
   80% of Bangladesh's digital commerce**, and most of them run from Facebook pages, Messenger threads and WhatsApp
   ([Future Startup on Pathao Commerce, 2026-09-15](https://futurestartup.com/2026/09/15/pathao-launches-pathao-commerce-strategic-coherence-and-pathaos-motivation/)).
   Facebook's ad reach in Bangladesh is **64.0 M**, Messenger's **35.0 M** and Instagram's **9.15 M**, with TikTok reaching
   56.2 M adults ([DataReportal, Digital 2026: Bangladesh](https://datareportal.com/reports/digital-2026-bangladesh), data as of October 2025).
2. **Cash on delivery is still the default, and refusals are the biggest controllable leak.** COD is used by **86.8%** of online
   shoppers, according to the Bangladesh Bureau of Statistics *ICT Access and Use by Households and Individuals Survey 2024-25*
   ([Daily Ittefaq, 2026-08-28](https://en.ittefaq.com.bd/16795/online-shoppers-growing-in-dhaka)). The same survey shows the
   headroom: only **14.4%** of individuals bought anything online, and clothing and footwear lead at 70.3% of online buyers
   ([MEA Tech Watch, 2026-06-03](https://meatechwatch.com/2026/06/03/only-14-4-of-bangladesh-internet-users-shop-online-highlighting-untapped-digital-commerce-potential/)). Industry
   estimates put COD at **80–90% of transactions** and return-to-origin (RTO) at **20–40%** for many COD operators *(est.; vendor figures,
   [eGrow](https://www.egrow.com/en/blog/bangladesh-cod-whatsapp-2026))*. Pathao contrasts single-digit returns on its own system with
   **roughly 30%** for marketplaces (Future Startup, linked above).
3. **Mobile money is ubiquitous, so advance fees are a realistic lever.** Bangladesh has about **24 crore registered MFS accounts**
   (February 2025; many are duplicates or dormant). bKash has **4.20 crore** active users and Nagad **2.82 crore**. MFS moved an
   average of **Tk 5,883 crore a day** in 2025
   ([The Daily Star, 2026-07-11](https://www.thedailystar.net/business/news/tk-6000cr-moves-daily-not-every-wallet-winning-4220811)).
4. **LLMs can now understand Bengali and Banglish affordably** when they are wrapped in deterministic guardrails, which makes a
   24/7 AI sales agent viable at SME prices (see [ADR-0011](../adr/0011-owletly-brain-ai-service.md)).
5. **Incumbent ERPs are adding AI to the back office, not to the customer conversation.** Odoo 20 (unveiled at Odoo
   Experience, 24–26 September 2026) lets AI agents search, create and update records and connect external AI tools through
   the Model Context Protocol ([Deccan Chronicle, 2026-10-27](https://www.deccanchronicle.com/business/in-other-news/odoo-20-strengthens-business-operations-with-deeper-india-specific-compliance-features-1999331)).
   Its AI module count grew from 15 to 51 between v19 and v20, according to a pre-release source diff
   ([Octura Solutions, Odoo 20 guide](https://octurasolutions.com/resources/whats-new-in-odoo-20-every-app-feature-guide)).
   This is serious, fast-moving competition. But the agents work inside Odoo's records, not in the shopper's chat.
   Odoo has no native Messenger or Instagram DM inbox (third-party modules only), and its WhatsApp support is Enterprise-only
   and template-centric ([apps.odoo.com listing](https://apps.odoo.com/apps/modules/19.0/haboo_facebook_instagram_messenger);
   [Octura Solutions, Odoo 20 WhatsApp](https://octurasolutions.com/resources/odoo-20-whatsapp-and-discuss)).

### 1.3 Why Odoo is beatable here, and where it is not

| Odoo is weak where we start | Odoo is strong, and we will not pretend otherwise |
|---|---|
| No conversation-native selling. DMs, comments and live video are not where its workflows begin. | Breadth: 880 top-level Enterprise modules in v20, covering MRP, HR, POS, website and more. |
| No COD risk, courier-network or advance-fee logic. | Ecosystem: a 40,000+ app community and a global partner network. |
| Partner-dependent rollouts. First-year cost for 25 users is reported at **$15k–50k beyond licences** ([Prospeo review roundup](https://prospeo.io/s/odoo-pricing-reviews-pros-and-cons)), and yearly version migrations add more. | Scale and momentum: about **€900 M billings in 2026 (+45%)** and roughly 8,000 staff ([Deccan Chronicle, 2026-10-27](https://www.deccanchronicle.com/business/in-other-news/odoo-20-strengthens-business-operations-with-deeper-india-specific-compliance-features-1999331)). |
| Thin Bangladesh localisation. `l10n_bd` provides basic tax tags and reports ([odoo/odoo 19.0](https://github.com/odoo/odoo/tree/19.0/addons/l10n_bd)); Mushak returns come from third-party apps ([apps.odoo.com l10n_bd_mushak_vat](https://apps.odoo.com/apps/modules/18.0/l10n_bd_mushak_vat)). | Maturity: deep accounting, multi-company and an open-source core (LGPL-3). |
| Per-user pricing penalises SMEs that staff inboxes with part-time agents. The Custom plan rose 5–25% in eight currency zones on 2026-09-24. The new $8.90 **Light User** seat covers HR self-service, POS, barcode and read-only Knowledge, but **not** CRM or inbox work ([OEC.sh](https://oec.sh/blog/odoo-price-hike-2026-09)). | Brand trust with mid-market buyers and accountants. |

**Strategy in one line:** win the conversation and the doorstep, then own the books. Expand into Odoo's breadth only where our
event spine gives us an unfair advantage (see [competitive analysis](competitive-analysis-odoo.md)).

## 2. Positioning statement

> **For** growing social-commerce brands and SMEs in cash-on-delivery markets,
> **who** sell through chats, comments and live video but run the back office on spreadsheets, courier panels and memory,
> **owletly** is an AI-native business operating system
> **that** turns conversations into protected, delivered and fully-accounted orders automatically.
> **Unlike** Odoo, Zoho or ERPNext, which start at the form and the invoice,
> **owletly** starts at the customer's message. It knows the risk of a cash order before it ships, and it closes the books from the same events.

**Tagline candidates:** "Sell in the chat. Sleep at night." · "From hello to ledger." · Bengali: "চ্যাট থেকে হিসাব—এক জায়গায়।"
("From chat to accounts, in one place.")

## 3. Ideal customer profiles and personas

### 3.1 ICP tiers

| Tier | Who | Size signals *(hyp.)* | Why they buy | Horizon |
|---|---|---|---|---|
| **ICP-1, primary** | Growing f-commerce brands (fashion, cosmetics, gadgets, jewellery, home) | 300–10,000 orders a month; 3–50 staff; 2+ couriers; 1–3 pages; boosted posts | RTO losses, inbox overload, no real profit visibility | Genesis → H1 |
| ICP-2 | Omnichannel SMEs (shop or showroom plus pages plus a marketplace) | 1–5 outlets; an accountant on staff or outsourced | One ledger and one stock across channels; VAT invoices | H1 → H2 |
| ICP-3 | Live sellers and creators | Weekly or daily live sessions; 100–3,000 comments per session | Comment chaos, overselling, unpaid holds | Genesis → H1 |
| ICP-4 | Mid-market brands and Odoo or ERPNext migrants | 50–500 staff; existing ERP | AI front office on top of, or instead of, their ERP | H2 → H3 |
| ICP-5 | Agencies, implementers and couriers (channel) | Manage 10–200 merchants | Margin, retention and a platform to build on | H1 → H3 |

### 3.2 Personas

Names are illustrative.

| Persona | Goals | Pains today | owletly surfaces | Success signal |
|---|---|---|---|---|
| **Owner / CEO**, Rahim, 34, runs a 12-person clothing page | Grow profitably; know what actually made money | Revenue looks great but cash doesn't arrive; RTO and ad spend are invisible | pulse dashboard, shield summary, closer conversion, mobile digest | Sees *delivered* profit per campaign weekly; RTO trending down |
| **Accountant**, Nasrin, part-time, serves 4 businesses | Close the month; correct VAT | Re-typing courier remittances; mismatched COD; Mushak by hand | books journals, remittance matching, VAT reports, audit trail | Month closed in ≤3 days; zero unexplained differences |
| **Ops / warehouse lead**, Sumon | Pack and ship right, fast | Overselling during live; wrong addresses; manual courier booking | stock moves, pick lists, dispatch queue, courier booking, returns | No oversell; same-day dispatch; returns restocked same day |
| **Sales / inbox agent**, Mitu, one of four agents on shifts | Answer fast; close orders | 400 chats a day; repeated questions; typing addresses | closer inbox with AI drafts, handoff queue, order builder | AI handles routine chats; she handles the hard 30% |
| **Live seller**, Tania | Sell 200 pieces in 90 minutes | Can't read comments fast enough; buyers vanish after "booking" | live console: comment codes → holds → private links | Comment-to-paid conversion visible; holds auto-release |
| **Marketer**, Arif | Spend ad money where it returns cash | Meta reports *messages*, not delivered orders | pulse attribution (ad → chat → order → delivered) | Optimises to delivered ROAS |
| **Platform operator** (owletly staff) | Keep every tenant healthy | Opaque failures; risky manual fixes | owletly ops: modules, flags, kill switches, jobs, outbox, incidents, KB, owlEDU authoring | Every intervention audited; MTTR in minutes |
| **End consumer**, Shila, Rangpur, shops by voice note | Get the right item, pay on delivery, not be cheated | Slow replies; unclear delivery fees; fake pages | chat (bn, en, banglish), checkout page, voice call, try-on | Fast, respectful answers; clear total; on-time delivery |

## 4. Product principles

| Principle | In practice | Anti-pattern we refuse |
|---|---|---|
| **AI-native** | AI is the first responder in every conversation and the first drafter of every routine record. Humans supervise exceptions. Every AI decision is explainable and reversible. | AI as a chat widget bolted onto forms; AI that invents prices, stock or discounts. |
| **Conversation-first** | Orders, contacts and leads are *born* in chats, comments and live streams. Forms are fallbacks. | Making shoppers leave the chat for a 6-step web checkout. |
| **Real-time** | Every state change is an event: stock, risk and profit update in seconds, and the console streams changes. | Nightly batch jobs for things merchants act on in minutes. |
| **Emerging-market-native** | COD, MFS, courier networks, Bengali, Banglish and voice, lakh/crore formatting, flaky networks, Android-first. Localisation comes from **country packs**. | Card-first, desktop-first, English-only assumptions. |
| **Open and extensible** | Documented API, events, an SDK, importers in and exporters out. Customers own their data. | Lock-in through proprietary formats or pricing that punishes exports. |
| **Operable** | Every module is controllable from **owletly ops**: enable, configure, flag, kill-switch, replay, audit. | Hidden constants; hot-fixing production databases by hand. |
| **Trustworthy by design** | Privacy by default (tenant isolation, HMAC pseudonyms). **Shield never refuses to sell. It asks for a confirmation or an advance, and explains why.** | Opaque blacklists that punish shoppers with no recourse. |

## 5. The product family

The family maps exactly to contract §1. Brand rules are in the [brand guidelines](../brand/brand-guidelines.md).

| Product | Colour | Module id(s) | One-liner | Primary persona |
|---|---|---|---|---|
| **owletly** (parent) | ink `#0E2E32`, owl teal `#239588` | `identity`, `payments`, `billing`, `connect` | The business dashboard for shop owners: workspaces, users, roles, API keys, online payments straight to the merchant, subscriptions, and owletly connect, every store, marketplace and catalog in one place (§5.12) | Owner |
| **owletly ops** (platform surface) | ink, owl teal | `ops` | Module-by-module operations control plane | Platform operator |
| **owlERP** · business, stock and accounts | green `#228041` | `books`, `stock`, `shield`, `pulse` | Double-entry accounts that keep themselves; catalog, seasonal pricing, warehouses and purchasing; delivery and COD safety (risk score, voice confirmation, advance fee, dispatch); ad attribution and net realised profit | Accountant, ops lead, owner, marketer |
| **owlKEEPER** · AI sales agent | owl teal `#239588` | `crm`, `sales`, `closer`, `checkout`, `play` | "Your AI shopkeeper that never sleeps." Omnichannel inbox and AI agent, pipeline, checkout, in-chat games and vouchers | Inbox agent, owner, marketer |
| **owlLIVE** · live selling | blue `#2450D3` | `live` | Live-stream selling with comment codes and timed holds | Live seller |
| **owlEDU** · learning | sky `#1D85C4` | `edu` | The merchant academy: short Bangla and English lessons, tips where people work, quizzes and progress (§5.11) | Owner, staff |
| **owlXR** · AR try-on and 3D | indigo `#5048E0` | `try` | AR try-on and 3D/360 product views | Consumer, marketer |

Inside a product, features keep plain names (Books, Stock, Order risk, Profit, Inbox, Games); the module ids above never change with the brand
([ADR-0023](../adr/0023-rebrand-to-owletly.md) §2). In the rest of this PRD, a lowercase `books`, `stock`, `closer`, `shield`, `pulse`,
`live`, `try`, `play`, `ops` or `connect` used as a plain word is that module id.

```mermaid
flowchart LR
  subgraph Front["Conversation layer"]
    C[owlKEEPER<br/>crm · sales · closer · checkout]
    L[owlLIVE<br/>live]
    P2[owlKEEPER games<br/>play]
    T[owlXR<br/>try]
  end
  subgraph Gate["Protection layer"]
    S[owlERP order risk<br/>shield]
  end
  subgraph Back["Record layer"]
    ST[owlERP stock<br/>stock]
    B[owlERP books<br/>books]
  end
  subgraph Insight["Insight layer"]
    PU[owlERP profit<br/>pulse]
  end
  subgraph Platform["owletly parent · identity · payments · billing · connect · ops"]
    O[owletly ops<br/>ops]
    CN[owletly connect<br/>connect]
  end
  subgraph Learn["Learning layer"]
    E[owlEDU<br/>edu]
  end
  C -- order --> S
  L -- hold + link --> C
  P2 -- voucher --> C
  T -- try-on link --> C
  S -- approved / advance paid --> ST
  ST -- stock moves, COGS --> B
  C -- invoice --> B
  S -- courier fees, refusals --> B
  B --> PU
  C -- chat attribution --> PU
  CN -- channel orders --> C
  ST -- one stock pool --> CN
  CN -- payouts, channel fees --> B
  O -. controls .-> Front & Gate & Back & Insight
  E -. lessons and tips .-> Front & Back
```

### 5.1 End-to-end flow: from hello to ledger

```mermaid
sequenceDiagram
  autonumber
  participant Shopper
  participant Meta as Meta (Messenger / IG / WhatsApp)
  participant Closer as owlKEEPER
  participant Brain as owletly-brain
  participant Stock as owlERP stock
  participant Shield as owlERP order risk
  participant Wallet as bKash / Nagad
  participant Courier
  participant Books as owlERP books
  Shopper->>Meta: "apu ei dress ta L size e ache? dam koto?"
  Meta->>Closer: webhook (signature verified)
  Closer->>Brain: understand (banglish → product_inquiry, size L)
  Closer->>Stock: QuotePrice(SKU, now) + Available
  Closer-->>Shopper: price (in-season / Eid overlay), stock, checkout link
  Shopper->>Closer: name, phone, address (chat or checkout page)
  Closer->>Stock: Reserve(lines, TTL)
  Closer->>Shield: Assess(order)
  alt auto-approve
    Shield->>Courier: CreateParcel
  else voice-confirm
    Shield->>Shopper: automated Bengali call (disclosed)
    Shield->>Courier: CreateParcel on "yes"
  else advance-fee
    Shield->>Wallet: CreatePayment(delivery charge)
    Wallet-->>Shield: verified payment
    Shield->>Courier: CreateParcel (48h dispatch SLA timer)
  end
  Courier-->>Shield: delivered | refused | returned
  Shield->>Books: post COD receivable / courier fee / refusal loss
  Books-->>Books: invoice, VAT, COGS, P&L in real time
```

### 5.2 owlERP · Books (`books`): double-entry accounts that keep themselves

- **Problem.** Social sellers keep notebooks and spreadsheets. Courier COD remittances, MFS settlements, refunds and RTO
  losses are reconciled by hand, if they are reconciled at all. VAT (Mushak 6.3) invoices are prepared manually.
- **Genesis capabilities:**
  - chart of accounts with a Bangladesh template
  - journals and an **immutable, balanced** double-entry ledger ([ADR-0008](../adr/0008-immutable-double-entry-ledger.md))
  - multi-company with company-scoped books
  - multi-currency amounts and FX rates
  - tax codes (VAT 15% standard, plus exempt, reduced and supplementary-duty slots)
  - invoices generated from orders, credit notes and payments
  - automatic journals from order, stock and shield events
  - trial balance, P&L and balance sheet
- **Horizons:**
  - H1: Mushak 6.3 invoice fields and BIN capture; courier COD-remittance and wallet-settlement **auto-matching**; period close; bank statement import.
  - H2: Mushak 9.1 return pack; fixed assets; budgets; multi-company consolidation.
  - H3: e-invoicing and e-reporting connectors per country pack.
- **AI leverage.** Categorises unexpected transactions. Explains variances ("profit fell 12% because Steadfast returns doubled in
  Chattogram"). Drafts month-end checklists. Answers "how much cash is stuck with couriers?" in natural language.
- **KPIs** *(hyp.)*: month closed in ≤3 business days; ≥95% of remittances auto-matched; 100% of orders invoiced without
  manual entry; zero ledger imbalances (an invariant, alerted in ops).

### 5.3 owlERP · Stock (`stock`): catalog, pricing, inventory and purchasing

- **Problem.** Overselling during peaks and lives. Seasonal SKUs priced wrongly. No reorder discipline. Purchases tracked in chat.
- **Genesis capabilities:**
  - catalog with variants (size and colour)
  - seasonal active months **with wrap-around** (for example November–February)
  - in-season and off-season prices
  - off-season behaviour per product: hide, show off-season price, or pre-order
  - festival **event overlays** (Eid, Puja, Pohela Boishakh, Ramadan, monsoon) with overlap rejection and explicit precedence
  - `QuotePrice(product, at)` evaluated in Asia/Dhaka
  - warehouses and locations, stock moves, **reservations with TTL** (live holds, checkout), lots and serials
  - reorder rules and basic purchase orders
- **Horizons.** H1: barcode and QR pick/pack on mobile, returns restock flow, season-start alerts. H2: landed costs,
  multi-warehouse transfers, demand forecasting. The **Procure** horizon (§7) extends purchasing.
- **AI leverage.** Forecasts by season and festival calendar. Suggests reorders. Writes product descriptions in Bengali and English. Auto-tags catalog items for RAG.
- **KPIs** *(hyp.)*: zero oversells in live sessions; ≥98% stock accuracy at cycle count; stock-outs on the top 20 SKUs below 2% of selling days.

### 5.4 owlKEEPER (`crm`, `sales`, `closer`, `checkout`): AI sales agent, inbox, CRM and checkout

- **Problem.** Hundreds of near-identical chats a day ("price?", "size?", "delivery charge?"). Slow replies lose sales. Addresses
  arrive in free text. There is no pipeline or memory of the customer across channels.
- **Genesis capabilities:**
  - unified inbox for Messenger, Instagram DM and WhatsApp Cloud API (simulated in Genesis; live in H1)
  - contacts with **channel identities** (PSID, IG-scoped ID, `wa_id`, phone)
  - pipeline stages, and quote → order → invoice
  - AI agent on the closed intent set (contract §9), for Bengali, English, Banglish and mixed text
  - catalog RAG with pgvector
  - the guardrail that the **LLM never states a price or stock level not given in `facts`**
  - human handoff
  - mobile checkout pages via signed, expiring links
- **Speaks as the shop (D-587).** The agent introduces itself as the shop's assistant in the merchant's voice, never as owletly or owlKEEPER; a guardrail rejects any reply that names the vendor.
- **Horizons.** H1: voice-note understanding (Bengali speech-to-text), Click-to-WhatsApp and Click-to-Messenger ad entry
  points, saved replies, agent performance. H2: image ("photo of the dress") search, proactive policy-compliant
  re-engagement, and a **Desk** helpdesk (§7) built on the same inbox.
- **AI leverage.** This is the product. It understands Banglish, extracts phone, address, district, size and colour, quotes
  with the correct seasonal price, builds the order, and hands off with a summary.
- **Policy fit.** closer is a *business-specific* sales and support assistant, consistent with the WhatsApp Business
  policy in force since 2026-01-15, which bars only general-purpose AI chatbots
  ([TechCrunch](https://techcrunch.com/2025/10/18/whatssapp-changes-its-terms-to-bar-general-purpose-chatbots-from-its-platform/)).
  See [ADR-0013](../adr/0013-official-meta-cloud-apis-only.md).
- **KPIs** *(hyp.)*: ≥60% of conversations resolved without a human by the end of H1; first-response p50 ≤10 s; +20% relative
  chat-to-order conversion against the merchant's baseline; ≥95% of orders with a complete, courier-valid address.

### 5.5 owlERP · Order risk and dispatch (`shield`): COD protection and dispatch

- **Problem.** Refused COD parcels cost a two-way courier fee, packaging, locked stock and wasted ad spend. Merchants either
  call every customer by hand (slow and costly) or call nobody (high RTO).
- **Genesis capabilities:**
  - **Shield Risk Score v2** (below)
  - courier telemetry provider (simulator)
  - **automated, disclosed Bengali voice confirmation** with calling-hours and retry settings
  - **advance delivery-fee gateway** through bKash and Nagad (simulator)
  - courier booking and tracking for Steadfast, Pathao and RedX (simulators first, [ADR-0012](../adr/0012-integration-ports-and-simulators.md))
  - dispatch queue
  - audited manual override
  - outcome capture (delivered, refused, returned) feeding the network ledger
- **Shield Risk Score v2.** Specified in [`../architecture/fraud-scoring.md`](../architecture/fraud-scoring.md) and
  [ADR-0009](../adr/0009-shield-risk-score-v2.md). It is a Bayesian, Beta-smoothed **refusal probability** built from recency-weighted network
  outcomes, courier telemetry and the merchant's own history. It adds capped, **reason-coded** adjustments (blacklist,
  velocity, high-value-new, poor address, loyal, prepaid) and hard rules, and maps to tenant-tunable bands: auto-approve,
  voice-confirm or advance-fee. Network signals use HMAC pseudonyms and are released only above minimum-merchant
  thresholds ([ADR-0010](../adr/0010-phone-pseudonymisation-hmac.md)).
- **Fairness and recourse:**
  - Shield never cancels an order on its own judgement. By default, an exhausted voice call escalates to an advance-fee request.
    Cancellation happens only if the merchant explicitly sets `voice_exhausted_action = cancel`, and that setting is audited.
  - Every decision carries reason codes the merchant can read.
  - Customer-facing copy never says "fraud" (see brand voice).
  - A shopper can contest a network flag through the merchant, and the contest is logged and reviewed.
  - Network participation is opt-in on a **give-to-get** basis: contribute outcomes to receive signals.
- **Compliance guards.**
  - The advance amount defaults to the delivery charge, capped by a country-pack setting.
  - A **48-hour dispatch SLA timer** runs on every advance-paid order, with an auto-refund workflow, in line with Bangladesh's Digital Commerce
    Operation Guidelines ([The Daily Star summary](https://www.thedailystar.net/node/3171656); *verify the current text with counsel*).
- **Horizons.** H1: live courier, wallet and telephony adapters; the network ledger goes live with consent; calibration dashboard.
  H2: **SRS-3** machine-learning model after ≥50k labelled outcomes; address-quality model; optional escrow. H3: cross-country networks per pack.
- **KPIs** *(hyp.)*: **−30% relative refusal/RTO rate within 90 days** for the shield cohort against its pre-owletly baseline; voice
  calls on ≤25% of COD orders; ≥60% of advance-fee requests paid; Brier score tracked weekly; median order-to-dispatch-ready
  time ≤30 minutes within calling hours.

### 5.6 owlLIVE (`live`): live-stream selling

- **Problem.** During a live session, hundreds of "L-23 1 pc" comments scroll past. Items get double-sold. "Booked" buyers never pay.
- **Genesis capabilities:**
  - live sessions mapped to products through **comment codes**
  - a parser for code, quantity and size variants in Bengali and Latin digits
  - **timed stock locks** (reservations with TTL)
  - **one private-reply checkout link per comment**, within Meta's limits (one message per comment, within 7 days; Instagram Live only during the broadcast) ([Meta: Private Replies](https://developers.facebook.com/docs/messenger-platform/discovery/private-replies))
  - waitlists
  - auto-release of unpaid holds
  - session summary
- **Horizons.** H1: live Meta webhooks; a host overlay showing what sold and what's left. H2: multi-host and multi-page; TikTok
  Live where APIs permit; an AI co-host that answers repeated questions in the comments.
- **KPIs** *(hyp.)*: comment-to-checkout-link p95 ≤5 s; zero oversells; hold-to-paid conversion visible per session.

### 5.7 owlERP · Profit (`pulse`): ad attribution and net realised profit

- **Problem.** Meta reports messages and purchases, not *delivered, collected* orders. Owners optimise toward refusals without knowing it.
- **Genesis capabilities:**
  - ad-spend import (simulator)
  - attribution from ad or post to chat to order to outcome
  - **net realised profit** = delivered revenue − COGS − ad spend − courier fees (both legs) − refusal and return losses − wallet fees, **read from the ledger**
  - KPI tiles and trends
- **Horizons.** H1: live Meta Marketing API, Click-to-WhatsApp and Click-to-Messenger referral parameters, and delivered-ROAS by campaign. H2: Conversions
  API feedback of *delivered* events so Meta optimises toward real buyers; cohort LTV; product profitability.
- **KPIs** *(hyp.)*: ≥80% of ad spend attributed to outcomes; dashboard freshness ≤15 minutes; at least 50% of active owners view it weekly.

### 5.8 owlXR (`try`): AR try-on and 3D/360 viewing

- **Problem.** "Will it suit me?" questions drive returns and stall chats for eyewear, cosmetics, jewellery and watches.
- **Genesis (foundations):** an asset registry for 3D/360 models per SKU, shareable viewer links delivered in chat, and usage events.
- **Horizons.** H2: browser WebAR face and wrist try-on for the top categories. H3: apparel visualisation; creator-made assets
  through the marketplace. Investment is gated on H1 data showing try-on sessions improve conversion or returns.
- **KPIs** *(hyp.)*: conversion uplift for sessions with try-on against a matched control; return-rate delta for try-on SKUs.

### 5.9 owlKEEPER · Games and vouchers (`play`): in-chat gamification

- **Problem.** Repeat purchases rely on discounts posted to everyone, which erodes margin.
- **Genesis (foundations):** a voucher engine with budgets and odds, spin-the-wheel and scratch-card mechanics delivered as chat
  links, single-use codes redeemable in closer and checkout, and anti-abuse rules (one play per contact per campaign).
- **Horizons.** H1: festival campaign templates (Eid, Boishakh, 11.11). H2: loyalty tiers and referral games.
- **KPIs** *(hyp.)*: redemption rate; incremental repeat orders measured against a holdout; zero budget overruns (an invariant).

### 5.10 owletly (parent) and owletly ops: the operations control plane

- **Platform (`identity`):** tenants → companies → users; roles `owner`, `admin`, `accountant`, `sales`, `warehouse`,
  `marketer` and `viewer`; API keys; per-tenant module enablement; settings and feature flags; audit.
- **owletly ops (`ops`, `apps/ops`):** a **manifest-driven** console that renders every module generically. It covers health, settings
  (JSON-Schema validated and audited), flags, actions (dangerous ones need confirmation), **kill switches**, tenants and their
  modules, jobs (retry), outbox (lag, replay), recent events, audit, **incidents**, a read-only **knowledge base**, system
  status and metrics ([ADR-0014](../adr/0014-manifest-driven-ops-control-plane.md), contract §11).
- **owlEDU authoring** lives here too: the owletly team writes the academy's global Bangla and English lessons in ops (§5.11).
- **KPIs** *(hyp.)*: 100% of operator actions audited; time to isolate a misbehaving module under 1 minute (kill switch); MTTR
  under 60 minutes for S1 incidents by H1.

### 5.11 owlEDU (`edu`): the merchant academy

New with the rebrand (D-663, [ADR-0023](../adr/0023-rebrand-to-owletly.md) §3; module document [`modules/edu.md`](../architecture/modules/edu.md)).

- **Who and why.** Business owners and their staff who run their shop on owletly. Many have never used an ERP; a lesson of three to seven
  minutes next to the screen where they work lowers support load and makes the product's depth usable.
- **Capabilities (v0.5).** Courses and lessons in **Bangla and English** (every lesson has both), contextual **tips** on the screens where people
  work (the inbox, orders, products, live sessions, payments, books), short **quizzes graded on the server** (answer keys never reach the browser),
  per-person **progress and streaks** inside the workspace, and a starter academy that ships with the product.
- **Content is global.** Written once by the owletly team in ops (draft, publish, reorder, preview as a merchant) and visible to every workspace,
  free plan included. Merchants do not author content.
- **Requirements.** Every role can learn; progress is personal and is never an audit event; deleting content with progress is refused (unpublish
  instead); tips can be switched off per workspace; reduced motion is respected in every animation.
- **KPIs** *(hyp.)*: share of new workspaces that complete the first-week course; median days from sign-up to first confirmed order for learners
  versus non-learners; support tickets per workspace on topics a lesson covers.
- **Not in v0.5.** An owner's view of staff learning progress, images and video in lessons (lessons are markdown), merchant-authored lessons, shopper-facing learning, third-party courses or a marketplace, certificates.

### 5.12 owletly connect (`connect`): every store, marketplace and catalog in one place

Added 2026-12-05. The founders asked on 2026-12-04 for integration with "any business platform" (D-739, [ADR-0025](../adr/0025-owletly-connect-commerce-platforms.md);
module document [`modules/connect.md`](../architecture/modules/connect.md)). It belongs to the owletly parent and is shown in the console as *Apps & channels*.

- **Problem.** An owner who also sells on a website or a marketplace types stock and orders in twice, oversells when two channels sell the
  last unit, and cannot tell what each marketplace still owes after its fees and refunds.
- **Capabilities (v0.6, simulator mode).** Connect Shopify, WooCommerce, Daraz, Amazon, Whop, the Meta catalog and Google Merchant Center,
  and AliExpress for dropship sourcing, through official APIs only. owletly leads the catalog by default and **always leads stock**: one stock
  pool is pushed to every channel (available minus a buffer), and the **oversell guard** pauses a product on every channel when one sells
  stock that is gone. Channel orders are imported once into sales with the channel's prices, tax and fees. Stock the channel holds (Amazon FBA,
  Daraz FBD) is never pushed, and orders the channel ships itself are never handed to a courier. **Money a channel collects is recorded,
  never held** (D-587): payouts, fees, refunds and reductions reach books through a clearing account per connection, with a view of what each
  channel still owes. Meta one-click connect replaces pasted page tokens for the inbox (pasting stays as a developer fallback).
- **owletly as a platform.** Scoped API keys, signed outbound webhooks and an **MCP server** let the owner's own tools and AI assistant
  (Claude, ChatGPT and others) read and act on the shop within every module's rules ([open-platform.md](../architecture/open-platform.md)).
  An AI listing writer drafts each channel's title, bullets and description in English and Bangla from facts only; the owner reviews them
  before anything is published.
- **Requirements.** Official APIs only; third-party credentials sealed and never returned to a browser; every connector, connection and sync
  visible and switchable in ops; a consent link sent to another shop owner cannot connect their shop to the sender's workspace; disconnecting
  erases the buyer data that came only from that channel while orders and books stay; platform data is never used to train models.
- **KPIs** *(hyp., proposed 2026-12-05 for the founders to confirm)*: oversells per 1,000 channel orders; share of channel orders imported
  without a manual step; days from a channel payout to its reconciliation in books; share of active workspaces with at least one channel connected.
- **Not in v0.6.** A live run against any platform (gates F-1 to F-6 are open: [roadmap](roadmap.md) §3.4 and §3.8), Shopify App Store installs,
  Amazon push notifications, FBA as a channel warehouse, autopilot rules, OAuth for the MCP server.

## 6. Platform capabilities

| Capability | Genesis v0.1 | Horizon |
|---|---|---|
| Multi-tenant isolation | Postgres **forced RLS** on every tenant table; tenant from credential ([ADR-0003](../adr/0003-postgres-schema-per-module-forced-rls.md)) | Dedicated-database tier for regulated or enterprise tenants (H3) |
| Multi-company, multi-currency | Companies per tenant; money as `bigint` minor units with ISO currency; FX rates ([ADR-0007](../adr/0007-money-integer-minor-units.md)) | Consolidation, revaluation (H2) |
| RBAC | Seven roles, permission keys per module manifest | Custom roles; field-level rules (H2) |
| Audit | `platform.audit_log` in the business transaction | Tamper-evident hash chain export (H2) |
| Events and integrations | Transactional outbox → NATS JetStream; idempotent consumers; outbound webhooks (H1) | Public event subscriptions for apps (H2) |
| Workflow automation, **Flow** (§7) | Module actions and events as building blocks | No-code triggers → conditions → actions over the event catalog, with dry-run (**H2**) |
| No-code customisation, **Studio** (§7) | Settings plus JSON-Schema forms | Custom fields, views, reports and approval steps without code (**H3**) |
| Marketplace and SDK | Typed TypeScript SDK (`packages/sdk`); documented API | Partner SDK, app manifest, revenue share, review (H2 preview, H3 GA) |
| Mobile | Responsive console (360 px+); lightweight public checkout | Installable PWA with push (H1); native shells (H2) |
| Offline tolerance | Idempotent writes; retry-safe clients; checkout works on slow 3G | POS and warehouse offline queues with conflict resolution (H2) |
| i18n and country packs | bn and en; Asia/Dhaka; BDT; lakh/crore formatting | Packs: tax, CoA, couriers, wallets, language, residency, regulatory timers ([ADR-0019](../adr/0019-country-packs.md)) |
| Importers and exporters | CSV/XLSX for contacts and products | Odoo, Shopify, WooCommerce and Excel importers (H1); full export (H1) |
| Commerce channels, **owletly connect** (§5.12) | — | Built in simulator mode in v0.6 (2026-12-05): stores, marketplaces and catalogs, one stock pool, channel orders and payouts into sales and books, scoped API keys, outbound webhooks and MCP; live per platform once its gate clears (H1) |
| AI service | `owletly-brain`: understand, reply, embed, voice script; offline deterministic fallback ([ADR-0011](../adr/0011-owletly-brain-ai-service.md)) | Speech-to-text and text-to-speech providers (H1), image embeddings (H2), fine-tuned Bengali models (H2+) |

## 7. Future suite (Horizons)

Each future product enters development only when its **entry criteria** are met. This guards against Odoo-style breadth before depth.
Names and colours are assigned when a product enters build, through the brand process ([brand guidelines §3.2](../brand/brand-guidelines.md), [ADR-0023](../adr/0023-rebrand-to-owletly.md)): until then each is written by its feature name, and whether it becomes a new `owl` + SUFFIX product or a feature inside an existing one is a founders' decision.

| Product | Scope | Why it fits owletly | Entry criteria | Horizon |
|---|---|---|---|---|
| **Procure** | RFQs, vendor quotes, vendor bills, three-way match, landed cost, supplier scorecards | Stock reorder rules and books AP already exist | ≥30% of ICP-2 tenants raising POs in stock | H2 |
| **POS** | Offline-tolerant point of sale for showrooms and pop-ups; shared stock and books; bKash and Nagad QR | Omnichannel ICP-2 | ≥100 ICP-2 tenants with a physical outlet | H2 |
| **Desk** | Helpdesk on the closer inbox: tickets, SLAs, returns and exchanges, CSAT | The inbox is already ours | Post-purchase intents above 25% of conversations | H2 |
| **People** | Employees, attendance, leave, payroll with Bangladesh rules, commissions for inbox agents and live hosts | Agent and host incentives tie to sales data | ≥50 tenants with 20+ staff | H3 |
| **Make** | Light manufacturing: BOMs, work orders, made-to-order tailoring | Many apparel sellers tailor to order | ≥10% of tenants producing in-house | H3 |
| **Projects** | Projects, tasks and timesheets for services businesses and agencies | Agency channel (ICP-5) | Agency programme live | H3 |
| Flow / Studio | See §6 | Platform leverage | Event catalog stable for two quarters | H2 / H3 |

## 8. Non-functional requirements

### 8.1 Service-level objectives

Targets apply from Horizon 1 general availability. Genesis measures but does not guarantee them.

| SLI | Target |
|---|---|
| Core API availability (monthly) | **99.9%** (H1 pilot: 99.5%) |
| Webhook ingest acknowledgement | 99.95% acknowledged; **p99 ≤ 500 ms** (persist, then process asynchronously) |
| Public checkout page availability | 99.9% |
| closer reply latency | Deterministic path **p95 ≤ 1 s**; LLM path **p50 ≤ 3 s, p95 ≤ 8 s** |
| `QuotePrice` | p95 ≤ 50 ms |
| shield `Assess` | p95 ≤ 300 ms with cached telemetry. Courier lookups are asynchronous with a 2 s timeout and fallback to cached or prior evidence. |
| Ledger `Post` | p95 ≤ 100 ms |
| Console read APIs | p95 ≤ 300 ms |
| Outbox relay lag | p95 ≤ 2 s; alert at 30 s |
| Job pickup | p95 ≤ 5 s |
| Live comment → private checkout link | p95 ≤ 5 s |
| Durability | RPO ≤ 5 min (WAL archiving / PITR); RTO ≤ 1 h; restore drill every month |

### 8.2 Scale targets *(hyp.)*

| Dimension | Genesis / H1 design point | H2 | H3 |
|---|---|---|---|
| Tenants | 1,000 | 20,000 | 100,000+ |
| Orders per day (all tenants) | 50,000 | 1,000,000 | 5,000,000 |
| Inbound messages per second (burst, Eid or 11.11) | 300 | 3,000 | 15,000 |
| Concurrent live sessions × comments per minute | 10 × 3,000 | 200 × 3,000 | 1,000 × 5,000 |
| Approach | One modular-monolith deployment plus Postgres | Horizontal stateless core, read replicas, monthly partitions for messages, events and outbox | Cell-based (tenant shards per region), dedicated tiers |

### 8.3 Security

- OWASP ASVS Level 2 as the target. Parameterised SQL only. Forced RLS. argon2id password hashing. MFA for owners and platform operators (H1).
- Webhook HMAC-SHA256 verification with constant-time comparison. Wallet payments confirmed server-side.
- Public links are signed and expiring, with no PII in URLs.
- Secrets live in a secret store and are never logged; credentials are masked in ops.
- 100% of privileged actions are audited.
- Dependency and container scanning in CI. External penetration test before H1 general availability. Responsible-disclosure policy.

### 8.4 Privacy and compliance (Bangladesh first)

| Regime | What it means for owletly | Owner |
|---|---|---|
| **Personal Data Protection Ordinance 2025.** Gazetted 2025-11-06, amended February 2026, and reportedly enacted by Parliament in April 2026 (*confirm*). 18-month transition to about **May 2027**. Fines of 1–5% of turnover ([BD-SCL](https://bd-scl.com/insights/personal-data-protection-ordinance-2025-compliance.html); [Digital Policy Alert](https://digitalpolicyalert.org/event/38601-president-implemented-personal-data-protection-amendment-ordinance-2026-ordinance-no-23-of-2026)). | owletly is a *processor* for merchant data and a *fiduciary* for the shield network ledger. Required: consent and notice at checkout; purpose limitation; retention schedules; data-subject access, correction and erasure flows; a processor agreement with merchants; breach response; records of processing. Finish **before the transition ends**. | Product, legal, platform |
| **Cyber Security Ordinance 2025.** Replaced the Cyber Security Act 2023, which had replaced the Digital Security Act 2018 ([Prothom Alo](https://en.prothomalo.com/bangladesh/government/5gj5obvmuw)). | Security baseline, incident handling, and cooperation procedures for lawful requests (documented in a runbook). | Platform |
| **VAT & SD Act 2012 and Rules 2016.** Mushak 6.3 tax invoice with seller and buyer BIN; standard VAT 15% ([Rakib Hassan, Mushak 6.3](https://rakibhassan.eu/mushak-6-3-vat-invoice-bangladesh/); [PwC Tax Summaries](https://taxsummaries.pwc.com/bangladesh/corporate/other-taxes)). | books tax codes and invoice fields (H1); statutory record retention via the country pack. | Books |
| **Digital Commerce Operation Guidelines 2021** (applies to social-media sellers). | Advance limits and dispatch, delivery and refund timers in shield and sales; display of trade licence and DBID/UBID on checkout pages. | Shield, checkout |
| **Meta Platform Terms, WhatsApp Business Policy, Messenger Platform Policy.** | Official APIs only; 24-hour window; template rules; private-reply limits; business-specific AI only ([ADR-0013](../adr/0013-official-meta-cloud-apis-only.md)). | Closer, live |
| **MFS merchant terms** (bKash, Nagad) and **Bangladesh Bank** rules | Tokenised checkout; server-side verification; refunds through the same channel. | Shield, books |
| **Telecom rules for automated calls** (via a licensed telephony partner) | Disclosure, calling hours, opt-out; confirmed with the partner. | Shield |
| **Card data** | Out of scope. No PANs ever touch owletly (wallet and gateway redirects only), so we avoid PCI DSS scope. | Platform |
| **Accessibility** | WCAG 2.2 AA for the console, ops and checkout ([brand guidelines](../brand/brand-guidelines.md) §4). | Frontend |

### 8.5 Data residency

The country pack defines residency. For Bangladesh, the February 2026 amendment narrowed in-country copy requirements to
*restricted* personal data and Critical Information Infrastructure ([TechWorldBD, 2026-01-10](https://en.techworldbd.com/news/325)).
owletly keeps a single logical region per tenant, offers a **Bangladesh-hosted deployment option in H1**, and never moves
network-ledger pseudonyms across a pack's borders without that pack's consent rules.

### 8.6 Experience

- Bengali and English UI from day one. Banglish understanding in AI.
- Bengali digits and lakh/crore grouping by locale. Asia/Dhaka time.
- The checkout page loads its initial JavaScript under 100 KB and stays usable on slow 3G.
- The console works at 360 px width. The voice script includes a disclosure line.

## 9. Success metrics

**North Star: Delivered GMV through owletly (DGMV).** This is the value of orders that were *delivered and collected*, net of
refusals and returns. It rewards conversion (closer, live, play), protection (shield) and fulfilment (stock) together,
and it cannot be gamed by placed-but-refused orders.

| Layer | Metric | Target *(hyp.)* | Product |
|---|---|---|---|
| Outcome | Refusal/RTO rate (relative change against the tenant's pre-owletly baseline) | −30% at 90 days (shield cohort) | shield |
| Outcome | Chat-to-order conversion (relative) | +20% | closer |
| Outcome | Net realised profit visibility (share of owners viewing weekly) | ≥50% of active owners | pulse |
| Efficiency | First-response time p50 | ≤10 s, 24/7 | closer |
| Efficiency | AI containment (resolved without a human) | ≥60% by end of H1 | closer |
| Efficiency | Month-end close time | ≤3 business days | books |
| Efficiency | Remittance auto-match rate | ≥95% | books |
| Efficiency | Order → dispatch-ready (median, within calling hours) | ≤30 min | shield, stock |
| Quality | Oversells in live sessions | 0 | live, stock |
| Quality | Shield calibration (Brier score, weekly) | Improving quarter on quarter | shield |
| Business | Activation (first delivered order within 7 days of sign-up) | ≥60% | all |
| Business | Logo churn (monthly) | <3% | all |
| Business | Net revenue retention | ≥110% from H2 | all |
| Business | Suite attach (tenants using ≥3 products) | ≥40% by H2 | all |

## 10. Pricing and packaging hypothesis

*(hyp.: to be validated through Van Westendorp surveys with 30+ ICP-1 merchants and pilot conversion. Currency assumptions: Tk 122 per USD and Tk 1.4 per INR, as of November 2026.)*

**Principles:**

- Charge for **outcomes and usage, not seats.** Inbox agents and live hosts are often part-time, so seat pricing
  punishes exactly the customers we want.
- A generous free tier for discovery.
- Usage-based AI so that cost tracks value.

| Plan | Price / month *(hyp.)* | Includes |
|---|---|---|
| **owletly free** | Tk 0 | 1 channel; 50 orders a month; books and stock basics; 100 AI conversations; 50 shield checks |
| **Product plans** (one product of the family, for example owlKEEPER or owlERP) | Tk 1,490 each | One product at full depth; 3 seats; fair-use AI quota |
| **owletly suite: Growth** | Tk 4,990 | All Genesis products; 5 seats (+Tk 290 per extra seat); 1,000 AI conversations; 1,000 shield checks |
| **owletly suite: Scale** | Tk 14,990 | 20 seats; multi-company; API and webhooks; priority support; Bangladesh-hosted option |
| **Outcome plan** (alternative to the suites) | Tk 3 per delivered order *(hyp.)* | All products; pay only for DGMV orders |

**Usage meters** *(hyp.)*: Tk 1.5 per shield check beyond quota; Tk 6 per voice confirmation (telephony pass-through plus margin);
Tk 0.75 per AI-resolved conversation beyond quota; wallet fees passed through at cost.

**Benchmark.** In India, Odoo Standard is ₹580 per user per month (about Tk 810) and Custom ₹1,080 (about Tk 1,510), before
implementation ([Deccan Chronicle](https://www.deccanchronicle.com/business/in-other-news/odoo-20-strengthens-business-operations-with-deeper-india-specific-compliance-features-1999331)).
A 10-seat Odoo Custom team is about Tk 15,100 a month in licences alone, while owletly Growth with 10 seats would be about Tk 6,440.

## 11. Go-to-market

**Beachhead: Bangladeshi f-commerce (ICP-1), starting in Dhaka and Chattogram.**

- **Land with shield and closer.** Their ROI is visible in 30–90 days: fewer refusals and faster replies.
- **Expand to stock and books.** Data already flows into them, so the switching cost is near zero.
- **Then pulse, live and play.**

**Motions and channels:**

1. **Courier partnerships.** We are courier-neutral (Steadfast, Pathao, RedX and others), so couriers gain fewer returns. Co-marketing and
   bundled onboarding follow. We position against courier-owned stacks such as Pathao Commerce, launched September 2026, where neutrality is a merchant concern.
2. **Wallet partnerships** (bKash, Nagad merchant programmes) for advance-fee adoption.
3. **Meta ecosystem**: Business Partner status, Click-to-WhatsApp and Click-to-Messenger playbooks, and live-commerce education.
4. **Community-led growth**: Bengali content, f-commerce groups, monthly "RTO Report" benchmarks built from aggregated, anonymised network data.
5. **Agencies and implementers (ICP-5)**: revenue share; they bring 10–200 merchants each.
6. **Odoo, ERPNext and Shopify migration offers**: importers plus a coexistence "bridge" ([competitive analysis](competitive-analysis-odoo.md) §6).

**Expansion through country packs** ([ADR-0019](../adr/0019-country-packs.md)). Next markets are scored on:

- COD share and RTO pain
- share of social and chat commerce
- courier and wallet API landscape
- language model readiness
- regulatory clarity
- partner access

Candidate sequence *(hyp.)*:

- **Pakistan** (COD-heavy, WhatsApp, Urdu and Roman Urdu as a Banglish analogue)
- **MENA COD markets** (Egypt, KSA, with Arabic and RTL)
- **SEA social commerce** (Indonesia, Philippines, Vietnam)
- **Africa** (Nigeria, Kenya)

A pack is "ready" when it includes tax and chart of accounts, at least 2 couriers, at least 1 wallet, a language pack with
≥90% intent accuracy on the local test set, residency rules, and regulatory timers.

## 12. Risks and mitigations

| # | Risk | Likelihood | Impact | Mitigation |
|---|---|:-:|:-:|---|
| R1 | Meta policy or API changes (messaging windows, AI policy, app review delays) | High | High | Official APIs only; business-specific AI; policy watch; channel-agnostic core; simulators; multi-channel (WhatsApp, Messenger, IG, web checkout, SMS fallback) |
| R2 | Courier customer-history data unavailable or restricted | Medium | High | owletly's own consented network ledger; multiple couriers; outcome capture through tracking webhooks; priors that still work with no telemetry |
| R3 | Bengali and Banglish LLM quality or cost | Medium | High | Deterministic fast path; closed intents; guardrails; caching; evaluation set per release; provider abstraction; fine-tuning later |
| R4 | Privacy or regulatory action over cross-merchant data | Medium | High | HMAC pseudonyms; k-thresholds; opt-in give-to-get; processor agreement; DPIA; counsel review before the network goes live |
| R5 | Fairness harm (false positives burden honest shoppers) | Medium | Medium | Shield never refuses to sell; reason codes; contest flow; holdout measurement of false positives; respectful copy |
| R6 | Pathao Commerce, a courier-owned bundle, sets a low price anchor | High | Medium | Courier neutrality; ERP depth (books and stock); multi-courier risk network; AI agent depth; outcome pricing |
| R7 | Odoo or another ERP adds COD and courier features through partners | Medium | Medium | Speed; network effects in shield data; a conversation-native UX that partner modules can't reproduce |
| R8 | Breadth trap: trying to match Odoo module for module | High | High | Horizon entry criteria (§7); suite built on one event spine; importers and bridge instead of features |
| R9 | Wallet and telephony onboarding delays | Medium | Medium | Simulators; parallel partner tracks from day one of H1 |
| R10 | Economic or political shocks in the beachhead | Medium | Medium | Low burn; country packs; remote-first ops |
| R11 | Data residency forces in-country hosting | Medium | Medium | Bangladesh-hosted option in H1; cell architecture by H3 |
| R12 | Trademark conflict on "owletly" or one of the five product names | Medium | Medium | Clearance in BD and target markets (classes 9, 35, 42); descriptor lockups ("by owletly"); fallback naming plan ([brand guidelines](../brand/brand-guidelines.md) §12; founders' question Q77) |

## 13. Out of scope (revised)

| Exclusion | Type | Note |
|---|---|---|
| First-party delivery logistics or shipping operations | Strategic, permanent | Courier-neutral by design. |
| General-purpose website or storefront builder | Sequencing, through H2 | Checkout pages and a lightweight catalog link page **are** in scope. Revisit in H3. |
| Card acquiring, becoming a PSP, lending or holding customer funds | Strategic | Partner with wallets and PSPs. Never hold money. |
| Unofficial WhatsApp or QR automation, scraping Meta | Permanent | Account-ban and legal risk ([ADR-0013](../adr/0013-official-meta-cloud-apis-only.md)). |
| General-purpose AI assistant on WhatsApp | Permanent | Barred by WhatsApp policy since 2026-01-15. closer is business-specific. |
| Consumer marketplace (B2C discovery app) | Strategic | We power merchants, not a marketplace that competes with them. |
| Markets outside Bangladesh | **Sequencing only** | Enabled by country packs. *Not* an architectural limit. |
| Voice and NLP languages beyond Bengali and English | **Sequencing only** | Arrive with country packs. The platform is i18n-ready. |
| Heavy manufacturing (MRP II, PLM, quality) | Through H3 | Make covers light and made-to-order manufacturing only. |

## 14. Traceability from v1 to v2

| v1 element | v2 home |
|---|---|
| Module A: core ERP (ledger, inventory, order and invoicing) | owlERP (`books`, `stock`), owlKEEPER (`sales`) |
| Module B: AI sales agent, multimodal, seasonal pricing, landing page, live engine | owlKEEPER (`closer`, `checkout`), owlERP (`stock` pricing), owlLIVE |
| Module C: fraud scoring, voice confirmation, advance fee | owlERP (`shield`: SRS-2, [ADR-0009](../adr/0009-shield-risk-score-v2.md)) |
| Module D: ad attribution, net realised profit | owlERP (`pulse`) |
| Module E: WebAR, gamification, 3D | owlXR (`try`), owlKEEPER (`play`) |
| Phases 1–4 | Genesis v0.1 → H1 → H2 → H3 ([roadmap](roadmap.md)) |
| Personas (4) | 8 personas plus 5 ICP tiers (§3) |
| Out of scope | §13 (revised) |
| *New in v2* | owletly ops control plane; country packs; NFRs and SLOs; compliance; pricing; GTM; risks; future suite |

## 15. Open questions

1. Confirm the PDPO's current legal status (Act or Ordinance) and its regulator. Is owletly a *significant data fiduciary* for the network ledger?
2. Courier contracts: which couriers will grant customer-outcome data, on what terms, and with what consent wording?
3. Telephony partner: per-minute cost, Bengali TTS quality bar, and rules for automated calls.
4. Do the advance limits in the Digital Commerce Operation Guidelines count a pure delivery-charge prepayment as an "advance"? (Counsel.)
5. Pricing: will merchants accept per-delivered-order pricing, or is a flat suite price easier to buy?
6. First country pack after Bangladesh: Pakistan or Egypt? Decide by Q3 2027 using the §11 scoring.
