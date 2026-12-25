package identity

import (
	"context"
	"errors"
	"regexp"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/auth"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// Agent principals (public beta, track C2; ADR-0030, identity.md §9). The owner-controlled autopilot (module pilot)
// acts as one principal per workspace: an identity.api_keys row with agent = 'pilot', named "pilot@<workspace slug>",
// with no usable secret (key_hash is "agent:" + a random digest nobody holds; resolveKey refuses the row anyway). It
// holds EXACTLY agent_permissions — the permissions of the actions the owner enabled — and no role (a CHECK keeps
// roles empty), so never the owner wildcard; owner-only rights (identity.owner.*, billing.manage) are refused when it
// is synced and dropped again when it is resolved. Like a key, it never does more than the person who gave it its
// rights may do now: ActiveAgent narrows it to that person's current permissions and branches on every use (the giver
// is created_by, rewritten by every sync with a person, so the last giver counts). It shows on the console's API keys
// page with kind "agent", where revoking it (DELETE /v1/identity/api-keys/{id}) stops the autopilot at once; a new
// principal (a new id) exists only after an owner or admin enables an action again.

// agentPrincipals implements contracts.AgentPrincipals.
type agentPrincipals struct{ s *service }

var _ contracts.AgentPrincipals = agentPrincipals{}

var agentRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)

const (
	agentKeyPrefix = "owletly_agent" // the display prefix of an agent principal (no secret exists)
	agentHashMark  = "agent:"        // key_hash prefix: never equal to an API key's digest
)

func (v APIKeyView) agentPrincipal(tenantID uuid.UUID, perms []string, branches []uuid.UUID) contracts.AgentPrincipal {
	if perms == nil {
		perms = []string{}
	}
	return contracts.AgentPrincipal{ID: v.ID, TenantID: tenantID, Agent: v.Agent, Name: v.Name, Permissions: perms, BranchIDs: branches, CreatedBy: v.CreatedBy,
		CreatedAt: v.CreatedAt, UpdatedAt: v.AgentUpdatedAt, LastUsedAt: v.LastUsedAt, RevokedAt: v.RevokedAt}
}

