package pos

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// store is the SQL of schema pos. Every query runs in a tenant transaction (forced RLS).
type store struct{}

func isUnique(err error, constraint string) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505" && (constraint == "" || pe.ConstraintName == constraint)
}

// --- registers ------------------------------------------------------------------------------------------------------

const registerCols = `r.id, r.branch_id, r.warehouse_id, r.code, r.name, r.receipt_header, r.receipt_footer, r.allow_negative,
	r.payment_methods, r.bkash_merchant_number, r.bkash_qr_payload, r.receipt_width_mm, r.receipt_owletly_footer, r.version,
	r.created_at, r.updated_at, r.archived_at, r.next_sale_no,
	(SELECT s.id FROM pos.sessions s WHERE s.register_id = r.id AND s.status = 'open')`

func scanRegister(row pgx.Row) (Register, error) {
	var r Register
	err := row.Scan(&r.ID, &r.BranchID, &r.WarehouseID, &r.Code, &r.Name, &r.ReceiptHeader, &r.ReceiptFooter, &r.AllowNegative,
		&r.PaymentMethods, &r.BkashMerchantNumber, &r.BkashQRPayload, &r.ReceiptWidthMM, &r.ReceiptOwletlyFooter, &r.Version, &r.CreatedAt, &r.UpdatedAt, &r.ArchivedAt, &r.nextSaleNo, &r.OpenSessionID)
	return r, err
}

func (store) insertRegister(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r Register) error {
	_, err := tx.Exec(ctx, `INSERT INTO pos.registers (id, tenant_id, branch_id, warehouse_id, code, name, receipt_header, receipt_footer,
		allow_negative, payment_methods, bkash_merchant_number, bkash_qr_payload, receipt_width_mm, receipt_owletly_footer, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$15)`,
		r.ID, tenantID, r.BranchID, r.WarehouseID, r.Code, r.Name, r.ReceiptHeader, r.ReceiptFooter, r.AllowNegative, r.PaymentMethods,
		r.BkashMerchantNumber, r.BkashQRPayload, r.ReceiptWidthMM, r.ReceiptOwletlyFooter, r.CreatedAt)
	if isUnique(err, "registers_tenant_code_uq") {
		return apperr.Conflict("register_code_taken", "a register with this code exists").WithMeta("code", r.Code)
	}
	return err
}

func (store) getRegister(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Register, error) {
	q := `SELECT ` + registerCols + ` FROM pos.registers r WHERE r.id = $1`
	if forUpdate {
		q += ` FOR UPDATE OF r`
	}
	r, err := scanRegister(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, apperr.NotFound("register", id)
	}
	return r, err
}

