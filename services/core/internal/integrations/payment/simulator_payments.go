package payment

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- Provider: payments --------------------------------------------------------------------------------------

func validURL(field, raw string, required bool) error {
	if raw == "" && !required {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return apperr.Invalid("invalid payment request", apperr.Field(field, "invalid_url", "an absolute http(s) URL is required"))
	}
	return nil
}

// validatePayment checks a PaymentRequest against a provider's capabilities (shared by every adapter).
func validatePayment(req PaymentRequest, caps Capabilities) error {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return err
	}
	var fes []apperr.FieldError
	if req.Amount.Minor <= 0 {
		fes = append(fes, apperr.Field("amount", "invalid", "must be > 0"))
	}
	if strings.TrimSpace(req.Reference) == "" || len(req.Reference) > 200 {
		fes = append(fes, apperr.Field("reference", "required", "Owletly's reference (1-200 chars) is required"))
	}
	if req.CaptureMethod != "" && req.CaptureMethod != CaptureAutomatic && req.CaptureMethod != CaptureManual {
		fes = append(fes, apperr.Field("capture_method", "invalid", "automatic | manual"))
	}
	if len(req.LineItems) > 0 {
		sum := int64(0)
		for _, li := range req.LineItems {
			if li.Quantity <= 0 || li.UnitAmount.Minor <= 0 || !strings.EqualFold(li.UnitAmount.Currency, req.Amount.Currency) || strings.TrimSpace(li.Name) == "" {
				fes = append(fes, apperr.Field("line_items", "invalid", "each line needs a name, quantity > 0 and a positive unit amount in the payment currency"))
				break
			}
			sum += li.Quantity * li.UnitAmount.Minor
		}
		if sum != req.Amount.Minor {
			fes = append(fes, apperr.Field("line_items", "amount_mismatch", "line items must sum to amount"))
		}
	}
	if err := validURL("return_url", req.ReturnURL, true); err != nil {
		fes = append(fes, apperr.From(err).Fields...)
	}
	if err := validURL("cancel_url", req.CancelURL, false); err != nil {
		fes = append(fes, apperr.From(err).Fields...)
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid payment request", fes...)
	}
	if !caps.SupportsCurrency(req.Amount.Currency) {
		return ErrCurrencyUnsupported.WithMessage("currency %s is not supported", req.Amount.Currency)
	}
	if req.CaptureMethod == CaptureManual && !caps.AuthCapture {
		return ErrNotSupported.WithMessage("this provider cannot authorise without capturing")
	}
	return nil
}

func simMeta(tenant uuid.UUID, owner, purpose, ref string, extra map[string]string) map[string]string {
	m := maps.Clone(extra)
	if m == nil {
		m = map[string]string{}
	}
	if tenant != uuid.Nil {
		m[MetaTenant] = tenant.String()
	}
	set := func(k, v string) {
		if v != "" {
			m[k] = v
		}
	}
	set(MetaOwner, owner)
	set(MetaPurpose, purpose)
	set(MetaReference, ref)
	return m
}

// CreatePayment implements Provider.
func (s *Simulator) CreatePayment(ctx context.Context, req PaymentRequest) (Attempt, error) {
	return s.createPayment(ctx, req, "")
}

