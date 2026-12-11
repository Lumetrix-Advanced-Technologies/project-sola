package e2e

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestConnect is owletly connect end to end (ADR-0025 §Confirmation) on the commerce and Meta simulators, in a fresh
// BD workspace ("E2E Connect <run>") so that disconnecting, flags and kill switches never touch the demo tenant:
//
//	a_connect_two_stores        a simulated Shopify store and a simulated Daraz shop through the TEST consent pages
//	                            (a denied consent connects nothing; the state is single use)
//	b_link_listings             the channel catalogs are pulled; a listing links by SKU, another is proposed by title
//	                            and the owner confirms it; owletly's stock reaches both listings
//	c_publish_to_both           owletly products published to both channels (one listing each, stock pushed)
//	d_order_imported_once       a Shopify order arrives by webhook, the webhook is delivered again (same event id and
//	                            a new one) while the poll runs: one order, one reservation, one books payment; both
//	                            channels receive the new quantity
//	e_cancellation_releases     a Daraz order cancelled on Daraz releases its stock; both channels get it back; a
//	                            Shopify order paid then cancelled on Shopify: the money leaves the clearing account
//	                            again (books refund) and nothing is left "to refund" on the order
//	f_oversell_pauses_everywhere Shopify and Daraz sell the last unit at once: both orders are recorded, the product is
//	                            paused on every channel (pushed 0) and an alert opens; the Shopify order (earlier on
//	                            its channel) keeps the unit and the Daraz order waits for the owner's last-unit
//	                            approval; the owner restocks and resumes
//	g_payout_reaches_books      a Shopify payout in transit is recorded but not booked; once paid it is booked exactly
//	                            once (Dr bank / Dr fees / Cr the connection's clearing account) however often it is read
//	h_cod_and_channel_fulfilled a merchant-shipped COD order goes through shield (auto-approve, auto-dispatch, tracking
//	                            pushed back); a Daraz channel-fulfilled order is never booked with a courier (409),
//	                            is marked ready to ship instead and follows Daraz to delivered (money recorded)
//	i_meta                      a simulated Facebook Page + Instagram + WhatsApp number connected in one click; an
//	                            inbound Messenger message reaches closer's inbox and the agent answers inside the
//	                            24-hour window; a Meta-sourced order is a Purchase for the Conversions API
//	l_ops_flags_and_kill_switch the platform flag and the per-connection kill switch stop sync (nothing imported, nothing
//	                            pushed); the resync action brings everything back
//	j_disconnect                tokens gone, webhook bodies gone, channel-only buyers erased (a buyer who also ordered
//	                            through owletly kept), orders, payouts and books stay
//	k_tenant_isolation          the demo tenant sees none of it and can touch none of it (and the reverse); RBAC
//	m_cookieless_consent_confirmed a second Shopify store approved in "another browser" (no binding cookie): nothing is
//	                            connected until the owner who started it confirms in the console, then it is
//	n_fulfillment_catch_up      an order owletly ships while the connection is paused is kept due ("waiting: …");
//	                            resuming catches it up: the tracking reaches the channel once
//	o_partial_refund            the channel refunds part of a paid order before dispatch: the order is lowered and
//	                            the channel's money leaves the clearing account by that amount, once
//	p_compliance_after_disconnect the store is disconnected; Shopify's customers/redact still reaches it and the
//	                            buyer's data is erased from the orders (recorded once, however often it is sent)
//
// Every step depends on the ones before it: after a failure the rest are skipped.
func TestConnect(t *testing.T) {
	e := E2E(t)
	x := &connectRun{e: e}
	x.w = e.NewWorkspace(t, "BD", "Connect")
	x.c = x.w.Owner
	// stock pushes are debounced (inventory_debounce_seconds, 5 s by default): 1 s for this workspace keeps the
	// scenario quick without changing what is pushed
	e.OpsTenantSettings(t, "connect", x.w.ID, map[string]any{"inventory_debounce_seconds": 1})
	e.Eventually(t, "the fresh workspace's default warehouse", func() (*Res, bool) { // provisioned right after sign-up
		r := x.c.Get(t, "/v1/stock/warehouses").Expect(t, 200)
		x.wh = r.J.Get("data.0.id").Str()
		return r, x.wh != ""
	})

	steps := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"a_connect_two_stores", x.connectTwoStores},
		{"b_link_listings", x.linkListings},
		{"c_publish_to_both", x.publishToBoth},
		{"d_order_imported_once", x.orderImportedOnce},
		{"e_cancellation_releases_stock", x.cancellationReleases},
		{"f_oversell_pauses_everywhere", x.oversell},
		{"g_payout_reaches_books", x.payoutReachesBooks},
		{"h_cod_and_channel_fulfilled", x.codAndChannelFulfilled},
		{"i_meta", x.meta},
		{"l_ops_flags_and_kill_switch", x.opsFlagsAndKill},
		{"j_disconnect", x.disconnect},
		{"k_tenant_isolation", x.isolation},
		{"m_cookieless_consent_confirmed", x.cookielessConsentConfirmed},
		{"n_fulfillment_catch_up", x.fulfillmentCatchUp},
		{"o_partial_refund", x.partialRefund},
		{"p_compliance_after_disconnect", x.complianceAfterDisconnect},
	}
	failed := ""
	for _, s := range steps {
		ok := t.Run(s.name, func(t *testing.T) {
			if failed != "" {
				t.Skipf("skipped: step %s failed", failed)
			}
			s.fn(t)
		})
		if !ok && failed == "" {
			failed = s.name
		}
	}
}

// ---------------------------------------------------------------------------------------------------------
// State and helpers
// ---------------------------------------------------------------------------------------------------------

type connectRun struct {
	e  *Env
	w  *Workspace
	c  *Client // the workspace owner
	wh string  // the workspace's default warehouse

	shop, daraz storeConn

	pSKU, pTitle, pPub, pLast wsProduct
	linkSKU, linkTitle        string // link ids matched by SKU (Shopify) and confirmed from a title proposal (Daraz)

	// step d
	dExt, dOrder, dContact string
	// step f
	alertID string
	// step g
	payoutID, payoutEntry string
	// step h
	hOrder, hContact, hPhone, darazOrder string
	// step i
	metaAssets []string
	convID     string
	// steps m-p: a second Shopify store connected through the owner's confirmation
	shop2        storeConn
	shop2Domain  string
	pShip        wsProduct
	nExt, nOrder string
	oExt, oOrder string
	oRefunded    int64
}

type storeConn struct {
	ID, Platform, Account, Clearing string
}

type wsProduct struct {
	ID, SKU, Name string
	Price         int64
}

// newProduct creates a stocked standalone product in the workspace.
func (x *connectRun) newProduct(t *testing.T, sku, name string, price int64, qty int) wsProduct {
	t.Helper()
	r := x.c.Post(t, "/v1/stock/products", map[string]any{"sku": sku, "name": name, "list_price_minor": price, "cost_minor": price / 2,
		"description": "created by the E2E suite run " + x.e.RunID}).Expect(t, 201)
	p := wsProduct{ID: r.J.Get("id").Str(), SKU: sku, Name: name, Price: price}
	if qty > 0 {
		x.receive(t, p, qty)
	}
	return p
}

func (x *connectRun) receive(t *testing.T, p wsProduct, qty int) {
	t.Helper()
	x.c.Post(t, "/v1/stock/moves", map[string]any{"kind": "receipt", "ref": x.e.Uniq("e2e-receipt"), "lines": []map[string]any{{
		"product_id": p.ID, "qty": fmt.Sprint(qty), "warehouse_id": x.wh, "unit_cost_minor": p.Price / 2}}}).Expect(t, 201)
}

func (x *connectRun) stock(t *testing.T, pid string) (StockLevel, *Res) {
	t.Helper()
	r := x.c.Get(t, "/v1/stock/products/"+pid+"/stock").Expect(t, 200)
	var s StockLevel
	for _, w := range r.J.Get("stock").Arr() {
		if w.Get("warehouse_id").Str() == x.wh {
			s = StockLevel{OnHand: w.Get("on_hand").Int(), Reserved: w.Get("reserved").Int(), Available: w.Get("available").Int()}
		}
	}
	return s, r
}

func (x *connectRun) waitStock(t *testing.T, pid, what string, pred func(StockLevel) bool) StockLevel {
	t.Helper()
	var s StockLevel
	x.e.Eventually(t, what, func() (*Res, bool) {
		var r *Res
		s, r = x.stock(t, pid)
		return r, pred(s)
	})
	return s
}

var hiddenInputRe = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)

// connectStore runs a store's connect flow the way the owner's browser does: start → the simulator's TEST consent page
// (GET, the form's hidden fields) → "Allow (TEST)" (form POST) → the OAuth callback → back on the console.
func (x *connectRun) connectStore(t *testing.T, platform, shopDomain, display string) storeConn {
	t.Helper()
	before := len(x.c.Get(t, "/v1/connect/connections?include_disconnected=true").Expect(t, 200).J.Get("data").Arr())
	loc, consent, cookie := x.consent(t, platform, shopDomain, display, "allow")
	Check(t, consent, loc.Path == "/public/v1/connect/oauth/callback" && loc.Query().Get("code") != "" && loc.Query().Get("state") != "",
		"the TEST consent page did not send the owner back to the OAuth callback with a code: %s", loc)
	// the owner's browser carries the consent-binding cookie Start set (consent.go): the connection is made at once
	cb := x.e.Public.Get(t, loc.RequestURI(), Header("Cookie", cookie)).Expect(t, http.StatusSeeOther)
	back, err := url.Parse(cb.Header.Get("Location"))
	Check(t, cb, err == nil && back.Query().Get("connect") == "connected" && back.Query().Get("platform") == platform,
		"the callback did not land on the console with connect=connected")
	Check(t, cb, cb.Header.Get("Cache-Control") == "no-store", "the OAuth callback must not be cached")
	id := back.Query().Get("connection")
	// the state is single use: replaying the callback never creates a second connection
	again := x.e.Public.Get(t, loc.RequestURI())
	if again.Status == http.StatusSeeOther {
		l, _ := url.Parse(again.Header.Get("Location"))
		Check(t, again, l != nil && l.Query().Get("connection") == id, "a replayed callback landed on another connection")
	} else {
		again.Problem(t, http.StatusConflict, "state_used")
	}
	after := len(x.c.Get(t, "/v1/connect/connections?include_disconnected=true").Expect(t, 200).J.Get("data").Arr())
	Check(t, again, after == before+1, "connecting %s created %d connections, want 1", platform, after-before)
	d := x.c.Get(t, "/v1/connect/connections/"+id).Expect(t, 200)
	Eq(t, d, "platform", d.J.Get("platform").Str(), platform)
	Eq(t, d, "status", d.J.Get("status").Str(), "active")
	Eq(t, d, "mode", d.J.Get("mode").Str(), "simulator")
	Eq(t, d, "credential kind", d.J.Get("credential_kind").Str(), "oauth")
	Check(t, d, strings.HasPrefix(d.J.Get("credentials.token_hint").Str(), "••••") && d.J.Get("credentials.key_id").Str() != "",
		"the connection shows a token hint and the vault key id")
	Check(t, d, strings.HasPrefix(d.J.Get("clearing_account_code").Str(), "1158."), "every connection gets its own clearing account 1158.<id>")
	noSecrets(t, d)
	return storeConn{ID: id, Platform: platform, Account: d.J.Get("external_account_id").Str(), Clearing: d.J.Get("clearing_account_code").Str()}
}

// bindCookieOf is the consent-binding cookie a Start answer sets ("name=value" for a Cookie header).
func bindCookieOf(t *testing.T, r *Res) string {
	t.Helper()
	for _, c := range (&http.Response{Header: r.Header}).Cookies() {
		if strings.HasPrefix(c.Name, "owletly_connect_") && c.Value != "" {
			Check(t, r, c.HttpOnly && c.SameSite == http.SameSiteLaxMode && c.Path == "/public/v1/connect/oauth/callback" && c.MaxAge > 0,
				"the consent-binding cookie must be HttpOnly, SameSite=Lax, scoped to the callback and short-lived: %s", c)
			return c.Name + "=" + c.Value
		}
	}
	Check(t, r, false, "Start did not set the consent-binding cookie")
	return ""
}

