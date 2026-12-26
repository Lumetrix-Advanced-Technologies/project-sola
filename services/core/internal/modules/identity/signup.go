package identity

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// Public sign-up (public beta, track E3; D-1691, D-1677).
//
//   - GET /public/v1/identity/signup tells the console's /signup page what it may offer: whether sign-up is open, the
//     countries it is open to (identity setting signup_countries, D-1691: Bangladesh and Australia), the terms version
//     a sign-up must accept (current_terms_version) and the password rule. Nothing in it is about any account.
//   - A sign-up from another country is refused with 403 signup_country_closed; the console shows the waiting-list
//     message instead and POST /public/v1/identity/waitlist stores the address (identity.signup_waitlist). While the
//     console access list (A-14) is on it stays the master switch: a sign-up answers 202 and the address goes to the
//     same list for the operators (identity.waitlist_list) instead of a workspace being created.
//   - /waitlist answers 202 the same way for every address, before any lookup (the row is written in the background),
//     and is limited per address and per client address like the recovery routes; nothing says whether an address has
//     an account or is on the list already.
//   - SignupInput.accepted_terms_version is required while a terms version is in force and must be that version
//     (400, field accepted_terms_version); it is stored on the membership and audited (identity.terms.accepted). A later
//     version shows every owner the first-login banner (GET /me "terms") until POST /v1/identity/terms/accept.
//   - A sign-up with an address that has an account already is answered exactly like a new one (201, no token,
//     email_verification_required; the slug is checked first, as it is for a new account): nothing is created and the
//     account's holder is emailed signup_existing_account instead of a verification link (limited like the recovery
//     routes, silently). Only a build without email answers 409 email_taken, since there nobody can be told.

// Problem codes of the public sign-up.
const (
	codeSignupCountryClosed = "signup_country_closed"
	codeTermsOutdated       = "terms_version_outdated"
)

// errSignupAddressInUse ends the sign-up transaction without creating anything: the address has an account
// (Signup turns it into the same answer a new account gets).
var errSignupAddressInUse = errors.New("identity: sign-up address has an account")

// Waiting-list reasons (identity.signup_waitlist.reason).
const (
	waitlistCountryClosed   = "country_closed"
	waitlistAccessAllowlist = "access_allowlist"
)

// countryNames are the names the console shows for the countries sign-up can be opened to (the packs' INTL
// countries and Bangladesh); any other code shows as itself.
var countryNames = map[string]string{
	"BD": "Bangladesh", "AU": "Australia", "NZ": "New Zealand", "US": "United States", "CA": "Canada", "GB": "United Kingdom",
	"IE": "Ireland", "DE": "Germany", "FR": "France", "NL": "Netherlands", "ES": "Spain", "IT": "Italy", "SG": "Singapore",
	"MY": "Malaysia", "TH": "Thailand", "HK": "Hong Kong", "JP": "Japan", "IN": "India", "AE": "United Arab Emirates",
}

// CountryOption is one country sign-up is open to (GET /public/v1/identity/signup).
type CountryOption struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// SignupInfo is GET /public/v1/identity/signup: what the sign-up page may offer. Nothing here is about an account.
type SignupInfo struct {
	// Open: POST /auth/signup creates workspaces (identity setting allow_self_signup).
	Open bool `json:"open"`
	// InviteOnly: the console access list is on (A-14), so a sign-up joins the waiting list instead (202).
	InviteOnly bool `json:"invite_only"`
	// Countries sign-up is open to (D-1691); any other country leaves an address with POST /waitlist.
	Countries []CountryOption `json:"countries"`
	// TermsVersion a sign-up must accept (SignupInput.accepted_terms_version); empty = nothing to accept yet.
	TermsVersion      string `json:"terms_version"`
	PasswordMinLength int    `json:"password_min_length"`
}

// signupCountries is the list sign-up is open to (the D-1691 default when the setting is empty), upper-cased.
func signupCountries(st Settings) []string {
	out := make([]string, 0, len(st.SignupCountries))
	for _, c := range st.SignupCountries {
		if c = strings.ToUpper(strings.TrimSpace(c)); c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return slices.Clone(defaultSignupCountries)
	}
	return out
}

func countryOpen(st Settings, country string) bool {
	return slices.Contains(signupCountries(st), country)
}

