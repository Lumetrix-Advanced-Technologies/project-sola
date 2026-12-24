package pos

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// service holds the pos business logic. Every port of another module is resolved at call time (contract §4 rule 1).
type service struct {
	d  *module.Deps
	st store

	sales    *prometheus.CounterVec
	sessions *prometheus.CounterVec
}

func newService(d *module.Deps) *service {
	s := &service{d: d}
	if d.Metrics != nil {
		s.sales = d.Metrics.Counter(ModuleID, "sales_recorded_total", "Counter sales recorded, by payment mix (single, split) and oversold", "mix", "oversold")
		s.sessions = d.Metrics.Counter(ModuleID, "sessions_closed_total", "POS sessions closed, by variance (none, over, short)", "variance")
	}
	return s
}

func (s *service) now() time.Time { return s.d.Clock.Now() }

func unavailable(what string) error {
	return apperr.Unavailable("dependency_unavailable", what+" is not available: the counter cannot sell without it")
}

func (s *service) branches() (contracts.Branches, error) {
	b, err := ports.Get[contracts.Branches](s.d.Ports)
	if err != nil {
		return nil, unavailable("owlERP Stock (branches)")
	}
	return b, nil
}

func (s *service) orders() (contracts.Orders, error) {
	o, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil {
		return nil, unavailable("owlKEEPER Sales (orders)")
	}
	return o, nil
}

func (s *service) orderReturns() (contracts.OrderReturns, error) {
	o, err := ports.Get[contracts.OrderReturns](s.d.Ports)
	if err != nil {
		return nil, unavailable("owlKEEPER Sales (returns)")
	}
	return o, nil
}

func (s *service) invoicing() (contracts.Invoicing, error) {
	i, err := ports.Get[contracts.Invoicing](s.d.Ports)
	if err != nil {
		return nil, unavailable("owlERP Books (payments)")
	}
	return i, nil
}

func (s *service) refunds() (contracts.PaymentRefunds, error) {
	r, err := ports.Get[contracts.PaymentRefunds](s.d.Ports)
	if err != nil {
		return nil, unavailable("owlERP Books (refunds)")
	}
	return r, nil
}

// checkTill refuses to post against the till while its account (setting till_account_code) is not books' account of
// cash payments (books setting payment_method_accounts.cash): the cash sales are recorded in books under the cash method,
// so the variance, cash movements and late-sale corrections must post to the same account (BUG-1320). Without books, or
// a books that does not say (contracts.MethodAccounts is optional), nothing is posted to compare with.
func (s *service) checkTill(ctx context.Context, tenantID uuid.UUID, cfg Settings) error {
	inv, err := ports.Get[contracts.Invoicing](s.d.Ports)
	if err != nil {
		return nil
	}
	ma, ok := inv.(contracts.MethodAccounts)
	if !ok {
		return nil
	}
	code, err := ma.MethodAccountCode(ctx, tenantID, booksMethod(MethodCash))
	if err != nil {
		return err
	}
	if code != cfg.TillAccountCode {
		return errTillAccount.WithMeta("till_account_code", cfg.TillAccountCode).WithMeta("cash_account_code", code)
	}
	return nil
}

// ledger is optional where only a posting depends on it (a missing books leaves the till's own records whole).
func (s *service) ledger() (contracts.Ledger, bool) {
	l, err := ports.Get[contracts.Ledger](s.d.Ports)
	return l, err == nil
}

// currency is the workspace's operating currency (sessions and sales are in it).
func (s *service) currency(ctx context.Context, tenantID uuid.UUID) string {
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if p, err := ws.Profile(ctx, tenantID); err == nil && p.Currency != "" {
			return strings.ToUpper(p.Currency)
		}
	}
	return money.DefaultCurrency
}

// who is the acting person: their user id (nil for API keys and the seed) and name.
func who(ctx context.Context) (*uuid.UUID, string) {
	p, ok := httpx.PrincipalFrom(ctx)
	if !ok {
		a := audit.ActorFrom(ctx)
		return nil, clean(a.Name, 200)
	}
	var id *uuid.UUID
	if p.UserID != uuid.Nil {
		u := p.UserID
		id = &u
	}
	return id, clean(p.Name, 200)
}

