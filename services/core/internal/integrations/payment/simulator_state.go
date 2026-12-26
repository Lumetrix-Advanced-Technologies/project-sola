package payment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Simulator persistence (simulator mode only; BUG-0861, 2026-12-12). With SimOptions.StateDir set (config
// OWLETLY_SIM_STATE_DIR: the dev default tmp/commerce-sim, the alpha's sim_state volume; never in live mode) each
// payment simulator keeps its state in one JSON file <dir>/payment/<name>.json: hosted sessions with their attempts
// (captures, refunded and disputed amounts, what was already paid out), idempotency keys, refunds, customers,
// subscriptions and their renewal invoices, connected accounts and Connect OAuth codes, payouts and tax rates. A
// restarted owletly-core (every deploy) therefore still retrieves, captures, refunds and expires what it started before
// the restart: before, the simulator answered not_found and payments marked the refund failed ("refund it by hand").
//
// Not kept: webhook deliveries (Deliveries, Redeliver), the deliverer and injected failures (FailWith) — test controls
// of one process — and refusals stored under an idempotency key (they come from FailWith). The payer's name, e-mail and
// phone number are not kept either: only the last four digits the TEST payment method shows.
//
// Several processes may share the directory (the CLI next to the server, like the commerce simulator's files,
// commerce/simulator_state.go): every critical section that touches the state (Simulator.mu) holds the file's
// cross-process lock (<dir>/payment/<name>.lock, flock), reads the file again first when another process changed it,
// and writes it when it ends if the state changed (write-through, atomic rename; sections that only read, rLock,
// write only what they report with changed). Close (Hub.Close on exit) writes what a failed write left.
//
// Emptying the directory under a running process (alpha graduation, platform/alpha clearDir; a dev reset) is a purge
// (BUG-0997, 2026-12-18): the lock file goes with it, so every section first checks that its lock is still the file at
// <name>.lock and locks that file instead when it is not (processes on either side of the purge exclude each other
// again), and a state file that is gone after this process read or wrote it drops the persisted state from memory
// instead of writing it back; the next change writes only what is new. Before, the running process kept locking the
// deleted lock file and rewrote its whole copy on its next section, even one that changed nothing.
//
// Retention (BUG-0995, 2026-12-18): every change still rewrites the whole file, so it must not keep every TEST payment
// ever made. A session is dropped, with its token, idempotency keys and refunds, once nothing has happened to it for its
// retention (pruneLocked: when the state is opened and at most hourly after that): simEndedRetention once it is over
// (failed, expired or open past its expiry, voided, refunded in full and paid out; an authorisation not captured within
// simAuthLapse is voided, like a live one), simHeldRetention while it still holds money (captured, partially refunded,
// disputed, a refund pending or not yet paid out), past the providers' refund and chargeback windows.
// Customers, subscriptions with their invoices, connected accounts and payouts are one per workspace (or per test
// payout) and stay; `owletly dev prune-e2e` drops them, with the sessions, for the E2E workspaces it deletes
// (ForgetSimulatorTenants).

const simStateVersion = 1

var simSafeName = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,100}$`)

// simState is the persisted form of a simulator (maps marshal with sorted keys: the same state is the same bytes).
type simState struct {
	Version   int                       `json:"version"`
	Provider  string                    `json:"provider"`
	Seq       int                       `json:"seq"`
	Sessions  []simSessionState         `json:"sessions"` // oldest first
	Keys      map[string]simKeyedState  `json:"keys"`     // "<op>|<idempotency key>"
	Refunds   []Refund                  `json:"refunds"`
	Customers []Customer                `json:"customers"`
	Subs      []simSubState             `json:"subscriptions"`
	Invoices  map[string]simInvoiceSt   `json:"invoices,omitempty"`
	Accounts  []simAccountState         `json:"accounts"`
	OAuth     map[string]simOAuthCodeSt `json:"oauth_codes,omitempty"`
	Payouts   []simPayoutState          `json:"payouts"`
	TaxRates  map[string]TaxRate        `json:"tax_rates,omitempty"`
}

type simSessionState struct {
	At          Attempt    `json:"attempt"`
	Kind        string     `json:"kind"`
	Token       string     `json:"token"`
	Owner       string     `json:"owner"`
	Tenant      uuid.UUID  `json:"tenant"`
	Description string     `json:"description,omitempty"`
	PayerLast4  string     `json:"payer_last4,omitempty"` // all the TEST payment method needs (simSession.payer)
	ReturnURL   string     `json:"return_url,omitempty"`
	CancelURL   string     `json:"cancel_url,omitempty"`
	Capture     string     `json:"capture"`
	Price       *Price     `json:"price,omitempty"`
	TaxRates    []TaxRate  `json:"tax_rates,omitempty"`
	TrialDays   int        `json:"trial_days,omitempty"`
	Outcome     string     `json:"outcome,omitempty"`
	DisputeLost int64      `json:"dispute_lost,omitempty"`
	SettledCap  int64      `json:"settled_cap,omitempty"`
	SettledRef  int64      `json:"settled_ref,omitempty"`
	SettledDisp int64      `json:"settled_disp,omitempty"`
	Touched     *time.Time `json:"touched_at,omitempty"`  // its last change (retention and the lapse, BUG-0995)
	API         string     `json:"api_version,omitempty"` // bKash API of the payment (BkashAPIV2; BUG-0501)
	Executed    bool       `json:"executed,omitempty"`    // bKash v2: executed (an authorisation is a hold)
}

type simKeyedState struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
}

type simSubState struct {
	Sub      Subscription `json:"subscription"`
	Owner    string       `json:"owner"`
	Tenant   uuid.UUID    `json:"tenant"`
	TaxRates []TaxRate    `json:"tax_rates,omitempty"`
}

type simInvoiceSt struct {
	Inv    ProviderInvoice `json:"invoice"`
	Sub    string          `json:"subscription"`
	Tenant uuid.UUID       `json:"tenant"`
	Owner  string          `json:"owner"`
}

type simAccountState struct {
	Acct   Account   `json:"account"`
	Tenant uuid.UUID `json:"tenant"`
	Ref    string    `json:"ref,omitempty"`
}

type simOAuthCodeSt struct {
	Email   string `json:"email,omitempty"`
	Country string `json:"country,omitempty"`
	Used    bool   `json:"used,omitempty"`
}

type simPayoutState struct {
	S      Settlement `json:"settlement"`
	Tenant uuid.UUID  `json:"tenant"`
}

// snapshot is the persisted form of the state (caller holds s.mu).
func (s *Simulator) snapshot() simState {
	st := simState{Version: simStateVersion, Provider: s.name, Seq: s.seq, Keys: map[string]simKeyedState{},
		Refunds: append([]Refund(nil), s.refunds...)}
	for _, id := range s.order {
		ss := s.sessions[id]
		v := simSessionState{At: cloneAttempt(ss.at), Kind: ss.kind, Token: ss.token, Owner: ss.owner,
			Tenant: ss.tenant, Description: ss.description, PayerLast4: last4Digits(ss.payer.Phone), ReturnURL: ss.returnURL,
			CancelURL: ss.cancelURL, Capture: ss.capture, Price: ss.price, TaxRates: ss.taxRates, TrialDays: ss.trialDays,
			Outcome: ss.outcome, DisputeLost: ss.disputeLost, SettledCap: ss.settledCap, SettledRef: ss.settledRef, SettledDisp: ss.settledDisp,
			API: ss.api, Executed: ss.executed}
		if !ss.touched.IsZero() {
			touched := ss.touched
			v.Touched = &touched
		}
		st.Sessions = append(st.Sessions, v)
	}
	for k, v := range s.keys {
		if v.err == nil { // a stored refusal comes from FailWith: a test control of this process
			st.Keys[k] = simKeyedState{ID: v.id, Fingerprint: v.fingerprint}
		}
	}
	for _, id := range s.custOrder {
		st.Customers = append(st.Customers, *s.customers[id])
	}
	for _, id := range s.subOrder {
		r := s.subs[id]
		st.Subs = append(st.Subs, simSubState{Sub: cloneSub(r.sub), Owner: r.owner, Tenant: r.tenant, TaxRates: r.taxRates})
	}
	if len(s.invoices) > 0 {
		st.Invoices = make(map[string]simInvoiceSt, len(s.invoices))
		for id, si := range s.invoices {
			st.Invoices[id] = simInvoiceSt{Inv: cloneProviderInvoice(si.inv), Sub: si.sub, Tenant: si.tenant, Owner: si.owner}
		}
	}
	for _, id := range s.acctOrder {
		a := s.accounts[id]
		st.Accounts = append(st.Accounts, simAccountState{Acct: cloneAccount(a.acct), Tenant: a.tenant, Ref: a.ref})
	}
	if len(s.oauth) > 0 {
		st.OAuth = make(map[string]simOAuthCodeSt, len(s.oauth))
		for code, c := range s.oauth {
			st.OAuth[code] = simOAuthCodeSt{Email: c.email, Country: c.country, Used: c.used}
		}
	}
	for _, p := range s.payouts {
		st.Payouts = append(st.Payouts, simPayoutState{S: cloneSettlement(p.s), Tenant: p.tenant})
	}
	if len(s.taxRates) > 0 {
		st.TaxRates = make(map[string]TaxRate, len(s.taxRates))
		for id, tr := range s.taxRates {
			st.TaxRates[id] = tr.rate
		}
	}
	return st
}

// restore replaces the persisted part of the state with st; deliveries, the deliverer, injected failures and stored
// refusals stay (caller holds s.mu).
func (s *Simulator) restore(st simState) {
	s.seq = max(s.seq, st.Seq)
	s.sessions, s.order, s.tokens = map[string]*simSession{}, nil, map[string]string{}
	for _, v := range st.Sessions {
		if v.At.ID == "" || s.sessions[v.At.ID] != nil {
			continue
		}
		s.sessions[v.At.ID] = &simSession{at: v.At, kind: v.Kind, token: v.Token, owner: v.Owner, tenant: v.Tenant,
			description: v.Description, payer: Payer{Phone: v.PayerLast4}, returnURL: v.ReturnURL, cancelURL: v.CancelURL,
			capture: v.Capture, price: v.Price, taxRates: v.TaxRates, trialDays: v.TrialDays, outcome: v.Outcome,
			disputeLost: v.DisputeLost, settledCap: v.SettledCap, settledRef: v.SettledRef, settledDisp: v.SettledDisp,
			api: v.API, executed: v.Executed}
		if v.Touched != nil {
			s.sessions[v.At.ID].touched = *v.Touched
		}
		s.order = append(s.order, v.At.ID)
		if v.Token != "" {
			s.tokens[v.Token] = v.At.ID
		}
	}
	keys := map[string]simKeyed{}
	for k, v := range s.keys {
		if v.err != nil {
			keys[k] = v
		}
	}
	for k, v := range st.Keys {
		if _, refused := keys[k]; !refused {
			keys[k] = simKeyed{id: v.ID, fingerprint: v.Fingerprint}
		}
	}
	s.keys = keys
	s.refunds = append([]Refund(nil), st.Refunds...)
	s.customers, s.custOrder = map[string]*Customer{}, nil
	for _, c := range st.Customers {
		if s.customers[c.ID] == nil {
			s.customers[c.ID] = &c
			s.custOrder = append(s.custOrder, c.ID)
		}
	}
	s.subs, s.subOrder = map[string]*simSub{}, nil
	for _, v := range st.Subs {
		if s.subs[v.Sub.ID] == nil {
			s.subs[v.Sub.ID] = &simSub{sub: v.Sub, owner: v.Owner, tenant: v.Tenant, taxRates: v.TaxRates}
			s.subOrder = append(s.subOrder, v.Sub.ID)
		}
	}
	s.invoices = map[string]*simInvoice{}
	for id, v := range st.Invoices {
		s.invoices[id] = &simInvoice{inv: v.Inv, sub: v.Sub, tenant: v.Tenant, owner: v.Owner}
	}
	s.accounts, s.acctOrder = map[string]*simAccount{}, nil
	for _, v := range st.Accounts {
		if s.accounts[v.Acct.ID] == nil {
			s.accounts[v.Acct.ID] = &simAccount{acct: v.Acct, tenant: v.Tenant, ref: v.Ref}
			s.acctOrder = append(s.acctOrder, v.Acct.ID)
		}
	}
	s.oauth = nil
	for code, c := range st.OAuth {
		s.oauthCodes()[code] = simOAuthCode{email: c.Email, country: c.Country, used: c.Used}
	}
	s.payouts = nil
	for _, p := range st.Payouts {
		s.payouts = append(s.payouts, simPayout{s: p.S, tenant: p.Tenant})
	}
	s.taxRates = nil
	if len(st.TaxRates) > 0 {
		s.taxRates = make(map[string]*simTaxRate, len(st.TaxRates))
		for id, r := range st.TaxRates {
			s.taxRates[id] = &simTaxRate{rate: r}
		}
	}
}

// --- the state file --------------------------------------------------------------------------------------------

// simStore is where a simulator keeps its state (zero: memory only).
type simStore struct {
	path     string   // <dir>/payment/<name>.json
	lockPath string   // <dir>/payment/<name>.lock
	lock     *os.File // the cross-process lock (the file at lockPath when it was last locked)
	locked   bool
	pruned   time.Time // when the last retention pass ran (pruneLocked; this process's clock)
	saved    string    // content hash of the file as this process last read or wrote it
	stamp    fileStamp // the file's version then
	pin      *os.File  // that version's file, held open on Unix so no other file gets its inode number (BUG-0998)
	bad      string    // content hash of a file found unusable (warned once; replaced by the next change)
	dirty    bool      // to write even from a read-only section: changed (an expiry, an adopted token) or a failed write
	before   string    // simVerifyReads: the state's hash when the read-only section started
	log      *slog.Logger
}

// simVerifyReads makes every read-only section (rLock) check that it changed nothing it did not report (tests).
var simVerifyReads = false

// fileStamp identifies a version of the state file (another process wrote it when it changes): its size and mtime,
// and on Unix its device and inode number. Every write renames a new file into place (writeAtomic), so a new version
// is a new inode; with the version this process last read or wrote held open (simStore.pin), no later file can be
// given its inode number, so a matching stamp is that very file however recent its mtime. Size and mtime alone cannot
// tell this process's own fresh write from another's of the same size in the same mtime tick, which made every
// section re-read and hash the whole file for 2 seconds after each write (BUG-0998).
type fileStamp struct {
	Size     int64
	MTime    time.Time
	Dev, Ino uint64
	ID       bool // Dev and Ino are known (Unix)
}

func stampOf(path string) fileStamp {
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return stampOfInfo(fi)
}

func stampOfInfo(fi os.FileInfo) fileStamp {
	st := fileStamp{Size: fi.Size(), MTime: fi.ModTime()}
	st.Dev, st.Ino, st.ID = fileID(fi)
	return st
}

// readStateFile reads the state file at path with its version, both from the same open file, and returns that file
// still open for the caller to pin (pinLocked). A variable so tests count the reads.
var readStateFile = func(path string) ([]byte, fileStamp, *os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fileStamp{}, nil, err
	}
	fi, err := f.Stat()
	var b []byte
	if err == nil {
		b, err = io.ReadAll(f)
	}
	if err != nil {
		_ = f.Close()
		return nil, fileStamp{}, nil, err
	}
	return b, stampOfInfo(fi), f, nil
}

// pinLocked records st as the version of the state file this process last read or wrote; f is that file (open, or
// nil), kept open while st has an inode number and closed otherwise (caller holds s.mu).
func (s *Simulator) pinLocked(f *os.File, st fileStamp) {
	if s.store.pin != nil && s.store.pin != f {
		_ = s.store.pin.Close()
	}
	s.store.stamp, s.store.pin = st, nil
	if f != nil && st.ID {
		s.store.pin = f
	} else if f != nil {
		_ = f.Close()
	}
}

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// simMutex is the simulator's lock. With a state file, Lock also takes the file's cross-process lock and reads the
// file again when another process changed it; Unlock writes the state when it changed (it encodes the whole state
// to compare), then releases both. rLock / rUnlock are for sections that only read: the same Lock, but rUnlock writes
// only what a shared helper reported (changed), so a Retrieve or a TEST page view does not encode every session
// (about 10 ms at 1,000 sessions). memLock / memUnlock guard only what is never persisted (deliveries, the deliverer,
// injected failures) and skip the file.
type simMutex struct {
	mu sync.Mutex
	s  *Simulator // nil: memory only
}

func (m *simMutex) Lock() {
	m.mu.Lock()
	if m.s != nil {
		m.s.syncLocked()
	}
}

func (m *simMutex) Unlock() {
	if m.s != nil {
		if err := m.s.commitLocked(); err != nil {
			m.s.store.log.Warn("payment simulator: state not saved", "provider", m.s.name, "err", err)
		}
	}
	m.mu.Unlock()
}

func (m *simMutex) rLock() {
	m.Lock()
	if m.s != nil && simVerifyReads {
		m.s.store.before = m.s.stateHash()
	}
}

func (m *simMutex) rUnlock() {
	if s := m.s; s != nil {
		if simVerifyReads && !s.store.dirty && s.stateHash() != s.store.before {
			s.release()
			m.mu.Unlock()
			panic("payment simulator: a read-only section (rLock) changed the state without calling changed()")
		}
		if s.store.dirty {
			m.Unlock()
			return
		}
		s.release()
	}
	m.mu.Unlock()
}

func (m *simMutex) memLock()   { m.mu.Lock() }
func (m *simMutex) memUnlock() { m.mu.Unlock() }

// changed reports that a helper changed the state (caller holds s.mu): a read-only section (rLock) writes it then.
func (s *Simulator) changed() {
	if s.store.path != "" {
		s.store.dirty = true
	}
}

// stateHash is the content hash of the state as it would be written (caller holds s.mu).
func (s *Simulator) stateHash() string {
	b, _ := json.Marshal(s.snapshot())
	return hashOf(b)
}

// openState loads the simulator's state file under dir and turns on write-through (NewSimulator). A directory that
// cannot be used leaves the simulator in memory, with a warning.
func (s *Simulator) openState(dir string, log *slog.Logger) {
	if log == nil {
		log = slog.Default()
	}
	if !simSafeName.MatchString(s.name) {
		log.Warn("payment simulator: provider name is not a safe file name; keeping its state in memory only", "provider", s.name)
		return
	}
	d := filepath.Join(filepath.Clean(dir), "payment")
	if err := os.MkdirAll(d, 0o700); err != nil {
		log.Warn("payment simulator: state directory unusable; keeping its state in memory only", "provider", s.name, "err", err)
		return
	}
	lockPath := filepath.Join(d, s.name+".lock")
	lf, err := openLockFile(lockPath)
	if err != nil {
		log.Warn("payment simulator: state directory unusable; keeping its state in memory only", "provider", s.name, "err", err)
		return
	}
	s.store = simStore{path: filepath.Join(d, s.name+".json"), lockPath: lockPath, lock: lf, log: log}
	s.mu.memLock()
	defer s.mu.memUnlock()
	s.acquire()
	defer s.release()
	if !s.load() { // no (usable) file yet: nothing to write until the state changes
		if b, err := json.Marshal(s.snapshot()); err == nil {
			s.store.saved = hashOf(b)
		}
	}
	if s.prune(true) { // a smaller file at once (commitLocked also releases the lock)
		if err := s.commitLocked(); err != nil {
			log.Warn("payment simulator: state not saved", "provider", s.name, "err", err)
		}
	}
	s.mu.s = s
}

func openLockFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
}

// load reads the state file into the simulator; false when there is none or it cannot be used (caller holds s.mu).
func (s *Simulator) load() bool {
	b, st, f, err := readStateFile(s.store.path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.store.log.Warn("payment simulator: cannot read the saved state", "provider", s.name, "err", err)
		}
		return false
	}
	return s.loadBytes(b, st, f)
}

// loadBytes takes the state file's content b (version st, read from the open file f) as the simulator's state; an
// unusable file is ignored with one warning and replaced by the next change (caller holds s.mu).
func (s *Simulator) loadBytes(b []byte, st fileStamp, f *os.File) bool {
	s.pinLocked(f, st)
	var v simState
	if err := json.Unmarshal(b, &v); err != nil || v.Version != simStateVersion || v.Provider != s.name {
		s.store.log.Warn("payment simulator: ignoring an unusable saved state", "provider", s.name, "file_provider", v.Provider,
			"version", v.Version, "err", err)
		s.store.bad = hashOf(b)
		return false
	}
	s.restore(v)
	s.store.saved = hashOf(b)
	return true
}

// acquire takes the state file's cross-process lock for the current critical section (once). The lock must be the
// file now at lockPath: when the state directory was emptied or the lock file replaced (another process made a new one
// after a purge), the old one excludes nobody, so the file at the path is opened and locked instead (BUG-0997).
func (s *Simulator) acquire() {
	if s.store.lock == nil || s.store.locked {
		return
	}
	for try := 0; ; try++ {
		if err := lockStateFile(s.store.lock); err != nil {
			s.store.log.Warn("payment simulator: state file lock unavailable", "provider", s.name, "err", err)
			return
		}
		if try == 3 || sameFile(s.store.lock, s.store.lockPath) {
			break // (three replacements in a row: a directory being emptied again and again; go on with this one)
		}
		lf, err := reopenLockFile(s.store.lockPath)
		if err != nil {
			s.store.log.Warn("payment simulator: state file lock path unusable; keeping the old lock", "provider", s.name, "err", err)
			break
		}
		_ = unlockStateFile(s.store.lock)
		_ = s.store.lock.Close()
		s.store.lock = lf
	}
	s.store.locked = true
}

// sameFile reports whether f is still the file at path (false when the path is gone or names another file).
func sameFile(f *os.File, path string) bool {
	a, err := f.Stat()
	if err != nil {
		return false
	}
	b, err := os.Stat(path)
	return err == nil && os.SameFile(a, b)
}

// reopenLockFile opens (creating it and its directory again after a purge) the lock file at path.
func reopenLockFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return openLockFile(path)
}

func (s *Simulator) release() {
	if !s.store.locked {
		return
	}
	s.store.locked = false
	if err := unlockStateFile(s.store.lock); err != nil {
		s.store.log.Warn("payment simulator: state file unlock failed", "provider", s.name, "err", err)
	}
}

// syncLocked starts a critical section on the state file: takes the cross-process lock, reads the file again when
// another process changed it since this one last read or wrote it, and runs the hourly retention pass (caller holds
// s.mu).
func (s *Simulator) syncLocked() {
	if s.store.path == "" {
		return
	}
	s.acquire()
	defer s.prune(false)
	p := s.store.path
	st := stampOf(p)
	if st == (fileStamp{}) {
		if s.store.stamp != (fileStamp{}) { // the file is gone (state directory emptied): a purge
			s.purgedLocked()
		}
		return
	}
	// the version this process last read or wrote: exact while its file is pinned (Unix); otherwise a recent mtime may
	// be too coarse to tell writes apart
	if st == s.store.stamp && (s.store.pin != nil || time.Since(st.MTime) > 2*time.Second) {
		return
	}
	b, st, f, err := readStateFile(p)
	if err != nil {
		return
	}
	if h := hashOf(b); h == s.store.saved || h == s.store.bad {
		s.pinLocked(f, st) // touched, not changed
		return
	}
	s.loadBytes(b, st, f)
}

// purgedLocked takes a state file that disappeared after this process read or wrote it as a purge (alpha graduation
// empties the directory, a developer deletes it to start afresh): the persisted state is dropped from memory, not
// written back, and the next change writes only what is new (BUG-0997). Deliveries, injected failures and stored
// refusals are test controls of this process and stay (caller holds s.mu).
func (s *Simulator) purgedLocked() {
	s.store.log.Info("payment simulator: the state file was removed; starting afresh", "provider", s.name, "file", s.store.path)
	s.restore(simState{Version: simStateVersion, Provider: s.name})
	s.pinLocked(nil, fileStamp{})
	s.store.bad, s.store.dirty = "", false
	s.store.saved = ""
	if b, err := json.Marshal(s.snapshot()); err == nil {
		s.store.saved = hashOf(b) // the empty state is "on disk": a section that changes nothing writes nothing
	}
}

// commitLocked ends a critical section on the state file: writes the state when it differs from the file and
// releases the cross-process lock (caller holds s.mu).
func (s *Simulator) commitLocked() error {
	if s.store.path == "" {
		return nil
	}
	defer s.release()
	b, err := json.Marshal(s.snapshot())
	if err != nil {
		return fmt.Errorf("payment simulator: encode state: %w", err)
	}
	h := hashOf(b)
	if h == s.store.saved {
		s.store.dirty = false
		return nil
	}
	err = os.MkdirAll(filepath.Dir(s.store.path), 0o700)
	if err == nil {
		err = writeAtomic(s.store.path, b)
	}
	if err != nil {
		s.store.dirty = true // the next section (read-only ones too), Flush or Close tries again
		return err
	}
	s.store.saved, s.store.dirty = h, false
	// the file just renamed into place, opened under the cross-process lock (no other process writes before it is
	// released), is this write's version: pinned, later sections know it without reading it again (BUG-0998)
	if f, err := os.Open(s.store.path); err == nil {
		if fi, err := f.Stat(); err == nil {
			s.pinLocked(f, stampOfInfo(fi))
			return nil
		}
		_ = f.Close()
	}
	s.pinLocked(nil, stampOf(s.store.path))
	return nil
}

// Flush writes the state when it differs from the file (every critical section already writes through: this retries
// a write that failed). No-op without a state directory.
func (s *Simulator) Flush() error {
	s.mu.memLock()
	defer s.mu.memUnlock()
	if s.store.path == "" {
		return nil
	}
	s.syncLocked()
	return s.commitLocked()
}

// Close writes the last changes and closes the state file; the simulator keeps working in memory afterwards
// (owletly-core and the CLI call it on exit through integrations.Hub.Close).
func (s *Simulator) Close() error {
	err := s.Flush()
	s.mu.memLock()
	defer s.mu.memUnlock()
	if s.store.lock != nil {
		_ = s.store.lock.Close()
	}
	if s.store.pin != nil {
		_ = s.store.pin.Close()
	}
	s.store, s.mu.s = simStore{}, nil
	return err
}

// StateFile is the file the simulator keeps its state in ("" = memory only).
func (s *Simulator) StateFile() string {
	s.mu.memLock()
	defer s.mu.memUnlock()
	return s.store.path
}

// writeAtomic writes path through a temporary file and a rename (readers never see half a file).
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
