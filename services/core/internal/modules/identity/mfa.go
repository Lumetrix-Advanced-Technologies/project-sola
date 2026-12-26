package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Two-step login (security.md §3.1 "MFA: TOTP for owners and platform operators"; founders' A-13, 2026-12-07).
//
//   - Set-up: POST /v1/identity/mfa/totp/setup (the current password again) returns the secret and its otpauth://
//     URI once; POST /v1/identity/mfa/totp/enable with a code from the app turns it on and returns 10 single-use
//     recovery codes once, plus a new session that counts as two-step.
//   - Sign-in: POST /public/v1/identity/auth/login answers an MFAChallenge (no session) for an account with two-step
//     login; POST /public/v1/identity/auth/mfa with the challenge token and a TOTP code or a recovery code issues the
//     session (token claim mfa=true). A challenge lives 5 minutes and accepts 5 attempts; codes are also rate
//     limited per account; a TOTP step is accepted once (replay guard).
//   - Wrong codes are also counted per account in the database (review 2026-12-08, security.md §9): the 10th within
//     a week locks two-step sign-in for 15 minutes, doubling with every further wrong code (at most a day); the
//     account holder is emailed once (notify template two_step_locked), each lock is audited
//     (identity.two_step.locked) and counted (identity_logins_total{result="mfa_lockout"}, alerted by vmalert).
//     A correct code clears the count; an operator's reset of two-step login lifts a lock.
//   - Operators (OWLETLY_OPERATOR_MFA=required, the prod default): without a two-step session an operator is an
//     ordinary user — no /ops/v1 (403 mfa_required) and no support access to other workspaces — so every operator
//     sets up two-step login first. Operators cannot switch it off themselves; another operator resets it
//     (identity.reset_two_step, `owletly admin reset-two-step`).
//
// The secret is sealed by platform/vault (purpose bound to the user, re-sealed by connect.rewrap_secrets) and never
// returned after set-up; recovery codes are stored as SHA-256 digests bound to the user.

const (
	mfaChallengeTTL    = 5 * time.Minute
	mfaMaxAttempts     = 5
	mfaTokenPrefix     = "owletly_mfa_"
	totpIssuer         = "Owletly"
	totpPurposePrefix  = "identity.totp:"
	methodTOTP         = "totp"
	methodRecoveryCode = "recovery_code"
)

// mfaRate limits second-step codes per account (on top of the challenge's own attempt limit).
var mfaRate = cache.Rate{Limit: 10, Per: time.Minute, Burst: 10}

// The durable limit on wrong second-step codes (review 2026-12-08): counted in identity.users, so neither a new
// challenge, nor waiting out the per-minute bucket, nor a Redis restart resets it.
const (
	mfaFailWindow    = 7 * 24 * time.Hour // the count runs for a week from the first wrong code
	mfaFailThreshold = 10                 // the 10th wrong code in the window locks two-step sign-in...
	mfaLockBase      = 15 * time.Minute   // ...for 15 minutes, doubling with every further wrong code...
	mfaLockMax       = 24 * time.Hour     // ...up to a day
)

// mfaLockFor is how long the n-th wrong code in the window locks two-step sign-in (0 below the threshold).
func mfaLockFor(n int) time.Duration {
	if n < mfaFailThreshold {
		return 0
	}
	d := mfaLockBase
	for i := mfaFailThreshold; i < n && d < mfaLockMax; i++ {
		d *= 2
	}
	return min(d, mfaLockMax)
}

// errTwoStepLocked refuses a sign-in while two-step login is locked (429 two_step_locked, Retry-After).
func errTwoStepLocked(until, now time.Time) error {
	e := apperr.RateLimited("too many wrong codes: two-step sign-in to this account is paused; try again later")
	e.Code = "two_step_locked"
	return e.WithMeta("retry_after", int(until.Sub(now).Seconds())+1).WithMeta("locked_until", until.UTC())
}

// refuseIfTwoStepLocked answers errTwoStepLocked while the account's two-step sign-in is locked.
func (s *service) refuseIfTwoStepLocked(ctx context.Context, userID uuid.UUID) error {
	var until *time.Time
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT mfa_locked_until FROM identity.users WHERE id=$1`, userID).Scan(&until)
	}); err != nil {
		return err
	}
	if now := s.d.Clock.Now(); until != nil && now.Before(*until) {
		s.logins.WithLabelValues("mfa_locked_out").Inc()
		return errTwoStepLocked(*until, now)
	}
	return nil
}

// checkSecondFactor is verifySecondFactor behind the durable limit: a locked account is refused before any code is
// looked at, each refused code counts towards the lock, and a correct one clears the count.
func (s *service) checkSecondFactor(ctx context.Context, u userRow, code, recovery string) error {
	if err := s.refuseIfTwoStepLocked(ctx, u.ID); err != nil {
		return err
	}
	err := s.verifySecondFactor(ctx, u, code, recovery)
	switch {
	case err == nil:
		if cerr := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE identity.users SET mfa_failures=0, mfa_failures_since=NULL WHERE id=$1 AND mfa_failures > 0`, u.ID)
			return err
		}); cerr != nil {
			s.d.Log.Warn("identity: wrong two-step codes not cleared", "user", u.ID, "err", cerr)
		}
	case apperr.HasCode(err, "invalid_code"):
		if ferr := s.recordSecondFactorFailure(ctx, u); ferr != nil {
			s.d.Log.Error("identity: wrong two-step code not counted", "user", u.ID, "err", ferr)
		}
	}
	return err
}

