package shield

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"regexp"
	"slices"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
)

// defaultSettings decodes the manifest defaults exactly as Settings.Decode would.
func defaultSettings(t testing.TB) Settings {
	t.Helper()
	b, err := json.Marshal(settingsSpec().Defaults)
	if err != nil {
		t.Fatal(err)
	}
	var s Settings
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSettingsDefaultsValidateAgainstSchema(t *testing.T) {
	sch, err := jsonschemax.Compile("shield", settingsSpec().Schema)
	if err != nil {
		t.Fatalf("schema does not compile: %v", err)
	}
	if err := sch.Validate(settingsSpec().Defaults); err != nil {
		t.Fatalf("defaults do not validate: %v", err)
	}
	cfg := defaultSettings(t)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("defaults fail cross-field validation: %v", err)
	}
	// binding SRS-2 defaults (fraud-scoring §4)
	want := map[string]float64{"prior_refusal_rate": 0.18, "prior_strength": 6, "local_weight": 1.5, "half_life_days": 180,
		"network_max_age_days": 730, "min_merchants": 2, "blacklist_points_per_report": 20, "blacklist_points_cap": 40,
		"blacklist_hard_rule_reports": 2, "blacklist_evidence_window_days": 90, "blacklist_report_ttl_days": 365,
		"velocity_window_hours": 24, "velocity_free_orders": 2, "velocity_points_per_order": 8, "velocity_points_cap": 24,
		"high_value_threshold_minor": 500000, "high_value_new_points": 10, "poor_address_threshold": 0.5, "poor_address_points": 8,
		"loyal_min_delivered": 3, "loyal_points": -10, "new_customer_evidence": 1, "low_threshold": 30, "high_threshold": 70,
		"default_delivery_charge_minor": 12000, "advance_fee_percent": 10, "advance_fee_round_to_minor": 1000, "advance_fee_cap_minor": 0,
		"advance_fee_ttl_hours": 24, "advance_fee_reminder_hours": 6, "dispatch_sla_hours": 48, "voice_max_attempts": 3,
		"voice_retry_interval_minutes": 30, "courier_history_timeout_ms": 2500, "courier_history_cache_ttl_hours": 24,
		// srs-2.1 (ADR-0031, fraud-scoring §4) and the calibration programme (§9)
		"device_reuse_window_hours": 168, "device_reuse_min_phones": 2, "device_reuse_points_per_phone": 5, "device_reuse_points_cap": 15,
		"calibration_window_days": 90, "calibration_min_labels": 400}
	d := settingsSpec().Defaults
	for k, v := range want {
		got, ok := toFloat(d[k])
		if !ok || got != v {
			t.Errorf("default %s = %v, want %v", k, d[k], v)
		}
	}
	for k, v := range map[string]string{"new_customer_policy": "auto", "advance_fee_mode": "delivery_charge",
		"advance_fee_expired_action": "manual_review", "voice_exhausted_action": "advance_fee", "voice_language": "bn",
		"default_courier": "steadfast", "wallet_provider": "bkash"} {
		if d[k] != v {
			t.Errorf("default %s = %v, want %s", k, d[k], v)
		}
	}
	if !cfg.NetworkParticipation || cfg.VoiceQuietHours.Start != "21:00" || cfg.VoiceQuietHours.End != "09:00" {
		t.Errorf("participation/quiet hours defaults wrong: %+v", cfg)
	}
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case float64:
		return x, true
	}
	return 0, false
}

func TestSettingsCrossFieldValidation(t *testing.T) {
	for name, mut := range map[string]func(*Settings){
		"low>=high":          func(s *Settings) { s.LowThreshold, s.HighThreshold = 70, 70 },
		"min_merchants<2":    func(s *Settings) { s.MinMerchants = 1 },
		"bad timezone":       func(s *Settings) { s.Timezone = "Mars/Olympus" },
		"default courier":    func(s *Settings) { s.DefaultCourier, s.EnabledCouriers = "redx", []string{"steadfast"} },
		"positive loyal":     func(s *Settings) { s.LoyalPoints = 5 },
		"prior out of (0,1)": func(s *Settings) { s.PriorRefusalRate = 1 },
		"device k<2":         func(s *Settings) { s.DeviceReuseMinPhones = 1 },
		"device window>30d":  func(s *Settings) { s.DeviceReuseWindowHours = 721 },
	} {
		s := defaultSettings(t)
		mut(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: expected a validation error", name)
		}
	}
	sch := jsonschemax.MustCompile("shield", settingsSpec().Schema)
	bad := settingsSpec().Defaults
	bad["min_merchants"] = 1
	if sch.Validate(bad) == nil {
		t.Error("schema accepted min_merchants = 1")
	}
	bad = settingsSpec().Defaults
	bad["unknown_key"] = true
	if sch.Validate(bad) == nil {
		t.Error("schema accepted an unknown key")
	}
}

