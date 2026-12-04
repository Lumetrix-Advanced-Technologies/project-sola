package pulse_test

import (
	"context"
	"math/rand"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// handlers returns the subscription handlers by type so tests can deliver events concurrently, the way a JetStream
// worker pool would.
func (h *harness) handlers() map[string]func(context.Context, events.Event) error {
	out := map[string]func(context.Context, events.Event) error{}
	for _, s := range h.pulseModule().(module.Subscriber).Subscriptions() {
		for _, typ := range s.Types {
			out[typ] = s.Handler
		}
	}
	return out
}

func (h *harness) event(typ, subject string, data any, at time.Time) events.Event {
	h.t.Helper()
	e, err := events.New(h.tid, typ, subject, data)
	if err != nil {
		h.t.Fatal(err)
	}
	e.OccurredAt = at.UTC()
	return e
}

// Many orders of one campaign-day receive their whole lifecycle concurrently and out of order, with ad spend syncing
// in the middle. The outcome must equal the sequential one: no deadlock, no lost update, spend fully allocated.
func TestConcurrentEventsKeepAllocationConsistent(t *testing.T) {
	h := newHarness(t)
	const n = 8
	d := h.day(2)
	acct := h.connect("act_test")
	h.simulator().SetSpend("act_test", []ads.SpendRow{row(d, "camp-1", "ad-1", 50000), row(d, "camp-1", "ad-2", 30000)})

	var evs []events.Event
	orders := make([]*order, n)
	for i := 0; i < n; i++ {
		o := newOrder(h.at(2, i*7), 120000, 10000, 40000)
		o.AdRef = "ad-1"
		orders[i] = o
		conf := o.CreatedAt.Add(2 * time.Minute)
		o.ConfirmedAt = &conf
		disp, del := conf.Add(3*time.Hour), conf.Add(27*time.Hour)
		evs = append(evs,
			h.event("sales.order.created", o.ID.String(), o.nextPayload("created", nil), o.CreatedAt),
			h.event("sales.order.pending_verification", o.ID.String(), o.nextPayload("pending_verification", nil), conf),
			h.event("sales.order.ready_for_dispatch", o.ID.String(), o.nextPayload("ready_for_dispatch", nil), conf.Add(time.Hour)),
			h.event("sales.order.dispatched", o.ID.String(), o.nextPayload("dispatched", map[string]any{"dispatched_at": disp}), disp),
			h.event("shield.parcel.delivered", o.ID.String(), map[string]any{"order_id": o.ID, "delivery_fee_minor": 7000, "cod_collected_minor": o.Total}, del),
			h.event("sales.order.delivered", o.ID.String(), o.nextPayload("delivered", map[string]any{"delivered_at": del, "cod_collected_minor": o.Total}), del),
			h.event("stock.move.completed", o.ID.String(), map[string]any{"operation_id": uuid.New(), "kind": "outgoing", "order_id": o.ID, "total_cost_minor": 41000}, del),
		)
	}
	rand.New(rand.NewSource(7)).Shuffle(len(evs), func(i, j int) { evs[i], evs[j] = evs[j], evs[i] })
	hs := h.handlers()
	var wg sync.WaitGroup
	errs := make(chan error, len(evs)+1)
	sem := make(chan struct{}, 12)
	for _, e := range evs {
		wg.Add(1)
		sem <- struct{}{}
		go func(e events.Event) {
			defer wg.Done()
			defer func() { <-sem }()
			if err := hs[e.Type](context.Background(), e); err != nil {
				errs <- err
			}
		}(e)
	}
	wg.Add(1)
	go func() { // an ads sync lands while the orders are being processed
		defer wg.Done()
		if r := h.syncNow(acct); r.Status != "ok" {
			errs <- context.DeadlineExceeded
		}
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("handler failed under concurrency: %v", err)
	}
	// a final sync settles whatever interleaving happened (the spend of the day is the same either way)
	h.syncNow(acct)
	var alloc int64
	for _, o := range orders {
		e := h.econ(o)
		if e.Status != "delivered" || e.COGSSource != "stock" || e.COGSMinor != 41000 || e.ForwardShippingMinor != 7000 || e.Stage != 4 {
			t.Fatalf("order %s after concurrent delivery: %+v", o.Number, e)
		}
		wantNP := int64(110000-41000-7000-1200-2000) - e.AdCostAllocatedMinor
		if e.NetProfitMinor != wantNP {
			t.Fatalf("order %s: net profit %d is inconsistent with its allocation %d (want %d)", o.Number, e.NetProfitMinor, e.AdCostAllocatedMinor, wantNP)
		}
		if e.AdCostAllocatedMinor < 10000 || e.AdCostAllocatedMinor > 10000 && 80000%n != 0 {
			t.Fatalf("order %s allocation %d", o.Number, e.AdCostAllocatedMinor)
		}
		alloc += e.AdCostAllocatedMinor
	}
	if alloc != 80000 {
		t.Fatalf("allocated %d of 80000", alloc)
	}
	h.assertProfitInvariant()
}

// Duplicate and concurrent deliveries of the very same event are harmless.
func TestConcurrentDuplicateDelivery(t *testing.T) {
	h := newHarness(t)
	o := newOrder(h.at(3, 0), 100000, 0, 30000)
	conf := o.CreatedAt.Add(time.Minute)
	o.ConfirmedAt = &conf
	ev := h.event("sales.order.pending_verification", o.ID.String(), o.nextPayload("pending_verification", nil), conf)
	hs := h.handlers()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failures []string
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := hs[ev.Type](context.Background(), ev); err != nil {
				mu.Lock()
				failures = append(failures, err.Error())
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(failures) > 0 {
		t.Fatalf("duplicate delivery failed: %s", strings.Join(failures, "; "))
	}
	if n := h.sqlInt(`SELECT count(*) FROM pulse.order_economics`); n != 1 {
		t.Fatalf("%d rows for one order", n)
	}
}
