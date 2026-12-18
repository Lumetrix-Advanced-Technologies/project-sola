package books

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// propProviders are the payments providers of the property test with their clearing accounts (the defaults of the
// books setting payment_provider_accounts). SSLCommerz captures carry the provider's own fee (capture_fee_providers).
var propProviders = []struct{ name, clearing string }{{"stripe", "1156"}, {"sslcommerz", "1155"}, {"bkash", "1150"}}

// propMaxEvents bounds the random part of a sequence (the closing disputes and final payouts come on top).
const propMaxEvents = 40

// BUG-0480 (ADR-0021 Confirmation): the online-payments ledger invariants hold for ANY sequence of captures, partial
// refunds, chargebacks (won or lost) and payouts, delivered with duplicates and out of order. After every delivery:
// each provider's clearing account = captured − capture fees − refunded − held − lost − paid out; payments held in
// disputes (1157) = the open disputes; customer advances (2310) = captured − refunded − lost; bank = Σ net payouts;
// gateway fees = Σ fees; and the books are sound (every entry balances, balance-sheet identity, integrity verifier).
// At the end, with every dispute closed and every provider paid out, clearing and the hold are zero.
//
// Fixed seeds keep CI deterministic; OWLETLY_PROP_SEED=<n> replays one seed and <from>-<to> explores a range. A failure
// logs its seed and sequence.
func TestPaymentsLedgerPropertyRandomSequences(t *testing.T) {
	seeds := []uint64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	if s := strings.TrimSpace(os.Getenv("OWLETLY_PROP_SEED")); s != "" {
		from, to, isRange := strings.Cut(s, "-")
		a, err := strconv.ParseUint(from, 10, 64)
		b := a
		if err == nil && isRange {
			b, err = strconv.ParseUint(to, 10, 64)
		}
		if err != nil || b < a {
			t.Fatalf("OWLETLY_PROP_SEED=%q: want <n> or <from>-<to>", s)
		}
		seeds = nil
		for n := a; n <= b; n++ {
			seeds = append(seeds, n)
		}
	}
	for _, seed := range seeds {
		t.Run(fmt.Sprintf("seed_%d", seed), func(t *testing.T) {
			p := &paymentsProperty{e: newTestEnv(t), r: rand.New(rand.NewPCG(seed, seed)), seed: seed,
				at: time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC), clearing: map[string]int64{}}
			p.run(t)
		})
	}
}

// propAttempt is one captured payment of the model.
type propAttempt struct {
	capture                  contracts.PaymentEvent
	captured, refunded, lost int64
	open                     *contracts.DisputeEvent // the dispute holding part of it (nil when none is open)
	disputed                 bool                    // one dispute per payment
}

// held is what the open dispute holds.
func (a *propAttempt) held() int64 {
	if a.open == nil {
		return 0
	}
	return a.open.Amount.Minor
}

// refundable is what can still be refunded or disputed: nothing while a dispute is open (providers refuse a refund
// of a disputed payment).
func (a *propAttempt) refundable() int64 {
	if a.open != nil {
		return 0
	}
	return a.captured - a.refunded - a.lost
}

type propEvent struct {
	typ  string
	data any
}

type paymentsProperty struct {
	e    *testEnv
	r    *rand.Rand
	seed uint64
	at   time.Time
	log  []string    // the sequence, for the failure message
	sent []propEvent // everything published, for late duplicates
	pays []*propAttempt
	// deliveries checked so far
	checks int
	// the model
	clearing                   map[string]int64 // provider → expected clearing balance
	held, advances, bank, fees int64
}

func (p *paymentsProperty) run(t *testing.T) {
	for range 3 + p.r.IntN(3) {
		p.capture(t)
	}
	for len(p.sent) < propMaxEvents {
		var done bool
		switch k := p.r.IntN(100); {
		case k < 22:
			done = p.capture(t)
		case k < 42:
			done = p.refund(t)
		case k < 57:
			done = p.dispute(t)
		case k < 69:
			done = p.closeDispute(t)
		case k < 81:
			done = p.payout(t)
		default:
			done = p.duplicate(t)
		}
		if !done {
			p.capture(t)
		}
	}
	for p.closeDispute(t) {
	}
	for _, pr := range propProviders {
		if p.clearing[pr.name] != 0 {
			p.settle(t, pr.name, p.clearing[pr.name])
		}
	}
	// the model's own bookkeeping: customer advances are what was captured and neither refunded nor lost
	var want int64
	for _, a := range p.pays {
		want += a.captured - a.refunded - a.lost
	}
	if p.advances != want || p.held != 0 {
		p.fail(t, "model: advances %d, want %d; held %d", p.advances, want, p.held)
	}
	for _, pr := range propProviders {
		if p.clearing[pr.name] != 0 {
			p.fail(t, "model: %s clearing %d after the final payout", pr.name, p.clearing[pr.name])
		}
	}
	p.e.assertBooksSound(t)
}

