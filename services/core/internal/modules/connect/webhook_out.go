package connect

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/vault"
)

// Outbound webhooks (ADR-0025 §6). Wire format (kb/architecture/open-platform.md §3):
//
//	POST <endpoint url>
//	Content-Type: application/json
//	User-Agent: owletly-webhooks/1
//	X-Owletly-Event-Id: <event id>            (stable across retries and replays: dedupe on it)
//	X-Owletly-Event-Type: sales.order.dispatched
//	X-Owletly-Delivery-Id: <delivery id>
//	X-Owletly-Signature: t=<unix seconds>,v1=<hex HMAC-SHA256(secret, "<t>.<raw body>")>[,v1=<previous secret>]
//
//	{"id": "<event id>", "type": "...", "created_at": "...", "api_version": "2026-12-04", "workspace_id": "...",
//	 "delivery_id": "...", "data": {...allowlisted fields...}}
//
// The HMAC key is the whole secret string ("whsec_..."), shown once at creation or rotation and stored sealed.

// Webhook constants.
const (
	WebhookAPIVersion      = "2026-12-04"
	WebhookSignatureHeader = "X-Owletly-Signature"
	WebhookEventIDHeader   = "X-Owletly-Event-Id"
	webhookSecretPrefix    = "whsec_"
	webhookTestEventType   = "connect.webhook_endpoint.tested"
	rotationGrace          = 24 * time.Hour
	maxAttemptLog          = 20
)

// endpointStatus is one of the endpoint statuses and disable reasons below.
type endpointStatus = string

// Endpoint statuses and disable reasons.
const (
	endpointActive   endpointStatus = "active"
	endpointDisabled endpointStatus = "disabled"
	disabledOwner                   = "owner"
	disabledFailures                = "failures"
	disabledOps                     = "ops"
)

// deliveryTrigger is one of the constants below.
type deliveryTrigger = string

// DeliveryStatus is one of the delivery statuses and triggers below.
type DeliveryStatus = string

// Delivery statuses and triggers.
const (
	deliveryPending   DeliveryStatus  = "pending"
	deliverySucceeded DeliveryStatus  = "succeeded"
	deliveryFailed    DeliveryStatus  = "failed"
	deliveryCancelled DeliveryStatus  = "cancelled"
	triggerEvent      deliveryTrigger = "event"
	triggerReplay     deliveryTrigger = "replay"
	triggerTest       deliveryTrigger = "test"
)

// WebhookEndpoint is an outbound webhook endpoint (the secret is never returned after creation / rotation).
type WebhookEndpoint struct {
	ID                  uuid.UUID      `json:"id"`
	URL                 string         `json:"url"`
	Description         string         `json:"description"`
	EventTypes          []string       `json:"event_types"`
	SecretHint          string         `json:"secret_hint"`
	Status              endpointStatus `json:"status"` // active | disabled
	DisabledReason      string         `json:"disabled_reason,omitempty" ts:"'' | 'failures' | 'ops' | 'owner'"`
	DisabledAt          *time.Time     `json:"disabled_at,omitempty"`
	ConsecutiveFailures int            `json:"consecutive_failures"`
	FailingSince        *time.Time     `json:"failing_since,omitempty"`
	LastSuccessAt       *time.Time     `json:"last_success_at,omitempty"`
	LastFailureAt       *time.Time     `json:"last_failure_at,omitempty"`
	LastError           string         `json:"last_error,omitempty"`
	// Notice is the owner-facing explanation of a disabled endpoint (console banner).
	Notice    string    `json:"notice,omitempty"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Version   int       `json:"version"`

	sealed         string
	sealedPrevious string
	previousUntil  *time.Time
}

// EndpointWithSecret is the answer of create and rotate: the secret is shown this once.
type EndpointWithSecret struct {
	Endpoint WebhookEndpoint `json:"endpoint"`
	Secret   string          `json:"secret"`
}

// WebhookDelivery is one delivery in the log.
type WebhookDelivery struct {
	ID             uuid.UUID       `json:"id"`
	EndpointID     uuid.UUID       `json:"endpoint_id"`
	EventID        uuid.UUID       `json:"event_id"`
	EventType      string          `json:"event_type"`
	OccurredAt     time.Time       `json:"occurred_at"`
	Status         DeliveryStatus  `json:"status"` // pending | succeeded | failed | cancelled
	Attempts       int             `json:"attempts"`
	NextAttemptAt  *time.Time      `json:"next_attempt_at,omitempty"`
	LastAttemptAt  *time.Time      `json:"last_attempt_at,omitempty"`
	ResponseStatus *int            `json:"response_status,omitempty"`
	ResponseMS     *int            `json:"response_ms,omitempty"`
	LastError      string          `json:"last_error,omitempty"`
	Trigger        deliveryTrigger `json:"trigger"` // event | replay | test
	ReplayOf       *uuid.UUID      `json:"replay_of,omitempty"`
	CreatedBy      string          `json:"created_by,omitempty" ts:"-"`
	DeliveredAt    *time.Time      `json:"delivered_at,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	Payload        json.RawMessage `json:"payload,omitempty" ts:"Record<string, unknown>"`                                                // detail only
	AttemptLog     json.RawMessage `json:"attempt_log,omitempty" ts:"{ at: string; error: string; ms: number; status: number | null }[]"` // detail only
}

