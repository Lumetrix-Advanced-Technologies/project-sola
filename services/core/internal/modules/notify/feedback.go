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
// workspace (tenant RLS; an operator's own report has no workspace), sorted automatically (D-1127, triage.go and
// triage_service.go: area, kind, severity, team, duplicates and clusters, context, the tester's acknowledgement,
// escalation), copied to the team by email (and to the team chat when the server configures one), and overridden in
// ops through contracts.FeedbackDesk and the notify manifest actions. Testers are told never to paste shoppers' data
// (A-09); the text is theirs.

// FeedbackInput is POST /v1/notify/feedback.
type FeedbackInput struct {
	Text       string                 `json:"text" ts:"!"`
	Kind       string                 `json:"kind" ts:"'bug' | 'idea' | 'other' | 'praise' | 'question'"`
	Severity   string                 `json:"severity" ts:"'blocker' | 'high' | 'low' | 'normal'"`
	PageURL    string                 `json:"page_url"`
	App        string                 `json:"app" ts:"! FeedbackApp"`
	AppVersion string                 `json:"app_version"`
	Locale     string                 `json:"locale"`
	Context    *FeedbackClientContext `json:"context,omitempty"`
}

// FeedbackClientContext is what the app knows when the report is sent: the person's last failed calls and script
// errors (the console keeps the last few; codes, request ids and routes only — never a query string or a body).
type FeedbackClientContext struct {
	RecentErrors []ClientError `json:"recent_errors,omitempty"`
}

// ClientError is one failed call (kind api) or uncaught script error (kind script) in the app.
type ClientError struct {
	At        string `json:"at,omitempty"`
	Kind      string `json:"kind" ts:"'api' | 'script'"`
	Status    int    `json:"status,omitempty"`
	Code      string `json:"code,omitempty"`
	RequestID string `json:"request_id,omitempty"`
	Method    string `json:"method,omitempty"`
	Route     string `json:"route,omitempty"`
	Message   string `json:"message,omitempty"`
}

var (
	errCodeRe   = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)
	requestIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	methods     = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}
)

// clientContext keeps the last 10 well-formed errors, scrubbed (an unusable entry is dropped, never refused: the report
// matters more than its context).
func clientContext(in *FeedbackClientContext) map[string]any {
	if in == nil || len(in.RecentErrors) == 0 {
		return nil
	}
	errs := in.RecentErrors
	if len(errs) > 10 {
		errs = errs[len(errs)-10:]
	}
	var out []map[string]any
	for _, e := range errs {
		if e.Kind != "api" && e.Kind != "script" {
			continue
		}
		row := map[string]any{"kind": e.Kind}
		if t, err := time.Parse(time.RFC3339, e.At); err == nil {
			row["at"] = t.UTC().Format(time.RFC3339)
		}
		if e.Status >= 100 && e.Status <= 599 {
			row["status"] = e.Status
		}
		if errCodeRe.MatchString(e.Code) {
			row["code"] = e.Code
		}
		if requestIDRe.MatchString(e.RequestID) {
			row["request_id"] = e.RequestID
		}
		if oneOf(strings.ToUpper(e.Method), methods) {
			row["method"] = strings.ToUpper(e.Method)
		}
		if r := routeOf(e.Route); r != "" {
			row["route"] = r
		}
		if m := scrub(e.Message, 200); m != "" {
			row["message"] = m
		}
		out = append(out, row)
	}
	if len(out) == 0 {
		return nil
	}
	return map[string]any{"recent_errors": out}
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
		Locale: in.Locale, UserAgent: clip(userAgent, 300), Status: "new", CreatedAt: now, UpdatedAt: now,
		ReportedKind: in.Kind, ReportedSeverity: in.Severity, TriageSource: "pending", Context: map[string]any{}}
	// D-1127: sorted at once by Owletly's own rules (triage.go), so the tester's acknowledgement can say where it went
	auto := s.d.Flags.Enabled(ctx, uuid.Nil, FlagFeedbackAutoTriage)
	if auto {
		s.autoClassify(&f, cfg)
	}
	if in.AppVersion != "" {
		f.Context["app_version"] = in.AppVersion
	}
	if page := routeOf(in.PageURL); page != "" {
		f.Context["page"] = page
	}
	if cc := clientContext(in.Context); cc != nil {
		f.Context["client"] = cc
	}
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
		if auto { // the triage job clusters it, acknowledges by email, escalates, then forwards the team's copy
			_, err = s.d.Jobs.EnqueueTx(ctx, tx, triageJob(f.ID, tenant))
			return err
		}
		return s.queueForward(ctx, tx, f)
	})
	if err != nil {
		return contracts.FeedbackItem{}, err
	}
	s.feedback.WithLabelValues(f.Severity).Inc()
	f.Update = testerUpdate(f, "received", &now, nil)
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
		forTester(&out[i])
	}
	return page(out, q.Limit), nil
}

