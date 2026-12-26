package stock

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ---------------------------------------------------------------------------
// operations (moves)
// ---------------------------------------------------------------------------

// OperationLineInput is one product line of POST /moves.
type OperationLineInput struct {
	ProductID uuid.UUID `json:"product_id" ts:"!"`
	// Qty is the quantity moved; for adjustments it is the signed delta (alternative: CountedQty).
	Qty        *qty.Qty `json:"qty,omitempty" ts:"QtyInput"`
	CountedQty *qty.Qty `json:"counted_qty,omitempty" ts:"QtyInput"` // adjustments: set on-hand to this count
	// Locations: explicit ids, or warehouses (their primary stock location).
	LocationID      *uuid.UUID `json:"location_id,omitempty"` // adjustment / write_off / receipt target
	WarehouseID     *uuid.UUID `json:"warehouse_id,omitempty"`
	FromLocationID  *uuid.UUID `json:"from_location_id,omitempty"` // transfers
	ToLocationID    *uuid.UUID `json:"to_location_id,omitempty"`
	FromWarehouseID *uuid.UUID `json:"from_warehouse_id,omitempty"`
	ToWarehouseID   *uuid.UUID `json:"to_warehouse_id,omitempty"`
	LotID           *uuid.UUID `json:"lot_id,omitempty"`
	LotCode         string     `json:"lot_code,omitempty"`
	LotExpiresOn    *string    `json:"lot_expires_on,omitempty"`
	UnitCostMinor   *int64     `json:"unit_cost_minor,omitempty"` // receipts: purchase cost (moving average)
}

// OperationInput is POST /moves: an internal transfer, inventory adjustment, write-off or manual receipt,
// applied (done) immediately. BranchID is the branch the operation is done for: lines that name neither a location
// nor a warehouse land in (or, for transfers, leave from) its default warehouse, and a line whose warehouse — the
// one it counts, receives into, writes off from or, for a transfer, leaves from — is in another branch is refused
// (422 branch_mismatch), whichever line it is; a transfer may send goods to another branch's warehouse. Without it
// the operation takes its warehouse's branch.
type OperationInput struct {
	Kind     string               `json:"kind" ts:"! 'adjustment' | 'receipt' | 'transfer' | 'write_off'"` // transfer | adjustment | write_off | receipt
	Ref      string               `json:"ref,omitempty"`
	Note     string               `json:"note,omitempty"`
	BranchID *uuid.UUID           `json:"branch_id,omitempty"`
	Lines    []OperationLineInput `json:"lines" ts:"!"`
}

// plannedMove is a move about to be applied.
type plannedMove struct {
	Move
	product Product
	from    Location
	to      Location
	// consumeReserved: the decrease also releases this much reserved_qty (reservation commit).
	consumeReserved bool
	quantID         *uuid.UUID // commit: the reserved quant
	// keepLot: the move's lot (nil included) is already decided and is never split across the location's quants —
	// a transfer takes out of transit exactly the lots it dispatched, whatever other transfers hold there (B6)
	keepLot bool
}

// opSpec describes an operation to record.
type opSpec struct {
	Kind            string
	Ref             string
	Note            string
	IdemKey         string
	BranchID        *uuid.UUID // nil = the warehouse's branch, else the default branch
	WarehouseID     *uuid.UUID
	ReservationID   *uuid.UUID
	PurchaseOrderID *uuid.UUID
	OrderID         *uuid.UUID // for stock.move.completed
	CreatedBy       string
	// deferEvents, when set, collects the operation's stock.move.completed events instead of publishing them
	// (the caller merges several operations into one event with publishMerged).
	deferEvents *[]moveCompletedEvent
}

func (s *service) ListOperations(ctx context.Context, tenantID uuid.UUID, f OperationFilter, after *opCursor, limit int) ([]Operation, error) {
	var out []Operation
	var err error
	if f.BranchIDs, err = httpx.BranchScopeFrom(ctx).Narrow(f.BranchID); err != nil { // B2
		return nil, err
	}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listOperations(ctx, tx, f, after, limit)
		return err
	})
	return out, err
}

func (s *service) GetOperation(ctx context.Context, tenantID, id uuid.UUID) (Operation, error) {
	out, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Operation, error) { return s.st.getOperation(ctx, tx, id, false) })
	if err != nil {
		return out, err
	}
	return out, httpx.BranchScopeFrom(ctx).Check(out.BranchID) // B2
}

