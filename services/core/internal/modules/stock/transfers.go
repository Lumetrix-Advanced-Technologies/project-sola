package stock

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Branch transfers through transit (public beta, track B6; flag stock.branch_transfers). A transfer asks for goods
// from one branch's warehouse to another's and walks requested → dispatched → received, or cancelled. It owns no
// stock of its own: every quantity change is an ordinary operation of the double-entry ledger (recordOperation), so
// quants, valuation events and recompute_quants treat it like any other move.
//
//   - dispatch: source primary location → VIRTUAL/TRANSIT (kind transfer, the source branch); lot-tracked lines are
//     split FEFO/FIFO across the source's lots as any decrease is, and the lots that left are the operation's moves;
//   - receive: transit → destination primary location for what was counted, lot by lot as dispatched (kind
//     transfer, the destination branch); a short count writes the rest off (transit → scrap, kind write_off) and a
//     long count adjusts the surplus in (adjustment → destination, kind adjustment), both under the destination
//     branch, which signs for the goods and owns the discrepancy;
//   - cancel: before the dispatch nothing moves; after it the goods come back (transit → source, kind transfer).
//
// Branch scope (B2): the destination requests and receives (a branch manager asks for goods into their own branch),
// the source dispatches, a requested transfer is cancelled by either side and a dispatched one by the source; both
// sides read it.

// TransferState is one of the transfer states below.
type TransferState = string

// Transfer states.
const (
	TransferRequested  TransferState = "requested"
	TransferDispatched TransferState = "dispatched"
	TransferReceived   TransferState = "received"
	TransferCancelled  TransferState = "cancelled"
)

// Transfer is a request for goods from one branch's warehouse to another's.
type Transfer struct {
	ID                     uuid.UUID      `json:"id"`
	Number                 string         `json:"number"`
	State                  TransferState  `json:"state"`
	SourceBranchID         uuid.UUID      `json:"source_branch_id"`
	SourceWarehouseID      uuid.UUID      `json:"source_warehouse_id"`
	DestinationBranchID    uuid.UUID      `json:"destination_branch_id"`
	DestinationWarehouseID uuid.UUID      `json:"destination_warehouse_id"`
	Note                   string         `json:"note"`
	CancelReason           string         `json:"cancel_reason"`
	RequestedBy            string         `json:"requested_by"`
	DispatchedBy           string         `json:"dispatched_by"`
	ReceivedBy             string         `json:"received_by"`
	DispatchOperationID    *uuid.UUID     `json:"dispatch_operation_id"`
	ReceiveOperationID     *uuid.UUID     `json:"receive_operation_id"`
	WriteOffOperationID    *uuid.UUID     `json:"write_off_operation_id"`
	AdjustmentOperationID  *uuid.UUID     `json:"adjustment_operation_id"`
	ReturnOperationID      *uuid.UUID     `json:"return_operation_id"`
	Version                int            `json:"version"`
	CreatedAt              time.Time      `json:"created_at"`
	UpdatedAt              time.Time      `json:"updated_at"`
	DispatchedAt           *time.Time     `json:"dispatched_at"`
	ReceivedAt             *time.Time     `json:"received_at"`
	CancelledAt            *time.Time     `json:"cancelled_at"`
	Lines                  []TransferLine `json:"lines"`
}

// TransferLine is one product of a transfer: asked for, sent and counted.
type TransferLine struct {
	ID            uuid.UUID `json:"id"`
	LineNo        int       `json:"line_no"`
	ProductID     uuid.UUID `json:"product_id"`
	SKU           string    `json:"sku"`
	Name          string    `json:"name"`
	Barcode       *string   `json:"barcode"` // the receive dialog counts by scanning
	UOM           string    `json:"uom"`
	RequestedQty  qty.Qty   `json:"requested_qty"`
	DispatchedQty *qty.Qty  `json:"dispatched_qty"` // set by the dispatch
	ReceivedQty   *qty.Qty  `json:"received_qty"`   // set by the receipt
	// DiscrepancyQty is received − dispatched once received: negative = short (written off), positive = surplus.
	DiscrepancyQty *qty.Qty `json:"discrepancy_qty"`
}

// TransferInput is POST /transfers. Each side is a branch (its default warehouse) or a warehouse (its branch); when
// both are given the warehouse must be the branch's.
type TransferInput struct {
	SourceBranchID         *uuid.UUID          `json:"source_branch_id,omitempty"`
	SourceWarehouseID      *uuid.UUID          `json:"source_warehouse_id,omitempty"`
	DestinationBranchID    *uuid.UUID          `json:"destination_branch_id,omitempty"`
	DestinationWarehouseID *uuid.UUID          `json:"destination_warehouse_id,omitempty"`
	Note                   string              `json:"note,omitempty"`
	Lines                  []TransferLineInput `json:"lines" ts:"!"`
}

