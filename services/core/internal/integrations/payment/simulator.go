package payment

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Simulator is the deterministic, in-process, inspectable payment provider used in dev and test
// (OWLETLY_INTEGRATIONS_MODE=simulator resolves every name to it; the Hub keeps one instance per name). It moves
// no money and calls nothing outside the process.
//
// It mimics the provider it stands in for: an instance named "bkash" has bKash's capabilities (no auth/capture,
// no recurring, unsigned callbacks: its events are hints and Capture = execute is required after approval), and its
// BkashV2 view those of bKash's API v2 (Auth & Capture, Void of a hold; BUG-0501, see BkashV2);
// "stripe" has Stripe's (recurring, connected accounts, settlements); "nagad" Nagad's (manual refunds);
// "sslcommerz" SSLCommerz's (card contingency: hints only, 2.5 % fee, refunds pending until RefundStatus); any other
// name has every capability.
//
// Flow:
//
//  1. CreatePayment / CreateSubscriptionCheckout / AccountLink return a NextAction URL
//     <OWLETLY_PUBLIC_BASE_URL>/pay/sim/<token>: the checkout app renders a clearly-labelled TEST page for it,
//     reading the session through the owner's public API (Session).
//  2. The TEST page's buttons call the owner's public API, which calls Complete(token, approve|decline|cancel).
//  3. Complete changes state and DELIVERS signed webhooks (X-Owletly-Signature: t=…,v1=…, key derived from
//     OWLETLY_LINK_SECRET) to POST /hooks/<owner>/simulator through the Deliverer (the Hub posts to owletly-core
//     itself), so owners exercise the same verify → dedupe → pull path as for real providers. Without a
//     Deliverer, deliveries are recorded (Deliveries) for tests to replay.
//
// On demand (tests, ops demos): Renew (subscription renewal paid / failed / action_required), ConfirmInvoice (the
// customer authenticates a renewal on the invoice TEST page), Dispute / ResolveDispute, Payout (settlement with
// fees), CompleteOnboarding, ExpireDue, FailWith (inject errors).
//
// State lives in memory and, with SimOptions.StateDir (OWLETLY_SIM_STATE_DIR), in a file that survives restarts
// (simulator_state.go, BUG-0861): attempts captured before a restart are still retrieved, refunded and expired after
// it. Tokens are signed and self-describing too, so a session another process created (without a shared state
// directory) is re-adopted from its token (amount, owner, tenant, reference).
type Simulator struct {
	name   string
	caps   Capabilities
	clk    clock.Clock
	key    string // webhook signing key
	tokKey string // session token MAC key
	base   string // TEST page base URL
	nonce  string

	mu         simMutex // with a state file, Unlock writes what the critical section changed (simulator_state.go)
	store      simStore
	deliver    Deliverer
	seq        int
	sessions   map[string]*simSession // attempt id → session
	order      []string
	tokens     map[string]string // token → attempt id
	keys       map[string]simKeyed
	customers  map[string]*Customer
	custOrder  []string
	subs       map[string]*simSub
	subOrder   []string
	refunds    []Refund
	accounts   map[string]*simAccount
	acctOrder  []string
	oauth      map[string]simOAuthCode // Connect OAuth codes issued (stripe_oauth.go)
	invoices   map[string]*simInvoice  // provider-managed subscription invoices (Renew)
	payouts    []simPayout
	deliveries []Delivery
	failures   map[string]error
	taxRates   map[string]*simTaxRate
}

// SimOptions configure a simulator.
type SimOptions struct {
	// PublicBaseURL is where the checkout app serves the TEST page (OWLETLY_PUBLIC_BASE_URL); default the dev URL.
	PublicBaseURL string
	// Deliver posts webhooks to the owner (nil: deliveries are only recorded).
	Deliver Deliverer
	// StateDir keeps the simulator's state across restarts in <StateDir>/payment/<name>.json (simulator_state.go;
	// OWLETLY_SIM_STATE_DIR, simulator mode only, never live). "" = memory only.
	StateDir string
}

