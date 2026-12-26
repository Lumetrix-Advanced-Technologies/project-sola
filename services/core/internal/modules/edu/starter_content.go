package edu

import "github.com/patihash/owletly/core/internal/contracts"

// The built-in starter academy (StarterVersion). Short, practical lessons in English and Bangla about Owletly's
// own products, written for Bangladeshi business owners. Legal and tax lessons describe what the product does and
// point to an adviser: they are not legal or tax advice.

func opt(id, en, bn string) contracts.AcademyQuizOption {
	return contracts.AcademyQuizOption{ID: id, TextEN: en, TextBN: bn}
}

func question(id, promptEN, promptBN, answer, explainEN, explainBN string, opts ...contracts.AcademyQuizOption) contracts.AcademyQuizQuestion {
	return contracts.AcademyQuizQuestion{ID: id, PromptEN: promptEN, PromptBN: promptBN, Options: opts, Answer: answer,
		ExplainEN: explainEN, ExplainBN: explainBN}
}

func starterCourses() []starterCourse {
	return []starterCourse{
		courseGettingStarted(),
		courseBooksVAT(),
		courseStock(),
		courseKeeper(),
		courseCODSafety(),
		courseGettingPaid(),
		courseLive(),
		courseXR(),
		courseProfit(),
	}
}

// --- 1. Getting started ----------------------------------------------------------------------------------------

