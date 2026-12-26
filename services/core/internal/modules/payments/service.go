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
	"github.com/patihash/owletly/core/internal/platform/db"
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

// --- reads ----------------------------------------------------------------------------------------------------------

// GetAttempt returns one attempt.
func (s *service) GetAttempt(ctx context.Context, tenantID, id uuid.UUID) (Attempt, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) (Attempt, error) {
		return getAttempt(ctx, tx, id, false)
	})
}

// AttemptsFor lists the attempts of one referenced document.
func (s *service) AttemptsFor(ctx context.Context, tenantID uuid.UUID, refType string, refID uuid.UUID) ([]Attempt, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Attempt, error) {
		return attemptsForRef(ctx, tx, refType, refID)
	})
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
	stale, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Attempt, error) {
		return staleOpenAttempts(ctx, tx, provider, cutoff, since, 100)
	})
	if err != nil {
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
	list, err := db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Attempt, error) {
		return attemptsForReconcile(ctx, tx, provider, since, 500)
	})
	if err != nil {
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