// consent starts a connect flow and answers its TEST consent page; it returns where the page sent the browser and the
// starting browser's consent-binding cookie.
func (x *connectRun) consent(t *testing.T, platform, shopDomain, display, decision string) (*url.URL, *Res, string) {
	t.Helper()
	body := map[string]any{"platform": platform, "display_name": display, "return_path": "/apps"}
	if shopDomain != "" {
		body["shop_domain"] = shopDomain
	}
	st := x.c.Post(t, "/v1/connect/connections", body).Expect(t, 201)
	Eq(t, st, "connect mode", st.J.Get("mode").Str(), "simulator")
	cookie := bindCookieOf(t, st)
	au, err := url.Parse(st.J.Get("authorize_url").Str())
	Check(t, st, err == nil && au.Path == "/public/v1/connect/simulator/consent" && au.Query().Get("state") != "",
		"authorize_url is not the simulator's TEST consent page")
	page := x.e.Public.Get(t, au.RequestURI()).Expect(t, 200)
	low := strings.ToLower(string(page.Body))
	Check(t, page, strings.Contains(string(page.Body), "TEST MODE") && !strings.Contains(low, `type="password"`),
		"the consent page must say TEST and never ask for a password")
	Check(t, page, strings.Contains(page.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") && page.Header.Get("Cache-Control") == "no-store",
		"the consent page is not framable and not cached")
	form := url.Values{}
	for _, m := range hiddenInputRe.FindAllStringSubmatch(string(page.Body), -1) {
		form.Set(m[1], html.UnescapeString(m[2]))
	}
	Check(t, page, form.Get("state") == au.Query().Get("state") && form.Get("platform") == platform, "the consent form does not carry the state")
	form.Set("shop_name", display)
	form.Set("decision", decision)
	dec := x.e.Public.Do(t, http.MethodPost, "/public/v1/connect/simulator/consent", form.Encode(),
		Header("Content-Type", "application/x-www-form-urlencoded")).Expect(t, http.StatusSeeOther)
	loc, err := url.Parse(dec.Header.Get("Location"))
	Check(t, dec, err == nil, "the consent decision has no Location")
	return loc, dec, cookie
}

// noSecrets fails when an answer carries something that looks like a token or a sealed secret.
func noSecrets(t *testing.T, r *Res) {
	t.Helper()
	b := string(r.Body)
	for _, bad := range []string{"simtok.", "simrt.", `"access_token"`, `"refresh_token"`, `"sealed_`, "consumer_secret"} {
		if strings.Contains(b, bad) {
			t.Fatalf("%s %s answers a secret (%q)\n%s", r.Method, r.path(), bad, r.Dump())
		}
	}
}

func (x *connectRun) links(t *testing.T, conn string) []J {
	t.Helper()
	return x.c.Get(t, "/v1/connect/connections/"+conn+"/links").Expect(t, 200).J.Get("data").Arr()
}

// link returns the product's linked listing on a connection.
func (x *connectRun) link(t *testing.T, conn, productID string) J {
	t.Helper()
	for _, l := range x.links(t, conn) {
		if l.Get("product_id").Str() == productID && l.Get("status").Str() == "linked" {
			return l
		}
	}
	t.Fatalf("no linked listing of product %s on connection %s", productID, conn)
	return J{}
}

func (x *connectRun) linkByID(t *testing.T, conn, id string) (J, *Res) {
	t.Helper()
	r := x.c.Get(t, "/v1/connect/connections/"+conn+"/links").Expect(t, 200)
	l, _ := r.J.Get("data").Find(func(l J) bool { return l.Get("id").Str() == id })
	return l, r
}

// channelQty is the quantity the simulated channel itself shows for a variant (its TEST seller centre).
func (x *connectRun) channelQty(t *testing.T, conn, variant string) (int64, *Res) {
	t.Helper()
	r := x.c.Post(t, "/v1/connect/connections/"+conn+"/simulate", map[string]any{"action": "inventory",
		"external_variant_ids": []string{variant}}).Expect(t, 200)
	Check(t, r, r.J.Get("data.0.known").Bool(), "the channel does not know variant %s", variant)
	return r.J.Get("data.0.available").Int(), r
}

// waitChannel waits until owletly pushed qty to the product's listing on conn (no push error) AND the channel shows it.
func (x *connectRun) waitChannel(t *testing.T, conn storeConn, productID string, qty int64) {
	t.Helper()
	x.e.Eventually(t, fmt.Sprintf("%s to show %d of product %s", conn.Platform, qty, productID), func() (*Res, bool) {
		l := x.link(t, conn.ID, productID)
		if l.Get("last_pushed_qty").Int() != qty || l.Get("last_push_error").Str() != "" || !l.Get("last_pushed_at").Exists() {
			return nil, false
		}
		got, r := x.channelQty(t, conn.ID, l.Get("external_variant_id").Str())
		return r, got == qty
	})
}

// simOrder places an order on the simulated channel (the buyer's side).
func (x *connectRun) simOrder(t *testing.T, conn storeConn, spec map[string]any) J {
	t.Helper()
	r := x.c.Post(t, "/v1/connect/connections/"+conn.ID+"/simulate", map[string]any{"action": "order", "order": spec}).Expect(t, 200)
	o := r.J.Get("order")
	Check(t, r, o.Get("external_id").Str() != "", "the simulator placed no order")
	Check(t, r, o.Get("customer.phone").Str() == "" && o.Get("customer.email").Str() == "", "the simulate answer must not echo the buyer's contact details")
	return o
}

func line(variant string, qty int) []map[string]any {
	return []map[string]any{{"external_variant_id": variant, "quantity": qty}}
}

func (x *connectRun) setStatus(t *testing.T, conn storeConn, ext, status string) *Res {
	t.Helper()
	return x.c.Post(t, "/v1/connect/connections/"+conn.ID+"/simulate", map[string]any{"action": "status", "external_order_id": ext,
		"status": status}).Expect(t, 200)
}

// orderLinks lists the channel orders owletly knows on a connection with that external id.
func (x *connectRun) orderLinks(t *testing.T, conn, ext string) ([]J, *Res) {
	t.Helper()
	r := x.c.Get(t, "/v1/connect/orders?connection_id="+conn).Expect(t, 200)
	var out []J
	for _, o := range r.J.Get("data").Arr() {
		if o.Get("external_order_id").Str() == ext {
			out = append(out, o)
		}
	}
	return out, r
}

// waitImported waits until the channel order is imported into sales and returns its order link.
func (x *connectRun) waitImported(t *testing.T, conn storeConn, ext string) J {
	t.Helper()
	var link J
	x.e.Eventually(t, conn.Platform+" order "+ext+" to be imported", func() (*Res, bool) {
		ls, r := x.orderLinks(t, conn.ID, ext)
		if len(ls) == 1 {
			link = ls[0]
			Check(t, r, link.Get("state").Str() != "failed", "the import failed: %s", link.Get("import_error").Str())
		}
		return r, len(ls) == 1 && link.Get("state").Str() == "imported" && link.Get("order_id").Str() != ""
	})
	return link
}

// salesOrdersOf lists the workspace's sales orders imported from a channel order.
func (x *connectRun) salesOrdersOf(t *testing.T, ext string) ([]J, *Res) {
	t.Helper()
	r := x.c.Get(t, "/v1/sales/orders?channel=marketplace&limit=100").Expect(t, 200)
	var out []J
	for _, o := range r.J.Get("data").Arr() {
		if o.Get("source.marketplace.external_order_id").Str() == ext {
			out = append(out, o)
		}
	}
	return out, r
}

// waitContact waits until crm linked the order's buyer (asynchronously, from sales.order.created) and returns it.
func (x *connectRun) waitContact(t *testing.T, orderID string) string {
	t.Helper()
	r := x.e.Eventually(t, "the channel buyer to reach crm", func() (*Res, bool) {
		r := x.order(t, orderID)
		return r, r.J.Get("contact_id").Str() != ""
	})
	return r.J.Get("contact_id").Str()
}

func (x *connectRun) order(t *testing.T, id string) *Res {
	t.Helper()
	return x.c.Get(t, "/v1/sales/orders/"+id).Expect(t, 200)
}

func (x *connectRun) waitOrderStatus(t *testing.T, id string, statuses ...string) *Res {
	t.Helper()
	return x.e.Eventually(t, fmt.Sprintf("order %s to reach %v", id, statuses), func() (*Res, bool) {
		r := x.order(t, id)
		for _, s := range statuses {
			if r.J.Get("status").Str() == s {
				return r, true
			}
		}
		return r, false
	})
}

// inbox lists the webhooks owletly received for a connection.
func (x *connectRun) inbox(t *testing.T, conn, object string) ([]J, *Res) {
	t.Helper()
	r := x.c.Get(t, "/v1/connect/connections/"+conn+"/webhooks").Expect(t, 200)
	var out []J
	for _, w := range r.J.Get("data").Arr() {
		if object == "" || w.Get("object_id").Str() == object {
			out = append(out, w)
		}
	}
	return out, r
}

// commerceHookKey is the commerce simulator's webhook signing key, derived from the link secret exactly like
// commerce.NewSimulator derives it (dev stacks only: the suite plays the simulator re-delivering a webhook).
func (e *Env) commerceHookKey() string {
	m := hmac.New(sha256.New, []byte(e.Cfg.HookSecret))
	m.Write([]byte("owletly:commerce-simulator:webhook"))
	return hex.EncodeToString(m.Sum(nil))
}

// commerceHook delivers a simulator webhook (POST /hooks/connect/simulator) signed with key.
func (x *connectRun) commerceHook(t *testing.T, key string, conn storeConn, eventID, topic, object string, at time.Time) *Res {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"id": eventID, "platform": conn.Platform, "account_id": conn.Account, "topic": topic,
		"object_id": object, "occurred_at": at.UTC().Format(time.RFC3339Nano)})
	if err != nil {
		t.Fatal(err)
	}
	return x.e.Public.Do(t, http.MethodPost, "/hooks/connect/simulator", raw, Header("X-Owletly-Signature", signTimestamped(key, at, raw)),
		Header("X-Owletly-Platform", conn.Platform), Header("X-Owletly-Topic", topic), Header("X-Owletly-Account", conn.Account),
		Header("X-Owletly-Event-Id", eventID))
}

// runs lists a connection's sync runs (newest first).
func (x *connectRun) runs(t *testing.T, conn string) ([]J, *Res) {
	t.Helper()
	r := x.c.Get(t, "/v1/connect/connections/"+conn+"/runs?limit=100").Expect(t, 200)
	return r.J.Get("data").Arr(), r
}

// runIDs is the set of a connection's sync runs so far (to wait for the next one).
func (x *connectRun) runIDs(t *testing.T, conn string) map[string]bool {
	t.Helper()
	rs, _ := x.runs(t, conn)
	out := map[string]bool{}
	for _, ru := range rs {
		out[ru.Get("id").Str()] = true
	}
	return out
}

// waitRun waits for a finished run of kind that is not in known (nil: any).
func (x *connectRun) waitRun(t *testing.T, conn, kind string, known map[string]bool) J {
	t.Helper()
	var run J
	x.e.Eventually(t, "a new "+kind+" run on "+conn, func() (*Res, bool) {
		rs, r := x.runs(t, conn)
		for _, ru := range rs {
			if ru.Get("kind").Str() == kind && !known[ru.Get("id").Str()] && ru.Get("finished_at").Exists() {
				run = ru
				return r, true
			}
		}
		return r, false
	})
	return run
}

func (x *connectRun) syncNow(t *testing.T, conn string, body map[string]any) *Res {
	t.Helper()
	return x.c.Post(t, "/v1/connect/connections/"+conn+"/sync", body).Expect(t, 202)
}

// ---------------------------------------------------------------------------------------------------------
// a. connect a simulated Shopify store and a simulated Daraz shop
// ---------------------------------------------------------------------------------------------------------

func (x *connectRun) connectTwoStores(t *testing.T) {
	pl := x.c.Get(t, "/v1/connect/platforms").Expect(t, 200)
	Eq(t, pl, "platforms mode", pl.J.Get("mode").Str(), "simulator")
	for _, p := range []string{"shopify", "daraz"} {
		v, ok := pl.J.Get("data").Find(func(j J) bool { return j.Get("platform").Str() == p })
		Check(t, pl, ok && v.Get("enabled").Bool() && v.Get("available").Bool(), "%s is not available to connect", p)
	}

	// the owner declines on the consent page: nothing is connected
	before := len(x.c.Get(t, "/v1/connect/connections?include_disconnected=true").Expect(t, 200).J.Get("data").Arr())
	loc, dec, _ := x.consent(t, "daraz", "", "Declined Daraz", "deny")
	Check(t, dec, loc.Query().Get("error") == "access_denied" && loc.Query().Get("code") == "", "a denied consent must not carry a code")
	cb := x.e.Public.Get(t, loc.RequestURI())
	if cb.Status == http.StatusSeeOther {
		back, _ := url.Parse(cb.Header.Get("Location"))
		Check(t, cb, back != nil && back.Query().Get("connect") != "connected", "a denied consent landed as connected")
	} else {
		Check(t, cb, cb.Status >= 400 && cb.Status < 500, "a denied consent callback must be refused or redirected with an error")
	}
	after := len(x.c.Get(t, "/v1/connect/connections?include_disconnected=true").Expect(t, 200).J.Get("data").Arr())
	Check(t, cb, after == before, "a denied consent created a connection")

	// consent binding: a link approved in another browser (no binding cookie: a shop owner sent someone else's link)
	// creates nothing; the console is asked to confirm, and only the starter can. Here the owner declines.
	loc, _, _ = x.consent(t, "daraz", "", "Phished Daraz", "allow")
	cb = x.e.Public.Get(t, loc.RequestURI()).Expect(t, http.StatusSeeOther)
	back, err := url.Parse(cb.Header.Get("Location"))
	Check(t, cb, err == nil && back.Query().Get("connect") == "confirm" && back.Query().Get("confirm") != "",
		"a callback without the starting browser's cookie must ask the starter to confirm, got %s", cb.Header.Get("Location"))
	after = len(x.c.Get(t, "/v1/connect/connections?include_disconnected=true").Expect(t, 200).J.Get("data").Arr())
	Check(t, cb, after == before, "a consent approved in another browser created a connection")
	pend := x.c.Post(t, "/v1/connect/consent/pending", map[string]any{"confirm": back.Query().Get("confirm")}).Expect(t, 200)
	Eq(t, pend, "pending platform", pend.J.Get("platform").Str(), "daraz")
	noSecrets(t, pend)
	x.c.Post(t, "/v1/connect/consent/decline", map[string]any{"confirm": back.Query().Get("confirm")}).Expect(t, http.StatusNoContent)
	x.c.Post(t, "/v1/connect/consent/confirm", map[string]any{"confirm": back.Query().Get("confirm")}).Expect(t, http.StatusNotFound)

	x.shop = x.connectStore(t, "shopify", strings.ToLower(strings.ReplaceAll(x.e.Uniq("e2e"), "_", "-"))+".myshopify.com", "E2E Shopify "+x.e.RunID)
	x.daraz = x.connectStore(t, "daraz", "", "E2E Daraz "+x.e.RunID)
	Check(t, nil, x.shop.Clearing != x.daraz.Clearing, "the two connections share a clearing account")

	list := x.c.Get(t, "/v1/connect/connections").Expect(t, 200)
	noSecrets(t, list)
	Eq(t, list, "connections", len(list.J.Get("data").Arr()), 2)

	// the initial sync pulls both channels' catalogs (their seeded listings, none of them linked yet)
	for _, conn := range []storeConn{x.shop, x.daraz} {
		x.e.Eventually(t, conn.Platform+"'s catalog to be pulled", func() (*Res, bool) {
			r := x.c.Get(t, "/v1/connect/connections/"+conn.ID+"/links?status=unmatched").Expect(t, 200)
			return r, len(r.J.Get("data").Arr()) >= 3
		})
		run := x.waitRun(t, conn.ID, "catalog_pull", nil)
		Check(t, nil, run.Get("status").Str() == "succeeded", "the initial catalog pull of %s did not succeed: %s", conn.Platform, run)
	}
}

