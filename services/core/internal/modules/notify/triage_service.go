package notify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// The automatic triage at work (D-1127): the job that clusters each report, attaches its context, acknowledges the
// tester and escalates; the clusters ops' triage board shows (with a person's override); the tester's in-app updates.
//
//	submit (feedback.go) ── rules (triage.go): kind, severity, area, team ──► the tester's acknowledgement (in-app)
//	  └─ job notify.triage_feedback (platform transaction, one at a time):
//	       nearest open report by local text similarity → its cluster, or a new one; a near-copy is a duplicate
//	       context (versions, the tester's recent errors, the workspace's failed jobs) · status triaged
//	       acknowledgement email (feedback preference) · the team's copy (notify.forward_feedback)
//	       cluster at high or blocker for the first time → notify.escalate_feedback: on-call email (+ SMS when
//	       critical) and the on-call chat, at once, any hour
//	  ops board (actions notify.feedback_clusters / _cluster / _cluster_update / _cluster_merge / feedback_move):
//	       a person overrides area, kind, severity, team, title; moves the cluster through in_progress → fixed →
//	       released; every tester in it is told (in the app; by email for fixed and released)
//	  daily: the digest of new clusters, per team queue and for everyone (feedback.go runDigest)

// Flag, events, jobs.
const (
	FlagFeedbackAutoTriage = "notify.feedback_auto_triage"

	EventFeedbackTriaged   = "notify.feedback.triaged"
	EventFeedbackEscalated = "notify.feedback.escalated"

	JobTriageFeedback   = "notify.triage_feedback"
	JobEscalateFeedback = "notify.escalate_feedback"
	JobTriageSweep      = "notify.feedback_triage_sweep"
)

// Environment of the on-call alert channel: the Telegram group Alertmanager pages (kb/runbooks/monitoring.md §3).
const (
	envOncallTGToken  = "OWLETLY_ALERT_TELEGRAM_BOT_TOKEN"
	envOncallTGChatID = "OWLETLY_ALERT_TELEGRAM_CHAT_ID"
)

// FeedbackTeam is one team's addresses (settings feedback.teams.<team>).
type FeedbackTeam struct {
	QueueTo  string `json:"queue_to"`  // the team's queue: its daily digest of new clusters
	OncallTo string `json:"oncall_to"` // the team's on-call: escalations
}

func teamEnum() []any {
	out := make([]any, len(FeedbackTeams))
	for i, t := range FeedbackTeams {
		out[i] = t
	}
	return out
}

func areaEnum() []any {
	areas := FeedbackAreas()
	out := make([]any, len(areas))
	for i, a := range areas {
		out[i] = a
	}
	return out
}

func feedbackTeamsSchema() map[string]any {
	addr := func(desc string) map[string]any {
		return str(desc, map[string]any{"pattern": `^([^@\s<>]+@[^@\s<>]+\.[^@\s<>]+)?$`, "maxLength": 254})
	}
	props := map[string]any{}
	for _, t := range FeedbackTeams {
		props[t] = map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
			"queue_to":  addr("The " + teamLabel(t, "en") + " team's queue: its daily digest of new clusters."),
			"oncall_to": addr("The " + teamLabel(t, "en") + " team's on-call address for escalations (empty = feedback.oncall_to)."),
		}}
	}
	return map[string]any{"type": "object", "additionalProperties": false, "properties": props,
		"description": "Each team's queue and on-call addresses (the teams name them, D-1127)."}
}

// triageState holds the triage's metrics and the on-call chat.
type triageState struct {
	oncall    []messaging.ChatForwarder // the on-call alert channel; none: the team's feedback chat
	triaged   *prometheus.CounterVec
	escalated *prometheus.CounterVec
}

