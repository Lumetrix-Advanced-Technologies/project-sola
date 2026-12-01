package billing

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/sola/core/internal/integrations/payment"
	"github.com/patihash/sola/core/internal/platform/apperr"
	"github.com/patihash/sola/core/internal/platform/ids"
	"github.com/patihash/sola/core/internal/platform/money"
)

// Next action types returned to the console.
const (
	NextRedirect = "redirect" // send the owner to URL (provider-hosted page or Sola pay link)
	NextNone     = "none"
)

// NextAction tells the console what to do after a billing call.
type NextAction struct {
	Type string `json:"type"`
	URL  string `json:"url,omitempty"`
}

// payLinkTTL bounds a pay link: long enough for every dunning reminder and the grace period after them.
const payLinkTTL = 120 * 24 * time.Hour

// returnLinkTTL bounds a provider return link (bKash and hosted checkout sessions expire well before).
const returnLinkTTL = 7 * 24 * time.Hour

// payURL is the invoice's stable public pay link (a fresh provider attempt on every click when the previous
// one expired). It works while the workspace is suspended: paying is how a suspension ends.
func (s *service) payURL(cfg Settings, inv Invoice) string {
	if inv.Status != InvoiceOpen || inv.Kind == KindProvider {
		return ""
	}
	tok := signLink(s.d.Config.LinkSecret, linkClaims{K: tokenPay, T: inv.TenantID, I: inv.ID, E: inv.DueAt.Add(payLinkTTL).Unix()})
	return strings.TrimRight(cfg.PublicAPIBaseURL, "/") + "/public/v1/billing/pay/" + tok
}

// returnURL is where the provider sends the payer back (and bKash's callback URL).
func (s *service) returnURL(cfg Settings, tenantID uuid.UUID, target string, id uuid.UUID, ref string) string {
	tok := signLink(s.d.Config.LinkSecret, linkClaims{K: tokenReturn, G: target, T: tenantID, I: id, R: ref,
		E: s.now().Add(returnLinkTTL).Unix()})
	return strings.TrimRight(cfg.PublicAPIBaseURL, "/") + "/public/v1/billing/return/" + tok
}

