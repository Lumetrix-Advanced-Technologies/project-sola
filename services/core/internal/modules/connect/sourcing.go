package connect

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Sourcing orders (AliExpress dropshipping, ADR-0025 §3, run 2). An owletly order whose products were imported from
// a supplier offer (product attribute supplier_offer) can be fulfilled by the supplier:
//
//  1. POST /sourcing/orders {connection_id, order_id} drafts one supplier order per offer of the order's lines (the
//     owner reviews them: offer, quantity, the buyer's address);
//  2. POST /sourcing/orders/{id}/confirm — the owner confirms; a job places the order with the supplier (idempotent by
//     owletly's ref). owletly NEVER pays the supplier: the order waits for payment in the owner's own AliExpress
//     account (D-587: owletly moves no money);
//  3. a job polls the supplier order and imports its carrier + tracking number onto the owletly order (AttachTracking).

// SourcingOrder is a supplier (dropship) order.
type SourcingOrder struct {
	ID           uuid.UUID  `json:"id"`
	ConnectionID uuid.UUID  `json:"connection_id"`
	OrderID      uuid.UUID  `json:"order_id"`
	OrderNumber  string     `json:"order_number,omitempty"`
	ProductID    *uuid.UUID `json:"product_id,omitempty"`
	OfferID      string     `json:"offer_id"`
	VariantID    string     `json:"variant_id,omitempty"`
	Quantity     int        `json:"quantity"`
	Status       string     `json:"status"` // draft | confirmed | placed | paid | shipped | delivered | cancelled | failed
	// Supplier is the offer's supplier (product attribute "supplier"); Auto: confirmed automatically for a trusted
	// supplier (P2m, NEW-32) — still placed on the merchant's own account and paid there by the merchant.
	Supplier           string     `json:"supplier,omitempty"`
	Auto               bool       `json:"auto"`
	ExternalOrderID    string     `json:"external_order_id,omitempty"`
	SupplierTotalMinor *int64     `json:"supplier_total_minor,omitempty"`
	SupplierCurrency   string     `json:"supplier_currency,omitempty"`
	Carrier            string     `json:"carrier,omitempty"`
	TrackingNumber     string     `json:"tracking_number,omitempty"`
	TrackingAttached   bool       `json:"tracking_attached"`
	Error              string     `json:"error,omitempty"`
	ConfirmedBy        string     `json:"confirmed_by,omitempty"`
	ConfirmedAt        *time.Time `json:"confirmed_at,omitempty"`
	PlacedAt           *time.Time `json:"placed_at,omitempty"`
	ShippedAt          *time.Time `json:"shipped_at,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	Version            int        `json:"version"`
	checks             int
}

const sourcingCols = `id, connection_id, order_id, order_number, product_id, offer_id, variant_id, quantity, status, external_order_id,
	supplier_total_minor, coalesce(supplier_currency,''), carrier, tracking_number, tracking_attached, error, confirmed_by, confirmed_at,
	placed_at, shipped_at, created_at, updated_at, version, checks, supplier, auto`

func scanSourcing(row pgx.Row) (SourcingOrder, error) {
	var o SourcingOrder
	err := row.Scan(&o.ID, &o.ConnectionID, &o.OrderID, &o.OrderNumber, &o.ProductID, &o.OfferID, &o.VariantID, &o.Quantity, &o.Status,
		&o.ExternalOrderID, &o.SupplierTotalMinor, &o.SupplierCurrency, &o.Carrier, &o.TrackingNumber, &o.TrackingAttached, &o.Error,
		&o.ConfirmedBy, &o.ConfirmedAt, &o.PlacedAt, &o.ShippedAt, &o.CreatedAt, &o.UpdatedAt, &o.Version, &o.checks, &o.Supplier, &o.Auto)
	if errors.Is(err, pgx.ErrNoRows) {
		return o, apperr.NotFound("sourcing order", nil)
	}
	return o, err
}

func getSourcing(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (SourcingOrder, error) {
	q := `SELECT ` + sourcingCols + ` FROM connect.sourcing_orders WHERE id=$1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanSourcing(tx.QueryRow(ctx, q, id))
}

