package stock

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// service holds stock's use-cases. Every write happens in one db.InTenantTx together with its
// events (Bus.PublishTx), jobs (Jobs.EnqueueTx) and audit records.
type service struct {
	d  *module.Deps
	st store

	reserveTotal *prometheus.CounterVec   // result: ok|replayed|insufficient|error
	reserveSecs  *prometheus.HistogramVec // Reserve latency
	movesTotal   *prometheus.CounterVec   // kind
	searchTotal  *prometheus.CounterVec   // mode: hybrid|trigram
	embedTotal   *prometheus.CounterVec   // result: ok|skipped|error
	expiredTotal *prometheus.CounterVec   // reservations expired
}

func newService(d *module.Deps) *service {
	s := &service{d: d}
	if d.Metrics != nil {
		s.reserveTotal = d.Metrics.Counter(ModuleID, "reservations_total", "Inventory.Reserve calls by result", "result")
		s.reserveSecs = d.Metrics.Histogram(ModuleID, "reserve_seconds", "Inventory.Reserve latency",
			[]float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5}, "result")
		s.movesTotal = d.Metrics.Counter(ModuleID, "moves_done_total", "Stock moves done by operation kind", "kind")
		s.searchTotal = d.Metrics.Counter(ModuleID, "searches_total", "Product searches by mode", "mode")
		s.embedTotal = d.Metrics.Counter(ModuleID, "embeddings_total", "Product embedding computations by result", "result")
		s.expiredTotal = d.Metrics.Counter(ModuleID, "reservations_expired_total", "Reservations expired by the TTL sweep")
	}
	return s
}

func inc(c *prometheus.CounterVec, labels ...string) {
	if c != nil {
		c.WithLabelValues(labels...).Inc()
	}
}

func newID() uuid.UUID { return ids.New() }

func (s *service) now() time.Time { return s.d.Clock.Now().UTC() }

// settings returns the tenant's effective stock settings (defaults ⊕ global ⊕ tenant).
func (s *service) settings(ctx context.Context, tenantID uuid.UUID) (Settings, error) {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		return cfg, err
	}
	if cfg.EventPriceRoundingMinor < 1 {
		cfg.EventPriceRoundingMinor = 1
	}
	return cfg, nil
}

func (s *service) flag(ctx context.Context, tenantID uuid.UUID, key string) bool {
	if s.d.Flags == nil {
		return false
	}
	return s.d.Flags.Enabled(ctx, tenantID, key)
}

// requireFlag rejects a call when a feature flag is off (403 feature_disabled).
func (s *service) requireFlag(ctx context.Context, tenantID uuid.UUID, key, what string) error {
	if s.flag(ctx, tenantID, key) {
		return nil
	}
	return apperr.Forbidden("feature_disabled", what+" is disabled for this workspace (flag "+key+")")
}

func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ, subject string, data any) error {
	evt, err := events.New(tenantID, typ, subject, data)
	if err != nil {
		return err
	}
	return s.d.Bus.PublishTx(ctx, tx, evt)
}

func (s *service) audit(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, action, resource, id string, before, after any) error {
	tid := tenantID
	return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &tid, Action: action, Resource: resource, ResourceID: id,
		Before: before, After: after})
}

func (s *service) enqueue(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, j jobs.Job) error {
	tid := tenantID
	j.TenantID = &tid
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, j)
	return err
}

// savepoint runs fn in a SAVEPOINT of tx: on error the savepoint is rolled back so tx stays usable.
func savepoint(ctx context.Context, tx pgx.Tx, fn func(sp pgx.Tx) error) error {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	if ferr := fn(sp); ferr != nil {
		_ = sp.Rollback(ctx)
		return ferr
	}
	return sp.Commit(ctx)
}

// ---------------------------------------------------------------------------
// categories
// ---------------------------------------------------------------------------