// Deliverer posts one signed simulator webhook to POST /hooks/<owner>/simulator.
type Deliverer func(ctx context.Context, owner string, body []byte, h http.Header) error

// SimOutcome is one of the outcomes the TEST page offers (Complete) below.
type SimOutcome = string

// Outcomes the TEST page offers (Complete).
const (
	OutcomeApprove SimOutcome = "approve"
	OutcomeDecline SimOutcome = "decline"
	OutcomeCancel  SimOutcome = "cancel"
)

// Renewal outcomes (Renew).
const (
	RenewPaid   = "paid"
	RenewFailed = "failed"
	// RenewActionRequired: the issuer asks the customer to authenticate the renewal (3-D Secure): like Stripe, the
	// invoice stays open with a hosted confirmation page (invoice.payment_action_required + invoice.payment_failed +
	// subscription.updated past_due) until ConfirmInvoice. Added 2026-12-03 (BUG-0567).
	RenewActionRequired = "action_required"
)

// SimKind is one of the session kinds below.
type SimKind = string

// Session kinds.
const (
	SimKindPayment      SimKind = "payment"
	SimKindSubscription SimKind = "subscription"
	SimKindOnboarding   SimKind = "onboarding"
	SimKindInvoice      SimKind = "invoice" // a renewal waiting for the customer's confirmation (3-D Secure TEST page)
	// SimKindPortal is the customer portal's TEST page (CustomerPortal): nothing to manage there in simulator mode,
	// only the way back to the return URL. Added 2026-12-12 (BUG-0492).
	SimKindPortal SimKind = "portal"
)

// Delivery statuses.
const (
	DeliveryRecorded  = "recorded" // no Deliverer configured
	DeliveryDelivered = "delivered"
	DeliveryFailed    = "failed"
)

// Simulator webhook headers.
const (
	SimSignatureHeader = ikit.SignatureHeader  // "X-Owletly-Signature": t=<unix>,v1=<hex HMAC-SHA256(key, t.body)>
	SimProviderHeader  = "X-Owletly-Simulator" // the simulated provider name (routing hint; verified via the body)
	SimEventIDHeader   = "X-Owletly-Event-Id"
)

// SimPagePath is the checkout app's TEST page route prefix.
const SimPagePath = "/pay/sim/"

// simDefaultTTL is how long a hosted session stays open when the request sets no expiry (Stripe: 24 h).
const simDefaultTTL = 24 * time.Hour

// SimulatorWebhookKey derives the simulators' webhook signing key from the hub secret (OWLETLY_LINK_SECRET), so
// the link secret itself never signs webhook bodies.
func SimulatorWebhookKey(secret string) string {
	return ikit.SignHex(secret, []byte("owletly/payment-simulator/webhook/v1"))
}

func simTokenKey(secret string) string {
	return ikit.SignHex(secret, []byte("owletly/payment-simulator/token/v1"))
}

// Delivery is one simulator webhook.
type Delivery struct {
	ID       string      `json:"id"` // = Event.ID
	Owner    string      `json:"owner"`
	Event    Event       `json:"event"`
	Body     []byte      `json:"body"`
	Header   http.Header `json:"header"`
	Status   string      `json:"status"` // DeliveryRecorded | DeliveryDelivered | DeliveryFailed
	Error    string      `json:"error,omitempty"`
	Attempts int         `json:"attempts"`
	At       time.Time   `json:"at"`
}

