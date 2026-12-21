package ops

// owlEDU authoring (ADR-0023, D-663): the Owletly team writes the GLOBAL academy content from the ops console.
// /ops/v1/edu/* is platform-admin only (router) and needs ops.edu.read / ops.edu.manage (read-only operators get
// the read key). ops computes nothing itself: every call goes through contracts.Academy (provider: edu), which
// writes inside InPlatformTx and audits each change. 503 edu_unavailable without the edu module.
//
//	GET    /edu/courses                       every course, drafts included
//	POST   /edu/courses                       create a course (draft unless status=published)
//	PUT    /edu/courses/order                 {course_ids: [...]} display order
//	GET    /edu/courses/{cid}                 course + lessons (bodies and quiz answer keys)
//	PATCH  /edu/courses/{cid}                 change fields (status publishes / unpublishes)
//	DELETE /edu/courses/{cid}                 409 has_progress once learners started it
//	POST   /edu/courses/{cid}/lessons         add a lesson
//	PUT    /edu/courses/{cid}/lessons/order   {lesson_ids: [...]}
//	GET    /edu/lessons/{lid}                 one lesson
//	PATCH  /edu/lessons/{lid}                 change fields
//	DELETE /edu/lessons/{lid}                 409 has_progress once learners started it
//	GET    /edu/stats                         platform-wide learning aggregates (counts only)
//	POST   /edu/starter                       {overwrite} install / refresh the built-in starter academy

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Academy permissions (read-only operators hold the read key).
const (
	PermEduRead   = "ops.edu.read"
	PermEduManage = "ops.edu.manage"
)

func (m *Module) eduRoutes(r chi.Router) {
	h, req := httpx.H, httpx.Require
	r.With(req(PermEduRead)).Get("/edu/courses", h(m.eduListCourses))
	r.With(req(PermEduManage)).Post("/edu/courses", h(m.eduCreateCourse))
	r.With(req(PermEduManage)).Put("/edu/courses/order", h(m.eduReorderCourses))
	r.With(req(PermEduRead)).Get("/edu/courses/{cid}", h(m.eduGetCourse))
	r.With(req(PermEduManage)).Patch("/edu/courses/{cid}", h(m.eduUpdateCourse))
	r.With(req(PermEduManage)).Delete("/edu/courses/{cid}", h(m.eduDeleteCourse))
	r.With(req(PermEduManage)).Post("/edu/courses/{cid}/lessons", h(m.eduCreateLesson))
	r.With(req(PermEduManage)).Put("/edu/courses/{cid}/lessons/order", h(m.eduReorderLessons))
	r.With(req(PermEduRead)).Get("/edu/lessons/{lid}", h(m.eduGetLesson))
	r.With(req(PermEduManage)).Patch("/edu/lessons/{lid}", h(m.eduUpdateLesson))
	r.With(req(PermEduManage)).Delete("/edu/lessons/{lid}", h(m.eduDeleteLesson))
	r.With(req(PermEduRead)).Get("/edu/stats", h(m.eduStats))
	r.With(req(PermEduManage)).Post("/edu/starter", h(m.eduStarter))
}

func (m *Module) academy() (contracts.Academy, error) {
	a, err := ports.Get[contracts.Academy](m.svc.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("edu_unavailable", "the owlEDU academy module is not available")
	}
	return a, nil
}

func uuidParam(r *http.Request, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(chi.URLParam(r, name))
	if err != nil {
		return uuid.Nil, apperr.Invalid("invalid id", apperr.Field(name, "invalid", "must be a uuid"))
	}
	return id, nil
}

func (m *Module) eduListCourses(w http.ResponseWriter, r *http.Request) error {
	a, err := m.academy()
	if err != nil {
		return err
	}
	cs, err := a.ListCourses(r.Context())
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": cs})
}

func (m *Module) eduCreateCourse(w http.ResponseWriter, r *http.Request) error {
	a, err := m.academy()
	if err != nil {
		return err
	}
	var in contracts.AcademyCourseInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	c, err := a.CreateCourse(r.Context(), in)
	if err != nil {
		return err
	}
	return httpx.Created(w, c)
}

func (m *Module) eduGetCourse(w http.ResponseWriter, r *http.Request) error {
	a, err := m.academy()
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "cid")
	if err != nil {
		return err
	}
	c, ls, err := a.GetCourse(r.Context(), id)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"course": c, "lessons": ls})
}

func (m *Module) eduUpdateCourse(w http.ResponseWriter, r *http.Request) error {
	a, err := m.academy()
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "cid")
	if err != nil {
		return err
	}
	var in contracts.AcademyCourseInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	c, err := a.UpdateCourse(r.Context(), id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) eduDeleteCourse(w http.ResponseWriter, r *http.Request) error {
	a, err := m.academy()
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "cid")
	if err != nil {
		return err
	}
	if err := a.DeleteCourse(r.Context(), id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) eduReorderCourses(w http.ResponseWriter, r *http.Request) error {
	a, err := m.academy()
	if err != nil {
		return err
	}
	var in struct {
		CourseIDs []uuid.UUID `json:"course_ids"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if err := a.ReorderCourses(r.Context(), in.CourseIDs); err != nil {
		return err
	}
	cs, err := a.ListCourses(r.Context())
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": cs})
}

func (m *Module) eduCreateLesson(w http.ResponseWriter, r *http.Request) error {
	a, err := m.academy()
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "cid")
	if err != nil {
		return err
	}
	var in contracts.AcademyLessonInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	l, err := a.CreateLesson(r.Context(), id, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, l)
}

func (m *Module) eduReorderLessons(w http.ResponseWriter, r *http.Request) error {
	a, err := m.academy()
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "cid")
	if err != nil {
		return err
	}
	var in struct {
		LessonIDs []uuid.UUID `json:"lesson_ids"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if err := a.ReorderLessons(r.Context(), id, in.LessonIDs); err != nil {
		return err
	}
	c, ls, err := a.GetCourse(r.Context(), id)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"course": c, "lessons": ls})
}

func (m *Module) eduGetLesson(w http.ResponseWriter, r *http.Request) error {
	a, err := m.academy()
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "lid")
	if err != nil {
		return err
	}
	l, err := a.GetLesson(r.Context(), id)
	if err != nil {
		return err
	}
	return httpx.OK(w, l)
}

func (m *Module) eduUpdateLesson(w http.ResponseWriter, r *http.Request) error {
	a, err := m.academy()
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "lid")
	if err != nil {
		return err
	}
	var in contracts.AcademyLessonInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	l, err := a.UpdateLesson(r.Context(), id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, l)
}

func (m *Module) eduDeleteLesson(w http.ResponseWriter, r *http.Request) error {
	a, err := m.academy()
	if err != nil {
		return err
	}
	id, err := uuidParam(r, "lid")
	if err != nil {
		return err
	}
	if err := a.DeleteLesson(r.Context(), id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) eduStats(w http.ResponseWriter, r *http.Request) error {
	a, err := m.academy()
	if err != nil {
		return err
	}
	st, err := a.Stats(r.Context())
	if err != nil {
		return err
	}
	return httpx.OK(w, st)
}

func (m *Module) eduStarter(w http.ResponseWriter, r *http.Request) error {
	a, err := m.academy()
	if err != nil {
		return err
	}
	var in struct {
		Overwrite bool `json:"overwrite"`
	}
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	res, err := a.InstallStarter(r.Context(), in.Overwrite)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}