func courseGettingStarted() starterCourse {
	return starterCourse{
		Slug: "getting-started", Product: "owletly", Difficulty: "beginner",
		TitleEN: "Getting started with Owletly", TitleBN: "Owletly দিয়ে শুরু করুন",
		SummaryEN: "Find your way around, set up your shop and take your first order.",
		SummaryBN: "ড্যাশবোর্ড চিনে নিন, দোকান সেট আপ করুন আর প্রথম অর্ডারটি নিন।",
		Lessons: []starterLesson{
			{
				Slug: "owletly-tour", Contexts: []string{"onboarding", "dashboard"}, Minutes: 4,
				TitleEN: "Your Owletly dashboard in five minutes", TitleBN: "পাঁচ মিনিটে আপনার Owletly ড্যাশবোর্ড",
				SummaryEN: "The five owl products and what each one does for your shop.",
				SummaryBN: "পাঁচটি owl প্রোডাক্ট আর প্রতিটি আপনার দোকানের জন্য কী করে।",
				BodyEN: `## One dashboard, five helpers

Owletly is the dashboard for your business. Each part has an owl name:

- **owlERP**: your books, stock, delivery safety (Shield) and profit. Every sale is recorded for you.
- **owlKEEPER**: your AI shopkeeper. It answers customers on Messenger, Instagram and WhatsApp, takes orders and sends checkout links, day and night.
- **owlLIVE**: sell on Facebook live. Comment codes become orders and stock is held for the buyer.
- **owlXR**: let customers try products on with their phone camera, or turn them around in 3D.
- **owlEDU**: this academy. Short lessons, in Bangla and English.

## Where to start

1. Fill in your shop profile (next lesson).
2. Add your products with the codes customers type in chat.
3. Connect one chat channel and let owlKEEPER answer.

Tip: the owl icon on each screen opens the lessons for that screen.`,
				BodyBN: `## একটি ড্যাশবোর্ড, পাঁচটি সহকারী

Owletly আপনার ব্যবসার ড্যাশবোর্ড। প্রতিটি অংশের একটি owl নাম আছে:

- **owlERP**: হিসাবের খাতা, স্টক, ডেলিভারি সুরক্ষা (Shield) আর লাভ। প্রতিটি বিক্রি নিজে থেকেই লেখা হয়।
- **owlKEEPER**: আপনার AI দোকানদার। Messenger, Instagram আর WhatsApp-এ কাস্টমারের উত্তর দেয়, অর্ডার নেয়, চেকআউট লিংক পাঠায়, দিন-রাত।
- **owlLIVE**: Facebook লাইভে বিক্রি। কমেন্টের কোড অর্ডার হয়ে যায়, ক্রেতার জন্য স্টক আটকে রাখা হয়।
- **owlXR**: কাস্টমার ফোনের ক্যামেরায় পণ্য পরে দেখতে পারেন, বা 3D-তে ঘুরিয়ে দেখতে পারেন।
- **owlEDU**: এই একাডেমি। ছোট ছোট পাঠ, বাংলা ও ইংরেজিতে।

## কোথা থেকে শুরু করবেন

1. দোকানের প্রোফাইল পূরণ করুন (পরের পাঠ)।
2. কাস্টমার চ্যাটে যে কোড লেখেন, সেই কোডসহ পণ্য যোগ করুন।
3. একটি চ্যাট চ্যানেল যুক্ত করুন, owlKEEPER-কে উত্তর দিতে দিন।

টিপ: প্রতিটি স্ক্রিনের পেঁচা আইকনে সেই স্ক্রিনের পাঠগুলো খোলে।`,
				Quiz: []contracts.AcademyQuizQuestion{
					question("q1", "Which product answers your customers in chat?", "কোন প্রোডাক্ট চ্যাটে কাস্টমারের উত্তর দেয়?", "keeper",
						"owlKEEPER is the AI shopkeeper for Messenger, Instagram and WhatsApp.",
						"owlKEEPER হলো Messenger, Instagram ও WhatsApp-এর AI দোকানদার।",
						opt("erp", "owlERP", "owlERP"), opt("keeper", "owlKEEPER", "owlKEEPER"), opt("xr", "owlXR", "owlXR")),
				},
			},
			{
				Slug: "shop-profile", Contexts: []string{"onboarding", "settings"}, Minutes: 5,
				TitleEN: "Set up your shop profile", TitleBN: "দোকানের প্রোফাইল সেট আপ করুন",
				SummaryEN: "The name customers see, your legal details and why your country is fixed.",
				SummaryBN: "কাস্টমার যে নাম দেখেন, আইনি তথ্য, আর দেশ কেন বদলানো যায় না।",
				BodyEN: `## The name your customers see

Your **shop name** appears on checkout pages, payment pages and in the AI agent's replies. Customers buy from **you**: Owletly never appears as the seller. A small "Powered by Owletly" line at the bottom of checkout pages is on by default; you can switch it off yourself on the Checkout links page.

## Legal details

Add your legal name, address, trade licence or BIN and a complaint phone or email. Bangladeshi online sellers must show an identity number and a complaint channel before a buyer pays; owlERP Shield warns you when one is missing.

## Country, currency and time zone

Your country is set when the workspace is created and cannot be changed later. It decides your tax rules (for example Bangladesh VAT) and which payment methods appear (bKash, Nagad and cash on delivery in Bangladesh). If you run a shop in another country, open a second workspace for it.`,
				BodyBN: `## কাস্টমার যে নাম দেখেন

আপনার **দোকানের নাম** চেকআউট পেজ, পেমেন্ট পেজ আর AI এজেন্টের উত্তরে দেখা যায়। কাস্টমার কেনেন **আপনার** কাছ থেকে: Owletly কখনো বিক্রেতা হিসেবে দেখায় না। চেকআউট পেজের নিচে ছোট্ট "Powered by Owletly" লেখাটি শুরুতে চালু থাকে, চাইলে Checkout links পেজ থেকে নিজেই বন্ধ করতে পারেন।

## আইনি তথ্য

আইনি নাম, ঠিকানা, ট্রেড লাইসেন্স বা BIN, আর অভিযোগ জানানোর ফোন বা ইমেইল দিন। বাংলাদেশে অনলাইন বিক্রেতাকে ক্রেতা টাকা দেওয়ার আগে একটি পরিচয় নম্বর ও অভিযোগের ঠিকানা দেখাতে হয়; কোনোটি না থাকলে owlERP Shield আপনাকে জানাবে।

## দেশ, মুদ্রা আর সময় অঞ্চল

ওয়ার্কস্পেস খোলার সময় দেশ ঠিক হয়, পরে বদলানো যায় না। দেশ অনুযায়ী ট্যাক্সের নিয়ম (যেমন বাংলাদেশের ভ্যাট) আর পেমেন্টের উপায় (বাংলাদেশে bKash, Nagad ও ক্যাশ অন ডেলিভারি) ঠিক হয়। অন্য দেশে দোকান থাকলে তার জন্য আলাদা ওয়ার্কস্পেস খুলুন।`,
				Quiz: []contracts.AcademyQuizQuestion{
					question("q1", "Who is the seller on your checkout pages?", "আপনার চেকআউট পেজে বিক্রেতা কে?", "you",
						"Your shop is always the seller. Owletly only provides the software.",
						"বিক্রেতা সবসময় আপনার দোকান। Owletly শুধু সফটওয়্যার দেয়।",
						opt("you", "My shop", "আমার দোকান"), opt("owletly", "Owletly", "Owletly"), opt("courier", "The courier", "কুরিয়ার")),
				},
			},
			{
				Slug: "invite-team", Contexts: []string{"team", "settings"}, Minutes: 4,
				TitleEN: "Invite your team with the right roles", TitleBN: "সঠিক দায়িত্ব দিয়ে টিমকে যুক্ত করুন",
				SummaryEN: "Give each person only what they need: sales, warehouse, accounts.",
				SummaryBN: "যার যতটুকু দরকার, ততটুকু: সেলস, গুদাম, হিসাব।",
				BodyEN: `## Roles in one line each

- **Owner**: everything, including billing and deleting the workspace.
- **Admin**: everything except owner-only actions.
- **Accountant**: owlERP Books: invoices, payments, VAT reports.
- **Sales**: inbox, customers, orders, checkout links and live selling.
- **Warehouse**: stock moves and courier dispatch.
- **Marketer**: profit dashboard, vouchers and try-on.
- **Viewer**: can look, cannot change.

## Good habits

- One login per person: never share the owner password. Every change is recorded with who made it.
- Start with the smallest role; you can add a role later.
- When someone leaves, disable their account the same day.

Every role can open owlEDU and keeps their own progress.`,
				BodyBN: `## এক লাইনে প্রতিটি রোল

- **Owner**: সবকিছু, বিলিং আর ওয়ার্কস্পেস মুছে ফেলাসহ।
- **Admin**: শুধু owner-এর কাজগুলো ছাড়া সবকিছু।
- **Accountant**: owlERP Books: ইনভয়েস, পেমেন্ট, ভ্যাট রিপোর্ট।
- **Sales**: ইনবক্স, কাস্টমার, অর্ডার, চেকআউট লিংক আর লাইভ সেলিং।
- **Warehouse**: স্টক আনা-নেওয়া আর কুরিয়ারে পাঠানো।
- **Marketer**: লাভের ড্যাশবোর্ড, ভাউচার আর ট্রাই-অন।
- **Viewer**: দেখতে পারেন, বদলাতে পারেন না।

## ভালো অভ্যাস

- প্রত্যেকের আলাদা লগইন: owner-এর পাসওয়ার্ড কখনো শেয়ার করবেন না। কে কী বদলেছেন, সব লেখা থাকে।
- সবচেয়ে ছোট রোল দিয়ে শুরু করুন; পরে রোল বাড়ানো যায়।
- কেউ চলে গেলে সেদিনই তার অ্যাকাউন্ট বন্ধ করুন।

সব রোলই owlEDU খুলতে পারেন, আর প্রত্যেকের অগ্রগতি আলাদা থাকে।`,
				Quiz: []contracts.AcademyQuizQuestion{
					question("q1", "Your packer books couriers and moves stock. Which role fits?", "আপনার প্যাকার কুরিয়ার বুক করেন আর স্টক সরান। কোন রোল মানানসই?", "warehouse",
						"Warehouse covers stock moves and courier dispatch, nothing more.",
						"Warehouse রোলে শুধু স্টক সরানো আর কুরিয়ারে পাঠানো থাকে।",
						opt("owner", "Owner", "Owner"), opt("warehouse", "Warehouse", "Warehouse"), opt("accountant", "Accountant", "Accountant")),
				},
			},
			{
				Slug: "first-order", Contexts: []string{"onboarding", "orders", "products"}, Minutes: 6,
				TitleEN: "Add a product and take your first order", TitleBN: "একটি পণ্য যোগ করুন, প্রথম অর্ডার নিন",
				SummaryEN: "From a product with a chat code to a confirmed cash-on-delivery order.",
				SummaryBN: "চ্যাট কোডসহ পণ্য থেকে কনফার্মড ক্যাশ অন ডেলিভারি অর্ডার পর্যন্ত।",
				BodyEN: `## 1. Add the product

Open **owlERP → Stock → Products** and add a product with a price and its stock. Give it a short **code** such as A2: customers type it in chat and in live comments.

## 2. Take the order

Either let owlKEEPER take it in chat, or create it yourself in **Orders → New order**: customer phone, address, items. Cash on delivery is the default in Bangladesh.

## 3. What happens next

- Stock is **reserved** so you cannot sell the same piece twice.
- owlERP Shield checks the COD risk and may ask for a confirmation call or an advance.
- When the order is ready, book the courier from the order. The invoice and the accounting entries are created for you.`,
				BodyBN: `## ১. পণ্য যোগ করুন

**owlERP → Stock → Products**-এ গিয়ে দাম আর স্টকসহ একটি পণ্য যোগ করুন। একটি ছোট **কোড** দিন, যেমন A2: কাস্টমার চ্যাটে আর লাইভ কমেন্টে এই কোড লেখেন।

## ২. অর্ডার নিন

owlKEEPER-কে চ্যাটে অর্ডার নিতে দিন, অথবা নিজে **Orders → New order**-এ তৈরি করুন: কাস্টমারের ফোন, ঠিকানা, পণ্য। বাংলাদেশে ক্যাশ অন ডেলিভারি শুরু থেকেই চালু।

## ৩. এরপর কী হয়

- স্টক **রিজার্ভ** হয়, তাই একই পিস দুবার বিক্রি হয় না।
- owlERP Shield COD ঝুঁকি দেখে, দরকার হলে কনফার্মেশন কল বা অগ্রিম চায়।
- অর্ডার তৈরি হলে অর্ডার থেকেই কুরিয়ার বুক করুন। ইনভয়েস আর হিসাবের এন্ট্রি নিজে থেকেই হয়।`,
			},
		},
	}
}

