package play_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/play"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// crmDemoPhone is crm's coordination key for demo contact n (crm.md §4.1).
func crmDemoPhone(n int) string {
	ops := []string{"17", "18", "19", "15", "16", "13"}
	return fmt.Sprintf("+880%s115000%02d", ops[(n-1)%len(ops)], n)
}

func seedHarness(t *testing.T) (*harness, module.Seeder) {
	t.Helper()
	h := setup(t)
	orders := map[uuid.UUID]uuid.UUID{}
	for n := 1; n <= 40; n++ {
		c := h.contacts.add(fmt.Sprintf("Demo %02d", n), crmDemoPhone(n))
		if n <= 12 { // the first twelve have orders
			orders[c.ID] = ids.New()
		}
	}
	ports.Replace[contracts.Orders](h.env.Deps.Ports, fakeOrders{orders: orders})
	m, ok := h.env.Deps.Platform.Registry.Get("play")
	if !ok {
		t.Fatal("play not registered")
	}
	return h, m.(module.Seeder)
}

func TestSeederMakesTheDemoTenantLookAlive(t *testing.T) {
	h, seeder := seedHarness(t)
	ctx := context.Background()
	if err := seeder.Seed(ctx, h.env.Deps, h.env.Tenant); err != nil {
		t.Fatal(err)
	}
	// seeding is quiet: no event may reach closer (it would message the demo customers)
	var events int
	if err := h.env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.outbox WHERE type LIKE 'play.%' AND tenant_id=$1`, h.env.Tenant).Scan(&events)
	}); err != nil || events != 0 {
		t.Fatalf("seeding published %d play.* events (%v)", events, err)
	}
	camps := api[page[campaignView]](h, "GET", "/campaigns", nil, 200).Data
	byName := map[string]campaignView{}
	for _, c := range camps {
		byName[c.Name] = c
	}
	if len(camps) != 4 {
		t.Fatalf("%d campaigns", len(camps))
	}
	winter, scratch, monsoon, draft := byName["Winter Spin"], byName["Scratch & Save"], byName["Monsoon Spin"], byName["Pohela Boishakh Spin"]
	if winter.Kind != "spin_wheel" || winter.Status != "active" || winter.Phase != "live" || scratch.Kind != "scratch_card" || scratch.Status != "active" ||
		monsoon.Status != "ended" || draft.Status != "draft" {
		t.Fatalf("campaigns: %+v", camps)
	}
	// the spec's wheel: 10% off, ৳100 off, free delivery, try again
	got := map[string]string{}
	for _, p := range h.prizesOf(winter) {
		got[p.Label] = p.Type
	}
	want := map[string]string{"10% off": "percent_off", "৳100 off": "amount_off", "Free delivery": "free_delivery", "Try again": "nothing"}
	for l, ty := range want {
		if got[l] != ty {
			t.Errorf("winter prize %q: %q, want %q", l, got[l], ty)
		}
	}

	// plays and vouchers exist in every state, and the numbers add up
	ov := api[play.OverviewStats](h, "GET", "/stats", nil, 200)
	if ov.Vouchers.Issued < 10 || ov.Vouchers.Active == 0 || ov.Vouchers.Redeemed == 0 || ov.Vouchers.Expired == 0 || ov.Campaigns["active"] != 2 || ov.Campaigns["ended"] != 1 || ov.Campaigns["draft"] != 1 {
		t.Fatalf("overview: %+v", ov)
	}
	for _, c := range []campaignView{winter, scratch, monsoon} {
		st := h.stats(c)
		cv := api[campaignView](h, "GET", "/campaigns/"+c.ID.String(), nil, 200)
		var draws int
		for _, d := range st.Distribution {
			draws += d.Draws
		}
		if st.Plays == 0 || st.Plays != cv.PlaysCount || draws != st.Plays || st.Wins != cv.AwardsCount || st.Vouchers.Issued != st.Wins {
			t.Fatalf("%s: counters disagree: stats=%+v campaign=%+v", c.Name, st, cv)
		}
		var spent int64
		var awarded int
		for _, p := range h.prizesOf(c) {
			awarded += p.AwardedCount
			spent += int64(p.AwardedCount) * p.ExpectedCostMinor
		}
		if awarded != st.Plays || spent != cv.SpentMinor {
			t.Fatalf("%s: prize counters %d/%d vs plays %d, spent %d vs %d", c.Name, awarded, spent, st.Plays, spent, cv.SpentMinor)
		}
	}
	// every seeded play replays: the audit trail is as valid as a real play's
	for _, p := range api[page[play.Play]](h, "GET", "/plays?limit=200", nil, 200).Data {
		if !p.VerifiedFair {
			t.Fatalf("seeded play %s does not replay", p.ID)
		}
	}
	// a seeded redeemed voucher points at that contact's order
	for _, v := range api[page[play.Voucher]](h, "GET", "/vouchers?status=redeemed&limit=200", nil, 200).Data {
		if v.OrderID == nil || v.DiscountMinor == nil || *v.DiscountMinor <= 0 {
			t.Fatalf("redeemed seed voucher: %+v", v)
		}
	}
	// seeded vouchers are real: an active one validates for its contact
	for _, v := range api[page[play.Voucher]](h, "GET", "/vouchers?status=active&limit=200", nil, 200).Data {
		if v.ContactID == nil {
			t.Fatalf("seed voucher without a contact: %+v", v)
		}
		if _, err := check(h, v.Code, v.ContactID, 1_000_000); err != nil {
			t.Fatalf("seeded voucher %s does not validate: %v", v.DisplayCode, err)
		}
	}
	// a live seeded campaign can be played by a contact who got a link (the demo works end to end)
	next, err := h.contacts.FindByPhone(ctx, h.env.Tenant, crmDemoPhone(35))
	if err != nil {
		t.Fatal(err)
	}
	if r := h.mustPlay(h.link(scratch.ID, next.ID).Token); r.Prize == nil {
		t.Fatalf("play on seeded campaign: %+v", r)
	}
}

func TestSeederIsIdempotent(t *testing.T) {
	h, seeder := seedHarness(t)
	ctx := context.Background()
	snapshot := func() string {
		ov := api[play.OverviewStats](h, "GET", "/stats", nil, 200)
		pl := api[page[play.Play]](h, "GET", "/plays?limit=200", nil, 200).Data
		return fmt.Sprintf("%v %+v plays=%d", ov.Campaigns, ov.Vouchers, len(pl))
	}
	if err := seeder.Seed(ctx, h.env.Deps, h.env.Tenant); err != nil {
		t.Fatal(err)
	}
	first := snapshot()
	for i := 0; i < 2; i++ {
		if err := seeder.Seed(ctx, h.env.Deps, h.env.Tenant); err != nil {
			t.Fatalf("re-seed %d: %v", i, err)
		}
	}
	if again := snapshot(); again != first {
		t.Fatalf("re-seeding changed the data:\n%s\n%s", first, again)
	}
	// a second tenant is seeded independently with its own deterministic ids
	other := testkit.NewTenant(t, h.env.DB)
	if err := seeder.Seed(ctx, h.env.Deps, other); err != nil {
		t.Fatal(err)
	}
	if rec := h.do("GET", "/v1/play/campaigns", h.env.TokenFor(t, other, ids.New(), "owner"), nil); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
}

func TestSeederWaitsForCRM(t *testing.T) {
	env := testkit.New(t, play.New()) // no contacts port: nothing is seeded, nothing fails
	m, _ := env.Deps.Platform.Registry.Get("play")
	if err := m.(module.Seeder).Seed(context.Background(), env.Deps, env.Tenant); err != nil {
		t.Fatal(err)
	}
	rec := env.Do(t, "GET", "/v1/play/campaigns", env.Token(t, "owner"), nil)
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[page[campaignView]](t, rec); len(got.Data) != 0 {
		t.Fatalf("seeded without crm: %d campaigns", len(got.Data))
	}
}