// vector is one row of fraud-scoring.md §7.
type vector struct {
	id      string
	in      ScoreInputs
	policy  string
	D, R    float64
	p, conf float64
	base    float64
	score   int
	dec     contracts.Decision
	reasons []string // "CODE points"
	basis   string
}

func base(mut func(*ScoreInputs)) ScoreInputs {
	in := ScoreInputs{AmountMinor: 150000, Currency: "BDT", Q: 0.8}
	if mut != nil {
		mut(&in)
	}
	return in
}

var (
	auto  = contracts.DecisionAutoApprove
	voice = contracts.DecisionVoiceConfirm
	adv   = contracts.DecisionAdvanceFee
)

// w181 is 2 · 0.5^(181/180) (T31/T33: two refusals 181 days ago).
var w181 = 2 * math.Pow(0.5, 181.0/180.0)

func srs2Vectors() []vector {
	return []vector{
		{"T01", base(nil), "", 0, 0, 0.18, 0, 18, 18, auto, []string{"NEW_CUSTOMER 0"}, BasisScore},
		{"T02", base(func(i *ScoreInputs) { i.Dc, i.Rc = 96, 4 }), "", 96, 4, 0.0479, 0.9434, 4.79, 5, auto, nil, BasisScore},
		{"T03", base(func(i *ScoreInputs) { i.Dc, i.Rc = 6, 4 }), "", 6, 4, 0.3175, 0.625, 31.75, 32, voice, nil, BasisScore},
		{"T04", base(func(i *ScoreInputs) { i.Dc, i.Rc = 2, 8 }), "", 2, 8, 0.5675, 0.625, 56.75, 57, voice, nil, BasisScore},
		{"T05", base(func(i *ScoreInputs) { i.Dc, i.Rc, i.B = 2, 8, 1 }), "", 2, 8, 0.5675, 0.625, 56.75, 77, adv, []string{"BLACKLISTED 20"}, BasisScore},
		{"T06", base(func(i *ScoreInputs) { i.V = 5 }), "", 0, 0, 0.18, 0, 18, 42, voice, []string{"VELOCITY 24", "NEW_CUSTOMER 0"}, BasisScore},
		{"T07", base(func(i *ScoreInputs) { i.Prepaid = true }), "", 0, 0, 0.18, 0, 18, 0, auto, []string{"PREPAID 0"}, BasisPrepaid},
		{"T08", base(func(i *ScoreInputs) { i.Prepaid, i.Dc, i.Rc = true, 2, 8 }), "", 2, 8, 0.5675, 0.625, 56.75, 0, auto, []string{"PREPAID 0"}, BasisPrepaid},
		{"T09", base(func(i *ScoreInputs) { i.AmountMinor, i.Q = 600000, 0.4 }), "", 0, 0, 0.18, 0, 18, 36, voice,
			[]string{"HIGH_VALUE_NEW 10", "POOR_ADDRESS 8", "NEW_CUSTOMER 0"}, BasisScore},
		{"T10", base(func(i *ScoreInputs) { i.AmountMinor = 500000 }), "", 0, 0, 0.18, 0, 18, 18, auto, []string{"NEW_CUSTOMER 0"}, BasisScore},
		{"T11", base(func(i *ScoreInputs) { i.AmountMinor = 500001 }), "", 0, 0, 0.18, 0, 18, 28, auto, []string{"HIGH_VALUE_NEW 10", "NEW_CUSTOMER 0"}, BasisScore},
		{"T12", base(func(i *ScoreInputs) { i.Dl = 3 }), "", 4.5, 0, 0.1029, 0.4286, 10.29, 0, auto, []string{"LOYAL_CUSTOMER -10"}, BasisScore},
		{"T13", base(func(i *ScoreInputs) { i.Dl, i.Dc = 3, 10 }), "", 14.5, 0, 0.0527, 0.7073, 5.27, 0, auto, []string{"LOYAL_CUSTOMER -10"}, BasisScore},
		{"T14", base(func(i *ScoreInputs) { i.Dl, i.Rl = 5, 1 }), "", 7.5, 1.5, 0.1720, 0.6, 17.20, 17, auto, nil, BasisScore},
		{"T15", base(func(i *ScoreInputs) { i.Dl, i.Rl = 2, 8 }), "", 3, 12, 0.6229, 0.7143, 62.29, 62, voice, nil, BasisScore},
		{"T16", base(func(i *ScoreInputs) { i.Dc, i.Rc, i.B = 96, 4, 2 }), "", 96, 4, 0.0479, 0.9434, 4.79, 45, adv, []string{"BLACKLISTED 40"}, BasisBlacklistRule},
		{"T17", base(func(i *ScoreInputs) { i.Dc, i.Rc, i.B = 2, 8, 3 }), "", 2, 8, 0.5675, 0.625, 56.75, 97, adv, []string{"BLACKLISTED 40"}, BasisScore},
		{"T18", base(func(i *ScoreInputs) { i.V = 3 }), "", 0, 0, 0.18, 0, 18, 26, auto, []string{"VELOCITY 8", "NEW_CUSTOMER 0"}, BasisScore},
		{"T19", base(func(i *ScoreInputs) { i.V = 2 }), "", 0, 0, 0.18, 0, 18, 18, auto, []string{"NEW_CUSTOMER 0"}, BasisScore},
		{"T20", base(func(i *ScoreInputs) { i.V = 10 }), "", 0, 0, 0.18, 0, 18, 42, voice, []string{"VELOCITY 24", "NEW_CUSTOMER 0"}, BasisScore},
		{"T21", base(func(i *ScoreInputs) { i.DnetW, i.RnetW = 1.0, RecencyWeight(180, 180) }), "", 1, 0.5, 0.2107, 0.2, 21.07, 21, auto, nil, BasisScore},
		{"T22", base(nil), "", 0, 0, 0.18, 0, 18, 18, auto, []string{"NEW_CUSTOMER 0"}, BasisScore}, // suppressed upstream (K=1)
		{"T23", base(func(i *ScoreInputs) { i.DnetW = 2 * RecencyWeight(360, 180) }), "", 0.5, 0, 0.1662, 0.0769, 16.62, 17, auto, []string{"NEW_CUSTOMER 0"}, BasisScore},
		{"T24", base(nil), PolicyVoice, 0, 0, 0.18, 0, 18, 18, voice, []string{"NEW_CUSTOMER 0"}, BasisNewCustomerPolicy},
		{"T25", base(func(i *ScoreInputs) { i.AmountMinor = 800000 }), PolicyAdvance, 0, 0, 0.18, 0, 18, 28, adv,
			[]string{"HIGH_VALUE_NEW 10", "NEW_CUSTOMER 0"}, BasisNewCustomerPolicy},
		{"T26", base(func(i *ScoreInputs) { i.Rc, i.B, i.V, i.Q = 20, 1, 5, 0.3 }), "", 0, 20, 0.8108, 0.7692, 81.08, 100, adv,
			[]string{"BLACKLISTED 20", "VELOCITY 24", "POOR_ADDRESS 8"}, BasisScore},
		{"T27", base(func(i *ScoreInputs) { i.Rc = 2 }), "", 0, 2, 0.385, 0.25, 38.5, 39, voice, nil, BasisScore},
		{"T28", base(func(i *ScoreInputs) { i.Dc, i.Rc, i.Q = 6, 4, 0.3 }), "", 6, 4, 0.3175, 0.625, 31.75, 40, voice, []string{"POOR_ADDRESS 8"}, BasisScore},
		{"T29", base(func(i *ScoreInputs) { i.Prepaid, i.Rc, i.B = true, 20, 3 }), "", 0, 20, 0.8108, 0.7692, 81.08, 0, auto, []string{"PREPAID 0"}, BasisPrepaid},
		{"T30", base(func(i *ScoreInputs) { i.RnetW, i.AmountMinor = 2*RecencyWeight(180, 180), 600000 }), "", 0, 1, 0.2971, 0.1429, 29.71, 30, voice, nil, BasisScore},
		{"T31", base(func(i *ScoreInputs) { i.RnetW, i.AmountMinor = w181, 600000 }), "", 0, 0.9962, 0.2968, 0.1424, 29.68, 40, voice,
			[]string{"HIGH_VALUE_NEW 10", "NEW_CUSTOMER 0"}, BasisScore},
		{"T32", base(func(i *ScoreInputs) { i.RnetW = 1.0 }), PolicyAdvance, 0, 1, 0.2971, 0.1429, 29.71, 30, voice, nil, BasisScore},
		{"T33", base(func(i *ScoreInputs) { i.RnetW = w181 }), PolicyAdvance, 0, 0.9962, 0.2968, 0.1424, 29.68, 30, adv, []string{"NEW_CUSTOMER 0"}, BasisNewCustomerPolicy},
	}
}

