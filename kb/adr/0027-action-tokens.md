---
status: "accepted"
date: 2026-12-11
decision-makers: ["Founders", "Billing lead", "Platform architect"]
consulted: ["Payments lead", "AI lead", "Shield lead", "Closer lead", "Security reviewer", "Ops lead", "Counsel (pending: CF-T1 to CF-T4)"]
informed: ["All engineers", "Product", "Support"]
supersedes: []
superseded-by: ""
tags: [billing, pricing, tokens, metering, usage, entitlements, tax, revenue, ledger]
---

# ADR-0027: Usage-based billing with prepaid action tokens and per-product plans

> **Accepted 2026-12-11.** The founders answered Q-T1 to Q-T7 the same day (decision log D-1130 to D-1136): the prices are
> approved (BDT as proposed; USD and AUD moved closer to foreign tools, D-1135); unused **plan tokens roll over once**, at most one
> month's allowance, then expire (D-1131, §4); packs are valid **365 days** (D-1132); an **untouched pack is refundable on request
> within 3 business days** of purchase (D-1133; the proposal said 7, §7); extra seats Tk 190 / US$4 / A$6, seats from the highest
> tier held (D-1134); the pilot pays **50 % of the plan fee for 6 months**, token packs at list price (D-1136). The catalogue
> (`pricing-v2.json` v2.1) is `approved`, so product tiers and packs are on sale (§7); the alpha and the pilot before charging
> still charge nothing. The sections below are updated to the answers; the text they replace is in git history.
>
> **Fixed by the founders on 2026-12-12** (catalogue v2.2, [pricing.md §8.1](../product/pricing.md)): (1) Zatiq is not the
> anchor: owlKEEPER (৳1,290) is about 2.5x Zatiq's store builder; owletly sells an AI sales agent + COD fraud protection, and
> the nearest like-for-like is AiPraktor (pay as you go, about ৳1–2 per customer); (2) an SMS costs **8 tokens** (৳0.80) in
> Bangladesh, since Owletly pays ৳0.31–0.64 an SMS and 5 tokens (৳0.50) could lose money; (3) the AI chat is quoted as
> ৳1.5 per customer conversation (one customer, up to 24 hours or 20 replies), never per reply; (4) a new action
> **`auto_reply`** (rules and templates, no AI model: **3 tokens** per conversation) beside **`ai_chat`** (an AI model replied:
> 15 tokens); a conversation is charged at the **highest type used in it, never both** (§2, §5).

## Context and Problem Statement

The founders moved billing to **usage-based action tokens** on 2026-12-11 (D-1124): Owletly sells prepaid action
tokens, tracks each metered action (AI chats, confirmation calls, SMS and similar), and every product offers a Free
start, Pay as you go (no monthly fee, a price per action) and monthly plans with an included allowance, following the
founder's owlKEEPER example (Free start Tk 0 with 100 AI chats once; Tk 1.5 per AI chat; Tk 3 per confirmation call;
Keeper Tk 1,290 and Keeper Pro Tk 2,990 a month). The same day they found the per-module price list of 2026-12-07 too
far above Zatiq and comparable apps (D-1121). ADR-0026 §5 and [billing.md §3.11](../architecture/modules/billing.md)
built per-module subscriptions (B-10, NEW-7, P2-05) with limits that are counted and warned about but never enforced
(§3.11.8, D-1315). **How do usage, prepaid tokens, plans and module entitlements fit together** without blocking a sale,
without Owletly holding anything that looks like money (D-587), and with clean tax and revenue records?

The prices themselves are in [pricing.md](../product/pricing.md) (v2.1) and the catalogue the code loads is
[pricing-v2.json](../product/pricing-v2.json). The founders approved both on 2026-12-11 (D-1130 to D-1136).

## Decision Drivers

