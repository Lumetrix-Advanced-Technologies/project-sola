package books

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ModuleID is the books module id.
const ModuleID = "books"

// Permissions (manifest).
const (
	PermRead          = "books.read"
	PermJournalPost   = "books.journal.post"
	PermInvoiceManage = "books.invoice.manage"
	PermPaymentManage = "books.payment.manage"
	PermReportsRead   = "books.reports.read"
	PermSettings      = "books.settings.manage"
	PermPeriodLock    = "books.period.lock"
)

// Flags (manifest).
const (
	FlagMultiCurrency     = "books.multi_currency"
	FlagBankReconcilation = "books.bank_reconciliation"
)

// Events published (kb/architecture/event-catalog.md §3.6 — the catalog names win over the module spec).
const (
	EventInvoiceIssued    = "books.invoice.issued"
	EventInvoicePaid      = "books.invoice.paid"
	EventCreditNoteIssued = "books.credit_note.issued"
	EventPaymentRecorded  = "books.payment.recorded"
	EventEntryPosted      = "books.journal_entry.posted"
	EventEntryReversed    = "books.journal_entry.reversed"
	EventPostingRejected  = "books.posting.rejected"
	EventPeriodClosed     = "books.period.closed"
	EventPeriodReopened   = "books.period.reopened"
	EventFXRateUpdated    = "books.fx_rate.updated"
)

// Events consumed (catalog §4 consumption matrix).
const (
	EvOrderDispatched   = "sales.order.dispatched"
	EvOrderDelivered    = "sales.order.delivered"
	EvOrderRefused      = "sales.order.refused"
	EvOrderReturned     = "sales.order.returned"
	EvOrderCancelled    = "sales.order.cancelled"
	EvReturnRefunded    = "sales.return.refunded" // customer RMA refunded (sales.md §7; added to the catalog by this review)
	EvStockMoveDone     = "stock.move.completed"
	EvPurchaseReceived  = "stock.purchase_order.received"
	EvAdvancePaid       = "shield.advance_fee.paid"
	EvAdvanceRefunded   = "shield.advance_fee.refunded"
	EvAdvanceAllocated  = "shield.advance_fee.allocated" // a held advance reinstated (BUG-1009)
	EvParcelReturned    = "shield.parcel.returned"
	EvParcelSettled     = "shield.parcel.settled"
	EvCompanyCreated    = "identity.company.created"
	JobIntegrityDaily   = "books.integrity_daily"
	sourceBooks         = "books"
	defaultJournalMisc  = "MISC"
	maxEntryLines       = 500
	maxInvoiceLines     = 200
	maxStatementLines   = 5000
	eventLinesCap       = 50
	defaultSequencePad  = 6
	reportCacheEpochKey = "books:report_epoch:"
)

// AccountType is one of the account types below.
type AccountType = string

// Account types.
const (
	TypeAsset     AccountType = "asset"
	TypeLiability AccountType = "liability"
	TypeEquity    AccountType = "equity"
	TypeIncome    AccountType = "income"
	TypeExpense   AccountType = "expense"
)

// AccountTypes in statement order.
var AccountTypes = []string{TypeAsset, TypeLiability, TypeEquity, TypeIncome, TypeExpense}

// ValidAccountType reports whether t is an account type.
func ValidAccountType(t string) bool {
	for _, x := range AccountTypes {
		if x == t {
			return true
		}
	}
	return false
}

// DebitNormal reports whether accounts of type t carry a debit balance.
func DebitNormal(t string) bool { return t == TypeAsset || t == TypeExpense }

// JournalType is one of the journal types below.
type JournalType = string

// Journal types.
const (
	JournalSale     JournalType = "sale"
	JournalPurchase JournalType = "purchase"
	JournalBank     JournalType = "bank"
	JournalCash     JournalType = "cash"
	JournalWallet   JournalType = "wallet"
	JournalCOD      JournalType = "cod"
	JournalGeneral  JournalType = "general"
)

// InvoiceKind is an invoice's kind: a customer invoice or refund, a vendor bill or refund.
type InvoiceKind = string

// Invoice kinds.
const (
	KindOutInvoice InvoiceKind = "out_invoice"
	KindOutRefund  InvoiceKind = "out_refund"
	KindInInvoice  InvoiceKind = "in_invoice"
	KindInRefund   InvoiceKind = "in_refund"
)

// InvoiceState is one of the invoice states below.
type InvoiceState = string

