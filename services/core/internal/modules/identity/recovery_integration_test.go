package identity_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// recordingNotifier keeps every notice (identity sends them from a background goroutine); with block set, Notify
// waits until it is closed, as a slow mail path would.
type recordingNotifier struct {
	mu    sync.Mutex
	sent  []contracts.Notice
	block chan struct{}
}

func (f *recordingNotifier) Notify(_ context.Context, _ uuid.UUID, n contracts.Notice) (contracts.NoticeResult, error) {
	if f.block != nil {
		<-f.block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, n)
	return contracts.NoticeResult{Queued: 1}, nil
}

// of returns the notices of one template.
func (f *recordingNotifier) of(template string) []contracts.Notice {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []contracts.Notice
	for _, n := range f.sent {
		if n.Template == template {
			out = append(out, n)
		}
	}
	return out
}

// recoveryEnv is a seeded identity with a notifier, as production has one (without one a sign-up is verified at once).
func recoveryEnv(t *testing.T) (*testkit.Env, module.Module, *recordingNotifier) {
	t.Helper()
	mod := identity.New()
	env := testkit.New(t, mod)
	if _, err := seed.Run(context.Background(), env.Deps); err != nil {
		t.Fatalf("seed: %v", err)
	}
	notes := &recordingNotifier{}
	ports.ProvideAs[contracts.Notifier](env.Deps.Ports, "notify-test", notes)
	return env, mod, notes
}

// linkToken extracts the token of a notice's link (the console route and the query it opens).
func linkToken(t *testing.T, n contracts.Notice, path string) string {
	t.Helper()
	u, err := url.Parse(n.Data["action_url"])
	if err != nil || u.Path != path || u.Query().Get("token") == "" {
		t.Fatalf("link %q: %v", n.Data["action_url"], err)
	}
	return u.Query().Get("token")
}

// doFrom is env.Do from a given client address (the request arrives through a loopback proxy, so the forwarded
// address counts: httpx.RealIP).
func doFrom(t *testing.T, env *testkit.Env, ip, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, strings.NewReader(string(raw)))
	req.RemoteAddr = "127.0.0.1:4000"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Forwarded-For", ip)
	rec := httptest.NewRecorder()
	env.Handler.ServeHTTP(rec, req)
	return rec
}

// nextIP hands out distinct client addresses: the recovery routes allow three requests an hour per address.
func nextIP() func() string {
	n := 0
	return func() string {
		n++
		return "203.0.113." + strconv.Itoa(n)
	}
}