func (s *service) ListMoves(ctx context.Context, tenantID uuid.UUID, f MoveFilter, after *opCursor, limit int) ([]Move, error) {
	var out []Move
	var err error
	if f.BranchIDs, err = httpx.BranchScopeFrom(ctx).Narrow(f.BranchID); err != nil { // B2
		return nil, err
	}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listMoves(ctx, tx, f, after, limit)
		return err
	})
	return out, err
}

// CreateOperation validates, plans and applies a manual operation.
func (s *service) CreateOperation(ctx context.Context, tenantID uuid.UUID, in OperationInput) (Operation, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Operation{}, err
	}
	kind := strings.ToLower(strings.TrimSpace(in.Kind))
	switch kind {
	case OpTransfer, OpAdjustment, OpWriteOff, OpReceipt:
	default:
		return Operation{}, apperr.Invalid("invalid operation", apperr.Field("kind", "invalid", "kind is transfer, adjustment, write_off or receipt"))
	}
	if len(in.Lines) == 0 || len(in.Lines) > maxOpLines {
		return Operation{}, apperr.Invalid("invalid operation", apperr.Field("lines", "invalid", fmt.Sprintf("1..%d lines", maxOpLines)))
	}
	if utf8.RuneCountInString(strings.TrimSpace(in.Ref)) > 200 || utf8.RuneCountInString(strings.TrimSpace(in.Note)) > 2000 {
		return Operation{}, apperr.Invalid("invalid operation", apperr.Field("ref", "too_long", "ref ≤ 200, note ≤ 2000 characters"))
	}
	lots := s.flag(ctx, tenantID, FlagLotsSerials)
	var op Operation
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var branch *Branch
		var fallback *uuid.UUID
		if in.BranchID != nil {
			b, err := s.resolveBranch(ctx, tx, tenantID, in.BranchID)
			if err != nil {
				return err
			}
			branch, fallback = &b, b.DefaultWarehouseID
		}
		moves, wh, err := s.planManual(ctx, tx, tenantID, cfg, kind, in.Lines, lots, fallback)
		if err != nil {
			return err
		}
		if branch != nil {
			if err := s.checkBranchWarehouses(ctx, tx, *branch, moves); err != nil {
				return err
			}
		}
		if err := s.checkIncomingSerials(ctx, tx, moves); err != nil {
			return err
		}
		if len(moves) == 0 {
			return apperr.Unprocessable("nothing_to_move", "every line is already at the counted quantity")
		}
		op, err = s.recordOperation(ctx, tx, tenantID, cfg, opSpec{Kind: kind, Ref: strings.TrimSpace(in.Ref),
			Note: strings.TrimSpace(in.Note), BranchID: in.BranchID, WarehouseID: wh}, moves)
		if err != nil {
			return err
		}
		if err := httpx.BranchScopeFrom(ctx).Check(op.BranchID); err != nil { // B2: the operation's branch is the caller's (rolls back)
			return err
		}
		if err := s.scheduleReorderCheck(ctx, tx, tenantID); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.operation.done", "stock.operation", op.ID.String(), nil,
			map[string]any{"kind": op.Kind, "ref": op.Ref, "moves": len(op.Moves)})
	})
	return op, err
}

// checkBranchWarehouses refuses an operation done for a branch when any of its lines works in another branch's
// warehouse (422 branch_mismatch) — every line, not only the first, which decides the operation's warehouse. A line's
// warehouse is the stock location it counts, receives into or writes off from; a transfer's is where the goods leave
// from (its destination may be another branch's: goods sent there).
func (s *service) checkBranchWarehouses(ctx context.Context, tx pgx.Tx, branch Branch, moves []plannedMove) error {
	seen := map[uuid.UUID]bool{}
	for _, m := range moves {
		whID := m.from.WarehouseID
		if whID == nil {
			whID = m.to.WarehouseID
		}
		if whID == nil || seen[*whID] {
			continue
		}
		seen[*whID] = true
		w, err := s.st.getWarehouse(ctx, tx, *whID)
		if err != nil {
			return err
		}
		if w.BranchID != branch.ID {
			return apperr.Unprocessable("branch_mismatch", "warehouse "+w.Code+" belongs to another branch than "+branch.Code)
		}
	}
	return nil
}

