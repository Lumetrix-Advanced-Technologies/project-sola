package checkout_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func fieldCodes(rec *httptest.ResponseRecorder) map[string]string {
	var p struct {
		Errors []struct{ Field, Code string } `json:"errors"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	out := map[string]string{}
	for _, e := range p.Errors {
		out[e.Field] = e.Code
	}
	return out
}

// lastPayload is the newest submission's dispute record and phone fingerprint ("" when no phone was given).
func (h *harness) lastPayload(t *testing.T) string {
	t.Helper()
	var payload, hmac string
	err := h.env.DB.InTenantReadTx(context.Background(), h.tenant, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT payload::text, coalesce(phone_hmac, '') FROM checkout.submissions
			ORDER BY submitted_at DESC, id DESC LIMIT 1`).Scan(&payload, &hmac)
	})
	must.NoErr(t, err)
	return payload + " phone_hmac=" + hmac
}

// auSubmit is an Australian shopper's submit: an international address and no phone.
func auSubmit() map[string]any {
	return map[string]any{"name": "Olivia Brown", "payment_method": "cod",
		"address": map[string]any{"line1": "1 George Street", "line2": "Level 3", "city": "Sydney", "region": "nsw", "post_code": "2000"}}
}

// setupAU is an Australian workspace (INTL pack) whose merchant ships for 9.95 per order to Australia and New Zealand,
// with pickup; Stripe is not onboarded yet, so the page falls back to cash on delivery (as TestPaymentChoices…).
func setupAU(t *testing.T) (*onlineHarness, *fakeShipping) {
	t.Helper()
	h := setupOnline(t, stripeStatus(true, false))
	h.inCountry("AU")
	flat := int64(995)
	h.ord.flatRate = &flat
	sh := &fakeShipping{pol: contracts.ShippingPolicy{Model: "merchant_shipping", Country: "AU", Currency: "AUD",
		FlatRate: money.New(995, "AUD"), FreeOver: money.New(20000, "AUD"), Pickup: true, PickupInstructions: "Shop 3, 10 King St",
		ShipTo: []string{"AU", "NZ"}}}
	ports.Replace[contracts.Shipping](h.env.Deps.Ports, sh)
	return h, sh
}

