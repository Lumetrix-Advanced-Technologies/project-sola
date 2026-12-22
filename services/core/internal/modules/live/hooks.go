package live

import (
	"context"
	"crypto/subtle"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// Meta webhooks (/hooks/live/meta): comments on Facebook page live videos ("feed" item=comment, post id
// "<page>_<video>") and Instagram live media ("comments" / "live_comments"). Meta posts without our tenant, so
// the tenant is resolved from the video id through live.route_lookup (SECURITY DEFINER; a session claims its
// video when it is created or its video id is set), then the raw body is verified with Owletly's Meta app secret
// (OWLETLY_META_APP_SECRET; X-Hub-Signature-256, HMAC-SHA256, constant time) before anything is stored. The handler only
// persists and enqueues live.process_comment, so Meta gets its 200 within milliseconds even in a comment storm.

const maxHookBody = 1 << 20

func (m *Module) hooks(r chi.Router) {
	r.Get("/meta", httpx.H(m.verifyHook))
	r.Post("/meta", httpx.H(m.metaHook))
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

// verifyHook answers Meta's subscription handshake with Owletly's verify token (OWLETLY_META_VERIFY_TOKEN, D-1676).
func (m *Module) verifyHook(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	mode, token, challenge := q.Get("hub.mode"), q.Get("hub.verify_token"), q.Get("hub.challenge")
	if mode != "subscribe" || token == "" || challenge == "" || len(challenge) > 256 {
		return apperr.Forbidden("verification_failed", "invalid subscription request")
	}
	cfg, err := m.svc.settings(r.Context(), uuid.Nil)
	if err != nil {
		return err
	}
	if cfg.MetaVerifyToken == "" || subtle.ConstantTimeCompare([]byte(cfg.MetaVerifyToken), []byte(token)) != 1 {
		inc(m.svc.m.webhooks, "verify_rejected")
		return apperr.Forbidden("verification_failed", "unknown verify token")
	}
	inc(m.svc.m.webhooks, "verified")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, challenge)
	return nil
}

// HookResult summarises one webhook delivery (the 200 body; Meta ignores it, tests read it).
type HookResult struct {
	Status     string `json:"status"`
	Stored     int    `json:"stored"`
	Duplicates int    `json:"duplicates"`
	Deferred   int    `json:"deferred"`
	Ignored    int    `json:"ignored"`
}

// routeComments resolves the session of each comment item by its video id (items without a route are skipped).
func (s *service) routeComments(ctx context.Context, items []channel.Inbound) (map[int]route, error) {
	keysByPlatform := map[string][]string{}
	for _, in := range items {
		if in.Kind != channel.KindComment {
			continue
		}
		if p := ChannelPlatform(in.Channel); p != "" {
			keysByPlatform[p] = append(keysByPlatform[p], videoKeys(in.PostID)...)
		}
	}
	found := map[string]route{}
	if len(keysByPlatform) > 0 {
		err := s.d.DB.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
			for p, keys := range keysByPlatform {
				rs, err := s.st.routeLookup(ctx, tx, p, keys)
				if err != nil {
					return err
				}
				for _, r := range rs {
					found[p+"|"+r.Key] = r
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	out := map[int]route{}
	for i, in := range items {
		if in.Kind != channel.KindComment {
			continue
		}
		p := ChannelPlatform(in.Channel)
		for _, k := range videoKeys(in.PostID) {
			if r, ok := found[p+"|"+k]; ok {
				out[i] = r
				break
			}
		}
	}
	return out, nil
}

func (m *Module) metaHook(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	s := m.svc
	body, err := readHookBody(r)
	if err != nil {
		return err
	}
	items, err := channel.ParseMetaWebhook(body) // decode only; nothing is stored before the signature is verified
	if err != nil {
		inc(s.m.webhooks, "malformed")
		return err
	}
	routes, err := s.routeComments(ctx, items)
	if err != nil {
		return err
	}
	if len(routes) == 0 {
		inc(s.m.webhooks, "unrouted")
		return httpx.OK(w, HookResult{Status: "ignored", Ignored: len(items)}) // not a live video we know: 200, no retries
	}
	// verify once per addressed tenant with that tenant's app secret
	verified := map[uuid.UUID]bool{}
	for _, rt := range routes {
		if _, done := verified[rt.TenantID]; done {
			continue
		}
		cfg, err := s.settings(ctx, rt.TenantID)
		if err != nil {
			return err
		}
		verr := channel.VerifyMetaSignature(body, r.Header, cfg.MetaAppSecret)
		verified[rt.TenantID] = verr == nil
		if verr != nil {
			s.d.Log.Warn("live: webhook signature rejected", "tenant_id", rt.TenantID, "reason", apperr.From(verr).Code)
		}
	}
	anyOK := false
	for _, ok := range verified {
		anyOK = anyOK || ok
	}
	if !anyOK {
		inc(s.m.webhooks, "bad_signature")
		return apperr.Unauthorized("invalid webhook signature")
	}
	// enablement: a disabled workspace is acknowledged and dropped; a killed module stores without processing
	deferred := map[uuid.UUID]bool{}
	for tid, ok := range verified {
		if !ok {
			continue
		}
		if cerr := httpx.CheckModuleFor(ctx, tid); cerr != nil {
			if apperr.HasCode(cerr, "module_killed") {
				deferred[tid] = true
				continue
			}
			s.d.Log.Info("live: webhook for unavailable workspace dropped", "tenant_id", tid, "reason", apperr.From(cerr).Code)
			verified[tid] = false
		}
	}
	res := HookResult{Status: "ok"}
	for i, in := range items {
		rt, ok := routes[i]
		if !ok || !verified[rt.TenantID] {
			res.Ignored++
			continue
		}
		_, inserted, err := s.ingest(ctx, rt.TenantID, IncomingComment{SessionID: rt.SessionID, Platform: ChannelPlatform(in.Channel),
			ExternalCommentID: in.CommentID, AuthorExternalID: in.SenderID, AuthorName: in.SenderName, Text: in.Text,
			Source: SourceWebhook, CommentedAt: in.Timestamp, Defer: deferred[rt.TenantID]})
		switch {
		case err != nil && apperr.From(err).Kind == apperr.KindInvalid:
			res.Ignored++
		case err != nil:
			return err // 5xx: Meta retries the delivery; stored items dedupe by comment id
		case !inserted:
			res.Duplicates++
		case deferred[rt.TenantID]:
			res.Deferred++
		default:
			res.Stored++
		}
	}
	inc(s.m.webhooks, "ok")
	return httpx.OK(w, res)
}