// ---------------------------------------------------------------------------------------------------------
// b. link listings: auto-match by SKU, confirm a proposed title match
// ---------------------------------------------------------------------------------------------------------

// singleVariant picks an unmatched listing that is its listing's only variant (title without a "(variant)" suffix).
func singleVariant(ls []J, skip string) (J, bool) {
	for _, l := range ls {
		title := l.Get("external_title").Str()
		if l.Get("status").Str() == "unmatched" && !strings.Contains(title, "(") && l.Get("external_sku").Str() != "" && title != skip {
			return l, true
		}
	}
	return J{}, false
}

func (x *connectRun) linkListings(t *testing.T) {
	shopLinks := x.links(t, x.shop.ID)
	l1, ok := singleVariant(shopLinks, "")
	Check(t, nil, ok, "no single-variant Shopify listing to match by SKU: %v", shopLinks)
	darazLinks := x.links(t, x.daraz.ID)
	l2, ok := singleVariant(darazLinks, l1.Get("external_title").Str())
	Check(t, nil, ok, "no single-variant Daraz listing to propose: %v", darazLinks)

	// the owner's catalog already has the Shopify listing's SKU, and a product named like the Daraz listing
	x.pSKU = x.newProduct(t, l1.Get("external_sku").Str(), "E2E SKU twin "+x.e.RunID, 120000, 5)
	x.pTitle = x.newProduct(t, "E2E-TTL-"+strings.ToUpper(x.e.RunID), l2.Get("external_title").Str(), 89000, 4)

	shopRuns, darazRuns := x.runIDs(t, x.shop.ID), x.runIDs(t, x.daraz.ID)
	x.syncNow(t, x.shop.ID, map[string]any{"streams": []string{"catalog"}})
	x.syncNow(t, x.daraz.ID, map[string]any{"streams": []string{"catalog"}})
	x.waitRun(t, x.shop.ID, "catalog_pull", shopRuns)
	x.waitRun(t, x.daraz.ID, "catalog_pull", darazRuns)

	got, r := x.linkByID(t, x.shop.ID, l1.Get("id").Str())
	Eq(t, r, "SKU match: status", got.Get("status").Str(), "linked")
	Eq(t, r, "SKU match: method", got.Get("match_method").Str(), "sku")
	Eq(t, r, "SKU match: product", got.Get("product_id").Str(), x.pSKU.ID)
	x.linkSKU = got.Get("id").Str()

	prop, r := x.linkByID(t, x.daraz.ID, l2.Get("id").Str())
	Eq(t, r, "title match: status", prop.Get("status").Str(), "proposed")
	Eq(t, r, "title match: method", prop.Get("match_method").Str(), "title")
	Eq(t, r, "title match: proposed product", prop.Get("product_id").Str(), x.pTitle.ID)
	// a proposal is never pushed to: the owner confirms it first
	Check(t, r, !prop.Get("last_pushed_qty").Exists(), "a proposed listing was pushed to before the owner confirmed it")

	conf := x.c.Post(t, "/v1/connect/links/"+l2.Get("id").Str()+"/confirm", nil).Expect(t, 200)
	Eq(t, conf, "confirmed link status", conf.J.Get("status").Str(), "linked")
	Eq(t, conf, "confirmed link product", conf.J.Get("product_id").Str(), x.pTitle.ID)
	x.linkTitle = conf.J.Get("id").Str()
	// confirming twice changes nothing
	x.c.Post(t, "/v1/connect/links/"+x.linkTitle+"/confirm", nil).Expect(t, 200, 409)

	// owletly leads stock: both linked listings get owletly's quantity on their channel
	x.waitChannel(t, x.shop, x.pSKU.ID, 5)
	x.waitChannel(t, x.daraz, x.pTitle.ID, 4)
}

// ---------------------------------------------------------------------------------------------------------
// c. publish owletly products to both channels
// ---------------------------------------------------------------------------------------------------------

func (x *connectRun) publishToBoth(t *testing.T) {
	x.pPub = x.newProduct(t, "E2E-PUB-"+strings.ToUpper(x.e.RunID), "E2E Indigo Kurta "+x.e.RunID, 250000, 3)
	x.pLast = x.newProduct(t, "E2E-LAST-"+strings.ToUpper(x.e.RunID), "E2E Muslin Stole "+x.e.RunID, 90000, 1)
	ids := []string{x.pPub.ID, x.pLast.ID}
	for _, conn := range []storeConn{x.shop, x.daraz} {
		r := x.c.Post(t, "/v1/connect/connections/"+conn.ID+"/publish", map[string]any{"product_ids": ids}).Expect(t, 200)
		Eq(t, r, conn.Platform+" products published", r.J.Get("published").Int(), int64(2))
		for _, p := range []wsProduct{x.pPub, x.pLast} {
			l := x.link(t, conn.ID, p.ID)
			Eq(t, r, "published listing match", l.Get("match_method").Str(), "published")
			Eq(t, r, "published listing SKU", l.Get("external_sku").Str(), p.SKU)
		}
		// publishing again updates the same listing (no duplicate on the channel)
		first := x.link(t, conn.ID, x.pPub.ID).Get("external_variant_id").Str()
		x.c.Post(t, "/v1/connect/connections/"+conn.ID+"/publish", map[string]any{"product_ids": []string{x.pPub.ID}}).Expect(t, 200)
		n := 0
		for _, l := range x.links(t, conn.ID) {
			if l.Get("product_id").Str() == x.pPub.ID {
				n++
				Eq(t, r, "re-published variant id", l.Get("external_variant_id").Str(), first)
			}
		}
		Eq(t, r, conn.Platform+" listings of the re-published product", n, 1)
		x.waitChannel(t, conn, x.pPub.ID, 3)
		x.waitChannel(t, conn, x.pLast.ID, 1)
	}
}

// ---------------------------------------------------------------------------------------------------------
// d. an order imports exactly once: webhook, the webhook again (same id, new id), and the poll
// ---------------------------------------------------------------------------------------------------------

func (x *connectRun) orderImportedOnce(t *testing.T) {
	shopVariant := x.link(t, x.shop.ID, x.pPub.ID).Get("external_variant_id").Str()
	phone := Phone(1)
	o := x.simOrder(t, x.shop, map[string]any{"lines": line(shopVariant, 1), "phone": phone, "name": "Shopify Buyer " + x.e.RunID})
	x.dExt = o.Get("external_id").Str()
	Eq(t, nil, "simulated order status", o.Get("status").Str(), "paid")

	// the simulator delivered order.created already; at once the platform delivers it again (same event id: an
	// at-least-once retry) and a second notification with a new id, while the owner's "Sync now" polls the orders
	key := x.e.commerceHookKey()
	var evID string
	x.e.Eventually(t, "the order.created webhook to reach the inbox", func() (*Res, bool) {
		ws, r := x.inbox(t, x.shop.ID, x.dExt)
		for _, w := range ws {
			if w.Get("topic").Str() == "order.created" {
				evID = w.Get("event_id").Str()
			}
		}
		return r, evID != ""
	})
	known := x.runIDs(t, x.shop.ID)
	var wg sync.WaitGroup
	answers := make([]*Res, 3)
	wg.Add(3)
	go func() {
		defer wg.Done()
		answers[0] = x.commerceHook(t, key, x.shop, evID, "order.created", x.dExt, time.Now())
	}()
	go func() {
		defer wg.Done()
		answers[1] = x.commerceHook(t, key, x.shop, "e2e-"+x.e.Uniq("evt"), "order.updated", x.dExt, time.Now())
	}()
	go func() {
		defer wg.Done()
		answers[2] = x.c.call(http.MethodPost, "/v1/connect/connections/"+x.shop.ID+"/sync", map[string]any{"streams": []string{"orders"}, "full": true}, nil)
	}()
	wg.Wait()
	answers[0].Expect(t, 200)
	Eq(t, answers[0], "the same webhook again", answers[0].J.Get("status").Str(), "duplicate")
	answers[1].Expect(t, 200)
	Eq(t, answers[1], "a second notification", answers[1].J.Get("status").Str(), "queued")
	answers[2].Expect(t, 202)

	// a forged delivery and a stale one are refused before anything is stored
	x.commerceHook(t, "not-the-key", x.shop, "e2e-"+x.e.Uniq("forged"), "order.created", x.dExt, time.Now()).Expect(t, 401)
	x.commerceHook(t, key, x.shop, "e2e-"+x.e.Uniq("stale"), "order.created", x.dExt, time.Now().Add(-time.Hour)).Expect(t, 401)

	link := x.waitImported(t, x.shop, x.dExt)
	x.dOrder = link.Get("order_id").Str()
	poll := x.waitRun(t, x.shop.ID, "orders_pull", known)
	Eq(t, nil, "the poll's status", poll.Get("status").Str(), "succeeded")
	x.e.Eventually(t, "every delivery of the order's webhooks to be processed", func() (*Res, bool) {
		ws, r := x.inbox(t, x.shop.ID, x.dExt)
		ids := map[string]bool{}
		done := true
		for _, w := range ws {
			ids[w.Get("event_id").Str()] = true
			done = done && w.Get("status").Str() == "processed" && !w.Get("body_retained").Bool()
		}
		return r, done && ids[evID] && len(ws) >= 2 // the redelivered event id is stored once
	})

	// exactly one order link, one sales order, one reservation, one books payment
	ls, r := x.orderLinks(t, x.shop.ID, x.dExt)
	Eq(t, r, "order links of the channel order", len(ls), 1)
	Eq(t, r, "payment recorded", ls[0].Get("payment_recorded").Bool(), true)
	Eq(t, r, "platform collected", ls[0].Get("platform_collected").Bool(), true)
	sos, r := x.salesOrdersOf(t, x.dExt)
	Eq(t, r, "sales orders of the channel order", len(sos), 1)
	so := x.order(t, x.dOrder)
	Eq(t, so, "order channel", so.J.Get("channel").Str(), "marketplace")
	Eq(t, so, "order status", so.J.Get("status").Str(), "ready_for_dispatch")
	Eq(t, so, "order source platform", so.J.Get("source.marketplace.platform").Str(), "shopify")
	Eq(t, so, "order total = the channel's", so.J.Get("total_minor").Int(), o.Get("total.minor").Int())
	Eq(t, so, "order paid by the channel", so.J.Get("paid_minor").Int(), o.Get("total.minor").Int())
	Eq(t, so, "order due", so.J.Get("due_minor").Int(), int64(0))
	Eq(t, so, "order reservation", so.J.Get("reservation_status").Str(), "active")
	Eq(t, so, "buyer phone (from the channel)", so.J.Get("customer.phone").Str(), E164(phone))
	x.dContact = x.waitContact(t, x.dOrder)
	s, sr := x.stock(t, x.pPub.ID)
	Eq(t, sr, "reserved once", s.Reserved, int64(1))
	Eq(t, sr, "available", s.Available, int64(2))
	pays := x.e.BooksPayments(t, x.c, x.dOrder)
	Eq(t, pays, "books payments of the order", len(pays.J.Get("data").Arr()), 1)
	pay := pays.J.Get("data.0")
	Eq(t, pays, "books payment method", pay.Get("method").Str(), "platform")
	Eq(t, pays, "books payment direction", pay.Get("direction").Str(), "inbound")
	Eq(t, pays, "books payment amount", pay.Get("amount_minor").Int(), o.Get("total.minor").Int())
	// the channel's money is booked per connection since 2026-12-05 (two stores of one platform may share an order id):
	// "<platform>:<first 12 hex digits of SHA-256(connection id)>:<order id>"
	connTag := sha256.Sum256([]byte(x.shop.ID))
	Eq(t, pays, "books payment reference", pay.Get("ref").Str(), "shopify:"+hex.EncodeToString(connTag[:])[:12]+":"+x.dExt)

	// owletly's new quantity reaches both channels (Daraz never saw the sale)
	x.waitChannel(t, x.shop, x.pPub.ID, 2)
	x.waitChannel(t, x.daraz, x.pPub.ID, 2)
	rs, rr := x.runs(t, x.shop.ID)
	for _, ru := range rs {
		Check(t, rr, ru.Get("status").Str() != "failed", "a sync run failed: %s", ru)
	}
}

// ---------------------------------------------------------------------------------------------------------
// e. a cancellation on the channel releases stock
// ---------------------------------------------------------------------------------------------------------

