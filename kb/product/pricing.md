# Owletly pricing: per-module price list (PROPOSAL for the founders)

> **Status: Proposal — not approved.** Owner: billing (engineering) for the proposal, Founders for the decision ·
> Created 2026-12-07 · Drives: B-10 (D-1084), NEW-7 (D-1104), P2-05 (D-1058), P2-14 (D-1059), Q-7 (D-1086), P1-03 (D-1049) ·
> Design: [ADR-0026 §5](../adr/0026-alpha-on-production-and-sovereign-stack.md), [alpha-plan P2a/P2b](alpha-plan.md) ·
> Where it lives: billing setting `catalog` (ops → Settings → billing), `status: "proposal"` until an operator records the
> founders' approval (`status: "approved"`, `approved_by`, `approved_on`). Module doc: [billing.md §3.11](../architecture/modules/billing.md).

The founders asked for per-module billing ("every module billed separately, merchants only pay for what they use",
B-10; "every new suite becomes an individually billable module", NEW-7), tax-inclusive prices shown after the merchant
picks modules "like Odoo" (P2-05), and a price list that attracts buyers without underselling: "this will be a premium
experience" (P2-14). This page is engineering's proposal for those prices. **Nothing here is charged before the founders
approve it**: during the alpha every tester workspace is on the free `alpha` plan, and pilot workspaces pay nothing until
CF-24 is settled (below).

## 1. What comparable products charge (researched 2026-12-07)

Prices as the vendors' pages showed them on 2026-12-07 (the pages localise currency to the visitor; figures are quoted
in the currency shown). Not a market study: a sanity check for positioning.

| Product | What it is | Price shown | Notes |
|---|---|---|---|
| Odoo (odoo.com/pricing) | ERP suite, per user | One App Free: 0; Standard CAD 35.20/user/month yearly (CAD 44 monthly); Custom CAD 57.90 yearly (CAD 73 monthly) | "All apps" per user; the reference the founders named. A 3-user shop on Standard ≈ CAD 132/month |
| Zoho One (zoho.com/one/pricing) | 45+ apps suite | US$37/employee/month (all-employee, first year, yearly); US$90/user flexible | VAT not included |
| Zoho Inventory (AU page) | Inventory and orders | A$43 Standard, A$120 Professional, A$197 Premium, A$384 Enterprise (yearly billing), free tier 50 orders | GST included in AU |
| Shopify (BD page, USD) | Online store | Basic US$25 (US$19 yearly), Grow US$65 (US$49), Advanced US$399 (US$299) | AU page: A$56 / A$149 / A$575 monthly |
| Gorgias (gorgias.com/pricing) | Shopify helpdesk + AI agent | Starter US$10 (50 tickets), Basic US$60 (300), Pro US$360 (2,000); AI agent US$1.00 per automated resolution | the comparable for owlKEEPER's inbox and AI agent |
| Zatiq (zatiqeasy.com/pricing) | Bangladeshi store builder | Free; Starter Tk 599; Pro Tk 1,099; Growth Tk 2,499 per month (+ per-order fees up to 5 %) | the low end of Bangladeshi SaaS |
| Bangladeshi POS / inventory SaaS (bdstall listings) | Local POS, inventory | from Tk 1,000 per month; desktop POS Tk 12,000-50,000 one-time | commodity tools, no AI, no COD risk |

What this says:

* **Bangladesh**: commodity store builders and POS tools sit at Tk 500-2,500 a month. Owletly is not a store builder: it
  runs the business (books, stock, COD risk, an AI sales agent, every channel). Premium positioning (P2-14) puts a full
  shop at Tk 5,000-10,000 a month, still well below one salesperson's wage, which is what the AI inbox replaces.
* **International**: one Shopify store plus a helpdesk plus an inventory tool costs a small business US$100-200 a month;
  Odoo for 3 users ≈ US$100. Owletly's international prices sit in that range, per module.
* **Per user vs per module**: Odoo and Zoho charge per user. The founders asked for per-module billing; seats are
  included per module (base: 3 seats) so a small shop never pays per head. Extra seats are a later add-on (open question
  Q-P4 below).

## 2. The proposal (monthly, tax-inclusive)

Prices include VAT or GST (P2-05): Bangladesh VAT 5 % for IT-enabled services (P1-03, founders' answer, not
adviser-verified: CF-01, CF-04), Australian GST 10 %, exports GST-free. **Bangladesh prices are set for the Bangladeshi
market, not converted from USD** (Tk 1,490 ≈ US$12 at Tk 125 per US$). A yearly selection costs **10 months** (two months
free, setting `catalog.annual_months`).

