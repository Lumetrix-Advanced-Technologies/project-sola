package connect

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// --- connection management -----------------------------------------------------------------------------------------

func (s *service) mutateConn(ctx context.Context, tid, id uuid.UUID, fn func(ctx context.Context, tx pgx.Tx, c *Connection) error) (Connection, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return Connection{}, err
	}
	return s.mutateConnAlways(ctx, tid, id, fn)
}

// mutateConnAlways is mutateConn without the kill-switch refusal (erasures, P2i).
func (s *service) mutateConnAlways(ctx context.Context, tid, id uuid.UUID, fn func(ctx context.Context, tx pgx.Tx, c *Connection) error) (Connection, error) {
	var c Connection
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if c, err = getConn(ctx, tx, id, true); err != nil {
			return err
		}
		if c.Status == StatusDisconnected {
			return apperr.Conflict("connection_disconnected", "the connection was disconnected")
		}
		return fn(ctx, tx, &c)
	})
	decorate(&c)
	return c, err
}

// UpdateSettings patches a connection's settings.
func (s *service) UpdateSettings(ctx context.Context, tid, id uuid.UUID, p SettingsPatch) (Connection, error) {
	return s.mutateConn(ctx, tid, id, func(ctx context.Context, tx pgx.Tx, c *Connection) error {
		if p.Version != nil && *p.Version != c.Version {
			return apperr.Conflict("version_conflict", "the connection was changed by someone else; reload and retry")
		}
		prof, err := profileOf(c.Platform)
		if err != nil {
			return err
		}
		before := c.Settings
		ns, err := p.apply(c.Settings, prof)
		if err != nil {
			return err
		}
		c.Settings = ns
		if p.DisplayName != nil {
			n := cleanText(*p.DisplayName, 120)
			if n == "" {
				return apperr.Invalid("invalid name", apperr.Field("display_name", "required", "a name is required"))
			}
			c.DisplayName = n
		}
		if err := updateConn(ctx, tx, c, s.now()); err != nil {
			return err
		}
		// buffer / warehouse changes move every pushed quantity
		if before.DefaultBuffer != ns.DefaultBuffer || fmt.Sprint(before.WarehouseID) != fmt.Sprint(ns.WarehouseID) || len(before.LocationMap) != len(ns.LocationMap) ||
			before.DefaultLocationID != ns.DefaultLocationID || c.withholdsSafetyBuffer() != (Connection{Platform: c.Platform, Settings: before}).withholdsSafetyBuffer() {
			if _, err := markDirtyConnection(ctx, tx, c.ID, s.now()); err != nil {
				return err
			}
			if err := s.schedulePush(ctx, tx, tid, c.ID, 0); err != nil {
				return err
			}
		}
		return s.audit(ctx, tx, "connect.connection.settings_updated", "connect.connection", c.ID.String(), before, ns)
	})
}

// SetPaused pauses (owner) or resumes a connection; cursors are kept, so a resume catches up.
func (s *service) SetPaused(ctx context.Context, tid, id uuid.UUID, paused bool, reason string) (Connection, error) {
	return s.mutateConn(ctx, tid, id, func(ctx context.Context, tx pgx.Tx, c *Connection) error {
		now := s.now()
		typ := contracts.EventConnectPaused
		switch {
		case paused && c.Status == StatusPaused, !paused && c.Status == StatusActive:
			return nil
		case paused:
			c.Status, c.PauseReason = StatusPaused, cleanText(orDefault(reason, "paused by the owner"), 200)
		default:
			if c.Status == StatusError {
				// resuming an errored connection retries it (a reconnect is needed when the credentials were refused)
				if _, err := getCred(ctx, tx, c.ID); err != nil {
					return apperr.Conflict("reconnect_required", "reconnect the channel to resume it")
				}
				if _, err := tx.Exec(ctx, `UPDATE connect.connections SET consecutive_failures=0 WHERE id=$1`, c.ID); err != nil {
					return err
				}
			}
			c.Status, c.PauseReason, typ = StatusActive, "", contracts.EventConnectResumed
		}
		if err := updateConn(ctx, tx, c, now); err != nil {
			return err
		}
		if !paused {
			if _, err := markDirtyConnection(ctx, tx, c.ID, now); err != nil {
				return err
			}
			if err := s.schedulePush(ctx, tx, tid, c.ID, 0); err != nil {
				return err
			}
			if err := s.enqueue(ctx, tx, tid, JobPullOrders, connJob{ConnectionID: c.ID, Trigger: TriggerManual}, "connect:orders:"+c.ID.String(), time.Time{}); err != nil {
				return err
			}
			// shipments and supplier orders that waited while it was paused go out now (rearmDue queues the catch-up)
			if err := s.rearmDue(ctx, tx, tid, c.ID, now); err != nil {
				return err
			}
		}
		if err := s.publish(ctx, tx, tid, typ, c.ID.String(), contracts.ConnectionEvent{ConnectionID: c.ID, Platform: c.Platform,
			Mode: c.Mode, Status: c.Status, DisplayName: c.DisplayName, Reason: c.PauseReason, OccurredAt: now}); err != nil {
			return err
		}
		return s.audit(ctx, tx, "connect.connection."+map[bool]string{true: "paused", false: "resumed"}[paused], "connect.connection", c.ID.String(), nil, map[string]any{"reason": c.PauseReason})
	})
}

