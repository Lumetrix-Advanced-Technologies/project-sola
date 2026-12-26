package payment

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// --- sessions ------------------------------------------------------------------------------------------------

func (s *Simulator) lookup(id string) (*simSession, bool) { // caller holds s.mu; id or token
	if ss, ok := s.sessions[id]; ok {
		return ss, true
	}
	if aid, ok := s.tokens[id]; ok {
		return s.sessions[aid], true
	}
	if strings.HasPrefix(id, "sim_") {
		if c, err := parseToken(s.tokKey, id); err == nil && c.P == s.name && (c.K == SimKindPayment || c.K == SimKindSubscription) && s.adoptable(c) {
			return s.adopt(id, c), true
		}
	}
	return nil, false
}

// adopt re-creates a session from its token (another process or a restart created it).
func (s *Simulator) adopt(token string, c simClaims) *simSession { // caller holds s.mu
	if ss, ok := s.sessions[c.I]; ok {
		return ss
	}
	exp := time.Unix(c.E, 0).UTC()
	ss := &simSession{kind: c.K, token: token, owner: c.O, tenant: c.T, returnURL: "", capture: orStr(c.M, CaptureAutomatic), api: c.X,
		at: Attempt{Provider: s.name, Mode: ModeSimulator, ID: c.I, Reference: c.R, Status: StatusRequiresAction,
			Amount: money.New(c.A, c.C), AmountCaptured: money.Zero(c.C), AmountRefunded: money.Zero(c.C),
			NextAction: NextAction{Type: NextActionRedirect, URL: s.pageURL(token)}, CustomerID: c.U,
			Metadata: simMeta(c.T, c.O, "", c.R, nil), CreatedAt: s.clk.Now(), ExpiresAt: &exp}}
	if c.K == SimKindPayment {
		ss.at.PaymentID = c.I
	}
	if c.K == SimKindSubscription {
		ss.price = &Price{Amount: money.New(c.A, c.C), Interval: orStr(c.N, IntervalMonth), IntervalCount: 1}
	}
	s.sessions[c.I] = ss
	s.tokens[token] = c.I
	s.order = append(s.order, c.I)
	s.changed() // the TEST page and Retrieve only read otherwise (rLock)
	return ss
}

func (s *Simulator) view(ss *simSession) SimSession { // caller holds s.mu
	v := SimSession{Token: ss.token, Kind: ss.kind, Provider: s.name, Owner: ss.owner, TenantID: ss.tenant, ID: ss.at.ID,
		Status: ss.at.Status, Amount: ss.at.Amount, Description: ss.description, TrialDays: ss.trialDays,
		ReturnURL: ss.returnURL, CancelURL: ss.cancelURL, Test: true, API: ss.api}
	if ss.price != nil {
		p := *ss.price
		v.Price = &p
	}
	if ss.at.ExpiresAt != nil {
		v.ExpiresAt = *ss.at.ExpiresAt
	}
	if ss.outcome != "" || ss.at.Status == StatusExpired {
		v.RedirectURL = s.redirectFor(ss)
	}
	return v
}

// redirectFor mimics the provider: bKash calls its callback with ?paymentID=&status=; Nagad sends the payer to its
// callback URL with ?payment_ref_id=&status=Success|Aborted whatever the outcome; hosted card pages go to the success
// URL (with {CHECKOUT_SESSION_ID} filled in) or the cancel URL.
func (s *Simulator) redirectFor(ss *simSession) string {
	if s.name == NameNagad && ss.returnURL != "" && ss.kind != SimKindSubscription {
		st := "Aborted"
		if ss.outcome == OutcomeApprove {
			st = "Success"
		}
		u, err := url.Parse(ss.returnURL)
		if err != nil {
			return ss.returnURL
		}
		q := u.Query()
		q.Set("payment_ref_id", ss.at.ID)
		q.Set("status", st)
		u.RawQuery = q.Encode()
		return u.String()
	}
	if s.caps.ConfirmRequired && ss.returnURL != "" {
		st := map[string]string{OutcomeApprove: "success", OutcomeDecline: "failure", OutcomeCancel: "cancel"}[ss.outcome]
		if st == "" {
			st = "failure"
		}
		u, err := url.Parse(ss.returnURL)
		if err != nil {
			return ss.returnURL
		}
		q := u.Query()
		q.Set("paymentID", ss.at.ID)
		q.Set("status", st)
		u.RawQuery = q.Encode()
		return u.String()
	}
	if ss.outcome == OutcomeApprove {
		return strings.ReplaceAll(ss.returnURL, "{CHECKOUT_SESSION_ID}", ss.at.ID)
	}
	return orStr(ss.cancelURL, ss.returnURL)
}