func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ string, subject uuid.UUID, data any) error {
	evt, err := events.New(tenantID, typ, subject.String(), data)
	if err != nil {
		return err
	}
	return s.d.Bus.PublishTx(ctx, tx, evt)
}

// --- registers ------------------------------------------------------------------------------------------------------

// RegisterInput is POST /v1/pos/registers.
type RegisterInput struct {
	BranchID       uuid.UUID `json:"branch_id"`
	Code           string    `json:"code"`
	Name           string    `json:"name"`
	ReceiptHeader  string    `json:"receipt_header"`
	ReceiptFooter  string    `json:"receipt_footer"`
	AllowNegative  bool      `json:"allow_negative"`
	PaymentMethods []string  `json:"payment_methods"` // default cash, merchant_bkash_qr, merchant_card_terminal
	// The merchant's own bKash merchant number and QR text the till shows (B4, record-only), the receipt paper width
	// (58 or 80 mm, default 80) and the optional "Owletly" footer (default off).
	BkashMerchantNumber  string `json:"bkash_merchant_number"`
	BkashQRPayload       string `json:"bkash_qr_payload"`
	ReceiptWidthMM       int    `json:"receipt_width_mm"`
	ReceiptOwletlyFooter bool   `json:"receipt_owletly_footer"`
}

// RegisterPatch is PATCH /v1/pos/registers/{id} (absent fields unchanged).
type RegisterPatch struct {
	Name           *string  `json:"name"`
	ReceiptHeader  *string  `json:"receipt_header"`
	ReceiptFooter  *string  `json:"receipt_footer"`
	AllowNegative  *bool    `json:"allow_negative"`
	PaymentMethods []string `json:"payment_methods"`
	Archived       *bool    `json:"archived"`

	BkashMerchantNumber  *string `json:"bkash_merchant_number"`
	BkashQRPayload       *string `json:"bkash_qr_payload"`
	ReceiptWidthMM       *int    `json:"receipt_width_mm"`
	ReceiptOwletlyFooter *bool   `json:"receipt_owletly_footer"`
}

// qrPayload checks the text of a merchant's bKash QR: at most 1000 characters, nothing that is not printable.
func qrPayload(s string) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) > 1000 || strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "", fieldErr("bkash_qr_payload", "invalid", "the text of your bKash merchant QR (scan it or paste it; at most 1000 characters)")
	}
	return s, nil
}

func (s *service) createRegister(ctx context.Context, tenantID uuid.UUID, in RegisterInput) (Register, error) {
	if in.BranchID == uuid.Nil {
		return Register{}, fieldErr("branch_id", "required", "the register's branch")
	}
	if err := httpx.BranchScopeFrom(ctx).Check(in.BranchID); err != nil {
		return Register{}, err
	}
	code := strings.ToUpper(clean(in.Code, 32))
	if code == "" {
		return Register{}, fieldErr("code", "required", "a short code such as MIR-1")
	}
	name := clean(in.Name, 120)
	if name == "" {
		return Register{}, fieldErr("name", "required", "a name such as Counter 1")
	}
	methods := DefaultMethods
	if in.PaymentMethods != nil {
		var err error
		if methods, err = validMethods(in.PaymentMethods); err != nil {
			return Register{}, err
		}
	}
	number, err := bkashNumber(in.BkashMerchantNumber)
	if err != nil {
		return Register{}, err
	}
	qr, err := qrPayload(in.BkashQRPayload)
	if err != nil {
		return Register{}, err
	}
	width, err := receiptWidth(in.ReceiptWidthMM)
	if err != nil {
		return Register{}, err
	}
	bs, err := s.branches()
	if err != nil {
		return Register{}, err
	}
	b, err := bs.GetBranch(ctx, tenantID, in.BranchID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return Register{}, fieldErr("branch_id", "not_found", "no such branch")
		}
		return Register{}, err
	}
	if b.ArchivedAt != nil {
		return Register{}, contracts.ErrBranchArchived
	}
	if b.DefaultWarehouseID == nil {
		return Register{}, apperr.Unprocessable("branch_without_warehouse", "the branch has no default warehouse to sell from")
	}
	now := s.now()
	r := Register{ID: ids.New(), BranchID: b.ID, WarehouseID: *b.DefaultWarehouseID, Code: code, Name: name,
		ReceiptHeader: clean(in.ReceiptHeader, 500), ReceiptFooter: clean(in.ReceiptFooter, 500), AllowNegative: in.AllowNegative,
		PaymentMethods: methods, BkashMerchantNumber: number, BkashQRPayload: qr, ReceiptWidthMM: width,
		ReceiptOwletlyFooter: in.ReceiptOwletlyFooter, Version: 1, CreatedAt: now, UpdatedAt: now}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.insertRegister(ctx, tx, tenantID, r); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "pos.register.created", Resource: "pos.register", ResourceID: r.ID.String(),
			After: map[string]any{"code": r.Code, "branch_id": r.BranchID, "warehouse_id": r.WarehouseID, "allow_negative": r.AllowNegative,
				"payment_methods": r.PaymentMethods}, At: now})
	})
	return r, err
}

