package edu

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// routes is the workspace API (/v1/edu). Every member reads the published academy and keeps their own progress
// (edu.read: every role). There is no authoring here: content is written only through contracts.Academy on
// /ops/v1/edu (platform administrators).
func (m *Module) routes(r chi.Router) {
	h, read := httpx.H, httpx.Require(PermRead)
	r.With(read).Get("/courses", h(m.listCourses))
	r.With(read).Get("/courses/{ref}", h(m.getCourse))
	r.With(read).Get("/lessons/{ref}", h(m.getLesson))
	r.With(read).Post("/lessons/{ref}/start", h(m.startLesson))
	r.With(read).Post("/lessons/{ref}/complete", h(m.completeLesson))
	r.With(read).Post("/lessons/{ref}/quiz", h(m.submitQuiz))
	r.With(read).Post("/lessons/{ref}/dismiss", h(m.dismissTip))
	r.With(read).Get("/progress", h(m.progress))
	r.With(read).Get("/tips", h(m.tips))
	r.With(read, requireTeamRole).Get("/team", h(m.team)) // owners see their staff's progress (B-10)
}

func principal(r *http.Request) (httpx.Principal, error) {
	p := httpx.MustPrincipal(r.Context())
	if _, err := httpx.TenantID(r.Context()); err != nil {
		return p, err
	}
	return p, nil
}

func (m *Module) listCourses(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	out, err := m.svc.Courses(r.Context(), p.TenantID, p.UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": out, "settings": m.svc.learnerSettings(r.Context(), p.TenantID)})
}

func (m *Module) getCourse(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	out, err := m.svc.Course(r.Context(), p.TenantID, p.UserID, chi.URLParam(r, "ref"))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) getLesson(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	out, err := m.svc.Lesson(r.Context(), p.TenantID, p.UserID, chi.URLParam(r, "ref"))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) startLesson(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	out, err := m.svc.Start(r.Context(), p.TenantID, p.UserID, chi.URLParam(r, "ref"))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) completeLesson(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	out, err := m.svc.Complete(r.Context(), p.TenantID, p.UserID, chi.URLParam(r, "ref"))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) submitQuiz(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	var in struct {
		Answers map[string]string `json:"answers"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if len(in.Answers) == 0 {
		return apperr.Invalid("invalid answers", apperr.Field("answers", "required", "answer every question: {question_id: option_id}"))
	}
	out, err := m.svc.Quiz(r.Context(), p.TenantID, p.UserID, chi.URLParam(r, "ref"), in.Answers)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) dismissTip(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	if err := m.svc.DismissTip(r.Context(), p.TenantID, p.UserID, chi.URLParam(r, "ref")); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) progress(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	out, err := m.svc.Summary(r.Context(), p.TenantID, p.UserID)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) tips(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	limit := 0
	if v := strings.TrimSpace(q.Get("limit")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return apperr.Invalid("invalid tips query", apperr.Field("limit", "invalid", "a number from 1 to 3"))
		}
		limit = n
	}
	out, err := m.svc.Tips(r.Context(), p.TenantID, p.UserID, q.Get("product"), q.Get("context"), limit)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}
