// Package billing is Flow A of ADR-0021: a merchant (tenant) pays Owletly for its subscription. The rail follows
// the tenant's country pack (internal/platform/countrypack via contracts.Workspace): Bangladeshi tenants pay a
// BDT invoice by bKash into the team's bKash merchant account with Owletly-run dunning (owletly_managed); other tenants
// pay through Stripe Billing on the team's Stripe account (provider_managed). Legal entity names appear only as
// the invoice issuer / settlement account (contracts.SubscriptionSummary.LegalIssuer), never as branding.
//
// billing owns:
//   - contracts.Billing (internal/contracts/billing.go): subscription summary and entitlements;
//   - the plan catalog (global settings), subscriptions, platform invoices (gapless numbers per rail), dunning,
//     owner notifications and entitlements;
//   - the tenant API /v1/billing, the public pay and return links /public/v1/billing/{pay,return}/{token}, and
//     the provider webhook ingress /hooks/billing/{stripe,bkash,simulator};
//   - the mapping of subscription state onto platform.tenants plan / status: non-payment ends in the existing
//     tenant_suspended path (Deps.Platform.Tenancy, platform tier), never in an ad-hoc check.
//
// It uses the `payment` integration kind (owned by payments) with the team's PLATFORM credentials (global,
// secret, ops-managed settings), never a merchant's.
//
// Layout: module.go (manifest, init, health) · settings.go (catalog, credentials, schema) · domain.go (types,
// rail selection, dunning state machine, banner) · store.go (SQL) · token.go (signed public links) ·
// service.go (collaborators, platform-transaction transitions, trial start) · lifecycle.go (checkout, change
// plan, cancel, resume, portal, views) · invoices.go (issue, pay, pull-to-verify, apply payment) · mirror.go
// (Stripe mirroring) · sweep.go (trial end, renewal, dunning, suspension) · webhooks.go (hooks and public
// links) · actions.go (ops actions) · port.go (contracts.Billing) · http.go · events.go · seed.go.
// Module doc: kb/architecture/modules/billing.md.
package billing

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// ModuleID is the module id (schema, URL prefix, event and permission namespace).
const ModuleID = "billing"

// Module is the billing module.
type Module struct {
	svc *service
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

// Manifest implements module.Module. Product "platform": billing is part of the parent owletly family (ink word,
// orange dot) and, as platform tier, always on and exempt from tenant enablement.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "owletly",
		Name:      "Owletly · Billing",
		Tagline:   "Your Owletly plan, subscription and invoices",
		Color:     "#0E2E32",
		Version:   "0.4.1",
		Tier:      module.TierPlatform,
		DependsOn: []string{"identity"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "See the workspace's Owletly plan, invoices and billing notices (owner, admin, accountant)"},
			{Key: PermManage, Description: "Buy, change or cancel the Owletly plan and pay Owletly invoices (owner only)"},
		},
		Settings: settingsSpec(),
		Flags: append([]module.FlagSpec{
			{Key: FlagSuspendOnNonpayment, Default: true,
				Description: "Suspend a workspace when its invoice is still unpaid after the dunning reminders and grace_days (tenant_suspended). Off: dunning stops at grace."},
			{Key: FlagEnforceEntitlements, Default: false,
				Description: "Make the plan's modules the workspace's enabled modules on every plan change (identity, ops and billing are never disabled). Off: plans are advisory."},
			{Key: FlagLiveMode, Default: false,
				Description: "Allow live payment credentials for Owletly's own subscriptions (with settings mode=live). Only after the ADR-0021 counsel items and the sandbox run for that rail are closed."},
			{Key: FlagProviderBkash, Default: true,
				Description: "Kill switch: Bangladeshi workspaces may pay Owletly invoices by bKash (Lumetrix's bKash merchant account, D-1675). Off (per workspace or globally): bKash is not offered; payments already opened still finish."},
			{Key: FlagProviderNagad, Default: true,
				Description: "Kill switch: Bangladeshi workspaces may pay Owletly invoices by Nagad (Lumetrix's Nagad merchant account, D-1675; ready once credentials.nagad is complete or in simulator mode). Off: Nagad is not offered; payments already opened still finish."},
			{Key: FlagAutoRefund, Default: true,
				Description: "Kill switch: refund money paid twice (a duplicate card subscription, a wallet payment on an invoice already closed) to the paying card or wallet automatically (P2-09). Off (per workspace or globally): refunds wait for an operator (billing.resolve_refund)."},
			{Key: FlagBDCardContingency, Default: false,
				Description: "Bangladesh card contingency, subscription side (D-585 / D-586): on (globally or per workspace) = Bangladeshi workspaces may also pay their Owletly subscription by Visa / Mastercard through Stripe Billing on the team's Stripe account; the subscription then moves to the card rail (issuer and holder Lumetrix, USD, international invoice sequence, GST export only with evidence, else held for review) until it ends. Use when bKash or Nagad rejects Owletly. Off = dormant: Bangladeshi workspaces never see the card; running card subscriptions continue. Live mode: refused unless setting bd_card_contingency_counsel_cleared is true. " + CounselWarning},
		}, tokenFlagSpecs()...),
		Actions:      actionSpecs(),
		Publishes:    publishedEvents(),
		Consumes:     []string{eventTenantCreated, eventShieldAssessed, eventLiveStarted},
		Integrations: []string{"payment.bkash", "payment.nagad", "payment.stripe"},
		Metrics: []string{"billing_invoices_issued_total", "billing_invoices_paid_total", "billing_payments_failed_total",
			"billing_webhooks_total", "billing_subscription_transitions_total", "billing_subscriptions", "billing_mrr_minor",
			"billing_tokens_metered_total"},
	}
}

