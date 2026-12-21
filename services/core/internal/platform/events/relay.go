package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/telemetry"
)

// Delivery modes.
const (
	ModeInProcess = "inprocess" // OWLETLY_NATS_URL empty: the relay calls handlers directly
	ModeNATS      = "nats"      // relay publishes to JetStream; durable consumers call handlers
)

// JetStream names (contract §6).
const (
	StreamName     = "OWLETLY"
	StreamSubjects = SubjectPrefix + ">"
)

// DefaultMaxAttempts before a consumer dead-letters an event.
const DefaultMaxAttempts = 8

// RelayOptions tune a Relay. Zero values use defaults.
type RelayOptions struct {
	NATS         *nats.Conn    // nil = in-process delivery
	Batch        int           // rows per relay batch (default 100)
	Poll         time.Duration // idle poll interval (default 1s)
	Lease        time.Duration // claim lease while a batch is processed (default 60s)
	BackoffBase  time.Duration // retry backoff base (default 2s)
	BackoffMax   time.Duration // retry backoff cap (default 10m)
	RingSize     int           // recent events kept for ops (default 500)
	StreamMaxAge time.Duration // JetStream retention (default 7 days)
}

// Relay ships outbox rows to NATS JetStream (or dispatches them in-process),
// runs subscriptions with inbox idempotency, retries and dead-lettering, and
// keeps a ring buffer of recent events for ops.
type Relay struct {
	db      *db.DB
	clk     clock.Clock
	log     *slog.Logger
	metrics *telemetry.Metrics
	opts    RelayOptions
	nc      *nats.Conn
	js      jetstream.JetStream

	mu        sync.RWMutex
	consumers []*consumer
	ring      *ring
	paused    PauseCheck
}

type consumer struct {
	name   string // "<module>__<subscription>"
	module string
	sub    Subscription
}

// ConsumerInfo describes a registered consumer (ops).
type ConsumerInfo struct {
	Name        string   `json:"name"`
	Module      string   `json:"module"`
	Types       []string `json:"types"`
	MaxAttempts int      `json:"max_attempts"`
}

// NewRelay builds a relay. metrics may be nil.
func NewRelay(database *db.DB, clk clock.Clock, log *slog.Logger, metrics *telemetry.Metrics, opts RelayOptions) *Relay {
	if clk == nil {
		clk = clock.Real{}
	}
	if log == nil {
		log = slog.Default()
	}
	if opts.Batch <= 0 {
		opts.Batch = 100
	}
	if opts.Poll <= 0 {
		opts.Poll = time.Second
	}
	if opts.Lease <= 0 {
		opts.Lease = 60 * time.Second
	}
	if opts.BackoffBase <= 0 {
		opts.BackoffBase = 2 * time.Second
	}
	if opts.BackoffMax <= 0 {
		opts.BackoffMax = 10 * time.Minute
	}
	if opts.RingSize <= 0 {
		opts.RingSize = 500
	}
	if opts.StreamMaxAge <= 0 {
		opts.StreamMaxAge = 7 * 24 * time.Hour
	}
	r := &Relay{db: database, clk: clk, log: log, metrics: metrics, opts: opts, nc: opts.NATS, ring: newRing(opts.RingSize)}
	if opts.NATS != nil {
		js, err := jetstream.New(opts.NATS)
		if err != nil {
			// jetstream.New only fails on nil conn; keep in-process as a safe fallback.
			log.Error("events: jetstream init failed; using in-process delivery", "err", err)
		} else {
			r.js = js
		}
	}
	return r
}

// PauseCheck reports whether module's work for tenantID is paused (a kill switch is engaged globally or for that
// tenant). The platform wires tenancy.Store.IsKilled (app.BuildDeps).
type PauseCheck func(ctx context.Context, tenantID uuid.UUID, module string) (bool, error)

// PausedRetryDelay is how soon a delivery paused by a kill switch is tried again (attempts are not dead-lettered
// for it), so a released module catches up within this delay instead of an exponential backoff of minutes.
const PausedRetryDelay = 15 * time.Second

