package payment

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Stripe, called over raw HTTPS (no SDK; ADR-0021 and the contract's dependency rule): form-encoded bodies,
// "Authorization: Bearer <secret key>", "Idempotency-Key" on every POST, "Stripe-Account" for Connect direct
// charges (Flow B: the merchant's own full Stripe account is the seller and merchant of record; no application
// fee, D-587), and a pinned "Stripe-Version"
// (the setting api_version overrides it; the webhook endpoint must be created with the same version, because
// event payloads are rendered in the endpoint's version).
//
// Credentials: secret_key (sk_test_… / rk_test_…; live keys need live_enabled=true), webhook_secret (whsec_…,
// comma-separated during rotation), account_id (acct_…, Flow B only), api_version, base_url (tests).
//
// Cards only ever touch Stripe: payments are Stripe-hosted Checkout Sessions (SAQ A). An attempt's ID is the
// Checkout Session id (cs_…); PaymentID is its PaymentIntent (pi_…) once one exists. A failed card attempt does
// not end the session (the payer may retry on the same page): payment.failed is informational while the
// session is open; the attempt ends when it is paid or expires.
type stripeProvider struct {
	cfg       ikit.Config
	creds     Credentials
	base      string
	version   string
	mode      string
	clk       clock.Clock
	http      *http.Client
	tolerance time.Duration
}

// Stripe API constants.
const (
	StripeAPIBase         = "https://api.stripe.com"
	StripeAPIVersion      = "2024-06-20" // pinned; changing it means re-running the fake-server suite and a test-mode run
	StripeSignatureHeader = "Stripe-Signature"
)

func stripeCapabilities() Capabilities {
	return Capabilities{AuthCapture: true, Void: true, Recurring: true, ThreeDS: true, RefundPartial: true, RefundIdempotent: true,
		Settlements: true, SignedWebhooks: true, Connect: true, HostedCheckout: true, Methods: []string{"card"}}
}

func init() { Adapters.Register(NameStripe, newStripe) }

func newStripe(cfg ikit.Config) (Provider, error) {
	c := ParseCredentials(cfg.Credentials)
	if c.SecretKey == "" {
		return nil, ikit.NotConfigured("payment.stripe", "missing credential secret_key")
	}
	mode := ""
	for _, p := range []string{"sk_test_", "rk_test_"} {
		if strings.HasPrefix(c.SecretKey, p) {
			mode = ModeTest
		}
	}
	for _, p := range []string{"sk_live_", "rk_live_"} {
		if strings.HasPrefix(c.SecretKey, p) {
			mode = ModeLive
		}
	}
	if mode == "" {
		return nil, ikit.NotConfigured("payment.stripe", "secret_key must be a Stripe secret or restricted key (sk_/rk_)")
	}
	if mode == ModeLive && !c.LiveEnabled {
		return nil, ErrLiveGated
	}
	if c.AccountID != "" && !strings.HasPrefix(c.AccountID, "acct_") {
		return nil, ikit.NotConfigured("payment.stripe", "account_id must be a connected account id (acct_…)")
	}
	clk := cfg.ClockOrReal()
	hc := cfg.HTTP
	if hc == nil {
		hc = ikit.DefaultHTTPClient()
	}
	base := orStr(c.BaseURL, orStr(strings.TrimRight(cfg.BaseURL, "/"), StripeAPIBase))
	return &stripeProvider{cfg: cfg, creds: c, base: base, version: orStr(c.APIVersion, StripeAPIVersion), mode: mode,
		clk: clk, http: hc, tolerance: DefaultTolerance}, nil
}

func (s *stripeProvider) Name() string               { return NameStripe }
func (s *stripeProvider) Mode() string               { return s.mode }
func (s *stripeProvider) Capabilities() Capabilities { return stripeCapabilities() }

// --- transport ------------------------------------------------------------------------------------------------

type stripeErrBody struct {
	Error struct {
		Type        string `json:"type"`
		Code        string `json:"code"`
		DeclineCode string `json:"decline_code"`
		Message     string `json:"message"`
		Param       string `json:"param"`
	} `json:"error"`
}

// call performs one Stripe request. account "" = the key's own account (platform / Flow A); otherwise it is
// sent as Stripe-Account (Connect). GET requests carry form as the query string.
func (s *stripeProvider) call(ctx context.Context, method, path string, form url.Values, idemKey, account string, out any) error {
	r := ikit.Request{Method: method, URL: s.base + path, Accept: ikit.JSONType,
		Header: map[string]string{"Authorization": "Bearer " + s.creds.SecretKey, "Stripe-Version": s.version}}
	if method == http.MethodGet || method == http.MethodDelete {
		if len(form) > 0 {
			r.URL += "?" + form.Encode()
		}
	} else {
		if r.Form = form; form == nil {
			r.Form = url.Values{} // the body is always form-encoded, empty or not
		}
		if idemKey != "" {
			r.Header["Idempotency-Key"] = idemKey
		}
	}
	if account != "" {
		r.Header["Stripe-Account"] = account
	}
	req, err := ikit.NewRequest(ctx, r)
	if err != nil {
		return err
	}
	resp, err := ikit.Do(s.http, req, 4<<20)
	if err != nil {
		return ikit.Unavailable("stripe", err)
	}
	if resp.Status >= 300 {
		return s.mapError(resp.Status, resp.Body)
	}
	if out == nil {
		return nil
	}
	// a 2xx whose answer did not arrive whole (cut off, empty) is an outage, even when what arrived decodes: every
	// call that moves money carries an idempotency key, so the retry Stripe answers from its key is safe (BUG-1567)
	if err := resp.Unreadable(); err != nil {
		return ikit.Unavailable("stripe", err)
	}
	if err := json.Unmarshal(resp.Body, out); err != nil {
		return ikit.Unavailable("stripe", fmt.Errorf("unexpected response: %w", err))
	}
	return nil
}

func (s *stripeProvider) mapError(status int, raw []byte) error {
	var eb stripeErrBody
	_ = json.Unmarshal(raw, &eb)
	e := eb.Error
	msg := "stripe: " + orStr(e.Message, http.StatusText(status))
	withMeta := func(err *apperr.Error) error {
		if e.Code != "" {
			err = err.WithMeta("provider_code", e.Code)
		}
		if e.DeclineCode != "" {
			err = err.WithMeta("decline_code", e.DeclineCode)
		}
		return err
	}
	switch {
	case status == http.StatusTooManyRequests || status >= 500 || status == http.StatusConflict:
		return ikit.Unavailable("stripe", fmt.Errorf("HTTP %d %s", status, e.Code))
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		// the status and Stripe's code (meta) tell a rejected key (401) from a key without access to one object (403,
		// account_invalid: a connected account it cannot see, e.g. one created in Stripe's other mode; BUG-1005)
		nc, _ := apperr.As(ikit.NotConfigured("payment.stripe", fmt.Sprintf("credentials rejected (HTTP %d)", status)))
		return withMeta(nc.WithMeta("http_status", status))
	case e.Type == "idempotency_error":
		return withMeta(ErrIdempotencyConflict.WithMessage("%s", msg))
	case status == http.StatusNotFound || e.Code == "resource_missing":
		return withMeta(apperr.NotFound("stripe object", nil).WithMessage("%s", msg))
	case status == http.StatusPaymentRequired || e.Type == "card_error":
		return withMeta(ErrDeclined.WithMessage("%s", msg))
	}
	return withMeta(ErrRejected.WithMessage("%s", msg))
}

// --- Stripe objects -------------------------------------------------------------------------------------------

type stList[T any] struct {
	Data    []T  `json:"data"`
	HasMore bool `json:"has_more"`
}

type stSession struct {
	ID                string            `json:"id"`
	URL               string            `json:"url"`
	Status            string            `json:"status"`         // open | complete | expired
	PaymentStatus     string            `json:"payment_status"` // paid | unpaid | no_payment_required
	Mode              string            `json:"mode"`
	AmountTotal       int64             `json:"amount_total"`
	Currency          string            `json:"currency"`
	ClientReferenceID string            `json:"client_reference_id"`
	Customer          json.RawMessage   `json:"customer"`
	Subscription      json.RawMessage   `json:"subscription"`
	PaymentIntent     json.RawMessage   `json:"payment_intent"`
	Metadata          map[string]string `json:"metadata"`
	Created           int64             `json:"created"`
	ExpiresAt         int64             `json:"expires_at"`
	Livemode          bool              `json:"livemode"`
}

type stPaymentIntent struct {
	ID               string            `json:"id"`
	Status           string            `json:"status"`
	Amount           int64             `json:"amount"`
	AmountReceived   int64             `json:"amount_received"`
	AmountCapturable int64             `json:"amount_capturable"`
	Currency         string            `json:"currency"`
	Customer         json.RawMessage   `json:"customer"`
	LatestCharge     json.RawMessage   `json:"latest_charge"`
	Metadata         map[string]string `json:"metadata"`
	Created          int64             `json:"created"`
	Livemode         bool              `json:"livemode"`
	LastPaymentError *struct {
		Code        string `json:"code"`
		DeclineCode string `json:"decline_code"`
		Message     string `json:"message"`
	} `json:"last_payment_error"`
}

type stCharge struct {
	ID                   string            `json:"id"`
	Amount               int64             `json:"amount"`
	AmountCaptured       int64             `json:"amount_captured"`
	AmountRefunded       int64             `json:"amount_refunded"`
	Refunded             bool              `json:"refunded"`
	Disputed             bool              `json:"disputed"`
	Currency             string            `json:"currency"`
	PaymentIntent        json.RawMessage   `json:"payment_intent"`
	BalanceTransaction   json.RawMessage   `json:"balance_transaction"`
	Metadata             map[string]string `json:"metadata"`
	Created              int64             `json:"created"`
	FailureCode          string            `json:"failure_code"`
	PaymentMethodDetails *struct {
		Type string `json:"type"`
		Card *struct {
			Brand    string `json:"brand"`
			Last4    string `json:"last4"`
			ExpMonth int    `json:"exp_month"`
			ExpYear  int    `json:"exp_year"`
		} `json:"card"`
	} `json:"payment_method_details"`
}

type stBalanceTxn struct {
	ID           string          `json:"id"`
	Amount       int64           `json:"amount"`
	Fee          int64           `json:"fee"`
	Net          int64           `json:"net"`
	Currency     string          `json:"currency"`
	Type         string          `json:"type"`
	Category     string          `json:"reporting_category"`
	Source       json.RawMessage `json:"source"`
	ExchangeRate json.Number     `json:"exchange_rate"`
	Created      int64           `json:"created"`
}

type stRefund struct {
	ID            string            `json:"id"`
	Amount        int64             `json:"amount"`
	Currency      string            `json:"currency"`
	Status        string            `json:"status"` // pending | requires_action | succeeded | failed | canceled
	Reason        string            `json:"reason"`
	PaymentIntent json.RawMessage   `json:"payment_intent"`
	Charge        json.RawMessage   `json:"charge"`
	FailureReason string            `json:"failure_reason"`
	Metadata      map[string]string `json:"metadata"`
	Created       int64             `json:"created"`
}

type stPayout struct {
	ID          string `json:"id"`
	Amount      int64  `json:"amount"`
	Currency    string `json:"currency"`
	Status      string `json:"status"`
	ArrivalDate int64  `json:"arrival_date"`
	Created     int64  `json:"created"`
}

// expandable reads an expandable field: an id string, or an object whose id it returns (decoding the object
// into into when given).
func expandable(raw json.RawMessage, into any) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if raw[0] == '"' {
		var id string
		_ = json.Unmarshal(raw, &id)
		return id
	}
	var obj struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &obj)
	if into != nil {
		_ = json.Unmarshal(raw, into)
	}
	return obj.ID
}

