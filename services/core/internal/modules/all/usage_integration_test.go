package all

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/billing"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// The warn-first limits (P2-14; billing usage.go) are counted by the modules that own the data, through
// contracts.UsageCounter on the ports they already provide. This runs the real counters on the real schemas with every
// module registered: each counts only its own key, applies its filters (disabled members, drafts, the demo seed,
// customer and human messages, other months, archived warehouses and registers) and billing's usage view rates every known limit
// (never unknown).
func TestUsageCountersOnTheRealModules(t *testing.T) {
	env := testkit.New(t, Modules()...)
	ctx := context.Background()
	tid := env.Tenant
	now := env.Clock.Now()
	from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 1, 0)
	in, lastMonth := from.Add(time.Hour), from.Add(-time.Hour)

	// locations: stock provisions the default branch and its warehouse (MAIN); a second warehouse counts, an
	// archived one does not (public beta, track B1)
	branches, err := ports.Get[contracts.Branches](env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := branches.DefaultBranch(ctx, tid); err != nil {
		t.Fatal(err)
	}

	// never t.Fatal inside the transaction: the pool would wait for the held connection forever (BUG-0871)
	var failed error
	err = env.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		exec := func(sql string, args ...any) {
			if failed != nil {
				return
			}
			if _, err := tx.Exec(ctx, sql, args...); err != nil {
				failed = fmt.Errorf("%s: %w", sql, err)
			}
		}
		for _, w := range []struct {
			code     string
			archived *time.Time
		}{{"USG-LIVE", nil}, {"USG-GONE", &now}} {
			exec(`INSERT INTO stock.warehouses (id, tenant_id, code, name, is_default, created_at, updated_at, archived_at, branch_id)
				VALUES ($1,$2,$3,$3,false,now(),now(),$4,platform.default_branch_id($2))`, ids.New(), tid, w.code, w.archived)
		}
		// POS outlets: two registers at the default branch are one outlet; an archived register's branch is none
		// (public beta, track B9)
		gone := ids.New() // pos.registers.branch_id is a soft reference to stock.branches
		for _, r := range []struct {
			code     string
			branch   any
			archived *time.Time
		}{{"USG-R1", nil, nil}, {"USG-R2", nil, nil}, {"USG-R3", gone, &now}} {
			exec(`INSERT INTO pos.registers (id, tenant_id, branch_id, warehouse_id, code, name, created_at, updated_at, archived_at)
				VALUES ($1,$2,coalesce($3::uuid, platform.default_branch_id($2)),$1,$4,$4,now(),now(),$5)`, ids.New(), tid, r.branch, r.code, r.archived)
		}
		// seats: two members, one disabled
		for _, disabled := range []bool{false, true} {
			uid := ids.New()
			exec(`INSERT INTO identity.users (id, email, created_at, updated_at) VALUES ($1, $2, now(), now())`, uid, uid.String()+"@usage.test")
			var at *time.Time
			if disabled {
				at = &now
			}
			exec(`INSERT INTO identity.memberships (id, tenant_id, user_id, roles, created_at, updated_at, disabled_at) VALUES ($1,$2,$3,'{owner}',now(),now(),$4)`,
				ids.New(), tid, uid, at)
		}
		// orders: confirmed this month (2), last month (1), a draft (1)
		for i, at := range []*time.Time{&in, &in, &lastMonth, nil} {
			status := "ready_for_dispatch"
			if at == nil {
				status = "draft"
			}
			exec(`INSERT INTO sales.orders (id, tenant_id, number, status, channel, confirmed_at, created_at, updated_at, branch_id)
				VALUES ($1,$2,$3,$4,'manual',$5,now(),now(),platform.default_branch_id($2))`, ids.New(), tid, "SO-U"+string(rune('0'+i)), status, at)
		}
		// shield checks: two this month, one last month, one of the demo seed
		for _, c := range []struct {
			at      time.Time
			trigger string
		}{{in, "order"}, {in, "reassess"}, {lastMonth, "order"}, {in, "seed"}} {
			exec(`INSERT INTO shield.assessments (id, tenant_id, order_id, trigger, model_version, score, decision, decision_basis, probability,
				confidence, amount_minor, placed_at, created_at) VALUES ($1,$2,$3,$4,'test',10,'auto_approve','score',0.1,0.5,1000,$5,$5)`,
				ids.New(), tid, ids.New(), c.trigger, c.at)
		}
		// AI conversations: two answered by the AI this month (one twice), one only by a person, one last month
		convs := []uuid.UUID{ids.New(), ids.New(), ids.New(), ids.New()}
		for _, c := range convs {
			exec(`INSERT INTO closer.conversations (id, tenant_id, channel, external_thread_id) VALUES ($1,$2,'messenger',$3)`, c, tid, "psid-"+c.String())
		}
		for _, m := range []struct {
			conv   uuid.UUID
			sender string
			at     time.Time
		}{{convs[0], "ai", in}, {convs[0], "ai", in}, {convs[0], "customer", in}, {convs[1], "ai", in}, {convs[2], "human", in}, {convs[3], "ai", lastMonth}} {
			exec(`INSERT INTO closer.messages (id, tenant_id, conversation_id, channel, direction, sender, status, created_at, updated_at)
				VALUES ($1,$2,$3,'messenger','out',$4,'sent',$5,$5)`, ids.New(), tid, m.conv, m.sender, m.at)
		}
		return failed
	})
	if err != nil {
		t.Fatal(err)
	}

	want := map[string]int64{contracts.LimitSeats: 1, contracts.LimitOrdersPerMonth: 2, contracts.LimitShieldChecks: 2, contracts.LimitAIConversations: 2,
		contracts.LimitLocations: 2, contracts.LimitPOSOutlets: 1}
	counters := map[string]any{}
	for key, get := range map[string]func() (any, error){
		contracts.LimitSeats:           func() (any, error) { return ports.Get[contracts.Workspace](env.Deps.Ports) },
		contracts.LimitOrdersPerMonth:  func() (any, error) { return ports.Get[contracts.Orders](env.Deps.Ports) },
		contracts.LimitShieldChecks:    func() (any, error) { return ports.Get[contracts.Risk](env.Deps.Ports) },
		contracts.LimitAIConversations: func() (any, error) { return ports.Get[contracts.Messenger](env.Deps.Ports) },
		contracts.LimitLocations:       func() (any, error) { return ports.Get[contracts.Branches](env.Deps.Ports) },
		contracts.LimitPOSOutlets:      func() (any, error) { return ports.Get[contracts.POSDays](env.Deps.Ports) },
	} {
		impl, err := get()
		if err != nil {
			t.Fatal(err)
		}
		counters[key] = impl
	}
	for key, impl := range counters {
		c, ok := impl.(contracts.UsageCounter)
		if !ok {
			t.Fatalf("the module providing %T does not count %s", impl, key)
		}
		for other := range want { // each counts its own key only
			n, ok, err := c.CountUsage(ctx, tid, other, from, to)
			if err != nil {
				t.Fatalf("%s counting %s: %v", key, other, err)
			}
			if ok != (other == key) || (ok && n != want[key]) {
				t.Errorf("%T counting %s: %d ok=%v, want %d for %s", impl, other, n, ok, want[key], key)
			}
		}
	}

	b, err := ports.Get[contracts.Billing](env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	u, ok := b.(interface {
		Usage(context.Context, uuid.UUID) (billing.UsageView, error)
	})
	if !ok {
		t.Fatal("billing's port must offer Usage")
	}
	v, err := u.Usage(ctx, tid)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Items) < 6 || v.Enforced {
		t.Fatalf("usage %+v", v)
	}
	for _, it := range v.Items {
		if it.State == billing.UsageUnknown {
			t.Errorf("%s is unknown with every module running: %+v", it.Key, it)
		}
	}
}
