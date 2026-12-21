package books

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/settings"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// Setting enum values.
const (
	RecognizeOnDispatch = "on_dispatch" // D-050 default
	RecognizeOnDelivery = "on_delivery"

	COGSAuto      = "auto"       // first of stock.move.completed / order unit costs wins (same idempotency key)
	COGSStockMove = "stock_move" // only valued stock moves
	COGSOrder     = "order"      // only unit_cost_minor on order lines

	ReceiptGRNIDraftBill = "grni_draft_bill" // Dr Inventory / Cr GRNI at receipt + draft vendor bill
	ReceiptPostBill      = "post_bill"       // vendor bill posted at receipt (Dr Inventory / Cr AP)

	AdvanceRefund = "refund" // keep the liability until shield.advance_fee.refunded
	AdvanceRetain = "retain" // forfeit to other income (4900)

	ReturnFeeCourierReceivable = "courier_receivable" // netted from the next payout (overview §6.3 #5b)
	ReturnFeeCourierPayable    = "courier_payable"

	LateNextOpenDate = "next_open_date" // automated postings dated in a locked period move to the first open day
	LateReject       = "reject"

	CODOnDelivery = "on_delivery" // overview §6.3: AR at invoice, Dr courier receivable / Cr AR when delivered
	CODOnInvoice  = "on_invoice"  // the COD due moves to the courier receivable as soon as the invoice is issued
)

// AccountCodes are the accounts automation posts to (settings.accounts).
type AccountCodes struct {
	Receivable        string `json:"receivable"`
	Payable           string `json:"payable"`
	Revenue           string `json:"revenue"`
	DeliveryIncome    string `json:"delivery_income"`
	CustomerAdvances  string `json:"customer_advances"`
	Inventory         string `json:"inventory"`
	COGS              string `json:"cogs"`
	GRNI              string `json:"grni"`
	RTOLoss           string `json:"rto_loss"`
	DeliveryExpense   string `json:"delivery_expense"`
	CODCharge         string `json:"cod_charge"`
	ForfeitedAdvances string `json:"forfeited_advances"`
	InventoryWriteoff string `json:"inventory_writeoff"`
	CourierPayable    string `json:"courier_payable"`
	VATOutput         string `json:"vat_output"`
	VATInput          string `json:"vat_input"`
	RetainedEarnings  string `json:"retained_earnings"`
	OpeningEquity     string `json:"opening_equity"`
	Rounding          string `json:"rounding"`
	FXGain            string `json:"fx_gain"`       // realised exchange gain on foreign-currency settlements
	FXLoss            string `json:"fx_loss"`       // realised exchange loss
	GatewayFees       string `json:"gateway_fees"`  // payment processor fees reported by payouts (ADR-0021)
	DisputesHeld      string `json:"disputes_held"` // money a processor holds while a chargeback is open (ADR-0021)
}

// gatewayFees / disputesHeld return the payments accounts (BD pack defaults when a stored accounts override predates
// them).
func (a AccountCodes) gatewayFees() string  { return orDefault(a.GatewayFees, "6310") }
func (a AccountCodes) disputesHeld() string { return orDefault(a.DisputesHeld, "1157") }

// fxAccounts returns the realised FX gain/loss accounts (BD pack defaults when a stored accounts override predates them).
func (a AccountCodes) fxAccounts() (gain, loss string) {
	return orDefault(a.FXGain, "4930"), orDefault(a.FXLoss, "6950")
}

