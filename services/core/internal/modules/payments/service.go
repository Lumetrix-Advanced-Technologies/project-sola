package payments

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

func newID() uuid.UUID { return ids.New() }

type metrics struct {
	created   *prometheus.CounterVec // provider, purpose
	finished  *prometheus.CounterVec // provider, status
	webhooks  *prometheus.CounterVec // provider, result
	refunds   *prometheus.CounterVec // provider, status
	errors    *prometheus.CounterVec // provider, op
	mismatch  *prometheus.CounterVec // provider
	lateCapts *prometheus.CounterVec // provider
}

type service struct {
	d      *module.Deps
	tokens tokenSigner
	met    metrics
	// beforeManualFinish, when set (tests only, SetBeforeManualFinishForTest), runs in a manual refund's confirm or cancel
	// between its read and finishRefund: the window a concurrent confirm or cancel can win (BUG-0547).
	beforeManualFinish func(refundID uuid.UUID)
}

func newService(d *module.Deps) *service {
	s := &service{d: d, tokens: newTokenSigner(d.Config.LinkSecret, d.Config.LinkSecretPrevious...)}
	if d.Metrics != nil {
		s.met = metrics{
			created:   d.Metrics.Counter(ModuleID, "attempts_created_total", "Payment attempts created", "provider", "purpose"),
			finished:  d.Metrics.Counter(ModuleID, "attempts_finished_total", "Payment attempts that reached captured or a final status", "provider", "status"),
			webhooks:  d.Metrics.Counter(ModuleID, "webhooks_total", "Provider webhooks by result", "provider", "result"),
			refunds:   d.Metrics.Counter(ModuleID, "refunds_total", "Refunds by result", "provider", "status"),
			errors:    d.Metrics.Counter(ModuleID, "provider_errors_total", "Provider call failures", "provider", "op"),
			mismatch:  d.Metrics.Counter(ModuleID, "amount_mismatch_total", "Provider records whose amount or currency disagreed with the attempt, not applied (one that says money was taken counts once per open attempt: it is then held for review)", "provider"),
			lateCapts: d.Metrics.Counter(ModuleID, "late_captures_total", "Captures reported after the attempt was closed", "provider"),
		}
	}
	return s
}

func inc(c *prometheus.CounterVec, labels ...string) {
	if c != nil {
		c.WithLabelValues(labels...).Inc()
	}
}

func (s *service) now() time.Time { return s.d.Clock.Now().UTC() }

func auditEntry(tenantID uuid.UUID, action, resource, id string, before, after any) audit.Entry {
	t := tenantID
	return audit.Entry{TenantID: &t, Action: action, Resource: resource, ResourceID: id, Before: before, After: after}
}

func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ, subject string, payload any) error {
	evt, err := events.New(tenantID, typ, subject, payload)
	if err != nil {
		return err
	}
	return s.d.Bus.PublishTx(ctx, tx, evt)
}

// pendingEvent is an event to publish in the transaction that caused it.
type pendingEvent struct {
	typ     string
	subject string
	payload any
}

// --- create -------------------------------------------------------------------------------------------------------

var refTypeRe = regexp.MustCompile(`^[a-z][a-z0-9]*\.[a-z][a-z0-9_]*$`)

// checkURL validates an absolute http(s) URL (no credentials in it).
func checkURL(field, raw string, required bool) (apperr.FieldError, bool) {
	if raw == "" && !required {
		return apperr.FieldError{}, true
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || len(raw) > 2000 || u.User != nil {
		return apperr.Field(field, "invalid_url", "an absolute http(s) URL (≤ 2000 characters) is required"), false
	}
	return apperr.FieldError{}, true
}

// normalize validates a payment request and cleans its free text (card-like numbers are redacted: they never
// reach a provider, a log or the database).
func normalize(in contracts.PaymentRequest) (contracts.PaymentRequest, error) {
	var fes []apperr.FieldError
	in.Purpose = strings.TrimSpace(in.Purpose)
	if in.Purpose != contracts.PaymentPurposeOrderPrepayment && in.Purpose != contracts.PaymentPurposeAdvanceFee {
		fes = append(fes, apperr.Field("purpose", "invalid", "order_prepayment | advance_fee"))
	}
	in.RefType = strings.TrimSpace(in.RefType)
	if !refTypeRe.MatchString(in.RefType) || len(in.RefType) > 60 {
		fes = append(fes, apperr.Field("ref_type", "invalid", `"<module>.<entity>", e.g. "sales.order"`))
	}
	if in.RefID == uuid.Nil {
		fes = append(fes, apperr.Field("ref_id", "required", "the referenced document id is required"))
	}
	in.Amount.Currency = strings.ToUpper(strings.TrimSpace(in.Amount.Currency))
	if in.Amount.Minor <= 0 {
		fes = append(fes, apperr.Field("amount", "invalid", "must be > 0"))
	}
	if len(in.Amount.Currency) != 3 {
		fes = append(fes, apperr.Field("amount.currency", "invalid", "ISO 4217 currency code"))
	}
	in.IdempotencyKey = strings.TrimSpace(in.IdempotencyKey)
	if in.IdempotencyKey == "" || len(in.IdempotencyKey) > 200 {
		fes = append(fes, apperr.Field("idempotency_key", "required", "1–200 characters"))
	}
	if fe, ok := checkURL("return_url", in.ReturnURL, true); !ok {
		fes = append(fes, fe)
	}
	if fe, ok := checkURL("cancel_url", in.CancelURL, false); !ok {
		fes = append(fes, fe)
	}
	in.Provider = strings.ToLower(strings.TrimSpace(in.Provider))
	if len(fes) > 0 {
		return in, apperr.Invalid("invalid payment request", fes...)
	}
	in.Description = truncate(redactCards(strings.TrimSpace(in.Description)), 200)
	in.Customer.Name = truncate(redactCards(strings.TrimSpace(in.Customer.Name)), 120)
	in.Customer.Email = truncate(strings.TrimSpace(in.Customer.Email), 200)
	in.Customer.Phone = truncate(strings.TrimSpace(in.Customer.Phone), 20)
	return in, nil
}

// requestHash fingerprints what makes two requests "the same" for idempotency (never the payer's details).
func requestHash(in contracts.PaymentRequest) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{in.Purpose, in.RefType, in.RefID.String(),
		fmt.Sprint(in.Amount.Minor), in.Amount.Currency, in.Provider, in.ReturnURL, in.CancelURL}, "\x1f")))
	return hex.EncodeToString(sum[:16])
}

// CreatePayment implements contracts.Payments (createdBy names the caller for the audit trail).
func (s *service) CreatePayment(ctx context.Context, tenantID uuid.UUID, in contracts.PaymentRequest, createdBy string) (Attempt, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return Attempt{}, err
	}
	in, err := normalize(in)
	if err != nil {
		return Attempt{}, err
	}
	hash := requestHash(in)
	if a, found, err := s.byIdempotencyKey(ctx, tenantID, in.IdempotencyKey); err != nil {
		return Attempt{}, err
	} else if found {
		return s.replay(ctx, tenantID, a, hash, in)
	}

	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return Attempt{}, err
	}
	// the card contingency's providers only while its switch is on; an operator override narrows them (BUG-0481)
	if prof.Pack, err = s.effectivePack(ctx, tenantID, prof.Pack); err != nil {
		return Attempt{}, err
	}
	name := in.Provider
	if name == "" {
		name = prof.Pack.DefaultCheckoutProvider()
		if name == "" {
			if w := prof.Pack.CheckoutPaymentProvidersWithheld; len(w) > 0 { // the override withholds every provider
				return Attempt{}, providerUnavailable(w[0], prof.Pack)
			}
			return Attempt{}, providerUnavailable("(none)", prof.Pack)
		}
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Attempt{}, err
	}
	var acct *ProviderAccount
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		a, ok, err := getAccount(ctx, tx, name, false)
		if ok {
			acct = &a
		}
		return err
	}); err != nil {
		return Attempt{}, err
	}
	rail := s.railState(ctx, tenantID, name, cfg, prof, acct)
	if err := rail.gate(prof.Pack); err != nil {
		return Attempt{}, err
	}
	client, err := s.client(ctx, tenantID, name, cfg, acct)
	if err != nil {
		return Attempt{}, err
	}
	if !client.Capabilities().SupportsCurrency(in.Amount.Currency) {
		return Attempt{}, apperr.From(contracts.ErrCurrencyUnsupported).WithMessage("%s does not take payments in %s", name, in.Amount.Currency)
	}
	if err := s.checkAgainstRef(ctx, tenantID, in); err != nil {
		return Attempt{}, err
	}

	now := s.now()
	exp := now.Add(time.Duration(cfg.AttemptTTLMinutes) * time.Minute)
	a := Attempt{ID: newID(), Purpose: in.Purpose, RefType: in.RefType, RefID: in.RefID, Provider: name, Mode: rail.Mode,
		Status: stCreated, Amount: money.New(in.Amount.Minor, in.Amount.Currency), NextAction: contracts.PaymentNextAction{Type: contracts.PaymentNextNone},
		Description: in.Description, ReturnURL: in.ReturnURL, CancelURL: in.CancelURL, ExpiresAt: &exp, CreatedBy: truncate(createdBy, 200),
		CreatedAt: now, UpdatedAt: now, Version: 1, idemKey: in.IdempotencyKey, requestHash: hash}
	a.ApplicationFee = money.Zero(a.Amount.Currency) // always zero: Owletly takes no cut of a buyer's payment (D-587)
	a.providerAPI = clientAPI(name, client)          // the API it is made on stays its own (BUG-0501 review: clientForAttempt)
	if a.Description == "" {
		a.Description = orDefault(cfg.StatementDescriptor, prof.Name)
	}
	for try := 0; ; try++ {
		err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			n, err := nextAttemptNumber(ctx, tx, a.Purpose, a.RefType, a.RefID)
			if err != nil {
				return err
			}
			a.Number = n
			if a.providerIdemKey, err = payment.IdempotencyKey(tenantID, a.Purpose, a.RefID.String(), n, ""); err != nil {
				return err
			}
			return insertAttempt(ctx, tx, tenantID, a)
		})
		if err == nil {
			break
		}
		if !apperr.IsConflict(err) || try >= 3 {
			return Attempt{}, err
		}
		// a concurrent request with the same key won the insert: replay it
		if prev, found, ferr := s.byIdempotencyKey(ctx, tenantID, in.IdempotencyKey); ferr == nil && found {
			return s.replay(ctx, tenantID, prev, hash, in)
		}
	}
	inc(s.met.created, name, a.Purpose)
	return s.submit(ctx, tenantID, a, client, cfg, in.Customer)
}

