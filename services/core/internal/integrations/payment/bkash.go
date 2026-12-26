package payment

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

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
// There is no separate cancel URL (CancelURL is unused). On v1.2.0-beta there is no authorise-then-capture: execute
// must follow the payer's approval promptly.
//
// API versions (credential api_version, BUG-0501): v1.2.0-beta (the default) or v2 (wallet/bkash_v2.go). BOTH were
// built from bKash's public documentation; neither has a recorded run against bKash's sandbox yet — the sandbox run is
// open (kb/logbook/sandbox-runs.md records the runs; beta plan A9, payments.md §9) and v2 also carries UNCONFIRMED
// constants (accounts-and-secrets §4.9.1). v2 is selected by the platform setting
// payments' credentials.bkash.api_version only (operator-only, global or per workspace; billing stays on v1.2.0-beta). It
// picks the API of new payments: owners operate each payment through the API that made it (payments records it per
// attempt; BkashBaseURLFor maps an endpoint override between the two). v2 adds Auth & Capture: CaptureManual
// creates the payment with intent "authorization"; after the payer's approval one Capture executes it into a hold
// (StatusAuthorised), and a later Capture (never one with ConfirmOnly) takes all or part of it, once; Void releases it.
// Capture never executes a payment the payer has not approved (bKash executes a paymentId once, whatever the result).
// v2 refunds whose answer was lost are looked up in Refund Status before they are handed to the merchant.
//
// IPN (both versions; bKash enables it per merchant wallet): AWS SNS messages to the owner's listener, verified against
// the credential ipn_topic_arn (sns.go) and still pulled — they report completed wallet transactions by trxID and
// merchantInvoiceNumber, never a paymentID (D-057 stands for the redirect callback, which stays unsigned).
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
	w       wallet.Provider
	mode    string
	version string // BkashAPIV1 | BkashAPIV2
	clk     clock.Clock
	http    *http.Client // the IPN's signing certificate and subscription confirmation
	topic   string       // the IPN's SNS topic (credential ipn_topic_arn); "" = IPN refused
}

// bKash endpoints (v1.2.0-beta tokenized checkout; v2 in BkashV2SandboxURL / BkashV2ProductionURL).
const (
	BkashSandboxURL    = "https://tokenized.sandbox.bka.sh/v1.2.0-beta"
	BkashProductionURL = "https://tokenized.pay.bka.sh/v1.2.0-beta"
	// v2 (BUG-0501): the production URL is not on bKash's public pages (UNCONFIRMED until the sandbox run).
	BkashV2SandboxURL    = wallet.BkashV2SandboxURL
	BkashV2ProductionURL = wallet.BkashV2ProductionURL
)

// bKash API versions (credential api_version).
const (
	BkashAPIV1 = wallet.BkashAPIV1 // "v1.2.0-beta": the default until v2 passes the sandbox run
	BkashAPIV2 = wallet.BkashAPIV2 // "v2"
)

// BkashAPIVersions lists the accepted api_version values (settings schemas), the default first.
func BkashAPIVersions() []string { return []string{BkashAPIV1, BkashAPIV2} }

// BkashBaseURLFor returns an endpoint override (credential base_url) for the given API version, following bKash's own
// layout (…/v1.2.0-beta and …/v2/tokenized-checkout on the same host): an override written for one API also serves the
// payments made on the other, which owners operate through the API that created them (BUG-0501 review). An override
// with neither suffix is returned as it is, and so is one naming the other API elsewhere (newBkash refuses that one).
func BkashBaseURLFor(base, version string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	const v1, v2 = "/" + BkashAPIV1, "/" + BkashAPIV2 + "/tokenized-checkout"
	switch {
	case strings.TrimSpace(version) == BkashAPIV2 && strings.HasSuffix(base, v1):
		return strings.TrimSuffix(base, v1) + v2
	case strings.TrimSpace(version) != BkashAPIV2 && strings.HasSuffix(base, v2):
		return strings.TrimSuffix(base, v2) + v1
	}
	return base
}

