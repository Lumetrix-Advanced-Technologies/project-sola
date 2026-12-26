package crm

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// ActivityInput creates an activity. At least one of contact_id / deal_id is
// required; with only deal_id the activity is also attached to the deal's
// contact. user_id is the assignee (tasks) or author; when absent it defaults
// to the caller, an explicit null leaves a task unassigned (team queue).
type ActivityInput struct {
	Type      ActivityType `json:"type"`
	Subject   string       `json:"subject" ts:"!"`
	Body      string       `json:"body"`
	DueAt     *time.Time   `json:"due_at" ts:"null"`
	Done      bool         `json:"done"`
	ContactID *uuid.UUID   `json:"contact_id"`
	DealID    *uuid.UUID   `json:"deal_id"`
	UserID    *uuid.UUID   `json:"user_id" ts:"null"`
	sourceRef string
	createdBy *uuid.UUID
	userSet   bool // user_id was present in the request (null = unassigned)
}

// UnmarshalJSON records whether user_id was present so an explicit null
// (unassigned) differs from an absent field (defaults to the caller).
func (in *ActivityInput) UnmarshalJSON(b []byte) error {
	type plain ActivityInput // no methods: avoids recursion
	var aux struct {
		plain
		UserID Optional[uuid.UUID] `json:"user_id"` // shadows plain.UserID (shallower field wins)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields() // keep httpx.Decode's unknown-field rejection
	if err := dec.Decode(&aux); err != nil {
		return err
	}
	*in = ActivityInput(aux.plain)
	in.UserID, in.userSet = aux.UserID.Value, aux.UserID.Set
	return nil
}

// ActivityPatch edits an activity (absent fields unchanged; due_at and
// user_id accept null to clear).
type ActivityPatch struct {
	Type    *ActivityType       `json:"type"`
	Subject *string             `json:"subject"`
	Body    *string             `json:"body"`
	DueAt   Optional[time.Time] `json:"due_at"`
	Done    *bool               `json:"done"`
	UserID  Optional[uuid.UUID] `json:"user_id"`
}

func validateActivityText(subject, body string) (string, string, []apperr.FieldError) {
	var fes []apperr.FieldError
	s, ok := cleanText(subject, 200)
	if s == "" || !ok {
		fes = append(fes, apperr.Field("subject", "invalid", "1–200 characters"))
	}
	b, ok := cleanTextKeepLines(body, 10000)
	if !ok {
		fes = append(fes, apperr.Field("body", "too_long", "at most 10000 characters"))
	}
	return s, b, fes
}

// decorateActivity derives Done/Overdue.
func decorateActivity(x *Activity, now time.Time) {
	x.Done = x.DoneAt != nil
	x.Overdue = x.Type == ActivityTask && x.DoneAt == nil && x.DueAt != nil && x.DueAt.Before(now)
}

// createActivityTx validates and inserts an activity inside tx. With a
// sourceRef that already exists nothing is inserted (created=false).
func (s *service) createActivityTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, in ActivityInput, cfg Settings) (Activity, bool, error) {
	var fes []apperr.FieldError
	if in.Type == "" {
		in.Type = ActivityNote
	}
	if !in.Type.Valid() {
		fes = append(fes, apperr.Field("type", "invalid", "call, note, task, meeting or message"))
	}
	subject, body, tfes := validateActivityText(in.Subject, in.Body)
	fes = append(fes, tfes...)
	if in.ContactID == nil && in.DealID == nil {
		fes = append(fes, apperr.Field("contact_id", "required", "give a contact_id or a deal_id"))
	}
	if len(fes) > 0 {
		return Activity{}, false, apperr.Invalid("invalid activity", fes...)
	}
	var contactID, dealID *uuid.UUID
	var deal *Deal
	if in.DealID != nil {
		d, err := s.st.dealByID(ctx, tx, *in.DealID, true)
		if err != nil {
			return Activity{}, false, apperr.Invalid("invalid activity", apperr.Field("deal_id", "not_found", "unknown deal"))
		}
		deal, dealID = &d, &d.ID
		contactID = &d.ContactID
	}
	if in.ContactID != nil {
		cid, err := s.st.resolveContactID(ctx, tx, *in.ContactID)
		if err != nil {
			return Activity{}, false, apperr.Invalid("invalid activity", apperr.Field("contact_id", "not_found", "unknown contact"))
		}
		if contactID != nil && *contactID != cid {
			return Activity{}, false, apperr.Invalid("invalid activity", apperr.Field("deal_id", "mismatch", "the deal belongs to another contact"))
		}
		contactID = &cid
	}
	if contactID != nil {
		c, err := s.st.contactByID(ctx, tx, *contactID, false)
		if err != nil {
			return Activity{}, false, err
		}
		if c.AnonymizedAt != nil {
			return Activity{}, false, errContactInactive
		}
	}
	now := s.now()
	x := Activity{ID: ids.New(), Type: in.Type, Subject: subject, Body: body, DueAt: utcPtr(in.DueAt), ContactID: contactID,
		DealID: dealID, UserID: in.UserID, CreatedBy: in.createdBy, SourceRef: in.sourceRef, CreatedAt: now, UpdatedAt: now}
	if in.Done || (x.Type != ActivityTask && x.Type != ActivityMeeting) {
		// calls, notes and messages are logged facts: done when written
		x.DoneAt = &now
	}
	inserted, err := s.st.insertActivity(ctx, tx, tenantID, x)
	if err != nil || !inserted {
		return x, inserted, err
	}
	if deal != nil {
		if err := s.st.touchDealActivity(ctx, tx, deal.ID, now); err != nil {
			return x, false, err
		}
		deal.LastActivityAt = &now
		if err := s.scheduleStaleCheck(ctx, tx, *deal, cfg); err != nil {
			return x, false, err
		}
	}
	decorateActivity(&x, now)
	return x, true, nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

// CreateActivity logs a call/note/message or creates a task/meeting.
func (s *service) CreateActivity(ctx context.Context, tenantID uuid.UUID, in ActivityInput, actor *uuid.UUID) (Activity, error) {
	cfg := s.settings(ctx, tenantID)
	in.createdBy = actor
	if in.UserID == nil && !in.userSet {
		in.UserID = actor
	}
	var out Activity
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, _, err = s.createActivityTx(ctx, tx, tenantID, in, cfg)
		return err
	})
	return out, err
}

