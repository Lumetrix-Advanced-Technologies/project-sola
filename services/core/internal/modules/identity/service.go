package identity

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

// service implements identity's use-cases.
type service struct {
	d      *module.Deps
	st     store
	rbac   *rbac.Map
	logins *prometheus.CounterVec
	// cimdHTTP fetches OAuth client metadata documents (nil = the SSRF-guarded client; tests replace it)
	cimdHTTP *http.Client
	// bg is the work the public recovery endpoints finish after answering (recovery.go)
	bg bgWaiter
	// purge is the owner connection a workspace closure's purge runs on (close.go)
	purge *purgeConn
}

// loginRate limits login attempts per email address (on top of the per-IP
// limit every /public route has).
var loginRate = cache.Rate{Limit: 10, Per: time.Minute, Burst: 10}

func (s *service) settings(ctx context.Context, tenantID uuid.UUID) Settings {
	var st Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &st); err != nil {
		s.d.Log.Error("identity: settings", "err", err)
	}
	if st.SessionTTLHours <= 0 {
		st.SessionTTLHours = 12
	}
	if st.PasswordMinLength <= 0 {
		st.PasswordMinLength = 10
	}
	return st
}

func (s *service) checkPassword(field, pw string, minLen int) error {
	if len(pw) < minLen {
		return apperr.Invalid("password too short", apperr.Field(field, "too_short", fmt.Sprintf("at least %d characters", minLen)))
	}
	if len(pw) > 256 {
		return apperr.Invalid("password too long", apperr.Field(field, "too_long", "at most 256 characters"))
	}
	return nil
}

// --- login / signup / switch -------------------------------------------------------

// LoginInput is POST /public/v1/identity/auth/login.
type LoginInput struct {
	Email      string `json:"email" ts:"!"`
	Password   string `json:"password" ts:"!"`
	TenantSlug string `json:"tenant_slug,omitempty"`

	verified userRow // set by passwordStep
	newHash  string  // a rehash of the password (stored at the end of the sign-in)
}

// LoginStep is POST /public/v1/identity/auth/login: the password, then either a session or — for an account with
// two-step login — an MFAChallenge (no session yet; POST /public/v1/identity/auth/mfa completes the sign-in).
func (s *service) LoginStep(ctx context.Context, in LoginInput) (Session, *MFAChallenge, error) {
	if err := s.passwordStep(ctx, &in); err != nil {
		return Session{}, nil, err
	}
	u := in.verified
	if u.TOTPEnabledAt != nil {
		// too many wrong codes (review 2026-12-08): no new challenge while two-step sign-in is locked
		if err := s.refuseIfTwoStepLocked(ctx, u.ID); err != nil {
			return Session{}, nil, err
		}
		ch, err := s.newChallenge(ctx, u, in.TenantSlug)
		if err != nil {
			return Session{}, nil, err
		}
		s.logins.WithLabelValues("mfa_challenge").Inc()
		return Session{}, &ch, nil
	}
	sess, err := s.finishLogin(ctx, u, in.TenantSlug, in.newHash, false)
	return sess, nil, err
}

// passwordStep verifies email and password (rate limited, constant-ish timing), the account state and the access
// allow-list, and leaves the user in in.verified.
func (s *service) passwordStep(ctx context.Context, in *LoginInput) error {
	email := normEmail(in.Email)
	if email == "" || in.Password == "" {
		return apperr.Invalid("email and password are required",
			apperr.Field("email", "required", "required"), apperr.Field("password", "required", "required"))
	}
	if d, err := cache.RateLimit(ctx, s.d.Cache, "identity:login:"+email, loginRate); err == nil && !d.Allowed {
		s.logins.WithLabelValues("rate_limited").Inc()
		return apperr.RateLimited("too many login attempts; try again shortly").
			WithMeta("retry_after", int(d.RetryAfter.Seconds())+1)
	}
	var u userRow
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		u, err = s.st.userByEmail(ctx, tx, email)
		return err
	})
	if apperr.IsNotFound(err) {
		auth.VerifyDummy(in.Password) // equalise timing
		s.logins.WithLabelValues("invalid").Inc()
		return invalidCredentials()
	}
	if err != nil {
		return err
	}
	// too many wrong passwords (beta E6, lockout.go): refused before the password is looked at, nothing counts meanwhile
	if now := s.d.Clock.Now(); passwordLocked(u, now) {
		s.logins.WithLabelValues("password_locked_out").Inc()
		return errAccountLocked(*u.PasswordLockedUntil, now)
	}
	if err := auth.VerifyPassword(in.Password, u.PasswordHash); err != nil {
		s.logins.WithLabelValues("invalid").Inc()
		if ferr := s.recordPasswordFailure(ctx, u); ferr != nil {
			s.d.Log.Error("identity: wrong password not counted", "user", u.ID, "err", ferr)
		}
		return invalidCredentials()
	}
	s.clearPasswordFailures(ctx, u)
	if u.DisabledAt != nil {
		s.logins.WithLabelValues("disabled").Inc()
		return apperr.Forbidden("account_disabled", "this account is disabled")
	}
	if err := s.checkAllowlisted(ctx, u); err != nil {
		s.logins.WithLabelValues("not_allowlisted").Inc()
		return err
	}
	if auth.NeedsRehash(u.PasswordHash) {
		in.newHash, _ = auth.HashPassword(in.Password)
	}
	in.verified = u
	return nil
}

// finishLogin records the sign-in and issues the session (mfa: the second step passed).
func (s *service) finishLogin(ctx context.Context, u userRow, tenantSlug, newHash string, mfa bool) (Session, error) {
	var mems []tenantMembership
	now := s.d.Clock.Now()
	err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if err := s.st.touchLogin(ctx, tx, u.ID, now, newHash); err != nil {
			return err
		}
		var err error
		mems, err = s.st.membershipsOfUser(ctx, tx, u.ID)
		return err
	})
	if err != nil {
		return Session{}, err
	}
	u.LastLoginAt = &now
	sess, err := s.session(ctx, u, mems, uuid.Nil, strings.ToLower(strings.TrimSpace(tenantSlug)), mfa)
	if err != nil {
		result := "no_workspace"
		if apperr.HasCode(err, codeTenantSuspended) {
			result = codeTenantSuspended
		}
		s.logins.WithLabelValues(result).Inc()
		return Session{}, err
	}
	s.logins.WithLabelValues("ok").Inc()
	return sess, nil
}