func (store) listRegisters(ctx context.Context, tx pgx.Tx, branchIDs []uuid.UUID, archived bool) ([]Register, error) {
	q := `SELECT ` + registerCols + ` FROM pos.registers r WHERE ($1::uuid[] IS NULL OR r.branch_id = ANY($1)) AND ($2 OR r.archived_at IS NULL)
		ORDER BY r.code, r.id`
	rows, err := tx.Query(ctx, q, branchIDs, archived)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Register{}
	for rows.Next() {
		r, err := scanRegister(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (store) updateRegister(ctx context.Context, tx pgx.Tx, r Register) error {
	_, err := tx.Exec(ctx, `UPDATE pos.registers SET name = $2, receipt_header = $3, receipt_footer = $4, allow_negative = $5,
		payment_methods = $6, archived_at = $7, updated_at = $8, bkash_merchant_number = $9, bkash_qr_payload = $10, receipt_width_mm = $11,
		receipt_owletly_footer = $12, version = version + 1 WHERE id = $1`,
		r.ID, r.Name, r.ReceiptHeader, r.ReceiptFooter, r.AllowNegative, r.PaymentMethods, r.ArchivedAt, r.UpdatedAt,
		r.BkashMerchantNumber, r.BkashQRPayload, r.ReceiptWidthMM, r.ReceiptOwletlyFooter)
	return err
}

// takeSaleNo returns the register's next receipt number and moves it on (the register row is locked by the caller).
func (store) takeSaleNo(ctx context.Context, tx pgx.Tx, registerID uuid.UUID) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `UPDATE pos.registers SET next_sale_no = next_sale_no + 1 WHERE id = $1 RETURNING next_sale_no - 1`,
		registerID).Scan(&n)
	return n, err
}

// --- sessions -------------------------------------------------------------------------------------------------------

const sessionCols = `id, register_id, branch_id, status, currency, opening_float_minor, opened_by, opened_by_name, opened_at,
	closed_by, closed_by_name, closed_at, expected_cash_minor, counted_cash_minor, variance_minor, close_note, variance_entry_id,
	created_at, updated_at`

func scanSession(row pgx.Row) (Session, error) {
	var s Session
	err := row.Scan(&s.ID, &s.RegisterID, &s.BranchID, &s.Status, &s.Currency, &s.OpeningFloatMinor, &s.OpenedBy, &s.OpenedByName,
		&s.OpenedAt, &s.ClosedBy, &s.ClosedByName, &s.ClosedAt, &s.ExpectedCashMinor, &s.CountedCashMinor, &s.VarianceMinor,
		&s.CloseNote, &s.VarianceEntryID, &s.CreatedAt, &s.UpdatedAt)
	return s, err
}

func (store) insertSession(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, s Session) error {
	_, err := tx.Exec(ctx, `INSERT INTO pos.sessions (id, tenant_id, register_id, branch_id, status, currency, opening_float_minor,
		opened_by, opened_by_name, opened_at, created_at, updated_at) VALUES ($1,$2,$3,$4,'open',$5,$6,$7,$8,$9,$9,$9)`,
		s.ID, tenantID, s.RegisterID, s.BranchID, s.Currency, s.OpeningFloatMinor, s.OpenedBy, s.OpenedByName, s.OpenedAt)
	if isUnique(err, "sessions_one_open_uq") {
		return errSessionOpen
	}
	return err
}

func (store) getSession(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Session, error) {
	q := `SELECT ` + sessionCols + ` FROM pos.sessions WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	s, err := scanSession(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, apperr.NotFound("session", id)
	}
	return s, err
}

// openSession returns the register's open session, locked (errNoOpenSession when none).
func (store) openSession(ctx context.Context, tx pgx.Tx, registerID uuid.UUID) (Session, error) {
	s, err := scanSession(tx.QueryRow(ctx, `SELECT `+sessionCols+` FROM pos.sessions WHERE register_id = $1 AND status = 'open' FOR UPDATE`,
		registerID))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, errNoOpenSession.WithMeta("register_id", registerID.String())
	}
	return s, err
}

type sessionFilter struct {
	BranchIDs  []uuid.UUID
	RegisterID *uuid.UUID
	Status     string
	Limit      int
}

func (store) listSessions(ctx context.Context, tx pgx.Tx, f sessionFilter) ([]Session, error) {
	rows, err := tx.Query(ctx, `SELECT `+sessionCols+` FROM pos.sessions WHERE ($1::uuid[] IS NULL OR branch_id = ANY($1))
		AND ($2::uuid IS NULL OR register_id = $2) AND ($3 = '' OR status = $3) ORDER BY opened_at DESC, id DESC LIMIT $4`,
		f.BranchIDs, f.RegisterID, f.Status, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (store) closeSession(ctx context.Context, tx pgx.Tx, s Session) error {
	_, err := tx.Exec(ctx, `UPDATE pos.sessions SET status = 'closed', closed_by = $2, closed_by_name = $3, closed_at = $4,
		expected_cash_minor = $5, counted_cash_minor = $6, variance_minor = $7, close_note = $8, variance_entry_id = $9, updated_at = $4
		WHERE id = $1`, s.ID, s.ClosedBy, s.ClosedByName, s.ClosedAt, s.ExpectedCashMinor, s.CountedCashMinor, s.VarianceMinor,
		s.CloseNote, s.VarianceEntryID)
	return err
}

// cashSummary sums a session's cash: cash applied to sales, cash paid back, cash moved in and out.
func (store) cashSummary(ctx context.Context, tx pgx.Tx, s Session) (CashSummary, error) {
	c := CashSummary{OpeningFloatMinor: s.OpeningFloatMinor}
	err := tx.QueryRow(ctx, `SELECT
		coalesce((SELECT sum(amount_minor) FROM pos.payments WHERE session_id = $1 AND method = 'cash' AND kind = 'payment'), 0),
		coalesce((SELECT sum(amount_minor) FROM pos.payments WHERE session_id = $1 AND method = 'cash' AND kind = 'refund'), 0),
		coalesce((SELECT sum(amount_minor) FROM pos.cash_movements WHERE session_id = $1 AND kind = 'in'), 0),
		coalesce((SELECT sum(amount_minor) FROM pos.cash_movements WHERE session_id = $1 AND kind = 'out'), 0)`, s.ID).
		Scan(&c.CashSalesMinor, &c.CashRefundsMinor, &c.PaidInMinor, &c.PaidOutMinor)
	c.ExpectedMinor = c.expected()
	return c, err
}

// daySessions reads the sessions opened in [from, to) of the branches given (nil: every branch) with their sales,
// returns and the cash their tills should hold (the POS day, B5).
func (store) daySessions(ctx context.Context, tx pgx.Tx, from, to time.Time, branchIDs []uuid.UUID) ([]daySession, error) {
	rows, err := tx.Query(ctx, `SELECT s.id, s.branch_id, s.status = 'open',
		coalesce(sa.n, 0), coalesce(sa.total, 0), coalesce(sa.oversold, 0), coalesce(sa.late, 0),
		coalesce(r.n, 0), coalesce(r.refunds, 0),
		CASE WHEN s.status = 'closed' THEN s.expected_cash_minor
		     ELSE s.opening_float_minor + coalesce(c.taken, 0) - coalesce(c.paid_back, 0) + coalesce(m.paid_in, 0) - coalesce(m.paid_out, 0) END,
		coalesce(s.counted_cash_minor, 0), coalesce(s.variance_minor, 0)
		FROM pos.sessions s
		LEFT JOIN LATERAL (SELECT count(*) AS n, sum(total_minor) AS total, count(*) FILTER (WHERE oversold) AS oversold,
			count(*) FILTER (WHERE late) AS late FROM pos.sales WHERE session_id = s.id) sa ON true
		LEFT JOIN LATERAL (SELECT count(*) AS n, sum(refund_minor) AS refunds FROM pos.returns WHERE session_id = s.id) r ON true
		LEFT JOIN LATERAL (SELECT sum(amount_minor) FILTER (WHERE kind = 'payment') AS taken, sum(amount_minor) FILTER (WHERE kind = 'refund') AS paid_back
			FROM pos.payments WHERE session_id = s.id AND method = 'cash') c ON true
		LEFT JOIN LATERAL (SELECT sum(amount_minor) FILTER (WHERE kind = 'in') AS paid_in, sum(amount_minor) FILTER (WHERE kind = 'out') AS paid_out
			FROM pos.cash_movements WHERE session_id = s.id) m ON true
		WHERE s.opened_at >= $1 AND s.opened_at < $2 AND ($3::uuid[] IS NULL OR s.branch_id = ANY($3))
		ORDER BY s.opened_at, s.id`, from, to, branchIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []daySession
	for rows.Next() {
		var d daySession
		if err := rows.Scan(&d.ID, &d.BranchID, &d.Open, &d.SalesCount, &d.SalesMinor, &d.Oversold, &d.Late, &d.ReturnsCount, &d.RefundMinor,
			&d.ExpectedCash, &d.CountedCash, &d.Variance); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// dayPayments reads the payments and refunds of the sessions given.
func (store) dayPayments(ctx context.Context, tx pgx.Tx, sessionIDs []uuid.UUID) ([]dayPayment, error) {
	rows, err := tx.Query(ctx, `SELECT session_id, method, kind, amount_minor, books_payment_id FROM pos.payments
		WHERE session_id = ANY($1) ORDER BY created_at, id`, sessionIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []dayPayment
	for rows.Next() {
		var p dayPayment
		if err := rows.Scan(&p.SessionID, &p.Method, &p.Kind, &p.AmountMinor, &p.BooksPaymentID); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// MethodTotal is what a session took and paid back by one method.
type MethodTotal struct {
	Method        string `json:"method"`
	PaymentsMinor int64  `json:"payments_minor"`
	RefundsMinor  int64  `json:"refunds_minor"`
	NetMinor      int64  `json:"net_minor"`
	Count         int64  `json:"count"`        // the payments taken by the method (refunds are RefundCount: BUG-1345)
	RefundCount   int64  `json:"refund_count"` // the refunds paid back by the method
}

func (store) methodTotals(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID) ([]MethodTotal, error) {
	rows, err := tx.Query(ctx, `SELECT method,
		coalesce(sum(amount_minor) FILTER (WHERE kind = 'payment'), 0), coalesce(sum(amount_minor) FILTER (WHERE kind = 'refund'), 0),
		count(*) FILTER (WHERE kind = 'payment'), count(*) FILTER (WHERE kind = 'refund')
		FROM pos.payments WHERE session_id = $1 GROUP BY method ORDER BY method`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MethodTotal{}
	for rows.Next() {
		var m MethodTotal
		if err := rows.Scan(&m.Method, &m.PaymentsMinor, &m.RefundsMinor, &m.Count, &m.RefundCount); err != nil {
			return nil, err
		}
		m.NetMinor = m.PaymentsMinor - m.RefundsMinor
		out = append(out, m)
	}
	return out, rows.Err()
}

// salesTotals sums a session's sales.
func (store) salesTotals(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID) (count, total, tax, discount, oversold int64, err error) {
	err = tx.QueryRow(ctx, `SELECT count(*), coalesce(sum(total_minor), 0), coalesce(sum(tax_minor), 0), coalesce(sum(discount_minor), 0),
		count(*) FILTER (WHERE oversold) FROM pos.sales WHERE session_id = $1`, sessionID).Scan(&count, &total, &tax, &discount, &oversold)
	return
}

// lateSales counts a session's sales replayed after it closed.
func (store) lateSales(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, `SELECT count(*) FROM pos.sales WHERE session_id = $1 AND late`, sessionID).Scan(&n)
	return n, err
}

// restateSession writes a closed session's expected cash and variance again (a late sale, B4).
func (store) restateSession(ctx context.Context, tx pgx.Tx, s Session) error {
	_, err := tx.Exec(ctx, `UPDATE pos.sessions SET expected_cash_minor = $2, variance_minor = $3, updated_at = $4 WHERE id = $1`,
		s.ID, s.ExpectedCashMinor, s.VarianceMinor, s.UpdatedAt)
	return err
}

func (store) returnTotals(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID) (count, refunds int64, err error) {
	err = tx.QueryRow(ctx, `SELECT count(*), coalesce(sum(refund_minor), 0) FROM pos.returns WHERE session_id = $1`, sessionID).
		Scan(&count, &refunds)
	return
}

// --- sales ----------------------------------------------------------------------------------------------------------

const saleCols = `id, register_id, session_id, branch_id, warehouse_id, client_id, number, order_id, order_number, contact_id,
	currency, subtotal_minor, discount_minor, tax_minor, total_minor, paid_minor, tendered_minor, change_minor,
	refunded_minor, oversold, oversold_product_ids, cashier_id, cashier_name, notes, sold_at, created_at, late, late_entry_id,
	provisional_number, seller, seller_differs`

func scanSale(row pgx.Row) (Sale, error) {
	var s Sale
	err := row.Scan(&s.ID, &s.RegisterID, &s.SessionID, &s.BranchID, &s.WarehouseID, &s.ClientID, &s.Number, &s.OrderID, &s.OrderNumber,
		&s.ContactID, &s.Currency, &s.SubtotalMinor, &s.DiscountMinor, &s.TaxMinor, &s.TotalMinor, &s.PaidMinor,
		&s.TenderedMinor, &s.ChangeMinor, &s.RefundedMinor, &s.Oversold, &s.OversoldProductIDs, &s.CashierID, &s.CashierName,
		&s.Notes, &s.SoldAt, &s.CreatedAt, &s.Late, &s.LateEntryID, &s.ProvisionalNumber, &s.Seller, &s.SellerDiffers)
	return s, err
}

func (store) insertSale(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, s Sale) error {
	_, err := tx.Exec(ctx, `INSERT INTO pos.sales (id, tenant_id, register_id, session_id, branch_id, warehouse_id, client_id, number,
		order_id, order_number, contact_id, currency, subtotal_minor, discount_minor, tax_minor, total_minor, paid_minor,
		tendered_minor, change_minor, oversold, oversold_product_ids, cashier_id, cashier_name, notes, sold_at, created_at, late, late_entry_id,
		provisional_number, seller, seller_differs)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,$27,$28,$29,$30,$31)`,
		s.ID, tenantID, s.RegisterID, s.SessionID, s.BranchID, s.WarehouseID, s.ClientID, s.Number, s.OrderID, s.OrderNumber, s.ContactID,
		s.Currency, s.SubtotalMinor, s.DiscountMinor, s.TaxMinor, s.TotalMinor, s.PaidMinor, s.TenderedMinor, s.ChangeMinor,
		s.Oversold, s.OversoldProductIDs, s.CashierID, s.CashierName, s.Notes, s.SoldAt, s.CreatedAt, s.Late, s.LateEntryID, s.ProvisionalNumber, s.Seller,
		s.SellerDiffers)
	if err != nil {
		return err
	}
	for _, l := range s.Lines {
		if _, err := tx.Exec(ctx, `INSERT INTO pos.sale_lines (id, tenant_id, sale_id, position, product_id, sku, name, qty, unit_price_minor,
			discount_minor, line_total_minor, tax_rate_bp, tax_minor) VALUES ($1,$2,$3,$4,$5,$6,$7,$8::text::numeric,$9,$10,$11,$12,$13)`,
			l.ID, tenantID, s.ID, l.Position, l.ProductID, l.SKU, l.Name, l.Qty.String(), l.UnitPriceMinor, l.DiscountMinor, l.LineTotalMinor,
			l.TaxRateBP, l.TaxMinor); err != nil {
			return err
		}
	}
	return nil
}

// lockWalletRefs takes a transaction lock on each wallet TrxID of payments (any case), in sorted order so two sales
// naming the same TrxIDs never deadlock. Held to commit, it makes walletRefTaken and the payment's insert atomic.
func (store) lockWalletRefs(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, payments []TenderInput) error {
	var keys []string
	for _, p := range payments {
		if walletMethod(p.Method) {
			keys = append(keys, "pos:trxid:"+tenantID.String()+":"+p.Method+":"+strings.ToUpper(p.Reference))
		}
	}
	slices.Sort(keys)
	for _, k := range slices.Compact(keys) {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, k); err != nil {
			return err
		}
	}
	return nil
}

// walletRefTaken reports whether a wallet payment under reference (any case) was recorded at any counter of the
// workspace (B5; migration 0006 indexes it).
func (store) walletRefTaken(ctx context.Context, tx pgx.Tx, method, reference string) (bool, error) {
	var ok bool
	// the literal method list repeats the partial index's predicate, so a generic plan of the statement still uses it
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pos.payments WHERE kind = 'payment'
		AND method IN ('merchant_bkash_qr', 'merchant_nagad') AND method = $1 AND upper(reference) = upper($2))`, method, reference).Scan(&ok)
	return ok, err
}

