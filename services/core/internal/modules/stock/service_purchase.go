package stock

import (
	"context"
	"errors"
	"fmt"
	"sort"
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
// reorder rules
// ---------------------------------------------------------------------------

// ReorderRuleInput creates a reorder rule.
type ReorderRuleInput struct {
	ProductID       uuid.UUID  `json:"product_id" ts:"!"`
	WarehouseID     *uuid.UUID `json:"warehouse_id,omitempty"` // default warehouse when omitted
	MinQty          qty.Qty    `json:"min_qty" ts:"! QtyInput"`
	MaxQty          qty.Qty    `json:"max_qty" ts:"! QtyInput"`
	MultipleQty     *qty.Qty   `json:"multiple_qty,omitempty" ts:"QtyInput"`
	VendorContactID *uuid.UUID `json:"vendor_contact_id,omitempty"`
	VendorName      string     `json:"vendor_name,omitempty"`
	Active          *bool      `json:"active,omitempty"`
}

// ReorderRulePatch edits a reorder rule.
type ReorderRulePatch struct {
	MinQty          *qty.Qty   `json:"min_qty,omitempty"`
	MaxQty          *qty.Qty   `json:"max_qty,omitempty"`
	MultipleQty     *qty.Qty   `json:"multiple_qty,omitempty"`
	VendorContactID *uuid.UUID `json:"vendor_contact_id,omitempty"`
	VendorName      *string    `json:"vendor_name,omitempty"`
	Active          *bool      `json:"active,omitempty"`
}

func validateRule(r ReorderRule) error {
	var fes []apperr.FieldError
	if r.MinQty < 0 {
		fes = append(fes, apperr.Field("min_qty", "invalid", "min_qty must be >= 0"))
	}
	if r.MaxQty < r.MinQty || r.MaxQty <= 0 {
		fes = append(fes, apperr.Field("max_qty", "invalid", "max_qty must be > 0 and >= min_qty"))
	}
	if r.MultipleQty <= 0 {
		fes = append(fes, apperr.Field("multiple_qty", "invalid", "multiple_qty must be > 0"))
	}
	if utf8.RuneCountInString(r.VendorName) > 200 { // characters, not bytes (Bangla vendor names)
		fes = append(fes, apperr.Field("vendor_name", "too_long", "max 200 characters"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid reorder rule", fes...)
	}
	return nil
}

func (s *service) ListReorderRules(ctx context.Context, tenantID uuid.UUID, productID, warehouseID *uuid.UUID) ([]ReorderRule, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]ReorderRule, error) {
		return s.st.listReorderRules(ctx, tx, productID, warehouseID, false)
	})
}

func (s *service) CreateReorderRule(ctx context.Context, tenantID uuid.UUID, in ReorderRuleInput) (ReorderRule, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return ReorderRule{}, err
	}
	now := s.now()
	r := ReorderRule{ID: newID(), ProductID: in.ProductID, MinQty: in.MinQty, MaxQty: in.MaxQty, MultipleQty: qty.Int(1),
		VendorContactID: in.VendorContactID, VendorName: strings.TrimSpace(in.VendorName), Active: deref(in.Active, true),
		CreatedAt: now, UpdatedAt: now}
	if in.MultipleQty != nil {
		r.MultipleQty = *in.MultipleQty
	}
	if err := validateRule(r); err != nil {
		return r, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, err := s.st.getProduct(ctx, tx, in.ProductID)
		if err != nil {
			return err
		}
		if p.Type != TypeStockable || p.VariantCount > 0 {
			return apperr.Unprocessable("not_replenishable", "reorder rules apply to stockable products without variants (use a variant)")
		}
		if in.WarehouseID != nil {
			w, err := s.st.getWarehouse(ctx, tx, *in.WarehouseID)
			if err != nil {
				return err
			}
			r.WarehouseID = w.ID
		} else {
			w, err := s.defaultWarehouse(ctx, tx, cfg)
			if err != nil {
				return err
			}
			r.WarehouseID = w.ID
		}
		if err := s.st.insertReorderRule(ctx, tx, tenantID, r); err != nil {
			return err
		}
		if err := s.scheduleReorderCheck(ctx, tx, tenantID); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.reorder_rule.created", "stock.reorder_rule", r.ID.String(), nil, r)
	})
	return r, err
}

