# Owletly pricing v2: action tokens and product plans (approved)

> **Status: Approved by the founders on 2026-12-11** (Q-T1 to Q-T7, decision log D-1130 to D-1136; §8) **and fixed by them on
> 2026-12-12** (the Zatiq anchor, the SMS price, the per-conversation wording, auto-replies against AI chats; §8.1). Owner:
> billing (engineering) for the catalogue, Founders for the decision · Version 2.2, 2026-12-12 (v2.1 of 2026-12-11 was the
> approval; v2 the proposal of the same day; v1 of 2026-12-07, the per-module price list, is replaced; §9); updated
> 2026-12-25 with the autopilot's terms (D-1681, §8.2; no price changed) ·
> Drives: D-1121 (premium, not far above comparable apps; its Zatiq anchor corrected on 2026-12-12, §1.1), D-1124 (action tokens), D-1123 (Nagad only for Owletly's own
> billing), B-10 / D-1084, NEW-7 / D-1104, P2-05 / D-1058, P2-14 / D-1059, P2-09 / D-1060, Q-7 / D-1086, P1-03 / D-1049 ·
> Design: [ADR-0027 action tokens](../adr/0027-action-tokens.md) (Accepted) ·
> Machine-readable catalogue: [`pricing-v2.json`](pricing-v2.json) (what the billing code loads; `status: "approved"`) ·
> Module doc: [billing.md §3.11](../architecture/modules/billing.md).

**In one paragraph.** Every product has the same four steps: **Free start** (Tk 0, a one-time welcome grant),
**Pay as you go** (no monthly fee, pay per action from prepaid **action tokens**), and one or two **monthly plans**
with tokens, seats and features included. Tokens are one balance for the whole workspace; 10 tokens = Tk 1 at the
smallest pack. The agent's replies are charged per **customer conversation**. An **AI chat** (an AI model wrote a reply)
costs 15 tokens: **৳1.5 per customer conversation (one customer, up to 24 hours or 20 replies).** An **auto-reply** (rules and
templates only, no AI model) costs 3 tokens (Tk 0.30). A conversation is charged at the highest type used in it, never both.
An answered confirmation call costs 30 tokens (Tk 3), an SMS 8 (Tk 0.80). **owlKEEPER (৳1,290) is about 2.5x Zatiq's store
builder. We do not compete as a store builder: we sell an AI sales agent + COD fraud protection. Nearest like-for-like:
AiPraktor (pay-as-you-go, about ৳1–2 per customer).** Against single Bangladeshi chat-bots and fraud checkers owlKEEPER sits
a bit above one tool and below the pair a merchant otherwise buys; abroad (USD, AUD) prices sit at the entry price of the
foreign tools merchants compare (Gorgias, Tidio, Zoho, Shopify apps) while giving far more AI for it (D-1135, §1.5). Unused plan tokens roll over once; packs last a
year; an untouched pack is refundable within 3 business days. Taking orders never stops: when tokens run out, the AI hands
over to people. The founders approved the prices on 2026-12-11; nothing is charged in the alpha, nor to the pilot until
charging is switched on.

## 1. What the market charges (researched 2026-12-11)

Figures as the vendors' pages showed them on **2026-12-11**, monthly, in the currency shown (Zatiq re-checked by the founders
on 11 Dec 2026, AiPraktor added by them on 2026-12-12). Sources are in §11.

### 1.1 Bangladeshi store builders, shop suites and POS

| Product | What it is | Price shown | What it includes |
|---|---|---|---|
| **Zatiq** | store builder | **Zatiq Easy ৳500/month (list ৳700, discounted), per zatiqeasy.com/pricing, checked 11 Dec 2026** | a store builder; no AI sales agent, chat-bot, fraud check or SMS listed |
| Storely | store + POS | Starter Tk 999 · Growth Tk 1,999 · Pro Tk 3,999 · Scale Tk 7,999 | 300 / 1,000 / 3,000 / 10,000 orders (Tk 4-1 per extra order), fraud checker, POS from Growth, 3-25 team members |
| SeloraX | store, POS, books, fraud, AI | Starter Tk 2,999 · Growth Tk 4,999 · Scale Tk 9,999 | 1,500 / 3,000 / 10,000 orders, 200 / 750 / 2,500 AI credits, 3 / 7 / 15 users; AI voice-call minutes "from Tk 0.90/min" extra |
| HisabPlus | cloud POS and books | Tk 10,000-20,000 a **year** (≈ Tk 833-1,667 a month) | 5 to unlimited users, branches from Tier 2 |
| bdstall POS listings | POS / inventory | from Tk 500-1,000 a month; desktop licences Tk 15,000-50,000 | commodity tools |

**Zatiq is not the like-for-like comparable (founders, 2026-12-12).** owlKEEPER (৳1,290) is about 2.5x Zatiq's store builder.
We do not compete as a store builder: we sell an AI sales agent + COD fraud protection. Nearest like-for-like: AiPraktor
(pay-as-you-go, about ৳1–2 per customer). (The earlier reading of Zatiq's page and the "a bit above Zatiq" comparisons
built on it are withdrawn.)

### 1.2 Bangladeshi Messenger and WhatsApp AI chat-bots

Most charge **per AI reply or per credit**; Owletly charges per customer conversation (§2):