// recordSecondFactorFailure counts one wrong code and, from the threshold on, locks two-step sign-in (audited in the
// same transaction). The first lock of a window emails the account holder.
func (s *service) recordSecondFactorFailure(ctx context.Context, u userRow) error {
	now := s.d.Clock.Now()
	var n int
	var until time.Time
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `UPDATE identity.users SET
				mfa_failures = CASE WHEN mfa_failures_since IS NULL OR mfa_failures_since <= $3 THEN 1 ELSE mfa_failures + 1 END,
				mfa_failures_since = CASE WHEN mfa_failures_since IS NULL OR mfa_failures_since <= $3 THEN $2 ELSE mfa_failures_since END
			WHERE id=$1 RETURNING mfa_failures`, u.ID, now, now.Add(-mfaFailWindow)).Scan(&n); err != nil {
			return err
		}
		d := mfaLockFor(n)
		if d == 0 {
			return nil
		}
		until = now.Add(d)
		if _, err := tx.Exec(ctx, `UPDATE identity.users SET mfa_locked_until=$2 WHERE id=$1`, u.ID, until); err != nil {
			return err
		}
		return s.d.Audit.Record(audit.WithActor(ctx, audit.System("identity.two_step")), tx, audit.Entry{Action: "identity.two_step.locked",
			Resource: "identity.user", ResourceID: u.ID.String(), After: map[string]any{"wrong_codes": n, "locked_until": until.UTC(),
				"window_days": int(mfaFailWindow / (24 * time.Hour))}})
	})
	if err != nil || until.IsZero() {
		return err
	}
	s.logins.WithLabelValues("mfa_lockout").Inc()
	s.d.Log.Warn("identity: two-step sign-in locked after wrong codes", "user", u.ID, "wrong_codes", n, "until", until)
	if n == mfaFailThreshold {
		s.noticeTwoStepLocked(ctx, u, n, until)
	}
	return nil
}

// noticeTwoStepLocked emails the account holder (best effort: a missing or refusing notify never fails the sign-in).
func (s *service) noticeTwoStepLocked(ctx context.Context, u userRow, n int, until time.Time) {
	p, err := ports.Get[contracts.Notifier](s.d.Ports)
	if err != nil {
		return
	}
	if _, err := p.Notify(ctx, uuid.Nil, contracts.Notice{Template: "two_step_locked", Audience: contracts.NoticeEmail, Email: u.Email,
		Name: u.Name, DedupeKey: "identity.two_step_locked:" + u.ID.String() + ":" + until.UTC().Format(time.RFC3339),
		Data: map[string]string{"failures": strconv.Itoa(n), "locked_until": until.UTC().Format("2006-01-02 15:04") + " UTC"}}); err != nil {
		s.d.Log.Warn("identity: account holder not told of the two-step lock", "user", u.ID, "code", apperr.From(err).Code)
	}
}

