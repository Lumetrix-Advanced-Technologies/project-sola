// Owned by module books. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// WorkspaceTax is a workspace's country-locked tax position: the regime of its country (operator overrides
// applied) and the registration facts the merchant declared in books (company tax status, BIN/ABN).
// Added 2026-12-02 by books (tax per market).
type WorkspaceTax struct {
	TenantID uuid.UUID `json:"tenant_id"`
	// Country is the workspace country (platform.tenants.country). It alone selects Regime.
	Country string         `json:"country"`
	Regime  taxpack.Regime `json:"regime" ts:"TaxRegime"`
	// Configured is false for UNCONFIGURED regimes: no tax is computed and no tax code can be used.
	Configured bool `json:"configured"`
	// RegistrationStatus is the merchant-declared status of Regime ("" = undeclared), RegistrationID its
	// BIN / ABN / tax id ("" = not given).
	RegistrationStatus string `json:"registration_status" ts:"'' | 'below_enlistment' | 'enlisted_turnover_tax' | 'not_registered' | 'registered_gst' | 'registered_startup_exempt' | 'registered_vat'"`
	RegistrationID     string `json:"registration_id"`
	// ChargesTax: sales of this workspace carry tax (false when unconfigured or the status charges none).
	ChargesTax bool `json:"charges_tax"`
	// DefaultSalesCode / DefaultPurchaseCode are the codes for lines that name none ("" = untaxed), with their
	// rates in force today.
	DefaultSalesCode       string `json:"default_sales_code"`
	DefaultSalesRateBps    int    `json:"default_sales_rate_bps"`
	DefaultPurchaseCode    string `json:"default_purchase_code"`
	DefaultPurchaseRateBps int    `json:"default_purchase_rate_bps"`
	// PricesInclusive is the regime's consumer price display default (BD and AU: tax-inclusive).
	PricesInclusive bool `json:"prices_inclusive"`
	// DocumentTitle is the title of the workspace's sales documents ("Tax Invoice", "Tax invoice", "Invoice").
	DocumentTitle string `json:"document_title"`
	TaxInvoice    bool   `json:"tax_invoice"`
	// Warnings for the console banner and ops (unconfigured regime, undeclared status, …).
	Warnings []string `json:"warnings"`
}

// TaxRegimes is provided by books: the country-locked tax engine with the operator overrides
// (books global setting tax_rate_overrides). Pure computation lives in internal/platform/taxpack; callers get
// the regime here and compute with taxpack (Regime.Compute / Regime.CheckCode). Added 2026-12-02 by books.
//
// When the port is not registered (books not loaded), callers fall back to taxpack.Builtin() (no overrides).
type TaxRegimes interface {
	// Workspace returns the tenant's tax position (regime of its country + declared registration).
	Workspace(ctx context.Context, tenantID uuid.UUID) (WorkspaceTax, error)
	// Registry returns the effective registry (built-in regimes + operator overrides) for platform callers such
	// as billing, which tax by the issuing entity's country rather than a tenant's. tenantID may be uuid.Nil.
	Registry(ctx context.Context, tenantID uuid.UUID) (*taxpack.Registry, error)
}
