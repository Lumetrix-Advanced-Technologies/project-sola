package ops_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/modules/ops"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// BUG-0133: tenant creation commits the tenant, then identity creates the owner in its own transaction, then ops
// writes the audit row and ops.tenant.created. A process that died in between left a tenant nobody announced (the
// other modules never set up its defaults) whose slug blocked the retry. ops.finish_tenant_creation, queued with the
// tenant, now finishes or rolls back such a creation.

// crashAt makes createTenant stop at stage as if the process died there.
func (h *harness) crashAt(t *testing.T, stage string) {
	t.Helper()
	ops.SetCreateTenantCrash(h.mod, func(s string) error {
		if s == stage {
			return errors.New("simulated crash at " + s)
		}
		return nil
	})
	t.Cleanup(func() { ops.SetCreateTenantCrash(h.mod, nil) })
}

func (h *harness) tenantIDBySlug(t *testing.T, slug string) (uuid.UUID, bool) {
	t.Helper()
	var id uuid.UUID
	err := h.DB.InPlatformReadTx(context.Background(), func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT id FROM platform.tenants WHERE slug = $1`, slug).Scan(&id)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false
	}
	must.NoErr(t, err)
	return id, true
}

// tenantCreatedFor returns the ops.tenant.created events and audit rows of one tenant.
func (h *harness) tenantCreatedFor(t *testing.T, id uuid.UUID) (events []map[string]any, audits int) {
	t.Helper()
	for _, e := range h.outboxEvents(t, ops.EventTenantCreated) {
		if e["tenant_id"] == id.String() {
			events = append(events, e)
		}
	}
	for _, r := range h.auditRows(t, "ops.tenant.created") {
		if r.ResourceID == id.String() {
			audits++
		}
	}
	return events, audits
}

func (h *harness) runTenantRecovery(t *testing.T) int {
	t.Helper()
	h.Clock.Advance(15*time.Minute + time.Second)
	return h.RunJobs(t, ops.JobFinishTenantCreation)
}

func TestTenantCreationRecoversAfterCrash(t *testing.T) {
	h := newHarness(t)
	h.crashAt(t, "after_owner")
	h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{"slug": "crashed-shop", "name": "Crashed Shop", "reason": "BUG-0133",
		"modules": map[string]bool{"probedep": false}, "owner": map[string]any{"email": "owner@crashed.test", "name": "O"}},
		http.StatusInternalServerError)
	ops.SetCreateTenantCrash(h.mod, nil)
	id, ok := h.tenantIDBySlug(t, "crashed-shop")
	if !ok {
		t.Fatal("the tenant committed before the crash")
	}
	if ev, audits := h.tenantCreatedFor(t, id); len(ev) != 0 || audits != 0 {
		t.Fatalf("announced before the crash: %d events, %d audit rows", len(ev), audits)
	}
	// not due before the delay
	if n := h.RunJobs(t, ops.JobFinishTenantCreation); n != 0 {
		t.Fatalf("recovery ran %d times before its delay", n)
	}
	if n := h.runTenantRecovery(t); n != 1 {
		t.Fatalf("recovery job runs = %d", n)
	}
	ev, audits := h.tenantCreatedFor(t, id)
	if len(ev) != 1 || audits != 1 || ev[0]["slug"] != "crashed-shop" {
		t.Fatalf("after recovery: events %v, %d audit rows", ev, audits)
	}
	var rec map[string]any
	for _, r := range h.auditRows(t, "ops.tenant.created") {
		if r.ResourceID == id.String() {
			must.NoErr(t, json.Unmarshal(r.After, &rec))
			if r.Actor.Type != "system" || r.Actor.ID != ops.JobFinishTenantCreation {
				t.Fatalf("recovered audit actor = %+v", r.Actor)
			}
		}
	}
	owner, _ := rec["owner"].(map[string]any)
	if rec["recovered"] != true || rec["reason"] != "BUG-0133" || owner["email"] != "owner@crashed.test" || rec["requested_by"] == "" {
		t.Fatalf("recovered audit after = %v", rec)
	}
	disabled := 0
	for _, e := range h.outboxEvents(t, ops.EventModuleDisabled) {
		if e["tenant_id"] == id.String() && e["module_id"] == "probedep" {
			disabled++
		}
	}
	if disabled != 1 {
		t.Fatalf("ops.module.disabled for the recovered tenant = %d, want 1", disabled)
	}
	// it runs once
	if n := h.runTenantRecovery(t); n != 0 {
		t.Fatalf("recovery ran again: %d", n)
	}
}

func TestTenantCreationCrashBeforeOwnerIsRolledBack(t *testing.T) {
	h := newHarness(t)
	h.crashAt(t, "before_owner")
	body := map[string]any{"slug": "ownerless-shop", "name": "Ownerless Shop", "owner": map[string]any{"email": "owner@ownerless.test", "name": "O"}}
	h.do(t, "POST", "/ops/v1/tenants", h.admin, body, http.StatusInternalServerError)
	ops.SetCreateTenantCrash(h.mod, nil)
	id, ok := h.tenantIDBySlug(t, "ownerless-shop")
	if !ok {
		t.Fatal("the tenant committed before the crash")
	}
	// the symptom: the retry hits the half-made tenant's slug
	if p := asProblem(t, h.do(t, "POST", "/ops/v1/tenants", h.admin, body, http.StatusConflict)); p.Code != "slug_taken" {
		t.Fatalf("retry before recovery: %+v", p)
	}
	if n := h.runTenantRecovery(t); n != 1 {
		t.Fatalf("recovery job runs = %d", n)
	}
	if _, ok := h.tenantIDBySlug(t, "ownerless-shop"); ok {
		t.Fatal("a tenant whose creation stopped before its owner existed must be removed")
	}
	if ev, audits := h.tenantCreatedFor(t, id); len(ev) != 0 || audits != 0 {
		t.Fatalf("a rolled-back tenant was announced: %d events, %d audit rows", len(ev), audits)
	}
	// the slug is free again and the retry is announced once
	created := decode[ops.CreatedTenant](t, h.do(t, "POST", "/ops/v1/tenants", h.admin, body, http.StatusCreated))
	if n := h.runTenantRecovery(t); n != 1 {
		t.Fatalf("recovery job of the retry runs = %d", n)
	}
	if ev, audits := h.tenantCreatedFor(t, created.Tenant.ID); len(ev) != 1 || audits != 1 {
		t.Fatalf("retry: %d events, %d audit rows", len(ev), audits)
	}
}

// Without an owner, a crash after the tenant's transaction is finished (announced) rather than rolled back; the normal
// path's recovery job does nothing.
func TestTenantCreationRecoveryWithoutOwner(t *testing.T) {
	h := newHarness(t)
	created := decode[ops.CreatedTenant](t, h.do(t, "POST", "/ops/v1/tenants", h.admin,
		map[string]any{"slug": "normal-shop", "name": "Normal Shop"}, http.StatusCreated))
	h.crashAt(t, "before_owner")
	h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{"slug": "no-owner-shop", "name": "No Owner Shop"}, http.StatusInternalServerError)
	ops.SetCreateTenantCrash(h.mod, nil)
	id, ok := h.tenantIDBySlug(t, "no-owner-shop")
	if !ok {
		t.Fatal("the tenant committed before the crash")
	}
	if n := h.runTenantRecovery(t); n != 2 {
		t.Fatalf("recovery job runs = %d, want 2 (one per tenant)", n)
	}
	for _, tid := range []uuid.UUID{created.Tenant.ID, id} {
		if ev, audits := h.tenantCreatedFor(t, tid); len(ev) != 1 || audits != 1 {
			t.Fatalf("tenant %s: %d events, %d audit rows, want exactly 1 each", tid, len(ev), audits)
		}
	}
}

// A request that stalls past the delay after its owner exists: the job announces the tenant, and the request, when it
// resumes, finds it announced and does not announce it twice.
func TestTenantCreationLateRequestDoesNotAnnounceTwice(t *testing.T) {
	h := newHarness(t)
	jobRuns := 0
	ops.SetCreateTenantCrash(h.mod, func(stage string) error {
		if stage == "after_owner" {
			jobRuns = h.runTenantRecovery(t)
		}
		return nil
	})
	t.Cleanup(func() { ops.SetCreateTenantCrash(h.mod, nil) })
	created := decode[ops.CreatedTenant](t, h.do(t, "POST", "/ops/v1/tenants", h.admin, map[string]any{"slug": "slow-shop", "name": "Slow Shop",
		"modules": map[string]bool{"probedep": false}, "owner": map[string]any{"email": "owner@slow.test", "name": "O"}}, http.StatusCreated))
	if jobRuns != 1 || created.Owner == nil || created.Modules["probedep"] || !created.Modules["probe"] {
		t.Fatalf("job runs %d, created %+v", jobRuns, created)
	}
	if ev, audits := h.tenantCreatedFor(t, created.Tenant.ID); len(ev) != 1 || audits != 1 {
		t.Fatalf("%d events, %d audit rows, want exactly 1 each", len(ev), audits)
	}
}
