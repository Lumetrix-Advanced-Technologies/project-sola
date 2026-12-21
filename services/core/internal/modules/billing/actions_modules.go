package billing

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/module"
)

// Ops actions of per-module billing, the pilot, refunds and the month-end rates (2026-12-07).
const (
	ActionSetModules       = "billing.set_modules"
	ActionEnrolPilot       = "billing.enrol_pilot"
	ActionEndPilot         = "billing.end_pilot"
	ActionMigrateToModules = "billing.migrate_to_modules"
)

var codeList = map[string]any{"type": "array", "uniqueItems": true, "maxItems": 40,
	"items": map[string]any{"type": "string", "pattern": catalogCodeRe.String()}}

func moduleActionSpecs() []module.ActionSpec {
	month := map[string]any{"type": "string", "pattern": "^[0-9]{4}-(0[1-9]|1[0-2])$"}
	return []module.ActionSpec{
		{Key: ActionSetModules, Title: "Set modules", Scope: module.ScopeTenant,
			Description: "Puts the workspace on the modular plan with these modules now, without payment (comp, support, migration). A new period starts today at the selection's price; core modules are always included. Refused while an invoice is unpaid and for a card subscription managed by Stripe.",
			InputSchema: objectSchema([]any{"modules", "reason"}, map[string]any{
				"modules": codeList, "switch_off": codeList,
				"reason": map[string]any{"type": "string", "minLength": 3, "maxLength": 300},
			})},
		{Key: ActionEnrolPilot, Title: "Enrol in the pilot", Scope: module.ScopeTenant,
			Description: "Enrols a real-merchant pilot workspace (Q-7): periods starting in the next `months` get the pilot terms of setting catalog.pilot — free while charging is off (until the founders settle CF-24), then discount_bps off. With modules, the workspace is put on them now (free while charging is off).",
			InputSchema: objectSchema([]any{"reason"}, map[string]any{
				"modules": codeList, "months": map[string]any{"type": "integer", "minimum": 1, "maximum": 36},
				"reason": map[string]any{"type": "string", "minLength": 3, "maxLength": 300},
			})},
		{Key: ActionEndPilot, Title: "End the pilot", Scope: module.ScopeTenant,
			Description: "Ends the workspace's pilot terms: the next period is priced at the catalogue price.",
			InputSchema: objectSchema([]any{"reason"}, map[string]any{"reason": map[string]any{"type": "string", "minLength": 3, "maxLength": 300}})},
		{Key: ActionMigrateToModules, Title: "Move ladder plans to modules", Scope: module.ScopeGlobal,
			Description: "Moves workspaces paying for a ladder plan (closer, shield, books_stock, growth, scale) on the Bangladesh rail to the same modules at the catalogue price, starting with their next renewal (the paid period is kept; the owner is told the new price). Card subscriptions are listed for the owner to move. dry_run lists what would change.",
			InputSchema: objectSchema(nil, map[string]any{
				"tenant_id": map[string]any{"type": "string", "format": "uuid"}, "dry_run": map[string]any{"type": "boolean"},
			})},
		{Key: ActionListRefunds, Title: "List refunds", Scope: module.ScopeGlobal,
			Description: "Refunds Owletly owes or made (duplicate payments, captures on closed invoices), newest first; filter by status (pending, refunded, manual_required, credit_requested, failed).",
			InputSchema: objectSchema(nil, map[string]any{
				"status": map[string]any{"type": "string", "enum": []any{RefundPending, RefundDone, RefundManualRequired, RefundCreditRequested, RefundFailed}},
				"limit":  map[string]any{"type": "integer", "minimum": 1, "maximum": 500},
			})},
		{Key: ActionResolveRefund, Title: "Resolve refund", Scope: module.ScopeTenant, Dangerous: true,
			Description: "retry: refund again on the provider; refunded: you refunded it in the provider's panel (Nagad) — give its reference; credit: the merchant asked IN WRITING for a credit instead of a refund (P2-09) — give the written request's reference. Audited.",
			InputSchema: objectSchema([]any{"refund_id", "resolution"}, map[string]any{
				"refund_id":           uuidProp,
				"resolution":          map[string]any{"type": "string", "enum": []any{"retry", "refunded", "credit"}},
				"reference":           map[string]any{"type": "string", "maxLength": 160},
				"written_request_ref": map[string]any{"type": "string", "maxLength": 160},
			})},
		{Key: ActionFetchFXRates, Title: "Fetch month-end rates", Scope: module.ScopeGlobal,
			Description: "Fetches the published rates now (Reserve Bank of Australia A$1=USD, Bangladesh Bank USD/BDT, and the AUD/BDT cross) and proposes them for the month (default: the current one). The job does this every few hours; a person approves them with billing.review_fx_rates.",
			InputSchema: objectSchema(nil, map[string]any{"month": month})},
		{Key: ActionListFXProposal, Title: "List proposed rates", Scope: module.ScopeGlobal,
			Description: "The month-end rates fetched for review (and their review history).",
			InputSchema: objectSchema(nil, map[string]any{"month": month})},
		{Key: ActionReviewFXRates, Title: "Review month-end rates", Scope: module.ScopeGlobal,
			Description: "Approve (they enter the FX table, dated as published) or reject a month's proposed rates. Approval waits for the month to end. Audited with your name.",
			InputSchema: objectSchema([]any{"month", "decision"}, map[string]any{
				"month": month, "decision": map[string]any{"type": "string", "enum": []any{"approve", "reject"}},
				"note": map[string]any{"type": "string", "maxLength": 500},
			})},
		{Key: ActionCloseMonth, Title: "Close revenue month", Scope: module.ScopeGlobal, Dangerous: true,
			Description: "Freezes a month's revenue in the reporting currency (AUD): refused while the month runs, while rates wait for review, or while a currency has no approved rate. Stores the total per holder and the rates used. Audited.",
			InputSchema: objectSchema([]any{"month"}, map[string]any{"month": month, "note": map[string]any{"type": "string", "maxLength": 500}})},
		{Key: ActionListMonths, Title: "List closed months", Scope: module.ScopeGlobal,
			Description: "Closed revenue months with their frozen totals.", InputSchema: objectSchema(nil, map[string]any{})},
	}
}