// BkashV2Validated says whether the v2 client has passed the run against bKash's v2 sandbox
// (kb/runbooks/accounts-and-secrets.md, "bKash API v2: what the sandbox run must confirm"). Until it is true, v2 is a
// preview the settings views flag (api_validated false) and v1.2.0-beta stays the default. Flip it with the run's
// corrections to the UNCONFIRMED parts of wallet/bkash_v2.go.
const BkashV2Validated = false

// BkashAPIValidated says whether a bKash API version has been run against bKash's sandbox ("" = the default).
func BkashAPIValidated(version string) bool {
	return strings.TrimSpace(version) != BkashAPIV2 || BkashV2Validated
}

// bKash's refund call takes no idempotency key (RefundIdempotent false): a refund whose answer was never recorded is
// never sent again (BUG-1002).
func bkashCapabilities() Capabilities {
	return Capabilities{AuthCapture: false, ConfirmRequired: true, Void: false, Recurring: false, ThreeDS: false,
		RefundPartial: true, RefundIdempotent: false, Settlements: false, SignedWebhooks: false, Connect: false, HostedCheckout: true,
		Methods: []string{"bkash"}, Currencies: []string{"BDT"}}
}

// bkashV2Capabilities are v2's (BUG-0501): Auth & Capture (partial capture, once) and Void of a hold. Execute is still
// required after the payer's approval, refunds still take no idempotency key, and SignedWebhooks stays false: the
// payer's callback is unsigned and even the signed IPN is pulled (it carries no paymentID).
func bkashV2Capabilities() Capabilities {
	c := bkashCapabilities()
	c.AuthCapture, c.Void = true, true
	return c
}

// BkashCapabilities returns the capabilities of the given bKash API version ("" = the default, v1.2.0-beta).
func BkashCapabilities(version string) Capabilities {
	if strings.TrimSpace(version) == BkashAPIV2 {
		return bkashV2Capabilities()
	}
	return bkashCapabilities()
}

func init() { Adapters.Register(NameBkash, newBkash) }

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
	version := BkashAPIV1
	switch v := strings.TrimSpace(c.APIVersion); v {
	case "", BkashAPIV1:
	case BkashAPIV2:
		version = BkashAPIV2
	default:
		return nil, ikit.NotConfigured("payment.bkash", "api_version must be "+BkashAPIV1+" or "+BkashAPIV2)
	}
	if c.IPNTopicARN != "" && !ValidSNSTopicARN(c.IPNTopicARN) {
		return nil, ikit.NotConfigured("payment.bkash", "ipn_topic_arn must be an AWS SNS topic ARN (arn:aws:sns:<region>:<account>:<topic>)")
	}
	sandbox, production := BkashSandboxURL, BkashProductionURL
	if version == BkashAPIV2 {
		sandbox, production = BkashV2SandboxURL, BkashV2ProductionURL
	}
	base := orStr(c.BaseURL, strings.TrimRight(cfg.BaseURL, "/"))
	if base == "" {
		base = sandbox
		if mode == ModeLive {
			base = production
		}
	}
	if mode == ModeTest && (base == BkashProductionURL || base == BkashV2ProductionURL) {
		return nil, ikit.NotConfigured("payment.bkash", "the production endpoint needs mode live")
	}
	if (version == BkashAPIV2 && strings.Contains(base, "/"+BkashAPIV1)) || (version == BkashAPIV1 && strings.Contains(base, "/v2/")) {
		return nil, ikit.NotConfigured("payment.bkash", "base_url is for another bKash API version than api_version "+version)
	}
	f, ok := wallet.Adapters.Lookup(NameBkash)
	if !ok {
		return nil, ikit.NotConfigured("payment.bkash", "wallet bkash client is not registered")
	}
	wcfg := cfg
	wcfg.Name = NameBkash
	wcfg.Credentials = map[string]string{"app_key": c.AppKey, "app_secret": c.AppSecret, "username": c.Username,
		"password": c.Password, "base_url": base}
	if version == BkashAPIV2 {
		wcfg.Credentials["api_version"] = BkashAPIV2
	}
	w, err := f(wcfg)
	if err != nil {
		return nil, err
	}
	clk := cfg.ClockOrReal()
	return &bkashProvider{w: w, mode: mode, version: version, clk: clk, http: cfg.HTTP, topic: c.IPNTopicARN}, nil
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
func (b *bkashProvider) Capabilities() Capabilities { return BkashCapabilities(b.version) }

