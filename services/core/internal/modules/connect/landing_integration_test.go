package connect_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/modules/connect"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Catalog landing links (follow-up, 2026-12-04): a Meta catalog / Google product links to a stable owletly landing
// link per (connection, product) and variant, which gives every visitor their own fresh checkout link for the variant
// they picked — before, the catalog carried one single-use checkout link (after the first order later shoppers saw
// that buyer's order page) that expired after 90 days. Listings published with the old link are re-published by
// the landing sweep. Unknown slugs, disconnected connections and floods are refused with a page that presents the shop.
func TestCatalogLandingLinks(t *testing.T) {
	w := newWorldWith(t, connect.New(), checkout.New())
	tpl := testkit.JSON[struct {
		ID uuid.UUID `json:"id"`
	}](t, w.call("POST", "/v1/stock/products", map[string]any{"sku": "LND-TEE", "name": "Landing Tee", "list_price_minor": 90000, "cost_minor": 40000}, 201))
	var vids []uuid.UUID
	for _, size := range []string{"M", "L"} {
		v := testkit.JSON[struct {
			ID uuid.UUID `json:"id"`
		}](t, w.call("POST", "/v1/stock/products/"+tpl.ID.String()+"/variants", map[string]any{"sku": "LND-TEE-" + size, "attributes": map[string]string{"size": size}}, 201))
		vids = append(vids, v.ID)
	}
	whs := testkit.JSON[struct {
		Data []struct {
			ID uuid.UUID `json:"id"`
		} `json:"data"`
	}](t, w.call("GET", "/v1/stock/warehouses", nil, 200))
	for i, v := range vids {
		w.call("POST", "/v1/stock/moves", map[string]any{"kind": "receipt", "ref": "RCPT-LND-" + string(rune('A'+i)), "lines": []map[string]any{{"product_id": v,
			"qty": 5, "warehouse_id": whs.Data[0].ID, "unit_cost_minor": 40000}}}, 201)
	}
	gmc := w.connectPlatform(commerce.PlatformGoogleMerchant)
	w.settle()
	links := w.publishTo(gmc, tpl.ID)
	l := linkFor(t, links, vids[1])
	if len(l.Issues) != 0 {
		t.Fatalf("a listing with a landing link is still disapproved: %+v", l.Issues)
	}
	// the channel shows the stable landing link per variant
	var slug string
	var published *time.Time
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT slug, published_at FROM connect.landing_links WHERE connection_id=$1 AND product_id=$2`, gmc, tpl.ID).Scan(&slug, &published)
	}); err != nil || published == nil {
		t.Fatalf("landing link %q published %v (%v)", slug, published, err)
	}
	landing := connect.LandingPath + slug

	// two shoppers, the same catalog link: each gets their own checkout link, for the size they picked
	resolve := func(loc string) contracts.LinkInfo {
		t.Helper()
		u, err := url.Parse(loc)
		must.NoErr(t, err)
		info, err := ports.MustGet[contracts.Links](w.env.Deps.Ports).ResolveLink(w.ctx, path.Base(u.Path))
		if err != nil {
			t.Fatalf("redirect target %q is not a checkout link: %v", loc, err)
		}
		return info
	}
	visit := func(q string) *http.Response {
		t.Helper()
		rec := w.env.Do(t, "GET", landing+q, "", nil)
		return rec.Result()
	}
	r1, r2 := visit("?v="+vids[1].String()), visit("?v="+vids[1].String())
	if r1.StatusCode != http.StatusSeeOther || r2.StatusCode != http.StatusSeeOther || r1.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("landing: %d %d", r1.StatusCode, r2.StatusCode)
	}
	a, b := resolve(r1.Header.Get("Location")), resolve(r2.Header.Get("Location"))
	if a.ID == b.ID || len(a.Cart) != 1 || a.Cart[0].ProductID != vids[1] || a.TenantID != w.tid || a.Purpose != contracts.LinkCheckout {
		t.Fatalf("checkout links %+v / %+v", a, b)
	}
	if a.ExpiresAt.Sub(w.env.Clock.Now()) > 49*time.Hour {
		t.Fatalf("a visitor's link lives too long: %v", a.ExpiresAt)
	}
	// no or a foreign variant: one of the product's own variants (the catalog's first)
	first := resolve(visit("").Header.Get("Location")).Cart[0].ProductID
	if first != vids[0] && first != vids[1] {
		t.Fatalf("default variant %s", first)
	}
	if c := resolve(visit("?v=" + uuid.NewString()).Header.Get("Location")); c.Cart[0].ProductID != first {
		t.Fatalf("foreign variant %+v", c.Cart)
	}
	// 100 days later the catalog link still works (nothing to re-publish)
	w.env.Clock.Advance(100 * 24 * time.Hour)
	if r := visit("?v=" + vids[0].String()); r.StatusCode != http.StatusSeeOther {
		t.Fatalf("landing after 100 days: %d", r.StatusCode)
	}
	var visits int
	_ = w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT visits FROM connect.landing_links WHERE slug=$1`, slug).Scan(&visits)
	})
	if visits != 5 {
		t.Fatalf("visits %d", visits)
	}
	// unknown and malformed slugs
	for _, p := range []string{connect.LandingPath + "AAAAAAAAAAAAAAAAAAAAAA", connect.LandingPath + "bad'slug"} {
		if rec := w.env.Do(t, "GET", p, "", nil); rec.Code != 404 || !strings.Contains(rec.Body.String(), "not available") {
			t.Fatalf("%s: %d", p, rec.Code)
		}
	}

	// a listing published with the old single-use link: the sweep re-publishes it with the landing link
	must.NoErr(t, w.env.DB.InTenantTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(w.ctx, `UPDATE connect.landing_links SET published_at=NULL WHERE slug=$1`, slug)
		return err
	}))
	if err := w.env.Deps.Jobs.EnsureSchedules(w.ctx); err != nil { // the worker schedules the sweep every 15 minutes
		t.Fatal(err)
	}
	if n := w.env.RunJobs(t, connect.JobLandingSweep); n != 1 {
		t.Fatalf("landing sweep runs: %d", n)
	}
	w.settle()
	if err := w.env.DB.InTenantReadTx(w.ctx, w.tid, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT published_at FROM connect.landing_links WHERE slug=$1`, slug).Scan(&published)
	}); err != nil || published == nil {
		t.Fatalf("the sweep did not re-publish the listing: %v %v", published, err)
	}

	// disconnected: the shopper is told the product is gone (the page names the shop, never owletly internals)
	in, _ := json.Marshal(map[string]any{"connection_id": gmc})
	_, err := w.env.Deps.Platform.Registry.Invoke(w.ctx, module.ActionCall{Key: connect.ActionDisconnect, TenantID: &w.tid, Input: in,
		Confirm: true, Actor: audit.System("test")}, nil)
	must.NoErr(t, err)
	rec := w.env.Do(t, "GET", landing, "", nil)
	if rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "Connect Test Ltd.") || strings.Contains(rec.Body.String(), "owletly") {
		t.Fatalf("after disconnect: %d %s", rec.Code, rec.Body.String())
	}
	// a flood from one address is refused
	limited := false
	for i := 0; i < 70 && !limited; i++ {
		limited = w.env.Do(t, "GET", landing, "", nil).Code == http.StatusTooManyRequests
	}
	if !limited {
		t.Fatal("no per-address limit on landing links")
	}
	// isolation: forced RLS; another workspace sees no landing link
	other := testkit.NewTenant(t, w.env.DB)
	var n int
	if err := w.env.DB.InTenantReadTx(w.ctx, other, func(tx pgx.Tx) error {
		return tx.QueryRow(w.ctx, `SELECT count(*) FROM connect.landing_links`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("other workspace sees %d landing links (%v)", n, err)
	}
	var forced bool
	if err := w.env.DB.Pool().QueryRow(w.ctx, `SELECT relforcerowsecurity FROM pg_class WHERE oid='connect.landing_links'::regclass`).Scan(&forced); err != nil || !forced {
		t.Fatalf("landing_links RLS forced %v (%v)", forced, err)
	}
}