func (x *connectRun) cancellationReleases(t *testing.T) {
	v := x.link(t, x.daraz.ID, x.pPub.ID).Get("external_variant_id").Str()
	o := x.simOrder(t, x.daraz, map[string]any{"lines": line(v, 1), "phone": Phone(1), "name": "Daraz Buyer " + x.e.RunID})
	ext := o.Get("external_id").Str()
	link := x.waitImported(t, x.daraz, ext)
	Eq(t, nil, "Daraz ships its own orders", link.Get("fulfilled_by_channel").Bool(), true)
	oid := link.Get("order_id").Str()
	x.waitStock(t, x.pPub.ID, "the Daraz order to reserve its unit", func(s StockLevel) bool { return s.Reserved == 2 && s.Available == 1 })
	x.waitChannel(t, x.shop, x.pPub.ID, 1)
	x.waitChannel(t, x.daraz, x.pPub.ID, 1)

	x.setStatus(t, x.daraz, ext, "cancelled")
	so := x.waitOrderStatus(t, oid, "cancelled")
	Check(t, so, strings.Contains(so.J.Get("cancel_reason").Str()+so.J.Get("status_reason").Str(), "daraz"), "the cancellation does not say it came from Daraz")
	Eq(t, so, "reservation after the cancellation", so.J.Get("reservation_status").Str(), "released")
	x.waitStock(t, x.pPub.ID, "the cancelled order's unit to be released", func(s StockLevel) bool { return s.Reserved == 1 && s.Available == 2 })
	x.waitChannel(t, x.shop, x.pPub.ID, 2)
	x.waitChannel(t, x.daraz, x.pPub.ID, 2)
	ls, r := x.orderLinks(t, x.daraz.ID, ext)
	Eq(t, r, "order links of the cancelled order", len(ls), 1)
	Eq(t, r, "external status", ls[0].Get("external_status").Str(), "cancelled")

	// a Shopify order the buyer already paid (Shopify collected the money) is cancelled on Shopify, which pays the
	// buyer back itself before any payout: the stock comes back, the money leaves the clearing account again and the
	// owner is not asked to refund anything
	sv := x.link(t, x.shop.ID, x.pPub.ID).Get("external_variant_id").Str()
	po := x.simOrder(t, x.shop, map[string]any{"lines": line(sv, 1), "phone": Phone(1), "name": "Paid Then Cancelled " + x.e.RunID})
	pext := po.Get("external_id").Str()
	pl := x.waitImported(t, x.shop, pext)
	poid := pl.Get("order_id").Str()
	clearingBefore := x.clearing(t, x.shop.ID).Get("balance_minor").Int()
	x.waitStock(t, x.pPub.ID, "the paid order to reserve its unit", func(s StockLevel) bool { return s.Reserved == 2 && s.Available == 1 })
	x.setStatus(t, x.shop, pext, "cancelled")
	pso := x.waitOrderStatus(t, poid, "cancelled")
	x.waitStock(t, x.pPub.ID, "the paid-then-cancelled order's unit to be released", func(s StockLevel) bool { return s.Reserved == 1 && s.Available == 2 })
	x.e.Eventually(t, "the channel's refund to reach books and sales", func() (*Res, bool) {
		ls, r := x.orderLinks(t, x.shop.ID, pext)
		pso = x.order(t, poid)
		return r, len(ls) == 1 && ls[0].Get("settlement").Str() == "refunded" && pso.J.Get("paid_minor").Int() == 0
	})
	Eq(t, pso, "refund due on an order the channel refunded", pso.J.Get("refund_due_minor").Int(), int64(0))
	pays := x.e.BooksPayments(t, x.c, poid)
	var in, out int64
	for _, p := range pays.J.Get("data").Arr() {
		if p.Get("direction").Str() == "outbound" {
			out += p.Get("amount_minor").Int()
			Check(t, pays, p.Get("refund_of").Str() != "", "the channel refund is not linked to the payment it refunds")
		} else {
			in += p.Get("amount_minor").Int()
		}
	}
	Check(t, pays, in == po.Get("total.minor").Int() && out == in, "books: collected %d, refunded %d (want the order total twice)", in, out)
	cl := x.clearing(t, x.shop.ID)
	Eq(t, nil, "clearing after the channel refunded the order", cl.Get("balance_minor").Int(), clearingBefore-po.Get("total.minor").Int())
	for _, o := range cl.Get("orders").Arr() {
		Check(t, nil, o.Get("external_order_id").Str() != pext, "the refunded order is still owed in the clearing view")
	}
	x.waitChannel(t, x.shop, x.pPub.ID, 2)
	x.waitChannel(t, x.daraz, x.pPub.ID, 2)
}

// ---------------------------------------------------------------------------------------------------------
// f. oversell: two channels sell the last unit at once
// ---------------------------------------------------------------------------------------------------------

func (x *connectRun) oversell(t *testing.T) {
	conns := []storeConn{x.shop, x.daraz}
	variants := make([]string, 2)
	for i, c := range conns {
		variants[i] = x.link(t, c.ID, x.pLast.ID).Get("external_variant_id").Str()
	}
	answers := make([]*Res, 2)
	// both orders reach owletly at once; the Shopify buyer ordered 30 s earlier on Shopify, so the last-unit tie-break
	// (earlier channel time, lastunit.go) is decided by the scenario and not by which request the server ran first by a
	// millisecond: Shopify keeps the unit and the Daraz order waits for the owner's approval (a marketplace is never
	// cancelled automatically). Step g relies on the Shopify order staying paid; the automatic cancellation of a losing
	// Shopify order is covered by connect's TestLastUnitDecisions.
	placedAgo := []int{30, 0}
	var wg sync.WaitGroup
	for i := range conns {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			answers[i] = x.c.call(http.MethodPost, "/v1/connect/connections/"+conns[i].ID+"/simulate", map[string]any{"action": "order",
				"order": map[string]any{"lines": line(variants[i], 1), "phone": Phone(1), "name": fmt.Sprintf("Last unit buyer %d %s", i, x.e.RunID),
					"placed_seconds_ago": placedAgo[i]}}, nil)
		}(i)
	}
	wg.Wait()
	exts := make([]string, 2)
	orders := make([]string, 2)
	for i, a := range answers {
		recordTrail(t, a)
		a.Expect(t, 200)
		exts[i] = a.J.Get("order.external_id").Str()
	}
	// both channel orders are recorded (the channels sold them); exactly one holds the unit
	for i, c := range conns {
		orders[i] = x.waitImported(t, c, exts[i]).Get("order_id").Str()
	}
	active := 0
	for _, id := range orders {
		if x.order(t, id).J.Get("reservation_status").Str() == "active" {
			active++
		}
	}
	Eq(t, nil, "orders holding the last unit", active, 1)
	s, sr := x.stock(t, x.pLast.ID)
	Check(t, sr, s.Available == 0 && s.Reserved == 1 && s.OnHand == 1, "stock after the oversell: %+v", s)

	// the oversell guard: an open alert, the product paused on EVERY channel and pushed 0
	var alert J
	x.e.Eventually(t, "an oversell alert for the product", func() (*Res, bool) {
		r := x.c.Get(t, "/v1/connect/alerts?status=open").Expect(t, 200)
		a, ok := r.J.Get("data").Find(func(a J) bool { return a.Get("product_id").Str() == x.pLast.ID && a.Get("source").Str() == "import" })
		alert = a
		return r, ok
	})
	x.alertID = alert.Get("id").Str()
	Eq(t, nil, "listings paused by the guard", alert.Get("links_paused").Int(), int64(2))
	// the last-unit contest: the Shopify order (earlier on its channel) keeps the unit; the Daraz order waits for the owner
	var lu J
	x.e.Eventually(t, "the last-unit decision for the product", func() (*Res, bool) {
		r := x.c.Get(t, "/v1/connect/last-unit").Expect(t, 200)
		d, ok := r.J.Get("data").Find(func(d J) bool { return d.Get("product_id").Str() == x.pLast.ID })
		lu = d
		return r, ok
	})
	Check(t, nil, lu.Get("loser_order_id").Str() == orders[1] && lu.Get("winner_order_id").Str() == orders[0] &&
		lu.Get("action").Str() == "owner_approval" && lu.Get("status").Str() == "pending_approval",
		"want the Daraz order waiting for the owner and the Shopify order keeping the unit: %s", lu)
	Check(t, nil, alert.Get("order_id").Str() == orders[0] || alert.Get("order_id").Str() == orders[1], "the alert names the oversold order: %s", alert)
	for _, c := range conns {
		l := x.link(t, c.ID, x.pLast.ID)
		Check(t, nil, l.Get("paused").Bool() && l.Get("paused_reason").Str() == "oversell", "%s listing not paused for oversell: %s", c.Platform, l)
		x.waitChannel(t, c, x.pLast.ID, 0)
	}
	// another product is unaffected
	Check(t, nil, !x.link(t, x.shop.ID, x.pPub.ID).Get("paused").Bool(), "the guard paused an unrelated product")

	// the owner restocks, resumes both listings and resolves the alert: both channels sell again
	x.receive(t, x.pLast, 2)
	for _, c := range conns {
		l := x.link(t, c.ID, x.pLast.ID)
		r := x.c.Patch(t, "/v1/connect/links/"+l.Get("id").Str(), map[string]any{"paused": false}).Expect(t, 200)
		Eq(t, r, "resumed", r.J.Get("paused").Bool(), false)
	}
	for _, c := range conns {
		x.waitChannel(t, c, x.pLast.ID, 2)
	}
	res := x.c.Post(t, "/v1/connect/alerts/"+x.alertID+"/resolve", nil).Expect(t, 200)
	Eq(t, res, "alert status", res.J.Get("status").Str(), "resolved")
}

// ---------------------------------------------------------------------------------------------------------
// g. a channel payout reaches books exactly once, and only when final
// ---------------------------------------------------------------------------------------------------------

func (x *connectRun) payoutReachesBooks(t *testing.T) {
	// what Shopify collected and has not paid out: the paid, not cancelled orders of the connection
	all := x.c.Get(t, "/v1/connect/orders?connection_id="+x.shop.ID).Expect(t, 200)
	var gross int64
	var exts []string
	for _, o := range all.J.Get("data").Arr() {
		if o.Get("platform_collected").Bool() && o.Get("payment_recorded").Bool() && o.Get("external_status").Str() != "cancelled" {
			gross += o.Get("total_minor").Int()
			exts = append(exts, o.Get("external_order_id").Str())
		}
	}
	Check(t, all, len(exts) == 2, "want the two paid Shopify orders (steps d and f), got %v", exts)
	cl := x.clearing(t, x.shop.ID)
	Eq(t, nil, "clearing outstanding before the payout", cl.Get("outstanding_minor").Int(), gross)
	Eq(t, nil, "clearing ledger balance before the payout", cl.Get("balance_minor").Int(), gross)

	// the payout leaves Shopify (in transit): recorded, not booked
	po := x.c.Post(t, "/v1/connect/connections/"+x.shop.ID+"/simulate", map[string]any{"action": "payout", "status": "in_transit"}).Expect(t, 200)
	ext := po.J.Get("payout.external_id").Str()
	Eq(t, po, "simulated payout gross", po.J.Get("payout.gross.minor").Int(), gross)
	fees, net := po.J.Get("payout.fees.minor").Int(), po.J.Get("payout.net.minor").Int()
	Check(t, po, fees > 0 && net == gross-fees-po.J.Get("payout.shipping.minor").Int(), "payout figures do not add up")
	var payout J
	x.e.Eventually(t, "the in-transit payout to be recorded", func() (*Res, bool) {
		r := x.c.Get(t, "/v1/connect/payouts?connection_id="+x.shop.ID).Expect(t, 200)
		p, ok := r.J.Get("data").Find(func(p J) bool { return p.Get("external_payout_id").Str() == ext })
		payout = p
		return r, ok
	})
	x.payoutID = payout.Get("id").Str()
	Eq(t, nil, "payout status", payout.Get("status").Str(), "in_transit")
	Eq(t, nil, "in-transit payout posting", payout.Get("posting_status").Str(), "pending")
	Check(t, nil, !payout.Get("journal_entry_id").Exists(), "a payout in transit was booked: %s", payout)
	Eq(t, nil, "connect entries before the payout is final", len(x.payoutEntries(t, ext)), 0)
	Eq(t, nil, "clearing while in transit", x.clearing(t, x.shop.ID).Get("balance_minor").Int(), gross)

	// paid (the poll reads it): booked once
	x.c.Post(t, "/v1/connect/connections/"+x.shop.ID+"/simulate", map[string]any{"action": "payout_status", "external_payout_id": ext, "status": "paid"}).Expect(t, 200)
	x.syncNow(t, x.shop.ID, map[string]any{"streams": []string{"payouts"}})
	var detail *Res
	x.e.Eventually(t, "the paid payout to be booked", func() (*Res, bool) {
		detail = x.c.Get(t, "/v1/connect/payouts/"+x.payoutID).Expect(t, 200)
		return detail, detail.J.Get("posting_status").Str() == "posted"
	})
	Eq(t, detail, "posting version", detail.J.Get("posting_version").Int(), int64(1))
	x.payoutEntry = detail.J.Get("journal_entry_id").Str()
	Check(t, detail, x.payoutEntry != "", "a posted payout without its journal entry")
	saleLines := 0
	for _, l := range detail.J.Get("lines").Arr() {
		if l.Get("type").Str() == "sale" {
			saleLines++
		}
	}
	Eq(t, detail, "payout sale lines", saleLines, len(exts))

	// read again and again (poll, the payout webhook, a new notification): nothing is booked twice
	key := x.e.commerceHookKey()
	known := x.runIDs(t, x.shop.ID)
	x.syncNow(t, x.shop.ID, map[string]any{"streams": []string{"payouts"}, "full": true})
	x.commerceHook(t, key, x.shop, "e2e-"+x.e.Uniq("payout"), "payout.created", ext, time.Now()).Expect(t, 200)
	x.waitRun(t, x.shop.ID, "payouts_pull", known)
	x.e.Eventually(t, "the payout webhook to be processed", func() (*Res, bool) {
		ws, r := x.inbox(t, x.shop.ID, ext)
		done := len(ws) >= 1
		for _, w := range ws {
			done = done && w.Get("status").Str() == "processed"
		}
		return r, done
	})
	again := x.c.Get(t, "/v1/connect/payouts/"+x.payoutID).Expect(t, 200)
	Eq(t, again, "posting version after re-reads", again.J.Get("posting_version").Int(), int64(1))
	Eq(t, again, "journal entry after re-reads", again.J.Get("journal_entry_id").Str(), x.payoutEntry)
	Eq(t, again, "reversals", len(again.J.Get("reversal_entry_ids").Arr()), 0)
	Eq(t, again, "payouts on the connection", len(x.c.Get(t, "/v1/connect/payouts?connection_id="+x.shop.ID).Expect(t, 200).J.Get("data").Arr()), 1)
	Eq(t, again, "books entries of the payout", len(x.payoutEntries(t, ext)), 1)

	// the entry: Dr bank (net) + Dr platform fees = Cr the connection's clearing account (gross)
	er, lines := entryByCode(t, x.c, x.payoutEntry)
	Eq(t, er, "Dr bank 1110 (net)", lines["1110"], net)
	Eq(t, er, "Dr platform fees 6330", lines["6330"], fees)
	Eq(t, er, "Cr clearing "+x.shop.Clearing, lines[x.shop.Clearing], -gross)
	Eq(t, er, "entry source", er.J.Get("source_module").Str(), "connect")

	// the orders are settled by the payout; nothing is owed any more; books balance
	for _, e := range exts {
		ls, r := x.orderLinks(t, x.shop.ID, e)
		Eq(t, r, "order settled by", ls[0].Get("settlement").Str(), "payout")
		Eq(t, r, "order settled by the payout", ls[0].Get("settled_payout_id").Str(), x.payoutID)
	}
	cl = x.clearing(t, x.shop.ID)
	Eq(t, nil, "clearing outstanding after the payout", cl.Get("outstanding_minor").Int(), int64(0))
	Eq(t, nil, "clearing ledger balance after the payout", cl.Get("balance_minor").Int(), int64(0))
	x.e.LedgerBalancedFor(t, x.c)
}