func unix(t int64) *time.Time {
	if t <= 0 {
		return nil
	}
	u := time.Unix(t, 0).UTC()
	return &u
}

func cur(c string) string { return strings.ToUpper(c) }

func stripeMode(live bool) string {
	if live {
		return ModeLive
	}
	return ModeTest
}

// fromCharge fills captured / refunded / method / fee data from a (possibly expanded) charge.
func fromCharge(a *Attempt, ch *stCharge) {
	if ch == nil || ch.ID == "" {
		return
	}
	a.ChargeID = ch.ID
	c := cur(ch.Currency)
	a.AmountCaptured = money.New(ch.AmountCaptured, c)
	a.AmountRefunded = money.New(ch.AmountRefunded, c)
	if d := ch.PaymentMethodDetails; d != nil {
		a.PaymentMethod = &PaymentMethod{Type: d.Type}
		if d.Card != nil {
			a.PaymentMethod.Brand, a.PaymentMethod.Last4 = d.Card.Brand, d.Card.Last4
			a.PaymentMethod.ExpMonth, a.PaymentMethod.ExpYear = d.Card.ExpMonth, d.Card.ExpYear
		}
	}
	var bt stBalanceTxn
	if expandable(ch.BalanceTransaction, &bt) != "" && bt.Currency != "" {
		f := money.New(bt.Fee, cur(bt.Currency))
		a.Fee = &f
		a.Settlement = &SettlementInfo{Gross: money.New(bt.Amount, cur(bt.Currency)), Fee: f,
			Net: money.New(bt.Net, cur(bt.Currency)), ExchangeRate: bt.ExchangeRate.String()}
	}
	if ch.FailureCode != "" && a.FailureCode == "" {
		a.FailureCode = ch.FailureCode
	}
}