// session picks the workspace (by id or slug, else the oldest usable
// membership; platform admins may have none) and issues a token.
func (s *service) session(ctx context.Context, u userRow, mems []tenantMembership, wantID uuid.UUID, wantSlug string, mfa bool) (Session, error) {
	usable, suspended := workspacesOf(mems)
	var chosen *TenantView
	switch {
	case wantID != uuid.Nil || wantSlug != "":
		for i := range usable {
			if usable[i].ID == wantID || (wantSlug != "" && usable[i].Slug == wantSlug) {
				chosen = &usable[i]
				break
			}
		}
		if chosen == nil {
			if err := s.suspendedOwner(ctx, mems, wantID, wantSlug); err != nil {
				return Session{}, err
			}
			if !u.IsPlatformAdmin {
				return Session{}, apperr.Forbidden("not_a_member", "you are not a member of that workspace")
			}
			if !mfa && s.d.Config.OperatorMFARequiredNow() {
				return Session{}, apperr.Forbidden("mfa_required", "entering another workspace as an operator needs a session that passed two-step login")
			}
			// Platform admins may enter any active workspace (support access) as admin.
			t, err := s.findTenant(ctx, wantID, wantSlug)
			if err != nil {
				return Session{}, err
			}
			chosen = &TenantView{ID: t.ID, Slug: t.Slug, Name: t.Name, Roles: []string{rbac.Admin}}
		}
	case len(usable) > 0:
		chosen = &usable[0]
	case !u.IsPlatformAdmin:
		if err := s.suspendedOwner(ctx, mems, uuid.Nil, ""); err != nil {
			return Session{}, err
		}
		return Session{}, apperr.Forbidden("no_workspace", "this account is not a member of any active workspace")
	}
	tenantID := uuid.Nil
	var roles []string
	if chosen != nil {
		tenantID, roles = chosen.ID, chosen.Roles
	}
	// beta E1: an owner whose address is not confirmed yet gets no console session (the authenticator refuses one
	// issued before too); staff and operators are never unverified (insertUser), API keys and shopper pages unaffected
	if u.EmailVerifiedAt == nil && slices.Contains(roles, rbac.Owner) {
		s.logins.WithLabelValues("email_unverified").Inc()
		return Session{}, errEmailUnverified(u.Email)
	}
	// beta E4: an owner without two-step login signing in under a required policy starts the 7-day grace
	s.noteOwnerTwoStep(ctx, u, mems, tenantID)
	st := s.settings(ctx, tenantID)
	tok, exp, err := s.d.Platform.Tokens.Issue(auth.TokenInput{UserID: u.ID, TenantID: tenantID, Roles: roles,
		PlatformAdmin: u.IsPlatformAdmin, Name: u.Name, TTL: time.Duration(st.SessionTTLHours) * time.Hour, MFA: mfa})
	if err != nil {
		return Session{}, err
	}
	if roles == nil {
		roles = []string{}
	}
	return Session{AccessToken: tok, TokenType: "Bearer", ExpiresAt: exp, User: u.view(), Tenant: chosen, Roles: roles, Tenants: usable,
		SuspendedWorkspaces: suspended, MFA: mfa}, nil
}

// codeTenantSuspended is the platform guard's problem code for a suspended workspace (tenancy.Check).
const codeTenantSuspended = "tenant_" + tenancy.StatusSuspended

// suspendedOwner answers the owner of a suspended workspace, who gets no session for it (the platform guard refuses
// every /v1 route of a suspended workspace, billing's included), with 403 tenant_suspended naming the workspace and,
// when billing suspended it for non-payment, where to pay (BUG-0438): the link of billing's suspension notice
// (contracts.SuspendedPayLink) in pay_url, never a token. Only the owner pays Owletly (billing.manage), so other members
// keep no_workspace / not_a_member. nil when the person owns no suspended workspace matching wantID / wantSlug (none
// given: any). An owner who also has an active workspace signs in to that one; the session and GET /me list the
// suspended ones (suspended_workspaces), and the console's switch to one of them lands here.
//
// With none given (a sign-in without tenant_slug, by an owner whose workspaces are all suspended) it names the oldest
// one billing can link a payment for, else the oldest (BUG-0987: an operator's suspension of the oldest hid a newer
// one's pay link). Every refusal also lists all the owner's suspended workspaces (suspended_workspaces, as the session
// and GET /me list them), so a sign-in by tenant_slug can reach each of them.
func (s *service) suspendedOwner(ctx context.Context, mems []tenantMembership, wantID uuid.UUID, wantSlug string) error {
	var owned []tenantMembership
	_, all := workspacesOf(mems)
	for _, m := range mems {
		if !m.ownedSuspended() {
			continue
		}
		if (wantID != uuid.Nil || wantSlug != "") && m.TenantID != wantID && (wantSlug == "" || m.Slug != wantSlug) {
			continue
		}
		owned = append(owned, m)
	}
	if len(owned) == 0 {
		return nil
	}
	if wantID != uuid.Nil || wantSlug != "" {
		owned = owned[:1]
	}
	for _, m := range owned {
		if pay, ok := s.suspendedPayment(ctx, m.TenantID); ok {
			return suspendedErr(m, &pay, all)
		}
	}
	return suspendedErr(owned[0], nil, all)
}

// suspendedErr is the 403 tenant_suspended for the owner of m: where to pay when billing linked a payment (pay), else
// "contact Owletly support"; all are the owner's suspended workspaces.
func suspendedErr(m tenantMembership, pay *contracts.SuspendedPayment, all []TenantView) error {
	e := apperr.Forbidden(codeTenantSuspended, fmt.Sprintf("workspace %s is suspended; contact Owletly support", m.Name)).
		WithMeta("workspace", m.Slug).WithMeta("suspended_workspaces", all)
	if pay == nil {
		return e
	}
	e = e.WithMessage("workspace %s is suspended for an unpaid Owletly invoice; paying it reactivates the workspace", m.Name).
		WithMeta("pay_url", pay.URL).WithMeta("pay_via", pay.Via)
	if pay.InvoiceNumber != "" {
		e = e.WithMeta("invoice_number", pay.InvoiceNumber)
	}
	if pay.Amount != nil {
		e = e.WithMeta("amount", *pay.Amount)
	}
	return e
}

// suspendedPayment asks billing (optional, resolved lazily) how the owner pays what a billing suspension is for.
func (s *service) suspendedPayment(ctx context.Context, tenantID uuid.UUID) (contracts.SuspendedPayment, bool) {
	b, err := ports.Get[contracts.Billing](s.d.Ports)
	if err != nil {
		return contracts.SuspendedPayment{}, false
	}
	pl, ok := b.(contracts.SuspendedPayLink)
	if !ok {
		return contracts.SuspendedPayment{}, false
	}
	pay, ok, err := pl.SuspendedPayment(ctx, tenantID)
	if err != nil {
		s.d.Log.Warn("identity: how to pay for a suspended workspace is unavailable", "tenant", tenantID, "err", err)
		return contracts.SuspendedPayment{}, false
	}
	return pay, ok && pay.URL != ""
}

