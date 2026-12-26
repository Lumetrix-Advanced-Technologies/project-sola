package payment

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

func TestSimulatorSubscriptions(t *testing.T) {
	ctx := context.Background()
	s, h, clk := newSim(t, NameStripe)
	cust, err := s.CreateCustomer(ctx, CustomerRequest{IdempotencyKey: key(t, PurposeCustomer, "tenant-a", 1, ""), TenantID: tenantA,
		Reference: "tenant-a", Name: "Dhaka Threads", Email: "owner@shop.test", InvoiceFooter: "Owletly is a business name of Lumetrix."})
	if err != nil || !strings.HasPrefix(cust.ID, "simcus_") || cust.InvoiceFooter != "Owletly is a business name of Lumetrix." {
		t.Fatalf("customer %+v %v", cust, err)
	}
	// the seller's legal line is replaced in place once the ABN is recorded (beta E15)
	if upd, err := s.UpdateCustomer(ctx, UpdateCustomerRequest{CustomerID: cust.ID, InvoiceFooter: "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901."}); err != nil ||
		upd.ID != cust.ID || upd.InvoiceFooter != "Owletly is a business name of Lumetrix Pty Ltd, ABN 12 345 678 901." || s.Customers()[0].InvoiceFooter != upd.InvoiceFooter {
		t.Fatalf("update customer %+v %v", upd, err)
	}
	if _, err := s.UpdateCustomer(ctx, UpdateCustomerRequest{CustomerID: "simcus_missing", InvoiceFooter: "x"}); apperr.From(err).Kind != apperr.KindNotFound {
		t.Fatalf("update of an unknown customer: %v", err)
	}
	price := Price{Code: "growth", Name: "Owletly Growth", Amount: money.New(4900, "AUD"), Interval: IntervalMonth}
	chk := SubscriptionCheckoutRequest{IdempotencyKey: key(t, PurposeSubscription, "tenant-a", 1, ""), TenantID: tenantA, Owner: OwnerBilling,
		Reference: "sub-1", CustomerID: cust.ID, Price: price, SuccessURL: "https://console.test/billing?ok=1", CancelURL: "https://console.test/billing"}
	a, err := s.CreateSubscriptionCheckout(ctx, chk)
	if err != nil || a.Status != StatusRequiresAction || a.CustomerID != cust.ID {
		t.Fatalf("checkout %+v %v", a, err)
	}
	bad := chk
	bad.CustomerID = "simcus_missing"
	bad.IdempotencyKey = key(t, PurposeSubscription, "tenant-a", 2, "")
	if _, err := s.CreateSubscriptionCheckout(ctx, bad); !apperr.IsNotFound(err) {
		t.Fatalf("unknown customer: %v", err)
	}
	view, _ := s.Complete(ctx, tokenOf(t, a), OutcomeApprove)
	if view.Kind != SimKindSubscription || view.Price == nil || view.Price.Code != "growth" || view.RedirectURL != chk.SuccessURL {
		t.Fatalf("view %+v", view)
	}
	if ts := strings.Join(h.types(), ","); ts != "checkout.completed,subscription.created,invoice.paid" {
		t.Fatalf("events %s", ts)
	}
	if h.owner[0] != OwnerBilling {
		t.Fatalf("delivered to %s", h.owner[0])
	}
	got, _ := s.Retrieve(ctx, a.ID)
	sub, err := s.RetrieveSubscription(ctx, got.SubscriptionID)
	if err != nil || sub.Status != SubscriptionActive || sub.CustomerID != cust.ID || sub.CurrentPeriodEnd == nil ||
		!sub.CurrentPeriodEnd.Equal(clk.Now().AddDate(0, 1, 0)) || sub.Metadata[MetaTenant] != tenantA.String() {
		t.Fatalf("subscription %+v %v", sub, err)
	}
	firstEnd := *sub.CurrentPeriodEnd

	// renewals on demand
	clk.Advance(31 * 24 * time.Hour)
	if r, err := s.Renew(ctx, sub.ID, RenewFailed); err != nil || r.Status != SubscriptionPastDue {
		t.Fatalf("failed renewal %+v %v", r, err)
	}
	if ev := h.got[len(h.got)-2]; ev.Type != EventInvoicePaymentFailed || ev.SubscriptionID != sub.ID {
		t.Fatalf("invoice failed event %+v", ev)
	}
	r, err := s.Renew(ctx, sub.ID, RenewPaid)
	if err != nil || r.Status != SubscriptionActive || !r.CurrentPeriodStart.Equal(firstEnd) || !r.CurrentPeriodEnd.Equal(firstEnd.AddDate(0, 1, 0)) {
		t.Fatalf("paid renewal %+v %v", r, err)
	}
	if paid := h.got[len(h.got)-2]; paid.Type != EventInvoicePaid || paid.PeriodEnd == nil || !paid.PeriodEnd.Equal(*r.CurrentPeriodEnd) || paid.Amount.Minor != 4900 {
		t.Fatalf("invoice paid event %+v", paid)
	}
	if _, err := s.Renew(ctx, sub.ID, "maybe"); err == nil {
		t.Fatal("unknown renewal outcome")
	}

	// portal (BUG-0492): a single-segment TEST page token the checkout app routes (/pay/sim/<token>, the character set
	// of apps/checkout/src/lib/route.ts), carrying the signed return URL; nothing to finish on it
	p, err := s.CustomerPortal(ctx, PortalRequest{CustomerID: cust.ID, ReturnURL: "https://console.test/billing?tab=plan"})
	if err != nil {
		t.Fatal(err)
	}
	pu, err := url.Parse(p.URL)
	ptok, ok := strings.CutPrefix(pu.Path, SimPagePath)
	if err != nil || !ok || pu.Host != "pay.owletly.test" || pu.RawQuery != "" || !checkoutSimRoute.MatchString(ptok) || len(ptok) > 2048 {
		t.Fatalf("portal URL %s", p.URL)
	}
	before := len(s.Deliveries())
	for _, view := range []func() (SimSession, error){
		func() (SimSession, error) { return s.Session(ptok) },
		func() (SimSession, error) { return s.Complete(ctx, ptok, OutcomeApprove) },
	} {
		v, err := view()
		if err != nil || v.Kind != SimKindPortal || v.ID != cust.ID || v.Owner != OwnerBilling || v.TenantID != tenantA ||
			v.ReturnURL != "https://console.test/billing?tab=plan" || v.RedirectURL != v.ReturnURL || !v.Test {
			t.Fatalf("portal page %+v %v", v, err)
		}
	}
	if len(s.Deliveries()) != before {
		t.Fatal("the portal page delivered webhooks")
	}
	if _, err := s.Retrieve(ctx, ptok); !apperr.IsNotFound(err) {
		t.Fatalf("a portal token adopted as a payment: %v", err)
	}
	forged := []byte(ptok)
	if i := strings.LastIndex(ptok, ".") + 1; forged[i] == 'A' {
		forged[i] = 'B'
	} else {
		forged[i] = 'A'
	}
	if _, err := s.Session(string(forged)); !apperr.IsNotFound(err) {
		t.Fatalf("forged portal token: %v", err)
	}
	// BUG-0999: the link expires after simPortalTTL (it answered open forever): the page says expired and still leads
	// back, before and after a click, and delivers nothing
	clk.Advance(simPortalTTL - time.Second)
	if v, err := s.Session(ptok); err != nil || v.Status != "open" {
		t.Fatalf("portal page a second before its expiry %+v %v", v, err)
	}
	clk.Advance(time.Second)
	for _, view := range []func() (SimSession, error){
		func() (SimSession, error) { return s.Session(ptok) },
		func() (SimSession, error) { return s.Complete(ctx, ptok, OutcomeApprove) },
	} {
		v, err := view()
		if err != nil || v.Kind != SimKindPortal || v.Status != StatusExpired || v.ReturnURL != "https://console.test/billing?tab=plan" ||
			v.RedirectURL != v.ReturnURL || !v.ExpiresAt.Equal(clk.Now()) {
			t.Fatalf("expired portal page %+v %v", v, err)
		}
	}
	if len(s.Deliveries()) != before {
		t.Fatal("the expired portal page delivered webhooks")
	}
	if _, err := s.CustomerPortal(ctx, PortalRequest{CustomerID: cust.ID, ReturnURL: "https://console.test/" + strings.Repeat("a", 2000)}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("a return URL too long for the TEST page route: %v", err)
	}
	ck := key(t, PurposeSubscription, "tenant-a", 1, "cancel")
	if c, err := s.CancelSubscription(ctx, CancelSubscriptionRequest{ID: sub.ID, AtPeriodEnd: true, IdempotencyKey: ck}); err != nil || !c.CancelAtPeriodEnd || c.Status != SubscriptionActive {
		t.Fatalf("cancel at period end %+v %v", c, err)
	}
	if e, _ := s.Renew(ctx, sub.ID, RenewPaid); e.Status != SubscriptionCanceled || h.last().Type != EventSubscriptionDeleted {
		t.Fatalf("renewal after cancel_at_period_end: %+v", e)
	}
	if _, err := s.Renew(ctx, sub.ID, RenewPaid); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("renew canceled: %v", err)
	}
	if len(s.Subscriptions()) != 1 || len(s.Customers()) != 1 {
		t.Fatal("inspection")
	}

	// a trial: no charge until the first renewal
	chk2 := chk
	chk2.IdempotencyKey, chk2.TrialDays = key(t, PurposeSubscription, "tenant-a", 3, ""), 14
	a2, _ := s.CreateSubscriptionCheckout(ctx, chk2)
	_, _ = s.Complete(ctx, tokenOf(t, a2), OutcomeApprove)
	g2, _ := s.Retrieve(ctx, a2.ID)
	sub2, _ := s.RetrieveSubscription(ctx, g2.SubscriptionID)
	if sub2.Status != SubscriptionTrialing || sub2.TrialEnd == nil || g2.AmountCaptured.Minor != 0 || h.last().Type != EventSubscriptionCreated {
		t.Fatalf("trial %+v %+v", sub2, g2)
	}
	if c, _ := s.CancelSubscription(ctx, CancelSubscriptionRequest{ID: sub2.ID, IdempotencyKey: key(t, PurposeSubscription, "tenant-a", 3, "cancel")}); c.Status != SubscriptionCanceled {
		t.Fatalf("immediate cancel %+v", c)
	}
}