// SetPauseCheck makes the relay hold deliveries to the consumers of a killed module (kill switch runbook §2:
// "event consumers of the module: paused; events drain on release"). Without it, only handlers that themselves
// called a killed module's port were paused — a tenant kill switch on, say, shield did not stop shield's own
// consumers from assessing and approving that tenant's orders (found by the E2E suite).
func (r *Relay) SetPauseCheck(fn PauseCheck) {
	r.mu.Lock()
	r.paused = fn
	r.mu.Unlock()
}

// Mode returns ModeNATS or ModeInProcess.
func (r *Relay) Mode() string {
	if r.js != nil {
		return ModeNATS
	}
	return ModeInProcess
}

var subNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// Subscribe registers a module's subscriptions. Consumer names are
// "<module>__<name>" and must be unique.
func (r *Relay) Subscribe(module string, subs ...Subscription) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range subs {
		if !subNameRe.MatchString(s.Name) {
			return fmt.Errorf("events: subscription name %q must match %s", s.Name, subNameRe)
		}
		if s.Handler == nil || len(s.Types) == 0 {
			return fmt.Errorf("events: subscription %s__%s needs Types and a Handler", module, s.Name)
		}
		for _, t := range s.Types {
			if !validPattern(t) {
				return fmt.Errorf("events: subscription %s__%s: invalid type pattern %q", module, s.Name, t)
			}
		}
		name := module + "__" + s.Name
		for _, c := range r.consumers {
			if c.name == name {
				return fmt.Errorf("events: consumer %s registered twice", name)
			}
		}
		if s.MaxAttempts <= 0 {
			s.MaxAttempts = DefaultMaxAttempts
		}
		r.consumers = append(r.consumers, &consumer{name: name, module: module, sub: s})
	}
	return nil
}

func validPattern(p string) bool {
	if p == ">" {
		return true
	}
	for i, tok := range strings.Split(p, ".") {
		if tok == "" {
			return false
		}
		if tok == ">" && i != len(strings.Split(p, "."))-1 {
			return false
		}
	}
	return true
}

// Consumers lists registered consumers sorted by name.
func (r *Relay) Consumers() []ConsumerInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]ConsumerInfo, 0, len(r.consumers))
	for _, c := range r.consumers {
		out = append(out, ConsumerInfo{Name: c.name, Module: c.module, Types: c.sub.Types, MaxAttempts: c.sub.MaxAttempts})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (r *Relay) matching(t string) []*consumer {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []*consumer
	for _, c := range r.consumers {
		if c.sub.Matches(t) {
			out = append(out, c)
		}
	}
	return out
}

func (r *Relay) backoff(attempt int) time.Duration {
	d := r.opts.BackoffBase
	for i := 1; i < attempt && d < r.opts.BackoffMax; i++ {
		d *= 2
	}
	if d > r.opts.BackoffMax {
		d = r.opts.BackoffMax
	}
	return d
}

// --- outbox claiming -----------------------------------------------------------

type outboxRow struct {
	Event
	Attempts int
}

const outboxCols = `id, coalesce(tenant_id, '00000000-0000-0000-0000-000000000000'::uuid), type, source, subject, version,
	correlation_id, causation_id, data, occurred_at, attempts`

// claim leases up to n due rows (pushes next_attempt_at forward by the lease
// so other relays skip them while this one works without holding locks).
func (r *Relay) claim(ctx context.Context, n int) ([]outboxRow, error) {
	now := r.clk.Now()
	var out []outboxRow
	err := r.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `UPDATE platform.outbox SET next_attempt_at = $2
			WHERE id IN (SELECT id FROM platform.outbox
			             WHERE published_at IS NULL AND next_attempt_at <= $1
			             ORDER BY id LIMIT $3 FOR UPDATE SKIP LOCKED)
			RETURNING `+outboxCols, now, now.Add(r.opts.Lease), n)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var row outboxRow
			var data []byte
			if err := rows.Scan(&row.ID, &row.TenantID, &row.Type, &row.Source, &row.Subject, &row.Version,
				&row.CorrelationID, &row.CausationID, &data, &row.OccurredAt, &row.Attempts); err != nil {
				return err
			}
			row.Data = data
			out = append(out, row)
		}
		return rows.Err()
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ID.String() < out[j].ID.String() })
	return out, err
}

