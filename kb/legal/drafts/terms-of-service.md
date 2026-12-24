# Owletly Terms of Service (merchant terms)

> Status: **Draft — not legal advice. Not reviewed by a lawyer.** · Owner: Founders (Lumetrix · Owletly team) ·
> Created 2026-12-07 · Drafted by engineering (outreach and legal drafting role, AI-assisted) ·
> Counsel status: **none** (P1-05: no advisers until revenue; P1-20: "the safest standard procedures without hiring a lawyer")
>
> Basis: Australian law as the founders chose (P1-18, P1-19: "Australian data law and legalities as we have done with
> Rolestash"), the Australian Consumer Law and its unfair-contract-terms rules for small businesses, and Owletly as built:
> D-587 (Owletly never holds buyers' money), D-742 (channel money is recorded, never held), ADR-0021 (payment rails),
> ADR-0025 (connect), D-746 (open platform; platform data never trains models), billing.md (plans, dunning, refunds).
> Founders' answers used: A-21, B-01, B-08, B-10, NEW-4, NEW-7, NEW-18, NEW-19, NEW-27, NEW-32, P1-07, P1-09, P1-15,
> P1-16, P1-20, P2-05, P2-07, P2-09, P2-14, Q-1, Q-7, Q-8, C-15.
>
> How to read this file: the text between the two horizontal rules is the page to publish. `[TODO: …]` marks a fact only
> the founders can supply. `<!-- NOTE … -->` comments explain a drafting choice or a conflict and are deleted before
> publishing. Publish gates and the list of founder facts: [README](README.md).

> [!WARNING]
> **Draft — not legal advice.** Written by engineers and an AI assistant, none of whom is a lawyer. It has not been
> reviewed by an Australian or a Bangladeshi lawyer. Standard-form contracts with small businesses are covered by the
> Australian unfair-contract-terms rules, which carry penalties since 9 November 2023; a one-off review by an Australian
> lawyer before the first paying merchant is recommended even under P1-05 (see README, "Conflicts").

---

# Owletly Terms of Service

**Effective date:** [TODO: date of publication] · **Version:** 1.0 (draft)

These terms are a contract between your business and us. Please read them. They are written in plain English on
purpose; where a word has a special meaning it is explained in section 2.

## 1. Who we are and who you are dealing with

1.1 **Owletly** is a trading name of **[TODO: Lumetrix legal name, for example "Lumetrix Pty Ltd"]**
(ABN [TODO], ACN [TODO, if a company]), of [TODO: registered address], Australia ("**Owletly**", "**we**", "**us**").
We develop, own and run the Owletly software and the websites at owletly.com and its subdomains.

<!-- NOTE (NEW-4, B-01): "Owletly" must be registered as a business name of Lumetrix with ASIC before these pages are
published or the first invoice is issued (Business Names Registration Act 2011). If Lumetrix is a company, the
Corporations Act 2001 s 153 requires its legal name and ACN or ABN on its public documents, which include invoices and
this contract. That is why the legal name stays here even though the brand is "Owletly" and the issuer line is
"Lumetrix · Owletly team" (B-01). An invoice reading only "Owletly team" (NEW-4) would not meet s 153 for a company. -->

1.2 **If your workspace is registered in Bangladesh,** your subscription is still sold and invoiced by us, in
Bangladeshi taka. Your VAT invoices (Mushak-6.3) are issued in our name and carry our registration, and you pay them
through the bKash or Nagad payment link on the invoice. If a Bangladesh-registered business collects those payments for
us, your invoice names it as our collection agent, with its BIN; it collects on our behalf and is not a party to this
contract. [TODO: delete the last sentence if no collection agent is appointed before publishing.]

<!-- NOTE (D-1675, 2026-12-22; ADR-0028; revised 2026-12-23, beta E15): Lumetrix is Owletly's sole owner, seller of
record and invoice issuer in every market; billing's `issuer` setting prints its legal name and ABN on both rails
(D-1697, D-1698). The earlier clause named a "Bangladesh licensee" selling and invoicing in its own name; nothing in the
build does that any more. A Bangladesh-registered entity, if one is ever needed to hold the bKash or Nagad merchant
account (ADR-0021: the wallets need a local entity), acts only as a licensed collection agent: billing's setting
`bd_collection_agent` adds "Collected on behalf of the seller by <name>, BIN <bin>" to Bangladesh invoices and nothing
else changes. How the wallets are held (CF-01) stays open and no Bangladesh money rail opens before it is answered
(D-1694). The brand, the app and every other page stay "Owletly" (B-01); the privacy policy names countries, not
companies (APP 8). -->

1.3 **Contact us:** support [TODO: support@owletly.com] · privacy questions privacy@owletly.com · legal notices
[TODO: legal@owletly.com] · post [TODO: address].

1.4 **You** are the business that creates or uses an Owletly workspace. The person who accepts these terms confirms that
they are at least 18 and have authority to bind the business. Owletly is for businesses (including sole traders), not for
personal or household use.

## 2. Words with a special meaning

* **Workspace**: your business's account on Owletly, with its own users, data and settings. One workspace can hold
  several companies, branches and locations.
* **Modules**: the parts of Owletly you can subscribe to, for example owlERP (books, stock, order risk checks, profit),
  owlKEEPER (the AI sales agent, inbox, checkout links, customer records), owlLIVE (live selling), owlEDU (lessons),
  owlXR (3D and try-on), connect (sales channels) and future modules.
* **Shoppers**: your own customers and the people who contact your business.
* **Platforms**: services you connect to Owletly, for example Shopify, WooCommerce, Daraz, Amazon, Whop, Facebook,
  Instagram, WhatsApp, the Meta catalog, Google Merchant Center and AliExpress, and your payment, courier and telephone
  providers.
* **Your data**: everything you, your staff, your shoppers or your platforms put into your workspace.
* **Platform data**: the part of your data that comes from a platform's API (for example orders imported from Daraz).
* **AI features**: features that use artificial-intelligence models (section 9).

## 3. What Owletly is, and what it is not

3.1 Owletly is software that helps you run your business: sell on several channels, answer shoppers, take orders, keep
stock right, check cash-on-delivery orders for fake-order risk, book couriers, keep your books and see your profit.

3.2 **You are the seller.** Every sale through Owletly is a sale between you and your shopper. You are the seller of
record and the merchant of record. You set your prices, describe your products, deliver them and handle returns,
refunds, complaints and warranties. Owletly is not a party to your sales and is not a marketplace.

3.3 **We never hold your shoppers' money.** Owletly never takes, holds, pools, routes or forwards payments from your
shoppers, takes no cut of them and pays nothing out to you. When a shopper pays online, the money goes straight from the
payment provider into **your own** account with that provider, under **your own** agreement with it. Owletly only creates
the payment request on your behalf, checks the result and records it in your books. Owletly has no wallet, store credit
or balance for you or your shoppers.

3.4 **Money a platform collects** (for example Daraz cash on delivery or an Amazon order) stays between you and that
platform. Owletly records what the platform says it owes you and what it paid you; it never receives that money.

3.5 **You keep your own accounts.** You use your own courier accounts (for example Steadfast, Pathao or RedX), your own
payment accounts and your own platform accounts. Owletly connects to them for you. Courier charges, payment fees and
platform fees are between you and those providers.

3.6 **Suppliers.** If you source products through Owletly (for example from AliExpress), you order from and pay the
supplier yourself, in your own supplier account. Owletly never pays a supplier on your behalf. Where you turn on
automatic ordering for a supplier you trust, Owletly places the order in your supplier account on your instructions,
and you remain responsible for it.

3.7 **Your legal duties stay yours.** Owletly's defaults are designed to make the lawful way the easy way, but you are
responsible for following the laws that apply to your business, for example (in Bangladesh) the Digital Commerce
Operation Guidelines 2021 and the Consumer Rights Protection Act 2009, and your tax obligations. Owletly does not give
legal, tax or accounting advice.

## 4. Your workspace, users and keys

4.1 You choose who can use your workspace and what each person may do (roles). You are responsible for everything done
through your workspace by your users, by your API keys and by any AI assistant or tool you connect.

4.2 Keep passwords and keys secret. Tell us at once at [TODO: support email] if you think someone has misused your
account. Two-step sign-in is available to every user, and we ask owners and admins to switch it on. We may make it
mandatory for owners and admins; your workspace is told at least 7 days before that applies to it.

<!-- NOTE (D-1682, beta E4): two-step login exists for everyone; the identity setting `owner_two_step` (optional, the
default, or required; global with a per-workspace override) flips the requirement with a 7-day grace and a banner. -->

4.3 **API keys and your own AI assistant.** You can create API keys and connect your own AI assistant (for example
Claude or ChatGPT) or automation tool through Owletly's API, webhooks and MCP server. Keys you create are limited by the
scopes and role you choose; new keys default to the Sales role and Admin must be chosen deliberately. Owletly may ask a
person in your workspace to confirm an action above an amount you or we set. Actions taken with your keys are your
actions. Your AI provider's own terms and privacy policy apply to what you send it.

## 5. Modules, prices and tax

5.1 **Pay for what you use.** Each module is priced and billed separately. You choose the modules you want, and Owletly
shows the final price for your selection before you pay. Prices are set out at https://owletly.com/pricing and in your
workspace. [TODO: the module price list, P2-05 and P2-14: "a premium experience, not cheap".]

5.2 **Prices include tax.** Prices shown include any VAT or GST we must charge. In Bangladesh that is VAT at the rate
that applies to our service [TODO: rate, see the note]. Customers outside Australia and Bangladesh are businesses
buying for their business; where the law of your country makes you account for the tax yourself (reverse charge), our
invoice says so and charges no Australian GST.

<!-- NOTE (P1-03, P1-06, P1-07): the founders chose 5 % VAT (IT-enabled services) for the Bangladeshi subscription and
real tax invoices before an adviser's sign-off, at their recorded risk. The research default is 15 %, which cannot
under-collect. Because prices are tax-inclusive, a wrong rate changes the licensee's margin, not the customer's price.
P1-04 (an adviser checks one real invoice) conflicts with P1-05 (no advisers until revenue): see README. -->

5.3 **owlEDU.** [TODO, B-10: either "owlEDU lessons are free on every plan and you can switch them off" or "owlEDU is a
separately billed module". The founders answered "yes" to "free on every plan" and also wrote that a one-person business
need not pay for owlEDU. The alpha plan (P2a, P2s, CF-31) reads both together as the first option; use it unless the
founders choose otherwise.]

5.4 **Usage limits.** Some modules have usage limits (for example users, AI conversations or order risk checks). Your
workspace shows your usage and tells you when you are close to a limit. If you go over a limit we will tell you and
offer a larger allowance; we will not charge for extra usage without your agreement.

<!-- NOTE (P2-14, as built): usage counts and the "near" and "over" notices are billing's `billing.usage.near` /
`billing.usage.over` (billing.md); action tokens (ADR-0027) are shown with their balance. The TODO of 2026-12-07 is
closed (review 2026-12-23). -->

5.5 **Trials, early access and pilot prices.** We may offer a free trial, a free admin-managed plan during early testing,
or a discounted price for pilot merchants. The offer tells you how long it lasts and what happens when it ends. Before a
trial ends we tell you what continuing will cost; if you do not pay, your workspace moves to [TODO: the free plan, or
suspension, per the billing setting `trial_end_action`] and you are not charged.

5.6 **Price changes.** We may change prices for future billing periods. We will tell you at least 30 days before a price
increase applies to you. If you do not accept it, you may cancel before it applies.

## 6. Paying for Owletly

6.1 **Billing period.** Subscriptions are billed monthly or yearly in advance, in the currency of your country's rail:
Bangladeshi taka through bKash or Nagad (Bangladesh), or US or Australian dollars by card through Stripe (elsewhere).

6.2 **Bangladesh.** For each billing period we issue an invoice and a payment link; you pay through bKash or Nagad into
the merchant account named on the invoice (ours, or our collection agent's, section 1.2). If you choose automatic
renewal and the provider offers it, the provider debits
the agreed amount on the agreed dates and sends you a message before each debit; you can cancel it in Owletly or in the
provider's app. [TODO: delete the automatic-renewal sentence if bKash does not enable it (P1-14).]

6.3 **Everywhere else.** Stripe charges your card automatically at the start of each period. Card details are entered
only on Stripe's page; Owletly never sees or stores your full card number.

6.4 **VAT withheld at source (Bangladesh).** If your business must withhold VAT from our invoice, give us your BIN when
you pay. An operator reviews it, and you must send us the withholding certificate (Mushak-6.6) within 30 days. If the
certificate does not arrive, we will ask you to pay the amount withheld.

6.5 **Late payment.** If an invoice is unpaid on its due date we remind you in your workspace (on the due date, and 3
and 7 days later). After the last reminder you have a further 7 days of grace. If it is still unpaid, we may suspend
your workspace (about 14 days after the due date). While your workspace is suspended you cannot use it, but when you
sign in we show you the unpaid invoice and its payment link; your data is kept, and nothing is deleted because of
non-payment. A workspace is deleted only when one of its owners closes it (see our data deletion page) or asks us to.
Paying restores the workspace at once.

<!-- NOTE (review 2026-12-23, beta E15): as built, the dunning reminders are notices in the console (billing.md §3.3)
and a suspended owner is shown the invoice and its pay link at sign-in (`contracts.SuspendedPayment`, billing.md §10).
Owletly's own mail exists since ADR-0026 (notify), and billing already mails invoice documents and token balances
through it, but the dunning reminders do not go through notify yet (reported 2026-12-23): add "and by email" here once
they do. "Within 90 days" went with the retention review: nothing deletes a workspace for non-payment; the owner's
closure flow (E7, 30 days after confirmation) is the only deletion (privacy policy §9, data-deletion.md). -->

## 7. Changing modules, cancelling and refunds

7.1 **Adding a module or upgrading** takes effect straight away (in Bangladesh, as soon as you pay the one-off
pro-rata amount by bKash or Nagad; by card it is charged at once). You pay a pro-rata amount for the rest of the current
billing period, and the new price applies from the next period.

7.2 **Removing a module or downgrading** takes effect at the start of your next billing period. Until then you keep what
you paid for.

7.3 **Cancelling.** You can cancel at any time in your workspace. Cancellation takes effect at the end of the current
billing period; you are not charged again. You keep access until then.

<!-- NOTE (P2-09 "plan upgrades work like Claude's"; as built since 2026-12-07, billing.md §3.11, review 2026-12-23):
7.1 to 7.3 describe the modular plan as built: a module added to a paid plan starts at once with a prorated `upgrade`
invoice for the rest of the period (on bKash or Nagad a one-off pay link; the module starts when it is paid, at once
when nothing is due), a removed module stays until the period end and is not renewed, a cancellation ends with the
paid period. The interim text ("changes apply from your next billing period") is no longer needed. -->

7.4 **Refunds.** Fees for a billing period that has started are not refundable for unused time, except:

* **paying twice or too much:** we refund the extra to the wallet, card or account it came from, unless you ask us in
  writing to keep it as a credit on your next invoice;
* **our mistake:** if we charged you wrongly, we refund the wrong amount;
* **if we end the service** for reasons that are not your fault (section 15.3), we refund the unused part of the period;
* **where the law requires** a refund (section 13).

7.5 Refunds go back the way you paid. Some providers limit refunds (for example bKash allows refunds within 60 days of
the payment); after that we refund by bank transfer. We issue a credit note for every refund.

## 8. Connecting your sales channels and providers

8.1 **You authorise us** to connect to the platforms you choose, using the access you grant, to do what you ask: import
products, orders and payouts, publish listings, keep stock in step, send tracking, reply to chats and the other features
you turn on.

8.2 **Platform terms apply to you.** You must have the right to connect each account and must follow each platform's own
terms and policies (for example Meta's messaging rules, including the 24-hour reply window, and each marketplace's
seller rules). A platform can change or withdraw its API, limit access or suspend your account; we are not responsible
for that, and some features may stop working as a result.

8.3 **Official ways only.** Owletly uses platforms' official APIs only. It does not scrape websites, use automated
browser sessions in your seller centres, or use one business's login for another business.

8.4 **What we do with platform data.** We use platform data only to provide Owletly to you. We do not sell it, we do not
share one business's platform data with another business, and we do not use platform data to train AI models. The one
exception is your own website shop (for example WooCommerce): delivery results of its cash-on-delivery orders take part in
the Owletly network (section 10.2) if your site tells your shoppers so. Some
platforms limit how long buyer details may be kept (for example, Amazon buyer names, contacts and addresses are erased 30
days after the order closes); Owletly enforces those limits automatically, which may remove buyer details you still
want.

<!-- NOTE (publish gate, engineering): 8.4 promises that one business's platform data never reaches another business.
As built (shield P2v 2026-12-07, shield.md §10.1): outcomes and placements of orders imported from a third-party
platform (Shopify, Amazon, Daraz, Whop, Meta catalog, Google) never reach the network, rows contributed before were
withdrawn, and WooCommerce orders contribute only with shield setting `network_share_woocommerce` (the merchant's own
site tells shoppers, section 10.4). Review 2026-12-08: a fake-order report citing such an order is kept for the
reporting business only, too. Still open (founders' question, alpha-plan §11): a report filed by phone or contact
without an order is shared like any report. -->


8.5 **WhatsApp and Meta.** WhatsApp runs on your own WhatsApp Business account and number, and Meta bills you directly
for WhatsApp conversations. Meta may require that its users can remove Owletly's access and ask for their data to be
deleted; see our [data deletion page](data-deletion.md).

8.6 **Stock and overselling.** Owletly keeps one stock count for all your channels and pauses a product everywhere if a
channel sells stock you no longer have. Channels report sales with delays we do not control, so Owletly reduces but
cannot rule out overselling. Check stock-critical sales yourself.

8.7 **Disconnecting.** When you disconnect a channel, we delete the access credentials, stop syncing and erase buyer
details that came only from that channel. Your orders and books entries stay in your workspace.

## 9. AI features

9.1 **What they do.** Owletly's AI features include an AI sales agent that answers your shoppers in your business's name
(owlKEEPER), automated order-confirmation calls, a listing writer and suggestions that help you run the business. Where
you turn on automation, Owletly can act for you within the rules, limits and approvals you set; the owner decides and
Owletly carries out.

9.2 **They speak for you.** Messages, calls and listings produced by AI features are sent in your business's name, and
you are responsible for them as if your staff had sent them. The AI agent quotes only the prices, stock and offers in your
Owletly data and hands the conversation to a person when it is unsure or the shopper asks for one. Review the settings,
templates and approval limits before you switch features on.

9.3 **AI makes mistakes.** AI output can be wrong, incomplete or unsuitable. Check anything important before you rely on
it. Do not use AI features to make decisions about a person that need a human, such as refusing someone because of who
they are.

9.4 **Automated calls.** Every automated call says at the start that it is automated and names your business, and
respects calling hours and requests not to be called. Owletly places automated calls only through a licensed telephone
provider and only where the law allows; until then confirmation calls are a manual call list for your staff.

9.5 **Which models.** We run AI features on our own models and, where you switch it on, on third-party AI providers whose
terms do not allow them to train on your data. We remove names, phone numbers and exact addresses from what we send to a
third-party AI provider unless the task needs them.

9.6 **Improving Owletly's AI.** We do not use your shoppers' personal information or platform data to train AI models.
We may improve Owletly's own models using information about how Owletly is used that does not identify you or anyone
else, and, **only if you opt in** (off by default, and you can opt out at any time), content you create in Owletly, such
as product descriptions and templates, with personal information removed.

<!-- NOTE (conflict NEW-19 and A-11 versus platform terms; needs the founders): NEW-19 says "platform data will train
our in-house AI model". The platforms forbid it: Shopify's API terms (effective 2026-02-27) say merchant and customer
data, "including derived or aggregated data", may not be used to develop or train AI or machine-learning systems without
Shopify's explicit written consent, or the merchant's for merchant-specific data; Meta's WhatsApp Business Platform terms
(§4.7, last modified 2026-09-23) forbid using WhatsApp Business Platform data to create, develop, train or improve AI
systems, except fine-tuning a model for the business's exclusive use; Meta Platform Terms §3.a.v forbids building or
augmenting user profiles without consent; the Daraz Data Protection Policy and Amazon's policies were accepted under
D-746 ("never used to train models"); security.md §8.3 requires providers that exclude training. 9.6 is the closest
compliant version of the founders' goal: own models trained on de-identified usage data, opt-in merchant-authored content,
synthetic data and licensed Bangla corpora. A per-merchant fine-tune for that merchant's exclusive use is possible later
with the merchant's written consent (Shopify, WhatsApp) and needs its own clause. -->

## 10. Order risk checks and the Owletly network

10.1 Owletly's order risk check (part of owlERP) scores cash-on-delivery orders for the risk of a refused or fake order
and suggests what to do: approve, confirm by call, or ask for an advance delivery fee. A score is an estimate, not a fact
about a person. You decide what to do with each order and can change the rules.

10.2 **The Owletly network.** Unless you switch it off in your settings, your workspace shares delivery outcomes
(delivered, refused, returned) for your orders with the Owletly network and receives risk signals from it. The network
holds only a keyed pseudonym of the phone number, the outcome and dates; never names or addresses. Other businesses see
only a score and reasons, never your data or your identity. If you switch it off, you neither share nor receive.

10.3 You must report outcomes and fake orders truthfully, and only for your own orders. You must not try to find out who
is behind a pseudonym or which business reported an outcome.

10.4 You must tell your shoppers that you use fraud checks. Owletly's shopper pages do this for you
([footer text](shopper-page-footer.md)); for your own website or chats, include it in your own privacy notice.

10.5 **Advance delivery fees (Bangladesh).** If you ask a shopper to pay an advance on a cash-on-delivery order, Owletly
shows the shopper your refusal policy in Bangla before they pay, and by default lets you keep at most the stated delivery
cost if they refuse a correct delivery, follows the 48-hour and 10 % limits for goods not ready to ship, and refunds
cancelled advances within 3 days. Changing these defaults is your decision and your responsibility.

## 11. Your data

11.1 **You own your data.** You give us a non-exclusive licence to host, copy, process, transmit and display your data
only as needed to provide, secure and support Owletly, to follow your instructions, to keep records the law requires and
to improve Owletly as described in 9.6. This licence ends when your data is deleted.

11.2 **Your shoppers' personal information.** We handle your shoppers' personal information on your behalf and on your
instructions, under the data terms in Schedule A. You are responsible for having a lawful basis to collect it and for
giving your shoppers the notices and choices the law requires.

11.3 **Our people.** Only our team and our Bangladesh licensee's team see your workspace, and only when needed for
support, security, billing or the law. Viewing sensitive areas (channel connections, Meta settings, API keys) requires a
recorded reason, and every view is logged.

11.4 **Export and deletion.** You can export your data while your workspace is active. After your subscription ends,
we keep your data for [TODO: 90] days so you can come back or export it, then delete it, except records the law requires
us to keep (for example our own invoices, which in Bangladesh are kept for 12 years). Backups are overwritten within
[TODO: 14] days.

11.5 Our [privacy policy](privacy-policy.md) explains how we handle personal information about you and your users.

## 12. Intellectual property, feedback and confidentiality

12.1 We own Owletly, its software, designs, AI models, lessons and documentation, and the names Owletly, owlERP,
owlKEEPER, owlLIVE, owlEDU and owlXR. While your subscription is active we give you a non-exclusive, non-transferable
right to use Owletly for your business under these terms. You may not copy, resell, reverse-engineer or build a
competing product from Owletly, except as the law allows.

12.2 **Feedback.** If you send us ideas or feedback, we may use them freely and without payment.

12.3 **Confidentiality.** Each of us keeps the other's non-public information confidential, uses it only for this
contract and protects it with reasonable care, except information that is public, already known, independently
developed or that the law requires to be disclosed.

12.4 **"Powered by Owletly".** Shopper pages may show a small plain-text line "Powered by Owletly". [TODO, B-08: on paid
plans you can switch it off.]

## 13. The Australian Consumer Law

13.1 Our services come with guarantees that cannot be excluded under the Australian Consumer Law where it applies to you.
Nothing in these terms excludes, restricts or changes those guarantees or any other right you have under a law that
cannot be excluded, in Australia, Bangladesh or your own country.

13.2 Where the Australian Consumer Law lets us limit our liability for a failure to meet a guarantee about services that
are not of a kind ordinarily acquired for personal, domestic or household use, our liability is limited to supplying the
services again or paying the cost of having them supplied again.

## 14. Our responsibility to you

14.1 **What we promise.** We will provide Owletly with reasonable care and skill, keep your data secure as described in
Schedule A and our privacy policy, and fix problems we are responsible for within a reasonable time.

14.2 **What we do not promise.** Except as stated in these terms and the guarantees in section 13, Owletly is provided
"as is". We do not promise that it will be uninterrupted or error-free, that platforms, providers or couriers will keep
working with it, that AI output or risk scores will be correct, or that it will meet a particular business result. During
early access (alpha, pilot) features may change or be removed.

14.3 **Limits.** To the extent the law allows:

* neither of us is liable to the other for loss of profit, revenue, goodwill or data, or for indirect or consequential
  loss; and
* each party's total liability under or in connection with these terms in any 12 months is limited to the fees you paid
  for Owletly in those 12 months (or AUD 100 if you paid nothing).

14.4 The limits in 14.3 do not apply to a party's fraud or wilful misconduct, to death or personal injury caused by
negligence, to your obligation to pay fees, or to a breach of section 12.3 (confidentiality) or Schedule A (personal
information).

14.5 **Your responsibility.** You are responsible for claims by third parties (for example your shoppers, a platform or a
regulator) arising from your products and sales, the content you or your AI features publish in your name, or your
breach of these terms or of a platform's terms, except to the extent that we caused or contributed to them.

## 15. Suspension and ending the contract

15.1 **You** may cancel at any time (section 7.3).

15.2 **We may suspend** all or part of your workspace, with notice where practical: for unpaid fees (section 6.5); if you
seriously breach these terms or the [acceptable use policy](acceptable-use.md); if a platform, provider or authority
requires it; or to stop harm to shoppers, other businesses or Owletly. We may also pause a feature for everyone to deal
with an incident. We lift a suspension as soon as the reason is fixed.

15.3 **We may end** your subscription: for a serious breach you have not fixed within 14 days of our notice (or at once
if it cannot be fixed or is illegal); or for any reason with at least 30 days' notice, refunding any prepaid fees for the
period after the end date.

15.4 When the contract ends, section 11.4 applies to your data, and sections 3.2 to 3.7, 7.4, 11, 12, 13, 14, 15.4 and
17 continue.

## 16. Changes to Owletly and to these terms

16.1 We improve Owletly all the time and may change features. We will not remove a major feature you pay for during your
billing period without notice and a fair remedy.

16.2 We may update these terms. We will give you at least 30 days' notice in your workspace and by email of a change
that is significantly worse for you. If you do not accept it, you may cancel before it takes effect and receive a
pro-rata refund of prepaid fees. Other changes take effect when published.

## 17. General

17.1 **Law and courts.** These terms are governed by the law of [TODO: Australian state or territory, the same as
Rolestash's terms]. Each party submits to the courts of that state or territory and the federal courts of Australia. If
your workspace is registered in Bangladesh, this does not remove rights you have under Bangladeshi law that cannot be
excluded.

<!-- NOTE (P1-19, P1-18): the founders chose Australian law. A choice of law does not switch off mandatory Bangladeshi law
for Bangladeshi merchants and shoppers (Personal Data Protection Ordinance 2025 as amended in 2026, the Digital Commerce
Operation Guidelines 2021, the Consumer Rights Protection Act 2009). Where the Bangladesh licensee (1.2) contracts with
Bangladeshi merchants, its part of the contract may need Bangladeshi law; ask when the Bangladeshi lawyer is engaged. -->

17.2 **Disputes.** Before going to court, contact us at [TODO: legal notices email] and we will both try in good faith to
resolve the dispute within 30 days. This does not stop either of us seeking urgent relief.

17.3 **Notices.** We send notices to your workspace and to the owner's email address. You send notices to
[TODO: legal notices email].

17.4 **Events outside our control.** Neither of us is liable for a delay or failure caused by events beyond reasonable
control, such as a platform or network outage, a natural disaster or a government action, other than an obligation to
pay.

17.5 **Transfer.** You may transfer this contract only with our written consent. We may transfer it to a company that
takes over Owletly, or to a related company, if your rights are not reduced; we will tell you.

17.6 **Other.** These terms, the acceptable use policy and any order form are the whole agreement about Owletly. If a
part is invalid, the rest stays in force. Not enforcing a right is not a waiver. Nothing here makes either party the
other's partner, employee or agent. If we provide a translation, the English version prevails.

---

## Schedule A: Data terms for your shoppers' personal information

A1. **Roles.** You decide why and how your shoppers' personal information is handled. We handle it only to provide
Owletly, on your instructions (these terms, your settings and your actions in Owletly), and as the law requires.

A2. **Our team.** Everyone who can access your data is bound by confidentiality, and access is limited to what their work
needs and logged.

A3. **Security.** We protect your data with measures suited to the risk, including encryption in transit, encryption of
stored credentials and secrets, passwords stored only as hashes, separation of each workspace's data in the database,
pseudonymised phone numbers in the network, access logging and regular backups.

A4. **Service providers.** We use service providers (for example hosting, messaging and, where you switch it on, AI
providers) listed in our privacy policy. We require them to protect the data at least as well as these terms, and we
remain responsible for them. We will tell you about a new kind of provider before it handles your shoppers' information.

A5. **Where data is held.** Your data is stored on servers in [TODO: Singapore, provider name] and may be accessed from
Australia and Bangladesh, and by the platforms and providers you connect, in the countries listed in our privacy policy.

A6. **Breaches.** If we become aware of unauthorised access to, or loss of, your shoppers' personal information, we will
tell you without undue delay (and aim to do so within [TODO: 72] hours), give you the information we have and help you
meet your own obligations to notify.

A7. **Requests.** If a shopper asks us to see, correct or delete their information, we pass the request to you unless
the law requires us to answer. We help you answer requests you receive.

A8. **End.** When your data is deleted under section 11.4 we delete your shoppers' personal information, except where
the law requires us to keep it.

A9. **The Owletly network** (section 10.2) is the one place where we, not you, decide how the information is used. Our
privacy policy covers it.
