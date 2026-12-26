package payment

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// BUG-0995: the state file kept every TEST session ever made, and every change rewrote it whole (about 31 ms at 3,000
// sessions, under the simulator's lock). Every session is now dropped once nothing has happened to it for its
// retention, with its token, keys and refunds: 30 days once it is over (an authorisation nobody executes lapses after 7
// days), 180 days while it still holds money (captured, partially refunded).
func TestSimulatorStatePrunesOldSessions(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	const day = 24 * time.Hour
	t0 := time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC)
	clk := clock.NewFixed(t0)
	s1, h1 := stateSim(t, NameBkash, dir, clk)
	pay := func(s *Simulator, ref string, outcome string, execute bool) Attempt {
		t.Helper()
		a, err := s.CreatePayment(ctx, payReq(t, ref, 1000, "BDT"))
		if err != nil {
			t.Fatal(err)
		}
		if outcome != "" {
			if _, err := s.Complete(ctx, tokenOf(t, a), outcome); err != nil {
				t.Fatal(err)
			}
		}
		if execute { // bKash: execute (capture) after the approval
			if _, err := s.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, ref, 1, "capture")}); err != nil {
				t.Fatal(err)
			}
		}
		return a
	}
	captured := pay(s1, "captured", OutcomeApprove, true)
	partly := pay(s1, "partly", OutcomeApprove, true)
	refunded := pay(s1, "refunded", OutcomeApprove, true)
	declined := pay(s1, "declined", OutcomeDecline, false)
	expired := pay(s1, "expired", "", false)
	open := pay(s1, "open", "", false)                 // never looked at again: open past its expiry
	stale := pay(s1, "stale", OutcomeApprove, false)   // approved, never executed, never looked at: lapsed
	voided := pay(s1, "voided", OutcomeApprove, false) // approved, never executed: voided when executed too late
	refundKey := key(t, PurposeOrderPrepayment, "refunded", 1, "refund-1")
	if _, err := s1.Refund(ctx, RefundRequest{PaymentID: refunded.ID, Amount: money.New(1000, "BDT"), IdempotencyKey: refundKey}); err != nil {
		t.Fatal(err)
	}
	if _, err := s1.Refund(ctx, RefundRequest{PaymentID: partly.ID, Amount: money.New(400, "BDT"), IdempotencyKey: key(t, PurposeOrderPrepayment, "partly", 1, "refund-1")}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(25 * time.Hour)
	if _, err := s1.Retrieve(ctx, expired.ID); err != nil { // expired now
		t.Fatal(err)
	}
	// day 8: the execute comes too late; the authorisation lapsed after 7 days (payment.voided)
	clk.Set(t0.Add(8 * day))
	if _, err := s1.Capture(ctx, CaptureRequest{ID: voided.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "voided", 1, "capture")}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("execute of a lapsed authorisation: %v", err)
	}
	if ev := h1.last(); ev.Type != EventPaymentVoided || ev.AttemptID != voided.ID {
		t.Fatalf("lapse event %+v", ev)
	}

	// day 20: the hourly pass of the running process keeps everything
	clk.Set(t0.Add(20 * day))
	if n := len(s1.Sessions()); n != 8 {
		t.Fatalf("pruned too early: %d sessions", n)
	}
	// day 35: a restarted process drops what has been over for 30 days (the lapsed authorisation nobody looked at
	// counts from its TEST page's expiry), keeps what holds money and the authorisation voided on day 8
	clk.Set(t0.Add(35 * day))
	s2, _ := stateSim(t, NameBkash, dir, clk)
	ids := func(s *Simulator) map[string]string {
		out := map[string]string{}
		for _, a := range s.Attempts() {
			out[a.ID] = a.Status
		}
		return out
	}
	if got := ids(s2); len(got) != 3 || got[captured.ID] != StatusCaptured || got[partly.ID] != StatusPartiallyRefunded || got[voided.ID] != StatusVoided {
		t.Fatalf("after 35 days: %v", got)
	}
	var st simState
	b := mustRead(t, s2.StateFile())
	if err := json.Unmarshal(b, &st); err != nil || len(st.Sessions) != 3 || len(st.Refunds) != 1 || st.Refunds[0].PaymentID != partly.ID {
		t.Fatalf("the file after 35 days: %d sessions, refunds %+v, %v", len(st.Sessions), st.Refunds, err)
	}
	for k, v := range st.Keys {
		if v.ID != captured.ID && v.ID != partly.ID && v.ID != voided.ID && v.ID != st.Refunds[0].ID {
			t.Fatalf("key %s of a dropped session or refund kept (%s)", k, v.ID)
		}
	}
	for _, gone := range []Attempt{refunded, declined, expired, open, stale} {
		if strings.Contains(string(b), gone.ID) || strings.Contains(string(b), tokenOf(t, gone)) {
			t.Fatalf("%s is still in the file", gone.Reference)
		}
		if _, err := s2.Retrieve(ctx, gone.ID); !apperr.IsNotFound(err) {
			t.Fatalf("retrieve of the dropped %s: %v", gone.Reference, err)
		}
		// its TEST page token is not adopted again (it expired longer ago than the shortest retention)
		if _, err := s2.Session(tokenOf(t, gone)); !apperr.IsNotFound(err) {
			t.Fatalf("the dropped %s's TEST page: %v", gone.Reference, err)
		}
	}
	// the running process reads the smaller file; reusing a dropped session's key makes a new session (its id derives
	// from the key, so it is the dropped one's again)
	if got := ids(s1); len(got) != 3 {
		t.Fatalf("the running process after the retention: %v", got)
	}
	again, err := s2.CreatePayment(ctx, payReq(t, "refunded", 1000, "BDT"))
	if err != nil || again.Status != StatusRequiresAction || !again.CreatedAt.Equal(clk.Now()) || again.ID != refunded.ID {
		t.Fatalf("a dropped session's key: %+v %v", again, err)
	}

	// day 39: the authorisation voided on day 8 goes (30 days after its last change), the new one is open
	clk.Set(t0.Add(39 * day))
	if got := ids(s2); len(got) != 3 || got[voided.ID] != "" || got[again.ID] != StatusRequiresAction {
		t.Fatalf("after 39 days: %v", got)
	}
	// day 185: what held money goes 180 days after its last change (the capture, the refund on day 0); so does the
	// session reopened on day 35, over since day 36
	clk.Set(t0.Add(185 * day))
	s3, _ := stateSim(t, NameBkash, dir, clk)
	if got := ids(s3); len(got) != 0 {
		t.Fatalf("after 185 days: %v", got)
	}
	var end simState
	if err := json.Unmarshal(mustRead(t, s3.StateFile()), &end); err != nil || len(end.Sessions) != 0 || len(end.Refunds) != 0 || len(end.Keys) != 0 {
		t.Fatalf("the file after 185 days: %+v %v", end, err)
	}
	// a dropped refund's key makes a new refund
	late := pay(s3, "late", OutcomeApprove, true)
	if r, err := s3.Refund(ctx, RefundRequest{PaymentID: late.ID, Amount: money.New(1000, "BDT"), IdempotencyKey: refundKey}); err != nil || r.PaymentID != late.ID {
		t.Fatalf("a dropped refund's key: %+v %v", r, err)
	}
	sameAfterRestart(t, "after the retention", s3, dir, clk)
}

