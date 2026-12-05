package closer

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// metaPrivacy implements contracts.MetaPrivacy (2026-12-05): the user hash connect keeps on Meta catalog connections
// (the same HMAC closer keeps on its data deletion requests) and the ops listing of those requests.
type metaPrivacy struct{ s *service }

var _ contracts.MetaPrivacy = metaPrivacy{}

func (p metaPrivacy) MetaUserHash(ctx context.Context, userID string) (string, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" || len(userID) > 64 {
		return "", apperr.BadRequest("invalid_user_id", "an app-scoped Facebook user id is required")
	}
	// keyed with OWLETLY_PII_PEPPER since 2026-12-05 (metaUserHash): the Meta app secret can be rotated without
	// losing the match, and no app needs to be configured
	return metaUserHash(p.s.d.Config.PIIPepper, userID), nil
}

func (p metaPrivacy) MetaDataDeletions(ctx context.Context, q contracts.MetaDataDeletionQuery) ([]contracts.MetaDataDeletion, error) {
	if q.Limit <= 0 || q.Limit > 200 {
		q.Limit = 50
	}
	switch q.Status {
	case "", deletionReceived, deletionCompleted, deletionFailed:
	default:
		return nil, apperr.Invalid("invalid status", apperr.Field("status", "invalid", "received, completed or failed"))
	}
	out := []contracts.MetaDataDeletion{}
	err := p.s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+deletionCols+` FROM closer.meta_data_deletions
			WHERE ($1 = '' OR status = $1) AND ($2 = '' OR confirmation_code = $2) AND ($3::timestamptz IS NULL OR requested_at < $3)
			ORDER BY requested_at DESC, id DESC LIMIT $4`, q.Status, strings.ToUpper(strings.TrimSpace(q.Code)), q.Before, q.Limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDeletion(rows)
			if err != nil {
				return err
			}
			v := contracts.MetaDataDeletion{ID: d.ID, ConfirmationCode: d.ConfirmationCode, Kind: d.Kind, Status: d.Status,
				Workspaces: d.Workspaces, LoginsErased: d.LoginsErased, AssetsDisconnected: d.AssetsDisconnected,
				CatalogFlagged: d.CatalogFlagged, Attempts: d.Attempts, LastError: d.LastError, RequestedAt: d.RequestedAt,
				CompletedAt: d.CompletedAt}
			for t := range distinctTenants(d.Targets) {
				v.WorkspaceIDs = append(v.WorkspaceIDs, t)
			}
			if v.WorkspaceIDs == nil {
				v.WorkspaceIDs = []uuid.UUID{}
			}
			out = append(out, v)
		}
		return rows.Err()
	})
	return out, err
}
