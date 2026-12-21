package billing

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
)

func objectSchema(required []any, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

var uuidProp = map[string]any{"type": "string", "format": "uuid"}

func actionSpecs() []module.ActionSpec {
	return append(append(append(baseActionSpecs(), moduleActionSpecs()...), withholdingActionSpecs()...), tokenActionSpecs()...)
}

func baseActionSpecs() []module.ActionSpec {
	return []module.ActionSpec{
		{Key: ActionSetPlan, Title: "Set plan", Scope: module.ScopeTenant,
			Description: "Puts the workspace on a plan now, without payment (comp, migration, support). A new period starts today; a running trial ends. Refused while an invoice is unpaid (settle it first) and for a card subscription managed by Stripe (change it there, then sync).",
			InputSchema: objectSchema([]any{"plan_code"}, map[string]any{
				"plan_code": map[string]any{"type": "string", "pattern": planCodeRe.String()},
				"reason":    map[string]any{"type": "string", "maxLength": 300},
			})},
		{Key: ActionExtendTrial, Title: "Extend trial", Scope: module.ScopeTenant,
			Description: "Adds days to a running Owletly trial (not to a trial held by Stripe).",
			InputSchema: objectSchema([]any{"days"}, map[string]any{
				"days":   map[string]any{"type": "integer", "minimum": 1, "maximum": 90},
				"reason": map[string]any{"type": "string", "maxLength": 300},
			})},
		{Key: ActionMarkInvoicePaid, Title: "Mark invoice paid", Scope: module.ScopeTenant, Dangerous: true,
			Description: "Manual reconciliation: records an open invoice as paid with your reference (e.g. a bKash or Nagad transaction id checked in the merchant portal, a bank transfer) and the settlement account it landed in. Applies it like a payment: the plan starts, dunning ends, a billing suspension is lifted. Audited.",
			InputSchema: objectSchema([]any{"invoice_id", "reference"}, map[string]any{
				"invoice_id": uuidProp,
				"reference":  map[string]any{"type": "string", "minLength": 3, "maxLength": 120},
				"account": map[string]any{"type": "string", "enum": []any{payment.NameBkash, payment.NameNagad, payment.NameStripe},
					"description": "Settlement account the money was checked in (Bangladeshi invoices: bkash or nagad, both held by patiHash). Default: the invoice's account."},
			})},
		{Key: ActionVoidInvoice, Title: "Void invoice", Scope: module.ScopeTenant, Dangerous: true,
			Description: "Voids an open invoice (its number stays used). Voiding the unpaid renewal ends dunning and lifts a billing suspension: the debt is forgiven.",
			InputSchema: objectSchema([]any{"invoice_id", "reason"}, map[string]any{
				"invoice_id": uuidProp,
				"reason":     map[string]any{"type": "string", "minLength": 3, "maxLength": 300},
			})},
		{Key: ActionRunDunning, Title: "Run billing sweep now", Scope: module.ScopeGlobal,
			Description: "Runs the trial / renewal / dunning / suspension sweep now for every workspace that needs it (it also runs hourly), or only for tenant_id. as_of simulates another time: refused in production except on a disposable copy of the production stack (a rehearsal on a reserved test domain, never the alpha, never live).",
			InputSchema: objectSchema(nil, map[string]any{
				"as_of":     map[string]any{"type": "string", "format": "date-time", "description": "Dev/test only."},
				"tenant_id": map[string]any{"type": "string", "format": "uuid", "description": "Only this workspace (default: every workspace that needs a step)."},
			})},
		{Key: ActionSyncFromStripe, Title: "Sync from Stripe", Scope: module.ScopeTenant,
			Description: "Pulls the workspace's Stripe subscription and mirrors it (after a missed webhook or a change made in the Stripe dashboard). The latest card checkout, paid but never adopted (every webhook lost, the return link never opened), is pulled by its session first and adopted: a first card plan, a Bangladesh card contingency checkout, a new plan after a cancelled one, or a plan change (the replaced subscription is cancelled). Outcomes: mirrored | unchanged | active | pending | failed | ignored | duplicate | nothing_to_sync.",
			InputSchema: objectSchema(nil, map[string]any{})},
		{Key: ActionReactivate, Title: "Reactivate workspace", Scope: module.ScopeTenant,
			Description: "Lifts a billing suspension without payment: the workspace is active again and gets grace_days more before the sweep could suspend it again. The invoice stays open.",
			InputSchema: objectSchema(nil, map[string]any{
				"days":   map[string]any{"type": "integer", "minimum": 1, "maximum": 60, "description": "Grace before a new suspension (default grace_days)."},
				"reason": map[string]any{"type": "string", "maxLength": 300},
			})},
		{Key: ActionSetFXRate, Title: "Set FX rate", Scope: module.ScopeGlobal,
			Description: "Records (or corrects) the exchange rate of a currency pair on a date in the platform FX table: 1 from_currency = rate to_currency. The revenue report converts each currency into the reporting currency at the latest rate on or before its end date and lists the rates it used (a management view). Cite the source. Audited with before / after.",
			InputSchema: objectSchema([]any{"from_currency", "to_currency", "rate", "as_of", "source"}, map[string]any{
				"from_currency": map[string]any{"type": "string", "pattern": "^[A-Z]{3}$"},
				"to_currency":   map[string]any{"type": "string", "pattern": "^[A-Z]{3}$"},
				"rate":          map[string]any{"type": "string", "pattern": `^[0-9]+(\.[0-9]{1,8})?$`, "description": "Decimal, at most 8 decimals (e.g. 0.00817)."},
				"as_of":         map[string]any{"type": "string", "format": "date"},
				"source":        map[string]any{"type": "string", "minLength": 2, "maxLength": 200, "description": "Where the rate comes from (Bangladesh Bank reference rate, RBA, the bank statement, …)."},
				"note":          map[string]any{"type": "string", "maxLength": 500},
			})},
		{Key: ActionListFXRates, Title: "List FX rates", Scope: module.ScopeGlobal,
			Description: "Lists the platform FX table, newest date first (optionally for one currency).",
			InputSchema: objectSchema(nil, map[string]any{
				"currency": map[string]any{"type": "string", "pattern": "^[A-Z]{3}$"},
				"limit":    map[string]any{"type": "integer", "minimum": 1, "maximum": 500},
			})},
		{Key: ActionRecordRefund, Title: "Record refund (credit note)", Scope: module.ScopeTenant, Dangerous: true,
			Description: "Records a refund of a paid invoice made on the provider (bKash merchant portal, Stripe dashboard) or by bank transfer, as a credit note with its own gapless number (BD: Mushak-6.7 fields; tax effect pro rata to the invoice's VAT / GST). bKash refunds: within refund_window_days of the payment and at most max_partial_refunds per payment, unless off_platform (a bank transfer). Invoices paid net of VAT withheld at source are refunded off-platform with the adviser. Audited.",
			InputSchema: objectSchema([]any{"invoice_id", "amount_minor", "reference", "reason"}, map[string]any{
				"invoice_id":   uuidProp,
				"amount_minor": map[string]any{"type": "integer", "minimum": 1},
				"reference":    map[string]any{"type": "string", "minLength": 3, "maxLength": 160, "description": "The provider's refund id or the bank reference."},
				"reason":       map[string]any{"type": "string", "minLength": 3, "maxLength": 300, "description": "Nature of the adjustment (printed on the credit note)."},
				"off_platform": map[string]any{"type": "boolean", "description": "Refunded outside the rail (e.g. bank transfer after bKash's refund window)."},
			})},
		{Key: ActionRecordVDS, Title: "Record VDS certificate (Mushak-6.6)", Scope: module.ScopeTenant,
			Description: "Records the Mushak-6.6 certificate a Bangladeshi withholding entity issued for the VAT it withheld at source on an invoice (vds_status pending → received). The owner can also record it in the console.",
			InputSchema: objectSchema([]any{"invoice_id", "certificate_number", "certificate_date"}, map[string]any{
				"invoice_id":         uuidProp,
				"certificate_number": map[string]any{"type": "string", "minLength": 1, "maxLength": 80},
				"certificate_date":   map[string]any{"type": "string", "format": "date"},
			})},
		{Key: ActionReviewTaxProf, Title: "Review tax profile", Scope: module.ScopeTenant,
			Description: "Records an operator's review of the workspace's tax declarations: a consumer outside the issuer's country may then buy a paid plan, and a reviewed customer abroad without a business declaration is treated as an export when it declared no Australian establishment. clear=true removes the review. Audited.",
			InputSchema: objectSchema([]any{"note"}, map[string]any{
				"note":  map[string]any{"type": "string", "minLength": 3, "maxLength": 500, "description": "What was checked (evidence, adviser's answer)."},
				"clear": map[string]any{"type": "boolean"},
			})},
	}
}

// RunAction implements module.ActionRunner (the platform validated the input, enforced Confirm for dangerous
// actions and audits the call).
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	s := m.svc
	if call.Actor.Type != "" {
		ctx = audit.WithActor(ctx, call.Actor)
	}
	if out, ok, err := s.runModuleAction(ctx, call); ok {
		return out, err
	}
	if out, ok, err := s.runWithholdingAction(ctx, call); ok { // withholding.go (P2-07)
		return out, err
	}
	if out, ok, err := s.runTokenAction(ctx, call); ok { // tokens_actions.go (ADR-0027)
		return out, err
	}
	if call.Key == ActionRunDunning {
		var in struct {
			AsOf     *time.Time `json:"as_of"`
			TenantID *uuid.UUID `json:"tenant_id"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		if in.TenantID != nil {
			ctx = withOnlyTenant(ctx, *in.TenantID)
		}
		if in.AsOf != nil {
			if !s.d.Config.Disposable() { // dev, test, or a disposable copy of the production stack (never the alpha, never live)
				return nil, apperr.BadRequest("as_of_not_allowed", "as_of is for development and tests only")
			}
			ctx = withAsOf(ctx, in.AsOf.UTC())
		}
		return s.runDunning(ctx)
	}
	switch call.Key {
	case ActionSetFXRate:
		var in FXRateInput
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.setFXRate(ctx, in)
	case ActionListFXRates:
		var in struct {
			Currency string `json:"currency"`
			Limit    int    `json:"limit"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		rates, err := s.listFXRates(ctx, in.Currency, in.Limit)
		if err != nil {
			return nil, err
		}
		return map[string]any{"data": rates}, nil
	}
	if call.TenantID == nil {
		return nil, apperr.BadRequest("tenant_required", "this action runs per workspace; pass tenant_id")
	}
	tid := *call.TenantID
	cfg, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	switch call.Key {
	case ActionSetPlan:
		var in struct {
			PlanCode string `json:"plan_code"`
			Reason   string `json:"reason"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.setPlan(ctx, cfg, tid, in.PlanCode, in.Reason)
	case ActionExtendTrial:
		var in struct {
			Days int `json:"days"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.extendTrial(ctx, cfg, tid, in.Days)
	case ActionMarkInvoicePaid:
		var in struct {
			InvoiceID uuid.UUID `json:"invoice_id"`
			Reference string    `json:"reference"`
			// Account is the settlement account the money was checked in (bkash | nagad | stripe; "" = the
			// invoice's account): the revenue report counts the payment there.
			Account string `json:"account"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		inv, err := s.readInvoice(ctx, tid, in.InvoiceID)
		if err != nil {
			return nil, err
		}
		if inv.Status != InvoiceOpen {
			return nil, apperr.Conflict("invoice_not_open", "invoice "+inv.Number+" is "+inv.Status)
		}
		account := strings.ToLower(strings.TrimSpace(in.Account))
		if account != "" && !slices.Contains(railProviders(inv.Rail), account) {
			return nil, apperr.Invalid("invalid account", apperr.Field("account", "invalid",
				"invoice "+inv.Number+" is collected into "+strings.Join(railProviders(inv.Rail), " or ")))
		}
		if err := s.applyInvoicePaid(ctx, cfg, tid, inv.ID, "manual:"+strings.TrimSpace(in.Reference), "", "manual", orStr(account, accountOf(inv))); err != nil {
			return nil, err
		}
		return s.readInvoice(ctx, tid, inv.ID)
	case ActionVoidInvoice:
		var in struct {
			InvoiceID uuid.UUID `json:"invoice_id"`
			Reason    string    `json:"reason"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.voidByOps(ctx, cfg, tid, in.InvoiceID, in.Reason)
	case ActionSyncFromStripe:
		out, sub, err := s.sync(ctx, tid, "ops_sync")
		if err != nil {
			return nil, err
		}
		return map[string]any{"outcome": out, "subscription": sub}, nil
	case ActionReactivate:
		var in struct {
			Days   int    `json:"days"`
			Reason string `json:"reason"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.reactivate(ctx, cfg, tid, in.Days, in.Reason)
	case ActionRecordRefund:
		var in RefundInput
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.recordRefund(ctx, cfg, tid, in)
	case ActionRecordVDS:
		var in VDSCertificateInput
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.recordVDSCertificate(ctx, tid, in)
	case ActionReviewTaxProf:
		var in struct {
			Note  string `json:"note"`
			Clear bool   `json:"clear"`
		}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return s.reviewTaxProfile(ctx, tid, in.Note, in.Clear)
	}
	return nil, apperr.NotFound("action", call.Key)
}

// setPlan is ops action billing.set_plan.
func (s *service) setPlan(ctx context.Context, cfg Settings, tid uuid.UUID, code, reason string) (Subscription, error) {
	sub, err := s.ensure(ctx, tid)
	if err != nil {
		return Subscription{}, err
	}
	plan, ok := cfg.plan(code)
	if !ok {
		return Subscription{}, apperr.Invalid("unknown plan", apperr.Field("plan_code", "unknown", "no plan "+code))
	}
	if plan.Modular {
		return Subscription{}, apperr.Unprocessable("choose_modules", "put a workspace on modules with billing.set_modules")
	}
	price, ok := plan.price(sub.Currency)
	if !ok {
		return Subscription{}, apperr.Unprocessable("plan_not_available", "plan "+code+" is not sold in "+sub.Currency)
	}
	if sub.providerManaged() && sub.ProviderSubscriptionID != "" && sub.Status != StatusCancelled {
		return Subscription{}, apperr.Conflict("provider_managed_subscription",
			"this workspace pays by card through Stripe: change the plan there (or let the owner do it), then run billing.sync_from_stripe")
	}
	if sub.unpaid() {
		return Subscription{}, apperr.Conflict("subscription_unpaid", "an invoice is unpaid: mark it paid or void it first")
	}
	var out Subscription
	err = s.transition(ctx, tid, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if _, err := s.st.deleteAllItems(t.ctx, t.tx, t.tid); err != nil { // a plan, not modules, from now on
			return err
		}
		next := prev
		next.PlanCode, next.AmountMinor, next.Interval = plan.Code, price.AmountMinor, price.Interval
		next.Status, next.TrialEnd, next.PendingPlanCode, next.CancelAtPeriodEnd, next.CancelledAt = StatusActive, nil, "", false, nil
		next.CurrentPeriodStart, next.CurrentPeriodEnd = t.now, addInterval(t.now, price.Interval)
		if out, err = t.save(prev, next); err != nil {
			return err
		}
		if err := t.event(EventSubscriptionUpdated, out.ID.String(), subEvent(out, &prev, "ops")); err != nil {
			return err
		}
		return t.audit("billing.subscription.plan_set", "billing.subscription", out.ID.String(),
			map[string]any{"plan": prev.PlanCode, "status": prev.Status}, map[string]any{"plan": out.PlanCode, "status": out.Status, "reason": reason})
	})
	return out, err
}

// extendTrial is ops action billing.extend_trial.
func (s *service) extendTrial(ctx context.Context, cfg Settings, tid uuid.UUID, days int) (Subscription, error) {
	sub, err := s.ensure(ctx, tid)
	if err != nil {
		return Subscription{}, err
	}
	if sub.Status != StatusTrialing || sub.TrialEnd == nil || sub.ProviderSubscriptionID != "" {
		return Subscription{}, apperr.Conflict("not_trialing", "the workspace is not in an Owletly trial")
	}
	var out Subscription
	err = s.transition(ctx, tid, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if prev.Status != StatusTrialing || prev.TrialEnd == nil {
			return apperr.Conflict("not_trialing", "the workspace is not in an Owletly trial")
		}
		next := prev
		end := prev.TrialEnd.AddDate(0, 0, days)
		next.TrialEnd, next.CurrentPeriodEnd = &end, end
		if out, err = t.save(prev, next); err != nil {
			return err
		}
		if err := t.event(EventSubscriptionUpdated, out.ID.String(), subEvent(out, &prev, "trial_extended")); err != nil {
			return err
		}
		return t.audit("billing.subscription.trial_extended", "billing.subscription", out.ID.String(),
			map[string]any{"trial_end": prev.TrialEnd}, map[string]any{"trial_end": out.TrialEnd, "days": days})
	})
	return out, err
}

// voidByOps is ops action billing.void_invoice. Voiding the unpaid renewal ends dunning (the debt is forgiven).
func (s *service) voidByOps(ctx context.Context, cfg Settings, tid, invoiceID uuid.UUID, reason string) (Invoice, error) {
	var out Invoice
	err := s.transition(ctx, tid, cfg, func(t *txn) error {
		inv, err := s.st.invoice(t.ctx, t.tx, tid, invoiceID, true)
		if err != nil {
			return err
		}
		if inv.Status != InvoiceOpen {
			return apperr.Conflict("invoice_not_open", "invoice "+inv.Number+" is "+inv.Status)
		}
		if err := t.voidInvoice(inv, "ops: "+reason); err != nil {
			return err
		}
		if out, err = s.st.invoice(t.ctx, t.tx, tid, invoiceID, false); err != nil {
			return err
		}
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if inv.Kind == KindRenewal && prev.unpaid() && prev.owletlyCollected() {
			rest, err := s.st.openInvoices(t.ctx, t.tx, tid, KindRenewal)
			if err != nil {
				return err
			}
			if len(rest) == 0 {
				next := prev
				next.Status, next.PastDueSince, next.GraceUntil = StatusActive, nil, nil
				if prev.Status == StatusSuspended {
					if !prev.SuspendedByBilling {
						next.Status = StatusSuspended
					} else {
						next.SuspendedAt, next.SuspendedByBilling = nil, false
					}
				}
				if !next.CurrentPeriodEnd.After(t.now) {
					next.CurrentPeriodStart, next.CurrentPeriodEnd = t.now, addInterval(t.now, next.Interval)
				}
				saved, err := t.save(prev, next)
				if err != nil {
					return err
				}
				if err := s.announce(t, prev, saved, "invoice_voided"); err != nil {
					return err
				}
			}
		}
		return t.audit("billing.invoice.voided", "billing.invoice", inv.ID.String(), map[string]any{"status": InvoiceOpen},
			map[string]any{"status": InvoiceVoid, "number": inv.Number, "reason": reason})
	})
	return out, err
}

// reactivate is ops action billing.reactivate_tenant: lift a billing suspension without payment and give the
// workspace days (default grace_days) before the sweep may suspend it again.
func (s *service) reactivate(ctx context.Context, cfg Settings, tid uuid.UUID, days int, reason string) (Subscription, error) {
	if days <= 0 {
		days = max(cfg.GraceDays, 1)
	}
	var out Subscription
	err := s.transition(ctx, tid, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if prev.Status != StatusSuspended || !prev.SuspendedByBilling {
			return apperr.Conflict("not_suspended_by_billing", "the workspace is not suspended by billing")
		}
		next := prev
		until := t.now.AddDate(0, 0, days)
		next.Status, next.SuspendedAt, next.SuspendedByBilling, next.GraceUntil = StatusGrace, nil, false, &until
		if next.PastDueSince == nil {
			now := t.now
			next.PastDueSince = &now
		}
		if out, err = t.save(prev, next); err != nil {
			return err
		}
		// the tenant row: prev was a billing suspension, so syncTenant set it active again
		if _, err := t.dunning(out, nil, DunReactivated, 0, map[string]any{"reason": "ops", "grace_until": until},
			"reactivated:"+stamp(t.now)); err != nil {
			return err
		}
		if err := t.event(EventSubscriptionReactivated, out.ID.String(), subEvent(out, &prev, "ops")); err != nil {
			return err
		}
		return t.audit("billing.tenant.reactivated", "platform.tenant", tid.String(), map[string]any{"status": prev.Status},
			map[string]any{"status": out.Status, "grace_until": until, "reason": reason})
	})
	return out, err
}