// BUG-0995: where the provider pays out (Stripe), a refunded payment is over only once what it owes was paid out; until
// then, like a captured or disputed payment, it is kept 180 days after its last change (a dispute opened later counts),
// then dropped paid out or not (Stripe itself pays out within days). The hourly pass of a running process writes what
// it dropped, even from a section that only reads.
func TestSimulatorStatePruneKeepsWhatHoldsMoney(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	const day = 24 * time.Hour
	t0 := time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC)
	clk := clock.NewFixed(t0)
	s, _ := stateSim(t, NameStripe, dir, clk)
	capture := func(ref string) Attempt {
		t.Helper()
		a, _ := s.CreatePayment(ctx, payReq(t, ref, 2000, "USD"))
		if _, err := s.Complete(ctx, tokenOf(t, a), OutcomeApprove); err != nil {
			t.Fatal(err)
		}
		return a
	}
	refund := func(ref string) Attempt {
		t.Helper()
		a := capture(ref)
		if _, err := s.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(2000, "USD"), IdempotencyKey: key(t, PurposeOrderPrepayment, ref, 1, "refund-1")}); err != nil {
			t.Fatal(err)
		}
		return a
	}
	paidOut := refund("paid-out")
	if _, err := s.Payout(ctx, tenantA); err != nil {
		t.Fatal(err)
	}
	owed := refund("owed")
	kept := capture("captured")
	disputed := capture("disputed")
	ids := func() []string {
		var out []string
		for _, a := range s.Attempts() { // a read-only section runs the hourly pass
			out = append(out, a.Reference)
		}
		return out
	}

	clk.Set(t0.Add(35 * day))
	if got := ids(); len(got) != 3 || slices.Contains(got, paidOut.Reference) {
		t.Fatalf("after 35 days: %v", got)
	}
	sameAfterRestart(t, "the pass of a read-only section is written", s, dir, clk)
	clk.Set(t0.Add(100 * day))
	if _, err := s.Dispute(ctx, disputed.ID); err != nil {
		t.Fatal(err)
	}
	clk.Set(t0.Add(185 * day))
	if got := ids(); len(got) != 1 || got[0] != disputed.Reference {
		t.Fatalf("after 185 days (owed %s, captured %s): %v", owed.ID, kept.ID, got)
	}
	sameAfterRestart(t, "after 185 days", s, dir, clk)
	if st, err := s.ListSettlements(ctx, SettlementQuery{TenantID: tenantA}); err != nil || len(st) != 1 {
		t.Fatalf("payouts are kept: %+v %v", st, err)
	}
	po, err := s.Payout(ctx, tenantA) // the dropped payments are no longer paid out
	if err != nil || len(po) != 1 || len(po[0].Lines) != 1 || po[0].Lines[0].PaymentID != disputed.ID {
		t.Fatalf("payout after the retention: %+v %v", po, err)
	}
	clk.Set(t0.Add(366 * day)) // 181 days after the payout, the disputed payment's last change
	if got := ids(); len(got) != 0 {
		t.Fatalf("after 366 days: %v", got)
	}
}