// TransferLineInput is one product asked for.
type TransferLineInput struct {
	ProductID uuid.UUID `json:"product_id" ts:"!"`
	Qty       qty.Qty   `json:"qty" ts:"! QtyInput"`
}

// TransferCount is a quantity of one line, named by line_id or product_id.
type TransferCount struct {
	LineID    *uuid.UUID `json:"line_id,omitempty"`
	ProductID *uuid.UUID `json:"product_id,omitempty"`
	Qty       qty.Qty    `json:"qty" ts:"QtyInput"`
}

// TransferDispatchInput is POST /transfers/{id}/dispatch: what leaves per line (0 = not sent); lines it does not name
// leave at their requested quantity, and no body sends everything as requested.
type TransferDispatchInput struct {
	Lines []TransferCount `json:"lines,omitempty"`
}

// TransferReceiveInput is POST /transfers/{id}/receive: the destination's count of every line that was sent (a line
// that is not named is refused rather than assumed: the count is the point); no body receives everything as sent.
type TransferReceiveInput struct {
	Lines []TransferCount `json:"lines,omitempty"`
}

// TransferCancelInput is POST /transfers/{id}/cancel.
type TransferCancelInput struct {
	Reason string `json:"reason,omitempty"`
}

// TransferFilter narrows GET /transfers.
type TransferFilter struct {
	State     string
	BranchID  *uuid.UUID  // either side
	BranchIDs []uuid.UUID // the caller's branches (httpx.BranchScope.Narrow; nil = every branch)
}

// transferEvent is the payload of stock.transfer.dispatched and stock.transfer.received (event-catalog §3.4).
type transferEvent struct {
	TransferID             uuid.UUID           `json:"transfer_id"`
	Number                 string              `json:"number"`
	State                  string              `json:"state"`
	SourceBranchID         uuid.UUID           `json:"source_branch_id"`
	SourceWarehouseID      uuid.UUID           `json:"source_warehouse_id"`
	DestinationBranchID    uuid.UUID           `json:"destination_branch_id"`
	DestinationWarehouseID uuid.UUID           `json:"destination_warehouse_id"`
	DispatchOperationID    *uuid.UUID          `json:"dispatch_operation_id"`
	ReceiveOperationID     *uuid.UUID          `json:"receive_operation_id,omitempty"`
	WriteOffOperationID    *uuid.UUID          `json:"write_off_operation_id,omitempty"`
	AdjustmentOperationID  *uuid.UUID          `json:"adjustment_operation_id,omitempty"`
	Lines                  []transferEventLine `json:"lines"`
	ShortQty               *qty.Qty            `json:"short_qty,omitempty"`   // received: Σ written off
	SurplusQty             *qty.Qty            `json:"surplus_qty,omitempty"` // received: Σ adjusted in
	DispatchedAt           *time.Time          `json:"dispatched_at"`
	ReceivedAt             *time.Time          `json:"received_at,omitempty"`
}

type transferEventLine struct {
	ProductID      uuid.UUID `json:"product_id"`
	SKU            string    `json:"sku"`
	RequestedQty   qty.Qty   `json:"requested_qty"`
	DispatchedQty  qty.Qty   `json:"dispatched_qty"`
	ReceivedQty    *qty.Qty  `json:"received_qty,omitempty"`
	DiscrepancyQty *qty.Qty  `json:"discrepancy_qty,omitempty"`
}

func transferEvt(t Transfer) transferEvent {
	e := transferEvent{TransferID: t.ID, Number: t.Number, State: t.State, SourceBranchID: t.SourceBranchID,
		SourceWarehouseID: t.SourceWarehouseID, DestinationBranchID: t.DestinationBranchID,
		DestinationWarehouseID: t.DestinationWarehouseID, DispatchOperationID: t.DispatchOperationID,
		ReceiveOperationID: t.ReceiveOperationID, WriteOffOperationID: t.WriteOffOperationID,
		AdjustmentOperationID: t.AdjustmentOperationID, DispatchedAt: t.DispatchedAt, ReceivedAt: t.ReceivedAt,
		Lines: []transferEventLine{}}
	var short, surplus qty.Qty
	for _, l := range t.Lines {
		el := transferEventLine{ProductID: l.ProductID, SKU: l.SKU, RequestedQty: l.RequestedQty, DispatchedQty: deref(l.DispatchedQty, 0),
			ReceivedQty: l.ReceivedQty, DiscrepancyQty: l.DiscrepancyQty}
		if d := l.DiscrepancyQty; d != nil {
			if *d < 0 {
				short = short.Add(d.Neg())
			} else {
				surplus = surplus.Add(*d)
			}
		}
		e.Lines = append(e.Lines, el)
	}
	if t.State == TransferReceived {
		e.ShortQty, e.SurplusQty = &short, &surplus
	}
	return e
}

