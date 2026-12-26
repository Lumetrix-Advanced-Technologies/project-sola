package stock

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ---------------------------------------------------------------------------
// reservations (contracts.Inventory)
// ---------------------------------------------------------------------------

// reservationEvent is the payload of stock.reservation.created (event-catalog §3.4).
type reservationEvent struct {
	ReservationID uuid.UUID          `json:"reservation_id"`
	Ref           string             `json:"ref"`
	Lines         []reservationLineE `json:"lines"`
	ExpiresAt     *time.Time         `json:"expires_at"`
}

type reservationLineE struct {
	ProductID   uuid.UUID  `json:"product_id"`
	VariantID   *uuid.UUID `json:"variant_id"`
	WarehouseID uuid.UUID  `json:"warehouse_id"`
	Qty         qty.Qty    `json:"qty"`
}

// reservationStateEvent is the payload of stock.reservation.released / expired / committed.
type reservationStateEvent struct {
	ReservationID uuid.UUID   `json:"reservation_id"`
	Ref           string      `json:"ref"`
	Reason        string      `json:"reason,omitempty"`
	MoveID        *uuid.UUID  `json:"move_id,omitempty"`
	OperationIDs  []uuid.UUID `json:"operation_ids,omitempty"`
}

// expiry resolves a reservation TTL: ReserveDefaultTTL → setting, 0 → none.
func expiry(ttl time.Duration, cfg Settings, now time.Time) (*time.Time, error) {
	switch {
	case ttl == contracts.ReserveDefaultTTL:
		if cfg.ReservationTTLMinutes <= 0 {
			return nil, nil
		}
		t := now.Add(time.Duration(cfg.ReservationTTLMinutes) * time.Minute)
		return &t, nil
	case ttl == 0:
		return nil, nil
	case ttl < 0:
		return nil, apperr.Invalid("invalid reservation", apperr.Field("ttl", "invalid", "ttl must be >= 0"))
	}
	t := now.Add(ttl)
	return &t, nil
}

func validateReserve(req contracts.ReserveRequest) error {
	var fes []apperr.FieldError
	if r := strings.TrimSpace(req.Ref); r == "" || len(r) > 200 {
		fes = append(fes, apperr.Field("ref", "required", "ref is required (max 200 characters)"))
	}
	if len(req.Lines) == 0 || len(req.Lines) > maxReserveLines {
		fes = append(fes, apperr.Field("lines", "invalid", fmt.Sprintf("1..%d lines", maxReserveLines)))
	}
	for i, l := range req.Lines {
		if l.Qty <= 0 {
			fes = append(fes, apperr.Field(fmt.Sprintf("lines[%d].qty", i), "invalid", "qty must be > 0"))
		}
		if l.ProductID == uuid.Nil {
			fes = append(fes, apperr.Field(fmt.Sprintf("lines[%d].product_id", i), "required", "product_id is required"))
		}
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid reservation", fes...)
	}
	return nil
}

// Reserve holds stock all-or-nothing, idempotently by ref. Race-safe: quants are locked
// (SELECT … FOR UPDATE, ascending id) before availability is checked, and nothing is written before the
// check succeeds — so a failure leaves no trace even inside a caller's transaction.
func (s *service) Reserve(ctx context.Context, tenantID uuid.UUID, req contracts.ReserveRequest) (Reservation, error) {
	start := time.Now()
	res, result, err := s.reserve(ctx, tenantID, req)
	if s.reserveSecs != nil {
		s.reserveSecs.WithLabelValues(result).Observe(time.Since(start).Seconds())
	}
	inc(s.reserveTotal, result)
	return res, err
}

