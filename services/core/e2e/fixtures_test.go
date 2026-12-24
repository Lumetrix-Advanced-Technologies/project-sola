package e2e

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------------------------------------
// Catalog and stock
// ---------------------------------------------------------------------------------------------------------

// Product is a catalog product created for one scenario.
type Product struct {
	ID        string
	SKU       string
	Code      string
	Name      string
	ListPrice int64
	Cost      int64
}

// ProductSpec describes a product to create. Every product gets a unique SKU and chat/live code.
type ProductSpec struct {
	Label     string
	ListPrice int64
	Cost      int64
	Qty       int    // received into the default warehouse at Cost (0 = no stock)
	OffSeason bool   // seasonal product whose season is NOT now (Asia/Dhaka), sold at OffSeasonPrice
	OffPrice  int64  // off_season_price_minor (OffSeason only)
	Category  string // optional category id
}

var dhaka = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Dhaka"); err == nil {
		return l
	}
	return time.FixedZone("Asia/Dhaka", 6*3600)
}()

// NewProduct creates a stockable product (unique SKU, code "Z<letter><4 digits>") and receives Qty units.
func (e *Env) NewProduct(t *testing.T, sp ProductSpec) Product {
	t.Helper()
	if sp.ListPrice == 0 {
		sp.ListPrice = 150000
	}
	if sp.Cost == 0 {
		sp.Cost = sp.ListPrice / 2
	}
	var r *Res
	var p Product
	for attempt := 0; attempt < 5; attempt++ {
		code := fmt.Sprintf("Z%c%04d", 'A'+rune(randInt(26)), randInt(10000))
		p = Product{SKU: "E2E-" + strings.ToUpper(e.Uniq("P")), Code: code, ListPrice: sp.ListPrice, Cost: sp.Cost,
			Name: fmt.Sprintf("E2E %s %s", sp.Label, code)}
		body := map[string]any{"sku": p.SKU, "name": p.Name, "list_price_minor": sp.ListPrice, "cost_minor": sp.Cost,
			"codes": []string{code}, "description": "created by the E2E suite run " + e.RunID}
		if sp.Category != "" {
			body["category_id"] = sp.Category
		}
		if sp.OffSeason {
			m := int(time.Now().In(dhaka).Month())
			body["is_seasonal"] = true
			body["active_months"] = []int{(m+4)%12 + 1, (m+5)%12 + 1} // 5 and 6 months away: never now
			body["off_season_behavior"] = "off_season_price"
			body["off_season_price_minor"] = sp.OffPrice
		}
		r = e.Owner.Post(t, "/v1/stock/products", body)
		if r.Status == 409 { // code_taken / sku_taken by an earlier run: pick another code
			continue
		}
		r.Expect(t, 201)
		break
	}
	r.Expect(t, 201)
	p.ID = r.J.Get("id").Str()
	if os.Getenv("OWLETLY_E2E_KEEP_DATA") != "1" {
		// Archive the product when the scenario is over so runs do not pile up in the demo tenant's catalog (its
		// orders, entries and stock history stay; archiving frees the code).
		t.Cleanup(func() { e.Owner.call(http.MethodDelete, "/v1/stock/products/"+p.ID, nil, nil) })
	}
	if sp.Qty > 0 {
		e.Receive(t, p, sp.Qty)
	}
	return p
}

// Receive books a receipt of qty units into the default warehouse at the product's cost.
func (e *Env) Receive(t *testing.T, p Product, qty int) {
	t.Helper()
	e.Owner.Post(t, "/v1/stock/moves", map[string]any{"kind": "receipt", "ref": e.Uniq("e2e-receipt"),
		"lines": []map[string]any{{"product_id": p.ID, "qty": fmt.Sprint(qty), "warehouse_id": e.Warehouse, "unit_cost_minor": p.Cost}}}).Expect(t, 201)
}