// BUG-0440: a cancellation scheduled at the period end is undone in place (no portal); like Stripe, a key already used
// replays and applies nothing again, so every cancel and resume needs a key of its own.
func TestSimulatorResumeSubscription(t *testing.T) {
	ctx := context.Background()
	s, h, _ := newSim(t, NameStripe)
	if _, ok := AsSubscriptionResumer(s); !ok {
		t.Fatal("the Stripe simulator resumes subscriptions")
	}
	if _, ok := AsSubscriptionResumer(NewSimulator(ikit.Config{Name: NameBkash, WebhookSecret: testSecret}, SimOptions{})); ok {
		t.Fatal("a provider without subscriptions has no resume")
	}
	cust, _ := s.CreateCustomer(ctx, CustomerRequest{IdempotencyKey: key(t, PurposeCustomer, "tenant-a", 1, ""), TenantID: tenantA,
		Reference: "tenant-a", Name: "Dhaka Threads", Email: "owner@shop.test"})
	a, err := s.CreateSubscriptionCheckout(ctx, SubscriptionCheckoutRequest{IdempotencyKey: key(t, PurposeSubscription, "tenant-a", 1, ""),
		TenantID: tenantA, Owner: OwnerBilling, Reference: "sub-1", CustomerID: cust.ID,
		Price:      Price{Code: "growth", Name: "Owletly Growth", Amount: money.New(4900, "AUD"), Interval: IntervalMonth},
		SuccessURL: "https://console.test/billing?ok=1", CancelURL: "https://console.test/billing"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = s.Complete(ctx, tokenOf(t, a), OutcomeApprove)
	got, _ := s.Retrieve(ctx, a.ID)
	id := got.SubscriptionID
	cancel := func(n int) Subscription {
		t.Helper()
		c, err := s.CancelSubscription(ctx, CancelSubscriptionRequest{ID: id, AtPeriodEnd: true, IdempotencyKey: key(t, PurposeSubscription, id, n, "cancel")})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	resume := func(n int) (Subscription, error) {
		return s.ResumeSubscription(ctx, ResumeSubscriptionRequest{ID: id, IdempotencyKey: key(t, PurposeSubscription, id, n, "resume")})
	}
	if c := cancel(1); !c.CancelAtPeriodEnd {
		t.Fatalf("cancel %+v", c)
	}
	events := len(h.got)
	r, err := resume(2)
	if err != nil || r.CancelAtPeriodEnd || r.Status != SubscriptionActive || len(h.got) != events+1 || h.last().Type != EventSubscriptionUpdated ||
		h.last().Subscription == nil || h.last().Subscription.CancelAtPeriodEnd {
		t.Fatalf("resume %+v %v, events %v", r, err, h.types()[events:])
	}
	// nothing scheduled: nothing changes, nothing is delivered
	if r, err := resume(3); err != nil || r.CancelAtPeriodEnd || len(h.got) != events+1 {
		t.Fatalf("resume of a running subscription %+v %v", r, err)
	}
	// the first cancellation's key replays without applying; a new key cancels again, and the resume key replays too
	if c := cancel(1); c.CancelAtPeriodEnd {
		t.Fatalf("a reused cancel key applied again %+v", c)
	}
	if c := cancel(4); !c.CancelAtPeriodEnd {
		t.Fatalf("second cancel %+v", c)
	}
	if r, _ := resume(2); !r.CancelAtPeriodEnd {
		t.Fatalf("a reused resume key applied again %+v", r)
	}
	if r, _ := resume(5); r.CancelAtPeriodEnd {
		t.Fatalf("second resume %+v", r)
	}
	// resumed: the next renewal renews instead of ending the subscription
	if rn, err := s.Renew(ctx, id, RenewPaid); err != nil || rn.Status != SubscriptionActive {
		t.Fatalf("renewal after resume %+v %v", rn, err)
	}
	// refusals: an injected failure changes nothing; a canceled or unknown subscription cannot be resumed; key and id required
	cancel(6)
	s.FailWith("subscription_resume", ErrRejected)
	if _, err := resume(7); !errors.Is(err, ErrRejected) {
		t.Fatalf("injected failure: %v", err)
	}
	s.FailWith("subscription_resume", nil)
	if sub, _ := s.RetrieveSubscription(ctx, id); !sub.CancelAtPeriodEnd {
		t.Fatal("a refused resume changed the subscription")
	}
	if _, err := s.CancelSubscription(ctx, CancelSubscriptionRequest{ID: id, IdempotencyKey: key(t, PurposeSubscription, id, 8, "cancel")}); err != nil {
		t.Fatal(err)
	}
	if _, err := resume(9); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("resume of a canceled subscription: %v", err)
	}
	if _, err := s.ResumeSubscription(ctx, ResumeSubscriptionRequest{ID: "simsub_missing", IdempotencyKey: key(t, PurposeSubscription, id, 10, "resume")}); !apperr.IsNotFound(err) {
		t.Fatalf("unknown subscription: %v", err)
	}
	if _, err := s.ResumeSubscription(ctx, ResumeSubscriptionRequest{ID: id}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("missing key: %v", err)
	}
}

func TestSimulatorConnectedAccounts(t *testing.T) {
	ctx := context.Background()
	s, h, clk := newSim(t, NameStripe)
	acc, ok := AsAccounts(s)
	if !ok {
		t.Fatal("stripe sim offers connected accounts")
	}
	a, err := acc.CreateAccount(ctx, AccountRequest{IdempotencyKey: key(t, PurposeAccount, "tenant-a", 1, ""), TenantID: tenantA, Country: "au", Email: "m@shop.test"})
	if err != nil || a.ChargesEnabled || a.Country != "AU" || len(a.CurrentlyDue) == 0 {
		t.Fatalf("account %+v %v", a, err)
	}
	// BUG-0999: a link past its expiry (it worked forever) finishes nothing: its page says expired and leads to the
	// refresh URL for a new link, like Stripe's
	old, err := acc.AccountLink(ctx, AccountLinkRequest{AccountID: a.ID, RefreshURL: "https://console.test/refresh", ReturnURL: "https://console.test/done"})
	if err != nil {
		t.Fatal(err)
	}
	oldTok := old.URL[strings.Index(old.URL, SimPagePath)+len(SimPagePath):]
	clk.Advance(old.ExpiresAt.Sub(clk.Now()))
	for _, view := range []func() (SimSession, error){
		func() (SimSession, error) { return s.Session(oldTok) },
		func() (SimSession, error) { return s.Complete(ctx, oldTok, OutcomeApprove) },
	} {
		if v, err := view(); err != nil || v.Kind != SimKindOnboarding || v.Status != StatusExpired || v.RedirectURL != "https://console.test/refresh" ||
			v.ReturnURL != v.RedirectURL {
			t.Fatalf("expired onboarding link %+v %v", v, err)
		}
	}
	if got, _ := acc.RetrieveAccount(ctx, a.ID); got.ChargesEnabled || len(h.types()) != 0 {
		t.Fatalf("an expired link onboarded the account %+v (events %v)", got, h.types())
	}
	if _, err := acc.AccountLink(ctx, AccountLinkRequest{AccountID: a.ID, RefreshURL: "https://console.test/" + strings.Repeat("r", 2000),
		ReturnURL: "https://console.test/done"}); apperr.From(err).Kind != apperr.KindInvalid {
		t.Fatalf("a refresh URL too long for the TEST page route: %v", err)
	}
	link, err := acc.AccountLink(ctx, AccountLinkRequest{AccountID: a.ID, RefreshURL: "https://console.test/refresh", ReturnURL: "https://console.test/done"})
	if err != nil || !strings.Contains(link.URL, SimPagePath) {
		t.Fatalf("link %+v %v", link, err)
	}
	tok := link.URL[strings.Index(link.URL, SimPagePath)+len(SimPagePath):]
	if v, err := s.Session(tok); err != nil || v.Kind != SimKindOnboarding || v.Status != "pending" {
		t.Fatalf("onboarding session %+v %v", v, err)
	}
	if v, err := s.Complete(ctx, tok, OutcomeApprove); err != nil || v.Status != "enabled" {
		t.Fatalf("onboard %+v %v", v, err)
	}
	if got, _ := acc.RetrieveAccount(ctx, a.ID); !got.Ready() || !got.DetailsSubmitted {
		t.Fatalf("after onboarding %+v", got)
	}
	if v, err := s.Session(oldTok); err != nil || v.Status != "enabled" || v.RedirectURL != "" { // finished is finished, whichever link
		t.Fatalf("the expired link of an onboarded account %+v %v", v, err)
	}
	ev := h.last()
	if ev.Type != EventAccountUpdated || ev.Account != a.ID || ev.AccountState == nil || !ev.AccountState.ChargesEnabled || ev.TenantID != tenantA {
		t.Fatalf("account event %+v", ev)
	}
	if again, _ := acc.CreateAccount(ctx, AccountRequest{IdempotencyKey: key(t, PurposeAccount, "tenant-a", 1, ""), TenantID: tenantA, Country: "AU"}); again.ID != a.ID {
		t.Fatal("account creation is idempotent")
	}
}

// BUG-0493: a connected account lost at a restart (memory only) is restored from the platform's record of it: it is
// retrievable and onboardable again (account.updated for its workspace), a restore delivers nothing, and a second
// restore from a stale record never overwrites what the simulator knows.
func TestSimulatorRestoreAccount(t *testing.T) {
	ctx := context.Background()
	s, h, clk := newSim(t, NameStripe)
	if _, err := s.RetrieveAccount(ctx, "simacct_lost"); !apperr.IsNotFound(err) {
		t.Fatalf("unknown account: %v", err)
	}
	a, err := s.RestoreAccount(tenantA, tenantA.String(), Account{ID: "simacct_lost", Country: "au", CurrentlyDue: []string{"external_account"}})
	if err != nil || a.ID != "simacct_lost" || a.Country != "AU" || a.ChargesEnabled || a.Type != "standard" || !a.MerchantOwned() {
		t.Fatalf("restored %+v %v", a, err)
	}
	if n := len(h.types()); n != 0 {
		t.Fatalf("a restore delivered %d events", n)
	}
	if got, err := s.RetrieveAccount(ctx, a.ID); err != nil || got.ID != a.ID || len(got.CurrentlyDue) != 1 {
		t.Fatalf("retrieve restored %+v %v", got, err)
	}
	link, err := s.AccountLink(ctx, AccountLinkRequest{AccountID: a.ID, RefreshURL: "https://console.test/refresh", ReturnURL: "https://console.test/done"})
	if err != nil || !strings.Contains(link.URL, SimPagePath) {
		t.Fatalf("link %+v %v", link, err)
	}
	tok := link.URL[strings.Index(link.URL, SimPagePath)+len(SimPagePath):]
	if v, err := s.Complete(ctx, tok, OutcomeApprove); err != nil || v.Status != "enabled" || v.TenantID != tenantA {
		t.Fatalf("onboard restored %+v %v", v, err)
	}
	if ev := h.last(); ev.Type != EventAccountUpdated || ev.Account != a.ID || ev.TenantID != tenantA || ev.Reference != tenantA.String() ||
		ev.AccountState == nil || !ev.AccountState.Ready() {
		t.Fatalf("account event %+v", ev)
	}
	again, err := s.RestoreAccount(tenantA, tenantA.String(), Account{ID: a.ID, Country: "AU", CurrentlyDue: []string{"external_account"}})
	if err != nil || !again.Ready() || len(again.CurrentlyDue) != 0 || len(s.Accounts()) != 1 {
		t.Fatalf("second restore %+v %v (accounts %d)", again, err, len(s.Accounts()))
	}
	// a refused account (not the merchant's own: D-587) comes back refused
	if r, err := s.RestoreAccount(tenantA, tenantA.String(), Account{ID: "simacct_refused", Type: "express"}); err != nil || r.MerchantOwned() {
		t.Fatalf("refused account restored as %+v %v", r, err)
	}
	if _, err := s.RestoreAccount(tenantA, "", Account{ID: " "}); err == nil {
		t.Fatal("an account without an id was restored")
	}
	bk, _, _ := newSim(t, NameBkash)
	if _, err := bk.RestoreAccount(tenantA, "", Account{ID: "simacct_x"}); err == nil {
		t.Fatal("the bKash simulator (no Connect) restored an account")
	}
	// with a state directory a restored account is written (the next process knows it); restoring a known account
	// again only reads
	dir := t.TempDir()
	p1 := NewSimulator(ikit.Config{Name: NameStripe, Clock: clk, WebhookSecret: testSecret}, SimOptions{StateDir: dir})
	defer p1.Close()
	for range 2 {
		if _, err := p1.RestoreAccount(tenantA, tenantA.String(), Account{ID: "simacct_kept", Country: "AU", ChargesEnabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	p2 := NewSimulator(ikit.Config{Name: NameStripe, Clock: clk, WebhookSecret: testSecret}, SimOptions{StateDir: dir})
	defer p2.Close()
	if got, err := p2.RetrieveAccount(ctx, "simacct_kept"); err != nil || !got.Ready() {
		t.Fatalf("restored account after a restart %+v %v", got, err)
	}
}
