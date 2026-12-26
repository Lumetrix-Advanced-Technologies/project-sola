package notify

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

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