// runModuleAction runs the actions above (ok=false: not one of them).
func (s *service) runModuleAction(ctx context.Context, call module.ActionCall) (any, bool, error) {
	decode := func(v any) error {
		if err := call.DecodeInput(v); err != nil {
			return apperr.BadRequest("invalid_input", err.Error())
		}
		return nil
	}
	by := audit.ActorFrom(ctx).String()
	switch call.Key {
	case ActionListRefunds:
		var in struct {
			Status string `json:"status"`
			Limit  int    `json:"limit"`
		}
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.listRefunds(ctx, in.Status, in.Limit)
		return map[string]any{"data": out}, true, err
	case ActionFetchFXRates, ActionListFXProposal:
		var in struct {
			Month string `json:"month"`
		}
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		if call.Key == ActionFetchFXRates {
			out, err := s.fetchFX(ctx, in.Month)
			return out, true, err
		}
		out, err := s.listFXProposals(ctx, in.Month)
		return map[string]any{"data": out}, true, err
	case ActionReviewFXRates:
		var in FXReview
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.reviewFX(ctx, in)
		return map[string]any{"data": out}, true, err
	case ActionCloseMonth:
		var in CloseMonthInput
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.closeMonth(ctx, in)
		return out, true, err
	case ActionListMonths:
		out, err := s.listRevenueMonths(ctx)
		return map[string]any{"data": out}, true, err
	case ActionMigrateToModules:
		var in struct {
			TenantID *uuid.UUID `json:"tenant_id"`
			DryRun   bool       `json:"dry_run"`
		}
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.migrateToModules(ctx, in.TenantID, in.DryRun)
		return out, true, err
	}
	if !slices.Contains([]string{ActionSetModules, ActionEnrolPilot, ActionEndPilot, ActionResolveRefund}, call.Key) {
		return nil, false, nil
	}
	if call.TenantID == nil {
		return nil, true, apperr.BadRequest("tenant_required", "this action runs per workspace; pass tenant_id")
	}
	tid := *call.TenantID
	switch call.Key {
	case ActionSetModules:
		var in struct {
			Modules   []string `json:"modules"`
			SwitchOff []string `json:"switch_off"`
			Reason    string   `json:"reason"`
		}
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.setModules(ctx, tid, in.Modules, in.SwitchOff, SourceOperator, in.Reason)
		return out, true, err
	case ActionEnrolPilot:
		var in struct {
			Modules []string `json:"modules"`
			Months  int      `json:"months"`
			Reason  string   `json:"reason"`
		}
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.enrolPilot(ctx, tid, in.Modules, in.Months, in.Reason)
		return out, true, err
	case ActionEndPilot:
		var in struct {
			Reason string `json:"reason"`
		}
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.endPilot(ctx, tid, in.Reason)
		return out, true, err
	case ActionResolveRefund:
		var in RefundResolution
		if err := decode(&in); err != nil {
			return nil, true, err
		}
		out, err := s.resolveRefund(ctx, tid, in, by)
		return out, true, err
	}
	return nil, false, nil
}

