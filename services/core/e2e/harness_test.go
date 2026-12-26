package e2e

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------------------------------------
// Configuration
// ---------------------------------------------------------------------------------------------------------

// Config is read from the environment (kb/runbooks/e2e.md).
type Config struct {
	BaseURL         string // OWLETLY_E2E_BASE_URL (required; the suite is skipped when unset)
	Password        string // OWLETLY_E2E_PASSWORD | OWLETLY_SEED_PASSWORD | owletly-dev-password
	OwnerEmail      string // OWLETLY_E2E_OWNER_EMAIL (default owner@dhakathreads.test)
	AccountantEmail string // OWLETLY_E2E_ACCOUNTANT_EMAIL (default accounts@dhakathreads.test)
	OpsEmail        string // OWLETLY_E2E_OPS_EMAIL (default ops@owletly.local)
	HookSecret      string // OWLETLY_E2E_WEBHOOK_SECRET | OWLETLY_LINK_SECRET | the .env.example dev value
	Timeout         time.Duration
	Settle          time.Duration // OWLETLY_E2E_SETTLE_SECONDS: how long the start waits for the job backlog (settleJobs)
	// A copy of the production stack (kb/runbooks/e2e.md §1.1) has no dev seed: its people have their own passwords
	// and the operator signs in with two-step login.
	OwnerPassword      string // OWLETLY_E2E_OWNER_PASSWORD (default Password)
	AccountantPassword string // OWLETLY_E2E_ACCOUNTANT_PASSWORD (default Password)
	OpsPassword        string // OWLETLY_E2E_OPS_PASSWORD (default Password)
	OpsTOTPSecret      string // OWLETLY_E2E_OPS_TOTP_SECRET: the operator's two-step secret (base32), when the stack asks for it
	// Notes receives the harness's own "e2e: …" lines (settleJobs); nil is os.Stderr. Not from the environment: the
	// harness's unit tests capture them, so a stub's wait never shows up in a live run's output (BUG-1042).
	Notes io.Writer
}

// notes is where the harness writes its "e2e: …" lines.
func (c Config) notes() io.Writer {
	if c.Notes == nil {
		return os.Stderr
	}
	return c.Notes
}

func getenv(def string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return def
}

func loadConfig() (Config, string) {
	c := Config{
		BaseURL:         strings.TrimRight(getenv("", "OWLETLY_E2E_BASE_URL"), "/"),
		Password:        getenv("owletly-dev-password", "OWLETLY_E2E_PASSWORD", "OWLETLY_SEED_PASSWORD"),
		OwnerEmail:      getenv("owner@dhakathreads.test", "OWLETLY_E2E_OWNER_EMAIL"),
		AccountantEmail: getenv("accounts@dhakathreads.test", "OWLETLY_E2E_ACCOUNTANT_EMAIL"),
		OpsEmail:        getenv("ops@owletly.local", "OWLETLY_E2E_OPS_EMAIL"),
		HookSecret:      getenv("dev-only-insecure-link-secret-change-me-000", "OWLETLY_E2E_WEBHOOK_SECRET", "OWLETLY_LINK_SECRET"),
		Timeout:         20 * time.Second,
		Settle:          120 * time.Second,
		OpsTOTPSecret:   getenv("", "OWLETLY_E2E_OPS_TOTP_SECRET"),
	}
	c.OwnerPassword = getenv(c.Password, "OWLETLY_E2E_OWNER_PASSWORD")
	c.AccountantPassword = getenv(c.Password, "OWLETLY_E2E_ACCOUNTANT_PASSWORD")
	c.OpsPassword = getenv(c.Password, "OWLETLY_E2E_OPS_PASSWORD")
	if v := getenv("", "OWLETLY_E2E_WAIT_SECONDS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.Timeout = time.Duration(n) * time.Second
		}
	}
	if v := getenv("", "OWLETLY_E2E_SETTLE_SECONDS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 { // 0: look once, never wait
			c.Settle = time.Duration(n) * time.Second
		}
	}
	if c.BaseURL == "" {
		return c, "OWLETLY_E2E_BASE_URL is not set (the E2E suite drives a running stack; see kb/runbooks/e2e.md)"
	}
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.Host == "" {
		return c, "OWLETLY_E2E_BASE_URL is not a URL: " + c.BaseURL
	}
	// The suite creates data, flips tenant settings and engages kill switches: local stacks only unless the
	// operator explicitly opts in (a staging stack with simulators).
	host := u.Hostname()
	local := host == "localhost" || host == "127.0.0.1" || host == "::1" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".test")
	if !local && os.Getenv("OWLETLY_E2E_ALLOW_REMOTE") != "1" {
		return c, "OWLETLY_E2E_BASE_URL is not a local host; set OWLETLY_E2E_ALLOW_REMOTE=1 to run against " + host
	}
	return c, ""
}