// BUG-0995: an authorisation nobody captured stayed authorised, and in the file, for ever; live providers let it lapse
// (Stripe cancels an uncaptured PaymentIntent after 7 days, bKash releases an uncaptured hold). It is now voided
// simAuthLapse after the authorisation (payment.voided) and can no longer be captured; a restart keeps when it was
// authorised.
func TestSimulatorAuthorisationsLapse(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	const day = 24 * time.Hour
	t0 := time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC)
	clk := clock.NewFixed(t0)
	s1, _ := stateSim(t, NameStripe, dir, clk)
	auth := func(s *Simulator, ref string) Attempt {
		t.Helper()
		req := payReq(t, ref, 5000, "USD")
		req.CaptureMethod = CaptureManual
		a, err := s.CreatePayment(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if v, err := s.Complete(ctx, tokenOf(t, a), OutcomeApprove); err != nil || v.Status != StatusAuthorised {
			t.Fatalf("authorise %s: %+v %v", ref, v, err)
		}
		return a
	}
	early := auth(s1, "early")
	clk.Advance(12 * time.Hour)
	late := auth(s1, "late")
	other := auth(s1, "other")
	clk.Set(t0.Add(3 * day))
	s2, h2 := stateSim(t, NameStripe, dir, clk) // a restarted process
	clk.Set(t0.Add(7*day - time.Minute))
	if a, err := s2.Capture(ctx, CaptureRequest{ID: early.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "early", 1, "capture")}); err != nil || a.Status != StatusCaptured {
		t.Fatalf("capture within the lapse: %+v %v", a, err)
	}
	// 7 days after the authorisation (not after its TEST page's expiry, a day later)
	clk.Set(t0.Add(12*time.Hour + 7*day))
	if a, err := s2.Retrieve(ctx, late.ID); err != nil || a.Status != StatusVoided {
		t.Fatalf("lapsed authorisation: %+v %v", a, err)
	}
	if ev := h2.last(); ev.Type != EventPaymentVoided || ev.AttemptID != late.ID {
		t.Fatalf("lapse event %+v", ev)
	}
	if _, err := s2.Capture(ctx, CaptureRequest{ID: other.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "other", 1, "capture")}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("capture of a lapsed authorisation: %v", err)
	}
	if ev := h2.last(); ev.Type != EventPaymentVoided || ev.AttemptID != other.ID {
		t.Fatalf("lapse event of the refused capture %+v", ev)
	}
	sameAfterRestart(t, "after the lapse", s2, dir, clk)

	// bKash: approved, never executed; ExpireDue voids it too
	b, _ := stateSim(t, NameBkash, dir, clk)
	ba, _ := b.CreatePayment(ctx, payReq(t, "wallet", 1000, "BDT"))
	if _, err := b.Complete(ctx, tokenOf(t, ba), OutcomeApprove); err != nil {
		t.Fatal(err)
	}
	clk.Advance(7 * day)
	if n := b.ExpireDue(ctx); n != 1 {
		t.Fatalf("ExpireDue voided %d", n)
	}
	if a, err := b.Capture(ctx, CaptureRequest{ID: ba.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "wallet", 1, "capture")}); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("execute of a lapsed bKash authorisation: %+v %v", a, err)
	}
}

