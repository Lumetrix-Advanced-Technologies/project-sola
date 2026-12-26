// Package events implements Owletly's domain events (contract §6): the Event
// envelope, the transactional outbox Bus, and the Relay that ships outbox
// rows to NATS JetStream (or dispatches in-process when OWLETLY_NATS_URL is
// empty) and runs subscriptions with inbox idempotency, retries and
// dead-lettering.
//
// Publishing (inside your business transaction — never outside it):
//
//	evt, err := events.New(tenantID, "sales.order.confirmed", orderID.String(), payload)
//	if err := d.Bus.PublishTx(ctx, tx, evt); err != nil { return err }
//
// Subscribing (module implements module.Subscriber):
//
//	func (m *Module) Subscriptions() []events.Subscription {
//	    return []events.Subscription{{Name: "on_order_confirmed", Types: []string{"sales.order.confirmed"}, Handler: m.onConfirmed}}
//	}
//
// Delivery is at-least-once; handlers must be idempotent. A handler that
// keeps failing is dead-lettered (platform.inbox status=dead) and can be
// replayed from ops.
package events

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// Event is the envelope for every domain event.
type Event struct {
	ID            uuid.UUID       `json:"id"`
	Type          string          `json:"type"`      // <module>.<entity>.<past_tense_verb>
	TenantID      uuid.UUID       `json:"tenant_id"` // uuid.Nil for platform-wide events
	Source        string          `json:"source"`    // emitting module id
	Subject       string          `json:"subject"`   // main entity id, e.g. the order id
	OccurredAt    time.Time       `json:"occurred_at"`
	Version       int             `json:"version"` // payload schema version
	CorrelationID string          `json:"correlation_id,omitempty"`
	CausationID   string          `json:"causation_id,omitempty"`
	Data          json.RawMessage `json:"data"`
}

// Decode unmarshals Data into dst.
func (e Event) Decode(dst any) error {
	if len(e.Data) == 0 {
		return nil
	}
	return json.Unmarshal(e.Data, dst)
}

// Subject returns the NATS subject for the event: "owletly.<type>".
func (e Event) NATSSubject() string { return SubjectPrefix + e.Type }

// SubjectPrefix prefixes every NATS subject.
const SubjectPrefix = "owletly."

var typeRe = regexp.MustCompile(`^[a-z][a-z0-9]*(\.[a-z][a-z0-9_]*){2,}$`)

// ValidType reports whether t follows <module>.<entity>.<verb>.
func ValidType(t string) bool { return typeRe.MatchString(t) }

// New builds an event with a fresh id, version 1 and Source derived from the
// type's module prefix. data is JSON-marshalled. OccurredAt is set by the Bus
// (from its clock) when zero.
func New(tenantID uuid.UUID, typ, subject string, data any) (Event, error) {
	if !ValidType(typ) {
		return Event{}, fmt.Errorf("events: invalid type %q (want <module>.<entity>.<past_tense_verb>)", typ)
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return Event{}, fmt.Errorf("events: marshal %s: %w", typ, err)
	}
	if data == nil {
		raw = json.RawMessage(`{}`)
	}
	src, _, _ := strings.Cut(typ, ".")
	return Event{ID: ids.New(), Type: typ, TenantID: tenantID, Source: src, Subject: subject, Version: 1, Data: raw}, nil
}

// MustNew is New that panics (static payload types).
func MustNew(tenantID uuid.UUID, typ, subject string, data any) Event {
	e, err := New(tenantID, typ, subject, data)
	if err != nil {
		panic(err)
	}
	return e
}

// Publish writes a new event (New) to the outbox in the caller's transaction: a module's own publish.
func Publish(ctx context.Context, bus Bus, tx pgx.Tx, tenantID uuid.UUID, typ, subject string, data any) error {
	e, err := New(tenantID, typ, subject, data)
	if err != nil {
		return err
	}
	return bus.PublishTx(ctx, tx, e)
}

