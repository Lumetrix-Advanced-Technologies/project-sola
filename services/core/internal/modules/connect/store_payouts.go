package connect

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// --- alerts / payouts ---------------------------------------------------------------------------------------------

func insertAlert(ctx context.Context, tx pgx.Tx, tid uuid.UUID, a Alert) error {
	_, err := tx.Exec(ctx, `INSERT INTO connect.oversell_alerts (id, tenant_id, product_id, connection_id, order_id, source, detail,
		links_paused, status, created_at, link_id) VALUES ($1,$2,$3,$4,$5,$6,left($7,500),$8,'open',$9,$10)`,
		a.ID, tid, a.ProductID, a.ConnectionID, a.OrderID, a.Source, a.Detail, a.LinksPaused, a.CreatedAt, a.LinkID)
	return err
}

func listAlerts(ctx context.Context, tx pgx.Tx, status string, limit int) ([]Alert, error) {
	rows, err := tx.Query(ctx, `SELECT id, product_id, connection_id, order_id, source, detail, links_paused, status, created_at,
		resolved_at, resolved_by, link_id FROM connect.oversell_alerts WHERE ($1 = '' OR status = $1) ORDER BY created_at DESC, id DESC LIMIT $2`, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Alert{}
	for rows.Next() {
		var a Alert
		if err := rows.Scan(&a.ID, &a.ProductID, &a.ConnectionID, &a.OrderID, &a.Source, &a.Detail, &a.LinksPaused, &a.Status, &a.CreatedAt,
			&a.ResolvedAt, &a.ResolvedBy, &a.LinkID); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func resolveAlert(ctx context.Context, tx pgx.Tx, id uuid.UUID, by string, now time.Time) (Alert, error) {
	var a Alert
	err := tx.QueryRow(ctx, `UPDATE connect.oversell_alerts SET status='resolved', resolved_at=$2, resolved_by=$3 WHERE id=$1
		RETURNING id, product_id, connection_id, order_id, source, detail, links_paused, status, created_at, resolved_at, resolved_by, link_id`, id, now, by).
		Scan(&a.ID, &a.ProductID, &a.ConnectionID, &a.OrderID, &a.Source, &a.Detail, &a.LinksPaused, &a.Status, &a.CreatedAt, &a.ResolvedAt, &a.ResolvedBy, &a.LinkID)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, apperr.NotFound("alert", id)
	}
	return a, err
}

const payoutCols = `id, connection_id, external_payout_id, status, currency, gross_minor, fees_minor, shipping_minor, refunds_minor,
	adjustments_minor, net_minor, paid_at, posting_status, posting_error, journal_entry_id, created_at, posted_fingerprint, posting_version,
	reversal_entry_ids, prebooked_fees_minor, lines_count`

func scanPayout(row pgx.Row) (Payout, error) {
	var p Payout
	err := row.Scan(&p.ID, &p.ConnectionID, &p.ExternalPayoutID, &p.Status, &p.Currency, &p.GrossMinor, &p.FeesMinor, &p.ShippingMinor,
		&p.RefundsMinor, &p.AdjustmentsMinor, &p.NetMinor, &p.PaidAt, &p.PostingStatus, &p.PostingError, &p.JournalEntryID, &p.CreatedAt,
		&p.postedFingerprint, &p.PostingVersion, &p.ReversalEntryIDs, &p.PrebookedFeesMinor, &p.LinesCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, apperr.NotFound("payout", nil)
	}
	return p, err
}

// upsertPayout records a payout by its external id: a new one is inserted; a known one takes the channel's current
// status and amounts (the posting logic compares them with what was booked). It returns the row.
func upsertPayout(ctx context.Context, tx pgx.Tx, tid uuid.UUID, p Payout, now time.Time) (Payout, error) {
	return scanPayout(tx.QueryRow(ctx, `INSERT INTO connect.payouts (id, tenant_id, connection_id, external_payout_id, status, currency,
		gross_minor, fees_minor, shipping_minor, refunds_minor, adjustments_minor, net_minor, paid_at, posting_status, created_at, updated_at,
		lines_count)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,'pending',$14,$14,$15)
		ON CONFLICT (tenant_id, connection_id, external_payout_id) DO UPDATE SET status=EXCLUDED.status, currency=EXCLUDED.currency,
		  gross_minor=EXCLUDED.gross_minor, fees_minor=EXCLUDED.fees_minor, shipping_minor=EXCLUDED.shipping_minor,
		  refunds_minor=EXCLUDED.refunds_minor, adjustments_minor=EXCLUDED.adjustments_minor, net_minor=EXCLUDED.net_minor,
		  paid_at=coalesce(EXCLUDED.paid_at, connect.payouts.paid_at), lines_count=EXCLUDED.lines_count, updated_at=EXCLUDED.updated_at
		RETURNING `+payoutCols,
		p.ID, tid, p.ConnectionID, p.ExternalPayoutID, p.Status, p.Currency, p.GrossMinor, p.FeesMinor, p.ShippingMinor, p.RefundsMinor,
		p.AdjustmentsMinor, p.NetMinor, p.PaidAt, now, p.LinesCount))
}

// replacePayoutLines stores a payout's settlement lines (the channel's latest version).
func replacePayoutLines(ctx context.Context, tx pgx.Tx, tid uuid.UUID, p Payout, lines []commerce.PayoutLine, now time.Time) error {
	if _, err := tx.Exec(ctx, `DELETE FROM connect.payout_lines WHERE payout_id=$1`, p.ID); err != nil {
		return err
	}
	for i, l := range lines {
		typ := l.Type
		switch typ {
		case commerce.PayoutSale, commerce.PayoutRefund, commerce.PayoutFee, commerce.PayoutShipping, commerce.PayoutAdjustment:
		default:
			typ = commerce.PayoutAdjustment
		}
		if _, err := tx.Exec(ctx, `INSERT INTO connect.payout_lines (id, tenant_id, payout_id, connection_id, line_no, type, external_order_id,
			amount_minor, description, created_at) VALUES ($1,$2,$3,$4,$5,$6,left($7,150),$8,left($9,300),$10)`,
			ids.New(), tid, p.ID, p.ConnectionID, i+1, typ, l.ExternalOrderID, l.Amount.Minor, l.Description, now); err != nil {
			return err
		}
	}
	return nil
}

func payoutLines(ctx context.Context, tx pgx.Tx, payoutID uuid.UUID) ([]PayoutLine, error) {
	return db.AllOrEmpty(ctx, tx, func(row pgx.Row) (l PayoutLine, err error) {
		err = row.Scan(&l.LineNo, &l.Type, &l.ExternalOrderID, &l.AmountMinor, &l.Description)
		return l, err
	}, `SELECT line_no, type, external_order_id, amount_minor, description FROM connect.payout_lines
		WHERE payout_id=$1 ORDER BY line_no`, payoutID)
}

func getPayout(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Payout, error) {
	return scanPayout(tx.QueryRow(ctx, `SELECT `+payoutCols+` FROM connect.payouts WHERE id=$1`, id))
}

func setPayoutPosting(ctx context.Context, tx pgx.Tx, id uuid.UUID, status, msg string, entry *uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.payouts SET posting_status=$2, posting_error=left($3,500), journal_entry_id=coalesce($4, journal_entry_id),
		updated_at=$5 WHERE id=$1`, id, status, msg, entry, now)
	return err
}

// setPayoutPosted records a posting (its version, what it was made from and the order fees netted out).
func setPayoutPosted(ctx context.Context, tx pgx.Tx, id uuid.UUID, entry uuid.UUID, fingerprint string, version int, prebooked int64, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.payouts SET posting_status='posted', posting_error='', journal_entry_id=$2, posted_fingerprint=$3,
		posting_version=$4, prebooked_fees_minor=$5, updated_at=$6 WHERE id=$1`, id, entry, fingerprint, version, prebooked, now)
	return err
}

// setPayoutReversed records the reversal of the posted version.
func setPayoutReversed(ctx context.Context, tx pgx.Tx, id uuid.UUID, reversal uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.payouts SET posting_status='reversed', posted_fingerprint='', reversal_entry_ids = array_append(reversal_entry_ids, $2),
		updated_at=$3 WHERE id=$1`, id, reversal, now)
	return err
}

// unsettledPayouts are the payouts whose books state may not match the channel: never posted, failed, reversed, or
// posted from other amounts / another status than the channel shows now.
func pendingPayouts(ctx context.Context, tx pgx.Tx, connID uuid.UUID) ([]Payout, error) {
	return db.AllOrEmpty(ctx, tx, scanPayout, `SELECT `+payoutCols+` FROM connect.payouts WHERE connection_id=$1 AND (posting_status <> 'posted'
		OR posted_fingerprint <> (status || ':' || gross_minor || ':' || fees_minor || ':' || shipping_minor || ':' || refunds_minor || ':' ||
		   adjustments_minor || ':' || net_minor)) ORDER BY created_at`, connID)
}

func listPayouts(ctx context.Context, tx pgx.Tx, connID *uuid.UUID, limit int) ([]Payout, error) {
	return db.AllOrEmpty(ctx, tx, scanPayout, `SELECT `+payoutCols+` FROM connect.payouts WHERE ($1::uuid IS NULL OR connection_id=$1)
		ORDER BY created_at DESC, id DESC LIMIT $2`, connID, limit)
}

// --- app extras (global) ------------------------------------------------------------------------------------------

// appCredRow is what connect.app_credentials keeps of Owletly's app at a platform since D-1676: the public extras and
// the API version override. The app itself (id and secrets) lives in the server environment (OWLETLY_<PLATFORM>_*);
// migration 0053 dropped the columns that once held a client id and sealed secrets.
type appCredRow struct {
	Platform   string
	APIVersion string
	Extra      map[string]string // public extras (Amazon version / pii_role, Meta config ids, Google token_url)
	UpdatedBy  string
	UpdatedAt  time.Time
}

func getAppCred(ctx context.Context, tx pgx.Tx, platform string) (appCredRow, bool, error) {
	var a appCredRow
	var extra []byte
	err := tx.QueryRow(ctx, `SELECT platform, api_version, updated_by, updated_at, extra FROM connect.app_credentials WHERE platform=$1`, platform).
		Scan(&a.Platform, &a.APIVersion, &a.UpdatedBy, &a.UpdatedAt, &extra)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, false, nil
	}
	if err == nil && len(extra) > 2 {
		err = json.Unmarshal(extra, &a.Extra)
	}
	return a, err == nil, err
}

func upsertAppCred(ctx context.Context, tx pgx.Tx, a appCredRow) error {
	extra := a.Extra
	if extra == nil {
		extra = map[string]string{}
	}
	eb, err := json.Marshal(extra)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO connect.app_credentials (platform, api_version, updated_by, updated_at, extra) VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (platform) DO UPDATE SET api_version=EXCLUDED.api_version, updated_by=EXCLUDED.updated_by, updated_at=EXCLUDED.updated_at,
		  extra=EXCLUDED.extra`,
		a.Platform, a.APIVersion, a.UpdatedBy, a.UpdatedAt, eb)
	return err
}

func uniqueIDs(in []uuid.UUID) []uuid.UUID {
	seen := map[uuid.UUID]bool{}
	out := make([]uuid.UUID, 0, len(in))
	for _, id := range in {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}
