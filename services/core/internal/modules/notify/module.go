// Package notify is Owletly's own email and SMS (P2-12: self-managed, sovereign; A-27: the alpha sends) and the
// in-app feedback (A-19). Founders' answers of 2026-12-07; ADR-0026 §3.
//
//   - Sending: Owletly's templates (bn and en, "Lumetrix · Owletly team"), a durable queue on the platform job
//     system (exponential retries, rate limits, quiet hours, de-duplication), suppressions on bounces, complaints and
//     STOP replies, one-click unsubscribe, delivery receipts and an audited record of every message (notify.messages).
//     Transports come from the server's environment (integrations/messaging): SMTP submission to Owletly's own mail
//     server (deploy/prod/mail), SMS through licensed aggregators or, in the alpha only, the team's Android phone.
//     Without configuration everything goes to simulators: nothing leaves a developer's machine.
//   - What sends: identity's invitations, password resets and two-step resets (contracts.Invitations: the one-time
//     password is sent synchronously and never stored), connect's oversell, failed-sync, broken-connection and
//     disabled-webhook alerts, privacy-request confirmations, billing's invoice, overdue, suspension and failed-payment
//     reminders (event consumers), anything another module asks through contracts.Notifier. Owners choose channels
//     and quiet hours per workspace (/v1/notify/preferences); SMS needs a verified number.
//   - Feedback: POST /v1/notify/feedback (+ an optional screenshot), stored per workspace, sorted automatically
//     (D-1127: area, kind, severity rules, the owning team, duplicates and clusters by local text similarity, context,
//     the tester's in-app and email acknowledgement, on-call escalation of high-severity clusters), copied to the team
//     by email and chat, overridden on ops' triage board (contracts.FeedbackDesk, actions notify.feedback_*), a daily
//     digest of new clusters per team.
//
// Layout: module.go · domain.go · settings.go · templates.go · transport.go · service.go (queue, delivery,
// invitations, notifier) · prefs.go · receipts.go (bounces, receipts, opt-outs) · consumers.go · feedback.go ·
// feedback_templates.go · triage.go (rules, similarity) · triage_service.go (job, clusters, escalation) ·
// triage_actions.go · jobs.go · actions.go · http.go. Module doc: kb/architecture/modules/notify.md; runbook:
// kb/runbooks/email-and-sms.md.
package notify

import (
	"context"
	"embed"
	"io/fs"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the notify module.
type Module struct {
	deps *module.Deps
	svc  *service
	mc   *messaging.Config // nil: read from the environment at Init
}

// New returns the module (registered once in internal/modules/all); transports come from the environment.
func New() module.Module { return &Module{} }

// NewWithConfig returns the module with an explicit transport configuration (tests).
func NewWithConfig(mc messaging.Config) module.Module { return &Module{mc: &mc} }

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "owletly",
		Name:      "Owletly · Notifications",
		Tagline:   "Owletly's own email and SMS, owners' alerts and in-app feedback",
		Color:     "#0E2E32", // Owletly ink (D-662), not owlKEEPER teal (rehearsal 2026-12-07)
		Version:   "0.1.0",
		Tier:      module.TierPlatform,
		DependsOn: []string{"identity"},
		Permissions: []module.Permission{
			{Key: PermMessagesInspect, Description: "See the workspace's delivery log (who was emailed or texted what and when). Owners and admins."},
		},
		Settings: settingsSpec(),
		Flags: []module.FlagSpec{
			{Key: FlagEmail, Default: true, Description: "Email sending. Off (globally or for one workspace) holds every queued email until it is back on; invitations then fall back to showing the one-time password."},
			{Key: FlagSMS, Default: true, Description: "SMS sending. Off holds queued SMS and refuses new phone verifications."},
			{Key: FlagFeedback, Default: true, Description: "The in-app \"Send feedback\" button (A-19)."},
			{Key: FlagFeedbackAutoTriage, Default: true, Description: "Automatic feedback triage (D-1127): area, kind, severity, team, clusters, the tester's acknowledgement and on-call escalation. Off: reports stay new and are only copied to the team."},
		},
		Actions:      actionSpecs(),
		Publishes:    []string{EventMessageFailed, EventFeedbackSubmitted, EventFeedbackTriaged, EventFeedbackEscalated},
		Consumes:     consumedEvents(),
		Integrations: []string{"email.smtp", "sms.sslwireless", "sms.alphasms", "sms.twilio", "sms.android", "chat.telegram", "chat.slack"},
		Metrics: []string{"notify_messages_total", "notify_feedback_total", "notify_bounces_total", "notify_feedback_triaged_total",
			"notify_feedback_escalations_total"},
	}
}