// DefaultWarehouse returns the id of the default warehouse of c's workspace. stock provisions it from the workspace's
// tenant-created event, so right after a sign-up (and while owletly-core's consumers start) the list can still be
// empty: a fresh workspace's warehouse is always awaited, never read once (BUG-0965).
func (e *Env) DefaultWarehouse(t *testing.T, c *Client) string {
	t.Helper()
	var id string
	e.Eventually(t, "the workspace's default warehouse (provisioned by stock after sign-up)", func() (*Res, bool) {
		r := c.Get(t, "/v1/stock/warehouses").Expect(t, 200)
		ws := r.J.Get("data")
		if w, ok := ws.Find(func(w J) bool { return w.Get("is_default").Bool() }); ok {
			id = w.Get("id").Str()
		} else if all := ws.Arr(); len(all) == 1 {
			id = all[0].Get("id").Str()
		}
		return r, id != ""
	})
	return id
}

// StockLevel is a product's position in the default warehouse.
type StockLevel struct{ OnHand, Reserved, Available int64 }

// Stock reads a product's stock in the default warehouse.
func (e *Env) Stock(t *testing.T, productID string) (StockLevel, *Res) {
	t.Helper()
	r := e.Owner.Get(t, "/v1/stock/products/"+productID+"/stock").Expect(t, 200)
	var s StockLevel
	for _, w := range r.J.Get("stock").Arr() {
		if w.Get("warehouse_id").Str() == e.Warehouse {
			s = StockLevel{OnHand: w.Get("on_hand").Int(), Reserved: w.Get("reserved").Int(), Available: w.Get("available").Int()}
		}
	}
	return s, r
}

// WaitStock waits until the product's default-warehouse stock satisfies pred.
func (e *Env) WaitStock(t *testing.T, productID, what string, pred func(StockLevel) bool) StockLevel {
	t.Helper()
	var s StockLevel
	e.Eventually(t, what, func() (*Res, bool) {
		var r *Res
		s, r = e.Stock(t, productID)
		return r, pred(s)
	})
	return s
}

// Quote is stock's price for a product now (GET /v1/stock/products/{id}/quote).
func (e *Env) Quote(t *testing.T, productID string) (price int64, rule string, r *Res) {
	t.Helper()
	r = e.Owner.Get(t, "/v1/stock/products/"+productID+"/quote").Expect(t, 200)
	return r.J.Get("price.minor").Int(), r.J.Get("rule").Str(), r
}

// NewPriceEvent creates a product-scoped flash price event (percent off) active from an hour ago to tomorrow.
func (e *Env) NewPriceEvent(t *testing.T, productID string, percentOffBPS int) *Res {
	t.Helper()
	now := time.Now().UTC()
	return e.Owner.Post(t, "/v1/stock/price-events", map[string]any{
		"code": strings.ReplaceAll(e.Uniq("e2e"), "-", ""), "name": "E2E flash " + e.RunID, "kind": "flash",
		"starts_at": now.Add(-time.Hour).Format(time.RFC3339), "ends_at": now.Add(24 * time.Hour).Format(time.RFC3339),
		"percent_off_bps": percentOffBPS, "scope": "product", "product_id": productID, "priority": 5,
	}).Expect(t, 201)
}

// ---------------------------------------------------------------------------------------------------------
// Checkout (customer side)
// ---------------------------------------------------------------------------------------------------------

// Customer is who fills in the public checkout page. A Bangladeshi page asks for Line1, Area and District and a
// mobile; a page outside Bangladesh (BUG-0490) for the international address (Country, Line1, Line2, City, Region,
// PostCode) and an optional phone in any form.
type Customer struct {
	Name     string
	Phone    string // local 01XXXXXXXXX in Bangladesh; "" = none (optional outside Bangladesh)
	Line1    string
	Area     string
	District string
	// international address (outside Bangladesh)
	Country  string
	Line2    string
	City     string
	Region   string
	PostCode string
}

// NewCustomer returns a Dhaka customer with a fresh phone ending in lastDigit.
func NewCustomer(name string, lastDigit int) Customer {
	return Customer{Name: name, Phone: Phone(lastDigit), Line1: "House 12, Road 5", Area: "Dhanmondi", District: "Dhaka"}
}