// clearing returns the clearing view of one connection.
func (x *connectRun) clearing(t *testing.T, conn string) J {
	t.Helper()
	r := x.c.Get(t, "/v1/connect/clearing?connection_id="+conn).Expect(t, 200)
	v, ok := r.J.Get("data").Find(func(v J) bool { return v.Get("connection_id").Str() == conn })
	Check(t, r, ok && v.Get("books_available").Bool(), "no clearing view for connection %s", conn)
	return v
}

// payoutEntries lists the workspace's connect journal entries about a payout.
func (x *connectRun) payoutEntries(t *testing.T, externalPayoutID string) []J {
	t.Helper()
	r := x.c.Get(t, "/v1/books/entries?source_module=connect&limit=200").Expect(t, 200)
	var out []J
	for _, en := range r.J.Get("data").Arr() {
		if strings.Contains(en.Get("memo").Str(), externalPayoutID) {
			out = append(out, en)
		}
	}
	return out
}

// ---------------------------------------------------------------------------------------------------------
// h. merchant-shipped COD → shield; channel-fulfilled → never a courier
// ---------------------------------------------------------------------------------------------------------

func (x *connectRun) codAndChannelFulfilled(t *testing.T) {
	// the merchant-shipped COD order is booked with a courier automatically (shield.auto_dispatch), which also proves a
	// channel-fulfilled order is never auto-dispatched; switched on for this fresh workspace and this step only (the
	// other steps keep their orders ready for dispatch)
	x.e.OpsTenantFlag(t, "shield.auto_dispatch", x.w.ID, true)
	// P2j (NEW-20): automatic courier booking of a channel's orders is the merchant's per-connection switch, off by
	// default; the owner switches it on for the Shopify store
	sw := x.c.Patch(t, "/v1/connect/connections/"+x.shop.ID, map[string]any{"auto_courier_booking": true}).Expect(t, 200)
	Eq(t, sw, "auto courier booking", sw.J.Get("settings.auto_courier_booking").Bool(), true)
	// a COD order on the Shopify store: the merchant ships it, so shield verifies it like any COD order
	x.hPhone = Phone(1) // no courier history: a new customer, auto-approved by the default policy
	v := x.link(t, x.shop.ID, x.pSKU.ID).Get("external_variant_id").Str()
	o := x.simOrder(t, x.shop, map[string]any{"lines": line(v, 1), "phone": x.hPhone, "name": "COD Buyer " + x.e.RunID, "payment_method": "cod"})
	ext := o.Get("external_id").Str()
	link := x.waitImported(t, x.shop, ext)
	Eq(t, nil, "COD order collected by the channel", link.Get("platform_collected").Bool(), false)
	Eq(t, nil, "COD order shipped by the channel", link.Get("fulfilled_by_channel").Bool(), false)
	x.hOrder = link.Get("order_id").Str()
	so := x.waitOrderStatus(t, x.hOrder, "dispatched")
	Eq(t, so, "shield decision", so.J.Get("risk_decision").Str(), "auto_approve")
	Check(t, so, so.J.Get("risk_assessment_id").Str() != "", "the COD order carries no shield assessment")
	Check(t, so, so.J.Get("courier").Str() != "" && so.J.Get("tracking_id").Str() != "", "the dispatched COD order has no courier / tracking")
	Eq(t, so, "COD due", so.J.Get("due_minor").Int(), o.Get("total.minor").Int())
	seen := map[string]bool{}
	for _, h := range so.J.Get("history").Arr() {
		seen[h.Get("to_status").Str()] = true
	}
	Check(t, so, seen["pending_verification"] && seen["ready_for_dispatch"], "the COD order skipped verification: %v", seen)
	x.hContact = x.waitContact(t, x.hOrder)
	// the courier's tracking goes back to the channel
	x.e.Eventually(t, "the fulfillment to be pushed to Shopify", func() (*Res, bool) {
		ls, r := x.orderLinks(t, x.shop.ID, ext)
		return r, len(ls) == 1 && ls[0].Get("fulfillment_pushed_at").Exists()
	})
	x.c.Post(t, "/v1/connect/orders/"+x.hOrder+"/ready-to-ship", nil).Problem(t, 422, "not_channel_fulfilled")

	// a Daraz order: Daraz ships it (and collects the cash): no COD verification, never a courier
	dv := x.link(t, x.daraz.ID, x.pTitle.ID).Get("external_variant_id").Str() // the confirmed title match
	do := x.simOrder(t, x.daraz, map[string]any{"lines": line(dv, 1), "phone": Phone(1), "name": "Daraz FBD Buyer " + x.e.RunID})
	dext := do.Get("external_id").Str()
	dl := x.waitImported(t, x.daraz, dext)
	Eq(t, nil, "Daraz order fulfilled by the channel", dl.Get("fulfilled_by_channel").Bool(), true)
	x.darazOrder = dl.Get("order_id").Str()
	dso := x.waitOrderStatus(t, x.darazOrder, "ready_for_dispatch")
	Eq(t, dso, "no shield assessment for a channel-fulfilled order", dso.J.Get("risk_decision").Str(), "")
	x.c.Post(t, "/v1/shield/shipments", map[string]any{"order_id": x.darazOrder}).Problem(t, 409, "channel_fulfilled")
	// auto-dispatch is on (it booked the COD order above): the Daraz order still never gets a courier
	time.Sleep(3 * time.Second) // a negative check: give shield's auto-dispatch a chance it must not take
	dso = x.order(t, x.darazOrder)
	Eq(t, dso, "channel-fulfilled order after auto-dispatch had its chance", dso.J.Get("status").Str(), "ready_for_dispatch")
	Eq(t, dso, "channel-fulfilled order courier", dso.J.Get("courier").Str(), "")
	// run 4: the merchant cannot hand it to a courier either; Daraz collects the cash (nothing due from the buyer to
	// the merchant, the total owed by Daraz through clearing); the console's filters find it
	x.c.Post(t, "/v1/sales/orders/"+x.darazOrder+"/transition", map[string]any{"to": "dispatched", "courier": "steadfast",
		"tracking_id": "E2E-" + x.e.RunID}).Problem(t, 409, "channel_fulfilled")
	Eq(t, dso, "Daraz COD: nothing due from the buyer", dso.J.Get("due_minor").Int(), int64(0))
	Eq(t, dso, "Daraz COD: owed by Daraz", dso.J.Get("channel_due_minor").Int(), dso.J.Get("total_minor").Int())
	Eq(t, dso, "Daraz COD: the buyer pays Daraz on delivery", dso.J.Get("source.marketplace.payment_method").Str(), "cod")
	byPlatform := x.c.Get(t, "/v1/sales/orders?platform=daraz&connection_id="+x.daraz.ID+"&limit=100").Expect(t, 200)
	Check(t, byPlatform, len(byPlatform.J.Get("data").Arr()) >= 1 && byPlatform.J.Get("data.0.source.marketplace.platform").Str() == "daraz",
		"the sales platform / connection filter did not find the Daraz order")
	byOrder := x.c.Get(t, "/v1/connect/orders?order_id="+x.darazOrder).Expect(t, 200)
	Eq(t, byOrder, "order links of one order", len(byOrder.J.Get("data").Arr()), 1)

	// the owner marks it packed: Daraz allocates its carrier, tracking and label; owletly records them
	rts := x.c.Post(t, "/v1/connect/orders/"+x.darazOrder+"/ready-to-ship", nil).Expect(t, 200)
	Check(t, rts, rts.J.Get("channel_carrier").Str() != "" && rts.J.Get("channel_tracking").Str() != "" && rts.J.Get("channel_label_ref").Str() != "" &&
		rts.J.Get("rts_at").Exists(), "ready to ship did not record Daraz's shipment")
	dso = x.order(t, x.darazOrder)
	Eq(t, dso, "tracking on the order", dso.J.Get("tracking_id").Str(), rts.J.Get("channel_tracking").Str())
	again := x.c.Post(t, "/v1/connect/orders/"+x.darazOrder+"/ready-to-ship", nil).Expect(t, 200)
	Eq(t, again, "ready to ship is idempotent", again.J.Get("channel_tracking").Str(), rts.J.Get("channel_tracking").Str())

	// Daraz ships and delivers it, then pays the collected cash into the clearing account (recorded, never held)
	x.setStatus(t, x.daraz, dext, "shipped")
	x.waitOrderStatus(t, x.darazOrder, "dispatched")
	x.setStatus(t, x.daraz, dext, "delivered")
	x.waitOrderStatus(t, x.darazOrder, "delivered")
	x.e.Eventually(t, "Daraz's collected cash to be recorded", func() (*Res, bool) {
		ls, r := x.orderLinks(t, x.daraz.ID, dext)
		return r, len(ls) == 1 && ls[0].Get("payment_recorded").Bool()
	})
	pays := x.e.BooksPayments(t, x.c, x.darazOrder)
	Eq(t, pays, "books payments of the Daraz order", len(pays.J.Get("data").Arr()), 1)
	Eq(t, pays, "Daraz cash method", pays.J.Get("data.0.method").Str(), "platform")
	Eq(t, nil, "Daraz clearing owes the delivered order", x.clearing(t, x.daraz.ID).Get("balance_minor").Int(), do.Get("total.minor").Int())
}

// ---------------------------------------------------------------------------------------------------------
// i. Meta: Page + Instagram + WhatsApp in one click, an inbound Messenger message, the agent, CAPI
// ---------------------------------------------------------------------------------------------------------

var (
	checkboxRe = regexp.MustCompile(`<input type="(?:checkbox|radio)" name="([a-z_]+)" value="([^"]+)"`)
	stateRe    = regexp.MustCompile(`<input type="hidden" name="state" value="([^"]+)">`)
)

// metaConsent answers Meta's TEST consent page (GET the page; POST the owner's choice) and returns the redirect.
func (x *connectRun) metaConsent(t *testing.T, kind string) (start *Res, back *url.URL, offered map[string][]string) {
	t.Helper()
	start = x.c.Post(t, "/v1/connect/meta/"+kind+"/start", map[string]any{"return_path": "/apps/channels"}).Expect(t, 201)
	Eq(t, start, "meta mode", start.J.Get("mode").Str(), "simulator")
	cu, err := url.Parse(start.J.Get("consent_url").Str())
	Check(t, start, err == nil && cu.Path == "/public/v1/closer/meta/consent", "no TEST consent page for Meta %s", kind)
	page := x.e.Public.Get(t, cu.RequestURI()).Expect(t, 200)
	Check(t, page, strings.Contains(string(page.Body), "TEST") && !strings.Contains(strings.ToLower(string(page.Body)), `type="password"`),
		"Meta's consent page must say TEST and never ask for a password")
	offered = map[string][]string{}
	for _, m := range checkboxRe.FindAllStringSubmatch(string(page.Body), -1) {
		offered[m[1]] = append(offered[m[1]], m[2])
	}
	st := stateRe.FindStringSubmatch(string(page.Body))
	Check(t, page, len(st) == 2 && st[1] == start.J.Get("state").Str(), "Meta's consent form does not carry the state")
	form := url.Values{"state": {st[1]}, "decision": {"allow"}}
	for k, vs := range offered {
		if kind == "whatsapp" {
			form.Set(k, vs[0]) // one number
			continue
		}
		form[k] = vs // every Page and Instagram account offered
	}
	dec := x.e.Public.Do(t, http.MethodPost, cu.RequestURI(), form.Encode(), Header("Content-Type", "application/x-www-form-urlencoded")).Expect(t, http.StatusSeeOther)
	back, err = url.Parse(dec.Header.Get("Location"))
	Check(t, dec, err == nil && back.Query().Get("code") != "", "Meta's consent page did not return a code")
	return start, back, offered
}

