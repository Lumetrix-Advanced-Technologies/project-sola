package checkout_test

// Regression tests from the second adversarial review (2026-11-22). Each test names the defect it pins down;
// the matching entries are in kb/architecture/modules/checkout.md §13 ("Review log (2026-11-22)").

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func tokenOf(url string) string { return url[strings.LastIndex(url, "/")+1:] }

// R11. A used link "stays submitted after its expiry because it still leads to the order status" (module doc §3.1,
// Link.State), but the token's signed expiry was checked before the row was read, so every used link died with its
// token: a live viewer who ordered at minute 9 of a 10-minute lock link and reloaded the page (or whose flaky
// network retried the submit) at minute 11 was told "this link has expired; ask the seller for a new one" instead of
// seeing the order (D-115 replay), and a paid advance-fee page turned into "expired".
func TestReview2UsedLinkOutlivesItsTokenExpiry(t *testing.T) {
	h := setup(t)
	_, tok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkLiveCheckout, ReservationRef: "live:cmt-r11",
		Cart: []contracts.CartLine{cl(h.hoodie, 1)}, TTL: 10 * time.Minute})
	h.env.Clock.Advance(9 * time.Minute)
	first := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", goodSubmit()), 201)
	h.env.Clock.Advance(2 * time.Minute) // the token's own lifetime is over

	view := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if view.Link.State != "submitted" || view.Submitted == nil || view.Submitted.OrderNumber != first.OrderNumber || view.Status == nil {
		t.Errorf("used link after its expiry = %+v", view)
	}
	again := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", goodSubmit()), 200)
	if !again.Replayed || again.OrderNumber != first.OrderNumber || again.PublicStatusToken == "" {
		t.Errorf("replay after the expiry = %+v", again)
	}
	if rec := h.pub(t, "POST", "/links/"+tok+"/submit", with(goodSubmit(), map[string]any{"phone": "01999888777"})); rec.Code != 409 || code(rec) != "link_used" {
		t.Errorf("a stranger after the expiry: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.pub(t, "POST", "/links/"+tok+"/quote", goodSubmit()); rec.Code != 409 || code(rec) != "link_used" {
		t.Errorf("quote on a used, expired link: %d %s", rec.Code, rec.Body.String())
	}
	st := testkit.StatusJSON[checkout.PublicStatus](t, h.pub(t, "GET", "/orders/"+tok+"/status", nil), 200)
	if st.OrderNumber != first.OrderNumber {
		t.Errorf("status through the used link = %+v", st)
	}
	if h.ord.createCount() != 1 {
		t.Fatalf("orders created = %d", h.ord.createCount())
	}

	// a paid advance-fee page keeps saying "paid" after its lifetime
	oid := uuid.New()
	fee := money.BDT(7000)
	_, adv := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee, TTL: time.Hour})
	h.publish(t, "shield.advance_fee.paid", map[string]any{"advance_fee_id": uuid.NewString(), "order_id": oid, "amount_minor": 7000,
		"currency": "BDT", "wallet_provider": "bkash", "trx_id": "TXR11"})
	h.env.Clock.Advance(2 * time.Hour)
	if rec := h.pub(t, "GET", "/links/"+adv, nil); rec.Code != 200 {
		t.Errorf("paid advance link after its expiry: %d %s", rec.Code, rec.Body.String())
	} else if v := testkit.JSON[checkout.PublicLink](t, rec); v.Advance == nil || !v.Advance.Paid {
		t.Errorf("paid advance page = %+v", v.Advance)
	}

	// unused links still die with their token, and a used one only lives as long as a tracking link would
	_, unused := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkLiveCheckout, ReservationRef: "live:cmt-r11b",
		Cart: []contracts.CartLine{cl(h.saree, 1)}, TTL: 10 * time.Minute})
	h.env.Clock.Advance(11 * time.Minute)
	if rec := h.pub(t, "GET", "/links/"+unused, nil); rec.Code != 404 || code(rec) != "link_expired" {
		t.Errorf("unused expired link: %d %s", rec.Code, rec.Body.String())
	}
	h.env.Clock.Advance(31 * 24 * time.Hour) // order_status_ttl_hours = 720
	for _, p := range []string{"/links/" + tok, "/orders/" + tok + "/status"} {
		if rec := h.pub(t, "GET", p, nil); rec.Code != 404 || code(rec) != "link_expired" {
			t.Errorf("%s a month later: %d %s", p, rec.Code, rec.Body.String())
		}
	}
	// the port keeps its contract: an expired token is a not-found-kind error for other modules
	if _, err := h.links.ResolveLink(context.Background(), adv); !apperr.IsNotFound(err) {
		t.Errorf("ResolveLink of an expired token = %v", err)
	}
}

