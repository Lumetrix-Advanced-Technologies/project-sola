package sales

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// store holds the SQL of the sales schema. Every method takes the caller's
// tenant transaction (db.InTenantTx / InTenantReadTx), so RLS scopes rows.
type store struct{}

// --- number series ------------------------------------------------------------------

// allocNumber returns the next value of series, creating the series at 1.
// The row stays locked until the caller's transaction ends (gapless).
func (store) allocNumber(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, series string, now time.Time) (int64, error) {
	var next int64
	err := tx.QueryRow(ctx, `INSERT INTO sales.number_series (id, tenant_id, series, next_value, created_at, updated_at)
		VALUES ($1, $2, $3, 2, $4, $4)
		ON CONFLICT (tenant_id, series) DO UPDATE SET next_value = sales.number_series.next_value + 1, updated_at = $4
		RETURNING next_value - 1`, ids.New(), tenantID, series, now).Scan(&next)
	return next, err
}

// --- orders -----------------------------------------------------------------------------

const orderCols = `o.id, o.number, o.status, o.status_reason, o.channel, o.contact_id, o.customer_name, o.phone_e164, o.email,
	o.shipping_address, o.delivery_zone, o.payment_method, o.payment_provider, o.currency, o.vat_inclusive,
	o.items_total_minor, o.subtotal_minor, o.discount_minor, o.manual_discount_minor, o.voucher_discount_minor,
	o.delivery_charge_minor, o.delivery_charge_override_minor, o.tax_minor, o.total_minor, o.advance_paid_minor,
	o.paid_minor, o.held_minor, o.cod_collected_minor, o.cod_paid_minor, o.risk_score, o.risk_decision, o.risk_assessment_id, o.risk_assessed_at, o.courier, o.tracking_id,
	o.reservation_ref, o.reservation_status, o.source, o.voucher_code, o.voucher_redeemed, o.voucher_free_delivery, o.gift_product_id,
	o.invoice_id, o.invoice_number, o.notes, o.has_pre_order, o.cancel_reason, o.seeded, o.idempotency_key,
	o.pii_erasure_requested_at, o.pii_erased_at, o.confirmed_at, o.ready_at, o.dispatched_at, o.delivered_at, o.refused_at, o.returned_at, o.cancelled_at,
	o.branch_id, o.created_at, o.updated_at, o.version`

func scanOrder(row pgx.Row) (Order, error) {
	var o Order
	var status, channel string
	var phone, idem *string
	var addr, src []byte
	err := row.Scan(&o.ID, &o.Number, &status, &o.StatusReason, &channel, &o.ContactID, &o.Customer.Name, &phone,
		&o.Customer.Email, &addr, &o.DeliveryZone, &o.PaymentMethod, &o.PaymentProvider, &o.Currency, &o.VATInclusive,
		&o.ItemsTotalMinor, &o.SubtotalMinor, &o.DiscountMinor, &o.ManualDiscountMinor, &o.VoucherDiscountMinor,
		&o.DeliveryChargeMinor, &o.DeliveryChargeOverrideMinor, &o.TaxMinor, &o.TotalMinor, &o.AdvancePaidMinor,
		&o.PaidMinor, &o.HeldMinor, &o.CODCollectedMinor, &o.CODPaidMinor, &o.RiskScore, &o.RiskDecision, &o.RiskAssessmentID, &o.riskAssessedAt, &o.Courier, &o.TrackingID,
		&o.ReservationRef, &o.ReservationStatus, &src, &o.VoucherCode, &o.VoucherRedeemed, &o.voucherFreeDelivery, &o.GiftProductID,
		&o.InvoiceID, &o.InvoiceNumber, &o.Notes, &o.HasPreOrder, &o.CancelReason, &o.Seeded, &idem,
		&o.erasureRequestedAt, &o.PIIErasedAt, &o.ConfirmedAt, &o.ReadyAt, &o.DispatchedAt, &o.DeliveredAt, &o.RefusedAt, &o.ReturnedAt, &o.CancelledAt,
		&o.BranchID, &o.CreatedAt, &o.UpdatedAt, &o.Version)
	if err != nil {
		return Order{}, err
	}
	o.Status = contracts.OrderStatus(status)
	o.Channel = contracts.Channel(channel)
	o.Currency = strings.TrimSpace(o.Currency)
	if phone != nil {
		o.Customer.Phone = *phone
	}
	if idem != nil {
		o.idempotencyKey = *idem
	}
	if len(addr) > 0 {
		if err := json.Unmarshal(addr, &o.ShippingAddress); err != nil {
			return Order{}, fmt.Errorf("sales: decode address: %w", err)
		}
	}
	if len(src) > 0 {
		if err := json.Unmarshal(src, &o.Source); err != nil {
			return Order{}, fmt.Errorf("sales: decode source: %w", err)
		}
	}
	return o, nil
}

func nullStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// orderValues returns the mutable columns in the order used by insert and update.
func orderValues(o *Order) ([]any, error) {
	addr, err := json.Marshal(o.ShippingAddress)
	if err != nil {
		return nil, err
	}
	src, err := json.Marshal(o.Source)
	if err != nil {
		return nil, err
	}
	return []any{string(o.Status), o.StatusReason, string(o.Channel), o.ContactID, o.Customer.Name, nullStr(o.Customer.Phone),
		o.Customer.Email, addr, o.DeliveryZone, o.PaymentMethod, o.PaymentProvider, o.Currency, o.VATInclusive,
		o.ItemsTotalMinor, o.SubtotalMinor, o.DiscountMinor, o.ManualDiscountMinor, o.VoucherDiscountMinor,
		o.DeliveryChargeMinor, o.DeliveryChargeOverrideMinor, o.TaxMinor, o.TotalMinor, o.AdvancePaidMinor,
		o.PaidMinor, o.HeldMinor, o.CODCollectedMinor, o.CODPaidMinor, o.RiskScore, o.RiskDecision, o.RiskAssessmentID, o.riskAssessedAt, o.Courier, o.TrackingID,
		o.ReservationRef, o.ReservationStatus, src, o.VoucherCode, o.VoucherRedeemed, o.voucherFreeDelivery, o.GiftProductID,
		o.InvoiceID, o.InvoiceNumber, o.Notes, o.HasPreOrder, o.CancelReason, o.Seeded,
		o.erasureRequestedAt, o.PIIErasedAt, o.ConfirmedAt, o.ReadyAt, o.DispatchedAt, o.DeliveredAt, o.RefusedAt, o.ReturnedAt, o.CancelledAt,
		o.BranchID, o.UpdatedAt}, nil
}

const orderMutableCols = `status, status_reason, channel, contact_id, customer_name, phone_e164, email,
	shipping_address, delivery_zone, payment_method, payment_provider, currency, vat_inclusive,
	items_total_minor, subtotal_minor, discount_minor, manual_discount_minor, voucher_discount_minor,
	delivery_charge_minor, delivery_charge_override_minor, tax_minor, total_minor, advance_paid_minor,
	paid_minor, held_minor, cod_collected_minor, cod_paid_minor, risk_score, risk_decision, risk_assessment_id, risk_assessed_at, courier, tracking_id,
	reservation_ref, reservation_status, source, voucher_code, voucher_redeemed, voucher_free_delivery, gift_product_id,
	invoice_id, invoice_number, notes, has_pre_order, cancel_reason, seeded,
	pii_erasure_requested_at, pii_erased_at, confirmed_at, ready_at, dispatched_at, delivered_at, refused_at, returned_at, cancelled_at,
	branch_id, updated_at`

var orderMutableColList = func() []string {
	var out []string
	for _, c := range strings.Split(orderMutableCols, ",") {
		out = append(out, strings.TrimSpace(c))
	}
	return out
}()

func placeholders(from, n int) string {
	ps := make([]string, n)
	for i := range ps {
		ps[i] = fmt.Sprintf("$%d", from+i)
	}
	return strings.Join(ps, ", ")
}

// errIdempotencyTaken is returned by insertOrder when the idempotency key exists.
var errIdempotencyTaken = errors.New("sales: idempotency key exists")

