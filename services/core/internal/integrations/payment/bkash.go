package payment

import (
	"context"
	"strings"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/wallet"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// bKash tokenized checkout as a payment adapter (ADR-0021 §4: re-homed, not rewritten). It wraps the wallet
// kind's bKash client (token grant + cache, create, execute, query, refund), so no HTTP code is duplicated and
// shield's advance-fee path is untouched.
//
// Credentials: app_key, app_secret, username, password; mode test (default; sandbox endpoint) or live
// (production endpoint; refused unless live_enabled=true, ADR-0021 gate); base_url overrides the endpoint.
//
// Flow: CreatePayment → redirect the payer to bkashURL → bKash redirects the payer to ReturnURL with
// ?paymentID=&status=success|failure|cancel (unsigned) → the owner's callback handler calls ParseWebhook (a
// hint) → Capture (= execute) on success, Retrieve (= query) otherwise → act on the pulled state only (D-057).
// There is no separate cancel URL (CancelURL is unused) and no authorise-then-capture: execute must follow the
// payer's approval promptly.
//
// TODO(recurring, ADR-0021 §6 / counsel item 3, BUG-0500): tokenized checkout with agreement ("create agreement",
// mode 0000, then payments with the agreementID, mode 0001) is NOT auto-debit: every such payment still redirects
// the payer to bkashURL for their PIN (kb/legal/bangladesh-payments-and-bkash.md §3.2, "Tokenized Checkout with
// agreement"), so it saves the wallet number and OTP, not the customer's action each cycle. Automatic renewal
// needs bKash's separate Subscription Payment (fixed amount and cycle, bKash debits and retries; legal §3.3) or
// Direct Charge product, enabled by bKash on the team's merchant account. The collection modes are
// pay_link_per_cycle | agreement_pin_each_cycle | auto_debit_fixed; only pay_link_per_cycle is built (billing's
// bkash setting collection_mode): Recurring stays false and billing sends one pay link (CreatePayment, purpose
// invoice) per cycle (owletly_managed). Pinned by TestCapabilities (provider_test.go).
type bkashProvider struct {
	w    wallet.Provider
	mode string
	clk  clock.Clock
}

// bKash endpoints (v1.2.0-beta tokenized checkout).
const (
	BkashSandboxURL    = "https://tokenized.sandbox.bka.sh/v1.2.0-beta"
	BkashProductionURL = "https://tokenized.pay.bka.sh/v1.2.0-beta"
)

func bkashCapabilities() Capabilities {
	return Capabilities{AuthCapture: false, ConfirmRequired: true, Void: false, Recurring: false, ThreeDS: false,
		RefundPartial: true, Settlements: false, SignedWebhooks: false, Connect: false, HostedCheckout: true,
		Methods: []string{"bkash"}, Currencies: []string{"BDT"}}
}

func init() { Register(NameBkash, newBkash) }

func newBkash(cfg ikit.Config) (Provider, error) {
	c := ParseCredentials(cfg.Credentials)
	mode := ModeTest
	switch c.Mode {
	case "", ModeTest, "sandbox":
	case ModeLive:
		mode = ModeLive
	default:
		return nil, ikit.NotConfigured("payment.bkash", "mode must be test or live")
	}
	if mode == ModeLive && !c.LiveEnabled {
		return nil, ErrLiveGated
	}
	base := orStr(c.BaseURL, strings.TrimRight(cfg.BaseURL, "/"))
	if base == "" {
		base = BkashSandboxURL
		if mode == ModeLive {
			base = BkashProductionURL
		}
	}
	if mode == ModeTest && base == BkashProductionURL {
		return nil, ikit.NotConfigured("payment.bkash", "the production endpoint needs mode live")
	}
	f, ok := wallet.Lookup(NameBkash)
	if !ok {
		return nil, ikit.NotConfigured("payment.bkash", "wallet bkash client is not registered")
	}
	wcfg := cfg
	wcfg.Name = NameBkash
	wcfg.Credentials = map[string]string{"app_key": c.AppKey, "app_secret": c.AppSecret, "username": c.Username,
		"password": c.Password, "base_url": base}
	w, err := f(wcfg)
	if err != nil {
		return nil, err
	}
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	return &bkashProvider{w: w, mode: mode, clk: clk}, nil
}

// bkashErr maps the wallet client's rejections onto the payment kind's typed errors (outages, credential and
// not-found errors pass through unchanged).
func bkashErr(err error) error {
	if e, ok := apperr.As(err); ok && (e.Code == "wallet_rejected" || e.Code == "payment_not_refundable") {
		if e.Code == "payment_not_refundable" {
			return ErrInvalidState.WithMessage("%s", e.Message).Wrap(err)
		}
		return ErrRejected.WithMessage("%s", e.Message).Wrap(err)
	}
	return err
}

func (b *bkashProvider) Name() string               { return NameBkash }
func (b *bkashProvider) Mode() string               { return b.mode }
func (b *bkashProvider) Capabilities() Capabilities { return bkashCapabilities() }

// fromWallet maps a wallet payment onto an attempt.
func (b *bkashProvider) fromWallet(p wallet.Payment) Attempt {
	cur := strings.ToUpper(orStr(p.Currency, "BDT"))
	a := Attempt{Provider: NameBkash, Mode: b.mode, ID: p.ID, PaymentID: p.ID, ChargeID: p.TrxID, Reference: p.MerchantRef,
		Amount: money.New(p.AmountMinor, cur), AmountCaptured: money.Zero(cur), AmountRefunded: money.Zero(cur),
		NextAction: NextAction{Type: NextActionNone}, CreatedAt: p.CreatedAt, CapturedAt: p.CompletedAt}
	if p.PayerPhone != "" {
		last := p.PayerPhone
		if len(last) > 4 {
			last = last[len(last)-4:]
		}
		a.PaymentMethod = &PaymentMethod{Type: "bkash", Last4: last}
	}
	switch p.Status {
	case wallet.StatusInitiated:
		a.Status = StatusRequiresAction
		if p.RedirectURL != "" {
			a.NextAction = NextAction{Type: NextActionRedirect, URL: p.RedirectURL}
		}
	case wallet.StatusCompleted:
		a.Status, a.AmountCaptured = StatusCaptured, a.Amount
	case wallet.StatusRefunded:
		a.Status, a.AmountCaptured, a.AmountRefunded = StatusRefunded, a.Amount, a.Amount
	case wallet.StatusExpired:
		a.Status = StatusExpired
	case wallet.StatusCancelled:
		a.Status, a.FailureCode = StatusFailed, "customer_cancelled"
	default:
		a.Status, a.FailureCode = StatusFailed, orStr(p.FailureCode, "failed")
	}
	return a
}

// CreatePayment implements Provider.
func (b *bkashProvider) CreatePayment(ctx context.Context, req PaymentRequest) (Attempt, error) {
	if err := validatePayment(req, bkashCapabilities()); err != nil {
		return Attempt{}, err
	}
	p, err := b.w.CreatePayment(ctx, wallet.PaymentRequest{IdempotencyKey: req.IdempotencyKey, MerchantRef: req.Reference,
		AmountMinor: req.Amount.Minor, Currency: "BDT", PayerPhone: req.Payer.Phone, CallbackURL: req.ReturnURL, Intent: "sale"})
	if err != nil {
		return Attempt{}, bkashErr(err)
	}
	a := b.fromWallet(p)
	a.Reference = req.Reference
	a.Metadata = simMeta(req.TenantID, req.Owner, req.Purpose, req.Reference, req.Metadata)
	if a.NextAction.Type != NextActionRedirect || a.NextAction.URL == "" {
		return Attempt{}, ErrRejected.WithMessage("bkash returned no payment URL")
	}
	return a, nil
}

// Retrieve implements Provider (bKash query).
func (b *bkashProvider) Retrieve(ctx context.Context, id string) (Attempt, error) {
	p, err := b.w.Verify(ctx, id)
	if err != nil {
		return Attempt{}, bkashErr(err)
	}
	a := b.fromWallet(p)
	a.NextAction = NextAction{Type: NextActionNone} // the query response carries no URL; the original one stays valid
	return a, nil
}

// Capture implements Provider: bKash execute after the payer approved (idempotent: an executed payment is
// returned from the query). Partial capture does not exist on bKash.
func (b *bkashProvider) Capture(ctx context.Context, req CaptureRequest) (Attempt, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Attempt{}, err
	}
	if req.Amount != nil {
		return Attempt{}, notSupported(NameBkash, "partial capture")
	}
	p, err := b.w.ExecutePayment(ctx, req.ID)
	if err != nil {
		return Attempt{}, bkashErr(err)
	}
	a := b.fromWallet(p)
	a.NextAction = NextAction{Type: NextActionNone}
	return a, nil
}

