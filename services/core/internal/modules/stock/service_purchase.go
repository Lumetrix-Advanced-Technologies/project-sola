package stock

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ---------------------------------------------------------------------------
// purchase orders
// ---------------------------------------------------------------------------

// POLineInput is one line of a PO.
type POLineInput struct {
	ProductID     uuid.UUID `json:"product_id" ts:"!"`
	Qty           qty.Qty   `json:"qty" ts:"! QtyInput"`
	UnitCostMinor *int64    `json:"unit_cost_minor,omitempty"` // default: the product's current average cost
}

// POInput creates a draft PO.
type POInput struct {
	VendorContactID *uuid.UUID    `json:"vendor_contact_id,omitempty"`
	VendorName      string        `json:"vendor_name,omitempty"`
	WarehouseID     *uuid.UUID    `json:"warehouse_id,omitempty"`
	Currency        string        `json:"currency,omitempty"`
	ExpectedOn      *string       `json:"expected_on,omitempty"` // YYYY-MM-DD
	Note            string        `json:"note,omitempty"`
	Lines           []POLineInput `json:"lines" ts:"!"`
}

// POPatch edits a draft PO (lines replace all lines when given).
type POPatch struct {
	Version         *int           `json:"version,omitempty"`
	VendorContactID *uuid.UUID     `json:"vendor_contact_id,omitempty"`
	VendorName      *string        `json:"vendor_name,omitempty"`
	ExpectedOn      *string        `json:"expected_on,omitempty"`
	Note            *string        `json:"note,omitempty"`
	Lines           *[]POLineInput `json:"lines,omitempty"`
}

// POReceiveLine receives part of a PO line.
type POReceiveLine struct {
	LineID       uuid.UUID `json:"line_id" ts:"!"`
	Qty          qty.Qty   `json:"qty" ts:"! QtyInput"`
	LotCode      string    `json:"lot_code,omitempty"`
	LotExpiresOn *string   `json:"lot_expires_on,omitempty"`
}

// POReceiveInput is POST /purchase-orders/{id}/receive (no lines = everything outstanding).
type POReceiveInput struct {
	Lines []POReceiveLine `json:"lines,omitempty"`
}

// poEvent is the payload of stock.purchase_order.created / received (event-catalog §3.4). On "received" the lines
// are the quantities of THIS receipt (partial receipts publish one event each, keyed by receipt_id).
type poEvent struct {
	POID          uuid.UUID     `json:"po_id"`
	Number        string        `json:"number"`
	PONumber      string        `json:"po_number"` // alias of number (books reads po_number)
	SupplierID    *uuid.UUID    `json:"supplier_id"`
	SupplierName  string        `json:"supplier_name"`
	WarehouseID   uuid.UUID     `json:"warehouse_id"`
	Lines         []poEventLine `json:"lines"`
	TotalMinor    int64         `json:"total_minor"`
	Currency      string        `json:"currency"`
	ExpectedOn    *string       `json:"expected_on,omitempty"`
	Origin        string        `json:"origin"`
	OperationID   *uuid.UUID    `json:"operation_id,omitempty"` // received: the receipt operation
	ReceiptID     *uuid.UUID    `json:"receipt_id,omitempty"`   // received: same as operation_id (idempotency key for books)
	ReceivedAt    *time.Time    `json:"received_at,omitempty"`
	FullyReceived bool          `json:"fully_received,omitempty"`
}

type poEventLine struct {
	ProductID     uuid.UUID `json:"product_id"`
	SKU           string    `json:"sku,omitempty"`
	Qty           qty.Qty   `json:"qty"`
	UnitCostMinor int64     `json:"unit_cost_minor"`
	LineCostMinor int64     `json:"line_cost_minor"`
}

func poEvt(po PurchaseOrder, lines []PurchaseOrderLine) poEvent {
	e := poEvent{POID: po.ID, Number: po.Number, PONumber: po.Number, SupplierID: po.VendorContactID, SupplierName: po.VendorName,
		WarehouseID: po.WarehouseID, Currency: po.Currency, ExpectedOn: po.ExpectedOn, Origin: po.Origin, Lines: []poEventLine{}}
	for _, l := range lines {
		c, err := lineCost(l.Qty, l.UnitCostMinor)
		if err != nil {
			c = 0
		}
		e.Lines = append(e.Lines, poEventLine{ProductID: l.ProductID, SKU: l.SKU, Qty: l.Qty, UnitCostMinor: l.UnitCostMinor,
			LineCostMinor: c})
		e.TotalMinor += c
	}
	return e
}