// createPayment creates a payment on the given bKash API (BkashAPIV2 through the BkashV2 view, "" otherwise).
func (s *Simulator) createPayment(_ context.Context, req PaymentRequest, api string) (Attempt, error) {
	caps := s.caps
	if api == BkashAPIV2 {
		caps = bkashV2Capabilities()
	}
	if err := validatePayment(req, caps); err != nil {
		return Attempt{}, err
	}
	if s.name == NameSSLCommerz { // like SSLCommerz: 10.00 – 500,000.00 BDT per transaction
		if err := sslAmountInRange(req.Amount.Minor); err != nil {
			return Attempt{}, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failure("create"); err != nil {
		return Attempt{}, err
	}
	fp := fmt.Sprintf("%s|%d|%s|%s|%s|%s", req.TenantID, req.Amount.Minor, strings.ToUpper(req.Amount.Currency), req.Reference, req.Purpose, req.Owner)
	if id, found, err := s.keyed("pay", req.IdempotencyKey, fp); err != nil {
		return Attempt{}, err
	} else if found {
		return cloneAttempt(s.sessions[id].at), nil
	}
	now := s.clk.Now()
	exp := now.Add(simDefaultTTL)
	if !req.ExpiresAt.IsZero() {
		exp = req.ExpiresAt.UTC()
	}
	id := s.id("simpay", req.IdempotencyKey)
	cur := strings.ToUpper(req.Amount.Currency)
	owner := orStr(req.Owner, OwnerPayments)
	capture := orStr(req.CaptureMethod, CaptureAutomatic)
	claims := simClaims{V: 1, P: s.name, K: SimKindPayment, O: owner, T: req.TenantID, I: id, A: req.Amount.Minor, C: cur,
		R: req.Reference, X: api, E: exp.Unix()}
	if capture == CaptureManual {
		claims.M = CaptureManual
	}
	tok := signToken(s.tokKey, claims)
	ss := &simSession{kind: SimKindPayment, token: tok, owner: owner, tenant: req.TenantID, description: req.Description,
		payer: req.Payer, returnURL: req.ReturnURL, cancelURL: req.CancelURL, capture: capture, api: api,
		at: Attempt{Provider: s.name, Mode: ModeSimulator, ID: id, PaymentID: id, Reference: req.Reference,
			Status: StatusRequiresAction, Amount: money.New(req.Amount.Minor, cur), AmountCaptured: money.Zero(cur),
			AmountRefunded: money.Zero(cur), NextAction: NextAction{Type: NextActionRedirect, URL: s.pageURL(tok)},
			CustomerID: req.CustomerID, Metadata: simMeta(req.TenantID, owner, req.Purpose, req.Reference, req.Metadata),
			CreatedAt: now, ExpiresAt: &exp}}
	s.sessions[id] = ss
	s.tokens[tok] = id
	s.order = append(s.order, id)
	s.keys["pay|"+req.IdempotencyKey] = simKeyed{id: id, fingerprint: fp}
	return cloneAttempt(ss.at), nil
}

// Retrieve implements Provider (by attempt id or TEST page token). An open session past its expiry is expired
// here (and payment.expired delivered).
func (s *Simulator) Retrieve(ctx context.Context, id string) (Attempt, error) {
	s.mu.rLock()
	if err := s.failure("retrieve"); err != nil {
		s.mu.rUnlock()
		return Attempt{}, err
	}
	ss, ok := s.lookup(id)
	if !ok {
		s.mu.rUnlock()
		return Attempt{}, apperr.NotFound("payment", id)
	}
	var pending []int
	if ev := s.expireIfDue(ss); ev != "" {
		pending = s.queue(ss.owner, s.event(ev, ss))
	}
	out := cloneAttempt(ss.at)
	s.mu.rUnlock()
	s.flush(ctx, pending)
	return out, nil
}

// Capture implements Provider.
func (s *Simulator) Capture(ctx context.Context, req CaptureRequest) (Attempt, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Attempt{}, err
	}
	s.mu.Lock()
	if err := s.failure("capture"); err != nil {
		s.mu.Unlock()
		return Attempt{}, err
	}
	ss, ok := s.lookup(req.ID)
	if !ok {
		s.mu.Unlock()
		return Attempt{}, apperr.NotFound("payment", req.ID)
	}
	var pending []int
	if ev := s.expireIfDue(ss); ev != "" { // a lapsed authorisation can no longer be captured (BUG-0995)
		pending = s.queue(ss.owner, s.event(ev, ss))
	}
	switch ss.at.Status {
	case StatusCaptured, StatusPartiallyRefunded, StatusRefunded, StatusDisputed:
		// idempotent
	case StatusRequiresAction, StatusCreated:
		if ss.api != BkashAPIV2 {
			id, status := ss.at.ID, ss.at.Status
			s.mu.Unlock()
			s.flush(ctx, pending)
			return Attempt{}, ErrInvalidState.WithMessage("payment %s is %s; only authorised payments can be captured", id, status)
		}
		// bKash v2: the payer has not approved it; it is never executed (bKash executes a paymentId once), only returned
	case StatusAuthorised:
		if ss.api == BkashAPIV2 && !ss.executed { // bKash v2 execute (BkashV2): a sale is captured, an authorisation held
			ss.executed = true
			if ss.capture == CaptureManual {
				s.touch(ss) // the hold's lapse counts from here
				pending = append(pending, s.queue(ss.owner, s.event(EventPaymentAuthorised, ss))...)
				break
			}
			s.capture(ss, ss.at.Amount)
			pending = append(pending, s.queue(ss.owner, s.event(EventPaymentSucceeded, ss))...)
			break
		}
		if req.ConfirmOnly && ss.capture == CaptureManual { // an approval never takes a hold (only the merchant's capture)
			break
		}
		amt := ss.at.Amount
		if req.Amount != nil {
			if !s.sessionCaps(ss).AuthCapture {
				s.mu.Unlock()
				return Attempt{}, notSupported(s.name, "partial capture")
			}
			if !strings.EqualFold(req.Amount.Currency, amt.Currency) || req.Amount.Minor <= 0 || req.Amount.Minor > amt.Minor {
				s.mu.Unlock()
				return Attempt{}, apperr.Invalid("invalid capture", apperr.Field("amount", "invalid", "1..authorised amount in the payment currency"))
			}
			amt = money.New(req.Amount.Minor, amt.Currency)
		}
		s.capture(ss, amt)
		pending = append(pending, s.queue(ss.owner, s.event(EventPaymentSucceeded, ss))...)
	default:
		id, status := ss.at.ID, ss.at.Status
		s.mu.Unlock()
		s.flush(ctx, pending)
		return Attempt{}, ErrInvalidState.WithMessage("payment %s is %s; only authorised payments can be captured", id, status)
	}
	out := cloneAttempt(ss.at)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// Void implements Provider: an open session expires, an authorisation is voided (bKash v2 payments: see BkashV2).
func (s *Simulator) Void(ctx context.Context, req VoidRequest) (Attempt, error) {
	return s.void(ctx, req, s.caps.Void)
}

// void voids through a view that can (supported: the instance's capabilities, or the BkashV2 view).
func (s *Simulator) void(ctx context.Context, req VoidRequest, supported bool) (Attempt, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Attempt{}, err
	}
	if !supported {
		return Attempt{}, notSupported(s.name, "void")
	}
	s.mu.Lock()
	if err := s.failure("void"); err != nil {
		s.mu.Unlock()
		return Attempt{}, err
	}
	ss, ok := s.lookup(req.ID)
	if !ok {
		s.mu.Unlock()
		return Attempt{}, apperr.NotFound("payment", req.ID)
	}
	var pending []int
	if s.name == NameBkash && ss.api != BkashAPIV2 { // a v1.2.0-beta payment, whichever view asks: bKash cannot void it
		s.mu.Unlock()
		return Attempt{}, notSupported(s.name, "void")
	}
	if ss.api == BkashAPIV2 { // like the v2 adapter: only a hold can be released
		switch {
		case ss.at.Status == StatusAuthorised && ss.executed:
			ss.at.Status = StatusVoided
			s.touch(ss)
			pending = s.queue(ss.owner, s.event(EventPaymentVoided, ss))
		case ss.at.Status == StatusAuthorised || ss.at.Status == StatusRequiresAction || ss.at.Status == StatusCreated:
			id := ss.at.ID
			s.mu.Unlock()
			return Attempt{}, ErrInvalidState.WithMessage("bkash payment %s was never executed: bKash cannot cancel it; it lapses unexecuted", id)
		}
		out := cloneAttempt(ss.at) // released now, or closed or paid: nothing (more) to release
		s.mu.Unlock()
		s.flush(ctx, pending)
		return out, nil
	}
	switch ss.at.Status {
	case StatusExpired, StatusVoided:
	case StatusRequiresAction, StatusCreated:
		ss.at.Status = StatusExpired
		ss.at.NextAction = NextAction{Type: NextActionNone}
		s.touch(ss)
		pending = s.queue(ss.owner, s.event(EventPaymentExpired, ss))
	case StatusAuthorised:
		ss.at.Status = StatusVoided
		s.touch(ss)
		pending = s.queue(ss.owner, s.event(EventPaymentVoided, ss))
	default:
		s.mu.Unlock()
		return Attempt{}, ErrInvalidState.WithMessage("payment %s is %s; it cannot be voided", ss.at.ID, ss.at.Status)
	}
	out := cloneAttempt(ss.at)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// Refund implements Provider (idempotent by key). The nagad simulator refuses like the live adapter (ManualRefunds:
// refunds are made from the Nagad merchant panel and recorded in Owletly).
func (s *Simulator) Refund(ctx context.Context, req RefundRequest) (Refund, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Refund{}, err
	}
	if s.name == NameNagad {
		return Refund{}, notSupported(NameNagad, "refunds through the API (refund from the Nagad merchant panel and record it)")
	}
	s.mu.Lock()
	if err := s.failure("refund"); err != nil {
		s.mu.Unlock()
		return Refund{}, err
	}
	fp := fmt.Sprintf("%s|%d|%s", req.PaymentID, req.Amount.Minor, strings.ToUpper(req.Amount.Currency))
	if id, found, err := s.keyed("refund", req.IdempotencyKey, fp); err != nil || found {
		defer s.mu.Unlock()
		if err != nil {
			return Refund{}, err
		}
		for _, r := range s.refunds {
			if r.ID == id {
				return r, nil
			}
		}
		return Refund{}, apperr.NotFound("refund", id)
	}
	ss, ok := s.lookup(req.PaymentID)
	if !ok {
		s.mu.Unlock()
		return Refund{}, apperr.NotFound("payment", req.PaymentID)
	}
	if ss.at.Status != StatusCaptured && ss.at.Status != StatusPartiallyRefunded {
		s.mu.Unlock()
		return Refund{}, ErrInvalidState.WithMessage("payment %s is %s; only captured payments can be refunded", ss.at.ID, ss.at.Status)
	}
	remaining := ss.at.AmountCaptured.Minor - ss.at.AmountRefunded.Minor - ss.disputeLost
	if !strings.EqualFold(req.Amount.Currency, ss.at.Amount.Currency) || req.Amount.Minor <= 0 || req.Amount.Minor > remaining {
		s.mu.Unlock()
		return Refund{}, apperr.Invalid("invalid refund", apperr.Field("amount", "invalid",
			fmt.Sprintf("1..%d minor units of %s", remaining, ss.at.Amount.Currency)))
	}
	if req.Amount.Minor < remaining && !s.caps.RefundPartial {
		s.mu.Unlock()
		return Refund{}, notSupported(s.name, "partial refunds")
	}
	r := Refund{ID: s.id("simref", req.IdempotencyKey), PaymentID: ss.at.ID, Amount: money.New(req.Amount.Minor, ss.at.Amount.Currency),
		Status: RefundSucceeded, Reason: req.Reason, CreatedAt: s.clk.Now()}
	if s.name == NameSSLCommerz {
		// like SSLCommerz: the refund is initiated (pending) and completes when RefundStatus is asked; no notification
		r.Status = RefundPending
		s.refunds = append(s.refunds, r)
		s.keys["refund|"+req.IdempotencyKey] = simKeyed{id: r.ID, fingerprint: fp}
		s.mu.Unlock()
		return r, nil
	}
	s.refunds = append(s.refunds, r)
	s.keys["refund|"+req.IdempotencyKey] = simKeyed{id: r.ID, fingerprint: fp}
	ss.at.AmountRefunded = money.New(ss.at.AmountRefunded.Minor+r.Amount.Minor, r.Amount.Currency)
	ss.at.Status = refundedStatus(ss)
	s.touch(ss)
	ev := s.event(EventPaymentRefunded, ss)
	ev.RefundID = r.ID
	pending := s.queue(ss.owner, ev)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return r, nil
}

// RefundStatus implements RefundQuerier: a pending refund (the sslcommerz simulator's) completes now — the payment's
// refunded amount grows and the refund is returned succeeded. Settled refunds are returned as they are.
func (s *Simulator) RefundStatus(_ context.Context, refundID string) (Refund, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failure("refund_status"); err != nil {
		return Refund{}, err
	}
	for i, r := range s.refunds {
		if r.ID != refundID {
			continue
		}
		if r.Status != RefundPending {
			return r, nil
		}
		ss, ok := s.lookup(r.PaymentID)
		if !ok {
			return Refund{}, apperr.NotFound("payment", r.PaymentID)
		}
		remaining := ss.at.AmountCaptured.Minor - ss.at.AmountRefunded.Minor - ss.disputeLost
		if r.Amount.Minor > remaining {
			r.Status, r.FailureCode = RefundFailed, "exceeds_captured"
			s.refunds[i] = r
			return r, nil
		}
		ss.at.AmountRefunded = money.New(ss.at.AmountRefunded.Minor+r.Amount.Minor, r.Amount.Currency)
		ss.at.Status = refundedStatus(ss)
		s.touch(ss)
		r.Status = RefundSucceeded
		s.refunds[i] = r
		return r, nil
	}
	return Refund{}, apperr.NotFound("refund", refundID)
}

// Refunds lists refunds (oldest first).
func (s *Simulator) Refunds() []Refund {
	s.mu.rLock()
	defer s.mu.rUnlock()
	return append([]Refund(nil), s.refunds...)
}

// Dispute opens a chargeback on a captured payment (dispute.opened).
func (s *Simulator) Dispute(ctx context.Context, id string) (Attempt, error) {
	s.mu.Lock()
	ss, ok := s.lookup(id)
	if !ok {
		s.mu.Unlock()
		return Attempt{}, apperr.NotFound("payment", id)
	}
	if ss.at.Status != StatusCaptured && ss.at.Status != StatusPartiallyRefunded {
		s.mu.Unlock()
		return Attempt{}, ErrInvalidState.WithMessage("payment %s is %s; only captured payments can be disputed", id, ss.at.Status)
	}
	ss.at.Status = StatusDisputed
	s.touch(ss)
	ev := s.event(EventDisputeOpened, ss)
	ev.DisputeID = s.id("simdp", ss.at.ID)
	ev.Status = "needs_response"
	amt := money.New(ss.at.AmountCaptured.Minor-ss.at.AmountRefunded.Minor-ss.disputeLost, ss.at.Amount.Currency)
	ev.Amount = &amt
	pending := s.queue(ss.owner, ev)
	out := cloneAttempt(ss.at)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// ResolveDispute closes a dispute: won → captured again; lost → refunded (the disputed amount is gone). A lost amount
// is kept apart from AmountRefunded, which counts refunds only, like Stripe's charge.amount_refunded (BUG-0442).
func (s *Simulator) ResolveDispute(ctx context.Context, id string, won bool) (Attempt, error) {
	s.mu.Lock()
	ss, ok := s.lookup(id)
	if !ok {
		s.mu.Unlock()
		return Attempt{}, apperr.NotFound("payment", id)
	}
	if ss.at.Status != StatusDisputed {
		s.mu.Unlock()
		return Attempt{}, ErrInvalidState.WithMessage("payment %s is not disputed", id)
	}
	result := "won"
	s.touch(ss)
	ss.at.Status = StatusCaptured
	if ss.at.AmountRefunded.Minor > 0 {
		ss.at.Status = StatusPartiallyRefunded
	}
	if !won { // the disputed (not yet refunded) amount is gone; it settles as a dispute line, not a refund
		result = "lost"
		ss.disputeLost += ss.at.AmountCaptured.Minor - ss.at.AmountRefunded.Minor - ss.disputeLost
		ss.at.Status = refundedStatus(ss)
	}
	ev := s.event(EventDisputeClosed, ss)
	ev.DisputeID = s.id("simdp", ss.at.ID)
	ev.Status = result
	pending := s.queue(ss.owner, ev)
	out := cloneAttempt(ss.at)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// refundedStatus is a paid attempt's status once refunds and lost disputes are taken off (caller holds s.mu).
func refundedStatus(ss *simSession) string {
	if ss.at.AmountRefunded.Minor+ss.disputeLost >= ss.at.AmountCaptured.Minor {
		return StatusRefunded
	}
	return StatusPartiallyRefunded
}

// Payout settles everything captured (minus refunds and fees) for a tenant and not yet paid out, one
// settlement per currency, and delivers payout.paid to each owner involved.
func (s *Simulator) Payout(ctx context.Context, tenantID uuid.UUID) ([]Settlement, error) {
	if !s.caps.Settlements {
		return nil, notSupported(s.name, "settlement reports")
	}
	s.mu.Lock()
	now := s.clk.Now()
	byCur := map[string]*Settlement{}
	owners := map[string]map[string]bool{} // currency → owners
	var curs []string
	for _, id := range s.order {
		ss := s.sessions[id]
		if ss.tenant != tenantID || ss.kind != SimKindPayment {
			continue
		}
		refunded := ss.at.AmountRefunded.Minor
		capd, refd, lost := ss.at.AmountCaptured.Minor-ss.settledCap, refunded-ss.settledRef, ss.disputeLost-ss.settledDisp
		if capd == 0 && refd == 0 && lost == 0 {
			continue
		}
		cur := ss.at.Amount.Currency
		st, ok := byCur[cur]
		if !ok {
			st = &Settlement{Status: "paid", Gross: money.Zero(cur), Fees: money.Zero(cur), Net: money.Zero(cur), ArrivalDate: now, CreatedAt: now}
			byCur[cur], owners[cur] = st, map[string]bool{}
			curs = append(curs, cur)
		}
		owners[cur][ss.owner] = true
		if capd > 0 {
			gross := money.New(capd, cur)
			fee := s.fee(gross)
			st.Lines = append(st.Lines, SettlementLine{Type: LineCharge, PaymentID: ss.at.ID, SourceID: ss.at.ChargeID,
				Gross: gross, Fee: fee, Net: money.New(gross.Minor-fee.Minor, cur)})
		}
		if refd > 0 {
			st.Lines = append(st.Lines, SettlementLine{Type: LineRefund, PaymentID: ss.at.ID, Gross: money.New(-refd, cur),
				Fee: money.Zero(cur), Net: money.New(-refd, cur)})
		}
		if lost > 0 {
			st.Lines = append(st.Lines, SettlementLine{Type: LineDispute, PaymentID: ss.at.ID, SourceID: s.id("simdp", ss.at.ID),
				Gross: money.New(-lost, cur), Fee: money.Zero(cur), Net: money.New(-lost, cur)})
		}
		ss.settledCap, ss.settledRef, ss.settledDisp = ss.at.AmountCaptured.Minor, refunded, ss.disputeLost
		s.touch(ss)
	}
	var out []Settlement
	var pending []int
	for _, cur := range curs {
		st := byCur[cur]
		for _, l := range st.Lines {
			st.Gross.Minor += l.Gross.Minor
			st.Fees.Minor += l.Fee.Minor
			st.Net.Minor += l.Net.Minor
		}
		st.ID = s.nextID("simpo")
		s.payouts = append(s.payouts, simPayout{s: cloneSettlement(*st), tenant: tenantID})
		out = append(out, cloneSettlement(*st))
		for owner := range owners[cur] {
			net := st.Net
			ev := Event{ID: s.nextID("simevt"), Type: EventPayoutPaid, ProviderType: "simulator." + EventPayoutPaid, Provider: s.name,
				Mode: ModeSimulator, CreatedAt: now, TenantID: tenantID, Owner: owner, PayoutID: st.ID, Status: "paid", Amount: &net}
			pending = append(pending, s.queue(owner, ev)...)
		}
	}
	s.mu.Unlock()
	s.flush(ctx, pending)
	return out, nil
}

// ListSettlements implements Provider.
func (s *Simulator) ListSettlements(_ context.Context, q SettlementQuery) ([]Settlement, error) {
	if !s.caps.Settlements {
		return nil, notSupported(s.name, "settlement reports")
	}
	s.mu.rLock()
	defer s.mu.rUnlock()
	if err := s.failure("settlements"); err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 100
	}
	out := []Settlement{}
	for _, p := range s.payouts {
		if q.TenantID != uuid.Nil && p.tenant != q.TenantID {
			continue
		}
		if (!q.From.IsZero() && p.s.CreatedAt.Before(q.From)) || (!q.To.IsZero() && p.s.CreatedAt.After(q.To)) {
			continue
		}
		out = append(out, cloneSettlement(p.s))
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

// ParseWebhook implements Provider: verifies X-Owletly-Signature (timestamped, tolerance 300 s) BEFORE parsing.
// Instances that mimic an unsigned provider (bkash) return the event as a hint (Verified false, NextStep set),
// and also accept bKash-style redirect callbacks (?paymentID=&status=) as hints.
func (s *Simulator) ParseWebhook(in WebhookInput) (Event, error) {
	if len(in.Body) == 0 && in.Query.Get("paymentID") != "" && s.caps.ConfirmRequired {
		return callbackHint(s.name, ModeSimulator, in.Query, s.clk.Now())
	}
	if len(in.Body) == 0 && s.name == NameNagad && in.Query.Get("payment_ref_id") != "" {
		return nagadCallbackHint(ModeSimulator, in.Query, s.clk.Now())
	}
	ev, err := ParseSimulatorWebhook(s.key, in, s.clk.Now())
	if err != nil {
		return Event{}, err
	}
	if ev.Provider != s.name {
		return Event{}, ErrInvalidSignature.WithMessage("webhook from simulator %q parsed by %q", ev.Provider, s.name)
	}
	ev.Verified = s.caps.SignedWebhooks
	if ev.Verified {
		ev.NextStep = NextStepNone
	} else if ev.NextStep == "" {
		ev.NextStep = NextStepRetrieve
	}
	return ev, nil
}

// ParseSimulatorWebhook verifies a simulator webhook with key (SimulatorWebhookKey(secret)) and parses it,
// whichever simulator instance sent it (Event.Provider says which).
func ParseSimulatorWebhook(key string, in WebhookInput, now time.Time) (Event, error) {
	if _, err := VerifyTimestamped(in.Header.Get(SimSignatureHeader), in.Body, []string{key}, DefaultTolerance, now); err != nil {
		return Event{}, err
	}
	var ev Event
	if err := json.Unmarshal(in.Body, &ev); err != nil {
		return Event{}, apperr.BadRequest("invalid_payload", "simulator webhook: "+err.Error())
	}
	if ev.ID == "" || ev.Type == "" || ev.Provider == "" {
		return Event{}, apperr.BadRequest("invalid_payload", "simulator webhook: id, type and provider are required")
	}
	ev.Mode = ModeSimulator
	ev.Verified = true
	return ev, nil
}

// nagadCallbackHint turns a Nagad-style redirect callback (?payment_ref_id=&status=Success|Aborted|…) into an
// unverified hint: whatever the status says, the owner retrieves (verifies) the payment (D-057).
func nagadCallbackHint(mode string, q url.Values, now time.Time) (Event, error) {
	id := strings.TrimSpace(q.Get("payment_ref_id"))
	if id == "" || len(id) > 200 {
		return Event{}, apperr.BadRequest("invalid_payload", "payment_ref_id is required")
	}
	ev := Event{Type: EventPaymentFailed, ProviderType: "callback." + q.Get("status"), Provider: NameNagad, Mode: mode,
		NextStep: NextStepRetrieve, CreatedAt: now, AttemptID: id, PaymentID: id, Status: StatusFailed}
	if strings.EqualFold(q.Get("status"), "success") {
		ev.Type, ev.Status = EventPaymentSucceeded, StatusCaptured
	}
	return ev, nil
}

// callbackHint turns a bKash-style redirect callback (?paymentID=&status=success|failure|cancel) into an
// unverified hint: success → capture (execute) it; anything else → retrieve it (D-057).
func callbackHint(provider, mode string, q url.Values, now time.Time) (Event, error) {
	id := strings.TrimSpace(orStr(q.Get("paymentID"), q.Get("paymentId")))
	if id == "" || len(id) > 200 {
		return Event{}, apperr.BadRequest("invalid_payload", "paymentID is required")
	}
	ev := Event{Type: EventPaymentFailed, ProviderType: "callback." + q.Get("status"), Provider: provider, Mode: mode,
		NextStep: NextStepRetrieve, CreatedAt: now, AttemptID: id, PaymentID: id, Status: StatusFailed}
	switch strings.ToLower(q.Get("status")) {
	case "success":
		ev.Type, ev.Status, ev.NextStep = EventPaymentAuthorised, StatusAuthorised, NextStepCapture
	case "cancel":
		ev.FailureCode = "customer_cancelled"
	default:
		ev.FailureCode = "failure"
	}
	return ev, nil
}
