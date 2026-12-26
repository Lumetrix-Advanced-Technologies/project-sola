package commerce

import (
	"context"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The contract additions of 2026-12-04 (run 2): history policy, setting specs, tax mode, channel fees, and the
// simulator behaviours connect relies on (history window, channel-held stock, ready to ship on the channel's
// logistics, payout status changes, landing-link disapprovals, webhook registration, privacy requests).

func TestImportableHistory(t *testing.T) {
	conn := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		placed time.Time
		status string
		ok     bool
		reason string
	}{
		{conn.Add(time.Hour), OrderDelivered, true, ""}, // after the connection: always
		{conn.Add(-5 * 24 * time.Hour), OrderPaid, true, ""},
		{conn.Add(-5 * 24 * time.Hour), OrderProcessing, true, ""},
		{conn.Add(-5 * 24 * time.Hour), OrderDelivered, false, "history_closed"},
		{conn.Add(-5 * 24 * time.Hour), OrderCancelled, false, "history_closed"},
		{conn.Add(-31 * 24 * time.Hour), OrderPaid, false, "history_too_old"},
		{time.Time{}, OrderPaid, true, ""},
	} {
		ok, why := ImportableHistory(ExternalOrder{PlacedAt: c.placed, Status: c.status}, conn)
		if ok != c.ok || why != c.reason {
			t.Errorf("%v %s → %v %s", c.placed, c.status, ok, why)
		}
	}
}

func TestSettingSpecsAndProfiles(t *testing.T) {
	amz, _ := ProfileOf(PlatformAmazon)
	mk, ok := amz.SettingSpecOf("marketplace_ids")
	if !ok || mk.Validate("ATVPDKIKX0DER,A1F83G8C2ARO7P") != nil || mk.Validate("ATVPDKIKX0DER,nope") == nil || mk.Validate("") != nil {
		t.Fatal("marketplace ids spec")
	}
	if rg, _ := amz.SettingSpecOf("region"); !rg.Region || rg.Validate("eu") != nil || rg.Validate("moon") == nil {
		t.Fatal("region spec")
	}
	dz, _ := ProfileOf(PlatformDaraz)
	if c, ok := dz.SettingSpecOf("country"); !ok || c.Validate("BD") != nil || c.Validate("IN") == nil {
		t.Fatal("daraz country")
	}
	whop, _ := ProfileOf(PlatformWhop)
	if whop.APIVersion != "2026-12-04-1" || !containsString(whop.Scopes, "payment:basic:read") || containsString(whop.Scopes, "read_products") ||
		!whop.APIKeyPaste || !whop.FeesAtPayment {
		t.Fatalf("whop profile %+v", whop)
	}
	for _, p := range []string{PlatformGoogleMerchant, PlatformMetaCatalog} {
		if pr, _ := ProfileOf(p); !pr.LandingLink {
			t.Errorf("%s needs a landing link", p)
		}
	}
	if pr, _ := ProfileOf(PlatformShopify); pr.LandingLink || !containsString(pr.Scopes, "read_locations") {
		t.Fatal("shopify profile")
	}
}

func TestOrderTaxModeAndChannelFee(t *testing.T) {
	o := ExternalOrder{ExternalID: "1", Lines: []ExternalLine{{ExternalVariantID: "v", Quantity: 2, UnitPrice: money.BDT(1000)}},
		Shipping: money.BDT(100), Tax: money.BDT(300), Total: money.BDT(2400)}
	if err := o.Validate(); err != nil || o.TaxInclusive() {
		t.Fatalf("exclusive: %v %v", err, o.TaxInclusive())
	}
	o.Total = money.BDT(2100) // the lines already contain the tax
	if err := o.Validate(); err != nil || !o.TaxInclusive() {
		t.Fatalf("inclusive: %v", err)
	}
	o.ChannelFee = money.BDT(3000)
	if o.Validate() == nil {
		t.Fatal("a fee above the total must be refused")
	}
	o.ChannelFee = money.BDT(-1)
	if o.Validate() == nil {
		t.Fatal("negative fee")
	}
}

