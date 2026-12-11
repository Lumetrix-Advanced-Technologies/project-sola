package edu_test

import (
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/edu"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// B-10 (D-1084): a quiz must be passed to complete its lesson; the workspace may relax it (setting require_quiz_pass) and
// it does not apply while quizzes are switched off.
func TestQuizMustBePassedToComplete(t *testing.T) {
	h := newHarness(t)
	h.install(t)
	tok := h.TokenFor(t, h.Tenant, ids.New(), "sales")
	rec := h.do(t, "POST", "/v1/edu/lessons/owletly-tour/complete", tok, nil, 409)
	if testkit.ProblemCode(rec) != edu.CodeQuizRequired {
		t.Fatalf("completed without the quiz: %s", rec.Body.String())
	}
	if h.outbox(t, h.Tenant, edu.EventLessonCompleted) != 0 {
		t.Fatal("a refused completion published an event")
	}
	list := testkit.JSON[struct {
		Settings edu.LearnerSettings `json:"settings"`
	}](t, h.do(t, "GET", "/v1/edu/courses", tok, nil, 200))
	if !list.Settings.QuizRequired {
		t.Fatalf("learners are told quizzes are required: %+v", list.Settings)
	}
	// a failed attempt does not complete it either; passing does (and completing again is idempotent)
	h.do(t, "POST", "/v1/edu/lessons/owletly-tour/quiz", tok, map[string]any{"answers": map[string]string{"q1": "erp"}}, 200)
	h.do(t, "POST", "/v1/edu/lessons/owletly-tour/complete", tok, nil, 409)
	h.finish(t, tok, "owletly-tour")
	if r := testkit.JSON[edu.CompleteResult](t, h.do(t, "POST", "/v1/edu/lessons/owletly-tour/complete", tok, nil, 200)); !r.AlreadyDone {
		t.Fatalf("repeat %+v", r)
	}
	// lessons without a quiz complete as before
	h.do(t, "POST", "/v1/edu/lessons/first-order/complete", tok, nil, 200)
	// quizzes switched off: nothing to pass
	if err := h.Deps.Flags.Set(h.ctx, &h.Tenant, edu.FlagQuizzes, false, "test"); err != nil {
		t.Fatal(err)
	}
	h.do(t, "POST", "/v1/edu/lessons/shop-profile/complete", tok, nil, 200)
	if err := h.Deps.Flags.Set(h.ctx, &h.Tenant, edu.FlagQuizzes, true, "test"); err != nil {
		t.Fatal(err)
	}
	// a workspace that relaxes the rule
	if _, err := h.Deps.Settings.Set(h.ctx, &h.Tenant, edu.ModuleID, map[string]any{"require_quiz_pass": false}, "test"); err != nil {
		t.Fatal(err)
	}
	h.do(t, "POST", "/v1/edu/lessons/invite-team/complete", tok, nil, 200)
}

// B-10: owners (and admins) see their staff's progress; other roles cannot; another workspace's learners never appear.
func TestOwnersSeeStaffProgress(t *testing.T) {
	h := newHarness(t)
	h.install(t)
	owner, cashier := ids.New(), ids.New()
	to, tc := h.TokenFor(t, h.Tenant, owner, "owner"), h.TokenFor(t, h.Tenant, cashier, "sales")
	h.finish(t, tc, "owletly-tour")
	h.finish(t, tc, "shop-profile")
	h.do(t, "POST", "/v1/edu/lessons/invite-team/start", tc, nil, 200)
	h.finish(t, to, "first-order")

	team := testkit.JSON[edu.TeamProgress](t, h.do(t, "GET", "/v1/edu/team", to, nil, 200))
	by := map[string]edu.MemberProgress{}
	for _, m := range team.Members {
		by[m.UserID.String()] = m
	}
	c := by[cashier.String()]
	if len(team.Members) != 2 || c.LessonsCompleted != 2 || c.LessonsStarted != 3 || c.QuizzesPassed != 2 || c.LastActivityDay == nil ||
		c.LearningDays != 1 || by[owner.String()].LessonsCompleted != 1 || team.PublishedLessons == 0 || !team.QuizRequired {
		t.Fatalf("team %+v", team)
	}
	if team.Members[0].UserID != cashier {
		t.Fatalf("ordered by lessons completed: %+v", team.Members)
	}
	h.do(t, "GET", "/v1/edu/team", h.TokenFor(t, h.Tenant, ids.New(), "admin"), nil, 200)
	for _, role := range []string{"sales", "viewer", "accountant", "warehouse"} {
		h.do(t, "GET", "/v1/edu/team", h.TokenFor(t, h.Tenant, ids.New(), role), nil, 403)
	}
	other := testkit.NewTenant(t, h.DB)
	if team := testkit.JSON[edu.TeamProgress](t, h.do(t, "GET", "/v1/edu/team", h.TokenFor(t, other, ids.New(), "owner"), nil, 200)); len(team.Members) != 0 {
		t.Fatalf("another workspace sees this one's learners: %+v", team.Members)
	}
	var n int
	if err := h.DB.InTenantReadTx(h.ctx, other, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM edu.progress`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("RLS %d %v", n, err)
	}
}
