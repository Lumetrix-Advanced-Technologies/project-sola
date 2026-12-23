package checkout

import "strings"

// Plain starting texts for a shop's policies (BUG-0600). A template states only what owletly's checkout itself does
// (the shop is paid directly, card details are never typed on the page, what the page collects) and the shop's own
// details from its settings; every fact only the merchant knows (days, couriers, who pays a return) is a [[blank]]
// the merchant must fill before the policy can be published, and the merchant confirms it reviewed the text. The
// templates are not legal advice and name nobody but the shop: shopper copy never names the software vendor (D-587).
// Their wording is to be reviewed with counsel before go-live (legal R13: Bangla terms with a mandatory block).
//
// The privacy template must never promise less than the platform does with the shopper's details, since a merchant
// cannot know these flows from its review (BUG-0600 review): every submit and consent also records the IP address and
// browser (checkout.submissions, checkout.consents); shield may send the phone to couriers' delivery-history checks
// (courier_history_providers, by default the enabled couriers) whichever courier delivers; advance links, calls and
// messages go out through phone, SMS and chat services; the software vendor hosts it all; and closer's Conversions
// API, on by default (capi_mode meta_sources), tells the advertising platform an order came through (a Meta ad, post
// or chat) about the purchase with the shopper's details one-way hashed first (BUG-1139), so the template names that
// platform as a recipient whether or not the shop knows the setting. And it names no keeping period: submissions and
// consents are the dispute record (a link with one is never purged) and no job deletes them. Whom else the shop shares
// with, and whether it sends offers, are the merchant's blanks.

// policyTemplate is the template of one policy in English or Bangla. name is the shop's legal name, else its trading
// name (seller); bd picks Bangladesh's delivery zones (inside / outside Dhaka) over a generic shipping text.
func policyTemplate(kind, lang string, d ShopDetails, seller string, bd bool) string {
	bn := lang == "bn"
	pick := func(en, bnText string) string {
		if bn {
			return bnText
		}
		return en
	}
	name := orDefault(d.LegalName, strings.TrimSpace(seller))
	if name == "" {
		name = pick("[[your business's legal name]]", "[[আপনার ব্যবসার আইনগত নাম]]")
	}
	address := orDefault(d.Address, pick("[[your business address]]", "[[আপনার ব্যবসার ঠিকানা]]"))
	var parts []string
	if d.Phone != "" {
		parts = append(parts, pick("phone ", "ফোন ")+d.Phone)
	}
	if d.Email != "" {
		parts = append(parts, pick("e-mail ", "ই-মেইল ")+d.Email)
	}
	contact := strings.Join(parts, pick(" or ", " অথবা "))
	if contact == "" {
		contact = pick("[[your phone number or e-mail]]", "[[আপনার ফোন নম্বর বা ই-মেইল]]")
	}
	r := strings.NewReplacer("{name}", name, "{address}", address, "{contact}", contact)
	var t string
	switch kind {
	case PolicyTerms:
		t = pick(termsEN, termsBN)
	case PolicyRefund:
		t = pick(refundEN, refundBN)
	case PolicyPrivacy:
		t = pick(privacyEN, privacyBN)
	case PolicyDelivery:
		if bd {
			t = pick(deliveryBDEN, deliveryBDBN)
		} else {
			t = pick(deliveryEN, deliveryBN)
		}
	}
	return r.Replace(strings.TrimSpace(t))
}

const termsEN = `
These terms apply to every order you place with {name} through this page.

Seller: {name}, {address}.

Orders: your order is confirmed once we accept it. We may call you on the phone number you give us to confirm it.

Prices: you pay the prices and the delivery charge shown on the order page when you place the order, including any tax shown there.

Payment: you pay us directly, in the way you choose on the order page (for example cash on delivery, or online on the payment provider's own page). We never ask for your card details on this page.

Delivery: see our delivery information. Returns and refunds: see our refund and return policy. Your personal details: see our privacy policy.

Complaints and questions: contact us at {contact}. We answer [[how quickly you answer, for example within 72 hours]].`

const termsBN = `
এই পেজের মাধ্যমে {name}-এর কাছে আপনার প্রতিটি অর্ডারে এই শর্তাবলি প্রযোজ্য।

বিক্রেতা: {name}, {address}।

অর্ডার: আমরা গ্রহণ করলে আপনার অর্ডার নিশ্চিত হয়। নিশ্চিত করতে আমরা আপনার দেওয়া ফোন নম্বরে কল করতে পারি।

মূল্য: অর্ডার করার সময় অর্ডার পেজে দেখানো মূল্য ও ডেলিভারি চার্জ (সেখানে দেখানো কর সহ) আপনি পরিশোধ করবেন।

পেমেন্ট: অর্ডার পেজে আপনি যেভাবে বেছে নেন সেভাবে সরাসরি আমাদের পেমেন্ট করবেন (যেমন ক্যাশ অন ডেলিভারি, অথবা পেমেন্ট প্রদানকারীর নিজস্ব পেজে অনলাইনে)। এই পেজে আমরা কখনো আপনার কার্ডের তথ্য চাই না।

ডেলিভারি: আমাদের ডেলিভারি তথ্য দেখুন। রিটার্ন ও রিফান্ড: আমাদের রিফান্ড ও রিটার্ন নীতি দেখুন। আপনার ব্যক্তিগত তথ্য: আমাদের গোপনীয়তা নীতি দেখুন।

অভিযোগ ও প্রশ্ন: {contact}-এ যোগাযোগ করুন। আমরা [[কত দ্রুত উত্তর দেন, যেমন ৭২ ঘণ্টার মধ্যে]] উত্তর দিই।`