// latestAgentRow is the active principal of agent, or else its newest revoked one (ok false: none was ever made).
func (store) latestAgentRow(ctx context.Context, tx pgx.Tx, agent string, forUpdate bool) (APIKeyView, bool, error) {
	q := `SELECT ` + keyCols + ` FROM identity.api_keys WHERE agent=$1 ORDER BY (revoked_at IS NULL) DESC, created_at DESC, id DESC LIMIT 1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	k, err := scanKey(tx.QueryRow(ctx, q, agent))
	if errors.Is(err, pgx.ErrNoRows) {
		return k, false, nil
	}
	return k, err == nil, err
}

// agentPermissions validates and normalises the permissions of a sync: declared, not owner-only, sorted, unique.
func (s *service) agentPermissions(in []string) ([]string, error) {
	declared := s.rbac.Declared()
	out := make([]string, 0, len(in))
	for _, p := range in {
		if !slices.Contains(declared, p) {
			return nil, apperr.Invalid("unknown permission", apperr.Field("permissions", "invalid_permission", "no module declares "+p))
		}
		if !setOf([]string{p}).Allows(p) { // the admin role's denies: owner-only rights never travel on an agent
			return nil, apperr.Invalid("owner-only permission", apperr.Field("permissions", "invalid_permission",
				p+" is the owner's alone and is never given to an agent"))
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	if len(out) > 100 {
		return nil, apperr.Invalid("too many permissions", apperr.Field("permissions", "too_many", "at most 100"))
	}
	return out, nil
}

// personAccess is the current access of the person behind an agent (nil when by is nil: an operator tool). It refuses
// a person who left the workspace, was disabled, or — while the access list is on — was taken off it.
func (s *service) personAccess(ctx context.Context, tenantID uuid.UUID, by *uuid.UUID, code string) (*membershipState, error) {
	if by == nil {
		return nil, nil
	}
	st, err := authenticator{s: s}.state(ctx, *by, tenantID)
	if err != nil {
		return nil, err
	}
	if !st.UserFound || st.UserOff || !st.Found || st.Disabled || st.TenantGone || (!st.Admin && !st.Listed && s.allowlistOn(ctx)) {
		return nil, apperr.Forbidden(code, "the person who set up the autopilot no longer has access to the workspace; an owner or admin enables its actions again")
	}
	return &st, nil
}

func (a agentPrincipals) SyncAgent(ctx context.Context, tenantID uuid.UUID, in contracts.AgentSync) (contracts.AgentPrincipal, bool, error) {
	s := a.s
	if !agentRe.MatchString(in.Agent) {
		return contracts.AgentPrincipal{}, false, apperr.Invalid("invalid agent", apperr.Field("agent", "invalid", "a lower-case id such as pilot"))
	}
	perms, err := s.agentPermissions(in.Permissions)
	if err != nil {
		return contracts.AgentPrincipal{}, false, err
	}
	person, err := s.personAccess(ctx, tenantID, in.By, "permission_denied")
	if err != nil {
		return contracts.AgentPrincipal{}, false, err
	}
	if person != nil { // never more than whoever gives the agent its rights
		have := s.rbac.ForRoles(person.Roles)
		for _, p := range perms {
			if !have.Allows(p) {
				return contracts.AgentPrincipal{}, false, apperr.Forbidden("permission_denied",
					"you cannot give the autopilot "+p+": you do not hold it yourself").WithMeta("permission", p)
			}
		}
	}
	var slug string
	if err := s.d.DB.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT slug FROM platform.tenants WHERE id=$1`, tenantID).Scan(&slug)
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return contracts.AgentPrincipal{}, false, apperr.NotFound("workspace", tenantID)
		}
		return contracts.AgentPrincipal{}, false, err
	}
	now := s.d.Clock.Now()
	var out APIKeyView
	ok := false
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, found, err := s.st.latestAgentRow(ctx, tx, in.Agent, true)
		if err != nil {
			return err
		}
		if found && cur.RevokedAt == nil {
			out, ok = cur, true
			// the giver becomes the person the principal is narrowed to: the last one to give it its rights (who holds
			// every one of them now, checked above), so a principal whose earlier giver left works again and an action
			// a later owner switched on is not cut back to the first giver's role. An operator tool keeps the giver; a
			// sync back after a rolled-back change puts back the giver it had (in.Giver).
			giver := cur.CreatedBy
			if in.By != nil {
				giver = in.By
			} else if in.Giver != nil {
				giver = in.Giver
			}
			sameGiver := (giver == nil) == (cur.CreatedBy == nil) && (giver == nil || *giver == *cur.CreatedBy)
			if slices.Equal(cur.AgentPermissions, perms) && sameGiver {
				return nil
			}
			if _, err := tx.Exec(ctx, `UPDATE identity.api_keys SET agent_permissions=$2, agent_updated_at=$3, created_by=$4 WHERE id=$1`,
				cur.ID, perms, now, giver); err != nil {
				return err
			}
			out.AgentPermissions, out.AgentUpdatedAt, out.CreatedBy = perms, &now, giver
			return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.agent.permissions_changed", Resource: "identity.api_key",
				ResourceID: cur.ID.String(), Before: map[string]any{"permissions": cur.AgentPermissions, "given_by": cur.CreatedBy},
				After: map[string]any{"agent": in.Agent, "permissions": perms, "given_by": giver, "reason": truncate(in.Reason, 300)}})
		}
		if len(perms) == 0 { // nothing enabled and no principal: none is made
			return nil
		}
		gen, err := auth.GenerateAPIKey() // only its digest is kept, as a hash nobody holds the secret of
		if err != nil {
			return err
		}
		k := APIKeyView{ID: ids.New(), Name: truncate(in.Agent+"@"+slug, 100), Prefix: agentKeyPrefix, Roles: []string{},
			Scopes: []string{ScopeRead, ScopeWrite}, CreatedBy: in.By, CreatedAt: now, Agent: in.Agent, AgentPermissions: perms, AgentUpdatedAt: &now}
		if err := s.st.insertKey(ctx, tx, tenantID, k, agentHashMark+gen.Hash); err != nil {
			var pe *pgconn.PgError
			if errors.As(err, &pe) && pe.Code == "23505" {
				return apperr.Conflict("agent_sync_conflict", "the autopilot's access was being changed at the same time; try again")
			}
			return err
		}
		k.decorate()
		out, ok = k, true
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{Action: "identity.agent.created", Resource: "identity.api_key", ResourceID: k.ID.String(),
			After: map[string]any{"agent": in.Agent, "name": k.Name, "permissions": perms, "reason": truncate(in.Reason, 300)}}); err != nil {
			return err
		}
		return s.d.Bus.PublishTx(ctx, tx, mustEvent(tenantID, EventAPIKeyCreated, k.ID.String(),
			map[string]any{"api_key_id": k.ID, "name": k.Name, "roles": k.Roles, "scopes": k.Scopes, "kind": KeyKindAgent}))
	})
	if err != nil || !ok {
		return contracts.AgentPrincipal{}, false, err
	}
	return out.agentPrincipal(tenantID, out.AgentPermissions, keyBranches(nil, person)), true, nil
}