// Invoice states.
const (
	InvDraft     InvoiceState = "draft"
	InvPosted    InvoiceState = "posted"
	InvPartial   InvoiceState = "partial"
	InvPaid      InvoiceState = "paid"
	InvCredited  InvoiceState = "credited"
	InvCancelled InvoiceState = "cancelled"
)

// Payment methods (catalog spelling; contracts.PayCOD "cod" is accepted as an alias of cod_courier).
const (
	MethodCash       = "cash"
	MethodBank       = "bank"
	MethodBkash      = "bkash"
	MethodNagad      = "nagad"
	MethodCODCourier = "cod_courier"
	MethodCard       = "card"
	// MethodPlatform: collected by a store / marketplace platform (owletly connect, D-742); the money account is the
	// connection's clearing account. Added 2026-12-04.
	MethodPlatform = "platform"
)

// MethodLabel is a payment method as merchants write it ("bKash", "Cash on delivery").
func MethodLabel(m string) string {
	switch m {
	case MethodCash:
		return "Cash"
	case MethodBank:
		return "Bank transfer"
	case MethodBkash:
		return "bKash"
	case MethodNagad:
		return "Nagad"
	case MethodCODCourier:
		return "Cash on delivery"
	case MethodCard:
		return "Card"
	case MethodPlatform:
		return "Collected by the sales channel"
	}
	return m
}

// paymentMemo is the default journal memo of a payment in merchant words: "bKash payment received for
// INV/2026/000011", "Cash payment made for BILL/…", "bKash refund paid for …" (never the raw enum codes).
func paymentMemo(direction, method, docNumber string, refund bool) string {
	label := MethodLabel(method)
	var memo string
	switch {
	case refund:
		memo = label + " refund paid"
	case direction == DirInbound:
		memo = label + " payment received"
	default:
		memo = label + " payment made"
	}
	if docNumber != "" {
		memo += " for " + docNumber
	}
	return memo
}

// PaymentMethods lists every method.
var PaymentMethods = []string{MethodCash, MethodBank, MethodBkash, MethodNagad, MethodCODCourier, MethodCard}

// NormalizeMethod maps aliases to the stored spelling ("" when unknown).
func NormalizeMethod(m string) string {
	m = strings.ToLower(strings.TrimSpace(m))
	switch m {
	case "cod", "courier", "cod_courier":
		return MethodCODCourier
	case "cash", "bank", "bkash", "nagad", "card", MethodPlatform:
		return m
	case "bank_transfer":
		return MethodBank
	}
	return ""
}

// IsSales reports whether an invoice kind is customer-facing.
func IsSales(kind string) bool { return kind == KindOutInvoice || kind == KindOutRefund }

// IsRefund reports whether an invoice kind is a credit note.
func IsRefund(kind string) bool { return kind == KindOutRefund || kind == KindInRefund }

// ValidKind reports whether kind is an invoice kind.
func ValidKind(kind string) bool {
	switch kind {
	case KindOutInvoice, KindOutRefund, KindInInvoice, KindInRefund:
		return true
	}
	return false
}

var (
	accountCodeRe = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]{0,19}$`)
	subtypeRe     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	currencyRe    = regexp.MustCompile(`^[A-Z]{3}$`)
	taxCodeRe     = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,19}$`)
)

// --- errors -------------------------------------------------------------------------------------------------

// Stable problem codes.
var (
	ErrPeriodLocked    = apperr.Unprocessable("period_locked", "the accounting period is locked")
	ErrImmutable       = apperr.Conflict("entry_immutable", "posted journal entries are immutable")
	ErrAlreadyReversed = apperr.Conflict("already_reversed", "the entry is already reversed")
	ErrAccountMissing  = apperr.Unprocessable("account_missing", "account does not exist or is archived")
	ErrCurrency        = apperr.Unprocessable("currency_mismatch", "currency not allowed")
	ErrInvoiceState    = apperr.Conflict("invalid_invoice_state", "operation not allowed in the invoice's state")
	ErrInvoiceFrozen   = apperr.Conflict("invoice_frozen", "posted invoices cannot be edited")
	ErrOverAllocation  = apperr.Unprocessable("over_allocation", "amount exceeds what remains to be settled")
	ErrMultiCurrency   = apperr.Unprocessable("multi_currency_disabled", "multi-currency is disabled for this workspace (flag books.multi_currency)")
	ErrNoFXRate        = apperr.Unprocessable("fx_rate_missing", "no exchange rate for this currency and date")
	ErrBankRecDisabled = apperr.Forbidden("bank_reconciliation_disabled", "bank reconciliation is disabled (flag books.bank_reconciliation)")
)