func (s *service) byIdempotencyKey(ctx context.Context, tenantID uuid.UUID, key string) (Attempt, bool, error) {
	var a Attempt
	var found bool
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		a, found, err = getAttemptByIdem(ctx, tx, key)
		return err
	})
	return a, found, err
}

// replay answers a repeated CreatePayment: the same request returns the same attempt (resuming the provider
// call when the first try never reached the provider); a different request with the same key is refused.
func (s *service) replay(ctx context.Context, tenantID uuid.UUID, a Attempt, hash string, in contracts.PaymentRequest) (Attempt, error) {
	if a.requestHash != hash {
		return Attempt{}, contracts.ErrPaymentIdempotencyReused
	}
	if a.Status == stCreated && a.ProviderRef == "" {
		client, err := s.clientForAttempt(ctx, tenantID, a)
		if err != nil {
			return Attempt{}, err
		}
		cfg, err := s.settings(ctx, tenantID)
		if err != nil {
			return Attempt{}, err
		}
		return s.submit(ctx, tenantID, a, client, cfg, in.Customer)
	}
	return a, nil
}

// checkAgainstRef validates the amount against the referenced document where payments can read it: a sales
// order must exist, be in the same currency, and the amount plus what is already paid online must not exceed
// the order total. Callers (checkout, sales, shield) own the order truth and compute the amount; this is the
// defence that a wrong or tampered amount never reaches a provider.
func (s *service) checkAgainstRef(ctx context.Context, tenantID uuid.UUID, in contracts.PaymentRequest) error {
	if in.RefType != "sales.order" {
		return nil
	}
	orders, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil {
		return apperr.Unavailable("orders_unavailable", "orders are not available to validate the payment amount")
	}
	o, err := orders.GetOrder(ctx, tenantID, in.RefID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return apperr.Unprocessable("ref_not_found", "the referenced order does not exist")
		}
		return err
	}
	if !strings.EqualFold(o.Currency, in.Amount.Currency) {
		return apperr.From(contracts.ErrAmountMismatch).WithMessage("the order is in %s, the payment in %s", o.Currency, in.Amount.Currency)
	}
	var paid map[string]int64
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		paid, err = paidForRef(ctx, tx, in.RefType, in.RefID)
		return err
	}); err != nil {
		return err
	}
	if in.Amount.Minor+paid[strings.ToUpper(in.Amount.Currency)] > o.Totals.Total.Minor {
		return apperr.From(contracts.ErrAmountMismatch).WithMessage("the amount exceeds what the order still allows online (total %s)", o.Totals.Total.Format()).
			WithMeta("order_total", o.Totals.Total)
	}
	return nil
}

// returnURL is where the provider sends the payer back to (our public return endpoint).
func (s *service) returnURL(cfg Settings, tenantID, attemptID uuid.UUID) string {
	return strings.TrimRight(cfg.ReturnBaseURL, "/") + "/public/v1/" + ModuleID + "/return/" + s.tokens.issue(tenantID, attemptID)
}

// providerExpiry clamps the hosted session's lifetime to what the provider accepts (Stripe Checkout: 30 min to
// 24 h after creation); Owletly still closes the attempt at its own expiry (the expire job voids the session).
func providerExpiry(provider string, now time.Time, ours time.Time) time.Time {
	if provider == countrypack.ProviderStripe {
		minT, maxT := now.Add(31*time.Minute), now.Add(23*time.Hour+50*time.Minute)
		if ours.Before(minT) {
			return minT
		}
		if ours.After(maxT) {
			return maxT
		}
	}
	return ours
}

// submit opens the hosted session at the provider (outside any transaction) and records the result.
func (s *service) submit(ctx context.Context, tenantID uuid.UUID, a Attempt, client payment.Provider, cfg Settings, payer contracts.PaymentCustomer) (Attempt, error) {
	ret := s.returnURL(cfg, tenantID, a.ID)
	req := payment.PaymentRequest{IdempotencyKey: a.providerIdemKey, TenantID: tenantID, Owner: payment.OwnerPayments,
		Purpose: a.Purpose, Reference: a.ID.String(), Amount: a.Amount, Description: a.Description,
		Payer:     payment.Payer{Name: payer.Name, Email: payer.Email, Phone: payer.Phone},
		ReturnURL: ret, CancelURL: ret + "?cancelled=1", CaptureMethod: payment.CaptureAutomatic,
		Metadata: map[string]string{"owletly_attempt": a.ID.String(), "owletly_ref_type": a.RefType, "owletly_ref_id": a.RefID.String()}}
	if a.ExpiresAt != nil && client.Capabilities().HostedCheckout && a.Provider != countrypack.ProviderBkash {
		req.ExpiresAt = providerExpiry(a.Provider, s.now(), *a.ExpiresAt)
	}
	remote, err := client.CreatePayment(ctx, req)
	if err != nil {
		inc(s.met.errors, a.Provider, "create")
		if payment.IsRetryable(err) {
			// the attempt stays `created`: a retry with the same idempotency key resumes it (the provider
			// idempotency key makes the provider return the same session)
			return Attempt{}, apperr.Unavailable("provider_unavailable", "the payment provider is not reachable; retry with the same idempotency key").Wrap(err)
		}
		e := apperr.From(err)
		if _, ferr := s.fail(ctx, tenantID, a.ID, orDefault(e.Code, "provider_rejected"), e.Message); ferr != nil {
			return Attempt{}, ferr
		}
		return Attempt{}, err
	}
	var out Attempt
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := getAttempt(ctx, tx, a.ID, true)
		if err != nil {
			return err
		}
		if cur.ProviderRef != "" && cur.ProviderRef != remote.ID {
			return apperr.Conflict("provider_ref_conflict", "the attempt is already linked to another provider session")
		}
		now := s.now()
		first := cur.ProviderRef == ""
		cur.ProviderRef = remote.ID
		if remote.PaymentID != "" {
			cur.ProviderPaymentID = remote.PaymentID
		}
		cur.Mode = orDefault(remote.Mode, cur.Mode)
		if cur.Status == stCreated {
			cur.Status = stRequiresAction
		}
		if remote.NextAction.Type == payment.NextActionRedirect && remote.NextAction.URL != "" {
			cur.NextAction = contracts.PaymentNextAction{Type: contracts.PaymentNextRedirect, URL: remote.NextAction.URL}
		}
		evs, err := s.transition(ctx, tx, tenantID, &cur, remote, now)
		if err != nil {
			if errors.Is(err, contracts.ErrAmountMismatch) {
				s.noteMismatch(tenantID, cur, remote)
			}
			return err
		}
		if err := updateAttempt(ctx, tx, &cur, now); err != nil {
			return err
		}
		if first {
			evs = append([]pendingEvent{{contracts.EventPaymentCreated, cur.ID.String(), cur.event()}}, evs...)
			if err := s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.attempt.created", "payments.attempt", cur.ID.String(), nil,
				map[string]any{"purpose": cur.Purpose, "ref_type": cur.RefType, "ref_id": cur.RefID, "provider": cur.Provider,
					"amount": cur.Amount, "number": cur.Number})); err != nil {
				return err
			}
		}
		out = cur
		return s.emit(ctx, tx, tenantID, cur, evs)
	})
	return out, err
}

// fail closes an attempt the provider refused to open.
func (s *service) fail(ctx context.Context, tenantID, id uuid.UUID, code, msg string) (Attempt, error) {
	var out Attempt
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		a, err := getAttempt(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if !openStatus(a.Status) {
			out = a
			return nil
		}
		now := s.now()
		a.Status, a.FailureCode, a.FailureMessage, a.FinishedAt = stFailed, code, redactCards(msg), &now
		a.NextAction = contracts.PaymentNextAction{Type: contracts.PaymentNextNone}
		if err := updateAttempt(ctx, tx, &a, now); err != nil {
			return err
		}
		out = a
		inc(s.met.finished, a.Provider, a.Status)
		return s.emit(ctx, tx, tenantID, a, []pendingEvent{{contracts.EventPaymentFailed, a.ID.String(), a.event()}})
	})
	return out, err
}

