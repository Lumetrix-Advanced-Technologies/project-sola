package pilot

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/cache"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Execute runs one catalogue action as the agent principal (the runtime, runtime.go, calls execute itself).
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

// ResetEnabled puts the owner policies' gate back after SetEnabled.
func (m *Module) ResetEnabled() { m.svc.enabled = m.svc.policyActions }

// Request is the call an action's input becomes (path, body).
func (a *Action) Request(input map[string]any) (string, map[string]any, error) {
	return a.request(input)
}

// Decide applies the owner policy of an action and branch to one proposal, given the day's usage of the workspace and
// of the branch given here instead of counted from the proposals (the runtime's decideIn counts them).
func (m *Module) Decide(ctx context.Context, tenantID uuid.UUID, code string, branchID *uuid.UUID, amount *money.Amount,
	usage, branchUsage Usage) (Decision, Policy, error) {
	s := m.svc
	a, ok := ActionByCode(code)
	if !ok {
		return Decision{}, Policy{}, errUnknownAction(code)
	}
	cur, _, loc, err := s.workspace(ctx, tenantID)
	if err != nil {
		return Decision{}, Policy{}, err
	}
	rows, err := s.policyRows(ctx, tenantID)
	if err != nil {
		return Decision{}, Policy{}, err
	}
	pol := resolvePolicy(rows, code, branchID, cur)
	env := Env{Loc: loc, Usage: usage, BranchUsage: branchUsage}
	if m := pol.EffectiveMode(); m == ModeAct || m == ModeDryRun { // the modes whose outcome may be "act"
		if env.ActEntitled, err = s.actEntitled(ctx, tenantID); err != nil {
			return Decision{}, Policy{}, err
		}
	}
	return pol.Decide(a, amount, s.d.Clock.Now(), env), pol, nil
}

// Catalogue returns the catalogue in its order (the entries are shared: never change them).
func Catalogue() []*Action { return append([]*Action(nil), catalogue...) }

// ResolvePolicy is resolvePolicy.
func ResolvePolicy(rows []Policy, action string, branchID *uuid.UUID, currency string) Policy {
	return resolvePolicy(rows, action, branchID, currency)
}

// DryRunDone is Policy.dryRunDone.
func (p Policy) DryRunDone(now time.Time) bool { return p.dryRunDone(now) }

// HandleEvent delivers one event to a rule's handler directly, as a redelivery would (no inbox in between).
func (m *Module) HandleEvent(ctx context.Context, ruleName string, e events.Event) error {
	r, ok := ruleByName(ruleName)
	if !ok {
		return errUnknownAction(ruleName)
	}
	return m.svc.onEvent(ctx, r, e)
}

// RunExecute runs the job pilot.execute for one proposal (as its job would, first attempt of six).
func (m *Module) RunExecute(ctx context.Context, tenantID, proposalID uuid.UUID) error {
	tid := tenantID
	return m.svc.runExecute(ctx, jobs.Job{Kind: JobExecute, TenantID: &tid, Payload: jobs.MustJSON(executeJob{ProposalID: proposalID}),
		Attempts: 1, MaxAttempts: 6})
}

// RunExecuteAttempt runs the job pilot.execute for one proposal as its attempt of max would.
func (m *Module) RunExecuteAttempt(ctx context.Context, tenantID, proposalID uuid.UUID, attempt, max int) error {
	tid := tenantID
	return m.svc.runExecute(ctx, jobs.Job{Kind: JobExecute, TenantID: &tid, Payload: jobs.MustJSON(executeJob{ProposalID: proposalID}),
		Attempts: attempt, MaxAttempts: max})
}

// SetOrders replaces sales' Orders port for the rules until the returned restore runs.
func (m *Module) SetOrders(o contracts.Orders) (restore func()) {
	prev := m.svc.orders
	m.svc.orders = o
	return func() { m.svc.orders = prev }
}

