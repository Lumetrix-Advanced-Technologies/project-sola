package shield_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// P2v (2026-12-07; D-746, NEW-13): only orders taken on Owletly's own surfaces (and, with the network notice, the
// merchant's own WooCommerce shop) reach the shared network. A Shopify-imported order never writes network_outcomes
// or network_orders; its outcome still counts in the merchant's own history. Rows contributed before the fix are
// withdrawn by the provenance pass (job shield.network_provenance / action shield.withdraw_platform_contributions).
func TestNetworkProvenance(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	owner, err := pgx.Connect(ctx, testkit.URL(h.env.DB))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	pepper := h.env.Deps.Config.PIIPepper
	tenant := h.env.Tenant
	contributor := shield.ContributorKey(pepper, tenant)
	netRows := func(table string, orderID uuid.UUID) int {
		t.Helper()
		var n int
		if err := owner.QueryRow(ctx, `SELECT count(*) FROM shield.`+table+` WHERE order_key = $1`, shield.OrderKey(pepper, orderID)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	platformOrder := func(phone, platform string) contracts.OrderSnapshot {
		o := h.newOrder(t, phone, 150000, 12000)
		o.Channel = contracts.ChannelMarketplace
		o.Source.Marketplace = &contracts.MarketplaceRef{ConnectionID: ids.New(), Platform: platform, ExternalOrderID: "X-" + o.Number}
		h.orders.put(o)
		return o
	}
	finish := func(o contracts.OrderSnapshot, st contracts.OrderStatus) {
		h.orders.setStatus(o.ID, st)
		at := h.env.Clock.Now()
		extra := map[string]any{"delivered_at": at}
		if st == contracts.StatusRefused {
			extra = map[string]any{"refused_at": at}
		}
		h.orderEvent(t, o, st, extra)
		h.settle(t)
	}

	// an order taken on Owletly's own surface (a closer conversation) is shared
	native := h.newOrder(t, "+8801711000101", 150000, 12000)
	finish(native, contracts.StatusDelivered)
	if netRows("network_outcomes", native.ID) != 1 {
		t.Fatal("an Owletly-native outcome did not reach the network")
	}

	// a Shopify-imported order: its outcome stays merchant-local (assessed too: its placement never reaches the network)
	shop := platformOrder("+8801711000102", "shopify")
	h.orderEvent(t, shop, contracts.StatusPendingVerification, nil)
	h.settle(t)
	if h.queryInt(t, tenant, `SELECT count(*) FROM shield.assessments WHERE order_id = $1`, shop.ID) == 0 {
		t.Fatal("the Shopify COD order was not assessed")
	}
	finish(shop, contracts.StatusRefused)
	if n := netRows("network_outcomes", shop.ID) + netRows("network_orders", shop.ID); n != 0 {
		t.Fatalf("a Shopify-imported order wrote %d network rows", n)
	}
	if h.queryInt(t, tenant, `SELECT count(*) FROM shield.local_outcomes WHERE order_id = $1`, shop.ID) != 1 {
		t.Fatal("the Shopify order's outcome is missing from the merchant's own history")
	}
	if h.queryInt(t, tenant, `SELECT count(*) FROM shield.order_origins WHERE order_id = $1 AND origin = 'shopify' AND NOT network`, shop.ID) != 1 {
		t.Fatal("the Shopify order's provenance was not recorded")
	}
	for _, p := range []string{"daraz", "amazon", "meta_catalog", "whop", "google_merchant"} {
		o := platformOrder("+8801711000103", p)
		finish(o, contracts.StatusRefused)
		if netRows("network_outcomes", o.ID) != 0 {
			t.Fatalf("a %s order reached the network", p)
		}
	}

	// the merchant's own WooCommerce shop: shared only once the merchant shows the network notice there, and only the
	// orders whose checkout recorded it (the snippet's order meta, D-1686)
	woo := platformOrder("+8801711000104", "woocommerce")
	woo.Source.Marketplace.NoticeVersion = contracts.ShopperNoticeVersion
	h.orders.put(woo)
	finish(woo, contracts.StatusDelivered)
	if netRows("network_outcomes", woo.ID) != 0 {
		t.Fatal("a WooCommerce order was shared without the network notice")
	}
	h.setSettings(t, tenant, map[string]any{"network_share_woocommerce": true})
	woo2 := platformOrder("+8801711000105", "woocommerce")
	woo2.Source.Marketplace.NoticeVersion = contracts.ShopperNoticeVersion
	h.orders.put(woo2)
	finish(woo2, contracts.StatusDelivered)
	if netRows("network_outcomes", woo2.ID) != 1 {
		t.Fatal("a WooCommerce order with the notice was not shared")
	}

	// backfill contributes native orders only
	bf, err := findShield(t, h).RunAction(ctx, actionCall(shield.ActBackfill, &tenant, map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	if netRows("network_outcomes", shop.ID) != 0 || bf.(map[string]any)["kept_local"].(int) < 6 {
		t.Fatalf("backfill shared a platform order: %v", bf)
	}

	// rows contributed before the fix: a Daraz outcome and an Amazon placement, plus a native legacy outcome
	legacyDaraz := platformOrder("+8801711000106", "daraz")
	legacyAmazon := platformOrder("+8801711000107", "amazon")
	legacyNative := h.newOrder(t, "+8801711000108", 150000, 12000)
	gone := ids.New() // an order sales no longer has: withdrawn (fail closed)
	ph := contracts.PhoneHMAC(pepper, "+8801711000106")
	for _, id := range []uuid.UUID{legacyDaraz.ID, legacyNative.ID, gone} {
		if _, err := owner.Exec(ctx, `INSERT INTO shield.local_outcomes (id, tenant_id, order_id, phone_hmac, outcome, occurred_at, source, created_at)
			VALUES ($1,$2,$3,$4,'refused',now(),'event',now())`, ids.New(), tenant, id, ph); err != nil {
			t.Fatal(err)
		}
		if _, err := owner.Exec(ctx, `INSERT INTO shield.network_outcomes (id, phone_hmac, pepper_version, contributor_hmac, order_key, outcome, occurred_at)
			VALUES ($1,$2,1,$3,$4,'refused',now())`, ids.New(), ph, contributor, shield.OrderKey(pepper, id)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := owner.Exec(ctx, `INSERT INTO shield.assessments (id, tenant_id, order_id, phone_hmac, trigger, model_version, score, decision,
		decision_basis, probability, confidence, amount_minor, placed_at, created_at)
		VALUES ($1,$2,$3,$4,'order','srs-2',10,'auto_approve','score',0.1,0.5,1000,now(),now())`, ids.New(), tenant, legacyAmazon.ID, ph); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Exec(ctx, `INSERT INTO shield.network_orders (id, phone_hmac, pepper_version, contributor_hmac, order_key, placed_at)
		VALUES ($1,$2,1,$3,$4,now())`, ids.New(), ph, contributor, shield.OrderKey(pepper, legacyAmazon.ID)); err != nil {
		t.Fatal(err)
	}
	dry, err := findShield(t, h).RunAction(ctx, actionCall(shield.ActWithdrawPlatform, nil, map[string]any{"dry_run": true}))
	if err != nil || dry.(shield.ProvenanceResult).Pending != 4 {
		t.Fatalf("dry run %+v %v", dry, err)
	}
	if netRows("network_outcomes", legacyDaraz.ID) != 1 {
		t.Fatal("a dry run withdrew rows")
	}
	if n := h.env.RunJobs(t, shield.JobNetworkProvenance); n == 0 {
		// the hourly schedule may not be due in the test clock: run the action instead
		if _, err := findShield(t, h).RunAction(ctx, actionCall(shield.ActWithdrawPlatform, nil, map[string]any{})); err != nil {
			t.Fatal(err)
		}
	}
	res, err := findShield(t, h).RunAction(ctx, actionCall(shield.ActWithdrawPlatform, &tenant, map[string]any{}))
	if err != nil || res.(shield.ProvenanceResult).Pending != 0 {
		t.Fatalf("second pass %+v %v", res, err)
	}
	if netRows("network_outcomes", legacyDaraz.ID) != 0 || netRows("network_orders", legacyAmazon.ID) != 0 || netRows("network_outcomes", gone) != 0 {
		t.Fatal("platform orders contributed before the fix were not withdrawn")
	}
	if netRows("network_outcomes", legacyNative.ID) != 1 || netRows("network_outcomes", native.ID) != 1 {
		t.Fatal("an Owletly-native contribution was withdrawn")
	}
	if h.queryInt(t, tenant, `SELECT count(*) FROM shield.order_origins WHERE order_id = $1 AND origin = 'unknown' AND withdrawn = 1`, gone) != 1 {
		t.Fatal("the vanished order was not recorded as unknown and withdrawn")
	}

	// isolation: another workspace sees none of these provenance rows
	other := testkit.NewTenant(t, h.env.DB)
	if n := h.queryInt(t, other, `SELECT count(*) FROM shield.order_origins`); n != 0 {
		t.Fatalf("another workspace sees %d provenance rows", n)
	}
}
