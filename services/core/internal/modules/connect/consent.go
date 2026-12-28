package connect

import (
	"context"
	"crypto/hmac"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// Consent binding (2026-12-05 review, run 5; security.md §3.7). A connect round trip is bound to the browser and the
// person that started it, so nobody can send a shop owner their own consent link and receive the shop in their
// workspace (consent phishing):
//
//   - Start (POST /connections, POST /connections/{id}/reconnect) sets a short-lived HttpOnly cookie scoped to the
//     callback path, holding a random nonce whose digest is kept on the state (bind_hash). SameSite=Lax, or
//     SameSite=None; Secure when the console calls Start from another site than the callback's (bindSameSite,
//     2026-12-05: a console on its own origin, VITE_OWLETLY_API_URL); the console then calls Start with
//     credentials 'include' and the API answers credentialed CORS to the console's origins only
//     (OWLETLY_CORS_CREDENTIAL_ORIGINS).
//   - The callback creates (or renews) the connection at once only when it carries that cookie. Without it, the
//     authorization code is still exchanged (codes are short-lived) but the grant is kept sealed on the state
//     (sealed_pending) and the browser goes to the console with ?connect=confirm&confirm=<one-time token>. There the
//     signed-in person who started the request confirms it (POST /v1/connect/consent/confirm): same workspace (the
//     token is looked up under RLS) and same person or key (created_by). A shop owner tricked into approving someone
//     else's link lands in their own console, where the token resolves to nothing.
//   - WooCommerce posts its keys server-to-server (no browser, no cookie): they are always kept pending. The first
//     browser that returns from WooCommerce settles the request: with the cookie it completes it, without it it
//     gets the confirmation token; any later return is refused (state_used).
//
// A pending grant lives confirmWindow; it is dropped when declined, confirmed, expired or failed.

const (
	bindCookiePrefix = "owletly_connect_"
	stateTTL         = 15 * time.Minute // a consent round trip (Start → callback)
	confirmWindow    = 15 * time.Minute // a pending grant waiting for its starter's confirmation
)

// bindCookieName is the per-request cookie name (several connect flows may run in one browser at once).
func bindCookieName(stateHash string) string { return bindCookiePrefix + stateHash[:16] }

func bindDigest(nonce string) string          { return digestHex([]byte("owletly:connect:bind:" + nonce)) }
func confirmDigest(token string) string       { return digestHex([]byte("owletly:connect:confirm:" + token)) }
func pendingPurpose(stateID uuid.UUID) string { return "connect:pending:" + stateID.String() }

// bindCookie is the cookie Start sets on the starting browser.
type bindCookie struct {
	name, value, path string
	origin            string // the callback's origin (scheme://host[:port]), to tell a cross-origin Start
	secure            bool
	maxAge            int
}

func newBindCookie(state, redirectURI string, ttl time.Duration) (bindCookie, string, error) {
	nonce, err := commerce.NewState()
	if err != nil {
		return bindCookie{}, "", err
	}
	path, secure, origin := bindScope(redirectURI)
	b := bindCookie{name: bindCookieName(hashState(state)), value: nonce, path: path, origin: origin, secure: secure, maxAge: int(ttl / time.Second)}
	return b, bindDigest(nonce), nil
}

// bindScope is where the binding cookie of a round trip with this redirect URI lives: the callback's path (default
// CallbackPath), Secure when the callback is https, and the callback's origin (scheme://host[:port]).
func bindScope(redirectURI string) (path string, secure bool, origin string) {
	path = CallbackPath
	if u, err := url.Parse(redirectURI); err == nil {
		if u.Path != "" {
			path = u.Path
		}
		secure = u.Scheme == "https"
		if u.Scheme != "" && u.Host != "" {
			origin = strings.ToLower(u.Scheme + "://" + u.Host)
		}
	}
	return path, secure, origin
}

// bindSameSite picks the binding cookie's SameSite for the Start request r (2026-12-05, cross-origin consoles). The
// browser stores a cookie from a cross-SITE fetch response only when it is SameSite=None (which requires Secure), so:
//
//   - Sec-Fetch-Site cross-site (the console on another registrable domain than the callback), or — for a browser
//     that does not send Sec-Fetch-Site — an Origin other than the callback's: None, when the callback is https;
//   - otherwise (same origin behind a proxy, a same-site console such as app.example.com → api.example.com, an http
//     development callback): Lax, as before.
//
// Either way the cookie stays HttpOnly, scoped to the callback path, named per state and single use; it carries only
// a nonce that binds one consent round trip to this browser. A cross-site console also depends on the browser
// accepting third-party cookies; where it does not, the callback asks the starter to confirm (still safe).
func bindSameSite(r *http.Request, b bindCookie) http.SameSite {
	if !b.secure {
		return http.SameSiteLaxMode
	}
	switch strings.ToLower(r.Header.Get("Sec-Fetch-Site")) {
	case "cross-site":
		return http.SameSiteNoneMode
	case "same-origin", "same-site", "none":
		return http.SameSiteLaxMode
	}
	if o := strings.ToLower(strings.TrimRight(r.Header.Get("Origin"), "/")); o != "" && o != "null" && b.origin != "" && o != b.origin {
		return http.SameSiteNoneMode
	}
	return http.SameSiteLaxMode
}

// setBindCookie sets the binding cookie of a successful Start on the response.
func setBindCookie(w http.ResponseWriter, r *http.Request, res StartResult) {
	b := res.bind
	if b.name == "" {
		return
	}
	http.SetCookie(w, &http.Cookie{Name: b.name, Value: b.value, Path: b.path, MaxAge: b.maxAge, HttpOnly: true, Secure: b.secure,
		SameSite: bindSameSite(r, b)})
	w.Header().Set("Cache-Control", "no-store")
}

// takeBindCookie reads the binding cookie of the callback's state: its name and value ("" when absent). The callback
// expires it (expireBindCookie) once the state's redirect URI is known.
func takeBindCookie(r *http.Request, state string) (name, value string) {
	if state == "" || len(state) > 200 {
		return "", ""
	}
	name = bindCookieName(hashState(state))
	c, err := r.Cookie(name)
	if err != nil {
		return "", ""
	}
	return name, c.Value
}

// expireBindCookie expires a binding cookie with the attributes Start set it with (hosting-topology.md EDGE-12): its
// Path and Secure come from the state's redirect URI, as in newBindCookie, never from the request, which a
// TLS-terminating load balancer (r.TLS nil) or a path-rewriting proxy changes; SameSite=None when Secure, so the
// deletion also matches a cookie a cross-site Start set. redirectURI "" (the state did not resolve): CallbackPath, and
// Secure when the request itself came over TLS.
func expireBindCookie(w http.ResponseWriter, r *http.Request, name, redirectURI string) {
	path, secure, _ := bindScope(redirectURI)
	if redirectURI == "" {
		secure = r.TLS != nil
	}
	same := http.SameSiteLaxMode
	if secure {
		same = http.SameSiteNoneMode
	}
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: path, MaxAge: -1, HttpOnly: true, Secure: secure, SameSite: same})
}

