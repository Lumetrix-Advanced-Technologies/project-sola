package edu

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func TestManifest(t *testing.T) {
	m := New().Manifest()
	must.NoErr(t, module.ValidateManifest(m))
	if m.ID != "edu" || m.Product != "edu" || m.Color != "#1D85C4" || m.Tier != module.TierSuite || !strings.HasPrefix(m.Name, "owlEDU") {
		t.Fatalf("manifest identity %+v", m)
	}
	var perms []string
	for _, p := range m.Permissions {
		perms = append(perms, p.Key)
	}
	if !slices.Equal(perms, []string{PermRead, PermManage}) {
		t.Fatalf("permissions %v", perms)
	}
	var flags []string
	for _, f := range m.Flags {
		flags = append(flags, f.Key)
		if !f.Default {
			t.Errorf("flag %s should default on", f.Key)
		}
	}
	if !slices.Equal(flags, []string{FlagTips, FlagQuizzes}) {
		t.Fatalf("flags %v", flags)
	}
	acts := map[string]module.ActionSpec{}
	for _, a := range m.Actions {
		acts[a.Key] = a
	}
	if a := acts[ActionReseed]; a.Scope != module.ScopeGlobal || a.Dangerous {
		t.Fatalf("reseed action %+v", a)
	}
	// BUG-1039: the action says what a run without overwrite does since BUG-0626 (an upgrade refreshes the starter rows
	// nobody edited), and that overwrite also takes back the operator's edits
	for _, phrase := range []string{"older than this version", "nobody has edited", "With overwrite", "operator edits included",
		"status and order are kept", "Authored content is never touched"} {
		if d := acts[ActionReseed].Description; !strings.Contains(d, phrase) {
			t.Errorf("reseed action description %q does not say %q", d, phrase)
		}
	}
	if d := acts[ActionReseed].InputSchema["properties"].(map[string]any)["overwrite"].(map[string]any)["description"].(string); !strings.Contains(d, "an operator edited") {
		t.Errorf("overwrite description %q does not say it restores the operator-edited starter content", d)
	}
	if a := acts[ActionResetProgress]; a.Scope != module.ScopeTenant || !a.Dangerous {
		t.Fatalf("reset action %+v", a)
	}
	if !slices.Equal(m.Publishes, []string{EventLessonCompleted, EventCourseCompleted}) {
		t.Fatalf("publishes %v", m.Publishes)
	}
	for k, v := range m.Settings.Defaults {
		if _, ok := m.Settings.Schema["properties"].(map[string]any)[k]; !ok {
			t.Errorf("default %s=%v has no schema property", k, v)
		}
	}
}

func hasBengali(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.Is(unicode.Bengali, r) }) >= 0
}

// bengaliListMarker is a line that reads as a numbered list item but numbers it in Bengali digits (BUG-0626).
var bengaliListMarker = regexp.MustCompile(`^\s*[০-৯]+[.)]\s`)

