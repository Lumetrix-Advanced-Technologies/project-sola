// Package identity is the platform module for workspaces (tenants), users,
// memberships, roles, companies and API keys. It is a FULL implementation
// owned by Platform:
//
//   - POST /public/v1/identity/auth/login | /auth/signup
//   - GET  /v1/identity/me | /roles, POST /v1/identity/auth/switch-tenant
//   - /v1/identity/users, /api-keys, /company (tenant-scoped, RBAC)
//   - the request authenticator (JWT + API keys) provided as the
//     httpx.Authenticator port, with the role → permission map computed from
//     every module's manifest (rbac.Build).
//   - contracts.Workspace (tenant profile with its country pack, owners) for
//     payments and billing (ADR-0021).
//   - the demo seed (platform admin + "Dhaka Threads Ltd." users).
//
// identity is platform tier: it may use db.InPlatformTx (login and API-key
// resolution happen before the tenant is known) and d.Platform.
package identity

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// ModuleID is identity's module id.
const ModuleID = "identity"

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the identity module.
type Module struct {
	deps *module.Deps
	svc  *service
}

// New returns the module.
func New() module.Module { return &Module{} }

var settingsSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"properties": map[string]any{
		"allow_self_signup": map[string]any{"type": "boolean",
			"description": "Allow POST /public/v1/identity/auth/signup. Default true for dev; set a global override to false in production."},
		"session_ttl_hours": map[string]any{"type": "integer", "minimum": 1, "maximum": 720,
			"description": "Access-token lifetime in hours."},
		"password_min_length": map[string]any{"type": "integer", "minimum": 8, "maximum": 128,
			"description": "Minimum password length for sign-up, invites and resets."},
		"access_allowlist": map[string]any{"type": "boolean",
			"description": "Only emails on the access list (and platform operators) may sign in to the console, and sign-up is closed. Always on while OWLETLY_ALPHA=1 (the internal alpha). Manage the list with the identity.access_allowlist_* actions. While it is on, an API key or a connected AI assistant stops working when the person who created it is taken off the list."},
		"oauth": oauthSettingsSchema,
		// public sign-up (E3; signup.go) and the owner two-step policy (E4; twostep_policy.go)
		"signup_countries": map[string]any{"type": "array", "uniqueItems": true, "maxItems": 250, "x-global-only": true,
			"items":       map[string]any{"type": "string", "pattern": "^[A-Za-z]{2}$"},
			"description": "ISO 3166-1 alpha-2 countries sign-up is open to (D-1691: BD and AU). A sign-up from any other country answers 403 signup_country_closed and the console offers the waiting list (identity.waitlist_list)."},
		"current_terms_version": map[string]any{"type": "string", "maxLength": 40, "x-global-only": true,
			"description": "The version of the terms of service and privacy policy in force (e.g. 2026-12-23). A sign-up must accept it (accepted_terms_version); a change shows every owner a banner until they accept the new one. Empty = nothing to accept (dev)."},
		"owner_two_step": map[string]any{"type": "string", "enum": []any{OwnerTwoStepOptional, OwnerTwoStepRequired},
			"description": "Two-step login for workspace owners (D-1682): optional (the default: the console prompts strongly) or required (7-day grace with a banner, then owner sessions without two-step login lose their roles until it is set up; owners cannot switch it off; identity.reset_two_step restarts the grace). A workspace override narrows or widens the global value."},
	},
}

var emailsSchema = map[string]any{"type": "array", "minItems": 1, "maxItems": 200,
	"items": map[string]any{"type": "string", "minLength": 3, "maxLength": 254}}