// bound reports whether the callback came from the browser that started the round trip.
func (st stateRow) bound(nonce string) bool {
	return nonce != "" && st.BindHash != "" && hmac.Equal([]byte(bindDigest(nonce)), []byte(st.BindHash))
}

// pendingGrant is the sealed form of a commerce.Grant (whose secrets are not serialised by its own JSON tags).
type pendingGrant struct {
	AccessToken  string            `json:"access_token"`
	RefreshToken string            `json:"refresh_token,omitempty"`
	ExpiresAt    *time.Time        `json:"expires_at,omitempty"`
	Scopes       []string          `json:"scopes,omitempty"`
	AccountID    string            `json:"account_id,omitempty"`
	AccountName  string            `json:"account_name,omitempty"`
	ShopDomain   string            `json:"shop_domain,omitempty"`
	Extra        map[string]string `json:"extra,omitempty"`
	UserID       string            `json:"user_id,omitempty"`
}

func (s *service) sealPending(tid uuid.UUID, st stateRow, g commerce.Grant) (string, string, error) {
	sealed, err := s.d.Vault.SealJSON(tid, pendingPurpose(st.ID), pendingGrant{AccessToken: g.AccessToken, RefreshToken: g.RefreshToken,
		ExpiresAt: g.ExpiresAt, Scopes: g.Scopes, AccountID: g.AccountID, AccountName: g.AccountName, ShopDomain: g.ShopDomain,
		Extra: g.Extra, UserID: g.UserID})
	if err != nil {
		return "", "", apperr.Internal(err)
	}
	account := cleanText(orDefault(g.AccountName, orDefault(g.ShopDomain, g.AccountID)), 400)
	return sealed, account, nil
}

func (s *service) openPending(tid uuid.UUID, st stateRow) (commerce.Grant, error) {
	var p pendingGrant
	if err := s.d.Vault.OpenJSON(tid, pendingPurpose(st.ID), st.SealedPending, &p); err != nil {
		return commerce.Grant{}, apperr.Internal(err)
	}
	return commerce.Grant{AccessToken: p.AccessToken, RefreshToken: p.RefreshToken, ExpiresAt: p.ExpiresAt, Scopes: p.Scopes,
		AccountID: p.AccountID, AccountName: p.AccountName, ShopDomain: p.ShopDomain, Extra: p.Extra, UserID: p.UserID}, nil
}