// piStatus maps a PaymentIntent (and its latest charge) onto the ADR-0021 states.
func piStatus(pi *stPaymentIntent, ch *stCharge) string {
	switch pi.Status {
	case "succeeded":
		switch {
		case ch != nil && ch.Disputed:
			return StatusDisputed
		case ch != nil && ch.Refunded:
			return StatusRefunded
		case ch != nil && ch.AmountRefunded > 0:
			return StatusPartiallyRefunded
		}
		return StatusCaptured
	case "requires_capture":
		return StatusAuthorised
	case "canceled":
		return StatusVoided
	}
	return StatusRequiresAction // requires_payment_method | requires_confirmation | requires_action | processing
}

func (s *stripeProvider) fromPI(pi *stPaymentIntent) Attempt {
	c := cur(pi.Currency)
	a := Attempt{Provider: NameStripe, Mode: stripeMode(pi.Livemode), ID: pi.ID, PaymentID: pi.ID,
		Reference: pi.Metadata[MetaReference], Amount: money.New(pi.Amount, c), AmountCaptured: money.Zero(c),
		AmountRefunded: money.Zero(c), NextAction: NextAction{Type: NextActionNone}, CustomerID: expandable(pi.Customer, nil),
		Metadata: maps.Clone(pi.Metadata), CreatedAt: time.Unix(pi.Created, 0).UTC()}
	var ch stCharge
	hasCharge := expandable(pi.LatestCharge, &ch) != "" && ch.ID != ""
	if hasCharge {
		fromCharge(&a, &ch)
	} else if id := expandable(pi.LatestCharge, nil); id != "" {
		a.ChargeID = id
	}
	var chp *stCharge
	if hasCharge {
		chp = &ch
	}
	a.Status = piStatus(pi, chp)
	if a.Status == StatusCaptured && a.AmountCaptured.IsZero() {
		a.AmountCaptured = money.New(pi.AmountReceived, c)
	}
	if e := pi.LastPaymentError; e != nil && a.Status == StatusRequiresAction {
		a.FailureCode, a.FailureMessage = orStr(e.DeclineCode, e.Code), e.Message
	}
	if a.Status == StatusCaptured || a.Status == StatusPartiallyRefunded || a.Status == StatusRefunded || a.Status == StatusDisputed {
		a.CapturedAt = unix(pi.Created)
		if hasCharge {
			a.CapturedAt = unix(ch.Created)
		}
	}
	return a
}