func listSourcing(ctx context.Context, tx pgx.Tx, orderID, connID *uuid.UUID) ([]SourcingOrder, error) {
	rows, err := tx.Query(ctx, `SELECT `+sourcingCols+` FROM connect.sourcing_orders WHERE ($1::uuid IS NULL OR order_id=$1)
		AND ($2::uuid IS NULL OR connection_id=$2) ORDER BY created_at DESC, id DESC LIMIT 200`, orderID, connID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SourcingOrder{}
	for rows.Next() {
		o, err := scanSourcing(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// SourcingLine overrides what a draft orders (default: the offers recorded on the order's products).
type SourcingLine struct {
	ProductID *uuid.UUID `json:"product_id,omitempty"`
	OfferID   string     `json:"offer_id"`
	VariantID string     `json:"variant_id,omitempty"`
	Quantity  int        `json:"quantity"`
	Supplier  string     `json:"-"` // from the product's "supplier" attribute
}

// SourcingDraftInput drafts supplier orders for an owletly order.
type SourcingDraftInput struct {
	ConnectionID uuid.UUID      `json:"connection_id"`
	OrderID      uuid.UUID      `json:"order_id"`
	Lines        []SourcingLine `json:"lines,omitempty"`
}

func (s *service) sourcingConnection(ctx context.Context, tid, connID uuid.UUID) (Connection, error) {
	c, err := s.getConnection(ctx, tid, connID)
	if err != nil {
		return c, err
	}
	if err := s.gate(ctx, tid, c, commerce.CapSourcing, true); err != nil {
		if errors.Is(err, errSkip) {
			return c, apperr.Unprocessable("sourcing_unavailable", "this connection cannot source products now")
		}
		return c, err
	}
	return c, nil
}

// DraftSourcingOrders drafts one supplier order per offer of the owletly order (the owner confirms each).
func (s *service) DraftSourcingOrders(ctx context.Context, tid uuid.UUID, in SourcingDraftInput, actor string) ([]SourcingOrder, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return nil, err
	}
	c, err := s.sourcingConnection(ctx, tid, in.ConnectionID)
	if err != nil {
		return nil, err
	}
	orders, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil {
		return nil, err
	}
	o, err := orders.GetOrder(ctx, tid, in.OrderID)
	if err != nil {
		return nil, err
	}
	if o.Status.Terminal() || o.Status == contracts.StatusDraft {
		return nil, apperr.Unprocessable("order_not_open", "only confirmed, not yet finished orders can be sourced")
	}
	lines := in.Lines
	if len(lines) == 0 { // the offers the products were imported from (POST /sourcing/import)
		cat, err := ports.Get[contracts.Catalog](s.d.Ports)
		if err != nil {
			return nil, err
		}
		for _, l := range o.Lines {
			p, err := cat.GetProduct(ctx, tid, l.ProductID)
			if err != nil || p.Attributes["supplier_offer"] == "" || (p.Attributes["source"] != "" && p.Attributes["source"] != c.Platform) {
				continue
			}
			pid := l.ProductID
			lines = append(lines, SourcingLine{ProductID: &pid, OfferID: p.Attributes["supplier_offer"], VariantID: p.Attributes["supplier_variant"],
				Quantity: int(max(l.Qty.Whole(), 1)), Supplier: cleanText(p.Attributes["supplier"], 80)})
		}
	}
	if len(lines) == 0 {
		return nil, apperr.Unprocessable("nothing_to_source", "no line of this order comes from a supplier offer; pass lines with offer_id and quantity")
	}
	var fes []apperr.FieldError
	for i, l := range lines {
		if strings.TrimSpace(l.OfferID) == "" || len(l.OfferID) > 100 || l.Quantity < 1 || l.Quantity > 1000 || len(l.VariantID) > 100 {
			fes = append(fes, apperr.Field("lines["+itoa(i)+"]", "invalid", "offer_id and a quantity of 1 to 1000"))
		}
	}
	if len(fes) > 0 {
		return nil, apperr.Invalid("invalid sourcing lines", fes...)
	}
	now := s.now()
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		for _, l := range lines {
			id := ids.New()
			tag, err := tx.Exec(ctx, `INSERT INTO connect.sourcing_orders (id, tenant_id, connection_id, order_id, order_number, product_id,
				offer_id, variant_id, quantity, status, created_by, created_at, updated_at, supplier)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,'draft',left($10,200),$11,$11,$12) ON CONFLICT DO NOTHING`,
				id, tid, c.ID, o.ID, o.Number, l.ProductID, strings.TrimSpace(l.OfferID), strings.TrimSpace(l.VariantID), l.Quantity, actor, now,
				l.Supplier)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue // an active supplier order for this offer exists already
			}
			if err := s.publishSourcing(ctx, tx, tid, c, SourcingOrder{ID: id, OrderID: o.ID, OfferID: l.OfferID, Status: "draft"}); err != nil {
				return err
			}
		}
		return s.audit(ctx, tx, "connect.sourcing.drafted", "connect.sourcing_order", o.ID.String(), nil, map[string]any{"connection_id": c.ID, "lines": len(lines)})
	})
	if err != nil {
		return nil, err
	}
	var out []SourcingOrder
	err = s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		out, err = listSourcing(ctx, tx, &o.ID, &c.ID)
		return err
	})
	return out, err
}

