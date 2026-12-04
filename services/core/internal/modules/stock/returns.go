package stock

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Customer returns (RMAs). sales publishes sales.return.received when a customer's return reaches the warehouse;
// with restock = true the goods go back on hand (sales.md §Events: "stock should restock from sales.return.received
// when restock = true"). Courier returns are sales.order.refused / returned (returnReservation).
//
// Stock only takes back what it shipped for the order and has not taken back yet (outgoing minus return moves of
// every "order:<id>[:…]" ref), so history orders and forced dispatches never create stock from nothing. Goods return
// to the warehouse the sales line names, else to the location they left from, at the cost they left with
// (books reverses exactly the cost of goods it posted). One operation per warehouse, one stock.move.completed
// (kind "return", order_id set), idempotent per return (operations.idem_key "rma:<return_id>:<warehouse_id>").

// EvtReturnReceived is consumed from sales.
const EvtReturnReceived = "sales.return.received"

type returnReceivedData struct {
	ReturnID uuid.UUID `json:"return_id"`
	Number   string    `json:"number"`
	OrderID  uuid.UUID `json:"order_id"`
	Restock  bool      `json:"restock"`
	Reason   string    `json:"reason"`
	Lines    []struct {
		ProductID   uuid.UUID  `json:"product_id"`
		Qty         qty.Qty    `json:"qty"`
		WarehouseID *uuid.UUID `json:"warehouse_id"`
	} `json:"lines"`
}

func (s *service) onReturnReceived(ctx context.Context, e events.Event) error {
	var d returnReceivedData
	if err := e.Decode(&d); err != nil {
		return events.Permanent(err)
	}
	if d.ReturnID == uuid.Nil || d.OrderID == uuid.Nil {
		return events.Permanent(fmt.Errorf("stock: %s without return_id/order_id", e.Type))
	}
	if !d.Restock || len(d.Lines) == 0 {
		return nil
	}
	cfg, err := s.settings(ctx, e.TenantID)
	if err != nil {
		return err
	}
	if !cfg.RestockCustomerReturns {
		return nil
	}
	_, err = s.restockReturn(ctx, e.TenantID, cfg, d)
	return err
}

// shippedForOrder sums, per product, what stock shipped for an order and what already came back.
type shippedLine struct {
	shipped, returned qty.Qty
	value             *big.Int // Σ shipped qty_raw × unit cost
	from              uuid.UUID
	currency          string
	lot               *uuid.UUID
	mixedLots         bool
}