// APIVersion is the bKash API the adapter speaks (BkashAPIV1 | BkashAPIV2).
func (b *bkashProvider) APIVersion() string { return b.version }

// walletAttempt is the attempt a wallet payment (bKash's, Nagad's) shows before its status is mapped: its currency,
// the amounts in it (nothing captured or refunded yet) and the payer's last four digits.
func walletAttempt(provider, mode string, p wallet.Payment) (string, Attempt) {
	cur := strings.ToUpper(orStr(p.Currency, "BDT"))
	a := Attempt{Provider: provider, Mode: mode, ID: p.ID, PaymentID: p.ID, ChargeID: p.TrxID, Reference: p.MerchantRef,
		Amount: money.New(p.AmountMinor, cur), AmountCaptured: money.Zero(cur), AmountRefunded: money.Zero(cur),
		NextAction: NextAction{Type: NextActionNone}, CreatedAt: p.CreatedAt, CapturedAt: p.CompletedAt}
	if p.PayerPhone != "" {
		last := p.PayerPhone
		if len(last) > 4 {
			last = last[len(last)-4:]
		}
		a.PaymentMethod = &PaymentMethod{Type: provider, Last4: last}
	}
	return cur, a
}

// fromWallet maps a wallet payment onto an attempt.
func (b *bkashProvider) fromWallet(p wallet.Payment) Attempt {
	cur, a := walletAttempt(NameBkash, b.mode, p)
	switch p.Status {
	case wallet.StatusInitiated:
		a.Status = StatusRequiresAction
		if p.RedirectURL != "" {
			a.NextAction = NextAction{Type: NextActionRedirect, URL: p.RedirectURL}
		}
	case wallet.StatusCompleted:
		a.Status, a.AmountCaptured = StatusCaptured, b.captured(p, cur)
	case wallet.StatusAuthorized: // v2: an executed authorisation, held until Capture or Void
		a.Status = StatusAuthorised
	case wallet.StatusVoided:
		a.Status = StatusVoided
	case wallet.StatusRefunded:
		a.Status, a.AmountCaptured = StatusRefunded, b.captured(p, cur)
		a.AmountRefunded = a.AmountCaptured
	case wallet.StatusExpired:
		a.Status = StatusExpired
	case wallet.StatusCancelled:
		a.Status, a.FailureCode = StatusFailed, "customer_cancelled"
	default:
		a.Status, a.FailureCode = StatusFailed, orStr(p.FailureCode, "failed")
	}
	return a
}

// captured is what a completed payment took: a sale its amount; a captured authorisation (v2) what bKash reports as
// captured (less than the amount after a partial capture: the rest went back to the payer). When bKash does not say
// (capturedAmount UNCONFIRMED), an authorisation reports nothing captured (zero) rather than its full amount: the owner
// keeps what the capture call recorded (payments never raises a capture from a zero), and a payment it has no capture
// for takes the amount (BUG-0501 review).
func (b *bkashProvider) captured(p wallet.Payment, cur string) money.Amount {
	switch {
	case p.CapturedMinor > 0 && p.CapturedMinor <= p.AmountMinor:
		return money.New(p.CapturedMinor, cur)
	case p.Intent == wallet.IntentAuthorization:
		return money.Zero(cur)
	}
	return money.New(p.AmountMinor, cur)
}

