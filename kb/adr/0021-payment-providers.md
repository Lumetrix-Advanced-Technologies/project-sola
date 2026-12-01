---
status: "proposed"
date: 2026-12-01
decision-makers: ["Founders (the SOLA team)", "Platform architect"]
consulted: ["Shield lead (wallet adapters)", "Books lead", "Checkout lead", "Ops lead", "Counsel (open items in section More Information)"]
informed: ["All engineers", "Product", "Finance"]
supersedes: []
superseded-by: ""
tags: [payments, billing, integrations, stripe, bkash, cards, pci, books, ops, country-packs]
---

# ADR-0021: Market-based payment rails — bKash in Bangladesh, international processors elsewhere — behind one payment-provider port, with a `billing` module for platform subscriptions

## Context and Problem Statement

After Genesis v0.1 the founders asked (2026-12-01) for Sola to take payments through **Stripe, bKash, Visa and Mastercard**, and
then settled the shape of it:

* **Both money flows are required.**
  * **Flow A, platform billing:** a merchant pays **Sola** for its subscription (merchant → Sola).
  * **Flow B, checkout payments:** a shopper pays the **merchant** at checkout, for prepaid orders and advance fees
    (shopper → merchant). The merchant is the merchant of record; Sola never holds the money.
* **Payment rails follow the market:** **Sola is local in Bangladesh via bKash**, and **international for the rest of the world via
  other payment gateways / processors** — Stripe first, more processors as country packs (ADR-0019) open new markets.
* **One team, two settlement accounts.** Sola is built and run by one SOLA team. For legal and settlement purposes the team's
  **bKash merchant account is held by patiHash** (Bangladesh) and the team's **Stripe account is held by Lumetrix** (Australia).
  Entity names matter only for which account settles which money, who issues the tax invoice, and tax — nowhere else.

Constraints:

* Stripe does not onboard Bangladesh-registered businesses (Bangladesh is absent from Stripe's supported-countries list; Stripe
  reportedly added only payouts *to* Bangladeshi bank accounts in 2026, which does not make a Bangladeshi business an eligible
  account holder — re-verify at acceptance, see References). Bangladeshi merchants and shoppers are therefore served by bKash,
  which is also where Bangladeshi social commerce already pays (alongside cash on delivery).
* Visa and Mastercard are card networks, not integrations: Sola accepts them **through processors** (Stripe for the international
  rail) using provider-hosted pages or fields, never by handling card numbers.

What exists today (Genesis v0.1):

* `internal/integrations/wallet` is a **mobile-wallet kind shaped around bKash and Nagad advance fees**: create, execute, query
  and refund a payment; callbacks are unsigned, so shield pulls to verify (D-057). The bKash tokenized-checkout adapter
  (v1.2.0-beta) is built and tested against fakes only. It has no authorise / capture / void, no webhook signature scheme, no
  3-D Secure, no settlement or fee model and no notion of a provider-held customer.
* shield owns advance payments (`shield.advance_payments`, `shield.wallet_payments`); books posts them as customer advances
  (D-051). There is **no module that bills a tenant**: `platform.tenants.plan` is a label an operator edits in ops.
* Money is `*_minor` + ISO-4217 (ADR-0007); books supports foreign-currency documents with a fixed rate (D-106); the ledger is
  immutable (ADR-0008); integrations are ports with simulators first (ADR-0012); credentials are masked tenant settings
  (BUG-0201 fixed); modules can be killed per tenant (D-059, D-064); provider availability per country belongs to country packs
  (ADR-0019).

How should Sola structure wallet and card payments for both flows, per market, without becoming a card-data handler, a payment
facilitator or a single-provider product?

## Decision Drivers

* **Market fit first:** Bangladesh pays with bKash (and cash on delivery); international merchants and shoppers expect cards and
  regional methods through established processors.
* **Cards are in scope but card data is not.** Sola must never receive, log or store a card number, CVV or track data
  (PCI DSS scope: SAQ A target).
