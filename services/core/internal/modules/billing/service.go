package billing

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
	"github.com/patihash/owletly/core/internal/platform/telemetry"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

// resolver builds a payment provider from a name and the PLATFORM credentials (default: the integration hub,
// which returns the provider's simulator unless OWLETLY_INTEGRATIONS_MODE=live). Tests replace it to exercise the
// real Stripe adapter against an httptest fake.
type resolver func(name string, creds map[string]string) (payment.Provider, error)

type service struct {
	d       *module.Deps
	st      store
	resolve resolver
	met     metrics
	// integrationsLive reports live integrations (OWLETLY_INTEGRATIONS_MODE=live): one of the three conditions of the
	// card contingency's counsel gate (contingency.go). Tests replace it to exercise the live-mode refusal.
	integrationsLive func() bool
	// fxSrc replaces the month-end rate sources in tests (fxfetch.go); nil = by settings and integration mode.
	fxSrc fxSource

	sweepMu   sync.Mutex
	lastSweep sweepReport

	// tiersKnown caches the workspaces whose v2 tiers exist (they are never all removed): the metering path then skips
	// the check (tokens_tiers.go).
	tiersKnown sync.Map // uuid.UUID → struct{}
}

type metrics struct {
	issued      *prometheus.CounterVec // rail, kind
	paid        *prometheus.CounterVec // rail
	failed      *prometheus.CounterVec // rail
	webhooks    *prometheus.CounterVec // provider, outcome
	transitions *prometheus.CounterVec // to
	subs        *prometheus.GaugeVec   // status
	mrr         *prometheus.GaugeVec   // currency
	tokens      *prometheus.CounterVec // action, outcome (action tokens, ADR-0027)
}

func newService(d *module.Deps) *service {
	s := &service{d: d}
	s.resolve = func(name string, creds map[string]string) (payment.Provider, error) {
		return d.Integr.Payment(name, creds)
	}
	s.integrationsLive = func() bool { return !d.Integr.Simulated() }
	if d.Metrics != nil {
		s.met = metrics{
			issued:      d.Metrics.Counter(ModuleID, "invoices_issued_total", "Platform invoices issued", "rail", "kind"),
			paid:        d.Metrics.Counter(ModuleID, "invoices_paid_total", "Platform invoices paid", "rail"),
			failed:      d.Metrics.Counter(ModuleID, "payments_failed_total", "Failed subscription payments", "rail"),
			webhooks:    d.Metrics.Counter(ModuleID, "webhooks_total", "Provider webhooks by outcome", "provider", "outcome"),
			transitions: d.Metrics.Counter(ModuleID, "subscription_transitions_total", "Subscription status transitions", "to"),
			subs:        d.Metrics.Gauge(ModuleID, "subscriptions", "Subscriptions by status (refreshed by health)", "status"),
			mrr:         d.Metrics.Gauge(ModuleID, "mrr_minor", "Monthly recurring revenue in minor units by currency (refreshed by health)", "currency"),
			tokens:      d.Metrics.Counter(ModuleID, "tokens_metered_total", "Metered action-token calls by action and outcome", "action", "outcome"),
		}
	}
	return s
}

var inc = telemetry.Inc

func (s *service) now() time.Time { return s.d.Clock.Now() }

// --- collaborators -----------------------------------------------------------------------------------------------

func (s *service) workspace() (contracts.Workspace, error) {
	ws, err := ports.Get[contracts.Workspace](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("workspace_unavailable", "the workspace directory (identity) is not available")
	}
	return ws, nil
}

func (s *service) profile(ctx context.Context, tenantID uuid.UUID) (contracts.WorkspaceProfile, error) {
	ws, err := s.workspace()
	if err != nil {
		return contracts.WorkspaceProfile{}, err
	}
	return ws.Profile(ctx, tenantID)
}