// BUG-0490 (founders' default of 2026-12-18, D-1097: built behind the country pack). An Australian checkout no longer
// lists Bangladesh's districts or prices the Dhaka zones: it asks for an international address validated with
// Australia's rules (state, 4-digit postcode), an optional phone, and offers the merchant's own shipping — a flat
// rate, known before any address — or pickup.
func TestInternationalCheckoutPage(t *testing.T) {
	h, _ := setupAU(t)
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	page := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if len(page.Districts) != 0 || len(page.Divisions) != 0 || page.Delivery != nil {
		t.Fatalf("an AU page lists Bangladesh's districts / Dhaka zones: %d districts, delivery %+v", len(page.Districts), page.Delivery)
	}
	f := page.AddressForm
	if f == nil || f.Model != "international" || f.Country != "AU" || f.PhoneRequired || len(f.Countries) != 2 {
		t.Fatalf("address form = %+v", f)
	}
	if au, nz := f.Countries[0], f.Countries[1]; au.Country != "AU" || !au.Known || len(au.Regions) != 8 || au.PostcodePattern != "^[0-9]{4}$" ||
		nz.Country != "NZ" || nz.Known || nz.RegionRequired {
		t.Fatalf("country rules = %+v / %+v", au, nz)
	}
	if sh := page.Shipping; sh == nil || sh.ShipMinor != 995 || !sh.Pickup || sh.PickupInstructions != "Shop 3, 10 King St" || sh.FreeOverMinor != 20000 || sh.Method != "" {
		t.Fatalf("shipping = %+v", page.Shipping)
	}

	// the quote knows the delivery without an address: the flat rate, or nothing for pickup
	q := testkit.StatusJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+tok+"/quote", map[string]any{}), 200)
	if !q.DeliveryKnown || q.Totals.DeliveryMinor != 995 || q.Totals.TotalMinor != 189000+995 || q.DeliveryMethod != "ship" || q.District != "" {
		t.Fatalf("ship quote = %+v", q)
	}
	q = testkit.StatusJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+tok+"/quote", map[string]any{"delivery_method": "pickup"}), 200)
	if !q.DeliveryKnown || q.Totals.DeliveryMinor != 0 || q.DeliveryMethod != "pickup" {
		t.Fatalf("pickup quote = %+v", q)
	}
	if call := h.ord.quoted[len(h.ord.quoted)-1]; call.In.DeliveryMethod != contracts.DeliveryPickup || call.In.ShippingAddress.District != "" {
		t.Fatalf("pickup quoted with %+v", call.In)
	}
	// a Bangladeshi district is not asked for (and not validated) on an AU page
	testkit200 := h.pub(t, "POST", "/links/"+tok+"/quote", map[string]any{"address": map[string]any{"district": "Atlantis"}})
	if testkit200.Code != 200 {
		t.Fatalf("district on an AU quote = %d %s", testkit200.Code, testkit200.Body)
	}

	// Bangladesh is unchanged: districts, Dhaka zones, a required mobile, no pickup
	h.inCountry("BD")
	_, tok = h.issue(t, h.cart(cl(h.hoodie, 1)))
	page = testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if len(page.Districts) != 64 || page.Delivery == nil || page.Shipping != nil || page.AddressForm == nil ||
		page.AddressForm.Model != "bd_district" || !page.AddressForm.PhoneRequired || len(page.AddressForm.Countries) != 0 {
		t.Fatalf("BD page = %d districts, delivery %+v, shipping %+v, form %+v", len(page.Districts), page.Delivery, page.Shipping, page.AddressForm)
	}
	if rec := h.pub(t, "POST", "/links/"+tok+"/quote", map[string]any{"delivery_method": "pickup"}); rec.Code != 400 {
		t.Fatalf("pickup in BD quote = %d %s", rec.Code, rec.Body)
	}
	rec := h.pub(t, "POST", "/links/"+tok+"/submit", with(goodSubmit(), map[string]any{"delivery_method": "pickup"}))
	if rec.Code != 400 || fieldCodes(rec)["delivery_method"] != "not_available" {
		t.Fatalf("pickup in BD submit = %d %s", rec.Code, rec.Body)
	}
}

// BUG-0490 (resumed review): the merchant's shipping is on an Australian page even while the cart cannot be priced yet.
// A cart whose line is a template (a size still to pick) has no quote until the pick, and the page had no `shipping`
// block at all, so it never offered pickup (the choice is drawn from shipping.pickup) and showed no shipping charge;
// the quote after the pick priced shipping but the page payload is not reloaded. It now carries the policy (the flat
// rate, pickup and its instructions), and the quote after the pick prices pickup as usual.
func TestInternationalPageOffersPickupBeforeAVariantIsPicked(t *testing.T) {
	h, _ := setupAU(t)
	tpl, vs := h.cat.addTemplate("AU-KURTI-030", "Cotton Kurti", 9500, "S", "M")
	_, tok := h.issue(t, h.cart(cl(tpl, 1)))
	page := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if len(page.Lines) != 1 || !page.Lines[0].VariantRequired {
		t.Fatalf("template line = %+v", page.Lines)
	}
	if sh := page.Shipping; sh == nil || !sh.Pickup || sh.PickupInstructions != "Shop 3, 10 King St" || sh.ShipMinor != 995 || sh.FreeOverMinor != 20000 ||
		sh.Currency != "AUD" || sh.Method != "" {
		t.Fatalf("shipping before the variant is picked = %+v", page.Shipping)
	}
	q := testkit.StatusJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+tok+"/quote", map[string]any{"delivery_method": "pickup",
		"lines": []any{map[string]any{"product_id": vs[1].ID, "qty": "1"}}}), 200)
	if !q.DeliveryKnown || q.DeliveryMethod != "pickup" || q.Totals.DeliveryMinor != 0 {
		t.Fatalf("pickup quote after the pick = %+v", q)
	}

	// over the free-shipping threshold, the page's own estimate is already free (the quote has the last word)
	_, tok = h.issue(t, h.cart(cl(tpl, 3)))
	if sh := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200).Shipping; sh == nil || sh.ShipMinor != 0 {
		t.Fatalf("shipping over the threshold before the pick = %+v", sh)
	}
}

