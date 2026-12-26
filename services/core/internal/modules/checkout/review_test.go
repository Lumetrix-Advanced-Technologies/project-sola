package checkout_test

// Regression tests from the adversarial review of 2026-11-21. Each test names the defect it pins down; the
// matching entries are in the module doc (kb/architecture/modules/checkout.md §12, "Review findings").

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Event payloads must use the purpose enum of kb/architecture/event-catalog.md §3.7 ("order" | "advance_fee" |
// "live_lock"): pulse follows the catalog and dropped every checkout link event while checkout sent its internal
// purposes ("checkout", "live_checkout"). The internal purpose travels as link_purpose.
func TestReviewEventPurposeFollowsTheCatalog(t *testing.T) {
	h := setup(t)
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
	testkit.Status(t, h.pub(t, "GET", "/links/"+token, nil, "User-Agent", "Mozilla/5.0 (iPhone)"), 200)
	testkit.Status(t, h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit()), 201)

	oid := uuid.New()
	fee := money.BDT(7000)
	h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee})
	h.issue(t, contracts.LinkInput{Purpose: contracts.LinkLiveCheckout, ReservationRef: "live:cmt-p1", Cart: []contracts.CartLine{cl(h.saree, 1)}, TTL: 10 * time.Minute})
	h.publish(t, "live.lock.released", map[string]any{"lock_id": uuid.NewString(), "reservation_ref": "live:cmt-p1", "by": "merchant"})
	h.env.Drain(t)

	want := map[string]string{"checkout": "order", "live_checkout": "live_lock", "advance_fee": "advance_fee", "order_status": "order_status"}
	seen := map[string]bool{}
	for _, e := range h.events(t, "checkout.") {
		lp, _ := e.Data["link_purpose"].(string)
		if lp == "" {
			t.Errorf("%s has no link_purpose: %+v", e.Type, e.Data)
			continue
		}
		if got := e.Data["purpose"]; got != want[lp] {
			t.Errorf("%s: purpose = %v for a %s link, want %q (event catalog §3.7)", e.Type, got, lp, want[lp])
		}
		seen[e.Type+"/"+lp] = true
	}
	for _, k := range []string{"checkout.link.issued/checkout", "checkout.link.opened/checkout", "checkout.link.completed/checkout",
		"checkout.submission.received/checkout", "checkout.link.issued/order_status", "checkout.link.issued/advance_fee",
		"checkout.link.issued/live_checkout", "checkout.link.revoked/live_checkout"} {
		if !seen[k] {
			t.Errorf("missing event %s", k)
		}
	}
}

// A live-stream link sells exactly what the stock lock holds: sales adopts the reservation and never reserves
// again, so a viewer who raised the quantity got an order for 3 hoodies backed by a 1-unit lock (oversell, and the
// commit at dispatch moved 1 unit for a 3-unit order).
func TestReviewLiveLinkQuantitiesAreFixedByTheLock(t *testing.T) {
	h := setup(t)
	_, token := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkLiveCheckout, ReservationRef: "live:cmt-q1",
		Cart: []contracts.CartLine{cl(h.hoodie, 1)}, TTL: 15 * time.Minute})
	view := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+token, nil), 200)
	if len(view.Lines) != 1 || view.Lines[0].Editable || view.Lines[0].MaxQty != qty.Int(1) {
		t.Errorf("live line = %+v (must be fixed: editable false, max_qty 1)", view.Lines)
	}
	more := with(goodSubmit(), map[string]any{"lines": []any{map[string]any{"product_id": h.hoodie.ID, "qty": "3"}}})
	if rec := h.pub(t, "POST", "/links/"+token+"/quote", more); rec.Code != 422 || code(rec) != "qty_edit_disabled" {
		t.Errorf("quote with a raised quantity: %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.pub(t, "POST", "/links/"+token+"/submit", more); rec.Code != 422 || code(rec) != "qty_edit_disabled" {
		t.Fatalf("submit with a raised quantity: %d %s", rec.Code, rec.Body.String())
	}
	if h.ord.createCount() != 0 {
		t.Fatal("an order was created for more than the lock holds")
	}
	testkit.Status(t, h.pub(t, "POST", "/links/"+token+"/submit", goodSubmit()), 201)
	c := h.ord.created[0]
	if c.Opts.ReservationRef != "live:cmt-q1" || len(c.In.Lines) != 1 || c.In.Lines[0].Qty != qty.Int(1) {
		t.Errorf("live order = %+v / %+v", c.In.Lines, c.Opts)
	}
	// a plain cart link keeps the allow_qty_edit behaviour
	_, cart := h.issue(t, h.cart(cl(h.hoodie, 1)))
	testkit.Status(t, h.pub(t, "POST", "/links/"+cart+"/quote", more), 200)
}