| Product | Price shown | Included | Their list price per AI reply |
|---|---|---|---|
| **AiPraktor** (nearest like-for-like, founders 2026-12-12) | pay as you go | an AI sales agent | about ৳1–2 per customer (not per reply) |
| Reply.BD | Solo Tk 999 · Growth Tk 1,999 · Premium Tk 4,999 | 3,000 · 8,000 · 25,000 AI replies | Tk 0.33 · 0.25 · 0.20 |
| SSFlows | Free (300) · Starter Tk 999 · Growth Tk 1,999 | 2,000 · 4,000 messages, Messenger + WhatsApp | Tk 0.50 |
| OmniConva | Hobby Tk 199 (list 399) · Starter Tk 999 (list 1,999) · Business Tk 2,499 (list 4,999) | 600 · 4,000 · 12,000 AI credits; free 100 credits once | Tk 0.14-0.33 per credit |
| ChattyFly | Basic Tk 2,900 (first month Tk 1,450) · Pro Tk 9,000 · Ultra Tk 27,000 | 30,000 · 100,000 · 300,000 credits; an AI reply is 2 credits; top-up Tk 1 = 10 credits | ≈ Tk 0.19; top-up Tk 0.20 |
| fCommerceOS (YouthFire IT) | Lite Tk 9,000 · Standard Tk 30,000 · Pro Tk 54,000 | managed AI inbox, courier, payment links | agency-style |

A shop conversation needs about 6 AI replies (the [AI runbook](../runbooks/ai-models.md) §5 assumption), so these tools
cost **Tk 1.20-3.00 per conversation**, and AiPraktor about ৳1–2 per customer. ChattyFly's "Tk 1 = 10 credits" shows
Bangladeshi merchants already understand a credit unit.

### 1.3 Courier fraud checks (Bangladesh)

| Product | Price shown |
|---|---|
| ClickCheck | Tk 490 (300 parcels, basic fraud check) · Tk 790 (1,000 parcels, full fraud shield) · Tk 990 (unlimited) · Tk 1,990 agency |
| Mr Fraud Checker | about Tk 500 a month for 1,000 checks a day |
| SmartPOS FraudAPI, FraudBD, fraudchecker.link, Pixahunt | free courier-ratio lookups |

A **basic** check is free in this market, which supports the founders' "basic fraud check free". Many free checkers read
courier merchant panels; Owletly uses courier history only under written terms and consent (Q-9 / D-1041, CF-07), so
at launch the basic check uses the merchant's own history and the order's own signals.

### 1.4 What Owletly pays per action (its marginal cost)

| Input | Cost | Source / note |
|---|---|---|
| WhatsApp, Bangladesh, per delivered message (from 2026-10-01) | marketing **US$0.0732** (≈ Tk 8.93) · utility **US$0.0037** (≈ Tk 0.45) · authentication US$0.0037 · service US$0.0037, and replies inside the free window are free | Meta's rate card as copied by Invent |
| SMS, Bangladesh, via a licensed aggregator | non-masking **Tk 0.31-0.40**, masking **Tk 0.55-0.64** per SMS (sms.bd); BTRC's operator floor Tk 0.19, aggregators resell at Tk 0.30-0.34 | VAT treatment not stated on the page; so an SMS costs Owletly **Tk 0.31-0.64**, and 5 tokens (Tk 0.50) could lose money: the SMS is 8 tokens (Tk 0.80) since 2026-12-12 |
| Voice to Bangladeshi mobiles | IPTSP to mobile **Tk 0.40-0.65 a minute**; BTRC ceiling **Tk 2**; mobile floor Tk 0.45 since 2018 (Financial Express, 2026-04-06) | no trunk quote yet (CF-11); an answered confirmation call ≈ 1-1.5 min ≈ **Tk 0.65-1.00** |
| Auto-reply (rules and templates) | **≈ Tk 0**: no AI model runs, a few milliseconds of the server | the same server |
| AI chat, self-hosted model on the VPS | **≈ Tk 0** per chat; the server is a fixed cost (OVHcloud VPS-4 ≈ S$30 a month ex GST, [deploy runbook](../runbooks/deploy.md) §1.1, checked 2026-12-07) | the model is chosen by the scorecard (D-1125) |
| AI chat, cheap API fallback | Gemini 2.5 Flash-Lite paid ≈ US$0.73 per 1,000 chats (≈ **Tk 0.09 a chat**); OpenRouter Qwen3.5-9B (no training) ≈ US$0.52 | [AI runbook](../runbooks/ai-models.md) §5 (verified 2026-12-07); budget APIs on 2026-12-11 list US$0.02-0.30 per 1M input tokens |
| Full Shield check, live session, stock sync | compute on our own server: ≈ Tk 0 | |
| Storage | small; covered by fair-use limits, not metered | estimate, not researched |
| Exchange rate used | **Tk 122 per US$** | Bangladesh Bank, end of December 2025 (Tk 122.33); the December 2026 rate was not verified |

### 1.5 International (for USD and AUD prices; researched 2026-12-11 for D-1135)

The founders asked for USD and AUD prices **closer to the foreign tools** a shop abroad compares (Q-T6, D-1135), instead of the
modest proposal. Figures as the pages showed them on **2026-12-11** (the fetcher saw some Shopify listings and Zoho in AUD;
amounts are quoted as shown):

| Tool (what Owletly replaces) | Price shown | Notes |
|---|---|---|
| **Gorgias** (helpdesk + AI agent, Shopify) | Starter **US$10** (50 tickets) · Basic **US$60** (300) · Pro **US$360** (2,000) · Advanced US$900 (5,000), monthly | AI agent **US$0.90** (annual) / **US$1.00** (monthly) per automated interaction; extra ticket US$0.36-0.40 |
| **Tidio** (chat + Lyro AI) | Starter **US$33** (50 AI + human conversations) · Growth **from US$63** (100, up to 1,000) · Plus from US$300 | per-resolution billing only by agreement |
| **Intercom** (inbox + Fin AI) | Essential **US$29 a seat** monthly (US$19 annual) · Advanced US$85 · Expert US$132 a seat (annual) | Fin AI agent **US$0.99 per outcome** |
| **Zoho Inventory** (orders, stock, warehouses) | Standard **A$43** (500 orders, 2 users) · Professional **A$120** (3,000) · Premium A$197 · Enterprise A$384 a month, billed yearly | extra user A$12 a month |
| **LitCommerce** (multichannel listing and sync) | Standard **US$29** a month (3 channels, 1,000 listings) up to US$339 (15 channels) | 20 % off yearly |
| **Shopify Inbox** | free | an AI sales associate on the storefront |
| **COD Guard** (Shopify COD OTP and risk) | Free · Growth **A$9.08** · Scale **A$24.23** a month, plus per message | SMS / WhatsApp OTP, blocklists |
| **SoldLive** (Facebook / Instagram live selling) | Basic **≈ US$35** (35 live orders) · Cart Holds ≈ US$75 · Overlays ≈ US$150 · TikTok and SMS ≈ US$300 a month | comment-to-buy |
| **SwiftXR** (3D / AR viewer) | Free · Starter **A$37.88** · Pro A$98.49 · Business A$303.04 a month | views beyond the plan charged |
| **Shopify POS Pro** | **A$129** a month per location (billed yearly) | |
| **Meta WhatsApp** rate card from 2026-10-01 | US: marketing **US$0.025**, utility US$0.0034 · Australia: marketing **A$0.1095**, utility A$0.0148 · Germany: marketing €0.1131, utility €0.0456 | per delivered template message |