// Settings is the decoded books settings (defaults ⊕ global ⊕ tenant).
type Settings struct {
	BaseCurrency              string            `json:"base_currency"`
	CountryPack               string            `json:"country_pack"`
	FiscalYearStartMonth      int               `json:"fiscal_year_start_month"`
	DefaultSalesTaxBps        int               `json:"default_sales_tax_bps"`
	DefaultPurchaseTaxBps     int               `json:"default_purchase_tax_bps"`
	DeliveryTaxBps            int               `json:"delivery_tax_bps"`
	VATInclusivePrices        bool              `json:"vat_inclusive_prices"`
	TaxRounding               string            `json:"tax_rounding"`
	RevenueRecognition        string            `json:"revenue_recognition"`
	AutoInvoiceOnDelivery     bool              `json:"auto_invoice_on_delivery"`
	LockDate                  string            `json:"lock_date"`
	LatePostingPolicy         string            `json:"late_posting_policy"`
	InvoicePrefix             string            `json:"invoice_prefix"`
	CreditNotePrefix          string            `json:"credit_note_prefix"`
	BillPrefix                string            `json:"bill_prefix"`
	BillRefundPrefix          string            `json:"bill_refund_prefix"`
	SequencePadding           int               `json:"sequence_padding"`
	InvoiceDueDays            int               `json:"invoice_due_days"`
	BillDueDays               int               `json:"bill_due_days"`
	CODReceivableAccountCode  string            `json:"cod_receivable_account_code"`
	CourierReceivableAccounts map[string]string `json:"courier_receivable_accounts"`
	PaymentMethodAccounts     map[string]string `json:"payment_method_accounts"`
	PaymentProviderAccounts   map[string]string `json:"payment_provider_accounts"`
	// CaptureFeeProviders are payments providers whose capture reports the provider's own final fee for that payment
	// and pay out net with no payout report (SSLCommerz: amount − store_amount from its Order Validation API): books
	// posts the fee at capture (Dr gateway fees / Cr the provider's clearing), so the clearing account holds what the
	// provider owes the merchant and matches the net bank deposit. Other providers' fees are booked from payouts.
	// Added 2026-12-03 (Bangladesh card contingency).
	CaptureFeeProviders          []string     `json:"capture_fee_providers"`
	CourierSettlementAccountCode string       `json:"courier_settlement_account_code"`
	Accounts                     AccountCodes `json:"accounts"`
	COGSSource                   string       `json:"cogs_source"`
	PurchaseReceiptMode          string       `json:"purchase_receipt_mode"`
	AdvanceOnRefusal             string       `json:"advance_on_refusal"`
	AdvanceOnCancel              string       `json:"advance_on_cancel"`
	ReturnFeeCredit              string       `json:"return_fee_credit"`
	CODReceivableTiming          string       `json:"cod_receivable_timing"`
	BankMatchWindowDays          int          `json:"bank_match_window_days"`
	BankMatchToleranceMinor      int64        `json:"bank_match_tolerance_minor"`
	BankAutoMatchMinScore        int          `json:"bank_auto_match_min_score"`
	ReportCacheTTLSeconds        int          `json:"report_cache_ttl_seconds"`
	AutoProvisionChart           bool         `json:"auto_provision_chart"`
	IntegrityCheckHour           int          `json:"integrity_check_hour"`

	// baseCurrencySet: BaseCurrency comes from the identity company event (provisioning keeps it).
	baseCurrencySet bool
}

// courierAccount returns the courier receivable account for a courier (falls back to the COD receivable).
func (s Settings) courierAccount(courier string) string {
	if c, ok := s.CourierReceivableAccounts[strings.ToLower(strings.TrimSpace(courier))]; ok && c != "" {
		return c
	}
	return s.CODReceivableAccountCode
}

// methodAccount returns the money account of a payment method.
func (s Settings) methodAccount(method string) string {
	if c, ok := s.PaymentMethodAccounts[method]; ok && c != "" {
		return c
	}
	switch method {
	case MethodCash:
		return "1101"
	case MethodBkash:
		return "1150"
	case MethodNagad:
		return "1151"
	case MethodCODCourier:
		return s.CODReceivableAccountCode
	case MethodCard:
		return "1155"
	case MethodPlatform:
		return PlatformClearingCode // connect passes the connection's own clearing account
	}
	return "1110"
}

