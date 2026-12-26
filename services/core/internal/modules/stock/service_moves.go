package stock

import (
	"context"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// recordOperation applies planned moves (done now), inserts the operation + moves and publishes
// stock.move.completed (or, with spec.deferEvents, hands the events to the caller to merge). Moving-average cost is
// updated for receipts from vendors. Every move of an operation must be in one currency: the event carries one.
func (s *service) recordOperation(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, spec opSpec, moves []plannedMove) (Operation, error) {
	now := s.now()
	op := Operation{ID: newID(), Kind: spec.Kind, State: StateDone, Ref: spec.Ref, WarehouseID: spec.WarehouseID,
		ReservationID: spec.ReservationID, PurchaseOrderID: spec.PurchaseOrderID, Note: spec.Note, CreatedBy: spec.CreatedBy,
		CreatedAt: now, DoneAt: &now}
	branchID, err := s.operationBranch(ctx, tx, tenantID, spec)
	if err != nil {
		return op, err
	}
	op.BranchID = branchID
	if op.CreatedBy == "" {
		if a := actorFrom(ctx); a != "" {
			op.CreatedBy = a
		}
	}
	for _, m := range moves {
		if !strings.EqualFold(m.Currency, moves[0].Currency) {
			return op, apperr.Unprocessable("currency_mismatch", fmt.Sprintf(
				"one operation moves goods valued in one currency (%s is %s, %s is %s); record them separately",
				moves[0].SKU, moves[0].Currency, m.SKU, m.Currency))
		}
	}
	applied, err := s.applyMoves(ctx, tx, tenantID, cfg, moves, now)
	if err != nil {
		return op, err
	}
	if err := s.st.insertOperation(ctx, tx, tenantID, op, spec.IdemKey); err != nil {
		return op, err
	}
	orderID := spec.OrderID
	if orderID == nil {
		orderID = orderIDFromRef(op.Ref)
	}
	// Adjustments publish one event per direction with signed figures (loss: negative qty and cost), so a consumer
	// never has to guess whether a count found more or less stock (books posts gains and losses to opposite sides).
	type evtGroup struct {
		evt  moveCompletedEvent
		used bool
	}
	groups := [2]evtGroup{}
	for g := range groups {
		groups[g].evt = moveCompletedEvent{OperationID: op.ID, Kind: op.Kind, Ref: op.Ref, OrderID: orderID, BranchID: op.BranchID,
			WarehouseID: op.WarehouseID, DoneAt: now, PurchaseOrder: spec.PurchaseOrderID, ReservationID: spec.ReservationID,
			Currency: money.DefaultCurrency, OperationIDs: []uuid.UUID{op.ID}}
	}
	for i := range applied {
		m := &applied[i].Move
		m.ID, m.OperationID, m.BranchID, m.State, m.Ref, m.DoneAt, m.CreatedAt = newID(), op.ID, op.BranchID, StateDone, op.Ref, &now, now
		m.FromLocationID, m.ToLocationID = applied[i].from.ID, applied[i].to.ID
		if err := s.st.insertMove(ctx, tx, tenantID, *m); err != nil {
			return op, err
		}
		line, err := lineCost(m.Qty, m.UnitCostMinor)
		if err != nil {
			return op, err
		}
		var variant *uuid.UUID
		pid := m.ProductID
		if applied[i].product.ParentID != nil {
			id := applied[i].product.ID
			variant, pid = &id, *applied[i].product.ParentID
		}
		g, q := 0, m.Qty
		if op.Kind == OpAdjustment && holdsStock(applied[i].from.Kind) && !holdsStock(applied[i].to.Kind) {
			g, q, line = 1, q.Neg(), -line // stock left the books: a loss
		}
		e := &groups[g].evt
		if !groups[g].used {
			groups[g].used = true
			e.MoveID, e.Currency = m.ID, m.Currency
			if op.Kind == OpAdjustment {
				e.Direction = map[int]string{0: "gain", 1: "loss"}[g]
			}
		}
		e.Lines = append(e.Lines, moveLine{ProductID: pid, VariantID: variant, SKU: m.SKU, Qty: q,
			UnitCostMinor: m.UnitCostMinor, LineCostMinor: line, FromLocation: applied[i].from.Code,
			ToLocation: applied[i].to.Code, LotID: m.LotID})
		e.TotalCostMinor += line
		e.MoveIDs = append(e.MoveIDs, m.ID)
		op.Moves = append(op.Moves, *m)
	}
	op.Moves = nonNil(op.Moves)
	for g := range groups {
		if !groups[g].used {
			continue
		}
		if spec.deferEvents != nil {
			*spec.deferEvents = append(*spec.deferEvents, groups[g].evt)
			continue
		}
		if err := s.publish(ctx, tx, tenantID, EvtMoveCompleted, op.ID.String(), groups[g].evt); err != nil {
			return op, err
		}
	}
	inc(s.movesTotal, op.Kind)
	return op, nil
}

// publishMerged publishes the deferred stock.move.completed events of ONE business fact (a reservation committed
// or returned from several warehouses = one operation per warehouse) as a single event: consumers key their
// effects on it (books: one COGS entry per order), so per-warehouse events would lose all but the first.
func (s *service) publishMerged(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, evts []moveCompletedEvent) error {
	if len(evts) == 0 {
		return nil
	}
	m := evts[0]
	for _, e := range evts[1:] {
		if !strings.EqualFold(e.Currency, m.Currency) {
			return apperr.Unprocessable("currency_mismatch", "the reservation mixes goods valued in different currencies")
		}
		m.Lines = append(m.Lines, e.Lines...)
		m.TotalCostMinor += e.TotalCostMinor
		m.MoveIDs = append(m.MoveIDs, e.MoveIDs...)
		m.OperationIDs = append(m.OperationIDs, e.OperationIDs...)
	}
	for _, e := range evts {
		if e.WarehouseID != nil && !slices.Contains(m.WarehouseIDs, *e.WarehouseID) {
			m.WarehouseIDs = append(m.WarehouseIDs, *e.WarehouseID)
		}
	}
	return s.publish(ctx, tx, tenantID, EvtMoveCompleted, m.OperationID.String(), m)
}

func actorFrom(ctx context.Context) string {
	if a := audit.ActorFrom(ctx); a.Type != "" {
		return a.String()
	}
	return ""
}

// lineCost is qty × unit cost in minor units, rounded half away from zero (D-035); errors on overflow.
func lineCost(q qty.Qty, unit int64) (int64, error) {
	num := new(big.Int).Mul(big.NewInt(q.Raw()), big.NewInt(unit))
	v := roundToStep(num, big.NewInt(qty.Scale), 1)
	if !new(big.Int).Div(num, big.NewInt(qty.Scale)).IsInt64() {
		return 0, apperr.Unprocessable("amount_overflow", "move value is too large")
	}
	return v, nil
}

type quantNeed struct {
	key      quantKey
	decrease qty.Qty
	reserved qty.Qty // reserved_qty consumed by commits
	increase qty.Qty
	allowNeg bool
}

// applyMoves updates quants for planned moves and returns the final moves (decreases without a lot are
// split across the location's quants: untracked quant first, then lots by expiry/age — FEFO/FIFO).
func (s *service) applyMoves(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, moves []plannedMove, now time.Time) ([]plannedMove, error) {
	// 0. lock every existing quant the operation can touch (its products × its stock-holding locations) in ONE
	// ascending statement. Later statements only re-lock these rows or lock rows this transaction inserts, so two
	// operations never take shared quants in opposite orders (opposite lot transfers A→B / B→A deadlocked when the
	// source and destination quants were locked by separate statements).
	var lockP, lockL []uuid.UUID
	for _, m := range moves {
		lockP = append(lockP, m.ProductID)
		for _, l := range []Location{m.from, m.to} {
			if holdsStock(l.Kind) {
				lockL = append(lockL, l.ID)
			}
		}
	}
	if len(lockL) > 0 {
		if _, err := s.st.lockQuants(ctx, tx, uniq(lockP), uniq(lockL)); err != nil {
			return nil, err
		}
	}
	// 1. split lot-less decreases from stock locations across existing quants
	var splitProducts, splitLocations []uuid.UUID
	for _, m := range moves {
		if holdsStock(m.from.Kind) && m.LotID == nil && m.quantID == nil && !m.keepLot && m.product.Tracking != TrackNone {
			splitProducts = append(splitProducts, m.ProductID)
			splitLocations = append(splitLocations, m.from.ID)
		}
	}
	var final []plannedMove
	if len(splitProducts) > 0 {
		locked, err := s.st.lockQuants(ctx, tx, uniq(splitProducts), uniq(splitLocations))
		if err != nil {
			return nil, err
		}
		left := map[uuid.UUID]qty.Qty{}
		for _, q := range locked {
			left[q.ID] = q.available()
		}
		for _, m := range moves {
			if !(holdsStock(m.from.Kind) && m.LotID == nil && m.quantID == nil && !m.keepLot && m.product.Tracking != TrackNone) {
				final = append(final, m)
				continue
			}
			var cands []quantRow
			for _, q := range locked {
				if q.ProductID == m.ProductID && q.LocationID == m.from.ID {
					cands = append(cands, q)
				}
			}
			sortQuants(cands, nil)
			need := m.Qty
			for _, q := range cands {
				if need <= 0 {
					break
				}
				take := min(left[q.ID], need)
				if take <= 0 {
					continue
				}
				left[q.ID] -= take
				need -= take
				part := m
				part.Qty = take
				part.LotID = q.LotID
				final = append(final, part)
			}
			if need > 0 { // remainder from the untracked quant (fails below unless negative stock is allowed)
				part := m
				part.Qty = need
				final = append(final, part)
			}
		}
	} else {
		final = moves
	}

	// 2. aggregate quant changes
	needs := map[quantKey]*quantNeed{}
	var keys []quantKey
	need := func(k quantKey) *quantNeed {
		n, ok := needs[k]
		if !ok {
			n = &quantNeed{key: k}
			needs[k] = n
			keys = append(keys, k)
		}
		return n
	}
	for _, m := range final {
		allowNeg := cfg.AllowNegativeStock || m.product.Type == TypeConsumable
		lot := deref(m.LotID, uuid.Nil)
		if holdsStock(m.from.Kind) {
			n := need(quantKey{m.ProductID, m.from.ID, lot})
			n.decrease = n.decrease.Add(m.Qty)
			if m.consumeReserved {
				n.reserved = n.reserved.Add(m.Qty)
			}
			n.allowNeg = n.allowNeg || allowNeg
		}
		if holdsStock(m.to.Kind) {
			need(quantKey{m.ProductID, m.to.ID, lot}).increase = need(quantKey{m.ProductID, m.to.ID, lot}).increase.Add(m.Qty)
		}
	}
	// 3. moving-average cost for receipts (before quants change)
	if err := s.updateAverageCosts(ctx, tx, final, now); err != nil {
		return nil, err
	}
	locked, err := s.st.ensureQuantsLocked(ctx, tx, tenantID, keys, now)
	if err != nil {
		return nil, err
	}
	// 4. availability (decreases must not eat other reservations unless negative stock is allowed)
	var short []shortage
	for _, k := range keys {
		n := needs[k]
		q := locked[k]
		if n.decrease <= 0 || n.allowNeg {
			continue
		}
		avail := q.Qty.Sub(q.Reserved).Add(n.reserved).Add(n.increase)
		if n.decrease > avail {
			short = append(short, shortage{ProductID: k.ProductID, LocationID: &k.LocationID, Requested: n.decrease,
				Available: max(avail, 0)})
		}
	}
	if len(short) > 0 {
		return nil, insufficient(short, final)
	}
	for _, k := range keys {
		n := needs[k]
		q := locked[k]
		if err := s.st.addQuant(ctx, tx, q.ID, n.increase.Sub(n.decrease), n.reserved.Neg(), n.allowNeg || cfg.AllowNegativeStock, now); err != nil {
			return nil, err
		}
	}
	return final, nil
}

// updateAverageCosts recomputes the moving-average unit cost of products received from vendors:
// new = (on_hand × cost + qty × unit_cost) / (on_hand + qty); on-hand ≤ 0 → unit_cost.
func (s *service) updateAverageCosts(ctx context.Context, tx pgx.Tx, moves []plannedMove, now time.Time) error {
	type agg struct {
		qty   qty.Qty
		value *big.Int // Σ qty_raw × unit_cost
	}
	in := map[uuid.UUID]*agg{}
	var order []uuid.UUID
	for _, m := range moves {
		if m.from.Kind != LocSupplier || !holdsStock(m.to.Kind) {
			continue
		}
		a, ok := in[m.ProductID]
		if !ok {
			a = &agg{value: new(big.Int)}
			in[m.ProductID] = a
			order = append(order, m.ProductID)
		}
		a.qty = a.qty.Add(m.Qty)
		a.value.Add(a.value, new(big.Int).Mul(big.NewInt(m.Qty.Raw()), big.NewInt(m.UnitCostMinor)))
	}
	slices.SortFunc(order, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	for _, pid := range order {
		p, err := s.st.getProductForUpdate(ctx, tx, pid)
		if err != nil {
			return err
		}
		onHand, err := s.st.onHandTotal(ctx, tx, pid)
		if err != nil {
			return err
		}
		a := in[pid]
		cost := movingAverage(onHand, p.CostMinor, a.qty, a.value)
		if cost != p.CostMinor {
			if err := s.st.setProductCost(ctx, tx, pid, cost, now); err != nil {
				return err
			}
		}
	}
	return nil
}

// movingAverage returns the new unit cost (minor units, half away from zero). value = Σ qty_raw × unit_cost.
// When nothing (or a negative quantity) is on hand, the receipt's average cost replaces the old cost.
func movingAverage(onHand qty.Qty, cost int64, inQty qty.Qty, value *big.Int) int64 {
	if inQty <= 0 {
		return cost
	}
	if onHand <= 0 {
		return roundToStep(value, big.NewInt(inQty.Raw()), 1)
	}
	num := new(big.Int).Mul(big.NewInt(onHand.Raw()), big.NewInt(cost))
	num.Add(num, value)
	return roundToStep(num, big.NewInt(onHand.Raw()+inQty.Raw()), 1)
}

// shortage describes an unmet quantity (ErrInsufficientStock meta "shortages").
type shortage struct {
	ProductID   uuid.UUID  `json:"product_id"`
	SKU         string     `json:"sku,omitempty"`
	WarehouseID *uuid.UUID `json:"warehouse_id,omitempty"`
	LocationID  *uuid.UUID `json:"location_id,omitempty"`
	Requested   qty.Qty    `json:"requested"`
	Available   qty.Qty    `json:"available"`
}

func insufficient(short []shortage, moves []plannedMove) error {
	skus := map[uuid.UUID]string{}
	for _, m := range moves {
		skus[m.ProductID] = m.product.SKU
	}
	var parts []string
	for i := range short {
		if short[i].SKU == "" {
			short[i].SKU = skus[short[i].ProductID]
		}
		parts = append(parts, fmt.Sprintf("%s: requested %s, available %s", short[i].SKU, short[i].Requested, short[i].Available))
	}
	return contracts.ErrInsufficientStock.WithMessage("not enough stock (%s)", strings.Join(parts, "; ")).WithMeta("shortages", short)
}

func uniq(ids []uuid.UUID) []uuid.UUID {
	seen := map[uuid.UUID]bool{}
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// sortQuants orders allocation candidates: primary location first, untracked quant before lots, then
// FEFO/FIFO (lot expiry, else lot creation), then id (deterministic).
func sortQuants(qs []quantRow, primary map[uuid.UUID]bool) {
	slices.SortStableFunc(qs, func(a, b quantRow) int {
		if pa, pb := primary[a.LocationID], primary[b.LocationID]; pa != pb {
			if pa {
				return -1
			}
			return 1
		}
		if (a.LotID == nil) != (b.LotID == nil) {
			if a.LotID == nil {
				return -1
			}
			return 1
		}
		if c := a.LotSort.Compare(b.LotSort); c != 0 {
			return c
		}
		return strings.Compare(a.ID.String(), b.ID.String())
	})
}
