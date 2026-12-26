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
	"net/url"
	"slices"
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

// --- sessions ------------------------------------------------------------------------------------------------

func (s *Simulator) lookup(id string) (*simSession, bool) { // caller holds s.mu; id or token
	if ss, ok := s.sessions[id]; ok {
		return ss, true
	}
	if aid, ok := s.tokens[id]; ok {
		return s.sessions[aid], true
	}
	if strings.HasPrefix(id, "sim_") {
		if c, err := parseToken(s.tokKey, id); err == nil && c.P == s.name && (c.K == SimKindPayment || c.K == SimKindSubscription) && s.adoptable(c) {
			return s.adopt(id, c), true
		}
	}
	return nil, false
}

// adopt re-creates a session from its token (another process or a restart created it).
func (s *Simulator) adopt(token string, c simClaims) *simSession { // caller holds s.mu
	if ss, ok := s.sessions[c.I]; ok {
		return ss
	}
	exp := time.Unix(c.E, 0).UTC()
	ss := &simSession{kind: c.K, token: token, owner: c.O, tenant: c.T, returnURL: "", capture: orStr(c.M, CaptureAutomatic), api: c.X,
		at: Attempt{Provider: s.name, Mode: ModeSimulator, ID: c.I, Reference: c.R, Status: StatusRequiresAction,
			Amount: money.New(c.A, c.C), AmountCaptured: money.Zero(c.C), AmountRefunded: money.Zero(c.C),
			NextAction: NextAction{Type: NextActionRedirect, URL: s.pageURL(token)}, CustomerID: c.U,
			Metadata: simMeta(c.T, c.O, "", c.R, nil), CreatedAt: s.clk.Now(), ExpiresAt: &exp}}
	if c.K == SimKindPayment {
		ss.at.PaymentID = c.I
	}
	if c.K == SimKindSubscription {
		ss.price = &Price{Amount: money.New(c.A, c.C), Interval: orStr(c.N, IntervalMonth), IntervalCount: 1}
	}
	s.sessions[c.I] = ss
	s.tokens[token] = c.I
	s.order = append(s.order, c.I)
	s.changed() // the TEST page and Retrieve only read otherwise (rLock)
	return ss
}

func (s *Simulator) view(ss *simSession) SimSession { // caller holds s.mu
	v := SimSession{Token: ss.token, Kind: ss.kind, Provider: s.name, Owner: ss.owner, TenantID: ss.tenant, ID: ss.at.ID,
		Status: ss.at.Status, Amount: ss.at.Amount, Description: ss.description, TrialDays: ss.trialDays,
		ReturnURL: ss.returnURL, CancelURL: ss.cancelURL, Test: true, API: ss.api}
	if ss.price != nil {
		p := *ss.price
		v.Price = &p
	}
	if ss.at.ExpiresAt != nil {
		v.ExpiresAt = *ss.at.ExpiresAt
	}
	if ss.outcome != "" || ss.at.Status == StatusExpired {
		v.RedirectURL = s.redirectFor(ss)
	}
	return v
}

// redirectFor mimics the provider: bKash calls its callback with ?paymentID=&status=; Nagad sends the payer to its
// callback URL with ?payment_ref_id=&status=Success|Aborted whatever the outcome; hosted card pages go to the success
// URL (with {CHECKOUT_SESSION_ID} filled in) or the cancel URL.
func (s *Simulator) redirectFor(ss *simSession) string {
	if s.name == NameNagad && ss.returnURL != "" && ss.kind != SimKindSubscription {
		st := "Aborted"
		if ss.outcome == OutcomeApprove {
			st = "Success"
		}
		u, err := url.Parse(ss.returnURL)
		if err != nil {
			return ss.returnURL
		}
		q := u.Query()
		q.Set("payment_ref_id", ss.at.ID)
		q.Set("status", st)
		u.RawQuery = q.Encode()
		return u.String()
	}
	if s.caps.ConfirmRequired && ss.returnURL != "" {
		st := map[string]string{OutcomeApprove: "success", OutcomeDecline: "failure", OutcomeCancel: "cancel"}[ss.outcome]
		if st == "" {
			st = "failure"
		}
		u, err := url.Parse(ss.returnURL)
		if err != nil {
			return ss.returnURL
		}
		q := u.Query()
		q.Set("paymentID", ss.at.ID)
		q.Set("status", st)
		u.RawQuery = q.Encode()
		return u.String()
	}
	if ss.outcome == OutcomeApprove {
		return strings.ReplaceAll(ss.returnURL, "{CHECKOUT_SESSION_ID}", ss.at.ID)
	}
	return orStr(ss.cancelURL, ss.returnURL)
}

// Session returns the TEST page's view of a token (adopting it if this process does not know it).
func (s *Simulator) Session(token string) (SimSession, error) {
	c, err := parseToken(s.tokKey, token)
	if err != nil || c.P != s.name {
		return SimSession{}, apperr.NotFound("simulator session", nil)
	}
	s.mu.rLock()
	defer s.mu.rUnlock()
	if c.K == SimKindOnboarding {
		a, ok := s.accounts[c.I]
		if !ok {
			return SimSession{}, apperr.NotFound("simulator session", nil)
		}
		v := SimSession{Token: token, Kind: c.K, Provider: s.name, Owner: c.O, TenantID: c.T, ID: c.I, Status: "pending",
			ExpiresAt: time.Unix(c.E, 0).UTC(), Test: true}
		switch {
		case a.acct.ChargesEnabled:
			v.Status = "enabled"
		case c.expired(s.clk.Now()):
			// like a Stripe account link past its expiry: nothing to finish here, only the way to a new link (the refresh
			// URL the link was made with; BUG-0999)
			v.Status, v.ReturnURL, v.RedirectURL = StatusExpired, c.L, c.L
		}
		return v, nil
	}
	if c.K == SimKindPortal { // nothing to show but the way back (no state: the token says it all)
		st := "open"
		if c.expired(s.clk.Now()) { // past simPortalTTL: expired, still with the way back (BUG-0999)
			st = StatusExpired
		}
		return SimSession{Token: token, Kind: c.K, Provider: s.name, Owner: c.O, TenantID: c.T, ID: c.I, Status: st,
			Description: "Manage your subscription (TEST)", ReturnURL: c.L, RedirectURL: c.L, ExpiresAt: time.Unix(c.E, 0).UTC(), Test: true}, nil
	}
	if c.K == SimKindInvoice {
		si, ok := s.invoices[c.I]
		if !ok {
			return SimSession{}, apperr.NotFound("simulator session", nil)
		}
		v := SimSession{Token: token, Kind: c.K, Provider: s.name, Owner: c.O, TenantID: c.T, ID: c.I, Status: StatusRequiresAction,
			Description: "Confirm the card payment of your subscription renewal (3-D Secure)", ExpiresAt: time.Unix(c.E, 0).UTC(), Test: true}
		if si.inv.Status != "open" || !si.inv.ActionRequired {
			v.Status = si.inv.Status
		}
		if si.inv.AmountDue != nil {
			v.Amount = *si.inv.AmountDue
		}
		return v, nil
	}
	ss, ok := s.lookup(token)
	if !ok { // a kind without a hosted session (none today; never a nil session)
		return SimSession{}, apperr.NotFound("simulator session", nil)
	}
	return s.view(ss), nil
}

// Sessions lists hosted sessions (oldest first).
func (s *Simulator) Sessions() []SimSession {
	s.mu.rLock()
	defer s.mu.rUnlock()
	out := make([]SimSession, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, s.view(s.sessions[id]))
	}
	return out
}

// Attempts lists attempts (oldest first).
func (s *Simulator) Attempts() []Attempt {
	s.mu.rLock()
	defer s.mu.rUnlock()
	out := make([]Attempt, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, cloneAttempt(s.sessions[id].at))
	}
	return out
}

// Complete finishes a hosted session with the payer's choice on the TEST page (approve | decline | cancel) and
// delivers the resulting webhooks. Finishing an already-finished session returns it unchanged (no events).
func (s *Simulator) Complete(ctx context.Context, token, outcome string) (SimSession, error) {
	switch outcome {
	case OutcomeApprove, OutcomeDecline, OutcomeCancel:
	default:
		return SimSession{}, apperr.Invalid("invalid outcome", apperr.Field("outcome", "invalid", "approve | decline | cancel"))
	}
	c, err := parseToken(s.tokKey, token)
	if err != nil || c.P != s.name {
		return SimSession{}, apperr.NotFound("simulator session", nil)
	}
	if c.K == SimKindOnboarding {
		if outcome != OutcomeApprove || c.expired(s.clk.Now()) { // an expired link finishes nothing (BUG-0999)
			return s.Session(token)
		}
		if _, err := s.CompleteOnboarding(ctx, c.I); err != nil {
			return SimSession{}, err
		}
		return s.Session(token)
	}
	if c.K == SimKindInvoice {
		if outcome == OutcomeApprove {
			if _, err := s.ConfirmInvoice(ctx, c.I); err != nil {
				return SimSession{}, err
			}
		}
		return s.Session(token)
	}
	if c.K == SimKindPortal { // nothing to finish: the page only goes back (open or expired)
		return s.Session(token)
	}
	s.mu.Lock()
	if err := s.failure("complete"); err != nil {
		s.mu.Unlock()
		return SimSession{}, err
	}
	ss, ok := s.lookup(token)
	if !ok {
		s.mu.Unlock()
		return SimSession{}, apperr.NotFound("simulator session", nil)
	}
	var pending []int
	if ev := s.expireIfDue(ss); ev != "" {
		pending = s.queue(ss.owner, s.event(ev, ss))
	} else if ss.at.Status == StatusRequiresAction || ss.at.Status == StatusCreated {
		pending = s.finish(ss, outcome)
	}
	v := s.view(ss)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return v, nil
}

