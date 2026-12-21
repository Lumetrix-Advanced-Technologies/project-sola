package payments

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// Provider webhooks /hooks/payments/... (ADR-0021, security.md §4). Providers post without our tenant:
//
//   - stripe     the Connect endpoint of the team's platform account: Stripe-Signature verified with
//                connect_webhook_secret BEFORE anything is parsed; the tenant comes from the event's connected
//                account (payments.route_account), never from metadata. Live/test mode only (404 in simulator
//                mode: real Stripe never reaches a simulated deployment).
//   - bkash      unsigned callbacks / notifications: nothing in them is trusted; the paymentID routes the hint
//                to the tenant (payments.route_attempt) and the attempt is pulled (execute or query), D-057.
//   - bkash/ipn/{workspace}  bKash's Instant Payment Notification (AWS SNS) for one workspace (BUG-0501): the path
//                only routes; the SNS signature and the workspace's credentials.bkash.ipn_topic_arn are verified BEFORE
//                anything is read (401 otherwise), the subscription is confirmed (or, when it comes before the topic is
//                saved, held until it is: ipn.go), and a completed payment is pulled like every bKash hint (D-057). 404
//                in simulator mode (real bKash never reaches a simulated deployment).
//   - nagad      unsigned callbacks (?payment_ref_id=&status=) / notifications, like bKash: the payment_ref_id routes
//                the hint and the attempt is pulled (Nagad verify), D-057. Added 2026-12-02.
//   - sslcommerz the IPN of a merchant's SSLCommerz store (Bangladesh card contingency, D-585 / D-586): a form POST
//                whose tran_id (a Owletly attempt id) routes it; its verify_sign (MD5 keyed by the store password) is
//                checked as a filter (401 when missing or wrong) and the attempt is ALWAYS pulled (query by tran_id +
//                Order Validation API), D-057. Added 2026-12-03.
//   - simulator  the payment simulators' signed webhooks (X-Owletly-Signature, key derived from OWLETLY_LINK_SECRET);
//                404 outside simulator mode.
//
// Every event is persisted under its provider event id (duplicates acknowledged and dropped) and answered 200
// once persisted; a killed module answers 503 so the provider retries after the switch is released (D-059).
// The per-provider kill switch does NOT stop webhooks: attempts already started must still finish. Nor do the
// tenant's status or the module's enablement (BUG-0472): a suspended workspace, or one whose payments module was
// switched off (an entitlement downgrade), still gets its captures, refunds and disputes recorded, because the money
// already moved; refusing them (403) lost them once the provider stopped retrying (ADR-0021). The routing still
// comes from our own records (an account or attempt of this tenant), never from the request.

const maxHookBody = 256 << 10