// BUG-0490 (review): while sales cannot say the merchant's shipping (the workspace profile unreadable: 503
// workspace_unavailable, no longer a guessed Bangladesh policy that shipped to BD only), an Australian page ships to
// its own country without pickup: it never offers Bangladesh as the only country, and an Australian address is not
// refused as not shipped to.
func TestInternationalPageWithoutTheShippingPolicy(t *testing.T) {
	h, sh := setupAU(t)
	sh.mu.Lock()
	sh.err = apperr.Unavailable("workspace_unavailable", "the workspace's address and delivery model could not be read; try again")
	sh.mu.Unlock()
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	page := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	f := page.AddressForm
	if len(page.Districts) != 0 || page.Delivery != nil || f == nil || f.Model != "international" || f.Country != "AU" ||
		len(f.Countries) != 1 || f.Countries[0].Country != "AU" || page.Shipping == nil || page.Shipping.Pickup {
		t.Fatalf("AU page without the shipping policy: %d districts, form %+v, shipping %+v", len(page.Districts), f, page.Shipping)
	}
	testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", auSubmit()), 201)
	if a := h.ord.created[len(h.ord.created)-1].In.ShippingAddress; a.Country != "AU" || a.City != "Sydney" {
		t.Fatalf("AU order input = %+v", a)
	}
}

func TestInternationalCheckoutSubmit(t *testing.T) {
	h, sh := setupAU(t)
	post := func(body map[string]any) *httptest.ResponseRecorder {
		_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
		return h.pub(t, "POST", "/links/"+tok+"/submit", body)
	}

	// a Bangladeshi-style body is refused field by field — never "choose your district", never a required phone
	rec := post(map[string]any{"name": "Olivia Brown", "phone": "01712345678", "payment_method": "cod",
		"address": map[string]any{"line1": "House 12, Road 5", "district": "Dhaka"}})
	got := fieldCodes(rec)
	if rec.Code != 400 || got["address.city"] != "required" || got["address.region"] != "required" || got["address.post_code"] != "required" ||
		got["phone"] != "invalid_phone" || got["address.district"] != "" {
		t.Fatalf("BD body on an AU page = %d %v", rec.Code, got)
	}
	for _, c := range []struct {
		name        string
		addr        map[string]any
		field, code string
	}{
		{"3-digit postcode", map[string]any{"post_code": "200"}, "address.post_code", "invalid_postcode"},
		{"unknown state", map[string]any{"region": "Dhaka"}, "address.region", "unknown_region"},
		{"country not shipped to", map[string]any{"country": "US"}, "address.country", "not_shipped"},
	} {
		addr := map[string]any{}
		for k, v := range auSubmit()["address"].(map[string]any) {
			addr[k] = v
		}
		for k, v := range c.addr {
			addr[k] = v
		}
		rec := post(with(auSubmit(), map[string]any{"address": addr}))
		if rec.Code != 400 || fieldCodes(rec)[c.field] != c.code {
			t.Errorf("%s: %d %v", c.name, rec.Code, fieldCodes(rec))
		}
	}

	// no phone: the order is placed, shipped to the Australian address, the state stored as its code
	res := testkit.StatusJSON[checkout.SubmitResult](t, post(auSubmit()), 201)
	call := h.ord.created[len(h.ord.created)-1].In
	a := call.ShippingAddress
	if a.Country != "AU" || a.Line1 != "1 George Street" || a.Line2 != "Level 3" || a.City != "Sydney" || a.Region != "NSW" || a.PostCode != "2000" ||
		a.District != "" || call.Customer.Phone != "" || call.DeliveryMethod != contracts.DeliveryShip {
		t.Fatalf("AU order input = %+v", call)
	}
	if res.Totals.DeliveryMinor != 995 {
		t.Fatalf("AU totals = %+v", res.Totals)
	}
	// the dispute record has the city, region and country — never the street — and no phone fingerprint
	if p := h.lastPayload(t); !strings.Contains(p, `"region": "NSW"`) || strings.Contains(p, "George") || !strings.HasSuffix(p, "phone_hmac=") {
		t.Fatalf("payload = %s", h.lastPayload(t))
	}
	st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil), 200)
	if st.DeliveryMethod != "ship" || st.DeliveryCity != "Sydney" || st.DeliveryRegion != "NSW" || st.DeliveryCountry != "AU" || st.DeliveryDistrict != "" {
		t.Fatalf("status = %+v", st)
	}

	// New Zealand is shipped to (no known rules: free-text region); a phone in the international form is kept as given
	nz := with(auSubmit(), map[string]any{"phone": "+61 412 345 678",
		"address": map[string]any{"country": "NZ", "line1": "1 Queen Street", "city": "Auckland", "post_code": "1010"}})
	testkit.StatusJSON[checkout.SubmitResult](t, post(nz), 201)
	if c := h.ord.created[len(h.ord.created)-1].In; c.Customer.Phone != "+61412345678" || c.ShippingAddress.Country != "NZ" {
		t.Fatalf("NZ order input = %+v", c)
	}

	// pickup: no address is asked for; the order is collected and free; a phone in its national form is read in the
	// workspace's country
	res = testkit.StatusJSON[checkout.SubmitResult](t, post(map[string]any{"name": "Olivia Brown", "payment_method": "cod", "delivery_method": "pickup",
		"phone": "0412 345 678"}), 201)
	if c := h.ord.created[len(h.ord.created)-1].In; c.DeliveryMethod != contracts.DeliveryPickup || !c.ShippingAddress.IsZero() ||
		res.Totals.DeliveryMinor != 0 || c.Customer.Phone != "+61412345678" {
		t.Fatalf("pickup order input = %+v (totals %+v)", c, res.Totals)
	}
	st = testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil), 200)
	if st.DeliveryMethod != "pickup" || st.DeliveryCity != "" {
		t.Fatalf("pickup status = %+v", st)
	}
	// ... unless the shop does not offer it
	sh.mu.Lock()
	sh.pol.Pickup = false
	sh.mu.Unlock()
	rec = post(map[string]any{"name": "Olivia Brown", "payment_method": "cod", "delivery_method": "pickup"})
	if rec.Code != 400 || fieldCodes(rec)["delivery_method"] != "not_available" {
		t.Fatalf("pickup switched off = %d %s", rec.Code, rec.Body)
	}
}

