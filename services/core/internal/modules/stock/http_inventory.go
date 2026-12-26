package stock

import (
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// --- inventory ----------------------------------------------------------------------

func (m *Module) listBranches(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	arch, err := httpx.QueryBool(r, "include_archived", false)
	if err != nil {
		return err
	}
	bs, err := m.svc.ListBranches(r.Context(), tid, arch)
	return httpx.Reply(w, httpx.Page[Branch]{Data: bs}, err)
}

func (m *Module) createBranch(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreateBranch)
}

func (m *Module) getBranch(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetBranch)
}

func (m *Module) updateBranch(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdateBranch)
}

func (m *Module) listWarehouses(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	arch, err := httpx.QueryBool(r, "include_archived", false)
	if err != nil {
		return err
	}
	ws, err := m.svc.ListWarehouses(r.Context(), tid, arch)
	return httpx.Reply(w, httpx.Page[Warehouse]{Data: ws}, err)
}

func (m *Module) createWarehouse(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreateWarehouse)
}

func (m *Module) getWarehouse(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetWarehouse)
}

func (m *Module) updateWarehouse(w http.ResponseWriter, r *http.Request) error {
	return httpx.ApplyID(w, r, http.StatusOK, m.svc.UpdateWarehouse)
}

func (m *Module) listLocations(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	wid, err := httpx.QueryUUID(r, "warehouse_id")
	if err != nil {
		return err
	}
	ls, err := m.svc.ListLocations(r.Context(), tid, wid, strings.TrimSpace(r.URL.Query().Get("kind")))
	return httpx.Reply(w, httpx.Page[Location]{Data: ls}, err)
}

func (m *Module) createLocation(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreateLocation)
}

func (m *Module) listQuants(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, err := httpx.QueryInt(r, "limit", 200)
	if err != nil {
		return err
	}
	if limit < 1 || limit > 1000 {
		return apperr.Invalid("invalid limit", apperr.Field("limit", "out_of_range", "limit must be between 1 and 1000"))
	}
	var f QuantFilter
	if f.ProductID, err = httpx.QueryUUID(r, "product_id"); err != nil {
		return err
	}
	if f.WarehouseID, err = httpx.QueryUUID(r, "warehouse_id"); err != nil {
		return err
	}
	if f.LocationID, err = httpx.QueryUUID(r, "location_id"); err != nil {
		return err
	}
	if f.NonZero, err = httpx.QueryBool(r, "nonzero", true); err != nil {
		return err
	}
	qs, err := m.svc.ListQuants(r.Context(), tid, f, limit)
	return httpx.Reply(w, httpx.Page[Quant]{Data: qs}, err)
}

func (m *Module) stockLevels(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var ids []uuid.UUID
	for _, v := range r.URL.Query()["product_id"] {
		for _, part := range strings.Split(v, ",") {
			id, err := uuid.Parse(strings.TrimSpace(part))
			if err != nil {
				return apperr.Invalid("invalid id", apperr.Field("product_id", "invalid_id", "comma-separated product ids"))
			}
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > 200 {
		return apperr.Invalid("invalid request", apperr.Field("product_id", "required", "1..200 product ids"))
	}
	lv, err := m.svc.StockLevels(r.Context(), tid, ids)
	if err != nil {
		return err
	}
	out := map[string][]StockLevel{}
	for _, id := range ids {
		out[id.String()] = nonNil(lv[id])
	}
	return httpx.OK(w, map[string]any{"data": out})
}

func (m *Module) available(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	pid, err := httpx.QueryUUID(r, "product_id")
	if err != nil {
		return err
	}
	if pid == nil {
		return apperr.Invalid("invalid request", apperr.Field("product_id", "required", "product_id is required"))
	}
	wid, err := httpx.QueryUUID(r, "warehouse_id")
	if err != nil {
		return err
	}
	q, err := m.svc.Available(r.Context(), tid, *pid, wid)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"product_id": pid, "warehouse_id": wid, "available": q})
}

func (m *Module) listMoves(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var f MoveFilter
	if f.ProductID, err = httpx.QueryUUID(r, "product_id"); err != nil {
		return err
	}
	if f.LocationID, err = httpx.QueryUUID(r, "location_id"); err != nil {
		return err
	}
	if f.OperationID, err = httpx.QueryUUID(r, "operation_id"); err != nil {
		return err
	}
	if f.BranchID, err = httpx.QueryUUID(r, "branch_id"); err != nil {
		return err
	}
	q := r.URL.Query()
	f.Kind, f.State, f.Ref = strings.TrimSpace(q.Get("kind")), strings.TrimSpace(q.Get("state")), strings.TrimSpace(q.Get("ref"))
	after, err := httpx.After[opCursor](cursor)
	if err != nil {
		return err
	}
	ms, err := m.svc.ListMoves(r.Context(), tid, f, after, limit+1)
	return httpx.ReplyPage(w, ms, limit, err, func(x Move) any { return opCursor{At: x.CreatedAt, ID: x.ID} })
}

