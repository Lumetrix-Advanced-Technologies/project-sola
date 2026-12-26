package crm

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
)

const (
	maxStages      = 20
	maxBoardPerCol = 200
)

// PipelineInput creates a pipeline (stages default to New → Qualified →
// Quoted → Negotiation → Won / Lost).
type PipelineInput struct {
	Name   string       `json:"name" ts:"!"`
	Stages []StageInput `json:"stages"`
}

// PipelinePatch renames / reorders a pipeline.
type PipelinePatch struct {
	Name     *string `json:"name"`
	Position *int    `json:"position"`
}

// StagePatch edits a stage.
type StagePatch struct {
	Name        *string `json:"name"`
	Probability *int    `json:"probability"`
	IsWon       *bool   `json:"is_won"`
	IsLost      *bool   `json:"is_lost"`
}

func validateStage(field string, in StageInput) (StageInput, []apperr.FieldError) {
	var fes []apperr.FieldError
	n, ok := cleanText(in.Name, 100)
	if n == "" || !ok {
		fes = append(fes, apperr.Field(field+".name", "invalid", "1–100 characters"))
	}
	in.Name = n
	if in.Probability < 0 || in.Probability > 100 {
		fes = append(fes, apperr.Field(field+".probability", "out_of_range", "0–100"))
	}
	if in.IsWon && in.IsLost {
		fes = append(fes, apperr.Field(field, "invalid", "a stage cannot be both won and lost"))
	}
	return in, fes
}

func validateStages(in []StageInput) ([]StageInput, error) {
	if len(in) == 0 {
		in = defaultStages
	}
	if len(in) > maxStages {
		return nil, apperr.Invalid("too many stages", apperr.Field("stages", "too_many", fmt.Sprintf("at most %d stages", maxStages)))
	}
	var fes []apperr.FieldError
	seen := map[string]bool{}
	open := 0
	out := make([]StageInput, 0, len(in))
	for i, st := range in {
		v, e := validateStage(fmt.Sprintf("stages[%d]", i), st)
		fes = append(fes, e...)
		if seen[strings.ToLower(v.Name)] {
			fes = append(fes, apperr.Field(fmt.Sprintf("stages[%d].name", i), "duplicate", "stage names must be unique"))
		}
		seen[strings.ToLower(v.Name)] = true
		if !v.IsWon && !v.IsLost {
			open++
		}
		out = append(out, v)
	}
	if open == 0 {
		fes = append(fes, apperr.Field("stages", "no_open_stage", "a pipeline needs at least one open stage"))
	}
	if len(fes) > 0 {
		return nil, apperr.Invalid("invalid stages", fes...)
	}
	return out, nil
}

// resolveDefaultPipeline picks the pipeline named (or identified) by the
// default_pipeline setting, else the first pipeline.
func resolveDefaultPipeline(ps []Pipeline, setting string) *Pipeline {
	setting = strings.TrimSpace(setting)
	if id, err := uuid.Parse(setting); err == nil {
		for i := range ps {
			if ps[i].ID == id && ps[i].ArchivedAt == nil {
				return &ps[i]
			}
		}
	}
	for i := range ps {
		if ps[i].ArchivedAt == nil && strings.EqualFold(ps[i].Name, setting) {
			return &ps[i]
		}
	}
	for i := range ps {
		if ps[i].ArchivedAt == nil {
			return &ps[i]
		}
	}
	return nil
}

func markDefault(ps []Pipeline, setting string) {
	if d := resolveDefaultPipeline(ps, setting); d != nil {
		for i := range ps {
			ps[i].IsDefault = ps[i].ID == d.ID
		}
	}
}

func (s *service) insertPipelineTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, name string, stages []StageInput, position int) (Pipeline, error) {
	now := s.now()
	p := Pipeline{ID: ids.New(), Name: name, Position: position, CreatedAt: now, UpdatedAt: now, Stages: []Stage{}}
	if err := s.st.insertPipeline(ctx, tx, tenantID, p); err != nil {
		if apperr.IsConflict(err) {
			return p, apperr.Conflict("pipeline_exists", "a pipeline with this name already exists")
		}
		return p, err
	}
	for i, in := range stages {
		st := Stage{ID: ids.New(), PipelineID: p.ID, Name: in.Name, Probability: in.Probability, Position: i, IsWon: in.IsWon,
			IsLost: in.IsLost, CreatedAt: now, UpdatedAt: now}
		if err := s.st.insertStage(ctx, tx, tenantID, st); err != nil {
			return p, err
		}
		p.Stages = append(p.Stages, st)
	}
	return p, nil
}