func (r *Relay) markPublished(ctx context.Context, id uuid.UUID, attempts int) error {
	now := r.clk.Now()
	return r.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.outbox SET published_at=$2, attempts=$3, last_error=NULL WHERE id=$1`, id, now, attempts)
		return err
	})
}

func (r *Relay) markRetry(ctx context.Context, id uuid.UUID, attempts int, delay time.Duration, cause string) error {
	now := r.clk.Now()
	if len(cause) > 4000 {
		cause = cause[:4000]
	}
	return r.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.outbox SET attempts=$2, next_attempt_at=$3, last_error=$4 WHERE id=$1`,
			id, attempts, now.Add(delay), cause)
		return err
	})
}

// RelayOnce processes one batch of due outbox rows and returns how many rows
// were handled (published, or retried/dead-lettered in-process).
func (r *Relay) RelayOnce(ctx context.Context) (int, error) {
	rows, err := r.claim(ctx, r.opts.Batch)
	if err != nil {
		return 0, fmt.Errorf("events: claim outbox: %w", err)
	}
	for _, row := range rows {
		if r.js != nil {
			r.publishNATS(ctx, row)
		} else {
			r.dispatchInProcess(ctx, row)
		}
	}
	return len(rows), nil
}

// Drain relays until no row is due (in-process: every due event is fully
// delivered or scheduled for retry). Used by testkit.DrainOutbox and the CLI.
func (r *Relay) Drain(ctx context.Context) (int, error) {
	total := 0
	for i := 0; i < 10000; i++ {
		n, err := r.RelayOnce(ctx)
		total += n
		if err != nil || n == 0 {
			return total, err
		}
	}
	return total, errors.New("events: Drain did not quiesce (event loop?)")
}

func (r *Relay) publishNATS(ctx context.Context, row outboxRow) {
	attempts := row.Attempts + 1
	body, err := json.Marshal(row.Event)
	if err == nil {
		pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, err = r.js.Publish(pctx, row.NATSSubject(), body, jetstream.WithMsgID(row.ID.String()))
		cancel()
	}
	if err != nil {
		r.log.Warn("events: publish failed", "event", row.ID, "type", row.Type, "attempt", attempts, "err", err)
		if merr := r.markRetry(context.WithoutCancel(ctx), row.ID, attempts, r.backoff(attempts), err.Error()); merr != nil {
			r.log.Error("events: mark retry", "event", row.ID, "err", merr)
		}
		return
	}
	if err := r.markPublished(context.WithoutCancel(ctx), row.ID, attempts); err != nil {
		r.log.Error("events: mark published", "event", row.ID, "err", err)
		return
	}
	r.published(row.Event, nil)
}

func (r *Relay) dispatchInProcess(ctx context.Context, row outboxRow) {
	attempts := row.Attempts + 1
	pending, onlyPaused := false, true
	var lastErr string
	outcomes := map[string]string{}
	for _, c := range r.matching(row.Type) {
		status, err := r.deliver(ctx, c, row.Event, attempts)
		outcomes[c.name] = status
		if status == deliveryRetry {
			pending = true
			onlyPaused = onlyPaused && isPaused(err)
			lastErr = c.name + ": " + err.Error()
		}
	}
	bg := context.WithoutCancel(ctx)
	if pending {
		delay := r.backoff(attempts)
		if onlyPaused && delay > PausedRetryDelay {
			delay = PausedRetryDelay
		}
		if err := r.markRetry(bg, row.ID, attempts, delay, lastErr); err != nil {
			r.log.Error("events: mark retry", "event", row.ID, "err", err)
		}
		return
	}
	if err := r.markPublished(bg, row.ID, attempts); err != nil {
		r.log.Error("events: mark published", "event", row.ID, "err", err)
		return
	}
	r.published(row.Event, outcomes)
}

func (r *Relay) published(e Event, outcomes map[string]string) {
	r.ring.add(RecentEvent{Event: e, PublishedAt: r.clk.Now(), Mode: r.Mode(), Deliveries: outcomes})
	if r.metrics != nil {
		r.metrics.EventsPublished.WithLabelValues(e.Type).Inc()
	}
}