func (s *service) emit(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a Attempt, evs []pendingEvent) error {
	for _, e := range evs {
		payload := e.payload
		if pe, ok := payload.(contracts.PaymentEvent); ok { // payment events carry the attempt's final state of this tx
			refund := pe.Refund
			pe = a.event()
			pe.Refund = refund
			payload = pe
		}
		if err := s.publish(ctx, tx, tenantID, e.typ, e.subject, payload); err != nil {
			return err
		}
	}
	return nil
}

// --- pull-to-verify: applying the provider's authoritative state ----------------------------------------------------

// applyRemote moves an attempt to the provider's record (a Retrieve / Capture / Void result). It is the only
// way an attempt becomes paid: never from a client redirect.
func (s *service) applyRemote(ctx context.Context, tenantID, attemptID uuid.UUID, remote payment.Attempt) (Attempt, error) {
	var out Attempt
	var refused error // transition refused the record (ErrAmountMismatch): returned once the hold is committed
	count := false
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		a, err := getAttempt(ctx, tx, attemptID, true)
		if err != nil {
			return err
		}
		now := s.now()
		evs, err := s.transition(ctx, tx, tenantID, &a, remote, now)
		if errors.Is(err, contracts.ErrAmountMismatch) {
			// transition refuses before changing anything, so a is still the row this transaction locked: the hold is
			// judged and written against the very state that refused the record (no capture can slip in between)
			refused = err
			var closed bool
			count, closed, err = s.holdForReview(ctx, tx, tenantID, &a, remote, now)
			out = a
			if err != nil || !closed {
				return err
			}
			refused = nil // the record ended the attempt (refunded in full at the provider): closed, not refused
			return s.emit(ctx, tx, tenantID, a, []pendingEvent{{contracts.EventPaymentFailed, a.ID.String(), contracts.PaymentEvent{}}})
		}
		if err != nil {
			return err
		}
		a.LastSyncedAt, a.syncFailures = &now, 0
		if err := updateAttempt(ctx, tx, &a, now); err != nil {
			return err
		}
		out = a
		return s.emit(ctx, tx, tenantID, a, evs)
	})
	if err != nil {
		return out, err
	}
	if count {
		s.noteMismatch(tenantID, out, remote)
	}
	return out, refused
}

// holdForReview runs in applyRemote's transaction (row a locked) when transition refused the provider's record of a
// (a different amount or currency, or a payment without its amount), and reports whether the record is to be counted
// and logged (noteMismatch, after the commit) and whether it closed the attempt (applyRemote then emits
// payments.payment.failed). BUG-1006: the refusal rolled everything back, so the expire and reconcile jobs pulled the
// same open attempt on every run (on bKash, Nagad and SSLCommerz, which cannot void, the expire job failed for the
// tenant every minute), health counted it as overdue and payments_amount_mismatch_total counted pulls.
//
// On an OPEN attempt the record decides, and every change is audited; nothing is applied or dropped:
//   - money taken and kept (keepsMoney: a paid status other than refunded in full; a paid record without its amount
//     too, unless the provider says nothing was charged): the attempt is held for review once (failure_code
//     amount_mismatch and its pull time; audit payments.attempt.needs_review; counted once). The jobs skip it
//     (dueOpenAttempts, staleOpenAttempts, payments.due_tenants), closeOpen pulls it first on every provider, and health
//     reports it under review_attempts. It stays open: a matching record (a webhook, the merchant's sync, ops'
//     payments.reconcile_provider) still applies as usual and ends the hold (transition), and an operator who has
//     settled it with the merchant closes it (payments.resolve_review, resolveReview);
//   - money taken and refunded in full (StatusRefunded): nothing is kept against the attempt and that provider payment
//     can no longer pay it, so it closes as failed with failure_code amount_mismatch kept (audit
//     payments.attempt.review_closed, resolution refunded_at_provider). A merchant who refunds a payment of the wrong
//     amount thereby ends its review;
//   - no money taken (an unpaid record of another amount, a Stripe session with nothing to charge: BUG-0473): nothing
//     is held and a hold ends (audit payments.attempt.review_released); the attempt keeps its expiry and closes at it
//     as usual (closeOpen does not apply such a record). It is counted each time it is reported.
//
// A record of a closed attempt changes nothing and is counted each time it is reported (the jobs never pull those).
func (s *service) holdForReview(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a *Attempt, remote payment.Attempt, now time.Time) (count, closed bool, err error) {
	if !openStatus(a.Status) {
		return true, false, nil
	}
	held := a.held()
	after := map[string]any{"reason": failureAmountMismatch, "provider": a.Provider, "status": a.Status, "amount": a.Amount,
		"remote_status": remote.Status, "remote_amount": remote.Amount, "remote_captured": remote.AmountCaptured,
		"remote_refunded": remote.AmountRefunded}
	var action string
	switch {
	case keepsMoney(remote):
		if held {
			return false, false, nil // held already: counted once
		}
		action = "payments.attempt.needs_review"
		a.FailureCode, a.FailureMessage = failureAmountMismatch, "the provider's record disagrees with this payment (amount or currency): needs review"
		if remote.Amount.Minor <= 0 && remote.AmountCaptured.Minor <= 0 {
			a.FailureMessage = "the provider reports this payment as paid but not its amount: needs review"
		}
	case movedMoney(remote): // refunded in full at the provider
		action, closed = "payments.attempt.review_closed", true
		after["resolution"], after["was_held"] = "refunded_at_provider", held
		a.Status, a.FinishedAt = stFailed, &now
		a.FailureCode = failureAmountMismatch
		a.FailureMessage = "the provider took another amount or currency for this payment and refunded it in full"
		a.NextAction = contracts.PaymentNextAction{Type: contracts.PaymentNextNone}
		inc(s.met.finished, a.Provider, stFailed)
	case held: // the provider no longer says money was taken
		action = "payments.attempt.review_released"
		a.FailureCode, a.FailureMessage = "", ""
	default:
		return true, false, nil
	}
	a.LastSyncedAt, a.syncFailures = &now, 0
	if err := updateAttempt(ctx, tx, a, now); err != nil {
		return false, false, err
	}
	return !held, closed, s.d.Audit.Record(ctx, tx, auditEntry(tenantID, action, "payments.attempt", a.ID.String(), nil, after))
}

// held reports whether a is an open attempt held for review (holdForReview, BUG-1006).
func (a Attempt) held() bool { return openStatus(a.Status) && a.FailureCode == failureAmountMismatch }

// noteMismatch counts and logs a provider record that disagrees with attempt a (not applied).
func (s *service) noteMismatch(tenantID uuid.UUID, a Attempt, remote payment.Attempt) {
	inc(s.met.mismatch, a.Provider)
	s.d.Log.Error("payments: provider record disagrees with the attempt; not applied", "tenant_id", tenantID, "attempt_id", a.ID,
		"provider", a.Provider, "status", a.Status, "remote_status", remote.Status, "amount", a.Amount.Minor,
		"remote_amount", remote.Amount.Minor, "remote_currency", remote.Amount.Currency, "remote_captured", remote.AmountCaptured.Minor)
}

func sanitizeMethod(pm *payment.PaymentMethod) *payment.PaymentMethod {
	if pm == nil {
		return nil
	}
	last4 := pm.Last4
	if len(last4) > 4 {
		last4 = last4[len(last4)-4:]
	}
	return &payment.PaymentMethod{Type: truncate(pm.Type, 30), Brand: truncate(pm.Brand, 30), Last4: last4, ExpMonth: pm.ExpMonth, ExpYear: pm.ExpYear}
}

// statusFromAmounts is the paid status implied by the amounts (the caller handles disputes).
func statusFromAmounts(a *Attempt) string {
	switch {
	case a.AmountCaptured.Minor > 0 && a.AmountRefunded.Minor+a.AmountDisputeLost.Minor >= a.AmountCaptured.Minor:
		return stRefunded
	case a.AmountRefunded.Minor > 0:
		return stPartiallyRefunded
	}
	return stCaptured
}

