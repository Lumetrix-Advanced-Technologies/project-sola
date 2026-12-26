package identity

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// The API-key policy for owners' AI assistants (founders' NEW-18, D-1080, alpha-plan P2p; open-platform.md §2.1):
//
//   - A key created without roles gets the Sales role (orders, customers, the inbox): Admin, which publishing
//     listings needs, is always an explicit choice, and the owner role never goes to an assistant.
//   - No new key is "full access": a key holding every scope at once (REST, webhooks and MCP: the dev-era default of
//     keys made before scopes existed), or an AI-assistant (MCP) key with the owner role, is refused (422).
//   - Existing full-access keys are listed (full_access on GET /v1/identity/api-keys, the identity.no_full_access_keys
//     live gate) and revoked in one go by operators (identity.reissue_full_access_keys): the owners then create
//     narrower keys. "No full-access development keys" is a step of the go-live checklist.
//   - Money-moving assistant actions above an amount wait for a person in the console (connect's MCP confirmations,
//     open_platform.mcp_confirm_above).
//   - A key stops working as soon as the person who created it loses access (disabled, removed from the workspace, or
//     off the access list while it is on), and never does more than that person may do now (authn.go creatorAccess).

// DefaultKeyRole is the role of a key created without roles (NEW-18: Sales, not Admin).
const DefaultKeyRole = rbac.Sales

// FullAccessKind is why a key counts as full access (FullAccessReason).
type FullAccessKind = string

// Full-access reasons (APIKeyView.FullAccessReason).
const (
	FullAccessAllScopes      FullAccessKind = "all_scopes"      // REST read/write, webhooks and MCP on one key
	FullAccessAssistantOwner FullAccessKind = "assistant_owner" // an MCP key with the owner role
)

// ActionReissueFullAccessKeys revokes every full-access key (dry run by default).
const ActionReissueFullAccessKeys = "identity.reissue_full_access_keys"

func hasMCPScope(scopes []string) bool {
	return slices.Contains(scopes, ScopeMCPRead) || slices.Contains(scopes, ScopeMCPWrite)
}

// FullAccessReason names why a key counts as full access ("" = it does not). scopes nil = a key resolved before
// scopes existed (full scope).
func FullAccessReason(roles, scopes []string) string {
	all := true
	for _, sc := range AllScopes {
		if !HasScope(scopes, sc) {
			all = false
			break
		}
	}
	switch {
	case all:
		return FullAccessAllScopes
	case (scopes == nil || hasMCPScope(scopes)) && slices.Contains(roles, rbac.Owner):
		return FullAccessAssistantOwner
	}
	return ""
}

// checkKeyPolicy refuses a new full-access key (422 full_access_key_refused / assistant_key_owner_refused).
func checkKeyPolicy(roles, scopes []string) error {
	switch FullAccessReason(roles, scopes) {
	case FullAccessAllScopes:
		return apperr.Unprocessable("full_access_key_refused",
			"one key may not hold every scope (REST, webhooks and the AI-assistant server): create one key per use, e.g. read+write+webhooks:manage for automations and mcp:write for an assistant").
			WithMeta("reason", FullAccessAllScopes)
	case FullAccessAssistantOwner:
		return apperr.Unprocessable("assistant_key_owner_refused",
			"an AI-assistant key cannot have the owner role: choose Sales (orders and the inbox) or, to publish listings, Admin").
			WithMeta("reason", FullAccessAssistantOwner)
	}
	return nil
}

// fullAccessKey is one active full-access key of some workspace.
type fullAccessKey struct {
	TenantID uuid.UUID `json:"tenant_id"`
	Tenant   string    `json:"workspace"`
	ID       uuid.UUID `json:"id"`
	Name     string    `json:"name"`
	Prefix   string    `json:"prefix"`
	Roles    []string  `json:"roles"`
	Scopes   []string  `json:"scopes"`
	Reason   string    `json:"reason"`
}