// rearmDue makes the work a connection owes its channel eligible at once and queues its catch-up in tx (it runs
// after the commit): before 2026-12-05 (minor fixes, an E2E finding) the owed shipments and supplier orders waited for
// the next tick, up to 30 s after the owner resumed. Nothing owed, nothing queued.
func (s *service) rearmDue(ctx context.Context, tx pgx.Tx, tid, connID uuid.UUID, now time.Time) error {
	nf, err := rearmFulfillments(ctx, tx, connID, now)
	if err != nil {
		return err
	}
	ns, err := rearmSourcing(ctx, tx, connID, now)
	if err != nil {
		return err
	}
	for _, k := range []struct {
		kind string
		n    int64
	}{{"fulfillment", nf}, {"sourcing", ns}} {
		if k.n == 0 {
			continue
		}
		if err := s.enqueueRequested(ctx, tx, tid, JobCatchUp, map[string]any{"connection_id": connID, "kind": k.kind},
			"connect:catchup:"+k.kind+":"+connID.String()); err != nil {
			return err
		}
	}
	return nil
}

// SetKilled is the per-connection ops kill switch (sync stops, cursors and status kept).
func (s *service) SetKilled(ctx context.Context, tid, id uuid.UUID, killed bool, reason string) (Connection, error) {
	return s.mutateConn(ctx, tid, id, func(ctx context.Context, tx pgx.Tx, c *Connection) error {
		if c.OpsKilled == killed {
			return nil
		}
		c.OpsKilled, c.OpsKilledReason = killed, ""
		typ := contracts.EventConnectResumed
		if killed {
			c.OpsKilledReason, typ = cleanText(orDefault(reason, "kill switch engaged by operations"), 200), contracts.EventConnectPaused
		}
		if err := updateConn(ctx, tx, c, s.now()); err != nil {
			return err
		}
		if !killed {
			if err := s.rearmDue(ctx, tx, tid, c.ID, s.now()); err != nil {
				return err
			}
		}
		return s.publish(ctx, tx, tid, typ, c.ID.String(), contracts.ConnectionEvent{ConnectionID: c.ID, Platform: c.Platform, Mode: c.Mode,
			Status: c.Status, DisplayName: c.DisplayName, Reason: "ops: " + orDefault(c.OpsKilledReason, "kill switch released"), OccurredAt: s.now()})
	})
}

// Disconnect revokes the token where the platform allows, deletes the sealed credentials and the webhook bodies
// (channel-only data); orders, payouts and books entries stay. Listing links stay for history but are inert.
func (s *service) Disconnect(ctx context.Context, tid, id uuid.UUID, reason string) (Connection, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return Connection{}, err
	}
	return s.disconnect(ctx, tid, id, reason)
}

// disconnect is Disconnect without the kill-switch refusal: an erasure (a Meta data deletion request, P2i) is not
// postponed by an incident.
func (s *service) disconnect(ctx context.Context, tid, id uuid.UUID, reason string) (Connection, error) {
	c, err := s.getConnection(ctx, tid, id)
	if err != nil {
		return Connection{}, err
	}
	if c.Status == StatusDisconnected {
		return c, nil
	}
	revoked := "not_supported"
	if p, err := s.provider(ctx, tid, c); err == nil {
		switch rerr := p.Revoke(ctx); {
		case rerr == nil:
			revoked = "revoked"
		case errors.Is(rerr, commerce.ErrUnsupported):
		default:
			revoked = "failed"
			s.d.Log.Warn("connect: token revoke failed; credentials deleted anyway", "connection", c.ID, "code", apperr.From(rerr).Code)
		}
	}
	return s.mutateConnAlways(ctx, tid, id, func(ctx context.Context, tx pgx.Tx, c *Connection) error {
		now := s.now()
		if err := deleteCred(ctx, tx, c.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.webhook_inbox SET body = NULL WHERE connection_id = $1 AND body IS NOT NULL`, c.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.listing_links SET push_dirty = false WHERE connection_id = $1`, c.ID); err != nil {
			return err
		}
		// the granting person's hash is only needed to match their deletion requests while the connection lives
		if _, err := tx.Exec(ctx, `UPDATE connect.connections SET meta_user_hash = '' WHERE id = $1 AND meta_user_hash <> ''`, c.ID); err != nil {
			return err
		}
		c.Status, c.DisconnectedAt, c.PauseReason = StatusDisconnected, &now, cleanText(orDefault(reason, "disconnected"), 200)
		if err := updateConn(ctx, tx, c, now); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tid, contracts.EventConnectDisconnected, c.ID.String(), contracts.ConnectionEvent{ConnectionID: c.ID,
			Platform: c.Platform, Mode: c.Mode, Status: c.Status, DisplayName: c.DisplayName, Reason: c.PauseReason, OccurredAt: now}); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, "connect.connection.disconnected", "connect.connection", c.ID.String(), nil,
			map[string]any{"reason": c.PauseReason, "token": revoked}); err != nil {
			return err
		}
		// buyer data that came only from this channel is erased (crm contacts, their order snapshots); orders,
		// payouts and books entries stay (ADR-0025 §7)
		return s.openPrivacyRequest(ctx, tx, tid, *c, privacyDisconnect, nil, commerce.PrivacyRequest{}, now)
	})
}