// --- dates and fiscal calendar ------------------------------------------------------------------------------

// Date is a business date (YYYY-MM-DD, Asia/Dhaka calendar day). The zero value is "unset".
type Date struct{ t time.Time }

// DateOf returns the Dhaka calendar day of t.
func DateOf(t time.Time) Date {
	d := t.In(clock.Dhaka)
	return Date{time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)}
}

// NewDate builds a date.
func NewDate(y int, m time.Month, d int) Date { return Date{time.Date(y, m, d, 0, 0, 0, 0, time.UTC)} }

// ParseDate parses YYYY-MM-DD.
func ParseDate(s string) (Date, error) {
	t, err := time.Parse("2006-01-02", strings.TrimSpace(s))
	if err != nil {
		return Date{}, fmt.Errorf("invalid date %q (want YYYY-MM-DD)", s)
	}
	return Date{t}, nil
}

// IsZero reports an unset date.
func (d Date) IsZero() bool { return d.t.IsZero() }

// Time returns midnight UTC of the date (for pgx date columns).
func (d Date) Time() time.Time { return d.t }

// String renders YYYY-MM-DD.
func (d Date) String() string {
	if d.IsZero() {
		return ""
	}
	return d.t.Format("2006-01-02")
}

// AddDays returns d + n days.
func (d Date) AddDays(n int) Date { return Date{d.t.AddDate(0, 0, n)} }

// Before / After / Equal compare calendar days.
func (d Date) Before(o Date) bool { return d.t.Before(o.t) }
func (d Date) After(o Date) bool  { return d.t.After(o.t) }
func (d Date) Equal(o Date) bool  { return d.t.Equal(o.t) }

// DaysUntil returns o − d in days.
func (d Date) DaysUntil(o Date) int { return int(o.t.Sub(d.t).Hours() / 24) }

// Year / Month / Day accessors.
func (d Date) Year() int         { return d.t.Year() }
func (d Date) Month() time.Month { return d.t.Month() }
func (d Date) Day() int          { return d.t.Day() }
func (d Date) EndOfMonth() Date {
	return Date{time.Date(d.Year(), d.Month()+1, 0, 0, 0, 0, 0, time.UTC)}
}
func (d Date) StartOfMonth() Date { return NewDate(d.Year(), d.Month(), 1) }

// MarshalJSON renders "YYYY-MM-DD" or null.
func (d Date) MarshalJSON() ([]byte, error) {
	if d.IsZero() {
		return []byte("null"), nil
	}
	return []byte(`"` + d.String() + `"`), nil
}

// UnmarshalJSON accepts "YYYY-MM-DD", "" and null.
func (d *Date) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*d = Date{}
		return nil
	}
	p, err := ParseDate(s)
	if err != nil {
		return err
	}
	*d = p
	return nil
}

// FiscalYear returns the start year of the fiscal year containing d for a fiscal year starting in
// startMonth (BD: July → FY 2026-27 is labelled 2026).
func FiscalYear(d Date, startMonth int) int {
	if startMonth < 1 || startMonth > 12 {
		startMonth = 1
	}
	if int(d.Month()) >= startMonth {
		return d.Year()
	}
	return d.Year() - 1
}

// FiscalYearRange returns the first and last day of fiscal year fy.
func FiscalYearRange(fy, startMonth int) (Date, Date) {
	if startMonth < 1 || startMonth > 12 {
		startMonth = 1
	}
	start := NewDate(fy, time.Month(startMonth), 1)
	end := Date{start.t.AddDate(1, 0, -1)}
	return start, end
}

// FiscalYearLabel renders "2026-27" (or "2026" for calendar fiscal years).
func FiscalYearLabel(fy, startMonth int) string {
	if startMonth == 1 {
		return fmt.Sprint(fy)
	}
	return fmt.Sprintf("%d-%02d", fy, (fy+1)%100)
}

// Period is one monthly accounting period.
type Period struct {
	FiscalYear int
	Name       string // "2026-11"
	Start, End Date
}