func totpPurpose(userID uuid.UUID) string { return totpPurposePrefix + userID.String() }

type challengeState struct {
	UserID     uuid.UUID `json:"u"`
	TenantSlug string    `json:"t,omitempty"`
	ExpiresAt  time.Time `json:"e"`
}

func challengeKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return "identity:mfa:" + hex.EncodeToString(sum[:])
}

// newChallenge stores a sign-in challenge for u and returns its token (shown once, kept only as a digest key).
func (s *service) newChallenge(ctx context.Context, u userRow, tenantSlug string) (MFAChallenge, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return MFAChallenge{}, apperr.Internal(err)
	}
	token := mfaTokenPrefix + base64.RawURLEncoding.EncodeToString(b)
	st := challengeState{UserID: u.ID, TenantSlug: strings.ToLower(strings.TrimSpace(tenantSlug)), ExpiresAt: s.d.Clock.Now().Add(mfaChallengeTTL)}
	raw, _ := json.Marshal(st)
	if err := s.d.Cache.Set(ctx, challengeKey(token), raw, mfaChallengeTTL); err != nil {
		return MFAChallenge{}, apperr.Unavailable("mfa_unavailable", "two-step login is unavailable; try again").Wrap(err)
	}
	return MFAChallenge{MFARequired: true, MFAToken: token, Methods: []string{methodTOTP, methodRecoveryCode}, ExpiresAt: st.ExpiresAt}, nil
}

// MFAInput is POST /public/v1/identity/auth/mfa: the challenge token and exactly one of a TOTP code or a recovery code.
type MFAInput struct {
	MFAToken     string `json:"mfa_token" ts:"!"`
	Code         string `json:"code,omitempty"`
	RecoveryCode string `json:"recovery_code,omitempty"`
}

func errCodeRefused() error {
	return apperr.UnauthorizedCode("invalid_code", "the code is not valid")
}

