package shield

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
)

// notReadyCapKeys are the settings that bound an advance for goods not ready to ship ("$": a layer replaced whole).
var notReadyCapKeys = map[string]bool{"advance_fee_goods_ready_to_ship": true, "advance_fee_cap_percent_not_ready": true, "$": true}

// onSettingUpdated re-checks the open advances after the operator changed the not-ready cap in the ops console (ops
// putSettings or resetSettings of shield's settings publish ops.setting.updated; BUG-1014 review): only PUT
// /v1/shield/settings did, so an operator's tighter cap left the advances already requested asking their old amount.
// The event names the changed keys, never their values (D-063), so any change of a cap key re-checks; a looser cap
// replaces nothing (an advance within the cap is left alone). A change of the global layer re-checks every workspace
// holding an open advance.
func (s *service) onSettingUpdated(ctx context.Context, e events.Event) error {
	var p struct {
		ModuleID    string     `json:"module_id"`
		TenantID    *uuid.UUID `json:"tenant_id"`
		ChangedKeys []string   `json:"changed_keys"`
	}
	if err := e.Decode(&p); err != nil {
		return events.Permanent(fmt.Errorf("shield: %s: bad payload: %w", e.Type, err))
	}
	if p.ModuleID != ModuleID || !slices.ContainsFunc(p.ChangedKeys, func(k string) bool { return notReadyCapKeys[k] }) {
		return nil
	}
	if p.TenantID != nil && *p.TenantID != uuid.Nil {
		return s.enqueueAdvanceRecheck(ctx, *p.TenantID)
	}
	tenants, err := openAdvanceTenants(ctx, s.d.DB)
	if err != nil {
		return err
	}
	for _, t := range tenants {
		if err := s.enqueueAdvanceRecheck(ctx, t); err != nil {
			return err
		}
	}
	return nil
}

// openAdvanceTenants lists the workspaces holding an open advance (ids only, across tenants).
func openAdvanceTenants(ctx context.Context, database *db.DB) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := database.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id FROM shield.open_advance_tenants()`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	return out, err
}