// R12. The status token handed back on replay and on a used link's page was looked up only through parent_link_id
// and, on replay, without checking it was still alive: a draft-order link whose submit re-used the tracking link
// staff had already sent (D-117: one per order) replayed with no status token at all, and a customer whose tracking
// link had been superseded got the revoked one back (polling it answered link_revoked).
func TestReview2StatusTokenIsTheOrdersLiveTrackingLink(t *testing.T) {
	h := setup(t)
	// (a) staff sent a tracking link first, then the confirmation link of the same draft
	draft := h.ord.addDraft("Rafiul Karim", "+8801811223344", contracts.OrderLineInput{ProductID: h.saree.ID, Qty: qty.Int(1)})
	staffStatus := testkit.StatusJSON[checkout.CreatedLink](t, h.api(t, "sales", "POST", "/links", map[string]any{"purpose": "order_status", "order_id": draft.ID}), 201)
	confirm := testkit.StatusJSON[checkout.CreatedLink](t, h.api(t, "sales", "POST", "/links", map[string]any{"order_id": draft.ID}), 201)
	dtok := tokenOf(confirm.URL)
	body := with(goodSubmit(), map[string]any{"phone": "01811223344"})
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+dtok+"/submit", body), 201)
	if res.PublicStatusToken != tokenOf(staffStatus.URL) {
		t.Fatalf("submit status token = %q, want the order's existing tracking link", res.PublicStatusToken)
	}
	again := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+dtok+"/submit", body), 200)
	if again.PublicStatusToken != res.PublicStatusToken || again.StatusURL == "" {
		t.Errorf("replay status token = %q (want %q)", again.PublicStatusToken, res.PublicStatusToken)
	}
	view := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+dtok, nil), 200)
	if view.Submitted == nil || view.Submitted.PublicStatusToken != res.PublicStatusToken {
		t.Errorf("used draft link page = %+v", view.Submitted)
	}

	// (b) a cart order whose tracking link was later superseded by a fresh one
	in := h.cart(cl(h.hoodie, 1))
	in.TTL = 60 * 24 * time.Hour // the checkout link itself is still valid, so only the status lookup is exercised
	_, ctok := h.issue(t, in)
	first := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+ctok+"/submit", goodSubmit()), 201)
	oid := *h.detail(t, h.linkID(t, ctok)).OrderID
	h.env.Clock.Advance(16 * 24 * time.Hour) // less than half of the 30-day tracking lifetime is left: re-issuing supersedes
	fresh := testkit.StatusJSON[checkout.CreatedLink](t, h.api(t, "sales", "POST", "/links", map[string]any{"purpose": "order_status", "order_id": oid}), 201)
	if tokenOf(fresh.URL) == first.PublicStatusToken {
		t.Fatal("the tracking link was re-used instead of superseded")
	}
	if rec := h.pub(t, "GET", "/orders/"+first.PublicStatusToken+"/status", nil); code(rec) != "link_revoked" {
		t.Fatalf("superseded tracking link: %d %s", rec.Code, rec.Body.String())
	}
	replay := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+ctok+"/submit", goodSubmit()), 200)
	if replay.PublicStatusToken != tokenOf(fresh.URL) {
		t.Errorf("replay handed back %q, want the live tracking link", replay.PublicStatusToken)
	}
	testkit.Status(t, h.pub(t, "GET", "/orders/"+replay.PublicStatusToken+"/status", nil), 200)
	if v := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+ctok, nil), 200); v.Submitted == nil || v.Submitted.PublicStatusToken != tokenOf(fresh.URL) {
		t.Errorf("used cart link page = %+v", v.Submitted)
	}
}