// shield.advance_fee.paid that arrives after the link's lifetime (the fee window and the link TTL end together,
// and the outbox relay adds lag) left the link "expired": the sweep then announced checkout.link.expired for a
// customer who had paid (closer's unopened-link nudge) and the funnel counted it as lost.
func TestReviewLateAdvancePaymentStillCompletesTheLink(t *testing.T) {
	h := setup(t)
	oid := uuid.New()
	fee := money.BDT(7000)
	_, tok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee, TTL: time.Hour})
	id := h.linkID(t, tok)
	h.env.Clock.Advance(61 * time.Minute) // paid at the last second; the event is processed a minute later
	h.publish(t, "shield.advance_fee.paid", map[string]any{"advance_fee_id": uuid.NewString(), "order_id": oid, "amount_minor": 7000,
		"currency": "BDT", "wallet_provider": "bkash", "trx_id": "TXLATE"})
	if d := h.detail(t, id); d.State != "submitted" || d.SubmittedAt == nil {
		t.Errorf("late-paid advance link state = %s", d.State)
	}
	h.env.Clock.Advance(10 * time.Minute)
	h.env.RunJobs(t, checkout.JobExpire)
	h.env.Drain(t)
	if n := count(h.events(t, "checkout.link.expired"), "checkout.link.expired"); n != 0 {
		t.Errorf("checkout.link.expired published for a paid advance link (%d)", n)
	}
	if n := count(h.events(t, "checkout.link.completed"), "checkout.link.completed"); n != 1 {
		t.Errorf("completed events = %d, want 1", n)
	}

	// an older attempt that simply ran out is not "paid" by the newer attempt's payment
	oid2 := uuid.New()
	_, old := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid2, Amount: &fee, TTL: time.Hour})
	oldID := h.linkID(t, old)
	h.env.Clock.Advance(2 * time.Hour)
	fee2 := money.BDT(9000)
	_, cur := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid2, Amount: &fee2, TTL: time.Hour})
	h.publish(t, "shield.advance_fee.paid", map[string]any{"advance_fee_id": uuid.NewString(), "order_id": oid2, "amount_minor": 9000,
		"currency": "BDT", "wallet_provider": "nagad", "trx_id": "TXNEW"})
	if d := h.detail(t, h.linkID(t, cur)); d.State != "submitted" {
		t.Errorf("current attempt = %s, want submitted", d.State)
	}
	if d := h.detail(t, oldID); d.State != "expired" {
		t.Errorf("older attempt = %s, want expired (it was never paid)", d.State)
	}
}

// openAdvanceLinks lists the order's still-usable advance-fee links through the tenant API.
func (h *harness) openAdvanceLinks(t *testing.T, orderID uuid.UUID) []checkout.LinkView {
	t.Helper()
	rec := h.api(t, "owner", "GET", "/links?purpose=advance_fee&state=open&order_id="+orderID.String(), nil)
	return testkit.StatusJSON[httpx.Page[checkout.LinkView]](t, rec, 200).Data
}