// transition applies remote onto a (row locked by the caller) and returns the events it implies. Rules:
//   - amount or currency disagreeing with the attempt → ErrAmountMismatch, nothing changes (applyRemote then holds an
//     open attempt the record says money was taken on for review, in the same transaction: holdForReview); a record
//     that agrees ends such a hold;
//   - regressions are ignored (a captured attempt never goes back to requires_action);
//   - money the provider reports captured is always recorded, even after Owletly closed the attempt
//     (late capture: flagged, never silently dropped);
//   - disputes are driven by dispute events only (Stripe keeps a charge "disputed" after the dispute closes);
//   - refunded amounts beyond Owletly's record settle pending refunds first, then become provider-made refunds; the
//     provider's refunded amount never includes a lost dispute (payment.Attempt, BUG-0442), so it is compared with
//     Owletly's refunds alone.
func (s *service) transition(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a *Attempt, r payment.Attempt, now time.Time) ([]pendingEvent, error) {
	cur := a.Amount.Currency
	// a mismatch is counted and logged by the caller (noteMismatch, holdForReview: BUG-1006); nothing below runs
	if (r.Amount.Currency != "" && !strings.EqualFold(r.Amount.Currency, cur)) || (r.Amount.Minor > 0 && r.Amount.Minor != a.Amount.Minor) ||
		r.AmountCaptured.Minor > a.Amount.Minor {
		return nil, apperr.From(contracts.ErrAmountMismatch).WithMessage("the provider reports a different amount or currency for this payment")
	}
	// a first capture must carry its amount: a paid record with no positive amount (a Stripe Checkout Session
	// no_payment_required with amount_total 0, a wallet query without the amount) is never recorded as the full
	// attempt amount (BUG-0473)
	if paidRemote(r.Status) && a.AmountCaptured.Minor == 0 && r.Amount.Minor <= 0 && r.AmountCaptured.Minor <= 0 {
		return nil, apperr.From(contracts.ErrAmountMismatch).WithMessage("the provider reports a payment with no amount")
	}
	// the provider's record agrees again, whatever its status (an authorisation too): a review hold ends, so the jobs
	// expire, void or pull the attempt as usual (BUG-1006); the branches below may set a failure code of their own
	if a.FailureCode == failureAmountMismatch {
		a.FailureCode, a.FailureMessage = "", ""
	}
	if r.PaymentID != "" && r.PaymentID != a.ProviderRef {
		a.ProviderPaymentID = r.PaymentID
	}
	if r.ChargeID != "" {
		a.ProviderChargeID = r.ChargeID
	}
	if pm := sanitizeMethod(r.PaymentMethod); pm != nil {
		a.PaymentMethod = pm
	}
	if r.Fee != nil && strings.EqualFold(r.Fee.Currency, cur) {
		f := money.New(r.Fee.Minor, cur)
		a.Fee = &f
	}
	if r.Settlement != nil {
		a.Settlement = &contracts.Settlement{Gross: r.Settlement.Gross, Fee: r.Settlement.Fee, Net: r.Settlement.Net, ExchangeRate: r.Settlement.ExchangeRate}
	}
	var evs []pendingEvent
	finish := func(status, evType string) {
		a.Status = status
		a.FinishedAt = &now
		a.NextAction = contracts.PaymentNextAction{Type: contracts.PaymentNextNone}
		inc(s.met.finished, a.Provider, status)
		evs = append(evs, pendingEvent{evType, a.ID.String(), contracts.PaymentEvent{}})
	}
	switch r.Status {
	case payment.StatusCreated, payment.StatusRequiresAction:
		if openStatus(a.Status) {
			if a.Status == stCreated {
				a.Status = stRequiresAction
			}
			a.FailureCode, a.FailureMessage = r.FailureCode, redactCards(r.FailureMessage) // informational: the payer may retry
		}
	case payment.StatusAuthorised:
		if a.Status == stCreated || a.Status == stRequiresAction {
			a.Status, a.AuthorisedAt = stAuthorised, &now
		}
	case payment.StatusCaptured, payment.StatusPartiallyRefunded, payment.StatusRefunded, payment.StatusDisputed:
		if a.AmountCaptured.Minor == 0 {
			if !openStatus(a.Status) {
				a.LateCapture = true
				inc(s.met.lateCapts, a.Provider)
				s.d.Log.Warn("payments: capture reported after the attempt was closed; recording the money", "tenant_id", tenantID,
					"attempt_id", a.ID, "provider", a.Provider, "closed_as", a.Status)
			}
			captured := r.AmountCaptured.Minor
			if captured <= 0 {
				captured = r.Amount.Minor // the provider's own amount (positive and equal to the attempt's: checked above)
			}
			a.AmountCaptured = money.New(captured, cur)
			a.CapturedAt = r.CapturedAt
			if a.CapturedAt == nil {
				a.CapturedAt = &now
			}
			a.Status, a.FinishedAt, a.FailureCode, a.FailureMessage = stCaptured, nil, "", ""
			a.NextAction = contracts.PaymentNextAction{Type: contracts.PaymentNextNone}
			inc(s.met.finished, a.Provider, stCaptured)
			evs = append(evs, pendingEvent{contracts.EventPaymentCaptured, a.ID.String(), contracts.PaymentEvent{}})
		} else if r.AmountCaptured.Minor > a.AmountCaptured.Minor {
			a.AmountCaptured = money.New(r.AmountCaptured.Minor, cur)
		}
		if a.Status != stDisputed {
			delta := r.AmountRefunded.Minor - a.AmountRefunded.Minor
			if delta > 0 {
				revs, err := s.settleRefunds(ctx, tx, tenantID, a, delta, now)
				if err != nil {
					return nil, err
				}
				evs = append(evs, revs...)
			}
			a.Status = statusFromAmounts(a)
			if a.Status == stRefunded && a.FinishedAt == nil {
				a.FinishedAt = &now
			}
		}
	case payment.StatusFailed:
		if openStatus(a.Status) {
			a.FailureCode, a.FailureMessage = orDefault(r.FailureCode, "failed"), redactCards(r.FailureMessage)
			if r.FailureCode == "customer_cancelled" {
				finish(stCancelled, contracts.EventPaymentCancelled)
			} else {
				finish(stFailed, contracts.EventPaymentFailed)
			}
		}
	case payment.StatusExpired:
		if openStatus(a.Status) {
			finish(stExpired, contracts.EventPaymentExpired)
		}
	case payment.StatusVoided:
		if openStatus(a.Status) {
			finish(stVoided, contracts.EventPaymentCancelled)
		}
	}
	a.recompute()
	return evs, nil
}

// settleRefunds books delta minor units refunded at the provider: Owletly's pending refunds first (oldest first),
// then the rest as a refund made outside Owletly (e.g. in the provider's dashboard).
func (s *service) settleRefunds(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, a *Attempt, delta int64, now time.Time) ([]pendingEvent, error) {
	cur := a.Amount.Currency
	room := a.AmountCaptured.Minor - a.AmountRefunded.Minor - a.AmountDisputeLost.Minor
	if delta > room {
		delta = room
	}
	pending, err := pendingRefundsOf(ctx, tx, a.ID)
	if err != nil {
		return nil, err
	}
	var evs []pendingEvent
	for _, r := range pending {
		if delta <= 0 || r.Amount.Minor > delta {
			break
		}
		r.Status, r.UpdatedAt, r.CompletedAt = payment.RefundSucceeded, now, &now
		if err := updateRefund(ctx, tx, r); err != nil {
			return nil, err
		}
		a.AmountRefunded = money.New(a.AmountRefunded.Minor+r.Amount.Minor, cur)
		delta -= r.Amount.Minor
		inc(s.met.refunds, a.Provider, r.Status)
		rc := r.toContract()
		evs = append(evs, pendingEvent{contracts.EventPaymentRefunded, a.ID.String(), contracts.PaymentEvent{Refund: &rc}})
	}
	if delta > 0 {
		seq, err := nextRefundSeq(ctx, tx, a.ID)
		if err != nil {
			return nil, err
		}
		r := Refund{ID: newID(), AttemptID: a.ID, Seq: seq, Amount: money.New(delta, cur), Status: payment.RefundSucceeded,
			Origin: originProvider, Reason: "refunded at the provider", CreatedAt: now, UpdatedAt: now, CompletedAt: &now}
		if err := insertRefund(ctx, tx, tenantID, r); err != nil {
			return nil, err
		}
		a.AmountRefunded = money.New(a.AmountRefunded.Minor+delta, cur)
		inc(s.met.refunds, a.Provider, "external")
		rc := r.toContract()
		evs = append(evs, pendingEvent{contracts.EventPaymentRefunded, a.ID.String(), contracts.PaymentEvent{Refund: &rc}})
	}
	return evs, nil
}

// --- reads ----------------------------------------------------------------------------------------------------------

// GetAttempt returns one attempt.
func (s *service) GetAttempt(ctx context.Context, tenantID, id uuid.UUID) (Attempt, error) {
	var a Attempt
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		a, err = getAttempt(ctx, tx, id, false)
		return err
	})
	return a, err
}

// AttemptsFor lists the attempts of one referenced document.
func (s *service) AttemptsFor(ctx context.Context, tenantID uuid.UUID, refType string, refID uuid.UUID) ([]Attempt, error) {
	var out []Attempt
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = attemptsForRef(ctx, tx, refType, refID)
		return err
	})
	return out, err
}

// --- sync, capture, cancel, expire ----------------------------------------------------------------------------------

// syncAttempt pulls the provider's record of an attempt and applies it.
func (s *service) syncAttempt(ctx context.Context, tenantID uuid.UUID, a Attempt) (Attempt, error) {
	if a.ProviderRef == "" {
		return a, nil
	}
	client, err := s.clientForAttempt(ctx, tenantID, a)
	if err != nil {
		return a, err
	}
	remote, err := client.Retrieve(ctx, a.ProviderRef)
	if err != nil {
		inc(s.met.errors, a.Provider, "retrieve")
		s.noteSyncFailure(ctx, tenantID, a.ID)
		return a, err
	}
	return s.applyRemote(ctx, tenantID, a.ID, remote)
}

