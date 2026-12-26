package identity

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// --- API keys ----------------------------------------------------------------------

// CreateKeyInput is POST /v1/identity/api-keys.
type CreateKeyInput struct {
	Name string `json:"name" ts:"!"`
	// Roles: empty = Sales (NEW-18: Admin and Owner are always an explicit choice; keypolicy.go).
	Roles []rbac.Role `json:"roles"`
	// Scopes narrow where the key works (scopes.go); empty = read + write (the REST API).
	Scopes []ApiKeyScope `json:"scopes"`
	// BranchIDs limits the key to these branches (none = every branch the creator reaches; B2).
	BranchIDs []uuid.UUID `json:"branch_ids,omitempty"`
}

// CreatedKey returns the secret ONCE.
type CreatedKey struct {
	APIKey APIKeyView `json:"api_key"`
	Secret string     `json:"secret"`
}

func (s *service) CreateKey(ctx context.Context, p httpx.Principal, in CreateKeyInput) (CreatedKey, error) {
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return CreatedKey{}, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 {
		return CreatedKey{}, apperr.Invalid("name required", apperr.Field("name", "required", "1-100 characters"))
	}
	if len(in.Roles) == 0 {
		in.Roles = []string{DefaultKeyRole}
	}
	roles, err := validateRoles("roles", in.Roles)
	if err != nil {
		return CreatedKey{}, err
	}
	if slices.Contains(roles, rbac.Owner) && !p.Can(PermOwnerManage) {
		return CreatedKey{}, apperr.Forbidden("permission_denied", "only owners can create owner keys")
	}
	scopes, err := NormalizeScopes("scopes", in.Scopes)
	if err != nil {
		return CreatedKey{}, err
	}
	if err := checkKeyPolicy(roles, scopes); err != nil { // NEW-18: no full-access keys
		return CreatedKey{}, err
	}
	// B2: a key limited to branches, never beyond the branches of whoever creates it (a scoped member must limit it)
	branches := normBranchIDs(in.BranchIDs)
	if scope := p.BranchScope(); !scope.Unscoped() {
		if branches == nil {
			return CreatedKey{}, apperr.Forbidden("branch_forbidden", "name the key's branches: your own are "+joinIDs(scope.IDs()))
		}
		if !within(scope, branches) {
			return CreatedKey{}, apperr.Forbidden("branch_forbidden", "a key's branches must be within your own")
		}
	}
	if err := s.checkBranches(ctx, tid, "branch_ids", branches); err != nil {
		return CreatedKey{}, err
	}
	gen, err := auth.GenerateAPIKey()
	if err != nil {
		return CreatedKey{}, err
	}
	k := APIKeyView{ID: ids.New(), Name: in.Name, Prefix: gen.Prefix, Roles: roles, Scopes: scopes, CreatedAt: s.d.Clock.Now(), Kind: KeyKindAPIKey,
		BranchIDs: branches}
	if p.UserID != uuid.Nil {
		uid := p.UserID
		k.CreatedBy = &uid
	}
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if p.IsAPIKey() { // a key creating a key: never more than itself (2026-12-05 review)
			parent, ok, err := s.st.keyByID(ctx, tx, *p.APIKeyID)
			if err != nil {
				return err
			}
			if !ok || parent.RevokedAt != nil {
				return apperr.Unauthorized("invalid or revoked API key")
			}
			if err := s.withinKey(parent, roles, scopes); err != nil {
				return err
			}
			if parent.BranchIDs != nil && (branches == nil || !within(httpx.ScopeBranches(parent.BranchIDs), branches)) {
				return apperr.Forbidden("branch_forbidden", "an API key cannot create a key reaching branches it does not")
			}
			k.CreatedBy, k.CreatedByKey = parent.CreatedBy, &parent.ID
		}
		if err := s.st.insertKey(ctx, tx, tid, k, gen.Hash); err != nil {
			return err
		}
		after := map[string]any{"name": k.Name, "prefix": k.Prefix, "roles": roles, "scopes": scopes}
		if branches != nil {
			after["branch_ids"] = branches
		}
		if k.CreatedByKey != nil {
			after["created_by_key"] = *k.CreatedByKey
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.api_key.created", Resource: "identity.api_key",
			ResourceID: k.ID.String(), After: after}); err != nil {
			return err
		}
		return s.d.Bus.PublishTx(ctx, tx, mustEvent(tid, EventAPIKeyCreated, k.ID.String(),
			map[string]any{"api_key_id": k.ID, "name": k.Name, "roles": roles, "scopes": scopes, "branch_ids": branches}))
	})
	if err != nil {
		return CreatedKey{}, err
	}
	return CreatedKey{APIKey: k, Secret: gen.Secret}, nil
}

// joinIDs renders ids for a message.
func joinIDs(ids []uuid.UUID) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return strings.Join(out, ", ")
}

// withinKey refuses a key that would do more than the API key creating it: every requested scope must be one the
// calling key has, and the requested roles may grant only permissions the calling key's roles grant. Without this a
// read+write admin key handed to an integration could mint a webhooks:manage / mcp:write key (2026-12-05 review).
func (s *service) withinKey(parent APIKeyView, roles, scopes []string) error {
	for _, sc := range scopes {
		if !HasScope(parent.Scopes, sc) {
			return apperr.Forbidden("scope_exceeds_key", "an API key cannot create a key with a scope it does not have ("+sc+")").
				WithMeta("scope", sc)
		}
	}
	have, want := s.rbac.ForRoles(parent.Roles), s.rbac.ForRoles(roles)
	if have.IsAll() {
		return nil
	}
	if want.IsAll() {
		return apperr.Forbidden("role_exceeds_key", "an API key cannot create a key with more permissions than its own roles")
	}
	for _, perm := range want.Keys() {
		if !have.Allows(perm) {
			return apperr.Forbidden("role_exceeds_key", "an API key cannot create a key with more permissions than its own roles").
				WithMeta("permission", perm)
		}
	}
	return nil
}

// RevokeKey revokes a key and every key it created (created_by_key, transitively).
func (s *service) RevokeKey(ctx context.Context, id uuid.UUID) error {
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return err
	}
	var hashes []string
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if hashes, err = s.st.revokeKey(ctx, tx, id, s.d.Clock.Now()); err != nil || len(hashes) == 0 {
			return err
		}
		after := map[string]any{"revoked_keys": len(hashes)}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.api_key.revoked", Resource: "identity.api_key",
			ResourceID: id.String(), After: after}); err != nil {
			return err
		}
		return s.d.Bus.PublishTx(ctx, tx, mustEvent(tid, EventAPIKeyRevoked, id.String(), map[string]any{"api_key_id": id}))
	})
	if err != nil {
		return err
	}
	for _, h := range hashes {
		s.forgetKey(ctx, h)
	}
	return nil
}

// revokeAll revokes every key of tenantID (ops action).
func (s *service) revokeAll(ctx context.Context, tenantID uuid.UUID) (int, error) {
	hashes, err := db.TenantWrite(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]string, error) { return s.st.revokeAllKeys(ctx, tx, s.d.Clock.Now()) })
	for _, h := range hashes {
		s.forgetKey(ctx, h)
	}
	return len(hashes), err
}