// CompleteMFA is the second sign-in step.
func (s *service) CompleteMFA(ctx context.Context, in MFAInput) (Session, error) {
	in.MFAToken, in.Code, in.RecoveryCode = strings.TrimSpace(in.MFAToken), strings.TrimSpace(in.Code), strings.TrimSpace(in.RecoveryCode)
	if !strings.HasPrefix(in.MFAToken, mfaTokenPrefix) || len(in.MFAToken) > 200 {
		return Session{}, apperr.Invalid("mfa_token required", apperr.Field("mfa_token", "required", "the token from the sign-in answer"))
	}
	if (in.Code == "") == (in.RecoveryCode == "") {
		return Session{}, apperr.Invalid("one code required", apperr.Field("code", "required", "a code from your authenticator app, or a recovery code"))
	}
	key := challengeKey(in.MFAToken)
	raw, ok, err := s.d.Cache.Get(ctx, key)
	if err != nil {
		return Session{}, apperr.Unavailable("mfa_unavailable", "two-step login is unavailable; try again").Wrap(err)
	}
	var st challengeState
	if !ok || json.Unmarshal(raw, &st) != nil || !s.d.Clock.Now().Before(st.ExpiresAt) {
		return Session{}, apperr.UnauthorizedCode("mfa_challenge_expired", "the sign-in expired; sign in again")
	}
	if n, err := s.d.Cache.Incr(ctx, key+":n", mfaChallengeTTL); err == nil && n > mfaMaxAttempts {
		_ = s.d.Cache.Del(ctx, key, key+":n")
		s.logins.WithLabelValues("mfa_locked").Inc()
		return Session{}, apperr.UnauthorizedCode("mfa_challenge_expired", "too many codes; sign in again")
	}
	if d, err := cache.RateLimit(ctx, s.d.Cache, "identity:mfa_user:"+st.UserID.String(), mfaRate); err == nil && !d.Allowed {
		return Session{}, apperr.RateLimited("too many codes; try again shortly").WithMeta("retry_after", int(d.RetryAfter.Seconds())+1)
	}
	var u userRow
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		u, err = s.st.userByID(ctx, tx, st.UserID)
		return err
	}); err != nil {
		return Session{}, apperr.UnauthorizedCode("mfa_challenge_expired", "the sign-in expired; sign in again")
	}
	if u.DisabledAt != nil {
		return Session{}, apperr.Forbidden("account_disabled", "this account is disabled")
	}
	if u.TOTPEnabledAt == nil {
		// two-step login was reset by an operator in between: a password sign-in again is the safe answer
		return Session{}, apperr.UnauthorizedCode("mfa_challenge_expired", "the sign-in expired; sign in again")
	}
	if err := s.checkAllowlisted(ctx, u); err != nil {
		return Session{}, err
	}
	method := methodTOTP
	if in.RecoveryCode != "" {
		method = methodRecoveryCode
	}
	if err := s.checkSecondFactor(ctx, u, in.Code, in.RecoveryCode); err != nil {
		if apperr.HasCode(err, "invalid_code") {
			s.logins.WithLabelValues("mfa_invalid").Inc()
		}
		return Session{}, err
	}
	_ = s.d.Cache.Del(ctx, key, key+":n")
	if method == methodRecoveryCode {
		_ = s.d.Audit.RecordStandalone(ctx, audit.Entry{Actor: audit.Actor{Type: audit.ActorUser, ID: u.ID.String(), Name: u.Name},
			Action: "identity.two_step.recovery_code_used", Resource: "identity.user", ResourceID: u.ID.String(),
			After: map[string]any{"recovery_codes_left": s.recoveryCodesLeft(ctx, u.ID)}})
	}
	return s.finishLogin(ctx, u, st.TenantSlug, "", true)
}

// verifySecondFactor checks a TOTP code (accepted once per step) or consumes a recovery code.
func (s *service) verifySecondFactor(ctx context.Context, u userRow, code, recovery string) error {
	now := s.d.Clock.Now()
	if recovery != "" {
		var used bool
		err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE identity.recovery_codes SET used_at=$3
				WHERE user_id=$1 AND code_hash=$2 AND used_at IS NULL`, u.ID, auth.HashRecoveryCode(u.ID.String(), recovery), now)
			used = err == nil && tag.RowsAffected() == 1
			return err
		})
		if err != nil {
			return err
		}
		if !used {
			return errCodeRefused()
		}
		return nil
	}
	secret, last, err := s.totpSecret(ctx, u.ID)
	if err != nil {
		return err
	}
	if secret == "" {
		return errCodeRefused()
	}
	step, ok := auth.VerifyTOTP(secret, code, now, last)
	if !ok {
		return errCodeRefused()
	}
	accepted := false
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		// compare-and-set: two concurrent sign-ins with the same code cannot both pass
		tag, err := tx.Exec(ctx, `UPDATE identity.users SET totp_last_step=$2 WHERE id=$1 AND totp_last_step < $2`, u.ID, step)
		accepted = err == nil && tag.RowsAffected() == 1
		return err
	})
	if err != nil {
		return err
	}
	if !accepted {
		return errCodeRefused()
	}
	return nil
}

// totpSecret opens the user's sealed secret ("" when none) and returns the last accepted step.
func (s *service) totpSecret(ctx context.Context, userID uuid.UUID) (string, int64, error) {
	var sealed string
	var last int64
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT totp_secret_sealed, totp_last_step FROM identity.users WHERE id=$1`, userID).Scan(&sealed, &last)
	}); err != nil {
		return "", 0, err
	}
	if sealed == "" {
		return "", last, nil
	}
	secret, err := s.d.Vault.OpenString(uuid.Nil, totpPurpose(userID), sealed)
	if err != nil {
		return "", 0, apperr.Unavailable("mfa_unavailable", "two-step login cannot be checked (vault key)").Wrap(err)
	}
	return secret, last, nil
}

