// Package payments is Flow B of ADR-0021: a shopper pays the MERCHANT at checkout (prepaid orders, advance
// fees). The merchant is the merchant of record and the money goes straight to the merchant's own account (its
// bKash merchant account in Bangladesh, its Stripe Connect connected account elsewhere); Owletly never holds it.
// Rails follow the tenant's country pack (internal/platform/countrypack via contracts.Workspace).
//
// payments owns:
//   - contracts.Payments (internal/contracts/payments.go): the port checkout, sales and shield call;
//   - the `payment` integration kind (internal/integrations/payment), shared with billing;
//   - payment attempts, refunds, settlements, disputes, provider accounts and the provider webhook ingress
//     /hooks/payments/{stripe,bkash,nagad,sslcommerz,simulator} (verify before parse, pull-to-verify for unsigned callbacks,
//     D-057), the payer return endpoint and the simulator TEST page API (/public/v1/payments/...).
//
// Module doc: kb/architecture/modules/payments.md.
package payments

import (
	"context"
	"embed"
	"io/fs"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// ModuleID is the module id (schema, URL prefix, event and permission namespace).
const ModuleID = "payments"

// Module is the payments module.
type Module struct {
	d   *module.Deps
	svc *service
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

// Published event types.
func publishedEvents() []string {
	return []string{contracts.EventPaymentCreated, contracts.EventPaymentCaptured, contracts.EventPaymentFailed,
		contracts.EventPaymentExpired, contracts.EventPaymentCancelled, contracts.EventPaymentRefunded,
		contracts.EventDisputeOpened, contracts.EventDisputeClosed, contracts.EventSettlementRecorded,
		contracts.EventProviderConnected, contracts.EventProviderDisconnect}
}

// Manifest implements module.Module. Product "platform": payments belongs to the parent owletly family (ink word,
// orange dot); the display name is functional, never a payments-led brand (kb/brand §2.4, §3.2).
func (m *Module) Manifest() module.Manifest {
	flags := []module.FlagSpec{
		{Key: FlagRefunds, Description: "Allow refunds of online payments (off: 503 refunds_disabled; captures and webhooks continue)", Default: true},
		{Key: FlagLinkExisting, Default: true,
			Description: "Kill switch: international merchants may link their EXISTING Stripe account (Stripe Connect OAuth, C-15 option 2) besides creating a new one. Only the merchant's own Standard account is kept (D-587). Off: 503 stripe_link_disabled; linked accounts keep working."},
		{Key: FlagLiveMode, Description: "Allow LIVE payment credentials (real money). Off until the ADR-0021 counsel items and the sandbox run for the rail are closed", Default: false},
		{Key: FlagBDCardContingency, Default: false,
			Description: "Bangladesh card contingency (D-585 / D-586): on = Bangladeshi workspaces may connect their OWN SSLCommerz store and their shoppers may pay by Visa / Mastercard at checkout and on the advance-fee page. Use when bKash rejects Owletly (switch it off with its own kill flag). Off = dormant: SSLCommerz is unavailable (reason contingency_off); payments already started still finish. Live money also needs payments.live_mode (counsel)."},
	}
	for _, p := range knownProviders() {
		flags = append(flags, module.FlagSpec{Key: providerFlag(p), Default: true,
			Description: "Kill switch for " + p + ": off makes new payments fail with 503 provider_disabled; started payments still finish through verified webhooks and pulls (and their refunds)"})
	}
	return module.Manifest{
		ID:        ModuleID,
		Product:   "owletly",
		Name:      "Owletly · Online payments",
		Tagline:   "Shoppers pay by bKash or card, straight into the merchant's own account",
		Color:     "#0E2E32",
		Version:   "0.1.0",
		Tier:      module.TierCore,
		DependsOn: []string{"identity"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "View payment providers, attempts, refunds, settlements, disputes and payment stats"},
			{Key: PermManage, Description: "Enable payment providers, connect accounts, change payment settings, create and cancel payment requests"},
			{Key: PermRefund, Description: "Refund online payments (money leaves the merchant's account)"},
		},
		Settings: module.SettingsSpec{Schema: settingsSchema(), Defaults: settingsDefaults()},
		Flags:    flags,
		Actions: []module.ActionSpec{
			{Key: ActionReconcile, Title: "Reconcile a provider", Scope: module.ScopeTenant,
				Description: "Pulls the provider's record of every not-final attempt (and paid ones, for refunds made outside Owletly) created since `since`, and retries pending refunds with their original idempotency keys. A record that disagrees with its attempt is never applied: needs_review counts attempts held for review (their provider says money was taken for another amount or currency, or without its amount; payments.resolve_review closes one), mismatched the disagreeing records that took no money. One whose money was refunded in full closes its attempt as failed (counted as changed).",
				InputSchema: objectSchema([]any{"provider"}, map[string]any{
					"provider": map[string]any{"type": "string", "enum": anyList(knownProviders())},
					"since":    map[string]any{"type": "string", "format": "date-time", "description": "Default: 7 days ago."},
				})},
			{Key: ActionReplayWebhook, Title: "Replay a webhook", Scope: module.ScopeTenant,
				Description: "Re-processes a recorded provider event by pulling its object again (raw bodies are never stored).",
				InputSchema: objectSchema([]any{"event_id"}, map[string]any{"event_id": map[string]any{"type": "string", "minLength": 1, "maxLength": 255}})},
			{Key: ActionExpireAttempts, Title: "Expire stale attempts now", Scope: module.ScopeTenant,
				Description: "Closes every open attempt past its expiry (voids the hosted session where possible; a capture found meanwhile wins). An attempt held for review (failure_code amount_mismatch: its provider says money was taken for another amount or currency) is left open. as_of closes the attempts that would be past their expiry at that time; it is for development and tests: refused in production except on a disposable copy of the production stack (a rehearsal on a reserved test domain, never the alpha, never live).",
				InputSchema: objectSchema(nil, map[string]any{
					"as_of": map[string]any{"type": "string", "format": "date-time", "description": "Dev/test only."},
				})},
			{Key: ActionSyncConnect, Title: "Sync the Stripe connected account", Scope: module.ScopeTenant,
				Description: "Refreshes charges_enabled / details_submitted / requirements of the workspace's Stripe Connect account and checks it is the merchant's own full Stripe account (Standard controller properties, D-587); any other account is refused for charges (reason reconnect_required).",
				InputSchema: objectSchema(nil, map[string]any{})},
			{Key: ActionSealCredentials, Title: "Seal stored provider credentials", Scope: module.ScopeGlobal,
				Description: "Seals (platform vault) every provider secret still stored in plaintext in the payments settings (merchant bKash / Nagad / SSLCommerz credentials, the platform Stripe keys), e.g. after an edit in the ops settings editor. The worker does it at start and every 10 minutes; idempotent.",
				InputSchema: objectSchema(nil, map[string]any{})},
			{Key: ActionSetProviderOverride, Title: "Override the workspace's payment providers", Scope: module.ScopeTenant,
				Description: "Limits the payment providers this workspace may use to the ones listed, within what its country pack offers now: never a provider the country does not offer (no Stripe or cards for a Bangladeshi workspace outside the card contingency, never bKash elsewhere; SSLCommerz only while payments.bd_card_contingency is on). The pack's other providers are withheld (reason operator_override): new payments by them are refused, payments already started still finish. An empty list leaves cash on delivery only. Replaces an earlier override. The reason is required, audited and shown to the workspace's owners on their payments page.",
				InputSchema: objectSchema([]any{"providers", "reason"}, map[string]any{
					"providers": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 8, "items": map[string]any{"type": "string", "enum": anyList(knownProviders())},
						"description": "The providers the workspace keeps (only ones its country pack offers now); [] = no online payments."},
					"reason": map[string]any{"type": "string", "minLength": overrideReasonMin, "maxLength": overrideReasonMax,
						"description": "Why (required; audited and shown to the workspace's owners)."},
				})},
			{Key: ActionClearProviderOverride, Title: "Clear the payment-provider override", Scope: module.ScopeTenant,
				Description: "Removes the workspace's payment-provider override: its country pack decides again, with the merchant's own enablement (which the override left as it was). The reason is required and audited.",
				InputSchema: objectSchema([]any{"reason"}, map[string]any{
					"reason": map[string]any{"type": "string", "minLength": overrideReasonMin, "maxLength": overrideReasonMax, "description": "Why (required; audited)."},
				})},
			{Key: ActionResolveReview, Title: "Close a payment held for review", Scope: module.ScopeTenant, Dangerous: true,
				Description: "Closes an attempt held for review (failure_code amount_mismatch: its provider says money was taken for another amount or currency, or without its amount) once you have settled that money with the merchant outside Owletly, e.g. refunded in the provider's panel or accepted against the order. The provider is pulled first: a record that agrees now is applied instead, one refunded in full closes the attempt by itself. A still-held attempt closes as failed (failure_code amount_mismatch kept, your reason in failure_message; payments.payment.failed is published). Nothing is refunded or voided by it, and a capture the provider reports later is still recorded. The reason is required and audited.",
				InputSchema: objectSchema([]any{"attempt_id", "reason"}, map[string]any{
					"attempt_id": map[string]any{"type": "string", "format": "uuid"},
					"reason": map[string]any{"type": "string", "minLength": reviewReasonMin, "maxLength": reviewReasonMax,
						"description": "How the other amount was settled (required; audited and kept on the attempt)."},
				})},
			{Key: ActionSyncSettlements, Title: "Sync settlements", Scope: module.ScopeTenant,
				Description: "Pulls payouts (with fees) from providers that report them and publishes payments.settlement.recorded for new ones.",
				InputSchema: objectSchema(nil, map[string]any{
					"since": map[string]any{"type": "string", "format": "date-time", "description": "Default: since the last recorded payout (30 days at most)."},
				})},
		},
		Publishes:    publishedEvents(),
		Integrations: []string{"payment.bkash", "payment.nagad", "payment.stripe", "payment.sslcommerz"},
		Metrics: []string{"payments_attempts_created_total", "payments_attempts_finished_total", "payments_webhooks_total",
			"payments_refunds_total", "payments_provider_errors_total", "payments_amount_mismatch_total", "payments_late_captures_total"},
	}
}