const refundEN = `
Returns: you may return an item within [[number of days]] days of delivery if it is unused and in its original packaging. An item that arrives damaged, faulty or not as ordered can be returned at once; tell us within [[number of days]] days of delivery.

How to return: contact us at {contact} with your order number. [[Who pays for sending a return back]].

Refunds: once we receive the returned item, we refund the amount you paid within [[number of working days]] working days, to the same account or card you paid with. An order paid in cash on delivery is refunded [[how you refund cash-on-delivery orders]].

Cancelled orders: if we cancel your order or cannot deliver it, we refund everything you paid in advance, in full, within [[number of days]] days.`

const refundBN = `
রিটার্ন: ডেলিভারির [[দিনের সংখ্যা]] দিনের মধ্যে অব্যবহৃত পণ্য মূল প্যাকেজিংসহ ফেরত দিতে পারবেন। পণ্য ক্ষতিগ্রস্ত, ত্রুটিপূর্ণ বা অর্ডারের সাথে না মিললে সাথে সাথেই ফেরত দেওয়া যাবে; ডেলিভারির [[দিনের সংখ্যা]] দিনের মধ্যে আমাদের জানান।

কীভাবে ফেরত দেবেন: অর্ডার নম্বরসহ {contact}-এ যোগাযোগ করুন। [[ফেরত পাঠানোর খরচ কে দেবে]]।

রিফান্ড: ফেরত পণ্য পাওয়ার পর [[কার্যদিবসের সংখ্যা]] কার্যদিবসের মধ্যে, যে অ্যাকাউন্ট বা কার্ড থেকে পেমেন্ট করেছেন সেখানেই পরিশোধিত টাকা ফেরত দেওয়া হবে। ক্যাশ অন ডেলিভারিতে পরিশোধিত অর্ডারের টাকা ফেরত দেওয়া হবে [[ক্যাশ অন ডেলিভারি অর্ডারের টাকা কীভাবে ফেরত দেন]]।

বাতিল অর্ডার: আমরা অর্ডার বাতিল করলে বা ডেলিভারি দিতে না পারলে অগ্রিম পরিশোধিত সম্পূর্ণ টাকা [[দিনের সংখ্যা]] দিনের মধ্যে ফেরত দেওয়া হবে।`

const privacyEN = `
{name} uses the details you give on this page (your name, phone number and delivery address, what you order, how you choose to pay and any note you add) to process and deliver your order, to check it before we send it, and to contact you about it.

When you place an order or agree to our policies, we also record your device's internet (IP) address and browser details with it, as our record of the order.

We share these details with:
- the delivery company that delivers your order;
- delivery companies we may ask, before we send an order, whether earlier deliveries to your phone number were received or returned (they get your phone number only);
- the payment provider you choose, when you pay online;
- the phone, SMS and chat services we use to call or message you about your order;
- the advertising or messaging platform your order came through (for example Facebook, Instagram or WhatsApp), which we tell that a purchase was made so it can measure our advertising, with your details scrambled first so that it cannot read them;
- the company whose software runs this page and keeps our order records for us;
- [[anyone else you share these details with, for example your accountant, or write: no one else]].

[[whether you also send customers offers or news and how they can stop them, or write: We do not send offers.]]

We keep your order records, including your agreement to our policies, as our business records and to answer any question or dispute about an order.

To see or correct the details we hold about you, or to ask us to delete those we do not need to keep, contact us at {contact}.`

