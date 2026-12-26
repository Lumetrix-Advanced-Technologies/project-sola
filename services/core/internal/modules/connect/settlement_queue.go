package connect

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// --- the queue (human in the loop) ------------------------------------------------------------------------------

// ListReconciliation lists queue items (status filter optional; connection optional).
func (s *service) ListReconciliation(ctx context.Context, tid uuid.UUID, connID *uuid.UUID, status string) ([]ReconciliationItem, error) {
	out := []ReconciliationItem{}
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+reconCols+` FROM connect.reconciliation_items WHERE ($1::uuid IS NULL OR connection_id=$1)
			AND ($2 = '' OR status=$2) ORDER BY created_at DESC, id DESC LIMIT 500`, connID, status)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scanRecon(rows)
			if err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

// ListSettlementImports lists a connection's imported settlements (newest first).
func (s *service) ListSettlementImports(ctx context.Context, tid, connID uuid.UUID) ([]SettlementImport, error) {
	out := []SettlementImport{}
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+importCols+` FROM connect.settlement_imports WHERE connection_id=$1 ORDER BY settled_at DESC, id DESC LIMIT 200`, connID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scanImport(rows)
			if err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

// ResolveReconciliation is the human decision on an item: accept (book as reported), ignore (nothing booked) or
// retry (match it again: the recovery once its cause was fixed).
func (s *service) ResolveReconciliation(ctx context.Context, tid, id uuid.UUID, decision, note string) (ReconciliationItem, error) {
	if err := s.d.RefuseIfKilled(ctx, tid); err != nil {
		return ReconciliationItem{}, err
	}
	note = cleanText(note, 500)
	switch decision {
	case "retry":
	case "accept", "ignore":
		if len([]rune(note)) < 3 {
			return ReconciliationItem{}, apperr.Invalid("note required", apperr.Field("note", "required", "why (for your accountant)"))
		}
	default:
		return ReconciliationItem{}, apperr.Invalid("invalid decision", apperr.Field("decision", "invalid", "accept, ignore or retry"))
	}
	x, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (ReconciliationItem, error) {
		return scanRecon(tx.QueryRow(ctx, `SELECT `+reconCols+` FROM connect.reconciliation_items WHERE id=$1`, id))
	})
	if err != nil {
		return ReconciliationItem{}, err
	}
	if x.Status != reconOpen {
		return x, apperr.Conflict("item_closed", "this item is "+x.Status)
	}
	c, err := s.getConnection(ctx, tid, x.ConnectionID)
	if err != nil {
		return x, err
	}
	led, err := ports.Get[contracts.Ledger](s.d.Ports)
	if err != nil {
		return x, err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return x, err
	}
	if err := s.ensureMoneyAccounts(ctx, led, tid, cfg); err != nil {
		return x, err
	}
	clearing := c.ClearingAccountCode
	if clearing == "" {
		if clearing, err = s.ensureClearing(ctx, tid, c); err != nil {
			return x, err
		}
	}
	err = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if err := lockFees(ctx, tx, c.ID); err != nil {
			return err
		}
		cur, err := scanRecon(tx.QueryRow(ctx, `SELECT `+reconCols+` FROM connect.reconciliation_items WHERE id=$1 FOR UPDATE`, id))
		if err != nil {
			return err
		}
		if cur.Status != reconOpen {
			return apperr.Conflict("item_closed", "this item is "+cur.Status)
		}
		var imp SettlementImport
		if imp, err = scanImport(tx.QueryRow(ctx, `SELECT `+importCols+` FROM connect.settlement_imports WHERE id=$1`, cur.ImportID)); err != nil {
			return err
		}
		now := s.now()
		actor := audit.ActorFrom(ctx).String()
		g := orderGroup{ExternalOrderID: cur.ExternalOrderID, Sale: cur.GrossMinor, Fee: cur.FeeMinor, Refund: cur.RefundMinor, HasSale: true,
			HasRefund: cur.RefundMinor > 0}
		status, resolution := "", note
		var entry *uuid.UUID
		switch decision {
		case "ignore":
			status = reconIgnored
		case "retry":
			if cur.ExternalOrderID == "" {
				return apperr.Conflict("not_retryable", "a line without an order cannot be matched; accept or ignore it")
			}
			m, err := matchGroup(ctx, tx, c.ID, cur.Currency, g)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE connect.reconciliation_items SET attempts=attempts+1, reason=CASE WHEN $2 THEN reason ELSE $3 END,
				detail=CASE WHEN $2 THEN detail ELSE left($4,500) END, updated_at=$5 WHERE id=$1`, id, m.ok, orDefault(m.reason, cur.Reason), m.detail, now); err != nil {
				return err
			}
			if !m.ok {
				return nil // still open: the cause is not fixed yet
			}
			ref := "settlement:" + c.ID.String() + ":" + imp.ExternalID + ":" + id.String()
			e, err := s.postSettlement(db.WithTx(ctx, tx), led, tid, c, cfg, clearing, imp, m.clearingCredit, m.feeDebit, 0, map[bool]int64{true: m.feeDebit}[m.keptOnRefund], ref)
			if err != nil {
				return err
			}
			entry = &e
			if m.settle {
				if _, err := settleOrderLinks(ctx, tx, c.ID, []string{cur.ExternalOrderID}, nil, "gateway", now); err != nil {
					return err
				}
			}
			status, resolution = reconResolved, orDefault(note, "matched on retry")
		case "accept":
			if cur.Reason == "currency_mismatch" || cur.Reason == "already_settled" {
				return apperr.Conflict("not_acceptable", "this item cannot be booked as reported ("+cur.Reason+"): ignore it, or fix the cause and retry")
			}
			// as reported: the order's outstanding amount leaves clearing (if Owletly expected one), the rest of the
			// reported money is other income / misc expense
			credit, fee := int64(0), cur.FeeMinor
			var settle bool
			if cur.ExternalOrderID != "" {
				if l, ok, err := orderLinkByExternal(ctx, tx, c.ID, cur.ExternalOrderID, true); err != nil {
					return err
				} else if ok && l.State == "imported" && l.PlatformCollected && l.PaymentRecorded && l.SettledAt == nil &&
					strings.EqualFold(orDefault(l.Currency, cur.Currency), cur.Currency) {
					credit, settle = l.TotalMinor-l.FeeMinor-l.ReducedMinor, true
					// a fee the channel kept at payment was expensed then (and is already out of clearing): only the
					// report's fee beyond it is booked now, as matchGroup does
					fee = max(cur.FeeMinor-l.FeeMinor, 0)
				}
			}
			reported := cur.GrossMinor - cur.RefundMinor - cur.FeeMinor
			adj := reported - (credit - fee)
			ref := "settlement:" + c.ID.String() + ":" + imp.ExternalID + ":" + id.String()
			e, err := s.postSettlement(db.WithTx(ctx, tx), led, tid, c, cfg, clearing, imp, credit, fee, adj, 0, ref)
			if err != nil {
				return err
			}
			entry = &e
			if settle {
				if _, err := settleOrderLinks(ctx, tx, c.ID, []string{cur.ExternalOrderID}, nil, "gateway", now); err != nil {
					return err
				}
			}
			status = reconAccepted
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.reconciliation_items SET status=$2, resolution=$3, decided_by=left($4,200), decided_at=$5,
			journal_entry_id=$6, updated_at=$5 WHERE id=$1`, id, status, resolution, actor, now, entry); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE connect.settlement_imports SET queued = (SELECT count(*) FROM connect.reconciliation_items
			WHERE import_id=$1 AND status='open'), status = CASE WHEN (SELECT count(*) FROM connect.reconciliation_items WHERE import_id=$1
			AND status='open') = 0 THEN 'booked' ELSE status END, updated_at=$2 WHERE id=$1`, cur.ImportID, now); err != nil {
			return err
		}
		return s.audit(ctx, tx, "connect.reconciliation."+decision, "connect.reconciliation_item", id.String(),
			map[string]any{"reason": cur.Reason, "status": cur.Status}, map[string]any{"status": status, "note": note, "journal_entry_id": entry})
	})
	if err != nil {
		return x, err
	}
	err = s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		x, err = scanRecon(tx.QueryRow(ctx, `SELECT `+reconCols+` FROM connect.reconciliation_items WHERE id=$1`, id))
		return err
	})
	return x, err
}

// RerunImport retries every open item of an import (recovery); returns how many resolved.
func (s *service) RerunImport(ctx context.Context, tid, importID uuid.UUID) (int, error) {
	items, err := s.openItems(ctx, tid, "import_id", importID)
	if err != nil {
		return 0, err
	}
	return s.retryItems(ctx, tid, items)
}

func (s *service) openItems(ctx context.Context, tid uuid.UUID, col string, id uuid.UUID) ([]ReconciliationItem, error) {
	var out []ReconciliationItem
	err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		if col == "import_id" {
			if _, err := scanImport(tx.QueryRow(ctx, `SELECT `+importCols+` FROM connect.settlement_imports WHERE id=$1`, id)); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, `SELECT `+reconCols+` FROM connect.reconciliation_items WHERE `+col+`=$1 AND status='open'
			AND external_order_id <> '' ORDER BY created_at, id LIMIT 500`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			x, err := scanRecon(rows)
			if err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

func (s *service) retryItems(ctx context.Context, tid uuid.UUID, items []ReconciliationItem) (int, error) {
	n := 0
	for _, x := range items {
		got, err := s.ResolveReconciliation(ctx, tid, x.ID, "retry", "")
		if err != nil {
			return n, err
		}
		if got.Status == reconResolved {
			n++
		}
	}
	return n, nil
}

// PullSettlements imports the gateway settlement reports an adapter offers (commerce.SettlementReporter), at most
// every payouts_poll_interval_minutes, then retries the connection's open items (recovery).
func (s *service) PullSettlements(ctx context.Context, tid uuid.UUID, c Connection, p commerce.Provider) error {
	rep, ok := p.(commerce.SettlementReporter)
	if !ok {
		return nil
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	var cursor string
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		cursor, err = getCursor(ctx, tx, c.ID, "settlements")
		return err
	}); err != nil {
		return err
	}
	since := c.ConnectedAt.Add(-30 * 24 * time.Hour)
	var last time.Time
	if cursor != "" {
		if t, err := time.Parse(time.RFC3339Nano, cursor); err == nil {
			since = t
		}
	}
	reports, err := rep.ListSettlementReports(ctx, since)
	if errors.Is(err, commerce.ErrUnsupported) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, r := range reports {
		if _, err := s.ImportSettlementReport(audit.WithActor(ctx, audit.System("connect:settlements")), tid, c.ID, r, "api"); err != nil &&
			!apperr.IsConflict(err) {
			return err
		}
		if r.SettledAt.After(last) {
			last = r.SettledAt
		}
	}
	_ = cfg
	if !last.IsZero() {
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			return setCursor(ctx, tx, tid, c.ID, "settlements", last.UTC().Format(time.RFC3339Nano), s.now())
		}); err != nil {
			return err
		}
	}
	items, err := s.openItems(ctx, tid, "connection_id", c.ID)
	if err != nil {
		return err
	}
	_, err = s.retryItems(audit.WithActor(ctx, audit.System("connect:settlements")), tid, items)
	return err
}

// settlementsDue reports whether the connection's settlement reports are due for a pull (and records the check).
func (s *service) settlementsDue(ctx context.Context, tid uuid.UUID, c Connection, cfg Settings) bool {
	now := s.now()
	due := false
	_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		last, err := getCursor(ctx, tx, c.ID, "settlements_checked")
		if err != nil {
			return err
		}
		if t, perr := time.Parse(time.RFC3339Nano, last); perr == nil && now.Sub(t) < time.Duration(cfg.PayoutsPollMinutes)*time.Minute {
			return nil
		}
		due = true
		return setCursor(ctx, tx, tid, c.ID, "settlements_checked", now.UTC().Format(time.RFC3339Nano), now)
	})
	return due
}