// GetActivity returns one activity.
func (s *service) GetActivity(ctx context.Context, tenantID, id uuid.UUID) (Activity, error) {
	x, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Activity, error) { return s.st.activityByID(ctx, tx, id, false) })
	decorateActivity(&x, s.now())
	return x, err
}

// UpdateActivity edits an activity; done=true completes a task (done=false
// reopens it).
func (s *service) UpdateActivity(ctx context.Context, tenantID, id uuid.UUID, p ActivityPatch) (Activity, error) {
	cfg := s.settings(ctx, tenantID)
	var out Activity
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		x, err := s.st.activityByID(ctx, tx, id, true)
		if err != nil {
			return err
		}
		var fes []apperr.FieldError
		if p.Type != nil {
			if !p.Type.Valid() {
				fes = append(fes, apperr.Field("type", "invalid", "call, note, task, meeting or message"))
			} else {
				x.Type = *p.Type
			}
		}
		subject, body := x.Subject, x.Body
		if p.Subject != nil {
			subject = *p.Subject
		}
		if p.Body != nil {
			body = *p.Body
		}
		subject, body, tfes := validateActivityText(subject, body)
		fes = append(fes, tfes...)
		if len(fes) > 0 {
			return apperr.Invalid("invalid activity", fes...)
		}
		x.Subject, x.Body = subject, body
		if p.DueAt.Set {
			x.DueAt = utcPtr(p.DueAt.Value)
		}
		if p.UserID.Set {
			x.UserID = p.UserID.Value
		}
		now := s.now()
		completed := false
		if p.Done != nil {
			switch {
			case *p.Done && x.DoneAt == nil:
				x.DoneAt, completed = &now, true
			case !*p.Done:
				x.DoneAt = nil
			}
		}
		if err := s.st.updateActivity(ctx, tx, x, now); err != nil {
			return err
		}
		x.UpdatedAt = now
		if x.DealID != nil {
			if err := s.st.touchDealActivity(ctx, tx, *x.DealID, now); err != nil {
				return err
			}
			if d, err := s.st.dealByID(ctx, tx, *x.DealID, false); err == nil {
				if err := s.scheduleStaleCheck(ctx, tx, d, cfg); err != nil {
					return err
				}
			}
		}
		if completed && x.ContactID != nil && x.Type == ActivityTask {
			if err := s.timeline(ctx, tx, tenantID, *x.ContactID, "task.completed", "Task done: "+x.Subject,
				map[string]any{"activity_id": x.ID}, now, "task.completed:"+x.ID.String()+":"+now.Format(time.RFC3339Nano)); err != nil {
				return err
			}
		}
		decorateActivity(&x, now)
		out = x
		return nil
	})
	return out, err
}

// DeleteActivity removes an activity (audited).
func (s *service) DeleteActivity(ctx context.Context, tenantID, id uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		x, err := s.st.activityByID(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if err := s.st.deleteActivity(ctx, tx, id); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "crm.activity.deleted", Resource: "crm.activity", ResourceID: id.String(),
			Before: map[string]any{"type": x.Type, "contact_id": x.ContactID, "deal_id": x.DealID}})
	})
}

// ListActivities pages activities (newest first).
func (s *service) ListActivities(ctx context.Context, tenantID uuid.UUID, f activityFilter, after *activityCursor, limit int) ([]Activity, error) {
	var out []Activity
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		if f.ContactID != nil {
			cid, err := s.st.resolveContactID(ctx, tx, *f.ContactID)
			if err != nil {
				return err
			}
			f.ContactID = &cid
		}
		var err error
		out, err = s.st.listActivities(ctx, tx, f, after, limit)
		return err
	})
	now := s.now()
	for i := range out {
		decorateActivity(&out[i], now)
	}
	return out, err
}