// Migrations implements module.Module.
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	dd := *d
	dd.Log = newRedactingLogger(d.Log) // nothing payments logs can carry a card number
	m.d = &dd
	m.svc = newService(m.d)
	ports.ProvideAs[contracts.Payments](d.Ports, ModuleID, paymentsPort{s: m.svc})
	ports.ProvideAs[contracts.PaymentsSealedSecrets](d.Ports, ModuleID, paymentsSealed{s: m.svc})
	s := m.svc
	d.Jobs.Register(JobExpire, s.runExpire, jobs.WithMaxAttempts(3), jobs.WithTimeout(5*time.Minute))
	d.Jobs.Register(JobReconcile, s.runReconcile, jobs.WithMaxAttempts(3), jobs.WithTimeout(10*time.Minute))
	d.Jobs.Register(JobSettlements, s.runSettlements, jobs.WithMaxAttempts(3), jobs.WithTimeout(10*time.Minute))
	d.Jobs.Register(JobConnectRefresh, s.runConnectRefresh, jobs.WithMaxAttempts(3), jobs.WithTimeout(10*time.Minute))
	d.Jobs.Register(JobProcessWebhook, s.runProcessWebhook, jobs.WithMaxAttempts(10), jobs.WithTimeout(time.Minute))
	d.Jobs.Every(JobExpire, time.Minute)
	d.Jobs.Every(JobReconcile, 5*time.Minute)
	d.Jobs.Every(JobSettlements, 6*time.Hour)
	d.Jobs.Every(JobConnectRefresh, time.Hour)
	d.Jobs.Register(JobSealCredentials, func(ctx context.Context, _ jobs.Job) error {
		_, err := s.SealStoredCredentials(ctx)
		return err
	}, jobs.WithMaxAttempts(3), jobs.WithTimeout(5*time.Minute))
	d.Jobs.Every(JobSealCredentials, 10*time.Minute)
	return nil
}