func (s *service) updateRegister(ctx context.Context, tenantID, id uuid.UUID, p RegisterPatch) (Register, error) {
	var r Register
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if r, err = s.st.getRegister(ctx, tx, id, true); err != nil {
			return err
		}
		if err := httpx.BranchScopeFrom(ctx).Check(r.BranchID); err != nil {
			return err
		}
		before := map[string]any{"name": r.Name, "allow_negative": r.AllowNegative, "payment_methods": r.PaymentMethods, "archived": r.ArchivedAt != nil}
		if p.Name != nil {
			if r.Name = clean(*p.Name, 120); r.Name == "" {
				return fieldErr("name", "required", "a name such as Counter 1")
			}
		}
		if p.ReceiptHeader != nil {
			r.ReceiptHeader = clean(*p.ReceiptHeader, 500)
		}
		if p.ReceiptFooter != nil {
			r.ReceiptFooter = clean(*p.ReceiptFooter, 500)
		}
		if p.AllowNegative != nil {
			r.AllowNegative = *p.AllowNegative
		}
		if p.PaymentMethods != nil {
			if r.PaymentMethods, err = validMethods(p.PaymentMethods); err != nil {
				return err
			}
		}
		if p.BkashMerchantNumber != nil {
			if r.BkashMerchantNumber, err = bkashNumber(*p.BkashMerchantNumber); err != nil {
				return err
			}
		}
		if p.BkashQRPayload != nil {
			if r.BkashQRPayload, err = qrPayload(*p.BkashQRPayload); err != nil {
				return err
			}
		}
		if p.ReceiptWidthMM != nil {
			if r.ReceiptWidthMM, err = receiptWidth(*p.ReceiptWidthMM); err != nil {
				return err
			}
		}
		if p.ReceiptOwletlyFooter != nil {
			r.ReceiptOwletlyFooter = *p.ReceiptOwletlyFooter
		}
		now := s.now()
		if p.Archived != nil {
			switch {
			case *p.Archived && r.ArchivedAt == nil:
				if r.OpenSessionID != nil {
					return apperr.Conflict("session_open", "close the register's open session before archiving it")
				}
				r.ArchivedAt = &now
			case !*p.Archived:
				r.ArchivedAt = nil
			}
		}
		r.UpdatedAt = now
		if err := s.st.updateRegister(ctx, tx, r); err != nil {
			return err
		}
		r.Version++
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "pos.register.updated", Resource: "pos.register", ResourceID: r.ID.String(),
			Before: before, After: map[string]any{"name": r.Name, "allow_negative": r.AllowNegative, "payment_methods": r.PaymentMethods,
				"archived": r.ArchivedAt != nil}, At: now})
	})
	return r, err
}

func (s *service) getRegister(ctx context.Context, tenantID, id uuid.UUID) (Register, error) {
	var r Register
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		r, err = s.st.getRegister(ctx, tx, id, false)
		return err
	})
	if err != nil {
		return r, err
	}
	return r, httpx.BranchScopeFrom(ctx).Check(r.BranchID)
}

func (s *service) listRegisters(ctx context.Context, tenantID uuid.UUID, branchID *uuid.UUID, archived bool) ([]Register, error) {
	scope, err := httpx.BranchScopeFrom(ctx).Narrow(branchID)
	if err != nil {
		return nil, err
	}
	var out []Register
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listRegisters(ctx, tx, scope, archived)
		return err
	})
	return out, err
}

