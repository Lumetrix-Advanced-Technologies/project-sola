package pilot

import (
	"net/http"
	"slices"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// routes mounts /v1/pilot. There is no route that executes an action: the autopilot acts only on its own proposals
// (task C4, made by its rules from events) and their approvals (task C5: a person approves a proposal, never names an
// action), never on a request naming an action. The
// owner policies (task C3) are read with pilot.read and written with pilot.policy.manage by a person (policies.go);
// the proposals are read with pilot.read (proposals.go).
func (m *Module) routes(r chi.Router) {
	read := httpx.Require(PermRead)
	r.With(read).Get("/actions", httpx.H(m.listActions))
	r.With(read).Get("/agent", httpx.H(m.getAgent))
	manage := httpx.Require(PermPolicyManage)
	r.With(read).Get("/policies", httpx.H(m.listPolicies))
	r.With(manage).Put("/policies/{action}", httpx.H(m.putPolicy))
	r.With(manage).Delete("/policies/{action}", httpx.H(m.deletePolicy))
	r.With(read).Get("/proposals", httpx.H(m.listProposals))
	r.With(read).Get("/proposals/{id}", httpx.H(m.getProposal))
	// the approvals inbox (task C5, approvals.go): deciding needs pilot.approve AND the action's own permission, a
	// person, the proposal's branch, and two-step login for money out above the two-step threshold
	approve := httpx.Require(PermApprove)
	r.With(read).Get("/approvals", httpx.H(m.listApprovals))
	r.With(read).Get("/approvals/{id}", httpx.H(m.getApproval))
	r.With(approve).Post("/approvals/{id}/approve", httpx.H(m.decideApproval(true)))
	r.With(approve).Post("/approvals/{id}/reject", httpx.H(m.decideApproval(false)))
	// the dry run's shadow log (task C6, shadow.go)
	r.With(read).Get("/shadow", httpx.H(m.getShadow))
	// the safety stops (task C7, safety.go): the one-tap stop (pilot.stop), its release (an owner) and resuming an
	// action the anomaly stop paused (as for switching it on)
	r.With(httpx.Require(PermStop)).Post("/stop", httpx.H(m.postStop))
	r.With(httpx.Require(PermStop)).Post("/release", httpx.H(m.postRelease))
	r.With(manage).Post("/policies/{action}/resume", httpx.H(m.resumePolicy))
}

func (m *Module) getShadow(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	days := 0
	if v := r.URL.Query().Get("days"); v != "" {
		if days, err = strconv.Atoi(v); err != nil || days < 1 {
			return apperr.Invalid("invalid filter", apperr.Field("days", "invalid", "1 to 30"))
		}
	}
	v, err := m.svc.shadow(r.Context(), tid, httpx.MustPrincipal(r.Context()), days, r.URL.Query().Get("action"))
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) postStop(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in StopInput
	if r.ContentLength > 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	if len(in.Reason) > 500 {
		return apperr.Invalid("invalid input", apperr.Field("reason", "too_long", "at most 500 characters"))
	}
	v, err := m.svc.stop(r.Context(), tid, httpx.MustPrincipal(r.Context()), StopViaConsole, in.Reason)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) postRelease(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.release(r.Context(), tid, httpx.MustPrincipal(r.Context()))
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) resumePolicy(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.resumePolicy(r.Context(), tid, httpx.MustPrincipal(r.Context()), chi.URLParam(r, "action"))
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) listApprovals(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.listApprovals(r.Context(), tid, httpx.MustPrincipal(r.Context()), r.URL.Query().Get("status"))
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) getApproval(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		return apperr.NotFound("pilot.approval", chi.URLParam(r, "id"))
	}
	v, err := m.svc.getApproval(r.Context(), tid, httpx.MustPrincipal(r.Context()), id)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

// DecideInput is POST /v1/pilot/approvals/{id}/approve and /reject (the body is optional).
type DecideInput struct {
	Reason string `json:"reason"`
}

func (m *Module) decideApproval(approve bool) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		tid, err := httpx.TenantID(r.Context())
		if err != nil {
			return err
		}
		id, err := uuid.Parse(chi.URLParam(r, "id"))
		if err != nil {
			return apperr.NotFound("pilot.approval", chi.URLParam(r, "id"))
		}
		var in DecideInput
		if r.ContentLength > 0 {
			if err := httpx.Decode(r, &in); err != nil {
				return err
			}
		}
		if len(in.Reason) > 500 {
			return apperr.Invalid("invalid input", apperr.Field("reason", "too_long", "at most 500 characters"))
		}
		v, err := m.svc.decideApproval(r.Context(), tid, httpx.MustPrincipal(r.Context()), id,
			decision{approve: approve, via: ViaConsole, reason: in.Reason})
		if err != nil {
			return err
		}
		return httpx.OK(w, v)
	}
}

