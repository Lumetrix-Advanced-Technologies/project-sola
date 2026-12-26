package e2e

import (
	"encoding/json"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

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
	must.NoErr(t, err)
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
