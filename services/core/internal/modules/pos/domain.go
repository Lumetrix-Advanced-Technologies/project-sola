package pos

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ModuleID is the module id (schema pos, permissions pos.*, events pos.*).
const ModuleID = "pos"

// Permissions (rbac.Grants: branch_manager holds pos.*, cashier every key but pos.register.manage; always within their
// branches).
const (
	PermRead           = "pos.read"
	PermSell           = "pos.sell"
	PermReturn         = "pos.return"
	PermRegisterManage = "pos.register.manage"
	PermSessionManage  = "pos.session.manage" // open and close a session, cash paid in and out
)

// FlagNagadCounter turns the Nagad counter method on (built, off: decision 3 of the alpha plan, D-1120 / D-1679).
const FlagNagadCounter = "pos.nagad_counter"

// Published events (kb/architecture/event-catalog.md §3.19).
const (
	EventSaleRecorded  = "pos.sale.recorded"
	EventSessionClosed = "pos.session.closed"
	// EventSessionRestated: a late sale (synced after its session closed) restated the closed session's expected cash
	// and variance, so the figures pos.session.closed carried are superseded (BUG-1334)
	EventSessionRestated = "pos.session.restated"
)

// RefundMethod is one of the constants below.
type RefundMethod = string

// Counter payment methods (D-587, D-1679: Owletly never initiates, holds or settles a counter payment; the cashier
// takes it on the merchant's own QR, number or card terminal and records it here).
const (
	MethodCash         RefundMethod = "cash"
	MethodBkashQR      RefundMethod = "merchant_bkash_qr"      // the merchant's own bKash QR or merchant number
	MethodCardTerminal RefundMethod = "merchant_card_terminal" // the merchant's own card terminal (its acquirer settles)
	MethodNagad        RefundMethod = "merchant_nagad"         // built, off (FlagNagadCounter)
)

// Methods lists every counter method.
var Methods = []string{MethodCash, MethodBkashQR, MethodCardTerminal, MethodNagad}

// RefundSplit is the refund_method of a return paid back by more than one method (Return.Refunds has each part).
const RefundSplit = "split"

// DefaultMethods are a new register's methods.
var DefaultMethods = []string{MethodCash, MethodBkashQR, MethodCardTerminal}

// booksMethod is the books payment method a counter method is recorded under (its money account: 1101 cash in hand,
// 1150 bKash merchant wallet, the card terminal's clearing account, 1151 Nagad merchant wallet).
func booksMethod(m string) string {
	switch m {
	case MethodBkashQR:
		return contracts.PayBkash
	case MethodCardTerminal:
		return contracts.PayCard
	case MethodNagad:
		return contracts.PayNagad
	}
	return contracts.PayCash
}

// walletMethod reports whether a counter method is a mobile wallet: its reference is the wallet's TrxID, which names one
// transfer (a card terminal's approval code repeats across days and terminals, so only wallets are checked, B5).
func walletMethod(m string) bool { return m == MethodBkashQR || m == MethodNagad }

// SessionStatus is one of the session statuses below.
type SessionStatus = string

// Session statuses.
const (
	SessionOpen   SessionStatus = "open"
	SessionClosed SessionStatus = "closed"
)

// PaymentKind is one of the constants below.
type PaymentKind = string

// Payment kinds (pos.payments.kind).
const (
	KindPayment PaymentKind = "payment"
	KindRefund  PaymentKind = "refund"
)

// CashKind is one of the cash movement kinds below.
type CashKind = string

// Cash movement kinds.
const (
	CashIn  CashKind = "in"
	CashOut CashKind = "out"
)

