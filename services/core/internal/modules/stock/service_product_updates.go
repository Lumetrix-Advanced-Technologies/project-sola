package stock

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// updateProductTx applies patch to before (the product row locked by the caller): validation, the stock guard on
// type/tracking (over the variants too when the change propagates to them), events, variant propagation,
// embeddings and audit. Every update path (API, bulk import) goes through it. It returns the changed fields
// (empty = nothing was written).
func (s *service) updateProductTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, before Product, patch ProductPatch) ([]string, error) {
	id := before.ID
	after, changed, fes := applyPatch(before, patch)
	if len(fes) > 0 {
		return nil, invalidProduct(fes)
	}
	if len(changed) == 0 {
		return nil, nil
	}
	if anyOf(changed, priceFields) {
		if err := checkWorkspacePricing(ctx, "a product's workspace price"); err != nil {
			return nil, err
		}
	}
	if after.CategoryID != nil && !ptrEq(after.CategoryID, before.CategoryID) {
		if _, err := s.st.getCategory(ctx, tx, *after.CategoryID); err != nil {
			return nil, err
		}
	}
	propagate := before.ParentID == nil && before.VariantCount > 0 && deref(patch.ApplyToVariants, true)
	if after.Type != before.Type || after.Tracking != before.Tracking {
		// the stock of a template lives on its variants, and the change is copied to them below
		guarded := []uuid.UUID{id}
		if propagate {
			vids, err := s.st.variantIDs(ctx, tx, id)
			if err != nil {
				return nil, err
			}
			guarded = append(guarded, vids...)
		}
		for _, pid := range guarded {
			has, err := s.st.hasStockOrReservations(ctx, tx, pid)
			if err != nil {
				return nil, err
			}
			if has {
				return nil, apperr.Unprocessable("product_has_stock",
					"type and tracking cannot change while the product (or one of its variants) holds stock or reservations")
			}
		}
	}
	after.UpdatedAt = s.now()
	if err := s.st.updateProduct(ctx, tx, after, before.Version); err != nil {
		return nil, err
	}
	if err := s.publish(ctx, tx, tenantID, EvtProductUpdated, id.String(), productEvt(after, changed)); err != nil {
		return nil, err
	}
	if anyOf(changed, seasonFields) {
		if err := s.publishSeasonRuleChanged(ctx, tx, tenantID, after); err != nil {
			return nil, err
		}
	}
	if propagate {
		if err := s.propagateToVariants(ctx, tx, tenantID, before, after, changed); err != nil {
			return nil, err
		}
	}
	if anyOf(changed, embedFields) {
		target := id
		if after.ParentID != nil {
			target = *after.ParentID
		}
		if err := s.scheduleEmbed(ctx, tx, tenantID, target); err != nil {
			return nil, err
		}
	}
	if err := s.audit(ctx, tx, tenantID, "stock.product.updated", "stock.product", id.String(), auditProduct(before), auditProduct(after)); err != nil {
		return nil, err
	}
	return changed, nil
}

func auditProduct(p Product) map[string]any {
	return map[string]any{"sku": p.SKU, "name": p.Name, "list_price_minor": p.ListPriceMinor, "type": p.Type,
		"category_id": p.CategoryID, "is_seasonal": p.IsSeasonal, "active_months": p.ActiveMonths,
		"off_season_behavior": p.OffSeasonBehavior, "off_season_price_minor": p.OffSeasonPriceMinor, "codes": p.Codes,
		"archived_at": p.ArchivedAt, "version": p.Version}
}

// propagateToVariants copies template-level fields to variants: season, category, type, uom, tax,
// tracking and description always; the list price only to variants that still had the old price.
func (s *service) propagateToVariants(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, before, after Product, changed []string) error {
	shared := []string{"category_id", "type", "uom", "tax_rate_bp", "tracking", "list_price_minor", "description"}
	if !anyOf(changed, append(slices.Clone(seasonFields), shared...)) {
		return nil
	}
	variants, err := s.st.listVariants(ctx, tx, before.ID, false)
	if err != nil {
		return err
	}
	for _, v := range variants {
		nv := v
		nv.CategoryID, nv.Type, nv.UOM, nv.TaxRateBP, nv.Tracking = after.CategoryID, after.Type, after.UOM, after.TaxRateBP, after.Tracking
		nv.IsSeasonal, nv.ActiveMonths = after.IsSeasonal, slices.Clone(after.ActiveMonths)
		nv.OffSeasonPriceMinor, nv.OffSeasonBehavior = after.OffSeasonPriceMinor, after.OffSeasonBehavior
		if v.Description == before.Description {
			nv.Description = after.Description
		}
		if v.ListPriceMinor == before.ListPriceMinor {
			nv.ListPriceMinor = after.ListPriceMinor
		}
		vchanged := changedFields(v, nv)
		if len(vchanged) == 0 {
			continue
		}
		nv.UpdatedAt = after.UpdatedAt
		if err := s.st.updateProduct(ctx, tx, nv, 0); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tenantID, EvtProductUpdated, nv.ID.String(), productEvt(nv, vchanged)); err != nil {
			return err
		}
		if anyOf(vchanged, seasonFields) { // quote caches are keyed by the variant actually sold
			if err := s.publishSeasonRuleChanged(ctx, tx, tenantID, nv); err != nil {
				return err
			}
		}
	}
	return nil
}

