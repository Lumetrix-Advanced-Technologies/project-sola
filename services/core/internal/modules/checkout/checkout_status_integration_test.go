package checkout_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func TestStatusEndpoint(t *testing.T) {
	h := setup(t)
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit()), 201)
	orderID := h.ord.created[0]
	_ = orderID
	var oid uuid.UUID
	for id := range h.ord.orders {
		oid = id
	}
	get := func() checkout.PublicStatus {
		return testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil), 200)
	}

	type row struct {
		status contracts.OrderStatus
		stage  string
		next   string
		poll   int
	}
	for _, r := range []row{
		{contracts.StatusPendingVerification, "verifying", "none", 5},
		{contracts.StatusVoiceConfirming, "verifying", "await_call", 5},
		{contracts.StatusAdvanceRequired, "awaiting_payment", "pay_advance", 5},
		{contracts.StatusReadyForDispatch, "confirmed", "none", 60},
		{contracts.StatusDispatched, "shipped", "none", 120},
		{contracts.StatusDelivered, "delivered", "none", 0},
		{contracts.StatusCancelled, "cancelled", "none", 0},
		{contracts.StatusRefused, "returned", "none", 0},
	} {
		h.ord.setStatus(oid, r.status)
		st := get()
		if st.Status != r.status || st.Stage != r.stage || st.NextAction.Type != r.next || st.PollAfterSeconds != r.poll {
			t.Errorf("%s: %+v", r.status, st)
		}
	}

	// pay_advance without a link yet: the action is known, the payment page is not
	h.ord.setStatus(oid, contracts.StatusAdvanceRequired)
	if st := get(); st.NextAction.PaymentURL != "" || st.NextAction.AmountMinor != nil {
		t.Errorf("no advance link yet: %+v", st.NextAction)
	}
	// shield issues the advance-fee link through the port: now the status carries the payment URL and amount
	fee := money.BDT(7000)
	advURL, advTok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee, Channel: contracts.ChannelMessenger, TTL: 24 * time.Hour})
	st := get()
	if st.NextAction.Type != "pay_advance" || st.NextAction.PaymentURL != advURL || st.NextAction.AmountMinor == nil || *st.NextAction.AmountMinor != 7000 ||
		st.NextAction.Currency != "BDT" || st.NextAction.ExpiresAt == nil {
		t.Errorf("pay_advance = %+v", st.NextAction)
	}
	adv := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+advTok, nil), 200)
	if adv.Link.Purpose != "advance_fee" || adv.Advance == nil || adv.Advance.AmountMinor != 7000 || adv.Advance.Paid || len(adv.Advance.Methods) != 1 ||
		adv.Status == nil || adv.Status.OrderNumber != res.OrderNumber || adv.Lines != nil {
		t.Errorf("advance page = %+v", adv)
	}
	if rec := h.pub(t, "POST", "/links/"+advTok+"/submit", goodSubmit()); rec.Code != 422 || code(rec) != "link_purpose_mismatch" {
		t.Errorf("submitting an advance link: %d %s", rec.Code, rec.Body.String())
	}

	// tracking appears once there is a parcel
	h.ord.setStatus(oid, contracts.StatusDispatched)
	h.ord.setTracking(oid, "steadfast", "SF123456")
	if st := get(); st.Tracking == nil || st.Tracking.Courier != "steadfast" || st.Tracking.TrackingID != "SF123456" {
		t.Errorf("tracking = %+v", st.Tracking)
	}
	// the status page never carries contact details
	body := h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil).Body.String()
	for _, secret := range []string{"01712345678", "House 12", "Nusrat"} {
		if strings.Contains(body, secret) {
			t.Errorf("status leaks %q", secret)
		}
	}
	// a plain order-status link works the same through GET link
	view := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+res.PublicStatusToken, nil), 200)
	if view.Link.Purpose != "order_status" || view.Status == nil || view.Status.OrderNumber != res.OrderNumber || view.Lines != nil {
		t.Errorf("status link view = %+v", view)
	}
	// an order that vanished is a 404, not a 500
	delete(h.ord.orders, oid)
	if rec := h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil); rec.Code != 404 {
		t.Errorf("missing order: %d", rec.Code)
	}
	// a cart link that never produced an order has no status
	_, open := h.issue(t, h.cart(cl(h.hoodie, 1)))
	if rec := h.pub(t, "GET", "/orders/"+open+"/status", nil); rec.Code != 404 {
		t.Errorf("status of an unused cart link: %d", rec.Code)
	}
}

