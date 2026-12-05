package commerce

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// BUG-0802 (Daraz demo account): a state file written before the `rehydrated` flag existed holds price-0 stubs
// ("-L-r…" listings) without it. A restarted simulator must still treat them as stubs, so RestoreListings (connect
// calls it with its links) gives them their listing and price back and buyers' orders are no longer at 0.
func TestSimulatorRestoresStubsSavedWithoutTheFlag(t *testing.T) {
	dir := t.TempDir()
	cfg := ikit.Config{Clock: clock.NewFixed(epoch), WebhookSecret: "test-link-secret-0123456789abcdef"}
	s := NewSimulator(cfg, SimOptions{StateDir: dir})
	g, p := connectSim(t, s, PlatformDaraz)
	ctx := context.Background()
	vid := g.AccountID + "-V-37aae86946"
	if res, err := p.SetInventory(ctx, []InventoryUpdate{{ExternalVariantID: vid, Available: 11}}); err != nil || res[0].Error != "" {
		t.Fatalf("stub %+v %v", res, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// the file as an older build wrote it: the stub has no flag
	path := filepath.Join(dir, PlatformDaraz, g.AccountID+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var st map[string]any
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	v := st["variants"].(map[string]any)[vid].(map[string]any)
	if v["rehydrated"] != true {
		t.Fatalf("the stub was saved without its flag: %v", v)
	}
	delete(v, "rehydrated")
	if raw, err = json.Marshal(st); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	s2 := NewSimulator(cfg, SimOptions{StateDir: dir})
	defer s2.Close()
	p2, err := s2.Provider(PlatformDaraz, Config{Grant: g})
	if err != nil {
		t.Fatal(err)
	}
	ctl := AsSimControlMust(t, p2)
	lid := g.AccountID + "-L-19cc8d5dc9"
	n, err := ctl.RestoreListings(ctx, []Listing{{ExternalID: lid, Title: "Embroidered Georgette Three-Piece", Variants: []Variant{{ExternalID: vid,
		SKU: "EG3-XL", Title: "XL", Price: money.BDT(325000)}}}}, map[string]int64{vid: 11})
	if err != nil || n != 1 {
		t.Fatalf("a flagless stub was not restored: %d %v", n, err)
	}
	o, err := ctl.SimulateOrder(ctx, SimOrderSpec{Lines: []SimOrderLine{{ExternalVariantID: vid, Quantity: 1}}})
	if err != nil {
		t.Fatal(err)
	}
	if l := o.Lines[0]; l.UnitPrice != money.BDT(325000) || l.Title != "Embroidered Georgette Three-Piece" || l.ExternalListingID != lid {
		t.Fatalf("order line on the restored variant %+v", l)
	}
	if n, _ := ctl.ChannelAvailable(vid); n != 10 {
		t.Fatalf("restored stock %d", n)
	}
}

// BUG-0802 (Shopify demo account): a catalog pull re-read connect's links from the stubs, so the links name the stub's
// own listing ("-L-r…"). Restoring into it gives that listing the published title, not just the variant its price.
func TestSimulatorRestoreIntoTheStubListing(t *testing.T) {
	s, _ := newSim(t)
	g, p := connectSim(t, s, PlatformShopify)
	ctx := context.Background()
	vid := g.AccountID + "-V-ce5b2c2276"
	if _, err := p.SetInventory(ctx, []InventoryUpdate{{ExternalVariantID: vid, Available: 12}}); err != nil {
		t.Fatal(err)
	}
	stub := ""
	ll, _ := p.ListListings(ctx, ListingQuery{})
	for _, l := range ll.Items {
		for _, v := range l.Variants {
			if v.ExternalID == vid && l.Title == SimStubTitle {
				stub = l.ExternalID
			}
		}
	}
	if stub == "" {
		t.Fatal("no stub listing")
	}
	ctl := AsSimControlMust(t, p)
	n, err := ctl.RestoreListings(ctx, []Listing{{ExternalID: stub, Title: "Embroidered Georgette Three-Piece", Variants: []Variant{{ExternalID: vid,
		SKU: "EG3-M", Title: "M", Price: money.BDT(325000)}}}}, map[string]int64{vid: 12})
	if err != nil || n != 1 {
		t.Fatalf("restore %d %v", n, err)
	}
	o, err := ctl.SimulateOrder(ctx, SimOrderSpec{Lines: []SimOrderLine{{ExternalVariantID: vid, Quantity: 2}}})
	if err != nil {
		t.Fatal(err)
	}
	if l := o.Lines[0]; l.UnitPrice != money.BDT(325000) || l.Title != "Embroidered Georgette Three-Piece" {
		t.Fatalf("order line in the restored stub listing %+v", l)
	}
	if o.Total.Minor != 2*325000+o.Shipping.Minor {
		t.Fatalf("order total %d", o.Total.Minor)
	}
	ll, _ = p.ListListings(ctx, ListingQuery{})
	for _, l := range ll.Items {
		if l.Title == SimStubTitle {
			t.Fatalf("a stub listing is left: %+v", l)
		}
	}
}
