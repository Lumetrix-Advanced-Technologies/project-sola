package connect

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ProductListing is where a product (or variant) is listed on a live connection: the MCP tool list_product_listings answers
// it. Before 2026-12-05 this was contracts.ChannelListing of the cross-module port contracts.Connect, which no other
// module ever called and was removed (contracts/connect.go says why); the JSON shape is unchanged.
type ProductListing struct {
	LinkID            uuid.UUID `json:"link_id"`
	ConnectionID      uuid.UUID `json:"connection_id"`
	Platform          string    `json:"platform"`
	ExternalListingID string    `json:"external_listing_id"`
	ExternalVariantID string    `json:"external_variant_id"`
	Paused            bool      `json:"paused"`
	LastPushedQty     *qty.Qty  `json:"last_pushed_qty,omitempty"`
	// ChannelHeld: the channel holds this listing's stock (FBA); owletly does not push to it.
	ChannelHeld bool `json:"channel_held,omitempty"`
	// Disapproved: the channel does not show the listing (an issue of severity disapproved).
	Disapproved bool `json:"disapproved,omitempty"`
}

// listingsForProduct returns the linked listings of a product on connections that are not disconnected.
func (s *service) listingsForProduct(ctx context.Context, tid, productID uuid.UUID) ([]ProductListing, error) {
	out := []ProductListing{}
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT l.id, l.connection_id, c.platform, l.external_listing_id, l.external_variant_id, l.paused, l.last_pushed_qty,
			l.channel_held, l.issues @> '[{"severity":"disapproved"}]'
			FROM connect.listing_links l JOIN connect.connections c ON c.id = l.connection_id
			WHERE l.product_id = $1 AND l.status = 'linked' AND c.status <> 'disconnected' ORDER BY c.platform, l.external_variant_id`, productID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var l ProductListing
			if err := rows.Scan(&l.LinkID, &l.ConnectionID, &l.Platform, &l.ExternalListingID, &l.ExternalVariantID, &l.Paused, &l.LastPushedQty,
				&l.ChannelHeld, &l.Disapproved); err != nil {
				return err
			}
			out = append(out, l)
		}
		return rows.Err()
	})
	return out, err
}
