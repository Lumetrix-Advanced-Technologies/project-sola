package checkout_test

// Regression tests from the third adversarial review (2026-11-27). Each test names the defect it pins down; the
// matching entries are in kb/architecture/modules/checkout.md §13 ("Review log (2026-11-27)").

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// R17. shield.advance_fee.paid carries `unallocated: true` when shield keeps the money without applying it to the
// order (an older attempt paid after a newer one was created, the amount does not match, the order already has an
// allocated advance): the order still waits for its advance fee. checkout ignored the flag and completed the order's
// live advance-fee link, so the customer's current payment page turned into "paid", the status page's pay_advance
// lost its payment_url (no live link left) and the order sat in advance_required until shield expired it.
func TestReview3UnallocatedAdvancePaymentLeavesTheLinkPayable(t *testing.T) {
	h := setup(t)
	oid := uuid.New()
	fee := money.BDT(7000)
	h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee})
	fee2 := money.BDT(9000)
	_, cur := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee2}) // supersedes the first
	curID := h.linkID(t, cur)

	// the customer completes the wallet payment they had started on the first attempt: shield keeps it unallocated
	h.publish(t, "shield.advance_fee.paid", map[string]any{"advance_fee_id": uuid.NewString(), "order_id": oid, "amount_minor": 7000,
		"currency": "BDT", "wallet_provider": "bkash", "trx_id": "TXOLD", "unallocated": true})
	if d := h.detail(t, curID); d.State != "open" {
		t.Errorf("current attempt after an unallocated payment = %s, want open", d.State)
	}
	if v := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+cur, nil), 200); v.Advance == nil || v.Advance.Paid {
		t.Errorf("advance page after an unallocated payment = %+v, want payable", v.Advance)
	}
	if n := count(h.events(t, "checkout.link.completed"), "checkout.link.completed"); n != 0 {
		t.Errorf("completed events after an unallocated payment = %d, want 0", n)
	}

	// the payment shield applies to the order completes the link
	h.publish(t, "shield.advance_fee.paid", map[string]any{"advance_fee_id": uuid.NewString(), "order_id": oid, "amount_minor": 9000,
		"currency": "BDT", "wallet_provider": "nagad", "trx_id": "TXCUR", "unallocated": false})
	if d := h.detail(t, curID); d.State != "submitted" {
		t.Errorf("current attempt after the allocated payment = %s, want submitted", d.State)
	}
	if n := count(h.events(t, "checkout.link.completed"), "checkout.link.completed"); n != 1 {
		t.Errorf("completed events = %d, want 1", n)
	}
}

// R18. The advance-fee page listed the wallets allowed by payment_methods, the setting for how the customer pays
// the ORDER. A COD-only store (payment_methods ["cod"], the common Bangladesh setup) that shield still asks for an
// advance delivery fee got an advance page with no wallet at all: the customer could not pay what shield demanded.
// The advance fee is collected by shield whatever the order's payment method is.
func TestReview3AdvanceFeePageOffersWalletsOnACODOnlyStore(t *testing.T) {
	h := setup(t)
	h.set(t, map[string]any{"payment_methods": []any{"cod"}})
	oid := uuid.New()
	fee := money.BDT(10000)
	_, tok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkAdvanceFee, OrderID: &oid, Amount: &fee})
	v := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if v.Advance == nil || !slices.Contains(v.Advance.Methods, checkout.PayBkash) || slices.Contains(v.Advance.Methods, checkout.PayNagad) {
		t.Errorf("advance page of a COD-only store = %+v, want the bkash wallet (Nagad: subscriptions only)", v.Advance)
	}

	// the order form of the same store still offers cash on delivery only
	_, ctok := h.issue(t, h.cart(cl(h.hoodie, 1)))
	page := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+ctok, nil), 200)
	if page.Payment == nil || len(page.Payment.Options) != 1 || page.Payment.Options[0].Method != checkout.PayCOD {
		t.Errorf("order payment options of a COD-only store = %+v", page.Payment)
	}
}

// pubFrom performs a public request from a given client address (the TCP peer: public peers are never overridden
// by forwarding headers, so this is the IP the platform and checkout see).
func (h *harness) pubFrom(t *testing.T, ip, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		must.NoErr(t, err)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, pubBase+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.RemoteAddr = ip + ":4242"
	rec := httptest.NewRecorder()
	h.env.Handler.ServeHTTP(rec, req)
	return rec
}