// SydneyCustomer returns an Australian shopper (an international address in New South Wales) without a phone.
func SydneyCustomer(name string) Customer {
	return Customer{Name: name, Line1: "1 George Street", Line2: "Level 3", City: "Sydney", Region: "NSW", PostCode: "2000"}
}

// Line is a cart line.
type Line struct {
	ProductID string
	Qty       int
}

// SubmitBody builds the public checkout submit/quote body.
func SubmitBody(c Customer, lines []Line, payment, voucher string) map[string]any {
	ls := make([]map[string]any, len(lines))
	for i, l := range lines {
		ls[i] = map[string]any{"product_id": l.ProductID, "qty": fmt.Sprint(l.Qty)}
	}
	addr := map[string]any{"line1": c.Line1, "area": c.Area, "district": c.District}
	if c.City != "" { // the international address
		addr = map[string]any{"country": c.Country, "line1": c.Line1, "line2": c.Line2, "city": c.City, "region": c.Region, "post_code": c.PostCode}
	}
	b := map[string]any{"name": c.Name, "address": addr, "lines": ls, "payment_method": payment, "note": "e2e"}
	if c.Phone != "" {
		b["phone"] = c.Phone
	}
	if voucher != "" {
		b["voucher_code"] = voucher
	}
	return b
}

// LinkToken extracts the token (last path segment) of a public link URL.
func LinkToken(u string) string {
	if pu, err := url.Parse(u); err == nil {
		u = pu.Path
	}
	return u[strings.LastIndex(u, "/")+1:]
}

// StaffLink creates a checkout link for a cart as the merchant (POST /v1/checkout/links) and returns its token.
func (e *Env) StaffLink(t *testing.T, lines []Line, contactID string) string {
	t.Helper()
	cart := make([]map[string]any, len(lines))
	for i, l := range lines {
		cart[i] = map[string]any{"product_id": l.ProductID, "qty": fmt.Sprint(l.Qty)}
	}
	body := map[string]any{"cart": cart, "channel": "messenger", "note": "e2e " + e.RunID}
	if contactID != "" {
		body["contact_id"] = contactID
	}
	r := e.Owner.Post(t, "/v1/checkout/links", body).Expect(t, 201)
	u := r.J.Get("url").Str()
	Check(t, r, u != "", "staff link has no url")
	return LinkToken(u)
}

// Submit posts the public checkout form and expects an order (201).
func (e *Env) Submit(t *testing.T, token string, body map[string]any, opts ...Opt) *Res {
	t.Helper()
	r := e.Public.Post(t, "/public/v1/checkout/links/"+token+"/submit", body, opts...).Expect(t, 201)
	Check(t, r, r.J.Get("order_number").Str() != "", "submit answered without an order number")
	return r
}

// ---------------------------------------------------------------------------------------------------------
// Orders
// ---------------------------------------------------------------------------------------------------------

// OrderByNumber reads an order by its number.
func (e *Env) OrderByNumber(t *testing.T, number string) *Res {
	t.Helper()
	return e.Owner.Get(t, "/v1/sales/orders/by-number/"+url.PathEscape(number)).Expect(t, 200)
}

// Order reads an order by id.
func (e *Env) Order(t *testing.T, id string) *Res {
	t.Helper()
	return e.Owner.Get(t, "/v1/sales/orders/"+id).Expect(t, 200)
}

// WaitOrderStatus waits until the order is in one of statuses.
func (e *Env) WaitOrderStatus(t *testing.T, id string, statuses ...string) *Res {
	t.Helper()
	return e.Eventually(t, fmt.Sprintf("order %s to reach %v", id, statuses), func() (*Res, bool) {
		r := e.Order(t, id)
		st := r.J.Get("status").Str()
		for _, s := range statuses {
			if st == s {
				return r, true
			}
		}
		return r, false
	})
}

