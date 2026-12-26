package pilot

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// ModuleID is the module's id (schema pilot, routes /v1/pilot).
const ModuleID = "pilot"

// Permissions (manifest).
const (
	PermRead         = "pilot.read"          // the catalogue, the agent principal, proposals and approvals
	PermPolicyManage = "pilot.policy.manage" // switch actions on and off, set their limits (task C3)
	PermApprove      = "pilot.approve"       // approve or reject what the autopilot proposes (task C5; the action's own permission too)
	PermStop         = "pilot.stop"          // stop the autopilot at once (task C7)
)

// FlagEnabled switches the autopilot on per workspace. Off at launch (D-1681): nothing runs while it is off.
const FlagEnabled = "pilot.enabled"

// Agent is the agent id of the autopilot's principal (identity.api_keys.agent, contracts.AgentPrincipals).
const Agent = "pilot"

// PilotMode is one of the constants below.
type PilotMode = string

// Modes of an action's owner policy (ADR-0030; the policies themselves are task C3). Every action ships "off" and
// needs seven dry-run days before "act" (D-1681).
const (
	ModeOff     PilotMode = "off"
	ModeDryRun  PilotMode = "dry_run" // records what it would have done, executes nothing
	ModeSuggest PilotMode = "suggest" // shows the proposal; a person runs it
	ModeApprove PilotMode = "approve" // runs after a person approves it
	ModeAct     PilotMode = "act"     // runs and reports
)

// Modes lists every mode, least autonomous first.
var Modes = []string{ModeOff, ModeDryRun, ModeSuggest, ModeApprove, ModeAct}

// ExecRequest is one catalogue action to execute as the workspace's agent principal.
type ExecRequest struct {
	ProposalID uuid.UUID      // the proposal behind it (task C4): the idempotency key and the audit rows' request id
	Action     string         // a catalogue code
	Input      map[string]any // validated against the action's input schema
}

// Outcome is what one execution did. Status is the HTTP status the command answered (0 when it was refused before
// the call: unknown action, invalid input, the autopilot off, no or a revoked agent principal).
type Outcome struct {
	Action     string          `json:"action"`
	ProposalID uuid.UUID       `json:"proposal_id"`
	AgentID    *uuid.UUID      `json:"agent_id,omitempty"`
	RequestID  string          `json:"request_id"`
	Status     int             `json:"status"`
	OK         bool            `json:"ok"`
	Replayed   bool            `json:"replayed"` // the command had already run for this proposal (Idempotency-Key)
	Result     json.RawMessage `json:"result,omitempty"`
	Error      *CallError      `json:"error,omitempty"`
	At         time.Time       `json:"at"`
}

// CallError is a refused or failed command as its module answered it (problem+json), never an internal detail.
type CallError struct {
	Status  int                 `json:"status"`
	Code    string              `json:"code"`
	Message string              `json:"message"`
	Fields  []apperr.FieldError `json:"errors,omitempty"`
	// Permission is the permission a 403 permission_denied named (the agent principal does not hold it).
	Permission string `json:"permission,omitempty"`
}

// RequestIDOf is the request id of every audit row and event a proposal's execution writes: "pilot:<proposal id>".
func RequestIDOf(proposalID uuid.UUID) string { return "pilot:" + proposalID.String() }

// IdempotencyKeyOf is the Idempotency-Key a proposal's command is sent with, so a retry never runs it twice.
func IdempotencyKeyOf(proposalID uuid.UUID) string { return "pilot:" + proposalID.String() }
