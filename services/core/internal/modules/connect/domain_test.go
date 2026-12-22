package connect

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

func TestManifestIsValid(t *testing.T) {
	m := New().Manifest()
	if err := module.ValidateManifest(m); err != nil {
		t.Fatal(err)
	}
	if m.Product != "owletly" || m.Name != "Owletly connect" || !strings.Contains(m.Tagline, "Apps & channels") {
		t.Fatalf("brand %+v", m)
	}
	flags := map[string]bool{}
	for _, f := range m.Flags {
		flags[f.Key] = f.Default
	}
	for _, p := range commerce.PlatformNames() {
		if on, ok := flags["connect."+p+".enabled"]; !ok || !on {
			t.Errorf("flag connect.%s.enabled missing or off by default (simulator)", p)
		}
	}
	keys := map[string]bool{}
	for _, a := range m.Actions {
		keys[a.Key] = true
	}
	for _, k := range []string{ActionResync, ActionReplayWebhook, ActionRebuildPush, ActionDisconnect, ActionKillConnection, ActionSetAppExtras, ActionRewrapSecrets} {
		if !keys[k] {
			t.Errorf("action %s missing", k)
		}
	}
	if len(m.Publishes) < 10 {
		t.Fatalf("publishes %v", m.Publishes)
	}
}

func TestPushQty(t *testing.T) {
	mx := qty.Int(5)
	cases := []struct {
		avail, buf qty.Qty
		max        *qty.Qty
		paused     bool
		want       int64
	}{
		{qty.Int(10), 0, nil, false, 10},
		{qty.Int(10), qty.Int(2), nil, false, 8},
		{qty.Int(10), qty.Int(2), &mx, false, 5},
		{qty.Int(1), qty.Int(2), nil, false, 0}, // never negative
		{qty.Int(-3), 0, nil, false, 0},         // oversold stock
		{qty.Int(10), 0, nil, true, 0},          // paused
		{qty.MustParse("7.5"), 0, nil, false, 7},
	}
	for _, c := range cases {
		if got := pushQty(c.avail, c.buf, c.max, c.paused); got != c.want {
			t.Errorf("pushQty(%s, %s, %v, %v) = %d, want %d", c.avail, c.buf, c.max, c.paused, got, c.want)
		}
	}
}

func TestSettingsPatch(t *testing.T) {
	daraz, _ := commerce.ProfileOf(commerce.PlatformDaraz)
	meta, _ := commerce.ProfileOf(commerce.PlatformMetaCatalog)
	cur := defaultConnSettings(daraz, 2)
	if cur.CatalogSource != CatalogOwletly || !cur.Sync.Orders || !cur.Sync.Payouts || cur.DefaultBuffer != 2 {
		t.Fatalf("defaults %+v", cur)
	}
	if m := defaultConnSettings(meta, 0); m.Sync.Orders || m.Sync.Payouts || !m.Sync.Inventory {
		t.Fatalf("meta defaults %+v", m)
	}
	src, buf, on := CatalogChannel, int64(3), false
	wh := uuid.New()
	out, err := SettingsPatch{CatalogSource: &src, DefaultBuffer: &buf, AutoPauseOnOversell: &on, WarehouseID: &wh,
		LocationMap: &map[string]uuid.UUID{" loc-1 ": wh}}.apply(cur, daraz)
	if err != nil || out.CatalogSource != CatalogChannel || out.DefaultBuffer != 3 || *out.AutoPauseOnOversell || *out.WarehouseID != wh || out.LocationMap["loc-1"] != wh {
		t.Fatalf("patched %+v %v", out, err)
	}
	if out2, _ := (SettingsPatch{ClearAutoPause: true, ClearWarehouse: true}).apply(out, daraz); out2.AutoPauseOnOversell != nil || out2.WarehouseID != nil {
		t.Fatal("clear")
	}
	bad := "nope"
	neg := int64(-1)
	for _, p := range []SettingsPatch{{CatalogSource: &bad}, {DefaultBuffer: &neg}, {Sync: &SyncToggles{Payouts: true}}} {
		prof := daraz
		if p.Sync != nil {
			prof = meta // meta has no payouts.read
		}
		if _, err := p.apply(cur, prof); apperr.From(err).Kind != apperr.KindInvalid {
			t.Errorf("%+v accepted: %v", p, err)
		}
	}
	// a channel that cannot share its catalog cannot lead it
	aliexpress, _ := commerce.ProfileOf(commerce.PlatformAliExpress)
	if _, err := (SettingsPatch{CatalogSource: &src}).apply(cur, aliexpress); err == nil {
		t.Fatal("catalog_source channel on a sourcing platform")
	}
}

