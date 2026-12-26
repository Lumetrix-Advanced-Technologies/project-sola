package billing

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jobs"
)

// The sweep (job billing.sweep, every SweepInterval; ops action billing.run_dunning) finds subscriptions that
// need attention and processes each tenant (job billing.tenant, retried on its own):
//
//  1. trial: a reminder trial_reminder_days before it ends; at its end → the free plan (or, with
//     trial_end_action require_payment, an invoice for the trial plan);
//  2. renewal (owletly_managed): at the period end a scheduled cancellation takes effect (→ free plan, cancelled),
//     else the next period starts with a renewal invoice for the (pending) plan and a pay link;
//  3. dunning: an unpaid renewal invoice → past_due on its due date, reminders on dunning_schedule_days, grace
//     after the last reminder, suspension when grace ends (flag billing.suspend_on_nonpayment; through the
//     tenant_suspended path). A provider_managed past_due follows the same grace / suspension clock;
//  4. plan-purchase invoices left unpaid for checkout_invoice_ttl_days are voided;
//  5. legal_footer: a provider customer whose invoice footer (the seller's legal line) is not the current one gets it
//     (the issuer setting changed: an ABN recorded, beta E15; legal_footer.go).
//
// Every step is idempotent (state checks under FOR UPDATE, dunning events unique per step), so a late, repeated
// or concurrent sweep takes each step exactly once.

// SweepInterval is how often the sweep looks for work. The schedule itself is in days; running hourly means a
// step happens within an hour of when it is due.
const SweepInterval = time.Hour

type sweepReport struct {
	At      time.Time      `json:"at"`
	AsOf    time.Time      `json:"as_of"`
	Tenants int            `json:"tenants"`
	Actions map[string]int `json:"actions"`
	Errors  int            `json:"errors"`
	Error   string         `json:"last_error,omitempty"`
}

type asOfKey struct{}

// withAsOf makes the sweep (and the transitions it runs) treat t as now (ops action run_dunning, dev/test only).
func withAsOf(ctx context.Context, t time.Time) context.Context {
	return context.WithValue(ctx, asOfKey{}, t)
}

type onlyTenantKey struct{}

// withOnlyTenant restricts a run_dunning call to one workspace (its input tenant_id): an operator (or the E2E
// suite) can take one workspace through its sweep steps, also with a dev as_of, without moving every other
// workspace on the stack through renewals and suspensions.
func withOnlyTenant(ctx context.Context, tenantID uuid.UUID) context.Context {
	return context.WithValue(ctx, onlyTenantKey{}, tenantID)
}

func onlyTenant(ctx context.Context) (uuid.UUID, bool) {
	id, ok := ctx.Value(onlyTenantKey{}).(uuid.UUID)
	return id, ok && id != uuid.Nil
}

// clock is now, or the as-of time of a run_dunning call.
func (s *service) clock(ctx context.Context) time.Time {
	if t, ok := ctx.Value(asOfKey{}).(time.Time); ok && !t.IsZero() {
		return t
	}
	return s.now()
}