func (store) insertOrder(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, o *Order) error {
	vals, err := orderValues(o)
	if err != nil {
		return err
	}
	// training provenance and consent (beta D5): written once, from the shared rule (contracts.OrderProvenance); an
	// order imported from a platform or taken through Meta is never consented
	prov := contracts.OrderProvenance(o.Channel, o.Source.contract())
	args := append([]any{o.ID, tenantID, o.Number, nullStr(o.idempotencyKey), o.CreatedAt, o.Version,
		prov, contracts.TrainingConsentFor(prov, o.trainingOptIn)}, vals...)
	// ON CONFLICT on the partial idempotency index: a concurrent create with the
	// same key does not abort the (possibly caller-owned) transaction.
	q := `INSERT INTO sales.orders (id, tenant_id, number, idempotency_key, created_at, version, provenance, training_consent, ` + orderMutableCols +
		`) VALUES (` + placeholders(1, len(args)) + `)
		ON CONFLICT (tenant_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING`
	tag, err := tx.Exec(ctx, q, args...)
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "orders_idempotency_uidx" {
			return errIdempotencyTaken
		}
		return err
	}
	if tag.RowsAffected() == 0 {
		return errIdempotencyTaken
	}
	return nil
}

// updateOrder writes every mutable column with optimistic locking: the row
// must still be at o.Version; on success o.Version is incremented.
func (store) updateOrder(ctx context.Context, tx pgx.Tx, o *Order) error {
	vals, err := orderValues(o)
	if err != nil {
		return err
	}
	sets := make([]string, len(orderMutableColList))
	for i, c := range orderMutableColList {
		sets[i] = fmt.Sprintf("%s = $%d", c, i+3)
	}
	args := append([]any{o.ID, o.Version}, vals...)
	tag, err := tx.Exec(ctx, `UPDATE sales.orders SET `+strings.Join(sets, ", ")+`, version = version + 1
		WHERE id = $1 AND version = $2`, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errVersionConflict
	}
	o.Version++
	return nil
}

