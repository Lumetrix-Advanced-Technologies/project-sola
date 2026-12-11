package identity

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// The token endpoint (authorization_code with PKCE, refresh_token with rotation), RFC 7009 revocation, and the
// resolution of access tokens for the MCP server (AuthenticateAPIKeyScopes).

var verifierRe = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)

// pkceOK checks code_verifier against the stored S256 code_challenge (RFC 7636 §4.6).
func pkceOK(verifier, challenge string) bool {
	if !verifierRe.MatchString(verifier) {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) == 1
}

// tokenResponse is RFC 6749 §5.1.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
}

// grantActor is the audit actor of token events: the grant (an API-key row) and the client's name.
func grantActor(grantID uuid.UUID, clientName string) audit.Actor {
	return audit.Actor{Type: audit.ActorAPIKey, ID: grantID.String(), Name: "oauth: " + truncate(clientName, 100)}
}

// serveToken is POST /oauth/token (application/x-www-form-urlencoded).
func (s *service) serveToken(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, oauthMaxBody)
	if err := r.ParseForm(); err != nil {
		writeOAuthErr(w, r, oerr(400, "invalid_request", "send the parameters as application/x-www-form-urlencoded"))
		return
	}
	c, err := s.authenticateClient(r)
	if err != nil {
		writeOAuthErr(w, r, err)
		return
	}
	if !s.oauthOn(r.Context(), uuid.Nil) {
		writeOAuthErr(w, r, oerr(400, "invalid_grant", "AI-assistant sign-in is switched off"))
		return
	}
	var out tokenResponse
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		out, err = s.exchangeCode(r.Context(), c, r)
	case "refresh_token":
		if !slices.Contains(c.GrantTypes, "refresh_token") {
			err = oerr(400, "unauthorized_client", "this client did not register the refresh_token grant")
			break
		}
		out, err = s.refresh(r.Context(), c, r)
	default:
		err = oerr(400, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
	}
	if err != nil {
		writeOAuthErr(w, r, err)
		return
	}
	_ = s.d.DB.InPlatformTx(r.Context(), func(tx pgx.Tx) error {
		_, err := tx.Exec(r.Context(), `UPDATE identity.oauth_clients SET last_used_at=$2 WHERE client_id=$1`, c.ClientID, s.d.Clock.Now())
		return err
	})
	writeOAuthJSON(w, http.StatusOK, out)
}

// errInvalidGrant is the one answer for unknown, expired, spent or foreign codes and refresh tokens.
func errInvalidGrant(desc string) *oauthErr { return oerr(400, "invalid_grant", desc) }

