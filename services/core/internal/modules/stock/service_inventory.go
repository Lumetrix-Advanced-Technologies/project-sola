package stock

import (
	"context"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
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
	Code      string            `json:"code"`
	Name      string            `json:"name"`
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
	WarehouseID *uuid.UUID `json:"warehouse_id,omitempty"`
	Code        string     `json:"code"`
	Name        string     `json:"name"`
	Kind        string     `json:"kind"`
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
	ProductID uuid.UUID `json:"product_id"`
	Code      string    `json:"code"`
	ExpiresOn *string   `json:"expires_on,omitempty"`
}

func (s *service) ListLots(ctx context.Context, tenantID uuid.UUID, productID *uuid.UUID) ([]Lot, error) {
	var out []Lot
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listLots(ctx, tx, productID)
		return err
	})
	return out, err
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
	var out []Quant
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listQuants(ctx, tx, f, limit)
		return err
	})
	return out, err
}

// StockLevels returns on-hand / reserved / available / incoming per warehouse for products.
func (s *service) StockLevels(ctx context.Context, tenantID uuid.UUID, productIDs []uuid.UUID) (map[uuid.UUID][]StockLevel, error) {
	var out map[uuid.UUID][]StockLevel
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.stockLevels(ctx, tx, productIDs)
		return err
	})
	return out, err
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
// operations (moves)
// ---------------------------------------------------------------------------

// OperationLineInput is one product line of POST /moves.
type OperationLineInput struct {
	ProductID uuid.UUID `json:"product_id"`
	// Qty is the quantity moved; for adjustments it is the signed delta (alternative: CountedQty).
	Qty        *qty.Qty `json:"qty,omitempty"`
	CountedQty *qty.Qty `json:"counted_qty,omitempty"` // adjustments: set on-hand to this count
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
	Kind     string               `json:"kind"` // transfer | adjustment | write_off | receipt
	Ref      string               `json:"ref,omitempty"`
	Note     string               `json:"note,omitempty"`
	BranchID *uuid.UUID           `json:"branch_id,omitempty"`
	Lines    []OperationLineInput `json:"lines"`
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
	var out Operation
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.getOperation(ctx, tx, id, false)
		return err
	})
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

// Release frees an active reservation. Released/expired → no-op; committed → 409; unknown → 404.
func (s *service) Release(ctx context.Context, tenantID uuid.UUID, ref, reason string) (Reservation, error) {
	if reason == "" {
		reason = "released"
	}
	return s.endActive(ctx, tenantID, ref, contracts.ReservationReleased, reason)
}

// ExpireReservation ends an active reservation as expired (reason ttl_elapsed) for the owner of its lifetime, as
// expireOne does at the TTL, but without waiting for stock's own clock (contracts.ReservationExpirer): live expires a
// lock's reservation when the lock's time is up, and both jobs are due at the same moment (BUG-0561: the end state
// used to depend on which ran first). Released/expired → no-op; committed → 409; unknown → 404.
func (s *service) ExpireReservation(ctx context.Context, tenantID uuid.UUID, ref string) (Reservation, error) {
	return s.endActive(ctx, tenantID, ref, contracts.ReservationExpired, "ttl_elapsed")
}

// endActive ends the active reservation ref in state (released | expired) with reason. Released/expired → no-op
// (returned as they are); committed → 409 reservation_not_active; unknown → 404.
func (s *service) endActive(ctx context.Context, tenantID uuid.UUID, ref, state, reason string) (Reservation, error) {
	var out Reservation
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		r, found, err := s.st.reservationByRef(ctx, tx, strings.TrimSpace(ref), true)
		if err != nil {
			return err
		}
		if !found {
			return contracts.ErrReservationNotFound.WithMessage("reservation %q not found", ref)
		}
		out = r
		switch r.State {
		case contracts.ReservationReleased, contracts.ReservationExpired:
			return nil
		case contracts.ReservationCommitted:
			return contracts.ErrReservationNotActive.WithMessage("reservation %q is committed (dispatched)", ref)
		}
		out, err = s.endReservation(ctx, tx, tenantID, r, state, reason)
		return err
	})
	return out, err
}