// deviceVectors are the srs-2.1 rows of fraud-scoring.md §7.3 (DEVICE_REUSE, beta D6; defaults: window 168 h, k = 2
// other phone numbers, 5 points each from the first qualifying one, cap 15).
func deviceVectors() []vector {
	dev := func(n int, mut func(*ScoreInputs)) ScoreInputs {
		return base(func(i *ScoreInputs) {
			i.DeviceReuse, i.DevicePhones = true, n
			if mut != nil {
				mut(i)
			}
		})
	}
	return []vector{
		{"T34", dev(1, nil), "", 0, 0, 0.18, 0, 18, 18, auto, []string{"NEW_CUSTOMER 0"}, BasisScore},
		{"T35", dev(2, nil), "", 0, 0, 0.18, 0, 18, 23, auto, []string{"DEVICE_REUSE 5", "NEW_CUSTOMER 0"}, BasisScore},
		{"T36", dev(4, nil), "", 0, 0, 0.18, 0, 18, 33, voice, []string{"DEVICE_REUSE 15", "NEW_CUSTOMER 0"}, BasisScore},
		{"T37", dev(9, nil), "", 0, 0, 0.18, 0, 18, 33, voice, []string{"DEVICE_REUSE 15", "NEW_CUSTOMER 0"}, BasisScore},
		{"T38", base(func(i *ScoreInputs) { i.DevicePhones = 9 }), "", 0, 0, 0.18, 0, 18, 18, auto, []string{"NEW_CUSTOMER 0"}, BasisScore},
		{"T39", dev(3, func(i *ScoreInputs) { i.Dc, i.Rc = 6, 4 }), "", 6, 4, 0.3175, 0.625, 31.75, 42, voice, []string{"DEVICE_REUSE 10"}, BasisScore},
		{"T40", dev(2, func(i *ScoreInputs) { i.V = 5 }), "", 0, 0, 0.18, 0, 18, 47, voice,
			[]string{"VELOCITY 24", "DEVICE_REUSE 5", "NEW_CUSTOMER 0"}, BasisScore},
		{"T41", dev(9, func(i *ScoreInputs) { i.Prepaid = true }), "", 0, 0, 0.18, 0, 18, 0, auto, []string{"PREPAID 0"}, BasisPrepaid},
	}
}

