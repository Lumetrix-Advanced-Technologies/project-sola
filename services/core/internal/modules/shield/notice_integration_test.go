package shield_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// D-1686 (beta plan D1): an order reaches the Owletly network only when its shopper was shown the fraud-check notice in
// the version recorded as current. An order without a notice version never writes network rows (placement or outcome);
// it still counts in the merchant's own history.
func TestOrderWithoutTheNoticeNeverReachesTheNetwork(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	owner, err := pgx.Connect(ctx, testkit.URL(h.env.DB))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	pepper := h.env.Deps.Config.PIIPepper
	netRows := func(orderID uuid.UUID) int {
		t.Helper()
		var n int
		if err := owner.QueryRow(ctx, `SELECT (SELECT count(*) FROM shield.network_outcomes WHERE order_key = $1) +
			(SELECT count(*) FROM shield.network_orders WHERE order_key = $1)`, shield.OrderKey(pepper, orderID)).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	deliver := func(o contracts.OrderSnapshot) {
		t.Helper()
		h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
		h.settle(t)
		h.orders.setStatus(o.ID, contracts.StatusDelivered)
		h.orderEvent(t, o, contracts.StatusDelivered, map[string]any{"delivered_at": h.env.Clock.Now()})
		h.settle(t)
	}
	origin := func(orderID uuid.UUID) (notice string, network bool) {
		t.Helper()
		if err := h.env.DB.InTenantReadTx(ctx, h.env.Tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT notice_version, network FROM shield.order_origins WHERE order_id = $1`, orderID).Scan(&notice, &network)
		}); err != nil {
			t.Fatal(err)
		}
		return notice, network
	}

	// taken on a checkout page that showed the current notice: placement and outcome are shared
	shown := h.newOrder(t, "+8801711000501", 150000, 12000)
	deliver(shown)
	if n := netRows(shown.ID); n != 2 {
		t.Fatalf("an order under the current notice wrote %d network rows, want 2 (placement and outcome)", n)
	}
	if v, ok := origin(shown.ID); v != contracts.ShopperNoticeVersion || !ok {
		t.Fatalf("provenance %q %v", v, ok)
	}

	// no notice (entered by staff, a chat order, a draft confirmed before the notice): merchant-local only
	none := h.newOrder(t, "+8801711000502", 150000, 12000)
	h.notices.set(none.ID, "")
	deliver(none)
	if n := netRows(none.ID); n != 0 {
		t.Fatalf("an order without a notice version wrote %d network rows", n)
	}
	if h.queryInt(t, h.env.Tenant, `SELECT count(*) FROM shield.local_outcomes WHERE order_id = $1`, none.ID) != 1 {
		t.Fatal("the order without a notice is missing from the merchant's own history")
	}
	if v, ok := origin(none.ID); v != "" || ok {
		t.Fatalf("provenance without a notice: %q %v", v, ok)
	}

	// a version the pages never showed (checkout records none such; noticeOf reads it as none)
	old := h.newOrder(t, "+8801711000503", 150000, 12000)
	h.notices.set(old.ID, "2026-01-01")
	deliver(old)
	if n := netRows(old.ID); n != 0 {
		t.Fatalf("an order under an older notice wrote %d network rows", n)
	}

	// no version recorded at all: nothing is shared, whatever the page showed
	recordNotice(t, h.env, "")
	unrecorded := h.newOrder(t, "+8801711000504", 150000, 12000)
	deliver(unrecorded)
	if n := netRows(unrecorded.ID); n != 0 {
		t.Fatalf("with no notice recorded an order wrote %d network rows", n)
	}
	// the merchant's WooCommerce shop with the snippet: the snippet records the version it showed on each order
	// (contracts.MarketplaceRef.NoticeVersion, imported by connect); shared only with network_share_woocommerce on and
	// that version recorded as current
	wooOrder := func(phone, notice string) contracts.OrderSnapshot {
		t.Helper()
		o := h.newOrder(t, phone, 150000, 12000)
		o.Channel = contracts.ChannelMarketplace
		o.Source.Marketplace = &contracts.MarketplaceRef{ConnectionID: ids.New(), Platform: "woocommerce", ExternalOrderID: "W-" + o.Number,
			NoticeVersion: notice}
		h.orders.put(o)
		return o
	}
	h.setSettings(t, h.env.Tenant, map[string]any{"network_share_woocommerce": true})
	woo := wooOrder("+8801711000505", contracts.ShopperNoticeVersion)
	deliver(woo)
	if n := netRows(woo.ID); n != 0 {
		t.Fatalf("a WooCommerce order with no notice recorded wrote %d network rows", n)
	}
	recordNotice(t, h.env, contracts.ShopperNoticeVersion)
	woo2 := wooOrder("+8801711000506", contracts.ShopperNoticeVersion)
	deliver(woo2)
	if n := netRows(woo2.ID); n != 2 {
		t.Fatalf("a WooCommerce order with the snippet and the notice recorded wrote %d network rows, want 2", n)
	}
	// the merchant's switch alone is not evidence: an order without the snippet's record (an older snippet, none), or
	// with a version the pages never showed, stays merchant-local. The meta is the merchant's shop's text: a value
	// that is not version-shaped (order_origins.notice_version's CHECK) is no record either, and the order is still
	// assessed and learned from locally (no failed transaction, no dead letter)
	for i, notice := range []string{"", "2026-01-01", "V2", "2026-12-07 edited", "v_1", "-1", contracts.ShopperNoticeVersion + "x"} {
		o := wooOrder("+880171100052"+string(rune('0'+i)), notice)
		deliver(o)
		if n := netRows(o.ID); n != 0 {
			t.Fatalf("a WooCommerce order recording notice %q wrote %d network rows", notice, n)
		}
		if v, ok := origin(o.ID); v != "" || ok {
			t.Fatalf("a WooCommerce order recording notice %q: provenance %q %v", notice, v, ok)
		}
		if h.queryInt(t, h.env.Tenant, `SELECT count(*) FROM shield.local_outcomes WHERE order_id = $1`, o.ID) != 1 {
			t.Fatalf("a WooCommerce order recording notice %q is missing from the merchant's own history", notice)
		}
	}
	// with the switch off, nothing from the shop is shared whatever its orders record
	h.setSettings(t, h.env.Tenant, map[string]any{"network_share_woocommerce": false})
	woo3 := wooOrder("+8801711000507", contracts.ShopperNoticeVersion)
	deliver(woo3)
	if n := netRows(woo3.ID); n != 0 {
		t.Fatalf("a WooCommerce order with network_share_woocommerce off wrote %d network rows", n)
	}

	// the backfill applies the same rule: the order without a notice stays local
	if _, err := findShield(t, h).RunAction(ctx, actionCall(shield.ActBackfill, &h.env.Tenant, map[string]any{})); err != nil {
		t.Fatal(err)
	}
	if netRows(none.ID)+netRows(old.ID)+netRows(unrecorded.ID) != 0 {
		t.Fatal("the backfill shared an order taken without the current notice")
	}

	// a blacklist report citing an order without the notice stays merchant-local
	testkit.Status(t, h.do(t, "POST", "/v1/shield/blacklist", map[string]any{"order_id": none.ID, "reason_code": "refused_delivery"}), 201)
	var shared, local int
	if err := owner.QueryRow(ctx, `SELECT count(*) FILTER (WHERE shared), count(*) FILTER (WHERE NOT shared) FROM shield.network_blacklist
		WHERE order_key = $1`, shield.OrderKey(pepper, none.ID)).Scan(&shared, &local); err != nil {
		t.Fatal(err)
	}
	if shared != 0 || local != 1 {
		t.Fatalf("a report citing an order without the notice: %d shared, %d merchant-local rows", shared, local)
	}
}

// The setting is the platform's: a workspace cannot record a notice version for itself, nor simulate one.
func TestNetworkNoticeVersionIsGlobalOnly(t *testing.T) {
	h := newHarness(t)
	rec := h.do(t, "PUT", "/v1/shield/settings", map[string]any{"network_notice_version": contracts.ShopperNoticeVersion})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "global_only") {
		t.Fatalf("a workspace recorded the notice version: %d %s", rec.Code, rec.Body)
	}
	rec = h.do(t, "POST", "/v1/shield/simulate", map[string]any{"phone": "+8801711000510", "amount_minor": 150000,
		"settings": map[string]any{"network_notice_version": "x"}})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "not_allowed") {
		t.Fatalf("simulate took a notice version: %d %s", rec.Code, rec.Body)
	}
	// other what-ifs still work with the platform-wide key in the effective settings
	rec = h.do(t, "POST", "/v1/shield/simulate", map[string]any{"phone": "+8801711000510", "amount_minor": 150000,
		"settings": map[string]any{"low_threshold": 20}})
	testkit.Status(t, rec, 200)
}

// The graduation rule (D-1686): shield.network_sharing stays on only once the notice version the pages show is
// recorded. The live gate reports it without blocking: graduation switches the flag off itself (StartLiveEpoch).
func TestNetworkNoticeLiveGate(t *testing.T) {
	h := newHarness(t)
	gate := func() module.LiveGate {
		t.Helper()
		gs := findShield(t, h).(module.LiveGater).LiveGates(h.ctx)
		for _, g := range gs {
			if g.Key == shield.GateNetworkNotice {
				if g.Blocking {
					t.Fatal("the notice gate blocks graduation, which switches the flag off itself")
				}
				return g
			}
		}
		t.Fatalf("no %s gate in %+v", shield.GateNetworkNotice, gs)
		return module.LiveGate{}
	}
	if g := gate(); !g.OK {
		t.Fatalf("recorded: %+v", g)
	}
	recordNotice(t, h.env, "")
	if g := gate(); g.OK || !strings.Contains(g.Detail, "on by default") || !strings.Contains(g.Detail, contracts.ShopperNoticeVersion) ||
		!strings.Contains(g.Detail, "graduation switches the flag off") {
		t.Fatalf("on by default without a notice: %+v", g)
	}
	if err := h.env.Deps.Flags.Set(h.ctx, nil, shield.FlagNetworkSharing, false, "test"); err != nil {
		t.Fatal(err)
	}
	if g := gate(); !g.OK {
		t.Fatalf("flag off globally: %+v", g)
	}
	h.setFlag(t, h.env.Tenant, shield.FlagNetworkSharing, true)
	if g := gate(); g.OK || !strings.Contains(g.Detail, "1 workspace") {
		t.Fatalf("a workspace still on: %+v", g)
	}
	recordNotice(t, h.env, "2026-01-01")
	if g := gate(); g.OK || !strings.Contains(g.Detail, "not the one the shopper pages show") {
		t.Fatalf("an outdated version recorded: %+v", g)
	}
}

// "Otherwise the flag flips to false at graduation" (beta plan D1): as the database becomes live, shield.network_sharing
// is switched off globally and for every workspace unless the version the pages show is recorded; with it recorded
// nothing changes. Graduation's own paths (the first live migrate, the in-place purge) are covered in cmd/owletly and
// platform/alpha.
func TestLiveEpochSwitchesNetworkSharingOffWithoutTheNotice(t *testing.T) {
	h := newHarness(t)
	starter, ok := findShield(t, h).(module.LiveEpochStarter)
	if !ok {
		t.Fatal("shield is not a module.LiveEpochStarter")
	}
	start := func() map[string]int64 {
		t.Helper()
		var out map[string]int64
		if err := h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
			var err error
			out, err = starter.StartLiveEpoch(h.ctx, tx)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		h.env.Deps.Flags.Invalidate()
		return out
	}
	enabled := func(tenant *uuid.UUID) bool {
		t.Helper()
		id := uuid.Nil
		if tenant != nil {
			id = *tenant
		}
		return h.env.Deps.Flags.Enabled(h.ctx, id, shield.FlagNetworkSharing)
	}
	other := testkit.NewTenant(t, h.env.DB)
	h.setFlag(t, h.env.Tenant, shield.FlagNetworkSharing, true)

	// the version the pages show is recorded (the harness default): the flag stays as it is
	if got := start(); got["network_sharing_switched_off"] != 0 || !enabled(&h.env.Tenant) || !enabled(&other) {
		t.Fatalf("with the notice recorded: %v", got)
	}
	// nothing recorded: off globally (the manifest default no longer applies) and for the workspace that had it on
	recordNotice(t, h.env, "")
	got := start()
	if got["network_sharing_switched_off"] != 1 || got["network_sharing_workspaces_switched_off"] != 1 {
		t.Fatalf("without a notice: %v", got)
	}
	if enabled(nil) || enabled(&h.env.Tenant) || enabled(&other) {
		t.Fatal("shield.network_sharing is still on after the live epoch started without a recorded notice")
	}
	if g := findShield(t, h).(module.LiveGater).LiveGates(h.ctx)[0]; !g.OK {
		t.Fatalf("the gate after the flip: %+v", g)
	}
	// an outdated version counts as none; running again changes nothing more
	recordNotice(t, h.env, "2026-01-01")
	if got := start(); got["network_sharing_switched_off"] != 1 || got["network_sharing_workspaces_switched_off"] != 0 || enabled(nil) {
		t.Fatalf("with an outdated notice: %v", got)
	}
}

// GET /v1/shield/network-notice: the notice the pages show, whether it is current, and the WooCommerce snippet.
func TestNetworkNoticeView(t *testing.T) {
	h := newHarness(t)
	h.setSettings(t, h.env.Tenant, map[string]any{"merchant_name": "Dhaka Threads"})
	rec := h.do(t, "GET", "/v1/shield/network-notice", nil, "viewer")
	testkit.Status(t, rec, 200)
	v := testkit.JSON[shield.NetworkNotice](t, rec)
	if v.ShownVersion != contracts.ShopperNoticeVersion || v.RecordedVersion != v.ShownVersion || !v.Current || !v.Sharing {
		t.Fatalf("view %+v", v)
	}
	if !strings.HasPrefix(v.Text["en"], "Dhaka Threads uses Owletly") || !strings.HasPrefix(v.Text["bn"], "Dhaka Threads অর্ডার") ||
		!strings.Contains(v.Text["bn"], "Dhaka Threads-কে") {
		t.Fatalf("texts %q", v.Text)
	}
	snip := v.WooCommerceSnippet
	for _, want := range []string{"<?php", `data-owletly-notice-version="` + contracts.ShopperNoticeVersion + `"`, "woocommerce_review_order_before_submit",
		"woocommerce_checkout_create_order", "woocommerce_store_api_checkout_update_order_from_request",
		"update_meta_data( '_owletly_network_notice_version', '" + contracts.ShopperNoticeVersion + "' )",
		"render_block_woocommerce/checkout", "get_bloginfo( 'name' )", "uses Owletly to manage its orders", "privacy@owletly.com", shield.NoticePrivacyURL} {
		if !strings.Contains(snip, want) {
			t.Errorf("snippet lacks %q", want)
		}
	}
	if strings.Contains(snip, "{shop}") {
		t.Error("snippet kept the {shop} placeholder")
	}
	recordNotice(t, h.env, "")
	v = testkit.JSON[shield.NetworkNotice](t, h.do(t, "GET", "/v1/shield/network-notice", nil))
	if v.Current || v.Sharing || v.RecordedVersion != "" {
		t.Fatalf("unrecorded view %+v", v)
	}
}

// shield's own advance page (sa1.… links, BUG-1136) is a shopper page too: it shows the notice, Bangla first.
func TestOwnAdvancePageShowsTheNotice(t *testing.T) {
	h := newHarness(t)
	h.setSettings(t, h.env.Tenant, map[string]any{"merchant_name": "Dhaka Threads"})
	_, token := h.advanceOrder(t, "+8801711000520", 150000, 12000)
	req := httptest.NewRequest("GET", "/public/v1/shield/advance/"+token, nil)
	req.Header.Set("Accept", "text/html")
	rec := httptest.NewRecorder()
	h.env.Handler.ServeHTTP(rec, req)
	testkit.Status(t, rec, 200)
	body := rec.Body.String()
	for _, want := range []string{`data-notice-version="` + contracts.ShopperNoticeVersion + `"`, "আপনার তথ্য কীভাবে ব্যবহার হয়",
		"How your information is used", "Dhaka Threads uses Owletly to manage its orders", `href="https://owletly.com/legal/privacy"`} {
		if !strings.Contains(body, want) {
			t.Errorf("advance page lacks %q", want)
		}
	}
}
