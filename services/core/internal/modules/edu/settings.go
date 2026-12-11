package edu

// Settings of the academy. Workspace-level: default_language, show_tips, quiz_pass_percent (global defaults
// overridable per workspace in ops). Global-only in practice: auto_install_starter (read with no tenant).
type Settings struct {
	DefaultLanguage    string `json:"default_language"`
	ShowTips           bool   `json:"show_tips"`
	QuizPassPercent    int    `json:"quiz_pass_percent"`
	AutoInstallStarter bool   `json:"auto_install_starter"`
	// RequireQuizPass: a lesson with a quiz is completed only by passing it (founders' B-10, D-1084: "quizzes required").
	// Off: the learner may mark it done without the quiz. Ignored while flag edu.quizzes is off (no quiz is shown).
	RequireQuizPass bool `json:"require_quiz_pass"`
}

var settingsSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"properties": map[string]any{
		"default_language": map[string]any{"type": "string", "enum": []any{"bn", "en"},
			"description": "Language lessons open in for this workspace's members (each member can switch; every lesson has both)."},
		"show_tips": map[string]any{"type": "boolean",
			"description": "Show contextual owlEDU tips (1-3 unread lessons) on product screens such as the inbox. Needs flag edu.tips."},
		"quiz_pass_percent": map[string]any{"type": "integer", "minimum": 50, "maximum": 100,
			"description": "Score (percent of questions right) that passes a lesson quiz; passing also completes the lesson."},
		"require_quiz_pass": map[string]any{"type": "boolean",
			"description": "A lesson with a quiz is completed only by passing its quiz (B-10: quizzes required). Off: learners may mark it done without the quiz."},
		"auto_install_starter": map[string]any{"type": "boolean",
			"description": "Global: when a worker starts and the built-in starter academy is newer than the installed one, add the new starter " +
				"courses and lessons (existing ones, including operator edits, are kept). Off: install only with the action edu.reseed_starter_content."},
	},
}

func settingsDefaults() map[string]any {
	return map[string]any{
		"default_language":     "bn",
		"show_tips":            true,
		"quiz_pass_percent":    60,
		"auto_install_starter": true,
		"require_quiz_pass":    true,
	}
}
