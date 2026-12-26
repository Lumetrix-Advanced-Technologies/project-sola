package edu

// The starter academy (starter_content.go), courses 5 to 9: selling safely, getting paid and growing.

import "github.com/patihash/owletly/core/internal/contracts"

// --- 5. COD safety with owlERP Shield --------------------------------------------------------------------------

func courseCODSafety() starterCourse {
	return starterCourse{
		Slug: "cod-safety-shield", Product: "erp", Difficulty: "intermediate",
		TitleEN: "COD safety with owlERP Shield", TitleBN: "owlERP Shield দিয়ে নিরাপদ ক্যাশ অন ডেলিভারি",
		SummaryEN: "Fewer refused parcels: risk scores, confirmation calls, fair advance fees and couriers.",
		SummaryBN: "কম ফেরত পার্সেল: ঝুঁকির স্কোর, কনফার্মেশন কল, ন্যায্য অগ্রিম আর কুরিয়ার।",
		Lessons: []starterLesson{
			{
				Slug: "cod-risk-score", Contexts: []string{"orders", "shield"}, Minutes: 5,
				TitleEN: "Reading a COD risk score", TitleBN: "COD ঝুঁকির স্কোর বোঝা",
				SummaryEN: "What the score looks at and what Shield does with it.",
				SummaryBN: "স্কোর কী দেখে, আর Shield তা দিয়ে কী করে।",
				BodyEN: `## What the score looks at

Every new COD order gets a **risk score** from 0 (safe) to 100 (risky). It looks at the customer's delivery history with couriers, refusals reported across the Owletly network (anonymised: no shop sees another shop's customers), the address, the order value and how the order was placed.

## What happens next

- **Low**: the order goes straight to dispatch.
- **Medium**: Shield asks for a **confirmation call**.
- **High**: Shield asks for an **advance** (for example the delivery charge) before dispatch, or you review it.

You set the thresholds in Shield settings. The reasons are shown on the order, so you can always see why.`,
				BodyBN: `## স্কোর কী দেখে

প্রতিটি নতুন COD অর্ডার ০ (নিরাপদ) থেকে ১০০ (ঝুঁকিপূর্ণ) পর্যন্ত একটি **ঝুঁকির স্কোর** পায়। এটি দেখে কুরিয়ারের কাছে কাস্টমারের ডেলিভারির ইতিহাস, Owletly নেটওয়ার্কে জানানো ফেরতের তথ্য (নাম-পরিচয় গোপন: কোনো দোকান অন্য দোকানের কাস্টমার দেখে না), ঠিকানা, অর্ডারের মূল্য আর অর্ডারটি কীভাবে এসেছে।

## এরপর কী হয়

- **কম**: অর্ডার সরাসরি পাঠানোর জন্য তৈরি হয়।
- **মাঝারি**: Shield একটি **কনফার্মেশন কল** করায়।
- **বেশি**: পাঠানোর আগে Shield একটি **অগ্রিম** চায় (যেমন ডেলিভারি চার্জ), অথবা আপনি দেখে সিদ্ধান্ত নেন।

সীমাগুলো আপনি Shield সেটিংসে ঠিক করেন। কারণগুলো অর্ডারে দেখা যায়, তাই কেন হলো তা সবসময় জানতে পারবেন।`,
				Quiz: []contracts.AcademyQuizQuestion{
					question("q1", "A medium-risk COD order arrives. What does Shield do by default?", "মাঝারি ঝুঁকির একটি COD অর্ডার এল। Shield স্বাভাবিকভাবে কী করে?", "call",
						"Medium risk triggers a confirmation call before dispatch.",
						"মাঝারি ঝুঁকিতে পাঠানোর আগে কনফার্মেশন কল হয়।",
						opt("cancel", "Cancels it", "বাতিল করে"), opt("call", "Asks for a confirmation call", "কনফার্মেশন কল করায়"),
						opt("ship", "Ships it immediately", "সাথে সাথে পাঠায়")),
				},
			},
			{
				Slug: "voice-confirmation", Contexts: []string{"orders", "shield"}, Minutes: 4,
				TitleEN: "Bangla voice confirmation calls", TitleBN: "বাংলায় ভয়েস কনফার্মেশন কল",
				SummaryEN: "An automatic call in your shop's name; the customer presses 1, 2 or 3.",
				SummaryBN: "আপনার দোকানের নামে একটি স্বয়ংক্রিয় কল; কাস্টমার ১, ২ বা ৩ চাপেন।",
				BodyEN: `## The call

Shield calls the customer in Bangla **in your shop's name**, reads the order (items and total) and asks them to press **1** to confirm, **2** to cancel or **3** to talk to someone.

## The result

- **1**: the order is confirmed and moves to dispatch.
- **2**: the order is cancelled and its stock released.
- **3** or no answer: the order waits for your team; Shield can try again later.

Calls happen during sensible hours only. Keep the customer's phone number exact: the call goes to the number on the order.`,
				BodyBN: `## কলটি

Shield **আপনার দোকানের নামে** কাস্টমারকে বাংলায় কল করে, অর্ডার (পণ্য আর মোট টাকা) পড়ে শোনায়, আর কনফার্ম করতে **১**, বাতিল করতে **২** বা কারো সাথে কথা বলতে **৩** চাপতে বলে।

## ফলাফল

- **১**: অর্ডার কনফার্ম হয়ে পাঠানোর জন্য যায়।
- **২**: অর্ডার বাতিল হয়, স্টক ছাড়া হয়।
- **৩** বা উত্তর না দিলে: অর্ডার আপনার টিমের জন্য অপেক্ষা করে; Shield পরে আবার চেষ্টা করতে পারে।

কল শুধু উপযুক্ত সময়েই হয়। কাস্টমারের ফোন নম্বর নির্ভুল রাখুন: কল যায় অর্ডারের নম্বরে।`,
			},
			{
				Slug: "advance-fees-digital-commerce", Contexts: []string{"shield", "payments", "orders"}, Minutes: 7,
				TitleEN: "Advance fees under the Digital Commerce rules", TitleBN: "ডিজিটাল কমার্স নির্দেশিকা অনুযায়ী অগ্রিম",
				SummaryEN: "Ask for an advance fairly: the money goes to you, the refund rules are clear.",
				SummaryBN: "ন্যায্যভাবে অগ্রিম নিন: টাকা আসে আপনার কাছে, রিফান্ডের নিয়ম পরিষ্কার।",
				BodyEN: `## How the advance works

For risky COD orders Shield can send the customer a link to pay an **advance**, usually the delivery charge, by bKash or Nagad. The money goes **straight to your own merchant account**: Owletly never holds it.

## Rules Shield follows for Bangladesh

Based on the Digital Commerce Operation Guidelines 2021 (our research, not legal advice):

- Before paying, the customer sees in Bangla your identity number, what the advance covers, the delivery time, the refund policy and where to complain.
- Never ask for more than the order total. If the goods cannot be handed to a courier within 48 hours of full payment, keep the advance to at most 10% of the price.
- If you cancel or cannot deliver, refund the advance through the same channel quickly (Shield's default is 3 days, the guideline's ceiling is 10).
- bKash refunds work only within 60 days of the payment; older ones are refunded outside Owletly.

Open **Shield → Compliance** to see the rules with their sources and anything missing in your settings.`,
				BodyBN: `## অগ্রিম কীভাবে কাজ করে

ঝুঁকিপূর্ণ COD অর্ডারে Shield কাস্টমারকে একটি লিংক পাঠাতে পারে, যাতে তিনি bKash বা Nagad-এ একটি **অগ্রিম** দেন, সাধারণত ডেলিভারি চার্জ। টাকা যায় **সরাসরি আপনার নিজের মার্চেন্ট অ্যাকাউন্টে**: Owletly কখনো টাকা রাখে না।

## বাংলাদেশের জন্য Shield যে নিয়ম মানে

ডিজিটাল কমার্স পরিচালনা নির্দেশিকা ২০২১ অনুযায়ী (আমাদের গবেষণা, আইনি পরামর্শ নয়):

- টাকা দেওয়ার আগে কাস্টমার বাংলায় দেখেন আপনার পরিচয় নম্বর, অগ্রিম কীসের জন্য, ডেলিভারির সময়, রিফান্ডের নিয়ম আর কোথায় অভিযোগ করবেন।
- অর্ডারের মোট টাকার বেশি কখনো চাইবেন না। পুরো টাকা পাওয়ার ৪৮ ঘণ্টার মধ্যে পণ্য কুরিয়ারে দেওয়া না গেলে অগ্রিম দামের সর্বোচ্চ ১০% রাখুন।
- আপনি বাতিল করলে বা ডেলিভারি দিতে না পারলে একই মাধ্যমে দ্রুত অগ্রিম ফেরত দিন (Shield-এর ডিফল্ট ৩ দিন, নির্দেশিকার সর্বোচ্চ সীমা ১০ দিন)।
- bKash রিফান্ড পেমেন্টের ৬০ দিনের মধ্যেই হয়; তার পুরোনো হলে Owletly-র বাইরে ফেরত দিতে হয়।

নিয়ম আর তার সূত্র, আর আপনার সেটিংসে কী বাকি আছে, দেখতে **Shield → Compliance** খুলুন।`,
				Quiz: []contracts.AcademyQuizQuestion{
					question("q1", "Where does a customer's advance payment go?", "কাস্টমারের অগ্রিম টাকা কোথায় যায়?", "merchant",
						"Straight to your own bKash or Nagad merchant account; Owletly never holds money.",
						"সরাসরি আপনার নিজের bKash বা Nagad মার্চেন্ট অ্যাকাউন্টে; Owletly কখনো টাকা রাখে না।",
						opt("owletly", "To Owletly, then to me", "আগে Owletly-তে, পরে আমার কাছে"),
						opt("merchant", "Straight to my own merchant account", "সরাসরি আমার নিজের মার্চেন্ট অ্যাকাউন্টে"),
						opt("courier", "To the courier", "কুরিয়ারের কাছে")),
					question("q2", "You cancel an order that had an advance. What must you do?", "অগ্রিম দেওয়া একটি অর্ডার আপনি বাতিল করলেন। কী করতে হবে?", "refund",
						"Refund the full advance through the same channel, quickly (at most 10 days).",
						"একই মাধ্যমে পুরো অগ্রিম দ্রুত ফেরত দিন (সর্বোচ্চ ১০ দিন)।",
						opt("keep", "Keep it as a fee", "ফি হিসেবে রেখে দিই"), opt("refund", "Refund it through the same channel", "একই মাধ্যমে ফেরত দিই"),
						opt("voucher", "Give a voucher instead", "বদলে একটি ভাউচার দিই")),
				},
			},
			{
				Slug: "courier-dispatch", Contexts: []string{"orders", "dispatch", "shield"}, Minutes: 5,
				TitleEN: "Booking couriers and handling returns", TitleBN: "কুরিয়ার বুকিং আর রিটার্ন সামলানো",
				SummaryEN: "Book Steadfast, Pathao or RedX from the order and follow every parcel.",
				SummaryBN: "অর্ডার থেকেই Steadfast, Pathao বা RedX বুক করুন, প্রতিটি পার্সেল অনুসরণ করুন।",
				BodyEN: `## Book from the order

Connect your courier accounts in **Shield → Couriers**. When an order is ready, click **Dispatch**: the parcel is booked with the COD amount, the tracking number is saved and the customer can be told automatically.

## Follow the parcel

Courier updates arrive on their own: delivered, partly delivered, returned. Delivered COD becomes money owed by the courier in Books.

## Returns

A refused parcel comes back as a **return**: the stock goes back on the shelf when you receive it, the sale is reversed with a credit note, and the outcome teaches the risk score.`,
				BodyBN: `## অর্ডার থেকে বুক করুন

**Shield → Couriers**-এ কুরিয়ার অ্যাকাউন্ট যুক্ত করুন। অর্ডার তৈরি হলে **Dispatch** চাপুন: COD টাকাসহ পার্সেল বুক হয়, ট্র্যাকিং নম্বর সেভ হয়, আর কাস্টমারকে নিজে থেকেই জানানো যায়।

## পার্সেল অনুসরণ করুন

কুরিয়ারের আপডেট নিজে থেকেই আসে: ডেলিভারি হয়েছে, আংশিক ডেলিভারি, ফেরত। ডেলিভারি হওয়া COD টাকা Books-এ কুরিয়ারের কাছে পাওনা হয়।

## রিটার্ন

ফেরত পার্সেল **রিটার্ন** হিসেবে আসে: হাতে পেলে স্টক আবার তাকে ওঠে, ক্রেডিট নোট দিয়ে বিক্রি বাতিল হয়, আর এই ফলাফল থেকে ঝুঁকির স্কোর শেখে।`,
			},
		},
	}
}

