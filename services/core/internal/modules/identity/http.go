package identity

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// PublicRoutes is mounted at /public/v1/identity (no auth, per-IP rate limit).
func (m *Module) PublicRoutes(r chi.Router) {
	r.Post("/auth/login", httpx.H(m.login))
	r.Post("/auth/mfa", httpx.H(m.loginMFA))
	r.Post("/auth/signup", httpx.H(m.signup))
}

// Routes is mounted at /v1/identity (authenticated). Platform admins without
// a workspace may call /me, /roles and /auth/switch-tenant.
func (m *Module) Routes(r chi.Router) {
	r.Get("/me", httpx.H(m.me))
	r.Get("/roles", httpx.H(m.roles))
	r.Post("/auth/switch-tenant", httpx.H(m.switchTenant))
	r.Post("/auth/logout", httpx.H(m.logout))
	r.Post("/auth/change-password", httpx.H(m.changePassword))
	// two-step login (TOTP + recovery codes), self-service (mfa.go)
	r.Get("/mfa", httpx.H(m.mfaStatus))
	r.Post("/mfa/totp/setup", httpx.H(m.totpSetup))
	r.Post("/mfa/totp/enable", httpx.H(m.totpEnable))
	r.Post("/mfa/totp/disable", httpx.H(m.totpDisable))
	r.Post("/mfa/recovery-codes", httpx.H(m.recoveryCodes))
	r.Group(func(r chi.Router) {
		r.Use(httpx.RequireTenant)
		r.With(httpx.Require(PermUserRead)).Get("/users", httpx.H(m.listUsers))
		r.With(httpx.Require(PermUserInvite)).Post("/users", httpx.H(m.inviteUser))
		r.With(httpx.Require(PermUserManage)).Patch("/users/{user_id}", httpx.H(m.updateUser))
		r.With(httpx.Require(PermAPIKeyRead)).Get("/api-keys", httpx.H(m.listKeys))
		r.With(httpx.Require(PermAPIKeyManage)).Post("/api-keys", httpx.H(m.createKey))
		r.With(httpx.Require(PermAPIKeyManage)).Delete("/api-keys/{id}", httpx.H(m.revokeKey))
		r.With(httpx.Require(PermCompanyRead)).Get("/company", httpx.H(m.getCompany))
		r.With(httpx.Require(PermCompanyManage)).Patch("/company", httpx.H(m.updateCompany))
		// the console's consent screen for AI-assistant sign-in (oauth_authorize.go)
		m.consentRoutes(r)
	})
}

func (m *Module) login(w http.ResponseWriter, r *http.Request) error {
	var in LoginInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	s, ch, err := m.svc.LoginStep(r.Context(), in)
	if err != nil {
		return err
	}
	httpx.NoReplay(w, r) // a session token or a challenge token: never kept for an idempotent replay
	if ch != nil {
		return httpx.OK(w, ch) // two-step login: POST /auth/mfa next
	}
	return httpx.OK(w, s)
}

func (m *Module) loginMFA(w http.ResponseWriter, r *http.Request) error {
	var in MFAInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	s, err := m.svc.CompleteMFA(r.Context(), in)
	if err != nil {
		return err
	}
	httpx.NoReplay(w, r)
	return httpx.OK(w, s)
}

func (m *Module) changePassword(w http.ResponseWriter, r *http.Request) error {
	var in ChangePasswordInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if err := m.svc.ChangePassword(r.Context(), httpx.MustPrincipal(r.Context()), in); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) mfaStatus(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.MFAStatusOf(r.Context(), httpx.MustPrincipal(r.Context()))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) totpSetup(w http.ResponseWriter, r *http.Request) error {
	var in MFAPasswordInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.SetupTOTP(r.Context(), httpx.MustPrincipal(r.Context()), in)
	if err != nil {
		return err
	}
	httpx.NoReplay(w, r) // the secret is shown once
	return httpx.OK(w, out)
}

