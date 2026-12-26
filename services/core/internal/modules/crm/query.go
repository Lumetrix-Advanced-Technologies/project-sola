package crm

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// ListContacts searches contacts: q matches a phone (any format, or ≥ 4
// digits of it), else name/email (ILIKE) or an exact tag; tags must all match.
// Merged tombstones never appear; archived contacts only with
// include_archived.
func (s *service) ListContacts(ctx context.Context, tenantID uuid.UUID, f contactFilter, after *contactCursor, limit int) ([]Contact, error) {
	if f.Lifecycle != "" && !f.Lifecycle.Valid() {
		return nil, apperr.Invalid("invalid filter", apperr.Field("lifecycle", "invalid", "lead, customer, vendor or blocked"))
	}
	if f.Kind != "" && !f.Kind.Valid() {
		return nil, apperr.Invalid("invalid filter", apperr.Field("kind", "invalid", "person or company"))
	}
	if f.Channel != "" && !contracts.Channel(f.Channel).Valid() {
		return nil, apperr.Invalid("invalid filter", apperr.Field("channel", "invalid", "unknown channel"))
	}
	tags, err := normalizeTags("tags", f.Tags)
	if err != nil {
		return nil, err
	}
	f.Tags = tags
	var out []Contact
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		a := &sqlArgs{}
		var err error
		out, err = s.st.listContacts(ctx, tx, searchConds(f, a), a, after, limit)
		return err
	})
	return out, err
}

// Tags lists the tags in use with their contact counts.
func (s *service) Tags(ctx context.Context, tenantID uuid.UUID, limit int) ([]TagCount, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]TagCount, error) {
		return s.st.tagCounts(ctx, tx, limit)
	})
}

// Summary is the CRM headline (GET /summary): console home cards.
type Summary struct {
	Contacts           int    `json:"contacts"`
	OpenDeals          int    `json:"open_deals"`
	OpenTasks          int    `json:"open_tasks"`
	PipelineValueMinor int64  `json:"pipeline_value_minor"` // open deals of the default pipeline
	WeightedValueMinor int64  `json:"weighted_value_minor"` // Σ value × stage probability
	Currency           string `json:"currency"`
}

// Summary returns headline numbers for the workspace.
func (s *service) Summary(ctx context.Context, tenantID uuid.UUID) (Summary, error) {
	cfg := s.settings(ctx, tenantID)
	out := Summary{Currency: cfg.DefaultCurrency}
	ps, err := s.ListPipelines(ctx, tenantID, false)
	if err != nil {
		return out, err
	}
	def := resolveDefaultPipeline(ps, cfg.DefaultPipeline)
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out.Contacts, out.OpenDeals, out.OpenTasks, err = s.st.healthCounts(ctx, tx)
		if err != nil || def == nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT coalesce(sum(d.value_minor), 0), coalesce(sum(d.value_minor * s.probability / 100), 0)
			FROM crm.deals d JOIN crm.stages s ON s.id = d.stage_id
			WHERE d.pipeline_id = $1 AND d.status = 'open' AND d.archived_at IS NULL AND d.currency = $2`,
			def.ID, cfg.DefaultCurrency).Scan(&out.PipelineValueMinor, &out.WeightedValueMinor)
	})
	return out, err
}
