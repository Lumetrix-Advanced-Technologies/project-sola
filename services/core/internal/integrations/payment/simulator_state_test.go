package payment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Every read-only section (rLock) of a simulator with a state file checks that it changed nothing it did not report
// (a missed changed() would lose that change at the next restart).
func init() { simVerifyReads = true }

// stateSim is one owletly-core process's simulator on the state directory dir (same secret and clock as the others).
func stateSim(t *testing.T, name, dir string, clk clock.Clock) (*Simulator, *hook) {
	t.Helper()
	h := &hook{}
	s := NewSimulator(ikit.Config{Name: name, Clock: clk, WebhookSecret: testSecret},
		SimOptions{PublicBaseURL: "https://pay.owletly.test/", Deliver: h.deliver, StateDir: dir})
	h.sim = s
	t.Cleanup(func() { _ = s.Close() })
	return s, h
}

func stateJSON(t *testing.T, s *Simulator) string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := json.Marshal(s.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// sameAfterRestart fails when a process started now on dir would not see exactly s's state (a change s did not write).
func sameAfterRestart(t *testing.T, step string, s *Simulator, dir string, clk clock.Clock) {
	t.Helper()
	fresh := NewSimulator(ikit.Config{Name: s.Name(), Clock: clk, WebhookSecret: testSecret}, SimOptions{StateDir: dir})
	defer fresh.Close()
	if got, want := stateJSON(t, fresh), stateJSON(t, s); got != want {
		t.Fatalf("%s: the state a restart reads differs from the running simulator's\nfile: %s\nlive: %s", step, got, want)
	}
}

// BUG-0861: a core restart (every deploy) lost the payment simulator's state, so the advance refund after a
// cancellation failed with not_found ("refund it by hand") and open TEST sessions could no longer be retrieved.
func TestSimulatorStateSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	clk := clock.NewFixed(time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC))
	s1, _ := stateSim(t, NameBkash, dir, clk)
	paid, err := s1.CreatePayment(ctx, payReq(t, "adv-1", 50000, "BDT"))
	if err != nil {
		t.Fatal(err)
	}
	if v, err := s1.Complete(ctx, tokenOf(t, paid), OutcomeApprove); err != nil || v.Status != StatusAuthorised {
		t.Fatalf("approve %+v %v", v, err)
	}
	if c, err := s1.Capture(ctx, CaptureRequest{ID: paid.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "adv-1", 1, "capture")}); err != nil || c.Status != StatusCaptured {
		t.Fatalf("capture %+v %v", c, err)
	}
	open, err := s1.CreatePayment(ctx, payReq(t, "adv-2", 30000, "BDT"))
	if err != nil {
		t.Fatal(err)
	}
	if s1.StateFile() != filepath.Join(dir, "payment", NameBkash+".json") {
		t.Fatalf("state file %q", s1.StateFile())
	}

	// the process is replaced (no Close: every change was written when it happened)
	s2, h2 := stateSim(t, NameBkash, dir, clk)
	got, err := s2.Retrieve(ctx, paid.ID)
	if err != nil || got.Status != StatusCaptured || got.AmountCaptured.Minor != 50000 || got.PaymentMethod == nil ||
		got.PaymentMethod.Last4 != "5678" || got.Reference != "adv-1" || got.Metadata[MetaTenant] != tenantA.String() {
		t.Fatalf("captured attempt after the restart %+v %v", got, err)
	}
	rk := key(t, PurposeOrderPrepayment, "adv-1", 1, "refund-1")
	r, err := s2.Refund(ctx, RefundRequest{PaymentID: paid.ID, Amount: money.New(20000, "BDT"), Reason: "order cancelled", IdempotencyKey: rk})
	if err != nil || r.Status != RefundSucceeded {
		t.Fatalf("refund of a payment captured before the restart: %+v %v", r, err)
	}
	if ev := h2.last(); ev.Type != EventPaymentRefunded || ev.AttemptID != paid.ID || ev.Owner != OwnerPayments {
		t.Fatalf("refund event %+v", ev)
	}
	if a, _ := s2.Retrieve(ctx, paid.ID); a.Status != StatusPartiallyRefunded || a.AmountRefunded.Minor != 20000 {
		t.Fatalf("after the refund %+v", a)
	}
	// a still-open session is retrieved (not "not found", which closed it as unknown before)
	if a, err := s2.Retrieve(ctx, open.ID); err != nil || a.Status != StatusRequiresAction || a.Amount.Minor != 30000 {
		t.Fatalf("open session after the restart %+v %v", a, err)
	}
	if v, err := s2.Session(tokenOf(t, open)); err != nil || v.ID != open.ID || v.Status != StatusRequiresAction || v.ReturnURL != payReq(t, "adv-2", 30000, "BDT").ReturnURL {
		t.Fatalf("TEST page after the restart %+v %v", v, err)
	}
	if len(s2.Sessions()) != 2 || s2.Attempts()[0].ID != paid.ID || s2.Attempts()[1].ID != open.ID {
		t.Fatalf("sessions keep their order: %+v", s2.Attempts())
	}

	// and again: the refund and the idempotency keys survive the next restart
	s3, _ := stateSim(t, NameBkash, dir, clk)
	if again, err := s3.Refund(ctx, RefundRequest{PaymentID: paid.ID, Amount: money.New(20000, "BDT"), Reason: "order cancelled", IdempotencyKey: rk}); err != nil || again.ID != r.ID {
		t.Fatalf("replayed refund key: %+v %v (want %s)", again, err, r.ID)
	}
	if _, err := s3.Refund(ctx, RefundRequest{PaymentID: paid.ID, Amount: money.New(100, "BDT"), IdempotencyKey: rk}); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("the key reused for another refund: %v", err)
	}
	if again, err := s3.CreatePayment(ctx, payReq(t, "adv-1", 50000, "BDT")); err != nil || again.ID != paid.ID || again.Status != StatusPartiallyRefunded {
		t.Fatalf("replayed payment key: %+v %v", again, err)
	}
	if len(s3.Refunds()) != 1 {
		t.Fatalf("refunds %+v", s3.Refunds())
	}
	// the payer's name and number are never written (only the last four digits the TEST method shows)
	b, err := os.ReadFile(s3.StateFile())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "Rahim") || strings.Contains(string(b), "1712345678") {
		t.Fatalf("payer details in the state file: %s", b)
	}
	if fi, err := os.Stat(s3.StateFile()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode %v %v", fi.Mode(), err)
	}
}