// ownerIDs lists the workspace owners to notify (best effort: a lookup failure notifies nobody by id, the
// notification is still stored for the console).
func (s *service) ownerIDs(ctx context.Context, tenantID uuid.UUID) []uuid.UUID {
	ws, err := s.workspace()
	if err != nil {
		return []uuid.UUID{}
	}
	owners, err := ws.Owners(ctx, tenantID)
	if err != nil {
		s.d.Log.Warn("billing: owners lookup failed", "tenant_id", tenantID, "err", err)
		return []uuid.UUID{}
	}
	out := make([]uuid.UUID, 0, len(owners))
	for _, o := range owners {
		out = append(out, o.ID)
	}
	return out
}

// live reports whether flag billing.live_mode is on (global).
func (s *service) live(ctx context.Context) bool {
	return s.d.Flags.Enabled(ctx, uuid.Nil, FlagLiveMode)
}

// provider resolves the rail's provider with the team's platform credentials.
func (s *service) provider(ctx context.Context, cfg Settings, rail string) (payment.Provider, error) {
	return s.resolve(rail, cfg.credentials(rail, s.live(ctx)))
}

// --- reads -------------------------------------------------------------------------------------------------------

// read loads the tenant's subscription in a tenant read transaction (404 when it has none).
func (s *service) read(ctx context.Context, tenantID uuid.UUID) (Subscription, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Subscription, error) {
		return s.st.subscription(ctx, tx, tenantID, false)
	})
}

func (s *service) readInvoice(ctx context.Context, tenantID, id uuid.UUID) (Invoice, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Invoice, error) {
		return s.st.invoice(ctx, tx, tenantID, id, false)
	})
}

// --- transitions (one platform transaction) ------------------------------------------------------------------------

// txn is one subscription transition. Subscription changes commit in ONE platform transaction together with
// what they imply for platform.tenants (plan label, suspended/active status — the existing tenant_suspended
// path) and platform.tenant_modules (entitlements, when enforced), plus the outbox events, audit records,
// dunning events and notifications. Every billing statement still filters on tenant_id.
type txn struct {
	s       *service
	ctx     context.Context
	tx      pgx.Tx
	tid     uuid.UUID
	now     time.Time
	cfg     Settings
	enforce bool
	owners  []uuid.UUID
	after   []func(context.Context)
	// tax inputs read before the transaction (other connections); their errors surface only when an invoice is
	// issued, so a transition that issues none never depends on them.
	customer    contracts.WorkspaceProfile
	customerErr error
	taxReg      *taxpack.Registry
	taxRegErr   error
}

// transition runs fn in one platform transaction. Flags, owners, the workspace profile (country) and the tax
// registry are read BEFORE the transaction opens (they use other connections).
func (s *service) transition(ctx context.Context, tenantID uuid.UUID, cfg Settings, fn func(t *txn) error) error {
	t := &txn{s: s, tid: tenantID, now: s.clock(ctx), cfg: cfg,
		enforce: s.d.Flags.Enabled(ctx, tenantID, FlagEnforceEntitlements), owners: s.ownerIDs(ctx, tenantID)}
	t.customer, t.customerErr = s.profile(ctx, tenantID)
	t.taxReg, t.taxRegErr = s.taxRegistry(ctx)
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		t.ctx, t.tx, t.after = ctx, tx, nil
		return fn(t)
	})
	if err != nil {
		return err
	}
	if s.d.Platform != nil && s.d.Platform.Tenancy != nil {
		s.d.Platform.Tenancy.Invalidate()
	}
	for _, f := range t.after {
		f(context.WithoutCancel(ctx))
	}
	return nil
}

// sub loads the tenant's subscription FOR UPDATE.
func (t *txn) sub() (Subscription, error) { return t.s.st.subscription(t.ctx, t.tx, t.tid, true) }

// modularSub is sub, or errNotModular when the subscription is no longer an active modular one (it changed meanwhile).
func (t *txn) modularSub() (Subscription, error) {
	prev, err := t.sub()
	if err == nil && (!prev.modular() || prev.Status != StatusActive) {
		return prev, errNotModular
	}
	return prev, err
}