// --- 6. Getting paid -------------------------------------------------------------------------------------------

func courseGettingPaid() starterCourse {
	return starterCourse{
		Slug: "getting-paid", Product: "payments", Difficulty: "beginner",
		TitleEN: "Getting paid: bKash and Nagad", TitleBN: "টাকা পাওয়া: bKash আর Nagad",
		SummaryEN: "Connect your own merchant accounts and handle refunds the right way.",
		SummaryBN: "নিজের মার্চেন্ট অ্যাকাউন্ট যুক্ত করুন, রিফান্ড ঠিকভাবে করুন।",
		Lessons: []starterLesson{
			{
				Slug: "money-goes-to-you", Contexts: []string{"payments", "checkout"}, Minutes: 4,
				TitleEN: "Your money goes straight to your own account", TitleBN: "আপনার টাকা সরাসরি আপনার নিজের অ্যাকাউন্টে যায়",
				SummaryEN: "Owletly is your software, not a middleman: no cut, no holding.",
				SummaryBN: "Owletly আপনার সফটওয়্যার, মধ্যস্থতাকারী নয়: কোনো কমিশন নেই, টাকা আটকে রাখা নেই।",
				BodyEN: `## No middleman

Customers pay **your own** bKash or Nagad merchant account (and, outside Bangladesh, your own Stripe account). Owletly never receives, holds or splits a customer's money and takes **no cut**. Your only payment to Owletly is your subscription.

## What you need

- A bKash and/or Nagad **merchant** account in your business's name (a personal wallet is not enough).
- Its API credentials, entered in **Payments → Providers**.

## What customers see

The payment page names **your shop** as the seller and says the money goes to you. Cash on delivery stays available unless you turn it off.`,
				BodyBN: `## কোনো মধ্যস্থতাকারী নেই

কাস্টমার টাকা দেন **আপনার নিজের** bKash বা Nagad মার্চেন্ট অ্যাকাউন্টে (বাংলাদেশের বাইরে আপনার নিজের Stripe অ্যাকাউন্টে)। Owletly কখনো কাস্টমারের টাকা নেয় না, রাখে না, ভাগ করে না, আর **কোনো কমিশন** নেয় না। Owletly-কে আপনি শুধু সাবস্ক্রিপশনের টাকা দেন।

## যা লাগবে

- ব্যবসার নামে একটি bKash এবং/অথবা Nagad **মার্চেন্ট** অ্যাকাউন্ট (ব্যক্তিগত ওয়ালেট যথেষ্ট নয়)।
- এর API তথ্য, যা **Payments → Providers**-এ দিতে হয়।

## কাস্টমার যা দেখেন

পেমেন্ট পেজে বিক্রেতা হিসেবে **আপনার দোকানের** নাম থাকে, আর লেখা থাকে টাকা আপনার কাছেই যাচ্ছে। আপনি বন্ধ না করলে ক্যাশ অন ডেলিভারি চালু থাকে।`,
				Quiz: []contracts.AcademyQuizQuestion{
					question("q1", "How much does Owletly take from each customer payment?", "প্রতিটি কাস্টমার পেমেন্ট থেকে Owletly কত নেয়?", "zero",
						"Nothing: customers pay your own account and Owletly takes no cut.",
						"কিছুই না: কাস্টমার আপনার নিজের অ্যাকাউন্টে টাকা দেন, Owletly কোনো কমিশন নেয় না।",
						opt("zero", "Nothing", "কিছুই না"), opt("one", "1%", "১%"), opt("delivery", "The delivery charge", "ডেলিভারি চার্জ")),
				},
			},
			{
				Slug: "connect-bkash", Contexts: []string{"payments", "settings"}, Minutes: 5,
				TitleEN: "Connect your bKash merchant account", TitleBN: "আপনার bKash মার্চেন্ট অ্যাকাউন্ট যুক্ত করুন",
				SummaryEN: "Four credentials, one test payment, and you are ready.",
				SummaryBN: "চারটি তথ্য, একটি টেস্ট পেমেন্ট, ব্যস তৈরি।",
				BodyEN: `## Get the credentials

Ask bKash for **tokenized checkout** API access for your merchant account. You receive an app key, an app secret, a username and a password.

## Enter them

Open **Payments → Providers → bKash**, paste the four values and save. They are stored encrypted and are never shown again in full.

## Test

Place a small test order and pay with bKash. The order should turn **paid** within a minute. If it stays pending, Owletly checks the payment with bKash again automatically: a payment is never accepted just because the customer came back to the page.`,
				BodyBN: `## তথ্যগুলো নিন

আপনার মার্চেন্ট অ্যাকাউন্টের জন্য bKash-এর কাছে **tokenized checkout** API অ্যাক্সেস চান। আপনি পাবেন একটি app key, app secret, username আর password।

## তথ্যগুলো দিন

**Payments → Providers → bKash** খুলে চারটি তথ্য বসিয়ে সেভ করুন। এগুলো এনক্রিপ্ট করে রাখা হয়, আর পুরোটা আর কখনো দেখানো হয় না।

## পরীক্ষা করুন

একটি ছোট টেস্ট অর্ডার দিয়ে bKash-এ টাকা দিন। এক মিনিটের মধ্যে অর্ডারটি **paid** হওয়া উচিত। pending থাকলে Owletly নিজে থেকেই bKash-এর কাছে পেমেন্টটি আবার যাচাই করে: কাস্টমার শুধু পেজে ফিরে এলেই পেমেন্ট গ্রহণ করা হয় না।`,
			},
			{
				Slug: "connect-nagad", Contexts: []string{"payments", "settings"}, Minutes: 4,
				TitleEN: "Connect your Nagad merchant account", TitleBN: "আপনার Nagad মার্চেন্ট অ্যাকাউন্ট যুক্ত করুন",
				SummaryEN: "Nagad works like bKash, with one difference for refunds.",
				SummaryBN: "Nagad bKash-এর মতোই কাজ করে, শুধু রিফান্ডে একটি পার্থক্য।",
				BodyEN: `## Connect

Ask Nagad for check-out API access for your merchant account and enter the merchant ID and keys in **Payments → Providers → Nagad**. Make a small test payment as with bKash.

## The difference: refunds

Nagad has no refund API for merchants yet. When you refund a Nagad payment, make the refund in the **Nagad merchant panel** and then record it in Owletly, so your books and the order stay correct.`,
				BodyBN: `## যুক্ত করুন

আপনার মার্চেন্ট অ্যাকাউন্টের জন্য Nagad-এর কাছে check-out API অ্যাক্সেস চান, আর merchant ID ও কী-গুলো **Payments → Providers → Nagad**-এ দিন। bKash-এর মতো একটি ছোট টেস্ট পেমেন্ট করুন।

## পার্থক্য: রিফান্ড

মার্চেন্টদের জন্য Nagad-এর এখনো রিফান্ড API নেই। Nagad পেমেন্ট ফেরত দিলে **Nagad মার্চেন্ট প্যানেলে** রিফান্ড করুন, তারপর Owletly-তে লিখে রাখুন, যাতে খাতা আর অর্ডার দুটোই ঠিক থাকে।`,
			},
			{
				Slug: "refunds-done-right", Contexts: []string{"payments", "orders"}, Difficulty: "intermediate", Minutes: 5,
				TitleEN: "Refunds done right", TitleBN: "সঠিকভাবে রিফান্ড",
				SummaryEN: "Same channel, full amount, on time, and recorded.",
				SummaryBN: "একই মাধ্যমে, পুরো টাকা, সময়মতো, আর লিখে রাখা।",
				BodyEN: `## The four rules

1. **Same channel**: refund to the bKash or Nagad wallet that paid.
2. **Full amount** when you cancel or cannot deliver.
3. **On time**: quickly, and within the deadline your settings and the law set.
4. **Recorded**: every refund appears on the order and in Books (a credit note when the sale was invoiced).

## How

Open the order's payment and click **Refund**. bKash refunds go through automatically (within 60 days of the payment). Nagad refunds and older bKash payments are made in the wallet's merchant panel and then recorded here.`,
				BodyBN: `## চারটি নিয়ম

1. **একই মাধ্যম**: যে bKash বা Nagad ওয়ালেট থেকে টাকা এসেছে, সেখানেই ফেরত দিন।
2. আপনি বাতিল করলে বা ডেলিভারি দিতে না পারলে **পুরো টাকা**।
3. **সময়মতো**: দ্রুত, আর আপনার সেটিংস ও আইনের সময়সীমার মধ্যে।
4. **লিখে রাখা**: প্রতিটি রিফান্ড অর্ডারে আর Books-এ দেখা যায় (বিক্রির ইনভয়েস হয়ে থাকলে ক্রেডিট নোট)।

## কীভাবে

অর্ডারের পেমেন্ট খুলে **Refund** চাপুন। bKash রিফান্ড নিজে থেকেই হয় (পেমেন্টের ৬০ দিনের মধ্যে)। Nagad রিফান্ড আর পুরোনো bKash পেমেন্ট ওয়ালেটের মার্চেন্ট প্যানেলে করে এখানে লিখে রাখুন।`,
			},
		},
	}
}