func (p *paymentsProperty) fail(t *testing.T, format string, args ...any) {
	t.Helper()
	t.Fatalf("seed %d (replay: OWLETLY_PROP_SEED=%d): %s\nsequence:\n  %s", p.seed, p.seed, fmt.Sprintf(format, args...),
		strings.Join(p.log, "\n  "))
}

// publish writes one delivery to the outbox.
func (p *paymentsProperty) publish(t *testing.T, typ string, data any, note string) {
	t.Helper()
	p.at = p.at.Add(5 * time.Minute)
	p.e.publish(t, typ, p.at, data)
	p.sent = append(p.sent, propEvent{typ, data})
	p.log = append(p.log, fmt.Sprintf("#%d %s", len(p.sent), note))
}

// deliver drains the outbox (twice, a minute apart, so a delivery books asked to retry — a refund that arrived
// before its capture — is processed), then checks the ledger against the model.
func (p *paymentsProperty) deliver(t *testing.T) {
	t.Helper()
	p.e.drain(t)
	p.e.Clock.Advance(time.Minute)
	p.e.drain(t)
	tb, err := p.e.s.TrialBalance(p.e.ctx, p.e.Tenant, uuid.Nil, NewDate(2020, 1, 1), p.e.today(), true)
	if err != nil {
		t.Fatalf("trial balance: %v", err)
	}
	got := map[string]int64{}
	for _, r := range tb.Rows {
		got[r.Code] = r.BalanceMinor
	}
	if !tb.Balanced {
		p.fail(t, "trial balance not balanced: %+v", tb.Totals)
	}
	for _, pr := range propProviders {
		if got[pr.clearing] != p.clearing[pr.name] {
			p.fail(t, "%s clearing %s = %d, want %d", pr.name, pr.clearing, got[pr.clearing], p.clearing[pr.name])
		}
	}
	for _, c := range []struct {
		code string
		want int64
	}{{"1157", p.held}, {"2310", p.advances}, {"1110", p.bank}, {"6310", p.fees}} {
		if got[c.code] != c.want {
			p.fail(t, "account %s = %d, want %d", c.code, got[c.code], c.want)
		}
	}
	if p.checks++; p.checks%5 == 0 { // the full soundness check is slower: every few deliveries, and at the end
		p.e.assertBooksSound(t)
	}
}

func (p *paymentsProperty) pick(ok func(*propAttempt) bool) *propAttempt {
	var c []*propAttempt
	for _, a := range p.pays {
		if ok(a) {
			c = append(c, a)
		}
	}
	if len(c) == 0 {
		return nil
	}
	return c[p.r.IntN(len(c))]
}

// capture: a new order paid online; sometimes a partial refund of it is delivered before the capture itself.
func (p *paymentsProperty) capture(t *testing.T) bool {
	t.Helper()
	pr := propProviders[p.r.IntN(len(propProviders))].name
	amount := 10000 + p.r.Int64N(290001)
	ev := capturedEvent(uuid.New(), uuid.New(), pr, amount)
	if p.r.IntN(3) == 0 {
		ev.Purpose = contracts.PaymentPurposeAdvanceFee
	}
	var fee int64
	if pr == "sslcommerz" {
		fee = 1 + p.r.Int64N(amount/40)
		f := money.BDT(fee)
		ev.Fee = &f
	}
	a := &propAttempt{capture: ev, captured: amount}
	p.pays = append(p.pays, a)
	p.clearing[pr] += amount - fee
	p.fees += fee
	p.advances += amount
	note := fmt.Sprintf("capture %s %s %d (fee %d, %s)", pr, ev.AttemptID.String()[:8], amount, fee, ev.Purpose)
	if p.r.IntN(5) == 0 {
		rf := p.refundOf(a, 1+p.r.Int64N(amount/2))
		p.publish(t, contracts.EventPaymentRefunded, rf, fmt.Sprintf("refund %d of %s, delivered BEFORE its capture", rf.Refund.Amount.Minor,
			ev.AttemptID.String()[:8]))
	}
	p.publish(t, contracts.EventPaymentCaptured, ev, note)
	if p.r.IntN(4) == 0 {
		p.publish(t, contracts.EventPaymentCaptured, ev, "duplicate delivery of the capture")
	}
	p.deliver(t)
	return true
}

