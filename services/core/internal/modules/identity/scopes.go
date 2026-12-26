package identity

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// ApiKeyScope is one of the constants below.
type ApiKeyScope = string

// API-key scopes (ADR-0025 §6, owletly as a platform). Roles say what a key's holder may do; scopes narrow WHERE the
// key may be used, so an owner can hand Zapier a key that only reads, or an AI assistant a key that only reaches the
// MCP server:
//
//	read             REST: the read permissions of the key's roles
//	write            REST: every permission of the key's roles (implies read), except managing outbound webhooks
//	webhooks:manage  REST: the outbound webhook endpoints API (connect.webhook.*; Zapier-style REST hooks)
//	mcp:read         the MCP server (/mcp): read tools
//	mcp:write        the MCP server (/mcp): write tools (implies mcp:read)
//
// Enforcement: the REST principal of a scoped key carries only the permissions its scopes allow (every route checks
// them with httpx.Require), and never the owner wildcard. The MCP server authenticates keys through
// AuthenticateAPIKeyScopes and checks mcp:read / mcp:write itself. Keys created before scopes existed keep the full
// set (migration 0002; dev-era backward compatibility). A key created without scopes gets {read, write}.
const (
	ScopeRead           ApiKeyScope = "read"
	ScopeWrite          ApiKeyScope = "write"
	ScopeMCPRead        ApiKeyScope = "mcp:read"
	ScopeMCPWrite       ApiKeyScope = "mcp:write"
	ScopeWebhooksManage ApiKeyScope = "webhooks:manage"
)

// AllScopes lists every scope in canonical order.
var AllScopes = []string{ScopeRead, ScopeWrite, ScopeMCPRead, ScopeMCPWrite, ScopeWebhooksManage}

// DefaultScopes are given to a key created without a scope list.
var DefaultScopes = []string{ScopeRead, ScopeWrite}

// webhookPermPrefix marks the permissions of the outbound webhook endpoints API (declared by connect): managing them
// needs the webhooks:manage scope, reading them the read scope.
const webhookPermPrefix = "connect.webhook."

// NormalizeScopes validates scopes, adds the implied ones (write → read, mcp:write → mcp:read), removes duplicates
// and returns them in canonical order. An empty list means DefaultScopes.
func NormalizeScopes(field string, in []string) ([]string, error) {
	if len(in) == 0 {
		return append([]string(nil), DefaultScopes...), nil
	}
	set := map[string]bool{}
	for _, s := range in {
		s = strings.ToLower(strings.TrimSpace(s))
		if !slices.Contains(AllScopes, s) {
			return nil, apperr.Invalid("unknown scope", apperr.Field(field, "invalid_scope",
				"unknown scope "+s+" (read, write, mcp:read, mcp:write, webhooks:manage)"))
		}
		set[s] = true
	}
	if set[ScopeWrite] {
		set[ScopeRead] = true
	}
	if set[ScopeMCPWrite] {
		set[ScopeMCPRead] = true
	}
	out := make([]string, 0, len(set))
	for _, s := range AllScopes {
		if set[s] {
			out = append(out, s)
		}
	}
	return out, nil
}

// HasScope reports whether scopes grant s (nil = a key resolved before scopes existed: full scope).
func HasScope(scopes []string, s string) bool {
	if scopes == nil {
		return true
	}
	if slices.Contains(scopes, s) {
		return true
	}
	switch s {
	case ScopeRead:
		return slices.Contains(scopes, ScopeWrite)
	case ScopeMCPRead:
		return slices.Contains(scopes, ScopeMCPWrite)
	}
	return false
}

// restUnrestricted reports whether a key's scopes leave its REST permissions exactly as its roles grant them.
func restUnrestricted(scopes []string) bool {
	return HasScope(scopes, ScopeWrite) && HasScope(scopes, ScopeWebhooksManage)
}

// scopeSets caches the permission set per (rbac map, roles, scopes): a handful of combinations per process.
var scopeSets sync.Map

// setOf builds a permission set holding exactly keys (admin's denies excepted — identity.owner.* and billing.manage:
// owner-only rights never travel on a scoped key; such actions need a full-scope key or a user session).
func setOf(keys []string) rbac.Set { return rbac.Build(keys).Role(rbac.Admin) }