// The seeder's demo advance-fee link fought shield's (D-117: one live advance link per order): when the amounts
// differed it superseded the link shield had sent, and on the next `owletly seed` it "renewed in place" its own
// superseded link, leaving two payable links with different amounts for one order.
func TestReviewSeedLeavesShieldsAdvanceLinkAlone(t *testing.T) {
	h := setup(t)
	h.seedWorld(t)
	var adv contracts.OrderSnapshot
	for _, o := range h.ord.orders {
		if o.Status == contracts.StatusAdvanceRequired {
			adv = *o
		}
	}
	if adv.ID == uuid.Nil {
		t.Fatal("seed world has no advance_required order")
	}
	// shield ran first and asked for a fee that differs from the delivery charge
	shieldFee := money.BDT(adv.Totals.Delivery.Minor + 5000)
	_, shieldTok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &adv.ID, Amount: &shieldFee, TTL: 24 * time.Hour})
	h.seed(t)
	open := h.openAdvanceLinks(t, adv.ID)
	if len(open) != 1 || open[0].AmountMinor == nil || *open[0].AmountMinor != shieldFee.Minor {
		t.Fatalf("after seeding: open advance links = %+v (want only shield's)", open)
	}
	if rec := h.pub(t, "GET", "/links/"+shieldTok, nil); rec.Code != 200 {
		t.Errorf("shield's advance link was killed by the seeder: %d %s", rec.Code, rec.Body.String())
	}

	// the other order: checkout seeded first, then shield superseded the demo link, then `owletly seed` again
	h2 := setup(t)
	h2.seedWorld(t)
	var adv2 contracts.OrderSnapshot
	for _, o := range h2.ord.orders {
		if o.Status == contracts.StatusAdvanceRequired {
			adv2 = *o
		}
	}
	h2.seed(t)
	if n := len(h2.openAdvanceLinks(t, adv2.ID)); n != 1 {
		t.Fatalf("after the first seed: %d open advance links", n)
	}
	fee2 := money.BDT(adv2.Totals.Delivery.Minor + 3000)
	h2.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &adv2.ID, Amount: &fee2, TTL: 24 * time.Hour})
	h2.seed(t)
	h2.seed(t)
	open = h2.openAdvanceLinks(t, adv2.ID)
	if len(open) != 1 || *open[0].AmountMinor != fee2.Minor {
		t.Fatalf("after re-seeding: open advance links = %d (want exactly shield's one)", len(open))
	}
}

// Draft-order links cannot change the customer's phone (contracts.Orders has no customer update; only the
// address goes through UpdateShippingAddress), and sales refuses to confirm a draft without one. Staff were
// allowed to send such a link anyway, so the customer met a dead end ("customer.phone required").
func TestReviewDraftOrderLinkNeedsAPhoneOnTheOrder(t *testing.T) {
	h := setup(t)
	draft := h.ord.addDraft("No Phone Yet", "", contracts.OrderLineInput{ProductID: h.saree.ID, Qty: qty.Int(1)})
	rec := h.api(t, "sales", "POST", "/links", map[string]any{"order_id": draft.ID})
	if rec.Code != 422 || code(rec) != "order_phone_missing" {
		t.Fatalf("link for a phoneless draft: %d %s", rec.Code, rec.Body.String())
	}
	// a port-issued one (trusted callers skip the reference checks) fails cleanly and is recorded
	_, tok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkCheckout, OrderID: &draft.ID})
	if rec := h.pub(t, "POST", "/links/"+tok+"/submit", goodSubmit()); rec.Code != 422 || code(rec) != "order_phone_missing" {
		t.Errorf("submit on a phoneless draft: %d %s", rec.Code, rec.Body.String())
	}
	if len(h.ord.trans) != 0 || len(h.ord.addrs) != 0 {
		t.Errorf("the draft was touched: addrs %+v trans %+v", h.ord.addrs, h.ord.trans)
	}
	if d := h.detail(t, h.linkID(t, tok)); d.State != "open" || len(d.Submissions) != 1 || d.Submissions[0].RejectCode != "order_phone_missing" {
		t.Errorf("detail = %s / %+v", d.State, d.Submissions)
	}
}