// EndpointInput is POST /webhook-endpoints and PATCH /webhook-endpoints/{id} (absent fields unchanged on PATCH).
type EndpointInput struct {
	URL         *string  `json:"url"`
	EventTypes  []string `json:"event_types"`
	Description *string  `json:"description"`
	Enabled     *bool    `json:"enabled"`
	Version     *int     `json:"version"`
}

// WebhookEndpointDisabledEvent is connect.webhook_endpoint.disabled (ids and counters only, never the URL).
type WebhookEndpointDisabledEvent struct {
	EndpointID          uuid.UUID  `json:"endpoint_id"`
	Reason              string     `json:"reason"` // failures | ops
	ConsecutiveFailures int        `json:"consecutive_failures"`
	FailingSince        *time.Time `json:"failing_since,omitempty"`
}

// --- signing -------------------------------------------------------------------------------------------------------

// SignWebhook returns the X-Owletly-Signature value for body sent at t with the given secrets (the current one first).
func SignWebhook(t time.Time, body []byte, secrets ...string) string {
	ts := strconv.FormatInt(t.Unix(), 10)
	parts := []string{"t=" + ts}
	for _, sec := range secrets {
		if sec == "" {
			continue
		}
		mac := hmac.New(sha256.New, []byte(sec))
		mac.Write([]byte(ts + "."))
		mac.Write(body)
		parts = append(parts, "v1="+hex.EncodeToString(mac.Sum(nil)))
	}
	return strings.Join(parts, ",")
}

// ErrWebhookSignature is returned by VerifyWebhookSignature for a missing, malformed, wrong or stale signature.
var ErrWebhookSignature = errors.New("owletly webhook: invalid signature")

// VerifyWebhookSignature checks an X-Owletly-Signature header the way receivers must: constant-time comparison of
// every v1 against HMAC-SHA256(secret, "<t>.<body>") and |now − t| ≤ tolerance (replay window).
func VerifyWebhookSignature(secret, header string, body []byte, tolerance time.Duration, now time.Time) error {
	var ts string
	var sigs []string
	for _, p := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(p), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			ts = v
		case "v1":
			sigs = append(sigs, v)
		}
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || len(sigs) == 0 {
		return ErrWebhookSignature
	}
	if d := now.Sub(time.Unix(sec, 0)); d > tolerance || d < -tolerance {
		return ErrWebhookSignature
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	want := []byte(hex.EncodeToString(mac.Sum(nil)))
	ok := false
	for _, s := range sigs {
		if hmac.Equal([]byte(s), want) {
			ok = true
		}
	}
	if !ok {
		return ErrWebhookSignature
	}
	return nil
}

func newWebhookSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return webhookSecretPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

func secretPurpose(id uuid.UUID) string { return "connect:webhook_endpoint:" + id.String() + ":secret" }

// webhookBackoff is the delay after attempt n (1-based): base·2^(n−1), capped, with a deterministic jitter of up to
// 10 % taken from the delivery id (no thundering herd, reproducible in tests).
func webhookBackoff(n int, base, maxDelay time.Duration, id uuid.UUID) time.Duration {
	d := base
	for i := 1; i < n && d < maxDelay; i++ {
		d *= 2
	}
	if d > maxDelay {
		d = maxDelay
	}
	return d + d*time.Duration(id[15]%11)/100
}

