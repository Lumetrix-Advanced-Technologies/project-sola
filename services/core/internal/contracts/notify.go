// Owned by module notify (P2-12 self-managed email and SMS, A-27 sending, A-19 in-app feedback; founders
// 2026-12-07). Added 2026-12-07; additive. notify also provides contracts.Invitations (invitations.go) and, since
// 2026-12-25, contracts.SMSReach.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// InvitationTwoStepReset is an Invitation kind with no TemporaryPassword: an operator cleared a person's two-step
// login (lost phone). The person is told by email, with a warning to contact security@ when they did not ask for it.
// identity sends it through contracts.Invitations from ResetTwoStep.
const InvitationTwoStepReset = "two_step_reset"

// Notice audiences.
const (
	NoticeOwners = "owners" // every active owner of the workspace (default)
	NoticeUser   = "user"   // one member of the workspace (UserID)
	NoticeEmail  = "email"  // one person by address (Email, Name): operators, people not in a workspace
)

// Notifier asks notify to tell people something by email and, where they opted in, SMS. notify renders its own
// reviewed templates (bn and en), applies each person's preferences, quiet hours, opt-outs, suppressions and rate
// limits, queues the messages on the job queue and records them. Resolve it lazily (ports.Get at call time); a
// caller must not fail its own work when notify is absent or refuses.
//
// tenantID is the workspace (uuid.Nil for NoticeEmail without a workspace).
type Notifier interface {
	Notify(ctx context.Context, tenantID uuid.UUID, n Notice) (NoticeResult, error)
}

// Notice is one thing to tell. Template is a notify template id; "generic_alert" takes Data title, title_bn, body,
// body_bn, action_path (a console path such as "/apps/channels") and action_label. Data values are plain text
// (escaped by notify); never put a secret, a password or a shopper's personal data in them.
type Notice struct {
	Template  string            `json:"template"`
	Audience  string            `json:"audience,omitempty"` // owners (default) | user | email
	UserID    uuid.UUID         `json:"user_id,omitempty"`
	Email     string            `json:"email,omitempty"`
	Name      string            `json:"name,omitempty"`
	Data      map[string]string `json:"data,omitempty"`
	DedupeKey string            `json:"dedupe_key,omitempty"` // the same key → one message per recipient and channel
}

// NoticeResult counts what notify did with a Notice.
type NoticeResult struct {
	Queued  int `json:"queued"`
	Skipped int `json:"skipped"` // opted out, suppressed, channel off or a duplicate
}

// SMSReach is provided by notify (added 2026-12-25, public beta track C9; additive): whether members of a workspace can
// be reached by SMS for alerts — a verified number, SMS alerts switched on in their notification settings and the number
// not suppressed (a STOP reply), which is what an urgent alert such as the autopilot's approval request needs to reach a
// phone. pilot's live gate
// pilot.owner_phone_verified_for_money_out reads it for the owners of every workspace whose autopilot may ask to send
// money out. Never the number itself.
type SMSReach interface {
	// SMSReachable answers for each of userIDs (a member without notification settings: neither verified nor on).
	SMSReachable(ctx context.Context, tenantID uuid.UUID, userIDs []uuid.UUID) (map[uuid.UUID]SMSReachability, error)
}

// SMSReachability is one member's SMS reach: Verified, a number verified by a code; Alerts, SMS alerts switched on
// (they need the verified number) and the number not suppressed; Suppressed, the verified number is on notify's
// suppression list for alerts (the person replied STOP, a delivery failed for good, an operator blocked it), so no
// alert SMS reaches it whatever the settings say (added 2026-12-25 in the C9 review; additive).
type SMSReachability struct {
	Verified   bool `json:"verified"`
	Alerts     bool `json:"alerts"`
	Suppressed bool `json:"suppressed,omitempty"`
}

// FeedbackDesk is the ops view of the in-app feedback (A-19): every workspace's reports, their screenshots and
// their triage. Platform-wide (no tenant argument): the caller (ops) must authorise platform administrators and
// audit the read, as for ConnectOps.
type FeedbackDesk interface {
	ListFeedback(ctx context.Context, q FeedbackQuery) (FeedbackPage, error)
	GetFeedback(ctx context.Context, id uuid.UUID) (FeedbackItem, error)
	TriageFeedback(ctx context.Context, id uuid.UUID, t FeedbackTriage) (FeedbackItem, error)
	FeedbackScreenshot(ctx context.Context, id uuid.UUID) (FeedbackScreenshot, error)
}

// FeedbackQuery filters the ops list (newest first).
type FeedbackQuery struct {
	Status   []string   `json:"status,omitempty"`   // new | triaged | in_progress | fixed | released | resolved | wont_fix | duplicate
	Severity string     `json:"severity,omitempty"` // low | normal | high | blocker
	TenantID *uuid.UUID `json:"tenant_id,omitempty"`
	Limit    int        `json:"limit,omitempty"` // default 50, max 200
	Cursor   string     `json:"cursor,omitempty"`
}

