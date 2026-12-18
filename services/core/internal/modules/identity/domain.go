package identity

import (
	"encoding/json"
	"net/mail"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/rbac"
	"github.com/patihash/owletly/core/internal/platform/tenancy"
)

// Permissions declared by identity (role grants follow rbac naming rules:
// *.read → every role; identity.owner.* → owner only).
const (
	PermUserRead      = "identity.user.read"
	PermUserInvite    = "identity.user.invite"
	PermUserManage    = "identity.user.manage"
	PermAPIKeyRead    = "identity.api_key.read"
	PermAPIKeyManage  = "identity.api_key.manage"
	PermCompanyRead   = "identity.company.read"
	PermCompanyManage = "identity.company.manage"
	PermRoleRead      = "identity.role.read"
	PermOwnerManage   = "identity.owner.manage"
)

// Event types published by identity.
const (
	EventTenantCreated     = "identity.tenant.created"
	EventUserCreated       = "identity.user.created"
	EventMembershipCreated = "identity.membership.created"
	EventMembershipUpdated = "identity.membership.updated"
	EventAPIKeyCreated     = "identity.api_key.created"
	EventAPIKeyRevoked     = "identity.api_key.revoked"
)

// Flag keys.
const (
	FlagAPIKeys = "identity.api_keys"
)

// Settings is the decoded identity settings object.
type Settings struct {
	AllowSelfSignup   bool `json:"allow_self_signup"`
	SessionTTLHours   int  `json:"session_ttl_hours"`
	PasswordMinLength int  `json:"password_min_length"`
	// AccessAllowlist: only emails on the access allow-list (and platform operators) get a console session, and
	// sign-up is closed (A-14). Always on while OWLETLY_ALPHA=1, whatever this says.
	AccessAllowlist bool `json:"access_allowlist"`
	// OAuth configures AI-assistant sign-in (oauth.go; global only).
	OAuth OAuthSettings `json:"oauth"`
}

// userRow is identity.users (never serialised: it holds the hash).
type userRow struct {
	ID              uuid.UUID
	Email           string
	Name            string
	PasswordHash    string
	IsPlatformAdmin bool
	CreatedAt       time.Time
	LastLoginAt     *time.Time
	DisabledAt      *time.Time
	// TOTPEnabledAt is set while two-step login is on.
	TOTPEnabledAt *time.Time
	// PasswordChangeRequired marks a one-time password (CLI, operator reset, tester workspace): the console asks the
	// person to choose their own.
	PasswordChangeRequired bool
}

// UserView is a user as returned by the API.
type UserView struct {
	ID              uuid.UUID  `json:"id"`
	Email           string     `json:"email"`
	Name            string     `json:"name"`
	IsPlatformAdmin bool       `json:"is_platform_admin"`
	CreatedAt       time.Time  `json:"created_at"`
	LastLoginAt     *time.Time `json:"last_login_at"`
	// TwoStepEnabled: two-step login (TOTP) is on for this account (added 2026-12-07).
	TwoStepEnabled bool `json:"two_step_enabled"`
	// PasswordChangeRequired: the account signed in with a one-time password; ask for a new one (added 2026-12-07).
	PasswordChangeRequired bool `json:"password_change_required"`
}

func (u userRow) view() UserView {
	return UserView{ID: u.ID, Email: u.Email, Name: u.Name, IsPlatformAdmin: u.IsPlatformAdmin, CreatedAt: u.CreatedAt, LastLoginAt: u.LastLoginAt,
		TwoStepEnabled: u.TOTPEnabledAt != nil, PasswordChangeRequired: u.PasswordChangeRequired}
}

// tenantMembership is a membership joined with its tenant.
type tenantMembership struct {
	TenantID     uuid.UUID
	Slug         string
	Name         string
	TenantStatus string
	Roles        []string
	CreatedAt    time.Time
	DisabledAt   *time.Time
}

func (m tenantMembership) usable() bool { return m.TenantStatus == "active" && m.DisabledAt == nil }

// ownedSuspended: the person owns this workspace and it is suspended. No session reaches it, but the owner is told why
// and where to pay (BUG-0438): such workspaces are listed apart (suspended_workspaces), and entering one answers 403
// tenant_suspended with the pay link.
func (m tenantMembership) ownedSuspended() bool {
	return m.TenantStatus == tenancy.StatusSuspended && m.DisabledAt == nil && slices.Contains(m.Roles, rbac.Owner)
}

