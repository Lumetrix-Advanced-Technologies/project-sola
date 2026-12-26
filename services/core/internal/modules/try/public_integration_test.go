package try_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/try"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func assetKinds(e try.Experience) []string {
	out := []string{}
	for _, a := range e.Assets {
		out = append(out, a.Kind)
	}
	return out
}

func TestExperienceHappyPath(t *testing.T) {
	h := setup(t)
	h.readyAsset(t, h.hoodie.ID, "glb", glbURL)
	h.readyAsset(t, h.hoodie.ID, "usdz", usdzURL)
	h.readyAsset(t, h.hoodie.ID, "face_overlay", "https://cdn.dhakathreads.test/face/glasses.png")
	c := h.crm.add("Nusrat Jahan", "+8801712345678")
	l := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "POST", "/share-links", map[string]any{"product_id": h.hoodie.ID, "contact_id": c.ID, "channel": "messenger"}), 201)

	rec := h.experience(t, l.Token)
	e := testkit.StatusJSON[try.Experience](t, rec, 200)
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q: a customer page must not be cached by shared proxies", cc)
	}
	if rec.Header().Get("X-Robots-Tag") == "" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("missing hardening headers: %v", rec.Header())
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("Referrer-Policy = %q: the token is in the page URL and must not leak through Referer", rec.Header().Get("Referrer-Policy"))
	}
	if e.State != try.StateReady || e.Link.ID != l.ID || !e.Link.ExpiresAt.Equal(l.ExpiresAt) {
		t.Fatalf("experience = %+v", e)
	}
	p := e.Product
	if p == nil || p.ID != h.hoodie.ID || p.SKU != "DT-HOOD-001" || p.Name != "Fleece Hoodie" || p.NameBN != "Fleece Hoodie (bn)" || !p.Active || !p.Available {
		t.Fatalf("product = %+v", p)
	}
	if p.Price == nil || p.Price.AmountMinor != 189000 || p.Price.Currency != "BDT" || p.Price.Display != money.BDT(189000).Format() || p.Price.OnSale || p.Price.Rule != "base" {
		t.Fatalf("price = %+v", p.Price)
	}
	// the face overlay belongs to the horizon flag try.face_ar, which is off: hidden
	if got := strings.Join(assetKinds(e), ","); got != "glb,usdz" {
		t.Fatalf("served kinds = %s, want glb,usdz", got)
	}
	if e.Viewer.DefaultMode != try.Mode3D || strings.Join(e.Viewer.Modes, ",") != "3d,ar" || !e.Viewer.AR.QuickLook || !e.Viewer.AR.SceneViewer {
		t.Fatalf("viewer = %+v", e.Viewer)
	}
	// BUG-0624: a shop that picked no colour gets no accent (neutral ink), never owlXR indigo
	if e.Viewer.Theme.Primary != "" || e.Viewer.Theme.CTALabel != "Order now" || !e.Viewer.Theme.AutoRotate {
		t.Fatalf("theme = %+v", e.Viewer.Theme)
	}
	for _, a := range e.Assets {
		if a.URL == "" || a.ID == uuid.Nil || a.SizeBytes == nil {
			t.Errorf("public asset incomplete: %+v", a)
		}
	}

	// the order button: owletly checkout issued a single-use cart link of this product for this customer
	if !e.Checkout.Available || e.Checkout.URL == nil || *e.Checkout.URL != "https://shop.example.test/o/cart-token-1" || e.Checkout.Label != "Order now" {
		t.Fatalf("checkout = %+v", e.Checkout)
	}
	in := h.links.last()
	if in.Purpose != contracts.LinkCheckout || in.ContactID == nil || *in.ContactID != c.ID || in.Channel != contracts.ChannelWeb ||
		in.ConversationID != "try:"+l.ID.String() || len(in.Cart) != 1 || in.Cart[0].ProductID != h.hoodie.ID || in.Cart[0].Qty.String() != qty.Int(1).String() || in.TTL != 24*time.Hour {
		t.Fatalf("cart link input = %+v", in)
	}
	// a reload within minutes shares the cart link instead of minting another
	e2 := testkit.StatusJSON[try.Experience](t, h.experience(t, l.Token), 200)
	if e2.Checkout.URL == nil || *e2.Checkout.URL != *e.Checkout.URL || h.links.count() != 1 {
		t.Fatalf("reload minted another cart link: %d issued, url %v", h.links.count(), e2.Checkout.URL)
	}
	// loading the page records nothing by itself (the page reports a view event)
	if n := h.queryInt(t, `SELECT count(*) FROM try.sessions`); n != 0 {
		t.Fatalf("GET created %d sessions", n)
	}
}

