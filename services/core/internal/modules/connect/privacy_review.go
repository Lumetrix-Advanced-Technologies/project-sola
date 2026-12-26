package connect

import (
	"context"
	"strings"
	"time"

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
// that person asks Meta to delete their data (or removes owletly's app), closer erases their own data at once and its
// erasure job calls contracts.MetaCatalogReview.FlagMetaCatalogUser.
//
// P2i (NEW-16, D-1068, CF-29; 2026-12-07): the catalog is DISCONNECTED AUTOMATICALLY at once (the person's token is
// revoked where Meta allows and the credentials are deleted; module setting meta_deletion_auto_disconnect, default
// on — off falls back to the operator deciding by hand). Because the catalog belongs to the shop (a former employee's
// request could cut a working shop), there is a human-in-the-loop recovery:
//   - the owner is told at once (contracts.Notifier) and reconnects in one click: connecting the same catalog again
//     revives this connection (revive.go: same id, links and history; new credentials and a new granting person);
//   - the connection stays flagged for an operator (privacy_review {reason meta_data_deletion, ref, due_at,
//     disconnected_at}) with a deadline (meta_deletion_review_days, default 7), listed in ops (data-deletion listing,
//     privacy reviews, oldest deadline first); the operator closes it with connect.resolve_privacy_review
//     {connection_id, decision: disconnect | keep, reason}: disconnect confirms it (disconnects it now when the
//     automatic disconnect was off), keep clears the flag and — when it was disconnected automatically — tells the
//     owner again to reconnect. Every step is audited.

// PrivacyReviewReason is one of the constants below.
type PrivacyReviewReason = string

const (
	ReviewMetaDataDeletion  PrivacyReviewReason = "meta_data_deletion"
	ActionResolveReview                         = "connect.resolve_privacy_review"
	reviewDecisionDisconect                     = "disconnect"
	reviewDecisionKeep                          = "keep"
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
	for _, r := range out { // each workspace's own audit log says why its catalog is flagged (and disconnected)
		if err := s.metaDeletionFlagged(actx, r, ref, now); err != nil {
			return out, err
		}
	}
	return out, nil
}

// metaDeletionFlagged handles one flagged catalog connection: deadline, automatic disconnect, owner notice (P2i).
// Idempotent: a retry of closer's job finds the connection disconnected and flag_meta_user no longer returns it.
func (s *service) metaDeletionFlagged(ctx context.Context, r contracts.ConnectionRef, ref string, now time.Time) error {
	cfg, err := s.settings(ctx, r.TenantID)
	if err != nil {
		return err
	}
	due := now.Add(time.Duration(cfg.metaReviewDays()) * 24 * time.Hour)
	auto := cfg.MetaDeletionAutoDisconnect == nil || *cfg.MetaDeletionAutoDisconnect
	if err := s.d.DB.InTenantTx(ctx, r.TenantID, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE connect.connections SET review_due_at = coalesce(review_due_at, $2) WHERE id = $1`, r.ConnectionID, due); err != nil {
			return err
		}
		return s.audit(ctx, tx, "connect.connection.privacy_review_flagged", "connect.connection", r.ConnectionID.String(), nil,
			map[string]any{"reason": ReviewMetaDataDeletion, "ref": ref, "due_at": due, "auto_disconnect": auto})
	}); err != nil {
		return err
	}
	if !auto {
		return nil
	}
	c, err := s.disconnect(ctx, r.TenantID, r.ConnectionID,
		"Meta data deletion request "+ref+": the person who connected this catalog asked Meta to delete their data")
	if err != nil && !apperr.HasCode(err, "connection_disconnected") {
		return err
	}
	if err := s.d.DB.InTenantTx(ctx, r.TenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE connect.connections SET review_disconnected_at = coalesce(review_disconnected_at, $2) WHERE id = $1`,
			r.ConnectionID, s.now())
		return err
	}); err != nil {
		return err
	}
	s.notifyReconnectCatalog(ctx, r.TenantID, c, ref, "meta-deletion:"+r.ConnectionID.String()+":"+ref)
	return nil
}

// notifyReconnectCatalog tells the owners their Meta catalog was disconnected and how to bring it back in one click
// (best effort: a missing or refusing notify never fails the erasure).
func (s *service) notifyReconnectCatalog(ctx context.Context, tid uuid.UUID, c Connection, ref, dedupe string) {
	n, err := ports.Get[contracts.Notifier](s.d.Ports)
	if err != nil {
		return
	}
	name := orDefault(c.DisplayName, "your Meta catalog")
	if _, err := n.Notify(ctx, tid, contracts.Notice{Template: "generic_alert", DedupeKey: dedupe, Data: map[string]string{
		"title":    "Your Meta catalog was disconnected",
		"title_bn": "আপনার মেটা ক্যাটালগের সংযোগ বিচ্ছিন্ন হয়েছে",
		"body": "The person who connected " + name + " asked Meta to delete their data (request " + ref + "), so Owletly " +
			"disconnected the catalog and erased that person's data. Your listings, orders and history are kept. Reconnect it " +
			"in one click with an account that manages the catalog now.",
		"body_bn": "যিনি " + name + " সংযুক্ত করেছিলেন তিনি মেটাকে তার তথ্য মুছতে বলেছেন (অনুরোধ " + ref + "), তাই Owletly " +
			"ক্যাটালগের সংযোগ বিচ্ছিন্ন করেছে এবং তার তথ্য মুছে দিয়েছে। আপনার লিস্টিং, অর্ডার ও ইতিহাস রাখা আছে। যে অ্যাকাউন্ট এখন " +
			"ক্যাটালগ পরিচালনা করে তা দিয়ে এক ক্লিকে আবার সংযুক্ত করুন।",
		"action_path":  "/apps/connections/" + c.ID.String(),
		"action_label": "Reconnect the catalog",
	}}); err != nil {
		s.d.Log.Warn("connect: owner not notified of the catalog disconnect", "connection", c.ID, "code", apperr.From(err).Code)
	}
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
		if _, err := tx.Exec(ctx, `UPDATE connect.connections SET review_reason='', review_ref='', review_at=NULL, review_due_at=NULL,
			review_disconnected_at=NULL, updated_at=$2,
			meta_user_hash = CASE WHEN $3 THEN '' ELSE meta_user_hash END WHERE id=$1`, connID, s.now(), decision == reviewDecisionDisconect); err != nil {
			return err
		}
		return s.audit(ctx, tx, "connect.connection.privacy_review_resolved", "connect.connection", connID.String(),
			map[string]any{"reason": review.Reason, "ref": review.Ref, "due_at": review.DueAt, "disconnected_at": review.DisconnectedAt},
			map[string]any{"decision": decision, "note": reason, "status": c.Status, "overdue": review.DueAt != nil && s.now().After(*review.DueAt)})
	}); err != nil {
		return Connection{}, err
	}
	// keep after an automatic disconnect: the operator found the catalog should stay — the owner reconnects it
	if decision == reviewDecisionKeep && review.DisconnectedAt != nil && c.Status == StatusDisconnected {
		s.notifyReconnectCatalog(ctx, tid, c, review.Ref, "meta-review-keep:"+connID.String()+":"+review.Ref)
	}
	return s.getConnection(ctx, tid, connID)
}