// --- HTTP client -----------------------------------------------------------------------------------------------------

var webhookClients sync.Map // "timeout|private" → *http.Client

// webhookHTTPClient is commerce's SSRF-safe client (public addresses only, checked when dialling: DNS rebinding)
// that never follows redirects (a 3xx is a failed delivery). allowPrivate is the simulator-mode exception.
func webhookHTTPClient(timeout time.Duration, allowPrivate bool) *http.Client {
	key := timeout.String() + "|" + strconv.FormatBool(allowPrivate)
	if c, ok := webhookClients.Load(key); ok {
		return c.(*http.Client)
	}
	c := commerce.SafeHTTPClient(timeout, allowPrivate)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	webhookClients.Store(key, c)
	return c
}

// devException reports whether the SSRF guard's development exception applies: http and private addresses are
// accepted so a local receiver can be used, in OWLETLY_ENV dev / test with the simulator only — never live, and never
// in a simulator-mode staging deployment (OWLETLY_ENV=prod), which is reachable from the internet (2026-12-05 review).
func (op *openPlatform) devException() bool {
	return op.d.Integr.Simulated() && op.d.Config.DevExceptions()
}

// validateEndpointURL runs the SSRF guard and keeps the URL's path and query (receivers such as Zapier carry their
// hook id there); fragments are dropped.
func (op *openPlatform) validateEndpointURL(ctx context.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || !strings.Contains(raw, "://") {
		return "", commerce.ErrUnsafeURL.WithMessage("enter the endpoint's full URL, e.g. https://hooks.example.com/owletly")
	}
	if _, err := commerce.ValidateMerchantURL(ctx, raw, commerce.URLPolicy{AllowInsecure: op.devException()}); err != nil {
		return "", err
	}
	u.Fragment, u.RawFragment = "", ""
	u.Scheme, u.Host = strings.ToLower(u.Scheme), strings.ToLower(u.Host)
	return u.String(), nil
}

func normalizeEventTypes(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, apperr.Invalid("event types required", apperr.Field("event_types", "required", "subscribe to at least one event type (GET /v1/connect/webhook-events)"))
	}
	var out []string
	for _, t := range in {
		t = strings.TrimSpace(t)
		if _, ok := webhookSpecByType[t]; !ok {
			return nil, apperr.Invalid("unknown event type", apperr.Field("event_types", "invalid", "unknown event type "+t+" (see GET /v1/connect/webhook-events)"))
		}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out, nil
}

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

// --- fan-out (event subscription) ---------------------------------------------------------------------------------------