// refundOf makes the payments.payment.refunded payload of a refund of amount and books it in the model.
func (p *paymentsProperty) refundOf(a *propAttempt, amount int64) contracts.PaymentEvent {
	a.refunded += amount
	ev := a.capture
	ev.Status, ev.AmountRefunded = contracts.PaymentPartiallyRefunded, money.BDT(a.refunded)
	if a.refunded+a.lost == a.captured {
		ev.Status = contracts.PaymentRefunded
	}
	ev.Refund = &contracts.PaymentRefund{ID: uuid.New(), AttemptID: ev.AttemptID, Amount: money.BDT(amount), Status: contracts.PaymentRefundSucceeded}
	p.clearing[ev.Provider] -= amount
	p.advances -= amount
	return ev
}

func (p *paymentsProperty) refund(t *testing.T) bool {
	t.Helper()
	a := p.pick(func(a *propAttempt) bool { return a.refundable() > 0 })
	if a == nil {
		return false
	}
	ev := p.refundOf(a, 1+p.r.Int64N(a.refundable()))
	p.publish(t, contracts.EventPaymentRefunded, ev, fmt.Sprintf("refund %d of %s", ev.Refund.Amount.Minor, ev.AttemptID.String()[:8]))
	p.deliver(t)
	return true
}

// dispute opens a chargeback on part of a payment: left open (closed by a later step), closed at once, or closed
// with the closing delivered before the opening.
func (p *paymentsProperty) dispute(t *testing.T) bool {
	t.Helper()
	a := p.pick(func(a *propAttempt) bool { return !a.disputed && a.refundable() > 0 })
	if a == nil {
		return false
	}
	amount := 1 + p.r.Int64N(a.refundable())
	c := a.capture
	d := contracts.DisputeEvent{DisputeID: uuid.New(), AttemptID: c.AttemptID, Purpose: c.Purpose, RefType: c.RefType, RefID: c.RefID,
		Provider: c.Provider, Status: "open", Reason: "fraudulent", Amount: money.BDT(amount)}
	a.disputed = true
	id := d.DisputeID.String()[:8]
	switch p.r.IntN(4) {
	case 0, 1:
		a.open = &d
		p.held += amount
		p.clearing[c.Provider] -= amount
		p.publish(t, contracts.EventDisputeOpened, d, fmt.Sprintf("dispute %s opened on %s for %d", id, c.AttemptID.String()[:8], amount))
	case 2:
		closed := p.closing(a, d)
		p.publish(t, contracts.EventDisputeOpened, d, fmt.Sprintf("dispute %s opened on %s for %d", id, c.AttemptID.String()[:8], amount))
		p.publish(t, contracts.EventDisputeClosed, closed, fmt.Sprintf("dispute %s closed %s", id, closed.Outcome))
	default:
		closed := p.closing(a, d)
		p.publish(t, contracts.EventDisputeClosed, closed, fmt.Sprintf("dispute %s on %s for %d closed %s, delivered BEFORE its opening", id,
			c.AttemptID.String()[:8], amount, closed.Outcome))
		p.publish(t, contracts.EventDisputeOpened, d, fmt.Sprintf("dispute %s opened (late)", id))
	}
	p.deliver(t)
	return true
}

// closing decides a dispute that is not held in the model (closed in the same step as its opening): won changes
// nothing in the end; lost pays the disputed amount back out of clearing.
func (p *paymentsProperty) closing(a *propAttempt, d contracts.DisputeEvent) contracts.DisputeEvent {
	d.Status, d.Outcome = "won", "won"
	if p.r.IntN(2) == 0 {
		d.Status, d.Outcome = "lost", "lost"
		a.lost += d.Amount.Minor
		p.clearing[d.Provider] -= d.Amount.Minor
		p.advances -= d.Amount.Minor
	}
	return d
}