// stockLocation resolves an explicit location or a warehouse's primary stock location.
func (s *service) stockLocation(ctx context.Context, tx pgx.Tx, locID, whID *uuid.UUID, field string) (Location, error) {
	switch {
	case locID != nil:
		l, err := s.st.getLocation(ctx, tx, *locID)
		if err != nil {
			return l, err
		}
		if l.ArchivedAt != nil {
			return l, apperr.Unprocessable("location_archived", "location "+l.Code+" is archived")
		}
		return l, nil
	case whID != nil:
		w, err := s.st.getWarehouse(ctx, tx, *whID)
		if err != nil {
			return Location{}, err
		}
		if w.ArchivedAt != nil {
			return Location{}, apperr.Unprocessable("warehouse_archived", "warehouse "+w.Code+" is archived")
		}
		return s.st.primaryLocation(ctx, tx, w.ID)
	}
	return Location{}, apperr.Invalid("invalid operation", apperr.Field(field, "required", "a location_id or warehouse_id is required"))
}

// planManual turns POST /moves lines into planned moves (lot splitting happens in applyMoves). fallbackWH, when
// set, is the warehouse of lines that name neither a location nor a warehouse (the operation's branch default).
func (s *service) planManual(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, kind string,
	lines []OperationLineInput, lots bool, fallbackWH *uuid.UUID) ([]plannedMove, *uuid.UUID, error) {
	pids := make([]uuid.UUID, 0, len(lines))
	for i, l := range lines {
		pids = append(pids, l.ProductID)
		if fallbackWH == nil {
			continue
		}
		if kind == OpTransfer {
			if l.FromLocationID == nil && l.FromWarehouseID == nil {
				lines[i].FromWarehouseID = fallbackWH
			}
		} else if l.LocationID == nil && l.WarehouseID == nil {
			lines[i].WarehouseID = fallbackWH
		}
	}
	products, err := s.st.productsByIDs(ctx, tx, pids)
	if err != nil {
		return nil, nil, err
	}
	var wh *uuid.UUID
	setWH := func(l Location) {
		if wh == nil && l.WarehouseID != nil {
			id := *l.WarehouseID
			wh = &id
		}
	}
	var out []plannedMove
	for i, in := range lines {
		f := fmt.Sprintf("lines[%d]", i)
		p, ok := products[in.ProductID]
		if !ok {
			return nil, nil, contracts.ErrProductNotFound.WithMessage("%s: product %s not found", f, in.ProductID)
		}
		if p.Type == TypeService {
			return nil, nil, apperr.Invalid("invalid operation", apperr.Field(f+".product_id", "service", p.SKU+" is a service: it has no stock"))
		}
		if p.VariantCount > 0 {
			return nil, nil, contracts.ErrVariantRequired.WithMessage("%s: %s has variants; move a size/colour variant", f, p.SKU)
		}
		mv := plannedMove{product: p, Move: Move{ProductID: p.ID, SKU: p.SKU, Kind: kind, Currency: p.Currency,
			UnitCostMinor: p.CostMinor}}
		var lot *Lot
		if in.LotID != nil {
			l, err := s.st.getLot(ctx, tx, *in.LotID)
			if err != nil {
				return nil, nil, err
			}
			if l.ProductID != p.ID {
				return nil, nil, apperr.Invalid("invalid operation", apperr.Field(f+".lot_id", "mismatch", "lot belongs to another product"))
			}
			lot = &l
		} else if in.LotCode != "" {
			if !lots {
				return nil, nil, s.requireFlag(ctx, tenantID, FlagLotsSerials, "lot/serial tracking")
			}
			l, err := s.ensureLot(ctx, tx, tenantID, p, in.LotCode, in.LotExpiresOn, false)
			if err != nil {
				return nil, nil, err
			}
			lot = &l
		}
		if lot != nil {
			mv.LotID = &lot.ID
		}
		positive := func(q *qty.Qty) (qty.Qty, error) {
			if q == nil || *q <= 0 {
				return 0, apperr.Invalid("invalid operation", apperr.Field(f+".qty", "invalid", "qty must be > 0"))
			}
			return *q, nil
		}
		switch kind {
		case OpTransfer:
			from, err := s.stockLocation(ctx, tx, in.FromLocationID, in.FromWarehouseID, f+".from_location_id")
			if err != nil {
				return nil, nil, err
			}
			to, err := s.stockLocation(ctx, tx, in.ToLocationID, in.ToWarehouseID, f+".to_location_id")
			if err != nil {
				return nil, nil, err
			}
			if from.ID == to.ID {
				return nil, nil, apperr.Invalid("invalid operation", apperr.Field(f+".to_location_id", "same_location", "from and to are the same location"))
			}
			if !holdsStock(from.Kind) || !holdsStock(to.Kind) {
				return nil, nil, apperr.Invalid("invalid operation", apperr.Field(f, "invalid", "transfers move stock between internal/transit locations"))
			}
			if mv.Qty, err = positive(in.Qty); err != nil {
				return nil, nil, err
			}
			mv.from, mv.to = from, to
			setWH(from)
		case OpAdjustment:
			loc, err := s.stockLocation(ctx, tx, in.LocationID, in.WarehouseID, f+".location_id")
			if err != nil {
				return nil, nil, err
			}
			if !holdsStock(loc.Kind) {
				return nil, nil, apperr.Invalid("invalid operation", apperr.Field(f+".location_id", "invalid", "adjust an internal or transit location"))
			}
			adj, err := s.virtualLocation(ctx, tx, tenantID, LocCodeAdjustment)
			if err != nil {
				return nil, nil, err
			}
			var delta qty.Qty
			switch {
			case in.CountedQty != nil && in.Qty != nil:
				return nil, nil, apperr.Invalid("invalid operation", apperr.Field(f, "invalid", "give qty (delta) or counted_qty, not both"))
			case in.CountedQty != nil:
				if *in.CountedQty < 0 {
					return nil, nil, apperr.Invalid("invalid operation", apperr.Field(f+".counted_qty", "invalid", "counted_qty must be >= 0"))
				}
				cur, err := s.currentQty(ctx, tx, p.ID, loc.ID, mv.LotID)
				if err != nil {
					return nil, nil, err
				}
				delta = in.CountedQty.Sub(cur)
			case in.Qty != nil:
				delta = *in.Qty
			default:
				return nil, nil, apperr.Invalid("invalid operation", apperr.Field(f+".qty", "required", "qty (signed delta) or counted_qty is required"))
			}
			if delta == 0 {
				continue
			}
			if delta > 0 {
				mv.from, mv.to, mv.Qty = adj, loc, delta
			} else {
				mv.from, mv.to, mv.Qty = loc, adj, delta.Neg()
			}
			setWH(loc)
		case OpWriteOff:
			loc, err := s.stockLocation(ctx, tx, in.LocationID, in.WarehouseID, f+".location_id")
			if err != nil {
				return nil, nil, err
			}
			scrap, err := s.virtualLocation(ctx, tx, tenantID, LocCodeScrap)
			if err != nil {
				return nil, nil, err
			}
			if mv.Qty, err = positive(in.Qty); err != nil {
				return nil, nil, err
			}
			mv.from, mv.to = loc, scrap
			setWH(loc)
		case OpReceipt:
			loc, err := s.stockLocation(ctx, tx, in.LocationID, in.WarehouseID, f+".location_id")
			if err != nil {
				return nil, nil, err
			}
			vendors, err := s.virtualLocation(ctx, tx, tenantID, LocCodeVendors)
			if err != nil {
				return nil, nil, err
			}
			if mv.Qty, err = positive(in.Qty); err != nil {
				return nil, nil, err
			}
			if in.UnitCostMinor != nil {
				if *in.UnitCostMinor < 0 {
					return nil, nil, apperr.Invalid("invalid operation", apperr.Field(f+".unit_cost_minor", "invalid", "must be >= 0"))
				}
				mv.UnitCostMinor = *in.UnitCostMinor
			}
			mv.from, mv.to = vendors, loc
			setWH(loc)
		}
		if lots && p.Tracking != TrackNone && !holdsStock(mv.from.Kind) && mv.LotID == nil {
			return nil, nil, apperr.Invalid("invalid operation", apperr.Field(f+".lot_code", "required",
				p.SKU+" is "+p.Tracking+"-tracked: give lot_id or lot_code for incoming stock"))
		}
		if p.Tracking == TrackSerial && mv.LotID != nil && mv.Qty != qty.Int(1) {
			return nil, nil, apperr.Invalid("invalid operation", apperr.Field(f+".qty", "serial", "a serial number moves exactly 1 unit"))
		}
		out = append(out, mv)
	}
	return out, wh, nil
}

