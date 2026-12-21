package shield

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
)

// LegacyWalletRefundWindow is bKash's refund window: the old wallet code (advance fees of rail 'wallet', frozen by
// D-537) keeps serving refunds of advances paid on it until the newest one is this old (founders' P3-13 clean-up 2,
// D-1098: "remove the old wallet code only after bKash's 60-day refund window has passed").
const LegacyWalletRefundWindow = 60 * 24 * time.Hour

// LegacyWalletRemoval says whether the old wallet code can be deleted now (health detail legacy_wallet_removal; the
// removal itself is a code change reviewed like any other, kb/runbooks/payments.md).
type LegacyWalletRemoval struct {
	// Removable: no advance is open on the wallet rail and the newest paid one is past the refund window.
	Removable bool `json:"removable"`
	// LastPaidAt is the newest paid (or refunded) wallet advance; nil = none was ever paid on it.
	LastPaidAt *time.Time `json:"last_paid_at,omitempty"`
	// RemovableAfter is LastPaidAt + 60 days.
	RemovableAfter *time.Time `json:"removable_after,omitempty"`
	// Open counts wallet advances still waiting for payment (shield.migrate_advance_payments moves them first).
	Open int64 `json:"open"`
	Paid int64 `json:"paid"`
}

// legacyWalletRemoval evaluates the removal at now.
func legacyWalletRemoval(ctx context.Context, database *db.DB, now time.Time) (LegacyWalletRemoval, error) {
	var out LegacyWalletRemoval
	counts, err := legacyWalletCounts(ctx, database)
	if err != nil {
		return out, err
	}
	out.Open = counts.Open
	err = database.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT last_paid_at, paid_count FROM shield.legacy_wallet_last_paid()`).Scan(&out.LastPaidAt, &out.Paid)
	})
	if err != nil {
		return out, err
	}
	return out.at(now), nil
}

// at fills RemovableAfter and Removable for now.
func (r LegacyWalletRemoval) at(now time.Time) LegacyWalletRemoval {
	if r.LastPaidAt != nil {
		after := r.LastPaidAt.Add(LegacyWalletRefundWindow)
		r.RemovableAfter = &after
	}
	r.Removable = r.Open == 0 && (r.RemovableAfter == nil || !now.Before(*r.RemovableAfter))
	return r
}
