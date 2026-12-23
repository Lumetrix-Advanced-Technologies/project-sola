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

// Nagad check-out (API v-0.2.0) as a payment adapter (ADR-0021 step 4, added 2026-12-02). Like bkash.go it wraps
// the wallet kind's client (RSA-encrypted initialize + complete, verify), so no HTTP or crypto code is duplicated.
//
// Nagad collects Owletly's OWN subscriptions only (D-1120, founders 2026-12-07: "Nagad only for our subscriptions"):
// billing's Flow A on the Lumetrix Nagad merchant account (OWLETLY_NAGAD_*, D-1675 / D-1676), the payer choosing bKash
// or Nagad at pay time. It is NOT a shopper rail: the Bangladesh country pack no longer offers "nagad" at checkout or
// on shield's advance page (it was a first-class Flow B provider from 2026-12-02 to 2026-12-07; payments keeps the
// merchants' stored Nagad credentials only so payments and manual refunds started then can finish). Like every live
// adapter it was built from Nagad's public documentation; no run against Nagad's sandbox is recorded yet
// (kb/logbook/sandbox-runs.md; beta plan A9 "Nagad Flow A"). Nagad's merchant terms, fees and regulatory status are
// NOT researched yet (kb/legal/bangladesh-payments-and-bkash.md §10; founders' question).
//
// Credentials: merchant_id, merchant_number, merchant_private_key (PKCS#8, PEM or base64; secret), pg_public_key
// (X.509, PEM or base64); mode test (default; Nagad sandbox) or live (refused unless live_enabled=true, ADR-0021
// gate); base_url overrides the endpoint (operator-only in the owning module's settings).
//
// Flow: CreatePayment → redirect the payer to Nagad's callBackUrl → Nagad sends the payer to ReturnURL with
// ?payment_ref_id=&status=Success|Aborted (unsigned) → the owner pulls Retrieve (= verify) and acts on the pulled
// state only (D-057). Nagad has no execute step (no ConfirmRequired) and no void.
//
// Refunds: the check-out API v-0.2.0 this client implements has no refund call, so Capabilities.ManualRefunds is
// set: the merchant refunds from the Nagad merchant panel and records it in Owletly (payments' manual refund record);
// Refund answers ErrNotSupported. An unofficial open-source client calls POST {base}/purchase/cancel?paymentRefId=
// &orderId= with an encrypted cancelAmount (github.com/codeboxrcodehub/nagad, src/Payment/Refund.php, accessed
// 2026-12-02) — not in the documentation this adapter was built from; implementing it needs Nagad's official refund
// documentation and sandbox (founders' question), after which ManualRefunds is switched off here.
type nagadProvider struct {
	w    wallet.Provider
	mode string
	clk  clock.Clock
}

// NameNagad is the Nagad adapter (a first-class Bangladesh provider since 2026-12-02, see above).
const NameNagad = "nagad"

// Nagad credential keys (in addition to CredMode, CredBaseURL, CredLiveEnabled).
const (
	CredMerchantID         = "merchant_id"
	CredMerchantNumber     = "merchant_number"
	CredMerchantPrivateKey = "merchant_private_key" // secret
	CredPGPublicKey        = "pg_public_key"
)

// Nagad endpoints (check-out API v-0.2.0).
const (
	NagadSandboxURL    = "http://sandbox.mynagad.com:10080/remote-payment-gateway-1.0"
	NagadProductionURL = "https://api.mynagad.com"
)

func nagadCapabilities() Capabilities {
	return Capabilities{AuthCapture: false, ConfirmRequired: false, Void: false, Recurring: false, ThreeDS: false,
		RefundPartial: false, ManualRefunds: true, Settlements: false, SignedWebhooks: false, Connect: false, HostedCheckout: true,
		Methods: []string{"nagad"}, Currencies: []string{"BDT"}}
}

func init() { Register(NameNagad, newNagad) }

