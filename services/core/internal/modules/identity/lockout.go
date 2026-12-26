package identity

import (
	"context"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
)

// The durable password lockout (public beta E6, 2026-12-23; security.md §9 "Login"), on the 0006 pattern of the
// wrong-code lock in mfa.go: wrong passwords are counted per account in identity.users (migration 0007), so neither
// waiting out the per-minute bucket (loginRate, Redis, no persistence) nor a cache restart resets them.
//
//   - The 10th wrong password within 15 minutes of the first locks password sign-in for 15 minutes; once locked, every
//     further wrong password after the lock ends locks again for twice as long, up to a day. The series ends a day after
//     the last lock ended with nobody trying, with a right password, with a password reset (an emailed link or an
//     operator's identity.reset_password) — never on its own before that, so an attacker cannot keep the cheap 10 guesses
//     per quarter hour by pacing the attempts.
//   - While locked every sign-in with that address is answered 429 account_locked with Retry-After before the password
//     is looked at (a right password is not told apart from a wrong one, and nothing counts during the lock). The answer
//     names the account, like two_step_locked and email_unverified do; it costs an attacker ten wrong passwords, one
//     email to the holder and an alert (identity_logins_total{result="password_lockout"}) to learn that much.
//   - The holder is emailed once per series (notify template account_locked, on the first lock), each lock is audited
//     (identity.password.locked, a system actor: the account is global, so the row carries no workspace).
const (
	passwordFailWindow    = 15 * time.Minute // the count towards the first lock runs from the first wrong password...
	passwordFailThreshold = 10               // ...and the 10th within it locks password sign-in...
	passwordLockBase      = 15 * time.Minute // ...for 15 minutes, doubling with every further wrong password...
	passwordLockMax       = 24 * time.Hour   // ...up to a day; and a day of quiet after a lock ends the series
)

// passwordLockFor is how long the n-th wrong password of a series locks password sign-in (0 below the threshold).
func passwordLockFor(n int) time.Duration {
	if n < passwordFailThreshold {
		return 0
	}
	d := passwordLockBase
	for i := passwordFailThreshold; i < n && d < passwordLockMax; i++ {
		d *= 2
	}
	return min(d, passwordLockMax)
}

// errAccountLocked refuses a sign-in while password sign-in is locked (429 account_locked, Retry-After).
func errAccountLocked(until, now time.Time) error {
	e := apperr.RateLimited("too many wrong passwords: sign-in to this account is paused; try again later or reset your password")
	e.Code = "account_locked"
	return e.WithMeta("retry_after", int(until.Sub(now).Seconds())+1).WithMeta("locked_until", until.UTC())
}

// passwordLocked reports whether u's password sign-in is locked at now.
func passwordLocked(u userRow, now time.Time) bool {
	return u.PasswordLockedUntil != nil && now.Before(*u.PasswordLockedUntil)
}

// recordPasswordFailure counts one wrong password and, from the threshold on, locks password sign-in (audited in the
// same transaction). The first lock of a series emails the account holder. Called after the password was refused, so
// a database error here is logged by the caller and never changes the 401.
func (s *service) recordPasswordFailure(ctx context.Context, u userRow) error {
	now := s.d.Clock.Now()
	var n int
	var until time.Time
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		// a stale series starts over at 1: below the threshold when the window from the first wrong password has
		// passed, from the threshold on when the last lock ended a day ago
		if err := tx.QueryRow(ctx, `WITH cur AS (
				SELECT password_failures_since IS NULL
					OR (password_failures < $4 AND password_failures_since <= $3)
					OR (password_failures >= $4 AND coalesce(password_locked_until, password_failures_since) <= $5) AS stale
				FROM identity.users WHERE id=$1)
			UPDATE identity.users u SET
				password_failures = CASE WHEN cur.stale THEN 1 ELSE u.password_failures + 1 END,
				password_failures_since = CASE WHEN cur.stale THEN $2 ELSE u.password_failures_since END
			FROM cur WHERE u.id=$1 RETURNING u.password_failures`,
			u.ID, now, now.Add(-passwordFailWindow), passwordFailThreshold, now.Add(-passwordLockMax)).Scan(&n); err != nil {
			return err
		}
		d := passwordLockFor(n)
		if d == 0 {
			return nil
		}
		until = now.Add(d)
		if _, err := tx.Exec(ctx, `UPDATE identity.users SET password_locked_until=$2 WHERE id=$1`, u.ID, until); err != nil {
			return err
		}
		return s.d.Audit.Record(audit.WithActor(ctx, audit.System("identity.password")), tx, audit.Entry{Action: "identity.password.locked",
			Resource: "identity.user", ResourceID: u.ID.String(), After: map[string]any{"wrong_passwords": n, "locked_until": until.UTC(),
				"lock_minutes": int(d / time.Minute), "window_minutes": int(passwordFailWindow / time.Minute)}})
	})
	if err != nil || until.IsZero() {
		return err
	}
	s.logins.WithLabelValues("password_lockout").Inc()
	s.d.Log.Warn("identity: password sign-in locked after wrong passwords", "user", u.ID, "wrong_passwords", n, "until", until)
	if n == passwordFailThreshold {
		s.noticeAccountLocked(ctx, u, n, until)
	}
	return nil
}

// clearPasswordFailures ends a series after a right password (nothing to write when there is none).
func (s *service) clearPasswordFailures(ctx context.Context, u userRow) {
	if u.PasswordFailures == 0 && u.PasswordLockedUntil == nil {
		return
	}
	if err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE identity.users SET password_failures=0, password_failures_since=NULL, password_locked_until=NULL WHERE id=$1`, u.ID)
		return err
	}); err != nil {
		s.d.Log.Warn("identity: wrong passwords not cleared", "user", u.ID, "err", err)
	}
}

// noticeAccountLocked emails the account holder (best effort: a missing or refusing notify never changes the answer).
func (s *service) noticeAccountLocked(ctx context.Context, u userRow, n int, until time.Time) {
	p, ok := s.notifier()
	if !ok {
		return
	}
	if _, err := p.Notify(ctx, uuid.Nil, contracts.Notice{Template: "account_locked", Audience: contracts.NoticeEmail, Email: u.Email,
		Name: u.Name, DedupeKey: "identity.account_locked:" + u.ID.String() + ":" + until.UTC().Format(time.RFC3339),
		Data: map[string]string{"failures": strconv.Itoa(n), "locked_until": until.UTC().Format("2006-01-02 15:04") + " UTC"}}); err != nil {
		s.d.Log.Warn("identity: account holder not told of the password lock", "user", u.ID, "code", apperr.From(err).Code)
	}
}
