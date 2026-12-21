package identity

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/module"
)

// The end of the internal alpha (`owletly alpha graduate`, platform/alpha; kb/runbooks/alpha.md).

// LiveGates implements module.LiveGater: operators reach ops only with two-step login, so before going live at least
// one operator exists and every enabled operator has it on.
func (m *Module) LiveGates(ctx context.Context) []module.LiveGate {
	g := module.LiveGate{Key: "identity.operators_two_step", Module: ModuleID, Title: "Every operator has two-step login", Blocking: true}
	admins, err := m.svc.ListPlatformAdmins(ctx)
	if err != nil {
		g.Detail = "cannot read the operators: " + err.Error()
		return []module.LiveGate{g, m.fullAccessGate(ctx)}
	}
	enabled, without := 0, []string{}
	for _, a := range admins {
		if a.Disabled {
			continue
		}
		enabled++
		if !a.TwoStepEnabled {
			without = append(without, a.Email)
		}
	}
	switch {
	case enabled == 0:
		g.Detail = "no enabled operator: create one with `owletly admin create`"
	case len(without) > 0:
		g.Detail = fmt.Sprintf("%d of %d operators have no two-step login: %v", len(without), enabled, without)
	default:
		g.OK, g.Detail = true, fmt.Sprintf("%d operator(s), all with two-step login", enabled)
	}
	return []module.LiveGate{g, m.fullAccessGate(ctx)}
}

// PurgeAlpha implements module.AlphaPurger: accounts left without a workspace (testers; operators stay) and the
// console access list (the alpha's invitations; afterwards people register themselves, A-14).
func (m *Module) PurgeAlpha(ctx context.Context, dryRun bool) (map[string]int64, error) {
	out := map[string]int64{}
	orphans := `FROM identity.users u WHERE NOT u.is_platform_admin
		AND NOT EXISTS (SELECT 1 FROM identity.memberships x WHERE x.user_id = u.id)`
	err := m.deps.DB.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var users, listed int64
		if dryRun {
			if err := tx.QueryRow(ctx, `SELECT count(*) `+orphans).Scan(&users); err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM identity.access_allowlist`).Scan(&listed); err != nil {
				return err
			}
		} else {
			// API keys are tenant rows (gone with their workspace); recovery codes cascade with the user
			tag, err := tx.Exec(ctx, `DELETE `+orphans)
			if err != nil {
				return err
			}
			users = tag.RowsAffected()
			if tag, err = tx.Exec(ctx, `DELETE FROM identity.access_allowlist`); err != nil {
				return err
			}
			listed = tag.RowsAffected()
		}
		out["accounts_without_workspace"], out["access_list_entries"] = users, listed
		return nil
	})
	return out, err
}