// ensureDefaultPipelineTx provisions the default pipeline when the tenant has
// none (lazy provisioning + tenant-created events + ops action).
func (s *service) ensureDefaultPipelineTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings) (Pipeline, bool, error) {
	if err := s.st.lockKey(ctx, tx, "crm:pipelines:"+tenantID.String()); err != nil {
		return Pipeline{}, false, err
	}
	ps, err := s.st.pipelines(ctx, tx, false)
	if err != nil {
		return Pipeline{}, false, err
	}
	if d := resolveDefaultPipeline(ps, cfg.DefaultPipeline); d != nil {
		return *d, false, nil
	}
	name := strings.TrimSpace(cfg.DefaultPipeline)
	if _, err := uuid.Parse(name); err == nil || name == "" {
		name = defaultPipelineNameFallbk
	}
	p, err := s.insertPipelineTx(ctx, tx, tenantID, name, defaultStages, 0)
	p.IsDefault = true
	return p, err == nil, err
}

// EnsureDefaultPipeline is the ops action / tenant-provisioning entry point.
func (s *service) EnsureDefaultPipeline(ctx context.Context, tenantID uuid.UUID) (Pipeline, bool, error) {
	cfg := s.settings(ctx, tenantID)
	var p Pipeline
	var created bool
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		p, created, err = s.ensureDefaultPipelineTx(ctx, tx, tenantID, cfg)
		return err
	})
	return p, created, err
}

// ListPipelines lists active pipelines with stages, provisioning the default
// pipeline on first use.
func (s *service) ListPipelines(ctx context.Context, tenantID uuid.UUID, includeArchived bool) ([]Pipeline, error) {
	cfg := s.settings(ctx, tenantID)
	var out []Pipeline
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.pipelines(ctx, tx, includeArchived)
		return err
	})
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		if _, _, err := s.EnsureDefaultPipeline(ctx, tenantID); err != nil {
			return nil, err
		}
		return s.ListPipelines(ctx, tenantID, includeArchived)
	}
	markDefault(out, cfg.DefaultPipeline)
	return out, nil
}

// GetPipeline returns one pipeline with its stages.
func (s *service) GetPipeline(ctx context.Context, tenantID, id uuid.UUID) (Pipeline, error) {
	cfg := s.settings(ctx, tenantID)
	var p Pipeline
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		ps, err := s.st.pipelines(ctx, tx, true)
		if err != nil {
			return err
		}
		markDefault(ps, cfg.DefaultPipeline)
		for _, x := range ps {
			if x.ID == id {
				p = x
				return nil
			}
		}
		return errPipelineNotFound.WithMessage("pipeline %s not found", id)
	})
	return p, err
}

// CreatePipeline creates a pipeline with stages.
func (s *service) CreatePipeline(ctx context.Context, tenantID uuid.UUID, in PipelineInput) (Pipeline, error) {
	name, ok := cleanText(in.Name, 100)
	if name == "" || !ok {
		return Pipeline{}, apperr.Invalid("invalid pipeline", apperr.Field("name", "invalid", "1–100 characters"))
	}
	stages, err := validateStages(in.Stages)
	if err != nil {
		return Pipeline{}, err
	}
	var p Pipeline
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		ps, err := s.st.pipelines(ctx, tx, false)
		if err != nil {
			return err
		}
		for _, x := range ps {
			if strings.EqualFold(x.Name, name) {
				return apperr.Conflict("pipeline_exists", "a pipeline with this name already exists")
			}
		}
		p, err = s.insertPipelineTx(ctx, tx, tenantID, name, stages, len(ps))
		return err
	})
	return p, err
}

// UpdatePipeline renames or repositions a pipeline.
func (s *service) UpdatePipeline(ctx context.Context, tenantID, id uuid.UUID, in PipelinePatch) (Pipeline, error) {
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, err := s.st.pipelineByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if in.Name != nil {
			n, ok := cleanText(*in.Name, 100)
			if n == "" || !ok {
				return apperr.Invalid("invalid pipeline", apperr.Field("name", "invalid", "1–100 characters"))
			}
			p.Name = n
		}
		if in.Position != nil {
			p.Position = *in.Position
		}
		err = s.st.updatePipeline(ctx, tx, p, s.now())
		if apperr.IsConflict(err) {
			return apperr.Conflict("pipeline_exists", "a pipeline with this name already exists")
		}
		return err
	})
	if err != nil {
		return Pipeline{}, err
	}
	return s.GetPipeline(ctx, tenantID, id)
}

// ArchivePipeline archives a pipeline without open deals (never the last one).
func (s *service) ArchivePipeline(ctx context.Context, tenantID, id uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, err := s.st.pipelineByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if p.ArchivedAt != nil {
			return nil
		}
		n, err := s.st.countDeals(ctx, tx, "pipeline_id", id, true)
		if err != nil {
			return err
		}
		if n > 0 {
			return apperr.Conflict("pipeline_has_open_deals", fmt.Sprintf("%d open deals are in this pipeline; move or close them first", n)).WithMeta("open_deals", n)
		}
		ps, err := s.st.pipelines(ctx, tx, false)
		if err != nil {
			return err
		}
		if len(ps) <= 1 {
			return apperr.Conflict("last_pipeline", "the workspace needs at least one pipeline")
		}
		now := s.now()
		p.ArchivedAt = &now
		if err := s.st.updatePipeline(ctx, tx, p, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "crm.pipeline.archived", Resource: "crm.pipeline", ResourceID: id.String(),
			Before: map[string]any{"name": p.Name}})
	})
}

