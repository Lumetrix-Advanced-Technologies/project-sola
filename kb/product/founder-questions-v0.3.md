# Founders' open questions — v0.3 (tax, revenue, advance fee)

> **Naming note (2026-12-04).** Written under the code name **Sola**; the product is now **owletly** ([ADR-0023](../adr/0023-rebrand-to-owletly.md), D-661 to D-664). This record keeps its original wording: read "Sola" as owletly, "sola books", "sola closer" and the other sola product names as owlERP, owlKEEPER and so on (the map is in the glossary), and "the SOLA team" as the owletly team. Internal identifiers (`sola-core`, `sola-brain`, `SOLA_*`, `@sola/*`, `X-Sola-*`, stream `SOLA`) are unchanged on purpose. Questions about the rename itself start at Q76 below.

> Status: **Open** · Raised 2026-12-02 by the v0.3 build · Owner: founders (the SOLA team)
> Collected verbatim from the engineers who built v0.3. Several overlap (registrations, the VAT code for Sola's own subscriptions, FX source, Nagad terms); answering one usually closes its duplicates.
> Legal and tax background: [`../legal/bangladesh-payments-and-bkash.md`](../legal/bangladesh-payments-and-bkash.md), [`../legal/tax-per-market.md`](../legal/tax-per-market.md), [ADR-0021](../adr/0021-payment-providers.md), [ADR-0022](../adr/0022-tax-per-market-country-locked.md).

> **Consolidated for the team (2026-12-02):** these 65 questions, the legal and tax adviser questions, the ADR gates and the payments-phase decisions were merged into 47 prioritised questions in the shared report "Sola — Decisions Needed from the patiHash Team" (https://claude.ai/artifact/RvTwbWVndcyvcT8jdzhxyZ). The machine-readable bank, with a coverage map from every original question to its report ID, is [`decision-bank-v0.3.json`](decision-bank-v0.3.json). Answer in the report; engineering records each answer in the decision log.

Record each answer in [`../decisions/decision-log.md`](../decisions/decision-log.md) and tick it here.

## Tax research (Bangladesh VAT, Australian GST)

- [ ] **Q1.** Is patiHash, or will it become, a registered startup under the Income Tax Act 2023 (Eighth Schedule Part 2)? If so, Sola's BD subscriptions could be VAT-exempt until 30 June 2035 under SRO 147/2026, and customers would not withhold VAT.
- [ ] **Q2.** Is patiHash VAT-registered (does it hold a BIN) today? Without one it cannot issue Mushak-6.3 tax invoices, and under s.49(2) limited-company customers should not receive supplies from, or pay, an unregistered supplier.
- [ ] **Q3.** Is Lumetrix registered for GST, and should Australian workspaces be billed in AUD with 10% GST from day one?
- [ ] **Q4.** Will Sola sell to consumers or sole traders who have no tax ID outside BD and AU? If not, we can require a business tax ID at paid sign-up and keep the international rail business-to-business, which avoids foreign consumer-VAT registrations.
- [ ] **Q5.** Do we want to pursue NBR approval of Sola books as VAT software? It is a condition of the startup VAT exemption for our startup customers and could be a selling point in Bangladesh.
- [ ] **Q6.** Which advisers will sign off the configuration: a Bangladeshi VAT consultant for patiHash and an Australian registered tax agent for Lumetrix? The 14 adviser questions are in tax-per-market.md section 9.

## Legal research (Bangladesh payments law, bKash)

- [ ] **Q7.** Is keeping the advance when the buyer refuses delivery the core of the advance-fee business model? It is the first counsel question (Q8d). Until it is answered, the product will only disclose the retention policy in Bangla before payment and never keep more than the disclosed delivery/return cost. Do you accept that interim behaviour?
- [ ] **Q8.** Which Bangladeshi law firm and tax adviser should receive §8 of the doc? Several items (PSS Act position, the escrow circular, ITES exemption, VAT code for the subscription) block the BD live gate.
- [ ] **Q9.** Will someone ask patiHash's bKash account manager in writing for: Subscription Payment and/or Direct Charge on the patiHash merchant account (eligibility, fees, maximum amount, retry timeline); Auth & Capture hold expiry; settlement timing and escrow status for our merchants; PGW MDR; webhook signature scheme; the v1.2.0-beta deprecation date; branding rules; and whether a technology partner may hold merchants' API credentials (a partner agreement)?
- [ ] **Q10.** Does patiHash rely on the ITES income-tax exemption (to June 2027), and is it registered as a startup under the Income Tax Act? The first needs income received by bank transfer, which makes bKash collection a risk. The second could make Sola's BD subscription VAT-exempt to 2035.
- [ ] **Q11.** Should BD subscriptions also be payable by bank transfer (for the ITES condition and for larger customers), alongside bKash?
- [ ] **Q12.** In BD, should cancelling an advance-paid order trigger the bKash refund by default (one click, merchant-confirmed), with legal-deadline alerts? Or should refunds stay fully manual, with alerts only?

## Sola's own invoices: tax and revenue

- [ ] **Q13.** BD subscription VAT rate: keep VAT15 (the safe default under s.15(3)), or move to VAT5 (only if an adviser confirms ITES S099.10) or VATEX (only if patiHash is a registered startup under SRO 147/2026, to June 2035)? Is patiHash a registered startup, or will it apply?
- [ ] **Q14.** Is patiHash VAT-registered, and what is its BIN? Is Lumetrix GST-registered, and what is its ABN? Until they are entered (settings issuer_*.registration_id) every invoice warns. If an entity is not registered, ops must set tax_registered=false so it does not charge VAT/GST.
- [ ] **Q15.** Should Sola's catalog prices include tax? Today BDT and AUD are inclusive: a Tk 4,990 plan costs Tk 4,990 and patiHash nets Tk 4,339.13 after VAT. The alternative is net prices, making it Tk 5,738.50 to the customer. USD is net (exports are 0%).
- [ ] **Q16.** Will Sola sell paid plans to consumers or sole traders outside Bangladesh and Australia? They are currently held for review, and business customers abroad must give a tax ID to be invoiced GST-free.
- [ ] **Q17.** Reporting currency for the consolidated total: USD (default), BDT or AUD? Which FX source and cadence should operators enter (e.g. Bangladesh Bank and RBA month-end rates)? What may the consolidated 'SOLA total' be called (counsel Q13)?
- [ ] **Q18.** VAT withheld at source: do we accept limited-company customers paying net plus a Mushak-6.6 certificate (the implemented flow), and who at patiHash chases pending certificates monthly?
- [ ] **Q19.** ITES income-tax exemption (counsel Q12): should bKash collections be swept to patiHash's bank account (or bank transfer offered) so income counts as 'received through bank transfer'?
- [ ] **Q20.** Do you want us to request bKash Subscription Payment / Direct Charge (auto-debit) on the patiHash account? It means fixed amounts per cycle and cancel-and-recreate on plan changes.
- [ ] **Q21.** For counsel and advisers (kb/legal §8–9): the VDS service code and rate for our subscription; the Rule 40 particulars after FY27; whether an MFS statement can serve as patiHash's Mushak-6.3; AU s.38-190 evidence for exports; how revenue is attributed between patiHash and Lumetrix and how transfers between them are treated.

## Merchant tax engine (books, sales, checkout)

- [ ] **Q22.** Should onboarding ask every merchant for their VAT/GST registration status? BD options: below enlistment / turnover tax / VAT registered / registered startup. AU options: registered for GST or not. Until they declare it, Sola issues plain 'Invoice' documents and keeps today's defaults.
- [ ] **Q23.** Who signs off rate data and flips verified_by_adviser: a Bangladeshi VAT consultant for BD_VAT and an Australian tax agent for AU_GST? Should ops require that sign-off before the regimes move from 'proposed' to 'active'?
- [ ] **Q24.** Should identity's company BIN (bin_vat_reg_no) become the single source of the issuer's BIN/ABN? That means extending contracts.Workspace, an identity change.
- [ ] **Q25.** Do you approve how BD VAT codes wrongly seeded into Australian workspaces were handled? They are archived and locked; old documents can still be reversed; credit notes are re-coded to the AU equivalent.
- [ ] **Q26.** For countries without a configured regime, should paid sign-ups be held for review, or should merchants be told before they start that Sola computes no tax there?
- [ ] **Q27.** When an operator changes a statutory rate (for example a future BD VAT change), should Sola migrate every workspace's code automatically at the cut-over date, or should each be reviewed?
- [ ] **Q28.** Should Australian merchants' prices default to GST-inclusive even for B2B-only sellers (the current default, based on ACL s.48)?

## Advance fee on payments

- [ ] **Q29.** Nagad, your decision: should Nagad be switched on for any workspace? It is wired as a payments adapter and listed by the Bangladesh pack, but it stays off by default (payments.provider.nagad.enabled = false), so bKash is the only provider on out of the box. If yes, for which merchants, and who checks Nagad's merchant terms first?
- [ ] **Q30.** Automatic refunds on cancellation: shield now refunds a cancelled order's paid advance automatically by default (advance_refund_on_cancel = true), which reverses the earlier 'refunds are never automatic' rule. Do you accept that default?
- [ ] **Q31.** Refund deadline: the default is 3 days, which comes from a secondary report of Bangladesh Bank's 2023 escrow guideline. The gazetted guideline only sets a 10-day ceiling. Keep 3 days until counsel answers Q5/Q8e?
- [ ] **Q32.** Counsel priorities for the advance fee: - Q8d: may a merchant keep the advance when the buyer refuses a conforming delivery? Shield currently never refunds a refused order automatically, and books keeps the advance as a liability. - Q8a/Q8b: is a delivery-charge advance an 'advance of the product price', and is the hand-over threshold 48 or 72 hours? - Q5: does escrow apply to merchants' bKash payment-gateway collections? - Q4: may Sola hold a merchant's bKash API credentials as a technology partner?
- [ ] **Q33.** When may the legacy wallet path be removed? Proposal: run shield.migrate_advance_payments (dry run first) on every environment, then delete the wallet code once remaining.open and paid_refundable are 0. Paid wallet advances would need to age past bKash's 60-day refund window first.
- [ ] **Q34.** Should we prioritise moving the bKash adapter to API v2 to get Auth & Capture? It would hold the advance and capture it at dispatch, so a cancellation could void instead of refund. That also needs counsel Q8g: is a pre-authorisation hold an 'advance payment'?

## bKash and Nagad

- [ ] **Q35.** patiHash's Nagad merchant account: what are the fees, per-transaction and daily limits, settlement timing to patiHash's bank, and refund window? Is there a refund API or a subscription/auto-debit product? Does Nagad require the callback host to be allow-listed? These are needed before going live and to set nagad.refund_window_days and max_payment_minor.
- [ ] **Q36.** Should bKash stay the default (listed first) in both flows, or should the default depend on the merchant (e.g. the wallet it paid with last)?
- [ ] **Q37.** Revenue attribution: is it acceptable that an unpaid Bangladeshi invoice appears under the account it was last offered on (and may move to Nagad when paid), or do you want a separate 'not yet collected · patiHash' bucket at account level?
- [ ] **Q38.** When a merchant accidentally pays one Sola invoice twice (started on Nagad, then paid with bKash), should ops refund it from the receiving wallet or credit it against the next invoice? Today it is recorded and flagged for manual handling.
- [ ] **Q39.** Should billing health warn as soon as one of patiHash's two wallets lacks credentials? Today it degrades only when neither is configured.
- [ ] **Q40.** Management total: confirm USD as the reporting currency, and who enters the month-end FX rates (Bangladesh Bank / RBA references) before monthly reporting.
- [ ] **Q41.** Income tax (R23): sweep both the bKash and the Nagad collection balances to patiHash's bank account promptly (the ITES exemption reportedly requires bank-received income). Who owns that routine, and at what frequency?

## Adversarial review

- [ ] **Q42.** VAT withheld at source (C-BD-3): should a withholding-entity declaration require a BIN, an operator review, or both? Should a pending Mushak-6.6 certificate have a deadline (for example N days, followed by an alert and dunning of the VAT part)? Today any Bangladeshi workspace can pay 13% less with a self-typed certificate number, and patiHash carries the VAT.
- [ ] **Q43.** Off-regime product rates are now refused at order time (422). Do you want this strict behaviour, or should sales fall back to the regime's default code for the declared status, with a warning to the merchant?
- [ ] **Q44.** Statutory rate changes: on the effective date, should Sola bulk-update merchants' explicit product rates (for example 15% → new rate), or keep refusing those orders until each merchant updates them?
- [ ] **Q45.** Delivery charges: should registered merchants' delivery automatically follow the regime's standard rate (GST10 / VAT15) instead of the separate delivery_tax_bps setting, which is now ignored when it is not a regime rate?
- [ ] **Q46.** Revenue reporting basis: should period boundaries and months be in UTC, or in each holder entity's time zone (Asia/Dhaka for patiHash, Australia for Lumetrix)? And should a void reverse revenue in the month it happens, or remove the invoice retroactively (current behaviour)?
- [ ] **Q47.** Should advance_fee_goods_ready_to_ship stay true by default (merchant attestation)? The research (A2) calls for a per-order stock check before any advance is taken.

## Console and ops screens

- [ ] **Q48.** Sola's own tax invoices currently print 'BIN not yet on record' (patiHash) and 'ABN' is empty (Lumetrix). What are the registration numbers to configure in billing issuer settings? A Mushak-6.3 is not a valid tax invoice without the issuer BIN.
- [ ] **Q49.** Which reporting currency should the converted total default to (USD now, or BDT/AUD)? Who enters the monthly FX rates, and from which source (Bangladesh Bank reference rate, RBA, the bank statement)?
- [ ] **Q50.** Should bKash stay the default wallet everywhere, with Nagad as an equal second button, or should the default differ by segment?
- [ ] **Q51.** On the advance page, a shopper with an open bKash attempt can still choose Nagad, which opens a second attempt; a double payment is then refunded automatically. Allow that, or force 'continue or cancel' first?
- [ ] **Q52.** Nagad refunds are manual and its fee may not come back. A fully refunded advance shows a negative 'Kept' (minus the fee). Is that the presentation you want, and do we know Nagad's fee-on-refund policy?

## End-to-end tests

- [ ] **Q53.** What are patiHash's real BIN and Lumetrix's real ABN (and GST registration)? billing issuer_bd/issuer_intl.registration_id are empty on the stack, so every Sola invoice carries a 'registration id not configured' warning. The suite uses fake E2E values only while it runs.
- [ ] **Q54.** Which BD VAT code should Sola's own invoices use? The configured default is VAT15; VAT5 if an adviser confirms the IT-services classification, or VATEX while patiHash is a registered startup. Who signs off, so `verified_by_adviser` can be set?
- [ ] **Q55.** Where should the FX rates for the revenue total come from, and who enters them? The table currently holds only dev test rates (BDT→USD 0.0082, AUD→USD 0.65). Should the reporting currency stay USD?
- [ ] **Q56.** When an advance fee expires unpaid, should the default stay manual review (the merchant decides), or should Bangladeshi merchants be guided to opt in to automatic cancellation?
- [ ] **Q57.** Nagad's merchant terms (refund window, limits, fees) are not researched. Can patiHash get Nagad's merchant agreement so the configured values can replace the unknowns?

## Knowledge base

- [ ] **Q58.** Is patiHash VAT-registered today (BIN), and is it, or will it be, a registered startup under SRO 147/2026 (VAT-exempt to 30 June 2035)? This decides the code Sola uses for Bangladeshi subscriptions (VAT15 default, VAT5 for ITES, or VATEX) and whether limited-company customers withhold VAT. Until you answer, issuer `registration_id` is empty and the default is VAT15.
- [ ] **Q59.** Is Lumetrix registered for GST, and should it bill Australian customers in AUD with GST from day one? How should Sola treat sign-ups from consumers or sole traders outside Australia: require a business tax ID at paid sign-up, or accept them after review?
- [ ] **Q60.** Who are the Bangladeshi VAT adviser and the Australian registered tax agent who will review the research, and by when? Should going live without a recorded review be allowed at all, or should I ask engineering to make the gate mechanical (billing refuses live tax invoices while a rule is unverified)?
- [ ] **Q61.** Nagad: does patiHash's Nagad merchant account exist yet, and who is asking Nagad for merchant terms, fees, limits, settlement timing and refund rules? Nagad has no refund API, so every Nagad refund stays manual until they say otherwise.
- [ ] **Q62.** Revenue reporting: should the converted total be in USD (the default), BDT or AUD, and who enters month-end FX rates and from what source (Bangladesh Bank, RBA, bank statement)? Counsel question Q13 (how revenue is attributed and shared between patiHash and Lumetrix) is still unanswered, so the total stays labelled a management view.
- [ ] **Q63.** Which market after Bangladesh and Australia should get a tax regime first (India, UAE, the UK, ...)? Each one needs research and an adviser before activation; until then its merchants see 'tax not configured' and compute no tax.
- [ ] **Q64.** Priority: should the books tax-code migration after a rate change be built before the June 2027 Finance Act? Today an operator rate edit moves billing and sales but not stored merchant books codes.
- [ ] **Q65.** Do you want to pursue NBR approval of Sola as VAT software (tax-per-market question 5)? It is a condition of the startup VAT exemption for Sola's own startup customers and a likely sales point.

## Bangladesh card contingency (raised 2026-12-03 by the v0.4 build)

*Built dormant after the founders' decisions D-585 and D-586; the consolidated report above predates it, so these are not in its bank. Research and counsel questions: [`../architecture/integrations/README.md`](../architecture/integrations/README.md) §4, [`../legal/bangladesh-payments-and-bkash.md`](../legal/bangladesh-payments-and-bkash.md) §8 H (Q19 to Q22).*

- [ ] **Q66.** SSLCommerz's published terms for the shopper-side fallback are a one-time setup fee of ৳ 25,500 and 2.5 % per transaction (3.5 % for Amex). Is that acceptable for small Bangladeshi merchants, and when the switch is turned on will Sola tell merchants to apply to SSLCommerz themselves (Sola cannot apply for them: each merchant signs its own enrollment form)? Who asks SSLCommerz our provider questions (may a software provider operate a merchant's store, does a Sola-hosted page pass its website review, settlement and proof of delivery)?
- [ ] **Q67.** Currency on the card rail for a Bangladeshi workspace paying Sola: **USD** (the default and the research's recommendation, because BDT adds a 2 % conversion and the payment is cross-border either way) or BDT? Should Lumetrix's Stripe account have USD settlement enabled?
- [ ] **Q68.** When the subscription switch is turned **off**, what should happen to Bangladeshi workspaces whose subscription is already on the card? Today they keep running, renew and can be cancelled; the alternatives are to cancel at period end or to move them back to bKash / Nagad invoices at the next renewal.
- [ ] **Q69.** When a merchant with an overdue BDT invoice moves to the card, Sola voids the invoice and starts the card subscription at once, so the days between the invoice's period start and the card start are forgiven. Is that the business rule you want?
- [ ] **Q70.** A card renewal that needs 3-D Secure (likelier with Bangladeshi cards) now shows the owner Stripe's hosted invoice page through Sola's own notice, banner and reminders. Do you also want Stripe's own "confirm payment" e-mail switched on for Lumetrix's account (a second, Stripe-branded e-mail to the same owner)?
- [ ] **Q71.** Who records counsel's clearance for the subscription card (setting `bd_card_contingency_counsel_cleared`, with a reason naming counsel's written advice), which written answers must exist first (legal Q14 and decision report P1-16, Q19, Q20), and who runs the two sandbox runs (an SSLCommerz sandbox store; Stripe test mode with a Bangladeshi test workspace) that the live gate asks for?
- [ ] **Q72.** If bKash or Nagad rejects Sola's direct integration, should merchants' SSLCommerz pages also show bKash and Nagad (the default `channels: auto` once both direct wallets are off, relying on SSLCommerz carrying them) or cards only? Does the answer to legal Q22 change this?
- [ ] **Q73.** SSLCommerz's website review lists what a merchant's site must show: terms and conditions, a refund policy with a timeline, delivery times, the trade licence number and an unchecked consent checkbox before the order. Sola's checkout page shows none of these yet. Build them from merchant settings before the contingency can be used, or wait for SSLCommerz's answer on whether a Sola-hosted page counts as the merchant's site?
- [ ] **Q74.** An SSLCommerz payment it flags as risky (`risk_level = 1`) is captured like any other today. Should Sola hold the order for the merchant's review instead (SSLCommerz's own advice is to hold the service)?
- [ ] **Q75.** If a merchant completes a second card checkout while a card subscription exists, the second replaces the first and the first is cancelled without a refund (BUG-0571). Should Sola refuse a second checkout while a card subscription is running?