// BUG-0861: every operation that changes the simulator writes its state (what a restart reads is exactly what ran).
func TestSimulatorStatePersistsEveryOperation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	clk := clock.NewFixed(time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC))
	s, h := stateSim(t, NameStripe, dir, clk)
	check := func(step string) { t.Helper(); sameAfterRestart(t, step, s, dir, clk) }
	must := func(step string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		check(step)
	}

	// one-off payments: authorise, partial capture, refund, dispute lost, payout; automatic capture and full refund;
	// void of an open session; expiry
	manual := payReq(t, "p1", 10000, "USD")
	manual.CaptureMethod = CaptureManual
	a, err := s.CreatePayment(ctx, manual)
	must("create", err)
	_, err = s.Complete(ctx, tokenOf(t, a), OutcomeApprove)
	must("approve", err)
	part := money.New(8000, "USD")
	_, err = s.Capture(ctx, CaptureRequest{ID: a.ID, Amount: &part, IdempotencyKey: key(t, PurposeOrderPrepayment, "p1", 1, "capture")})
	must("capture", err)
	_, err = s.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(1000, "USD"), IdempotencyKey: key(t, PurposeOrderPrepayment, "p1", 1, "refund-1")})
	must("refund", err)
	_, err = s.Dispute(ctx, a.ID)
	must("dispute", err)
	_, err = s.ResolveDispute(ctx, a.ID, false)
	must("dispute lost", err)
	b, _ := s.CreatePayment(ctx, payReq(t, "p2", 2000, "USD"))
	_, err = s.Complete(ctx, tokenOf(t, b), OutcomeApprove)
	must("auto capture", err)
	_, err = s.Refund(ctx, RefundRequest{PaymentID: b.ID, Amount: money.New(2000, "USD"), IdempotencyKey: key(t, PurposeOrderPrepayment, "p2", 1, "refund-1")})
	must("full refund", err)
	_, err = s.Payout(ctx, tenantA)
	must("payout", err)
	c, _ := s.CreatePayment(ctx, payReq(t, "p3", 3000, "USD"))
	_, err = s.Void(ctx, VoidRequest{ID: c.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "p3", 1, "void")})
	must("void", err)
	d, _ := s.CreatePayment(ctx, payReq(t, "p4", 4000, "USD"))
	e, _ := s.CreatePayment(ctx, payReq(t, "p5", 5000, "USD"))
	_, err = s.Complete(ctx, tokenOf(t, e), OutcomeDecline)
	must("decline", err)
	clk.Advance(25 * time.Hour)
	if n := s.ExpireDue(ctx); n != 1 {
		t.Fatalf("expired %d", n)
	}
	check("expire due")
	if got, _ := s.Retrieve(ctx, d.ID); got.Status != StatusExpired {
		t.Fatalf("expired session %+v", got)
	}
	// a session another process opened without a shared directory is adopted from its token, and kept
	other := NewSimulator(ikit.Config{Name: NameStripe, Clock: clk, WebhookSecret: testSecret}, SimOptions{})
	f, _ := other.CreatePayment(ctx, payReq(t, "p6", 6000, "USD"))
	_, err = s.Session(tokenOf(t, f))
	must("adopt", err)

	// recurring: customer, tax rate, subscription checkout, renewals, 3-D Secure confirmation, upgrade, cancellation
	cust, err := s.CreateCustomer(ctx, CustomerRequest{IdempotencyKey: key(t, PurposeCustomer, "tenant-a", 1, ""), TenantID: tenantA,
		Reference: "tenant-a", Name: "Dhaka Threads", Email: "owner@shop.test"})
	must("customer", err)
	gst, err := s.EnsureTaxRate(ctx, TaxRateRequest{IdempotencyKey: key(t, PurposeTaxRate, "gst", 1, ""), TenantID: tenantA,
		Key: "AU_GST:GST10:1000:exclusive", DisplayName: "GST", RateBps: 1000})
	must("tax rate", err)
	chk, err := s.CreateSubscriptionCheckout(ctx, SubscriptionCheckoutRequest{IdempotencyKey: key(t, PurposeSubscription, "tenant-a", 1, ""),
		TenantID: tenantA, Owner: OwnerBilling, Reference: "sub-1", CustomerID: cust.ID, TaxRateIDs: []string{gst.ID},
		Price:      Price{Code: "growth", Name: "Owletly Growth", Amount: money.New(4900, "AUD"), Interval: IntervalMonth},
		SuccessURL: "https://console.test/ok", CancelURL: "https://console.test/no"})
	must("subscription checkout", err)
	done, err := s.Complete(ctx, tokenOf(t, chk), OutcomeApprove)
	must("subscribe", err)
	subID := ""
	for _, at := range s.Attempts() {
		if at.ID == done.ID {
			subID = at.SubscriptionID
		}
	}
	_, err = s.Renew(ctx, subID, RenewPaid)
	must("renew paid", err)
	_, err = s.Renew(ctx, subID, RenewActionRequired)
	must("renew action required", err)
	inv := h.last().InvoiceID // subscription.updated names the invoice waiting for the customer
	_, err = s.ConfirmInvoice(ctx, inv)
	must("confirm invoice", err)
	_, err = s.UpdateSubscription(ctx, SubscriptionUpdateRequest{ID: subID, Proration: ProrationAlwaysInvoice, IdempotencyKey: key(t, PurposeSubscription, "tenant-a", 1, "update-1"),
		Price: Price{Code: "scale", Name: "Owletly Scale", Amount: money.New(9900, "AUD"), Interval: IntervalMonth}})
	must("upgrade", err)
	// a refusal stored under a key is a FailWith test control: kept in memory, never written
	s.FailWith("subscription_update", ErrRejected.WithMessage("card declined"))
	refusal := SubscriptionUpdateRequest{ID: subID, Proration: ProrationAlwaysInvoice, IdempotencyKey: key(t, PurposeSubscription, "tenant-a", 1, "update-2"),
		Price: Price{Code: "max", Name: "Owletly Max", Amount: money.New(19900, "AUD"), Interval: IntervalMonth}}
	if _, err := s.UpdateSubscription(ctx, refusal); !errors.Is(err, ErrRejected) {
		t.Fatalf("injected refusal: %v", err)
	}
	s.FailWith("subscription_update", nil)
	check("stored refusal")
	if _, err := s.UpdateSubscription(ctx, refusal); !errors.Is(err, ErrRejected) {
		t.Fatalf("the refusal replays in this process: %v", err)
	}
	_, err = s.CancelSubscription(ctx, CancelSubscriptionRequest{ID: subID, AtPeriodEnd: true, IdempotencyKey: key(t, PurposeSubscription, "tenant-a", 1, "cancel")})
	must("cancel at period end", err)
	_, err = s.Renew(ctx, subID, RenewPaid)
	must("ends at the period end", err)

	// connected accounts: create, onboarding, Connect OAuth
	acct, err := s.CreateAccount(ctx, AccountRequest{IdempotencyKey: key(t, PurposeAccount, "tenant-a", 1, ""), TenantID: tenantA, Country: "au", Email: "m@shop.test"})
	must("account", err)
	_, err = s.CompleteOnboarding(ctx, acct.ID)
	must("onboarding", err)
	u, err := s.OAuthAuthorizeURL(OAuthLinkRequest{ClientID: "ca_test", State: "state-0123456789abcdef", RedirectURI: "https://api.owletly.test/oauth"})
	must("oauth authorise", err)
	pu, _ := url.Parse(u)
	_, err = s.CompleteOAuth(ctx, pu.Query().Get("code"))
	must("oauth complete", err)

	// what a restarted process answers
	r, _ := stateSim(t, NameStripe, dir, clk)
	if sub, err := r.RetrieveSubscription(ctx, subID); err != nil || sub.Status != SubscriptionCanceled || sub.Price.Code != "scale" {
		t.Fatalf("subscription %+v %v", sub, err)
	}
	if pi, err := r.RetrieveInvoice(ctx, inv); err != nil || pi.Status != "paid" {
		t.Fatalf("invoice %+v %v", pi, err)
	}
	if ac, err := r.RetrieveAccount(ctx, acct.ID); err != nil || !ac.ChargesEnabled || !ac.MerchantOwned() {
		t.Fatalf("account %+v %v", ac, err)
	}
	if st, err := r.ListSettlements(ctx, SettlementQuery{TenantID: tenantA}); err != nil || len(st) != 1 || len(st[0].Lines) == 0 {
		t.Fatalf("settlements %+v %v", st, err)
	}
	if _, err := r.CompleteOAuth(ctx, pu.Query().Get("code")); !errors.Is(err, ErrRejected) {
		t.Fatalf("a used OAuth code stays used: %v", err)
	}
	if _, err := r.Capture(ctx, CaptureRequest{ID: a.ID, IdempotencyKey: key(t, PurposeOrderPrepayment, "p1", 1, "capture")}); err != nil {
		t.Fatalf("capture replay after the restart: %v", err)
	}
	if again, _ := r.Payout(ctx, tenantA); len(again) != 0 {
		t.Fatalf("what was paid out before the restart is not paid out again: %+v", again)
	}
	if len(r.Deliveries()) != 0 {
		t.Fatal("deliveries are a test control of one process")
	}
}