// FailAfterPolicySync makes every policy write fail right after it synced the agent principal (as a failed audit row
// would) until the returned restore runs.
func (m *Module) FailAfterPolicySync(err error) (restore func()) {
	m.svc.afterPolicySync = func() error { return err }
	return func() { m.svc.afterPolicySync = nil }
}

// PauseAfterPolicySync makes the next policy writes wait right after they synced the agent principal (holding the
// policy lock): each says so on inside, then waits for release. restore puts the hook back.
func (m *Module) PauseAfterPolicySync(inside chan<- struct{}, release <-chan struct{}) (restore func()) {
	m.svc.afterPolicySync = func() error {
		inside <- struct{}{}
		<-release
		return nil
	}
	return func() { m.svc.afterPolicySync = nil }
}

// RolledBackSync syncs the agent principal as a policy write by by enabling exactly enabled would, as if that write
// then rolled back (no policy changes); reconcile is what the write does next (reconcileAgent).
func (m *Module) RolledBackSync(ctx context.Context, tenantID, by uuid.UUID, enabled ...string) (reconcile func(), err error) {
	cur, err := m.svc.policyActions(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	was, err := m.svc.syncForPolicies(ctx, tenantID, httpx.Principal{TenantID: tenantID, UserID: by}, cur, enabled)
	if err != nil {
		return nil, err
	}
	return func() { m.svc.reconcileAgent(ctx, tenantID, was) }, nil
}

// Claim is the execute job's first step alone: a crash right after it leaves the proposal executing.
func (m *Module) Claim(ctx context.Context, tenantID, proposalID uuid.UUID) (Proposal, bool, error) {
	return m.svc.claim(ctx, tenantID, proposalID)
}

// ReplayWindow is how long an interrupted execution may be resumed.
const ReplayWindow = replayWindow

// ExpireApprovals is the expiry job's sweep (pilot.expire_approvals) at the clock's now.
func (m *Module) ExpireApprovals(ctx context.Context) error {
	return m.svc.expireApprovals(ctx, m.svc.d.Clock.Now())
}

// DecideToken is the token of an approver's link (signed with the link secret).
func (m *Module) DecideToken(tenantID, linkID uuid.UUID, expiresAt time.Time) string {
	return m.svc.decideToken(tenantID, linkID, expiresAt)
}

// SetRates replaces the execution rates (task C7) until the returned restore runs.
func SetRates(action, global cache.Rate) (restore func()) {
	pa, pg := actionRate, globalRate
	actionRate, globalRate = action, global
	return func() { actionRate, globalRate = pa, pg }
}

// FanOutDigests is the digest's hourly fan-out at the clock's now: how many workspaces' digests it enqueued.
func (m *Module) FanOutDigests(ctx context.Context) (int, error) {
	return m.svc.fanOutDigests(ctx, m.svc.d.Clock.Now())
}

// StopToken is the token of a person's stop link (the digest's).
func (m *Module) StopToken(tenantID, userID uuid.UUID, expiresAt time.Time) string {
	return m.svc.signedToken(purposeStopLink, tenantID, userID, expiresAt)
}

// RunAnomaly runs the job pilot.anomaly for one paused policy (as a retry of its job would).
func (m *Module) RunAnomaly(ctx context.Context, tenantID, policyID, proposalID uuid.UUID) error {
	tid := tenantID
	return m.svc.runAnomaly(ctx, jobs.Job{Kind: JobAnomaly, TenantID: &tid, Payload: jobs.MustJSON(anomalyJob{PolicyID: policyID, ProposalID: proposalID}),
		Attempts: 2, MaxAttempts: 6})
}

// BreakGlobalFlagRead makes the policies-off gate's read of pilot.enabled's global row fail (a query on a column that
// does not exist, in the gate's own transaction, after the policies were counted); the returned func puts it back.
func BreakGlobalFlagRead() (restore func()) {
	q := globalFlagQuery
	globalFlagQuery = `SELECT no_such_column FROM platform.feature_flags WHERE key = $1 AND tenant_id IS NULL`
	return func() { globalFlagQuery = q }
}