// issueTokens inserts a new access and refresh token of family for the grant (platform tx).
func (s *service) issueTokens(ctx context.Context, tx pgx.Tx, tenantID, grantID uuid.UUID, clientID string, scopes []string,
	resource string, family uuid.UUID) (tokenResponse, error) {
	o := s.oauthSettings(ctx)
	now := s.d.Clock.Now()
	at, err := auth.GenerateOAuthToken(auth.OAuthAccessTokenPrefix)
	if err != nil {
		return tokenResponse{}, err
	}
	rt, err := auth.GenerateOAuthToken(auth.OAuthRefreshTokenPrefix)
	if err != nil {
		return tokenResponse{}, err
	}
	accessTTL := time.Duration(o.AccessTokenMinutes) * time.Minute
	for _, t := range []struct {
		kind, hash string
		exp        time.Time
	}{{"access", at.Hash, now.Add(accessTTL)}, {"refresh", rt.Hash, now.Add(time.Duration(o.RefreshTokenDays) * 24 * time.Hour)}} {
		if _, err := tx.Exec(ctx, `INSERT INTO identity.oauth_tokens (id, tenant_id, api_key_id, client_id, kind, token_hash, scopes, resource,
				family_id, created_at, expires_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
			ids.New(), tenantID, grantID, clientID, t.kind, t.hash, scopes, resource, family, now, t.exp); err != nil {
			return tokenResponse{}, err
		}
	}
	return tokenResponse{AccessToken: at.Secret, TokenType: "Bearer", ExpiresIn: int(accessTTL / time.Second), RefreshToken: rt.Secret,
		Scope: strings.Join(scopes, " ")}, nil
}

// grantState loads the grant a code or token belongs to (platform tx).
func grantState(ctx context.Context, tx pgx.Tx, grantID uuid.UUID) (revoked bool, name string, err error) {
	err = tx.QueryRow(ctx, `SELECT revoked_at IS NOT NULL, name FROM identity.api_keys WHERE id=$1`, grantID).Scan(&revoked, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, "", nil
	}
	return revoked, name, err
}

// revokeGrantTokens revokes every live token of a grant (or of one refresh family when family != Nil).
func revokeGrantTokens(ctx context.Context, tx pgx.Tx, grantID, family uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE identity.oauth_tokens SET revoked_at=$3 WHERE api_key_id=$1 AND revoked_at IS NULL
		AND ($2::uuid = '00000000-0000-0000-0000-000000000000' OR family_id=$2)`, grantID, family, now)
	return err
}

// exchangeCode is grant_type=authorization_code: one use, 60 s, same client, same redirect URI, PKCE, same resource.
// A code presented twice revokes every token issued for its grant (OAuth 2.1 §4.1.3).
func (s *service) exchangeCode(ctx context.Context, c oauthClient, r *http.Request) (tokenResponse, error) {
	code := r.PostForm.Get("code")
	if auth.ValidateOAuthTokenFormat(auth.OAuthCodePrefix, code) != nil {
		return tokenResponse{}, errInvalidGrant("unknown or expired code")
	}
	var out tokenResponse
	var reuse *audit.Entry
	var reuseTenant uuid.UUID
	now := s.d.Clock.Now()
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var tenantID, grantID uuid.UUID
		var clientID, redirectURI, challenge, resource string
		var scopes []string
		var expires time.Time
		var used *time.Time
		err := tx.QueryRow(ctx, `SELECT tenant_id, api_key_id, client_id, redirect_uri, code_challenge, scopes, resource, expires_at, used_at
			FROM identity.oauth_codes WHERE code_hash=$1 FOR UPDATE`, auth.HashAPIKey(code)).
			Scan(&tenantID, &grantID, &clientID, &redirectURI, &challenge, &scopes, &resource, &expires, &used)
		if errors.Is(err, pgx.ErrNoRows) {
			return errInvalidGrant("unknown or expired code")
		}
		if err != nil {
			return err
		}
		if clientID != c.ClientID {
			return errInvalidGrant("the code was issued to another client")
		}
		if used != nil {
			if err := revokeGrantTokens(ctx, tx, grantID, uuid.Nil, now); err != nil {
				return err
			}
			reuse, reuseTenant = &audit.Entry{TenantID: &tenantID, Action: "identity.oauth.code_reused", Resource: "identity.api_key",
				ResourceID: grantID.String(), After: map[string]any{"client_id": truncate(c.ClientID, 200), "tokens_revoked": true}}, tenantID
			return nil
		}
		if now.After(expires) {
			return errInvalidGrant("the code expired; start again")
		}
		if ru := r.PostForm.Get("redirect_uri"); ru != "" && ru != redirectURI {
			return errInvalidGrant("redirect_uri differs from the authorization request")
		}
		if !pkceOK(r.PostForm.Get("code_verifier"), challenge) {
			return errInvalidGrant("code_verifier does not match the code_challenge")
		}
		if raw := r.PostForm.Get("resource"); raw != "" && s.canonicalResource(raw) != resource {
			return oerr(400, "invalid_target", "the resource differs from the authorization request")
		}
		revoked, _, err := grantState(ctx, tx, grantID)
		if err != nil {
			return err
		}
		if revoked {
			return errInvalidGrant("the owner disconnected this assistant")
		}
		if _, err := tx.Exec(ctx, `UPDATE identity.oauth_codes SET used_at=$2 WHERE code_hash=$1`, auth.HashAPIKey(code), now); err != nil {
			return err
		}
		out, err = s.issueTokens(ctx, tx, tenantID, grantID, c.ClientID, scopes, resource, ids.New())
		return err
	})
	if err != nil {
		return tokenResponse{}, err
	}
	if reuse != nil { // committed revocation; now record it and refuse
		_ = s.d.DB.InTenantTx(ctx, reuseTenant, func(tx pgx.Tx) error {
			return s.d.Audit.Record(audit.WithActor(ctx, audit.System("identity.oauth")), tx, *reuse)
		})
		return tokenResponse{}, errInvalidGrant("the code was already used; every token issued with it is revoked")
	}
	return out, nil
}