func countryName(code string) string {
	if n, ok := countryNames[code]; ok {
		return n
	}
	if p := countrypack.For(code); p.Code == code {
		return p.Name
	}
	return code
}

// SignupInfo is GET /public/v1/identity/signup.
func (s *service) SignupInfo(ctx context.Context) SignupInfo {
	st := s.settings(ctx, uuid.Nil)
	out := SignupInfo{Open: st.AllowSelfSignup, InviteOnly: s.allowlistOn(ctx), Countries: []CountryOption{},
		TermsVersion: strings.TrimSpace(st.CurrentTermsVersion), PasswordMinLength: st.PasswordMinLength}
	for _, c := range signupCountries(st) {
		out.Countries = append(out.Countries, CountryOption{Code: c, Name: countryName(c)})
	}
	return out
}

// errSignupCountryClosed refuses a sign-up from a country the beta is not open to (the console offers the waiting list).
func errSignupCountryClosed(st Settings, country string) error {
	return apperr.Forbidden(codeSignupCountryClosed, "Owletly is not open to businesses in "+countryName(country)+
		" yet; leave your email and we will tell you when it is").WithMeta("country", country).WithMeta("countries", signupCountries(st))
}

// checkTermsVersion is the accepted_terms_version rule of a sign-up: required while a version is in force, and then
// that version (the console reloads the terms when it hears "outdated").
func checkTermsVersion(got, current string) []apperr.FieldError {
	if current == "" {
		if len(got) > 40 {
			return []apperr.FieldError{apperr.Field("accepted_terms_version", "too_long", "at most 40 characters")}
		}
		return nil
	}
	if got == "" {
		return []apperr.FieldError{apperr.Field("accepted_terms_version", "required", "accept the terms of service and the privacy policy (version "+current+")")}
	}
	if got != current {
		return []apperr.FieldError{apperr.Field("accepted_terms_version", codeTermsOutdated, "the terms changed: read version "+current+" and accept it")}
	}
	return nil
}

// --- the waiting list -----------------------------------------------------------------------------------------------

// WaitlistInput is POST /public/v1/identity/waitlist: the address, and what the person had typed so far (optional).
type WaitlistInput struct {
	Email      string `json:"email" ts:"!"`
	Country    string `json:"country,omitempty"`
	TenantName string `json:"tenant_name,omitempty"`
	Name       string `json:"name,omitempty"`
}

// JoinWaitlist is POST /public/v1/identity/waitlist: 202 for every address; the row is written in the background.
func (s *service) JoinWaitlist(ctx context.Context, in WaitlistInput) (Accepted, error) {
	e := WaitlistEntry{Email: normEmail(in.Email), TenantName: truncate(strings.TrimSpace(in.TenantName), 200), Name: truncate(strings.TrimSpace(in.Name), 200)}
	if !validEmail(e.Email) {
		return Accepted{}, apperr.Invalid("email required", apperr.Field("email", "invalid_email", "a valid email address is required"))
	}
	if c := strings.TrimSpace(in.Country); c != "" {
		cc, err := countrypack.Normalize(c)
		if err != nil {
			return Accepted{}, err
		}
		e.Country = cc
	}
	if err := s.recoveryLimits(ctx, "waitlist", e.Email); err != nil {
		return Accepted{}, err
	}
	e.Reason = waitlistCountryClosed
	if s.allowlistOn(ctx) {
		e.Reason = waitlistAccessAllowlist
	}
	s.waitlistInBackground(ctx, e)
	return Accepted{Accepted: true}, nil
}

// waitlistInBackground writes a waiting-list row after the answer left (the caller must learn nothing from the write).
func (s *service) waitlistInBackground(ctx context.Context, e WaitlistEntry) {
	s.spawn(ctx, "waiting list not written", func(ctx context.Context) error {
		return s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error { return s.st.upsertWaitlist(ctx, tx, e, s.d.Clock.Now()) })
	})
}

