package closer

import (
	"context"
	"crypto/subtle"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Meta webhooks (/hooks/closer/...). Meta posts one webhook per app without
// our tenant: the tenant is resolved from the page / IG account / WhatsApp
// phone number id through closer.route_lookup (SECURITY DEFINER), then the
// raw body is verified with Owletly's Meta app secret (OWLETLY_META_APP_SECRET,
// X-Hub-Signature-256, constant time) before anything is parsed into the
// tenant's data. The
// handler only stores and enqueues (closer.agent_turn); it never calls the
// brain, so Meta gets its 200 fast.

const maxHookBody = 1 << 20

// routingScope is the sentinel tenant for tenant-less routing calls (it owns no data).
var routingScope = uuid.MustParse("c105e000-0000-5000-8000-00000000c105")

func (m *Module) hooks(r chi.Router) {
	r.Get("/meta", httpx.H(m.verifyHook))
	r.Get("/whatsapp", httpx.H(m.verifyHook))
	r.Post("/meta", httpx.H(m.metaHook(false)))
	r.Post("/whatsapp", httpx.H(m.metaHook(true)))
}

func readHookBody(r *http.Request) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r.Body, maxHookBody+1))
	if err != nil {
		return nil, apperr.BadRequest("invalid_body", "cannot read body")
	}
	if len(b) > maxHookBody {
		return nil, apperr.BadRequest("body_too_large", "webhook body too large")
	}
	return b, nil
}

// verifyHook answers Meta's subscription handshake: hub.mode=subscribe and a
// hub.verify_token that is either Owletly's (OWLETLY_META_VERIFY_TOKEN) or the
// token a tenant had configured when it connected a channel account.
func (m *Module) verifyHook(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	mode, token, challenge := q.Get("hub.mode"), q.Get("hub.verify_token"), q.Get("hub.challenge")
	if mode != "subscribe" || token == "" || challenge == "" || len(challenge) > 256 {
		return apperr.Forbidden("verification_failed", "invalid subscription request")
	}
	ok, err := m.svc.verifyTokenKnown(r.Context(), token)
	if err != nil {
		return err
	}
	if !ok {
		inc(m.svc.m.webhooks, "meta", "verify_rejected")
		return apperr.Forbidden("verification_failed", "unknown verify token")
	}
	inc(m.svc.m.webhooks, "meta", "verified")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, challenge)
	return nil
}