// transferAllows reports whether the caller sees the transfer (either side in scope).
func transferAllows(scope httpx.BranchScope, t Transfer) error {
	if scope.Allows(t.SourceBranchID) || scope.Allows(t.DestinationBranchID) {
		return nil
	}
	return scope.Check(t.DestinationBranchID)
}

func (s *service) ListTransfers(ctx context.Context, tenantID uuid.UUID, f TransferFilter, after *opCursor, limit int) ([]Transfer, error) {
	if err := s.requireFlag(ctx, tenantID, FlagTransfers, "branch transfers"); err != nil {
		return nil, err
	}
	var err error
	if f.BranchIDs, err = httpx.BranchScopeFrom(ctx).Narrow(f.BranchID); err != nil {
		return nil, err
	}
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Transfer, error) {
		return s.st.listTransfers(ctx, tx, f, after, limit)
	})
}

func (s *service) GetTransfer(ctx context.Context, tenantID, id uuid.UUID) (Transfer, error) {
	if err := s.requireFlag(ctx, tenantID, FlagTransfers, "branch transfers"); err != nil {
		return Transfer{}, err
	}
	var out Transfer
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.getTransfer(ctx, tx, id, false)
		return err
	})
	if err != nil {
		return out, err
	}
	return out, transferAllows(httpx.BranchScopeFrom(ctx), out)
}

// transferSide resolves one side of a transfer: a live branch and one of its live warehouses (the branch's default
// when only the branch is named).
func (s *service) transferSide(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, branchID, warehouseID *uuid.UUID, field string) (Branch, Warehouse, error) {
	var w Warehouse
	if branchID == nil && warehouseID == nil {
		return Branch{}, w, apperr.Invalid("invalid transfer", apperr.Field(field+"_branch_id", "required", "name the branch or the warehouse"))
	}
	if warehouseID != nil {
		var err error
		if w, err = s.st.getWarehouse(ctx, tx, *warehouseID); err != nil {
			return Branch{}, w, err
		}
		if branchID != nil && w.BranchID != *branchID {
			return Branch{}, w, apperr.Unprocessable("branch_mismatch", "warehouse "+w.Code+" belongs to another branch").WithMeta("field", field+"_warehouse_id")
		}
		branchID = &w.BranchID
	}
	b, err := s.resolveBranch(ctx, tx, tenantID, branchID)
	if err != nil {
		return b, w, err
	}
	if warehouseID == nil {
		if b.DefaultWarehouseID == nil {
			return b, w, apperr.Unprocessable("no_warehouse", "branch "+b.Code+" has no warehouse")
		}
		if w, err = s.st.getWarehouse(ctx, tx, *b.DefaultWarehouseID); err != nil {
			return b, w, err
		}
	}
	if w.ArchivedAt != nil {
		return b, w, apperr.Unprocessable("warehouse_archived", "warehouse "+w.Code+" is archived")
	}
	return b, w, nil
}