// checkIncomingSerials rejects stock entering the books under a serial number that is already on hand, or twice in
// one operation: a serial identifies exactly one unit.
func (s *service) checkIncomingSerials(ctx context.Context, tx pgx.Tx, moves []plannedMove) error {
	seen := map[uuid.UUID]bool{}
	for _, m := range moves {
		if m.product.Tracking != TrackSerial || m.LotID == nil || holdsStock(m.from.Kind) || !holdsStock(m.to.Kind) {
			continue
		}
		dup := seen[*m.LotID]
		seen[*m.LotID] = true
		if !dup {
			on, err := s.st.lotOnHand(ctx, tx, *m.LotID)
			if err != nil {
				return err
			}
			dup = on > 0
		}
		if dup {
			return apperr.Unprocessable("serial_in_stock", fmt.Sprintf("%s: this serial number is already in stock", m.SKU))
		}
	}
	return nil
}

func (s *service) currentQty(ctx context.Context, tx pgx.Tx, productID, locationID uuid.UUID, lotID *uuid.UUID) (qty.Qty, error) {
	var q qty.Qty
	err := tx.QueryRow(ctx, `SELECT coalesce(sum(qty), 0) FROM stock.quants WHERE product_id = $1 AND location_id = $2
		AND ($3::uuid IS NULL OR lot_id = $3)`, productID, locationID, lotID).Scan(&q)
	return q, err
}

