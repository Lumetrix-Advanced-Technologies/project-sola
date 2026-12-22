// Owned by module shield. Consumers must not edit; request changes from the owner.

package wallet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// Simulator is a deterministic, thread-safe, inspectable wallet.
//
// ExecutePayment outcome by the LAST DIGIT of PayerPhone:
//
//	0-6 completed · 7 failed (insufficient_balance) · 8 cancelled · 9 expired
//
// Payment ids are self-describing (SIMPAY-<NAME>-<created base36>-<amount base36>-<digit><hash6>),
// so ExecutePayment / Verify also answer for payments created by another
// process or before a restart (amount and outcome are recomputed from the id).
//
// Overrides: SetOutcome(paymentID, status), FailWith(op, err), LoseAnswer(op, lost).
type Simulator struct {
	name   string
	clk    clock.Clock
	secret string

	mu       sync.Mutex
	seq      int
	payments map[string]*Payment
	byKey    map[string]string
	order    []string
	outcomes map[string]string
	refunds  []Refund
	refundBy map[string]int // refund idempotency key -> index in refunds
	failures map[string]error
	lost     map[string]bool // ops whose answer is lost after they ran (LoseAnswer)
	latency  map[string]time.Duration
}

// SetLatency makes op ("create", "execute", "verify", "refund") take d before it runs
// (tests of concurrent callers; 0 clears it). The wait happens outside the simulator lock.
func (s *Simulator) SetLatency(op string, d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.latency == nil {
		s.latency = map[string]time.Duration{}
	}
	if d <= 0 {
		delete(s.latency, op)
		return
	}
	s.latency[op] = d
}

func (s *Simulator) wait(ctx context.Context, op string) {
	s.mu.Lock()
	d := s.latency[op]
	s.mu.Unlock()
	if d <= 0 {
		return
	}
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}

// NewSimulator builds a simulator.
func NewSimulator(cfg ikit.Config) *Simulator {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	name := cfg.Name
	if name == "" {
		name = ikit.SimulatorName
	}
	return &Simulator{name: name, clk: clk, secret: cfg.WebhookSecret, payments: map[string]*Payment{},
		byKey: map[string]string{}, outcomes: map[string]string{}, failures: map[string]error{}}
}

// Name implements Provider.
func (s *Simulator) Name() string { return s.name }

// FailWith makes op ("create", "execute", "verify", "refund") fail until cleared with nil.
func (s *Simulator) FailWith(op string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		delete(s.failures, op)
		return
	}
	s.failures[op] = err
}

// LoseAnswer makes op ("refund") run as usual and then answer as a live wallet does when the connection drops after
// the request was sent: the refund is made on the wallet's side, the caller gets ErrRefundOutcomeUnknown (maybeSent;
// BUG-1092 / BUG-1108). false clears it.
func (s *Simulator) LoseAnswer(op string, lost bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lost == nil {
		s.lost = map[string]bool{}
	}
	if !lost {
		delete(s.lost, op)
		return
	}
	s.lost[op] = true
}

// SetOutcome forces the execute outcome for a payment id.
func (s *Simulator) SetOutcome(paymentID, status string) {
	s.mu.Lock()
	s.outcomes[paymentID] = status
	s.mu.Unlock()
}

// Payments lists payments in creation order.
func (s *Simulator) Payments() []Payment {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Payment, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, *s.payments[id])
	}
	return out
}

// Refunds lists refunds.
func (s *Simulator) Refunds() []Refund {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Refund(nil), s.refunds...)
}