func newTriageState(d *module.Deps, oncall []messaging.ChatForwarder) *triageState {
	return &triageState{oncall: oncall,
		triaged:   d.Metrics.Counter(ModuleID, "feedback_triaged_total", "Feedback reports triaged automatically, by kind, severity and team", "kind", "severity", "team"),
		escalated: d.Metrics.Counter(ModuleID, "feedback_escalations_total", "Feedback clusters escalated to on-call, by team and severity", "team", "severity"),
	}
}

// oncallChatFromEnv is the on-call Telegram group (the same bot and group as Alertmanager's), when the server has it.
func oncallChatFromEnv() []messaging.ChatForwarder {
	return messaging.ChatForwarders(messaging.FeedbackForwardConfig{TelegramBotToken: os.Getenv(envOncallTGToken),
		TelegramChatID: os.Getenv(envOncallTGChatID), TelegramURL: os.Getenv(messaging.EnvFeedbackTGEndpoint)}, nil)
}

func (s *service) thresholds(cfg Settings) thresholds {
	pct := func(v, def int) float64 {
		if v <= 0 {
			v = def
		}
		return float64(v) / 100
	}
	return thresholds{Cluster: pct(cfg.Feedback.ClusterSimilarityPercent, 45), Duplicate: pct(cfg.Feedback.DuplicateSimilarityPercent, 85),
		CrossArea: pct(cfg.Feedback.CrossAreaSimilarityPercent, 70)}
}

// --- the triage job -----------------------------------------------------------------------------------------------

// autoClassify applies the rules to a new report (submit) or an old one the sweep picks up.
func (s *service) autoClassify(f *contracts.FeedbackItem, cfg Settings) classification {
	c := classify(classifyInput{Text: f.Text, ReportedKind: f.ReportedKind, ReportedSeverity: f.ReportedSeverity, App: f.App,
		PageURL: f.PageURL}, cfg.Feedback.Routing)
	f.Kind, f.Severity, f.SeverityReasons, f.Area, f.Team, f.TriageSource = c.Kind, c.Severity, c.Reasons, c.Area, c.Team, "auto"
	if f.Context == nil {
		f.Context = map[string]any{}
	}
	f.Context["area_source"] = c.AreaSource
	if len(c.TextAreas) > 0 {
		f.Context["text_areas"] = c.TextAreas
	}
	return c
}

// serverContext is what the server knows around a report: its own build and the workspace's background jobs that
// failed in the two hours before it (kind, attempts, a scrubbed error: never a payload).
func (s *service) serverContext(ctx context.Context, f contracts.FeedbackItem) map[string]any {
	out := map[string]any{}
	if s.d.Platform != nil && s.d.Platform.System != nil {
		if v := s.d.Platform.System.Info().Version; v != "" {
			out["server_version"] = v
		}
	}
	if f.TenantID == nil {
		return out
	}
	var failed []map[string]any
	for _, st := range []string{"dead", "failed"} {
		js, err := s.d.Jobs.List(ctx, jobs.Filter{TenantID: f.TenantID, Status: st, Limit: 50})
		if err != nil {
			s.d.Log.Warn("notify: feedback context: jobs unreadable", "err", err)
			break
		}
		for _, j := range js {
			if j.UpdatedAt.Before(f.CreatedAt.Add(-2*time.Hour)) || j.UpdatedAt.After(f.CreatedAt.Add(5*time.Minute)) || len(failed) >= 5 {
				continue
			}
			failed = append(failed, map[string]any{"kind": j.Kind, "status": j.Status, "attempts": j.Attempts,
				"at": j.UpdatedAt.UTC().Format(time.RFC3339), "error": scrub(j.LastError, 160)})
		}
	}
	if len(failed) > 0 {
		out["failed_jobs"] = failed
	}
	return out
}

