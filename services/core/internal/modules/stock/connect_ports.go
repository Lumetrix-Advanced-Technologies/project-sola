package stock

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// Port methods added 2026-12-04 for owletly connect (ADR-0025 §2; additive): batch availability for the inventory
// push and product creation for channel catalog imports.

// AvailableMany implements contracts.Inventory: Available for several products in one read snapshot (templates sum
// their variants, as Available does). Unknown products are left out of the map.
func (i inventoryPort) AvailableMany(ctx context.Context, tenantID uuid.UUID, productIDs []uuid.UUID, warehouseID *uuid.UUID) (map[uuid.UUID]qty.Qty, error) {
	out := make(map[uuid.UUID]qty.Qty, len(productIDs))
	if len(productIDs) == 0 {
		return out, nil
	}
	err := i.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		for _, id := range productIDs {
			if _, done := out[id]; done {
				continue
			}
			p, err := i.s.st.getProduct(ctx, tx, id)
			if apperr.IsNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			pids := []uuid.UUID{p.ID}
			if p.VariantCount > 0 {
				if pids, err = i.s.st.variantIDs(ctx, tx, p.ID); err != nil {
					return err
				}
			}
			q, err := i.s.st.availableSum(ctx, tx, pids, warehouseID)
			if err != nil {
				return err
			}
			out[id] = q
		}
		return nil
	})
	return out, err
}

// CreateProduct implements contracts.Catalog: a stockable, tracked product from a channel listing.
func (c catalogPort) CreateProduct(ctx context.Context, tenantID uuid.UUID, in contracts.NewProduct) (contracts.Product, error) {
	if err := c.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return contracts.Product{}, err
	}
	typ := contracts.ProductStockable
	price := in.BasePrice.Minor
	pin := ProductInput{SKU: strings.TrimSpace(in.SKU), Name: strings.TrimSpace(in.Name), Attributes: in.Attributes, Type: &typ,
		ListPriceMinor: &price, Images: in.Images}
	if d := strings.TrimSpace(in.Description); d != "" {
		pin.Description = &d
	}
	if b := strings.TrimSpace(in.Barcode); b != "" {
		pin.Barcode = &b
	}
	if cur := strings.ToUpper(strings.TrimSpace(in.BasePrice.Currency)); cur != "" {
		pin.Currency = &cur
	}
	d, err := c.s.CreateProduct(ctx, tenantID, pin)
	if err != nil {
		return contracts.Product{}, err
	}
	return d.Product.toContract(), nil
}