func (s *service) findTenant(ctx context.Context, id uuid.UUID, slug string) (tenancy.Tenant, error) {
	var t tenancy.Tenant
	var err error
	if id != uuid.Nil {
		t, err = s.d.Platform.Tenancy.GetTenant(ctx, id)
	} else {
		t, err = s.d.Platform.Tenancy.TenantBySlug(ctx, slug)
	}
	if err != nil {
		return t, err
	}
	if t.Status != tenancy.StatusActive {
		// named, as suspendedOwner's refusals are: only the platform guard (tenancy.Check) refuses without a workspace,
		// which the console reads as "this session's own workspace was suspended" (BUG-0988)
		return t, apperr.Forbidden("tenant_"+t.Status, "workspace is "+t.Status).WithMeta("workspace", t.Slug)
	}
	return t, nil
}

// SwitchInput is POST /v1/identity/auth/switch-tenant.
type SwitchInput struct {
	TenantID   *uuid.UUID `json:"tenant_id,omitempty"`
	TenantSlug string     `json:"tenant_slug,omitempty"`
}

func (s *service) SwitchTenant(ctx context.Context, p httpx.Principal, in SwitchInput) (Session, error) {
	if p.IsAPIKey() {
		return Session{}, apperr.Forbidden("api_key_not_allowed", "API keys are bound to one workspace")
	}
	want := uuid.Nil
	if in.TenantID != nil {
		want = *in.TenantID
	}
	slug := strings.ToLower(strings.TrimSpace(in.TenantSlug))
	if want == uuid.Nil && slug == "" {
		return Session{}, apperr.Invalid("tenant required", apperr.Field("tenant_id", "required", "tenant_id or tenant_slug"))
	}
	var u userRow
	var mems []tenantMembership
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		if u, err = s.st.userByID(ctx, tx, p.UserID); err != nil {
			return err
		}
		mems, err = s.st.membershipsOfUser(ctx, tx, u.ID)
		return err
	})
	if err != nil {
		return Session{}, err
	}
	if u.DisabledAt != nil {
		return Session{}, apperr.Forbidden("account_disabled", "this account is disabled")
	}
	if err := s.checkAllowlisted(ctx, u); err != nil {
		return Session{}, err
	}
	return s.session(ctx, u, mems, want, slug, p.MFA) // the new token keeps the two-step state of the current one
}

// SignupInput is POST /public/v1/identity/auth/signup.
type SignupInput struct {
	TenantName string `json:"tenant_name" ts:"!"`
	Slug       string `json:"slug" ts:"!"`
	Email      string `json:"email" ts:"!"`
	Password   string `json:"password" ts:"!"`
	Name       string `json:"name" ts:"!"`
	// Country is the workspace's ISO 3166-1 alpha-2 country (optional, default BD). It selects the country pack
	// (ADR-0019), which sets the workspace currency, time zone and locale and its payment rails (ADR-0021). Sign-up is
	// open to the countries of identity setting signup_countries only (D-1691; 403 signup_country_closed otherwise).
	Country string `json:"country,omitempty"`
	// AcceptedTermsVersion is the version of the terms of service and privacy policy the owner ticked (the console
	// shows it next to the checkbox; GET /public/v1/identity/signup says which). Required, and equal to the version in
	// force, while identity setting current_terms_version is set; stored on the membership and audited (E3).
	AcceptedTermsVersion string `json:"accepted_terms_version,omitempty"`
}

// SignupResult is what a sign-up did: a session (201), or — while the console access list is on (A-14) — nothing but
// a row on the waiting list for the operators (202; signup.go).
type SignupResult struct {
	Session    Session
	Waitlisted bool
}

// SignupAccepted is the 202 answer of a sign-up that joined the waiting list.
type SignupAccepted struct {
	Accepted   bool   `json:"accepted"`
	Waitlisted bool   `json:"waitlisted"`
	Reason     string `json:"reason"` // access_allowlist
}