// save writes next (read FOR UPDATE as prev) and applies its consequences to the tenant.
func (t *txn) save(prev, next Subscription) (Subscription, error) {
	out, err := t.s.st.updateSubscription(t.ctx, t.tx, next, t.now)
	if err != nil {
		return Subscription{}, err
	}
	if err := t.syncTenant(&prev, out); err != nil {
		return Subscription{}, err
	}
	if prev.Status != out.Status {
		inc(t.s.met.transitions, out.Status)
	}
	if trialNoticeOutdated(prev, out) {
		if err := t.s.st.dismissKind(t.ctx, t.tx, t.tid, noticeTrialEnding, t.now); err != nil {
			return Subscription{}, err
		}
	}
	return out, nil
}

// trialNoticeOutdated reports whether a transition from prev to next makes the trial's "your trial ends soon, choose a
// plan" notice wrong (BUG-0989: notices were dismissed only by the owner, so it stayed after the plan was bought): the
// trial ended or was bought (a paid plan on a wallet, or a provider subscription adopted from a card checkout), its
// end date moved (an operator's extension; the reminder of the new date follows from the sweep), or the owner withdrew
// the cancellation the reminder may have confirmed ("as you asked, will not continue", BUG-0495; the billing page's
// banner keeps showing the trial's end). Scheduling the cancellation keeps it: choosing a plan still keeps every
// feature. save dismisses it in the same transaction.
func trialNoticeOutdated(prev, next Subscription) bool {
	if prev.Status != StatusTrialing {
		return false
	}
	switch {
	case next.Status != StatusTrialing:
		return true
	case prev.ProviderSubscriptionID == "" && next.ProviderSubscriptionID != "":
		return true
	case prev.CancelAtPeriodEnd && !next.CancelAtPeriodEnd:
		return true
	case (prev.TrialEnd == nil) != (next.TrialEnd == nil):
		return true
	}
	return prev.TrialEnd != nil && !prev.TrialEnd.Equal(*next.TrialEnd)
}

// syncTenant maps the subscription onto platform.tenants: the plan label always follows the plan; a billing
// suspension sets status suspended; ending a billing suspension sets it active again (only a tenant that is
// suspended — an archived tenant or one an operator suspended for another reason is never reactivated here).
func (t *txn) syncTenant(prev *Subscription, next Subscription) error {
	if t.s.d.Platform == nil || t.s.d.Platform.Tenancy == nil {
		return nil
	}
	ten := t.s.d.Platform.Tenancy
	plan := next.PlanCode
	before, _, err := ten.UpdateTenantTx(t.ctx, t.tx, t.tid, tenancy.TenantPatch{Plan: &plan})
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	switch {
	case next.Status == StatusSuspended && next.SuspendedByBilling && before.Status == tenancy.StatusActive:
		st := tenancy.StatusSuspended
		if _, _, err := ten.UpdateTenantTx(t.ctx, t.tx, t.tid, tenancy.TenantPatch{Status: &st}); err != nil {
			return err
		}
	case prev != nil && prev.Status == StatusSuspended && prev.SuspendedByBilling && next.Status != StatusSuspended &&
		before.Status == tenancy.StatusSuspended:
		st := tenancy.StatusActive
		if _, _, err := ten.UpdateTenantTx(t.ctx, t.tx, t.tid, tenancy.TenantPatch{Status: &st}); err != nil {
			return err
		}
	}
	if t.enforce && (prev == nil || prev.PlanCode != next.PlanCode) {
		return t.applyModules(next)
	}
	return nil
}

// event publishes an outbox event inside the transition.
func (t *txn) event(typ, subject string, data any) error {
	return t.s.publish(t.ctx, t.tx, t.tid, typ, subject, data)
}

// audit records an audit entry inside the transition (actor from ctx; system when none).
func (t *txn) audit(action, resource, id string, before, after any) error {
	tid := t.tid
	return t.s.d.Audit.Record(t.ctx, t.tx, audit.Entry{TenantID: &tid, Action: action, Resource: resource, ResourceID: id,
		Before: before, After: after})
}

