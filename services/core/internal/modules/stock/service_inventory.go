package stock

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Inventory is Odoo-style double entry: every move goes from one location to another; quants (on-hand per
// product × location × lot) are changed ONLY by applying done moves (applyMoves) and, for reserved_qty, by
// reservations. Lock order everywhere: reservation row → quants in ascending id order.

// ---------------------------------------------------------------------------
// warehouses & locations
// ---------------------------------------------------------------------------

var virtualLocations = []struct{ code, name, kind string }{
	{LocCodeCustomers, "Customers", LocCustomer},
	{LocCodeVendors, "Vendors", LocSupplier},
	{LocCodeAdjustment, "Inventory adjustment", LocVirtual},
	{LocCodeScrap, "Scrap / write-off", LocLoss},
	{LocCodeTransit, "Inter-warehouse transit", LocTransit},
}

// virtualLocation returns a tenant-level location by code, creating the standard set on first use.
func (s *service) virtualLocation(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, code string) (Location, error) {
	l, err := s.st.locationByCode(ctx, tx, code)
	if err == nil || !apperr.IsNotFound(err) {
		return l, err
	}
	if err := s.ensureVirtualLocations(ctx, tx, tenantID); err != nil {
		return l, err
	}
	return s.st.locationByCode(ctx, tx, code)
}

func (s *service) ensureVirtualLocations(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) error {
	now := s.now()
	for _, v := range virtualLocations {
		if err := s.st.insertLocation(ctx, tx, tenantID, Location{ID: newID(), Code: v.code, Name: v.name, Kind: v.kind,
			CreatedAt: now}, true); err != nil {
			return err
		}
	}
	return nil
}

// WarehouseInput creates a warehouse in a branch (the default branch when BranchID is nil).
type WarehouseInput struct {
	Code      string            `json:"code" ts:"!"`
	Name      string            `json:"name" ts:"!"`
	Address   contracts.Address `json:"address"`
	IsDefault bool              `json:"is_default"`
	BranchID  *uuid.UUID        `json:"branch_id,omitempty"`
}

// WarehousePatch edits a warehouse. BranchID moves it to another branch (not while it is its branch's default).
type WarehousePatch struct {
	Name      *string            `json:"name,omitempty"`
	Address   *contracts.Address `json:"address,omitempty"`
	IsDefault *bool              `json:"is_default,omitempty"`
	BranchID  *uuid.UUID         `json:"branch_id,omitempty"`
	Archived  *bool              `json:"archived,omitempty"`
}

// WarehouseDetail is a warehouse with its locations.
type WarehouseDetail struct {
	Warehouse
	Locations []Location `json:"locations"`
}

// ListWarehouses lists the warehouses of the branches the caller may see (httpx.BranchScope, B2).
func (s *service) ListWarehouses(ctx context.Context, tenantID uuid.UUID, includeArchived bool) ([]Warehouse, error) {
	var out []Warehouse
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listWarehouses(ctx, tx, includeArchived)
		return err
	})
	if err != nil {
		return nil, err
	}
	scope := httpx.BranchScopeFrom(ctx)
	if _, err := scope.Narrow(nil); err != nil { // a scope with no branch at all is refused, as every other list is
		return nil, err
	}
	if scope.Unscoped() {
		return out, nil
	}
	return slices.DeleteFunc(out, func(w Warehouse) bool { return !scope.Allows(w.BranchID) }), nil
}

func (s *service) GetWarehouse(ctx context.Context, tenantID, id uuid.UUID) (WarehouseDetail, error) {
	var out WarehouseDetail
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		w, err := s.st.getWarehouse(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := httpx.BranchScopeFrom(ctx).Check(w.BranchID); err != nil { // B2
			return err
		}
		out.Warehouse = w
		out.Locations, err = s.st.listLocations(ctx, tx, &id, "")
		return err
	})
	return out, err
}

