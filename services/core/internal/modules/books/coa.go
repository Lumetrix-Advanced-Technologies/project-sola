package books

// Bangladesh SME chart of accounts (country pack "BD", ADR-0019), tuned for COD social commerce: courier COD
// receivables per courier, bKash/Nagad merchant wallets, VAT output/input (Mushak), customer advances
// (advance fees, D-051), Meta advertising, delivery and return (RTO) costs, payment-gateway fees.
// Codes follow overview.md §6.3 (1120 AR, 1131 courier receivable, 1150 bKash, 2210 VAT, 2310 advances …).

type accountTpl struct {
	Code, Name, NameBn, Type, Subtype string
	Reconcilable, System              bool
	Parent                            string
}

var bdChart = []accountTpl{
	// ── assets ──
	{Code: "1101", Name: "Cash in hand", NameBn: "হাতে নগদ", Type: TypeAsset, Subtype: "cash", Reconcilable: true, System: true},
	{Code: "1102", Name: "Petty cash", NameBn: "খুচরা নগদ", Type: TypeAsset, Subtype: "cash", Reconcilable: true},
	{Code: "1110", Name: "Bank — current account", NameBn: "ব্যাংক — চলতি হিসাব", Type: TypeAsset, Subtype: "bank", Reconcilable: true, System: true},
	{Code: "1111", Name: "Bank — savings account", NameBn: "ব্যাংক — সঞ্চয়ী হিসাব", Type: TypeAsset, Subtype: "bank", Reconcilable: true},
	{Code: "1120", Name: "Accounts receivable", NameBn: "প্রাপ্য হিসাব (দেনাদার)", Type: TypeAsset, Subtype: "receivable", Reconcilable: true, System: true},
	{Code: "1130", Name: "Courier COD receivable", NameBn: "কুরিয়ার সিওডি প্রাপ্য", Type: TypeAsset, Subtype: "courier_receivable", Reconcilable: true},
	{Code: "1131", Name: "Courier COD receivable — Steadfast", NameBn: "কুরিয়ার সিওডি প্রাপ্য — স্টেডফাস্ট", Type: TypeAsset, Subtype: "courier_receivable", Reconcilable: true, System: true, Parent: "1130"},
	{Code: "1132", Name: "Courier COD receivable — Pathao", NameBn: "কুরিয়ার সিওডি প্রাপ্য — পাঠাও", Type: TypeAsset, Subtype: "courier_receivable", Reconcilable: true, Parent: "1130"},
	{Code: "1133", Name: "Courier COD receivable — RedX", NameBn: "কুরিয়ার সিওডি প্রাপ্য — রেডএক্স", Type: TypeAsset, Subtype: "courier_receivable", Reconcilable: true, Parent: "1130"},
	{Code: "1135", Name: "Courier payouts in transit", NameBn: "কুরিয়ার পেমেন্ট (ট্রানজিটে)", Type: TypeAsset, Subtype: "courier_clearing", Reconcilable: true, System: true},
	{Code: "1140", Name: "Inventory", NameBn: "মজুদ পণ্য", Type: TypeAsset, Subtype: "inventory", System: true},
	{Code: "1150", Name: "bKash merchant wallet", NameBn: "বিকাশ মার্চেন্ট ওয়ালেট", Type: TypeAsset, Subtype: "wallet", Reconcilable: true, System: true},
	{Code: "1151", Name: "Nagad merchant wallet", NameBn: "নগদ মার্চেন্ট ওয়ালেট", Type: TypeAsset, Subtype: "wallet", Reconcilable: true, System: true},
	{Code: "1155", Name: "Card & gateway clearing (SSLCommerz)", NameBn: "কার্ড ও গেটওয়ে ক্লিয়ারিং", Type: TypeAsset, Subtype: "gateway_clearing", Reconcilable: true, System: true},
	{Code: "1156", Name: "Card processor clearing (Stripe)", NameBn: "কার্ড প্রসেসর ক্লিয়ারিং (স্ট্রাইপ)", Type: TypeAsset, Subtype: "gateway_clearing", Reconcilable: true, System: true},
	{Code: "1157", Name: "Payments held in disputes", NameBn: "বিরোধে আটকে থাকা পেমেন্ট", Type: TypeAsset, Subtype: "dispute_hold", Reconcilable: true, System: true},
	{Code: "1160", Name: "Advances to suppliers", NameBn: "সরবরাহকারীকে অগ্রিম", Type: TypeAsset, Subtype: "prepayment"},
	{Code: "1170", Name: "VAT input (Mushak credit)", NameBn: "রেয়াতযোগ্য উপকরণ কর (ভ্যাট ইনপুট)", Type: TypeAsset, Subtype: "tax_input", System: true},
	{Code: "1180", Name: "Advance income tax (AIT)", NameBn: "অগ্রিম আয়কর", Type: TypeAsset, Subtype: "tax_prepaid"},
	{Code: "1190", Name: "Security deposits", NameBn: "জামানত", Type: TypeAsset, Subtype: "deposit"},
	{Code: "1210", Name: "Furniture & fixtures", NameBn: "আসবাবপত্র", Type: TypeAsset, Subtype: "fixed_asset"},
	{Code: "1220", Name: "Office equipment & computers", NameBn: "অফিস সরঞ্জাম ও কম্পিউটার", Type: TypeAsset, Subtype: "fixed_asset"},
	{Code: "1290", Name: "Accumulated depreciation", NameBn: "পুঞ্জীভূত অবচয়", Type: TypeAsset, Subtype: "accumulated_depreciation"},
	// ── liabilities ──
	{Code: "2110", Name: "Accounts payable", NameBn: "প্রদেয় হিসাব (পাওনাদার)", Type: TypeLiability, Subtype: "payable", Reconcilable: true, System: true},
	{Code: "2120", Name: "Goods received not invoiced", NameBn: "প্রাপ্ত পণ্য — বিল অপ্রাপ্ত", Type: TypeLiability, Subtype: "grni", System: true},
	{Code: "2130", Name: "Courier payable", NameBn: "কুরিয়ার প্রদেয়", Type: TypeLiability, Subtype: "courier_payable", System: true},
	{Code: "2210", Name: "VAT output payable (Mushak)", NameBn: "প্রদেয় ভ্যাট (আউটপুট)", Type: TypeLiability, Subtype: "tax_output", System: true},
	{Code: "2230", Name: "VAT & tax deducted at source payable", NameBn: "উৎসে কর্তিত ভ্যাট ও কর", Type: TypeLiability, Subtype: "tax_withholding"},
	{Code: "2310", Name: "Customer advances", NameBn: "গ্রাহকের অগ্রিম", Type: TypeLiability, Subtype: "customer_advances", System: true},
	{Code: "2320", Name: "Customer refunds payable", NameBn: "গ্রাহক ফেরত প্রদেয়", Type: TypeLiability, Subtype: "refund_payable"},
	{Code: "2410", Name: "Salaries payable", NameBn: "প্রদেয় বেতন", Type: TypeLiability, Subtype: "accrued"},
	{Code: "2420", Name: "Accrued expenses", NameBn: "বকেয়া খরচ", Type: TypeLiability, Subtype: "accrued"},
	{Code: "2510", Name: "Short-term loans", NameBn: "স্বল্পমেয়াদি ঋণ", Type: TypeLiability, Subtype: "loan"},
	// ── equity ──
	{Code: "3100", Name: "Owner's capital", NameBn: "মালিকের মূলধন", Type: TypeEquity, Subtype: "equity"},
	{Code: "3200", Name: "Owner's drawings", NameBn: "মালিকের উত্তোলন", Type: TypeEquity, Subtype: "drawings"},
	{Code: "3300", Name: "Retained earnings", NameBn: "সংরক্ষিত আয়", Type: TypeEquity, Subtype: "retained_earnings", System: true},
	{Code: "3900", Name: "Opening balance equity", NameBn: "প্রারম্ভিক জের মূলধন", Type: TypeEquity, Subtype: "opening_balance", System: true},
	// ── income ──
	{Code: "4100", Name: "Sales revenue", NameBn: "বিক্রয় আয়", Type: TypeIncome, Subtype: "revenue", System: true},
	{Code: "4120", Name: "Sales discounts", NameBn: "বিক্রয় ছাড়", Type: TypeIncome, Subtype: "discount"},
	{Code: "4150", Name: "Delivery charge income", NameBn: "ডেলিভারি চার্জ আয়", Type: TypeIncome, Subtype: "delivery_income", System: true},
	{Code: "4900", Name: "Forfeited customer advances", NameBn: "বাজেয়াপ্ত গ্রাহক অগ্রিম", Type: TypeIncome, Subtype: "other_income", System: true},
	{Code: "4910", Name: "Other income", NameBn: "অন্যান্য আয়", Type: TypeIncome, Subtype: "other_income"},
	{Code: "4930", Name: "Foreign exchange gain", NameBn: "বৈদেশিক মুদ্রা লাভ", Type: TypeIncome, Subtype: "fx_gain", System: true},
	// ── expenses ──
	{Code: "5100", Name: "Cost of goods sold", NameBn: "বিক্রিত পণ্যের ব্যয়", Type: TypeExpense, Subtype: "cogs", System: true},
	{Code: "6110", Name: "Courier delivery expense", NameBn: "কুরিয়ার ডেলিভারি খরচ", Type: TypeExpense, Subtype: "delivery_expense", System: true},
	{Code: "6115", Name: "COD collection charge", NameBn: "সিওডি সংগ্রহ চার্জ", Type: TypeExpense, Subtype: "cod_charge", System: true},
	{Code: "6120", Name: "Refusal & return (RTO) losses", NameBn: "প্রত্যাখ্যান ও ফেরত (আরটিও) ক্ষতি", Type: TypeExpense, Subtype: "rto_loss", System: true},
	{Code: "6130", Name: "Inventory write-off & adjustments", NameBn: "মজুদ অবলোপন ও সমন্বয়", Type: TypeExpense, Subtype: "inventory_writeoff", System: true},
	{Code: "6210", Name: "Advertising — Meta (Facebook/Instagram)", NameBn: "বিজ্ঞাপন — মেটা (ফেসবুক/ইনস্টাগ্রাম)", Type: TypeExpense, Subtype: "advertising"},
	{Code: "6220", Name: "Advertising — other & influencers", NameBn: "বিজ্ঞাপন — অন্যান্য ও ইনফ্লুয়েন্সার", Type: TypeExpense, Subtype: "advertising"},
	{Code: "6310", Name: "Payment gateway fees (bKash/Nagad/SSLCommerz)", NameBn: "পেমেন্ট গেটওয়ে চার্জ", Type: TypeExpense, Subtype: "gateway_fees"},
	{Code: "6320", Name: "Bank charges", NameBn: "ব্যাংক চার্জ", Type: TypeExpense, Subtype: "bank_charges"},
	{Code: "6410", Name: "Salaries & wages", NameBn: "বেতন ও মজুরি", Type: TypeExpense, Subtype: "payroll"},
	{Code: "6420", Name: "Office & warehouse rent", NameBn: "অফিস ও গুদাম ভাড়া", Type: TypeExpense, Subtype: "rent"},
	{Code: "6430", Name: "Utilities & internet", NameBn: "ইউটিলিটি ও ইন্টারনেট", Type: TypeExpense, Subtype: "utilities"},
	{Code: "6440", Name: "Packaging materials", NameBn: "প্যাকেজিং সামগ্রী", Type: TypeExpense, Subtype: "packaging"},
	{Code: "6450", Name: "Software subscriptions", NameBn: "সফটওয়্যার সাবস্ক্রিপশন", Type: TypeExpense, Subtype: "software"},
	{Code: "6510", Name: "Depreciation", NameBn: "অবচয়", Type: TypeExpense, Subtype: "depreciation"},
	{Code: "6900", Name: "Miscellaneous expense", NameBn: "বিবিধ খরচ", Type: TypeExpense, Subtype: "other_expense"},
	{Code: "6950", Name: "Foreign exchange loss", NameBn: "বৈদেশিক মুদ্রা ক্ষতি", Type: TypeExpense, Subtype: "fx_loss", System: true},
	{Code: "6990", Name: "Rounding & settlement differences", NameBn: "রাউন্ডিং ও নিষ্পত্তি পার্থক্য", Type: TypeExpense, Subtype: "rounding", System: true},
}