// The starter academy is the founders' brief: >= 6 courses, >= 24 short lessons, Bangla + English, practical, and
// every row must pass the same validation as operator-authored content.
func TestStarterContentIsValidAndBilingual(t *testing.T) {
	courses := starterCourses()
	if len(courses) < 6 {
		t.Fatalf("%d starter courses, want >= 6", len(courses))
	}
	slugs := map[string]bool{}
	lessons, quizzes := 0, 0
	productsSeen := map[string]bool{}
	for _, sc := range courses {
		var c contracts.AcademyCourse
		if err := applyCourse(&c, sc.input(), true); err != nil {
			t.Fatalf("course %s: %v", sc.Slug, err)
		}
		if c.Status != contracts.AcademyPublished || slugs[sc.Slug] {
			t.Fatalf("course %s: status %s, duplicate %v", sc.Slug, c.Status, slugs[sc.Slug])
		}
		slugs[sc.Slug] = true
		if !hasBengali(sc.TitleBN) || !hasBengali(sc.SummaryBN) {
			t.Errorf("course %s: Bangla title/summary missing", sc.Slug)
		}
		if len(sc.Lessons) < 2 {
			t.Errorf("course %s has %d lessons", sc.Slug, len(sc.Lessons))
		}
		for _, sl := range sc.Lessons {
			l := contracts.AcademyLesson{CourseID: uuid.New()}
			if err := applyLesson(&l, sl.input(sc), true); err != nil {
				t.Fatalf("lesson %s: %v", sl.Slug, err)
			}
			if slugs[sl.Slug] {
				t.Fatalf("duplicate slug %s", sl.Slug)
			}
			slugs[sl.Slug] = true
			lessons++
			productsSeen[l.Product] = true
			if !hasBengali(sl.BodyBN) || !hasBengali(sl.TitleBN) || hasBengali(sl.BodyEN) {
				t.Errorf("lesson %s: languages mixed up", sl.Slug)
			}
			if sl.Minutes > 10 || len(sl.Contexts) == 0 || sl.SummaryEN == "" || sl.SummaryBN == "" {
				t.Errorf("lesson %s: short lessons need a summary, contexts and <= 10 minutes", sl.Slug)
			}
			if oldBrand := "S" + "ola"; strings.Contains(sl.BodyEN, oldBrand) || strings.Contains(sl.BodyBN, oldBrand) {
				t.Errorf("lesson %s still names the old brand", sl.Slug)
			}
			// BUG-0626: "১." is not a markdown list marker (CommonMark takes ASCII digits only), so such a list renders as
			// one run-on paragraph; lists use "1." in both languages
			for _, body := range []string{sl.BodyEN, sl.BodyBN} {
				for _, line := range strings.Split(body, "\n") {
					if bengaliListMarker.MatchString(line) {
						t.Errorf("lesson %s: list item with a Bengali-digit marker (not a markdown list): %q", sl.Slug, line)
					}
				}
			}
			if len(l.Quiz) > 0 {
				quizzes++
			}
		}
	}
	if lessons < 24 {
		t.Fatalf("%d starter lessons, want >= 24", lessons)
	}
	if quizzes < 10 {
		t.Errorf("only %d lessons have a quiz", quizzes)
	}
	for _, p := range []string{"owletly", "erp", "keeper", "live", "xr", "payments"} {
		if !productsSeen[p] {
			t.Errorf("no starter lesson for product %s", p)
		}
	}
}

func quizFixture() []contracts.AcademyQuizQuestion {
	return []contracts.AcademyQuizQuestion{
		question("q1", "One?", "এক?", "a", "because", "কারণ", opt("a", "A", "ক"), opt("b", "B", "খ")),
		question("q2", "Two?", "দুই?", "b", "", "", opt("a", "A", "ক"), opt("b", "B", "খ"), opt("c", "C", "গ")),
	}
}

func TestGradeQuiz(t *testing.T) {
	quiz := quizFixture()
	correct, score, passed, res, err := gradeQuiz(quiz, map[string]string{"q1": "a", "q2": "b"}, 60)
	if err != nil || correct != 2 || score != 100 || !passed || len(res) != 2 || !res[0].Correct || res[0].ExplainEN != "because" {
		t.Fatalf("all right: %d %d %v %+v %v", correct, score, passed, res, err)
	}
	correct, score, passed, res, err = gradeQuiz(quiz, map[string]string{"q1": "a", "q2": "c"}, 60)
	if err != nil || correct != 1 || score != 50 || passed || res[1].Correct || res[1].CorrectOption != "b" || res[1].Chosen != "c" {
		t.Fatalf("half: %d %d %v %+v %v", correct, score, passed, res, err)
	}
	if _, _, passed, _, _ = gradeQuiz(quiz, map[string]string{"q1": "a", "q2": "c"}, 50); !passed {
		t.Fatal("50% passes a 50% bar")
	}
	for name, answers := range map[string]map[string]string{
		"missing":          {"q1": "a"},
		"unknown question": {"q1": "a", "q2": "b", "q9": "a"},
		"invalid option":   {"q1": "z", "q2": "b"},
		"blank":            {"q1": " ", "q2": "b"},
	} {
		_, _, _, _, err := gradeQuiz(quiz, answers, 60)
		if apperr.From(err).Code != "validation_failed" {
			t.Errorf("%s: err %v", name, err)
		}
	}
	if _, _, _, _, err := gradeQuiz(nil, map[string]string{"q1": "a"}, 60); apperr.From(err).Code != "no_quiz" {
		t.Fatalf("no quiz: %v", err)
	}
}

