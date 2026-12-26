package play

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// anyContact answers GetContact for any id (the internal tests do not care who the customer is).
type anyContact struct{ contracts.Contacts }

func (anyContact) GetContact(_ context.Context, _ uuid.UUID, id uuid.UUID) (contracts.Contact, error) {
	return contracts.Contact{ID: id, Name: "Test", Lifecycle: "lead"}, nil
}

type internalEnv struct {
	env *testkit.Env
	svc *service
}

func newInternalEnv(t *testing.T) internalEnv {
	t.Helper()
	env := testkit.New(t, New())
	ports.Replace[contracts.Contacts](env.Deps.Ports, anyContact{})
	m, _ := env.Deps.Platform.Registry.Get(ModuleID)
	return internalEnv{env: env, svc: m.(*Module).svc}
}

// liveWheel creates and activates a wheel with weights 30 / 25 / 20 / 25 and a link allowing n plays.
func (e internalEnv) liveWheel(t *testing.T, plays int) (Campaign, Link, string) {
	t.Helper()
	ctx := context.Background()
	tid := e.env.Tenant
	c, err := e.svc.CreateCampaign(ctx, tid, CampaignInput{Kind: KindSpinWheel, Name: "Deterministic", MaxPlaysPerContact: &plays, Prizes: []PrizeInput{
		{Label: "10% off", Type: PrizePercentOff, Value: 1000, Weight: 30},
		{Label: "৳100 off", Type: PrizeAmountOff, Value: 10000, Weight: 25},
		{Label: "Free delivery", Type: PrizeFreeDelivery, Weight: 20},
		{Label: "Try again", Type: PrizeNothing, Weight: 25},
	}}, nil)
	must.NoErr(t, err)
	if c, err = e.svc.Transition(ctx, tid, c.ID, ActionActivate); err != nil {
		t.Fatal(err)
	}
	contact := ids.New()
	issued, err := e.svc.IssueLink(ctx, tid, c.ID, IssueLinkInput{ContactID: &contact}, ViaAPI, nil)
	must.NoErr(t, err)
	return c, Link{ID: issued.ID}, issued.Token
}

// The roll alone decides the prize: cumulative weights over the candidates in display order.
func TestPlayMapsRollsToPrizesInDisplayOrder(t *testing.T) {
	e := newInternalEnv(t)
	_, _, token := e.liveWheel(t, 100)
	ctx := context.Background()
	for _, tc := range []struct {
		roll  int64
		label string
	}{
		{0, "10% off"}, {29, "10% off"}, {30, "৳100 off"}, {54, "৳100 off"}, {55, "Free delivery"}, {74, "Free delivery"}, {75, "Try again"}, {99, "Try again"},
	} {
		out, err := e.svc.play(ctx, token, clientMeta{IP: "198.51.100.7", UserAgent: "t"}, func(n int64) (int64, error) {
			if n != 100 {
				t.Fatalf("intn asked for %d, want the total weight 100", n)
			}
			return tc.roll, nil
		})
		if err != nil {
			t.Fatalf("roll %d: %v", tc.roll, err)
		}
		if out.Prize.Label != tc.label || out.Play.Audit.Roll != tc.roll || out.Play.Audit.Replay() != out.Prize.ID || !out.Play.VerifiedFair {
			t.Errorf("roll %d → %q (audit roll %d), want %q", tc.roll, out.Prize.Label, out.Play.Audit.Roll, tc.label)
		}
		if (out.Voucher != nil) != (tc.label != "Try again") {
			t.Errorf("roll %d: voucher %v", tc.roll, out.Voucher != nil)
		}
	}
}

// A failure anywhere inside the play (here the random source) leaves no trace: no play, no counters, no
// voucher, no event, and the customer can simply try again.
func TestFailedPlayLeavesNoTrace(t *testing.T) {
	e := newInternalEnv(t)
	c, _, token := e.liveWheel(t, 1)
	ctx := context.Background()
	boom := errors.New("entropy source on fire")
	if _, err := e.svc.play(ctx, token, clientMeta{IP: "198.51.100.7"}, func(int64) (int64, error) { return 0, boom }); !errors.Is(err, boom) {
		t.Fatalf("play: %v", err)
	}
	counts := func() (plays, vouchers, links int, spent int64, awarded int) {
		err := e.env.DB.InTenantReadTx(ctx, e.env.Tenant, func(tx pgx.Tx) error {
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM play.plays`).Scan(&plays); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM play.vouchers`).Scan(&vouchers); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(plays_count),0) FROM play.play_links`).Scan(&links); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT spent_minor FROM play.campaigns WHERE id=$1`, c.ID).Scan(&spent); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT COALESCE(sum(awarded_count),0) FROM play.prizes WHERE campaign_id=$1`, c.ID).Scan(&awarded)
		})
		must.NoErr(t, err)
		return
	}
	if p, v, l, s, a := counts(); p+v+l+a != 0 || s != 0 {
		t.Fatalf("a failed play left plays=%d vouchers=%d link plays=%d spent=%d awarded=%d", p, v, l, s, a)
	}
	var events int
	if err := e.env.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM platform.outbox WHERE type IN ($1,$2)`, EventGamePlayed, EventVoucherIssued).Scan(&events)
	}); err != nil || events != 0 {
		t.Fatalf("events after a failed play: %d (%v)", events, err)
	}
	// the same link works right after
	out, err := e.svc.play(ctx, token, clientMeta{IP: "198.51.100.7"}, func(int64) (int64, error) { return 0, nil })
	if err != nil || out.Prize.Label != "10% off" {
		t.Fatalf("retry: %+v %v", out.Prize, err)
	}
	if p, v, l, s, a := counts(); p != 1 || v != 1 || l != 1 || a != 1 || s != 25000 {
		t.Fatalf("after the retry plays=%d vouchers=%d link plays=%d spent=%d awarded=%d", p, v, l, s, a)
	}
}

// The simulation uses the same selection code, so the same rolls give the same prizes there.
func TestSimulationAndPlayShareTheSelectionCode(t *testing.T) {
	e := newInternalEnv(t)
	c, _, _ := e.liveWheel(t, 1)
	ctx := context.Background()
	rolls := []int64{0, 30, 55, 75, 29, 54, 74, 99}
	i := 0
	next := func(n int64) (int64, error) { r := rolls[i%len(rolls)]; i++; return r, nil }
	res, err := e.svc.simulate(ctx, e.env.Tenant, c.ID, len(rolls), false, next)
	must.NoErr(t, err)
	wins := map[string]int{}
	for _, r := range res.Rows {
		wins[r.Label] = r.Wins
	}
	if wins["10% off"] != 2 || wins["৳100 off"] != 2 || wins["Free delivery"] != 2 || wins["Try again"] != 2 {
		t.Fatalf("simulated wins: %v", wins)
	}
	if _, err := e.svc.simulate(ctx, e.env.Tenant, c.ID, 0, false, next); err == nil {
		t.Fatal("n = 0 accepted")
	}
	if _, err := e.svc.simulate(ctx, e.env.Tenant, uuid.New(), 5, false, next); err == nil {
		t.Fatal("unknown campaign accepted")
	}
}
