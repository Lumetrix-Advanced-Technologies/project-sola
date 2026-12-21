package connect_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// 2026-12-05 last connect leftovers.

// BUG-0802: the demo Shopify account's links were re-read from the simulator's price-0 stubs by a catalog pull
// (title "Rehydrated listing", price 0), so restoring from the links gave the stubs back at 0 and every simulated
// order came in at ৳0 per line. A restarted owletly-core now restores such a link with its linked owletly product's
// name and price: the simulated order, its import and the link all carry the real amount.
func TestSimulatedOrdersUseTheLinkedProductPrice(t *testing.T) {
	m := connect.New()
	w := newWorldWith(t, m)
	pid := w.product("EG3-M", 325000, 12)
	shop := w.connectPlatform(commerce.PlatformShopify)
	w.settle()
	l := linkFor(t, w.publishTo(shop, pid), pid)
	acct, _, _ := strings.Cut(l.ExternalVariantID, "-V-")

	// a variant the simulator no longer knows (published before it kept its accounts on disk): an inventory push made it
	// a price-0 stub in a stub listing
	vid := acct + "-V-ce5b2c2276"
	p := w.simCtlProvider(shop)
	if res, err := p.SetInventory(w.ctx, []commerce.InventoryUpdate{{ExternalVariantID: vid, Available: 12}}); err != nil || res[0].Error != "" {
		t.Fatalf("stub %+v %v", res, err)
	}
	stub := ""
	ll, _ := p.ListListings(w.ctx, commerce.ListingQuery{})
	for _, x := range ll.Items {
		for _, v := range x.Variants {
			if v.ExternalID == vid && x.Title == commerce.SimStubTitle {
				stub = x.ExternalID
			}
		}
	}
	if stub == "" {
		t.Fatal("no stub listing")
	}
	// and a catalog pull re-read connect's link from that stub
	if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `UPDATE connect.listing_links SET external_variant_id=$2, external_listing_id=$3, external_title=$4,
			external_price_minor=0, external_sku='' WHERE id=$1`, l.ID, vid, stub, commerce.SimStubTitle)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	connect.ForgetSimRestore(m) // owletly-core restarts
	o := testkit.JSON[struct {
		Order commerce.ExternalOrder `json:"order"`
	}](t, w.call("POST", "/v1/connect/connections/"+shop.String()+"/simulate", map[string]any{"action": "order",
		"order": map[string]any{"lines": orderLine(vid, 1)}}, 200)).Order
	if len(o.Lines) != 1 || o.Lines[0].UnitPrice.Minor != 325000 || o.Lines[0].Title != "Product EG3-M" || o.Lines[0].SKU != "EG3-M" {
		t.Fatalf("simulated order line %+v — the linked product's price and name were not restored", o.Lines)
	}
	if o.Total.Minor != 325000+o.Shipping.Minor {
		t.Fatalf("simulated order total %d", o.Total.Minor)
	}
	w.settle()
	w.sync(shop, "orders")
	ol := w.orderLinks(shop)[o.ExternalID]
	if ol.State != "imported" || ol.OrderID == nil || ol.TotalMinor != 325000+o.Shipping.Minor {
		t.Fatalf("imported order link %+v", ol)
	}
	if so := w.salesOrder(*ol.OrderID); so.Lines[0].UnitPrice.Minor != 325000 {
		t.Fatalf("sales order line %+v", so.Lines[0])
	}
	// connect's record says what is on the channel again
	got := linkFor(t, w.links(shop, "linked"), pid)
	if got.ExternalVariantID != vid || got.ExternalPriceMinor == nil || *got.ExternalPriceMinor != 325000 || got.ExternalTitle != "Product EG3-M" {
		t.Fatalf("link not repaired: %+v", got)
	}
}