func (s *service) CreateWarehouse(ctx context.Context, tenantID uuid.UUID, in WarehouseInput) (WarehouseDetail, error) {
	var out WarehouseDetail
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		w, err := s.createWarehouseTx(ctx, tx, tenantID, in)
		if err != nil {
			return err
		}
		if err := httpx.BranchScopeFrom(ctx).Check(w.BranchID); err != nil { // B2: within the caller's branches (rolls back)
			return err
		}
		out.Warehouse = w
		if out.Locations, err = s.st.listLocations(ctx, tx, &w.ID, ""); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.warehouse.created", "stock.warehouse", w.ID.String(), nil, w)
	})
	return out, err
}

func (s *service) createWarehouseTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, in WarehouseInput) (Warehouse, error) {
	now := s.now()
	w := Warehouse{ID: newID(), Code: strings.ToUpper(strings.TrimSpace(in.Code)), Name: strings.TrimSpace(in.Name),
		Address: in.Address, IsDefault: in.IsDefault, CreatedAt: now, UpdatedAt: now}
	var fes []apperr.FieldError
	if !whCodeRe.MatchString(w.Code) {
		fes = append(fes, apperr.Field("code", "invalid", "1-32 characters: A-Z, 0-9, '_' or '-' (e.g. DHK)"))
	}
	if n := len([]rune(w.Name)); n < 1 || n > 120 {
		fes = append(fes, apperr.Field("name", "required", "name is required (max 120 characters)"))
	}
	if len(fes) > 0 {
		return w, apperr.Invalid("invalid warehouse", fes...)
	}
	branch, err := s.resolveBranch(ctx, tx, tenantID, in.BranchID)
	if err != nil {
		return w, err
	}
	w.BranchID = branch.ID
	existing, err := s.st.listWarehouses(ctx, tx, false)
	if err != nil {
		return w, err
	}
	if len(existing) == 0 {
		w.IsDefault = true
	} else if w.IsDefault {
		if _, err := tx.Exec(ctx, `UPDATE stock.warehouses SET is_default = false, updated_at = $1 WHERE is_default`, now); err != nil {
			return w, err
		}
	}
	if err := s.st.insertWarehouse(ctx, tx, tenantID, w); err != nil {
		return w, err
	}
	wid := w.ID
	if err := s.st.insertLocation(ctx, tx, tenantID, Location{ID: newID(), WarehouseID: &wid, Code: w.Code + "/STOCK",
		Name: w.Name + " — stock", Kind: LocInternal, IsPrimary: true, CreatedAt: now}, false); err != nil {
		return w, err
	}
	if err := s.ensureVirtualLocations(ctx, tx, tenantID); err != nil {
		return w, err
	}
	if branch.DefaultWarehouseID == nil { // the branch's first warehouse is its default
		branch.DefaultWarehouseID, branch.UpdatedAt = &wid, now
		if err := s.st.updateBranch(ctx, tx, branch); err != nil {
			return w, err
		}
	}
	return w, s.scheduleTick(ctx, tx, tenantID, 0)
}