func (p *paymentsProperty) closeDispute(t *testing.T) bool {
	t.Helper()
	a := p.pick(func(a *propAttempt) bool { return a.open != nil })
	if a == nil {
		return false
	}
	opened := *a.open
	d := opened
	amount := d.Amount.Minor
	d.Status, d.Outcome = "won", "won"
	p.held -= amount
	if p.r.IntN(2) == 0 {
		d.Status, d.Outcome = "lost", "lost"
		a.lost += amount
		p.advances -= amount
	} else {
		p.clearing[d.Provider] += amount
	}
	a.open = nil
	id := d.DisputeID.String()[:8]
	p.publish(t, contracts.EventDisputeClosed, d, fmt.Sprintf("dispute %s closed %s", id, d.Outcome))
	if p.r.IntN(2) == 0 {
		p.publish(t, contracts.EventDisputeClosed, d, fmt.Sprintf("duplicate delivery of dispute %s closed", id))
		p.publish(t, contracts.EventDisputeOpened, opened, fmt.Sprintf("late duplicate of dispute %s opened", id))
	}
	p.deliver(t)
	return true
}

// payout pays part of a provider's clearing out to the bank.
func (p *paymentsProperty) payout(t *testing.T) bool {
	t.Helper()
	pr := propProviders[p.r.IntN(len(propProviders))].name
	if p.clearing[pr] <= 0 {
		return false
	}
	p.settle(t, pr, 1+p.r.Int64N(p.clearing[pr]))
	return true
}

// settle publishes a paid payout of gross (fees from it when positive; a negative payout — refunds after the money
// was paid out — takes money from the bank) and checks the ledger.
func (p *paymentsProperty) settle(t *testing.T, provider string, gross int64) {
	t.Helper()
	var fee int64
	if gross > 0 {
		fee = p.r.Int64N(gross/50 + 1)
	}
	arrival := p.at.Add(5 * time.Minute)
	se := contracts.SettlementEvent{SettlementID: uuid.New(), Provider: provider, ProviderSettlementID: fmt.Sprintf("po_%d_%d", p.seed, len(p.sent)),
		Status: "paid", Gross: money.BDT(gross), Fees: money.BDT(fee), Net: money.BDT(gross - fee), ArrivalDate: &arrival, Lines: 1}
	p.clearing[provider] -= gross
	p.bank += gross - fee
	p.fees += fee
	p.publish(t, contracts.EventSettlementRecorded, se, fmt.Sprintf("payout %s gross %d fees %d", provider, gross, fee))
	if p.r.IntN(4) == 0 {
		p.publish(t, contracts.EventSettlementRecorded, se, "duplicate delivery of the payout")
	}
	p.deliver(t)
}

// duplicate delivers an earlier event again, at any later point (books posts each source exactly once).
func (p *paymentsProperty) duplicate(t *testing.T) bool {
	t.Helper()
	if len(p.sent) == 0 {
		return false
	}
	i := p.r.IntN(len(p.sent))
	ev := p.sent[i]
	p.publish(t, ev.typ, ev.data, fmt.Sprintf("late duplicate of #%d", i+1))
	p.deliver(t)
	return true
}

// A won chargeback whose closing is delivered before its opening (a redelivery after a failed attempt): the late
// opening must not hold the money for good. Found by the property test above (seeds 2 and 3 before the fix).
func TestDisputeWonDeliveredBeforeItsOpening(t *testing.T) {
	e := newTestEnv(t)
	day := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	c := capturedEvent(uuid.New(), uuid.New(), "stripe", 80000)
	e.publish(t, contracts.EventPaymentCaptured, day, c)
	d := contracts.DisputeEvent{DisputeID: uuid.New(), AttemptID: c.AttemptID, Purpose: c.Purpose, RefType: "sales.order", RefID: c.RefID,
		Provider: "stripe", Status: "open", Amount: money.BDT(30000)}
	won := d
	won.Status, won.Outcome = "won", "won"
	e.publish(t, contracts.EventDisputeClosed, day.Add(2*time.Hour), won)
	e.publish(t, contracts.EventDisputeOpened, day.Add(time.Hour), d)
	e.drain(t)
	if e.balance(t, "1157", Date{}) != 0 || e.balance(t, "1156", Date{}) != 80000 || e.balance(t, "2310", Date{}) != 80000 {
		t.Fatalf("won before opened: held %d clearing %d advances %d", e.balance(t, "1157", Date{}), e.balance(t, "1156", Date{}),
			e.balance(t, "2310", Date{}))
	}
	e.assertBooksSound(t)
}