func poTotal(lines []PurchaseOrderLine, cur string) (int64, error) {
	total := money.Zero(cur)
	for _, l := range lines {
		c, err := lineCost(l.Qty, l.UnitCostMinor)
		if err != nil {
			return 0, err
		}
		if total, err = total.Add(money.New(c, cur)); err != nil {
			return 0, err
		}
	}
	return total.Minor, nil
}

func (s *service) nextPONumber(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) (string, error) {
	year := s.now().In(clock.Dhaka).Year()
	n, err := s.st.nextNumber(ctx, tx, tenantID, fmt.Sprintf("po:%d", year))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("PO-%d-%04d", year, n), nil
}

func (s *service) ListPOs(ctx context.Context, tenantID uuid.UUID, f POFilter, after *opCursor, limit int) ([]PurchaseOrder, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]PurchaseOrder, error) {
		return s.st.listPOs(ctx, tx, f, after, limit)
	})
}

func (s *service) GetPO(ctx context.Context, tenantID, id uuid.UUID) (PurchaseOrder, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (PurchaseOrder, error) {
		return s.st.getPO(ctx, tx, id, false)
	})
}

// buildPOLines validates PO lines against the catalog.
func (s *service) buildPOLines(ctx context.Context, tx pgx.Tx, in []POLineInput, cur string) ([]PurchaseOrderLine, error) {
	if len(in) == 0 || len(in) > maxOpLines {
		return nil, apperr.Invalid("invalid purchase order", apperr.Field("lines", "invalid", fmt.Sprintf("1..%d lines", maxOpLines)))
	}
	pids := make([]uuid.UUID, 0, len(in))
	for _, l := range in {
		pids = append(pids, l.ProductID)
	}
	products, err := s.st.productsByIDs(ctx, tx, uniq(pids))
	if err != nil {
		return nil, err
	}
	out := make([]PurchaseOrderLine, 0, len(in))
	for i, l := range in {
		f := fmt.Sprintf("lines[%d]", i)
		p, ok := products[l.ProductID]
		if !ok {
			return nil, contracts.ErrProductNotFound.WithMessage("%s: product %s not found", f, l.ProductID)
		}
		if p.Type == TypeService || p.VariantCount > 0 {
			return nil, apperr.Invalid("invalid purchase order", apperr.Field(f+".product_id", "invalid",
				p.SKU+" cannot be purchased into stock (service, or a template with variants)"))
		}
		if l.Qty <= 0 {
			return nil, apperr.Invalid("invalid purchase order", apperr.Field(f+".qty", "invalid", "qty must be > 0"))
		}
		cost := p.CostMinor
		if l.UnitCostMinor != nil {
			if *l.UnitCostMinor < 0 {
				return nil, apperr.Invalid("invalid purchase order", apperr.Field(f+".unit_cost_minor", "invalid", "must be >= 0"))
			}
			cost = *l.UnitCostMinor
		}
		if p.Currency != cur {
			return nil, apperr.Invalid("invalid purchase order", apperr.Field(f+".product_id", "currency", "product currency differs from the PO currency"))
		}
		out = append(out, PurchaseOrderLine{ID: newID(), LineNo: i + 1, ProductID: p.ID, SKU: p.SKU, Qty: l.Qty, UnitCostMinor: cost})
	}
	return out, nil
}

// validatePOText checks the free-text limits of a PO in CHARACTERS (the columns' CHECKs count characters; a byte
// count refused Bangla vendor names a third of the allowed length, and unchecked edits hit the CHECK instead).
func validatePOText(vendorName, note *string) []apperr.FieldError {
	var fes []apperr.FieldError
	if vendorName != nil && utf8.RuneCountInString(strings.TrimSpace(*vendorName)) > 200 {
		fes = append(fes, apperr.Field("vendor_name", "too_long", "max 200 characters"))
	}
	if note != nil && utf8.RuneCountInString(strings.TrimSpace(*note)) > 2000 {
		fes = append(fes, apperr.Field("note", "too_long", "max 2000 characters"))
	}
	return fes
}

func validDate(s *string) bool {
	if s == nil {
		return true
	}
	_, err := time.Parse("2006-01-02", *s)
	return err == nil
}

