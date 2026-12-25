// Package pilot is the owner-controlled autopilot (owlKEEPER, public beta track C; ADR-0030): the suite runs parts of
// the business for the owner within the owner's policies, and only through the closed action catalogue.
//
// "AI proposes, core disposes" (D-1681): a proposal names a catalogue action and its input; the executor runs it as
// the workspace's AGENT PRINCIPAL (identity's "pilot@<workspace>" row with no secret, holding exactly the permissions
// of the enabled actions and never a role) through the app's own router in process, so every guard a person meets
// applies and the audit rows carry actor type "agent" and the proposal id. pilot never writes another module's schema.
//
// Layout: domain.go (constants, modes, the execution types) · catalogue.go (the action catalogue, task C1) ·
// service.go (the agent principal, task C2) · execute.go (the in-process executor) · policy.go and policies.go (the
// owner policies and Decide, task C3) · rules.go (the deterministic rules that propose, task C4) · runtime.go (the
// subscriptions, the decision step and the execute job, task C4) · proposals.go (pilot.proposals and their reads) ·
// approvals.go (pilot.approvals: the inbox, deciding, telling the approvers and the expiry, task C5) · decide.go (the
// approvers' signed links, /public/v1/pilot/decide, task C5) · shadow.go and digest.go (the dry run's shadow log and
// the daily digest, task C6) · safety.go, stoplink.go, anomaly.go and rate.go (the one-tap stop and its release, the
// digest's stop link, the anomaly stop, the execution rate, task C7) · redteam.go and gates.go (the actions red team's
// self-check and the live gates, task C9) · store.go (schema pilot) · http.go (/v1/pilot).
// Module doc: kb/architecture/modules/pilot.md.
package pilot

import (
	"context"
	"embed"
	"io/fs"
	"net/http"
	"time"

	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jobs"

	"github.com/go-chi/chi/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// Module is the pilot module.
type Module struct {
	deps *module.Deps
	svc  *service
}

// New returns the module (registered once in internal/modules/all).
func New() module.Module { return &Module{} }

// Manifest implements module.Module.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID:        ModuleID,
		Product:   "keeper",
		Name:      "owlKEEPER · Autopilot",
		Tagline:   "Runs what you allow, the way you allow it: every action from a closed list, audited, stoppable",
		Color:     "#239588",
		Version:   "0.4.0",
		Tier:      module.TierSuite,
		DependsOn: []string{"identity"},
		Permissions: []module.Permission{
			{Key: PermRead, Description: "See the autopilot's actions, its access, proposals and approvals"},
			{Key: PermPolicyManage, Description: "Switch the autopilot's actions on and off and set their limits (gives the autopilot those actions' permissions)"},
			{Key: PermApprove, Description: "Approve or reject what the autopilot proposes (the action's own permission is needed too)"},
			{Key: PermStop, Description: "Stop the autopilot at once: every action off"},
		},
		// the rules' source events (rules.go): each is a durable consumer pilot__<rule>
		Consumes: consumedTypes(),
		Flags: []module.FlagSpec{
			{Key: FlagEnabled, Description: "Run the owner-controlled autopilot for this workspace (off at launch, D-1681; every action also ships off)", Default: false},
		},
	}
}

// Migrations implements module.Module.
func (m *Module) Migrations() fs.FS { return migrationsFS }

// Init implements module.Module: builds the service and registers the runtime's execute job. identity's
// AgentPrincipals port (and the ports the rules read) are resolved at call time.
func (m *Module) Init(_ context.Context, d *module.Deps) error {
	m.deps = d
	m.svc = newService(d)
	d.Jobs.Register(JobExecute, m.svc.runExecute, jobs.WithMaxAttempts(6), jobs.WithTimeout(time.Minute))
	// the approvals (task C5, approvals.go): telling the approvers, and expiring the unanswered ones
	d.Jobs.Register(JobNotifyApproval, m.svc.runNotifyApproval, jobs.WithMaxAttempts(8), jobs.WithTimeout(time.Minute))
	d.Jobs.Register(JobExpireApprovals, m.svc.runExpireApprovals, jobs.WithMaxAttempts(3), jobs.WithTimeout(2*time.Minute))
	d.Jobs.Every(JobExpireApprovals, expireEvery)
	// the daily digest (task C6, digest.go): an hourly fan-out to the workspaces whose digest hour it is
	d.Jobs.Register(JobDigest, m.svc.runDigest, jobs.WithMaxAttempts(3), jobs.WithTimeout(5*time.Minute))
	d.Jobs.Every(JobDigest, digestEvery)
	d.Jobs.Register(JobDigestWorkspace, m.svc.runDigestWorkspace, jobs.WithMaxAttempts(6), jobs.WithTimeout(time.Minute))
	// the anomaly stop's incident, owners told and principal narrowed (task C7, anomaly.go)
	d.Jobs.Register(JobAnomaly, m.svc.runAnomaly, jobs.WithMaxAttempts(8), jobs.WithTimeout(time.Minute))
	return nil
}

// Subscriptions implements module.Subscriber: one durable consumer per deterministic rule (task C4, runtime.go).
func (m *Module) Subscriptions() []events.Subscription {
	out := make([]events.Subscription, 0, len(rules))
	for _, r := range rules {
		out = append(out, events.Subscription{Name: r.Name, Types: r.Types, MaxAttempts: 8,
			Handler: func(ctx context.Context, e events.Event) error { return m.svc.onEvent(ctx, r, e) }})
	}
	return out
}

// Routes implements module.Router (mounted at /v1/pilot).
func (m *Module) Routes(r chi.Router) { m.routes(r) }

// PublicRoutes (decide.go) implements module.PublicRouter (mounted at /public/v1/pilot): the approvers' links.

// RootRoutes is called by the app wiring with the finished router: pilot mounts nothing outside /v1, it keeps self to
// execute catalogue actions through the router in process (as connect's MCP tools do, ADR-0025 §6).
func (m *Module) RootRoutes(_ chi.Router, self func() http.Handler) {
	if m.svc != nil {
		m.svc.self = self
	}
}

// Health implements module.HealthChecker: the database, identity's agent principals and the in-process router.
func (m *Module) Health(ctx context.Context) module.Health {
	d := m.deps
	if d == nil {
		return module.Health{Status: module.HealthDown, Details: map[string]any{"error": "not initialised"}}
	}
	details := map[string]any{
		"agent_principals": ports.Has[contracts.AgentPrincipals](d.Ports),
		"router":           m.svc.self != nil,
		"catalogue":        len(catalogue),
		"rules":            len(rules),
		"note":             "the autopilot acts only through its catalogue, as its agent principal (D-1681)",
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := d.DB.Ping(pctx); err != nil {
		details["db"] = err.Error()
		return module.Health{Status: module.HealthDown, Details: details}
	}
	details["db"] = "ok"
	if !details["agent_principals"].(bool) || !details["router"].(bool) {
		return module.Health{Status: module.HealthDegraded, Details: details}
	}
	return module.Health{Status: module.HealthOK, Details: details}
}
