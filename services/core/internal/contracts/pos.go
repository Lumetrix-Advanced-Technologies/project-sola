// Owned by module pos. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"

	"github.com/google/uuid"
)

// POSDays is provided by pos (public beta B5, 2026-12-25): a POS day and whether it reconciles. The day is the
// sessions opened on a calendar date of the workspace's time zone (a shift that runs past midnight stays in the day it
// opened, a sale synced late stays in its own session's day). It reconciles when the till's cash plus the wallet and
// card receipts recorded at the counter equal the day's sales less its refunds; the receipts the merchant's own
// statement has confirmed (books' statement import, contracts.PaymentStatements) are counted apart from those still
// awaiting it. Counter payments are record-only (D-587, D-1679): nothing here moves money. Consumed by ops (the
// tenant page). Read-only.
type POSDays interface {
	// POSDay returns the day of date (YYYY-MM-DD; "" = today in the workspace's time zone) for every branch, or for
	// one. A date without sessions answers zeros. 400 validation_failed for a date that is not YYYY-MM-DD.
	POSDay(ctx context.Context, tenantID uuid.UUID, date string, branchID *uuid.UUID) (POSDay, error)
}

// POSDay is one day of a workspace's counters.
type POSDay struct {
	Date     string `json:"date"`
	Timezone string `json:"timezone"` // the IANA zone the date was read in
	Currency string `json:"currency"`
	// StatementsAvailable: books answers which receipts a statement confirmed; false = every non-cash receipt shows as
	// awaiting its statement.
	StatementsAvailable bool            `json:"statements_available"`
	Total               POSDayFigures   `json:"total"`    // every branch below
	Branches            []POSDayFigures `json:"branches"` // the branches with a session that day, by name
}

// POSDayFigures are a day's figures for one branch (BranchID set) or for all of them (the total).
type POSDayFigures struct {
	BranchID     *uuid.UUID `json:"branch_id"`
	BranchName   string     `json:"branch_name"`
	Sessions     int        `json:"sessions"`
	OpenSessions int        `json:"open_sessions"`
	SalesCount   int64      `json:"sales_count"`
	SalesMinor   int64      `json:"sales_minor"` // the sales' totals (VAT included)
	ReturnsCount int64      `json:"returns_count"`
	RefundsMinor int64      `json:"refunds_minor"`
	NetMinor     int64      `json:"net_minor"` // sales − refunds
	// TillCashMinor is the cash the sales left in the tills (after change) less the cash paid back on returns: the
	// float and cash paid in or out are not sales and stay out of it.
	TillCashMinor int64 `json:"till_cash_minor"`
	// RecordedReceiptsMinor is what the wallets and card terminals took (less what they paid back), as the cashiers
	// recorded it.
	RecordedReceiptsMinor int64 `json:"recorded_receipts_minor"`
	// DifferenceMinor = NetMinor − TillCashMinor − RecordedReceiptsMinor; Reconciled when it is 0.
	DifferenceMinor int64 `json:"difference_minor"`
	Reconciled      bool  `json:"reconciled"`
	// ConfirmedMinor / ConfirmedCount: the non-cash receipts a statement line was matched to; Awaiting*: not yet.
	ConfirmedMinor int64 `json:"confirmed_minor"`
	ConfirmedCount int64 `json:"confirmed_count"`
	AwaitingMinor  int64 `json:"awaiting_minor"`
	AwaitingCount  int64 `json:"awaiting_count"`
	// The tills' cash: expected (closed sessions as counted, open ones so far), counted and the variance of the closed
	// sessions (negative = short).
	ExpectedCashMinor int64 `json:"expected_cash_minor"`
	CountedCashMinor  int64 `json:"counted_cash_minor"`
	VarianceMinor     int64 `json:"variance_minor"`
	OversoldSales     int64 `json:"oversold_sales"`
	LateSales         int64 `json:"late_sales"`
	// Methods: one row per counter method used that day (cash, merchant_bkash_qr, merchant_card_terminal,
	// merchant_nagad), by method.
	Methods []POSDayMethod `json:"methods"`
}

// POSDayMethod is what one counter method took and paid back in a day.
type POSDayMethod struct {
	Method         string `json:"method" ts:"PosMethod"`
	Count          int64  `json:"count"` // payments taken (refunds not counted)
	PaymentsMinor  int64  `json:"payments_minor"`
	RefundsMinor   int64  `json:"refunds_minor"`
	NetMinor       int64  `json:"net_minor"`
	ConfirmedMinor int64  `json:"confirmed_minor"` // non-cash: payments a statement line was matched to
	ConfirmedCount int64  `json:"confirmed_count"`
	AwaitingMinor  int64  `json:"awaiting_minor"` // non-cash: payments not matched yet
	AwaitingCount  int64  `json:"awaiting_count"`
}