func (s *service) runTriageFeedback(ctx context.Context, j jobs.Job) error {
	var p struct {
		FeedbackID uuid.UUID `json:"feedback_id"`
	}
	if err := j.Decode(&p); err != nil || p.FeedbackID == uuid.Nil {
		return jobs.Permanent(errors.New("notify: triage_feedback: bad payload"))
	}
	ctx = audit.WithActor(ctx, audit.System(JobTriageFeedback))
	f, err := db.PlatformRead(ctx, s.d.DB, func(tx pgx.Tx) (contracts.FeedbackItem, error) { return s.st.feedback(ctx, tx, p.FeedbackID, false) })
	if apperr.IsNotFound(err) {
		return nil
	}
	if err != nil || f.AutoTriagedAt != nil {
		return err
	}
	if !s.d.Flags.Enabled(ctx, uuid.Nil, FlagFeedbackAutoTriage) {
		// automatic triage is off: the team still gets its copy; the report waits for a person (or the switch)
		return s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error { return s.queueForward(ctx, tx, f) })
	}
	server := s.serverContext(ctx, f)
	cfg := s.settings(ctx, uuid.Nil)
	th := s.thresholds(cfg)
	now := s.now()
	var triaged *contracts.FeedbackItem
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		// one triage at a time: two similar reports arriving together must not open two clusters
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('notify.feedback_triage'))`); err != nil {
			return err
		}
		f, err := s.st.feedback(ctx, tx, p.FeedbackID, true)
		if err != nil || f.AutoTriagedAt != nil {
			return err
		}
		fresh := f.TriageSource == "auto" && now.Sub(f.CreatedAt) < 24*time.Hour // sent since automatic triage: acknowledge
		if f.TriageSource == "pending" {
			s.autoClassify(&f, cfg) // a report from before automatic triage (the sweep)
		}
		if f.Context == nil {
			f.Context = map[string]any{}
		}
		for k, v := range server {
			f.Context[k] = v
		}
		var c *FeedbackCluster
		if oneOf(f.Status, []string{"new", "triaged", "in_progress"}) {
			if c, err = s.clusterFor(ctx, tx, &f, cfg, th, now); err != nil {
				return err
			}
		}
		f.AutoTriagedAt = &now
		if err := s.st.saveAutoTriage(ctx, tx, f, now); err != nil {
			return err
		}
		if c != nil {
			if _, err := s.recompute(ctx, tx, c, cfg, now); err != nil {
				return err
			}
			// a report sent more than a day ago (the sweep's backfill of reports from before automatic triage, or
			// while it was off) never pages on-call: the board and the digest show it
			if needsEscalation(*c) && now.Sub(f.CreatedAt) < 24*time.Hour {
				if err := s.queueEscalation(ctx, tx, *c); err != nil {
					return err
				}
			}
		}
		if f.ForwardedAt == nil {
			if err := s.queueForward(ctx, tx, f); err != nil {
				return err
			}
		}
		if fresh {
			if err := s.acknowledgeTx(ctx, tx, f); err != nil {
				return err
			}
		}
		data := map[string]any{"feedback_id": f.ID, "kind": f.Kind, "severity": f.Severity, "area": f.Area, "team": f.Team,
			"duplicate": f.DuplicateOf != nil}
		if c != nil {
			data["cluster_id"] = c.ID
		}
		ev, err := events.New(deref(f.TenantID), EventFeedbackTriaged, f.ID.String(), data)
		if err != nil {
			return err
		}
		if err := s.d.Bus.PublishTx(ctx, tx, ev); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: f.TenantID, Action: "notify.feedback.auto_triaged", Resource: "notify.feedback",
			ResourceID: f.ID.String(), After: data}); err != nil {
			return err
		}
		triaged = &f
		return nil
	})
	if err != nil || triaged == nil {
		return err
	}
	s.tri.triaged.WithLabelValues(triaged.Kind, triaged.Severity, triaged.Team).Inc()
	return nil
}

// clusterFor puts f into the cluster of its nearest open report, or a new one, and applies a person's override of
// that cluster to it. It returns the cluster (locked).
func (s *service) clusterFor(ctx context.Context, tx pgx.Tx, f *contracts.FeedbackItem, cfg Settings, th thresholds, now time.Time) (*FeedbackCluster, error) {
	window := cfg.Feedback.ClusterWindowDays
	if window <= 0 {
		window = 30
	}
	self := candidate{ID: f.ID.String(), UserID: f.UserID.String(), Area: f.Area, Kind: f.Kind, feat: featuresOf(f.Text), CreatedAt: f.CreatedAt.Unix()}
	rows, err := s.st.triageCandidates(ctx, tx, f.ID, now.AddDate(0, 0, -window), false, 1000)
	if err != nil {
		return nil, err
	}
	m := bestMatch(self, plain(rows), th)
	if m.Candidate == nil {
		// not like any open report: like a fixed one? (a possible regression, for the people looking at it)
		closed, err := s.st.triageCandidates(ctx, tx, f.ID, now.AddDate(0, 0, -window), true, 300)
		if err != nil {
			return nil, err
		}
		if cm := bestMatch(self, plain(closed), th); cm.Candidate != nil {
			for _, r := range closed {
				if r.ID == cm.Candidate.ID {
					f.Context["similar_closed"] = map[string]any{"cluster_id": r.ClusterID, "status": r.ClusterStatus,
						"released_in": r.ReleasedIn, "similarity": cm.Similarity}
				}
			}
		}
	}
	var c FeedbackCluster
	if m.Candidate != nil {
		cid, _ := uuid.Parse(m.Candidate.ClusterID)
		if c, err = s.st.cluster(ctx, tx, cid, true); err != nil {
			return nil, err
		}
		f.Similarity = m.Similarity
		if m.Duplicate {
			dup, _ := uuid.Parse(m.Candidate.ID)
			f.DuplicateOf = &dup
		}
	} else {
		c = FeedbackCluster{ID: ids.New(), Title: clusterTitle(f.Text), Area: f.Area, Kind: f.Kind, Severity: f.Severity,
			SeverityReasons: f.SeverityReasons, Team: f.Team, Status: "triaged", FirstSeen: f.CreatedAt, LastSeen: f.CreatedAt, CreatedAt: now, UpdatedAt: now}
		if err := s.st.insertCluster(ctx, tx, c); err != nil {
			return nil, err
		}
	}
	if c.OverriddenAt != nil { // a person decided what this cluster is: its reports follow
		f.Area, f.Kind, f.Team, f.Severity = c.Area, c.Kind, c.Team, c.Severity
	}
	f.ClusterID = &c.ID
	if f.Status == "new" {
		f.Status = "triaged"
		if c.Status == "in_progress" {
			f.Status = "in_progress"
		}
	}
	return &c, nil
}

func plain(rows []candidateRow) []candidate {
	out := make([]candidate, len(rows))
	for i, r := range rows {
		out[i] = r.candidate
	}
	return out
}

// clusterTitle is the first report's text, shortened (ops renames it when it reads badly).
func clusterTitle(text string) string {
	t := excerpt(cleanText(text), 120)
	if t == "" {
		t = "Feedback"
	}
	return t
}

// --- the tester's acknowledgement and updates ---------------------------------------------------------------------

// testerUpdate builds the in-app update of a stored report (nil when it has none).
func testerUpdate(f contracts.FeedbackItem, code string, at, seen *time.Time) *contracts.FeedbackUpdate {
	if code == "" || at == nil {
		return nil
	}
	return &contracts.FeedbackUpdate{Code: code, Message: testerMessage(code, f.Kind, f.Severity, f.Area, f.Team, f.ReleasedIn, localeFor(f.Locale, "")),
		At: *at, Unread: seen == nil || seen.Before(*at)}
}

// enqueueTx is enqueue inside the caller's transaction (the message and the change that causes it commit together).
func (s *service) enqueueTx(ctx context.Context, tx pgx.Tx, o outgoing) (Message, bool, error) {
	if err := s.d.RefuseIfKilled(ctx, deref(o.TenantID)); err != nil {
		return Message{}, false, err
	}
	cfg := s.settings(ctx, deref(o.TenantID))
	o.Defaults = cfg
	m, _, err := s.prepare(ctx, tx, o, false)
	if err != nil {
		return Message{}, false, err
	}
	out, created, err := s.st.insertMessage(ctx, tx, m)
	if err != nil || !created {
		return out, created, err
	}
	if m.Status != StatusQueued {
		s.sent.WithLabelValues(m.Channel, m.Status).Inc()
		return out, true, nil
	}
	return out, true, s.schedule(ctx, tx, m, cfg)
}

// emailTesterTx emails the tester (a member of a workspace who did not turn feedback email off). A report without a
// usable address is skipped, never an error.
func (s *service) emailTesterTx(ctx context.Context, tx pgx.Tx, f contracts.FeedbackItem, tpl string, data map[string]string, dedupe string) error {
	if f.TenantID == nil || f.UserEmail == "" {
		return nil
	}
	prefs, _, err := s.st.preferences(ctx, tx, *f.TenantID, f.UserID)
	if err != nil {
		return err
	}
	if !prefs.wants(ChannelEmail, CatFeedback) {
		return nil
	}
	uid := f.UserID
	if data["name"] == "" {
		data["name"] = f.UserName
	}
	_, _, err = s.enqueueTx(ctx, tx, outgoing{TenantID: f.TenantID, Channel: ChannelEmail, Template: tpl, Recipient: f.UserEmail,
		UserID: &uid, Locale: localeFor(f.Locale, prefs.Locale), Data: data, DedupeKey: dedupe})
	if err != nil && apperr.From(err).Code == "validation_failed" {
		s.d.Log.Info("notify: tester not emailed (no valid address)", "feedback", f.ID)
		return nil
	}
	return err
}

// acknowledgeTx emails the acknowledgement (the in-app one was set when the report was sent).
func (s *service) acknowledgeTx(ctx context.Context, tx pgx.Tx, f contracts.FeedbackItem) error {
	loc := localeFor(f.Locale, "")
	cfg := s.settings(ctx, deref(f.TenantID))
	return s.emailTesterTx(ctx, tx, f, TplFeedbackReceived, map[string]string{"excerpt": excerpt(cleanText(f.Text), 120),
		"message": testerMessage("received", f.Kind, f.Severity, f.Area, f.Team, "", loc), "action_url": s.consoleURL(cfg)},
		"feedback_ack:"+f.ID.String())
}

var statusEmailLabels = map[string][2]string{
	"resolved":  {"resolved", "সমাধান হয়েছে"},
	"wont_fix":  {"closed without a change", "পরিবর্তন ছাড়াই বন্ধ"},
	"duplicate": {"merged with an earlier report", "আগের একটি রিপোর্টের সাথে যুক্ত"},
	"fixed":     {"fixed (the fix comes with the next update)", "ঠিক করা হয়েছে (পরের আপডেটে পাবেন)"},
	"released":  {"fixed and released", "ঠিক করে চালু করা হয়েছে"},
}

// statusEmailTx tells the tester their report's new status by email: always for fixed and released, for the other
// closing statuses when the person triaging asked (notify).
func (s *service) statusEmailTx(ctx context.Context, tx pgx.Tx, f contracts.FeedbackItem, notify bool) error {
	auto := f.Status == "fixed" || f.Status == "released"
	closing := f.Status == "resolved" || f.Status == "wont_fix" || f.Status == "duplicate"
	if !auto && !(notify && closing) {
		return nil
	}
	loc := localeFor(f.Locale, "")
	label := statusEmailLabels[f.Status][0]
	if loc == "bn" {
		label = statusEmailLabels[f.Status][1]
	}
	note := f.TriageNote
	if note == "" && auto {
		note = testerMessage(f.Status, f.Kind, f.Severity, f.Area, f.Team, f.ReleasedIn, loc)
	}
	return s.emailTesterTx(ctx, tx, f, TplFeedbackResolved, map[string]string{"excerpt": excerpt(cleanText(f.Text), 80),
		"status_label": label, "note": note}, "feedback_closed:"+f.ID.String()+":"+f.Status)
}

// markFeedbackSeen records that the person read their reports' updates (the console's badge): their own reports in
// this workspace (RLS), or an operator's own reports without a workspace.
func (s *service) markFeedbackSeen(ctx context.Context, tenant *uuid.UUID, user uuid.UUID) (int64, error) {
	var n int64
	now := s.now()
	err := s.inScope(ctx, tenant, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE notify.feedback SET tester_seen_at = $3
			WHERE user_id = $1 AND tenant_id IS NOT DISTINCT FROM $2 AND tester_update_at IS NOT NULL
			  AND (tester_seen_at IS NULL OR tester_seen_at < tester_update_at)`, user, tenant, now)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

