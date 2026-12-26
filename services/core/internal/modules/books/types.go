package books

import (
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Company is the books configuration of a legal entity.
type Company struct {
	ID                   uuid.UUID `json:"id"`
	Name                 string    `json:"name"`
	Country              string    `json:"country"`
	BaseCurrency         string    `json:"base_currency"`
	FiscalYearStartMonth int       `json:"fiscal_year_start_month"`
	LockDate             Date      `json:"lock_date" ts:"DateString | null"`
	IsDefault            bool      `json:"is_default"`
	CreatedAt            time.Time `json:"created_at"`
	// Tax registration (country-locked to Country's regime, taxpack): legal name and address for tax documents,
	// the BIN / ABN, and the declared status ("" = undeclared). Edited through PATCH /v1/books/company.
	LegalName string `json:"legal_name"`
	TaxID     string `json:"tax_id"`
	TaxStatus string `json:"tax_status" ts:"'' | 'below_enlistment' | 'enlisted_turnover_tax' | 'not_registered' | 'registered_gst' | 'registered_startup_exempt' | 'registered_vat'"`
	Address   string `json:"address"`
}

// Account is a chart-of-accounts entry.
type Account struct {
	ID           uuid.UUID   `json:"id"`
	CompanyID    uuid.UUID   `json:"company_id"`
	Code         string      `json:"code"`
	Name         string      `json:"name"`
	NameBn       string      `json:"name_bn"`
	Type         AccountType `json:"type"`
	Subtype      string      `json:"subtype"`
	ParentID     *uuid.UUID  `json:"parent_id"`
	Reconcilable bool        `json:"reconcilable"`
	Currency     *string     `json:"currency"`
	Description  string      `json:"description"`
	IsSystem     bool        `json:"is_system"`
	ArchivedAt   *time.Time  `json:"archived_at"`
	CreatedAt    time.Time   `json:"created_at"`
	UpdatedAt    time.Time   `json:"updated_at"`
}

// Journal is a posting journal.
type Journal struct {
	ID               uuid.UUID   `json:"id"`
	Code             string      `json:"code"`
	Name             string      `json:"name"`
	Type             JournalType `json:"type"`
	DefaultAccountID *uuid.UUID  `json:"default_account_id"`
	ArchivedAt       *time.Time  `json:"archived_at"`
}

// Tax is a VAT rate.
type Tax struct {
	ID         uuid.UUID  `json:"id"`
	Code       string     `json:"code"`
	Name       string     `json:"name"`
	NameBn     string     `json:"name_bn"`
	RateBps    int        `json:"rate_bps"`
	Scope      string     `json:"scope" ts:"TaxScope"`
	Inclusive  bool       `json:"inclusive"`
	AccountID  *uuid.UUID `json:"account_id"`
	MushakCode string     `json:"mushak_code"`
	// Country is the ISO country of the regime the code belongs to (always the company's: tax is country-locked).
	Country    string     `json:"country"`
	ArchivedAt *time.Time `json:"archived_at"`
}

// FiscalPeriod is a monthly period.
type FiscalPeriod struct {
	ID         uuid.UUID  `json:"id"`
	FiscalYear int        `json:"fiscal_year"`
	Name       string     `json:"name"`
	StartsOn   Date       `json:"starts_on"`
	EndsOn     Date       `json:"ends_on"`
	LockedAt   *time.Time `json:"locked_at"`
	LockedBy   string     `json:"locked_by"`
	Locked     bool       `json:"locked"`
}

// FXRate is an exchange rate (1 from = rate to).
type FXRate struct {
	ID           uuid.UUID `json:"id"`
	Date         Date      `json:"date"`
	FromCurrency string    `json:"from_currency"`
	ToCurrency   string    `json:"to_currency"`
	Rate         Rate      `json:"rate"`
	Source       string    `json:"source"`
	CreatedAt    time.Time `json:"created_at"`
}

// Entry is a journal entry.
type Entry struct {
	ID           uuid.UUID  `json:"id"`
	CompanyID    uuid.UUID  `json:"company_id"`
	JournalID    uuid.UUID  `json:"journal_id"`
	JournalCode  string     `json:"journal_code"`
	Number       string     `json:"number"`
	Date         Date       `json:"date"`
	Ref          string     `json:"ref"`
	Memo         string     `json:"memo"`
	SourceModule string     `json:"source_module"`
	SourceType   string     `json:"source_type"`
	SourceID     *uuid.UUID `json:"source_id"`
	SourceRef    *string    `json:"source_ref"`
	State        string     `json:"state" ts:"EntryState"`
	ReversalOf   *uuid.UUID `json:"reversal_of"`
	ReversedBy   *uuid.UUID `json:"reversed_by"`
	ReversedAt   *time.Time `json:"reversed_at"`
	Currency     string     `json:"currency"`
	FXRate       Rate       `json:"fx_rate"`
	TotalMinor   int64      `json:"total_minor"`
	CreatedBy    string     `json:"created_by"`
	PostedAt     time.Time  `json:"posted_at"`
	BranchID     uuid.UUID  `json:"branch_id"` // the branch the entry is reported under (stock.branches, beta B1)
	Lines        []Line     `json:"lines,omitempty"`
}

// Line is a journal line (debit/credit in base currency).
type Line struct {
	ID                  uuid.UUID   `json:"id"`
	EntryID             uuid.UUID   `json:"entry_id"`
	LineNo              int         `json:"line_no"`
	AccountID           uuid.UUID   `json:"account_id"`
	AccountCode         string      `json:"account_code"`
	AccountName         string      `json:"account_name"`
	AccountType         AccountType `json:"account_type"`
	ContactID           *uuid.UUID  `json:"contact_id"`
	PartnerName         string      `json:"partner_name"`
	DebitMinor          int64       `json:"debit_minor"`
	CreditMinor         int64       `json:"credit_minor"`
	Currency            string      `json:"currency"`
	AmountCurrencyMinor int64       `json:"amount_currency_minor"`
	TaxID               *uuid.UUID  `json:"tax_id"`
	TaxRole             *string     `json:"tax_role" ts:"'base' | 'tax' | null"`
	Description         string      `json:"description"`
}

// Invoice is a customer invoice, credit note or vendor bill.
type Invoice struct {
	ID              uuid.UUID     `json:"id"`
	CompanyID       uuid.UUID     `json:"company_id"`
	Kind            InvoiceKind   `json:"kind"`
	Number          *string       `json:"number"`
	State           InvoiceState  `json:"state"`
	ContactID       *uuid.UUID    `json:"contact_id"`
	SupplierID      *uuid.UUID    `json:"supplier_id"`
	PartnerName     string        `json:"partner_name"`
	OrderID         *uuid.UUID    `json:"order_id"`
	OrderNumber     string        `json:"order_number"`
	OriginInvoiceID *uuid.UUID    `json:"origin_invoice_id"`
	BranchID        uuid.UUID     `json:"branch_id"` // the branch the invoice and its entry belong to (beta B1)
	IssueDate       Date          `json:"issue_date"`
	DueDate         Date          `json:"due_date"`
	Currency        string        `json:"currency"`
	FXRate          Rate          `json:"fx_rate"`
	TaxInclusive    bool          `json:"tax_inclusive"`
	SubtotalMinor   int64         `json:"subtotal_minor"`
	DiscountMinor   int64         `json:"discount_minor"`
	TaxMinor        int64         `json:"tax_minor"`
	TotalMinor      int64         `json:"total_minor"`
	AmountPaidMinor int64         `json:"amount_paid_minor"`
	AmountDueMinor  int64         `json:"amount_due_minor"`
	Ref             string        `json:"ref"`
	Notes           string        `json:"notes"`
	SourceModule    string        `json:"source_module"`
	SourceRef       *string       `json:"source_ref"`
	EntryID         *uuid.UUID    `json:"entry_id"`
	EntryNumber     string        `json:"entry_number,omitempty"`
	ReceivableAccID *uuid.UUID    `json:"receivable_account_id"`
	PostedAt        *time.Time    `json:"posted_at"`
	CancelledAt     *time.Time    `json:"cancelled_at"`
	CancelReason    string        `json:"cancel_reason"`
	CreatedBy       string        `json:"created_by"`
	CreatedAt       time.Time     `json:"created_at"`
	UpdatedAt       time.Time     `json:"updated_at"`
	Version         int           `json:"version"`
	Lines           []InvoiceLine `json:"lines,omitempty"`
	Allocations     []Allocation  `json:"allocations,omitempty"`
	// TaxRegime / TaxCountry snapshot the regime the document was issued under (frozen once posted); BuyerTaxID
	// is the customer's BIN / ABN for B2B tax invoices.
	TaxRegime  string `json:"tax_regime"`
	TaxCountry string `json:"tax_country"`
	BuyerTaxID string `json:"buyer_tax_id"`
	// TaxDocument is the regime's document view (title, form, issuer/buyer tax ids, per-rate totals); set on
	// single-invoice reads of customer documents.
	TaxDocument *TaxDocument `json:"tax_document,omitempty"`
}

// InvoiceLine is one invoice line.
type InvoiceLine struct {
	ID             uuid.UUID  `json:"id"`
	LineNo         int        `json:"line_no"`
	Kind           string     `json:"kind" ts:"InvoiceLineKind"`
	ProductID      *uuid.UUID `json:"product_id"`
	SKU            string     `json:"sku"`
	Description    string     `json:"description"`
	Qty            qty.Qty    `json:"qty"`
	UnitPriceMinor int64      `json:"unit_price_minor"`
	DiscountMinor  int64      `json:"discount_minor"`
	TaxID          *uuid.UUID `json:"tax_id"`
	TaxCode        string     `json:"tax_code"`
	TaxRateBps     int        `json:"tax_rate_bps"`
	AccountID      uuid.UUID  `json:"account_id"`
	AccountCode    string     `json:"account_code"`
	NetMinor       int64      `json:"net_minor"`
	TaxMinor       int64      `json:"tax_minor"`
	TotalMinor     int64      `json:"total_minor"`
	UnitCostMinor  *int64     `json:"unit_cost_minor"`
}

// Payment is money received or paid.
type Payment struct {
	ID                   uuid.UUID        `json:"id"`
	CompanyID            uuid.UUID        `json:"company_id"`
	Number               string           `json:"number"`
	Direction            PaymentDirection `json:"direction"`
	Method               string           `json:"method" ts:"PaymentMethod"`
	JournalID            uuid.UUID        `json:"journal_id"`
	AccountID            uuid.UUID        `json:"account_id"`
	CounterpartAccountID uuid.UUID        `json:"counterpart_account_id"`
	AmountMinor          int64            `json:"amount_minor"`
	Currency             string           `json:"currency"`
	FXRate               Rate             `json:"fx_rate"` // 1 currency = fx_rate base (the rate the payment was posted at)
	Date                 Date             `json:"date"`
	ContactID            *uuid.UUID       `json:"contact_id"`
	PartnerName          string           `json:"partner_name"`
	OrderID              *uuid.UUID       `json:"order_id"`
	Ref                  string           `json:"ref"`
	Memo                 string           `json:"memo"`
	State                string           `json:"state" ts:"PaymentState"`
	EntryID              uuid.UUID        `json:"entry_id"`
	AmountAllocatedMinor int64            `json:"amount_allocated_minor"`
	AmountRefundedMinor  int64            `json:"amount_refunded_minor"`
	AmountForfeitedMinor int64            `json:"amount_forfeited_minor"`
	AmountUnappliedMinor int64            `json:"amount_unapplied_minor"`
	SourceModule         string           `json:"source_module"`
	SourceRef            *string          `json:"source_ref"`
	RefundOf             *uuid.UUID       `json:"refund_of"`
	HeldForRefund        bool             `json:"held_for_refund" ts:"-"` // an advance shield holds to refund: never applied nor forfeited (BUG-1009)
	StatementRef         string           `json:"statement_ref" ts:"?"`   // what the merchant's statement shows for the money (TrxID, approval code; B5)
	CreatedAt            time.Time        `json:"created_at"`
	Allocations          []Allocation     `json:"allocations,omitempty"`
}

// Allocation settles an invoice with a payment or a credit note.
type Allocation struct {
	ID           uuid.UUID  `json:"id"`
	InvoiceID    uuid.UUID  `json:"invoice_id"`
	PaymentID    *uuid.UUID `json:"payment_id"`
	CreditNoteID *uuid.UUID `json:"credit_note_id"`
	AmountMinor  int64      `json:"amount_minor"`
	EntryID      *uuid.UUID `json:"entry_id"`
	AllocatedAt  time.Time  `json:"allocated_at"`
	ReversedAt   *time.Time `json:"reversed_at"`
	// display helpers (joined)
	InvoiceNumber    string `json:"invoice_number,omitempty"`
	PaymentNumber    string `json:"payment_number,omitempty"`
	CreditNoteNumber string `json:"credit_note_number,omitempty"`
}

// Statement is an imported bank/wallet statement.
type Statement struct {
	ID                   uuid.UUID       `json:"id"`
	JournalID            uuid.UUID       `json:"journal_id"`
	AccountID            uuid.UUID       `json:"account_id"`
	AccountCode          string          `json:"account_code"`
	Name                 string          `json:"name"`
	Date                 Date            `json:"statement_date"`
	Currency             string          `json:"currency"`
	StartingBalanceMinor int64           `json:"starting_balance_minor"`
	EndingBalanceMinor   int64           `json:"ending_balance_minor"`
	LineCount            int             `json:"line_count"`
	ReconciledCount      int             `json:"reconciled_count"`
	Source               string          `json:"source"`
	ImportedBy           string          `json:"imported_by"`
	CreatedAt            time.Time       `json:"created_at"`
	Lines                []StatementLine `json:"lines,omitempty"`
}

// StatementLine is one bank transaction.
type StatementLine struct {
	ID                 uuid.UUID  `json:"id"`
	StatementID        uuid.UUID  `json:"statement_id"`
	LineNo             int        `json:"line_no"`
	Date               Date       `json:"date"`
	AmountMinor        int64      `json:"amount_minor"`
	Ref                string     `json:"ref"`
	Description        string     `json:"description"`
	PartnerName        string     `json:"partner_name"`
	ExternalID         string     `json:"external_id"`
	State              string     `json:"state" ts:"StatementLineState"`
	JournalLineID      *uuid.UUID `json:"journal_line_id"`
	CounterpartEntryID *uuid.UUID `json:"counterpart_entry_id"`
	ReconciledAt       *time.Time `json:"reconciled_at"`
	ReconciledBy       string     `json:"reconciled_by"`
}

// Rejection is a failed posting request.
type Rejection struct {
	ID           uuid.UUID `json:"id"`
	SourceModule string    `json:"source_module"`
	SourceRef    string    `json:"source_ref"`
	Reason       string    `json:"reason" ts:"RejectionReason"`
	Detail       string    `json:"detail"`
	CreatedAt    time.Time `json:"created_at"`
}
