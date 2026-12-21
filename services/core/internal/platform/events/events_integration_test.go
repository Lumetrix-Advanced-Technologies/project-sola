package events_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/testmod"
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

// D-064: a consumer that hit a killed module's port (503 module_killed) is
// paused, not failing: it keeps retrying past MaxAttempts and is never
// dead-lettered for it.
func TestConsumerPausedByKillSwitchIsNotDeadLettered(t *testing.T) {
	ctx := context.Background()
	mod := testmod.New()
	mod.SubMax = 2
	mod.FailEvents = 5
	mod.FailErr = fmt.Errorf("reserve: %w", apperr.Unavailable("module_killed", "module stock is temporarily disabled by operations"))
	env := testkit.New(t, mod)
	if _, err := mod.CreateItem(ctx, env.Tenant, testmod.CreateInput{Name: "panjabi"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		env.Drain(t)
		env.Clock.Advance(time.Hour)
	}
	dead, err := env.Deps.Platform.Relay.DeadLetters(ctx, "", 10)
	if err != nil || len(dead) != 0 {
		t.Fatalf("dead letters = %+v err %v", dead, err)
	}
	if mod.ReceivedCount() != 1 || outboxPending(t, env) != 0 {
		t.Fatalf("received=%d pending=%d", mod.ReceivedCount(), outboxPending(t, env))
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

// Regression (E2E suite): a kill switch on a module pauses that module's OWN consumers and jobs for the killed
// tenant (runbook kill-switch.md §2), not only handlers that call a killed port. Before, a tenant switch on
// shield did not stop shield__assess_order from approving that tenant's orders, nor books from invoicing them.
func TestKillSwitchPausesTheModulesConsumersAndJobs(t *testing.T) {
	ctx := context.Background()
	mod := testmod.New()
	env := testkit.New(t, mod)
	tid := env.Tenant
	other := testkit.NewTenant(t, env.DB)
	if _, err := env.Deps.Platform.Tenancy.Kill(ctx, testmod.ID, &tid, "drill", "test"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond) // tenancy cache TTL in testkit is 1 ms (real clock)
	if _, err := mod.CreateItem(ctx, tid, testmod.CreateInput{Name: "killed tenant"}); err != nil {
		t.Fatal(err)
	}
	if _, err := mod.CreateItem(ctx, other, testmod.CreateInput{Name: "other tenant"}); err != nil {
		t.Fatal(err)
	}
	env.Drain(t)
	env.RunJobs(t)
	if mod.ReceivedCount() != 1 || mod.Received[0].TenantID != other {
		t.Fatalf("while killed for one tenant: consumer handled %d events (want only the other tenant's)", mod.ReceivedCount())
	}
	if mod.JobRuns != 1 {
		t.Fatalf("while killed for one tenant: %d jobs ran, want 1 (the other tenant's)", mod.JobRuns)
	}
	for i := 0; i < 3; i++ { // stays paused however often it is retried, and is never dead-lettered
		env.Clock.Advance(2 * time.Minute)
		env.Drain(t)
		env.RunJobs(t)
	}
	if dead, err := env.Deps.Platform.Relay.DeadLetters(ctx, "", 10); err != nil || len(dead) != 0 {
		t.Fatalf("paused delivery dead-lettered: %+v %v", dead, err)
	}
	if mod.ReceivedCount() != 1 || mod.JobRuns != 1 {
		t.Fatalf("paused work ran: events %d jobs %d", mod.ReceivedCount(), mod.JobRuns)
	}

	if _, err := env.Deps.Platform.Tenancy.Revive(ctx, testmod.ID, &tid); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	env.Clock.Advance(events.PausedRetryDelay + time.Minute) // both the relay and the job retry delays
	env.Drain(t)
	env.RunJobs(t)
	if mod.ReceivedCount() != 2 || mod.JobRuns != 2 || outboxPending(t, env) != 0 {
		t.Fatalf("after release: events %d jobs %d pending %d", mod.ReceivedCount(), mod.JobRuns, outboxPending(t, env))
	}
}
