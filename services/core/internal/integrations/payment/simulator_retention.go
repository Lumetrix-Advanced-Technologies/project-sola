package payment

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
)

// --- retention (BUG-0995) -------------------------------------------------------------------------------------

// simEndedRetention is how long a session that is over (over) is kept after its last change: nothing can happen to it
// any more, and owletly-core stops asking about an attempt long before (payments.reconcile_provider looks back 7 days
// by default, a refund is followed for 7 days).
const simEndedRetention = 30 * 24 * time.Hour

// simHeldRetention is how long a session that still holds money (captured, partially refunded, disputed, a refund
// pending or not yet paid out) is kept after its last change: past bKash's 60-day refund window and the card networks'
// usual 120-day chargeback window, so a refund or a dispute a live provider would still take finds its payment. A
// later refund answers not_found, like the payment of a purged simulator.
const simHeldRetention = 180 * 24 * time.Hour

// simAuthLapse is how long an authorisation waits for its capture (or, on bKash, its execute) before it is voided:
// Stripe cancels an uncaptured PaymentIntent after 7 days; bKash releases an uncaptured hold on its own, after a window
// it does not publish (kb/legal/bangladesh-payments-and-bkash.md §3.6), so the simulator takes Stripe's.
const simAuthLapse = 7 * 24 * time.Hour

// simPruneEvery is how often a long-running process runs the retention pass (it also runs when the state is opened).
const simPruneEvery = time.Hour

// touch records a change to a session (caller holds s.mu): the retention counts from its last change, an
// authorisation's lapse from the authorisation.
func (s *Simulator) touch(ss *simSession) { ss.touched = s.clk.Now() }

// lapsed reports whether an authorised session has waited longer than simAuthLapse for its capture: from its
// authorisation (its last change), or, saved before changes were dated, from its TEST page's expiry, which the approval
// always precedes (caller holds s.mu).
func (s *Simulator) lapsed(ss *simSession) bool {
	from := ss.touched
	if from.IsZero() {
		from = ss.at.CreatedAt
		if ss.at.ExpiresAt != nil && ss.at.ExpiresAt.After(from) {
			from = *ss.at.ExpiresAt
		}
	}
	return !s.clk.Now().Before(from.Add(simAuthLapse))
}

// lastChange is the latest of a session's creation, TEST page expiry, capture, last change and last refund (refunded).
// The expiry is always among them, so a dropped session's TEST page token is never adopted again (adoptable).
func lastChange(ss *simSession, refunded time.Time) time.Time {
	last := ss.at.CreatedAt
	for _, t := range []*time.Time{ss.at.ExpiresAt, ss.at.CapturedAt, &ss.touched, &refunded} {
		if t != nil && t.After(last) {
			last = *t
		}
	}
	return last
}

// over reports whether nothing can happen to a session any more: failed, expired, voided, refunded in full (refunds
// and lost disputes) and, where the provider pays out (Settlements), paid out; or still open past its expiry or
// authorised past simAuthLapse (the next look expires or voids it). The rest (captured, partially refunded, disputed,
// owed a payout) still holds money (caller holds s.mu).
func (s *Simulator) over(ss *simSession) bool {
	switch ss.at.Status {
	case StatusFailed, StatusExpired, StatusVoided:
		return true
	case StatusRequiresAction, StatusCreated:
		return ss.at.ExpiresAt != nil && !s.clk.Now().Before(*ss.at.ExpiresAt)
	case StatusAuthorised:
		return s.lapsed(ss)
	case StatusRefunded:
		if s.caps.Settlements && ss.kind == SimKindPayment { // Payout still owes what was not paid out yet
			return ss.settledCap == ss.at.AmountCaptured.Minor && ss.settledRef == ss.at.AmountRefunded.Minor && ss.settledDisp == ss.disputeLost
		}
		return true
	}
	return false
}

// prune runs the retention pass when force is set or the last pass is simPruneEvery old; true when it dropped
// something, which it reports with changed, so even a read-only section writes the smaller state (caller holds s.mu).
func (s *Simulator) prune(force bool) bool {
	now := s.clk.Now()
	if !force && now.Sub(s.store.pruned) < simPruneEvery {
		return false
	}
	s.store.pruned = now
	if !s.pruneLocked(now) {
		return false
	}
	s.changed()
	return true
}

// pruneLocked drops every session whose last change (lastChange) is older than its retention: simEndedRetention when
// it is over (over) and no refund of it is pending, simHeldRetention otherwise. An open session is never dropped before
// its expiry. With it go its TEST page token, its refunds and the idempotency keys that answer with it or its refunds;
// a request that reuses such a key makes a new session or refund (whose id, derived from the key, is the dropped
// one's again: owletly-core's keys name the attempt, so only that attempt can ask). True when something was dropped
// (caller holds s.mu).
func (s *Simulator) pruneLocked(now time.Time) bool {
	pending, lastRefund := map[string]bool{}, map[string]time.Time{}
	for _, r := range s.refunds {
		if r.Status == RefundPending {
			pending[r.PaymentID] = true
		}
		if r.CreatedAt.After(lastRefund[r.PaymentID]) {
			lastRefund[r.PaymentID] = r.CreatedAt
		}
	}
	drop := map[string]bool{}
	for _, id := range s.order {
		ss := s.sessions[id]
		if ss == nil {
			continue
		}
		keep := simHeldRetention
		if !pending[id] && s.over(ss) {
			keep = simEndedRetention
		}
		if lastChange(ss, lastRefund[id]).Before(now.Add(-keep)) {
			drop[id] = true
		}
	}
	return s.dropLocked(drop)
}