// forTester strips what stays in ops: the triage's internals, the context, other reports' ids.
func forTester(f *contracts.FeedbackItem) {
	f.UserAgent, f.Assignee, f.TriagedBy = "", "", "" // internal triage fields stay in ops
	f.Context, f.ClusterID, f.DuplicateOf, f.Similarity, f.SeverityReasons = nil, nil, nil, 0, nil
	f.TriageSource, f.AutoTriagedAt, f.ReportedKind, f.ReportedSeverity = "", nil, "", ""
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
	triage := ""
	if f.TriageSource == "auto" || f.TriageSource == "human" {
		triage = fmt.Sprintf("Sorted automatically: %s in %s → %s team, %s", f.Kind, areaLabel(f.Area, "en"), teamLabel(f.Team, "en"), f.Severity)
		if len(f.SeverityReasons) > 0 {
			triage += " (" + strings.Join(f.SeverityReasons, ", ") + ")"
		}
		if f.ClusterID != nil {
			var reports int
			_ = s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
				return tx.QueryRow(ctx, `SELECT reports FROM notify.feedback_clusters WHERE id = $1`, *f.ClusterID).Scan(&reports)
			})
			triage += fmt.Sprintf(". Cluster of %d report(s)", reports)
			if f.DuplicateOf != nil {
				triage += ", a duplicate of " + f.DuplicateOf.String()
			}
		}
		triage += "."
	}
	if to := cfg.Feedback.ForwardTo; to != "" {
		data := map[string]string{"kind": f.Kind, "user": user, "user_email": f.UserEmail, "workspace": workspace,
			"severity": f.Severity, "app": f.App, "app_version": f.AppVersion, "page_url": f.PageURL, "text": f.Text,
			"feedback_id": f.ID.String(), "excerpt": excerpt(f.Text, 60), "action_url": s.opsURL(cfg), "triage": triage}
		if _, _, err := s.enqueue(ctx, outgoing{Channel: ChannelEmail, Template: TplFeedbackForward, Recipient: to, Data: data,
			DedupeKey: "feedback:" + f.ID.String()}); err != nil {
			return err
		}
	}
	if cfg.Feedback.ForwardChat {
		line := fmt.Sprintf("Owletly feedback · %s · %s\n%s (%s) in %s\n%s %s · %s\n\n%s\n\n%sRef %s",
			f.Severity, f.Kind, user, f.UserEmail, workspace, f.App, f.AppVersion, f.PageURL, excerpt(f.Text, 1500), lineIf(triage), f.ID)
		for _, c := range s.tr.chat {
			if err := c.Post(ctx, line); err != nil {
				return fmt.Errorf("notify: forward feedback to %s: %w", c.Name(), err)
			}
		}
	}
	return s.inScope(ctx, f.TenantID, func(tx pgx.Tx) error { return s.st.markForwarded(ctx, tx, f.ID, s.now()) })
}