// delivery outcomes.
const (
	deliveryProcessed = "processed"
	deliverySkipped   = "duplicate"
	deliveryRetry     = "retry"
	deliveryDead      = "dead"
)

// deliver runs one consumer for one event with inbox idempotency.
// attempt is 1-based; at attempt >= MaxAttempts a failure dead-letters.
func (r *Relay) deliver(ctx context.Context, c *consumer, e Event, attempt int) (string, error) {
	done, err := r.inboxSeen(ctx, c.name, e.ID)
	if err != nil {
		return deliveryRetry, err
	}
	if done {
		return deliverySkipped, nil
	}
	r.mu.RLock()
	paused := r.paused
	r.mu.RUnlock()
	if paused != nil {
		killed, err := paused(ctx, e.TenantID, c.module)
		if err != nil {
			return deliveryRetry, err
		}
		if killed {
			if r.metrics != nil {
				r.metrics.EventsFailed.WithLabelValues(c.name).Inc()
			}
			return deliveryRetry, apperr.Unavailable("module_killed", "module "+c.module+" is paused by a kill switch")
		}
	}
	herr := r.call(ctx, c, e)
	bg := context.WithoutCancel(ctx)
	if herr == nil {
		if err := r.inboxRecord(bg, c.name, e, "processed", attempt, ""); err != nil {
			r.log.Error("events: inbox record", "consumer", c.name, "event", e.ID, "err", err)
		}
		if r.metrics != nil {
			r.metrics.EventsConsumed.WithLabelValues(c.name).Inc()
		}
		return deliveryProcessed, nil
	}
	if r.metrics != nil {
		r.metrics.EventsFailed.WithLabelValues(c.name).Inc()
	}
	// A handler that hit a killed module's port (503 module_killed, D-064) is
	// paused, not failing: retry with backoff until the switch is released and
	// never dead-letter for it.
	if (attempt >= c.sub.MaxAttempts && !isPaused(herr)) || isPermanent(herr) {
		r.log.Error("events: dead-lettered", "consumer", c.name, "event", e.ID, "type", e.Type, "attempt", attempt, "err", herr)
		if err := r.inboxRecord(bg, c.name, e, "dead", attempt, herr.Error()); err != nil {
			r.log.Error("events: inbox dead record", "consumer", c.name, "event", e.ID, "err", err)
		}
		return deliveryDead, herr
	}
	r.log.Warn("events: handler failed; will retry", "consumer", c.name, "event", e.ID, "type", e.Type, "attempt", attempt, "err", herr)
	return deliveryRetry, herr
}

func (r *Relay) call(ctx context.Context, c *consumer, e Event) (err error) {
	hctx := WithCorrelation(ctx, e.CorrelationID, e.ID.String())
	hctx = audit.WithActor(hctx, audit.System("consumer:"+c.name))
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v\n%s", p, debug.Stack())
		}
	}()
	return c.sub.Handler(hctx, e)
}

type permanentErr struct{ err error }

func (p permanentErr) Error() string { return p.err.Error() }
func (p permanentErr) Unwrap() error { return p.err }

// Permanent marks a handler error as non-retryable: the event is
// dead-lettered for that consumer immediately.
func Permanent(err error) error { return permanentErr{err} }

// isPaused reports a module_killed error (a kill switch is engaged).
func isPaused(err error) bool { return apperr.HasCode(err, "module_killed") }

func isPermanent(err error) bool {
	var p permanentErr
	return errors.As(err, &p)
}

func (r *Relay) inboxSeen(ctx context.Context, consumer string, id uuid.UUID) (bool, error) {
	var n int
	err := r.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.inbox WHERE consumer=$1 AND event_id=$2`, consumer, id).Scan(&n)
	})
	return n > 0, err
}

func (r *Relay) inboxRecord(ctx context.Context, consumer string, e Event, status string, attempts int, lastErr string) error {
	var tenant *uuid.UUID
	if e.TenantID != uuid.Nil {
		tenant = &e.TenantID
	}
	var le *string
	if lastErr != "" {
		if len(lastErr) > 4000 {
			lastErr = lastErr[:4000]
		}
		le = &lastErr
	}
	return r.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO platform.inbox (consumer, event_id, tenant_id, event_type, status, attempts, last_error, processed_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
			ON CONFLICT (consumer, event_id) DO UPDATE SET status=EXCLUDED.status, attempts=EXCLUDED.attempts,
			  last_error=EXCLUDED.last_error, processed_at=EXCLUDED.processed_at`,
			consumer, e.ID, tenant, e.Type, status, attempts, le, r.clk.Now())
		return err
	})
}

