package e2e

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Scenario — owlEDU, the merchant academy (D-663, ADR-0023).
//
// The academy's content is GLOBAL (written by the Owletly team on /ops/v1/edu); progress is per person per workspace.
//
//	tips_for_a_product      a merchant in a fresh workspace reads the contextual tips of a product screen (owlKEEPER's
//	                        inbox first): 1-3 unread lessons of that product; an unknown product or limit is 400 validation_failed
//	lesson_and_quiz         the merchant opens a tipped lesson that has a quiz (both languages, quiz WITHOUT the answer
//	                        key), starts it, submits an answer that is not an option (400, no attempt counted), a wrong
//	                        answer (graded on the server: not passed, the lesson stays started, the correct option is
//	                        revealed) and then the revealed right answer (passed: the lesson is completed); completing
//	                        again is idempotent and the lesson leaves the tips
//	progress_per_user       the progress survives a new sign-in; a second member of the same workspace (a viewer) has
//	                        none of it, still gets the lesson as a tip, and can learn too (edu.read is every role's)
//	other_tenant_isolated   the SAME person, invited into another workspace, starts there from zero (lesson not started,
//	                        empty summary) and their learning there does not touch the first workspace's; that
//	                        workspace's owner sees nothing either
//	non_admin_cannot_author the workspace owner (who holds edu.manage by role), a viewer, the demo accountant and an API
//	                        key are refused on /ops/v1/edu (403 platform_admin_required); the workspace API has no
//	                        authoring route; an API key cannot keep progress (403 user_required)
//	admin_publishes_lesson  the platform admin creates a draft course and a lesson with a quiz (validation 400, slug
//	                        409); merchants cannot see it while the course is a draft; once published the merchant
//	                        finds it in the academy and as the top tip of its screen, passes its quiz (the one-lesson
//	                        course is completed) and every workspace sees the same content; the change is audited, the
//	                        stats count the learner; unpublished it disappears again. Cleanup resets the learner and
//	                        deletes the course (or leaves it unpublished)
func TestOwlEDU(t *testing.T) {
	e := E2E(t)
	st := e.Ops.Get(t, "/ops/v1/edu/stats").Expect(t, 200)
	if st.J.Get("published_lessons").Int() == 0 {
		t.Fatalf("the owlEDU academy is empty on this stack: run `make seed` or the action edu.reseed_starter_content\n%s", st.Dump())
	}

	// A fresh workspace: its owner has no learning history whatever earlier runs did.
	w := e.NewWorkspace(t, "BD", "Academy")
	pw := "e2e-only-" + w.Slug
	m := w.Owner

	var lesson J         // the tipped lesson with a quiz the merchant takes
	var answerKey J      // its answer key (platform admin's view)
	var product string   // the product whose tips were read
	var other *Workspace // the second workspace the same person joins
	var viewer *Client   // a viewer of the first workspace
	var mOther *Client   // the merchant signed in to the other workspace

	ok := t.Run("tips_for_a_product", func(t *testing.T) {
		cs := m.Get(t, "/v1/edu/courses").Expect(t, 200)
		Check(t, cs, len(cs.J.Get("data").Arr()) > 0, "a new workspace sees no published course")
		Eq(t, cs, "tips enabled by default", cs.J.Get("settings.tips_enabled").Bool(), true)
		Eq(t, cs, "quizzes enabled by default", cs.J.Get("settings.quizzes_enabled").Bool(), true)
		for _, c := range cs.J.Get("data").Arr() {
			Check(t, cs, c.Get("status").Str() == "not_started" && c.Get("completed").Int() == 0,
				"a fresh member already has progress on course %s: %s", c.Get("slug").Str(), c)
		}

		// owlKEEPER's inbox first; other product screens only if an operator removed every keeper quiz
		for _, pc := range [][2]string{{"keeper", "inbox"}, {"erp", "orders"}, {"payments", "payments"}, {"owletly", "onboarding"}, {"live", "live"}, {"erp", "books"}} {
			r := m.Get(t, "/v1/edu/tips?product="+pc[0]+"&context="+pc[1]).Expect(t, 200)
			Eq(t, r, "tips enabled", r.J.Get("enabled").Bool(), true)
			tips := r.J.Get("data").Arr()
			Check(t, r, len(tips) >= 1 && len(tips) <= 3, "tips for %s/%s: want 1-3 lessons, got %d", pc[0], pc[1], len(tips))
			for _, x := range tips {
				Eq(t, r, "tip product", x.Get("product").Str(), pc[0])
				Eq(t, r, "a tip is an unread lesson", x.Get("status").Str(), "not_started")
			}
			if l, found := r.J.Get("data").Find(func(x J) bool { return x.Get("has_quiz").Bool() }); found {
				lesson, product = l, pc[0]
				break
			}
			t.Logf("no tip with a quiz for %s/%s; trying another product screen", pc[0], pc[1])
		}
		Check(t, nil, lesson.Exists(), "no product screen offers a tipped lesson with a quiz")
		Check(t, nil, len(m.Get(t, "/v1/edu/tips?limit=3").Expect(t, 200).J.Get("data").Arr()) == 3, "tips without a product: want 3")

		m.Get(t, "/v1/edu/tips?product=nope").Problem(t, 400, "validation_failed")
		m.Get(t, "/v1/edu/tips?product="+product+"&limit=9").Problem(t, 400, "validation_failed")
		m.Get(t, "/v1/edu/tips?limit=x").Problem(t, 400, "validation_failed")
	})
	if !ok {
		return
	}
	lid := lesson.Get("id").Str()

	ok = t.Run("lesson_and_quiz", func(t *testing.T) {
		v := m.Get(t, "/v1/edu/lessons/"+lid).Expect(t, 200)
		Check(t, v, v.J.Get("body_en").Str() != "" && v.J.Get("body_bn").Str() != "", "the lesson lacks a body in one language")
		Eq(t, v, "not started yet", v.J.Get("status").Str(), "not_started")
		Check(t, v, !v.J.Get("progress").Exists(), "a fresh member has progress on the lesson: %s", v.J.Get("progress"))
		quiz := v.J.Get("quiz").Arr()
		Check(t, v, len(quiz) > 0, "the tipped lesson says has_quiz but shows no quiz")
		for _, q := range quiz {
			Check(t, v, !q.Get("answer").Exists() && !q.Get("explain_en").Exists() && !q.Get("explain_bn").Exists(),
				"ANSWER LEAK: the workspace API shows the quiz's answer key: %s", q)
		}
		Check(t, v, m.Get(t, "/v1/edu/lessons/"+lesson.Get("slug").Str()).Expect(t, 200).J.Get("id").Str() == lid, "the lesson is not readable by slug")

		// the answer key only the Owletly team sees
		key := e.Ops.Get(t, "/ops/v1/edu/lessons/"+lid).Expect(t, 200)
		answerKey = key.J.Get("quiz")
		Eq(t, key, "answer key questions", len(answerKey.Arr()), len(quiz))

		s := m.Post(t, "/v1/edu/lessons/"+lid+"/start", nil).Expect(t, 200)
		Eq(t, s, "started", s.J.Get("status").Str(), "started")

		// not an option of the question: 400, and no attempt is recorded
		bad := map[string]string{}
		for _, q := range quiz {
			bad[q.Get("id").Str()] = "zz-not-an-option"
		}
		m.Post(t, "/v1/edu/lessons/"+lid+"/quiz", map[string]any{"answers": bad}).Problem(t, 400, "validation_failed")
		m.Post(t, "/v1/edu/lessons/"+lid+"/quiz", map[string]any{"answers": map[string]string{}}).Problem(t, 400, "validation_failed")

		// a wrong answer to every question: graded on the server, rejected
		wrong := map[string]string{}
		for _, q := range answerKey.Arr() {
			for _, o := range q.Get("options").Arr() {
				if o.Get("id").Str() != q.Get("answer").Str() {
					wrong[q.Get("id").Str()] = o.Get("id").Str()
					break
				}
			}
		}
		qr := m.Post(t, "/v1/edu/lessons/"+lid+"/quiz", map[string]any{"answers": wrong}).Expect(t, 200)
		Eq(t, qr, "wrong answers pass", qr.J.Get("passed").Bool(), false)
		Eq(t, qr, "wrong answers score", qr.J.Get("score").Int(), 0)
		Eq(t, qr, "wrong answers complete the lesson", qr.J.Get("lesson_completed").Bool(), false)
		Eq(t, qr, "progress after a failed quiz", qr.J.Get("progress.status").Str(), "started")
		Eq(t, qr, "attempts after a failed quiz (the 400s are not attempts)", qr.J.Get("progress.quiz_attempts").Int(), 1)
		Eq(t, qr, "quiz passed after a failed quiz", qr.J.Get("progress.quiz_passed").Bool(), false)
		right := map[string]string{}
		for _, q := range qr.J.Get("questions").Arr() {
			Eq(t, qr, "question "+q.Get("id").Str()+" correct", q.Get("correct").Bool(), false)
			k, _ := answerKey.Find(func(x J) bool { return x.Get("id").Str() == q.Get("id").Str() })
			Eq(t, qr, "revealed option of "+q.Get("id").Str(), q.Get("correct_option").Str(), k.Get("answer").Str())
			right[q.Get("id").Str()] = q.Get("correct_option").Str()
		}
		still := m.Get(t, "/v1/edu/lessons/"+lid).Expect(t, 200)
		Eq(t, still, "the lesson after a failed quiz", still.J.Get("status").Str(), "started")

		// the right answers (as the failed attempt revealed them): accepted, the lesson is completed
		qr = m.Post(t, "/v1/edu/lessons/"+lid+"/quiz", map[string]any{"answers": right}).Expect(t, 200)
		Eq(t, qr, "right answers pass", qr.J.Get("passed").Bool(), true)
		Eq(t, qr, "right answers score", qr.J.Get("score").Int(), 100)
		Eq(t, qr, "a passed quiz completes the lesson", qr.J.Get("lesson_completed").Bool(), true)
		Eq(t, qr, "progress after the pass", qr.J.Get("progress.status").Str(), "completed")
		Eq(t, qr, "attempts after the pass", qr.J.Get("progress.quiz_attempts").Int(), 2)
		Eq(t, qr, "best score", qr.J.Get("progress.quiz_best_score").Int(), 100)
		Check(t, qr, qr.J.Get("progress.completed_at").Exists(), "a completed lesson without completed_at")

		again := m.Post(t, "/v1/edu/lessons/"+lid+"/complete", nil).Expect(t, 200)
		Eq(t, again, "completing twice", again.J.Get("already_completed").Bool(), true)
		Eq(t, again, "completed_at unchanged", again.J.Get("progress.completed_at").Str(), qr.J.Get("progress.completed_at").Str())
		rq := m.Post(t, "/v1/edu/lessons/"+lid+"/quiz", map[string]any{"answers": right}).Expect(t, 200)
		Eq(t, rq, "a retaken quiz completes nothing new", rq.J.Get("lesson_completed").Bool(), false)

		tips := m.Get(t, "/v1/edu/tips?product="+product+"&limit=3").Expect(t, 200)
		_, listed := tips.J.Get("data").Find(func(x J) bool { return x.Get("id").Str() == lid })
		Check(t, tips, !listed, "a completed lesson is still offered as a tip")
		// three completing calls (the pass, complete, a retake), one edu.lesson.completed (outbox, same transaction)
		ev := e.Ops.Get(t, "/ops/v1/modules/edu/events?tenant_id="+w.ID+"&type=edu.lesson.completed&limit=50&reason="+url.QueryEscape("e2e "+e.RunID)).Expect(t, 200)
		var once int
		for _, x := range ev.J.Get("data").Arr() {
			if x.Get("subject").Str() == lid {
				once++
				Eq(t, ev, "event: quiz passed", x.Get("data.quiz_passed").Bool(), true)
				Eq(t, ev, "event: lesson", x.Get("data.lesson_id").Str(), lid)
			}
		}
		Eq(t, ev, "edu.lesson.completed events for the lesson", once, 1)
	})
	if !ok {
		return
	}

	t.Run("progress_per_user", func(t *testing.T) {
		// a new sign-in (a new token) finds the same progress: it is stored, not session state
		again, j, err := e.login("academy-owner", w.Email, pw)
		if err != nil {
			t.Fatal(err)
		}
		Eq(t, nil, "re-login workspace", j.Get("tenant.id").Str(), w.ID)
		sum := again.Get(t, "/v1/edu/progress").Expect(t, 200)
		Eq(t, sum, "lessons completed", sum.J.Get("lessons_completed").Int(), 1)
		Eq(t, sum, "lessons started", sum.J.Get("lessons_started").Int(), 1)
		Eq(t, sum, "quizzes passed", sum.J.Get("quizzes_passed").Int(), 1)
		Eq(t, sum, "most recent lesson", sum.J.Get("recent.0.id").Str(), lid)
		Check(t, sum, sum.J.Get("minutes_learned").Int() >= 1, "no minutes learned after a completed lesson")
		Eq(t, sum, "streak", sum.J.Get("streak.current").Int(), 1)
		Eq(t, sum, "learned today", sum.J.Get("streak.active_today").Bool(), true)
		Eq(t, sum, "lesson status after re-login", again.Get(t, "/v1/edu/lessons/"+lid).Expect(t, 200).J.Get("status").Str(), "completed")

		// a viewer of the same workspace: none of the owner's progress, the lesson is still a tip for them
		vEmail := "viewer-" + w.Slug + "@e2e.owletly.test"
		inv := m.Post(t, "/v1/identity/users", map[string]any{"email": vEmail, "name": "E2E Viewer " + e.RunID, "roles": []string{"viewer"},
			"password": pw}).Expect(t, 201)
		Eq(t, inv, "a new user", inv.J.Get("created").Bool(), true)
		vc, _, err := e.login("academy-viewer", vEmail, pw)
		if err != nil {
			t.Fatal(err)
		}
		viewer = vc
		vl := vc.Get(t, "/v1/edu/lessons/"+lid).Expect(t, 200)
		Eq(t, vl, "the viewer's lesson status", vl.J.Get("status").Str(), "not_started")
		Check(t, vl, !vl.J.Get("progress").Exists(), "PROGRESS LEAK: the viewer sees the owner's progress: %s", vl.J.Get("progress"))
		vs := vc.Get(t, "/v1/edu/progress").Expect(t, 200)
		Eq(t, vs, "the viewer's completed lessons", vs.J.Get("lessons_completed").Int(), 0)
		Eq(t, vs, "the viewer's passed quizzes", vs.J.Get("quizzes_passed").Int(), 0)
		Eq(t, vs, "the viewer's recent lessons", len(vs.J.Get("recent").Arr()), 0)
		vt := vc.Get(t, "/v1/edu/tips?product="+product+"&limit=3").Expect(t, 200)
		_, listed := vt.J.Get("data").Find(func(x J) bool { return x.Get("id").Str() == lid })
		Check(t, vt, listed, "the owner's completion hid the lesson from the viewer's tips")

		// every role learns: the viewer starts it, which changes nothing for the owner
		vst := vc.Post(t, "/v1/edu/lessons/"+lid+"/start", nil).Expect(t, 200)
		Eq(t, vst, "the viewer starts the lesson", vst.J.Get("status").Str(), "started")
		ol := m.Get(t, "/v1/edu/lessons/"+lid).Expect(t, 200)
		Eq(t, ol, "the owner's lesson after the viewer started it", ol.J.Get("progress.status").Str(), "completed")
		Eq(t, ol, "the owner's quiz attempts after the viewer started it", ol.J.Get("progress.quiz_attempts").Int(), 3)
	})

	t.Run("other_tenant_isolated", func(t *testing.T) {
		other = e.NewWorkspace(t, "BD", "Academy Other")
		inv := other.Owner.Post(t, "/v1/identity/users", map[string]any{"email": w.Email, "roles": []string{"viewer"}}).Expect(t, 201)
		Eq(t, inv, "the person already exists", inv.J.Get("created").Bool(), false)
		mo, j, err := e.loginTo("academy-owner@other", w.Email, pw, other.Slug)
		if err != nil {
			t.Fatal(err)
		}
		Eq(t, nil, "signed in to the other workspace", j.Get("tenant.id").Str(), other.ID)
		mOther = mo

		l := mo.Get(t, "/v1/edu/lessons/"+lid).Expect(t, 200)
		Eq(t, l, "the same person's lesson in another workspace", l.J.Get("status").Str(), "not_started")
		Check(t, l, !l.J.Get("progress").Exists(), "TENANT LEAK: the other workspace shows the progress made in the first: %s", l.J.Get("progress"))
		s := mo.Get(t, "/v1/edu/progress").Expect(t, 200)
		Eq(t, s, "completed lessons in the other workspace", s.J.Get("lessons_completed").Int(), 0)
		Eq(t, s, "passed quizzes in the other workspace", s.J.Get("quizzes_passed").Int(), 0)
		Eq(t, s, "recent lessons in the other workspace", len(s.J.Get("recent").Arr()), 0)
		Eq(t, s, "streak in the other workspace", s.J.Get("streak.current").Int(), 0)
		for _, c := range s.J.Get("courses").Arr() {
			Check(t, s, c.Get("completed").Int() == 0 && c.Get("started").Int() == 0, "TENANT LEAK: course %s shows progress: %s", c.Get("slug").Str(), c)
		}
		tips := mo.Get(t, "/v1/edu/tips?product="+product+"&limit=3").Expect(t, 200)
		_, listed := tips.J.Get("data").Find(func(x J) bool { return x.Get("id").Str() == lid })
		Check(t, tips, listed, "TENANT LEAK: the first workspace's completion hides the tip in the other workspace")
		for _, r := range []*Res{l, s, tips} {
			Check(t, r, !strings.Contains(string(r.Body), w.ID), "TENANT LEAK: the other workspace's answer mentions the first workspace")
		}
		os := other.Owner.Get(t, "/v1/edu/progress").Expect(t, 200)
		Eq(t, os, "the other owner's completed lessons", os.J.Get("lessons_completed").Int(), 0)

		// learning there is separate: starting the lesson in the other workspace is a fresh start, and the first
		// workspace's completion is untouched
		ost := mo.Post(t, "/v1/edu/lessons/"+lid+"/start", nil).Expect(t, 200)
		Eq(t, ost, "a fresh start in the other workspace", ost.J.Get("status").Str(), "started")
		first := m.Get(t, "/v1/edu/lessons/"+lid).Expect(t, 200)
		Eq(t, first, "the first workspace's lesson", first.J.Get("progress.status").Str(), "completed")
		Eq(t, first, "the first workspace's quiz attempts", first.J.Get("progress.quiz_attempts").Int(), 3)
	})

	t.Run("workspace_switches", func(t *testing.T) {
		// the operator's per-workspace switches act on that workspace only (the other workspace here; the first keeps
		// its quizzes and tips)
		if other == nil || mOther == nil {
			t.Skip("needs other_tenant_isolated")
		}
		e.OpsTenantFlag(t, "edu.quizzes", other.ID, false)
		e.OpsTenantFlag(t, "edu.tips", other.ID, false)
		l := mOther.Get(t, "/v1/edu/lessons/"+lid).Expect(t, 200)
		Check(t, l, len(l.J.Get("quiz").Arr()) == 0 && !l.J.Get("has_quiz").Bool(), "quizzes off: the lesson still shows its quiz: %s", l.J.Get("quiz"))
		mOther.Post(t, "/v1/edu/lessons/"+lid+"/quiz", map[string]any{"answers": map[string]string{"q": "a"}}).Problem(t, 403, "quizzes_disabled")
		tp := mOther.Get(t, "/v1/edu/tips?product="+product).Expect(t, 200)
		Check(t, tp, !tp.J.Get("enabled").Bool() && len(tp.J.Get("data").Arr()) == 0, "tips off: tips are still served: %s", tp.J)
		cs := mOther.Get(t, "/v1/edu/courses").Expect(t, 200)
		Check(t, cs, !cs.J.Get("settings.tips_enabled").Bool() && !cs.J.Get("settings.quizzes_enabled").Bool(), "the learner settings do not show the switches: %s", cs.J.Get("settings"))
		// the first workspace is untouched
		fl := m.Get(t, "/v1/edu/lessons/"+lid).Expect(t, 200)
		Check(t, fl, len(fl.J.Get("quiz").Arr()) > 0, "another workspace's switch removed this workspace's quiz")
		Eq(t, fl, "this workspace's tips", m.Get(t, "/v1/edu/tips?product="+product).Expect(t, 200).J.Get("enabled").Bool(), true)
	})

	t.Run("non_admin_cannot_author", func(t *testing.T) {
		course := map[string]any{"slug": "e2e-hijack-" + e.RunID, "product": "edu", "title_en": "Hijack", "title_bn": "Hijack", "status": "published"}
		vEmail := "viewer-" + w.Slug + "@e2e.owletly.test"
		vc, _, err := e.login("academy-viewer", vEmail, pw)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []*Client{m, vc, e.Accountant, e.Owner} {
			c.Post(t, "/ops/v1/edu/courses", course).Problem(t, 403, "platform_admin_required")
			c.Get(t, "/ops/v1/edu/courses").Problem(t, 403, "platform_admin_required")
			c.Patch(t, "/ops/v1/edu/lessons/"+lid, map[string]any{"title_en": "Hijacked"}).Problem(t, 403, "platform_admin_required")
			c.Post(t, "/ops/v1/edu/starter", map[string]any{"overwrite": true}).Problem(t, 403, "platform_admin_required")
		}
		// the workspace API has no authoring route at all (the owner's edu.manage grants nothing there)
		for _, r := range []*Res{
			m.Post(t, "/v1/edu/courses", course),
			m.Patch(t, "/v1/edu/lessons/"+lid, map[string]any{"title_en": "Hijacked"}),
			m.Delete(t, "/v1/edu/lessons/"+lid),
		} {
			Check(t, r, r.Status == 404 || r.Status == 405, "the workspace API accepted an authoring call (%d)", r.Status)
		}
		// an API key reads the academy but cannot reach ops, and cannot keep progress (progress belongs to a person)
		k := m.Post(t, "/v1/identity/api-keys", map[string]any{"name": "e2e academy " + e.RunID, "roles": []string{"admin"}}).Expect(t, 201)
		keyID := k.J.Get("api_key.id").Str()
		t.Cleanup(func() { m.call(http.MethodDelete, "/v1/identity/api-keys/"+keyID, nil, nil) })
		kc := e.As("academy-api-key", k.J.Get("secret").Str())
		Check(t, k, kc.Token != "", "the API key was not returned: %s", k.J)
		kc.Get(t, "/v1/edu/courses").Expect(t, 200)
		kc.Post(t, "/ops/v1/edu/courses", course).Problem(t, 403, "platform_admin_required")
		kc.Post(t, "/v1/edu/lessons/"+lid+"/start", nil).Problem(t, 403, "user_required")
		kc.Post(t, "/v1/edu/lessons/"+lid+"/quiz", map[string]any{"answers": map[string]string{"q": "a"}}).Problem(t, 403, "user_required")

		// nothing was written
		list := e.Ops.Get(t, "/ops/v1/edu/courses").Expect(t, 200)
		_, made := list.J.Get("data").Find(func(x J) bool { return x.Get("slug").Str() == course["slug"] })
		Check(t, list, !made, "a non-admin created a course")
		after := e.Ops.Get(t, "/ops/v1/edu/lessons/"+lid).Expect(t, 200)
		Check(t, after, after.J.Get("title_en").Str() != "Hijacked", "a non-admin renamed a lesson")
	})

	t.Run("admin_publishes_lesson", func(t *testing.T) {
		slug := "e2e-academy-" + e.RunID
		ctx := "e2e_" + e.RunID
		c := e.Ops.Post(t, "/ops/v1/edu/courses", map[string]any{"slug": slug, "product": "edu", "difficulty": "beginner",
			"title_en": "E2E course " + e.RunID, "title_bn": "ই২ই কোর্স " + e.RunID, "summary_en": "Written by the E2E suite.",
			"summary_bn": "ই২ই স্যুট লিখেছে।"}).Expect(t, 201)
		cid := c.J.Get("id").Str()
		Eq(t, c, "a new course is a draft", c.J.Get("status").Str(), "draft")
		Eq(t, c, "an authored course", c.J.Get("source").Str(), "authored")
		Check(t, c, !c.J.Get("published_at").Exists(), "a draft course with published_at")
		t.Cleanup(func() { e.cleanupAcademyCourse(t, cid, w) })
		e.Ops.Post(t, "/ops/v1/edu/courses", map[string]any{"slug": slug, "product": "edu", "title_en": "dup", "title_bn": "dup"}).Problem(t, 409, "slug_taken")
		e.Ops.Post(t, "/ops/v1/edu/courses", map[string]any{"slug": "e2e-bad-" + e.RunID, "product": "nope", "title_en": "x", "title_bn": "x"}).
			Problem(t, 400, "validation_failed")

		quiz := []map[string]any{{"id": "q1", "prompt_en": "Who owns the money a shopper pays?", "prompt_bn": "ক্রেতার টাকা কার?",
			"options": []map[string]any{{"id": "a", "text_en": "Owletly", "text_bn": "Owletly"}, {"id": "b", "text_en": "Your shop", "text_bn": "আপনার দোকান"}},
			"answer":  "b", "explain_en": "Shoppers pay your shop directly.", "explain_bn": "ক্রেতারা সরাসরি আপনার দোকানকে টাকা দেন।"}}
		lessonBody := map[string]any{"slug": slug + "-l1", "contexts": []string{ctx}, "title_en": "E2E lesson " + e.RunID,
			"title_bn": "ই২ই পাঠ " + e.RunID, "summary_en": "A lesson the E2E suite wrote.", "summary_bn": "ই২ই পাঠ।",
			"body_en": "# Hello\nThe shop gets paid.", "body_bn": "# হ্যালো\nদোকান টাকা পায়।", "minutes": 2, "quiz": quiz, "status": "published"}
		badQuiz := []map[string]any{{"id": "q1", "prompt_en": "?", "prompt_bn": "?", "answer": "z",
			"options": []map[string]any{{"id": "a", "text_en": "A", "text_bn": "A"}, {"id": "b", "text_en": "B", "text_bn": "B"}}}}
		bad := map[string]any{}
		for k, v := range lessonBody {
			bad[k] = v
		}
		bad["slug"], bad["quiz"] = slug+"-bad", badQuiz
		inv := e.Ops.Post(t, "/ops/v1/edu/courses/"+cid+"/lessons", bad).Problem(t, 400, "validation_failed")
		Check(t, inv, strings.Contains(string(inv.Body), "quiz[0].answer"), "the 400 does not name the bad answer key")

		l := e.Ops.Post(t, "/ops/v1/edu/courses/"+cid+"/lessons", lessonBody).Expect(t, 201)
		nid := l.J.Get("id").Str()
		Eq(t, l, "the lesson's product (the course's)", l.J.Get("product").Str(), "edu")
		Eq(t, l, "the lesson's status", l.J.Get("status").Str(), "published")
		Eq(t, l, "the lesson's answer key (author view)", l.J.Get("quiz.0.answer").Str(), "b")

		// the course is still a draft: no merchant sees the lesson, although the lesson itself is published
		m.Get(t, "/v1/edu/lessons/"+nid).Problem(t, 404, "not_found")
		m.Get(t, "/v1/edu/courses/"+slug).Problem(t, 404, "not_found")
		m.Post(t, "/v1/edu/lessons/"+nid+"/start", nil).Problem(t, 404, "not_found")
		cs := m.Get(t, "/v1/edu/courses").Expect(t, 200)
		_, seen := cs.J.Get("data").Find(func(x J) bool { return x.Get("id").Str() == cid })
		Check(t, cs, !seen, "DRAFT LEAK: a draft course is listed to a workspace")
		tp := m.Get(t, "/v1/edu/tips?product=edu&context="+ctx).Expect(t, 200)
		_, seen = tp.J.Get("data").Find(func(x J) bool { return x.Get("id").Str() == nid })
		Check(t, tp, !seen, "DRAFT LEAK: a lesson of a draft course is offered as a tip")

		pub := e.Ops.Patch(t, "/ops/v1/edu/courses/"+cid, map[string]any{"status": "published"}).Expect(t, 200)
		Eq(t, pub, "published", pub.J.Get("status").Str(), "published")
		Check(t, pub, pub.J.Get("published_at").Exists(), "a published course without published_at")

		// the merchant sees it at once: in the academy, as a course with one lesson, and as the top tip of its screen
		cs = m.Get(t, "/v1/edu/courses").Expect(t, 200)
		mc, seen := cs.J.Get("data").Find(func(x J) bool { return x.Get("id").Str() == cid })
		Check(t, cs, seen, "the published course is not in the merchant's academy")
		Eq(t, cs, "lessons in the new course", mc.Get("lessons").Int(), 1)
		Eq(t, cs, "the new course's status for the merchant", mc.Get("status").Str(), "not_started")
		cd := m.Get(t, "/v1/edu/courses/"+slug).Expect(t, 200)
		Eq(t, cd, "the course's lesson", cd.J.Get("lesson_list.0.id").Str(), nid)
		nl := m.Get(t, "/v1/edu/lessons/"+nid).Expect(t, 200)
		Eq(t, nl, "the new lesson's body", nl.J.Get("body_en").Str(), "# Hello\nThe shop gets paid.")
		Check(t, nl, !nl.J.Get("quiz.0.answer").Exists(), "ANSWER LEAK: the new lesson's answer key reaches the workspace")
		tp = m.Get(t, "/v1/edu/tips?product=edu&context="+ctx).Expect(t, 200)
		Eq(t, tp, "the new lesson is the top tip of its screen", tp.J.Get("data.0.id").Str(), nid)
		// global content: every workspace gets it, the demo tenant included
		dl := e.Owner.Get(t, "/v1/edu/lessons/"+nid).Expect(t, 200)
		Eq(t, dl, "the demo tenant sees the new lesson", dl.J.Get("id").Str(), nid)

		// the merchant passes it; a one-lesson course is completed with it
		qr := m.Post(t, "/v1/edu/lessons/"+nid+"/quiz", map[string]any{"answers": map[string]string{"q1": "b"}}).Expect(t, 200)
		Eq(t, qr, "the new lesson's quiz", qr.J.Get("passed").Bool(), true)
		Eq(t, qr, "the one-lesson course is completed", qr.J.Get("course_completed").Bool(), true)
		sum := m.Get(t, "/v1/edu/progress").Expect(t, 200)
		Eq(t, sum, "lessons completed with the new one", sum.J.Get("lessons_completed").Int(), 2)
		pc, _ := sum.J.Get("courses").Find(func(x J) bool { return x.Get("id").Str() == cid })
		Eq(t, sum, "the new course for the merchant", pc.Get("status").Str(), "completed")
		Check(t, sum, pc.Get("completed_at").Exists(), "a completed course without completed_at")

		// the platform sees the learner in counts only, and every change is audited
		stats := e.Ops.Get(t, "/ops/v1/edu/stats").Expect(t, 200)
		ls, found := stats.J.Get("per_lesson").Find(func(x J) bool { return x.Get("lesson_id").Str() == nid })
		Soft(t, stats, found && ls.Get("completed").Int() == 1 && ls.Get("quiz_passed").Int() == 1, "stats of the new lesson: %s", ls)
		Soft(t, stats, !strings.Contains(string(stats.Body), w.ID), "the platform stats name a workspace")
		for _, a := range []struct{ resource, id, action string }{{"edu.course", cid, "edu.course.created"}, {"edu.course", cid, "edu.course.updated"},
			{"edu.lesson", nid, "edu.lesson.created"}} {
			au := e.Ops.Get(t, "/ops/v1/audit?resource="+a.resource+"&resource_id="+a.id+"&action="+url.QueryEscape(a.action)).Expect(t, 200)
			Soft(t, au, len(au.J.Get("data").Arr()) >= 1, "%s of %s is not in the audit log", a.action, a.id)
		}

		// unpublished again, it disappears for merchants (the progress stays, unseen)
		e.Ops.Patch(t, "/ops/v1/edu/lessons/"+nid, map[string]any{"status": "draft"}).Expect(t, 200)
		m.Get(t, "/v1/edu/lessons/"+nid).Problem(t, 404, "not_found")
		cs = m.Get(t, "/v1/edu/courses").Expect(t, 200)
		_, seen = cs.J.Get("data").Find(func(x J) bool { return x.Get("id").Str() == cid })
		Check(t, cs, !seen, "a course without published lessons is still listed")
		e.Ops.Delete(t, "/ops/v1/edu/courses/"+cid).Problem(t, 409, "has_progress")

		// the operator resets the merchant's learning in THIS workspace (dangerous action): the course can then be
		// deleted; the viewer's progress and the same person's progress in the other workspace stay
		uid := m.Get(t, "/v1/identity/me").Expect(t, 200).J.Get("user.id").Str()
		e.Ops.Post(t, "/ops/v1/modules/edu/actions/edu.reset_user_progress", map[string]any{"reason": "e2e " + e.RunID, "tenant_id": w.ID,
			"input": map[string]any{"user_id": uid}}).Problem(t, 422, "confirmation_required")
		rs := e.OpsAction(t, "edu", "edu.reset_user_progress", w.ID, map[string]any{"user_id": uid})
		Eq(t, rs, "progress rows reset", rs.J.Get("result.progress").Int(), 2)
		Eq(t, rs, "quiz attempts reset", rs.J.Get("result.quiz_attempts").Int(), 4)
		Eq(t, rs, "course completions reset", rs.J.Get("result.course_completions").Int(), 1)
		after := m.Get(t, "/v1/edu/progress").Expect(t, 200)
		Eq(t, after, "the merchant's completed lessons after the reset", after.J.Get("lessons_completed").Int(), 0)
		Eq(t, after, "the merchant's streak after the reset", after.J.Get("streak.current").Int(), 0)
		if viewer != nil {
			vl := viewer.Get(t, "/v1/edu/lessons/"+lid).Expect(t, 200)
			Eq(t, vl, "the viewer's lesson after the owner's reset", vl.J.Get("status").Str(), "started")
		}
		if mOther != nil {
			ol := mOther.Get(t, "/v1/edu/lessons/"+lid).Expect(t, 200)
			Eq(t, ol, "the same person's lesson in the other workspace after the reset", ol.J.Get("status").Str(), "started")
		}
		e.Ops.Delete(t, "/ops/v1/edu/courses/"+cid).Expect(t, 204)
		e.Ops.Get(t, "/ops/v1/edu/courses/"+cid).Problem(t, 404, "not_found")
		m.Get(t, "/v1/edu/lessons/"+nid).Problem(t, 404, "not_found")
	})
}

