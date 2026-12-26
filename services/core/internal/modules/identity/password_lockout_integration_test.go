package identity_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Beta E6 (security.md §9): wrong passwords count per account in the database. The 10th within 15 minutes locks
// password sign-in for 15 minutes (429 account_locked before the password is looked at, right or wrong), every
// further wrong password after a lock doubles the next one up to a day, the holder is emailed once per series, each
// lock is audited, a right password or a day of quiet ends the series, and an operator's password reset lifts a lock.
func TestPasswordSignInLocksAfterRepeatedWrongPasswords(t *testing.T) {
	env := seeded(t)
	notes := &fakeNotifier{}
	ports.ProvideAs[contracts.Notifier](env.Deps.Ports, "notify-test", notes)
	const email = "sales@dhakathreads.test"
	uid := userID(t, env, email)

	// every attempt is spaced out so the per-minute bucket (loginRate, 10 a minute) never answers first
	attempt := func(address, password string) (int, string, string) {
		t.Helper()
		env.Clock.Advance(10 * time.Second)
		rec := env.Do(t, "POST", "/public/v1/identity/auth/login", "", map[string]string{"email": address, "password": password})
		return rec.Code, problemCode(t, rec.Body.Bytes()), rec.Header().Get("Retry-After")
	}
	wrong := func(n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			if c, code, _ := attempt(email, fmt.Sprintf("wrong-password-%d", i)); c != 401 || code != "unauthorized" {
				t.Fatalf("wrong password %d: %d %s", i+1, c, code)
			}
		}
	}
	state := func() (n int, locked bool) {
		t.Helper()
		must.NoErr(t, env.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
			return tx.QueryRow(context.Background(), `SELECT password_failures, password_locked_until IS NOT NULL AND password_locked_until > $2
				FROM identity.users WHERE id=$1`, uid, env.Clock.Now()).Scan(&n, &locked)
		}))
		return n, locked
	}

	wrong(9)
	if n, locked := state(); n != 9 || locked {
		t.Fatalf("after 9 wrong passwords: %d failures, locked %v", n, locked)
	}
	wrong(1) // the 10th within the window locks
	if n, locked := state(); n != 10 || !locked {
		t.Fatalf("after 10 wrong passwords: %d failures, locked %v", n, locked)
	}
	// during the lock even the right password is refused, with Retry-After, and nothing is learnt about a guess
	if c, code, ra := attempt(email, pw); c != 429 || code != "account_locked" || ra == "" {
		t.Fatalf("right password while locked: %d %s Retry-After=%q", c, code, ra)
	}
	if c, code, _ := attempt(email, "wrong-password-x"); c != 429 || code != "account_locked" {
		t.Fatalf("wrong password while locked: %d %s", c, code)
	}
	if n, _ := state(); n != 10 {
		t.Fatalf("attempts during the lock counted: %d failures", n)
	}
	// other addresses are answered as before (the lock is the account's, not the client's)
	if c, _, _ := attempt("ghost@dhakathreads.test", pw); c != 401 {
		t.Fatalf("unknown address during another account's lock: %d", c)
	}
	if s := login(t, env, "owner@dhakathreads.test", pw); s.AccessToken == "" {
		t.Fatal("another account's sign-in during the lock")
	}
	// the holder is told once, by email, and the lock is audited
	if len(notes.sent) != 1 || notes.sent[0].Template != "account_locked" || notes.sent[0].Audience != contracts.NoticeEmail ||
		notes.sent[0].Email != email || notes.sent[0].Data["failures"] != "10" || notes.sent[0].Data["locked_until"] == "" {
		t.Fatalf("notices %+v", notes.sent)
	}
	if n := auditCount(t, env, "identity.password.locked", uid); n != 1 {
		t.Fatalf("lock audited %d times", n)
	}

	// after 15 minutes: one more wrong password locks again, for twice as long (30 minutes); no second email
	env.Clock.Advance(15 * time.Minute)
	wrong(1)
	if n, locked := state(); n != 11 || !locked {
		t.Fatalf("11th wrong password: %d failures, locked %v", n, locked)
	}
	env.Clock.Advance(16 * time.Minute)
	if c, code, _ := attempt(email, pw); c != 429 || code != "account_locked" {
		t.Fatalf("second lock lasts 30 minutes: %d %s", c, code)
	}
	if len(notes.sent) != 1 || auditCount(t, env, "identity.password.locked", uid) != 2 {
		t.Fatalf("second lock: %d notices, %d audit rows", len(notes.sent), auditCount(t, env, "identity.password.locked", uid))
	}
	// once it ends the right password signs in and ends the series
	env.Clock.Advance(15 * time.Minute)
	if c, code, _ := attempt(email, pw); c != 200 {
		t.Fatalf("right password after the lock: %d %s", c, code)
	}
	if n, locked := state(); n != 0 || locked {
		t.Fatalf("after a good sign-in: %d failures, locked %v", n, locked)
	}

	// a day of quiet after a lock ends the series too: the next wrong password is the first of a new one
	wrong(10)
	if _, locked := state(); !locked {
		t.Fatal("not locked again")
	}
	env.Clock.Advance(15*time.Minute + 24*time.Hour + time.Minute)
	wrong(1)
	if n, locked := state(); n != 1 || locked {
		t.Fatalf("after a quiet day: %d failures, locked %v", n, locked)
	}
	// ...but below the threshold the window is the 15 minutes from the first wrong password
	env.Clock.Advance(16 * time.Minute)
	wrong(1)
	if n, _ := state(); n != 1 {
		t.Fatalf("after the window: %d failures", n)
	}

	// an operator's password reset (identity.reset_password) lifts a lock; the one-time password signs in
	wrong(9)
	if n, locked := state(); n != 10 || !locked {
		t.Fatalf("before the reset: %d failures, locked %v", n, locked)
	}
	out, err := invoke(t, env, "identity.reset_password", map[string]string{"email": email})
	must.NoErr(t, err)
	if n, locked := state(); n != 0 || locked {
		t.Fatalf("after the reset: %d failures, locked %v", n, locked)
	}
	temp, _ := out["temporary_password"].(string)
	if temp == "" {
		t.Fatalf("no one-time password in %v", out)
	}
	if c, code, _ := attempt(email, temp); c != 200 {
		t.Fatalf("one-time password after the reset: %d %s", c, code)
	}
	// three series (the first with two locks, the one before the quiet day, the one the operator ended): three emails
	if n := len(notes.sent); n != 3 || notes.sent[2].Template != "account_locked" || notes.sent[2].Data["failures"] != "10" {
		t.Fatalf("one email per series: %d notices %+v", n, notes.sent)
	}
}

// The lock durations (unit, no database): below 10 nothing, then 15 minutes doubling to a day.
func TestPasswordLockDurations(t *testing.T) {
	want := map[int]time.Duration{0: 0, 9: 0, 10: 15 * time.Minute, 11: 30 * time.Minute, 12: time.Hour, 16: 16 * time.Hour,
		17: 24 * time.Hour, 40: 24 * time.Hour}
	for n, d := range want {
		if got := identity.PasswordLockFor(n); got != d {
			t.Errorf("lock after %d wrong passwords = %v, want %v", n, got, d)
		}
	}
}