// --- sessions -------------------------------------------------------------------------------------------------------

// OpenInput is POST /v1/pos/registers/{id}/sessions.
type OpenInput struct {
	OpeningFloatMinor int64 `json:"opening_float_minor"`
}

func (s *service) openSession(ctx context.Context, tenantID, registerID uuid.UUID, in OpenInput) (Session, error) {
	if in.OpeningFloatMinor < 0 {
		return Session{}, fieldErr("opening_float_minor", "invalid", "the float is zero or more")
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Session{}, err
	}
	cur := s.currency(ctx, tenantID)
	var out Session
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		r, err := s.st.getRegister(ctx, tx, registerID, true)
		if err != nil {
			return err
		}
		if err := httpx.BranchScopeFrom(ctx).Check(r.BranchID); err != nil {
			return err
		}
		if r.ArchivedAt != nil {
			return errRegisterArchive
		}
		if r.OpenSessionID != nil {
			return errSessionOpen.WithMeta("session_id", r.OpenSessionID.String())
		}
		// said at the start of the shift, not at its close; after the register's own checks, so an unknown register or
		// another branch's is 404/403 as anywhere, never a conflict naming the accounts
		if err := s.checkTill(ctx, tenantID, cfg); err != nil {
			return err
		}
		now := s.now()
		by, name := who(ctx)
		out = Session{ID: ids.New(), RegisterID: r.ID, BranchID: r.BranchID, Status: SessionOpen, Currency: cur,
			OpeningFloatMinor: in.OpeningFloatMinor, OpenedBy: by, OpenedByName: name, OpenedAt: now, CreatedAt: now, UpdatedAt: now}
		if err := s.st.insertSession(ctx, tx, tenantID, out); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "pos.session.opened", Resource: "pos.session", ResourceID: out.ID.String(),
			After: map[string]any{"register_id": r.ID, "opening_float_minor": out.OpeningFloatMinor, "currency": cur}, At: now})
	})
	return out, err
}

func (s *service) getSession(ctx context.Context, tenantID, id uuid.UUID) (Session, error) {
	var out Session
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.getSession(ctx, tx, id, false)
		return err
	})
	if err != nil {
		return out, err
	}
	return out, httpx.BranchScopeFrom(ctx).Check(out.BranchID)
}

func (s *service) listSessions(ctx context.Context, tenantID uuid.UUID, branchID, registerID *uuid.UUID, status string, limit int) ([]Session, error) {
	scope, err := httpx.BranchScopeFrom(ctx).Narrow(branchID)
	if err != nil {
		return nil, err
	}
	if status != "" && status != SessionOpen && status != SessionClosed {
		return nil, fieldErr("status", "invalid", "open or closed")
	}
	var out []Session
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listSessions(ctx, tx, sessionFilter{BranchIDs: scope, RegisterID: registerID, Status: status, Limit: limit})
		return err
	})
	return out, err
}

// CloseInput is POST /v1/pos/sessions/{id}/close: the cash counted in the till.
type CloseInput struct {
	CountedCashMinor *int64 `json:"counted_cash_minor"`
	Note             string `json:"note"`
}

// sessionClosedEvent is the pos.session.closed payload (event-catalog §3.19).
type sessionClosedEvent struct {
	SessionID         uuid.UUID  `json:"session_id"`
	RegisterID        uuid.UUID  `json:"register_id"`
	BranchID          uuid.UUID  `json:"branch_id"`
	Currency          string     `json:"currency"`
	OpeningFloatMinor int64      `json:"opening_float_minor"`
	ExpectedCashMinor int64      `json:"expected_cash_minor"`
	CountedCashMinor  int64      `json:"counted_cash_minor"`
	VarianceMinor     int64      `json:"variance_minor"`
	SalesCount        int64      `json:"sales_count"`
	SalesTotalMinor   int64      `json:"sales_total_minor"`
	RefundsMinor      int64      `json:"refunds_minor"`
	OversoldSales     int64      `json:"oversold_sales"`
	VarianceEntryID   *uuid.UUID `json:"variance_entry_id"`
	OpenedAt          time.Time  `json:"opened_at"`
	ClosedAt          time.Time  `json:"closed_at"`
	ClosedBy          *uuid.UUID `json:"closed_by"`
}

