---
status: "accepted"
date: 2026-12-01
accepted: 2026-12-01
decision-makers: ["Founders (the Owletly team)", "Platform architect"]
consulted: ["Shield lead (wallet adapters)", "Books lead", "Checkout lead", "Ops lead", "Counsel (open items in section More Information)"]
informed: ["All engineers", "Product", "Finance"]
supersedes: []
superseded-by: ""
tags: [payments, billing, integrations, stripe, bkash, nagad, sslcommerz, cards, pci, books, ops, country-packs, contingency]
---

# ADR-0021: Market-based payment rails — bKash in Bangladesh, international processors elsewhere — behind one payment-provider port, with a `billing` module for platform subscriptions

> **Naming note (2026-12-04).** Written before the product was named Owletly ([ADR-0023](0023-rebrand-to-owletly.md), D-661 to D-664). Names and identifiers in this record were updated mechanically by the full rename ([ADR-0024](0024-full-rename-to-owletly.md), D-738); nothing else was edited. Older product names such as "Owletly books" or "Owletly closer" map to owlERP, owlKEEPER and the rest (glossary).

> **Ownership note (2026-12-22, D-1675, [ADR-0028](0028-lumetrix-sole-owner.md)).** This record describes two holders — patiHash
> (the bKash and Nagad merchant accounts, the Bangladesh rail's issuer) and Lumetrix (the Stripe account). Since 2026-12-22
> **Lumetrix is Owletly's sole owner, seller of record and invoice issuer in every market**; patiHash is no longer a holder, seller or
> issuer, and the bKash, Nagad and Stripe accounts are settlement accounts of the one holder `lumetrix` (the revenue report's
> `by_holder` is one row per currency; billing `TestRevenueHasOneHolder`). Every invoice and credit note on every rail names
> Lumetrix as the seller, with its ABN once recorded (billing setting `issuer`); a Bangladesh-registered collection agent, if a
> wallet ever requires one, is a legal line on Bangladesh invoices and credit notes (billing setting `bd_collection_agent`), never a
> party in the product. The rails, providers, flows and counsel items below stand; read every "patiHash" as "Lumetrix (through its
> Bangladesh settlement accounts)". Nothing else in this record was edited.

## Context and Problem Statement

After Genesis v0.1 the founders asked (2026-12-01) for Owletly to take payments through **Stripe, bKash, Visa and Mastercard**, and
then settled the shape of it:

* **Both money flows are required.**
  * **Flow A, platform billing:** a merchant pays **Owletly** for its subscription (merchant → Owletly).
  * **Flow B, checkout payments:** a shopper pays the **merchant** at checkout, for prepaid orders and advance fees
    (shopper → merchant). The merchant is the merchant of record; Owletly never holds the money.
* **Payment rails follow the market:** **Owletly is local in Bangladesh via bKash**, and **international for the rest of the world via
  other payment gateways / processors** — Stripe first, more processors as country packs (ADR-0019) open new markets.
* **One team, two settlement accounts.** Owletly is built and run by one Owletly team. For legal and settlement purposes the team's
  **bKash merchant account is held by patiHash** (Bangladesh) and the team's **Stripe account is held by Lumetrix** (Australia).
  Entity names matter only for which account settles which money, who issues the tax invoice, and tax — nowhere else.

Constraints:

* Stripe does not onboard Bangladesh-registered businesses (Bangladesh is absent from Stripe's supported-countries list; Stripe
  reportedly added only payouts *to* Bangladeshi bank accounts in 2026, which does not make a Bangladeshi business an eligible
  account holder — re-verify at acceptance, see References). Bangladeshi merchants and shoppers are therefore served by bKash,
  which is also where Bangladeshi social commerce already pays (alongside cash on delivery).