// newConfirmToken returns a one-time confirmation token and its digest.
func newConfirmToken() (string, string, error) {
	tok, err := commerce.NewState()
	if err != nil {
		return "", "", apperr.Internal(err)
	}
	return tok, confirmDigest(tok), nil
}

// parkForConfirmation keeps g sealed on st; with confirm, a confirmation token is issued (returned) for the browser.
func (s *service) parkForConfirmation(ctx context.Context, tid uuid.UUID, st stateRow, g commerce.Grant, confirm bool) (string, error) {
	sealed, account, err := s.sealPending(tid, st, g)
	if err != nil {
		return "", err
	}
	tok, digest := "", ""
	if confirm {
		if tok, digest, err = newConfirmToken(); err != nil {
			return "", err
		}
	}
	now := s.now()
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if err := parkGrant(ctx, tx, st.ID, sealed, account, digest, now); err != nil {
			return err
		}
		if !confirm {
			// WooCommerce's key POST: nothing the workspace can read may reveal that the keys arrived (an audit row
			// would tell a starter when to race the shop owner's browser back to the callback)
			return nil
		}
		return s.audit(ctx, tx, "connect.connection.pending", "connect.oauth_state", st.ID.String(), nil,
			map[string]any{"platform": st.Platform, "account": account})
	})
	return tok, err
}

// completeGrant turns a grant into the connection (or renews the reconnected one): "connected" | "reconnected".
func (s *service) completeGrant(ctx context.Context, tid uuid.UUID, prof commerce.Profile, st stateRow, g commerce.Grant) (Connection, string, error) {
	if st.ReconnectID != nil { // reconnect.go: same connection, same account, new credentials
		c, err := s.reconnectConnection(ctx, tid, prof, st, g)
		if err != nil {
			return Connection{}, "", err
		}
		s.afterConnect(ctx, tid, c)
		return c, "reconnected", nil
	}
	c, err := s.createConnection(ctx, tid, prof, st, g, "oauth")
	if err != nil {
		return Connection{}, "", err
	}
	s.afterConnect(ctx, tid, c)
	return c, "connected", nil
}

// actorKey is "type:id" of an actor string ("user:<id> (Name)" → "user:<id>").
func actorKey(s string) string {
	if i := strings.Index(s, " ("); i > 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// PendingConsent describes a connect request waiting for its starter's confirmation (never any credential).
type PendingConsent struct {
	Platform     commerce.Platform `json:"platform"`
	PlatformName string            `json:"platform_name"`
	Account      string            `json:"account"`
	DisplayName  string            `json:"display_name,omitempty"`
	ShopDomain   string            `json:"shop_domain,omitempty"`
	ConnectionID *uuid.UUID        `json:"connection_id,omitempty"` // a reconnect of this connection
	Reconnect    bool              `json:"reconnect"`
	StartedAt    time.Time         `json:"started_at"`
	ExpiresAt    time.Time         `json:"expires_at"`
	// Verification (P2k): the shop code the starter must type (WooCommerce), never the code itself.
	Verification *PendingVerification `json:"verification,omitempty"`
}

// ConsentResult is the answer of a confirmation.
type ConsentResult struct {
	Outcome    string     `json:"outcome" ts:"'connected' | 'reconnected'"` // connected | reconnected
	Connection Connection `json:"connection"`
}

// ConsentInput carries the one-time confirmation token from ?confirm= (and, for WooCommerce, the code shown in the
// shop, P2k).
type ConsentInput struct {
	Confirm string `json:"confirm"`
	Code    string `json:"code,omitempty"`
}

// pendingFor loads the pending consent of a token for the caller; take=true consumes it (confirm / decline).
func (s *service) pendingFor(ctx context.Context, tid uuid.UUID, token string, take bool) (stateRow, error) {
	token = strings.TrimSpace(token)
	if token == "" || len(token) > 200 {
		return stateRow{}, apperr.Invalid("confirmation required", apperr.Field("confirm", "required", "the confirm value from the console URL"))
	}
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return stateRow{}, err
	}
	actor := actorKey(audit.ActorFrom(ctx).String())
	now := s.now()
	var st stateRow
	expired := false
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if st, err = stateByConfirm(ctx, tx, confirmDigest(token)); err != nil {
			return err
		}
		if st.ConnectionID != nil || st.SealedPending == "" {
			return apperr.Conflict("consent_answered", "this connection request was already answered")
		}
		if st.PendingAt == nil || now.After(st.PendingAt.Add(confirmWindow)) {
			expired = true
			return dropPending(ctx, tx, st.ID) // committed: the grant is forgotten
		}
		if actorKey(st.CreatedBy) != actor {
			return apperr.Forbidden("not_the_starter", "only the person who started this connection request can confirm it")
		}
		if take {
			return dropPending(ctx, tx, st.ID)
		}
		return nil
	})
	if err == nil && expired {
		return st, apperr.Conflict("consent_expired", "this connection request expired; start again")
	}
	return st, err
}