// Session returns the TEST page's view of a token (adopting it if this process does not know it).
func (s *Simulator) Session(token string) (SimSession, error) {
	c, err := parseToken(s.tokKey, token)
	if err != nil || c.P != s.name {
		return SimSession{}, apperr.NotFound("simulator session", nil)
	}
	s.mu.rLock()
	defer s.mu.rUnlock()
	if c.K == SimKindOnboarding {
		a, ok := s.accounts[c.I]
		if !ok {
			return SimSession{}, apperr.NotFound("simulator session", nil)
		}
		v := SimSession{Token: token, Kind: c.K, Provider: s.name, Owner: c.O, TenantID: c.T, ID: c.I, Status: "pending",
			ExpiresAt: time.Unix(c.E, 0).UTC(), Test: true}
		switch {
		case a.acct.ChargesEnabled:
			v.Status = "enabled"
		case c.expired(s.clk.Now()):
			// like a Stripe account link past its expiry: nothing to finish here, only the way to a new link (the refresh
			// URL the link was made with; BUG-0999)
			v.Status, v.ReturnURL, v.RedirectURL = StatusExpired, c.L, c.L
		}
		return v, nil
	}
	if c.K == SimKindPortal { // nothing to show but the way back (no state: the token says it all)
		st := "open"
		if c.expired(s.clk.Now()) { // past simPortalTTL: expired, still with the way back (BUG-0999)
			st = StatusExpired
		}
		return SimSession{Token: token, Kind: c.K, Provider: s.name, Owner: c.O, TenantID: c.T, ID: c.I, Status: st,
			Description: "Manage your subscription (TEST)", ReturnURL: c.L, RedirectURL: c.L, ExpiresAt: time.Unix(c.E, 0).UTC(), Test: true}, nil
	}
	if c.K == SimKindInvoice {
		si, ok := s.invoices[c.I]
		if !ok {
			return SimSession{}, apperr.NotFound("simulator session", nil)
		}
		v := SimSession{Token: token, Kind: c.K, Provider: s.name, Owner: c.O, TenantID: c.T, ID: c.I, Status: StatusRequiresAction,
			Description: "Confirm the card payment of your subscription renewal (3-D Secure)", ExpiresAt: time.Unix(c.E, 0).UTC(), Test: true}
		if si.inv.Status != "open" || !si.inv.ActionRequired {
			v.Status = si.inv.Status
		}
		if si.inv.AmountDue != nil {
			v.Amount = *si.inv.AmountDue
		}
		return v, nil
	}
	ss, ok := s.lookup(token)
	if !ok { // a kind without a hosted session (none today; never a nil session)
		return SimSession{}, apperr.NotFound("simulator session", nil)
	}
	return s.view(ss), nil
}

// Sessions lists hosted sessions (oldest first).
func (s *Simulator) Sessions() []SimSession {
	s.mu.rLock()
	defer s.mu.rUnlock()
	out := make([]SimSession, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, s.view(s.sessions[id]))
	}
	return out
}

// Attempts lists attempts (oldest first).
func (s *Simulator) Attempts() []Attempt {
	s.mu.rLock()
	defer s.mu.rUnlock()
	out := make([]Attempt, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, cloneAttempt(s.sessions[id].at))
	}
	return out
}

// Complete finishes a hosted session with the payer's choice on the TEST page (approve | decline | cancel) and
// delivers the resulting webhooks. Finishing an already-finished session returns it unchanged (no events).
func (s *Simulator) Complete(ctx context.Context, token, outcome string) (SimSession, error) {
	switch outcome {
	case OutcomeApprove, OutcomeDecline, OutcomeCancel:
	default:
		return SimSession{}, apperr.Invalid("invalid outcome", apperr.Field("outcome", "invalid", "approve | decline | cancel"))
	}
	c, err := parseToken(s.tokKey, token)
	if err != nil || c.P != s.name {
		return SimSession{}, apperr.NotFound("simulator session", nil)
	}
	if c.K == SimKindOnboarding {
		if outcome != OutcomeApprove || c.expired(s.clk.Now()) { // an expired link finishes nothing (BUG-0999)
			return s.Session(token)
		}
		if _, err := s.CompleteOnboarding(ctx, c.I); err != nil {
			return SimSession{}, err
		}
		return s.Session(token)
	}
	if c.K == SimKindInvoice {
		if outcome == OutcomeApprove {
			if _, err := s.ConfirmInvoice(ctx, c.I); err != nil {
				return SimSession{}, err
			}
		}
		return s.Session(token)
	}
	if c.K == SimKindPortal { // nothing to finish: the page only goes back (open or expired)
		return s.Session(token)
	}
	s.mu.Lock()
	if err := s.failure("complete"); err != nil {
		s.mu.Unlock()
		return SimSession{}, err
	}
	ss, ok := s.lookup(token)
	if !ok {
		s.mu.Unlock()
		return SimSession{}, apperr.NotFound("simulator session", nil)
	}
	var pending []int
	if ev := s.expireIfDue(ss); ev != "" {
		pending = s.queue(ss.owner, s.event(ev, ss))
	} else if ss.at.Status == StatusRequiresAction || ss.at.Status == StatusCreated {
		pending = s.finish(ss, outcome)
	}
	v := s.view(ss)
	s.mu.Unlock()
	s.flush(ctx, pending)
	return v, nil
}