func (store) insertPayment(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p Payment) error {
	_, err := tx.Exec(ctx, `INSERT INTO pos.payments (id, tenant_id, sale_id, return_id, refund_of, session_id, register_id, position, kind,
		method, currency, amount_minor, tendered_minor, reference, books_method, books_ref, books_payment_id, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)`,
		p.ID, tenantID, p.SaleID, p.ReturnID, p.RefundOf, p.SessionID, p.RegisterID, p.Position, p.Kind, p.Method, p.Currency, p.AmountMinor,
		p.TenderedMinor, p.Reference, p.BooksMethod, p.BooksRef, p.BooksPaymentID, p.CreatedAt)
	return err
}

// saleByClient finds the sale a till sent with clientID (found=false when none).
func (st store) saleByClient(ctx context.Context, tx pgx.Tx, registerID uuid.UUID, clientID string) (Sale, bool, error) {
	s, err := scanSale(tx.QueryRow(ctx, `SELECT `+saleCols+` FROM pos.sales WHERE register_id = $1 AND client_id = $2`, registerID, clientID))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, false, nil
	}
	if err != nil {
		return s, false, err
	}
	return s, true, st.loadSale(ctx, tx, &s)
}

func (st store) getSale(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Sale, error) {
	q := `SELECT ` + saleCols + ` FROM pos.sales WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	s, err := scanSale(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return s, apperr.NotFound("sale", id)
	}
	if err != nil {
		return s, err
	}
	return s, st.loadSale(ctx, tx, &s)
}

// loadSale reads the lines and payments of a sale.
func (store) loadSale(ctx context.Context, tx pgx.Tx, s *Sale) error {
	rows, err := tx.Query(ctx, `SELECT id, position, product_id, sku, name, qty::text, unit_price_minor, discount_minor, line_total_minor,
		tax_rate_bp, tax_minor FROM pos.sale_lines WHERE sale_id = $1 ORDER BY position`, s.ID)
	if err != nil {
		return err
	}
	s.Lines = []SaleLine{}
	for rows.Next() {
		var l SaleLine
		var q string
		if err := rows.Scan(&l.ID, &l.Position, &l.ProductID, &l.SKU, &l.Name, &q, &l.UnitPriceMinor, &l.DiscountMinor, &l.LineTotalMinor,
			&l.TaxRateBP, &l.TaxMinor); err != nil {
			rows.Close()
			return err
		}
		if l.Qty, err = qty.Parse(q); err != nil {
			rows.Close()
			return err
		}
		s.Lines = append(s.Lines, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	ps, err := paymentsWhere(ctx, tx, `sale_id = $1`, s.ID)
	s.Payments = ps
	return err
}

func paymentsWhere(ctx context.Context, tx pgx.Tx, where string, args ...any) ([]Payment, error) {
	rows, err := tx.Query(ctx, `SELECT id, sale_id, return_id, refund_of, session_id, register_id, position, kind, method, currency, amount_minor,
		tendered_minor, reference, books_method, books_ref, books_payment_id, created_at FROM pos.payments WHERE `+where+
		` ORDER BY created_at, kind, position`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Payment{}
	for rows.Next() {
		var p Payment
		if err := rows.Scan(&p.ID, &p.SaleID, &p.ReturnID, &p.RefundOf, &p.SessionID, &p.RegisterID, &p.Position, &p.Kind, &p.Method, &p.Currency,
			&p.AmountMinor, &p.TenderedMinor, &p.Reference, &p.BooksMethod, &p.BooksRef, &p.BooksPaymentID, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type saleFilter struct {
	BranchIDs  []uuid.UUID
	RegisterID *uuid.UUID
	SessionID  *uuid.UUID
	Oversold   *bool // true: only the sales sold past the stock (the manager's list, D-1680)
	Late       *bool // true: only the sales replayed after their session closed (B4)
	// SellerDiffers true: only the sales whose receipt shows another seller than the branch had when they were recorded
	// (the manager's list, B9)
	SellerDiffers *bool
	// Number finds a sale by the number on a receipt: its receipt number, the provisional number the till printed
	// offline, or its order number (exact, any case).
	Number string
	Limit  int
}

func (st store) listSales(ctx context.Context, tx pgx.Tx, f saleFilter) ([]Sale, error) {
	rows, err := tx.Query(ctx, `SELECT `+saleCols+` FROM pos.sales WHERE ($1::uuid[] IS NULL OR branch_id = ANY($1))
		AND ($2::uuid IS NULL OR register_id = $2) AND ($3::uuid IS NULL OR session_id = $3) AND ($5::bool IS NULL OR oversold = $5)
		AND ($6::bool IS NULL OR late = $6) AND ($8::bool IS NULL OR seller_differs = $8)
		AND ($7 = '' OR lower(number) = lower($7) OR lower(provisional_number) = lower($7) OR lower(order_number) = lower($7))
		ORDER BY created_at DESC, id DESC LIMIT $4`,
		f.BranchIDs, f.RegisterID, f.SessionID, f.Limit, f.Oversold, f.Late, f.Number, f.SellerDiffers)
	if err != nil {
		return nil, err
	}
	out := []Sale{}
	for rows.Next() {
		s, err := scanSale(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, s)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := st.loadSale(ctx, tx, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (store) addRefunded(ctx context.Context, tx pgx.Tx, saleID uuid.UUID, amount int64) error {
	_, err := tx.Exec(ctx, `UPDATE pos.sales SET refunded_minor = refunded_minor + $2 WHERE id = $1`, saleID, amount)
	return err
}

// --- returns --------------------------------------------------------------------------------------------------------

const returnCols = `id, sale_id, register_id, session_id, branch_id, client_id, sales_return_id, return_number, currency, refund_minor,
	refund_method, restock, reason, lines, cashier_id, cashier_name, created_at`

func scanReturn(row pgx.Row) (Return, error) {
	var r Return
	var lines []byte
	err := row.Scan(&r.ID, &r.SaleID, &r.RegisterID, &r.SessionID, &r.BranchID, &r.ClientID, &r.SalesReturnID, &r.ReturnNumber, &r.Currency,
		&r.RefundMinor, &r.RefundMethod, &r.Restock, &r.Reason, &lines, &r.CashierID, &r.CashierName, &r.CreatedAt)
	if err != nil {
		return r, err
	}
	r.Lines = []contracts.CounterReturnLine{}
	return r, json.Unmarshal(lines, &r.Lines)
}

func (store) insertReturn(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r Return) error {
	lines, err := json.Marshal(r.Lines)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO pos.returns (id, tenant_id, sale_id, register_id, session_id, branch_id, client_id, sales_return_id,
		return_number, currency, refund_minor, refund_method, restock, reason, lines, cashier_id, cashier_name, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)`,
		r.ID, tenantID, r.SaleID, r.RegisterID, r.SessionID, r.BranchID, r.ClientID, r.SalesReturnID, r.ReturnNumber, r.Currency,
		r.RefundMinor, r.RefundMethod, r.Restock, r.Reason, lines, r.CashierID, r.CashierName, r.CreatedAt)
	return err
}

