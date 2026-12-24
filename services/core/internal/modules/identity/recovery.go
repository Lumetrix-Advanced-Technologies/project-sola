package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Email verification and self-service password reset (public beta, track E1 and E2; security.md §9 "Login").
//
//   - A self sign-up starts unverified: notify template email_verify carries a link with a 24-hour token; until
//     POST /public/v1/identity/auth/verify-email is called with it, the owner gets no console session (the sign-in
//     answers 403 email_unverified, the authenticator refuses a token issued before). Accounts the Owletly team or an
//     inviter made are verified at creation (store.insertUser). POST /auth/resend-verification sends a fresh link.
//   - POST /auth/forgot emails a 30-minute single-use link (template password_reset_request); POST /auth/reset with
//     its token sets the password, ends every other sign-in (users.sessions_not_before), clears a one-time
//     password's change request, confirms the address and emails password_changed.
//   - Nothing public says whether an address has an account: /forgot and /resend-verification answer 202 the same
//     way for every address, before any lookup — the lookup and the sending run in the background — and both are
//     limited to 3 an hour per address and per client address (429 with Retry-After), counted whether or not the
//     account exists. Tokens are random (256 bits) and only their SHA-256 digests are stored.
//   - The links carry a secret, which notify keeps in the stored copy of a queued message (contracts.Notifier has
//     no redacting path; the one that redacts, sendNow, is reachable only for contracts.Invitations). Reading
//     notify.messages needs database access, which already allows more; reported for notify to close.

const (
	emailVerifyTTL   = 24 * time.Hour
	passwordResetTTL = 30 * time.Minute
	// linkTokenBytes: 256 random bits, base64url (43 characters) in the link.
	linkTokenBytes = 32
	// Routes of the merchant console the links open (apps/console/src/app/router.tsx).
	consoleVerifyPath = "/verify"
	consoleResetPath  = "/reset"
	consoleLoginPath  = "/login"
)

// recoveryRate limits /forgot and /resend-verification per email address and per client address (on top of the
// per-IP limit every /public route has).
var recoveryRate = cache.Rate{Limit: 3, Per: time.Hour, Burst: 3}

// Problem codes of the public recovery endpoints.
const (
	codeEmailUnverified = "email_unverified"
	codeInvalidToken    = "invalid_token"
	codeSessionRevoked  = "session_revoked"
)

// errEmailUnverified refuses a console session for an owner whose address is not confirmed yet (the password was
// right, so naming the account reveals nothing new to the caller).
func errEmailUnverified(email string) error {
	return apperr.Forbidden(codeEmailUnverified, "confirm your email address first: open the link Owletly sent you, or ask for a new one").
		WithMeta("email", email)
}

func errInvalidLink() error {
	return apperr.UnauthorizedCode(codeInvalidToken, "this link is not valid any more: it was used, it expired, or a newer one replaced it")
}

// newLinkToken returns a fresh token and its stored digest.
func newLinkToken() (token, digest string, err error) {
	b := make([]byte, linkTokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", "", apperr.Internal(err)
	}
	token = base64.RawURLEncoding.EncodeToString(b)
	return token, hashLinkToken(token), nil
}

func hashLinkToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// validLinkToken is the shape of a token from a link (anything else is refused before the database is asked).
func validLinkToken(token string) bool {
	if len(token) < 40 || len(token) > 128 {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil
}

// consoleURL is the merchant console's origin the links open: notify's console_url setting when set, else derived
// from the public base URL the way notify derives it (https://pay.<domain> → https://app.<domain>), else the dev console.
func (s *service) consoleURL(ctx context.Context) string {
	var cfg struct {
		ConsoleURL string `json:"console_url"`
	}
	if err := s.d.Settings.Decode(ctx, uuid.Nil, "notify", &cfg); err == nil && strings.TrimSpace(cfg.ConsoleURL) != "" {
		return strings.TrimRight(strings.TrimSpace(cfg.ConsoleURL), "/")
	}
	return consoleOrigin(s.d.Config.PublicBaseURL)
}

// consoleOrigin derives the console's origin from the public base URL (notify's deriveHost rule for "app").
func consoleOrigin(publicBase string) string {
	const fallback = "http://localhost:5173"
	u, err := url.Parse(publicBase)
	if err != nil || u.Host == "" {
		return fallback
	}
	host := u.Hostname()
	if host == "localhost" || host == "127.0.0.1" || !strings.Contains(host, ".") {
		return fallback
	}
	parts := strings.SplitN(host, ".", 2)
	if parts[0] == "pay" || parts[0] == "api" || parts[0] == "app" || parts[0] == "ops" {
		host = "app." + parts[1]
	} else {
		host = "app." + host
	}
	if p := u.Port(); p != "" {
		host += ":" + p
	}
	return u.Scheme + "://" + host
}

func (s *service) consoleLink(ctx context.Context, path, token string) string {
	return s.consoleURL(ctx) + path + "?token=" + url.QueryEscape(token)
}

// --- background work --------------------------------------------------------------------------------------------

// spawn runs fn after the answer left, detached from the request (the caller must learn nothing from how long the
// work takes). Tests wait for it with WaitBackground.
func (s *service) spawn(ctx context.Context, what string, fn func(ctx context.Context) error) {
	ctx = context.WithoutCancel(ctx)
	s.bg.Add(1)
	go func() {
		defer s.bg.Done()
		if err := fn(ctx); err != nil {
			s.d.Log.Warn("identity: "+what, "err", err)
		}
	}()
}

// recoveryLimits consumes one token per address and one per client address; a refused request answers 429 with
// Retry-After. Both buckets are consumed whether or not the account exists.
func (s *service) recoveryLimits(ctx context.Context, scope, email string) error {
	keys := []string{"identity:" + scope + ":email:" + email}
	if ip := httpx.ClientIP(ctx); ip != "" {
		keys = append(keys, "identity:"+scope+":ip:"+ip)
	}
	var refused *cache.Decision
	for _, k := range keys {
		d, err := cache.RateLimit(ctx, s.d.Cache, k, recoveryRate)
		if err == nil && !d.Allowed && (refused == nil || d.RetryAfter > refused.RetryAfter) {
			d := d
			refused = &d
		}
	}
	if refused != nil {
		s.logins.WithLabelValues(scope + "_rate_limited").Inc()
		return apperr.RateLimited("too many requests for this address; try again later").
			WithMeta("retry_after", int(refused.RetryAfter.Seconds())+1)
	}
	return nil
}

// Accepted is the answer of /forgot and /resend-verification: the same for every address.
type Accepted struct {
	Accepted bool `json:"accepted"`
}

// EmailInput is POST /public/v1/identity/auth/forgot and /auth/resend-verification.
type EmailInput struct {
	Email string `json:"email"`
}

func (in *EmailInput) normalise() error {
	in.Email = normEmail(in.Email)
	if !validEmail(in.Email) {
		return apperr.Invalid("email required", apperr.Field("email", "invalid_email", "a valid email address is required"))
	}
	return nil
}

func (s *service) notifier() (contracts.Notifier, bool) {
	p, err := ports.Get[contracts.Notifier](s.d.Ports)
	return p, err == nil
}

// --- email verification (E1) ------------------------------------------------------------------------------------

// sendEmailVerification issues a link for u's address and emails it, in the background (sign-up, resend).
func (s *service) sendEmailVerification(ctx context.Context, u userRow) {
	s.spawn(ctx, "verification link not sent", func(ctx context.Context) error {
		token, digest, err := newLinkToken()
		if err != nil {
			return err
		}
		now := s.d.Clock.Now()
		if err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
			// a newer link replaces the older ones
			if _, err := tx.Exec(ctx, `UPDATE identity.email_verifications SET used_at=$2 WHERE user_id=$1 AND used_at IS NULL`, u.ID, now); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO identity.email_verifications (id, user_id, email, token_hash, created_at, expires_at)
				VALUES ($1,$2,$3,$4,$5,$6)`, ids.New(), u.ID, u.Email, digest, now, now.Add(emailVerifyTTL))
			return err
		}); err != nil {
			return err
		}
		n, ok := s.notifier()
		if !ok {
			s.d.Log.Warn("identity: no notifier: the verification link cannot be emailed", "user", u.ID)
			return nil
		}
		_, err = n.Notify(ctx, uuid.Nil, contracts.Notice{Template: "email_verify", Audience: contracts.NoticeEmail, Email: u.Email, Name: u.Name,
			Data: map[string]string{"action_url": s.consoleLink(ctx, consoleVerifyPath, token), "expires_hours": "24"}})
		return err
	})
}

// ResendVerification is POST /public/v1/identity/auth/resend-verification: 202 for every address; a link goes to an
// account that exists and is not confirmed yet.
func (s *service) ResendVerification(ctx context.Context, in EmailInput) (Accepted, error) {
	if err := in.normalise(); err != nil {
		return Accepted{}, err
	}
	if err := s.recoveryLimits(ctx, "resend_verification", in.Email); err != nil {
		return Accepted{}, err
	}
	s.spawn(ctx, "resend verification", func(ctx context.Context) error {
		u, err := s.userForRecovery(ctx, in.Email)
		if err != nil || u == nil || u.EmailVerifiedAt != nil {
			return err
		}
		s.sendEmailVerification(ctx, *u)
		return nil
	})
	return Accepted{Accepted: true}, nil
}

// userForRecovery finds an enabled account by address (nil when there is none, or it is disabled).
func (s *service) userForRecovery(ctx context.Context, email string) (*userRow, error) {
	var u userRow
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		u, err = s.st.userByEmail(ctx, tx, email)
		return err
	})
	if apperr.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if u.DisabledAt != nil {
		return nil, nil
	}
	return &u, nil
}

// VerifyEmailInput is POST /public/v1/identity/auth/verify-email.
type VerifyEmailInput struct {
	Token string `json:"token"`
}

// VerifiedEmail is its answer.
type VerifiedEmail struct {
	Verified bool   `json:"verified"`
	Email    string `json:"email"`
}

// VerifyEmail confirms the address a link was sent to: once, within 24 hours (401 invalid_token otherwise).
func (s *service) VerifyEmail(ctx context.Context, in VerifyEmailInput) (VerifiedEmail, error) {
	in.Token = strings.TrimSpace(in.Token)
	if !validLinkToken(in.Token) {
		return VerifiedEmail{}, errInvalidLink()
	}
	now := s.d.Clock.Now()
	var u userRow
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var userID uuid.UUID
		var email string
		err := tx.QueryRow(ctx, `UPDATE identity.email_verifications SET used_at=$2 WHERE token_hash=$1 AND used_at IS NULL AND expires_at > $2
			RETURNING user_id, email::text`, hashLinkToken(in.Token), now).Scan(&userID, &email)
		if errors.Is(err, pgx.ErrNoRows) {
			return errInvalidLink()
		}
		if err != nil {
			return err
		}
		if u, err = s.st.userByID(ctx, tx, userID); err != nil {
			return err
		}
		if !strings.EqualFold(u.Email, email) {
			return errInvalidLink() // the account's address changed since the link was sent
		}
		if u.EmailVerifiedAt != nil {
			return nil // confirmed already (an older link opened after a newer one): nothing to change
		}
		if _, err := tx.Exec(ctx, `UPDATE identity.users SET email_verified_at=$2, updated_at=$2 WHERE id=$1`, u.ID, now); err != nil {
			return err
		}
		u.EmailVerifiedAt = &now
		actor := audit.Actor{Type: audit.ActorUser, ID: u.ID.String(), Name: u.Name}
		return s.d.Audit.Record(audit.WithActor(ctx, actor), tx, audit.Entry{Action: "identity.email.verified", Resource: "identity.user",
			ResourceID: u.ID.String(), After: map[string]any{"email": u.Email, "verified_at": now.UTC()}})
	})
	if err != nil {
		return VerifiedEmail{}, err
	}
	s.forgetUserAll(ctx, u.ID) // a session refused as unverified works at once
	return VerifiedEmail{Verified: true, Email: u.Email}, nil
}

// verifyEmailByOperator is the ops action identity.verify_email: an operator vouches for u's address when the link
// never reached it (or support identified the person another way), with the same effects as the link — the stamp,
// the audit (naming the operator, from ctx), the open links retired, the cached principal state dropped. changed is
// false for an address confirmed already. The E2E suite, which has no mailbox, signs its workspaces up this way.
func (s *service) verifyEmailByOperator(ctx context.Context, u userRow, note string) (changed bool, err error) {
	if u.EmailVerifiedAt != nil {
		return false, nil
	}
	now := s.d.Clock.Now()
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE identity.users SET email_verified_at=$2, updated_at=$2 WHERE id=$1 AND email_verified_at IS NULL`, u.ID, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE identity.email_verifications SET used_at=$2 WHERE user_id=$1 AND used_at IS NULL`, u.ID, now); err != nil {
			return err
		}
		after := map[string]any{"email": u.Email, "verified_at": now.UTC(), "by": "operator"}
		if note = strings.TrimSpace(note); note != "" {
			after["note"] = note
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.email.verified", Resource: "identity.user",
			ResourceID: u.ID.String(), After: after})
	})
	if err != nil {
		return false, err
	}
	s.forgetUserAll(ctx, u.ID)
	return true, nil
}

// --- password reset (E2) ----------------------------------------------------------------------------------------

// ForgotPassword is POST /public/v1/identity/auth/forgot: 202 for every address; an enabled account is emailed a
// 30-minute link (the request is audited on the account).
func (s *service) ForgotPassword(ctx context.Context, in EmailInput) (Accepted, error) {
	if err := in.normalise(); err != nil {
		return Accepted{}, err
	}
	if err := s.recoveryLimits(ctx, "forgot", in.Email); err != nil {
		return Accepted{}, err
	}
	ip := httpx.ClientIP(ctx)
	s.spawn(ctx, "password reset link not sent", func(ctx context.Context) error {
		u, err := s.userForRecovery(ctx, in.Email)
		if err != nil || u == nil {
			return err
		}
		token, digest, err := newLinkToken()
		if err != nil {
			return err
		}
		now := s.d.Clock.Now()
		if err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE identity.password_resets SET used_at=$2 WHERE user_id=$1 AND used_at IS NULL`, u.ID, now); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO identity.password_resets (id, user_id, token_hash, requested_ip, created_at, expires_at)
				VALUES ($1,$2,$3,$4,$5,$6)`, ids.New(), u.ID, digest, ip, now, now.Add(passwordResetTTL)); err != nil {
				return err
			}
			return s.d.Audit.Record(audit.WithActor(ctx, audit.System("identity.password_reset")), tx, audit.Entry{Action: "identity.password.reset_requested",
				Resource: "identity.user", ResourceID: u.ID.String(), After: map[string]any{"ip": ip, "expires_at": now.Add(passwordResetTTL).UTC()}})
		}); err != nil {
			return err
		}
		n, ok := s.notifier()
		if !ok {
			s.d.Log.Warn("identity: no notifier: the password reset link cannot be emailed", "user", u.ID)
			return nil
		}
		_, err = n.Notify(ctx, uuid.Nil, contracts.Notice{Template: "password_reset_request", Audience: contracts.NoticeEmail, Email: u.Email,
			Name: u.Name, Data: map[string]string{"action_url": s.consoleLink(ctx, consoleResetPath, token), "expires_minutes": "30"}})
		return err
	})
	return Accepted{Accepted: true}, nil
}

// ResetPasswordInput is POST /public/v1/identity/auth/reset.
type ResetPasswordInput struct {
	Token    string `json:"token"`
	Password string `json:"password"`
}

// ResetPassword sets a new password with a link's token (once, within 30 minutes): every other sign-in ends, a
// one-time password's change request is cleared, the address counts as confirmed, the holder is emailed.
func (s *service) ResetPassword(ctx context.Context, in ResetPasswordInput) error {
	in.Token = strings.TrimSpace(in.Token)
	if !validLinkToken(in.Token) {
		return errInvalidLink()
	}
	if err := s.checkPassword("password", in.Password, s.settings(ctx, uuid.Nil).PasswordMinLength); err != nil {
		return err
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		return err
	}
	now := s.d.Clock.Now()
	var u userRow
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var userID uuid.UUID
		err := tx.QueryRow(ctx, `UPDATE identity.password_resets SET used_at=$2 WHERE token_hash=$1 AND used_at IS NULL AND expires_at > $2
			RETURNING user_id`, hashLinkToken(in.Token), now).Scan(&userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return errInvalidLink()
		}
		if err != nil {
			return err
		}
		if u, err = s.st.userByID(ctx, tx, userID); err != nil {
			return err
		}
		if u.DisabledAt != nil {
			return apperr.Forbidden("account_disabled", "this account is disabled")
		}
		// tokens are issued to the second: every token issued before this second is refused from now on
		if _, err := tx.Exec(ctx, `UPDATE identity.users SET password_hash=$2, password_change_required=false, sessions_not_before=$3,
				email_verified_at=coalesce(email_verified_at, $3), password_failures=0, password_failures_since=NULL, password_locked_until=NULL,
				updated_at=$3 WHERE id=$1`, u.ID, hash, now.Truncate(time.Second)); err != nil {
			return err
		}
		actor := audit.Actor{Type: audit.ActorUser, ID: u.ID.String(), Name: u.Name}
		return s.d.Audit.Record(audit.WithActor(ctx, actor), tx, audit.Entry{Action: "identity.password.reset_self", Resource: "identity.user",
			ResourceID: u.ID.String(), After: map[string]any{"by": "email_link", "sessions_ended": true,
				"one_time_password_replaced": u.PasswordChangeRequired, "email_confirmed": u.EmailVerifiedAt == nil}})
	})
	if err != nil {
		return err
	}
	s.forgetUserAll(ctx, u.ID) // cached principal states would keep old sessions alive for up to 30 s
	s.logins.WithLabelValues("password_reset").Inc()
	if n, ok := s.notifier(); ok {
		if _, err := n.Notify(ctx, uuid.Nil, contracts.Notice{Template: "password_changed", Audience: contracts.NoticeEmail, Email: u.Email, Name: u.Name,
			DedupeKey: "identity.password_changed:" + u.ID.String() + ":" + now.UTC().Format(time.RFC3339),
			Data:      map[string]string{"when": now.UTC().Format("2006-01-02 15:04") + " UTC"}}); err != nil {
			s.d.Log.Warn("identity: account holder not told of the password change", "user", u.ID, "code", apperr.From(err).Code)
		}
	}
	return nil
}

// bgWaiter is the background work of the recovery endpoints (tests wait for it).
type bgWaiter = sync.WaitGroup