func (s *service) CreatePO(ctx context.Context, tenantID uuid.UUID, in POInput) (PurchaseOrder, error) {
	if err := s.requireFlag(ctx, tenantID, FlagPurchaseOrders, "purchase orders"); err != nil {
		return PurchaseOrder{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return PurchaseOrder{}, err
	}
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	if cur == "" {
		if cur, err = s.workspaceCurrency(ctx, tenantID); err != nil { // its products' currency (BUG-0490: a BDT default refused AUD lines)
			return PurchaseOrder{}, err
		}
	}
	var fes []apperr.FieldError
	if !currencyRe.MatchString(cur) {
		fes = append(fes, apperr.Field("currency", "invalid", "ISO 4217 code"))
	}
	if !validDate(in.ExpectedOn) {
		fes = append(fes, apperr.Field("expected_on", "invalid", "YYYY-MM-DD"))
	}
	fes = append(fes, validatePOText(&in.VendorName, &in.Note)...)
	if len(fes) > 0 {
		return PurchaseOrder{}, apperr.Invalid("invalid purchase order", fes...)
	}
	var po PurchaseOrder
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var wid uuid.UUID
		if in.WarehouseID != nil {
			w, err := s.st.getWarehouse(ctx, tx, *in.WarehouseID)
			if err != nil {
				return err
			}
			wid = w.ID
		} else {
			w, err := s.defaultWarehouse(ctx, tx, cfg)
			if err != nil {
				return err
			}
			wid = w.ID
		}
		lines, err := s.buildPOLines(ctx, tx, in.Lines, cur)
		if err != nil {
			return err
		}
		num, err := s.nextPONumber(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		now := s.now()
		po = PurchaseOrder{ID: newID(), Number: num, State: POStateDraft, VendorContactID: in.VendorContactID,
			VendorName: strings.TrimSpace(in.VendorName), WarehouseID: wid, Currency: cur, ExpectedOn: in.ExpectedOn, Origin: "manual",
			Note: strings.TrimSpace(in.Note), Version: 1, CreatedAt: now, UpdatedAt: now, Lines: lines}
		if po.TotalMinor, err = poTotal(lines, cur); err != nil {
			return err
		}
		if err := s.st.insertPO(ctx, tx, tenantID, po); err != nil {
			return err
		}
		if err := s.st.replacePOLines(ctx, tx, tenantID, po.ID, lines); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvtPOCreated, po.ID.String(), poEvt(po, lines)); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.purchase_order.created", "stock.purchase_order", po.ID.String(), nil,
			map[string]any{"number": po.Number, "total_minor": po.TotalMinor, "lines": len(lines)})
	})
	return po, err
}

func (s *service) UpdatePO(ctx context.Context, tenantID, id uuid.UUID, p POPatch) (PurchaseOrder, error) {
	var out PurchaseOrder
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		po, err := s.st.getPO(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if po.State != POStateDraft {
			return apperr.Conflict("po_not_draft", "only draft purchase orders can be edited")
		}
		if p.Version != nil && *p.Version != po.Version {
			return apperr.Conflict("version_conflict", "the purchase order was changed by someone else; reload and retry")
		}
		before := po
		if p.VendorContactID != nil {
			po.VendorContactID = p.VendorContactID
		}
		if p.VendorName != nil {
			po.VendorName = strings.TrimSpace(*p.VendorName)
		}
		if p.ExpectedOn != nil {
			if !validDate(p.ExpectedOn) {
				return apperr.Invalid("invalid purchase order", apperr.Field("expected_on", "invalid", "YYYY-MM-DD"))
			}
			po.ExpectedOn = p.ExpectedOn
		}
		if p.Note != nil {
			po.Note = strings.TrimSpace(*p.Note)
		}
		if fes := validatePOText(&po.VendorName, &po.Note); len(fes) > 0 {
			return apperr.Invalid("invalid purchase order", fes...)
		}
		if p.Lines != nil {
			if po.Lines, err = s.buildPOLines(ctx, tx, *p.Lines, po.Currency); err != nil {
				return err
			}
			if err := s.st.replacePOLines(ctx, tx, tenantID, po.ID, po.Lines); err != nil {
				return err
			}
		}
		if po.TotalMinor, err = poTotal(po.Lines, po.Currency); err != nil {
			return err
		}
		po.UpdatedAt = s.now()
		if err := s.st.updatePOHeader(ctx, tx, po); err != nil {
			return err
		}
		po.Version++
		out = po
		return s.audit(ctx, tx, tenantID, "stock.purchase_order.updated", "stock.purchase_order", id.String(),
			map[string]any{"total_minor": before.TotalMinor, "lines": len(before.Lines)}, map[string]any{"total_minor": po.TotalMinor, "lines": len(po.Lines)})
	})
	if err != nil {
		return out, err
	}
	return s.GetPO(ctx, tenantID, id)
}

