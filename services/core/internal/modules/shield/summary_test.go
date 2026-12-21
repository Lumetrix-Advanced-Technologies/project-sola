package shield

import (
	"encoding/json"
	"testing"
)

// BUG-0299: the merchant summary counts whole parcels; a weighted (decayed, network) count reads "about N" where it
// was rounded, never "40.7929 parcels".
func TestAssessmentSummaryWholeParcels(t *testing.T) {
	cases := []struct {
		d, r float64
		want string
	}{
		{6, 24, "Delivery history: 24 refused or returned out of 30 parcels with an outcome; estimated refusal risk 70%."},
		{40.7929, 0, "Delivery history: 0 refused or returned out of about 41 parcels with an outcome; estimated refusal risk 70%."},
		{10.2, 2.6, "Delivery history: about 3 refused or returned out of about 13 parcels with an outcome; estimated refusal risk 70%."},
		{9.8, 0.2, "Delivery history: less than 1 refused or returned out of 10 parcels with an outcome; estimated refusal risk 70%."},
		{0.7, 0, "Delivery history: 0 refused or returned out of about 1 parcel with an outcome; estimated refusal risk 70%."},
		{1, 0, "Delivery history: 0 refused or returned out of 1 parcel with an outcome; estimated refusal risk 70%."},
		{0.2, 0.1, "No delivery history for this customer yet; estimated refusal risk 70%."},
	}
	for _, c := range cases {
		in, _ := json.Marshal(map[string]any{"derived": map[string]float64{"D": c.d, "R": c.r}})
		got := Assessment{DecisionBasis: BasisScore, Probability: 0.7, Inputs: in}.Summary()
		if got != c.want {
			t.Errorf("D=%v R=%v: %q, want %q", c.d, c.r, got, c.want)
		}
	}
}
