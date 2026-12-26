package testkit

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
)

// Event builds an event (events.New) as another module would publish it, failing the test when it cannot.
func Event(t testing.TB, tenant uuid.UUID, typ, subject string, data any) events.Event {
	t.Helper()
	e, err := events.New(tenant, typ, subject, data)
	if err != nil {
		t.Fatalf("testkit: event %s: %v", typ, err)
	}
	return e
}

// Publish writes evt to the outbox in a transaction of its tenant, the way its producer would (deliver it with
// Drain).
func (e *Env) Publish(t testing.TB, evt events.Event) {
	t.Helper()
	ctx := context.Background()
	if err := e.DB.InTenantTx(ctx, evt.TenantID, func(tx pgx.Tx) error { return e.Deps.Bus.PublishTx(ctx, tx, evt) }); err != nil {
		t.Fatalf("testkit: publish %s: %v", evt.Type, err)
	}
}

// OutboxEvent is one row of platform.outbox: its type, subject and data, raw and decoded.
type OutboxEvent struct {
	Type    string
	Subject string
	Raw     string
	Data    map[string]any
}

// OutboxOf returns tenant's outbox events of type typ, oldest first (the module suites' check of what a flow
// published).
func OutboxOf(t testing.TB, database *db.DB, tenant uuid.UUID, typ string) []OutboxEvent {
	t.Helper()
	return outbox(t, database, `SELECT type, subject, data FROM platform.outbox WHERE tenant_id = $1 AND type = $2
		ORDER BY created_at, id`, tenant, typ)
}

// OutboxData is the data of OutboxOf's events.
func OutboxData(t testing.TB, database *db.DB, tenant uuid.UUID, typ string) []map[string]any {
	t.Helper()
	return DataOf(OutboxOf(t, database, tenant, typ))
}

// OutboxWhere is the outbox events a clause of the test's own selects, in its order: `WHERE type = $1 ORDER BY
// occurred_at, id`.
func OutboxWhere(t testing.TB, database *db.DB, clause string, args ...any) []OutboxEvent {
	t.Helper()
	return outbox(t, database, `SELECT type, subject, data FROM platform.outbox `+clause, args...)
}

// DataOf is the data of events, in their order.
func DataOf(events []OutboxEvent) []map[string]any {
	var out []map[string]any
	for _, e := range events {
		out = append(out, e.Data)
	}
	return out
}

// CountType is how many of events have type typ.
func CountType(events []OutboxEvent, typ string) int {
	n := 0
	for _, e := range events {
		if e.Type == typ {
			n++
		}
	}
	return n
}

// OutboxEvents returns tenant's outbox events whose type starts with prefix, oldest first.
func OutboxEvents(t testing.TB, database *db.DB, tenant uuid.UUID, prefix string) []OutboxEvent {
	t.Helper()
	return outbox(t, database, `SELECT type, subject, data FROM platform.outbox WHERE tenant_id = $1 AND type LIKE $2
		ORDER BY created_at, id`, tenant, prefix+"%")
}

func outbox(t testing.TB, database *db.DB, sql string, args ...any) []OutboxEvent {
	t.Helper()
	ctx := context.Background()
	var out []OutboxEvent
	err := database.InPlatformReadTx(ctx, func(tx pgx.Tx) (err error) {
		out, err = db.All(ctx, tx, func(row pgx.Row) (e OutboxEvent, err error) {
			var b []byte
			if err = row.Scan(&e.Type, &e.Subject, &b); err == nil {
				e.Raw = string(b)
				err = json.Unmarshal(b, &e.Data)
			}
			return e, err
		}, sql, args...)
		return err
	})
	if err != nil {
		t.Fatalf("testkit: outbox: %v", err)
	}
	return out
}
