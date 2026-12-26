// Package telemetry owns the Prometheus registry exposed at /metrics and the
// platform's standard metrics. Modules register their own metrics through
// Metrics.Counter / Gauge / Histogram, which namespace them as
// "<module>_<name>" and are idempotent (safe to call from Init repeatedly).
package telemetry

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	dto "github.com/prometheus/client_model/go"
)

// Inc adds one to the counter of labels, when the module has its counters (nil in the tests that build none).
func Inc(c *prometheus.CounterVec, labels ...string) {
	if c != nil {
		c.WithLabelValues(labels...).Inc()
	}
}

// Metrics bundles the registry and platform metrics.
type Metrics struct {
	Registry *prometheus.Registry

	HTTPRequests    *prometheus.CounterVec   // http_requests_total{module,route,status}
	HTTPDuration    *prometheus.HistogramVec // http_request_duration_seconds{module,route}
	OutboxPending   prometheus.Gauge         // outbox_pending
	EventsPublished *prometheus.CounterVec   // events_published_total{type}
	EventsConsumed  *prometheus.CounterVec   // events_consumed_total{consumer}
	EventsFailed    *prometheus.CounterVec   // events_failed_total{consumer}
	Jobs            *prometheus.CounterVec   // jobs_total{kind,status}

	mu     sync.Mutex
	custom map[string]prometheus.Collector
}

// New creates a registry with Go/process collectors and platform metrics.
func New() *Metrics {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	m := &Metrics{Registry: reg, custom: map[string]prometheus.Collector{}}
	m.HTTPRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "http_requests_total", Help: "HTTP requests by module, route pattern and status.",
	}, []string{"module", "route", "status"})
	m.HTTPDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "http_request_duration_seconds", Help: "HTTP request latency.",
		Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
	}, []string{"module", "route"})
	m.OutboxPending = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "outbox_pending", Help: "Unpublished rows in platform.outbox (sampled by the relay).",
	})
	m.EventsPublished = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "events_published_total", Help: "Events relayed from the outbox.",
	}, []string{"type"})
	m.EventsConsumed = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "events_consumed_total", Help: "Events successfully handled per consumer.",
	}, []string{"consumer"})
	m.EventsFailed = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "events_failed_total", Help: "Event handler failures per consumer.",
	}, []string{"consumer"})
	m.Jobs = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "jobs_total", Help: "Job executions by kind and resulting status.",
	}, []string{"kind", "status"})
	reg.MustRegister(m.HTTPRequests, m.HTTPDuration, m.OutboxPending, m.EventsPublished, m.EventsConsumed, m.EventsFailed, m.Jobs)
	return m
}

// Handler serves the registry in Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.Registry, promhttp.HandlerOpts{Registry: m.Registry})
}

func metricName(module, name string) string {
	name = strings.TrimPrefix(name, module+"_")
	return module + "_" + name
}

// Counter returns (creating once) a counter vector "<module>_<name>".
//
//	assessed := d.Metrics.Counter("shield", "assessments_total", "Risk assessments", "decision")
//	assessed.WithLabelValues("auto_approve").Inc()
func (m *Metrics) Counter(module, name, help string, labels ...string) *prometheus.CounterVec {
	full := metricName(module, name)
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.custom[full]; ok {
		if cv, ok := c.(*prometheus.CounterVec); ok {
			return cv
		}
		panic(fmt.Sprintf("telemetry: %s already registered with a different type", full))
	}
	cv := prometheus.NewCounterVec(prometheus.CounterOpts{Name: full, Help: help}, labels)
	m.Registry.MustRegister(cv)
	m.custom[full] = cv
	return cv
}

// Gauge returns (creating once) a gauge vector "<module>_<name>".
func (m *Metrics) Gauge(module, name, help string, labels ...string) *prometheus.GaugeVec {
	full := metricName(module, name)
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.custom[full]; ok {
		if gv, ok := c.(*prometheus.GaugeVec); ok {
			return gv
		}
		panic(fmt.Sprintf("telemetry: %s already registered with a different type", full))
	}
	gv := prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: full, Help: help}, labels)
	m.Registry.MustRegister(gv)
	m.custom[full] = gv
	return gv
}

// Histogram returns (creating once) a histogram vector "<module>_<name>".
// nil buckets = prometheus.DefBuckets.
func (m *Metrics) Histogram(module, name, help string, buckets []float64, labels ...string) *prometheus.HistogramVec {
	full := metricName(module, name)
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.custom[full]; ok {
		if hv, ok := c.(*prometheus.HistogramVec); ok {
			return hv
		}
		panic(fmt.Sprintf("telemetry: %s already registered with a different type", full))
	}
	if buckets == nil {
		buckets = prometheus.DefBuckets
	}
	hv := prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: full, Help: help, Buckets: buckets}, labels)
	m.Registry.MustRegister(hv)
	m.custom[full] = hv
	return hv
}

// Sample is one flattened metric value for the ops summary.
type Sample struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
	Value  float64           `json:"value"`
}

// Summary gathers counters and gauges (histograms as _count and _sum), for
// GET /ops/v1/metrics/summary. prefixes filters metric names (nil = all
// non-runtime metrics, i.e. excluding go_* and process_*).
func (m *Metrics) Summary(prefixes ...string) ([]Sample, error) {
	mfs, err := m.Registry.Gather()
	if err != nil {
		return nil, err
	}
	var out []Sample
	for _, mf := range mfs {
		name := mf.GetName()
		if len(prefixes) == 0 {
			if strings.HasPrefix(name, "go_") || strings.HasPrefix(name, "process_") || strings.HasPrefix(name, "promhttp_") {
				continue
			}
		} else if !hasAnyPrefix(name, prefixes) {
			continue
		}
		for _, mt := range mf.GetMetric() {
			labels := labelMap(mt.GetLabel())
			switch mf.GetType() {
			case dto.MetricType_COUNTER:
				out = append(out, Sample{Name: name, Labels: labels, Value: mt.GetCounter().GetValue()})
			case dto.MetricType_GAUGE:
				out = append(out, Sample{Name: name, Labels: labels, Value: mt.GetGauge().GetValue()})
			case dto.MetricType_HISTOGRAM:
				h := mt.GetHistogram()
				out = append(out, Sample{Name: name + "_count", Labels: labels, Value: float64(h.GetSampleCount())})
				out = append(out, Sample{Name: name + "_sum", Labels: labels, Value: h.GetSampleSum()})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func hasAnyPrefix(s string, ps []string) bool {
	for _, p := range ps {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

func labelMap(lps []*dto.LabelPair) map[string]string {
	if len(lps) == 0 {
		return nil
	}
	m := make(map[string]string, len(lps))
	for _, lp := range lps {
		m[lp.GetName()] = lp.GetValue()
	}
	return m
}