var noInput = map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}}

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "owletly",
		Name:      "Owletly · Identity",
		Tagline:   "Workspaces, people, roles and API keys",
		Color:     "#0E2E32",
		Version:   "0.1.0",
		Tier:      module.TierPlatform,
		DependsOn: nil,
		Permissions: []module.Permission{
			{Key: PermUserRead, Description: "View workspace members"},
			{Key: PermUserInvite, Description: "Invite people to the workspace"},
			{Key: PermUserManage, Description: "Change member roles and disable members"},
			{Key: PermAPIKeyRead, Description: "View API keys"},
			{Key: PermAPIKeyManage, Description: "Create and revoke API keys"},
			{Key: PermCompanyRead, Description: "View company details"},
			{Key: PermCompanyManage, Description: "Edit company details (legal name, BIN/VAT, address, fiscal year)"},
			{Key: PermRoleRead, Description: "View roles and their permissions"},
			{Key: PermOwnerManage, Description: "Grant or revoke the owner role (owners only)"},
		},
		Settings: module.SettingsSpec{
			Schema: settingsSchema,
			Defaults: map[string]any{"allow_self_signup": true, "session_ttl_hours": 12, "password_min_length": 10, "access_allowlist": false,
				"oauth": oauthSettingsDefaults, "signup_countries": anyStrings(defaultSignupCountries), "current_terms_version": "",
				"owner_two_step": OwnerTwoStepOptional},
		},
		Flags: []module.FlagSpec{
			{Key: FlagAPIKeys, Description: "Accept API key authentication for this workspace (also its connected AI assistants)", Default: true},
			{Key: FlagOAuth, Default: true, Description: "AI-assistant sign-in (OAuth 2.1 for the MCP server): off globally = no registration, no new connection, every assistant token refused; off for a workspace = its assistants' tokens are refused and no new one can be connected. API keys are not affected."},
		},
		Actions: []module.ActionSpec{
			{Key: "identity.revoke_all_api_keys", Title: "Revoke all API keys",
				Description: "Immediately revokes every API key of the workspace (e.g. after a leak).",
				Dangerous:   true, Scope: module.ScopeTenant,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{}}},
			{Key: "identity.disable_user", Title: "Disable / enable a user",
				Description: "Blocks (or unblocks) a person's login across ALL workspaces.",
				Dangerous:   true, Scope: module.ScopeGlobal,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"email"},
					"properties": map[string]any{
						"email":    map[string]any{"type": "string", "minLength": 3},
						"disabled": map[string]any{"type": "boolean", "default": true},
					}}},
			{Key: "identity.reset_password", Title: "Reset a user's password",
				Description: "Sets a new password (or generates a temporary one, returned once). The person is asked to choose their own at the next sign-in.",
				Dangerous:   true, Scope: module.ScopeGlobal,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"email"},
					"properties": map[string]any{
						"email":    map[string]any{"type": "string", "minLength": 3},
						"password": map[string]any{"type": "string", "minLength": 8, "writeOnly": true},
					}}},
			{Key: ActionVerifyEmail, Title: "Confirm a user's email address",
				Description: "Marks the address verified on the team's word, as the emailed link would (the link never arrived, or support identified the person another way); the open links are retired. Audited like the link.",
				Dangerous:   true, Scope: module.ScopeGlobal,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"email"},
					"properties": map[string]any{
						"email": map[string]any{"type": "string", "minLength": 3, "maxLength": 254},
						"note":  map[string]any{"type": "string", "maxLength": 200},
					}}},
			{Key: ActionAllowlistAdd, Title: "Access list: add emails",
				Description: "Lets these people sign in to the console while the access list is on (always during the alpha).",
				Scope:       module.ScopeGlobal,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"emails"},
					"properties": map[string]any{"emails": emailsSchema, "note": map[string]any{"type": "string", "maxLength": 200}}}},
			{Key: ActionAllowlistRemove, Title: "Access list: remove emails",
				Description: "Takes people off the access list; their console sessions end within a minute (operators are never blocked).",
				Dangerous:   true, Scope: module.ScopeGlobal,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"emails"},
					"properties": map[string]any{"emails": emailsSchema}}},
			{Key: ActionAllowlistList, Title: "Access list: show",
				Description: "Lists the emails allowed to sign in while the access list is on, and whether it is on.",
				Scope:       module.ScopeGlobal, InputSchema: noInput},
			{Key: ActionCreatePlatformAdmin, Title: "Create a platform operator",
				Description: "Creates (or promotes) a named platform operator with a one-time password shown once. At most OWLETLY_OPS_MAX_ADMINS (3) operators; each must set up two-step login before using ops.",
				Dangerous:   true, Scope: module.ScopeGlobal,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"email", "name"},
					"properties": map[string]any{
						"email":            map[string]any{"type": "string", "minLength": 3, "maxLength": 254},
						"name":             map[string]any{"type": "string", "minLength": 1, "maxLength": 200},
						"allow_over_limit": map[string]any{"type": "boolean"},
						"reset_password":   map[string]any{"type": "boolean"},
					}}},
			{Key: ActionListPlatformAdmins, Title: "List platform operators",
				Description: "Every platform operator with their two-step login state.",
				Scope:       module.ScopeGlobal, InputSchema: noInput},
			{Key: ActionReissueFullAccessKeys, Title: "Re-issue full-access API keys (NEW-18)",
				Description: "Lists (dry run, the default) or revokes every active full-access key: one holding every scope at once, or an AI-assistant key with the owner role. Keys they created are revoked with them; owners create narrower keys afterwards. A go-live checklist step.",
				Dangerous:   true, Scope: module.ScopeGlobal,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
					"dry_run":   map[string]any{"type": "boolean", "default": true},
					"tenant_id": map[string]any{"type": "string", "format": "uuid"},
				}}},
			{Key: ActionOAuthClients, Title: "AI-assistant sign-in: registered applications",
				Description: "Every application registered for AI-assistant sign-in (dynamically or by its metadata document), its return addresses and how many workspaces have it connected.",
				Scope:       module.ScopeGlobal, InputSchema: noInput},
			{Key: ActionOAuthBlockClient, Title: "AI-assistant sign-in: block an application",
				Description: "Blocks (or unblocks) a registered application: no new connections, and its tokens stop working at once. Connections are kept, so unblocking restores them.",
				Dangerous:   true, Scope: module.ScopeGlobal,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"client_id"},
					"properties": map[string]any{
						"client_id": map[string]any{"type": "string", "minLength": 8, "maxLength": 512},
						"blocked":   map[string]any{"type": "boolean", "default": true},
						"reason":    map[string]any{"type": "string", "maxLength": 200},
					}}},
			{Key: ActionResetTwoStep, Title: "Reset a person's two-step login",
				Description: "Clears the authenticator app and recovery codes of an account (lost phone); the person signs in with their password and sets it up again, and is emailed a security notice (notice_sent says whether it left). Under a required owner two-step policy the 7-day grace starts again.",
				Dangerous:   true, Scope: module.ScopeGlobal,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"email"},
					"properties": map[string]any{"email": map[string]any{"type": "string", "minLength": 3}}}},
			{Key: ActionWaitlistList, Title: "Sign-up waiting list: show",
				Description: "Every address left on the sign-up waiting list (a country the beta is not open to, or a sign-up while the access list is on), oldest first, with what the person typed.",
				Scope:       module.ScopeGlobal,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false,
					"properties": map[string]any{"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 1000}}}},
			{Key: ActionWaitlistRemove, Title: "Sign-up waiting list: remove addresses",
				Description: "Takes addresses off the waiting list (invited, or asked to be forgotten).",
				Dangerous:   true, Scope: module.ScopeGlobal,
				InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"emails"},
					"properties": map[string]any{"emails": emailsSchema}}},
		},
		Publishes: []string{EventTenantCreated, EventUserCreated, EventMembershipCreated, EventMembershipUpdated,
			EventAPIKeyCreated, EventAPIKeyRevoked},
		Metrics: []string{"identity_logins_total"},
	}
}