// priceRuleEvent is the payload of stock.price_rule.changed (event-catalog §3.4).
type priceRuleEvent struct {
	ProductID     *uuid.UUID `json:"product_id"`
	RuleID        uuid.UUID  `json:"rule_id"`
	Kind          string     `json:"kind"` // season | event
	EffectiveFrom *time.Time `json:"effective_from,omitempty"`
	EffectiveTo   *time.Time `json:"effective_to,omitempty"`
	Change        string     `json:"change"` // created | updated | deleted
	Scope         string     `json:"scope,omitempty"`
	CategoryID    *uuid.UUID `json:"category_id,omitempty"`
	Code          string     `json:"code,omitempty"`
	ActiveMonths  []int      `json:"active_months,omitempty"`
	// BranchIDs: the branches a branch-limited event or a branch price applies at (B7; kind "branch_price" is a
	// product's price at one branch).
	BranchIDs []uuid.UUID `json:"branch_ids,omitempty"`
}

func (s *service) publishSeasonRuleChanged(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, p Product) error {
	pid := p.ID
	return s.publish(ctx, tx, tenantID, EvtPriceRuleChanged, p.ID.String(), priceRuleEvent{ProductID: &pid, RuleID: p.ID,
		Kind: "season", Change: "updated", Scope: ScopeProduct, ActiveMonths: p.ActiveMonths})
}

// SetCodes replaces a product's live/chat codes.
func (s *service) SetCodes(ctx context.Context, tenantID, id uuid.UUID, codes []string) (ProductDetail, error) {
	if codes == nil {
		codes = []string{}
	}
	return s.UpdateProduct(ctx, tenantID, id, ProductPatch{Codes: &codes})
}

// ArchiveProduct archives (or restores) a product and its variants.
func (s *service) ArchiveProduct(ctx context.Context, tenantID, id uuid.UUID, archive bool) (Product, error) {
	var out Product
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, err := s.st.getProductForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		targets := []Product{p}
		if p.ParentID == nil {
			vs, err := s.st.listVariants(ctx, tx, id, true)
			if err != nil {
				return err
			}
			for _, v := range vs {
				if (v.ArchivedAt == nil) == archive { // archive: live variants; restore: archived ones
					targets = append(targets, v)
				}
			}
		} else if !archive {
			parent, err := s.st.getProduct(ctx, tx, *p.ParentID)
			if err != nil {
				return err
			}
			if parent.ArchivedAt != nil {
				return apperr.Unprocessable("parent_archived", "restore the template product first")
			}
		}
		now := s.now()
		for _, t := range targets {
			if (t.ArchivedAt != nil) == archive {
				continue
			}
			nt := t
			nt.UpdatedAt = now
			if archive {
				nt.ArchivedAt = &now
			} else {
				nt.ArchivedAt = nil
			}
			if err := s.st.updateProduct(ctx, tx, nt, 0); err != nil {
				return err
			}
			typ := EvtProductArchived
			if !archive {
				typ = EvtProductUpdated
			}
			if err := s.publish(ctx, tx, tenantID, typ, nt.ID.String(), productEvt(nt, []string{"archived_at"})); err != nil {
				return err
			}
		}
		action := "stock.product.archived"
		if !archive {
			action = "stock.product.restored"
		}
		if err := s.audit(ctx, tx, tenantID, action, "stock.product", id.String(), nil, map[string]any{"sku": p.SKU}); err != nil {
			return err
		}
		out, err = s.st.getProduct(ctx, tx, id)
		return err
	})
	return out, err
}

// ImportRow is one row of a bulk import result.
type ImportRow struct {
	Index  int        `json:"index"`
	SKU    string     `json:"sku"`
	ID     *uuid.UUID `json:"id,omitempty"`
	Status string     `json:"status" ts:"'created' | 'error' | 'skipped' | 'updated'"` // created | updated | skipped | error
	Error  *string    `json:"error,omitempty"`
	Code   string     `json:"code,omitempty"`
}

// ImportResult is POST /products/import.
type ImportResult struct {
	Created int         `json:"created"`
	Updated int         `json:"updated"`
	Skipped int         `json:"skipped"`
	Failed  int         `json:"failed"`
	Rows    []ImportRow `json:"rows"`
}

// ImportInput is POST /products/import.
type ImportInput struct {
	Products       []ProductInput `json:"products" ts:"!"`
	UpdateExisting bool           `json:"update_existing"`
	DryRun         bool           `json:"dry_run"`
}