// prefix returns the number series of an invoice kind.
func (s Settings) prefix(kind string) string {
	switch kind {
	case KindOutRefund:
		return s.CreditNotePrefix
	case KindInInvoice:
		return s.BillPrefix
	case KindInRefund:
		return s.BillRefundPrefix
	}
	return s.InvoicePrefix
}

func (s *service) settings(ctx context.Context, tid uuid.UUID) (Settings, error) {
	var st Settings
	if err := s.d.Settings.Decode(ctx, tid, ModuleID, &st); err != nil {
		return st, err
	}
	return st, nil
}

var (
	codePattern   = "^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$"
	prefixPattern = "^[A-Z][A-Z0-9]{0,9}$"
)

func strProp(desc, pattern string) map[string]any {
	m := map[string]any{"type": "string", "description": desc}
	if pattern != "" {
		m["pattern"] = pattern
	}
	return m
}

func enumProp(desc string, vals ...any) map[string]any {
	return map[string]any{"type": "string", "enum": vals, "description": desc}
}

func intProp(desc string, min, max int) map[string]any {
	return map[string]any{"type": "integer", "minimum": min, "maximum": max, "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func accountsSchema() map[string]any {
	props := map[string]any{}
	for _, k := range []string{"receivable", "payable", "revenue", "delivery_income", "customer_advances", "inventory", "cogs",
		"grni", "rto_loss", "delivery_expense", "cod_charge", "forfeited_advances", "inventory_writeoff", "courier_payable",
		"vat_output", "vat_input", "retained_earnings", "opening_equity", "rounding", "fx_gain", "fx_loss", "gateway_fees", "disputes_held"} {
		props[k] = strProp("account code", codePattern)
	}
	return map[string]any{"type": "object", "additionalProperties": false, "properties": props,
		"description": "Account codes automation posts to (must exist in the chart of accounts)."}
}

func codeMapSchema(desc string) map[string]any {
	return map[string]any{"type": "object", "description": desc,
		"propertyNames":        map[string]any{"pattern": "^[a-z][a-z0-9_]{0,30}$"},
		"additionalProperties": strProp("account code", codePattern)}
}

// The date of a statutory rate change (tax_rate_overrides, BUG-0555) is a settings check on each taxable code, not
// JSON Schema: settings validate the whole merged document on every write, so a schema rule let one undated override
// stored before the rule refuse every books settings write; a check runs only on the codes a write sets or changes
// (BUG-1022).
func init() { settings.RegisterCheck(taxpack.CheckRateDated, taxpack.RateDated) }

// settingsSchema is the manifest JSON Schema (draft 2020-12); settingsDefaults must satisfy it.
var settingsSchema = map[string]any{
	"type": "object", "additionalProperties": false,
	"properties": map[string]any{
		"base_currency":               strProp("Base (company) currency used when the books company is provisioned. Fixed once entries exist.", "^[A-Z]{3}$"),
		"country_pack":                enumProp("Chart-of-accounts and tax template (ADR-0019).", "BD"),
		"fiscal_year_start_month":     intProp("First month of the fiscal year at provisioning (BD: 7 = July).", 1, 12),
		"default_sales_tax_bps":       intProp("Default VAT on sales lines without a tax (basis points; 1500 = 15%).", 0, 10000),
		"default_purchase_tax_bps":    intProp("Default input VAT on purchase lines without a tax.", 0, 10000),
		"delivery_tax_bps":            intProp("VAT extracted from delivery charges on order invoices (0 = delivery income without VAT).", 0, 10000),
		"vat_inclusive_prices":        boolProp("Manual invoices are priced VAT-inclusive by default; order invoices whose lines carry no tax get VAT extracted at the default rate."),
		"tax_rounding":                enumProp("per_line: round tax on each line; global: round once per tax on the invoice and spread by largest remainder.", RoundPerLine, RoundGlobal),
		"revenue_recognition":         enumProp("When order invoices are issued (D-050).", RecognizeOnDispatch, RecognizeOnDelivery),
		"auto_invoice_on_delivery":    boolProp("If an order is delivered and no invoice exists yet (e.g. books enabled late), issue it at delivery."),
		"lock_date":                   strProp("Soft lock: nothing may be posted on or before this date (YYYY-MM-DD, empty = none). The hard lock is books.lock_period.", "^(\\d{4}-\\d{2}-\\d{2})?$"),
		"late_posting_policy":         enumProp("Automated postings dated in a locked period: move to the first open day, or reject.", LateNextOpenDate, LateReject),
		"invoice_prefix":              strProp("Customer invoice number series (INV/2026/000045).", prefixPattern),
		"credit_note_prefix":          strProp("Customer credit note series.", prefixPattern),
		"bill_prefix":                 strProp("Vendor bill series.", prefixPattern),
		"bill_refund_prefix":          strProp("Vendor refund series.", prefixPattern),
		"sequence_padding":            intProp("Digits of document numbers.", 4, 10),
		"invoice_due_days":            intProp("Default payment term of customer invoices (days).", 0, 365),
		"bill_due_days":               intProp("Default payment term of vendor bills (days).", 0, 365),
		"cod_receivable_account_code": strProp("Courier COD receivable used when the courier has no own account.", codePattern),
		"courier_receivable_accounts": codeMapSchema("Courier → COD receivable account (steadfast, pathao, redx …)."),
		"payment_method_accounts":     codeMapSchema("Payment method → money/clearing account (cash, bank, bkash, nagad, cod_courier, card)."),
		"payment_provider_accounts":   codeMapSchema("Online payment provider → clearing account its captures, refunds and payouts post to (bkash → bKash merchant wallet, stripe → card processor clearing, sslcommerz → card & gateway clearing; ADR-0021)."),
		"capture_fee_providers": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 10,
			"items": map[string]any{"type": "string", "pattern": "^[a-z][a-z0-9_]{0,30}$",
				"not": map[string]any{"enum": anySlice(payoutFeeProviders)}},
			"description": "Online payment providers whose own per-payment fee is posted at capture (Dr gateway fees / Cr clearing) because they pay out net without a payout report (sslcommerz). Other providers' fees are posted from their payouts or the bank; a provider whose payouts carry their fees (stripe) is refused here, because its fee would be booked twice."},
		"courier_settlement_account_code": strProp("Account debited with the net courier payout per parcel (clearing until the bank deposit is reconciled).", codePattern),
		"accounts":                        accountsSchema(),
		"cogs_source":                     enumProp("Where COGS comes from: auto (first of stock move / order line cost), stock_move, order.", COGSAuto, COGSStockMove, COGSOrder),
		"purchase_receipt_mode":           enumProp("Goods receipts: inventory against GRNI plus a draft vendor bill, or post the bill at receipt.", ReceiptGRNIDraftBill, ReceiptPostBill),
		"advance_on_refusal":              enumProp("Paid advance fee when the customer refuses: keep as liability until refunded, or retain as income (D-051).", AdvanceRefund, AdvanceRetain),
		"advance_on_cancel":               enumProp("Paid advance fee when an order is cancelled before dispatch.", AdvanceRefund, AdvanceRetain),
		"return_fee_credit":               enumProp("Courier return fees: net from the courier receivable, or owe as courier payable.", ReturnFeeCourierReceivable, ReturnFeeCourierPayable),
		"cod_receivable_timing":           enumProp("When the COD amount moves from accounts receivable to the courier COD receivable: on delivery (overview §6.3) or as soon as the invoice is issued.", CODOnDelivery, CODOnInvoice),
		"bank_match_window_days":          intProp("Bank reconciliation: ± days between statement and ledger dates.", 0, 90),
		"bank_match_tolerance_minor":      map[string]any{"type": "integer", "minimum": 0, "maximum": 100000, "description": "Bank reconciliation: accepted amount difference (minor units)."},
		"bank_auto_match_min_score":       intProp("Auto-match reconciles suggestions scoring at least this (0–100).", 50, 100),
		"report_cache_ttl_seconds":        intProp("Report cache lifetime (0 disables caching).", 0, 3600),
		"auto_provision_chart":            boolProp("Create the books company, chart of accounts, taxes and journals on first use."),
		"integrity_check_hour":            intProp("Asia/Dhaka hour of the nightly ledger integrity check.", 0, 23),
		taxpack.SettingKey:                taxpack.OverridesSchema(),
		// P2-11 (taxrate_switch.go): owners hear of a scheduled statutory rate change this many days before it applies
		"tax_rate_change_notice_days": map[string]any{"type": "integer", "minimum": 1, "maximum": 180, "x-global-only": true,
			"description": "Owners are told this many days before a scheduled statutory rate change (tax_rate_overrides with effective_from) moves their tax codes and products (founders: automatic, with advance notice)."},
	},
}