// BUG-0802 (Daraz demo account): the links still carry the published prices, but a listing of several variants came
// back titled after its first link ("… (M)"), so an order for the XL variant read "(M)". A restored listing takes its
// linked products' template name and each variant its own label.
func TestRestoredListingTakesTheTemplateName(t *testing.T) {
	m := connect.New()
	w := newWorldWith(t, m)
	tpl := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](t, w.call("POST", "/v1/stock/products", map[string]any{"sku": "EG3", "name": "Georgette Three-Piece", "list_price_minor": 325000, "cost_minor": 150000}, 201))
	vars := map[string]uuid.UUID{}
	for _, size := range []string{"M", "L", "XL"} {
		vars[size] = testkit.JSON[struct {
			ID uuid.UUID `json:"id"`
		}](t, w.call("POST", "/v1/stock/products/"+tpl.ID.String()+"/variants", map[string]any{"sku": "EG3-" + size, "attributes": map[string]string{"size": size}}, 201)).ID
		w.receive(vars[size], 5)
	}
	daraz := w.connectPlatform(commerce.PlatformDaraz)
	w.settle()
	links := w.publishTo(daraz, tpl.ID)
	acct, _, _ := strings.Cut(links[0].ExternalVariantID, "-V-")
	// published before the simulator kept its accounts: it knows neither the listing nor the variants (inventory pushes
	// made them price-0 stubs); connect's links still say what was published
	lost := acct + "-L-0a1b2c3d4e"
	xl := ""
	p := w.simCtlProvider(daraz)
	if err := w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		for _, size := range []string{"M", "L", "XL"} {
			l := linkFor(t, links, vars[size])
			vid := acct + "-V-" + uuid.NewString()[:10]
			if size == "XL" {
				xl = vid
			}
			if _, err := tx.Exec(w.ctx, `UPDATE connect.listing_links SET external_variant_id=$2, external_listing_id=$3 WHERE id=$1`, l.ID, vid, lost); err != nil {
				return err
			}
			if _, err := p.SetInventory(w.ctx, []commerce.InventoryUpdate{{ExternalVariantID: vid, Available: 5}}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	connect.ForgetSimRestore(m) // owletly-core restarts
	o := testkit.JSON[struct {
		Order commerce.ExternalOrder `json:"order"`
	}](t, w.call("POST", "/v1/connect/connections/"+daraz.String()+"/simulate", map[string]any{"action": "order",
		"order": map[string]any{"lines": orderLine(xl, 1)}}, 200)).Order
	if l := o.Lines[0]; l.UnitPrice.Minor != 325000 || l.Title != "Georgette Three-Piece" || l.SKU != "EG3-XL" || l.ExternalListingID != lost {
		t.Fatalf("order line on the restored XL variant %+v", l)
	}
	ll, _ := p.ListListings(w.ctx, commerce.ListingQuery{})
	for _, x := range ll.Items {
		if x.ExternalID != lost {
			continue
		}
		labels := map[string]string{}
		for _, v := range x.Variants {
			labels[v.SKU] = v.Title
		}
		if x.Title != "Georgette Three-Piece" || len(x.Variants) != 3 || labels["EG3-XL"] != "XL" || labels["EG3-M"] != "M" {
			t.Fatalf("restored listing %q variants %v", x.Title, labels)
		}
		return
	}
	t.Fatal("the listing was not restored")
}

// The order link records the tax a marketplace collects and remits itself (Amazon marketplace facilitator), filled at
// import (and on a failed import): GET /v1/connect/orders carries channel_remitted_tax_minor, in the link's currency.
// An order whose tax is the seller's keeps it in tax_minor and 0 here.
func TestOrderLinkRecordsChannelRemittedTax(t *testing.T) {
	w := newWorld(t)
	tee := w.product("MF-LINK", 100000, 10)
	amz := w.connectPlatform(commerce.PlatformAmazon)
	w.settle()
	l := linkFor(t, w.publishTo(amz, tee), tee)
	remitted := extID(t, w.simulate(amz, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
		"tax_minor": 8260, "tax_remitted_by_channel": true}}))
	sellers := extID(t, w.simulate(amz, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(l.ExternalVariantID, 1),
		"tax_minor": 500}}))
	acct, _, _ := strings.Cut(l.ExternalVariantID, "-V-")
	failed := extID(t, w.simulate(amz, map[string]any{"action": "order", "order": map[string]any{"lines": orderLine(acct+"-V-"+uuid.NewString()[:10], 1),
		"tax_minor": 1200, "tax_remitted_by_channel": true}}))
	w.settle()
	w.sync(amz, "orders")

	raw := w.call("GET", "/v1/connect/orders?connection_id="+amz.String(), nil, 200)
	var page struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	byExt := map[string]map[string]any{}
	for _, o := range page.Data {
		byExt[o["external_order_id"].(string)] = o
	}
	for _, c := range []struct {
		ext, state          string
		remitted, sellerTax float64
	}{{remitted, "imported", 8260, 0}, {sellers, "imported", 0, 500}, {failed, "failed", 1200, 0}} {
		o := byExt[c.ext]
		if o == nil {
			t.Fatalf("no order link for %s in %s", c.ext, raw.Body.String())
		}
		got, ok := o["channel_remitted_tax_minor"].(float64)
		if o["state"] != c.state || !ok || got != c.remitted || o["tax_minor"] != c.sellerTax || o["currency"] != "BDT" {
			t.Fatalf("order link %s: state %v channel_remitted_tax_minor %v (present %v) tax_minor %v currency %v; want %s %v %v BDT",
				c.ext, o["state"], o["channel_remitted_tax_minor"], ok, o["tax_minor"], o["currency"], c.state, c.remitted, c.sellerTax)
		}
	}
	// the typed answer (SDK OrderLink) carries it too
	if got := w.orderLinks(amz)[remitted]; got.ChannelRemittedTaxMinor != 8260 || got.TaxMinor != 0 {
		t.Fatalf("typed order link %+v", got)
	}
}