**How the USD and AUD prices were set (BDT unchanged).**

1. **One token price per market**: US$6 and A$9 per 1,000 at the smallest pack (was US$3 / A$4.50), with the BDT volume steps
   (−5 % … −20 %) for bigger packs. An AI chat (15 tokens) is **US$0.09 / A$0.135**: twice the proposal, still a tenth of
   Gorgias' or Intercom's US$0.90-0.99 per AI interaction (an AI chat is one customer conversation: one customer, up to 24
   hours or 20 replies). An auto-reply (3 tokens) is US$0.018 / A$0.027.
2. **Plans at the foreign tools' entry prices**: Keeper **US$69 / A$105** (Gorgias Basic US$60 or Tidio Growth US$63 buy 100-300
   conversations, Keeper 1,000 AI chats); Keeper Pro **US$169 / A$259**; ERP **US$39 / A$59** (Zoho Inventory Standard A$43);
   ERP Pro **US$99 / A$149** (Zoho Professional A$120); Connect **US$39 / A$59** (LitCommerce US$29 for 3 channels); Connect Pro
   **US$99 / A$149**; Live **US$39 / A$59** (SoldLive ≈ US$35); XR **US$29 / A$45** (SwiftXR Starter A$37.88); POS outlet
   **US$39 / A$59** (Shopify POS Pro A$129). A plan's token stays cheaper than the biggest pack's (Keeper US$4.18 and Keeper Pro
   US$3.31 per 1,000 against US$4.80).
3. **Channel actions at cost + margin per market**: SMS and WhatsApp keep their own per-country token costs so they never jump
   with the token price (SMS still A$0.09 / US$0.12 a message; WhatsApp at Meta's rate + 25 %, rounded up, in each market's token;
   countries other than Bangladesh, Australia and the US use a default derived from one of Meta's dearest rates, Germany's, at an
   assumed €1 = US$1.20).
4. Extra seats stay **US$4 / A$6** (founders' D-1134) and the pilot gets 50 % off the plan fee for 6 months (D-1136).

## 2. The model in brief (full design: [ADR-0027](../adr/0027-action-tokens.md))

* **Products and tiers.** owlKEEPER, owlERP, Owletly connect, owlLIVE, owlXR, owlEDU (free) and owlERP POS each
  have Free start, Pay as you go (where the product has a metered action) and plans. Each tier switches on catalogue
  modules (entitlements), so **modules say what you may use and tokens pay for what you do** (NEW-7: every new suite is
  a product with its own tiers).
* **One token balance per workspace.** Plans add their monthly tokens to it; packs add bought tokens; the free start adds
  a one-time grant. Tokens are spent in this order: welcome grant, ops grants, plan tokens, packs (soonest expiry first).
* **Expiry.** Plan tokens: end of their period, but unused ones **roll over once** (below). Packs: **365 days** (D-1132).
  Welcome grant: 90 days.
* **Rollover (D-1131), exactly.** When a plan period ends and the workspace still holds a plan of that product, its unused
  plan tokens carry over into the next period, **at most one month's allowance of the plan held then** (Keeper 16,500; Keeper
  Pro 51,000; after a move down, the lower plan's). They are spent before the new period's tokens and **expire at the end of that
  next period**; they never roll over a second time. A plan that ended (cancelled, back to Free start or Pay as you go, a
  pilot that lapsed) carries nothing. Example: Keeper with 9,000 unused on 30 June → 9,000 rolled-over tokens, spent first in
  July, gone on 31 July if unused; July's own 16,500 may then roll into August. In the books the rolled-over tokens of a paid
  month move from that month's plan fee to deferred revenue (their share of the fee, at most the biggest pack's price per token)
  and become revenue when spent or when they expire.
* **Refund of an untouched pack (D-1133), exactly.** A pack none of whose tokens was used is refunded in full when the owner
  asks within **3 business days** of buying it. Days are counted in the workspace's country and time zone from the day after
  the purchase: in Bangladesh **Sunday to Thursday** (Friday and Saturday are the weekend), everywhere else Monday to Friday,
  less the public holidays an operator lists for the country; the request is in time until the end of the third business day
  (bought on a Thursday in Dhaka → Sunday, Monday, Tuesday → until Tuesday midnight). The tokens leave the balance at once and
  the money goes back to the bKash, Nagad or card account that paid. Other unused tokens are refunded only where the law
  requires it.
* **What is metered** (the full list is in the JSON `actions`):