// BUG-0861 (e2e runbook): an SSLCommerz refund is pending until its status is asked; a restart in between lost it.
func TestSimulatorStatePendingRefundAcrossRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	clk := clock.NewFixed(time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC))
	s1, _ := stateSim(t, NameSSLCommerz, dir, clk)
	a, _ := s1.CreatePayment(ctx, payReq(t, "card-1", 150000, "BDT"))
	if _, err := s1.Complete(ctx, tokenOf(t, a), OutcomeApprove); err != nil {
		t.Fatal(err)
	}
	r, err := s1.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(150000, "BDT"), IdempotencyKey: key(t, PurposeOrderPrepayment, "card-1", 1, "refund-1")})
	if err != nil || r.Status != RefundPending {
		t.Fatalf("pending refund %+v %v", r, err)
	}
	s2, _ := stateSim(t, NameSSLCommerz, dir, clk)
	if got, err := s2.RefundStatus(ctx, r.ID); err != nil || got.Status != RefundSucceeded {
		t.Fatalf("refund status after the restart %+v %v", got, err)
	}
	if got, _ := s2.Retrieve(ctx, a.ID); got.Status != StatusRefunded {
		t.Fatalf("payment %+v", got)
	}
}

// Retrieve and the TEST page only read (rLock) but may expire a session or adopt a token: those changes are written.
func TestSimulatorStateReadsWriteWhatTheyChange(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	clk := clock.NewFixed(time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC))
	s, h := stateSim(t, NameBkash, dir, clk)
	a, _ := s.CreatePayment(ctx, payReq(t, "late-1", 1000, "BDT"))
	b, _ := s.CreatePayment(ctx, payReq(t, "late-2", 2000, "BDT"))
	before := mustRead(t, s.StateFile())
	for range 3 { // reads that change nothing write nothing
		_, _ = s.Retrieve(ctx, a.ID)
		_, _ = s.Session(tokenOf(t, b))
		_ = s.Sessions()
		_ = s.Attempts()
	}
	if string(mustRead(t, s.StateFile())) != string(before) {
		t.Fatal("a read rewrote the state")
	}
	clk.Advance(25 * time.Hour)
	if got, err := s.Retrieve(ctx, a.ID); err != nil || got.Status != StatusExpired {
		t.Fatalf("retrieve past the expiry %+v %v", got, err)
	}
	sameAfterRestart(t, "expired by Retrieve", s, dir, clk)
	if ev := h.last(); ev.Type != EventPaymentExpired || ev.AttemptID != a.ID {
		t.Fatalf("expiry event %+v", ev)
	}
	// a token another process issued (no shared directory) is adopted by the TEST page and kept
	other := NewSimulator(ikit.Config{Name: NameBkash, Clock: clk, WebhookSecret: testSecret}, SimOptions{})
	c, _ := other.CreatePayment(ctx, payReq(t, "late-3", 3000, "BDT"))
	if v, err := s.Session(tokenOf(t, c)); err != nil || v.ID != c.ID {
		t.Fatalf("adopt %+v %v", v, err)
	}
	sameAfterRestart(t, "adopted by the TEST page", s, dir, clk)
}

