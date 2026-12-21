# Glossary: Bangladesh commerce and Owletly terms

> **Renamed to Owletly (2026-12-03, [ADR-0023](../adr/0023-rebrand-to-owletly.md); internal identifiers 2026-12-04, [ADR-0024](../adr/0024-full-rename-to-owletly.md)).** Entries describe the current names; the former code name appears only in the entries that explain it.

> **Status:** Living document · **Owner:** Product strategy · **Date:** 2026-11-18 · **Revised:** 2026-12-05 (Owletly connect terms: §5.1, checked against the code, with scoped API keys and the MCP server; Meta terms in §4)
> **Related:** [PRD v2](prd-v2.md) · [roadmap](roadmap.md) · [competitive analysis](competitive-analysis-odoo.md) ·
> [fraud scoring](../architecture/fraud-scoring.md) · [architecture contract](../architecture/00-architecture-contract.md)
> **Conventions:** web sources accessed **2026-11-17**. *(est.)* = estimate or typical value that varies by merchant or courier. *(verify)* = believed
> correct but must be confirmed against the current official text before it is used in product copy or legal material.
> Code identifiers are in `monospace`. Bengali is given where merchants commonly use the term.

Sections: [1 Commerce and payments](#1-commerce-and-payments) · [2 Logistics and addresses](#2-logistics-and-addresses) ·
[3 Tax, legal and regulators](#3-tax-legal-and-regulators) · [4 Meta and messaging](#4-meta-and-messaging) ·
[5 Owletly products and platform](#5-owletly-products-and-platform) · [6 Risk, shield and analytics](#6-risk-shield-and-analytics)

---

## 1. Commerce and payments

| Term | Meaning | In Owletly |
|---|---|---|
| **f-commerce** | "Facebook commerce": selling through Facebook pages, groups, Messenger and Instagram, usually with no website. Bangladesh has an estimated 300,000+ f-commerce pages *(est.; [eGrow](https://www.egrow.com/en/blog/bangladesh-cod-whatsapp-2026))*. | Owletly's beachhead (ICP-1). |
| **s-commerce / social commerce** | The general term for commerce through social and chat platforms (Facebook, Instagram, WhatsApp, TikTok). | Conversation-first principle ([PRD v2 §4](prd-v2.md)). |
| **COD (cash on delivery)** | The buyer pays the courier in cash at the door. 86.8% of Bangladeshi online shoppers use it (BBS ICT survey 2024-25, via [Daily Ittefaq](https://en.ittefaq.com.bd/16795/online-shoppers-growing-in-dhaka)). | The default payment mode; the reason shield exists. |
| **Refusal** (ডেলিভারি নেয়নি) | The buyer declines the parcel at the door, or cannot be reached, so the courier never collects. | Order status `refused`. Counts as `R` in SRS-2. |
| **Return** | Goods come back *after* delivery (exchange, defect, change of mind). | Order status `returned`. Posted as a credit note and restock. |
| **RTO (return to origin)** | The courier brings an undelivered parcel back to the merchant, typically after a refusal. The merchant usually pays the delivery fee and often a return fee. RTO rates of 20–40% are reported for many COD sellers *(est.)*. | The leak shield attacks. Refusal losses are posted to books so pulse can show profit after RTO. |
| **Fake order / prank order** (ভুয়া অর্ডার) | An order placed with no intent to buy: a joke, a competitor, or an impulse the buyer abandons. | Signals: velocity, blacklist reports, poor address (SRS-2 reason codes). |
| **Advance delivery fee** (অগ্রিম ডেলিভারি চার্জ) | The buyer prepays the delivery charge (or a small share of the order) before dispatch, usually through bKash or Nagad, to show commitment. | shield's `advance_fee` decision. The default amount is the delivery charge, rounded up to ৳10. Held as a customer advance (liability) until invoicing. |
| **Delivery charge, inside and outside Dhaka** | Merchants typically quote two flat delivery charges: one inside Dhaka and a higher one outside Dhaka (for example ৳60–80 and ৳110–150) *(est.)*. | An order field; the base of the default advance fee. |
| **Pre-order** | Taking an order for an item not yet in stock (common for off-season or imported goods). | stock `off_season_behavior = pre_order`; the Digital Commerce guidelines limit advances on items not ready to ship *(verify)*. |
| **MFS (mobile financial services)** | Mobile-money wallets regulated by Bangladesh Bank. About 24 crore registered accounts (February 2025), many duplicate or dormant ([The Daily Star](https://www.thedailystar.net/business/news/tk-6000cr-moves-daily-not-every-wallet-winning-4220811)). | `wallet` integration kind. |
| **bKash** | The largest MFS provider (a BRAC Bank subsidiary), with 4.20 crore active users (Daily Star, above). | Tokenised-checkout adapter of the `payment` kind: the Bangladesh rail for shoppers paying merchants (their own bKash merchant account) and for merchants paying Owletly. Built and fake-tested; live gated ([ADR-0021](../adr/0021-payment-providers.md)). |
| **Nagad** | The second-largest MFS, operated as the digital financial service of the Bangladesh Post Office; 2.82 crore active users (Daily Star, above). | First-class next to bKash since the founders' decision of 2026-12-02: adapter `payment.nagad` (no refund API: manual refunds), a Bangladesh checkout method and advance-fee provider, and patiHash's Nagad merchant account for Owletly's own subscriptions. Its merchant terms are not researched. |
| **SSLCommerz** | A Bangladeshi card gateway (Visa, Mastercard, local cards, internet banking and wallets on one hosted page) that settles to the merchant's own bank account under the merchant's own enrollment form. | Adapter `payment.sslcommerz`, **dormant**: offered to Bangladeshi workspaces only while the Bangladesh card contingency is on ([ADR-0021 v0.4 note](../adr/0021-payment-providers.md); research [`sslcommerz.md`](../architecture/integrations/sslcommerz.md)). Never run against its sandbox. |
| **Bangladesh card contingency** | The founders' fallback of 2026-12-03 (D-585, D-586): if bKash or Nagad rejects Owletly, operators switch it off and Visa / Mastercard carry the load, for shoppers through the merchant's own SSLCommerz store (`payments.bd_card_contingency`) and for Owletly's own subscription through Stripe on Lumetrix's account (`billing.bd_card_contingency`). Built, **off by default**. | [ADR-0021 v0.4 note](../adr/0021-payment-providers.md); [integrations README](../architecture/integrations/README.md); runbook [§3.3](../runbooks/payments.md). Live use waits on counsel (legal Q14, Q19 to Q22). |
| **Owletly's role (dashboard, not payment party)** | Founders' binding statement of 2026-12-03 (D-587): Owletly is a dashboard and management layer for business owners; it never takes, holds, pools, routes or forwards payments from the owners' own customers, takes no cut and is never their merchant of record; its revenue is the owners' subscriptions only. | Shapes the Stripe Connect account type (the merchant's own full account, no application fee) and the copy on shopper pages. |
| **Rocket, Upay** | Other MFS brands (Rocket is run by Dutch-Bangla Bank). | Candidate adapters; not planned yet. |
| **Flow A / Flow B** | Owletly's two money flows: **A** a merchant pays Owletly for its subscription (`billing`); **B** a shopper pays a merchant at checkout (`payments`). | [ADR-0021](../adr/0021-payment-providers.md); [overview §6.5 and §6.6](../architecture/overview.md). |
| **Merchant of record** | The party legally selling to the payer and receiving the money. For Flow B it is the merchant (money goes straight to its own account; Owletly never holds it). For Flow A it is the Owletly team, through the settlement account of the rail. | Entity names appear only as legal issuer or settlement account; Owletly presents itself as one team. |
| **Payment rail** | The provider and method a market pays with. Rails follow the tenant's country pack: Bangladesh = bKash and Nagad (cash on delivery stays default; plus SSLCommerz cards only under the dormant contingency), every other country = international processors, Stripe first. | `internal/platform/countrypack`; [overview §10.7](../architecture/overview.md). |
| **Stripe, Stripe Connect** | An international payment processor; Connect lets a platform onboard merchants as their own connected accounts (Express) so charges go to the merchant's account. | Flow B international rail and Flow A (Stripe Billing) on the team's account. Stripe does not onboard Bangladesh-registered businesses. |
| **Visa / Mastercard** | Card networks, accepted through a processor, not integrated directly. | Only on Stripe-hosted pages. |
| **SAQ A** | The lightest PCI DSS self-assessment: the card entry happens entirely on the processor's hosted page, so no card data touches Owletly's systems. | Owletly's target; the apps contain no card field (a test enforces it); confirmation by a QSA is a counsel item. |
| **Payment attempt** | One try to collect an amount for a reference (an order or an invoice), with its own provider ids, state machine and idempotency key. Paid only after a verified webhook or a server-side pull. | `payments.attempts`; [payments.md](../architecture/modules/payments.md) §3. |
| **Pay-first checkout** | The order is created as a draft holding its stock, the shopper pays online, and the captured payment confirms the order. | [checkout.md](../architecture/modules/checkout.md) §3.5. |
| **Clearing account** | A ledger asset account that holds provider money until the payout lands in the bank (bKash merchant wallet 1150, card processor clearing 1156). It nets to zero after a payout. | books postings from `payments.*` events. Channels have their own, one per connection (`1158.<id>`, §5.1). |
| **Chargeback / dispute** | The cardholder's bank reverses a card payment; the processor holds the money while the merchant responds. | `payments.dispute.*`; books holds the amount in 1157 until it is won or lost. |
| **Dunning** | The reminder schedule and grace period for an unpaid subscription invoice, ending in suspension. | `billing` (days 0, 3 and 7, then grace, then `tenant_suspended`); [runbook §10](../runbooks/payments.md). |
| **TEST page** | The simulator's hosted payment page in the checkout app (`/pay/sim/<token>`), clearly labelled, with Approve, Decline and Cancel buttons. | Simulator mode only; every other mode answers 404. |
| **Tokenised checkout** | A merchant payment flow in which the buyer authorises a payment inside the wallet's own page or app; the merchant never sees wallet credentials. | The only wallet flow Owletly uses. Payments are always confirmed with a server-side query. |
| **trxID** | The transaction ID a wallet returns for a payment. | Stored on the payment record; matched in books. |
| **"Send Money" to a personal number** | Merchants often ask buyers to send money to the owner's personal wallet. It is untraceable to an order and mixes personal and business money. | Not supported. Owletly uses merchant payment APIs only. |
| **Taka (৳, BDT) and paisa** | Bangladesh's currency; 1 taka = 100 paisa. | Money is stored as `bigint` paisa with `currency = 'BDT'` ([ADR-0007](../adr/0007-money-integer-minor-units.md)). |
| **Lakh / crore** (লাখ / কোটি) | 1 lakh = 100,000; 1 crore = 10,000,000. Written with South Asian grouping: ১২,৩৪,৫৬৭ / 12,34,567. | Locale formatting in the console ([PRD v2 §8.6](prd-v2.md)). |
| **Bengali digits** | ০ ১ ২ ৩ ৪ ৫ ৬ ৭ ৮ ৯. Shoppers mix them freely with Latin digits in phones, prices and comment codes. | Parsers in closer and live accept both. |
| **Banglish** | Bengali written in Latin script, often mixed with English ("apu dam koto?"). | `language: "banglish"` in owletly-brain ([contract §9](../architecture/00-architecture-contract.md)). |
| **Apu / bhaiya** (আপু / ভাইয়া) | Polite forms of address ("sister" / "brother") used by shoppers and sellers in chat. | Recognised as greetings. The agent persona may use them if the merchant opts in. |
| **Boosted post** | A Facebook page post promoted with paid reach. A common ad format for small sellers. | Attributed in pulse. |
| **Festival seasons** | Eid-ul-Fitr and Eid-ul-Adha (lunar, so the dates move every year), Durga Puja, Pohela Boishakh (Bengali New Year, 14 April), Ramadan, plus online events such as 11.11. | stock event overlays; play festival templates. |
| **Off-season** | The months when a seasonal SKU (for example winter wear, November–February) is out of season. | stock seasonal months with **wrap-around**; off-season behaviour per product. |
| **e-CAB** | e-Commerce Association of Bangladesh, the industry body. | A GTM and partnership channel. |
| **Escrow (e-commerce)** | A Bangladesh Bank-backed arrangement, introduced after the 2021 e-commerce failures, in which a buyer's prepayment is released only after delivery *(verify current scope)*. | Optional advance-fee mode in H2. |

## 2. Logistics and addresses

| Term | Meaning | In Owletly |
|---|---|---|
| **Steadfast, Pathao Courier, RedX, Paperfly, Carrybee, eCourier** | The major e-commerce couriers. They offer merchant APIs for parcel booking and tracking, and they remit collected COD to merchants. | `courier` adapters: steadfast, pathao and redx first ([contract §8](../architecture/00-architecture-contract.md)). Courier-neutral by design. |
| **Consignment / parcel / tracking ID** | One shipment booked with a courier, identified by its tracking code. | `contracts.Orders.AttachTracking`; outcomes come back as delivered, refused or returned. |
| **COD remittance** | The courier's payout of collected cash to the merchant, minus delivery, COD and return charges. It typically arrives within a few days *(est.)*. | books matches remittances to orders (H1 auto-match). |
| **COD charge** | The courier's percentage fee on cash collected (often about 1%) *(est.)*. | Posted as a selling expense. |
| **Return charge** | The fee for bringing a refused parcel back, often a share of the delivery fee *(est.)*. | Part of the refusal loss in books and pulse. |
| **Courier ratio / success ratio** | A phone number's share of parcels delivered rather than returned, as reported by a courier. Plugins that scrape or wrap courier endpoints sell this as a "fraud check". | One of three evidence sources in SRS-2 (courier telemetry); never the whole score. |
| **Division, district (zila), upazila, thana, union, ward** | Bangladesh's administrative hierarchy: 8 divisions, 64 districts, and roughly 495 upazilas (sub-districts) *(est.)*. In cities, police **thanas** are the everyday address unit. Courier APIs use their own city, zone and area lists. | Address parser and quality score `q` (`address_parser: "bd-v1"`). Area lists map per courier. |
| **Hub / point / pickup** | The courier facility a merchant drops parcels at, or that collects from the merchant. | Pickup requests via `CreateParcel`. |
| **Inside Dhaka / outside Dhaka (ISD / OSD)** | Couriers' two main price and SLA zones *(est.)*. | Delivery-charge rules per merchant. |
| **Same-day / next-day dispatch** | The ops target of handing parcels to the courier the same day as confirmation. | Ops lead KPI (order → dispatch-ready ≤ 30 min within calling hours). |

## 3. Tax, legal and regulators

| Term | Meaning | In Owletly |
|---|---|---|
| **NBR** | National Board of Revenue, the tax authority (VAT, income tax, customs). | Source of VAT rules for the Bangladesh country pack. |
| **VAT & SD Act 2012 / Rules 2016** | The VAT and supplementary-duty law. The standard VAT rate is 15% ([PwC Tax Summaries](https://taxsummaries.pwc.com/bangladesh/corporate/other-taxes)). | books tax codes. |
| **BIN** | Business Identification Number: the VAT registration number issued by NBR. It must appear on tax invoices. | Captured on companies and B2B contacts (H1). |
| **e-TIN** | Electronic Taxpayer Identification Number (income tax). | Company profile field. |
| **Mushak forms** (মূসক) | The statutory VAT forms. **Mushak 6.3** is the tax invoice (seller BIN, buyer BIN for registered buyers, VAT per line) ([Rakib Hassan](https://rakibhassan.eu/mushak-6-3-vat-invoice-bangladesh/)). **Mushak 9.1** is the VAT return. Credit and debit notes have their own forms (6.7 and 6.8) *(verify)*. | 6.3 fields in H1; 9.1 return pack in H2. |
| **Tax regime** (`BD_VAT`, `AU_GST`, `UNCONFIGURED`) | A country's indirect-tax rules in Owletly: rate codes, registration statuses, rounding, invoice particulars, each with a source and `verified_by_adviser`. A workspace's regime is chosen by its **country alone**. | `internal/platform/taxpack`; [ADR-0022](../adr/0022-tax-per-market-country-locked.md). |
| **Country lock** | The rule that a workspace can only use its own country's tax codes (never another's, whatever its currency or billing rail), enforced in the API, the settings schema and the database (`BK006`). | 422 `tax_country_locked`; [runbook](../runbooks/tax.md). |
| **UNCONFIGURED** | The explicit regime of a country Owletly has no tax rules for: no tax is computed, documents are titled "Invoice", a warning is shown; no other country's regime is borrowed. A product-safety default, **not** a legal statement that no tax is due. | [ADR-0022](../adr/0022-tax-per-market-country-locked.md). |
| **`verified_by_adviser`** | The flag on every rate and rule: `false` until a named tax adviser or lawyer has reviewed it and the review is recorded in the research's *Counsel status*. Nothing in Owletly's tax configuration is `true` today. | [`kb/legal/`](../legal/README.md). |
| **GST, ABN, BAS** (Australia) | Goods and services tax (10 %), the Australian Business Number printed on a tax invoice, and the Business Activity Statement the registered business files. | Regime `AU_GST`; Lumetrix's invoices ([tax-per-market](../legal/tax-per-market.md) §4). |
| **Holder entity, settlement account** | A **settlement account** is where a payment lands (bKash, Nagad or Stripe merchant account); its **holder entity** is the legal entity of the Owletly team that holds it: patiHash (bKash, Nagad) or Lumetrix (Stripe). | Owletly's own revenue is reported per account and per holder, never netted across holders ([ADR-0022](../adr/0022-tax-per-market-country-locked.md) §7). |
| **Management view (not statutory)** | A converted total shown in a reporting currency over operator-entered FX rates; useful to the founders, not an accounting or tax figure. | The revenue report's total. |
| **SD (supplementary duty)** | An extra duty on specified goods, on top of VAT. | A tax-code slot in the BD chart of accounts. |
| **VDS** (VAT deducted at source) | VAT that certain buyers (any limited company, and businesses with turnover of Tk 10 crore or more) withhold and pay to NBR instead of paying it to the supplier, who gets a **Mushak-6.6** certificate *(research, not adviser-verified: [tax-per-market](../legal/tax-per-market.md) §3.3)*. | `billing`: an invoice to a declared withholding entity is paid when the net arrives; the VAT part is `vds_status pending` until the certificate is recorded and is never dunned ([ADR-0022](../adr/0022-tax-per-market-country-locked.md)). |
| **Turnover tax** | A simplified tax for businesses below the VAT registration threshold (the threshold changes with the annual Finance Act; *verify*). | A country-pack setting. Many ICP-1 merchants are in this regime. |
| **Trade licence** | The local-government licence to trade. | Shown on checkout pages where required (Digital Commerce Guidelines). |
| **DBID** | Digital Business Identity: a registration for online businesses, including social-media sellers, issued under the Ministry of Commerce *(verify issuing body and current status)*. | Optional company field, shown on checkout pages. |
| **Digital Commerce Operation Guidelines 2021** | Rules for online sellers, including social-media pages: advance limits, delivery windows and refund timelines ([The Daily Star](https://www.thedailystar.net/node/3171656); *verify the current text*). | shield's advance cap and **48-hour dispatch SLA timer**; refund workflow. |
| **PDPO / PDPA** | Personal Data Protection Ordinance 2025, amended February 2026 and reportedly adopted by Parliament as an Act in April 2026, with an 18-month transition (to about May 2027) *(confirm with counsel)* ([BD-SCL](https://bd-scl.com/insights/personal-data-protection-ordinance-2025-compliance.html); [Digital Policy Alert](https://digitalpolicyalert.org/event/38601-president-implemented-personal-data-protection-amendment-ordinance-2026-ordinance-no-23-of-2026)). | Consent, notice, data-subject rights, residency for restricted data ([PRD v2 §8.4](prd-v2.md)). |
| **Data fiduciary / processor** | PDPO roles: the party that decides why data is processed, and the party processing on its behalf. | Owletly is a processor for merchant data and a fiduciary for the shield network ledger. |
| **Cyber Security Ordinance 2025** | Replaced the Cyber Security Act 2023, which had replaced the Digital Security Act 2018 ([Prothom Alo](https://en.prothomalo.com/bangladesh/government/5gj5obvmuw)). | Security baseline and lawful-request runbook. |
| **Bangladesh Bank** | The central bank; regulates MFS and payment systems. | Wallet terms; never hold customer funds. |
| **BTRC** | Bangladesh Telecommunication Regulatory Commission. | Rules for automated calls, through the telephony partner. |
| **DNCRP** | Directorate of National Consumer Rights Protection, which handles consumer complaints, including against online sellers. | Why the refund and SLA timers matter. |
| **DPDT** | Department of Patents, Designs and Trademarks. | Trademark clearance for "owletly" and the five product names ([brand guidelines §12](../brand/brand-guidelines.md)). |

## 4. Meta and messaging

| Term | Meaning | In Owletly |
|---|---|---|
| **Page** | A Facebook business page. Messenger conversations and comments belong to a page. | A tenant connects one or more pages. |
| **PSID** | Page-Scoped ID: the identifier of a person *for one page* on Messenger. The same person has a different PSID on another page. | A crm **channel identity** (`UpsertByChannelIdentity`). |
| **IGSID** | Instagram-scoped ID for a person messaging an Instagram professional account. | A channel identity. |
| **`wa_id`** | A WhatsApp user's ID (derived from their phone number). | A channel identity, also normalised to an E.164 phone. |
| **WABA** | WhatsApp Business Account: the container for a business's WhatsApp numbers and templates. | Configured per tenant. |
| **WhatsApp Cloud API** | Meta's official, Meta-hosted WhatsApp Business Platform API. | The only WhatsApp path. QR-linking or unofficial clients are banned ([ADR-0013](../adr/0013-official-meta-cloud-apis-only.md)). |
| **24-hour window** | Businesses may send free-form messages only within 24 hours of the customer's last message. Outside it, Messenger requires approved tags or marketing messages, and WhatsApp requires a paid **template**. | closer enforces it; broadcasts go only through compliant channels. |
| **Message template** | A pre-approved WhatsApp message (categories: marketing, utility, authentication), charged per message. | Used for order updates and re-engagement, with the cost shown in pulse. |
| **Private reply** | A one-to-one message sent to someone who commented on a page post or live video. Limited to **one message per comment, within 7 days**; on Instagram Live, only during the broadcast ([Meta](https://developers.facebook.com/docs/messenger-platform/discovery/private-replies)). | live sends exactly one checkout link per comment. |
| **Live comments webhook** | Webhook events for comments on live videos. | live's input; WebSockets are only for our own console. |
| **CTWA / CTM** | Click-to-WhatsApp and Click-to-Messenger ads, which open a chat instead of a website. The first message carries **referral** data (ad and campaign IDs). | Attribution root in pulse; entry point in closer (H1). |
| **Conversions API (CAPI)** | A server-to-server API for sending business events to Meta for ad optimisation. | Built in v0.6 (closer, simulator; live gate F-2): Purchase, InitiateCheckout and LeadSubmitted for orders and chats that came from Meta, hashed customer data, `event_id` dedup. H2: send **delivered** (not merely placed) orders so Meta optimises toward real buyers. |
| **Business verification / app review** | Meta's checks on a business and on each permission an app requests. They take time and are repeated for new permissions. | An H1 external dependency ([roadmap §3.4](roadmap.md)). |
| **`X-Hub-Signature-256`** | The HMAC-SHA256 signature header on Meta webhooks. | Verified in constant time before any processing. |
| **Meta one-click connect** | Connecting a shop's Facebook Pages, Instagram accounts and WhatsApp numbers by signing in with Meta (Facebook Login for Business; **WhatsApp Embedded Signup** v4, with Owletly as a **Tech Provider**) instead of pasting tokens. | closer, shown in *Apps & channels* (`/apps/meta`); tokens sealed by the vault ([meta.md](../architecture/integrations/meta.md)). |
| **Data deletion callback** | The URL Meta calls when a person asks an app to delete their data; the app answers with a confirmation code and a status page. | closer `/public/v1/closer/meta/data-deletion`; disconnects that person's Meta catalog connections at once and flags them for an operator's privacy review (P2i). |
| **Graph API / Marketing API version** | Meta versions its APIs; a Graph API version lives about two years, a Marketing API version (Conversions API, catalogs, ads insights) about 12-13 months. | One pin (v26.0) serves both; move it yearly ([meta.md §2](../architecture/integrations/meta.md)). |
| **Handover / human handoff** | Passing a conversation from automation to a human agent. | closer's `human_handoff` intent and handoff queue. |
| **General-purpose chatbot ban** | Since 2026-01-15, WhatsApp Business terms bar general-purpose AI assistants. Business-specific assistants (sales, support, order tracking) remain allowed ([TechCrunch](https://techcrunch.com/2025/10/18/whatssapp-changes-its-terms-to-bar-general-purpose-chatbots-from-its-platform/)). | closer is business-specific, on a closed intent set. |

## 5. Owletly products and platform

| Term | Meaning |
|---|---|
| **Owletly** | The AI-native business operating system and its parent brand (owletly.com): an ERP and CRM hybrid for business owners in conversation-driven, COD-heavy commerce. Written **Owletly** in text, also at the start of a sentence (founders' answer B-01, D-1081); the logo is the lower-case wordmark, whose "o" is an owl face ([brand guidelines §3.2](../brand/brand-guidelines.md); whether the wordmark follows is CF-16). Formerly code-named **Sola** ("Project SOLA" and "Project X Mark 2" are retired names); the rename is [ADR-0023](../adr/0023-rebrand-to-owletly.md). |
| **Product family** | **owlERP** (business, stock and accounts: `books`, `stock`, `shield`, `pulse`) · **owlKEEPER** (AI sales agent: `crm`, `sales`, `closer`, `checkout`, `play`) · **owlLIVE** (`live`) · **owlEDU** (`edu`) · **owlXR** (`try`), under the **Owletly** parent (`identity`, `ops`, `payments`, `billing`). Colours and modules are in [contract §1](../architecture/00-architecture-contract.md) and the [brand guidelines §3](../brand/brand-guidelines.md). |
| **owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR** | The five products. Written `owl` + SUFFIX in capitals; the logo shows "owl" in ink and the suffix in the product colour (green `#228041`, owl teal `#239588`, blue `#2450D3`, sky `#1D85C4`, indigo `#5048E0`). Inside a product, features keep plain names (Books, Stock, Order risk, Profit, Inbox, Games). |
| **owlEDU / academy** | The merchant academy: short lessons and quizzes in Bangla and English, tips on the screens where people work, progress per person; content is global and authored by the Owletly team in ops ([`modules/edu.md`](../architecture/modules/edu.md), D-663). |
| **Owl mascot / owl states** | The owl face is the "o" of the wordmark and the only character; its moods (idle blink, look around, thinking, happy hop, sleepy but awake, wink, shy) are the product's loading, empty and success states ([motion](../brand/motion.md)). Never shown on shopper pages. |
| **Powered by Owletly** | The small optional footer line on shopper pages. A checkout setting (`show_powered_by`, default on) that the business owner can turn off; with it off, no Owletly branding reaches the shopper (D-587). |
| **Former code name** | The product was built under a code name until the rebrand of 2026-12-03 ([ADR-0023](../adr/0023-rebrand-to-owletly.md)). On 2026-12-04 every internal identifier was renamed too ([ADR-0024](../adr/0024-full-rename-to-owletly.md), D-738). Only dated records (decision log, logbook, older changelog entries, PRD v1 mirror) and the archived identity in `brand/legacy-sola/` keep it. |
| **Genesis v0.1** | The first build: the platform, all records and the order spine, plus every product's foundations, on simulators ([roadmap §2](roadmap.md)). |
| **Horizon (H1, H2, H3)** | Roadmap stages gated by exit criteria: H1 launch in Bangladesh, H2 suite and second market, H3 platform. |
| **Future suite** | Procure, POS, Desk, People, Make, Projects, Flow and Studio, each with an entry criterion ([PRD v2 §7](prd-v2.md)); names and product homes are decided when each enters build. |
| **Tenant / company** | A tenant is one customer account (the isolation boundary). A tenant can hold several companies (legal entities with their own books). |
| **Module** | A self-contained unit of `owletly-core` with its own Postgres schema, manifest, migrations, ports and events ([contract §4](../architecture/00-architecture-contract.md)). |
| **Manifest** | A module's declaration of permissions, settings, flags, actions, events, integrations and metrics. Owletly ops renders its controls from it. |
| **Port** | A cross-module interface in `internal/contracts` (for example `Catalog`, `Ledger`, `Risk`). Modules never import each other directly. |
| **RLS (row-level security)** | The Postgres feature that enforces `tenant_id` isolation on every tenant table, forced even for table owners ([ADR-0003](../adr/0003-postgres-schema-per-module-forced-rls.md)). |
| **Outbox / inbox** | The outbox writes events in the same transaction as the business change; a relay ships them to NATS. The inbox records which events a consumer has processed, making consumers idempotent ([ADR-0005](../adr/0005-transactional-outbox-nats-jetstream.md)). |
| **Job queue** | Background work in Postgres using `SKIP LOCKED` ([ADR-0006](../adr/0006-postgres-skip-locked-job-queue.md)). |
| **Simulator** | A deterministic stand-in for an external provider (courier, wallet, telephony, channel, ads, payment, commerce), the default in dev and test. `OWLETLY_INTEGRATIONS_MODE` selects simulator or live ([ADR-0012](../adr/0012-integration-ports-and-simulators.md)). |
| **Country pack** | Localisation as configuration: currency, tax, chart of accounts, couriers, wallets, language, residency and regulatory timers ([ADR-0019](../adr/0019-country-packs.md)). Built slice (2026-12-02): `BD` and `INTL` with currency, time zone, locale, checkout methods, payment providers and the billing rail. |
| **Owletly ops / control plane** | The operator console: modules, settings, flags, actions, kill switches, tenants, jobs, outbox, events, audit, incidents and the KB ([ADR-0014](../adr/0014-manifest-driven-ops-control-plane.md)). |
| **Kill switch** | An ops control that stops one module immediately (API returns `503 module_killed`) without a deploy. |
| **Feature flag / setting / action** | Runtime controls declared in manifests. A flag turns behaviour on or off, a setting tunes a value (JSON-Schema validated), and an action runs an operation (dangerous ones need confirmation). All are audited. |
| **Minor units (`_minor`)** | Money as an integer count of the smallest unit (paisa) plus an ISO currency. API fields end in `_minor` ([ADR-0007](../adr/0007-money-integer-minor-units.md)). |
| **Immutable ledger** | Posted journal entries are never edited or deleted; corrections are reversing entries ([ADR-0008](../adr/0008-immutable-double-entry-ledger.md)). |
| **Order lifecycle** | `draft → pending_verification → (voice_confirming \| advance_required) → ready_for_dispatch → dispatched → delivered \| refused \| returned`, plus `cancelled` before dispatch ([contract §7](../architecture/00-architecture-contract.md)). |
| **Reservation / hold (TTL)** | A time-limited stock lock for a checkout or a live comment. It is released automatically if unpaid. |
| **Comment code** | A short product code that live viewers type to buy (for example `L-23 1 pc`). |
| **Signed link** | A public checkout or private-reply URL carrying a signed, expiring token and no personal data (`OWLETLY_LINK_SECRET`). |
| **owletly-brain** | The Python AI service behind owlKEEPER (renamed from the code name with every internal identifier, ADR-0024): understand, reply, embed, voice script, with an offline rule-based fallback ([ADR-0011](../adr/0011-owletly-brain-ai-service.md)). |
| **Closed intent set** | The fixed list of intents the AI agent recognises (greeting, product_inquiry, price_inquiry … human_handoff, unknown). Anything else is handed off. |
| **Facts guardrail** | The rule that the AI never states a price, stock level or discount that was not supplied in `facts` by stock, sales or play. |
| **AI containment** | The share of conversations resolved without a human. |
| **KB (knowledge base)** | `kb/`: ADRs, architecture, product, logbook and runbooks, versioned with the code and updated in the same change ([ADR-0020](../adr/0020-knowledge-base-as-code.md)). |

### 5.1 Owletly connect (Apps & channels, [ADR-0025](../adr/0025-owletly-connect-commerce-platforms.md))

| Term | Meaning |
|---|---|
| **Owletly connect / Apps & channels** | The `connect` module: one cockpit over every store, marketplace and catalog a business sells on (Shopify, WooCommerce, Daraz, Amazon, Whop, the Meta catalog, Google Merchant Center) and AliExpress sourcing, through official APIs only ([`modules/connect.md`](../architecture/modules/connect.md)). |
| **Connection** | One workspace's link to one platform account (a shop, seller account or catalog): sealed credentials, settings, health. States `active`, `paused` (by the owner), `error` (reconnect needed, or too many failures in a row) and `disconnected`; an ops kill switch per connection, and the platform flag, stop sync without changing the state. |
| **Channel / platform** | Where the business also sells. Orders from them enter sales with channel `marketplace` and a `source.marketplace` record (platform, connection, external order id). |
| **Commerce simulator** | One deterministic stand-in that plays every platform (catalog, orders, payouts, signed webhooks, a TEST consent page), the default in dev and test. |
| **Live gate (F-1 to F-6)** | What each platform needs before Owletly may call it for real (developer account, app review or approval, billing model); the founders' questions F-1 to F-6. Until then the platform flag `connect.<platform>.enabled` stays off in live mode. |
| **Listing link** | The link between a channel listing (or variant) and an Owletly product, with its own buffer, maximum quantity, pause (and reason), last pushed quantity and channel-held flag. Status `linked`, `proposed` (a title match the owner confirms), `unmatched` or `ignored`. Matched automatically by SKU, then barcode; when the channel leads the catalog, a missing product can be created from the listing; otherwise a title match is only proposed. The owner can link by hand, and publishing a product from Owletly links it too. |
| **Buffer / `max_qty`** | Stock held back from a channel (pushed quantity = available − buffer, capped by `max_qty`). |
| **Oversell guard** | When a channel sells stock Owletly no longer has, every listing of that product is paused on every channel and the owner is alerted (`auto_pause_on_oversell`). |
| **Channel-held listing** | A listing whose stock the channel keeps (Amazon FBA, Daraz FBD): never pushed; the channel's count is the truth. |
| **Channel-fulfilled order** | An order the channel ships and delivers itself (Daraz delivery, FBA): the merchant packs it and marks it ready to ship; Owletly never books a courier for it and the merchant cannot dispatch it, add tracking or mark it delivered. |
| **Ready to ship (RTS)** | Telling the channel a channel-fulfilled order is packed (Daraz: pack, then RTS); the channel allocates the carrier and tracking. |
| **`platform_collected`** | The flag on a channel order (and on the sales order's `source.marketplace`) saying the buyer paid the channel or the merchant's own online gateway, not the merchant's courier: Shopify Payments, every Daraz order (Daraz's own cash on delivery included), Amazon, Whop, and WooCommerce orders paid online. Nothing is then due from the buyer and no courier collects COD; channel payouts reach books through the connection's clearing account. Shopify and WooCommerce cash-on-delivery orders are not platform-collected. Owletly records the money and never holds it (D-587). |
| **Channel clearing account (`1158.<id>`)** | A books asset account per connection that holds what a channel owes the business until its payout lands in the bank. The clearing view ages it. |
| **Payout / settlement** | The channel's transfer to the business: gross sales minus fees, shipping, refunds and adjustments. Booked in books only when final (paid). |
| **Channel reduction** | A channel lowering an order after import: a partial refund or a cancelled line. Applied per order (payment refunded out of clearing; order lowered before dispatch, invoice credited after). |
| **Marketplace-facilitator tax** | Sales tax the marketplace itself collects and remits as deemed supplier (Amazon US, UK, EU): kept out of the merchant's revenue and tax. |
| **History policy** | On connecting, open orders placed up to 30 days earlier are imported; orders already closed are not. |
| **Reconnect in place** | Renewing a connection's credentials with the same platform account: id, links, orders and settings stay. Signing in to the same account after a disconnect revives the old connection. |
| **Consent binding** | Connect's protection against consent phishing: a platform sign-in (or reconnect) completes at once only in the browser that started it, which carries a short-lived cookie; otherwise the grant is kept sealed and the signed-in person who started it must confirm it in the same workspace. A consent link sent to another shop owner therefore cannot connect their shop to the sender's workspace. WooCommerce keys, posted server to server, always wait for that confirmation ([security.md §3.7](../architecture/security.md)). |
| **Compliance webhooks** | Shopify's mandatory privacy topics (`customers/data_request`, `customers/redact`, `shop/redact`): recorded as privacy requests and acted on, also after a disconnect. |
| **Landing link** | A stable per-product URL published to the Meta catalog and Google; each visit issues that shopper's own checkout link. |
| **Sourcing order** | A dropship order Owletly places with a supplier (AliExpress) for an Owletly order after the owner confirms it; the owner pays the supplier, never Owletly. |
| **Vault** | `platform/vault`: AES-256-GCM sealing of every third-party token and secret (`OWLETLY_VAULT_KEY`, key ids for rotation, `connect.rewrap_secrets`). |
| **Open platform** | Owletly's own API for the owner's tools: **scoped API keys** (`read`, `write`, `webhooks:manage`, `mcp:read`, `mcp:write`), signed **outbound webhooks**, and the **MCP server** at `/mcp` that lets the owner's AI assistant (Claude, ChatGPT and others) look up and act on the shop ([open-platform.md](../architecture/open-platform.md)). |
| **Scoped API key** | An API key narrowed to where it may be used, on top of what its roles allow: `read` (the REST read permissions), `write` (every REST permission of its roles, including `read`, except managing outbound webhooks), `webhooks:manage` (the outbound webhook endpoints API), `mcp:read` and `mcp:write` (the MCP server's read and write tools; `mcp:write` includes `mcp:read`). A key created without scopes gets `read` and `write`. A scoped key never carries the owner's full access, and a key cannot create a key with a scope it does not have (`identity`, `scopes.go`). |
| **MCP server (`/mcp`)** | Owletly's Model Context Protocol endpoint (Streamable HTTP, stateless, POST only), reached with a scoped API key: 14 tools, 9 that read (sales summary, orders, products with live stock and price, low stock, conversations awaiting a reply, connections, payouts, where a product is listed) and 5 that act (adjust stock, create a manual order, reply in a conversation, publish a product, pause or resume a listing), each under the same module rules as the console. No OAuth yet, so assistants that need it (Claude.ai web connectors) need a bridge. |
| **AI listing writer** | Drafts a product's title, bullets and description for each channel within its limits, in English and Bangla, from facts only; the owner reviews before publishing. |

## 6. Risk, shield and analytics

| Term | Meaning |
|---|---|
| **SRS-2 (Shield Risk Score v2)** | Owletly's COD risk model: a Bayesian, Beta-smoothed refusal probability plus capped, reason-coded adjustments and hard rules ([fraud-scoring.md](../architecture/fraud-scoring.md), [ADR-0009](../adr/0009-shield-risk-score-v2.md)). |
| **Base rate (μ₀)** | The assumed refusal rate for a customer with no history. Default 0.18, an estimate that calibration revisits monthly. |
| **Prior strength (k)** | How many "virtual observations" the base rate is worth (default 6). Real outcomes outweigh it as they accumulate. |
| **Posterior probability (`probability`)** | The estimated chance that this customer refuses, after combining the prior with evidence. |
| **Confidence** | How much evidence stands behind the estimate: `(D + R) / (D + R + k)`, from 0 (no history) toward 1. |
| **Score** | The 0–100 number the merchant sees: `100 × probability` plus adjustments, clamped. |
| **Decision band** | `auto_approve` (score below 30), `voice_confirm` (30 to 69) or `advance_fee` (70 and above). The thresholds are tenant settings. |
| **Reason code** | A named, pointed explanation on every assessment: `BLACKLISTED`, `VELOCITY`, `HIGH_VALUE_NEW`, `POOR_ADDRESS`, `LOYAL_CUSTOMER`, `NEW_CUSTOMER`, `TELEMETRY_DEGRADED`, `PREPAID`. |
| **Hard rule** | A rule that overrides the score: prepaid → auto-approve; two or more verified blacklist reports → advance fee. |
| **New-customer policy** | A tenant setting (`auto`, `voice` or `advance`) that sets the *minimum* treatment for customers with no history. It never lowers a risk-driven decision. |
| **Velocity** | How many orders the same phone placed across the network in the last 24 hours (excluding the current one). |
| **Network ledger** | The cross-merchant, consented record of delivery outcomes keyed by `phone_hmac`. Its signals are released only above the k-threshold. |
| **`phone_hmac` / pepper** | `HMAC-SHA256(pepper, E.164 phone)`. The pepper is a server-side secret (`OWLETLY_PII_PEPPER`), so the pseudonym cannot be brute-forced the way a salted SHA-256 can ([ADR-0010](../adr/0010-phone-pseudonymisation-hmac.md)). |
| **E.164** | The international phone format; Bangladeshi mobiles normalise to `+8801XXXXXXXXX`. |
| **k-threshold / min-merchants** | Network evidence counts only when at least `min_merchants` (default 2) *other* merchants contributed it, so no single merchant's data can be singled out. |
| **Give-to-get** | Merchants receive network signals only if they contribute their own outcomes, with consent. |
| **Voice confirmation** | An automated, disclosed Bengali call that confirms the order and address, within calling hours (default 09:00–21:00 Asia/Dhaka) and a retry limit. |
| **`voice_exhausted_action`** | What happens when the call fails after all attempts: escalate to advance fee (default), manual review, or cancel (only if the merchant chooses it). |
| **Dispatch SLA timer** | A 48-hour clock on every advance-paid order. If the order is not dispatched in time, an auto-refund workflow starts. |
| **Override** | A merchant's manual change to a shield decision. It is audited, with a reason. |
| **Contest** | A shopper's challenge to a network flag, raised through the merchant, logged and reviewed. |
| **Calibration / Brier score** | Checking that predicted probabilities match observed refusal rates. Brier score = mean of (p − outcome)²; lower is better. |
| **SRS-3** | The planned machine-learning successor, adopted only if it beats SRS-2 on held-out data after ≥ 50,000 labelled outcomes. |
| **DGMV (Delivered GMV)** | Owletly's North Star: the value of orders delivered and collected, net of refusals and returns ([PRD v2 §9](prd-v2.md)). |
| **Net realised profit** | Delivered revenue − COGS − ad spend − courier fees (both legs) − refusal and return losses − wallet fees, read from the ledger. |
| **Delivered ROAS** | Delivered, collected revenue per unit of ad spend. Unlike platform ROAS, which counts placed orders. |
| **Holdout** | A randomly withheld group used to measure the true lift of a feature (for example play vouchers or shield). |
