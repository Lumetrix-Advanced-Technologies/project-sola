package payments

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Public routes /public/v1/payments (no credential; per-IP rate limited; global kill switch):
//
//   - GET  /return/{token}         the payer lands here from the provider page: pull-to-verify, then 303 to the
//                                  attempt's return URL with ?status=&payment_attempt= (informational only:
//                                  consumers act on events, never on this redirect)
//   - POST /return/{token}         the same for providers that return the payer by a browser form POST (SSLCommerz's
//                                  success / fail / cancel URLs): the posted body is never read — it is a hint at
//                                  most, and it may carry masked card data — the attempt is pulled instead
//   - GET  /return/{token}/status  a "waiting for confirmation" page polls this (status and amount, no PII)
//   - GET  /sim/{token}            the checkout app's TEST page reads a simulator session (simulator mode only)
//   - POST /sim/{token}/complete   the TEST page's buttons {outcome: approve|decline|cancel} (simulator mode only)
//
// The simulator endpoints serve every simulator session, whichever module owns it (payments, billing): the
// owner's webhooks are delivered by the simulator itself to /hooks/<owner>/simulator.

// PublicRoutes implements module.PublicRouter.
func (m *Module) PublicRoutes(r chi.Router) {
	r.Use(refuseCardPaths)
	r.Get("/return/{token}", httpx.H(m.publicReturn))
	r.Post("/return/{token}", httpx.H(m.publicReturn))
	r.Get("/return/{token}/status", httpx.H(m.publicStatus))
	r.Get("/sim/{token}", httpx.H(m.simSession))
	r.Post("/sim/{token}/complete", httpx.H(m.simComplete))
	r.Get("/stripe/oauth", httpx.H(m.publicStripeOAuth)) // Stripe Connect OAuth return (connect_link.go)
}

func (m *Module) returnAttempt(ctx context.Context, token string) (uuid.UUID, Attempt, error) {
	tid, aid, err := m.svc.tokens.parse(token)
	if err != nil {
		return uuid.Nil, Attempt{}, err
	}
	if err := httpx.CheckModuleFor(ctx, tid); err != nil {
		return uuid.Nil, Attempt{}, err
	}
	a, err := m.svc.GetAttempt(ctx, tid, aid)
	if err != nil {
		return uuid.Nil, Attempt{}, apperr.NotFound("payment", nil)
	}
	return tid, a, nil
}

// onReturn pulls the provider when the payer comes back. Provider errors never block the payer: the attempt is
// shown as it is and the reconcile job catches up.
func (s *service) onReturn(ctx context.Context, tenantID uuid.UUID, a Attempt, q url.Values) Attempt {
	if !openStatus(a.Status) || a.ProviderRef == "" {
		return a
	}
	var out Attempt
	var err error
	// bKash documents ?paymentID= for v1.2.0-beta and v2 alike, while v2's answers spell it paymentId: both are read,
	// like the callback hook does (bkashRefs), or a v2 approval would never be executed here and lapse (BUG-0501)
	pid := orDefault(q.Get("paymentID"), q.Get("paymentId"))
	switch {
	case q.Get("cancelled") == "1":
		out, err = s.closeOpen(ctx, tenantID, a, stCancelled, "the payer cancelled on the provider page")
	case pid != "" && pid == a.ProviderRef && strings.EqualFold(q.Get("status"), "success"):
		out, err = s.captureApproved(ctx, tenantID, a) // bKash: execute promptly after approval (pulled result)
	default:
		out, err = s.syncAttempt(ctx, tenantID, a)
	}
	if err != nil {
		s.d.Log.Warn("payments: pull on return failed", "tenant_id", tenantID, "attempt_id", a.ID, "code", apperr.From(err).Code)
		return a
	}
	return out
}