// reservation_ref was cleaned (trimmed, whitespace collapsed, truncated) when stored but matched raw by the
// one-link-per-reservation reuse, by RevokeLinksFor and by the live.lock.* consumers: two live links for one lock,
// and a link that survived the end of its lock.
func TestReviewReservationRefsAreMatchedAsStored(t *testing.T) {
	h := setup(t)
	ref := " live:cmt-ws "
	in := contracts.LinkInput{Purpose: contracts.LinkLiveCheckout, ReservationRef: ref, Cart: []contracts.CartLine{cl(h.saree, 1)}, TTL: 10 * time.Minute}
	_, t1 := h.issue(t, in)
	_, t2 := h.issue(t, in)
	if t1 != t2 {
		t.Error("re-issuing for the same reservation created a second live link")
	}
	h.publish(t, "live.lock.expired", map[string]any{"lock_id": uuid.NewString(), "reservation_ref": ref})
	if rec := h.pub(t, "GET", "/links/"+t1, nil); code(rec) != "link_revoked" {
		t.Errorf("link after its lock expired: %d %s", rec.Code, rec.Body.String())
	}
	// a ref that cannot be stored as given is refused rather than silently changed
	bad := in
	bad.ReservationRef = "live:" + strings.Repeat("x", 300)
	if _, _, err := h.links.IssueOrderLink(context.Background(), h.tenant, bad); err == nil {
		t.Error("an over-long reservation_ref was accepted (it would be truncated and never match again)")
	}
	bad.ReservationRef = "live:a\nb"
	if _, _, err := h.links.IssueOrderLink(context.Background(), h.tenant, bad); err == nil {
		t.Error("a reservation_ref with a control character was accepted")
	}
}

// A returning customer whose saved address has no area, on a store that requires one, typed only the area: the
// saved-address fallback dropped it and the submit failed with "address.area required".
func TestReviewTypedAreaIsKeptWithTheSavedAddress(t *testing.T) {
	h := setup(t)
	h.set(t, map[string]any{"require_address_area": true})
	known := h.crm.add(contracts.Contact{Name: "Sadia Islam", Phone: "+8801911000077", DefaultAddress: &contracts.Address{Line1: "House 3, Lane 2", District: "Dhaka"}})
	in := h.cart(cl(h.saree, 1))
	in.ContactID = &known.ID
	_, tok := h.issue(t, in)
	rec := h.pub(t, "POST", "/links/"+tok+"/submit", map[string]any{"address": map[string]any{"area": "Mirpur 10"}})
	testkit.Status(t, rec, 201)
	a := h.ord.created[0].In.ShippingAddress
	if a.Line1 != "House 3, Lane 2" || a.Area != "Mirpur 10" || a.District != "Dhaka" {
		t.Errorf("address = %+v", a)
	}
}

// The manual purge (older_than_days 0) deleted links that had expired a moment ago but whose expiry the sweep had
// not stamped and announced yet, so checkout.link.expired was never published for them.
func TestReviewPurgeNeverDeletesAnUnannouncedExpiry(t *testing.T) {
	h := setup(t)
	in := h.cart(cl(h.hoodie, 1))
	in.TTL = time.Hour
	_, tok := h.issue(t, in)
	id := h.linkID(t, tok)
	h.env.Clock.Advance(2 * time.Hour) // expired, but the sweep has not run yet
	out, err := h.mod.(module.ActionRunner).RunAction(context.Background(), module.ActionCall{Key: checkout.ActionPurge, TenantID: &h.tenant,
		Input: []byte(`{"older_than_days": 0}`)})
	if err != nil || out.(map[string]any)["deleted"] != int64(1) {
		t.Fatalf("purge = %v, %v", out, err)
	}
	h.env.RunJobs(t, checkout.JobExpire)
	h.env.Drain(t)
	if n := count(h.events(t, "checkout.link.expired"), "checkout.link.expired"); n != 1 {
		t.Errorf("expired events = %d, want 1 (the purge must not race the announcement)", n)
	}
	if rec := h.api(t, "owner", "GET", "/links/"+id.String(), nil); rec.Code != 404 {
		t.Errorf("the dead link was not purged: %d", rec.Code)
	}
}