// --- running -------------------------------------------------------------------

// Run relays continuously until ctx is cancelled. In NATS mode it also
// ensures the OWLETLY stream and starts one durable consumer per subscription.
// Wake-ups: polling plus LISTEN owletly_outbox (best effort).
func (r *Relay) Run(ctx context.Context) error {
	if r.js != nil {
		if err := r.EnsureStream(ctx); err != nil {
			return err
		}
		stop, err := r.startConsumers(ctx)
		if err != nil {
			return err
		}
		defer stop()
	}
	wake := make(chan struct{}, 1)
	go r.listen(ctx, wake)
	sample := time.NewTicker(15 * time.Second)
	defer sample.Stop()
	r.samplePending(ctx)
	for ctx.Err() == nil {
		n, err := r.RelayOnce(ctx)
		if err != nil && ctx.Err() == nil {
			r.log.Error("events: relay", "err", err)
		}
		if n >= r.opts.Batch {
			continue
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case <-time.After(r.opts.Poll):
		case <-sample.C:
			r.samplePending(ctx)
		}
	}
	return nil
}

func (r *Relay) samplePending(ctx context.Context) {
	if r.metrics == nil {
		return
	}
	st, err := r.Status(ctx)
	if err == nil {
		r.metrics.OutboxPending.Set(float64(st.Pending))
	}
}

// listen wakes the relay on pg_notify('owletly_outbox') (sent by PublishTx).
func (r *Relay) listen(ctx context.Context, wake chan<- struct{}) {
	for ctx.Err() == nil {
		conn, err := r.db.Pool().Acquire(ctx)
		if err != nil {
			sleepCtx(ctx, 5*time.Second)
			continue
		}
		if _, err := conn.Exec(ctx, "LISTEN owletly_outbox"); err != nil {
			conn.Release()
			sleepCtx(ctx, 5*time.Second)
			continue
		}
		for ctx.Err() == nil {
			if _, err := conn.Conn().WaitForNotification(ctx); err != nil {
				break
			}
			select {
			case wake <- struct{}{}:
			default:
			}
		}
		// The connection may be mid-LISTEN; destroy rather than return it to the pool.
		_ = conn.Conn().Close(context.Background())
		conn.Release()
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// EnsureStream creates or updates the OWLETLY JetStream stream.
func (r *Relay) EnsureStream(ctx context.Context) error {
	if r.js == nil {
		return nil
	}
	_, err := r.js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name:       StreamName,
		Subjects:   []string{StreamSubjects},
		Storage:    jetstream.FileStorage,
		Retention:  jetstream.LimitsPolicy,
		MaxAge:     r.opts.StreamMaxAge,
		Duplicates: 2 * time.Minute,
	})
	if err != nil {
		return fmt.Errorf("events: ensure stream %s: %w", StreamName, err)
	}
	return nil
}

func (r *Relay) startConsumers(ctx context.Context) (func(), error) {
	r.mu.RLock()
	cs := append([]*consumer(nil), r.consumers...)
	r.mu.RUnlock()
	var ccs []jetstream.ConsumeContext
	stop := func() {
		for _, cc := range ccs {
			cc.Stop()
		}
	}
	for _, c := range cs {
		subjects := make([]string, len(c.sub.Types))
		for i, t := range c.sub.Types {
			subjects[i] = SubjectPrefix + t
		}
		cons, err := r.js.CreateOrUpdateConsumer(ctx, StreamName, jetstream.ConsumerConfig{
			Durable:        c.name,
			FilterSubjects: subjects,
			AckPolicy:      jetstream.AckExplicitPolicy,
			AckWait:        60 * time.Second,
			MaxDeliver:     -1, // dead-lettering is decided by the handler wrapper
			DeliverPolicy:  jetstream.DeliverNewPolicy,
			MaxAckPending:  256,
		})
		if err != nil {
			stop()
			return nil, fmt.Errorf("events: consumer %s: %w", c.name, err)
		}
		c := c
		cc, err := cons.Consume(func(msg jetstream.Msg) { r.handleNATS(ctx, c, msg) })
		if err != nil {
			stop()
			return nil, fmt.Errorf("events: consume %s: %w", c.name, err)
		}
		ccs = append(ccs, cc)
	}
	return stop, nil
}