func (s *service) noteSyncFailure(ctx context.Context, tenantID, id uuid.UUID) {
	_ = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE payments.attempts SET sync_failures = sync_failures + 1, last_synced_at = $2 WHERE id = $1`, id, s.now())
		return err
	})
}

// captureApproved completes an attempt the payer approved on a confirm-required provider (bKash execute),
// promptly as bKash requires. A closed attempt is never executed: it is only pulled, so no money moves after
// Owletly gave up on it.
func (s *service) captureApproved(ctx context.Context, tenantID uuid.UUID, a Attempt) (Attempt, error) {
	if !openStatus(a.Status) || a.ProviderRef == "" {
		return s.syncAttempt(ctx, tenantID, a)
	}
	client, err := s.clientForAttempt(ctx, tenantID, a)
	if err != nil {
		return a, err
	}
	if !client.Capabilities().ConfirmRequired && !client.Capabilities().AuthCapture {
		return s.syncAttempt(ctx, tenantID, a)
	}
	key, err := payment.IdempotencyKey(tenantID, a.Purpose, a.RefID.String(), a.Number, "capture")
	if err != nil {
		return a, err
	}
	// ConfirmOnly: this is the payer's approval (the callback hint or the payer's return; the reconcile job only pulls).
	// It executes an approved payment and stops there: a hold (bKash v2 Auth & Capture, Stripe manual capture) is never
	// taken by it however often the approval comes (BUG-0501)
	remote, err := client.Capture(ctx, payment.CaptureRequest{ID: a.ProviderRef, IdempotencyKey: key, ConfirmOnly: true})
	if err != nil {
		inc(s.met.errors, a.Provider, "capture")
		if payment.IsRetryable(err) {
			return a, err
		}
		return s.syncAttempt(ctx, tenantID, a) // rejected / invalid state: the provider's record decides
	}
	return s.applyRemote(ctx, tenantID, a.ID, remote)
}

// closeOpen closes an open attempt as `as` (cancelled or expired). Providers that cannot void (bKash v1.2.0-beta), and
// confirm-required ones whose Void releases only a hold (bKash v2: a payment the payer may still approve cannot be
// cancelled; BUG-0501), are pulled first: if the money was taken meanwhile, the capture wins. So is an attempt held for
// review on any provider (BUG-1006): its provider said money was taken, so it closes only once a pull says otherwise.
// Otherwise Owletly closes the attempt FIRST (so its own decision is not overtaken by the provider's resulting
// "expired" webhook) and then voids the hosted session (on bKash v2 only a hold); a capture the provider still reports
// afterwards is recorded as a late capture, never dropped. Only a record that took money is applied here (movedMoney),
// and one of another amount holds the attempt open for review, or closes it as failed when the money was refunded in
// full (holdForReview). A paid record without its amount holds it too, unless the provider says nothing was charged (a
// Stripe session no_payment_required: BUG-0473), which does not keep the attempt open.
func (s *service) closeOpen(ctx context.Context, tenantID uuid.UUID, a Attempt, as, reason string) (Attempt, error) {
	if !openStatus(a.Status) {
		return a, nil
	}
	var client payment.Provider
	voidable := false
	if a.ProviderRef != "" {
		var err error
		if client, err = s.clientForAttempt(ctx, tenantID, a); err != nil {
			return a, err
		}
		caps := client.Capabilities()
		voidable = caps.Void && !caps.ConfirmRequired
		if !voidable || a.held() {
			remote, err := client.Retrieve(ctx, a.ProviderRef)
			switch {
			case err != nil && apperr.IsNotFound(err):
				// the provider does not know the payment (never created there, purged, or a simulator that
				// restarted): nothing can be captured on it, so it closes like any abandoned attempt instead of
				// staying open — and the expire job failing on it — forever
				s.d.Log.Warn("payments: provider does not know the payment; closing it", "tenant_id", tenantID, "attempt_id", a.ID,
					"provider", a.Provider, "as", as)
			case err != nil:
				inc(s.met.errors, a.Provider, "retrieve")
				return a, err
			case movedMoney(remote):
				// the money moved: record it, hold it for review, or close the attempt as failed (refunded in full)
				return s.applyRemote(ctx, tenantID, a.ID, remote)
			case caps.Void && remote.Status == payment.StatusAuthorised:
				voidable = true // a hold (bKash v2): released after the attempt is closed
			}
		}
	}
	var out Attempt
	closed := false
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := getAttempt(ctx, tx, a.ID, true)
		if err != nil {
			return err
		}
		// held for review since a was read (a concurrent pull said money was taken; this one did not pull it): left open
		if !openStatus(cur.Status) || (cur.held() && !a.held()) {
			out = cur
			return nil
		}
		now := s.now()
		if cur.held() { // pulled first: its provider no longer says money was taken, or does not know it (BUG-1006)
			cur.FailureCode, cur.FailureMessage = "", ""
			if err := s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.attempt.review_released", "payments.attempt", cur.ID.String(), nil,
				map[string]any{"reason": failureAmountMismatch, "provider": cur.Provider, "status": cur.Status, "amount": cur.Amount, "closed_as": as})); err != nil {
				return err
			}
		}
		evType := contracts.EventPaymentExpired
		if as == stCancelled {
			evType = contracts.EventPaymentCancelled
			cur.FailureCode = "cancelled"
			cur.FailureMessage = truncate(redactCards(reason), 300)
		}
		cur.Status, cur.FinishedAt = as, &now
		cur.NextAction = contracts.PaymentNextAction{Type: contracts.PaymentNextNone}
		if err := updateAttempt(ctx, tx, &cur, now); err != nil {
			return err
		}
		inc(s.met.finished, cur.Provider, as)
		out, closed = cur, true
		return s.emit(ctx, tx, tenantID, cur, []pendingEvent{{evType, cur.ID.String(), contracts.PaymentEvent{}}})
	})
	if err != nil || !closed || client == nil || !voidable {
		return out, err
	}
	key, err := payment.IdempotencyKey(tenantID, a.Purpose, a.RefID.String(), a.Number, "void")
	if err != nil {
		return out, err
	}
	remote, verr := client.Void(ctx, payment.VoidRequest{ID: a.ProviderRef, Reason: "abandoned", IdempotencyKey: key})
	if verr != nil && !payment.IsRetryable(verr) {
		remote, verr = client.Retrieve(ctx, a.ProviderRef) // already paid or already closed: pull
	}
	if verr != nil {
		inc(s.met.errors, a.Provider, "void")
		s.d.Log.Warn("payments: could not void the hosted session; it expires at the provider", "tenant_id", tenantID,
			"attempt_id", a.ID, "code", apperr.From(verr).Code)
		return out, nil
	}
	if movedMoney(remote) {
		return s.applyRemote(ctx, tenantID, a.ID, remote)
	}
	return out, nil
}

func paidRemote(status string) bool {
	switch status {
	case payment.StatusCaptured, payment.StatusPartiallyRefunded, payment.StatusRefunded, payment.StatusDisputed:
		return true
	}
	return false
}

// movedMoney reports whether the provider's record says money was taken: a paid status, with a positive amount or
// with none at all, unless the provider says nothing was charged (payment.Attempt.NothingCharged: a Stripe Checkout
// Session no_payment_required, amount_total 0; BUG-0473). A bKash, Nagad or SSLCommerz query that answers paid without
// a usable amount says the money was taken, only not how much: it is never closed over (BUG-1006 review). An unpaid
// record is not (an authorisation is released by closeOpen's void).
func movedMoney(r payment.Attempt) bool {
	return paidRemote(r.Status) && (r.Amount.Minor > 0 || r.AmountCaptured.Minor > 0 || !r.NothingCharged)
}

// keepsMoney reports whether the provider's record says money was taken and not all given back: movedMoney, except a
// payment refunded in full (StatusRefunded). A disagreeing record that keeps money holds its attempt for review
// (holdForReview, BUG-1006).
func keepsMoney(r payment.Attempt) bool {
	return movedMoney(r) && r.Status != payment.StatusRefunded
}

// CancelAttempt implements contracts.Payments.
func (s *service) CancelAttempt(ctx context.Context, tenantID, id uuid.UUID, reason string) (Attempt, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return Attempt{}, err
	}
	a, err := s.GetAttempt(ctx, tenantID, id)
	if err != nil {
		return Attempt{}, err
	}
	if paidStatus(a.Status) || a.Status == stRefunded {
		return a, contracts.ErrPaymentNotCancellable
	}
	out, err := s.closeOpen(ctx, tenantID, a, stCancelled, orDefault(reason, "cancelled"))
	if err != nil {
		return Attempt{}, err
	}
	if paidStatus(out.Status) {
		return out, contracts.ErrPaymentNotCancellable
	}
	return out, nil
}

// expireDue closes every open attempt of the tenant past its expiry.
func (s *service) expireDue(ctx context.Context, tenantID uuid.UUID) (int, error) {
	return s.expireDueAt(ctx, tenantID, s.now())
}

// expireDueAt closes every open attempt of the tenant that is past its expiry at `at` (now, or the dev/test as_of
// of the ops action payments.expire_attempts).
func (s *service) expireDueAt(ctx context.Context, tenantID uuid.UUID, at time.Time) (int, error) {
	var due []Attempt
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		due, err = dueOpenAttempts(ctx, tx, at, 200)
		return err
	}); err != nil {
		return 0, err
	}
	n := 0
	var firstErr error
	for _, a := range due {
		out, err := s.closeOpen(ctx, tenantID, a, stExpired, "expired")
		// the provider's record disagrees (BUG-1006): not a failure of the job. An attempt it holds for review stays open
		// and is not expired over it; one closed before a later pull disagreed (a provider that voids), or closed as
		// failed because the provider refunded the other amount in full, is counted
		if err != nil && !errors.Is(err, contracts.ErrAmountMismatch) {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if !openStatus(out.Status) {
			n++
		}
	}
	return n, firstErr
}

// --- refunds --------------------------------------------------------------------------------------------------------

// Refund implements contracts.Payments: refunds amount of a captured attempt through its provider. One pending
// refund per attempt, and one provider call at a time for it (sendRefund claims it). A refund whose call never reached
// the provider is retried by the reconcile job; one whose answer was lost is sent again only to a provider that honours
// its key "…:refund-<seq>" (Capabilities.RefundIdempotent), and handed to the merchant otherwise (bKash, BUG-1002).
//
// A provider without a refund API (Capabilities.ManualRefunds: Nagad) is never called: the refund is recorded as a
// PENDING manual refund (origin manual) — the merchant refunds the payer in the provider's merchant panel, then
// confirms it here with the provider's reference (ConfirmManualRefund; payments.payment.refunded follows, so books,
// sales and shield record it like any refund) or cancels it (CancelManualRefund). Partial amounts are accepted (the
// merchant enters the amount in the panel; whether Nagad's panel allows partial refunds is not verified).
func (s *service) Refund(ctx context.Context, tenantID, attemptID uuid.UUID, amount money.Amount, reason, actor string) (Refund, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return Refund{}, err
	}
	if !s.d.Flags.Enabled(ctx, tenantID, FlagRefunds) {
		return Refund{}, contracts.ErrPaymentRefundsDisabled
	}
	amount.Currency = strings.ToUpper(strings.TrimSpace(amount.Currency))
	if amount.Minor <= 0 {
		return Refund{}, apperr.Invalid("invalid refund", apperr.Field("amount", "invalid", "must be > 0"))
	}
	reason = truncate(redactCards(strings.TrimSpace(reason)), 300)
	a, err := s.GetAttempt(ctx, tenantID, attemptID)
	if err != nil {
		return Refund{}, err
	}
	client, err := s.clientForAttempt(ctx, tenantID, a)
	if err != nil {
		return Refund{}, err
	}
	manual := client.Capabilities().ManualRefunds
	var r Refund
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		a, err = getAttempt(ctx, tx, attemptID, true)
		if err != nil {
			return err
		}
		if !paidStatus(a.Status) || a.Status == stDisputed {
			return apperr.From(contracts.ErrPaymentNotRefundable).WithMessage("payment attempt is %s; only captured payments can be refunded", a.Status)
		}
		if !strings.EqualFold(amount.Currency, a.Amount.Currency) {
			return apperr.Invalid("invalid refund", apperr.Field("amount.currency", "currency_mismatch", "refund in the payment currency ("+a.Amount.Currency+")"))
		}
		pending, err := pendingRefundsOf(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		if len(pending) > 0 {
			return contracts.ErrRefundInProgress
		}
		if amount.Minor > a.AmountRefundable.Minor {
			return apperr.From(contracts.ErrRefundExceedsCaptured).WithMessage("at most %s can still be refunded", a.AmountRefundable.Format()).
				WithMeta("refundable", a.AmountRefundable)
		}
		if amount.Minor < a.AmountRefundable.Minor && !client.Capabilities().RefundPartial && !manual {
			return apperr.From(payment.ErrNotSupported).WithMessage("%s does not support partial refunds", a.Provider)
		}
		seq, err := nextRefundSeq(ctx, tx, a.ID)
		if err != nil {
			return err
		}
		now := s.now()
		r = Refund{ID: newID(), AttemptID: a.ID, Seq: seq, Amount: money.New(amount.Minor, a.Amount.Currency), Status: payment.RefundPending,
			Origin: originOwletly, Reason: reason, RequestedBy: truncate(actor, 200), CreatedAt: now, UpdatedAt: now}
		action := "payments.refund.requested"
		if manual {
			r.Origin, action = originManual, "payments.refund.manual_required"
		}
		if err := insertRefund(ctx, tx, tenantID, r); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, auditEntry(tenantID, action, "payments.attempt", a.ID.String(), nil,
			map[string]any{"refund_id": r.ID, "amount": r.Amount, "seq": seq, "provider": a.Provider, "origin": r.Origin}))
	})
	if err != nil {
		return Refund{}, err
	}
	if manual {
		inc(s.met.refunds, a.Provider, "manual_required")
		return r, nil
	}
	return s.sendRefund(ctx, tenantID, a, r, client)
}

// errNotManualRefund: confirm / cancel of a refund that is not a pending manual refund (409).
var errNotManualRefund = apperr.Conflict("refund_not_manual_pending", "only a pending manual refund can be confirmed or cancelled")

// manualRefund reads a refund for confirm / cancel: it must be a manual refund; pending, or already in the state the
// caller asks for (idempotent replay → done true).
func (s *service) manualRefund(ctx context.Context, tenantID, refundID uuid.UUID, want string) (Refund, bool, error) {
	var r Refund
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		r, err = getRefund(ctx, tx, refundID, false)
		return err
	})
	if err != nil {
		return Refund{}, false, err
	}
	switch {
	case r.Origin != originManual:
		return r, false, errNotManualRefund
	case r.Status == want:
		return r, true, nil
	case r.Status != payment.RefundPending:
		return r, false, apperr.From(errNotManualRefund).WithMessage("this manual refund is already %s", r.Status)
	}
	return r, false, nil
}

// ConfirmManualRefund records that the merchant made a pending manual refund in the provider's merchant panel
// (providers without a refund API: Nagad). externalRef is the provider's reference of that refund (required,
// e.g. the Nagad transaction id). The attempt's refunded amount moves and payments.payment.refunded is published
// (origin manual, external_ref) — books posts the refund, sales and shield apply it. Idempotent: confirming a
// confirmed refund returns it unchanged.
func (s *service) ConfirmManualRefund(ctx context.Context, tenantID, refundID uuid.UUID, externalRef, note, actor string) (Refund, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return Refund{}, err
	}
	ref := strings.TrimSpace(externalRef)
	if ref == "" || len(ref) > 100 || containsCardNumber(ref) {
		return Refund{}, apperr.Invalid("invalid confirmation", apperr.Field("external_ref", "invalid",
			"the provider's reference of the refund made in its merchant panel (1–100 characters, never a card number)"))
	}
	note = truncate(redactCards(strings.TrimSpace(note)), 300)
	r, done, err := s.manualRefund(ctx, tenantID, refundID, payment.RefundSucceeded)
	if err != nil || done {
		return r, err
	}
	s.manualWindow(r.ID)
	settled, err := s.finishRefund(ctx, tenantID, r.ID, payment.Refund{ID: ref, Status: payment.RefundSucceeded})
	if err != nil {
		return Refund{}, err
	}
	if !settled {
		return s.settledMeanwhile(ctx, tenantID, r.ID, payment.RefundSucceeded)
	}
	if err := s.d.Audit.RecordStandalone(ctx, auditEntry(tenantID, "payments.refund.manual_confirmed", "payments.attempt", r.AttemptID.String(), nil,
		map[string]any{"refund_id": r.ID, "amount": r.Amount, "external_ref": ref, "note": note, "confirmed_by": truncate(actor, 200)})); err != nil {
		return Refund{}, err
	}
	inc(s.met.refunds, "manual", "confirmed")
	return s.refundByID(ctx, tenantID, r.ID)
}

// CancelManualRefund withdraws a pending manual refund the merchant will not make (the attempt can be refunded again
// later). Idempotent.
func (s *service) CancelManualRefund(ctx context.Context, tenantID, refundID uuid.UUID, reason, actor string) (Refund, error) {
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return Refund{}, err
	}
	reason = truncate(redactCards(strings.TrimSpace(reason)), 300)
	r, done, err := s.manualRefund(ctx, tenantID, refundID, payment.RefundFailed)
	if err != nil || done {
		return r, err
	}
	s.manualWindow(r.ID)
	settled, err := s.finishRefund(ctx, tenantID, r.ID, payment.Refund{Status: payment.RefundFailed, FailureCode: "manual_refund_cancelled"})
	if err != nil {
		return Refund{}, err
	}
	if !settled {
		return s.settledMeanwhile(ctx, tenantID, r.ID, payment.RefundFailed)
	}
	if err := s.d.Audit.RecordStandalone(ctx, auditEntry(tenantID, "payments.refund.manual_cancelled", "payments.attempt", r.AttemptID.String(), nil,
		map[string]any{"refund_id": r.ID, "amount": r.Amount, "reason": reason, "cancelled_by": truncate(actor, 200)})); err != nil {
		return Refund{}, err
	}
	return s.refundByID(ctx, tenantID, r.ID)
}

// manualWindow runs the test hook between a manual refund's read and its finishRefund (BUG-0547).
func (s *service) manualWindow(refundID uuid.UUID) {
	if s.beforeManualFinish != nil {
		s.beforeManualFinish(refundID)
	}
}

// settledMeanwhile answers a confirm or cancel whose manual refund another request (a concurrent confirm or cancel,
// or a provider pull settling pending refunds) settled between manualRefund's read and finishRefund's lock: this call
// changed nothing, so it records no audit entry and no metric (BUG-0547). The refund is returned unchanged when it ended
// as this call wanted (idempotent, like a replay); otherwise 409 refund_not_manual_pending, never a confirmation of a
// cancelled refund or the reverse.
func (s *service) settledMeanwhile(ctx context.Context, tenantID, refundID uuid.UUID, want string) (Refund, error) {
	r, err := s.refundByID(ctx, tenantID, refundID)
	if err != nil {
		return Refund{}, err
	}
	if r.Status != want {
		return Refund{}, apperr.From(errNotManualRefund).WithMessage("this manual refund was settled meanwhile and is %s", r.Status).
			WithMeta("status", r.Status)
	}
	return r, nil
}

func (s *service) refundByID(ctx context.Context, tenantID, id uuid.UUID) (Refund, error) {
	var out Refund
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = getRefund(ctx, tx, id, false)
		return err
	})
	return out, err
}

// refundInFlight is how long a refund's provider call may take, answer recorded, before its claim (sending_since) is
// taken for a call that ended without its answer recorded (a crash, a failed write). bKash's refund is three calls of
// at most 10 s each (verify, token, refund); Stripe's and SSLCommerz's are one. BUG-1002.
const refundInFlight = 5 * time.Minute

// refundClaim is what claimRefund found.
type refundClaim int

const (
	claimSend    refundClaim = iota // claimed by this caller: call the provider
	claimBusy                       // another caller's provider call is under way: leave it to that caller
	claimSettled                    // settled or handed to the merchant meanwhile: nothing to send
	claimLost                       // a call ended without its answer recorded, on a provider without refund idempotency
)

// claimRefund claims a pending refund for one provider call: sending_since is set under the row's lock, so two callers
// (Refund and the ops reconcile action, a slow call and the reconcile job) never send one refund at once. A claim older
// than refundInFlight belongs to a call that ended without its answer recorded: a provider that honours the refund's
// idempotency key gets it again (claimSend), any other may have made the refund (claimLost). BUG-1002.
func (s *service) claimRefund(ctx context.Context, tenantID, id uuid.UUID, idempotent bool) (refundClaim, time.Time, error) {
	how, now := claimSend, s.now().Truncate(time.Microsecond) // as stored, so releaseRefund matches it
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var status, origin string
		var since *time.Time
		err := tx.QueryRow(ctx, `SELECT status, origin, sending_since FROM payments.refunds WHERE id = $1 FOR UPDATE`, id).
			Scan(&status, &origin, &since)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("refund", id)
		}
		switch {
		case err != nil:
			return err
		case status != payment.RefundPending || origin == originManual:
			how = claimSettled
		case since != nil && since.After(now.Add(-refundInFlight)):
			how = claimBusy
		case since != nil && !idempotent:
			how = claimLost
		default:
			_, err = tx.Exec(ctx, `UPDATE payments.refunds SET sending_since = $2, updated_at = $2 WHERE id = $1`, id, now)
		}
		return err
	})
	return how, now, err
}

// releaseRefund ends this caller's claim on a refund whose call did not reach the provider (or reached one that honours
// its key), so the reconcile job sends it again; a claim taken since by another caller is left alone.
func (s *service) releaseRefund(ctx context.Context, tenantID, id uuid.UUID, since time.Time) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE payments.refunds SET sending_since = NULL WHERE id = $1 AND sending_since = $2`, id, since)
		return err
	})
}