* D-1124: prepaid tokens, every metered action tracked; Free start, Pay as you go and plans for every product.
* D-1121 / P2-14: premium but market-competitive (not far above comparable apps; owletly sells an AI sales agent + COD fraud
  protection, not a store builder, so Zatiq's store builder is no comparable: founders, 2026-12-12); simple to explain.
* D-587: Owletly never holds buyer money; tokens must not be money, stored value or a means of paying anyone else.
* D-746: no platform data for AI training or a shared network; metering must not store message content.
* NEW-7 / B-10: every suite is individually billable; merchants pay only for what they use; owlEDU free.
* Never block a sale: order taking, checkout and stock sync must work at a zero balance.
* P2-05: tax-inclusive prices; P2-09: upgrades like Claude's, duplicate payments refunded.
* D-1315: warn first, enforce later; the meter must be observable before it refuses anything.
* Owletly's own books: prepaid tokens are a liability until used (deferred revenue).

## Considered Options

1. Keep per-module flat subscriptions with counted limits (v1, 2026-12-07)
2. Plans with separate per-action quotas (1,000 chats, 50 calls …) plus per-action overage billed at month end
3. **One prepaid action token per workspace; product tiers (Free start, Pay as you go, plans) that grant modules, seats and monthly tokens; token packs** (chosen)
4. Post-paid metering: usage invoiced at the end of each month, no prepayment

## Decision Outcome

Chosen option: **3, one prepaid action token with product tiers**, because it is the only option that delivers D-1124
(prepaid, per action, Pay as you go without a monthly fee), keeps one number for the merchant to watch, lets a shop trade
one action for another inside its allowance, and never needs to chase a Bangladeshi merchant for a post-paid usage bill
(option 4).

### 1. The unit

* **One action token** (`অ্যাকশন টোকেন`), one balance per workspace. List price per 1,000 tokens: **Tk 100, US$6,
  A$9** ("10 tokens = Tk 1" at the smallest pack; USD and AUD raised from US$3 / A$4.50 by D-1135). The price per currency is
  set for its market, not converted.
* A token is a **prepayment for Owletly's own services only**: not transferable between workspaces, not redeemable for
  cash, not usable to pay a merchant, a shopper or a third party, no interest, no peer-to-peer. It is never stored value
  and Owletly never holds buyer money (D-587). Counsel confirms this keeps tokens outside e-money and stored-value rules
  (CF-T3).

### 2. What is metered (actions)

Each action has a code, a token cost and a definition in `pricing-v2.json` `actions` (the source of truth). Approved:
AI chat 15 and auto-reply 3 (per customer conversation, below), confirmation call 30 (answered, up to 2 minutes; 15 per
further started minute; unanswered attempts free), SMS 8 per segment (branded 8, never less than an SMS), WhatsApp update 6 and promotion 112
(Meta's per-country rate + 25 %, rounded up), full Shield check 10 (once per order that Shield routes beyond the basic
check, to a confirmation or the advance-fee gate, on Pay as you go; an order approved at once, a re-assessment of the same
order, Free start and plans with full Shield cost nothing: review 2026-12-11), live session 300 (beyond the free one a
month), AI draft 10 (coming soon; templates free, D-1105).

**The customer conversation: auto-reply or AI chat (founders, 2026-12-12).** The agent's replies are charged per customer
conversation: one customer, up to 24 hours or 20 replies (auto-replies and AI replies alike), from the agent's first reply.
It is an **auto-reply** (`auto_reply`, 3 tokens) when only rules and templates answered it (no AI model ran), an **AI chat**
(`ai_chat`, 15 tokens: ৳1.5 per customer conversation) as soon as an AI model (Gemma or another) wrote one of its replies.
It is charged at the **highest type used in it, never both**: the catalogue states the pair (`ai_chat.supersedes =
"auto_reply"`); a conversation already charged as an auto-reply that later gets an AI reply is **upgraded** and pays only the
difference (3 + 12 = 15, never 18; the difference's ledger rows say `upgrade from auto_reply`), and an auto-reply of a
conversation already charged as an AI chat costs nothing. A conversation answered only by templates is never charged 15
tokens. Both actions share the conversation's action id (closer: `msg:<the inbound message that opened it>`), so the
conversation has one ledger story; the billing history and the seller's inbox label it "Auto-reply" or "AI chat" (§11). No
per-reply price is ever quoted.

Channel actions (SMS, WhatsApp, calls) carry **per-country token costs** (`country_tokens`) because their own cost
differs by country; everything else (the AI chat, the auto-reply) costs the same everywhere. With D-1135's token prices they
were re-derived per market: SMS BD 8 (৳0.80 since 2026-12-12: an SMS costs Owletly ৳0.31–0.64 through a licensed
aggregator, so 5 tokens could lose money), AU 10, elsewhere 20 tokens (A$0.09 / US$0.12 a message); branded SMS BD 8, AU 10,
elsewhere 20; WhatsApp at Meta's 2026-10-01 rate + 25 %
in each market's token (update BD 6, AU 3, US 1, elsewhere 12; promotion BD 112, AU 16, US 6, elsewhere 29).

**Never metered:** order taking, order pages and checkout, order import, stock and catalog sync (it prevents
overselling), the basic fraud check, staff replies, quick replies and human handover, API and MCP actions by the
merchant's own tools (rate limits apply; metering them would tax the open platform, NEW-18 / NEW-27), email, Owletly's
own notices to the merchant, owlEDU, try-on views, books and reports.

### 3. Products, tiers and modules

* Each product (owlKEEPER, owlERP, Owletly connect, owlLIVE, owlXR, owlEDU, POS) has tiers of four kinds: `free`
  (Free start), `payg` (no fee, metered), `plan` (monthly fee, monthly tokens, seats, features) and `add_on` (POS outlet,
  extra seat). A product without a metered action (owlXR today) has no `payg` tier.
* **Modules are entitlements; tokens pay for actions.** A tier lists the catalogue modules it switches on
  (`entitlements`, the codes of billing.md §3.11: `base`, `checkout`, `closer`, `shield`, `connect`, `pulse`, `live`,
  `play`, `try`, `edu`, `pos`). The entitlement check comes first: an action of a module the workspace does not hold is
  refused (403 `module_not_entitled`) whatever its balance; a held module's metered actions then need tokens.
  `features` refine what a tier allows inside a module (for example `full_shield` makes `shield_full_check` unmetered;
  `whatsapp_cloud_api` on Keeper Pro).
* The workspace's entitlements are the union of its tiers; **seats** are the highest tier's seats plus extra seats (not
  added up); **tokens** of all plans add up. Every workspace starts on the Free start tiers of owlERP (the `base` core)
  and owlEDU.
* **Bundles** (Owletly Business, Business Pro) discount a set of plan tiers, as v1's bundles discounted modules.
* The v1 module catalogue's prices are retired when the founders approve v2; v1's modular plan envelope (rail, period,
  dunning, invoices, items) carries the selected tiers instead of modules (one item per tier).

### 4. Buckets, consumption and expiry

Tokens live in **buckets** (one per grant: free start, ops grant, plan period, pack), each with its tokens left, its
expiry and its **value per token** (net amount paid ÷ tokens; zero for free and ops grants, and for plan tokens, see §9).

* Spending order: free start → ops grants → plan → packs; inside each, the bucket that expires first, then the oldest.
* Expiry: free start 90 days; plan tokens at the end of the period they were granted for, **except what rolls over** (below);
  packs 365 days (D-1132); ops grants as the operator sets (default 90 days). Yearly plans grant one month's tokens each month.
* **Rollover (D-1131)**: when a plan period ends and the workspace still holds a plan of that product, the period's unused plan
  tokens carry over **once** into a rollover bucket, at most **one month's allowance of the plan held then** (`tokens_per_period`
  × quantity; a plan moved down carries at most the lower allowance); the rest expires. Rolled-over tokens are spent before the
  new period's plan tokens and expire at the end of the following period; they never roll over again. A plan that ended
  (cancelled, moved to Free start or Pay as you go, a lapsed pilot) carries nothing. Ledger: an `adjust` row of action
  `rollover` per source bucket, a `grant` row of the rollover bucket.
* **No overdraft**, except that an action already started completes: the shortfall (at most one action's tokens) is
  taken from the next tokens added, in parts as tokens free up (each repayment is its own ledger row).

### 5. Charging an action (the port)

A new optional port `contracts.Tokens` (billing implements it; closer, shield, notify, live and connect call it):

| Method | Use |
|---|---|
| `Charge(ctx, tenantID, {action, action_id, units})` | one-step actions (an SMS segment batch, a full check) |
| `Reserve(...)` → `Settle(...)` / `Release(...)` | actions whose size is known only at the end or that must not run half-way (calls, broadcasts, live sessions), or that may not happen after all (a conversation's turn: held while the agent runs, charged once its reply is stored, released when a person takes the thread meanwhile); reservations expire after a set time and are released. A hold may have its own id (`hold_id`), and a settlement may free a hold of another action of the conversation pair (`hold_action`, `hold_id`): each turn of a conversation holds under its own id and is charged to the conversation |
| `Balance(ctx, tenantID)` | the UI and the low-balance job |

* **Idempotent** per `(tenant, action, action_id)`: a retry returns the first result and never charges twice (the
  conversation id, the call id, the SMS id).
* **A conversation is charged at its highest type** (§2): a hold or a charge of `ai_chat` for a conversation already
  charged `auto_reply` takes only the difference; one of `auto_reply` for a conversation already charged `ai_chat` takes
  nothing (`billed` in the result says what the conversation is billed as). closer holds what the turn may cost before the
  agent runs (an AI chat when the workspace allows the AI model, else an auto-reply; for an open auto-reply conversation the
  upgrade's difference), then settles as the type the reply actually was (the brain names the model that wrote it, or
  `template`): a turn that held an AI chat and was answered by templates is charged an auto-reply and its hold freed.
  Parallel turns or retries of one conversation are serialised by the workspace lock: the difference is charged once.
* Buckets are locked in spending order inside the tenant's transaction (`FOR UPDATE`), so two parallel actions cannot
  spend the same token.
* **Modes** (setting `tokens.mode`): `off` (today: nothing metered), `shadow` (metered, shown and warned about, never
  refused; for the alpha and the first paid weeks, as D-1315 does for limits; a refusal that would have happened is
  recorded as `would_refuse`), `enforce`. An ops kill list (`tokens.unmetered_actions`) stops metering one action at once.
* **Fail open:** if billing errors (not "no tokens"), the action proceeds and the charge is queued and applied later,
  bounded by a per-workspace daily cap; a billing fault must not silence a shop's inbox.
* **At zero** (enforce): a conversation already paid for keeps answering at its type (an order in progress completes; an
  open auto-reply conversation whose upgrade cannot be paid stays on templates); a new conversation the balance cannot pay as
  an AI chat is answered with auto-replies (no AI model is called) when it pays those (2026-12-12: auto-replies are cheap and
  keep order taking in chat going); otherwise the agent stops: each new conversation gets a short holding reply and goes to
  the merchant's team (no quick reply is chosen automatically: it could answer the wrong question); calls pause and orders needing one go to the manual
  call queue; SMS and WhatsApp templates pause (replies inside the 24-hour window continue); Shield keeps checking orders
  and never blocks one, and a full check made at zero is not charged (a true basic-only fallback needs Shield to gate its
  routing, an open founders' question); a new live session cannot start (a running one never stops). **Order taking,
  checkout, stock sync and the basic check never stop.** (Corrected 2026-12-11: the earlier text promised quick replies
  answering known questions and a basic-check fallback that the code does not do.)

### 6. Notices

In-app and email, never charged: `tokens_low` when the balance falls below 20 % of the period's allowance plus packs or
below 1,500 tokens (about 100 AI chats), whichever is higher; `tokens_empty`; `pack_expiring` 14 days before;
`plan_tokens_unused` 3 days before the period end when over half is unused. One notice per bucket and level, deduplicated
like the usage notices (billing.md §3.11.8). Auto top-up is out of scope until a saved payment method exists.

### 7. Buying, upgrading, refunds

* **Packs** need no plan; they are an invoice of a new kind `tokens` paid by bKash or Nagad in Bangladesh (Nagad only
  for Owletly's own billing, D-1120 / D-1123) and by card elsewhere; the bucket is created when the invoice is paid.
  Owner only. On sale only while the workspace's tokens are metered (422 `tokens_not_metered`: a pack's expiry would run
  on tokens that cannot be used) and, with real money, only at approved prices (422 `pricing_not_approved` after an
  operator's unapproved edit; approved since D-1130). Pilot workspaces pay list price (D-1136).
* **Tiers on sale** (D-1130): the owner buys product tiers through v1's modular envelope, one item per tier (`tier_<tier>`,
  add-ons with a quantity): a purchase invoice, then renewals, dunning and refunds as for modules; a dearer selection during a
  paid period starts at once with a prorated charge, a cheaper one with the next period. **The alpha (an admin-only plan) and the
  pilot before charging (CF-24) still charge nothing**, and test mode moves only sandbox money.
* **Plans**: upgrades start at once with a prorated charge and a prorated top-up of the period's tokens; downgrades at
  the period end; the current period's tokens stay until they expire (P2-09, "like Claude's"). A plan change inside a
  running period never brings a second period grant: one plan grant per product and period, plus an upgrade's top-up
  once per tier and period. A plan the subscription no longer pays for (a pilot window that ended, a cancellation) ends
  with its period: the grant job re-derives the tiers before it starts the next period.
* **Refunds**: unused tokens are not refundable or exchangeable for cash, **except where the law requires** (for
  example a major failure under the Australian Consumer Law); duplicate payments are refunded to the paying wallet or
  card unless the merchant asks in writing for a credit (P2-09 / D-1060, billing.md §3.12); an **untouched pack is
  refunded in full on the owner's request within 3 business days of its purchase** (D-1133): no token of it used (spent,
  adjusted or expired); business days counted in the workspace's country and time zone from the day after the purchase
  (Bangladesh Sunday to Thursday, elsewhere Monday to Friday, less the public holidays an operator lists in
  `refunds.public_holidays`; none listed = weekends only), the request in time until the end of the third; its tokens leave the
  balance at once and the money goes back to the wallet or card that paid, recorded as a credit note when done (billing.md
  §3.14.5). A refund follows the amount refunded: its net amount buys back the
  tokens it paid for at the pack's price (at most what is left) and reverses that much deferred revenue; any part beyond
  the tokens' unspent value (tokens already spent, a pack already expired) reverses revenue already recognised. Several
  partial refunds each take their share.

### 8. Tax

Prices include tax (P2-05): Bangladesh VAT 5 % for IT-enabled services (P1-03 / D-1049, not adviser-verified: CF-01,
CF-04), Australian GST 10 %, exports GST-free. **Tax is charged when tokens are bought** (the pack invoice or the plan
invoice) through the existing invoice tax path (`decideTax`, billing.md §3.5); spending tokens is not a taxable event.
Counsel confirms the time of supply for prepaid tokens in Bangladesh and whether tokens are "vouchers" for Australian GST
(Division 100) (CF-T2).

### 9. Owletly's own accounts (revenue reports)

| Event | Entry (per currency and settlement holder, billing.md §3.7) |
|---|---|
| Pack paid | cash in; tax payable; the net amount to **deferred revenue: prepaid tokens** |
| Tokens spent | deferred revenue → **usage revenue**, at the spending bucket's value per token |
| Paid bucket expires | its remaining value → **breakage revenue** on the expiry date |
| Pack refunded | the deferred revenue of the tokens bought back reversed (refunded); any excess reverses usage or breakage revenue already recognised (revenue reversed); tax credit per the credit-note path (§3.6) |
| Plan fee | recognised over the plan's period, as today; plan tokens carry no separate value while their period runs |
| Plan tokens roll over (D-1131) | tokens carried from a **paid** period take the token share of its net plan fee (net fee × carried ÷ tokens granted, at most the biggest pack's net price per token): moved from the period's fee to **deferred revenue: prepaid tokens**, then usage or breakage like a pack; an unpaid period (pilot before charging, alpha, an operator's tier) carries no value |
| Free start, ops grants | no value, no revenue; reported as **promotional tokens** (count and list-price equivalent) |

The revenue report adds prepaid-token liability, usage revenue and breakage; the ledger below lets them be recomputed.

### 10. Data (schema `billing`, every table under FORCED row-level security)

* `token_buckets`: tenant, id, source (`free_start | grant | plan | pack`), product and tier, period, tokens granted,
  tokens left (`CHECK >= 0`), value (minor units, net of tax) and currency, expires at, invoice id, grant kind, reason,
  created by.
* `token_ledger`: append-only (no UPDATE or DELETE for the application role): tenant, id, time, kind (`grant | consume |
  reserve | settle | release | expire | adjust | refund`), action code, action id, bucket, tokens (signed), value
  recognised, actor, reason; unique on (tenant, kind, action, action id, bucket) for idempotency. The rows that charge an
  upgrade's difference say `upgrade from auto_reply`; a hold's shadow refusal says `hold` (it is the turn's, not the
  conversation's charge). A debt repayment is a
  consume row of action `overdraft` whose action id is `<debt row id>:<repayment id>` (one row per repayment); a refund
  of revenue already recognised is a refund row of action `revenue_reversal` with no tokens.
* `token_reservations`: tenant, action, action id, tokens, expires at, state.
* **No message content**, phone numbers or shopper data are stored: action codes, counts and opaque ids only (D-746).
  Usage data is not used for AI training or shared across workspaces.
* Isolation tests prove a workspace never sees or spends another's tokens.

### 11. API, jobs, events, ops

* API: `GET /v1/billing/tokens` (balance, buckets, recent usage by action; owner, admin, accountant),
  `GET /v1/billing/tokens/usage?from=&to=` (per action and day; a conversation counts once, under what it is billed as: an
  upgraded conversation's tokens are all the AI chat's), `GET /v1/billing/tokens/statement` (the ledger rows; a conversation's
  rows carry `billed`: `auto_reply` or `ai_chat`, and the upgrade's row `upgrade: true`), `POST /v1/billing/tokens/packs/{code}/checkout` (owner),
  `POST /v1/billing/tokens/buckets/{id}/refund` (owner: an untouched pack within 3 business days), the configurator's quote
  extended to tiers and `POST /v1/billing/subscription/modules {tiers}` buying them; the public catalogue
  (`/public/v1/billing/catalog`) adds products, tiers, packs and actions with `status: approved`.
* Jobs: `billing.tokens_grant_period` (at each period start), `billing.tokens_expire` (hourly), `billing.tokens_low_check`
  (hourly), reservation sweeper.
* Events (outbox): `billing.tokens.granted | low | empty | expired`.
* Ops actions (reason required, audited): `billing.grant_tokens {tenant_id, tokens, kind, reason, expires_at?}` (kinds
  `goodwill | compensation | alpha | pilot | correction`; a second approver when the grant and the operators' other
  grants to the workspace in the last 24 hours exceed 50,000 tokens), `billing.adjust_tokens {tenant_id, bucket_id,
  tokens, reason}` (removals only, never below zero: tokens are added by a grant, with its second approver). The
  workspace's own views name "Owletly team" for an operator's grant or correction with a neutral reason; the operator and
  the internal reason stay in ops and the audit log. Alpha workspaces get a
  monthly `alpha` grant of 100,000 tokens (never invoiced) so the meter is exercised; pilot workspaces get their plans'
  tokens while the fee follows `catalog.pilot`: free until charging starts (CF-24), then 50 % off the plan fee for 6 months
  (D-1136); packs at list price. `billing.refund_pack {tenant_id, bucket_id, reason}` refunds an untouched pack on the
  owner's written request under the same 3-business-day rule.
* Settings: `tokens` (`mode`, `low_percent`, `low_floor_tokens`, `notify`, `unmetered_actions`, `daily_fail_open_cap`);
  the catalogue setting carries products, tiers, actions, packs and bundles from `pricing-v2.json`, validated at read
  time like v1 (503 `billing_settings_invalid` on a tier without a price per currency, a bundle dearer than its tiers,
  a plan token dearer than the biggest pack, an unknown entitlement or action).

### Consequences

* Good, because merchants can start free, pay only per action, or take a plan, and see one balance.
* Good, because the founder's owlKEEPER prices hold up against the market (pricing.md §4): an AI sales agent + COD fraud
  protection a bit above a single chat-bot and below the stack of tools a shop otherwise buys (not a store builder: founders,
  2026-12-12).
* Good, because a shop pays for the AI only when an AI model answered (an auto-reply conversation costs a fifth of an AI
  chat), and never twice for one conversation.
* Good, because a zero balance degrades paid extras and never stops a sale.
* Good, because prepaid tokens avoid post-paid collection in Bangladesh and are recorded as deferred revenue.
* Bad, because billing gains a ledger, buckets, reservations and a port that five modules call: a real build, with
  concurrency and idempotency to test.
* Bad, because two concepts (modules and tokens) must be explained; the configurator shows tiers, not modules.
* Neutral, because modules and the modular plan envelope are kept: v1's code paths for entitlements, upgrades, the
  card rail and refunds carry over.

### Confirmation

* Billing unit and integration tests: spending order and expiry; idempotent `Charge` (a retried action charges once);
  two parallel charges never spend one token; reservation settle and release; overdraft bounded by one action;
  `shadow` records `would_refuse` and refuses nothing; `enforce` refuses at zero; fail-open queues the charge.
* FORCED RLS and isolation tests for `token_buckets`, `token_ledger` and `token_reservations`; authz tests (packs owner
  only; balance read roles; ops grant reason and second approver).
* Catalogue validation tests on `pricing-v2.json` (every tier priced in every currency, bundles cheaper than their tiers,
  plan tokens cheaper than the biggest pack, entitlements and actions known).
* Module tests: closer, shield, notify and live degrade as listed at zero; order taking succeeds at zero.
* Revenue report test: pack, spend, expiry and refund produce the §9 entries and add up per currency.
* Manifest controls: the new settings, actions and jobs appear in ops.
* Founders' fixes (2026-12-12): `auto_reply` 3 and `ai_chat` 15 tokens with the pair, SMS 8 tokens in Bangladesh, a
  branded SMS never cheaper, the two catalogue copies identical, no per-reply price or old Zatiq anchor in the catalogue and
  the pricing docs (`tokens_test.go`); a template-only conversation charged 3 never 15, an upgrade totalling 15, replays,
  parallel upgrades and races charging the difference once, usage and statement per conversation
  (`tokens_conversation_integration_test.go`); closer charging each conversation as the type its replies were, the upgrade,
  the template fallback at a low balance and the inbox's `billed_type` (`closer/tokens_integration_test.go`).
* Founders' answers (2026-12-11): the approved catalogue's prices, packs and add-ons; the business-day refund window
  (Bangladesh Sunday to Thursday, time zones, holidays); rollover capped, once, spent first, valued from the paid period and
  never carried twice; tiers sold, upgraded and downgraded through the modular envelope on both rails; the alpha never buys
  (`pricing_approved_test.go`, `pricing_approved_integration_test.go`).

## Pros and Cons of the Options

### 1. Per-module flat subscriptions (v1)

* Good, because it is built and tested.
* Bad, because there is no Pay as you go and no prepayment: it does not meet D-1124.
* Bad, because the prices were found too high (D-1121) and flat fees make small shops pay for capacity they do not use.

### 2. Plans with separate per-action quotas and month-end overage

* Good, because "1,000 chats, 50 calls" reads naturally.
* Bad, because each action needs its own quota and overage line, and unused calls cannot pay for chats.
* Bad, because month-end overage is post-paid: Bangladeshi wallet billing has no saved-card pull, so overage is a debt
  to chase.

### 3. One prepaid action token with product tiers (chosen)

* Good, because one balance covers every product and action, prepaid, with Pay as you go and plans.
* Good, because the plan table can still say "≈ 1,000 AI chats and 50 calls" as an equivalent.
* Neutral, because merchants learn one unit (familiar: ChattyFly sells "Tk 1 = 10 credits").
* Bad, because tokens need legal care (not money, D-587) and deferred-revenue accounting.

### 4. Post-paid metering

* Good, because nothing to buy in advance.
* Bad, because collection risk and surprise bills; no wallet pull in Bangladesh; conflicts with D-1124's "prepaid".

## More Information

* Prices, market research with dated sources, worked examples and open questions: [pricing.md](../product/pricing.md)
  (v2); the catalogue: [pricing-v2.json](../product/pricing-v2.json).
* Builds on [ADR-0026 §5](0026-alpha-on-production-and-sovereign-stack.md) (per-module billing),
  [ADR-0007](0007-money-integer-minor-units.md) (integer minor units), [ADR-0008](0008-immutable-double-entry-ledger.md)
  (immutable ledgers), [ADR-0003](0003-postgres-schema-per-module-forced-rls.md) (forced RLS),
  [ADR-0021](0021-payment-providers.md) (rails), [ADR-0022](0022-tax-per-market-country-locked.md) (tax).
* Decisions: D-1124, D-1121, D-1123, D-587, D-746, D-1315, D-1058, D-1059, D-1060, D-1084, D-1104.
* **Counsel items** (must close before `enforce` with real money):
  * CF-T1: expiry of prepaid tokens (365-day packs, 90-day welcome grant) under the Australian Consumer Law and
    Bangladeshi consumer law, for business customers.
  * CF-T2: time of supply of prepaid tokens for Bangladeshi VAT; whether tokens are "vouchers" under GST Division 100.
  * CF-T3: tokens stay outside e-money / stored-value rules (Bangladesh Bank payment-systems rules; ASIC non-cash payment
    facilities) because they pay only the issuer for its own services and cannot be transferred or redeemed.
  * CF-T4: the merchant terms (P1-19) state the token rules: non-transferable, no cash value, expiry, refunds.
* Revisit when: the founders change the prices (an unapproved edit makes the catalogue a proposal again); a telephony trunk or SMS
  aggregator quote changes the per-action cost by more than 25 %; Meta changes the WhatsApp rate card (next possible
  2027-01-01); the AI scorecard (D-1125) picks a model whose cost per chat exceeds Tk 0.30.
