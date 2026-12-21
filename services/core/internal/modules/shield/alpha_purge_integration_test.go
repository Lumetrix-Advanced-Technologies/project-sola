package shield_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// `owletly alpha graduate` (A-01 option 2, 2026-12-07): the shared fraud network the alpha built from made-up phones
// is emptied before real merchants' outcomes fill it — through the network's own functions; a dry run only counts.
func TestAlphaPurgeEmptiesTheNetwork(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	owner, err := pgx.Connect(ctx, testkit.URL(h.env.DB))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	for i := 0; i < 3; i++ {
		if _, err := owner.Exec(ctx, `INSERT INTO shield.network_orders (id, phone_hmac, pepper_version, contributor_hmac, order_key, placed_at)
			VALUES ($1, $2, 1, 'c', $3, now())`, ids.New(), "ph", "ok"+ids.New().String()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := owner.Exec(ctx, `INSERT INTO shield.network_outcomes (id, phone_hmac, pepper_version, contributor_hmac, order_key, outcome, occurred_at)
		VALUES ($1, 'ph', 1, 'c', 'oc1', 'refused', now())`, ids.New()); err != nil {
		t.Fatal(err)
	}
	m, _ := h.env.Deps.Platform.Registry.Get("shield")
	p, ok := m.(module.AlphaPurger)
	if !ok {
		t.Fatal("shield does not purge the alpha's network data")
	}
	dry, err := p.PurgeAlpha(ctx, true)
	if err != nil || dry["network_orders"] != 3 || dry["network_outcomes"] != 1 {
		t.Fatalf("dry run %v %v", dry, err)
	}
	var left int
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM shield.network_orders`).Scan(&left); err != nil || left != 3 {
		t.Fatalf("a dry run deleted rows: %d %v", left, err)
	}
	done, err := p.PurgeAlpha(ctx, false)
	if err != nil || done["network_orders"] != 3 || done["network_outcomes"] != 1 {
		t.Fatalf("purge %v %v", done, err)
	}
	if err := owner.QueryRow(ctx, `SELECT (SELECT count(*) FROM shield.network_orders) + (SELECT count(*) FROM shield.network_outcomes)`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("network rows left: %d %v", left, err)
	}
}