// closeSession counts the till: the variance (counted − expected) is posted to books (cash over or short) and the
// session closes; nothing more is sold or refunded in it.
func (s *service) closeSession(ctx context.Context, tenantID, id uuid.UUID, in CloseInput) (Session, error) {
	if in.CountedCashMinor == nil || *in.CountedCashMinor < 0 {
		return Session{}, fieldErr("counted_cash_minor", "required", "the cash counted in the till (zero or more)")
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Session{}, err
	}
	var out Session
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		ss, err := s.st.getSession(tctx, tx, id, true)
		if err != nil {
			return err
		}
		if err := httpx.BranchScopeFrom(ctx).Check(ss.BranchID); err != nil {
			return err
		}
		if ss.Status != SessionOpen {
			out = ss
			return errSessionClosed.WithMeta("session_id", ss.ID.String())
		}
		cash, err := s.st.cashSummary(tctx, tx, ss)
		if err != nil {
			return err
		}
		now := s.now()
		counted, expected := *in.CountedCashMinor, cash.ExpectedMinor
		v := variance(counted, expected)
		by, name := who(ctx)
		ss.Status, ss.ClosedBy, ss.ClosedByName, ss.ClosedAt = SessionClosed, by, name, &now
		ss.ExpectedCashMinor, ss.CountedCashMinor, ss.VarianceMinor = &expected, &counted, &v
		ss.CloseNote, ss.UpdatedAt = clean(in.Note, 1000), now
		if v != 0 {
			if l, ok := s.ledger(); ok {
				if err := s.checkTill(tctx, tenantID, cfg); err != nil {
					return err
				}
				entry, err := s.postVariance(tctx, l, tenantID, cfg, ss, v, now)
				if err != nil {
					return err
				}
				ss.VarianceEntryID = &entry
			}
		}
		if err := s.st.closeSession(tctx, tx, ss); err != nil {
			return err
		}
		n, total, _, _, oversold, err := s.st.salesTotals(tctx, tx, ss.ID)
		if err != nil {
			return err
		}
		_, refunds, err := s.st.returnTotals(tctx, tx, ss.ID)
		if err != nil {
			return err
		}
		if err := s.publish(tctx, tx, tenantID, EventSessionClosed, ss.ID, sessionClosedEvent{SessionID: ss.ID, RegisterID: ss.RegisterID,
			BranchID: ss.BranchID, Currency: ss.Currency, OpeningFloatMinor: ss.OpeningFloatMinor, ExpectedCashMinor: expected,
			CountedCashMinor: counted, VarianceMinor: v, SalesCount: n, SalesTotalMinor: total, RefundsMinor: refunds, OversoldSales: oversold,
			VarianceEntryID: ss.VarianceEntryID, OpenedAt: ss.OpenedAt, ClosedAt: now, ClosedBy: by}); err != nil {
			return err
		}
		if s.sessions != nil {
			s.sessions.WithLabelValues(varianceLabel(v)).Inc()
		}
		out = ss
		return s.d.Audit.Record(tctx, tx, audit.Entry{Action: EventSessionClosed, Resource: "pos.session", ResourceID: ss.ID.String(),
			After: map[string]any{"expected_cash_minor": expected, "counted_cash_minor": counted, "variance_minor": v}, At: now})
	})
	return out, err
}

func varianceLabel(v int64) string {
	switch {
	case v > 0:
		return "over"
	case v < 0:
		return "short"
	}
	return "none"
}

// postVariance posts a session's cash over (Dr till / Cr variance) or short (Dr variance / Cr till), idempotently per
// session, under the register's branch.
func (s *service) postVariance(ctx context.Context, l contracts.Ledger, tenantID uuid.UUID, cfg Settings, ss Session, v int64,
	at time.Time) (uuid.UUID, error) {
	amt := money.New(abs(v), ss.Currency)
	till := contracts.JournalLine{AccountCode: cfg.TillAccountCode, Memo: "till " + varianceLabel(v)}
	diff := contracts.JournalLine{AccountCode: cfg.VarianceAccountCode, Memo: "cash " + varianceLabel(v) + " at the close"}
	if v > 0 {
		till.Debit, diff.Credit = amt, amt
	} else {
		diff.Debit, till.Credit = amt, amt
	}
	branch := ss.BranchID
	return l.Post(ctx, tenantID, contracts.JournalEntryInput{Date: at, Memo: "owlERP POS: cash " + varianceLabel(v) + " at the close of a session",
		SourceModule: ModuleID, SourceRef: "pos:session:" + ss.ID.String() + ":variance", Currency: ss.Currency,
		Lines: []contracts.JournalLine{till, diff}, BranchID: &branch})
}