// SendPO marks a draft PO as sent to the vendor (it now counts as incoming stock).
func (s *service) SendPO(ctx context.Context, tenantID, id uuid.UUID) (PurchaseOrder, error) {
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		po, err := s.st.getPO(ctx, tx, id, true)
		if err != nil {
			return err
		}
		switch po.State {
		case POStateSent:
			return nil
		case POStateDraft:
		default:
			return apperr.Conflict("po_not_draft", "only draft purchase orders can be sent")
		}
		if po.VendorContactID == nil && strings.TrimSpace(po.VendorName) == "" {
			return apperr.Unprocessable("vendor_required", "set vendor_contact_id or vendor_name before sending")
		}
		if len(po.Lines) == 0 {
			return apperr.Unprocessable("po_empty", "the purchase order has no lines")
		}
		now := s.now()
		po.State, po.SentAt, po.UpdatedAt = POStateSent, &now, now
		if err := s.st.updatePOHeader(ctx, tx, po); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.purchase_order.sent", "stock.purchase_order", id.String(), nil,
			map[string]any{"number": po.Number})
	})
	if err != nil {
		return PurchaseOrder{}, err
	}
	return s.GetPO(ctx, tenantID, id)
}

// ReceivePO books received goods: one receipt operation (vendors → warehouse stock) at the PO unit costs
// (moving-average cost update), stock.purchase_order.received and stock.move.completed. Partial receipts keep
// the PO sent; the last one marks it received.
func (s *service) ReceivePO(ctx context.Context, tenantID, id uuid.UUID, in POReceiveInput) (PurchaseOrder, error) {
	if err := s.requireFlag(ctx, tenantID, FlagPurchaseOrders, "purchase orders"); err != nil {
		return PurchaseOrder{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return PurchaseOrder{}, err
	}
	lots := s.flag(ctx, tenantID, FlagLotsSerials)
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		po, err := s.st.getPO(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if po.State != POStateSent && po.State != POStateDraft {
			return apperr.Conflict("po_not_receivable", "only draft or sent purchase orders can be received")
		}
		byID := map[uuid.UUID]PurchaseOrderLine{}
		for _, l := range po.Lines {
			byID[l.ID] = l
		}
		recv := in.Lines
		if len(recv) == 0 {
			for _, l := range po.Lines {
				if out := l.Qty.Sub(l.QtyReceived); out > 0 {
					recv = append(recv, POReceiveLine{LineID: l.ID, Qty: out})
				}
			}
		}
		if len(recv) == 0 {
			return apperr.Unprocessable("nothing_to_receive", "every line is already received")
		}
		loc, err := s.st.primaryLocation(ctx, tx, po.WarehouseID)
		if err != nil {
			return err
		}
		vendors, err := s.virtualLocation(ctx, tx, tenantID, LocCodeVendors)
		if err != nil {
			return err
		}
		pids := make([]uuid.UUID, 0, len(po.Lines))
		for _, l := range po.Lines {
			pids = append(pids, l.ProductID)
		}
		products, err := s.st.productsByIDs(ctx, tx, uniq(pids))
		if err != nil {
			return err
		}
		var moves []plannedMove
		var received []PurchaseOrderLine
		for i, r := range recv {
			f := fmt.Sprintf("lines[%d]", i)
			l, ok := byID[r.LineID]
			if !ok {
				return apperr.Invalid("invalid receipt", apperr.Field(f+".line_id", "not_found", "line is not on this purchase order"))
			}
			if r.Qty <= 0 || r.Qty > l.Qty.Sub(l.QtyReceived) {
				return apperr.Invalid("invalid receipt", apperr.Field(f+".qty", "invalid",
					fmt.Sprintf("qty must be > 0 and ≤ the outstanding %s", l.Qty.Sub(l.QtyReceived))))
			}
			p := products[l.ProductID]
			mv := plannedMove{product: p, from: vendors, to: loc, Move: Move{ProductID: p.ID, SKU: p.SKU, Qty: r.Qty, Kind: OpReceipt,
				UnitCostMinor: l.UnitCostMinor, Currency: po.Currency}}
			if r.LotCode != "" {
				if !lots {
					return s.requireFlag(ctx, tenantID, FlagLotsSerials, "lot/serial tracking")
				}
				lot, err := s.ensureLot(ctx, tx, tenantID, p, r.LotCode, r.LotExpiresOn, false)
				if err != nil {
					return err
				}
				mv.LotID = &lot.ID
			} else if lots && p.Tracking != TrackNone {
				return apperr.Invalid("invalid receipt", apperr.Field(f+".lot_code", "required", p.SKU+" is "+p.Tracking+"-tracked"))
			}
			if p.Tracking == TrackSerial && mv.LotID != nil && r.Qty != qty.Int(1) {
				return apperr.Invalid("invalid receipt", apperr.Field(f+".qty", "serial", "a serial number receives exactly 1 unit (one line per serial)"))
			}
			moves = append(moves, mv)
			if err := s.st.addPOReceived(ctx, tx, l.ID, r.Qty); err != nil {
				return err
			}
			l.QtyReceived = l.QtyReceived.Add(r.Qty)
			byID[l.ID] = l
			received = append(received, PurchaseOrderLine{ProductID: l.ProductID, SKU: p.SKU, Qty: r.Qty, UnitCostMinor: l.UnitCostMinor})
		}
		if err := s.checkIncomingSerials(ctx, tx, moves); err != nil {
			return err
		}
		wid := po.WarehouseID
		op, err := s.recordOperation(ctx, tx, tenantID, cfg, opSpec{Kind: OpReceipt, Ref: po.Number, WarehouseID: &wid,
			PurchaseOrderID: &po.ID}, moves)
		if err != nil {
			return err
		}
		full := true
		for _, l := range byID {
			if l.QtyReceived < l.Qty {
				full = false
			}
		}
		now := s.now()
		if po.State == POStateDraft {
			po.SentAt = &now
		}
		po.State, po.UpdatedAt = POStateSent, now
		if full {
			po.State, po.ReceivedAt = POStateReceived, &now
		}
		if err := s.st.updatePOHeader(ctx, tx, po); err != nil {
			return err
		}
		evt := poEvt(po, received)
		evt.OperationID, evt.ReceiptID, evt.ReceivedAt, evt.FullyReceived = &op.ID, &op.ID, &now, full
		if err := s.publish(ctx, tx, tenantID, EvtPOReceived, po.ID.String(), evt); err != nil {
			return err
		}
		if err := s.scheduleReorderCheck(ctx, tx, tenantID); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.purchase_order.received", "stock.purchase_order", id.String(), nil,
			map[string]any{"number": po.Number, "operation_id": op.ID, "fully_received": full})
	})
	if err != nil {
		return PurchaseOrder{}, err
	}
	return s.GetPO(ctx, tenantID, id)
}

