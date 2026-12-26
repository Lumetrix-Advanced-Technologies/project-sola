// Owned by module identity (public beta, track C2; ADR-0030). Consumers must not edit; request changes from the
// owner. Added 2026-12-25; additive.

package contracts

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// AgentPrincipals is provided by identity: the per-workspace principal an agent acts as (the owner-controlled
// autopilot, module pilot). An agent principal is an identity.api_keys row with no secret, named "<agent>@<workspace
// slug>", that holds EXACTLY the permissions it was given (the permissions of the actions the owner enabled) and never
// a role, so never the owner wildcard nor an owner-only right (identity.owner.*, billing.manage). It is listed on the
// console's API keys page with kind "agent"; revoking it there stops the agent at once.
//
// The agent's module builds an httpx.Principal from ActiveAgent (APIKeyID = ID, Agent = Agent, Name = Name, exactly
// Permissions, BranchIDs) for every call it makes through the in-process REST router, so every guard a person meets
// applies, the branch scope included, and the audit rows carry actor type "agent".
type AgentPrincipals interface {
	// SyncAgent makes the workspace's active principal for in.Agent hold exactly in.Permissions: it creates one when
	// none is active (a revoked one is never revived: a new row with a new id is created) and updates the active one
	// otherwise. Every permission must be declared and not owner-only (422 invalid_permission), and in.By — the person
	// who changed the policy — must hold it now (403 permission_denied): an agent never does more than whoever gave it
	// its rights. in.By becomes the person the principal is narrowed to (CreatedBy: the LAST giver, so a principal
	// whose earlier giver left works again once a current owner or admin syncs it, and an action a later owner switches
	// on is not cut back to the first giver's role). With no permissions and no active principal nothing is created
	// (ok false). Audited.
	SyncAgent(ctx context.Context, tenantID uuid.UUID, in AgentSync) (p AgentPrincipal, ok bool, err error)
	// ActiveAgent resolves the active principal for agent on every use, with its EFFECTIVE permissions and branches:
	// its own permissions narrowed to what its giver (CreatedBy) may do now, and its giver's current branches (an agent
	// never reaches a branch the person who gave it its rights cannot). 409 agent_not_set_up when there is none, 403 agent_revoked when the
	// latest one was revoked, 403 agent_creator_lost_access when its creator left the workspace or was disabled.
	ActiveAgent(ctx context.Context, tenantID uuid.UUID, agent string) (AgentPrincipal, error)
	// LatestAgent is the newest principal for agent, active or revoked (ok false when there was never one), with its
	// stored permissions and its giver's current branches.
	LatestAgent(ctx context.Context, tenantID uuid.UUID, agent string) (p AgentPrincipal, ok bool, err error)
}

// AgentSync is one SyncAgent request.
type AgentSync struct {
	Agent       string     // the agent's id, e.g. "pilot" (^[a-z][a-z0-9_]{1,31}$)
	Permissions []string   // exactly what the principal holds afterwards
	By          *uuid.UUID // the person whose change this is; the principal is narrowed to them from now on (nil: an operator tool, the giver is kept)
	// Giver, with By nil, puts back the giver an earlier sync replaced, without checking their access (ActiveAgent
	// narrows the principal to it on every use anyway): a sync back to what identity held before a change that rolled
	// back. nil keeps the current giver.
	Giver  *uuid.UUID
	Reason string // why (audited), e.g. "actions enabled: sales.order.confirm"
}

// AgentPrincipal is an agent's principal. Never a secret: none exists.
type AgentPrincipal struct {
	ID          uuid.UUID `json:"id"`
	TenantID    uuid.UUID `json:"tenant_id"`
	Agent       string    `json:"agent" ts:"'pilot' | (string & {})"`
	Name        string    `json:"name"`        // "pilot@<workspace slug>"
	Permissions []string  `json:"permissions"` // sorted
	// BranchIDs: the branches it reaches, its giver's current ones (nil = every branch; empty, non-nil = none).
	BranchIDs []uuid.UUID `json:"branch_ids" ts:"null"`
	// CreatedBy: the person who last gave it its rights (SyncAgent's By), whose current access narrows it.
	CreatedBy  *uuid.UUID `json:"created_by,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  *time.Time `json:"updated_at,omitempty"` // when its permissions or its giver last changed
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}
