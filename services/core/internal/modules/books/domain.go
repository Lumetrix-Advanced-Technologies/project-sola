package books

import (
	"fmt"
	"math/big"
	"regexp"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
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
