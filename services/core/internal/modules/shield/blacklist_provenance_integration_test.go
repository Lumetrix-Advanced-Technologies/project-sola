package shield_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Review 2026-12-08 (D-746; privacy policy §5.4 "orders from marketplaces and other platforms are not shared"): a
// fake-order report that cites an order imported from Shopify, Daraz or another platform channel stays merchant-local
// — it still counts for the reporting merchant, but never reaches other merchants through the network blacklist. A
// report citing an order taken on Owletly's own surface is shared as before.
func TestBlacklistReportOnAPlatformOrderStaysLocal(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	owner, err := pgx.Connect(ctx, testkit.URL(h.env.DB))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	contributor := shield.ContributorKey(h.env.Deps.Config.PIIPepper, h.env.Tenant)
	shared := func(phone string) (rows int, sharedRows int) {
		t.Helper()
		ph := contracts.PhoneHMAC(h.env.Deps.Config.PIIPepper, phone)
		if err := owner.QueryRow(ctx, `SELECT count(*)::int, count(*) FILTER (WHERE shared)::int FROM shield.network_blacklist
			WHERE phone_hmac = $1 AND contributor_hmac = $2`, ph, contributor).Scan(&rows, &sharedRows); err != nil {
			t.Fatal(err)
		}
		return rows, sharedRows
	}
	refuse := func(o contracts.OrderSnapshot) {
		h.orders.setStatus(o.ID, contracts.StatusRefused)
		h.orderEvent(t, o, contracts.StatusRefused, map[string]any{"refused_at": h.env.Clock.Now()})
		h.settle(t)
	}

	// a refused Shopify-imported order, reported as fake: verified from the merchant's own outcome, kept local
	const shopPhone = "+8801711000901"
	shop := h.newOrder(t, shopPhone, 150000, 12000)
	shop.Channel = contracts.ChannelMarketplace
	shop.Source.Marketplace = &contracts.MarketplaceRef{ConnectionID: ids.New(), Platform: "shopify", ExternalOrderID: "X-" + shop.Number}
	h.orders.put(shop)
	refuse(shop)
	rec := h.do(t, "POST", "/v1/shield/blacklist", map[string]any{"order_id": shop.ID, "reason_code": "refused_delivery"})
	testkit.Status(t, rec, 201)
	if r := testkit.JSON[shield.BlacklistReport](t, rec); !r.Verified {
		t.Fatalf("the report should still count for the reporting merchant (verified from its own outcome): %+v", r)
	}
	if rows, sh := shared(shopPhone); rows != 1 || sh != 0 {
		t.Fatalf("a report citing a Shopify order reached the network: %d row(s), %d shared", rows, sh)
	}

	// a refused order taken on Owletly's own surface: shared with the network as before
	const nativePhone = "+8801711000902"
	native := h.newOrder(t, nativePhone, 150000, 12000)
	refuse(native)
	testkit.Status(t, h.do(t, "POST", "/v1/shield/blacklist", map[string]any{"order_id": native.ID, "reason_code": "refused_delivery"}), 201)
	if rows, sh := shared(nativePhone); rows != 1 || sh != 1 {
		t.Fatalf("a report citing an Owletly-native order was not shared: %d row(s), %d shared", rows, sh)
	}
}
