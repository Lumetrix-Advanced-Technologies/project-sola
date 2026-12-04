package edu

import (
	"context"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// StarterVersion is the version of the built-in starter academy (starter_content.go). Bump it when courses or
// lessons are added or rewritten: workers with auto_install_starter on then add the new ones at start.
const StarterVersion = 1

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
// published; existing starter rows are refreshed only with overwrite (their status and order stay the operator's);
// authored rows sharing a slug are never touched.
func (s *service) installStarter(ctx context.Context, overwrite bool) (contracts.AcademyStarterResult, error) {
	res := contracts.AcademyStarterResult{Version: StarterVersion}
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		res = contracts.AcademyStarterResult{Version: StarterVersion}
		now, who := s.now(), actor(ctx)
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
				if overwrite && existing.Source == contracts.AcademySourceStarter {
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
					if overwrite && existing.Source == contracts.AcademySourceStarter {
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
			map[string]any{"overwrite": overwrite}, res))
	})
	return res, err
}

// ensureStarter installs the starter academy when the installed version is older (auto_install_starter).
func (s *service) ensureStarter(ctx context.Context) (bool, error) {
	if !s.settings(ctx, uuid.Nil).AutoInstallStarter {
		return false, nil
	}
	var installed int
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		installed, _, err = s.st.starterState(ctx, tx)
		return err
	}); err != nil {
		return false, err
	}
	if installed >= StarterVersion {
		return false, nil
	}
	res, err := s.installStarter(ctx, false)
	if err == nil {
		s.d.Log.Info("edu: starter academy installed", "version", res.Version, "courses_created", res.CoursesCreated,
			"lessons_created", res.LessonsCreated)
	}
	return err == nil, err
}