// workspacesOf splits the memberships into the workspaces the person can switch to and the suspended ones they own.
// Neither is nil.
func workspacesOf(mems []tenantMembership) (usable, suspended []TenantView) {
	usable, suspended = []TenantView{}, []TenantView{}
	for _, m := range mems {
		v := TenantView{ID: m.TenantID, Slug: m.Slug, Name: m.Name, Roles: m.Roles}
		if m.usable() {
			usable = append(usable, v)
		} else if m.ownedSuspended() {
			suspended = append(suspended, v)
		}
	}
	return usable, suspended
}

// TenantView is a workspace the caller can switch to.
type TenantView struct {
	ID    uuid.UUID `json:"id"`
	Slug  string    `json:"slug"`
	Name  string    `json:"name"`
	Roles []string  `json:"roles"`
}

// Session is the login / signup / switch-tenant response.
type Session struct {
	AccessToken string       `json:"access_token"`
	TokenType   string       `json:"token_type"`
	ExpiresAt   time.Time    `json:"expires_at"`
	User        UserView     `json:"user"`
	Tenant      *TenantView  `json:"tenant"`
	Roles       []string     `json:"roles"`
	Tenants     []TenantView `json:"tenants"`
	// SuspendedWorkspaces are the suspended workspaces the person owns, which no session reaches: the console lists them
	// apart, and entering one (switch-tenant) answers 403 tenant_suspended with where to pay (BUG-0438, added 2026-12-12).
	SuspendedWorkspaces []TenantView `json:"suspended_workspaces"`
	// MFA reports that this session passed two-step login (added 2026-12-07).
	MFA bool `json:"mfa"`
}

// MFAChallenge is the login response for an account with two-step login: no session yet, a short-lived challenge
// token to send with a TOTP code or a recovery code to POST /public/v1/identity/auth/mfa (added 2026-12-07).
type MFAChallenge struct {
	MFARequired bool      `json:"mfa_required"`
	MFAToken    string    `json:"mfa_token"`
	Methods     []string  `json:"mfa_methods"` // totp, recovery_code
	ExpiresAt   time.Time `json:"expires_at"`
}

// Member is a workspace member (GET /v1/identity/users). On the wire it
// carries both "id" and "user_id" (same value): every other resource is
// addressed by "id", and "user_id" stays for existing callers.
type Member struct {
	UserID      uuid.UUID  `json:"user_id"`
	Email       string     `json:"email"`
	Name        string     `json:"name"`
	Roles       []string   `json:"roles"`
	CreatedAt   time.Time  `json:"created_at"`
	LastLoginAt *time.Time `json:"last_login_at"`
	DisabledAt  *time.Time `json:"disabled_at"`
}

// MarshalJSON adds "id" (= user_id).
func (m Member) MarshalJSON() ([]byte, error) {
	type plain Member
	return json.Marshal(struct {
		ID uuid.UUID `json:"id"`
		plain
	}{m.UserID, plain(m)})
}

// Company is the legal entity of a workspace.
type Company struct {
	ID        *uuid.UUID `json:"id"` // null until the company is saved
	TenantID  uuid.UUID  `json:"tenant_id"`
	Name      string     `json:"name"`
	LegalName string     `json:"legal_name"`
	Country   string     `json:"country"`
	Currency  string     `json:"currency"`
	// BINVATRegNo is the company's BIN / VAT (or ABN) registration: ONE field, kept by books (books.companies, PATCH
	// /v1/books/company; founders' P3-13 clean-up 3, D-1098). identity shows the books value when books is loaded
	// (BINSource "books") and refuses to change it here.
	BINVATRegNo          string            `json:"bin_vat_reg_no"`
	BINSource            string            `json:"bin_source,omitempty"`
	Address              contracts.Address `json:"address"`
	FiscalYearStartMonth int               `json:"fiscal_year_start_month"`
	Timezone             string            `json:"timezone"`
	CreatedAt            *time.Time        `json:"created_at"`
	UpdatedAt            *time.Time        `json:"updated_at"`
}

// CompanyPatch is PATCH /v1/identity/company (absent fields are unchanged).
type CompanyPatch struct {
	Name                 *string            `json:"name"`
	LegalName            *string            `json:"legal_name"`
	Country              *string            `json:"country"`
	Currency             *string            `json:"currency"`
	BINVATRegNo          *string            `json:"bin_vat_reg_no"`
	Address              *contracts.Address `json:"address"`
	FiscalYearStartMonth *int               `json:"fiscal_year_start_month"`
	Timezone             *string            `json:"timezone"`
}

