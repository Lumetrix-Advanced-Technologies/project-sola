// Package httpx is Owletly's HTTP toolkit (contract §10): router assembly that
// mounts module capabilities, the middleware stack, the authenticated
// Principal, RBAC checks, JSON/problem helpers and cursor pagination.
//
// In a module handler:
//
//	func (m *Module) Routes(r chi.Router) {
//	    r.With(httpx.Require("books.journal.read")).Get("/journals", httpx.H(m.listJournals))
//	    r.With(httpx.Require("books.journal.post")).Post("/journals", httpx.H(m.postJournal))
//	}
//
//	func (m *Module) postJournal(w http.ResponseWriter, r *http.Request) error {
//	    p := httpx.MustPrincipal(r.Context())      // tenant comes from the credential
//	    var in postInput
//	    if err := httpx.Decode(r, &in); err != nil { return err }
//	    out, err := m.svc.Post(r.Context(), p.TenantID, in)
//	    if err != nil { return err }               // apperr → problem+json
//	    return httpx.JSON(w, http.StatusCreated, out)
//	}
package httpx

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// Principal is the authenticated caller. TenantID always comes from the
// credential (JWT tid or the API key's tenant), never from the URL or body.
type Principal struct {
	UserID        uuid.UUID  `json:"user_id"`   // uuid.Nil for API keys
	TenantID      uuid.UUID  `json:"tenant_id"` // uuid.Nil = no tenant (platform admin)
	Roles         []string   `json:"roles"`
	PlatformAdmin bool       `json:"platform_admin"`
	APIKeyID      *uuid.UUID `json:"api_key_id,omitempty"`
	// Agent names the agent of an agent principal (public beta, track C2; ADR-0030): "pilot", the owner-controlled
	// autopilot. Such a principal is an identity.api_keys row with no secret (APIKeyID is its id): it is never
	// authenticated from a credential, only built in process by the agent's module for one catalogue action, holds
	// exactly the permissions of its enabled actions and never a role. Audit rows name it as actor type "agent".
	Agent string `json:"agent,omitempty"`
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
	// Permissions is the resolved permission set for Roles (identity fills it).
	Permissions rbac.Set `json:"-"`
	// BranchIDs are the branches this caller may see and write (public beta, track B2; identity fills it from
	// identity.membership_branches or the API key's limit): nil = every branch (owners, admins, members and keys
	// without a limit); an empty, non-nil slice = none (a key limited to branches its creator has since lost). Use
	// BranchScope, never the slice.
	BranchIDs []uuid.UUID `json:"branch_ids,omitempty"`
	// MFA reports a session that passed two-step login (token claim "mfa").
	MFA bool `json:"mfa,omitempty"`
	// AdminMFARequired is set by the authenticator when the user IS a platform operator but this session has no
	// two-step login while OWLETLY_OPERATOR_MFA=required: PlatformAdmin is then false (no ops, no support access) and
	// RequirePlatformAdmin answers 403 mfa_required instead of platform_admin_required.
	AdminMFARequired bool `json:"admin_mfa_required,omitempty"`
	// PasswordChangeRequired is set by the authenticator for a person who signed in with a one-time password (an
	// operator's reset, an invitation, a tester workspace) and has not chosen their own yet: RequireAuth then refuses
	// every route except the few that let them change it (403 password_change_required; security.md §3.1).
	PasswordChangeRequired bool `json:"password_change_required,omitempty"`
}

// HasRole reports whether the principal has role.
func (p Principal) HasRole(role string) bool { return slices.Contains(p.Roles, role) }

// Can reports whether the principal holds perm. The owner role implies every permission.
func (p Principal) Can(perm string) bool {
	if p.HasRole(rbac.Owner) {
		return true
	}
	return p.Permissions.Allows(perm)
}

// IsAPIKey reports whether the caller used an API key (an agent principal is an API-key row too: never a person).
func (p Principal) IsAPIKey() bool { return p.APIKeyID != nil }

// IsAgent reports whether the caller is an agent principal (Agent).
func (p Principal) IsAgent() bool { return p.APIKeyID != nil && p.Agent != "" }

// BranchScope is the branch scope of the caller (branchscope.go).
func (p Principal) BranchScope() BranchScope { return ScopeBranches(p.BranchIDs) }

// Actor converts the principal for audit records.
func (p Principal) Actor() audit.Actor {
	switch {
	case p.IsAgent():
		return audit.Actor{Type: audit.ActorAgent, ID: p.APIKeyID.String(), Name: p.Name}
	case p.APIKeyID != nil:
		return audit.Actor{Type: audit.ActorAPIKey, ID: p.APIKeyID.String(), Name: p.Name}
	case p.PlatformAdmin:
		return audit.Actor{Type: audit.ActorPlatformAdmin, ID: p.UserID.String(), Name: p.Name}
	default:
		return audit.Actor{Type: audit.ActorUser, ID: p.UserID.String(), Name: p.Name}
	}
}

