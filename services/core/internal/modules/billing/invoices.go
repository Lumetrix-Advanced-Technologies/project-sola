package billing

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Next action types returned to the console.
const (
	NextRedirect = "redirect" // send the owner to URL (provider-hosted page or Owletly pay link)
	NextNone     = "none"
)

// NextAction tells the console what to do after a billing call.
type NextAction struct {
	Type string `json:"type" ts:"'redirect' | 'none'"`
	URL  string `json:"url,omitempty"`
}

// payLinkTTL bounds a pay link: long enough for every dunning reminder and the grace period after them.
const payLinkTTL = 120 * 24 * time.Hour

// returnLinkTTL bounds a provider return link (bKash and hosted checkout sessions expire well before).
const returnLinkTTL = 7 * 24 * time.Hour

// payURL is the invoice's stable public pay link (a fresh provider attempt on every click when the previous
// one expired). It works while the workspace is suspended: paying is how a suspension ends.
func (s *service) payURL(cfg Settings, inv Invoice) string {
	return s.payURLUntil(cfg, inv, inv.DueAt.Add(payLinkTTL))
}

// payURLUntil is a pay link of the invoice that works until exp.
func (s *service) payURLUntil(cfg Settings, inv Invoice, exp time.Time) string {
	if inv.Status != InvoiceOpen || inv.Kind == KindProvider {
		return ""
	}
	tok := signLink(s.d.Config.LinkSecret, linkClaims{K: tokenPay, T: inv.TenantID, I: inv.ID, E: exp.Unix()})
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

// decorate fills the computed fields of invoices for API responses: the pay link, one pay link per provider of a
// wallet rail (?provider=bkash|nagad: the payer's choice; the plain link uses the invoice's last provider, else
// the rail's default), the settlement account and whether the provider waits for the owner's confirmation.
func (s *service) decorate(cfg Settings, invs ...Invoice) []Invoice {
	for i := range invs {
		invs[i].PayURL = s.payURL(cfg, invs[i])
		invs[i].Account = accountOf(invs[i])
		invs[i].ActionRequired = invs[i].needsAction()
		if !invs[i].ActionRequired { // the confirmation link is only shown while the provider waits for it
			invs[i].ActionRequiredAt, invs[i].ActionURL = nil, ""
		}
		invs[i].PayURLs = nil
		if invs[i].PayURL != "" && isWalletRail(invs[i].Rail) {
			invs[i].PayURLs = map[string]string{}
			for _, n := range railProviders(invs[i].Rail) {
				invs[i].PayURLs[n] = invs[i].PayURL + "?provider=" + url.QueryEscape(n)
			}
		}
		s.documentURLs(cfg, &invs[i]) // the Mushak-6.3 PDF links of a Bangladesh invoice (mushak.go)
	}
	return invs
}

// --- issue -------------------------------------------------------------------------------------------------------

// issueInvoice inserts an OPEN invoice for plan p over [start, end) with the next gapless number of the rail
// (inside the transition, so a rollback releases the number too), taxed under the issuer's country-locked regime
// (tax.go), and publishes billing.invoice.issued. A plan purchase (kind subscribe) is strict: a customer abroad
// held for review, or missing buyer details the regime requires, refuses it (422); renewals are always issued
// (the owner is told what is missing). provider carries a provider-managed invoice's own tax (mirror).
func (t *txn) issueInvoice(sub Subscription, kind string, p Plan, price PlanPrice, start, end, dueAt time.Time) (Invoice, error) {
	return t.issue(sub, kind, p, price, start, end, dueAt, nil)
}

func (t *txn) issue(sub Subscription, kind string, p Plan, price PlanPrice, start, end, dueAt time.Time, provider *providerInvoice) (Invoice, error) {
	loc := t.cfg.issuer(sub.Rail).location()
	desc := fmt.Sprintf("%s (%s – %s)", p.Name, start.In(loc).Format("2 Jan 2006"), end.In(loc).Format("2 Jan 2006"))
	return t.issueLines(sub, kind, p.Code, []InvoiceLine{{Description: desc, Quantity: 1, UnitAmountMinor: price.AmountMinor,
		AmountMinor: price.AmountMinor}}, start, end, dueAt, provider)
}

// issueLines is issue with explicit lines (per-module invoices: one line per module, items.go). Lines carry the
// catalogue price as declared (inclusive or net per tax.price_basis); the total is their sum after tax.
func (t *txn) issueLines(sub Subscription, kind, planCode string, lines []InvoiceLine, start, end, dueAt time.Time, provider *providerInvoice) (Invoice, error) {
	is := t.cfg.issuer(sub.Rail)
	var amount int64
	for _, l := range lines {
		amount += l.AmountMinor
	}
	inv := Invoice{ID: ids.New(), TenantID: t.tid, SubscriptionID: sub.ID, Rail: sub.Rail, Kind: kind,
		PlanCode: planCode, PeriodStart: start, PeriodEnd: end, AmountMinor: amount, Currency: sub.Currency,
		Lines:  slices.Clone(lines),
		Status: InvoiceOpen, IssuedAt: t.now, DueAt: dueAt, LegalIssuer: is, Provider: sub.Rail, CreatedAt: t.now, UpdatedAt: t.now}
	if err := t.applyTax(&inv, sub.Contingency != "", kind == KindSubscribe || kind == KindUpgrade || kind == KindTokens, provider); err != nil {
		return Invoice{}, err
	}
	number, err := t.s.st.nextNumber(t.ctx, t.tx, t.cfg.prefix(sub.Rail), is.numberYear(t.now))
	if err != nil {
		return Invoice{}, err
	}
	inv.Number = number
	if provider != nil {
		inv.ProviderInvoiceID = provider.ID
	}
	if err := t.s.st.insertInvoice(t.ctx, t.tx, inv); err != nil {
		return Invoice{}, err
	}
	t.s.documentURLs(t.cfg, &inv) // the Mushak-6.3 PDF links of a Bangladesh invoice ride on the issued event (mushak.go)
	if err := t.event(EventInvoiceIssued, inv.ID.String(), invEvent(inv, kind)); err != nil {
		return Invoice{}, err
	}
	if err := t.queueDocument(inv); err != nil {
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
// provider is the payer's choice among the rail's providers (Bangladesh: bkash or nagad; "" = the invoice's last
// provider when still usable, else the rail's first usable one — pickPayProvider). The open attempt is reused only
// on the same provider; switching opens a new attempt (the old one, if the payer completes it after all, is still
// verified and applied: callbacks name their provider). The provider is called outside any transaction; the
// attempt and its provider are then stored on the invoice if it is still open.
func (s *service) payInvoice(ctx context.Context, tenantID, invoiceID uuid.UUID, provider string) (PayResult, error) {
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
	if inv.Kind == KindProvider && inv.needsAction() {
		// the provider waits for the owner to confirm this renewal (3-D Secure): its hosted invoice page is where that
		// happens (BUG-0567), not the card portal
		return PayResult{Invoice: s.decorate(cfg, inv)[0], NextAction: NextAction{Type: NextRedirect, URL: inv.ActionURL}}, nil
	}
	if inv.Kind == KindTokens {
		if err := s.packSaleErr(ctx, cfg, tenantID); err != nil {
			return PayResult{}, err
		}
	}
	name := accountOf(inv)
	if inv.Kind != KindProvider {
		if name, err = s.pickPayProvider(ctx, cfg, tenantID, inv.Rail, provider, accountOf(inv)); err != nil {
			return PayResult{}, err
		}
		if err := checkPaymentLimit(cfg, inv, name); err != nil {
			return PayResult{}, err
		}
	}
	p, err := s.provider(ctx, cfg, name)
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
	// Reuse the open attempt while its hosted page is still valid (same provider only).
	if inv.PaymentAttemptID != "" && inv.ProviderPayURL != "" && inv.ProviderPayExpires != nil && accountOf(inv) == name &&
		inv.ProviderPayExpires.After(s.now().Add(2*time.Minute)) {
		a, err := p.Retrieve(ctx, inv.PaymentAttemptID)
		if err == nil {
			switch a.Status {
			case payment.StatusRequiresAction, payment.StatusCreated:
				return PayResult{Invoice: s.decorate(cfg, inv)[0], NextAction: NextAction{Type: NextRedirect, URL: inv.ProviderPayURL}}, nil
			case payment.StatusAuthorised, payment.StatusCaptured:
				if _, err := s.verifyInvoicePayment(ctx, tenantID, invoiceID, name, inv.PaymentAttemptID, false); err != nil {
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
	ret := s.returnURL(cfg, tenantID, targetInvoice, inv.ID, name) // the return names the provider (verify on the right one)
	a, err := p.CreatePayment(ctx, payment.PaymentRequest{IdempotencyKey: key, TenantID: tenantID, Owner: payment.OwnerBilling,
		Purpose: payment.PurposeInvoice, Reference: inv.ID.String(), Amount: inv.Due(),
		Description: "Owletly subscription, invoice " + inv.Number,
		LineItems:   []payment.LineItem{{Name: "Owletly " + inv.PlanCode + " " + inv.Number, Quantity: 1, UnitAmount: inv.Due()}},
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
		cur.Provider = name // the settlement account the payer chose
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
	resultDuplicate = "duplicate" // a second subscription cancelled and refunded (BUG-0571)
	resultCancelled = "cancelled"
	// resultUnapplied: money captured on another attempt of an invoice already closed (recorded, owner told)
	resultUnapplied = "unapplied"
)

// verifyInvoicePayment pulls the provider's authoritative state of an invoice's attempt (D-057: never a client
// redirect or an unsigned callback): an approved bKash payment is executed (Capture, ConfirmRequired), a
// captured one whose amount and currency match marks the invoice paid, a failed one is recorded. attemptHint
// is the attempt id a callback named (it must belong to this invoice: reference and tenant are checked on the
// pulled attempt). provider names the provider the attempt was opened with ("" = the invoice's provider): a payer who
// switched from bKash to Nagad may still complete the bKash page, so callbacks verify on their own provider and the
// collecting provider is recorded on the invoice (its settlement account). approved is the callback's (unsigned)
// claim that the payer approved: bKash's query reports an
// approved payment as still open ("Initiated") until it is executed, so a confirm-required provider is asked to
// execute an OPEN attempt on that hint — the provider refuses when the payer did not approve, and only the
// pulled result counts. No transaction is held while the provider is called.
func (s *service) verifyInvoicePayment(ctx context.Context, tenantID, invoiceID uuid.UUID, provider, attemptHint string, approved bool) (string, error) {
	cfg, err := s.settings(ctx)
	if err != nil {
		return "", err
	}
	inv, err := s.readInvoice(ctx, tenantID, invoiceID)
	if err != nil {
		return "", err
	}
	if inv.Status != InvoiceOpen {
		if attemptHint != "" && (inv.Status == InvoicePaid || inv.Status == InvoiceVoid) {
			return s.closedInvoiceCapture(ctx, cfg, tenantID, inv, provider, attemptHint)
		}
		if inv.Status == InvoicePaid {
			return resultPaid, nil
		}
		return resultIgnored, nil
	}
	attemptID := orStr(attemptHint, inv.PaymentAttemptID)
	if attemptID == "" {
		return resultPending, nil
	}
	name := strings.ToLower(strings.TrimSpace(provider))
	if name == "" || !slices.Contains(railProviders(inv.Rail), name) {
		name = accountOf(inv)
	}
	p, err := s.provider(ctx, cfg, name)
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
		// ConfirmOnly: the payer's approval executes the payment and never takes a hold (billing only sells; BUG-0501)
		captured, cerr := p.Capture(ctx, payment.CaptureRequest{ID: a.ID, IdempotencyKey: key, ConfirmOnly: true})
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
		if a.AmountCaptured.Minor != inv.Due().Minor || !strings.EqualFold(a.AmountCaptured.Currency, inv.Currency) {
			s.d.Log.Error("billing: captured amount does not match the invoice", "tenant_id", tenantID, "invoice", inv.Number,
				"captured", a.AmountCaptured.Format(), "amount_due", inv.Due().Format())
			if _, err := s.recordPaymentFailure(ctx, cfg, inv, p.Name(), attemptID, "amount_mismatch"); err != nil {
				return "", err
			}
			return resultMismatch, nil
		}
		ref := orStr(a.ChargeID, a.ID)
		if err := s.applyInvoicePaid(ctx, cfg, tenantID, inv.ID, ref, orStr(a.PaymentID, a.ID), "payment", name); err != nil {
			return "", err
		}
		return resultPaid, nil
	case payment.StatusFailed, payment.StatusExpired, payment.StatusVoided:
		return s.recordPaymentFailure(ctx, cfg, inv, p.Name(), attemptID, orStr(a.FailureCode, a.Status))
	}
	return resultPending, nil
}

// closedInvoiceCapture handles a callback or event naming an attempt of an invoice that is already paid or void
// (2026-12-02, with the payer's choice of bKash or Nagad): a payer who opened Nagad, switched to bKash and paid may
// still complete the Nagad page, and Nagad captures at once. The attempt is only PULLED (never executed: an approved
// bKash payment of a closed invoice is left to expire, so no money is taken): money captured on it, other than the
// payment that closed the invoice, is recorded as unapplied on the account that received it and the owner is told
// (applyInvoicePaid → unappliedPayment, deduplicated by payment reference). Anything else is ignored.
func (s *service) closedInvoiceCapture(ctx context.Context, cfg Settings, tenantID uuid.UUID, inv Invoice, provider, attemptID string) (string, error) {
	closed := map[bool]string{true: resultPaid, false: resultIgnored}[inv.Status == InvoicePaid]
	name := strings.ToLower(strings.TrimSpace(provider))
	if name == "" || !slices.Contains(railProviders(inv.Rail), name) {
		name = accountOf(inv)
	}
	p, err := s.provider(ctx, cfg, name)
	if err != nil {
		return "", err
	}
	a, err := p.Retrieve(ctx, attemptID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return closed, nil
		}
		return "", err
	}
	if a.Reference != inv.ID.String() || (a.Metadata[payment.MetaTenant] != "" && a.Metadata[payment.MetaTenant] != tenantID.String()) {
		return resultIgnored, nil
	}
	switch a.Status {
	case payment.StatusCaptured, payment.StatusPartiallyRefunded, payment.StatusRefunded, payment.StatusDisputed:
	default:
		return closed, nil // not captured: nothing was taken
	}
	ref := orStr(a.ChargeID, a.ID)
	if ref == inv.PaymentRef {
		return closed, nil // the payment that closed it (a redelivery)
	}
	if err := s.applyInvoicePaid(ctx, cfg, tenantID, inv.ID, ref, orStr(a.PaymentID, a.ID), "payment", name); err != nil {
		return "", err
	}
	return resultUnapplied, nil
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
//
// account is the settlement account that received the money (the collecting provider, or the account an operator
// names when marking an invoice paid); "" keeps the invoice's provider. paymentID is the provider's own id of the
// payment when it differs from ref (bKash: ref is the trxID, a refund needs the paymentID); "" for an operator.
func (s *service) applyInvoicePaid(ctx context.Context, cfg Settings, tenantID, invoiceID uuid.UUID, ref, paymentID, reason, account string) error {
	return s.transition(ctx, tenantID, cfg, func(t *txn) error {
		inv, err := s.st.invoice(t.ctx, t.tx, tenantID, invoiceID, true)
		if err != nil {
			return err
		}
		if inv.Status != InvoiceOpen {
			if reason != "payment" || ref == "" || ref == inv.PaymentRef {
				return nil // a repeat of the payment that closed it, or an operator action
			}
			return s.unappliedPayment(t, inv, ref, paymentID, account)
		}
		prev, err := t.sub()
		if err != nil {
			return err
		}
		now := t.now
		if upgradeOutlived(inv, prev) {
			// an upgrade for a period that already renewed (it was not voided in time): never applied to the new period
			if reason != "payment" || ref == "" {
				return apperr.Conflict("invoice_period_ended", "invoice "+inv.Number+" charges for a period that has ended; it cannot be paid")
			}
			if err := t.voidInvoice(inv, VoidPeriodEnded); err != nil {
				return err
			}
			inv.Status, inv.VoidedAt, inv.VoidReason, inv.ProviderPayURL, inv.ProviderPayExpires = InvoiceVoid, &now, VoidPeriodEnded, "", nil
			return s.unappliedPayment(t, inv, ref, paymentID, account)
		}
		inv.Status, inv.PaidAt, inv.PaymentRef = InvoicePaid, &now, ref
		inv.ProviderPayURL, inv.ProviderPayExpires = "", nil
		if account != "" {
			inv.Provider = account
		}
		if err := s.st.updateInvoice(t.ctx, t.tx, inv, now); err != nil {
			return err
		}
		if err := t.event(EventInvoicePaid, inv.ID.String(), invEvent(inv, reason)); err != nil {
			return err
		}
		inc(s.met.paid, inv.Rail)
		next := prev
		if inv.PlanCode == PlanModules && (inv.Kind == KindSubscribe || inv.Kind == KindUpgrade) {
			// per-module invoices (items.go): the purchase starts the modular plan, an upgrade adds its modules
			if _, _, err := t.applyModulesPaid(prev, inv); err != nil {
				return err
			}
			next = prev // applied and announced
		}
		switch {
		case inv.Kind == KindTokens: // a token pack (ADR-0027): its bucket starts now; the subscription is unchanged
			if err := t.grantPack(inv); err != nil {
				return err
			}
		case inv.PlanCode == PlanModules && (inv.Kind == KindSubscribe || inv.Kind == KindUpgrade):
		case inv.Kind == KindSubscribe:
			interval := IntervalMonth
			if p, ok := cfg.plan(inv.PlanCode); ok {
				if pr, ok := p.price(inv.Currency); ok {
					interval = pr.Interval
				}
			}
			// the subscription amount is the price per interval as declared (renewals re-price and re-tax it), never the
			// invoice total: with a tax-exclusive basis that would carry the VAT into MRR net and tax it again
			next.PlanCode, next.AmountMinor, next.Currency, next.Interval = inv.PlanCode, inv.priceMinor(), inv.Currency, interval
			next.Status, next.TrialEnd, next.PendingPlanCode, next.CancelAtPeriodEnd, next.CancelledAt = StatusActive, nil, "", false, nil
			next.CurrentPeriodStart, next.CurrentPeriodEnd = now, addInterval(now, interval)
			next.PastDueSince, next.GraceUntil = nil, nil
			if prev.Status == StatusSuspended && prev.SuspendedByBilling {
				next.SuspendedAt, next.SuspendedByBilling = nil, false
			}
		case inv.Kind == KindRenewal:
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
		if inv.Kind != KindTokens { // the v2 tiers follow the subscription (plan tokens start with a paid plan)
			t.later(func(ctx context.Context) { s.resyncTiers(ctx, tenantID) })
		}
		id := inv.ID
		if err := t.notify("invoice_paid", SeverityInfo, "Payment received",
			fmt.Sprintf("Thank you: invoice %s (%s) is paid.", inv.Number, inv.Amount().Format()), &id, "invoice_paid:"+inv.ID.String()); err != nil {
			return err
		}
		return t.audit("billing.invoice.paid", "billing.invoice", inv.ID.String(), map[string]any{"status": InvoiceOpen},
			map[string]any{"status": InvoicePaid, "number": inv.Number, "payment_ref": ref, "reason": reason, "account": accountOf(inv)})
	})
}

// unappliedPayment records money captured for an invoice that was already closed (inside applyInvoicePaid's
// transition). The subscription is not changed: the money is the owner's to be refunded or credited.
func (s *service) unappliedPayment(t *txn, inv Invoice, ref, paymentID, account string) error {
	account = orStr(account, accountOf(inv))
	s.d.Log.Error("billing: payment captured for a closed invoice; recorded as unapplied", "tenant_id", inv.TenantID,
		"invoice", inv.Number, "status", inv.Status, "payment_ref", ref, "account", account)
	before := map[string]any{"status": inv.Status, "payment_ref": inv.PaymentRef}
	if inv.Status == InvoiceVoid && inv.PaymentRef == "" {
		inv.PaymentRef, inv.Provider = ref, account
		if err := s.st.updateInvoice(t.ctx, t.tx, inv, t.now); err != nil {
			return err
		}
	}
	id := inv.ID
	isNew, err := s.st.insertNotification(t.ctx, t.tx, t.tid, Notification{ID: ids.New(), Kind: "payment_unapplied", Severity: SeverityWarning,
		Title: "Payment received for a closed invoice",
		Body: fmt.Sprintf("We received %s for invoice %s, which was already %s. Nothing else was charged; it will be refunded to the %s it came from unless you ask Owletly support in writing for a credit instead (payment reference %s).",
			inv.Amount().Format(), inv.Number, inv.Status, payerText(account), ref), InvoiceID: &id, Recipients: t.owners, CreatedAt: t.now, dedupe: "payment_unapplied:" + ref})
	if err != nil || !isNew {
		return err // already surfaced (a redelivery of the same payment)
	}
	if err := t.audit("billing.payment.unapplied", "billing.invoice", inv.ID.String(), before,
		map[string]any{"status": inv.Status, "number": inv.Number, "payment_ref": ref, "amount_minor": inv.AmountMinor, "currency": inv.Currency,
			"account": account}); err != nil {
		return err
	}
	// P2-09 option 1: the extra money goes back to the paying wallet (refunds.go)
	pid := paymentID
	if pid == ref {
		pid = ""
	}
	return t.owe(PaymentRefund{Reason: RefundClosedInvoice, Provider: account, PaymentRef: ref, ProviderPaymentID: pid, InvoiceID: &id,
		AmountMinor: inv.Due().Minor, Currency: inv.Currency})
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