// consoleURL is the console billing page with result parameters.
func consoleURL(cfg Settings, params map[string]string) string {
	u, err := url.Parse(cfg.ConsoleBillingURL)
	if err != nil {
		return cfg.ConsoleBillingURL
	}
	q := u.Query()
	for k, v := range params {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// decorate fills the computed fields of invoices for API responses.
func (s *service) decorate(cfg Settings, invs ...Invoice) []Invoice {
	for i := range invs {
		invs[i].PayURL = s.payURL(cfg, invs[i])
	}
	return invs
}

// --- issue -------------------------------------------------------------------------------------------------------

// issueInvoice inserts an OPEN invoice for plan p over [start, end) with the next gapless number of the rail
// (inside the transition, so a rollback releases the number too) and publishes billing.invoice.issued.
func (t *txn) issueInvoice(sub Subscription, kind string, p Plan, price PlanPrice, start, end, dueAt time.Time) (Invoice, error) {
	is := t.cfg.issuer(sub.Rail)
	year := t.now.In(is.location()).Year()
	number, err := t.s.st.nextNumber(t.ctx, t.tx, t.cfg.prefix(sub.Rail), year)
	if err != nil {
		return Invoice{}, err
	}
	loc := is.location()
	desc := fmt.Sprintf("%s (%s – %s)", p.Name, start.In(loc).Format("2 Jan 2006"), end.In(loc).Format("2 Jan 2006"))
	inv := Invoice{ID: ids.New(), TenantID: t.tid, SubscriptionID: sub.ID, Number: number, Rail: sub.Rail, Kind: kind,
		PlanCode: p.Code, PeriodStart: start, PeriodEnd: end, AmountMinor: price.AmountMinor, Currency: sub.Currency,
		Lines:  []InvoiceLine{{Description: desc, Quantity: 1, UnitAmountMinor: price.AmountMinor, AmountMinor: price.AmountMinor}},
		Status: InvoiceOpen, IssuedAt: t.now, DueAt: dueAt, LegalIssuer: is, Provider: sub.Rail, CreatedAt: t.now, UpdatedAt: t.now}
	if err := t.s.st.insertInvoice(t.ctx, t.tx, inv); err != nil {
		return Invoice{}, err
	}
	if err := t.event(EventInvoiceIssued, inv.ID.String(), invEvent(inv, kind)); err != nil {
		return Invoice{}, err
	}
	inc(t.s.met.issued, inv.Rail, kind)
	return inv, nil
}

// --- pay -----------------------------------------------------------------------------------------------------------

// PayResult is the answer of POST /v1/billing/invoices/{id}/pay and of the public pay link.
type PayResult struct {
	Invoice    Invoice    `json:"invoice"`
	NextAction NextAction `json:"next_action"`
}

// payInvoice opens (or reuses) a provider attempt for an open invoice and returns where to send the payer.
// The provider is called outside any transaction; the attempt is then stored on the invoice if it is still open.
func (s *service) payInvoice(ctx context.Context, tenantID, invoiceID uuid.UUID) (PayResult, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return PayResult{}, err
	}
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return PayResult{}, err
	}
	inv, err := s.readInvoice(ctx, tenantID, invoiceID)
	if err != nil {
		return PayResult{}, err
	}
	done := func(inv Invoice) PayResult {
		return PayResult{Invoice: s.decorate(cfg, inv)[0], NextAction: NextAction{Type: NextNone}}
	}
	switch inv.Status {
	case InvoicePaid:
		return done(inv), nil
	case InvoiceOpen:
	default:
		return PayResult{}, apperr.Conflict("invoice_not_open", "invoice "+inv.Number+" is "+inv.Status)
	}
	p, err := s.provider(ctx, cfg, inv.Rail)
	if err != nil {
		return PayResult{}, err
	}
	if inv.Kind == KindProvider { // the provider collects its own invoices: card updates go through its portal
		sub, err := s.read(ctx, tenantID)
		if err != nil {
			return PayResult{}, err
		}
		if sub.ProviderCustomerID == "" || !p.Capabilities().Recurring {
			return PayResult{}, apperr.Unprocessable("invoice_collected_by_provider", "this invoice is collected by the payment provider")
		}
		ps, err := p.CustomerPortal(ctx, payment.PortalRequest{CustomerID: sub.ProviderCustomerID, ReturnURL: cfg.ConsoleBillingURL})
		if err != nil {
			return PayResult{}, err
		}
		return PayResult{Invoice: s.decorate(cfg, inv)[0], NextAction: NextAction{Type: NextRedirect, URL: ps.URL}}, nil
	}
	// Reuse the open attempt while its hosted page is still valid.
	if inv.PaymentAttemptID != "" && inv.ProviderPayURL != "" && inv.ProviderPayExpires != nil &&
		inv.ProviderPayExpires.After(s.now().Add(2*time.Minute)) {
		a, err := p.Retrieve(ctx, inv.PaymentAttemptID)
		if err == nil {
			switch a.Status {
			case payment.StatusRequiresAction, payment.StatusCreated:
				return PayResult{Invoice: s.decorate(cfg, inv)[0], NextAction: NextAction{Type: NextRedirect, URL: inv.ProviderPayURL}}, nil
			case payment.StatusAuthorised, payment.StatusCaptured:
				if _, err := s.verifyInvoicePayment(ctx, tenantID, invoiceID, inv.PaymentAttemptID, false); err != nil {
					return PayResult{}, err
				}
				inv, err = s.readInvoice(ctx, tenantID, invoiceID)
				if err != nil {
					return PayResult{}, err
				}
				if inv.Status == InvoicePaid {
					return done(inv), nil
				}
			}
		}
	}
	n := inv.PaymentAttempts + 1
	key, err := payment.IdempotencyKey(tenantID, payment.PurposeInvoice, inv.ID.String(), n, "")
	if err != nil {
		return PayResult{}, err
	}
	ret := s.returnURL(cfg, tenantID, targetInvoice, inv.ID, "")
	a, err := p.CreatePayment(ctx, payment.PaymentRequest{IdempotencyKey: key, TenantID: tenantID, Owner: payment.OwnerBilling,
		Purpose: payment.PurposeInvoice, Reference: inv.ID.String(), Amount: inv.Amount(),
		Description: "Sola subscription, invoice " + inv.Number,
		LineItems:   []payment.LineItem{{Name: "Sola " + inv.PlanCode + " " + inv.Number, Quantity: 1, UnitAmount: inv.Amount()}},
		ReturnURL:   ret, CancelURL: ret, Metadata: map[string]string{"invoice_number": inv.Number}})
	if err != nil {
		return PayResult{}, err
	}
	if a.NextAction.Type != payment.NextActionRedirect || a.NextAction.URL == "" {
		return PayResult{}, apperr.Unavailable("payment_provider_no_redirect", "the payment provider returned no payment page")
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.invoice(ctx, tx, tenantID, invoiceID, true)
		if err != nil {
			return err
		}
		if cur.Status != InvoiceOpen {
			inv = cur
			return nil
		}
		cur.PaymentAttemptID, cur.PaymentAttempts, cur.ProviderPayURL = a.ID, max(cur.PaymentAttempts, n), a.NextAction.URL
		cur.ProviderPayExpires = a.ExpiresAt
		if cur.ProviderPayExpires == nil {
			exp := s.now().Add(time.Hour)
			cur.ProviderPayExpires = &exp
		}
		inv = cur
		return s.st.updateInvoice(ctx, tx, cur, s.now())
	})
	if err != nil {
		return PayResult{}, err
	}
	if inv.Status != InvoiceOpen {
		return done(inv), nil
	}
	return PayResult{Invoice: s.decorate(cfg, inv)[0], NextAction: NextAction{Type: NextRedirect, URL: a.NextAction.URL}}, nil
}