func (s *stripeProvider) fromSession(cs *stSession) Attempt {
	c := cur(cs.Currency)
	a := Attempt{Provider: NameStripe, Mode: stripeMode(cs.Livemode), ID: cs.ID, Reference: cs.ClientReferenceID,
		Amount: money.New(cs.AmountTotal, c), AmountCaptured: money.Zero(c), AmountRefunded: money.Zero(c),
		NextAction: NextAction{Type: NextActionNone}, CustomerID: expandable(cs.Customer, nil),
		SubscriptionID: expandable(cs.Subscription, nil), Metadata: maps.Clone(cs.Metadata),
		CreatedAt: time.Unix(cs.Created, 0).UTC(), ExpiresAt: unix(cs.ExpiresAt)}
	var pi stPaymentIntent
	a.PaymentID = expandable(cs.PaymentIntent, &pi)
	if pi.ID != "" && pi.Status != "" {
		p := s.fromPI(&pi)
		a.Status, a.ChargeID, a.AmountCaptured, a.AmountRefunded = p.Status, p.ChargeID, p.AmountCaptured, p.AmountRefunded
		a.PaymentMethod, a.Fee, a.Settlement, a.CapturedAt = p.PaymentMethod, p.Fee, p.Settlement, p.CapturedAt
		a.FailureCode, a.FailureMessage = p.FailureCode, p.FailureMessage
		if cs.Status == "expired" && a.Status == StatusRequiresAction {
			a.Status = StatusExpired
		}
	} else {
		switch cs.Status {
		case "expired":
			a.Status = StatusExpired
		case "complete":
			a.Status = StatusRequiresAction // async payment still processing
			if cs.PaymentStatus == "paid" || cs.PaymentStatus == "no_payment_required" {
				a.Status = StatusCaptured
				a.AmountCaptured = a.Amount
			}
			a.NothingCharged = cs.PaymentStatus == "no_payment_required" // nothing was taken (BUG-1006)
		default:
			a.Status = StatusRequiresAction
		}
	}
	if cs.Status == "open" && cs.URL != "" {
		a.NextAction = NextAction{Type: NextActionRedirect, URL: cs.URL}
	}
	return a
}