func (s *service) Signup(ctx context.Context, in SignupInput) (SignupResult, error) {
	st := s.settings(ctx, uuid.Nil)
	if !st.AllowSelfSignup {
		return SignupResult{}, apperr.Forbidden("signup_disabled", "self sign-up is disabled; ask Owletly to create your workspace")
	}
	in.Email = normEmail(in.Email)
	in.Name = strings.TrimSpace(in.Name)
	in.TenantName = strings.TrimSpace(in.TenantName)
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	in.AcceptedTermsVersion = strings.TrimSpace(in.AcceptedTermsVersion)
	termsVersion := strings.TrimSpace(st.CurrentTermsVersion)
	var fes []apperr.FieldError
	if !validEmail(in.Email) {
		fes = append(fes, apperr.Field("email", "invalid_email", "a valid email address is required"))
	}
	if in.Name == "" || len(in.Name) > 200 {
		fes = append(fes, apperr.Field("name", "required", "your name is required"))
	}
	if in.TenantName == "" || len(in.TenantName) > 200 {
		fes = append(fes, apperr.Field("tenant_name", "required", "business name is required"))
	}
	if !tenancy.ValidSlug(in.Slug) {
		fes = append(fes, apperr.Field("slug", "invalid_slug", "2-63 lowercase letters, digits or dashes"))
	}
	if err := s.checkPassword("password", in.Password, st.PasswordMinLength); err != nil {
		fes = append(fes, apperr.From(err).Fields...)
	}
	country, err := countrypack.Normalize(in.Country)
	if err != nil {
		fes = append(fes, apperr.From(err).Fields...)
	}
	fes = append(fes, checkTermsVersion(in.AcceptedTermsVersion, termsVersion)...)
	if len(fes) > 0 {
		e := apperr.Invalid("invalid sign-up", fes...)
		if termsVersion != "" {
			e = e.WithMeta("current_terms_version", termsVersion) // the console reloads the terms on "outdated"
		}
		return SignupResult{}, e
	}
	// D-1691: the beta is open to Bangladesh and Australia; the console offers the waiting list to everyone else
	if !countryOpen(st, country) {
		s.logins.WithLabelValues("signup_country_closed").Inc()
		return SignupResult{}, errSignupCountryClosed(st, country)
	}
	// A-14 stays the master switch: while the access list is on nothing is created; the address goes to the waiting
	// list for the operators, and the answer is the same whether or not an account exists (no lookup happens here)
	if s.allowlistOn(ctx) {
		s.logins.WithLabelValues("signup_waitlisted").Inc()
		s.waitlistInBackground(ctx, WaitlistEntry{Email: in.Email, Country: country, Reason: waitlistAccessAllowlist, TenantName: in.TenantName, Name: in.Name})
		return SignupResult{Waitlisted: true}, nil
	}
	pack := countrypack.For(country)
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		return SignupResult{}, err
	}
	now := s.d.Clock.Now()
	u := userRow{ID: ids.New(), Email: in.Email, Name: in.Name, PasswordHash: hash, CreatedAt: now}
	// beta E1: the owner confirms the address with an emailed link before the first console session. A build without
	// a notifications module (module tests, a reduced build) cannot send the link, so there the account counts as
	// verified at once, as every account did before; production always has notify.
	_, canEmail := s.notifier()
	if !canEmail {
		u.EmailVerifiedAt = &now
	}
	var t tenancy.Tenant
	var existing *userRow // the address has an account already: nothing is created, the holder is told (signup.go)
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		// the slug is checked before the address so that a taken slug answers the same whether or not the address has
		// an account (workspace slugs are public: a shop's address is in its links)
		if taken, err := s.st.tenantSlugTaken(ctx, tx, in.Slug); err != nil {
			return err
		} else if taken {
			return apperr.Conflict("slug_taken", fmt.Sprintf("tenant slug %q is taken", in.Slug))
		}
		if u, err := s.st.userByEmail(ctx, tx, in.Email); err == nil {
			if !canEmail { // a build without email cannot tell the holder, so it tells the caller (dev and tests only)
				return apperr.Conflict("email_taken", "an account with this email exists; log in instead")
			}
			existing = &u
			return errSignupAddressInUse
		} else if !apperr.IsNotFound(err) {
			return err
		}
		var err error
		t, err = s.d.Platform.Tenancy.CreateTenantTx(ctx, tx, tenancy.NewTenant{Slug: in.Slug, Name: in.TenantName,
			Country: pack.Country, Currency: pack.Currency, Timezone: pack.Timezone, Locale: pack.Locale})
		if err != nil {
			return err
		}
		if err := s.st.insertUser(ctx, tx, u); err != nil {
			return err
		}
		if _, err := s.st.insertMembership(ctx, tx, ids.New(), t.ID, u.ID, []string{rbac.Owner}, now); err != nil {
			return err
		}
		actor := audit.Actor{Type: audit.ActorUser, ID: u.ID.String(), Name: u.Name}
		if in.AcceptedTermsVersion != "" { // the terms bind the workspace: kept on the owner's membership (E3)
			if _, err := s.st.acceptTerms(ctx, tx, t.ID, u.ID, in.AcceptedTermsVersion, now); err != nil {
				return err
			}
			if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &t.ID, Actor: actor, Action: "identity.terms.accepted", Resource: "identity.membership",
				ResourceID: u.ID.String(), After: map[string]any{"version": in.AcceptedTermsVersion, "accepted_at": now.UTC(), "by": "signup"}}); err != nil {
				return err
			}
		}
		c := Company{TenantID: t.ID, Name: t.Name, LegalName: t.Name, Country: t.Country, Currency: t.Currency,
			FiscalYearStartMonth: 7, Timezone: t.Timezone}
		if err := s.st.insertCompanyIfMissing(ctx, tx, ids.New(), c, now); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &t.ID, Actor: actor, Action: "identity.tenant.signed_up",
			Resource: "platform.tenant", ResourceID: t.ID.String(), After: map[string]any{"slug": t.Slug, "name": t.Name, "owner": u.Email,
				"country": t.Country, "accepted_terms_version": in.AcceptedTermsVersion}}); err != nil {
			return err
		}
		return s.publishAll(ctx, tx,
			mustEvent(t.ID, EventTenantCreated, t.ID.String(), tenantCreatedData(t)),
			mustEvent(t.ID, EventUserCreated, u.ID.String(), userCreatedData(u)),
			mustEvent(t.ID, EventMembershipCreated, u.ID.String(), map[string]any{"user_id": u.ID, "roles": []string{rbac.Owner}}),
		)
	})
	if errors.Is(err, errSignupAddressInUse) {
		// the same 201 as a new account gets (no token, "check your inbox"), so the answer never says whether an
		// address has an account; the holder learns of the attempt by email (signup.go)
		s.logins.WithLabelValues("signup_address_in_use").Inc()
		s.notifyExistingAccount(ctx, *existing)
		return SignupResult{Session: signupPendingSession(u, TenantView{ID: ids.New(), Slug: in.Slug, Name: in.TenantName})}, nil
	}
	if err != nil {
		return SignupResult{}, err
	}
	if u.EmailVerifiedAt != nil {
		mems := []tenantMembership{{TenantID: t.ID, Slug: t.Slug, Name: t.Name, TenantStatus: t.Status, Roles: []string{rbac.Owner}, CreatedAt: now,
			AcceptedTermsVersion: in.AcceptedTermsVersion}}
		sess, err := s.session(ctx, u, mems, t.ID, "", false)
		return SignupResult{Session: sess}, err
	}
	// the address must be confirmed before the owner's first console session (E1): the link goes out in the
	// background, the answer carries the new workspace and user (email_verified false) and no token
	s.sendEmailVerification(ctx, u)
	return SignupResult{Session: signupPendingSession(u, TenantView{ID: t.ID, Slug: t.Slug, Name: t.Name})}, nil
}

// signupPendingSession is the answer of a sign-up whose address is not confirmed yet: the workspace and the owner as
// asked for, email_verified false and no token. An address that has an account already gets the same answer with
// fresh ids nothing was created under (signup.go), so the two cannot be told apart.
func signupPendingSession(u userRow, t TenantView) Session {
	t.Roles = []string{rbac.Owner}
	return Session{TokenType: "Bearer", User: u.view(), Tenant: &t,
		Roles: []string{rbac.Owner}, Tenants: []TenantView{}, SuspendedWorkspaces: []TenantView{}, EmailVerificationRequired: true}
}

func tenantCreatedData(t tenancy.Tenant) map[string]any {
	return map[string]any{"tenant_id": t.ID, "slug": t.Slug, "name": t.Name, "country": t.Country,
		"currency": t.Currency, "timezone": t.Timezone}
}

// userCreatedData is the identity.user.created payload: the id only (event-catalog §2 rule 5, D-063: no PII in events;
// BUG-0422). A consumer that needs the person's email or name reads them through a port.
func userCreatedData(u userRow) map[string]any { return map[string]any{"user_id": u.ID} }

func mustEvent(tenantID uuid.UUID, typ, subject string, data any) events.Event {
	return events.MustNew(tenantID, typ, subject, data)
}

func (s *service) publishAll(ctx context.Context, tx pgx.Tx, evs ...events.Event) error {
	for _, e := range evs {
		if err := s.d.Bus.PublishTx(ctx, tx, e); err != nil {
			return err
		}
	}
	return nil
}

// --- me ----------------------------------------------------------------------------

// ModuleView is a module as seen by the console (enablement per workspace).
type ModuleView struct {
	ID      string `json:"id"`
	Product string `json:"product"`
	Name    string `json:"name"`
	Color   string `json:"color"`
	Tier    string `json:"tier"`
	Enabled bool   `json:"enabled"`
}

// TenantInfo is the current workspace in GET /me.
type TenantInfo struct {
	ID       uuid.UUID `json:"id"`
	Slug     string    `json:"slug"`
	Name     string    `json:"name"`
	Country  string    `json:"country"`
	Currency string    `json:"currency"`
	Timezone string    `json:"timezone"`
	Locale   string    `json:"locale"`
	// Pack is the workspace's country pack (ADR-0019) as the console needs it to show the right payment screens
	// (ADR-0021): what checkout offers and how Owletly bills the workspace. Added 2026-12-01.
	Pack PackSummary `json:"pack"`
}