// notify stores an owner notification (once per dedupe key).
func (t *txn) notify(kind, severity, title, body string, invoiceID *uuid.UUID, dedupe string) error {
	_, err := t.s.st.insertNotification(t.ctx, t.tx, t.tid, Notification{ID: ids.New(), Kind: kind, Severity: severity,
		Title: title, Body: body, InvoiceID: invoiceID, Recipients: t.owners, CreatedAt: t.now, dedupe: dedupe})
	return err
}

// dunning records a dunning event once per dedupe key and reports whether it was new.
func (t *txn) dunning(sub Subscription, invoiceID *uuid.UUID, kind string, step int, details map[string]any, dedupe string) (bool, error) {
	return t.s.st.recordDunning(t.ctx, t.tx, t.tid, DunningEvent{SubscriptionID: sub.ID, InvoiceID: invoiceID, Kind: kind,
		Step: step, Details: details, OccurredAt: t.now}, dedupe)
}

// later runs f after the transaction commits (provider calls must never run inside a transaction: the payment
// simulator delivers webhooks synchronously into this process).
func (t *txn) later(f func(context.Context)) { t.after = append(t.after, f) }

// --- start (trial) -----------------------------------------------------------------------------------------------

func isUniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

// ensure returns the tenant's subscription, starting the trial when it has none yet (a workspace created
// before billing existed, or whose identity.tenant.created event has not been consumed yet).
func (s *service) ensure(ctx context.Context, tenantID uuid.UUID) (Subscription, error) {
	sub, err := s.read(ctx, tenantID)
	if err == nil || !apperr.IsNotFound(err) {
		return sub, err
	}
	return s.start(ctx, tenantID, "trial")
}

// start creates the tenant's subscription: the trial plan for the trial length when the plan is priced in
// the tenant's billing currency, else the free plan. Idempotent (an existing subscription is returned).
func (s *service) start(ctx context.Context, tenantID uuid.UUID, reason string) (Subscription, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return Subscription{}, err
	}
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return Subscription{}, err
	}
	rail, currency := railFor(prof.Pack)
	p, err := s.provider(ctx, cfg, rail)
	if err != nil {
		return Subscription{}, err
	}
	now := s.now()
	sub := Subscription{ID: ids.New(), TenantID: tenantID, Rail: rail, Collection: collectionFor(p.Capabilities()),
		Currency: currency, CreatedAt: now, UpdatedAt: now, Version: 1}
	plan, _ := cfg.plan(cfg.TrialPlan)
	price, priced := plan.price(currency)
	if days := cfg.trialDays(plan); priced && days > 0 {
		end := now.AddDate(0, 0, days)
		sub.PlanCode, sub.Status, sub.AmountMinor, sub.Interval = plan.Code, StatusTrialing, price.AmountMinor, price.Interval
		sub.CurrentPeriodStart, sub.CurrentPeriodEnd, sub.TrialEnd = now, end, &end
	} else {
		free, _ := cfg.plan(cfg.FreePlan)
		fp, _ := free.price(currency)
		sub.PlanCode, sub.Status, sub.AmountMinor, sub.Interval = free.Code, StatusActive, 0, orStr(fp.Interval, IntervalMonth)
		sub.CurrentPeriodStart, sub.CurrentPeriodEnd = now, addInterval(now, sub.Interval)
	}
	err = s.transition(ctx, tenantID, cfg, func(t *txn) error {
		if err := s.st.insertSubscription(t.ctx, t.tx, sub); err != nil {
			return err
		}
		if err := t.syncTenant(nil, sub); err != nil {
			return err
		}
		if err := t.event(EventSubscriptionStarted, sub.ID.String(), subEvent(sub, nil, reason)); err != nil {
			return err
		}
		inc(s.met.transitions, sub.Status)
		return t.audit("billing.subscription.started", "billing.subscription", sub.ID.String(), nil, sub)
	})
	if isUniqueViolation(err) {
		return s.read(ctx, tenantID)
	}
	if err != nil {
		return Subscription{}, err
	}
	return sub, nil
}

func orStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func isNotFound(err error) bool { return apperr.IsNotFound(err) }