// --- payments -------------------------------------------------------------------------------------------------

func setMeta(f url.Values, prefix string, m map[string]string) {
	for _, k := range slices.Sorted(maps.Keys(m)) {
		f.Set(prefix+"["+k+"]", m[k])
	}
}

func (s *stripeProvider) account() string { return s.creds.AccountID }

// CreatePayment implements Provider: a Stripe Checkout Session in payment mode. With a connected account it is a
// DIRECT charge on the merchant's own Stripe account (Stripe-Account header) and never carries an application fee
// (D-587: Owletly takes no cut of buyer payments; payment_intent_data[application_fee_amount] is never sent).
func (s *stripeProvider) CreatePayment(ctx context.Context, req PaymentRequest) (Attempt, error) {
	if err := validatePayment(req, stripeCapabilities()); err != nil {
		return Attempt{}, err
	}
	c := strings.ToLower(req.Amount.Currency)
	f := url.Values{}
	f.Set("mode", "payment")
	f.Set("success_url", req.ReturnURL)
	f.Set("cancel_url", orStr(req.CancelURL, req.ReturnURL))
	f.Set("client_reference_id", req.Reference)
	lines := req.LineItems
	if len(lines) == 0 {
		lines = []LineItem{{Name: orStr(req.Description, "Payment "+req.Reference), Quantity: 1, UnitAmount: req.Amount}}
	}
	for i, li := range lines {
		p := fmt.Sprintf("line_items[%d]", i)
		f.Set(p+"[quantity]", strconv.FormatInt(li.Quantity, 10))
		f.Set(p+"[price_data][currency]", c)
		f.Set(p+"[price_data][unit_amount]", strconv.FormatInt(li.UnitAmount.Minor, 10))
		f.Set(p+"[price_data][product_data][name]", li.Name)
	}
	if req.CustomerID != "" {
		f.Set("customer", req.CustomerID)
	} else if req.Payer.Email != "" {
		f.Set("customer_email", req.Payer.Email)
	}
	meta := simMeta(req.TenantID, req.Owner, req.Purpose, req.Reference, req.Metadata)
	setMeta(f, "metadata", meta)
	setMeta(f, "payment_intent_data[metadata]", meta)
	if req.Description != "" {
		f.Set("payment_intent_data[description]", req.Description)
	}
	if req.CaptureMethod == CaptureManual {
		f.Set("payment_intent_data[capture_method]", "manual")
	}
	if !req.ExpiresAt.IsZero() {
		f.Set("expires_at", strconv.FormatInt(req.ExpiresAt.Unix(), 10))
	}
	var cs stSession
	if err := s.call(ctx, http.MethodPost, "/v1/checkout/sessions", f, req.IdempotencyKey, s.account(), &cs); err != nil {
		return Attempt{}, err
	}
	a := s.fromSession(&cs)
	if a.NextAction.Type != NextActionRedirect {
		return Attempt{}, ErrRejected.WithMessage("stripe returned no checkout URL")
	}
	return a, nil
}

