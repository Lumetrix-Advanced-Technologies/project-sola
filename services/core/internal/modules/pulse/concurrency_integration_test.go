package pulse_test

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/ads"
	"github.com/patihash/owletly/core/internal/modules/pulse"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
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
	must.NoErr(h.t, err)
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

// --- BUG-0113: global lock order -----------------------------------------------------------------

type lockReq struct {
	order, campaign uuid.UUID // order is uuid.Nil for a group lock
	day             string
}

// lockRecorder keeps the advisory lock requests of every transaction (pulse.ObserveLocks) in request order.
type lockRecorder struct {
	mu  sync.Mutex
	txs map[pgx.Tx][]lockReq
	seq []pgx.Tx
}

func recordLocks(t *testing.T) *lockRecorder {
	t.Helper()
	r := &lockRecorder{txs: map[pgx.Tx][]lockReq{}}
	t.Cleanup(pulse.ObserveLocks(func(tx pgx.Tx, orderID, campaignID uuid.UUID, day string) {
		r.mu.Lock()
		defer r.mu.Unlock()
		if _, ok := r.txs[tx]; !ok {
			r.seq = append(r.seq, tx)
		}
		r.txs[tx] = append(r.txs[tx], lockReq{order: orderID, campaign: campaignID, day: day})
	}))
	return r
}

// check returns the transactions that broke the global lock order (pulse/store.go) and how many transactions
// took a group lock: at most one order per transaction, its lock before any group lock, group locks ascending by
// (day, campaign). Two transactions that both follow it cannot deadlock on these locks.
func (r *lockRecorder) check() (violations []string, groupTxs int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, tx := range r.seq {
		var order uuid.UUID
		var last *lockReq
		for _, q := range r.txs[tx] {
			if q.order != uuid.Nil {
				switch {
				case last != nil:
					violations = append(violations, fmt.Sprintf("tx %d: order %s locked after group %s/%s", i, q.order, last.day, last.campaign))
				case order != uuid.Nil && order != q.order:
					violations = append(violations, fmt.Sprintf("tx %d: second order %s after %s", i, q.order, order))
				}
				order = q.order
				continue
			}
			if last == nil {
				groupTxs++
			} else if q.day < last.day || q.day == last.day && q.campaign.String() < last.campaign.String() {
				violations = append(violations, fmt.Sprintf("tx %d: group %s/%s locked after %s/%s", i, q.day, q.campaign, last.day, last.campaign))
			}
			last = &q
		}
	}
	return violations, groupTxs
}

func (r *lockRecorder) assertGlobalOrder(t *testing.T, minGroupTxs int) {
	t.Helper()
	v, n := r.check()
	if len(v) > 0 {
		t.Fatalf("lock order inverted (BUG-0113):\n%s", strings.Join(v, "\n"))
	}
	if n < minGroupTxs {
		t.Fatalf("observed %d transactions with group locks, want at least %d (is the lock observer wired?)", n, minGroupTxs)
	}
}

func (h *harness) syncDays(a accountResp, days int) syncResp {
	h.t.Helper()
	return testkit.StatusJSON[syncResp](h.t, h.call("POST", fmt.Sprintf("/ad-accounts/%s/sync?days=%d", a.ID, days), nil), 200)
}

// BUG-0113: an ads sync re-resolved pending attributions inside its own transaction and then locked the window's
// groups: an order pending on a later day held (D2, camp-2) while the sync waited for (D1, camp-1), the inverse of
// a concurrent order event. Every transaction must now follow the global lock order, and the pending order is still
// resolved and charged by the sync.
func TestSpendSyncTakesGroupLocksInGlobalOrder(t *testing.T) {
	h := newHarness(t)
	d1, d2 := h.day(3), h.day(2)
	acct := h.connect("act_test")
	h.simulator().SetSpend("act_test", []ads.SpendRow{row(d1, "camp-1", "ad-1", 10000)})
	h.syncNow(acct)
	early := newOrder(h.at(3, 0), 100000, 0, 30000)
	early.AdRef = "ad-1"
	h.place(early)
	pending := newOrder(h.at(2, 0), 100000, 0, 30000)
	pending.AdRef = "ad-2" // not synced yet: the attribution waits for the ad
	h.place(pending)
	if e := h.econ(pending); e.Attribution == nil || e.Attribution.CampaignID != nil {
		t.Fatalf("pending order before the sync: %+v", e.Attribution)
	}

	locks := recordLocks(t)
	h.simulator().SetSpend("act_test", []ads.SpendRow{row(d1, "camp-1", "ad-1", 10000), row(d2, "camp-2", "ad-2", 6000)})
	if res := h.syncDays(acct, 5); res.Status != "ok" {
		t.Fatalf("sync: %+v", res)
	}
	locks.assertGlobalOrder(t, 2) // the sync's window groups + the pending order's own transaction

	if e := h.econ(pending); e.Attribution == nil || e.Attribution.CampaignName != "Campaign camp-2" || e.AdCostAllocatedMinor != 6000 {
		t.Fatalf("pending order after the sync: %+v / %+v", e.Attribution, e)
	}
	if e := h.econ(early); e.AdCostAllocatedMinor != 10000 {
		t.Fatalf("early order after the sync: %+v", e)
	}
	h.assertProfitInvariant()
}