func abs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// --- cash movements -------------------------------------------------------------------------------------------------

// MovementInput is POST /v1/pos/sessions/{id}/cash-movements.
type MovementInput struct {
	Kind        string `json:"kind"` // in | out
	AmountMinor int64  `json:"amount_minor"`
	Reason      string `json:"reason"`
	// AccountCode posts the movement to books against this account (paid out for an expense: Dr it / Cr till; paid
	// in from elsewhere: Dr till / Cr it). "" = money moved within the shop's cash in hand (the safe), not posted.
	// Paid out: an expense account or one of the setting cash_transfer_account_codes; paid in: one of those only
	// (422 account_not_allowed otherwise: the counter posts no revenue, equity or receivable).
	AccountCode string `json:"account_code"`
}

func (s *service) addMovement(ctx context.Context, tenantID, sessionID uuid.UUID, in MovementInput) (CashMovement, error) {
	if in.Kind != CashIn && in.Kind != CashOut {
		return CashMovement{}, fieldErr("kind", "invalid", "in or out")
	}
	if in.AmountMinor <= 0 {
		return CashMovement{}, fieldErr("amount_minor", "invalid", "a positive amount")
	}
	reason := clean(in.Reason, 200)
	if reason == "" {
		return CashMovement{}, fieldErr("reason", "required", "why the cash moved")
	}
	code := clean(in.AccountCode, 20)
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return CashMovement{}, err
	}
	var out CashMovement
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(ctx, tx)
		ss, err := s.st.getSession(tctx, tx, sessionID, true)
		if err != nil {
			return err
		}
		if err := httpx.BranchScopeFrom(ctx).Check(ss.BranchID); err != nil {
			return err
		}
		if ss.Status != SessionOpen {
			return errSessionClosed.WithMeta("session_id", ss.ID.String())
		}
		now := s.now()
		by, name := who(ctx)
		out = CashMovement{ID: ids.New(), SessionID: ss.ID, RegisterID: ss.RegisterID, BranchID: ss.BranchID, Kind: in.Kind,
			Currency: ss.Currency, AmountMinor: in.AmountMinor, Reason: reason, AccountCode: code, CreatedBy: by, CreatedByName: name, CreatedAt: now}
		if out.Kind == CashOut {
			cash, err := s.st.cashSummary(tctx, tx, ss)
			if err != nil {
				return err
			}
			if in.AmountMinor > cash.ExpectedMinor {
				return apperr.Unprocessable("insufficient_cash", "the till does not hold that much cash").WithMeta("expected_cash_minor", cash.ExpectedMinor)
			}
		}
		if code != "" {
			l, ok := s.ledger()
			if !ok {
				return unavailable("owlERP Books (ledger)")
			}
			acc, err := l.AccountByCode(tctx, tenantID, code)
			if err != nil {
				if apperr.IsNotFound(err) {
					return fieldErr("account_code", "not_found", "no such account in the chart")
				}
				return err
			}
			if !movementAccountAllowed(cfg, in.Kind, acc) {
				return errAccountUse.WithMeta("field", "account_code").WithMeta("account_type", acc.Type)
			}
			if err := s.checkTill(tctx, tenantID, cfg); err != nil {
				return err
			}
			amt := money.New(in.AmountMinor, ss.Currency)
			till, other := contracts.JournalLine{AccountCode: cfg.TillAccountCode, Memo: reason}, contracts.JournalLine{AccountCode: code, Memo: reason}
			if out.Kind == CashIn {
				till.Debit, other.Credit = amt, amt
			} else {
				other.Debit, till.Credit = amt, amt
			}
			branch := ss.BranchID
			entry, err := l.Post(tctx, tenantID, contracts.JournalEntryInput{Date: now, Memo: "owlERP POS: cash paid " + in.Kind + ": " + reason,
				SourceModule: ModuleID, SourceRef: "pos:cash:" + out.ID.String(), Currency: ss.Currency, Lines: []contracts.JournalLine{till, other},
				BranchID: &branch})
			if err != nil {
				return err
			}
			out.EntryID = &entry
		}
		if err := s.st.insertMovement(tctx, tx, tenantID, out); err != nil {
			return err
		}
		return s.d.Audit.Record(tctx, tx, audit.Entry{Action: "pos.cash.paid_" + in.Kind, Resource: "pos.session", ResourceID: ss.ID.String(),
			After: map[string]any{"amount_minor": out.AmountMinor, "reason": reason, "account_code": code}, At: now})
	})
	return out, err
}

