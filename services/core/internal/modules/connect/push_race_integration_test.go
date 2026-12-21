package connect

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// A stock change that lands while an inventory push runs must not be lost (BUG found by the E2E scenario TestConnect,
// 2026-12-04): the push read the link and the quantity, a reservation marked the link dirty again, and the push then
// cleared the dirty flag with the stale quantity — the channel showed a higher quantity than owletly had until the
// reconcile (inventory_reconcile_minutes, 30 by default), and the push the reservation scheduled found nothing to
// do when it was folded into the running job.
func TestInventoryPushKeepsAChangeThatLandedDuringIt(t *testing.T) {
	m := New().(*Module)
	env := testkit.New(t, m)
	ctx := context.Background()
	tid := env.Tenant
	s := m.svc
	now := env.Clock.Now()
	pid := uuid.New()
	c := Connection{ID: ids.New(), Platform: "shopify", Mode: "simulator", Status: StatusActive, DisplayName: "Race",
		ExternalAccountID: "shopify-bdt-race", Capabilities: []string{"inventory.write"}, ConnectedAt: now, APIVersion: "2026-10"}
	var l Link
	if err := env.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if err := insertConn(ctx, tx, tid, &c); err != nil {
			return err
		}
		var err error
		l, err = upsertLink(ctx, tx, tid, Link{ConnectionID: c.ID, ExternalListingID: "L1", ExternalVariantID: "V1", ProductID: &pid,
			Status: LinkLinked, MatchMethod: MatchPublished, PushDirty: true}, true, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	read := func() Link {
		t.Helper()
		var out Link
		if err := env.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			var err error
			out, err = getLink(ctx, tx, l.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	tx := func(fn func(pgx.Tx) error) {
		t.Helper()
		if err := env.DB.InTenantTx(ctx, tid, fn); err != nil {
			t.Fatal(err)
		}
	}

	// 1. the push reads the link (and the quantity, 5)
	seen := read()
	if !seen.PushDirty {
		t.Fatal("setup: the link is not dirty")
	}
	// 2. a reservation lands meanwhile: the link is marked dirty again (the quantity is now 4)
	env.Clock.Advance(time.Second)
	tx(func(tx pgx.Tx) error {
		_, err := markDirtyProducts(ctx, tx, []uuid.UUID{pid}, env.Clock.Now())
		return err
	})
	// 3. the push records what it sent (5): the change of step 2 must survive
	env.Clock.Advance(time.Second)
	tx(func(tx pgx.Tx) error { return linkPushed(ctx, tx, l.ID, qty.Int(5), seen.UpdatedAt, env.Clock.Now()) })
	got := read()
	if !got.PushDirty || got.LastPushedQty == nil || *got.LastPushedQty != qty.Int(5) {
		t.Fatalf("a change during the push was lost: dirty=%v last=%v", got.PushDirty, got.LastPushedQty)
	}
	// 4. a push that read the current state clears it
	env.Clock.Advance(time.Second)
	tx(func(tx pgx.Tx) error { return linkPushed(ctx, tx, l.ID, qty.Int(4), got.UpdatedAt, env.Clock.Now()) })
	if again := read(); again.PushDirty || again.LastPushedQty == nil || *again.LastPushedQty != qty.Int(4) {
		t.Fatalf("an up-to-date push did not clear the link: %+v", again)
	}

	// 5. a link still dirty after its batch gets another push queued (never left to the reconcile)
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		t.Fatal(err)
	}
	pending := func() int {
		t.Helper()
		var n int
		if err := env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM platform.jobs WHERE kind = $1 AND tenant_id = $2 AND status = 'pending'
				AND unique_key LIKE $3`, JobPushInventory, tid, "connect:push:"+c.ID.String()+":again:%").Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	s.pushAgainIfDirty(ctx, tid, c, []Link{l}, cfg)
	if n := pending(); n != 0 {
		t.Fatalf("a clean batch queued %d follow-up pushes", n)
	}
	tx(func(tx pgx.Tx) error {
		_, err := markDirtyProducts(ctx, tx, []uuid.UUID{pid}, env.Clock.Now())
		return err
	})
	s.pushAgainIfDirty(ctx, tid, c, []Link{l}, cfg)
	if n := pending(); n != 1 {
		t.Fatalf("a link left dirty queued %d follow-up pushes, want 1", n)
	}
}