// AddStage appends (or inserts at position) a stage.
func (s *service) AddStage(ctx context.Context, tenantID, pipelineID uuid.UUID, in StageInput, position *int) (Stage, error) {
	v, fes := validateStage("stage", in)
	if len(fes) > 0 {
		return Stage{}, apperr.Invalid("invalid stage", fes...)
	}
	var out Stage
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, err := s.st.pipelineByID(ctx, tx, pipelineID)
		if err != nil {
			return err
		}
		if p.ArchivedAt != nil {
			return apperr.Unprocessable("pipeline_archived", "the pipeline is archived")
		}
		if len(p.Stages) >= maxStages {
			return apperr.Unprocessable("too_many_stages", fmt.Sprintf("at most %d stages", maxStages))
		}
		for _, st := range p.Stages {
			if strings.EqualFold(st.Name, v.Name) {
				return apperr.Conflict("stage_exists", "a stage with this name already exists in the pipeline")
			}
		}
		now := s.now()
		pos := len(p.Stages)
		if position != nil && *position >= 0 && *position < pos {
			pos = *position
		}
		out = Stage{ID: ids.New(), PipelineID: pipelineID, Name: v.Name, Probability: v.Probability, Position: pos, IsWon: v.IsWon,
			IsLost: v.IsLost, CreatedAt: now, UpdatedAt: now}
		// shift later stages
		for _, st := range p.Stages {
			if st.Position >= pos {
				if err := s.st.setStagePosition(ctx, tx, st.ID, st.Position+1, now); err != nil {
					return err
				}
			}
		}
		return s.st.insertStage(ctx, tx, tenantID, out)
	})
	return out, err
}

// UpdateStage edits a stage. Won/lost flags cannot change while deals sit in
// the stage (their status would silently become wrong).
func (s *service) UpdateStage(ctx context.Context, tenantID, id uuid.UUID, in StagePatch) (Stage, error) {
	var out Stage
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		st, err := s.st.stageByID(ctx, tx, id)
		if err != nil {
			return err
		}
		next := StageInput{Name: st.Name, Probability: st.Probability, IsWon: st.IsWon, IsLost: st.IsLost}
		if in.Name != nil {
			next.Name = *in.Name
		}
		if in.Probability != nil {
			next.Probability = *in.Probability
		}
		if in.IsWon != nil {
			next.IsWon = *in.IsWon
		}
		if in.IsLost != nil {
			next.IsLost = *in.IsLost
		}
		v, fes := validateStage("stage", next)
		if len(fes) > 0 {
			return apperr.Invalid("invalid stage", fes...)
		}
		if v.IsWon != st.IsWon || v.IsLost != st.IsLost {
			n, err := s.st.countDeals(ctx, tx, "stage_id", id, false)
			if err != nil {
				return err
			}
			if n > 0 {
				return apperr.Conflict("stage_has_deals", "move the deals out of this stage before changing its won/lost flag")
			}
		}
		st.Name, st.Probability, st.IsWon, st.IsLost = v.Name, v.Probability, v.IsWon, v.IsLost
		if err := s.st.updateStage(ctx, tx, st, s.now()); err != nil {
			if apperr.IsConflict(err) {
				return apperr.Conflict("stage_exists", "a stage with this name already exists in the pipeline")
			}
			return err
		}
		out = st
		return nil
	})
	return out, err
}

// DeleteStage archives a stage; deals in it must be moved first or via
// moveTo (a stage of the same pipeline and the same open/won/lost kind).
func (s *service) DeleteStage(ctx context.Context, tenantID, id uuid.UUID, moveTo *uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		st, err := s.st.stageByID(ctx, tx, id)
		if err != nil {
			return err
		}
		p, err := s.st.pipelineByID(ctx, tx, st.PipelineID)
		if err != nil {
			return err
		}
		open := 0
		for _, x := range p.Stages {
			if !x.IsWon && !x.IsLost && x.ID != id {
				open++
			}
		}
		if open == 0 {
			return apperr.Conflict("last_open_stage", "a pipeline needs at least one open stage")
		}
		now := s.now()
		n, err := s.st.countDeals(ctx, tx, "stage_id", id, false)
		if err != nil {
			return err
		}
		if n > 0 {
			if moveTo == nil {
				return apperr.Conflict("stage_has_deals", fmt.Sprintf("%d deals are in this stage; pass move_to", n)).WithMeta("deals", n)
			}
			target, err := s.st.stageByID(ctx, tx, *moveTo)
			if err != nil {
				return err
			}
			if target.ID == id || target.PipelineID != st.PipelineID || target.IsWon != st.IsWon || target.IsLost != st.IsLost {
				return apperr.Unprocessable("invalid_move_target", "move_to must be another stage of the same pipeline with the same won/lost kind")
			}
			if _, err := s.st.moveDealsToStage(ctx, tx, id, target, now); err != nil {
				return err
			}
		}
		if err := s.st.archiveStage(ctx, tx, id, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "crm.stage.deleted", Resource: "crm.stage", ResourceID: id.String(),
			Before: map[string]any{"name": st.Name, "pipeline_id": st.PipelineID, "deals_moved": n}})
	})
}