// pageTotals reads the page totals including fields older builds did not have.
type pageTotals struct {
	Totals struct {
		ItemsMinor    int64 `json:"items_minor"`
		DiscountMinor int64 `json:"discount_minor"`
	} `json:"totals"`
}

// R13. A draft-order link showed (and quoted) the catalog's current prices, but the customer confirms the draft as
// staff typed it: sales keeps the draft's own unit prices, line and order discounts and any delivery override when
// the address changes. A customer was shown ৳2,800 a saree and confirmed an order at ৳3,200; a staff discount or a
// free-delivery promise never appeared on the page; and the expected-price check compared the page with the
// catalog, so a page showing the draft's real price would have been refused with price_changed.
func TestReview2DraftLinkShowsTheDraftsOwnPrices(t *testing.T) {
	h := setup(t)
	draft := h.ord.addDraft("Rafiul Karim", "+8801811223344", contracts.OrderLineInput{ProductID: h.saree.ID, Qty: qty.Int(2)})
	// staff gave ৳200 off; then the catalog price dropped (a seasonal rule) — the draft keeps ৳3,200 a piece
	h.ord.mu.Lock()
	d := h.ord.orders[draft.ID]
	d.Totals.Discount = money.BDT(20000)
	d.Totals.Total = money.BDT(640000 - 20000 + 7000)
	d.Totals.Due = d.Totals.Total
	h.ord.mu.Unlock()
	h.cat.SetQuote(h.saree.ID, contracts.Quote{Price: money.BDT(280000), ListPrice: money.BDT(320000), Rule: contracts.RuleBase, Available: true})

	_, tok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkCheckout, OrderID: &draft.ID})
	rec := h.pub(t, "GET", "/links/"+tok, nil)
	view := testkit.StatusJSON[checkout.PublicLink](t, rec, 200)
	pt := testkit.JSON[pageTotals](t, rec)
	if len(view.Lines) != 1 || view.Lines[0].UnitPriceMinor != 320000 || view.Lines[0].LineTotalMinor != 640000 {
		t.Errorf("draft line = %+v (want the draft's ৳3,200 a piece)", view.Lines)
	}
	if pt.Totals.ItemsMinor != 640000 || pt.Totals.DiscountMinor != 20000 {
		t.Errorf("draft page totals = %+v", pt.Totals)
	}
	if view.Delivery == nil || view.Delivery.InsideDhakaMinor != 7000 || view.Delivery.OutsideDhakaMinor != 13000 {
		t.Errorf("draft delivery = %+v", view.Delivery)
	}
	q := testkit.StatusJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+tok+"/quote", map[string]any{"address": map[string]any{"district": "Chattogram"}}), 200)
	if q.Totals.ItemsMinor != 640000 || q.Totals.DiscountMinor != 20000 || q.Totals.DeliveryMinor != 13000 || q.Totals.TotalMinor != 640000-20000+13000 ||
		len(q.Lines) != 1 || q.Lines[0].UnitPriceMinor != 320000 || !q.DeliveryKnown {
		t.Errorf("draft quote outside Dhaka = %+v", q)
	}
	if q := testkit.StatusJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+tok+"/quote", map[string]any{}), 200); q.Totals.TotalMinor != 640000-20000+7000 {
		t.Errorf("draft quote at its own address = %+v", q.Totals)
	}
	// the expected price is the draft's, not the catalog's
	stale := with(goodSubmit(), map[string]any{"phone": "01811223344",
		"lines": []any{map[string]any{"product_id": h.saree.ID, "qty": "2", "expected_unit_price_minor": 280000}}})
	if rec := h.pub(t, "POST", "/links/"+tok+"/submit", stale); rec.Code != 422 || code(rec) != "price_changed" {
		t.Errorf("submit with the catalog price: %d %s", rec.Code, rec.Body.String())
	}
	shown := with(stale, map[string]any{"lines": []any{map[string]any{"product_id": h.saree.ID, "qty": "2", "expected_unit_price_minor": 320000}}})
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", shown), 201)
	if res.Outcome != "order_updated" {
		t.Errorf("confirm = %+v", res)
	}

	// a delivery charge staff waived (free delivery promised in chat) stays waived whatever district is picked
	free := h.ord.addDraft("Imran Kabir", "+8801911223355", contracts.OrderLineInput{ProductID: h.hoodie.ID, Qty: qty.Int(1)})
	h.ord.mu.Lock()
	f := h.ord.orders[free.ID]
	f.Totals.Delivery, f.Totals.Total, f.Totals.Due = money.BDT(0), money.BDT(189000), money.BDT(189000)
	h.ord.mu.Unlock()
	_, ftok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkCheckout, OrderID: &free.ID})
	if v := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+ftok, nil), 200); v.Delivery == nil || v.Delivery.InsideDhakaMinor != 0 || v.Delivery.OutsideDhakaMinor != 0 {
		t.Errorf("waived delivery shown as %+v", v.Delivery)
	}
	q = testkit.StatusJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+ftok+"/quote", map[string]any{"address": map[string]any{"district": "Sylhet"}}), 200)
	if q.Totals.DeliveryMinor != 0 || q.Totals.TotalMinor != 189000 {
		t.Errorf("waived delivery quoted as %+v", q.Totals)
	}
}

