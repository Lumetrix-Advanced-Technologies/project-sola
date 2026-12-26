package shield

import (
	"encoding/json"
	"math"
	"testing"
)

// The calibration metrics of fraud-scoring §9 from a snapshot's sums (beta D6): a five-order example worked by hand.
func TestCalibrationMetrics(t *testing.T) {
	type obs struct {
		p        float64
		refused  bool
		decision string
	}
	data := []obs{{0.1, false, "auto_approve"}, {0.1, true, "auto_approve"}, {0.9, true, "advance_fee"}, {0.9, true, "advance_fee"},
		{0.5, false, "voice_confirm"}}
	c := newCalSnapshot()
	c.MinLabels = 5
	for _, o := range data {
		c.add(o.p, o.refused, o.decision, ModelVersion)
	}
	r := c.report()
	near := func(name string, got *float64, want float64) {
		t.Helper()
		if got == nil || math.Abs(*got-want) > 1e-9 {
			t.Errorf("%s = %v, want %v", name, derefF(got), want)
		}
	}
	// Brier (0.01 + 0.81 + 0.01 + 0.01 + 0.25) / 5; μ = 3/5, reference μ(1 − μ) = 0.24
	near("brier", r.Brier, 1.09/5)
	near("base rate", r.BaseRate, 0.6)
	near("reference", r.Reference, 0.24)
	near("brier skill", r.BrierSkill, 1-(1.09/5)/0.24)
	near("mean p", r.MeanP, 2.5/5)
	near("log loss", r.LogLoss, -(math.Log(0.9)+math.Log(0.1)+2*math.Log(0.9)+math.Log(0.5))/5)
	// pairs (refused, delivered): (0.1, 0.1) ½, (0.1, 0.5) 0, (0.9, 0.1) 1 ×2, (0.9, 0.5) 1 ×2 → 4.5 / 6
	near("auc", r.AUC, 0.75)
	// bins 1, 5 and 9: |0.5 − 0.1|·2/5 + |0 − 0.5|·1/5 + |1 − 0.9|·2/5
	near("ece", r.ECE, 0.4*2/5+0.5/5+0.1*2/5)
	if !r.Ready || r.Labelled != 5 || r.Refused != 3 || len(r.Bins) != 10 {
		t.Fatalf("report = %+v", r)
	}
	if b := r.Bins[1]; b.Labelled != 2 || b.Refused != 1 || b.Lower != 0.1 || b.Upper != 0.2 || b.Low == nil || *b.Low >= 0.5 || *b.High <= 0.5 {
		t.Fatalf("bin 1 = %+v", b)
	}
	if r.Bins[0].MeanP != nil || r.Bins[0].Low != nil {
		t.Fatal("an empty bin has metrics")
	}
	if len(r.Bands) != 3 || r.Bands[0].Key != "auto_approve" || r.Bands[1].Key != "voice_confirm" || r.Bands[2].Key != "advance_fee" ||
		r.Bands[2].Labelled != 2 || *r.Bands[2].Observed != 1 {
		t.Fatalf("bands = %+v", r.Bands)
	}
	if len(r.Models) != 1 || r.Models[0].Key != "srs-2" || r.Models[0].Labelled != 5 {
		t.Fatalf("models = %+v", r.Models)
	}

	// the network view adds the sums: two halves give the whole's metrics
	a, b := newCalSnapshot(), newCalSnapshot()
	for i, o := range data {
		if i < 2 {
			a.add(o.p, o.refused, o.decision, ModelVersion)
		} else {
			b.add(o.p, o.refused, o.decision, ModelVersionDevice)
		}
	}
	total := newCalSnapshot()
	total.MinLabels = 5
	total.merge(a)
	total.merge(b)
	m := total.report()
	near("merged brier", m.Brier, *r.Brier)
	near("merged auc", m.AUC, *r.AUC)
	near("merged ece", m.ECE, *r.ECE)
	if m.Workspaces != 2 || len(m.Models) != 2 || m.Models[0].Key != "srs-2" || m.Models[1].Key != "srs-2.1" {
		t.Fatalf("merged = %+v", m)
	}

	// the stored sums survive the JSON round trip of shield.calibration_snapshots
	raw, _ := json.Marshal(c.Bins)
	var back []calBin
	if err := json.Unmarshal(raw, &back); err != nil || back[9].Labelled != 2 || back[9].PSum != 1.8 {
		t.Fatalf("bins round trip: %v %+v", err, back)
	}

	// undefined metrics stay nil: no label, or every order with the same outcome
	if e := newCalSnapshot().report(); e.Brier != nil || e.BrierSkill != nil || e.AUC != nil || e.ECE != nil || e.Ready {
		t.Fatalf("empty report = %+v", e)
	}
	same := newCalSnapshot()
	same.add(0.2, false, "auto_approve", ModelVersion)
	same.add(0.3, false, "auto_approve", ModelVersion)
	if s := same.report(); s.BrierSkill != nil || s.AUC != nil || s.Brier == nil || *s.Reference != 0 {
		t.Fatalf("one-outcome report = %+v", s)
	}
	if lo, hi := wilson(5, 10); math.Abs(*lo-0.236593) > 1e-5 || math.Abs(*hi-0.763407) > 1e-5 {
		t.Fatalf("wilson(5, 10) = %v, %v", *lo, *hi)
	}
	if binOf(1, 10) != 9 || binOf(0, 100) != 0 || binOf(0.999, 100) != 99 {
		t.Fatal("binOf")
	}
}

func derefF(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}
