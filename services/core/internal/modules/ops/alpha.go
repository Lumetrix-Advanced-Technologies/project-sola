package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// Tester workspaces for the internal alpha (founders' A-27 option 1, 2026-12-07): an operator creates an empty
// workspace per tester or friendly shop — every module for the team, the main flow plus connect and owlEDU for the
// shops — on the free, operator-managed "alpha" plan, with a one-time password for the owner (passed on privately,
// or sent once a notifications module provides contracts.Invitations), and the owner on the console access list
// (A-14). The same action runs from the ops console and from `owletly workspace create`.
//
// Every workspace created while OWLETLY_ALPHA=1 is flagged metadata.alpha=true (createTenant), so
// `owletly alpha graduate` finds and purges it before the switch to live.

// Action keys.
const (
	ActionCreateTesterWorkspace = "ops.create_tester_workspace"
	ActionAddWorkspaceMember    = "ops.add_workspace_member"
)

// Tester profiles.
const (
	ProfileTeam = "team" // every module
	ProfileShop = "shop" // the main flow, connect and owlEDU
)

// shopModules are the modules a friendly shop gets (A-27): the order-to-cash main flow (chat and AI agent, checkout
// pages, COD safety and dispatch, orders, stock, books, payments), owletly connect and the owlEDU academy. Platform
// modules (identity, ops, billing) are always on. Live selling, profit analytics, AR try-on and games stay off.
var shopModules = []string{"crm", "sales", "stock", "books", "payments", "closer", "checkout", "shield", "connect", "edu"}

// alphaPlan is billing's admin-only free plan for tester workspaces.
const alphaPlan = "alpha"

var alphaActionSpecs = []module.ActionSpec{
	{Key: ActionCreateTesterWorkspace, Title: "Create a tester workspace (alpha)",
		Description: "Creates an empty workspace for an alpha tester or a friendly shop on the free 'alpha' plan: profile 'team' " +
			"enables every module, 'shop' the main flow, connect and owlEDU. The owner gets a one-time password (shown once) and " +
			"is added to the console access list.",
		Scope: module.ScopeGlobal,
		InputSchema: map[string]any{"type": "object", "additionalProperties": false,
			"required": []any{"name", "slug", "owner_email", "owner_name"},
			"properties": map[string]any{
				"name":        map[string]any{"type": "string", "minLength": 1, "maxLength": 200},
				"slug":        map[string]any{"type": "string", "minLength": 2, "maxLength": 63},
				"owner_email": map[string]any{"type": "string", "minLength": 3, "maxLength": 254},
				"owner_name":  map[string]any{"type": "string", "minLength": 1, "maxLength": 200},
				"profile":     map[string]any{"type": "string", "enum": []any{ProfileTeam, ProfileShop}},
				"country":     map[string]any{"type": "string", "pattern": "^[A-Za-z]{2}$"},
				"note":        map[string]any{"type": "string", "maxLength": 200},
			}}},
	{Key: ActionAddWorkspaceMember, Title: "Add a person to a workspace (alpha)",
		Description: "Adds a tester to a workspace (for example the shared Dhaka Threads demo shop) with a role; a new account " +
			"gets a one-time password (shown once). The email is added to the console access list.",
		Scope: module.ScopeTenant,
		InputSchema: map[string]any{"type": "object", "additionalProperties": false, "required": []any{"email", "name"},
			"properties": map[string]any{
				"email": map[string]any{"type": "string", "minLength": 3, "maxLength": 254},
				"name":  map[string]any{"type": "string", "minLength": 1, "maxLength": 200},
				"role":  map[string]any{"type": "string", "enum": anyRoles()},
			}}},
}

func anyRoles() []any {
	out := make([]any, 0, len(rbac.Roles))
	for _, r := range rbac.Roles {
		out = append(out, r)
	}
	return out
}

// TesterWorkspaceInput is the ops.create_tester_workspace input.
type TesterWorkspaceInput struct {
	Name       string `json:"name"`
	Slug       string `json:"slug"`
	OwnerEmail string `json:"owner_email"`
	OwnerName  string `json:"owner_name"`
	Profile    string `json:"profile"`
	Country    string `json:"country"`
	Note       string `json:"note"`
}

// TesterWorkspace is the action's result. Owner.TemporaryPassword is set once (a new account, no invitation sent).
type TesterWorkspace struct {
	CreatedTenant
	Profile     string `json:"profile"`
	Plan        string `json:"plan"`
	PlanApplied bool   `json:"plan_applied"`
	Allowlisted bool   `json:"allowlisted"`
}

// profileModules returns the module state of a profile: every registered module on, or the shop set (platform
// modules stay on in both).
func (s *service) profileModules(profile string) map[string]bool {
	state := map[string]bool{}
	for _, m := range s.reg.Manifests() {
		on := profile != ProfileShop || m.Tier == module.TierPlatform || slices.Contains(shopModules, m.ID)
		state[m.ID] = on
	}
	return state
}