// setModules is ops action billing.set_modules (and the pilot's enrolment): the modular plan now, without payment.
func (s *service) setModules(ctx context.Context, tid uuid.UUID, modules, switchOff []string, source, reason string) (Subscription, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return Subscription{}, err
	}
	sub, err := s.ensure(ctx, tid)
	if err != nil {
		return Subscription{}, err
	}
	if _, ok := cfg.modularPlan(); !ok {
		return Subscription{}, apperr.Unavailable("catalog_not_configured", "per-module billing is not configured (settings catalog)")
	}
	if liveProviderSub(sub) {
		return Subscription{}, apperr.Conflict("provider_managed_subscription",
			"this workspace pays by card through Stripe: the owner changes modules in Billing, or cancel the card subscription first")
	}
	if sub.unpaid() {
		return Subscription{}, apperr.Conflict("subscription_unpaid", "an invoice is unpaid: mark it paid or void it first")
	}
	interval := IntervalMonth
	if sub.modular() {
		interval = orStr(sub.Interval, IntervalMonth)
	}
	q, err := cfg.Catalog.quote(QuoteInput{Modules: modules, SwitchOff: switchOff, Currency: sub.Currency, Interval: interval,
		Pilot: sub.pilotAt(s.now())})
	if err != nil {
		return Subscription{}, err
	}
	var out Subscription
	err = s.transition(ctx, tid, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		open, err := s.st.openInvoices(t.ctx, t.tx, t.tid, "")
		if err != nil {
			return err
		}
		for _, inv := range open { // a purchase or upgrade waiting for payment is superseded by the operator's choice
			if inv.Kind == KindSubscribe || inv.Kind == KindUpgrade {
				if err := t.voidInvoice(inv, "superseded"); err != nil {
					return err
				}
			}
		}
		out, err = t.activateModules(prev, q.Codes(), q, strings.Join(q.SwitchedOff, ","), interval, source, "ops")
		if err != nil {
			return err
		}
		return t.audit("billing.subscription.modules_set", "billing.subscription", out.ID.String(), nil,
			map[string]any{"modules": q.Codes(), "amount_minor": out.AmountMinor, "reason": reason, "source": source})
	})
	return out, err
}

// enrolPilot is ops action billing.enrol_pilot.
func (s *service) enrolPilot(ctx context.Context, tid uuid.UUID, modules []string, months int, reason string) (Subscription, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return Subscription{}, err
	}
	if months <= 0 {
		months = cfg.Catalog.Pilot.Months
	}
	if months <= 0 {
		return Subscription{}, apperr.Invalid("months required", apperr.Field("months", "required", "catalog.pilot.months is 0: pass months"))
	}
	if _, err := s.ensure(ctx, tid); err != nil {
		return Subscription{}, err
	}
	var out Subscription
	err = s.transition(ctx, tid, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		next := prev
		until := t.now.AddDate(0, months, 0)
		next.PilotUntil = &until
		if out, err = t.save(prev, next); err != nil {
			return err
		}
		return t.audit("billing.subscription.pilot_enrolled", "billing.subscription", out.ID.String(),
			map[string]any{"pilot_until": prev.PilotUntil},
			map[string]any{"pilot_until": until, "months": months, "charging": cfg.Catalog.Pilot.Charging,
				"discount_bps": cfg.Catalog.Pilot.DiscountBps, "reason": reason})
	})
	if err != nil || len(modules) == 0 {
		return out, err
	}
	return s.setModules(ctx, tid, modules, nil, SourceOperator, "pilot: "+reason)
}

// endPilot is ops action billing.end_pilot.
func (s *service) endPilot(ctx context.Context, tid uuid.UUID, reason string) (Subscription, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return Subscription{}, err
	}
	var out Subscription
	err = s.transition(ctx, tid, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if prev.PilotUntil == nil {
			return apperr.Conflict("not_in_pilot", "the workspace is not in the pilot")
		}
		next := prev
		now := t.now
		next.PilotUntil = &now
		if out, err = t.save(prev, next); err != nil {
			return err
		}
		return t.audit("billing.subscription.pilot_ended", "billing.subscription", out.ID.String(),
			map[string]any{"pilot_until": prev.PilotUntil}, map[string]any{"pilot_until": now, "reason": reason})
	})
	return out, err
}