func TestExperienceFlagsAndKinds(t *testing.T) {
	h := setup(t)
	h.readyAsset(t, h.hoodie.ID, "glb", glbURL)
	h.readyAsset(t, h.hoodie.ID, "image360", spinURL)
	h.readyAsset(t, h.hoodie.ID, "face_overlay", "https://cdn.dhakathreads.test/face/glasses.png")
	h.readyAsset(t, h.hoodie.ID, "wrist_overlay", "https://cdn.dhakathreads.test/wrist/watch.png")
	l := h.shareLink(t, h.hoodie.ID, nil)
	get := func() try.Experience { return testkit.StatusJSON[try.Experience](t, h.experience(t, l.Token), 200) }

	if e := get(); strings.Join(assetKinds(e), ",") != "glb,image360" {
		t.Fatalf("default: %v", assetKinds(e))
	}
	// horizon flag on: overlays are served, in their own modes
	h.flag(t, "try.face_ar", true)
	e := get()
	if strings.Join(assetKinds(e), ",") != "glb,image360,face_overlay,wrist_overlay" || strings.Join(e.Viewer.Modes, ",") != "3d,360,ar,face_tryon,wrist_tryon" {
		t.Fatalf("face_ar on: %v / %v", assetKinds(e), e.Viewer.Modes)
	}
	// a kind switched off in settings is hidden (and not created) even though its rows remain
	h.set(t, map[string]any{"enabled_kinds": []any{"glb", "face_overlay"}})
	if e := get(); strings.Join(assetKinds(e), ",") != "glb,face_overlay" {
		t.Fatalf("enabled_kinds: %v", assetKinds(e))
	}
	// 3D viewer flag off: only the overlays are left
	h.flag(t, try.FlagViewer3D, false)
	e = get()
	if strings.Join(assetKinds(e), ",") != "face_overlay" || e.State != try.StateReady || e.Product == nil {
		t.Fatalf("viewer_3d off: %v state %s", assetKinds(e), e.State)
	}
	h.flag(t, "try.face_ar", false)
	e = get()
	if e.State != try.StateNoAssets || len(e.Assets) != 0 || e.Viewer.DefaultMode != "" || e.Viewer.Modes == nil || e.Product == nil || !e.Checkout.Available {
		t.Fatalf("nothing viewable: the page still shows the product and the order button: %+v", e)
	}
	// failed and processing assets are never served
	h.flag(t, try.FlagViewer3D, true)
	h.set(t, map[string]any{"enabled_kinds": []any{"glb", "usdz", "image360", "face_overlay", "wrist_overlay", "ear_overlay"}})
	bad := h.createAsset(t, h.hoodie.ID, "usdz", usdzURL)
	if e := get(); strings.Contains(strings.Join(assetKinds(e), ","), "usdz") {
		t.Fatalf("a processing asset was served: %v (asset %s)", assetKinds(e), bad.Status)
	}
}