// SimSession is the TEST page's view of a hosted session (returned by Session and Complete).
type SimSession struct {
	Token       string       `json:"token"`
	Kind        string       `json:"kind"` // SimKind*
	Provider    string       `json:"provider"`
	Owner       string       `json:"owner"`
	TenantID    uuid.UUID    `json:"tenant_id"`
	ID          string       `json:"id"` // attempt id (payment, subscription) or account id (onboarding)
	Status      string       `json:"status"`
	Amount      money.Amount `json:"amount"`
	Description string       `json:"description,omitempty"`
	Price       *Price       `json:"price,omitempty"`
	TrialDays   int          `json:"trial_days,omitempty"`
	// RedirectURL is where the TEST page sends the payer once the session is finished ("" while open); always the way
	// back on a portal page, and the refresh URL on an expired onboarding link (BUG-0999).
	RedirectURL string    `json:"redirect_url,omitempty"`
	ReturnURL   string    `json:"return_url,omitempty"`
	CancelURL   string    `json:"cancel_url,omitempty"`
	ExpiresAt   time.Time `json:"expires_at"`
	Test        bool      `json:"test"` // always true: the page must say TEST — no money moves
	// API is the bKash API of a payment created through the BkashV2 view (BkashAPIV2; "" = the instance's own).
	API string `json:"api_version,omitempty"`
}

type simSession struct {
	at          Attempt
	kind        string
	token       string
	owner       string
	tenant      uuid.UUID
	description string
	payer       Payer
	returnURL   string
	cancelURL   string
	capture     string
	price       *Price
	taxRates    []TaxRate // subscription checkouts: applied to every invoice
	trialDays   int
	outcome     string
	disputeLost int64     // minor units lost to chargebacks (NOT in at.AmountRefunded, like Stripe's amount_refunded; BUG-0442)
	settledCap  int64     // captured minor units already paid out
	settledRef  int64     // refunded minor units already paid out (refunds proper)
	settledDisp int64     // lost-dispute minor units already paid out
	touched     time.Time // its last change (touch): the retention and an authorisation's lapse count from it (BUG-0995)
	api         string    // the bKash API the session was created on: BkashAPIV2, or "" (the instance's own; BUG-0501)
	executed    bool      // bKash v2: the approved payment was executed (an authorisation is then a hold)
}

type simSub struct {
	sub      Subscription
	owner    string
	tenant   uuid.UUID
	taxRates []TaxRate
}

type simAccount struct {
	acct   Account
	tenant uuid.UUID
	ref    string
}

type simInvoice struct {
	inv    ProviderInvoice
	sub    string
	tenant uuid.UUID
	owner  string
}

type simPayout struct {
	s      Settlement
	tenant uuid.UUID
}

type simKeyed struct {
	id          string
	fingerprint string
	err         error // a refusal stored under the key (Stripe replays a request's stored result, declines included)
}

// NewSimulator builds a simulator (the Hub does this; tests may too).
func NewSimulator(cfg ikit.Config, opts SimOptions) *Simulator {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	name := cfg.Name
	if name == "" {
		name = ikit.SimulatorName
	}
	base := strings.TrimRight(opts.PublicBaseURL, "/")
	if base == "" {
		base = config.Default().PublicBaseURL
	}
	var n [6]byte
	_, _ = rand.Read(n[:])
	s := &Simulator{
		name: name, caps: simCapabilities(name), clk: clk, key: SimulatorWebhookKey(cfg.WebhookSecret),
		tokKey: simTokenKey(cfg.WebhookSecret), base: base, nonce: hex.EncodeToString(n[:]), deliver: opts.Deliver,
		sessions: map[string]*simSession{}, tokens: map[string]string{}, keys: map[string]simKeyed{},
		customers: map[string]*Customer{}, subs: map[string]*simSub{}, accounts: map[string]*simAccount{},
		invoices: map[string]*simInvoice{}, failures: map[string]error{},
	}
	if opts.StateDir != "" {
		s.openState(opts.StateDir, cfg.Log)
	}
	return s
}

func simCapabilities(name string) Capabilities {
	switch name {
	case NameBkash:
		return bkashCapabilities()
	case NameStripe:
		return stripeCapabilities()
	case NameNagad:
		return nagadCapabilities()
	case NameSSLCommerz:
		return sslcommerzCapabilities()
	}
	return Capabilities{AuthCapture: true, Void: true, Recurring: true, ThreeDS: true, RefundPartial: true, RefundIdempotent: true,
		Settlements: true, SignedWebhooks: true, Connect: true, HostedCheckout: true, Methods: []string{"card", "bkash"}}
}