// expireIfDue applies what time did to a session: an open one past its expiry expires (payment.expired); an
// authorisation not captured within simAuthLapse is voided (payment.voided), like Stripe cancelling an uncaptured
// PaymentIntent after 7 days and bKash releasing an uncaptured hold (BUG-0995). It returns the event to deliver, ""
// when nothing changed (caller holds s.mu).
func (s *Simulator) expireIfDue(ss *simSession) string {
	open := ss.at.Status == StatusRequiresAction || ss.at.Status == StatusCreated
	switch {
	case open && ss.at.ExpiresAt != nil && !s.clk.Now().Before(*ss.at.ExpiresAt):
		ss.at.Status = StatusExpired
		ss.at.NextAction = NextAction{Type: NextActionNone}
	case ss.at.Status == StatusAuthorised && s.lapsed(ss):
		ss.at.Status = StatusVoided
		ss.at.NextAction = NextAction{Type: NextActionNone}
	default:
		return ""
	}
	s.touch(ss)
	s.changed() // Retrieve and the TEST page only read otherwise (rLock)
	if ss.at.Status == StatusVoided {
		return EventPaymentVoided
	}
	return EventPaymentExpired
}

func (s *Simulator) method(ss *simSession) *PaymentMethod {
	if slices.Contains(s.caps.Methods, "card") {
		return &PaymentMethod{Type: "card", Brand: "visa", Last4: "4242", ExpMonth: 12, ExpYear: s.clk.Now().Year() + 3}
	}
	typ := "bkash"
	if len(s.caps.Methods) > 0 {
		typ = s.caps.Methods[0] // the wallet the simulator mimics (bkash, nagad)
	}
	return &PaymentMethod{Type: typ, Last4: last4Digits(ss.payer.Phone)}
}

// fee is the simulated provider fee: card 2.9 % + 30 minor units, bKash 1.5 %, SSLCommerz 2.5 % (its published
// standard rate), banker's rounding.
func (s *Simulator) fee(a money.Amount) money.Amount {
	if s.name == NameBkash || s.name == NameNagad {
		f, _ := a.Percent(150)
		return f
	}
	if s.name == NameSSLCommerz {
		f, _ := a.Percent(250)
		return f
	}
	f, _ := a.Percent(290)
	return money.New(f.Minor+30, a.Currency)
}

func (s *Simulator) capture(ss *simSession, amt money.Amount) { // caller holds s.mu
	now := s.clk.Now()
	ss.at.Status = StatusCaptured
	ss.at.AmountCaptured = amt
	ss.at.CapturedAt = &now
	ss.touched = now
	ss.at.ChargeID = s.id("simch", ss.at.ID)
	f := s.fee(amt)
	ss.at.Fee = &f
	ss.at.NextAction = NextAction{Type: NextActionNone}
}

// finish applies the payer's choice (caller holds s.mu).
func (s *Simulator) finish(ss *simSession, outcome string) []int {
	ss.outcome = outcome
	ss.at.NextAction = NextAction{Type: NextActionNone}
	switch outcome {
	case OutcomeDecline, OutcomeCancel:
		ss.at.Status = StatusFailed
		ss.at.FailureCode = "customer_cancelled"
		ss.at.FailureMessage = "the payer cancelled on the TEST page"
		if outcome == OutcomeDecline {
			ss.at.FailureCode, ss.at.FailureMessage = "card_declined", "the TEST payment was declined"
			if !slices.Contains(s.caps.Methods, "card") {
				ss.at.FailureCode, ss.at.FailureMessage = "insufficient_balance", "the TEST wallet has insufficient balance"
			}
		}
		s.touch(ss)
		return s.queue(ss.owner, s.event(EventPaymentFailed, ss))
	}
	ss.at.PaymentMethod = s.method(ss)
	if ss.kind == SimKindSubscription {
		return s.startSubscription(ss)
	}
	if s.caps.ConfirmRequired || ss.capture == CaptureManual {
		ss.at.Status = StatusAuthorised
		s.touch(ss) // the lapse counts from here (expireIfDue)
		ev := s.event(EventPaymentAuthorised, ss)
		if s.caps.ConfirmRequired {
			ev.NextStep = NextStepCapture
		}
		return s.queue(ss.owner, ev)
	}
	s.capture(ss, ss.at.Amount)
	return s.queue(ss.owner, s.event(EventPaymentSucceeded, ss))
}

// ExpireDue expires every open session past its expiry and voids every authorisation past simAuthLapse, and delivers
// payment.expired or payment.voided for each.
func (s *Simulator) ExpireDue(ctx context.Context) int {
	s.mu.Lock()
	var pending []int
	for _, id := range s.order {
		ss := s.sessions[id]
		if ev := s.expireIfDue(ss); ev != "" {
			pending = append(pending, s.queue(ss.owner, s.event(ev, ss))...)
		}
	}
	s.mu.Unlock()
	s.flush(ctx, pending)
	return len(pending)
}

// --- Provider: payments --------------------------------------------------------------------------------------

func validURL(field, raw string, required bool) error {
	if raw == "" && !required {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return apperr.Invalid("invalid payment request", apperr.Field(field, "invalid_url", "an absolute http(s) URL is required"))
	}
	return nil
}

// validatePayment checks a PaymentRequest against a provider's capabilities (shared by every adapter).
func validatePayment(req PaymentRequest, caps Capabilities) error {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return err
	}
	var fes []apperr.FieldError
	if req.Amount.Minor <= 0 {
		fes = append(fes, apperr.Field("amount", "invalid", "must be > 0"))
	}
	if strings.TrimSpace(req.Reference) == "" || len(req.Reference) > 200 {
		fes = append(fes, apperr.Field("reference", "required", "Owletly's reference (1-200 chars) is required"))
	}
	if req.CaptureMethod != "" && req.CaptureMethod != CaptureAutomatic && req.CaptureMethod != CaptureManual {
		fes = append(fes, apperr.Field("capture_method", "invalid", "automatic | manual"))
	}
	if len(req.LineItems) > 0 {
		sum := int64(0)
		for _, li := range req.LineItems {
			if li.Quantity <= 0 || li.UnitAmount.Minor <= 0 || !strings.EqualFold(li.UnitAmount.Currency, req.Amount.Currency) || strings.TrimSpace(li.Name) == "" {
				fes = append(fes, apperr.Field("line_items", "invalid", "each line needs a name, quantity > 0 and a positive unit amount in the payment currency"))
				break
			}
			sum += li.Quantity * li.UnitAmount.Minor
		}
		if sum != req.Amount.Minor {
			fes = append(fes, apperr.Field("line_items", "amount_mismatch", "line items must sum to amount"))
		}
	}
	if err := validURL("return_url", req.ReturnURL, true); err != nil {
		fes = append(fes, apperr.From(err).Fields...)
	}
	if err := validURL("cancel_url", req.CancelURL, false); err != nil {
		fes = append(fes, apperr.From(err).Fields...)
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid payment request", fes...)
	}
	if !caps.SupportsCurrency(req.Amount.Currency) {
		return ErrCurrencyUnsupported.WithMessage("currency %s is not supported", req.Amount.Currency)
	}
	if req.CaptureMethod == CaptureManual && !caps.AuthCapture {
		return ErrNotSupported.WithMessage("this provider cannot authorise without capturing")
	}
	return nil
}

func simMeta(tenant uuid.UUID, owner, purpose, ref string, extra map[string]string) map[string]string {
	m := maps.Clone(extra)
	if m == nil {
		m = map[string]string{}
	}
	if tenant != uuid.Nil {
		m[MetaTenant] = tenant.String()
	}
	set := func(k, v string) {
		if v != "" {
			m[k] = v
		}
	}
	set(MetaOwner, owner)
	set(MetaPurpose, purpose)
	set(MetaReference, ref)
	return m
}