// getOrder loads one order. Every read and write of an order passes here, so this is where the caller's branch
// scope is applied (httpx.BranchScope.Check, public beta track B2): a branch-scoped member or key loading another
// branch's order is answered 403 branch_forbidden, whichever path asked (a get, an edit, a transition, a return, a
// payment); jobs and event handlers carry no principal and see every branch.
func (store) getOrder(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Order, error) {
	q := `SELECT ` + orderCols + ` FROM sales.orders o WHERE o.id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	o, err := scanOrder(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, contracts.ErrOrderNotFound.WithMessage("order %s not found", id)
	}
	if err != nil {
		return o, err
	}
	return o, httpx.BranchScopeFrom(ctx).Check(o.BranchID)
}

func (store) getOrderByNumber(ctx context.Context, tx pgx.Tx, number string) (Order, error) {
	o, err := scanOrder(tx.QueryRow(ctx, `SELECT `+orderCols+` FROM sales.orders o WHERE upper(o.number) = upper($1)`,
		strings.TrimSpace(number)))
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, contracts.ErrOrderNotFound.WithMessage("order %s not found", number)
	}
	if err != nil {
		return o, err
	}
	return o, httpx.BranchScopeFrom(ctx).Check(o.BranchID) // B2
}

func (store) getOrderByIdempotencyKey(ctx context.Context, tx pgx.Tx, key string) (Order, bool, error) {
	o, err := scanOrder(tx.QueryRow(ctx, `SELECT `+orderCols+` FROM sales.orders o WHERE o.idempotency_key = $1`, key))
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, false, nil
	}
	if err != nil {
		return o, false, err
	}
	return o, true, httpx.BranchScopeFrom(ctx).Check(o.BranchID) // B2: a replay never hands over another branch's order
}

// orderFilter narrows listOrders.
type orderFilter struct {
	Statuses  []string
	Channel   string
	ContactID *uuid.UUID
	// Platform / ConnectionID filter marketplace orders by the channel they came from (source.marketplace,
	// 2026-12-05: the console's per-platform order filter).
	Platform     string
	ConnectionID *uuid.UUID
	BranchID     *uuid.UUID  // the branch the order was taken for (beta B1)
	BranchIDs    []uuid.UUID // the caller's branches (httpx.BranchScope.Narrow; nil = every branch; B2)
	From, To     *time.Time  // created_at range [From, To)
	Q            string      // number / phone / customer name
	After        *orderCursor
	Limit        int
	// QPhone is Q read as a phone in the workspace's model (E.164, service.list); "" = Q as a Bangladeshi mobile, as
	// before. Outside Bangladesh "0412 345 678" finds +61412345678 (BUG-0490).
	QPhone string
}

type orderCursor struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func (store) listOrders(ctx context.Context, tx pgx.Tx, f orderFilter) ([]Order, error) {
	var where []string
	var args []any
	add := func(cond string, v ...any) {
		args = append(args, v...)
		n := len(args)
		switch len(v) {
		case 1:
			where = append(where, fmt.Sprintf(cond, n))
		case 2:
			where = append(where, fmt.Sprintf(cond, n-1, n))
		}
	}
	if len(f.Statuses) > 0 {
		add("o.status = ANY($%d)", f.Statuses)
	}
	if f.Channel != "" {
		add("o.channel = $%d", f.Channel)
	}
	if f.ContactID != nil {
		add("o.contact_id = $%d", *f.ContactID)
	}
	if f.Platform != "" {
		add("o.channel = 'marketplace' AND o.source #>> '{marketplace,platform}' = $%d", f.Platform)
	}
	if f.ConnectionID != nil {
		add("o.marketplace_connection_id = $%d", *f.ConnectionID)
	}
	if f.BranchIDs != nil {
		add("o.branch_id = ANY($%d)", f.BranchIDs)
	} else if f.BranchID != nil {
		add("o.branch_id = $%d", *f.BranchID)
	}
	if f.From != nil {
		add("o.created_at >= $%d", *f.From)
	}
	if f.To != nil {
		add("o.created_at < $%d", *f.To)
	}
	if q := strings.TrimSpace(f.Q); q != "" {
		like := "%" + escapeLike(q) + "%"
		cond := "(o.number ILIKE $%d OR o.customer_name ILIKE $%d"
		args = append(args, like)
		n := len(args)
		c := fmt.Sprintf(cond, n, n)
		phone := f.QPhone
		if phone == "" {
			if p, err := contracts.NormalizePhone(q); err == nil {
				phone = p
			}
		}
		if phone != "" {
			args = append(args, phone)
			c += fmt.Sprintf(" OR o.phone_e164 = $%d", len(args))
		}
		where = append(where, c+")")
	}
	if f.After != nil {
		add("(o.created_at, o.id) < ($%d, $%d)", f.After.At, f.After.ID)
	}
	q := `SELECT ` + orderCols + ` FROM sales.orders o`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 51
	}
	args = append(args, limit)
	q += fmt.Sprintf(" ORDER BY o.created_at DESC, o.id DESC LIMIT $%d", len(args))
	return db.All(ctx, tx, scanOrder, q, args...)
}

// --- lines -------------------------------------------------------------------------------

const lineCols = `l.id, l.order_id, l.position, l.product_id, l.parent_product_id, l.sku, l.name, l.attributes, l.qty::text, l.currency,
	l.unit_price_minor, l.unit_cost_minor, l.discount_minor, l.order_discount_minor, l.tax_rate_bp, l.tax_minor,
	l.amount_minor, l.line_total_minor, l.price_rule, l.pre_order, l.tracked, l.warehouse_id, l.note, l.tax_code`

func scanLine(row pgx.Row) (Line, uuid.UUID, error) {
	var l Line
	var orderID uuid.UUID
	var attrs []byte
	var q string
	err := row.Scan(&l.ID, &orderID, &l.Position, &l.ProductID, &l.ParentProductID, &l.SKU, &l.Name, &attrs, &q, &l.Currency,
		&l.UnitPriceMinor, &l.UnitCostMinor, &l.DiscountMinor, &l.OrderDiscountMinor, &l.TaxRateBP, &l.TaxMinor,
		&l.AmountMinor, &l.LineTotalMinor, &l.PriceRule, &l.PreOrder, &l.Tracked, &l.WarehouseID, &l.Note, &l.TaxRuleCode)
	if err != nil {
		return Line{}, uuid.Nil, err
	}
	l.Currency = strings.TrimSpace(l.Currency)
	if l.Qty, err = qty.Parse(q); err != nil {
		return Line{}, uuid.Nil, fmt.Errorf("sales: line qty %q: %w", q, err)
	}
	l.Attributes = map[string]string{}
	if len(attrs) > 0 {
		if err := json.Unmarshal(attrs, &l.Attributes); err != nil {
			return Line{}, uuid.Nil, fmt.Errorf("sales: line attributes: %w", err)
		}
	}
	l.TaxRuleCode = lineTaxCode(l) // the regime code stored at pricing; legacy rows derive VAT<n>
	return l, orderID, nil
}

func (store) linesOf(ctx context.Context, tx pgx.Tx, orderIDs []uuid.UUID) (map[uuid.UUID][]Line, error) {
	out := make(map[uuid.UUID][]Line, len(orderIDs))
	if len(orderIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT `+lineCols+` FROM sales.order_lines l WHERE l.order_id = ANY($1)
		ORDER BY l.order_id, l.position`, orderIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		l, oid, err := scanLine(rows)
		if err != nil {
			return nil, err
		}
		out[oid] = append(out[oid], l)
	}
	return out, rows.Err()
}