func (x *connectRun) meta(t *testing.T) {
	st := x.c.Get(t, "/v1/connect/meta")
	if st.Status == 404 {
		t.Skip("GET /v1/connect/meta does not exist on the running stack (Meta connect not deployed)")
	}
	st.Expect(t, 200)
	if !st.J.Get("enabled").Bool() || st.J.Get("mode").Str() != "simulator" {
		t.Skipf("Meta connect is not enabled in simulator mode on this stack (enabled=%v mode=%s)", st.J.Get("enabled").Bool(), st.J.Get("mode").Str())
	}

	// Facebook Login for Business: every Page and Instagram account the owner ticks
	start, back, offered := x.metaConsent(t, "facebook")
	Check(t, start, len(offered["page_ids"]) >= 1 && len(offered["ig_ids"]) >= 1, "the consent page offers no Page / Instagram account: %v", offered)
	fb := x.c.Post(t, "/v1/connect/meta/facebook/complete", map[string]any{"state": start.J.Get("state").Str(), "code": back.Query().Get("code")}).Expect(t, 200, 201)
	noSecrets(t, fb)
	var messenger J
	for _, a := range fb.J.Get("assets").Arr() {
		if a.Get("channel").Str() == "messenger" && messenger.Raw() == nil {
			messenger = a
		}
		if a.Get("channel").Str() == "messenger" || a.Get("channel").Str() == "instagram" {
			Check(t, fb, a.Get("status").Str() == "active" && a.Get("subscription_state").Str() == "subscribed" && a.Get("token_valid").Bool() &&
				strings.HasPrefix(a.Get("token_hint").Str(), "••••"), "Meta asset not connected and subscribed: %s", a)
			x.metaAssets = append(x.metaAssets, a.Get("id").Str())
		}
	}
	Check(t, fb, messenger.Raw() != nil, "no Messenger asset after connecting the Page")
	// the consent's code is single use
	x.c.Post(t, "/v1/connect/meta/facebook/complete", map[string]any{"state": start.J.Get("state").Str(), "code": back.Query().Get("code")}).Expect(t, 400, 401, 404, 409, 410, 422)

	// WhatsApp Embedded Signup: the shop's own number, registered with a PIN
	ws, wback, _ := x.metaConsent(t, "whatsapp")
	q := wback.Query()
	wa := x.c.Post(t, "/v1/connect/meta/whatsapp/complete", map[string]any{"state": ws.J.Get("state").Str(), "code": q.Get("code"),
		"waba_id": q.Get("waba_id"), "phone_number_id": q.Get("phone_number_id"), "business_id": q.Get("business_id"), "pin": "246810"}).Expect(t, 200, 201)
	noSecrets(t, wa)
	waAsset, ok := wa.J.Get("assets").Find(func(a J) bool { return a.Get("channel").Str() == "whatsapp" })
	Check(t, wa, ok && waAsset.Get("registration_state").Str() == "registered" && waAsset.Get("subscription_state").Str() == "subscribed",
		"the WhatsApp number is not registered and subscribed")
	x.metaAssets = append(x.metaAssets, waAsset.Get("id").Str())
	accts := x.c.Get(t, "/v1/closer/channel-accounts").Expect(t, 200)
	for _, ch := range []string{"messenger", "instagram", "whatsapp"} {
		_, ok := accts.J.Get("data").Find(func(a J) bool { return a.Get("channel").Str() == ch && a.Get("status").Str() == "connected" })
		Check(t, accts, ok, "closer has no connected %s account", ch)
	}

	// a buyer writes to the Page on Messenger: the message reaches closer's inbox and the agent answers it
	psid := "PSID-" + x.e.Uniq("e2e")
	sim := x.c.Post(t, "/v1/connect/meta/simulate", map[string]any{"asset_id": messenger.Get("id").Str(), "sender_id": psid,
		"sender_name": "Meta Buyer " + x.e.RunID, "text": x.pPub.Name + " ache? dam koto?"}).Expect(t, 200)
	Eq(t, sim, "inbound stored", sim.J.Get("stored").Int(), int64(1))
	x.convID = sim.J.Get("conversation_id").Str()
	conv := x.c.Get(t, "/v1/closer/conversations/"+x.convID).Expect(t, 200)
	Eq(t, conv, "conversation channel", conv.J.Get("channel").Str(), "messenger")
	Eq(t, conv, "a real (not sandbox) conversation", conv.J.Get("sandbox").Bool(), false)
	Eq(t, conv, "conversation thread", conv.J.Get("external_thread_id").Str(), psid)
	inboxList := x.c.Get(t, "/v1/closer/conversations?limit=50").Expect(t, 200)
	_, inInbox := inboxList.J.Get("data").Find(func(c J) bool { return c.Get("id").Str() == x.convID })
	Check(t, inboxList, inInbox, "the Messenger conversation is not in closer's inbox")
	var reply J
	msgs := x.e.Eventually(t, "the agent to answer the Messenger message", func() (*Res, bool) {
		r := x.c.Get(t, "/v1/closer/conversations/"+x.convID+"/messages?limit=20").Expect(t, 200)
		m, ok := r.J.Get("data").Find(func(m J) bool { return m.Get("direction").Str() == "out" && m.Get("status").Str() == "sent" })
		reply = m
		return r, ok
	})
	Eq(t, msgs, "reply sender", reply.Get("sender").Str(), "ai")
	conv = x.c.Get(t, "/v1/closer/conversations/"+x.convID).Expect(t, 200)
	Check(t, conv, conv.J.Get("window_open").Bool(), "the 24-hour window is not open after the buyer wrote")
	in, _ := time.Parse(time.RFC3339Nano, conv.J.Get("last_inbound_at").Str())
	out, _ := time.Parse(time.RFC3339Nano, reply.Get("created_at").Str())
	Check(t, msgs, !in.IsZero() && !out.Before(in) && out.Sub(in) < 24*time.Hour, "the reply is not inside the 24-hour window (in %s, out %s)", in, out)
	Soft(t, msgs, MentionsAmount(reply.Get("body").Str(), x.pPub.Price), "the agent's reply does not quote the product's price %s: %q", Taka(x.pPub.Price), reply.Get("body").Str())

	// the buyer orders through the checkout link of that conversation: a Purchase for the Conversions API (counted from
	// here: the conversation itself may already have produced other events, such as InitiateCheckout)
	capiNow := x.c.Get(t, "/v1/connect/meta").Expect(t, 200)
	capiBefore := capiNow.J.Get("capi.sent_24h").Int() + capiNow.J.Get("capi.pending").Int()
	ln := x.c.Post(t, "/v1/checkout/links", map[string]any{"cart": []map[string]any{{"product_id": x.pPub.ID, "qty": "1"}}, "channel": "messenger",
		"conversation_id": x.convID}).Expect(t, 201)
	tok := LinkToken(ln.J.Get("url").Str())
	// the same phone as the Shopify COD buyer: that person now also bought through owletly (kept at disconnect, step j)
	sub := x.e.Submit(t, tok, SubmitBody(Customer{Name: "Meta Buyer " + x.e.RunID, Phone: x.hPhone, Line1: "House 12, Road 5", Area: "Dhanmondi",
		District: "Dhaka"}, []Line{{ProductID: x.pPub.ID, Qty: 1}}, "cod", ""))
	mo := x.c.Get(t, "/v1/sales/orders/by-number/"+url.PathEscape(sub.J.Get("order_number").Str())).Expect(t, 200)
	Eq(t, mo, "order source conversation", mo.J.Get("source.conversation_id").Str(), x.convID)
	x.waitOrderStatus(t, mo.J.Get("id").Str(), "ready_for_dispatch", "dispatched")
	x.e.Eventually(t, "a Purchase Conversions API event for the Meta-sourced order", func() (*Res, bool) {
		r := x.c.Get(t, "/v1/connect/meta").Expect(t, 200)
		return r, r.J.Get("capi.sent_24h").Int()+r.J.Get("capi.pending").Int() == capiBefore+1 && r.J.Get("capi.failed_24h").Int() == 0
	})
	// marketplace orders are never sent to Meta (that platform's buyers are not Meta's): a new Shopify order adds none
	v := x.link(t, x.shop.ID, x.pPub.ID).Get("external_variant_id").Str()
	so := x.simOrder(t, x.shop, map[string]any{"lines": line(v, 1), "phone": Phone(1), "name": "Not Meta " + x.e.RunID})
	x.waitImported(t, x.shop, so.Get("external_id").Str())
	time.Sleep(2 * time.Second) // a negative check: the CAPI consumer had its chance
	after := x.c.Get(t, "/v1/connect/meta").Expect(t, 200)
	Eq(t, after, "Conversions API events after a marketplace order", after.J.Get("capi.sent_24h").Int()+after.J.Get("capi.pending").Int(), capiBefore+1)
	noSecrets(t, after)
}

// ---------------------------------------------------------------------------------------------------------
// l. ops: the platform flag and the per-connection kill switch stop sync; resync brings it back
// ---------------------------------------------------------------------------------------------------------

func (x *connectRun) opsFlagsAndKill(t *testing.T) {
	e := x.e
	// stock to sell: both channels show it
	x.receive(t, x.pPub, 3)
	x.e.Eventually(t, "the restock to be available", func() (*Res, bool) {
		s, r := x.stock(t, x.pPub.ID)
		return r, s.Available >= 3
	})
	base, _ := x.stock(t, x.pPub.ID)
	a := base.Available
	x.waitChannel(t, x.shop, x.pPub.ID, a)
	x.waitChannel(t, x.daraz, x.pPub.ID, a)
	dv := x.link(t, x.daraz.ID, x.pPub.ID).Get("external_variant_id").Str()
	sv := x.link(t, x.shop.ID, x.pPub.ID).Get("external_variant_id").Str()

	// the operator switches Daraz off for this workspace (flag connect.daraz.enabled): nothing syncs with Daraz
	restore := e.OpsTenantFlag(t, "connect.daraz.enabled", x.w.ID, false)
	e.Eventually(t, "Daraz to show as switched off", func() (*Res, bool) {
		r := x.c.Get(t, "/v1/connect/platforms").Expect(t, 200)
		v, _ := r.J.Get("data").Find(func(j J) bool { return j.Get("platform").Str() == "daraz" })
		return r, !v.Get("enabled").Bool()
	})
	x.receive(t, x.pPub, 2)
	x.waitChannel(t, x.shop, x.pPub.ID, a+2) // Shopify still syncs
	off := x.simOrder(t, x.daraz, map[string]any{"lines": line(dv, 1), "phone": Phone(1), "name": "Flag Off Buyer " + x.e.RunID})
	offExt := off.Get("external_id").Str()
	e.Eventually(t, "the webhook of the switched-off platform to be left aside", func() (*Res, bool) {
		ws, r := x.inbox(t, x.daraz.ID, offExt)
		return r, len(ws) == 1 && ws[0].Get("status").Str() == "ignored"
	})
	ls, r := x.orderLinks(t, x.daraz.ID, offExt)
	Eq(t, r, "orders imported from a switched-off platform", len(ls), 0)
	got, cr := x.channelQty(t, x.daraz.ID, dv)
	Eq(t, cr, "Daraz while switched off: no push, only its own sale", got, a-1)
	x.c.Post(t, "/v1/connect/connections/"+x.daraz.ID+"/publish", map[string]any{"product_ids": []string{x.pPub.ID}}).Problem(t, 422, "publish_unavailable")

	// back on: the resync action (ops) imports what was missed and pushes the stock
	restore()
	e.OpsAction(t, "connect", "connect.resync_connection", x.w.ID, map[string]any{"connection_id": x.daraz.ID})
	x.waitImported(t, x.daraz, offExt)
	x.waitStock(t, x.pPub.ID, "the resynced Daraz order to reserve its unit", func(s StockLevel) bool { return s.Available == a+1 })
	x.waitChannel(t, x.daraz, x.pPub.ID, a+1)
	x.waitChannel(t, x.shop, x.pPub.ID, a+1)

	// the per-connection kill switch (ops): Shopify stops, Daraz goes on
	k := e.OpsAction(t, "connect", "connect.kill_connection", x.w.ID, map[string]any{"connection_id": x.shop.ID, "killed": true, "reason": "e2e drill " + x.e.RunID})
	t.Cleanup(func() { // never leave the connection killed if the step fails half way
		e.Ops.call(http.MethodPost, "/ops/v1/modules/connect/actions/connect.kill_connection", map[string]any{"reason": "e2e cleanup", "confirm": true,
			"tenant_id": x.w.ID, "input": map[string]any{"connection_id": x.shop.ID, "killed": false}}, nil)
	})
	d := x.c.Get(t, "/v1/connect/connections/"+x.shop.ID).Expect(t, 200)
	Eq(t, d, "ops_killed after the kill switch", d.J.Get("ops_killed").Bool(), true)
	Check(t, k, strings.Contains(string(k.Body), "ops_killed"), "the kill action does not report the switch")
	killed := x.simOrder(t, x.shop, map[string]any{"lines": line(sv, 1), "phone": Phone(1), "name": "Killed Buyer " + x.e.RunID})
	kExt := killed.Get("external_id").Str()
	e.Eventually(t, "the webhook of the killed connection to be left aside", func() (*Res, bool) {
		ws, r := x.inbox(t, x.shop.ID, kExt)
		return r, len(ws) == 1 && ws[0].Get("status").Str() == "ignored"
	})
	ls, r = x.orderLinks(t, x.shop.ID, kExt)
	Eq(t, r, "orders imported from a killed connection", len(ls), 0)
	x.c.Post(t, "/v1/connect/connections/"+x.shop.ID+"/publish", map[string]any{"product_ids": []string{x.pPub.ID}}).Problem(t, 422, "publish_unavailable")
	x.receive(t, x.pPub, 1)
	x.waitChannel(t, x.daraz, x.pPub.ID, a+2) // Daraz is not killed
	shopShows, _ := x.channelQty(t, x.shop.ID, sv)
	Eq(t, nil, "Shopify while killed: no push, only its own sale", shopShows, a)

	e.OpsAction(t, "connect", "connect.kill_connection", x.w.ID, map[string]any{"connection_id": x.shop.ID, "killed": false, "reason": "e2e drill over"})
	e.OpsAction(t, "connect", "connect.resync_connection", x.w.ID, map[string]any{"connection_id": x.shop.ID, "streams": []string{"orders", "inventory"}})
	x.waitImported(t, x.shop, kExt)
	x.waitChannel(t, x.shop, x.pPub.ID, a+1)
	x.waitChannel(t, x.daraz, x.pPub.ID, a+1)
	// the operator's view of the module
	h := e.Ops.Get(t, "/ops/v1/modules/connect").Expect(t, 200)
	Check(t, h, h.J.Get("health").Exists(), "ops shows no health for connect")
}