// endReservation releases the held quantities and sets the final state (released | expired).
func (s *service) endReservation(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r Reservation, state, reason string) (Reservation, error) {
	now := s.now()
	var pids []uuid.UUID
	deltas := map[uuid.UUID]qty.Qty{}
	for _, l := range r.Lines {
		if l.QuantID != nil {
			pids = append(pids, l.ProductID)
			deltas[*l.QuantID] = deltas[*l.QuantID].Sub(l.Qty)
		}
	}
	if len(pids) > 0 {
		// Lock EVERY quant of the products (a superset of the held ones), not just the held ones: callers release and
		// re-reserve in one transaction (sales re-reservation, live pinning), and the re-reserve then locks the
		// products' quants in other locations/warehouses too — taking those after the held ones would invert the
		// ascending lock order against a concurrent Reserve of the same product and deadlock.
		if err := s.st.lockProductQuants(ctx, tx, uniq(pids)); err != nil {
			return r, err
		}
		if err := s.st.addReserved(ctx, tx, deltas, now); err != nil {
			return r, err
		}
	}
	if err := s.st.setReservationState(ctx, tx, r.ID, state, reason, nil, now); err != nil {
		return r, err
	}
	typ := EvtReservationRelease
	if state == contracts.ReservationExpired {
		typ = EvtReservationExpired
		inc(s.expiredTotal)
	}
	if err := s.publish(ctx, tx, tenantID, typ, r.ID.String(), reservationStateEvent{ReservationID: r.ID, Ref: r.Ref, Reason: reason}); err != nil {
		return r, err
	}
	r.State, r.ReleaseReason, r.ReleasedAt, r.UpdatedAt = state, reason, &now, now
	return r, nil
}

// Commit turns an active reservation into done outgoing moves (internal → customer), one operation per
// warehouse, decrementing on-hand and reserved. Committed → no-op; released → 409 reservation_not_active;
// expired → 409 reservation_expired.
func (s *service) Commit(ctx context.Context, tenantID uuid.UUID, ref string) (Reservation, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Reservation{}, err
	}
	var out Reservation
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		r, found, err := s.st.reservationByRef(ctx, tx, strings.TrimSpace(ref), true)
		if err != nil {
			return err
		}
		if !found {
			return contracts.ErrReservationNotFound.WithMessage("reservation %q not found", ref)
		}
		out = r
		switch r.State {
		case contracts.ReservationCommitted:
			return nil
		case contracts.ReservationReleased:
			return contracts.ErrReservationNotActive.WithMessage("reservation %q was released", ref)
		case contracts.ReservationExpired:
			return contracts.ErrReservationExpired.WithMessage("reservation %q expired before it was committed", ref)
		}
		if r.AllowNegative { // reserved past the stock: the outgoing moves may take the quants below zero too
			cfg.AllowNegativeStock = true
		}
		out, err = s.commitLocked(ctx, tx, tenantID, cfg, r)
		return err
	})
	return out, err
}

