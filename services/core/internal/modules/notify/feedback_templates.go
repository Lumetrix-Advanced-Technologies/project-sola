package notify

// Templates of the automatic feedback triage (D-1127, triage_service.go): the tester's acknowledgement and the on-call
// escalation. Registered with the others (templates.go compiles and checks every template at start-up).
const (
	TplFeedbackReceived   = "feedback_received"
	TplFeedbackEscalation = "feedback_escalation"
)

func init() {
	register(tmpl{ID: TplFeedbackReceived, Category: CatFeedback, Channels: emailOnly, Required: []string{"message", "excerpt"},
		Subject: both("We got your Owletly feedback", "আপনার Owletly মতামত আমরা পেয়েছি"),
		Body: both("Hello{{if .name}} {{.name}}{{end}},\n\n{{.message}}\n\nYour report: \"{{.excerpt}}\"",
			"প্রিয়{{if .name}} {{.name}}{{end}},\n\n{{.message}}\n\nআপনার রিপোর্ট: \"{{.excerpt}}\""),
		Action: both("Open Owletly", "Owletly খুলুন")})
	register(tmpl{ID: TplFeedbackEscalation, Category: CatTeam, Urgent: true, Channels: emailSMS,
		Required: []string{"severity", "team", "area", "title", "cluster_id"},
		Subject:  both("[ON-CALL · {{.severity}}] {{.team}} · {{.area}}: {{.title}}", ""),
		Body: both("A {{.severity}} feedback cluster needs the on-call engineer now.\n\nTeam: {{.team}}\nArea: {{.area}}\nKind: {{.kind}}\n"+
			"Why: {{.reasons}}\nReports: {{.reports}} from {{.workspaces}} workspace(s)\nLatest: {{.app}} {{.app_version}} · {{.page}}\n\n"+
			"\"{{.title}}\"\n\nCluster: {{.cluster_id}}", ""),
		SMS:    both("Owletly ON-CALL {{.severity}}: {{.team}} · {{.area}}, {{.reports}} report(s). Open ops → Feedback. Ref {{.short_ref}}", ""),
		Action: both("Open the triage board", "")})
}
