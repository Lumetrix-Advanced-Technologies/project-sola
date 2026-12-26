package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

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