// R14. When no advance-fee link of the order was alive, a shield.advance_fee.paid completed the newest unused one
// even if the fee had already been recorded on another link: a second paid fact for the order (another event id —
// a webhook and the reconciliation both confirming) marked an older attempt that simply ran out as "paid" and
// announced a second checkout.link.completed.
func TestReview2SecondPaidEventDoesNotPayAnOlderAttempt(t *testing.T) {
	h := setup(t)
	oid := uuid.New()
	fee := money.BDT(7000)
	_, old := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee, TTL: time.Hour})
	h.env.Clock.Advance(2 * time.Hour) // the first attempt ran out unpaid
	fee2 := money.BDT(9000)
	_, cur := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee2, TTL: time.Hour})
	paid := map[string]any{"advance_fee_id": uuid.NewString(), "order_id": oid, "amount_minor": 9000, "currency": "BDT", "wallet_provider": "bkash", "trx_id": "TX1"}
	h.publish(t, "shield.advance_fee.paid", paid)
	h.publish(t, "shield.advance_fee.paid", paid) // same fact, new event id
	if d := h.detail(t, h.linkID(t, cur)); d.State != "submitted" {
		t.Errorf("current attempt = %s", d.State)
	}
	_ = old
	if d := h.detail(t, h.advanceLinkByAmount(t, oid, 7000)); d.State != "expired" {
		t.Errorf("older attempt = %s, want expired (it was never paid)", d.State)
	}
	if n := count(h.events(t, "checkout.link.completed"), "checkout.link.completed"); n != 1 {
		t.Errorf("completed events = %d, want 1", n)
	}
}