func (s *service) UpdateWarehouse(ctx context.Context, tenantID, id uuid.UUID, p WarehousePatch) (WarehouseDetail, error) {
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		before, err := s.st.getWarehouse(ctx, tx, id)
		if err != nil {
			return err
		}
		scope := httpx.BranchScopeFrom(ctx) // B2: the warehouse's branch, and the one it moves to
		if err := scope.Check(before.BranchID); err != nil {
			return err
		}
		if p.BranchID != nil {
			if err := scope.Check(*p.BranchID); err != nil {
				return err
			}
		}
		w := before
		if p.Name != nil {
			w.Name = strings.TrimSpace(*p.Name)
			if n := len([]rune(w.Name)); n < 1 || n > 120 {
				return apperr.Invalid("invalid warehouse", apperr.Field("name", "required", "name is required (max 120 characters)"))
			}
		}
		if p.Address != nil {
			w.Address = *p.Address
		}
		if p.IsDefault != nil {
			if !*p.IsDefault && before.IsDefault {
				return apperr.Unprocessable("default_required", "make another warehouse the default instead")
			}
			w.IsDefault = *p.IsDefault
		}
		now := s.now()
		if p.BranchID != nil && *p.BranchID != w.BranchID {
			if _, err := s.resolveBranch(ctx, tx, tenantID, p.BranchID); err != nil {
				return err
			}
			if _, err := s.adoptWarehouse(ctx, tx, id, *p.BranchID); err != nil {
				return err
			}
			w.BranchID = *p.BranchID
		}
		if p.Archived != nil {
			if *p.Archived && w.ArchivedAt == nil {
				if w.IsDefault {
					return apperr.Unprocessable("default_warehouse", "the default warehouse cannot be archived")
				}
				if b, err := s.st.getBranch(ctx, tx, w.BranchID); err != nil {
					return err
				} else if b.DefaultWarehouseID != nil && *b.DefaultWarehouseID == w.ID {
					return apperr.Unprocessable("branch_default_warehouse", "the default warehouse of branch "+b.Code+" cannot be archived")
				}
				has, err := s.st.warehouseHasStock(ctx, tx, id)
				if err != nil {
					return err
				}
				if has {
					return apperr.Unprocessable("warehouse_has_stock", "move the stock out of the warehouse before archiving it")
				}
				w.ArchivedAt = &now
			} else if !*p.Archived {
				w.ArchivedAt = nil
			}
		}
		w.UpdatedAt = now
		if err := s.st.updateWarehouse(ctx, tx, w); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.warehouse.updated", "stock.warehouse", id.String(), before, w)
	})
	if err != nil {
		return WarehouseDetail{}, err
	}
	return s.GetWarehouse(ctx, tenantID, id)
}

// LocationInput creates a location.
type LocationInput struct {
	WarehouseID *uuid.UUID   `json:"warehouse_id,omitempty"`
	Code        string       `json:"code" ts:"!"`
	Name        string       `json:"name" ts:"!"`
	Kind        LocationKind `json:"kind" ts:"!"`
}

func (s *service) ListLocations(ctx context.Context, tenantID uuid.UUID, warehouseID *uuid.UUID, kind string) ([]Location, error) {
	var out []Location
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.ensureVirtualLocations(ctx, tx, tenantID); err != nil {
			return err
		}
		var err error
		out, err = s.st.listLocations(ctx, tx, warehouseID, kind)
		return err
	})
	return out, err
}

func (s *service) CreateLocation(ctx context.Context, tenantID uuid.UUID, in LocationInput) (Location, error) {
	l := Location{ID: newID(), WarehouseID: in.WarehouseID, Code: strings.ToUpper(strings.TrimSpace(in.Code)),
		Name: strings.TrimSpace(in.Name), Kind: strings.ToLower(strings.TrimSpace(in.Kind)), CreatedAt: s.now()}
	if l.Kind == "" {
		l.Kind = LocInternal
	}
	var fes []apperr.FieldError
	if !locCodeRe.MatchString(l.Code) {
		fes = append(fes, apperr.Field("code", "invalid", "1-64 characters: A-Z, 0-9, '_', '/', '-' (e.g. DHK/SHELF-A)"))
	}
	if n := len([]rune(l.Name)); n < 1 || n > 120 {
		fes = append(fes, apperr.Field("name", "required", "name is required"))
	}
	switch l.Kind {
	case LocInternal, LocTransit:
	case LocCustomer, LocSupplier, LocLoss, LocVirtual:
	default:
		fes = append(fes, apperr.Field("kind", "invalid", "internal, transit, customer, supplier, loss or virtual"))
	}
	if l.Kind == LocInternal && l.WarehouseID == nil {
		fes = append(fes, apperr.Field("warehouse_id", "required", "internal locations belong to a warehouse"))
	}
	if len(fes) > 0 {
		return l, apperr.Invalid("invalid location", fes...)
	}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if l.WarehouseID != nil {
			w, err := s.st.getWarehouse(ctx, tx, *l.WarehouseID)
			if err != nil {
				return err
			}
			if w.ArchivedAt != nil {
				return apperr.Unprocessable("warehouse_archived", "the warehouse is archived")
			}
		}
		if err := s.st.insertLocation(ctx, tx, tenantID, l, false); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.location.created", "stock.location", l.ID.String(), nil, l)
	})
	return l, err
}

