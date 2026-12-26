package notify

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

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
