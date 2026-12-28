package identity

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// The authorization endpoint and the consent screen's API. GET /oauth/authorize validates the request, keeps it for
// 10 minutes and sends the browser to the console's consent screen; the signed-in owner's decision (POST
// /v1/identity/oauth/requests/{id}) creates the grant and the one-time code and answers the URL to send the browser
// back to the assistant.

// pendingAuth is an authorization request waiting for the owner's decision (cache, 10 minutes, decided once).
type pendingAuth struct {
	ID            string    `json:"id"`
	ClientID      string    `json:"client_id"`
	RedirectURI   string    `json:"redirect_uri"`
	State         string    `json:"state"`
	CodeChallenge string    `json:"code_challenge"`
	Scopes        []string  `json:"scopes"`
	Resource      string    `json:"resource"`
	CreatedAt     time.Time `json:"created_at"`
}

func pendingKey(id string) string { return "identity:oauth:request:" + id }

var challengeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{43,128}$`)

// parseScopes keeps the MCP scopes a client asked for (unknown ones are an error; none = both, the consent screen
// lets the owner untick writing).
func parseScopes(raw string) ([]string, bool) {
	if strings.TrimSpace(raw) == "" {
		return append([]string(nil), OAuthScopes...), true
	}
	var out []string
	for _, sc := range strings.Fields(raw) {
		switch {
		case slices.Contains(OAuthScopes, sc):
			if !slices.Contains(out, sc) {
				out = append(out, sc)
			}
		case sc == "offline_access": // refresh tokens are always issued
		default:
			return nil, false
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	slices.SortFunc(out, func(a, b string) int { return slices.Index(OAuthScopes, a) - slices.Index(OAuthScopes, b) })
	return out, true
}

// authRedirect builds the redirect back to the client with RFC 9207's iss and the client's state.
func (s *service) authRedirect(redirectURI string, params map[string]string, state string) string {
	u, _ := url.Parse(redirectURI)
	q := u.Query()
	for k, v := range params {
		q.Set(k, v)
	}
	if state != "" {
		q.Set("state", state)
	}
	q.Set("iss", s.issuer())
	u.RawQuery = q.Encode()
	return u.String()
}

// serveAuthorize is GET /oauth/authorize (RFC 6749 §4.1.1 with OAuth 2.1's PKCE and RFC 8707's resource).
func (s *service) serveAuthorize(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	c, err := s.client(ctx, q.Get("client_id"))
	if errors.Is(err, errUnknownClient) {
		writeOAuthPage(w, "The application asking for access is not registered with Owletly.")
		return
	}
	if err != nil {
		httpx.Log(ctx).Error("identity: oauth authorize", "err", err)
		writeOAuthPage(w, "Owletly could not check the application asking for access. Try again in a minute.")
		return
	}
	redirect := q.Get("redirect_uri")
	if redirect == "" && len(c.RedirectURIs) == 1 {
		redirect = c.RedirectURIs[0]
	}
	if !slices.Contains(c.RedirectURIs, redirect) { // exact match, never a redirect to an unregistered address
		writeOAuthPage(w, "The address the application wants to return to is not one it registered.")
		return
	}
	state := q.Get("state")
	// fail never sends the browser on by itself. Anyone can register a client (dynamic registration, a metadata
	// document) and so choose its redirect URIs: an automatic redirect here would make Owletly an open redirector
	// for any link an attacker sends (RFC 9700 §4.11.2: redirect automatically only to a redirect URI the server
	// trusts). The page names the error and offers a plain link back to the application's address, shown by host,
	// so the person decides; the error parameters ride on that link as RFC 6749 §4.1.2.1 has them.
	fail := func(code, desc string) {
		back := s.authRedirect(redirect, map[string]string{"error": code, "error_description": desc}, state)
		host := ""
		if u, err := url.Parse(redirect); err == nil {
			host = u.Host
		}
		writeOAuthErrorPage(w, "The application's request could not be accepted: "+desc+".", back, host)
	}
	if c.Blocked { // a blocked client gets no way back to its own address, not even a link
		writeOAuthPage(w, "Owletly has blocked the application asking for access.")
		return
	}
	if !s.oauthOn(ctx, uuid.Nil) {
		fail("temporarily_unavailable", "AI-assistant sign-in is switched off")
		return
	}
	if q.Get("response_type") != "code" {
		fail("unsupported_response_type", "only response_type=code is supported")
		return
	}
	if q.Get("code_challenge_method") != "S256" || !challengeRe.MatchString(q.Get("code_challenge")) {
		fail("invalid_request", "PKCE is required: code_challenge with code_challenge_method=S256")
		return
	}
	scopes, ok := parseScopes(q.Get("scope"))
	if !ok {
		fail("invalid_scope", "the scopes are mcp:read and mcp:write")
		return
	}
	resource := s.mcpResource()
	if raw := q.Get("resource"); raw != "" {
		if resource = s.canonicalResource(raw); resource == "" {
			fail("invalid_target", "this server issues tokens only for its MCP server "+s.mcpResource())
			return
		}
	}
	id, err := auth.GenerateOAuthToken("req_")
	if err != nil {
		fail("server_error", "Owletly could not start the sign-in; try again")
		return
	}
	p := pendingAuth{ID: id.Secret, ClientID: c.ClientID, RedirectURI: redirect, State: truncate(state, 500), CodeChallenge: q.Get("code_challenge"),
		Scopes: scopes, Resource: resource, CreatedAt: s.d.Clock.Now()}
	b, _ := json.Marshal(p)
	if err := s.d.Cache.Set(ctx, pendingKey(p.ID), b, oauthRequestTTL); err != nil {
		fail("temporarily_unavailable", "try again in a minute")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.consentPage(ctx, p.ID), http.StatusFound)
}

// --- the consent screen's API (/v1/identity/oauth, a signed-in person with identity.api_key.manage) ----------------

// ScopeChoice is one scope on the consent screen.
type ScopeChoice struct {
	Scope       string `json:"scope" ts:"'mcp:read' | 'mcp:write'"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Requested   bool   `json:"requested"`
}