func reasonStrings(rs []contracts.Reason) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Code+" "+itoa(r.Points))
	}
	return out
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// TestSRS2Vectors reproduces every row of fraud-scoring.md §7 (tolerance 1e-4 for p/conf, §6;
// D/R/Base to the table's printed precision).
func TestSRS2Vectors(t *testing.T) {
	vectors := srs2Vectors()
	// srs-2.1 scores every srs-2 row the same while no device was reused (ADR-0031), then the DEVICE_REUSE rows
	for _, v := range srs2Vectors() {
		v.id += "/srs-2.1"
		v.in.DeviceReuse = true
		vectors = append(vectors, v)
	}
	vectors = append(vectors, deviceVectors()...)
	for _, v := range vectors {
		t.Run(v.id, func(t *testing.T) {
			cfg := defaultSettings(t)
			if v.policy != "" {
				cfg.NewCustomerPolicy = v.policy
			}
			got := Score(v.in, cfg)
			if math.Abs(got.D-v.D) > 1e-4 || math.Abs(got.R-v.R) > 1e-4 {
				t.Errorf("D,R = %.4f,%.4f want %.4f,%.4f", got.D, got.R, v.D, v.R)
			}
			if math.Abs(got.Probability-v.p) > 1e-4 {
				t.Errorf("p = %.6f want %.4f", got.Probability, v.p)
			}
			if math.Abs(got.Confidence-v.conf) > 1e-4 {
				t.Errorf("confidence = %.6f want %.4f", got.Confidence, v.conf)
			}
			if math.Abs(got.Base-v.base) > 0.005 {
				t.Errorf("base = %.4f want %.2f", got.Base, v.base)
			}
			if got.Score != v.score || got.Decision != v.dec || got.DecisionBasis != v.basis {
				t.Errorf("score/decision/basis = %d/%s/%s want %d/%s/%s", got.Score, got.Decision, got.DecisionBasis, v.score, v.dec, v.basis)
			}
			if rs := reasonStrings(got.Reasons); !slices.Equal(rs, v.reasons) {
				t.Errorf("reasons = %v want %v", rs, v.reasons)
			}
		})
	}
}

