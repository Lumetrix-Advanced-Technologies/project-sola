// Package incidents stores operational incidents (platform.incidents) for the
// ops control plane. Codes are INC-NNNN from a sequence and match the
// blameless reports in kb/logbook/incidents/INC-NNNN-slug.md.
package incidents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// IncidentStatus is one of the constants below.
type IncidentStatus = string

// IncidentSeverity is one of the severities and statuses below.
type IncidentSeverity = string

// Severities and statuses.
const (
	Sev1 IncidentSeverity = "sev1"
	Sev2 IncidentSeverity = "sev2"
	Sev3 IncidentSeverity = "sev3"
	Sev4 IncidentSeverity = "sev4"

	StatusInvestigating IncidentStatus = "investigating"
	StatusIdentified    IncidentStatus = "identified"
	StatusMonitoring    IncidentStatus = "monitoring"
	StatusResolved      IncidentStatus = "resolved"
)

// TimelineEntry is one dated note on an incident.
type TimelineEntry struct {
	At     time.Time `json:"at"`
	Author string    `json:"author"`
	Status string    `json:"status,omitempty" ts:"'identified' | 'investigating' | 'monitoring' | 'resolved'"`
	Note   string    `json:"note"`
}

// Incident is an operational incident.
type Incident struct {
	ID         uuid.UUID        `json:"id"`
	TenantID   *uuid.UUID       `json:"tenant_id"`
	Code       string           `json:"code"`
	Title      string           `json:"title"`
	Severity   IncidentSeverity `json:"severity"`
	Status     IncidentStatus   `json:"status"`
	ModuleID   string           `json:"module_id"`
	Summary    string           `json:"summary"`
	Timeline   []TimelineEntry  `json:"timeline"`
	RootCause  string           `json:"root_cause" ts:"?"`
	OpenedBy   string           `json:"opened_by"`
	OpenedAt   time.Time        `json:"opened_at"`
	ResolvedAt *time.Time       `json:"resolved_at"`
	UpdatedAt  time.Time        `json:"updated_at"`
}

// NewIncident is the input to Open.
type NewIncident struct {
	TenantID *uuid.UUID `json:"tenant_id"`
	Title    string     `json:"title"`
	Severity string     `json:"severity"`
	ModuleID string     `json:"module_id"`
	Summary  string     `json:"summary"`
}

// Patch updates an incident; nil fields are unchanged. A non-empty Note is
// appended to the timeline (with the status change, if any).
type Patch struct {
	Title     *string `json:"title"`
	Severity  *string `json:"severity"`
	Status    *string `json:"status"`
	ModuleID  *string `json:"module_id"`
	Summary   *string `json:"summary"`
	RootCause *string `json:"root_cause"`
	Note      string  `json:"note"`
}

// Store persists incidents.
type Store struct {
	db  *db.DB
	clk clock.Clock
}

// NewStore builds a Store.
func NewStore(database *db.DB, clk clock.Clock) *Store {
	if clk == nil {
		clk = clock.Real{}
	}
	return &Store{db: database, clk: clk}
}

func validSeverity(s string) bool { return s == Sev1 || s == Sev2 || s == Sev3 || s == Sev4 }

func validStatus(s string) bool {
	return s == StatusInvestigating || s == StatusIdentified || s == StatusMonitoring || s == StatusResolved
}

const cols = `id, tenant_id, code, title, severity, status, module_id, summary, timeline, root_cause, opened_by, opened_at, resolved_at, updated_at`

// Scan reads an incident selected as cols, followed by the columns extra scans into (ops' incident_meta); 404
// incident when there is no row.
func Scan(row pgx.Row, extra ...any) (Incident, error) {
	var in Incident
	var tl []byte
	err := row.Scan(append([]any{&in.ID, &in.TenantID, &in.Code, &in.Title, &in.Severity, &in.Status, &in.ModuleID, &in.Summary,
		&tl, &in.RootCause, &in.OpenedBy, &in.OpenedAt, &in.ResolvedAt, &in.UpdatedAt}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return Incident{}, apperr.NotFound("incident", nil)
	}
	if err != nil {
		return Incident{}, err
	}
	if len(tl) > 0 {
		if err := json.Unmarshal(tl, &in.Timeline); err != nil {
			return Incident{}, err
		}
	}
	if in.Timeline == nil {
		in.Timeline = []TimelineEntry{}
	}
	return in, nil
}

// Open creates an incident in status investigating.
func (s *Store) Open(ctx context.Context, in NewIncident, openedBy string) (Incident, error) {
	in.Title = strings.TrimSpace(in.Title)
	if in.Severity == "" {
		in.Severity = Sev3
	}
	var fes []apperr.FieldError
	if in.Title == "" {
		fes = append(fes, apperr.Field("title", "required", "title is required"))
	}
	if !validSeverity(in.Severity) {
		fes = append(fes, apperr.Field("severity", "invalid", "sev1|sev2|sev3|sev4"))
	}
	if len(fes) > 0 {
		return Incident{}, apperr.Invalid("invalid incident", fes...)
	}
	now := s.clk.Now()
	tl, _ := json.Marshal([]TimelineEntry{{At: now, Author: openedBy, Status: StatusInvestigating, Note: "incident opened"}})
	var out Incident
	err := s.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = Scan(tx.QueryRow(ctx, `INSERT INTO platform.incidents
			(id, tenant_id, title, severity, status, module_id, summary, timeline, opened_by, opened_at, updated_at)
			VALUES ($1,$2,$3,$4,'investigating',$5,$6,$7,$8,$9,$9) RETURNING `+cols,
			ids.New(), in.TenantID, in.Title, in.Severity, in.ModuleID, in.Summary, tl, openedBy, now))
		return err
	})
	return out, err
}