// ReorderStages sets stage positions from the given order (a permutation of
// the pipeline's active stages).
func (s *service) ReorderStages(ctx context.Context, tenantID, pipelineID uuid.UUID, order []uuid.UUID) (Pipeline, error) {
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		p, err := s.st.pipelineByID(ctx, tx, pipelineID)
		if err != nil {
			return err
		}
		if len(order) != len(p.Stages) {
			return apperr.Invalid("invalid order", apperr.Field("stage_ids", "mismatch", "list every active stage exactly once"))
		}
		known := map[uuid.UUID]bool{}
		for _, st := range p.Stages {
			known[st.ID] = true
		}
		now := s.now()
		for i, id := range order {
			if !known[id] {
				return apperr.Invalid("invalid order", apperr.Field(fmt.Sprintf("stage_ids[%d]", i), "unknown", "not a stage of this pipeline (or listed twice)"))
			}
			delete(known, id)
			if err := s.st.setStagePosition(ctx, tx, id, i, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Pipeline{}, err
	}
	return s.GetPipeline(ctx, tenantID, pipelineID)
}

// ---------------------------------------------------------------------------
// deals
// ---------------------------------------------------------------------------

// DealInput creates a deal. Without stage_id the deal starts in the first
// open stage of pipeline_id (default: the default pipeline).
type DealInput struct {
	ContactID     uuid.UUID  `json:"contact_id" ts:"!"`
	Title         string     `json:"title" ts:"!"`
	ValueMinor    int64      `json:"value_minor"`
	Currency      string     `json:"currency"`
	PipelineID    *uuid.UUID `json:"pipeline_id"`
	StageID       *uuid.UUID `json:"stage_id"`
	ExpectedClose *string    `json:"expected_close" ts:"null"`
	OwnerUserID   *uuid.UUID `json:"owner_user_id" ts:"null"`
	Source        DealSource `json:"source"`
	Notes         string     `json:"notes"`
	sourceRef     string
}

// DealPatch edits deal fields (stage changes go through MoveDeal).
type DealPatch struct {
	Title         *string             `json:"title"`
	ValueMinor    *int64              `json:"value_minor"`
	Currency      *string             `json:"currency"`
	ExpectedClose Optional[string]    `json:"expected_close"`
	OwnerUserID   Optional[uuid.UUID] `json:"owner_user_id"`
	ContactID     *uuid.UUID          `json:"contact_id"`
	Source        *DealSource         `json:"source"`
	Notes         *string             `json:"notes"`
	Version       *int                `json:"version"`
}

// MoveInput moves a deal to a stage (kanban drag).
type MoveInput struct {
	StageID    uuid.UUID `json:"stage_id" ts:"!"`
	LostReason string    `json:"lost_reason"`
	Version    *int      `json:"version"`
}

type dealEventData struct {
	DealID     uuid.UUID  `json:"deal_id"`
	ContactID  uuid.UUID  `json:"contact_id"`
	PipelineID uuid.UUID  `json:"pipeline_id"`
	StageID    uuid.UUID  `json:"stage_id"`
	FromStage  *uuid.UUID `json:"from_stage,omitempty"`
	ToStage    *uuid.UUID `json:"to_stage,omitempty"`
	Status     DealStatus `json:"status"`
	ValueMinor int64      `json:"value_minor"`
	Currency   string     `json:"currency"`
}

func validCurrency(c string) (string, bool) {
	c = strings.ToUpper(strings.TrimSpace(c))
	if len(c) != 3 {
		return c, false
	}
	for _, r := range c {
		if r < 'A' || r > 'Z' {
			return c, false
		}
	}
	return c, true
}

func validDate(s string) bool {
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

func validSource(src DealSource) (DealSource, error) {
	var fes []apperr.FieldError
	clean := func(f, v string) string {
		v, ok := cleanText(v, 200)
		if !ok {
			fes = append(fes, apperr.Field("source."+f, "too_long", "at most 200 characters"))
		}
		return v
	}
	src.Kind = strings.ToLower(clean("kind", src.Kind))
	switch src.Kind {
	case "", "manual", "conversation", "ad", "campaign", "live", "referral", "import":
	default:
		fes = append(fes, apperr.Field("source.kind", "invalid", "manual, conversation, ad, campaign, live, referral or import"))
	}
	src.Channel = clean("channel", src.Channel)
	src.ConversationID = clean("conversation_id", src.ConversationID)
	src.AdID = clean("ad_id", src.AdID)
	src.CampaignID = clean("campaign_id", src.CampaignID)
	if len(fes) > 0 {
		return src, apperr.Invalid("invalid source", fes...)
	}
	return src, nil
}

// firstOpenStage returns the lowest-position open stage.
func firstOpenStage(p Pipeline) (Stage, bool) {
	for _, st := range p.Stages {
		if !st.IsWon && !st.IsLost {
			return st, true
		}
	}
	return Stage{}, false
}

func (s *service) decorateDeal(d *Deal, cfg Settings, now time.Time) {
	d.IsStale = d.Status == DealOpen && d.ArchivedAt == nil && now.After(d.staleAt(cfg.StaleDealDays))
}

// createDealTx creates a deal inside tx. With in.sourceRef set, an existing
// deal with that ref is returned instead (created=false).
func (s *service) createDealTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, in DealInput, cfg Settings) (Deal, bool, error) {
	var fes []apperr.FieldError
	title, ok := cleanText(in.Title, 200)
	if title == "" || !ok {
		fes = append(fes, apperr.Field("title", "invalid", "1–200 characters"))
	}
	if in.ValueMinor < 0 {
		fes = append(fes, apperr.Field("value_minor", "out_of_range", "must be ≥ 0"))
	}
	cur := cfg.DefaultCurrency
	if in.Currency != "" {
		c, ok := validCurrency(in.Currency)
		if !ok {
			fes = append(fes, apperr.Field("currency", "invalid", "ISO 4217 code, e.g. BDT"))
		}
		cur = c
	}
	if in.ExpectedClose != nil && *in.ExpectedClose != "" && !validDate(*in.ExpectedClose) {
		fes = append(fes, apperr.Field("expected_close", "invalid_date", "use YYYY-MM-DD"))
	}
	if in.ContactID == uuid.Nil {
		fes = append(fes, apperr.Field("contact_id", "required", "contact_id is required"))
	}
	notes, ok := cleanTextKeepLines(in.Notes, 10000)
	if !ok {
		fes = append(fes, apperr.Field("notes", "too_long", "at most 10000 characters"))
	}
	if len(fes) > 0 {
		return Deal{}, false, apperr.Invalid("invalid deal", fes...)
	}
	src, err := validSource(in.Source)
	if err != nil {
		return Deal{}, false, err
	}
	if in.sourceRef != "" {
		if d, err := s.st.dealBySourceRef(ctx, tx, in.sourceRef); err == nil {
			return d, false, nil
		} else if !apperr.IsNotFound(err) {
			return Deal{}, false, err
		}
	}
	cid, err := s.st.resolveContactID(ctx, tx, in.ContactID)
	if err != nil {
		return Deal{}, false, apperr.Invalid("invalid deal", apperr.Field("contact_id", "not_found", "unknown contact"))
	}
	c, err := s.st.contactByID(ctx, tx, cid, false)
	if err != nil {
		return Deal{}, false, err
	}
	if c.AnonymizedAt != nil {
		return Deal{}, false, errContactInactive
	}
	var stage Stage
	switch {
	case in.StageID != nil:
		stage, err = s.st.stageByID(ctx, tx, *in.StageID)
		if err != nil {
			return Deal{}, false, apperr.Invalid("invalid deal", apperr.Field("stage_id", "not_found", "unknown stage"))
		}
		if in.PipelineID != nil && *in.PipelineID != stage.PipelineID {
			return Deal{}, false, apperr.Invalid("invalid deal", apperr.Field("stage_id", "mismatch", "the stage belongs to another pipeline"))
		}
	default:
		var p Pipeline
		if in.PipelineID != nil {
			p, err = s.st.pipelineByID(ctx, tx, *in.PipelineID)
			if err != nil {
				return Deal{}, false, apperr.Invalid("invalid deal", apperr.Field("pipeline_id", "not_found", "unknown pipeline"))
			}
			if p.ArchivedAt != nil {
				return Deal{}, false, apperr.Unprocessable("pipeline_archived", "the pipeline is archived")
			}
		} else {
			p, _, err = s.ensureDefaultPipelineTx(ctx, tx, tenantID, cfg)
			if err != nil {
				return Deal{}, false, err
			}
		}
		var ok bool
		stage, ok = firstOpenStage(p)
		if !ok {
			return Deal{}, false, apperr.Unprocessable("no_open_stage", "the pipeline has no open stage")
		}
	}
	now := s.now()
	d := Deal{ID: ids.New(), ContactID: cid, PipelineID: stage.PipelineID, StageID: stage.ID, StageName: stage.Name,
		Probability: stage.Probability, Title: title, ValueMinor: in.ValueMinor, Currency: cur, ExpectedClose: in.ExpectedClose,
		OwnerUserID: in.OwnerUserID, Source: src, SourceRef: in.sourceRef, Status: statusForStage(stage), Notes: notes,
		StageEnteredAt: now, Version: 1, CreatedAt: now, UpdatedAt: now,
		Contact: &ContactRef{ID: cid, Name: c.Name, Phone: c.Phone}}
	if d.ExpectedClose != nil && *d.ExpectedClose == "" {
		d.ExpectedClose = nil
	}
	if d.Status != DealOpen {
		d.ClosedAt = &now
	}
	inserted, err := s.st.insertDeal(ctx, tx, tenantID, d)
	if err != nil {
		return Deal{}, false, err
	}
	if !inserted { // concurrent automated creation with the same source ref
		d, err = s.st.dealBySourceRef(ctx, tx, in.sourceRef)
		return d, false, err
	}
	if err := s.st.insertStageHistory(ctx, tx, tenantID, ids.New(), d.ID, nil, stage.ID, actorString(ctx), now); err != nil {
		return Deal{}, false, err
	}
	evt, err := s.publish(ctx, tx, tenantID, EventDealCreated, d.ID.String(), dealEventData{DealID: d.ID, ContactID: cid,
		PipelineID: d.PipelineID, StageID: d.StageID, Status: d.Status, ValueMinor: d.ValueMinor, Currency: d.Currency})
	if err != nil {
		return Deal{}, false, err
	}
	if err := s.timeline(ctx, tx, tenantID, cid, "deal.created", "Deal created: "+d.Title+" ("+money.New(d.ValueMinor, d.Currency).Format()+")",
		map[string]any{"deal_id": d.ID, "stage": stage.Name, "value_minor": d.ValueMinor, "currency": d.Currency}, now,
		evt.ID.String()+":deal.created"); err != nil {
		return Deal{}, false, err
	}
	if err := s.scheduleStaleCheck(ctx, tx, d, cfg); err != nil {
		return Deal{}, false, err
	}
	s.decorateDeal(&d, cfg, now)
	return d, true, nil
}

// CreateDeal creates a deal.
func (s *service) CreateDeal(ctx context.Context, tenantID uuid.UUID, in DealInput) (Deal, error) {
	cfg := s.settings(ctx, tenantID)
	var d Deal
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		d, _, err = s.createDealTx(ctx, tx, tenantID, in, cfg)
		return err
	})
	return d, err
}