// TestPRDv1Arithmetic checks the superseded formula's numbers quoted in §2/§7.1 (documentation guard).
func TestPRDv1Arithmetic(t *testing.T) {
	v1 := func(d, r float64, b float64) float64 {
		return 0.5*(1-d/(d+r+1.0))*100 + 0.35*math.Min(100, r*25) + 0.15*b
	}
	for _, c := range []struct {
		d, r, b, want float64
	}{{0, 0, 0, 50}, {96, 4, 0, 37.4752}, {6, 4, 0, 57.7273}, {2, 8, 0, 75.9091}, {2, 8, 1, 76.0591}} {
		if got := v1(c.d, c.r, c.b); math.Abs(got-c.want) > 1e-3 {
			t.Errorf("S_v1(%v,%v,%v) = %.4f want %.4f", c.d, c.r, c.b, got, c.want)
		}
	}
}

func TestRecencyWeights(t *testing.T) {
	for _, c := range []struct{ age, want float64 }{{0, 1}, {30, 0.8909}, {90, 0.7071}, {180, 0.5}, {365, 0.2452}, {720, 0.0625}, {730, 0.0601}} {
		if got := RecencyWeight(c.age, 180); math.Abs(got-c.want) > 1e-4 {
			t.Errorf("w(%v) = %.4f want %.4f", c.age, got, c.want)
		}
	}
	if RecencyWeight(-5, 180) != 1 {
		t.Error("future rows must weigh 1 (age clamped at 0)")
	}
}

func TestRoundingRule(t *testing.T) {
	cfg := defaultSettings(t)
	// T27: Base exactly 38.5 → 39 (half away from zero, not banker's rounding)
	if got := Score(base(func(i *ScoreInputs) { i.Rc = 2 }), cfg); got.Score != 39 {
		t.Fatalf("T27 score %d", got.Score)
	}
	if round6(38.49999999997) != 38.5 || int(roundHalfAway(round6(38.49999999997))) != 39 {
		t.Fatal("round6 must remove float noise before rounding")
	}
	// T26: clamps to 100; T13: clamps to 0
	if Score(base(func(i *ScoreInputs) { i.Rc, i.B, i.V, i.Q = 20, 1, 5, 0.3 }), cfg).Score != 100 {
		t.Fatal("no clamp at 100")
	}
}

