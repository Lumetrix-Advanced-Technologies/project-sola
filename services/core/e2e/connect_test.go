package e2e

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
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
	x.wh = e.DefaultWarehouse(t, x.c) // provisioned right after sign-up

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
	must.NoErr(t, err)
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