func TestPublicQuizHidesAnswers(t *testing.T) {
	raw, err := json.Marshal(publicQuiz(quizFixture()))
	must.NoErr(t, err)
	s := string(raw)
	if strings.Contains(s, `"answer"`) || strings.Contains(s, "explain") || strings.Contains(s, "because") || !strings.Contains(s, `"prompt_bn"`) {
		t.Fatalf("public quiz leaks or loses fields: %s", s)
	}
}

func TestValidateLessonRejectsBadInput(t *testing.T) {
	str := func(s string) *string { return &s }
	n := func(i int) *int { return &i }
	base := func() contracts.AcademyLessonInput {
		return contracts.AcademyLessonInput{Slug: str("a-lesson"), TitleEN: str("T"), TitleBN: str("টি"), BodyEN: str("b"), BodyBN: str("বি"),
			Minutes: n(3)}
	}
	l := contracts.AcademyLesson{Product: "keeper"}
	if err := applyLesson(&l, base(), true); err != nil || l.Status != contracts.AcademyDraft || l.Difficulty != "beginner" {
		t.Fatalf("valid lesson: %v %+v", err, l)
	}
	cases := map[string]func(*contracts.AcademyLessonInput){
		"missing body": func(in *contracts.AcademyLessonInput) { in.BodyBN = nil },
		"bad slug":     func(in *contracts.AcademyLessonInput) { in.Slug = str("Bad Slug!") },
		"minutes":      func(in *contracts.AcademyLessonInput) { in.Minutes = n(0) },
		"product":      func(in *contracts.AcademyLessonInput) { in.Product = str("acme") },
		"status":       func(in *contracts.AcademyLessonInput) { in.Status = str("live") },
		"context":      func(in *contracts.AcademyLessonInput) { in.Contexts = &[]string{"In Box"} },
		"quiz answer":  func(in *contracts.AcademyLessonInput) { q := quizFixture(); q[0].Answer = "z"; in.Quiz = &q },
		"quiz dup id":  func(in *contracts.AcademyLessonInput) { q := quizFixture(); q[1].ID = "q1"; in.Quiz = &q },
		"one option": func(in *contracts.AcademyLessonInput) {
			q := quizFixture()
			q[0].Options = q[0].Options[:1]
			in.Quiz = &q
		},
		"missing bn":    func(in *contracts.AcademyLessonInput) { q := quizFixture(); q[0].PromptBN = ""; in.Quiz = &q },
		"too long body": func(in *contracts.AcademyLessonInput) { in.BodyEN = str(strings.Repeat("x", maxBody+1)) },
	}
	for name, mut := range cases {
		in := base()
		mut(&in)
		l := contracts.AcademyLesson{Product: "keeper"}
		if err := applyLesson(&l, in, true); apperr.From(err).Code != "validation_failed" {
			t.Errorf("%s: err %v", name, err)
		}
	}
	// patch: nil fields stay
	l = contracts.AcademyLesson{Product: "keeper"}
	_ = applyLesson(&l, base(), true)
	if err := applyLesson(&l, contracts.AcademyLessonInput{TitleEN: str("New")}, false); err != nil || l.TitleEN != "New" || l.BodyBN != "বি" {
		t.Fatalf("patch: %v %+v", err, l)
	}
}

func TestValidateCourse(t *testing.T) {
	str := func(s string) *string { return &s }
	var c contracts.AcademyCourse
	if err := applyCourse(&c, contracts.AcademyCourseInput{Slug: str("c1"), Product: str("erp"), TitleEN: str("C"), TitleBN: str("সি")}, true); err != nil ||
		c.Status != contracts.AcademyDraft {
		t.Fatalf("valid course: %v %+v", err, c)
	}
	if err := applyCourse(&c, contracts.AcademyCourseInput{Product: str("books")}, false); apperr.From(err).Code != "validation_failed" {
		t.Fatalf("module id is not a product: %v", err)
	}
	var d contracts.AcademyCourse
	if err := applyCourse(&d, contracts.AcademyCourseInput{Slug: str("c2")}, true); apperr.From(err).Code != "validation_failed" ||
		len(apperr.From(err).Fields) != 3 {
		t.Fatalf("required fields: %v", err)
	}
}

