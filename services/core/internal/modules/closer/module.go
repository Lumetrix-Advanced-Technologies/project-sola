// Package closer is the "owletly closer" module: the AI sales agent and the
// omnichannel inbox (Messenger, Instagram, WhatsApp). It provides
// contracts.Messenger and owns the channel and brain integration kinds.
//
//   - /hooks/closer/meta, /hooks/closer/whatsapp: Meta webhooks (hub.challenge
//     handshake, X-Hub-Signature-256 HMAC, constant time). The webhook only
//     parses, dedupes and stores; the agent runs as a job (closer.agent_turn).
//   - /v1/closer/...: inbox (conversations, messages, assignment, autopilot,
//     close/reopen), quick replies, broadcasts, channel accounts and the
//     sandbox ("Try the agent").
//   - the agent pipeline (agent.go): brain.Understand → closer's stage
//     machine → facts (prices only from Catalog.QuotePrice) → brain.Reply →
//     core guardrail → channel provider.
//
// See kb/architecture/modules/closer.md.
package closer

import (
	"context"
	"embed"
	"io/fs"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/channel"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the closer module.
type Module struct {
	deps *module.Deps
	svc  *service
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

func objectSchema(required []any, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func actionSpecs() []module.ActionSpec {
	out := []module.ActionSpec{
		{Key: ActionPauseAll, Title: "Pause the AI agent (all conversations)",
			Description: "Stops every AI reply for this workspace immediately. Inbound messages are still stored and shown in the inbox " +
				"for human agents. Use when the agent misbehaves or during a stock / pricing incident.",
			Dangerous: true, Scope: module.ScopeTenant,
			InputSchema: objectSchema(nil, map[string]any{"reason": map[string]any{"type": "string", "maxLength": 300}})},
		{Key: ActionResumeAll, Title: "Resume the AI agent",
			Description: "Lets the AI agent answer again (conversations whose autopilot is on).",
			Scope:       module.ScopeTenant, InputSchema: objectSchema(nil, map[string]any{})},
		{Key: ActionReprocess, Title: "Re-run the agent on a message",
			Description: "Runs the AI agent again for one inbound message (e.g. after fixing a price or a product). The previous AI " +
				"reply is kept and marked reprocessed; the new reply is sent to the customer.",
			Scope: module.ScopeTenant,
			InputSchema: objectSchema([]any{"message_id"}, map[string]any{
				"message_id": map[string]any{"type": "string", "format": "uuid"}})},
		{Key: ActionBroadcast, Title: "Send a broadcast now",
			Description: "Starts sending a draft or scheduled broadcast (opt-in and WhatsApp 24-hour / template rules apply per recipient).",
			Scope:       module.ScopeTenant,
			InputSchema: objectSchema([]any{"broadcast_id"}, map[string]any{
				"broadcast_id": map[string]any{"type": "string", "format": "uuid"}})},
		{Key: ActionTestChannel, Title: "Test a channel connection",
			Description: "Validates the channel credentials with the provider (no message is sent) and, when recipient_id is given, " +
				"sends a test message to that PSID / IGSID / WhatsApp number.",
			Scope: module.ScopeTenant,
			InputSchema: objectSchema([]any{"channel"}, map[string]any{
				"channel":      map[string]any{"type": "string", "enum": []any{"messenger", "instagram", "whatsapp"}},
				"recipient_id": map[string]any{"type": "string", "maxLength": 64},
			})},
	}
	return append(out, metaActionSpecs()...)
}

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "keeper",
		Name:      "owlKEEPER · Inbox & AI agent",
		Tagline:   "Your AI shopkeeper that never sleeps",
		Color:     "#239588",
		Version:   "0.2.0",
		Tier:      module.TierSuite,
		DependsOn: []string{"crm", "stock", "sales", "checkout"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "View the inbox, conversations, quick replies and broadcasts"},
			{Key: PermConversationManage, Description: "Reply to customers, assign, take over, toggle the AI agent, close/reopen; manage quick replies; use the sandbox"},
			{Key: PermBroadcastManage, Description: "Create, edit, schedule, send and cancel broadcasts"},
			{Key: PermSettingsManage, Description: "Connect and disconnect channel accounts (Meta page, Instagram account, WhatsApp number)"},
		},
		Settings: module.SettingsSpec{Schema: settingsSchema, Defaults: settingsDefaults()},
		Flags: []module.FlagSpec{
			{Key: FlagAutopilot, Description: "The AI agent may answer customers (off: every conversation is human-only; messages are still stored)", Default: true},
			{Key: FlagVoiceNotes, Description: "Transcribe customer voice notes with owletly-brain speech-to-text (off or unconfigured: ask the customer to type)", Default: true},
			{Key: FlagImageMatch, Description: "Match customer photos to catalog products (needs an image matcher in owletly-brain; off: ask for the product code)", Default: false},
			{Key: FlagBroadcasts, Description: "Allow broadcasts and automatic re-engagement drafts", Default: true},
			{Key: FlagMetaConnect, Description: "One-click Meta connect (ADR-0025 §4): owners may connect Facebook Pages, Instagram accounts " +
				"(Facebook Login for Business) and WhatsApp numbers (Embedded Signup v4). Off: new connects are refused (503); connected " +
				"accounts keep working. Meta catalog sync is connect's flag connect.meta_catalog.enabled.", Default: true},
			{Key: FlagCAPI, Description: "Send Conversions API events (Purchase, InitiateCheckout, LeadSubmitted) for orders and chats that came " +
				"from Meta, as each workspace's capi_mode allows. Off: events are recorded as skipped.", Default: true},
			{Key: FlagTrainingOptIn, Default: false, Description: "The training-data programme (beta D5, D-1693): the workspace owner may opt " +
				"in (Settings → Privacy; PUT /v1/closer/training-consent, audited) to let first-party content (sandbox chats a person typed, " +
				"orders taken on Owletly's own pages, listing drafts of products kept in Owletly) improve Owletly's own models, de-identified, " +
				"through the ops-only export. Off: nothing is consented or exported, whatever the owner chose. Platform data never is (D-746)."},
			{Key: FlagLLMVariant, Default: false, Description: "Owletly's own model (beta D5, D-1693): the workspace's AI replies ask owletly-brain " +
				"for the own adapter (variant own) instead of the base model. The brain uses it only while the committed scorecards show it beats " +
				"the current path (GET /v1/info deployment.own_model.gate); otherwise, or when no adapter is served, the base model answers and " +
				"the reply says why. Needs llm_enabled; off: the base model."},
			{Key: FlagPastedTokenFallback, Default: false, Description: "Operator-only developer fallback (beta plan A6): in live mode, let a workspace " +
				"send with a pasted page / WhatsApp token from closer's settings when the conversation's account has no one-click asset. " +
				"Off (default): such sends are refused (pasted_token_refused) and the owner connects the account with one click. Health lists " +
				"the workspaces that hold a pasted token (meta_pasted_tokens)."},
		},
		Actions:      actionSpecs(),
		Publishes:    publishedEvents(),
		Consumes:     consumedEvents(),
		Integrations: []string{"channel.messenger", "channel.instagram", "channel.whatsapp", "channel.meta_connect", "ads.meta", "brain.owletly-brain"},
		Metrics: []string{"closer_messages_total", "closer_agent_turns_total", "closer_handoffs_total", "closer_webhooks_total",
			"closer_brain_fallback_total", "closer_guardrail_rejections_total", "closer_llm_variant_replies_total",
			"closer_broadcast_messages_total", "closer_orders_total", "closer_agent_turn_seconds"},
	}
}

