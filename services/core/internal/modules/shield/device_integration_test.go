package shield_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Beta D6 (ADR-0031, fraud-scoring §3.8): DEVICE_REUSE through the real SQL across workspaces. With shield.device_reuse
// off nothing changes (srs-2, no pseudonym read or kept). On, an order's device counts the distinct other phone numbers
// it placed orders with in the window — the merchant's own always, other merchants' only from ≥ min_merchants of them
// (the k-threshold) — and adds bounded points from device_reuse_min_phones on. The device is read only for an Owletly
// order taken under a notice that names it, reaches the network only where the placement does, never appears in the
// assessment's inputs, goes with a phone's erasure and is forgotten after 30 days.
func TestDeviceReuseSignal(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	owner, err := pgx.Connect(ctx, testkit.URL(h.env.DB))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	pepper := h.env.Deps.Config.PIIPepper
	A := h.env.Tenant
	B, C, D := testkit.NewTenant(t, h.env.DB), testkit.NewTenant(t, h.env.DB), testkit.NewTenant(t, h.env.DB)
	for _, tn := range []uuid.UUID{B, C, D} {
		h.setSettings(t, tn, map[string]any{"courier_history_providers": []any{"steadfast"}})
	}
	device := contracts.DeviceHMAC(pepper, "5f2b9c0e7d6a4b3c8e1f0a9b8c7d6e5f")
	other := contracts.DeviceHMAC(pepper, "00000000000000000000000000000001")

	type assessed struct {
		order         uuid.UUID
		model, device string
		score         int
		reasons       []contracts.Reason
		inputs        string
	}
	assess := func(tenant uuid.UUID, phone, dev string, notice ...string) assessed {
		t.Helper()
		o := h.newOrder(t, phone, 150000, 12000)
		h.notices.setDevice(o.ID, dev)
		if len(notice) > 0 {
			h.notices.set(o.ID, notice[0])
		}
		snap, _ := h.orders.GetOrder(ctx, tenant, o.ID)
		h.publish(t, tenant, "sales.order.pending_verification", o.ID.String(), map[string]any{"order_id": o.ID,
			"status": contracts.StatusPendingVerification, "contact_id": o.ContactID, "snapshot": snap})
		h.settle(t)
		a := assessed{order: o.ID}
		var reasons []byte
		if err := h.env.DB.InTenantReadTx(ctx, tenant, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT model_version, coalesce(device_hmac, ''), score, reasons, inputs::text FROM shield.assessments
				WHERE order_id = $1 ORDER BY created_at DESC, id DESC LIMIT 1`, o.ID).Scan(&a.model, &a.device, &a.score, &reasons, &a.inputs)
		}); err != nil {
			t.Fatalf("assessment of %s: %v", phone, err)
		}
		_ = json.Unmarshal(reasons, &a.reasons)
		return a
	}
	deviceIn := func(a assessed) map[string]any {
		t.Helper()
		var in struct {
			Device map[string]any `json:"device"`
		}
		if err := json.Unmarshal([]byte(a.inputs), &in); err != nil {
			t.Fatal(err)
		}
		return in.Device
	}
	reuse := func(a assessed) (int, string) {
		for _, r := range a.reasons {
			if r.Code == contracts.ReasonDeviceReuse {
				return r.Points, r.Detail
			}
		}
		return 0, ""
	}
	sightings := func(phone string) int {
		t.Helper()
		var n int
		q := `SELECT count(*) FROM shield.network_devices WHERE device_hmac = $1`
		args := []any{device}
		if phone != "" {
			q += ` AND phone_hmac = $2`
			args = append(args, contracts.PhoneHMAC(pepper, phone))
		}
		if err := owner.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// off (the default): srs-2, the device is neither read nor kept
	off := assess(A, "+8801711000401", device)
	if off.model != "srs-2" || off.device != "" || deviceIn(off)["enabled"] != false || sightings("") != 0 {
		t.Fatalf("flag off: %+v", off)
	}

	for _, tn := range []uuid.UUID{A, B, C, D} {
		h.setFlag(t, tn, shield.FlagDeviceReuse, true)
	}
	// on: the merchant's own orders — 0, then 1 other phone (below k = 2), then 2: DEVICE_REUSE +5
	first := assess(A, "+8801711000411", device)
	if first.model != "srs-2.1" || first.device != device || deviceIn(first)["recorded"] != true || sightings("+8801711000411") != 1 {
		t.Fatalf("first order of the device: %+v", first)
	}
	if strings.Contains(first.inputs, device) {
		t.Fatal("the device pseudonym is in the assessment's inputs")
	}
	second := assess(A, "+8801711000412", device)
	if pts, _ := reuse(second); pts != 0 || deviceIn(second)["other_phones"] != 1.0 {
		t.Fatalf("one other phone scored: %+v", second)
	}
	third := assess(A, "+8801711000413", device)
	if pts, detail := reuse(third); pts != 5 || detail != "this device placed orders with 2 other phone numbers in 7 days" ||
		deviceIn(third)["own_phones"] != 2.0 {
		t.Fatalf("two other phones: %d %q, %+v", pts, detail, third)
	}
	// the same phone again is not another phone, and another device does not count
	if again := assess(A, "+8801711000413", device); deviceIn(again)["other_phones"] != 2.0 {
		t.Fatalf("the same phone counted twice: %v", deviceIn(again))
	}
	if fresh := assess(A, "+8801711000414", other); deviceIn(fresh)["other_phones"] != 0.0 {
		t.Fatalf("another device counted: %v", deviceIn(fresh))
	}
	// an order counts with its latest assessment only: a phone number corrected on an amended re-assessment is one
	// number (the corrected one), not two
	fixed := contracts.DeviceHMAC(pepper, "00000000000000000000000000000002")
	typo := assess(A, "+8801711000415", fixed)
	if _, err := owner.Exec(ctx, `INSERT INTO shield.assessments (id, tenant_id, order_id, phone_hmac, trigger, model_version, score, decision,
		decision_basis, probability, confidence, amount_minor, placed_at, created_at, device_hmac, device_recorded_at)
		SELECT gen_random_uuid(), tenant_id, order_id, $2, 'amended', model_version, score, decision, decision_basis, probability, confidence,
		       amount_minor, placed_at, created_at + interval '1 second', device_hmac, device_recorded_at
		FROM shield.assessments WHERE order_id = $1`, typo.order, contracts.PhoneHMAC(pepper, "+8801711000416")); err != nil {
		t.Fatal(err)
	}
	if next := assess(A, "+8801711000417", fixed); deviceIn(next)["other_phones"] != 1.0 || deviceIn(next)["own_phones"] != 1.0 {
		t.Fatalf("a corrected phone counted twice: %v", deviceIn(next))
	}

	// another merchant: A's sightings come from one merchant only (k = 1 < 2): suppressed
	b := assess(B, "+8801711000421", device)
	if d := deviceIn(b); d["other_phones"] != 0.0 || d["suppressed"] != true || d["k_other_merchants"] != 0.0 {
		t.Fatalf("k-threshold: %v", d)
	}
	// a third merchant sees A's and B's (2 merchants): A's three phones and B's one → 4 others → min(15, 5·3)
	c := assess(C, "+8801711000431", device)
	if pts, _ := reuse(c); pts != 15 || deviceIn(c)["other_phones"] != 4.0 || deviceIn(c)["k_other_merchants"] != 2.0 {
		t.Fatalf("network count: %d %v", pts, deviceIn(c))
	}

	// the notice gate: a page that showed the 2026-12-07 notice (no device code named) or none records no device
	if a := assess(A, "+8801711000441", device, "2026-12-07"); a.device != "" || deviceIn(a)["recorded"] != false {
		t.Fatalf("old notice: %+v", a)
	}
	if a := assess(A, "+8801711000442", device, ""); a.device != "" {
		t.Fatalf("no notice: %+v", a)
	}
	// the network gate: a workspace that does not share keeps its own count but adds no sighting
	h.setFlag(t, D, shield.FlagNetworkSharing, false)
	before := sightings("")
	if d := assess(D, "+8801711000451", device); d.device != device || sightings("") != before {
		t.Fatalf("a non-sharing workspace wrote a network sighting: %+v", d)
	}
	// a re-assessment reads the device again (the notice too) and still counts it
	o := h.newOrder(t, "+8801711000461", 150000, 12000)
	h.notices.setDevice(o.ID, device)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	rec := h.env.Do(t, "POST", "/v1/shield/orders/"+o.ID.String()+"/reassess", h.env.Token(t), nil)
	testkit.Status(t, rec, 200)
	if n := h.queryInt(t, A, `SELECT count(*) FROM shield.assessments WHERE order_id = $1 AND device_hmac = $2 AND model_version = 'srs-2.1'`,
		o.ID, device); n != 2 {
		t.Fatalf("re-assessment: %d assessments with the device", n)
	}
	// the runtime role reads no sighting directly
	var direct int
	if err := h.env.DB.InTenantReadTx(ctx, A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM shield.network_devices`).Scan(&direct)
	}); err == nil && direct != 0 {
		t.Fatalf("runtime role read %d network sightings", direct)
	}

	// a phone's erasure takes its sightings
	var erased int64
	if err := owner.QueryRow(ctx, `SELECT shield.net_erase_phone($1)`, contracts.PhoneHMAC(pepper, "+8801711000413")).Scan(&erased); err != nil {
		t.Fatal(err)
	}
	if sightings("+8801711000413") != 0 {
		t.Fatal("the erased phone's device sightings are still there")
	}

	// 30 days later the daily retention deletes the sightings and forgets the assessments' pseudonyms
	h.env.Clock.Advance(contracts.DeviceKeyRetention + time.Hour)
	res, err := findShield(t, h).RunAction(ctx, actionCall(shield.ActPurgeNetwork, nil, map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	if out := mustJSON(t, res); !strings.Contains(out, `"device_keys":`) || sightings("") != 0 {
		t.Fatalf("retention: %s, %d sightings left", out, sightings(""))
	}
	var kept int
	if err := owner.QueryRow(ctx, `SELECT count(*) FROM shield.assessments WHERE device_hmac IS NOT NULL`).Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("%d assessments keep a device pseudonym after 30 days (%v)", kept, err)
	}
}