func TestComputeStreak(t *testing.T) {
	day := func(s string) time.Time { d, _ := time.Parse(time.DateOnly, s); return d }
	today := day("2026-12-03")
	cases := []struct {
		name         string
		days         []string
		cur, longest int
		last         string
	}{
		{"none", nil, 0, 0, ""},
		{"today only", []string{"2026-12-03"}, 1, 1, "2026-12-03"},
		{"through yesterday", []string{"2026-11-30", "2026-12-01", "2026-12-02"}, 3, 3, "2026-12-02"},
		{"broken", []string{"2026-11-28", "2026-11-29", "2026-11-30", "2026-12-01"}, 0, 4, "2026-12-01"},
		{"gap then today", []string{"2026-11-20", "2026-11-21", "2026-11-22", "2026-12-02", "2026-12-03"}, 2, 3, "2026-12-03"},
		{"unsorted dupes", []string{"2026-12-03", "2026-12-02", "2026-12-03"}, 2, 2, "2026-12-03"},
	}
	for _, c := range cases {
		var ds []time.Time
		for _, d := range c.days {
			ds = append(ds, day(d))
		}
		cur, longest, last := computeStreak(ds, today)
		got := ""
		if last != nil {
			got = last.Format(time.DateOnly)
		}
		if cur != c.cur || longest != c.longest || got != c.last {
			t.Errorf("%s: cur %d longest %d last %q", c.name, cur, longest, got)
		}
	}
}

func TestRankTips(t *testing.T) {
	mk := func(slug, product, diff string, pos, coursePos int, seen bool, ctx ...string) tipCandidate {
		return tipCandidate{Summary: LessonSummary{Slug: slug, Product: product, Difficulty: diff, Position: pos}, Contexts: ctx,
			CoursePosition: coursePos, Seen: seen}
	}
	cands := []tipCandidate{
		mk("k-adv-inbox", "keeper", "advanced", 10, 1, false, "inbox"),
		mk("k-begin", "keeper", "beginner", 20, 1, false, "settings"),
		mk("k-inbox", "keeper", "beginner", 30, 1, false, "inbox"),
		mk("k-seen", "keeper", "beginner", 5, 0, true, "inbox"),
		mk("e-inbox", "erp", "beginner", 10, 0, false, "inbox"),
		mk("k-late", "keeper", "beginner", 10, 2, false),
	}
	slugs := func(ls []LessonSummary) []string {
		var out []string
		for _, l := range ls {
			out = append(out, l.Slug)
		}
		return out
	}
	if got := slugs(rankTips(cands, "keeper", "inbox", 3)); !slices.Equal(got, []string{"k-inbox", "k-adv-inbox", "k-begin"}) {
		t.Fatalf("keeper/inbox = %v", got)
	}
	if got := slugs(rankTips(cands, "keeper", "", 3)); !slices.Equal(got, []string{"k-begin", "k-inbox", "k-late"}) {
		t.Fatalf("keeper = %v", got)
	}
	if got := slugs(rankTips(cands, "", "inbox", 2)); !slices.Equal(got, []string{"e-inbox", "k-inbox"}) {
		t.Fatalf("inbox = %v", got)
	}
	if got := rankTips(cands, "xr", "", 3); len(got) != 0 {
		t.Fatalf("xr = %v", got)
	}
}

func TestPersonaFreeNames(t *testing.T) {
	// the academy never presents Owletly as the seller to shoppers; lessons say so explicitly
	var found bool
	for _, sc := range starterCourses() {
		for _, sl := range sc.Lessons {
			if strings.Contains(sl.BodyEN, "never appears as the seller") || strings.Contains(sl.BodyEN, "never presents itself as Owletly") {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("the starter academy should teach that the shop, not Owletly, is the seller (D-587)")
	}
}

// API keys carry no user: progress endpoints refuse them before touching the database.
func TestProgressNeedsAUser(t *testing.T) {
	s := &service{}
	ctx := t.Context()
	tid := uuid.New()
	_, err1 := s.Start(ctx, tid, uuid.Nil, "x")
	_, err2 := s.Complete(ctx, tid, uuid.Nil, "x")
	_, err3 := s.Quiz(ctx, tid, uuid.Nil, "x", map[string]string{"q1": "a"})
	err4 := s.DismissTip(ctx, tid, uuid.Nil, "x")
	for i, err := range []error{err1, err2, err3, err4} {
		if apperr.From(err).Code != "user_required" || apperr.From(err).Status() != 403 {
			t.Errorf("call %d: %v", i, err)
		}
	}
}