// --- 2. owlERP Books: VAT and Mushak ---------------------------------------------------------------------------

func courseBooksVAT() starterCourse {
	return starterCourse{
		Slug: "books-vat-basics", Product: "erp", Difficulty: "beginner",
		TitleEN: "owlERP Books: VAT and Mushak basics", TitleBN: "owlERP Books: ভ্যাট আর মূসক-এর প্রাথমিক কথা",
		SummaryEN: "How your sales become accounts, your VAT status, Mushak-6.3 invoices and a calm month-end.",
		SummaryBN: "বিক্রি কীভাবে হিসাব হয়, আপনার ভ্যাট অবস্থা, মূসক-৬.৩ ইনভয়েস আর ঝামেলাহীন মাস শেষ।",
		Lessons: []starterLesson{
			{
				Slug: "books-how-it-works", Contexts: []string{"books", "invoices"}, Minutes: 5,
				TitleEN: "How owlERP Books records a sale", TitleBN: "owlERP Books কীভাবে একটি বিক্রি লেখে",
				SummaryEN: "Order, invoice, payment: the entries are made for you.",
				SummaryBN: "অর্ডার, ইনভয়েস, পেমেন্ট: এন্ট্রিগুলো নিজে থেকেই হয়।",
				BodyEN: `## You sell, Books writes it down

Every confirmed order becomes an **invoice**, and every invoice and payment becomes a balanced journal entry (double entry: what comes in on one side goes out on the other). You do not post journals by hand for normal sales.

## Cash on delivery is money owed to you

When the courier delivers a COD parcel, the cash is with the courier, not with you. Books keeps it as **receivable from the courier** until the courier pays you. That is why your sales can be high while your bank balance is low.

## What to check each week

- Open invoices: orders delivered but not yet paid.
- Courier receivables: COD cash still with couriers.
- Returns: refused parcels reverse the sale with a credit note.`,
				BodyBN: `## আপনি বিক্রি করেন, Books লিখে রাখে

প্রতিটি কনফার্মড অর্ডার একটি **ইনভয়েস** হয়, আর প্রতিটি ইনভয়েস ও পেমেন্ট একটি ব্যালান্সড জার্নাল এন্ট্রি হয় (ডাবল এন্ট্রি: এক দিকে যা আসে, অন্য দিকে তা যায়)। সাধারণ বিক্রির জন্য হাতে জার্নাল লিখতে হয় না।

## ক্যাশ অন ডেলিভারি মানে আপনার পাওনা টাকা

কুরিয়ার COD পার্সেল ডেলিভারি দিলে টাকা থাকে কুরিয়ারের কাছে, আপনার কাছে না। কুরিয়ার টাকা দেওয়া পর্যন্ত Books এটিকে **কুরিয়ারের কাছে পাওনা** হিসেবে রাখে। তাই বিক্রি বেশি হলেও ব্যাংকে টাকা কম দেখাতে পারে।

## প্রতি সপ্তাহে যা দেখবেন

- খোলা ইনভয়েস: ডেলিভারি হয়েছে কিন্তু টাকা আসেনি।
- কুরিয়ারের কাছে পাওনা: এখনো কুরিয়ারের কাছে থাকা COD টাকা।
- রিটার্ন: ফেরত আসা পার্সেলের বিক্রি ক্রেডিট নোট দিয়ে বাতিল হয়।`,
				Quiz: []contracts.AcademyQuizQuestion{
					question("q1", "A COD parcel was delivered yesterday. Where is the money in your books?", "গতকাল একটি COD পার্সেল ডেলিভারি হয়েছে। আপনার খাতায় টাকাটা কোথায়?", "courier",
						"Until the courier settles, it is a receivable from the courier.",
						"কুরিয়ার টাকা না দেওয়া পর্যন্ত এটি কুরিয়ারের কাছে পাওনা।",
						opt("bank", "In the bank", "ব্যাংকে"), opt("courier", "Receivable from the courier", "কুরিয়ারের কাছে পাওনা"),
						opt("nowhere", "Nowhere yet", "এখনো কোথাও না")),
				},
			},
			{
				Slug: "vat-status", Contexts: []string{"books", "vat", "settings"}, Minutes: 5,
				TitleEN: "Your VAT status: registered, turnover tax or not registered", TitleBN: "আপনার ভ্যাট অবস্থা: নিবন্ধিত, টার্নওভার কর, নাকি অনিবন্ধিত",
				SummaryEN: "Tell Books your status once; it titles invoices and picks the right tax code.",
				SummaryBN: "Books-কে একবার আপনার অবস্থা জানান; সে ইনভয়েসের শিরোনাম আর সঠিক ট্যাক্স কোড বেছে নেয়।",
				BodyEN: `## Three possible answers

In **Books → Company settings** declare one of:

- **VAT registered** (you have a BIN): invoices are VAT invoices and the standard rate applies unless a product has another code.
- **Turnover tax enlisted**: you pay turnover tax on sales instead of VAT.
- **Not registered**: no VAT is charged on your invoices.

The thresholds that decide which one applies change with the budget. Check the current ones with your tax adviser; Books shows a warning until you declare a status.

## Why it matters

The status decides the **title** of your invoice, the **default tax code** on new products and what appears in your VAT summary. Rates come from Owletly's tax configuration for Bangladesh, kept up to date by our team; they are not tax advice.`,
				BodyBN: `## তিনটি সম্ভাব্য উত্তর

**Books → Company settings**-এ এর একটি জানান:

- **ভ্যাট নিবন্ধিত** (আপনার BIN আছে): ইনভয়েস হবে ভ্যাট ইনভয়েস, কোনো পণ্যের আলাদা কোড না থাকলে সাধারণ হার প্রযোজ্য।
- **টার্নওভার কর তালিকাভুক্ত**: ভ্যাটের বদলে বিক্রির উপর টার্নওভার কর দেন।
- **অনিবন্ধিত**: আপনার ইনভয়েসে ভ্যাট ধরা হয় না।

কোনটি প্রযোজ্য, তা ঠিক করার সীমা বাজেটের সাথে বদলায়। বর্তমান সীমা আপনার ট্যাক্স পরামর্শদাতার কাছ থেকে জেনে নিন; অবস্থা না জানানো পর্যন্ত Books সতর্ক করবে।

## কেন জরুরি

এই অবস্থা অনুযায়ী ইনভয়েসের **শিরোনাম**, নতুন পণ্যের **ডিফল্ট ট্যাক্স কোড** আর ভ্যাট সারাংশে কী আসবে তা ঠিক হয়। হারগুলো আসে বাংলাদেশের জন্য Owletly-র ট্যাক্স কনফিগারেশন থেকে, যা আমাদের টিম হালনাগাদ রাখে; এটি ট্যাক্স পরামর্শ নয়।`,
			},
			{
				Slug: "mushak-6-3", Contexts: []string{"invoices", "vat"}, Minutes: 6,
				TitleEN: "Mushak-6.3: what a VAT invoice must show", TitleBN: "মূসক-৬.৩: ভ্যাট ইনভয়েসে যা থাকতে হবে",
				SummaryEN: "The details owlERP prints for you and the ones only you can provide.",
				SummaryBN: "owlERP যা নিজে ছাপে, আর যা শুধু আপনিই দিতে পারেন।",
				BodyEN: `## The tax invoice

When you are VAT registered, each sale needs a **Mushak-6.3** tax invoice. owlERP Books prints it from the order with:

- your name, address and **BIN**;
- the buyer's name and address (and the buyer's BIN when the buyer is registered);
- a serial invoice number, date and time;
- each item with quantity, price, the VAT rate and the VAT amount, and the total.

## What only you can do

- Keep your BIN and address correct in Company settings: they are printed on every invoice.
- Do not delete invoices. A return or a discount after sale is a **credit note** (Mushak-6.7), which Books creates when you return or refund an order.

Ask your adviser how long to keep invoice copies; Books keeps every invoice and its number sequence.`,
				BodyBN: `## ট্যাক্স ইনভয়েস

আপনি ভ্যাট নিবন্ধিত হলে প্রতিটি বিক্রির জন্য একটি **মূসক-৬.৩** ট্যাক্স ইনভয়েস লাগে। owlERP Books অর্ডার থেকে এটি ছাপে, যাতে থাকে:

- আপনার নাম, ঠিকানা আর **BIN**;
- ক্রেতার নাম ও ঠিকানা (ক্রেতা নিবন্ধিত হলে তার BIN);
- ক্রমিক ইনভয়েস নম্বর, তারিখ আর সময়;
- প্রতিটি পণ্যের পরিমাণ, দাম, ভ্যাটের হার, ভ্যাটের পরিমাণ আর মোট।

## যা শুধু আপনিই করতে পারেন

- Company settings-এ BIN আর ঠিকানা ঠিক রাখুন: প্রতিটি ইনভয়েসে এগুলো ছাপা হয়।
- ইনভয়েস মুছবেন না। বিক্রির পর ফেরত বা ছাড় হলে সেটি **ক্রেডিট নোট** (মূসক-৬.৭), যা অর্ডার ফেরত বা রিফান্ড করলে Books তৈরি করে।

ইনভয়েসের কপি কত দিন রাখতে হবে, পরামর্শদাতার কাছে জেনে নিন; Books প্রতিটি ইনভয়েস আর তার নম্বরের ধারা রেখে দেয়।`,
				Quiz: []contracts.AcademyQuizQuestion{
					question("q1", "A customer returns a delivered dress. What do you issue?", "একজন কাস্টমার ডেলিভারি হওয়া একটি জামা ফেরত দিলেন। আপনি কী দেবেন?", "credit",
						"A return after sale is a credit note (Mushak-6.7); the original invoice stays.",
						"বিক্রির পর ফেরত মানে ক্রেডিট নোট (মূসক-৬.৭); মূল ইনভয়েস থেকে যায়।",
						opt("delete", "Delete the invoice", "ইনভয়েস মুছে দিই"), opt("credit", "A credit note (Mushak-6.7)", "ক্রেডিট নোট (মূসক-৬.৭)"),
						opt("nothing", "Nothing", "কিছু না")),
				},
			},
			{
				Slug: "month-end", Contexts: []string{"books", "payments"}, Difficulty: "intermediate", Minutes: 6,
				TitleEN: "Month-end in twenty minutes", TitleBN: "বিশ মিনিটে মাস শেষের হিসাব",
				SummaryEN: "Match bKash, Nagad, courier and cash, then read your VAT summary.",
				SummaryBN: "bKash, Nagad, কুরিয়ার আর নগদ মিলিয়ে নিন, তারপর ভ্যাট সারাংশ দেখুন।",
				BodyEN: `## The checklist

1. **bKash and Nagad**: compare the settlements in Books with your merchant statements. A difference is usually a refund made in the wallet's own panel: record it in Books.
2. **Couriers**: match each courier's payout with the delivered COD parcels. Parcels delivered but not paid for more than a week need a call to the courier.
3. **Cash**: count the drawer and record the difference, if any.
4. **Returns**: every refused parcel should have its credit note.
5. **VAT summary**: open the month's VAT report and share it with your accountant before the return is due.

## Close the month

When everything matches, lock the month so nobody changes it by mistake. Corrections then go into the next month with a note.`,
				BodyBN: `## চেকলিস্ট

1. **bKash ও Nagad**: Books-এর সেটেলমেন্ট আর আপনার মার্চেন্ট স্টেটমেন্ট মিলিয়ে দেখুন। পার্থক্য হলে সাধারণত সেটা ওয়ালেটের নিজের প্যানেলে করা রিফান্ড: Books-এ লিখে রাখুন।
2. **কুরিয়ার**: প্রতিটি কুরিয়ারের পেমেন্ট ডেলিভারি হওয়া COD পার্সেলের সাথে মেলান। এক সপ্তাহের বেশি টাকা না এলে কুরিয়ারকে ফোন করুন।
3. **নগদ টাকা**: ক্যাশ গুনে পার্থক্য থাকলে লিখে রাখুন।
4. **রিটার্ন**: প্রতিটি ফেরত পার্সেলের ক্রেডিট নোট আছে কি না দেখুন।
5. **ভ্যাট সারাংশ**: মাসের ভ্যাট রিপোর্ট খুলে রিটার্ন জমার আগে হিসাবরক্ষককে দিন।

## মাস বন্ধ করুন

সব মিলে গেলে মাসটি লক করুন, যাতে কেউ ভুল করে বদলাতে না পারে। এরপর সংশোধন পরের মাসে নোটসহ করুন।`,
			},
		},
	}
}