// AsSimulator returns p as *Simulator (tests, the owners' simulator endpoints).
func AsSimulator(p Provider) (*Simulator, error) {
	if v, ok := p.(simBkashV2); ok {
		return v.Simulator, nil
	}
	s, ok := p.(*Simulator)
	if !ok {
		return nil, errors.New("payment: provider is not a simulator")
	}
	return s, nil
}

// APIVersion is the bKash API the instance mimics (BkashAPIV1 for "bkash", "" for the others; its BkashV2 view:
// BkashAPIV2).
func (s *Simulator) APIVersion() string {
	if s.name == NameBkash {
		return BkashAPIV1
	}
	return ""
}

// BkashV2 returns the "bkash" simulator as bKash's API v2 (BUG-0501): the Hub hands it out for credentials with
// api_version v2. It shares the instance's sessions, TEST pages, webhooks and state file; payments created through it
// are v2 payments, and a payment's own API decides how it is captured and voided:
//
//   - approval on the TEST page: like v1, payment.authorised with NextStepCapture (approved, not executed yet);
//   - Capture of an approved payment executes it: a sale is captured (payment.succeeded); an authorisation
//     (CaptureManual) becomes a hold (payment.authorised, no next step) and the call stops there;
//   - Capture of a hold takes all of it or less (the rest goes back to the payer), once; with ConfirmOnly it is
//     returned as it is (an approval never takes the money);
//   - Capture of a payment the payer has not approved yet returns it as it is: nothing is executed (bKash executes
//     a paymentId once, whatever the result);
//   - Void releases a hold (payment.voided); a payment never executed cannot be cancelled (ErrInvalidState: it lapses
//     unexecuted), and a closed or paid one is returned as it is;
//   - a hold not captured within simAuthLapse is voided, like every authorisation (bKash's own window is unpublished).
func (s *Simulator) BkashV2() (Provider, error) {
	if s.name != NameBkash {
		return nil, fmt.Errorf("payment: the %s simulator has no bKash API v2", s.name)
	}
	return simBkashV2{s}, nil
}

// simBkashV2 is the bkash simulator as API v2 (BkashV2).
type simBkashV2 struct{ *Simulator }

func (v simBkashV2) Capabilities() Capabilities { return bkashV2Capabilities() }
func (v simBkashV2) APIVersion() string         { return BkashAPIV2 }

// CreatePayment implements Provider (a v2 payment: CaptureManual creates an authorisation).
func (v simBkashV2) CreatePayment(ctx context.Context, req PaymentRequest) (Attempt, error) {
	return v.createPayment(ctx, req, BkashAPIV2)
}

// Void implements Provider (v2: a hold is released; see BkashV2).
func (v simBkashV2) Void(ctx context.Context, req VoidRequest) (Attempt, error) {
	return v.void(ctx, req, true)
}

// sessionCaps are the capabilities a session's own API has (caller holds s.mu).
func (s *Simulator) sessionCaps(ss *simSession) Capabilities {
	if ss.api == BkashAPIV2 {
		return bkashV2Capabilities()
	}
	return s.caps
}

// Name implements Provider.
func (s *Simulator) Name() string { return s.name }

// Mode implements Provider.
func (s *Simulator) Mode() string { return ModeSimulator }

// Capabilities implements Provider.
func (s *Simulator) Capabilities() Capabilities { return s.caps }

// SetDeliverer replaces the webhook deliverer (nil: record only).
func (s *Simulator) SetDeliverer(d Deliverer) {
	s.mu.memLock()
	s.deliver = d
	s.mu.memUnlock()
}