// Migrations implements module.Module.
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the transports (refusing a configuration that is unsafe for this
// deployment), the service, its jobs and the three ports.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.deps = d
	mc := messaging.FromEnv()
	if m.mc != nil {
		mc = *m.mc
	}
	tr, err := buildTransports(mc, d.Config, d.Log)
	if err != nil {
		return err
	}
	m.svc = newService(d, tr)
	var oncall []messaging.ChatForwarder
	if m.mc == nil { // tests set their own
		oncall = oncallChatFromEnv()
	}
	m.svc.tri = newTriageState(d, oncall)
	d.Jobs.Register(JobDeliver, m.svc.runDeliver, jobs.WithMaxAttempts(8), jobs.WithTimeout(2*time.Minute))
	d.Jobs.Register(JobForwardFeedback, m.svc.runForwardFeedback, jobs.WithMaxAttempts(6), jobs.WithTimeout(time.Minute))
	d.Jobs.Register(JobTriageFeedback, m.svc.runTriageFeedback, jobs.WithMaxAttempts(6), jobs.WithTimeout(time.Minute))
	d.Jobs.Register(JobEscalateFeedback, m.svc.runEscalateFeedback, jobs.WithMaxAttempts(8), jobs.WithTimeout(time.Minute))
	d.Jobs.Register(JobTriageSweep, m.svc.runTriageSweep, jobs.WithMaxAttempts(3), jobs.WithTimeout(time.Minute))
	d.Jobs.Every(JobTriageSweep, 10*time.Minute)
	d.Jobs.Register(JobDigest, m.svc.runDigest, jobs.WithMaxAttempts(3), jobs.WithTimeout(time.Minute))
	d.Jobs.Every(JobDigest, time.Hour)
	d.Jobs.Register(JobMaintenance, m.svc.runMaintenance, jobs.WithMaxAttempts(3), jobs.WithTimeout(5*time.Minute))
	d.Jobs.Every(JobMaintenance, 6*time.Hour)
	d.Jobs.Register(JobBouncePoll, m.svc.runBouncePoll, jobs.WithMaxAttempts(3), jobs.WithTimeout(2*time.Minute))
	if tr.bounce != nil {
		d.Jobs.Every(JobBouncePoll, 2*time.Minute)
	}
	d.Jobs.Register(JobSMSPoll, m.svc.runSMSPoll, jobs.WithMaxAttempts(3), jobs.WithTimeout(2*time.Minute))
	if len(tr.pollers) > 0 {
		d.Jobs.Every(JobSMSPoll, 5*time.Minute)
	}
	ports.ProvideAs[contracts.Invitations](d.Ports, ModuleID, invitations{m.svc})
	ports.ProvideAs[contracts.Notifier](d.Ports, ModuleID, notifier{m.svc})
	ports.ProvideAs[contracts.FeedbackDesk](d.Ports, ModuleID, desk{m.svc})
	ports.ProvideAs[contracts.SMSReach](d.Ports, ModuleID, smsReach{m.svc})
	return nil
}

// Routes implements module.Router (/v1/notify).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// PublicRoutes implements module.PublicRouter (/public/v1/notify: the unsubscribe page).
func (m *Module) PublicRoutes(r chi.Router) { m.publicRoutes(r) }

// Hooks implements module.HookRouter (/hooks/notify: SMS receipts and replies).
func (m *Module) Hooks(r chi.Router) { m.hooks(r) }

// Subscriptions implements module.Subscriber.
func (m *Module) Subscriptions() []events.Subscription { return m.subscriptions() }

// Health implements module.HealthChecker: degraded in production while email cannot leave the server.
func (m *Module) Health(ctx context.Context) module.Health {
	details := map[string]any{"transports": m.svc.tr.status()}
	if err := m.deps.DB.Ping(ctx); err != nil {
		details["error"] = err.Error()
		return module.Health{Status: module.HealthDown, Details: details}
	}
	status := module.HealthOK
	if m.deps.Config.Env == config.EnvProd && !m.svc.tr.realEmail() {
		status = module.HealthDegraded
		details["warning"] = "no SMTP server configured (OWLETLY_SMTP_URL): invitations show one-time passwords to operators and alerts are not emailed"
	}
	details["workspace_port"] = ports.Has[contracts.Workspace](m.deps.Ports)
	if stale := m.svc.staleConsoleURLs(m.svc.settings(ctx, uuid.Nil)); len(stale) > 0 {
		// console_url and ops_url set by hand before a console moved (deploy §1.7): the e-mailed links, and identity's
		// password reset and invitations (which read console_url), still lead to the old host
		details["stale_console_urls"] = stale
		status = module.HealthDegraded
	}
	return module.Health{Status: status, Details: details}
}

// LiveGates implements module.LiveGater: the Android phone gateway is alpha-only (blocking); a real mail server and
// a licensed SMS route are expected before the live epoch (reported).
func (m *Module) LiveGates(_ context.Context) []module.LiveGate {
	android := module.LiveGate{Key: "notify.android_gateway_off", Module: ModuleID, Blocking: true,
		Title: "The Android phone SMS gateway is switched off (alpha only, CF-10)", OK: true, Detail: "not configured"}
	if m.svc.tr.cfg.Android.URL != "" {
		android.OK, android.Detail = false, "unset OWLETLY_SMS_ANDROID_* and remove the android route before going live"
	}
	email := module.LiveGate{Key: "notify.email_transport", Module: ModuleID, Title: "Email leaves through Owletly's mail server", OK: m.svc.tr.realEmail()}
	if email.OK {
		email.Detail = m.svc.tr.cfg.SMTP.Redacted()
	} else {
		email.Detail = "OWLETLY_SMTP_URL is not set: owners get no email"
	}
	sms := module.LiveGate{Key: "notify.sms_licensed_route", Module: ModuleID, Title: "SMS to Bangladesh goes through a licensed A2P aggregator"}
	for _, n := range m.svc.tr.cfg.SMSConfigured() {
		if n == messaging.ProviderSSLWireless || n == messaging.ProviderAlphaSMS {
			sms.OK, sms.Detail = true, n
		}
	}
	if !sms.OK {
		sms.Detail = "no aggregator configured (SMS to owners stays off; email still works)"
	}
	return []module.LiveGate{android, email, sms}
}

// PurgeAlpha implements module.AlphaPurger: platform rows the alpha produced (operators' and the team's messages,
// operators' own feedback, every suppression: alpha addresses must not block anyone in the live epoch). Workspace
// rows go with their workspace.
func (m *Module) PurgeAlpha(ctx context.Context, dryRun bool) (map[string]int64, error) {
	return m.svc.purgeAlpha(ctx, dryRun)
}