// --- 7. owlLIVE ------------------------------------------------------------------------------------------------

func courseLive() starterCourse {
	return starterCourse{
		Slug: "live-selling", Product: "live", Difficulty: "beginner",
		TitleEN: "owlLIVE: sell on live streams", TitleBN: "owlLIVE: লাইভে বিক্রি",
		SummaryEN: "Prepare a live, turn comments into orders and follow up after the stream.",
		SummaryBN: "লাইভের প্রস্তুতি, কমেন্টকে অর্ডারে রূপ দেওয়া আর লাইভের পরের কাজ।",
		Lessons: []starterLesson{
			{
				Slug: "prepare-a-live", Contexts: []string{"live"}, Minutes: 5,
				TitleEN: "Prepare a live session", TitleBN: "লাইভ সেশনের প্রস্তুতি",
				SummaryEN: "Pick the products, check the codes and set the hold time.",
				SummaryBN: "পণ্য বাছাই, কোড যাচাই আর হোল্ডের সময় ঠিক করা।",
				BodyEN: `## Before you go live

1. In **owlLIVE → Sessions**, create a session and add the products you will show.
2. Check that each product has a short, clear **code** (A2, B7) and enough available stock.
3. Choose the **hold time**: how long a comment keeps the piece for the buyer before it goes back on sale.
4. Connect the session to your Facebook Page live video when it starts.

## During the live

Say the code out loud and show it on a card. The session screen shows comments, claims and remaining stock in real time.`,
				BodyBN: `## লাইভে যাওয়ার আগে

1. **owlLIVE → Sessions**-এ একটি সেশন তৈরি করে যে পণ্যগুলো দেখাবেন সেগুলো যোগ করুন।
2. প্রতিটি পণ্যের ছোট, পরিষ্কার **কোড** (A2, B7) আর যথেষ্ট available স্টক আছে কি না দেখুন।
3. **হোল্ড টাইম** ঠিক করুন: কমেন্টের পর কতক্ষণ পিসটি ক্রেতার জন্য আটকে থাকবে, তারপর আবার বিক্রিতে ফিরবে।
4. লাইভ শুরু হলে সেশনটি আপনার Facebook পেজের লাইভ ভিডিওর সাথে যুক্ত করুন।

## লাইভ চলাকালীন

কোডটি মুখে বলুন আর একটি কার্ডে দেখান। সেশনের স্ক্রিনে কমেন্ট, দাবি আর বাকি স্টক সাথে সাথে দেখা যায়।`,
			},
			{
				Slug: "comment-codes", Contexts: []string{"live", "inbox"}, Minutes: 4,
				TitleEN: "From comment to order: comment codes", TitleBN: "কমেন্ট থেকে অর্ডার: কমেন্ট কোড",
				SummaryEN: "A comment like \"A2 M\" holds the piece and opens a private chat.",
				SummaryBN: "\"A2 M\"-এর মতো একটি কমেন্ট পিসটি আটকে রাখে আর একটি প্রাইভেট চ্যাট খোলে।",
				BodyEN: `## What happens on a comment

When a viewer comments a code (for example "A2 M" or "a2 m black"), owlLIVE:

1. finds the product and variant;
2. **holds** one piece for that viewer for the hold time;
3. sends them a **private message** with a checkout link.

First come, first served: when the stock is gone, the next commenters are told it is sold out.

## Tips

- Ask viewers to comment the code only, not their phone number: personal details are collected privately.
- Watch for typos: the parser understands common spellings in Bangla and Banglish.`,
				BodyBN: `## কমেন্ট হলে যা হয়

দর্শক একটি কোড কমেন্ট করলে (যেমন "A2 M" বা "a2 m কালো") owlLIVE:

1. পণ্য আর ভ্যারিয়েন্ট খুঁজে বের করে;
2. হোল্ড টাইম পর্যন্ত ওই দর্শকের জন্য একটি পিস **আটকে রাখে**;
3. চেকআউট লিংকসহ তাকে একটি **প্রাইভেট মেসেজ** পাঠায়।

আগে এলে আগে পাবেন: স্টক শেষ হলে পরের কমেন্টকারীদের জানানো হয় পণ্যটি শেষ।

## টিপস

- দর্শকদের শুধু কোড কমেন্ট করতে বলুন, ফোন নম্বর নয়: ব্যক্তিগত তথ্য গোপনে নেওয়া হয়।
- বানান ভুল নিয়ে চিন্তা নেই: বাংলা আর বাংলিশের সাধারণ বানান পার্সার বুঝতে পারে।`,
				Quiz: []contracts.AcademyQuizQuestion{
					question("q1", "Two viewers comment A2 but only one piece is left. Who gets it?", "দুজন দর্শক A2 কমেন্ট করলেন, কিন্তু একটিই পিস বাকি। কে পাবেন?", "first",
						"First come, first served: the first valid comment holds the piece.",
						"আগে এলে আগে পাবেন: প্রথম সঠিক কমেন্টই পিসটি আটকে রাখে।",
						opt("first", "The first commenter", "প্রথম কমেন্টকারী"), opt("last", "The last commenter", "শেষ কমেন্টকারী"),
						opt("both", "Both (oversold)", "দুজনেই (বাড়তি বিক্রি)")),
				},
			},
			{
				Slug: "after-the-live", Contexts: []string{"live", "orders"}, Minutes: 4,
				TitleEN: "After the live: links, holds and follow-ups", TitleBN: "লাইভের পর: লিংক, হোল্ড আর ফলো-আপ",
				SummaryEN: "Unpaid holds expire; a gentle reminder brings many buyers back.",
				SummaryBN: "টাকা না দিলে হোল্ড শেষ হয়; একটি নরম রিমাইন্ডারে অনেক ক্রেতা ফিরে আসেন।",
				BodyEN: `## When the stream ends

Buyers who have not finished checkout keep their hold until it expires; then the piece goes back to stock and can be claimed again.

## Follow up

- Message buyers with open checkout links from the **inbox**: a short, friendly note brings many back.
- Review the session report: comments, claims, paid orders and the products that sold out.
- Close the session when you are done so new comments on the replay do not claim stock.`,
				BodyBN: `## লাইভ শেষ হলে

যারা চেকআউট শেষ করেননি, তাদের হোল্ড সময় শেষ হওয়া পর্যন্ত থাকে; তারপর পিসটি স্টকে ফিরে যায়, আবার দাবি করা যায়।

## ফলো-আপ

- খোলা চেকআউট লিংক থাকা ক্রেতাদের **ইনবক্স** থেকে একটি ছোট, আন্তরিক মেসেজ দিন: অনেকেই ফিরে আসেন।
- সেশন রিপোর্ট দেখুন: কমেন্ট, দাবি, টাকা দেওয়া অর্ডার আর শেষ হয়ে যাওয়া পণ্য।
- কাজ শেষ হলে সেশন বন্ধ করুন, যাতে রিপ্লেতে নতুন কমেন্ট স্টক দাবি না করে।`,
			},
		},
	}
}

