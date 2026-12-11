package closer

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
)

var _ contracts.UsageCounter = messengerPort{}

// CountUsage implements contracts.UsageCounter for billing's warn-first limits (P2-14): ai_conversations = the
// conversations the AI agent answered in [from, to) (at least one AI message; counts only, never a message).
func (p messengerPort) CountUsage(ctx context.Context, tenantID uuid.UUID, key string, from, to time.Time) (int64, bool, error) {
	if key != contracts.LimitAIConversations {
		return 0, false, nil
	}
	var n int64
	err := p.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(DISTINCT conversation_id) FROM closer.messages WHERE tenant_id = $1 AND sender = 'ai'
			AND created_at >= $2 AND created_at < $3`, tenantID, from, to).Scan(&n)
	})
	return n, err == nil, err
}
