package identity_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type fakeNotifier struct{ sent []contracts.Notice }

func (f *fakeNotifier) Notify(_ context.Context, _ uuid.UUID, n contracts.Notice) (contracts.NoticeResult, error) {
	f.sent = append(f.sent, n)
	return contracts.NoticeResult{Queued: 1}, nil
}

// Review 2026-12-08 (security.md §9): with a known password, second-step codes could be guessed for ever at 10 a
// minute (a new challenge costs one password POST). Wrong codes now count per account in the database: the 10th
// within a week locks two-step sign-in (15 minutes, doubling with every further wrong code), the account holder is
// emailed once, the lock is audited, and a correct code during the lock is refused.
func TestTwoStepLoginLocksAfterRepeatedWrongCodes(t *testing.T) {
	env := seeded(t)
	notes := &fakeNotifier{}
	ports.ProvideAs[contracts.Notifier](env.Deps.Ports, "notify-test", notes)
	const email = "owner@dhakathreads.test"
	secret, _, _ := enableTwoStep(t, env, login(t, env, email, pw).AccessToken, pw)
	uid := userID(t, env, email)

	newChallenge := func() (int, string, string) {
		t.Helper()
		rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": pw})
		ch := testkit.JSON[challenge](t, rec)
		return rec.Code, problemCode(t, rec.Body.Bytes()), ch.MFAToken
	}
	mfa := func(token, code string) (int, string) {
		t.Helper()
		rec := env.Do(t, "POST", "/public/v1/identity/auth/mfa", "", map[string]string{"mfa_token": token, "code": code})
		return rec.Code, problemCode(t, rec.Body.Bytes())
	}
	wrong := func(n int) {
		t.Helper()
		var tok string
		for i := 0; i < n; i++ {
			if i%4 == 0 { // a fresh challenge every four codes (each allows five), as an attacker would
				env.Clock.Advance(time.Minute)
				_, _, tok = newChallenge()
			}
			if c, code := mfa(tok, "000000"); c != 401 || code != "invalid_code" {
				t.Fatalf("wrong code %d: %d %s", i+1, c, code)
			}
		}
	}
	failures := func() (n int, locked bool) {
		t.Helper()
		if err := env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
			return tx.QueryRow(context.Background(), `SELECT mfa_failures, mfa_locked_until IS NOT NULL AND mfa_locked_until > $2
				FROM identity.users WHERE id=$1`, uid, env.Clock.Now()).Scan(&n, &locked)
		}); err != nil {
			t.Fatal(err)
		}
		return n, locked
	}

	wrong(9)
	if n, locked := failures(); n != 9 || locked {
		t.Fatalf("after 9 wrong codes: %d failures, locked %v", n, locked)
	}
	wrong(1) // the 10th within the window locks
	if n, locked := failures(); n != 10 || !locked {
		t.Fatalf("after 10 wrong codes: %d failures, locked %v", n, locked)
	}
	// during the lock even the right code is refused, and a password sign-in gets no new challenge
	env.Clock.Advance(time.Minute)
	rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": email, "password": pw})
	if rec.Code != 429 || problemCode(t, rec.Body.Bytes()) != "two_step_locked" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("sign-in while locked: %d %s", rec.Code, rec.Body)
	}
	// a challenge issued before the lock cannot be used either
	good, _ := auth.TOTPCode(secret, env.Clock.Now())
	if c, code := mfa(tokenBeforeLock(t, env, email), good); c != 429 || code != "two_step_locked" {
		t.Fatalf("right code while locked: %d %s", c, code)
	}
	// the holder is told once, by email, and the lock is audited
	if len(notes.sent) != 1 || notes.sent[0].Template != "two_step_locked" || notes.sent[0].Audience != contracts.NoticeEmail ||
		notes.sent[0].Email != email || notes.sent[0].Data["failures"] != "10" || notes.sent[0].Data["locked_until"] == "" {
		t.Fatalf("notices %+v", notes.sent)
	}
	if n := auditCount(t, env, "identity.two_step.locked", uid); n != 1 {
		t.Fatalf("lock audited %d times", n)
	}

	// after 15 minutes: one more wrong code locks again, for twice as long (30 minutes); no second email
	env.Clock.Advance(15 * time.Minute)
	_, _, tok := newChallenge()
	if c, code := mfa(tok, "000000"); c != 401 || code != "invalid_code" {
		t.Fatalf("11th wrong code: %d %s", c, code)
	}
	env.Clock.Advance(16 * time.Minute)
	if c, code, _ := newChallenge(); c != 429 || code != "two_step_locked" {
		t.Fatalf("second lock lasts 30 minutes: %d %s", c, code)
	}
	if len(notes.sent) != 1 || auditCount(t, env, "identity.two_step.locked", uid) != 2 {
		t.Fatalf("second lock: %d notices, %d audit rows", len(notes.sent), auditCount(t, env, "identity.two_step.locked", uid))
	}
	// once it ends the right code signs in and clears the count
	env.Clock.Advance(15 * time.Minute)
	_, _, tok = newChallenge()
	good, _ = auth.TOTPCode(secret, env.Clock.Now())
	if c, code := mfa(tok, good); c != 200 {
		t.Fatalf("right code after the lock: %d %s", c, code)
	}
	if n, locked := failures(); n != 0 || locked {
		t.Fatalf("after a good sign-in: %d failures, locked %v", n, locked)
	}

	// an operator's reset of two-step login (lost phone) also lifts a lock
	wrong(10)
	if _, locked := failures(); !locked {
		t.Fatal("not locked again")
	}
	if _, err := invoke(t, env, identity.ActionResetTwoStep, map[string]string{"email": email}); err != nil {
		t.Fatal(err)
	}
	if n, locked := failures(); n != 0 || locked {
		t.Fatalf("after the reset: %d failures, locked %v", n, locked)
	}
	if s := login(t, env, email, pw); s.AccessToken == "" {
		t.Fatal("password sign-in after the reset")
	}
}

// tokenBeforeLock stores a challenge as if it had been issued just before the lock (the login step refuses new ones).
func tokenBeforeLock(t *testing.T, env *testkit.Env, email string) string {
	t.Helper()
	tok := "owletly_mfa_" + strings.Repeat("A", 43)
	st, _ := json.Marshal(map[string]any{"u": userID(t, env, email), "e": env.Clock.Now().Add(5 * time.Minute)})
	if err := env.Deps.Cache.Set(context.Background(), identity.ChallengeKey(tok), st, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	return tok
}

func auditCount(t *testing.T, env *testkit.Env, action string, id uuid.UUID) int {
	t.Helper()
	var n int
	if err := env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM platform.audit_log WHERE action=$1 AND resource_id=$2`, action, id.String()).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}