// Subscription binds a handler to event types. Types may end with ".*"
// (one token) or ".>" (any suffix), NATS-style: "sales.order.*".
type Subscription struct {
	Name    string // unique within the module; consumer = "<module>__<name>"
	Types   []string
	Handler func(ctx context.Context, e Event) error
	// MaxAttempts before dead-lettering (default 8).
	MaxAttempts int
}

// Matches reports whether the subscription wants event type t.
func (s Subscription) Matches(t string) bool {
	for _, p := range s.Types {
		if MatchType(p, t) {
			return true
		}
	}
	return false
}

// MatchType matches a type against a NATS-style pattern.
func MatchType(pattern, t string) bool {
	if pattern == t || pattern == ">" {
		return true
	}
	pp := strings.Split(pattern, ".")
	tt := strings.Split(t, ".")
	for i, p := range pp {
		if p == ">" {
			return len(tt) > i
		}
		if i >= len(tt) {
			return false
		}
		if p != "*" && p != tt[i] {
			return false
		}
	}
	return len(pp) == len(tt)
}

// Bus publishes events transactionally.
type Bus interface {
	// PublishTx writes e to platform.outbox inside the caller's transaction.
	PublishTx(ctx context.Context, tx pgx.Tx, e Event) error
}

// --- correlation propagation -------------------------------------------------

type corrKey struct{}

type corr struct{ correlation, causation string }

// WithCorrelation stores the correlation id (e.g. the HTTP request id) and
// causation id (e.g. the id of the event being handled) in ctx. PublishTx
// fills empty CorrelationID/CausationID from it.
func WithCorrelation(ctx context.Context, correlationID, causationID string) context.Context {
	return context.WithValue(ctx, corrKey{}, corr{correlationID, causationID})
}

// CorrelationFrom returns the ids stored by WithCorrelation.
func CorrelationFrom(ctx context.Context) (correlationID, causationID string) {
	c, _ := ctx.Value(corrKey{}).(corr)
	return c.correlation, c.causation
}

// OutboxBus is the Bus writing to platform.outbox.
type OutboxBus struct {
	clk clock.Clock
}

// NewOutboxBus builds the outbox Bus.
func NewOutboxBus(clk clock.Clock) *OutboxBus {
	if clk == nil {
		clk = clock.Real{}
	}
	return &OutboxBus{clk: clk}
}

// PublishTx implements Bus.
func (b *OutboxBus) PublishTx(ctx context.Context, tx pgx.Tx, e Event) error {
	if !ValidType(e.Type) {
		return fmt.Errorf("events: invalid type %q (want <module>.<entity>.<past_tense_verb>)", e.Type)
	}
	if e.ID == uuid.Nil {
		e.ID = ids.New()
	}
	now := b.clk.Now()
	if e.OccurredAt.IsZero() {
		e.OccurredAt = now
	}
	if e.Version == 0 {
		e.Version = 1
	}
	if e.Source == "" {
		e.Source, _, _ = strings.Cut(e.Type, ".")
	}
	if len(e.Data) == 0 {
		e.Data = json.RawMessage(`{}`)
	}
	c, cz := CorrelationFrom(ctx)
	if e.CorrelationID == "" {
		e.CorrelationID = c
	}
	if e.CausationID == "" {
		e.CausationID = cz
	}
	var tenant *uuid.UUID
	if e.TenantID != uuid.Nil {
		tenant = &e.TenantID
	}
	_, err := tx.Exec(ctx, `INSERT INTO platform.outbox
		(id, tenant_id, type, source, subject, version, correlation_id, causation_id, data, occurred_at, created_at, next_attempt_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11)`,
		e.ID, tenant, e.Type, e.Source, e.Subject, e.Version, e.CorrelationID, e.CausationID, []byte(e.Data), e.OccurredAt, now)
	if err != nil {
		return fmt.Errorf("events: outbox insert: %w", err)
	}
	// Wake the relay at commit (best effort; it also polls).
	_, _ = tx.Exec(ctx, `SELECT pg_notify('owletly_outbox', '')`)
	return nil
}