const expandSession = "payment_intent.latest_charge.balance_transaction"

// Retrieve implements Provider: a Checkout Session (cs_) or PaymentIntent (pi_), expanded down to the balance
// transaction so fees and settlement amounts come back with it.
func (s *stripeProvider) Retrieve(ctx context.Context, id string) (Attempt, error) {
	switch {
	case strings.HasPrefix(id, "cs_"):
		var cs stSession
		if err := s.call(ctx, http.MethodGet, "/v1/checkout/sessions/"+url.PathEscape(id),
			url.Values{"expand[]": {expandSession}}, "", s.account(), &cs); err != nil {
			return Attempt{}, err
		}
		return s.fromSession(&cs), nil
	case strings.HasPrefix(id, "pi_"):
		pi, err := s.paymentIntent(ctx, id)
		if err != nil {
			return Attempt{}, err
		}
		return s.fromPI(&pi), nil
	}
	return Attempt{}, apperr.NotFound("stripe payment", id)
}

func (s *stripeProvider) paymentIntent(ctx context.Context, id string) (stPaymentIntent, error) {
	var pi stPaymentIntent
	err := s.call(ctx, http.MethodGet, "/v1/payment_intents/"+url.PathEscape(id),
		url.Values{"expand[]": {"latest_charge.balance_transaction"}}, "", s.account(), &pi)
	return pi, err
}

// resolve returns the attempt for id and its PaymentIntent id (a session must have one to capture or refund).
func (s *stripeProvider) resolve(ctx context.Context, id string) (Attempt, string, error) {
	a, err := s.Retrieve(ctx, id)
	if err != nil {
		return Attempt{}, "", err
	}
	return a, a.PaymentID, nil
}

// keepID re-labels a PaymentIntent-shaped attempt with the caller's id (a session id stays the attempt id).
func keepID(a Attempt, prev Attempt) Attempt {
	a.ID, a.Reference = prev.ID, orStr(a.Reference, prev.Reference)
	a.CustomerID, a.SubscriptionID, a.ExpiresAt = orStr(a.CustomerID, prev.CustomerID), prev.SubscriptionID, prev.ExpiresAt
	if len(a.Metadata) == 0 {
		a.Metadata = prev.Metadata
	}
	return a
}