// Void implements Provider: bKash sessions cannot be cancelled by the merchant (they expire).
func (b *bkashProvider) Void(context.Context, VoidRequest) (Attempt, error) {
	return Attempt{}, notSupported(NameBkash, "void")
}

// Refund implements Provider (full or partial, BDT).
func (b *bkashProvider) Refund(ctx context.Context, req RefundRequest) (Refund, error) {
	k, err := ParseIdempotencyKey(req.IdempotencyKey)
	if err != nil {
		return Refund{}, err
	}
	if !strings.EqualFold(req.Amount.Currency, "BDT") || req.Amount.Minor <= 0 {
		return Refund{}, apperr.Invalid("invalid refund", apperr.Field("amount", "invalid", "a positive BDT amount is required"))
	}
	// sku labels the refund in bKash's merchant reports: the purpose of the payment (order_prepayment, invoice…)
	r, err := b.w.Refund(ctx, wallet.RefundRequest{PaymentID: req.PaymentID, AmountMinor: req.Amount.Minor,
		Reason: orStr(req.Reason, "refund"), IdempotencyKey: req.IdempotencyKey, SKU: k.Purpose})
	if err != nil {
		return Refund{}, bkashErr(err)
	}
	out := Refund{ID: r.ID, PaymentID: req.PaymentID, Amount: money.New(r.AmountMinor, "BDT"), Status: RefundSucceeded,
		Reason: req.Reason, CreatedAt: r.At}
	if r.Status != wallet.StatusCompleted {
		out.Status, out.FailureCode = RefundFailed, "refund_failed"
	}
	return out, nil
}

