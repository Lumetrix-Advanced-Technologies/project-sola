package shield_test

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Beta D6 (fraud-scoring §9): the calibration snapshot labels every finished cash-on-delivery order of the window with
// its last assessment before the outcome (prepaid orders and seeded data left out), stores the day's sums, publishes
// shield.calibration.snapshot_computed, answers GET /v1/shield/calibration in its own workspace only, and the ops port
// adds the workspaces up only from contracts.CalibrationMinWorkspaces (3) workspaces with labelled orders.
func TestCalibrationSnapshot(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	A := h.env.Tenant
	owner, err := pgx.Connect(ctx, testkit.URL(h.env.DB))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)

	finish := func(o contracts.OrderSnapshot, st contracts.OrderStatus) {
		h.orders.setStatus(o.ID, st)
		at := h.env.Clock.Now()
		extra := map[string]any{"delivered_at": at}
		if st == contracts.StatusRefused {
			extra = map[string]any{"refused_at": at}
		}
		h.orderEvent(t, o, st, extra)
		h.settle(t)
	}
	type label struct {
		p       float64
		refused bool
	}
	var labels []label
	for i, st := range []contracts.OrderStatus{contracts.StatusDelivered, contracts.StatusRefused, contracts.StatusDelivered,
		contracts.StatusDelivered, contracts.StatusRefused} {
		o := h.newOrder(t, "+88017110005"+string(rune('0'+i))+"1", 150000, 12000)
		h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
		h.settle(t)
		var p float64
		if err := h.env.DB.InTenantReadTx(ctx, A, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT probability FROM shield.assessments WHERE order_id = $1`, o.ID).Scan(&p)
		}); err != nil {
			t.Fatal(err)
		}
		h.env.Clock.Advance(time.Hour) // the outcome comes after the assessment
		finish(o, st)
		labels = append(labels, label{p, st == contracts.StatusRefused})
	}
	// left out: an order without an assessment, a seeded outcome and one older than the window
	for _, row := range []struct {
		source string
		age    time.Duration
	}{{"event", 0}, {"seed", 0}, {"event", 100 * 24 * time.Hour}} {
		if _, err := owner.Exec(ctx, `INSERT INTO shield.local_outcomes (id, tenant_id, order_id, phone_hmac, outcome, occurred_at, source, created_at)
			VALUES ($1,$2,$3,'x','refused',$4,$5,$4)`, ids.New(), A, ids.New(), h.env.Clock.Now().Add(-row.age), row.source); err != nil {
			t.Fatal(err)
		}
	}
	// and a prepaid order
	pre := h.newOrder(t, "+8801711000591", 150000, 12000)
	h.orders.setPaid(pre.ID, 150000)
	h.orderEvent(t, pre, contracts.StatusPendingVerification, nil)
	h.settle(t)
	finish(pre, contracts.StatusDelivered)

	brier, refused := 0.0, 0
	for _, l := range labels {
		y := 0.0
		if l.refused {
			y, refused = 1, refused+1
		}
		brier += (l.p - y) * (l.p - y)
	}
	brier /= float64(len(labels))

	res, err := findShield(t, h).RunAction(ctx, actionCall(shield.ActCalibrate, nil, map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	if r := res.(shield.CalibrationResult); r.Computed < 1 || len(r.Failed) != 0 {
		t.Fatalf("calibration pass: %+v", r)
	}
	view := func(tenant uuid.UUID) contracts.CalibrationView {
		t.Helper()
		rec := h.env.Do(t, "GET", "/v1/shield/calibration", h.env.TokenFor(t, tenant, uuid.New(), "owner"), nil)
		testkit.Status(t, rec, 200)
		return testkit.JSON[contracts.CalibrationView](t, rec)
	}
	v := view(A)
	l := v.Latest
	if l == nil || l.Labelled != len(labels) || l.Refused != refused || l.Brier == nil || math.Abs(*l.Brier-brier) > 1e-9 ||
		l.Ready || l.MinLabels != 400 || l.BrierSkill == nil || l.AUC == nil || l.ECE == nil || len(l.Bins) != 10 {
		t.Fatalf("latest = %+v (want %d labelled, %d refused, brier %v)", l, len(labels), refused, brier)
	}
	if len(l.Models) != 1 || l.Models[0].Key != "srs-2" || len(v.History) != 1 {
		t.Fatalf("models %+v history %+v", l.Models, v.History)
	}
	if got := h.outbox(t, A, shield.EvCalibrationComputed); len(got) != 1 || got[0]["labelled"] != float64(len(labels)) || got[0]["ready"] != false {
		t.Fatalf("events = %v", got)
	}

	// the same day computed again replaces its row; ready from calibration_min_labels on
	h.setSettings(t, A, map[string]any{"calibration_min_labels": 5})
	if _, err := findShield(t, h).RunAction(ctx, actionCall(shield.ActCalibrate, &A, map[string]any{"tenant_id": A})); err != nil {
		t.Fatal(err)
	}
	if v := view(A); !v.Latest.Ready || len(v.History) != 1 || len(h.outbox(t, A, shield.EvCalibrationComputed)) != 2 {
		t.Fatalf("recomputed: %+v %+v", v.Latest, v.History)
	}

	network := func() contracts.NetworkCalibration {
		t.Helper()
		net, err := ports.MustGet[contracts.RiskCalibration](h.env.Deps.Ports).NetworkCalibration(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return net
	}
	// one workspace: the unaudited network view would be A's own figures, so it shows only that a snapshot exists
	if net := network(); !net.Suppressed || net.Combined != nil || net.Contributing != 1 || net.MinWorkspaces != 3 ||
		net.Spread != (contracts.CalibrationSpread{Workspaces: 1}) {
		t.Fatalf("one workspace: %+v", net)
	}

	// another workspace sees only its own snapshot; the ops port adds the workspaces up from three of them on
	labelOne := func(tenant uuid.UUID, phone string) {
		t.Helper()
		h.setSettings(t, tenant, map[string]any{"courier_history_providers": []any{"steadfast"}})
		ob := uuid.New()
		h.publish(t, tenant, "sales.order.refused", ob.String(), map[string]any{"order_id": ob, "status": contracts.StatusRefused,
			"refused_at": h.env.Clock.Now(), "snapshot": contracts.OrderSnapshot{ID: ob, Customer: contracts.Customer{Phone: phone}}})
		if _, err := owner.Exec(ctx, `INSERT INTO shield.assessments (id, tenant_id, order_id, phone_hmac, trigger, model_version, score, decision,
			decision_basis, probability, confidence, amount_minor, placed_at, created_at)
			VALUES ($1,$2,$3,'x','order','srs-2.1',40,'voice_confirm','score',0.4,0.5,1000,$4,$4)`, ids.New(), tenant, ob, h.env.Clock.Now().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, err := findShield(t, h).RunAction(ctx, actionCall(shield.ActCalibrate, nil, map[string]any{})); err != nil {
			t.Fatal(err)
		}
	}
	B := testkit.NewTenant(t, h.env.DB)
	if v := view(B); v.Latest != nil || len(v.History) != 0 {
		t.Fatalf("B reads A's calibration: %+v", v)
	}
	labelOne(B, "+8801711000599")
	if v := view(B); v.Latest == nil || v.Latest.Labelled != 1 || v.Latest.Models[0].Key != "srs-2.1" {
		t.Fatalf("B's calibration: %+v", v.Latest)
	}
	// two workspaces: an audited read of A plus the network view would give B's exact figures, so still suppressed
	if net := network(); !net.Suppressed || net.Combined != nil || net.Contributing != 2 || net.Spread != (contracts.CalibrationSpread{Workspaces: 2}) {
		t.Fatalf("two workspaces: %+v", net)
	}
	C := testkit.NewTenant(t, h.env.DB)
	labelOne(C, "+8801711000598")
	net := network()
	if net.Suppressed || net.Contributing != 3 || net.Combined == nil || net.Combined.Labelled != len(labels)+2 || net.Combined.Workspaces != 3 ||
		len(net.Combined.Models) != 2 || net.Spread.Workspaces != 3 || net.Spread.Gathering != 2 || net.Spread.Skilled+net.Spread.Unskilled != 1 ||
		net.Spread.None != 0 {
		t.Fatalf("network calibration: %+v %+v", net.Combined, net.Spread)
	}
	// the network view counts workspaces, it never names one (a workspace's own figures are the audited read)
	if raw, _ := json.Marshal(net); strings.Contains(string(raw), A.String()) || strings.Contains(string(raw), B.String()) ||
		strings.Contains(string(raw), C.String()) {
		t.Fatalf("the network view names a workspace: %s", raw)
	}
}