// Start implements module.Starter: the data migration of credentials stored in plaintext before 2026-12-04 (sealed
// once when the worker starts; the periodic job catches later plaintext writes).
func (m *Module) Start(ctx context.Context) error {
	if _, err := m.svc.SealStoredCredentials(ctx); err != nil {
		m.d.Log.Warn("payments: sealing stored credentials failed (retried by the job)", "code", apperr.From(err).Code)
	}
	return nil
}

// --- periodic jobs (cluster-wide; tenants with work come from SECURITY DEFINER payments.due_tenants) -----------------

func (s *service) forDueTenants(ctx context.Context, kind string, cutoff time.Time, fn func(context.Context, uuid.UUID) error) error {
	tenants, err := s.dueTenants(ctx, kind, s.now(), cutoff)
	if err != nil {
		return err
	}
	for _, tid := range tenants {
		if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
			continue // paused while killed (D-064)
		}
		if err := fn(ctx, tid); err != nil {
			s.d.Log.Warn("payments: periodic job failed for a tenant", "job", kind, "tenant_id", tid, "code", apperr.From(err).Code)
		}
	}
	return nil
}

func (s *service) runExpire(ctx context.Context, _ jobs.Job) error {
	return s.forDueTenants(ctx, "expire", s.now(), func(ctx context.Context, tid uuid.UUID) error {
		_, err := s.expireDue(ctx, tid)
		return err
	})
}