// candidates lists tenants whose subscription may need a sweep step at now. It is the one cross-tenant read of
// the worker path (platform read transaction; ids only).
func (s *service) candidates(ctx context.Context, cfg Settings, now time.Time) ([]uuid.UUID, error) {
	var out []uuid.UUID
	reminder := time.Duration(cfg.TrialReminderDays) * 24 * time.Hour
	ttl := time.Duration(cfg.CheckoutInvoiceTTLDays) * 24 * time.Hour
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT s.tenant_id FROM billing.subscriptions s
			WHERE s.status IN ('past_due', 'grace')
			   OR (s.status = 'trialing' AND s.trial_end IS NOT NULL AND s.trial_end <= $2)
			   OR (s.status = 'active' AND (s.collection = 'owletly_managed' OR s.provider_subscription_id IS NULL)
			       AND s.current_period_end <= $1)
			   OR EXISTS (SELECT 1 FROM billing.invoices i WHERE i.tenant_id = s.tenant_id AND i.status = 'open'
			              AND ((i.kind = 'renewal' AND i.due_at <= $1) OR (i.kind IN ('subscribe', 'upgrade', 'tokens') AND i.issued_at <= $3)))
			   OR ($4 <> '' AND s.provider_customer_id IS NOT NULL AND coalesce(s.provider_invoice_footer, '') <> $4)
			ORDER BY s.tenant_id LIMIT 10000`, now, now.Add(reminder), now.Add(-ttl), cfg.legalFooter())
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out = append(out, id)
		}
		return rows.Err()
	})
	return out, err
}

// runSweepJob is job billing.sweep: it enqueues one billing.tenant job per candidate.
func (s *service) runSweepJob(ctx context.Context, _ jobs.Job) error {
	cfg, err := s.settings(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	tenants, err := s.candidates(ctx, cfg, now)
	if err != nil {
		return err
	}
	for _, tid := range tenants {
		id := tid
		if _, err := s.d.Jobs.Enqueue(ctx, jobs.Job{Kind: JobTenant, TenantID: &id, UniqueKey: "billing.tenant:" + tid.String(),
			Payload: jobs.MustJSON(map[string]any{"tenant_id": tid})}); err != nil {
			return err
		}
	}
	s.sweepMu.Lock()
	s.lastSweep = sweepReport{At: now, AsOf: now, Tenants: len(tenants), Actions: map[string]int{"enqueued": len(tenants)}}
	s.sweepMu.Unlock()
	return nil
}

// runTenantJob is job billing.tenant.
func (s *service) runTenantJob(ctx context.Context, j jobs.Job) error {
	if j.TenantID == nil {
		return jobs.Permanent(fmt.Errorf("billing: tenant job without tenant"))
	}
	_, err := s.processTenant(ctx, *j.TenantID)
	return err
}

// runDunning is ops action billing.run_dunning: every candidate is processed now, synchronously.
func (s *service) runDunning(ctx context.Context) (sweepReport, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return sweepReport{}, err
	}
	now := s.clock(ctx)
	tenants, err := s.candidates(ctx, cfg, now)
	if err != nil {
		return sweepReport{}, err
	}
	if only, ok := onlyTenant(ctx); ok {
		tenants = slices.DeleteFunc(tenants, func(id uuid.UUID) bool { return id != only })
	}
	rep := sweepReport{At: s.now(), AsOf: now, Tenants: len(tenants), Actions: map[string]int{}}
	for _, tid := range tenants {
		acts, err := s.processTenant(ctx, tid)
		for _, a := range acts {
			rep.Actions[a]++
		}
		if err != nil {
			rep.Errors++
			rep.Error = err.Error()
			s.d.Log.Error("billing: dunning run failed for tenant", "tenant_id", tid, "err", err)
		}
	}
	s.sweepMu.Lock()
	s.lastSweep = rep
	s.sweepMu.Unlock()
	return rep, nil
}

// processTenant takes every due sweep step for one tenant and returns what it did.
func (s *service) processTenant(ctx context.Context, tenantID uuid.UUID) ([]string, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return nil, err
	}
	now := s.clock(ctx)
	var acts []string
	step := func(name string, fn func() (bool, error)) error {
		did, err := fn()
		if err != nil {
			return fmt.Errorf("billing: %s: %w", name, err)
		}
		if did {
			acts = append(acts, name)
		}
		return nil
	}
	if err := step("trial", func() (bool, error) { return s.sweepTrial(ctx, cfg, tenantID, now) }); err != nil {
		return acts, err
	}
	if err := step("renewal", func() (bool, error) { return s.sweepRenewal(ctx, cfg, tenantID, now) }); err != nil {
		return acts, err
	}
	if err := step("dunning", func() (bool, error) { return s.sweepDunning(ctx, cfg, tenantID, now) }); err != nil {
		return acts, err
	}
	if err := step("expire", func() (bool, error) { return s.sweepExpired(ctx, cfg, tenantID, now) }); err != nil {
		return acts, err
	}
	if err := step("legal_footer", func() (bool, error) { return s.sweepLegalFooter(ctx, cfg, tenantID) }); err != nil {
		return acts, err
	}
	return acts, nil
}

// --- 1. trial ----------------------------------------------------------------------------------------------------------

// noticeTrialEnding is the kind of the trial reminder notice ("your trial ends soon, choose a plan"); txn.save
// dismisses it once the trial ends, is bought or moves its end date (trialNoticeOutdated, BUG-0989).
const noticeTrialEnding = "trial_ending"

// readIfAny is the workspace's subscription, found false when it has none (nothing for a sweep to do).
func (s *service) readIfAny(ctx context.Context, tenantID uuid.UUID) (Subscription, bool, error) {
	sub, err := s.read(ctx, tenantID)
	if apperr.IsNotFound(err) {
		return sub, false, nil
	}
	return sub, err == nil, err
}

func (s *service) sweepTrial(ctx context.Context, cfg Settings, tenantID uuid.UUID, now time.Time) (bool, error) {
	sub, found, err := s.readIfAny(ctx, tenantID)
	if err != nil || !found {
		return false, err
	}
	if sub.Status != StatusTrialing || sub.TrialEnd == nil || sub.ProviderSubscriptionID != "" {
		return false, nil // a provider-side trial (Stripe) ends on the provider's schedule
	}
	end := *sub.TrialEnd
	remind := cfg.TrialReminderDays > 0 && !now.Before(end.Add(-time.Duration(cfg.TrialReminderDays)*24*time.Hour))
	if !remind && now.Before(end) {
		return false, nil
	}
	did := false
	err = s.transition(ctx, tenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if prev.Status != StatusTrialing || prev.TrialEnd == nil || !prev.TrialEnd.Equal(end) {
			return nil
		}
		key := strconv.FormatInt(end.Unix(), 10)
		if now.Before(end) {
			isNew, err := t.dunning(prev, nil, DunTrialEnding, cfg.TrialReminderDays, nil, "trial_ending:"+key)
			if err != nil || !isNew {
				return err
			}
			did = true
			sev, body := SeverityWarning, fmt.Sprintf("Your %s trial ends on %s. Choose a plan on the billing page to keep every feature.",
				prev.PlanCode, end.Format("2 Jan 2006"))
			if prev.CancelAtPeriodEnd { // BUG-0495: the owner ended the trial at its end date; say so, not "choose a plan"
				sev, body = SeverityInfo, fmt.Sprintf("Your %s trial ends on %s and, as you asked, will not continue: the workspace then moves to the free plan.",
					prev.PlanCode, end.Format("2 Jan 2006"))
			}
			return t.notify(noticeTrialEnding, sev, "Your trial ends soon", body, nil, "trial_ending:"+key)
		}
		did = true
		if _, err := t.dunning(prev, nil, DunTrialEnded, 0, nil, "trial_ended:"+key); err != nil {
			return err
		}
		if prev.CancelAtPeriodEnd || cfg.TrialEndAction != TrialEndRequirePayment {
			free, _ := cfg.plan(cfg.FreePlan)
			if _, err := t.downgrade(prev, free, StatusActive, "trial_ended"); err != nil {
				return err
			}
			return t.notify("trial_ended", SeverityInfo, "Your trial has ended",
				"Your workspace is now on the free plan. Choose a plan on the billing page any time.", nil, "trial_ended:"+key)
		}
		plan, ok := cfg.plan(prev.PlanCode)
		price, priced := plan.price(prev.Currency)
		if !ok || !priced || price.AmountMinor == 0 {
			free, _ := cfg.plan(cfg.FreePlan)
			_, err := t.downgrade(prev, free, StatusActive, "trial_ended")
			return err
		}
		return t.renewInto(prev, plan, price, end, "trial_ended")
	})
	return did, err
}

// renewInto starts the period [start, start+interval) on plan and issues its renewal invoice.
func (t *txn) renewInto(prev Subscription, plan Plan, price PlanPrice, start time.Time, reason string) error {
	if _, err := t.s.st.deleteAllItems(t.ctx, t.tx, t.tid); err != nil { // a plan, not modules, from now on
		return err
	}
	end := addInterval(start, price.Interval)
	if !end.After(t.now) { // the sweep ran very late: bill a full period from now
		start, end = t.now, addInterval(t.now, price.Interval)
	}
	next := prev
	next.PlanCode, next.AmountMinor, next.Interval, next.PendingPlanCode = plan.Code, price.AmountMinor, price.Interval, ""
	next.Status, next.TrialEnd = StatusActive, nil
	next.CurrentPeriodStart, next.CurrentPeriodEnd = start, end
	saved, err := t.save(prev, next)
	if err != nil {
		return err
	}
	if err := t.s.announce(t, prev, saved, reason); err != nil {
		return err
	}
	if price.AmountMinor == 0 {
		return nil
	}
	due := start.Add(time.Duration(t.cfg.PaymentTermsDays) * 24 * time.Hour)
	inv, err := t.issueInvoice(saved, KindRenewal, plan, price, start, end, due)
	if err != nil {
		return err
	}
	id := inv.ID
	if err := t.notify("invoice_issued", SeverityInfo, "New invoice "+inv.Number,
		fmt.Sprintf("Invoice %s for %s (%s) is due on %s. Pay with bKash: %s", inv.Number, plan.Name, inv.Amount().Format(),
			inv.DueAt.In(inv.LegalIssuer.location()).Format("2 Jan 2006"), t.s.payURL(t.cfg, inv)), &id, "invoice_issued:"+inv.ID.String()); err != nil {
		return err
	}
	return t.audit("billing.invoice.issued", "billing.invoice", inv.ID.String(), nil,
		map[string]any{"number": inv.Number, "amount_minor": inv.AmountMinor, "currency": inv.Currency, "reason": reason})
}

// --- 2. renewal (owletly_managed) ---------------------------------------------------------------------------------------------

func (s *service) sweepRenewal(ctx context.Context, cfg Settings, tenantID uuid.UUID, now time.Time) (bool, error) {
	sub, found, err := s.readIfAny(ctx, tenantID)
	if err != nil || !found {
		return false, err
	}
	if !sub.owletlyCollected() || sub.Status != StatusActive || now.Before(sub.CurrentPeriodEnd) {
		return false, nil
	}
	did := false
	err = s.transition(ctx, tenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if !prev.owletlyCollected() || prev.Status != StatusActive || now.Before(prev.CurrentPeriodEnd) {
			return nil
		}
		did = true
		free, _ := cfg.plan(cfg.FreePlan)
		if prev.CancelAtPeriodEnd {
			if _, err := t.downgrade(prev, free, StatusCancelled, "cancelled"); err != nil {
				return err
			}
			return t.notify("plan_ended", SeverityInfo, "Your plan has ended",
				"As requested, your paid plan ended with the billing period. The workspace is on the free plan.", nil,
				"plan_ended:"+strconv.FormatInt(prev.CurrentPeriodEnd.Unix(), 10))
		}
		plan, ok := cfg.plan(orStr(prev.PendingPlanCode, prev.PlanCode))
		if !ok {
			if plan, ok = cfg.plan(prev.PlanCode); !ok {
				plan = free
			}
		}
		if plan.Modular { // per-module billing (items.go): removals end, scheduled modules start, priced per module
			return t.renewModules(prev, prev.CurrentPeriodEnd, "renewed")
		}
		price, ok := plan.price(prev.Currency)
		if !ok {
			price = PlanPrice{AmountMinor: prev.AmountMinor, Interval: prev.Interval}
		}
		return t.renewInto(prev, plan, price, prev.CurrentPeriodEnd, "renewed")
	})
	return did, err
}

// --- 3. dunning -------------------------------------------------------------------------------------------------------------

func (s *service) sweepDunning(ctx context.Context, cfg Settings, tenantID uuid.UUID, now time.Time) (bool, error) {
	sub, found, err := s.readIfAny(ctx, tenantID)
	if err != nil || !found {
		return false, err
	}
	if sub.Status == StatusCancelled || sub.Status == StatusSuspended || sub.Status == StatusTrialing {
		return false, nil
	}
	if !sub.owletlyCollected() && sub.PastDueSince == nil {
		return false, nil
	}
	suspend := s.d.Flags.Enabled(ctx, tenantID, FlagSuspendOnNonpayment)
	did := false
	err = s.transition(ctx, tenantID, cfg, func(t *txn) error {
		prev, err := t.sub()
		if err != nil {
			return err
		}
		if prev.Status == StatusCancelled || prev.Status == StatusSuspended || prev.Status == StatusTrialing {
			return nil
		}
		var inv, act *Invoice
		var due time.Time
		var sent map[int]bool
		ref := "provider:" + strconv.FormatInt(unixOr(prev.PastDueSince), 10)
		if !prev.owletlyCollected() {
			if prev.PastDueSince == nil {
				return nil
			}
			due = *prev.PastDueSince
			// a provider-collected renewal waiting for the owner's 3-D Secure confirmation: the reminders carry its
			// link instead of sending the owner to change a card that works (BUG-0567)
			open, err := s.st.openInvoices(t.ctx, t.tx, tenantID, KindProvider)
			if err != nil {
				return err
			}
			for i := range open {
				if open[i].needsAction() {
					act = &open[i]
					break
				}
			}
			if act != nil {
				// the provider cannot finish an off-session retry without the cardholder, so Owletly reminds the owner on
				// the dunning schedule (day 0 is the action notice itself)
				if sent, err = s.st.sentReminders(t.ctx, t.tx, tenantID, act.ID); err != nil {
					return err
				}
				sent[0] = true
			}
		} else {
			open, err := s.st.openInvoices(t.ctx, t.tx, tenantID, KindRenewal)
			if err != nil {
				return err
			}
			if len(open) == 0 {
				if !prev.unpaid() {
					return nil
				}
				// the unpaid invoice was voided or settled outside billing: dunning ends
				next := prev
				next.Status, next.PastDueSince, next.GraceUntil = StatusActive, nil, nil
				saved, err := t.save(prev, next)
				if err != nil {
					return err
				}
				did = true
				return t.event(EventSubscriptionUpdated, saved.ID.String(), subEvent(saved, &prev, "dunning_cleared"))
			}
			inv = &open[0]
			due, ref = inv.DueAt, inv.ID.String()
			if sent, err = s.st.sentReminders(t.ctx, t.tx, tenantID, inv.ID); err != nil {
				return err
			}
		}
		st := evaluateDunning(prev, due, cfg, now, sent, !prev.owletlyCollected() && act == nil)
		if st.empty() {
			return nil
		}
		did = true
		var invID *uuid.UUID
		pay, number, amount := "", "your invoice", ""
		if inv != nil {
			id := inv.ID
			invID, pay, number, amount = &id, s.payURL(cfg, *inv), "invoice "+inv.Number, " ("+inv.Amount().Format()+")"
		}
		// how to pay: Owletly's pay link (Owletly-collected rails), the provider's confirmation page (a renewal waiting for
		// 3-D Secure), or the card portal (a provider-collected renewal that failed)
		hint, reactivate := "Pay with bKash: "+pay, "Paying it reactivates the workspace at once: "+pay
		switch {
		case act != nil:
			id := act.ID
			invID, number, amount = &id, "invoice "+act.Number, " ("+act.Amount().Format()+")"
			hint = "Your bank needs you to confirm the card payment (3-D Secure); your card does not need to change. Confirm it on Stripe's secure page: " + act.ActionURL
			reactivate = "Confirming the card payment reactivates the workspace at once: " + act.ActionURL
		case inv == nil:
			hint = "Update your card in the billing portal (Billing page)."
			// the Billing page is closed to a suspended workspace: the owner's sign-in links the portal instead (BUG-0438)
			reactivate = "Paying it reactivates the workspace at once: sign in to Owletly and choose Update your card to open the billing portal."
		}
		next := prev
		if st.PastDue {
			d := due
			next.Status, next.PastDueSince = StatusPastDue, &d
			if _, err := t.dunning(prev, invID, DunPastDue, 0, nil, "past_due:"+ref); err != nil {
				return err
			}
		}
		for _, day := range st.Reminders {
			title, sev := "Reminder: "+number+" is overdue", SeverityWarning
			switch {
			case act != nil:
				title = "Reminder: confirm the card payment for " + number
			case day == 0:
				title = "Your Owletly " + number + " is due"
			}
			body := fmt.Sprintf("%s%s is unpaid (day %d). %s", capitalize(number), amount, day, hint)
			isNew, err := t.dunning(prev, invID, DunReminder, day, map[string]any{"day": day}, "reminder:"+ref+":"+strconv.Itoa(day))
			if err != nil {
				return err
			}
			if isNew {
				if err := t.notify("dunning_reminder", sev, title, body, invID, "reminder:"+ref+":"+strconv.Itoa(day)); err != nil {
					return err
				}
			}
		}
		if st.Grace {
			next.Status = StatusGrace
			at := suspendAt(next, cfg)
			when := ""
			if at != nil {
				when = " on " + at.Format("2 Jan 2006")
			}
			if _, err := t.dunning(prev, invID, DunGrace, cfg.lastDunningDay(), nil, "grace:"+ref); err != nil {
				return err
			}
			if err := t.notify("dunning_final", SeverityCritical, "Final notice before suspension",
				fmt.Sprintf("%s%s is still unpaid. The workspace will be suspended%s unless it is paid. %s",
					capitalize(number), amount, when, hint), invID, "grace:"+ref); err != nil {
				return err
			}
		}
		if st.Suspend {
			if suspend {
				nowT := t.now
				next.Status, next.SuspendedAt, next.SuspendedByBilling = StatusSuspended, &nowT, true
				if _, err := t.dunning(prev, invID, DunSuspended, cfg.lastDunningDay()+cfg.GraceDays, nil, "suspended:"+ref); err != nil {
					return err
				}
				if err := t.notify("suspended", SeverityCritical, "Workspace suspended for non-payment",
					fmt.Sprintf("%s%s was not paid, so the workspace is suspended. %s",
						capitalize(number), amount, reactivate), invID, "suspended:"+ref); err != nil {
					return err
				}
			} else if _, err := t.dunning(prev, invID, DunSuspensionSkipped, cfg.lastDunningDay()+cfg.GraceDays,
				map[string]any{"flag": FlagSuspendOnNonpayment}, "suspension_skipped:"+ref); err != nil {
				return err
			}
		}
		if next == prev {
			return nil
		}
		saved, err := t.save(prev, next)
		if err != nil {
			return err
		}
		if st.PastDue {
			if err := t.event(EventSubscriptionPastDue, saved.ID.String(), subEvent(saved, &prev, "unpaid")); err != nil {
				return err
			}
		}
		switch saved.Status {
		case StatusGrace:
			return t.event(EventSubscriptionUpdated, saved.ID.String(), subEvent(saved, &prev, "grace"))
		case StatusSuspended:
			if err := t.event(EventSubscriptionSuspended, saved.ID.String(), subEvent(saved, &prev, "nonpayment")); err != nil {
				return err
			}
			return t.audit("billing.tenant.suspended", "platform.tenant", tenantID.String(), map[string]any{"status": prev.Status},
				map[string]any{"status": saved.Status, "reason": "nonpayment", "invoice": number})
		}
		return nil
	})
	return did, err
}

func unixOr(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.Unix()
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	b := []byte(s)
	if b[0] >= 'a' && b[0] <= 'z' {
		b[0] -= 'a' - 'A'
	}
	return string(b)
}

// --- 4. unpaid plan purchases -----------------------------------------------------------------------------------------------

func (s *service) sweepExpired(ctx context.Context, cfg Settings, tenantID uuid.UUID, now time.Time) (bool, error) {
	ttl := time.Duration(cfg.CheckoutInvoiceTTLDays) * 24 * time.Hour
	expired := false
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		for _, kind := range []string{KindSubscribe, KindUpgrade, KindTokens} {
			open, err := s.st.openInvoices(ctx, tx, tenantID, kind)
			if err != nil {
				return err
			}
			for _, inv := range open {
				expired = expired || !now.Before(inv.IssuedAt.Add(ttl))
			}
		}
		return nil
	})
	if err != nil || !expired {
		return false, err
	}
	did := false
	err = s.transition(ctx, tenantID, cfg, func(t *txn) error {
		open, err := s.st.openInvoices(t.ctx, t.tx, tenantID, KindSubscribe)
		if err != nil {
			return err
		}
		ups, err := s.st.openInvoices(t.ctx, t.tx, tenantID, KindUpgrade)
		if err != nil {
			return err
		}
		open = append(open, ups...)
		packs, err := s.st.openInvoices(t.ctx, t.tx, tenantID, KindTokens) // unpaid token packs (ADR-0027)
		if err != nil {
			return err
		}
		open = append(open, packs...)
		open = slices.DeleteFunc(open, func(i Invoice) bool { return now.Before(i.IssuedAt.Add(ttl)) })
		for _, inv := range open {
			if err := t.voidInvoice(inv, "expired"); err != nil {
				return err
			}
			did = true
		}
		return nil
	})
	return did, err
}
