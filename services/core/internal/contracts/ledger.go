// Owned by module books. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// JournalEntryID identifies a posted journal entry.
type JournalEntryID = uuid.UUID

// Account types.
const (
	AccountAsset     = "asset"
	AccountLiability = "liability"
	AccountEquity    = "equity"
	AccountIncome    = "income"
	AccountExpense   = "expense"
)

// Account is a chart-of-accounts entry.
type Account struct {
	ID       uuid.UUID `json:"id"`
	Code     string    `json:"code"` // e.g. "1100"
	Name     string    `json:"name"`
	Type     string    `json:"type"`
	Currency string    `json:"currency"`
	Active   bool      `json:"active"`
}

// JournalLine is one debit or credit. Exactly one of Debit/Credit is non-zero.
type JournalLine struct {
	AccountCode string       `json:"account_code"`
	Debit       money.Amount `json:"debit"`
	Credit      money.Amount `json:"credit"`
	Memo        string       `json:"memo,omitempty"`
	PartnerID   *uuid.UUID   `json:"partner_id,omitempty"` // crm contact, for receivables/payables
	TaxCode     string       `json:"tax_code,omitempty"`
}

// JournalEntryInput is a balanced entry to post. SourceModule+SourceRef make
// posting idempotent: posting the same source twice returns the first entry.
type JournalEntryInput struct {
	Date         time.Time     `json:"date"` // accounting date (Dhaka calendar day of this instant)
	Memo         string        `json:"memo"`
	SourceModule string        `json:"source_module"` // "sales", "shield", ...
	SourceRef    string        `json:"source_ref"`    // e.g. "order:<id>:dispatched"
	Currency     string        `json:"currency"`
	Lines        []JournalLine `json:"lines"`
	// BranchID is the branch the entry is reported under (contracts.Branches); nil = the workspace's default
	// branch. Additive 2026-12-23 (public beta, track B1).
	BranchID *uuid.UUID `json:"branch_id,omitempty"`
}

// ErrUnbalanced is the sentinel for entries whose debits ≠ credits (422).
var ErrUnbalanced = apperr.Unprocessable("unbalanced_entry", "journal entry debits and credits differ")

// Validate checks structure and balance (books re-validates on Post).
func (in JournalEntryInput) Validate() error {
	var fes []apperr.FieldError
	if strings.TrimSpace(in.SourceModule) == "" || strings.TrimSpace(in.SourceRef) == "" {
		fes = append(fes, apperr.Field("source_ref", "required", "source_module and source_ref are required (idempotency)"))
	}
	if len(in.Lines) < 2 {
		fes = append(fes, apperr.Field("lines", "too_few", "an entry needs at least two lines"))
	}
	cur := strings.ToUpper(in.Currency)
	if cur == "" {
		cur = money.DefaultCurrency
	}
	debit, credit := money.Zero(cur), money.Zero(cur)
	for i, l := range in.Lines {
		f := fmt.Sprintf("lines[%d]", i)
		if strings.TrimSpace(l.AccountCode) == "" {
			fes = append(fes, apperr.Field(f+".account_code", "required", "account code is required"))
		}
		if l.Debit.IsNegative() || l.Credit.IsNegative() {
			fes = append(fes, apperr.Field(f, "negative", "amounts must be positive"))
			continue
		}
		if l.Debit.IsZero() == l.Credit.IsZero() {
			fes = append(fes, apperr.Field(f, "one_side", "exactly one of debit/credit must be non-zero"))
			continue
		}
		var err error
		if !l.Debit.IsZero() {
			debit, err = debit.Add(l.Debit)
		} else {
			credit, err = credit.Add(l.Credit)
		}
		if err != nil {
			fes = append(fes, apperr.Field(f, "currency_mismatch", err.Error()))
		}
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid journal entry", fes...)
	}
	if !debit.Equal(credit) {
		return ErrUnbalanced.WithMessage("debits %s ≠ credits %s", debit, credit)
	}
	return nil
}

// AccountBalance is an account's balance at the end of a day, in the company's base currency and the
// account's natural sign (assets/expenses: debit − credit; liabilities/equity/income: credit − debit).
type AccountBalance struct {
	Account Account      `json:"account"`
	AsOf    time.Time    `json:"as_of"` // the Dhaka calendar day the balance is taken at (end of day)
	Debit   money.Amount `json:"debit"`
	Credit  money.Amount `json:"credit"`
	Balance money.Amount `json:"balance"`
}

// Ledger is provided by books.
//
// Posting rules (books, kb/architecture/modules/books.md §3): Post is idempotent on (SourceModule, SourceRef);
// it validates balance, account existence and the period lock (an automated posting dated in a locked period
// moves to the first open day unless the tenant's books setting late_posting_policy = "reject"), returns the
// entry id and emits books.journal_entry.posted in the same transaction. When ctx carries a database
// transaction (db.WithTx) for the same tenant, the posting joins it.
type Ledger interface {
	// Post validates (must balance) and posts an immutable entry.
	Post(ctx context.Context, tenantID uuid.UUID, in JournalEntryInput) (JournalEntryID, error)
	AccountByCode(ctx context.Context, tenantID uuid.UUID, code string) (Account, error)

	// ReverseEntry posts the mirror of an entry this caller's module posted (debits ↔ credits, original base
	// amounts) and marks the original reversed; idempotent (a second call returns the same reversal id).
	// Entries owned by books documents (invoices, payments) cannot be reversed this way (409).
	// Added 2026-11-19 by books (additive).
	ReverseEntry(ctx context.Context, tenantID uuid.UUID, entryID JournalEntryID, reason string) (JournalEntryID, error)
	// EntryBySource returns the entry posted for (sourceModule, sourceRef) — false when none.
	// Added 2026-11-19 by books (additive).
	EntryBySource(ctx context.Context, tenantID uuid.UUID, sourceModule, sourceRef string) (JournalEntryID, bool, error)
	// BalanceOf returns an account's balance at the end of asOf (Dhaka calendar day).
	// Added 2026-11-19 by books (additive; pulse / dashboards).
	BalanceOf(ctx context.Context, tenantID uuid.UUID, code string, asOf time.Time) (AccountBalance, error)

	// EnsureAccount returns the account with spec.Code, creating it from spec when the chart has none (idempotent;
	// an existing account is returned unchanged, whatever spec says). Used for per-connection clearing accounts
	// (connect, ADR-0025 §2). Added 2026-12-04 by books (additive).
	EnsureAccount(ctx context.Context, tenantID uuid.UUID, spec AccountSpec) (Account, error)
}

// AccountSpec describes an account to create (Ledger.EnsureAccount).
type AccountSpec struct {
	Code         string `json:"code"`                  // e.g. "1158.0003"
	Name         string `json:"name"`                  // e.g. "Daraz clearing — Dhaka Threads"
	Type         string `json:"type"`                  // Account* constant
	Subtype      string `json:"subtype,omitempty"`     // e.g. "platform_clearing"
	ParentCode   string `json:"parent_code,omitempty"` // must exist (EnsureAccount it first)
	Reconcilable bool   `json:"reconcilable"`
}