func (store) replaceLines(ctx context.Context, tx pgx.Tx, tenantID, orderID uuid.UUID, lines []Line, now time.Time) error {
	if _, err := tx.Exec(ctx, `DELETE FROM sales.order_lines WHERE order_id = $1`, orderID); err != nil {
		return err
	}
	if len(lines) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, l := range lines {
		attrs, err := json.Marshal(l.Attributes)
		if err != nil {
			return err
		}
		batch.Queue(`INSERT INTO sales.order_lines (id, tenant_id, order_id, position, product_id, parent_product_id, sku, name, attributes, qty,
			currency, unit_price_minor, unit_cost_minor, discount_minor, order_discount_minor, tax_rate_bp, tax_minor,
			amount_minor, line_total_minor, price_rule, pre_order, tracked, warehouse_id, note, created_at, tax_code)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10::numeric,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26)`,
			l.ID, tenantID, orderID, l.Position, l.ProductID, l.ParentProductID, l.SKU, l.Name, attrs, l.Qty.String(),
			l.Currency, l.UnitPriceMinor, l.UnitCostMinor, l.DiscountMinor, l.OrderDiscountMinor, l.TaxRateBP, l.TaxMinor,
			l.AmountMinor, l.LineTotalMinor, l.PriceRule, l.PreOrder, l.Tracked, l.WarehouseID, l.Note, now, lineTaxCode(l))
	}
	return tx.SendBatch(ctx, batch).Close()
}

// --- history -----------------------------------------------------------------------------