// CategoryInput creates or edits a category.
type CategoryInput struct {
	ParentID *uuid.UUID `json:"parent_id,omitempty"`
	Code     string     `json:"code" ts:"!"`
	Name     string     `json:"name" ts:"!"`
	NameBN   string     `json:"name_bn,omitempty"`
}

func (s *service) ListCategories(ctx context.Context, tenantID uuid.UUID, includeArchived bool) ([]Category, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Category, error) {
		return s.st.listCategories(ctx, tx, includeArchived)
	})
}

func validateCategory(c Category) error {
	var fes []apperr.FieldError
	if !slugRe.MatchString(c.Code) {
		fes = append(fes, apperr.Field("code", "invalid", "code is a lower-case slug, e.g. winter-wear"))
	}
	if n := len([]rune(strings.TrimSpace(c.Name))); n < 1 || n > 120 {
		fes = append(fes, apperr.Field("name", "required", "name is required (max 120 characters)"))
	}
	if len([]rune(c.NameBN)) > 120 {
		fes = append(fes, apperr.Field("name_bn", "too_long", "max 120 characters"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid category", fes...)
	}
	return nil
}

func (s *service) CreateCategory(ctx context.Context, tenantID uuid.UUID, in CategoryInput) (Category, error) {
	now := s.now()
	c := Category{ID: newID(), ParentID: in.ParentID, Code: strings.ToLower(strings.TrimSpace(in.Code)),
		Name: strings.TrimSpace(in.Name), NameBN: strings.TrimSpace(in.NameBN), CreatedAt: now, UpdatedAt: now}
	if err := validateCategory(c); err != nil {
		return c, err
	}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if c.ParentID != nil {
			if _, err := s.st.getCategory(ctx, tx, *c.ParentID); err != nil {
				return err
			}
		}
		if err := s.st.insertCategory(ctx, tx, tenantID, c); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.category.created", "stock.category", c.ID.String(), nil, c)
	})
	return c, err
}

// CategoryPatch edits a category.
type CategoryPatch struct {
	ParentID    *uuid.UUID `json:"parent_id,omitempty"`
	ClearParent bool       `json:"clear_parent,omitempty"`
	Name        *string    `json:"name,omitempty"`
	NameBN      *string    `json:"name_bn,omitempty"`
	Archived    *bool      `json:"archived,omitempty"`
}

func (s *service) UpdateCategory(ctx context.Context, tenantID, id uuid.UUID, p CategoryPatch) (Category, error) {
	var c Category
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		before, err := s.st.getCategory(ctx, tx, id)
		if err != nil {
			return err
		}
		c = before
		if p.ClearParent {
			c.ParentID = nil
		} else if p.ParentID != nil {
			c.ParentID = p.ParentID
			parents, err := s.st.categoryParents(ctx, tx)
			if err != nil {
				return err
			}
			if _, ok := parents[*p.ParentID]; !ok {
				return apperr.NotFound("category", *p.ParentID)
			}
			if slices.Contains(categoryPath(parents, p.ParentID), id) {
				return apperr.Invalid("invalid category", apperr.Field("parent_id", "cycle", "a category cannot be nested under itself"))
			}
		}
		if !ptrEq(c.ParentID, before.ParentID) { // moves the category promotions its products take
			if err := checkWorkspacePricing(ctx, "the category tree"); err != nil {
				return err
			}
		}
		if p.Name != nil {
			c.Name = strings.TrimSpace(*p.Name)
		}
		if p.NameBN != nil {
			c.NameBN = strings.TrimSpace(*p.NameBN)
		}
		now := s.now()
		if p.Archived != nil {
			if *p.Archived && c.ArchivedAt == nil {
				c.ArchivedAt = &now
			} else if !*p.Archived {
				c.ArchivedAt = nil
			}
		}
		if err := validateCategory(c); err != nil {
			return err
		}
		c.UpdatedAt = now
		if err := s.st.updateCategory(ctx, tx, c); err != nil {
			return err
		}
		return s.audit(ctx, tx, tenantID, "stock.category.updated", "stock.category", c.ID.String(), before, c)
	})
	return c, err
}