func TestExperiencePrices(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)
	get := func() try.Experience { return testkit.StatusJSON[try.Experience](t, h.experience(t, l.Token), 200) }

	// event overlay: shown as a sale with its explanation
	until := h.env.Clock.Now().Add(72 * time.Hour)
	h.cat.SetQuote(h.hoodie.ID, contracts.Quote{Price: money.BDT(160000), ListPrice: money.BDT(189000), Rule: "event:eid_2027", Available: true,
		Detail: "Eid ul-Fitr 2027: 15% off", EventName: "Eid ul-Fitr", ValidUntil: &until})
	e := get()
	pr := e.Product.Price
	if pr == nil || pr.AmountMinor != 160000 || pr.ListMinor != 189000 || !pr.OnSale || pr.Rule != "event:eid_2027" || pr.EventName != "Eid ul-Fitr" || pr.Detail == "" || pr.ValidUntil == nil {
		t.Fatalf("sale price = %+v", pr)
	}
	// pre-order: sellable, flagged
	h.cat.SetQuote(h.hoodie.ID, contracts.Quote{Price: money.BDT(189000), Rule: "pre_order", Available: false, PreOrder: true})
	e = get()
	if !e.Product.Available || e.Product.Price == nil || !e.Product.Price.PreOrder || e.Product.Price.ListMinor != 189000 || !e.Checkout.Available {
		t.Fatalf("pre-order = %+v / %+v", e.Product, e.Checkout)
	}
	// hidden off-season: the page still opens, the order button does not
	h.cat.SetQuote(h.hoodie.ID, contracts.Quote{Price: money.BDT(189000), Rule: "off_season", Available: false})
	e = get()
	if e.Product.Available || e.Checkout.Available || e.Checkout.Reason != "not_sellable" || e.State == try.StateUnavailable {
		t.Fatalf("off-season = %+v / %+v", e.Product, e.Checkout)
	}
	// the quote service failing must not take the page down
	h.cat.quoteErr = errors.New("stock timed out")
	e = get()
	if e.Product == nil || !e.Product.Available || e.Product.Price != nil || !e.Checkout.Available {
		t.Fatalf("quote failure = %+v / %+v", e.Product, e.Checkout)
	}
	h.cat.quoteErr = nil
	// the theme can hide prices
	h.cat.SetQuote(h.hoodie.ID, contracts.Quote{Price: money.BDT(189000), Rule: "base", Available: true})
	h.set(t, map[string]any{"viewer_theme": map[string]any{"show_price": false, "brand_name": "Dhaka Threads", "primary": "#112233"}})
	e = get()
	if e.Product.Price != nil || e.Viewer.Theme.BrandName != "Dhaka Threads" || e.Viewer.Theme.Primary != "#112233" || e.Viewer.Theme.CTALabel != "Order now" {
		t.Fatalf("theme = %+v price %+v (a partial theme must merge into the defaults)", e.Viewer.Theme, e.Product.Price)
	}
}

func TestExperienceProductGone(t *testing.T) {
	h := setup(t)
	h.readyAsset(t, h.hoodie.ID, "glb", glbURL)
	l := h.shareLink(t, h.hoodie.ID, nil)

	h.cat.archive(h.hoodie.ID)
	e := testkit.StatusJSON[try.Experience](t, h.experience(t, l.Token), 200)
	if e.State != try.StateUnavailable || len(e.Assets) != 0 || e.Product == nil || e.Product.Active || e.Product.Price != nil || e.Checkout.Available || e.Checkout.Reason != "not_sellable" {
		t.Fatalf("archived product = %+v", e)
	}
	h.cat.remove(h.hoodie.ID)
	e = testkit.StatusJSON[try.Experience](t, h.experience(t, l.Token), 200)
	if e.State != try.StateUnavailable || e.Product != nil || e.Checkout.Available {
		t.Fatalf("deleted product = %+v", e)
	}
	if h.links.count() != 0 {
		t.Fatalf("a cart link was issued for a product that is gone")
	}
}

func TestExperienceCheckoutVariants(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)

	// button switched off
	h.set(t, map[string]any{"cta_enabled": false})
	e := testkit.StatusJSON[try.Experience](t, h.experience(t, l.Token), 200)
	if e.Checkout.Available || e.Checkout.Reason != "disabled" || e.Checkout.URL != nil {
		t.Fatalf("cta off = %+v", e.Checkout)
	}
	// prefetch off: available, no url; the page calls POST .../checkout when tapped
	h.set(t, map[string]any{"cta_enabled": true, "cta_prefetch": false, "cta_link_ttl_hours": 6})
	e = testkit.StatusJSON[try.Experience](t, h.experience(t, l.Token), 200)
	if !e.Checkout.Available || e.Checkout.URL != nil || h.links.count() != 0 {
		t.Fatalf("prefetch off = %+v (issued %d)", e.Checkout, h.links.count())
	}
	res := testkit.StatusJSON[try.CheckoutResult](t, h.pub(t, "POST", "/experiences/"+l.Token+"/checkout", nil, "User-Agent", uaIPhone), 200)
	if res.URL != "https://shop.example.test/o/cart-token-1" || res.SessionID == nil || h.links.last().TTL != 6*time.Hour {
		t.Fatalf("checkout = %+v ttl %v", res, h.links.last().TTL)
	}
	// checkout failing on prefetch degrades to "unavailable", it does not break the page
	h.set(t, map[string]any{"cta_prefetch": true})
	h.links.err = errors.New("checkout is down")
	e = testkit.StatusJSON[try.Experience](t, h.experience(t, l.Token), 200)
	if e.Checkout.Available || e.Checkout.Reason != "links_unavailable" || e.State != try.StateNoAssets {
		t.Fatalf("checkout down = %+v state %s", e.Checkout, e.State)
	}
}

