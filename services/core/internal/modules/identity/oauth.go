package identity

import (
	"context"
	"encoding/json"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// Owletly as an OAuth 2.1 authorization server for its MCP server (founders' NEW-27 "build the AI-assistant login",
// D-1109, alpha-plan P2q), so Claude.ai, ChatGPT and other MCP clients connect with a sign-in and a consent screen
// instead of a pasted API key or a bridge. Pinned to the MCP authorization specification 2026-07-28
// (https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization, fetched 2026-12-07), the same
// revision the MCP server speaks:
//
//   - discovery: the MCP server (connect) answers 401 with WWW-Authenticate resource_metadata=… and serves RFC 9728
//     protected-resource metadata naming this server; this server serves RFC 8414 metadata at
//     /.well-known/oauth-authorization-server (issuer = the public API origin, OWLETLY_PUBLIC_API_URL).
//   - clients: Client ID Metadata Documents (an https client_id fetched through the SSRF-guarded client; the
//     specification's SHOULD) and RFC 7591 dynamic registration (deprecated by 2026-07-28 but what today's
//     connectors use); pre-registration is not offered.
//   - authorization code + PKCE (S256 only, required), exact redirect URIs (https, or http on localhost), RFC 8707
//     resource indicators (the token's audience is the MCP server; it never works on the REST API), RFC 9207 iss on
//     every authorization response, state echoed.
//   - the consent screen is the console's (/oauth/consent?request=…): it reads GET /v1/identity/oauth/requests/{id}
//     and posts the owner's decision (scopes mcp:read / mcp:write, a role: Sales by default, Admin by choice, never
//     Owner). An approval is a grant: an API-key row without a secret (migration 0005), listed and revoked in the
//     console like any key.
//   - tokens: opaque, hashed; access tokens short-lived (oauth.access_token_minutes, 60), refresh tokens rotated on
//     every use with reuse detection (a refresh token used twice revokes its family), RFC 7009 revocation.
//   - audit: client registration, consent granted / denied, code and refresh-token reuse, revocation, blocked clients.

// OAuth manifest keys.
const (
	FlagOAuth              = "identity.oauth"
	JobOAuthPrune          = "identity.oauth_prune"
	ActionOAuthClients     = "identity.oauth_clients"
	ActionOAuthBlockClient = "identity.oauth_block_client"
)

// OAuthScopes are the scopes an assistant may be granted (the MCP server's; REST scopes never go to OAuth clients).
var OAuthScopes = []string{ScopeMCPRead, ScopeMCPWrite}

const (
	oauthCodeTTL     = 60 * time.Second
	oauthRequestTTL  = 10 * time.Minute
	oauthMaxBody     = 16 << 10
	oauthGrantPrefix = "owletly_oauth"
)

// OAuthSettings is identity's settings object "oauth" (global only).
type OAuthSettings struct {
	AccessTokenMinutes      int    `json:"access_token_minutes"`
	RefreshTokenDays        int    `json:"refresh_token_days"`
	DynamicRegistration     bool   `json:"dynamic_registration"`
	ClientMetadataDocuments bool   `json:"client_metadata_documents"`
	ConsentURL              string `json:"consent_url"`
	RegistrationsPerHour    int    `json:"registrations_per_ip_per_hour"`
}

var oauthSettingsSchema = map[string]any{"type": "object", "additionalProperties": false, "x-global-only": true,
	"description": "AI-assistant sign-in: Owletly as the OAuth 2.1 authorization server of its MCP server (NEW-27; open-platform.md §4.4).",
	"properties": map[string]any{
		"access_token_minutes": map[string]any{"type": "integer", "minimum": 5, "maximum": 1440,
			"description": "Lifetime of an assistant's access token; it renews itself with its refresh token."},
		"refresh_token_days": map[string]any{"type": "integer", "minimum": 1, "maximum": 365,
			"description": "A refresh token not used for this long expires; the owner then connects the assistant again."},
		"dynamic_registration": map[string]any{"type": "boolean",
			"description": "Accept RFC 7591 dynamic client registration (POST /oauth/register), which Claude.ai and ChatGPT connectors use."},
		"client_metadata_documents": map[string]any{"type": "boolean",
			"description": "Accept https client ids that point to a client metadata document (fetched through the SSRF guard)."},
		"consent_url": map[string]any{"type": "string", "maxLength": 200, "pattern": `^(https?://[^/?#\s]+)?$`,
			"description": "Origin of the merchant console that shows the consent screen (empty = derived: app.<domain>, or the dev console)."},
		"registrations_per_ip_per_hour": map[string]any{"type": "integer", "minimum": 1, "maximum": 1000,
			"description": "Dynamic client registrations per client address per hour."},
	}}

var oauthSettingsDefaults = map[string]any{"access_token_minutes": 60, "refresh_token_days": 30, "dynamic_registration": true,
	"client_metadata_documents": true, "consent_url": "", "registrations_per_ip_per_hour": 20}

func (s *service) oauthSettings(ctx context.Context) OAuthSettings {
	o := s.settings(ctx, uuid.Nil).OAuth
	if o.AccessTokenMinutes <= 0 {
		o.AccessTokenMinutes = 60
	}
	if o.RefreshTokenDays <= 0 {
		o.RefreshTokenDays = 30
	}
	if o.RegistrationsPerHour <= 0 {
		o.RegistrationsPerHour = 20
	}
	return o
}

// issuer is the authorization server's identifier (RFC 8414): the public API origin, no path, no trailing slash.
func (s *service) issuer() string { return strings.TrimRight(s.d.Config.APIBaseURL(), "/") }

// mcpResource is the canonical URI of the MCP server (RFC 8707 resource; MCP "Canonical Server URI").
func (s *service) mcpResource() string { return s.issuer() + "/mcp" }

// canonicalResource maps a client's resource parameter onto the MCP server's canonical URI ("" = refused). The MCP
// URL and the bare API origin both name it; scheme and host compare case-insensitively, a trailing slash is ignored.
func (s *service) canonicalResource(raw string) string {
	norm := func(v string) string {
		u, err := url.Parse(strings.TrimSpace(v))
		if err != nil || u.Scheme == "" || u.Host == "" || u.Fragment != "" || u.RawQuery != "" {
			return ""
		}
		return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + strings.TrimRight(u.EscapedPath(), "/")
	}
	got := norm(raw)
	if got != "" && (got == norm(s.mcpResource()) || got == norm(s.issuer())) {
		return s.mcpResource()
	}
	return ""
}

// consentPage is the console's consent screen for a pending authorization request.
func (s *service) consentPage(ctx context.Context, requestID string) string {
	origin := strings.TrimRight(s.oauthSettings(ctx).ConsentURL, "/")
	if origin == "" {
		origin = s.consoleOrigin()
	}
	return origin + "/oauth/consent?request=" + url.QueryEscape(requestID)
}

// consoleOrigin derives the merchant console's origin: pay.<domain> → app.<domain> (NEW-2), else the console's
// credentialed CORS origin, else the dev console.
func (s *service) consoleOrigin() string {
	if u, err := url.Parse(s.d.Config.PublicBaseURL); err == nil && strings.HasPrefix(u.Host, "pay.") {
		return u.Scheme + "://app." + strings.TrimPrefix(u.Host, "pay.")
	}
	for _, o := range s.d.Config.CORSCredentialOrigins {
		if o = strings.TrimRight(strings.TrimSpace(o), "/"); o != "" && o != "*" {
			return o
		}
	}
	if s.d.Config.Env == config.EnvDev || s.d.Config.Env == config.EnvTest {
		return "http://localhost:5173"
	}
	return strings.TrimRight(s.d.Config.PublicBaseURL, "/")
}

// oauthOn reports the identity.oauth flag (global, or for a workspace).
func (s *service) oauthOn(ctx context.Context, tenantID uuid.UUID) bool {
	return s.d.Flags.Enabled(ctx, uuid.Nil, FlagOAuth) && (tenantID == uuid.Nil || s.d.Flags.Enabled(ctx, tenantID, FlagOAuth))
}

// --- HTTP plumbing ------------------------------------------------------------------------------------------------

// RootRoutes mounts the authorization server outside /v1 (it authenticates its clients itself): the RFC 8414
// metadata, registration, the authorization redirect, the token and revocation endpoints. Called by the app wiring.
func (m *Module) RootRoutes(r chi.Router, _ func() http.Handler) {
	if m.svc == nil {
		return
	}
	s := m.svc
	ip := func(scope string, rate cache.Rate) func(http.Handler) http.Handler {
		return httpx.RateLimitByIP(m.deps.Cache, "oauth:"+scope, rate)
	}
	meta := http.HandlerFunc(s.serveASMetadata)
	r.With(ip("meta", cache.PerMinute(300))).Get("/.well-known/oauth-authorization-server", meta)
	r.Options("/.well-known/oauth-authorization-server", oauthPreflight)
	r.With(ip("register", cache.PerMinute(30))).Post("/oauth/register", s.serveRegister)
	r.Options("/oauth/register", oauthPreflight)
	r.With(ip("authorize", cache.PerMinute(60))).Get("/oauth/authorize", s.serveAuthorize)
	r.With(ip("token", cache.PerMinute(120))).Post("/oauth/token", s.serveToken)
	r.Options("/oauth/token", oauthPreflight)
	r.With(ip("revoke", cache.PerMinute(120))).Post("/oauth/revoke", s.serveRevoke)
	r.Options("/oauth/revoke", oauthPreflight)
}

// openCORS lets browser-based MCP clients read the public OAuth endpoints (no cookies are ever used, so "*" is safe).
func openCORS(w http.ResponseWriter) {
	if w.Header().Get("Access-Control-Allow-Origin") == "" {
		w.Header().Set("Access-Control-Allow-Origin", "*")
	}
	w.Header().Set("Access-Control-Expose-Headers", "WWW-Authenticate, Retry-After")
}

func oauthPreflight(w http.ResponseWriter, _ *http.Request) {
	openCORS(w)
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, MCP-Protocol-Version")
	w.Header().Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
}

func writeOAuthJSON(w http.ResponseWriter, status int, v any) {
	openCORS(w)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// oauthErr is an RFC 6749 §5.2 error.
type oauthErr struct {
	Status      int    `json:"-"`
	Code        string `json:"error"`
	Description string `json:"error_description,omitempty"`
}

func (e *oauthErr) Error() string { return e.Code + ": " + e.Description }

func oerr(status int, code, desc string) *oauthErr {
	return &oauthErr{Status: status, Code: code, Description: desc}
}

func writeOAuthErr(w http.ResponseWriter, r *http.Request, err error) {
	if oe, ok := err.(*oauthErr); ok {
		if oe.Status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", `Basic realm="owletly"`)
		}
		writeOAuthJSON(w, oe.Status, oe)
		return
	}
	httpx.Log(r.Context()).Error("identity: oauth", "err", err)
	writeOAuthJSON(w, http.StatusInternalServerError, oerr(500, "server_error", "Owletly could not complete the request; try again"))
}

// serveASMetadata is RFC 8414 authorization server metadata.
func (s *service) serveASMetadata(w http.ResponseWriter, r *http.Request) {
	iss := s.issuer()
	o := s.oauthSettings(r.Context())
	md := map[string]any{
		"issuer":                                         iss,
		"authorization_endpoint":                         iss + "/oauth/authorize",
		"token_endpoint":                                 iss + "/oauth/token",
		"revocation_endpoint":                            iss + "/oauth/revoke",
		"response_types_supported":                       []string{"code"},
		"response_modes_supported":                       []string{"query"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none", "client_secret_basic", "client_secret_post"},
		"revocation_endpoint_auth_methods_supported":     []string{"none", "client_secret_basic", "client_secret_post"},
		"scopes_supported":                               OAuthScopes,
		"authorization_response_iss_parameter_supported": true,
		"client_id_metadata_document_supported":          o.ClientMetadataDocuments,
		"service_documentation":                          "https://owletly.com/docs/ai-assistants",
	}
	if o.DynamicRegistration {
		md["registration_endpoint"] = iss + "/oauth/register"
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	openCORS(w)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(md)
}

// oauthPage is the small page the authorization endpoint shows when it must not redirect (an unknown client or a
// redirect URI that is not registered: RFC 6749 §4.1.2.1).
var oauthPage = template.Must(template.New("o").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="robots" content="noindex"><title>Owletly</title></head>
<body style="font-family:-apple-system,'Segoe UI',Roboto,'Noto Sans Bengali',Arial,sans-serif;background:#F3F8F7;color:#0E2E32;padding:32px">
<main style="max-width:480px;margin:auto;background:#fff;border-radius:12px;padding:28px">
<h1 style="font-size:20px">This sign-in link does not work</h1>
<p>{{.}}</p>
<p>Start connecting your AI assistant again from the assistant itself.</p>
<p style="font-size:13px;color:#415F62">Lumetrix · Owletly team</p>
</main></body></html>`))

func writeOAuthPage(w http.ResponseWriter, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'")
	w.WriteHeader(http.StatusBadRequest)
	_ = oauthPage.Execute(w, msg)
}

// --- jobs and actions -----------------------------------------------------------------------------------------------

// runOAuthPrune deletes spent codes, expired or revoked tokens after a week, and registered clients nobody approved
// within 30 days (hourly).
func (s *service) runOAuthPrune(ctx context.Context, _ jobs.Job) error {
	now := s.d.Clock.Now()
	return s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM identity.oauth_codes WHERE expires_at < $1`, now.Add(-24*time.Hour)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM identity.oauth_tokens WHERE expires_at < $1 OR revoked_at < $1`, now.Add(-7*24*time.Hour)); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM identity.oauth_clients c WHERE c.kind = 'dynamic' AND c.created_at < $1
			AND NOT EXISTS (SELECT 1 FROM identity.api_keys k WHERE k.oauth_client_id = c.client_id)`, now.Add(-30*24*time.Hour))
		return err
	})
}