func userRowOf(t *testing.T, env *testkit.Env, email string) (verified bool, mustChange bool, snb *time.Time) {
	t.Helper()
	if err := env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT email_verified_at IS NOT NULL, password_change_required, sessions_not_before
			FROM identity.users WHERE email=$1`, email).Scan(&verified, &mustChange, &snb)
	}); err != nil {
		t.Fatal(err)
	}
	return verified, mustChange, snb
}

// Beta E1: a self sign-up starts unverified — no token in the answer, a link by email (template email_verify, 24
// hours, once) — and until the link is opened the owner gets no console session: the sign-in answers 403
// email_unverified and a token minted anyway is refused with 401 email_unverified. Opening the link verifies the
// address (audited), after which sign-in works and the refused token works too; a used or expired link answers 401
// invalid_token; resending issues a fresh link only for an account that exists and is not confirmed yet, and
// answers the same 202 for every address.
func TestSignupNeedsEmailVerification(t *testing.T) {
	env, mod, notes := recoveryEnv(t)
	ip := nextIP()
	const email = "nasrin@khulna-crafts.test"
	body := map[string]string{"tenant_name": "Khulna Crafts", "slug": "khulna-crafts", "email": email, "password": "long-enough-pass", "name": "Nasrin Akter"}
	rec := env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body)
	testkit.Status(t, rec, 201)
	var s struct {
		AccessToken               string `json:"access_token"`
		EmailVerificationRequired bool   `json:"email_verification_required"`
		User                      struct {
			ID            uuid.UUID `json:"id"`
			EmailVerified bool      `json:"email_verified"`
		} `json:"user"`
		Tenant *struct {
			ID    uuid.UUID `json:"id"`
			Roles []string  `json:"roles"`
		} `json:"tenant"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	if s.AccessToken != "" || !s.EmailVerificationRequired || s.User.EmailVerified || s.Tenant == nil || s.Tenant.Roles[0] != "owner" {
		t.Fatalf("sign-up answer %s", rec.Body)
	}
	identity.WaitBackground(mod)
	sent := notes.of("email_verify")
	if len(sent) != 1 || sent[0].Audience != contracts.NoticeEmail || sent[0].Email != email || sent[0].Name != "Nasrin Akter" {
		t.Fatalf("verification notices %+v", sent)
	}
	token := linkToken(t, sent[0], "/verify")
	if !strings.HasPrefix(sent[0].Data["action_url"], "http://localhost:5173/verify?token=") {
		t.Fatalf("link %q", sent[0].Data["action_url"])
	}

	// no console session until then: at sign-in, and for a token issued regardless
	rec = env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": "long-enough-pass"})
	if rec.Code != 403 || testkit.ProblemCode(rec) != "email_unverified" || !strings.Contains(rec.Body.String(), email) {
		t.Fatalf("sign-in before verification: %d %s", rec.Code, rec.Body)
	}
	minted := env.TokenFor(t, s.Tenant.ID, s.User.ID, "owner")
	rec = env.Do(t, "GET", "/v1/identity/me", minted, nil)
	if rec.Code != 401 || testkit.ProblemCode(rec) != "email_unverified" {
		t.Fatalf("minted token before verification: %d %s", rec.Code, rec.Body)
	}
	// the wrong password still answers as it always did (nothing is learnt about verification from it)
	rec = env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": "not-the-password"})
	if rec.Code != 401 || testkit.ProblemCode(rec) == "email_unverified" {
		t.Fatalf("wrong password before verification: %d %s", rec.Code, rec.Body)
	}

	// a bad or foreign token is refused
	for _, bad := range []string{"", "nope", strings.Repeat("A", 43)} {
		rec = env.Do(t, "POST", "/public/v1/identity/auth/verify-email", "", map[string]string{"token": bad})
		if rec.Code != 401 || testkit.ProblemCode(rec) != "invalid_token" {
			t.Fatalf("verify with %q: %d %s", bad, rec.Code, rec.Body)
		}
	}
	// the link verifies the address, once
	rec = env.Do(t, "POST", "/public/v1/identity/auth/verify-email", "", map[string]string{"token": token})
	testkit.Status(t, rec, 200)
	if out := testkit.JSON[identity.VerifiedEmail](t, rec); !out.Verified || out.Email != email {
		t.Fatalf("verified %+v", out)
	}
	if verified, _, _ := userRowOf(t, env, email); !verified {
		t.Fatal("email_verified_at not set")
	}
	if n := auditCount(t, env, "identity.email.verified", s.User.ID); n != 1 {
		t.Fatalf("verification audited %d times", n)
	}
	rec = env.Do(t, "POST", "/public/v1/identity/auth/verify-email", "", map[string]string{"token": token})
	if rec.Code != 401 || testkit.ProblemCode(rec) != "invalid_token" {
		t.Fatalf("link used twice: %d %s", rec.Code, rec.Body)
	}
	// sign-in works now, and so does the token refused a moment ago (the cached state was dropped)
	sess := login(t, env, email, "long-enough-pass")
	if sess.AccessToken == "" || sess.Tenant == nil || sess.Tenant.Slug != "khulna-crafts" {
		t.Fatalf("session after verification %+v", sess)
	}
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/me", minted, nil), 200)
	me := testkit.JSON[struct {
		User struct {
			EmailVerified bool `json:"email_verified"`
		} `json:"user"`
	}](t, env.Do(t, "GET", "/v1/identity/me", sess.AccessToken, nil))
	if !me.User.EmailVerified {
		t.Fatal("me: email_verified false after verification")
	}

	// resending: the same 202 for a verified account, an unknown address and an unverified one; a link only for the last
	for _, e := range []string{email, "nobody@khulna-crafts.test"} {
		rec = doFrom(t, env, ip(), "POST", "/public/v1/identity/auth/resend-verification", map[string]string{"email": e})
		if rec.Code != 202 || rec.Body.String() != `{"accepted":true}`+"\n" {
			t.Fatalf("resend for %s: %d %s", e, rec.Code, rec.Body)
		}
	}
	identity.WaitBackground(mod)
	if n := len(notes.of("email_verify")); n != 1 {
		t.Fatalf("%d verification notices after resends for a verified and an unknown address", n)
	}
	rec = doFrom(t, env, ip(), "POST", "/public/v1/identity/auth/resend-verification", map[string]string{"email": "not an address"})
	if rec.Code != 400 {
		t.Fatalf("resend for a malformed address: %d %s", rec.Code, rec.Body)
	}

	// a second sign-up: its link expires after 24 hours; a resent link replaces it and works
	const other = "rafiq@barisal-boats.test"
	testkit.Status(t, env.Do(t, "POST", "/public/v1/identity/auth/signup", "", map[string]string{"tenant_name": "Barisal Boats", "slug": "barisal-boats",
		"email": other, "password": "long-enough-pass", "name": "Rafiq"}), 201)
	identity.WaitBackground(mod)
	first := linkToken(t, notes.of("email_verify")[1], "/verify")
	env.Clock.Advance(24*time.Hour + time.Minute)
	rec = env.Do(t, "POST", "/public/v1/identity/auth/verify-email", "", map[string]string{"token": first})
	if rec.Code != 401 || testkit.ProblemCode(rec) != "invalid_token" {
		t.Fatalf("expired link: %d %s", rec.Code, rec.Body)
	}
	rec = doFrom(t, env, ip(), "POST", "/public/v1/identity/auth/resend-verification", map[string]string{"email": strings.ToUpper(other)})
	testkit.Status(t, rec, 202)
	identity.WaitBackground(mod)
	links := notes.of("email_verify")
	if len(links) != 3 {
		t.Fatalf("%d verification notices after the resend", len(links))
	}
	testkit.Status(t, env.Do(t, "POST", "/public/v1/identity/auth/verify-email", "", map[string]string{"token": linkToken(t, links[2], "/verify")}), 200)
	if s := login(t, env, other, "long-enough-pass"); s.AccessToken == "" {
		t.Fatal("no session after the resent link")
	}

	// staff invited by the owner are vouched for: no link, a session at once (API keys and shopper pages never
	// pass through here)
	owner := login(t, env, email, "long-enough-pass") // the earlier session expired with the clock
	rec = env.Do(t, "POST", "/v1/identity/users", owner.AccessToken,
		map[string]any{"email": "staff@khulna-crafts.test", "name": "Staff", "roles": []string{"sales"}, "password": "long-enough-pass"})
	testkit.Status(t, rec, 201)
	if inv := testkit.JSON[identity.InviteResult](t, rec); !inv.Created {
		t.Fatalf("invite %+v", inv)
	}
	if s := login(t, env, "staff@khulna-crafts.test", "long-enough-pass"); s.AccessToken == "" {
		t.Fatal("invited staff refused")
	}
	identity.WaitBackground(mod)
	if n := len(notes.of("email_verify")); n != 3 {
		t.Fatalf("an invitation sent a verification link (%d notices)", n)
	}
}