// ---------------------------------------------------------------------------------------------------------
// Environment (shared, logged-in clients)
// ---------------------------------------------------------------------------------------------------------

// Env is the shared state of a run: logged-in clients and the demo tenant's facts.
type Env struct {
	Cfg        Config
	RunID      string // short unique id of this run (names, SKUs, external ids)
	Public     *Client
	Owner      *Client // merchant owner of the demo tenant
	Accountant *Client // accountant of the demo tenant (RBAC checks)
	Ops        *Client // platform admin (/ops/v1)
	TenantID   string  // demo tenant id
	Warehouse  string  // demo tenant default warehouse id

	mu      sync.Mutex
	tenantB *TenantB // second tenant from public sign-up (lazily)
}

var (
	envOnce sync.Once
	envVal  *Env
	envErr  error
	envSkip string
)

// E2E returns the shared environment; it skips the test when OWLETLY_E2E_BASE_URL is unset and fails it when the
// stack is unreachable or the demo logins do not work.
func E2E(t *testing.T) *Env {
	t.Helper()
	envOnce.Do(func() {
		cfg, skip := loadConfig()
		if skip != "" {
			envSkip = skip
			return
		}
		envVal, envErr = newEnv(cfg)
	})
	if envSkip != "" {
		t.Skip(envSkip)
	}
	must.NoErr(t, envErr, "e2e environment")
	return envVal
}