// CreateTransfer requests goods into the destination (the caller's branch, B2) from the source.
func (s *service) CreateTransfer(ctx context.Context, tenantID uuid.UUID, in TransferInput) (Transfer, error) {
	if err := s.requireFlag(ctx, tenantID, FlagTransfers, "branch transfers"); err != nil {
		return Transfer{}, err
	}
	if len(in.Lines) == 0 || len(in.Lines) > maxTransferLines {
		return Transfer{}, apperr.Invalid("invalid transfer", apperr.Field("lines", "invalid", fmt.Sprintf("1..%d lines", maxTransferLines)))
	}
	note := strings.TrimSpace(in.Note)
	if utf8.RuneCountInString(note) > 2000 {
		return Transfer{}, apperr.Invalid("invalid transfer", apperr.Field("note", "too_long", "max 2000 characters"))
	}
	var out Transfer
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		src, srcWH, err := s.transferSide(ctx, tx, tenantID, in.SourceBranchID, in.SourceWarehouseID, "source")
		if err != nil {
			return err
		}
		dst, dstWH, err := s.transferSide(ctx, tx, tenantID, in.DestinationBranchID, in.DestinationWarehouseID, "destination")
		if err != nil {
			return err
		}
		// the request is the destination's: a branch manager asks for goods into their own branch (B2)
		if err := httpx.BranchScopeFrom(ctx).Check(dst.ID); err != nil {
			return err
		}
		if srcWH.ID == dstWH.ID {
			return apperr.Invalid("invalid transfer", apperr.Field("destination_warehouse_id", "same_warehouse", "source and destination are the same warehouse"))
		}
		pids := make([]uuid.UUID, 0, len(in.Lines))
		for _, l := range in.Lines {
			pids = append(pids, l.ProductID)
		}
		products, err := s.st.productsByIDs(ctx, tx, pids)
		if err != nil {
			return err
		}
		now := s.now()
		t := Transfer{ID: newID(), State: TransferRequested, SourceBranchID: src.ID, SourceWarehouseID: srcWH.ID,
			DestinationBranchID: dst.ID, DestinationWarehouseID: dstWH.ID, Note: note, RequestedBy: actorFrom(ctx), Version: 1,
			CreatedAt: now, UpdatedAt: now}
		currency := ""
		for i, l := range in.Lines {
			f := fmt.Sprintf("lines[%d]", i)
			p, ok := products[l.ProductID]
			if !ok {
				return contracts.ErrProductNotFound.WithMessage("%s: product %s not found", f, l.ProductID)
			}
			switch {
			case p.ArchivedAt != nil:
				return apperr.Unprocessable("product_archived", f+": "+p.SKU+" is archived")
			case p.Type == TypeService:
				return apperr.Invalid("invalid transfer", apperr.Field(f+".product_id", "service", p.SKU+" is a service: it has no stock"))
			case p.VariantCount > 0:
				return contracts.ErrVariantRequired.WithMessage("%s: %s has variants; transfer a size/colour variant", f, p.SKU)
			case l.Qty <= 0:
				return apperr.Invalid("invalid transfer", apperr.Field(f+".qty", "invalid", "qty must be > 0"))
			case p.UOM == "pcs" && !l.Qty.IsWhole():
				return apperr.Invalid("invalid transfer", apperr.Field(f+".qty", "not_whole", p.SKU+" moves in whole pieces"))
			}
			if slices.ContainsFunc(t.Lines, func(x TransferLine) bool { return x.ProductID == p.ID }) {
				return apperr.Invalid("invalid transfer", apperr.Field(f+".product_id", "duplicate", p.SKU+" is already on the transfer"))
			}
			if currency == "" {
				currency = p.Currency
			} else if !strings.EqualFold(currency, p.Currency) { // one operation is valued in one currency
				return apperr.Unprocessable("currency_mismatch", "a transfer moves goods valued in one currency ("+p.SKU+" is "+p.Currency+")")
			}
			t.Lines = append(t.Lines, TransferLine{ID: newID(), LineNo: i + 1, ProductID: p.ID, SKU: p.SKU, Name: p.Name, Barcode: p.Barcode,
				UOM: p.UOM, RequestedQty: l.Qty})
		}
		if t.Number, err = s.nextTransferNumber(ctx, tx, tenantID); err != nil {
			return err
		}
		if err := s.st.insertTransfer(ctx, tx, tenantID, t); err != nil {
			return err
		}
		out = t
		return s.audit(ctx, tx, tenantID, "stock.transfer.requested", "stock.transfer", t.ID.String(), nil,
			map[string]any{"number": t.Number, "source_branch_id": t.SourceBranchID, "destination_branch_id": t.DestinationBranchID,
				"lines": len(t.Lines)})
	})
	return out, err
}

func (s *service) nextTransferNumber(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) (string, error) {
	year := s.now().In(clock.Dhaka).Year()
	n, err := s.st.nextNumber(ctx, tx, tenantID, fmt.Sprintf("transfer:%d", year))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("TR-%d-%04d", year, n), nil
}

// lockTransfer loads a transfer for a state change (row-locked) after the flag check.
func (s *service) lockTransfer(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Transfer, error) {
	return s.st.getTransfer(ctx, tx, id, true)
}

// counts maps a dispatch / receive body onto the transfer's lines (by line id or product id).
func transferCounts(t Transfer, in []TransferCount) (map[uuid.UUID]qty.Qty, error) {
	out := map[uuid.UUID]qty.Qty{}
	for i, c := range in {
		f := fmt.Sprintf("lines[%d]", i)
		idx := slices.IndexFunc(t.Lines, func(l TransferLine) bool {
			return (c.LineID != nil && l.ID == *c.LineID) || (c.LineID == nil && c.ProductID != nil && l.ProductID == *c.ProductID)
		})
		if idx < 0 {
			return nil, apperr.Invalid("invalid count", apperr.Field(f+".line_id", "not_found", "line is not on this transfer"))
		}
		l := t.Lines[idx]
		if _, dup := out[l.ID]; dup {
			return nil, apperr.Invalid("invalid count", apperr.Field(f+".line_id", "duplicate", l.SKU+" is counted twice"))
		}
		if c.Qty < 0 {
			return nil, apperr.Invalid("invalid count", apperr.Field(f+".qty", "invalid", "qty must be >= 0"))
		}
		if l.UOM == "pcs" && !c.Qty.IsWhole() {
			return nil, apperr.Invalid("invalid count", apperr.Field(f+".qty", "not_whole", l.SKU+" moves in whole pieces"))
		}
		out[l.ID] = c.Qty
	}
	return out, nil
}