// CreatePayment implements Provider.
func (s *Simulator) CreatePayment(ctx context.Context, req PaymentRequest) (Attempt, error) {
	return s.createPayment(ctx, req, "")
}

// createPayment creates a payment on the given bKash API (BkashAPIV2 through the BkashV2 view, "" otherwise).
func (s *Simulator) createPayment(_ context.Context, req PaymentRequest, api string) (Attempt, error) {
	caps := s.caps
	if api == BkashAPIV2 {
		caps = bkashV2Capabilities()
	}
	if err := validatePayment(req, caps); err != nil {
		return Attempt{}, err
	}
	if s.name == NameSSLCommerz { // like SSLCommerz: 10.00 – 500,000.00 BDT per transaction
		if err := sslAmountInRange(req.Amount.Minor); err != nil {
			return Attempt{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failure("create"); err != nil {
		return Attempt{}, err
	}
	fp := fmt.Sprintf("%s|%d|%s|%s|%s|%s", req.TenantID, req.Amount.Minor, strings.ToUpper(req.Amount.Currency), req.Reference, req.Purpose, req.Owner)
	if id, found, err := s.keyed("pay", req.IdempotencyKey, fp); err != nil {
		return Attempt{}, err
	} else if found {
		return cloneAttempt(s.sessions[id].at), nil
	}
	now := s.clk.Now()
	exp := now.Add(simDefaultTTL)
	if !req.ExpiresAt.IsZero() {
		exp = req.ExpiresAt.UTC()
	}
	id := s.id("simpay", req.IdempotencyKey)
	cur := strings.ToUpper(req.Amount.Currency)
	owner := orStr(req.Owner, OwnerPayments)
	capture := orStr(req.CaptureMethod, CaptureAutomatic)
	claims := simClaims{V: 1, P: s.name, K: SimKindPayment, O: owner, T: req.TenantID, I: id, A: req.Amount.Minor, C: cur,
		R: req.Reference, X: api, E: exp.Unix()}
	if capture == CaptureManual {
		claims.M = CaptureManual
	}
	tok := signToken(s.tokKey, claims)
	ss := &simSession{kind: SimKindPayment, token: tok, owner: owner, tenant: req.TenantID, description: req.Description,
		payer: req.Payer, returnURL: req.ReturnURL, cancelURL: req.CancelURL, capture: capture, api: api,
		at: Attempt{Provider: s.name, Mode: ModeSimulator, ID: id, PaymentID: id, Reference: req.Reference,
			Status: StatusRequiresAction, Amount: money.New(req.Amount.Minor, cur), AmountCaptured: money.Zero(cur),
			AmountRefunded: money.Zero(cur), NextAction: NextAction{Type: NextActionRedirect, URL: s.pageURL(tok)},
			CustomerID: req.CustomerID, Metadata: simMeta(req.TenantID, owner, req.Purpose, req.Reference, req.Metadata),
			CreatedAt: now, ExpiresAt: &exp}}
	s.sessions[id] = ss
	s.tokens[tok] = id
	s.order = append(s.order, id)
	s.keys["pay|"+req.IdempotencyKey] = simKeyed{id: id, fingerprint: fp}
	return cloneAttempt(ss.at), nil
}

// Retrieve implements Provider (by attempt id or TEST page token). An open session past its expiry is expired
// here (and payment.expired delivered).
func (s *Simulator) Retrieve(ctx context.Context, id string) (Attempt, error) {
	s.mu.rLock()
	if err := s.failure("retrieve"); err != nil {
		s.mu.rUnlock()
		return Attempt{}, err
	}
	ss, ok := s.lookup(id)
	if !ok {
		s.mu.rUnlock()
		return Attempt{}, apperr.NotFound("payment", id)
	}
	var pending []int
	if ev := s.expireIfDue(ss); ev != "" {
		pending = s.queue(ss.owner, s.event(ev, ss))
	}
	out := cloneAttempt(ss.at)
	s.mu.rUnlock()
	s.flush(ctx, pending)
	return out, nil
}

// Capture implements Provider.
func (s *Simulator) Capture(ctx context.Context, req CaptureRequest) (Attempt, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Attempt{}, err
	}
	s.mu.Lock()
	if err := s.failure("capture"); err != nil {
		s.mu.Unlock()
		return Attempt{}, err
	}
	ss, ok := s.lookup(req.ID)
	if !ok {
		s.mu.Unlock()
		return Attempt{}, apperr.NotFound("payment", req.ID)
	}
	var pending []int
	if ev := s.expireIfDue(ss); ev != "" { // a lapsed authorisation can no longer be captured (BUG-0995)
		pending = s.queue(ss.owner, s.event(ev, ss))
	}
	switch ss.at.Status {
	case StatusCaptured, StatusPartiallyRefunded, StatusRefunded, StatusDisputed:
		// idempotent
	case StatusRequiresAction, StatusCreated:
		if ss.api != BkashAPIV2 {
			id, status := ss.at.ID, ss.at.Status
			s.mu.Unlock()
			s.flush(ctx, pending)
			return Attempt{}, ErrInvalidState.WithMessage("payment %s is %s; only authorised payments can be captured", id, status)
		}
		// bKash v2: the payer has not approved it; it is never executed (bKash executes a paymentId once), only returned
	case StatusAuthorised:
		if ss.api == BkashAPIV2 && !ss.executed { // bKash v2 execute (BkashV2): a sale is captured, an authorisation held
			ss.executed = true
			if ss.capture == CaptureManual {
				s.touch(ss) // the hold's lapse counts from here
				pending = append(pending, s.queue(ss.owner, s.event(EventPaymentAuthorised, ss))...)
				break
			}
			s.capture(ss, ss.at.Amount)
			pending = append(pending, s.queue(ss.owner, s.event(EventPaymentSucceeded, ss))...)
			break
		}
		if req.ConfirmOnly && ss.capture == CaptureManual { // an approval never takes a hold (only the merchant's capture)
			break
		}
		amt := ss.at.Amount
		if req.Amount != nil {
			if !s.sessionCaps(ss).AuthCapture {
				s.mu.Unlock()
				return Attempt{}, notSupported(s.name, "partial capture")
			}
			if !strings.EqualFold(req.Amount.Currency, amt.Currency) || req.Amount.Minor <= 0 || req.Amount.Minor > amt.Minor {
				s.mu.Unlock()
				return Attempt{}, apperr.Invalid("invalid capture", apperr.Field("amount", "invalid", "1..authorised amount in the payment currency"))
			}
			amt = money.New(req.Amount.Minor, amt.Currency)
		}
		s.capture(ss, amt)
		pending = append(pending, s.queue(ss.owner, s.event(EventPaymentSucceeded, ss))...)
	default:
		id, status := ss.at.ID, ss.at.Status
		s.mu.Unlock()
		s.flush(ctx, pending)
		return Attempt{}, ErrInvalidState.WithMessage("payment %s is %s; only authorised payments can be captured", id, status)
	}
	out := cloneAttempt(ss.at)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// Void implements Provider: an open session expires, an authorisation is voided (bKash v2 payments: see BkashV2).
func (s *Simulator) Void(ctx context.Context, req VoidRequest) (Attempt, error) {
	return s.void(ctx, req, s.caps.Void)
}

// void voids through a view that can (supported: the instance's capabilities, or the BkashV2 view).
func (s *Simulator) void(ctx context.Context, req VoidRequest, supported bool) (Attempt, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Attempt{}, err
	}
	if !supported {
		return Attempt{}, notSupported(s.name, "void")
	}
	s.mu.Lock()
	if err := s.failure("void"); err != nil {
		s.mu.Unlock()
		return Attempt{}, err
	}
	ss, ok := s.lookup(req.ID)
	if !ok {
		s.mu.Unlock()
		return Attempt{}, apperr.NotFound("payment", req.ID)
	}
	var pending []int
	if s.name == NameBkash && ss.api != BkashAPIV2 { // a v1.2.0-beta payment, whichever view asks: bKash cannot void it
		s.mu.Unlock()
		return Attempt{}, notSupported(s.name, "void")
	}
	if ss.api == BkashAPIV2 { // like the v2 adapter: only a hold can be released
		switch {
		case ss.at.Status == StatusAuthorised && ss.executed:
			ss.at.Status = StatusVoided
			s.touch(ss)
			pending = s.queue(ss.owner, s.event(EventPaymentVoided, ss))
		case ss.at.Status == StatusAuthorised || ss.at.Status == StatusRequiresAction || ss.at.Status == StatusCreated:
			id := ss.at.ID
			s.mu.Unlock()
			return Attempt{}, ErrInvalidState.WithMessage("bkash payment %s was never executed: bKash cannot cancel it; it lapses unexecuted", id)
		}
		out := cloneAttempt(ss.at) // released now, or closed or paid: nothing (more) to release
		s.mu.Unlock()
		s.flush(ctx, pending)
		return out, nil
	}
	switch ss.at.Status {
	case StatusExpired, StatusVoided:
	case StatusRequiresAction, StatusCreated:
		ss.at.Status = StatusExpired
		ss.at.NextAction = NextAction{Type: NextActionNone}
		s.touch(ss)
		pending = s.queue(ss.owner, s.event(EventPaymentExpired, ss))
	case StatusAuthorised:
		ss.at.Status = StatusVoided
		s.touch(ss)
		pending = s.queue(ss.owner, s.event(EventPaymentVoided, ss))
	default:
		s.mu.Unlock()
		return Attempt{}, ErrInvalidState.WithMessage("payment %s is %s; it cannot be voided", ss.at.ID, ss.at.Status)
	}
	out := cloneAttempt(ss.at)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// Refund implements Provider (idempotent by key). The nagad simulator refuses like the live adapter (ManualRefunds:
// refunds are made from the Nagad merchant panel and recorded in Owletly).
func (s *Simulator) Refund(ctx context.Context, req RefundRequest) (Refund, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Refund{}, err
	}
	if s.name == NameNagad {
		return Refund{}, notSupported(NameNagad, "refunds through the API (refund from the Nagad merchant panel and record it)")
	}
	s.mu.Lock()
	if err := s.failure("refund"); err != nil {
		s.mu.Unlock()
		return Refund{}, err
	}
	fp := fmt.Sprintf("%s|%d|%s", req.PaymentID, req.Amount.Minor, strings.ToUpper(req.Amount.Currency))
	if id, found, err := s.keyed("refund", req.IdempotencyKey, fp); err != nil || found {
		defer s.mu.Unlock()
		if err != nil {
			return Refund{}, err
		}
		for _, r := range s.refunds {
			if r.ID == id {
				return r, nil
			}
		}
		return Refund{}, apperr.NotFound("refund", id)
	}
	ss, ok := s.lookup(req.PaymentID)
	if !ok {
		s.mu.Unlock()
		return Refund{}, apperr.NotFound("payment", req.PaymentID)
	}
	if ss.at.Status != StatusCaptured && ss.at.Status != StatusPartiallyRefunded {
		s.mu.Unlock()
		return Refund{}, ErrInvalidState.WithMessage("payment %s is %s; only captured payments can be refunded", ss.at.ID, ss.at.Status)
	}
	remaining := ss.at.AmountCaptured.Minor - ss.at.AmountRefunded.Minor - ss.disputeLost
	if !strings.EqualFold(req.Amount.Currency, ss.at.Amount.Currency) || req.Amount.Minor <= 0 || req.Amount.Minor > remaining {
		s.mu.Unlock()
		return Refund{}, apperr.Invalid("invalid refund", apperr.Field("amount", "invalid",
			fmt.Sprintf("1..%d minor units of %s", remaining, ss.at.Amount.Currency)))
	}
	if req.Amount.Minor < remaining && !s.caps.RefundPartial {
		s.mu.Unlock()
		return Refund{}, notSupported(s.name, "partial refunds")
	}
	r := Refund{ID: s.id("simref", req.IdempotencyKey), PaymentID: ss.at.ID, Amount: money.New(req.Amount.Minor, ss.at.Amount.Currency),
		Status: RefundSucceeded, Reason: req.Reason, CreatedAt: s.clk.Now()}
	if s.name == NameSSLCommerz {
		// like SSLCommerz: the refund is initiated (pending) and completes when RefundStatus is asked; no notification
		r.Status = RefundPending
		s.refunds = append(s.refunds, r)
		s.keys["refund|"+req.IdempotencyKey] = simKeyed{id: r.ID, fingerprint: fp}
		s.mu.Unlock()
		return r, nil
	}
	s.refunds = append(s.refunds, r)
	s.keys["refund|"+req.IdempotencyKey] = simKeyed{id: r.ID, fingerprint: fp}
	ss.at.AmountRefunded = money.New(ss.at.AmountRefunded.Minor+r.Amount.Minor, r.Amount.Currency)
	ss.at.Status = refundedStatus(ss)
	s.touch(ss)
	ev := s.event(EventPaymentRefunded, ss)
	ev.RefundID = r.ID
	pending := s.queue(ss.owner, ev)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return r, nil
}

// RefundStatus implements RefundQuerier: a pending refund (the sslcommerz simulator's) completes now — the payment's
// refunded amount grows and the refund is returned succeeded. Settled refunds are returned as they are.
func (s *Simulator) RefundStatus(_ context.Context, refundID string) (Refund, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failure("refund_status"); err != nil {
		return Refund{}, err
	}
	for i, r := range s.refunds {
		if r.ID != refundID {
			continue
		}
		if r.Status != RefundPending {
			return r, nil
		}
		ss, ok := s.lookup(r.PaymentID)
		if !ok {
			return Refund{}, apperr.NotFound("payment", r.PaymentID)
		}
		remaining := ss.at.AmountCaptured.Minor - ss.at.AmountRefunded.Minor - ss.disputeLost
		if r.Amount.Minor > remaining {
			r.Status, r.FailureCode = RefundFailed, "exceeds_captured"
			s.refunds[i] = r
			return r, nil
		}
		ss.at.AmountRefunded = money.New(ss.at.AmountRefunded.Minor+r.Amount.Minor, r.Amount.Currency)
		ss.at.Status = refundedStatus(ss)
		s.touch(ss)
		r.Status = RefundSucceeded
		s.refunds[i] = r
		return r, nil
	}
	return Refund{}, apperr.NotFound("refund", refundID)
}

// Refunds lists refunds (oldest first).
func (s *Simulator) Refunds() []Refund {
	s.mu.rLock()
	defer s.mu.rUnlock()
	return append([]Refund(nil), s.refunds...)
}

// Dispute opens a chargeback on a captured payment (dispute.opened).
func (s *Simulator) Dispute(ctx context.Context, id string) (Attempt, error) {
	s.mu.Lock()
	ss, ok := s.lookup(id)
	if !ok {
		s.mu.Unlock()
		return Attempt{}, apperr.NotFound("payment", id)
	}
	if ss.at.Status != StatusCaptured && ss.at.Status != StatusPartiallyRefunded {
		s.mu.Unlock()
		return Attempt{}, ErrInvalidState.WithMessage("payment %s is %s; only captured payments can be disputed", id, ss.at.Status)
	}
	ss.at.Status = StatusDisputed
	s.touch(ss)
	ev := s.event(EventDisputeOpened, ss)
	ev.DisputeID = s.id("simdp", ss.at.ID)
	ev.Status = "needs_response"
	amt := money.New(ss.at.AmountCaptured.Minor-ss.at.AmountRefunded.Minor-ss.disputeLost, ss.at.Amount.Currency)
	ev.Amount = &amt
	pending := s.queue(ss.owner, ev)
	out := cloneAttempt(ss.at)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// ResolveDispute closes a dispute: won → captured again; lost → refunded (the disputed amount is gone). A lost amount
// is kept apart from AmountRefunded, which counts refunds only, like Stripe's charge.amount_refunded (BUG-0442).
func (s *Simulator) ResolveDispute(ctx context.Context, id string, won bool) (Attempt, error) {
	s.mu.Lock()
	ss, ok := s.lookup(id)
	if !ok {
		s.mu.Unlock()
		return Attempt{}, apperr.NotFound("payment", id)
	}
	if ss.at.Status != StatusDisputed {
		s.mu.Unlock()
		return Attempt{}, ErrInvalidState.WithMessage("payment %s is not disputed", id)
	}
	result := "won"
	s.touch(ss)
	ss.at.Status = StatusCaptured
	if ss.at.AmountRefunded.Minor > 0 {
		ss.at.Status = StatusPartiallyRefunded
	}
	if !won { // the disputed (not yet refunded) amount is gone; it settles as a dispute line, not a refund
		result = "lost"
		ss.disputeLost += ss.at.AmountCaptured.Minor - ss.at.AmountRefunded.Minor - ss.disputeLost
		ss.at.Status = refundedStatus(ss)
	}
	ev := s.event(EventDisputeClosed, ss)
	ev.DisputeID = s.id("simdp", ss.at.ID)
	ev.Status = result
	pending := s.queue(ss.owner, ev)
	out := cloneAttempt(ss.at)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// refundedStatus is a paid attempt's status once refunds and lost disputes are taken off (caller holds s.mu).
func refundedStatus(ss *simSession) string {
	if ss.at.AmountRefunded.Minor+ss.disputeLost >= ss.at.AmountCaptured.Minor {
		return StatusRefunded
	}
	return StatusPartiallyRefunded
}

// Payout settles everything captured (minus refunds and fees) for a tenant and not yet paid out, one
// settlement per currency, and delivers payout.paid to each owner involved.
func (s *Simulator) Payout(ctx context.Context, tenantID uuid.UUID) ([]Settlement, error) {
	if !s.caps.Settlements {
		return nil, notSupported(s.name, "settlement reports")
	}
	s.mu.Lock()
	now := s.clk.Now()
	byCur := map[string]*Settlement{}
	owners := map[string]map[string]bool{} // currency → owners
	var curs []string
	for _, id := range s.order {
		ss := s.sessions[id]
		if ss.tenant != tenantID || ss.kind != SimKindPayment {
			continue
		}
		refunded := ss.at.AmountRefunded.Minor
		capd, refd, lost := ss.at.AmountCaptured.Minor-ss.settledCap, refunded-ss.settledRef, ss.disputeLost-ss.settledDisp
		if capd == 0 && refd == 0 && lost == 0 {
			continue
		}
		cur := ss.at.Amount.Currency
		st, ok := byCur[cur]
		if !ok {
			st = &Settlement{Status: "paid", Gross: money.Zero(cur), Fees: money.Zero(cur), Net: money.Zero(cur), ArrivalDate: now, CreatedAt: now}
			byCur[cur], owners[cur] = st, map[string]bool{}
			curs = append(curs, cur)
		}
		owners[cur][ss.owner] = true
		if capd > 0 {
			gross := money.New(capd, cur)
			fee := s.fee(gross)
			st.Lines = append(st.Lines, SettlementLine{Type: LineCharge, PaymentID: ss.at.ID, SourceID: ss.at.ChargeID,
				Gross: gross, Fee: fee, Net: money.New(gross.Minor-fee.Minor, cur)})
		}
		if refd > 0 {
			st.Lines = append(st.Lines, SettlementLine{Type: LineRefund, PaymentID: ss.at.ID, Gross: money.New(-refd, cur),
				Fee: money.Zero(cur), Net: money.New(-refd, cur)})
		}
		if lost > 0 {
			st.Lines = append(st.Lines, SettlementLine{Type: LineDispute, PaymentID: ss.at.ID, SourceID: s.id("simdp", ss.at.ID),
				Gross: money.New(-lost, cur), Fee: money.Zero(cur), Net: money.New(-lost, cur)})
		}
		ss.settledCap, ss.settledRef, ss.settledDisp = ss.at.AmountCaptured.Minor, refunded, ss.disputeLost
		s.touch(ss)
	}
	var out []Settlement
	var pending []int
	for _, cur := range curs {
		st := byCur[cur]
		for _, l := range st.Lines {
			st.Gross.Minor += l.Gross.Minor
			st.Fees.Minor += l.Fee.Minor
			st.Net.Minor += l.Net.Minor
		}
		st.ID = s.nextID("simpo")
		s.payouts = append(s.payouts, simPayout{s: cloneSettlement(*st), tenant: tenantID})
		out = append(out, cloneSettlement(*st))
		for owner := range owners[cur] {
			net := st.Net
			ev := Event{ID: s.nextID("simevt"), Type: EventPayoutPaid, ProviderType: "simulator." + EventPayoutPaid, Provider: s.name,
				Mode: ModeSimulator, CreatedAt: now, TenantID: tenantID, Owner: owner, PayoutID: st.ID, Status: "paid", Amount: &net}
			pending = append(pending, s.queue(owner, ev)...)
		}
	}
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// ListSettlements implements Provider.
func (s *Simulator) ListSettlements(_ context.Context, q SettlementQuery) ([]Settlement, error) {
	if !s.caps.Settlements {
		return nil, notSupported(s.name, "settlement reports")
	}
	s.mu.rLock()
	defer s.mu.rUnlock()
	if err := s.failure("settlements"); err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	out := []Settlement{}
	for _, p := range s.payouts {
		if q.TenantID != uuid.Nil && p.tenant != q.TenantID {
			continue
		}
		if (!q.From.IsZero() && p.s.CreatedAt.Before(q.From)) || (!q.To.IsZero() && p.s.CreatedAt.After(q.To)) {
			continue
		}
		out = append(out, cloneSettlement(p.s))
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

// ParseWebhook implements Provider: verifies X-Owletly-Signature (timestamped, tolerance 300 s) BEFORE parsing.
// Instances that mimic an unsigned provider (bkash) return the event as a hint (Verified false, NextStep set),
// and also accept bKash-style redirect callbacks (?paymentID=&status=) as hints.
func (s *Simulator) ParseWebhook(in WebhookInput) (Event, error) {
	if len(in.Body) == 0 && in.Query.Get("paymentID") != "" && s.caps.ConfirmRequired {
		return callbackHint(s.name, ModeSimulator, in.Query, s.clk.Now())
	}
	if len(in.Body) == 0 && s.name == NameNagad && in.Query.Get("payment_ref_id") != "" {
		return nagadCallbackHint(ModeSimulator, in.Query, s.clk.Now())
	}
	ev, err := ParseSimulatorWebhook(s.key, in, s.clk.Now())
	if err != nil {
		return Event{}, err
	}
	if ev.Provider != s.name {
		return Event{}, ErrInvalidSignature.WithMessage("webhook from simulator %q parsed by %q", ev.Provider, s.name)
	}
	ev.Verified = s.caps.SignedWebhooks
	if ev.Verified {
		ev.NextStep = NextStepNone
	} else if ev.NextStep == "" {
		ev.NextStep = NextStepRetrieve
	}
	return ev, nil
}

// ParseSimulatorWebhook verifies a simulator webhook with key (SimulatorWebhookKey(secret)) and parses it,
// whichever simulator instance sent it (Event.Provider says which).
func ParseSimulatorWebhook(key string, in WebhookInput, now time.Time) (Event, error) {
	if _, err := VerifyTimestamped(in.Header.Get(SimSignatureHeader), in.Body, []string{key}, DefaultTolerance, now); err != nil {
		return Event{}, err
	}
	var ev Event
	if err := json.Unmarshal(in.Body, &ev); err != nil {
		return Event{}, apperr.BadRequest("invalid_payload", "simulator webhook: "+err.Error())
	}
	if ev.ID == "" || ev.Type == "" || ev.Provider == "" {
		return Event{}, apperr.BadRequest("invalid_payload", "simulator webhook: id, type and provider are required")
	}
	ev.Mode = ModeSimulator
	ev.Verified = true
	return ev, nil
}

// nagadCallbackHint turns a Nagad-style redirect callback (?payment_ref_id=&status=Success|Aborted|…) into an
// unverified hint: whatever the status says, the owner retrieves (verifies) the payment (D-057).
func nagadCallbackHint(mode string, q url.Values, now time.Time) (Event, error) {
	id := strings.TrimSpace(q.Get("payment_ref_id"))
	if id == "" || len(id) > 200 {
		return Event{}, apperr.BadRequest("invalid_payload", "payment_ref_id is required")
	}
	ev := Event{Type: EventPaymentFailed, ProviderType: "callback." + q.Get("status"), Provider: NameNagad, Mode: mode,
		NextStep: NextStepRetrieve, CreatedAt: now, AttemptID: id, PaymentID: id, Status: StatusFailed}
	if strings.EqualFold(q.Get("status"), "success") {
		ev.Type, ev.Status = EventPaymentSucceeded, StatusCaptured
	}
	return ev, nil
}

// callbackHint turns a bKash-style redirect callback (?paymentID=&status=success|failure|cancel) into an
// unverified hint: success → capture (execute) it; anything else → retrieve it (D-057).
func callbackHint(provider, mode string, q url.Values, now time.Time) (Event, error) {
	id := strings.TrimSpace(orStr(q.Get("paymentID"), q.Get("paymentId")))
	if id == "" || len(id) > 200 {
		return Event{}, apperr.BadRequest("invalid_payload", "paymentID is required")
	}
	ev := Event{Type: EventPaymentFailed, ProviderType: "callback." + q.Get("status"), Provider: provider, Mode: mode,
		NextStep: NextStepRetrieve, CreatedAt: now, AttemptID: id, PaymentID: id, Status: StatusFailed}
	switch strings.ToLower(q.Get("status")) {
	case "success":
		ev.Type, ev.Status, ev.NextStep = EventPaymentAuthorised, StatusAuthorised, NextStepCapture
	case "cancel":
		ev.FailureCode = "customer_cancelled"
	default:
		ev.FailureCode = "failure"
	}
	return ev, nil
}

// --- Provider: recurring (Flow A) ----------------------------------------------------------------------------

func (s *Simulator) requireRecurring(op string) error {
	if !s.caps.Recurring {
		return notSupported(s.name, op+" (no recurring billing)")
	}
	return nil
}

// CreateCustomer implements Provider.
func (s *Simulator) CreateCustomer(_ context.Context, req CustomerRequest) (Customer, error) {
	if err := s.requireRecurring("customers"); err != nil {
		return Customer{}, err
	}
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Customer{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failure("customer"); err != nil {
		return Customer{}, err
	}
	fp := req.TenantID.String() + "|" + req.Reference + "|" + req.Email
	if id, found, err := s.keyed("customer", req.IdempotencyKey, fp); err != nil {
		return Customer{}, err
	} else if found {
		return *s.customers[id], nil
	}
	c := &Customer{ID: s.id("simcus", req.IdempotencyKey), Name: req.Name, Email: req.Email, CreatedAt: s.clk.Now(), InvoiceFooter: req.InvoiceFooter}
	s.customers[c.ID] = c
	s.custOrder = append(s.custOrder, c.ID)
	s.keys["customer|"+req.IdempotencyKey] = simKeyed{id: c.ID, fingerprint: fp}
	return *c, nil
}

// UpdateCustomer implements Provider: the customer's invoice footer is replaced (Customers() shows it).
func (s *Simulator) UpdateCustomer(_ context.Context, req UpdateCustomerRequest) (Customer, error) {
	if err := s.requireRecurring("customers"); err != nil {
		return Customer{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failure("customer"); err != nil {
		return Customer{}, err
	}
	c, ok := s.customers[req.CustomerID]
	if !ok {
		return Customer{}, apperr.NotFound("customer", req.CustomerID)
	}
	c.InvoiceFooter = req.InvoiceFooter
	return *c, nil
}

func validatePrice(p Price, caps Capabilities) error {
	var fes []apperr.FieldError
	if p.Amount.Minor <= 0 {
		fes = append(fes, apperr.Field("price.amount", "invalid", "must be > 0"))
	}
	if p.Interval != IntervalMonth && p.Interval != IntervalYear {
		fes = append(fes, apperr.Field("price.interval", "invalid", "month | year"))
	}
	if p.IntervalCount < 0 || p.IntervalCount > 12 {
		fes = append(fes, apperr.Field("price.interval_count", "invalid", "0..12"))
	}
	if strings.TrimSpace(p.Name) == "" && p.ProviderPriceID == "" {
		fes = append(fes, apperr.Field("price.name", "required", "a plan name is required"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid price", fes...)
	}
	if !caps.SupportsCurrency(p.Amount.Currency) {
		return ErrCurrencyUnsupported.WithMessage("currency %s is not supported", p.Amount.Currency)
	}
	return nil
}

func validateSubscriptionCheckout(req SubscriptionCheckoutRequest, caps Capabilities) error {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return err
	}
	var fes []apperr.FieldError
	if req.CustomerID == "" {
		fes = append(fes, apperr.Field("customer_id", "required", "create the customer first"))
	}
	if strings.TrimSpace(req.Reference) == "" {
		fes = append(fes, apperr.Field("reference", "required", "Owletly's reference is required"))
	}
	if req.TrialDays < 0 || req.TrialDays > 730 {
		fes = append(fes, apperr.Field("trial_days", "invalid", "0..730"))
	}
	if err := validURL("success_url", req.SuccessURL, true); err != nil {
		fes = append(fes, apperr.From(err).Fields...)
	}
	if err := validURL("cancel_url", req.CancelURL, true); err != nil {
		fes = append(fes, apperr.From(err).Fields...)
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid subscription checkout", fes...)
	}
	return validatePrice(req.Price, caps)
}

// CreateSubscriptionCheckout implements Provider.
func (s *Simulator) CreateSubscriptionCheckout(_ context.Context, req SubscriptionCheckoutRequest) (Attempt, error) {
	if err := s.requireRecurring("subscription checkout"); err != nil {
		return Attempt{}, err
	}
	if err := validateSubscriptionCheckout(req, s.caps); err != nil {
		return Attempt{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failure("subscription"); err != nil {
		return Attempt{}, err
	}
	if _, ok := s.customers[req.CustomerID]; !ok {
		return Attempt{}, apperr.NotFound("customer", req.CustomerID)
	}
	taxRates, err := s.simTaxRates(req.TaxRateIDs)
	if err != nil {
		return Attempt{}, err
	}
	fp := fmt.Sprintf("%s|%s|%s|%d|%s|%s", req.TenantID, req.CustomerID, req.Price.Code, req.Price.Amount.Minor, req.Price.Amount.Currency, req.Price.Interval) +
		fingerprintTaxRates(req.TaxRateIDs)
	if id, found, err := s.keyed("subcheckout", req.IdempotencyKey, fp); err != nil {
		return Attempt{}, err
	} else if found {
		return cloneAttempt(s.sessions[id].at), nil
	}
	now := s.clk.Now()
	exp := now.Add(simDefaultTTL)
	id := s.id("simchk", req.IdempotencyKey)
	cur := strings.ToUpper(req.Price.Amount.Currency)
	owner := orStr(req.Owner, OwnerBilling)
	price := req.Price
	price.Amount = money.New(price.Amount.Minor, cur)
	if price.IntervalCount == 0 {
		price.IntervalCount = 1
	}
	tok := signToken(s.tokKey, simClaims{V: 1, P: s.name, K: SimKindSubscription, O: owner, T: req.TenantID, I: id,
		A: price.Amount.Minor, C: cur, R: req.Reference, U: req.CustomerID, N: price.Interval, E: exp.Unix()})
	ss := &simSession{kind: SimKindSubscription, token: tok, owner: owner, tenant: req.TenantID, description: price.Name,
		returnURL: req.SuccessURL, cancelURL: req.CancelURL, capture: CaptureAutomatic, price: &price, trialDays: req.TrialDays,
		taxRates: taxRates,
		at: Attempt{Provider: s.name, Mode: ModeSimulator, ID: id, Reference: req.Reference, Status: StatusRequiresAction,
			Amount: price.Amount, AmountCaptured: money.Zero(cur), AmountRefunded: money.Zero(cur),
			NextAction: NextAction{Type: NextActionRedirect, URL: s.pageURL(tok)}, CustomerID: req.CustomerID,
			Metadata: simMeta(req.TenantID, owner, PurposeSubscription, req.Reference, req.Metadata), CreatedAt: now, ExpiresAt: &exp}}
	s.sessions[id] = ss
	s.tokens[tok] = id
	s.order = append(s.order, id)
	s.keys["subcheckout|"+req.IdempotencyKey] = simKeyed{id: id, fingerprint: fp}
	return cloneAttempt(ss.at), nil
}

func addInterval(t time.Time, p *Price) time.Time {
	n := 1
	if p != nil && p.IntervalCount > 0 {
		n = p.IntervalCount
	}
	if p != nil && p.Interval == IntervalYear {
		return t.AddDate(n, 0, 0)
	}
	return t.AddDate(0, n, 0)
}

// startSubscription completes a subscription checkout (caller holds s.mu).
func (s *Simulator) startSubscription(ss *simSession) []int {
	now := s.clk.Now()
	price := *ss.price
	sub := Subscription{ID: s.id("simsub", ss.at.ID), CustomerID: ss.at.CustomerID, Status: SubscriptionActive, Price: &price,
		CurrentPeriodStart: ptrTime(now), Metadata: maps.Clone(ss.at.Metadata)}
	end := addInterval(now, &price)
	if ss.trialDays > 0 {
		sub.Status = SubscriptionTrialing
		end = now.AddDate(0, 0, ss.trialDays)
		sub.TrialEnd = ptrTime(end)
		ss.at.Status = StatusCaptured
		ss.at.AmountCaptured = money.Zero(price.Amount.Currency)
		ss.at.CapturedAt = ptrTime(now)
		s.touch(ss)
	} else {
		gross, _ := simInvoiceTax(price.Amount, ss.taxRates)
		s.capture(ss, gross)
		sub.LatestInvoiceID = s.nextID("simin")
	}
	sub.CurrentPeriodEnd = ptrTime(end)
	ss.at.SubscriptionID = sub.ID
	rec := &simSub{sub: sub, owner: ss.owner, tenant: ss.tenant, taxRates: slices.Clone(ss.taxRates)}
	s.subs[sub.ID] = rec
	s.subOrder = append(s.subOrder, sub.ID)
	evs := []Event{s.event(EventCheckoutCompleted, ss), s.subEvent(EventSubscriptionCreated, rec)}
	if ss.trialDays == 0 {
		inv := s.invoiceEvent(EventInvoicePaid, rec)
		inv.Status, inv.PeriodEnd = "paid", ptrTime(end)
		inv.PaymentID = ss.at.ID // like Stripe's invoice.payment_intent: what a refund of this first payment targets
		evs = append(evs, inv)
	}
	return s.queue(ss.owner, evs...)
}

// Renew bills the next period of a subscription: paid → active for one more interval (invoice.paid +
// subscription.updated); failed → past_due (invoice.payment_failed + subscription.updated). A subscription set
// to cancel at the period end ends instead (subscription.deleted).
func (s *Simulator) Renew(ctx context.Context, subscriptionID, outcome string) (Subscription, error) {
	if outcome != RenewPaid && outcome != RenewFailed && outcome != RenewActionRequired {
		return Subscription{}, apperr.Invalid("invalid outcome", apperr.Field("outcome", "invalid", "paid | failed | action_required"))
	}
	s.mu.Lock()
	rec, ok := s.subs[subscriptionID]
	if !ok {
		s.mu.Unlock()
		return Subscription{}, apperr.NotFound("subscription", subscriptionID)
	}
	if rec.sub.Status == SubscriptionCanceled {
		s.mu.Unlock()
		return Subscription{}, ErrInvalidState.WithMessage("subscription %s is canceled", subscriptionID)
	}
	now := s.clk.Now()
	var evs []Event
	switch {
	case rec.sub.CancelAtPeriodEnd:
		rec.sub.Status, rec.sub.CanceledAt = SubscriptionCanceled, ptrTime(now)
		evs = append(evs, s.subEvent(EventSubscriptionDeleted, rec))
	case outcome == RenewPaid:
		start := now
		if rec.sub.CurrentPeriodEnd != nil {
			start = *rec.sub.CurrentPeriodEnd
		}
		end := addInterval(start, rec.sub.Price)
		rec.sub.Status, rec.sub.CurrentPeriodStart, rec.sub.CurrentPeriodEnd = SubscriptionActive, ptrTime(start), ptrTime(end)
		rec.sub.LatestInvoiceID = s.nextID("simin")
		inv := s.invoiceEvent(EventInvoicePaid, rec)
		inv.Status, inv.PeriodEnd = "paid", ptrTime(end)
		s.recordInvoice(rec, inv, false)
		evs = append(evs, inv, s.subEvent(EventSubscriptionUpdated, rec))
	case outcome == RenewActionRequired:
		rec.sub.Status = SubscriptionPastDue
		rec.sub.LatestInvoiceID = s.nextID("simin")
		ar := s.invoiceEvent(EventInvoiceActionRequired, rec)
		var amt money.Amount
		if ar.Amount != nil {
			amt = *ar.Amount
		}
		tok := signToken(s.tokKey, simClaims{V: 1, P: s.name, K: SimKindInvoice, O: rec.owner, T: rec.tenant, I: rec.sub.LatestInvoiceID,
			A: amt.Minor, C: amt.Currency, U: rec.sub.CustomerID, E: now.Add(30 * 24 * time.Hour).Unix()})
		ar.Status, ar.FailureCode, ar.HostedURL = "open", "authentication_required", s.pageURL(tok)
		failed := s.invoiceEvent(EventInvoicePaymentFailed, rec)
		failed.Status, failed.FailureCode, failed.HostedURL = "open", "authentication_required", ar.HostedURL
		s.recordInvoice(rec, ar, true)
		evs = append(evs, ar, failed, s.subEvent(EventSubscriptionUpdated, rec))
	default:
		rec.sub.Status = SubscriptionPastDue
		rec.sub.LatestInvoiceID = s.nextID("simin")
		inv := s.invoiceEvent(EventInvoicePaymentFailed, rec)
		inv.Status, inv.FailureCode = "open", "card_declined"
		s.recordInvoice(rec, inv, false)
		evs = append(evs, inv, s.subEvent(EventSubscriptionUpdated, rec))
	}
	pending := s.queue(rec.owner, evs...)
	out := cloneSub(rec.sub)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// recordInvoice keeps a renewal invoice for RetrieveInvoice (caller holds s.mu).
func (s *Simulator) recordInvoice(rec *simSub, ev Event, actionRequired bool) {
	inv := ProviderInvoice{ID: ev.InvoiceID, CustomerID: rec.sub.CustomerID, SubscriptionID: rec.sub.ID, Status: ev.Status,
		HostedURL: ev.HostedURL, ActionRequired: actionRequired, Metadata: maps.Clone(rec.sub.Metadata)}
	if ev.Amount != nil {
		a := *ev.Amount
		inv.AmountDue = &a
	}
	s.invoices[inv.ID] = &simInvoice{inv: inv, sub: rec.sub.ID, tenant: rec.tenant, owner: rec.owner}
}

// RetrieveInvoice implements InvoiceRetriever (the renewal invoices Renew created).
func (s *Simulator) RetrieveInvoice(_ context.Context, id string) (ProviderInvoice, error) {
	if err := s.requireRecurring("invoices"); err != nil {
		return ProviderInvoice{}, err
	}
	s.mu.rLock()
	defer s.mu.rUnlock()
	if err := s.failure("invoice"); err != nil {
		return ProviderInvoice{}, err
	}
	si, ok := s.invoices[id]
	if !ok {
		return ProviderInvoice{}, apperr.NotFound("invoice", id)
	}
	return cloneProviderInvoice(si.inv), nil
}

// ConfirmInvoice is the customer authenticating a renewal that waits for it (the invoice TEST page's approve): the
// invoice is paid and the subscription runs one more period (invoice.paid + subscription.updated). An invoice that
// does not wait for confirmation is returned unchanged (no events).
func (s *Simulator) ConfirmInvoice(ctx context.Context, invoiceID string) (ProviderInvoice, error) {
	s.mu.Lock()
	si, ok := s.invoices[invoiceID]
	if !ok {
		s.mu.Unlock()
		return ProviderInvoice{}, apperr.NotFound("invoice", invoiceID)
	}
	rec, ok := s.subs[si.sub]
	if si.inv.Status != "open" || !si.inv.ActionRequired || !ok || rec.sub.Status == SubscriptionCanceled {
		out := cloneProviderInvoice(si.inv)
		s.mu.Unlock()
		return out, nil
	}
	start := s.clk.Now()
	if rec.sub.CurrentPeriodEnd != nil {
		start = *rec.sub.CurrentPeriodEnd
	}
	end := addInterval(start, rec.sub.Price)
	rec.sub.Status, rec.sub.CurrentPeriodStart, rec.sub.CurrentPeriodEnd = SubscriptionActive, ptrTime(start), ptrTime(end)
	rec.sub.LatestInvoiceID = invoiceID
	si.inv.Status, si.inv.ActionRequired = "paid", false
	paid := s.invoiceEvent(EventInvoicePaid, rec)
	paid.Status, paid.PeriodEnd, paid.HostedURL = "paid", ptrTime(end), si.inv.HostedURL
	if si.inv.AmountDue != nil {
		a := *si.inv.AmountDue
		paid.Amount = &a
	}
	pending := s.queue(rec.owner, paid, s.subEvent(EventSubscriptionUpdated, rec))
	out := cloneProviderInvoice(si.inv)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// RetrieveSubscription implements Provider.
func (s *Simulator) RetrieveSubscription(_ context.Context, id string) (Subscription, error) {
	if err := s.requireRecurring("subscriptions"); err != nil {
		return Subscription{}, err
	}
	s.mu.rLock()
	defer s.mu.rUnlock()
	if err := s.failure("subscription"); err != nil {
		return Subscription{}, err
	}
	rec, ok := s.subs[id]
	if !ok {
		return Subscription{}, apperr.NotFound("subscription", id)
	}
	return cloneSub(rec.sub), nil
}

// CancelSubscription implements Provider.
func (s *Simulator) CancelSubscription(ctx context.Context, req CancelSubscriptionRequest) (Subscription, error) {
	if err := s.requireRecurring("subscriptions"); err != nil {
		return Subscription{}, err
	}
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Subscription{}, err
	}
	s.mu.Lock()
	rec, ok := s.subs[req.ID]
	if !ok {
		s.mu.Unlock()
		return Subscription{}, apperr.NotFound("subscription", req.ID)
	}
	var pending []int
	switch {
	case rec.sub.Status == SubscriptionCanceled:
	case req.AtPeriodEnd:
		// like Stripe (whose POST carries the key; the immediate DELETE does not): a key already used replays and
		// applies nothing again, so a cancellation after a resume needs a key of its own (BUG-0440)
		if _, found, err := s.keyed("subcancel", req.IdempotencyKey, req.ID); err != nil || found {
			out := cloneSub(rec.sub)
			s.mu.Unlock()
			return out, err
		}
		s.keys["subcancel|"+req.IdempotencyKey] = simKeyed{id: req.ID, fingerprint: req.ID}
		if !rec.sub.CancelAtPeriodEnd {
			rec.sub.CancelAtPeriodEnd = true
			pending = s.queue(rec.owner, s.subEvent(EventSubscriptionUpdated, rec))
		}
	default:
		rec.sub.Status, rec.sub.CanceledAt = SubscriptionCanceled, ptrTime(s.clk.Now())
		pending = s.queue(rec.owner, s.subEvent(EventSubscriptionDeleted, rec))
	}
	out := cloneSub(rec.sub)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// Subscriptions lists subscriptions (oldest first).
func (s *Simulator) Subscriptions() []Subscription {
	s.mu.rLock()
	defer s.mu.rUnlock()
	out := make([]Subscription, 0, len(s.subOrder))
	for _, id := range s.subOrder {
		out = append(out, cloneSub(s.subs[id].sub))
	}
	return out
}

// Customers lists customers (oldest first).
func (s *Simulator) Customers() []Customer {
	s.mu.rLock()
	defer s.mu.rUnlock()
	out := make([]Customer, 0, len(s.custOrder))
	for _, id := range s.custOrder {
		out = append(out, *s.customers[id])
	}
	return out
}

// simPortalTTL is how long a TEST portal link stays valid (Stripe's portal sessions are short-lived too).
const simPortalTTL = time.Hour

// CustomerPortal implements Provider: a TEST portal page on the checkout app's single-segment TEST page route
// (/pay/sim/<token>), whose signed token carries the return URL (BUG-0492: the old /pay/sim/portal/<customer> path was
// not served). There is nothing to manage on it: plan changes, cancellation and resume go through the owner's
// console (UpdateSubscription, CancelSubscription, ResumeSubscription).
func (s *Simulator) CustomerPortal(_ context.Context, req PortalRequest) (PortalSession, error) {
	if err := s.requireRecurring("customer portal"); err != nil {
		return PortalSession{}, err
	}
	if err := validURL("return_url", req.ReturnURL, true); err != nil {
		return PortalSession{}, err
	}
	s.mu.rLock()
	defer s.mu.rUnlock()
	if err := s.failure("portal"); err != nil {
		return PortalSession{}, err
	}
	if _, ok := s.customers[req.CustomerID]; !ok {
		return PortalSession{}, apperr.NotFound("customer", req.CustomerID)
	}
	owner, tenant := OwnerBilling, uuid.Nil // the customer's subscription says whose it is (customers carry no tenant)
	for _, id := range s.subOrder {
		if rec := s.subs[id]; rec.sub.CustomerID == req.CustomerID {
			owner, tenant = rec.owner, rec.tenant
		}
	}
	tok := signToken(s.tokKey, simClaims{V: 1, P: s.name, K: SimKindPortal, O: owner, T: tenant, I: req.CustomerID, L: req.ReturnURL,
		E: s.clk.Now().Add(simPortalTTL).Unix()})
	if len(tok) > simMaxToken {
		return PortalSession{}, apperr.Invalid("invalid portal request", apperr.Field("return_url", "too_long", "the return URL is too long"))
	}
	return PortalSession{URL: s.pageURL(tok)}, nil
}

// --- Accounts (connected-account onboarding) -----------------------------------------------------------------

func (s *Simulator) requireConnect() error {
	if !s.caps.Connect {
		return notSupported(s.name, "connected accounts")
	}
	return nil
}

// CreateAccount implements Accounts.
func (s *Simulator) CreateAccount(_ context.Context, req AccountRequest) (Account, error) {
	if err := s.requireConnect(); err != nil {
		return Account{}, err
	}
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Account{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failure("account"); err != nil {
		return Account{}, err
	}
	fp := req.TenantID.String() + "|" + strings.ToUpper(req.Country)
	if id, found, err := s.keyed("account", req.IdempotencyKey, fp); err != nil {
		return Account{}, err
	} else if found {
		return cloneAccount(s.accounts[id].acct), nil
	}
	ctl := MerchantOwnedController // the merchant's own full Stripe account, like the real adapter creates (D-587)
	a := &simAccount{tenant: req.TenantID, ref: req.Reference, acct: Account{ID: s.id("simacct", req.IdempotencyKey),
		Country: strings.ToUpper(req.Country), Email: req.Email, CurrentlyDue: []string{"business_profile.url", "external_account"},
		Type: "standard", Controller: &ctl}}
	s.accounts[a.acct.ID] = a
	s.acctOrder = append(s.acctOrder, a.acct.ID)
	s.keys["account|"+req.IdempotencyKey] = simKeyed{id: a.acct.ID, fingerprint: fp}
	return cloneAccount(a.acct), nil
}

// AccountLink implements Accounts: a TEST onboarding page (Complete with approve finishes onboarding).
func (s *Simulator) AccountLink(_ context.Context, req AccountLinkRequest) (AccountLink, error) {
	if err := s.requireConnect(); err != nil {
		return AccountLink{}, err
	}
	if err := validURL("return_url", req.ReturnURL, true); err != nil {
		return AccountLink{}, err
	}
	if err := validURL("refresh_url", req.RefreshURL, true); err != nil {
		return AccountLink{}, err
	}
	s.mu.rLock()
	defer s.mu.rUnlock()
	a, ok := s.accounts[req.AccountID]
	if !ok {
		return AccountLink{}, apperr.NotFound("account", req.AccountID)
	}
	exp := s.clk.Now().Add(5 * time.Minute)
	// the refresh URL rides in the signed token: an expired link leads there for a new one, as Stripe's does (BUG-0999)
	tok := signToken(s.tokKey, simClaims{V: 1, P: s.name, K: SimKindOnboarding, O: OwnerPayments, T: a.tenant, I: a.acct.ID, L: req.RefreshURL,
		E: exp.Unix()})
	if len(tok) > simMaxToken {
		return AccountLink{}, apperr.Invalid("invalid account link", apperr.Field("refresh_url", "too_long", "the refresh URL is too long"))
	}
	return AccountLink{URL: s.pageURL(tok), ExpiresAt: exp}, nil
}

// RetrieveAccount implements Accounts.
func (s *Simulator) RetrieveAccount(_ context.Context, id string) (Account, error) {
	if err := s.requireConnect(); err != nil {
		return Account{}, err
	}
	s.mu.rLock()
	defer s.mu.rUnlock()
	a, ok := s.accounts[id]
	if !ok {
		return Account{}, apperr.NotFound("account", id)
	}
	return cloneAccount(a.acct), nil
}

// CompleteOnboarding marks a connected account as able to take charges and delivers account.updated.
func (s *Simulator) CompleteOnboarding(ctx context.Context, accountID string) (Account, error) {
	s.mu.Lock()
	a, ok := s.accounts[accountID]
	if !ok {
		s.mu.Unlock()
		return Account{}, apperr.NotFound("account", accountID)
	}
	var pending []int
	if !a.acct.ChargesEnabled {
		a.acct.ChargesEnabled, a.acct.PayoutsEnabled, a.acct.DetailsSubmitted, a.acct.CurrentlyDue = true, true, true, nil
		state := cloneAccount(a.acct)
		ev := Event{ID: s.nextID("simevt"), Type: EventAccountUpdated, ProviderType: "simulator." + EventAccountUpdated,
			Provider: s.name, Mode: ModeSimulator, CreatedAt: s.clk.Now(), Account: a.acct.ID, TenantID: a.tenant,
			Owner: OwnerPayments, Reference: a.ref, Status: "enabled", AccountState: &state}
		pending = s.queue(OwnerPayments, ev)
	}
	out := cloneAccount(a.acct)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// RestoreAccount puts back a connected account this simulator lost — a restart without a state directory (memory
// only), or a directory emptied at alpha graduation — from the platform's own record of it (payments'
// provider_accounts row), so RetrieveAccount, AccountLink and the TEST onboarding page work again instead of
// answering not_found after every deploy (BUG-0493). An account the simulator knows is never overwritten: its state
// is returned unchanged. A zero Type and Controller restore the merchant's own Standard account (what CreateAccount
// and CompleteOAuth make). No event is delivered.
func (s *Simulator) RestoreAccount(tenant uuid.UUID, ref string, a Account) (Account, error) {
	if err := s.requireConnect(); err != nil {
		return Account{}, err
	}
	if strings.TrimSpace(a.ID) == "" {
		return Account{}, apperr.Invalid("invalid account", apperr.Field("id", "required", "the account id is required"))
	}
	known := func() (Account, bool) { // caller holds s.mu
		if cur, ok := s.accounts[a.ID]; ok {
			return cloneAccount(cur.acct), true
		}
		return Account{}, false
	}
	s.mu.rLock() // the usual case (every status pull): known, nothing to write
	got, ok := known()
	s.mu.rUnlock()
	if ok {
		return got, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if got, ok := known(); ok { // another process restored it meanwhile (shared state directory)
		return got, nil
	}
	if a.Type == "" && a.Controller == nil {
		ctl := MerchantOwnedController
		a.Type, a.Controller = "standard", &ctl
	}
	a.Country = strings.ToUpper(a.Country)
	sa := &simAccount{tenant: tenant, ref: ref, acct: cloneAccount(a)}
	s.accounts[a.ID] = sa
	s.acctOrder = append(s.acctOrder, a.ID)
	return cloneAccount(sa.acct), nil
}

// Accounts lists connected accounts (oldest first).
func (s *Simulator) Accounts() []Account {
	s.mu.rLock()
	defer s.mu.rUnlock()
	out := make([]Account, 0, len(s.acctOrder))
	for _, id := range s.acctOrder {
		out = append(out, cloneAccount(s.accounts[id].acct))
	}
	return out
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
