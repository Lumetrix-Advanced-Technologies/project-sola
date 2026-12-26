package shield

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/db"
)

// ---------------------------------------------------------------------------------------------
// courier history cache
// ---------------------------------------------------------------------------------------------

type cachedHistory struct {
	Provider  string
	Delivered int
	Returned  int
	Cancelled int
	FetchedAt time.Time
}

func (store) cachedHistories(ctx context.Context, tx pgx.Tx, phoneHMAC string) (map[string]cachedHistory, error) {
	rows, err := tx.Query(ctx, `SELECT provider, delivered, returned, cancelled, fetched_at FROM shield.courier_history_cache
		WHERE phone_hmac=$1`, phoneHMAC)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]cachedHistory{}
	for rows.Next() {
		var h cachedHistory
		if err := rows.Scan(&h.Provider, &h.Delivered, &h.Returned, &h.Cancelled, &h.FetchedAt); err != nil {
			return nil, err
		}
		out[h.Provider] = h
	}
	return out, rows.Err()
}

func (store) putHistory(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, id uuid.UUID, phoneHMAC string, h cachedHistory) error {
	_, err := tx.Exec(ctx, `INSERT INTO shield.courier_history_cache (id, tenant_id, phone_hmac, provider, delivered, returned, cancelled, fetched_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (tenant_id, phone_hmac, provider) DO UPDATE SET delivered=EXCLUDED.delivered, returned=EXCLUDED.returned,
		  cancelled=EXCLUDED.cancelled, fetched_at=EXCLUDED.fetched_at`,
		id, tenantID, phoneHMAC, h.Provider, h.Delivered, h.Returned, h.Cancelled, h.FetchedAt)
	return err
}