| Action | Tokens | Tk (at Tk 0.10) | What counts |
|---|---|---|---|
| AI chat | 15 | 1.50 | ৳1.5 per customer conversation (one customer, up to 24 hours or 20 replies). The conversation is an AI chat when an AI model (Gemma or another) wrote at least one of its replies |
| Auto-reply | 3 | 0.30 | one customer conversation (the same unit) answered by rules and templates only, no AI model |
| Confirmation call | 30 | 3.00 | one **answered** call up to 2 minutes (unanswered attempts free); each further started minute 15 (Tk 1.50) |
| SMS | 8 | 0.80 | per segment (160 Latin or 70 Bangla characters), numeric sender; 8 tokens because an SMS costs Owletly Tk 0.31-0.64 (§1.4), so 5 tokens (Tk 0.50) could lose money |
| Branded SMS | 8 | 0.80 | per segment, the merchant's registered sender name; never cheaper than an SMS |
| WhatsApp update (utility, authentication) | 6 | 0.60 | per template message outside a free window: Meta's rate + 25 %, rounded up |
| WhatsApp promotion (marketing) | 112 | 11.20 | per template message, same rule |
| Full Shield check | 10 | 1.00 | per order, only on Free start and Pay as you go (included in Keeper and ERP plans) |
| Live session | 300 | 30.00 | one owlLIVE session up to 4 hours (one a month free; unlimited on the Live plan) |
| AI draft (coming soon) | 10 | 1.00 | one AI listing or description draft; template drafts free (D-1105) |

* **Auto-reply or AI chat, exactly (founders, 2026-12-12).** A customer conversation is one customer, up to 24 hours or 20
  replies, from the agent's first reply. It is charged at the **highest type used in it, never both**: answered only by rules
  and templates it is an auto-reply (3 tokens); as soon as an AI model writes one of its replies it is an AI chat (15
  tokens). A conversation that began as an auto-reply and later gets an AI reply is **upgraded**: only the difference is
  charged (3 + 12 = 15, never 18). A conversation answered only by templates is never charged 15 tokens. Billing history
  and the seller's inbox label each conversation **"Auto-reply"** or **"AI chat"**, so sellers see what they paid for. We
  never quote a per-reply price. (How it is metered: [ADR-0027](../adr/0027-action-tokens.md) §2 and §5.)
* **Never metered:** taking and shipping orders, order pages, stock and catalog sync, order import, the basic fraud
  check, replies typed by the merchant's staff and the saved quick replies they send, API and MCP actions by the merchant's
  own tools, email, Owletly's own notices, owlEDU, try-on views, books and reports, and the **autopilot's own work** (its
  proposals, the approvals inbox, the dry run and the daily digest; an action it takes costs only what the same action
  costs a person, D-1681, §8.2).
* **At zero:** a conversation already paid for keeps answering at its type (an order in progress completes); a new
  conversation that the balance cannot pay as an AI chat is answered with auto-replies when it pays those (no AI model is
  called), otherwise it goes to the merchant's team with a short holding reply (the team's quick replies are one click away;
  none is sent automatically); calls go to the manual call queue, SMS and WhatsApp templates pause, Shield keeps checking
  orders without charging (a basic-only fallback is a founders' question). **Order taking never stops.** (Corrected
  2026-12-11 to what the product does; auto-replies 2026-12-12.)
* **What a full Shield check is:** one order that Shield routes beyond the basic check, to a confirmation or the
  advance-fee gate; charged once per order on Pay as you go however often the order is re-assessed; an order Shield
  approves at once costs nothing (review 2026-12-11).

## 3. Product plans (monthly, tax-inclusive)