func (m *Module) publicReturn(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	tid, a, err := m.returnAttempt(ctx, chi.URLParam(r, "token"))
	if err != nil {
		return err
	}
	a = m.svc.onReturn(ctx, tid, a, r.URL.Query())
	target := a.ReturnURL
	switch a.Status {
	case stFailed, stCancelled, stExpired, stVoided:
		if a.CancelURL != "" {
			target = a.CancelURL
		}
	}
	u, err := url.Parse(target)
	if err != nil {
		return apperr.NotFound("payment", nil)
	}
	qv := u.Query()
	qv.Set("status", a.Status)
	qv.Set("payment_attempt", a.ID.String())
	u.RawQuery = qv.Encode()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
	return nil
}

// PublicStatus is what a waiting page may know about an attempt (no PII, no provider ids).
type PublicStatus struct {
	AttemptID uuid.UUID                     `json:"attempt_id"`
	Status    PaymentStatus                 `json:"status"`
	Paid      bool                          `json:"paid"`
	Final     bool                          `json:"final"`
	Amount    money.Amount                  `json:"amount"`
	Provider  contracts.PaymentProviderName `json:"provider"`
	Test      bool                          `json:"test"`
}

func (m *Module) publicStatus(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	tid, a, err := m.returnAttempt(ctx, chi.URLParam(r, "token"))
	if err != nil {
		return err
	}
	if openStatus(a.Status) && (a.LastSyncedAt == nil || m.svc.now().Sub(*a.LastSyncedAt) > 10*time.Second) {
		if out, err := m.svc.syncAttempt(ctx, tid, a); err == nil {
			a = out
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	return httpx.OK(w, PublicStatus{AttemptID: a.ID, Status: a.Status, Paid: paidStatus(a.Status) || a.Status == stRefunded,
		Final: contracts.PaymentStatusFinal(a.Status), Amount: a.Amount, Provider: a.Provider, Test: a.Mode != contracts.PaymentModeLive})
}

// --- simulator TEST page API ------------------------------------------------------------------------------------------

// SimPage is the TEST page's view of a simulator session (clearly a test: no money moves).
type SimPage struct {
	Token        string                     `json:"token"`
	Kind         payment.SimKind            `json:"kind"` // payment | subscription | onboarding | invoice | portal
	Provider     string                     `json:"provider"`
	Owner        payment.Owner              `json:"owner"`
	Status       string                     `json:"status"`
	Amount       money.Amount               `json:"amount"`
	Description  string                     `json:"description,omitempty"`
	Price        *payment.Price             `json:"price,omitempty"`
	TrialDays    int                        `json:"trial_days,omitempty"`
	Methods      []contracts.CheckoutMethod `json:"methods"`
	Merchant     string                     `json:"merchant,omitempty"`
	RedirectURL  string                     `json:"redirect_url,omitempty"`
	ExpiresAt    time.Time                  `json:"expires_at"`
	Outcomes     []payment.SimOutcome       `json:"outcomes"`
	Test         bool                       `json:"test" ts:"true"`
	Notice       string                     `json:"notice"`
	Finished     bool                       `json:"finished"`
	MerchantMode string                     `json:"mode" ts:"'simulator'"`
}

// simFor resolves a TEST page token to its simulator (404 outside simulator mode and for forged tokens).
func (m *Module) simFor(ctx context.Context, token string) (*payment.Simulator, payment.SimTokenInfo, error) {
	notFound := apperr.NotFound("simulator session", nil)
	if !m.svc.d.Integr.Simulated() || len(token) > 2048 {
		return nil, payment.SimTokenInfo{}, notFound
	}
	info, err := payment.ParseSimToken(m.svc.d.Integr.WebhookSecret(), token)
	if err != nil {
		return nil, payment.SimTokenInfo{}, notFound
	}
	if info.Owner == payment.OwnerPayments || info.Owner == "" {
		if err := httpx.CheckModuleFor(ctx, info.TenantID); err != nil {
			return nil, payment.SimTokenInfo{}, err
		}
	}
	p, err := m.svc.d.Integr.Payment(info.Provider, nil)
	if err != nil {
		return nil, payment.SimTokenInfo{}, notFound
	}
	sim, err := payment.AsSimulator(p)
	if err != nil {
		return nil, payment.SimTokenInfo{}, notFound
	}
	return sim, info, nil
}

func (m *Module) simView(ctx context.Context, sim *payment.Simulator, info payment.SimTokenInfo, v payment.SimSession) SimPage {
	page := SimPage{Token: v.Token, Kind: v.Kind, Provider: v.Provider, Owner: v.Owner, Status: v.Status, Amount: v.Amount,
		Description: v.Description, Price: v.Price, TrialDays: v.TrialDays, Methods: sim.Capabilities().Methods, RedirectURL: v.RedirectURL,
		ExpiresAt: v.ExpiresAt, Outcomes: []string{payment.OutcomeApprove, payment.OutcomeDecline, payment.OutcomeCancel}, Test: true,
		Notice: "TEST — simulator mode. No money moves and no card or wallet details are asked for.", MerchantMode: payment.ModeSimulator}
	if page.Methods == nil {
		page.Methods = []string{}
	}
	switch v.Kind {
	case payment.SimKindOnboarding:
		page.Outcomes = []string{payment.OutcomeApprove, payment.OutcomeCancel}
		page.Finished = v.Status == "enabled"
		if v.Status == payment.StatusExpired { // an expired link: nothing to choose, only the way to a new one (BUG-0999)
			page.Outcomes = []string{}
		}
	case payment.SimKindInvoice: // a renewal waiting for the customer's 3-D Secure confirmation (billing, 2026-12-03)
		page.Outcomes = []string{payment.OutcomeApprove, payment.OutcomeCancel}
		page.Finished = v.Status == "paid"
	case payment.SimKindPortal: // the customer portal (billing, BUG-0492): nothing to choose, only the way back (redirect_url)
		page.Outcomes = []string{}
	default:
		page.Finished = v.RedirectURL != ""
	}
	var prof *contracts.WorkspaceProfile
	if info.TenantID != uuid.Nil { // a portal of a customer without a subscription has no workspace
		if p, err := m.svc.profile(ctx, info.TenantID); err == nil {
			prof, page.Merchant = &p, p.Name
		}
	}
	if page.Amount.Currency == "" { // no amount in the session (onboarding, the portal, an invoice without its amount)
		page.Amount = money.New(page.Amount.Minor, simCurrency(prof, v.Owner))
	}
	return page
}

// noCurrency is ISO 4217's code for "no currency is involved".
const noCurrency = "XXX"

// simCurrency is the currency of a TEST page whose session carries no amount, instead of money's BDT default
// (BUG-0463): billing's pages are in what owletly bills the workspace in (its pack's billing currency, USD by
// default like billing's railFor), the merchant's pages in the workspace's currency, and noCurrency when the
// workspace is unknown (no tenant, or its profile cannot be read) or names no currency at all.
func simCurrency(prof *contracts.WorkspaceProfile, owner string) string {
	switch {
	case prof == nil:
		return noCurrency
	case owner == payment.OwnerBilling:
		return orDefault(prof.Pack.BillingCurrency, "USD")
	default:
		return orDefault(orDefault(prof.Currency, prof.Pack.Currency), noCurrency)
	}
}

func (m *Module) simSession(w http.ResponseWriter, r *http.Request) error {
	tok := chi.URLParam(r, "token")
	sim, info, err := m.simFor(r.Context(), tok)
	if err != nil {
		return err
	}
	v, err := sim.Session(tok)
	if err != nil {
		return apperr.NotFound("simulator session", nil)
	}
	w.Header().Set("Cache-Control", "no-store")
	return httpx.OK(w, m.simView(r.Context(), sim, info, v))
}

func (m *Module) simComplete(w http.ResponseWriter, r *http.Request) error {
	tok := chi.URLParam(r, "token")
	sim, info, err := m.simFor(r.Context(), tok)
	if err != nil {
		return err
	}
	var in struct {
		Outcome string `json:"outcome"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	// Complete delivers the owner's webhooks synchronously (no transaction is held here)
	v, err := sim.Complete(r.Context(), tok, strings.ToLower(strings.TrimSpace(in.Outcome)))
	if err != nil {
		return err
	}
	return httpx.OK(w, m.simView(r.Context(), sim, info, v))
}
