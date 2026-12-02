package e2e

import (
	"strings"
	"testing"
	"time"
)

// Scenario 3 — live commerce.
//
// The merchant goes live featuring a product under code A2; viewers comment the way Bangladeshi viewers do
// ("A2 2ta", "#A2 x1", Bangla digits "A২ ২টা"). Each claim locks stock for the lock TTL and gets a private
// reply carrying a personal checkout link; a viewer checks out through the link and the lock converts (the
// order adopts the reservation, no double hold). A second session with a 1-minute lock (and the tenant's expiry
// grace set to 0 through /ops/v1) shows the other end: an unconverted lock expires, the link dies and the stock
// is back on sale. A price question never locks anything.
func TestLiveCommerce(t *testing.T) {
	e := E2E(t)
	p := e.NewProduct(t, ProductSpec{Label: "Live Saree", ListPrice: 250000, Cost: 100000, Qty: 6})
	price, _, _ := e.Quote(t, p.ID)

	sess := e.Owner.Post(t, "/v1/live/sessions", map[string]any{"title": "E2E live " + e.RunID, "platform": "facebook",
		"featured": []map[string]any{{"code": "A2", "product_id": p.ID}}}).Expect(t, 201)
	sid := sess.J.Get("id").Str()
	Eq(t, sess, "new session status", sess.J.Get("status").Str(), "scheduled")
	st := e.Owner.Post(t, "/v1/live/sessions/"+sid+"/start", map[string]any{}).Expect(t, 200)
	Eq(t, st, "started session status", st.J.Get("status").Str(), "live")
	ttl := st.J.Get("effective_lock_ttl_minutes").Int()

	comment := func(text, author string) J {
		t.Helper()
		r := e.Owner.Post(t, "/v1/live/sessions/"+sid+"/simulate-comment", map[string]any{"text": text,
			"author_id": e.Uniq("fb-" + author), "author_name": "Viewer " + author}).Expect(t, 200, 201)
		return r.J.Get("comment")
	}

	// a price question answers, never locks
	q := comment("A2 dam koto?", "asker")
	Eq(t, sess, "price question intent", q.Get("parsed.intent").Str(), "price")
	Check(t, sess, !q.Get("claim_id").Exists(), "a price question created a claim: %s", q)

	type claimCase struct {
		text string
		qty  int64
	}
	cases := []claimCase{{"A2 2ta", 2}, {"#A2 x1", 1}, {"A২ ২টা", 2}}
	claims := make([]J, len(cases))
	for i, c := range cases {
		cm := comment(c.text, "v"+string(rune('a'+i)))
		Eq(t, sess, "parsed code of "+c.text, cm.Get("parsed.code").Str(), "A2")
		Eq(t, sess, "parsed qty of "+c.text, cm.Get("parsed.qty").Int(), c.qty)
		Eq(t, sess, "comment action of "+c.text, cm.Get("action").Str(), "claimed")
		Eq(t, sess, "claimed product", cm.Get("product_id").Str(), p.ID)
		cl := e.Owner.Get(t, "/v1/live/claims/"+cm.Get("claim_id").Str()).Expect(t, 200)
		Eq(t, cl, "claim status", cl.J.Get("status").Str(), "locked")
		Eq(t, cl, "claim qty", cl.J.Get("qty").Int(), c.qty)
		Eq(t, cl, "claim unit price == stock quote", cl.J.Get("unit_price_minor").Int(), price)
		Eq(t, cl, "claim reservation ref", cl.J.Get("reservation_ref").Str(), "live:"+cm.Get("id").Str())
		Check(t, cl, strings.Contains(cl.J.Get("checkout_url").Str(), "/"), "claim has no private checkout link")
		exp, _ := time.Parse(time.RFC3339, cl.J.Get("expires_at").Str())
		Check(t, cl, time.Until(exp) > time.Duration(ttl-1)*time.Minute && time.Until(exp) <= time.Duration(ttl)*time.Minute+5*time.Second,
			"lock expiry %s is not ~%d minutes away", exp, ttl)
		claims[i] = cl.J
		// the private reply (Meta: one per comment) carries the link
		e.Eventually(t, "private reply for "+c.text, func() (*Res, bool) {
			r := e.Owner.Get(t, "/v1/live/comments/"+cm.Get("id").Str())
			return r, r.J.Get("comment.reply_kind").Str() == "claimed" && r.J.Get("comment.reply_status").Str() == "sent"
		})
	}
	s := e.WaitStock(t, p.ID, "5 units locked by the claims", func(s StockLevel) bool { return s.Reserved == 5 })
	if s.OnHand != 6 || s.Available != 1 {
		t.Fatalf("stock after the claims: %+v, want on hand 6, reserved 5, available 1", s)
	}

	// --- the "#A2 x1" viewer checks out through the private link ---------------------------------------------
	tok := LinkToken(claims[1].Get("checkout_url").Str())
	page := e.Public.Get(t, "/public/v1/checkout/links/"+tok).Expect(t, 200)
	Eq(t, page, "live link purpose", page.J.Get("link.purpose").Str(), "live_checkout")
	Eq(t, page, "live link qty", page.J.Get("lines.0.qty").Int(), 1)
	Eq(t, page, "live link price == stock quote", page.J.Get("lines.0.unit_price_minor").Int(), price)
	cust := NewCustomer("Live Buyer "+e.RunID, 2)
	sub := e.Submit(t, tok, SubmitBody(cust, []Line{{p.ID, 1}}, "cod", ""))
	o := e.OrderByNumber(t, sub.J.Get("order_number").Str())
	oid := o.J.Get("id").Str()
	Eq(t, o, "order adopts the live reservation", o.J.Get("reservation_ref").Str(), claims[1].Get("reservation_ref").Str())
	Eq(t, o, "order live session", o.J.Get("source.live_session_id").Str(), sid)
	cl := e.Eventually(t, "the lock to convert into the order", func() (*Res, bool) {
		r := e.Owner.Get(t, "/v1/live/claims/"+claims[1].Get("id").Str())
		return r, r.J.Get("status").Str() == "ordered"
	})
	Eq(t, cl, "converted claim order", cl.J.Get("order_id").Str(), oid)
	e.WaitDispatched(t, oid)
	s = e.WaitStock(t, p.ID, "the converted unit shipped, the other locks still held", func(s StockLevel) bool {
		return s.OnHand == 5 && s.Reserved == 4
	})
	Eq(t, cl, "available while two locks are open", s.Available, int64(1))
	used := e.Public.Get(t, "/public/v1/checkout/links/"+tok)
	Check(t, used, used.Status == 200 && used.J.Get("submitted").Exists() || used.Status == 409,
		"a used live link should show the submitted order, not the form")

	// --- staff release of one lock; ending the session releases the rest --------------------------------------
	rel := e.Owner.Post(t, "/v1/live/claims/"+claims[0].Get("id").Str()+"/release", map[string]any{"reason": "e2e"}).Expect(t, 200)
	Eq(t, rel, "released claim", rel.J.Get("status").Str(), "released")
	e.WaitStock(t, p.ID, "the released lock to free its units", func(s StockLevel) bool { return s.Reserved == 2 && s.Available == 3 })
	gone := e.Public.Get(t, "/public/v1/checkout/links/"+LinkToken(claims[0].Get("checkout_url").Str()))
	Check(t, gone, gone.Status == 404, "the checkout link of a released lock still opens")
	end := e.Owner.Post(t, "/v1/live/sessions/"+sid+"/end", map[string]any{"release_locked": true}).Expect(t, 200)
	Eq(t, end, "ended session", end.J.Get("session.status").Str(), "ended")
	Eq(t, end, "end released the open lock", end.J.Get("released_claim_ids").String(), `["`+claims[2].Get("id").Str()+`"]`)
	e.WaitStock(t, p.ID, "ending the session to release the last lock", func(s StockLevel) bool { return s.Reserved == 0 && s.Available == 5 })
	stats := end.J.Get("session.stats")
	Eq(t, end, "session stats: claims", stats.Get("claims").Int(), 3)
	Eq(t, end, "session stats: ordered", stats.Get("ordered").Int(), 1)
	Eq(t, end, "session stats: released", stats.Get("released").Int(), 2)
	Eq(t, end, "session stats: revenue == the order total", stats.Get("revenue_minor").Int(), o.J.Get("total_minor").Int())

	t.Run("expired_lock", func(t *testing.T) {
		// Shortest lock the product allows: 1 minute per session, and no reservation grace for this tenant.
		e.OpsTenantSettings(t, "live", e.TenantID, map[string]any{"expiry_grace_seconds": 0})
		s2 := e.Owner.Post(t, "/v1/live/sessions", map[string]any{"title": "E2E expiry " + e.RunID, "platform": "facebook",
			"lock_ttl_minutes": 1, "featured": []map[string]any{{"code": "A2", "product_id": p.ID}}}).Expect(t, 201)
		sid2 := s2.J.Get("id").Str()
		Eq(t, s2, "session lock ttl", s2.J.Get("effective_lock_ttl_minutes").Int(), 1)
		e.Owner.Post(t, "/v1/live/sessions/"+sid2+"/start", map[string]any{}).Expect(t, 200)
		before, _ := e.Stock(t, p.ID)
		r := e.Owner.Post(t, "/v1/live/sessions/"+sid2+"/simulate-comment", map[string]any{"text": "A2 3ta",
			"author_id": e.Uniq("fb-late"), "author_name": "Late Viewer"}).Expect(t, 200, 201)
		claimID := r.J.Get("comment.claim_id").Str()
		Check(t, r, claimID != "", "no claim for \"A2 3ta\"")
		cl := e.Owner.Get(t, "/v1/live/claims/"+claimID).Expect(t, 200)
		Eq(t, cl, "short claim status", cl.J.Get("status").Str(), "locked")
		e.WaitStock(t, p.ID, "the short lock to hold 3 units", func(s StockLevel) bool { return s.Available == before.Available-3 })
		link := LinkToken(cl.J.Get("checkout_url").Str())
		e.EventuallyWithin(t, 150*time.Second, "the 1-minute lock to expire", func() (*Res, bool) {
			r := e.Owner.Get(t, "/v1/live/claims/"+claimID)
			return r, r.J.Get("status").Str() == "expired"
		})
		e.WaitStock(t, p.ID, "the expired lock to put the stock back on sale", func(s StockLevel) bool { return s.Available == before.Available })
		res := e.Owner.Get(t, "/v1/stock/reservations?ref="+cl.J.Get("reservation_ref").Str()).Expect(t, 200)
		rv, ok := res.J.Get("data").Find(func(x J) bool { return x.Get("ref").Str() == cl.J.Get("reservation_ref").Str() })
		Check(t, res, ok, "the lock's reservation is gone from stock")
		// Two expiry paths race at the lock's TTL (grace 0): stock's own reservation TTL job ("expired") and live's claim
		// expiry job, which releases the reservation ("released", reason "released"). Either frees the stock — what
		// the shopper and the merchant see — and the claim is expired either way; the reservation's end state depends
		// on which job ran first (reported to the live / stock owners, 2026-12-02). Never committed, never active.
		Check(t, res, rv.Get("state").Str() == "expired" || rv.Get("state").Str() == "released",
			"reservation state after expiry: %q (want expired, or released by live's expiry job)", rv.Get("state").Str())
		dead := e.Public.Get(t, "/public/v1/checkout/links/"+link)
		Eq(t, dead, "expired lock's link", dead.Status, 404)
		e.Owner.Post(t, "/v1/live/sessions/"+sid2+"/end", map[string]any{}).Expect(t, 200)
	})
}