// dropLocked removes the sessions named in drop with their tokens and refunds, then every idempotency key that answers
// with anything in drop (sessions, refunds, and whatever else the caller put there: ForgetTenants). True when it
// removed something (caller holds s.mu).
func (s *Simulator) dropLocked(drop map[string]bool) bool {
	if len(drop) == 0 {
		return false
	}
	order := s.order[:0:0]
	for _, id := range s.order {
		if !drop[id] {
			order = append(order, id)
			continue
		}
		if tok := s.sessions[id].token; tok != "" && s.tokens[tok] == id {
			delete(s.tokens, tok)
		}
		delete(s.sessions, id)
	}
	s.order = order
	refunds := s.refunds[:0:0]
	for _, r := range s.refunds {
		if drop[r.PaymentID] {
			drop[r.ID] = true // its idempotency key goes too
			continue
		}
		refunds = append(refunds, r)
	}
	s.refunds = refunds
	for k, v := range s.keys {
		if v.err == nil && drop[v.id] {
			delete(s.keys, k)
		}
	}
	return true
}

// ForgetTenants drops everything the simulator keeps for the given workspaces: their sessions with their tokens and
// refunds, subscriptions with their renewal invoices, customers, connected accounts and payouts, and the idempotency
// keys that answer with any of them. `owletly dev prune-e2e` calls it (ForgetSimulatorTenants) for the E2E workspaces
// it deleted: nothing will ask about them again, and on a dev stack they are most of the file (BUG-0995). It returns
// how many sessions it dropped; the smaller state is written when the section ends.
func (s *Simulator) ForgetTenants(tenants ...uuid.UUID) int {
	gone := map[uuid.UUID]bool{}
	for _, t := range tenants {
		if t != uuid.Nil {
			gone[t] = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(gone) == 0 {
		return 0
	}
	drop, n := map[string]bool{}, 0
	for _, id := range s.order {
		if ss := s.sessions[id]; ss != nil && gone[ss.tenant] {
			drop[id] = true
			n++
		}
	}
	// a customer goes with its workspace: the one its key was made for, or whose subscriptions it pays (none kept)
	custGone, custKept := map[string]bool{}, map[string]bool{}
	for k, v := range s.keys {
		if t, _, ok := strings.Cut(v.fingerprint, "|"); ok && strings.HasPrefix(k, "customer|") {
			if id, err := uuid.Parse(t); err == nil && gone[id] {
				custGone[v.id] = true
			}
		}
	}
	subOrder := s.subOrder[:0:0]
	for _, id := range s.subOrder {
		r := s.subs[id]
		if !gone[r.tenant] {
			subOrder = append(subOrder, id)
			custKept[r.sub.CustomerID] = true
			continue
		}
		drop[id] = true
		custGone[r.sub.CustomerID] = true
		delete(s.subs, id)
	}
	s.subOrder = subOrder
	for id, si := range s.invoices {
		if gone[si.tenant] || drop[si.sub] {
			delete(s.invoices, id)
		}
	}
	custOrder := s.custOrder[:0:0]
	for _, id := range s.custOrder {
		if custGone[id] && !custKept[id] {
			drop[id] = true
			delete(s.customers, id)
			continue
		}
		custOrder = append(custOrder, id)
	}
	s.custOrder = custOrder
	acctOrder := s.acctOrder[:0:0]
	for _, id := range s.acctOrder {
		if gone[s.accounts[id].tenant] {
			drop[id] = true
			delete(s.accounts, id)
			continue
		}
		acctOrder = append(acctOrder, id)
	}
	s.acctOrder = acctOrder
	payouts := s.payouts[:0:0]
	for _, p := range s.payouts {
		if !gone[p.tenant] {
			payouts = append(payouts, p)
		}
	}
	s.payouts = payouts
	s.dropLocked(drop)
	return n
}

// ForgetSimulatorTenants drops the given workspaces from every payment simulator state file under dir
// (<dir>/payment/<name>.json, ForgetTenants), taking each file's lock like any other process (a running owletly-core
// reads the smaller file at its next section). It returns how many sessions it dropped. Nothing to do without dir. A
// file it cannot open or save is named in the error and left to the retention; the other files are still done.
func ForgetSimulatorTenants(dir string, tenants []uuid.UUID, log *slog.Logger) (int, error) {
	if dir == "" || len(tenants) == 0 {
		return 0, nil
	}
	files, err := filepath.Glob(filepath.Join(filepath.Clean(dir), "payment", "*.json"))
	if err != nil {
		return 0, err
	}
	n, errs := 0, []error(nil)
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".json")
		if !simSafeName.MatchString(name) {
			continue
		}
		s := NewSimulator(ikit.Config{Name: name, Log: log}, SimOptions{StateDir: dir})
		if s.StateFile() == "" {
			errs = append(errs, fmt.Errorf("payment simulator %s: state directory %s unusable", name, dir))
			continue
		}
		dropped := s.ForgetTenants(tenants...)
		if err := s.Close(); err != nil { // not saved: the file still holds them
			errs = append(errs, fmt.Errorf("payment simulator %s: %w", name, err))
			continue
		}
		n += dropped
	}
	return n, errors.Join(errs...)
}

// adoptable reports whether a TEST page token may still be adopted: not when its session expired longer ago than the
// shortest retention, since such a session is over and was dropped, or never existed here (BUG-0995).
func (s *Simulator) adoptable(c simClaims) bool {
	return !time.Unix(c.E, 0).Before(s.clk.Now().Add(-simEndedRetention))
}

// last4Digits is the last four digits of a phone number (fewer when it has fewer).
func last4Digits(phone string) string {
	digits := ""
	for _, r := range phone {
		if r >= '0' && r <= '9' {
			digits += string(r)
		}
	}
	if len(digits) > 4 {
		digits = digits[len(digits)-4:]
	}
	return digits
}