// refresh is grant_type=refresh_token with rotation: the presented token is spent and a new pair issued in the same
// family; a spent token presented again revokes the family (a stolen refresh token used by two parties).
func (s *service) refresh(ctx context.Context, c oauthClient, r *http.Request) (tokenResponse, error) {
	tok := r.PostForm.Get("refresh_token")
	if auth.ValidateOAuthTokenFormat(auth.OAuthRefreshTokenPrefix, tok) != nil {
		return tokenResponse{}, errInvalidGrant("unknown or expired refresh token")
	}
	var out tokenResponse
	var event *audit.Entry
	var eventTenant uuid.UUID
	now := s.d.Clock.Now()
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var id, tenantID, grantID, family uuid.UUID
		var clientID, resource string
		var scopes []string
		var expires time.Time
		var used, revokedAt *time.Time
		err := tx.QueryRow(ctx, `SELECT id, tenant_id, api_key_id, client_id, scopes, resource, family_id, expires_at, used_at, revoked_at
			FROM identity.oauth_tokens WHERE token_hash=$1 AND kind='refresh' FOR UPDATE`, auth.HashAPIKey(tok)).
			Scan(&id, &tenantID, &grantID, &clientID, &scopes, &resource, &family, &expires, &used, &revokedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return errInvalidGrant("unknown or expired refresh token")
		}
		if err != nil {
			return err
		}
		if clientID != c.ClientID {
			return errInvalidGrant("the refresh token was issued to another client")
		}
		if revokedAt != nil || now.After(expires) {
			return errInvalidGrant("the refresh token expired or was revoked; connect the assistant again")
		}
		if used != nil {
			if err := revokeGrantTokens(ctx, tx, grantID, family, now); err != nil {
				return err
			}
			event, eventTenant = &audit.Entry{TenantID: &tenantID, Action: "identity.oauth.refresh_reused", Resource: "identity.api_key",
				ResourceID: grantID.String(), After: map[string]any{"client_id": truncate(c.ClientID, 200), "family_revoked": true}}, tenantID
			return nil
		}
		revoked, _, err := grantState(ctx, tx, grantID)
		if err != nil {
			return err
		}
		if revoked {
			return errInvalidGrant("the owner disconnected this assistant")
		}
		if raw := r.PostForm.Get("resource"); raw != "" && s.canonicalResource(raw) != resource {
			return oerr(400, "invalid_target", "the resource differs from the original authorization")
		}
		if raw := r.PostForm.Get("scope"); strings.TrimSpace(raw) != "" { // narrowing only (RFC 6749 §6)
			want, ok := parseScopes(raw)
			if !ok {
				return oerr(400, "invalid_scope", "the scopes are mcp:read and mcp:write")
			}
			for _, sc := range want {
				if !slices.Contains(scopes, sc) {
					return oerr(400, "invalid_scope", sc+" was not granted")
				}
			}
			scopes = want
		}
		if _, err := tx.Exec(ctx, `UPDATE identity.oauth_tokens SET used_at=$2 WHERE id=$1`, id, now); err != nil {
			return err
		}
		out, err = s.issueTokens(ctx, tx, tenantID, grantID, c.ClientID, scopes, resource, family)
		return err
	})
	if err != nil {
		return tokenResponse{}, err
	}
	if event != nil {
		_ = s.d.DB.InTenantTx(ctx, eventTenant, func(tx pgx.Tx) error {
			return s.d.Audit.Record(audit.WithActor(ctx, audit.System("identity.oauth")), tx, *event)
		})
		return tokenResponse{}, errInvalidGrant("the refresh token was already used; the connection's tokens are revoked, connect again")
	}
	return out, nil
}

