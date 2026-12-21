package e2e

import (
	"testing"
)

// Scenario 4 — gamification to order.
//
// The marketer runs a spin-the-wheel campaign (a single 10%-off prize, so every play wins) and sends a known
// customer a personal game link; the customer plays on the public page and wins a voucher; they order through a
// checkout link with the voucher (the discount is applied by sales and the voucher is redeemed by play in the
// order's transaction). The order is then cancelled before dispatch and the voucher is released and usable
// again. The customer's phone ends in 7 (mixed courier history), so shield sends the order to voice
// confirmation and the simulated call goes unanswered: the order stays cancellable.
func TestPlayVoucher(t *testing.T) {
	e := E2E(t)
	p := e.NewProduct(t, ProductSpec{Label: "Three-piece", ListPrice: 240000, Cost: 110000, Qty: 3})
	price, _, _ := e.Quote(t, p.ID)
	cust := NewCustomer("Player "+e.RunID, 7)
	ct := e.Owner.Post(t, "/v1/crm/contacts", map[string]any{"name": cust.Name, "phone": cust.Phone}).Expect(t, 201)
	contactID := ct.J.Get("id").Str()

	camp := e.Owner.Post(t, "/v1/play/campaigns", map[string]any{"kind": "spin_wheel", "name": "E2E spin " + e.RunID,
		"prizes": []map[string]any{{"label": "10% off", "type": "percent_off", "value": 1000, "weight": 100, "validity_days": 7}}}).Expect(t, 201)
	cid := camp.J.Get("id").Str()
	Eq(t, camp, "new campaign status", camp.J.Get("status").Str(), "draft")
	act := e.Owner.Post(t, "/v1/play/campaigns/"+cid+"/activate", map[string]any{}).Expect(t, 200)
	Eq(t, act, "activated campaign", act.J.Get("status").Str(), "active")

	link := e.Owner.Post(t, "/v1/play/campaigns/"+cid+"/links", map[string]any{"contact_id": contactID}).Expect(t, 201)
	Eq(t, link, "first link is new", link.J.Get("reused").Bool(), false)
	again := e.Owner.Post(t, "/v1/play/campaigns/"+cid+"/links", map[string]any{"contact_id": contactID}).Expect(t, 200)
	Eq(t, again, "issuing again returns the live link", again.J.Get("id").Str(), link.J.Get("id").Str())
	tok := link.J.Get("token").Str()

	game := e.Public.Get(t, "/public/v1/play/games/"+tok).Expect(t, 200)
	Eq(t, game, "game state", game.J.Get("state").Str(), "ready")
	Eq(t, game, "can play", game.J.Get("can_play").Bool(), true)
	Check(t, game, game.Header.Get("Cache-Control") == "no-store", "public game page is cacheable")
	// BUG-0625: the seller header comes from checkout (the real Links port's MerchantBrand), footer on by default
	Check(t, game, game.J.Get("merchant.name").Str() != "", "the game page does not name the seller")
	Check(t, game, game.J.Get("merchant.show_powered_by").Bool(), "the game page hides \"Powered by owletly\" by default")
	key := e.Uniq("spin")
	play := e.Public.Post(t, "/public/v1/play/games/"+tok+"/play", map[string]any{}, Idem(key)).OK(t)
	Eq(t, play, "outcome", play.J.Get("outcome").Str(), "win")
	code := play.J.Get("voucher_code").Str()
	Check(t, play, code != "", "a win without a voucher code")
	rep := e.Public.Post(t, "/public/v1/play/games/"+tok+"/play", map[string]any{}, Idem(key)).OK(t)
	Eq(t, rep, "a retried tap replays the same voucher", rep.J.Get("voucher_code").Str(), code)
	e.Public.Post(t, "/public/v1/play/games/"+tok+"/play", map[string]any{}).Problem(t, 409, "already_played")

	vouchers := e.Owner.Get(t, "/v1/play/vouchers?campaign_id="+cid+"&contact_id="+contactID).Expect(t, 200)
	Eq(t, vouchers, "one voucher for the player", len(vouchers.J.Get("data").Arr()), 1)
	v := vouchers.J.Get("data.0")
	vid := v.Get("id").Str()
	Eq(t, vouchers, "voucher status", v.Get("status").Str(), "active")
	Eq(t, vouchers, "voucher code", v.Get("code").Str(), code)

	// --- order with the voucher -------------------------------------------------------------------------------
	discount := (price*1000 + 5000) / 10000 // 10 % (whole-taka prices: no tie to round)
	body := SubmitBody(cust, []Line{{p.ID, 1}}, "cod", code)
	ltok := e.StaffLink(t, []Line{{p.ID, 1}}, contactID)
	q := e.Public.Post(t, "/public/v1/checkout/links/"+ltok+"/quote", body).Expect(t, 200)
	Eq(t, q, "voucher applied on the quote", q.J.Get("voucher_applied").Bool(), true)
	Eq(t, q, "voucher discount on the quote", q.J.Get("totals.discount_minor").Int(), discount)
	sim := e.Owner.Post(t, "/v1/shield/simulate", map[string]any{"phone": cust.Phone, "amount_minor": q.J.Get("totals.total_minor").Int(),
		"district": cust.District}).Expect(t, 200)
	Eq(t, sim, "a phone ending in 7 (mixed courier history) is voice-confirmed", sim.J.Get("assessment.decision").Str(), "voice_confirm")

	sub := e.Submit(t, ltok, body)
	o := e.OrderByNumber(t, sub.J.Get("order_number").Str())
	oid := o.J.Get("id").Str()
	Eq(t, o, "order voucher discount", o.J.Get("voucher_discount_minor").Int(), discount)
	Eq(t, o, "voucher redeemed on the order", o.J.Get("voucher_redeemed").Bool(), true)
	Eq(t, o, "order total", o.J.Get("total_minor").Int(), price-discount+o.J.Get("delivery_charge_minor").Int())
	Eq(t, o, "order contact == the player", o.J.Get("contact_id").Str(), contactID)
	vr := e.Owner.Get(t, "/v1/play/vouchers/"+vid).Expect(t, 200)
	Eq(t, vr, "voucher status after the order", vr.J.Get("status").Str(), "redeemed")
	Eq(t, vr, "voucher order", vr.J.Get("order_id").Str(), oid)
	Eq(t, vr, "voucher realised discount", vr.J.Get("discount_minor").Int(), discount)
	other := e.StaffLink(t, []Line{{p.ID, 1}}, contactID)
	reuse := e.Public.Post(t, "/public/v1/checkout/links/"+other+"/quote", body)
	Check(t, reuse, reuse.Status == 422 || !reuse.J.Get("voucher_applied").Bool(), "a redeemed voucher was applied to a second order")

	// --- cancel before dispatch: the voucher comes back -----------------------------------------------------
	o = e.WaitOrderStatus(t, oid, "voice_confirming")
	// the risk fields arrive with shield.assessment.completed (sales consumer), just after the transition
	e.Eventually(t, "the assessment on the order", func() (*Res, bool) {
		r := e.Order(t, oid)
		return r, r.J.Get("risk_decision").Str() == "voice_confirm"
	})
	c := e.Owner.Post(t, "/v1/sales/orders/"+oid+"/cancel", map[string]any{"reason": "customer changed their mind (e2e)"}).Expect(t, 200)
	Eq(t, c, "cancelled order", c.J.Get("status").Str(), "cancelled")
	vr = e.Eventually(t, "the voucher to be released by the cancellation", func() (*Res, bool) {
		r := e.Owner.Get(t, "/v1/play/vouchers/"+vid)
		return r, r.J.Get("status").Str() == "active"
	})
	Check(t, vr, !vr.J.Get("order_id").Exists(), "released voucher still points at the cancelled order")
	Eq(t, vr, "voucher released count", vr.J.Get("released_count").Int(), 1)
	e.WaitStock(t, p.ID, "the cancelled order's reservation to be released", func(s StockLevel) bool { return s.Reserved == 0 && s.Available == 3 })
	sv := e.Eventually(t, "shield to close the verification of the cancelled order", func() (*Res, bool) {
		r := e.Owner.Get(t, "/v1/shield/orders/"+oid)
		st := r.J.Get("verification.state").Str()
		return r, st == "rejected" || st == "cancelled" || st == "closed"
	})
	_ = sv
	e.WaitContactStats(t, contactID, "the cancelled order is counted", func(s J) bool {
		return s.Get("orders_count").Int() == 1 && s.Get("cancelled_count").Int() == 1 && s.Get("ltv_minor").Int() == 0
	})
	pe := e.VerifyPulse(t, o.J, "cancelled", -1)
	Eq(t, pe, "a cancelled, never-shipped order has no revenue in pulse", pe.J.Get("revenue_ex_vat_minor").Int(), 0)
	reuse = e.Public.Post(t, "/public/v1/checkout/links/"+other+"/quote", body).Expect(t, 200)
	Eq(t, reuse, "the released voucher applies again", reuse.J.Get("voucher_applied").Bool(), true)

	stats := e.Owner.Get(t, "/v1/play/campaigns/"+cid+"/stats").Expect(t, 200)
	Check(t, stats, stats.J.String() != "", "campaign stats missing")
	e.Owner.Post(t, "/v1/play/campaigns/"+cid+"/end", map[string]any{}).Expect(t, 200)
}
