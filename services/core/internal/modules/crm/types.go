package crm

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Stage is one column of a pipeline (kanban).
type Stage struct {
	ID          uuid.UUID `json:"id"`
	PipelineID  uuid.UUID `json:"pipeline_id"`
	Name        string    `json:"name"`
	Probability int       `json:"probability"` // 0–100, used for the weighted pipeline value
	Position    int       `json:"position"`
	IsWon       bool      `json:"is_won"`
	IsLost      bool      `json:"is_lost"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Pipeline is an ordered set of stages.
type Pipeline struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	Position   int        `json:"position"`
	IsDefault  bool       `json:"is_default"` // resolved from the default_pipeline setting
	Stages     []Stage    `json:"stages"`
	ArchivedAt *time.Time `json:"archived_at"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// StageInput creates/edits a stage.
type StageInput struct {
	Name        string `json:"name" ts:"!"`
	Probability int    `json:"probability"`
	IsWon       bool   `json:"is_won"`
	IsLost      bool   `json:"is_lost"`
}

// defaultStages are the stages of the provisioned default pipeline.
var defaultStages = []StageInput{
	{Name: "New", Probability: 10},
	{Name: "Qualified", Probability: 30},
	{Name: "Quoted", Probability: 50},
	{Name: "Negotiation", Probability: 70},
	{Name: "Won", Probability: 100, IsWon: true},
	{Name: "Lost", Probability: 0, IsLost: true},
}

// DealStatus is open | won | lost (derived from the stage).
type DealStatus string

// Deal statuses.
const (
	DealOpen DealStatus = "open"
	DealWon  DealStatus = "won"
	DealLost DealStatus = "lost"
)

// Valid reports a known status.
func (s DealStatus) Valid() bool { return s == DealOpen || s == DealWon || s == DealLost }

// statusForStage derives the deal status from its stage.
func statusForStage(st Stage) DealStatus {
	switch {
	case st.IsWon:
		return DealWon
	case st.IsLost:
		return DealLost
	}
	return DealOpen
}

// DealSource records where a deal came from (attribution).
type DealSource struct {
	Kind           string `json:"kind,omitempty"` // manual | conversation | ad | campaign | live | referral | import
	Channel        string `json:"channel,omitempty" ts:"'instagram' | 'live_stream' | 'manual' | 'messenger' | 'pos' | 'web' | 'whatsapp'"`
	ConversationID string `json:"conversation_id,omitempty"`
	AdID           string `json:"ad_id,omitempty"`
	CampaignID     string `json:"campaign_id,omitempty"`
}

// ContactRef is the contact summary embedded in deal/board rows.
type ContactRef struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Phone string    `json:"phone"`
}

// Deal is a B2B / wholesale opportunity.
type Deal struct {
	ID             uuid.UUID   `json:"id"`
	ContactID      uuid.UUID   `json:"contact_id"`
	Contact        *ContactRef `json:"contact,omitempty"`
	PipelineID     uuid.UUID   `json:"pipeline_id"`
	StageID        uuid.UUID   `json:"stage_id"`
	StageName      string      `json:"stage_name"`
	Probability    int         `json:"probability"`
	Title          string      `json:"title"`
	ValueMinor     int64       `json:"value_minor"`
	Currency       string      `json:"currency"`
	ExpectedClose  *string     `json:"expected_close"` // YYYY-MM-DD
	OwnerUserID    *uuid.UUID  `json:"owner_user_id"`
	Source         DealSource  `json:"source"`
	SourceRef      string      `json:"source_ref,omitempty"`
	Status         DealStatus  `json:"status"`
	LostReason     string      `json:"lost_reason"`
	Notes          string      `json:"notes"`
	StageEnteredAt time.Time   `json:"stage_entered_at"`
	LastActivityAt *time.Time  `json:"last_activity_at"`
	ClosedAt       *time.Time  `json:"closed_at"`
	IsStale        bool        `json:"is_stale"` // open and no stage move/activity for stale_deal_days
	ArchivedAt     *time.Time  `json:"archived_at"`
	Version        int         `json:"version"`
	CreatedAt      time.Time   `json:"created_at"`
	UpdatedAt      time.Time   `json:"updated_at"`
}