// Migrations implements module.Module.
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the service, provides contracts.Billing and registers the sweep.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.svc = newService(d)
	ports.ProvideAs[contracts.Billing](d.Ports, ModuleID, port{s: m.svc})
	d.Jobs.Register(JobSweep, m.svc.runSweepJob, jobs.WithMaxAttempts(3), jobs.WithTimeout(5*time.Minute))
	d.Jobs.Register(JobTenant, m.svc.runTenantJob, jobs.WithMaxAttempts(8), jobs.WithTimeout(2*time.Minute))
	d.Jobs.Every(JobSweep, SweepInterval)
	d.Jobs.Register(JobRefund, m.svc.runRefundJob, jobs.WithMaxAttempts(6), jobs.WithTimeout(time.Minute))
	d.Jobs.Register(JobDocument, m.svc.runDocumentJob, jobs.WithMaxAttempts(5), jobs.WithTimeout(time.Minute)) // mushak.go (E13)
	d.Jobs.Register(JobFXFetch, m.svc.runFXFetchJob, jobs.WithMaxAttempts(3), jobs.WithTimeout(2*time.Minute))
	d.Jobs.Every(JobFXFetch, FXFetchInterval)
	d.Jobs.Register(JobVDSAlerts, m.svc.runVDSAlerts, jobs.WithMaxAttempts(3), jobs.WithTimeout(5*time.Minute)) // withholding.go (P2-07)
	d.Jobs.Every(JobVDSAlerts, 6*time.Hour)
	d.Jobs.Register(JobUsage, m.svc.runUsageJob, jobs.WithMaxAttempts(3), jobs.WithTimeout(10*time.Minute)) // usage.go (P2-14: warn first)
	d.Jobs.Every(JobUsage, UsageInterval)
	// action tokens (ADR-0027): the optional metering port and its jobs (tokens*.go)
	ports.ProvideAs[contracts.Tokens](d.Ports, ModuleID, tokensPort{s: m.svc})
	d.Jobs.Register(JobTokensGrant, m.svc.runTokensGrantJob, jobs.WithMaxAttempts(3), jobs.WithTimeout(10*time.Minute))
	d.Jobs.Every(JobTokensGrant, TokensInterval)
	d.Jobs.Register(JobTokensExpire, m.svc.runTokensExpireJob, jobs.WithMaxAttempts(3), jobs.WithTimeout(10*time.Minute))
	d.Jobs.Every(JobTokensExpire, TokensInterval)
	d.Jobs.Register(JobTokensLow, m.svc.runTokensLowJob, jobs.WithMaxAttempts(3), jobs.WithTimeout(10*time.Minute))
	d.Jobs.Every(JobTokensLow, TokensInterval)
	d.Jobs.Register(JobTokensSweep, m.svc.runTokensSweepJob, jobs.WithMaxAttempts(3), jobs.WithTimeout(5*time.Minute))
	d.Jobs.Every(JobTokensSweep, TokensSweepEvery)
	d.Jobs.Register(JobTokensRetry, m.svc.runTokensRetry, jobs.WithMaxAttempts(10), jobs.WithTimeout(time.Minute))
	return nil
}

