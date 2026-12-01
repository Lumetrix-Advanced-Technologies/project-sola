package events_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/sola/core/internal/platform/events"
	"github.com/patihash/sola/core/internal/platform/testkit"
	"github.com/patihash/sola/core/internal/platform/testkit/testmod"
)

func outboxPending(t *testing.T, env *testkit.Env) int {
	t.Helper()
	var n int
	_ = env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.outbox WHERE published_at IS NULL`).Scan(&n)
	})
	return n
}

func TestOutboxInProcessDeliveryAndInboxIdempotency(t *testing.T) {
	ctx := context.Background()
	mod := testmod.New()
	env := testkit.New(t, mod)
	if env.Deps.Platform.Relay.Mode() != events.ModeInProcess {
		t.Fatalf("relay mode = %s", env.Deps.Platform.Relay.Mode())
	}

	it, err := mod.CreateItem(ctx, env.Tenant, testmod.CreateInput{Name: "kurta", PriceMinor: 150000})
	if err != nil {
		t.Fatal(err)
	}
	if mod.ReceivedCount() != 0 {
		t.Fatal("event delivered before the relay ran")
	}
	if n := env.Drain(t); n != 1 {
		t.Fatalf("drained %d rows, want 1", n)
	}
	if mod.ReceivedCount() != 1 {
		t.Fatalf("received %d events, want 1", mod.ReceivedCount())
	}
	e := mod.Received[0]
	if e.Type != testmod.EventCreated || e.TenantID != env.Tenant || e.Subject != it.ID.String() || e.Source != "testmod" {
		t.Fatalf("unexpected envelope %+v", e)
	}
	var got testmod.Item
	if err := e.Decode(&got); err != nil || got.Name != "kurta" {
		t.Fatalf("payload %+v err %v", got, err)
	}
	if env.Drain(t) != 0 {
		t.Fatal("second drain processed rows")
	}

	// Re-publishing the same row (e.g. relay crash before marking published)
	// must not re-run the consumer: platform.inbox dedupes per consumer.
	err = env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE platform.outbox SET published_at=NULL, next_attempt_at=$1`, env.Clock.Now())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if env.Drain(t) != 1 || mod.ReceivedCount() != 1 {
		t.Fatalf("duplicate delivery: received %d", mod.ReceivedCount())
	}

	// ring buffer for ops
	recent := env.Deps.Platform.Relay.Recent(10, "testmod.", env.Tenant)
	if len(recent) == 0 || recent[0].Type != testmod.EventCreated {
		t.Fatalf("recent = %+v", recent)
	}
	// rollback means no event
	_ = env.DB.InTenantTx(ctx, env.Tenant, func(tx pgx.Tx) error {
		_ = env.Deps.Bus.PublishTx(ctx, tx, events.MustNew(env.Tenant, testmod.EventCreated, "x", map[string]any{}))
		return context.Canceled // force rollback
	})
	if outboxPending(t, env) != 0 {
		t.Fatal("rolled-back publish reached the outbox")
	}
}

func TestOutboxRetryBackoffAndDeadLetter(t *testing.T) {
	ctx := context.Background()
	mod := testmod.New()
	mod.SubMax = 3
	mod.FailEvents = 2
	env := testkit.New(t, mod)

	if _, err := mod.CreateItem(ctx, env.Tenant, testmod.CreateInput{Name: "saree"}); err != nil {
		t.Fatal(err)
	}
	env.Drain(t) // attempt 1 fails
	if mod.ReceivedCount() != 0 || outboxPending(t, env) != 1 {
		t.Fatal("expected failure + pending retry")
	}
	if env.Drain(t) != 0 {
		t.Fatal("retry ran before its backoff elapsed")
	}
	env.Clock.Advance(time.Second) // backoff base 1s
	env.Drain(t)                   // attempt 2 fails
	env.Clock.Advance(2 * time.Second)
	env.Drain(t) // attempt 3 succeeds
	if mod.ReceivedCount() != 1 || outboxPending(t, env) != 0 {
		t.Fatalf("after retries received=%d pending=%d", mod.ReceivedCount(), outboxPending(t, env))
	}

	// Exhausting MaxAttempts dead-letters the event for that consumer.
	mod.FailEvents = 100
	if _, err := mod.CreateItem(ctx, env.Tenant, testmod.CreateInput{Name: "lungi"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		env.Drain(t)
		env.Clock.Advance(time.Minute)
	}
	dead, err := env.Deps.Platform.Relay.DeadLetters(ctx, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(dead) != 1 || dead[0].Consumer != "testmod__on_item_created" {
		t.Fatalf("dead letters = %+v", dead)
	}
	if outboxPending(t, env) != 0 {
		t.Fatal("dead-lettered event still pending in outbox")
	}
	st, err := env.Deps.Platform.Relay.Status(ctx)
	if err != nil || st.DeadLetters != 1 {
		t.Fatalf("status %+v err %v", st, err)
	}

	// Replay after fixing the consumer.
	mod.FailEvents = 0
	if n, err := env.Deps.Platform.Relay.Replay(ctx, dead[0].Consumer, dead[0].EventID); err != nil || n != 1 {
		t.Fatalf("replay n=%d err=%v", n, err)
	}
	env.Drain(t)
	if mod.ReceivedCount() != 2 {
		t.Fatalf("after replay received %d, want 2", mod.ReceivedCount())
	}
}

func TestSubscriptionValidation(t *testing.T) {
	env := testkit.New(t)
	r := env.Deps.Platform.Relay
	if err := r.Subscribe("testmod", events.Subscription{Name: "Bad Name", Types: []string{"a.b.c"}, Handler: func(context.Context, events.Event) error { return nil }}); err == nil {
		t.Fatal("expected invalid name error")
	}
	if err := r.Subscribe("testmod", events.Subscription{Name: "ok", Types: []string{"a.b.c"}}); err == nil {
		t.Fatal("expected nil handler error")
	}
}