func itoa(i int) string { return strconv.Itoa(i) }

func (s *service) publishSourcing(ctx context.Context, tx pgx.Tx, tid uuid.UUID, c Connection, o SourcingOrder) error {
	return s.publish(ctx, tx, tid, contracts.EventConnectSourcing, o.ID.String(), contracts.SourcingOrderEvent{SourcingOrderID: o.ID,
		ConnectionID: c.ID, Platform: c.Platform, OrderID: o.OrderID, Status: o.Status, ExternalOrderID: o.ExternalOrderID,
		Carrier: o.Carrier, TrackingNumber: o.TrackingNumber})
}

// ConfirmSourcingOrder is the owner's go: the order is placed with the supplier by a job (payment stays with the
// owner in the supplier's own checkout).
func (s *service) ConfirmSourcingOrder(ctx context.Context, tid, id uuid.UUID, actor string) (SourcingOrder, error) {
	return s.mutateSourcing(ctx, tid, id, func(ctx context.Context, tx pgx.Tx, c Connection, o *SourcingOrder) error {
		switch o.Status {
		case "confirmed", "placed", "paid", "shipped", "delivered":
			return nil // idempotent
		case "draft":
		default:
			return apperr.Conflict("sourcing_order_closed", "this supplier order is "+o.Status)
		}
		now := s.now()
		o.Status, o.ConfirmedBy, o.ConfirmedAt = "confirmed", cleanText(actor, 200), &now
		// place_retry_at: should the place job be skipped or give up, the tick places it again from then
		if _, err := tx.Exec(ctx, `UPDATE connect.sourcing_orders SET status='confirmed', confirmed_by=$2, confirmed_at=$3, updated_at=$3,
			place_retry_at=$4, version=version+1 WHERE id=$1`, o.ID, o.ConfirmedBy, now, now.Add(sourcingRetry)); err != nil {
			return err
		}
		if err := s.enqueue(ctx, tx, tid, JobPlaceSourcing, map[string]any{"sourcing_order_id": o.ID}, "connect:source:place:"+o.ID.String(), time.Time{}); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "connect.sourcing.confirmed", "connect.sourcing_order", o.ID.String(), nil,
			map[string]any{"offer_id": o.OfferID, "quantity": o.Quantity, "order_id": o.OrderID}); err != nil {
			return err
		}
		return s.publishSourcing(ctx, tx, tid, c, *o)
	})
}

