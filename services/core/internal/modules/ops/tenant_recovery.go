package ops

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Tenant creation runs in three steps that cannot share one transaction: the tenant (ops), its owner (identity's API,
// identity's own transaction) and the announcement (the ops.tenant.created audit row and events, which make the other
// modules set up their defaults). BUG-0133: a process that died between them left a tenant nobody announced (no
// warehouse, number series or pipeline) whose slug blocked the retry. The first transaction therefore also queues
// ops.finish_tenant_creation, which looks at the tenant tenantRecoveryDelay later:
//
//   - announced (the normal path) or deleted (the owner failed and createTenant rolled it back): nothing to do;
//   - an owner was asked for and identity has none: the request died before or during owner provisioning, so the
//     tenant is removed like createTenant's own compensation (the slug is free again);
//   - otherwise: the announcement is written now, attributed to the job (after.recovered, after.requested_by).
//
// announceTenant locks the tenant row and skips a tenant already announced, so a request that resumes late and the
// job never both announce.

// auditTenantCreated is the audit action that marks a tenant as announced.
const auditTenantCreated = "ops.tenant.created"

// tenantRecoveryDelay is how long after the tenant's first transaction the recovery job runs: far longer than any
// create request (owner provisioning times out after at most 60 s).
const tenantRecoveryDelay = 15 * time.Minute

// finishTenantPayload is the ops.finish_tenant_creation payload: the tenant id and the operator's request (the owner's
// details are not copied here; the job reads them from identity).
type finishTenantPayload struct {
	TenantID       uuid.UUID `json:"tenant_id"`
	Reason         string    `json:"reason,omitempty"`
	Actor          string    `json:"actor"` // the operator who asked (module.disabled's "by")
	OwnerRequested bool      `json:"owner_requested"`
}

func (s *service) enqueueTenantRecovery(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, reason, actor string, ownerRequested bool) error {
	_, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobFinishTenantCreation, RunAt: s.now().Add(tenantRecoveryDelay),
		UniqueKey: JobFinishTenantCreation + ":" + tenantID.String(),
		Payload:   jobs.MustJSON(finishTenantPayload{TenantID: tenantID, Reason: reason, Actor: actor, OwnerRequested: ownerRequested})})
	return err
}

// crashPoint lets tests stop createTenant at a stage as if the process died there (no compensation). nil in production.
func (s *service) crashPoint(stage string) error {
	if s.crash == nil {
		return nil
	}
	return s.crash(stage)
}

// announceTenant writes the tenant's ops.tenant.created audit row and publishes ops.tenant.created plus
// ops.module.disabled for every module the tenant has off, in one transaction, once per tenant: it locks the tenant
// row and does nothing (announced false) when the audit row already exists. extra is merged into the audit row's
// "after". Returns the tenant's module state.
func (s *service) announceTenant(ctx context.Context, tenantID uuid.UUID, reason, actor string, extra map[string]any) (map[string]bool, bool, error) {
	var modules map[string]bool
	announced := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		t, err := scanTenant(tx.QueryRow(ctx, `SELECT `+tenantCols+` FROM platform.tenants t WHERE t.id = $1 FOR UPDATE`, tenantID))
		if err != nil {
			return err
		}
		rows, err := s.st.tenantModules(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		modules = s.moduleState(rows)
		done, err := s.st.tenantAnnounced(ctx, tx, tenantID)
		if err != nil || done {
			return err
		}
		after := map[string]any{"tenant": t, "modules": modules, "reason": reason}
		for k, v := range extra {
			after[k] = v
		}
		if err := s.d.Audit.Record(ctx, tx, audit.Entry{TenantID: &t.ID, Action: auditTenantCreated,
			Resource: "platform.tenant", ResourceID: t.ID.String(), After: after}); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, t.ID, EventTenantCreated, t.ID.String(), tenantCreatedData{TenantID: t.ID, Slug: t.Slug,
			Country: t.Country, Currency: t.Currency, Timezone: t.Timezone, Plan: t.Plan}); err != nil {
			return err
		}
		for _, id := range s.reg.IDs() {
			if !modules[id] {
				if err := s.publish(ctx, tx, t.ID, EventModuleDisabled, t.ID.String(),
					moduleToggledData{TenantID: t.ID, ModuleID: id, By: actor}); err != nil {
					return err
				}
			}
		}
		announced = true
		return nil
	})
	return modules, announced, err
}

// runFinishTenantCreationJob is ops.finish_tenant_creation (see the top of this file).
func (s *service) runFinishTenantCreationJob(ctx context.Context, j jobs.Job) error {
	var p finishTenantPayload
	if err := j.Decode(&p); err != nil || p.TenantID == uuid.Nil {
		return jobs.Permanent(fmt.Errorf("ops: bad %s payload: %v", JobFinishTenantCreation, err))
	}
	ctx = audit.WithActor(ctx, audit.System(JobFinishTenantCreation))
	var exists, done bool
	if err := s.inReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		if exists, err = s.st.tenantExists(ctx, tx, p.TenantID); err != nil || !exists {
			return err
		}
		done, err = s.st.tenantAnnounced(ctx, tx, p.TenantID)
		return err
	}); err != nil {
		return err
	}
	if !exists || done {
		return nil
	}
	extra := map[string]any{"recovered": true, "requested_by": p.Actor}
	if p.OwnerRequested {
		ws, err := ports.Get[contracts.Workspace](s.d.Ports)
		if err != nil { // never guess: without identity the owner cannot be checked (retried, then dead for an operator)
			return fmt.Errorf("ops: cannot check the owner of tenant %s: %w", p.TenantID, err)
		}
		owners, err := ws.Owners(ctx, p.TenantID)
		if err != nil {
			return err
		}
		if len(owners) == 0 {
			return s.rollBackTenantCreation(ctx, p.TenantID)
		}
		extra["owner"] = map[string]any{"user_id": owners[0].ID, "email": owners[0].Email}
	}
	_, announced, err := s.announceTenant(ctx, p.TenantID, p.Reason, p.Actor, extra)
	if apperr.IsNotFound(err) {
		return nil // deleted in between
	}
	if err != nil {
		return err
	}
	if announced {
		s.d.Log.Warn("ops: finished a tenant creation that stopped before its announcement (BUG-0133)", "tenant_id", p.TenantID)
		s.tenantChanges.WithLabelValues("created").Inc()
		s.dropOverview()
	}
	return nil
}

// rollBackTenantCreation removes a tenant whose creation stopped before its owner existed (createTenant's
// compensation, run by the recovery job), unless it was announced meanwhile.
func (s *service) rollBackTenantCreation(ctx context.Context, tenantID uuid.UUID) error {
	removed := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT id FROM platform.tenants WHERE id = $1 FOR UPDATE`, tenantID).Scan(&id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		done, err := s.st.tenantAnnounced(ctx, tx, tenantID)
		if err != nil || done {
			return err
		}
		removed = true
		return s.st.deleteTenant(ctx, tx, tenantID)
	})
	s.d.Platform.Tenancy.Invalidate()
	if err != nil {
		return err
	}
	if removed {
		s.d.Log.Warn("ops: removed a tenant whose creation stopped before its owner existed (BUG-0133)", "tenant_id", tenantID)
		s.tenantChanges.WithLabelValues("creation_rolled_back").Inc()
		s.dropOverview()
	}
	return nil
}