// onEvent turns a domain event into one delivery per active endpoint subscribed to its type (idempotent per
// (endpoint, event)). Flag off: nothing is created. Module killed: the relay retries later.
func (op *openPlatform) onEvent(ctx context.Context, e events.Event) error {
	if e.TenantID == uuid.Nil {
		return nil
	}
	payload, skip, ok := projectWebhookPayload(e.Type, e.Data)
	if !ok || skip {
		return nil
	}
	if !op.d.Flags.Enabled(ctx, e.TenantID, FlagOpenWebhooks) {
		return nil
	}
	if err := op.d.RefuseIfKilled(ctx, e.TenantID); err != nil {
		return err
	}
	return op.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id FROM connect.webhook_endpoints WHERE status = 'active' AND $1 = ANY(event_types)`, e.Type)
		if err != nil {
			return err
		}
		var eps []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			eps = append(eps, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, ep := range eps {
			d := WebhookDelivery{ID: ids.New(), EndpointID: ep, EventID: e.ID, EventType: e.Type, OccurredAt: e.OccurredAt, Trigger: triggerEvent}
			if _, err := op.insertDelivery(ctx, tx, e.TenantID, d, payload); err != nil {
				return err
			}
		}
		return nil
	})
}

// --- delivery job ---------------------------------------------------------------------------------------------------------

type deliveryJob struct {
	DeliveryID uuid.UUID `json:"delivery_id"`
}

// webhookEnvelope is the delivered body.
type webhookEnvelope struct {
	ID          uuid.UUID       `json:"id"`
	Type        string          `json:"type"`
	CreatedAt   time.Time       `json:"created_at"`
	APIVersion  string          `json:"api_version"`
	WorkspaceID uuid.UUID       `json:"workspace_id"`
	DeliveryID  uuid.UUID       `json:"delivery_id"`
	Data        json.RawMessage `json:"data"`
}

func (op *openPlatform) runDelivery(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(errors.New("connect: delivery job without tenant"))
	}
	var in deliveryJob
	if err := j.Decode(&in); err != nil || in.DeliveryID == uuid.Nil {
		return jobs.Permanent(errors.New("connect: bad delivery job payload"))
	}
	delay, err := op.Deliver(ctx, *j.TenantID, in.DeliveryID)
	if errors.Is(err, errOpSkip) {
		return nil
	}
	if delay > 0 {
		return jobs.RetryAfter(err, delay)
	}
	return err
}

// Deliver makes one attempt of a pending delivery. It returns the delay before the next attempt (> 0 when the
// attempt failed and another one is due).
func (op *openPlatform) Deliver(ctx context.Context, tid, id uuid.UUID) (time.Duration, error) {
	if !op.d.Flags.Enabled(ctx, tid, FlagOpenWebhooks) {
		return 15 * time.Minute, errors.New("connect: outbound webhooks are switched off (flag); the delivery waits")
	}
	cfg, err := op.s.openSettings(ctx, tid)
	if err != nil {
		return 0, err
	}
	var d WebhookDelivery
	var ep WebhookEndpoint
	err = op.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if d, err = getDelivery(ctx, tx, id); err != nil {
			return err
		}
		ep, err = getEndpoint(ctx, tx, d.EndpointID, false)
		return err
	})
	if apperr.IsNotFound(err) {
		return 0, errOpSkip
	}
	if err != nil {
		return 0, err
	}
	if d.Status != deliveryPending {
		return 0, errOpSkip
	}
	if ep.Status != endpointActive {
		return 0, op.closeDelivery(ctx, tid, id, deliveryCancelled, "endpoint_disabled")
	}
	secrets, err := op.openSecrets(tid, ep)
	if err != nil {
		return 0, err
	}
	body, err := json.Marshal(webhookEnvelope{ID: d.EventID, Type: d.EventType, CreatedAt: d.OccurredAt.UTC(), APIVersion: WebhookAPIVersion,
		WorkspaceID: tid, DeliveryID: d.ID, Data: d.Payload})
	if err != nil {
		return 0, err
	}
	start := time.Now()
	status, sendErr := op.send(ctx, ep.URL, d, body, secrets, time.Duration(cfg.OpenPlatform.WebhookTimeoutSeconds)*time.Second)
	ms := int(time.Since(start).Milliseconds())
	return op.recordAttempt(ctx, tid, d, ep.ID, status, ms, sendErr, cfg)
}

func (op *openPlatform) openSecrets(tid uuid.UUID, ep WebhookEndpoint) ([]string, error) {
	cur, err := op.d.Vault.OpenString(tid, secretPurpose(ep.ID), ep.sealed)
	if err != nil {
		return nil, fmt.Errorf("connect: open webhook secret: %w", err)
	}
	out := []string{cur}
	if ep.sealedPrevious != "" && ep.previousUntil != nil && op.s.now().Before(*ep.previousUntil) {
		if prev, err := op.d.Vault.OpenString(tid, secretPurpose(ep.ID), ep.sealedPrevious); err == nil {
			out = append(out, prev)
		}
	}
	return out, nil
}

// send POSTs one attempt; it returns the HTTP status (0 when no answer) and the failure, never the response body.
func (op *openPlatform) send(ctx context.Context, target string, d WebhookDelivery, body []byte, secrets []string, timeout time.Duration) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(string(body)))
	if err != nil {
		return 0, errors.New("invalid endpoint URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "owletly-webhooks/1")
	req.Header.Set(WebhookEventIDHeader, d.EventID.String())
	req.Header.Set("X-Owletly-Event-Type", d.EventType)
	req.Header.Set("X-Owletly-Delivery-Id", d.ID.String())
	req.Header.Set(WebhookSignatureHeader, SignWebhook(op.s.now(), body, secrets...))
	resp, err := op.httpClient(timeout, op.devException()).Do(req)
	if err != nil {
		return 0, errors.New(describeSendError(err))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return resp.StatusCode, fmt.Errorf("HTTP %d (redirects are not followed)", resp.StatusCode)
		}
		return resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

func describeSendError(err error) string {
	var ne net.Error
	switch {
	case errors.As(err, &ne) && ne.Timeout():
		return "timeout"
	case strings.Contains(err.Error(), "non-public address"):
		return "refused: the endpoint resolves to a non-public address"
	case strings.Contains(err.Error(), "connection refused"):
		return "connection refused"
	case strings.Contains(err.Error(), "no such host"):
		return "host not found"
	case strings.Contains(err.Error(), "certificate"), strings.Contains(err.Error(), "tls"):
		return "TLS error"
	}
	return "network error"
}

func (op *openPlatform) closeDelivery(ctx context.Context, tid, id uuid.UUID, status, reason string) error {
	return op.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE connect.webhook_deliveries SET status=$2, next_attempt_at=NULL, last_error=$3, updated_at=$4
			WHERE id=$1 AND status='pending'`, id, status, reason, op.s.now())
		return err
	})
}