// feedbackDigestCatchUpHours is how long after digest_hour_dhaka a run still sends the day's digest: jobs.Every
// schedules the next run an hour after the last one finished, so run times creep and the exact hour can be skipped
// (as pilot's BUG-1427). The per-date dedupe keys send it once.
const feedbackDigestCatchUpHours = 3

// inDigestWindow reports whether a local hour is the digest hour or one of the catch-up hours after it. The window
// never wraps past midnight: the dedupe key is the Dhaka date, so a wrapped run would send the next day's digest early.
func inDigestWindow(hour, digestHour int) bool {
	return hour >= digestHour && hour < digestHour+feedbackDigestCatchUpHours
}

// runDigest emails the day's digest once a day, at digest_hour_dhaka or within the catch-up hours after it: the clusters that appeared since the last
// digest (D-1127: no person sorts reports, so the teams read what is new), to each team's queue (feedback.teams.<team>
// .queue_to, that team's clusters) and to feedback.digest_to (all of them, by team), with the open counts.
func (s *service) runDigest(ctx context.Context, _ jobs.Job) error {
	cfg := s.settings(ctx, uuid.Nil)
	teamAddr := map[string]string{}
	for t, a := range cfg.Feedback.Teams {
		if a.QueueTo != "" && oneOf(t, FeedbackTeams) {
			teamAddr[t] = a.QueueTo
		}
	}
	if cfg.Feedback.DigestTo == "" && len(teamAddr) == 0 {
		return nil
	}
	now := s.now()
	if !inDigestWindow(clock.InDhaka(now).Hour(), cfg.Feedback.DigestHourDhaka) {
		return nil
	}
	ctx = audit.WithActor(ctx, audit.System(JobDigest))
	type counts struct{ open, recent, blockers int }
	all := counts{}
	perTeam := map[string]*counts{}
	var fresh []FeedbackCluster
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT team, count(*), count(*) FILTER (WHERE created_at > $1), count(*) FILTER (WHERE severity='blocker')
			FROM notify.feedback WHERE status IN ('new','triaged','in_progress') GROUP BY team`, now.Add(-24*time.Hour))
		if err != nil {
			return err
		}
		for rows.Next() {
			var t string
			var c counts
			if err := rows.Scan(&t, &c.open, &c.recent, &c.blockers); err != nil {
				rows.Close()
				return err
			}
			perTeam[t] = &c
			all.open, all.recent, all.blockers = all.open+c.open, all.recent+c.recent, all.blockers+c.blockers
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		crow, err := tx.Query(ctx, `SELECT `+clusterCols+` FROM notify.feedback_clusters c WHERE c.digested_at IS NULL
			ORDER BY c.created_at LIMIT 300`)
		if err != nil {
			return err
		}
		defer crow.Close()
		for crow.Next() {
			c, err := scanCluster(crow)
			if err != nil {
				return err
			}
			fresh = append(fresh, c)
		}
		return crow.Err()
	})
	if err != nil || (all.open == 0 && len(fresh) == 0) {
		return err
	}
	date := clock.DhakaDate(now)
	link := s.opsURL(cfg) + "/feedback"
	for team, addr := range teamAddr {
		var mine []FeedbackCluster
		for _, c := range fresh {
			if c.Team == team {
				mine = append(mine, c)
			}
		}
		tc := perTeam[team]
		if tc == nil {
			tc = &counts{}
		}
		if tc.open == 0 && len(mine) == 0 {
			continue
		}
		if _, _, err := s.enqueue(ctx, outgoing{Channel: ChannelEmail, Template: TplFeedbackDigest, Recipient: addr,
			DedupeKey: "feedback_digest:" + team + ":" + date, Data: map[string]string{"team": teamLabel(team, "en"),
				"open": itoa(tc.open), "new_24h": itoa(tc.recent), "blockers": itoa(tc.blockers), "lines": digestLines(mine, false),
				"date": date, "action_url": link}}); err != nil {
			return err
		}
	}
	if cfg.Feedback.DigestTo != "" {
		if _, _, err := s.enqueue(ctx, outgoing{Channel: ChannelEmail, Template: TplFeedbackDigest, Recipient: cfg.Feedback.DigestTo,
			DedupeKey: "feedback_digest:" + date, Data: map[string]string{"open": itoa(all.open), "new_24h": itoa(all.recent),
				"blockers": itoa(all.blockers), "lines": digestLines(fresh, true), "date": date, "action_url": link}}); err != nil {
			return err
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	idsDone := make([]uuid.UUID, len(fresh))
	for i, c := range fresh {
		idsDone[i] = c.ID
	}
	return s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE notify.feedback_clusters SET digested_at = $2 WHERE id = ANY($1)`, idsDone, now)
		return err
	})
}