// PackSummary is a country pack for the console: checkout methods and payment providers (default first) and the
// billing rail. The console never branches on the country code; it reads these.
type PackSummary struct {
	Code                     string   `json:"code"` // BD | INTL
	Name                     string   `json:"name"`
	Version                  string   `json:"version"`
	CheckoutMethods          []string `json:"checkout_methods"` // cod | bkash | card, default first
	DefaultCheckoutMethod    string   `json:"default_checkout_method"`
	CheckoutPaymentProviders []string `json:"checkout_payment_providers"` // bkash | stripe, default first
	DefaultCheckoutProvider  string   `json:"default_checkout_provider"`
	CashOnDelivery           bool     `json:"cash_on_delivery"`  // checkout offers cash on delivery
	CardsAtCheckout          bool     `json:"cards_at_checkout"` // shoppers can pay by card (never in Bangladesh at launch)
	BillingRail              string   `json:"billing_rail"`      // bkash | stripe: how the workspace pays Owletly (Flow A)
	BillingCurrency          string   `json:"billing_currency"`
	// AddressModel / DeliveryModel: Bangladesh's district address and courier zones (bd_district, bd_zones) or the
	// international address and the merchant's own shipping (international, merchant_shipping). Added 2026-12-18
	// (BUG-0490).
	AddressModel  string                    `json:"address_model" ts:"? 'bd_district' | 'international'"`
	DeliveryModel countrypack.DeliveryModel `json:"delivery_model" ts:"?"`
}

func packSummary(p countrypack.Pack) PackSummary {
	return PackSummary{Code: p.Code, Name: p.Name, Version: p.Version, CheckoutMethods: p.CheckoutMethods,
		DefaultCheckoutMethod: p.DefaultCheckoutMethod(), CheckoutPaymentProviders: p.CheckoutPaymentProviders,
		DefaultCheckoutProvider: p.DefaultCheckoutProvider(), CashOnDelivery: p.OffersMethod(countrypack.MethodCOD),
		CardsAtCheckout: p.OffersMethod(countrypack.MethodCard), BillingRail: p.BillingRail, BillingCurrency: p.BillingCurrency,
		AddressModel: p.AddressModel, DeliveryModel: p.DeliveryModel}
}

// Me is GET /v1/identity/me.
type Me struct {
	User          *UserView    `json:"user" ts:"User"` // null for API keys
	APIKey        *APIKeyView  `json:"api_key"`        // set for API keys
	Tenant        *TenantInfo  `json:"tenant" ts:"Tenant | null"`
	Roles         []rbac.Role  `json:"roles"`
	Permissions   []string     `json:"permissions"`
	PlatformAdmin bool         `json:"platform_admin"`
	Tenants       []TenantView `json:"tenants"`
	// SuspendedWorkspaces: the suspended workspaces the person owns (Session.SuspendedWorkspaces; added 2026-12-12).
	SuspendedWorkspaces []TenantView `json:"suspended_workspaces" ts:"?"`
	Modules             []ModuleView `json:"modules"`
	// SessionMFA: this session passed two-step login (added 2026-12-07).
	SessionMFA bool `json:"session_mfa" ts:"?"`
	// OperatorMFARequired: the account is a platform operator but this session has no two-step login while it is
	// required, so platform_admin is false until the person sets it up and signs in again (A-13, added 2026-12-07).
	OperatorMFARequired bool `json:"operator_mfa_required" ts:"?"`
	// Terms: the terms version in force and the one the person accepted for this workspace; acceptance_required shows
	// an owner the first-login banner after a change (beta E3, added 2026-12-23). Null for API keys and without a workspace.
	Terms *TermsView `json:"terms,omitempty"`
	// OwnerTwoStep: the owner two-step policy of this workspace and where the person stands under it (beta E4, added
	// 2026-12-23). Set for owners only.
	OwnerTwoStep *OwnerTwoStepView `json:"owner_two_step,omitempty"`
	// BranchIDs: the branches this session reaches; null = every branch (public beta, track B2). The console's branch
	// switcher offers these and the branch-aware pages narrow to them.
	BranchIDs []uuid.UUID `json:"branch_ids" ts:"? null"`
}

func (s *service) Me(ctx context.Context, p httpx.Principal) (Me, error) {
	out := Me{Roles: p.Roles, PlatformAdmin: p.PlatformAdmin, Permissions: p.Permissions.Keys(), Tenants: []TenantView{},
		SuspendedWorkspaces: []TenantView{}, Modules: []ModuleView{}, SessionMFA: p.MFA, OperatorMFARequired: p.AdminMFARequired,
		BranchIDs: p.BranchIDs}
	if out.Roles == nil {
		out.Roles = []string{}
	}
	var u userRow
	var here *tenantMembership // the person's membership of the current workspace (nil for an operator's support access)
	if p.IsAPIKey() {
		err := s.d.DB.InTenantReadTx(ctx, p.TenantID, func(tx pgx.Tx) error {
			k, err := scanKey(tx.QueryRow(ctx, `SELECT `+keyCols+` FROM identity.api_keys WHERE id=$1`, *p.APIKeyID))
			if err != nil {
				return err
			}
			out.APIKey = &k
			out.Roles = k.Roles // the key's roles; Permissions is what its scopes leave of them
			return nil
		})
		if err != nil {
			return out, err
		}
	} else {
		err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
			var err error
			if u, err = s.st.userByID(ctx, tx, p.UserID); err != nil {
				return err
			}
			v := u.view()
			out.User = &v
			mems, err := s.st.membershipsOfUser(ctx, tx, p.UserID)
			if err != nil {
				return err
			}
			out.Tenants, out.SuspendedWorkspaces = workspacesOf(mems)
			for i := range mems {
				if mems[i].TenantID == p.TenantID {
					here = &mems[i]
				}
			}
			return nil
		})
		if err != nil {
			return out, err
		}
	}
	if p.TenantID != uuid.Nil {
		t, err := s.d.Platform.Tenancy.GetTenant(ctx, p.TenantID)
		if err != nil {
			return out, err
		}
		out.Tenant = &TenantInfo{ID: t.ID, Slug: t.Slug, Name: t.Name, Country: t.Country, Currency: t.Currency, Timezone: t.Timezone, Locale: t.Locale,
			Pack: packSummary(countrypack.ForTenant(t.Country, t.Currency))}
		if here != nil {
			// the terms banner and the owner two-step policy (beta E3, E4); both read the membership, not the session's
			// roles, which the authenticator withholds once the two-step grace is over
			out.Terms = termsView(s.settings(ctx, uuid.Nil), here)
			out.OwnerTwoStep = s.ownerTwoStepView(ctx, u, here, p.MFA)
		}
		enabled, err := s.d.Platform.Tenancy.Modules(ctx, p.TenantID)
		if err != nil {
			return out, err
		}
		for _, man := range s.d.Platform.Registry.Manifests() {
			en, ok := enabled[man.ID]
			if !ok {
				en = true
			}
			if killed, _ := s.d.Platform.Tenancy.IsKilled(ctx, p.TenantID, man.ID); killed {
				en = false
			}
			out.Modules = append(out.Modules, ModuleView{ID: man.ID, Product: man.Product, Name: man.Name, Color: man.Color, Tier: man.Tier, Enabled: en})
		}
	}
	return out, nil
}