// verifyTokenKnown checks owletly's Meta app verify token: the server environment's (OWLETLY_META_VERIFY_TOKEN,
// D-1676; connect's MetaApp port serves the same one) and the per-route token hashes tenants stored when they
// connected an account. No settings layer holds one since migration 0012.
func (s *service) verifyTokenKnown(ctx context.Context, token string) (bool, error) {
	if s.d.Integr != nil && token != "" {
		if env := s.d.Integr.Platform().Meta.VerifyToken; env != "" && subtle.ConstantTimeCompare([]byte(env), []byte(token)) == 1 {
			return true, nil
		}
	}
	if p, err := ports.Get[contracts.MetaApp](s.d.Ports); err == nil && token != "" {
		if app, ok, err := p.MetaAppConfig(ctx); err == nil && ok && app.VerifyToken != "" &&
			subtle.ConstantTimeCompare([]byte(app.VerifyToken), []byte(token)) == 1 {
			return true, nil
		}
	}
	known := false
	err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT closer.verify_token_known($1)`, tokenHash(token)).Scan(&known)
	})
	return known, err
}

// routeTenants resolves each addressed account to its tenant (accounts without an active route are dropped).
func (s *service) routeTenants(ctx context.Context, refs []channel.AccountRef) (map[channel.AccountRef]uuid.UUID, error) {
	out := map[channel.AccountRef]uuid.UUID{}
	err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		for _, ref := range refs {
			var t *uuid.UUID
			if err := tx.QueryRow(ctx, `SELECT closer.route_lookup($1, $2)`, ref.Channel, ref.AccountID).Scan(&t); err != nil {
				return err
			}
			if t != nil {
				out[ref] = *t
			}
		}
		return nil
	})
	return out, err
}

// HookResult summarises one webhook delivery (returned as the 200 body; Meta ignores it, tests read it).
type HookResult struct {
	Status     string `json:"status"`
	Stored     int    `json:"stored"`
	Duplicates int    `json:"duplicates"`
	Statuses   int    `json:"statuses"`
	Ignored    int    `json:"ignored"`
}

func (m *Module) metaHook(whatsappOnly bool) func(w http.ResponseWriter, r *http.Request) error {
	return func(w http.ResponseWriter, r *http.Request) error {
		body, err := readHookBody(r)
		if err != nil {
			return err
		}
		res, err := m.svc.handleMetaWebhook(r.Context(), body, r.Header, whatsappOnly)
		if err != nil {
			return err
		}
		return httpx.OK(w, res)
	}
}

// handleMetaWebhook verifies, routes and ingests one Meta webhook body (the HTTP hook and the simulated inbound of
// one-click connect share it). Errors are the hook's answers: 400 malformed, 401 bad signature, 5xx retry.
func (s *service) handleMetaWebhook(ctx context.Context, body []byte, header http.Header, whatsappOnly bool) (HookResult, error) {
	refs, err := channel.MetaAccounts(body)
	if err != nil {
		inc(s.m.webhooks, "meta", "malformed")
		return HookResult{}, err
	}
	label := "meta"
	if len(refs) > 0 {
		label = refs[0].Channel
	}
	if whatsappOnly {
		for _, ref := range refs {
			if ref.Channel != channel.WhatsApp {
				inc(s.m.webhooks, label, "malformed")
				return HookResult{}, apperr.BadRequest("invalid_payload", "this endpoint accepts WhatsApp Cloud API webhooks only")
			}
		}
	}
	routes, err := s.routeTenants(ctx, refs)
	if err != nil {
		return HookResult{}, err
	}
	if len(routes) == 0 {
		inc(s.m.webhooks, label, "unknown_account")
		return HookResult{Status: "ignored"}, nil // not ours: 200 so Meta stops retrying
	}
	// verify the signature once per addressed tenant with Owletly's app secret (OWLETLY_META_APP_SECRET through the
	// hub; simulator mode without one: the simulated app's secret)
	verified := map[uuid.UUID]bool{}
	rejected := false
	for _, tid := range routes {
		if _, done := verified[tid]; done {
			continue
		}
		cfg, err := s.settings(ctx, tid)
		if err != nil {
			return HookResult{}, err
		}
		verr := channel.VerifyMetaSignature(body, header, s.webhookSecret(cfg))
		verified[tid] = verr == nil
		if verr != nil {
			rejected = true
			s.d.Log.Warn("closer: webhook signature rejected", "tenant_id", tid, "reason", apperr.From(verr).Code)
		}
	}
	anyOK := false
	for _, ok := range verified {
		anyOK = anyOK || ok
	}
	if !anyOK {
		inc(s.m.webhooks, label, "bad_signature")
		return HookResult{}, apperr.Unauthorized("invalid webhook signature")
	}
	items, err := channel.ParseMetaWebhook(body)
	if err != nil {
		inc(s.m.webhooks, label, "malformed")
		return HookResult{}, err
	}
	res := HookResult{Status: "ok"}
	usable := map[uuid.UUID]bool{}
	for tid, ok := range verified {
		if !ok {
			continue
		}
		// D-059: a killed module still verifies and persists (the agent job defers until release);
		// a workspace that has closer disabled (or is suspended) is acknowledged and dropped.
		if cerr := httpx.CheckModuleFor(ctx, tid); cerr != nil && !apperr.HasCode(cerr, "module_killed") {
			s.d.Log.Info("closer: webhook for unavailable workspace dropped", "tenant_id", tid, "reason", apperr.From(cerr).Code)
			continue
		}
		usable[tid] = true
	}
	for _, in := range items {
		tid, ok := routes[channel.AccountRef{Channel: in.Channel, AccountID: in.AccountID}]
		if !ok || !usable[tid] {
			res.Ignored++
			continue
		}
		ing, err := s.Ingest(ctx, tid, in, false, true)
		if err != nil {
			inc(s.m.webhooks, in.Channel, "error")
			return HookResult{}, err // 5xx: Meta retries; ingest is idempotent by provider message id
		}
		switch {
		case in.Kind == channel.KindDelivery || in.Kind == channel.KindRead || in.Kind == channel.KindFailed:
			res.Statuses++
		case ing.Duplicate:
			res.Duplicates++
		case ing.Message != nil || in.Kind == channel.KindReferral:
			res.Stored++
		default:
			res.Ignored++
		}
	}
	result := "ok"
	if rejected {
		result = "partial_signature"
	}
	inc(s.m.webhooks, label, result)
	return res, nil
}
