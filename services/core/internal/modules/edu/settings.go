package edu

// Settings of the academy. Workspace-level: default_language, show_tips, quiz_pass_percent (global defaults
// overridable per workspace in ops). Global-only in practice: auto_install_starter (read with no tenant).
type Settings struct {
	DefaultLanguage    string `json:"default_language" enum:"bn,en" default:"bn" doc:"Language lessons open in for this workspace's members (each member can switch; every lesson has both)."`
	ShowTips           bool   `json:"show_tips" default:"true" doc:"Show contextual owlEDU tips (1-3 unread lessons) on product screens such as the inbox. Needs flag edu.tips."`
	QuizPassPercent    int    `json:"quiz_pass_percent" min:"50" max:"100" default:"60" doc:"Score (percent of questions right) that passes a lesson quiz; passing also completes the lesson."`
	AutoInstallStarter bool   `json:"auto_install_starter" default:"true" doc:"Global: when a worker starts and the built-in starter academy is newer than the installed one, add the new starter courses and lessons (existing ones, including operator edits, are kept). Off: install only with the action edu.reseed_starter_content."`
	// RequireQuizPass: a lesson with a quiz is completed only by passing it (founders' B-10, D-1084: "quizzes required").
	// Off: the learner may mark it done without the quiz. Ignored while flag edu.quizzes is off (no quiz is shown).
	RequireQuizPass bool `json:"require_quiz_pass" default:"true" doc:"A lesson with a quiz is completed only by passing its quiz (B-10: quizzes required). Off: learners may mark it done without the quiz."`
}