// --- pull-to-verify ------------------------------------------------------------------------------------------------

// Verification results.
const (
	resultPaid      = "paid"
	resultPending   = "pending"
	resultFailed    = "failed"
	resultMismatch  = "mismatch"
	resultIgnored   = "ignored"
	resultCancelled = "cancelled"
)

// verifyInvoicePayment pulls the provider's authoritative state of an invoice's attempt (D-057: never a client
// redirect or an unsigned callback): an approved bKash payment is executed (Capture, ConfirmRequired), a
// captured one whose amount and currency match marks the invoice paid, a failed one is recorded. attemptHint
// is the attempt id a callback named (it must belong to this invoice: reference and tenant are checked on the
// pulled attempt). approved is the callback's (unsigned) claim that the payer approved: bKash's query reports an
// approved payment as still open ("Initiated") until it is executed, so a confirm-required provider is asked to
// execute an OPEN attempt on that hint — the provider refuses when the payer did not approve, and only the
// pulled result counts. No transaction is held while the provider is called.
func (s *service) verifyInvoicePayment(ctx context.Context, tenantID, invoiceID uuid.UUID, attemptHint string, approved bool) (string, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return "", err
	}
	inv, err := s.readInvoice(ctx, tenantID, invoiceID)
	if err != nil {
		return "", err
	}
	if inv.Status == InvoicePaid {
		return resultPaid, nil
	}
	if inv.Status != InvoiceOpen {
		return resultIgnored, nil
	}
	attemptID := orStr(attemptHint, inv.PaymentAttemptID)
	if attemptID == "" {
		return resultPending, nil
	}
	p, err := s.provider(ctx, cfg, inv.Rail)
	if err != nil {
		return "", err
	}
	a, err := p.Retrieve(ctx, attemptID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return resultIgnored, nil
		}
		return "", err
	}
	if a.Reference != inv.ID.String() || (a.Metadata[payment.MetaTenant] != "" && a.Metadata[payment.MetaTenant] != tenantID.String()) {
		s.d.Log.Warn("billing: payment attempt does not belong to the invoice", "tenant_id", tenantID, "invoice_id", inv.ID, "attempt", a.ID)
		return resultIgnored, nil
	}
	execute := a.Status == payment.StatusAuthorised ||
		(approved && (a.Status == payment.StatusRequiresAction || a.Status == payment.StatusCreated))
	if execute && p.Capabilities().ConfirmRequired {
		key, err := payment.IdempotencyKey(tenantID, payment.PurposeInvoice, inv.ID.String(), max(inv.PaymentAttempts, 1), "capture")
		if err != nil {
			return "", err
		}
		captured, cerr := p.Capture(ctx, payment.CaptureRequest{ID: a.ID, IdempotencyKey: key})
		switch {
		case cerr == nil:
			a = captured
		case apperr.From(cerr).Kind == apperr.KindConflict || apperr.From(cerr).Kind == apperr.KindUnprocessable:
			// refused (not approved, cancelled, already executed elsewhere): the provider's record decides
			if a, err = p.Retrieve(ctx, attemptID); err != nil {
				return "", err
			}
			if a.Reference != inv.ID.String() {
				return resultIgnored, nil
			}
		default:
			return "", cerr
		}
	}
	switch a.Status {
	case payment.StatusCaptured, payment.StatusPartiallyRefunded, payment.StatusRefunded, payment.StatusDisputed:
		if a.AmountCaptured.Minor != inv.AmountMinor || !strings.EqualFold(a.AmountCaptured.Currency, inv.Currency) {
			s.d.Log.Error("billing: captured amount does not match the invoice", "tenant_id", tenantID, "invoice", inv.Number,
				"captured", a.AmountCaptured.Format(), "invoice_amount", inv.Amount().Format())
			if _, err := s.recordPaymentFailure(ctx, cfg, inv, p.Name(), attemptID, "amount_mismatch"); err != nil {
				return "", err
			}
			return resultMismatch, nil
		}
		ref := orStr(a.ChargeID, a.ID)
		if err := s.applyInvoicePaid(ctx, cfg, tenantID, inv.ID, ref, "payment"); err != nil {
			return "", err
		}
		return resultPaid, nil
	case payment.StatusFailed, payment.StatusExpired, payment.StatusVoided:
		return s.recordPaymentFailure(ctx, cfg, inv, p.Name(), attemptID, orStr(a.FailureCode, a.Status))
	}
	return resultPending, nil
}

