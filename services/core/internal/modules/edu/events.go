package edu

import (
	"time"

	"github.com/google/uuid"
)

// LessonCompletedEvent is the payload of edu.lesson.completed (published once per user and lesson, in the
// transaction that completed it).
type LessonCompletedEvent struct {
	UserID      uuid.UUID `json:"user_id"`
	LessonID    uuid.UUID `json:"lesson_id"`
	LessonSlug  string    `json:"lesson_slug"`
	CourseID    uuid.UUID `json:"course_id"`
	CourseSlug  string    `json:"course_slug"`
	Product     string    `json:"product"`
	Minutes     int       `json:"minutes"`
	QuizPassed  bool      `json:"quiz_passed"`
	CompletedAt time.Time `json:"completed_at"`
}

// CourseCompletedEvent is the payload of edu.course.completed (once per user and course: every published lesson
// of the course completed).
type CourseCompletedEvent struct {
	UserID      uuid.UUID `json:"user_id"`
	CourseID    uuid.UUID `json:"course_id"`
	CourseSlug  string    `json:"course_slug"`
	Product     string    `json:"product"`
	Lessons     int       `json:"lessons"`
	CompletedAt time.Time `json:"completed_at"`
}

func publishedEvents() []string { return []string{EventLessonCompleted, EventCourseCompleted} }