// FailWith makes op fail with err until cleared with nil. Ops: create, retrieve, capture, void, refund,
// refund_status, settlements, customer, subscription, subscription_update, subscription_resume, portal, account,
// complete.
func (s *Simulator) FailWith(op string, err error) {
	s.mu.memLock()
	defer s.mu.memUnlock()
	if err == nil {
		delete(s.failures, op)
		return
	}
	s.failures[op] = err
}

func (s *Simulator) failure(op string) error { return s.failures[op] } // caller holds s.mu

// --- ids, tokens, events -------------------------------------------------------------------------------------

func (s *Simulator) id(prefix, seed string) string {
	sum := sha256.Sum256([]byte(s.name + "|" + seed))
	return prefix + "_" + hex.EncodeToString(sum[:12])
}

func (s *Simulator) nextID(prefix string) string { // caller holds s.mu
	s.seq++
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d", s.name, s.nonce, s.clk.Now().UnixNano(), s.seq)))
	return prefix + "_" + hex.EncodeToString(sum[:12])
}

// keyed implements idempotency: the same key returns the same object; a different request → conflict.
func (s *Simulator) keyed(op, key, fingerprint string) (string, bool, error) { // caller holds s.mu
	k, ok := s.keys[op+"|"+key]
	if !ok {
		return "", false, nil
	}
	if k.fingerprint != fingerprint {
		return "", true, ErrIdempotencyConflict
	}
	return k.id, true, nil
}

type simClaims struct {
	V int       `json:"v"`
	P string    `json:"p"`           // provider (simulator instance name)
	K string    `json:"k"`           // kind
	O string    `json:"o"`           // owner
	T uuid.UUID `json:"t"`           // tenant
	I string    `json:"i"`           // attempt or account id
	A int64     `json:"a,omitempty"` // amount minor
	C string    `json:"c,omitempty"` // currency
	R string    `json:"r,omitempty"` // reference
	U string    `json:"u,omitempty"` // customer (subscription)
	N string    `json:"n,omitempty"` // interval (subscription)
	L string    `json:"l,omitempty"` // return URL (portal: signed, so the page is no open redirect; onboarding: the refresh URL)
	X string    `json:"x,omitempty"` // bKash API version of a payment (BkashAPIV2; "" = the instance's own; BUG-0501)
	M string    `json:"m,omitempty"` // capture method of a payment when manual (an adopted hold is never captured on approval)
	E int64     `json:"e"`           // expiry (unix)
}

// expired reports whether a token's own expiry (claim E) has passed. The stateless kinds (the portal, an onboarding
// link) have nothing else to expire them; payment, subscription and invoice pages keep their expiry in their session
// (BUG-0999: the portal and onboarding links worked forever).
func (c simClaims) expired(now time.Time) bool { return c.E > 0 && !now.Before(time.Unix(c.E, 0)) }

// simMaxToken is the longest TEST page token (the checkout app's /pay/sim/<token> route and the public API take as
// much).
const simMaxToken = 2048

func signToken(key string, c simClaims) string {
	b, _ := json.Marshal(c)
	payload := base64.RawURLEncoding.EncodeToString(b)
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(payload))
	return "sim_" + payload + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:16])
}

func parseToken(key, token string) (simClaims, error) {
	notFound := apperr.NotFound("simulator session", nil)
	rest, ok := strings.CutPrefix(token, "sim_")
	if !ok || len(token) > simMaxToken {
		return simClaims{}, notFound
	}
	payload, sig, ok := strings.Cut(rest, ".")
	if !ok {
		return simClaims{}, notFound
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return simClaims{}, notFound
	}
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(payload))
	if !hmac.Equal(got, m.Sum(nil)[:16]) {
		return simClaims{}, notFound
	}
	b, err := base64.RawURLEncoding.DecodeString(payload)
	var c simClaims
	if err != nil || json.Unmarshal(b, &c) != nil || c.V != 1 || c.I == "" {
		return simClaims{}, notFound
	}
	return c, nil
}