// RoleChoice is one role the owner may give the assistant.
type RoleChoice struct {
	Role        rbac.Role `json:"role"`
	Description string    `json:"description"`
}

// ConsentRequest is GET /v1/identity/oauth/requests/{id}: everything the consent screen shows.
type ConsentRequest struct {
	ID     string `json:"id"`
	Client struct {
		ClientID string     `json:"client_id"`
		Name     string     `json:"name"`
		URI      string     `json:"uri,omitempty"`
		LogoURI  string     `json:"logo_uri,omitempty"`
		Kind     clientKind `json:"kind"`
		// Domain: for a metadata-document client, the host that published it (its identity is that https URL).
		Domain string `json:"domain,omitempty"`
	} `json:"client"`
	// RedirectHost is where the browser goes back to; the screen shows it plainly (MCP security considerations).
	RedirectHost string `json:"redirect_host"`
	// LocalRedirect: the assistant runs on this computer (localhost); warn that only the person who started it should
	// approve.
	LocalRedirect bool          `json:"local_redirect"`
	Scopes        []ScopeChoice `json:"scopes"`
	Workspace     TenantView    `json:"workspace" ts:"{ id: ID; slug: string; name: string; roles: Role[] }"`
	DefaultRole   rbac.Role     `json:"default_role"`
	Roles         []RoleChoice  `json:"roles"`
	Resource      string        `json:"resource"`
	ExpiresAt     time.Time     `json:"expires_at"`
	Notes         []string      `json:"notes"`
}

// ConsentDecision is POST /v1/identity/oauth/requests/{id}.
type ConsentDecision struct {
	Approve bool `json:"approve" ts:"!"`
	// Scopes: a subset of the requested ones (empty = all requested).
	Scopes []string `json:"scopes" ts:"('mcp:read' | 'mcp:write')[]"`
	// Role: Sales by default (NEW-18); Admin to publish listings; never Owner.
	Role rbac.Role `json:"role"`
}