func lineIf(s string) string {
	if s == "" {
		return ""
	}
	return s + "\n\n"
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

// TriageFeedback implements contracts.FeedbackDesk: a person's triage of one report (audited). Kind, severity, area
// and team override the automatic triage; the status flow sets fixed_at and released_at; the tester sees each status
// change in the app and gets an email for fixed and released (and for the closing statuses when NotifySubmitter).
func (d desk) TriageFeedback(ctx context.Context, id uuid.UUID, t contracts.FeedbackTriage) (contracts.FeedbackItem, error) {
	s := d.s
	fes := validateTriageFields(t.Kind, t.Severity, t.Area, t.Team, t.ReleasedIn)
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
	cfg := s.settings(ctx, uuid.Nil)
	var before, after contracts.FeedbackItem
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('notify.feedback_triage'))`); err != nil {
			return err
		}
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
		if t.ReleasedIn != nil {
			after.ReleasedIn = *t.ReleasedIn
		}
		human := false
		for _, p := range []struct {
			dst *string
			v   *string
		}{{&after.Kind, t.Kind}, {&after.Severity, t.Severity}, {&after.Area, t.Area}, {&after.Team, t.Team}} {
			if p.v != nil && *p.dst != *p.v {
				*p.dst, human = *p.v, true
			}
		}
		if t.Area != nil && t.Team == nil && after.Area != before.Area {
			after.Team = teamFor(after.Area, cfg.Feedback.Routing)
		}
		if human {
			after.TriageSource = "human"
		}
		statusDates(&after, now)
		after.TriagedBy, after.TriagedAt, after.UpdatedAt = actor.String(), &now, now
		update := ""
		if after.Status != before.Status {
			update = testerUpdateFor(after.Status)
		}
		if err := s.st.triageFeedback(ctx, tx, after, update, now); err != nil {
			return err
		}
		if after.Status != before.Status {
			if err := s.statusEmailTx(ctx, tx, after, t.NotifySubmitter); err != nil {
				return err
			}
		}
		if after.ClusterID != nil && (human || after.Status != before.Status) {
			c, err := s.st.cluster(ctx, tx, *after.ClusterID, true)
			if err != nil && !apperr.IsNotFound(err) {
				return err
			}
			if err == nil {
				if _, err := s.recompute(ctx, tx, &c, cfg, now); err != nil {
					return err
				}
				if needsEscalation(c) {
					if err := s.queueEscalation(ctx, tx, c); err != nil {
						return err
					}
				}
			}
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: before.TenantID, Action: "notify.feedback.triaged", Resource: "notify.feedback",
			ResourceID: id.String(), Before: map[string]any{"status": before.Status, "assignee": before.Assignee, "bug_ref": before.BugRef,
				"kind": before.Kind, "severity": before.Severity, "area": before.Area, "team": before.Team},
			After: map[string]any{"status": after.Status, "assignee": after.Assignee, "bug_ref": after.BugRef, "note": after.TriageNote != "",
				"kind": after.Kind, "severity": after.Severity, "area": after.Area, "team": after.Team, "released_in": after.ReleasedIn}})
	})
	if err != nil {
		return contracts.FeedbackItem{}, err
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
