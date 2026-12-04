# Competitive analysis: Odoo and the field

> **Renamed to owletly (2026-12-03, [ADR-0023](../adr/0023-rebrand-to-owletly.md)).** This analysis was written in November 2026 under the product's former code name. The product is named **owletly** throughout below and its modules by their current product and feature names (owlERP, owlKEEPER, owlLIVE, owlXR; future modules by feature name); competitor facts, dates and sources are unchanged and were last verified on 2026-11-17.

> **Status:** Living document · **Owner:** Product strategy · **Date:** 2026-11-17 · Next review: Q1 2027, or at the next Odoo major release
> **Related:** [PRD v2](prd-v2.md) · [evaluation](evaluation-v1.md) · [roadmap](roadmap.md)
> **Conventions:** every web source was accessed on **2026-11-17**. *(est.)* marks an estimate, and *(unverified)* marks something we believe but could not confirm from a primary source.
> Feature claims about competitors reflect public documentation and partner analyses. Re-verify before using them in sales material.

## 1. Odoo snapshot (November 2026)

| Dimension | Fact | Source |
|---|---|---|
| Current major version | **Odoo 20**. Unveiled at Odoo Experience 2026, Brussels, **24–26 September 2026**. General availability was reported for October 2026 *(unverified)*. Odoo 19 was presented in September 2025. | [Ksolves](https://www.ksolves.com/blog/odoo/odoo-20-expected-features-release-insights); [Startupbusiness](https://www.startupbusiness.it/en/?p=148095) |
| Size of the release | 880 top-level Enterprise modules in v20, up from 793 in v19 (187 added, 90 removed). AI modules grew from **15 to 51**. | [Octura Solutions, Odoo 20 guide](https://octurasolutions.com/resources/whats-new-in-odoo-20-every-app-feature-guide) |
| AI direction | AI agents that read and write Odoo records under user permissions; external AI tools connected through the **Model Context Protocol (MCP)**; knowledge sources embedded with **pgvector**; triggers wired to automation rules; voice commands. Odoo 19 introduced agents connectable to ChatGPT or Gemini. Module counts come from a source diff of the 20.0 pre-release branch (23 September 2026). | Octura (above); [Deccan Chronicle, 2026-10-27](https://www.deccanchronicle.com/business/in-other-news/odoo-20-strengthens-business-operations-with-deeper-india-specific-compliance-features-1999331); [Glorium Tech](https://gloriumtech.com/everything-you-need-to-know-about-odoo-19-new-features/) |
| Pricing plans | **One App Free** (one app, unlimited users). **Standard** (all apps, Odoo Online only). **Custom** (all apps plus Studio, *agentic AI*, multi-company, external API, and Odoo.sh or on-premise hosting). | [odoo.com/pricing-plan](https://www.odoo.com/pricing-plan) |
| US prices (annual) | Standard about **$24.90** per user per month promotional and about **$31.10** at renewal. Custom about **$49** promotional and about **$61** at renewal. | [Skysize](https://www.skysize.io/blog/guides-5/how-much-does-odoo-cost-in-2026-the-complete-breakdown-31); [Prospeo](https://prospeo.io/s/odoo-pricing-reviews-pros-and-cons) |
| Price change (2026-09-24) | Standard unchanged. **Custom raised 5–25% in eight currency zones** (Americas unchanged at $49). New **Light User** seat at $8.90 per month (US). It covers HR self-service, POS, inventory barcode and read-only Knowledge, but not CRM, sales or Discuss/WhatsApp inbox work, so part-time inbox agents still need full seats. | [OEC.sh](https://oec.sh/blog/odoo-price-hike-2026-09) |
| India prices (Odoo 20) | Standard **₹580**, Custom **₹1,080** (+20%), Light User **₹195** per user per month. | [Deccan Chronicle](https://www.deccanchronicle.com/business/in-other-news/odoo-20-strengthens-business-operations-with-deeper-india-specific-compliance-features-1999331) |
| Scale | About **€900 M billings in 2026 (+45%)**, targeting €1 B in 2027; about 8,000 employees. | Deccan Chronicle (above) |
| Users and ecosystem | **12–16 M users** (estimates vary by source); **40,000+** community apps. | [CloudPepper statistics](https://cloudpepper.io/blog/odoo-statistics-2026/); [Glorium Tech statistics](https://gloriumtech.com/odoo-statistics/) |
| Bangladesh localisation | `l10n_bd` "Bangladesh - Accounting" (Odoo S.A., LGPL-3): account tags, tax report, demo company. Mushak 6.3 and 9.1 come from **third-party** apps. | [odoo/odoo 19.0 l10n_bd](https://github.com/odoo/odoo/tree/19.0/addons/l10n_bd); [apps.odoo.com l10n_bd_mushak_vat](https://apps.odoo.com/apps/modules/18.0/l10n_bd_mushak_vat); [l10n_bd_vat_return_9_1](https://apps.odoo.com/apps/modules/19.0/l10n_bd_vat_return_9_1) |
| Messaging | **WhatsApp is Enterprise-only.** It is template-centric, with free replies only within 24 h of the customer's last message, and Odoo 20 adds interactive buttons and lists. **No native Messenger or Instagram DM inbox**; third-party modules fill the gap. | [Octura, Odoo 20 WhatsApp](https://octurasolutions.com/resources/odoo-20-whatsapp-and-discuss); [Cybrosys comparison](https://www.cybrosys.com/blog/odoo-20-community-vs-enterprise-features-by-department); [apps.odoo.com Messenger module](https://apps.odoo.com/apps/modules/19.0/haboo_facebook_instagram_messenger) |
| Total cost of ownership | Partner rates of **$75–200 per hour**. Year-one cost for a 25-person team of **$15k–50k beyond licences**. G2 rating 4.3/5 (329 reviews), Capterra 4.2/5 (1,290). Reviewers report upgrade outages when custom modules break. | [Prospeo](https://prospeo.io/s/odoo-pricing-reviews-pros-and-cons) |

### What Community includes, and what needs Enterprise (Odoo 20)

**Community includes:**

- invoicing and bills
- CRM pipeline, quotations and sales
- multi-warehouse inventory, dropship, landed costs
- BOMs and manufacturing orders
- employees, recruitment, time off, attendance, expenses
- projects and timesheets
- website and eCommerce
- POS
- live chat

**Enterprise only:**

- full accounting (general ledger, reconciliation, reports, assets, budgets)
- subscriptions and rental
- VoIP
- the barcode app, shop-floor interface, PLM and quality
- payroll and appraisals
- Gantt and planning views, helpdesk, field service
- **Studio**
- documents, knowledge and sign
- AI features
- WhatsApp
- native mobile apps
- Odoo Online and Odoo.sh hosting

Source: [Cybrosys, Odoo 20 Community vs Enterprise](https://www.cybrosys.com/blog/odoo-20-community-vs-enterprise-features-by-department).

## 2. Feature matrix: Odoo vs owletly

**Legend:** **Yes** = native · **Partial** = native but limited · **3P** = third-party module or app · **No** = not available ·
**Sim** = shipped in Genesis against deterministic simulators, with the live adapter certified in H1 · **H1/H2/H3** = planned Horizon ([roadmap](roadmap.md)).
"owletly horizon" shows where the capability lands if it is not in Genesis.

| Domain | Capability | Odoo Community | Odoo Enterprise | owletly Genesis v0.1 | owletly horizon |
|---|---|:-:|:-:|:-:|:-:|
| **Accounting** | Invoices, bills, payments, credit notes | Yes | Yes | Yes | |
| | Full double-entry GL, reports (TB, P&L, BS) | No | Yes | Yes (immutable ledger) | Consolidation H2 |
| | Multi-company, multi-currency | Partial | Yes | Yes | Revaluation H2 |
| | Bangladesh CoA and tax tags | Yes (`l10n_bd`) | Yes | Yes (BD template, VAT codes) | |
| | Mushak 6.3 invoice and 9.1 return | 3P | 3P | Partial (VAT codes) | 6.3 H1 · 9.1 H2 |
| | Bank reconciliation | No | Yes | No | Statement import H1 |
| | **Courier COD-remittance and MFS-settlement matching** | No | No (3P at best) | Partial (postings) | **Auto-match H1** |
| | RTO and refusal accounting (fees, write-offs, restock) | Manual | Manual (analytic) | **Yes (event-driven)** | |
| **Inventory** | Multi-warehouse, moves, lots and serials | Yes | Yes | Yes | |
| | Reservations with TTL (live holds, checkout) | No | No | **Yes** | |
| | Seasonal months (wrap-around), off-season behaviour, festival overlays | No (price lists only) | No (price lists only) | **Yes** | |
| | Barcode app | No | Yes | No | Mobile pick and pack H1 |
| | Purchase orders | Yes | Yes | Basic | Procure H2 |
| | Demand forecasting | No | Partial | No | H2 |
| **CRM and sales** | Pipeline, quotations, orders | Yes | Yes | Yes | |
| | Order lifecycle with COD states (voice-confirm, advance, refused, returned) | No | No | **Yes** | |
| | Subscriptions and rental | No | Yes | No | Not planned |
| **Conversational commerce** | Messenger inbox | 3P | 3P | **Sim** | Live H1 |
| | Instagram DM inbox | 3P | 3P | **Sim** | Live H1 |
| | WhatsApp Cloud API inbox | No | Yes (template-centric) | **Sim** | Live H1 |
| | Comment → private reply → checkout link | No | No | **Sim** | Live H1 |
| | Facebook and Instagram live commerce (comment codes, holds) | No | No | **Sim** | Live H1; TikTok H2 |
| | AI sales agent (Bengali, English, Banglish; closed intents; price guardrail) | No | Generic AI agents (ChatGPT/Gemini), not channel-native *(unverified for Banglish)* | **Yes** (+ offline fallback) | Voice notes H1; images H2 |
| | Mobile checkout page in chat | Partial (eCommerce) | Partial (eCommerce) | **Yes** | |
| | Website and eCommerce builder | Yes | Yes | No (checkout and catalog link only) | Revisit H3 |
| **COD protection** | Risk score with reason codes | No | No | **Yes (SRS-2)** | SRS-3 ML H2 |
| | Cross-merchant network (privacy-preserving) | No | No | Yes (HMAC; sim data) | Live network H1 |
| | Automated Bengali voice confirmation | No | VoIP only, no AI confirmation | **Sim** | Live H1 |
| | Advance delivery-fee via bKash or Nagad | 3P | 3P | **Sim** | Live H1 |
| | Courier booking and tracking (Steadfast, Pathao, RedX) | 3P | 3P | **Sim** | Live H1 |
| **Marketing and insight** | Social posting (FB/IG) | No | Yes (Social Marketing) | No | Not planned |
| | Ad spend → chat → **delivered** order attribution | No | No | **Sim** | Live H1; Conversions API H2 |
| | Net realised profit (after RTO, ads, courier) | No | Manual | **Yes** | |
| | Loyalty, coupons, gift cards | Yes | Yes | Vouchers (play) | Loyalty H2 |
| | In-chat games (spin, scratch) | No | No | **Yes (foundations)** | |
| | AR try-on, 3D/360 | No | No | 3D/360 links (foundations) | WebAR H2 |
| **Breadth** | POS | Yes | Yes | No | POS H2 |
| | Manufacturing | Yes | Yes (+PLM, quality) | No | Make (light) H3 |
| | HR and payroll | Partial | Yes | No | People H3 |
| | Helpdesk | No | Yes | No | Desk H2 |
| | Projects and timesheets | Yes | Yes (+Gantt) | No | Projects H3 |
| **Platform** | No-code customisation | No | Yes (Studio, Custom plan) | Settings and JSON-Schema forms | Studio H3 |
| | Workflow automation | Yes (automation rules) | Yes | Events and actions | Flow H2 |
| | **Operator control plane** (per-module enable, flags, kill switches, outbox and job replay, incidents) | Module install per database | Plus Odoo.sh tooling | **Yes (owletly ops)** | |
| | Tenant isolation model | Database per customer | Database per customer | Shared DB with **forced RLS** | Dedicated tier H3 |
| | External API | XML-RPC / JSON-RPC | Same (**Custom plan** on Odoo Online) | REST `/v1`, SDK, events | Public webhooks H1 |
| | App marketplace | 40,000+ apps | Same | No | Preview H2, GA H3 |
| | Native mobile apps | No | Yes | Responsive console | PWA H1, native H2 |
| | Open source | Yes (LGPL-3) | No (proprietary) | Decision pending (see §7, Q1) | |
| | Self-host | Yes | Yes (Custom) | Yes (docker-compose, dev) | Supported on-prem H3 |

**Reading the matrix:**

- owletly **already exceeds Odoo** in the conversation-to-cash loop for COD markets: inbox, live, the COD state machine, risk, courier, wallet, RTO accounting and delivered attribution.
- owletly **matches** Odoo on accounting and inventory fundamentals.
- owletly **trails badly** on breadth (POS, MRP, HR, helpdesk, website, Studio, marketplace).

This is the intended shape. The roadmap closes the breadth gaps only where the event spine creates an advantage.

## 3. Other competitors

| Competitor | What it is | Price signal | Strengths | Weaknesses vs owletly | Threat |
|---|---|---|---|---|:-:|
| **Pathao Commerce** (launched September 2026) | Courier-owned commerce stack: storefronts, catalog, orders, inventory, payments, delivery dashboard; **unified inbox** for Messenger, IG and WhatsApp; **AI-assisted address entry**; instant checkout links; automatic pickup dispatch; Pathao Pay payouts; a "trust rating"; connects to Daraz, Shopify and WooCommerce. Pathao reports 15 M+ users, 400k riders and 200k merchants. | Not disclosed | Distribution; logistics data; payouts; brand | **Courier-owned**, so merchants using Steadfast or RedX face a neutrality conflict. No double-entry ledger, VAT or ERP depth is evident; risk is limited to Pathao's own network *(unverified)*. | **High** |
| **Zoho One** | 45–50+ business apps under one licence (counts vary by source) | **$37 per employee per month** (all-employee, annual) or **$90 per user** (flexible) ([Activepieces](https://www.activepieces.com/blog/zoho-one-pricing-2026-plans-per-user-costs-add-ons); [Cloudwards](https://www.cloudwards.net/zoho-one-pricing/)) | Breadth, price, Zoho CRM and Books maturity | No COD, courier or wallet logic for Bangladesh; generic chatbots; no Banglish *(unverified)* | Medium |
| **ERPNext / Frappe** | Open-source ERP (GPL-3) | Free licence; Frappe Cloud from **$5 per month** shared or **$40 per month** dedicated ([Ecosire](https://ecosire.com/blog/erpnext-pricing-explained-2026)) | Cost; South Asia implementer base; third-party Mushak apps exist ([Ecosire ERPNext Bangladesh VAT Mushak](https://ecosire.com/pt/apps/erpnext/erpnext-bangladesh-vat-mushak)) | Same conversational gap as Odoo; implementation-heavy | Medium |
| **Shopify + apps** | Hosted store plus app store | Per-store plans | Storefront quality; apps | **Shopify Payments not available in Bangladesh**; bKash, Nagad and COD rely on apps or gateways ([Shopify Community](https://community.shopify.com/t/requesting-for-shopify-payment-in-bangladesh/418825); [SmartParcel BD](https://apps.shopify.com/smartparcel-bd)); store-first, not chat-first | Medium-Low |
| **Local AI chat startups**: Power in AI, BotSailor, engaze.ai, FastCom AI (Ascend AI), Bikroy Buddy | Chat automation for f-commerce on Messenger, IG and WhatsApp | Various | Speed; local language focus | No ledger, inventory, risk or dispatch; point solutions ([Future Startup on Power in AI](https://futurestartup.com/2025/12/25/power-in-ai-bangladesh-built-ai-product-automating-sales-for-businesses-around-the-world/); [BotSailor](https://botsailor.com/blog/botsailor-a-global-ai-automation-brand-built-in-bangladesh); [agentcommunity: engaze](https://agentcommunity.org/m/engaze); [FastCom AI](https://completeaitraining.com/news/dhaka-based-ascend-ai-develops-fastcom-ai-to-handle/)) | Medium |
| **"Courier ratio" or fraud checkers**: WordPress, Laravel, PyPI and Shopify apps | Look up a phone number's delivery-success ratio across couriers | Free to low | Free; good enough for many | Commodity; ratio-only, no prior, no reasons, no workflow; privacy-questionable. Most wrap courier endpoints such as Steadfast's `fraud_check/{phone}` (as documented by the packages, not by the courier; *unverified*) or scrape courier merchant panels, so access can disappear without notice ([EasyLife Courier Check](https://wordpress.org/plugins/easylife-courier-check/); [Fraud-Checker-BD-Courier-Laravel](https://github.com/AbiruzzamanMolla/Fraud-Checker-BD-Courier-Laravel); [courier-fraud-checker-bd on PyPI](https://pypi.org/project/courier-fraud-checker-bd/0.1.1/)) | Low (validates demand) |
| **Digital khata apps**: TallyKhata, Hishabee | Bookkeeping, wallet and credit for micro-merchants | Freemium | Huge reach. TallyKhata reports 4 M+ registered users and 1 M+ monthly actives; Hishabee reports 1 M+ merchants ([TallyKhata](https://www.tallykhata.com/en/en); [Hishabee impact](https://www.hishabee.io/impact)) | Single-entry, retail-counter focus; no chat commerce or COD risk | Low (partner or importer candidates) |

## 4. Where we win and where we lose

| We win when… | We lose when… |
|---|---|
| Most sales start in a chat, comment or live stream | Most sales come from a web store or a physical counter |
| COD is above 50% of orders and refusals hurt | The customer is prepaid or B2B on credit terms |
| The merchant uses two or more couriers and wants neutrality | The merchant is happy inside one courier's ecosystem (Pathao Commerce) |
| Staff are part-time or shift-based (seat pricing hurts) | The buyer is an IT department comparing 200-module checklists |
| The owner wants profit after RTO and ads | The buyer needs manufacturing, payroll or a helpdesk today |
| The business wants to be live in days, not months | The business already sank $50k into an Odoo customisation it likes |

## 5. Wedge strategy

1. **Wedge: shield plus closer**, sold on measurable ROI. We promise a 30% relative RTO reduction target and 24/7 replies, and we prove it
   with a 30-day **RTO report** built from the merchant's own data. *Positioning: "Stop paying couriers to bring your products back."*
2. **Moat: the network ledger.** Every protected order makes Shield smarter for every participating merchant. The network is
   privacy-preserving (HMAC, k-thresholds) and give-to-get. A ratio checker cannot replicate it, and neither can a single courier.
3. **Expansion: stock and books.** Orders, reservations, courier fees and refusals already post to the ledger. The accountant
   gets a closed month as a by-product, so switching away means losing the books.
4. **Insight: pulse.** Delivered-ROAS changes how the marketer spends, and it becomes the owner's weekly habit.
5. **Platform: ops, SDK and country packs.** Agencies and implementers build on owletly, and new markets come through packs, not forks.
6. **Breadth on the spine.** procure, pos and desk (H2), then people, make, projects and studio (H3). Each is built only when its
   entry criteria are met ([PRD v2](prd-v2.md) §7), so we never fight Odoo feature for feature.

**Against Odoo specifically.** Don't attack the back office head-on. **Sit in front of it.** The coexistence bridge (§6.3)
lets an Odoo merchant run owletly's front office and protection while Odoo keeps the books. Once the ledger postings and
reconciliations happen in owletly anyway, moving the books becomes the easy step.

## 6. Migration path from Odoo

### 6.1 Ways in

| Path | When | Notes |
|---|---|---|
| **API importer** (`owletly import odoo`, an ops action) | Odoo Enterprise on the Custom plan, Odoo.sh, on-premise, or Community | Uses Odoo's external XML-RPC / JSON-RPC API with an API key. **On Odoo Online the external API requires the Custom plan** ([odoo.com/pricing-plan](https://www.odoo.com/pricing-plan)). |
| **File importer** (CSV or XLSX) | Odoo Online Standard, or any version | Uses Odoo's own export of list views. We ship export templates per object. |
| **Coexistence bridge** (H1–H2) | Merchants not ready to move their books | owletly runs owlKEEPER, owlLIVE and owlERP's order risk and stock, and posts summarised journals and invoices to Odoo through its API. Customers and products sync both ways. |

### 6.2 Object mapping

| Odoo model | owletly target | Treatment |
|---|---|---|
| `res.company`, `res.currency`, `res.currency.rate` | `identity` companies, `books` currencies and FX | Direct |
| `res.users` | `identity` users | Recreated and invited (no password import); roles mapped |
| `res.partner` (customers and vendors) | `crm` contacts (+ vendor flag) | Phones normalised to E.164; deduplicated per tenant; channel identities attached later from chats |
| `product.template`, `product.product`, `product.category` | `stock` products and variants | Prices converted to minor units. Odoo price lists → base or off-season prices. **Seasonal months and event overlays are configured after import** (Odoo has no equivalent). |
| `stock.warehouse`, `stock.location` | `stock` warehouses and locations | Direct |
| `stock.quant`, `stock.lot` | Opening stock moves, lots and serials | One opening move per location at cut-over, carrying valuation |
| `account.account` (+ `l10n_bd` tags), `account.journal`, `account.tax` | `books` accounts, journals, tax codes | Mapped to the owletly BD template; unmapped accounts listed for review |
| `account.move` / `account.move.line` (posted) | `books` opening-balance journal at cut-over, plus open AR/AP items | **Trial balance at cut-over** plus open invoices and bills. Full history optional and read-only. |
| `sale.order` / `sale.order.line` | `sales` orders (archived, read-only) | Seeds CRM history (RFM). Delivered or returned outcomes, where present, seed **merchant-local** shield history only. |
| `purchase.order` | `stock` purchase orders (open ones only) | Open POs migrated; closed ones archived |
| `crm.lead` | `crm` pipeline | Stages mapped |

### 6.3 Cut-over playbook

1. **Discover.** The importer runs a dry run and produces a mapping report: counts, unmapped accounts, phone-format errors, duplicates.
2. **Load masters.** Companies, users, contacts, products, warehouses, chart of accounts, taxes.
3. **Freeze date (month end).** Load the trial balance, open AR/AP and stock quants with valuation.
4. **Parallel run for one cycle.** owletly and Odoo both post. A **reconciliation report** compares trial balances and stock values.
5. **Switch.** Odoo goes read-only, or the merchant keeps it in bridge mode.

Every import step is an audited ops action and is idempotent (it can be re-run safely).

The same importer framework covers **Shopify, WooCommerce, ERPNext, TallyKhata and Excel** (H1 priorities: Excel, Shopify, WooCommerce, Odoo).

## 7. Open questions and watch-list

- **Q1: Open-source strategy.** Should we open-source the core (platform plus books and stock) to neutralise Odoo Community and ERPNext,
  and monetise the AI, shield network and ops? This needs an ADR before H2.
- Watch whether Odoo or its partners ship **COD, courier or Messenger** modules for South Asia. Track apps.odoo.com quarterly.
- Watch Pathao Commerce pricing and whether its trust rating opens to other couriers.
- Watch Meta's moves on AI-agent policy and Business AI products in Messenger and WhatsApp.
- Re-verify every Odoo price and edition claim at each Odoo major release.