func TestAdvanceAndLiveLinksAreIdempotent(t *testing.T) {
	h := setup(t)
	oid := uuid.New()
	fee := money.BDT(7000)
	in := contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee, TTL: 24 * time.Hour}
	u1, t1 := h.issue(t, in)
	u2, t2 := h.issue(t, in)
	if u1 != u2 || t1 != t2 {
		t.Fatal("re-issuing the same advance fee must return the same link")
	}
	// a different fee supersedes the old link
	fee2 := money.BDT(12000)
	in.Amount = &fee2
	_, t3 := h.issue(t, in)
	if t3 == t1 {
		t.Fatal("a new amount needs a new link")
	}
	if rec := h.pub(t, "GET", "/links/"+t1, nil); rec.Code != 404 || code(rec) != "link_revoked" {
		t.Errorf("superseded link: %d %s", rec.Code, rec.Body.String())
	}
	if view := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+t3, nil), 200); view.Advance.AmountMinor != 12000 {
		t.Errorf("new link amount = %+v", view.Advance)
	}
	h.env.Drain(t)
	if n := count(h.events(t, "checkout.link."), "checkout.link.revoked"); n != 1 {
		t.Errorf("revoked events = %d", n)
	}

	// the live lock: one link per reservation
	live := contracts.LinkInput{Purpose: contracts.LinkLiveCheckout, ReservationRef: "live:cmt-1", Cart: []contracts.CartLine{cl(h.saree, 1)}, TTL: 10 * time.Minute,
		LiveSessionID: ptr(uuid.New())}
	_, l1 := h.issue(t, live)
	_, l2 := h.issue(t, live)
	if l1 != l2 {
		t.Fatal("one live link per reservation")
	}
	info, err := h.links.ResolveLink(context.Background(), l1)
	if err != nil || info.Purpose != contracts.LinkLiveCheckout || info.ReservationRef != "live:cmt-1" || info.LiveSessionID == nil || info.Channel != contracts.ChannelLiveStream ||
		time.Until(info.ExpiresAt) > 0 && info.ExpiresAt.Sub(h.env.Clock.Now()) != 10*time.Minute {
		t.Errorf("live info = %+v, %v", info, err)
	}
	// and it expires with the lock: 11 minutes later the link is dead
	h.env.Clock.Advance(11 * time.Minute)
	if rec := h.pub(t, "GET", "/links/"+l1, nil); rec.Code != 404 || code(rec) != "link_expired" {
		t.Errorf("live link after the lock expired: %d %s", rec.Code, rec.Body.String())
	}
}

func ptr[T any](v T) *T { return &v }

func TestEventConsumers(t *testing.T) {
	h := setup(t)
	oid := h.ord.addDraft("Rahim Uddin", "+8801712345678", contracts.OrderLineInput{ProductID: h.hoodie.ID, Qty: qty.Int(1)}).ID
	fee := money.BDT(7000)
	_, advTok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee})
	_, statusTok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkOrderStatus, OrderID: &oid})
	_, liveTok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkLiveCheckout, ReservationRef: "live:cmt-9", Cart: []contracts.CartLine{cl(h.saree, 1)}, TTL: 10 * time.Minute})
	_, otherLive := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkLiveCheckout, ReservationRef: "live:cmt-10", Cart: []contracts.CartLine{cl(h.saree, 1)}, TTL: 10 * time.Minute})
	state := func(tok string) string {
		rec := h.pub(t, "GET", "/links/"+tok, nil)
		if rec.Code != 200 {
			return code(rec)
		}
		return testkit.JSON[checkout.PublicLink](t, rec).Link.State
	}

	// live.lock.expired revokes exactly the link of that reservation (and a duplicate delivery is harmless)
	for i := 0; i < 2; i++ {
		h.publish(t, "live.lock.expired", map[string]any{"lock_id": uuid.NewString(), "reservation_ref": "live:cmt-9"})
	}
	if state(liveTok) != "link_revoked" || state(otherLive) != "open" {
		t.Errorf("after live.lock.expired: lock-9 %s, lock-10 %s", state(liveTok), state(otherLive))
	}
	h.publish(t, "live.lock.released", map[string]any{"lock_id": uuid.NewString(), "reservation_ref": "live:cmt-10", "by": "merchant"})
	if state(otherLive) != "link_revoked" {
		t.Errorf("after live.lock.released: %s", state(otherLive))
	}
	h.env.Drain(t)
	revs := h.events(t, "checkout.link.revoked")
	if len(revs) != 2 || revs[0].Data["reason"] != "live_lock_expired" || revs[1].Data["reason"] != "live_lock_released" {
		t.Errorf("revoked events = %+v", revs)
	}

	// a cancelled order loses its actionable links but keeps the tracking link ("cancelled" is the answer it shows)
	h.publish(t, "sales.order.cancelled", map[string]any{"order_id": oid, "reason": "customer"})
	if state(advTok) != "link_revoked" || state(statusTok) != "open" {
		t.Errorf("after sales.order.cancelled: advance %s, status %s", state(advTok), state(statusTok))
	}

	// shield.advance_fee.paid completes the advance link; a late "expired" for the same order cannot undo it
	oid2 := uuid.New()
	_, adv2 := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid2, Amount: &fee})
	h.publish(t, "shield.advance_fee.paid", map[string]any{"advance_fee_id": uuid.NewString(), "order_id": oid2, "amount_minor": 7000, "currency": "BDT", "wallet_provider": "bkash", "trx_id": "TX1"})
	h.publish(t, "shield.advance_fee.paid", map[string]any{"advance_fee_id": uuid.NewString(), "order_id": oid2, "amount_minor": 7000, "currency": "BDT", "wallet_provider": "bkash", "trx_id": "TX1"})
	h.publish(t, "shield.advance_fee.expired", map[string]any{"advance_fee_id": uuid.NewString(), "order_id": oid2, "action": "manual_review"})
	if state(adv2) != "submitted" {
		t.Errorf("paid advance link: %s", state(adv2))
	}
	if view := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+adv2, nil), 200); !view.Advance.Paid {
		t.Error("advance page does not say paid")
	}
	if n := count(h.events(t, "checkout.link.completed"), "checkout.link.completed"); n != 1 {
		t.Errorf("completed events = %d, want exactly 1 (duplicate delivery must not republish)", n)
	}
	// ... and shield.advance_fee.expired revokes an unpaid one
	oid3 := uuid.New()
	_, adv3 := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid3, Amount: &fee})
	h.publish(t, "shield.advance_fee.expired", map[string]any{"advance_fee_id": uuid.NewString(), "order_id": oid3, "action": "manual_review"})
	if state(adv3) != "link_revoked" {
		t.Errorf("expired advance link: %s", state(adv3))
	}
}