func (r *Relay) handleNATS(ctx context.Context, c *consumer, msg jetstream.Msg) {
	var e Event
	if err := json.Unmarshal(msg.Data(), &e); err != nil {
		r.log.Error("events: undecodable message; terminating", "consumer", c.name, "err", err)
		_ = msg.Term()
		return
	}
	attempt := 1
	if md, err := msg.Metadata(); err == nil {
		attempt = int(md.NumDelivered)
	}
	status, err := r.deliver(ctx, c, e, attempt)
	switch status {
	case deliveryRetry:
		delay := r.backoff(attempt)
		if isPaused(err) && delay > PausedRetryDelay {
			delay = PausedRetryDelay
		}
		_ = msg.NakWithDelay(delay)
	case deliveryDead:
		_ = msg.Term()
	default:
		_ = msg.Ack()
	}
}

// --- ops ------------------------------------------------------------------------

// RecentEvent is a relayed event kept in the ring buffer.
type RecentEvent struct {
	Event
	PublishedAt time.Time         `json:"published_at"`
	Mode        string            `json:"mode"`
	Deliveries  map[string]string `json:"deliveries,omitempty"` // in-process: consumer -> processed|duplicate|dead
}

// Recent returns up to limit relayed events, newest first, optionally
// filtered by type prefix (e.g. "sales.") and tenant.
func (r *Relay) Recent(limit int, typePrefix string, tenantID uuid.UUID) []RecentEvent {
	return r.ring.list(limit, func(e RecentEvent) bool {
		return strings.HasPrefix(e.Type, typePrefix) && (tenantID == uuid.Nil || e.TenantID == tenantID)
	})
}

// OutboxStatus summarises the outbox for ops.
type OutboxStatus struct {
	Mode              string         `json:"mode"`
	Pending           int64          `json:"pending"`
	Retrying          int64          `json:"retrying"` // pending rows that failed at least once
	OldestPendingSec  float64        `json:"oldest_pending_seconds"`
	PublishedLastHour int64          `json:"published_last_hour"`
	DeadLetters       int64          `json:"dead_letters"`
	LastErrors        []OutboxError  `json:"last_errors"`
	Consumers         []ConsumerInfo `json:"consumers"`
}

// OutboxError is a failing outbox row.
type OutboxError struct {
	ID        uuid.UUID `json:"id"`
	Type      string    `json:"type"`
	Attempts  int       `json:"attempts"`
	LastError string    `json:"last_error"`
	NextAt    time.Time `json:"next_attempt_at"`
}

// Status reports outbox lag and failures.
func (r *Relay) Status(ctx context.Context) (OutboxStatus, error) {
	st := OutboxStatus{Mode: r.Mode(), Consumers: r.Consumers(), LastErrors: []OutboxError{}}
	now := r.clk.Now()
	err := r.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var oldest *time.Time
		if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE attempts > 0), min(created_at)
			FROM platform.outbox WHERE published_at IS NULL`).Scan(&st.Pending, &st.Retrying, &oldest); err != nil {
			return err
		}
		if oldest != nil {
			st.OldestPendingSec = now.Sub(*oldest).Seconds()
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.outbox WHERE published_at >= $1`, now.Add(-time.Hour)).Scan(&st.PublishedLastHour); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.inbox WHERE status='dead'`).Scan(&st.DeadLetters); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id, type, attempts, coalesce(last_error,''), next_attempt_at FROM platform.outbox
			WHERE published_at IS NULL AND attempts > 0 ORDER BY next_attempt_at LIMIT 20`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e OutboxError
			if err := rows.Scan(&e.ID, &e.Type, &e.Attempts, &e.LastError, &e.NextAt); err != nil {
				return err
			}
			st.LastErrors = append(st.LastErrors, e)
		}
		return rows.Err()
	})
	return st, err
}

