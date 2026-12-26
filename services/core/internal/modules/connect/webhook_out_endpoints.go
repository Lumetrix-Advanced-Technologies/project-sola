package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

// --- store -------------------------------------------------------------------------------------------------------------

const endpointCols = `id, url, description, event_types, secret_hint, status, disabled_reason, disabled_at, consecutive_failures,
	failing_since, last_success_at, last_failure_at, last_error, created_by, created_at, updated_at, version,
	sealed_secret, sealed_previous_secret, previous_secret_expires_at`

func scanEndpoint(row pgx.Row) (WebhookEndpoint, error) {
	var e WebhookEndpoint
	err := row.Scan(&e.ID, &e.URL, &e.Description, &e.EventTypes, &e.SecretHint, &e.Status, &e.DisabledReason, &e.DisabledAt,
		&e.ConsecutiveFailures, &e.FailingSince, &e.LastSuccessAt, &e.LastFailureAt, &e.LastError, &e.CreatedBy, &e.CreatedAt,
		&e.UpdatedAt, &e.Version, &e.sealed, &e.sealedPrevious, &e.previousUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		return e, apperr.NotFound("webhook endpoint", nil)
	}
	if err == nil && e.Status == endpointDisabled {
		switch e.DisabledReason {
		case disabledFailures:
			e.Notice = "Disabled because deliveries kept failing. Fix the receiver, then enable the endpoint again; failed deliveries can be replayed."
		case disabledOps:
			e.Notice = "Disabled by Owletly support. Contact support or enable it again once the receiver works."
		default:
			e.Notice = "Disabled by you. Enable it to receive events again."
		}
	}
	return e, err
}

func getEndpoint(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (WebhookEndpoint, error) {
	q := `SELECT ` + endpointCols + ` FROM connect.webhook_endpoints WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanEndpoint(tx.QueryRow(ctx, q, id))
}

const deliveryCols = `id, endpoint_id, event_id, event_type, occurred_at, status, attempts, next_attempt_at, last_attempt_at,
	response_status, response_ms, last_error, trigger, replay_of, created_by, delivered_at, created_at`

func scanDelivery(row pgx.Row, detail bool) (WebhookDelivery, error) {
	var d WebhookDelivery
	dst := []any{&d.ID, &d.EndpointID, &d.EventID, &d.EventType, &d.OccurredAt, &d.Status, &d.Attempts, &d.NextAttemptAt,
		&d.LastAttemptAt, &d.ResponseStatus, &d.ResponseMS, &d.LastError, &d.Trigger, &d.ReplayOf, &d.CreatedBy, &d.DeliveredAt, &d.CreatedAt}
	if detail {
		dst = append(dst, &d.Payload, &d.AttemptLog)
	}
	err := row.Scan(dst...)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, apperr.NotFound("webhook delivery", nil)
	}
	return d, err
}

func getDelivery(ctx context.Context, tx pgx.Tx, id uuid.UUID) (WebhookDelivery, error) {
	return scanDelivery(tx.QueryRow(ctx, `SELECT `+deliveryCols+`, payload, attempt_log FROM connect.webhook_deliveries WHERE id = $1`, id), true)
}

// insertDelivery creates a pending delivery and its job (in the caller's tenant tx). With trigger event a second
// delivery of the same event to the same endpoint is a no-op (false).
func (op *openPlatform) insertDelivery(ctx context.Context, tx pgx.Tx, tid uuid.UUID, d WebhookDelivery, payload map[string]any) (bool, error) {
	now := op.s.now()
	b, err := json.Marshal(payload)
	if err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO connect.webhook_deliveries (id, tenant_id, endpoint_id, event_id, event_type, occurred_at, payload,
		status, next_attempt_at, trigger, replay_of, created_by, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,'pending',$8,$9,$10,$11,$8,$8)
		ON CONFLICT (endpoint_id, event_id) WHERE trigger = 'event' DO NOTHING`,
		d.ID, tid, d.EndpointID, d.EventID, d.EventType, d.OccurredAt, b, now, d.Trigger, d.ReplayOf, d.CreatedBy)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	return true, op.s.enqueue(ctx, tx, tid, JobDeliverWebhook, map[string]any{"delivery_id": d.ID}, "connect:whd:"+d.ID.String(), time.Time{})
}

// --- endpoints API (service) ---------------------------------------------------------------------------------------------

func (op *openPlatform) ListEndpoints(ctx context.Context, tid uuid.UUID) ([]WebhookEndpoint, error) {
	out := []WebhookEndpoint{}
	err := op.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+endpointCols+` FROM connect.webhook_endpoints ORDER BY created_at DESC, id DESC LIMIT 200`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			e, err := scanEndpoint(rows)
			if err != nil {
				return err
			}
			out = append(out, e)
		}
		return rows.Err()
	})
	return out, err
}