// A draft order of an Australian workspace confirmed through its link keeps the delivery method staff chose: a pickup
// draft is confirmed without an address; a shipped one takes the customer's international address.
func TestInternationalDraftKeepsItsDeliveryMethod(t *testing.T) {
	h, _ := setupAU(t)
	d := h.ord.addDraft("Olivia Brown", "+61412345678", contracts.OrderLineInput{ProductID: h.hoodie.ID, Qty: cl(h.hoodie, 1).Qty})
	h.ord.mu.Lock()
	o := h.ord.orders[d.ID]
	o.ShippingAddress, o.DeliveryMethod, o.Totals.Delivery = contracts.Address{}, contracts.DeliveryPickup, money.BDT(0)
	h.ord.mu.Unlock()
	_, tok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkCheckout, OrderID: &d.ID, Channel: contracts.ChannelMessenger})
	page := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if page.Shipping == nil || page.Shipping.Method != "pickup" || !page.Shipping.Pickup || page.QuoteErr != nil {
		t.Fatalf("pickup draft page: shipping %+v, problem %+v", page.Shipping, page.QuoteErr)
	}
	q := testkit.StatusJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+tok+"/quote", map[string]any{"delivery_method": "ship"}), 200)
	if q.DeliveryMethod != "pickup" || !q.DeliveryKnown {
		t.Fatalf("pickup draft quote = %+v", q)
	}
	before := len(h.ord.addrs)
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", map[string]any{}), 201)
	if res.Outcome != checkout.OutcomeUpdated || len(h.ord.addrs) != before {
		t.Fatalf("pickup draft confirm: %+v (address updates %d → %d)", res, before, len(h.ord.addrs))
	}
}

