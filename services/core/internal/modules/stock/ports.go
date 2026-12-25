package stock

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// toContract maps a product to the cross-module DTO.
func (p Product) toContract() contracts.Product {
	out := contracts.Product{ID: p.ID, SKU: p.SKU, Name: p.Name, Description: p.Description, Category: p.CategoryName,
		Unit: p.UOM, Images: p.Images, BasePrice: money.New(p.ListPriceMinor, p.Currency), TaxRateBP: int64(p.TaxRateBP),
		Tracked: p.Type != TypeService, Active: p.ArchivedAt == nil, Attributes: p.Attributes,
		OffSeasonBehavior: p.OffSeasonBehavior, NameBN: p.NameBN, Type: p.Type, CategoryID: p.CategoryID, ParentID: p.ParentID,
		VariantCount: p.VariantCount, Codes: p.Codes}
	if len(p.Codes) > 0 {
		out.Code = p.Codes[0]
	}
	if p.IsSeasonal {
		out.SeasonMonths = p.ActiveMonths
	}
	if p.Barcode != nil {
		out.Barcode = *p.Barcode
	}
	if p.OffSeasonPriceMinor != nil {
		m := money.New(*p.OffSeasonPriceMinor, p.Currency)
		out.OffSeasonPrice = &m
	}
	return out
}

// catalogPort implements contracts.Catalog.
type catalogPort struct{ s *service }

var _ contracts.Catalog = catalogPort{}

func (c catalogPort) GetProduct(ctx context.Context, tenantID, productID uuid.UUID) (contracts.Product, error) {
	p, err := c.s.GetProduct(ctx, tenantID, productID)
	if err != nil {
		return contracts.Product{}, err
	}
	return p.toContract(), nil
}

func (c catalogPort) GetProductBySKU(ctx context.Context, tenantID uuid.UUID, sku string) (contracts.Product, error) {
	var p Product
	err := c.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		p, err = c.s.st.productBySKU(ctx, tx, sku)
		return err
	})
	if err != nil {
		return contracts.Product{}, err
	}
	return p.toContract(), nil
}

func (c catalogPort) GetProductByCode(ctx context.Context, tenantID uuid.UUID, code string) (contracts.Product, error) {
	p, err := c.s.Lookup(ctx, tenantID, code)
	if err != nil {
		return contracts.Product{}, err
	}
	return p.toContract(), nil
}

func (c catalogPort) ListVariants(ctx context.Context, tenantID, productID uuid.UUID) ([]contracts.Product, error) {
	vs, err := c.s.ListVariants(ctx, tenantID, productID, false)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.Product, 0, len(vs))
	for _, v := range vs {
		out = append(out, v.toContract())
	}
	return out, nil
}

// SearchProducts runs the hybrid search; an empty query browses the sellable catalog (standalone products and
// variants, never templates that have variants) in SKU order, so consumers can list what can be ordered.
func (c catalogPort) SearchProducts(ctx context.Context, tenantID uuid.UUID, q string, limit int) ([]contracts.Product, error) {
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 200)
	if strings.TrimSpace(q) == "" {
		var ps []Product
		err := c.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
			var err error
			ps, err = c.s.st.sellableLeaves(ctx, tx, limit)
			return err
		})
		if err != nil {
			return nil, err
		}
		out := make([]contracts.Product, 0, len(ps))
		for _, p := range ps {
			out = append(out, p.toContract())
		}
		return out, nil
	}
	res, err := c.s.Search(ctx, tenantID, q, limit)
	if err != nil {
		return nil, err
	}
	out := make([]contracts.Product, 0, len(res.Data))
	for _, r := range res.Data {
		out = append(out, r.Product.toContract())
	}
	return out, nil
}

// UnitCost returns the product's moving-average unit cost (sales snapshots it on order lines for margins).
func (c catalogPort) UnitCost(ctx context.Context, tenantID, productID uuid.UUID) (money.Amount, error) {
	p, err := c.s.GetProduct(ctx, tenantID, productID)
	if err != nil {
		return money.Amount{}, err
	}
	return money.New(p.CostMinor, p.Currency), nil
}

func (c catalogPort) QuotePrice(ctx context.Context, tenantID, productID uuid.UUID, at time.Time) (contracts.Quote, error) {
	return c.s.QuotePrice(ctx, tenantID, productID, nil, at)
}

var _ contracts.BranchQuoter = catalogPort{}

// QuoteBranchPrice implements contracts.BranchQuoter (B7): QuotePrice at a branch.
func (c catalogPort) QuoteBranchPrice(ctx context.Context, tenantID, productID uuid.UUID, branchID *uuid.UUID, at time.Time) (contracts.Quote, error) {
	return c.s.QuotePrice(ctx, tenantID, productID, branchID, at)
}

// inventoryPort implements contracts.Inventory.
type inventoryPort struct{ s *service }

var _ contracts.Inventory = inventoryPort{}

func (i inventoryPort) Reserve(ctx context.Context, tenantID uuid.UUID, req contracts.ReserveRequest) (contracts.Reservation, error) {
	if err := i.s.d.RefuseIfKilled(ctx, tenantID); err != nil { // D-064: a killed module refuses mutating port calls
		return contracts.Reservation{}, err
	}
	r, err := i.s.Reserve(ctx, tenantID, req)
	if err != nil {
		return contracts.Reservation{}, err
	}
	return r.toContract(), nil
}

func (i inventoryPort) Release(ctx context.Context, tenantID uuid.UUID, ref string) error {
	if err := i.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return err
	}
	_, err := i.s.Release(ctx, tenantID, ref, "released")
	return err
}

var _ contracts.ReservationExpirer = inventoryPort{}

func (i inventoryPort) ExpireReservation(ctx context.Context, tenantID uuid.UUID, ref string) error {
	if err := i.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return err
	}
	_, err := i.s.ExpireReservation(ctx, tenantID, ref)
	return err
}

func (i inventoryPort) Commit(ctx context.Context, tenantID uuid.UUID, ref string) error {
	if err := i.s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return err
	}
	_, err := i.s.Commit(ctx, tenantID, ref)
	return err
}

func (i inventoryPort) Available(ctx context.Context, tenantID, productID uuid.UUID, warehouseID *uuid.UUID) (qty.Qty, error) {
	return i.s.Available(ctx, tenantID, productID, warehouseID)
}

func (i inventoryPort) GetReservation(ctx context.Context, tenantID uuid.UUID, ref string) (contracts.Reservation, error) {
	r, err := i.s.GetReservationByRef(ctx, tenantID, ref)
	if err != nil {
		return contracts.Reservation{}, err
	}
	return r.toContract(), nil
}
