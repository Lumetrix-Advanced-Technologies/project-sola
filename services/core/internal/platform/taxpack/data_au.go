package taxpack

// Australia GST, seeded from kb/legal/tax-regimes.proposed.json (research of 2026-12-02, not adviser-reviewed).
// ATO and AustLII pages returned HTTP 403 to the research tool: ATO facts come from page extracts (U7).

const (
	srcATOInvoice  = "https://www.ato.gov.au/businesses-and-organisations/gst-excise-and-indirect-taxes/gst/tax-invoices"
	srcATORegister = "https://www.ato.gov.au/businesses-and-organisations/gst-excise-and-indirect-taxes/gst/registering-for-gst"
	srcGSTR20251   = "https://www.ato.gov.au/law/view/document?DocID=GST%2FGSTR20251%2FNAT%2FATO%2F00001&PiT=99991231235958"
	srcATODiv84    = "https://www.ato.gov.au/businesses-and-organisations/international-tax-for-business/gst-for-non-resident-businesses/gst-cross-border-transactions-between-businesses"
	srcACCCPrice   = "https://www.accc.gov.au/business/pricing/price-displays"
)

func regimeAU() Regime {
	return Regime{
		Code: RegimeAUGST, Country: "AU", Status: StatusProposed, Version: Version,
		TaxName: "GST", TaxNameLocal: "Goods and Services Tax",
		Authority: "Australian Taxation Office (ATO)",
		Law:       "A New Tax System (Goods and Services Tax) Act 1999 (Cth); ATO rulings incl. GSTR 2025/1",
		Currency:  "AUD", FiscalYearStartMonth: 7,
		Registration: Registration{
			IDLabel: "ABN", IDLabelLocal: "Australian Business Number",
			IDFormat:       "11 digits (spaces allowed, e.g. 51 824 753 556); GST registration is separate from holding an ABN",
			ThresholdMinor: 7500000, ThresholdLabel: "A$75,000 GST turnover (A$150,000 non-profits); register within 21 days",
			Statuses: []RegStatus{
				{Code: AUNotRegistered, Meaning: "not registered for GST: no GST on sales, cannot issue tax invoices, no GST credits"},
				{Code: AURegisteredGST, Meaning: "registered for GST: GST on taxable sales, tax invoices, GST credits, BAS",
					ChargesTax: true, TaxInvoice: true, DefaultSalesCode: "GST10", DefaultPurchaseCode: "GST10P"},
			},
			Provenance: Provenance{SourceURL: srcATORegister, VerifiedAt: researched, Confidence: ConfidenceMedium,
				Note: "From ATO page extracts (fetch blocked); non-profit threshold not re-verified."},
		},
		PricesInclusive: true,
		PricesInclusiveNote: Provenance{SourceURL: srcACCCPrice, VerifiedAt: researched, Confidence: ConfidenceMedium,
			SourceRef: "Australian Consumer Law s.48 single price rule",
			Note:      "Consumer prices must be a single price including GST; prices shown only to businesses need not include GST."},
		Rounding: Rounding{Mode: RoundHalfUp, Level: LevelPerDocument, Provenance: Provenance{SourceURL: srcATOInvoice,
			VerifiedAt: researched, Confidence: ConfidenceMedium,
			Note: "ATO: round GST to the nearest cent, 0.5 cent up. Several taxable sales: total invoice rule (sum unrounded GST, round once) or taxable supply rule (round each sale)."}},
		Rates: []Rate{
			{Code: "GST10", Name: "GST 10%", NameLocal: "GST 10%", RateBps: 1000, Scope: ScopeSales, Treatment: TreatmentTaxable,
				AccountCode: "2210", ReturnLabels: []string{"G1", "1A"}, Seed: true,
				AppliesTo:  []string{"taxable supplies connected with Australia"},
				Provenance: Provenance{SourceURL: srcATOInvoice, VerifiedAt: researched, Confidence: ConfidenceHigh}},
			{Code: "GST_FREE", Name: "GST-free", NameLocal: "GST-free", RateBps: 0, Scope: ScopeSales, Treatment: TreatmentGSTFree,
				ReturnLabels: []string{"G1", "G3"}, Seed: true,
				AppliesTo:  []string{"GST-free domestic supplies (most basic food, some health and education)"},
				Provenance: Provenance{Confidence: ConfidenceMedium}},
			{Code: "GST_EXPORT", Name: "GST-free export", NameLocal: "GST-free export", RateBps: 0, Scope: ScopeSales,
				Treatment: TreatmentZeroRated, ReturnLabels: []string{"G1", "G2"}, Seed: true,
				AppliesTo:  []string{"exports of goods (s.38-185)", "services to a non-resident not in Australia (s.38-190 item 2, subject to (3) and (3A))"},
				Provenance: Provenance{SourceURL: srcGSTR20251, VerifiedAt: researched, Confidence: ConfidenceMedium}},
			{Code: "INPUT_TAXED", Name: "Input taxed", NameLocal: "Input taxed", RateBps: 0, Scope: ScopeSales,
				Treatment: TreatmentExempt, ReturnLabels: []string{"G1", "G4"}, Seed: true,
				AppliesTo:  []string{"financial supplies", "residential rent"},
				Provenance: Provenance{Confidence: ConfidenceMedium}},
			{Code: "GST10P", Name: "GST on purchases 10%", NameLocal: "GST on purchases 10%", RateBps: 1000, Scope: ScopePurchase,
				Treatment: TreatmentTaxable, AccountCode: "1170", ReturnLabels: []string{"G11", "1B"}, Seed: true,
				AppliesTo:  []string{"creditable acquisitions (non-capital); tax invoice needed above A$82.50 incl. GST"},
				Provenance: Provenance{SourceURL: srcATOInvoice, VerifiedAt: researched, Confidence: ConfidenceMedium}},
			{Code: "GST10_CAP", Name: "GST on capital purchases 10%", NameLocal: "GST on capital purchases 10%", RateBps: 1000,
				Scope: ScopePurchase, Treatment: TreatmentTaxable, AccountCode: "1170", ReturnLabels: []string{"G10", "1B"}, Seed: true,
				AppliesTo: []string{"capital acquisitions"}, Provenance: Provenance{Confidence: ConfidenceLow}},
			{Code: "GST_FREE_P", Name: "GST-free purchase", NameLocal: "GST-free purchase", RateBps: 0, Scope: ScopePurchase,
				Treatment: TreatmentGSTFree, ReturnLabels: []string{"G11"}, Seed: true,
				AppliesTo:  []string{"GST-free acquisitions", "purchases from suppliers not registered for GST"},
				Provenance: Provenance{Confidence: ConfidenceLow}},
			{Code: "INPUT_TAXED_P", Name: "Purchase for input-taxed sales", NameLocal: "Purchase for input-taxed sales", RateBps: 1000,
				Scope: ScopePurchase, Treatment: TreatmentNonCreditable, ReturnLabels: []string{"G11", "G13"}, Seed: false,
				AppliesTo: []string{"acquisitions used to make input-taxed supplies: GST paid, no credit"},
				Provenance: Provenance{Confidence: ConfidenceLow,
					Note: "Not seeded: books cannot yet expense non-creditable GST."}},
			{Code: "GST10_RC", Name: "GST reverse charge 10% (Division 84)", NameLocal: "GST reverse charge 10%", RateBps: 1000,
				Scope: ScopePurchase, Treatment: TreatmentReverseCharge, ReturnLabels: []string{"1A", "1B"}, Seed: false,
				AppliesTo: []string{"offshore services bought by a GST-registered business not wholly for a creditable purpose (s.84-5)"},
				Provenance: Provenance{SourceURL: srcATODiv84, VerifiedAt: researched, Confidence: ConfidenceMedium,
					Note: "Engine support only (not in the research seed list); not seeded into books."}},
		},
		Invoice: InvoiceRules{
			TaxInvoiceTitle: "Tax invoice", TaxInvoiceTitleLocal: "Tax invoice", PlainTitle: "Invoice",
			BuyerDetailsThresholdMinor: 100000, BuyerDetailsInclusive: true, // "A$1,000 or more"
			RequiredFields: []string{"the words 'Tax invoice'", "seller identity", "seller ABN", "date of issue",
				"description of each item incl. quantity and price", "GST amount (or a statement that the total includes GST)",
				"extent to which each sale is taxable", "buyer identity or ABN (A$1,000 or more)"},
			Numbering: "no statutory format; unique sequential number so adjustment notes can reference it",
			Provenance: Provenance{SourceURL: srcATOInvoice, VerifiedAt: researched, Confidence: ConfidenceMedium,
				Note: "ATO page seen through search extracts (HTTP 403 to the fetcher)."},
		},
		TaxAccountNames: map[string]string{"2210": "GST collected", "1170": "GST paid"},
		Notes: []string{
			"A business that is not registered for GST must not charge GST or issue tax invoices.",
			"Returns: Business Activity Statement (BAS), monthly/quarterly/annual; BAS labels are illustrative (low confidence).",
		},
		Provenance: Provenance{SourceURL: srcATOInvoice, VerifiedAt: researched, Confidence: ConfidenceMedium, Note: verifyNoteA},
	}
}