// CreatePayment implements Provider.
func (s *Simulator) CreatePayment(ctx context.Context, req PaymentRequest) (Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failures["create"]; err != nil {
		return Payment{}, err
	}
	if req.AmountMinor <= 0 {
		return Payment{}, apperr.Invalid("invalid payment", apperr.Field("amount_minor", "invalid", "must be > 0"))
	}
	if req.IdempotencyKey != "" {
		if id, ok := s.byKey[req.IdempotencyKey]; ok {
			return *s.payments[id], nil
		}
	}
	s.seq++
	now := s.clk.Now()
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%s|%d", s.name, req.IdempotencyKey, req.MerchantRef, s.seq)))
	id := fmt.Sprintf("SIMPAY-%s-%s-%s-%d%s", strings.ToUpper(strings.ReplaceAll(s.name, "-", "")), strconv.FormatInt(now.Unix(), 36),
		strconv.FormatInt(req.AmountMinor, 36), ikit.LastDigit(req.PayerPhone), strings.ToUpper(hex.EncodeToString(sum[:3])))
	cur := req.Currency
	if cur == "" {
		cur = "BDT"
	}
	redirect := "sim://wallet/" + id
	if req.CallbackURL != "" {
		if u, err := url.Parse(req.CallbackURL); err == nil {
			q := u.Query()
			q.Set("paymentID", id)
			q.Set("status", "success")
			u.RawQuery = q.Encode()
			redirect = u.String()
		}
	}
	p := &Payment{Provider: s.name, ID: id, MerchantRef: req.MerchantRef, Status: StatusInitiated, AmountMinor: req.AmountMinor,
		Currency: cur, PayerPhone: req.PayerPhone, RedirectURL: redirect, CreatedAt: now}
	s.payments[id] = p
	s.order = append(s.order, id)
	if req.IdempotencyKey != "" {
		s.byKey[req.IdempotencyKey] = id
	}
	return *p, nil
}

// adopt reconstructs a payment created elsewhere from its self-describing id
// (caller holds s.mu). The payer digit is kept in the synthetic PayerPhone.
func (s *Simulator) adopt(paymentID string) (*Payment, bool) {
	parts := strings.Split(paymentID, "-")
	if len(parts) != 5 || parts[0] != "SIMPAY" || len(parts[4]) != 7 || parts[4][0] < '0' || parts[4][0] > '9' {
		return nil, false
	}
	secs, err1 := strconv.ParseInt(parts[2], 36, 64)
	amount, err2 := strconv.ParseInt(parts[3], 36, 64)
	if err1 != nil || err2 != nil || secs <= 0 || amount <= 0 {
		return nil, false
	}
	p := &Payment{Provider: s.name, ID: paymentID, Status: StatusInitiated, AmountMinor: amount, Currency: "BDT",
		PayerPhone: "+88017000000" + parts[4][:1], CreatedAt: time.Unix(secs, 0).UTC()}
	s.payments[paymentID] = p
	s.order = append(s.order, paymentID)
	return p, true
}

func (s *Simulator) lookup(paymentID string) (*Payment, bool) {
	if p, ok := s.payments[paymentID]; ok {
		return p, true
	}
	return s.adopt(paymentID)
}

func (s *Simulator) outcomeFor(p *Payment) (string, string) {
	if o, ok := s.outcomes[p.ID]; ok {
		return o, ""
	}
	switch ikit.LastDigit(p.PayerPhone) {
	case 7:
		return StatusFailed, "insufficient_balance"
	case 8:
		return StatusCancelled, "customer_cancelled"
	case 9:
		return StatusExpired, "timeout"
	}
	return StatusCompleted, ""
}

// ExecutePayment implements Provider (idempotent: a finished payment is returned as is).
func (s *Simulator) ExecutePayment(ctx context.Context, paymentID string) (Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failures["execute"]; err != nil {
		return Payment{}, err
	}
	p, ok := s.lookup(paymentID)
	if !ok {
		return Payment{}, apperr.NotFound("payment", paymentID)
	}
	if p.Status != StatusInitiated {
		return *p, nil
	}
	st, code := s.outcomeFor(p)
	p.Status, p.FailureCode = st, code
	if st == StatusCompleted {
		now := s.clk.Now()
		p.CompletedAt = &now
		sum := sha256.Sum256([]byte("trx|" + p.ID))
		p.TrxID = "SIMTRX" + strings.ToUpper(hex.EncodeToString(sum[:5]))
	}
	return *p, nil
}