// Migrations implements module.Module.
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the RBAC map from every registered
// manifest and provides the request authenticator and contracts.Workspace ports.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	if d.Platform == nil || d.Platform.Registry == nil || d.Platform.Tokens == nil || d.Platform.Tenancy == nil {
		return fmt.Errorf("identity: platform services missing from Deps")
	}
	m.deps = d
	m.svc = &service{
		d:      d,
		rbac:   rbac.Build(d.Platform.Registry.PermissionKeys()),
		logins: d.Metrics.Counter(ModuleID, "logins_total", "Login attempts by result", "result"),
	}
	ports.ProvideAs[httpx.Authenticator](d.Ports, ModuleID, authenticator{s: m.svc})
	ports.ProvideAs[contracts.Workspace](d.Ports, ModuleID, workspace{s: m.svc})
	ports.ProvideAs[contracts.WorkspaceMembers](d.Ports, ModuleID, workspaceMembers{s: m.svc}) // members by id or role (C5)
	ports.ProvideAs[contracts.APIKeyDirectory](d.Ports, ModuleID, apiKeyDirectory{s: m.svc})
	ports.ProvideAs[contracts.AgentPrincipals](d.Ports, ModuleID, agentPrincipals{s: m.svc}) // the autopilot's principal (C2)
	// API-key scopes for surfaces outside the REST router (connect's MCP server): a port of its own, because other
	// modules decorate the httpx.Authenticator port (ops' maintenance guard) and hide its extra methods
	ports.ProvideAs[APIKeyScopesFunc](d.Ports, ModuleID, authenticator{s: m.svc}.AuthenticateAPIKeyScopes)
	ports.ProvideAs[contracts.IdentitySealedSecrets](d.Ports, ModuleID, sealedSecrets{s: m.svc})
	m.initPrivacy(d) // the privacy requests (export.go, close.go): their jobs and the operators' port
	if d.Jobs != nil {
		d.Jobs.Register(JobOAuthPrune, m.svc.runOAuthPrune, jobs.WithMaxAttempts(3), jobs.WithTimeout(5*time.Minute))
		d.Jobs.Every(JobOAuthPrune, time.Hour)
	}
	return nil
}

