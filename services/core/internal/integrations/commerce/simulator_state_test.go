package commerce

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// With a state directory, a restarted simulator (a new process) finds the orders, the published listings with their
// prices, the payouts and the cursors of the old one (BUG-0705, BUG-0686). Without one nothing is written.
func TestSimulatorStateSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	clk := clock.NewFixed(epoch)
	cfg := ikit.Config{Clock: clk, WebhookSecret: "test-link-secret-0123456789abcdef"}
	s := NewSimulator(cfg, SimOptions{StateDir: dir})
	g, p := connectSim(t, s, PlatformDaraz)
	ctx := context.Background()
	q := int64(9)
	l, err := p.UpsertListing(ctx, ListingInput{Ref: "tmpl-1", Title: "Eid Panjabi", Variants: []VariantInput{{Ref: "v-1", SKU: "PJ-M",
		Price: money.BDT(245000), Quantity: &q}}})
	if err != nil {
		t.Fatal(err)
	}
	vid := l.Variants[0].ExternalID
	ctl, _ := AsSimControl(p)
	o, err := ctl.SimulateOrder(ctx, SimOrderSpec{Lines: []SimOrderLine{{ExternalVariantID: vid, Quantity: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctl.SimulateOrderStatus(ctx, o.ExternalID, OrderDelivered); err != nil {
		t.Fatal(err)
	}
	po, err := ctl.SimulatePayout(ctx)
	if err != nil {
		t.Fatal(err)
	}
	page, err := p.ListOrders(ctx, OrderQuery{})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("orders %d %v", len(page.Items), err)
	}
	cursor := page.Next
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, PlatformDaraz, g.AccountID+".json")); err != nil {
		t.Fatalf("account not saved: %v", err)
	}

	// a new process
	s2 := NewSimulator(cfg, SimOptions{StateDir: dir})
	defer s2.Close()
	p2, err := s2.Provider(PlatformDaraz, Config{Grant: g})
	if err != nil {
		t.Fatal(err)
	}
	got, err := p2.GetOrder(ctx, o.ExternalID)
	if err != nil || got.Status != OrderDelivered || got.Total != o.Total || len(got.Lines) != 1 || got.Lines[0].UnitPrice != money.BDT(245000) {
		t.Fatalf("order after restart %+v %v", got, err)
	}
	ll, err := p2.ListListings(ctx, ListingQuery{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range ll.Items {
		for _, v := range x.Variants {
			if v.ExternalID == vid {
				found = v.Price == money.BDT(245000)
			}
		}
	}
	if !found {
		t.Fatal("published variant lost its price after the restart")
	}
	if n, ok := AsSimControlMust(t, p2).ChannelAvailable(vid); !ok || n != 7 {
		t.Fatalf("stock after restart %d %v", n, ok)
	}
	pays, err := p2.ListPayouts(ctx, PayoutQuery{})
	if err != nil || len(pays.Items) != 1 || pays.Items[0].ExternalID != po.ExternalID {
		t.Fatalf("payouts after restart %+v %v", pays, err)
	}
	// the old cursor is still valid (the epoch is kept): nothing new
	if again, err := p2.ListOrders(ctx, OrderQuery{Cursor: cursor}); err != nil || len(again.Items) != 0 {
		t.Fatalf("cursor after restart %d %v", len(again.Items), err)
	}
	// new orders continue the account's numbering
	o2, err := AsSimControlMust(t, p2).SimulateOrder(ctx, SimOrderSpec{Lines: []SimOrderLine{{ExternalVariantID: vid, Quantity: 1}}})
	if err != nil || o2.ExternalID == o.ExternalID || o2.Lines[0].UnitPrice != money.BDT(245000) {
		t.Fatalf("order after restart %+v %v", o2, err)
	}

	// memory only: nothing written
	s3 := NewSimulator(cfg, SimOptions{})
	connectSim(t, s3, PlatformShopify)
	if err := s3.Flush(); err != nil || s3.StateDir() != "" {
		t.Fatalf("memory-only flush %v", err)
	}
}

func AsSimControlMust(t *testing.T, p Provider) SimControl {
	t.Helper()
	c, ok := AsSimControl(p)
	if !ok {
		t.Fatal("not a simulator provider")
	}
	return c
}

// A reconnect consent signs in to the same simulated account by default; "a different account" makes a new one.
func TestSimulatorReconnectConsent(t *testing.T) {
	s, _ := newSim(t)
	g, _ := connectSim(t, s, PlatformShopify)
	auth, _ := s.Authorizer(PlatformShopify)
	redirect := "http://localhost:5173/public/v1/connect/oauth/callback"
	for _, other := range []bool{false, true} {
		state, _ := NewState()
		u, err := auth.AuthorizeURL(AuthRequest{State: state, RedirectURI: redirect, ShopDomain: g.ShopDomain, Account: g.AccountID})
		if err != nil {
			t.Fatal(err)
		}
		pu, _ := url.Parse(u)
		view, err := s.ConsentPage(pu.Query(), "")
		if err != nil || view.Account != g.AccountID {
			t.Fatalf("view %+v %v", view, err)
		}
		next, err := s.Approve(ConsentDecision{View: view, Allow: true, OtherAccount: other})
		if err != nil {
			t.Fatal(err)
		}
		nu, _ := url.Parse(next)
		ng, err := auth.Exchange(context.Background(), Callback{Code: nu.Query().Get("code"), State: state, RedirectURI: redirect,
			ShopDomain: nu.Query().Get("shop")})
		if err != nil {
			t.Fatal(err)
		}
		if same := ng.AccountID == g.AccountID; same == other {
			t.Fatalf("other=%v: account %s (was %s)", other, ng.AccountID, g.AccountID)
		}
	}
	bad := url.Values{"platform": {PlatformShopify}, "state": {"abcdefghijklmnop1234"}, "redirect_uri": {redirect}, "account": {"../etc"}}
	if _, err := s.ConsentPage(bad, ""); err == nil {
		t.Fatal("malformed account accepted")
	}
}

// The TEST consent page is display text a shop owner reads, so it writes the product name as "Owletly" (D-1081,
// BUG-1142; name-casing-inventory.md §4.6 records it as already correct). The simulated shop host
// `<account>.<platform>.sim.owletly.test` is an identifier and the one lower-case form the page may show.
func TestSimulatorConsentPageWritesTheNameAsDecided(t *testing.T) {
	s, _ := newSim(t)
	g, _ := connectSim(t, s, PlatformShopify)
	auth, _ := s.Authorizer(PlatformShopify)
	redirect := "http://localhost:5173/public/v1/connect/oauth/callback"
	state, _ := NewState()
	u, err := auth.AuthorizeURL(AuthRequest{State: state, RedirectURI: redirect, ShopDomain: g.ShopDomain, Account: g.AccountID})
	if err != nil {
		t.Fatal(err)
	}
	pu, _ := url.Parse(u)
	view, err := s.ConsentPage(pu.Query(), "")
	if err != nil {
		t.Fatal(err)
	}
	var page strings.Builder
	if err := RenderConsent(&page, view, "/public/v1/connect/sim/consent"); err != nil {
		t.Fatal(err)
	}
	html := page.String()
	for _, want := range []string{"<title>TEST · Connect Shopify to Owletly</title>", "<h1>Connect Shopify to Owletly</h1>",
		"Owletly connect is asking", "(Owletly refuses it)"} {
		if !strings.Contains(html, want) {
			t.Errorf("consent page lacks %q", want)
		}
	}
	rest := strings.ReplaceAll(html, ".sim.owletly.test", "")
	if i := strings.Index(rest, "owletly"); i >= 0 {
		lo, hi := max(0, i-40), min(len(rest), i+40)
		t.Errorf("consent page writes the name in lower case near %q; it is Owletly in text (D-1081)", rest[lo:hi])
	}
}

// Two processes on one state directory (the CLI seed next to the running server) see each other's changes: what one
// publishes or sells is found by the other, nothing is lost without a final Flush, and the other's later writes do
// not overwrite it (2026-12-05 review: each kept its own copy, the last writer won and nothing was written on exit).
func TestSimulatorProcessesShareState(t *testing.T) {
	dir := t.TempDir()
	cfg := ikit.Config{Clock: clock.NewFixed(epoch), WebhookSecret: "test-link-secret-0123456789abcdef"}
	cli := NewSimulator(cfg, SimOptions{StateDir: dir})
	server := NewSimulator(cfg, SimOptions{StateDir: dir})
	defer server.Close()
	g, cp := connectSim(t, cli, PlatformShopify)
	ctx := context.Background()
	sp, err := server.Provider(PlatformShopify, Config{Grant: g})
	if err != nil {
		t.Fatal(err)
	}
	before, err := sp.ListListings(ctx, ListingQuery{}) // the server touches the account first (seeded catalog)
	if err != nil || len(before.Items) != 4 {
		t.Fatalf("seeded listings %d %v", len(before.Items), err)
	}
	q := int64(5)
	l, err := cp.UpsertListing(ctx, ListingInput{Ref: "seed-1", Title: "Seeded Panjabi", Variants: []VariantInput{{Ref: "sv-1", SKU: "SD-1",
		Price: money.BDT(245000), Quantity: &q}}})
	if err != nil {
		t.Fatal(err)
	}
	vid := l.Variants[0].ExternalID
	o, err := AsSimControlMust(t, cp).SimulateOrder(ctx, SimOrderSpec{Lines: []SimOrderLine{{ExternalVariantID: vid, Quantity: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	// no Flush, no Close in the CLI: the server finds the order and the published variant with its price
	got, err := sp.GetOrder(ctx, o.ExternalID)
	if err != nil || got.Lines[0].UnitPrice != money.BDT(245000) {
		t.Fatalf("server GetOrder %+v %v", got, err)
	}
	if res, err := sp.SetInventory(ctx, []InventoryUpdate{{ExternalVariantID: vid, Available: 3}}); err != nil || res[0].Error != "" {
		t.Fatalf("server SetInventory %+v %v", res, err)
	}
	after, _ := sp.ListListings(ctx, ListingQuery{})
	if len(after.Items) != 5 {
		t.Fatalf("server listings %d (a stub was created for the CLI's variant?)", len(after.Items))
	}
	// the CLI sees the server's stock write, and a third process (a restart) sees everything
	if n, ok := AsSimControlMust(t, cp).ChannelAvailable(vid); !ok || n != 3 {
		t.Fatalf("CLI sees stock %d %v", n, ok)
	}
	third := NewSimulator(cfg, SimOptions{StateDir: dir})
	defer third.Close()
	tp, _ := third.Provider(PlatformShopify, Config{Grant: g})
	if _, err := tp.GetOrder(ctx, o.ExternalID); err != nil {
		t.Fatalf("restart lost the CLI's order: %v", err)
	}
}

// BUG-0997: alpha graduation empties the state directory (platform/alpha clearDir) while owletly-core runs. A process
// started afterwards made a new <dir>/.lock while the running one kept locking the deleted file, so their writes of
// the same account overwrote each other, and the running one wrote its old copy back. Now both lock the file at the
// path, the purged account starts again from its seeded catalog, and a cursor issued before the purge still sees every
// order made after it (the epoch the new process started is followed).
func TestSimulatorProcessesAfterAPurge(t *testing.T) {
	dir := t.TempDir()
	clk := clock.NewFixed(epoch)
	cfg := ikit.Config{Clock: clk, WebhookSecret: "test-link-secret-0123456789abcdef"}
	server := NewSimulator(cfg, SimOptions{StateDir: dir})
	defer server.Close()
	g, sp := connectSim(t, server, PlatformShopify)
	ctx := context.Background()
	ll, err := sp.ListListings(ctx, ListingQuery{})
	if err != nil || len(ll.Items) == 0 {
		t.Fatalf("seeded listings %v", err)
	}
	vid := ll.Items[0].Variants[0].ExternalID
	line := SimOrderSpec{Lines: []SimOrderLine{{ExternalVariantID: vid, Quantity: 1}}}
	old, err := AsSimControlMust(t, sp).SimulateOrder(ctx, line)
	if err != nil {
		t.Fatal(err)
	}
	page, err := sp.ListOrders(ctx, OrderQuery{})
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("orders before the purge %d %v", len(page.Items), err)
	}
	cursor := page.Next

	entries, err := os.ReadDir(dir) // the purge: everything inside the directory, the lock file and the epoch too
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	clk.Advance(time.Minute)
	// the running process takes it as a purge: the account starts afresh from its seeded catalog, and its old copy (the
	// order) is not written back
	if _, err := sp.GetOrder(ctx, old.ExternalID); err == nil {
		t.Fatal("the running process kept the purged order")
	}
	if b, err := os.ReadFile(filepath.Join(dir, PlatformShopify, g.AccountID+".json")); err != nil || strings.Contains(string(b), old.ExternalID) {
		t.Fatalf("the purged account written back: %v", err)
	}
	cli := NewSimulator(cfg, SimOptions{StateDir: dir}) // started after the purge
	defer cli.Close()
	cp, err := cli.Provider(PlatformShopify, Config{Grant: g})
	if err != nil {
		t.Fatal(err)
	}
	const each = 15
	var wg sync.WaitGroup
	for range each {
		for _, p := range []Provider{sp, cp} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := AsSimControlMust(t, p).SimulateOrder(ctx, line); err != nil {
					t.Error(err)
				}
			}()
		}
	}
	wg.Wait()

	third := NewSimulator(cfg, SimOptions{StateDir: dir}) // what a restart reads
	defer third.Close()
	tp, _ := third.Provider(PlatformShopify, Config{Grant: g})
	for name, p := range map[string]Provider{"server": sp, "cli": cp, "restart": tp} {
		all, err := p.ListOrders(ctx, OrderQuery{Limit: 100})
		if err != nil || len(all.Items) != 2*each {
			t.Fatalf("%s: %d orders after the purge, want %d (a write was lost, or the purged order written back): %v", name, len(all.Items), 2*each, err)
		}
		if _, err := p.GetOrder(ctx, old.ExternalID); err == nil {
			t.Fatalf("%s still has the purged order", name)
		}
	}
	// the server's cursor from before the purge does not skip the new orders
	if again, err := sp.ListOrders(ctx, OrderQuery{Cursor: cursor, Limit: 100}); err != nil || len(again.Items) != 2*each {
		t.Fatalf("the old cursor after the purge: %d orders %v", len(again.Items), err)
	}
	if server.epoch != cli.epoch {
		t.Fatalf("the processes left on different epochs: %s %s", server.epoch, cli.epoch)
	}
}

// A variant id the simulator does not know (published before accounts were kept on disk) is recreated as a price-0
// stub by an inventory push; RestoreListings (connect calls it with its links) gives it its listing and price back.
func TestSimulatorRestoreListings(t *testing.T) {
	s, _ := newSim(t)
	g, p := connectSim(t, s, PlatformShopify)
	ctx := context.Background()
	vid, lid := g.AccountID+"-V-lost1", g.AccountID+"-L-lost1"
	if res, err := p.SetInventory(ctx, []InventoryUpdate{{ExternalVariantID: vid, Available: 4}}); err != nil || res[0].Error != "" {
		t.Fatalf("stub %+v %v", res, err)
	}
	ctl := AsSimControlMust(t, p)
	n, err := ctl.RestoreListings(ctx, []Listing{{ExternalID: lid, Title: "Handloom Panjabi", Variants: []Variant{{ExternalID: vid, SKU: "PJ-L",
		Price: money.BDT(245000)}}}}, map[string]int64{vid: 4})
	if err != nil || n != 1 {
		t.Fatalf("restore %d %v", n, err)
	}
	ll, _ := p.ListListings(ctx, ListingQuery{})
	stubs, price := 0, int64(-1)
	for _, l := range ll.Items {
		if l.Title == "Rehydrated listing" {
			stubs++
		}
		for _, v := range l.Variants {
			if v.ExternalID == vid {
				price = v.Price.Minor
			}
		}
	}
	if stubs != 0 || price != 245000 {
		t.Fatalf("after restore: %d stubs, price %d", stubs, price)
	}
	o, err := ctl.SimulateOrder(ctx, SimOrderSpec{Lines: []SimOrderLine{{ExternalVariantID: vid, Quantity: 1}}})
	if err != nil || o.Lines[0].UnitPrice.Minor != 245000 {
		t.Fatalf("order on a restored variant %+v %v", o, err)
	}
	// a known variant is left alone
	if n, _ := ctl.RestoreListings(ctx, []Listing{{ExternalID: lid, Variants: []Variant{{ExternalID: vid, Price: money.BDT(1)}}}}, nil); n != 0 {
		t.Fatalf("a known variant was restored again (%d)", n)
	}
}
