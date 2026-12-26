package books

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/module"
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
	Receivable        string `json:"receivable" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"1120" doc:"account code"`
	Payable           string `json:"payable" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"2110" doc:"account code"`
	Revenue           string `json:"revenue" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"4100" doc:"account code"`
	DeliveryIncome    string `json:"delivery_income" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"4150" doc:"account code"`
	CustomerAdvances  string `json:"customer_advances" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"2310" doc:"account code"`
	Inventory         string `json:"inventory" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"1140" doc:"account code"`
	COGS              string `json:"cogs" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"5100" doc:"account code"`
	GRNI              string `json:"grni" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"2120" doc:"account code"`
	RTOLoss           string `json:"rto_loss" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"6120" doc:"account code"`
	DeliveryExpense   string `json:"delivery_expense" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"6110" doc:"account code"`
	CODCharge         string `json:"cod_charge" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"6115" doc:"account code"`
	ForfeitedAdvances string `json:"forfeited_advances" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"4900" doc:"account code"`
	InventoryWriteoff string `json:"inventory_writeoff" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"6130" doc:"account code"`
	CourierPayable    string `json:"courier_payable" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"2130" doc:"account code"`
	VATOutput         string `json:"vat_output" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"2210" doc:"account code"`
	VATInput          string `json:"vat_input" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"1170" doc:"account code"`
	RetainedEarnings  string `json:"retained_earnings" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"3300" doc:"account code"`
	OpeningEquity     string `json:"opening_equity" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"3900" doc:"account code"`
	Rounding          string `json:"rounding" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"6990" doc:"account code"`
	FXGain            string `json:"fx_gain" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"4930" doc:"account code"`       // realised exchange gain on foreign-currency settlements
	FXLoss            string `json:"fx_loss" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"6950" doc:"account code"`       // realised exchange loss
	GatewayFees       string `json:"gateway_fees" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"6310" doc:"account code"`  // payment processor fees reported by payouts (ADR-0021)
	DisputesHeld      string `json:"disputes_held" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"1157" doc:"account code"` // money a processor holds while a chargeback is open (ADR-0021)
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
	BaseCurrency              string            `json:"base_currency" pattern:"^[A-Z]{3}$" default:"BDT" doc:"Base (company) currency used when the books company is provisioned. Fixed once entries exist."`
	CountryPack               string            `json:"country_pack" enum:"BD" default:"BD" doc:"Chart-of-accounts and tax template (ADR-0019)."`
	FiscalYearStartMonth      int               `json:"fiscal_year_start_month" min:"1" max:"12" default:"7" doc:"First month of the fiscal year at provisioning (BD: 7 = July)."`
	DefaultSalesTaxBps        int               `json:"default_sales_tax_bps" min:"0" max:"10000" default:"1500" doc:"Default VAT on sales lines without a tax (basis points; 1500 = 15%)."`
	DefaultPurchaseTaxBps     int               `json:"default_purchase_tax_bps" min:"0" max:"10000" default:"1500" doc:"Default input VAT on purchase lines without a tax."`
	DeliveryTaxBps            int               `json:"delivery_tax_bps" min:"0" max:"10000" default:"0" doc:"VAT extracted from delivery charges on order invoices (0 = delivery income without VAT)."`
	VATInclusivePrices        bool              `json:"vat_inclusive_prices" default:"false" doc:"Manual invoices are priced VAT-inclusive by default; order invoices whose lines carry no tax get VAT extracted at the default rate."`
	TaxRounding               string            `json:"tax_rounding" enum:"per_line,global" default:"per_line" doc:"per_line: round tax on each line; global: round once per tax on the invoice and spread by largest remainder."`
	RevenueRecognition        string            `json:"revenue_recognition" enum:"on_dispatch,on_delivery" default:"on_dispatch" doc:"When order invoices are issued (D-050)."`
	AutoInvoiceOnDelivery     bool              `json:"auto_invoice_on_delivery" default:"true" doc:"If an order is delivered and no invoice exists yet (e.g. books enabled late), issue it at delivery."`
	LockDate                  string            `json:"lock_date" pattern:"^(\\d{4}-\\d{2}-\\d{2})?$" default:"" doc:"Soft lock: nothing may be posted on or before this date (YYYY-MM-DD, empty = none). The hard lock is books.lock_period."`
	LatePostingPolicy         string            `json:"late_posting_policy" enum:"next_open_date,reject" default:"next_open_date" doc:"Automated postings dated in a locked period: move to the first open day, or reject."`
	InvoicePrefix             string            `json:"invoice_prefix" pattern:"^[A-Z][A-Z0-9]{0,9}$" default:"INV" doc:"Customer invoice number series (INV/2026/000045)."`
	CreditNotePrefix          string            `json:"credit_note_prefix" pattern:"^[A-Z][A-Z0-9]{0,9}$" default:"RINV" doc:"Customer credit note series."`
	BillPrefix                string            `json:"bill_prefix" pattern:"^[A-Z][A-Z0-9]{0,9}$" default:"BILL" doc:"Vendor bill series."`
	BillRefundPrefix          string            `json:"bill_refund_prefix" pattern:"^[A-Z][A-Z0-9]{0,9}$" default:"RBILL" doc:"Vendor refund series."`
	SequencePadding           int               `json:"sequence_padding" min:"4" max:"10" default:"6" doc:"Digits of document numbers."`
	InvoiceDueDays            int               `json:"invoice_due_days" min:"0" max:"365" default:"7" doc:"Default payment term of customer invoices (days)."`
	BillDueDays               int               `json:"bill_due_days" min:"0" max:"365" default:"30" doc:"Default payment term of vendor bills (days)."`
	CODReceivableAccountCode  string            `json:"cod_receivable_account_code" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"1131" doc:"Courier COD receivable used when the courier has no own account."`
	CourierReceivableAccounts map[string]string `json:"courier_receivable_accounts" keys:"^[a-z][a-z0-9_]{0,30}$" elem.pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"pathao=1132,redx=1133,steadfast=1131" doc:"Courier → COD receivable account (steadfast, pathao, redx …)." elem.doc:"account code"`
	PaymentMethodAccounts     map[string]string `json:"payment_method_accounts" keys:"^[a-z][a-z0-9_]{0,30}$" elem.pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"bank=1110,bkash=1150,card=1155,cash=1101,cod_courier=1131,nagad=1151" doc:"Payment method → money/clearing account (cash, bank, bkash, nagad, cod_courier, card)." elem.doc:"account code"`
	PaymentProviderAccounts   map[string]string `json:"payment_provider_accounts" keys:"^[a-z][a-z0-9_]{0,30}$" elem.pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"bkash=1150,sslcommerz=1155,stripe=1156" doc:"Online payment provider → clearing account its captures, refunds and payouts post to (bkash → bKash merchant wallet, stripe → card processor clearing, sslcommerz → card & gateway clearing; ADR-0021)." elem.doc:"account code"`
	// CaptureFeeProviders are payments providers whose capture reports the provider's own final fee for that payment
	// and pay out net with no payout report (SSLCommerz: amount − store_amount from its Order Validation API): books
	// posts the fee at capture (Dr gateway fees / Cr the provider's clearing), so the clearing account holds what the
	// provider owes the merchant and matches the net bank deposit. Other providers' fees are booked from payouts.
	// Added 2026-12-03 (Bangladesh card contingency).
	CaptureFeeProviders          []string     `json:"capture_fee_providers" max:"10" unique:"true" elem.pattern:"^[a-z][a-z0-9_]{0,30}$" default:"sslcommerz" doc:"Online payment providers whose own per-payment fee is posted at capture (Dr gateway fees / Cr clearing) because they pay out net without a payout report (sslcommerz). Other providers' fees are posted from their payouts or the bank; a provider whose payouts carry their fees (stripe) is refused here, because its fee would be booked twice."`
	CourierSettlementAccountCode string       `json:"courier_settlement_account_code" pattern:"^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$" default:"1135" doc:"Account debited with the net courier payout per parcel (clearing until the bank deposit is reconciled)."`
	Accounts                     AccountCodes `json:"accounts" doc:"Account codes automation posts to (must exist in the chart of accounts)."`
	COGSSource                   string       `json:"cogs_source" enum:"auto,stock_move,order" default:"auto" doc:"Where COGS comes from: auto (first of stock move / order line cost), stock_move, order."`
	PurchaseReceiptMode          string       `json:"purchase_receipt_mode" enum:"grni_draft_bill,post_bill" default:"grni_draft_bill" doc:"Goods receipts: inventory against GRNI plus a draft vendor bill, or post the bill at receipt."`
	AdvanceOnRefusal             string       `json:"advance_on_refusal" enum:"refund,retain" default:"refund" doc:"Paid advance fee when the customer refuses: keep as liability until refunded, or retain as income (D-051)."`
	AdvanceOnCancel              string       `json:"advance_on_cancel" enum:"refund,retain" default:"refund" doc:"Paid advance fee when an order is cancelled before dispatch."`
	ReturnFeeCredit              string       `json:"return_fee_credit" enum:"courier_receivable,courier_payable" default:"courier_receivable" doc:"Courier return fees: net from the courier receivable, or owe as courier payable."`
	CODReceivableTiming          string       `json:"cod_receivable_timing" enum:"on_delivery,on_invoice" default:"on_delivery" doc:"When the COD amount moves from accounts receivable to the courier COD receivable: on delivery (overview §6.3) or as soon as the invoice is issued."`
	BankMatchWindowDays          int          `json:"bank_match_window_days" min:"0" max:"90" default:"5" doc:"Bank reconciliation: ± days between statement and ledger dates."`
	BankMatchToleranceMinor      int64        `json:"bank_match_tolerance_minor" min:"0" max:"100000" default:"0" doc:"Bank reconciliation: accepted amount difference (minor units)."`
	BankAutoMatchMinScore        int          `json:"bank_auto_match_min_score" min:"50" max:"100" default:"80" doc:"Auto-match reconciles suggestions scoring at least this (0–100)."`
	ReportCacheTTLSeconds        int          `json:"report_cache_ttl_seconds" min:"0" max:"3600" default:"60" doc:"Report cache lifetime (0 disables caching)."`
	AutoProvisionChart           bool         `json:"auto_provision_chart" default:"true" doc:"Create the books company, chart of accounts, taxes and journals on first use."`
	IntegrityCheckHour           int          `json:"integrity_check_hour" min:"0" max:"23" default:"2" doc:"Asia/Dhaka hour of the nightly ledger integrity check."`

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
	return settings.Read[Settings](ctx, s.d.Settings, tid, ModuleID)
}

// settingsSpec is the manifest's settings: Settings, the notice days of taxrate_switch.go and taxpack's overrides; a
// capture-fee provider cannot be one whose payouts carry its fees.
func settingsSpec() module.SettingsSpec {
	return module.SettingsOf[Settings](settings.Include[noticeSettings](),
		settings.Node(taxpack.SettingKey, taxpack.OverridesSchema()), settings.Default(taxpack.SettingKey, map[string]any{}),
		settings.Merge("capture_fee_providers[]", map[string]any{"not": map[string]any{"enum": anySlice(payoutFeeProviders)}}))
}

// The date of a statutory rate change (tax_rate_overrides, BUG-0555) is a settings check on each taxable code, not
// JSON Schema: settings validate the whole merged document on every write, so a schema rule let one undated override
// stored before the rule refuse every books settings write; a check runs only on the codes a write sets or changes
// (BUG-1022).
func init() { settings.RegisterCheck(taxpack.CheckRateDated, taxpack.RateDated) }