// --- escalation ---------------------------------------------------------------------------------------------------

// oncallAddress: the team's on-call, else feedback.oncall_to, else the team's copy address.
func oncallAddress(cfg Settings, team string) string {
	if t, ok := cfg.Feedback.Teams[team]; ok && t.OncallTo != "" {
		return t.OncallTo
	}
	if cfg.Feedback.OncallTo != "" {
		return cfg.Feedback.OncallTo
	}
	return cfg.Feedback.ForwardTo
}

// critical escalations also text the on-call phones: a blocker, or someone's data at risk.
func critical(c FeedbackCluster) bool {
	if c.Severity == "blocker" {
		return true
	}
	for _, r := range c.SeverityReasons {
		if r == "security" || r == "data_loss" {
			return true
		}
	}
	return false
}

func (s *service) runEscalateFeedback(ctx context.Context, j jobs.Job) error {
	var p struct {
		ClusterID uuid.UUID `json:"cluster_id"`
		Severity  string    `json:"severity"`
	}
	if err := j.Decode(&p); err != nil || p.ClusterID == uuid.Nil {
		return jobs.Permanent(errors.New("notify: escalate_feedback: bad payload"))
	}
	ctx = audit.WithActor(ctx, audit.System(JobEscalateFeedback))
	var c FeedbackCluster
	var latest contracts.FeedbackItem
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		if c, err = s.st.cluster(ctx, tx, p.ClusterID, false); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT app, app_version, page_url FROM notify.feedback WHERE cluster_id = $1
			ORDER BY created_at DESC LIMIT 1`, c.ID).Scan(&latest.App, &latest.AppVersion, &latest.PageURL)
	})
	if apperr.IsNotFound(err) || errors.Is(err, pgx.ErrNoRows) {
		return nil // merged away or emptied since
	}
	if err != nil {
		return err
	}
	if !needsEscalation(c) {
		return nil // already escalated at this severity, or a person lowered it
	}
	cfg := s.settings(ctx, uuid.Nil)
	reasons := strings.Join(c.SeverityReasons, ", ")
	if reasons == "" {
		reasons = "the reported severity"
	}
	opsLink := s.opsURL(cfg) + "/feedback?cluster=" + c.ID.String()
	data := map[string]string{"severity": strings.ToUpper(c.Severity), "team": teamLabel(c.Team, "en"), "area": areaLabel(c.Area, "en"),
		"kind": c.Kind, "title": c.Title, "reasons": reasons, "reports": itoa(c.Reports), "workspaces": itoa(c.Workspaces),
		"app": latest.App, "app_version": latest.AppVersion, "page": routeOf(latest.PageURL), "cluster_id": c.ID.String(),
		"short_ref": c.ID.String()[len(c.ID.String())-8:], "action_url": opsLink}
	if to := oncallAddress(cfg, c.Team); to != "" {
		if _, _, err := s.enqueue(ctx, outgoing{Channel: ChannelEmail, Template: TplFeedbackEscalation, Recipient: to, Data: data,
			DedupeKey: "feedback_escalation:" + c.ID.String() + ":" + c.Severity}); err != nil {
			return err
		}
	}
	if critical(c) {
		for _, ph := range cfg.Feedback.OncallPhones {
			if _, _, err := s.enqueue(ctx, outgoing{Channel: ChannelSMS, Template: TplFeedbackEscalation, Recipient: ph, Data: data,
				DedupeKey: clip("feedback_escalation_sms:"+c.ID.String()+":"+c.Severity+":"+ph, 200)}); err != nil &&
				apperr.From(err).Code != "validation_failed" {
				return err
			}
		}
	}
	chat := s.tri.oncall
	if len(chat) == 0 && cfg.Feedback.ForwardChat {
		chat = s.tr.chat // no on-call group on this server: the team's feedback chat
	}
	line := fmt.Sprintf("ON-CALL · Owletly feedback · %s · %s · %s\n%s\n%d report(s) from %d workspace(s) · why: %s\nTriage: %s\nRef %s",
		strings.ToUpper(c.Severity), teamLabel(c.Team, "en"), areaLabel(c.Area, "en"), c.Title, c.Reports, c.Workspaces, reasons, opsLink, c.ID)
	for _, ch := range chat {
		if err := ch.Post(ctx, line); err != nil {
			return fmt.Errorf("notify: escalate feedback to %s: %w", ch.Name(), err)
		}
	}
	now := s.now()
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE notify.feedback_clusters SET escalated_severity = $2, escalated_at = $3, updated_at = $3
			WHERE id = $1`, c.ID, c.Severity, now); err != nil {
			return err
		}
		ev, err := events.New(uuid.Nil, EventFeedbackEscalated, c.ID.String(), map[string]any{"cluster_id": c.ID, "severity": c.Severity,
			"team": c.Team, "area": c.Area, "reports": c.Reports})
		if err != nil {
			return err
		}
		if err := s.d.Bus.PublishTx(ctx, tx, ev); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "notify.feedback_cluster.escalated", Resource: "notify.feedback_cluster",
			ResourceID: c.ID.String(), After: map[string]any{"severity": c.Severity, "team": c.Team, "critical": critical(c)}})
	})
	if err != nil {
		return err
	}
	s.tri.escalated.WithLabelValues(c.Team, c.Severity).Inc()
	return nil
}

