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
