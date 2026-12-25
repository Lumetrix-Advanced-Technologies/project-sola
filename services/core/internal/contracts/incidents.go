// Owned by module ops (public beta, track C7; ADR-0030 §7). Consumers must not edit; request changes from the owner.
// Added 2026-12-25; additive.

package contracts

import (
	"context"

	"github.com/google/uuid"
)

// Incidents is provided by ops: a business module asks the control plane to open an operational incident for the
// operators (platform.incidents, listed on the ops Incidents page). ops validates it, writes it in its own platform
// transaction with source "module", audits ops.incident.opened and publishes the ops.incident.opened event, exactly as
// for an operator's incident; the module never writes platform tables itself. The autopilot's anomaly stop (module
// pilot) opens one when it pauses an action. Resolve it lazily (ports.Get at call time); a caller must not fail its
// own safety step when ops is absent: the pause holds without the incident.
type Incidents interface {
	OpenIncident(ctx context.Context, in IncidentReport) (IncidentRef, error)
}

// IncidentReport is one incident a module opens. TenantID is the workspace it concerns (nil: platform-wide); ModuleID
// the module it is about (a registered module); Severity sev1..sev4 (default sev3). Title and Summary are plain text
// for operators: ids, counts and amounts, never a customer's personal data or a secret. Key, when set, makes the call
// idempotent: ops keeps it with the incident (under the module) and a second report with the same module and key
// returns the incident already opened, unchanged, instead of opening another (a job retried after its first attempt
// opened one). At most 200 characters.
type IncidentReport struct {
	TenantID *uuid.UUID
	ModuleID string
	Title    string
	Severity string
	Summary  string
	Key      string
}

// IncidentRef is the incident opened: its id and code ("INC-0007").
type IncidentRef struct {
	ID   uuid.UUID `json:"id"`
	Code string    `json:"code"`
}
