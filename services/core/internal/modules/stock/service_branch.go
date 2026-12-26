package stock

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// Branches (public beta, track B1). A branch is a shop, outlet or office; the default branch is the workspace's
// implicit main branch, created with the deterministic id contracts.DefaultBranchID so every module's rows written
// before branches existed point at it. Every warehouse belongs to a branch; each branch has one default warehouse,
// where its sales ship from and where POST /moves lines that name no location land.

// defaultBranchName is the name of a provisioned default branch (the seeder renames the demo tenant's).
const defaultBranchName = "Main branch"

// ListBranches lists the branches a caller may see: every one for an unscoped caller, their own for a branch-scoped
// member or key (httpx.BranchScope, public beta track B2); the console's switcher and pickers read this.
func (s *service) ListBranches(ctx context.Context, tenantID uuid.UUID, includeArchived bool) ([]Branch, error) {
	out, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Branch, error) { return s.st.listBranches(ctx, tx, includeArchived) })
	if err != nil {
		return nil, err
	}
	return inScope(ctx, out, func(b Branch) uuid.UUID { return b.ID })
}

// inScope keeps the rows of the branches the caller may see: every one for an unscoped caller (httpx.BranchScope);
// a scope with no branch at all is refused, as every other list is.
func inScope[T any](ctx context.Context, rows []T, branchOf func(T) uuid.UUID) ([]T, error) {
	scope := httpx.BranchScopeFrom(ctx)
	if _, err := scope.Narrow(nil); err != nil {
		return nil, err
	}
	if scope.Unscoped() {
		return rows, nil
	}
	return slices.DeleteFunc(rows, func(r T) bool { return !scope.Allows(branchOf(r)) }), nil
}

func (s *service) GetBranch(ctx context.Context, tenantID, id uuid.UUID) (Branch, error) {
	out, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Branch, error) { return s.st.getBranch(ctx, tx, id) })
	if err != nil {
		return out, err
	}
	return out, httpx.BranchScopeFrom(ctx).Check(out.ID)
}

// DefaultBranch returns the tenant's default branch, provisioning the workspace (branch, warehouse, locations)
// when it has none yet.
func (s *service) DefaultBranch(ctx context.Context, tenantID uuid.UUID) (Branch, error) {
	out, err := db.TenantWrite(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Branch, error) { return s.ensureDefaultBranch(ctx, tx, tenantID) })
	if err != nil {
		return out, err
	}
	if out.DefaultWarehouseID == nil { // a tenant with a branch and no warehouse yet (never after provisioning)
		if err := s.provisionTenant(ctx, tenantID); err != nil {
			return out, err
		}
		return s.GetBranch(ctx, tenantID, out.ID)
	}
	return out, nil
}

// ensureDefaultBranch returns the default branch, creating it (under contracts.DefaultBranchID) when the tenant
// has none. Warehouses that exist without a branch (none after migration 0003; defensive) join it.
func (s *service) ensureDefaultBranch(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID) (Branch, error) {
	b, ok, err := s.st.defaultBranch(ctx, tx)
	if err != nil || ok {
		return b, err
	}
	now := s.now()
	b = Branch{ID: contracts.DefaultBranchID(tenantID), Code: "MAIN", Name: defaultBranchName, OpeningHours: map[string]string{},
		Timezone: "Asia/Dhaka", IsDefault: true, CreatedAt: now, UpdatedAt: now}
	if cfg, err := s.settings(ctx, tenantID); err == nil && cfg.PricingTimezone != "" {
		b.Timezone = cfg.PricingTimezone
	}
	if _, err := s.st.branchByCode(ctx, tx, b.Code); err == nil { // an archived MAIN left by someone: keep codes unique
		b.Code = "MAIN-" + strings.ToUpper(b.ID.String()[:4])
	} else if !apperr.IsNotFound(err) {
		return b, err
	}
	if err := s.st.insertBranch(ctx, tx, tenantID, b); err != nil {
		return b, err
	}
	if err := s.publish(ctx, tx, tenantID, EvtBranchCreated, b.ID.String(), branchEvent(b)); err != nil {
		return b, err
	}
	return b, s.audit(ctx, tx, tenantID, "stock.branch.created", "stock.branch", b.ID.String(), nil, b)
}

// branchEvent is the payload of stock.branch.created / updated.
func branchEvent(b Branch) map[string]any {
	return map[string]any{"branch_id": b.ID, "code": b.Code, "name": b.Name, "is_default": b.IsDefault,
		"default_warehouse_id": b.DefaultWarehouseID, "timezone": b.Timezone, "archived": b.ArchivedAt != nil}
}

