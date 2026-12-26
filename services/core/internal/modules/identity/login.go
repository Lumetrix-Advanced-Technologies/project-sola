package identity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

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
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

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
	u, err := db.PlatformRead(ctx, s.d.DB, func(tx pgx.Tx) (userRow, error) { return s.st.userByEmail(ctx, tx, email) })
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
