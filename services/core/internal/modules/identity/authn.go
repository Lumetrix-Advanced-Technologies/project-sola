package identity

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// authenticator implements httpx.Authenticator for JWTs and API keys. It is
// provided to the platform as a port in Init (ports.Provide[httpx.Authenticator]).
//
// JWTs are verified offline, then the user / membership state is re-checked
// (cached 30s) so disabling a user or changing roles takes effect quickly
// instead of after the 12h token lifetime. Roles in the principal are the
// CURRENT membership roles, not the ones frozen in the token.
type authenticator struct{ s *service }

const keyTTL = 60 * time.Second

func (a authenticator) Authenticate(ctx context.Context, credential string) (httpx.Principal, error) {
	if auth.IsAPIKey(credential) {
		return a.apiKey(ctx, credential)
	}
	p, err := httpx.PrincipalFromToken(a.s.d.Platform.Tokens, nil, credential)
	if err != nil {
		return p, err
	}
	st, err := a.state(ctx, p.UserID, p.TenantID)
	if err != nil {
		return httpx.Principal{}, err
	}
	if !st.UserFound || st.UserOff {
		return httpx.Principal{}, apperr.Unauthorized("account disabled or removed")
	}
	// A-14: while the access allow-list is on, a person taken off it loses their console session (operators never do)
	if !st.Admin && !st.Listed && a.s.allowlistOn(ctx) {
		return httpx.Principal{}, apperr.UnauthorizedCode("access_not_allowlisted",
			"Owletly is invite-only for now and this account is not on the access list")
	}
	// A-13: with OWLETLY_OPERATOR_MFA=required an operator's session counts as an operator's only after two-step login
	admin := st.Admin && (p.MFA || !a.s.d.Config.OperatorMFARequiredNow())
	p.PlatformAdmin, p.AdminMFARequired = admin, st.Admin && !admin
	p.Name, p.Email = st.Name, st.Email
	if p.TenantID != uuid.Nil {
		switch {
		case st.TenantGone:
			return httpx.Principal{}, apperr.Unauthorized("workspace no longer exists")
		case st.Found && !st.Disabled:
			p.Roles = st.Roles
		case admin && !st.Found:
			// platform admin support access: keep the token's roles
		default:
			return httpx.Principal{}, apperr.Unauthorized("membership revoked; log in again")
		}
	} else if !admin {
		p.Roles = nil
	}
	p.Permissions = a.s.rbac.ForRoles(p.Roles)
	return p, nil
}

func (a authenticator) state(ctx context.Context, userID, tenantID uuid.UUID) (membershipState, error) {
	key := principalKey(userID, tenantID)
	if b, ok, err := a.s.d.Cache.Get(ctx, key); err == nil && ok {
		var st membershipState
		if json.Unmarshal(b, &st) == nil {
			return st, nil
		}
	}
	var st membershipState
	err := a.s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		st, err = a.s.st.principalState(ctx, tx, userID, tenantID)
		if err != nil || tenantID == uuid.Nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM platform.tenants WHERE id=$1)`, tenantID).Scan(&exists); err != nil {
			return err
		}
		st.TenantGone = !exists
		return nil
	})
	if err != nil {
		return st, err
	}
	if b, err := json.Marshal(st); err == nil {
		_ = a.s.d.Cache.Set(ctx, key, b, principalTTL)
	}
	return st, nil
}

func (a authenticator) apiKey(ctx context.Context, secret string) (httpx.Principal, error) {
	k, err := a.resolveKey(ctx, secret)
	if err != nil {
		return httpx.Principal{}, err
	}
	return a.keyPrincipal(ctx, k), nil
}

// keyPrincipal is the REST principal of a resolved key: its scopes narrow its roles' permissions (scopes.go).
func (a authenticator) keyPrincipal(ctx context.Context, k keyState) httpx.Principal {
	a.touch(ctx, k.ID, k.TenantID)
	id := k.ID
	perms, roles := a.s.restGrant(k.Roles, k.Scopes)
	return httpx.Principal{TenantID: k.TenantID, Roles: roles, APIKeyID: &id, Name: "api key: " + k.Name, Permissions: perms}
}

// resolveKey checks the key's format, finds it (cached 60 s) and refuses revoked keys and workspaces with API keys
// switched off.
func (a authenticator) resolveKey(ctx context.Context, secret string) (keyState, error) {
	if err := auth.ValidateAPIKeyFormat(secret); err != nil {
		return keyState{}, apperr.Unauthorized("invalid API key")
	}
	hash := auth.HashAPIKey(secret)
	var k keyState
	cached := false
	if b, ok, err := a.s.d.Cache.Get(ctx, keyCacheKey(hash)); err == nil && ok && json.Unmarshal(b, &k) == nil {
		cached = true
	}
	if !cached {
		err := a.s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			var err error
			k, err = a.s.st.keyByHash(ctx, tx, hash)
			return err
		})
		if err != nil {
			return keyState{}, err
		}
		if b, err := json.Marshal(k); err == nil {
			_ = a.s.d.Cache.Set(ctx, keyCacheKey(hash), b, keyTTL)
		}
	}
	if !k.Found || k.Revoked {
		return keyState{}, apperr.Unauthorized("invalid or revoked API key")
	}
	if !a.s.d.Flags.Enabled(ctx, k.TenantID, FlagAPIKeys) {
		return keyState{}, apperr.Unauthorized("API keys are disabled for this workspace")
	}
	return k, nil
}

// touch records last_used_at at most every 5 minutes per key.
func (a authenticator) touch(ctx context.Context, id, tenantID uuid.UUID) {
	n, err := a.s.d.Cache.Incr(ctx, "identity:apikey_touch:"+id.String(), 5*time.Minute)
	if err != nil || n != 1 {
		return
	}
	err = a.s.d.DB.InTenantTx(context.WithoutCancel(ctx), tenantID, func(tx pgx.Tx) error {
		return a.s.st.touchKey(ctx, tx, id, a.s.d.Clock.Now())
	})
	if err != nil {
		a.s.d.Log.Warn("identity: touch api key", "err", err)
	}
}