func (a agentPrincipals) ActiveAgent(ctx context.Context, tenantID uuid.UUID, agent string) (contracts.AgentPrincipal, error) {
	s := a.s
	if !agentRe.MatchString(agent) {
		return contracts.AgentPrincipal{}, apperr.BadRequest("invalid_agent", "a lower-case agent id such as pilot")
	}
	var k APIKeyView
	var found bool
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		k, found, err = s.st.latestAgentRow(ctx, tx, agent, false)
		return err
	}); err != nil {
		return contracts.AgentPrincipal{}, err
	}
	switch {
	case !found:
		return contracts.AgentPrincipal{}, apperr.Conflict("agent_not_set_up", "the autopilot has no access in this workspace yet: enable one of its actions first")
	case k.RevokedAt != nil:
		return contracts.AgentPrincipal{}, apperr.Forbidden("agent_revoked", "the autopilot's access was revoked on the API keys page: it can do nothing until an owner or admin enables an action again")
	}
	person, err := s.personAccess(ctx, tenantID, k.CreatedBy, "agent_creator_lost_access")
	if err != nil {
		return contracts.AgentPrincipal{}, err
	}
	eff := setOf(k.AgentPermissions) // owner-only rights dropped even if a row held one
	if person != nil {
		eff = intersect(eff, s.rbac.ForRoles(person.Roles))
	}
	perms := make([]string, 0, len(k.AgentPermissions))
	for _, p := range eff.Keys() {
		if p != "*" && slices.Contains(k.AgentPermissions, p) {
			perms = append(perms, p)
		}
	}
	authenticator{s: s}.touch(ctx, k.ID, tenantID)
	// the giver's current branches (B2): never a branch the person who gave the agent its rights cannot reach
	return k.agentPrincipal(tenantID, perms, keyBranches(k.BranchIDs, person)), nil
}

func (a agentPrincipals) LatestAgent(ctx context.Context, tenantID uuid.UUID, agent string) (contracts.AgentPrincipal, bool, error) {
	if !agentRe.MatchString(agent) {
		return contracts.AgentPrincipal{}, false, apperr.BadRequest("invalid_agent", "a lower-case agent id such as pilot")
	}
	var k APIKeyView
	var found bool
	err := a.s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		k, found, err = a.s.st.latestAgentRow(ctx, tx, agent, false)
		return err
	})
	if err != nil || !found {
		return contracts.AgentPrincipal{}, false, err
	}
	// the branches it reaches are its giver's current ones (shown, never a refusal here: ActiveAgent refuses)
	branches := k.BranchIDs
	if k.CreatedBy != nil {
		if st, err := (authenticator{s: a.s}).state(ctx, *k.CreatedBy, tenantID); err == nil && st.Found {
			branches = keyBranches(k.BranchIDs, &st)
		}
	}
	return k.agentPrincipal(tenantID, k.AgentPermissions, branches), true, nil
}