// CancelSourcingOrder drops a draft or a confirmed order not yet placed.
func (s *service) CancelSourcingOrder(ctx context.Context, tid, id uuid.UUID) (SourcingOrder, error) {
	return s.mutateSourcing(ctx, tid, id, func(ctx context.Context, tx pgx.Tx, c Connection, o *SourcingOrder) error {
		switch o.Status {
		case "cancelled":
			return nil
		case "draft", "confirmed":
		default:
			return apperr.Conflict("sourcing_order_placed", "the supplier order was placed: cancel it in your supplier account")
		}
		o.Status = "cancelled"
		if _, err := tx.Exec(ctx, `UPDATE connect.sourcing_orders SET status='cancelled', updated_at=$2, version=version+1 WHERE id=$1`, o.ID, s.now()); err != nil {
			return err
		}
		return s.publishSourcing(ctx, tx, tid, c, *o)
	})
}

func (s *service) mutateSourcing(ctx context.Context, tid, id uuid.UUID, fn func(ctx context.Context, tx pgx.Tx, c Connection, o *SourcingOrder) error) (SourcingOrder, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return SourcingOrder{}, err
	}
	var o SourcingOrder
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if o, err = getSourcing(ctx, tx, id, true); err != nil {
			return err
		}
		c, err := getConn(ctx, tx, o.ConnectionID, false)
		if err != nil {
			return err
		}
		return fn(ctx, tx, c, &o)
	})
	if err != nil {
		return o, err
	}
	err = s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		o, err = getSourcing(ctx, tx, id, false)
		return err
	})
	return o, err
}

func toCommerceAddress(o contracts.OrderSnapshot) commerce.Address {
	a := o.ShippingAddress
	// an international address (outside Bangladesh, BUG-0490) carries its own second line, city and region
	return commerce.Address{Name: o.Customer.Name, Line1: a.Line1, Line2: a.Line2, Area: a.Area, City: orDefault(a.City, orDefault(a.Upazila, a.District)),
		District: a.District, Region: orDefault(a.Region, a.Division), PostCode: a.PostCode, Country: orDefault(a.Country, "BD"), Phone: o.Customer.Phone}
}