// loginTo signs in to one workspace (tenant_slug) of a person who belongs to several.
func (e *Env) loginTo(name, email, password, slug string) (*Client, J, error) {
	r := e.Public.call(http.MethodPost, "/public/v1/identity/auth/login", map[string]any{"email": email, "password": password, "tenant_slug": slug}, nil)
	if r.Status != 200 {
		return nil, J{}, &loginError{r}
	}
	return &Client{env: e, Name: name, Token: r.J.Get("access_token").Str()}, r.J, nil
}

type loginError struct{ r *Res }

func (l *loginError) Error() string { return "login failed:\n" + l.r.Dump() }

// cleanupAcademyCourse removes an E2E course from the global academy: the learner's progress in the scenario's
// workspace is reset through the ops action (edu.reset_user_progress) so the course can be deleted; when deleting
// is still refused (has_progress), the course is left unpublished so no workspace ever sees it.
func (e *Env) cleanupAcademyCourse(t *testing.T, courseID string, w *Workspace) {
	me := w.Owner.call(http.MethodGet, "/v1/identity/me", nil, nil)
	if uid := me.J.Get("user.id").Str(); uid != "" {
		r := e.Ops.call(http.MethodPost, "/ops/v1/modules/edu/actions/edu.reset_user_progress", map[string]any{"reason": "e2e cleanup " + e.RunID,
			"confirm": true, "tenant_id": w.ID, "input": map[string]any{"user_id": uid}}, nil)
		if r.Status != 200 {
			t.Logf("reset the learner's progress: %s", r.Short())
		}
	} else {
		t.Logf("the learner's user id is unknown: %s", me.Short())
	}
	r := e.Ops.call(http.MethodDelete, "/ops/v1/edu/courses/"+courseID, nil, nil)
	if r.Status == 204 || r.Status == 404 {
		return
	}
	t.Logf("delete the E2E course: %s (leaving it unpublished)", r.Short())
	if r := e.Ops.call(http.MethodPatch, "/ops/v1/edu/courses/"+courseID, map[string]any{"status": "draft"}, nil); r.Status != 200 {
		t.Errorf("could not delete or unpublish the E2E course %s: %s", courseID, r.Dump())
	}
}