### 2.1 Modules

| Module (code) | Kind | What it includes | BDT | USD | AUD |
|---|---|---|---|---|---|
| Owletly base (`base`) | core: every workspace | orders and sales, products and stock, customers (CRM), books, online payments into the merchant's own accounts; 3 seats | Tk 1,490 | $19 | A$29 |
| owlKEEPER Checkout (`checkout`) | paid | checkout pages, payment links, advance fees (merchant's own bKash / card) | Tk 990 | $12 | A$19 |
| owlKEEPER Inbox & AI agent (`closer`) | paid, requires checkout | Messenger, Instagram, WhatsApp inbox; AI sales agent; 1,000 AI conversations a month | Tk 2,990 | $39 | A$59 |
| owlERP Shield (`shield`) | paid | COD risk score, verification, courier booking; 1,000 checks a month | Tk 1,990 | $25 | A$39 |
| Owletly connect (`connect`) | paid | WooCommerce, Shopify, Daraz, Meta and more from one stock and order list | Tk 2,490 | $29 | A$45 |
| owlERP Profit (`pulse`) | paid | profit per order, product and channel | Tk 990 | $12 | A$19 |
| owlLIVE (`live`) | paid, requires closer | live selling, comment-to-order, live codes | Tk 1,990 | $25 | A$39 |
| owlKEEPER Vouchers & games (`play`) | paid | vouchers, spin-to-win, loyalty games | Tk 790 | $9 | A$15 |
| owlXR Try-on & 3D (`try`) | paid | virtual try-on and 3D views | Tk 1,490 | $19 | A$29 |
| owlEDU Academy (`edu`) | **free, optional** (B-10) | lessons and quizzes for owner and staff; owners see staff progress; switch off if not needed | free | free | free |
| owlERP POS & branches (`pos`) | paid, **coming soon** (Phase 3) | point of sale, branches, offline sales | Tk 1,990 | $25 | A$39 |

"Requires" modules are added automatically (the quote names them: `reason: required`).

### 2.2 Bundles (optional discounts; the best saving applies)

| Bundle (code) | Modules | List (BDT) | Bundle BDT | USD | AUD | Saving |
|---|---|---|---|---|---|---|
| Social seller (`social_seller`) | checkout + closer + shield | Tk 5,970 | **Tk 4,790** | $59 | A$89 | ≈ 20 % |
| Multichannel seller (`multichannel`) | connect + checkout + shield + pulse | Tk 6,460 | **Tk 4,990** | $59 | A$89 | ≈ 23 % |
| Owletly suite (`suite`) | every available paid module | Tk 13,720 | **Tk 8,490** | $99 | A$149 | ≈ 38 % |

The base is always added on top: a typical Facebook seller (base + social seller) pays **Tk 6,280 a month** (Tk 62,800 a
year); the whole suite is **Tk 9,980 a month** (US$118, A$178).

### 2.3 Worked examples (what the configurator shows)

| Shop | Selection | Monthly total (tax included) |
|---|---|---|
| One-person shop, books and stock only, no owlEDU | base, owlEDU switched off | Tk 1,490 · $19 · A$29 |
| Facebook seller, COD | base + social seller bundle | Tk 6,280 · $78 · A$118 |
| Multichannel shop | base + multichannel bundle | Tk 6,480 · $78 · A$118 |
| Everything | base + suite | Tk 9,980 · $118 · A$178 |

Bangladesh VAT inside Tk 6,280 at 5 %: about Tk 299 (carved out per line, Mushak-6.3 rounding); the merchant pays Tk 6,280
whatever the rate.

### 2.4 Pilot (Q-7) and the alpha

* **Alpha** (A-27): tester workspaces are on the admin-only free `alpha` plan (every module, never invoiced).
* **Real-merchant pilot** (Q-7, "a discounted price from day one"): an operator enrols each design partner
  (`billing.enrol_pilot`, optional modules). **Interim reading of CF-24**: charging needs a live Bangladeshi billing rail
  (CF-01), real tax invoices (CF-04) and the legal pages, so pilot workspaces pay **nothing** while
  `catalog.pilot.charging` is off. When the founders settle CF-24, ops switches it on: pilot workspaces then pay
  **50 % of the price** (`discount_bps: 5000`) for **6 months** from enrolment (`months: 6`), then the list price.

### 2.5 The plan ladder

The earlier plan ladder (`closer`, `shield`, `books_stock`, `growth`, `scale`, placeholders such as Growth Tk 4,990 /
US$39 / A$59) is **retired from the configurator and the pricing page**. It stays sellable on the old plan endpoints
only while `catalog.offer_legacy_plans` is on (default on until the founders approve this list, so nothing breaks for the
current console); workspaces already on a ladder plan keep it until they choose modules or ops runs
`billing.migrate_to_modules` (the new price starts at their next renewal, with a notice). Recommendation: switch
`offer_legacy_plans` off together with the approval.

## 3. Reasoning

1. **The base carries the value every shop uses** (books, stock, orders, payments): Tk 1,490 is above commodity POS
   (Tk 1,000) because it includes double-entry books and online payments, and it is what a one-person shop pays.
2. **The AI inbox is the most valuable module** (it replaces a salesperson answering chats): priced highest
   (Tk 2,990 / $39), below Gorgias Basic ($60) because 1,000 AI conversations are included rather than billed per
   resolution.
3. **Bundles reward the shops we want** (social sellers, multichannel shops) without discounting single modules.
4. **Premium, not cheap** (P2-14): a full Bangladeshi shop pays Tk 6,000-10,000 a month, 3-4 times a store builder's
   top tier, justified by COD risk savings (one refused parcel costs Tk 120-200 in courier fees) and the AI agent.
5. **Round, tax-inclusive numbers** ending in 90 (Tk) and whole dollars, so the configurator total is the final price.

## 4. Open questions for the founders

| # | Question | Default until answered |
|---|---|---|
| Q-P1 | Approve, change or reject the module and bundle prices (§2.1, §2.2) per currency | proposal stored, nothing charged (alpha, free pilot) |
| Q-P2 | Retire the plan ladder now (`offer_legacy_plans` off) or keep it on sale beside modules | kept on sale on the old endpoints only |
| Q-P3 | Pilot terms once charging: 50 % for 6 months? (Q-7 says "discounted", no figure) | 50 %, 6 months, charging off (CF-24) |
| Q-P4 | Extra seats beyond 3 (base): a per-seat add-on, or more seats per module? | 3 seats; limits are counted, not enforced (P2-14 recommendation) |
| Q-P5 | Yearly price: 10 months (two free)? | 10 months |
| Q-P6 | owlEDU free on every plan and switchable off (CF-31) | as implemented: free, optional |

## 5. How to change the prices

Ops → **Pricing** edits `modules[].prices` and `bundles[].prices` per currency (typed in taka, dollars; stored in minor
units: paisa and cents, monthly, tax-inclusive) and records the founders' approval (`status: "approved"`, `approved_by`,
`approved_on`); every save is an audited settings write with the operator's reason. A price edit on an approved
catalogue makes it a proposal again unless the same save records the founders' approval of the new prices
([ops.md §9.1](../architecture/modules/ops.md)). `annual_months`, `pilot` and `offer_legacy_plans` stay in Ops → Settings
→ billing → `catalog`. A broken catalogue (a sold module without a price in a currency, a bundle
dearer than its modules, a requirement cycle) is refused at read time with 503 `billing_settings_invalid`: billing never
charges a wrong price. The public pricing page (owletly.com/pricing/, `apps/site`) is built from
`GET /public/v1/billing/catalog` per currency at site-build time ([web-hosting runbook §1.1](../runbooks/web-hosting.md));
it shows "Proposed prices" and is not indexed while `status` is `proposal`. Rebuild the site after a price change.

Sources: [Odoo pricing](https://www.odoo.com/pricing), [Zoho One pricing](https://www.zoho.com/one/pricing.html),
[Zoho Inventory pricing](https://www.zoho.com/inventory/pricing/), [Shopify pricing (Bangladesh)](https://www.shopify.com/bd/pricing),
[Shopify pricing](https://www.shopify.com/pricing), [Gorgias pricing](https://www.gorgias.com/pricing),
[Zatiq pricing](https://www.zatiqeasy.com/pricing), [bdstall POS software listings](https://www.bdstall.com/pos-software/),
[Bangladesh Bank FX rate sheet](https://www.bb.org.bd/en/index.php/econdata/exchangerate) (Tk per US$ on 2026-12-07).
