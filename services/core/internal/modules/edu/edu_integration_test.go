package edu_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/edu"
	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type harness struct {
	*testkit.Env
	mod     *edu.Module
	academy contracts.Academy
	ctx     context.Context
}

// newHarness registers ops (authoring on /ops/v1/edu) and edu. Without the identity module, tokens are JWTs with
// role grants computed from the manifests.
func newHarness(t *testing.T) *harness {
	t.Helper()
	mod := edu.New().(*edu.Module)
	env := testkit.New(t, ops.New(), mod)
	a, err := ports.Get[contracts.Academy](env.Deps.Ports)
	if err != nil {
		t.Fatal(err)
	}
	return &harness{Env: env, mod: mod, academy: a, ctx: t.Context()}
}

func (h *harness) do(t *testing.T, method, path, token string, body any, want int) *httptest.ResponseRecorder {
	t.Helper()
	rec := h.Do(t, method, path, token, body)
	if want > 0 && rec.Code != want {
		t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

// finish completes a lesson the way a learner must (B-10): by passing its quiz when it has one (answers from the authoring
// port), else with POST …/complete. It reports whether this completed the course.
func (h *harness) finish(t *testing.T, tok, slug string) bool {
	t.Helper()
	l := testkit.JSON[edu.Lesson](t, h.do(t, "GET", "/v1/edu/lessons/"+slug, tok, nil, 200))
	if len(l.Quiz) == 0 {
		return testkit.JSON[edu.CompleteResult](t, h.do(t, "POST", "/v1/edu/lessons/"+slug+"/complete", tok, nil, 200)).CourseCompleted
	}
	full, err := h.academy.GetLesson(h.ctx, l.ID)
	if err != nil {
		t.Fatal(err)
	}
	answers := map[string]string{}
	for _, q := range full.Quiz {
		answers[q.ID] = q.Answer
	}
	r := testkit.JSON[edu.QuizResult](t, h.do(t, "POST", "/v1/edu/lessons/"+slug+"/quiz", tok, map[string]any{"answers": answers}, 200))
	if !r.Passed || !r.LessonCompleted {
		t.Fatalf("%s: quiz not passed %+v", slug, r)
	}
	return r.CourseCompleted
}

// quizzesIn counts the lessons among slugs that have a quiz.
func quizzesIn(t *testing.T, h *harness, tok string, slugs ...string) int {
	t.Helper()
	n := 0
	for _, slug := range slugs {
		if len(testkit.JSON[edu.Lesson](t, h.do(t, "GET", "/v1/edu/lessons/"+slug, tok, nil, 200)).Quiz) > 0 {
			n++
		}
	}
	return n
}

func (h *harness) install(t *testing.T) contracts.AcademyStarterResult {
	t.Helper()
	res, err := h.academy.InstallStarter(h.ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (h *harness) outbox(t *testing.T, tenantID uuid.UUID, typ string) int {
	t.Helper()
	var n int
	if err := h.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.outbox WHERE tenant_id = $1 AND type = $2`, tenantID, typ).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestStarterInstallIsIdempotent(t *testing.T) {
	h := newHarness(t)
	res := h.install(t)
	if res.CoursesCreated < 6 || res.LessonsCreated < 24 || res.TotalCourses != res.CoursesCreated || res.PublishedCourses != res.CoursesCreated {
		t.Fatalf("first install %+v", res)
	}
	again := h.install(t)
	if again.CoursesCreated != 0 || again.LessonsCreated != 0 || again.CoursesKept != res.CoursesCreated || again.LessonsKept != res.LessonsCreated {
		t.Fatalf("second install %+v", again)
	}
	// overwrite restores starter text but keeps the operator's unpublish
	cs, err := h.academy.ListCourses(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	draft, edited := "draft", "Edited by ops"
	if _, err := h.academy.UpdateCourse(h.ctx, cs[0].ID, contracts.AcademyCourseInput{Status: &draft, TitleEN: &edited}); err != nil {
		t.Fatal(err)
	}
	over, err := h.academy.InstallStarter(h.ctx, true)
	if err != nil || over.CoursesUpdated != res.CoursesCreated || over.LessonsUpdated != res.LessonsCreated {
		t.Fatalf("overwrite %+v %v", over, err)
	}
	c, _, err := h.academy.GetCourse(h.ctx, cs[0].ID)
	if err != nil || c.TitleEN == edited || c.Status != "draft" || c.Source != contracts.AcademySourceStarter {
		t.Fatalf("after overwrite %+v %v", c, err)
	}
	// the reseed action runs the same installer
	out, err := h.mod.RunAction(h.ctx, module.ActionCall{Key: edu.ActionReseed, Input: json.RawMessage(`{}`)})
	if err != nil || out.(contracts.AcademyStarterResult).LessonsKept != res.LessonsCreated {
		t.Fatalf("action %+v %v", out, err)
	}
	st, err := h.academy.Stats(h.ctx)
	if err != nil || st.InstalledStarter != edu.StarterVersion || st.Lessons != res.LessonsCreated || len(st.PerLesson) != res.LessonsCreated {
		t.Fatalf("stats %+v %v", st, err)
	}
	if hl := h.mod.Health(h.ctx); hl.Status != module.HealthOK {
		t.Fatalf("health %+v", hl)
	}
}

func TestLearnerFlow(t *testing.T) {
	h := newHarness(t)
	h.install(t)
	uid := ids.New()
	tok := h.TokenFor(t, h.Tenant, uid, "viewer") // every role learns, viewers included

	var list struct {
		Data     []edu.Course        `json:"data"`
		Settings edu.LearnerSettings `json:"settings"`
	}
	list = testkit.JSON[struct {
		Data     []edu.Course        `json:"data"`
		Settings edu.LearnerSettings `json:"settings"`
	}](t, h.do(t, "GET", "/v1/edu/courses", tok, nil, 200))
	if len(list.Data) < 6 || list.Data[0].Slug != "getting-started" || list.Data[0].Status != "not_started" || !list.Settings.TipsEnabled ||
		list.Settings.DefaultLanguage != "bn" {
		t.Fatalf("courses %+v", list)
	}
	course := testkit.JSON[edu.CourseDetail](t, h.do(t, "GET", "/v1/edu/courses/getting-started", tok, nil, 200))
	if len(course.LessonList) != 4 || course.Minutes == 0 {
		t.Fatalf("course %+v", course)
	}

	// the lesson carries both languages and its quiz WITHOUT the answer key
	rec := h.do(t, "GET", "/v1/edu/lessons/owletly-tour", tok, nil, 200)
	if strings.Contains(rec.Body.String(), `"answer"`) || strings.Contains(rec.Body.String(), "explain_en") {
		t.Fatalf("answer key leaked: %s", rec.Body.String())
	}
	lesson := testkit.JSON[edu.Lesson](t, rec)
	if lesson.BodyEN == "" || lesson.BodyBN == "" || len(lesson.Quiz) != 1 || lesson.Progress != nil || lesson.NextLessonID == nil ||
		lesson.PrevLessonID != nil {
		t.Fatalf("lesson %+v", lesson)
	}
	h.do(t, "POST", "/v1/edu/lessons/owletly-tour/start", tok, nil, 200)

	// wrong answer: graded, not completed; right answer: passes and completes
	q := testkit.JSON[edu.QuizResult](t, h.do(t, "POST", "/v1/edu/lessons/owletly-tour/quiz", tok,
		map[string]any{"answers": map[string]string{"q1": "erp"}}, 200))
	if q.Passed || q.LessonCompleted || q.Score != 0 || q.Questions[0].CorrectOption != "keeper" || q.Progress.QuizAttempts != 1 {
		t.Fatalf("wrong answer %+v", q)
	}
	if rec := h.do(t, "POST", "/v1/edu/lessons/owletly-tour/quiz", tok, map[string]any{"answers": map[string]string{"q1": "nope"}}, 0); rec.Code/100 != 4 ||
		testkit.ProblemCode(rec) != "validation_failed" {
		t.Fatalf("invalid option %d %s", rec.Code, rec.Body.String())
	}
	q = testkit.JSON[edu.QuizResult](t, h.do(t, "POST", "/v1/edu/lessons/owletly-tour/quiz", tok,
		map[string]any{"answers": map[string]string{"q1": "keeper"}}, 200))
	if !q.Passed || !q.LessonCompleted || q.CourseCompleted || q.Progress.Status != "completed" || !q.Progress.QuizPassed || q.Progress.QuizAttempts != 2 {
		t.Fatalf("right answer %+v", q)
	}
	if n := h.outbox(t, h.Tenant, edu.EventLessonCompleted); n != 1 {
		t.Fatalf("lesson events %d", n)
	}

	// complete the rest (a lesson with a quiz by passing it, B-10): the last one completes the course exactly once
	var courseDone bool
	for _, slug := range []string{"shop-profile", "invite-team", "first-order"} {
		courseDone = h.finish(t, tok, slug)
	}
	if !courseDone {
		t.Fatal("the last lesson did not complete the course")
	}
	again := testkit.JSON[edu.CompleteResult](t, h.do(t, "POST", "/v1/edu/lessons/first-order/complete", tok, nil, 200))
	if !again.AlreadyDone || again.CourseCompleted {
		t.Fatalf("repeat %+v", again)
	}
	if l, c := h.outbox(t, h.Tenant, edu.EventLessonCompleted), h.outbox(t, h.Tenant, edu.EventCourseCompleted); l != 4 || c != 1 {
		t.Fatalf("events lesson %d course %d", l, c)
	}

	sum := testkit.JSON[edu.Summary](t, h.do(t, "GET", "/v1/edu/progress", tok, nil, 200))
	if sum.LessonsCompleted != 4 || sum.CoursesCompleted != 1 || sum.QuizzesPassed != quizzesIn(t, h, tok, "owletly-tour", "shop-profile", "invite-team", "first-order") || sum.MinutesLearned == 0 || sum.Streak.Current != 1 ||
		!sum.Streak.ActiveToday || sum.Next == nil || sum.Next.Slug != "books-how-it-works" || len(sum.Recent) == 0 || sum.LessonsTotal < 24 {
		t.Fatalf("summary %+v", sum)
	}
	if sum.Courses[0].Status != "completed" || sum.Courses[0].Percent != 100 || sum.Courses[0].CompletedAt == nil {
		t.Fatalf("course progress %+v", sum.Courses[0])
	}
	// a learning day tomorrow keeps the streak going
	h.Clock.Advance(24 * time.Hour)
	tok = h.TokenFor(t, h.Tenant, uid, "viewer") // the old token expired with the clock
	h.finish(t, tok, "books-how-it-works")
	if sum = testkit.JSON[edu.Summary](t, h.do(t, "GET", "/v1/edu/progress", tok, nil, 200)); sum.Streak.Current != 2 || sum.Streak.Longest != 2 {
		t.Fatalf("streak %+v", sum.Streak)
	}
}

func TestTipsAndFlags(t *testing.T) {
	h := newHarness(t)
	h.install(t)
	uid := ids.New()
	tok := h.TokenFor(t, h.Tenant, uid, "sales")
	tips := testkit.JSON[edu.Tips](t, h.do(t, "GET", "/v1/edu/tips?product=keeper&context=inbox", tok, nil, 200))
	if !tips.Enabled || len(tips.Data) == 0 || len(tips.Data) > 3 {
		t.Fatalf("tips %+v", tips)
	}
	for _, l := range tips.Data {
		if l.Product != "keeper" || l.Status != "not_started" {
			t.Fatalf("tip %+v", l)
		}
	}
	first := tips.Data[0].Slug
	h.do(t, "POST", "/v1/edu/lessons/"+first+"/start", tok, nil, 200) // read → no longer a tip
	second := testkit.JSON[edu.Tips](t, h.do(t, "GET", "/v1/edu/tips?product=keeper&context=inbox&limit=3", tok, nil, 200))
	for _, l := range second.Data {
		if l.Slug == first {
			t.Fatal("a started lesson is still offered as a tip")
		}
	}
	if len(second.Data) > 0 {
		h.do(t, "POST", "/v1/edu/lessons/"+second.Data[0].Slug+"/dismiss", tok, nil, http.StatusNoContent)
		third := testkit.JSON[edu.Tips](t, h.do(t, "GET", "/v1/edu/tips?product=keeper&context=inbox", tok, nil, 200))
		for _, l := range third.Data {
			if l.Slug == second.Data[0].Slug {
				t.Fatal("a dismissed tip came back")
			}
		}
	}
	for _, bad := range []string{"?product=acme", "?limit=9", "?context=In%20Box", "?limit=x"} {
		if rec := h.do(t, "GET", "/v1/edu/tips"+bad, tok, nil, 0); rec.Code/100 != 4 {
			t.Fatalf("tips%s = %d", bad, rec.Code)
		}
	}

	// flags: tips off → empty and disabled; quizzes off → hidden and refused
	if err := h.Deps.Flags.Set(h.ctx, &h.Tenant, edu.FlagTips, false, "test"); err != nil {
		t.Fatal(err)
	}
	if err := h.Deps.Flags.Set(h.ctx, &h.Tenant, edu.FlagQuizzes, false, "test"); err != nil {
		t.Fatal(err)
	}
	off := testkit.JSON[edu.Tips](t, h.do(t, "GET", "/v1/edu/tips?product=keeper", tok, nil, 200))
	if off.Enabled || len(off.Data) != 0 {
		t.Fatalf("tips while off %+v", off)
	}
	l := testkit.JSON[edu.Lesson](t, h.do(t, "GET", "/v1/edu/lessons/owletly-tour", tok, nil, 200))
	if len(l.Quiz) != 0 || l.HasQuiz {
		t.Fatalf("quiz shown while off %+v", l.Quiz)
	}
	if rec := h.do(t, "POST", "/v1/edu/lessons/owletly-tour/quiz", tok, map[string]any{"answers": map[string]string{"q1": "keeper"}}, 403); testkit.ProblemCode(rec) != "quizzes_disabled" {
		t.Fatalf("quiz while off %s", rec.Body.String())
	}
	// the setting turns tips off per workspace too
	if err := h.Deps.Flags.Set(h.ctx, &h.Tenant, edu.FlagTips, true, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Deps.Settings.Set(h.ctx, &h.Tenant, edu.ModuleID, map[string]any{"show_tips": false}, "test"); err != nil {
		t.Fatal(err)
	}
	if off = testkit.JSON[edu.Tips](t, h.do(t, "GET", "/v1/edu/tips", tok, nil, 200)); off.Enabled {
		t.Fatal("show_tips=false still serves tips")
	}
}

func TestProgressIsPerUserAndTenant(t *testing.T) {
	h := newHarness(t)
	h.install(t)
	alice, bob := ids.New(), ids.New()
	ta, tb := h.TokenFor(t, h.Tenant, alice, "owner"), h.TokenFor(t, h.Tenant, bob, "warehouse")
	h.finish(t, ta, "shop-profile")
	if s := testkit.JSON[edu.Summary](t, h.do(t, "GET", "/v1/edu/progress", tb, nil, 200)); s.LessonsCompleted != 0 {
		t.Fatalf("bob sees alice's progress %+v", s)
	}
	other := testkit.NewTenant(t, h.DB)
	to := h.TokenFor(t, other, alice, "owner") // same user id, another workspace
	if s := testkit.JSON[edu.Summary](t, h.do(t, "GET", "/v1/edu/progress", to, nil, 200)); s.LessonsCompleted != 0 || s.LessonsTotal == 0 {
		t.Fatalf("progress leaked across workspaces %+v", s)
	}
	var n int
	if err := h.DB.InTenantReadTx(h.ctx, other, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM edu.progress`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("RLS: other tenant sees %d progress rows (%v)", n, err)
	}
	// the dangerous reset action wipes one member's history in one workspace
	out, err := h.mod.RunAction(h.ctx, module.ActionCall{Key: edu.ActionResetProgress, TenantID: &h.Tenant,
		Input: json.RawMessage(`{"user_id":"` + alice.String() + `"}`), Confirm: true})
	if err != nil || out.(edu.ResetCounts).Progress != 1 {
		t.Fatalf("reset %+v %v", out, err)
	}
	if s := testkit.JSON[edu.Summary](t, h.do(t, "GET", "/v1/edu/progress", ta, nil, 200)); s.LessonsCompleted != 0 || s.Streak.Current != 0 {
		t.Fatalf("after reset %+v", s)
	}
}

// Global content: workspace transactions read published rows only and can never write; drafts are invisible.
func TestContentRLSAndDrafts(t *testing.T) {
	h := newHarness(t)
	h.install(t)
	tok := h.Token(t, "owner")
	str := func(s string) *string { return &s }
	min := 3
	c, err := h.academy.CreateCourse(h.ctx, contracts.AcademyCourseInput{Slug: str("secret-course"), Product: str("keeper"),
		TitleEN: str("Secret"), TitleBN: str("গোপন")})
	if err != nil || c.Status != "draft" {
		t.Fatalf("create %+v %v", c, err)
	}
	pub := "published"
	l, err := h.academy.CreateLesson(h.ctx, c.ID, contracts.AcademyLessonInput{Slug: str("secret-lesson"), TitleEN: str("S"), TitleBN: str("এস"),
		BodyEN: str("body"), BodyBN: str("বডি"), Minutes: &min, Status: &pub})
	if err != nil || l.Product != "keeper" {
		t.Fatalf("lesson %+v %v", l, err)
	}
	// lesson published, course still draft → invisible
	h.do(t, "GET", "/v1/edu/lessons/secret-lesson", tok, nil, 404)
	h.do(t, "GET", "/v1/edu/courses/secret-course", tok, nil, 404)
	h.do(t, "POST", "/v1/edu/lessons/secret-lesson/complete", tok, nil, 404)

	err = h.DB.InTenantTx(h.ctx, h.Tenant, func(tx pgx.Tx) error {
		var drafts int
		if err := tx.QueryRow(h.ctx, `SELECT count(*) FROM edu.courses WHERE status = 'draft'`).Scan(&drafts); err != nil || drafts != 0 {
			t.Errorf("tenant sees %d draft courses (%v)", drafts, err)
		}
		tag, err := tx.Exec(h.ctx, `UPDATE edu.lessons SET title_en = 'hacked'`)
		if err != nil || tag.RowsAffected() != 0 {
			t.Errorf("tenant updated %d lessons (%v)", tag.RowsAffected(), err)
		}
		tag, err = tx.Exec(h.ctx, `DELETE FROM edu.courses`)
		if err != nil || tag.RowsAffected() != 0 {
			t.Errorf("tenant deleted %d courses (%v)", tag.RowsAffected(), err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	err = h.DB.InTenantTx(h.ctx, h.Tenant, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `INSERT INTO edu.courses (id, slug, product, title_en, title_bn, status, created_at, updated_at)
			VALUES ($1, 'evil', 'erp', 'x', 'x', 'published', now(), now())`, ids.New())
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "row-level security") {
		t.Fatalf("tenant inserted global content: %v", err)
	}
	// publish the course → visible
	if _, err := h.academy.UpdateCourse(h.ctx, c.ID, contracts.AcademyCourseInput{Status: &pub}); err != nil {
		t.Fatal(err)
	}
	h.do(t, "GET", "/v1/edu/lessons/secret-lesson", tok, nil, 200)
}

func TestOpsAuthoringAuthz(t *testing.T) {
	h := newHarness(t)
	admin := h.PlatformAdminToken(t)
	owner := h.Token(t, "owner")

	// workspace roles never author: no /v1 route, and /ops/v1 is platform-admin only
	if rec := h.do(t, "POST", "/v1/edu/courses", owner, map[string]any{"slug": "x"}, 0); rec.Code != 405 && rec.Code != 404 {
		t.Fatalf("POST /v1/edu/courses = %d", rec.Code)
	}
	if rec := h.do(t, "GET", "/ops/v1/edu/courses", owner, nil, 403); testkit.ProblemCode(rec) != "platform_admin_required" {
		t.Fatalf("owner on ops: %s", rec.Body.String())
	}
	h.do(t, "GET", "/ops/v1/edu/courses", "", nil, 401)

	// read-only operators read, never write
	roID := ids.New()
	if _, err := h.Deps.Settings.Set(h.ctx, nil, "ops", map[string]any{"read_only_operators": []any{roID.String()}}, "test"); err != nil {
		t.Fatal(err)
	}
	ro, _, err := h.Deps.Platform.Tokens.Issue(auth.TokenInput{UserID: roID, PlatformAdmin: true, Name: "read only"})
	if err != nil {
		t.Fatal(err)
	}
	h.do(t, "GET", "/ops/v1/edu/courses", ro, nil, 200)
	h.do(t, "POST", "/ops/v1/edu/courses", ro, map[string]any{"slug": "ro-course", "product": "erp", "title_en": "R", "title_bn": "আর"}, 403)

	// a platform admin authors end to end
	starter := testkit.JSON[contracts.AcademyStarterResult](t, h.do(t, "POST", "/ops/v1/edu/starter", admin, map[string]any{"overwrite": false}, 200))
	if starter.LessonsCreated < 24 {
		t.Fatalf("starter %+v", starter)
	}
	c := testkit.JSON[contracts.AcademyCourse](t, h.do(t, "POST", "/ops/v1/edu/courses", admin,
		map[string]any{"slug": "new-course", "product": "live", "title_en": "Live tips", "title_bn": "লাইভ টিপস"}, 201))
	if c.Status != "draft" || c.Source != "authored" || !strings.HasPrefix(c.UpdatedBy, "platform_admin:") {
		t.Fatalf("course %+v", c)
	}
	h.do(t, "POST", "/ops/v1/edu/courses", admin, map[string]any{"slug": "new-course", "product": "live", "title_en": "Dup", "title_bn": "ডুপ"}, 409)
	quiz := []map[string]any{{"id": "q1", "prompt_en": "?", "prompt_bn": "?", "answer": "zz",
		"options": []map[string]any{{"id": "a", "text_en": "A", "text_bn": "ক"}, {"id": "b", "text_en": "B", "text_bn": "খ"}}}}
	lessonBody := map[string]any{"slug": "new-lesson", "title_en": "T", "title_bn": "টি", "body_en": "Body", "body_bn": "বডি",
		"minutes": 3, "contexts": []string{"live"}, "quiz": quiz}
	if rec := h.do(t, "POST", "/ops/v1/edu/courses/"+c.ID.String()+"/lessons", admin, lessonBody, 0); rec.Code/100 != 4 ||
		testkit.ProblemCode(rec) != "validation_failed" {
		t.Fatalf("bad quiz answer accepted: %d %s", rec.Code, rec.Body.String())
	}
	quiz[0]["answer"] = "b"
	l := testkit.JSON[contracts.AcademyLesson](t, h.do(t, "POST", "/ops/v1/edu/courses/"+c.ID.String()+"/lessons", admin, lessonBody, 201))
	if l.Product != "live" || l.Status != "draft" || len(l.Quiz) != 1 || l.Quiz[0].Answer != "b" {
		t.Fatalf("lesson %+v", l)
	}
	h.do(t, "PATCH", "/ops/v1/edu/lessons/"+l.ID.String(), admin, map[string]any{"status": "published"}, 200)
	h.do(t, "PATCH", "/ops/v1/edu/courses/"+c.ID.String(), admin, map[string]any{"status": "published"}, 200)
	tok := h.Token(t, "sales")
	h.do(t, "GET", "/v1/edu/lessons/new-lesson", tok, nil, 200)
	h.do(t, "POST", "/v1/edu/lessons/new-lesson/start", tok, nil, 200)

	// reorder: every course exactly once
	list := testkit.JSON[struct {
		Data []contracts.AcademyCourse `json:"data"`
	}](t, h.do(t, "GET", "/ops/v1/edu/courses", admin, nil, 200))
	idsOrder := []uuid.UUID{c.ID}
	for _, x := range list.Data {
		if x.ID != c.ID {
			idsOrder = append(idsOrder, x.ID)
		}
	}
	h.do(t, "PUT", "/ops/v1/edu/courses/order", admin, map[string]any{"course_ids": idsOrder[:2]}, 0)
	re := testkit.JSON[struct {
		Data []contracts.AcademyCourse `json:"data"`
	}](t, h.do(t, "PUT", "/ops/v1/edu/courses/order", admin, map[string]any{"course_ids": idsOrder}, 200))
	if re.Data[0].ID != c.ID {
		t.Fatalf("order %+v", re.Data[0])
	}
	if first := testkit.JSON[struct {
		Data []edu.Course `json:"data"`
	}](t, h.do(t, "GET", "/v1/edu/courses", tok, nil, 200)); first.Data[0].Slug != "new-course" {
		t.Fatalf("workspace order %+v", first.Data[0])
	}

	// learners started it: delete is refused, unpublish works
	if rec := h.do(t, "DELETE", "/ops/v1/edu/lessons/"+l.ID.String(), admin, nil, 409); testkit.ProblemCode(rec) != "has_progress" {
		t.Fatalf("delete with progress %s", rec.Body.String())
	}
	h.do(t, "DELETE", "/ops/v1/edu/courses/"+c.ID.String(), admin, nil, 409)
	h.do(t, "PATCH", "/ops/v1/edu/courses/"+c.ID.String(), admin, map[string]any{"status": "draft"}, 200)
	h.do(t, "GET", "/v1/edu/lessons/new-lesson", tok, nil, 404)

	// a fresh draft without progress can be deleted
	d := testkit.JSON[contracts.AcademyCourse](t, h.do(t, "POST", "/ops/v1/edu/courses", admin,
		map[string]any{"slug": "temp-course", "product": "xr", "title_en": "Temp", "title_bn": "টেম্প"}, 201))
	h.do(t, "DELETE", "/ops/v1/edu/courses/"+d.ID.String(), admin, nil, 204)
	h.do(t, "GET", "/ops/v1/edu/courses/"+d.ID.String(), admin, nil, 404)
	h.do(t, "GET", "/ops/v1/edu/courses/not-a-uuid", admin, nil, 0)

	st := testkit.JSON[contracts.AcademyStats](t, h.do(t, "GET", "/ops/v1/edu/stats", ro, nil, 200))
	if st.Learners != 1 || st.Workspaces != 1 || st.LessonsStarted != 1 || st.PublishedCourses < 6 {
		t.Fatalf("stats %+v", st)
	}
	// authoring is audited (global: no tenant)
	var audited int
	if err := h.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.audit_log WHERE action LIKE 'edu.%' AND tenant_id IS NULL`).Scan(&audited)
	}); err != nil || audited < 6 {
		t.Fatalf("audit rows %d (%v)", audited, err)
	}
}