// WaitDispatched waits for an approved order to be dispatched. The demo tenant books parcels automatically
// (flag shield.auto_dispatch); when that flag is off the merchant books the parcel by hand, as a warehouse would.
func (e *Env) WaitDispatched(t *testing.T, id string) *Res {
	t.Helper()
	r := e.WaitOrderStatus(t, id, "ready_for_dispatch", "dispatched")
	if r.J.Get("status").Str() == "ready_for_dispatch" {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if r = e.Order(t, id); r.J.Get("status").Str() == "dispatched" {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if r.J.Get("status").Str() == "ready_for_dispatch" {
			t.Logf("order %s not auto-dispatched (shield.auto_dispatch off?): booking the parcel by hand", id)
			e.Owner.Post(t, "/v1/shield/shipments", map[string]any{"order_id": id}).OK(t)
		}
	}
	r = e.WaitOrderStatus(t, id, "dispatched")
	Check(t, r, r.J.Get("tracking_id").Str() != "" && r.J.Get("courier").Str() != "", "dispatched order has no courier/tracking id")
	return r
}

// WaitRisk waits until the order carries shield's decision (sales records it from shield.assessment.completed,
// asynchronously and possibly just after shield moved the order).
func (e *Env) WaitRisk(t *testing.T, id, decision string) *Res {
	t.Helper()
	return e.Eventually(t, "the order to carry risk decision "+decision, func() (*Res, bool) {
		r := e.Order(t, id)
		return r, r.J.Get("risk_decision").Str() == decision && r.J.Get("risk_assessment_id").Str() != ""
	})
}

// CourierHook sends a signed courier status webhook as the courier simulator would.
func (e *Env) CourierHook(t *testing.T, courier, trackingID, status, reason string, codCollected int64) *Res {
	t.Helper()
	body := map[string]any{"tracking_id": trackingID, "status": status, "at": time.Now().UTC().Format(time.RFC3339)}
	if reason != "" {
		body["reason"] = reason
	}
	if codCollected > 0 {
		body["cod_collected_minor"] = codCollected
	}
	r := e.SignedHook(t, "/hooks/shield/courier/"+courier, body).Expect(t, 200)
	Eq(t, r, "courier webhook ack", r.J.Get("status").Str(), "ok")
	return r
}

// ---------------------------------------------------------------------------------------------------------
// Tenant settings overrides (restored when the test ends)
// ---------------------------------------------------------------------------------------------------------

// ShieldSettings applies a partial shield settings change for the demo tenant through the merchant API. The
// returned func restores the previous tenant layer (keys that were not overridden are removed again); it also
// runs when the test ends, so a failing test never leaves the demo tenant reconfigured.
func (e *Env) ShieldSettings(t *testing.T, patch map[string]any) (restore func()) {
	t.Helper()
	before := e.Owner.Get(t, "/v1/shield/settings").Expect(t, 200)
	overridden := map[string]bool{}
	for _, k := range before.J.Get("overridden_keys").Arr() {
		overridden[k.Str()] = true
	}
	back := map[string]any{}
	for k := range patch {
		if overridden[k] {
			back[k] = before.J.Get("settings." + k).Raw()
		} else {
			back[k] = nil // settings.DeepMerge: null deletes the tenant override
		}
	}
	var once sync.Once
	restore = func() {
		once.Do(func() {
			r := e.Owner.call(http.MethodPut, "/v1/shield/settings", back, nil)
			if r.Status != 200 {
				t.Errorf("restore shield settings: %s", r.Dump())
			}
		})
	}
	t.Cleanup(restore)
	r := e.Owner.Put(t, "/v1/shield/settings", patch).Expect(t, 200)
	for k, v := range patch {
		Check(t, r, r.J.Get("settings."+k).String() == J{v}.String(), "shield setting %s not applied (want %s)", k, J{v})
	}
	return restore
}

// OpsTenantSettings patches a module's settings for a tenant through /ops/v1 and restores the previous tenant
// layer when the test ends.
func (e *Env) OpsTenantSettings(t *testing.T, module, tenantID string, values map[string]any) *Res {
	t.Helper()
	path := "/ops/v1/modules/" + module + "/settings?tenant_id=" + tenantID
	before := e.Ops.Get(t, path).Expect(t, 200)
	restore := map[string]any{}
	for k := range values {
		if v := before.J.Get("tenant." + k); v.Exists() {
			restore[k] = v.Raw()
		} else {
			restore[k] = nil
		}
	}
	t.Cleanup(func() {
		r := e.Ops.call(http.MethodPatch, path, map[string]any{"values": restore, "reason": "e2e restore " + e.RunID}, nil)
		if r.Status != 200 {
			t.Errorf("restore %s settings: %s", module, r.Dump())
		}
	})
	return e.Ops.Patch(t, path, map[string]any{"values": values, "reason": "e2e " + e.RunID}).Expect(t, 200)
}

// ---------------------------------------------------------------------------------------------------------
// Second tenant (public sign-up), shared by the operator and isolation scenarios
// ---------------------------------------------------------------------------------------------------------

// SignUp creates a fresh workspace and signs its owner in, as POST /public/v1/identity/auth/signup does (body: tenant_name,
// slug, email, password, name, optional country). Since the public beta (E1) a sign-up answers without a token until
// the owner confirms the address with the emailed link; the suite has no mailbox, so the operator vouches for it the
// way support does when a link never arrives (identity.verify_email) and the owner signs in. Where sign-up is closed —
// the alpha's invite-only console (OWLETLY_ALPHA=1, 403 signup_disabled), so a disposable copy of the production
// stack — the operator creates it the way the alpha does (POST /ops/v1/tenants with the owner and the password, the
// owner on the console access list) and the owner signs in. The answer is the session either way (tenant,
// access_token, roles).
func (e *Env) SignUp(t *testing.T, body map[string]any) *Res {
	t.Helper()
	r := e.Public.Post(t, "/public/v1/identity/auth/signup", body)
	if r.Status == 201 && r.J.Get("email_verification_required").Bool() {
		email, _ := body["email"].(string)
		e.OpsAction(t, "identity", "identity.verify_email", "", map[string]any{"email": email, "note": "e2e run " + e.RunID})
		pw, _ := body["password"].(string)
		r = e.signIn(map[string]any{"email": email, "password": pw})
		recordTrail(t, r)
		return r.Expect(t, 200)
	}
	if r.Status != 403 || r.J.Get("code").Str() != "signup_disabled" {
		return r.Expect(t, 201)
	}
	in := map[string]any{"slug": body["slug"], "name": body["tenant_name"], "reason": "E2E workspace (sign-up is closed on this stack) " + e.RunID,
		"owner": map[string]any{"email": body["email"], "name": body["name"], "password": body["password"]}}
	if c, _ := body["country"].(string); c != "" {
		in["country"] = c
	}
	e.Ops.Post(t, "/ops/v1/tenants", in).Expect(t, 201)
	email, _ := body["email"].(string)
	e.OpsAction(t, "identity", "identity.access_allowlist_add", "", map[string]any{"emails": []string{email}, "note": "e2e run " + e.RunID})
	pw, _ := body["password"].(string)
	r = e.signIn(map[string]any{"email": email, "password": pw})
	recordTrail(t, r)
	return r.Expect(t, 200)
}

// TenantB is a workspace created through public sign-up for this run.
type TenantB struct {
	ID     string
	Slug   string
	Owner  *Client
	Signup *Res

	productID      string // the workspace's product (TenantB.product), kept as soon as it exists
	productStocked bool   // its stock has been received
}

// TenantB signs up (once per run) a fresh workspace through POST /public/v1/identity/auth/signup (e.SignUp).
func (e *Env) TenantB(t *testing.T) *TenantB {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.tenantB != nil {
		return e.tenantB
	}
	slug := strings.ToLower(strings.ReplaceAll(e.Uniq("e2e"), "_", "-"))
	r := e.SignUp(t, map[string]any{
		"tenant_name": "E2E Workspace " + e.RunID, "slug": slug, "email": slug + "@e2e.owletly.test",
		"password": "e2e-only-" + slug, "name": "E2E Owner " + e.RunID,
	})
	tb := &TenantB{ID: r.J.Get("tenant.id").Str(), Slug: slug, Owner: e.As("tenantB-owner", r.J.Get("access_token").Str()), Signup: r}
	Check(t, r, tb.ID != "" && tb.ID != e.TenantID && tb.Owner.Token != "", "sign-up did not return a new tenant and token")
	e.tenantB = tb
	return tb
}
