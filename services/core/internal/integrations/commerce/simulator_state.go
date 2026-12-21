package commerce

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
)

// Simulator persistence (dev / test only, 2026-12-05; BUG-0705, BUG-0686). With SimOptions.StateDir set (config
// OWLETLY_SIM_STATE_DIR; dev default tmp/commerce-sim; never in live mode or prod) every simulated account is kept as
// one JSON file <dir>/<platform>/<account>.json — its listings with their prices, variants and stock, orders,
// payouts, fulfillments, sourcing orders, refresh-token chains and webhook registration — plus <dir>/epoch (order and
// payout cursors stay valid across restarts). A restarted owletly-core reads an account back the first time it is
// used, instead of re-seeding it, so ready-to-ship, refunds and status changes still find the orders imported before
// the restart and published variants keep their prices. The files hold simulated data only (no tokens: those are
// sealed in connect).
//
// Several processes share one state directory (2026-12-05 review: `owletly seed` in the CLI next to the running
// server; each kept its own copy and the last writer won, and nothing was written on exit):
//
//   - every critical section of the simulator (its mutex) that touches an account holds the directory's cross-process
//     lock (<dir>/.lock, flock) and, before using the account, reads it again when another process changed its file
//     since this process last read or wrote it (size + mtime + content hash);
//   - the accounts a critical section touched are written when it ends (write-through, atomic rename), still under
//     the lock, so the next process to take the lock sees them;
//   - Flush / Close (owletly-core and the CLI close the hub on exit) write whatever is left; the 2-second loop
//     (simPersistEvery) is a safety net only.

const simPersistEvery = 2 * time.Second

const simStateVersion = 1

