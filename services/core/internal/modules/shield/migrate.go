package shield

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// The one-off move of advance fees off the deprecated wallet kind (ADR-0021 step 4; ops action
// shield.migrate_advance_payments). New advance fees never use the wallet kind; attempts created before the move
// finish on it unless this action moves them:
//
//   - open (initiated, before its deadline): one last pull of every wallet payment of the attempt (a payment made
//     without its callback reaching Owletly is applied through the legacy path); still unpaid → the attempt is
//     cancelled ("moved_to_payments") and a payments-rail attempt with the same amount, deadline and link takes
//     its place (the shopper's link resolves to the latest attempt of the order; no new message is sent). A
//     wallet payment completed later is still found and kept as an unallocated advance, owed back — never dropped.
//   - open but past its deadline: left to the expiry job (advance_fee_expired_action).
//   - paid with money still held: reported; refunds go through the wallet (legacy refund path).
//
// dry_run (the default) only reports.

// LegacyWalletCounts is ops health's view of the stragglers (counts only).
type LegacyWalletCounts struct {
	Tenants        int   `json:"tenants"`
	Open           int64 `json:"open"`
	PaidRefundable int64 `json:"paid_refundable"`
}

type legacyTenant struct {
	TenantID uuid.UUID
	Open     int64
	Paid     int64
}