// --- members -----------------------------------------------------------------------

// InviteInput is POST /v1/identity/users.
type InviteInput struct {
	Email    string      `json:"email" ts:"!"`
	Name     string      `json:"name" ts:"!"`
	Roles    []rbac.Role `json:"roles" ts:"!"`
	Password string      `json:"password,omitempty"` // optional; a temporary one is generated otherwise
	// BranchIDs narrows the member to these branches (none = every branch; never for owners and admins; B2).
	BranchIDs []uuid.UUID `json:"branch_ids,omitempty"`
}

// InviteResult is the invite response. TemporaryPassword is returned ONCE
// when the user was created without a password (no e-mail delivery yet).
type InviteResult struct {
	Member            Member `json:"member"`
	Created           bool   `json:"created"`
	TemporaryPassword string `json:"temporary_password,omitempty"`
	// InvitationSent: a notifications module delivered the one-time password (contracts.Invitations); it is then
	// not in this response (added 2026-12-07).
	InvitationSent bool `json:"invitation_sent" ts:"-"`
}

func (s *service) Invite(ctx context.Context, p httpx.Principal, in InviteInput) (InviteResult, error) {
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return InviteResult{}, err
	}
	in.Email = normEmail(in.Email)
	in.Name = strings.TrimSpace(in.Name)
	var fes []apperr.FieldError
	if !validEmail(in.Email) {
		fes = append(fes, apperr.Field("email", "invalid_email", "a valid email address is required"))
	}
	roles, rerr := validateRoles("roles", in.Roles)
	if rerr != nil {
		fes = append(fes, apperr.From(rerr).Fields...)
	}
	st := s.settings(ctx, tid)
	if in.Password != "" {
		if err := s.checkPassword("password", in.Password, st.PasswordMinLength); err != nil {
			fes = append(fes, apperr.From(err).Fields...)
		}
	}
	if len(fes) > 0 {
		return InviteResult{}, apperr.Invalid("invalid invitation", fes...)
	}
	if slices.Contains(roles, rbac.Owner) && !p.Can(PermOwnerManage) {
		return InviteResult{}, apperr.Forbidden("permission_denied", "only owners can grant the owner role")
	}
	branches := normBranchIDs(in.BranchIDs)
	if err := staffRules(p, roles, branches); err != nil {
		return InviteResult{}, err
	}
	if err := s.checkBranches(ctx, tid, "branch_ids", branches); err != nil {
		return InviteResult{}, err
	}
	pw, temp := in.Password, ""
	if pw == "" {
		temp = randomPassword(16)
		pw = temp
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return InviteResult{}, err
	}
	now := s.d.Clock.Now()
	res := InviteResult{}
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		u, err := s.st.userByEmail(ctx, tx, in.Email)
		switch {
		case apperr.IsNotFound(err):
			name := in.Name
			if name == "" {
				name = in.Email[:strings.IndexByte(in.Email, '@')]
			}
			// invited by a member (or provisioned by an operator): the inviter vouches for the address and the one-time
			// password reaches only that mailbox, so the account counts as verified (only a self sign-up starts unverified)
			u = userRow{ID: ids.New(), Email: in.Email, Name: name, PasswordHash: hash, CreatedAt: now, PasswordChangeRequired: temp != "",
				EmailVerifiedAt: &now}
			if err := s.st.insertUser(ctx, tx, u); err != nil {
				return err
			}
			res.Created = true
			if err := s.d.Bus.PublishTx(ctx, tx, mustEvent(tid, EventUserCreated, u.ID.String(), userCreatedData(u))); err != nil {
				return err
			}
		case err != nil:
			return err
		}
		ok, err := s.st.insertMembership(ctx, tx, ids.New(), tid, u.ID, roles, now)
		if err != nil {
			return err
		}
		if !ok {
			return apperr.Conflict("already_member", in.Email+" is already a member of this workspace")
		}
		if branches != nil {
			if err := s.st.setMembershipBranches(ctx, tx, tid, u.ID, branches, now); err != nil {
				return err
			}
		}
		if res.Member, err = s.st.member(ctx, tx, u.ID); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.member.invited", Resource: "identity.membership",
			ResourceID: u.ID.String(), After: map[string]any{"email": u.Email, "roles": roles, "new_user": res.Created, "branch_ids": branches}}); err != nil {
			return err
		}
		return s.d.Bus.PublishTx(ctx, tx, mustEvent(tid, EventMembershipCreated, u.ID.String(),
			map[string]any{"user_id": u.ID, "roles": roles, "branch_ids": branches}))
	})
	if err != nil {
		return InviteResult{}, err
	}
	if res.Created && temp != "" {
		ws := ""
		if t, err := s.d.Platform.Tenancy.GetTenant(ctx, tid); err == nil {
			ws = t.Name
		}
		if s.deliverInvitation(ctx, tid, contracts.Invitation{Kind: contracts.InvitationWorkspaceUser, Email: res.Member.Email,
			Name: res.Member.Name, WorkspaceName: ws, TemporaryPassword: temp}) {
			res.InvitationSent = true
		} else {
			res.TemporaryPassword = temp
		}
	}
	return res, nil
}

// MemberPatch is PATCH /v1/identity/users/{user_id}.
type MemberPatch struct {
	Roles    []rbac.Role `json:"roles,omitempty"`
	Disabled *bool       `json:"disabled,omitempty"`
	// BranchIDs replaces the branches the member is narrowed to: absent = unchanged, [] = every branch (B2).
	BranchIDs *[]uuid.UUID `json:"branch_ids,omitempty"`
}