func (op *openPlatform) GetEndpoint(ctx context.Context, tid, id uuid.UUID) (WebhookEndpoint, error) {
	return db.TenantRead(ctx, op.d.DB, tid, func(tx pgx.Tx) (WebhookEndpoint, error) {
		return getEndpoint(ctx, tx, id, false)
	})
}

func endpointAudit(e WebhookEndpoint) map[string]any {
	host := ""
	if u, err := url.Parse(e.URL); err == nil {
		host = u.Host // never the path or query: receivers carry capability tokens there
	}
	return map[string]any{"host": host, "event_types": e.EventTypes, "status": e.Status, "secret_hint": e.SecretHint}
}

func (op *openPlatform) CreateEndpoint(ctx context.Context, tid uuid.UUID, in EndpointInput, actor string) (EndpointWithSecret, error) {
	if in.URL == nil {
		return EndpointWithSecret{}, apperr.Invalid("url required", apperr.Field("url", "required", "the endpoint's https URL"))
	}
	u, err := op.validateEndpointURL(ctx, *in.URL)
	if err != nil {
		return EndpointWithSecret{}, err
	}
	types, err := normalizeEventTypes(in.EventTypes)
	if err != nil {
		return EndpointWithSecret{}, err
	}
	desc := ""
	if in.Description != nil {
		desc = cleanText(*in.Description, 200)
	}
	cfg, err := op.s.openSettings(ctx, tid)
	if err != nil {
		return EndpointWithSecret{}, err
	}
	secret, err := newWebhookSecret()
	if err != nil {
		return EndpointWithSecret{}, err
	}
	now := op.s.now()
	e := WebhookEndpoint{ID: ids.New(), URL: u, Description: desc, EventTypes: types, SecretHint: vault.Hint(secret),
		Status: endpointActive, CreatedBy: actor, CreatedAt: now, UpdatedAt: now, Version: 1}
	if e.sealed, err = op.d.Vault.SealString(tid, secretPurpose(e.ID), secret); err != nil {
		return EndpointWithSecret{}, err
	}
	err = op.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM connect.webhook_endpoints`).Scan(&n); err != nil {
			return err
		}
		if n >= cfg.OpenPlatform.WebhookMaxEndpoints {
			return apperr.Conflict("too_many_endpoints", fmt.Sprintf("a workspace can have at most %d webhook endpoints", cfg.OpenPlatform.WebhookMaxEndpoints))
		}
		if _, err := tx.Exec(ctx, `INSERT INTO connect.webhook_endpoints (id, tenant_id, url, description, event_types, sealed_secret,
			secret_hint, status, created_by, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,'active',$8,$9,$9)`,
			e.ID, tid, e.URL, e.Description, e.EventTypes, e.sealed, e.SecretHint, actor, now); err != nil {
			return err
		}
		return op.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.webhook_endpoint.created", Resource: "connect.webhook_endpoint",
			ResourceID: e.ID.String(), After: endpointAudit(e)})
	})
	if err != nil {
		return EndpointWithSecret{}, err
	}
	return EndpointWithSecret{Endpoint: e, Secret: secret}, nil
}

func (op *openPlatform) UpdateEndpoint(ctx context.Context, tid, id uuid.UUID, in EndpointInput, actor string) (WebhookEndpoint, error) {
	var newURL string
	if in.URL != nil {
		var err error
		if newURL, err = op.validateEndpointURL(ctx, *in.URL); err != nil {
			return WebhookEndpoint{}, err
		}
	}
	var types []string
	if in.EventTypes != nil {
		var err error
		if types, err = normalizeEventTypes(in.EventTypes); err != nil {
			return WebhookEndpoint{}, err
		}
	}
	var out WebhookEndpoint
	err := op.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		cur, err := getEndpoint(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if in.Version != nil && *in.Version != cur.Version {
			return apperr.Conflict("version_conflict", "the endpoint changed meanwhile; reload it")
		}
		next := cur
		if in.URL != nil {
			next.URL = newURL
		}
		if types != nil {
			next.EventTypes = types
		}
		if in.Description != nil {
			next.Description = cleanText(*in.Description, 200)
		}
		now := op.s.now()
		if _, err := tx.Exec(ctx, `UPDATE connect.webhook_endpoints SET url=$2, event_types=$3, description=$4, updated_at=$5,
			version=version+1 WHERE id=$1`, id, next.URL, next.EventTypes, next.Description, now); err != nil {
			return err
		}
		if err := op.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.webhook_endpoint.updated", Resource: "connect.webhook_endpoint",
			ResourceID: id.String(), Before: endpointAudit(cur), After: endpointAudit(next)}); err != nil {
			return err
		}
		if in.Enabled != nil && (*in.Enabled != (cur.Status == endpointActive)) {
			if err := op.setEnabledTx(ctx, tx, tid, id, *in.Enabled, disabledOwner, actor); err != nil {
				return err
			}
		}
		out, err = getEndpoint(ctx, tx, id, false)
		return err
	})
	return out, err
}

func (op *openPlatform) DeleteEndpoint(ctx context.Context, tid, id uuid.UUID) error {
	return op.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		cur, err := getEndpoint(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM connect.webhook_endpoints WHERE id = $1`, id); err != nil {
			return err
		}
		return op.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.webhook_endpoint.deleted", Resource: "connect.webhook_endpoint",
			ResourceID: id.String(), Before: endpointAudit(cur)})
	})
}

