package edu

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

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

// learnerRef answers 200 with fn(ctx, tenant, user, {ref}): the caller's own view of one course or lesson.
func learnerRef[T any](w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, tid, uid uuid.UUID, ref string) (T, error)) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	out, err := fn(r.Context(), p.TenantID, p.UserID, chi.URLParam(r, "ref"))
	return httpx.Reply(w, out, err)
}

func (m *Module) getCourse(w http.ResponseWriter, r *http.Request) error {
	return learnerRef(w, r, m.svc.Course)
}

func (m *Module) getLesson(w http.ResponseWriter, r *http.Request) error {
	return learnerRef(w, r, m.svc.Lesson)
}

func (m *Module) startLesson(w http.ResponseWriter, r *http.Request) error {
	return learnerRef(w, r, m.svc.Start)
}

func (m *Module) completeLesson(w http.ResponseWriter, r *http.Request) error {
	return learnerRef(w, r, m.svc.Complete)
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
	return httpx.Reply(w, out, err)
}

func (m *Module) dismissTip(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	return httpx.Done(w, m.svc.DismissTip(r.Context(), p.TenantID, p.UserID, chi.URLParam(r, "ref")))
}

func (m *Module) progress(w http.ResponseWriter, r *http.Request) error {
	p, err := principal(r)
	if err != nil {
		return err
	}
	out, err := m.svc.Summary(r.Context(), p.TenantID, p.UserID)
	return httpx.Reply(w, out, err)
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
	return httpx.Reply(w, out, err)
}
