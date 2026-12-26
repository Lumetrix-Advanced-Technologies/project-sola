package notify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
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

// --- clusters -----------------------------------------------------------------------------------------------------

// FeedbackCluster is a group of similar reports (ops' triage board). Platform data: it spans workspaces.
type FeedbackCluster struct {
	ID                uuid.UUID  `json:"id"`
	Title             string     `json:"title"`
	Area              string     `json:"area"`
	AreaLabel         string     `json:"area_label"`
	Kind              string     `json:"kind" ts:"FeedbackKind"`
	Severity          string     `json:"severity" ts:"FeedbackSeverity"`
	SeverityReasons   []string   `json:"severity_reasons" ts:"SeverityReason[]"`
	Team              Team       `json:"team"`
	TeamLabel         string     `json:"team_label"`
	Status            string     `json:"status" ts:"FeedbackStatus"`
	Reports           int        `json:"reports"`
	Reporters         int        `json:"reporters"`
	Workspaces        int        `json:"workspaces"`
	Duplicates        int        `json:"duplicates"`
	Assignee          string     `json:"assignee"`
	BugRef            string     `json:"bug_ref"`
	Note              string     `json:"note"`
	ReleasedIn        string     `json:"released_in"`
	OverriddenBy      string     `json:"overridden_by,omitempty"`
	OverriddenAt      *time.Time `json:"overridden_at,omitempty"`
	EscalatedSeverity string     `json:"escalated_severity,omitempty" ts:"'' | 'blocker' | 'high'"`
	EscalatedAt       *time.Time `json:"escalated_at,omitempty"`
	DigestedAt        *time.Time `json:"digested_at,omitempty"`
	FirstSeen         time.Time  `json:"first_seen"`
	LastSeen          time.Time  `json:"last_seen"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

func (c *FeedbackCluster) label() {
	c.AreaLabel, c.TeamLabel = areaLabel(c.Area, "en"), teamLabel(c.Team, "en")
	if c.SeverityReasons == nil {
		c.SeverityReasons = []string{}
	}
}

// open clusters still take new reports (fixed ones do not: a report after the fix starts a new cluster, marked as
// similar to the fixed one, a possible regression).
var openClusterStatuses = []string{"new", "triaged", "in_progress"}

const clusterCols = `c.id, c.title, c.area, c.kind, c.severity, c.severity_reasons, c.team, c.status, c.reports, c.reporters,
	c.workspaces, c.duplicates, c.assignee, c.bug_ref, c.note, c.released_in, c.overridden_by, c.overridden_at,
	c.escalated_severity, c.escalated_at, c.digested_at, c.first_seen, c.last_seen, c.created_at, c.updated_at`

func scanCluster(row pgx.Row) (FeedbackCluster, error) {
	var c FeedbackCluster
	err := row.Scan(&c.ID, &c.Title, &c.Area, &c.Kind, &c.Severity, &c.SeverityReasons, &c.Team, &c.Status, &c.Reports, &c.Reporters,
		&c.Workspaces, &c.Duplicates, &c.Assignee, &c.BugRef, &c.Note, &c.ReleasedIn, &c.OverriddenBy, &c.OverriddenAt,
		&c.EscalatedSeverity, &c.EscalatedAt, &c.DigestedAt, &c.FirstSeen, &c.LastSeen, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, apperr.NotFound("feedback_cluster", "")
	}
	c.label()
	return c, err
}

func (store) cluster(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (FeedbackCluster, error) {
	q := `SELECT ` + clusterCols + ` FROM notify.feedback_clusters c WHERE c.id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanCluster(tx.QueryRow(ctx, q, id))
}

func (store) insertCluster(ctx context.Context, tx pgx.Tx, c FeedbackCluster) error {
	_, err := tx.Exec(ctx, `INSERT INTO notify.feedback_clusters (id, title, area, kind, severity, severity_reasons, team, status,
		first_seen, last_seen, created_at, updated_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$9,$10,$10)`,
		c.ID, c.Title, c.Area, c.Kind, c.Severity, nonNil(c.SeverityReasons), c.Team, c.Status, c.FirstSeen, c.CreatedAt)
	return err
}