func TestPayoutEntryBalances(t *testing.T) {
	cfg := Settings{}
	cfg.Accounts.Bank, cfg.Accounts.Fees, cfg.Accounts.Shipping, cfg.Accounts.Refunds, cfg.Accounts.Other, cfg.Accounts.Misc = "1110", "6330", "6110", "2320", "4910", "6900"
	c := Connection{ID: ids.New(), Platform: "daraz"}
	cases := []Payout{
		{ExternalPayoutID: "p1", Currency: "BDT", GrossMinor: 100000, FeesMinor: 10000, ShippingMinor: 6000, NetMinor: 84000},
		{ExternalPayoutID: "p2", Currency: "BDT", GrossMinor: 100000, FeesMinor: 10000, RefundsMinor: 50000, AdjustmentsMinor: -500, NetMinor: 39500},
		{ExternalPayoutID: "p3", Currency: "BDT", GrossMinor: 10000, FeesMinor: 15000, AdjustmentsMinor: 200, NetMinor: -4800}, // the platform debits
		{ExternalPayoutID: "p4", Currency: "USD", GrossMinor: 5000, NetMinor: 5000, AdjustmentsMinor: 0},
	}
	for _, p := range cases {
		in := payoutEntry(c, p, "1158.abc", cfg, 0, 1)
		if err := in.Validate(); err != nil {
			t.Errorf("%s: %v", p.ExternalPayoutID, err)
		}
		if in.SourceModule != "connect" || !strings.Contains(in.SourceRef, p.ExternalPayoutID) || in.Currency != p.Currency {
			t.Errorf("%s: source %+v", p.ExternalPayoutID, in)
		}
		credit := money.Zero(p.Currency)
		for _, l := range in.Lines {
			if l.AccountCode == "1158.abc" {
				credit = l.Credit
			}
			if l.AccountCode == "2320" {
				t.Errorf("%s: refunds debited 2320 (nothing ever credits it): %+v", p.ExternalPayoutID, l)
			}
		}
		// refunds were booked per order against clearing (refundChannelMoney): the payout clears gross − refunds
		// (2026-12-05 review: a Shopify refund reported in the same payout as its sale was booked twice)
		if credit.Minor != p.GrossMinor-p.RefundsMinor {
			t.Errorf("%s: clearing credited %d, want gross − refunds %d", p.ExternalPayoutID, credit.Minor, p.GrossMinor-p.RefundsMinor)
		}
	}
	// refunds larger than the sales (refunds taken back after earlier payouts): clearing is debited
	neg := payoutEntry(c, Payout{ExternalPayoutID: "p6", Currency: "BDT", GrossMinor: 0, RefundsMinor: 3000, NetMinor: -3000}, "1158.abc", cfg, 0, 1)
	if err := neg.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, l := range neg.Lines {
		if l.AccountCode == "1158.abc" && l.Debit.Minor != 3000 {
			t.Fatalf("refund-only payout %+v", neg.Lines)
		}
	}
	// order fees already booked per order are netted out of both the fees and the clearing credit; a re-posted
	// version gets its own source ref
	p := Payout{ExternalPayoutID: "p5", Currency: "BDT", GrossMinor: 100000, FeesMinor: 3000, NetMinor: 97000}
	in := payoutEntry(c, p, "1158.abc", cfg, 2900, 2)
	if err := in.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, l := range in.Lines {
		if (l.AccountCode == "1158.abc" && l.Credit.Minor != 97100) || (l.AccountCode == "6330" && l.Debit.Minor != 100) {
			t.Fatalf("netted %+v", in.Lines)
		}
	}
	if !strings.HasSuffix(in.SourceRef, ":p5:v2") || payoutEntry(c, p, "1158.abc", cfg, 0, 1).SourceRef != "payout:"+c.ID.String()+":p5" {
		t.Fatalf("versioned ref %s", in.SourceRef)
	}
	if fp := (Payout{Status: "paid", GrossMinor: 1, NetMinor: 1}).fingerprint(); fp != "paid:1:0:0:0:0:1" {
		t.Fatalf("fingerprint %s", fp)
	}
	_ = contracts.AccountAsset
}

func TestClearingCodesDoNotCollide(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 2000; i++ { // UUIDv7s minted in the same millisecond share their first digits
		code := clearingCode(ids.New())
		if seen[code] {
			t.Fatalf("collision %s", code)
		}
		seen[code] = true
		if len(code) > 20 || !strings.HasPrefix(code, "1158.") {
			t.Fatalf("code %s", code)
		}
	}
}