// RotateSecret issues a new secret (shown once); the previous one keeps signing for 24 hours.
func (op *openPlatform) RotateSecret(ctx context.Context, tid, id uuid.UUID) (EndpointWithSecret, error) {
	secret, err := newWebhookSecret()
	if err != nil {
		return EndpointWithSecret{}, err
	}
	sealed, err := op.d.Vault.SealString(tid, secretPurpose(id), secret)
	if err != nil {
		return EndpointWithSecret{}, err
	}
	var out WebhookEndpoint
	err = op.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		cur, err := getEndpoint(ctx, tx, id, true)
		if err != nil {
			return err
		}
		now := op.s.now()
		until := now.Add(rotationGrace)
		if _, err := tx.Exec(ctx, `UPDATE connect.webhook_endpoints SET sealed_previous_secret = sealed_secret, previous_secret_expires_at = $2,
			sealed_secret = $3, secret_hint = $4, updated_at = $5, version = version + 1 WHERE id = $1`,
			id, until, sealed, vault.Hint(secret), now); err != nil {
			return err
		}
		if err := op.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.webhook_endpoint.secret_rotated", Resource: "connect.webhook_endpoint",
			ResourceID: id.String(), Before: map[string]any{"secret_hint": cur.SecretHint}, After: map[string]any{"secret_hint": vault.Hint(secret),
				"previous_valid_until": until}}); err != nil {
			return err
		}
		out, err = getEndpoint(ctx, tx, id, false)
		return err
	})
	if err != nil {
		return EndpointWithSecret{}, err
	}
	return EndpointWithSecret{Endpoint: out, Secret: secret}, nil
}

// SetEndpointEnabled enables or disables an endpoint (owner, ops).
func (op *openPlatform) SetEndpointEnabled(ctx context.Context, tid, id uuid.UUID, enabled bool, reason, actor string) (WebhookEndpoint, error) {
	var out WebhookEndpoint
	err := op.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := getEndpoint(ctx, tx, id, true); err != nil {
			return err
		}
		if err := op.setEnabledTx(ctx, tx, tid, id, enabled, reason, actor); err != nil {
			return err
		}
		var err error
		out, err = getEndpoint(ctx, tx, id, false)
		return err
	})
	return out, err
}