// --- 3. owlERP Stock -------------------------------------------------------------------------------------------

func courseStock() starterCourse {
	return starterCourse{
		Slug: "stock-and-seasons", Product: "erp", Difficulty: "beginner",
		TitleEN: "owlERP Stock: stock you can trust", TitleBN: "owlERP Stock: ভরসাযোগ্য স্টক",
		SummaryEN: "Products and chat codes, reservations, seasonal prices and buying before the rush.",
		SummaryBN: "পণ্য ও চ্যাট কোড, রিজার্ভেশন, সিজনের দাম আর ভিড়ের আগে কেনাকাটা।",
		Lessons: []starterLesson{
			{
				Slug: "products-and-codes", Contexts: []string{"products", "stock", "inbox"}, Minutes: 5,
				TitleEN: "Products, variants and chat codes", TitleBN: "পণ্য, ভ্যারিয়েন্ট আর চ্যাট কোড",
				SummaryEN: "One product, many sizes and colours, and a code customers can type.",
				SummaryBN: "এক পণ্য, অনেক সাইজ-রং, আর কাস্টমার যে কোড লিখতে পারেন।",
				BodyEN: `## Variants

A hoodie in M, L and XL and in black and maroon is **one product with six variants**. Each variant has its own stock, so "M black is sold out" is exact.

## Codes

Give the product a short **code** (A2) and each variant a longer one (A2-M-BLK). Customers write "A2 M black" in chat or comment "A2" in a live; owlKEEPER and owlLIVE find the product from it.

## Photos and names in Bangla

Add a Bangla name: the agent uses it when the customer writes in Bangla. Good photos help the AI match a customer's screenshot to your product.`,
				BodyBN: `## ভ্যারিয়েন্ট

M, L, XL সাইজে আর কালো ও মেরুন রঙে একটি হুডি মানে **একটি পণ্য, ছয়টি ভ্যারিয়েন্ট**। প্রতিটি ভ্যারিয়েন্টের নিজস্ব স্টক, তাই "M কালো শেষ" কথাটা একদম ঠিক থাকে।

## কোড

পণ্যকে একটি ছোট **কোড** দিন (A2), আর প্রতিটি ভ্যারিয়েন্টকে একটু বড় কোড (A2-M-BLK)। কাস্টমার চ্যাটে লেখেন "A2 M কালো" বা লাইভে কমেন্ট করেন "A2"; owlKEEPER আর owlLIVE এই কোড থেকেই পণ্য খুঁজে নেয়।

## বাংলা নাম আর ছবি

বাংলা নাম যোগ করুন: কাস্টমার বাংলায় লিখলে এজেন্ট সেটাই ব্যবহার করে। ভালো ছবি থাকলে কাস্টমারের স্ক্রিনশটের সাথে AI সহজে পণ্য মেলাতে পারে।`,
			},
			{
				Slug: "reservations", Contexts: []string{"stock", "orders", "live"}, Minutes: 4,
				TitleEN: "How reservations stop overselling", TitleBN: "রিজার্ভেশন কীভাবে বাড়তি বিক্রি থামায়",
				SummaryEN: "Stock is held for an order the moment it is placed, and released if it is cancelled.",
				SummaryBN: "অর্ডার হওয়ার সাথে সাথে স্টক আটকে রাখা হয়, বাতিল হলে ছেড়ে দেওয়া হয়।",
				BodyEN: `## Available is not the same as on the shelf

**On hand** is what is physically in your warehouse. **Available** is on hand minus what is **reserved** for orders that are not yet dispatched. owlKEEPER and checkout pages only sell what is available.

## When stock is held and released

- An order or a live comment reserves the pieces immediately.
- A checkout link holds them for a limited time; if the customer does not finish, they come back.
- Cancelling an order releases its reservation; dispatching it turns the reservation into a real stock move.

If available looks wrong, open the product's **moves** to see every change with who made it.`,
				BodyBN: `## "অ্যাভেইলেবল" আর তাকে থাকা এক কথা না

**On hand** হলো গুদামে আসলে যা আছে। **Available** হলো on hand থেকে এখনো পাঠানো হয়নি এমন অর্ডারের জন্য **রিজার্ভ** করা পরিমাণ বাদ দিয়ে যা থাকে। owlKEEPER আর চেকআউট পেজ শুধু available পরিমাণই বিক্রি করে।

## কখন স্টক আটকে রাখা হয় আর ছাড়া হয়

- অর্ডার বা লাইভ কমেন্ট হলেই পিসগুলো রিজার্ভ হয়।
- চেকআউট লিংক কিছু সময়ের জন্য স্টক ধরে রাখে; কাস্টমার শেষ না করলে স্টক ফিরে আসে।
- অর্ডার বাতিল করলে রিজার্ভেশন ছাড়া হয়; পাঠিয়ে দিলে রিজার্ভেশন আসল স্টক মুভ হয়ে যায়।

available ভুল মনে হলে পণ্যের **moves** খুলে দেখুন, প্রতিটি পরিবর্তন কে করেছে তা লেখা আছে।`,
			},
			{
				Slug: "seasonal-pricing", Contexts: []string{"products", "pricing"}, Difficulty: "intermediate", Minutes: 6,
				TitleEN: "Seasonal and event pricing: Eid, Puja, Boishakh and winter", TitleBN: "সিজন ও উৎসবের দাম: ঈদ, পূজা, বৈশাখ আর শীত",
				SummaryEN: "Set the price once for the season; it starts and stops on its own.",
				SummaryBN: "সিজনের দাম একবার ঠিক করুন; নিজে থেকেই শুরু ও শেষ হয়।",
				BodyEN: `## Price rules with dates

In **Stock → Pricing** create an event such as "Eid ul-Fitr" with start and end dates and a price or a percentage for a product, a category or the whole store. During those dates the agent, checkout pages and orders all use it automatically.

## Seasonal products

Mark winter wear or raincoats as **seasonal**. Out of season you can show them as **pre-order** or hide them, so the agent does not promise a jacket in June.

## Good practice

- Set the event a week before; check the preview, which shows exactly which price applies on a date.
- Avoid stacking: when two rules apply, the more specific one (product before category before store) wins.`,
				BodyBN: `## তারিখসহ দামের নিয়ম

**Stock → Pricing**-এ "ঈদুল ফিতর"-এর মতো একটি ইভেন্ট তৈরি করুন: শুরু আর শেষের তারিখ, আর একটি পণ্য, ক্যাটাগরি বা পুরো দোকানের জন্য দাম বা শতাংশ। ওই কয়দিন এজেন্ট, চেকআউট পেজ আর অর্ডার সবই নিজে থেকে সেই দাম ব্যবহার করে।

## সিজনাল পণ্য

শীতের কাপড় বা রেইনকোটকে **সিজনাল** হিসেবে চিহ্নিত করুন। সিজনের বাইরে এগুলো **প্রি-অর্ডার** হিসেবে দেখাতে বা লুকিয়ে রাখতে পারেন, যাতে এজেন্ট জুন মাসে জ্যাকেটের কথা না দেয়।

## ভালো অভ্যাস

- এক সপ্তাহ আগে ইভেন্ট সেট করুন; প্রিভিউ দেখুন, কোন তারিখে কোন দাম তা সেখানে দেখায়।
- একাধিক নিয়ম জমাবেন না: দুটি নিয়ম মিললে বেশি নির্দিষ্টটি জেতে (পণ্য, তারপর ক্যাটাগরি, তারপর দোকান)।`,
				Quiz: []contracts.AcademyQuizQuestion{
					question("q1", "A store-wide 10% Eid rule and a product price for A2 both apply. Which price does A2 get?",
						"দোকানজুড়ে ১০% ঈদ ছাড় আর A2-এর নিজস্ব দাম, দুটোই প্রযোজ্য। A2 কোন দাম পাবে?", "product",
						"The more specific rule wins: the product's own price.",
						"বেশি নির্দিষ্ট নিয়ম জেতে: পণ্যের নিজস্ব দাম।",
						opt("store", "The store-wide 10%", "দোকানজুড়ে ১০%"), opt("product", "The product's own price", "পণ্যের নিজস্ব দাম"),
						opt("both", "Both, one after the other", "দুটোই, একটার পর একটা")),
				},
			},
			{
				Slug: "reorder-before-season", Contexts: []string{"stock", "purchases"}, Difficulty: "intermediate", Minutes: 5,
				TitleEN: "Reorder rules and purchase orders before the rush", TitleBN: "ভিড়ের আগে রিঅর্ডার নিয়ম আর পারচেজ অর্ডার",
				SummaryEN: "Let Stock tell you what to buy, and from whom, before Eid.",
				SummaryBN: "ঈদের আগে কী আর কার কাছ থেকে কিনবেন, Stock-ই জানিয়ে দিক।",
				BodyEN: `## Reorder rules

For each fast seller set a **minimum** and a **reorder quantity**. When available stock falls below the minimum, Stock suggests a purchase order to your usual supplier.

## Purchase orders

Send the purchase order, then **receive** it when the goods arrive: the stock and the supplier bill are updated together, and the cost feeds your profit report.

## Before a festival

Raise the minimums of festival products three to four weeks early: suppliers and couriers are slow in the last week before Eid.`,
				BodyBN: `## রিঅর্ডার নিয়ম

দ্রুত বিক্রি হওয়া প্রতিটি পণ্যের জন্য একটি **মিনিমাম** আর একটি **রিঅর্ডার পরিমাণ** ঠিক করুন। available স্টক মিনিমামের নিচে নামলে Stock আপনার নিয়মিত সাপ্লায়ারের কাছে পারচেজ অর্ডারের পরামর্শ দেয়।

## পারচেজ অর্ডার

পারচেজ অর্ডার পাঠান, মাল এলে **receive** করুন: স্টক আর সাপ্লায়ারের বিল একসাথে হালনাগাদ হয়, আর খরচ আপনার লাভের রিপোর্টে যায়।

## উৎসবের আগে

উৎসবের পণ্যের মিনিমাম তিন-চার সপ্তাহ আগে বাড়ান: ঈদের আগের শেষ সপ্তাহে সাপ্লায়ার আর কুরিয়ার দুটোই ধীর হয়ে যায়।`,
			},
		},
	}
}