func (m *Module) listProposals(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := ProposalFilter{Status: q.Get("status"), Action: q.Get("action"), Rule: q.Get("rule")}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			return apperr.Invalid("invalid filter", apperr.Field("limit", "invalid", "1 to 200"))
		}
		f.Limit = n
	}
	if v := q.Get("before"); v != "" {
		c, ok := ParseCursor(v)
		if !ok {
			return apperr.Invalid("invalid filter", apperr.Field("before", "invalid", "a page's next_before"))
		}
		f.Before = &c
	}
	v, err := m.svc.listProposals(r.Context(), tid, httpx.MustPrincipal(r.Context()), f)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) getProposal(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		return apperr.NotFound("pilot.proposal", chi.URLParam(r, "id"))
	}
	v, err := m.svc.getProposal(r.Context(), tid, httpx.MustPrincipal(r.Context()), id)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) listPolicies(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	v, err := m.svc.listPolicies(r.Context(), tid, httpx.MustPrincipal(r.Context()))
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) putPolicy(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in PolicyInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	v, err := m.svc.setPolicy(r.Context(), tid, httpx.MustPrincipal(r.Context()), chi.URLParam(r, "action"), in)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) deletePolicy(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	branch, err := httpx.QueryUUID(r, "branch_id")
	if err != nil {
		return err
	}
	if err := m.svc.removePolicy(r.Context(), tid, httpx.MustPrincipal(r.Context()), chi.URLParam(r, "action"), branch); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// ActionView is one catalogue entry as GET /v1/pilot/actions lists it: the entry, whether the CALLER holds the
// permission it needs (who may approve it or switch it on, tasks C3 and C5) and whether the autopilot may run it now
// (its policy switches it on AND the active agent principal holds its permission: a permission alone never does).
type ActionView struct {
	*Action
	CallerAllowed bool `json:"caller_allowed"`
	AgentAllowed  bool `json:"agent_allowed"`
}

// AgentView is GET /v1/pilot/agent: the workspace's pilot principal (null: none yet), whether it is active, and the
// catalogue actions it may run: switched on by their policy and covered by its permissions.
type AgentView struct {
	Principal *contracts.AgentPrincipal `json:"principal"`
	Active    bool                      `json:"active"`
	Actions   []string                  `json:"actions"`
	Enabled   bool                      `json:"enabled"` // the flag pilot.enabled
}

func (m *Module) agentView(r *http.Request) (AgentView, error) {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return AgentView{}, err
	}
	a, err := m.svc.latestAgent(r.Context(), tid)
	if err != nil {
		return AgentView{}, err
	}
	v := AgentView{Principal: a, Actions: []string{}, Enabled: m.deps.Flags.Enabled(r.Context(), tid, FlagEnabled)}
	if a != nil && a.RevokedAt == nil {
		v.Active = true
		on, err := m.svc.enabled(r.Context(), tid)
		if err != nil {
			return AgentView{}, err
		}
		have := map[string]bool{}
		for _, p := range a.Permissions {
			have[p] = true
		}
		for _, act := range catalogue {
			if have[act.Permission] && slices.Contains(on, act.Code) {
				v.Actions = append(v.Actions, act.Code)
			}
		}
	}
	return v, nil
}

func (m *Module) listActions(w http.ResponseWriter, r *http.Request) error {
	p := httpx.MustPrincipal(r.Context())
	av, err := m.agentView(r)
	if err != nil {
		return err
	}
	agentHas := map[string]bool{}
	if av.Active {
		for _, code := range av.Actions {
			agentHas[code] = true
		}
	}
	out := make([]ActionView, 0, len(catalogue))
	for _, a := range catalogue {
		out = append(out, ActionView{Action: a, CallerAllowed: p.Can(a.Permission), AgentAllowed: agentHas[a.Code]})
	}
	return httpx.OK(w, map[string]any{"data": out, "agent": av})
}

func (m *Module) getAgent(w http.ResponseWriter, r *http.Request) error {
	v, err := m.agentView(r)
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}
