package taxpack

// Bangladesh VAT, seeded from kb/legal/tax-regimes.proposed.json (research of 2026-12-02, not adviser-reviewed).
// Sources (accessed 2026-12-02): see kb/legal/tax-per-market.md §11.

const (
	srcBDAct    = "https://www.dpp.gov.bd/upload_file/gazettes/59282_45242.pdf"
	srcBDICAB   = "https://www.icab.org.bd/icabadmin/uploads/ckeditor/36051.%20b)%20%20CA%20PL-%20Tax%20Palnning%20&%20Compliance%20Manual%20(Indirect%20Tax-VAT%20Portion).pdf"
	researched  = "2026-12-02"
	verifyNote  = "Research, not tax advice: verify with a Bangladeshi VAT adviser before it drives live invoices or returns."
	verifyNoteA = "Research, not tax advice: verify with an Australian registered tax agent before it drives live invoices or returns."
)

func bdProv(ref, conf string) Provenance {
	return Provenance{SourceURL: srcBDAct, SourceRef: ref, VerifiedAt: researched, Confidence: conf}
}

func regimeBD() Regime {
	return Regime{
		Code: RegimeBDVAT, Country: "BD", Status: StatusProposed, Version: Version,
		TaxName: "VAT", TaxNameLocal: "মূল্য সংযোজন কর (মূসক)",
		Authority: "National Board of Revenue (NBR)",
		Law: "Value Added Tax and Supplementary Duty Act, 2012 (Act No. 47 of 2012), Authentic English Text gazetted " +
			"13 Nov 2025 (S.R.O. 440-Law/2025/326-Mushak), as amended by the Finance Act 2026 and the VAT and SD " +
			"(Amendment) Ordinance 2026; VAT and SD Rules 2016.",
		Currency: "BDT", FiscalYearStartMonth: 7,
		Registration: Registration{
			IDLabel: "BIN", IDLabelLocal: "ব্যবসায় সনাক্তকরণ সংখ্যা (বিআইএন)",
			IDFormat:       "digits, optionally hyphenated (9 to 13 digits); validated loosely, never rejected on format alone",
			ThresholdMinor: 500000000, ThresholdLabel: "Tk 50 lakh (registration); Tk 30 lakh (enlistment, 4 % turnover tax)",
			Statuses: []RegStatus{
				{Code: BDBelowEnlistment, Meaning: "turnover up to Tk 30 lakh: no VAT, no turnover tax; plain invoices"},
				{Code: BDEnlistedTurnoverTax, Meaning: "turnover above Tk 30 lakh up to Tk 50 lakh: 4 % turnover tax on turnover, no VAT on invoices, no input credit"},
				{Code: BDRegisteredVAT, Meaning: "VAT registered (BIN): VAT on invoices, Mushak-6.3 tax invoices, input credit",
					ChargesTax: true, TaxInvoice: true, DefaultSalesCode: "VAT15", DefaultPurchaseCode: "VAT15P"},
				{Code: BDRegisteredStartupExe, Meaning: "registered startup (SRO 147/2026): local sales VAT-exempt until 30 June 2035; customers must not deduct VDS",
					TaxInvoice: true, DefaultSalesCode: "VATEX", DefaultPurchaseCode: "VATEXP"},
			},
			Provenance: Provenance{SourceURL: srcBDAct, VerifiedAt: researched, Confidence: ConfidenceHigh,
				SourceRef: "VAT & SD Act 2012 s.2(48) enlistment, s.2(57) registration (Ordinance No. 01 of 2025, w.e.f. 9 Jan 2025), s.63 turnover tax 4 %"},
		},
		PricesInclusive: true,
		PricesInclusiveNote: Provenance{Confidence: ConfidenceLow,
			Note: "Consumer prices (f-commerce, checkout, MRP) are conventionally VAT-inclusive; no statutory display rule was located. B2B tax invoices show value excluding VAT, the rate and the VAT amount."},
		Rounding: Rounding{Mode: RoundHalfUp, Level: LevelPerLine, Provenance: Provenance{Confidence: ConfidenceLow,
			Note: "No statutory per-line VAT rounding rule was found. Proposal: VAT per line in poisha, half up (half away from zero for credits), matching books (D-035)."}},
		Rates: []Rate{
			{Code: "VAT15", Name: "VAT 15% (standard)", NameLocal: "ভ্যাট ১৫% (আদর্শ হার)", RateBps: 1500, Scope: ScopeSales,
				Treatment: TreatmentTaxable, AccountCode: "2210", ReturnLabels: []string{"9.1-note-4"}, Seed: true,
				AppliesTo:  []string{"standard-rated goods and services", "a registered person may elect 15% instead of a truncated rate (s.15(3) second proviso)"},
				Provenance: bdProv("VAT & SD Act 2012 s.15(3)", ConfidenceHigh)},
			{Code: "VAT7_5", Name: "VAT 7.5% (trading stage, goods)", NameLocal: "ভ্যাট ৭.৫% (ব্যবসায়ী পর্যায়)", RateBps: 750, Scope: ScopeSales,
				Treatment: TreatmentTaxable, AccountCode: "2210", ReturnLabels: []string{"9.1-note-7"}, Seed: true,
				AppliesTo:  []string{"local supply of goods at the trading stage (resale unchanged)", "online retail of goods (Finance Act 2026 general order, medium confidence)"},
				Provenance: bdProv("Third Schedule paragraph (3), substituted by Ordinance No. 01 of 2025; return note illustrative", ConfidenceHigh)},
			{Code: "VAT5", Name: "VAT 5% (truncated)", NameLocal: "ভ্যাট ৫% (হ্রাসকৃত)", RateBps: 500, Scope: ScopeSales,
				Treatment: TreatmentTaxable, AccountCode: "2210", ReturnLabels: []string{"9.1-note-7"}, Seed: true,
				AppliesTo:  []string{"ITES S099.10", "Internet agency S012.14", "online advertisement S007.20 (Finance Act 2026, medium confidence)"},
				Provenance: bdProv("Third Schedule Table-1 Part-B", ConfidenceHigh)},
			{Code: "VAT0", Name: "Zero-rated (export) 0%", NameLocal: "শূন্য হার (রপ্তানি)", RateBps: 0, Scope: ScopeSales,
				Treatment: TreatmentZeroRated, ReturnLabels: []string{"9.1-note-1"}, Seed: true,
				AppliesTo:  []string{"export of goods (s.23)", "export of services to a non-resident outside Bangladesh (s.24(5), (6))"},
				Provenance: bdProv("VAT & SD Act 2012 ss.21, 23, 24", ConfidenceHigh)},
			{Code: "VATEX", Name: "VAT exempt", NameLocal: "ভ্যাট অব্যাহতিপ্রাপ্ত", RateBps: 0, Scope: ScopeSales,
				Treatment: TreatmentExempt, ReturnLabels: []string{"9.1-note-3"}, Seed: true,
				AppliesTo:  []string{"First Schedule exempt goods and services (s.26)", "SRO exemptions (registered startups to 30 June 2035, medium confidence)"},
				Provenance: bdProv("VAT & SD Act 2012 s.26 and First Schedule", ConfidenceHigh)},
			{Code: "VAT15P", Name: "Input VAT 15%", NameLocal: "উপকরণ ভ্যাট ১৫%", RateBps: 1500, Scope: ScopePurchase,
				Treatment: TreatmentTaxable, AccountCode: "1170", ReturnLabels: []string{"9.1-note-14"}, Seed: true,
				AppliesTo:  []string{"purchases at 15% with a Mushak-6.3 naming both parties with their BINs (s.46(1)(f))"},
				Provenance: bdProv("VAT & SD Act 2012 s.46", ConfidenceHigh)},
			{Code: "VAT7_5P", Name: "Input VAT 7.5%", NameLocal: "উপকরণ ভ্যাট ৭.৫%", RateBps: 750, Scope: ScopePurchase,
				Treatment: TreatmentTaxable, AccountCode: "1170", ReturnLabels: []string{"9.1-note-17"}, Seed: true,
				AppliesTo: []string{"purchases from traders at the 7.5% trading-stage rate"},
				Provenance: Provenance{SourceURL: srcBDAct, Confidence: ConfidenceLow,
					SourceRef: "Third Schedule paragraph (3); whether the buyer may credit VAT charged at a truncated rate is not settled (U6)"}},
			{Code: "VAT5P", Name: "Input VAT 5%", NameLocal: "উপকরণ ভ্যাট ৫%", RateBps: 500, Scope: ScopePurchase,
				Treatment: TreatmentTaxable, AccountCode: "1170", ReturnLabels: []string{"9.1-note-17"}, Seed: true,
				AppliesTo: []string{"purchases charged at a 5% truncated rate"},
				Provenance: Provenance{SourceURL: srcBDAct, Confidence: ConfidenceLow,
					SourceRef: "whether the buyer may credit VAT charged at a truncated rate is not settled (U6)"}},
			{Code: "VATEXP", Name: "Exempt purchase", NameLocal: "অব্যাহতিপ্রাপ্ত ক্রয়", RateBps: 0, Scope: ScopePurchase,
				Treatment: TreatmentExempt, ReturnLabels: []string{"9.1-note-12"}, Seed: true,
				AppliesTo:  []string{"purchases of exempt goods or services", "purchases from unregistered or below-threshold suppliers"},
				Provenance: bdProv("VAT & SD Act 2012 s.26", ConfidenceHigh)},
		},
		Invoice: InvoiceRules{
			TaxInvoiceTitle: "Tax Invoice", TaxInvoiceTitleLocal: "কর চালানপত্র", PlainTitle: "Invoice",
			Form: "Mushak-6.3", CreditNoteForm: "Mushak-6.7",
			BuyerDetailsThresholdMinor: 2500000, BuyerDetailsInclusive: false, // "above Tk 25,000"
			RequiredFields: []string{"form reference Mushak-6.3", "invoice serial number (per fiscal year, July to June)",
				"date and time of issue", "supplier name", "supplier address", "supplier BIN",
				"buyer name, address and BIN (above Tk 25,000; always needed for the buyer's input credit)",
				"description", "quantity", "value excluding VAT (per line)", "VAT rate (per line)", "VAT amount (per line)",
				"total including VAT", "authorised signature or electronic issue"},
			Numbering: "serial per fiscal year (1 July to 30 June), unbroken; keep 5 years",
			Provenance: Provenance{SourceURL: srcBDICAB, VerifiedAt: researched, Confidence: ConfidenceMedium,
				SourceRef: "VAT & SD Act 2012 s.51; VAT & SD Rules 2016 Rule 40 as summarised by ICAB (primary text not obtained, U4)"},
		},
		TaxAccountNames: map[string]string{"2210": "VAT output payable (Mushak)", "1170": "VAT input (Mushak credit)"},
		Notes: []string{
			"Limited-company customers and businesses with turnover of Tk 10 crore or more withhold VAT at source (VDS, Mushak-6.6) on listed services; billing must accept net payment plus a certificate.",
			"Returns: Mushak-9.1, monthly, within 15 days of the period end (monthly restored 14 Oct 2026; medium confidence).",
		},
		Provenance: Provenance{SourceURL: srcBDAct, VerifiedAt: researched, Confidence: ConfidenceHigh, Note: verifyNote},
	}
}
