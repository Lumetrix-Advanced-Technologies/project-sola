package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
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
	MFAToken     string `json:"mfa_token"`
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
	if err := s.verifySecondFactor(ctx, u, in.Code, in.RecoveryCode); err != nil {
		s.logins.WithLabelValues("mfa_invalid").Inc()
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
	var u userRow
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		u, err = s.st.userByID(ctx, tx, p.UserID)
		return err
	})
	return u, err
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
	return MFAStatus{TwoStepEnabled: u.TOTPEnabledAt != nil, EnabledAt: u.TOTPEnabledAt, SetupPending: pending,
		RecoveryCodesLeft: s.recoveryCodesLeft(ctx, u.ID), SessionMFA: p.MFA,
		Required: u.IsPlatformAdmin && s.d.Config.OperatorMFARequiredNow()}, nil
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
	if err := s.reauth(ctx, u, in.Password); err != nil {
		return err
	}
	if (strings.TrimSpace(in.Code) == "") == (strings.TrimSpace(in.RecoveryCode) == "") {
		return apperr.Invalid("one code required", apperr.Field("code", "required", "a code from your authenticator app, or a recovery code"))
	}
	if err := s.verifySecondFactor(ctx, u, strings.TrimSpace(in.Code), strings.TrimSpace(in.RecoveryCode)); err != nil {
		return err
	}
	return s.clearTwoStep(ctx, u.ID, "identity.two_step.disabled", nil)
}

// clearTwoStep removes the secret and every recovery code (self-service off, or an operator's reset).
func (s *service) clearTwoStep(ctx context.Context, userID uuid.UUID, action string, after map[string]any) error {
	now := s.d.Clock.Now()
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE identity.users SET totp_secret_sealed='', totp_enabled_at=NULL, totp_last_step=0, updated_at=$2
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
	if err := s.verifySecondFactor(ctx, u, strings.TrimSpace(code), ""); err != nil {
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
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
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
	return s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if err := s.st.setPassword(ctx, tx, u.ID, hash, now, false); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.user.password_changed", Resource: "identity.user",
			ResourceID: u.ID.String(), After: map[string]any{"by": "self"}})
	})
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
