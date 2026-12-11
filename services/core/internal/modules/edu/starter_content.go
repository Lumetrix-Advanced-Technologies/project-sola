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

১. দোকানের প্রোফাইল পূরণ করুন (পরের পাঠ)।
২. কাস্টমার চ্যাটে যে কোড লেখেন, সেই কোডসহ পণ্য যোগ করুন।
৩. একটি চ্যাট চ্যানেল যুক্ত করুন, owlKEEPER-কে উত্তর দিতে দিন।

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

১. **bKash ও Nagad**: Books-এর সেটেলমেন্ট আর আপনার মার্চেন্ট স্টেটমেন্ট মিলিয়ে দেখুন। পার্থক্য হলে সাধারণত সেটা ওয়ালেটের নিজের প্যানেলে করা রিফান্ড: Books-এ লিখে রাখুন।
২. **কুরিয়ার**: প্রতিটি কুরিয়ারের পেমেন্ট ডেলিভারি হওয়া COD পার্সেলের সাথে মেলান। এক সপ্তাহের বেশি টাকা না এলে কুরিয়ারকে ফোন করুন।
৩. **নগদ টাকা**: ক্যাশ গুনে পার্থক্য থাকলে লিখে রাখুন।
৪. **রিটার্ন**: প্রতিটি ফেরত পার্সেলের ক্রেডিট নোট আছে কি না দেখুন।
৫. **ভ্যাট সারাংশ**: মাসের ভ্যাট রিপোর্ট খুলে রিটার্ন জমার আগে হিসাবরক্ষককে দিন।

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

১. **একই মাধ্যম**: যে bKash বা Nagad ওয়ালেট থেকে টাকা এসেছে, সেখানেই ফেরত দিন।
২. আপনি বাতিল করলে বা ডেলিভারি দিতে না পারলে **পুরো টাকা**।
৩. **সময়মতো**: দ্রুত, আর আপনার সেটিংস ও আইনের সময়সীমার মধ্যে।
৪. **লিখে রাখা**: প্রতিটি রিফান্ড অর্ডারে আর Books-এ দেখা যায় (বিক্রির ইনভয়েস হয়ে থাকলে ক্রেডিট নোট)।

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

১. **owlLIVE → Sessions**-এ একটি সেশন তৈরি করে যে পণ্যগুলো দেখাবেন সেগুলো যোগ করুন।
২. প্রতিটি পণ্যের ছোট, পরিষ্কার **কোড** (A2, B7) আর যথেষ্ট available স্টক আছে কি না দেখুন।
৩. **হোল্ড টাইম** ঠিক করুন: কমেন্টের পর কতক্ষণ পিসটি ক্রেতার জন্য আটকে থাকবে, তারপর আবার বিক্রিতে ফিরবে।
৪. লাইভ শুরু হলে সেশনটি আপনার Facebook পেজের লাইভ ভিডিওর সাথে যুক্ত করুন।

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

১. পণ্য আর ভ্যারিয়েন্ট খুঁজে বের করে;
২. হোল্ড টাইম পর্যন্ত ওই দর্শকের জন্য একটি পিস **আটকে রাখে**;
৩. চেকআউট লিংকসহ তাকে একটি **প্রাইভেট মেসেজ** পাঠায়।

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
