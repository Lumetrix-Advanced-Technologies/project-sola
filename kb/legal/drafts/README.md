# Legal drafts for the alpha and the launch

> Status: **Drafts — not legal advice. Not reviewed by a lawyer.** · Owner: Founders (Lumetrix · Owletly team) ·
> Created 2026-12-07 · Drafted by engineering (outreach and legal drafting role, AI-assisted) ·
> Counsel status: **none**. The founders chose not to engage advisers until there is revenue (P1-05) and to follow "the
> safest standard procedures without hiring a lawyer" (P1-20).
>
> Written to Australian law and the Australian Privacy Principles, as the founders chose (P1-18; P1-19: privacy@owletly.com
> and "Australian data law and legalities as we have done with Rolestash"), for Owletly as a trading name of Lumetrix
> (B-01, NEW-4), from the founders' answers of 2026-12-07 and the KB as built. The research in the parent folder
> ([`../README.md`](../README.md)) is the evidence; these files are the text people will read.

## Documents

| File | What it is | Needed before | Status |
|---|---|---|---|
| [`alpha-tester-agreement.md`](alpha-tester-agreement.md) | The short agreement each friendly shop signs (A-21), with its privacy notice | Phase B of the alpha (friendly shops, about 18-25 Jan 2027, alpha-plan §2) | Draft, ready once the founder facts below are filled |
| [`terms-of-service.md`](terms-of-service.md) | Merchant terms: modular billing, tax-inclusive prices, upgrades and refunds, Owletly's role (no buyer money), platform connections, AI, the network, data and IP, liability, termination, law; Schedule A data terms | Platform reviews (Meta, Google, Shopify want a terms URL) and the first paying merchant | Draft, with open founder questions |
| [`privacy-policy.md`](privacy-policy.md) | APP privacy policy, including automated decisions (APP 1.7-1.8, from 10 Dec 2026), overseas disclosure, AI, retention, rights, OAIC complaints, Meta deletion | Meta Business Verification and App Review (F-2), Google verification (F-5), Shopify protected customer data (F-1), Daraz and Amazon data reviews | Draft, with open founder questions |
| [`data-deletion.md`](data-deletion.md) | The public Meta data-deletion page, other channels' deletion routes, and the owner's export and closure of a workspace (E7) | Meta App Review (F-2) | Draft; NEW-16 (built 2026-12-08) and the E7 flows (built 2026-12-23) are described as built |
| [`acceptable-use.md`](acceptable-use.md) | What merchants may and may not do with Owletly | With the terms | Draft |
| [`shopper-page-footer.md`](shopper-page-footer.md) | Footer, short privacy notice, payment lines and consent boxes for shopper pages, English and Bangla | The first real shopper page | Draft; Bangla needs the founders' approval (B-07); several merchant settings must be built |

Outreach drafts written at the same time: [`../../product/outreach/bkash-email-2026-12.md`](../../product/outreach/bkash-email-2026-12.md)
(P1-14) and [`../../product/outreach/nagad-note-2026-12.md`](../../product/outreach/nagad-note-2026-12.md) (P1-15).

## How to use them

1. Fill the founder facts below; every `[TODO: …]` in the files is one of them.
2. Delete every `<!-- NOTE … -->` comment and the header block above the first horizontal rule; publish only the text
   between the rules.
3. Check each statement against the product on the day of publishing. The drafts describe Owletly as built on 2026-12-05
   plus the founders' decisions; where a decision is not built yet the file says so and gives interim text.
4. Publish at stable URLs that never change (Meta, Google, Shopify, Daraz and Amazon store them): proposed
   `https://owletly.com/legal/terms`, `/legal/privacy`, `/legal/data-deletion`, `/legal/acceptable-use`. The site
   already serves them from these files as drafts (apps/site; a "Draft" banner and `noindex` while the status line above
   the first rule says Draft). `/legal/security` (responsible disclosure, with `/.well-known/security.txt`) is
   engineering's page, published with the site and not one of these drafts ([security-testing](../../runbooks/security-testing.md) §4).
5. Record each publication (version, date, URL) as a decision-log row, and the person who accepted the risk of
   publishing without review (P1-06 style).

## Publish gates