// FeedbackPage is one page of feedback.
type FeedbackPage struct {
	Data       []FeedbackItem `json:"data"`
	NextCursor string         `json:"next_cursor,omitempty"`
}

// FeedbackItem is one report. Since 2026-12-11 (D-1127, automatic in-app sorting) notify triages every report itself:
// Kind and Severity are the triaged values (ReportedKind and ReportedSeverity what the tester chose), Area the module
// or page it concerns, Team the owning team's queue, ClusterID the group of similar reports, DuplicateOf a near-copy
// of an earlier report. Statuses: new → triaged → in_progress → fixed → released, or resolved | wont_fix | duplicate.
type FeedbackItem struct {
	ID            uuid.UUID  `json:"id"`
	TenantID      *uuid.UUID `json:"tenant_id,omitempty"` // nil: an operator wrote it from ops
	UserID        uuid.UUID  `json:"user_id"`
	UserName      string     `json:"user_name"`
	UserEmail     string     `json:"user_email"`
	Kind          string     `json:"kind"`     // bug | idea | question | praise | other
	Severity      string     `json:"severity"` // low | normal | high | blocker
	Text          string     `json:"text"`
	PageURL       string     `json:"page_url"`
	App           string     `json:"app"` // console | ops | checkout
	AppVersion    string     `json:"app_version"`
	Locale        string     `json:"locale"`
	UserAgent     string     `json:"user_agent"`
	Status        string     `json:"status"`
	Assignee      string     `json:"assignee"`
	BugRef        string     `json:"bug_ref"` // BUG-NNNN in kb/logbook/bugs.md
	TriageNote    string     `json:"triage_note"`
	TriagedBy     string     `json:"triaged_by,omitempty"`
	TriagedAt     *time.Time `json:"triaged_at,omitempty"`
	HasScreenshot bool       `json:"has_screenshot"`
	ForwardedAt   *time.Time `json:"forwarded_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`

	// automatic triage (2026-12-11)
	ReportedKind     string         `json:"reported_kind,omitempty"`
	ReportedSeverity string         `json:"reported_severity,omitempty"`
	Area             string         `json:"area,omitempty"`
	AreaLabel        string         `json:"area_label,omitempty"` // "Orders and sales"
	Team             string         `json:"team,omitempty"`
	TeamLabel        string         `json:"team_label,omitempty"`       // "owlKEEPER"
	SeverityReasons  []string       `json:"severity_reasons,omitempty"` // security | data_loss | money | blocked | reported_blocker | widespread
	ClusterID        *uuid.UUID     `json:"cluster_id,omitempty"`
	DuplicateOf      *uuid.UUID     `json:"duplicate_of,omitempty"`
	Similarity       float64        `json:"similarity,omitempty"`
	TriageSource     string         `json:"triage_source,omitempty"` // pending | auto | human
	Context          map[string]any `json:"context,omitempty"`       // versions, recent errors (codes and request ids only)
	AutoTriagedAt    *time.Time     `json:"auto_triaged_at,omitempty"`
	FixedAt          *time.Time     `json:"fixed_at,omitempty"`
	ReleasedAt       *time.Time     `json:"released_at,omitempty"`
	ReleasedIn       string         `json:"released_in,omitempty"`
	// Update is the latest in-app update the tester sees (the acknowledgement, then each status change).
	Update *FeedbackUpdate `json:"update,omitempty"`
}

// FeedbackUpdate is the latest in-app update on a report, in the tester's language.
type FeedbackUpdate struct {
	Code    string    `json:"code" ts:"'duplicate' | 'fixed' | 'in_progress' | 'received' | 'released' | 'resolved' | 'wont_fix'"` // received | in_progress | fixed | released | resolved | wont_fix | duplicate
	Message string    `json:"message"`
	At      time.Time `json:"at"`
	Unread  bool      `json:"unread"`
}

// FeedbackTriage changes a report (nil = unchanged). NotifySubmitter emails the person who wrote it when the status
// becomes resolved, wont_fix or duplicate; fixed and released are always told (in the app, and by email unless the
// person turned feedback email off). Kind, Severity, Area and Team override the automatic triage.
type FeedbackTriage struct {
	Status          *string `json:"status,omitempty"`
	Assignee        *string `json:"assignee,omitempty"`
	BugRef          *string `json:"bug_ref,omitempty"`
	Note            *string `json:"note,omitempty"`
	NotifySubmitter bool    `json:"notify_submitter,omitempty"`
	Kind            *string `json:"kind,omitempty"`
	Severity        *string `json:"severity,omitempty"`
	Area            *string `json:"area,omitempty"`
	Team            *string `json:"team,omitempty"`
	ReleasedIn      *string `json:"released_in,omitempty"` // the version the fix shipped in (status released)
}

// FeedbackScreenshot is an uploaded screenshot (PNG, JPEG or WebP).
type FeedbackScreenshot struct {
	ContentType string `json:"content_type"`
	Data        []byte `json:"-"`
}
