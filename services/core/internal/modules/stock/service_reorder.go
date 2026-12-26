package stock

import (
	"context"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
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
