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
