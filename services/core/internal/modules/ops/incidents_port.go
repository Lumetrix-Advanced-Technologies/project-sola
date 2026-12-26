package ops

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/incidents"
)

// incidentsPort is contracts.Incidents (public beta C7): a business module asks ops to open an incident for the
// operators. It is ops' own createIncident with source "module" (migration 0005) and the module as the author
// ("system:<module>"): validated, audited ops.incident.opened and published as ops.incident.opened in one platform
// transaction. With a caller's key it opens one incident per module and key (migration 0006): the same report again
// returns that incident, with no second audit row or event. The autopilot's anomaly stop is its first caller
// (pilot/anomaly.go).
type incidentsPort struct{ s *service }

func (p incidentsPort) OpenIncident(ctx context.Context, in contracts.IncidentReport) (contracts.IncidentRef, error) {
	s := p.s
	input := IncidentInput{Title: in.Title, Severity: in.Severity, ModuleID: in.ModuleID, TenantID: in.TenantID, Summary: in.Summary}
	if err := input.validate(s.knownModule); err != nil {
		return contracts.IncidentRef{}, err
	}
	if input.ModuleID == "" {
		return contracts.IncidentRef{}, apperr.Invalid("invalid incident", apperr.Field("module_id", "required", "the module that opens it"))
	}
	key := strings.TrimSpace(in.Key)
	if len(key) > 200 {
		return contracts.IncidentRef{}, apperr.Invalid("invalid incident", apperr.Field("key", "too_long", "at most 200 characters"))
	}
	if key != "" {
		key = input.ModuleID + ":" + key // under the module: one module's key never finds another's incident
	}
	actor := audit.System(input.ModuleID)
	ctx = audit.WithActor(ctx, actor)
	now := s.now()
	inc := Incident{Source: "module"}
	inc.Incident = incidents.Incident{ID: ids.New(), TenantID: input.TenantID, Title: input.Title, Severity: input.Severity,
		Status: incidents.StatusInvestigating, ModuleID: input.ModuleID, Summary: input.Summary,
		Timeline: []incidents.TimelineEntry{{At: now, Author: actor.String(), Status: incidents.StatusInvestigating,
			Note: "incident opened by module " + input.ModuleID}},
		OpenedBy: actor.String(), OpenedAt: now, UpdatedAt: now}
	opened := true
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if err := s.requireTenant(ctx, tx, input.TenantID); err != nil {
			return err
		}
		if key != "" { // the same key again (a retried job): the incident already opened, unchanged
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "ops.incident:"+key); err != nil {
				return err
			}
			err := tx.QueryRow(ctx, `SELECT i.id, i.code FROM ops.incident_meta m JOIN platform.incidents i ON i.id = m.incident_id
				WHERE m.source_key = $1`, key).Scan(&inc.ID, &inc.Code)
			if err == nil {
				opened = false
				return nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		var err error
		if inc, err = s.st.insertIncident(ctx, tx, inc, "", nil, now); err != nil {
			return err
		}
		if key != "" {
			if _, err := tx.Exec(ctx, `UPDATE ops.incident_meta SET source_key = $2 WHERE incident_id = $1`, inc.ID, key); err != nil {
				return err
			}
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: input.TenantID, Actor: actor, Action: "ops.incident.opened",
			Resource: "platform.incident", ResourceID: inc.ID.String(), After: inc}); err != nil {
			return err
		}
		return s.publish(ctx, tx, tenantOrNil(input.TenantID), EventIncidentOpened, inc.ID.String(), incidentData(inc))
	})
	if err != nil {
		return contracts.IncidentRef{}, err
	}
	if !opened {
		return contracts.IncidentRef{ID: inc.ID, Code: inc.Code}, nil
	}
	s.incidentsTotal.WithLabelValues("opened").Inc()
	s.dropOverview()
	return contracts.IncidentRef{ID: inc.ID, Code: inc.Code}, nil
}