// Capture implements Provider (full or partial capture of an authorised PaymentIntent; captured = as is).
func (s *stripeProvider) Capture(ctx context.Context, req CaptureRequest) (Attempt, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Attempt{}, err
	}
	a, pi, err := s.resolve(ctx, req.ID)
	if err != nil {
		return Attempt{}, err
	}
	switch a.Status {
	case StatusCaptured, StatusPartiallyRefunded, StatusRefunded, StatusDisputed:
		return a, nil
	case StatusAuthorised:
		if req.ConfirmOnly { // Stripe has no confirm step: a hold is only ever captured on purpose (BUG-0501)
			return a, nil
		}
	default:
		return Attempt{}, ErrInvalidState.WithMessage("payment %s is %s; only authorised payments can be captured", req.ID, a.Status)
	}
	f := url.Values{}
	if req.Amount != nil {
		if !strings.EqualFold(req.Amount.Currency, a.Amount.Currency) || req.Amount.Minor <= 0 || req.Amount.Minor > a.Amount.Minor {
			return Attempt{}, apperr.Invalid("invalid capture", apperr.Field("amount", "invalid", "1..authorised amount in the payment currency"))
		}
		f.Set("amount_to_capture", strconv.FormatInt(req.Amount.Minor, 10))
	}
	f.Add("expand[]", "latest_charge.balance_transaction")
	var out stPaymentIntent
	if err := s.call(ctx, http.MethodPost, "/v1/payment_intents/"+url.PathEscape(pi)+"/capture", f, req.IdempotencyKey, s.account(), &out); err != nil {
		return Attempt{}, err
	}
	return keepID(s.fromPI(&out), a), nil
}

// Void implements Provider: an open session is expired; an authorised PaymentIntent is canceled.
func (s *stripeProvider) Void(ctx context.Context, req VoidRequest) (Attempt, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Attempt{}, err
	}
	a, pi, err := s.resolve(ctx, req.ID)
	if err != nil {
		return Attempt{}, err
	}
	switch a.Status {
	case StatusExpired, StatusVoided:
		return a, nil
	case StatusRequiresAction, StatusCreated:
		if !strings.HasPrefix(a.ID, "cs_") {
			break
		}
		var cs stSession
		if err := s.call(ctx, http.MethodPost, "/v1/checkout/sessions/"+url.PathEscape(a.ID)+"/expire", url.Values{}, req.IdempotencyKey, s.account(), &cs); err != nil {
			return Attempt{}, err
		}
		return s.fromSession(&cs), nil
	case StatusAuthorised:
		f := url.Values{}
		switch req.Reason {
		case "duplicate", "fraudulent", "requested_by_customer", "abandoned":
			f.Set("cancellation_reason", req.Reason)
		}
		var out stPaymentIntent
		if err := s.call(ctx, http.MethodPost, "/v1/payment_intents/"+url.PathEscape(pi)+"/cancel", f, req.IdempotencyKey, s.account(), &out); err != nil {
			return Attempt{}, err
		}
		return keepID(s.fromPI(&out), a), nil
	}
	return Attempt{}, ErrInvalidState.WithMessage("payment %s is %s; it cannot be voided", req.ID, a.Status)
}

func refundStatus(st string) string {
	switch st {
	case "succeeded":
		return RefundSucceeded
	case "failed", "canceled":
		return RefundFailed
	}
	return RefundPending
}

// Refund implements Provider (POST /v1/refunds against the PaymentIntent).
func (s *stripeProvider) Refund(ctx context.Context, req RefundRequest) (Refund, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Refund{}, err
	}
	if req.Amount.Minor <= 0 {
		return Refund{}, apperr.Invalid("invalid refund", apperr.Field("amount", "invalid", "must be > 0"))
	}
	pi := req.PaymentID
	if !strings.HasPrefix(pi, "pi_") {
		a, id, err := s.resolve(ctx, req.PaymentID)
		if err != nil {
			return Refund{}, err
		}
		if id == "" {
			return Refund{}, ErrInvalidState.WithMessage("payment %s has no captured payment (%s)", req.PaymentID, a.Status)
		}
		if !strings.EqualFold(a.Amount.Currency, req.Amount.Currency) {
			return Refund{}, apperr.Invalid("invalid refund", apperr.Field("amount", "currency_mismatch", "refund in the payment currency"))
		}
		pi = id
	}
	f := url.Values{}
	f.Set("payment_intent", pi)
	f.Set("amount", strconv.FormatInt(req.Amount.Minor, 10))
	meta := maps.Clone(req.Metadata)
	switch req.Reason {
	case "duplicate", "fraudulent", "requested_by_customer":
		f.Set("reason", req.Reason)
	case "":
	default:
		if meta == nil {
			meta = map[string]string{}
		}
		meta["owletly_reason"] = truncate(req.Reason, 500)
	}
	setMeta(f, "metadata", meta)
	var r stRefund
	if err := s.call(ctx, http.MethodPost, "/v1/refunds", f, req.IdempotencyKey, s.account(), &r); err != nil {
		return Refund{}, err
	}
	return Refund{ID: r.ID, PaymentID: req.PaymentID, Amount: money.New(r.Amount, cur(r.Currency)), Status: refundStatus(r.Status),
		Reason: req.Reason, FailureCode: r.FailureReason, CreatedAt: time.Unix(r.Created, 0).UTC()}, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// --- settlements ----------------------------------------------------------------------------------------------