func (s *service) UpdateReorderRule(ctx context.Context, tenantID, id uuid.UUID, p ReorderRulePatch) (ReorderRule, error) {
	var out ReorderRule
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		before, err := s.st.getReorderRule(ctx, tx, id, true)
		if err != nil {
			return err
		}
		r := before
		if p.MinQty != nil {
			r.MinQty = *p.MinQty
		}
		if p.MaxQty != nil {
			r.MaxQty = *p.MaxQty
		}
		if p.MultipleQty != nil {
			r.MultipleQty = *p.MultipleQty
		}
		if p.VendorContactID != nil {
			r.VendorContactID = p.VendorContactID
		}
		if p.VendorName != nil {
			r.VendorName = strings.TrimSpace(*p.VendorName)
		}
		if p.Active != nil {
			r.Active = *p.Active
		}
		if err := validateRule(r); err != nil {
			return err
		}
		r.UpdatedAt = s.now()
		r.Triggered = false // re-evaluated on the next run with the new thresholds
		if err := s.st.updateReorderRule(ctx, tx, r); err != nil {
			return err
		}
		if err := s.scheduleReorderCheck(ctx, tx, tenantID); err != nil {
			return err
		}
		out = r
		return s.audit(ctx, tx, tenantID, "stock.reorder_rule.updated", "stock.reorder_rule", id.String(), before, r)
	})
	return out, err
}

func (s *service) DeleteReorderRule(ctx context.Context, tenantID, id uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		before, err := s.st.getReorderRule(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if err := s.st.deleteReorderRule(ctx, tx, id); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.reorder_rule.deleted", "stock.reorder_rule", id.String(), before, nil)
	})
}

// reorderEvent is the payload of stock.reorder.triggered (event-catalog §3.4).
type reorderEvent struct {
	ProductID       uuid.UUID  `json:"product_id"`
	SKU             string     `json:"sku"`
	WarehouseID     uuid.UUID  `json:"warehouse_id"`
	OnHand          qty.Qty    `json:"on_hand"`
	Reserved        qty.Qty    `json:"reserved"`
	Available       qty.Qty    `json:"available"`
	Incoming        qty.Qty    `json:"incoming"`
	ReorderPoint    qty.Qty    `json:"reorder_point"`
	SuggestedQty    qty.Qty    `json:"suggested_qty"`
	Source          string     `json:"source"` // reorder_rule | low_stock_threshold
	RuleID          *uuid.UUID `json:"rule_id"`
	PurchaseOrderID *uuid.UUID `json:"purchase_order_id"`
}

// ReorderResult reports a reorder run. Checked counts the product × warehouse stock levels evaluated (every
// stockable product with stock, an open PO or a rule, in each warehouse), not the reorder rules.
type ReorderResult struct {
	Checked           int         `json:"checked"`
	Triggered         int         `json:"triggered"`
	LowStock          int         `json:"low_stock"`
	PurchaseOrders    []uuid.UUID `json:"purchase_order_ids"`
	TriggeredSKUs     []string    `json:"triggered_skus"`
	PurchaseOrdersOff bool        `json:"purchase_orders_disabled,omitempty"`
}

// suggestQty is what brings the forecast back to max, rounded up to the rule's multiple.
func suggestQty(forecast, maxQty, multiple qty.Qty) qty.Qty {
	need := maxQty.Sub(forecast)
	if need <= 0 {
		return 0
	}
	if multiple <= 0 {
		return need
	}
	n := need.Raw() / multiple.Raw()
	if need.Raw()%multiple.Raw() != 0 {
		n++
	}
	return qty.FromRaw(n * multiple.Raw())
}