// ConsentResult tells the console where to send the browser.
type ConsentResult struct {
	RedirectTo string      `json:"redirect_to"`
	Grant      *APIKeyView `json:"grant,omitempty"`
}

var scopeText = map[string][2]string{
	ScopeMCPRead:  {"Look", "See orders, products and stock, customer conversations, sales channels and payouts. Phone numbers and street addresses stay hidden."},
	ScopeMCPWrite: {"Look and act", "Also adjust stock, create orders, reply to customers and publish listings, within the role below. Every action is logged, and orders above your confirmation amount wait for you in the console."},
}

// consentRoles are the roles an assistant may get (never the owner).
var consentRoles = []string{rbac.Sales, rbac.Viewer, rbac.Admin, rbac.Accountant, rbac.Warehouse, rbac.Marketer}

func defaultRoleFor(scopes []string) string {
	if slices.Contains(scopes, ScopeMCPWrite) {
		return DefaultKeyRole
	}
	return rbac.Viewer
}

// consentCaller checks the consent API's caller: a person (not an API key) in a workspace who may manage keys.
func consentCaller(ctx context.Context) (httpx.Principal, error) {
	p := httpx.MustPrincipal(ctx)
	if p.IsAPIKey() || p.UserID == uuid.Nil {
		return p, apperr.Forbidden("api_key_not_allowed", "only a signed-in person can connect an AI assistant")
	}
	return p, nil
}

func (s *service) pending(ctx context.Context, id string) (pendingAuth, error) {
	var p pendingAuth
	b, ok, err := s.d.Cache.Get(ctx, pendingKey(id))
	if err != nil {
		return p, err
	}
	if !ok || json.Unmarshal(b, &p) != nil {
		return p, &apperr.Error{Kind: apperr.KindNotFound, Code: "oauth_request_expired",
			Message: "this connection request has expired or was already answered; start again from your AI assistant"}
	}
	return p, nil
}

// ConsentRequestOf is GET /v1/identity/oauth/requests/{id}.
func (s *service) ConsentRequestOf(ctx context.Context, id string) (ConsentRequest, error) {
	p, err := consentCaller(ctx)
	if err != nil {
		return ConsentRequest{}, err
	}
	pa, err := s.pending(ctx, id)
	if err != nil {
		return ConsentRequest{}, err
	}
	c, err := s.client(ctx, pa.ClientID)
	if err != nil {
		return ConsentRequest{}, apperr.NotFound("oauth client", pa.ClientID)
	}
	t, err := s.d.Platform.Tenancy.GetTenant(ctx, p.TenantID)
	if err != nil {
		return ConsentRequest{}, err
	}
	out := ConsentRequest{ID: pa.ID, Workspace: TenantView{ID: t.ID, Slug: t.Slug, Name: t.Name, Roles: p.Roles}, Resource: pa.Resource,
		ExpiresAt: pa.CreatedAt.Add(oauthRequestTTL), DefaultRole: defaultRoleFor(pa.Scopes), Notes: []string{}}
	out.Client.ClientID, out.Client.Name, out.Client.URI, out.Client.LogoURI, out.Client.Kind = c.ClientID, c.Name, c.ClientURI, c.LogoURI, c.Kind
	if c.Kind == clientMetadata {
		if u, err := url.Parse(c.ClientID); err == nil {
			out.Client.Domain = u.Hostname()
		}
	}
	if u, err := url.Parse(pa.RedirectURI); err == nil {
		out.RedirectHost, out.LocalRedirect = u.Host, isLoopbackHost(u.Hostname())
	}
	for _, sc := range OAuthScopes {
		out.Scopes = append(out.Scopes, ScopeChoice{Scope: sc, Title: scopeText[sc][0], Description: scopeText[sc][1], Requested: slices.Contains(pa.Scopes, sc)})
	}
	for _, r := range consentRoles {
		out.Roles = append(out.Roles, RoleChoice{Role: r, Description: rbac.Descriptions[r]})
	}
	if out.LocalRedirect {
		out.Notes = append(out.Notes, "This assistant runs on a computer (it returns to "+out.RedirectHost+"). Approve only if you started the connection yourself, on this computer.")
	}
	if c.Kind == clientDynamic {
		out.Notes = append(out.Notes, "Owletly cannot verify who made this application: check that the name and the return address are the assistant you are connecting.")
	}
	out.Notes = append(out.Notes, "You can disconnect the assistant at any time under Developer → API keys.")
	return out, nil
}