func newEnv(cfg Config) (*Env, error) {
	e := &Env{Cfg: cfg, RunID: newRunID()}
	e.Public = &Client{env: e, Name: "public"}
	resp, err := http.Get(cfg.BaseURL + "/readyz")
	if err != nil {
		return nil, fmt.Errorf("owletly-core not reachable at %s: %w", cfg.BaseURL, err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GET /readyz = %d: %s", resp.StatusCode, body)
	}
	// the operator first: it answers what kind of stack this is before anything changes, and it puts the suite's
	// people on the console access list where one is enforced (the alpha, OWLETLY_ALPHA=1)
	ops, _, err := e.login("ops", cfg.OpsEmail, cfg.OpsPassword)
	if err != nil {
		return nil, err
	}
	e.Ops = ops
	if err := e.checkStack(cfg); err != nil {
		return nil, err
	}
	e.settleJobs()
	for _, lg := range []struct {
		dst      **Client
		name     string
		email    string
		password string
	}{{&e.Owner, "owner", cfg.OwnerEmail, cfg.OwnerPassword}, {&e.Accountant, "accountant", cfg.AccountantEmail, cfg.AccountantPassword}} {
		c, j, err := e.login(lg.name, lg.email, lg.password)
		if err != nil {
			return nil, err
		}
		*lg.dst = c
		if lg.name == "owner" {
			e.TenantID = j.Get("tenant.id").Str()
		}
	}
	r := e.Owner.call(http.MethodGet, "/v1/stock/warehouses", nil, nil)
	if r.Status != 200 {
		return nil, fmt.Errorf("list warehouses: %s", r.Dump())
	}
	for _, w := range r.J.Get("data").Arr() {
		if w.Get("is_default").Bool() {
			e.Warehouse = w.Get("id").Str()
		}
	}
	if e.Warehouse == "" {
		return nil, fmt.Errorf("demo tenant has no default warehouse: %s", r.Dump())
	}
	return e, nil
}

func (e *Env) login(name, email, password string) (*Client, J, error) {
	r := e.signIn(map[string]any{"email": email, "password": password})
	if r.Status != 200 {
		return nil, J{}, fmt.Errorf("login %s (%s) failed — is the demo seed loaded (make seed)? On a copy of the production stack: "+
			"OWLETLY_E2E_*_EMAIL / _PASSWORD / OWLETLY_E2E_OPS_TOTP_SECRET (kb/runbooks/e2e.md §1.1)\n%s", name, email, r.Dump())
	}
	return &Client{env: e, Name: name, Token: r.J.Get("access_token").Str()}, r.J, nil
}

// signIn is POST /public/v1/identity/auth/login (body: email, password, optional tenant_slug) as a person would do it
// on any stack: an account with two-step login answers a challenge, completed with a code from
// OWLETLY_E2E_OPS_TOTP_SECRET; an email off the console access list (the alpha, OWLETLY_ALPHA=1) is put on it by the
// operator — only the suite's own people, which a disposable stack holds — and the sign-in is tried again.
func (e *Env) signIn(body map[string]any) *Res {
	r := e.Public.call(http.MethodPost, "/public/v1/identity/auth/login", body, nil)
	if r.Status == 403 && r.J.Get("code").Str() == "access_not_allowlisted" && e.Ops != nil {
		email, _ := body["email"].(string)
		add := e.Ops.call(http.MethodPost, "/ops/v1/modules/identity/actions/identity.access_allowlist_add", map[string]any{
			"reason": "e2e " + e.RunID, "confirm": true, "input": map[string]any{"emails": []string{email}, "note": "e2e run " + e.RunID}}, nil)
		if add.Status != 200 {
			return add
		}
		r = e.Public.call(http.MethodPost, "/public/v1/identity/auth/login", body, nil)
	}
	if r.Status != 200 || !r.J.Get("mfa_required").Bool() {
		return r
	}
	if e.Cfg.OpsTOTPSecret == "" {
		r.Status = 401 // no session: say why in the dump
		r.Body = append(r.Body, []byte("\n(two-step login required: set OWLETLY_E2E_OPS_TOTP_SECRET)")...)
		return r
	}
	token := r.J.Get("mfa_token").Str()
	for attempt := 0; attempt < 2; attempt++ {
		code, err := totpCode(e.Cfg.OpsTOTPSecret, time.Now())
		if err != nil {
			r.Status, r.Err = 0, fmt.Errorf("OWLETLY_E2E_OPS_TOTP_SECRET: %w", err)
			return r
		}
		r = e.Public.call(http.MethodPost, "/public/v1/identity/auth/mfa", map[string]any{"mfa_token": token, "code": code}, nil)
		if r.Status != 401 || r.J.Get("code").Str() != "invalid_code" {
			return r
		}
		// a code is accepted once (replay guard): the step was used by a sign-in a moment ago; wait for the next one
		time.Sleep(time.Until(time.Now().Truncate(30 * time.Second).Add(31 * time.Second)))
	}
	return r
}

// corePath maps a link owletly-core handed out to a request path on the suite's base URL. Its links are built from
// OWLETLY_PUBLIC_BASE_URL / OWLETLY_PUBLIC_API_URL: on a dev stack the base URL itself, on a copy of the production
// stack https://pay.<domain> and https://api.<domain> (only Caddy answers those names, the suite talks to owletly-core
// directly). Every origin routes owletly-core's paths the same way, so the path and query are enough. ok is false for
// a page of a web app (the checkout app's /o/…, /pay/sim/…), which is not an owletly-core route.
func (e *Env) corePath(u string) (string, bool) {
	if strings.HasPrefix(u, e.Cfg.BaseURL) {
		u = strings.TrimPrefix(u, e.Cfg.BaseURL)
	} else if pu, err := url.Parse(u); err == nil && pu.IsAbs() {
		u = pu.RequestURI()
	}
	for _, p := range []string{"/public/", "/hooks/", "/v1/", "/ops/", "/mcp"} {
		if strings.HasPrefix(u, p) {
			return u, true
		}
	}
	return u, false
}

// Path is corePath for a link that must be an owletly-core route.
func (e *Env) Path(t *testing.T, u string) string {
	t.Helper()
	p, ok := e.corePath(u)
	if !ok {
		t.Fatalf("not an owletly-core link: %q", u)
	}
	return p
}

// totpCode is the RFC 6238 code (SHA-1, 30 s, 6 digits) of a base32 secret at t.
func totpCode(secret string, t time.Time) (string, error) {
	s := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.TrimRight(s, "="))
	if err != nil {
		return "", fmt.Errorf("not base32: %w", err)
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(t.Unix()/30))
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1_000_000), nil
}