func (s *service) UpdateMember(ctx context.Context, p httpx.Principal, userID uuid.UUID, in MemberPatch) (Member, error) {
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return Member{}, err
	}
	var newRoles []string
	if in.Roles != nil {
		if newRoles, err = validateRoles("roles", in.Roles); err != nil {
			return Member{}, err
		}
	}
	if in.Roles == nil && in.Disabled == nil && in.BranchIDs == nil {
		return Member{}, apperr.Invalid("nothing to update", apperr.Field("roles", "required", "roles, disabled or branch_ids"))
	}
	var newBranches []uuid.UUID
	if in.BranchIDs != nil {
		newBranches = normBranchIDs(*in.BranchIDs)
		if err := s.checkBranches(ctx, tid, "branch_ids", newBranches); err != nil {
			return Member{}, err
		}
	}
	now := s.d.Clock.Now()
	var out Member
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		cur, err := s.st.member(ctx, tx, userID)
		if err != nil {
			return err
		}
		if err := visibleStaff(p, cur); err != nil { // B2: a branch-scoped caller changes the staff of their branches only
			return err
		}
		roles := cur.Roles
		if newRoles != nil {
			roles = newRoles
		}
		touchesOwner := slices.Contains(cur.Roles, rbac.Owner) || slices.Contains(roles, rbac.Owner)
		if touchesOwner && !p.Can(PermOwnerManage) {
			return apperr.Forbidden("permission_denied", "only owners can change owners")
		}
		// B2: the branches the member ends up with; a promotion to owner or admin that names none drops them
		branches := cur.BranchIDs
		if in.BranchIDs != nil {
			branches = newBranches
		} else if rbac.BranchUnscoped(roles) {
			branches = nil
		}
		if err := staffRules(p, roles, branches); err != nil {
			return err
		}
		var disabledAt *time.Time
		var mDisabled *time.Time
		if err := tx.QueryRow(ctx, `SELECT disabled_at FROM identity.memberships WHERE user_id=$1`, userID).Scan(&mDisabled); err != nil {
			return err
		}
		disabledAt = mDisabled
		if in.Disabled != nil {
			if *in.Disabled && disabledAt == nil {
				disabledAt = &now
			} else if !*in.Disabled {
				disabledAt = nil
			}
		}
		if err := s.st.updateMembership(ctx, tx, userID, roles, disabledAt, now); err != nil {
			return err
		}
		if !slices.Equal(branches, cur.BranchIDs) {
			if err := s.st.setMembershipBranches(ctx, tx, tid, userID, branches, now); err != nil {
				return err
			}
		}
		owners, err := s.st.activeOwners(ctx, tx)
		if err != nil {
			return err
		}
		if owners == 0 {
			return apperr.Unprocessable("last_owner", "a workspace must keep at least one active owner")
		}
		if out, err = s.st.member(ctx, tx, userID); err != nil {
			return err
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.member.updated", Resource: "identity.membership",
			ResourceID: userID.String(), Before: map[string]any{"roles": cur.Roles, "disabled": mDisabled != nil, "branch_ids": cur.BranchIDs},
			After: map[string]any{"roles": roles, "disabled": disabledAt != nil, "branch_ids": branches}}); err != nil {
			return err
		}
		return s.d.Bus.PublishTx(ctx, tx, mustEvent(tid, EventMembershipUpdated, userID.String(),
			map[string]any{"user_id": userID, "roles": roles, "disabled": disabledAt != nil, "branch_ids": branches}))
	})
	if err != nil {
		return Member{}, err
	}
	s.forgetPrincipal(ctx, userID, tid)
	return out, nil
}

// --- API keys ----------------------------------------------------------------------

// CreateKeyInput is POST /v1/identity/api-keys.
type CreateKeyInput struct {
	Name string `json:"name" ts:"!"`
	// Roles: empty = Sales (NEW-18: Admin and Owner are always an explicit choice; keypolicy.go).
	Roles []rbac.Role `json:"roles"`
	// Scopes narrow where the key works (scopes.go); empty = read + write (the REST API).
	Scopes []ApiKeyScope `json:"scopes"`
	// BranchIDs limits the key to these branches (none = every branch the creator reaches; B2).
	BranchIDs []uuid.UUID `json:"branch_ids,omitempty"`
}

// CreatedKey returns the secret ONCE.
type CreatedKey struct {
	APIKey APIKeyView `json:"api_key"`
	Secret string     `json:"secret"`
}

func (s *service) CreateKey(ctx context.Context, p httpx.Principal, in CreateKeyInput) (CreatedKey, error) {
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return CreatedKey{}, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 100 {
		return CreatedKey{}, apperr.Invalid("name required", apperr.Field("name", "required", "1-100 characters"))
	}
	if len(in.Roles) == 0 {
		in.Roles = []string{DefaultKeyRole}
	}
	roles, err := validateRoles("roles", in.Roles)
	if err != nil {
		return CreatedKey{}, err
	}
	if slices.Contains(roles, rbac.Owner) && !p.Can(PermOwnerManage) {
		return CreatedKey{}, apperr.Forbidden("permission_denied", "only owners can create owner keys")
	}
	scopes, err := NormalizeScopes("scopes", in.Scopes)
	if err != nil {
		return CreatedKey{}, err
	}
	if err := checkKeyPolicy(roles, scopes); err != nil { // NEW-18: no full-access keys
		return CreatedKey{}, err
	}
	// B2: a key limited to branches, never beyond the branches of whoever creates it (a scoped member must limit it)
	branches := normBranchIDs(in.BranchIDs)
	if scope := p.BranchScope(); !scope.Unscoped() {
		if branches == nil {
			return CreatedKey{}, apperr.Forbidden("branch_forbidden", "name the key's branches: your own are "+joinIDs(scope.IDs()))
		}
		if !within(scope, branches) {
			return CreatedKey{}, apperr.Forbidden("branch_forbidden", "a key's branches must be within your own")
		}
	}
	if err := s.checkBranches(ctx, tid, "branch_ids", branches); err != nil {
		return CreatedKey{}, err
	}
	gen, err := auth.GenerateAPIKey()
	if err != nil {
		return CreatedKey{}, err
	}
	k := APIKeyView{ID: ids.New(), Name: in.Name, Prefix: gen.Prefix, Roles: roles, Scopes: scopes, CreatedAt: s.d.Clock.Now(), Kind: KeyKindAPIKey,
		BranchIDs: branches}
	if p.UserID != uuid.Nil {
		uid := p.UserID
		k.CreatedBy = &uid
	}
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if p.IsAPIKey() { // a key creating a key: never more than itself (2026-12-05 review)
			parent, ok, err := s.st.keyByID(ctx, tx, *p.APIKeyID)
			if err != nil {
				return err
			}
			if !ok || parent.RevokedAt != nil {
				return apperr.Unauthorized("invalid or revoked API key")
			}
			if err := s.withinKey(parent, roles, scopes); err != nil {
				return err
			}
			if parent.BranchIDs != nil && (branches == nil || !within(httpx.ScopeBranches(parent.BranchIDs), branches)) {
				return apperr.Forbidden("branch_forbidden", "an API key cannot create a key reaching branches it does not")
			}
			k.CreatedBy, k.CreatedByKey = parent.CreatedBy, &parent.ID
		}
		if err := s.st.insertKey(ctx, tx, tid, k, gen.Hash); err != nil {
			return err
		}
		after := map[string]any{"name": k.Name, "prefix": k.Prefix, "roles": roles, "scopes": scopes}
		if branches != nil {
			after["branch_ids"] = branches
		}
		if k.CreatedByKey != nil {
			after["created_by_key"] = *k.CreatedByKey
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.api_key.created", Resource: "identity.api_key",
			ResourceID: k.ID.String(), After: after}); err != nil {
			return err
		}
		return s.d.Bus.PublishTx(ctx, tx, mustEvent(tid, EventAPIKeyCreated, k.ID.String(),
			map[string]any{"api_key_id": k.ID, "name": k.Name, "roles": roles, "scopes": scopes, "branch_ids": branches}))
	})
	if err != nil {
		return CreatedKey{}, err
	}
	return CreatedKey{APIKey: k, Secret: gen.Secret}, nil
}

