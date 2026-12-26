package stock

// Regression tests from the adversarial review (2026-11-21) that need the unexported service.

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func reviewService(t *testing.T) (*Module, *testkit.Env) {
	t.Helper()
	m := New().(*Module)
	env := testkit.New(t, m)
	if err := m.svc.provisionTenant(context.Background(), env.Tenant); err != nil {
		t.Fatal(err)
	}
	return m, env
}

// BUG (review): a receipt's moving-average update locked the product row FOR UPDATE and then the quants, while
// Reserve/Commit lock the quants and then insert rows whose foreign keys take FOR KEY SHARE on the same product
// row. FOR UPDATE conflicts with FOR KEY SHARE, so a PO receipt during a live sale deadlocked (40P01) against the
// reservations of the product being received. The product lock must not block reservations at all.
func TestReviewProductCostLockDoesNotBlockReservations(t *testing.T) {
	m, env := reviewService(t)
	s, tid, ctx := m.svc, env.Tenant, context.Background()
	p, err := s.CreateProduct(ctx, tid, ProductInput{SKU: "LOCK-1", Name: "Lock test", ListPriceMinor: ptr(int64(1000))})
	if err != nil {
		t.Fatal(err)
	}
	ten := qty.Int(10)
	var wh Warehouse
	if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		cfg, err := s.settings(ctx, tid)
		if err != nil {
			return err
		}
		wh, err = s.defaultWarehouse(ctx, tx, cfg)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateOperation(ctx, tid, OperationInput{Kind: OpReceipt, Lines: []OperationLineInput{{ProductID: p.ID,
		Qty: &ten, WarehouseID: &wh.ID, UnitCostMinor: ptr(int64(500))}}}); err != nil {
		t.Fatal(err)
	}

	locked, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() { // the first half of a receipt: product row locked for the cost update, quants not yet touched
		done <- env.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			if _, err := s.st.getProductForUpdate(ctx, tx, p.ID); err != nil {
				close(locked)
				return err
			}
			close(locked)
			<-release
			// second half: the receipt now locks the product's quants (must not deadlock with the reservation)
			_, err := s.st.lockQuants(ctx, tx, []uuid.UUID{p.ID}, s.allLocationIDs(t, ctx, tid))
			return err
		})
	}()
	<-locked
	rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, rerr := s.Reserve(rctx, tid, contracts.ReserveRequest{Ref: "order:lock-1",
		Lines: []contracts.ReserveLine{{ProductID: p.ID, Qty: qty.Int(2)}}})
	var cerr error
	if rerr == nil {
		_, cerr = s.Commit(rctx, tid, "order:lock-1")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("receipt transaction: %v", err)
	}
	if rerr != nil || cerr != nil {
		t.Fatalf("reservation blocked behind the product cost lock: reserve=%v commit=%v", rerr, cerr)
	}
}

func (s *service) allLocationIDs(t *testing.T, ctx context.Context, tid uuid.UUID) []uuid.UUID {
	t.Helper()
	var out []uuid.UUID
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		ls, err := s.st.listLocations(ctx, tx, nil, "")
		for _, l := range ls {
			out = append(out, l.ID)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestReviewTruncateRunes(t *testing.T) {
	bn := "ফেরত " // 13 bytes, 5 runes
	for _, tc := range []struct {
		in   string
		n    int
		want string
	}{
		{"abc", 5, "abc"}, {"abc", 2, "ab"}, {"abc", 0, ""}, {bn + bn, 5, bn}, {bn, 2, "ফে"}, {"", 3, ""},
	} {
		got := truncateRunes(tc.in, tc.n)
		if got != tc.want {
			t.Errorf("truncateRunes(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
		}
	}
	long := strings.Repeat(bn, 100)
	for n := 0; n < 300; n++ {
		if got := truncateRunes(long, n); !utf8.ValidString(got) || utf8.RuneCountInString(got) != n {
			t.Fatalf("n=%d: %d runes, valid=%v", n, utf8.RuneCountInString(got), utf8.ValidString(got))
		}
	}
}

// BUG (review): the tenant tick enqueues its successor at now+interval BEFORE running the sweep. When the sweep failed,
// the job was retried later, computed a different slot (a different unique key) and enqueued a SECOND successor: every
// failing attempt forked the chain, so a tenant whose sweep kept failing multiplied its tick jobs each interval.
func TestReviewTickRetriesDoNotForkTheChain(t *testing.T) {
	m, env := reviewService(t)
	s, tid, ctx := m.svc, env.Tenant, context.Background()
	pending := func() int {
		var n int
		if err := env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM platform.jobs WHERE kind = $1 AND tenant_id = $2 AND status = 'pending'`,
				JobTenantTick, tid).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := pending() // provisioning started the chain
	j := jobsJob(tid)
	if err := s.jobTenantTick(ctx, j); err != nil {
		t.Fatal(err)
	}
	afterFirst := pending()
	// the same job again three minutes later, as a retry after a failed sweep would run it
	env.Clock.Advance(3 * time.Minute)
	j.Attempts = 2
	if err := s.jobTenantTick(ctx, j); err != nil {
		t.Fatal(err)
	}
	if got := pending(); got != afterFirst {
		t.Fatalf("pending tick jobs: before=%d after first run=%d after retry=%d (the retry forked the chain)", before, afterFirst, got)
	}
}

func jobsJob(tid uuid.UUID) jobs.Job {
	return jobs.Job{ID: uuid.New(), Kind: JobTenantTick, TenantID: &tid, Attempts: 1, Payload: []byte(`{}`)}
}

// BUG (review 2): seedOpeningStock returned as soon as ONE warehouse's opening receipt existed ("if err != nil || done
// { return err }"), so a seed interrupted after the Mirpur opening stock and before Chattogram's never booked the
// Chattogram stock on any later run — contradicting the seeder's "an interrupted run resumes" promise.
func TestReviewSeedResumesOpeningStockPerWarehouse(t *testing.T) {
	m, env := reviewService(t)
	s, tid, ctx := m.svc, env.Tenant, context.Background()
	whs, err := s.seedWarehouses(ctx, tid)
	if err != nil {
		t.Fatal(err)
	}
	cats, err := s.seedCategories(ctx, tid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.seedCatalog(ctx, tid, cats); err != nil {
		t.Fatal(err)
	}
	// the interrupted run: only MAIN's opening receipt was recorded
	if _, err := s.seedOpeningStock(ctx, tid, whs, "MAIN"); err != nil {
		t.Fatal(err)
	}
	if err := s.seed(ctx, tid); err != nil {
		t.Fatal(err)
	}
	ctg := whs["CTG"]
	got, err := s.Available(ctx, tid, SeedProductID(tid, "DT-UMB-001"), &ctg)
	if err != nil {
		t.Fatal(err)
	}
	if got != qty.Int(15) {
		t.Fatalf("Chattogram umbrellas after the resumed seed = %s, want 15 (opening stock skipped)", got)
	}
}
