// Package crm is the "owletly crm" module (brand product owletly closer): contacts
// (people and companies) with channel identities, phone de-duplication,
// merge and erasure; order-derived stats and lifecycle; the B2B/wholesale
// pipeline (pipelines, stages, deals, kanban); activities and tasks; contact
// timelines; and rule-based segments with a parameterised SQL compiler.
//
// It provides contracts.Contacts (UpsertByPhone, UpsertByChannelIdentity,
// GetContact, FindByPhone, TagContact) and consumes sales.order.*,
// sales.quote.*, shield.assessment.completed, closer.conversation.* and the
// tenant-created events. Docs: kb/architecture/modules/crm.md.
package crm

import (
	"context"
	"embed"
	"io/fs"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the crm module.
type Module struct {
	deps *module.Deps
	svc  *service
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

// settingsSchema is the JSON Schema of crm's settings (ops-editable).
var settingsSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"properties": map[string]any{
		"default_pipeline": map[string]any{"type": "string", "minLength": 1, "maxLength": 100,
			"description": "Name (case-insensitive) or id of the pipeline new deals go to. Created with the default stages when missing."},
		"dedupe_by_phone": map[string]any{"type": "boolean",
			"description": "Link a chat identity to the existing contact with the same phone (and fold a chat-only contact into it) instead of keeping duplicates."},
		"auto_create_deal_from_conversation": map[string]any{"type": "boolean",
			"description": "Open a deal in the default pipeline when a new conversation starts (needs flag crm.deal_automation). Idempotent per conversation."},
		"stale_deal_days": map[string]any{"type": "integer", "minimum": 1, "maximum": 365,
			"description": "An open deal without a stage move or activity for this many days is stale; with crm.deal_automation a follow-up task is created for its owner."},
		"risk_tagging": map[string]any{"type": "boolean",
			"description": "Tag contacts \"risk:high\" from the latest owlERP Shield assessment."},
		"risk_tag_min_score": map[string]any{"type": "integer", "minimum": 0, "maximum": 100,
			"description": "Shield score (0–100, higher = riskier) at or above which a contact is tagged risk:high; a later lower score removes the tag."},
		"require_lost_reason": map[string]any{"type": "boolean",
			"description": "Moving a deal to a lost stage requires a lost reason."},
		"default_currency": map[string]any{"type": "string", "pattern": "^[A-Z]{3}$",
			"description": "ISO 4217 currency for new deals and lifetime value."},
		"max_merge_batch": map[string]any{"type": "integer", "minimum": 1, "maximum": 100,
			"description": "Most duplicates folded into one contact per merge request."},
	},
}

var settingsDefaults = map[string]any{
	"default_pipeline":                   defaultSettings.DefaultPipeline,
	"dedupe_by_phone":                    defaultSettings.DedupeByPhone,
	"auto_create_deal_from_conversation": defaultSettings.AutoCreateDealFromConversation,
	"stale_deal_days":                    defaultSettings.StaleDealDays,
	"risk_tagging":                       defaultSettings.RiskTagging,
	"risk_tag_min_score":                 defaultSettings.RiskTagMinScore,
	"require_lost_reason":                defaultSettings.RequireLostReason,
	"default_currency":                   defaultSettings.DefaultCurrency,
	"max_merge_batch":                    defaultSettings.MaxMergeBatch,
}

var uuidSchema = map[string]any{"type": "string", "format": "uuid",
	"pattern": "^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$"}

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "keeper",
		Name:      "owlKEEPER · CRM",
		Tagline:   "Contacts, conversations and pipeline",
		Color:     "#239588",
		Version:   "0.2.0",
		Tier:      module.TierCore,
		DependsOn: []string{"identity"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "View contacts, timelines, pipelines, deals, activities and segments"},
			{Key: PermContactManage, Description: "Create, edit, tag, archive, merge contacts and link channel identities"},
			{Key: PermDealManage, Description: "Manage pipelines, stages and deals (kanban moves)"},
			{Key: PermActivityManage, Description: "Log calls, notes and messages; create and complete tasks and meetings"},
			{Key: PermSegmentManage, Description: "Create, edit and delete segments"},
		},
		Settings: module.SettingsSpec{Schema: settingsSchema, Defaults: settingsDefaults},
		Flags: []module.FlagSpec{
			{Key: FlagSegments, Description: "Rule-based contact segments (list, preview, members)", Default: true},
			{Key: FlagDealAutomation, Description: "Automations: stale-deal follow-up tasks, hand-off tasks, deals from conversations (with the setting)", Default: true},
		},
		Actions: []module.ActionSpec{
			{Key: ActionMergeContacts, Title: "Merge duplicate contacts",
				Description: "Folds duplicate_ids into primary_id: identities, deals, activities, timeline and order history move to the primary; duplicates become tombstones. Emits crm.contact.merged. Cannot be undone.",
				Dangerous:   true, Scope: module.ScopeTenant,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"primary_id", "duplicate_ids"},
					"properties": map[string]any{
						"primary_id":    uuidSchema,
						"duplicate_ids": map[string]any{"type": "array", "minItems": 1, "maxItems": 100, "items": uuidSchema},
					}}},
			{Key: ActionRecomputeStats, Title: "Recompute contact stats",
				Description: "Rebuilds orders/delivered/refused counts, lifetime value, last order and lead→customer promotion from crm's order facts. Safe to repeat.",
				Scope:       module.ScopeTenant,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}}},
			{Key: ActionAnonymizeContact, Title: "Erase a contact (data-subject request)",
				Description: "Erases name, phone, email, addresses, notes, tags and channel identities of the contact (and contacts merged into it); blanks activity/deal/timeline text. Keeps phone_hmac and aggregate stats. Emits crm.contact.archived (reason erasure). Irreversible.",
				Dangerous:   true, Scope: module.ScopeTenant,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"contact_id"},
					"properties": map[string]any{"contact_id": uuidSchema}}},
			{Key: ActionRewrapPepper, Title: "Rewrap phone pseudonyms with the current pepper",
				Description: "After a pepper rotation (OWLETLY_PII_PEPPER with a new first version): re-derives phone_hmac of every contact that still carries an older pepper_version, all workspaces, in batches. The hourly job does the same; this runs it now and reports what is left. Safe to repeat.",
				Scope:       module.ScopeGlobal,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}}},
			{Key: ActionEnsureDefaultPipeline, Title: "Provision the default pipeline",
				Description: "Creates the default pipeline (New → Qualified → Quoted → Negotiation → Won / Lost) when the workspace has none. Safe to repeat.",
				Scope:       module.ScopeTenant,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}}},
		},
		Publishes: []string{EventContactCreated, EventContactUpdated, EventContactMerged, EventContactArchived, EventIdentityLinked,
			EventDealCreated, EventDealStageChanged, EventDealWon, EventDealLost},
		Consumes: []string{EvSalesOrderAll, EvSalesReturnAll, EvSalesQuoteAll, EvShieldAssessment, EvConversationStarted, EvConversationHandedOff,
			EvIdentityTenantCreated, EvOpsTenantCreated},
		Metrics: []string{"crm_contacts_created_total", "crm_contacts_merged_total", "crm_deal_stage_moves_total", "crm_events_consumed_total",
			"crm_pepper_rewrapped_total"},
	}
}

