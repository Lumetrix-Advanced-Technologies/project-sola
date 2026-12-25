// Owned by module checkout. Consumers must not edit; request changes from the owner.

package contracts

import (
	"context"

	"github.com/google/uuid"
)

// The shopper fraud-check notice (D-1686, beta plan D1): the EN and BN text of the legal footer draft §3
// (kb/legal/drafts/shopper-page-footer.md, "How your information is used") that every shopper page shows — checkout,
// advance fee, order tracking, try and play (apps/checkout, lib/networkNotice.ts). The checkout page sends the version
// it showed with the order and checkout records it on the order's consent record (checkout.consents); shield shares an
// order with the Owletly network only when it was taken under the notice version recorded as current (shield setting
// network_notice_version, global only).

// ShopperNoticeVersion is the version of the notice the shopper pages show now. A new text is a new version: the pages
// and this constant change together (TestShopperNoticeMatchesThePages), and shield shares nothing taken under it until
// an operator records it as current.
const ShopperNoticeVersion = "2026-12-07"

// shopperNoticeVersions are every version the pages have shown (the current one last).
var shopperNoticeVersions = []string{ShopperNoticeVersion}

// KnownShopperNotice reports whether v is a version the shopper pages have shown: checkout records nothing else.
func KnownShopperNotice(v string) bool {
	for _, k := range shopperNoticeVersions {
		if v == k {
			return true
		}
	}
	return false
}

// ShopperNotices is the notice an order's shopper was shown when the order was taken (checkout; consumer shield).
// Added 2026-12-25 by checkout for shield (public beta, track D1).
type ShopperNotices interface {
	// NoticeVersion is the notice version the checkout page showed when the shopper submitted the order (the order's
	// checkout consent record); "" when the order was not taken on a checkout page that showed it (a draft confirmed
	// before the notice, an order entered by staff, an import).
	NoticeVersion(ctx context.Context, tenantID, orderID uuid.UUID) (string, error)
}