// recordPaymentFailure records one failed attempt (once per attempt): a dunning event, an owner notification
// and billing.payment.failed. The invoice stays open (the pay link makes a fresh attempt).
func (s *service) recordPaymentFailure(ctx context.Context, cfg Settings, inv Invoice, provider, attemptID, code string) (string, error) {
	err := s.transition(ctx, inv.TenantID, cfg, func(t *txn) error {
		sub, err := t.sub()
		if err != nil {
			return err
		}
		id := inv.ID
		isNew, err := t.dunning(sub, &id, DunPaymentFailed, 0, map[string]any{"attempt": attemptID, "failure_code": code},
			"payment_failed:"+inv.ID.String()+":"+attemptID)
		if err != nil || !isNew {
			return err
		}
		inc(s.met.failed, inv.Rail)
		if err := t.event(EventPaymentFailed, inv.ID.String(), PaymentFailedEvent{InvoiceID: &id, SubscriptionID: sub.ID,
			Rail: inv.Rail, Provider: provider, FailureCode: code, Currency: inv.Currency, AmountMinor: inv.AmountMinor}); err != nil {
			return err
		}
		return t.notify("payment_failed", SeverityWarning, "Payment did not go through",
			fmt.Sprintf("The payment for invoice %s (%s) did not complete (%s). You can try again from the billing page.",
				inv.Number, inv.Amount().Format(), code), &id, "payment_failed:"+inv.ID.String()+":"+attemptID)
	})
	if err != nil {
		return "", err
	}
	return resultFailed, nil
}