// Get loads by id or code ("INC-0001").
func (s *Store) Get(ctx context.Context, idOrCode string) (Incident, error) {
	var out Incident
	err := s.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		if id, perr := uuid.Parse(idOrCode); perr == nil {
			out, err = Scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM platform.incidents WHERE id=$1`, id))
		} else {
			out, err = Scan(tx.QueryRow(ctx, `SELECT `+cols+` FROM platform.incidents WHERE code=$1`, strings.ToUpper(idOrCode)))
		}
		return err
	})
	return out, err
}

// Filter narrows List.
type Filter struct {
	Status   string // "open" = anything but resolved
	ModuleID string
	Severity string
	Limit    int
}

// List returns incidents newest first.
func (s *Store) List(ctx context.Context, f Filter) ([]Incident, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	return db.PlatformRead(ctx, s.db, func(tx pgx.Tx) ([]Incident, error) {
		return db.All(ctx, tx, func(row pgx.Row) (Incident, error) { return Scan(row) }, `SELECT `+cols+` FROM platform.incidents
			WHERE ($1 = '' OR ($1 = 'open' AND status <> 'resolved') OR status = $1)
			  AND ($2 = '' OR module_id = $2) AND ($3 = '' OR severity = $3)
			ORDER BY opened_at DESC LIMIT $4`, f.Status, f.ModuleID, f.Severity, f.Limit)
	})
}

// Update applies p, appending a timeline entry for status changes/notes.
func (s *Store) Update(ctx context.Context, idOrCode string, p Patch, author string) (Incident, error) {
	cur, err := s.Get(ctx, idOrCode)
	if err != nil {
		return Incident{}, err
	}
	now := s.clk.Now()
	next := cur
	var fes []apperr.FieldError
	if p.Title != nil {
		next.Title = strings.TrimSpace(*p.Title)
	}
	if p.Severity != nil {
		if !validSeverity(*p.Severity) {
			fes = append(fes, apperr.Field("severity", "invalid", "sev1|sev2|sev3|sev4"))
		}
		next.Severity = *p.Severity
	}
	if p.ModuleID != nil {
		next.ModuleID = *p.ModuleID
	}
	if p.Summary != nil {
		next.Summary = *p.Summary
	}
	if p.RootCause != nil {
		next.RootCause = *p.RootCause
	}
	statusChanged := false
	if p.Status != nil && *p.Status != cur.Status {
		if !validStatus(*p.Status) {
			fes = append(fes, apperr.Field("status", "invalid", "investigating|identified|monitoring|resolved"))
		}
		next.Status = *p.Status
		statusChanged = true
		if next.Status == StatusResolved {
			next.ResolvedAt = &now
		} else {
			next.ResolvedAt = nil
		}
	}
	if len(fes) > 0 {
		return Incident{}, apperr.Invalid("invalid incident update", fes...)
	}
	if statusChanged || strings.TrimSpace(p.Note) != "" {
		e := TimelineEntry{At: now, Author: author, Note: strings.TrimSpace(p.Note)}
		if statusChanged {
			e.Status = next.Status
			if e.Note == "" {
				e.Note = fmt.Sprintf("status changed %s -> %s", cur.Status, next.Status)
			}
		}
		next.Timeline = append(next.Timeline, e)
	}
	tl, _ := json.Marshal(next.Timeline)
	var out Incident
	err = s.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = Scan(tx.QueryRow(ctx, `UPDATE platform.incidents SET title=$2, severity=$3, status=$4, module_id=$5,
			summary=$6, root_cause=$7, timeline=$8, resolved_at=$9, updated_at=$10 WHERE id=$1 RETURNING `+cols,
			cur.ID, next.Title, next.Severity, next.Status, next.ModuleID, next.Summary, next.RootCause, tl, next.ResolvedAt, now))
		return err
	})
	return out, err
}