// CreatePayment implements Provider.
func (b *bkashProvider) CreatePayment(ctx context.Context, req PaymentRequest) (Attempt, error) {
	if err := validatePayment(req, b.Capabilities()); err != nil {
		return Attempt{}, err
	}
	intent := wallet.IntentSale
	if req.CaptureMethod == CaptureManual { // v2 only (validatePayment refuses it without AuthCapture)
		intent = wallet.IntentAuthorization
	}
	p, err := b.w.CreatePayment(ctx, wallet.PaymentRequest{IdempotencyKey: req.IdempotencyKey, MerchantRef: req.Reference,
		AmountMinor: req.Amount.Minor, Currency: "BDT", PayerPhone: req.Payer.Phone, CallbackURL: req.ReturnURL, Intent: intent})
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
// returned from the query). On v1.2.0-beta partial capture does not exist; on v2 see captureV2.
func (b *bkashProvider) Capture(ctx context.Context, req CaptureRequest) (Attempt, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Attempt{}, err
	}
	if b.version == BkashAPIV2 {
		return b.captureV2(ctx, req)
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

// captureV2 is Capture on v2 (BUG-0501), one step per call, decided by bKash's own record (the query):
//
//   - Initiated and approved by the payer: execute. A sale is captured by it; an authorisation becomes a hold and the
//     call stops there (capturing it is the merchant's separate step).
//   - Initiated and not approved yet (verificationStatus Incomplete): nothing is executed (bKash executes a paymentId
//     once, whatever the result); the attempt is returned as it is.
//   - Authorized (a hold): with ConfirmOnly it is returned as it is; otherwise captured, all of it or req.Amount (less is
//     allowed, the rest goes back to the payer; once).
//   - Completed, refunded: returned as it is (idempotent). Anything else cannot be captured.
func (b *bkashProvider) captureV2(ctx context.Context, req CaptureRequest) (Attempt, error) {
	p, err := b.w.Verify(ctx, req.ID)
	if err != nil {
		return Attempt{}, bkashErr(err)
	}
	switch p.Status {
	case wallet.StatusInitiated:
		if p.AwaitingPayer {
			return b.pulled(p), nil
		}
		if p, err = b.w.ExecutePayment(ctx, req.ID); err != nil {
			return Attempt{}, bkashErr(err)
		}
		return b.pulled(p), nil
	case wallet.StatusAuthorized:
		if req.ConfirmOnly {
			return b.pulled(p), nil
		}
		hc, ok := b.w.(wallet.HoldCapturer)
		if !ok {
			return Attempt{}, notSupported(NameBkash, "capture of an authorisation")
		}
		var amt int64
		if req.Amount != nil {
			if !strings.EqualFold(req.Amount.Currency, "BDT") || req.Amount.Minor <= 0 || req.Amount.Minor > p.AmountMinor {
				return Attempt{}, apperr.Invalid("invalid capture", apperr.Field("amount", "invalid", "1..authorised amount in BDT"))
			}
			amt = req.Amount.Minor
		}
		if p, err = hc.CapturePayment(ctx, req.ID, amt); err != nil {
			return Attempt{}, bkashErr(err)
		}
		a := b.pulled(p)
		if a.Status == StatusCaptured && p.CapturedMinor == 0 { // bKash's answer did not say how much it took: what was asked
			a.AmountCaptured = a.Amount
			if amt > 0 {
				a.AmountCaptured = money.New(amt, a.Amount.Currency)
			}
		}
		return a, nil
	case wallet.StatusCompleted, wallet.StatusRefunded:
		return b.pulled(p), nil
	}
	return Attempt{}, ErrInvalidState.WithMessage("bkash payment %s is %s; it cannot be captured", req.ID, p.Status)
}

// pulled maps a queried payment (the query carries no payment URL: the original one stays valid).
func (b *bkashProvider) pulled(p wallet.Payment) Attempt {
	a := b.fromWallet(p)
	a.NextAction = NextAction{Type: NextActionNone}
	return a
}

// Void implements Provider. v1.2.0-beta: bKash sessions cannot be cancelled by the merchant (they expire). v2: a hold
// (Authorized) is released at once (BUG-0501); a payment that was never executed cannot be cancelled at bKash (it lapses
// unexecuted, and owners never execute a closed attempt), a completed one is returned so the owner sees it was paid.
func (b *bkashProvider) Void(ctx context.Context, req VoidRequest) (Attempt, error) {
	if b.version != BkashAPIV2 {
		return Attempt{}, notSupported(NameBkash, "void")
	}
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Attempt{}, err
	}
	p, err := b.w.Verify(ctx, req.ID)
	if err != nil {
		return Attempt{}, bkashErr(err)
	}
	switch p.Status {
	case wallet.StatusAuthorized:
		hc, ok := b.w.(wallet.HoldCapturer)
		if !ok {
			return Attempt{}, notSupported(NameBkash, "void")
		}
		if p, err = hc.VoidPayment(ctx, req.ID); err != nil {
			return Attempt{}, bkashErr(err)
		}
		return b.pulled(p), nil
	case wallet.StatusInitiated:
		return Attempt{}, ErrInvalidState.WithMessage("bkash payment %s was never executed: bKash cannot cancel it; it lapses unexecuted", req.ID)
	}
	return b.pulled(p), nil // voided, expired, cancelled, failed, or paid: nothing to release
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
	// v2 (BUG-0501): the refunds bKash already lists for the payment, so a refund whose answer is lost can be found in
	// Refund Status afterwards (bKash's own advice for a refund call that does not answer). Only a list that was read
	// counts: without it a refund made earlier could pass for the lost one, so the lost refund goes to the merchant.
	lister, _ := b.w.(wallet.RefundLister)
	var before []wallet.Refund
	var trx string
	listed := false
	if lister != nil && b.version == BkashAPIV2 {
		if p, perr := b.w.Verify(ctx, req.PaymentID); perr == nil && p.TrxID != "" {
			trx = p.TrxID
			var lerr error
			before, lerr = lister.Refunds(ctx, req.PaymentID, trx)
			listed = lerr == nil
			if err := refundCap(p, before, listed, req.Amount.Minor); err != nil {
				return Refund{}, err
			}
		}
	}
	// sku labels the refund in bKash's merchant reports: the purpose of the payment (order_prepayment, invoice…)
	r, err := b.w.Refund(ctx, wallet.RefundRequest{PaymentID: req.PaymentID, AmountMinor: req.Amount.Minor,
		Reason: orStr(req.Reason, "refund"), IdempotencyKey: req.IdempotencyKey, SKU: k.Purpose})
	if errors.Is(err, wallet.ErrRefundOutcomeUnknown) && listed {
		if found, ok := b.lostRefund(ctx, lister, req, trx, before); ok {
			return found, nil
		}
	}
	if errors.Is(err, wallet.ErrRefundOutcomeUnknown) {
		// the refund call failed after it may have reached bKash, which takes no idempotency key: pending, never to be
		// sent again (RefundOutcomeUnknown; payments hands it to the merchant, BUG-1002)
		return Refund{PaymentID: req.PaymentID, Amount: money.New(req.Amount.Minor, "BDT"), Status: RefundPending,
			FailureCode: RefundOutcomeUnknown, Reason: req.Reason, CreatedAt: b.clk.Now()}, nil
	}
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

// refundCap refuses, before anything is sent, a v2 refund that would take the payment's refunds above bKash's
// maxRefundableAmount (the amount less a coupon's share: bKash would refuse it with 2072 "Refund amount not valid" and no
// reason). The refunds already made count when Refund Status was read; otherwise the request alone is checked and bKash
// has the last word.
func refundCap(p wallet.Payment, before []wallet.Refund, listed bool, amount int64) error {
	if p.MaxRefundableMinor <= 0 {
		return nil
	}
	var done int64
	if listed {
		for _, r := range before {
			if r.Status == wallet.StatusCompleted {
				done += r.AmountMinor
			}
		}
	}
	if amount+done <= p.MaxRefundableMinor {
		return nil
	}
	limit := money.New(p.MaxRefundableMinor, "BDT")
	if done > 0 {
		return ErrRejected.WithMessage("bkash allows at most %s to be refunded on this payment (a coupon paid part of it); %s is refunded already",
			limit.Format(), money.New(done, "BDT").Format()).WithMeta("max_refundable", limit)
	}
	return ErrRejected.WithMessage("bkash allows at most %s to be refunded on this payment (a coupon paid part of it)",
		limit.Format()).WithMeta("max_refundable", limit)
}

// lostRefund looks for the refund whose answer was lost in bKash's Refund Status (v2): exactly one completed refund of
// the requested amount that was not listed before the call is that refund (the caller only asks when the list before
// the call was read). Anything else (none yet, several candidates, Refund Status failing) stays unknown and goes to the
// merchant (BUG-1002): sending it again could refund twice.
func (b *bkashProvider) lostRefund(ctx context.Context, lister wallet.RefundLister, req RefundRequest, trx string, before []wallet.Refund) (Refund, bool) {
	after, err := lister.Refunds(ctx, req.PaymentID, trx)
	if err != nil {
		return Refund{}, false
	}
	var hits []wallet.Refund
	for _, r := range after {
		if r.Status != wallet.StatusCompleted || r.AmountMinor != req.Amount.Minor ||
			slices.ContainsFunc(before, func(o wallet.Refund) bool { return o.ID == r.ID }) {
			continue
		}
		hits = append(hits, r)
	}
	if len(hits) != 1 {
		return Refund{}, false
	}
	at := hits[0].At
	if at.IsZero() {
		at = b.clk.Now()
	}
	return Refund{ID: hits[0].ID, PaymentID: req.PaymentID, Amount: money.New(hits[0].AmountMinor, "BDT"), Status: RefundSucceeded,
		Reason: req.Reason, CreatedAt: at}, true
}

// RefundOutcomeUnknown is the FailureCode of a PENDING refund whose call failed after it may have reached the provider
// (a timeout or a connection dropped after it was sent, a 5xx, an unreadable answer), on a provider whose refund call
// takes no idempotency key (bKash: up to 10 partial refunds per payment). Sending it again could refund the shopper
// twice, and only the merchant's panel tells whether it was made, so payments hands it to the merchant as a manual
// refund (confirm with the provider's refund reference, or withdraw it when the panel shows none) instead of re-sending
// it from the reconcile job. Added 2026-12-18 (BUG-1002).
const RefundOutcomeUnknown = "provider_outcome_unknown"

// ParseWebhook implements Provider. bKash callbacks are NOT signed, so nothing here is trusted: the result is
// a hint (Verified false) telling the owner to Capture (status=success) or Retrieve (anything else), D-057.
// Accepts the redirect callback (?paymentID=&status=) and JSON notifications ({"paymentID": …}).
func (b *bkashProvider) ParseWebhook(in WebhookInput) (Event, error) {
	if len(in.Body) > 0 && isSNS(in.Body, in.Header) {
		return b.parseIPN(in)
	}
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
	case wallet.StatusAuthorized: // v2: a hold (pulled; never captured from a hint)
		ev.Type = EventPaymentAuthorised
	case wallet.StatusVoided:
		ev.Type = EventPaymentVoided
	case wallet.StatusExpired:
		ev.Type = EventPaymentExpired
	case wallet.StatusRefunded:
		ev.Type = EventPaymentRefunded
	}
	return ev, nil
}

// parseIPN verifies bKash's IPN (an AWS SNS message, sns.go) against the configured topic BEFORE reading it, then maps
// it (BUG-0501): a subscription confirmation → EventWebhookSubscription (ConfirmWebhookSubscription confirms it); a
// completed transaction → EventPaymentSucceeded with the trxID (ChargeID), merchantInvoiceNumber (Reference: Owletly's
// reference for the attempt) and amount; anything else → EventIgnored. Verified, yet NextStep is still retrieve: the IPN
// names no paymentID and reports every wallet transaction (QR, USSD, app), so the owner finds its attempt and pulls it.
func (b *bkashProvider) parseIPN(in WebhookInput) (Event, error) {
	now := b.clk.Now()
	m, err := verifySNS(context.Background(), b.http, in.Body, b.topic, now)
	if err != nil {
		return Event{}, err
	}
	ev := Event{ID: "sns:" + m.MessageID, Type: EventIgnored, ProviderType: "sns." + m.Type, Provider: NameBkash, Mode: b.mode,
		Verified: true, CreatedAt: now}
	switch m.Type {
	case "SubscriptionConfirmation":
		ev.Type, ev.HostedURL = EventWebhookSubscription, m.SubscribeURL
		return ev, nil
	case "Notification":
	default:
		return ev, nil
	}
	var n struct {
		TrxID           string `json:"trxID"`
		Status          string `json:"transactionStatus"`
		Type            string `json:"transactionType"`
		Amount          any    `json:"amount"`
		Currency        string `json:"currency"`
		Reference       string `json:"transactionReference"`
		MerchantInvoice string `json:"merchantInvoiceNumber"`
		DateTime        string `json:"dateTime"`
	}
	if err := json.Unmarshal([]byte(m.message), &n); err != nil {
		return ev, nil // verified but unreadable: acknowledged and dropped (the reconcile pull still finds the payment)
	}
	ev.ProviderType = "ipn." + n.Type
	if !strings.EqualFold(n.Status, "Completed") || n.TrxID == "" {
		return ev, nil
	}
	ev.Type, ev.NextStep, ev.Status = EventPaymentSucceeded, NextStepRetrieve, StatusCaptured
	ev.ChargeID, ev.Reference = n.TrxID, strings.TrimSpace(n.MerchantInvoice)
	if amt := ipnMinor(n.Amount); amt > 0 && strings.EqualFold(orStr(n.Currency, "BDT"), "BDT") {
		a := money.New(amt, "BDT")
		ev.Amount = &a
	}
	return ev, nil
}

// ipnMinor parses the IPN's decimal taka amount ("100", "1.2") into poisha.
func ipnMinor(v any) int64 {
	var s string
	switch x := v.(type) {
	case string:
		s = strings.TrimSpace(x)
	case float64:
		return int64(x*100 + 0.5)
	default:
		return 0
	}
	a, err := money.Parse(s, "BDT")
	if err != nil {
		return 0
	}
	return a.Minor
}

// ConfirmWebhookSubscription implements WebhookSubscriber: it confirms the IPN's SNS subscription (a GET of the
// confirmation URL, checked again: an SNS host, the configured topic).
func (b *bkashProvider) ConfirmWebhookSubscription(ctx context.Context, ev Event) error {
	if ev.Type != EventWebhookSubscription || !ev.Verified || ev.Provider != NameBkash {
		return apperr.Invalid("not a verified bKash IPN subscription confirmation")
	}
	return confirmSNSSubscription(ctx, b.http, ev.HostedURL, b.topic)
}

// HoldSubscription implements SubscriptionHolder: an IPN subscription confirmation for a topic the workspace has not
// saved (none yet, or another one) is verified without the topic pin (sns.go holdSNSSubscription) so the owner can keep
// it until the merchant enters the topic bKash gave (BUG-0501). Nothing is confirmed here.
func (b *bkashProvider) HoldSubscription(ctx context.Context, in WebhookInput) (HeldSubscription, error) {
	m, err := holdSNSSubscription(ctx, b.http, in.Body, b.clk.Now())
	if err != nil {
		return HeldSubscription{}, err
	}
	at, _ := time.Parse(time.RFC3339Nano, m.Timestamp) // checked by the verifier
	return HeldSubscription{Topic: m.TopicArn, ConfirmURL: m.SubscribeURL, MessageID: m.MessageID, SentAt: at}, nil
}

// ListSettlements implements Provider: tokenized checkout has no settlement API (merchant portal reports).
func (b *bkashProvider) ListSettlements(context.Context, SettlementQuery) ([]Settlement, error) {
	return nil, notSupported(NameBkash, "settlement reports")
}

// CreateCustomer implements Provider (not supported: see the recurring TODO).
func (b *bkashProvider) CreateCustomer(context.Context, CustomerRequest) (Customer, error) {
	return Customer{}, notSupported(NameBkash, "customers")
}

// UpdateCustomer implements Provider (not supported).
func (b *bkashProvider) UpdateCustomer(context.Context, UpdateCustomerRequest) (Customer, error) {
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