// TestSRS2Invariants property-tests §5's invariants on random inputs (deterministic seed).
func TestSRS2Invariants(t *testing.T) {
	cfg := defaultSettings(t)
	r := rand.New(rand.NewPCG(2026, 11))
	randIn := func() ScoreInputs {
		return ScoreInputs{DnetW: float64(r.IntN(30)) / 4, RnetW: float64(r.IntN(30)) / 4, Dc: r.IntN(20), Rc: r.IntN(20),
			Dl: r.IntN(6), Rl: r.IntN(4), B: r.IntN(4), V: r.IntN(12), AmountMinor: int64(r.IntN(1_000_000)), Currency: "BDT",
			Q: float64(r.IntN(11)) / 10, Prepaid: r.IntN(10) == 0}
	}
	for i := 0; i < 5000; i++ {
		in := randIn()
		cfg.NewCustomerPolicy = []string{PolicyAuto, PolicyVoice, PolicyAdvance}[r.IntN(3)]
		got := Score(in, cfg)
		if got.Score < 0 || got.Score > 100 || got.Probability <= 0 || got.Probability >= 1 || got.Confidence < 0 || got.Confidence >= 1 {
			t.Fatalf("range invariant broken: %+v → %+v", in, got)
		}
		if (got.Confidence == 0) != (got.D+got.R == 0) {
			t.Fatalf("confidence = 0 ⇔ D+R = 0 broken: %+v", got)
		}
		if in.Prepaid {
			if got.Score != 0 || got.Decision != auto || len(got.Reasons) != 1 || got.Reasons[0].Code != contracts.ReasonPrepaid {
				t.Fatalf("prepaid invariant broken: %+v", got)
			}
			continue
		}
		sum := 0
		for _, rs := range got.Reasons {
			sum += rs.Points
		}
		if want := max(0, min(100, int(math.Round(round6(got.Base+float64(sum)))))); got.Score != want {
			t.Fatalf("score ≠ clamp(round(Base + Σ)): %d vs %d", got.Score, want)
		}
		if in.B >= cfg.BlacklistHardRuleReports && got.Decision != adv {
			t.Fatalf("hard rule broken: %+v", got)
		}
		// monotonic in b and v
		for _, mut := range []func(*ScoreInputs){func(x *ScoreInputs) { x.B++ }, func(x *ScoreInputs) { x.V++ }} {
			more := in
			mut(&more)
			if Score(more, cfg).Score < got.Score {
				t.Fatalf("not monotonic in b/v: %+v", in)
			}
		}
		// srs-2.1: monotonic in the device's other phone numbers, and DEVICE_REUSE never exceeds its cap
		dev := in
		dev.DeviceReuse, dev.DevicePhones = true, r.IntN(8)
		gd := Score(dev, cfg)
		more := dev
		more.DevicePhones++
		if Score(more, cfg).Score < gd.Score {
			t.Fatalf("not monotonic in device phones: %+v", dev)
		}
		for _, rs := range gd.Reasons {
			if rs.Code == contracts.ReasonDeviceReuse && (rs.Points > cfg.DeviceReusePointsCap || rs.Points <= 0) {
				t.Fatalf("DEVICE_REUSE %d points outside (0, cap]: %+v", rs.Points, dev)
			}
		}
		if dev.DevicePhones = 0; Score(dev, cfg).Score != got.Score {
			t.Fatalf("srs-2.1 without a reused device scores differently from srs-2: %+v", in)
		}
		// monotonic in D (courier delivered): never raises the score
		moreD := in
		moreD.Dc++
		if Score(moreD, cfg).Score > got.Score {
			t.Fatalf("not monotonic in D: %+v", in)
		}
		// R: strict on the same side of new_customer_evidence, bounded drop across it (BUG-0011)
		moreR := in
		moreR.RnetW += 0.25
		g2 := Score(moreR, cfg)
		if g2.NewCustomer == got.NewCustomer {
			if g2.Score < got.Score {
				t.Fatalf("not monotonic in R (same side): %+v", in)
			}
		} else if g2.Score < got.Score-cfg.HighValueNewPoints {
			t.Fatalf("drop across the new-customer boundary exceeds high_value_new_points: %+v", in)
		}
	}
}