// MigrationRow is one workspace of billing.migrate_to_modules.
type MigrationRow struct {
	TenantID     uuid.UUID `json:"tenant_id"`
	Plan         string    `json:"plan"`
	Modules      []string  `json:"modules,omitempty"`
	CurrentMinor int64     `json:"current_minor"`
	NewMinor     int64     `json:"new_minor"`
	Currency     string    `json:"currency"`
	StartsAt     time.Time `json:"starts_at"`
	Outcome      string    `json:"outcome"` // scheduled | would_schedule | owner_moves_card | not_paying | error
	Error        string    `json:"error,omitempty"`
}

// legacyCodes maps a ladder plan to the catalogue's paid modules it contains (each catalogue module whose platform
// modules the plan includes).
func (s Settings) legacyCodes(p Plan) []string {
	var out []string
	for _, m := range s.Catalog.Modules {
		if m.Kind != ModulePaid || m.Availability != ModuleAvailable {
			continue
		}
		all := len(m.Modules) > 0
		for _, id := range m.Modules {
			if !slices.Contains(p.Entitlements.Modules, id) {
				all = false
			}
		}
		if all {
			out = append(out, m.Code)
		}
	}
	return out
}

// migrateToModules is ops action billing.migrate_to_modules.
func (s *service) migrateToModules(ctx context.Context, only *uuid.UUID, dryRun bool) (map[string]any, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	if _, ok := cfg.modularPlan(); !ok {
		return nil, apperr.Unavailable("catalog_not_configured", "per-module billing is not configured (settings catalog)")
	}
	var legacy []string
	for _, p := range cfg.Plans {
		if p.Legacy {
			legacy = append(legacy, p.Code)
		}
	}
	var tenants []uuid.UUID
	err = s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id FROM billing.subscriptions WHERE plan_code = ANY($1) AND ($2::uuid IS NULL OR tenant_id = $2)
			ORDER BY created_at`, legacy, only)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			tenants = append(tenants, id)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	out := []MigrationRow{}
	counts := map[string]int{}
	for _, tid := range tenants {
		sub, err := s.read(ctx, tid)
		if err != nil {
			continue
		}
		row := MigrationRow{TenantID: tid, Plan: sub.PlanCode, CurrentMinor: sub.AmountMinor, Currency: sub.Currency, StartsAt: sub.CurrentPeriodEnd}
		p, _ := cfg.plan(sub.PlanCode)
		row.Modules = cfg.legacyCodes(p)
		q, qerr := cfg.priceOf(sub, row.Modules, sub.CurrentPeriodEnd)
		switch {
		case qerr != nil:
			row.Outcome, row.Error = "error", apperr.From(qerr).Message
		case sub.Status != StatusActive || sub.AmountMinor == 0 || sub.PendingPlanCode != "" || sub.CancelAtPeriodEnd:
			row.Outcome = "not_paying" // trials, free, cancelled or already scheduled: the owner chooses modules
		case sub.providerManaged():
			row.Outcome, row.NewMinor = "owner_moves_card", q.PriceMinor // the card's price changes only with the owner's choice
		case dryRun:
			row.Outcome, row.NewMinor = "would_schedule", q.PriceMinor
		default:
			row.NewMinor = q.PriceMinor
			err := s.transition(ctx, tid, cfg, func(t *txn) error {
				prev, err := t.sub()
				if err != nil {
					return err
				}
				if prev.PlanCode != sub.PlanCode || prev.PendingPlanCode != "" {
					return nil
				}
				if err := t.scheduleItems(prev, q, prev.OptedOut, SourceMigration); err != nil {
					return err
				}
				return t.notify("modules_scheduled", SeverityInfo, "Your plan becomes per-module",
					fmt.Sprintf("From %s you pay per module: %s, %s a %s (tax included). Change your modules any time in Billing.",
						prev.CurrentPeriodEnd.In(cfg.issuer(prev.Rail).location()).Format("2 Jan 2006"), strings.Join(q.Codes(), ", "),
						fmtAmount(q.PriceMinor, prev.Currency), orStr(prev.Interval, IntervalMonth)), nil,
					"modules_scheduled:"+prev.CurrentPeriodEnd.Format(time.DateOnly))
			})
			row.Outcome = "scheduled"
			if err != nil {
				row.Outcome, row.Error = "error", apperr.From(err).Message
			}
		}
		counts[row.Outcome]++
		out = append(out, row)
	}
	return map[string]any{"dry_run": dryRun, "counts": counts, "data": out}, nil
}