// R19. The per-link submit and quote budgets were per link only, against security.md §9 ("link jti + IP"): anyone
// holding the link (it was forwarded, or posted in a group) could burn its hourly budget with garbage submits and
// lock the real customer out of their own checkout for an hour (429 on a valid submit). The module doc even claimed
// "honest customers are unaffected".
func TestReview3RateLimitIsPerLinkAndClient(t *testing.T) {
	h := setup(t)
	h.set(t, map[string]any{"submit_attempts_per_hour": 3, "quote_requests_per_hour": 2})
	_, token := h.issue(t, h.cart(cl(h.hoodie, 1)))
	bad := with(goodSubmit(), map[string]any{"phone": "nope"})
	const bot, customer = "198.51.100.66", "203.0.113.25"
	for i := 0; i < 3; i++ {
		if rec := h.pubFrom(t, bot, "POST", "/links/"+token+"/submit", bad); rec.Code != 400 {
			t.Fatalf("bot attempt %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	if rec := h.pubFrom(t, bot, "POST", "/links/"+token+"/submit", bad); rec.Code != 429 || code(rec) != "rate_limited" {
		t.Fatalf("bot 4th attempt: %d %s", rec.Code, rec.Body.String())
	}
	for i := 0; i < 2; i++ {
		testkit.Status(t, h.pubFrom(t, bot, "POST", "/links/"+token+"/quote", map[string]any{}), 200)
	}
	if rec := h.pubFrom(t, bot, "POST", "/links/"+token+"/quote", map[string]any{}); rec.Code != 429 {
		t.Errorf("bot 3rd quote: %d", rec.Code)
	}
	// the customer on their own phone is not locked out by the bot
	testkit.Status(t, h.pubFrom(t, customer, "POST", "/links/"+token+"/quote", map[string]any{}), 200)
	if rec := h.pubFrom(t, customer, "POST", "/links/"+token+"/submit", goodSubmit()); rec.Code != 201 {
		t.Fatalf("customer submit after the bot burned its budget: %d %s", rec.Code, rec.Body.String())
	}
	if h.ord.createCount() != 1 {
		t.Errorf("orders created = %d", h.ord.createCount())
	}
}

// R20. A draft-order link offered the full payment picker (cod / bKash / Nagad), but confirming a draft cannot change
// its payment method (contracts.Orders has no such update; sales keeps the draft's): the customer's choice was
// silently dropped, a COD-only store refused a submit over a choice that did not apply, and the submission (the
// dispute record) and checkout.submission.received recorded a method the order does not have.
func TestReview3DraftLinkPaymentIsTheDrafts(t *testing.T) {
	h := setup(t)
	draft := h.ord.addDraft("Rafiul Karim", "+8801811223344", contracts.OrderLineInput{ProductID: h.saree.ID, Qty: qty.Int(1)})
	h.ord.mu.Lock()
	h.ord.orders[draft.ID].PaymentMethod = "cod"
	h.ord.mu.Unlock()
	_, tok := h.issue(t, contracts.LinkInput{Purpose: contracts.LinkCheckout, OrderID: &draft.ID})
	view := testkit.StatusJSON[checkout.PublicLink](t, h.pub(t, "GET", "/links/"+tok, nil), 200)
	if view.Payment != nil {
		t.Errorf("a draft-order link offers a payment choice it cannot honour: %+v", view.Payment)
	}
	q := testkit.StatusJSON[checkout.PublicQuote](t, h.pub(t, "POST", "/links/"+tok+"/quote", map[string]any{"payment_method": "bkash"}), 200)
	if q.PaymentMethod != "cod" {
		t.Errorf("draft quote payment method = %q, want the draft's", q.PaymentMethod)
	}

	h.set(t, map[string]any{"payment_methods": []any{"bkash"}}) // a choice the draft does not use is not validated
	body := with(goodSubmit(), map[string]any{"phone": "01811223344", "payment_method": "nagad"})
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+tok+"/submit", body), 201)
	if res.Outcome != "order_updated" {
		t.Fatalf("confirm = %+v", res)
	}
	d := h.detail(t, h.linkID(t, tok))
	if len(d.Submissions) != 1 || d.Submissions[0].PaymentMethod != "cod" {
		t.Errorf("recorded payment method = %+v, want the order's (cod)", d.Submissions)
	}
	for _, e := range h.events(t, "checkout.submission.received") {
		if e.Data["payment_method"] != "cod" {
			t.Errorf("submission event payment_method = %v, want cod", e.Data["payment_method"])
		}
	}
}

// R21. The sweep purged dead links in the same run that stamped expiries, without requiring the expiry to have been
// stamped (announced). When more than one batch (500) of expiries was due (the worker was down for a while, or a
// bulk import of old links), the purge deleted links beyond the batch that never got their checkout.link.expired,
// the very defect R9 fixed for the manual purge.
func TestReview3SweepNeverPurgesAnUnannouncedExpiry(t *testing.T) {
	h := setup(t)
	ctx := context.Background()
	old := h.env.Clock.Now().Add(-120 * 24 * time.Hour) // long past purge_after_days (90)
	const n = 501                                       // one more than a sweep batch
	err := h.env.DB.InTenantTx(ctx, h.tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO checkout.links (id, tenant_id, token_hash, kind, purpose, cart, channel, expires_at, created_at, updated_at)
			SELECT gen_random_uuid(), $1, md5(g::text), 'cart', 'checkout', $2::jsonb, 'web', $3::timestamptz + g * interval '1 second', $3, $3
			FROM generate_series(1, $4) g`, h.tenant, `[{"product_id":"`+h.hoodie.ID.String()+`","qty":"1"}]`, old, n)
		return err
	})
	must.NoErr(t, err)
	sweep := func() {
		_, err := h.env.Deps.Jobs.Enqueue(ctx, jobs.Job{Kind: checkout.JobExpire, TenantID: &h.tenant})
		must.NoErr(t, err)
		h.env.RunJobs(t, checkout.JobExpire)
		h.env.Drain(t)
	}
	remaining := func() (left int) {
		_ = h.env.DB.InTenantReadTx(ctx, h.tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM checkout.links`).Scan(&left)
		})
		return left
	}
	sweep()
	announced := count(h.events(t, "checkout.link.expired"), "checkout.link.expired")
	if deleted := n - remaining(); deleted > announced {
		t.Errorf("first sweep deleted %d links but announced only %d expiries", deleted, announced)
	}
	sweep()
	if got := count(h.events(t, "checkout.link.expired"), "checkout.link.expired"); got != n || remaining() != 0 {
		t.Errorf("after two sweeps: %d expiries announced, %d links left; want %d and 0", got, remaining(), n)
	}
}