var simSafeName = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,100}$`)

type simVariantState struct {
	Listing    string  `json:"listing"`
	V          Variant `json:"v"`
	Avail      int64   `json:"avail"`
	Held       bool    `json:"held,omitempty"`
	Rehydrated bool    `json:"rehydrated,omitempty"`
}

type simOrderState struct {
	O   ExternalOrder `json:"o"`
	Rev int64         `json:"rev"`
}

type simPayoutState struct {
	P   Payout `json:"p"`
	Rev int64  `json:"rev"`
}

// simAccountState is the persisted form of a simAccount.
type simAccountState struct {
	Version       int                        `json:"version"`
	Platform      string                     `json:"platform"`
	ID            string                     `json:"id"`
	Name          string                     `json:"name"`
	Shop          string                     `json:"shop"`
	Currency      string                     `json:"currency"`
	Country       string                     `json:"country"`
	Created       time.Time                  `json:"created"`
	Revoked       bool                       `json:"revoked,omitempty"`
	Listings      map[string]*Listing        `json:"listings"`
	ListingRef    map[string]string          `json:"listing_ref"`
	Variants      map[string]simVariantState `json:"variants"`
	Order         []string                   `json:"order"`
	Orders        map[string]simOrderState   `json:"orders"`
	Rev           int64                      `json:"rev"`
	Seq           int64                      `json:"seq"`
	Payouts       []simPayoutState           `json:"payouts"`
	PaidOut       map[string]bool            `json:"paid_out"`
	Fulfillments  map[string]Fulfillment     `json:"fulfillments"`
	Sourcing      map[string]*SourcingOrder  `json:"sourcing"`
	Held          map[string]bool            `json:"held"`
	WebhookTarget string                     `json:"webhook_target,omitempty"`
	WebhookCalls  int                        `json:"webhook_calls,omitempty"`
	AutoEvery     time.Duration              `json:"auto_every,omitempty"`
	LastArrival   time.Time                  `json:"last_arrival"`
	RTChains      map[string]int64           `json:"rt_chains,omitempty"`
}

func (a *simAccount) state() simAccountState {
	st := simAccountState{Version: simStateVersion, Platform: a.platform, ID: a.id, Name: a.name, Shop: a.shop, Currency: a.currency,
		Country: a.country, Created: a.created, Revoked: a.revoked, Listings: a.listings, ListingRef: a.listingRef,
		Variants: map[string]simVariantState{}, Order: a.order, Orders: map[string]simOrderState{}, Rev: a.rev, Seq: a.seq,
		PaidOut: a.paidOut, Fulfillments: a.fulfillments, Sourcing: a.sourcing, Held: a.held, WebhookTarget: a.webhookTarget,
		WebhookCalls: a.webhookCalls, AutoEvery: a.autoEvery, LastArrival: a.lastArrival, RTChains: a.rtChains}
	for k, v := range a.variants {
		st.Variants[k] = simVariantState{Listing: v.listing, V: v.v, Avail: v.avail, Held: v.held, Rehydrated: v.rehydrated}
	}
	for k, o := range a.orders {
		st.Orders[k] = simOrderState{O: o.o, Rev: o.rev}
	}
	for _, p := range a.payouts {
		st.Payouts = append(st.Payouts, simPayoutState{P: p.p, Rev: p.rev})
	}
	return st
}

func accountFromState(st simAccountState) *simAccount {
	a := &simAccount{platform: st.Platform, id: st.ID, name: st.Name, shop: st.Shop, currency: st.Currency, country: st.Country,
		created: st.Created, revoked: st.Revoked, listings: st.Listings, listingRef: st.ListingRef, variants: map[string]*simVariant{},
		order: st.Order, orders: map[string]*simOrder{}, rev: st.Rev, seq: st.Seq, paidOut: st.PaidOut, fulfillments: st.Fulfillments,
		sourcing: st.Sourcing, held: st.Held, webhookTarget: st.WebhookTarget, webhookCalls: st.WebhookCalls, autoEvery: st.AutoEvery,
		lastArrival: st.LastArrival, failNext: map[string]error{}, rtChains: st.RTChains}
	if a.listings == nil {
		a.listings = map[string]*Listing{}
	}
	if a.listingRef == nil {
		a.listingRef = map[string]string{}
	}
	if a.paidOut == nil {
		a.paidOut = map[string]bool{}
	}
	if a.fulfillments == nil {
		a.fulfillments = map[string]Fulfillment{}
	}
	if a.sourcing == nil {
		a.sourcing = map[string]*SourcingOrder{}
	}
	if a.held == nil {
		a.held = map[string]bool{}
	}
	for k, v := range st.Variants {
		// a price-0 variant on a stub listing ("-L-r…") is a rehydrated stub even without the flag: files written before
		// the flag existed hold such stubs, and RestoreListings left them alone as real variants (BUG-0802)
		stub := v.Rehydrated || (v.V.Price.Minor == 0 && a.stubListing(v.Listing))
		a.variants[k] = &simVariant{listing: v.Listing, v: v.V, avail: v.Avail, held: v.Held, rehydrated: stub}
	}
	for k, o := range st.Orders {
		a.orders[k] = &simOrder{o: o.O, rev: o.Rev}
	}
	for _, p := range st.Payouts {
		a.payouts = append(a.payouts, simPayout{p: p.P, rev: p.Rev})
	}
	return a
}

// statePath is an account's file ("" when its names are not safe file names: that account stays in memory only).
func (s *Simulator) statePath(platform, id string) string {
	if s.stateDir == "" || !simSafeName.MatchString(platform) || !simSafeName.MatchString(id) {
		return ""
	}
	return filepath.Join(s.stateDir, platform, id+".json")
}

// loadAccount reads a persisted account (caller holds s.mu).
func (s *Simulator) loadAccount(platform, id string) (*simAccount, bool) {
	p := s.statePath(platform, id)
	if p == "" {
		return nil, false
	}
	b, err := os.ReadFile(p)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.log().Warn("commerce simulator: cannot read a saved account; it is seeded again", "platform", platform, "err", err)
		}
		return nil, false
	}
	var st simAccountState
	if err := json.Unmarshal(b, &st); err != nil || st.Version != simStateVersion || st.Platform != platform || st.ID != id {
		s.log().Warn("commerce simulator: ignoring an unreadable saved account", "platform", platform)
		return nil, false
	}
	sum := sha256.Sum256(b)
	s.saved[key(platform, id)] = hex.EncodeToString(sum[:])
	s.stamps[key(platform, id)] = stampOf(p)
	return accountFromState(st), true
}

// fileStamp identifies a version of an account file (another process wrote it when it changes).
type fileStamp struct {
	Size  int64
	MTime time.Time
}

func stampOf(path string) fileStamp {
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{Size: fi.Size(), MTime: fi.ModTime()}
}

// simMutex is the simulator's lock. Unlock first writes the accounts the critical section touched and releases the
// state directory's cross-process lock (simulator_state.go).
type simMutex struct {
	mu sync.Mutex
	s  *Simulator
}

func (m *simMutex) Lock() { m.mu.Lock() }

func (m *simMutex) Unlock() {
	if m.s != nil {
		if err := m.s.commitLocked(); err != nil {
			m.s.log().Warn("commerce simulator: state not saved", "err", err)
		}
	}
	m.mu.Unlock()
}

// touch records that the current critical section uses an account (it is written when the section ends).
func (s *Simulator) touch(k string) {
	if s.stateDir != "" {
		s.touched[k] = true
	}
}

// acquire takes the state directory's cross-process lock for the current critical section (once).
func (s *Simulator) acquire() {
	if s.stateDir == "" || s.lockFile == nil || s.locked {
		return
	}
	if err := lockStateFile(s.lockFile); err != nil {
		s.log().Warn("commerce simulator: state directory lock unavailable", "err", err)
		return
	}
	s.locked = true
}

func (s *Simulator) release() {
	if !s.locked {
		return
	}
	s.locked = false
	if err := unlockStateFile(s.lockFile); err != nil {
		s.log().Warn("commerce simulator: state directory unlock failed", "err", err)
	}
}

// syncAccount reads an account again when another process changed its file since this one last read or wrote it
// (caller holds s.mu). In-memory-only test controls (throttling, injected failures, call counts) are kept.
func (s *Simulator) syncAccount(k, platform, id string) {
	if s.stateDir == "" {
		return
	}
	s.acquire()
	cur, ok := s.accounts[k]
	if !ok {
		return // loaded (or seeded) by account()
	}
	p := s.statePath(platform, id)
	if p == "" {
		return
	}
	st := stampOf(p)
	if st == (fileStamp{}) { // the file is gone (state directory wiped): this copy is written again
		delete(s.saved, k)
		return
	}
	if st == s.stamps[k] && time.Since(st.MTime) > 2*time.Second { // a recent mtime may be too coarse to tell writes apart
		return
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) == s.saved[k] {
		s.stamps[k] = st // touched, not changed
		return
	}
	a, ok := s.loadAccount(platform, id)
	if !ok {
		return
	}
	a.throttle, a.throttleFor, a.failNext, a.inventoryCalls = cur.throttle, cur.throttleFor, cur.failNext, cur.inventoryCalls
	s.accounts[k] = a
}

// commitLocked writes the accounts the current critical section touched and releases the cross-process lock
// (caller holds s.mu).
func (s *Simulator) commitLocked() error {
	if s.stateDir == "" {
		return nil
	}
	defer s.release()
	if len(s.touched) == 0 {
		return nil
	}
	keys := make([]string, 0, len(s.touched))
	for k := range s.touched {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	clear(s.touched)
	var firstErr error
	for _, k := range keys {
		a, ok := s.accounts[k]
		if !ok {
			continue
		}
		p := s.statePath(a.platform, a.id)
		if p == "" {
			continue
		}
		b, err := json.Marshal(a.state())
		if err != nil {
			firstErr = errors.Join(firstErr, fmt.Errorf("commerce simulator: encode %s: %w", k, err))
			continue
		}
		sum := sha256.Sum256(b)
		h := hex.EncodeToString(sum[:])
		if s.saved[k] == h {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			firstErr = errors.Join(firstErr, err)
			continue
		}
		if err := writeAtomic(p, b); err != nil {
			firstErr = errors.Join(firstErr, err)
			continue
		}
		s.saved[k], s.stamps[k] = h, stampOf(p)
	}
	return firstErr
}

// initState prepares the state directory and the epoch (NewSimulator).
func (s *Simulator) initState() error {
	if err := os.MkdirAll(s.stateDir, 0o700); err != nil {
		return err
	}
	lf, err := os.OpenFile(filepath.Join(s.stateDir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	s.lockFile = lf
	p := filepath.Join(s.stateDir, "epoch")
	if b, err := os.ReadFile(p); err == nil && len(b) >= 8 && len(b) <= 32 && simSafeName.MatchString(string(b)) {
		s.epoch = string(b)
		return nil
	}
	return writeAtomic(p, []byte(s.epoch))
}

// Flush writes every account whose state changed since it was last written (no-op without a state directory).
func (s *Simulator) Flush() error {
	if s.stateDir == "" {
		return nil
	}
	s.mu.mu.Lock()
	defer s.mu.mu.Unlock()
	if len(s.accounts) > 0 {
		s.acquire()
	}
	for k := range s.accounts {
		s.touched[k] = true
	}
	return s.commitLocked()
}

// persistLoop flushes changed accounts until Close.
func (s *Simulator) persistLoop() {
	t := time.NewTicker(simPersistEvery)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			if err := s.Flush(); err != nil {
				s.log().Warn("commerce simulator: state not saved", "err", err)
			}
		}
	}
}

// Close stops the persistence loop and writes the last changes (owletly-core and the CLI call it on exit through
// integrations.Hub.Close).
func (s *Simulator) Close() error {
	first := false
	s.closeOnce.Do(func() {
		first = true
		if s.stop != nil {
			close(s.stop)
		}
	})
	err := s.Flush()
	if first && s.lockFile != nil {
		s.mu.mu.Lock()
		_ = s.lockFile.Close()
		s.lockFile = nil
		s.mu.mu.Unlock()
	}
	return err
}

// StateDir is where the simulator keeps its accounts ("" = memory only).
func (s *Simulator) StateDir() string { return s.stateDir }

func writeAtomic(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".sim-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, path)
}