func (s *service) reserve(ctx context.Context, tenantID uuid.UUID, req contracts.ReserveRequest) (Reservation, string, error) {
	req.Ref = strings.TrimSpace(req.Ref)
	if err := validateReserve(req); err != nil {
		return Reservation{}, "error", err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Reservation{}, "error", err
	}
	now := s.now()
	exp, err := expiry(req.TTL, cfg, now)
	if err != nil {
		return Reservation{}, "error", err
	}
	var out Reservation
	result := "ok"
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		existing, found, err := s.st.reservationByRef(ctx, tx, req.Ref, true)
		if err != nil {
			return err
		}
		if found {
			switch existing.State {
			case contracts.ReservationActive:
				out, result = existing, "replayed"
				return nil
			case contracts.ReservationCommitted:
				return contracts.ErrReservationNotActive.WithMessage("reservation %q is already committed", req.Ref)
			}
		}
		acfg := cfg
		if req.AllowNegative { // a counter sale of a POS register that sells past the stock (ReserveRequest.AllowNegative)
			acfg.AllowNegativeStock = true
		}
		lines, short, err := s.allocate(ctx, tx, tenantID, acfg, req.Lines)
		if err != nil {
			return err
		}
		if !found {
			// A concurrent Reserve of the same ref may have committed while this one waited for the quant locks.
			// Each statement sees the latest committed rows (READ COMMITTED), so look again: replaying it is the
			// idempotent answer — reporting the stock it took as "insufficient" is not.
			cur, ok, err := s.st.reservationByRef(ctx, tx, req.Ref, false)
			if err != nil {
				return err
			}
			if ok {
				switch cur.State {
				case contracts.ReservationActive:
					out, result = cur, "replayed"
					return nil
				case contracts.ReservationCommitted:
					return contracts.ErrReservationNotActive.WithMessage("reservation %q is already committed", req.Ref)
				}
				return apperr.Conflict("reservation_ref_taken", "a concurrent request changed this reservation; retry")
			}
		}
		if len(short) > 0 {
			result = "insufficient"
			return insufficient(short, nil)
		}
		r := Reservation{ID: newID(), Ref: req.Ref, State: contracts.ReservationActive, ExpiresAt: exp, CreatedAt: now,
			UpdatedAt: now, Lines: lines, AllowNegative: req.AllowNegative}
		if found {
			r.ID, r.CreatedAt = existing.ID, existing.CreatedAt
			if err := s.st.reviveReservation(ctx, tx, r.ID, exp, r.AllowNegative, now); err != nil {
				return err
			}
		} else {
			inserted, err := s.st.insertReservation(ctx, tx, tenantID, r)
			if err != nil {
				return err
			}
			if !inserted { // a concurrent Reserve with the same ref won the insert
				cur, ok, err := s.st.reservationByRef(ctx, tx, req.Ref, false)
				if err != nil {
					return err
				}
				if !ok {
					return apperr.Conflict("reservation_ref_taken", "a concurrent reservation with this ref is in progress")
				}
				out, result = cur, "replayed"
				return nil
			}
		}
		if err := s.st.insertReservationLines(ctx, tx, tenantID, r.ID, lines); err != nil {
			return err
		}
		deltas := map[uuid.UUID]qty.Qty{}
		for _, l := range lines {
			if l.QuantID != nil {
				deltas[*l.QuantID] = deltas[*l.QuantID].Add(l.Qty)
			}
		}
		if err := s.st.addReserved(ctx, tx, deltas, now); err != nil {
			return err
		}
		evt := reservationEvent{ReservationID: r.ID, Ref: r.Ref, ExpiresAt: r.ExpiresAt}
		for _, l := range r.toContract().Lines {
			evt.Lines = append(evt.Lines, reservationLineE{ProductID: l.ProductID, WarehouseID: l.WarehouseID, Qty: l.Qty})
		}
		evt.Lines = nonNil(evt.Lines)
		if err := s.publish(ctx, tx, tenantID, EvtReservationCreated, r.ID.String(), evt); err != nil {
			return err
		}
		if r.ExpiresAt != nil {
			if err := s.enqueue(ctx, tx, tenantID, jobs.Job{Kind: JobExpireReservation, RunAt: *r.ExpiresAt,
				UniqueKey: fmt.Sprintf("%s:%s:%d", JobExpireReservation, r.ID, r.ExpiresAt.UnixMilli()),
				Payload:   jobs.MustJSON(map[string]any{"reservation_id": r.ID, "ref": r.Ref})}); err != nil {
				return err
			}
		}
		out = r
		return nil
	})
	if err != nil && result == "ok" {
		result = "error"
	}
	return out, result, err
}