// RunReorder evaluates reorder rules (forecast = on hand − reserved + incoming < min → stock.reorder.triggered and
// a line on the vendor's draft reorder PO) and the low_stock_threshold for products without a rule.
// Rules fire once until the forecast is back at or above min (Triggered flag); thresholds once per dip
// (stock.low_stock_flags).
func (s *service) RunReorder(ctx context.Context, tenantID uuid.UUID) (ReorderResult, error) {
	res := ReorderResult{PurchaseOrders: []uuid.UUID{}, TriggeredSKUs: []string{}}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return res, err
	}
	poOn := s.flag(ctx, tenantID, FlagPurchaseOrders)
	res.PurchaseOrdersOff = !poOn
	threshold := cfg.lowStockThreshold()
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := s.st.forecasts(ctx, tx)
		if err != nil {
			return err
		}
		rules, err := s.st.listReorderRules(ctx, tx, nil, nil, true)
		if err != nil {
			return err
		}
		ruleOf := map[[2]uuid.UUID]ReorderRule{}
		for _, r := range rules {
			ruleOf[[2]uuid.UUID{r.ProductID, r.WarehouseID}] = r
		}
		flags, err := s.st.lowStockFlags(ctx, tx)
		if err != nil {
			return err
		}
		pids := make([]uuid.UUID, 0, len(rows))
		for _, f := range rows {
			pids = append(pids, f.ProductID)
		}
		products, err := s.st.productsByIDs(ctx, tx, uniq(pids))
		if err != nil {
			return err
		}
		now := s.now()
		pos := map[uuid.UUID]bool{}
		// the reorder POs this tick drafts, as the tick leaves them: their stock.purchase_order.created goes once every
		// line is on them (BUG-1411), not with the first product's line alone
		var drafted []uuid.UUID
		draftedPO := map[uuid.UUID]PurchaseOrder{}
		for _, f := range rows {
			res.Checked++
			key := [2]uuid.UUID{f.ProductID, f.WarehouseID}
			p := products[f.ProductID]
			avail := f.OnHand.Sub(f.Reserved)
			if r, ok := ruleOf[key]; ok {
				forecast := f.forecast()
				switch {
				case forecast < r.MinQty && !r.Triggered:
					claimed, err := s.st.claimReorderTrigger(ctx, tx, r.ID, now)
					if err != nil {
						return err
					}
					if !claimed { // a concurrent run fired it
						continue
					}
					suggested := suggestQty(forecast, r.MaxQty, r.MultipleQty)
					evt := reorderEvent{ProductID: p.ID, SKU: p.SKU, WarehouseID: f.WarehouseID, OnHand: f.OnHand, Reserved: f.Reserved,
						Available: avail, Incoming: f.Incoming, ReorderPoint: r.MinQty, SuggestedQty: suggested,
						Source: "reorder_rule", RuleID: &r.ID}
					if poOn && suggested > 0 {
						po, created, err := s.addToReorderPO(ctx, tx, tenantID, r, p, suggested)
						if err != nil {
							return err
						}
						if _, ok := draftedPO[po.ID]; ok || created {
							if !ok {
								drafted = append(drafted, po.ID)
							}
							draftedPO[po.ID] = po
						}
						evt.PurchaseOrderID = &po.ID
						if !pos[po.ID] {
							pos[po.ID] = true
							res.PurchaseOrders = append(res.PurchaseOrders, po.ID)
						}
					}
					if err := s.publish(ctx, tx, tenantID, EvtReorderTriggered, p.ID.String(), evt); err != nil {
						return err
					}
					res.Triggered++
					res.TriggeredSKUs = append(res.TriggeredSKUs, p.SKU)
				case forecast >= r.MinQty && r.Triggered:
					if err := s.st.rearmReorderRule(ctx, tx, r.ID, now); err != nil {
						return err
					}
				}
				continue
			}
			if threshold <= 0 {
				continue
			}
			low := avail < threshold
			switch {
			case low && !flags[key]:
				raised, err := s.st.setLowStockFlag(ctx, tx, tenantID, p.ID, f.WarehouseID, true, now)
				if err != nil {
					return err
				}
				if !raised { // a concurrent run raised it
					continue
				}
				evt := reorderEvent{ProductID: p.ID, SKU: p.SKU, WarehouseID: f.WarehouseID, OnHand: f.OnHand, Reserved: f.Reserved,
					Available: avail, Incoming: f.Incoming, ReorderPoint: threshold,
					SuggestedQty: max(threshold.Add(threshold).Sub(f.forecast()), 0), Source: "low_stock_threshold"}
				if err := s.publish(ctx, tx, tenantID, EvtReorderTriggered, p.ID.String(), evt); err != nil {
					return err
				}
				res.LowStock++
				res.TriggeredSKUs = append(res.TriggeredSKUs, p.SKU)
			case !low && flags[key]:
				if _, err := s.st.setLowStockFlag(ctx, tx, tenantID, p.ID, f.WarehouseID, false, now); err != nil {
					return err
				}
			}
		}
		for _, id := range drafted {
			po := draftedPO[id]
			if err := s.publish(ctx, tx, tenantID, EvtPOCreated, po.ID.String(), poEvt(po, po.Lines)); err != nil {
				return err
			}
		}
		return nil
	})
	return res, err
}