// Routes implements module.Router (/v1/billing).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// PublicRoutes implements module.PublicRouter (/public/v1/billing).
func (m *Module) PublicRoutes(r chi.Router) { m.publicRoutes(r) }

// Hooks implements module.HookRouter (/hooks/billing).
func (m *Module) Hooks(r chi.Router) { m.hooks(r) }

// Subscriptions implements module.Subscriber: a new workspace starts its trial.
func (m *Module) Subscriptions() []events.Subscription {
	return []events.Subscription{{Name: "on_tenant_created", Types: []string{eventTenantCreated},
		Handler: func(ctx context.Context, e events.Event) error {
			if e.TenantID == uuid.Nil {
				return events.Permanent(errNoTenant)
			}
			_, err := m.svc.start(ctx, e.TenantID, "tenant_created")
			return err
		}},
		// action tokens (ADR-0027): a full Shield check is metered after the fact (tokens_jobs.go)
		{Name: "meter_shield_check", Types: []string{eventShieldAssessed}, Handler: m.svc.onShieldAssessed},
		{Name: "meter_live_session", Types: []string{eventLiveStarted}, Handler: m.svc.onLiveStarted}}
}

var errNoTenant = errors.New("billing: identity.tenant.created without a tenant")

// Health implements module.HealthChecker: database, the workspace port, valid settings, provider
// configuration (in live integration mode), and the subscription counts and MRR per currency (also exported as
// the billing_subscriptions and billing_mrr_minor gauges).
func (m *Module) Health(ctx context.Context) module.Health {
	s := m.svc
	details := map[string]any{}
	if err := s.d.DB.Ping(ctx); err != nil {
		details["error"] = err.Error()
		return module.Health{Status: module.HealthDown, Details: details}
	}
	status := module.HealthOK
	degrade := func(k string, v any) {
		details[k] = v
		status = module.HealthDegraded
	}
	details["workspace_port"] = ports.Has[contracts.Workspace](s.d.Ports)
	if !ports.Has[contracts.Workspace](s.d.Ports) {
		status = module.HealthDegraded
	}
	cfg, err := s.settings(ctx)
	if err != nil {
		degrade("settings_error", err.Error())
	} else {
		simulated := s.d.Integr.Simulated()
		details["integrations"] = map[bool]string{true: "simulator", false: "live"}[simulated]
		details["mode"] = cfg.Mode
		details["live_mode_flag"] = s.live(ctx)
		details["bkash_configured"] = cfg.credentialsComplete(payment.NameBkash)
		details["nagad_configured"] = cfg.credentialsComplete(payment.NameNagad)
		pay := map[string]any{}
		for _, n := range railProviders(countrypack.RailBkash) {
			pay[n] = map[string]any{"enabled": s.d.Flags.Enabled(ctx, uuid.Nil, providerFlag(n)), "ready": simulated || cfg.credentialsComplete(n),
				"holder": holderOf(countrypack.RailBkash)}
		}
		details["bd_pay_providers"] = pay // informational: one unconfigured BD wallet never degrades health
		details["stripe_configured"] = cfg.Stripe.SecretKey != ""
		details["stripe_webhook_configured"] = cfg.Stripe.WebhookSecret != ""
		// degraded when a rail cannot collect at all: Stripe incomplete, or neither Bangladeshi wallet configured
		bdReady := cfg.credentialsComplete(payment.NameBkash) || cfg.credentialsComplete(payment.NameNagad)
		if !simulated && (cfg.Stripe.SecretKey == "" || cfg.Stripe.WebhookSecret == "" || !bdReady) {
			status = module.HealthDegraded
		}
		// P3-13 (D-1098): an early warning as soon as EITHER switched-on wallet lacks credentials (wallet_readiness.go)
		if missing := walletsMissingCredentials(cfg, func(n string) bool { return s.d.Flags.Enabled(ctx, uuid.Nil, providerFlag(n)) }); !simulated && len(missing) > 0 {
			degrade("bd_wallets_missing_credentials", missing)
		}
		if local := s.unreachableURLs(cfg); len(local) > 0 { // pay links and returns lead nowhere
			degrade("unreachable_urls", local)
		}
		if stale := s.staleConsoleURLs(cfg); len(stale) > 0 { // a value set by hand before the console moved
			degrade("stale_console_urls", stale)
		}
		details["tax_setup_warnings"] = taxSetupWarnings(cfg) // informational: never degrades health
		_, pricingWarnings := cfg.Pricing.validate(nil)
		perr := cfg.pricingErr()
		details["tokens"] = map[string]any{"mode": cfg.Tokens.Mode, "metering_switch": s.d.Flags.Enabled(ctx, uuid.Nil, FlagTokensMetering),
			"catalog_status": cfg.Pricing.Status, "catalog_valid": perr == nil, "catalog_warnings": pricingWarnings}
		if perr != nil { // token features answer 503 (metering fails open); v1 billing is unaffected
			degrade("pricing_invalid", perr.Error())
		}
		g := s.cardGate(ctx, cfg)
		details["bd_card_contingency"] = map[string]any{ // informational: the dormant contingency never degrades health
			"switch_global": s.d.Flags.Enabled(ctx, uuid.Nil, FlagBDCardContingency), "currency": cfg.cardCurrency(),
			"live": g.Live, "counsel_cleared": g.CounselCleared, "blocked_by_counsel": g.Blocked}
	}
	counts, mrr, err := s.stats(ctx)
	if err != nil {
		degrade("stats_error", err.Error())
	} else {
		details["subscriptions"], details["mrr_minor"] = counts, mrr
	}
	s.sweepMu.Lock()
	if !s.lastSweep.At.IsZero() {
		details["last_sweep"] = s.lastSweep
	}
	s.sweepMu.Unlock()
	return module.Health{Status: status, Details: details}
}

