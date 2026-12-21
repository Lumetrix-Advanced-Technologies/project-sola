package edu

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// Staff progress for owners (founders' B-10, D-1084: "owners see their staff's progress"; alpha-plan P2s). The workspace
// owner (and admins) see every member's learning in the workspace: lessons started and completed, quizzes passed,
// courses completed and the last learning day. Members see only their own progress (GET /progress). The figures come
// from the workspace's own rows (tenant transaction, forced RLS); member names are joined by the console from the
// identity members list (this module does not read identity's tables).

// teamRoles may see the team's progress.
var teamRoles = []string{rbac.Owner, rbac.Admin}

// MemberProgress is one member's learning in the workspace.
type MemberProgress struct {
	UserID           uuid.UUID  `json:"user_id"`
	LessonsStarted   int        `json:"lessons_started"`
	LessonsCompleted int        `json:"lessons_completed"`
	QuizzesPassed    int        `json:"quizzes_passed"`
	QuizAttempts     int        `json:"quiz_attempts"`
	CoursesCompleted int        `json:"courses_completed"`
	LastActivityDay  *time.Time `json:"last_activity_day,omitempty"`
	LearningDays     int        `json:"learning_days"`
}

// TeamProgress answers GET /v1/edu/team.
type TeamProgress struct {
	Members []MemberProgress `json:"members"`
	// PublishedLessons / PublishedCourses: what there is to learn (published content).
	PublishedLessons int  `json:"published_lessons"`
	PublishedCourses int  `json:"published_courses"`
	QuizRequired     bool `json:"quiz_required"`
}

// Team returns every member's progress in the workspace (owner and admin only: checked by the route).
func (s *service) Team(ctx context.Context, tenantID uuid.UUID) (TeamProgress, error) {
	out := TeamProgress{Members: []MemberProgress{}, QuizRequired: s.learnerSettings(ctx, tenantID).QuizRequired}
	byUser := map[uuid.UUID]*MemberProgress{}
	get := func(id uuid.UUID) *MemberProgress {
		if m, ok := byUser[id]; ok {
			return m
		}
		m := &MemberProgress{UserID: id}
		byUser[id] = m
		return m
	}
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT user_id, count(*), count(*) FILTER (WHERE status = 'completed'),
			count(*) FILTER (WHERE quiz_passed), coalesce(sum(quiz_attempts), 0)
			FROM edu.progress WHERE tenant_id = $1 GROUP BY user_id`, tenantID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id uuid.UUID
			var started, completed, passed, attempts int
			if err := rows.Scan(&id, &started, &completed, &passed, &attempts); err != nil {
				rows.Close()
				return err
			}
			m := get(id)
			m.LessonsStarted, m.LessonsCompleted, m.QuizzesPassed, m.QuizAttempts = started, completed, passed, attempts
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT user_id, count(*) FROM edu.course_completions WHERE tenant_id = $1 GROUP BY user_id`, tenantID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id uuid.UUID
			var n int
			if err := rows.Scan(&id, &n); err != nil {
				rows.Close()
				return err
			}
			get(id).CoursesCompleted = n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT user_id, max(day), count(*) FROM edu.activity_days WHERE tenant_id = $1 GROUP BY user_id`, tenantID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id uuid.UUID
			var last time.Time
			var n int
			if err := rows.Scan(&id, &last, &n); err != nil {
				rows.Close()
				return err
			}
			m := get(id)
			m.LastActivityDay, m.LearningDays = &last, n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM edu.lessons l JOIN edu.courses c ON c.id = l.course_id
			WHERE l.status = 'published' AND c.status = 'published'`).Scan(&out.PublishedLessons); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM edu.courses WHERE status = 'published'`).Scan(&out.PublishedCourses)
	})
	if err != nil {
		return TeamProgress{}, err
	}
	for _, m := range byUser {
		out.Members = append(out.Members, *m)
	}
	slices.SortFunc(out.Members, func(a, b MemberProgress) int {
		if a.LessonsCompleted != b.LessonsCompleted {
			return b.LessonsCompleted - a.LessonsCompleted
		}
		return slices.Compare(a.UserID[:], b.UserID[:])
	})
	return out, nil
}

// requireTeamRole lets owners and admins through (every role holds edu.read).
func requireTeamRole(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := httpx.PrincipalFrom(r.Context())
		if !slices.ContainsFunc(p.Roles, func(role string) bool { return slices.Contains(teamRoles, role) }) {
			httpx.Problem(w, r, apperr.Forbidden("permission_denied", "only the workspace owner and admins see the team's learning progress"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (m *Module) team(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	out, err := m.svc.Team(r.Context(), p.TenantID)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}
