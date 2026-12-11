package notify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// The in-app feedback (A-19): a "Send feedback" button in the console and ops posts here. Reports are stored per
// workspace (tenant RLS; an operator's own report has no workspace), copied to the team by email (and to the team
// chat when the server configures one) and triaged in ops through contracts.FeedbackDesk and the notify manifest
// actions. Testers are told never to paste shoppers' data (A-09); the text is theirs.

// FeedbackInput is POST /v1/notify/feedback.
type FeedbackInput struct {
	Text       string `json:"text"`
	Kind       string `json:"kind"`
	Severity   string `json:"severity"`
	PageURL    string `json:"page_url"`
	App        string `json:"app"`
	AppVersion string `json:"app_version"`
	Locale     string `json:"locale"`
}

var bugRefRe = regexp.MustCompile(`^BUG-[0-9]{4,5}$`)

// submitFeedback stores a report and queues its forwarding.
func (s *service) submitFeedback(ctx context.Context, p httpx.Principal, in FeedbackInput, userAgent string) (contracts.FeedbackItem, error) {
	if p.UserID == uuid.Nil || p.IsAPIKey() {
		return contracts.FeedbackItem{}, apperr.Forbidden("user_required", "feedback is sent by a signed-in person, not an API key")
	}
	tenant := tenantPtr(p.TenantID)
	if !s.d.Flags.Enabled(ctx, p.TenantID, FlagFeedback) {
		return contracts.FeedbackItem{}, apperr.Unavailable("feedback_disabled", "feedback is switched off right now")
	}
	cfg := s.settings(ctx, p.TenantID)
	in.Text = strings.TrimSpace(in.Text)
	if in.Kind == "" {
		in.Kind = "bug"
	}
	if in.Severity == "" {
		in.Severity = "normal"
	}
	var fes []apperr.FieldError
	if in.Text == "" || len([]rune(in.Text)) > 5000 {
		fes = append(fes, apperr.Field("text", "invalid", "1 to 5000 characters"))
	}
	if !oneOf(in.Kind, FeedbackKinds) {
		fes = append(fes, apperr.Field("kind", "invalid", strings.Join(FeedbackKinds, ", ")))
	}
	if !oneOf(in.Severity, FeedbackSeverities) {
		fes = append(fes, apperr.Field("severity", "invalid", strings.Join(FeedbackSeverities, ", ")))
	}
	if !oneOf(in.App, FeedbackApps) {
		fes = append(fes, apperr.Field("app", "invalid", strings.Join(FeedbackApps, ", ")))
	}
	if in.PageURL != "" {
		if u, err := url.Parse(in.PageURL); err != nil || len(in.PageURL) > 500 || (u.Scheme != "" && u.Scheme != "https" && u.Scheme != "http") {
			fes = append(fes, apperr.Field("page_url", "invalid", "the page's URL or path (at most 500 characters)"))
		}
	}
	if len(in.AppVersion) > 64 {
		fes = append(fes, apperr.Field("app_version", "invalid", "at most 64 characters"))
	}
	if len(in.Locale) > 16 {
		fes = append(fes, apperr.Field("locale", "invalid", "at most 16 characters"))
	}
	if len(fes) > 0 {
		return contracts.FeedbackItem{}, apperr.Invalid("invalid feedback", fes...)
	}
	if d, err := cache.RateLimit(ctx, s.d.Cache, "notify:feedback:"+p.UserID.String(), cache.Rate{Limit: cfg.Feedback.PerUserPerHour, Per: time.Hour}); err == nil && !d.Allowed {
		return contracts.FeedbackItem{}, apperr.RateLimited("too many reports; try again later").WithMeta("retry_after", int(d.RetryAfter.Seconds())+1)
	}
	now := s.now()
	f := contracts.FeedbackItem{ID: ids.New(), TenantID: tenant, UserID: p.UserID, UserName: clip(p.Name, 200), UserEmail: clip(p.Email, 320),
		Kind: in.Kind, Severity: in.Severity, Text: in.Text, PageURL: in.PageURL, App: in.App, AppVersion: in.AppVersion,
		Locale: in.Locale, UserAgent: clip(userAgent, 300), Status: "new", CreatedAt: now, UpdatedAt: now}
	err := s.inScope(ctx, tenant, func(tx pgx.Tx) error {
		if err := s.st.insertFeedback(ctx, tx, f); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: tenant, Action: "notify.feedback.submitted", Resource: "notify.feedback",
			ResourceID: f.ID.String(), After: map[string]any{"kind": f.Kind, "severity": f.Severity, "app": f.App}}); err != nil {
			return err
		}
		ev, err := events.New(p.TenantID, EventFeedbackSubmitted, f.ID.String(), map[string]any{"feedback_id": f.ID,
			"kind": f.Kind, "severity": f.Severity, "app": f.App})
		if err != nil {
			return err
		}
		if err := s.d.Bus.PublishTx(ctx, tx, ev); err != nil {
			return err
		}
		_, err = s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobForwardFeedback, TenantID: tenant,
			Payload: jobs.MustJSON(map[string]any{"feedback_id": f.ID}), UniqueKey: "notify:feedback:" + f.ID.String(), MaxAttempts: 6})
		return err
	})
	if err != nil {
		return contracts.FeedbackItem{}, err
	}
	s.feedback.WithLabelValues(f.Severity).Inc()
	return f, nil
}