## owletly rebrand (raised 2026-12-04 by the v0.5 build)

*Built after the founders' decisions D-661 to D-664 ([ADR-0023](../adr/0023-rebrand-to-owletly.md)); the consolidated report above predates it, so these are not in its bank. Each question names what the build did meanwhile, so nothing waits on an answer.*

- [ ] **Q76.** How should the name be written in running text? The brand guidelines (§3.2) say always lowercase, **owletly**, also at the start of a sentence and in titles; your brief, the decision log and some backend strings (manifest descriptions, the invoice issuer line `patiHash · Owletly team`) capitalise it. Meanwhile the KB and the apps follow the guidelines, and exact code strings are quoted as they are. One decision lets us make the product, the invoices and the docs say it one way.
- [ ] **Q77.** Trademark and trade name: has clearance been run for "owletly" and the five product names (owlERP, owlKEEPER, owlLIVE, owlEDU, owlXR) in Bangladesh (DPDT, classes 9, 35 and 42) and in Australia, and is "owletly" registered as a trading name of patiHash and of Lumetrix? The issuer lines on tax invoices show `patiHash · Owletly team` and `Lumetrix · Owletly team`, which counsel should confirm. Meanwhile nothing is registered by the build.
- [ ] **Q78.** Invoice numbering: new platform invoices start a fresh gapless series `OWL-BD-<year>-000001` beside the issued `SOLA-BD-<year>-…` series in the same fiscal year (D-666). Does the Bangladeshi VAT adviser accept two series in one year for Mushak-6.3, or should the new prefix start at the next fiscal year (1 July)? Meanwhile an operator can set `invoice_prefixes` back.
- [ ] **Q79.** Where does the name Sola still live outside this repository, and who changes it? The bKash and Nagad merchant applications and portal names, the SSLCommerz enrolment, the Stripe account and its Connect platform profile and statement descriptor, the Meta app and page names, app-store and domain listings, the `owletly.com`, `app.`, `ops.` and `pay.` hosts and their DNS and certificates. Meanwhile the code and `.env.example` already use the owletly hosts and nothing depends on them in simulator mode.
- [ ] **Q80.** The demo password is still `sola-dev-password` (the value of `SOLA_SEED_PASSWORD`; D-717). Do you want it renamed? The seed never resets existing users, so a rename needs a one-off reset on every shared dev database and an update of the e2e defaults. Meanwhile it is documented as a dev-only value that keeps the code name.
- [ ] **Q81.** When should the mechanical internal rename happen (the Go module path, `SOLA_*`, `@sola/*`, `sola-core`, `sola-brain`, the repository, event subjects, the `sola_sk_` key prefix, the JWT issuer, the `X-Sola-*` headers)? Doing it **before the first real deployment or the first external integrator** is far cheaper: afterwards the key prefix, the issuer, the headers and the event subjects need compatibility windows. Meanwhile the list and reasons are in ADR-0023 §6.
- [ ] **Q82.** Should existing workspaces be told about the new name (an in-app notice and an e-mail from the owner's account manager), and should webhook receivers be told that the `X-Sola-*` header names stay? Meanwhile the apps just change and nothing tells anyone.
- [ ] **Q83.** "Powered by owletly" is on by default and any owner can turn it off (D-587, `checkout.settings.manage`). Should removing it stay free for every plan, or be a paid-plan feature? Meanwhile it is free for everyone.
- [ ] **Q84.** The Bangla form of the company name: the guidelines allow **ওলেটলি** in running Bangla text while the logo stays Latin (§3.2); the owlKEEPER slogan is written আপনার এআই দোকানদার, যে কখনো ঘুমায় না। Please confirm both, or give the spelling you prefer, and who approves Bangla marketing copy. Meanwhile the guidelines apply: the logo is always the Latin wordmark and the Bangla spelling stays open.
- [ ] **Q85.** owlEDU: has a native Bangla editor reviewed the starter lessons (the open bug log lists broken Bangla lists and a capital "Owletly" in the starter text), who writes and reviews new lessons, and which comes first: an owner's view of staff progress, images in lessons, or more courses? Meanwhile no editorial review of the starter text is recorded, and operators can edit it in ops.
- [ ] **Q86.** The future suite (Procure, POS, Desk, People, Make, Projects, Flow, Studio) has no product home yet under the new family: does each become a feature inside owlERP, owlKEEPER or the owletly parent, or a new `owl` + SUFFIX product (brand §3.2 rule 4)? Meanwhile the PRD and roadmap name them by feature only.
- [ ] **Q87.** Brand follow-ups: owlLIVE blue `#2450D3` and owlXR indigo `#5048E0` are close (OKLab ΔE 5.3, every other pair ≥ 10.4), so the product name always sits beside the colour; do you accept that or want one of them moved? Also: do you want mono-ink and mono-white logo variants for thermal receipts and courier labels, and a custom-drawn wordmark (today the letters are Poppins SemiBold)?