// Beta D6 review: every copy of the device pseudonym is kept 30 days from when the order was taken (checkout's consent,
// retention schedule R34 and the notice's "kept for 30 days"), not from when shield wrote it. A re-assessment just
// before day 30 copies the pseudonym into a new assessment row, and an order first shared with the network on day 29
// writes its sighting then; both keep the consent's time and go with the purge after day 30. After the 30 days checkout
// answers nothing, so a later re-assessment copies nothing.
func TestDeviceKeyRetentionRunsFromTheOrder(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	owner, err := pgx.Connect(ctx, testkit.URL(h.env.DB))
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	pepper := h.env.Deps.Config.PIIPepper
	A := h.env.Tenant
	h.setFlag(t, A, shield.FlagDeviceReuse, true)
	device := contracts.DeviceHMAC(pepper, "7a0b1c2d3e4f5a6b7c8d9e0f1a2b3c4d")
	t0 := h.env.Clock.Now()

	// day 0: the order is taken (the consent records the device) and assessed
	o := h.newOrder(t, "+8801711000481", 150000, 12000)
	h.notices.setDevice(o.ID, device)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	// day 29: re-assessed (a new row copies the pseudonym), and a second order whose consent is also from day 0 is first
	// assessed and shared now
	h.env.Clock.Advance(29 * 24 * time.Hour)
	testkit.Status(t, h.env.Do(t, "POST", "/v1/shield/orders/"+o.ID.String()+"/reassess", h.env.Token(t), nil), 200)
	late := h.newOrder(t, "+8801711000482", 150000, 12000)
	h.notices.setDeviceAt(late.ID, device, t0)
	h.orderEvent(t, late, contracts.StatusPendingVerification, nil)
	h.settle(t)

	copies := func() (assessments, sightings int, recorded []time.Time) {
		t.Helper()
		if err := owner.QueryRow(ctx, `SELECT count(*) FROM shield.assessments WHERE device_hmac = $1`, device).Scan(&assessments); err != nil {
			t.Fatal(err)
		}
		if err := owner.QueryRow(ctx, `SELECT count(*) FROM shield.network_devices WHERE device_hmac = $1`, device).Scan(&sightings); err != nil {
			t.Fatal(err)
		}
		rows, err := owner.Query(ctx, `SELECT device_recorded_at FROM shield.assessments WHERE device_hmac = $1
			UNION ALL SELECT recorded_at FROM shield.network_devices WHERE device_hmac = $1`, device)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var at time.Time
			if err := rows.Scan(&at); err != nil {
				t.Fatal(err)
			}
			recorded = append(recorded, at)
		}
		return assessments, sightings, recorded
	}
	na, ns, recorded := copies()
	if na != 3 || ns != 2 {
		t.Fatalf("before day 30: %d assessments and %d sightings carry the device, want 3 and 2", na, ns)
	}
	for _, at := range recorded {
		if !at.Equal(t0) {
			t.Fatalf("a copy of the device pseudonym starts its 30 days at %v, not at the order's consent %v", at, t0)
		}
	}
	// a purge before day 30 keeps them
	if _, err := findShield(t, h).RunAction(ctx, actionCall(shield.ActPurgeNetwork, nil, map[string]any{})); err != nil {
		t.Fatal(err)
	}
	if na, ns, _ := copies(); na != 3 || ns != 2 {
		t.Fatalf("a purge on day 29 forgot the device early: %d assessments, %d sightings", na, ns)
	}

	// day 30 and an hour: the purge forgets every copy, also the day-29 ones
	h.env.Clock.Advance(24*time.Hour + time.Hour)
	if _, err := findShield(t, h).RunAction(ctx, actionCall(shield.ActPurgeNetwork, nil, map[string]any{})); err != nil {
		t.Fatal(err)
	}
	if na, ns, _ := copies(); na != 0 || ns != 0 {
		t.Fatalf("after 30 days from the order %d assessments and %d sightings keep the device", na, ns)
	}
	// and a re-assessment now copies nothing back (checkout answers nothing older than 30 days)
	testkit.Status(t, h.env.Do(t, "POST", "/v1/shield/orders/"+o.ID.String()+"/reassess", h.env.Token(t), nil), 200)
	if na, ns, _ := copies(); na != 0 || ns != 0 {
		t.Fatalf("a re-assessment after 30 days copied the device: %d assessments, %d sightings", na, ns)
	}
}

// The what-if takes a device count (evidence.device_phones) and scores srs-2.1 with it, also where the flag is off.
func TestDeviceReuseWhatIf(t *testing.T) {
	h := newHarness(t)
	rec := h.env.Do(t, "POST", "/v1/shield/simulate", h.env.Token(t), map[string]any{"phone": "+8801711000471", "amount_minor": 150000,
		"evidence": map[string]any{"q": 0.8, "device_phones": 4}})
	testkit.Status(t, rec, 200)
	out := testkit.JSON[map[string]any](t, rec)["assessment"].(map[string]any)
	if out["model_version"] != "srs-2.1" || out["score"].(float64) != 33 || !strings.Contains(mustJSON(t, out["reasons"]), `"DEVICE_REUSE"`) {
		t.Fatalf("what-if: %v", out)
	}
	rec = h.env.Do(t, "POST", "/v1/shield/simulate", h.env.Token(t), map[string]any{"phone": "+8801711000471", "evidence": map[string]any{"device_phones": -1}})
	testkit.Status(t, rec, 400)
}