// sniffImage accepts PNG, JPEG and WebP by their magic bytes (never by the client's Content-Type).
func sniffImage(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return "image/webp"
	}
	return ""
}

// attachScreenshot stores the screenshot of the caller's own report, once, within the window after sending it.
func (s *service) attachScreenshot(ctx context.Context, p httpx.Principal, id uuid.UUID, data []byte) error {
	cfg := s.settings(ctx, p.TenantID)
	if len(data) == 0 {
		return apperr.BadRequest("empty_body", "send the image as the request body")
	}
	if len(data) > cfg.Feedback.MaxScreenshotKB*1024 {
		return apperr.BadRequest("body_too_large", fmt.Sprintf("the screenshot exceeds %d KiB", cfg.Feedback.MaxScreenshotKB))
	}
	ct := sniffImage(data)
	if ct == "" {
		return apperr.Invalid("unsupported image", apperr.Field("body", "unsupported_type", "PNG, JPEG or WebP"))
	}
	tenant := tenantPtr(p.TenantID)
	now := s.now()
	return s.inScope(ctx, tenant, func(tx pgx.Tx) error {
		f, err := s.st.feedback(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if f.UserID != p.UserID || deref(f.TenantID) != p.TenantID {
			return apperr.NotFound("feedback", id)
		}
		if now.Sub(f.CreatedAt) > time.Duration(cfg.Feedback.ScreenshotWindow)*time.Minute {
			return apperr.Conflict("screenshot_window_closed", "attach the screenshot right after sending the report")
		}
		added, err := s.st.putScreenshot(ctx, tx, id, tenant, ct, data, now)
		if err != nil {
			return err
		}
		if !added {
			return apperr.Conflict("screenshot_exists", "this report already has a screenshot")
		}
		return nil
	})
}

// myFeedback lists the caller's own reports (their status shows triage progress).
func (s *service) myFeedback(ctx context.Context, p httpx.Principal, limit int, cursor string) (contracts.FeedbackPage, error) {
	q := contracts.FeedbackQuery{Limit: limit}
	before, beforeID, err := decodeCursor(cursor)
	if err != nil {
		return contracts.FeedbackPage{}, err
	}
	var out []contracts.FeedbackItem
	uid := p.UserID
	err = s.inScope(ctx, tenantPtr(p.TenantID), func(tx pgx.Tx) error {
		var err error
		// a member sees their reports in this workspace (RLS); an operator (no workspace) their own reports
		out, err = s.st.listFeedback(ctx, tx, q, &uid, before, beforeID)
		return err
	})
	if err != nil {
		return contracts.FeedbackPage{}, err
	}
	for i := range out {
		out[i].UserAgent, out[i].Assignee, out[i].TriagedBy = "", "", "" // internal triage fields stay in ops
	}
	return page(out, q.Limit), nil
}

func page(items []contracts.FeedbackItem, limit int) contracts.FeedbackPage {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	p := contracts.FeedbackPage{Data: items}
	if len(items) == limit {
		last := items[len(items)-1]
		p.NextCursor = httpx.EncodeCursor(map[string]any{"t": last.CreatedAt, "id": last.ID})
	}
	return p
}

func decodeCursor(c string) (*time.Time, uuid.UUID, error) {
	if c == "" {
		return nil, uuid.Nil, nil
	}
	var v struct {
		T  time.Time `json:"t"`
		ID uuid.UUID `json:"id"`
	}
	ok, err := httpx.DecodeCursor(c, &v)
	if err != nil || !ok {
		return nil, uuid.Nil, apperr.BadRequest("invalid_cursor", "invalid cursor")
	}
	return &v.T, v.ID, nil
}

// runForwardFeedback copies a report to the team: email to feedback.forward_to (and the chat forwarders).
func (s *service) runForwardFeedback(ctx context.Context, j jobs.Job) error {
	var p struct {
		FeedbackID uuid.UUID `json:"feedback_id"`
	}
	if err := j.Decode(&p); err != nil || p.FeedbackID == uuid.Nil {
		return jobs.Permanent(errors.New("notify: forward_feedback: bad payload"))
	}
	ctx = audit.WithActor(ctx, audit.System(JobForwardFeedback))
	var f contracts.FeedbackItem
	err := s.inScope(ctx, j.TenantID, func(tx pgx.Tx) error {
		var err error
		f, err = s.st.feedback(ctx, tx, p.FeedbackID, false)
		return err
	})
	if apperr.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if f.ForwardedAt != nil {
		return nil
	}
	cfg := s.settings(ctx, uuid.Nil)
	workspace := "ops (no workspace)"
	if f.TenantID != nil {
		if prof, err := s.workspace(ctx, *f.TenantID); err == nil {
			workspace = prof.Name + " (" + prof.Slug + ")"
		} else {
			workspace = f.TenantID.String()
		}
	}
	user := f.UserName
	if user == "" {
		user = f.UserID.String()
	}
	if to := cfg.Feedback.ForwardTo; to != "" {
		data := map[string]string{"kind": f.Kind, "user": user, "user_email": f.UserEmail, "workspace": workspace,
			"severity": f.Severity, "app": f.App, "app_version": f.AppVersion, "page_url": f.PageURL, "text": f.Text,
			"feedback_id": f.ID.String(), "excerpt": excerpt(f.Text, 60), "action_url": s.opsURL(cfg)}
		if _, _, err := s.enqueue(ctx, outgoing{Channel: ChannelEmail, Template: TplFeedbackForward, Recipient: to, Data: data,
			DedupeKey: "feedback:" + f.ID.String()}); err != nil {
			return err
		}
	}
	if cfg.Feedback.ForwardChat {
		line := fmt.Sprintf("Owletly feedback · %s · %s\n%s (%s) in %s\n%s %s · %s\n\n%s\n\nRef %s",
			f.Severity, f.Kind, user, f.UserEmail, workspace, f.App, f.AppVersion, f.PageURL, excerpt(f.Text, 1500), f.ID)
		for _, c := range s.tr.chat {
			if err := c.Post(ctx, line); err != nil {
				return fmt.Errorf("notify: forward feedback to %s: %w", c.Name(), err)
			}
		}
	}
	return s.inScope(ctx, f.TenantID, func(tx pgx.Tx) error { return s.st.markForwarded(ctx, tx, f.ID, s.now()) })
}

// runDigest emails the day's digest of open reports to feedback.digest_to once a day, at digest_hour_dhaka.
func (s *service) runDigest(ctx context.Context, _ jobs.Job) error {
	cfg := s.settings(ctx, uuid.Nil)
	if cfg.Feedback.DigestTo == "" {
		return nil
	}
	now := s.now()
	if clock.InDhaka(now).Hour() != cfg.Feedback.DigestHourDhaka {
		return nil
	}
	ctx = audit.WithActor(ctx, audit.System(JobDigest))
	var open, recent, blockers int
	var lines []string
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE created_at > $1), count(*) FILTER (WHERE severity='blocker')
			FROM notify.feedback WHERE status IN ('new','triaged','in_progress')`, now.Add(-24*time.Hour)).Scan(&open, &recent, &blockers); err != nil {
			return err
		}
		items, err := s.st.listFeedback(ctx, tx, contracts.FeedbackQuery{Status: []string{"new"}, Limit: 30}, nil, nil, uuid.Nil)
		if err != nil {
			return err
		}
		for _, f := range items {
			lines = append(lines, fmt.Sprintf("• [%s] %s · %s (%s)", f.Severity, excerpt(f.Text, 90), f.UserEmail, f.ID.String()[:8]))
		}
		return nil
	})
	if err != nil || open == 0 {
		return err
	}
	date := clock.DhakaDate(now)
	_, _, err = s.enqueue(ctx, outgoing{Channel: ChannelEmail, Template: TplFeedbackDigest, Recipient: cfg.Feedback.DigestTo,
		DedupeKey: "feedback_digest:" + date, Data: map[string]string{"open": itoa(open), "new_24h": itoa(recent), "blockers": itoa(blockers),
			"lines": strings.Join(lines, "\n"), "date": date, "action_url": s.opsURL(cfg)}})
	return err
}

// --- ops (contracts.FeedbackDesk) -----------------------------------------------------------------------------

type desk struct{ s *service }

// ListFeedback implements contracts.FeedbackDesk.
func (d desk) ListFeedback(ctx context.Context, q contracts.FeedbackQuery) (contracts.FeedbackPage, error) {
	for _, st := range q.Status {
		if !oneOf(st, FeedbackStatuses) {
			return contracts.FeedbackPage{}, apperr.Invalid("invalid status", apperr.Field("status", "invalid", st))
		}
	}
	before, beforeID, err := decodeCursor(q.Cursor)
	if err != nil {
		return contracts.FeedbackPage{}, err
	}
	var out []contracts.FeedbackItem
	err = d.s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = d.s.st.listFeedback(ctx, tx, q, nil, before, beforeID)
		return err
	})
	if err != nil {
		return contracts.FeedbackPage{}, err
	}
	return page(out, q.Limit), nil
}

// GetFeedback implements contracts.FeedbackDesk.
func (d desk) GetFeedback(ctx context.Context, id uuid.UUID) (contracts.FeedbackItem, error) {
	var f contracts.FeedbackItem
	err := d.s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		f, err = d.s.st.feedback(ctx, tx, id, false)
		return err
	})
	return f, err
}

// FeedbackScreenshot implements contracts.FeedbackDesk.
func (d desk) FeedbackScreenshot(ctx context.Context, id uuid.UUID) (contracts.FeedbackScreenshot, error) {
	var sh contracts.FeedbackScreenshot
	err := d.s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		sh, err = d.s.st.screenshot(ctx, tx, id)
		return err
	})
	return sh, err
}

// TriageFeedback implements contracts.FeedbackDesk (audited; optionally tells the author).
func (d desk) TriageFeedback(ctx context.Context, id uuid.UUID, t contracts.FeedbackTriage) (contracts.FeedbackItem, error) {
	s := d.s
	var fes []apperr.FieldError
	if t.Status != nil && !oneOf(*t.Status, FeedbackStatuses) {
		fes = append(fes, apperr.Field("status", "invalid", strings.Join(FeedbackStatuses, ", ")))
	}
	if t.BugRef != nil && *t.BugRef != "" && !bugRefRe.MatchString(*t.BugRef) {
		fes = append(fes, apperr.Field("bug_ref", "invalid", "BUG-NNNN (kb/logbook/bugs.md)"))
	}
	if t.Assignee != nil && len(*t.Assignee) > 200 {
		fes = append(fes, apperr.Field("assignee", "invalid", "at most 200 characters"))
	}
	if t.Note != nil && len(*t.Note) > 2000 {
		fes = append(fes, apperr.Field("note", "invalid", "at most 2000 characters"))
	}
	if len(fes) > 0 {
		return contracts.FeedbackItem{}, apperr.Invalid("invalid triage", fes...)
	}
	now := s.now()
	actor := audit.ActorFrom(ctx)
	var before, after contracts.FeedbackItem
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var err error
		if before, err = s.st.feedback(ctx, tx, id, true); err != nil {
			return err
		}
		after = before
		if t.Status != nil {
			after.Status = *t.Status
		}
		if t.Assignee != nil {
			after.Assignee = strings.TrimSpace(*t.Assignee)
		}
		if t.BugRef != nil {
			after.BugRef = *t.BugRef
		}
		if t.Note != nil {
			after.TriageNote = strings.TrimSpace(*t.Note)
		}
		after.TriagedBy, after.TriagedAt, after.UpdatedAt = actor.String(), &now, now
		if err := s.st.triageFeedback(ctx, tx, after, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: before.TenantID, Action: "notify.feedback.triaged", Resource: "notify.feedback",
			ResourceID: id.String(), Before: map[string]any{"status": before.Status, "assignee": before.Assignee, "bug_ref": before.BugRef},
			After: map[string]any{"status": after.Status, "assignee": after.Assignee, "bug_ref": after.BugRef, "note": after.TriageNote != ""}})
	})
	if err != nil {
		return contracts.FeedbackItem{}, err
	}
	closed := after.Status == "resolved" || after.Status == "wont_fix" || after.Status == "duplicate"
	if t.NotifySubmitter && closed && after.Status != before.Status && after.TenantID != nil && after.UserEmail != "" {
		labels := map[string][2]string{"resolved": {"resolved", "সমাধান হয়েছে"}, "wont_fix": {"closed without a change", "পরিবর্তন ছাড়াই বন্ধ"},
			"duplicate": {"merged with an earlier report", "আগের একটি রিপোর্টের সাথে যুক্ত"}}
		loc := localeFor(after.Locale, "")
		label := labels[after.Status][0]
		if loc == "bn" {
			label = labels[after.Status][1]
		}
		uid := after.UserID
		data := map[string]string{"name": after.UserName, "excerpt": excerpt(after.Text, 80), "status_label": label, "note": after.TriageNote}
		if _, _, err := s.enqueue(ctx, outgoing{TenantID: after.TenantID, Channel: ChannelEmail, Template: TplFeedbackResolved,
			Recipient: after.UserEmail, UserID: &uid, Locale: loc, Data: data, DedupeKey: "feedback_closed:" + id.String() + ":" + after.Status}); err != nil {
			s.d.Log.Warn("notify: could not queue the feedback update", "feedback", id, "err", err)
		}
	}
	return d.GetFeedback(ctx, id)
}

// screenshotHandler serves a screenshot with headers that keep it inert (no sniffing, no script, attachment).
func serveImage(w http.ResponseWriter, sh contracts.FeedbackScreenshot) {
	w.Header().Set("Content-Type", sh.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Disposition", "inline; filename=\"screenshot\"")
	_, _ = w.Write(sh.Data)
}
