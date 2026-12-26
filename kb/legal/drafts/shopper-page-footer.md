# Shopper-page footer and checkout wording

> Status: **Draft — not legal advice. Not reviewed by a lawyer.** · Owner: Founders (Lumetrix · Owletly team) ·
> Created 2026-12-07 · Drafted by engineering (outreach and legal drafting role, AI-assisted) · Counsel status: none
>
> Where it goes: every public shopper page on `pay.owletly.com` (NEW-2): the checkout page (`/o/<token>`), the
> advance-fee page, the order-tracking page, owlXR try-on links (`/try/<token>`) and play game links (`/play/<token>`).
> What it must do (P1-19 recommendation, adopted by the founders' "use Australian data law" answer and C-03): name the
> **merchant, not Owletly, as the seller**; on checkout, show the shop's terms, refund policy, delivery times and trade
> licence, and an **unticked** consent box. Also: D-587 (Owletly never takes buyer money; "Powered by" is at most a small
> line), D-705 (that line is plain text, not a link), B-08 (only paid plans may hide it), A-09 and the questionnaire's note
> that fraud checks had no consent wording yet, APP 5 (notice at collection), and the Bangladeshi rules the research
> found: Digital Commerce Operation Guidelines 2021 `৩.১.১২` (show a registration number), `৩.৪.২` (answer complaints
> within 72 hours), `৩.৩.২` (delivery within 5 days in the same city, 10 days elsewhere), consent on checkout pages
> (research §4.9), and P1-09 (advance-fee rules, 3-day refund).
>
> **Bangla text is a first draft for the founders to approve (B-07: the founders approve Bangla directly).** Every
> `{placeholder}` is a merchant setting; the "Built today?" column says whether it exists.
> `<!-- NOTE … -->` = drafting note, delete before building.

## 1. Merchant settings the footer uses

| Placeholder | Meaning | Built today? |
|---|---|---|
| `{shop_name}` | The business's name | Yes (workspace name; shield `merchant_name`) |
| `{identity_type}` / `{identity_number}` | Trade licence, BIN, TIN, UBID/DBID or PRA number (`৩.১.১২`) | Yes: the advance-fee page (shield `merchant_identity_type`, `merchant_identity_number`) and, since 2026-12-19, every checkout page (checkout.md §3.7, the shop's details and the checklist item `identity_number`) |
| `{complaint_contact}` | Phone or email for questions and complaints | Yes: the advance-fee page (shield `complaint_contact`) and the checkout pages (the shop's phone and e-mail in its details, checkout.md §3.7) |
| `{terms_url}`, `{refund_policy_url}` (or text) | The shop's own terms and refund/return policy | Yes (2026-12-19, BUG-0600): the shop publishes its terms, refund, privacy and delivery policies as text (plain starting templates with blanks, reviewed by the merchant), shown at the foot of every page; the shopper ticks an unticked box and `checkout.consents` records the policy versions agreed to |
| `{days_city}`, `{city}`, `{days_elsewhere}` | Delivery promise; defaults 5 and 10 days, never longer than the law allows | Yes, as the delivery policy's text: the Bangladesh template names the inside-Dhaka and outside-Dhaka promises as blanks the merchant fills (checkout.md §3.7); not separate settings |
| `{shop_privacy_url}` | The shop's own privacy notice, if it has one | Yes, as the shop's privacy policy text (template provided; the advertising platform, couriers, payment and messaging providers named, BUG-0600, BUG-1139) |
| `show_powered_by` | "Powered by Owletly" line | Yes (checkout setting); since 2026-12-07 only a paid plan may switch it off (B-08, `403 paid_plan_required`; a lapsed plan shows it again) |

<!-- NOTE (engineering; done 2026-12-19, BUG-0600, review 2026-12-23): the checkout stores, with each submitted order,
which policy versions the shopper accepted and when (`checkout.consents`, next to the IP and browser of the dispute
record), refuses an online payment without the box ticked while a policy is published, and re-asks when a policy
changed between page load and submit. A page whose shop has not filled its details shows the checklist to the owner in
the console (not on the shopper page). The shield fraud-check notice of §3 is D-1686 (beta): the EN and BN text rendered
on every shopper page, and network sharing only for workspaces whose shoppers have seen a recorded notice version.
Built 2026-12-25 (beta D1) as notice version 2026-12-07 (this draft's §3, without the shop-privacy link, which the
footer's own policy links carry): apps/checkout lib/networkNotice.ts, shield notice.go and the WooCommerce snippet; a
test compares them with §3, so an edit of §3 here is a new version to ship and record (shield.md §10.2). Version
2026-12-25 (beta D6) adds the checkout page's device code to §3; it is the version the pages show now and the one to
record. -->

## 2. Footer on every shopper page

**English**

> Sold by **{shop_name}**. {shop_name} is the seller and is responsible for this order.
> {identity_type}: {identity_number} · Questions or complaints: {complaint_contact} (answered within 72 hours)
> [Shop's terms]({terms_url}) · [Refund and return policy]({refund_policy_url}) · [How your information is used](#privacy)
>
> Powered by Owletly

**Bangla**

> বিক্রেতা: **{shop_name}**। এই অর্ডারের দায়িত্ব {shop_name}-এর।
> {identity_type_bn}: {identity_number} · প্রশ্ন বা অভিযোগ: {complaint_contact} (৭২ ঘণ্টার মধ্যে উত্তর)
> [দোকানের শর্তাবলি]({terms_url}) · [রিফান্ড ও রিটার্ন নীতি]({refund_policy_url}) · [আপনার তথ্য কীভাবে ব্যবহার হয়](#privacy)
>
> Powered by Owletly

Identity types in Bangla: ট্রেড লাইসেন্স (trade licence), বিআইএন (BIN), টিআইএন (TIN), ইউবিআইডি / ডিবিআইডি (UBID / DBID),
পিআরএ (PRA).

"Powered by Owletly" is plain text, not a link, and is shown only when the shop has not switched it off (paid plans only,
B-08). It stays in English in both languages because it is the brand line.

<!-- NOTE (B-08): the founders answered "Option 2 and 3" ("only paid plans can turn it off" and "always shown"), which
cannot both hold. This draft reads it as option 2. As built, any plan can switch it off (D-671, D-705). -->

## 3. Short privacy notice (the "How your information is used" section) {#privacy}

**English**

> **{shop_name}** uses Owletly to manage its orders. Your name, phone number and address are used to deliver your order
> and to contact you about it, and are shared with the courier that delivers it. To prevent fake orders, your order is
> checked for risk using your phone number in a protected (pseudonymised) form, past delivery results from shops that
> use Owletly and, if {shop_name} has turned on the device check of its Owletly checkout page, a random code that page
> keeps in your browser to recognise the device (also in a protected form, kept for 30 days); no other shop sees your
> number, name, address or this code. Questions about your information: ask {shop_name}, or write to
> privacy@owletly.com.
> [Owletly privacy policy](https://owletly.com/legal/privacy) [TODO: final URL]
> {if shop_privacy_url}· [{shop_name}'s privacy notice]({shop_privacy_url}){/if}

**Bangla**

> **{shop_name}** অর্ডার পরিচালনার জন্য Owletly ব্যবহার করে। আপনার নাম, ফোন নম্বর ও ঠিকানা আপনার অর্ডার পৌঁছে দিতে এবং এ
> বিষয়ে আপনার সঙ্গে যোগাযোগ করতে ব্যবহার করা হয়, আর যে কুরিয়ার অর্ডারটি পৌঁছে দেবে তাকে দেওয়া হয়। ভুয়া অর্ডার
> ঠেকাতে আপনার অর্ডারটির ঝুঁকি যাচাই করা হয়; এতে আপনার ফোন নম্বর সুরক্ষিত (ছদ্মনাম) আকারে, Owletly ব্যবহারকারী
> দোকানগুলোর আগের ডেলিভারির ফলাফল এবং {shop_name} তার Owletly চেকআউট পেজে ডিভাইস যাচাই চালু রাখলে ডিভাইসটি চেনার জন্য
> সেই পেজ আপনার ব্রাউজারে যে এলোমেলো কোড রাখে তা (এটিও সুরক্ষিত আকারে, ৩০ দিন রাখা হয়) ব্যবহার করা হয়। অন্য কোনো দোকান আপনার নম্বর, নাম, ঠিকানা
> বা এই কোড দেখতে পায় না। আপনার তথ্য নিয়ে প্রশ্ন থাকলে {shop_name}-কে জিজ্ঞেস করুন, অথবা privacy@owletly.com-এ লিখুন।
> [Owletly গোপনীয়তা নীতি](https://owletly.com/legal/privacy)

<!-- NOTE (Q-9, F-3): this notice covers the Owletly network as built. If written data agreements with couriers are
signed later (Q-9), add "and, where couriers have agreed, their delivery records" to both languages before any courier
data is used. No other source of shopper data may be added without changing this notice first. -->

<!-- NOTE (engineering, beta D6, 2026-12-25): version 2026-12-25 adds the device code (fraud-scoring.md §3.8, shield's
DEVICE_REUSE): a random code Owletly's checkout page keeps in the shopper's browser (no fingerprint of the device itself),
kept only as a pseudonym and only for 30 days, never shown to another shop. The sentence is conditional because the
check is: only a shop that turned shield.device_reuse on has its pages make and send the code (2026-12-26, review of
D6); every other shop's shoppers carry none. The Bangla sentence is a first draft for the
founders to approve (B-07). Orders taken under 2026-12-07 never carry a device code. -->

## 4. Checkout page only (`/o/<token>`), above the submit button

**Delivery promise**

> EN: Delivery within {days_city} days in {city} and {days_elsewhere} days elsewhere, once your order is confirmed.
> BN: অর্ডার নিশ্চিত হওয়ার পর {city}-তে {days_city} দিনের মধ্যে এবং অন্যান্য এলাকায় {days_elsewhere} দিনের মধ্যে ডেলিভারি।

**How you pay** (one line, by the method the shopper picks)

> Cash on delivery. EN: You pay the delivery person in cash when you receive the parcel.
> BN: পার্সেল হাতে পেয়ে ডেলিভারিম্যানকে নগদ টাকা দেবেন।
>
> bKash. EN: You pay {shop_name} directly on bKash's secure page. Owletly never receives or holds your money.
> BN: আপনি bKash-এর নিরাপদ পেজে সরাসরি {shop_name}-কে পেমেন্ট করবেন। Owletly আপনার টাকা কখনো গ্রহণ বা জমা রাখে না।
>
> Card (only while the Bangladesh card fallback is on, C-03). EN: You pay {shop_name} directly on SSLCommerz's secure page.
> Owletly never receives or holds your money.
> BN: আপনি SSLCommerz-এর নিরাপদ পেজে সরাসরি {shop_name}-কে পেমেন্ট করবেন। Owletly আপনার টাকা কখনো গ্রহণ বা জমা রাখে না।

<!-- NOTE (P1-15): no Nagad line. Under P1-15 Owletly does not use merchants' Nagad accounts, so Nagad is not offered
to shoppers on Owletly pages (Nagad remains a way for businesses to pay Owletly). If the founders keep P2-10's
"bKash first, Nagad second" for shoppers instead, add the same line for Nagad. -->

**Consent boxes** (both unticked by default; the first is required to place the order)

> ☐ EN: I agree to {shop_name}'s [terms]({terms_url}) and [refund policy]({refund_policy_url}), and to my information being
> used as described in "How your information is used". *(required)*
> BN: ☐ আমি {shop_name}-এর [শর্তাবলি]({terms_url}) ও [রিফান্ড নীতি]({refund_policy_url})-তে সম্মত, এবং "আপনার তথ্য
> কীভাবে ব্যবহার হয়" অংশে বর্ণিত উপায়ে আমার তথ্য ব্যবহারে সম্মতি দিচ্ছি। *(আবশ্যক)*
>
> ☐ EN: Send me offers from {shop_name}. You can stop at any time. *(optional)*
> BN: ☐ {shop_name}-এর অফার পেতে চাই। যেকোনো সময় বন্ধ করতে পারবেন। *(ঐচ্ছিক)*

## 5. Advance-fee page only

Shield already shows the Bangla refusal-policy disclosures before payment (shield.md, A13). Add under them:

> EN: This advance is paid to {shop_name}, not to Owletly. If the order is cancelled before it is sent, {shop_name}
> refunds it to the same account within 3 days.
> BN: এই অগ্রিম অর্থ {shop_name}-কে দেওয়া হচ্ছে, Owletly-কে নয়। পাঠানোর আগে অর্ডার বাতিল হলে {shop_name} ৩ দিনের মধ্যে
> একই অ্যাকাউন্টে টাকা ফেরত দেবে।

## 6. Try-on (owlXR) and game (play) pages

These pages record visits without personal data. Use the footer of section 2 without the policy links, and for games add:

> EN: Free to play. No purchase is needed to play. Prizes are offered by {shop_name}.
> BN: বিনামূল্যে খেলুন। খেলতে কিছু কিনতে হবে না। পুরস্কার দিচ্ছে {shop_name}।

## 7. Test mode (alpha and demos)

In simulator mode every shopper page shows a banner at the top, in addition to the TEST payment page:

> EN: TEST: this is a demonstration. No real money, orders or deliveries.
> BN: টেস্ট: এটি একটি প্রদর্শনী। আসল টাকা, অর্ডার বা ডেলিভারি নয়।