// runTriageSweep picks up reports the triage has not reached: those sent before it existed, or whose job was lost.
func (s *service) runTriageSweep(ctx context.Context, _ jobs.Job) error {
	if !s.d.Flags.Enabled(ctx, uuid.Nil, FlagFeedbackAutoTriage) {
		return nil
	}
	_, err := s.queuePendingTriage(ctx, 200, false)
	return err
}

// queuePendingTriage queues the triage of up to limit reports not triaged yet (older than two minutes: the submit's
// own job runs first).
func (s *service) queuePendingTriage(ctx context.Context, limit int, dryRun bool) (int, error) {
	n := 0
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, tenant_id FROM notify.feedback WHERE auto_triaged_at IS NULL AND created_at < $1
			ORDER BY created_at LIMIT $2`, s.now().Add(-2*time.Minute), limit)
		if err != nil {
			return err
		}
		type row struct {
			id  uuid.UUID
			tid *uuid.UUID
		}
		var todo []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.id, &r.tid); err != nil {
				rows.Close()
				return err
			}
			todo = append(todo, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil || dryRun {
			n = len(todo)
			return err
		}
		for _, r := range todo {
			if _, err := s.d.Jobs.EnqueueTx(ctx, tx, triageJob(r.id, r.tid)); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

func triageJob(id uuid.UUID, tenant *uuid.UUID) jobs.Job {
	return jobs.Job{Kind: JobTriageFeedback, TenantID: tenant, Payload: jobs.MustJSON(map[string]any{"feedback_id": id}),
		UniqueKey: "notify:feedback_triage:" + id.String(), MaxAttempts: 6}
}
