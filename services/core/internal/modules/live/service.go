package live

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

type metrics struct {
	comments    *prometheus.CounterVec   // action
	claims      *prometheus.CounterVec   // to status (locked, ordered, expired, released, cancelled)
	replies     *prometheus.CounterVec   // kind, status
	webhooks    *prometheus.CounterVec   // result
	streams     *prometheus.GaugeVec     // open SSE connections
	lockLatency *prometheus.HistogramVec // comment received → stock locked (seconds)
}

func newMetrics(d *module.Deps) metrics {
	if d.Metrics == nil {
		return metrics{}
	}
	return metrics{
		comments: d.Metrics.Counter(ModuleID, "comments_total", "Live comments processed by outcome", "action"),
		claims:   d.Metrics.Counter(ModuleID, "claims_total", "Live claim (stock lock) state changes", "status"),
		replies:  d.Metrics.Counter(ModuleID, "replies_total", "Replies to live comments", "kind", "status"),
		webhooks: d.Metrics.Counter(ModuleID, "webhooks_total", "Meta live comment webhooks by result", "result"),
		streams:  d.Metrics.Gauge(ModuleID, "stream_connections", "Open live console stream connections"),
		lockLatency: d.Metrics.Histogram(ModuleID, "lock_latency_seconds", "Comment received to stock locked",
			[]float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10, 30}),
	}
}

func inc(c *prometheus.CounterVec, labels ...string) {
	if c != nil {
		c.WithLabelValues(labels...).Inc()
	}
}

type service struct {
	d   *module.Deps
	st  store
	bus *broker
	m   metrics
}

func newService(d *module.Deps) *service {
	return &service{d: d, bus: newBroker(), m: newMetrics(d)}
}

func (s *service) now() time.Time { return s.d.Clock.Now().UTC() }

// ---- ports (resolved at call time: providers may initialise after live or be absent in a deployment) ----

func (s *service) catalog() (contracts.Catalog, error) {
	c, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("catalog_unavailable", "owlERP Stock (catalog) is not available")
	}
	return c, nil
}

func (s *service) inventory() (contracts.Inventory, error) {
	c, err := ports.Get[contracts.Inventory](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("inventory_unavailable", "owlERP Stock (inventory) is not available")
	}
	return c, nil
}

func (s *service) contacts() (contracts.Contacts, bool) {
	c, err := ports.Get[contracts.Contacts](s.d.Ports)
	return c, err == nil
}

func (s *service) links() (contracts.Links, bool) {
	c, err := ports.Get[contracts.Links](s.d.Ports)
	return c, err == nil
}

func (s *service) messenger() (contracts.Messenger, bool) {
	c, err := ports.Get[contracts.Messenger](s.d.Ports)
	return c, err == nil
}

func (s *service) orders() (contracts.Orders, bool) {
	c, err := ports.Get[contracts.Orders](s.d.Ports)
	return c, err == nil
}

// publish writes one event to the outbox inside tx (the business transaction).
func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ string, subject uuid.UUID, data any) error {
	e, err := events.New(tenantID, typ, subject.String(), data)
	if err != nil {
		return err
	}
	return s.d.Bus.PublishTx(ctx, tx, e)
}

// savepoint runs fn inside a SAVEPOINT of tx so a failed port call (another module joining the transaction
// through db.WithTx) cannot poison the business transaction.
func savepoint(ctx context.Context, tx pgx.Tx, fn func() error) error {
	sp, err := db.Unwrap(tx).Begin(ctx)
	if err != nil {
		return err
	}
	if ferr := fn(); ferr != nil {
		_ = sp.Rollback(ctx)
		return ferr
	}
	return sp.Commit(ctx)
}

func actorString(ctx context.Context) string {
	a := audit.ActorFrom(ctx)
	if a.Type == "" {
		return "system"
	}
	return a.String()
}