// TaskScope narrows "my tasks".
type TaskScope string

// Task scopes.
const (
	TasksOpen     TaskScope = "open"     // every open task (default)
	TasksOverdue  TaskScope = "overdue"  // open, due before now
	TasksToday    TaskScope = "today"    // open, due before the end of today (the workspace's zone), including overdue
	TasksUpcoming TaskScope = "upcoming" // open, due after today or without a due date
	TasksDone     TaskScope = "done"     // completed
	TasksAll      TaskScope = "all"
)

// Valid reports a known scope.
func (t TaskScope) Valid() bool {
	switch t {
	case TasksOpen, TasksOverdue, TasksToday, TasksUpcoming, TasksDone, TasksAll:
		return true
	}
	return false
}

// taskFilter maps a scope to an activity filter for userID at now; "today" ends at the next midnight of loc, the
// workspace's zone (BUG-1043; 23 or 25 hours away on a daylight-saving change).
func taskFilter(scope TaskScope, userID uuid.UUID, unassigned bool, now time.Time, loc *time.Location) (activityFilter, func(Activity) bool) {
	f := activityFilter{UserID: &userID, OrUnassigned: unassigned, Type: ActivityTask}
	open, done := true, false
	keep := func(Activity) bool { return true }
	switch scope {
	case TasksOpen, "":
		f.Open = &open
	case TasksOverdue:
		f.Open = &open
		f.DueBefore = &now
	case TasksToday:
		f.Open = &open
		eod := clock.StartOfDayIn(now, loc).AddDate(0, 0, 1)
		f.DueBefore = &eod
	case TasksUpcoming:
		f.Open = &open
		eod := clock.StartOfDayIn(now, loc).AddDate(0, 0, 1)
		keep = func(x Activity) bool { return x.DueAt == nil || !x.DueAt.Before(eod) }
	case TasksDone:
		f.Open = &done
	}
	return f, keep
}

// MyTasks lists the caller's tasks by due date (no due date last). With
// unassigned, tasks nobody owns (the team queue) are included.
func (s *service) MyTasks(ctx context.Context, tenantID, userID uuid.UUID, scope TaskScope, unassigned bool, after *taskCursor, limit int) ([]Activity, error) {
	now := s.now()
	f, keep := taskFilter(scope, userID, unassigned, now, s.dayZone(ctx, tenantID))
	var out []Activity
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur := after
		// "upcoming" filters in Go; page until limit rows survive (bounded).
		for range 20 {
			rows, err := s.st.listTasks(ctx, tx, f, cur, limit)
			if err != nil {
				return err
			}
			for _, x := range rows {
				if keep(x) {
					out = append(out, x)
				}
			}
			if len(rows) < limit || len(out) >= limit {
				return nil
			}
			last := rows[len(rows)-1]
			cur = &taskCursor{DueAt: last.DueAt, ID: last.ID}
		}
		return nil
	})
	if len(out) > limit {
		out = out[:limit]
	}
	for i := range out {
		decorateActivity(&out[i], now)
	}
	return out, err
}

// Timeline returns a contact's activities and system events (newest first).
// A merged tombstone shows its surviving contact's timeline.
func (s *service) Timeline(ctx context.Context, tenantID, contactID uuid.UUID, after *timelineCursor, limit int) ([]TimelineItem, error) {
	var out []TimelineItem
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		cid, err := s.st.resolveContactID(ctx, tx, contactID)
		if err != nil {
			return err
		}
		out, err = s.st.timeline(ctx, tx, cid, after, limit)
		return err
	})
	return out, err
}

// OrderSummary is one row of GET /contacts/{id}/orders (crm's projection).
type OrderSummary struct {
	OrderID     uuid.UUID  `json:"order_id"`
	Number      string     `json:"number"`
	Status      string     `json:"status" ts:"OrderStatus"`
	TotalMinor  int64      `json:"total_minor"`
	Currency    string     `json:"currency"`
	PlacedAt    *time.Time `json:"placed_at"`
	DeliveredAt *time.Time `json:"delivered_at"`
	Source      string     `json:"source" ts:"'import' | 'sales'"` // sales | import
}

// ContactOrders lists the order facts crm holds for a contact (newest first).
func (s *service) ContactOrders(ctx context.Context, tenantID, contactID uuid.UUID) ([]OrderSummary, error) {
	out := []OrderSummary{}
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		cid, err := s.st.resolveContactID(ctx, tx, contactID)
		if err != nil {
			return err
		}
		facts, err := s.st.factsOf(ctx, tx, cid)
		if err != nil {
			return err
		}
		for i := len(facts) - 1; i >= 0; i-- {
			f := facts[i]
			out = append(out, OrderSummary{OrderID: f.OrderID, Number: f.Number, Status: string(f.Status), TotalMinor: f.TotalMinor,
				Currency: f.Currency, PlacedAt: f.PlacedAt, DeliveredAt: f.DeliveredAt, Source: f.Source})
		}
		return nil
	})
	return out, err
}
