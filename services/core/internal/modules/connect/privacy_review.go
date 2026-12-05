package connect

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Meta data deletion and the Meta catalog (run 4, 2026-12-05; D-864 left the catalog unmatched). A meta_catalog
// connection keeps closer's HMAC of the Facebook user who granted it (connections.meta_user_hash; never the id). When
// that person asks Meta to delete their data (or removes owletly's app), closer's erasure job calls
// contracts.MetaCatalogReview.FlagMetaCatalogUser: the connection is flagged for an operator's review
// (privacy_review {reason meta_data_deletion, ref <confirmation code>}), shown in ops (data-deletion listing, the
// connection's ops detail) and to the owner (GET /connections/{id}). The catalog itself is the shop's — it is not
// disconnected automatically (the shop may have connected it with another person since); the operator decides in one
// action: connect.resolve_privacy_review {connection_id, decision: disconnect | keep, reason} (disconnect = the usual
// disconnect: token revoked where Meta allows, credentials deleted).

const (
	ReviewMetaDataDeletion  = "meta_data_deletion"
	ActionResolveReview     = "connect.resolve_privacy_review"
	reviewDecisionDisconect = "disconnect"
	reviewDecisionKeep      = "keep"
)

// metaUserHashOf is closer's hash of the Facebook user who granted a meta_catalog grant ("" otherwise, or when closer
// is not installed: the connection is then simply not matchable, never refused). Keyed with OWLETLY_PII_PEPPER since
// 2026-12-05 (closer metaUserHash); connections stored earlier keep the app-secret-keyed hash, which closer still
// matches.
func (s *service) metaUserHashOf(ctx context.Context, platform string, g commerce.Grant) string {
	if platform != commerce.PlatformMetaCatalog || strings.TrimSpace(g.UserID) == "" {
		return ""
	}
	mp, err := ports.Get[contracts.MetaPrivacy](s.d.Ports)
	if err != nil {
		return ""
	}
	h, err := mp.MetaUserHash(ctx, strings.TrimSpace(g.UserID))
	if err != nil {
		s.d.Log.Warn("connect: Meta user hash unavailable; the catalog connection cannot be matched to deletion requests", "code", apperr.From(err).Code)
		return ""
	}
	return h
}

// setMetaUserHash stores the hash on a connection (createConnection).
func setMetaUserHash(ctx context.Context, tx pgx.Tx, connID uuid.UUID, hash string) error {
	if hash == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE connect.connections SET meta_user_hash=$2 WHERE id=$1`, connID, hash)
	return err
}

// metaCatalogReviewPort implements contracts.MetaCatalogReview.
type metaCatalogReviewPort struct{ s *service }

var _ contracts.MetaCatalogReview = metaCatalogReviewPort{}

func (p metaCatalogReviewPort) FlagMetaCatalogUser(ctx context.Context, userHash, ref string) ([]contracts.ConnectionRef, error) {
	s := p.s
	userHash, ref = strings.ToLower(strings.TrimSpace(userHash)), cleanText(ref, 40)
	if len(userHash) != 64 {
		return nil, apperr.BadRequest("invalid_user_hash", "a 64-hex user hash is required")
	}
	var out []contracts.ConnectionRef
	now := s.now()
	if err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id, connection_id FROM connect.flag_meta_user($1, $2, $3)`, userHash, ref, now)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r contracts.ConnectionRef
			if err := rows.Scan(&r.TenantID, &r.ConnectionID); err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	}); err != nil {
		return nil, err
	}
	actx := audit.WithActor(ctx, audit.System("meta:data_deletion"))
	for _, r := range out { // each workspace's own audit log says why its catalog is flagged
		if err := s.d.DB.InTenantTx(actx, r.TenantID, func(tx pgx.Tx) error {
			return s.audit(actx, tx, "connect.connection.privacy_review_flagged", "connect.connection", r.ConnectionID.String(), nil,
				map[string]any{"reason": ReviewMetaDataDeletion, "ref": ref})
		}); err != nil {
			return out, err
		}
	}
	return out, nil
}

// ResolvePrivacyReview is the operator's decision on a flagged connection: disconnect it, or keep it (the flag is
// cleared with the reason). Audited either way.
func (s *service) ResolvePrivacyReview(ctx context.Context, tid, connID uuid.UUID, decision, reason string) (Connection, error) {
	decision = strings.ToLower(strings.TrimSpace(decision))
	reason = cleanText(reason, 200)
	if decision != reviewDecisionDisconect && decision != reviewDecisionKeep {
		return Connection{}, apperr.Invalid("invalid decision", apperr.Field("decision", "invalid", "disconnect or keep"))
	}
	if reason == "" {
		return Connection{}, apperr.Invalid("reason required", apperr.Field("reason", "required", "why (e.g. the privacy ticket)"))
	}
	c, err := s.getConnection(ctx, tid, connID)
	if err != nil {
		return Connection{}, err
	}
	if c.PrivacyReview == nil {
		return Connection{}, apperr.Conflict("no_privacy_review", "this connection is not flagged for a privacy review")
	}
	review := *c.PrivacyReview
	if decision == reviewDecisionDisconect && c.Status != StatusDisconnected {
		if c, err = s.Disconnect(ctx, tid, connID, "privacy review "+review.Ref+": "+reason); err != nil {
			return Connection{}, err
		}
	}
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE connect.connections SET review_reason='', review_ref='', review_at=NULL, updated_at=$2,
			meta_user_hash = CASE WHEN $3 THEN '' ELSE meta_user_hash END WHERE id=$1`, connID, s.now(), decision == reviewDecisionDisconect); err != nil {
			return err
		}
		return s.audit(ctx, tx, "connect.connection.privacy_review_resolved", "connect.connection", connID.String(),
			map[string]any{"reason": review.Reason, "ref": review.Ref},
			map[string]any{"decision": decision, "note": reason, "status": c.Status})
	}); err != nil {
		return Connection{}, err
	}
	return s.getConnection(ctx, tid, connID)
}