func TestExperienceWithoutCheckoutModule(t *testing.T) {
	h := &harness{cat: newFakeCatalog(), crm: newFakeContacts(), prober: newFakeProber()}
	h.env = testkit.New(t, try.NewWithProber(h.prober))
	h.tenant = h.env.Tenant
	h.hoodie = h.cat.add("DT-HOOD-001", "Fleece Hoodie", 189000)
	ports.Replace[contracts.Catalog](h.env.Deps.Ports, h.cat)

	l := h.shareLink(t, h.hoodie.ID, nil)
	e := testkit.StatusJSON[try.Experience](t, h.experience(t, l.Token), 200)
	if e.Checkout.Available || e.Checkout.Reason != "links_unavailable" {
		t.Fatalf("no checkout module = %+v", e.Checkout)
	}
	testkit.Problem(t, h.pub(t, "POST", "/experiences/"+l.Token+"/checkout", nil, "User-Agent", uaIPhone), 503, "checkout_unavailable")
	// the CTA tap was still counted
	if n := h.queryInt(t, `SELECT coalesce(sum(cta_clicks),0)::int FROM try.sessions`); n != 1 {
		t.Fatalf("cta clicks = %d, want 1", n)
	}
	// and the module reports degraded health honestly when the catalog is missing
}

func TestExperienceBadTokens(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, map[string]any{"ttl_hours": 2})
	flip := func(s string, i int) string {
		b := []byte(s)
		if b[i] == 'A' {
			b[i] = 'B'
		} else {
			b[i] = 'A'
		}
		return string(b)
	}
	for name, tok := range map[string]string{
		"garbage":      "not-a-token",
		"empty":        "x",
		"uuid":         uuid.NewString(),
		"tampered":     flip(l.Token, 40),
		"tampered mac": flip(l.Token, 65),
		"truncated":    l.Token[:70],
		"extended":     l.Token + "A",
	} {
		for _, path := range []string{"", "/events", "/checkout"} {
			method, body := "GET", any(nil)
			switch path {
			case "/events":
				method, body = "POST", map[string]any{"type": "view"}
			case "/checkout":
				method = "POST"
			}
			rec := h.pub(t, method, "/experiences/"+tok+path, body)
			if rec.Code != 404 || testkit.ProblemCode(rec) != "link_not_found" {
				t.Errorf("%s %s%s -> %d %s, want 404 link_not_found", method, name, path, rec.Code, testkit.ProblemCode(rec))
			}
		}
	}
	// a link that is gone from the table (purged) is not found, even though its token still verifies
	h.advance(3 * time.Hour)
	testkit.Problem(t, h.experience(t, l.Token), 404, "link_expired")
	h.advance(60 * 24 * time.Hour)
	h.env.RunJobs(t, try.JobMaintenance)
	testkit.Problem(t, h.experience(t, l.Token), 404, "link_expired") // the token's own expiry answers first
	// a revoked link that was purged: the token still verifies, but there is no row behind it
	l2 := h.shareLink(t, h.hoodie.ID, nil)
	testkit.Status(t, h.api(t, "admin", "POST", "/share-links/"+l2.ID.String()+"/revoke", nil), 200)
	h.advance(time.Second)
	h.action(t, "try.purge_expired_links", map[string]any{"older_than_days": 0}, true)
	testkit.Problem(t, h.experience(t, l2.Token), 404, "link_not_found")
}

func TestExperienceModuleGuards(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)
	ctx := context.Background()
	tn := h.env.Deps.Platform.Tenancy

	if err := tn.SetModuleEnabled(ctx, h.tenant, "try", false, "test"); err != nil {
		t.Fatal(err)
	}
	tn.Invalidate()
	testkit.Problem(t, h.experience(t, l.Token), 403, "module_disabled")
	testkit.Problem(t, h.pub(t, "POST", "/experiences/"+l.Token+"/events", map[string]any{"type": "view"}), 403, "module_disabled")
	if err := tn.SetModuleEnabled(ctx, h.tenant, "try", true, "test"); err != nil {
		t.Fatal(err)
	}
	tn.Invalidate()
	testkit.Status(t, h.experience(t, l.Token), 200)

	if _, err := tn.Kill(ctx, "try", &h.tenant, "incident", "test"); err != nil {
		t.Fatal(err)
	}
	tn.Invalidate()
	testkit.Problem(t, h.experience(t, l.Token), 503, "module_killed")
	if _, err := tn.Revive(ctx, "try", &h.tenant); err != nil {
		t.Fatal(err)
	}
	tn.Invalidate()
	testkit.Status(t, h.experience(t, l.Token), 200)
}