// MonthlyPeriods returns the twelve monthly periods of fiscal year fy.
func MonthlyPeriods(fy, startMonth int) []Period {
	start, _ := FiscalYearRange(fy, startMonth)
	out := make([]Period, 0, 12)
	for i := 0; i < 12; i++ {
		s := Date{start.t.AddDate(0, i, 0)}
		out = append(out, Period{FiscalYear: fy, Name: s.t.Format("2006-01"), Start: s, End: s.EndOfMonth()})
	}
	return out
}

// FormatNumber renders a document number "SAL/2026/000123".
func FormatNumber(series string, fy int, n int64, pad int) string {
	if pad < 1 || pad > 12 {
		pad = defaultSequencePad
	}
	return fmt.Sprintf("%s/%d/%0*d", series, fy, pad, n)
}

// --- money arithmetic ---------------------------------------------------------------------------------------

// errOverflow is returned when an amount does not fit int64.
var errOverflow = errors.New("books: amount overflow")

// divRoundHalfAway returns round(n/d) with halves rounded away from zero (D-035). d must be > 0.
func divRoundHalfAway(n, d *big.Int) (int64, error) {
	if d.Sign() <= 0 {
		return 0, errors.New("books: non-positive divisor")
	}
	q, r := new(big.Int).QuoRem(n, d, new(big.Int))
	r2 := new(big.Int).Abs(r)
	r2.Lsh(r2, 1)
	if r2.Cmp(d) >= 0 {
		if n.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	if !q.IsInt64() {
		return 0, errOverflow
	}
	return q.Int64(), nil
}

// MulDiv returns round(a × num / den), half away from zero.
func MulDiv(a, num, den int64) (int64, error) {
	n := new(big.Int).Mul(big.NewInt(a), big.NewInt(num))
	return divRoundHalfAway(n, big.NewInt(den))
}

// TaxExclusive returns the tax on a tax-exclusive net amount: round(net × rate / 10000).
func TaxExclusive(net int64, rateBps int) (int64, error) {
	if rateBps <= 0 {
		return 0, nil
	}
	return MulDiv(net, int64(rateBps), 10000)
}

// SplitInclusive splits a tax-inclusive gross amount into net and tax so that net + tax = gross exactly:
// net = round(gross × 10000 / (10000 + rate)), tax = gross − net.
func SplitInclusive(gross int64, rateBps int) (net, tax int64, err error) {
	if rateBps <= 0 {
		return gross, 0, nil
	}
	net, err = MulDiv(gross, 10000, int64(10000+rateBps))
	if err != nil {
		return 0, 0, err
	}
	return net, gross - net, nil
}

// Rate is an exchange rate with 8 decimal places (numeric(18,8)); 1 unit of the foreign currency = Rate
// units of the base currency.
type Rate int64

// RateScale is the fixed-point scale of Rate.
const RateScale = 100000000

// RateOne is a 1:1 rate.
const RateOne Rate = RateScale

// ParseRate parses "110.25" (max 8 decimals, > 0).
func ParseRate(s string) (Rate, error) {
	s = strings.TrimSpace(s)
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" {
		whole = "0"
	}
	if len(frac) > 8 {
		if strings.TrimRight(frac[8:], "0") != "" {
			return 0, fmt.Errorf("rate %q has more than 8 decimals", s)
		}
		frac = frac[:8]
	}
	for len(frac) < 8 {
		frac += "0"
	}
	n, ok := new(big.Int).SetString(whole+frac, 10)
	if !ok || n.Sign() <= 0 || !n.IsInt64() {
		return 0, fmt.Errorf("invalid rate %q", s)
	}
	return Rate(n.Int64()), nil
}

// String renders the rate with 8 decimals trimmed ("110.25").
func (r Rate) String() string {
	w, f := int64(r)/RateScale, int64(r)%RateScale
	if f == 0 {
		return fmt.Sprint(w)
	}
	return strings.TrimRight(fmt.Sprintf("%d.%08d", w, f), "0")
}

// MarshalJSON encodes the rate as a decimal string (D-063: rates are decimal strings).
func (r Rate) MarshalJSON() ([]byte, error) { return []byte(`"` + r.String() + `"`), nil }

// UnmarshalJSON accepts "110.25" or 110.25.
func (r *Rate) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		*r = 0
		return nil
	}
	p, err := ParseRate(s)
	if err != nil {
		return err
	}
	*r = p
	return nil
}

