package ops

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/events"
)

// Event payloads (kb/architecture/event-catalog.md §3.1). The envelope's
// tenant_id is the affected tenant (uuid.Nil = platform-wide). Payloads carry
// ids, keys and codes — never setting values (D-063) or personal data.

type killSwitchEngagedData struct {
	ModuleID     string     `json:"module_id"`
	Scope        string     `json:"scope"`
	TenantID     *uuid.UUID `json:"tenant_id"`
	Reason       string     `json:"reason"`
	IncidentCode string     `json:"incident_code,omitempty"`
	EngagedBy    string     `json:"engaged_by"`
	EngagedAt    time.Time  `json:"engaged_at"`
}

type killSwitchReleasedData struct {
	ModuleID   string     `json:"module_id"`
	Scope      string     `json:"scope"`
	TenantID   *uuid.UUID `json:"tenant_id"`
	ReleasedBy string     `json:"released_by"`
	ReleasedAt time.Time  `json:"released_at"`
}

type settingUpdatedData struct {
	ModuleID    string     `json:"module_id"`
	TenantID    *uuid.UUID `json:"tenant_id"`
	Version     int        `json:"version"`
	ChangedKeys []string   `json:"changed_keys"`
	Reset       bool       `json:"reset,omitempty"`
}

type flagChangedData struct {
	Key      string     `json:"key"`
	TenantID *uuid.UUID `json:"tenant_id"`
	Enabled  bool       `json:"enabled"`           // the value now in force at this scope
	Cleared  bool       `json:"cleared,omitempty"` // the override was removed
}

type moduleToggledData struct {
	TenantID uuid.UUID `json:"tenant_id"`
	ModuleID string    `json:"module_id"`
	By       string    `json:"by"`
}

type actionExecutedData struct {
	ModuleID  string     `json:"module_id"`
	ActionKey string     `json:"action_key"`
	Scope     string     `json:"scope"`
	TenantID  *uuid.UUID `json:"tenant_id"`
	Dangerous bool       `json:"dangerous"`
	Actor     string     `json:"actor"`
	Outcome   string     `json:"outcome"` // ok | failed
}

type tenantCreatedData struct {
	TenantID uuid.UUID `json:"tenant_id"`
	Slug     string    `json:"slug"`
	Country  string    `json:"country"`
	Currency string    `json:"currency"`
	Timezone string    `json:"timezone"`
	Plan     string    `json:"plan"`
}

type tenantStatusChangedData struct {
	TenantID uuid.UUID `json:"tenant_id"`
	From     string    `json:"from"`
	To       string    `json:"to"`
	Reason   string    `json:"reason"`
}

type incidentEventData struct {
	Code      string `json:"code"`
	Severity  string `json:"severity"`
	Status    string `json:"status"`
	ModuleID  string `json:"module_id,omitempty"`
	Draft     bool   `json:"draft,omitempty"`
	Dismissed bool   `json:"dismissed,omitempty"`
}

type tenantDataViewedData struct {
	TenantID   uuid.UUID `json:"tenant_id"`
	Actor      string    `json:"actor"`
	Resource   string    `json:"resource"`
	ResourceID string    `json:"resource_id,omitempty"`
	Reason     string    `json:"reason"`
}

func tenantOrNil(t *uuid.UUID) uuid.UUID {
	if t == nil {
		return uuid.Nil
	}
	return *t
}

// publish writes one event to the outbox inside tx.
func (s *service) publish(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, typ, subject string, data any) error {
	e, err := events.New(tenantID, typ, subject, data)
	if err != nil {
		return err
	}
	e.Source = ModuleID
	return s.d.Bus.PublishTx(ctx, tx, e)
}

func incidentData(in Incident) incidentEventData {
	return incidentEventData{Code: in.Code, Severity: in.Severity, Status: in.Status, ModuleID: in.ModuleID, Draft: in.Draft}
}
