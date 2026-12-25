package pilot

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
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

// SetEnabled stands in for the owner policies of task C3: the actions switched on for execution in every workspace.
// The tests set it apart from SyncAgent, so a principal holding a permission whose action is off can be tested.
func (m *Module) SetEnabled(codes ...string) {
	codes = append([]string(nil), codes...)
	m.svc.enabled = func(context.Context, uuid.UUID) ([]string, error) { return codes, nil }
}

// Request is the call an action's input becomes (path, body).
func (a *Action) Request(input map[string]any) (string, map[string]any, error) {
	return a.request(input)
}