// notifyExistingAccount tells the holder of an account that someone signed up with its address, after the answer
// left: a notice with the way back in (sign in, or "Forgot your password?"), never a link into the account. The
// recovery limits apply (3 an hour per address and per client), silently: a refused notice must not change the
// answer, which already went out. The attempt is audited on the account for support ("I never got the link").
func (s *service) notifyExistingAccount(ctx context.Context, u userRow) {
	ip := httpx.ClientIP(ctx)
	s.spawn(ctx, "existing-account notice not sent", func(ctx context.Context) error {
		limited := s.recoveryLimits(ctx, "signup_exists", u.Email) != nil
		now := s.d.Clock.Now()
		if err := s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
			return s.d.Audit.Record(audit.WithActor(ctx, audit.System("identity.signup")), tx, audit.Entry{Action: "identity.signup.address_in_use",
				Resource: "identity.user", ResourceID: u.ID.String(), After: map[string]any{"ip": ip, "at": now.UTC(), "notified": !limited && u.DisabledAt == nil}})
		}); err != nil {
			return err
		}
		if limited || u.DisabledAt != nil { // a disabled account is told nothing, as in the recovery routes
			return nil
		}
		n, ok := s.notifier()
		if !ok {
			return nil
		}
		_, err := n.Notify(ctx, uuid.Nil, contracts.Notice{Template: "signup_existing_account", Audience: contracts.NoticeEmail, Email: u.Email, Name: u.Name,
			Data: map[string]string{"action_url": s.consoleURL(ctx) + consoleLoginPath}})
		return err
	})
}

// WaitlistList is the identity.waitlist_list action (operators): the whole list, oldest first.
func (s *service) WaitlistList(ctx context.Context, limit int) ([]WaitlistEntry, error) {
	if limit <= 0 || limit > 1000 {
		limit = 1000
	}
	var out []WaitlistEntry
	err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listWaitlist(ctx, tx, limit)
		return err
	})
	return out, err
}

// WaitlistRemove is the identity.waitlist_remove action: addresses invited (or asking to be forgotten) leave the list.
func (s *service) WaitlistRemove(ctx context.Context, emails []string) (int, error) {
	norm, err := normEmails(emails)
	if err != nil {
		return 0, err
	}
	removed := 0
	err = s.d.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if removed, err = s.st.removeWaitlist(ctx, tx, norm); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.waitlist.removed", Resource: "identity.signup_waitlist",
			ResourceID: "signup", Before: map[string]any{"emails": norm}, After: map[string]any{"removed": removed}})
	})
	return removed, err
}

// --- the terms version ----------------------------------------------------------------------------------------------

// AcceptTermsInput is POST /v1/identity/terms/accept.
type AcceptTermsInput struct {
	Version string `json:"version" ts:"!"`
}

// AcceptTerms records that the signed-in person accepted the terms version in force for the current workspace (the
// first-login banner after a change). The version must be the one in force (400 terms_version_outdated otherwise).
func (s *service) AcceptTerms(ctx context.Context, p httpx.Principal, in AcceptTermsInput) error {
	tid, err := httpx.TenantID(ctx)
	if err != nil {
		return err
	}
	if p.IsAPIKey() {
		return apperr.Forbidden("api_key_not_allowed", "the terms are accepted by a person: sign in with your account")
	}
	current := strings.TrimSpace(s.settings(ctx, uuid.Nil).CurrentTermsVersion)
	if current == "" {
		return apperr.Conflict("terms_not_versioned", "no terms version is in force; there is nothing to accept")
	}
	if strings.TrimSpace(in.Version) != current {
		return apperr.Invalid("the terms changed", apperr.Field("version", codeTermsOutdated, "read version "+current+" and accept it")).
			WithMeta("current_terms_version", current)
	}
	now := s.d.Clock.Now()
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		ok, err := s.st.acceptTerms(ctx, tx, tid, p.UserID, current, now)
		if err != nil {
			return err
		}
		if !ok {
			return apperr.Forbidden("not_a_member", "you are not a member of this workspace")
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.terms.accepted", Resource: "identity.membership",
			ResourceID: p.UserID.String(), After: map[string]any{"version": current, "accepted_at": now.UTC(), "by": "console"}})
	})
}

// termsView is GET /me "terms" for the person's membership m of the current workspace: acceptance is asked of owners
// only (the terms bind the workspace; staff were invited under them).
func termsView(st Settings, m *tenantMembership) *TermsView {
	current := strings.TrimSpace(st.CurrentTermsVersion)
	v := &TermsView{CurrentVersion: current}
	if m != nil {
		v.AcceptedVersion, v.AcceptedAt = m.AcceptedTermsVersion, m.AcceptedTermsAt
		v.AcceptanceRequired = current != "" && m.AcceptedTermsVersion != current && slices.Contains(m.Roles, rbac.Owner)
	}
	return v
}
