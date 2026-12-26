package telemetry

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

func TestIncCountsAndToleratesNoCounter(t *testing.T) {
	Inc(nil, "paid") // a module built without its counters
	c := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "x_total"}, []string{"outcome"})
	Inc(c, "paid")
	Inc(c, "paid")
	var m dto.Metric
	if err := c.WithLabelValues("paid").Write(&m); err != nil || m.GetCounter().GetValue() != 2 {
		t.Fatalf("counted %v (%v)", m.GetCounter().GetValue(), err)
	}
}