func (m *Module) totpEnable(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Code string `json:"code"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.EnableTOTP(r.Context(), httpx.MustPrincipal(r.Context()), in.Code)
	if err != nil {
		return err
	}
	httpx.NoReplay(w, r) // recovery codes and a session token, shown once
	return httpx.OK(w, out)
}

func (m *Module) totpDisable(w http.ResponseWriter, r *http.Request) error {
	var in MFAPasswordInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if err := m.svc.DisableTOTP(r.Context(), httpx.MustPrincipal(r.Context()), in); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) recoveryCodes(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		Code string `json:"code"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	codes, err := m.svc.RegenerateRecoveryCodes(r.Context(), httpx.MustPrincipal(r.Context()), in.Code)
	if err != nil {
		return err
	}
	httpx.NoReplay(w, r) // shown once
	return httpx.OK(w, map[string]any{"recovery_codes": codes})
}

func (m *Module) signup(w http.ResponseWriter, r *http.Request) error {
	var in SignupInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	s, err := m.svc.Signup(r.Context(), in)
	if err != nil {
		return err
	}
	httpx.NoReplay(w, r) // a session token: never kept for an idempotent replay
	return httpx.Created(w, s)
}

func (m *Module) me(w http.ResponseWriter, r *http.Request) error {
	out, err := m.svc.Me(r.Context(), httpx.MustPrincipal(r.Context()))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) roles(w http.ResponseWriter, _ *http.Request) error {
	return httpx.OK(w, map[string]any{"data": m.svc.Roles()})
}

func (m *Module) switchTenant(w http.ResponseWriter, r *http.Request) error {
	var in SwitchInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	s, err := m.svc.SwitchTenant(r.Context(), httpx.MustPrincipal(r.Context()), in)
	if err != nil {
		return err
	}
	httpx.NoReplay(w, r) // a session token: never kept for an idempotent replay
	return httpx.OK(w, s)
}

// logout acknowledges a sign-out. Access tokens are stateless JWTs that expire
// after session_ttl_hours; there is no server-side session to revoke, so the
// client must drop its token. The route exists so clients have one stable
// call (the SDK's identity.logout) instead of a 404.
func (m *Module) logout(w http.ResponseWriter, _ *http.Request) error {
	return httpx.NoContent(w)
}

func (m *Module) listUsers(w http.ResponseWriter, r *http.Request) error {
	limit, cur, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	var after memberCursor
	ok, err := httpx.DecodeCursor(cur, &after)
	if err != nil {
		return err
	}
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var rows []Member
	err = m.deps.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		var a *memberCursor
		if ok {
			a = &after
		}
		var err error
		rows, err = m.svc.st.listMembers(r.Context(), tx, a, limit+1)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(x Member) any { return memberCursor{CreatedAt: x.CreatedAt, UserID: x.UserID} }))
}

func (m *Module) inviteUser(w http.ResponseWriter, r *http.Request) error {
	var in InviteInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.Invite(r.Context(), httpx.MustPrincipal(r.Context()), in)
	if err != nil {
		return err
	}
	if out.TemporaryPassword != "" {
		httpx.NoReplay(w, r) // shown once
	}
	return httpx.Created(w, out)
}

func (m *Module) updateUser(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.URLParamUUID(r, "user_id")
	if err != nil {
		return err
	}
	var in MemberPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.UpdateMember(r.Context(), httpx.MustPrincipal(r.Context()), id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (m *Module) listKeys(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var keys []APIKeyView
	err = m.deps.DB.InTenantReadTx(r.Context(), tid, func(tx pgx.Tx) error {
		var err error
		keys, err = m.svc.st.listKeys(r.Context(), tx)
		return err
	})
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.Page[APIKeyView]{Data: keys})
}

func (m *Module) createKey(w http.ResponseWriter, r *http.Request) error {
	var in CreateKeyInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	out, err := m.svc.CreateKey(r.Context(), httpx.MustPrincipal(r.Context()), in)
	if err != nil {
		return err
	}
	httpx.NoReplay(w, r) // the key's secret is shown once and never stored, not even for an idempotent replay
	return httpx.Created(w, out)
}

func (m *Module) revokeKey(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	if err := m.svc.RevokeKey(r.Context(), id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) getCompany(w http.ResponseWriter, r *http.Request) error {
	c, err := m.svc.Company(r.Context())
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}

func (m *Module) updateCompany(w http.ResponseWriter, r *http.Request) error {
	var in CompanyPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	c, err := m.svc.UpdateCompany(r.Context(), in)
	if err != nil {
		return err
	}
	return httpx.OK(w, c)
}