// fullAccessKeys lists every active full-access key of every workspace (platform tx; never a secret or hash).
func (s *service) fullAccessKeys(ctx context.Context, tenantID *uuid.UUID) ([]fullAccessKey, error) {
	var out []fullAccessKey
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT k.tenant_id, t.slug, k.id, k.name, k.prefix, k.roles, k.scopes
			FROM identity.api_keys k JOIN platform.tenants t ON t.id = k.tenant_id
			WHERE k.revoked_at IS NULL AND k.oauth_client_id IS NULL AND ($1::uuid IS NULL OR k.tenant_id = $1)
			ORDER BY t.slug, k.created_at`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k fullAccessKey
			if err := rows.Scan(&k.TenantID, &k.Tenant, &k.ID, &k.Name, &k.Prefix, &k.Roles, &k.Scopes); err != nil {
				return err
			}
			if k.Reason = FullAccessReason(k.Roles, k.Scopes); k.Reason != "" {
				out = append(out, k)
			}
		}
		return rows.Err()
	})
	if out == nil {
		out = []fullAccessKey{}
	}
	return out, err
}

// ReissueFullAccessKeys revokes every full-access key (and the keys each one created) so their owners create
// narrower ones. dryRun only lists them.
func (s *service) ReissueFullAccessKeys(ctx context.Context, tenantID *uuid.UUID, dryRun bool) (map[string]any, error) {
	keys, err := s.fullAccessKeys(ctx, tenantID)
	if err != nil || dryRun {
		return map[string]any{"dry_run": dryRun, "keys": keys, "count": len(keys)}, err
	}
	revoked := 0
	for _, k := range keys {
		var hashes []string
		err := s.d.DB.InTenantTx(ctx, k.TenantID, func(tx pgx.Tx) error {
			var err error
			if hashes, err = s.st.revokeKey(ctx, tx, k.ID, s.d.Clock.Now()); err != nil || len(hashes) == 0 {
				return err
			}
			if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.api_key.revoked", Resource: "identity.api_key",
				ResourceID: k.ID.String(), After: map[string]any{"revoked_keys": len(hashes), "reason": "full_access_reissue",
					"full_access": k.Reason}}); err != nil {
				return err
			}
			return s.d.Bus.PublishTx(ctx, tx, mustEvent(k.TenantID, EventAPIKeyRevoked, k.ID.String(),
				map[string]any{"api_key_id": k.ID, "reason": "full_access_reissue"}))
		})
		if err != nil {
			return nil, fmt.Errorf("identity: revoke full-access key %s: %w", k.Prefix, err)
		}
		for _, h := range hashes {
			s.forgetKey(ctx, h)
		}
		revoked += len(hashes)
	}
	return map[string]any{"dry_run": false, "keys": keys, "count": len(keys), "revoked": revoked}, nil
}

// fullAccessGate is the go-live checklist step "no full-access development keys" (reported, not blocking: alpha
// workspaces are deleted at graduation anyway; the step is for the workspaces that stay and for the live epoch).
func (m *Module) fullAccessGate(ctx context.Context) module.LiveGate {
	g := module.LiveGate{Key: "identity.no_full_access_keys", Module: ModuleID, Title: "No full-access API keys (NEW-18)"}
	keys, err := m.svc.fullAccessKeys(ctx, nil)
	switch {
	case err != nil:
		g.Detail = "cannot read the API keys: " + err.Error()
	case len(keys) == 0:
		g.OK, g.Detail = true, "no active key holds every scope or gives an assistant the owner role"
	default:
		var names []string
		for _, k := range keys {
			names = append(names, k.Tenant+"/"+k.Prefix)
			if len(names) == 10 {
				break
			}
		}
		g.Detail = fmt.Sprintf("%d full-access key(s), e.g. %s: run the ops action %s (dry run first)", len(keys),
			strings.Join(names, ", "), ActionReissueFullAccessKeys)
	}
	return g
}