// Every checkout table is under forced RLS, and a second tenant reading them directly (not through the API)
// sees nothing.
func TestReviewRLSOnEveryCheckoutTable(t *testing.T) {
	oh := setupOnline(t)
	h := oh.harness
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok+"/submit", goodSubmit()), 201)
	_, tok2 := h.issue(t, h.cart(cl(h.saree, 1)))
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok2+"/submit", onlineSubmit("bkash")), 201) // checkout.online_payments
	// the shop's site (BUG-0600): checkout.shop_details, checkout.shop_policies, and a consent (checkout.consents)
	testkit.Status(t, h.api(t, "owner", "PUT", "/shop/details", map[string]any{"legal_name": "Dhaka Threads Ltd"}), 200)
	h.publishPolicy(t, "terms", policyText("terms"))
	_, tok3 := h.issue(t, h.cart(cl(h.shawl, 1)))
	testkit.Status(t, h.pub(t, "POST", "/links/"+tok3+"/submit", with(onlineSubmit("bkash"), h.agreeing(t, tok3))), 201)
	ctx := context.Background()

	var tables []string
	err := h.env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity,
			EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'tenant_id' AND NOT a.attisdropped)
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'checkout' AND c.relkind IN ('r', 'p')`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var rls, force, hasTenant bool
			if err := rows.Scan(&name, &rls, &force, &hasTenant); err != nil {
				return err
			}
			tables = append(tables, name)
			if !rls || !force || !hasTenant {
				t.Errorf("checkout.%s: rls=%v force=%v tenant_id=%v", name, rls, force, hasTenant)
			}
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) < 2 {
		t.Fatalf("tables = %v", tables)
	}
	other := testkit.NewTenant(t, h.env.DB)
	for _, tbl := range tables {
		var mine, theirs int
		if err := h.env.DB.InTenantReadTx(ctx, h.tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM checkout.`+pgx.Identifier{tbl}.Sanitize()).Scan(&mine)
		}); err != nil {
			t.Fatal(err)
		}
		if err := h.env.DB.InTenantReadTx(ctx, other, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM checkout.`+pgx.Identifier{tbl}.Sanitize()).Scan(&theirs)
		}); err != nil {
			t.Fatal(err)
		}
		if mine == 0 || theirs != 0 {
			t.Errorf("checkout.%s: owner sees %d rows, another tenant sees %d", tbl, mine, theirs)
		}
		// and cannot write into the owner's rows either
		if err := h.env.DB.InTenantTx(ctx, other, func(tx pgx.Tx) error {
			ct, err := tx.Exec(ctx, `UPDATE checkout.`+pgx.Identifier{tbl}.Sanitize()+` SET tenant_id = tenant_id`)
			if err == nil && ct.RowsAffected() != 0 {
				t.Errorf("checkout.%s: another tenant updated %d rows", tbl, ct.RowsAffected())
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// The page summed line totals across currencies (a USD-priced line was added to the BDT items total) and still
// offered the cart as orderable.
func TestReviewPageNeverAddsDifferentCurrencies(t *testing.T) {
	h := setup(t)
	h.cat.SetQuote(h.shawl.ID, contracts.Quote{Price: money.Amount{Minor: 2500, Currency: "USD"}, ListPrice: money.Amount{Minor: 2500, Currency: "USD"},
		Rule: contracts.RuleBase, Available: true})
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1), cl(h.shawl, 1)))
	view := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if view.Totals == nil || view.Totals.Currency != "BDT" || view.Totals.ItemsMinor != h.hoodie.BasePrice.Minor {
		t.Errorf("totals = %+v (a USD line was added to a BDT total)", view.Totals)
	}
	if view.QuoteErr == nil || view.QuoteErr.Code != "currency_mismatch" || view.Delivery != nil {
		t.Errorf("quote_error = %+v, delivery = %+v", view.QuoteErr, view.Delivery)
	}
}

// voucher_applied was derived from a positive discount, so a valid free-delivery (or gift) voucher, which sales
// prices with a zero discount, was reported to the customer as not applied.
func TestReviewFreeDeliveryVoucherIsReportedAsApplied(t *testing.T) {
	h := setup(t)
	_, tok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	q := testkit.StatusJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+tok+"/quote", with(goodSubmit(), map[string]any{"voucher_code": "FREESHIP"})), 200)
	if !q.VoucherApplied || q.Totals.DeliveryMinor != 0 || q.Totals.DiscountMinor != 0 {
		t.Errorf("free-delivery voucher quote = %+v", q)
	}
	q = testkit.StatusJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+tok+"/quote", goodSubmit()), 200)
	if q.VoucherApplied {
		t.Error("no voucher, yet voucher_applied")
	}
}