// unconfigured is the explicit regime of a country without a configured one (kb/legal/tax-per-market.md §5.1).
func unconfigured(country string) Regime {
	name := country
	if name == "" {
		name = "this country"
	}
	return Regime{
		Code: RegimeUnconfigured, Country: country, Status: StatusUnconfigured, Version: Version,
		Registration: Registration{IDLabel: "Tax ID", Statuses: []RegStatus{}},
		Rounding:     Rounding{Mode: RoundHalfUp, Level: LevelPerLine, Provenance: Provenance{Confidence: ConfidenceMedium}},
		Rates:        []Rate{},
		Invoice: InvoiceRules{PlainTitle: "Invoice",
			Footer: "No tax has been calculated on this document. Tax rules for {country} are not configured in Owletly."},
		Warnings: []string{"Tax is not configured for " + name + ". Owletly is not calculating VAT, GST or sales tax on your sales or " +
			"invoices. Check your obligations with a local tax adviser."},
		Provenance: Provenance{Confidence: ConfidenceMedium,
			Note: "Product-safety default, not a legal conclusion that no tax is due. Never falls back to BD or AU."},
	}
}

// builtinRegimes lists the configured regimes (one per country).
func builtinRegimes() []Regime { return []Regime{regimeBD(), regimeAU()} }