const privacyBN = `
এই পেজে আপনি যে তথ্য দেন (আপনার নাম, ফোন নম্বর ও ডেলিভারির ঠিকানা, আপনার অর্ডার, পেমেন্টের যে পদ্ধতি বেছে নেন এবং আপনার যোগ করা কোনো নোট), {name} তা আপনার অর্ডার প্রক্রিয়া ও ডেলিভারি করতে, পাঠানোর আগে অর্ডারটি যাচাই করতে এবং এ বিষয়ে আপনার সাথে যোগাযোগ করতে ব্যবহার করে।

অর্ডার করার বা আমাদের নীতিতে সম্মতি দেওয়ার সময় আমরা অর্ডারের রেকর্ড হিসেবে আপনার ডিভাইসের ইন্টারনেট (আইপি) ঠিকানা ও ব্রাউজারের তথ্যও সংরক্ষণ করি।

এই তথ্য আমরা শেয়ার করি:
- যে কুরিয়ার আপনার অর্ডার ডেলিভারি করে, তার সাথে;
- অর্ডার পাঠানোর আগে আপনার ফোন নম্বরে আগের ডেলিভারিগুলো গ্রহণ বা ফেরত হয়েছিল কিনা জানতে আমরা যেসব কুরিয়ারকে জিজ্ঞেস করতে পারি, তাদের সাথে (তারা শুধু আপনার ফোন নম্বর পায়);
- অনলাইনে পেমেন্ট করলে আপনার বেছে নেওয়া পেমেন্ট প্রদানকারীর সাথে;
- আপনার অর্ডার নিয়ে আপনাকে কল বা মেসেজ করতে আমরা যে ফোন, এসএমএস ও চ্যাট সেবা ব্যবহার করি, তাদের সাথে;
- আপনার অর্ডার যে বিজ্ঞাপন বা মেসেজিং প্ল্যাটফর্মের মাধ্যমে এসেছে (যেমন ফেসবুক, ইনস্টাগ্রাম বা হোয়াটসঅ্যাপ), তার সাথে: আমরা তাকে জানাই যে একটি কেনাকাটা হয়েছে, যাতে সে আমাদের বিজ্ঞাপনের ফল মাপতে পারে; আপনার তথ্য আগে এমনভাবে স্ক্র্যাম্বল করা হয় যাতে সে তা পড়তে না পারে;
- যে প্রতিষ্ঠানের সফটওয়্যার এই পেজটি চালায় এবং আমাদের হয়ে অর্ডারের রেকর্ড রাখে, তার সাথে;
- [[আর কারও সাথে এই তথ্য শেয়ার করলে তাদের কথা, যেমন আপনার হিসাবরক্ষক, অথবা লিখুন: আর কারও সাথে নয়]]।

[[গ্রাহকদের অফার বা খবর পাঠান কিনা এবং তারা কীভাবে তা বন্ধ করতে পারেন, অথবা লিখুন: আমরা অফার পাঠাই না।]]

আমাদের ব্যবসার রেকর্ড হিসেবে এবং কোনো অর্ডার নিয়ে প্রশ্ন বা বিরোধের উত্তর দিতে আমরা আপনার অর্ডারের রেকর্ড, আমাদের নীতিতে আপনার সম্মতিসহ, সংরক্ষণ করি।

আমাদের কাছে থাকা আপনার তথ্য দেখতে বা সংশোধন করতে, অথবা যে তথ্য আমাদের রাখার প্রয়োজন নেই তা মুছে ফেলতে বলতে {contact}-এ যোগাযোগ করুন।`

const deliveryBDEN = `
Inside Dhaka: we deliver within [[number of days]] days of confirming your order.
Outside Dhaka: we deliver within [[number of days]] days of confirming your order.

The delivery charge is shown on the order page before you order. We deliver through [[the courier or couriers you use]].

If your delivery is late, contact us at {contact}.`

const deliveryBDBN = `
ঢাকার ভেতরে: অর্ডার নিশ্চিত করার [[দিনের সংখ্যা]] দিনের মধ্যে ডেলিভারি দিই।
ঢাকার বাইরে: অর্ডার নিশ্চিত করার [[দিনের সংখ্যা]] দিনের মধ্যে ডেলিভারি দিই।

অর্ডার করার আগেই অর্ডার পেজে ডেলিভারি চার্জ দেখানো হয়। আমরা [[যে কুরিয়ার ব্যবহার করেন]]-এর মাধ্যমে ডেলিভারি দিই।

ডেলিভারি দেরি হলে {contact}-এ যোগাযোগ করুন।`

const deliveryEN = `
We send your order within [[number of business days]] business days of confirming it. Delivery then takes [[number of business days]] business days.

The shipping charge (or free pickup, where we offer it) is shown on the order page before you order. We ship with [[the carrier you use]].

If your delivery is late, contact us at {contact}.`

const deliveryBN = `
অর্ডার নিশ্চিত করার [[কার্যদিবসের সংখ্যা]] কার্যদিবসের মধ্যে আমরা আপনার অর্ডার পাঠাই। এরপর ডেলিভারিতে [[কার্যদিবসের সংখ্যা]] কার্যদিবস লাগে।

অর্ডার করার আগেই অর্ডার পেজে শিপিং চার্জ (অথবা যেখানে দিই সেখানে বিনা খরচে পিকআপ) দেখানো হয়। আমরা [[যে ক্যারিয়ার ব্যবহার করেন]]-এর মাধ্যমে পাঠাই।

ডেলিভারি দেরি হলে {contact}-এ যোগাযোগ করুন।`