// movementAccountAllowed is the allow-list of a posted cash movement (pure): never the till itself, nor an inactive
// account; paid out to an expense or a cash transfer account (setting cash_transfer_account_codes), paid in from a
// cash transfer account only.
func movementAccountAllowed(cfg Settings, kind string, acc contracts.Account) bool {
	if !acc.Active || acc.Code == cfg.TillAccountCode {
		return false
	}
	if slices.Contains(cfg.CashTransferAccountCodes, acc.Code) {
		return true
	}
	return kind == CashOut && acc.Type == contracts.AccountExpense
}

func (s *service) listMovements(ctx context.Context, tenantID, sessionID uuid.UUID) ([]CashMovement, error) {
	if _, err := s.getSession(ctx, tenantID, sessionID); err != nil {
		return nil, err
	}
	var out []CashMovement
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listMovements(ctx, tx, sessionID)
		return err
	})
	return out, err
}

// --- report ---------------------------------------------------------------------------------------------------------

// SessionReport is GET /v1/pos/sessions/{id}/report: the shift's sales, payments by method, returns and the cash.
type SessionReport struct {
	Session          Session        `json:"session"`
	SalesCount       int64          `json:"sales_count"`
	SalesTotalMinor  int64          `json:"sales_total_minor"`
	TaxTotalMinor    int64          `json:"tax_total_minor"`
	DiscountMinor    int64          `json:"discount_minor"`
	OversoldSales    int64          `json:"oversold_sales"` // sold past the stock: for the manager (D-1680)
	LateSales        int64          `json:"late_sales"`     // replayed after the session closed (B4): the cash was restated
	ReturnsCount     int64          `json:"returns_count"`
	RefundsMinor     int64          `json:"refunds_minor"`
	ByMethod         []MethodTotal  `json:"by_method"`
	Cash             CashSummary    `json:"cash"`
	CountedCashMinor *int64         `json:"counted_cash_minor"`
	VarianceMinor    *int64         `json:"variance_minor"`
	Movements        []CashMovement `json:"cash_movements"`
}

func (s *service) report(ctx context.Context, tenantID, sessionID uuid.UUID) (SessionReport, error) {
	var out SessionReport
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		ss, err := s.st.getSession(ctx, tx, sessionID, false)
		if err != nil {
			return err
		}
		if err := httpx.BranchScopeFrom(ctx).Check(ss.BranchID); err != nil {
			return err
		}
		out.Session = ss
		if out.SalesCount, out.SalesTotalMinor, out.TaxTotalMinor, out.DiscountMinor, out.OversoldSales, err = s.st.salesTotals(ctx, tx, ss.ID); err != nil {
			return err
		}
		if out.LateSales, err = s.st.lateSales(ctx, tx, ss.ID); err != nil {
			return err
		}
		if out.ReturnsCount, out.RefundsMinor, err = s.st.returnTotals(ctx, tx, ss.ID); err != nil {
			return err
		}
		if out.ByMethod, err = s.st.methodTotals(ctx, tx, ss.ID); err != nil {
			return err
		}
		if out.Cash, err = s.st.cashSummary(ctx, tx, ss); err != nil {
			return err
		}
		if ss.Status == SessionClosed { // the figures as counted at the close
			out.Cash.ExpectedMinor = *ss.ExpectedCashMinor
		}
		out.CountedCashMinor, out.VarianceMinor = ss.CountedCashMinor, ss.VarianceMinor
		out.Movements, err = s.st.listMovements(ctx, tx, ss.ID)
		return err
	})
	return out, err
}