func (store) saveCluster(ctx context.Context, tx pgx.Tx, c FeedbackCluster) error {
	_, err := tx.Exec(ctx, `UPDATE notify.feedback_clusters SET title=$2, area=$3, kind=$4, severity=$5, severity_reasons=$6, team=$7,
		status=$8, reports=$9, reporters=$10, workspaces=$11, duplicates=$12, assignee=$13, bug_ref=$14, note=$15, released_in=$16,
		overridden_by=$17, overridden_at=$18, first_seen=$19, last_seen=$20, updated_at=$21 WHERE id=$1`,
		c.ID, c.Title, c.Area, c.Kind, c.Severity, nonNil(c.SeverityReasons), c.Team, c.Status, c.Reports, c.Reporters, c.Workspaces,
		c.Duplicates, c.Assignee, c.BugRef, c.Note, c.ReleasedIn, c.OverriddenBy, c.OverriddenAt, c.FirstSeen, c.LastSeen, c.UpdatedAt)
	return err
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// clusterQuery filters the board (most severe, then the biggest, then the latest first).
type clusterQuery struct {
	Status   []string `json:"status"`
	Team     string   `json:"team"`
	Area     string   `json:"area"`
	Severity string   `json:"severity"`
	Limit    int      `json:"limit"`
}

func (store) listClusters(ctx context.Context, tx pgx.Tx, q clusterQuery) ([]FeedbackCluster, error) {
	if q.Limit <= 0 || q.Limit > 200 {
		q.Limit = 100
	}
	st := q.Status
	if st == nil {
		st = []string{}
	}
	return db.AllOrEmpty(ctx, tx, scanCluster, `SELECT `+clusterCols+` FROM notify.feedback_clusters c
		WHERE (cardinality($1::text[]) = 0 OR c.status = ANY($1)) AND ($2 = '' OR c.team = $2) AND ($3 = '' OR c.area = $3)
		  AND ($4 = '' OR c.severity = $4)
		ORDER BY array_position(ARRAY['blocker','high','normal','low'], c.severity), c.reports DESC, c.last_seen DESC, c.id
		LIMIT $5`, st, q.Team, q.Area, q.Severity, q.Limit)
}

func (store) clusterMembers(ctx context.Context, tx pgx.Tx, id uuid.UUID, limit int) ([]contracts.FeedbackItem, error) {
	return db.AllOrEmpty(ctx, tx, scanFeedback, `SELECT `+fbCols+` FROM notify.feedback f WHERE f.cluster_id = $1 ORDER BY f.created_at, f.id LIMIT $2`, id, limit)
}

// candidateRow is a report another may join, with its cluster's state.
type candidateRow struct {
	candidate
	ClusterStatus string
	ReleasedIn    string
}

// triageCandidates are the reports of open (or, closed=true, fixed and closed) clusters seen since since.
func (store) triageCandidates(ctx context.Context, tx pgx.Tx, self uuid.UUID, since time.Time, closed bool, limit int) ([]candidateRow, error) {
	statuses := openClusterStatuses
	if closed {
		statuses = []string{"fixed", "released", "resolved"}
	}
	rows, err := tx.Query(ctx, `SELECT f.id, f.cluster_id, f.user_id, f.area, f.kind, f.text, f.created_at, c.status, c.released_in
		FROM notify.feedback f JOIN notify.feedback_clusters c ON c.id = f.cluster_id
		WHERE c.status = ANY($1) AND f.id <> $2 AND (c.last_seen > $3 OR $4)
		ORDER BY f.created_at DESC LIMIT $5`, statuses, self, since, closed, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []candidateRow
	for rows.Next() {
		var id, cid, uid uuid.UUID
		var area, kind, text, cst, rel string
		var at time.Time
		if err := rows.Scan(&id, &cid, &uid, &area, &kind, &text, &at, &cst, &rel); err != nil {
			return nil, err
		}
		out = append(out, candidateRow{candidate: candidate{ID: id.String(), ClusterID: cid.String(), UserID: uid.String(), Area: area,
			Kind: kind, feat: featuresOf(text), CreatedAt: at.Unix()}, ClusterStatus: cst, ReleasedIn: rel})
	}
	return out, rows.Err()
}

// saveAutoTriage writes what the job decided.
func (store) saveAutoTriage(ctx context.Context, tx pgx.Tx, f contracts.FeedbackItem, now time.Time) error {
	fctx := f.Context
	if fctx == nil {
		fctx = map[string]any{}
	}
	_, err := tx.Exec(ctx, `UPDATE notify.feedback SET kind=$2, severity=$3, area=$4, team=$5, severity_reasons=$6, cluster_id=$7,
		duplicate_of=$8, similarity=$9, status=$10, triage_source=$11, context=$12, auto_triaged_at=$13, updated_at=$13 WHERE id=$1`,
		f.ID, f.Kind, f.Severity, f.Area, f.Team, nonNil(f.SeverityReasons), f.ClusterID, f.DuplicateOf, float32(f.Similarity), f.Status,
		f.TriageSource, fctx, now)
	return err
}

// recompute refreshes a cluster's counts and, unless a person overrode it, its severity (the most severe report, at
// least high once feedback.widespread_reporters different testers report a problem). An empty cluster is deleted.
func (s *service) recompute(ctx context.Context, tx pgx.Tx, c *FeedbackCluster, cfg Settings, now time.Time) (deleted bool, err error) {
	rows, err := tx.Query(ctx, `SELECT user_id, tenant_id, severity, severity_reasons, duplicate_of IS NOT NULL, created_at
		FROM notify.feedback WHERE cluster_id = $1`, c.ID)
	if err != nil {
		return false, err
	}
	users, spaces, reasons := map[uuid.UUID]bool{}, map[uuid.UUID]bool{}, map[string]bool{}
	n, dups, sev := 0, 0, "low"
	var first, last time.Time
	for rows.Next() {
		var uid uuid.UUID
		var tid *uuid.UUID
		var fsev string
		var rs []string
		var dup bool
		var at time.Time
		if err := rows.Scan(&uid, &tid, &fsev, &rs, &dup, &at); err != nil {
			rows.Close()
			return false, err
		}
		n++
		users[uid] = true
		if tid != nil {
			spaces[*tid] = true
		}
		if dup {
			dups++
		}
		sev = maxSeverity(sev, fsev)
		for _, r := range rs {
			reasons[r] = true
		}
		if first.IsZero() || at.Before(first) {
			first = at
		}
		if at.After(last) {
			last = at
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return false, err
	}
	if n == 0 {
		_, err := tx.Exec(ctx, `DELETE FROM notify.feedback_clusters WHERE id = $1`, c.ID)
		return true, err
	}
	c.Reports, c.Reporters, c.Workspaces, c.Duplicates, c.FirstSeen, c.LastSeen = n, len(users), len(spaces), dups, first, last
	if c.OverriddenAt == nil {
		widespread := cfg.Feedback.WidespreadReporters
		if widespread <= 0 {
			widespread = 3
		}
		if (c.Kind == "bug" || c.Kind == "other") && len(users) >= widespread {
			sev = maxSeverity(sev, "high")
			reasons["widespread"] = true
		}
		c.Severity = sev
		c.SeverityReasons = orderedReasons(reasons)
	}
	c.UpdatedAt = now
	return false, s.st.saveCluster(ctx, tx, *c)
}

var reasonOrder = []string{"security", "data_loss", "money", "blocked", "reported_blocker", "widespread"}

func orderedReasons(set map[string]bool) []string {
	out := []string{}
	for _, r := range reasonOrder {
		if set[r] {
			out = append(out, r)
		}
	}
	return out
}

// needsEscalation: a cluster at high or blocker that on-call has not heard about at this severity yet.
func needsEscalation(c FeedbackCluster) bool {
	return sevRank[c.Severity] >= sevRank["high"] && sevRank[c.Severity] > sevRank[c.EscalatedSeverity]
}

func (s *service) queueEscalation(ctx context.Context, tx pgx.Tx, c FeedbackCluster) error {
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobEscalateFeedback, Payload: jobs.MustJSON(map[string]any{"cluster_id": c.ID,
		"severity": c.Severity}), UniqueKey: "notify:feedback_escalate:" + c.ID.String() + ":" + c.Severity, MaxAttempts: 8})
	return err
}

func (s *service) queueForward(ctx context.Context, tx pgx.Tx, f contracts.FeedbackItem) error {
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobForwardFeedback, TenantID: f.TenantID,
		Payload: jobs.MustJSON(map[string]any{"feedback_id": f.ID}), UniqueKey: "notify:feedback:" + f.ID.String(), MaxAttempts: 6})
	return err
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
	var f contracts.FeedbackItem
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		f, err = s.st.feedback(ctx, tx, p.FeedbackID, false)
		return err
	})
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