// sendRefund calls the provider for a pending refund and records the outcome. A refund the provider already accepted
// (it has the provider's refund id) on a provider that reports refunds asynchronously (payment.RefundQuerier:
// SSLCommerz) is polled for its status instead of being sent again.
//
// Sending never refunds twice (BUG-1002). The refund is claimed first (claimRefund): a refund another caller is sending
// is left to it, and only one call is ever under way. A retryable error releases the claim and the refund stays pending
// for the reconcile job, which sends it again with the same key: safe because an adapter answers a retryable error only
// when the call did not reach the provider, or reached one that honours the key (Stripe's idempotency key, SSLCommerz's
// refund_trans_id). bKash takes no key: its adapter answers a call that may have reached bKash as
// payment.RefundOutcomeUnknown, and the refund goes to the merchant (refundToMerchant). An answer that could not be
// recorded (a failed write, a crash before it) leaves the claim: once refundInFlight has passed, the reconcile job sends
// the refund again to an idempotent provider and hands it to the merchant otherwise.
func (s *service) sendRefund(ctx context.Context, tenantID uuid.UUID, a Attempt, r Refund, client payment.Provider) (Refund, error) {
	if q, ok := payment.AsRefundQuerier(client); ok && r.ProviderRefundID != "" && r.Status == payment.RefundPending {
		return s.pollRefund(ctx, tenantID, a, r, q)
	}
	key, err := payment.IdempotencyKey(tenantID, a.Purpose, a.RefID.String(), a.Number, fmt.Sprintf("refund-%d", r.Seq))
	if err != nil {
		return Refund{}, err
	}
	ref := a.ProviderPaymentID
	if ref == "" || a.Provider == countrypack.ProviderBkash {
		ref = a.ProviderRef
	}
	how, since, err := s.claimRefund(ctx, tenantID, r.ID, client.Capabilities().RefundIdempotent)
	switch {
	case err != nil:
		return Refund{}, err
	case how == claimLost:
		// an earlier call may have made it (its answer was never recorded) and this provider takes no idempotency key
		return s.refundToMerchant(ctx, tenantID, a, r, payment.RefundOutcomeUnknown)
	case how != claimSend:
		return s.refundByID(ctx, tenantID, r.ID) // another caller is sending it, or it was settled meanwhile
	}
	pr, err := client.Refund(ctx, payment.RefundRequest{PaymentID: ref, Amount: r.Amount, Reason: r.Reason, IdempotencyKey: key,
		Metadata: map[string]string{"owletly_refund": r.ID.String()}})
	// the provider may have acted on it: its answer is recorded even when the caller has gone away meanwhile, or a bKash
	// refund whose answer was lost (the caller's own timeout) would wait for the claim to expire instead of going to the
	// merchant at once (BUG-1002)
	ctx = context.WithoutCancel(ctx)
	if err != nil {
		inc(s.met.errors, a.Provider, "refund")
		if payment.IsRetryable(err) {
			if rerr := s.releaseRefund(ctx, tenantID, r.ID, since); rerr != nil { // the claim then expires by itself
				s.d.Log.Error("payments: releasing a refund's claim", "tenant_id", tenantID, "refund_id", r.ID, "err", rerr)
			}
			return r, nil // stays pending: the reconcile job retries with the same key
		}
		e := apperr.From(err)
		if _, ferr := s.finishRefund(ctx, tenantID, r.ID, payment.Refund{Status: payment.RefundFailed, FailureCode: orDefault(e.Code, "refund_failed")}); ferr != nil {
			return Refund{}, ferr
		}
		return Refund{}, err
	}
	if pr.Status == payment.RefundPending && pr.ID == "" &&
		(pr.FailureCode == payment.RefundReferenceLost || pr.FailureCode == payment.RefundOutcomeUnknown) {
		return s.refundToMerchant(ctx, tenantID, a, r, pr.FailureCode)
	}
	if _, err := s.finishRefund(ctx, tenantID, r.ID, pr); err != nil {
		// the claim stays: the reconcile job decides once refundInFlight has passed (see above). The provider's reference
		// is logged for the merchant or an operator who looks for the refund in the provider's panel
		s.d.Log.Error("payments: the provider answered a refund but its answer could not be recorded", "tenant_id", tenantID,
			"attempt_id", a.ID, "refund_id", r.ID, "provider", a.Provider, "provider_refund_id", pr.ID, "status", pr.Status, "err", err)
		return Refund{}, err
	}
	var out Refund
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		out, err = getRefund(ctx, tx, r.ID, false)
		return err
	})
	if out.Status == payment.RefundFailed {
		return out, apperr.Unprocessable("refund_failed", "the payment provider declined the refund").WithMeta("failure_code", out.FailureCode)
	}
	return out, err
}