// ImportProducts creates (or with UpdateExisting updates) products by SKU. Each row runs in its own savepoint:
// bad rows are reported without aborting the batch. DryRun validates and rolls everything back.
func (s *service) ImportProducts(ctx context.Context, tenantID uuid.UUID, in ImportInput) (ImportResult, error) {
	res := ImportResult{Rows: []ImportRow{}}
	if len(in.Products) == 0 {
		return res, apperr.Invalid("invalid import", apperr.Field("products", "required", "at least one product"))
	}
	if len(in.Products) > maxImportRows {
		return res, apperr.Invalid("invalid import", apperr.Field("products", "too_many", fmt.Sprintf("at most %d rows per import", maxImportRows)))
	}
	errDryRun := fmt.Errorf("dry run")
	cur, err := s.workspaceCurrency(ctx, tenantID)
	if err != nil {
		return res, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		for i, row := range in.Products {
			r := ImportRow{Index: i, SKU: NormalizeSKU(row.SKU)}
			err := savepoint(ctx, tx, func(sp pgx.Tx) error {
				existing, err := s.st.productBySKU(ctx, sp, row.SKU)
				switch {
				case err == nil && !in.UpdateExisting:
					r.Status, r.ID = "skipped", &existing.ID
					return nil
				case err == nil:
					r.ID = &existing.ID
					return s.importUpdate(ctx, sp, tenantID, existing, row, &r)
				case !apperr.IsNotFound(err):
					return err
				}
				p, _, err := s.createProductTx(ctx, sp, tenantID, row, nil, cur, "")
				if err != nil {
					return err
				}
				r.Status, r.ID = "created", &p.ID
				return nil
			})
			if err != nil {
				e := apperr.From(err)
				msg := e.Message
				for _, fe := range e.Fields {
					msg += "; " + fe.Field + ": " + fe.Message
				}
				r.Status, r.Error, r.Code, r.ID = "error", &msg, e.Code, nil
			}
			switch r.Status {
			case "created":
				res.Created++
			case "updated":
				res.Updated++
			case "skipped":
				res.Skipped++
			default:
				res.Failed++
			}
			res.Rows = append(res.Rows, r)
		}
		if in.DryRun {
			return errDryRun
		}
		return s.audit(ctx, tx, tenantID, "stock.product.imported", "stock.product", "", nil,
			map[string]any{"created": res.Created, "updated": res.Updated, "skipped": res.Skipped, "failed": res.Failed})
	})
	if err == errDryRun {
		err = nil
	}
	return res, err
}

func (s *service) importUpdate(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, existing Product, row ProductInput, r *ImportRow) error {
	patch := ProductPatch{Name: strPtrIf(row.Name), NameBN: row.NameBN, Description: row.Description, Type: row.Type, UOM: row.UOM,
		ListPriceMinor: row.ListPriceMinor, TaxRateBP: row.TaxRateBP, Barcode: row.Barcode, Tracking: row.Tracking,
		IsSeasonal: row.IsSeasonal, OffSeasonPriceMinor: row.OffSeasonPriceMinor, OffSeasonBehavior: row.OffSeasonBehavior}
	if row.Attributes != nil {
		patch.Attributes = &row.Attributes
	}
	if row.Images != nil {
		patch.Images = &row.Images
	}
	if row.Codes != nil {
		patch.Codes = &row.Codes
	}
	if row.ActiveMonths != nil {
		patch.ActiveMonths = &row.ActiveMonths
	}
	cat, err := s.resolveCategory(ctx, tx, row.CategoryID, row.CategoryCode)
	if err != nil {
		return err
	}
	patch.CategoryID = cat
	// same path as PATCH /products/{id}: stock guard, variant propagation, season events, embeddings, audit
	locked, err := s.st.getProductForUpdate(ctx, tx, existing.ID)
	if err != nil {
		return err
	}
	changed, err := s.updateProductTx(ctx, tx, tenantID, locked, patch)
	if err != nil {
		return err
	}
	r.Status = "updated"
	if len(changed) == 0 {
		r.Status = "skipped"
	}
	return nil
}

func strPtrIf(s string) *string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return &s
}

// Lookup resolves a live/chat code, barcode or SKU.
func (s *service) Lookup(ctx context.Context, tenantID uuid.UUID, code string) (Product, error) {
	if strings.TrimSpace(code) == "" {
		return Product{}, apperr.Invalid("invalid lookup", apperr.Field("code", "required", "code is required"))
	}
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Product, error) {
		return s.st.productByCode(ctx, tx, code)
	})
}

// ByBarcode resolves a barcode exactly.
func (s *service) ByBarcode(ctx context.Context, tenantID uuid.UUID, barcode string) (Product, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Product, error) {
		return s.st.productByBarcode(ctx, tx, barcode)
	})
}