// moveLine is one line of stock.move.completed.
type moveLine struct {
	ProductID     uuid.UUID  `json:"product_id"`
	VariantID     *uuid.UUID `json:"variant_id"`
	SKU           string     `json:"sku"`
	Qty           qty.Qty    `json:"qty"`
	UnitCostMinor int64      `json:"unit_cost_minor"`
	LineCostMinor int64      `json:"line_cost_minor"`
	FromLocation  string     `json:"from_location"`
	ToLocation    string     `json:"to_location"`
	LotID         *uuid.UUID `json:"lot_id,omitempty"`
}

// moveCompletedEvent is the payload of stock.move.completed (event-catalog §3.4).
type moveCompletedEvent struct {
	MoveID         uuid.UUID   `json:"move_id"` // first move of the operation
	OperationID    uuid.UUID   `json:"operation_id"`
	Kind           string      `json:"kind"`
	Ref            string      `json:"ref"`
	OrderID        *uuid.UUID  `json:"order_id"`
	BranchID       uuid.UUID   `json:"branch_id"` // the operation's branch (books posts COGS under it)
	WarehouseID    *uuid.UUID  `json:"warehouse_id"`
	Lines          []moveLine  `json:"lines"`
	TotalCostMinor int64       `json:"total_cost_minor"`
	Currency       string      `json:"currency"`
	DoneAt         time.Time   `json:"done_at"`
	PurchaseOrder  *uuid.UUID  `json:"purchase_order_id,omitempty"`
	ReservationID  *uuid.UUID  `json:"reservation_id,omitempty"`
	MoveIDs        []uuid.UUID `json:"move_ids"`
	// Added by the review (additive): every operation the event covers (a commit/return spanning warehouses is one
	// event), their warehouses, and for adjustments the direction ("gain" | "loss"; loss lines carry negative qty
	// and cost).
	OperationIDs []uuid.UUID `json:"operation_ids,omitempty"`
	WarehouseIDs []uuid.UUID `json:"warehouse_ids,omitempty"`
	Direction    string      `json:"direction,omitempty"`
}

// operationBranch decides the branch an operation is recorded under: the explicit one, else its warehouse's, else
// the default branch (operations that touch no warehouse, such as a virtual-only correction).
func (s *service) operationBranch(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, spec opSpec) (uuid.UUID, error) {
	if spec.BranchID != nil {
		return *spec.BranchID, nil
	}
	if spec.WarehouseID != nil {
		w, err := s.st.getWarehouse(ctx, tx, *spec.WarehouseID)
		if err != nil {
			return uuid.Nil, err
		}
		return w.BranchID, nil
	}
	b, err := s.ensureDefaultBranch(ctx, tx, tenantID)
	return b.ID, err
}

// orderIDFromRef extracts the order id of sales refs ("order:<uuid>[:suffix]").
func orderIDFromRef(ref string) *uuid.UUID {
	rest, ok := strings.CutPrefix(ref, "order:")
	if !ok || len(rest) < 36 {
		return nil
	}
	id, err := uuid.Parse(rest[:36])
	if err != nil {
		return nil
	}
	return &id
}