// --- apply a payment -------------------------------------------------------------------------------------------------

// applyInvoicePaid marks an open invoice paid and applies what it pays for, in one platform transaction:
//
//   - subscribe: the plan starts now for one interval (a trial ends; a pending change or cancellation is cleared);
//   - renewal: dunning ends — past_due / grace back to active, a billing suspension is lifted (tenant active
//     again, billing.subscription.reactivated); a period that already ran out restarts at the payment.
//
// Idempotent: an invoice that is no longer open is left alone — except that a provider payment captured for it
// meanwhile (voided by a plan change in another tab, paid by a concurrent attempt) is never dropped silently: it
// is recorded on a voided invoice (payment_ref), audited and surfaced to the owner for a refund or credit.
func (s *service) applyInvoicePaid(ctx context.Context, cfg Settings, tenantID, invoiceID uuid.UUID, ref, reason string) error {
	return s.transition(ctx, tenantID, cfg, func(t *txn) error {
		inv, err := s.st.invoice(t.ctx, t.tx, tenantID, invoiceID, true)
		if err != nil {
			return err
		}
		if inv.Status != InvoiceOpen {
			if reason != "payment" || ref == "" || ref == inv.PaymentRef {
				return nil // a repeat of the payment that closed it, or an operator action
			}
			return s.unappliedPayment(t, inv, ref)
		}
		prev, err := t.sub()
		if err != nil {
			return err
		}
		now := t.now
		inv.Status, inv.PaidAt, inv.PaymentRef = InvoicePaid, &now, ref
		inv.ProviderPayURL, inv.ProviderPayExpires = "", nil
		if err := s.st.updateInvoice(t.ctx, t.tx, inv, now); err != nil {
			return err
		}
		if err := t.event(EventInvoicePaid, inv.ID.String(), invEvent(inv, reason)); err != nil {
			return err
		}
		inc(s.met.paid, inv.Rail)
		next := prev
		switch inv.Kind {
		case KindSubscribe:
			interval := IntervalMonth
			if p, ok := cfg.plan(inv.PlanCode); ok {
				if pr, ok := p.price(inv.Currency); ok {
					interval = pr.Interval
				}
			}
			next.PlanCode, next.AmountMinor, next.Currency, next.Interval = inv.PlanCode, inv.AmountMinor, inv.Currency, interval
			next.Status, next.TrialEnd, next.PendingPlanCode, next.CancelAtPeriodEnd, next.CancelledAt = StatusActive, nil, "", false, nil
			next.CurrentPeriodStart, next.CurrentPeriodEnd = now, addInterval(now, interval)
			next.PastDueSince, next.GraceUntil = nil, nil
			if prev.Status == StatusSuspended && prev.SuspendedByBilling {
				next.SuspendedAt, next.SuspendedByBilling = nil, false
			}
		case KindRenewal:
			if prev.unpaid() {
				next.Status, next.PastDueSince, next.GraceUntil = StatusActive, nil, nil
				if prev.Status == StatusSuspended {
					next.SuspendedAt, next.SuspendedByBilling = nil, false
				}
				if !next.CurrentPeriodEnd.After(now) {
					next.CurrentPeriodStart, next.CurrentPeriodEnd = now, addInterval(now, next.Interval)
				}
			}
		}
		if next != prev {
			if prev.Status == StatusSuspended && !prev.SuspendedByBilling && next.Status != StatusSuspended {
				// an operator suspension stays: the payment is recorded, the status is not lifted by billing
				next.Status = StatusSuspended
			}
			saved, err := t.save(prev, next)
			if err != nil {
				return err
			}
			if err := s.announce(t, prev, saved, "payment"); err != nil {
				return err
			}
		}
		id := inv.ID
		if err := t.notify("invoice_paid", SeverityInfo, "Payment received",
			fmt.Sprintf("Thank you: invoice %s (%s) is paid.", inv.Number, inv.Amount().Format()), &id, "invoice_paid:"+inv.ID.String()); err != nil {
			return err
		}
		return t.audit("billing.invoice.paid", "billing.invoice", inv.ID.String(), map[string]any{"status": InvoiceOpen},
			map[string]any{"status": InvoicePaid, "number": inv.Number, "payment_ref": ref, "reason": reason})
	})
}