func (store) flushHistory(ctx context.Context, tx pgx.Tx, phoneHMAC string) (int64, error) {
	var tag interface{ RowsAffected() int64 }
	var err error
	if phoneHMAC == "" {
		tag, err = tx.Exec(ctx, `DELETE FROM shield.courier_history_cache`)
	} else {
		tag, err = tx.Exec(ctx, `DELETE FROM shield.courier_history_cache WHERE phone_hmac=$1`, phoneHMAC)
	}
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// ---------------------------------------------------------------------------------------------
// local outcomes
// ---------------------------------------------------------------------------------------------

func (store) insertLocalOutcome(ctx context.Context, tx pgx.Tx, tenantID, id, orderID uuid.UUID, contactID *uuid.UUID,
	phoneHMAC, outcome string, at time.Time, source string, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `INSERT INTO shield.local_outcomes (id, tenant_id, order_id, contact_id, phone_hmac, pepper_version,
		outcome, occurred_at, source, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT (tenant_id, order_id) DO NOTHING`, id, tenantID, orderID, contactID, phoneHMAC, pepperVersion, outcome, at, source, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (store) localCounts(ctx context.Context, tx pgx.Tx, phoneHMAC string) (dl, rl int, err error) {
	err = tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE outcome='delivered'), count(*) FILTER (WHERE outcome IN ('refused','returned'))
		FROM shield.local_outcomes WHERE phone_hmac=$1`, phoneHMAC).Scan(&dl, &rl)
	return dl, rl, err
}

type localOutcome struct {
	OrderID    uuid.UUID
	PhoneHMAC  string
	Outcome    string
	OccurredAt time.Time
}

func (store) localOutcome(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (*localOutcome, error) {
	var o localOutcome
	err := tx.QueryRow(ctx, `SELECT order_id, phone_hmac, outcome, occurred_at FROM shield.local_outcomes WHERE order_id=$1`, orderID).
		Scan(&o.OrderID, &o.PhoneHMAC, &o.Outcome, &o.OccurredAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &o, err
}

func (store) allLocalOutcomes(ctx context.Context, tx pgx.Tx, since time.Time) ([]localOutcome, error) {
	return db.All(ctx, tx, func(row pgx.Row) (o localOutcome, err error) {
		err = row.Scan(&o.OrderID, &o.PhoneHMAC, &o.Outcome, &o.OccurredAt)
		return o, err
	}, `SELECT order_id, phone_hmac, outcome, occurred_at FROM shield.local_outcomes WHERE occurred_at >= $1
		ORDER BY occurred_at`, since)
}

// ---------------------------------------------------------------------------------------------
// blacklist reports (tenant view)
// ---------------------------------------------------------------------------------------------

const reportCols = `id, order_id, contact_id, reason_code, note, status, verified, verified_at, verified_by, created_by, expires_at,
	withdrawn_at, created_at, updated_at`

func scanReport(row pgx.Row) (BlacklistReport, error) {
	var r BlacklistReport
	err := row.Scan(&r.ID, &r.OrderID, &r.ContactID, &r.ReasonCode, &r.Note, &r.Status, &r.Verified, &r.VerifiedAt, &r.VerifiedBy,
		&r.CreatedBy, &r.ExpiresAt, &r.WithdrawnAt, &r.CreatedAt, &r.UpdatedAt)
	return r, err
}

func (store) insertReport(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, r BlacklistReport, phoneHMAC string) error {
	_, err := tx.Exec(ctx, `INSERT INTO shield.blacklist_reports (id, tenant_id, order_id, contact_id, phone_hmac, reason_code, note,
		status, verified, verified_at, verified_by, created_by, expires_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$14)`,
		r.ID, tenantID, r.OrderID, r.ContactID, phoneHMAC, r.ReasonCode, r.Note, r.Status, r.Verified, r.VerifiedAt, r.VerifiedBy,
		r.CreatedBy, r.ExpiresAt, r.CreatedAt)
	return err
}

func (store) report(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (BlacklistReport, string, error) {
	q := `SELECT ` + reportCols + `, phone_hmac FROM shield.blacklist_reports WHERE id=$1`
	if lock {
		q += ` FOR UPDATE`
	}
	var r BlacklistReport
	var phone string
	err := tx.QueryRow(ctx, q, id).Scan(&r.ID, &r.OrderID, &r.ContactID, &r.ReasonCode, &r.Note, &r.Status, &r.Verified, &r.VerifiedAt,
		&r.VerifiedBy, &r.CreatedBy, &r.ExpiresAt, &r.WithdrawnAt, &r.CreatedAt, &r.UpdatedAt, &phone)
	return r, phone, notFound(err, "blacklist report", id)
}

func (store) activeReport(ctx context.Context, tx pgx.Tx, phoneHMAC string) (*BlacklistReport, error) {
	r, err := scanReport(tx.QueryRow(ctx, `SELECT `+reportCols+` FROM shield.blacklist_reports WHERE phone_hmac=$1 AND status='active'`, phoneHMAC))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &r, err
}

func (store) reportsForOrder(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) ([]BlacklistReport, error) {
	return db.All(ctx, tx, scanReport, `SELECT `+reportCols+` FROM shield.blacklist_reports WHERE order_id=$1 AND status='active' AND NOT verified FOR UPDATE`, orderID)
}

func (store) updateReport(ctx context.Context, tx pgx.Tx, r *BlacklistReport, now time.Time) error {
	r.UpdatedAt = now
	_, err := tx.Exec(ctx, `UPDATE shield.blacklist_reports SET status=$2, verified=$3, verified_at=$4, verified_by=$5, withdrawn_at=$6,
		updated_at=$7 WHERE id=$1`, r.ID, r.Status, r.Verified, r.VerifiedAt, r.VerifiedBy, r.WithdrawnAt, now)
	return err
}

// listReports lists the merchant's reports; an active report past its expiry is shown (and
// filtered) as "expired" — it no longer counts, and is stored as expired on the next report.
func (store) listReports(ctx context.Context, tx pgx.Tx, status string, now time.Time, afterAt *time.Time, afterID uuid.UUID, limit int) ([]BlacklistReport, error) {
	args := []any{now}
	cols := strings.Replace(reportCols, "status,", "CASE WHEN status = 'active' AND expires_at <= $1 THEN 'expired' ELSE status END,", 1)
	q := `SELECT ` + cols + ` FROM shield.blacklist_reports WHERE true`
	switch status {
	case "":
	case "active":
		q += " AND status = 'active' AND expires_at > $1"
	case reportExpired:
		q += " AND (status = 'expired' OR (status = 'active' AND expires_at <= $1))"
	default:
		args = append(args, status)
		q += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if afterAt != nil {
		args = append(args, *afterAt, afterID)
		q += fmt.Sprintf(" AND (created_at, id) < ($%d, $%d)", len(args)-1, len(args))
	}
	args = append(args, limit)
	q += fmt.Sprintf(" ORDER BY created_at DESC, id DESC LIMIT $%d", len(args))
	return db.AllOrEmpty(ctx, tx, scanReport, q, args...)
}

// repointContact moves rows of merged contacts to the winner (crm.contact.merged).
func (store) repointContact(ctx context.Context, tx pgx.Tx, winner uuid.UUID, merged []uuid.UUID) (int64, error) {
	var total int64
	for _, t := range []string{"assessments", "verifications", "local_outcomes", "blacklist_reports"} {
		tag, err := tx.Exec(ctx, `UPDATE shield.`+t+` SET contact_id=$1 WHERE contact_id = ANY($2)`, winner, merged)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
	}
	return total, nil
}

// eraseContact removes the contact's personal traces from shield's tenant tables (crm.contact.archived, reason erasure).
func (store) eraseContact(ctx context.Context, tx pgx.Tx, contactID uuid.UUID) (int64, error) {
	var total int64
	stmts := []string{
		`DELETE FROM shield.courier_history_cache WHERE phone_hmac IN (
		   SELECT phone_hmac FROM shield.assessments WHERE contact_id=$1 AND phone_hmac IS NOT NULL
		   UNION SELECT phone_hmac FROM shield.local_outcomes WHERE contact_id=$1)`,
		`UPDATE shield.voice_calls SET transcript=NULL, new_address=NULL, script='{}'::jsonb
		   WHERE order_id IN (SELECT order_id FROM shield.verifications WHERE contact_id=$1)`,
		`UPDATE shield.assessments SET contact_id=NULL, device_hmac=NULL, device_recorded_at=NULL WHERE contact_id=$1`,
		`UPDATE shield.verifications SET contact_id=NULL WHERE contact_id=$1`,
		`UPDATE shield.local_outcomes SET contact_id=NULL WHERE contact_id=$1`,
		`UPDATE shield.blacklist_reports SET contact_id=NULL, note=NULL WHERE contact_id=$1`,
	}
	for _, q := range stmts {
		tag, err := tx.Exec(ctx, q, contactID)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
	}
	return total, nil
}