// The guard behind rLock: a read-only section that changes the state without reporting it fails the tests.
func TestSimulatorStateReadOnlyGuard(t *testing.T) {
	s, _ := stateSim(t, NameStripe, t.TempDir(), clock.NewFixed(time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC)))
	defer func() {
		if recover() == nil {
			t.Fatal("an unreported change in a read-only section went unnoticed")
		}
	}()
	s.mu.rLock()
	s.seq++
	s.mu.rUnlock()
}

// Two processes on one directory (the CLI next to the server) see each other's changes and lose none.
func TestSimulatorStateSharedBetweenProcesses(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	clk := clock.NewFixed(time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC))
	api, _ := stateSim(t, ikit.SimulatorName, dir, clk)
	cli, _ := stateSim(t, ikit.SimulatorName, dir, clk)
	a, _ := api.CreatePayment(ctx, payReq(t, "x1", 1000, "BDT"))
	if v, err := cli.Complete(ctx, tokenOf(t, a), OutcomeApprove); err != nil || v.Status != StatusCaptured {
		t.Fatalf("the other process completes it %+v %v", v, err)
	}
	if got, _ := api.Retrieve(ctx, a.ID); got.Status != StatusCaptured {
		t.Fatalf("the first process sees the capture %+v", got)
	}
	var wg sync.WaitGroup
	for i := range 20 {
		for _, s := range []*Simulator{api, cli} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ref := fmt.Sprintf("api-%d", i)
				if s == cli {
					ref = fmt.Sprintf("cli-%d", i)
				}
				if _, err := s.CreatePayment(ctx, payReq(t, ref, 1000, "BDT")); err != nil {
					t.Error(err)
				}
			}()
		}
	}
	wg.Wait()
	fresh, _ := stateSim(t, ikit.SimulatorName, dir, clk)
	if n := len(fresh.Attempts()); n != 41 {
		t.Fatalf("a write was lost: %d sessions, want 41", n)
	}
	if n := len(api.Attempts()); n != 41 {
		t.Fatalf("the api process sees %d sessions, want 41", n)
	}
}