func (s *service) commitLocked(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, r Reservation) (Reservation, error) {
	customers, err := s.virtualLocation(ctx, tx, tenantID, LocCodeCustomers)
	if err != nil {
		return r, err
	}
	pids := make([]uuid.UUID, 0, len(r.Lines))
	locIDs := map[uuid.UUID]bool{}
	for _, l := range r.Lines {
		pids = append(pids, l.ProductID)
		if l.LocationID != nil {
			locIDs[*l.LocationID] = true
		}
	}
	products, err := s.st.productsByIDs(ctx, tx, uniq(pids))
	if err != nil {
		return r, err
	}
	locs := map[uuid.UUID]Location{}
	for id := range locIDs {
		l, err := s.st.getLocation(ctx, tx, id)
		if err != nil {
			return r, err
		}
		locs[id] = l
	}
	// the reserved quants are locked by applyMoves (one ascending pass over everything the commit touches)
	// one operation per warehouse
	var whOrder []uuid.UUID
	byWH := map[uuid.UUID][]plannedMove{}
	for _, l := range r.Lines {
		p := products[l.ProductID]
		if l.LocationID == nil {
			continue
		}
		mv := plannedMove{product: p, from: locs[*l.LocationID], to: customers, consumeReserved: l.QuantID != nil, quantID: l.QuantID,
			Move: Move{ProductID: p.ID, SKU: p.SKU, Qty: l.Qty, Kind: OpOutgoing, LotID: l.LotID, UnitCostMinor: p.CostMinor,
				Currency: p.Currency}}
		if _, ok := byWH[l.WarehouseID]; !ok {
			whOrder = append(whOrder, l.WarehouseID)
		}
		byWH[l.WarehouseID] = append(byWH[l.WarehouseID], mv)
	}
	var opIDs []uuid.UUID
	var firstMove *uuid.UUID
	var evts []moveCompletedEvent
	for _, wid := range whOrder {
		w := wid
		op, err := s.recordOperation(ctx, tx, tenantID, cfg, opSpec{Kind: OpOutgoing, Ref: r.Ref, WarehouseID: &w,
			ReservationID: &r.ID, IdemKey: fmt.Sprintf("commit:%s:%s", r.ID, wid), CreatedBy: "system:stock",
			deferEvents: &evts}, byWH[wid])
		if err != nil {
			return r, err
		}
		opIDs = append(opIDs, op.ID)
		if firstMove == nil && len(op.Moves) > 0 {
			id := op.Moves[0].ID
			firstMove = &id
		}
	}
	if err := s.publishMerged(ctx, tx, tenantID, evts); err != nil { // one valued move per reservation
		return r, err
	}
	now := s.now()
	var opID *uuid.UUID
	if len(opIDs) > 0 {
		opID = &opIDs[0]
	}
	if err := s.st.setReservationState(ctx, tx, r.ID, contracts.ReservationCommitted, "", opID, now); err != nil {
		return r, err
	}
	if err := s.publish(ctx, tx, tenantID, EvtReservationCommit, r.ID.String(), reservationStateEvent{ReservationID: r.ID,
		Ref: r.Ref, MoveID: firstMove, OperationIDs: nonNil(opIDs)}); err != nil {
		return r, err
	}
	if err := s.scheduleReorderCheck(ctx, tx, tenantID); err != nil {
		return r, err
	}
	r.State, r.CommittedOperationID, r.CommittedAt, r.UpdatedAt = contracts.ReservationCommitted, opID, &now, now
	return r, nil
}

// expireDue expires active reservations whose TTL elapsed (oldest first, at most limit). Each reservation is
// expired in its own transaction so one failure does not block the rest.
func (s *service) expireDue(ctx context.Context, tenantID uuid.UUID, limit int) (int, error) {
	var refs []string
	now := s.now()
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		refs, err = s.st.dueReservationRefs(ctx, tx, now, limit)
		return err
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, ref := range refs {
		ok, err := s.expireOne(ctx, tenantID, ref)
		if err != nil {
			return n, err
		}
		if ok {
			n++
		}
	}
	return n, nil
}

// expireOne expires ref if it is still active and due (idempotent).
func (s *service) expireOne(ctx context.Context, tenantID uuid.UUID, ref string) (bool, error) {
	expired := false
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		r, found, err := s.st.reservationByRef(ctx, tx, ref, true)
		if err != nil || !found {
			return err
		}
		if r.State != contracts.ReservationActive || r.ExpiresAt == nil || r.ExpiresAt.After(s.now()) {
			return nil
		}
		_, err = s.endReservation(ctx, tx, tenantID, r, contracts.ReservationExpired, "ttl_elapsed")
		expired = err == nil
		return err
	})
	return expired, err
}

// GetReservation returns a reservation by ref.
func (s *service) GetReservationByRef(ctx context.Context, tenantID uuid.UUID, ref string) (Reservation, error) {
	var out Reservation
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		r, found, err := s.st.reservationByRef(ctx, tx, strings.TrimSpace(ref), false)
		if err != nil {
			return err
		}
		if !found {
			return contracts.ErrReservationNotFound.WithMessage("reservation %q not found", ref)
		}
		out = r
		return nil
	})
	return out, err
}