// recordAttempt stores an attempt, updates the endpoint's health and disables it after sustained failure.
func (op *openPlatform) recordAttempt(ctx context.Context, tid uuid.UUID, d WebhookDelivery, endpointID uuid.UUID, status, ms int,
	sendErr error, cfg openSettings) (time.Duration, error) {
	now := op.s.now()
	o := cfg.OpenPlatform
	var delay time.Duration
	errText := ""
	if sendErr != nil {
		errText = cleanText(sendErr.Error(), 300)
	}
	var statusPtr *int
	if status > 0 {
		statusPtr = &status
	}
	entry, _ := json.Marshal(map[string]any{"at": now, "status": statusPtr, "ms": ms, "error": errText})
	err := op.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		attempts := d.Attempts + 1
		newStatus, next := deliverySucceeded, (*time.Time)(nil)
		var delivered *time.Time
		if sendErr == nil {
			delivered = &now
		} else if attempts >= o.WebhookMaxAttempts {
			newStatus = deliveryFailed
		} else {
			newStatus = deliveryPending
			delay = webhookBackoff(attempts, time.Duration(o.WebhookBackoffBaseSeconds)*time.Second,
				time.Duration(o.WebhookBackoffMaxSeconds)*time.Second, d.ID)
			t := now.Add(delay)
			next = &t
		}
		tag, err := tx.Exec(ctx, `UPDATE connect.webhook_deliveries SET attempts=$2, status=$3, next_attempt_at=$4, last_attempt_at=$5,
			response_status=$6, response_ms=$7, last_error=$8, delivered_at=$9, updated_at=$5,
			attempt_log = (CASE WHEN jsonb_array_length(attempt_log) >= $11 THEN attempt_log - 0 ELSE attempt_log END) || jsonb_build_array($10::jsonb)
			WHERE id=$1 AND status='pending'`, d.ID, attempts, newStatus, next, now, statusPtr, ms, errText, delivered, string(entry), maxAttemptLog)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		if sendErr == nil {
			_, err := tx.Exec(ctx, `UPDATE connect.webhook_endpoints SET consecutive_failures=0, failing_since=NULL, last_success_at=$2
				WHERE id=$1`, endpointID, now)
			return err
		}
		var failures int
		var since time.Time
		var epStatus string
		if err := tx.QueryRow(ctx, `UPDATE connect.webhook_endpoints SET consecutive_failures=consecutive_failures+1,
			failing_since=coalesce(failing_since, $2), last_failure_at=$2, last_error=$3 WHERE id=$1
			RETURNING consecutive_failures, failing_since, status`, endpointID, now, errText).Scan(&failures, &since, &epStatus); err != nil {
			return err
		}
		if epStatus == endpointActive && failures >= o.WebhookDisableAfterFailures &&
			now.Sub(since) >= time.Duration(o.WebhookDisableAfterHours)*time.Hour {
			delay = 0
			op.d.Log.Warn("connect: webhook endpoint disabled after sustained failure", "tenant_id", tid, "endpoint_id", endpointID,
				"failures", failures)
			return op.setEnabledTx(audit.WithActor(ctx, audit.System("connect.webhooks")), tx, tid, endpointID, false, disabledFailures, "system")
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if sendErr != nil && delay > 0 {
		return delay, fmt.Errorf("connect: webhook delivery attempt failed: %s", errText)
	}
	return 0, nil
}

// --- sweep (every minute, cluster-wide) -----------------------------------------------------------------------------------

func (op *openPlatform) runSweep(ctx context.Context, _ jobs.Job) error {
	now := op.s.now()
	var due []dueRow
	if err := op.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id, delivery_id FROM connect.due_webhook_deliveries($1, $2)`, now.Add(-time.Minute), 500)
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
		return err
	}
	for _, r := range due {
		if op.d.RefuseIfKilled(ctx, r.TenantID) != nil || !op.d.Flags.Enabled(ctx, r.TenantID, FlagOpenWebhooks) {
			continue
		}
		if err := op.d.DB.InTenantTx(ctx, r.TenantID, func(tx pgx.Tx) error {
			return op.s.enqueue(ctx, tx, r.TenantID, JobDeliverWebhook, deliveryJob{DeliveryID: r.ConnectionID}, "connect:whd:"+r.ConnectionID.String(), time.Time{})
		}); err != nil {
			return err
		}
	}
	// assistant orders nobody confirmed in time (mcp_confirm.go)
	if err := op.expireConfirmations(ctx, now); err != nil {
		return err
	}
	// retention: at most once an hour per process group
	if n, err := op.d.Cache.Incr(ctx, "connect:open_platform:prune", time.Hour); err == nil && n == 1 {
		return op.prune(ctx, now)
	}
	return nil
}

func (op *openPlatform) prune(ctx context.Context, now time.Time) error {
	var tenants []uuid.UUID
	if err := op.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id FROM connect.webhook_delivery_tenants($1, $2)`, now.Add(-24*time.Hour), 1000)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t uuid.UUID
			if err := rows.Scan(&t); err != nil {
				return err
			}
			tenants = append(tenants, t)
		}
		return rows.Err()
	}); err != nil {
		return err
	}
	for _, tid := range tenants {
		cfg, err := op.s.openSettings(ctx, tid)
		if err != nil {
			return err
		}
		cutoff := now.Add(-time.Duration(cfg.OpenPlatform.DeliveryRetentionDays) * 24 * time.Hour)
		if err := op.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `DELETE FROM connect.webhook_deliveries WHERE created_at < $1 AND status <> 'pending'`, cutoff)
			return err
		}); err != nil {
			return err
		}
	}
	// MCP usage counters (ops health) are kept 30 days
	return op.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM connect.mcp_usage WHERE hour < $1`, now.Add(-mcpUsageRetention))
		return err
	})
}

// rewrapEndpointSecrets re-seals endpoint secrets with the current vault key (part of connect.rewrap_secrets).
func (op *openPlatform) rewrapEndpointSecrets(ctx context.Context) (int, error) {
	prefix := vault.Prefix + "." + op.d.Vault.KeyID() + "."
	var rows []dueRow
	if err := op.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		r, err := tx.Query(ctx, `SELECT tenant_id, endpoint_id FROM connect.webhook_secrets_to_rewrap($1, $2)`, prefix, 5000)
		if err != nil {
			return err
		}
		defer r.Close()
		for r.Next() {
			var x dueRow
			if err := r.Scan(&x.TenantID, &x.ConnectionID); err != nil {
				return err
			}
			rows = append(rows, x)
		}
		return r.Err()
	}); err != nil {
		return 0, err
	}
	n := 0
	for _, x := range rows {
		err := op.d.DB.InTenantTx(ctx, x.TenantID, func(tx pgx.Tx) error {
			ep, err := getEndpoint(ctx, tx, x.ConnectionID, true)
			if err != nil {
				return err
			}
			cur, err := op.d.Vault.Rewrap(ep.sealed)
			if err != nil {
				return err
			}
			prev := ep.sealedPrevious
			if prev != "" {
				if prev, err = op.d.Vault.Rewrap(prev); err != nil {
					return err
				}
			}
			_, err = tx.Exec(ctx, `UPDATE connect.webhook_endpoints SET sealed_secret=$2, sealed_previous_secret=$3 WHERE id=$1`, ep.ID, cur, prev)
			return err
		})
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