// ParseWebhook implements Provider. bKash callbacks are NOT signed, so nothing here is trusted: the result is
// a hint (Verified false) telling the owner to Capture (status=success) or Retrieve (anything else), D-057.
// Accepts the redirect callback (?paymentID=&status=) and JSON notifications ({"paymentID": …}).
func (b *bkashProvider) ParseWebhook(in WebhookInput) (Event, error) {
	if len(in.Body) == 0 {
		return callbackHint(NameBkash, b.mode, in.Query, b.clk.Now())
	}
	w, err := b.w.ParseWebhook(in.Body, in.Header)
	if err != nil {
		return Event{}, err
	}
	ev := Event{Type: EventPaymentFailed, ProviderType: "notification." + w.Status, Provider: NameBkash, Mode: b.mode,
		NextStep: NextStepRetrieve, CreatedAt: b.clk.Now(), Reference: w.MerchantRef, AttemptID: w.PaymentID,
		PaymentID: w.PaymentID, ChargeID: w.TrxID, Status: b.fromWallet(wallet.Payment{Status: w.Status}).Status}
	switch w.Status {
	case wallet.StatusCompleted:
		ev.Type = EventPaymentSucceeded
	case wallet.StatusInitiated:
		ev.Type, ev.NextStep = EventPaymentAuthorised, NextStepCapture
	case wallet.StatusExpired:
		ev.Type = EventPaymentExpired
	case wallet.StatusRefunded:
		ev.Type = EventPaymentRefunded
	}
	return ev, nil
}

// ListSettlements implements Provider: tokenized checkout has no settlement API (merchant portal reports).
func (b *bkashProvider) ListSettlements(context.Context, SettlementQuery) ([]Settlement, error) {
	return nil, notSupported(NameBkash, "settlement reports")
}

// CreateCustomer implements Provider (not supported: see the recurring TODO).
func (b *bkashProvider) CreateCustomer(context.Context, CustomerRequest) (Customer, error) {
	return Customer{}, notSupported(NameBkash, "customers")
}

// CreateSubscriptionCheckout implements Provider (not supported: billing sends a pay link per cycle).
func (b *bkashProvider) CreateSubscriptionCheckout(context.Context, SubscriptionCheckoutRequest) (Attempt, error) {
	return Attempt{}, notSupported(NameBkash, "subscriptions")
}

// RetrieveSubscription implements Provider (not supported).
func (b *bkashProvider) RetrieveSubscription(context.Context, string) (Subscription, error) {
	return Subscription{}, notSupported(NameBkash, "subscriptions")
}

// CancelSubscription implements Provider (not supported).
func (b *bkashProvider) CancelSubscription(context.Context, CancelSubscriptionRequest) (Subscription, error) {
	return Subscription{}, notSupported(NameBkash, "subscriptions")
}

// CustomerPortal implements Provider (not supported).
func (b *bkashProvider) CustomerPortal(context.Context, PortalRequest) (PortalSession, error) {
	return PortalSession{}, notSupported(NameBkash, "customer portal")
}