// ToBase converts an amount in the foreign currency to base minor units (half away from zero). Both
// currencies are assumed to have the same minor-unit exponent (BDT/USD/EUR: 2).
func (r Rate) ToBase(amountMinor int64) (int64, error) {
	if r <= 0 {
		return 0, errors.New("books: rate must be positive")
	}
	return MulDiv(amountMinor, int64(r), RateScale)
}

// --- tax computation ------------------------------------------------------------------------------------------

// TaxRounding modes (setting tax_rounding).
const (
	RoundPerLine = "per_line"
	RoundGlobal  = "global"
)

// LineCalcInput is one line to price.
type LineCalcInput struct {
	Qty            qty.Qty
	UnitPriceMinor int64 // gross when inclusive, net otherwise
	DiscountMinor  int64 // total line discount (same basis as the price)
	RateBps        int
	TaxKey         string // groups lines for global rounding (tax code)
}

// LineCalc is the priced line.
type LineCalc struct {
	NetMinor, TaxMinor, TotalMinor int64
}

// CalcTotals is an invoice's totals.
type CalcTotals struct {
	Lines                               []LineCalc
	SubtotalMinor, TaxMinor, TotalMinor int64
	DiscountMinor                       int64
	TaxByKey                            map[string]TaxAgg
}

// TaxAgg is the tax base/amount per tax key.
type TaxAgg struct {
	RateBps   int   `json:"rate_bps"`
	BaseMinor int64 `json:"base_minor"`
	TaxMinor  int64 `json:"tax_minor"`
}

// ComputeLines prices invoice lines. Per line: amount = round(qty × unit) − discount; exclusive pricing adds
// tax = round(amount × rate), inclusive pricing extracts it (net + tax = amount exactly). With global rounding
// the tax is computed once per tax key on the summed base and spread back onto the lines by largest
// remainder, so the invoice total equals Σ lines exactly in both modes.
func ComputeLines(lines []LineCalcInput, inclusive bool, mode string) (CalcTotals, error) {
	out := CalcTotals{Lines: make([]LineCalc, len(lines)), TaxByKey: map[string]TaxAgg{}}
	amounts := make([]int64, len(lines))
	for i, l := range lines {
		if l.Qty <= 0 {
			return out, fmt.Errorf("line %d: quantity must be positive", i+1)
		}
		if l.UnitPriceMinor < 0 || l.DiscountMinor < 0 {
			return out, fmt.Errorf("line %d: amounts must not be negative", i+1)
		}
		if l.RateBps < 0 || l.RateBps > 10000 {
			return out, fmt.Errorf("line %d: tax rate out of range", i+1)
		}
		gross, err := MulDiv(l.UnitPriceMinor, l.Qty.Raw(), qty.Scale)
		if err != nil {
			return out, fmt.Errorf("line %d: %w", i+1, err)
		}
		if l.DiscountMinor > gross {
			return out, fmt.Errorf("line %d: discount exceeds the line amount", i+1)
		}
		amounts[i] = gross - l.DiscountMinor
		out.DiscountMinor += l.DiscountMinor
	}
	if mode != RoundGlobal {
		for i, l := range lines {
			var lc LineCalc
			var err error
			if inclusive {
				lc.NetMinor, lc.TaxMinor, err = SplitInclusive(amounts[i], l.RateBps)
			} else {
				lc.NetMinor = amounts[i]
				lc.TaxMinor, err = TaxExclusive(amounts[i], l.RateBps)
			}
			if err != nil {
				return out, err
			}
			lc.TotalMinor = lc.NetMinor + lc.TaxMinor
			out.Lines[i] = lc
		}
	} else {
		// group by tax key; compute tax on the group, allocate by largest remainder across the group's lines.
		groups := map[string][]int{}
		var order []string
		for i, l := range lines {
			k := fmt.Sprintf("%s|%d", l.TaxKey, l.RateBps)
			if _, ok := groups[k]; !ok {
				order = append(order, k)
			}
			groups[k] = append(groups[k], i)
		}
		for _, k := range order {
			idx := groups[k]
			rate := lines[idx[0]].RateBps
			var sum int64
			for _, i := range idx {
				sum += amounts[i]
			}
			var groupTax int64
			var err error
			if inclusive {
				_, groupTax, err = SplitInclusive(sum, rate)
			} else {
				groupTax, err = TaxExclusive(sum, rate)
			}
			if err != nil {
				return out, err
			}
			shares := allocate(groupTax, amounts, idx)
			for j, i := range idx {
				lc := LineCalc{TaxMinor: shares[j]}
				if inclusive {
					lc.NetMinor = amounts[i] - shares[j]
				} else {
					lc.NetMinor = amounts[i]
				}
				lc.TotalMinor = lc.NetMinor + lc.TaxMinor
				out.Lines[i] = lc
			}
		}
	}
	for i, lc := range out.Lines {
		out.SubtotalMinor += lc.NetMinor
		out.TaxMinor += lc.TaxMinor
		k := lines[i].TaxKey
		a := out.TaxByKey[k]
		a.RateBps = lines[i].RateBps
		a.BaseMinor += lc.NetMinor
		a.TaxMinor += lc.TaxMinor
		out.TaxByKey[k] = a
	}
	out.TotalMinor = out.SubtotalMinor + out.TaxMinor
	return out, nil
}