func (s *service) runReconcile(ctx context.Context, _ jobs.Job) error {
	cutoff := s.now().Add(-2 * time.Minute)
	return s.forDueTenants(ctx, "reconcile", cutoff, func(ctx context.Context, tid uuid.UUID) error {
		_, err := s.reconcile(ctx, tid, "", cutoff, s.now().AddDate(0, 0, -7))
		return err
	})
}

func (s *service) runSettlements(ctx context.Context, _ jobs.Job) error {
	return s.forDueTenants(ctx, "settlements", s.now(), func(ctx context.Context, tid uuid.UUID) error {
		_, err := s.syncSettlements(ctx, tid, "", nil)
		return err
	})
}

func (s *service) runConnectRefresh(ctx context.Context, _ jobs.Job) error {
	return s.forDueTenants(ctx, "connect", s.now(), func(ctx context.Context, tid uuid.UUID) error {
		_, err := s.RefreshStripe(ctx, tid)
		if apperr.HasCode(err, errOtherEnvironment) {
			return nil // nothing to pull until the merchant connects again; the row says why (BUG-0493: a warning every hour)
		}
		return err
	})
}

// --- ops actions ------------------------------------------------------------------------------------------------------

// RunAction implements module.ActionRunner.
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	if call.Key == ActionSealCredentials {
		return m.svc.SealStoredCredentials(ctx)
	}
	if call.TenantID == nil {
		return nil, apperr.BadRequest("tenant_required", "this action runs per workspace; pass tenant_id")
	}
	tid := *call.TenantID
	if call.Actor.Type != "" {
		ctx = audit.WithActor(ctx, call.Actor)
	}
	s := m.svc
	switch call.Key {
	case ActionReconcile:
		var in struct {
			Provider string     `json:"provider"`
			Since    *time.Time `json:"since"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		since := s.now().AddDate(0, 0, -7)
		if in.Since != nil {
			since = in.Since.UTC()
		}
		res, err := s.reconcileProvider(ctx, tid, strings.ToLower(in.Provider), since)
		if err != nil {
			return nil, err
		}
		return map[string]any{"provider": in.Provider, "since": since, "result": res}, nil
	case ActionReplayWebhook:
		var in struct {
			EventID string `json:"event_id"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		var w WebhookEvent
		if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			var err error
			w, err = getWebhookByEventID(ctx, tx, strings.TrimSpace(in.EventID))
			return err
		}); err != nil {
			return nil, err
		}
		status, err := s.replayWebhook(ctx, tid, w)
		if err != nil {
			return nil, err
		}
		return map[string]any{"event_id": w.EventID, "type": w.Type, "status": status}, nil
	case ActionExpireAttempts:
		var in struct {
			AsOf *time.Time `json:"as_of"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		at := s.now()
		if in.AsOf != nil {
			if !s.d.Config.Disposable() { // dev, test, or a disposable copy of the production stack (never the alpha, never live)
				return nil, apperr.BadRequest("as_of_not_allowed", "as_of is for development and tests only")
			}
			at = in.AsOf.UTC()
		}
		n, err := s.expireDueAt(ctx, tid, at)
		if err != nil {
			return nil, err
		}
		return map[string]any{"expired": n}, nil
	case ActionSyncConnect:
		return s.RefreshStripe(ctx, tid)
	case ActionSetProviderOverride:
		var in struct {
			Providers *[]string `json:"providers"`
			Reason    string    `json:"reason"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		if in.Providers == nil {
			return nil, apperr.Invalid("providers required", apperr.Field("providers", "required", "list the providers the workspace keeps ([] for none)"))
		}
		return s.SetProviderOverride(ctx, tid, *in.Providers, in.Reason, actorOf(ctx))
	case ActionClearProviderOverride:
		var in struct {
			Reason string `json:"reason"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.ClearProviderOverride(ctx, tid, in.Reason)
	case ActionResolveReview:
		var in struct {
			AttemptID uuid.UUID `json:"attempt_id"`
			Reason    string    `json:"reason"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		if in.AttemptID == uuid.Nil {
			return nil, apperr.Invalid("attempt_id required", apperr.Field("attempt_id", "required", "the attempt held for review"))
		}
		return s.resolveReview(ctx, tid, in.AttemptID, in.Reason)
	case ActionSyncSettlements:
		var in struct {
			Since *time.Time `json:"since"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		n, err := s.syncSettlements(ctx, tid, "", in.Since)
		if err != nil {
			return nil, err
		}
		return map[string]any{"recorded": n}, nil
	}
	return nil, apperr.NotFound("action", call.Key)
}

// --- health -------------------------------------------------------------------------------------------------------------

// Health implements module.HealthChecker.
func (m *Module) Health(ctx context.Context) module.Health {
	s := m.svc
	details := map[string]any{"integrations_mode": map[bool]string{true: "simulator", false: "live"}[s.d.Integr.Simulated()]}
	if err := s.d.DB.Ping(ctx); err != nil {
		details["error"] = err.Error()
		return module.Health{Status: module.HealthDown, Details: details}
	}
	status := module.HealthOK
	details["workspace_port"] = ports.Has[contracts.Workspace](s.d.Ports)
	if !ports.Has[contracts.Workspace](s.d.Ports) {
		status = module.HealthDegraded
	}
	details["orders_port"] = ports.Has[contracts.Orders](s.d.Ports)
	if p, err := s.platformStripe(ctx); err == nil {
		details["platform_stripe_configured"] = p.Configured()
		details["platform_stripe_mode"] = p.Mode
	}
	if cfg, err := s.settings(ctx, uuid.Nil); err == nil {
		if local := s.unreachableURLs(cfg); len(local) > 0 { // shoppers' returns and merchants' onboarding lead nowhere
			details["unreachable_urls"] = local
			status = module.HealthDegraded
		}
	}
	details["live_mode_allowed"] = s.d.Flags.Enabled(ctx, uuid.Nil, FlagLiveMode)
	details["bd_card_contingency"] = s.d.Flags.Enabled(ctx, uuid.Nil, FlagBDCardContingency) // global layer (per-workspace overrides in ops flags)
	killed := []string{}
	for _, p := range knownProviders() {
		if !s.d.Flags.Enabled(ctx, uuid.Nil, providerFlag(p)) {
			killed = append(killed, p)
		}
	}
	details["providers_killed"] = killed
	if h, err := s.healthCounts(ctx); err == nil {
		details["counts"] = h
		if h.OverdueAttempts > 0 || h.ReviewAttempts > 0 || h.FailedWebhooks > 0 {
			status = module.HealthDegraded
		}
	} else {
		details["counts_error"] = apperr.From(err).Code
	}
	return module.Health{Status: status, Details: details}
}