// Pending describes the request a confirmation token stands for.
func (s *service) Pending(ctx context.Context, tid uuid.UUID, token string) (PendingConsent, error) {
	st, err := s.pendingFor(ctx, tid, token, false)
	if err != nil {
		return PendingConsent{}, err
	}
	prof, _ := commerce.ProfileOf(st.Platform)
	return PendingConsent{Platform: st.Platform, PlatformName: prof.Name, Account: st.PendingAccount, DisplayName: st.DisplayName,
		ShopDomain: st.ShopDomain, ConnectionID: st.ReconnectID, Reconnect: st.ReconnectID != nil, StartedAt: st.ExpiresAt.Add(-stateTTL),
		ExpiresAt: st.PendingAt.Add(confirmWindow), Verification: verificationView(st)}, nil
}

// Confirm completes a pending connect request: the signed-in starter says "yes, connect this account here" (with
// the code shown in the shop for WooCommerce, P2k: checked before the request is consumed).
func (s *service) Confirm(ctx context.Context, tid uuid.UUID, token, code string) (ConsentResult, error) {
	pre, err := s.pendingFor(ctx, tid, token, false)
	if err != nil {
		return ConsentResult{}, err
	}
	if err := s.checkShopCode(ctx, tid, pre, code); err != nil {
		return ConsentResult{}, err
	}
	st, err := s.pendingFor(ctx, tid, token, true)
	if err != nil {
		return ConsentResult{}, err
	}
	prof, err := profileOf(st.Platform)
	if err != nil {
		return ConsentResult{}, err
	}
	g, err := s.openPending(tid, st)
	if err != nil {
		return ConsentResult{}, err
	}
	c, outcome, err := s.completeGrant(ctx, tid, prof, st, g)
	if err != nil {
		return ConsentResult{}, err
	}
	if st.verificationRequired() {
		s.removeShopCode(ctx, tid, c, st)
		_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			return s.audit(ctx, tx, "connect.connection.shop_code_verified", "connect.connection", c.ID.String(), nil,
				map[string]any{"platform": c.Platform})
		})
	}
	if c, err = s.Detail(ctx, tid, c.ID); err != nil {
		return ConsentResult{}, err
	}
	return ConsentResult{Outcome: outcome, Connection: c}, nil
}

// Decline drops a pending connect request (nothing is stored).
func (s *service) Decline(ctx context.Context, tid uuid.UUID, token string) error {
	st, err := s.pendingFor(ctx, tid, token, true)
	if err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		return s.audit(ctx, tx, "connect.connection.declined", "connect.oauth_state", st.ID.String(), nil, map[string]any{"platform": st.Platform})
	})
}

// --- HTTP ------------------------------------------------------------------------------------------------------

func (m *Module) consentRoutes(r chi.Router) {
	manage := httpx.Require(PermManage)
	r.With(manage).Post("/consent/pending", httpx.H(m.consentPending))
	r.With(manage).Post("/consent/confirm", httpx.H(m.consentConfirm))
	r.With(manage).Post("/consent/decline", httpx.H(m.consentDecline))
}

func (m *Module) consentPending(w http.ResponseWriter, r *http.Request) error {
	var in ConsentInput
	tid, err := httpx.TenantAndBody(r, &in)
	if err != nil {
		return err
	}
	v, err := m.svc.Pending(r.Context(), tid, in.Confirm)
	return httpx.Reply(w, v, err)
}

func (m *Module) consentConfirm(w http.ResponseWriter, r *http.Request) error {
	var in ConsentInput
	tid, err := httpx.TenantAndBody(r, &in)
	if err != nil {
		return err
	}
	v, err := m.svc.Confirm(r.Context(), tid, in.Confirm, in.Code)
	return httpx.Reply(w, v, err)
}

func (m *Module) consentDecline(w http.ResponseWriter, r *http.Request) error {
	var in ConsentInput
	tid, err := httpx.TenantAndBody(r, &in)
	if err != nil {
		return err
	}
	if err := m.svc.Decline(r.Context(), tid, in.Confirm); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