// refundToMerchant hands a pending refund whose state only the provider's merchant panel can tell to the merchant: one
// the provider accepted WITHOUT its refund reference (payment.RefundReferenceLost: SSLCommerz answers a retry of a refund
// whose first answer was lost with "processing" and no refund_ref_id), so its status can never be asked; or one whose
// call failed after it may have reached a provider without refund idempotency, or ended without its answer recorded
// (payment.RefundOutcomeUnknown: bKash, BUG-1002), so sending it again could refund twice. It becomes a pending MANUAL
// refund, its claim ended — never re-sent (the reconcile job skips manual refunds), shown with Confirm / Cancel. The
// merchant checks the refund in the provider's merchant panel and confirms it with the provider's reference
// (ConfirmManualRefund: payments.payment.refunded follows) or cancels it when the provider shows none. Audited as
// payments.refund.manual_required with why as its reason. Review 2026-12-03.
func (s *service) refundToMerchant(ctx context.Context, tenantID uuid.UUID, a Attempt, r Refund, why string) (Refund, error) {
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := getRefund(ctx, tx, r.ID, true)
		if err != nil {
			return err
		}
		if cur.Status != payment.RefundPending || cur.Origin == originManual || cur.ProviderRefundID != "" {
			return nil // settled, handed over or polled meanwhile
		}
		if _, err := tx.Exec(ctx, `UPDATE payments.refunds SET origin = $2, sending_since = NULL, updated_at = $3
			WHERE id = $1 AND status = 'pending'`, r.ID, originManual, s.now()); err != nil {
			return err
		}
		inc(s.met.refunds, a.Provider, "manual_required")
		s.d.Log.Warn("payments: the provider's answer to a refund was lost; the merchant confirms it from the provider's panel",
			"tenant_id", tenantID, "attempt_id", a.ID, "refund_id", r.ID, "provider", a.Provider, "reason", why)
		return s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.refund.manual_required", "payments.attempt", a.ID.String(), nil,
			map[string]any{"refund_id": r.ID, "amount": r.Amount, "seq": r.Seq, "provider": a.Provider, "origin": originManual,
				"reason": why}))
	})
	if err != nil {
		return Refund{}, err
	}
	return s.refundByID(ctx, tenantID, r.ID)
}

