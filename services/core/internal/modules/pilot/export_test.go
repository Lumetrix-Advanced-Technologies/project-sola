package pilot

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Execute runs one catalogue action as the agent principal (the runtime of task C4 calls execute itself).
func (m *Module) Execute(ctx context.Context, tenantID uuid.UUID, req ExecRequest) (Outcome, error) {
	return m.svc.execute(ctx, tenantID, req)
}

// SyncAgent gives the agent principal exactly the permissions of the enabled actions (the policies of task C3 call
// syncAgent themselves).
func (m *Module) SyncAgent(ctx context.Context, tenantID, by uuid.UUID, enabled ...string) (*contracts.AgentPrincipal, error) {
	return m.svc.syncAgent(ctx, tenantID, by, enabled, "")
}

// SetEnabled replaces the owner policies' gate (task C3) with a fixed list: the actions switched on for execution in
// every workspace. The tests set it apart from SyncAgent, so a principal holding a permission whose action is off can
// be tested.
func (m *Module) SetEnabled(codes ...string) {
	codes = append([]string(nil), codes...)
	m.svc.enabled = func(context.Context, uuid.UUID) ([]string, error) { return codes, nil }
}

// Request is the call an action's input becomes (path, body).
func (a *Action) Request(input map[string]any) (string, map[string]any, error) {
	return a.request(input)
}

// Decide applies the owner policy of an action and branch to one proposal, given the day's usage of the workspace and
// of the branch (the runtime of task C4 calls decide).
func (m *Module) Decide(ctx context.Context, tenantID uuid.UUID, code string, branchID *uuid.UUID, amount *money.Amount,
	usage, branchUsage Usage) (Decision, Policy, error) {
	return m.svc.decide(ctx, tenantID, code, branchID, amount, usage, branchUsage)
}

// ResolvePolicy is resolvePolicy.
func ResolvePolicy(rows []Policy, action string, branchID *uuid.UUID, currency string) Policy {
	return resolvePolicy(rows, action, branchID, currency)
}

// DryRunDone is Policy.dryRunDone.
func (p Policy) DryRunDone(now time.Time) bool { return p.dryRunDone(now) }