// DeadLetter is a dead-lettered delivery.
type DeadLetter struct {
	Consumer  string     `json:"consumer"`
	EventID   uuid.UUID  `json:"event_id"`
	TenantID  *uuid.UUID `json:"tenant_id"`
	EventType string     `json:"event_type"`
	Attempts  int        `json:"attempts"`
	LastError string     `json:"last_error"`
	At        time.Time  `json:"at"`
}

// DeadLetters lists dead-lettered deliveries, newest first.
func (r *Relay) DeadLetters(ctx context.Context, consumer string, limit int) ([]DeadLetter, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []DeadLetter
	err := r.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT consumer, event_id, tenant_id, event_type, attempts, coalesce(last_error,''), processed_at
			FROM platform.inbox WHERE status='dead' AND ($1 = '' OR consumer = $1) ORDER BY processed_at DESC LIMIT $2`, consumer, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d DeadLetter
			if err := rows.Scan(&d.Consumer, &d.EventID, &d.TenantID, &d.EventType, &d.Attempts, &d.LastError, &d.At); err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// Replay re-delivers dead letters. With eventID == uuid.Nil every dead letter
// of consumer (or of all consumers when consumer == "") is replayed. The dead
// inbox rows are removed and the outbox rows are reset to pending, so other
// consumers that already processed them skip them via the inbox. Returns the
// number of events re-queued.
func (r *Relay) Replay(ctx context.Context, consumer string, eventID uuid.UUID) (int64, error) {
	var n int64
	now := r.clk.Now()
	err := r.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM platform.inbox WHERE status='dead'
			AND ($1 = '' OR consumer = $1) AND ($2::uuid = '00000000-0000-0000-0000-000000000000' OR event_id = $2)
			RETURNING event_id`, consumer, eventID)
		if err != nil {
			return err
		}
		idsList, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		if len(idsList) == 0 {
			return apperr.NotFound("dead letter", nil)
		}
		tag, err := tx.Exec(ctx, `UPDATE platform.outbox SET published_at=NULL, attempts=0, next_attempt_at=$2, last_error=NULL
			WHERE id = ANY($1)`, idsList, now)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

// Prune deletes published outbox rows and processed inbox rows older than
// olderThan (dead letters are kept until replayed).
func (r *Relay) Prune(ctx context.Context, olderThan time.Duration) (int64, error) {
	cut := r.clk.Now().Add(-olderThan)
	var n int64
	err := r.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		t1, err := tx.Exec(ctx, `DELETE FROM platform.outbox WHERE published_at < $1
			AND NOT EXISTS (SELECT 1 FROM platform.inbox i WHERE i.event_id = platform.outbox.id AND i.status='dead')`, cut)
		if err != nil {
			return err
		}
		t2, err := tx.Exec(ctx, `DELETE FROM platform.inbox WHERE status='processed' AND processed_at < $1`, cut)
		n = t1.RowsAffected() + t2.RowsAffected()
		return err
	})
	return n, err
}

// --- ring buffer ------------------------------------------------------------

type ring struct {
	mu   sync.Mutex
	buf  []RecentEvent
	next int
	full bool
}

func newRing(n int) *ring { return &ring{buf: make([]RecentEvent, n)} }

func (r *ring) add(e RecentEvent) {
	r.mu.Lock()
	r.buf[r.next] = e
	r.next = (r.next + 1) % len(r.buf)
	if r.next == 0 {
		r.full = true
	}
	r.mu.Unlock()
}

func (r *ring) list(limit int, keep func(RecentEvent) bool) []RecentEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	if limit <= 0 || limit > len(r.buf) {
		limit = len(r.buf)
	}
	n := r.next
	if r.full {
		n = len(r.buf)
	}
	out := make([]RecentEvent, 0, min(limit, n))
	for i := 0; i < n && len(out) < limit; i++ {
		idx := (r.next - 1 - i + len(r.buf)) % len(r.buf)
		if keep(r.buf[idx]) {
			out = append(out, r.buf[idx])
		}
	}
	return out
}
