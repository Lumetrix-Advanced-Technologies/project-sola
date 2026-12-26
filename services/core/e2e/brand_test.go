package e2e

import (
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"regexp"
	"strings"
	"testing"
)

// Scenario — the Owletly rebrand as people meet it (founders 2026-12-03, D-661..D-664; Owletly's role D-587).
//
//	product_family            every module a workspace sees belongs to its product of the family (D-662): owlERP
//	                          (books, stock, shield, pulse), owlKEEPER (crm, sales, closer, checkout, play), owlLIVE (live),
//	                          owlXR (try), owlEDU (edu) and the owletly parent (identity, ops, payments, billing), in the
//	                          product's colour; no module carries the retired name
//	problems_are_owletly      error answers carry urn:owletly:problem:<code> (also checked by every Problem assertion)
//	shopper_page_names_shop   a shopper's checkout page presents the business owner as the seller and never
//	                          names owletly, in any casing; the "Powered by Owletly" footer is on by default and the owner of a paid plan can turn it
//	                          off (a viewer cannot; operator-only keys stay operator-only)
//	agent_speaks_for_the_shop the AI shopkeeper greets the shopper in the shop's name (no "Ltd.." after a name that
//	                          ends in a full stop) and never introduces itself as owletly, in any casing
//
// oldBrand is the retired product name, spelled in parts so the repository itself never names it (D-738).
const oldBrand = "s" + "ola"