// SimTokenInfo is what a TEST page token says (verified).
type SimTokenInfo struct {
	Provider  string    `json:"provider"` // the simulator instance: Hub.Payment(Provider, nil)
	Kind      string    `json:"kind"`
	Owner     string    `json:"owner"`
	TenantID  uuid.UUID `json:"tenant_id"`
	ID        string    `json:"id"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ParseSimToken verifies a TEST page token with the hub secret (OWLETLY_LINK_SECRET) and says which simulator
// instance and tenant it belongs to. Forged or unknown tokens are a 404.
func ParseSimToken(secret, token string) (SimTokenInfo, error) {
	c, err := parseToken(simTokenKey(secret), token)
	if err != nil {
		return SimTokenInfo{}, err
	}
	return SimTokenInfo{Provider: c.P, Kind: c.K, Owner: c.O, TenantID: c.T, ID: c.I, ExpiresAt: time.Unix(c.E, 0).UTC()}, nil
}

func (s *Simulator) pageURL(token string) string { return s.base + SimPagePath + token }

func (s *Simulator) event(typ string, ss *simSession) Event { // caller holds s.mu
	a := ss.at
	ev := Event{
		ID: s.nextID("simevt"), Type: typ, ProviderType: "simulator." + typ, Provider: s.name, Mode: ModeSimulator,
		CreatedAt: s.clk.Now(), TenantID: ss.tenant, Owner: ss.owner, Reference: a.Reference, AttemptID: a.ID,
		PaymentID: a.PaymentID, ChargeID: a.ChargeID, CustomerID: a.CustomerID, SubscriptionID: a.SubscriptionID,
		Status: a.Status, FailureCode: a.FailureCode, Metadata: maps.Clone(a.Metadata),
	}
	amt := a.Amount
	switch typ {
	case EventPaymentSucceeded:
		amt = a.AmountCaptured
	case EventPaymentRefunded:
		amt = a.AmountRefunded
	}
	ev.Amount = &amt
	return ev
}

func (s *Simulator) subEvent(typ string, ss *simSub) Event { // caller holds s.mu
	sub := cloneSub(ss.sub)
	ev := Event{
		ID: s.nextID("simevt"), Type: typ, ProviderType: "simulator." + typ, Provider: s.name, Mode: ModeSimulator,
		CreatedAt: s.clk.Now(), TenantID: ss.tenant, Owner: ss.owner, Reference: ss.sub.Metadata[MetaReference],
		CustomerID: sub.CustomerID, SubscriptionID: sub.ID, InvoiceID: sub.LatestInvoiceID, Status: sub.Status,
		Subscription: &sub, Metadata: maps.Clone(sub.Metadata),
	}
	if sub.Price != nil {
		a := sub.Price.Amount
		ev.Amount = &a
	}
	return ev
}

// invoiceEvent is subEvent for an invoice of the subscription: the amount is the invoice total with the
// subscription's tax rates applied (like Stripe), and the tax is reported (caller holds s.mu).
func (s *Simulator) invoiceEvent(typ string, ss *simSub) Event {
	ev := s.subEvent(typ, ss)
	if ss.sub.Price != nil && len(ss.taxRates) > 0 {
		total, tax := simInvoiceTax(ss.sub.Price.Amount, ss.taxRates)
		ev.Amount, ev.InvoiceTax = &total, tax
	}
	return ev
}

// queue records deliveries; the caller (holding s.mu) flushes them after unlocking.
func (s *Simulator) queue(owner string, evs ...Event) []int { // caller holds s.mu
	if owner == "" {
		owner = OwnerPayments
	}
	var idx []int
	for _, ev := range evs {
		if !s.caps.SignedWebhooks && ev.NextStep == "" {
			ev.NextStep = NextStepRetrieve
		}
		body, _ := json.Marshal(ev)
		s.deliveries = append(s.deliveries, Delivery{ID: ev.ID, Owner: owner, Event: ev, Body: body,
			Header: s.signedHeader(ev.ID, body), Status: DeliveryRecorded, At: s.clk.Now()})
		idx = append(idx, len(s.deliveries)-1)
	}
	return idx
}

func (s *Simulator) signedHeader(eventID string, body []byte) http.Header {
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set(SimSignatureHeader, SignTimestamped(s.key, s.clk.Now(), body))
	h.Set(SimProviderHeader, s.name)
	h.Set(SimEventIDHeader, eventID)
	return h
}

// flush delivers queued webhooks outside the lock (a Deliverer may call back into the simulator).
func (s *Simulator) flush(ctx context.Context, idx []int) {
	s.mu.memLock()
	d := s.deliver
	s.mu.memUnlock()
	if d == nil {
		return
	}
	for _, i := range idx {
		s.mu.memLock()
		del := s.deliveries[i]
		s.mu.memUnlock()
		err := d(ctx, del.Owner, del.Body, del.Header.Clone())
		s.mu.memLock()
		s.deliveries[i].Attempts++
		s.deliveries[i].Status, s.deliveries[i].Error = DeliveryDelivered, ""
		if err != nil {
			s.deliveries[i].Status, s.deliveries[i].Error = DeliveryFailed, err.Error()
		}
		s.mu.memUnlock()
	}
}

// Deliveries lists every webhook the simulator produced, oldest first.
func (s *Simulator) Deliveries() []Delivery {
	s.mu.memLock()
	defer s.mu.memUnlock()
	out := make([]Delivery, len(s.deliveries))
	for i, d := range s.deliveries {
		d.Header = d.Header.Clone()
		d.Body = bytes.Clone(d.Body)
		out[i] = d
	}
	return out
}

// Redeliver re-signs (fresh timestamp) and re-sends a delivery through the Deliverer.
func (s *Simulator) Redeliver(ctx context.Context, eventID string) error {
	s.mu.memLock()
	i := -1
	for j := range s.deliveries {
		if s.deliveries[j].ID == eventID {
			i = j
		}
	}
	if i < 0 {
		s.mu.memUnlock()
		return apperr.NotFound("simulator delivery", eventID)
	}
	if s.deliver == nil {
		s.mu.memUnlock()
		return apperr.Unprocessable("no_deliverer", "the simulator has no webhook deliverer")
	}
	s.deliveries[i].Header = s.signedHeader(eventID, s.deliveries[i].Body)
	s.mu.memUnlock()
	s.flush(ctx, []int{i})
	s.mu.memLock()
	defer s.mu.memUnlock()
	if s.deliveries[i].Status == DeliveryFailed {
		return ikit.Unavailable("simulator delivery", errors.New(s.deliveries[i].Error))
	}
	return nil
}

// --- helpers -------------------------------------------------------------------------------------------------

func cloneAttempt(a Attempt) Attempt {
	a.Metadata = maps.Clone(a.Metadata)
	if a.PaymentMethod != nil {
		pm := *a.PaymentMethod
		a.PaymentMethod = &pm
	}
	if a.Fee != nil {
		f := *a.Fee
		a.Fee = &f
	}
	if a.Settlement != nil {
		st := *a.Settlement
		a.Settlement = &st
	}
	return a
}

func cloneSub(s Subscription) Subscription {
	s.Metadata = maps.Clone(s.Metadata)
	if s.Price != nil {
		p := *s.Price
		s.Price = &p
	}
	return s
}

func cloneAccount(a Account) Account {
	a.CurrentlyDue = append([]string(nil), a.CurrentlyDue...)
	if a.Controller != nil {
		c := *a.Controller
		a.Controller = &c
	}
	return a
}

func cloneProviderInvoice(i ProviderInvoice) ProviderInvoice {
	i.Metadata = maps.Clone(i.Metadata)
	if i.AmountDue != nil {
		a := *i.AmountDue
		i.AmountDue = &a
	}
	return i
}

func cloneSettlement(s Settlement) Settlement {
	s.Lines = append([]SettlementLine(nil), s.Lines...)
	return s
}

func ptrTime(t time.Time) *time.Time { return &t }

func orStr(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}