Bangladesh prices include VAT 5 % (P1-03, founders' answer, not adviser-verified: CF-01, CF-04); Australian prices
include GST 10 %; exports are GST-free. **BDT prices are set for the Bangladeshi market, not converted from USD.** A
yearly plan costs **10 months** (tokens still arrive monthly).

### 3.1 owlKEEPER: sell in chat (the founder's table, kept)

| Tier | BDT | USD | AUD | Tokens | Seats | What you get |
|---|---|---|---|---|---|---|
| Free start | 0 | 0 | 0 | 1,500 once (100 AI chats, or 500 auto-reply conversations) | 1 | order page, AI inbox for Messenger and Instagram, quick replies, basic fraud check |
| Pay as you go | 0 | 0 | 0 | buy packs | 2 | as Free start, plus per customer conversation an AI chat Tk 1.50 or an auto-reply Tk 0.30, confirmation call Tk 3, full Shield Tk 1 per routed order |
| **Keeper** ★ | **1,290** | 69 | 105 | **16,500 a month** (1,000 AI chats + 50 calls; ≈ Tk 1.29 per chat) | 3 | full Shield (risk score, confirmation, advance-fee gate) |
| **Keeper Pro** | **2,990** | 169 | 259 | **51,000 a month** (3,000 AI chats + 200 calls; ≈ Tk 1.00 per chat) | 5 | + official WhatsApp API, vouchers and games, priority support |

### 3.2 owlERP: run the shop

| Tier | BDT | USD | AUD | Tokens | Seats | What you get |
|---|---|---|---|---|---|---|
| Free start | 0 | 0 | 0 | 500 once (62 SMS) | 1 | orders, stock, customers, books, payments into your own accounts, basic fraud check; 100 products, 1 location |
| Pay as you go | 0 | 0 | 0 | buy packs | 2 | as Free start, plus full Shield Tk 1 per routed order, shopper SMS |
| **ERP** ★ | **990** | 39 | 59 | 2,000 a month | 3 | unlimited products, full Shield, profit per order/product/channel, VAT reports, suppliers and purchases, an autopilot that acts on its own within your rules |
| **ERP Pro** | **2,490** | 99 | 149 | 5,000 a month | 10 | + up to 3 branches or warehouses, one POS outlet included, priority support |

### 3.3 Owletly connect, owlLIVE, owlXR, owlEDU, POS

| Product · tier | BDT | USD | AUD | Tokens | Seats | What you get |
|---|---|---|---|---|---|---|
| connect · Free start | 0 | 0 | 0 | — | 1 | 1 channel, 50 synced products |
| connect · Pay as you go | 0 | 0 | 0 | buy packs | 1 | as Free start; AI drafts per draft when they ship (sync is never metered) |
| connect · **Connect** ★ | **990** | 39 | 59 | 2,000 | 3 | 3 channels, unlimited products |
| connect · **Connect Pro** | **1,990** | 99 | 149 | 5,000 | 5 | unlimited channels incl. marketplaces, settlement import and reconciliation (NEW-12) |
| owlLIVE · Free start | 0 | 0 | 0 | — | 1 | 1 live session a month (needs owlKEEPER, any tier) |
| owlLIVE · Pay as you go | 0 | 0 | 0 | buy packs | 1 | Tk 30 per further session |
| owlLIVE · **Live** | **790** | 39 | 59 | 5,000 (≈ 330 AI chats) | 3 | unlimited sessions |
| owlXR · Free start | 0 | 0 | 0 | — | 1 | 3 products in 3D / try-on |
| owlXR · **XR** | **790** | 29 | 45 | — | 3 | unlimited products, face and wrist AR when ready, conversion reports (no metered action yet, so no Pay as you go) |
| owlEDU | free | free | free | — | — | lessons, quizzes, staff progress; on by default, switch off if not needed (B-10) |
| owlERP POS outlets (more outlets coming soon; Owletly counts the outlets in use since the public beta, warn-first) | 690 per outlet | 39 | 59 | — | — | needs ERP or ERP Pro; the first outlet is included in ERP Pro |
| Extra seat | 190 per seat | 4 | 6 | — | +1 | any plan (D-1134) |

**Seats** are the highest of the workspace's tiers (not added up across products), plus extra seats. **Tokens** from
every plan add up into one balance.

### 3.4 Bundles

| Bundle | Tiers | List BDT | **Bundle BDT** | USD | AUD | Saving (BDT) |
|---|---|---|---|---|---|---|
| Owletly Business | Keeper + ERP + Connect | 3,270 | **2,990** | 129 (list 147) | 195 (list 223) | Tk 280 (≈ 9 %) |
| Owletly Business Pro | Keeper Pro + ERP Pro + Connect Pro | 7,470 | **6,490** | 319 (list 367) | 489 (list 557) | Tk 980 (≈ 13 %) |

### 3.5 Token packs (Pay as you go, or on top of a plan)

| Tokens | BDT | Tk per 1,000 | ≈ AI chats | USD | AUD |
|---|---|---|---|---|---|
| 1,000 | **100** | 100 | 66 | 6 | 9 |
| 5,000 | 475 | 95 | 333 | 28.50 | 43 |
| 10,000 | 900 | 90 | 666 | 54 | 81 |
| 25,000 | 2,150 | 86 | 1,666 | 129 | 195 |
| 50,000 | 4,150 | 83 | 3,333 | 249 | 375 |
| 100,000 | 8,000 | 80 | 6,666 | 480 | 720 |

Packs are paid by bKash or Nagad in Bangladesh (Nagad only for Owletly's own billing, D-1120 / D-1123) and by card
(Stripe) elsewhere; tax is charged when a pack is bought. A plan's tokens always cost less than the biggest pack
(Keeper ≈ Tk 78 per 1,000, Keeper Pro ≈ Tk 59), so steady users are better off on a plan. Packs are valid **365 days**
(D-1132); an untouched pack is refundable within 3 business days (D-1133, §2); pilot workspaces pay list price (D-1136).

## 4. Against the market (D-1121: premium, not far above comparable apps; re-anchored 2026-12-12)

owlKEEPER (৳1,290) is about 2.5x Zatiq's store builder. We do not compete as a store builder: we sell an AI sales agent + COD
fraud protection. Nearest like-for-like: AiPraktor (pay-as-you-go, about ৳1–2 per customer).

| Owletly | Price | Nearest comparables | Position |
|---|---|---|---|
| Keeper | Tk 1,290 | AiPraktor about ৳1–2 per customer; Reply.BD Solo / SSFlows Starter Tk 999; ClickCheck full shield Tk 790 (Zatiq Easy ৳500 is a store builder, not a comparable) | +29 % over a single chat-bot; less than chat-bot + fraud checker (Tk 1,789) |
| Keeper Pro | Tk 2,990 | ChattyFly Basic Tk 2,900; SeloraX Starter Tk 2,999 | level with the AI suites |
| ERP | Tk 990 | Storely Starter Tk 999; HisabPlus ≈ Tk 833; cloud POS Tk 500-1,000 | level to +19 % |
| ERP Pro | Tk 2,490 | Storely Growth Tk 1,999, Pro Tk 3,999; SeloraX Starter Tk 2,999 | between them |
| Business (bundle) | Tk 2,990 | SeloraX Starter Tk 2,999; Storely Growth Tk 1,999 + a chat-bot Tk 999 | level |
| Business Pro (bundle) | Tk 6,490 | SeloraX Growth Tk 4,999, Scale Tk 9,999; Storely Scale Tk 7,999 | inside the range |
| AI chat, Pay as you go | ৳1.5 per customer conversation (one customer, up to 24 hours or 20 replies). | AiPraktor about ৳1–2 per customer; the chat-bots ≈ Tk 1.20-3.00 per conversation at their list prices (§1.2) | inside the market's range |
| Auto-reply, Pay as you go | Tk 0.30 per customer conversation (rules and templates, no AI model) | rule-based replies come inside the chat-bots' plans | a fifth of an AI chat: a shop on templates pays little |
| Confirmation call | Tk 3 per answered call | SeloraX AI voice from Tk 0.90 a minute; a human caller's time | above per-minute voice (a call ≈ 1-1.5 min ≈ Tk 1.35), justified by the recorded outcome and free unanswered attempts |

**Against the v1 proposal** (D-1121's example): a Facebook seller drops from **Tk 6,280 to Tk 1,290** (Keeper) or
Tk 2,280 (Keeper + ERP); a multichannel shop from Tk 6,480 to **Tk 2,990** (Business); everything from Tk 9,980 to about
Tk 8,070 (Business Pro + Live + XR).

## 5. What it costs Owletly (gross margin at full use, BDT)

| Item | Price to merchant (net of 5 % VAT) | Owletly's cost | Margin |
|---|---|---|---|
| AI chat (Pay as you go) | Tk 1.43 | ≈ Tk 0 self-hosted; ≈ Tk 0.09 on the API fallback | > 90 % |
| AI chat inside Keeper | Tk 1.23 | as above | > 90 % |
| Auto-reply (Pay as you go) | Tk 0.29 | ≈ Tk 0 (rules and templates on our server) | > 95 % |
| Confirmation call (≈ 1.5 min) | Tk 2.86 | ≈ Tk 0.65-1.00 at Tk 0.40-0.65 a minute; Tk 4 at the BTRC ceiling for 2 minutes | 65-77 %; a loss only at the ceiling, hence the 2-minute unit and the per-minute extra |
| SMS (8 tokens since 2026-12-12) | Tk 0.76 | Tk 0.31-0.64 (Tk 0.31-0.40 numeric, up to Tk 0.64 when only masking is offered) | 16-59 %; at 5 tokens it was Tk 0.48 net, a loss at Tk 0.55-0.64 |
| Branded SMS | Tk 0.76 | Tk 0.55-0.64 | 16-28 % |
| WhatsApp update / promotion | Tk 0.57 / Tk 10.67 | Tk 0.45 / Tk 8.93 | 16-21 % (Meta + 25 %, rounded up, less VAT) |
| Keeper at full use (1,000 chats on the API + 50 calls) | Tk 1,229 | ≈ Tk 90 + Tk 50 + payment fees (≈ 2 %, estimate) | ≈ 87 % before fixed costs |
| Keeper Pro at full use | Tk 2,848 | ≈ Tk 270 + Tk 200 + fees | ≈ 81 % |

Fixed costs (the VPS, the watch VPS, people) are not in these figures. Channel actions (SMS, WhatsApp) are priced near
cost on purpose: merchants compare them with the aggregator's own price.

## 6. Worked examples (what the configurator shows)

**A. One-person Facebook seller** (≈ 15 orders a day, 600 customer chats, 30 calls, wants AI and COD safety).

| Option | Monthly |
|---|---|
| Pay as you go: 600 chats × Tk 1.50 + 30 calls × Tk 3 + 450 full checks × Tk 1 | 14,400 tokens = Tk 1,440 at list; a 10,000 + a 5,000 pack (Tk 1,375) cover it |
| **Keeper** (16,500 tokens: 9,000 for chats + 900 for calls; full Shield included) | **Tk 1,290**, 6,600 tokens left for a busy week |
| A smaller seller (200 chats, 10 calls, basic check only), Pay as you go | Tk 330 in tokens, no monthly fee |
| The same 600 conversations answered by templates only (the AI model off, e.g. the small server of D-1129) | 600 auto-replies × Tk 0.30 = Tk 180 instead of Tk 900 for the chats |

**B. Multichannel shop** (Facebook, WooCommerce and Daraz; 3 staff; 1,500 chats, 120 calls, 300 SMS a month).

| Line | Tokens | Monthly |
|---|---|---|
| Owletly Business (Keeper + ERP + Connect) | + 20,500 | Tk 2,990 |
| Use: 1,500 chats (22,500) + 120 calls (3,600) + 300 SMS (2,400) | − 28,500 | |
| Shortfall 8,000 → one 10,000-token pack | + 10,000 | Tk 900 |
| **Total** | 2,000 left (expire with the pack in a year) | **Tk 3,890** |

Keeper Pro instead of Keeper (no bundle: Tk 2,990 + 990 + 990 = Tk 4,970) is worth it from about 2,500 chats a month.

**C. Store with branches** (3 branches with a till each, 12 staff, 2,000 chats, 150 calls).

| Line | Monthly |
|---|---|
| Owletly Business Pro (Keeper Pro + ERP Pro + Connect Pro; 61,000 tokens, 10 seats, 3 locations, 1 POS outlet) | Tk 6,490 |
| 2 more POS outlets × Tk 690 | Tk 1,380 |
| 2 extra seats × Tk 190 | Tk 380 |
| Tokens used: 2,000 chats (30,000) + 150 calls (4,500) = 34,500 of 61,000 | included |
| **Total** | **Tk 8,250** (Storely Scale, the nearest comparable with unlimited outlets: Tk 7,999) |

VAT inside example B's Tk 3,890 at 5 %: about Tk 185, carved out per line (Mushak-6.3 rounding); the merchant pays Tk 3,890
whatever the rate.

## 7. What changed from the founder's owlKEEPER table, and why

| Founder's table (D-1124) | v2 | Why |
|---|---|---|
| Free start Tk 0, 100 AI chats once | **kept**; the grant is 1,500 tokens and lasts 90 days | OmniConva and SSFlows give 100-300 free credits too; a time limit keeps it a trial, not a free tier |
| Pay as you go Tk 1.5 per AI chat | **kept**: ৳1.5 per customer conversation (one customer, up to 24 hours or 20 replies), charged as an AI chat only when an AI model replied; a conversation answered by templates is an auto-reply, Tk 0.30 (founders, 2026-12-12) | the chat-bots cost Tk 1.20-3.00 per conversation and AiPraktor about ৳1–2 per customer (§1.2); matches the counter billing already keeps (`ai_conversations`) |
| Tk 3 per confirmation call | **kept** for an answered call up to 2 minutes; unanswered attempts free; Tk 1.50 per further minute | the trunk bills answered minutes; the BTRC ceiling (Tk 2 a minute) would make long calls a loss |
| Order page and basic fraud check free | **kept**; full Shield on Pay as you go is Tk 1 per check | the market gives basic checks away; the full score is Owletly's difference |
| Keeper Tk 1,290: 1,000 chats, full Shield, 50 calls, 3 seats | **price kept**; the allowance is **16,500 tokens** (= 1,000 chats + 50 calls) | an AI sales agent + COD fraud protection, not a store builder (§1.1); one balance lets a shop swap calls for chats |
| Keeper Pro Tk 2,990: 3,000 chats, 200 calls, 5 seats, WhatsApp API | **price kept**; **51,000 tokens**; vouchers and games added (they were a Tk 790 module in v1) | level with ChattyFly and SeloraX; the extra makes the step up clearer |
| (not in the table) | Pay as you go has 2 seats; yearly = 10 months; packs from Tk 100 | a small bKash top-up must be possible; the yearly rule is unchanged from v1 |

The founder's numbers were already in the right place: the evidence moved definitions and limits, not prices.

## 8. The founders' answers (2026-12-11)

| # | Question | Answer (decision log) | What the product does |
|---|---|---|---|
| Q-T1 | Approve the plan, pack and per-action prices | **Approved** (D-1130); BDT as proposed, USD and AUD per Q-T6 | `pricing-v2.json` `status: approved`; tiers and packs on sale (billing.md §3.14.11) |
| Q-T2 | Plan tokens: expire or roll over? | **Roll over** (D-1131): once, up to one month's allowance | §2 "Rollover"; ADR-0027 §4 |
| Q-T3 | Pack validity | **365 days** (D-1132) | `buckets.pack_expiry_days` 365; counsel still to confirm for Australia and Bangladesh (CF-T1) |
| Q-T4 | Refund an unused pack? | **Within 3 business days** of purchase, on request, untouched (D-1133; the proposal said 7 days) | §2 "Refund of an untouched pack"; `refunds.unused_pack_refund_business_days` 3 |
| Q-T5 | Extra seats | **Tk 190 / US$4 / A$6**; seats from the highest tier held (D-1134) | `add_ons.extra_seat`; `seat_rule` |
| Q-T6 | International prices | **Closer to foreign tools** such as Gorgias and Tidio (D-1135) | §1.5 (researched 2026-12-11) and §3 |
| Q-T7 | Pilot | **50 % off the plan fee for 6 months; packs at list price** (D-1136) | `catalog.pilot` (discount 5,000 bps, 6 months); free while `charging` is off (CF-24) |
| Q-P6 | owlEDU free and switchable off (B-10) | unchanged | |

### 8.1 The founders' pricing fixes (2026-12-12)

| # | Fix | What the product does |
|---|---|---|
| 1 | **Zatiq anchor.** Zatiq Easy ৳500/month (list ৳700, discounted), per zatiqeasy.com/pricing, checked 11 Dec 2026. owlKEEPER (৳1,290) is about 2.5x Zatiq's store builder. We do not compete as a store builder: we sell an AI sales agent + COD fraud protection. Nearest like-for-like: AiPraktor (pay-as-you-go, about ৳1–2 per customer). | §1.1, §1.2, §4, §7; the earlier percentage comparisons with Zatiq are withdrawn here and in ADR-0027 |
| 2 | **SMS 5 → 8 tokens (৳0.80).** Our SMS cost is ৳0.31–0.64, so 5 tokens (৳0.50) can lose money. | `pricing-v2.json` `actions[sms]`: 8 tokens, `country_tokens.BD` 8 (Australia 10 and elsewhere 20 unchanged); the branded SMS stays 8 (never cheaper than an SMS); §2, §5, §6 |
| 3 | **Per-conversation wording.** ৳1.5 per customer conversation (one customer, up to 24 hours or 20 replies). Never quote a per-reply price. | here, the catalogue's definitions, the console, ops and the public pricing page |
| 4 | **Auto-reply against AI chat.** An auto-reply (rules and templates, no AI model) is 3 tokens per conversation; an AI chat (Gemma or another model) 15 tokens, as before. A conversation is charged at the highest type used in it, never both; billing history and the seller's inbox label each conversation "Auto-reply" or "AI chat"; a conversation answered only by templates is never charged 15 tokens. | action `auto_reply` (3 tokens, everywhere) and `ai_chat.supersedes` = `auto_reply`; closer meters each conversation as the type its replies were, upgrades charge only the difference (ADR-0027 §2, §5; billing.md §3.14.4) |

### 8.2 The autopilot (D-1681, 2026-12-25; decision 5 of the public beta plan)

| # | Rule | What the product does |
|---|---|---|
| 1 | **No token per autopilot action.** A command the autopilot runs costs what it costs a person (an SMS, a WhatsApp update, a confirmation call, a full Shield check on Pay as you go); the autopilot adds nothing. | `pricing-v2.json` `autopilot.tokens_per_action` 0; no action is `metered_by` pilot; a `never_metered` line; billing refuses a catalogue that breaks it ([ADR-0030](../adr/0030-agent-runtime-and-owner-policies.md) §8) |
| 2 | **The approvals inbox on every plan.** Suggestions, the dry run, approvals and the digest need no plan. | `autopilot.approvals_inbox` `every_plan`; ERP Pro's former line "approvals" is removed (§3.2) |
| 3 | **Acting on its own on ERP and above.** | the feature `autopilot_act` on the ERP and ERP Pro plans (and the Business bundles that hold them), `autopilot.act_tiers`, which billing holds to exactly `erp` and `erp_pro` in the default and in any stored override (the block is required, and the tiers listing `autopilot_act` are checked even without it); pilot gates `act` on the same tiers ([pilot.md](../architecture/modules/pilot.md) §12) |
| 4 | **Money out above Tk 5,000 needs two steps; every action ships off and needs seven dry-run days before acting.** | pilot's policies (pilot.md §6, §10); no price changed |

Still open: a Bangladeshi public-holiday calendar for the refund window (an operator fills `refunds.public_holidays`; until then
only the Friday-Saturday weekend is skipped); counsel items CF-T1 to CF-T4 (ADR-0027) before tokens are enforced with real money.

## 9. How v2 replaces v1, and how the prices change

* v1 (2026-12-07) priced **modules** (base Tk 1,490, closer Tk 2,990, shield Tk 1,990 …) and bundles; D-1121 found it
  too high. v2 prices **product tiers and tokens**; the catalogue modules stay as the entitlement unit, each tier names the
  modules it switches on (`entitlements` in the JSON).
* The billing code loads [`pricing-v2.json`](pricing-v2.json) as its catalogue defaults (`status: approved` since
  2026-12-11). Workspaces buy product tiers through the modular envelope (one item per tier); the v1 module selection stays
  for existing module subscribers until the console retires it. Nothing is charged in the alpha (the free `alpha` plan,
  A-27) or the pilot while charging is off.
* Prices are edited in Ops → Pricing as today: every save is audited with a reason, and approval is recorded with
  `status: "approved"`, `approved_by`, `approved_on`. A price edit on an approved catalogue makes it a proposal again unless
  the same save records the founders' approval ([ops.md §9.1](../architecture/modules/ops.md)). A `pricing` override stored
  before the approval was superseded by migration 0073 (its value is in the audit log). The public pricing page shows the
  committed snapshot: refresh it to the approved USD / AUD prices (`npm run pricing:snapshot -w @owletly/site`).

## 10. Reasoning in five lines

1. **Premium, not cheap** (P2-14, D-1121): priced as an AI sales agent + COD fraud protection, not as a store builder
   (founders, 2026-12-12): a bit above a single Bangladeshi chat-bot or fraud checker, never far above, cheaper than the stack
   of tools a merchant otherwise buys.
2. **Pay for what you do** (D-1124): tokens track actions with a real cost (AI, calls, SMS, WhatsApp) or a clear value
   (full Shield, live sessions); a conversation pays for the AI only when an AI model answered it (an auto-reply costs a fifth);
   work that keeps the shop running is free; channel actions never sell below their cost (an SMS is 8 tokens).
3. **One unit, priced in taka**: 10 tokens = Tk 1 at the smallest pack is easy to say and matches what shops already see.
4. **Plans for steady use, packs for occasional use**: a plan's token is always cheaper than the biggest pack.
5. **Never block a sale**: a zero balance degrades the AI and pauses paid channels, never order taking.

## 11. Sources (all read 2026-12-11 unless stated)

[Zatiq pricing](https://www.zatiqeasy.com/pricing) (Zatiq Easy, checked by the founders 11 Dec 2026) · [Zatiq features](https://www.zatiqeasy.com/) ·
AiPraktor (the founders' figure of 2026-12-12: pay as you go, about ৳1–2 per customer) ·
[Storely](https://www.storelybd.com/) · [SeloraX pricing](https://www.selorax.io/pricing) ·
[HisabPlus pricing](https://www.hisabplus.com/pricing) · [POS price article, HisabPlus, 2026-07-18](https://hisabplus.com/Blog/pos-software-price-in-bangladesh) ·
[bdstall POS listings](https://www.bdstall.com/pos-software/) · [Reply.BD](https://reply.bd/) · [SSFlows](https://ssflows.com/) ·
[OmniConva](https://omniconva.com/) · [ChattyFly pricing](https://www.chattyfly.com/en/pricing) ·
[fCommerceOS (YouthFire IT)](https://www.youthfireit.com/services/fcommerceos) · [ClickCheck](https://clickcheck.net/) ·
[Mr Fraud Checker](https://onecodesoft.com/fraudchecker) · [SmartPOS FraudAPI](https://smartposbd.com/en/fraud-checker) ·
[FraudBD](https://fraudbd.com/) · [WhatsApp rates, Bangladesh (Invent's copy of Meta's rate card, from 2026-10-01)](https://www.useinvent.com/whatsapp-pricing/bangladesh) ·
[Meta: pricing on the WhatsApp Business Platform](https://developers.facebook.com/docs/whatsapp/pricing) ·
[sms.bd SMS packages](https://sms.bd/Pricing) · [Financial Express: voice floor price, 2026-04-06](https://today.thefinancialexpress.com.bd/print/call-to-scrap-voice-floor-price-gains-traction-1775408585) ·
[Financial Express: ISPs launch internet telephony (IPTSP rates)](https://today.thefinancialexpress.com.bd/print/isps-launch-operation-of-internet-telephony-services) ·
[TBS: app-based call tariff](https://www.tbsnews.net/node/270901) · [Intercom pricing](https://www.intercom.com/pricing) ·
[Gorgias pricing](https://www.gorgias.com/pricing) · [Tidio pricing](https://www.tidio.com/pricing/) ·
[Zoho Inventory pricing](https://www.zoho.com/inventory/pricing/) · [LitCommerce pricing](https://litcommerce.com/pricing/) ·
[Shopify Inbox](https://apps.shopify.com/inbox) · [COD Guard](https://apps.shopify.com/codguard-1) ·
[SoldLive](https://apps.shopify.com/soldlive) · [SwiftXR viewer](https://apps.shopify.com/swiftxr-viewer) ·
[Shopify POS pricing](https://www.shopify.com/pos/pricing) ·
[WhatsApp rates, Australia](https://www.useinvent.com/whatsapp-pricing/australia) ·
[WhatsApp rates, United States](https://www.useinvent.com/whatsapp-pricing/united-states) ·
[WhatsApp rates, Germany](https://www.useinvent.com/whatsapp-pricing/germany) ·
[Cheap LLM APIs, Hackceleration (2026)](https://hackceleration.com/labs/cheap/llm-api) ·
[Bangladesh Bank / Financial Express: Tk 122.33 per US$ at end-December 2025](https://thefinancialexpress.com.bd/economy/bangladesh/taka-strengthens-against-us-dollar-after-five-and-a-half-years) ·
own: [AI runbook §5](../runbooks/ai-models.md), [deploy runbook §1.1](../runbooks/deploy.md).