// allocate spreads total over the lines idx proportionally to weights (largest remainder; deterministic:
// ties go to the earlier line). Zero weights receive nothing unless every weight is zero (then all goes to
// the first line).
func allocate(total int64, weights []int64, idx []int) []int64 {
	out := make([]int64, len(idx))
	var wsum int64
	for _, i := range idx {
		wsum += weights[i]
	}
	if len(idx) == 0 {
		return out
	}
	if wsum == 0 {
		out[0] = total
		return out
	}
	type rem struct {
		j int
		r int64
	}
	rems := make([]rem, len(idx))
	var given int64
	for j, i := range idx {
		p := new(big.Int).Mul(big.NewInt(total), big.NewInt(weights[i]))
		q, r := new(big.Int).QuoRem(p, big.NewInt(wsum), new(big.Int))
		out[j] = q.Int64()
		rems[j] = rem{j, r.Int64()}
		given += out[j]
	}
	for left := total - given; left > 0; left-- {
		best := -1
		for j := range rems {
			if rems[j].r >= 0 && (best == -1 || rems[j].r > rems[best].r) {
				best = j
			}
		}
		out[rems[best].j]++
		rems[best].r = -1
	}
	return out
}

// AllocateMinor spreads total over weights by largest remainder (exported for tests and invoicing).
func AllocateMinor(total int64, weights []int64) []int64 {
	idx := make([]int, len(weights))
	for i := range idx {
		idx[i] = i
	}
	return allocate(total, weights, idx)
}

// --- posting model -------------------------------------------------------------------------------------------

// PostLine is one line of an entry to post (amounts in the entry's transaction currency).
type PostLine struct {
	AccountID   uuid.UUID
	AccountCode string // resolved to AccountID when AccountID is nil
	Debit       int64
	Credit      int64
	ContactID   *uuid.UUID
	PartnerName string
	TaxID       *uuid.UUID
	TaxCode     string // resolved to TaxID when set
	TaxRole     string // base | tax
	Description string

	baseDebit, baseCredit int64 // exact base amounts (reversals)
}

// PostInput is a journal entry to post.
type PostInput struct {
	CompanyID    uuid.UUID // zero = default company
	JournalCode  string    // default MISC
	Date         Date
	Ref          string
	Memo         string
	SourceModule string
	SourceType   string
	SourceID     *uuid.UUID
	SourceRef    string // idempotency key (with SourceModule); "" = not idempotent
	Currency     string // "" = base currency
	FXRate       Rate   // 0 = look up books.fx_rates (base currency: 1)
	ReversalOf   *uuid.UUID
	CreatedBy    string
	BranchID     *uuid.UUID // the branch the entry is reported under; nil = the default branch (beta B1)
	Lines        []PostLine
	// Automated marks postings created by event handlers/ports: a locked date moves to the first open day
	// (setting late_posting_policy = next_open_date) instead of failing.
	Automated bool

	exactBase bool // use PostLine.baseDebit/baseCredit instead of converting
}