// GetDeal returns one deal.
func (s *service) GetDeal(ctx context.Context, tenantID, id uuid.UUID) (Deal, error) {
	cfg := s.settings(ctx, tenantID)
	var d Deal
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		d, err = s.st.dealByID(ctx, tx, id, false)
		return err
	})
	s.decorateDeal(&d, cfg, s.now())
	return d, err
}

// ListDeals pages deals (newest first).
func (s *service) ListDeals(ctx context.Context, tenantID uuid.UUID, f dealFilter, after *dealCursor, limit int) ([]Deal, error) {
	cfg := s.settings(ctx, tenantID)
	var out []Deal
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listDeals(ctx, tx, f, after, limit)
		return err
	})
	now := s.now()
	for i := range out {
		s.decorateDeal(&out[i], cfg, now)
	}
	return out, err
}

// UpdateDeal edits deal fields.
func (s *service) UpdateDeal(ctx context.Context, tenantID, id uuid.UUID, p DealPatch) (Deal, error) {
	cfg := s.settings(ctx, tenantID)
	var out Deal
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		d, err := s.st.dealByID(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if p.Version != nil && *p.Version != d.Version {
			return errVersionConflict.WithMeta("current_version", d.Version)
		}
		var fes []apperr.FieldError
		if p.Title != nil {
			t, ok := cleanText(*p.Title, 200)
			if t == "" || !ok {
				fes = append(fes, apperr.Field("title", "invalid", "1–200 characters"))
			}
			d.Title = t
		}
		if p.ValueMinor != nil {
			if *p.ValueMinor < 0 {
				fes = append(fes, apperr.Field("value_minor", "out_of_range", "must be ≥ 0"))
			}
			d.ValueMinor = *p.ValueMinor
		}
		if p.Currency != nil {
			c, ok := validCurrency(*p.Currency)
			if !ok {
				fes = append(fes, apperr.Field("currency", "invalid", "ISO 4217 code, e.g. BDT"))
			}
			d.Currency = c
		}
		if p.ExpectedClose.Set {
			if p.ExpectedClose.Value == nil || *p.ExpectedClose.Value == "" {
				d.ExpectedClose = nil
			} else if !validDate(*p.ExpectedClose.Value) {
				fes = append(fes, apperr.Field("expected_close", "invalid_date", "use YYYY-MM-DD"))
			} else {
				d.ExpectedClose = p.ExpectedClose.Value
			}
		}
		if p.OwnerUserID.Set {
			d.OwnerUserID = p.OwnerUserID.Value
		}
		if p.Notes != nil {
			n, ok := cleanTextKeepLines(*p.Notes, 10000)
			if !ok {
				fes = append(fes, apperr.Field("notes", "too_long", "at most 10000 characters"))
			}
			d.Notes = n
		}
		if len(fes) > 0 {
			return apperr.Invalid("invalid deal", fes...)
		}
		if p.Source != nil {
			src, err := validSource(*p.Source)
			if err != nil {
				return err
			}
			d.Source = src
		}
		if p.ContactID != nil && *p.ContactID != d.ContactID {
			cid, err := s.st.resolveContactID(ctx, tx, *p.ContactID)
			if err != nil {
				return apperr.Invalid("invalid deal", apperr.Field("contact_id", "not_found", "unknown contact"))
			}
			c, err := s.st.contactByID(ctx, tx, cid, false)
			if err != nil {
				return err
			}
			if !c.Active() {
				return errContactInactive
			}
			d.ContactID = cid
			d.Contact = &ContactRef{ID: cid, Name: c.Name, Phone: c.Phone}
		}
		v, err := s.st.updateDeal(ctx, tx, d, s.now())
		if err != nil {
			return err
		}
		d.Version = v
		out = d
		return nil
	})
	s.decorateDeal(&out, cfg, s.now())
	return out, err
}