func TestReasonDetailsAndOrder(t *testing.T) {
	cfg := defaultSettings(t)
	in := base(func(i *ScoreInputs) {
		i.B, i.V, i.AmountMinor, i.Q = 1, 5, 600000, 0.4
		i.Degraded = []DegradedProvider{{Provider: "pathao", Detail: "timeout"}}
	})
	got := Score(in, cfg)
	codes := []string{}
	for _, r := range got.Reasons {
		codes = append(codes, r.Code)
	}
	want := []string{"BLACKLISTED", "VELOCITY", "HIGH_VALUE_NEW", "POOR_ADDRESS", "NEW_CUSTOMER", "TELEMETRY_DEGRADED"}
	if !slices.Equal(codes, want) {
		t.Fatalf("reason order %v want %v", codes, want)
	}
	if got.Reasons[2].Detail != "new customer; ৳6,000.00 due > ৳5,000.00" || got.Reasons[5].Detail != "pathao: timeout" ||
		got.Reasons[3].Detail != "address looks incomplete (district, area or road missing)" || got.Reasons[4].Detail != "no delivery history yet" {
		t.Fatalf("details: %+v", got.Reasons)
	}
	// srs-2.1: DEVICE_REUSE follows VELOCITY, in plain words with the window
	in.DeviceReuse, in.DevicePhones = true, 3
	got = Score(in, cfg)
	if got.Reasons[2].Code != contracts.ReasonDeviceReuse || got.Reasons[2].Detail != "this device placed orders with 3 other phone numbers in 7 days" {
		t.Fatalf("device reason: %+v", got.Reasons)
	}
	cfg.DeviceReuseWindowHours = 36
	if d := Score(base(func(i *ScoreInputs) { i.DeviceReuse, i.DevicePhones = true, 2 }), cfg).Reasons[0].Detail; d != "this device placed orders with 2 other phone numbers in 36 h" {
		t.Fatalf("detail with a 36 h window: %q", d)
	}
	if modelVersion(false) != "srs-2" || modelVersion(true) != "srs-2.1" {
		t.Fatal("model versions")
	}
}

// BUG-1020: the order's risk card and the assessments list show reason details to merchants next to the summary, but
// NEW_CUSTOMER read "D+R = 0.7929 < 2" and POOR_ADDRESS "address quality 0.43 < 0.50": the scoring's weighted internals
// with up to four decimals. They are plain words now, in whole parcels as the summary counts them; the raw D, R and q
// stay in the inputs for ops.
func TestReasonDetailsArePlainWords(t *testing.T) {
	cfg := defaultSettings(t)
	cfg.NewCustomerEvidence = 2
	formula := regexp.MustCompile(`D\+R|<|>|=|[0-9]\.[0-9]{3,}|quality`)
	for _, c := range []struct {
		name      string
		in        ScoreInputs
		newDetail string
	}{
		{"no history at all", base(func(i *ScoreInputs) { i.Q = 0.43 }), "no delivery history yet"},
		{"a trace of old network history", base(func(i *ScoreInputs) { i.Q, i.DnetW = 0.43, 0.25 }), "no delivery history yet"},
		{"under one weighted parcel", base(func(i *ScoreInputs) { i.Q, i.DnetW = 0.43, 0.7929 }), "little delivery history (about 1 parcel delivered or refused)"},
		{"one courier parcel", base(func(i *ScoreInputs) { i.Q, i.Dc = 0.43, 1 }), "little delivery history (1 parcel delivered or refused)"},
		{"weighted, nearly two", base(func(i *ScoreInputs) { i.Q, i.DnetW, i.RnetW = 0.43, 1.2, 0.5 }), "little delivery history (about 2 parcels delivered or refused)"},
	} {
		got := Score(c.in, cfg)
		details := map[string]string{}
		for _, r := range got.Reasons {
			details[r.Code] = r.Detail
			if formula.MatchString(r.Detail) && r.Code != contracts.ReasonHighValueNew {
				t.Errorf("%s: %s detail %q is a formula", c.name, r.Code, r.Detail)
			}
		}
		if !got.NewCustomer || details[contracts.ReasonNewCustomer] != c.newDetail ||
			details[contracts.ReasonPoorAddress] != "address looks incomplete (district, area or road missing)" {
			t.Errorf("%s: details %v, want new customer %q", c.name, details, c.newDetail)
		}
	}
}

