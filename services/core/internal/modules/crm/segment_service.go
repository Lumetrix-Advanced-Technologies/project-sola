package crm

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// SegmentInput creates or replaces a segment.
type SegmentInput struct {
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Rules       SegmentRules `json:"rules"`
}

// SegmentPatch edits a segment (absent fields unchanged).
type SegmentPatch struct {
	Name        *string       `json:"name"`
	Description *string       `json:"description"`
	Rules       *SegmentRules `json:"rules"`
}

// SegmentPreview is the result of POST /segments/preview.
type SegmentPreview struct {
	Count  int            `json:"count"`
	Sample []ContactBrief `json:"sample"`
	Rules  SegmentRules   `json:"rules"` // normalised
}

// ContactBrief is a compact contact row (previews, members export).
type ContactBrief struct {
	ID             uuid.UUID `json:"id"`
	Name           string    `json:"name"`
	Phone          string    `json:"phone"`
	District       string    `json:"district"`
	Tags           []string  `json:"tags"`
	Lifecycle      Lifecycle `json:"lifecycle"`
	MarketingOptIn bool      `json:"marketing_opt_in"`
	LTVMinor       int64     `json:"ltv_minor"`
	Currency       string    `json:"currency"`
}

func briefOf(c Contact) ContactBrief {
	return ContactBrief{ID: c.ID, Name: c.Name, Phone: c.Phone, District: c.District, Tags: c.Tags, Lifecycle: c.Lifecycle,
		MarketingOptIn: c.MarketingOptIn, LTVMinor: c.Stats.LTVMinor, Currency: c.Stats.Currency}
}

const previewSample = 10

// segmentsEnabled enforces the crm.segments flag.
func (s *service) segmentsEnabled(ctx context.Context, tenantID uuid.UUID) error {
	if !s.d.Flags.Enabled(ctx, tenantID, FlagSegments) {
		return errFeatureDisabled.WithMessage("segments are switched off for this workspace (flag %s)", FlagSegments)
	}
	return nil
}

func validateSegment(in SegmentInput) (SegmentInput, error) {
	var fes []apperr.FieldError
	n, ok := cleanText(in.Name, 100)
	if n == "" || !ok {
		fes = append(fes, apperr.Field("name", "invalid", "1–100 characters"))
	}
	d, ok := cleanTextKeepLines(in.Description, 1000)
	if !ok {
		fes = append(fes, apperr.Field("description", "too_long", "at most 1000 characters"))
	}
	if len(fes) > 0 {
		return in, apperr.Invalid("invalid segment", fes...)
	}
	r, err := in.Rules.Normalize()
	if err != nil {
		return in, err
	}
	return SegmentInput{Name: n, Description: d, Rules: r}, nil
}

// countAndSample counts the members of rules and returns the newest few (dates are the workspace's days).
func (s *service) countAndSample(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, rules SegmentRules, sample int) (int, []Contact, error) {
	now, loc := s.now(), s.dayZone(db.WithTx(ctx, tx), tenantID)
	a := &sqlArgs{}
	where := compileRules(rules, now, loc, a)
	n, err := s.st.countContacts(ctx, tx, where, a)
	if err != nil || sample <= 0 {
		return n, nil, err
	}
	b := &sqlArgs{}
	rows, err := s.st.listContacts(ctx, tx, []string{compileRules(rules, now, loc, b)}, b, nil, sample)
	return n, rows, err
}

// ListSegments lists segments with live member counts.
func (s *service) ListSegments(ctx context.Context, tenantID uuid.UUID, withCounts bool) ([]Segment, error) {
	if err := s.segmentsEnabled(ctx, tenantID); err != nil {
		return nil, err
	}
	var out []Segment
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.segments(ctx, tx)
		if err != nil || !withCounts {
			return err
		}
		for i := range out {
			n, _, err := s.countAndSample(ctx, tx, tenantID, out[i].Rules, 0)
			if err != nil {
				return err
			}
			out[i].Count = &n
		}
		return nil
	})
	return out, err
}

// GetSegment returns a segment with its live member count.
func (s *service) GetSegment(ctx context.Context, tenantID, id uuid.UUID) (Segment, error) {
	if err := s.segmentsEnabled(ctx, tenantID); err != nil {
		return Segment{}, err
	}
	var out Segment
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.segmentByID(ctx, tx, id)
		if err != nil {
			return err
		}
		n, _, err := s.countAndSample(ctx, tx, tenantID, out.Rules, 0)
		out.Count = &n
		return err
	})
	return out, err
}