// expireIfDue applies what time did to a session: an open one past its expiry expires (payment.expired); an
// authorisation not captured within simAuthLapse is voided (payment.voided), like Stripe cancelling an uncaptured
// PaymentIntent after 7 days and bKash releasing an uncaptured hold (BUG-0995). It returns the event to deliver, ""
// when nothing changed (caller holds s.mu).
func (s *Simulator) expireIfDue(ss *simSession) string {
	open := ss.at.Status == StatusRequiresAction || ss.at.Status == StatusCreated
	switch {
	case open && ss.at.ExpiresAt != nil && !s.clk.Now().Before(*ss.at.ExpiresAt):
		ss.at.Status = StatusExpired
		ss.at.NextAction = NextAction{Type: NextActionNone}
	case ss.at.Status == StatusAuthorised && s.lapsed(ss):
		ss.at.Status = StatusVoided
		ss.at.NextAction = NextAction{Type: NextActionNone}
	default:
		return ""
	}
	s.touch(ss)
	s.changed() // Retrieve and the TEST page only read otherwise (rLock)
	if ss.at.Status == StatusVoided {
		return EventPaymentVoided
	}
	return EventPaymentExpired
}

func (s *Simulator) method(ss *simSession) *PaymentMethod {
	if slices.Contains(s.caps.Methods, "card") {
		return &PaymentMethod{Type: "card", Brand: "visa", Last4: "4242", ExpMonth: 12, ExpYear: s.clk.Now().Year() + 3}
	}
	typ := "bkash"
	if len(s.caps.Methods) > 0 {
		typ = s.caps.Methods[0] // the wallet the simulator mimics (bkash, nagad)
	}
	return &PaymentMethod{Type: typ, Last4: last4Digits(ss.payer.Phone)}
}

// fee is the simulated provider fee: card 2.9 % + 30 minor units, bKash 1.5 %, SSLCommerz 2.5 % (its published
// standard rate), banker's rounding.
func (s *Simulator) fee(a money.Amount) money.Amount {
	if s.name == NameBkash || s.name == NameNagad {
		f, _ := a.Percent(150)
		return f
	}
	if s.name == NameSSLCommerz {
		f, _ := a.Percent(250)
		return f
	}
	f, _ := a.Percent(290)
	return money.New(f.Minor+30, a.Currency)
}

func (s *Simulator) capture(ss *simSession, amt money.Amount) { // caller holds s.mu
	now := s.clk.Now()
	ss.at.Status = StatusCaptured
	ss.at.AmountCaptured = amt
	ss.at.CapturedAt = &now
	ss.touched = now
	ss.at.ChargeID = s.id("simch", ss.at.ID)
	f := s.fee(amt)
	ss.at.Fee = &f
	ss.at.NextAction = NextAction{Type: NextActionNone}
}

// finish applies the payer's choice (caller holds s.mu).
func (s *Simulator) finish(ss *simSession, outcome string) []int {
	ss.outcome = outcome
	ss.at.NextAction = NextAction{Type: NextActionNone}
	switch outcome {
	case OutcomeDecline, OutcomeCancel:
		ss.at.Status = StatusFailed
		ss.at.FailureCode = "customer_cancelled"
		ss.at.FailureMessage = "the payer cancelled on the TEST page"
		if outcome == OutcomeDecline {
			ss.at.FailureCode, ss.at.FailureMessage = "card_declined", "the TEST payment was declined"
			if !slices.Contains(s.caps.Methods, "card") {
				ss.at.FailureCode, ss.at.FailureMessage = "insufficient_balance", "the TEST wallet has insufficient balance"
			}
		}
		s.touch(ss)
		return s.queue(ss.owner, s.event(EventPaymentFailed, ss))
	}
	ss.at.PaymentMethod = s.method(ss)
	if ss.kind == SimKindSubscription {
		return s.startSubscription(ss)
	}
	if s.caps.ConfirmRequired || ss.capture == CaptureManual {
		ss.at.Status = StatusAuthorised
		s.touch(ss) // the lapse counts from here (expireIfDue)
		ev := s.event(EventPaymentAuthorised, ss)
		if s.caps.ConfirmRequired {
			ev.NextStep = NextStepCapture
		}
		return s.queue(ss.owner, ev)
	}
	s.capture(ss, ss.at.Amount)
	return s.queue(ss.owner, s.event(EventPaymentSucceeded, ss))
}

// ExpireDue expires every open session past its expiry and voids every authorisation past simAuthLapse, and delivers
// payment.expired or payment.voided for each.
func (s *Simulator) ExpireDue(ctx context.Context) int {
	s.mu.Lock()
	var pending []int
	for _, id := range s.order {
		ss := s.sessions[id]
		if ev := s.expireIfDue(ss); ev != "" {
			pending = append(pending, s.queue(ss.owner, s.event(ev, ss))...)
		}
	}
	s.mu.Unlock()
	s.flush(ctx, pending)
	return len(pending)
}