// BUG-0490: what is on file is offered only where the page can use it. An Australian page never offers a saved
// Bangladeshi address (it cannot ship under an Australian form) nor one in a country the shop does not ship to; it keeps
// a saved Australian one. And because the phone is optional outside Bangladesh, a draft order without a phone can be
// sent and confirmed through its link (in Bangladesh it still cannot: order_phone_missing).
func TestInternationalSavedDetailsAndDraftWithoutPhone(t *testing.T) {
	h, _ := setupAU(t)
	prefill := func(addr *contracts.Address) (*checkout.PublicPrefill, string) {
		t.Helper()
		ct := h.crm.add(contracts.Contact{Name: "Olivia Brown", Phone: "+61412345678", DefaultAddress: addr})
		in := h.cart(cl(h.hoodie, 1))
		in.ContactID = &ct.ID
		_, tok := h.issue(t, in)
		return testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200).Prefill, tok
	}
	if p, _ := prefill(&contracts.Address{Line1: "Flat 4B, Green Road", Area: "Farmgate", District: "Dhaka"}); p == nil || p.HasAddress || p.Address != nil || !p.HasPhone {
		t.Fatalf("a saved Bangladeshi address on an AU page: %+v", p)
	}
	if p, _ := prefill(&contracts.Address{Line1: "1 Main St", City: "Springfield", PostCode: "62701", Country: "US"}); p == nil || p.HasAddress {
		t.Fatalf("a saved address in a country not shipped to: %+v", p)
	}
	p, tok := prefill(&contracts.Address{Line1: "5 Pitt Street", City: "Sydney", Region: "NSW", PostCode: "2000", Country: "AU"})
	if p == nil || !p.HasAddress || p.Address == nil || p.Address.City != "Sydney" || p.Address.Region != "NSW" || p.Address.Country != "AU" ||
		strings.Contains(p.Address.Line1Hint, "Pitt") {
		t.Fatalf("a saved Australian address: %+v", p)
	}
	testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", map[string]any{"payment_method": "cod"}), 201)
	if c := h.ord.created[len(h.ord.created)-1].In; c.ShippingAddress.Line1 != "5 Pitt Street" || c.ShippingAddress.Country != "AU" || c.Customer.Phone != "+61412345678" {
		t.Fatalf("kept saved details = %+v", c)
	}

	// a draft without a phone: sent by staff, shown without a problem, confirmed with the shopper's Australian address
	d := h.ord.addDraft("Olivia Brown", "", contracts.OrderLineInput{ProductID: h.hoodie.ID, Qty: cl(h.hoodie, 1).Qty})
	if rec := h.api(t, "sales", "POST", "/links", map[string]any{"order_id": d.ID}); rec.Code != 201 {
		t.Fatalf("staff link for a phone-less AU draft: %d %s", rec.Code, rec.Body)
	}
	_, tok = h.issue(t, contracts.LinkInput{Purpose: contracts.LinkCheckout, OrderID: &d.ID, Channel: contracts.ChannelMessenger})
	page := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if page.QuoteErr != nil || page.Shipping == nil || page.Prefill == nil || page.Prefill.HasAddress {
		t.Fatalf("phone-less AU draft page: problem %+v, shipping %+v, prefill %+v", page.QuoteErr, page.Shipping, page.Prefill)
	}
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", auSubmit()), 201)
	if res.Outcome != checkout.OutcomeUpdated || h.ord.addrs[len(h.ord.addrs)-1].Addr.City != "Sydney" {
		t.Fatalf("phone-less AU draft confirm: %+v (address %+v)", res, h.ord.addrs[len(h.ord.addrs)-1])
	}

	// Bangladesh: a draft without a phone still cannot be sent or confirmed
	h.inCountry("BD")
	d = h.ord.addDraft("Nusrat Jahan", "", contracts.OrderLineInput{ProductID: h.hoodie.ID, Qty: cl(h.hoodie, 1).Qty})
	if rec := h.api(t, "sales", "POST", "/links", map[string]any{"order_id": d.ID}); rec.Code != 422 || code(rec) != "order_phone_missing" {
		t.Fatalf("staff link for a phone-less BD draft: %d %s", rec.Code, rec.Body)
	}
	_, tok = h.issue(t, contracts.LinkInput{Purpose: contracts.LinkCheckout, OrderID: &d.ID, Channel: contracts.ChannelMessenger})
	if page := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200); page.QuoteErr == nil || page.QuoteErr.Code != "order_phone_missing" {
		t.Fatalf("phone-less BD draft page: %+v", page.QuoteErr)
	}
}