// ValidateLines checks the structure of an entry in its transaction currency: ≥ 2 lines, one side per line,
// no negatives, balanced. It is the same rule the database enforces at commit (BK001).
func ValidateLines(lines []PostLine) error {
	var fes []apperr.FieldError
	if len(lines) < 2 {
		fes = append(fes, apperr.Field("lines", "too_few", "an entry needs at least two lines"))
	}
	if len(lines) > maxEntryLines {
		fes = append(fes, apperr.Field("lines", "too_many", fmt.Sprintf("at most %d lines", maxEntryLines)))
	}
	var dr, cr int64
	for i, l := range lines {
		f := fmt.Sprintf("lines[%d]", i)
		if l.AccountID == uuid.Nil && strings.TrimSpace(l.AccountCode) == "" {
			fes = append(fes, apperr.Field(f+".account_code", "required", "account is required"))
		}
		if l.Debit < 0 || l.Credit < 0 {
			fes = append(fes, apperr.Field(f, "negative", "amounts must not be negative"))
			continue
		}
		if (l.Debit == 0) == (l.Credit == 0) {
			fes = append(fes, apperr.Field(f, "one_side", "exactly one of debit/credit must be non-zero"))
			continue
		}
		if l.TaxRole != "" && l.TaxRole != "base" && l.TaxRole != "tax" {
			fes = append(fes, apperr.Field(f+".tax_role", "invalid", "base or tax"))
		}
		dr += l.Debit
		cr += l.Credit
		if dr < 0 || cr < 0 {
			fes = append(fes, apperr.Field(f, "overflow", "amount too large"))
		}
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid journal entry", fes...)
	}
	if dr != cr {
		return apperr.Unprocessable("unbalanced_entry", "journal entry debits and credits differ").
			WithMessage("debits %d ≠ credits %d (minor units)", dr, cr)
	}
	return nil
}

// BaseAmounts converts each line's transaction-currency amounts to base currency. Rounding residue (at
// most a few paisa across lines) is pushed onto the largest line of the short side so the base amounts
// balance exactly; the transaction-currency amounts stay untouched.
func BaseAmounts(lines []PostLine, rate Rate) (debits, credits []int64, err error) {
	debits = make([]int64, len(lines))
	credits = make([]int64, len(lines))
	if rate == RateOne || rate == 0 {
		for i, l := range lines {
			debits[i], credits[i] = l.Debit, l.Credit
		}
		return debits, credits, nil
	}
	var dr, cr int64
	bigD, bigC := -1, -1
	for i, l := range lines {
		if l.Debit > 0 {
			if debits[i], err = rate.ToBase(l.Debit); err != nil {
				return nil, nil, err
			}
			dr += debits[i]
			if bigD < 0 || debits[i] > debits[bigD] {
				bigD = i
			}
		} else {
			if credits[i], err = rate.ToBase(l.Credit); err != nil {
				return nil, nil, err
			}
			cr += credits[i]
			if bigC < 0 || credits[i] > credits[bigC] {
				bigC = i
			}
		}
	}
	switch diff := dr - cr; {
	case diff > 0 && bigC >= 0:
		credits[bigC] += diff
	case diff < 0 && bigD >= 0:
		debits[bigD] += -diff
	}
	for i := range lines {
		if debits[i] == 0 && credits[i] == 0 {
			return nil, nil, fmt.Errorf("line %d rounds to zero in the base currency", i+1)
		}
	}
	return debits, credits, nil
}

// --- aged buckets --------------------------------------------------------------------------------------------

// AgeBucket names the aged-receivables bucket of an item `days` past due (≤ 0 = current).
func AgeBucket(days int) string {
	switch {
	case days <= 0:
		return "current"
	case days <= 30:
		return "1_30"
	case days <= 60:
		return "31_60"
	case days <= 90:
		return "61_90"
	default:
		return "90_plus"
	}
}

// AgeBuckets in display order.
var AgeBuckets = []string{"current", "1_30", "31_60", "61_90", "90_plus"}

// --- bank matching -------------------------------------------------------------------------------------------

// MatchCandidate is a ledger line that may match a statement line.
type MatchCandidate struct {
	JournalLineID uuid.UUID  `json:"journal_line_id"`
	EntryID       uuid.UUID  `json:"entry_id"`
	EntryNumber   string     `json:"entry_number"`
	Date          Date       `json:"date"`
	AmountMinor   int64      `json:"amount_minor"` // signed: + money in (debit on the bank account)
	Ref           string     `json:"ref"`
	Memo          string     `json:"memo"`
	PartnerName   string     `json:"partner_name"`
	PaymentID     *uuid.UUID `json:"payment_id,omitempty"`
	// StatementRef is the payment's statement reference (a counter payment's bKash TrxID or card approval code, B5).
	StatementRef string   `json:"statement_ref,omitempty"`
	Score        int      `json:"score"`
	Reasons      []string `json:"reasons"`
}