func (store) insertHistory(ctx context.Context, tx pgx.Tx, tenantID, orderID uuid.UUID, h StatusChange) error {
	var from *string
	if h.FromStatus != nil {
		s := string(*h.FromStatus)
		from = &s
	}
	_, err := tx.Exec(ctx, `INSERT INTO sales.order_status_history
		(id, tenant_id, order_id, from_status, to_status, reason, actor_type, actor_id, actor_name, forced, at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		h.ID, tenantID, orderID, from, string(h.ToStatus), h.Reason, h.ActorType, h.ActorID, h.ActorName, h.Forced, h.At)
	return err
}

func (store) historyOf(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) ([]StatusChange, error) {
	rows, err := tx.Query(ctx, `SELECT id, from_status, to_status, reason, actor_type, actor_id, actor_name, forced, at
		FROM sales.order_status_history WHERE order_id = $1 ORDER BY at, id`, orderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StatusChange{}
	for rows.Next() {
		var h StatusChange
		var from *string
		var to string
		if err := rows.Scan(&h.ID, &from, &to, &h.Reason, &h.ActorType, &h.ActorID, &h.ActorName, &h.Forced, &h.At); err != nil {
			return nil, err
		}
		if from != nil {
			s := contracts.OrderStatus(*from)
			h.FromStatus = &s
		}
		h.ToStatus = contracts.OrderStatus(to)
		out = append(out, h)
	}
	return out, rows.Err()
}

// --- payments ----------------------------------------------------------------------------

type paymentRow struct {
	OrderID       uuid.UUID
	Kind          string // prepaid | advance | payment (money received) | refund (money paid back)
	DedupeKey     string
	Method        string
	Reference     string
	AmountMinor   int64 // always positive; refunds are subtracted by paymentTotals
	Currency      string
	SourceEventID *uuid.UUID
	ReceivedAt    time.Time
	HoldRef       string // the shield hold this money belongs to (holdRefAttempt / holdRefAdvance), "" for other money
}

// insertPayment records a payment once per dedupe key; it reports whether it
// changed anything. A wallet payment first seen as a plain books payment and
// then as shield's advance fee (same "<method>:<trx>" key; delivery order is
// not guaranteed) is upgraded to kind advance (and takes the advance's hold).
func (store) insertPayment(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p paymentRow, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO sales.order_payments (id, tenant_id, order_id, kind, dedupe_key, method, reference,
		amount_minor, currency, source_event_id, received_at, created_at, hold_ref)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		ON CONFLICT (tenant_id, dedupe_key) DO UPDATE SET kind = EXCLUDED.kind,
		  hold_ref = CASE WHEN sales.order_payments.hold_ref = '' THEN EXCLUDED.hold_ref ELSE sales.order_payments.hold_ref END
		WHERE sales.order_payments.kind = 'payment' AND EXCLUDED.kind = 'advance'
		  AND sales.order_payments.order_id = EXCLUDED.order_id`,
		ids.New(), tenantID, p.OrderID, p.Kind, p.DedupeKey, p.Method, p.Reference, p.AmountMinor, p.Currency,
		p.SourceEventID, p.ReceivedAt, now, p.HoldRef)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// heldPayment is the SQL condition "the order_payments row p belongs to an advance shield holds to refund".
const heldPayment = `EXISTS (SELECT 1 FROM sales.payment_holds h WHERE h.tenant_id = p.tenant_id AND h.ref = p.hold_ref AND h.held)`

// paymentTotals returns the money currently held for an order: paid = Σ
// received − Σ refunded (never below zero) and advance = Σ prepaid+advance,
// capped at paid (a refunded advance is no longer held). Money of an advance
// shield holds to refund (late, duplicate, mismatching) is owed back to the
// shopper, not a payment of the order: it is left out of both and returned as
// held, net of its own refunds (BUG-1009). cod is the part of paid that is the
// courier's COD collection (books' echo, method cod_courier), net of its
// refunds, so the due of a delivered order counts the collection once (BUG-1084).
func (store) paymentTotals(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (paid, advance, held, cod int64, err error) {
	err = tx.QueryRow(ctx, `SELECT
		coalesce(sum(CASE WHEN kind = 'refund' THEN -amount_minor ELSE amount_minor END) FILTER (WHERE NOT held), 0)::bigint,
		coalesce(sum(amount_minor) FILTER (WHERE kind IN ('prepaid','advance') AND NOT held), 0)::bigint,
		coalesce(sum(CASE WHEN kind = 'refund' THEN -amount_minor ELSE amount_minor END) FILTER (WHERE held), 0)::bigint,
		coalesce(sum(CASE WHEN kind = 'refund' THEN -amount_minor ELSE amount_minor END) FILTER (WHERE NOT held AND method = $2), 0)::bigint
		FROM (SELECT p.kind, p.amount_minor, p.method, `+heldPayment+` AS held FROM sales.order_payments p WHERE p.order_id = $1) x`,
		orderID, methodCODCourier).Scan(&paid, &advance, &held, &cod)
	paid = max(paid, 0)
	return paid, min(advance, paid), max(held, 0), min(max(cod, 0), paid), err
}

// setHold records that shield holds (held) or reinstated (!held) the advance money of ref. A released hold is final:
// a release seen before its hold (events of two consumers) wins. It reports whether the hold changed.
func (store) setHold(ctx context.Context, tx pgx.Tx, tenantID, orderID uuid.UUID, ref string, held bool, now time.Time) (bool, error) {
	q := `INSERT INTO sales.payment_holds (tenant_id, ref, order_id, held, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$5)
		ON CONFLICT (tenant_id, ref) DO NOTHING`
	if !held {
		q = `INSERT INTO sales.payment_holds (tenant_id, ref, order_id, held, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$5)
		ON CONFLICT (tenant_id, ref) DO UPDATE SET held = false, updated_at = EXCLUDED.updated_at WHERE sales.payment_holds.held`
	}
	tag, err := tx.Exec(ctx, q, tenantID, ref, orderID, held, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