// allocate locks the quants of the requested products and allocates lines (no writes unless negative stock is
// allowed and a missing quant must be created). Returns shortages when stock is insufficient.
//
// A line with a warehouse is served from that warehouse only. A line without one is served by stock
// (contracts.ReserveLine: "default warehouse first"): the default warehouse when it can serve the whole line, else
// the first other active warehouse (by code) that can, else split across warehouses default first — so
// Reserve(nil) and Available(nil), which sums every warehouse, agree.
func (s *service) allocate(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, req []contracts.ReserveLine) ([]ReservationLine, []shortage, error) {
	pids := make([]uuid.UUID, 0, len(req))
	for _, l := range req {
		pids = append(pids, l.ProductID)
	}
	products, err := s.st.productsByIDs(ctx, tx, uniq(pids))
	if err != nil {
		return nil, nil, err
	}
	var auto []Warehouse // candidates for lines without a warehouse: the default first
	candidates := func() ([]Warehouse, error) {
		if auto != nil {
			return auto, nil
		}
		d, err := s.defaultWarehouse(ctx, tx, cfg)
		if err != nil {
			return nil, err
		}
		ws, err := s.st.listWarehouses(ctx, tx, false)
		if err != nil {
			return nil, err
		}
		auto = []Warehouse{d}
		for _, w := range ws {
			if w.ID != d.ID {
				auto = append(auto, w)
			}
		}
		return auto, nil
	}
	whs := map[uuid.UUID]Warehouse{}
	resolveWH := func(id uuid.UUID) (Warehouse, error) {
		if w, ok := whs[id]; ok {
			return w, nil
		}
		w, err := s.st.getWarehouse(ctx, tx, id)
		if err != nil {
			return w, err
		}
		if w.ArchivedAt != nil {
			return w, apperr.Unprocessable("warehouse_archived", "warehouse "+w.Code+" is archived")
		}
		whs[id] = w
		return w, nil
	}
	type group struct {
		lineNo    int
		product   Product
		warehouse *Warehouse // nil: stock chooses among the candidates
		qty       qty.Qty
	}
	var groups []*group
	byKey := map[[2]uuid.UUID]*group{}
	whIDs := []uuid.UUID{}
	for i, l := range req {
		p, ok := products[l.ProductID]
		if !ok {
			return nil, nil, contracts.ErrProductNotFound.WithMessage("lines[%d]: product %s not found", i, l.ProductID)
		}
		if p.ArchivedAt != nil {
			return nil, nil, apperr.Unprocessable("product_archived", fmt.Sprintf("lines[%d]: %s is archived", i, p.SKU))
		}
		if p.VariantCount > 0 {
			return nil, nil, contracts.ErrVariantRequired.WithMessage("lines[%d]: %s has variants; reserve a size/colour variant", i, p.SKU)
		}
		if p.Type == TypeService {
			continue // services hold no stock
		}
		k := [2]uuid.UUID{p.ID, uuid.Nil}
		var wp *Warehouse
		if l.WarehouseID != nil {
			w, err := resolveWH(*l.WarehouseID)
			if err != nil {
				return nil, nil, err
			}
			wp, k[1] = &w, w.ID
		}
		g, ok := byKey[k]
		if !ok {
			g = &group{lineNo: i, product: p, warehouse: wp}
			byKey[k] = g
			groups = append(groups, g)
			if wp != nil {
				whIDs = append(whIDs, wp.ID)
			} else {
				ws, err := candidates()
				if err != nil {
					return nil, nil, err
				}
				for _, w := range ws {
					whIDs = append(whIDs, w.ID)
				}
			}
		}
		g.qty = g.qty.Add(l.Qty)
	}
	if len(groups) == 0 {
		return []ReservationLine{}, nil, nil
	}
	var stockPIDs []uuid.UUID
	for _, g := range groups {
		if g.product.Tracked() {
			stockPIDs = append(stockPIDs, g.product.ID)
		}
	}
	locs, err := s.st.stockLocations(ctx, tx, uniq(whIDs))
	if err != nil {
		return nil, nil, err
	}
	var locIDs []uuid.UUID
	primary := map[uuid.UUID]bool{}
	whOf := map[uuid.UUID]uuid.UUID{}
	for w, ls := range locs {
		for _, l := range ls {
			locIDs = append(locIDs, l.ID)
			whOf[l.ID] = w
			if l.IsPrimary {
				primary[l.ID] = true
			}
		}
	}
	var quants []quantRow
	if len(stockPIDs) > 0 && len(locIDs) > 0 {
		if quants, err = s.st.lockQuants(ctx, tx, uniq(stockPIDs), locIDs); err != nil {
			return nil, nil, err
		}
	}
	left := map[uuid.UUID]qty.Qty{}
	for _, q := range quants {
		left[q.ID] = q.available()
	}
	candsIn := func(pid, wid uuid.UUID) []quantRow {
		var cands []quantRow
		for _, q := range quants {
			if q.ProductID == pid && whOf[q.LocationID] == wid {
				cands = append(cands, q)
			}
		}
		sortQuants(cands, primary)
		return cands
	}
	availIn := func(pid, wid uuid.UUID) qty.Qty {
		var a qty.Qty
		for _, q := range candsIn(pid, wid) {
			a = a.Add(max(left[q.ID], 0))
		}
		return a
	}
	var out []ReservationLine
	// take allocates up to need of g's product from warehouse wid and returns what is still missing.
	take := func(g *group, wid uuid.UUID, need qty.Qty) qty.Qty {
		for _, q := range candsIn(g.product.ID, wid) {
			if need <= 0 {
				break
			}
			n := min(left[q.ID], need)
			if n <= 0 {
				continue
			}
			left[q.ID] -= n
			need -= n
			qid, lid := q.ID, q.LocationID
			out = append(out, ReservationLine{ProductID: g.product.ID, WarehouseID: wid, LocationID: &lid, LotID: q.LotID,
				QuantID: &qid, Qty: n, LineNo: g.lineNo})
		}
		return need
	}
	var short []shortage
	for _, g := range groups {
		var order []Warehouse // warehouses to draw from, in order
		if g.warehouse != nil {
			if len(locs[g.warehouse.ID]) == 0 {
				return nil, nil, apperr.Unprocessable("warehouse_has_no_location", "warehouse "+g.warehouse.Code+" has no stock location")
			}
			order = []Warehouse{*g.warehouse}
		} else {
			ws, err := candidates()
			if err != nil {
				return nil, nil, err
			}
			for _, w := range ws {
				if len(locs[w.ID]) > 0 {
					order = append(order, w)
				}
			}
			if len(order) == 0 {
				return nil, nil, apperr.Unprocessable("warehouse_has_no_location", "warehouse "+ws[0].Code+" has no stock location")
			}
		}
		first := order[0]
		primaryLoc := locs[first.ID][0] // ordered is_primary DESC
		if !g.product.Tracked() {       // consumables: recorded, never enforced
			lid := primaryLoc.ID
			out = append(out, ReservationLine{ProductID: g.product.ID, WarehouseID: first.ID, LocationID: &lid, Qty: g.qty, LineNo: g.lineNo})
			continue
		}
		need := g.qty
		if len(order) > 1 && availIn(g.product.ID, first.ID) < need {
			// prefer ONE warehouse that can serve the whole line (one parcel); else split, default first
			for _, w := range order[1:] {
				if availIn(g.product.ID, w.ID) >= need {
					order = []Warehouse{w}
					break
				}
			}
		}
		for _, w := range order {
			if need <= 0 {
				break
			}
			need = take(g, w.ID, need)
		}
		if need > 0 {
			if !cfg.AllowNegativeStock {
				var wid *uuid.UUID
				if g.warehouse != nil {
					id := g.warehouse.ID
					wid = &id
				}
				short = append(short, shortage{ProductID: g.product.ID, SKU: g.product.SKU, WarehouseID: wid,
					Requested: g.qty, Available: g.qty.Sub(need)})
				continue
			}
			// negative stock allowed: over-reserve on the first warehouse's primary location (untracked quant)
			k := quantKey{g.product.ID, primaryLoc.ID, uuid.Nil}
			qs, err := s.st.ensureQuantsLocked(ctx, tx, tenantID, []quantKey{k}, s.now())
			if err != nil {
				return nil, nil, err
			}
			q := qs[k]
			qid, lid := q.ID, primaryLoc.ID
			out = append(out, ReservationLine{ProductID: g.product.ID, WarehouseID: first.ID, LocationID: &lid, QuantID: &qid,
				Qty: need, LineNo: g.lineNo})
		}
	}
	return out, short, nil
}