func transferStateErr(t Transfer, want string) error {
	return apperr.Conflict("transfer_state", fmt.Sprintf("transfer %s is %s; only a %s transfer can be changed this way", t.Number, t.State, want)).
		WithMeta("state", t.State)
}

// DispatchTransfer sends the goods: source → transit, under the source branch (the caller's, B2).
func (s *service) DispatchTransfer(ctx context.Context, tenantID, id uuid.UUID, in TransferDispatchInput) (Transfer, error) {
	if err := s.requireFlag(ctx, tenantID, FlagTransfers, "branch transfers"); err != nil {
		return Transfer{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Transfer{}, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		t, err := s.lockTransfer(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := httpx.BranchScopeFrom(ctx).Check(t.SourceBranchID); err != nil { // the source sends
			return err
		}
		if t.State != TransferRequested {
			return transferStateErr(t, TransferRequested)
		}
		counts, err := transferCounts(t, in.Lines)
		if err != nil {
			return err
		}
		if _, err := s.resolveBranch(ctx, tx, tenantID, &t.SourceBranchID); err != nil {
			return err
		}
		from, err := s.stockLocation(ctx, tx, nil, &t.SourceWarehouseID, "source_warehouse_id")
		if err != nil {
			return err
		}
		transit, err := s.virtualLocation(ctx, tx, tenantID, LocCodeTransit)
		if err != nil {
			return err
		}
		products, err := s.transferProducts(ctx, tx, t)
		if err != nil {
			return err
		}
		var moves []plannedMove
		for i := range t.Lines {
			l := &t.Lines[i]
			q, ok := counts[l.ID]
			if !ok {
				q = l.RequestedQty
			}
			l.DispatchedQty = &q
			if q == 0 {
				continue
			}
			p := products[l.ProductID]
			moves = append(moves, plannedMove{product: p, from: from, to: transit, Move: Move{ProductID: p.ID, SKU: p.SKU, Qty: q,
				Kind: OpTransfer, Currency: p.Currency, UnitCostMinor: p.CostMinor}})
		}
		if len(moves) == 0 {
			return apperr.Unprocessable("nothing_to_move", "every line is dispatched at 0; cancel the transfer instead")
		}
		wh := t.SourceWarehouseID
		op, err := s.recordOperation(ctx, tx, tenantID, cfg, opSpec{Kind: OpTransfer, Ref: t.Number, IdemKey: "transfer:" + t.ID.String() + ":dispatch",
			Note: "dispatched to transit", BranchID: &t.SourceBranchID, WarehouseID: &wh}, moves)
		if err != nil {
			return err
		}
		now := s.now()
		t.State, t.DispatchOperationID, t.DispatchedAt, t.DispatchedBy, t.UpdatedAt = TransferDispatched, &op.ID, &now, actorFrom(ctx), now
		if err := s.st.updateTransfer(ctx, tx, t); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvtTransferDispatched, t.ID.String(), transferEvt(t)); err != nil {
			return err
		}
		if err := s.scheduleReorderCheck(ctx, tx, tenantID); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.transfer.dispatched", "stock.transfer", t.ID.String(), nil,
			map[string]any{"number": t.Number, "operation_id": op.ID})
	})
	if err != nil {
		return Transfer{}, err
	}
	return s.GetTransfer(ctx, tenantID, id)
}