type taxTpl struct {
	Code, Name, NameBn, Scope, Account, Mushak string
	RateBps                                    int
}

// BD VAT (VAT & SD Act 2012): standard 15 %, reduced 5 %, zero-rated (export) and exempt supplies. Mushak codes
// name the Mushak-9.1 return note the base is reported under (illustrative mapping; confirm with the
// merchant's VAT consultant).
var bdTaxes = []taxTpl{
	{Code: "VAT15", Name: "VAT 15%", NameBn: "ভ্যাট ১৫%", Scope: "sales", RateBps: 1500, Account: "2210", Mushak: "9.1-note-4"},
	{Code: "VAT5", Name: "VAT 5% (reduced)", NameBn: "ভ্যাট ৫% (হ্রাসকৃত)", Scope: "sales", RateBps: 500, Account: "2210", Mushak: "9.1-note-7"},
	{Code: "VAT0", Name: "Zero-rated (export) 0%", NameBn: "শূন্য হার (রপ্তানি)", Scope: "sales", RateBps: 0, Mushak: "9.1-note-1"},
	{Code: "VATEX", Name: "VAT exempt", NameBn: "ভ্যাট অব্যাহতিপ্রাপ্ত", Scope: "sales", RateBps: 0, Mushak: "9.1-note-3"},
	{Code: "VAT15P", Name: "Input VAT 15%", NameBn: "উপকরণ ভ্যাট ১৫%", Scope: "purchase", RateBps: 1500, Account: "1170", Mushak: "9.1-note-14"},
	{Code: "VAT5P", Name: "Input VAT 5%", NameBn: "উপকরণ ভ্যাট ৫%", Scope: "purchase", RateBps: 500, Account: "1170", Mushak: "9.1-note-17"},
	{Code: "VATEXP", Name: "Exempt purchase", NameBn: "অব্যাহতিপ্রাপ্ত ক্রয়", Scope: "purchase", RateBps: 0, Mushak: "9.1-note-12"},
}

type journalTpl struct {
	Code, Name, Type, Account string
}

var bdJournals = []journalTpl{
	{Code: "SAL", Name: "Sales", Type: JournalSale},
	{Code: "PUR", Name: "Purchases", Type: JournalPurchase},
	{Code: "BNK", Name: "Bank", Type: JournalBank, Account: "1110"},
	{Code: "CSH", Name: "Cash", Type: JournalCash, Account: "1101"},
	{Code: "WAL", Name: "Mobile wallets (bKash / Nagad)", Type: JournalWallet, Account: "1150"},
	{Code: "COD", Name: "Courier COD collections", Type: JournalCOD, Account: "1131"},
	{Code: "MISC", Name: "Miscellaneous operations", Type: JournalGeneral},
}

// methodJournal maps a payment method to its journal code.
func methodJournal(method string) string {
	switch method {
	case MethodCash:
		return "CSH"
	case MethodBkash, MethodNagad:
		return "WAL"
	case MethodCODCourier:
		return "COD"
	default:
		return "BNK"
	}
}
