package edu

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// StarterVersion is the version of the built-in starter academy (starter_content.go). Bump it when courses or
// lessons are added or rewritten: the next install (a worker with auto_install_starter on at start, the seed, or the
// reseed action) adds the new ones and gives the starter rows nobody edited the new text (BUG-0626); rows an operator
// changed are kept until a reseed with overwrite.
//
//	1  the first academy (2026-11)
//	2  Bangla numbered lists use "1." markers, which markdown renders as lists (BUG-0626)
const StarterVersion = 2

// starterActor is updated_by of every row the installer writes: the text is the starter's, whoever ran the install
// (the audit entry names them). A starter row still carrying it is untouched, so an upgrade may refresh it.
var starterActor = audit.System(ModuleID).String()

// starterCourse is one built-in course.
type starterCourse struct {
	Slug, Product, Difficulty string
	TitleEN, TitleBN          string
	SummaryEN, SummaryBN      string
	Lessons                   []starterLesson
}

// starterLesson is one built-in lesson.
type starterLesson struct {
	Slug, Product, Difficulty string // Product / Difficulty empty: the course's
	Contexts                  []string
	TitleEN, TitleBN          string
	SummaryEN, SummaryBN      string
	BodyEN, BodyBN            string
	Minutes                   int
	Quiz                      []contracts.AcademyQuizQuestion
}

func (sc starterCourse) input() contracts.AcademyCourseInput {
	pub := contracts.AcademyPublished
	return contracts.AcademyCourseInput{Slug: &sc.Slug, Product: &sc.Product, Difficulty: &sc.Difficulty, TitleEN: &sc.TitleEN,
		TitleBN: &sc.TitleBN, SummaryEN: &sc.SummaryEN, SummaryBN: &sc.SummaryBN, Status: &pub}
}

func (sl starterLesson) input(c starterCourse) contracts.AcademyLessonInput {
	pub := contracts.AcademyPublished
	product, diff := sl.Product, sl.Difficulty
	if product == "" {
		product = c.Product
	}
	if diff == "" {
		diff = c.Difficulty
	}
	ctx := slices.Clone(sl.Contexts)
	quiz := slices.Clone(sl.Quiz)
	if quiz == nil {
		quiz = []contracts.AcademyQuizQuestion{}
	}
	if ctx == nil {
		ctx = []string{}
	}
	return contracts.AcademyLessonInput{Slug: &sl.Slug, Product: &product, Difficulty: &diff, Contexts: &ctx, TitleEN: &sl.TitleEN,
		TitleBN: &sl.TitleBN, SummaryEN: &sl.SummaryEN, SummaryBN: &sl.SummaryBN, BodyEN: &sl.BodyEN, BodyBN: &sl.BodyBN,
		Minutes: &sl.Minutes, Quiz: &quiz, Status: &pub}
}

// installStarter installs the starter academy (see contracts.Academy.InstallStarter). New courses and lessons are
// published; existing starter rows are refreshed with overwrite, and on an upgrade (the installed version is older)
// when nobody edited them since the starter wrote them (BUG-0626). A refresh keeps the operator's status and order;
// authored rows sharing a slug are never touched.
func (s *service) installStarter(ctx context.Context, overwrite bool) (contracts.AcademyStarterResult, error) {
	res := contracts.AcademyStarterResult{Version: StarterVersion}
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		res = contracts.AcademyStarterResult{Version: StarterVersion}
		now, who := s.now(), starterActor
		installed, _, err := s.st.starterState(ctx, tx)
		if err != nil {
			return err
		}
		refresh := func(source, updatedBy string) bool {
			return source == contracts.AcademySourceStarter && (overwrite || installed < StarterVersion && updatedBy == starterActor)
		}
		for ci, sc := range starterCourses() {
			existing, err := s.st.course(ctx, tx, sc.Slug)
			var courseID uuid.UUID
			switch {
			case apperr.IsNotFound(err):
				var c contracts.AcademyCourse
				if err := applyCourse(&c, sc.input(), true); err != nil {
					return err
				}
				c.ID, c.Source, c.Position, c.CreatedAt, c.UpdatedAt, c.UpdatedBy = ids.New(), contracts.AcademySourceStarter, (ci+1)*10, now, now, who
				c.PublishedAt = &now
				if err := s.st.insertCourse(ctx, tx, c); err != nil {
					return err
				}
				courseID = c.ID
				res.CoursesCreated++
			case err != nil:
				return err
			default:
				courseID = existing.ID
				if refresh(existing.Source, existing.UpdatedBy) {
					c := existing
					in := sc.input()
					in.Status = nil // keep the operator's status
					if err := applyCourse(&c, in, false); err != nil {
						return err
					}
					c.UpdatedAt, c.UpdatedBy = now, who
					if err := s.st.updateCourse(ctx, tx, c); err != nil {
						return err
					}
					res.CoursesUpdated++
				} else {
					res.CoursesKept++
				}
			}
			for li, sl := range sc.Lessons {
				existing, err := s.st.lesson(ctx, tx, sl.Slug)
				switch {
				case apperr.IsNotFound(err):
					l := contracts.AcademyLesson{CourseID: courseID}
					if err := applyLesson(&l, sl.input(sc), true); err != nil {
						return err
					}
					l.ID, l.Source, l.Position, l.CreatedAt, l.UpdatedAt, l.UpdatedBy = ids.New(), contracts.AcademySourceStarter, (li+1)*10, now, now, who
					l.PublishedAt = &now
					if err := s.st.insertLesson(ctx, tx, l); err != nil {
						return err
					}
					res.LessonsCreated++
				case err != nil:
					return err
				default:
					if refresh(existing.Source, existing.UpdatedBy) {
						l := existing
						in := sl.input(sc)
						in.Status = nil
						if err := applyLesson(&l, in, false); err != nil {
							return err
						}
						l.UpdatedAt, l.UpdatedBy = now, who
						if err := s.st.updateLesson(ctx, tx, l); err != nil {
							return err
						}
						res.LessonsUpdated++
					} else {
						res.LessonsKept++
					}
				}
			}
		}
		if err := s.st.setStarterState(ctx, tx, StarterVersion, now); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM edu.courses), (SELECT count(*) FROM edu.lessons),
			(SELECT count(*) FROM edu.courses WHERE status = 'published')`).Scan(&res.TotalCourses, &res.TotalLessons, &res.PublishedCourses); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, auditEntry(nil, "edu.starter.installed", "edu.content", "starter",
			map[string]any{"overwrite": overwrite, "installed_version": installed}, res))
	})
	return res, err
}

// installedStarter is the version of the starter academy installed (0: none yet).
func (s *service) installedStarter(ctx context.Context) (int, error) {
	var installed int
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		installed, _, err = s.st.starterState(ctx, tx)
		return err
	})
	return installed, err
}

// ensureStarter installs the starter academy when the installed version is older (auto_install_starter).
func (s *service) ensureStarter(ctx context.Context) (bool, error) {
	if !s.settings(ctx, uuid.Nil).AutoInstallStarter {
		return false, nil
	}
	installed, err := s.installedStarter(ctx)
	if err != nil || installed >= StarterVersion {
		return false, err
	}
	res, err := s.installStarter(ctx, false)
	if err == nil {
		s.d.Log.Info("edu: starter academy installed", "version", res.Version, "from_version", installed, "courses_created", res.CoursesCreated,
			"lessons_created", res.LessonsCreated, "lessons_updated", res.LessonsUpdated)
	}
	return err == nil, err
}