// MoveDeal moves a deal to a stage (any pipeline). Entering a won/lost stage
// closes the deal (crm.deal.won / crm.deal.lost); leaving one reopens it.
func (s *service) MoveDeal(ctx context.Context, tenantID, id uuid.UUID, in MoveInput) (Deal, error) {
	cfg := s.settings(ctx, tenantID)
	var out Deal
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		d, err := s.st.dealByID(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if d.ArchivedAt != nil {
			return apperr.Unprocessable("deal_archived", "the deal is archived")
		}
		if in.Version != nil && *in.Version != d.Version {
			return errVersionConflict.WithMeta("current_version", d.Version)
		}
		target, err := s.st.stageByID(ctx, tx, in.StageID)
		if err != nil {
			return apperr.Invalid("invalid move", apperr.Field("stage_id", "not_found", "unknown stage"))
		}
		reason, ok := cleanText(in.LostReason, 500)
		if !ok {
			return apperr.Invalid("invalid move", apperr.Field("lost_reason", "too_long", "at most 500 characters"))
		}
		if target.ID == d.StageID {
			if target.IsLost && reason != "" && reason != d.LostReason {
				d.LostReason = reason
				v, err := s.st.updateDeal(ctx, tx, d, s.now())
				d.Version = v
				out = d
				return err
			}
			out = d
			return nil
		}
		status := statusForStage(target)
		if status == DealLost && reason == "" && cfg.RequireLostReason {
			return apperr.Unprocessable("lost_reason_required", "a lost reason is required (require_lost_reason)")
		}
		now := s.now()
		from := d.StageID
		prevStatus := d.Status
		d.StageID, d.PipelineID, d.StageName, d.Probability = target.ID, target.PipelineID, target.Name, target.Probability
		d.Status, d.StageEnteredAt = status, now
		switch status {
		case DealOpen:
			d.ClosedAt, d.LostReason = nil, ""
		case DealWon:
			d.LostReason = ""
			if prevStatus != DealWon || d.ClosedAt == nil {
				d.ClosedAt = &now
			}
		case DealLost:
			d.LostReason = reason
			if prevStatus != DealLost || d.ClosedAt == nil {
				d.ClosedAt = &now
			}
		}
		v, err := s.st.updateDeal(ctx, tx, d, now)
		if err != nil {
			return err
		}
		d.Version = v
		if err := s.st.insertStageHistory(ctx, tx, tenantID, ids.New(), d.ID, &from, target.ID, actorString(ctx), now); err != nil {
			return err
		}
		data := dealEventData{DealID: d.ID, ContactID: d.ContactID, PipelineID: d.PipelineID, StageID: d.StageID, FromStage: &from,
			ToStage: &target.ID, Status: d.Status, ValueMinor: d.ValueMinor, Currency: d.Currency}
		evt, err := s.publish(ctx, tx, tenantID, EventDealStageChanged, d.ID.String(), data)
		if err != nil {
			return err
		}
		kind, summary := "deal.stage_changed", "Deal "+d.Title+" moved to "+target.Name
		if status != prevStatus {
			switch status {
			case DealWon:
				if _, err := s.publish(ctx, tx, tenantID, EventDealWon, d.ID.String(), data); err != nil {
					return err
				}
				kind, summary = "deal.won", "Deal won: "+d.Title+" ("+money.New(d.ValueMinor, d.Currency).Format()+")"
			case DealLost:
				if _, err := s.publish(ctx, tx, tenantID, EventDealLost, d.ID.String(), data); err != nil {
					return err
				}
				kind, summary = "deal.lost", "Deal lost: "+d.Title
			}
		}
		if err := s.timeline(ctx, tx, tenantID, d.ContactID, kind, summary,
			map[string]any{"deal_id": d.ID, "from_stage": from, "to_stage": target.ID, "stage": target.Name, "status": d.Status},
			now, evt.ID.String()+":"+kind); err != nil {
			return err
		}
		if err := s.scheduleStaleCheck(ctx, tx, d, cfg); err != nil {
			return err
		}
		s.dealMoves.WithLabelValues(string(d.Status)).Inc()
		out = d
		return nil
	})
	s.decorateDeal(&out, cfg, s.now())
	return out, err
}