func newNagad(cfg ikit.Config) (Provider, error) {
	get := func(k string) string { return strings.TrimSpace(cfg.Credentials[k]) }
	c := ParseCredentials(cfg.Credentials)
	mode := ModeTest
	switch c.Mode {
	case "", ModeTest, "sandbox":
	case ModeLive:
		mode = ModeLive
	default:
		return nil, ikit.NotConfigured("payment.nagad", "mode must be test or live")
	}
	if mode == ModeLive && !c.LiveEnabled {
		return nil, ErrLiveGated
	}
	base := orStr(c.BaseURL, strings.TrimRight(cfg.BaseURL, "/"))
	if base == "" {
		base = NagadSandboxURL
		if mode == ModeLive {
			base = NagadProductionURL
		}
	}
	if mode == ModeTest && base == NagadProductionURL {
		return nil, ikit.NotConfigured("payment.nagad", "the production endpoint needs mode live")
	}
	f, ok := wallet.Lookup(NameNagad)
	if !ok {
		return nil, ikit.NotConfigured("payment.nagad", "wallet nagad client is not registered")
	}
	wcfg := cfg
	wcfg.Name = NameNagad
	wcfg.Credentials = map[string]string{CredMerchantID: get(CredMerchantID), CredMerchantNumber: get(CredMerchantNumber),
		CredMerchantPrivateKey: get(CredMerchantPrivateKey), CredPGPublicKey: get(CredPGPublicKey), "base_url": base}
	w, err := f(wcfg)
	if err != nil {
		return nil, err
	}
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	return &nagadProvider{w: w, mode: mode, clk: clk}, nil
}

func (n *nagadProvider) Name() string               { return NameNagad }
func (n *nagadProvider) Mode() string               { return n.mode }
func (n *nagadProvider) Capabilities() Capabilities { return nagadCapabilities() }

// nagadErr maps the wallet client's rejections onto the payment kind's typed errors.
func nagadErr(err error) error {
	if e, ok := apperr.As(err); ok && (e.Code == "wallet_rejected" || e.Code == "refund_unsupported") {
		if e.Code == "refund_unsupported" {
			return ErrNotSupported.WithMessage("%s", e.Message).Wrap(err)
		}
		return ErrRejected.WithMessage("%s", e.Message).Wrap(err)
	}
	return err
}