// ScoreMatch scores how well a ledger candidate matches a statement line (0–100). Amount equality (within
// tolerance) is required; reference and partner hits and date proximity add confidence. A payment's statement
// reference (the TrxID or approval code recorded at the counter, B5) named as a whole word of the line's reference or
// description is the strongest hit ("statement_ref", +35): it tells two equal counter receipts of a day apart, which
// amount and date cannot (§3.10).
func ScoreMatch(lineAmount int64, lineDate Date, lineRef, lineText, linePartner string, c *MatchCandidate, windowDays int, tolerance int64) bool {
	diff := lineAmount - c.AmountMinor
	if diff < 0 {
		diff = -diff
	}
	if diff > tolerance || (lineAmount > 0) != (c.AmountMinor > 0) {
		return false
	}
	days := lineDate.DaysUntil(c.Date)
	if days < 0 {
		days = -days
	}
	if days > windowDays {
		return false
	}
	score := 50
	c.Reasons = []string{"amount"}
	if diff == 0 {
		score += 5
	}
	norm := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), "")) }
	ref := norm(c.Ref)
	hay := norm(lineRef + " " + lineText)
	if sr := alnum(c.StatementRef); len(sr) >= 4 && hasWord(lineRef+" "+lineText, sr) {
		score += 35
		c.Reasons = append(c.Reasons, "statement_ref")
	} else if ref != "" && len(ref) >= 4 && strings.Contains(hay, ref) {
		score += 30
		c.Reasons = append(c.Reasons, "reference")
	} else if nr := norm(lineRef); nr != "" && len(nr) >= 4 && strings.Contains(norm(c.Ref+" "+c.Memo+" "+c.EntryNumber), nr) {
		score += 25
		c.Reasons = append(c.Reasons, "reference")
	}
	if p := norm(c.PartnerName); p != "" && len(p) >= 3 && (strings.Contains(norm(linePartner+" "+lineText), p)) {
		score += 5
		c.Reasons = append(c.Reasons, "partner")
	}
	if windowDays > 0 {
		score += 10 * (windowDays - days) / windowDays
	} else {
		score += 10
	}
	if days == 0 {
		c.Reasons = append(c.Reasons, "same_day")
	}
	if score > 100 {
		score = 100
	}
	c.Score = score
	return true
}

// alnum is s in lower case with everything but letters and digits dropped ("APPR-77" → "appr77").
func alnum(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// hasWord reports whether ref (in alnum form) is a whole word of s: s is split at spaces and at the punctuation
// statements put around a reference (: ; , / | # = ( ) [ ]), each word is cut again at the joiners - . _ (except between
// two digits, so an amount "4821.00", a date "2026-12-25" or a phone number "01711-482913" stays whole), and a run of
// those parts is compared in alnum form. "TrxID:9KJ2M4X7Q1", "TrxID-9KJ2M4X7Q1", "TrxID.9KJ2M4X7Q1" and "APPR-77" are
// hits. A TrxID inside a longer id ("TRX9KJ2M4X7Q1") is not, nor is an approval code inside a longer number: a counter
// reference is short, and a part of another transaction's id must not match it.
func hasWord(s, ref string) bool {
	if ref == "" {
		return false
	}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(":;,/|#=()[]", r) }) {
		parts := joinedParts(f)
		for i := range parts {
			w := ""
			for _, p := range parts[i:] {
				if w += alnum(p); w == ref {
					return true
				} else if len(w) >= len(ref) {
					break
				}
			}
		}
	}
	return false
}

// joinedParts cuts a word at - . _ where they do not stand between two digits ("TrxID-9KJ2" → TrxID, 9KJ2; "4821.00"
// stays whole).
func joinedParts(w string) []string {
	rs := []rune(w)
	var parts []string
	from := 0
	for i, r := range rs {
		if !strings.ContainsRune("-._", r) || (i > 0 && i < len(rs)-1 && unicode.IsDigit(rs[i-1]) && unicode.IsDigit(rs[i+1])) {
			continue
		}
		parts = append(parts, string(rs[from:i]))
		from = i + 1
	}
	return append(parts, string(rs[from:]))
}

// orDate returns d, or def when d is unset.
func orDate(d, def Date) Date {
	if d.IsZero() {
		return def
	}
	return d
}

// max of two dates.
func maxDate(a, b Date) Date {
	if a.After(b) {
		return a
	}
	return b
}