// LowStockItem is one product × warehouse below its reorder point (GET /v1/stock/low-stock).
type LowStockItem struct {
	ProductID     uuid.UUID  `json:"product_id"`
	SKU           string     `json:"sku"`
	Name          string     `json:"name"`
	WarehouseID   uuid.UUID  `json:"warehouse_id"`
	WarehouseCode string     `json:"warehouse_code"`
	WarehouseName string     `json:"warehouse_name"`
	OnHand        qty.Qty    `json:"on_hand"`
	Reserved      qty.Qty    `json:"reserved"`
	Available     qty.Qty    `json:"available"`                                          // on hand − reserved
	Incoming      qty.Qty    `json:"incoming"`                                           // open (draft / sent) purchase orders
	Forecast      qty.Qty    `json:"forecast"`                                           // available + incoming
	Threshold     qty.Qty    `json:"threshold"`                                          // the rule's min_qty, or the low_stock_threshold setting
	Source        string     `json:"source" ts:"'low_stock_threshold' | 'reorder_rule'"` // reorder_rule | low_stock_threshold
	RuleID        *uuid.UUID `json:"rule_id"`
	SuggestedQty  qty.Qty    `json:"suggested_qty"`
	OutOfStock    bool       `json:"out_of_stock"` // available ≤ 0
}

// LowStockReport is GET /v1/stock/low-stock: what RunReorder would flag, read-only and without the
// once-per-dip flags, plus the tenant's low_stock_threshold setting.
type LowStockReport struct {
	LowStockThreshold qty.Qty        `json:"low_stock_threshold"`
	Data              []LowStockItem `json:"data"`
}