// lastTouch is the latest of stage entry and last activity (staleness clock).
func (d Deal) lastTouch() time.Time {
	t := d.StageEnteredAt
	if d.LastActivityAt != nil && d.LastActivityAt.After(t) {
		t = *d.LastActivityAt
	}
	return t
}

// staleAt returns when the deal becomes stale for a given threshold.
func (d Deal) staleAt(days int) time.Time {
	return d.lastTouch().Add(time.Duration(days) * 24 * time.Hour)
}

// BoardColumn is one kanban column.
type BoardColumn struct {
	Stage              Stage  `json:"stage"`
	Deals              []Deal `json:"deals"`
	Count              int    `json:"count"`
	ValueMinor         int64  `json:"value_minor"`
	WeightedValueMinor int64  `json:"weighted_value_minor"` // Σ value × probability / 100
	Truncated          bool   `json:"truncated"`
}

// Board is the kanban view of one pipeline.
type Board struct {
	Pipeline Pipeline      `json:"pipeline"`
	Columns  []BoardColumn `json:"columns"`
	Currency string        `json:"currency"`
}

// ActivityType is call | note | task | meeting | message.
type ActivityType string

// Activity types.
const (
	ActivityCall    ActivityType = "call"
	ActivityNote    ActivityType = "note"
	ActivityTask    ActivityType = "task"
	ActivityMeeting ActivityType = "meeting"
	ActivityMessage ActivityType = "message"
)

// Valid reports a known type.
func (t ActivityType) Valid() bool {
	switch t {
	case ActivityCall, ActivityNote, ActivityTask, ActivityMeeting, ActivityMessage:
		return true
	}
	return false
}

// Activity is a call, note, task, meeting or message logged on a contact/deal.
type Activity struct {
	ID        uuid.UUID    `json:"id"`
	Type      ActivityType `json:"type"`
	Subject   string       `json:"subject"`
	Body      string       `json:"body"`
	DueAt     *time.Time   `json:"due_at"`
	DoneAt    *time.Time   `json:"done_at"`
	Done      bool         `json:"done"`
	Overdue   bool         `json:"overdue"` // open task past due_at
	ContactID *uuid.UUID   `json:"contact_id"`
	DealID    *uuid.UUID   `json:"deal_id"`
	UserID    *uuid.UUID   `json:"user_id"` // assignee (tasks) or author
	CreatedBy *uuid.UUID   `json:"created_by"`
	SourceRef string       `json:"source_ref,omitempty"`
	CreatedAt time.Time    `json:"created_at"`
	UpdatedAt time.Time    `json:"updated_at"`
}

// TimelineItem is one entry of a contact timeline (activity or system event).
type TimelineItem struct {
	Kind    string          `json:"kind" ts:"'activity' | 'event'"` // "activity" | "event"
	ID      uuid.UUID       `json:"id"`
	At      time.Time       `json:"at"`
	Type    string          `json:"type"` // activity type, or event kind such as "order.delivered"
	Title   string          `json:"title"`
	Body    string          `json:"body,omitempty"`
	Data    json.RawMessage `json:"data,omitempty" ts:"Record<string, unknown>"`
	DealID  *uuid.UUID      `json:"deal_id,omitempty"`
	UserID  *uuid.UUID      `json:"user_id,omitempty"`
	DueAt   *time.Time      `json:"due_at,omitempty"`
	DoneAt  *time.Time      `json:"done_at,omitempty"`
	Summary string          `json:"-"`
}

// timelineEvent is a row of crm.timeline_events.
type timelineEvent struct {
	ID         uuid.UUID
	ContactID  uuid.UUID
	Kind       string
	Summary    string
	Data       any
	OccurredAt time.Time
	DedupeKey  string
}

// Segment is a saved, rule-based contact list.
type Segment struct {
	ID          uuid.UUID    `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Rules       SegmentRules `json:"rules"`
	Count       *int         `json:"count,omitempty"` // live member count (detail/preview)
	CreatedBy   *uuid.UUID   `json:"created_by"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   time.Time    `json:"updated_at"`
}