func (s *service) recoveryCodesLeft(ctx context.Context, userID uuid.UUID) int {
	var n int
	_ = s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM identity.recovery_codes WHERE user_id=$1 AND used_at IS NULL`, userID).Scan(&n)
	})
	return n
}

// --- self-service set-up ------------------------------------------------------------------------------------------

// MFAStatus is GET /v1/identity/mfa.
type MFAStatus struct {
	TwoStepEnabled    bool       `json:"two_step_enabled"`
	EnabledAt         *time.Time `json:"enabled_at"`
	SetupPending      bool       `json:"setup_pending"`
	RecoveryCodesLeft int        `json:"recovery_codes_left"`
	// SessionMFA: the current session passed two-step login.
	SessionMFA bool `json:"session_mfa"`
	// Required: this account is a platform operator and OWLETLY_OPERATOR_MFA=required.
	Required bool `json:"required"`
}

// TOTPSetup is the answer of POST /v1/identity/mfa/totp/setup: shown once.
type TOTPSetup struct {
	Secret     string `json:"secret"`
	OTPAuthURL string `json:"otpauth_url"`
	Issuer     string `json:"issuer"`
	Account    string `json:"account"`
}

// TOTPEnabled is the answer of POST /v1/identity/mfa/totp/enable: recovery codes shown once and a two-step session.
type TOTPEnabled struct {
	RecoveryCodes []string `json:"recovery_codes"`
	Session       Session  `json:"session"`
}

// MFAPasswordInput carries the current password (re-authentication) and, where needed, a second factor.
type MFAPasswordInput struct {
	Password     string `json:"password"`
	Code         string `json:"code,omitempty"`
	RecoveryCode string `json:"recovery_code,omitempty"`
}

func (s *service) selfUser(ctx context.Context, p httpx.Principal) (userRow, error) {
	if p.IsAPIKey() || p.UserID == uuid.Nil {
		return userRow{}, apperr.Forbidden("api_key_not_allowed", "two-step login belongs to a person: sign in with your account")
	}
	return db.PlatformRead(ctx, s.d.DB, func(tx pgx.Tx) (userRow, error) { return s.st.userByID(ctx, tx, p.UserID) })
}

// reauth checks the current password again (rate limited like sign-in).
func (s *service) reauth(ctx context.Context, u userRow, password string) error {
	if password == "" {
		return apperr.Invalid("password required", apperr.Field("password", "required", "your current password"))
	}
	if d, err := cache.RateLimit(ctx, s.d.Cache, "identity:login:"+u.Email, loginRate); err == nil && !d.Allowed {
		return apperr.RateLimited("too many attempts; try again shortly").WithMeta("retry_after", int(d.RetryAfter.Seconds())+1)
	}
	if err := auth.VerifyPassword(password, u.PasswordHash); err != nil {
		return invalidCredentials()
	}
	return nil
}

// MFAStatusOf returns the caller's two-step login state.
func (s *service) MFAStatusOf(ctx context.Context, p httpx.Principal) (MFAStatus, error) {
	u, err := s.selfUser(ctx, p)
	if err != nil {
		return MFAStatus{}, err
	}
	var pending bool
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT totp_secret_sealed <> '' AND totp_enabled_at IS NULL FROM identity.users WHERE id=$1`, u.ID).Scan(&pending)
	}); err != nil {
		return MFAStatus{}, err
	}
	// required for operators (A-13) and for the owners of a workspace under the required policy (E4): the console then
	// offers no "Turn off"
	required := u.IsPlatformAdmin && s.d.Config.OperatorMFARequiredNow()
	if !required {
		if required, err = s.ownerTwoStepRequiredAnywhere(ctx, u.ID); err != nil {
			return MFAStatus{}, err
		}
	}
	return MFAStatus{TwoStepEnabled: u.TOTPEnabledAt != nil, EnabledAt: u.TOTPEnabledAt, SetupPending: pending,
		RecoveryCodesLeft: s.recoveryCodesLeft(ctx, u.ID), SessionMFA: p.MFA, Required: required}, nil
}