// --- 8. owlXR --------------------------------------------------------------------------------------------------

func courseXR() starterCourse {
	return starterCourse{
		Slug: "xr-try-on", Product: "xr", Difficulty: "beginner",
		TitleEN: "owlXR: try-on and 3D", TitleBN: "owlXR: ট্রাই-অন আর 3D",
		SummaryEN: "Let customers see the product on themselves or from every side before they order.",
		SummaryBN: "অর্ডারের আগে কাস্টমার নিজের গায়ে বা চারদিক থেকে পণ্যটি দেখুক।",
		Lessons: []starterLesson{
			{
				Slug: "xr-assets", Contexts: []string{"try", "products"}, Minutes: 5,
				TitleEN: "Add try-on and 3D assets", TitleBN: "ট্রাই-অন আর 3D অ্যাসেট যোগ করুন",
				SummaryEN: "Which files work, and how to check them before customers do.",
				SummaryBN: "কোন ফাইল চলে, আর কাস্টমারের আগে কীভাবে যাচাই করবেন।",
				BodyEN: `## Kinds of assets

In **owlXR → Assets** attach to a product:

- a **3D model** (GLB) that customers can turn around;
- a **try-on** asset for glasses, jewellery or caps, placed on the face with the phone camera;
- a **360 photo set** when you have no 3D model.

## Check before you share

Owletly checks each file's size and type. Open the preview on your own phone: the product should look the right size and colour. Keep files small so they load on mobile data.`,
				BodyBN: `## অ্যাসেটের ধরন

**owlXR → Assets**-এ একটি পণ্যের সাথে যুক্ত করুন:

- একটি **3D মডেল** (GLB), যা কাস্টমার ঘুরিয়ে দেখতে পারেন;
- চশমা, গয়না বা ক্যাপের জন্য **ট্রাই-অন** অ্যাসেট, যা ফোনের ক্যামেরায় মুখের উপর বসে;
- 3D মডেল না থাকলে একটি **360 ছবির সেট**।

## শেয়ার করার আগে যাচাই

Owletly প্রতিটি ফাইলের সাইজ আর ধরন যাচাই করে। নিজের ফোনে প্রিভিউ খুলে দেখুন: পণ্যটির মাপ আর রং ঠিক দেখাচ্ছে কি না। ফাইল ছোট রাখুন, যাতে মোবাইল ডেটায় দ্রুত খোলে।`,
			},
			{
				Slug: "xr-share", Contexts: []string{"try", "inbox"}, Minutes: 3,
				TitleEN: "Share try-on links in chat", TitleBN: "চ্যাটে ট্রাই-অন লিংক শেয়ার করুন",
				SummaryEN: "One link: try it, then order it.",
				SummaryBN: "একটি লিংক: পরে দেখুন, তারপর অর্ডার করুন।",
				BodyEN: `## The link

Every product with an asset has a **try-on link**. owlKEEPER sends it when a customer asks how something looks, and you can paste it in any chat.

## From trying to buying

The page shows your shop's name and colours, the product and an **Order now** button that opens checkout with the product already chosen. Links expire after a while; send a fresh one if a customer comes back days later.`,
				BodyBN: `## লিংক

অ্যাসেট থাকা প্রতিটি পণ্যের একটি **ট্রাই-অন লিংক** আছে। কাস্টমার জানতে চাইলে কেমন দেখাবে, owlKEEPER এটি পাঠায়, আর আপনি যেকোনো চ্যাটে পেস্ট করতে পারেন।

## দেখা থেকে কেনা

পেজে থাকে আপনার দোকানের নাম আর রং, পণ্যটি, আর একটি **Order now** বোতাম, যা পণ্য বাছাই করা অবস্থায় চেকআউট খোলে। লিংক কিছু সময় পরে মেয়াদ হারায়; কাস্টমার কয়েক দিন পরে ফিরলে নতুন লিংক পাঠান।`,
			},
		},
	}
}