* Visa and Mastercard are card networks, not integrations: Owletly accepts them **through processors** (Stripe for the international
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

How should Owletly structure wallet and card payments for both flows, per market, without becoming a card-data handler, a payment
facilitator or a single-provider product?

## Decision Drivers

* **Market fit first:** Bangladesh pays with bKash (and cash on delivery); international merchants and shoppers expect cards and
  regional methods through established processors.
* **Cards are in scope but card data is not.** Owletly must never receive, log or store a card number, CVV or track data
  (PCI DSS scope: SAQ A target).
* **Two money flows with different merchants of record** (Owletly vs the merchant) and different credentials (the team's own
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
* **C2.** Owletly's own card form posting to Owletly's API, then to the provider (SAQ D).

*Topology (which rail serves which market, which account takes the money)*

* **T1. Market-based rails (founders' decision).** The tenant's **country pack selects the rail**.
  *Bangladesh:* bKash for both flows — Flow A into the team's bKash merchant account (patiHash), Flow B into each merchant's own
  bKash merchant account; cash on delivery stays the default checkout method.
  *International:* Flow A through Stripe Billing on the team's Stripe account (Lumetrix); Flow B through Stripe Connect accounts
  of merchants incorporated in Stripe-supported countries, with further processors added per country pack.
* **T2.** One Stripe account collects for everyone, Stripe Connect for all merchants, Owletly pays merchants out.
* **T3.** Owletly (or an Owletly subsidiary) collects shopper payments for all merchants and settles to them (payment aggregator).
* **T4.** T1 plus a Bangladesh card gateway (SSLCommerz, ShurjoPay, aamarPay or a bank acquirer) at launch for BDT Visa /
  Mastercard.

## Decision Outcome

Chosen: **S2 + C1 + T1**. *Accepted 2026-12-01 by the founders for implementation in simulator and provider test modes. Enabling live traffic on a rail stays gated on the counsel items for that rail (More Information) and on the sandbox runs in Confirmation.*

1. **A new integration kind `payment`** (`internal/integrations/payment`, port `payments.Provider`) next to `courier`, `wallet`,
   `telephony`, `channel`, `ads`, `brain`. It follows ADR-0012: a deterministic simulator is the default in dev and test; live
   adapters are registered in `init()`; `OWLETLY_INTEGRATIONS_MODE=simulator` never constructs a live client. Adapters declare
   **capabilities** (`auth_capture`, `recurring`, `three_ds`, `refund_partial`, currencies, minor-unit exponent) so callers
   degrade instead of branching on provider names.
2. **Port surface** (all calls carry an idempotency key `owletly:<tenant>:<purpose>:<ref>:<attempt>[:<op>]`):
   `CreatePayment` (returns a **next action**: hosted redirect URL, client secret or `none`), `Authorise` / `Capture` (partial and
   full), `Void`, `Refund` (partial and full), `Retrieve` (the pull that verifies state), `ParseWebhook` (**signature verified
   before anything is parsed**; unsigned providers return a hint to pull, D-057), `ListSettlements` (payout reports with fees),
   and for Flow A `CreateCustomer`, `CreateSubscription` / `CancelSubscription` where `recurring` is supported.
   **3-D Secure** is handled by the provider's hosted flow: the port reports `requires_action` and the next action URL; Owletly
   never implements the challenge.
3. **Rail selection by country pack (ADR-0019).** Each country pack declares its payment providers and defaults
   (`BD`: `bkash` + cash on delivery; international packs: `stripe` first, others as they are added). A tenant can only enable
   providers its country pack offers; ops can override per tenant. Business modules ask the port for "a provider for this tenant
   and purpose", never for a provider by name.
   *(Note 2026-12-18, BUG-0481: "ops can override per tenant" is built as the founders' default — an override only narrows what the
   tenant's pack offers, with a required reason, audited, shown to ops and the merchant, cleared back to the pack; it never adds a
   provider the pack does not offer. Implementation status below.)*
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
6. **Flow A (merchant → Owletly):**
   * **Bangladesh merchants** pay their subscription by **bKash** into the team's bKash merchant account (held by patiHash).
     `billing` issues a BDT invoice with a bKash payment link and runs its own dunning schedule (`owletly_managed`). Whether
     renewals can be charged automatically through a bKash agreement or need a pay link each cycle is confirmed with bKash
     before build (capability flag `recurring` on the adapter). *(Corrected 2026-12-12, BUG-0500: a bKash agreement, that is
     tokenized checkout with agreement, still sends the payer to a bKash page for their PIN on every payment, so it is not
     automatic charging. Automatic renewal needs bKash's separate **Subscription Payment** (fixed amount and cycle, debited and
     retried by bKash) or **Direct Charge** product, enabled by bKash on the team's account
     ([legal §3.2–3.3](../legal/bangladesh-payments-and-bkash.md)). The collection modes are `pay_link_per_cycle` (built,
     the default), `agreement_pin_each_cycle` and `auto_debit_fixed` (neither built); the bKash adapter keeps
     `recurring: false`.)*
   * **International merchants** pay by Visa / Mastercard (and other methods Stripe offers in their market) through **Stripe
     Billing** on the team's Stripe account (held by Lumetrix). Stripe handles SCA, proration, the customer portal and, if
     enabled, tax; `billing` mirrors state from **verified webhooks** and never trusts a client redirect (`provider_managed`).
   * One `subscriptions` view hides the two collection methods. Which account's legal entity issues the tax invoice follows the
     rail and is a counsel item.
7. **Flow B (shopper → merchant):**
   * **Bangladesh merchants** connect **their own bKash merchant account** (existing adapter); cash on delivery remains the
     default, and shield's advance fee keeps using bKash. **No card payments for Bangladeshi shoppers at launch** — a deliberate
     choice; a Bangladesh card gateway can be added later as one more adapter behind the same port without redesign (T4 kept
     as a future option). *(2026-12-03: built, **dormant**, as the Bangladesh card contingency — see the v0.4 implementation note.)*
   * **International merchants** (incorporated in Stripe-supported countries) connect through **Stripe Connect** (their own
     connected account; Owletly takes no custody). Further processors are added per country pack.
8. **Cards: SAQ A only.** Card entry happens on a provider-hosted page or in provider-hosted fields. Owletly stores only provider ids,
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
        bdA["Flow A: merchant pays Owletly<br/>bKash into the team's<br/>bKash merchant account"]
        bdB["Flow B: shopper pays merchant<br/>merchant's own bKash<br/>plus cash on delivery"]
    end
    subgraph intl["International rail (other country packs)"]
        inA["Flow A: merchant pays Owletly<br/>Stripe Billing on the<br/>team's Stripe account"]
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
* Good, because Owletly stays out of card data (SAQ A) and out of the money flow for Flow B (no custody, no aggregator licence).
* Good, because the existing bKash adapter, simulators, masked settings, kill switches, country packs and ledger are reused.
* Good, because the Bangladesh rail avoids cross-border card payments by Bangladeshi merchants to a foreign account.
* Bad, because Bangladeshi shoppers cannot pay by card at launch; acceptable because cash on delivery and bKash dominate the
  market, and reversible with one adapter (T4).
* Bad, because two new modules (`payments`, `billing`) widen the contract (§4 module list, §8 integration kinds); this ADR
  must be **accepted** before either lands, and the contract header requires it.
* Bad, because **two subscription collection paths** (bKash invoices with Owletly-run dunning, Stripe Billing) means two dunning
  behaviours and a mapping layer.
* Bad, because the team's revenue settles into two accounts in two countries (bKash → patiHash, Stripe → Lumetrix); reporting,
  tax invoicing and the internal arrangement between them need counsel and finance work.
* Bad, because chargebacks and disputes (international cards) are new states and a new ops workload; `disputed` must be
  handled in books and pulse.
* Neutral, because shield's advance fee migrates to `payments` later; until then two code paths exist for bKash.

### Confirmation

* **Simulator contract tests** per adapter in `internal/integrations/payment/*_test.go` run in CI with
  `OWLETLY_INTEGRATIONS_MODE=simulator`; a hub test asserts that simulator mode never constructs a live Stripe or bKash client.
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

#### Implementation status (2026-12-02)

*A dated status note. It records which Confirmation items the code and tests now prove; it does not change the decision. Counsel gating and the live-traffic
gate are unchanged.* Evidence lives in `services/core` (paths relative to `internal/`) and `apps/checkout`; the payments, billing, integrations and country-pack
packages were run green on 2026-12-02 (`go test -count=1 -p 2`, database tests included). There is **no CI pipeline in the repository yet**, so "runs in CI"
below means "runs in `make test`".

| Confirmation item | Status | Evidence and caveats |
|---|---|---|
| Simulator contract tests per adapter; a hub test that simulator mode never constructs a live Stripe or bKash client | **Proven** | `integrations/payment/simulator_test.go`, `bkash_test.go`, `stripe_test.go`, `provider_test.go`, `signature_test.go` (33 tests); `integrations/payment_hub_test.go` `TestHubPaymentSimulatorModeNeverBuildsLiveClients` (a spy "live" adapter is never built in simulator mode) |
| Rail selection: a BD tenant enables only pack-BD providers; an international tenant cannot enable bKash | **Proven** | `modules/payments/flow_test.go` `TestRailsFollowTheCountryPack` (422 `provider_unavailable`, `not_in_country_pack`); `platform/countrypack/countrypack_test.go`; `modules/checkout/online_test.go` `TestPaymentChoicesFollowTheCountryPack` (no card choice in Bangladesh); `modules/identity/me_pack_test.go` |
| "Ops overrides are audited" | **Partly; differs from the text** | Merchant settings writes and enable / disable are audited (`payments.settings.updated`, `payments.provider.enabled` / `.disabled`); operator writes through `/ops/v1` are audited by the ops settings audit. The pack is data, not a setting: an operator cannot make a provider usable that the pack does not offer (it is never `available`), and nothing like a per-tenant pack override exists. Changing a tenant's rail means changing its country (set at sign-up or by ops at tenant creation). §3's "ops can override per tenant" is therefore not built; per-tenant enablement and the kill flags are *(2026-12-18, BUG-0481: **built** as the founders' default, for their review: an operator may change one workspace's providers only within what its pack offers now — the per-workspace override `payments.provider_overrides`, set and cleared by the ops actions `payments.set_provider_override` / `payments.clear_provider_override` with a required reason, audited as `payments.provider_override.set` / `.cleared`, withheld providers unavailable with reason `operator_override`, shown on the ops tenant page and the console's Payments → Providers; it never makes a provider usable that the pack does not offer, so the rails policy (§7, D-585 / D-586, D-587) is unchanged. `modules/payments/override_test.go` `TestOperatorProviderOverrideBangladesh`, `TestOperatorProviderOverrideInternational`, `TestClearingAnOverrideRestoresTheMerchantsDefaultEnablement`, `TestStripeOnboardingFollowsTheOverride` (Stripe connect and link are refused too), `TestProviderOverrideWritesAreOptimisticallyLocked`; `platform/countrypack` `TestProviderOverrideOnlyNarrowsThePack`; `modules/ops` `TestOpsIntegrationsShowThePaymentProviderOverride`. Module doc [payments.md §15](../architecture/modules/payments.md), runbook [payments.md §3.4](../runbooks/payments.md))* |
| Webhook verification: Stripe `Stripe-Signature` (HMAC-SHA256 over timestamp and body, tolerance, replay rejection); bKash pull-to-verify on a forged callback; a forged or replayed webhook changes no state | **Proven** against fixtures built from the published algorithm | `integrations/payment/stripe_webhook_test.go` `TestStripeWebhookSignature` (forged body, forged signature, unsigned, garbage-forged, expired, future, replay late, secret rotation, no secret), `bkash_test.go` `TestBkashForgedCallbackIsPulledNotTrusted`, `modules/payments/stripe_test.go` `TestStripeConnectCheckoutAndWebhooks` (end to end through the router, direct charges, refunds, disputes), `security_test.go` `TestSimulatorWebhookSecurity`, `modules/billing/stripe_integration_test.go`. **Caveat:** the fixtures are hand-built from Stripe's documented payload shapes, not recorded from a real account, so the "recorded, scrubbed fixtures" wording is not yet true |
| No card data: a test scans `apps/*/src` for card inputs; request and response logging drops Luhn-valid values; settings reject card-like values | **Proven for what Owletly owns** | `apps/checkout/src/lib/nocarddata.test.ts` (scans every app's sources for `autocomplete="cc-*"`, `name="card*"`, CVC / PAN names); `modules/payments/unit_test.go` `TestCardDetection`, `TestRedactingLogger` and `security_test.go` `TestCardNumbersAreNeverLogged` (the payments module logger redacts every record); card-like numbers in a path or query are refused with 400 `card_data_rejected` before the access log sees them; card-like text is rejected in payments settings and redacted from refund reasons and descriptions. **Caveat:** redaction is the payments module's, not a platform-wide request / response logging filter. *(2026-12-13, BUG-0443: for paths it now is platform-wide: `httpx.RedactPath` masks card-like numbers in every module's path as `{card}` before the access log, problem+json `instance` / route errors and `platform.idempotency_keys.path` see them, `httpx_unit_test.go` `TestRedactPath`, `TestAccessLogNeverRecordsCardNumbers`; the scan is linear in the path because it runs on every request, unauthenticated and unrouted ones too, `cardsafe_test.go` `TestRedactPathIsLinear`, `TestCardSpansMatchesTheExhaustiveSearch`; the platform logs no query strings or bodies; free text and module logs outside payments stay each module's responsibility)* |
| Ledger property test: clearing nets to zero after payout, every entry balances, duplicates post once | **Proven (property test + scenarios)** | `modules/books/payments_property_integration_test.go` `TestPaymentsLedgerPropertyRandomSequences` (2026-12-12, BUG-0480: random sequences of captures with SSLCommerz capture fees, partial refunds, chargebacks won and lost, partial and final payouts over Stripe, SSLCommerz and bKash, with duplicate, late-duplicate and out-of-order deliveries; after every delivery each clearing account, the hold `1157`, customer advances `2310`, bank and fees match a model and the books are sound; at the end clearing and the hold are zero. 12 fixed seeds in CI, `OWLETLY_PROP_SEED=<n>` replays one, `<from>-<to>` explores; seeds 1-400 pass). It found a won chargeback delivered before its opening leaving the money held for good, fixed in `disputeChanged` (`TestDisputeWonDeliveredBeforeItsOpening`). Scenarios: `modules/books/payments_integration_test.go` `TestOnlinePrepaymentCaptureAndRefund`, `TestCardClearingSettlementAndDisputes` (captures, refund paying a credit note, lost and won chargebacks, payout with fees, every event delivered twice, clearing `1156` and hold `1157` back to zero, `assertBooksSound`), `TestOnlinePrepaymentIsNotForfeited`, `review_payments_test.go` |
| Ops end to end: a disabled provider returns 503 `provider_disabled` for new payments; existing attempts finish through verified webhooks; no `/ops/v1` route returns a credential | **Mostly proven** | 503 `provider_disabled` with reason `provider_killed` (the flag) and `disabled_for_tenant`: `TestRailsFollowTheCountryPack`; masked credentials, operator-only and global-only keys: `payments/security_test.go` `TestSettingsSecretsAndOperatorOnlyKeys`; ops views show presence only: `modules/ops/payments_billing_integration_test.go` `TestOpsIntegrationsShowPaymentProviders`, `TestOpsTenantBillingAndOverview`. **Gap:** "existing attempts still finish while the flag is off" holds by design (the client builder does not check enablement) but no test asserts it; the test is owed |
| Review checklist item for new payment adapters | **Done** | the checklist in `services/core/README.md` ("How to build a module"; this ADR called it README §5) now has the payment-adapter line |
| Gate before live traffic: a sandbox run per adapter recorded in the logbook | **Open** | nothing has been run against bKash's sandbox or Stripe's test mode; the Stripe adapter was exercised only against an `httptest` fake of Stripe's HTTP API. **No live traffic is enabled on any rail** |

**What is built** (all behind simulator mode, flags and `live_enabled`): the `payment` kind and port with simulator, `bkash` and `stripe` adapters; the `payments`
module (rails by pack, attempts, refunds, disputes, settlements, Stripe Connect onboarding, signed webhook ingress, reconcile jobs); the `billing` module
(plans, subscriptions, gapless invoices, dunning, suspension through `tenant_suspended`, entitlements, both rails); the country-pack package
([ADR-0019 implementation note](0019-country-packs.md)); pay-first checkout; books postings for captures, refunds, chargebacks and payouts; pulse fees; ops
views and actions; console and checkout screens with the TEST page. Staged plan steps 0, 1 and 2 are built in simulator and fake-provider mode; step 3 (further
processors) and step 4 (migrate shield's advance fee, retire `wallet`) are not started.

**Differences between this text and the code** (decisions unchanged, shapes differ): the port has no separate `Authorise` verb (`CreatePayment` with manual
capture, then `Capture`); Flow A uses `CreateSubscriptionCheckout` (hosted, SAQ A), `RetrieveSubscription`, `CancelSubscription` and `CustomerPortal`, and has no
`UpdateSubscription` yet (a plan change on Stripe opens a replacement checkout; later: `payment.SubscriptionUpdater` changes modules in place since
2026-12-07, and `payment.SubscriptionResumer` clears a scheduled cancellation in place since 2026-12-12 instead of the customer portal, BUG-0440); the ops action `billing.sync_subscription` is `billing.sync_from_stripe`; the
provider-enablement setting is `providers_enabled` (merchant-editable, validated against the pack); an **auto-drafted incident on a provider error rate is not
built** (operators watch module health and `payments_provider_errors_total`); bKash fees reach books only through bank reconciliation (bKash has no payout
API), Stripe fees at settlement; payments events carry `money.Amount` objects ([event catalog §3.14](../architecture/event-catalog.md)).

**Still gated (unchanged):** the six counsel items in More Information (indirect tax and invoice issuer per rail, revenue attribution across the two settlement
accounts, bKash terms for subscriptions and for platforms, payment-service licensing, PCI / SAQ A confirmation with a QSA, chargeback liability) and the sandbox
runs above. Live traffic additionally needs `OWLETLY_INTEGRATIONS_MODE=live`, the credential `mode` set to `live`, the flag `payments.live_mode` /
`billing.live_mode` turned on and the adapter's `live_enabled` (all default off); the procedure is in [`runbooks/payments.md`](../runbooks/payments.md).

#### Implementation note (2026-12-02, v0.3): shield's advance fee on payments, Nagad first-class, settlement accounts and holders

*A second dated note. It records what the code does after the founders' follow-up request of 2026-12-02 and one founders' decision of the same day; it changes no option and no rejected alternative. Where it contradicts a sentence of the
status block above ("step 4 not started", "shield's advance fee still uses the wallet kind"), **this note is current**. Design of the tax and revenue part: [ADR-0022](0022-tax-per-market-country-locked.md).*

* **Staged plan step 4 is built.** shield collects its advance fee through `contracts.Payments` (purpose `advance_fee`, ref `sales.order <order>`; the shopper picks the provider, the attempt records it). Money goes into the merchant's own account, never Owletly's
  (invariant A1). `payments.payment.captured` / `.refunded` are the **only** books and sales postings of such an advance (`shield.advance_fee.paid` / `.refunded` with `rail: "payments"` are ignored: exactly once, BUG-0518, `TestAdvanceFeeIsPostedExactlyOnce`).
  The `wallet` kind is **deprecated, not removed**: advances requested before 2026-12-02 finish on it (rail `wallet`), and the global ops action `shield.migrate_advance_payments` reports and moves stragglers. Shield migration `0006_payments_rail.sql`; shield 0.3.0.
  A cancelled order's advance is refunded in full to the original payment inside the Bangladeshi deadlines; a rail without a refund API raises a pending manual refund. The Bangladeshi advance-fee rules are **country-locked** configuration with sources and `verified_by_advisor: false`
  ([`shield.md`](../architecture/modules/shield.md) §3.1; research [`kb/legal/bangladesh-payments-and-bkash.md`](../legal/bangladesh-payments-and-bkash.md) §5). Steps 0 to 2 and 4 are done; step 3 (further processors) and the Bangladesh card gateway (T4) are not started.
* **Founders' decision of 2026-12-02: bKash and Nagad are both first-class Bangladesh providers**, for checkout (pay-first orders) and for advance fees, and **patiHash will hold a Nagad merchant account as well as the bKash one**, so Bangladeshi merchants pay Owletly's
  subscription by **bKash or Nagad** (their choice at pay time). Read "bKash" for Bangladesh in the decision text above as "bKash and Nagad": the topology (T1: market-based rails, merchants' own accounts for Flow B, the team's accounts for Flow A) is unchanged, and
  T1 already says a further processor is one adapter plus a country-pack entry. What was built: payment adapter `nagad` (wraps the wallet kind's Nagad client; no execute step, no void, unsigned callbacks pulled to verify (D-057), **no refund API** — a refund is a pending
  `manual` refund the merchant makes in the Nagad merchant panel and confirms in Owletly); pack `BD` lists `[bkash, nagad]` for checkout, billing and `ProvidersEnabledByDefault`, checkout methods `cod, bkash, nagad` (default `cod`), pack version `2026.12.3`; flags
  `payments.provider.nagad.enabled` and `billing.provider.<bkash|nagad>.enabled` default on; migrations payments `0003_nagad.sql`, `0004_nagad_first_class.sql` and checkout `0004_nagad_method.sql` (idempotent backfills for Bangladeshi workspaces that already offer bKash).
  The decision-log row D-538 ("Nagad off by default") is **superseded** by this decision. **Nagad's merchant terms, fees, limits, settlement timing and refund rules were not researched**: they are unset configuration (`nagad.*`, `verified_by_adviser: false`) and an open question for Nagad and counsel.
* **Settlement accounts and holders.** Owletly's own subscription revenue is reported per **settlement account** and per **holder entity** ([ADR-0022](0022-tax-per-market-country-locked.md) §7, ops `GET /ops/v1/billing/revenue`, runbook [`tax.md`](../runbooks/tax.md) §8):

  | Settlement account | Holder entity | Rail |
  |---|---|---|
  | bKash merchant account | patiHash (Bangladesh) | Bangladesh |
  | Nagad merchant account | patiHash | Bangladesh |
  | Stripe account | Lumetrix (Australia) | international |

  Owletly still presents as **one Owletly team**; the holder names appear to operators, on the legal issuer line of invoices and in the revenue and tax reports only. Counsel item 2 (attribution and sharing between the two entities) stays open; the report never nets the holders and labels its converted total a management view.
* **Counsel items 1 and 3 have research, not answers.** Indirect tax per rail and the issuer of each tax invoice are designed in ADR-0022 (patiHash issues the Bangladeshi VAT invoice, Lumetrix the Australian GST one; every value `verified_by_adviser: false`); bKash's subscription terms are in
  [`kb/legal/bangladesh-payments-and-bkash.md`](../legal/bangladesh-payments-and-bkash.md) §3 (collection stays a pay link per cycle). Both items remain **open** for counsel; ADR-0022 lists the gates. The Nagad terms are a new, unresearched counsel and provider question.
* **Not changed:** the four live switches, the sandbox-run gate, the SAQ A rule, no card payments for Bangladeshi shoppers. Nothing in v0.3 moves real money.

#### Implementation note (2026-12-03, v0.4): option T4 built dormant as the Bangladesh card contingency (D-585, D-586, D-587)

*A third dated note. It records the founders' decisions of 2026-12-03 and what the code now does; it adds a built, switched-off path and changes no accepted option. Where it contradicts a sentence above ("no card payments for Bangladeshi shoppers", "the Stripe rail is never offered to a Bangladeshi workspace", Express connected accounts), **this note is current**. Design detail: [`modules/payments.md`](../architecture/modules/payments.md) §14, [`modules/billing.md`](../architecture/modules/billing.md) §3.10, [`modules/ops.md`](../architecture/modules/ops.md) §5; research: [`integrations/sslcommerz.md`](../architecture/integrations/sslcommerz.md) and [`integrations/stripe-bd-cardholders.md`](../architecture/integrations/stripe-bd-cardholders.md); operating it: [`runbooks/payments.md`](../runbooks/payments.md) §3.2, §3.3 and §10.5.*

* **The decision (founders, 2026-12-03; D-585, D-586).** bKash and Nagad **stay the Bangladesh rails**. If either rejects Owletly, operators switch it off from the ops console (the per-provider kill flags `payments.provider.<name>.enabled` and `billing.provider.<name>.enabled`) and Owletly runs on Visa and Mastercard.
  The founders chose to build that fallback now and **leave it dormant**: **option T4 is built, but as a contingency, not "at launch"**. The "revisit when" trigger "the founders decide to offer card payments to Bangladeshi shoppers (T4)" has fired; what it brings in is switched off by default.
* **Two halves, two switches, both default off, both global or per workspace** (a pilot): `payments.bd_card_contingency` for shoppers (Flow B) and `billing.bd_card_contingency` for Owletly's own subscription (Flow A). Each is a manifest flag, visible in the ops flags view, audited when written,
  and shown on one page: **ops → Payments → Bangladesh contingency** (`GET /ops/v1/payments/contingency`, permission `ops.flag.read`), whose procedures are runbook §3.3.
* **Shopper side (Flow B): SSLCommerz on the merchant's own account.** Stripe cannot onboard Bangladesh-registered merchants, so cards for Bangladeshi shoppers need a **local gateway**; **SSLCommerz** is first, and per its documentation it also carries bKash and Nagad, which keeps wallets reachable even if Owletly's direct bKash or Nagad
  integration is rejected (`channels: auto`). Each merchant contracts with SSLCommerz **itself** (its own Merchant Enrollment Form, store id and password); the shopper pays on SSLCommerz's **hosted** page (never its embedded "Easy Checkout", D-590) and SSLCommerz settles the net amount to the **merchant's own bank account**. New payment adapter `payment.sslcommerz`
  (raw HTTPS, no SDK; simulator by default and never constructed in simulator mode), country pack `BD` gains **gated** data (`CheckoutPaymentProvidersGated = [sslcommerz]`, `CheckoutMethodsGated = [card]`, pack version `2026.12.3.2`) that only payments applies, and only while its switch is on (D-598), so checkout and shield never read the flag: they offer the card only when payments reports a usable provider.
  Other countries never see it. **Verify before trust (D-057, D-588, D-589):** an IPN or a browser return is only a hint (`verify_sign` is an MD5 filter, not proof); a payment is applied only after the transaction query and the **Order Validation API** with the merchant's credentials, with an exact `tran_id`, BDT, amount and a fresh `val_id`.
  The merchant connects its store itself (credential writes are refused while the switch is off, D-604), `base_url` is operator-only, refunds are by API and stay pending until SSLCommerz reports them, books posts SSLCommerz's fee at capture (D-603), and BDT 10.00 to 500,000.00 is the range SSLCommerz accepts.
* **Subscription side (Flow A): Stripe Billing on the team's account (Lumetrix).** While `billing.bd_card_contingency` is on, a Bangladeshi merchant may pay its Owletly subscription by Visa / Mastercard. **This supersedes D-508's "never offered the Stripe rail" only while the switch is on.** The subscription **moves** to the card rail (Model B, D-609):
  issuer **and** holder Lumetrix, USD (D-593), `OWL-INT` numbering, rail `stripe`, tracked by `subscriptions.contingency = 'bd_card'`, and it returns to bKash / Nagad and the free plan when the card subscription ends (D-614). The card is **never a way to pay a BDT invoice** (D-611), so no entity ever collects another entity's invoice. Australian GST is treated as an export (`GST_EXPORT`) **only** with documented evidence
  (a declared business, its BIN and no Australian establishment, or an operator review); otherwise the purchase is **held for review**, never taxed with the domestic fallback (D-610; the [ADR-0022](0022-tax-per-market-country-locked.md) lock is relaxed for exactly this one issuer-and-customer pair, see its v0.4 note).
  A Stripe renewal that needs 3-D Secure (likelier for Bangladeshi cards) is handled for every Stripe-rail workspace (BUG-0567).
* **The counsel gate is in code, twice (D-615, D-616).** "Live" means live integrations **and** settings `mode = live` **and** flag `billing.live_mode`. In live mode ops refuses to switch `billing.bd_card_contingency` on (422 `counsel_not_cleared`, audited `ops.flag.refused`) and billing hides the card unless the global setting `bd_card_contingency_counsel_cleared` is true, which ops will only set **with a reason** that names counsel's written advice.
  Test and simulator modes need no clearance. Live use also stays behind `payments.live_mode`, SSLCommerz's own questions (Q-S1 to Q-S7) and the sandbox run.
* **Owletly's role (founders, 2026-12-03, binding; D-587).** Owletly is a dashboard and management layer for business owners. It never takes, holds, pools, routes or forwards a payment from the owners' customers, takes no cut and is never their merchant of record; every buyer payment goes straight into the owner's **own** provider account under the owner's own agreement; Owletly's own revenue is subscriptions only (answers decision report P2-06: no per-transaction fee).
  Consequences already built: the Stripe Connect account Owletly creates for a merchant is a **Standard-equivalent** account (`controller.losses.payments=stripe`, `fees.payer=account`, `requirement_collection=stripe`, `stripe_dashboard.type=full`), **not Express**; Owletly refuses to charge on any account that is not merchant-owned (reason `reconnect_required`); there is **no application fee** (`platform_fee_bps` capped at 0, the request type has no fee field); shopper copy says
  who is paid ("You pay the shop directly on SSLCommerz's secure page. Your card details never reach Owletly."). This **supersedes the Express wording** of this ADR's body and of counsel item 6, which becomes simpler: chargeback and refund handling sit in the merchant's own full Stripe Dashboard or SSLCommerz panel, and the platform carries no negative-balance risk when Stripe is the loss bearer (BUG-0565 and BUG-0566, [`stripe-bd-cardholders.md`](../architecture/integrations/stripe-bd-cardholders.md) §8).
* **Unchanged:** SAQ A (hosted pages only; no card data reaches Owletly on either side), the four live switches of runbook §5, the sandbox-run gate, the rail rules and the [ADR-0022](0022-tax-per-market-country-locked.md) country lock for everything but the one pair above, the invariant that the merchant is the merchant of record in Flow B.
* **Evidence (the tests that exist on 2026-12-03; run them with `go test -count=1 -p 2` and the test database, [`runbooks/local-dev.md`](../runbooks/local-dev.md); this note lists test names and does not itself record a pass: the phase's full-suite run is reported by the build, not by the KB).** Adapter: `integrations/payment/sslcommerz_test.go` and `sslcommerz_review_test.go` (identifiers and amounts, request shape, retrieve verifies before trusting, refunds, IPN as a filtered hint, credentials never leaked, mode and host agree, a refund whose answer was lost); `modules/payments/sslcommerz_test.go` and `sslcommerz_review_test.go`
  (dormant by default and invisible outside Bangladesh, per-workspace switch, simulator end to end, live adapter against an `httptest` fake with forged, unsigned and replayed IPNs, form-POST return); `modules/billing/contingency_test.go`, `contingency_integration_test.go` (dormant, checkout, adoption, return, overdue BDT invoice superseded, paid-up period kept, an older checkout adopted, counsel gate, first invoice before the subscription events, Stripe request shapes);
  `modules/ops/contingency_integration_test.go` (the panel, authorisation, the live-mode gate); `modules/checkout/card_contingency_test.go`, `modules/shield/advance_card_contingency_integration_test.go`, `modules/books/payments_sslcommerz_integration_test.go`, `modules/books/payments_capture_fee_review_test.go`, `modules/pulse/online_payments_sslcommerz_integration_test.go`;
  `platform/countrypack` (`TestBangladeshCardContingencyIsGated`, `TestBangladeshSubscriptionCardContingencyIsGated`); and for D-587 `modules/payments/connect_d587_test.go` and `integrations/payment/stripe_d587_test.go`. Console, ops and checkout screens: vitest files beside them. The black-box scenario `TestBangladeshCardContingency` (`services/core/e2e/card_contingency_test.go`) drives dormant defaults, the operator switches, a card checkout, an advance, a refund, a subscription by card and the restore on a running stack.
* **What is not proven, and what blocks live use.** **No run against SSLCommerz's sandbox or Stripe's test mode exists**; the SSLCommerz adapter and the Stripe contingency requests were exercised only against `httptest` fakes built from the providers' documentation. The Confirmation item "a sandbox run per adapter is recorded in the logbook" therefore applies to `sslcommerz` too (runbook §9).
  **Counsel questions the contingency depends on** (this ADR asserts no legal conclusion on any of them): Lumetrix's possible Bangladeshi tax exposure and the written patiHash and Lumetrix agreement ([legal §8 Q14](../legal/bangladesh-payments-and-bkash.md), decision report P1-16); the Bangladesh Bank limits on a business paying a foreign SaaS by card and the VAT the buyer's bank may deduct (legal §4.8); the GST export treatment (ADR-0022 gate G3);
  licensing, escrow and "marketplace" status now that a card gateway is in the flow (legal Q1, Q5, Q16; counsel items 4 and 6; P1-12, P1-19); and SSLCommerz's consent for a software provider to operate a merchant's store (its Q-S1). SSLCommerz's licence status is as stated by SSLCommerz and the press, not checked against Bangladesh Bank (D-597).
* **Status of the staged plan.** Steps 0 to 2 and 4 are done; step 3 (further processors) is not started; **the Bangladesh card gateway (T4) is now built and dormant**, and a second Bangladesh card gateway (ShurjoPay, aamarPay or a bank acquirer) would be one more adapter and one more gated pack entry.
* **Where the build and the decisions differ from what was proposed** (research [`sslcommerz.md`](../architecture/integrations/sslcommerz.md) §13): the kill flag `payments.provider.sslcommerz.enabled` defaults **on**, like every other provider, and the dormant state comes from the separate contingency flag (D-599); SSLCommerz refunds are polled through the optional `RefundQuerier` interface (D-602);
  the `tran_id` is the provider reference (D-600); a risky payment (`risk_level = 1`) is captured like any other and **not yet held for the merchant's review** (D-592 proposed it; a gap).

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

* Good, because Owletly's PCI scope stays at SAQ A and no card number touches Owletly.
* Bad, because checkout styling is limited to what the provider allows, and the shopper leaves `apps/checkout` for a moment.

### C2. Own card form

* Good, because full control of the experience.
* Bad, because it brings Owletly into SAQ D scope (network segmentation, quarterly scans, key management, annual assessment) and makes
  every log line a liability. Rejected.

### T1. Market-based rails (chosen — founders' decision of 2026-12-01)

| Aspect | Assessment |
|---|---|
| Bangladesh (core market) | bKash for subscriptions and checkout, cash on delivery stays the default; no Stripe needed; no cross-border card payment by BD merchants. |
| International | Stripe Billing for subscriptions on the team's Stripe account; Stripe Connect for merchants in supported countries; more processors per country pack. |
| Money custody | None for Flow B (each merchant's own account). Flow A settles into the team's two accounts by rail. |
| Merchant of record | Flow A: the Owletly team via the account of the rail (bKash → patiHash, Stripe → Lumetrix); Flow B: the merchant. |
| Cost of change | Adding a market or processor is one adapter plus a country-pack entry. |

### T2. One Stripe account with Connect for all merchants

* Good, because one integration and one payout model.
* Bad, because **Bangladesh-registered merchants cannot be onboarded to Stripe**, so it excludes the core market. Rejected.

### T3. Owletly collects and settles (aggregator)

* Good, because one checkout for everything and a fee model Owletly controls.
* Bad, because holding merchant funds probably needs a payment-service licence (Bangladesh Bank and others) and creates
  settlement, AML and chargeback liability Owletly cannot carry in H1 (counsel). Rejected for now; revisit with a licensed partner.

### T4. T1 plus a Bangladesh card gateway at launch

* Good, because Bangladeshi shoppers with Visa / Mastercard could prepay by card.
* Bad, because it adds a gateway contract, an adapter, reconciliation and support load for a small share of Bangladeshi social
  commerce payments, where cash on delivery and bKash dominate. **Not chosen for launch** (founders' decision); kept as a future
  adapter behind the same port.
  **Update 2026-12-03:** the founders asked for it as a **contingency**, built now and dormant (D-586; the v0.4 implementation note above): still not chosen for launch, but ready to switch on from the ops console if bKash or Nagad rejects Owletly.

## More Information

**Settled by the founders (2026-12-01):** both flows are required; Bangladesh is served via bKash and the rest of the world via
international gateways / processors; the team's bKash merchant account is held by patiHash and the team's Stripe account by
Lumetrix; patiHash and Lumetrix together are the Owletly team.

**Open items for counsel** (this ADR asserts no legal conclusion on any of them; each blocks acceptance of the part it names):

1. **Indirect tax on cross-border digital services:** for the international rail, Australian GST on supplies invoiced through
   the Stripe account (Lumetrix) to customers outside Australia, and the customer-country VAT / GST rules; for the Bangladesh
   rail, Bangladesh VAT and the Mushak forms for subscriptions invoiced through the bKash account (patiHash). Who issues which tax
   invoice per rail.
2. **How the team's revenue across the two accounts is attributed, shared and reported** (bKash → patiHash, Stripe → Lumetrix),
   and whether the Stripe account's entity acting as merchant of record suits Stripe's terms for the international customer mix.
3. **bKash merchant account terms** for subscription collection (automatic renewal through bKash's Subscription Payment or
   Direct Charge product, settlement times, fees; an agreement alone still needs the payer's PIN each cycle, BUG-0500)
   and for platforms whose merchants connect their own bKash accounts.
4. **Payment-service licensing** if Owletly ever holds, routes or settles merchant funds (T3), and the position of a platform that only
   links merchants to licensed providers.
5. **Card-scheme and PCI obligations** of Owletly as a platform that never touches card data (confirm SAQ A applicability with a QSA)
   and the data-protection treatment of customer and token identifiers (PDPO programme, roadmap H1).
6. **Chargeback and dispute liability** between Owletly, the merchant and the provider in Flow B; terms of service changes.

**Staged plan (proposed, not a commitment):** (0) `payment` kind, simulator, `payments.Provider` port, country-pack provider
lists and contract tests; (1) bKash adapter re-homed; `billing` with the Bangladesh bKash invoice flow and Stripe Billing in
test mode, both behind flags; `payments` for prepaid orders with merchants' own bKash; (2) Stripe Connect for international
merchants in supported countries; (3) further international processors per country pack; (4) migrate shield advance fees to
`payments`, retire the `wallet` kind. A Bangladesh card gateway (T4) is added only on a later founders' decision *(taken 2026-12-03: built dormant as a contingency, see the v0.4 note)*. Nothing is
enabled in production before the sandbox runs in Confirmation and the counsel items above are closed for that path.

**Related:** [ADR-0007](0007-money-integer-minor-units.md), [ADR-0008](0008-immutable-double-entry-ledger.md),
[ADR-0010](0010-phone-pseudonymisation-hmac.md), [ADR-0012](0012-integration-ports-and-simulators.md),
[ADR-0014](0014-manifest-driven-ops-control-plane.md), [ADR-0019](0019-country-packs.md) (rails are selected by country
pack), [ADR-0022](0022-tax-per-market-country-locked.md) (tax per market, and the one exception for the card contingency),
[integration research](../architecture/integrations/README.md) (SSLCommerz; Stripe and Bangladeshi cardholders),
[security.md](../architecture/security.md) §4 (webhook verification), decision-log D-050, D-051, D-057,
D-059, D-064, D-106, D-585 to D-619; BUG-0201 (masked secrets); [overview.md](../architecture/overview.md) §10.4 (live versus simulated
adapters); [roadmap](../product/roadmap.md) Payments item.

**References (re-verify at acceptance):** Stripe's supported-countries list
([stripe.com/global](https://stripe.com/global), [feature availability by country](https://support.stripe.com/questions/stripe-feature-availability-by-country));
bKash tokenized checkout (already implemented in `internal/integrations/wallet/bkash.go`; API v2 since 2026-12-18 in
`wallet/bkash_v2.go`, see the note below).

**Note (2026-12-18, BUG-0501, built as the founders' backlog default for their review):** the bKash adapter also speaks
tokenized checkout **v2** (Auth & Capture with partial capture once, Void of a hold, Refund Status, the AWS SNS-signed IPN),
selected by the operator-only platform setting `credentials.bkash.api_version` (v1.2.0-beta stays the default) and written
from bKash's public documentation without a sandbox run; the run's checklist is
[accounts-and-secrets](../runbooks/accounts-and-secrets.md) §4.9.1. D-057 is unchanged: the redirect callback is unsigned
and even a verified IPN is pulled (it names no paymentID). Owners send `CaptureRequest.ConfirmOnly` on every approval path,
so an approval never takes a hold; no owner creates manual-capture bKash payments yet (shield's hold-until-dispatch advance
waits for the founders' P3-12 answer and counsel item 3). Review of 2026-12-19: the setting applies to new payments only
(each payments attempt records its API and is always operated through it); billing has no such setting and stays on
v1.2.0-beta; an IPN subscription confirmation that comes before the merchant saved the topic is held and confirmed when
the topic is saved ([payments.md](../architecture/modules/payments.md) §16).

**Revisit when:** Stripe adds Bangladesh as a business country, the founders decide to offer card payments to Bangladeshi
shoppers (T4: **fired 2026-12-03, built dormant**; revisit when a switch is turned on, or if SSLCommerz or a counsel answer rules the contingency out), a licensed aggregator partner appears (T3), or a new market needs a processor Stripe does not cover.
