package events_test

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// TestNATSJetStreamDelivery exercises the production path: outbox → relay →
// JetStream stream OWLETLY → durable consumer → handler (+ inbox). It runs only
// when OWLETLY_TEST_NATS_URL is set (e.g. nats://localhost:54222) and uses a
// unique consumer name that is deleted afterwards, so it is safe against a
// shared dev NATS.
func TestNATSJetStreamDelivery(t *testing.T) {
	url := os.Getenv("OWLETLY_TEST_NATS_URL")
	if url == "" {
		t.Skip("OWLETLY_TEST_NATS_URL not set")
	}
	database := testkit.NewDB(t)
	tenant := testkit.NewTenant(t, database)
	nc, err := nats.Connect(url, nats.Timeout(5*time.Second))
	must.NoErr(t, err, "nats")
	defer nc.Close()
	relay := events.NewRelay(database, clock.Real{}, testkit.Logger(), nil,
		events.RelayOptions{NATS: nc, Poll: 50 * time.Millisecond, BackoffBase: 100 * time.Millisecond})
	if relay.Mode() != events.ModeNATS {
		t.Fatal("relay not in NATS mode")
	}
	name := "natstest_" + strings.ReplaceAll(uuid.NewString()[:8], "-", "")
	typ := "testmod.natsprobe.published"
	var calls atomic.Int32
	got := make(chan events.Event, 4)
	var want uuid.UUID
	err = relay.Subscribe("testmod", events.Subscription{Name: name, Types: []string{"testmod.natsprobe.*"},
		Handler: func(_ context.Context, e events.Event) error {
			if e.ID != want {
				return nil
			}
			if calls.Add(1) == 1 {
				return context.DeadlineExceeded // first delivery fails → NAK with backoff → redelivered
			}
			got <- e
			return nil
		}})
	must.NoErr(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = relay.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
		js, _ := jetstream.New(nc)
		_ = js.DeleteConsumer(context.Background(), events.StreamName, "testmod__"+name)
	})

	bus := events.NewOutboxBus(clock.Real{})
	evt := events.MustNew(tenant, typ, "probe", map[string]string{"hello": "jetstream"})
	want = evt.ID
	time.Sleep(300 * time.Millisecond) // let Run create the durable consumer (DeliverNew)
	must.NoErr(t, database.InTenantTx(ctx, tenant, func(tx pgx.Tx) error { return bus.PublishTx(ctx, tx, evt) }))
	select {
	case e := <-got:
		if e.TenantID != tenant || e.Type != typ {
			t.Fatalf("event %+v", e)
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("event not delivered via JetStream (calls=%d)", calls.Load())
	}
	// inbox recorded and outbox marked published
	deadline := time.Now().Add(5 * time.Second)
	for {
		var processed, published bool
		_ = database.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
			_ = tx.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM platform.inbox WHERE event_id=$1 AND status='processed')`, evt.ID).Scan(&processed)
			return tx.QueryRow(context.Background(), `SELECT published_at IS NOT NULL FROM platform.outbox WHERE id=$1`, evt.ID).Scan(&published)
		})
		if processed && published {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("inbox processed=%v outbox published=%v", processed, published)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if calls.Load() != 2 {
		t.Fatalf("handler calls = %d, want 2 (one NAK + one success)", calls.Load())
	}
}