func TestOwletlyBrand(t *testing.T) {
	e := E2E(t)

	t.Run("product_family", func(t *testing.T) {
		want := map[string]struct{ product, color string }{
			"books": {"erp", "#228041"}, "stock": {"erp", "#228041"}, "shield": {"erp", "#228041"}, "pulse": {"erp", "#228041"},
			"crm": {"keeper", "#239588"}, "sales": {"keeper", "#239588"}, "closer": {"keeper", "#239588"}, "checkout": {"keeper", "#239588"},
			"play": {"keeper", "#239588"}, "live": {"live", "#2450D3"}, "try": {"xr", "#5048E0"}, "edu": {"edu", "#1D85C4"},
			"identity": {"owletly", "#0E2E32"}, "ops": {"owletly", "#0E2E32"}, "payments": {"owletly", "#0E2E32"}, "billing": {"owletly", "#0E2E32"},
			"connect": {"owletly", "#0E2E32"}, // owletly connect, Apps & channels (ADR-0025, 2026-12-04)
			"notify":  {"owletly", "#0E2E32"}, // Owletly's own email, SMS and feedback (P2-12, A-19, 2026-12-07)
			"pos":     {"erp", "#228041"},     // owlERP POS, the counter (public beta track B3, ADR-0029, 2026-12-25)
		}
		me := e.Owner.Get(t, "/v1/identity/me").Expect(t, 200)
		seen := map[string]bool{}
		for _, m := range me.J.Get("modules").Arr() {
			id, name := m.Get("id").Str(), m.Get("name").Str()
			seen[id] = true
			Soft(t, me, !strings.Contains(strings.ToLower(name), oldBrand), "module %s is still named %q", id, name)
			w, ok := want[id]
			if !ok {
				t.Errorf("module %s is not in the product map (D-662): %s", id, m)
				continue
			}
			SoftEq(t, me, "product of module "+id, m.Get("product").Str(), w.product)
			SoftEq(t, me, "colour of module "+id, strings.ToUpper(m.Get("color").Str()), w.color)
			// B-01 (founders, 2026-12-07): "Owletly" in running text and names; the product families keep their marks
			prefix := map[string]string{"erp": "owlERP", "keeper": "owlKEEPER", "live": "owlLIVE", "xr": "owlXR", "edu": "owlEDU", "owletly": "Owletly"}[w.product]
			Soft(t, me, strings.HasPrefix(name, prefix), "module %s is named %q: want the %s family name", id, name, prefix)
		}
		for id := range want {
			Soft(t, me, seen[id], "module %s is missing from the workspace's module list", id)
		}
		Soft(t, me, !strings.Contains(strings.ToLower(me.J.Get("tenant").String()), oldBrand), "the workspace profile mentions the retired name: %s", me.J.Get("tenant"))
	})

	t.Run("problems_are_owletly", func(t *testing.T) {
		for _, r := range []*Res{
			e.Owner.Get(t, "/v1/no-such-route"),
			e.Public.Get(t, "/v1/edu/courses"),
			e.Owner.Get(t, "/ops/v1/edu/courses"),
			e.Owner.Post(t, "/v1/edu/courses", map[string]any{}),
			e.Public.Get(t, "/public/v1/checkout/links/not-a-token"),
			e.Public.Post(t, "/public/v1/identity/auth/login", map[string]any{"email": "nobody@e2e.owletly.test", "password": "wrong-password"}),
		} {
			Check(t, r, r.Status >= 400, "expected an error answer")
			Eq(t, r, "problem type", r.J.Get("type").Str(), "urn:owletly:problem:"+r.J.Get("code").Str())
			Check(t, r, !strings.Contains(strings.ToLower(string(r.Body)), oldBrand), "an error answer mentions the retired name")
		}
	})

	t.Run("shopper_page_names_shop", func(t *testing.T) {
		w := e.NewWorkspace(t, "BD", "Brand")
		shop := "E2E Brand " + e.RunID // the tenant name NewWorkspace gave it
		pid := w.Product(t, e, 120000, 60000, 3, "")
		token := w.Link(t, pid, 1)
		page := e.Public.Get(t, "/public/v1/checkout/links/"+token).Expect(t, 200)
		Eq(t, page, "the seller on the shopper's page", page.J.Get("merchant.name").Str(), shop)
		Eq(t, page, "\"Powered by Owletly\" on by default", page.J.Get("merchant.show_powered_by").Bool(), true)
		Check(t, page, noVendorName(page.Body), "the shopper's page names the vendor (D-587: the shop is the seller)")

		// a viewer cannot change it; operator-owned keys stay operator-only; the owner of a paid plan turns the footer off
		inv := w.Owner.Post(t, "/v1/identity/users", map[string]any{"email": "viewer-" + w.Slug + "@e2e.owletly.test", "roles": []string{"viewer"},
			"password": "e2e-only-" + w.Slug}).Expect(t, 201)
		Check(t, inv, inv.J.Get("created").Bool(), "the viewer was not created")
		vc, _, err := e.loginTo("brand-viewer", "viewer-"+w.Slug+"@e2e.owletly.test", "e2e-only-"+w.Slug, w.Slug)
		must.NoErr(t, err)
		vc.Put(t, "/v1/checkout/settings", map[string]any{"show_powered_by": false}).Expect(t, 403)
		w.Owner.Put(t, "/v1/checkout/settings", map[string]any{"merchant_name": "Someone Else"}).Problem(t, 403, "setting_operator_only")
		// B-08 (founders, 2026-12-07): only a paid plan may hide it — the trial cannot; on a paid plan the owner can
		w.Owner.Put(t, "/v1/checkout/settings", map[string]any{"show_powered_by": false}).Problem(t, 403, "paid_plan_required")
		e.OpsAction(t, "billing", "billing.set_plan", w.ID, map[string]any{"plan_code": "growth", "reason": "e2e: a paid plan hides the footer"})
		off := w.Owner.Put(t, "/v1/checkout/settings", map[string]any{"show_powered_by": false}).Expect(t, 200)
		Eq(t, off, "the owner's footer setting", off.J.Get("settings.show_powered_by").Bool(), false)
		page = e.Public.Get(t, "/public/v1/checkout/links/"+token).Expect(t, 200)
		Eq(t, page, "the footer after the owner turned it off", page.J.Get("merchant.show_powered_by").Bool(), false)
		Eq(t, page, "the seller is unchanged", page.J.Get("merchant.name").Str(), shop)

		// the order the shopper places: its public status page names nobody but the shop either
		sub := e.Submit(t, token, SubmitBody(NewCustomer("Brand "+e.RunID, 3), []Line{{pid, 1}}, "cod", ""))
		st := sub.J.Get("public_status_token").Str()
		Check(t, sub, st != "", "the order has no public status page")
		ps := e.Public.Get(t, "/public/v1/checkout/orders/"+st+"/status").Expect(t, 200)
		Check(t, ps, noVendorName(ps.Body), "the shopper's order status page names the vendor")
	})

	t.Run("agent_speaks_for_the_shop", func(t *testing.T) {
		shop := e.Owner.Get(t, "/v1/identity/me").Expect(t, 200).J.Get("tenant.name").Str()
		user := e.Uniq("psid-brand")
		var all []string
		for _, msg := range []string{"hello", "apni ke? kon company theke bolchen?", "assalamu alaikum, ami kar sathe kotha bolchi?"} {
			r := e.Chat(t, user, "Brand "+e.RunID, msg)
			txt := replyText(r)
			all = append(all, txt)
			Check(t, r, noVendorName([]byte(urlRe.ReplaceAllString(txt, ""))), "the shop's agent speaks as the vendor: %q", txt)
			// the demo shop is "Dhaka Threads Ltd.": its name must not get a second full stop ("Ltd..")
			Soft(t, r, !strings.Contains(txt, ".."), "the agent's reply doubles a full stop: %q", txt)
		}
		Check(t, nil, strings.Contains(strings.Join(all, "\n"), strings.TrimSuffix(shop, ".")), "the agent never names the shop %q: %q", shop, all)
	})
}

var urlRe = regexp.MustCompile(`https?://\S+`)

// noVendorName reports whether a shopper-facing text never names owletly, in any casing (D-587: shoppers meet the shop;
// the optional footer is a flag the page renders, not text in the answer).
func noVendorName(b []byte) bool {
	s := strings.ToLower(string(b))
	return !strings.Contains(s, "owletly")
}