// defaultWarehouse resolves the default_warehouse_code setting, else the warehouse flagged default.
func (s *service) defaultWarehouse(ctx context.Context, tx pgx.Tx, cfg Settings) (Warehouse, error) {
	if code := strings.TrimSpace(cfg.DefaultWarehouseCode); code != "" {
		w, err := s.st.warehouseByCode(ctx, tx, code)
		if err == nil && w.ArchivedAt == nil {
			return w, nil
		}
		if err != nil && !apperr.IsNotFound(err) {
			return w, err
		}
	}
	ws, err := s.st.listWarehouses(ctx, tx, false)
	if err != nil {
		return Warehouse{}, err
	}
	if len(ws) == 0 {
		return Warehouse{}, apperr.Unprocessable("no_warehouse", "the workspace has no warehouse yet")
	}
	return ws[0], nil
}

// provisionTenant creates the default branch, its default warehouse and the virtual locations when the tenant has
// none (idempotent).
func (s *service) provisionTenant(ctx context.Context, tenantID uuid.UUID) error {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		branch, err := s.ensureDefaultBranch(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		ws, err := s.st.listWarehouses(ctx, tx, true)
		if err != nil {
			return err
		}
		if len(ws) > 0 {
			if branch.DefaultWarehouseID == nil { // a branch created before its warehouses (never after 0003; defensive)
				for _, w := range ws {
					if w.ArchivedAt == nil && w.BranchID == branch.ID {
						id := w.ID
						branch.DefaultWarehouseID, branch.UpdatedAt = &id, s.now()
						if err := s.st.updateBranch(ctx, tx, branch); err != nil {
							return err
						}
						break
					}
				}
			}
			return s.ensureVirtualLocations(ctx, tx, tenantID)
		}
		code := strings.ToUpper(strings.TrimSpace(cfg.DefaultWarehouseCode))
		if !whCodeRe.MatchString(code) {
			code = "MAIN"
		}
		w, err := s.createWarehouseTx(ctx, tx, tenantID, WarehouseInput{Code: code, Name: "Main warehouse", IsDefault: true, BranchID: &branch.ID})
		if err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.warehouse.created", "stock.warehouse", w.ID.String(), nil, w)
	})
}

// ---------------------------------------------------------------------------
// lots
// ---------------------------------------------------------------------------

// LotInput creates a lot/serial number.
type LotInput struct {
	ProductID uuid.UUID `json:"product_id" ts:"!"`
	Code      string    `json:"code" ts:"!"`
	ExpiresOn *string   `json:"expires_on,omitempty"`
}

func (s *service) ListLots(ctx context.Context, tenantID uuid.UUID, productID *uuid.UUID) ([]Lot, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Lot, error) {
		return s.st.listLots(ctx, tx, productID)
	})
}

func (s *service) CreateLot(ctx context.Context, tenantID uuid.UUID, in LotInput) (Lot, error) {
	if err := s.requireFlag(ctx, tenantID, FlagLotsSerials, "lot/serial tracking"); err != nil {
		return Lot{}, err
	}
	var l Lot
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, err := s.st.getProduct(ctx, tx, in.ProductID)
		if err != nil {
			return err
		}
		l, err = s.ensureLot(ctx, tx, tenantID, p, in.Code, in.ExpiresOn, true)
		if err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.lot.created", "stock.lot", l.ID.String(), nil, l)
	})
	return l, err
}