// oauthClientView is one registered client for ops.
type oauthClientView struct {
	ClientID     string     `json:"client_id"`
	Kind         string     `json:"kind"`
	Name         string     `json:"client_name"`
	ClientURI    string     `json:"client_uri,omitempty"`
	RedirectURIs []string   `json:"redirect_uris"`
	AuthMethod   string     `json:"token_endpoint_auth_method"`
	CreatedAt    time.Time  `json:"created_at"`
	LastUsedAt   *time.Time `json:"last_used_at,omitempty"`
	BlockedAt    *time.Time `json:"blocked_at,omitempty"`
	Reason       string     `json:"blocked_reason,omitempty"`
	ActiveGrants int        `json:"active_grants"`
}

// OAuthClients lists registered clients with their active grants (ops action identity.oauth_clients).
func (s *service) OAuthClients(ctx context.Context) ([]oauthClientView, error) {
	out := []oauthClientView{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT c.client_id, c.kind, c.client_name, c.client_uri, c.redirect_uris, c.token_endpoint_auth_method,
				c.created_at, c.last_used_at, c.blocked_at, c.blocked_reason,
				(SELECT count(*) FROM identity.api_keys k WHERE k.oauth_client_id = c.client_id AND k.revoked_at IS NULL)
			FROM identity.oauth_clients c ORDER BY c.created_at DESC LIMIT 500`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v oauthClientView
			if err := rows.Scan(&v.ClientID, &v.Kind, &v.Name, &v.ClientURI, &v.RedirectURIs, &v.AuthMethod, &v.CreatedAt, &v.LastUsedAt,
				&v.BlockedAt, &v.Reason, &v.ActiveGrants); err != nil {
				return err
			}
			out = append(out, v)
		}
		return rows.Err()
	})
	return out, err
}

// BlockOAuthClient blocks (or unblocks) a client: no new authorizations, and its tokens stop working at once
// (a malicious or compromised assistant). Grants stay, so unblocking restores them.
func (s *service) BlockOAuthClient(ctx context.Context, clientID, reason string, blocked bool) (map[string]any, error) {
	now := s.d.Clock.Now()
	var at *time.Time
	if blocked {
		at = &now
	} else {
		reason = ""
	}
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE identity.oauth_clients SET blocked_at=$2, blocked_reason=$3, updated_at=$4 WHERE client_id=$1`,
			clientID, at, truncate(reason, 200), now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.NotFound("oauth client", clientID)
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.oauth.client_blocked", Resource: "identity.oauth_client",
			ResourceID: truncate(clientID, 200), After: map[string]any{"blocked": blocked, "reason": reason}})
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"client_id": clientID, "blocked": blocked}, nil
}