* **Two money flows with different merchants of record** (Sola vs the merchant) and different credentials (the team's own
  platform accounts vs each merchant's own accounts).
* **A Bangladesh merchant cannot hold a Stripe account**, so the international rail cannot be the Bangladesh rail.
* **Reuse before rebuild:** the bKash tokenized adapter, the integration hub, simulators, masked settings, the ops control plane,
  country packs and the ledger already exist.
* **Correctness under at-least-once delivery:** provider webhooks arrive twice, late or forged; payment state must follow the
  provider's authoritative record (D-057) and posting must be idempotent (ADR-0005).
* **Multi-currency:** BDT on the Bangladesh rail; USD / AUD / local currencies on the international rail.
* **Operability:** an operator must be able to enable a provider per tenant, see masked credentials and stop one provider fast
  (kill switch) without a deploy.
* **No legal assertions in code or docs without counsel:** several questions are open (section More Information).

## Considered Options

*Integration shape*

* **S1.** Extend the `wallet` kind (add card verbs, Stripe adapter).
* **S2.** A new **`payment` integration kind** with a general **`payments.Provider` port** (authorise / capture / refund / void,
  webhook verification, idempotency, redirect or client-secret next actions, settlement reports); `wallet` stays for shield's
  advance fee until it is migrated.
* **S3.** Call the Stripe SDK directly from `checkout` and a new `billing` module.

*Card scope*

* **C1.** Hosted pages or provider-hosted fields only (redirect or iframe), tokens and provider ids stored (SAQ A).
* **C2.** Sola's own card form posting to Sola's API, then to the provider (SAQ D).

*Topology (which rail serves which market, which account takes the money)*

* **T1. Market-based rails (founders' decision).** The tenant's **country pack selects the rail**.
  *Bangladesh:* bKash for both flows — Flow A into the team's bKash merchant account (patiHash), Flow B into each merchant's own
  bKash merchant account; cash on delivery stays the default checkout method.
  *International:* Flow A through Stripe Billing on the team's Stripe account (Lumetrix); Flow B through Stripe Connect accounts
  of merchants incorporated in Stripe-supported countries, with further processors added per country pack.
* **T2.** One Stripe account collects for everyone, Stripe Connect for all merchants, Sola pays merchants out.
* **T3.** Sola (or a Sola subsidiary) collects shopper payments for all merchants and settles to them (payment aggregator).
* **T4.** T1 plus a Bangladesh card gateway (SSLCommerz, ShurjoPay, aamarPay or a bank acquirer) at launch for BDT Visa /
  Mastercard.

## Decision Outcome

Chosen (proposed): **S2 + C1 + T1**.

1. **A new integration kind `payment`** (`internal/integrations/payment`, port `payments.Provider`) next to `courier`, `wallet`,
   `telephony`, `channel`, `ads`, `brain`. It follows ADR-0012: a deterministic simulator is the default in dev and test; live
   adapters are registered in `init()`; `SOLA_INTEGRATIONS_MODE=simulator` never constructs a live client. Adapters declare
   **capabilities** (`auth_capture`, `recurring`, `three_ds`, `refund_partial`, currencies, minor-unit exponent) so callers
   degrade instead of branching on provider names.
2. **Port surface** (all calls carry an idempotency key `sola:<tenant>:<purpose>:<ref>:<attempt>[:<op>]`):
   `CreatePayment` (returns a **next action**: hosted redirect URL, client secret or `none`), `Authorise` / `Capture` (partial and
   full), `Void`, `Refund` (partial and full), `Retrieve` (the pull that verifies state), `ParseWebhook` (**signature verified
   before anything is parsed**; unsigned providers return a hint to pull, D-057), `ListSettlements` (payout reports with fees),
   and for Flow A `CreateCustomer`, `CreateSubscription` / `CancelSubscription` where `recurring` is supported.
   **3-D Secure** is handled by the provider's hosted flow: the port reports `requires_action` and the next action URL; Sola
   never implements the challenge.
3. **Rail selection by country pack (ADR-0019).** Each country pack declares its payment providers and defaults
   (`BD`: `bkash` + cash on delivery; international packs: `stripe` first, others as they are added). A tenant can only enable
   providers its country pack offers; ops can override per tenant. Business modules ask the port for "a provider for this tenant
   and purpose", never for a provider by name.
4. **bKash is re-homed, not rewritten:** a `payment` adapter `bkash` wraps the existing tokenized-checkout client (token grant,
   create, execute, query, refund) and advertises `auth_capture = false`; the unsigned callback keeps pull-to-verify. The
   `wallet` kind and shield's advance-fee flow keep working unchanged until shield migrates (a later change, own PR).
5. **Two new modules**, both behind the manifest, ops control plane and kill switches:
   * **`payments`** (core tier, depends on `identity`, `books`): Flow B. Owns payment attempts, refunds, settlements, disputes and
     the provider webhook ingress (`/hooks/payments/{provider}`). Provides `contracts.Payments` to `checkout` (prepaid orders),
     `shield` (advance fees, later) and `sales` (refunds). Uses **per-tenant, merchant-owned credentials**: the merchant is the
     merchant of record and the money goes straight to the merchant's account.
   * **`billing`** (platform tier, depends on `identity`, the `payments.Provider` port, `ops`): Flow A. Owns plans,
     subscriptions, platform invoices, dunning and entitlements. Uses the **team's platform-level credentials** (global settings
     layer, secret, ops-managed): the bKash merchant account for Bangladesh, the Stripe account internationally. It maps
     subscription state onto `platform.tenants.plan` / `status` through ops actions, so non-payment ends in the existing
     `tenant_suspended` path, never in an ad-hoc check.
6. **Flow A (merchant → Sola):**
   * **Bangladesh merchants** pay their subscription by **bKash** into the team's bKash merchant account (held by patiHash).
     `billing` issues a BDT invoice with a bKash payment link and runs its own dunning schedule (`sola_managed`). Whether
     renewals can be charged automatically through a bKash agreement or need a pay link each cycle is confirmed with bKash
     before build (capability flag `recurring` on the adapter).
   * **International merchants** pay by Visa / Mastercard (and other methods Stripe offers in their market) through **Stripe
     Billing** on the team's Stripe account (held by Lumetrix). Stripe handles SCA, proration, the customer portal and, if
     enabled, tax; `billing` mirrors state from **verified webhooks** and never trusts a client redirect (`provider_managed`).
   * One `subscriptions` view hides the two collection methods. Which account's legal entity issues the tax invoice follows the
     rail and is a counsel item.
7. **Flow B (shopper → merchant):**
   * **Bangladesh merchants** connect **their own bKash merchant account** (existing adapter); cash on delivery remains the
     default, and shield's advance fee keeps using bKash. **No card payments for Bangladeshi shoppers at launch** — a deliberate
     choice; a Bangladesh card gateway can be added later as one more adapter behind the same port without redesign (T4 kept
     as a future option).
   * **International merchants** (incorporated in Stripe-supported countries) connect through **Stripe Connect** (their own
     connected account; Sola takes no custody). Further processors are added per country pack.
8. **Cards: SAQ A only.** Card entry happens on a provider-hosted page or in provider-hosted fields. Sola stores only provider ids,
   brand, last four digits and expiry month and year for display. A "pay by card" button always leaves `apps/checkout` for the
   provider page or mounts the provider's iframe.
9. **Settlement and fees post to books** through events, never by `payments` writing the ledger:
   `payments.payment.captured` posts Dr gateway clearing (per provider) / Cr customer advance or AR; `payments.settlement.recorded`
   posts Dr bank, Dr payment-gateway fees, Dr / Cr FX difference / Cr gateway clearing; refunds and chargebacks reverse through
   credit notes or reversal entries (ADR-0008). Posting keys are `(payments, <settlement or attempt id>:<step>)` (idempotent).
   Foreign-currency captures keep the presentment currency and the provider-reported settlement rate on the attempt
   (ADR-0007, D-106).
10. **Ops controls (ADR-0014):** per-tenant provider enablement (`providers.enabled` setting, validated against the tenant's
    country pack), credentials as masked secrets (presence only in `GET /ops/v1/integrations`), a per-provider **kill switch
    flag** (`payments.provider.<name>.enabled`, global and per tenant) that makes `CreatePayment` return 503
    `provider_disabled` while verified webhooks keep persisting, the module kill switches (D-064), actions
    `payments.reconcile_provider`, `payments.replay_webhook`, `billing.sync_subscription`, a **test / live mode badge** and an
    auto-draft incident when a provider's error rate crosses a threshold.

```mermaid
flowchart LR
    subgraph bd["Bangladesh rail (country pack BD)"]
        bdA["Flow A: merchant pays Sola<br/>bKash into the team's<br/>bKash merchant account"]
        bdB["Flow B: shopper pays merchant<br/>merchant's own bKash<br/>plus cash on delivery"]
    end
    subgraph intl["International rail (other country packs)"]
        inA["Flow A: merchant pays Sola<br/>Stripe Billing on the<br/>team's Stripe account"]
        inB["Flow B: shopper pays merchant<br/>Stripe Connect and further<br/>processors per country"]
    end
    billing["billing module<br/>plans, subscriptions, dunning"]
    payments["payments module<br/>attempts, refunds, settlements"]
    port["payments.Provider port<br/>integration kind payment<br/>simulator by default"]
    pack["country pack<br/>selects the rail"]
    books["books<br/>clearing, fees, FX, refunds"]
    ops["ops control plane<br/>enablement, masked credentials, kill switch"]
    billing --> port
    payments --> port
    pack --> port
    port --> bdA
    port --> bdB
    port --> inA
    port --> inB
    payments -->|"events"| books
    billing -->|"entitlements"| ops
    ops -.-> port
```

```mermaid
stateDiagram-v2
    [*] --> created
    created --> requires_action: hosted redirect or 3-D Secure
    created --> authorised: auth only
    created --> captured: sale
    requires_action --> authorised
    requires_action --> captured
    requires_action --> failed
    requires_action --> expired
    authorised --> captured
    authorised --> voided
    authorised --> expired
    captured --> partially_refunded
    captured --> refunded
    partially_refunded --> refunded
    captured --> disputed
    disputed --> captured: dispute won
    disputed --> refunded: dispute lost
    failed --> [*]
    expired --> [*]
    voided --> [*]
    refunded --> [*]
```

```mermaid
sequenceDiagram
    autonumber
    participant P as Provider (bKash, Stripe)
    participant H as /hooks/payments/{provider}
    participant PM as payments module
    participant DB as Postgres (one transaction)
    participant BK as books (consumer)
    P->>H: webhook (signature or hint)
    H->>H: verify signature, timestamp tolerance, replay window
    H->>PM: provider event id, raw body
    PM->>P: Retrieve (pull-to-verify when unsigned or weakly signed)
    PM->>DB: insert webhook_events (unique provider event id), update attempt, outbox payments.payment.captured
    H-->>P: 200 (persisted)
    DB-->>BK: event via outbox and NATS
    BK->>BK: post idempotently Dr clearing / Cr customer advance
```

### Consequences

* Good, because each market gets the rail it already uses: bKash (and cash on delivery) in Bangladesh, cards and regional
  methods through established processors elsewhere.
* Good, because one port serves bKash, Stripe Billing and Stripe Connect, and every further processor or market is one adapter
  plus a country-pack entry.
* Good, because Sola stays out of card data (SAQ A) and out of the money flow for Flow B (no custody, no aggregator licence).
* Good, because the existing bKash adapter, simulators, masked settings, kill switches, country packs and ledger are reused.
* Good, because the Bangladesh rail avoids cross-border card payments by Bangladeshi merchants to a foreign account.
* Bad, because Bangladeshi shoppers cannot pay by card at launch; acceptable because cash on delivery and bKash dominate the
  market, and reversible with one adapter (T4).
* Bad, because two new modules (`payments`, `billing`) widen the contract (§4 module list, §8 integration kinds); this ADR
  must be **accepted** before either lands, and the contract header requires it.
* Bad, because **two subscription collection paths** (bKash invoices with Sola-run dunning, Stripe Billing) means two dunning
  behaviours and a mapping layer.
* Bad, because the team's revenue settles into two accounts in two countries (bKash → patiHash, Stripe → Lumetrix); reporting,
  tax invoicing and the internal arrangement between them need counsel and finance work.
* Bad, because chargebacks and disputes (international cards) are new states and a new ops workload; `disputed` must be
  handled in books and pulse.
* Neutral, because shield's advance fee migrates to `payments` later; until then two code paths exist for bKash.

### Confirmation

* **Simulator contract tests** per adapter in `internal/integrations/payment/*_test.go` run in CI with
  `SOLA_INTEGRATIONS_MODE=simulator`; a hub test asserts that simulator mode never constructs a live Stripe or bKash client.
* **Rail selection tests:** a BD tenant can enable only country-pack-BD providers (bkash); an international tenant cannot
  enable bkash unless its pack offers it; ops overrides are audited.
* **Webhook verification tests** use the providers' published algorithms and recorded, scrubbed fixtures: Stripe `Stripe-Signature`
  (HMAC-SHA256 over timestamp and body, tolerance window, replay rejection), bKash pull-to-verify on a forged callback (D-057).
  A forged or replayed webhook changes no state (negative test per adapter).
* **No card data:** a CI test scans `apps/*/src` for card inputs (`autocomplete="cc-*"`, `name="card*"`), a Go test asserts
  that request and response logging drops any value passing a Luhn check, and ops settings schemas reject card-like values.
* **Ledger property test:** for any sequence of capture, partial refund, chargeback and settlement events, the gateway clearing
  account nets to zero after payout and every entry balances (ADR-0008); duplicate events post once.
* **Ops end to end:** disabling a provider per tenant returns 503 `provider_disabled` for new payments, existing attempts finish
  through verified webhooks, and the credential value is never returned by any `/ops/v1` route (masked test, as BUG-0201).
* **Review checklist item** (README §5): any new provider adapter lists its capabilities, signature scheme, idempotency header,
  settlement report format and the country packs that offer it.
* **Gate before live traffic:** a sandbox run per adapter (bKash sandbox, Stripe test mode) is recorded in the logbook; none
  exists today for any live adapter.

## Pros and Cons of the Options

### S1. Extend the `wallet` kind

* Good, because it is the smallest change and bKash already lives there.
* Bad, because `wallet` is advance-fee-shaped (create, execute, query, refund) and lacks authorise / capture / void, signatures,
  settlement and customers; bolting those on makes bKash code carry card concepts and vice versa.
* Bad, because Flow A needs subscriptions, which no wallet concept models.

### S2. New `payment` kind and `payments.Provider` port (chosen)

* Good, because it models cards and wallets with capability flags, and keeps `wallet` stable while shield migrates.
* Good, because it follows ADR-0012 exactly (simulator first, live adapters in `init()`).
* Bad, because it adds a kind and two modules to maintain; the bKash path temporarily exists twice.

### S3. Stripe SDK called directly from modules

* Good, because it is the fastest first demo.
* Bad, because it couples business modules to one vendor, is untestable offline, breaks ADR-0012 and cannot serve the bKash rail.

### C1. Hosted pages or provider-hosted fields (chosen)

* Good, because Sola's PCI scope stays at SAQ A and no card number touches Sola.
* Bad, because checkout styling is limited to what the provider allows, and the shopper leaves `apps/checkout` for a moment.

### C2. Own card form

* Good, because full control of the experience.
* Bad, because it brings Sola into SAQ D scope (network segmentation, quarterly scans, key management, annual assessment) and makes
  every log line a liability. Rejected.

### T1. Market-based rails (chosen — founders' decision of 2026-12-01)

| Aspect | Assessment |
|---|---|
| Bangladesh (core market) | bKash for subscriptions and checkout, cash on delivery stays the default; no Stripe needed; no cross-border card payment by BD merchants. |
| International | Stripe Billing for subscriptions on the team's Stripe account; Stripe Connect for merchants in supported countries; more processors per country pack. |
| Money custody | None for Flow B (each merchant's own account). Flow A settles into the team's two accounts by rail. |
| Merchant of record | Flow A: the SOLA team via the account of the rail (bKash → patiHash, Stripe → Lumetrix); Flow B: the merchant. |
| Cost of change | Adding a market or processor is one adapter plus a country-pack entry. |

### T2. One Stripe account with Connect for all merchants

* Good, because one integration and one payout model.
* Bad, because **Bangladesh-registered merchants cannot be onboarded to Stripe**, so it excludes the core market. Rejected.

### T3. Sola collects and settles (aggregator)

* Good, because one checkout for everything and a fee model Sola controls.
* Bad, because holding merchant funds probably needs a payment-service licence (Bangladesh Bank and others) and creates
  settlement, AML and chargeback liability Sola cannot carry in H1 (counsel). Rejected for now; revisit with a licensed partner.

### T4. T1 plus a Bangladesh card gateway at launch

* Good, because Bangladeshi shoppers with Visa / Mastercard could prepay by card.
* Bad, because it adds a gateway contract, an adapter, reconciliation and support load for a small share of Bangladeshi social
  commerce payments, where cash on delivery and bKash dominate. **Not chosen for launch** (founders' decision); kept as a future
  adapter behind the same port.

## More Information

**Settled by the founders (2026-12-01):** both flows are required; Bangladesh is served via bKash and the rest of the world via
international gateways / processors; the team's bKash merchant account is held by patiHash and the team's Stripe account by
Lumetrix; patiHash and Lumetrix together are the SOLA team.

**Open items for counsel** (this ADR asserts no legal conclusion on any of them; each blocks acceptance of the part it names):

1. **Indirect tax on cross-border digital services:** for the international rail, Australian GST on supplies invoiced through
   the Stripe account (Lumetrix) to customers outside Australia, and the customer-country VAT / GST rules; for the Bangladesh
   rail, Bangladesh VAT and the Mushak forms for subscriptions invoiced through the bKash account (patiHash). Who issues which tax
   invoice per rail.
2. **How the team's revenue across the two accounts is attributed, shared and reported** (bKash → patiHash, Stripe → Lumetrix),
   and whether the Stripe account's entity acting as merchant of record suits Stripe's terms for the international customer mix.
3. **bKash merchant account terms** for subscription collection (recurring / agreement-based charging, settlement times, fees)
   and for platforms whose merchants connect their own bKash accounts.
4. **Payment-service licensing** if Sola ever holds, routes or settles merchant funds (T3), and the position of a platform that only
   links merchants to licensed providers.
5. **Card-scheme and PCI obligations** of Sola as a platform that never touches card data (confirm SAQ A applicability with a QSA)
   and the data-protection treatment of customer and token identifiers (PDPO programme, roadmap H1).
6. **Chargeback and dispute liability** between Sola, the merchant and the provider in Flow B; terms of service changes.

**Staged plan (proposed, not a commitment):** (0) `payment` kind, simulator, `payments.Provider` port, country-pack provider
lists and contract tests; (1) bKash adapter re-homed; `billing` with the Bangladesh bKash invoice flow and Stripe Billing in
test mode, both behind flags; `payments` for prepaid orders with merchants' own bKash; (2) Stripe Connect for international
merchants in supported countries; (3) further international processors per country pack; (4) migrate shield advance fees to
`payments`, retire the `wallet` kind. A Bangladesh card gateway (T4) is added only on a later founders' decision. Nothing is
enabled in production before the sandbox runs in Confirmation and the counsel items above are closed for that path.

**Related:** [ADR-0007](0007-money-integer-minor-units.md), [ADR-0008](0008-immutable-double-entry-ledger.md),
[ADR-0010](0010-phone-pseudonymisation-hmac.md), [ADR-0012](0012-integration-ports-and-simulators.md),
[ADR-0014](0014-manifest-driven-ops-control-plane.md), [ADR-0019](0019-country-packs.md) (rails are selected by country
pack), [security.md](../architecture/security.md) §4 (webhook verification), decision-log D-050, D-051, D-057,
D-059, D-064, D-106; BUG-0201 (masked secrets); [overview.md](../architecture/overview.md) §10.4 (live versus simulated
adapters); [roadmap](../product/roadmap.md) Payments item.

**References (re-verify at acceptance):** Stripe's supported-countries list
([stripe.com/global](https://stripe.com/global), [feature availability by country](https://support.stripe.com/questions/stripe-feature-availability-by-country));
bKash tokenized checkout (already implemented in `internal/integrations/wallet/bkash.go`).

**Revisit when:** Stripe adds Bangladesh as a business country, the founders decide to offer card payments to Bangladeshi
shoppers (T4), a licensed aggregator partner appears (T3), or a new market needs a processor Stripe does not cover.
