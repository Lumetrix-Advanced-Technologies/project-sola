package pilot

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/rbac"
)

// service holds the module's dependencies: the deps, the app's finished router, which every catalogue action is
// executed through (set by RootRoutes once the router exists), and the gate that says which actions the owner policies
// switch on.
type service struct {
	d       *module.Deps
	st      store
	self    func() http.Handler
	enabled enabledActions
	// orders replaces sales' Orders port for the rules (nil: resolved at call time); only the actions red team's
	// self-check sets it, to its own orders (redteam.go).
	orders contracts.Orders
	// purchaseOrders replaces stock's PurchaseOrders port for the reorder rule in the same way (nil: resolved at call
	// time).
	purchaseOrders contracts.PurchaseOrders
	// afterPolicySync runs in a policy write right after the agent principal was synced (nil in the app): the tests make
	// the rest of the write fail there, as an audit row that could not be written would (BUG-1401).
	afterPolicySync func() error
}

// enabledActions answers which catalogue actions a workspace's owner policies switch on for EXECUTION: those whose
// mode runs them, "approve" (after a person approves) or "act" (task C3, ADR-0030 §4), for the workspace or any branch;
// "off", "dry_run" and "suggest" never execute. The executor refuses every other action (403 action_not_enabled) even
// when the agent principal holds its permission: one permission can cover several actions (shield.override covers
// hold and the money-out record_refund), so the permission alone never decides. It is service.policyActions; the tests
// replace it (SetEnabled) to test the executor apart from the policies.
type enabledActions func(ctx context.Context, tenantID uuid.UUID) ([]string, error)

func newService(d *module.Deps) *service {
	s := &service{d: d}
	s.enabled = s.policyActions
	return s
}

// isEnabled reports whether the owner policies switch code on for execution.
func (s *service) isEnabled(ctx context.Context, tenantID uuid.UUID, code string) (bool, error) {
	on, err := s.enabled(ctx, tenantID)
	if err != nil {
		return false, err
	}
	return slices.Contains(on, code), nil
}

// agents is identity's agent principals port (resolved at call time: identity is a dependency, so it is there in the
// app; a missing provider is 503 rather than a panic).
func (s *service) agents() (contracts.AgentPrincipals, error) {
	a, err := ports.Get[contracts.AgentPrincipals](s.d.Ports)
	if err != nil {
		return nil, apperr.Unavailable("agent_principals_unavailable", "the autopilot's identity is not available")
	}
	return a, nil
}

// syncAgent makes the workspace's pilot principal hold exactly the permissions of the enabled actions (task C2): the
// owner policies call it whenever the set of executing actions changes, with the person who changed it. by is
// required: only a person gives the autopilot its rights (never an API key, never the agent itself), and identity
// refuses a permission that person does not hold. No enabled action and no principal: none is created.
func (s *service) syncAgent(ctx context.Context, tenantID uuid.UUID, by uuid.UUID, enabled []string, reason string) (*contracts.AgentPrincipal, error) {
	if by == uuid.Nil {
		return nil, apperr.Forbidden("user_required", "only a person can change what the autopilot may do")
	}
	return s.sync(ctx, tenantID, &by, enabled, reason)
}

// sync is syncAgent with by optional: nil keeps the principal's giver (identity's operator-tool form). The policies
// always sync with the person who changed them (policies.go syncForPolicies).
func (s *service) sync(ctx context.Context, tenantID uuid.UUID, by *uuid.UUID, enabled []string, reason string) (*contracts.AgentPrincipal, error) {
	perms, err := PermissionsFor(enabled)
	if err != nil {
		return nil, err
	}
	ap, err := s.agents()
	if err != nil {
		return nil, err
	}
	codes := slices.Clone(enabled)
	slices.Sort(codes)
	codes = slices.Compact(codes)
	if reason == "" {
		reason = "enabled actions: " + strings.Join(codes, ", ")
		if len(codes) == 0 {
			reason = "no action enabled"
		}
	}
	p, ok, err := ap.SyncAgent(ctx, tenantID, contracts.AgentSync{Agent: Agent, Permissions: perms, By: by, Reason: reason})
	if err != nil || !ok {
		return nil, err
	}
	return &p, nil
}

// latestAgent is the workspace's newest pilot principal, active or revoked (nil: none yet).
func (s *service) latestAgent(ctx context.Context, tenantID uuid.UUID) (*contracts.AgentPrincipal, error) {
	ap, err := s.agents()
	if err != nil {
		return nil, err
	}
	p, ok, err := ap.LatestAgent(ctx, tenantID, Agent)
	if err != nil || !ok {
		return nil, err
	}
	return &p, nil
}

// principalOf is the REST principal of an agent principal: its id as the API-key id (audit actor "agent:<id>"; the
// idempotency and rate-limit subject is the agent, "agent:pilot", so it survives a revoke and re-sync), exactly its
// permissions, no role (so never the owner wildcard) and its giver's current branches (ActiveAgent; nil = every
// branch, empty = none), so a branch-scoped giver's autopilot works in their branches only.
func principalOf(a contracts.AgentPrincipal) httpx.Principal {
	id := a.ID
	return httpx.Principal{TenantID: a.TenantID, APIKeyID: &id, Agent: a.Agent, Name: a.Name,
		Permissions: rbac.Build(a.Permissions).Role(rbac.Admin), // the admin role's denies: no owner-only right ever
		BranchIDs:   slices.Clone(a.BranchIDs)}
}