func (s *service) GetReservation(ctx context.Context, tenantID, id uuid.UUID) (Reservation, error) {
	var out Reservation
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.reservationByID(ctx, tx, id, false)
		return err
	})
	return out, err
}

func (s *service) ListReservations(ctx context.Context, tenantID uuid.UUID, f ReservationFilter, after *opCursor, limit int) ([]Reservation, error) {
	var out []Reservation
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if out, err = s.st.listReservations(ctx, tx, f, after, limit); err != nil {
			return err
		}
		ids := make([]uuid.UUID, 0, len(out))
		for _, r := range out {
			ids = append(ids, r.ID)
		}
		lines, err := s.st.linesFor(ctx, tx, ids)
		if err != nil {
			return err
		}
		for i := range out {
			out[i].Lines = nonNil(lines[out[i].ID])
		}
		return nil
	})
	return out, err
}

// returnReservation books the goods of a committed reservation back into stock (customer → the location they
// left from) at the outgoing cost, once per reservation (sales.order.refused / returned).
func (s *service) returnReservation(ctx context.Context, tenantID uuid.UUID, ref, reason string) (*Operation, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var out *Operation
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		r, found, err := s.st.reservationByRef(ctx, tx, ref, true)
		if err != nil || !found {
			return err
		}
		if r.State != contracts.ReservationCommitted || r.ReturnedOperationID != nil {
			return nil
		}
		outgoing, err := s.st.listMoves(ctx, tx, MoveFilter{Ref: r.Ref, Kind: OpOutgoing, State: StateDone}, nil, 1000)
		if err != nil {
			return err
		}
		customers, err := s.virtualLocation(ctx, tx, tenantID, LocCodeCustomers)
		if err != nil {
			return err
		}
		pids := make([]uuid.UUID, 0, len(outgoing))
		for _, m := range outgoing {
			pids = append(pids, m.ProductID)
		}
		products, err := s.st.productsByIDs(ctx, tx, uniq(pids))
		if err != nil {
			return err
		}
		var whOrder []uuid.UUID
		byWH := map[uuid.UUID][]plannedMove{}
		for _, m := range outgoing {
			if m.FromLocationID == customers.ID {
				continue
			}
			to, err := s.st.getLocation(ctx, tx, m.FromLocationID)
			if err != nil {
				return err
			}
			if to.ArchivedAt != nil && to.WarehouseID != nil {
				if to, err = s.st.primaryLocation(ctx, tx, *to.WarehouseID); err != nil {
					return err
				}
			}
			wid := deref(to.WarehouseID, uuid.Nil)
			if _, ok := byWH[wid]; !ok {
				whOrder = append(whOrder, wid)
			}
			byWH[wid] = append(byWH[wid], plannedMove{product: products[m.ProductID], from: customers, to: to,
				Move: Move{ProductID: m.ProductID, SKU: m.SKU, Qty: m.Qty, Kind: OpReturn, LotID: m.LotID,
					UnitCostMinor: m.UnitCostMinor, Currency: m.Currency}})
		}
		var first *uuid.UUID
		var evts []moveCompletedEvent
		for _, wid := range whOrder {
			w := wid
			op, err := s.recordOperation(ctx, tx, tenantID, cfg, opSpec{Kind: OpReturn, Ref: r.Ref, Note: reason, WarehouseID: &w,
				ReservationID: &r.ID, IdemKey: fmt.Sprintf("return:%s:%s", r.ID, wid), CreatedBy: "system:stock",
				deferEvents: &evts}, byWH[wid])
			if err != nil {
				return err
			}
			if first == nil {
				first = &op.ID
				out = &op
			}
		}
		if first == nil {
			return nil
		}
		if err := s.publishMerged(ctx, tx, tenantID, evts); err != nil {
			return err
		}
		return s.st.setReservationReturned(ctx, tx, r.ID, *first, s.now())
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