func TestDraftOrderLink(t *testing.T) {
	h := setup(t)
	draft := h.ord.addDraft("Rafiul Karim", "+8801811223344", contracts.OrderLineInput{ProductID: h.saree.ID, Qty: qty.Int(2)})
	// staff sends the customer a "confirm your order" link for a draft they typed in the console
	rec := h.api(t, "sales", "POST", "/links", map[string]any{"order_id": draft.ID, "channel": "whatsapp"})
	created := testkit.StatusJSON[checkout.CreatedLink](t, rec, 201)
	token := created.URL[strings.LastIndex(created.URL, "/")+1:]
	if created.Link.Kind != "order" || created.Link.Purpose != "checkout" || created.Link.OrderID == nil {
		t.Fatalf("created = %+v", created.Link)
	}

	view := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200)
	if len(view.Lines) != 1 || view.Lines[0].Editable || view.Lines[0].MaxQty != qty.Int(2) || view.Prefill.Name != "Rafiul Karim" || view.Prefill.PhoneMasked != "01•••••3344" ||
		!view.Prefill.HasAddress || view.QuoteErr != nil || view.Delivery == nil {
		t.Errorf("draft view = %+v / %+v", view.Lines, view.Prefill)
	}
	// its lines are fixed, a voucher cannot be bolted on
	rec = h.pub(t, "POST", "/links/"+token+"/submit", with(goodSubmit(), map[string]any{"lines": []any{map[string]any{"product_id": h.saree.ID, "qty": "3"}}}))
	if rec.Code != 422 || code(rec) != "qty_edit_disabled" {
		t.Errorf("edit lines of a draft: %d %s", rec.Code, rec.Body.String())
	}
	if rec = h.pub(t, "POST", "/links/"+token+"/submit", with(goodSubmit(), map[string]any{"voucher_code": "WELCOME10"})); rec.Code != 422 || code(rec) != "voucher_not_applicable" {
		t.Errorf("voucher on a draft: %d %s", rec.Code, rec.Body.String())
	}

	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+token+"/submit", with(goodSubmit(), map[string]any{"phone": "01811223344"})), 201)
	if res.Outcome != "order_updated" || res.OrderNumber != draft.Number || res.Status != contracts.StatusPendingVerification {
		t.Fatalf("result = %+v", res)
	}
	if h.ord.createCount() != 0 || len(h.ord.addrs) != 1 || h.ord.addrs[0].Addr.District != "Dhaka" || h.ord.addrs[0].Addr.Line1 != "House 12, Road 5" ||
		len(h.ord.trans) != 1 || h.ord.trans[0].To != contracts.StatusPendingVerification {
		t.Errorf("order calls: created=%d addrs=%+v trans=%+v", h.ord.createCount(), h.ord.addrs, h.ord.trans)
	}
	again := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+token+"/submit", with(goodSubmit(), map[string]any{"phone": "01811223344"})), 200)
	if !again.Replayed || len(h.ord.trans) != 1 {
		t.Errorf("replay = %+v, transitions %d", again, len(h.ord.trans))
	}

	// an order that was confirmed some other way meanwhile cannot be confirmed twice
	draft2 := h.ord.addDraft("Imran Kabir", "+8801911223355", contracts.OrderLineInput{ProductID: h.hoodie.ID, Qty: qty.Int(1)})
	_, tok2 := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkCheckout, OrderID: &draft2.ID})
	h.ord.setStatus(draft2.ID, contracts.StatusPendingVerification)
	view = testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok2, nil), 200)
	if view.QuoteErr == nil || view.QuoteErr.Code != "order_not_draft" || view.Delivery != nil {
		t.Errorf("confirmed draft view = %+v", view.QuoteErr)
	}
	if rec = h.pub(t, "POST", "/links/"+tok2+"/submit", with(goodSubmit(), map[string]any{"phone": "01911223355"})); rec.Code != 422 || code(rec) != "order_not_draft" {
		t.Errorf("confirming twice: %d %s", rec.Code, rec.Body.String())
	}
}
