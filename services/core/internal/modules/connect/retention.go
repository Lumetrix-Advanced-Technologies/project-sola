package connect

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Marketplace buyer-data retention (2026-12-05 review). A platform whose policy limits how long buyer data may be
// kept (commerce.Profile.PIIRetentionDays; Amazon's SP-API Data Protection Policy: 30 days after the order is
// delivered or cancelled) gets it removed on time, for every connection of that platform, disconnected ones included:
//
//   - an order is due PIIRetentionDays after it closed (order_links.closed_at: the channel reported delivered,
//     cancelled, returned or refunded), or retentionOpenDays after it was placed when no final status ever came;
//   - the order snapshots' buyer data is erased in sales (contracts.OrderRedaction) and the crm contacts that came
//     only from those orders are erased (contracts.ChannelContactErasure); orders, amounts and books entries stay;
//   - order_links.pii_redacted_at records it (the order is not looked at again).
//
// The tick looks for due connections at most every retentionEvery and queues one job per connection
// (connect.pii_retention); a job handles up to retentionBatch orders and queues itself again while more are due.
// The Amazon adapter asks for buyer PII (its PII role) only when this retention is in force (Config.PIIRetentionDays).

const (
	retentionOpenDays = 90 // an order without a final status is treated as closed this long after it was placed
	retentionBatch    = 500
	retentionEvery    = 10 * time.Minute
)

// JobPIIRetention removes due buyer data of one connection (payload {connection_id}).
const JobPIIRetention = "connect.pii_retention"

// retentionCutoffs: orders closed before closedBefore, or placed before placedBefore, are due.
func retentionCutoffs(days int, now time.Time) (closedBefore, placedBefore time.Time) {
	return now.AddDate(0, 0, -days), now.AddDate(0, 0, -max(retentionOpenDays, days))
}

// retentionSweep queues the connections whose orders hold buyer data past their platform's retention (tick).
func (s *service) retentionSweep(ctx context.Context, now time.Time) {
	s.retentionMu.Lock()
	if !s.retentionAt.IsZero() && now.Sub(s.retentionAt) < retentionEvery && !now.Before(s.retentionAt) {
		s.retentionMu.Unlock()
		return
	}
	s.retentionAt = now
	s.retentionMu.Unlock()
	for _, p := range commerce.Profiles() {
		if p.PIIRetentionDays <= 0 {
			continue
		}
		closed, placed := retentionCutoffs(p.PIIRetentionDays, now)
		var due []dueRow
		if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT tenant_id, connection_id FROM connect.pii_retention_due($1, $2, $3, $4)`, p.Platform, closed, placed, 500)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var r dueRow
				if err := rows.Scan(&r.TenantID, &r.ConnectionID); err != nil {
					return err
				}
				due = append(due, r)
			}
			return rows.Err()
		}); err != nil {
			s.d.Log.Warn("connect: retention sweep failed", "platform", p.Platform, "code", apperr.From(err).Code)
			continue
		}
		for _, d := range due {
			if s.d.RefuseIfKilled(ctx, d.TenantID) != nil {
				continue // the kill switch pauses it; the next sweep after the switch is released catches up
			}
			if err := s.d.DB.InTenantTx(ctx, d.TenantID, func(tx pgx.Tx) error {
				return s.enqueue(ctx, tx, d.TenantID, JobPIIRetention, map[string]any{"connection_id": d.ConnectionID},
					"connect:retention:"+d.ConnectionID.String(), time.Time{})
			}); err != nil {
				s.d.Log.Warn("connect: retention job not queued", "connection", d.ConnectionID, "code", apperr.From(err).Code)
			}
		}
	}
}

// EnforceRetention removes the buyer data of a connection's orders past their platform's retention.
func (s *service) EnforceRetention(ctx context.Context, tid, connID uuid.UUID) (int, error) {
	c, err := s.getConnection(ctx, tid, connID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return 0, nil
		}
		return 0, err
	}
	prof, ok := commerce.ProfileOf(c.Platform)
	if !ok || prof.PIIRetentionDays <= 0 {
		return 0, nil
	}
	now := s.now()
	closed, placed := retentionCutoffs(prof.PIIRetentionDays, now)
	var linkIDs, orderIDs []uuid.UUID
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, order_id FROM connect.order_links WHERE connection_id=$1 AND order_id IS NOT NULL
			AND pii_redacted_at IS NULL AND (closed_at < $2 OR coalesce(placed_at, created_at) < $3)
			ORDER BY coalesce(closed_at, placed_at, created_at), id LIMIT $4`, c.ID, closed, placed, retentionBatch+1)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var lid, oid uuid.UUID
			if err := rows.Scan(&lid, &oid); err != nil {
				return err
			}
			linkIDs, orderIDs = append(linkIDs, lid), append(orderIDs, oid)
		}
		return rows.Err()
	}); err != nil {
		return 0, err
	}
	more := len(orderIDs) > retentionBatch
	if more {
		linkIDs, orderIDs = linkIDs[:retentionBatch], orderIDs[:retentionBatch]
	}
	if len(orderIDs) == 0 {
		return 0, nil
	}
	reason := c.Platform + " buyer-data retention"
	erased, kept, redacted := 0, 0, 0
	if er, err := ports.Get[contracts.ChannelContactErasure](s.d.Ports); err == nil {
		res, err := er.EraseChannelContacts(ctx, tid, contracts.EraseChannelContactsInput{OrderIDs: orderIDs, Reason: reason})
		if err != nil {
			return 0, err
		}
		erased, kept = len(res.Erased), res.Kept
	}
	red, err := ports.Get[contracts.OrderRedaction](s.d.Ports)
	if err != nil {
		return 0, err // never mark data removed that was not
	}
	e, sch, err := red.RedactOrders(ctx, tid, orderIDs, reason)
	if err != nil {
		return 0, err
	}
	redacted = e + sch
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE connect.order_links SET pii_redacted_at=$2, updated_at=$2 WHERE id = ANY($1)`, linkIDs, now); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "connect.privacy.retention", "connect.connection", c.ID.String(), nil,
			map[string]any{"platform": c.Platform, "orders": len(orderIDs), "orders_redacted": redacted, "contacts_erased": erased,
				"contacts_kept": kept, "retention_days": prof.PIIRetentionDays}); err != nil {
			return err
		}
		if more { // the rest right after this run (a running job with the same key runs once more)
			return s.enqueueRequested(ctx, tx, tid, JobPIIRetention, map[string]any{"connection_id": c.ID}, "connect:retention:"+c.ID.String())
		}
		return nil
	}); err != nil {
		return 0, err
	}
	return len(orderIDs), nil
}

func (s *service) runPIIRetention(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(errors.New("connect: job without tenant"))
	}
	var in struct {
		ConnectionID uuid.UUID `json:"connection_id"`
	}
	if err := j.Decode(&in); err != nil || in.ConnectionID == uuid.Nil {
		return jobs.Permanent(errors.New("connect: bad job payload"))
	}
	_, err := s.EnforceRetention(ctx, *j.TenantID, in.ConnectionID)
	return err
}