func legacyWalletTenants(ctx context.Context, database *db.DB) ([]legacyTenant, error) {
	var out []legacyTenant
	err := database.InTenantReadTx(ctx, routingScope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id, open_count, paid_count FROM shield.legacy_wallet_advances() ORDER BY tenant_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t legacyTenant
			if err := rows.Scan(&t.TenantID, &t.Open, &t.Paid); err != nil {
				return err
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	return out, err
}

func legacyWalletCounts(ctx context.Context, database *db.DB) (LegacyWalletCounts, error) {
	ts, err := legacyWalletTenants(ctx, database)
	var c LegacyWalletCounts
	for _, t := range ts {
		c.Tenants++
		c.Open += t.Open
		c.PaidRefundable += t.Paid
	}
	return c, err
}

// MigrationItem is one wallet-kind advance the action looked at.
type MigrationItem struct {
	AdvanceID    uuid.UUID  `json:"advance_id"`
	OrderID      uuid.UUID  `json:"order_id"`
	Status       string     `json:"status"`
	Provider     string     `json:"provider"`
	Action       string     `json:"action"` // would_move | moved | completed | left_to_expire | skipped | legacy_refundable | error
	NewAdvanceID *uuid.UUID `json:"new_advance_id,omitempty"`
	Note         string     `json:"note,omitempty"`
}

// TenantMigration is the report of one workspace.
type TenantMigration struct {
	TenantID       uuid.UUID       `json:"tenant_id"`
	Open           int             `json:"open"`
	Moved          int             `json:"moved"`
	Completed      int             `json:"completed"`
	Expired        int             `json:"left_to_expire"`
	Skipped        int             `json:"skipped"`
	PaidRefundable int             `json:"paid_refundable"`
	Unallocated    int             `json:"unallocated"`
	Items          []MigrationItem `json:"items"`
	Errors         []string        `json:"errors,omitempty"`
}

// MigrationReport is the action's result.
type MigrationReport struct {
	DryRun  bool              `json:"dry_run"`
	Tenants []TenantMigration `json:"tenants"`
	// Remaining are the stragglers after the run (shield.legacy_wallet_advances).
	Remaining LegacyWalletCounts `json:"remaining"`
}

func (s *service) migrateAdvances(ctx context.Context, only *uuid.UUID, dryRun bool) (MigrationReport, error) {
	ctx = sysCtx(ctx)
	rep := MigrationReport{DryRun: dryRun, Tenants: []TenantMigration{}}
	var tenants []uuid.UUID
	if only != nil {
		tenants = []uuid.UUID{*only}
	} else {
		ts, err := legacyWalletTenants(ctx, s.d.DB)
		if err != nil {
			return rep, err
		}
		for _, t := range ts {
			tenants = append(tenants, t.TenantID)
		}
	}
	for _, tid := range tenants {
		tm, err := s.migrateTenant(ctx, tid, dryRun)
		if err != nil {
			tm.Errors = append(tm.Errors, err.Error())
		}
		rep.Tenants = append(rep.Tenants, tm)
	}
	rem, err := legacyWalletCounts(ctx, s.d.DB)
	rep.Remaining = rem
	return rep, err
}

func (s *service) migrateTenant(ctx context.Context, tenantID uuid.UUID, dryRun bool) (TenantMigration, error) {
	tm := TenantMigration{TenantID: tenantID, Items: []MigrationItem{}}
	var legacy []AdvancePayment
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+advanceCols+` FROM shield.advance_payments WHERE rail='wallet'
			AND status IN ('initiated','paid','refunded') ORDER BY created_at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanAdvance(rows)
			if err != nil {
				return err
			}
			legacy = append(legacy, p)
		}
		return rows.Err()
	}); err != nil {
		return tm, err
	}
	now := s.now()
	for _, adv := range legacy {
		item := MigrationItem{AdvanceID: adv.ID, OrderID: adv.OrderID, Status: adv.Status, Provider: adv.Provider}
		switch {
		case adv.Status != PayInitiated:
			if adv.NetPaid() <= 0 {
				continue
			}
			tm.PaidRefundable++
			if adv.Unallocated {
				tm.Unallocated++
			}
			item.Action, item.Note = "legacy_refundable", "paid through the wallet kind: refunds go through the wallet"
		case !now.Before(adv.ExpiresAt):
			tm.Open++
			tm.Expired++
			item.Action = "left_to_expire"
		case dryRun:
			tm.Open++
			item.Action = "would_move"
		default:
			tm.Open++
			s.moveOne(ctx, tenantID, adv, &item)
			switch item.Action {
			case "moved":
				tm.Moved++
			case "completed":
				tm.Completed++
			case "skipped":
				tm.Skipped++
			case "error":
				tm.Errors = append(tm.Errors, fmt.Sprintf("advance %s: %s", adv.ID, item.Note))
			}
		}
		tm.Items = append(tm.Items, item)
	}
	return tm, nil
}

// moveOne verifies an open wallet-kind attempt one last time and, still unpaid, replaces it with a payments-rail
// attempt (same amount, deadline, link).
func (s *service) moveOne(ctx context.Context, tenantID uuid.UUID, adv AdvancePayment, item *MigrationItem) {
	refs := []walletPaymentRef{}
	if adv.ProviderPaymentID != nil {
		refs = append(refs, walletPaymentRef{Provider: adv.Provider, PaymentID: *adv.ProviderPaymentID})
	}
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		more, err := s.st.walletPaymentsOf(ctx, tx, adv)
		refs = append(refs, more...)
		return err
	}); err != nil {
		item.Action, item.Note = "error", err.Error()
		return
	}
	for _, r := range refs {
		out, err := s.confirmWalletPayment(ctx, tenantID, r.Provider, r.PaymentID, false)
		if err != nil {
			if apperr.IsNotFound(err) {
				continue
			}
			// unverifiable now: never move an attempt whose payment may have happened
			item.Action, item.Note = "error", "wallet not reachable for the last check: "+apperr.From(err).Message
			return
		}
		if out.Status == "paid" || out.Status == "unallocated" {
			item.Action, item.Note = "completed", "paid through the wallet (legacy path)"
			return
		}
	}
	o, err := s.orderOf(ctx, tenantID, adv.OrderID)
	if err != nil {
		item.Action, item.Note = "error", err.Error()
		return
	}
	var newID uuid.UUID
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, err := s.st.advance(ctx, tx, adv.ID, true)
		if err != nil {
			return err
		}
		v, err := s.st.verificationByID(ctx, tx, cur.VerificationID, true)
		if err != nil {
			return err
		}
		if cur.Status != PayInitiated || cur.Rail != RailWallet || o.Status != contracts.StatusAdvanceRequired ||
			(v.State != StAdvancePending && v.State != StAwaitingPayment) {
			item.Action, item.Note = "skipped", "no longer waiting for this advance"
			return nil
		}
		latest, err := s.st.latestAdvance(ctx, tx, cur.OrderID)
		if err != nil {
			return err
		}
		if latest.ID != cur.ID {
			item.Action, item.Note = "skipped", "superseded by a newer attempt"
			return nil
		}
		now := s.now()
		code := "moved_to_payments"
		cur.Status, cur.FailureCode = PayCancelled, &code
		if err := s.st.updateAdvance(ctx, tx, &cur, now); err != nil {
			return err
		}
		n, err := s.st.maxAdvanceAttempt(ctx, tx, cur.OrderID)
		if err != nil {
			return err
		}
		next := AdvancePayment{ID: ids.New(), VerificationID: cur.VerificationID, OrderID: cur.OrderID, Attempt: n + 1, Rail: RailPayments,
			AmountMinor: cur.AmountMinor, Currency: cur.Currency, Mode: cur.Mode, LinkURL: cur.LinkURL, LinkJTI: cur.LinkJTI,
			NotifiedAt: cur.NotifiedAt, Status: PayInitiated, ExpiresAt: cur.ExpiresAt, CreatedAt: now}
		if err := s.st.insertAdvance(ctx, tx, tenantID, next); err != nil {
			return err
		}
		if cur.RemindedAt != nil {
			if _, err := tx.Exec(ctx, `UPDATE shield.advance_payments SET reminded_at=$2 WHERE id=$1`, next.ID, cur.RemindedAt); err != nil {
				return err
			}
		}
		newID = next.ID
		item.Action, item.NewAdvanceID = "moved", &newID
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.advance_fee.migrated", Resource: "shield.advance_payment",
			ResourceID: cur.ID.String(), After: map[string]any{"new_advance_id": next.ID, "rail": RailPayments, "amount_minor": next.AmountMinor,
				"expires_at": next.ExpiresAt.Format(time.RFC3339)}, At: now})
	})
	if err != nil {
		item.Action, item.Note = "error", err.Error()
	}
}