func (st store) returnByClient(ctx context.Context, tx pgx.Tx, registerID uuid.UUID, clientID string) (Return, bool, error) {
	r, err := scanReturn(tx.QueryRow(ctx, `SELECT `+returnCols+` FROM pos.returns WHERE register_id = $1 AND client_id = $2`,
		registerID, clientID))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	if err != nil {
		return r, false, err
	}
	return r, true, st.loadRefunds(ctx, tx, &r)
}

func (st store) returnsOfSale(ctx context.Context, tx pgx.Tx, saleID uuid.UUID) ([]Return, error) {
	rows, err := tx.Query(ctx, `SELECT `+returnCols+` FROM pos.returns WHERE sale_id = $1 ORDER BY created_at, id`, saleID)
	if err != nil {
		return nil, err
	}
	out := []Return{}
	for rows.Next() {
		r, err := scanReturn(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := st.loadRefunds(ctx, tx, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// loadRefunds reads what a return paid back by each method (its refund payments).
func (store) loadRefunds(ctx context.Context, tx pgx.Tx, r *Return) error {
	rows, err := tx.Query(ctx, `SELECT method, sum(amount_minor) FROM pos.payments WHERE return_id = $1 AND kind = 'refund'
		GROUP BY method ORDER BY min(position)`, r.ID)
	if err != nil {
		return err
	}
	r.Refunds, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (RefundAmount, error) {
		var a RefundAmount
		return a, row.Scan(&a.Method, &a.AmountMinor)
	})
	if r.Refunds == nil {
		r.Refunds = []RefundAmount{}
	}
	return err
}

// --- cash movements -------------------------------------------------------------------------------------------------

const movementCols = `id, session_id, register_id, branch_id, kind, currency, amount_minor, reason, account_code, entry_id, created_by,
	created_by_name, created_at`

func (store) insertMovement(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, m CashMovement) error {
	_, err := tx.Exec(ctx, `INSERT INTO pos.cash_movements (id, tenant_id, session_id, register_id, branch_id, kind, currency, amount_minor,
		reason, account_code, entry_id, created_by, created_by_name, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)`,
		m.ID, tenantID, m.SessionID, m.RegisterID, m.BranchID, m.Kind, m.Currency, m.AmountMinor, m.Reason, m.AccountCode, m.EntryID,
		m.CreatedBy, m.CreatedByName, m.CreatedAt)
	return err
}

func (store) listMovements(ctx context.Context, tx pgx.Tx, sessionID uuid.UUID) ([]CashMovement, error) {
	rows, err := tx.Query(ctx, `SELECT `+movementCols+` FROM pos.cash_movements WHERE session_id = $1 ORDER BY created_at, id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CashMovement{}
	for rows.Next() {
		var m CashMovement
		if err := rows.Scan(&m.ID, &m.SessionID, &m.RegisterID, &m.BranchID, &m.Kind, &m.Currency, &m.AmountMinor, &m.Reason, &m.AccountCode,
			&m.EntryID, &m.CreatedBy, &m.CreatedByName, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// receiptNumber is a register's receipt number: <code>-000042.
func receiptNumber(code string, n int64) string {
	return fmt.Sprintf("%s-%06d", strings.ToUpper(code), n)
}

// sessionsOfRegister counts a register's sessions (the seed runs once per register).
func (store) sessionsOfRegister(ctx context.Context, tx pgx.Tx, registerID uuid.UUID) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM pos.sessions WHERE register_id = $1`, registerID).Scan(&n)
	return n, err
}