// --- ops: the triage board ----------------------------------------------------------------------------------------

// boardRow is a report as the board shows it inside a cluster (short: the action result is audited).
func boardRow(f contracts.FeedbackItem) map[string]any {
	errs := 0
	if c, ok := f.Context["client"].(map[string]any); ok {
		if re, ok := c["recent_errors"].([]any); ok {
			errs = len(re)
		}
	}
	return map[string]any{"id": f.ID, "tenant_id": f.TenantID, "created_at": f.CreatedAt, "kind": f.Kind, "severity": f.Severity,
		"reported_kind": f.ReportedKind, "reported_severity": f.ReportedSeverity, "severity_reasons": nonNil(f.SeverityReasons),
		"status": f.Status, "app": f.App, "app_version": f.AppVersion, "page": routeOf(f.PageURL), "text": excerpt(cleanText(f.Text), 280),
		"has_screenshot": f.HasScreenshot, "similarity": f.Similarity, "duplicate_of": f.DuplicateOf, "triage_source": f.TriageSource,
		"recent_errors": errs, "area": f.Area, "team": f.Team}
}

func (s *service) listClusters(ctx context.Context, q clusterQuery) (map[string]any, error) {
	for _, st := range q.Status {
		if !oneOf(st, FeedbackStatuses) {
			return nil, apperr.Invalid("invalid status", apperr.Field("status", "invalid", st))
		}
	}
	var out []FeedbackCluster
	byTeam := map[string]int{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		if out, err = s.st.listClusters(ctx, tx, q); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT team, count(*) FROM notify.feedback_clusters WHERE status = ANY($1) GROUP BY team`, openClusterStatuses)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t string
			var n int
			if err := rows.Scan(&t, &n); err != nil {
				return err
			}
			byTeam[t] = n
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	// the board's choices come from here (one source: triage.go)
	areas := []map[string]string{}
	for _, a := range FeedbackAreas() {
		areas = append(areas, map[string]string{"id": a, "label": areaLabel(a, "en"), "team": teamFor(a, nil)})
	}
	teams := []map[string]string{}
	for _, t := range FeedbackTeams {
		teams = append(teams, map[string]string{"id": t, "label": teamLabel(t, "en")})
	}
	return map[string]any{"data": out, "open_by_team": byTeam, "areas": areas, "teams": teams}, nil
}

func (s *service) clusterDetail(ctx context.Context, id uuid.UUID) (map[string]any, error) {
	var c FeedbackCluster
	var members []contracts.FeedbackItem
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		if c, err = s.st.cluster(ctx, tx, id, false); err != nil {
			return err
		}
		members, err = s.st.clusterMembers(ctx, tx, id, 50)
		return err
	})
	if err != nil {
		return nil, err
	}
	rows := make([]map[string]any, 0, len(members))
	for _, f := range members {
		rows = append(rows, boardRow(f))
	}
	return map[string]any{"cluster": c, "reports": rows}, nil
}

// ClusterUpdate is a person's change of a cluster (nil = unchanged).
type ClusterUpdate struct {
	ClusterID  uuid.UUID `json:"cluster_id" ts:"!"`
	Title      *string   `json:"title"`
	Area       *string   `json:"area"`
	Kind       *string   `json:"kind" ts:"'bug' | 'idea' | 'other' | 'praise' | 'question'"`
	Severity   *string   `json:"severity" ts:"'blocker' | 'high' | 'low' | 'normal'"`
	Team       *string   `json:"team" ts:"'edu' | 'erp' | 'keeper' | 'live' | 'platform' | 'xr'"`
	Status     *string   `json:"status" ts:"'duplicate' | 'fixed' | 'in_progress' | 'new' | 'released' | 'resolved' | 'triaged' | 'wont_fix'"`
	Assignee   *string   `json:"assignee"`
	BugRef     *string   `json:"bug_ref"`
	Note       *string   `json:"note"`
	ReleasedIn *string   `json:"released_in"`
	// NotifyTesters emails the testers when the status closes their reports (resolved, wont_fix, duplicate); fixed
	// and released are always told. The in-app update is always set.
	NotifyTesters bool `json:"notify_testers"`
}

var releaseRe = regexp.MustCompile(`^[A-Za-z0-9._+-]{0,64}$`)

func validateTriageFields(kind, severity, area, team, releasedIn *string) []apperr.FieldError {
	var fes []apperr.FieldError
	if kind != nil && !oneOf(*kind, FeedbackKinds) {
		fes = append(fes, apperr.Field("kind", "invalid", strings.Join(FeedbackKinds, ", ")))
	}
	if severity != nil && !oneOf(*severity, FeedbackSeverities) {
		fes = append(fes, apperr.Field("severity", "invalid", strings.Join(FeedbackSeverities, ", ")))
	}
	if area != nil {
		if _, ok := feedbackAreas[*area]; !ok {
			fes = append(fes, apperr.Field("area", "invalid", strings.Join(FeedbackAreas(), ", ")))
		}
	}
	if team != nil && !oneOf(*team, FeedbackTeams) {
		fes = append(fes, apperr.Field("team", "invalid", strings.Join(FeedbackTeams, ", ")))
	}
	if releasedIn != nil && !releaseRe.MatchString(*releasedIn) {
		fes = append(fes, apperr.Field("released_in", "invalid", "a version such as v0.7.1 (at most 64 characters)"))
	}
	return fes
}

// statusDates applies the status flow's dates: fixed sets fixed_at, released sets released_at (and fixed_at).
func statusDates(f *contracts.FeedbackItem, now time.Time) {
	if (f.Status == "fixed" || f.Status == "released") && f.FixedAt == nil {
		f.FixedAt = &now
	}
	if f.Status == "released" && f.ReleasedAt == nil {
		f.ReleasedAt = &now
	}
}

// updateCluster applies a person's triage to a cluster and every report in it, tells the testers and escalates a
// cluster raised to high or blocker. Audited.
func (s *service) updateCluster(ctx context.Context, u ClusterUpdate) (FeedbackCluster, error) {
	fes := validateTriageFields(u.Kind, u.Severity, u.Area, u.Team, u.ReleasedIn)
	if u.Status != nil && !oneOf(*u.Status, FeedbackStatuses) {
		fes = append(fes, apperr.Field("status", "invalid", strings.Join(FeedbackStatuses, ", ")))
	}
	if u.Title != nil && (strings.TrimSpace(*u.Title) == "" || len([]rune(*u.Title)) > 200) {
		fes = append(fes, apperr.Field("title", "invalid", "1 to 200 characters"))
	}
	if u.BugRef != nil && *u.BugRef != "" && !bugRefRe.MatchString(*u.BugRef) {
		fes = append(fes, apperr.Field("bug_ref", "invalid", "BUG-NNNN (kb/logbook/bugs.md)"))
	}
	if u.Assignee != nil && len(*u.Assignee) > 200 {
		fes = append(fes, apperr.Field("assignee", "invalid", "at most 200 characters"))
	}
	if u.Note != nil && len(*u.Note) > 2000 {
		fes = append(fes, apperr.Field("note", "invalid", "at most 2000 characters"))
	}
	if len(fes) > 0 {
		return FeedbackCluster{}, apperr.Invalid("invalid cluster triage", fes...)
	}
	cfg := s.settings(ctx, uuid.Nil)
	actor := audit.ActorFrom(ctx).String()
	now := s.now()
	var after FeedbackCluster
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('notify.feedback_triage'))`); err != nil {
			return err
		}
		before, err := s.st.cluster(ctx, tx, u.ClusterID, true)
		if err != nil {
			return err
		}
		c := before
		set := func(dst *string, v *string, trim bool) bool {
			if v == nil {
				return false
			}
			nv := *v
			if trim {
				nv = strings.TrimSpace(nv)
			}
			changed := *dst != nv
			*dst = nv
			return changed
		}
		override := false
		override = set(&c.Title, u.Title, true) || override
		override = set(&c.Area, u.Area, false) || override
		override = set(&c.Kind, u.Kind, false) || override
		override = set(&c.Team, u.Team, false) || override
		if u.Severity != nil && *u.Severity != c.Severity {
			c.Severity, override = *u.Severity, true
			c.SeverityReasons = []string{"human"} // set by a person
		}
		if u.Area != nil && u.Team == nil && c.Area != before.Area {
			c.Team = teamFor(c.Area, cfg.Feedback.Routing) // a new area goes to its team unless the person says otherwise
		}
		if override {
			c.OverriddenBy, c.OverriddenAt = actor, &now
		}
		statusChanged := set(&c.Status, u.Status, false)
		set(&c.Assignee, u.Assignee, true)
		if u.BugRef != nil {
			c.BugRef = strings.ToUpper(*u.BugRef)
		}
		set(&c.Note, u.Note, true)
		set(&c.ReleasedIn, u.ReleasedIn, true)
		if c.Severity != before.Severity && sevRank[c.Severity] < sevRank[before.Severity] {
			// lowered by a person: a later rise escalates again from here
			c.EscalatedSeverity = ""
			if sevRank[before.EscalatedSeverity] <= sevRank[c.Severity] {
				c.EscalatedSeverity = before.EscalatedSeverity
			}
		}
		// every report in the cluster follows
		members, err := s.st.clusterMembers(ctx, tx, c.ID, 10000)
		if err != nil {
			return err
		}
		for _, f := range members {
			prev := f
			if override {
				f.Area, f.Kind, f.Team, f.Severity, f.TriageSource = c.Area, c.Kind, c.Team, c.Severity, "human"
			}
			if statusChanged {
				f.Status = c.Status
			}
			if u.Assignee != nil {
				f.Assignee = c.Assignee
			}
			if u.BugRef != nil {
				f.BugRef = c.BugRef
			}
			if u.ReleasedIn != nil {
				f.ReleasedIn = c.ReleasedIn
			}
			if u.Note != nil {
				f.TriageNote = c.Note
			}
			statusDates(&f, now)
			f.TriagedBy, f.TriagedAt = actor, &now
			update := ""
			if f.Status != prev.Status {
				update = testerUpdateFor(f.Status)
			}
			if err := s.st.triageFeedback(ctx, tx, f, update, now); err != nil {
				return err
			}
			if f.Status != prev.Status {
				if err := s.statusEmailTx(ctx, tx, f, u.NotifyTesters); err != nil {
					return err
				}
			}
		}
		c.UpdatedAt = now
		if _, err := s.recompute(ctx, tx, &c, cfg, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE notify.feedback_clusters SET escalated_severity = $2 WHERE id = $1`, c.ID, c.EscalatedSeverity); err != nil {
			return err
		}
		if needsEscalation(c) {
			if err := s.queueEscalation(ctx, tx, c); err != nil {
				return err
			}
		}
		after = c
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "notify.feedback_cluster.updated", Resource: "notify.feedback_cluster",
			ResourceID: c.ID.String(),
			Before: map[string]any{"title": before.Title, "area": before.Area, "kind": before.Kind, "severity": before.Severity,
				"team": before.Team, "status": before.Status, "assignee": before.Assignee, "bug_ref": before.BugRef, "released_in": before.ReleasedIn},
			After: map[string]any{"title": c.Title, "area": c.Area, "kind": c.Kind, "severity": c.Severity, "team": c.Team,
				"status": c.Status, "assignee": c.Assignee, "bug_ref": c.BugRef, "released_in": c.ReleasedIn, "reports": len(members),
				"override": override, "notify_testers": u.NotifyTesters}})
	})
	if err != nil {
		return FeedbackCluster{}, err
	}
	after.label()
	return after, nil
}

// mergeClusters moves every report of from into into (the same issue found twice) and deletes from. Audited.
func (s *service) mergeClusters(ctx context.Context, into, from uuid.UUID) (FeedbackCluster, error) {
	if into == from {
		return FeedbackCluster{}, apperr.Invalid("cannot merge a cluster into itself", apperr.Field("from_cluster_id", "invalid", "another cluster"))
	}
	cfg := s.settings(ctx, uuid.Nil)
	now := s.now()
	var out FeedbackCluster
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('notify.feedback_triage'))`); err != nil {
			return err
		}
		dst, err := s.st.cluster(ctx, tx, into, true)
		if err != nil {
			return err
		}
		src, err := s.st.cluster(ctx, tx, from, true)
		if err != nil {
			return err
		}
		// the reports take the target's status (and, when a person pinned it, its classification)
		tag, err := tx.Exec(ctx, `UPDATE notify.feedback SET cluster_id = $1, updated_at = $3,
			status = CASE WHEN status IN ('new','triaged','in_progress') AND $4 IN ('triaged','in_progress') THEN $4 ELSE status END
			WHERE cluster_id = $2`, dst.ID, src.ID, now, dst.Status)
		if err != nil {
			return err
		}
		if dst.OverriddenAt != nil {
			if _, err := tx.Exec(ctx, `UPDATE notify.feedback SET area=$2, kind=$3, team=$4, severity=$5, triage_source='human'
				WHERE cluster_id = $1`, dst.ID, dst.Area, dst.Kind, dst.Team, dst.Severity); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM notify.feedback_clusters WHERE id = $1`, src.ID); err != nil {
			return err
		}
		if _, err := s.recompute(ctx, tx, &dst, cfg, now); err != nil {
			return err
		}
		if needsEscalation(dst) {
			if err := s.queueEscalation(ctx, tx, dst); err != nil {
				return err
			}
		}
		out = dst
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "notify.feedback_cluster.merged", Resource: "notify.feedback_cluster",
			ResourceID: dst.ID.String(), After: map[string]any{"merged": src.ID, "merged_title": src.Title, "moved_reports": tag.RowsAffected()}})
	})
	out.label()
	return out, err
}

// moveReport takes a report out of its cluster into another one, or into a new cluster of its own (a person
// splitting what the similarity joined). Audited.
func (s *service) moveReport(ctx context.Context, feedbackID uuid.UUID, to *uuid.UUID) (FeedbackCluster, error) {
	cfg := s.settings(ctx, uuid.Nil)
	now := s.now()
	actor := audit.ActorFrom(ctx).String()
	var out FeedbackCluster
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('notify.feedback_triage'))`); err != nil {
			return err
		}
		f, err := s.st.feedback(ctx, tx, feedbackID, true)
		if err != nil {
			return err
		}
		var dst FeedbackCluster
		if to != nil {
			if f.ClusterID != nil && *f.ClusterID == *to {
				return apperr.Invalid("already there", apperr.Field("cluster_id", "invalid", "another cluster"))
			}
			if dst, err = s.st.cluster(ctx, tx, *to, true); err != nil {
				return err
			}
		} else {
			dst = FeedbackCluster{ID: ids.New(), Title: clusterTitle(f.Text), Area: f.Area, Kind: f.Kind, Severity: f.Severity,
				SeverityReasons: f.SeverityReasons, Team: f.Team, Status: "triaged", FirstSeen: f.CreatedAt, LastSeen: f.CreatedAt,
				CreatedAt: now, UpdatedAt: now}
			if !oneOf(f.Status, openClusterStatuses) {
				dst.Status = f.Status
			}
			if err := s.st.insertCluster(ctx, tx, dst); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE notify.feedback SET cluster_id = $2, duplicate_of = NULL, similarity = 0, triage_source = 'human',
			triaged_by = $3, triaged_at = $4, updated_at = $4 WHERE id = $1`, f.ID, dst.ID, actor, now); err != nil {
			return err
		}
		if dst.OverriddenAt != nil { // a cluster a person pinned: the report takes its classification
			if _, err := tx.Exec(ctx, `UPDATE notify.feedback SET area=$2, kind=$3, team=$4, severity=$5 WHERE id = $1`,
				f.ID, dst.Area, dst.Kind, dst.Team, dst.Severity); err != nil {
				return err
			}
		}
		if f.ClusterID != nil {
			src, err := s.st.cluster(ctx, tx, *f.ClusterID, true)
			if err == nil {
				if _, err := s.recompute(ctx, tx, &src, cfg, now); err != nil {
					return err
				}
			} else if !apperr.IsNotFound(err) {
				return err
			}
		}
		if _, err := s.recompute(ctx, tx, &dst, cfg, now); err != nil {
			return err
		}
		if needsEscalation(dst) {
			if err := s.queueEscalation(ctx, tx, dst); err != nil {
				return err
			}
		}
		out = dst
		return s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: f.TenantID, Action: "notify.feedback.moved", Resource: "notify.feedback",
			ResourceID: f.ID.String(), Before: map[string]any{"cluster_id": f.ClusterID}, After: map[string]any{"cluster_id": dst.ID, "new_cluster": to == nil}})
	})
	out.label()
	return out, err
}

// --- the digest -------------------------------------------------------------------------------------------------

// digestLines lists clusters for a digest, grouped by team.
func digestLines(cs []FeedbackCluster, withTeams bool) string {
	if len(cs) == 0 {
		return "No new cluster since the last digest."
	}
	sort.SliceStable(cs, func(i, j int) bool {
		if cs[i].Team != cs[j].Team {
			return cs[i].Team < cs[j].Team
		}
		if sevRank[cs[i].Severity] != sevRank[cs[j].Severity] {
			return sevRank[cs[i].Severity] > sevRank[cs[j].Severity]
		}
		return cs[i].Reports > cs[j].Reports
	})
	var b strings.Builder
	b.WriteString("New clusters since the last digest:\n")
	team := ""
	for _, c := range cs {
		if withTeams && c.Team != team {
			team = c.Team
			b.WriteString("\n" + teamLabel(team, "en") + "\n")
		}
		fmt.Fprintf(&b, "• [%s] %s · %s — %s (%d report(s), %d workspace(s)) · %s\n", c.Severity, areaLabel(c.Area, "en"), c.Kind,
			excerpt(c.Title, 90), c.Reports, c.Workspaces, c.ID.String()[len(c.ID.String())-8:])
	}
	return strings.TrimRight(b.String(), "\n")
}