// resolveBranch returns the live branch id to write under: the explicit one (404 unknown, 422 archived) or the
// default branch.
func (s *service) resolveBranch(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, id *uuid.UUID) (Branch, error) {
	if id == nil {
		return s.ensureDefaultBranch(ctx, tx, tenantID)
	}
	b, err := s.st.getBranch(ctx, tx, *id)
	if err != nil {
		return b, err
	}
	if b.ArchivedAt != nil {
		return b, contracts.ErrBranchArchived
	}
	return b, nil
}

func (s *service) CreateBranch(ctx context.Context, tenantID uuid.UUID, in BranchInput) (Branch, error) {
	// a new branch is nobody's yet: only a caller who sees every branch opens one (B2)
	if err := httpx.BranchScopeFrom(ctx).RequireUnscoped("opening a branch"); err != nil {
		return Branch{}, err
	}
	now := s.now()
	b := Branch{ID: newID(), Code: strings.ToUpper(strings.TrimSpace(in.Code)), Name: strings.TrimSpace(in.Name), Address: in.Address,
		TradeLicence: strings.TrimSpace(in.TradeLicence), BIN: strings.TrimSpace(in.BIN), Phone: strings.TrimSpace(in.Phone),
		OpeningHours: in.OpeningHours, Timezone: strings.TrimSpace(in.Timezone), IsDefault: in.IsDefault, CreatedAt: now, UpdatedAt: now}
	if b.OpeningHours == nil {
		b.OpeningHours = map[string]string{}
	}
	if b.Timezone == "" {
		b.Timezone = "Asia/Dhaka"
		if cfg, err := s.settings(ctx, tenantID); err == nil && cfg.PricingTimezone != "" {
			b.Timezone = cfg.PricingTimezone
		}
	}
	if fes := validateBranch(b); len(fes) > 0 {
		return b, apperr.Invalid("invalid branch", fes...)
	}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := s.ensureDefaultBranch(ctx, tx, tenantID); err != nil { // the first branch of a workspace is MAIN
			return err
		}
		if b.IsDefault {
			if _, err := tx.Exec(ctx, `UPDATE stock.branches SET is_default = false, updated_at = $1 WHERE is_default`, now); err != nil {
				return err
			}
		}
		if err := s.st.insertBranch(ctx, tx, tenantID, b); err != nil {
			return err
		}
		var w Warehouse
		if in.WarehouseID != nil {
			var err error
			if w, err = s.adoptWarehouse(ctx, tx, *in.WarehouseID, b.ID); err != nil {
				return err
			}
		} else {
			var err error
			if w, err = s.createWarehouseTx(ctx, tx, tenantID, WarehouseInput{Code: b.Code, Name: b.Name, Address: b.Address, BranchID: &b.ID}); err != nil {
				return err
			}
		}
		b.DefaultWarehouseID = &w.ID
		if err := s.st.updateBranch(ctx, tx, b); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvtBranchCreated, b.ID.String(), branchEvent(b)); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.branch.created", "stock.branch", b.ID.String(), nil, b)
	})
	return b, err
}

// adoptWarehouse moves a live warehouse into branch; a warehouse that is its branch's default stays (422).
func (s *service) adoptWarehouse(ctx context.Context, tx pgx.Tx, warehouseID, branchID uuid.UUID) (Warehouse, error) {
	w, err := s.st.getWarehouse(ctx, tx, warehouseID)
	if err != nil {
		return w, err
	}
	if w.ArchivedAt != nil {
		return w, apperr.Unprocessable("warehouse_archived", "warehouse "+w.Code+" is archived")
	}
	if w.BranchID != branchID {
		from, err := s.st.getBranch(ctx, tx, w.BranchID)
		if err != nil {
			return w, err
		}
		if from.DefaultWarehouseID != nil && *from.DefaultWarehouseID == w.ID {
			return w, apperr.Unprocessable("branch_default_warehouse",
				"warehouse "+w.Code+" is the default warehouse of branch "+from.Code+"; give that branch another default first")
		}
		if err := s.st.setWarehouseBranch(ctx, tx, w.ID, branchID, s.now()); err != nil {
			return w, err
		}
		w.BranchID = branchID
	}
	return w, nil
}