// LowStock lists stockable products below their reorder point: forecast < min_qty for products with a reorder
// rule (like RunReorder), available < low_stock_threshold for the others (0 = off). Lowest available first.
func (s *service) LowStock(ctx context.Context, tenantID uuid.UUID, warehouseID *uuid.UUID) (LowStockReport, error) {
	out := LowStockReport{Data: []LowStockItem{}}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return out, err
	}
	threshold := cfg.lowStockThreshold()
	out.LowStockThreshold = threshold
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := s.st.forecasts(ctx, tx)
		if err != nil {
			return err
		}
		rules, err := s.st.listReorderRules(ctx, tx, nil, nil, true)
		if err != nil {
			return err
		}
		ruleOf := map[[2]uuid.UUID]ReorderRule{}
		for _, r := range rules {
			ruleOf[[2]uuid.UUID{r.ProductID, r.WarehouseID}] = r
		}
		whs, err := s.st.listWarehouses(ctx, tx, false)
		if err != nil {
			return err
		}
		wh := map[uuid.UUID]Warehouse{}
		for _, w := range whs {
			wh[w.ID] = w
		}
		pids := make([]uuid.UUID, 0, len(rows))
		for _, f := range rows {
			pids = append(pids, f.ProductID)
		}
		products, err := s.st.productsByIDs(ctx, tx, uniq(pids))
		if err != nil {
			return err
		}
		for _, f := range rows {
			if warehouseID != nil && f.WarehouseID != *warehouseID {
				continue
			}
			p := products[f.ProductID]
			avail := f.OnHand.Sub(f.Reserved)
			it := LowStockItem{ProductID: p.ID, SKU: p.SKU, Name: p.Name, WarehouseID: f.WarehouseID, WarehouseCode: wh[f.WarehouseID].Code,
				WarehouseName: wh[f.WarehouseID].Name, OnHand: f.OnHand, Reserved: f.Reserved, Available: avail, Incoming: f.Incoming,
				Forecast: f.forecast(), OutOfStock: avail <= 0}
			if r, ok := ruleOf[[2]uuid.UUID{f.ProductID, f.WarehouseID}]; ok {
				if f.forecast() >= r.MinQty {
					continue
				}
				id := r.ID
				it.Threshold, it.Source, it.RuleID = r.MinQty, "reorder_rule", &id
				it.SuggestedQty = suggestQty(f.forecast(), r.MaxQty, r.MultipleQty)
			} else {
				if threshold <= 0 || avail >= threshold {
					continue
				}
				it.Threshold, it.Source = threshold, "low_stock_threshold"
				it.SuggestedQty = max(threshold.Add(threshold).Sub(f.forecast()), 0)
			}
			out.Data = append(out.Data, it)
		}
		return nil
	})
	sort.SliceStable(out.Data, func(i, j int) bool {
		if out.Data[i].Available != out.Data[j].Available {
			return out.Data[i].Available < out.Data[j].Available
		}
		return out.Data[i].SKU < out.Data[j].SKU
	})
	return out, err
}

// addToReorderPO adds (or tops up) a line on the open draft reorder PO of the rule's vendor and warehouse; created
// reports a new draft, whose stock.purchase_order.created the caller publishes once the tick has put every line on it.
// A later tick topping the draft up publishes nothing: a consumer reads the PO's current total through
// contracts.PurchaseOrders (pilot's reorder rule weighs it as unknown, so a person approves it with two steps).
func (s *service) addToReorderPO(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r ReorderRule, p Product, q qty.Qty) (PurchaseOrder, bool, error) {
	po, found, err := s.st.draftReorderPO(ctx, tx, r.WarehouseID, r.VendorContactID, r.VendorName, p.Currency)
	if err != nil {
		return po, false, err
	}
	now := s.now()
	if !found {
		num, err := s.nextPONumber(ctx, tx, tenantID)
		if err != nil {
			return po, false, err
		}
		po = PurchaseOrder{ID: newID(), Number: num, State: POStateDraft, VendorContactID: r.VendorContactID, VendorName: r.VendorName,
			WarehouseID: r.WarehouseID, Currency: p.Currency, Origin: contracts.POOriginReorder, Note: "Auto-generated by reorder rules",
			Version: 1, CreatedAt: now, UpdatedAt: now}
		if err := s.st.insertPO(ctx, tx, tenantID, po); err != nil {
			return po, false, err
		}
	}
	merged := false
	for i := range po.Lines {
		if po.Lines[i].ProductID == p.ID {
			po.Lines[i].Qty = po.Lines[i].Qty.Add(q)
			merged = true
		}
	}
	if !merged {
		po.Lines = append(po.Lines, PurchaseOrderLine{ID: newID(), LineNo: len(po.Lines) + 1, ProductID: p.ID, SKU: p.SKU, Qty: q,
			UnitCostMinor: p.CostMinor})
	}
	if po.TotalMinor, err = poTotal(po.Lines, po.Currency); err != nil {
		return po, false, err
	}
	po.UpdatedAt = now
	if err := s.st.replacePOLines(ctx, tx, tenantID, po.ID, po.Lines); err != nil {
		return po, false, err
	}
	return po, !found, s.st.updatePOHeader(ctx, tx, po)
}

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