// Beta E2: POST /auth/forgot answers 202 for every address and emails an existing account a 30-minute single-use link
// (template password_reset_request; audited on the account); POST /auth/reset with its token sets the password, ends
// every other sign-in (401 session_revoked), clears a one-time password's change request, confirms the address and
// emails password_changed (audited identity.password.reset_self). A used, expired, superseded or unknown token answers
// 401 invalid_token; the password policy applies.
func TestForgotAndResetPassword(t *testing.T) {
	env, mod, notes := recoveryEnv(t)
	ip := nextIP()
	const email = "owner@dhakathreads.test"
	uid := userID(t, env, email)
	before := login(t, env, email, pw) // a session that the reset must end
	env.Clock.Advance(2 * time.Second)

	forgot := func(e string) *httptest.ResponseRecorder {
		t.Helper()
		return doFrom(t, env, ip(), "POST", "/public/v1/identity/auth/forgot", map[string]string{"email": e})
	}
	own, ghost := forgot(strings.ToUpper(email)), forgot("ghost@dhakathreads.test")
	if own.Code != 202 || ghost.Code != 202 || own.Body.String() != ghost.Body.String() || own.Body.String() != `{"accepted":true}`+"\n" {
		t.Fatalf("forgot answers differ: %d %s / %d %s", own.Code, own.Body, ghost.Code, ghost.Body)
	}
	identity.WaitBackground(mod)
	sent := notes.of("password_reset_request")
	if len(sent) != 1 || sent[0].Email != email || sent[0].Audience != contracts.NoticeEmail || sent[0].Data["expires_minutes"] != "30" {
		t.Fatalf("reset notices %+v", sent)
	}
	token := linkToken(t, sent[0], "/reset")
	if n := auditCount(t, env, "identity.password.reset_requested", uid); n != 1 {
		t.Fatalf("request audited %d times", n)
	}

	// refusals: a bad token, a weak password (the token is not spent by a refused password)
	reset := func(tok, password string) *httptest.ResponseRecorder {
		t.Helper()
		return env.Do(t, "POST", "/public/v1/identity/auth/reset", "", map[string]string{"token": tok, "password": password})
	}
	if rec := reset(strings.Repeat("B", 43), "a-brand-new-password"); rec.Code != 401 || testkit.ProblemCode(rec) != "invalid_token" {
		t.Fatalf("unknown token: %d %s", rec.Code, rec.Body)
	}
	if rec := reset(token, "short"); rec.Code != 400 || !strings.Contains(rec.Body.String(), `"password"`) {
		t.Fatalf("weak password: %d %s", rec.Code, rec.Body)
	}
	rec := reset(token, "a-brand-new-password")
	testkit.Status(t, rec, 204)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("a reset answer is cacheable: %q", rec.Header().Get("Cache-Control"))
	}
	if rec := reset(token, "a-brand-new-password"); rec.Code != 401 || testkit.ProblemCode(rec) != "invalid_token" {
		t.Fatalf("token used twice: %d %s", rec.Code, rec.Body)
	}
	// the old session is over, the old password is gone, the new one signs in
	rec = env.Do(t, "GET", "/v1/identity/me", before.AccessToken, nil)
	if rec.Code != 401 || testkit.ProblemCode(rec) != "session_revoked" {
		t.Fatalf("old session after the reset: %d %s", rec.Code, rec.Body)
	}
	if rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": pw}); rec.Code != 401 {
		t.Fatalf("old password after the reset: %d %s", rec.Code, rec.Body)
	}
	after := login(t, env, email, "a-brand-new-password")
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/me", after.AccessToken, nil), 200)
	if n := auditCount(t, env, "identity.password.reset_self", uid); n != 1 {
		t.Fatalf("reset audited %d times", n)
	}
	changed := notes.of("password_changed")
	if len(changed) != 1 || changed[0].Email != email || changed[0].Data["when"] == "" {
		t.Fatalf("password_changed notices %+v", changed)
	}

	// an operator's one-time password: the link replaces it and the change request is cleared
	if _, err := invoke(t, env, "identity.reset_password", map[string]any{"email": "sales@dhakathreads.test"}); err != nil {
		t.Fatal(err)
	}
	if _, mustChange, _ := userRowOf(t, env, "sales@dhakathreads.test"); !mustChange {
		t.Fatal("operator reset did not set password_change_required")
	}
	testkit.Status(t, forgot("sales@dhakathreads.test"), 202)
	identity.WaitBackground(mod)
	testkit.Status(t, reset(linkToken(t, notes.of("password_reset_request")[1], "/reset"), "sales-chose-this-one"), 204)
	if _, mustChange, snb := userRowOf(t, env, "sales@dhakathreads.test"); mustChange || snb == nil {
		t.Fatalf("after the link: must change %v, sessions_not_before %v", mustChange, snb)
	}
	sales := login(t, env, "sales@dhakathreads.test", "sales-chose-this-one")
	testkit.Status(t, env.Do(t, "GET", "/v1/identity/roles", sales.AccessToken, nil), 200)

	// a newer request supersedes the older link, and a link expires after 30 minutes
	testkit.Status(t, forgot("accounts@dhakathreads.test"), 202)
	identity.WaitBackground(mod)
	older := linkToken(t, notes.of("password_reset_request")[2], "/reset")
	testkit.Status(t, forgot("accounts@dhakathreads.test"), 202)
	identity.WaitBackground(mod)
	newer := linkToken(t, notes.of("password_reset_request")[3], "/reset")
	if rec := reset(older, "accounts-new-password"); rec.Code != 401 {
		t.Fatalf("superseded link: %d %s", rec.Code, rec.Body)
	}
	env.Clock.Advance(31 * time.Minute)
	if rec := reset(newer, "accounts-new-password"); rec.Code != 401 || testkit.ProblemCode(rec) != "invalid_token" {
		t.Fatalf("expired link: %d %s", rec.Code, rec.Body)
	}
	// a disabled account is told nothing and gets no link
	if _, err := invoke(t, env, "identity.disable_user", map[string]any{"email": "warehouse@dhakathreads.test"}); err != nil {
		t.Fatal(err)
	}
	testkit.Status(t, forgot("warehouse@dhakathreads.test"), 202)
	identity.WaitBackground(mod)
	if n := len(notes.of("password_reset_request")); n != 4 {
		t.Fatalf("a disabled account was sent a link (%d notices)", n)
	}
}