// createSegmentTx inserts a segment (409 segment_exists on a duplicate name).
func (s *service) createSegmentTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, in SegmentInput, by *uuid.UUID) (Segment, error) {
	taken, err := s.st.segmentNameTaken(ctx, tx, in.Name, uuid.Nil)
	if err != nil {
		return Segment{}, err
	}
	if taken {
		return Segment{}, apperr.Conflict("segment_exists", "a segment with this name already exists")
	}
	now := s.now()
	seg := Segment{ID: ids.New(), Name: in.Name, Description: in.Description, Rules: in.Rules, CreatedBy: by, CreatedAt: now, UpdatedAt: now}
	ok, err := s.st.insertSegment(ctx, tx, tenantID, seg)
	if err != nil {
		return Segment{}, err
	}
	if !ok {
		return Segment{}, apperr.Conflict("segment_exists", "a segment with this name already exists")
	}
	n, _, err := s.countAndSample(ctx, tx, tenantID, seg.Rules, 0)
	seg.Count = &n
	return seg, err
}

// CreateSegment saves a rule-based segment.
func (s *service) CreateSegment(ctx context.Context, tenantID uuid.UUID, in SegmentInput, by *uuid.UUID) (Segment, error) {
	if err := s.segmentsEnabled(ctx, tenantID); err != nil {
		return Segment{}, err
	}
	v, err := validateSegment(in)
	if err != nil {
		return Segment{}, err
	}
	var out Segment
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.createSegmentTx(ctx, tx, tenantID, v, by)
		return err
	})
	return out, err
}

// UpdateSegment edits a segment.
func (s *service) UpdateSegment(ctx context.Context, tenantID, id uuid.UUID, p SegmentPatch) (Segment, error) {
	if err := s.segmentsEnabled(ctx, tenantID); err != nil {
		return Segment{}, err
	}
	var out Segment
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.segmentByID(ctx, tx, id)
		if err != nil {
			return err
		}
		in := SegmentInput{Name: cur.Name, Description: cur.Description, Rules: cur.Rules}
		if p.Name != nil {
			in.Name = *p.Name
		}
		if p.Description != nil {
			in.Description = *p.Description
		}
		if p.Rules != nil {
			in.Rules = *p.Rules
		}
		v, err := validateSegment(in)
		if err != nil {
			return err
		}
		taken, err := s.st.segmentNameTaken(ctx, tx, v.Name, id)
		if err != nil {
			return err
		}
		if taken {
			return apperr.Conflict("segment_exists", "a segment with this name already exists")
		}
		cur.Name, cur.Description, cur.Rules = v.Name, v.Description, v.Rules
		now := s.now()
		if err := s.st.updateSegment(ctx, tx, cur, now); err != nil {
			return err
		}
		cur.UpdatedAt = now
		n, _, err := s.countAndSample(ctx, tx, tenantID, cur.Rules, 0)
		cur.Count = &n
		out = cur
		return err
	})
	return out, err
}

// DeleteSegment removes a segment (audited).
func (s *service) DeleteSegment(ctx context.Context, tenantID, id uuid.UUID) error {
	if err := s.segmentsEnabled(ctx, tenantID); err != nil {
		return err
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.segmentByID(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := s.st.deleteSegment(ctx, tx, id); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "crm.segment.deleted", Resource: "crm.segment", ResourceID: id.String(),
			Before: map[string]any{"name": cur.Name, "rules": cur.Rules}})
	})
}

// PreviewSegment counts the contacts matching rules (without saving).
func (s *service) PreviewSegment(ctx context.Context, tenantID uuid.UUID, rules SegmentRules) (SegmentPreview, error) {
	if err := s.segmentsEnabled(ctx, tenantID); err != nil {
		return SegmentPreview{}, err
	}
	r, err := rules.Normalize()
	if err != nil {
		return SegmentPreview{}, err
	}
	out := SegmentPreview{Rules: r, Sample: []ContactBrief{}}
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		n, rows, err := s.countAndSample(ctx, tx, tenantID, r, previewSample)
		out.Count = n
		for _, c := range rows {
			out.Sample = append(out.Sample, briefOf(c))
		}
		return err
	})
	return out, err
}

// SegmentMembers pages a segment's members (newest contacts first).
func (s *service) SegmentMembers(ctx context.Context, tenantID, id uuid.UUID, after *contactCursor, limit int) ([]Contact, error) {
	if err := s.segmentsEnabled(ctx, tenantID); err != nil {
		return nil, err
	}
	var out []Contact
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		seg, err := s.st.segmentByID(ctx, tx, id)
		if err != nil {
			return err
		}
		a := &sqlArgs{}
		where := compileRules(seg.Rules, s.now(), s.dayZone(db.WithTx(ctx, tx), tenantID), a)
		out, err = s.st.listContacts(ctx, tx, []string{where}, a, after, limit)
		return err
	})
	return out, err
}