// DecideConsent is POST /v1/identity/oauth/requests/{id}: deny (back to the assistant with access_denied) or approve
// (a grant with the chosen scopes and role, replacing this person's earlier grant to the same assistant in this
// workspace, and a one-time code).
func (s *service) DecideConsent(ctx context.Context, id string, in ConsentDecision) (ConsentResult, error) {
	p, err := consentCaller(ctx)
	if err != nil {
		return ConsentResult{}, err
	}
	pa, err := s.pending(ctx, id)
	if err != nil {
		return ConsentResult{}, err
	}
	c, err := s.client(ctx, pa.ClientID)
	if err != nil {
		return ConsentResult{}, apperr.NotFound("oauth client", pa.ClientID)
	}
	if c.Blocked {
		return ConsentResult{}, apperr.Forbidden("oauth_client_blocked", "Owletly has blocked this application")
	}
	if !s.oauthOn(ctx, p.TenantID) {
		return ConsentResult{}, apperr.Forbidden("oauth_disabled", "AI-assistant sign-in is switched off for this workspace")
	}
	if !s.d.Flags.Enabled(ctx, p.TenantID, FlagAPIKeys) {
		return ConsentResult{}, apperr.Forbidden("api_keys_disabled", "API keys and assistants are switched off for this workspace")
	}
	scopes := pa.Scopes
	if in.Approve && len(in.Scopes) > 0 {
		scopes = nil
		for _, sc := range in.Scopes {
			if !slices.Contains(pa.Scopes, sc) {
				return ConsentResult{}, apperr.Invalid("scope not requested", apperr.Field("scopes", "not_requested", sc+" was not requested by the assistant"))
			}
			if !slices.Contains(scopes, sc) {
				scopes = append(scopes, sc)
			}
		}
	}
	role := strings.ToLower(strings.TrimSpace(in.Role))
	if role == "" {
		role = defaultRoleFor(scopes)
	}
	if in.Approve {
		if role == rbac.Owner {
			return ConsentResult{}, checkKeyPolicy([]string{rbac.Owner}, scopes)
		}
		if !slices.Contains(consentRoles, role) {
			return ConsentResult{}, apperr.Invalid("unknown role", apperr.Field("role", "invalid_role", "choose one of "+strings.Join(consentRoles, ", ")))
		}
		// never more than the approving person holds now
		if mine := s.rbac.ForRoles(p.Roles); !mine.IsAll() {
			for _, perm := range s.rbac.ForRoles([]string{role}).Keys() {
				if !mine.Allows(perm) {
					return ConsentResult{}, apperr.Forbidden("role_exceeds_yours", "you cannot give an assistant more access than you have").WithMeta("permission", perm)
				}
			}
		}
	}
	// decided once: a second click, a second tab or a replayed POST gets nothing
	if n, err := s.d.Cache.Incr(ctx, pendingKey(id)+":decided", oauthRequestTTL); err != nil || n != 1 {
		return ConsentResult{}, apperr.Conflict("oauth_request_decided", "this connection request was already answered")
	}
	_ = s.d.Cache.Del(ctx, pendingKey(id))
	redirectHost := ""
	if u, err := url.Parse(pa.RedirectURI); err == nil {
		redirectHost = u.Host
	}
	if !in.Approve {
		err := s.d.DB.InTenantTx(ctx, p.TenantID, func(tx pgx.Tx) error {
			return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.oauth.consent_denied", Resource: "identity.oauth_client",
				ResourceID: truncate(c.ClientID, 200), After: map[string]any{"client_name": c.Name, "redirect_host": redirectHost}})
		})
		if err != nil {
			return ConsentResult{}, err
		}
		return ConsentResult{RedirectTo: s.authRedirect(pa.RedirectURI, map[string]string{"error": "access_denied",
			"error_description": "the owner declined"}, pa.State)}, nil
	}
	code, err := auth.GenerateOAuthToken(auth.OAuthCodePrefix)
	if err != nil {
		return ConsentResult{}, err
	}
	unusable, err := auth.GenerateAPIKey() // the grant's key_hash: random, never shown to anyone
	if err != nil {
		return ConsentResult{}, err
	}
	now := s.d.Clock.Now()
	uid, cid := p.UserID, c.ClientID
	name := truncate(c.Name, 100)
	g := APIKeyView{ID: ids.New(), Name: name, Prefix: oauthGrantPrefix, Roles: []string{role}, Scopes: scopes, CreatedBy: &uid,
		CreatedAt: now, OAuthClientID: &cid, OAuthClientName: c.Name}
	g.decorate()
	var replaced []string
	err = s.d.DB.InTenantTx(ctx, p.TenantID, func(tx pgx.Tx) error {
		// this person's earlier connection of the same assistant in this workspace is superseded
		rows, err := tx.Query(ctx, `UPDATE identity.api_keys SET revoked_at=$3 WHERE oauth_client_id=$1 AND created_by=$2 AND revoked_at IS NULL
			RETURNING key_hash`, cid, uid, now)
		if err != nil {
			return err
		}
		for rows.Next() {
			var h string
			if err := rows.Scan(&h); err != nil {
				rows.Close()
				return err
			}
			replaced = append(replaced, h)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if err := s.st.insertKey(ctx, tx, p.TenantID, g, unusable.Hash); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO identity.oauth_codes (code_hash, tenant_id, api_key_id, client_id, redirect_uri, code_challenge,
				scopes, resource, created_at, expires_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
			code.Hash, p.TenantID, g.ID, cid, pa.RedirectURI, pa.CodeChallenge, scopes, pa.Resource, now, now.Add(oauthCodeTTL)); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.oauth.consent_granted", Resource: "identity.api_key",
			ResourceID: g.ID.String(), After: map[string]any{"client_id": truncate(cid, 200), "client_name": c.Name, "client_kind": c.Kind,
				"scopes": scopes, "roles": g.Roles, "redirect_host": redirectHost, "replaced_grants": len(replaced)}}); err != nil {
			return err
		}
		return s.d.Bus.PublishTx(ctx, tx, mustEvent(p.TenantID, EventAPIKeyCreated, g.ID.String(),
			map[string]any{"api_key_id": g.ID, "name": g.Name, "roles": g.Roles, "scopes": scopes, "kind": KeyKindOAuth}))
	})
	if err != nil {
		return ConsentResult{}, err
	}
	for _, h := range replaced {
		s.forgetKey(ctx, h)
	}
	return ConsentResult{RedirectTo: s.authRedirect(pa.RedirectURI, map[string]string{"code": code.Secret}, pa.State), Grant: &g}, nil
}

// consentRoutes mounts the consent screen's API under /v1/identity (RequireTenant applied by the caller).
func (m *Module) consentRoutes(r chi.Router) {
	r.With(httpx.Require(PermAPIKeyManage)).Get("/oauth/requests/{id}", httpx.H(func(w http.ResponseWriter, r *http.Request) error {
		out, err := m.svc.ConsentRequestOf(r.Context(), chi.URLParam(r, "id"))
		return httpx.Reply(w, out, err)
	}))
	r.With(httpx.Require(PermAPIKeyManage)).Post("/oauth/requests/{id}", httpx.H(func(w http.ResponseWriter, r *http.Request) error {
		var in ConsentDecision
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
		out, err := m.svc.DecideConsent(r.Context(), chi.URLParam(r, "id"), in)
		if err != nil {
			return err
		}
		httpx.NoReplay(w, r) // the redirect carries a one-time code
		return httpx.OK(w, out)
	}))
}