// --- 9. Profit -------------------------------------------------------------------------------------------------

func courseProfit() starterCourse {
	return starterCourse{
		Slug: "profit-dashboard", Product: "erp", Difficulty: "intermediate",
		TitleEN: "Reading your profit dashboard", TitleBN: "লাভের ড্যাশবোর্ড পড়া",
		SummaryEN: "Sales are not profit: see what you really keep and which ads paid for themselves.",
		SummaryBN: "বিক্রি মানেই লাভ নয়: আসলে কত থাকে আর কোন বিজ্ঞাপন টাকা তুলেছে, দেখুন।",
		Lessons: []starterLesson{
			{
				Slug: "net-realized-profit", Contexts: []string{"pulse", "dashboard"}, Minutes: 5,
				TitleEN: "Net realized profit, not just sales", TitleBN: "শুধু বিক্রি নয়, প্রকৃত নিট লাভ",
				SummaryEN: "Only delivered and paid orders count, minus everything they cost.",
				SummaryBN: "শুধু ডেলিভারি হওয়া ও টাকা পাওয়া অর্ডার গোনা হয়, সব খরচ বাদ দিয়ে।",
				BodyEN: `## Why sales mislead

In COD commerce many orders never turn into money: they are cancelled, refused or returned. The profit dashboard counts **realized** orders only: delivered and paid.

## What is subtracted

For each realized order: the product cost, delivery and COD charges, payment fees, returns that cost you a delivery both ways, and the **ad spend** attributed to it.

## How to use it

Compare products and channels by **net realized profit per order**, not by sales. A best seller with many returns can lose money; a quiet product can be your most profitable.`,
				BodyBN: `## বিক্রি কেন ভুল বোঝায়

COD ব্যবসায় অনেক অর্ডার কখনো টাকায় পরিণত হয় না: বাতিল হয়, ক্রেতা নেন না, বা ফেরত আসে। লাভের ড্যাশবোর্ড শুধু **প্রকৃত** অর্ডার গোনে: ডেলিভারি হয়েছে আর টাকা পাওয়া গেছে।

## যা বাদ যায়

প্রতিটি প্রকৃত অর্ডার থেকে: পণ্যের খরচ, ডেলিভারি ও COD চার্জ, পেমেন্ট ফি, দুই দিকের ডেলিভারি খরচ লাগা রিটার্ন, আর এর জন্য ধরা **বিজ্ঞাপনের খরচ**।

## কীভাবে ব্যবহার করবেন

পণ্য আর চ্যানেল তুলনা করুন বিক্রি দিয়ে নয়, **প্রতি অর্ডারে প্রকৃত নিট লাভ** দিয়ে। অনেক রিটার্ন থাকা বেস্ট সেলার লোকসান করতে পারে; চুপচাপ একটি পণ্য হতে পারে আপনার সবচেয়ে লাভজনক।`,
				Quiz: []contracts.AcademyQuizQuestion{
					question("q1", "Which orders does net realized profit count?", "প্রকৃত নিট লাভে কোন অর্ডারগুলো গোনা হয়?", "realized",
						"Only delivered and paid orders, minus their costs.",
						"শুধু ডেলিভারি হওয়া ও টাকা পাওয়া অর্ডার, খরচ বাদ দিয়ে।",
						opt("all", "Every order placed", "সব অর্ডার"), opt("realized", "Delivered and paid orders", "ডেলিভারি হওয়া ও টাকা পাওয়া অর্ডার"),
						opt("confirmed", "Confirmed orders", "কনফার্মড অর্ডার")),
				},
			},
			{
				Slug: "ad-attribution", Contexts: []string{"pulse", "ads"}, Minutes: 5,
				TitleEN: "Which ads really paid", TitleBN: "কোন বিজ্ঞাপন আসলে টাকা তুলেছে",
				SummaryEN: "Connect your Meta ad account and read profit per campaign.",
				SummaryBN: "Meta বিজ্ঞাপন অ্যাকাউন্ট যুক্ত করুন, প্রতিটি ক্যাম্পেইনের লাভ দেখুন।",
				BodyEN: `## Connect

In **owlERP → Profit → Ads** connect your Meta ad account. Daily spend per campaign and ad is imported automatically.

## Attribution

When a customer starts a chat from an ad (click-to-Messenger or WhatsApp), owlKEEPER remembers which ad it was. The order that follows is attributed to that ad, so you see **profit per campaign**, not just clicks.

## Decide

Pause campaigns with negative net profit for a week and move the budget to the ones that pay. Check again after the next festival: the best ads change with the season.`,
				BodyBN: `## যুক্ত করুন

**owlERP → Profit → Ads**-এ আপনার Meta বিজ্ঞাপন অ্যাকাউন্ট যুক্ত করুন। প্রতিটি ক্যাম্পেইন আর বিজ্ঞাপনের দৈনিক খরচ নিজে থেকেই আসে।

## অ্যাট্রিবিউশন

কাস্টমার বিজ্ঞাপন থেকে চ্যাট শুরু করলে (click-to-Messenger বা WhatsApp) owlKEEPER মনে রাখে কোন বিজ্ঞাপন ছিল। এরপরের অর্ডার সেই বিজ্ঞাপনের হিসাবে যায়, তাই আপনি শুধু ক্লিক নয়, **প্রতি ক্যাম্পেইনে লাভ** দেখেন।

## সিদ্ধান্ত নিন

নিট লাভ মাইনাস এমন ক্যাম্পেইন এক সপ্তাহ বন্ধ রেখে বাজেট লাভজনকগুলোতে দিন। পরের উৎসবের পর আবার দেখুন: সিজনের সাথে সেরা বিজ্ঞাপন বদলায়।`,
			},
		},
	}
}