// --- 4. owlKEEPER ----------------------------------------------------------------------------------------------

func courseKeeper() starterCourse {
	return starterCourse{
		Slug: "keeper-ai-shopkeeper", Product: "keeper", Difficulty: "beginner",
		TitleEN: "owlKEEPER: your AI shopkeeper that never sleeps", TitleBN: "owlKEEPER: আপনার AI দোকানদার, যে কখনো ঘুমায় না",
		SummaryEN: "Connect your chats, decide when a person takes over and keep the agent's answers right.",
		SummaryBN: "চ্যাট যুক্ত করুন, কখন মানুষ দায়িত্ব নেবে ঠিক করুন, আর এজেন্টের উত্তর সঠিক রাখুন।",
		Lessons: []starterLesson{
			{
				Slug: "connect-channels", Contexts: []string{"inbox", "channels", "settings"}, Minutes: 5,
				TitleEN: "Connect Messenger, Instagram and WhatsApp", TitleBN: "Messenger, Instagram আর WhatsApp যুক্ত করুন",
				SummaryEN: "One inbox for every chat, with the agent answering on all of them.",
				SummaryBN: "সব চ্যাটের জন্য একটি ইনবক্স, আর সবগুলোতেই এজেন্ট উত্তর দেয়।",
				BodyEN: `## One inbox

Open **owlKEEPER → Channels** and connect your Facebook Page (Messenger and comments), your Instagram business account and your WhatsApp Business number. New messages from all of them arrive in one **inbox**.

## Test before you go live

Use **Try the agent** to chat with your own agent in a sandbox: nothing is sent to real customers. Ask about a product, a price and delivery, and check the answers.

## The 24-hour rule

Meta lets you reply freely for 24 hours after the customer's last message. After that, WhatsApp needs an approved template; the inbox tells you when a conversation is outside the window.`,
				BodyBN: `## একটি ইনবক্স

**owlKEEPER → Channels**-এ গিয়ে আপনার Facebook পেজ (Messenger ও কমেন্ট), Instagram বিজনেস অ্যাকাউন্ট আর WhatsApp বিজনেস নম্বর যুক্ত করুন। সবগুলো থেকে নতুন মেসেজ একটি **ইনবক্সে** আসে।

## চালু করার আগে পরীক্ষা করুন

**Try the agent** দিয়ে স্যান্ডবক্সে নিজের এজেন্টের সাথে চ্যাট করুন: আসল কাস্টমারের কাছে কিছু যায় না। একটি পণ্য, দাম আর ডেলিভারি নিয়ে প্রশ্ন করে উত্তরগুলো দেখে নিন।

## ২৪ ঘণ্টার নিয়ম

কাস্টমারের শেষ মেসেজের পর ২৪ ঘণ্টা পর্যন্ত Meta আপনাকে স্বাধীনভাবে উত্তর দিতে দেয়। এরপর WhatsApp-এ অনুমোদিত টেমপ্লেট লাগে; কোনো কথোপকথন সময়ের বাইরে গেলে ইনবক্স জানিয়ে দেয়।`,
			},
			{
				Slug: "autopilot-and-handoff", Contexts: []string{"inbox"}, Minutes: 5,
				TitleEN: "Autopilot and handoff: when a person takes over", TitleBN: "অটোপাইলট আর হ্যান্ডঅফ: কখন মানুষ দায়িত্ব নেয়",
				SummaryEN: "The agent answers by itself and passes the chat to your team when it should.",
				SummaryBN: "এজেন্ট নিজে উত্তর দেয়, আর দরকার হলে চ্যাট আপনার টিমকে দিয়ে দেয়।",
				BodyEN: `## Autopilot

With **autopilot** on, the agent answers new conversations by itself: product questions, prices, stock, and taking the order. You can switch autopilot off for one conversation at any time and reply yourself.

## Handoff

The agent hands the chat to a person when:

- the customer asks for a human or uses one of your **handoff words** (for example "manush");
- the customer complains;
- it is unsure several times in a row, or has answered many times in one chat.

Handed-off chats wait in the inbox with a note saying why. Outside your **business hours** the agent tells the customer when your team will reply.`,
				BodyBN: `## অটোপাইলট

**অটোপাইলট** চালু থাকলে এজেন্ট নতুন কথোপকথনে নিজেই উত্তর দেয়: পণ্যের প্রশ্ন, দাম, স্টক আর অর্ডার নেওয়া। যেকোনো সময় একটি কথোপকথনের অটোপাইলট বন্ধ করে নিজে উত্তর দিতে পারেন।

## হ্যান্ডঅফ

এজেন্ট চ্যাটটি মানুষের হাতে দেয় যখন:

- কাস্টমার মানুষ চান বা আপনার কোনো **হ্যান্ডঅফ শব্দ** লেখেন (যেমন "মানুষ");
- কাস্টমার অভিযোগ করেন;
- পরপর কয়েকবার নিশ্চিত না হয়, বা এক চ্যাটে অনেকবার উত্তর দিয়ে ফেলে।

হ্যান্ডঅফ হওয়া চ্যাট কারণসহ ইনবক্সে অপেক্ষা করে। আপনার **কাজের সময়ের** বাইরে এজেন্ট কাস্টমারকে জানায় টিম কখন উত্তর দেবে।`,
				Quiz: []contracts.AcademyQuizQuestion{
					question("q1", "A customer writes \"I want to talk to a manush\". What does the agent do?",
						"একজন কাস্টমার লিখলেন \"মানুষের সাথে কথা বলতে চাই\"। এজেন্ট কী করে?", "handoff",
						"A request for a human is a handoff: the chat goes to your team.",
						"মানুষ চাওয়া মানেই হ্যান্ডঅফ: চ্যাটটি আপনার টিমের কাছে যায়।",
						opt("ignore", "Keeps answering", "উত্তর দিতেই থাকে"), opt("handoff", "Hands the chat to your team", "চ্যাট আপনার টিমকে দেয়"),
						opt("close", "Closes the chat", "চ্যাট বন্ধ করে দেয়")),
				},
			},
			{
				Slug: "agent-speaks-for-your-shop", Contexts: []string{"inbox", "settings"}, Minutes: 4,
				TitleEN: "Your agent speaks for your shop", TitleBN: "আপনার এজেন্ট কথা বলে আপনার দোকানের হয়ে",
				SummaryEN: "Its name, its languages and its tone are yours to choose.",
				SummaryBN: "এর নাম, ভাষা আর কথার ধরন আপনিই ঠিক করেন।",
				BodyEN: `## Your shop's assistant

Customers talk to **your shop**. By default the agent introduces itself as your shop's assistant (for example "Dhaka Threads assistant"); you can give it a name such as "Nodi" in **owlKEEPER → Settings → Persona**. It never presents itself as Owletly.

## Languages

The agent understands Bangla, English and Banglish (Bangla in Latin letters). By default it answers Banglish messages in Bangla script; add Banglish to the reply languages if your customers prefer it.

## Tone

It uses the respectful **apni** form and a friendly honorific such as apu or bhaiya, keeps answers short and uses at most one emoji.`,
				BodyBN: `## আপনার দোকানের সহকারী

কাস্টমার কথা বলেন **আপনার দোকানের** সাথে। শুরুতে এজেন্ট নিজেকে আপনার দোকানের সহকারী হিসেবে পরিচয় দেয় (যেমন "Dhaka Threads assistant"); চাইলে **owlKEEPER → Settings → Persona**-তে "নদী"-র মতো একটি নাম দিতে পারেন। এটি কখনো নিজেকে Owletly বলে পরিচয় দেয় না।

## ভাষা

এজেন্ট বাংলা, ইংরেজি আর বাংলিশ (ইংরেজি অক্ষরে বাংলা) বোঝে। শুরুতে বাংলিশ মেসেজের উত্তর দেয় বাংলা অক্ষরে; আপনার কাস্টমাররা বাংলিশ পছন্দ করলে উত্তরের ভাষায় বাংলিশ যোগ করুন।

## কথার ধরন

এটি সম্মানজনক **আপনি** ব্যবহার করে, আপু বা ভাইয়ার মতো আন্তরিক সম্বোধন করে, উত্তর ছোট রাখে আর সর্বোচ্চ একটি ইমোজি দেয়।`,
			},
			{
				Slug: "agent-never-invents-prices", Contexts: []string{"inbox", "products"}, Minutes: 4,
				TitleEN: "Why the agent never invents a price", TitleBN: "এজেন্ট কেন কখনো নিজে দাম বানায় না",
				SummaryEN: "It only states facts from your catalog, so keep the catalog right.",
				SummaryBN: "এটি শুধু আপনার ক্যাটালগের তথ্য বলে, তাই ক্যাটালগ ঠিক রাখুন।",
				BodyEN: `## The facts rule

Before a reply is sent, Owletly checks it: every price, discount, delivery charge and stock statement must come from your catalog and settings. A reply with a number that is not in the facts is replaced by a safe answer.

## What this means for you

- Wrong price in a reply? Fix the **product price** or the **pricing event**, not the agent.
- The agent will only quote a delivery time if you wrote one in **delivery time** in the settings.
- If a product is missing from the catalog, the agent asks for the code or a screenshot instead of guessing.`,
				BodyBN: `## তথ্যের নিয়ম

উত্তর পাঠানোর আগে Owletly সেটি যাচাই করে: প্রতিটি দাম, ছাড়, ডেলিভারি চার্জ আর স্টকের কথা আপনার ক্যাটালগ ও সেটিংস থেকে আসতে হবে। তথ্যে নেই এমন সংখ্যা থাকলে উত্তরটি একটি নিরাপদ উত্তর দিয়ে বদলে যায়।

## আপনার জন্য এর মানে

- উত্তরে দাম ভুল? এজেন্ট নয়, **পণ্যের দাম** বা **প্রাইসিং ইভেন্ট** ঠিক করুন।
- সেটিংসে **ডেলিভারি সময়** লিখে রাখলে তবেই এজেন্ট ডেলিভারির সময় বলবে।
- ক্যাটালগে পণ্য না থাকলে এজেন্ট অনুমান না করে কোড বা স্ক্রিনশট চায়।`,
				Quiz: []contracts.AcademyQuizQuestion{
					question("q1", "The agent quoted an old price. What should you fix?", "এজেন্ট পুরোনো দাম বলেছে। কী ঠিক করবেন?", "catalog",
						"The agent only repeats your catalog: fix the product price or the pricing event.",
						"এজেন্ট শুধু আপনার ক্যাটালগের কথা বলে: পণ্যের দাম বা প্রাইসিং ইভেন্ট ঠিক করুন।",
						opt("agent", "Retrain the agent", "এজেন্টকে নতুন করে শেখাই"), opt("catalog", "The product price or pricing event", "পণ্যের দাম বা প্রাইসিং ইভেন্ট"),
						opt("nothing", "Nothing, it will learn", "কিছু না, নিজেই শিখবে")),
				},
			},
		},
	}
}