// ---------------------------------------------------------------------------------------------------------
// j. disconnect: tokens gone, channel-only buyers erased, orders and books stay
// ---------------------------------------------------------------------------------------------------------

func (x *connectRun) disconnect(t *testing.T) {
	Check(t, nil, x.dContact != "" && x.hContact != "", "the contacts of steps d and h are unknown")
	ordersBefore := x.c.Get(t, "/v1/connect/orders?connection_id="+x.shop.ID).Expect(t, 200).J.Get("data").Arr()

	d := x.c.Delete(t, "/v1/connect/connections/"+x.shop.ID).Expect(t, 200)
	Eq(t, d, "status after disconnect", d.J.Get("status").Str(), "disconnected")
	noSecrets(t, d)
	det := x.c.Get(t, "/v1/connect/connections/"+x.shop.ID).Expect(t, 200)
	Eq(t, det, "status", det.J.Get("status").Str(), "disconnected")
	Check(t, det, !det.J.Get("credentials").Exists(), "the disconnected connection still has credentials: %s", det.J.Get("credentials"))
	list := x.c.Get(t, "/v1/connect/connections").Expect(t, 200)
	_, listed := list.J.Get("data").Find(func(c J) bool { return c.Get("id").Str() == x.shop.ID })
	Check(t, list, !listed, "a disconnected connection is listed by default")
	all := x.c.Get(t, "/v1/connect/connections?include_disconnected=true").Expect(t, 200)
	_, kept := all.J.Get("data").Find(func(c J) bool { return c.Get("id").Str() == x.shop.ID })
	Check(t, all, kept, "the disconnected connection is gone from history")
	// the token is gone: owletly can no longer act on the store
	x.c.Post(t, "/v1/connect/connections/"+x.shop.ID+"/simulate", map[string]any{"action": "inventory",
		"external_variant_ids": []string{"x"}}).Problem(t, 422, "credentials_missing")
	x.c.Post(t, "/v1/connect/connections/"+x.shop.ID+"/sync", map[string]any{"streams": []string{"orders"}}).Problem(t, 409, "connection_disconnected")
	ws, wr := x.inbox(t, x.shop.ID, "")
	for _, w := range ws {
		Check(t, wr, !w.Get("body_retained").Bool(), "a webhook body survived the disconnect: %s", w)
	}
	// the store's webhooks are no longer routed to the workspace
	h := x.commerceHook(t, x.e.commerceHookKey(), x.shop, "e2e-"+x.e.Uniq("after"), "order.created", x.dExt, time.Now()).Expect(t, 200)
	Eq(t, h, "a webhook after the disconnect", h.J.Get("status").Str(), "ignored")

	// the disconnect erasure: buyers who only came from Shopify are erased; one who also bought through owletly stays
	var pr J
	x.e.Eventually(t, "the disconnect erasure to complete", func() (*Res, bool) {
		r := x.c.Get(t, "/v1/connect/privacy?connection_id="+x.shop.ID).Expect(t, 200)
		p, ok := r.J.Get("data").Find(func(p J) bool { return p.Get("kind").Str() == "disconnect_erasure" })
		pr = p
		return r, ok && p.Get("status").Str() == "completed"
	})
	Check(t, nil, pr.Get("contacts_erased").Int() >= 1 && pr.Get("contacts_kept").Int() >= 1, "erasure counts: %s", pr)
	gone := x.c.Get(t, "/v1/crm/contacts/"+x.dContact)
	if gone.Status == 200 {
		Check(t, gone, gone.J.Get("phone").Str() == "" && !strings.Contains(string(gone.Body), "Shopify Buyer"), "the channel-only buyer was not erased")
	} else {
		gone.Expect(t, 404)
	}
	stay := x.c.Get(t, "/v1/crm/contacts/"+x.hContact).Expect(t, 200)
	Check(t, stay, stay.J.Get("phone").Str() != "", "a buyer who also ordered through owletly was erased")

	// orders, payouts and books stay
	after := x.c.Get(t, "/v1/connect/orders?connection_id="+x.shop.ID).Expect(t, 200)
	Eq(t, after, "order links kept", len(after.J.Get("data").Arr()), len(ordersBefore))
	so := x.order(t, x.dOrder)
	Eq(t, so, "the imported order's total", so.J.Get("source.marketplace.external_order_id").Str(), x.dExt)
	x.c.Get(t, "/v1/connect/payouts/"+x.payoutID).Expect(t, 200)
	en, _ := entryByCode(t, x.c, x.payoutEntry)
	Eq(t, en, "payout entry state", en.J.Get("state").Str(), "posted")
	Eq(t, nil, "books payment of the order", len(x.e.BooksPayments(t, x.c, x.dOrder).J.Get("data").Arr()), 1)
	x.e.LedgerBalancedFor(t, x.c)
	dz := x.c.Get(t, "/v1/connect/connections/"+x.daraz.ID).Expect(t, 200)
	Eq(t, dz, "Daraz after Shopify's disconnect", dz.J.Get("status").Str(), "active")
	// disconnecting twice is harmless
	x.c.Delete(t, "/v1/connect/connections/"+x.shop.ID).Expect(t, 200)
}

// ---------------------------------------------------------------------------------------------------------
// k. tenant isolation and RBAC
// ---------------------------------------------------------------------------------------------------------

func (x *connectRun) isolation(t *testing.T) {
	e := x.e
	ours := map[string]bool{x.shop.ID: true, x.daraz.ID: true, x.payoutID: true, x.alertID: true, x.dOrder: true, x.darazOrder: true,
		x.linkSKU: true, x.linkTitle: true, x.convID: true}
	for _, a := range x.metaAssets {
		ours[a] = true
	}
	delete(ours, "")
	for _, p := range []string{"/v1/connect/connections?include_disconnected=true", "/v1/connect/orders", "/v1/connect/payouts", "/v1/connect/alerts",
		"/v1/connect/clearing", "/v1/connect/privacy", "/v1/connect/sourcing/orders", "/v1/connect/meta", "/v1/closer/conversations?limit=100"} {
		r := e.Owner.Get(t, p).Expect(t, 200)
		for id := range ours {
			Check(t, r, !strings.Contains(string(r.Body), id), "the demo tenant sees %s in %s", id, p)
		}
	}
	// direct reads and writes on the other workspace's objects are refused as not found
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/v1/connect/connections/" + x.daraz.ID},
		{http.MethodGet, "/v1/connect/connections/" + x.daraz.ID + "/links"},
		{http.MethodGet, "/v1/connect/connections/" + x.daraz.ID + "/webhooks"},
		{http.MethodGet, "/v1/connect/connections/" + x.daraz.ID + "/runs"},
		{http.MethodGet, "/v1/connect/payouts/" + x.payoutID},
		{http.MethodPatch, "/v1/connect/connections/" + x.daraz.ID},
		{http.MethodPost, "/v1/connect/connections/" + x.daraz.ID + "/sync"},
		{http.MethodPost, "/v1/connect/connections/" + x.daraz.ID + "/publish"},
		{http.MethodPost, "/v1/connect/connections/" + x.daraz.ID + "/simulate"},
		{http.MethodPost, "/v1/connect/connections/" + x.daraz.ID + "/pause"},
		{http.MethodDelete, "/v1/connect/connections/" + x.daraz.ID},
		{http.MethodPatch, "/v1/connect/links/" + x.linkTitle},
		{http.MethodPost, "/v1/connect/links/" + x.linkTitle + "/confirm"},
		{http.MethodPost, "/v1/connect/alerts/" + x.alertID + "/resolve"},
		{http.MethodPost, "/v1/connect/orders/" + x.darazOrder + "/ready-to-ship"},
		{http.MethodGet, "/v1/sales/orders/" + x.dOrder},
	} {
		var body any
		switch {
		case strings.HasSuffix(c.path, "/simulate"):
			body = map[string]any{"action": "inventory", "external_variant_ids": []string{"x"}}
		case strings.HasSuffix(c.path, "/publish"):
			body = map[string]any{"product_ids": []string{x.pPub.ID}}
		case c.method == http.MethodPatch && strings.Contains(c.path, "/links/"):
			body = map[string]any{"paused": true}
		case c.method == http.MethodPatch:
			body = map[string]any{"display_name": "taken over"}
		case c.method == http.MethodPost:
			body = map[string]any{}
		}
		r := e.Owner.Do(t, c.method, c.path, body)
		Check(t, r, r.Status == 404, "the demo tenant reached %s %s of another workspace (HTTP %d)", c.method, c.path, r.Status)
	}
	if len(x.metaAssets) > 0 {
		r := e.Owner.Post(t, "/v1/connect/meta/simulate", map[string]any{"asset_id": x.metaAssets[0], "text": "hello"})
		Check(t, r, r.Status == 404, "the demo tenant drove another workspace's Meta asset (HTTP %d)", r.Status)
	}
	// nothing changed on the other side
	d := x.c.Get(t, "/v1/connect/connections/"+x.daraz.ID).Expect(t, 200)
	Eq(t, d, "Daraz still active", d.J.Get("status").Str(), "active")
	Eq(t, d, "Daraz not paused", d.J.Get("pause_reason").Str(), "")
	l, lr := x.linkByID(t, x.daraz.ID, x.linkTitle)
	Eq(t, lr, "link untouched", l.Get("paused").Bool(), false)

	// and the reverse: the workspace sees none of the demo tenant's connections
	demo := e.Owner.Get(t, "/v1/connect/connections").Expect(t, 200)
	mine := x.c.Get(t, "/v1/connect/connections?include_disconnected=true").Expect(t, 200)
	for _, c := range demo.J.Get("data").Arr() {
		Check(t, mine, !strings.Contains(string(mine.Body), c.Get("id").Str()), "the workspace sees the demo tenant's connection %s", c.Get("id").Str())
		x.c.Get(t, "/v1/connect/connections/"+c.Get("id").Str()).Expect(t, 404)
	}

	// RBAC: an accountant reads but never connects, publishes or drives; no credential, no access
	e.Accountant.Get(t, "/v1/connect/connections").Expect(t, 200)
	e.Accountant.Post(t, "/v1/connect/connections", map[string]any{"platform": "shopify", "shop_domain": "nope.myshopify.com"}).Expect(t, 403)
	if len(demo.J.Get("data").Arr()) > 0 {
		id := demo.J.Get("data.0.id").Str()
		e.Accountant.Post(t, "/v1/connect/connections/"+id+"/sync", map[string]any{}).Expect(t, 403)
		e.Accountant.Post(t, "/v1/connect/connections/"+id+"/simulate", map[string]any{"action": "inventory", "external_variant_ids": []string{"x"}}).Expect(t, 403)
		e.Accountant.Delete(t, "/v1/connect/connections/"+id).Expect(t, 403)
	}
	e.Accountant.Get(t, "/v1/connect/privacy").Expect(t, 403)
	e.Public.Get(t, "/v1/connect/connections").Expect(t, 401)
	e.Public.Post(t, "/v1/connect/connections/"+x.daraz.ID+"/simulate", map[string]any{"action": "inventory", "external_variant_ids": []string{"x"}}).Expect(t, 401)
}

// ---------------------------------------------------------------------------------------------------------
// m. consent approved in another browser: the starter confirms it in the console (2026-12-05 minor fixes)
// ---------------------------------------------------------------------------------------------------------

func (x *connectRun) cookielessConsentConfirmed(t *testing.T) {
	before := len(x.c.Get(t, "/v1/connect/connections?include_disconnected=true").Expect(t, 200).J.Get("data").Arr())
	x.shop2Domain = strings.ToLower(strings.ReplaceAll(x.e.Uniq("e2e-two"), "_", "-")) + ".myshopify.com"
	loc, _, _ := x.consent(t, "shopify", x.shop2Domain, "E2E Shopify two "+x.e.RunID, "allow")
	// the browser that comes back does not carry the starting browser's binding cookie
	cb := x.e.Public.Get(t, loc.RequestURI()).Expect(t, http.StatusSeeOther)
	back, err := url.Parse(cb.Header.Get("Location"))
	Check(t, cb, err == nil && back.Query().Get("connect") == "confirm" && back.Query().Get("confirm") != "" && back.Query().Get("platform") == "shopify",
		"a callback without the binding cookie must ask the starter to confirm, got %s", cb.Header.Get("Location"))
	tok := back.Query().Get("confirm")
	mid := len(x.c.Get(t, "/v1/connect/connections?include_disconnected=true").Expect(t, 200).J.Get("data").Arr())
	Check(t, cb, mid == before, "a consent waiting for confirmation created a connection")
	pend := x.c.Post(t, "/v1/connect/consent/pending", map[string]any{"confirm": tok}).Expect(t, 200)
	Eq(t, pend, "pending platform", pend.J.Get("platform").Str(), "shopify")
	noSecrets(t, pend)
	// another workspace cannot see or confirm it
	x.e.Owner.Post(t, "/v1/connect/consent/confirm", map[string]any{"confirm": tok}).Expect(t, http.StatusNotFound)
	conf := x.c.Post(t, "/v1/connect/consent/confirm", map[string]any{"confirm": tok}).Expect(t, 200)
	Eq(t, conf, "confirmation outcome", conf.J.Get("outcome").Str(), "connected")
	noSecrets(t, conf)
	id := conf.J.Get("connection.id").Str()
	d := x.c.Get(t, "/v1/connect/connections/"+id).Expect(t, 200)
	Eq(t, d, "confirmed connection status", d.J.Get("status").Str(), "active")
	Eq(t, d, "confirmed connection shop", d.J.Get("shop_domain").Str(), x.shop2Domain)
	Check(t, d, strings.HasPrefix(d.J.Get("credentials.token_hint").Str(), "••••"), "the confirmed connection has no sealed token")
	// the token is single use
	again := x.c.Post(t, "/v1/connect/consent/confirm", map[string]any{"confirm": tok})
	Check(t, again, again.Status == http.StatusNotFound || again.Status == http.StatusConflict, "a confirmation token worked twice: %d", again.Status)
	after := len(x.c.Get(t, "/v1/connect/connections?include_disconnected=true").Expect(t, 200).J.Get("data").Arr())
	Eq(t, nil, "connections after the confirmation", after, before+1)
	x.shop2 = storeConn{ID: id, Platform: "shopify", Account: d.J.Get("external_account_id").Str(), Clearing: d.J.Get("clearing_account_code").Str()}
	run := x.waitRun(t, id, "catalog_pull", nil)
	Check(t, nil, run.Get("status").Str() == "succeeded", "the confirmed connection's first catalog pull did not succeed: %s", run)
}