func TestReturnURLRefusesOtherOrigins(t *testing.T) {
	s := &service{}
	cfg := Settings{ConsoleURL: "https://app.owletly.com/apps"}
	if u, err := s.returnURL(cfg, ""); err != nil || u != "https://app.owletly.com/apps" {
		t.Fatalf("%s %v", u, err)
	}
	if u, err := s.returnURL(cfg, "/apps/channels?x=1"); err != nil || u != "https://app.owletly.com/apps/channels?x=1" {
		t.Fatalf("%s %v", u, err)
	}
	for _, bad := range []string{"https://evil.test", "//evil.test/x", "/\\evil", "apps", "/a\r\nLocation: x"} {
		if _, err := s.returnURL(cfg, bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestStatusPathAndHelpers(t *testing.T) {
	if p := statusPath(commerce.OrderDelivered); len(p) != 2 || p[1] != contracts.StatusDelivered {
		t.Fatalf("%v", p)
	}
	if statusPath(commerce.OrderPaid) != nil {
		t.Fatal("paid changes nothing")
	}
	if cleanCode("Access Denied!<script>") != "accessdeniedscript" || cleanCode("") != "error" {
		t.Fatal(cleanCode("Access Denied!<script>"))
	}
	if hashState("a") == hashState("b") || len(hashState("a")) != 64 {
		t.Fatal("hash")
	}
	if cleanText("ঢাকা থ্রেডস", 5) != "ঢ" {
		t.Fatalf("utf8 cut %q", cleanText("ঢাকা থ্রেডস", 5))
	}
	if paymentKey("daraz:X1") != "platform:daraz:X1" {
		t.Fatal("payment key must match sales' echo of books payments")
	}
	// the money reference is per connection: two WooCommerce shops both have an order 1500 (2026-12-05 review)
	a, b := Connection{ID: uuid.New(), Platform: "woocommerce"}, Connection{ID: uuid.New(), Platform: "woocommerce"}
	if paymentRef(a, "1500") == paymentRef(b, "1500") || !strings.HasPrefix(paymentRef(a, "1500"), "woocommerce:") ||
		!strings.HasSuffix(paymentRef(a, "1500"), ":1500") || len(paymentRef(a, strings.Repeat("x", 150))+":refund") > 200 {
		t.Fatalf("payment refs %q %q", paymentRef(a, "1500"), paymentRef(b, "1500"))
	}
	if linkPaymentRef(a, OrderLink{ExternalOrderID: "9", PaymentRef: "woocommerce:9"}) != "woocommerce:9" {
		t.Fatal("a link keeps the reference it was booked under")
	}
	_ = time.Second
}

// Platform settings are checked against the platform's profile; "" removes one; the Region setting is the
// connection's region.
func TestPlatformSettingsPatch(t *testing.T) {
	amz, _ := commerce.ProfileOf(commerce.PlatformAmazon)
	cur := defaultConnSettings(amz, 0)
	set := map[string]string{"region": "eu", "marketplace_ids": "A1F83G8C2ARO7P,A1PA6795UKMFR9"}
	out, err := (SettingsPatch{Platform: &set}).apply(cur, amz)
	if err != nil || out.Platform["region"] != "eu" || out.region(amz) != "eu" {
		t.Fatalf("set %+v %v", out.Platform, err)
	}
	rm := map[string]string{"region": ""}
	if out2, err := (SettingsPatch{Platform: &rm}).apply(out, amz); err != nil || out2.Platform["region"] != "" || out2.Platform["marketplace_ids"] == "" || out2.region(amz) != "" {
		t.Fatalf("remove %+v %v", out2.Platform, err)
	}
	for _, bad := range []map[string]string{{"region": "moon"}, {"feed_label": "BD"}, {"marketplace_ids": "lower"}} {
		b := bad
		if _, err := (SettingsPatch{Platform: &b}).apply(cur, amz); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	none := map[string]string{"region": ""}
	if out, _ := (SettingsPatch{Platform: &none}).apply(cur, amz); out.Platform != nil {
		t.Fatal("an empty platform map is dropped")
	}
	dz, _ := commerce.ProfileOf(commerce.PlatformDaraz)
	c := map[string]string{"country": "PK"}
	if out, err := (SettingsPatch{Platform: &c}).apply(defaultConnSettings(dz, 0), dz); err != nil || out.region(dz) != "PK" {
		t.Fatalf("daraz country %+v %v", out, err)
	}
}
