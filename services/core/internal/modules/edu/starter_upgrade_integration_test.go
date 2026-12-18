package edu_test

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/edu"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// lessonBySlug finds an installed lesson through the authoring port.
func (h *harness) lessonBySlug(t *testing.T, slug string) contracts.AcademyLesson {
	t.Helper()
	cs, err := h.academy.ListCourses(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cs {
		_, ls, err := h.academy.GetCourse(h.ctx, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range ls {
			if l.Slug == slug {
				return l
			}
		}
	}
	t.Fatalf("no lesson %s", slug)
	return contracts.AcademyLesson{}
}

// asVersion1 turns the installed academy back into what version 1 left: the tour's Bangla numbered list written with
// Bengali-digit markers (one run-on paragraph in markdown), and the content state at version 1.
func (h *harness) asVersion1(t *testing.T, tour contracts.AcademyLesson) {
	t.Helper()
	bn := []rune("০১২৩৪৫৬৭৮৯")
	old := regexp.MustCompile(`(?m)^([0-9])\. `).ReplaceAllStringFunc(tour.BodyBN, func(m string) string {
		return string(bn[m[0]-'0']) + ". "
	})
	if old == tour.BodyBN {
		t.Fatal("the tour has no numbered list to turn back")
	}
	if err := h.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(h.ctx, `UPDATE edu.lessons SET body_bn = $2 WHERE id = $1`, tour.ID, old); err != nil {
			return err
		}
		_, err := tx.Exec(h.ctx, `UPDATE edu.content_state SET starter_version = 1 WHERE id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// BUG-0626: the Bangla numbered lists were fixed in starter_content.go, but StarterVersion stayed 1 and the installer
// only added missing rows, so no installed academy ever got the fix. On an upgrade (installed version older), the
// starter rows nobody edited take the new text; an operator's edits are kept; nothing changes once current.
func TestStarterUpgradeRefreshesUntouchedLessons(t *testing.T) {
	h := newHarness(t)
	first := h.install(t)
	tour := h.lessonBySlug(t, "owletly-tour")
	if strings.Contains(tour.BodyBN, "\n১. ") || !strings.Contains(tour.BodyBN, "\n1. ") {
		t.Fatalf("the tour's Bangla list is not a markdown list: %q", tour.BodyBN)
	}
	if tour.UpdatedBy != "system:edu" {
		t.Fatalf("installed starter row updated_by %q", tour.UpdatedBy)
	}
	h.asVersion1(t, tour)

	// an operator rewrote one lesson and unpublished another (both are theirs now)
	op := audit.WithActor(h.ctx, audit.Actor{Type: audit.ActorPlatformAdmin, ID: ids.New().String(), Name: "Ops"})
	profile, hidden := h.lessonBySlug(t, "shop-profile"), h.lessonBySlug(t, "first-order")
	mine, draft := "## My own words\n\nOperator text.", contracts.AcademyDraft
	if _, err := h.academy.UpdateLesson(op, profile.ID, contracts.AcademyLessonInput{BodyEN: &mine}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.academy.UpdateLesson(op, hidden.ID, contracts.AcademyLessonInput{Status: &draft}); err != nil {
		t.Fatal(err)
	}

	// the next install (the seed, the reseed action without overwrite, a worker start) upgrades
	up := h.install(t)
	if up.LessonsCreated != 0 || up.LessonsUpdated != first.LessonsCreated-2 || up.LessonsKept != 2 || up.CoursesUpdated != first.CoursesCreated {
		t.Fatalf("upgrade %+v (first install %+v)", up, first)
	}
	if got := h.lessonBySlug(t, "owletly-tour"); got.BodyBN != tour.BodyBN || got.Status != contracts.AcademyPublished || got.UpdatedBy != "system:edu" {
		t.Fatalf("untouched lesson not refreshed: %q by %s", got.BodyBN, got.UpdatedBy)
	}
	if got := h.lessonBySlug(t, "shop-profile"); got.BodyEN != mine || !strings.HasPrefix(got.UpdatedBy, "platform_admin:") {
		t.Fatalf("operator's lesson overwritten: %q by %s", got.BodyEN, got.UpdatedBy)
	}
	if got := h.lessonBySlug(t, "first-order"); got.Status != contracts.AcademyDraft {
		t.Fatalf("operator's unpublish lost: %s", got.Status)
	}
	if st, err := h.academy.Stats(h.ctx); err != nil || st.InstalledStarter != edu.StarterVersion {
		t.Fatalf("stats %+v %v", st, err)
	}
	// current: nothing more to refresh
	if again := h.install(t); again.LessonsUpdated != 0 || again.CoursesUpdated != 0 {
		t.Fatalf("second install %+v", again)
	}

	// an operator's reseed with overwrite writes the starter's text as the starter's: a later upgrade may refresh it
	if _, err := h.academy.InstallStarter(op, true); err != nil {
		t.Fatal(err)
	}
	if got := h.lessonBySlug(t, "shop-profile"); got.BodyEN == mine || got.UpdatedBy != "system:edu" {
		t.Fatalf("after overwrite: %q by %s", got.BodyEN, got.UpdatedBy)
	}
	var byOperator int
	if err := h.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.audit_log WHERE action = 'edu.starter.installed'
			AND actor_type = 'platform_admin'`).Scan(&byOperator)
	}); err != nil || byOperator != 1 {
		t.Fatalf("audit entries naming the operator: %d (%v), want the reseed's 1", byOperator, err)
	}
}

// BUG-0626: a worker with auto_install_starter on upgrades an older academy at start.
func TestStarterUpgradeAtWorkerStart(t *testing.T) {
	h := newHarness(t)
	h.install(t)
	tour := h.lessonBySlug(t, "owletly-tour")
	h.asVersion1(t, tour)

	ctx, cancel := context.WithCancel(h.ctx)
	done := make(chan error, 1)
	go func() { done <- h.mod.Start(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if h.lessonBySlug(t, "owletly-tour").BodyBN == tour.BodyBN {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the worker did not refresh the untouched lesson")
		}
	}
	if st, err := h.academy.Stats(h.ctx); err != nil || st.InstalledStarter != edu.StarterVersion {
		t.Fatalf("stats %+v %v", st, err)
	}
}