// serveRevoke is RFC 7009 revocation: an access token ends at once; a refresh token ends the connection (its grant,
// every token of it). Unknown tokens and tokens of other clients answer 200 too (RFC 7009 §2.2).
func (s *service) serveRevoke(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, oauthMaxBody)
	if err := r.ParseForm(); err != nil {
		writeOAuthErr(w, r, oerr(400, "invalid_request", "send the parameters as application/x-www-form-urlencoded"))
		return
	}
	c, err := s.authenticateClient(r)
	if err != nil {
		writeOAuthErr(w, r, err)
		return
	}
	tok := r.PostForm.Get("token")
	if tok == "" {
		writeOAuthErr(w, r, oerr(400, "invalid_request", "token is required"))
		return
	}
	ctx := r.Context()
	now := s.d.Clock.Now()
	var tenantID, grantID uuid.UUID
	var kind, clientID string
	var hashes []string
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT tenant_id, api_key_id, kind, client_id FROM identity.oauth_tokens WHERE token_hash=$1`,
			auth.HashAPIKey(tok)).Scan(&tenantID, &grantID, &kind, &clientID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && clientID != c.ClientID) {
			return errSkip
		}
		if err != nil {
			return err
		}
		if kind == "access" {
			_, err := tx.Exec(ctx, `UPDATE identity.oauth_tokens SET revoked_at=$2 WHERE token_hash=$1 AND revoked_at IS NULL`, auth.HashAPIKey(tok), now)
			return err
		}
		if err := revokeGrantTokens(ctx, tx, grantID, uuid.Nil, now); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE identity.api_keys SET revoked_at=$2 WHERE id=$1 AND revoked_at IS NULL RETURNING key_hash`, grantID, now)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h string
			if err := rows.Scan(&h); err != nil {
				return err
			}
			hashes = append(hashes, h)
		}
		return rows.Err()
	})
	switch {
	case errors.Is(err, errSkip):
	case err != nil:
		writeOAuthErr(w, r, err)
		return
	default:
		for _, h := range hashes {
			s.forgetKey(ctx, h)
		}
		_ = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			return s.d.Audit.Record(audit.WithActor(ctx, grantActor(grantID, c.Name)), tx, audit.Entry{Action: "identity.oauth.token_revoked",
				Resource: "identity.api_key", ResourceID: grantID.String(), After: map[string]any{"kind": kind, "grant_revoked": kind == "refresh"}})
		})
	}
	openCORS(w)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}

// errSkip ends a transaction without an error for the caller.
var errSkip = errors.New("identity: skip")

// resolveAccessToken resolves an OAuth access token for the MCP server: the token must be live (not expired, not
// revoked), issued for this MCP server (RFC 8707 audience), its client not blocked, its grant not revoked, and the
// workspace must allow API keys and assistant sign-in. It answers the grant as a keyState (so the creator checks
// and narrowing of API keys apply unchanged) and the token's own scopes. Never cached: a revocation in the console
// takes effect on the next request.
func (a authenticator) resolveAccessToken(ctx context.Context, tok string) (keyState, []string, error) {
	invalid := apperr.UnauthorizedCode("invalid_token", "the access token is invalid, expired or revoked; refresh it or connect the assistant again")
	if auth.ValidateOAuthTokenFormat(auth.OAuthAccessTokenPrefix, tok) != nil {
		return keyState{}, nil, invalid
	}
	var k keyState
	var scopes []string
	var resource string
	var expires time.Time
	var tokRevoked, blocked bool
	err := a.s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT t.tenant_id, t.api_key_id, t.scopes, t.resource, t.expires_at, t.revoked_at IS NOT NULL,
				k.name, k.roles, k.scopes, k.created_by, k.revoked_at IS NOT NULL, c.blocked_at IS NOT NULL
			FROM identity.oauth_tokens t
			JOIN identity.api_keys k ON k.id = t.api_key_id
			JOIN identity.oauth_clients c ON c.client_id = t.client_id
			WHERE t.token_hash=$1 AND t.kind='access'`, auth.HashAPIKey(tok)).
			Scan(&k.TenantID, &k.ID, &scopes, &resource, &expires, &tokRevoked, &k.Name, &k.Roles, &k.Scopes, &k.CreatedBy, &k.Revoked, &blocked)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return keyState{}, nil, invalid
	}
	if err != nil {
		return keyState{}, nil, err
	}
	if tokRevoked || k.Revoked || blocked || !a.s.d.Clock.Now().Before(expires) || resource != a.s.mcpResource() {
		return keyState{}, nil, invalid
	}
	if !a.s.d.Flags.Enabled(ctx, k.TenantID, FlagAPIKeys) || !a.s.oauthOn(ctx, k.TenantID) {
		return keyState{}, nil, apperr.UnauthorizedCode("invalid_token", "AI-assistant access is switched off for this workspace")
	}
	k.Found, k.OAuth = true, true
	var granted []string
	for _, sc := range scopes {
		if HasScope(k.Scopes, sc) {
			granted = append(granted, sc)
		}
	}
	if len(granted) == 0 {
		return keyState{}, nil, invalid
	}
	return k, granted, nil
}