// ---------------------------------------------------------------------------------------------------------
// n. a shipment owed to a paused channel is caught up when the owner resumes it
// ---------------------------------------------------------------------------------------------------------

func (x *connectRun) fulfillmentCatchUp(t *testing.T) {
	x.pShip = x.newProduct(t, "E2E-SHIP-"+strings.ToUpper(x.e.RunID), "E2E Jamdani Saree "+x.e.RunID, 480000, 4)
	r := x.c.Post(t, "/v1/connect/connections/"+x.shop2.ID+"/publish", map[string]any{"product_ids": []string{x.pShip.ID}}).Expect(t, 200)
	Eq(t, r, "published to the second store", r.J.Get("published").Int(), int64(1))
	x.waitChannel(t, x.shop2, x.pShip.ID, 4)
	v := x.link(t, x.shop2.ID, x.pShip.ID).Get("external_variant_id").Str()
	o := x.simOrder(t, x.shop2, map[string]any{"lines": line(v, 1), "phone": Phone(1), "name": "Catch-up Buyer " + x.e.RunID})
	x.nExt = o.Get("external_id").Str()
	link := x.waitImported(t, x.shop2, x.nExt)
	Eq(t, nil, "a prepaid Shopify order is shipped by the merchant", link.Get("fulfilled_by_channel").Bool(), false)
	x.nOrder = link.Get("order_id").Str()
	x.waitOrderStatus(t, x.nOrder, "ready_for_dispatch")

	// the owner pauses the store, then ships the order with a courier: the shipment is owed, not lost
	p := x.c.Post(t, "/v1/connect/connections/"+x.shop2.ID+"/pause", map[string]any{"reason": "e2e catch-up " + x.e.RunID}).Expect(t, 200)
	Eq(t, p, "status after pause", p.J.Get("status").Str(), "paused")
	tracking := "E2E-TRK-" + strings.ToUpper(x.e.RunID)
	x.c.Post(t, "/v1/sales/orders/"+x.nOrder+"/transition", map[string]any{"to": "dispatched", "courier": "steadfast", "tracking_id": tracking}).Expect(t, 200)
	var due J
	x.e.Eventually(t, "the shipment to be kept due while the store is paused", func() (*Res, bool) {
		ls, r := x.orderLinks(t, x.shop2.ID, x.nExt)
		if len(ls) != 1 {
			return r, false
		}
		due = ls[0]
		return r, due.Get("fulfillment_due_at").Exists() && strings.HasPrefix(due.Get("fulfillment_error").Str(), "waiting:")
	})
	Check(t, nil, !due.Get("fulfillment_pushed_at").Exists() && strings.Contains(due.Get("fulfillment_error").Str(), "paus"),
		"a paused store received the shipment, or the reason is not given: %s", due)
	h := x.c.Get(t, "/v1/connect/connections/"+x.shop2.ID+"/health").Expect(t, 200)
	Eq(t, h, "shipments owed while the store is paused", h.J.Get("fulfillments_due").Int(), int64(1))

	// resume: the shipment owed is sent at once (the catch-up), with the courier's tracking, once. A shipment is owed
	// while fulfillment_due_at is set and fulfillment_pushed_at is not; fulfillment_due_at stays as the record of when
	// it became owed (connect.md §9)
	x.c.Post(t, "/v1/connect/connections/"+x.shop2.ID+"/resume", nil).Expect(t, 200)
	var sent J
	x.e.Eventually(t, "the shipment owed to be caught up after resume", func() (*Res, bool) {
		ls, r := x.orderLinks(t, x.shop2.ID, x.nExt)
		if len(ls) != 1 {
			return r, false
		}
		sent = ls[0]
		// the store's own status comes back with its order-updated webhook, which may land just after the push was
		// recorded (2026-12-07: the check right after pushed_at raced it): wait for both
		return r, sent.Get("fulfillment_pushed_at").Exists() && sent.Get("fulfillment_error").Str() == "" &&
			sent.Get("external_status").Str() == "shipped"
	})
	Check(t, nil, sent.Get("external_status").Str() == "shipped", "the store does not show the order shipped after the catch-up: %s", sent)
	h = x.c.Get(t, "/v1/connect/connections/"+x.shop2.ID+"/health").Expect(t, 200)
	Eq(t, h, "shipments still owed after the catch-up", h.J.Get("fulfillments_due").Int(), int64(0))
	runs, rr := x.runs(t, x.shop2.ID)
	n := 0
	for _, ru := range runs {
		if ru.Get("kind").Str() == "fulfillment_push" && ru.Get("status").Str() == "succeeded" {
			n++
		}
	}
	Eq(t, rr, "fulfillment pushes that reached the store", n, 1)
}

// ---------------------------------------------------------------------------------------------------------
// o. the channel refunds part of a paid order before it ships
// ---------------------------------------------------------------------------------------------------------

func (x *connectRun) partialRefund(t *testing.T) {
	v := x.link(t, x.shop2.ID, x.pShip.ID).Get("external_variant_id").Str()
	before := x.clearing(t, x.shop2.ID).Get("balance_minor").Int()
	o := x.simOrder(t, x.shop2, map[string]any{"lines": line(v, 2), "phone": Phone(1), "name": "Refund Buyer " + x.e.RunID})
	x.oExt = o.Get("external_id").Str()
	link := x.waitImported(t, x.shop2, x.oExt)
	Check(t, nil, link.Get("platform_collected").Bool() && link.Get("payment_recorded").Bool(), "the prepaid order's money is not recorded: %s", link)
	x.oOrder = link.Get("order_id").Str()
	total := link.Get("total_minor").Int()
	x.e.Eventually(t, "the order's money to reach the clearing account", func() (*Res, bool) {
		return nil, x.clearing(t, x.shop2.ID).Get("balance_minor").Int() == before+total
	})
	so := x.waitOrderStatus(t, x.oOrder, "ready_for_dispatch")
	Eq(t, so, "order total before the refund", so.J.Get("total_minor").Int(), total)

	// the channel pays 1,000.00 back to the buyer (a partial refund on Shopify)
	x.oRefunded = 100000
	x.c.Post(t, "/v1/connect/connections/"+x.shop2.ID+"/simulate", map[string]any{"action": "refund", "external_order_id": x.oExt,
		"amount_minor": x.oRefunded}).Expect(t, 200)
	x.e.Eventually(t, "the partial refund to be applied to the order", func() (*Res, bool) {
		ls, r := x.orderLinks(t, x.shop2.ID, x.oExt)
		return r, len(ls) == 1 && ls[0].Get("reduced_minor").Int() == x.oRefunded && ls[0].Get("payment_status").Str() == "partially_refunded"
	})
	so = x.waitOrderStatus(t, x.oOrder, "ready_for_dispatch")
	Eq(t, so, "order total after the partial refund (lowered before dispatch)", so.J.Get("total_minor").Int(), total-x.oRefunded)
	x.e.Eventually(t, "the refund to leave the clearing account", func() (*Res, bool) {
		return nil, x.clearing(t, x.shop2.ID).Get("balance_minor").Int() == before+total-x.oRefunded
	})
	// "Sync now" reads the order again: nothing is applied twice
	x.syncNow(t, x.shop2.ID, map[string]any{"streams": []string{"orders"}, "full": true})
	x.waitRun(t, x.shop2.ID, "orders_pull", nil)
	ls, r := x.orderLinks(t, x.shop2.ID, x.oExt)
	Eq(t, r, "reduced after a full re-read", ls[0].Get("reduced_minor").Int(), x.oRefunded)
	Eq(t, nil, "clearing after a full re-read", x.clearing(t, x.shop2.ID).Get("balance_minor").Int(), before+total-x.oRefunded)
	Eq(t, nil, "order total after a full re-read", x.order(t, x.oOrder).J.Get("total_minor").Int(), total-x.oRefunded)
	x.e.LedgerBalancedFor(t, x.c)
}

// ---------------------------------------------------------------------------------------------------------
// p. Shopify's compliance webhooks reach a disconnected store
// ---------------------------------------------------------------------------------------------------------

// privacyHook delivers a simulator compliance webhook (Shopify customers/redact and friends) for conn.
func (x *connectRun) privacyHook(t *testing.T, conn storeConn, eventID, topic string, privacy map[string]any) *Res {
	t.Helper()
	at := time.Now()
	raw, err := json.Marshal(map[string]any{"id": eventID, "platform": conn.Platform, "account_id": conn.Account, "topic": topic,
		"occurred_at": at.UTC().Format(time.RFC3339Nano), "privacy": privacy})
	if err != nil {
		t.Fatal(err)
	}
	return x.e.Public.Do(t, http.MethodPost, "/hooks/connect/simulator", raw, Header("X-Owletly-Signature", signTimestamped(x.e.commerceHookKey(), at, raw)),
		Header("X-Owletly-Platform", conn.Platform), Header("X-Owletly-Topic", topic), Header("X-Owletly-Account", conn.Account),
		Header("X-Owletly-Event-Id", eventID))
}

func (x *connectRun) complianceAfterDisconnect(t *testing.T) {
	x.c.Delete(t, "/v1/connect/connections/"+x.shop2.ID).Expect(t, 200)
	x.e.Eventually(t, "the second store's disconnect erasure to finish", func() (*Res, bool) {
		r := x.c.Get(t, "/v1/connect/privacy?connection_id="+x.shop2.ID).Expect(t, 200)
		p, ok := r.J.Get("data").Find(func(p J) bool { return p.Get("kind").Str() == "disconnect_erasure" })
		return r, ok && p.Get("status").Str() == "completed"
	})
	// Shopify keeps sending compliance webhooks for an uninstalled shop: customers/redact for the partial-refund buyer
	ev := "e2e-" + x.e.Uniq("redact")
	privacy := map[string]any{"request_id": "e2e-req-" + x.e.RunID, "customer_external_id": "e2e-cust-" + x.e.RunID,
		"external_order_ids": []string{x.oExt}}
	h := x.privacyHook(t, x.shop2, ev, "customer.redact", privacy).Expect(t, 200)
	Check(t, h, h.J.Get("status").Str() != "ignored", "a compliance webhook for a disconnected store was ignored: %s", h.Body)
	var pr J
	x.e.Eventually(t, "customers/redact after the disconnect to be acted on", func() (*Res, bool) {
		r := x.c.Get(t, "/v1/connect/privacy?connection_id="+x.shop2.ID).Expect(t, 200)
		p, ok := r.J.Get("data").Find(func(p J) bool { return p.Get("kind").Str() == "customer_redact" })
		pr = p
		return r, ok && p.Get("status").Str() == "completed"
	})
	Check(t, nil, pr.Get("orders_found").Int() == 1 && pr.Get("platform_request_id").Str() != "", "customers/redact counts: %s", pr)
	// the order is still on its way (ready for dispatch): it keeps what the courier needs and is erased when it
	// reaches a final status (sales' redaction rule, connect.md §9)
	so := x.order(t, x.oOrder)
	Eq(t, so, "an in-flight order is erased when it finishes, not before", so.J.Get("pii_erased_at").Exists(), false)
	total := so.J.Get("total_minor").Int()
	x.c.Post(t, "/v1/sales/orders/"+x.oOrder+"/cancel", map[string]any{"reason": "the buyer asked Shopify to cancel (e2e)"}).Expect(t, 200)
	so = x.e.Eventually(t, "the redacted buyer to leave the order once it finished", func() (*Res, bool) {
		r := x.order(t, x.oOrder)
		return r, r.J.Get("pii_erased_at").Exists() && r.J.Get("customer.phone").Str() == "" && !strings.Contains(string(r.Body), "Refund Buyer")
	})
	// the same webhook again (Shopify retries): recorded once
	x.privacyHook(t, x.shop2, ev, "customer.redact", privacy).Expect(t, 200)
	time.Sleep(time.Second)
	r := x.c.Get(t, "/v1/connect/privacy?connection_id="+x.shop2.ID).Expect(t, 200)
	n := 0
	for _, p := range r.J.Get("data").Arr() {
		if p.Get("kind").Str() == "customer_redact" {
			n++
		}
	}
	Eq(t, r, "customers/redact requests after a retry", n, 1)
	// the order and its money stay (the owner's records)
	Eq(t, so, "the redacted order's total", x.order(t, x.oOrder).J.Get("total_minor").Int(), total)
	x.e.LedgerBalancedFor(t, x.c)
}