// SetupTOTP starts (or restarts) a set-up: a new secret, sealed and pending until EnableTOTP.
func (s *service) SetupTOTP(ctx context.Context, p httpx.Principal, in MFAPasswordInput) (TOTPSetup, error) {
	u, err := s.selfUser(ctx, p)
	if err != nil {
		return TOTPSetup{}, err
	}
	if err := s.reauth(ctx, u, in.Password); err != nil {
		return TOTPSetup{}, err
	}
	if u.TOTPEnabledAt != nil {
		return TOTPSetup{}, apperr.Conflict("two_step_already_enabled", "two-step login is already on; turn it off first to move it to another app")
	}
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		return TOTPSetup{}, apperr.Internal(err)
	}
	sealed, err := s.d.Vault.SealString(uuid.Nil, totpPurpose(u.ID), secret)
	if err != nil {
		return TOTPSetup{}, apperr.Internal(err)
	}
	now := s.d.Clock.Now()
	if err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE identity.users SET totp_secret_sealed=$2, totp_last_step=0, updated_at=$3
			WHERE id=$1 AND totp_enabled_at IS NULL`, u.ID, sealed, now)
		return err
	}); err != nil {
		return TOTPSetup{}, err
	}
	return TOTPSetup{Secret: secret, OTPAuthURL: auth.OTPAuthURL(totpIssuer, u.Email, secret), Issuer: totpIssuer, Account: u.Email}, nil
}

// EnableTOTP confirms a set-up with a code from the app: two-step login is on, recovery codes are issued.
func (s *service) EnableTOTP(ctx context.Context, p httpx.Principal, code string) (TOTPEnabled, error) {
	u, err := s.selfUser(ctx, p)
	if err != nil {
		return TOTPEnabled{}, err
	}
	if u.TOTPEnabledAt != nil {
		return TOTPEnabled{}, apperr.Conflict("two_step_already_enabled", "two-step login is already on")
	}
	secret, last, err := s.totpSecret(ctx, u.ID)
	if err != nil {
		return TOTPEnabled{}, err
	}
	if secret == "" {
		return TOTPEnabled{}, apperr.Conflict("two_step_not_set_up", "start with POST /v1/identity/mfa/totp/setup")
	}
	if d, err := cache.RateLimit(ctx, s.d.Cache, "identity:mfa_user:"+u.ID.String(), mfaRate); err == nil && !d.Allowed {
		return TOTPEnabled{}, apperr.RateLimited("too many codes; try again shortly").WithMeta("retry_after", int(d.RetryAfter.Seconds())+1)
	}
	now := s.d.Clock.Now()
	step, ok := auth.VerifyTOTP(secret, code, now, last)
	if !ok {
		return TOTPEnabled{}, errCodeRefused()
	}
	codes, err := auth.GenerateRecoveryCodes(auth.RecoveryCodeCount)
	if err != nil {
		return TOTPEnabled{}, apperr.Internal(err)
	}
	var mems []tenantMembership
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE identity.users SET totp_enabled_at=$2, totp_last_step=$3, updated_at=$2
			WHERE id=$1 AND totp_enabled_at IS NULL`, u.ID, now, step)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return apperr.Conflict("two_step_already_enabled", "two-step login is already on")
		}
		if err := replaceRecoveryCodes(ctx, tx, u.ID, codes, now); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.two_step.enabled", Resource: "identity.user",
			ResourceID: u.ID.String(), After: map[string]any{"method": methodTOTP, "recovery_codes": len(codes)}}); err != nil {
			return err
		}
		mems, err = s.st.membershipsOfUser(ctx, tx, u.ID)
		return err
	})
	if err != nil {
		return TOTPEnabled{}, err
	}
	s.forgetUserAll(ctx, u.ID)
	u.TOTPEnabledAt = &now
	sess, err := s.session(ctx, u, mems, p.TenantID, "", true)
	if err != nil {
		return TOTPEnabled{}, err
	}
	return TOTPEnabled{RecoveryCodes: codes, Session: sess}, nil
}