// Migrations implements module.Module (files: migrations/NNNN_name.sql).
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the service, registers jobs and provides contracts.Messenger.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.deps = d
	m.svc = newService(d)
	d.Jobs.Register(JobAgentTurn, m.svc.runAgentJob, jobs.WithMaxAttempts(6), jobs.WithTimeout(2*time.Minute))
	d.Jobs.Register(JobBroadcastSend, m.svc.runBroadcastJob, jobs.WithMaxAttempts(8), jobs.WithTimeout(5*time.Minute))
	d.Jobs.Register(JobRetention, m.svc.runRetentionJob, jobs.WithMaxAttempts(3), jobs.WithTimeout(10*time.Minute))
	d.Jobs.Register(JobMetaSweep, m.svc.runMetaSweep, jobs.WithMaxAttempts(3), jobs.WithTimeout(2*time.Minute))
	d.Jobs.Every(JobMetaSweep, time.Hour)
	d.Jobs.Register(JobMetaCheck, m.svc.runMetaCheck, jobs.WithMaxAttempts(4), jobs.WithTimeout(5*time.Minute))
	d.Jobs.Register(JobCAPISend, m.svc.runCAPIJob, jobs.WithMaxAttempts(8), jobs.WithTimeout(time.Minute))
	// Meta API version guard (meta.md §2): daily warnings 90 / 30 / 7 days before a version in use expires
	d.Jobs.Register(JobMetaAPIVersions, m.svc.runMetaAPIVersions, jobs.WithMaxAttempts(3), jobs.WithTimeout(time.Minute))
	d.Jobs.Every(JobMetaAPIVersions, 24*time.Hour)
	m.svc.registerDataDeletion()
	ports.ProvideAs[contracts.Messenger](d.Ports, ModuleID, messengerPort{s: m.svc})
	ports.ProvideAs[contracts.MetaChannels](d.Ports, ModuleID, contracts.MetaChannels(m.svc))
	ports.ProvideAs[contracts.MetaSealedSecrets](d.Ports, ModuleID, metaSealed{s: m.svc})
	ports.ProvideAs[contracts.MetaPrivacy](d.Ports, ModuleID, metaPrivacy{s: m.svc})
	ports.ProvideAs[contracts.TrainingPolicy](d.Ports, ModuleID, trainingPort{s: m.svc})
	ports.ProvideAs[contracts.ConversationTrainingSource](d.Ports, ModuleID, trainingPort{s: m.svc})
	return nil
}

// Routes implements module.Router (/v1/closer/...).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// Hooks implements module.HookRouter (/hooks/closer/...).
func (m *Module) Hooks(r chi.Router) { m.hooks(r) }

// Subscriptions implements module.Subscriber.
func (m *Module) Subscriptions() []events.Subscription { return m.svc.subscriptions() }

// RunAction implements module.ActionRunner.
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	return m.svc.runAction(ctx, call)
}

// Health implements module.HealthChecker.
func (m *Module) Health(ctx context.Context) module.Health { return m.svc.health(ctx) }

// MetaSimulator returns the Meta connect simulator of this module (simulator mode; tests and dev tooling).
func (m *Module) MetaSimulator() *channel.MetaSimulator { return m.svc.metaSimulator() }

// Seed implements module.Seeder (demo tenant "Dhaka Threads Ltd.").
func (m *Module) Seed(ctx context.Context, d *module.Deps, tenantID uuid.UUID) error {
	s := m.svc
	if s == nil {
		s = newService(d)
	}
	return s.seed(ctx, tenantID)
}