// unappliedPayment records money captured for an invoice that was already closed (inside applyInvoicePaid's
// transition). The subscription is not changed: the money is the owner's to be refunded or credited.
func (s *service) unappliedPayment(t *txn, inv Invoice, ref string) error {
	s.d.Log.Error("billing: payment captured for a closed invoice; recorded as unapplied", "tenant_id", inv.TenantID,
		"invoice", inv.Number, "status", inv.Status, "payment_ref", ref)
	before := map[string]any{"status": inv.Status, "payment_ref": inv.PaymentRef}
	if inv.Status == InvoiceVoid && inv.PaymentRef == "" {
		inv.PaymentRef = ref
		if err := s.st.updateInvoice(t.ctx, t.tx, inv, t.now); err != nil {
			return err
		}
	}
	id := inv.ID
	isNew, err := s.st.insertNotification(t.ctx, t.tx, t.tid, Notification{ID: ids.New(), Kind: "payment_unapplied", Severity: SeverityWarning,
		Title: "Payment received for a closed invoice",
		Body: fmt.Sprintf("We received %s for invoice %s, which was already %s. Nothing else was charged; contact Sola support to have it refunded or credited (payment reference %s).",
			inv.Amount().Format(), inv.Number, inv.Status, ref), InvoiceID: &id, Recipients: t.owners, CreatedAt: t.now, dedupe: "payment_unapplied:" + ref})
	if err != nil || !isNew {
		return err // already surfaced (a redelivery of the same payment)
	}
	return t.audit("billing.payment.unapplied", "billing.invoice", inv.ID.String(), before,
		map[string]any{"status": inv.Status, "number": inv.Number, "payment_ref": ref, "amount_minor": inv.AmountMinor, "currency": inv.Currency})
}

// announce publishes the events of a subscription change (prev → next).
func (s *service) announce(t *txn, prev, next Subscription, reason string) error {
	data := subEvent(next, &prev, reason)
	subj := next.ID.String()
	switch {
	case prev.Status == StatusSuspended && next.Status != StatusSuspended:
		if _, err := t.dunning(next, nil, DunReactivated, 0, map[string]any{"reason": reason},
			"reactivated:"+stamp(t.now)); err != nil {
			return err
		}
		inc(t.s.met.transitions, "reactivated")
		return t.event(EventSubscriptionReactivated, subj, data)
	case next.Status == StatusSuspended && prev.Status != StatusSuspended:
		return t.event(EventSubscriptionSuspended, subj, data)
	case next.Status == StatusCancelled && prev.Status != StatusCancelled:
		return t.event(EventSubscriptionCancelled, subj, data)
	case next.Status == StatusPastDue && prev.Status != StatusPastDue && prev.Status != StatusGrace:
		return t.event(EventSubscriptionPastDue, subj, data)
	}
	paidStart := (prev.Status == StatusTrialing || prev.Status == StatusCancelled || prev.AmountMinor == 0) &&
		next.Status == StatusActive && next.AmountMinor > 0
	if paidStart {
		return t.event(EventSubscriptionStarted, subj, data)
	}
	return t.event(EventSubscriptionUpdated, subj, data)
}

// money helper for messages.
func fmtAmount(minor int64, currency string) string { return money.New(minor, currency).Format() }