// BUG-0995: on a dev stack most of the file is E2E workspaces that `owletly dev prune-e2e` deleted long ago, whose
// captured payments, subscriptions and connected accounts the retention keeps for months. ForgetSimulatorTenants drops
// everything of the deleted workspaces from every simulator's file and nothing of the others; a running process reads
// the smaller file.
func TestSimulatorForgetTenants(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	clk := clock.NewFixed(time.Now().UTC().Truncate(time.Second)) // ForgetSimulatorTenants runs on the real clock
	tenantB := uuid.MustParse("0192f0aa-0000-7000-8000-00000000000b")
	stripe, _ := stateSim(t, NameStripe, dir, clk)
	bkash, _ := stateSim(t, NameBkash, dir, clk)
	type made struct{ pay, sub, acct string }
	fill := func(s *Simulator, tenant uuid.UUID, cur string) made {
		t.Helper()
		k := func(purpose, op string) string {
			t.Helper()
			k, err := IdempotencyKey(tenant, purpose, "ws", 1, op)
			if err != nil {
				t.Fatal(err)
			}
			return k
		}
		req := payReq(t, "order", 2000, cur)
		req.TenantID, req.IdempotencyKey = tenant, k(PurposeOrderPrepayment, "")
		a, err := s.CreatePayment(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Complete(ctx, tokenOf(t, a), OutcomeApprove); err != nil {
			t.Fatal(err)
		}
		if s.Capabilities().ConfirmRequired {
			if _, err := s.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: k(PurposeOrderPrepayment, "capture")}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := s.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(500, cur), IdempotencyKey: k(PurposeOrderPrepayment, "refund-1")}); err != nil {
			t.Fatal(err)
		}
		m := made{pay: a.ID}
		if !s.Capabilities().Recurring {
			return m
		}
		cust, err := s.CreateCustomer(ctx, CustomerRequest{IdempotencyKey: k(PurposeCustomer, ""), TenantID: tenant, Reference: "ws", Email: "o@shop.test"})
		if err != nil {
			t.Fatal(err)
		}
		chk, err := s.CreateSubscriptionCheckout(ctx, SubscriptionCheckoutRequest{IdempotencyKey: k(PurposeSubscription, ""), TenantID: tenant,
			Owner: OwnerBilling, Reference: "sub", CustomerID: cust.ID, SuccessURL: "https://console.test/ok", CancelURL: "https://console.test/no",
			Price: Price{Code: "growth", Name: "Owletly Growth", Amount: money.New(4900, cur), Interval: IntervalMonth}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Complete(ctx, tokenOf(t, chk), OutcomeApprove); err != nil {
			t.Fatal(err)
		}
		for _, at := range s.Attempts() {
			if at.ID == chk.ID {
				m.sub = at.SubscriptionID
			}
		}
		if _, err := s.Renew(ctx, m.sub, RenewPaid); err != nil {
			t.Fatal(err)
		}
		acct, err := s.CreateAccount(ctx, AccountRequest{IdempotencyKey: k(PurposeAccount, ""), TenantID: tenant, Country: "au", Email: "m@shop.test"})
		if err != nil {
			t.Fatal(err)
		}
		m.acct = acct.ID
		if _, err := s.Payout(ctx, tenant); err != nil {
			t.Fatal(err)
		}
		return m
	}
	sa, sb := fill(stripe, tenantA, "USD"), fill(stripe, tenantB, "USD")
	ba, bb := fill(bkash, tenantA, "BDT"), fill(bkash, tenantB, "BDT")

	// a file it cannot open (its lock is a directory) is named in the error and left; the files after it are still done
	// (it stopped at the first one, so stripe.json, after nagad.json, kept the workspace)
	broken := filepath.Join(dir, "payment", NameNagad)
	if err := os.WriteFile(broken+".json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(broken+".lock", 0o700); err != nil {
		t.Fatal(err)
	}
	n, err := ForgetSimulatorTenants(dir, []uuid.UUID{tenantA}, nil)
	if err == nil || !strings.Contains(err.Error(), "payment simulator "+NameNagad+":") ||
		n != 3 { // Stripe: the payment and the subscription checkout; bKash: the payment
		t.Fatalf("forgot %d sessions: %v", n, err)
	}
	if err := os.Remove(broken + ".lock"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(broken + ".json"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Simulator{stripe, bkash} {
		b := mustRead(t, s.StateFile())
		if strings.Contains(string(b), tenantA.String()) || !strings.Contains(string(b), tenantB.String()) {
			t.Fatalf("%s: the forgotten workspace is still in the file, or the other one is not", s.Name())
		}
		var st simState
		if err := json.Unmarshal(b, &st); err != nil {
			t.Fatal(err)
		}
		recurring := s.Capabilities().Recurring
		if want := map[bool]int{true: 2, false: 1}[recurring]; len(st.Sessions) != want || len(st.Refunds) != 1 {
			t.Fatalf("%s: %d sessions, %d refunds", s.Name(), len(st.Sessions), len(st.Refunds))
		}
		if recurring && (len(st.Customers) != 1 || len(st.Subs) != 1 || len(st.Invoices) != 1 || len(st.Accounts) != 1 || len(st.Payouts) != 1) {
			t.Fatalf("%s: customers %d, subscriptions %d, invoices %d, accounts %d, payouts %d", s.Name(),
				len(st.Customers), len(st.Subs), len(st.Invoices), len(st.Accounts), len(st.Payouts))
		}
	}
	// the running processes read the smaller files
	for _, c := range []struct {
		s         *Simulator
		gone, has made
	}{{stripe, sa, sb}, {bkash, ba, bb}} {
		if _, err := c.s.Retrieve(ctx, c.gone.pay); !apperr.IsNotFound(err) {
			t.Fatalf("%s: the forgotten payment: %v", c.s.Name(), err)
		}
		if _, err := c.s.Retrieve(ctx, c.has.pay); err != nil {
			t.Fatalf("%s: the other workspace's payment: %v", c.s.Name(), err)
		}
	}
	if _, err := stripe.RetrieveSubscription(ctx, sa.sub); !apperr.IsNotFound(err) {
		t.Fatalf("the forgotten subscription: %v", err)
	}
	if _, err := stripe.RetrieveAccount(ctx, sa.acct); !apperr.IsNotFound(err) {
		t.Fatalf("the forgotten account: %v", err)
	}
	if _, err := stripe.RetrieveSubscription(ctx, sb.sub); err != nil {
		t.Fatalf("the other subscription: %v", err)
	}
	if st, err := stripe.ListSettlements(ctx, SettlementQuery{TenantID: tenantA}); err != nil || len(st) != 0 {
		t.Fatalf("the forgotten payouts: %+v %v", st, err)
	}
	sameAfterRestart(t, "stripe after forgetting", stripe, dir, clk)
	sameAfterRestart(t, "bkash after forgetting", bkash, dir, clk)
	// nothing left to forget; nothing to do without a directory
	if n, err := ForgetSimulatorTenants(dir, []uuid.UUID{tenantA}, nil); err != nil || n != 0 {
		t.Fatalf("forgetting again: %d %v", n, err)
	}
	if n, err := ForgetSimulatorTenants("", []uuid.UUID{tenantB}, nil); err != nil || n != 0 {
		t.Fatalf("without a directory: %d %v", n, err)
	}
}