func replaceRecoveryCodes(ctx context.Context, tx pgx.Tx, userID uuid.UUID, codes []string, now time.Time) error {
	if _, err := tx.Exec(ctx, `DELETE FROM identity.recovery_codes WHERE user_id=$1`, userID); err != nil {
		return err
	}
	for _, c := range codes {
		if _, err := tx.Exec(ctx, `INSERT INTO identity.recovery_codes (id, user_id, code_hash, created_at) VALUES ($1,$2,$3,$4)`,
			ids.New(), userID, auth.HashRecoveryCode(userID.String(), c), now); err != nil {
			return err
		}
	}
	return nil
}

// DisableTOTP turns two-step login off (password + a second factor). Operators cannot while it is required.
func (s *service) DisableTOTP(ctx context.Context, p httpx.Principal, in MFAPasswordInput) error {
	u, err := s.selfUser(ctx, p)
	if err != nil {
		return err
	}
	if u.TOTPEnabledAt == nil {
		return apperr.Conflict("two_step_not_enabled", "two-step login is off")
	}
	if u.IsPlatformAdmin && s.d.Config.OperatorMFARequiredNow() {
		return apperr.Conflict("two_step_required", "operators keep two-step login; another operator can reset it (identity.reset_two_step)")
	}
	// E4: nor can the owner of a workspace whose policy requires it (twostep_policy.go)
	if required, err := s.ownerTwoStepRequiredAnywhere(ctx, u.ID); err != nil {
		return err
	} else if required {
		return apperr.Conflict("two_step_required", "two-step login is required for the owners of your workspace; the Owletly team can reset it after a lost phone")
	}
	if err := s.reauth(ctx, u, in.Password); err != nil {
		return err
	}
	if (strings.TrimSpace(in.Code) == "") == (strings.TrimSpace(in.RecoveryCode) == "") {
		return apperr.Invalid("one code required", apperr.Field("code", "required", "a code from your authenticator app, or a recovery code"))
	}
	if err := s.checkSecondFactor(ctx, u, strings.TrimSpace(in.Code), strings.TrimSpace(in.RecoveryCode)); err != nil {
		return err
	}
	return s.clearTwoStep(ctx, u.ID, "identity.two_step.disabled", nil)
}

