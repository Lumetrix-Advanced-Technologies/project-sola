package connect

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// Webhook registration (commerce.WebhookRegistrar, run 2): platforms whose webhooks are registered per shop through
// their API (WooCommerce, Shopify shop-level subscriptions) are told where to deliver right after a connection is
// made, and again whenever the public origin (setting callback_base_url) changes — the tick compares each active
// connection's webhooks_url with the current target and queues connect.ensure_webhooks. Failures are recorded on the
// connection (webhooks_error) and retried; the orders poll keeps the connection correct meanwhile.

// HooksPath is the webhook ingress of a platform (module HookRouter: /hooks/connect/{platform}).
func hooksTarget(cfg Settings, platform string) string {
	return strings.TrimRight(cfg.CallbackBaseURL, "/") + "/hooks/connect/" + platform
}

// afterConnect runs the post-connect steps that need the connection to exist (best effort; the tick retries).
func (s *service) afterConnect(ctx context.Context, tid uuid.UUID, c Connection) {
	if err := s.EnsureWebhooks(ctx, tid, c.ID); err != nil && !errors.Is(err, errSkip) {
		s.d.Log.Warn("connect: webhooks not registered yet (retried by the tick)", "connection", c.ID, "code", apperr.From(err).Code)
	}
}

// EnsureWebhooks (re)registers a connection's platform webhooks on the current target.
func (s *service) EnsureWebhooks(ctx context.Context, tid, connID uuid.UUID) error {
	c, err := s.connFor(ctx, tid, connID)
	if err != nil {
		return err
	}
	if c.Status != StatusActive || c.OpsKilled || !s.platformEnabled(ctx, tid, c.Platform) {
		return errSkip
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	target := hooksTarget(cfg, c.Platform)
	if s.d.Integr.Simulated() {
		target = hooksTarget(cfg, "simulator")
	}
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return err
	}
	// platforms without a registrar take their webhooks from the app configuration (operators register the target
	// there) or poll only: the target is still recorded so the sweep leaves them alone until the origin changes
	var rerr error
	if reg, ok := p.(commerce.WebhookRegistrar); ok {
		_, rerr = reg.EnsureWebhooks(ctx, commerce.WebhookTarget{HooksURL: target})
	}
	now := s.now()
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if rerr != nil {
			_, err := tx.Exec(ctx, `UPDATE connect.connections SET webhooks_error=left($2,300), updated_at=$3 WHERE id=$1`, c.ID,
				apperr.From(rerr).Code+": "+apperr.From(rerr).Message, now)
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.connections SET webhooks_url=$2, webhooks_at=$3, webhooks_error='', updated_at=$3 WHERE id=$1`,
			c.ID, target, now); err != nil {
			return err
		}
		if c.WebhooksURL != target {
			return s.audit(ctx, tx, "connect.webhooks.registered", "connect.connection", c.ID.String(),
				map[string]any{"webhooks_url": c.WebhooksURL}, map[string]any{"webhooks_url": target})
		}
		return nil
	}); err != nil {
		return err
	}
	return rerr
}

// webhookSweep queues a registration for every active connection of the tenant whose webhooks point elsewhere than
// the current target (callback_base_url changed) — a cheap per-tenant query run by the tick.
func (s *service) webhookSweep(ctx context.Context, tid uuid.UUID, now time.Time) {
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return
	}
	base := strings.TrimRight(cfg.CallbackBaseURL, "/") + "/hooks/connect/"
	_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, platform FROM connect.connections WHERE status='active' AND NOT ops_killed
			AND (webhooks_at IS NULL OR webhooks_url NOT LIKE $1 || '%' OR webhooks_error <> '') AND (webhooks_at IS NULL OR webhooks_at < $2)
			LIMIT 200`, base, now.Add(-10*time.Minute))
		if err != nil {
			return err
		}
		type item struct {
			id       uuid.UUID
			platform string
		}
		var due []item
		for rows.Next() {
			var it item
			if err := rows.Scan(&it.id, &it.platform); err != nil {
				rows.Close()
				return err
			}
			due = append(due, it)
		}
		rows.Close()
		for _, it := range due {
			if err := s.enqueue(ctx, tx, tid, JobEnsureWebhooks, connJob{ConnectionID: it.id, Trigger: TriggerSchedule},
				"connect:hooks:"+it.id.String()+":"+digestHex([]byte(base))[:12], time.Time{}); err != nil {
				return err
			}
			// mark the attempt so a poll-only platform is not re-queued every tick
			if _, err := tx.Exec(ctx, `UPDATE connect.connections SET webhooks_at=$2 WHERE id=$1 AND webhooks_at IS NULL`, it.id, now); err != nil {
				return err
			}
		}
		return nil
	})
}