// placeSourcing places a confirmed order with the supplier (job; idempotent by ref). A confirmed order that cannot be
// placed now (connection paused or killed, platform switched off, supplier outage) stays confirmed with its error and
// place_retry_at: the tick places it again (2026-12-05 review: a skipped or dead place job left it confirmed for good,
// with no error and no retry).
func (s *service) placeSourcing(ctx context.Context, tid, id uuid.UUID) error {
	var o SourcingOrder
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		o, err = getSourcing(ctx, tx, id, false)
		return err
	}); err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if o.Status != "confirmed" {
		return nil
	}
	now := s.now()
	wait := func(msg string, at time.Time) { // recorded even when the job's context is done
		nctx := context.WithoutCancel(ctx)
		_ = s.d.DB.InTenantTx(nctx, tid, func(tx pgx.Tx) error {
			_, err := tx.Exec(nctx, `UPDATE connect.sourcing_orders SET error=left($2,300), place_retry_at=$3, updated_at=$4
				WHERE id=$1 AND status='confirmed'`, o.ID, msg, at, s.now())
			return err
		})
	}
	c, err := s.connFor(ctx, tid, o.ConnectionID)
	if err != nil {
		return err
	}
	if err := s.gate(ctx, tid, c, commerce.CapSourcing, true); err != nil {
		if errors.Is(err, errSkip) {
			wait("waiting: "+s.notSyncingReason(ctx, tid, c, commerce.CapSourcing, true), now.Add(sourcingWait))
			return nil
		}
		if d, ok := commerce.RetryAfterOf(err); ok {
			wait("waiting: the supplier's rate limit", now.Add(d))
		}
		return err
	}
	orders, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil {
		return err
	}
	so, err := orders.GetOrder(ctx, tid, o.OrderID)
	var p commerce.Provider
	if err == nil {
		p, err = s.provider(ctx, tid, c)
	}
	if err != nil && !apperr.IsNotFound(err) { // not the supplier's answer (sales paused, credentials to renew): later
		wait("waiting: "+apperr.From(err).Code+": "+apperr.From(err).Message, now.Add(sourcingRetry))
		if apperr.HasCode(err, commerce.ErrUnauthorized.Code) {
			return jobs.Permanent(err) // the tick places it again once the owner reconnects
		}
		return err
	}
	var placed commerce.SourcingOrder
	if err == nil {
		placed, err = p.PlaceSourcingOrder(ctx, commerce.SourcingOrderInput{OfferID: o.OfferID, VariantID: o.VariantID, Quantity: int64(o.Quantity),
			ShippingAddress: toCommerceAddress(so), Ref: "owletly:" + o.ID.String(), Note: "Owletly order " + so.Number})
	}
	if err != nil {
		e := apperr.From(err)
		if d, ok := commerce.RetryAfterOf(err); ok {
			wait(e.Code+": "+e.Message, now.Add(d))
			return err
		}
		if commerce.IsRetryable(err) || e.Kind == apperr.KindInternal || e.Kind == apperr.KindUnavailable {
			wait(e.Code+": "+e.Message, now.Add(sourcingRetry))
			return err
		}
		return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			if _, err2 := tx.Exec(ctx, `UPDATE connect.sourcing_orders SET status='failed', error=left($2,300), place_retry_at=NULL,
				updated_at=$3, version=version+1 WHERE id=$1`, o.ID, e.Code+": "+e.Message, now); err2 != nil {
				return err2
			}
			o.Status = "failed"
			return s.publishSourcing(ctx, tx, tid, c, o)
		})
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var total *int64
		if placed.Total.Minor > 0 {
			v := placed.Total.Minor
			total = &v
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.sourcing_orders SET status='placed', external_order_id=left($2,150), supplier_total_minor=$3,
			supplier_currency=nullif($4,''), placed_at=$5, error='', place_retry_at=NULL, updated_at=$5, version=version+1 WHERE id=$1`,
			o.ID, placed.ExternalID, total, strings.ToUpper(placed.Total.Currency), now); err != nil {
			return err
		}
		o.Status, o.ExternalOrderID = "placed", placed.ExternalID
		if err := s.publishSourcing(ctx, tx, tid, c, o); err != nil {
			return err
		}
		return s.enqueue(ctx, tx, tid, JobTrackSourcing, map[string]any{"sourcing_order_id": o.ID}, "connect:source:track:"+o.ID.String()+":0",
			now.Add(30*time.Minute))
	})
}

// sourcingWait / sourcingRetry: when a confirmed sourcing order is tried again while its connection does not sync,
// and after a failure (the place job's own retries come first).
const (
	sourcingWait  = 5 * time.Minute
	sourcingRetry = 10 * time.Minute
)

// sourcingStatus maps the supplier's status onto ours.
func sourcingStatus(st string) string {
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "paid":
		return "paid"
	case "shipped", "in_transit":
		return "shipped"
	case "delivered", "finished":
		return "delivered"
	case "cancelled", "closed":
		return "cancelled"
	}
	return "placed"
}

// trackSourcing reads the supplier order and imports its tracking onto the owletly order (job; re-queues itself
// every 2 hours until delivered or cancelled, at most 300 checks).
func (s *service) trackSourcing(ctx context.Context, tid, id uuid.UUID) error {
	var o SourcingOrder
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		o, err = getSourcing(ctx, tx, id, false)
		return err
	}); err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	switch o.Status {
	case "placed", "paid", "shipped":
	default:
		return nil
	}
	c, err := s.connFor(ctx, tid, o.ConnectionID)
	if err != nil {
		return err
	}
	if err := s.gate(ctx, tid, c, commerce.CapSourcing, true); err != nil {
		return err
	}
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return err
	}
	got, err := p.GetSourcingOrder(ctx, o.ExternalOrderID)
	if err != nil {
		return err
	}
	now := s.now()
	status := sourcingStatus(got.Status)
	attach := got.TrackingNumber != "" && !o.TrackingAttached
	if attach {
		if orders, err := ports.Get[contracts.Orders](s.d.Ports); err == nil {
			if err := orders.AttachTracking(ctx, tid, o.OrderID, cleanText(orDefault(got.Carrier, c.Platform), 60), cleanText(got.TrackingNumber, 120)); err != nil {
				return err
			}
		}
	}
	changed := status != o.Status || attach
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE connect.sourcing_orders SET status=$2, carrier=left($3,80), tracking_number=left($4,120),
			tracking_attached = tracking_attached OR $5, shipped_at = CASE WHEN $4 <> '' THEN coalesce(shipped_at, $6) END, checks=checks+1,
			updated_at=$6, version=version + CASE WHEN $7 THEN 1 ELSE 0 END WHERE id=$1`,
			o.ID, status, got.Carrier, got.TrackingNumber, attach, now, changed); err != nil {
			return err
		}
		if changed {
			o.Status, o.Carrier, o.TrackingNumber = status, got.Carrier, got.TrackingNumber
			if err := s.publishSourcing(ctx, tx, tid, c, o); err != nil {
				return err
			}
		}
		if status == "delivered" || status == "cancelled" || o.checks >= 300 {
			return nil
		}
		return s.enqueue(ctx, tx, tid, JobTrackSourcing, map[string]any{"sourcing_order_id": o.ID},
			"connect:source:track:"+o.ID.String()+":"+itoa(o.checks+1)+now.Format("150405"), now.Add(2*time.Hour))
	})
}