func TestSimulatorWithoutStateDirStaysInMemory(t *testing.T) {
	ctx := context.Background()
	s, _, clk := newSim(t, NameStripe)
	if s.StateFile() != "" {
		t.Fatalf("state file without a directory: %q", s.StateFile())
	}
	a, _ := s.CreatePayment(ctx, payReq(t, "m1", 1000, "USD"))
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	other := NewSimulator(ikit.Config{Name: NameStripe, Clock: clk, WebhookSecret: testSecret}, SimOptions{})
	if _, err := other.Retrieve(ctx, a.ID); !apperr.IsNotFound(err) {
		t.Fatalf("another process without a directory does not know it: %v", err)
	}
	// a provider name that is not a safe file name stays in memory
	dir := t.TempDir()
	odd := NewSimulator(ikit.Config{Name: "../escape", Clock: clk, WebhookSecret: testSecret}, SimOptions{StateDir: dir})
	if odd.StateFile() != "" {
		t.Fatalf("unsafe name got a state file %q", odd.StateFile())
	}
	if _, err := odd.CreatePayment(ctx, payReq(t, "m2", 1000, "USD")); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("files written for an unsafe name: %v", entries)
	}
}

func TestSimulatorStateFileRecovery(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	clk := clock.NewFixed(time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC))
	path := filepath.Join(dir, "payment", NameStripe+".json")
	// no file is written before anything happens
	s0, _ := stateSim(t, NameStripe, dir, clk)
	_ = s0.Sessions()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an empty simulator wrote its state: %v", err)
	}
	_ = s0.Close()
	// an unreadable file is ignored (a warning) and replaced on the next change
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s1, _ := stateSim(t, NameStripe, dir, clk)
	if len(s1.Sessions()) != 0 {
		t.Fatal("unreadable state loaded")
	}
	a, _ := s1.CreatePayment(ctx, payReq(t, "r1", 1000, "USD"))
	var st simState
	if b, err := os.ReadFile(path); err != nil || json.Unmarshal(b, &st) != nil || len(st.Sessions) != 1 || st.Provider != NameStripe {
		t.Fatalf("state rewritten: %+v %v", st, err)
	}
	// another provider's file is never read as this one's
	if err := os.WriteFile(filepath.Join(dir, "payment", NameBkash+".json"), mustRead(t, path), 0o600); err != nil {
		t.Fatal(err)
	}
	bk, _ := stateSim(t, NameBkash, dir, clk)
	if len(bk.Sessions()) != 0 {
		t.Fatal("stripe's state loaded by the bkash simulator")
	}
	// BUG-0997: the directory emptied under a running process (alpha graduation, a dev reset) is a purge: neither a read
	// nor a refused change writes the old state back (before, any section rewrote the whole copy), the purged session is
	// gone, and the next change writes only what is new; the process locks the lock file now at the path
	if err := os.RemoveAll(filepath.Join(dir, "payment")); err != nil {
		t.Fatal(err)
	}
	if _, err := s1.Retrieve(ctx, a.ID); !apperr.IsNotFound(err) {
		t.Fatalf("a purged session is still retrieved: %v", err)
	}
	if _, err := s1.Refund(ctx, RefundRequest{PaymentID: a.ID, Amount: money.New(100, "USD"), IdempotencyKey: key(t, PurposeOrderPrepayment, "r1", 1, "refund-1")}); !apperr.IsNotFound(err) {
		t.Fatalf("refund of a purged session: %v", err)
	}
	_ = s1.Sessions()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a read or a refused change wrote the purged state again: %v", err)
	}
	if !sameFile(s1.store.lock, filepath.Join(dir, "payment", NameStripe+".lock")) {
		t.Fatal("the process still locks the deleted lock file")
	}
	if _, err := s1.CreatePayment(ctx, payReq(t, "r1b", 1000, "USD")); err != nil {
		t.Fatal(err)
	}
	var after simState
	if b, err := os.ReadFile(path); err != nil || json.Unmarshal(b, &after) != nil || len(after.Sessions) != 1 || after.Sessions[0].At.Reference != "r1b" {
		t.Fatalf("state after the purge: %+v %v", after, err)
	}
	if again, err := s1.CreatePayment(ctx, payReq(t, "r1", 1000, "USD")); err != nil || again.Status != StatusRequiresAction {
		t.Fatalf("the purged session's key makes a new session: %+v %v", again, err)
	}
	// after Close the simulator keeps working in memory and writes nothing more
	if err := s1.Close(); err != nil || s1.StateFile() != "" {
		t.Fatalf("close %v %q", err, s1.StateFile())
	}
	before := mustRead(t, path)
	if _, err := s1.CreatePayment(ctx, payReq(t, "r2", 1000, "USD")); err != nil {
		t.Fatal(err)
	}
	if string(mustRead(t, path)) != string(before) {
		t.Fatal("written after Close")
	}
}