func settingsDefaults() map[string]any {
	return map[string]any{
		"base_currency": "BDT", "country_pack": "BD", "fiscal_year_start_month": 7,
		"default_sales_tax_bps": 1500, "default_purchase_tax_bps": 1500, "delivery_tax_bps": 0,
		"vat_inclusive_prices": false, "tax_rounding": RoundPerLine,
		"revenue_recognition": RecognizeOnDispatch, "auto_invoice_on_delivery": true,
		"lock_date": "", "late_posting_policy": LateNextOpenDate,
		"invoice_prefix": "INV", "credit_note_prefix": "RINV", "bill_prefix": "BILL", "bill_refund_prefix": "RBILL",
		"sequence_padding": 6, "invoice_due_days": 7, "bill_due_days": 30,
		"cod_receivable_account_code":     "1131",
		"courier_receivable_accounts":     map[string]any{"steadfast": "1131", "pathao": "1132", "redx": "1133"},
		"payment_method_accounts":         map[string]any{"cash": "1101", "bank": "1110", "bkash": "1150", "nagad": "1151", "cod_courier": "1131", "card": "1155"},
		"payment_provider_accounts":       map[string]any{"bkash": "1150", "stripe": "1156", "sslcommerz": "1155"},
		"capture_fee_providers":           []any{"sslcommerz"},
		"courier_settlement_account_code": "1135",
		"accounts": map[string]any{
			"receivable": "1120", "payable": "2110", "revenue": "4100", "delivery_income": "4150",
			"customer_advances": "2310", "inventory": "1140", "cogs": "5100", "grni": "2120", "rto_loss": "6120",
			"delivery_expense": "6110", "cod_charge": "6115", "forfeited_advances": "4900", "inventory_writeoff": "6130",
			"courier_payable": "2130", "vat_output": "2210", "vat_input": "1170", "retained_earnings": "3300",
			"opening_equity": "3900", "rounding": "6990", "fx_gain": "4930", "fx_loss": "6950",
			"gateway_fees": "6310", "disputes_held": "1157",
		},
		"cogs_source": COGSAuto, "purchase_receipt_mode": ReceiptGRNIDraftBill,
		"advance_on_refusal": AdvanceRefund, "advance_on_cancel": AdvanceRefund,
		"return_fee_credit": ReturnFeeCourierReceivable, "cod_receivable_timing": CODOnDelivery,
		"bank_match_window_days": 5, "bank_match_tolerance_minor": 0, "bank_auto_match_min_score": 80,
		"report_cache_ttl_seconds": 60, "auto_provision_chart": true, "integrity_check_hour": 2,
		taxpack.SettingKey:            map[string]any{},
		"tax_rate_change_notice_days": defaultNoticeDays,
	}
}