// Subject is a stable string for idempotency/rate-limit scoping. An agent's is the agent ("agent:pilot"), not its
// principal's id: the scope is per workspace, and a proposal retried after the principal was revoked and synced
// again (a new id) must still replay under its Idempotency-Key rather than run its command twice (ADR-0030 §3).
func (p Principal) Subject() string {
	if p.IsAgent() {
		return "agent:" + p.Agent
	}
	if p.APIKeyID != nil {
		return "key:" + p.APIKeyID.String()
	}
	return "user:" + p.UserID.String()
}

type principalKey struct{}

// WithPrincipal stores p in ctx (and the audit actor).
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	ctx = context.WithValue(ctx, principalKey{}, p)
	return audit.WithActor(ctx, p.Actor())
}

// PrincipalFrom returns the authenticated principal, if any.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// CallerUserID is the calling user's id: nil for a caller without one (an API key, an unauthenticated route).
func CallerUserID(r *http.Request) *uuid.UUID {
	p, ok := PrincipalFrom(r.Context())
	if !ok || p.UserID == uuid.Nil {
		return nil
	}
	id := p.UserID
	return &id
}

// MustPrincipal returns the principal; it panics when called outside an
// authenticated route (a programming error — /v1 routes always have one).
func MustPrincipal(ctx context.Context) Principal {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		panic("httpx: MustPrincipal on an unauthenticated request")
	}
	return p
}

// TenantID returns the caller's tenant or 403 tenant_required.
func TenantID(ctx context.Context) (uuid.UUID, error) {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return uuid.Nil, apperr.Unauthorized("")
	}
	if p.TenantID == uuid.Nil {
		return uuid.Nil, apperr.Forbidden("tenant_required", "this endpoint needs a workspace; switch tenant first")
	}
	return p.TenantID, nil
}

// Check returns nil when the caller holds perm, else 401/403 (permission_denied).
func Check(ctx context.Context, perm string) error {
	p, ok := PrincipalFrom(ctx)
	if !ok {
		return apperr.Unauthorized("")
	}
	if !p.Can(perm) {
		return apperr.Forbidden("permission_denied", "missing permission "+perm).WithMeta("permission", perm)
	}
	return nil
}

// Authenticator turns a bearer credential (JWT or "owletly_sk_..." API key)
// into a Principal. The identity module implements it and provides it via
// ports.ProvideAs[httpx.Authenticator]. Errors should be apperr 401s.
type Authenticator interface {
	Authenticate(ctx context.Context, credential string) (Principal, error)
}

// JWTAuthenticator verifies JWTs only (no DB). It is the fallback used when
// the identity module is not registered (module tests via testkit).
type JWTAuthenticator struct {
	Tokens *auth.Tokens
	RBAC   *rbac.Map
}

// Authenticate implements Authenticator.
func (a JWTAuthenticator) Authenticate(_ context.Context, credential string) (Principal, error) {
	if auth.IsAPIKey(credential) {
		return Principal{}, apperr.Unauthorized("api keys require the identity module")
	}
	return PrincipalFromToken(a.Tokens, a.RBAC, credential)
}

// PrincipalFromToken verifies a JWT and builds the principal from its claims.
func PrincipalFromToken(tokens *auth.Tokens, m *rbac.Map, token string) (Principal, error) {
	c, err := tokens.Verify(token)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidToken) {
			return Principal{}, apperr.Unauthorized("invalid or expired token")
		}
		return Principal{}, apperr.Unauthorized("")
	}
	uid, _ := c.UserID()
	p := Principal{UserID: uid, TenantID: c.Tenant(), Roles: c.Roles, PlatformAdmin: c.PlatformAdmin, Name: c.Name, MFA: c.MFA}
	if m != nil {
		p.Permissions = m.ForRoles(c.Roles)
	}
	if !rbac.BranchUnscoped(c.Roles) { // the testkit claim; identity reads the membership instead (authn.go)
		p.BranchIDs = c.BranchIDs()
	}
	return p, nil
}

// bearer extracts the credential from "Authorization: Bearer <x>".
func bearer(h string) (string, bool) {
	if h == "" {
		return "", false
	}
	scheme, cred, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(cred) == "" {
		return "", true // present but malformed
	}
	return strings.TrimSpace(cred), true
}