// fromWallet maps a Nagad wallet payment onto an attempt (a Nagad payment is captured when Nagad reports Success:
// there is no separate execute).
func (n *nagadProvider) fromWallet(p wallet.Payment) Attempt {
	cur := strings.ToUpper(orStr(p.Currency, "BDT"))
	a := Attempt{Provider: NameNagad, Mode: n.mode, ID: p.ID, PaymentID: p.ID, ChargeID: p.TrxID, Reference: p.MerchantRef,
		Amount: money.New(p.AmountMinor, cur), AmountCaptured: money.Zero(cur), AmountRefunded: money.Zero(cur),
		NextAction: NextAction{Type: NextActionNone}, CreatedAt: p.CreatedAt, CapturedAt: p.CompletedAt}
	if p.PayerPhone != "" {
		last := p.PayerPhone
		if len(last) > 4 {
			last = last[len(last)-4:]
		}
		a.PaymentMethod = &PaymentMethod{Type: "nagad", Last4: last}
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
func (n *nagadProvider) CreatePayment(ctx context.Context, req PaymentRequest) (Attempt, error) {
	if err := validatePayment(req, nagadCapabilities()); err != nil {
		return Attempt{}, err
	}
	p, err := n.w.CreatePayment(ctx, wallet.PaymentRequest{IdempotencyKey: req.IdempotencyKey, MerchantRef: req.Reference,
		AmountMinor: req.Amount.Minor, Currency: "BDT", PayerPhone: req.Payer.Phone, CallbackURL: req.ReturnURL, Intent: "sale"})
	if err != nil {
		return Attempt{}, nagadErr(err)
	}
	a := n.fromWallet(p)
	a.Reference = req.Reference
	a.Metadata = simMeta(req.TenantID, req.Owner, req.Purpose, req.Reference, req.Metadata)
	if a.NextAction.Type != NextActionRedirect || a.NextAction.URL == "" {
		return Attempt{}, ErrRejected.WithMessage("nagad returned no payment URL")
	}
	return a, nil
}

// Retrieve implements Provider (Nagad verify: authoritative).
func (n *nagadProvider) Retrieve(ctx context.Context, id string) (Attempt, error) {
	p, err := n.w.Verify(ctx, id)
	if err != nil {
		return Attempt{}, nagadErr(err)
	}
	a := n.fromWallet(p)
	a.NextAction = NextAction{Type: NextActionNone}
	return a, nil
}

// Capture implements Provider: Nagad completes on its side, so Capture is a verify (idempotent).
func (n *nagadProvider) Capture(ctx context.Context, req CaptureRequest) (Attempt, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Attempt{}, err
	}
	if req.Amount != nil {
		return Attempt{}, notSupported(NameNagad, "partial capture")
	}
	return n.Retrieve(ctx, req.ID)
}

// Void implements Provider: Nagad sessions cannot be cancelled by the merchant (they expire).
func (n *nagadProvider) Void(context.Context, VoidRequest) (Attempt, error) {
	return Attempt{}, notSupported(NameNagad, "void")
}

// Refund implements Provider: no refund call in this adapter (ManualRefunds: refunds are made in the Nagad merchant
// panel and recorded in Owletly).
func (n *nagadProvider) Refund(context.Context, RefundRequest) (Refund, error) {
	return Refund{}, notSupported(NameNagad, "refunds through the API (refund from the Nagad merchant panel and record it)")
}

// ParseWebhook implements Provider. Nagad callbacks are NOT signed: the result is a hint telling the owner to
// Retrieve (D-057). Accepts the redirect callback (?payment_ref_id=&status=) and JSON/form notifications.
func (n *nagadProvider) ParseWebhook(in WebhookInput) (Event, error) {
	body := in.Body
	if len(body) == 0 && in.Query != nil {
		body = []byte(in.Query.Encode())
	}
	w, err := n.w.ParseWebhook(body, in.Header)
	if err != nil {
		return Event{}, err
	}
	ev := Event{Type: EventPaymentFailed, ProviderType: "callback." + w.Status, Provider: NameNagad, Mode: n.mode,
		NextStep: NextStepRetrieve, CreatedAt: n.clk.Now(), Reference: w.MerchantRef, AttemptID: w.PaymentID,
		PaymentID: w.PaymentID, ChargeID: w.TrxID, Status: n.fromWallet(wallet.Payment{Status: w.Status}).Status}
	switch w.Status {
	case wallet.StatusCompleted:
		ev.Type = EventPaymentSucceeded
	case wallet.StatusInitiated:
		ev.Type = EventPaymentAuthorised
	case wallet.StatusExpired:
		ev.Type = EventPaymentExpired
	case wallet.StatusRefunded:
		ev.Type = EventPaymentRefunded
	}
	return ev, nil
}

// ListSettlements implements Provider: no settlement API (merchant panel reports).
func (n *nagadProvider) ListSettlements(context.Context, SettlementQuery) ([]Settlement, error) {
	return nil, notSupported(NameNagad, "settlement reports")
}

// CreateCustomer implements Provider (not supported).
func (n *nagadProvider) CreateCustomer(context.Context, CustomerRequest) (Customer, error) {
	return Customer{}, notSupported(NameNagad, "customers")
}

// UpdateCustomer implements Provider (not supported).
func (n *nagadProvider) UpdateCustomer(context.Context, UpdateCustomerRequest) (Customer, error) {
	return Customer{}, notSupported(NameNagad, "customers")
}

// CreateSubscriptionCheckout implements Provider (not supported).
func (n *nagadProvider) CreateSubscriptionCheckout(context.Context, SubscriptionCheckoutRequest) (Attempt, error) {
	return Attempt{}, notSupported(NameNagad, "subscriptions")
}

// RetrieveSubscription implements Provider (not supported).
func (n *nagadProvider) RetrieveSubscription(context.Context, string) (Subscription, error) {
	return Subscription{}, notSupported(NameNagad, "subscriptions")
}

// CancelSubscription implements Provider (not supported).
func (n *nagadProvider) CancelSubscription(context.Context, CancelSubscriptionRequest) (Subscription, error) {
	return Subscription{}, notSupported(NameNagad, "subscriptions")
}

// CustomerPortal implements Provider (not supported).
func (n *nagadProvider) CustomerPortal(context.Context, PortalRequest) (PortalSession, error) {
	return PortalSession{}, notSupported(NameNagad, "customer portal")
}