// Verify implements Provider.
func (s *Simulator) Verify(ctx context.Context, paymentID string) (Payment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failures["verify"]; err != nil {
		return Payment{}, err
	}
	p, ok := s.lookup(paymentID)
	if !ok {
		return Payment{}, apperr.NotFound("payment", paymentID)
	}
	return *p, nil
}

// Refund implements Provider.
func (s *Simulator) Refund(ctx context.Context, req RefundRequest) (Refund, error) {
	s.wait(ctx, "refund")
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.failures["refund"]; err != nil {
		return Refund{}, err
	}
	p, ok := s.lookup(req.PaymentID)
	if !ok {
		return Refund{}, apperr.NotFound("payment", req.PaymentID)
	}
	if i, ok := s.refundBy[req.IdempotencyKey]; ok && req.IdempotencyKey != "" {
		return s.refunds[i], nil
	}
	if p.Status != StatusCompleted {
		return Refund{}, apperr.Unprocessable("payment_not_refundable", "only completed payments can be refunded")
	}
	if req.AmountMinor <= 0 || req.AmountMinor > p.AmountMinor {
		return Refund{}, apperr.Invalid("invalid refund", apperr.Field("amount_minor", "invalid", "must be 1..payment amount"))
	}
	r := Refund{ID: fmt.Sprintf("SIMREF-%06d", len(s.refunds)+1), PaymentID: p.ID, AmountMinor: req.AmountMinor, Status: StatusCompleted, At: s.clk.Now()}
	s.refunds = append(s.refunds, r)
	if req.IdempotencyKey != "" {
		if s.refundBy == nil {
			s.refundBy = map[string]int{}
		}
		s.refundBy[req.IdempotencyKey] = len(s.refunds) - 1
	}
	if req.AmountMinor == p.AmountMinor {
		p.Status = StatusRefunded
	}
	if s.lost["refund"] { // executed, answer lost: what a live wallet reports after a dropped connection (httpjson sentErr)
		return Refund{}, ErrRefundOutcomeUnknown.Wrap(errors.New("simulator: connection dropped after the refund request was sent"))
	}
	return r, nil
}

// Webhook builds a signed callback body for the payment's current state.
func (s *Simulator) Webhook(paymentID string) ([]byte, http.Header, error) {
	s.mu.Lock()
	p, ok := s.payments[paymentID]
	var ev WebhookEvent
	if ok {
		ev = WebhookEvent{PaymentID: p.ID, MerchantRef: p.MerchantRef, Status: p.Status, TrxID: p.TrxID, AmountMinor: p.AmountMinor, Currency: p.Currency}
	}
	s.mu.Unlock()
	if !ok {
		return nil, nil, apperr.NotFound("payment", paymentID)
	}
	body, _ := json.Marshal(ev)
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	if s.secret != "" {
		h.Set(ikit.SignatureHeader, "sha256="+ikit.SignHex(s.secret, body))
	}
	return body, h, nil
}

// ParseWebhook implements Provider.
func (s *Simulator) ParseWebhook(body []byte, h http.Header) (WebhookEvent, error) {
	if s.secret != "" && !ikit.VerifyHex(s.secret, body, h.Get(ikit.SignatureHeader)) {
		return WebhookEvent{}, apperr.Unauthorized("invalid webhook signature")
	}
	var ev WebhookEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		return WebhookEvent{}, apperr.BadRequest("invalid_payload", err.Error())
	}
	if ev.PaymentID == "" {
		return WebhookEvent{}, apperr.BadRequest("invalid_payload", "payment_id is required")
	}
	return ev, nil
}

// AsSimulator returns p as *Simulator (tests).
func AsSimulator(p Provider) (*Simulator, error) {
	s, ok := p.(*Simulator)
	if !ok {
		return nil, errors.New("wallet: provider is not a simulator")
	}
	return s, nil
}