// restGrant returns the REST permissions and the roles a key's principal carries. A key whose scopes do not restrict
// REST keeps its roles (and with them the owner wildcard); a scoped key gets exactly the permitted permissions and
// no owner role.
func (s *service) restGrant(roles, scopes []string) (rbac.Set, []string) {
	if restUnrestricted(scopes) {
		return s.rbac.ForRoles(roles), roles
	}
	plain := make([]string, 0, len(roles))
	for _, r := range roles {
		if r != rbac.Owner {
			plain = append(plain, r)
		}
	}
	ck := strings.Join(roles, ",") + "|" + strings.Join(scopes, ",")
	type entry struct {
		m   *rbac.Map
		set rbac.Set
	}
	if v, ok := scopeSets.Load(ck); ok && v.(entry).m == s.rbac {
		return v.(entry).set, plain
	}
	base := s.rbac.ForRoles(roles)
	var keys []string
	for _, k := range s.rbac.Declared() {
		if !base.Allows(k) {
			continue
		}
		readOnly := rbac.IsReadOnly(k)
		switch {
		case strings.HasPrefix(k, webhookPermPrefix) && !readOnly:
			if HasScope(scopes, ScopeWebhooksManage) {
				keys = append(keys, k)
			}
		case readOnly:
			if HasScope(scopes, ScopeRead) || (strings.HasPrefix(k, webhookPermPrefix) && HasScope(scopes, ScopeWebhooksManage)) {
				keys = append(keys, k)
			}
		case HasScope(scopes, ScopeWrite):
			keys = append(keys, k)
		}
	}
	set := setOf(keys)
	scopeSets.Store(ck, entry{m: s.rbac, set: set})
	return set, plain
}

// intersect returns the permissions both sets allow.
func intersect(a, b rbac.Set) rbac.Set {
	switch {
	case a.IsAll():
		return b
	case b.IsAll():
		return a
	}
	var keys []string
	for _, k := range a.Keys() {
		if b.Allows(k) {
			keys = append(keys, k)
		}
	}
	return setOf(keys)
}

// APIKeyScopesFunc is the port identity provides for AuthenticateAPIKeyScopes. It is an alias of an unnamed function
// type, so a consumer declares the identical type without importing this package (modules talk through ports, never
// through each other's packages).
type APIKeyScopesFunc = func(ctx context.Context, secret string) (httpx.Principal, []string, rbac.Set, error)

// AuthenticateAPIKeyScopes authenticates a credential for a surface outside the REST router — owletly's MCP server
// (connect) — and accepts two kinds: an owletly_sk_ API key, or an owletly_at_ OAuth access token an assistant got
// through the consent screen (oauth*.go; its audience must be the MCP server). It returns the REST principal of the key
// or grant (tenant, key id and name for audit), its scopes (a token's own, never more than its grant's), and the
// permissions of its roles narrowed to what its creator may do NOW: a key never does more than the person who made it
// (a creator removed from or disabled in the workspace, or taken off the access list, makes it unusable).
func (a authenticator) AuthenticateAPIKeyScopes(ctx context.Context, secret string) (httpx.Principal, []string, rbac.Set, error) {
	var k keyState
	var tokenScopes []string
	var err error
	if auth.IsOAuthAccessToken(secret) {
		k, tokenScopes, err = a.resolveAccessToken(ctx, secret)
	} else {
		k, err = a.resolveKey(ctx, secret)
	}
	if err != nil {
		return httpx.Principal{}, nil, rbac.Set{}, err
	}
	creator, err := a.creatorAccess(ctx, k)
	if err != nil {
		return httpx.Principal{}, nil, rbac.Set{}, err
	}
	p := a.keyPrincipal(ctx, k, creator)
	perms := a.s.rbac.ForRoles(k.Roles)
	if creator != nil {
		perms = intersect(perms, a.s.rbac.ForRoles(creator.Roles))
	}
	scopes := k.Scopes
	if scopes == nil {
		scopes = append([]string(nil), AllScopes...)
	}
	if tokenScopes != nil {
		scopes = tokenScopes
	}
	return p, scopes, perms, nil
}