// Action keys (access allow-list, platform operators, two-step login; 2026-12-07).
const (
	ActionAllowlistAdd        = "identity.access_allowlist_add"
	ActionAllowlistRemove     = "identity.access_allowlist_remove"
	ActionAllowlistList       = "identity.access_allowlist_list"
	ActionCreatePlatformAdmin = "identity.create_platform_admin"
	ActionListPlatformAdmins  = "identity.list_platform_admins"
	ActionResetTwoStep        = "identity.reset_two_step"
	// the operator vouches for an address the verification link never reached (E1 review, 2026-12-23; recovery.go)
	ActionVerifyEmail = "identity.verify_email"
	// the sign-up waiting list (E3, 2026-12-23; signup.go)
	ActionWaitlistList   = "identity.waitlist_list"
	ActionWaitlistRemove = "identity.waitlist_remove"
)

// anyStrings is a []string as a JSON-schema default ([]any).
func anyStrings(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

// sealedSecrets implements contracts.IdentitySealedSecrets (two-step secrets, re-sealed by connect.rewrap_secrets).
type sealedSecrets struct{ s *service }

func (x sealedSecrets) RewrapSealed(ctx context.Context) (contracts.SealedRewrap, error) {
	n, err := x.s.RewrapSealed(ctx)
	return contracts.SealedRewrap{Module: ModuleID, Rewrapped: n}, err
}

// RunAction implements module.ActionRunner.
func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
	switch call.Key {
	case "identity.revoke_all_api_keys":
		n, err := m.svc.revokeAll(ctx, *call.TenantID)
		return map[string]any{"revoked": n}, err
	case "identity.disable_user":
		in := struct {
			Email    string `json:"email"`
			Disabled *bool  `json:"disabled"`
		}{}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		off := in.Disabled == nil || *in.Disabled
		u, err := m.userForAction(ctx, in.Email)
		if err != nil {
			return nil, err
		}
		now := m.deps.Clock.Now()
		var at = &now
		if !off {
			at = nil
		}
		if err := m.deps.DB.InPlatformTx(ctx, func(tx pgx.Tx) error { return m.svc.st.setUserDisabled(ctx, tx, u.ID, at, now) }); err != nil {
			return nil, err
		}
		m.forgetUser(ctx, u.ID)
		return map[string]any{"user_id": u.ID, "email": u.Email, "disabled": off}, nil
	case "identity.reset_password":
		in := struct {
			Email    string `json:"email"`
			Password string `json:"password"`
		}{}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		u, err := m.userForAction(ctx, in.Email)
		if err != nil {
			return nil, err
		}
		temp := ""
		if in.Password == "" {
			temp = randomPassword(16)
			in.Password = temp
		} else if err := m.svc.checkPassword("password", in.Password, m.svc.settings(ctx, uuid.Nil).PasswordMinLength); err != nil {
			return nil, err
		}
		hash, err := auth.HashPassword(in.Password)
		if err != nil {
			return nil, err
		}
		now := m.deps.Clock.Now()
		// an operator chose or generated it: either way the person is asked to replace it at their next sign-in
		if err := m.deps.DB.InPlatformTx(ctx, func(tx pgx.Tx) error { return m.svc.st.setPassword(ctx, tx, u.ID, hash, now, true) }); err != nil {
			return nil, err
		}
		m.forgetUser(ctx, u.ID)
		out := map[string]any{"user_id": u.ID, "email": u.Email, "password_change_required": true}
		if temp != "" {
			if m.svc.deliverInvitation(ctx, uuid.Nil, contracts.Invitation{Kind: contracts.InvitationPasswordReset, Email: u.Email,
				Name: u.Name, TemporaryPassword: temp}) {
				out["invitation_sent"] = true
			} else {
				out["temporary_password"] = temp
			}
		}
		return out, nil
	case ActionVerifyEmail:
		in := struct {
			Email string `json:"email"`
			Note  string `json:"note"`
		}{}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		u, err := m.userForAction(ctx, in.Email)
		if err != nil {
			return nil, err
		}
		changed, err := m.svc.verifyEmailByOperator(ctx, u, in.Note)
		if err != nil {
			return nil, err
		}
		return map[string]any{"user_id": u.ID, "email": u.Email, "verified": true, "already_verified": !changed}, nil
	case ActionAllowlistAdd:
		in := struct {
			Emails []string `json:"emails"`
			Note   string   `json:"note"`
		}{}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		entries, added, err := m.svc.AllowlistAdd(ctx, in.Emails, in.Note)
		if err != nil {
			return nil, err
		}
		return map[string]any{"added": added, "entries": entries, "enabled": m.svc.allowlistOn(ctx)}, nil
	case ActionAllowlistRemove:
		in := struct {
			Emails []string `json:"emails"`
		}{}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		n, err := m.svc.AllowlistRemove(ctx, in.Emails)
		return map[string]any{"removed": n}, err
	case ActionAllowlistList:
		entries, err := m.svc.AllowlistList(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"enabled": m.svc.allowlistOn(ctx), "forced_by_alpha": m.deps.Config.Alpha, "entries": entries}, nil
	case ActionCreatePlatformAdmin:
		var in AdminInput
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.CreatePlatformAdmin(ctx, in)
	case ActionListPlatformAdmins:
		admins, err := m.svc.ListPlatformAdmins(ctx)
		if err != nil {
			return nil, err
		}
		return map[string]any{"operators": admins, "max": m.deps.Config.OpsMaxAdmins, "two_step_required": m.deps.Config.OperatorMFARequiredNow()}, nil
	case ActionReissueFullAccessKeys:
		in := struct {
			DryRun   *bool      `json:"dry_run"`
			TenantID *uuid.UUID `json:"tenant_id"`
		}{}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		if in.TenantID == nil {
			in.TenantID = call.TenantID
		}
		return m.svc.ReissueFullAccessKeys(ctx, in.TenantID, in.DryRun == nil || *in.DryRun)
	case ActionOAuthClients:
		clients, err := m.svc.OAuthClients(ctx)
		return map[string]any{"clients": clients}, err
	case ActionOAuthBlockClient:
		in := struct {
			ClientID string `json:"client_id"`
			Blocked  *bool  `json:"blocked"`
			Reason   string `json:"reason"`
		}{}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.BlockOAuthClient(ctx, in.ClientID, in.Reason, in.Blocked == nil || *in.Blocked)
	case ActionResetTwoStep:
		in := struct {
			Email string `json:"email"`
		}{}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		return m.svc.ResetTwoStep(ctx, in.Email)
	case ActionWaitlistList:
		in := struct {
			Limit int `json:"limit"`
		}{}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		entries, err := m.svc.WaitlistList(ctx, in.Limit)
		if err != nil {
			return nil, err
		}
		info := m.svc.SignupInfo(ctx)
		return map[string]any{"entries": entries, "count": len(entries), "signup_open": info.Open, "invite_only": info.InviteOnly,
			"countries": info.Countries}, nil
	case ActionWaitlistRemove:
		in := struct {
			Emails []string `json:"emails"`
		}{}
		if err := call.DecodeInput(&in); err != nil {
			return nil, apperr.BadRequest("invalid_input", err.Error())
		}
		n, err := m.svc.WaitlistRemove(ctx, in.Emails)
		return map[string]any{"removed": n}, err
	}
	return nil, apperr.NotFound("action", call.Key)
}

func (m *Module) userForAction(ctx context.Context, email string) (userRow, error) {
	var u userRow
	err := m.deps.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		u, err = m.svc.st.userByEmail(ctx, tx, normEmail(email))
		return err
	})
	return u, err
}

// forgetUser drops every cached principal state of a user (all tenants).
func (m *Module) forgetUser(ctx context.Context, userID uuid.UUID) {
	var tenants []uuid.UUID
	_ = m.deps.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		mems, err := m.svc.st.membershipsOfUser(ctx, tx, userID)
		for _, x := range mems {
			tenants = append(tenants, x.TenantID)
		}
		return err
	})
	for _, t := range append(tenants, uuid.Nil) {
		m.svc.forgetPrincipal(ctx, userID, t)
	}
}

// Health implements module.HealthChecker.
func (m *Module) Health(ctx context.Context) module.Health {
	var users, keys int
	err := m.deps.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM identity.users`).Scan(&users); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM identity.api_keys WHERE revoked_at IS NULL`).Scan(&keys)
	})
	if err != nil {
		return module.Health{Status: module.HealthDown, Details: map[string]any{"error": err.Error()}}
	}
	return module.Health{Status: module.HealthOK, Details: map[string]any{"users": users, "active_api_keys": keys}}
}
