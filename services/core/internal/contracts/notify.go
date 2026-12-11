// Owned by module notify (P2-12 self-managed email and SMS, A-27 sending, A-19 in-app feedback; founders
// 2026-12-07). Added 2026-12-07; additive. notify also provides contracts.Invitations (invitations.go).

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
	Status   []string   `json:"status,omitempty"`   // new | triaged | in_progress | resolved | wont_fix | duplicate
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

// FeedbackItem is one report.
type FeedbackItem struct {
	ID            uuid.UUID  `json:"id"`
	TenantID      *uuid.UUID `json:"tenant_id,omitempty"` // nil: an operator wrote it from ops
	UserID        uuid.UUID  `json:"user_id"`
	UserName      string     `json:"user_name"`
	UserEmail     string     `json:"user_email"`
	Kind          string     `json:"kind"`     // bug | idea | question | other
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
}

// FeedbackTriage changes a report (nil = unchanged). NotifySubmitter emails the person who wrote it when the status
// becomes resolved, wont_fix or duplicate.
type FeedbackTriage struct {
	Status          *string `json:"status,omitempty"`
	Assignee        *string `json:"assignee,omitempty"`
	BugRef          *string `json:"bug_ref,omitempty"`
	Note            *string `json:"note,omitempty"`
	NotifySubmitter bool    `json:"notify_submitter,omitempty"`
}

// FeedbackScreenshot is an uploaded screenshot (PNG, JPEG or WebP).
type FeedbackScreenshot struct {
	ContentType string `json:"content_type"`
	Data        []byte `json:"-"`
}