func (m *Module) createOperation(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreateOperation)
}

func (m *Module) listOperations(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var f OperationFilter
	q := r.URL.Query()
	f.Kind, f.State, f.Ref = strings.TrimSpace(q.Get("kind")), strings.TrimSpace(q.Get("state")), strings.TrimSpace(q.Get("ref"))
	if f.WarehouseID, err = httpx.QueryUUID(r, "warehouse_id"); err != nil {
		return err
	}
	if f.BranchID, err = httpx.QueryUUID(r, "branch_id"); err != nil {
		return err
	}
	after, err := httpx.After[opCursor](cursor)
	if err != nil {
		return err
	}
	ops, err := m.svc.ListOperations(r.Context(), tid, f, after, limit+1)
	return httpx.ReplyPage(w, ops, limit, err, func(o Operation) any { return opCursor{At: o.CreatedAt, ID: o.ID} })
}

func (m *Module) getOperation(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetOperation)
}

func (m *Module) listReservations(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	f := ReservationFilter{State: strings.TrimSpace(r.URL.Query().Get("state")), Ref: strings.TrimSpace(r.URL.Query().Get("ref"))}
	after, err := httpx.After[opCursor](cursor)
	if err != nil {
		return err
	}
	rs, err := m.svc.ListReservations(r.Context(), tid, f, after, limit+1)
	return httpx.ReplyPage(w, rs, limit, err, func(x Reservation) any { return opCursor{At: x.CreatedAt, ID: x.ID} })
}

// reservationInput is POST /reservations (a manual hold, e.g. for a phone order).
type reservationInput struct {
	Ref        string                  `json:"ref"`
	Lines      []contracts.ReserveLine `json:"lines"`
	TTLMinutes *int                    `json:"ttl_minutes,omitempty"` // absent = reservation_ttl_minutes; 0 = no expiry
}

func (m *Module) createReservation(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in reservationInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	// refs "order:…" and "live:…" belong to sales and live: a manual hold under such a ref would be "replayed" to
	// the owning module as if it were its own reservation.
	if ref := strings.ToLower(strings.TrimSpace(in.Ref)); strings.HasPrefix(ref, "order:") || strings.HasPrefix(ref, "live:") {
		return apperr.Invalid("invalid reservation", apperr.Field("ref", "reserved_ref",
			"refs starting with order: or live: are reserved for sales and live; use another prefix (e.g. phone:…)"))
	}
	ttl := contracts.ReserveDefaultTTL
	if in.TTLMinutes != nil {
		if *in.TTLMinutes < 0 || *in.TTLMinutes > 60*24*30 {
			return apperr.Invalid("invalid reservation", apperr.Field("ttl_minutes", "out_of_range", "0..43200"))
		}
		ttl = time.Duration(*in.TTLMinutes) * time.Minute
	}
	res, err := m.svc.Reserve(r.Context(), tid, contracts.ReserveRequest{Ref: in.Ref, Lines: in.Lines, TTL: ttl})
	return httpx.ReplyStatus(w, http.StatusCreated, res, err)
}

func (m *Module) getReservation(w http.ResponseWriter, r *http.Request) error {
	return httpx.CallID(w, r, m.svc.GetReservation)
}

func (m *Module) releaseReservation(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	res, err := m.svc.GetReservation(r.Context(), tid, id)
	if err != nil {
		return err
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "released_by_user"
	}
	reason = truncateRunes(reason, 200)
	out, err := m.svc.Release(r.Context(), tid, res.Ref, reason)
	return httpx.Reply(w, out, err)
}

func (m *Module) commitReservation(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := httpx.TenantAndID(r)
	if err != nil {
		return err
	}
	res, err := m.svc.GetReservation(r.Context(), tid, id)
	if err != nil {
		return err
	}
	if _, err := m.svc.Commit(r.Context(), tid, res.Ref); err != nil {
		return err
	}
	out, err := m.svc.GetReservation(r.Context(), tid, id)
	return httpx.Reply(w, out, err)
}

func (m *Module) listLots(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	pid, err := httpx.QueryUUID(r, "product_id")
	if err != nil {
		return err
	}
	ls, err := m.svc.ListLots(r.Context(), tid, pid)
	return httpx.Reply(w, httpx.Page[Lot]{Data: ls}, err)
}

func (m *Module) createLot(w http.ResponseWriter, r *http.Request) error {
	return httpx.Apply(w, r, http.StatusCreated, m.svc.CreateLot)
}