// CancelPO cancels a draft or sent PO (what was already received stays in stock).
func (s *service) CancelPO(ctx context.Context, tenantID, id uuid.UUID) (PurchaseOrder, error) {
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		po, err := s.st.getPO(ctx, tx, id, true)
		if err != nil {
			return err
		}
		switch po.State {
		case POStateCancelled:
			return nil
		case POStateReceived:
			return apperr.Conflict("po_received", "a fully received purchase order cannot be cancelled")
		}
		now := s.now()
		po.State, po.CancelledAt, po.UpdatedAt = POStateCancelled, &now, now
		if err := s.st.updatePOHeader(ctx, tx, po); err != nil {
			return err
		}
		if err := s.scheduleReorderCheck(ctx, tx, tenantID); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.purchase_order.cancelled", "stock.purchase_order", id.String(), nil,
			map[string]any{"number": po.Number})
	})
	if err != nil {
		return PurchaseOrder{}, err
	}
	return s.GetPO(ctx, tenantID, id)
}

// purchaseOrdersPort implements contracts.PurchaseOrders: one PO without its lines, with the branch of its warehouse,
// read in the tenant's own transaction (RLS: another workspace's id is not found).
type purchaseOrdersPort struct{ s *service }

var _ contracts.PurchaseOrders = purchaseOrdersPort{}

func (p purchaseOrdersPort) GetPurchaseOrder(ctx context.Context, tenantID, id uuid.UUID) (contracts.PurchaseOrderSnapshot, error) {
	var out contracts.PurchaseOrderSnapshot
	err := p.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		po, err := p.s.st.poHeader(ctx, tx, id, false)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return contracts.ErrPurchaseOrderNotFound
			}
			return err
		}
		w, err := p.s.st.getWarehouse(ctx, tx, po.WarehouseID)
		if err != nil {
			return err
		}
		out = contracts.PurchaseOrderSnapshot{ID: po.ID, Number: po.Number, State: po.State, Origin: po.Origin,
			WarehouseID: po.WarehouseID, BranchID: w.BranchID, Currency: po.Currency, TotalMinor: po.TotalMinor}
		return nil
	})
	return out, err
}
