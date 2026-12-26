package crm

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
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
	out, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Pipeline, error) { return s.st.pipelines(ctx, tx, includeArchived) })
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
