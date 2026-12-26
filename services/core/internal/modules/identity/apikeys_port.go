package identity

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// apiKeyDirectory implements contracts.APIKeyDirectory (2026-12-05): a workspace's API keys for the ops control
// plane (ops audits the read with the operator's access reason). Never the secret or its hash.
type apiKeyDirectory struct{ s *service }

var _ contracts.APIKeyDirectory = apiKeyDirectory{}

func (d apiKeyDirectory) WorkspaceAPIKeys(ctx context.Context, tenantID uuid.UUID) ([]contracts.APIKeySummary, error) {
	keys, err := db.TenantRead(ctx, d.s.d.DB, tenantID, func(tx pgx.Tx) ([]APIKeyView, error) {
		return d.s.st.listKeys(ctx, tx)
	})
	if err != nil {
		return nil, err
	}
	out := make([]contracts.APIKeySummary, 0, len(keys))
	for _, k := range keys {
		scopes, roles := k.Scopes, k.Roles
		if scopes == nil {
			scopes = []string{}
		}
		if roles == nil {
			roles = []string{}
		}
		out = append(out, contracts.APIKeySummary{ID: k.ID, Name: k.Name, Prefix: k.Prefix, Scopes: scopes, Roles: roles,
			CreatedBy: k.CreatedBy, CreatedAt: k.CreatedAt, LastUsedAt: k.LastUsedAt, RevokedAt: k.RevokedAt})
	}
	return out, nil
}