// setEnabledTx switches an endpoint (row locked by the caller). Disabling cancels its pending deliveries; enabling
// clears the failure counters. An automatic disable (failures) publishes connect.webhook_endpoint.disabled.
func (op *openPlatform) setEnabledTx(ctx context.Context, tx pgx.Tx, tid, id uuid.UUID, enabled bool, reason, actor string) error {
	now := op.s.now()
	if enabled {
		if _, err := tx.Exec(ctx, `UPDATE connect.webhook_endpoints SET status='active', disabled_reason='', disabled_at=NULL,
			consecutive_failures=0, failing_since=NULL, updated_at=$2, version=version+1 WHERE id=$1`, id, now); err != nil {
			return err
		}
		return op.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.webhook_endpoint.enabled", Resource: "connect.webhook_endpoint",
			ResourceID: id.String(), After: map[string]any{"by": actor}})
	}
	var failures int
	var since *time.Time
	if err := tx.QueryRow(ctx, `UPDATE connect.webhook_endpoints SET status='disabled', disabled_reason=$2, disabled_at=$3, updated_at=$3,
		version=version+1 WHERE id=$1 RETURNING consecutive_failures, failing_since`, id, reason, now).Scan(&failures, &since); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE connect.webhook_deliveries SET status='cancelled', next_attempt_at=NULL, last_error='endpoint_disabled',
		updated_at=$2 WHERE endpoint_id=$1 AND status='pending'`, id, now); err != nil {
		return err
	}
	if err := op.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.webhook_endpoint.disabled", Resource: "connect.webhook_endpoint",
		ResourceID: id.String(), After: map[string]any{"reason": reason, "consecutive_failures": failures, "by": actor}}); err != nil {
		return err
	}
	if reason == disabledOwner {
		return nil
	}
	return op.s.publish(ctx, tx, tid, EventWebhookEndpointDisabled, id.String(), WebhookEndpointDisabledEvent{EndpointID: id,
		Reason: reason, ConsecutiveFailures: failures, FailingSince: since})
}

// --- deliveries API ----------------------------------------------------------------------------------------------------

type deliveryCursor struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

func (op *openPlatform) ListDeliveries(ctx context.Context, tid, endpointID uuid.UUID, status string, limit int, after *deliveryCursor) ([]WebhookDelivery, error) {
	out := []WebhookDelivery{}
	err := op.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		if _, err := getEndpoint(ctx, tx, endpointID, false); err != nil {
			return err
		}
		q := `SELECT ` + deliveryCols + ` FROM connect.webhook_deliveries WHERE endpoint_id = $1 AND ($2 = '' OR status = $2)`
		args := []any{endpointID, status}
		if after != nil {
			q += ` AND (created_at, id) < ($3, $4)`
			args = append(args, after.At, after.ID)
		}
		q += fmt.Sprintf(` ORDER BY created_at DESC, id DESC LIMIT %d`, limit)
		rows, err := tx.Query(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			d, err := scanDelivery(rows, false)
			if err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

func (op *openPlatform) GetDelivery(ctx context.Context, tid, id uuid.UUID) (WebhookDelivery, error) {
	return db.TenantRead(ctx, op.d.DB, tid, func(tx pgx.Tx) (WebhookDelivery, error) {
		return getDelivery(ctx, tx, id)
	})
}

// Replay sends a delivery again as a new delivery (same event id and payload).
func (op *openPlatform) Replay(ctx context.Context, tid, id uuid.UUID, actor string) (WebhookDelivery, error) {
	var out WebhookDelivery
	err := op.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		orig, err := getDelivery(ctx, tx, id)
		if err != nil {
			return err
		}
		ep, err := getEndpoint(ctx, tx, orig.EndpointID, false)
		if err != nil {
			return err
		}
		if ep.Status != endpointActive {
			return apperr.Conflict("endpoint_disabled", "enable the endpoint before replaying its deliveries")
		}
		var payload map[string]any
		if err := json.Unmarshal(orig.Payload, &payload); err != nil {
			return err
		}
		root := orig.ID
		if orig.ReplayOf != nil {
			root = *orig.ReplayOf
		}
		nd := WebhookDelivery{ID: ids.New(), EndpointID: orig.EndpointID, EventID: orig.EventID, EventType: orig.EventType,
			OccurredAt: orig.OccurredAt, Trigger: triggerReplay, ReplayOf: &root, CreatedBy: actor}
		if _, err := op.insertDelivery(ctx, tx, tid, nd, payload); err != nil {
			return err
		}
		if err := op.d.Audit.Record(ctx, tx, audit.Entry{Action: "connect.webhook_delivery.replayed", Resource: "connect.webhook_delivery",
			ResourceID: nd.ID.String(), After: map[string]any{"replay_of": root, "event_type": nd.EventType, "endpoint_id": nd.EndpointID}}); err != nil {
			return err
		}
		out, err = getDelivery(ctx, tx, nd.ID)
		return err
	})
	return out, err
}

// SendTest queues a test delivery (type connect.webhook_endpoint.tested) to one endpoint.
func (op *openPlatform) SendTest(ctx context.Context, tid, id uuid.UUID, actor string) (WebhookDelivery, error) {
	var out WebhookDelivery
	err := op.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		ep, err := getEndpoint(ctx, tx, id, false)
		if err != nil {
			return err
		}
		if ep.Status != endpointActive {
			return apperr.Conflict("endpoint_disabled", "enable the endpoint before testing it")
		}
		nd := WebhookDelivery{ID: ids.New(), EndpointID: id, EventID: ids.New(), EventType: webhookTestEventType,
			OccurredAt: op.s.now(), Trigger: triggerTest, CreatedBy: actor}
		if _, err := op.insertDelivery(ctx, tx, tid, nd, map[string]any{"endpoint_id": id,
			"message": "This is a test delivery from Owletly. Verify its X-Owletly-Signature with your endpoint secret."}); err != nil {
			return err
		}
		out, err = getDelivery(ctx, tx, nd.ID)
		return err
	})
	return out, err
}