// ArchiveDeal soft-deletes a deal.
func (s *service) ArchiveDeal(ctx context.Context, tenantID, id uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		d, err := s.st.dealByID(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if d.ArchivedAt != nil {
			return nil
		}
		now := s.now()
		d.ArchivedAt = &now
		if _, err := s.st.updateDeal(ctx, tx, d, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "crm.deal.archived", Resource: "crm.deal", ResourceID: id.String(),
			Before: map[string]any{"title": d.Title, "status": d.Status}})
	})
}

// Board returns the kanban for a pipeline (perStage deals per column).
func (s *service) Board(ctx context.Context, tenantID, pipelineID uuid.UUID, perStage int) (Board, error) {
	if perStage <= 0 || perStage > maxBoardPerCol {
		perStage = 50
	}
	cfg := s.settings(ctx, tenantID)
	p, err := s.GetPipeline(ctx, tenantID, pipelineID)
	if err != nil {
		return Board{}, err
	}
	b := Board{Pipeline: p, Columns: []BoardColumn{}, Currency: cfg.DefaultCurrency}
	now := s.now()
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		totals, err := s.st.stageTotals(ctx, tx, pipelineID)
		if err != nil {
			return err
		}
		for _, st := range p.Stages {
			deals, err := s.st.boardDeals(ctx, tx, st.ID, perStage+1)
			if err != nil {
				return err
			}
			col := BoardColumn{Stage: st, Deals: deals}
			if len(deals) > perStage {
				col.Deals, col.Truncated = deals[:perStage], true
			}
			for i := range col.Deals {
				s.decorateDeal(&col.Deals[i], cfg, now)
			}
			t := totals[st.ID]
			col.Count, col.ValueMinor = int(t[0]), t[1]
			col.WeightedValueMinor = t[1] * int64(st.Probability) / 100
			b.Columns = append(b.Columns, col)
		}
		return nil
	})
	return b, err
}