// BUG-0997: alpha graduation empties the state directory while owletly-core runs. A process started afterwards (the
// CLI, a second core) made a new lock file while the running one kept locking the deleted one, so they no longer
// excluded each other: in the bug's overlay repro 31 of 62 concurrent payments were lost from the file. Every section
// now locks the file at the lock path, so both processes exclude each other again, and the purge drops the old state.
func TestSimulatorStateLockSurvivesPurge(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	clk := clock.NewFixed(time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC))
	api, _ := stateSim(t, ikit.SimulatorName, dir, clk)
	old, err := api.CreatePayment(ctx, payReq(t, "before-purge", 1000, "BDT"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "payment")); err != nil {
		t.Fatal(err)
	}
	cli, _ := stateSim(t, ikit.SimulatorName, dir, clk) // started after the purge: a new lock file
	const each = 30
	var wg sync.WaitGroup
	for i := range each {
		for _, s := range []*Simulator{api, cli} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ref := fmt.Sprintf("api-%d", i)
				if s == cli {
					ref = fmt.Sprintf("cli-%d", i)
				}
				if _, err := s.CreatePayment(ctx, payReq(t, ref, 1000, "BDT")); err != nil {
					t.Error(err)
				}
			}()
		}
	}
	wg.Wait()
	var st simState
	if b, err := os.ReadFile(api.StateFile()); err != nil || json.Unmarshal(b, &st) != nil || len(st.Sessions) != 2*each {
		t.Fatalf("the file holds %d sessions, want %d (a write was lost, or the purged session written back): %v", len(st.Sessions), 2*each, err)
	}
	for name, s := range map[string]*Simulator{"api": api, "cli": cli} {
		if n := len(s.Attempts()); n != 2*each {
			t.Fatalf("the %s process sees %d sessions, want %d", name, n, 2*each)
		}
		if _, err := s.Retrieve(ctx, old.ID); !apperr.IsNotFound(err) {
			t.Fatalf("the %s process still knows the purged session: %v", name, err)
		}
	}
}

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

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