func (s *service) UpdateBranch(ctx context.Context, tenantID, id uuid.UUID, p BranchPatch) (Branch, error) {
	var out Branch
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		before, err := s.st.getBranch(ctx, tx, id)
		if err != nil {
			return err
		}
		scope := httpx.BranchScopeFrom(ctx)
		if err := scope.Check(before.ID); err != nil { // B2
			return err
		}
		// which branch is the default, and which branches exist, is the workspace's to decide: a branch manager who
		// made their own branch the default would redirect every un-branched order and receipt to it
		if p.IsDefault != nil {
			if err := scope.RequireUnscoped("moving the default branch"); err != nil {
				return err
			}
		}
		if p.Archived != nil {
			if err := scope.RequireUnscoped("archiving or restoring a branch"); err != nil {
				return err
			}
		}
		b := before
		if p.Name != nil {
			b.Name = strings.TrimSpace(*p.Name)
		}
		if p.Address != nil {
			b.Address = *p.Address
		}
		if p.TradeLicence != nil {
			b.TradeLicence = strings.TrimSpace(*p.TradeLicence)
		}
		if p.BIN != nil {
			b.BIN = strings.TrimSpace(*p.BIN)
		}
		if p.Phone != nil {
			b.Phone = strings.TrimSpace(*p.Phone)
		}
		if p.OpeningHours != nil {
			b.OpeningHours = *p.OpeningHours
			if b.OpeningHours == nil {
				b.OpeningHours = map[string]string{}
			}
		}
		if p.Timezone != nil {
			b.Timezone = strings.TrimSpace(*p.Timezone)
		}
		if fes := validateBranch(b); len(fes) > 0 {
			return apperr.Invalid("invalid branch", fes...)
		}
		now := s.now()
		if p.IsDefault != nil {
			if !*p.IsDefault && before.IsDefault {
				return apperr.Unprocessable("default_required", "make another branch the default instead")
			}
			if *p.IsDefault && b.ArchivedAt != nil && (p.Archived == nil || *p.Archived) {
				return apperr.Unprocessable("branch_archived", "restore the branch before making it the default")
			}
			b.IsDefault = *p.IsDefault
		}
		if p.DefaultWarehouseID != nil {
			w, err := s.st.getWarehouse(ctx, tx, *p.DefaultWarehouseID)
			if err != nil {
				return err
			}
			if w.ArchivedAt != nil {
				return apperr.Unprocessable("warehouse_archived", "warehouse "+w.Code+" is archived")
			}
			if w.BranchID != b.ID {
				return apperr.Unprocessable("branch_mismatch", "warehouse "+w.Code+" belongs to another branch")
			}
			b.DefaultWarehouseID = &w.ID
		}
		if p.Archived != nil {
			if *p.Archived && b.ArchivedAt == nil {
				if b.IsDefault {
					return apperr.Unprocessable("default_branch", "the default branch cannot be archived")
				}
				has, err := s.st.branchHasStock(ctx, tx, id)
				if err != nil {
					return err
				}
				if has {
					return apperr.Unprocessable("branch_has_stock", "move the stock out of the branch's warehouses before archiving it")
				}
				b.ArchivedAt = &now
			} else if !*p.Archived {
				b.ArchivedAt = nil
			}
		}
		b.UpdatedAt = now
		if err := s.st.updateBranch(ctx, tx, b); err != nil {
			return err
		}
		out = b
		if err := s.publish(ctx, tx, tenantID, EvtBranchUpdated, b.ID.String(), branchEvent(b)); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.branch.updated", "stock.branch", id.String(), before, b)
	})
	return out, err
}

// branchesPort implements contracts.Branches.
type branchesPort struct{ s *service }

var _ contracts.Branches = branchesPort{}

func (p branchesPort) ListBranches(ctx context.Context, tenantID uuid.UUID) ([]contracts.Branch, error) {
	bs, err := p.s.ListBranches(ctx, tenantID, false)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.Branch, len(bs))
	for i, b := range bs {
		out[i] = b.toContract()
	}
	return out, nil
}

func (p branchesPort) GetBranch(ctx context.Context, tenantID, branchID uuid.UUID) (contracts.Branch, error) {
	b, err := p.s.GetBranch(ctx, tenantID, branchID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return contracts.Branch{}, contracts.ErrBranchNotFound.Wrap(err)
		}
		return contracts.Branch{}, err
	}
	return b.toContract(), nil
}

func (p branchesPort) DefaultBranch(ctx context.Context, tenantID uuid.UUID) (contracts.Branch, error) {
	b, err := p.s.DefaultBranch(ctx, tenantID)
	if err != nil {
		return contracts.Branch{}, err
	}
	return b.toContract(), nil
}