func (s *service) restockReturn(ctx context.Context, tenantID uuid.UUID, cfg Settings, d returnReceivedData) ([]Operation, error) {
	orderRef := "order:" + d.OrderID.String()
	ref := orderRef + ":rma:" + d.ReturnID.String()
	var out []Operation
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		done, err := s.st.operationsByRef(ctx, tx, ref, OpReturn)
		if err != nil || done > 0 {
			return err // already restocked (redelivery / replay)
		}
		moves, err := s.st.orderMoves(ctx, tx, orderRef)
		if err != nil {
			return err
		}
		ship := map[uuid.UUID]*shippedLine{}
		for _, m := range moves {
			l := ship[m.ProductID]
			if l == nil {
				l = &shippedLine{value: new(big.Int), from: m.FromLocationID, currency: m.Currency, lot: m.LotID}
				ship[m.ProductID] = l
			}
			switch m.Kind {
			case OpOutgoing:
				l.shipped = l.shipped.Add(m.Qty)
				l.value.Add(l.value, new(big.Int).Mul(big.NewInt(m.Qty.Raw()), big.NewInt(m.UnitCostMinor)))
				if !ptrEq(l.lot, m.LotID) {
					l.mixedLots = true
				}
			case OpReturn:
				l.returned = l.returned.Add(m.Qty)
			}
		}
		want := map[uuid.UUID]qty.Qty{}
		var order []uuid.UUID
		whOf := map[uuid.UUID]*uuid.UUID{}
		for _, rl := range d.Lines {
			if rl.Qty <= 0 || rl.ProductID == uuid.Nil {
				continue
			}
			if _, ok := want[rl.ProductID]; !ok {
				order = append(order, rl.ProductID)
				whOf[rl.ProductID] = rl.WarehouseID
			}
			want[rl.ProductID] = want[rl.ProductID].Add(rl.Qty)
		}
		products, err := s.st.productsByIDs(ctx, tx, order)
		if err != nil {
			return err
		}
		customers, err := s.virtualLocation(ctx, tx, tenantID, LocCodeCustomers)
		if err != nil {
			return err
		}
		var whOrder []uuid.UUID
		byWH := map[uuid.UUID][]plannedMove{}
		for _, pid := range order {
			l, p := ship[pid], products[pid]
			if l == nil || p.ID == uuid.Nil {
				s.d.Log.Info("stock: customer return of goods stock never shipped for the order; not restocked",
					"tenant", tenantID, "return_id", d.ReturnID, "product_id", pid)
				continue
			}
			n := min(want[pid], l.shipped.Sub(l.returned))
			if n <= 0 {
				continue
			}
			to, err := s.returnLocation(ctx, tx, whOf[pid], l.from)
			if err != nil {
				return err
			}
			unit := int64(0)
			if l.shipped > 0 {
				unit = roundToStep(l.value, big.NewInt(l.shipped.Raw()), 1)
			}
			mv := plannedMove{product: p, from: customers, to: to, Move: Move{ProductID: pid, SKU: p.SKU, Qty: n, Kind: OpReturn,
				UnitCostMinor: unit, Currency: l.currency}}
			if !l.mixedLots {
				mv.LotID = l.lot
			}
			wid := deref(to.WarehouseID, uuid.Nil)
			if _, ok := byWH[wid]; !ok {
				whOrder = append(whOrder, wid)
			}
			byWH[wid] = append(byWH[wid], mv)
		}
		note := truncateRunes(strings.TrimSpace("customer return "+d.Number+": "+strings.TrimSpace(d.Reason)), 2000)
		var evts []moveCompletedEvent
		for _, wid := range whOrder {
			w := wid
			oid := d.OrderID
			op, err := s.recordOperation(ctx, tx, tenantID, cfg, opSpec{Kind: OpReturn, Ref: ref, Note: note, WarehouseID: &w,
				OrderID: &oid, IdemKey: fmt.Sprintf("rma:%s:%s", d.ReturnID, wid), CreatedBy: "system:stock",
				deferEvents: &evts}, byWH[wid])
			if err != nil {
				return err
			}
			out = append(out, op)
		}
		if len(out) == 0 {
			return nil
		}
		if err := s.publishMerged(ctx, tx, tenantID, evts); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.return.restocked", "stock.operation", out[0].ID.String(), nil,
			map[string]any{"return_id": d.ReturnID, "order_id": d.OrderID, "operations": len(out)})
	})
	return out, err
}

// returnLocation is where returned goods go: the warehouse sales names, else the location they left from (its
// warehouse's primary location when it was archived since).
func (s *service) returnLocation(ctx context.Context, tx pgx.Tx, warehouseID *uuid.UUID, from uuid.UUID) (Location, error) {
	if warehouseID != nil {
		if w, err := s.st.getWarehouse(ctx, tx, *warehouseID); err == nil && w.ArchivedAt == nil {
			return s.st.primaryLocation(ctx, tx, w.ID)
		} else if err != nil && !apperr.IsNotFound(err) {
			return Location{}, err
		}
	}
	l, err := s.st.getLocation(ctx, tx, from)
	if err != nil {
		return l, err
	}
	if l.ArchivedAt != nil && l.WarehouseID != nil {
		return s.st.primaryLocation(ctx, tx, *l.WarehouseID)
	}
	return l, nil
}