// clearTwoStep removes the secret and every recovery code (self-service off, or an operator's reset).
func (s *service) clearTwoStep(ctx context.Context, userID uuid.UUID, action string, after map[string]any) error {
	now := s.d.Clock.Now()
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		// an operator's reset (lost phone) also lifts a lock on wrong codes (review 2026-12-08)
		if _, err := tx.Exec(ctx, `UPDATE identity.users SET totp_secret_sealed='', totp_enabled_at=NULL, totp_last_step=0, updated_at=$2,
			mfa_failures=0, mfa_failures_since=NULL, mfa_locked_until=NULL
			WHERE id=$1`, userID, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM identity.recovery_codes WHERE user_id=$1`, userID); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: action, Resource: "identity.user", ResourceID: userID.String(), After: after})
	})
	if err == nil {
		s.forgetUserAll(ctx, userID)
	}
	return err
}

// RegenerateRecoveryCodes replaces the recovery codes (needs a current TOTP code); the new ones are shown once.
func (s *service) RegenerateRecoveryCodes(ctx context.Context, p httpx.Principal, code string) ([]string, error) {
	u, err := s.selfUser(ctx, p)
	if err != nil {
		return nil, err
	}
	if u.TOTPEnabledAt == nil {
		return nil, apperr.Conflict("two_step_not_enabled", "two-step login is off")
	}
	if strings.TrimSpace(code) == "" {
		return nil, apperr.Invalid("code required", apperr.Field("code", "required", "a code from your authenticator app"))
	}
	if d, err := cache.RateLimit(ctx, s.d.Cache, "identity:mfa_user:"+u.ID.String(), mfaRate); err == nil && !d.Allowed {
		return nil, apperr.RateLimited("too many codes; try again shortly").WithMeta("retry_after", int(d.RetryAfter.Seconds())+1)
	}
	if err := s.checkSecondFactor(ctx, u, strings.TrimSpace(code), ""); err != nil {
		return nil, err
	}
	codes, err := auth.GenerateRecoveryCodes(auth.RecoveryCodeCount)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	now := s.d.Clock.Now()
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if err := replaceRecoveryCodes(ctx, tx, u.ID, codes, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.two_step.recovery_codes_regenerated", Resource: "identity.user",
			ResourceID: u.ID.String(), After: map[string]any{"recovery_codes": len(codes)}})
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// ChangePasswordInput is POST /v1/identity/auth/change-password.
type ChangePasswordInput struct {
	CurrentPassword string `json:"current_password" ts:"!"`
	NewPassword     string `json:"new_password" ts:"!"`
}

// ChangePassword replaces the caller's password (and clears a one-time password's change request).
func (s *service) ChangePassword(ctx context.Context, p httpx.Principal, in ChangePasswordInput) error {
	u, err := s.selfUser(ctx, p)
	if err != nil {
		return err
	}
	if err := s.reauth(ctx, u, in.CurrentPassword); err != nil {
		if apperr.From(err).Kind == apperr.KindInvalid {
			return apperr.Invalid("current password required", apperr.Field("current_password", "required", "your current password"))
		}
		return err
	}
	if err := s.checkPassword("new_password", in.NewPassword, s.settings(ctx, uuid.Nil).PasswordMinLength); err != nil {
		return err
	}
	if in.NewPassword == in.CurrentPassword {
		return apperr.Invalid("same password", apperr.Field("new_password", "unchanged", "choose a different password"))
	}
	hash, err := auth.HashPassword(in.NewPassword)
	if err != nil {
		return err
	}
	now := s.d.Clock.Now()
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if err := s.st.setPassword(ctx, tx, u.ID, hash, now, false); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.user.password_changed", Resource: "identity.user",
			ResourceID: u.ID.String(), After: map[string]any{"by": "self", "one_time_password_replaced": u.PasswordChangeRequired}})
	})
	if err == nil && u.PasswordChangeRequired {
		s.forgetUserAll(ctx, u.ID) // the cached "must change" state would otherwise block the account for up to 30 s
	}
	return err
}

// --- vault rotation (contracts.IdentitySealedSecrets) ------------------------------------------------------------

// RewrapSealed re-seals every two-step secret under the current vault key (connect.rewrap_secrets).
func (s *service) RewrapSealed(ctx context.Context) (int, error) {
	type row struct {
		id     uuid.UUID
		sealed string
	}
	var rows []row
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rs, err := tx.Query(ctx, `SELECT id, totp_secret_sealed FROM identity.users WHERE totp_secret_sealed <> ''`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r row
			if err := rs.Scan(&r.id, &r.sealed); err != nil {
				return err
			}
			rows = append(rows, r)
		}
		return rs.Err()
	}); err != nil {
		return 0, err
	}
	n := 0
	var firstErr error
	for _, r := range rows {
		if !s.d.Vault.NeedsRewrap(r.sealed) {
			continue
		}
		next, err := s.d.Vault.Rewrap(r.sealed)
		if err != nil {
			if firstErr == nil {
				firstErr = errors.New("identity: a two-step secret could not be opened with any vault key")
			}
			continue
		}
		if err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE identity.users SET totp_secret_sealed=$2 WHERE id=$1 AND totp_secret_sealed=$3`, r.id, next, r.sealed)
			return err
		}); err != nil {
			return n, err
		}
		n++
	}
	return n, firstErr
}