// createTesterWorkspace runs ops.create_tester_workspace.
func (s *service) createTesterWorkspace(ctx context.Context, in TesterWorkspaceInput) (TesterWorkspace, error) {
	in.Profile = strings.ToLower(strings.TrimSpace(in.Profile))
	if in.Profile == "" {
		in.Profile = ProfileShop
	}
	if in.Profile != ProfileTeam && in.Profile != ProfileShop {
		return TesterWorkspace{}, apperr.Invalid("invalid profile", apperr.Field("profile", "invalid", "team | shop"))
	}
	md := map[string]any{"alpha": true, "tester_profile": in.Profile}
	if n := strings.TrimSpace(in.Note); n != "" {
		md["note"] = n
	}
	created, err := s.createTenant(ctx, CreateTenantInput{Slug: in.Slug, Name: in.Name, Country: strings.ToUpper(strings.TrimSpace(in.Country)),
		Plan: alphaPlan, Metadata: md, Modules: s.profileModules(in.Profile),
		Owner:  &OwnerInput{Email: in.OwnerEmail, Name: in.OwnerName},
		Reason: "alpha tester workspace (" + in.Profile + ")"})
	if err != nil {
		return TesterWorkspace{}, err
	}
	out := TesterWorkspace{CreatedTenant: created, Profile: in.Profile, Plan: alphaPlan}
	// the subscription follows the plan: billing's admin-only free plan (no invoice, never suspended for non-payment)
	if _, err := s.invokeOther(ctx, "billing.set_plan", &created.Tenant.ID, map[string]any{"plan_code": alphaPlan,
		"reason": "alpha tester workspace"}); err == nil {
		out.PlanApplied = true
	} else if !apperr.IsNotFound(err) {
		s.d.Log.Warn("ops: tester workspace created but the alpha plan was not applied", "tenant_id", created.Tenant.ID, "err", err)
	}
	if created.Owner != nil {
		if _, err := s.invokeOther(ctx, "identity.access_allowlist_add", nil, map[string]any{"emails": []string{created.Owner.Email},
			"note": "owner of " + created.Tenant.Slug}); err == nil {
			out.Allowlisted = true
		} else {
			s.d.Log.Warn("ops: tester workspace created but the owner was not added to the access list", "tenant_id", created.Tenant.ID, "err", err)
		}
	}
	return out, nil
}

// AddMemberInput is the ops.add_workspace_member input.
type AddMemberInput struct {
	Email string `json:"email"`
	Name  string `json:"name"`
	Role  string `json:"role"`
}

// addWorkspaceMember runs ops.add_workspace_member: identity's invite (through its API, like the owner) and the access
// list.
func (s *service) addWorkspaceMember(ctx context.Context, tenantID uuid.UUID, in AddMemberInput) (map[string]any, error) {
	role := strings.TrimSpace(in.Role)
	if role == "" {
		role = rbac.Admin
	}
	if !slices.Contains(rbac.Roles, role) {
		return nil, apperr.Invalid("invalid role", apperr.Field("role", "invalid", strings.Join(rbac.Roles, " | ")))
	}
	t, err := s.d.Platform.Tenancy.GetTenant(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	p, _ := httpx.PrincipalFrom(ctx)
	res, err := s.owners.ProvisionOwner(ctx, tenantID, OwnerInput{Email: in.Email, Name: in.Name, roles: []string{role}}, p)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"tenant_id": tenantID, "slug": t.Slug, "user_id": res.UserID, "email": res.Email, "role": role, "created": res.Created}
	if res.TemporaryPassword != "" {
		out["temporary_password"] = res.TemporaryPassword
	}
	if res.InvitationSent {
		out["invitation_sent"] = true
	}
	if _, err := s.invokeOther(ctx, "identity.access_allowlist_add", nil, map[string]any{"emails": []string{res.Email},
		"note": role + " of " + t.Slug}); err == nil {
		out["allowlisted"] = true
	}
	return out, nil
}

// invokeOther runs another module's manifest action through the registry (the documented control-plane contract;
// no module package is imported). The called module audits its own effect.
func (s *service) invokeOther(ctx context.Context, key string, tenantID *uuid.UUID, input any) (any, error) {
	if _, _, ok := s.reg.Action(key); !ok {
		return nil, apperr.NotFound("action", key)
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, apperr.Internal(fmt.Errorf("ops: encode %s input: %w", key, err))
	}
	return s.reg.Invoke(ctx, module.ActionCall{Key: key, TenantID: tenantID, Input: raw, Confirm: true, Actor: audit.ActorFrom(ctx)}, nil)
}