func TestSimulatorRun2Behaviours(t *testing.T) {
	clk := clock.NewFixed(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	s := NewSimulator(ikit.Config{Clock: clk}, SimOptions{})
	_, p := connectSim(t, s, PlatformDaraz)
	ctl, _ := AsSimControl(p)
	ctx := context.Background()

	// history: the first scan reads 30 days back; older orders are not listed
	old, err := ctl.SimulateOrder(ctx, SimOrderSpec{PlacedDaysAgo: 45})
	must.NoErr(t, err)
	recent, _ := ctl.SimulateOrder(ctx, SimOrderSpec{PlacedDaysAgo: 3, Status: OrderDelivered})
	pg, err := p.ListOrders(ctx, OrderQuery{})
	must.NoErr(t, err)
	seen := map[string]bool{}
	for _, o := range pg.Items {
		seen[o.ExternalID] = true
	}
	if seen[old.ExternalID] || !seen[recent.ExternalID] || recent.Status != OrderDelivered {
		t.Fatalf("history window %v", seen)
	}

	// ready to ship on the channel's logistics: no tracking from the merchant, the channel allocates it
	o, _ := ctl.SimulateOrder(ctx, SimOrderSpec{})
	f, err := p.CreateFulfillment(ctx, FulfillmentInput{ExternalOrderID: o.ExternalID, Ref: "rts-1"})
	if err != nil || !f.ByChannel || f.TrackingNumber == "" || f.LabelRef == "" || f.Carrier == "" {
		t.Fatalf("rts %+v %v", f, err)
	}
	if again, _ := p.CreateFulfillment(ctx, FulfillmentInput{ExternalOrderID: o.ExternalID, Ref: "rts-1"}); again.TrackingNumber != f.TrackingNumber {
		t.Fatal("rts must be idempotent by ref")
	}
	if got, _ := p.GetOrder(ctx, o.ExternalID); got.Status != OrderProcessing {
		t.Fatalf("after rts %s", got.Status)
	}

	// channel-held stock is never written
	ls, _ := p.ListListings(ctx, ListingQuery{})
	vid := ls.Items[0].Variants[0].ExternalID
	ctl.SetChannelHeld(vid, true)
	res, err := p.SetInventory(ctx, []InventoryUpdate{{ExternalVariantID: vid, Available: 999}})
	if err != nil || !res[0].ChannelHeld || res[0].Error != "" {
		t.Fatalf("held %+v %v", res, err)
	}
	if q, _ := ctl.ChannelAvailable(vid); q == 999 {
		t.Fatal("a channel-held quantity was written")
	}
	if ls, _ = p.ListListings(ctx, ListingQuery{}); !ls.Items[0].Variants[0].ChannelHeld {
		t.Fatal("listing must show the variant as channel-held")
	}

	// payouts: created in transit, paid later, adjusted: each change lists it again
	_, _ = ctl.SimulateOrderStatus(ctx, o.ExternalID, OrderDelivered)
	po, err := ctl.SimulatePayoutWith(ctx, PayoutInTransit)
	if err != nil || po.Status != PayoutInTransit || po.PaidAt != nil {
		t.Fatalf("payout %+v %v", po, err)
	}
	first, _ := p.ListPayouts(ctx, PayoutQuery{})
	if _, err := ctl.SetPayoutStatus(ctx, po.ExternalID, PayoutPaidOut); err != nil {
		t.Fatal(err)
	}
	next, _ := p.ListPayouts(ctx, PayoutQuery{Cursor: first.Next})
	if len(next.Items) != 1 || next.Items[0].Status != PayoutPaidOut || next.Items[0].PaidAt == nil {
		t.Fatalf("relisted %+v", next.Items)
	}
	adj, _ := ctl.AdjustPayout(ctx, po.ExternalID, -500)
	if adj.Validate() != nil || adj.Net.Minor != po.Net.Minor-500 {
		t.Fatalf("adjusted %+v", adj)
	}

	// webhook registration is idempotent
	reg := p.(WebhookRegistrar)
	if n, _ := reg.EnsureWebhooks(ctx, WebhookTarget{HooksURL: "https://a.example/hooks/connect/simulator"}); n != 1 {
		t.Fatal("first registration")
	}
	if n, _ := reg.EnsureWebhooks(ctx, WebhookTarget{HooksURL: "https://a.example/hooks/connect/simulator"}); n != 0 {
		t.Fatal("idempotent")
	}
	if u, calls := ctl.WebhookTarget(); u != "https://a.example/hooks/connect/simulator" || calls != 1 {
		t.Fatalf("target %s %d", u, calls)
	}

	// Whop keeps its fee at payment: the order reports it and the payout carries what is left
	_, wp := connectSim(t, s, PlatformWhop)
	wctl, _ := AsSimControl(wp)
	wo, err := wctl.SimulateOrder(ctx, SimOrderSpec{})
	if err != nil || wo.ChannelFee.Minor != wo.Total.Minor*300/10000 || wo.ChannelFee.Minor == 0 {
		t.Fatalf("whop fee %+v %v", wo.ChannelFee, err)
	}
	wpo, err := wctl.SimulatePayout(ctx)
	if err != nil || wpo.Gross.Minor != wo.Total.Minor-wo.ChannelFee.Minor || wpo.Fees.Minor != 0 || wpo.Validate() != nil {
		t.Fatalf("whop payout %+v %v", wpo, err)
	}

	// Google needs a landing link: without one the product is disapproved with an issue
	_, gp := connectSim(t, s, PlatformGoogleMerchant)
	l, err := gp.UpsertListing(ctx, ListingInput{Ref: "r", Title: "Cup", Variants: []VariantInput{{Ref: "v", SKU: "C1", Price: money.BDT(100)}}})
	if err != nil || l.Status != ListingPaused || len(l.Issues) != 1 || l.Issues[0].Severity != IssueDisapproved {
		t.Fatalf("no link %+v %v", l, err)
	}
	l, _ = gp.UpsertListing(ctx, ListingInput{Ref: "r", Title: "Cup", CheckoutURL: "https://pay.owletly.test/c/1",
		Variants: []VariantInput{{Ref: "v", SKU: "C1", Price: money.BDT(100)}}})
	if l.Status != ListingActive || len(l.Issues) != 0 || l.URL != "https://pay.owletly.test/c/1" {
		t.Fatalf("with link %+v", l)
	}

	// API keys for the paste flow (Whop only)
	key, acct, err := s.APIKey(PlatformWhop, "Biz", "usd")
	must.NoErr(t, err)
	kp, _ := s.Provider(PlatformWhop, Config{Grant: Grant{AccessToken: key}, Settings: map[string]string{"x": "y"}, Region: "US"})
	if a, err := kp.Account(ctx); err != nil || a.ExternalID != acct {
		t.Fatalf("api key account %+v %v", a, err)
	}
	if seen, ok := s.ConfigSeen(PlatformWhop, acct); !ok || seen.Region != "US" || seen.Settings["x"] != "y" {
		t.Fatalf("config seen %+v", seen)
	}
	if _, _, err := s.APIKey(PlatformDaraz, "x", "BDT"); err == nil {
		t.Fatal("daraz has no API keys")
	}

	// privacy decoding
	body, _ := s.signed(WebhookEvent{ID: "e", Platform: PlatformShopify, AccountID: "a", Topic: TopicCustomerRedact},
		&PrivacyRequest{ExternalOrderIDs: []string{"o1"}, CustomerExternalID: "c1"})
	pr, err := s.DecodePrivacy(TopicCustomerRedact, body)
	if err != nil || pr.Topic != TopicCustomerRedact || pr.ExternalOrderIDs[0] != "o1" || pr.CustomerExternalID != "c1" {
		t.Fatalf("privacy %+v %v", pr, err)
	}
}