// advanceLinkByAmount finds an order's advance-fee link by its amount (its token may have expired).
func (h *harness) advanceLinkByAmount(t *testing.T, orderID uuid.UUID, amount int64) uuid.UUID {
	t.Helper()
	page := testkit.StatusJSON[httpx.Page[checkout.LinkView]](t, h.api(t, "owner", "GET", "/links?purpose=advance_fee&order_id="+orderID.String(), nil), 200)
	for _, l := range page.Data {
		if l.AmountMinor != nil && *l.AmountMinor == amount {
			return l.ID
		}
	}
	t.Fatalf("no advance-fee link of %d for order %s", amount, orderID)
	return uuid.Nil
}

// R15. The sweep reschedules itself for the earliest remaining expiry. A link it had to skip (its row was locked by
// a submit at that moment: FOR UPDATE SKIP LOCKED) has an expiry in the past, whose 5-minute bucket is the job that is
// running: the unique key deduplicated the reschedule, and the link was never stamped nor announced until some
// unrelated link was issued.
func TestReview2SweepComesBackForALinkItHadToSkip(t *testing.T) {
	h := setup(t)
	in := h.cart(cl(h.hoodie, 1))
	in.TTL = time.Hour
	_, tok := h.issue(t, in)
	id := h.linkID(t, tok)
	h.env.Clock.Advance(70 * time.Minute)

	ctx := context.Background()
	tx, err := h.env.DB.Pool().Begin(ctx)
	must.NoErr(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `SELECT set_config('app.tenant_id', $1, true)`, h.tenant.String())
	must.NoErr(t, err)
	_, err = tx.Exec(ctx, `SELECT id FROM checkout.links WHERE id=$1 FOR UPDATE`, id)
	must.NoErr(t, err)
	if n := h.env.RunJobs(t, checkout.JobExpire); n == 0 {
		t.Fatal("the sweep did not run")
	}
	_ = tx.Rollback(ctx) // the submit gave up; the link is free again

	h.env.Clock.Advance(10 * time.Minute)
	h.env.RunJobs(t, checkout.JobExpire)
	h.env.Drain(t)
	if n := count(h.events(t, "checkout.link.expired"), "checkout.link.expired"); n != 1 {
		t.Errorf("expired events = %d, want 1 (the skipped link must be swept on the next run)", n)
	}
}

// R16. An advance-fee amount's currency was stored as given: "usd" was kept in lower case (never equal to "USD"
// anywhere else) and a non-ISO value either failed in the database (500) or was padded into a 3-character code.
func TestReview2AdvanceFeeCurrencyIsAnISOCode(t *testing.T) {
	h := setup(t)
	oid := uuid.New()
	_, tok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &money.Amount{Minor: 7000, Currency: " bdt "}})
	if d := h.detail(t, h.linkID(t, tok)); d.Currency != "BDT" {
		t.Errorf("currency = %q, want BDT", d.Currency)
	}
	for _, bad := range []string{"TAKA", "BD", "B1T"} {
		oid := uuid.New()
		_, _, err := h.links.IssueOrderLink(context.Background(), h.tenant, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid,
			Amount: &money.Amount{Minor: 7000, Currency: bad}})
		if ae, ok := apperr.As(err); !ok || ae.Kind != apperr.KindInvalid {
			t.Errorf("currency %q: err = %v, want a validation error", bad, err)
		}
	}
}

// Operability: Health said nothing about the expiry sweep, the one background process the module depends on for
// checkout.link.expired (closer's unopened-link nudge) and for purging.
func TestReview2HealthReportsTheExpirySweep(t *testing.T) {
	h := setup(t)
	hc := h.mod.(module.HealthChecker)
	in := h.cart(cl(h.hoodie, 1))
	in.TTL = time.Hour
	h.issue(t, in)
	h.env.Clock.Advance(70 * time.Minute)
	h.env.RunJobs(t, checkout.JobExpire)
	got := hc.Health(context.Background())
	sw, ok := got.Details["expiry_sweep"].(map[string]any)
	if !ok || sw["last_run_at"] == nil || sw["last_error"] != nil || got.Status != module.HealthOK {
		t.Errorf("health = %+v", got)
	}
}