// ReceiveTransfer books the destination's count: transit → destination for what arrived, the difference written off
// or adjusted in, all under the destination branch (the caller's, B2).
func (s *service) ReceiveTransfer(ctx context.Context, tenantID, id uuid.UUID, in TransferReceiveInput) (Transfer, error) {
	if err := s.requireFlag(ctx, tenantID, FlagTransfers, "branch transfers"); err != nil {
		return Transfer{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Transfer{}, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		t, err := s.lockTransfer(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := httpx.BranchScopeFrom(ctx).Check(t.DestinationBranchID); err != nil { // the destination signs for the goods
			return err
		}
		if t.State != TransferDispatched {
			return transferStateErr(t, TransferDispatched)
		}
		counts, err := transferCounts(t, in.Lines)
		if err != nil {
			return err
		}
		if len(in.Lines) > 0 {
			for i, l := range t.Lines {
				if _, ok := counts[l.ID]; !ok && deref(l.DispatchedQty, 0) > 0 {
					return apperr.Invalid("invalid count", apperr.Field(fmt.Sprintf("lines[%d]", i), "count_required",
						"count "+l.SKU+" too (0 when nothing of it arrived)")).WithMeta("line_id", l.ID)
				}
			}
		}
		if _, err := s.resolveBranch(ctx, tx, tenantID, &t.DestinationBranchID); err != nil {
			return err
		}
		to, err := s.stockLocation(ctx, tx, nil, &t.DestinationWarehouseID, "destination_warehouse_id")
		if err != nil {
			return err
		}
		transit, err := s.virtualLocation(ctx, tx, tenantID, LocCodeTransit)
		if err != nil {
			return err
		}
		scrap, err := s.virtualLocation(ctx, tx, tenantID, LocCodeScrap)
		if err != nil {
			return err
		}
		adj, err := s.virtualLocation(ctx, tx, tenantID, LocCodeAdjustment)
		if err != nil {
			return err
		}
		sent, err := s.st.movesOf(ctx, tx, *t.DispatchOperationID)
		if err != nil {
			return err
		}
		products, err := s.transferProducts(ctx, tx, t)
		if err != nil {
			return err
		}
		var arrived, short, surplus []plannedMove
		for i := range t.Lines {
			l := &t.Lines[i]
			dispatched := deref(l.DispatchedQty, 0)
			got, ok := counts[l.ID]
			if !ok {
				got = dispatched
			}
			l.ReceivedQty = &got
			d := got.Sub(dispatched)
			l.DiscrepancyQty = &d
			p := products[l.ProductID]
			left := got
			// the lots travel as they left: what arrived is taken from the dispatched lots in order, the rest of
			// each lot is what was lost on the way (keepLot: never re-split across transit's quants, which hold
			// other transfers' goods too)
			for _, m := range sent {
				if m.ProductID != l.ProductID {
					continue
				}
				take := min(m.Qty, left)
				left = left.Sub(take)
				mv := plannedMove{product: p, keepLot: true, Move: Move{ProductID: p.ID, SKU: p.SKU, LotID: m.LotID, Currency: m.Currency,
					UnitCostMinor: m.UnitCostMinor}}
				if take > 0 {
					a := mv
					a.Qty, a.Kind, a.from, a.to = take, OpTransfer, transit, to
					arrived = append(arrived, a)
				}
				if rest := m.Qty.Sub(take); rest > 0 {
					w := mv
					w.Qty, w.Kind, w.from, w.to = rest, OpWriteOff, transit, scrap
					short = append(short, w)
				}
			}
			if left > 0 { // more arrived than was sent: counted in at the product's cost
				surplus = append(surplus, plannedMove{product: p, from: adj, to: to, Move: Move{ProductID: p.ID, SKU: p.SKU, Qty: left,
					Kind: OpAdjustment, Currency: p.Currency, UnitCostMinor: p.CostMinor}})
			}
		}
		wh := t.DestinationWarehouseID
		record := func(kind, suffix, note string, moves []plannedMove) (*uuid.UUID, error) {
			if len(moves) == 0 {
				return nil, nil
			}
			op, err := s.recordOperation(ctx, tx, tenantID, cfg, opSpec{Kind: kind, Ref: t.Number,
				IdemKey: "transfer:" + t.ID.String() + ":" + suffix, Note: note, BranchID: &t.DestinationBranchID, WarehouseID: &wh}, moves)
			if err != nil {
				return nil, err
			}
			return &op.ID, nil
		}
		if t.ReceiveOperationID, err = record(OpTransfer, "receive", "received from transit", arrived); err != nil {
			return err
		}
		if t.WriteOffOperationID, err = record(OpWriteOff, "short", "short on receipt of "+t.Number, short); err != nil {
			return err
		}
		if t.AdjustmentOperationID, err = record(OpAdjustment, "surplus", "surplus on receipt of "+t.Number, surplus); err != nil {
			return err
		}
		now := s.now()
		t.State, t.ReceivedAt, t.ReceivedBy, t.UpdatedAt = TransferReceived, &now, actorFrom(ctx), now
		if err := s.st.updateTransfer(ctx, tx, t); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvtTransferReceived, t.ID.String(), transferEvt(t)); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.transfer.received", "stock.transfer", t.ID.String(), nil,
			map[string]any{"number": t.Number, "receive_operation_id": t.ReceiveOperationID, "write_off_operation_id": t.WriteOffOperationID,
				"adjustment_operation_id": t.AdjustmentOperationID})
	})
	if err != nil {
		return Transfer{}, err
	}
	return s.GetTransfer(ctx, tenantID, id)
}