// stats counts subscriptions by status and sums MRR per currency (paid-up and dunning subscriptions; trials
// and free plans are 0). Ops-facing cross-tenant read (platform read transaction).
func (s *service) stats(ctx context.Context) (map[string]int, map[string]int64, error) {
	counts := map[string]int{StatusTrialing: 0, StatusActive: 0, StatusPastDue: 0, StatusGrace: 0, StatusSuspended: 0, StatusCancelled: 0}
	mrr := map[string]int64{}
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT status, count(*) FROM billing.subscriptions GROUP BY status`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var st string
			var n int
			if err := rows.Scan(&st, &n); err != nil {
				rows.Close()
				return err
			}
			counts[st] = n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT currency, "interval", coalesce(sum(amount_minor), 0) FROM billing.subscriptions
			WHERE status IN ('active', 'past_due', 'grace') AND amount_minor > 0 GROUP BY currency, "interval"`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var cur, interval string
			var sum int64
			if err := rows.Scan(&cur, &interval, &sum); err != nil {
				return err
			}
			mrr[cur] += monthlyMinor(sum, interval)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, nil, err
	}
	if s.met.subs != nil {
		for st, n := range counts {
			s.met.subs.WithLabelValues(st).Set(float64(n))
		}
		for cur, v := range mrr {
			s.met.mrr.WithLabelValues(cur).Set(float64(v))
		}
	}
	return counts, mrr, nil
}