// Register is a till of a branch.
type Register struct {
	ID             uuid.UUID `json:"id"`
	BranchID       uuid.UUID `json:"branch_id"`
	WarehouseID    uuid.UUID `json:"warehouse_id"`
	Code           string    `json:"code"`
	Name           string    `json:"name"`
	ReceiptHeader  string    `json:"receipt_header"`
	ReceiptFooter  string    `json:"receipt_footer"`
	AllowNegative  bool      `json:"allow_negative"`
	PaymentMethods []string  `json:"payment_methods" ts:"PosMethod[]"`
	// BkashMerchantNumber and BkashQRPayload are the merchant's own bKash merchant number and the text of their own
	// bKash QR, which the till shows the customer (record-only, D-1679); "" = not set.
	BkashMerchantNumber string `json:"bkash_merchant_number"`
	BkashQRPayload      string `json:"bkash_qr_payload"`
	// ReceiptWidthMM is the till printer's paper (58 or 80 mm); ReceiptOwletlyFooter prints "Owletly" at the foot of
	// the receipt (off by default: the receipt is the merchant's, D-1081).
	ReceiptWidthMM       int        `json:"receipt_width_mm" ts:"58 | 80"`
	ReceiptOwletlyFooter bool       `json:"receipt_owletly_footer"`
	Version              int        `json:"version"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
	ArchivedAt           *time.Time `json:"archived_at"`
	// OpenSessionID is the register's open session, if any (read model).
	OpenSessionID *uuid.UUID `json:"open_session_id"`

	nextSaleNo int64
}

// Session is a cashier's shift on a register.
type Session struct {
	ID                uuid.UUID     `json:"id"`
	RegisterID        uuid.UUID     `json:"register_id"`
	BranchID          uuid.UUID     `json:"branch_id"`
	Status            SessionStatus `json:"status"`
	Currency          string        `json:"currency"`
	OpeningFloatMinor int64         `json:"opening_float_minor"`
	OpenedBy          *uuid.UUID    `json:"opened_by"`
	OpenedByName      string        `json:"opened_by_name"`
	OpenedAt          time.Time     `json:"opened_at"`
	ClosedBy          *uuid.UUID    `json:"closed_by"`
	ClosedByName      string        `json:"closed_by_name"`
	ClosedAt          *time.Time    `json:"closed_at"`
	ExpectedCashMinor *int64        `json:"expected_cash_minor"`
	CountedCashMinor  *int64        `json:"counted_cash_minor"`
	VarianceMinor     *int64        `json:"variance_minor"`
	CloseNote         string        `json:"close_note"`
	VarianceEntryID   *uuid.UUID    `json:"variance_entry_id"`
	CreatedAt         time.Time     `json:"created_at"`
	UpdatedAt         time.Time     `json:"updated_at"`
}

// Sale is a counter sale (one sales order, channel pos, delivered at the counter).
type Sale struct {
	ID                 uuid.UUID   `json:"id"`
	RegisterID         uuid.UUID   `json:"register_id"`
	SessionID          uuid.UUID   `json:"session_id"`
	BranchID           uuid.UUID   `json:"branch_id"`
	WarehouseID        uuid.UUID   `json:"warehouse_id"`
	ClientID           string      `json:"client_id"`
	Number             string      `json:"number"`
	OrderID            uuid.UUID   `json:"order_id"`
	OrderNumber        string      `json:"order_number"`
	ContactID          *uuid.UUID  `json:"contact_id"` // the customer's name and phone are the order's (never copied here)
	Currency           string      `json:"currency"`
	SubtotalMinor      int64       `json:"subtotal_minor"`
	DiscountMinor      int64       `json:"discount_minor"`
	TaxMinor           int64       `json:"tax_minor"`
	TotalMinor         int64       `json:"total_minor"`
	PaidMinor          int64       `json:"paid_minor"`
	TenderedMinor      int64       `json:"tendered_minor"`
	ChangeMinor        int64       `json:"change_minor"`
	RefundedMinor      int64       `json:"refunded_minor"`
	Oversold           bool        `json:"oversold"`
	OversoldProductIDs []uuid.UUID `json:"oversold_product_ids"`
	CashierID          *uuid.UUID  `json:"cashier_id"`
	CashierName        string      `json:"cashier_name"`
	Notes              string      `json:"notes"`
	SoldAt             time.Time   `json:"sold_at"`
	CreatedAt          time.Time   `json:"created_at"`
	// Late: replayed after its session was counted and closed; recorded in that session, whose expected cash and
	// variance were restated (LateEntryID: the correcting entry, when the sale took cash).
	Late        bool       `json:"late"`
	LateEntryID *uuid.UUID `json:"late_entry_id"`
	// ProvisionalNumber is the number of the receipt the till printed before the server answered (offline), "" when
	// none: the customer's receipt leads to this sale.
	ProvisionalNumber string `json:"provisional_number"`
	// Seller is the seller block of the customer's receipt (B9): the one the till printed, or the branch as read when the
	// sale was recorded for a sale sent without one. A reprint shows the invoice the customer was given. nil for a sale
	// recorded before migration 0007 (its receipt reads the branch at print time).
	Seller *ReceiptSeller `json:"-"`
	// SellerDiffers: the till printed another seller block than the branch had when the sale was recorded (an offline
	// sale synced after the branch's BIN, name or address changed, or a stale copy of the branch on the till). The sale
	// keeps the printed one and is flagged for the manager (GET /sales?seller_differs=true), as an oversell is (D-1680).
	SellerDiffers bool       `json:"seller_differs"`
	Lines         []SaleLine `json:"lines"`
	Payments      []Payment  `json:"payments"`
	// Replayed is set on the answer to a sale sent again with the same client_id (the first sale, unchanged).
	Replayed bool `json:"replayed,omitempty"`
}

// SaleLine is a line of a counter sale, as the order priced it.
type SaleLine struct {
	ID             uuid.UUID `json:"id"`
	Position       int       `json:"position"`
	ProductID      uuid.UUID `json:"product_id"`
	SKU            string    `json:"sku"`
	Name           string    `json:"name"`
	Qty            qty.Qty   `json:"qty"`
	UnitPriceMinor int64     `json:"unit_price_minor"`
	DiscountMinor  int64     `json:"discount_minor"`
	LineTotalMinor int64     `json:"line_total_minor"`
	TaxRateBP      int64     `json:"tax_rate_bp"`
	TaxMinor       int64     `json:"tax_minor"`
}

// Payment is money taken at the till (kind payment) or paid back (kind refund). Record-only (D-587).
type Payment struct {
	ID             uuid.UUID   `json:"id"`
	SaleID         uuid.UUID   `json:"sale_id"`
	ReturnID       *uuid.UUID  `json:"return_id,omitempty"`
	RefundOf       *uuid.UUID  `json:"refund_of,omitempty"` // kind refund: the payment it pays back
	SessionID      uuid.UUID   `json:"session_id"`
	RegisterID     uuid.UUID   `json:"register_id"`
	Position       int         `json:"position"`
	Kind           PaymentKind `json:"kind"`
	Method         string      `json:"method" ts:"PosMethod"`
	Currency       string      `json:"currency"`
	AmountMinor    int64       `json:"amount_minor"`
	TenderedMinor  int64       `json:"tendered_minor"`
	Reference      string      `json:"reference"`
	BooksMethod    string      `json:"books_method"`
	BooksRef       string      `json:"books_ref"`
	BooksPaymentID *uuid.UUID  `json:"books_payment_id"`
	CreatedAt      time.Time   `json:"created_at"`
}

// Return is a counter return: a sales return received and refunded at once, and the till's refund.
type Return struct {
	ID            uuid.UUID                     `json:"id"`
	SaleID        uuid.UUID                     `json:"sale_id"`
	RegisterID    uuid.UUID                     `json:"register_id"`
	SessionID     uuid.UUID                     `json:"session_id"`
	BranchID      uuid.UUID                     `json:"branch_id"`
	ClientID      string                        `json:"client_id"`
	SalesReturnID uuid.UUID                     `json:"sales_return_id"`
	ReturnNumber  string                        `json:"return_number"`
	Currency      string                        `json:"currency"`
	RefundMinor   int64                         `json:"refund_minor"`
	RefundMethod  string                        `json:"refund_method" ts:"'cash' | 'merchant_bkash_qr' | 'merchant_card_terminal' | 'merchant_nagad' | 'split'"` // the method it went back by, or "split"
	Refunds       []RefundAmount                `json:"refunds"`                                                                                                 // what went back by each method
	Restock       bool                          `json:"restock"`
	Reason        string                        `json:"reason"`
	Lines         []contracts.CounterReturnLine `json:"lines"`
	CashierID     *uuid.UUID                    `json:"cashier_id"`
	CashierName   string                        `json:"cashier_name"`
	CreatedAt     time.Time                     `json:"created_at"`
	Replayed      bool                          `json:"replayed,omitempty"`
}

// RefundAmount is what a return paid back by one method.
type RefundAmount struct {
	Method      string `json:"method" ts:"PosMethod"`
	AmountMinor int64  `json:"amount_minor"`
}

// CashMovement is cash paid into or out of the till.
type CashMovement struct {
	ID            uuid.UUID  `json:"id"`
	SessionID     uuid.UUID  `json:"session_id"`
	RegisterID    uuid.UUID  `json:"register_id"`
	BranchID      uuid.UUID  `json:"branch_id"`
	Kind          CashKind   `json:"kind"`
	Currency      string     `json:"currency"`
	AmountMinor   int64      `json:"amount_minor"`
	Reason        string     `json:"reason"`
	AccountCode   string     `json:"account_code"`
	EntryID       *uuid.UUID `json:"entry_id"`
	CreatedBy     *uuid.UUID `json:"created_by"`
	CreatedByName string     `json:"created_by_name"`
	CreatedAt     time.Time  `json:"created_at"`
}

// --- errors -----------------------------------------------------------------------------------------------------

var (
	errNoOpenSession   = apperr.Conflict("no_open_session", "open a session on this register first")
	errSessionOpen     = apperr.Conflict("session_open", "this register already has an open session")
	errSessionClosed   = apperr.Conflict("session_closed", "the session is closed")
	errRegisterArchive = apperr.Unprocessable("register_archived", "the register is archived")
	errUnderpaid       = apperr.Unprocessable("underpaid", "the payments do not cover the sale")
	errNoChange        = apperr.Unprocessable("change_without_cash", "only cash gives change: a card or wallet payment cannot exceed what is due")
	errMethodOff       = apperr.Unprocessable("method_unavailable", "this payment method is not taken at this register")
	errRefTaken        = apperr.Conflict("reference_taken",
		"this wallet transaction id is already recorded for another counter sale: check the TrxID on the customer's screen")
	errRefundMethod = apperr.Unprocessable("refund_exceeds_method",
		"a refund goes back the way the customer paid: at most what the sale took by this method")
	errRefundSplit = apperr.Unprocessable("refund_split_mismatch", "the refunds by method must add up to the refund")
	errTillShort   = apperr.Unprocessable("insufficient_cash", "the till does not hold that much cash")
	// an offline sale names its session (B4): a session of another register, or a sale rung up outside the session's
	// time (before it opened, after it closed), is refused and the app holds it for the manager
	errSessionMismatch = apperr.Unprocessable("session_mismatch", "the sale names a session of another register")
	errSoldOutside     = apperr.Unprocessable("sold_outside_session",
		"the sale was rung up outside its session (before it opened or after it closed): the manager records it again in the open session")
	// a till's sale older than max_offline_hours (B4 review): the manager rings it up again in the open session
	errTooOld = apperr.Unprocessable("sold_too_long_ago",
		"the sale was rung up longer ago than a till may keep a sale offline (pos setting max_offline_hours): the manager records it again in the open session")
	errPricedAt   = apperr.Forbidden("priced_at_forbidden", "only a manager (pos.register.manage) prices a sale at an earlier instant")
	errAccountUse = apperr.Unprocessable("account_not_allowed",
		"cash is paid out to an expense or a cash transfer account, and paid in from a cash transfer account (pos setting cash_transfer_account_codes)")
	// the till's account (pos setting till_account_code) must be the one books posts cash sales to (books setting
	// payment_method_accounts.cash), or the cash sales and the till's variance and movements land on two accounts
	errTillAccount = apperr.Conflict("till_account_mismatch",
		"the till's books account (pos setting till_account_code) is not books' account of cash payments (books setting payment_method_accounts.cash): set them to the same account")
)

func fieldErr(field, code, msg string) error {
	return apperr.Invalid("invalid input", apperr.Field(field, code, msg))
}

func clean(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
	}
	return s
}

// validMethods checks a register's payment methods: known, not repeated, at least one.
func validMethods(ms []string) ([]string, error) {
	if len(ms) == 0 {
		return nil, fieldErr("payment_methods", "required", "at least one payment method")
	}
	out := make([]string, 0, len(ms))
	for i, m := range ms {
		m = strings.ToLower(strings.TrimSpace(m))
		if !slices.Contains(Methods, m) {
			return nil, fieldErr(fmt.Sprintf("payment_methods[%d]", i), "invalid", "one of "+strings.Join(Methods, ", "))
		}
		if slices.Contains(out, m) {
			return nil, fieldErr(fmt.Sprintf("payment_methods[%d]", i), "duplicate", "listed twice")
		}
		out = append(out, m)
	}
	return out, nil
}

// --- pure money rules ---------------------------------------------------------------------------------------------

// TenderInput is one payment as the cashier entered it: for cash, what the customer handed over.
type TenderInput struct {
	Method      string `json:"method" ts:"! PosMethod"`
	AmountMinor int64  `json:"amount_minor" ts:"!"`
	Reference   string `json:"reference"` // bKash TrxID, card approval code (required for every method but cash)
}

// Settlement is how the payments of a sale settle its total.
type Settlement struct {
	Applied  []int64 // per payment, what it pays of the total (cash: net of the change)
	Tendered int64   // everything handed over
	Change   int64   // cash given back
}

// settle applies the payments to a total (pure): card and wallet payments count at their face amount and may not
// exceed what is due (they give no change); cash covers the rest and its surplus is the change, taken from the last
// cash payments first. Fewer payments than the total = 422 underpaid; a zero total needs none.
func settle(total int64, ps []TenderInput) (Settlement, error) {
	out := Settlement{Applied: make([]int64, len(ps))}
	var nonCash, cash int64
	for i, p := range ps {
		if p.AmountMinor <= 0 {
			return Settlement{}, fieldErr(fmt.Sprintf("payments[%d].amount_minor", i), "invalid", "a payment is a positive amount")
		}
		out.Tendered += p.AmountMinor
		if p.Method == MethodCash {
			cash += p.AmountMinor
			continue
		}
		nonCash += p.AmountMinor
		out.Applied[i] = p.AmountMinor
	}
	if nonCash > total {
		return Settlement{}, errNoChange.WithMeta("due_minor", total).WithMeta("non_cash_minor", nonCash)
	}
	if nonCash+cash < total {
		return Settlement{}, errUnderpaid.WithMeta("due_minor", total).WithMeta("paid_minor", nonCash+cash)
	}
	out.Change = nonCash + cash - total
	left := out.Change
	for i := len(ps) - 1; i >= 0; i-- {
		if ps[i].Method != MethodCash {
			continue
		}
		give := min(left, ps[i].AmountMinor)
		out.Applied[i] = ps[i].AmountMinor - give
		left -= give
	}
	return out, nil
}

// CashSummary is what a session's cash should be.
type CashSummary struct {
	OpeningFloatMinor int64 `json:"opening_float_minor"`
	CashSalesMinor    int64 `json:"cash_sales_minor"`   // cash applied to sales (after change)
	CashRefundsMinor  int64 `json:"cash_refunds_minor"` // cash paid back on returns
	PaidInMinor       int64 `json:"paid_in_minor"`
	PaidOutMinor      int64 `json:"paid_out_minor"`
	ExpectedMinor     int64 `json:"expected_minor"`
}

// expected computes the cash that should be in the till (pure).
func (c CashSummary) expected() int64 {
	return c.OpeningFloatMinor + c.CashSalesMinor - c.CashRefundsMinor + c.PaidInMinor - c.PaidOutMinor
}

// variance is counted − expected: negative = the till is short.
func variance(counted, expected int64) int64 { return counted - expected }

// soldWithin checks a sale's sold_at against the session it is recorded in (pure): not before the session opened and,
// for a closed session, not after it closed, give or take the till's clock skew. An offline sale replayed late lands in
// its own session or is refused (errSoldOutside); it never lands in the session open now (pos.md §3, B4).
func soldWithin(ss Session, soldAt time.Time, skew time.Duration) error {
	if soldAt.Before(ss.OpenedAt.Add(-skew)) {
		return errSoldOutside.WithMeta("session_id", ss.ID.String()).WithMeta("opened_at", ss.OpenedAt.Format(time.RFC3339))
	}
	if ss.ClosedAt != nil && soldAt.After(ss.ClosedAt.Add(skew)) {
		return errSoldOutside.WithMeta("session_id", ss.ID.String()).WithMeta("closed_at", ss.ClosedAt.Format(time.RFC3339))
	}
	return nil
}

// cashApplied is what the cash payments of a settlement pay of the sale (after the change): the cash it leaves in the
// till.
func cashApplied(ps []TenderInput, st Settlement) int64 {
	var n int64
	for i, p := range ps {
		if p.Method == MethodCash {
			n += st.Applied[i]
		}
	}
	return n
}

// bkashNumber normalises a bKash merchant number to the 11-digit local form (01XXXXXXXXX); "" stays "".
func bkashNumber(s string) (string, error) {
	n := strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(s))
	n = strings.TrimPrefix(strings.TrimPrefix(n, "+"), "88")
	if n == "" {
		return "", nil
	}
	if len(n) != 11 || !strings.HasPrefix(n, "01") || n[2] < '3' || strings.Trim(n, "0123456789") != "" {
		return "", fieldErr("bkash_merchant_number", "invalid", "a Bangladeshi mobile number such as 01712345678")
	}
	return n, nil
}

// receiptWidth checks a receipt paper width (58 or 80 mm; 0 = keep the default 80).
func receiptWidth(mm int) (int, error) {
	switch mm {
	case 0:
		return 80, nil
	case 58, 80:
		return mm, nil
	}
	return 0, fieldErr("receipt_width_mm", "invalid", "58 or 80 (mm)")
}