// ensureLot returns the product's lot with code, creating it (mustCreate: fail if it exists).
func (s *service) ensureLot(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p Product, code string, expiresOn *string, mustCreate bool) (Lot, error) {
	code = strings.TrimSpace(code)
	if p.Tracking == TrackNone {
		return Lot{}, apperr.Unprocessable("not_lot_tracked", fmt.Sprintf("product %s is not lot/serial tracked", p.SKU))
	}
	if !lotCodeRe.MatchString(code) {
		return Lot{}, apperr.Invalid("invalid lot", apperr.Field("code", "invalid", "1-64 letters, digits, '.', '_', '/', '-'"))
	}
	if expiresOn != nil {
		if _, err := time.Parse("2006-01-02", *expiresOn); err != nil {
			return Lot{}, apperr.Invalid("invalid lot", apperr.Field("expires_on", "invalid", "YYYY-MM-DD"))
		}
	}
	if !mustCreate {
		l, err := s.st.lotByCode(ctx, tx, p.ID, code)
		if err == nil || !apperr.IsNotFound(err) {
			return l, err
		}
	}
	l := Lot{ID: newID(), ProductID: p.ID, Code: code, Kind: p.Tracking, ExpiresOn: expiresOn, CreatedAt: s.now()}
	return l, s.st.insertLot(ctx, tx, tenantID, l)
}

// ---------------------------------------------------------------------------
// quants & availability
// ---------------------------------------------------------------------------

func (s *service) ListQuants(ctx context.Context, tenantID uuid.UUID, f QuantFilter, limit int) ([]Quant, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Quant, error) {
		return s.st.listQuants(ctx, tx, f, limit)
	})
}

// StockLevels returns on-hand / reserved / available / incoming per warehouse for products.
func (s *service) StockLevels(ctx context.Context, tenantID uuid.UUID, productIDs []uuid.UUID) (map[uuid.UUID][]StockLevel, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (map[uuid.UUID][]StockLevel, error) {
		return s.st.stockLevels(ctx, tx, productIDs)
	})
}

// Available is on-hand minus reserved over internal locations; templates sum their variants.
func (s *service) Available(ctx context.Context, tenantID, productID uuid.UUID, warehouseID *uuid.UUID) (qty.Qty, error) {
	var out qty.Qty
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, err := s.st.getProduct(ctx, tx, productID)
		if err != nil {
			return err
		}
		pids := []uuid.UUID{p.ID}
		if p.VariantCount > 0 {
			if pids, err = s.st.variantIDs(ctx, tx, p.ID); err != nil {
				return err
			}
		}
		out, err = s.st.availableSum(ctx, tx, pids, warehouseID)
		return err
	})
	return out, err
}

// ---------------------------------------------------------------------------
// recompute quants (ops action)
// ---------------------------------------------------------------------------

// RecomputeResult reports quant drift found (and fixed unless dry run).
type RecomputeResult struct {
	DryRun       bool         `json:"dry_run"`
	QuantsLocked int          `json:"quants_checked"`
	Drift        []QuantDrift `json:"drift"`
	Fixed        int          `json:"fixed"`
}

// RecomputeQuants rebuilds quants from done moves (stock-holding locations) and active reservations, and
// reports every difference. With dryRun the quants are left untouched.
func (s *service) RecomputeQuants(ctx context.Context, tenantID uuid.UUID, dryRun bool) (RecomputeResult, error) {
	res := RecomputeResult{DryRun: dryRun}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		n, err := s.st.lockAllQuants(ctx, tx)
		if err != nil {
			return err
		}
		res.QuantsLocked = n
		if res.Drift, err = s.st.quantDrift(ctx, tx); err != nil {
			return err
		}
		if dryRun || len(res.Drift) == 0 {
			return nil
		}
		now := s.now()
		for _, d := range res.Drift {
			if err := s.st.setQuant(ctx, tx, tenantID, d, now); err != nil {
				return err
			}
			res.Fixed++
		}
		return s.audit(ctx, tx, tenantID, "stock.quants.recomputed", "stock.quant", "", nil,
			map[string]any{"fixed": res.Fixed, "drift": res.Drift})
	})
	return res, err
}