// BUG-0113: a late touch re-attributed every order of the contact in one transaction, and the rebuild re-derived
// 100 orders per transaction, each order taking its own groups: one transaction held the groups of two orders in
// no global order. Both now run one order per transaction.
func TestLateTouchAndRebuildLockOneOrderPerTransaction(t *testing.T) {
	h := newHarness(t)
	d := h.day(2)
	acct := h.connect("act_test")
	h.simulator().SetSpend("act_test", []ads.SpendRow{row(d, "camp-1", "ad-1", 9000), row(d, "camp-2", "ad-2", 4000)})
	h.syncNow(acct)
	contact := uuid.New()
	var os []*order
	for i := 0; i < 3; i++ {
		o := newOrder(h.at(2, 30+i*10), 100000, 0, 30000)
		o.Contact = &contact
		h.place(o)
		os = append(os, o)
	}
	other := newOrder(h.at(2, 25), 100000, 0, 30000) // another campaign the same day: two groups in play
	other.AdRef = "ad-2"
	h.place(other)

	locks := recordLocks(t)
	h.conversationStarted(uuid.New(), contact, h.at(2, 0), "ad-1", "camp-1", false) // the touch arrives after the orders
	for i, o := range os {
		if e := h.econ(o); e.Attribution == nil || e.Attribution.AdRef != "ad-1" || e.AdCostAllocatedMinor != 3000 {
			t.Fatalf("order %d after the late touch: %+v / %+v", i, e.Attribution, e)
		}
	}
	_, err := h.runAction("pulse.rebuild_economics", map[string]any{"from": h.day(5), "to": h.day(0)})
	must.NoErr(t, err)
	locks.assertGlobalOrder(t, 4)
	var alloc int64
	for _, o := range append(os, other) {
		alloc += h.econ(o).AdCostAllocatedMinor
	}
	if alloc != 13000 {
		t.Fatalf("allocated %d of 13000 after the rebuild", alloc)
	}
	h.assertProfitInvariant()
}

// BUG-0113: ads syncs that resolve pending orders run concurrently with order events on the same days and
// campaigns. Nothing may fail (a deadlock aborts with SQLSTATE 40P01), every transaction follows the global lock
// order, and each group's spend is fully split over its live orders.
func TestSpendSyncAndOrderEventsDoNotDeadlock(t *testing.T) {
	h := newHarness(t)
	h.connect("act_test")
	days := []string{h.day(3), h.day(2), h.day(1)}
	var spend []ads.SpendRow
	hs := h.handlers()
	locks := recordLocks(t)
	var resolved []*order
	const rounds = 5
	for r := 0; r < rounds; r++ {
		// two new ads this round, on different days and campaigns, with orders waiting for them
		for k := 0; k < 2; k++ {
			ad, camp := fmt.Sprintf("ad-%d-%d", r, k), fmt.Sprintf("camp-%d", (r+k)%2)
			day := (r + 2*k) % len(days)
			spend = append(spend, row(days[day], camp, ad, int64(5000+1000*r+333*k)))
			for i := 0; i < 2; i++ {
				o := newOrder(h.at(3-day, 10*r+5*k+i), 100000, 0, 30000)
				o.AdRef = ad
				h.place(o)
				resolved = append(resolved, o)
			}
		}
		h.simulator().SetSpend("act_test", spend)
		// meanwhile the orders of earlier rounds move on: dispatched, delivered or cancelled
		var evs []events.Event
		for i, o := range resolved[:len(resolved)-4] {
			at := o.ConfirmedAt.Add(time.Duration(r+1) * time.Hour)
			switch (i + r) % 3 {
			case 0:
				evs = append(evs, h.event("sales.order.dispatched", o.ID.String(), o.nextPayload("dispatched", map[string]any{"dispatched_at": at}), at))
			case 1:
				evs = append(evs, h.event("sales.order.ready_for_dispatch", o.ID.String(), o.nextPayload("ready_for_dispatch", nil), at))
			default:
				if r == rounds-1 {
					evs = append(evs, h.event("sales.order.cancelled", o.ID.String(), o.nextPayload("cancelled", map[string]any{"cancelled_at": at}), at))
				}
			}
		}
		var wg sync.WaitGroup
		errs := make(chan error, len(evs)+1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := h.runAction("pulse.sync_ads_now", map[string]any{"days": 5})
			if err == nil {
				if m, _ := out.(map[string]any); m["failed"] != 0 {
					err = fmt.Errorf("sync failed: %+v", out)
				}
			}
			if err != nil {
				errs <- err
			}
		}()
		for _, e := range evs {
			wg.Add(1)
			go func(e events.Event) {
				defer wg.Done()
				if err := hs[e.Type](context.Background(), e); err != nil {
					errs <- fmt.Errorf("%s: %w", e.Type, err)
				}
			}(e)
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("round %d failed under concurrency: %v", r, err)
		}
	}
	locks.assertGlobalOrder(t, rounds)
	if n := h.sqlInt(`SELECT count(*) FROM pulse.attributions WHERE campaign_id IS NULL`); n != 0 {
		t.Fatalf("%d attributions still pending after the syncs", n)
	}
	// every group with a live order carries exactly its spend
	if n := h.sqlInt(`SELECT count(*) FROM (
		SELECT a.campaign_id, a.order_on, sum(o.ad_cost_allocated_minor) AS alloc, bool_or(o.stage >= 1 AND o.status <> 'cancelled') AS live,
		  (SELECT coalesce(sum(s.spend_base_minor), 0) FROM pulse.ad_spend_daily s WHERE s.campaign_id = a.campaign_id AND s.date = a.order_on) AS spend
		FROM pulse.attributions a JOIN pulse.order_economics o ON o.tenant_id = a.tenant_id AND o.order_id = a.order_id
		WHERE a.campaign_id IS NOT NULL GROUP BY a.campaign_id, a.order_on) g
		WHERE live AND alloc <> spend`); n != 0 {
		t.Fatalf("%d allocation groups do not carry their spend", n)
	}
	h.assertProfitInvariant()
}
