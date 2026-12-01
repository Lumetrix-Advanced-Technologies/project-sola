package payments

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/sola/core/internal/integrations/payment"
	"github.com/patihash/sola/core/internal/platform/apperr"
	"github.com/patihash/sola/core/internal/platform/countrypack"
	"github.com/patihash/sola/core/internal/platform/httpx"
)

// Provider webhooks /hooks/payments/... (ADR-0021, security.md §4). Providers post without our tenant:
//
//   - stripe     the Connect endpoint of the team's platform account: Stripe-Signature verified with
//                connect_webhook_secret BEFORE anything is parsed; the tenant comes from the event's connected
//                account (payments.route_account), never from metadata. Live/test mode only (404 in simulator
//                mode: real Stripe never reaches a simulated deployment).
//   - bkash      unsigned callbacks / notifications: nothing in them is trusted; the paymentID routes the hint
//                to the tenant (payments.route_attempt) and the attempt is pulled (execute or query), D-057.
//   - simulator  the payment simulators' signed webhooks (X-Sola-Signature, key derived from SOLA_LINK_SECRET);
//                404 outside simulator mode.
//
// Every event is persisted under its provider event id (duplicates acknowledged and dropped) and answered 200
// once persisted; a killed module answers 503 so the provider retries after the switch is released (D-059).
// The per-provider kill switch does NOT stop webhooks: attempts already started must still finish.

const maxHookBody = 256 << 10

// Hooks implements module.HookRouter.
func (m *Module) Hooks(r chi.Router) {
	r.Use(refuseCardPaths)
	r.Post("/stripe", httpx.H(m.stripeHook))
	r.Post("/bkash", httpx.H(m.bkashHook))
	r.Get("/bkash", httpx.H(m.bkashHook))
	r.Post("/simulator", httpx.H(m.simulatorHook))
}

func readBody(r *http.Request) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, maxHookBody+1))
	if err != nil {
		return nil, apperr.BadRequest("invalid_body", "cannot read body")
	}
	if len(b) > maxHookBody {
		return nil, apperr.BadRequest("body_too_large", "webhook body too large")
	}
	return b, nil
}

func ack(w http.ResponseWriter, status string) error {
	return httpx.OK(w, map[string]string{"status": status})
}

func (m *Module) stripeHook(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	s := m.svc
	if s.d.Integr.Simulated() {
		return apperr.NotFound("webhook endpoint", nil)
	}
	body, err := readBody(r)
	if err != nil {
		return err
	}
	platform, err := s.platformStripe(ctx)
	if err != nil {
		return err
	}
	verifier, err := s.platformStripeClient(ctx, platform, uuid.Nil)
	if err != nil {
		return err
	}
	// verify BEFORE parse: a forged, expired or replayed-outside-tolerance body is a 401 and changes nothing
	ev, err := verifier.ParseWebhook(payment.WebhookInput{Body: body, Header: r.Header.Clone()})
	if err != nil {
		inc(s.met.webhooks, countrypack.ProviderStripe, "rejected")
		return err
	}
	if ev.Account == "" { // the platform account's own events (Flow A) belong to billing's endpoint
		inc(s.met.webhooks, countrypack.ProviderStripe, hookIgnored)
		return ack(w, hookIgnored)
	}
	tid, err := s.routeAccount(ctx, countrypack.ProviderStripe, ev.Account)
	if err != nil {
		return err
	}
	if tid == uuid.Nil {
		inc(s.met.webhooks, countrypack.ProviderStripe, "unknown")
		return ack(w, hookIgnored) // not ours: 200 so Stripe stops retrying
	}
	if err := httpx.CheckModuleFor(ctx, tid); err != nil {
		return err
	}
	client, err := s.clientFor(ctx, tid, countrypack.ProviderStripe)
	if err != nil {
		return err
	}
	res, err := s.ingest(ctx, tid, countrypack.ProviderStripe, client, ev, body)
	if err != nil {
		return err
	}
	return ack(w, res)
}

// bkashRefs collects candidate paymentIDs from a callback query or a JSON notification (routing only).
func bkashRefs(r *http.Request, body []byte) []string {
	var refs []string
	for _, k := range []string{"paymentID", "paymentId"} {
		if v := strings.TrimSpace(r.URL.Query().Get(k)); v != "" {
			refs = append(refs, v)
		}
	}
	if len(body) > 0 {
		var m map[string]any
		if json.Unmarshal(body, &m) == nil {
			for _, k := range []string{"paymentID", "paymentId", "payment_id"} {
				if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
					refs = append(refs, strings.TrimSpace(v))
				}
			}
		}
	}
	return refs
}

func (m *Module) bkashHook(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	s := m.svc
	var body []byte
	if r.Method == http.MethodPost {
		var err error
		if body, err = readBody(r); err != nil {
			return err
		}
	}
	refs := bkashRefs(r, body)
	tid, err := s.routeAttempt(ctx, countrypack.ProviderBkash, refs...)
	if err != nil {
		return err
	}
	if tid == uuid.Nil {
		inc(s.met.webhooks, countrypack.ProviderBkash, "unknown")
		return ack(w, hookIgnored)
	}
	if err := httpx.CheckModuleFor(ctx, tid); err != nil {
		return err
	}
	client, err := s.clientFor(ctx, tid, countrypack.ProviderBkash)
	if err != nil {
		return err
	}
	ev, err := client.ParseWebhook(payment.WebhookInput{Body: body, Header: r.Header.Clone(), Query: r.URL.Query()})
	if err != nil {
		inc(s.met.webhooks, countrypack.ProviderBkash, "rejected")
		return err
	}
	ev.Verified = false // bKash callbacks are never trusted: always a hint (D-057)
	if ev.NextStep == "" {
		ev.NextStep = payment.NextStepRetrieve
	}
	ev.ID = "" // hints carry no trustworthy id
	src := body
	if len(src) == 0 {
		src = []byte(r.URL.RawQuery)
	}
	res, err := s.ingest(ctx, tid, countrypack.ProviderBkash, client, ev, src)
	if err != nil {
		return err
	}
	return ack(w, res)
}

func (m *Module) simulatorHook(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	s := m.svc
	if !s.d.Integr.Simulated() {
		return apperr.NotFound("webhook endpoint", nil)
	}
	body, err := readBody(r)
	if err != nil {
		return err
	}
	name := strings.ToLower(strings.TrimSpace(r.Header.Get(payment.SimProviderHeader)))
	if !slices.Contains(knownProviders(), name) && name != "simulator" {
		return payment.ErrInvalidSignature
	}
	p, err := s.d.Integr.Payment(name, nil)
	if err != nil {
		return err
	}
	// verified BEFORE parse (the simulator instance checks the signature and that it sent the event)
	ev, err := p.ParseWebhook(payment.WebhookInput{Body: body, Header: r.Header.Clone()})
	if err != nil {
		inc(s.met.webhooks, name, "rejected")
		return err
	}
	if ev.Owner != "" && ev.Owner != payment.OwnerPayments {
		return ack(w, hookIgnored)
	}
	tid := ev.TenantID // signed by our own simulator key: a trustworthy routing hint here
	if tid == uuid.Nil {
		return ack(w, hookIgnored)
	}
	if err := httpx.CheckModuleFor(ctx, tid); err != nil {
		return err
	}
	res, err := s.ingest(ctx, tid, name, p, ev, body)
	if err != nil {
		return err
	}
	return ack(w, res)
}