// checkStack refuses to run against a stack that is not a simulator, and against an OWLETLY_ENV=prod stack unless
// it is a disposable copy (GET /ops/v1/system: config.Disposable — simulator mode on a reserved test domain such as
// owletly.test). The internal alpha on owletly.com is never disposable: the suite can never run there, whatever
// OWLETLY_E2E_ALLOW_REMOTE says.
func (e *Env) checkStack(cfg Config) error {
	r := e.Ops.call(http.MethodGet, "/ops/v1/system", nil, nil)
	if r.Status != 200 {
		return fmt.Errorf("GET /ops/v1/system (what kind of stack is this?) answered %d — the operator needs two-step login "+
			"on a production copy (OWLETLY_E2E_OPS_TOTP_SECRET)\n%s", r.Status, r.Dump())
	}
	if mode := r.J.Get("integrations_mode").Str(); mode != "simulator" {
		return fmt.Errorf("refusing to run: the stack's integrations mode is %q; the suite runs against simulators only", mode)
	}
	env := r.J.Get("env").Str()
	if env == "" { // a binary from before 2026-12-07 (no env in /ops/v1/system): a local dev stack only
		u, _ := url.Parse(cfg.BaseURL)
		if h := u.Hostname(); h != "localhost" && h != "127.0.0.1" && h != "::1" {
			return fmt.Errorf("refusing to run: %s does not say which environment it is (rebuild owletly-core)", cfg.BaseURL)
		}
		return nil
	}
	if env == "prod" && !r.J.Get("disposable").Bool() {
		return fmt.Errorf("refusing to run: %s is an OWLETLY_ENV=prod stack that is not a disposable copy (the alpha or a "+
			"live deployment); run the suite against a copy on a reserved test domain (deploy/prod/rehearse.sh e2e)", cfg.BaseURL)
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------
// The job backlog
// ---------------------------------------------------------------------------------------------------------

const (
	// settleLag is how long a due job may have waited in owletly-core's queue (GET /ops/v1/jobs/stats, dueLag) for
	// the queue to count as caught up.
	settleLag = 5.0
	// settleStall, for a binary without oldest_due_registered_seconds only: how long the queue may stand still while
	// rows of kinds no worker runs are due before the wait stops. Such rows (a kind renamed or removed since they were
	// queued) are never claimed, stay due for ever and may be the oldest due job, which then holds the lag up.
	settleStall = 15 * time.Second
)

// settleJobs waits, before any scenario starts, until owletly-core's job queue has caught up (BUG-0905). Periodic
// jobs pile up while owletly-core is down (hundreds after a long downtime) and are run first when it starts, so a
// scenario's own job (connect.pull_catalog) could wait past OWLETLY_E2E_WAIT_SECONDS. It never fails the run: when
// the stats cannot be read or the queue does not catch up within OWLETLY_E2E_SETTLE_SECONDS it says so and goes on.
func (e *Env) settleJobs() {
	_, note := waitSettled(e.jobStats, time.Now, time.Sleep, e.Cfg.Settle, settleLag)
	if note != "" {
		fmt.Fprintf(e.Cfg.notes(), "e2e: %s\n", note)
	}
}

// jobStats reads the queue's overview as the operator.
func (e *Env) jobStats() (J, int, error) {
	r := e.Ops.call(http.MethodGet, "/ops/v1/jobs/stats", nil, nil)
	return r.J, r.Status, r.Err
}

// dueLag is how long the oldest due job has waited, in seconds. registeredOnly: it counts only the kinds the stack's
// workers run (oldest_due_registered_seconds, from 2026-12-18, BUG-1041), so a row no worker will ever claim cannot hold
// it up. A binary from before that serves only oldest_due_seconds, which counts every kind.
func dueLag(stats J) (lag float64, registeredOnly bool) {
	if r := stats.Get("oldest_due_registered_seconds"); r.Exists() && len(stats.Get("registered_kinds").Arr()) > 0 {
		return r.Float(), true
	}
	return stats.Get("oldest_due_seconds").Float(), false
}

// settled reports whether the job queue has caught up: no job has been due for more than maxLag seconds (dueLag).
func settled(stats J, maxLag float64) bool {
	lag, _ := dueLag(stats)
	return lag <= maxLag
}

// orphanKinds lists the kinds with pending or failed rows that no worker of the stack runs, as "kind (rows)".
func orphanKinds(stats J) []string {
	registered := map[string]bool{}
	for _, k := range stats.Get("registered_kinds").Arr() {
		registered[k.Get("kind").Str()] = true
	}
	if len(registered) == 0 { // nothing to compare with
		return nil
	}
	var out []string
	for _, k := range stats.Get("by_kind").Arr() {
		if n := k.Get("pending").Int() + k.Get("failed").Int(); n > 0 && !registered[k.Get("kind").Str()] {
			out = append(out, fmt.Sprintf("%s (%d)", k.Get("kind").Str(), n))
		}
	}
	return out
}

// waitSettled polls the queue's stats (fetch, once a second) until the queue has caught up. It gives up when the
// stats cannot be read (an operator without ops.job.read, a binary without the route) or when bound has passed, and
// then names any rows of kinds no worker runs. Those rows never hold the wait up (dueLag leaves them out), except on a
// binary from before 2026-12-18: there, with such rows due, it also gives up once the queue has stood still for
// settleStall (the oldest due job's time has not moved by more than a second and the pending count has not fallen; a
// batch of rows sharing one run_at drains with the first standing still and the second falling). It returns whether
// the queue caught up and a line for the log ("" when it was caught up at the first look).
func waitSettled(fetch func() (J, int, error), now func() time.Time, sleep func(time.Duration), bound time.Duration,
	maxLag float64) (bool, string) {
	start := now()
	var dueAt, movedAt time.Time // the oldest due job's run_at (on this clock) and when the queue last moved
	pending := int64(-1)         // the pending count at the last poll
	for polls := 1; ; polls++ {
		stats, status, err := fetch()
		if err != nil {
			return false, fmt.Sprintf("the job backlog is not checked: GET /ops/v1/jobs/stats: %v", err)
		}
		if status != http.StatusOK {
			return false, fmt.Sprintf("the job backlog is not checked: GET /ops/v1/jobs/stats answered %d", status)
		}
		t := now()
		if settled(stats, maxLag) {
			if polls == 1 {
				return true, ""
			}
			return true, fmt.Sprintf("waited %s for owletly-core's job backlog to drain", t.Sub(start).Round(time.Second))
		}
		lag, registeredOnly := dueLag(stats)
		n := stats.Get("by_status.pending").Int()
		left := fmt.Sprintf("the oldest due job waiting %.0f s, %d jobs pending in all", lag, n)
		orphans := orphanKinds(stats)
		if !registeredOnly {
			if due := t.Add(-time.Duration(lag * float64(time.Second))); dueAt.IsZero() || due.Sub(dueAt) > time.Second {
				dueAt, movedAt = due, t
			}
			if n < pending {
				movedAt = t
			}
			pending = n
			if len(orphans) > 0 && t.Sub(movedAt) >= settleStall {
				return false, fmt.Sprintf("not waiting for the job backlog any longer (%s): the queue has not moved for %s and "+
					"no worker runs %s (cancel those rows: ops → Jobs)", left, t.Sub(movedAt).Round(time.Second), strings.Join(orphans, ", "))
			}
		}
		if t.Sub(start) >= bound {
			note := fmt.Sprintf("owletly-core's job backlog did not drain within %s (%s): asynchronous waits may time out "+
				"(OWLETLY_E2E_SETTLE_SECONDS)", bound, left)
			if len(orphans) > 0 {
				note += fmt.Sprintf("; no worker runs %s (cancel those rows: ops → Jobs)", strings.Join(orphans, ", "))
			}
			return false, note
		}
		sleep(time.Second)
	}
}

// ---------------------------------------------------------------------------------------------------------
// Unique data
// ---------------------------------------------------------------------------------------------------------

func randInt(n int64) int64 {
	v, err := rand.Int(rand.Reader, big.NewInt(n))
	if err != nil {
		panic(err)
	}
	return v.Int64()
}

func newRunID() string {
	return strconv.FormatInt(time.Now().Unix()%1_000_000_000, 36) + strconv.FormatInt(randInt(1296), 36)
}

// Uniq returns a short unique token for names and external ids ("<run>-<rand>").
func (e *Env) Uniq(prefix string) string {
	return fmt.Sprintf("%s-%s-%s", prefix, e.RunID, strconv.FormatInt(randInt(1<<30), 36))
}

// Phone returns a fresh Bangladeshi mobile number (local format 01XXXXXXXXX) ending in lastDigit. The
// integration simulators key their deterministic outcomes off the last digit (kb/runbooks/integrations-simulator.md
// §3): courier history 0-1 none · 2-6 good · 7 mixed · 8 poor · 9 bad; calls 0-4 confirm · 5 decline · 7 no answer;
// wallet 0-6 paid · 7 failed · 8 cancelled · 9 expired.
func Phone(lastDigit int) string {
	ops := []string{"013", "014", "015", "016", "017", "018", "019"}
	return fmt.Sprintf("%s%07d%d", ops[randInt(int64(len(ops)))], randInt(10_000_000), lastDigit)
}

// E164 converts a local BD mobile number to +880….
func E164(local string) string { return "+88" + local }

// ---------------------------------------------------------------------------------------------------------
// Webhook signatures (simulator providers sign with OWLETLY_LINK_SECRET in dev)
// ---------------------------------------------------------------------------------------------------------

// SignedHook posts body to a /hooks route with the simulator HMAC (X-Owletly-Signature: sha256=<hex>).
func (e *Env) SignedHook(t *testing.T, path string, body any) *Res {
	t.Helper()
	raw, err := json.Marshal(body)
	must.NoErr(t, err)
	m := hmac.New(sha256.New, []byte(e.Cfg.HookSecret))
	m.Write(raw)
	return e.Public.Do(t, http.MethodPost, path, raw, Header("X-Owletly-Signature", "sha256="+hex.EncodeToString(m.Sum(nil))))
}

// ---------------------------------------------------------------------------------------------------------
// Money formatting (closer replies quote prices in Bangla digits with Indian grouping)
// ---------------------------------------------------------------------------------------------------------

// Taka formats whole taka of a minor amount with Indian digit grouping: 1350 → "1,350", 125000 → "1,25,000".
func Taka(minor int64) string {
	s := strconv.FormatInt(minor/100, 10)
	if len(s) <= 3 {
		return s
	}
	head, tail := s[:len(s)-3], s[len(s)-3:]
	var parts []string
	for len(head) > 2 {
		parts = append([]string{head[len(head)-2:]}, parts...)
		head = head[:len(head)-2]
	}
	if head != "" {
		parts = append([]string{head}, parts...)
	}
	return strings.Join(append(parts, tail), ",")
}

// BanglaDigits maps ASCII digits to Bengali digits.
func BanglaDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return '০' + (r - '0')
		}
		return r
	}, s)
}

// MentionsAmount reports whether text quotes the amount in ASCII or Bangla digits.
func MentionsAmount(text string, minor int64) bool {
	a := Taka(minor)
	return strings.Contains(text, a) || strings.Contains(text, BanglaDigits(a))
}

// amountAt is the byte offset of the first mention of a taka amount (Latin or Bangla digits) in text, or len(text).
func amountAt(text string, minor int64) int {
	at := len(text)
	for _, s := range []string{Taka(minor), BanglaDigits(Taka(minor))} {
		if i := strings.Index(text, s); i >= 0 && i < at {
			at = i
		}
	}
	return at
}