// BUG-1020: an assessment stored before the rewording keeps its row, but its API answer (the order's risk card, the
// assessments list) words the old formula details the same way, from its inputs; other details are left alone.
func TestStoredFormulaDetailsAreShownInPlainWords(t *testing.T) {
	a := Assessment{DecisionBasis: BasisScore, Probability: 0.2,
		Inputs: json.RawMessage(`{"derived":{"D":0.7929,"R":0}}`),
		Reasons: []contracts.Reason{
			{Code: contracts.ReasonPoorAddress, Points: 8, Detail: "address quality 0.43 < 0.50"},
			{Code: contracts.ReasonNewCustomer, Points: 0, Detail: "D+R = 0.7929 < 2"},
			{Code: contracts.ReasonTelemetryDegraded, Points: 0, Detail: "pathao: timeout"},
		}}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Reasons []contracts.Reason `json:"reasons"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	want := []contracts.Reason{
		{Code: contracts.ReasonPoorAddress, Points: 8, Detail: "address looks incomplete (district, area or road missing)"},
		{Code: contracts.ReasonNewCustomer, Points: 0, Detail: "little delivery history (about 1 parcel delivered or refused)"},
		{Code: contracts.ReasonTelemetryDegraded, Points: 0, Detail: "pathao: timeout"},
	}
	if !slices.Equal(out.Reasons, want) {
		t.Fatalf("reasons %+v, want %+v", out.Reasons, want)
	}
	if got := a.Contract().Reasons; !slices.Equal(got, want) { // the port (contracts.Risk) words them the same way
		t.Fatalf("port reasons %+v, want %+v", got, want)
	}
	if a.Reasons[1].Detail != "D+R = 0.7929 < 2" { // the stored assessment itself is not changed
		t.Fatalf("stored reasons changed: %+v", a.Reasons)
	}
}

// TestAdvanceFeeTable reproduces fraud-scoring.md §11. due DueUnknown = a what-if without an amount due (no due cap).
func TestAdvanceFeeTable(t *testing.T) {
	const unknown = DueUnknown
	for _, c := range []struct {
		mode            string
		percent         int64
		delivery, total int64
		due             int64
		cap             int64
		want            int64
	}{
		{FeeModeDeliveryCharge, 10, 12000, 150000, unknown, 0, 12000},
		{FeeModeDeliveryCharge, 10, 12500, 150000, unknown, 0, 13000},
		{FeeModeDeliveryCharge, 10, 0, 150000, unknown, 0, 12000},
		{FeeModePercent, 10, 0, 235000, unknown, 0, 24000},
		{FeeModePercent, 10, 0, 199900, unknown, 0, 20000},
		{FeeModePercent, 15, 0, 600000, unknown, 0, 90000},
		{FeeModeDeliveryCharge, 10, 12000, 8000, unknown, 0, 8000}, // never more than the order total
		{FeeModePercent, 15, 0, 600000, unknown, 50500, 50500},     // cap wins (not a multiple of the step)
		{FeeModeDeliveryCharge, 10, 12000, 150000, unknown, 10000, 10000},
		// BUG-0198: never more than the amount still due (a partially prepaid order)
		{FeeModeDeliveryCharge, 10, 12000, 150000, 5000, 0, 5000},
		{FeeModePercent, 10, 0, 600000, 30000, 0, 30000}, // the percent base stays the order total
		{FeeModeDeliveryCharge, 10, 12000, 150000, 140000, 0, 12000},
		{FeeModeDeliveryCharge, 10, 12000, 150000, 150000, 0, 12000},
		{FeeModePercent, 15, 0, 600000, 40000, 50500, 40000}, // the smaller of due and cap
		{FeeModeDeliveryCharge, 10, 12000, 150000, 0, 0, 0},  // paid in full: a known 0 due asks nothing
		{FeeModePercent, 10, 0, 600000, 0, 50500, 0},
	} {
		cfg := defaultSettings(t)
		cfg.AdvanceFeeMode, cfg.AdvanceFeePercent, cfg.AdvanceFeeCapMinor = c.mode, c.percent, c.cap
		if got := AdvanceFeeMinor(cfg, c.delivery, c.total, c.due); got != c.want {
			t.Errorf("%s %d%% delivery %d total %d due %d cap %d: fee %d want %d", c.mode, c.percent, c.delivery, c.total, c.due, c.cap, got, c.want)
		}
	}
	// an input that may leave the amount due out (a what-if, an assess call, the seed) reads 0 as not given
	if dueOrUnknown(0) != DueUnknown || dueOrUnknown(-5) != DueUnknown || dueOrUnknown(5000) != 5000 {
		t.Error("dueOrUnknown")
	}
}