// CancelTransfer cancels a requested transfer (either side, B2) or a dispatched one (the source: the goods come back
// from transit, lot by lot as they left). Cancelling a cancelled transfer is a no-op; a received one is final.
func (s *service) CancelTransfer(ctx context.Context, tenantID, id uuid.UUID, in TransferCancelInput) (Transfer, error) {
	if err := s.requireFlag(ctx, tenantID, FlagTransfers, "branch transfers"); err != nil {
		return Transfer{}, err
	}
	reason := strings.TrimSpace(in.Reason)
	if utf8.RuneCountInString(reason) > 500 {
		return Transfer{}, apperr.Invalid("invalid cancellation", apperr.Field("reason", "too_long", "max 500 characters"))
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Transfer{}, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		t, err := s.lockTransfer(ctx, tx, id)
		if err != nil {
			return err
		}
		scope := httpx.BranchScopeFrom(ctx)
		switch t.State {
		case TransferCancelled:
			return transferAllows(scope, t)
		case TransferReceived:
			if err := transferAllows(scope, t); err != nil {
				return err
			}
			return transferStateErr(t, TransferRequested+" or "+TransferDispatched)
		case TransferRequested:
			if err := transferAllows(scope, t); err != nil {
				return err
			}
		case TransferDispatched:
			if err := scope.Check(t.SourceBranchID); err != nil { // the goods go back to the source
				return err
			}
			from, err := s.virtualLocation(ctx, tx, tenantID, LocCodeTransit)
			if err != nil {
				return err
			}
			to, err := s.st.primaryLocation(ctx, tx, t.SourceWarehouseID)
			if err != nil {
				return err
			}
			sent, err := s.st.movesOf(ctx, tx, *t.DispatchOperationID)
			if err != nil {
				return err
			}
			products, err := s.transferProducts(ctx, tx, t)
			if err != nil {
				return err
			}
			moves := make([]plannedMove, 0, len(sent))
			for _, m := range sent {
				moves = append(moves, plannedMove{product: products[m.ProductID], from: from, to: to, keepLot: true, Move: Move{ProductID: m.ProductID,
					SKU: m.SKU, Qty: m.Qty, LotID: m.LotID, Kind: OpTransfer, Currency: m.Currency, UnitCostMinor: m.UnitCostMinor}})
			}
			wh := t.SourceWarehouseID
			op, err := s.recordOperation(ctx, tx, tenantID, cfg, opSpec{Kind: OpTransfer, Ref: t.Number, IdemKey: "transfer:" + t.ID.String() + ":return",
				Note: "returned from transit (cancelled)", BranchID: &t.SourceBranchID, WarehouseID: &wh}, moves)
			if err != nil {
				return err
			}
			t.ReturnOperationID = &op.ID
		}
		now := s.now()
		t.State, t.CancelledAt, t.CancelReason, t.UpdatedAt = TransferCancelled, &now, reason, now
		if err := s.st.updateTransfer(ctx, tx, t); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.transfer.cancelled", "stock.transfer", t.ID.String(), nil,
			map[string]any{"number": t.Number, "reason": reason, "return_operation_id": t.ReturnOperationID})
	})
	if err != nil {
		return Transfer{}, err
	}
	return s.GetTransfer(ctx, tenantID, id)
}

func (s *service) transferProducts(ctx context.Context, tx pgx.Tx, t Transfer) (map[uuid.UUID]Product, error) {
	pids := make([]uuid.UUID, 0, len(t.Lines))
	for _, l := range t.Lines {
		pids = append(pids, l.ProductID)
	}
	return s.st.productsByIDs(ctx, tx, pids)
}

// --- store ----------------------------------------------------------------------------------------------------------

const transferCols = `id, number, state, source_branch_id, source_warehouse_id, destination_branch_id, destination_warehouse_id,
	note, cancel_reason, requested_by, dispatched_by, received_by, dispatch_operation_id, receive_operation_id,
	write_off_operation_id, adjustment_operation_id, return_operation_id, version, created_at, updated_at, dispatched_at,
	received_at, cancelled_at`

func scanTransfer(row pgx.Row) (Transfer, error) {
	var t Transfer
	err := row.Scan(&t.ID, &t.Number, &t.State, &t.SourceBranchID, &t.SourceWarehouseID, &t.DestinationBranchID,
		&t.DestinationWarehouseID, &t.Note, &t.CancelReason, &t.RequestedBy, &t.DispatchedBy, &t.ReceivedBy,
		&t.DispatchOperationID, &t.ReceiveOperationID, &t.WriteOffOperationID, &t.AdjustmentOperationID, &t.ReturnOperationID,
		&t.Version, &t.CreatedAt, &t.UpdatedAt, &t.DispatchedAt, &t.ReceivedAt, &t.CancelledAt)
	return t, err
}