// pollRefund asks the provider for the status of an accepted, still pending refund and records a final answer.
func (s *service) pollRefund(ctx context.Context, tenantID uuid.UUID, a Attempt, r Refund, q payment.RefundQuerier) (Refund, error) {
	pr, err := q.RefundStatus(ctx, r.ProviderRefundID)
	if err != nil {
		inc(s.met.errors, a.Provider, "refund_status")
		if payment.IsRetryable(err) {
			return r, nil // stays pending: the reconcile job asks again
		}
		return r, err
	}
	if pr.Status == payment.RefundPending {
		_ = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error { // touch it so the reconcile job asks again later, not at once
			_, err := tx.Exec(ctx, `UPDATE payments.refunds SET updated_at = $2 WHERE id = $1 AND status = 'pending'`, r.ID, s.now())
			return err
		})
		return r, nil
	}
	pr.ID = ""
	if _, err := s.finishRefund(ctx, tenantID, r.ID, pr); err != nil {
		return Refund{}, err
	}
	return s.refundByID(ctx, tenantID, r.ID)
}

// finishRefund records the provider's answer for a refund (a webhook may have settled it already). settled is true only
// when this call moved the refund out of pending; a refund settled meanwhile (by a webhook, a pull, or a concurrent
// manual confirm or cancel) is left as it is (BUG-0547).
func (s *service) finishRefund(ctx context.Context, tenantID, refundID uuid.UUID, pr payment.Refund) (settled bool, err error) {
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		settled = false
		r, err := getRefund(ctx, tx, refundID, false)
		if err != nil {
			return err
		}
		a, err := getAttempt(ctx, tx, r.AttemptID, true)
		if err != nil {
			return err
		}
		if r, err = getRefund(ctx, tx, refundID, true); err != nil {
			return err
		}
		now := s.now()
		if r.Status != payment.RefundPending { // settled already (a webhook, a pull, a concurrent manual confirm or cancel)
			// only a reference it lacks is recorded, from an answer that agrees with how it ended. A MANUAL refund never
			// takes the reference of a confirm that lost the race (to a cancel, another confirm or a provider pull
			// settling pending refunds): that call changed nothing and is not audited, like a confirm of a refund
			// already settled when it was read (BUG-0547)
			if pr.ID == "" || r.ProviderRefundID != "" || r.Origin == originManual ||
				(pr.Status != r.Status && pr.Status != payment.RefundPending) {
				return nil
			}
			r.ProviderRefundID, r.UpdatedAt = truncate(pr.ID, 200), now
			return updateRefund(ctx, tx, r)
		}
		if pr.ID != "" && r.ProviderRefundID == "" {
			r.ProviderRefundID = truncate(pr.ID, 200)
		}
		var evs []pendingEvent
		switch pr.Status {
		case payment.RefundSucceeded:
			room := a.AmountCaptured.Minor - a.AmountRefunded.Minor - a.AmountDisputeLost.Minor
			if r.Amount.Minor > room {
				return apperr.From(contracts.ErrRefundExceedsCaptured).WithMessage("refund exceeds what remains captured")
			}
			r.Status, r.CompletedAt = payment.RefundSucceeded, &now
			a.AmountRefunded = money.New(a.AmountRefunded.Minor+r.Amount.Minor, a.Amount.Currency)
			if a.Status != stDisputed {
				a.Status = statusFromAmounts(&a)
				if a.Status == stRefunded {
					a.FinishedAt = &now
				}
			}
			a.recompute()
			if err := updateAttempt(ctx, tx, &a, now); err != nil {
				return err
			}
			rc := r.toContract()
			rc.Status = r.Status
			evs = append(evs, pendingEvent{contracts.EventPaymentRefunded, a.ID.String(), contracts.PaymentEvent{Refund: &rc}})
		case payment.RefundFailed:
			r.Status, r.FailureCode, r.CompletedAt = payment.RefundFailed, orDefault(pr.FailureCode, "refund_failed"), &now
		}
		r.UpdatedAt = now
		if err := updateRefund(ctx, tx, r); err != nil {
			return err
		}
		inc(s.met.refunds, a.Provider, r.Status)
		if err := s.d.Audit.Record(ctx, tx, auditEntry(tenantID, "payments.refund."+r.Status, "payments.attempt", a.ID.String(), nil,
			map[string]any{"refund_id": r.ID, "amount": r.Amount, "status": r.Status, "failure_code": r.FailureCode})); err != nil {
			return err
		}
		settled = r.Status != payment.RefundPending
		return s.emit(ctx, tx, tenantID, a, evs)
	})
	if err != nil {
		return false, err
	}
	return settled, nil
}

// retryPendingRefunds sends stale pending refunds again through sendRefund, with the same idempotency key. Manual
// refunds and refunds whose provider call is still under way (claimed less than refundInFlight ago, even with cutoff
// now: the ops action) are left alone. A refund whose call ended without its answer recorded is sent again only to a
// provider that honours the key; on bKash sendRefund hands it to the merchant instead (BUG-1002).
func (s *service) retryPendingRefunds(ctx context.Context, tenantID uuid.UUID, cutoff time.Time) (int, error) {
	var pending []Refund
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		pending, err = stalePendingRefunds(ctx, tx, cutoff, s.now().Add(-refundInFlight), 50)
		return err
	}); err != nil {
		return 0, err
	}
	n := 0
	for _, r := range pending {
		a, err := s.GetAttempt(ctx, tenantID, r.AttemptID)
		if err != nil {
			continue
		}
		client, err := s.clientForAttempt(ctx, tenantID, a)
		if err != nil {
			continue
		}
		if _, err := s.sendRefund(ctx, tenantID, a, r, client); err == nil {
			n++
		}
	}
	return n, nil
}

// mismatchResult is the reconcile result key of an attempt whose provider record disagreed (BUG-1006): needs_review
// when it is held for review (the record says money was taken), mismatched otherwise (nothing taken, nothing held: the
// attempt closes at its expiry as usual).
func mismatchResult(a Attempt) string {
	if a.held() {
		return "needs_review"
	}
	return "mismatched"
}

// reconcile pulls stale open attempts of the tenant (provider "" = all) and retries stale refunds.
func (s *service) reconcile(ctx context.Context, tenantID uuid.UUID, provider string, cutoff, since time.Time) (map[string]int, error) {
	var stale []Attempt
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		stale, err = staleOpenAttempts(ctx, tx, provider, cutoff, since, 100)
		return err
	}); err != nil {
		return nil, err
	}
	res := map[string]int{"checked": 0, "changed": 0, "errors": 0, "needs_review": 0, "mismatched": 0}
	for _, a := range stale {
		res["checked"]++
		out, err := s.syncAttempt(ctx, tenantID, a)
		if errors.Is(err, contracts.ErrAmountMismatch) {
			res[mismatchResult(out)]++ // BUG-1006: a held attempt is not pulled by this job again
			continue
		}
		if err != nil {
			res["errors"]++
			continue
		}
		if out.Status != a.Status {
			res["changed"]++
		}
	}
	n, err := s.retryPendingRefunds(ctx, tenantID, cutoff)
	res["refunds_retried"] = n
	return res, err
}

// reconcileProvider is the ops action: pull every non-final attempt of a provider created since `since`
// (including paid ones, to pick up refunds and late captures).
func (s *service) reconcileProvider(ctx context.Context, tenantID uuid.UUID, provider string, since time.Time) (map[string]int, error) {
	var list []Attempt
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		list, err = attemptsForReconcile(ctx, tx, provider, since, 500)
		return err
	}); err != nil {
		return nil, err
	}
	res := map[string]int{"checked": 0, "changed": 0, "errors": 0, "needs_review": 0, "mismatched": 0}
	for _, a := range list {
		res["checked"]++
		out, err := s.syncAttempt(ctx, tenantID, a)
		if errors.Is(err, contracts.ErrAmountMismatch) {
			res[mismatchResult(out)]++ // the provider's record still disagrees (BUG-1006)
			continue
		}
		if err != nil {
			res["errors"]++
			continue
		}
		if out.Status != a.Status || out.AmountRefunded.Minor != a.AmountRefunded.Minor {
			res["changed"]++
		}
	}
	n, err := s.retryPendingRefunds(ctx, tenantID, s.now())
	res["refunds_retried"] = n
	return res, err
}