// The address-taking recovery routes allow three requests an hour per address and three per client address, counted
// whether or not an account exists (429 rate_limited with Retry-After); the per-address bucket is independent of the
// client, the per-client bucket of the address.
func TestRecoveryRoutesAreLimited(t *testing.T) {
	env, mod, notes := recoveryEnv(t)
	ip := nextIP()
	// per client: three addresses from one client, the fourth refused, another client fine
	one := ip()
	for i := 0; i < 3; i++ {
		testkit.Status(t, doFrom(t, env, one, "POST", "/public/v1/identity/auth/forgot", map[string]string{"email": "p" + strconv.Itoa(i) + "@nowhere.test"}), 202)
	}
	rec := doFrom(t, env, one, "POST", "/public/v1/identity/auth/forgot", map[string]string{"email": "p9@nowhere.test"})
	if rec.Code != 429 || testkit.ProblemCode(rec) != "rate_limited" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("fourth request from one client: %d %s %q", rec.Code, rec.Body, rec.Header().Get("Retry-After"))
	}
	testkit.Status(t, doFrom(t, env, ip(), "POST", "/public/v1/identity/auth/forgot", map[string]string{"email": "p9@nowhere.test"}), 202)

	// per address: three clients ask for one unknown address, the fourth is refused like a known one would be
	for i := 0; i < 3; i++ {
		testkit.Status(t, doFrom(t, env, ip(), "POST", "/public/v1/identity/auth/resend-verification", map[string]string{"email": "ghost@dhakathreads.test"}), 202)
	}
	rec = doFrom(t, env, ip(), "POST", "/public/v1/identity/auth/resend-verification", map[string]string{"email": "Ghost@DhakaThreads.test"})
	if rec.Code != 429 || testkit.ProblemCode(rec) != "rate_limited" {
		t.Fatalf("fourth request for one address: %d %s", rec.Code, rec.Body)
	}
	for i := 0; i < 3; i++ {
		testkit.Status(t, doFrom(t, env, ip(), "POST", "/public/v1/identity/auth/forgot", map[string]string{"email": "owner@dhakathreads.test"}), 202)
	}
	rec = doFrom(t, env, ip(), "POST", "/public/v1/identity/auth/forgot", map[string]string{"email": "owner@dhakathreads.test"})
	if rec.Code != 429 {
		t.Fatalf("fourth request for a known address: %d %s", rec.Code, rec.Body)
	}
	// the limits are separate per route
	testkit.Status(t, doFrom(t, env, ip(), "POST", "/public/v1/identity/auth/resend-verification", map[string]string{"email": "owner@dhakathreads.test"}), 202)
	identity.WaitBackground(mod)
	if n := len(notes.of("password_reset_request")); n != 3 {
		t.Fatalf("%d reset links for three allowed requests", n)
	}
}