// Hooks implements module.HookRouter.
func (m *Module) Hooks(r chi.Router) {
	r.Use(refuseCardPaths)
	r.Post("/stripe", httpx.H(m.stripeHook))
	r.Post("/bkash", httpx.H(m.bkashHook))
	r.Get("/bkash", httpx.H(m.bkashHook))
	r.Post("/bkash/ipn/{workspace}", httpx.H(m.bkashIPNHook))
	r.Post("/nagad", httpx.H(m.nagadHook))
	r.Get("/nagad", httpx.H(m.nagadHook))
	r.Post("/sslcommerz", httpx.H(m.sslcommerzHook))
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
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil { // only the kill switch: see above (BUG-0472)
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
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil { // only the kill switch: see above (BUG-0472)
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

// bkashIPNPath is the workspace's IPN listener under /hooks/payments (BUG-0501).
const bkashIPNPath = "/bkash/ipn/"

// bkashIPNURL is the IPN listener URL the merchant gives bKash for its wallet ("" without a public base URL).
func bkashIPNURL(returnBase string, tenantID uuid.UUID) string {
	if returnBase = strings.TrimRight(strings.TrimSpace(returnBase), "/"); returnBase == "" {
		return ""
	}
	return returnBase + "/hooks/" + ModuleID + bkashIPNPath + tenantID.String()
}

// bkashIPNHook takes bKash's Instant Payment Notification for one workspace (BUG-0501): AWS SNS deliveries to the
// listener URL the merchant registered with bKash (bkashIPNURL). The workspace in the path only picks whose topic the
// message must come from: the adapter verifies the SNS signature and the topic (credentials.bkash.ipn_topic_arn)
// BEFORE reading anything, so a forged, foreign or unconfigured message is a 401 and changes nothing. A subscription
// confirmation is confirmed (a GET of its SNS URL) and recorded; a completed payment names Owletly's attempt in its
// merchantInvoiceNumber and is then pulled like every bKash hint (the IPN carries no paymentID, D-057); a notification
// about anything else (QR, USSD and app payments to the same wallet) is recorded and ignored.
//
// A subscription confirmation for a topic the workspace has not saved (none yet: bKash's provisioning often comes first;
// or another one) is held (ipn.go holdIPN: its SNS signature verified, nothing confirmed) and confirmed once the merchant
// saves that topic (review of BUG-0501). Any other message without a saved topic finds no listener (404).
func (m *Module) bkashIPNHook(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	s := m.svc
	if s.d.Integr.Simulated() {
		return apperr.NotFound("webhook endpoint", nil)
	}
	tid, err := uuid.Parse(chi.URLParam(r, "workspace"))
	if err != nil || tid == uuid.Nil {
		return apperr.NotFound("webhook endpoint", nil)
	}
	body, err := readBody(r)
	if err != nil {
		return err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	topic := strings.TrimSpace(cfg.Credentials.Bkash.IPNTopicARN)
	subTopic, isSub := isSNSSubscription(r.Header, body)
	// a subscription confirmation the saved topic does not cover (yet) is held; without a topic nothing else has a listener
	hold := isSub && subTopic != topic
	if topic == "" && !hold {
		inc(s.met.webhooks, countrypack.ProviderBkash, "unknown")
		return apperr.NotFound("webhook endpoint", nil)
	}
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil { // only the kill switch (BUG-0472)
		return err
	}
	client, err := s.clientFor(ctx, tid, countrypack.ProviderBkash)
	if err != nil {
		return err
	}
	if hold {
		res, err := s.holdIPN(ctx, tid, client, payment.WebhookInput{Body: body, Header: r.Header.Clone()})
		if err != nil {
			return err
		}
		return ack(w, res)
	}
	ev, err := client.ParseWebhook(payment.WebhookInput{Body: body, Header: r.Header.Clone()})
	if err == nil && !ev.Verified { // a callback posted here, not an SNS message: never trusted on this path
		err = payment.ErrInvalidSignature.WithMessage("not a bKash IPN (AWS SNS) message")
	}
	if err != nil {
		inc(s.met.webhooks, countrypack.ProviderBkash, "rejected")
		return err
	}
	switch ev.Type {
	case payment.EventWebhookSubscription:
		sub, ok := client.(payment.WebhookSubscriber)
		if !ok {
			return apperr.NotFound("webhook endpoint", nil)
		}
		// confirmed BEFORE it is recorded: a confirmation that failed is sent again by SNS and must not be a duplicate
		if err := sub.ConfirmWebhookSubscription(ctx, ev); err != nil {
			s.d.Log.Warn("payments: bKash IPN subscription not confirmed", "tenant_id", tid, "code", apperr.From(err).Code)
			return err
		}
		s.d.Log.Info("payments: bKash IPN subscription confirmed", "tenant_id", tid)
		s.recordIPNConfirmed(ctx, tid, topic, ev)
	case payment.EventPaymentSucceeded:
		// merchantInvoiceNumber is the attempt's id (CreatePayment's reference): the attempt's bKash refs route it
		if id, perr := uuid.Parse(ev.Reference); perr == nil {
			if a, gerr := s.GetAttempt(ctx, tid, id); gerr == nil && a.Provider == countrypack.ProviderBkash {
				ev.AttemptID, ev.PaymentID = a.ProviderRef, a.ProviderPaymentID
			}
		}
	}
	res, err := s.ingest(ctx, tid, countrypack.ProviderBkash, client, ev, body)
	if err != nil {
		return err
	}
	return ack(w, res)
}

// nagadRefs collects candidate payment_ref_ids from a callback query or a JSON / form notification (routing only).
func nagadRefs(r *http.Request, body []byte) []string {
	var refs []string
	for _, k := range []string{"payment_ref_id", "paymentRefId"} {
		if v := strings.TrimSpace(r.URL.Query().Get(k)); v != "" {
			refs = append(refs, v)
		}
	}
	if len(body) > 0 {
		var m map[string]any
		if json.Unmarshal(body, &m) == nil {
			for _, k := range []string{"payment_ref_id", "paymentRefId", "paymentReferenceId"} {
				if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
					refs = append(refs, strings.TrimSpace(v))
				}
			}
		} else if q, err := url.ParseQuery(string(body)); err == nil {
			if v := strings.TrimSpace(q.Get("payment_ref_id")); v != "" {
				refs = append(refs, v)
			}
		}
	}
	return refs
}

// nagadHook takes Nagad's unsigned callbacks: a hint only — the tenant comes from our own attempt record and the
// attempt is pulled (Nagad verify) before anything changes (D-057).
func (m *Module) nagadHook(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	s := m.svc
	var body []byte
	if r.Method == http.MethodPost {
		var err error
		if body, err = readBody(r); err != nil {
			return err
		}
	}
	refs := nagadRefs(r, body)
	tid, err := s.routeAttempt(ctx, countrypack.ProviderNagad, refs...)
	if err != nil {
		return err
	}
	if tid == uuid.Nil {
		inc(s.met.webhooks, countrypack.ProviderNagad, "unknown")
		return ack(w, hookIgnored)
	}
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil { // only the kill switch: see above (BUG-0472)
		return err
	}
	client, err := s.clientFor(ctx, tid, countrypack.ProviderNagad)
	if err != nil {
		return err
	}
	ev, err := client.ParseWebhook(payment.WebhookInput{Body: body, Header: r.Header.Clone(), Query: r.URL.Query()})
	if err != nil {
		inc(s.met.webhooks, countrypack.ProviderNagad, "rejected")
		return err
	}
	ev.Verified = false // Nagad callbacks are never trusted: always a hint (D-057)
	ev.NextStep = payment.NextStepRetrieve
	ev.ID = "" // hints carry no trustworthy id
	src := body
	if len(src) == 0 {
		src = []byte(r.URL.RawQuery)
	}
	res, err := s.ingest(ctx, tid, countrypack.ProviderNagad, client, ev, src)
	if err != nil {
		return err
	}
	return ack(w, res)
}

// sslcommerzHook takes an SSLCommerz IPN: routed by its tran_id to our own attempt record, filtered by verify_sign
// with the tenant's store password, then only ever a hint — the attempt is pulled before anything changes (D-057).
// The kill switch of the provider and the contingency switch do not stop it: started attempts must finish.
func (m *Module) sslcommerzHook(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	s := m.svc
	body, err := readBody(r)
	if err != nil {
		return err
	}
	tranID := payment.SSLCommerzIPNTranID(body)
	tid, err := s.routeAttempt(ctx, countrypack.ProviderSSLCommerz, tranID)
	if err != nil {
		return err
	}
	if tid == uuid.Nil {
		inc(s.met.webhooks, countrypack.ProviderSSLCommerz, "unknown")
		return ack(w, hookIgnored)
	}
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil { // only the kill switch: see above (BUG-0472)
		return err
	}
	client, err := s.clientFor(ctx, tid, countrypack.ProviderSSLCommerz)
	if err != nil {
		return err
	}
	ev, err := client.ParseWebhook(payment.WebhookInput{Body: body, Header: r.Header.Clone()})
	if err != nil {
		inc(s.met.webhooks, countrypack.ProviderSSLCommerz, "rejected")
		return err
	}
	ev.Verified = false // an IPN is never trusted: always a hint (D-057)
	ev.NextStep = payment.NextStepRetrieve
	ev.ID = ""                                  // hints carry no trustworthy id
	ev.AttemptID, ev.PaymentID = tranID, tranID // only the routed tran_id is used
	res, err := s.ingest(ctx, tid, countrypack.ProviderSSLCommerz, client, ev, body)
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
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil { // only the kill switch: see above (BUG-0472)
		return err
	}
	res, err := s.ingest(ctx, tid, name, p, ev, body)
	if err != nil {
		return err
	}
	return ack(w, res)
}
