# Owletly Privacy Policy

> Status: **Draft — not legal advice. Not reviewed by a lawyer.** · Owner: Founders (Lumetrix · Owletly team) ·
> Created 2026-12-07 · Drafted by engineering (outreach and legal drafting role, AI-assisted) ·
> Counsel status: **none** (P1-05, P1-20)
>
> Basis: the Privacy Act 1988 (Cth) and the Australian Privacy Principles (APPs), as the founders chose (P1-18: "standard
> Australian standards for data protection"; P1-19: privacy@owletly.com and "Australian data law and legalities as we
> have done with Rolestash"), including APP 1.7 and 1.8 (automated decisions), which apply from **10 December 2026**
> (Privacy and Other Legislation Amendment Act 2024). Facts about the product: security.md §5 and §6 (personal data,
> retention, pseudonymisation), §8.3 (data sent to AI providers), fraud-scoring.md (the network), integrations/meta.md
> §8 and §12.1 (Conversions API, data deletion), integrations/amazon.md §4 (30-day erasure), connect.md §2, §9, §10,
> checkout.md §10, ai.md §8 (voice calls), D-587, D-746.
> Founders' answers used: B-01, NEW-2, NEW-4, NEW-9, NEW-14, NEW-16, NEW-17, NEW-19, A-11, F-3, Q-3, Q-8, Q-9, P1-15,
> P2-12.
>
> `[TODO: …]` = a fact only the founders can supply. `<!-- NOTE … -->` = drafting note, delete before publishing.
> Publish gates: [README](README.md).

> [!WARNING]
> **Draft — not legal advice.** Written by engineers and an AI assistant, none of whom is a lawyer. Two things must be
> settled before publishing (README, "Publish gates"): whether Lumetrix is covered by the Privacy Act or opts in
> (section 1.3 note), and that every statement below still matches the product on the day it goes live.

---

# Owletly Privacy Policy

**Last updated:** [TODO: date of publication]

## 1. About this policy

1.1 **Owletly** is a trading name of **[TODO: Lumetrix legal name]** (ABN [TODO]), an Australian business ("**Owletly**",
"**we**", "**us**"). We make Owletly, software that businesses use to run their shops: orders, stock, accounts, customer
chats, sales channels, fraud checks and lessons, at owletly.com and its subdomains (app.owletly.com, api.owletly.com,
pay.owletly.com). We sell and run Owletly ourselves in every country, Bangladesh included.

<!-- NOTE (D-1675, 2026-12-22; review 2026-12-23): Lumetrix is the sole owner and operator; the "local operations
partner under licence" of the first draft does not exist in the build. A Bangladesh-registered collection agent for
bKash or Nagad payments, if one is ever appointed (ADR-0028), is a payment recipient (section 5.2), not an operator. -->

1.2 This policy explains what personal information we handle, why, who we share it with, where it goes, how long we keep
it and how you can see, correct or delete it.

1.3 We handle personal information in line with the Australian Privacy Principles in the Privacy Act 1988 (Cth). Where you
live in a country whose law gives you more rights (for example Bangladesh's personal data protection law), we respect
those rights too.

<!-- NOTE (needs the founders before publishing): the Privacy Act generally exempts small businesses with an annual
turnover of AUD 3 million or less, unless, for example, they trade in personal information. If Lumetrix is such a
business and is not otherwise covered, its promises here are voluntary and the Office of the Australian Information
Commissioner (OAIC) could not take complaints about it. Recommended: opt in under s 6EA of the Privacy Act (free; the OAIC
form asks for a link to this policy; the trading name and ABN then appear on the OAIC's public opt-in register). Whether
the Owletly network (section 5.4) counts as "trading in personal information" is a question for a lawyer; opting in
makes the answer irrelevant. -->

1.4 **Contact:** privacy@owletly.com · post: [TODO: postal address], Australia.

## 2. Our two roles

2.1 **Our own customers and visitors.** For business owners and their staff who use Owletly, alpha testers, people who
visit our websites or contact us, and people who connect their Facebook, Instagram or WhatsApp to Owletly, we decide how
your information is handled. This policy applies in full.

2.2 **Information we handle for businesses.** A business that uses Owletly puts in information about its own customers
("**shoppers**"): names, phone numbers, delivery addresses, orders and chats. We handle that information **on the
business's behalf and on its instructions**. The business decides what it collects and why, and its own privacy notice
applies. If you are a shopper, please contact the shop first; we will help the shop answer you, and you can always write
to us.

2.3 **The Owletly network.** One part of Owletly is ours, not the business's: the fraud-check network described in
section 5.4. For the network, we decide how the information is handled.

## 3. What we collect

| About | What | How we get it |
|---|---|---|
| **Business owners and staff** | Name, email address, phone number, role, password (stored only as a one-way hash), language; the business's name, address, country, registration and tax numbers (for example trade licence, BIN, ABN); invoices, payment references (such as a wallet transaction ID, and for cards only the brand, last four digits and expiry from Stripe, never the full card number); sign-ins and a record of changes made; support messages and feedback; owlEDU lesson progress and quiz results | From you, your business and our payment providers; logs from your use of Owletly |
| **People who connect Facebook, Instagram or WhatsApp** | Facebook name and app-scoped user ID, access tokens (stored encrypted), the Pages, Instagram accounts, WhatsApp number and catalog you chose, and a WhatsApp PIN | From Meta when you connect |
| **Shoppers** (handled for the business) | Name, phone number, delivery address and district; orders, prices and payment status; transaction references (never wallet PINs or card numbers); messages with the shop on Messenger, Instagram and WhatsApp, and comments in the shop's live sessions; the result of an order-confirmation call, a transcript of what was said and any corrected address (we do not store recordings of calls); the internet address and browser type used to submit an order on a shop's page (kept as a record in case of dispute); delivery results (delivered, refused, returned); game and voucher results | From the shopper, the shop, the platforms the shop connects, its payment provider, its courier and its telephone provider |
| **Shoppers in the Owletly network** | A pseudonym of the phone number (a keyed hash that cannot be turned back into the number without a secret key we keep outside the database), delivery results and dates, reports of fake orders, and which business contributed them. **No names or addresses** | From businesses that take part in the network |
| **Buyers on connected platforms** | What the platform shares with the shop through its official API: often only a name and a masked or partial address (for example Amazon and Daraz), sometimes a phone number and address so the shop can deliver | From Shopify, WooCommerce, Daraz, Amazon, Whop, Meta, Google or AliExpress, at the shop's request |
| **Alpha testers** | Name, email address, the business you test for, your feedback | From you; see also the tester agreement's notice |
| **Website visitors and anyone who contacts us** | What you send us; server logs (internet address, browser, pages, time) | From you; automatically |

**Cookies and similar technology.** We use only what Owletly needs to work: keeping you signed in, and a short-lived
cookie that protects you when you connect a sales channel (it proves the connection was started in your browser).
Owletly's shopper pages set no cookies. If you choose to connect Facebook from the console, Meta's login script runs and
may set Meta's cookies under Meta's own policy. We do not use advertising or third-party analytics cookies.
[TODO: confirm against the production build before publishing.]

**We do not buy personal information, and we do not scrape websites or platforms.**

## 4. Why we use it

We use personal information to:

* provide Owletly and the modules a business chooses, including taking orders, sending them to the business's courier,
  keeping stock in step across channels, keeping the business's books and showing its profit;
* run the AI features the business turns on (section 6);
* check cash-on-delivery orders for fake-order risk and run the Owletly network (section 5.4);
* bill businesses for Owletly, issue tax invoices and keep the records tax law requires;
* give support, fix problems and keep Owletly secure, including detecting fraud and abuse;
* send service messages (for example sign-in codes, invoices, payment reminders and alerts about your shop);
* send marketing about Owletly to business customers, only with consent where the law requires it; every marketing
  message has a way to unsubscribe;
* improve Owletly (section 6.3); and
* follow the law and respond to lawful requests.

We do not sell personal information, and we do not use it for third-party advertising.

## 5. Who we share it with

5.1 **The business you deal with.** Shoppers' information is available to the shop that holds it, and to nobody else's
workspace.

5.2 **Service providers** who help us run Owletly, under contracts that require them to protect it:

| Provider type | Who and where | What they get |
|---|---|---|
| Hosting and backups | OVHcloud, Singapore; encrypted backups in [TODO: object-storage provider and country]; an off-site copy and uptime monitoring on a second server at [TODO: provider and country] | Everything stored in Owletly, encrypted in transit; backups encrypted |
| Email | Our own email server [TODO: or the relay provider and its country] | Email addresses and message content |
| Text messages (SMS) | [TODO: a licensed Bangladeshi SMS provider], Bangladesh | Phone numbers and message content |
| Telephone calls | [TODO: a licensed Bangladeshi telephone provider], Bangladesh | Phone numbers, call audio |
| AI | Our own models on our servers; and only where a business turns it on, [TODO: third-party AI provider and country, for example Anthropic, United States] | Message text with names, phone numbers and exact addresses removed unless the task needs them |
| Payment collection in Bangladesh (only if we appoint one) | A Bangladesh-registered business that collects subscription payments for us through its bKash or Nagad merchant account; it is named, with its registration number, on the invoices it collects | Your business's name and the invoice it collects; nothing about your shoppers |

<!-- NOTE (P2-12, Q-8): the founders want self-managed email and SMS. Email can be self-hosted (with a relay if the
server provider blocks outgoing mail); SMS and phone calls in Bangladesh must go through providers licensed by the BTRC,
so a licensed SMS aggregator and a licensed telephone provider stay in this table even with Owletly's own sending software
on top. See README, "Conflicts". -->

5.3 **Platforms and providers the business connects.** When a business connects a sales channel or a provider, we send
information to it and receive information from it **at the business's direction**: Meta (Facebook, Instagram, WhatsApp,
the Meta catalog), Shopify, WooCommerce shops, Daraz, Amazon, Google Merchant Center, Whop, AliExpress; payment providers
(bKash, Stripe, SSLCommerz); couriers (for example Steadfast, Pathao, RedX). Each uses the information under its own
privacy policy. In particular:

* **Meta Conversions API:** unless the business switches it off, Owletly tells Meta when an order that came from a Meta
  ad, post or chat is placed (or confirmed, as the business sets), when a checkout link is sent in a Meta chat, and when
  an ad starts a conversation, so Meta can measure the business's ads. The shopper's contact details are converted to
  one-way hashes before they are sent and are not stored in that form. Orders from other channels and marketplaces are
  never sent.

<!-- NOTE (BUG-1139, review 2026-12-23): closer's Conversions API is on by default (`capi_mode` meta_sources, flag
`closer.capi`), with Purchase on `capi_purchase_on` (placed or confirmed), InitiateCheckout and LeadSubmitted
(closer/capi.go). The first draft said "only if the business switches it on". The shop's own privacy template
(checkout) names the advertising platform as a recipient for the same reason. -->
* **Couriers:** the business's own courier account receives the delivery details needed to deliver the order.

5.4 **The Owletly network (fraud checks).** Businesses that take part share delivery results for cash-on-delivery orders
taken through Owletly or on their own website shop, keyed by a pseudonym of the shopper's phone number. Orders from
marketplaces and other platforms (for example Shopify, Daraz or Amazon) are not shared. When a business checks a new order, Owletly gives it **only a
risk score and the reasons for it** (for example "several refused deliveries in the last months"), and only when results
from enough different businesses exist. Other businesses never see the phone number, the shopper's name or address, or
which business reported a result. Network records expire after 2 years, and fake-order reports after 1 year. A business
can switch off its participation.

5.5 **Others,** only when needed: professional advisers; a buyer of our business, under confidentiality; and courts,
regulators or police when the law requires or allows it.

## 6. AI and automated decisions

6.1 **AI features.** Owletly includes:

* an **AI sales agent** (owlKEEPER) that answers shoppers in a shop's chats in the shop's name, quotes only the shop's own
  prices and stock, and passes the conversation to a person when it is unsure or the shopper asks;
* **order-confirmation calls** in Bangla. Every automated call starts by saying it is automated and naming the shop;
* a **listing writer** that drafts product descriptions; and
* a connection for a **business's own AI assistant** (for example Claude or ChatGPT). Information the business's assistant
  reads goes to the AI provider the business chose, under that provider's terms.

6.2 **Who runs the AI.** We run AI on our own models on our own servers. Where a business switches it on, some tasks use a
third-party AI provider (section 5.2), whose terms must not allow it to train on our data; we remove names, phone numbers
and exact addresses from what we send unless the task needs them.

6.3 **Training AI models.**

* We do **not** use shoppers' personal information to train AI models.
* We do **not** use information we receive from connected platforms (Shopify, WooCommerce shops, Daraz, Amazon, Meta,
  WhatsApp, Google, Whop, AliExpress) to train AI models.
* We may develop and improve Owletly's own models using: information about how Owletly is used that does not identify
  anyone; content a business chooses to share with us through an opt-in setting (off by default), with personal
  information removed; and synthetic or licensed data.

<!-- NOTE (NEW-19, A-11): these three bullets are the compliant version of "platform data will train our in-house AI
model". Shopify API terms (2026-02-27), Meta's WhatsApp Business Platform terms §4.7 and Meta Platform Terms §3.a.v and
§4.c (only process Platform Data as described in your privacy policy) rule out training on platform data. See the ToS
note at 9.6 and README, "Conflicts". -->

6.4 **Automated decisions.** Some decisions in Owletly are made by a computer program, or with its substantial help:

| Decision | Who it affects | Personal information the program uses | Made by the program alone? |
|---|---|---|---|
| **Order risk check:** whether a cash-on-delivery order is approved straight away, confirmed by a call, asked for an advance delivery fee, or held for the shop's review | Shoppers | The phone pseudonym; the shop's own history with that phone number; network results (section 5.4); how complete and plausible the address is; the order's value and timing; how many orders came recently from the same number; the shop's own rules | The program recommends and applies the shop's rules; the shop can review and change any decision |
| **Subscription suspension:** a workspace is suspended when an invoice stays unpaid for about 14 days after its due date, after reminders | Business owners | Billing records of the workspace | Yes, on a fixed schedule; paying lifts it at once, and our team can extend it |
| **Security protections:** for example blocking sign-in after repeated failures, or limiting a page that receives too many requests | Anyone using Owletly | Internet address, account, timing of requests | Yes, temporarily |

To ask for a person to review a decision: shoppers can ask the shop, or write to privacy@owletly.com; business owners can
write to [TODO: support email].

## 7. Where your information goes (overseas disclosure)

7.1 We are in Australia. Owletly's servers are in **Singapore**. Our team works from **Australia** and **Bangladesh**.

7.2 Depending on the features a business uses, information may also go to providers in: **Bangladesh** (bKash,
SSLCommerz, Daraz, couriers, SMS and telephone providers); the **United States** (Meta, Google, Amazon, Whop, Stripe and
[TODO: AI provider, if used]); **Ireland** (Meta's European operations); **Canada** (Shopify); **Singapore** (Daraz's
regional operator, AliExpress and OVHcloud, our hosting provider); **China** (AliExpress); and the country where a WooCommerce
shop is hosted. [TODO: check each platform's own privacy policy for its processing countries before publishing; keep this
list in step with the providers actually switched on.]

7.3 We take reasonable steps, through contracts and checks, so that providers we choose handle personal information in a
way consistent with the APPs. When a business directs us to send information to a platform it connected, that platform's
own terms and privacy policy apply to what it receives.

<!-- NOTE (B-01): APP 1.4(f) and (g) and APP 8 ask for the countries of overseas recipients, not their names, so the
Bangladeshi operations partner does not need to be named here. Bangladesh's Personal Data Protection Ordinance 2025, as
amended in 2026 (compliance window reported to end about May 2027), may require a synchronised copy in Bangladesh for some
"restricted" data (research §4.9, §8 Q15); Singapore-only hosting (NEW-14, Q-3) must be re-checked before then. -->

## 8. How we protect it

We use, among other things: encrypted connections (HTTPS) everywhere; encryption of every stored platform credential
and secret; passwords stored only as one-way hashes; separation of each business's data in the database, enforced by the
database itself; phone pseudonyms keyed with a secret held outside the database; no card numbers on our systems (card
details are entered only on Stripe's or SSLCommerz's pages); staff access limited to what their work needs, with a
recorded reason for sensitive views; logs that mask phone numbers and never contain passwords or tokens; and nightly
backups. No system is perfectly secure.

**Data breaches.** If a data breach is likely to cause serious harm, we will notify the people affected and the OAIC as
the Notifiable Data Breaches scheme requires, tell any business whose information is involved, and tell the platforms
whose rules require it within their deadlines.

## 9. How long we keep it

| Information | How long |
|---|---|
| Account and workspace data | While the workspace exists. We do not delete a workspace for non-payment (it is suspended until paid). An owner can export the workspace at any time and can close it: everything is deleted 30 days after the owner confirms, except the records in the next two rows (see our [data deletion page](data-deletion.md)) |
| Our invoices and payment records | As tax law requires: 12 years for Bangladeshi records, 5 years for Australian records |
| Record of changes and privileged actions (audit log) | 7 years |
| Server logs (with phone numbers masked) | Up to 30 days; not archived |
| Backups | Overwritten within 30 days |
| Shop chats and voice notes | As the shop sets; by default 2 years after the last message |
| Confirmation calls | The result, the transcript and any corrected address stay with the order's records; we do not store recordings |
| Owletly network results / fake-order reports | 2 years / 1 year |
| Amazon buyers' names, contacts and addresses | Erased 30 days after the order closes (90 days after it was placed if it never closes) |
| Buyer details from a channel the shop disconnects | Erased shortly after the disconnection, unless the buyer is also the shop's own customer |
| Data a platform asks us to erase (for example Shopify's privacy requests, Meta's data deletion requests) | Erased when the request arrives |
| Alpha testing data | Deleted when the alpha ends, before Owletly goes live; alpha backups deleted within [TODO: 30] days after that |
| Shoppers' data held for a business | As the business decides, within the limits above; deleted when the business's workspace is deleted |

<!-- NOTE (review 2026-12-23, beta E15 / E16; kb/architecture/data-protection/retention-schedule.md §2): the first
draft's rows that the build did not match were corrected to what it does: no deletion 90 days after a lapsed
subscription (none exists; the owner's closure flow of E7 deletes 30 days after confirmation), logs are kept 7 to 30
days depending on the stack's setting and never archived, backups 14 or 30 days (`OWLETLY_BACKUP_KEEP_WITHIN`), and
call recordings are not stored at all (shield.voice_calls keeps the transcript and the corrected address). Keep the
numbers here as upper bounds of what the stack is configured to; the schedule's test holds the code side. -->

## 10. Your choices and rights

10.1 You can ask to **see** the personal information we hold about you, ask us to **correct** it, or ask us to **delete**
it. Write to privacy@owletly.com. We will check who you are, answer within 30 days, and not charge you. If we cannot do
what you ask (for example because the law requires us to keep a record), we will tell you why.

10.2 **Shoppers:** for information a shop holds about you, contact the shop; we will help it answer. For the Owletly
network, write to us directly with your phone number: once we confirm the number is yours, we delete the network records
for it.

10.3 **Marketing:** you can unsubscribe from marketing at any time using the link in the message or by writing to us.

10.4 **Facebook, Instagram and WhatsApp:** see section 11.

10.5 You can choose not to give us information, but some features will not work without it. You cannot use Owletly
anonymously, because we need to know which business we serve.

## 11. Facebook, Instagram and WhatsApp: deleting your data

If you connected your Facebook account, Pages, Instagram account, WhatsApp number or Meta catalog to Owletly, you can
remove Owletly's access and have your data deleted:

1. In Facebook, open **Settings & privacy → Settings**, then **Business integrations** (or **Apps and websites**), find
   **Owletly** and choose **Remove**. Meta then sends us a deletion request automatically. [TODO: check Facebook's
   current menu path on the day of publishing.]
2. Or write to privacy@owletly.com from the email address on your Owletly account, or tell us your Facebook name and the
   Pages you connected.

We then delete your Facebook access tokens, your name and Facebook ID as stored by us, and your WhatsApp PIN, and we
disconnect the Pages, Instagram accounts, WhatsApp numbers and catalog you connected. You receive a confirmation code and
a status page. Conversations between a shop and its customers, and the shop's orders, belong to that business and stay
with it. Full details: [Owletly data deletion page](data-deletion.md) [TODO: public URL, for example
https://owletly.com/legal/data-deletion].

## 12. If you are in Bangladesh

12.1 Most shoppers and many businesses using Owletly are in Bangladesh. Bangladesh's personal data protection law (the
Personal Data Protection Ordinance 2025, as amended in 2026) gives you rights over your personal data, including
consent before it is collected and used, and access, correction and erasure. We honour those rights in the same way as
the rights in section 10, through privacy@owletly.com, and in Bangla if you prefer.

12.2 Owletly's shopper pages ask for your consent before an order is placed and explain how your information is used
(including the fraud check), in Bangla and English.

12.3 Your phone number is shared with other businesses only as a protected pseudonym, never in readable form
(section 5.4).

12.4 [TODO, before the Bangladeshi law's compliance date (reported as about May 2027): whether some data must also be
kept in Bangladesh, and the name of the Bangladeshi data protection authority once it is set up.]

## 13. Children

Owletly is a service for businesses and is not meant for anyone under 18. Shops are responsible for the shoppers they
serve.

## 14. Questions and complaints

14.1 Write to **privacy@owletly.com**. We will acknowledge your complaint within 7 days and give you our answer within 30
days.

14.2 If you are not satisfied, you can complain to the **Office of the Australian Information Commissioner (OAIC)**:
www.oaic.gov.au, phone 1300 363 992. If you live in another country, you may also contact the data protection authority
there.

## 15. Changes to this policy

We will update this policy when Owletly changes. We will tell business customers about significant changes by email and
in Owletly before they take effect. The date at the top shows the latest version.

---

## Appendix: short notice for alpha testers (APP 5)

*Given with the [alpha tester agreement](alpha-tester-agreement.md).*

Owletly ([TODO: Lumetrix legal name], ABN [TODO], trading as Owletly) collects your name, email address and phone number,
the name of the business you test for, and your feedback, so that we can give you access to the Owletly alpha, support
you and improve Owletly. Your login is created by our team, and the one-time password is sent to you by email from an
owletly.com address or passed to you privately. Your
information is stored on our server in Singapore and seen by our team in Australia and Bangladesh. We do not share it
with anyone else, except if the law requires it. We delete your alpha account and data when the alpha ends, and the alpha
backups within [TODO: 30] days after that; we keep your feedback (without your contact details) to improve Owletly. You can ask to see, correct or delete your information, or
complain, by writing to privacy@owletly.com; if you are not satisfied, you can contact the OAIC (www.oaic.gov.au).