// Nothing in a /forgot or /resend-verification answer depends on whether the address has an account: the answer is
// written before any lookup, and the lookup and the sending run afterwards. With the mail path stuck, the request
// for a real account still answers at once, exactly like the one for an unknown address.
func TestRecoveryAnswersDoNotDependOnTheAccount(t *testing.T) {
	env, mod, notes := recoveryEnv(t)
	notes.block = make(chan struct{})
	ip := nextIP()
	type answer struct {
		code int
		body string
		ct   string
	}
	ask := func(path, email string) answer {
		t.Helper()
		done := make(chan answer, 1)
		go func() {
			rec := doFrom(t, env, ip(), "POST", path, map[string]string{"email": email})
			done <- answer{rec.Code, rec.Body.String(), rec.Header().Get("Content-Type")}
		}()
		select {
		case a := <-done:
			return a
		case <-time.After(5 * time.Second):
			t.Fatalf("%s for %s waited for the mail path", path, email)
			return answer{}
		}
	}
	for _, path := range []string{"/public/v1/identity/auth/forgot", "/public/v1/identity/auth/resend-verification"} {
		real, fake := ask(path, "owner@dhakathreads.test"), ask(path, "nobody@dhakathreads.test")
		if real != fake || real.code != 202 {
			t.Fatalf("%s: %+v vs %+v", path, real, fake)
		}
	}
	close(notes.block)
	identity.WaitBackground(mod)
	if n := len(notes.of("password_reset_request")); n != 1 {
		t.Fatalf("%d reset links after the mail path was released", n)
	}
}