// joinIDs renders ids for a message.
func joinIDs(ids []uuid.UUID) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return strings.Join(out, ", ")
}

// withinKey refuses a key that would do more than the API key creating it: every requested scope must be one the
// calling key has, and the requested roles may grant only permissions the calling key's roles grant. Without this a
// read+write admin key handed to an integration could mint a webhooks:manage / mcp:write key (2026-12-05 review).
func (s *service) withinKey(parent APIKeyView, roles, scopes []string) error {
	for _, sc := range scopes {
		if !HasScope(parent.Scopes, sc) {
			return apperr.Forbidden("scope_exceeds_key", "an API key cannot create a key with a scope it does not have ("+sc+")").
				WithMeta("scope", sc)
		}
	}
	have, want := s.rbac.ForRoles(parent.Roles), s.rbac.ForRoles(roles)
	if have.IsAll() {
		return nil
	}
	if want.IsAll() {
		return apperr.Forbidden("role_exceeds_key", "an API key cannot create a key with more permissions than its own roles")
	}
	for _, perm := range want.Keys() {
		if !have.Allows(perm) {
			return apperr.Forbidden("role_exceeds_key", "an API key cannot create a key with more permissions than its own roles").
				WithMeta("permission", perm)
		}
	}
	return nil
}

// RevokeKey revokes a key and every key it created (created_by_key, transitively).
func (s *service) RevokeKey(ctx context.Context, id uuid.UUID) error {
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return err
	}
	var hashes []string
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if hashes, err = s.st.revokeKey(ctx, tx, id, s.d.Clock.Now()); err != nil || len(hashes) == 0 {
			return err
		}
		after := map[string]any{"revoked_keys": len(hashes)}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.api_key.revoked", Resource: "identity.api_key",
			ResourceID: id.String(), After: after}); err != nil {
			return err
		}
		return s.d.Bus.PublishTx(ctx, tx, mustEvent(tid, EventAPIKeyRevoked, id.String(), map[string]any{"api_key_id": id}))
	})
	if err != nil {
		return err
	}
	for _, h := range hashes {
		s.forgetKey(ctx, h)
	}
	return nil
}

// revokeAll revokes every key of tenantID (ops action).
func (s *service) revokeAll(ctx context.Context, tenantID uuid.UUID) (int, error) {
	var hashes []string
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		hashes, err = s.st.revokeAllKeys(ctx, tx, s.d.Clock.Now())
		return err
	})
	for _, h := range hashes {
		s.forgetKey(ctx, h)
	}
	return len(hashes), err
}

// --- company -----------------------------------------------------------------------

func (s *service) Company(ctx context.Context) (Company, error) {
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return Company{}, err
	}
	c, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (*Company, error) {
		return s.st.company(ctx, tx)
	})
	if err != nil {
		return Company{}, err
	}
	if c == nil {
		t, err := s.d.Platform.Tenancy.GetTenant(ctx, tid)
		if err != nil {
			return Company{}, err
		}
		c = &Company{TenantID: tid, Name: t.Name, LegalName: t.Name, Country: t.Country, Currency: t.Currency,
			FiscalYearStartMonth: 7, Timezone: t.Timezone}
	}
	s.booksBIN(ctx, c)
	return *c, nil
}

// booksBIN replaces the company's BIN with the books company's (the single source, P3-13 clean-up 3) when books is
// loaded. Without books (tests, a reduced build) identity's own column stays.
func (s *service) booksBIN(ctx context.Context, c *Company) {
	tr, err := ports.Get[contracts.TaxRegimes](s.d.Ports)
	if err != nil {
		return
	}
	ws, err := tr.Workspace(ctx, c.TenantID)
	if err != nil {
		s.d.Log.Warn("identity: books BIN unavailable", "err", err)
		return
	}
	c.BINVATRegNo, c.BINSource = ws.RegistrationID, "books"
}

func (s *service) UpdateCompany(ctx context.Context, patch CompanyPatch) (Company, error) {
	cur, err := s.Company(ctx)
	if err != nil {
		return Company{}, err
	}
	next := cur
	if err := patch.apply(&next); err != nil {
		return Company{}, err
	}
	if cur.BINSource == "books" && next.BINVATRegNo != cur.BINVATRegNo { // one BIN field: books keeps it (P3-13)
		return Company{}, apperr.Unprocessable("bin_managed_in_books",
			"the BIN / VAT registration is kept in Books → Company (PATCH /v1/books/company), where invoices read it")
	}
	id := ids.New()
	if cur.ID != nil {
		id = *cur.ID
	}
	var out *Company
	err = s.d.DB.InTenantTx(ctx, cur.TenantID, func(tx pgx.Tx) error {
		if err := s.st.upsertCompany(ctx, tx, id, next, s.d.Clock.Now()); err != nil {
			return err
		}
		var err error
		if out, err = s.st.company(ctx, tx); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.company.updated", Resource: "identity.company",
			ResourceID: id.String(), Before: cur, After: out})
	})
	if err != nil {
		return Company{}, err
	}
	s.booksBIN(ctx, out)
	return *out, nil
}

// --- roles -------------------------------------------------------------------------

func (s *service) Roles() []RoleView {
	out := make([]RoleView, 0, len(rbac.Roles))
	for _, r := range rbac.Roles {
		out = append(out, RoleView{Role: r, Description: rbac.Descriptions[r], Permissions: s.rbac.Role(r).Keys()})
	}
	return out
}

// --- caches ------------------------------------------------------------------------

const principalTTL = 30 * time.Second

func principalKey(userID, tenantID uuid.UUID) string {
	return "identity:principal:" + userID.String() + ":" + tenantID.String()
}

func keyCacheKey(hash string) string { return "identity:apikey:" + hash }

func (s *service) forgetPrincipal(ctx context.Context, userID, tenantID uuid.UUID) {
	_ = s.d.Cache.Del(ctx, principalKey(userID, tenantID), principalKey(userID, uuid.Nil))
}

func (s *service) forgetKey(ctx context.Context, hash string) {
	_ = s.d.Cache.Del(ctx, keyCacheKey(hash))
}

// randomPassword returns n base62 characters from crypto/rand.
func randomPassword(n int) string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	var b strings.Builder
	for i := 0; i < n; i++ {
		x, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			panic(errors.New("identity: crypto/rand failed"))
		}
		b.WriteByte(alphabet[x.Int64()])
	}
	return b.String()
}