func (p CompanyPatch) apply(c *Company) error {
	var fes []apperr.FieldError
	if p.Name != nil {
		c.Name = strings.TrimSpace(*p.Name)
		if c.Name == "" || len(c.Name) > 200 {
			fes = append(fes, apperr.Field("name", "invalid", "name is required (max 200 chars)"))
		}
	}
	if p.LegalName != nil {
		c.LegalName = strings.TrimSpace(*p.LegalName)
	}
	if p.Country != nil {
		c.Country = strings.ToUpper(strings.TrimSpace(*p.Country))
		if len(c.Country) != 2 {
			fes = append(fes, apperr.Field("country", "invalid", "ISO 3166-1 alpha-2 code, e.g. BD"))
		}
	}
	if p.Currency != nil {
		c.Currency = strings.ToUpper(strings.TrimSpace(*p.Currency))
		if len(c.Currency) != 3 {
			fes = append(fes, apperr.Field("currency", "invalid", "ISO 4217 code, e.g. BDT"))
		}
	}
	if p.BINVATRegNo != nil {
		c.BINVATRegNo = strings.TrimSpace(*p.BINVATRegNo)
	}
	if p.Address != nil {
		c.Address = *p.Address
	}
	if p.FiscalYearStartMonth != nil {
		c.FiscalYearStartMonth = *p.FiscalYearStartMonth
		if c.FiscalYearStartMonth < 1 || c.FiscalYearStartMonth > 12 {
			fes = append(fes, apperr.Field("fiscal_year_start_month", "out_of_range", "1..12"))
		}
	}
	if p.Timezone != nil {
		c.Timezone = strings.TrimSpace(*p.Timezone)
		if _, err := time.LoadLocation(c.Timezone); err != nil || c.Timezone == "" {
			fes = append(fes, apperr.Field("timezone", "invalid", "IANA time zone, e.g. Asia/Dhaka"))
		}
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid company", fes...)
	}
	return nil
}

// APIKeyView is an API key without its secret.
type APIKeyView struct {
	ID        uuid.UUID  `json:"id"`
	Name      string     `json:"name"`
	Prefix    string     `json:"prefix"`
	Roles     []string   `json:"roles"`
	Scopes    []string   `json:"scopes"` // read | write | mcp:read | mcp:write | webhooks:manage (scopes.go)
	CreatedBy *uuid.UUID `json:"created_by"`
	// CreatedByKey: the API key that created this key (it inherits that key's creator; revoking it revokes this one).
	CreatedByKey *uuid.UUID `json:"created_by_key,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	LastUsedAt   *time.Time `json:"last_used_at"`
	RevokedAt    *time.Time `json:"revoked_at"`
	// Kind is "api_key" (a secret was shown once) or "oauth" (an AI assistant connected through the consent screen:
	// no secret exists; revoking it ends the connection). 2026-12-07, NEW-27.
	Kind string `json:"kind"`
	// OAuthClientID / OAuthClientName name the connected assistant of an "oauth" grant.
	OAuthClientID   *string `json:"oauth_client_id,omitempty"`
	OAuthClientName string  `json:"oauth_client_name,omitempty"`
	// FullAccess marks a key to re-issue (NEW-18): every scope at once, or an assistant key with the owner role.
	FullAccess       bool   `json:"full_access"`
	FullAccessReason string `json:"full_access_reason,omitempty"`
}

// Key kinds (APIKeyView.Kind).
const (
	KeyKindAPIKey = "api_key"
	KeyKindOAuth  = "oauth"
)

// decorate fills the derived fields.
func (k *APIKeyView) decorate() {
	k.Kind = KeyKindAPIKey
	if k.OAuthClientID != nil {
		k.Kind = KeyKindOAuth
	}
	if k.Kind == KeyKindAPIKey {
		k.FullAccessReason = FullAccessReason(k.Roles, k.Scopes)
		k.FullAccess = k.FullAccessReason != ""
	}
}

// RoleView is GET /v1/identity/roles.
type RoleView struct {
	Role        string   `json:"role"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
}

// normEmail lowercases and trims an email address.
func normEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func validEmail(s string) bool {
	if len(s) < 3 || len(s) > 254 || strings.ContainsAny(s, " <>") {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Address == s && strings.Contains(s[strings.LastIndexByte(s, '@')+1:], ".")
}

// validateRoles checks roles are known, non-empty and de-duplicated.
func validateRoles(field string, roles []string) ([]string, error) {
	if len(roles) == 0 {
		return nil, apperr.Invalid("roles required", apperr.Field(field, "required", "at least one role"))
	}
	out := make([]string, 0, len(roles))
	for _, r := range roles {
		r = strings.ToLower(strings.TrimSpace(r))
		if !rbac.ValidRole(r) {
			return nil, apperr.Invalid("unknown role", apperr.Field(field, "invalid_role", "unknown role "+r))
		}
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	slices.Sort(out)
	return out, nil
}

// invalidCredentials is the single answer for unknown email / wrong password
// (no account enumeration).
func invalidCredentials() error { return apperr.Unauthorized("invalid email or password") }