// An operator vouches for an address the link never reached (ops action identity.verify_email): the same stamp and
// audit as the link, the open link dies, sign-in works; a confirmed address is reported as such, with no new audit.
func TestOperatorVerifiesEmail(t *testing.T) {
	env, mod, notes := recoveryEnv(t)
	const email = "rafiq@sylhet-tea.test"
	body := map[string]string{"tenant_name": "Sylhet Tea", "slug": "sylhet-tea", "email": email, "password": "long-enough-pass", "name": "Rafiq Uddin"}
	testkit.Status(t, env.Do(t, "POST", "/public/v1/identity/auth/signup", "", body), 201)
	identity.WaitBackground(mod)
	sent := notes.of("email_verify")
	if len(sent) != 1 {
		t.Fatalf("verification notices %+v", sent)
	}
	token := linkToken(t, sent[0], "/verify")

	out, err := invoke(t, env, identity.ActionVerifyEmail, map[string]any{"email": " RAFIQ@sylhet-tea.test ", "note": "identified by phone"})
	if err != nil || out["verified"] != true || out["already_verified"] != false || out["email"] != email {
		t.Fatalf("verify_email: %v %+v", err, out)
	}
	if verified, _, _ := userRowOf(t, env, email); !verified {
		t.Fatal("email_verified_at not set")
	}
	userID := uuid.MustParse(out["user_id"].(string))
	if n := auditCount(t, env, "identity.email.verified", userID); n != 1 {
		t.Fatalf("verification audited %d times", n)
	}
	// the emailed link is retired, and sign-in works
	rec := env.Do(t, "POST", "/public/v1/identity/auth/verify-email", "", map[string]string{"token": token})
	if rec.Code != 401 || testkit.ProblemCode(rec) != "invalid_token" {
		t.Fatalf("link after the operator's confirmation: %d %s", rec.Code, rec.Body)
	}
	if sess := login(t, env, email, "long-enough-pass"); sess.AccessToken == "" || sess.Tenant == nil || sess.Tenant.Slug != "sylhet-tea" {
		t.Fatalf("session after the operator's confirmation %+v", sess)
	}
	// a second call changes nothing
	out, err = invoke(t, env, identity.ActionVerifyEmail, map[string]any{"email": email})
	if err != nil || out["already_verified"] != true {
		t.Fatalf("second verify_email: %v %+v", err, out)
	}
	if n := auditCount(t, env, "identity.email.verified", userID); n != 1 {
		t.Fatalf("verification audited %d times after the second call", n)
	}
	// an unknown address is refused like the other user actions (the action is the operators', never public)
	if _, err := invoke(t, env, identity.ActionVerifyEmail, map[string]any{"email": "nobody@sylhet-tea.test"}); err == nil {
		t.Fatal("unknown address accepted")
	}
}
