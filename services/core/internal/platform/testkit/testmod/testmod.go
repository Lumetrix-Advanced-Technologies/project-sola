// Package testmod is a tiny but complete reference module used by the
// platform's own integration tests. It exercises every capability a real
// module uses (manifest with settings/flag/action, RLS migration, store in
// InTenantTx, handlers with Require, PublishTx, a subscription, a job, a
// port, a public route) and doubles as a living example for module teams.
// It is NOT registered in internal/modules/all.
package testmod

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Keys.
const (
	ID           = "testmod"
	PermRead     = "testmod.item.read"
	PermWrite    = "testmod.item.write"
	EventCreated = "testmod.item.created"
	JobRecount   = "testmod.recount"
	FlagFancy    = "testmod.fancy"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Counter is an example port other modules could resolve via ports.Get.
type Counter interface {
	CountItems(ctx context.Context, tenantID uuid.UUID) (int, error)
}

// Item is a row of testmod.items.
type Item struct {
	ID         uuid.UUID `json:"id"`
	Name       string    `json:"name"`
	PriceMinor int64     `json:"price_minor"`
	Currency   string    `json:"currency"`
	CreatedAt  time.Time `json:"created_at"`
}

// Settings decoded from the manifest schema.
type Settings struct {
	MaxItems int    `json:"max_items"`
	Greeting string `json:"greeting"`
}

// Module is the reference module. The exported fields let tests observe and
// steer behaviour.
type Module struct {
	d *module.Deps

	mu         sync.Mutex
	Received   []events.Event // events delivered to the subscription
	FailEvents int            // the subscription fails this many times before succeeding
	FailErr    error          // the induced event failure (default: a plain error)
	JobRuns    int
	FailJobs   int // the job fails this many times before succeeding
	SubMax     int // subscription MaxAttempts (0 = default)
}

// New returns the module.
func New() *Module { return &Module{} }

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID: ID, Product: ID, Name: "owletly testmod", Tagline: "reference module", Color: "#123456",
		Version: "0.1.0", Tier: module.TierCore,
		Permissions: []module.Permission{
			{Key: PermRead, Description: "List items"},
			{Key: PermWrite, Description: "Create items"},
		},
		Settings: module.SettingsSpec{
			Schema: map[string]any{
				"type": "object", "additionalProperties": false,
				"properties": map[string]any{
					"max_items": map[string]any{"type": "integer", "minimum": 1, "maximum": 1000},
					"greeting":  map[string]any{"type": "string", "maxLength": 50},
				},
			},
			Defaults: map[string]any{"max_items": 100, "greeting": "hello"},
		},
		Flags: []module.FlagSpec{{Key: FlagFancy, Description: "Fancy mode", Default: false}},
		Actions: []module.ActionSpec{{Key: "testmod.purge", Title: "Purge items", Description: "Deletes every item",
			Dangerous: true, Scope: module.ScopeTenant,
			InputSchema: map[string]any{"type": "object", "additionalProperties": false,
				"properties": map[string]any{"older_than_days": map[string]any{"type": "integer", "minimum": 0}}}}},
		Publishes: []string{EventCreated},
		Consumes:  []string{EventCreated},
	}
}

// Migrations implements module.Module.
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.d = d
	d.Jobs.Register(JobRecount, m.recount, jobs.WithMaxAttempts(3))
	ports.ProvideAs[Counter](d.Ports, ID, m)
	return nil
}

// Routes implements module.Router (/v1/testmod).
func (m *Module) Routes(r chi.Router) {
	r.With(httpx.Require(PermRead)).Get("/items", httpx.H(m.list))
	r.With(httpx.Require(PermWrite)).Post("/items", httpx.H(m.create))
}

// PublicRoutes implements module.PublicRouter (/public/v1/testmod).
func (m *Module) PublicRoutes(r chi.Router) {
	r.Get("/ping", httpx.H(func(w http.ResponseWriter, _ *http.Request) error {
		return httpx.OK(w, map[string]string{"pong": "ok"})
	}))
}

