package pilot

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// The executor (tasks C1 and C2): one catalogue action, as the workspace's agent principal, through the app's own
// router in process — the pattern of connect's MCP tools (connect/mcp.go rest) — so the module guard, kill switches,
// RBAC (the principal's exact permissions), the branch scope, validation, idempotency and the module's own audit
// apply exactly as for a person. Every row the call writes carries actor type "agent" (audit.ActorAgent, "agent:<id>")
// and the request id "pilot:<proposal id>"; the executor adds one pilot.action.executed row of its own with the
// outcome, never the input (it may hold customer data). It never writes another module's tables.

// maxResult is the most of a command's answer kept on the outcome.
const maxResult = 64 << 10

// AuditExecuted / AuditRefused are the executor's own audit actions.
const (
	AuditExecuted = "pilot.action.executed"
	AuditRefused  = "pilot.action.refused"
)

// memWriter is an in-memory http.ResponseWriter for the in-process call.
type memWriter struct {
	h      http.Header
	status int
	buf    bytes.Buffer
}

func (w *memWriter) Header() http.Header { return w.h }
func (w *memWriter) WriteHeader(s int) {
	if w.status == 0 {
		w.status = s
	}
}
func (w *memWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.buf.Write(b)
}

// execute runs one catalogue action for a proposal. A refusal before the call (unknown action, invalid input, the
// autopilot off or killed, the action not switched on by its policy, no or a revoked agent principal) is an error and is audited as pilot.action.refused; a
// call the command refused or failed is an Outcome with OK false (its status and problem code), audited with the rest.
func (s *service) execute(ctx context.Context, tenantID uuid.UUID, req ExecRequest) (Outcome, error) {
	out := Outcome{Action: req.Action, ProposalID: req.ProposalID, RequestID: RequestIDOf(req.ProposalID), At: s.d.Clock.Now()}
	refuse := func(err error) (Outcome, error) {
		ae := apperr.From(err)
		out.Error = &CallError{Status: ae.Status(), Code: ae.Code, Message: ae.Message, Fields: ae.Fields}
		if req.ProposalID != uuid.Nil { // a call without a proposal is a programming error, not an autopilot step
			s.audit(ctx, tenantID, nil, AuditRefused, out)
		}
		return out, err
	}
	if req.ProposalID == uuid.Nil {
		return refuse(apperr.BadRequest("proposal_required", "every autopilot action belongs to a proposal"))
	}
	a, ok := ActionByCode(req.Action)
	if !ok {
		return refuse(errUnknownAction(req.Action))
	}
	if req.Input == nil {
		req.Input = map[string]any{}
	}
	path, body, err := a.request(req.Input)
	if err != nil {
		return refuse(err)
	}
	if err := s.d.RefuseIfKilled(ctx, tenantID); err != nil {
		return refuse(err)
	}
	if !s.d.Flags.Enabled(ctx, tenantID, FlagEnabled) {
		return refuse(apperr.Forbidden("pilot_disabled", "the autopilot is switched off for this workspace (pilot.enabled)"))
	}
	// the action's own policy, not the permission: one permission may cover several actions (enabledActions)
	if on, err := s.isEnabled(ctx, tenantID, a.Code); err != nil {
		return refuse(err)
	} else if !on {
		return refuse(apperr.Forbidden("action_not_enabled", "the owner has not switched this action on for the autopilot").WithMeta("action", a.Code))
	}
	if s.self == nil {
		return refuse(apperr.Unavailable("pilot_unavailable", "the autopilot is not wired to the API"))
	}
	ap, err := s.agents()
	if err != nil {
		return refuse(err)
	}
	agent, err := ap.ActiveAgent(ctx, tenantID, Agent) // every time: a revocation on the keys page applies at once
	if err != nil {
		return refuse(err)
	}
	out.AgentID = &agent.ID
	p := principalOf(agent)

	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return refuse(err)
		}
		rd = bytes.NewReader(b)
	}
	// a fresh chi routing context (an outer request's must not leak into the inner routing) and the agent's principal
	cctx := context.WithValue(ctx, chi.RouteCtxKey, (*chi.Context)(nil))
	cctx = httpx.WithPrincipal(cctx, p)
	hreq, err := http.NewRequestWithContext(cctx, a.Method, path, rd)
	if err != nil {
		return refuse(err)
	}
	hreq.RemoteAddr = "127.0.0.1:0" // in process
	hreq.Header.Set(httpx.HeaderRequestID, out.RequestID)
	hreq.Header.Set(httpx.HeaderIdempotencyKey, IdempotencyKeyOf(req.ProposalID))
	if body != nil {
		hreq.Header.Set("Content-Type", "application/json")
	}
	w := &memWriter{h: http.Header{}}
	s.self().ServeHTTP(w, hreq)
	if w.status == 0 {
		w.status = http.StatusOK
	}
	out.Status, out.Replayed = w.status, w.h.Get(httpx.HeaderReplayed) == "true"
	if w.status < 300 {
		out.OK = true
		if b := bytes.TrimSpace(w.buf.Bytes()); len(b) > 0 && len(b) <= maxResult && json.Valid(b) {
			out.Result = json.RawMessage(b)
		}
	} else {
		var prob struct {
			Code       string              `json:"code"`
			Detail     string              `json:"detail"`
			Title      string              `json:"title"`
			Errors     []apperr.FieldError `json:"errors"`
			Permission string              `json:"permission"`
		}
		_ = json.Unmarshal(w.buf.Bytes(), &prob)
		msg := prob.Detail
		if msg == "" {
			msg = prob.Title
		}
		if prob.Code == "" {
			prob.Code = "error"
		}
		if w.status >= 500 && w.status != http.StatusServiceUnavailable && w.status != http.StatusBadGateway {
			msg = "the command could not complete; it can be tried again later"
		}
		out.Error = &CallError{Status: w.status, Code: prob.Code, Message: msg, Fields: prob.Errors, Permission: prob.Permission}
	}
	s.audit(cctx, tenantID, &p, AuditExecuted, out)
	return out, nil
}

// audit records the executor's own row: actor the agent principal (or the pilot system actor for a refusal before
// one was resolved), resource the proposal, request id "pilot:<proposal id>". Never the input. Best effort: a failure
// is logged and never undoes what the command did.
func (s *service) audit(ctx context.Context, tenantID uuid.UUID, p *httpx.Principal, action string, out Outcome) {
	ctx = context.WithoutCancel(ctx)
	actor := audit.System(ModuleID)
	if p != nil {
		actor = p.Actor()
	}
	outcome := "ok"
	after := map[string]any{"action": out.Action, "proposal_id": out.ProposalID, "status": out.Status, "replayed": out.Replayed}
	switch {
	case action == AuditRefused:
		outcome = "refused"
	case !out.OK && out.Status == http.StatusForbidden:
		outcome = "refused"
	case !out.OK:
		outcome = "failed"
	}
	after["outcome"] = outcome
	if out.Error != nil {
		after["error_code"] = out.Error.Code
		if out.Error.Permission != "" {
			after["permission"] = out.Error.Permission
		}
	}
	if out.AgentID != nil {
		after["agent_id"] = *out.AgentID
	}
	if a, ok := ActionByCode(out.Action); ok {
		after["money_out"] = a.MoneyOut
	}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		return s.d.Audit.Record(ctx, tx, audit.Entry{Actor: actor, Action: action, Resource: "pilot.proposal",
			ResourceID: out.ProposalID.String(), After: after, RequestID: out.RequestID})
	})
	if err != nil {
		s.d.Log.Error("pilot: audit the action", "action", out.Action, "proposal_id", out.ProposalID, "err", err)
	}
}