// Migrations implements module.Module (files: migrations/NNNN_name.sql).
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the service, registers the stale-deal
// job and provides contracts.Contacts.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.deps = d
	m.svc = newService(d)
	d.Jobs.Register(jobStaleDeal, m.svc.staleCheck, jobs.WithMaxAttempts(5), jobs.WithTimeout(time.Minute))
	// the pepper rewrap (ADR-0010 §4): at every worker start, then hourly, it moves contacts to the current pepper
	// version; idle when every row already carries it (pepper.go)
	d.Jobs.Register(jobPepperRewrap, m.svc.pepperRewrapJob, jobs.WithMaxAttempts(3), jobs.WithTimeout(pepperRewrapBudget+time.Minute))
	d.Jobs.Every(jobPepperRewrap, time.Hour)
	ports.ProvideAs[contracts.Contacts](d.Ports, ModuleID, contactsPort{s: m.svc})
	ports.ProvideAs[contracts.ChannelContactErasure](d.Ports, ModuleID, erasurePort{s: m.svc})
	return nil
}

// Routes implements module.Router (mounted at /v1/crm).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// Subscriptions implements module.Subscriber.
func (m *Module) Subscriptions() []events.Subscription { return m.subscriptions() }

// actionInput is the union of the action inputs.
type actionInput struct {
	PrimaryID    uuid.UUID   `json:"primary_id"`
	DuplicateIDs []uuid.UUID `json:"duplicate_ids"`
	ContactID    uuid.UUID   `json:"contact_id"`
}

// RunAction implements module.ActionRunner (inputs already schema-validated,
// confirmation enforced and the call audited by the platform).
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	if call.Key == ActionRewrapPepper { // global: every workspace's contacts
		return m.svc.RewrapPepper(ctx)
	}
	if call.TenantID == nil || *call.TenantID == uuid.Nil {
		return nil, apperr.BadRequest("tenant_required", "crm actions are tenant-scoped")
	}
	tid := *call.TenantID
	var in actionInput
	if err := call.DecodeInput(&in); err != nil {
		return nil, apperr.BadRequest("invalid_input", err.Error())
	}
	switch call.Key {
	case ActionMergeContacts:
		res, err := m.svc.Merge(ctx, tid, in.PrimaryID, in.DuplicateIDs, "ops_action")
		if err != nil {
			return nil, err
		}
		return map[string]any{"winner_id": res.WinnerID, "merged_ids": res.MergedIDs, "repointed": res.Repointed}, nil
	case ActionRecomputeStats:
		return m.svc.RecomputeStats(ctx, tid)
	case ActionAnonymizeContact:
		return m.svc.Anonymize(ctx, tid, in.ContactID)
	case ActionEnsureDefaultPipeline:
		p, created, err := m.svc.EnsureDefaultPipeline(ctx, tid)
		if err != nil {
			return nil, err
		}
		return map[string]any{"pipeline_id": p.ID, "name": p.Name, "created": created}, nil
	}
	return nil, apperr.NotFound("action", call.Key)
}

// Health implements module.HealthChecker. It never reads tenant data (no
// tenant in scope): it checks the database, crm's schema and its ports.
func (m *Module) Health(ctx context.Context) module.Health {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	details := map[string]any{}
	var tables int
	err := m.deps.DB.Pool().QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_tables WHERE schemaname = 'crm'`).Scan(&tables)
	if err != nil {
		return module.Health{Status: module.HealthDown, Details: map[string]any{"error": err.Error()}}
	}
	details["tables"] = tables
	details["contacts_port"] = ports.Has[contracts.Contacts](m.deps.Ports)
	ordersPort := ports.Has[contracts.Orders](m.deps.Ports)
	details["orders_port"] = ordersPort // assessment → contact fallback
	status := module.HealthOK
	if tables < len(crmTables) {
		status = module.HealthDegraded
		details["missing_tables"] = len(crmTables) - tables
	}
	return module.Health{Status: status, Details: details}
}

// crmTables are the tables migrations create (Health compares the count).
var crmTables = []string{"contacts", "channel_identities", "pipelines", "stages", "deals", "deal_stage_history", "activities",
	"timeline_events", "order_facts", "segments"}
