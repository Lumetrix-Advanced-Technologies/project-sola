// Owned by module stock. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/qty"
)

// CatalogFeed is implemented by stock's Catalog (optional: callers type-assert the Catalog port, so Catalog fakes keep
// compiling). It feeds a till's offline catalogue (the POS app, pos.md §12 and track B4): every sellable product with
// its price now and what one warehouse has available, then only what changed. Added 2026-12-25 by stock (additive).
type CatalogFeed interface {
	// CatalogChanges returns one page of the products changed after req.Since (every sellable one when Since is nil),
	// in (updated_at, id) order after the cursor, each with its quote at req.At and its availability at
	// req.WarehouseID; on the first page of a delta (Since set, no cursor) also the products whose stock at the
	// warehouse moved since, and whether pricing changed (a price event written, begun or ended) so the caller should
	// fetch everything again.
	CatalogChanges(ctx context.Context, tenantID uuid.UUID, req CatalogChangesRequest) (CatalogChanges, error)
}

// CatalogChangesRequest is one page of CatalogFeed.CatalogChanges.
type CatalogChangesRequest struct {
	WarehouseID uuid.UUID  // availability at this warehouse
	Since       *time.Time // nil: every sellable product (a full sync); else the products whose row changed after it
	At          time.Time  // the price instant (zero = now)
	// BranchID prices the items for this branch (the register's; BranchQuoter, B7); nil = the workspace's prices.
	// Added 2026-12-25 by stock (additive).
	BranchID *uuid.UUID
	// AfterUpdatedAt / AfterID continue a page (the last item's UpdatedAt and ID); zero = from the start.
	AfterUpdatedAt time.Time
	AfterID        uuid.UUID
	Limit          int // 1..500 (default 200)
}

// CatalogItem is a product as a till sells it.
type CatalogItem struct {
	Product   Product   `json:"product"`
	UpdatedAt time.Time `json:"updated_at"` // the product row's (the cursor)
	// Sellable: an active product a till can ring up (not a template that has variants, not archived). A delta carries
	// unsellable rows too, so the till drops them.
	Sellable  bool    `json:"sellable"`
	Quote     Quote   `json:"quote"`
	Available qty.Qty `json:"available"` // on hand − reserved at the warehouse (stock-tracked products; 0 otherwise)
}

// CatalogChanges is one page of the feed.
type CatalogChanges struct {
	Items []CatalogItem
	More  bool // another page follows (ask again after the last item)
	// Stock lists, on the first page of a delta, the products whose stock at the warehouse moved after Since with what
	// is available now (items of this page already carry theirs).
	Stock map[uuid.UUID]qty.Qty
	// PricingChanged: a price event was written, began or ended after Since, branch pricing was switched on or off
	// (or, with BranchID, one of the branch's prices was set or removed): prices may have moved for products whose row
	// did not change, so the caller should sync everything again.
	PricingChanged bool
}