func (st store) getTransfer(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Transfer, error) {
	q := `SELECT ` + transferCols + ` FROM stock.transfers WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	t, err := scanTransfer(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return t, apperr.NotFound("transfer", id)
	}
	if err != nil {
		return t, err
	}
	lines, err := st.transferLines(ctx, tx, []uuid.UUID{id})
	t.Lines = nonNil(lines[id])
	return t, err
}

// transferLines returns the lines of transfers, by transfer, in line order.
func (store) transferLines(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID][]TransferLine, error) {
	out := map[uuid.UUID][]TransferLine{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT l.transfer_id, l.id, l.line_no, l.product_id, p.sku, p.name, p.barcode, p.uom, l.requested_qty,
		l.dispatched_qty, l.received_qty
		FROM stock.transfer_lines l JOIN stock.products p ON p.tenant_id = l.tenant_id AND p.id = l.product_id
		WHERE l.transfer_id = ANY($1) ORDER BY l.transfer_id, l.line_no`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var tid uuid.UUID
		var l TransferLine
		if err := rows.Scan(&tid, &l.ID, &l.LineNo, &l.ProductID, &l.SKU, &l.Name, &l.Barcode, &l.UOM, &l.RequestedQty,
			&l.DispatchedQty, &l.ReceivedQty); err != nil {
			return nil, err
		}
		if l.ReceivedQty != nil && l.DispatchedQty != nil {
			d := l.ReceivedQty.Sub(*l.DispatchedQty)
			l.DiscrepancyQty = &d
		}
		out[tid] = append(out[tid], l)
	}
	return out, rows.Err()
}

func (st store) listTransfers(ctx context.Context, tx pgx.Tx, f TransferFilter, after *opCursor, limit int) ([]Transfer, error) {
	where := []string{"true"}
	args := []any{limit}
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if f.State != "" {
		where = append(where, "state = "+arg(f.State))
	}
	if f.BranchIDs != nil {
		a := arg(f.BranchIDs)
		where = append(where, "(source_branch_id = ANY("+a+") OR destination_branch_id = ANY("+a+"))")
	}
	if after != nil {
		where = append(where, "(created_at, id) < ("+arg(after.At)+", "+arg(after.ID)+")")
	}
	rows, err := tx.Query(ctx, `SELECT `+transferCols+` FROM stock.transfers WHERE `+strings.Join(where, " AND ")+
		` ORDER BY created_at DESC, id DESC LIMIT $1`, args...)
	if err != nil {
		return nil, err
	}
	out := []Transfer{}
	var ids []uuid.UUID
	for rows.Next() {
		t, err := scanTransfer(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, t)
		ids = append(ids, t.ID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	lines, err := st.transferLines(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Lines = nonNil(lines[out[i].ID])
	}
	return out, nil
}

func (store) insertTransfer(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, t Transfer) error {
	if _, err := tx.Exec(ctx, `INSERT INTO stock.transfers (id, tenant_id, number, state, source_branch_id, source_warehouse_id,
		destination_branch_id, destination_warehouse_id, note, requested_by, version, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,1,$11,$11)`,
		t.ID, tenantID, t.Number, t.State, t.SourceBranchID, t.SourceWarehouseID, t.DestinationBranchID, t.DestinationWarehouseID,
		t.Note, t.RequestedBy, t.CreatedAt); err != nil {
		return mapErr(err)
	}
	for _, l := range t.Lines {
		if _, err := tx.Exec(ctx, `INSERT INTO stock.transfer_lines (id, tenant_id, transfer_id, line_no, product_id, requested_qty)
			VALUES ($1,$2,$3,$4,$5,$6::numeric)`, l.ID, tenantID, t.ID, l.LineNo, l.ProductID, l.RequestedQty); err != nil {
			return mapErr(err)
		}
	}
	return nil
}

// updateTransfer writes the header and the lines' dispatched / received quantities.
func (store) updateTransfer(ctx context.Context, tx pgx.Tx, t Transfer) error {
	if _, err := tx.Exec(ctx, `UPDATE stock.transfers SET state = $2, cancel_reason = $3, dispatched_by = $4, received_by = $5,
		dispatch_operation_id = $6, receive_operation_id = $7, write_off_operation_id = $8, adjustment_operation_id = $9,
		return_operation_id = $10, dispatched_at = $11, received_at = $12, cancelled_at = $13, updated_at = $14, version = version + 1
		WHERE id = $1`, t.ID, t.State, t.CancelReason, t.DispatchedBy, t.ReceivedBy, t.DispatchOperationID, t.ReceiveOperationID,
		t.WriteOffOperationID, t.AdjustmentOperationID, t.ReturnOperationID, t.DispatchedAt, t.ReceivedAt, t.CancelledAt, t.UpdatedAt); err != nil {
		return mapErr(err)
	}
	for _, l := range t.Lines {
		if _, err := tx.Exec(ctx, `UPDATE stock.transfer_lines SET dispatched_qty = $2::numeric, received_qty = $3::numeric WHERE id = $1`,
			l.ID, l.DispatchedQty, l.ReceivedQty); err != nil {
			return mapErr(err)
		}
	}
	return nil
}