func (s *service) sourcingJob(fn func(ctx context.Context, tid, id uuid.UUID) error) jobs.Handler {
	return func(ctx context.Context, j jobs.Job) error {
		if j.TenantID == nil {
			return jobs.Permanent(errors.New("connect: job without tenant"))
		}
		var in struct {
			ID uuid.UUID `json:"sourcing_order_id"`
		}
		if err := j.Decode(&in); err != nil || in.ID == uuid.Nil {
			return jobs.Permanent(errors.New("connect: bad job payload"))
		}
		err := fn(ctx, *j.TenantID, in.ID)
		if errors.Is(err, errSkip) {
			return nil
		}
		return err
	}
}

// --- routes -----------------------------------------------------------------------------------------------------

func (m *Module) draftSourcing(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	var in SourcingDraftInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.ConnectionID == uuid.Nil || in.OrderID == uuid.Nil {
		return apperr.Invalid("invalid sourcing order", apperr.Field("order_id", "required", "connection_id and order_id are required"))
	}
	out, err := m.svc.DraftSourcingOrders(r.Context(), tid, in, audit.ActorFrom(r.Context()).String())
	if err != nil {
		return err
	}
	return httpx.Created(w, map[string]any{"data": out})
}

func (m *Module) listSourcingOrders(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	oid, err := optUUID(r, "order_id")
	if err != nil {
		return err
	}
	cid, err := optUUID(r, "connection_id")
	if err != nil {
		return err
	}
	var out []SourcingOrder
	if err := m.svc.d.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		var err error
		out, err = listSourcing(r.Context(), tx, oid, cid)
		return err
	}); err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) confirmSourcing(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	o, err := m.svc.ConfirmSourcingOrder(r.Context(), tid, id, audit.ActorFrom(r.Context()).String())
	if err != nil {
		return err
	}
	return httpx.OK(w, o)
}

func (m *Module) cancelSourcing(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenant(r)
	if err != nil {
		return err
	}
	id, err := idParam(r)
	if err != nil {
		return err
	}
	o, err := m.svc.CancelSourcingOrder(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, o)
}