| Gate | Why | Owner |
|---|---|---|
| "Owletly" registered as a business name of Lumetrix with ASIC | Trading under an unregistered name is an offence under the Business Names Registration Act 2011; NEW-4 | Founders |
| Lumetrix's legal name and ABN (and ACN if a company) on every document | Corporations Act 2001 s 153 for a company's public documents, which include invoices and contracts; the GST law for tax invoices | Founders |
| Privacy Act coverage settled: covered already, or opted in under s 6EA | Otherwise the OAIC complaint route in the privacy policy does not exist (privacy-policy.md §1.3 note) | Founders |
| privacy@owletly.com receives mail and is read | Promised on every page (P1-19); Meta and Google check that the contact works | Founders + engineering |
| Statements match the build | Walked on 2026-12-23 against the beta tree (E15; each correction is a bugs.md row): built and now described as built are NEW-16 (automatic catalog disconnect, P2i, 2026-12-08), the network excluding platform orders (P2v, 2026-12-08), per-module billing with immediate pro-rata upgrades (P2-09, billing.md §3.11; terms §7), the shop's details, policies and consent on checkout pages (BUG-0600; shopper-page-footer.md §1), B-08 gating of "Powered by Owletly", new API keys defaulting to Sales (NEW-18, terms §4.3), two-step sign-in for everyone with the `owner_two_step` setting (terms §4.2), usage display (terms §5.4), the owner's export and closure (E7; privacy §9, data-deletion.md). Corrected to the build: the Bangladesh licensee clauses (D-1675: terms §1.2, §6.2; privacy §1.1, §5.2), the Meta Conversions API default (privacy §5.3, BUG-1139), the retention rows (privacy §9: no 90-day deletion after a lapsed subscription, logs up to 30 days and never archived, backups within 30 days, call transcripts rather than recordings), OVHcloud as the Singapore host (D-1688), security@ and abuse@ (acceptable use §7, §9). **Still to check on the day:** payment reminders by email (terms §6.5: billing's dunning notices are in the console only; notify exists, reported), the cookies statement (privacy §3, against the production build), and the provider list (privacy §5.2, §7.2: the SMS, telephone, AI and backup providers actually switched on) | Engineering |
| Bangla approved | B-07: the founders approve Bangla directly | Founders |

## Founder facts needed (the `[TODO]`s)

1. **Lumetrix:** legal name, entity type (company, sole trader, trust), ABN, ACN if any, registered address; date "Owletly"
   is registered as its business name.
2. **Governing law:** the Australian state or territory used for Rolestash.
3. **Bangladesh licensee clause** (terms §1.2): its legal name, address and BIN, or a decision on how Bangladeshi
   subscriptions are contracted and invoiced (see conflict 1).
4. **Mailboxes:** legal notices and partnerships still to choose. Decided: privacy@ (P1-19), support@ and security@ (named
   by the site's `/.well-known/security.txt` and `/legal/security`, E11) as mailboxes, abuse@ (acceptable use §9) as an
   alias of postmaster@ (`deploy/mail/setup.sh`); privacy@ and support@ are in the role-mailbox list of
   [accounts-and-secrets](../../runbooks/accounts-and-secrets.md) A12, security@ still to be added there.
5. **Privacy Act:** whether Lumetrix's turnover is above AUD 3 million; if not, whether to opt in (recommended).
6. **Providers to list:** the Singapore server provider and where backups are kept; email (self-hosted, or a relay);
   the licensed SMS aggregator and telephone provider in Bangladesh; any third-party AI provider.
7. **Numbers:** how long data is kept after a subscription ends (90 days proposed), backup retention (14 days, A-22
   recommendation), breach notice to merchants (72 hours proposed), how many logins per alpha shop (3 proposed).
8. **Commercial:** the module price list (P2-05, P2-14), whether owlEDU is free or billed (B-10), whether "Powered by
   Owletly" can be hidden on paid plans only (B-08).
9. **Alpha:** start and end dates (A-23), the made-up test phone numbers, the feedback group and form, support days.
10. **URLs** of the published pages.

## Conflicts found while drafting

Each is explained in a `NOTE` in the file concerned. Ranked by risk.

| # | Answers | Conflict | What the drafts do | Founders? |
|---|---|---|---|---|
| 1 | B-01, NEW-4, P1-16, NEW-1 | "No patiHash anywhere" and "invoice prints just Owletly team" versus the law: a valid Mushak-6.3 carries the registered supplier's name, address and BIN; only a Bangladeshi business (trade licence, and since the Finance Act 2026 a BIN) can hold the bKash and Nagad merchant accounts that collect Bangladeshi subscriptions; a company's invoices must show its legal name and ACN or ABN (Corporations Act s 153) | Brand is "Owletly" everywhere; legal names appear only where the law requires: the terms' parties clause and invoices, and to providers and authorities (not public). The privacy policy names countries, not companies (APP 8 allows that). **Resolved by D-1675 (2026-12-22):** Lumetrix is the sole seller of record and invoice issuer in every market, its legal name and ABN print on both rails (D-1697, D-1698) and on the site footer (E15); a Bangladesh entity, if one is ever needed for the wallets, is a collection agent named on the invoice only (terms §1.2 revised 2026-12-23); CF-01 (how the wallets are held) stays open (D-1694) | Yes |
| 2 | NEW-19, A-11 | "Platform data will train our in-house AI model" versus Shopify's API terms (from 2026-02-27: merchant and customer data, including derived or aggregated data, may not train AI without Shopify's written consent, or the merchant's for merchant-specific data), Meta's WhatsApp Business Platform terms §4.7 (no training or improving AI systems; fine-tuning only for exclusive use), Meta Platform Terms §3.a.v and §4.c, the Daraz and Amazon policies accepted under D-746, and security.md §8.3 | Platform data and shoppers' personal information never train models. Owletly's own models may use de-identified usage data, opt-in merchant-authored content (off by default), synthetic and licensed data. A per-merchant fine-tune for that merchant's exclusive use is possible later with written consent | Yes |
| 3 | F-3, Q-9 | "We need data for fraud threat profiles" and "harvest courier customer history any other way" versus Amazon's data policies (buyer data serves the seller and is erased after 30 days), Meta Platform Terms §3.a.v (no profiles without consent), couriers' terms, APP 3.5 (collect only by lawful and fair means) and APP 5 (notice) | The network (pseudonymised phone, outcomes, k-threshold) with notice on every shopper page; each merchant's own courier history; courier data only under written agreements with consent wording (Q-9 option 1). No scraping, no use of one merchant's courier login for others | Yes |
| 3a | NEW-13, D-746 | As built, merchant-shipped COD orders imported from a channel (Shopify, WooCommerce) go through shield and their delivery outcomes appear to feed the shared network (no channel filter found in the shield code). For Shopify that is a "derived" cross-merchant use of customer data its API terms forbid; it also contradicts D-746 ("platform data serves the merchant only") | Terms 8.4 promise no cross-business use of platform data, except the merchant's own website shop with notice. **Built 2026-12-08 (P2v):** third-party platform orders are excluded from network contributions; fake-order reports citing a platform order stay local | Done (engineering) |
| 4 | A-01, A-09, NEW-21, D-026 | The alpha on the future production system versus wiping alpha data and never moving it into production (made-up numbers in the network, simulated payouts in books, alpha plans) | The tester agreement promises the wipe before go-live; reconcile as "same servers and addresses, fresh database at go-live, live mode never on while testers are in" | Yes |
| 5 | P1-04, P1-18, P1-19 versus P1-05, P1-20 | P1-04 needs an adviser to check one real invoice, and the recommendations put the legal pages with a lawyer; P1-05 and P1-20 say no advisers or lawyer for now. The unfair-contract-terms rules (penalties since 9 Nov 2023) apply to standard-form contracts with small businesses | Drafts are balanced on purpose (mutual liability cap, 30 days' notice of changes with a right to cancel, no one-sided indemnity) and marked "not legal advice". Suggest one fixed-fee review of the terms and one invoice check before the first paid invoice | Yes |
| 6 | P1-15, P2-10 | P1-15: no merchants' Nagad credentials, Nagad only for Owletly's own subscriptions; P2-10 (accepted) and the build offer Nagad to shoppers and for advance fees | Drafts follow P1-15: Nagad only as a way to pay Owletly | Yes (confirm) |
| 7 | P1-18, P1-19 | Australian law chosen; Bangladesh's Personal Data Protection Ordinance 2025 as amended (compliance window reported to end about May 2027, possible in-country copy for restricted data), the Digital Commerce Operation Guidelines and the Consumer Rights Protection Act still apply to Bangladeshi merchants and shoppers | A "local law" clause in the terms and the policy; Bangladeshi checkout rules built into the footer | No (lawyer before May 2027) |
| 8 | Privacy Act coverage | A small business (turnover ≤ AUD 3 million) is generally outside the Privacy Act; the policy's OAIC route then does not exist | Recommend opting in under s 6EA | Yes |
| 9 | P2-12, Q-8 | Self-managed email and SMS: outgoing mail (port 25) is often blocked by server providers by default and a new server's address has no sending reputation; SMS (and calls) in Bangladesh must go through BTRC-licensed providers (the BTRC cancelled 22 A2P aggregator certificates in 2026 and 41 licences earlier) | The privacy policy lists a licensed Bangladeshi SMS and telephone provider beneath Owletly's own software; email self-hosted or through a relay | Yes (choose providers) |
| 10 | P2-09, P2-05, B-10, NEW-7 | "Upgrades like Claude's" (immediate, pro rata) and per-module billing versus the build (bundled plans; the Bangladesh rail applies changes at the next cycle; bKash Subscription Payment is a fixed amount) | Terms describe the decided behaviour. **Built 2026-12-07 (billing.md §3.11):** the modular plan with immediate prorated upgrades and period-end removals; the interim text went on 2026-12-23. The bKash email asks about variable debits | Done (engineering) |
| 11 | B-10 | owlEDU "free on every plan" (yes to all three) versus "every module separately billed, a one-person business need not pay for owlEDU" | TODO in the terms | Yes |
| 12 | B-08 | "Option 2 and 3": "only paid plans can hide 'Powered by'" and "always shown" cannot both hold; the build lets any plan hide it | Footer written for option 2 | Yes (minor) |
| 13 | NEW-16 | Automatic catalog disconnect with human fallback is decided but not built (the build flags the catalog for an operator) | **Built 2026-12-08 (P2i):** data-deletion.md describes the automatic disconnect and the 7-day review | Done (engineering) |

## Sources checked for these drafts (accessed 2026-12-07)

* OAIC, "Automated decision-making transparency" resources and APP guidelines chapter 1 (APP 1.7-1.8 apply from
  10 December 2026): <https://www.oaic.gov.au/news/media-centre/new-resources-on-transparency-for-use-of-ai-and-automated-decision-making>,
  <https://www.allens.com.au/insights-news/insights/2026/06/automated-decision-making-transparency-what-app-entities-need-to-know-about-the-app-1-amendments/>
* OAIC, opting in to the Privacy Act (s 6EA) and small business coverage:
  <https://www.oaic.gov.au/privacy/privacy-guidance-for-organisations-and-government-agencies/organisations/opting-in-to-the-privacy-act>,
  <https://www.oaic.gov.au/privacy/privacy-for-organisations/small-business>
* Shopify, FAQ on the Partner Program Agreement and API Terms (effective 2026-02-27; AI training restriction):
  <https://help.shopify.com/en/partners/help-support/faq/ppa>
* Meta, Terms for WhatsApp Business Platform §4.7 (last modified 2026-09-23):
  <https://www.facebook.com/legal/Meta-Terms-for-WhatsApp-Business-Platform>
* Meta Platform Terms §3.a (prohibited practices), §3.c (sharing), §3.d (deletion), §4 (privacy policy):
  <https://developers.facebook.com/terms/dfc_platform_terms/>
* Unfair contract terms penalties for standard-form contracts with small businesses from 9 Nov 2023:
  <https://www.accc.gov.au/media-release/businesses-urged-to-remove-unfair-contract-terms-ahead-of-law-changes>
* BTRC and A2P SMS aggregators in Bangladesh:
  <https://www.thedailystar.net/business/organisation-news/news/btrc-cancels-certificates-22-sms-service-companies-4119116>,
  <https://today.thefinancialexpress.com.bd/print/btrc-cancels-41-a2p-sms-aggregators-licences-1738173758>
* Amazon SP-API policies (Acceptable Use Policy, Data Protection Policy): the exact clause text was not readable by
  automated fetch on 2026-12-07; the 30-day retention rule is from [`integrations/amazon.md`](../../architecture/integrations/amazon.md) §4.
  Read the current AUP in Seller Central before relying on any Amazon-specific wording.
* Everything about Bangladesh: [`../bangladesh-payments-and-bkash.md`](../bangladesh-payments-and-bkash.md) (sources accessed 2026-12-02).

## Counsel status

| Date | Reviewer (firm, person) | Scope | Outcome |
|---|---|---|---|
| — | — | — | **Not reviewed.** The founders accepted publishing without review (P1-05, P1-20); record the person who accepts each publication in the decision log. |