// Subscriptions implements module.Subscriber.
func (m *Module) Subscriptions() []events.Subscription {
	return []events.Subscription{{Name: "on_item_created", Types: []string{EventCreated}, Handler: m.onCreated, MaxAttempts: m.SubMax}}
}

// RunAction implements module.ActionRunner.
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	if call.Key != "testmod.purge" {
		return nil, apperr.NotFound("action", call.Key)
	}
	var n int64
	err := m.d.DB.InTenantTx(ctx, *call.TenantID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM testmod.items`)
		n = tag.RowsAffected()
		return err
	})
	return map[string]any{"deleted": n}, err
}

// CreateInput is POST /v1/testmod/items.
type CreateInput struct {
	Name       string `json:"name"`
	PriceMinor int64  `json:"price_minor"`
}

// CreateItem inserts an item, publishes testmod.item.created, enqueues a
// recount job and writes an audit record — all in ONE tenant transaction.
func (m *Module) CreateItem(ctx context.Context, tenantID uuid.UUID, in CreateInput) (Item, error) {
	if in.Name == "" {
		return Item{}, apperr.Invalid("name required", apperr.Field("name", "required", "name is required"))
	}
	var st Settings
	if err := m.d.Settings.Decode(ctx, tenantID, ID, &st); err != nil {
		return Item{}, err
	}
	it := Item{ID: ids.New(), Name: in.Name, PriceMinor: in.PriceMinor, Currency: money.DefaultCurrency, CreatedAt: m.d.Clock.Now()}
	err := m.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM testmod.items`).Scan(&n); err != nil {
			return err
		}
		if n >= st.MaxItems {
			return apperr.Unprocessable("too_many_items", "item limit reached")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO testmod.items (id, tenant_id, name, price_minor, currency, created_at)
			VALUES ($1,$2,$3,$4,$5,$6)`, it.ID, tenantID, it.Name, it.PriceMinor, it.Currency, it.CreatedAt); err != nil {
			return err
		}
		evt, err := events.New(tenantID, EventCreated, it.ID.String(), it)
		if err != nil {
			return err
		}
		if err := m.d.Bus.PublishTx(ctx, tx, evt); err != nil {
			return err
		}
		if _, err := m.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobRecount, UniqueKey: "recount:" + tenantID.String()}); err != nil {
			return err
		}
		return m.d.Audit.Record(ctx, tx, audit.Entry{Action: "testmod.item.created", Resource: "testmod.item",
			ResourceID: it.ID.String(), After: it})
	})
	return it, err
}

// ListItems returns the tenant's items (RLS-scoped).
func (m *Module) ListItems(ctx context.Context, tenantID uuid.UUID) ([]Item, error) {
	out := []Item{}
	err := m.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, name, price_minor, currency, created_at FROM testmod.items ORDER BY created_at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var it Item
			if err := rows.Scan(&it.ID, &it.Name, &it.PriceMinor, &it.Currency, &it.CreatedAt); err != nil {
				return err
			}
			out = append(out, it)
		}
		return rows.Err()
	})
	return out, err
}

// CountItems implements Counter.
func (m *Module) CountItems(ctx context.Context, tenantID uuid.UUID) (int, error) {
	items, err := m.ListItems(ctx, tenantID)
	return len(items), err
}

func (m *Module) list(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	items, err := m.ListItems(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[Item]{Data: items})
}

func (m *Module) create(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in CreateInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	it, err := m.CreateItem(r.Context(), tid, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, it)
}

func (m *Module) onCreated(_ context.Context, e events.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.FailEvents > 0 {
		m.FailEvents--
		if m.FailErr != nil {
			return m.FailErr
		}
		return errors.New("testmod: induced event failure")
	}
	m.Received = append(m.Received, e)
	return nil
}

// ReceivedCount is the number of successfully handled events.
func (m *Module) ReceivedCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.Received)
}

func (m *Module) recount(_ context.Context, _ jobs.Job) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.JobRuns++
	if m.FailJobs > 0 {
		m.FailJobs--
		return errors.New("testmod: induced job failure")
	}
	return nil
}