// ---------------------------------------------------------------------------
// stale deal automation (job crm.deal_stale_check)
// ---------------------------------------------------------------------------

type staleJob struct {
	DealID uuid.UUID `json:"deal_id"`
}

// scheduleStaleCheck enqueues a check for when d would become stale. The
// unique key includes the due time so every stage move/activity schedules its
// own check; superseded checks find the deal fresh and do nothing.
func (s *service) scheduleStaleCheck(ctx context.Context, tx pgx.Tx, d Deal, cfg Settings) error {
	if d.Status != DealOpen || d.ArchivedAt != nil {
		return nil
	}
	at := d.staleAt(cfg.StaleDealDays)
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: jobStaleDeal, RunAt: at, Payload: jobs.MustJSON(staleJob{DealID: d.ID}),
		UniqueKey: fmt.Sprintf("crm:stale:%s:%d", d.ID, at.Unix())})
	return err
}

// staleCheck creates one follow-up task for the deal owner when an open deal
// has had no stage move or activity for stale_deal_days (flag
// crm.deal_automation). Idempotent via the task's source_ref.
func (s *service) staleCheck(ctx context.Context, j jobs.Job) error {
	var p staleJob
	if err := j.Decode(&p); err != nil || p.DealID == uuid.Nil || j.TenantID == nil {
		return jobs.Permanent(fmt.Errorf("crm: bad stale job payload: %v", err))
	}
	tenantID := *j.TenantID
	cfg := s.settings(ctx, tenantID)
	automate := s.d.Flags.Enabled(ctx, tenantID, FlagDealAutomation)
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		d, err := s.st.dealByID(ctx, tx, p.DealID, true)
		if apperr.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.Status != DealOpen || d.ArchivedAt != nil {
			return nil
		}
		now := s.now()
		if now.Before(d.staleAt(cfg.StaleDealDays)) {
			return s.scheduleStaleCheck(ctx, tx, d, cfg) // threshold raised or deal touched since
		}
		if !automate {
			return nil
		}
		ref := fmt.Sprintf("stale:%s:%d", d.ID, d.lastTouch().Unix())
		due := now
		task := Activity{ID: ids.New(), Type: ActivityTask, Subject: truncate("Follow up stale deal: "+d.Title, 200),
			Body: fmt.Sprintf("No stage move or activity for %d days.", cfg.StaleDealDays), DueAt: &due, ContactID: &d.ContactID,
			DealID: &d.ID, UserID: d.OwnerUserID, SourceRef: ref, CreatedAt: now, UpdatedAt: now}
		inserted, err := s.st.insertActivity(ctx, tx, tenantID, task)
		if err != nil || !inserted {
			return err
		}
		return s.timeline(ctx, tx, tenantID, d.ContactID, "deal.stale", "Deal "+d.Title+" is stale; follow-up task created",
			map[string]any{"deal_id": d.ID, "task_id": task.ID, "stale_days": cfg.StaleDealDays}, now, ref)
	})
}