const stripeMaxPages = 10

// ListSettlements implements Provider: payouts created in [From, To] with their balance transactions (gross,
// fees, net in the settlement currency).
func (s *stripeProvider) ListSettlements(ctx context.Context, q SettlementQuery) ([]Settlement, error) {
	limit := q.Limit
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	f := url.Values{"limit": {strconv.Itoa(limit)}}
	if !q.From.IsZero() {
		f.Set("created[gte]", strconv.FormatInt(q.From.Unix(), 10))
	}
	if !q.To.IsZero() {
		f.Set("created[lte]", strconv.FormatInt(q.To.Unix(), 10))
	}
	var payouts stList[stPayout]
	if err := s.call(ctx, http.MethodGet, "/v1/payouts", f, "", s.account(), &payouts); err != nil {
		return nil, err
	}
	out := make([]Settlement, 0, len(payouts.Data))
	for _, po := range payouts.Data {
		st, err := s.settlement(ctx, po)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

func (s *stripeProvider) settlement(ctx context.Context, po stPayout) (Settlement, error) {
	c := cur(po.Currency)
	st := Settlement{ID: po.ID, Status: po.Status, Gross: money.Zero(c), Fees: money.Zero(c), Net: money.New(po.Amount, c),
		CreatedAt: time.Unix(po.Created, 0).UTC(), Lines: []SettlementLine{}}
	if t := unix(po.ArrivalDate); t != nil {
		st.ArrivalDate = *t
	}
	after := ""
	for page := 0; page < stripeMaxPages; page++ {
		f := url.Values{"payout": {po.ID}, "limit": {"100"}, "expand[]": {"data.source"}}
		if after != "" {
			f.Set("starting_after", after)
		}
		var txns stList[stBalanceTxn]
		if err := s.call(ctx, http.MethodGet, "/v1/balance_transactions", f, "", s.account(), &txns); err != nil {
			return Settlement{}, err
		}
		for _, bt := range txns.Data {
			after = bt.ID
			if bt.Type == "payout" {
				continue
			}
			bc := cur(bt.Currency)
			var src struct {
				PaymentIntent json.RawMessage `json:"payment_intent"`
			}
			line := SettlementLine{Type: lineType(bt), SourceID: expandable(bt.Source, &src),
				Gross: money.New(bt.Amount, bc), Fee: money.New(bt.Fee, bc), Net: money.New(bt.Net, bc)}
			line.PaymentID = expandable(src.PaymentIntent, nil)
			st.Lines = append(st.Lines, line)
			st.Gross.Minor += bt.Amount
			st.Fees.Minor += bt.Fee
		}
		if !txns.HasMore || len(txns.Data) == 0 {
			break
		}
	}
	return st, nil
}

func lineType(bt stBalanceTxn) string {
	switch {
	case bt.Type == "charge" || bt.Type == "payment":
		return LineCharge
	case bt.Type == "refund" || bt.Type == "payment_refund":
		return LineRefund
	case bt.Category == "dispute" || bt.Category == "dispute_reversal" || strings.HasPrefix(bt.Type, "dispute"):
		return LineDispute
	case strings.Contains(bt.Type, "fee"):
		return LineFee
	}
	return LineAdjustment
}
