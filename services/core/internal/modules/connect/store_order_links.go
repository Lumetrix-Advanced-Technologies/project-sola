package connect

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// --- order links ------------------------------------------------------------------------------------------------

const orderLinkCols = `id, connection_id, external_order_id, external_number, order_id, state, external_status, payment_status,
	platform_collected, fulfilled_by_channel, total_minor, coalesce(currency,''), payment_recorded, fulfillment_pushed_at, import_error,
	attempts, placed_at, last_synced_at, created_at, payment_method, tax_minor, fee_minor, fee_entry_id, collected_at, settled_payout_id,
	settled_at, settlement, channel_carrier, channel_tracking, channel_label_ref, rts_at, skip_reason, dismissed_by, dismissed_reason,
	dismissed_at, payment_ref, refund_recorded_at, status_sync_error, status_sync_failed_at, fulfillment_due_at, fulfillment_error,
	pii_redacted_at, rts_requested_at, rts_error, reduced_minor, fulfillment_retry_at, closed_at, channel_remitted_tax_minor,
	dismiss_requested_at, dismiss_requested_by, dismiss_request_reason`

func scanOrderLink(row pgx.Row) (OrderLink, error) {
	var o OrderLink
	err := row.Scan(&o.ID, &o.ConnectionID, &o.ExternalOrderID, &o.ExternalNumber, &o.OrderID, &o.State, &o.ExternalStatus,
		&o.PaymentStatus, &o.PlatformCollected, &o.FulfilledByChannel, &o.TotalMinor, &o.Currency, &o.PaymentRecorded,
		&o.FulfillmentPushedAt, &o.ImportError, &o.Attempts, &o.PlacedAt, &o.LastSyncedAt, &o.CreatedAt, &o.PaymentMethod, &o.TaxMinor,
		&o.FeeMinor, &o.FeeEntryID, &o.CollectedAt, &o.SettledPayoutID, &o.SettledAt, &o.Settlement, &o.ChannelCarrier, &o.ChannelTracking,
		&o.ChannelLabelRef, &o.RTSAt, &o.SkipReason, &o.DismissedBy, &o.DismissedReason, &o.DismissedAt, &o.PaymentRef, &o.RefundRecordedAt,
		&o.StatusSyncError, &o.StatusSyncFailedAt, &o.FulfillmentDueAt, &o.FulfillmentError, &o.PIIRedactedAt, &o.RTSRequestedAt, &o.RTSError,
		&o.ReducedMinor, &o.FulfillmentRetryAt, &o.ClosedAt, &o.ChannelRemittedTaxMinor, &o.DismissRequestedAt, &o.DismissRequestedBy,
		&o.DismissRequestReason)
	o.RTSPending = o.RTSRequestedAt != nil && o.RTSAt == nil
	if errors.Is(err, pgx.ErrNoRows) {
		return o, apperr.NotFound("order link", nil)
	}
	return o, err
}

// orderLinkQuery filters GET /v1/connect/orders (2026-12-05: order_id, keyset paging beyond 100).
type orderLinkQuery struct {
	ConnID  *uuid.UUID
	OrderID *uuid.UUID
	State   string
	After   *orderLinkCursor
	Limit   int
}

type orderLinkCursor struct {
	At time.Time `json:"a"`
	ID uuid.UUID `json:"i"`
}

// queryOrderLinks lists order links newest first (Limit rows; the caller asks one more to know if a page follows).
func queryOrderLinks(ctx context.Context, tx pgx.Tx, q orderLinkQuery) ([]OrderLink, error) {
	var at *time.Time
	var after *uuid.UUID
	if q.After != nil {
		at, after = &q.After.At, &q.After.ID
	}
	return db.AllOrEmpty(ctx, tx, scanOrderLink, `SELECT `+orderLinkCols+` FROM connect.order_links WHERE ($1::uuid IS NULL OR connection_id = $1)
		AND ($2 = '' OR state = $2) AND ($3::uuid IS NULL OR order_id = $3)
		AND ($4::timestamptz IS NULL OR (created_at, id) < ($4, $5::uuid)) ORDER BY created_at DESC, id DESC LIMIT $6`,
		q.ConnID, q.State, q.OrderID, at, after, q.Limit)
}

func getOrderLink(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (OrderLink, error) {
	q := `SELECT ` + orderLinkCols + ` FROM connect.order_links WHERE id=$1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanOrderLink(tx.QueryRow(ctx, q, id))
}

func orderLinkByExternal(ctx context.Context, tx pgx.Tx, connID uuid.UUID, ext string, forUpdate bool) (OrderLink, bool, error) {
	q := `SELECT ` + orderLinkCols + ` FROM connect.order_links WHERE connection_id=$1 AND external_order_id=$2`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	o, err := scanOrderLink(tx.QueryRow(ctx, q, connID, ext))
	if apperr.IsNotFound(err) {
		return o, false, nil
	}
	return o, err == nil, err
}

func orderLinkByOrder(ctx context.Context, tx pgx.Tx, orderID uuid.UUID) (OrderLink, bool, error) {
	o, err := scanOrderLink(tx.QueryRow(ctx, `SELECT `+orderLinkCols+` FROM connect.order_links WHERE order_id=$1`, orderID))
	if apperr.IsNotFound(err) {
		return o, false, nil
	}
	return o, err == nil, err
}

func upsertOrderLink(ctx context.Context, tx pgx.Tx, tid uuid.UUID, o OrderLink, now time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO connect.order_links (id, tenant_id, connection_id, external_order_id, external_number, order_id, state,
		external_status, payment_status, platform_collected, fulfilled_by_channel, total_minor, currency, payment_recorded, import_error,
		attempts, placed_at, last_synced_at, created_at, updated_at, payment_method, tax_minor, fee_minor, skip_reason, payment_ref, closed_at,
		channel_remitted_tax_minor)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,nullif($13,''),$14,$15,$16,$17,$18,$18,$18,left($19,80),$20,$21,$22,$23,
		  CASE WHEN $8 IN ('delivered','cancelled','returned','refunded') THEN $18::timestamptz END, $24)
		ON CONFLICT (tenant_id, connection_id, external_order_id) DO UPDATE SET external_number=EXCLUDED.external_number,
		  closed_at=CASE WHEN EXCLUDED.external_status IN ('delivered','cancelled','returned','refunded')
		    THEN coalesce(connect.order_links.closed_at, EXCLUDED.last_synced_at) END,
		  order_id=coalesce(EXCLUDED.order_id, connect.order_links.order_id), state=EXCLUDED.state, external_status=EXCLUDED.external_status,
		  payment_status=EXCLUDED.payment_status, platform_collected=EXCLUDED.platform_collected, fulfilled_by_channel=EXCLUDED.fulfilled_by_channel,
		  total_minor=EXCLUDED.total_minor, currency=EXCLUDED.currency,
		  payment_recorded=connect.order_links.payment_recorded OR EXCLUDED.payment_recorded, import_error=EXCLUDED.import_error,
		  attempts=connect.order_links.attempts + 1, last_synced_at=EXCLUDED.last_synced_at, updated_at=EXCLUDED.updated_at,
		  payment_method=EXCLUDED.payment_method, tax_minor=EXCLUDED.tax_minor, channel_remitted_tax_minor=EXCLUDED.channel_remitted_tax_minor,
		  fee_minor=CASE WHEN connect.order_links.fee_entry_id IS NULL THEN EXCLUDED.fee_minor ELSE connect.order_links.fee_minor END,
		  skip_reason=EXCLUDED.skip_reason,
		  payment_ref=CASE WHEN connect.order_links.payment_ref <> '' THEN connect.order_links.payment_ref ELSE EXCLUDED.payment_ref END`,
		ids.New(), tid, o.ConnectionID, o.ExternalOrderID, o.ExternalNumber, o.OrderID, o.State, o.ExternalStatus, o.PaymentStatus,
		o.PlatformCollected, o.FulfilledByChannel, o.TotalMinor, o.Currency, o.PaymentRecorded, o.ImportError, max(o.Attempts, 1),
		o.PlacedAt, now, o.PaymentMethod, o.TaxMinor, max(o.FeeMinor, 0), o.SkipReason, o.PaymentRef, max(o.ChannelRemittedTaxMinor, 0))
	return err
}

func setOrderLinkPaymentRef(ctx context.Context, tx pgx.Tx, id uuid.UUID, ref string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET payment_ref=$2, updated_at=$3 WHERE id=$1 AND payment_ref=''`, id, ref, now)
	return err
}

func setStatusSyncError(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET status_sync_error=left($2,480), status_sync_failed_at=$3, updated_at=$3
		WHERE id=$1`, id, msg, now)
	return err
}

func clearStatusSyncError(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET status_sync_error='', status_sync_failed_at=NULL, updated_at=$2
		WHERE id=$1 AND (status_sync_error <> '' OR status_sync_failed_at IS NOT NULL)`, id, now)
	return err
}

// orderLinksToResync are the links to pull again: imported orders whose last status sync failed, and failed imports
// whose error may pass (a dependency, not the order: module_killed, unavailable, timeout, internal), oldest first.
// A link is retried at most every minute.
func orderLinksToResync(ctx context.Context, tx pgx.Tx, connID uuid.UUID, now time.Time, limit int) ([]OrderLink, error) {
	return db.AllOrEmpty(ctx, tx, scanOrderLink, `SELECT `+orderLinkCols+` FROM connect.order_links WHERE connection_id=$1
		AND ((status_sync_error <> '' AND order_id IS NOT NULL AND status_sync_failed_at < $2)
		  OR (state='failed' AND last_synced_at < $2 AND (import_error LIKE 'module_killed:%' OR import_error LIKE 'unavailable:%'
		      OR import_error LIKE 'timeout:%' OR import_error LIKE 'internal:%' OR import_error LIKE 'canceled:%')))
		ORDER BY coalesce(status_sync_failed_at, last_synced_at), id LIMIT $3`, connID, now.Add(-time.Minute), limit)
}

func setOrderLinkPayment(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET payment_recorded=true, collected_at=coalesce(collected_at, $2), updated_at=$2
		WHERE id=$1`, id, now)
	return err
}

func setOrderLinkFee(ctx context.Context, tx pgx.Tx, id uuid.UUID, fee int64, entry uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET fee_minor=$2, fee_entry_id=$3, updated_at=$4 WHERE id=$1`, id, fee, entry, now)
	return err
}

// settleOrderLinks marks channel-collected orders settled (by a payout or a manual settlement).
func settleOrderLinks(ctx context.Context, tx pgx.Tx, connID uuid.UUID, externalIDs []string, payoutID *uuid.UUID, kind string, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE connect.order_links SET settled_payout_id=$3, settled_at=$5, settlement=$4, updated_at=$5
		WHERE connection_id=$1 AND external_order_id = ANY($2) AND settled_at IS NULL`, connID, externalIDs, payoutID, kind, now)
	return tag.RowsAffected(), err
}

func setOrderLinkRTS(ctx context.Context, tx pgx.Tx, id uuid.UUID, f commerce.Fulfillment, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET channel_carrier=left($2,80), channel_tracking=left($3,120),
		channel_label_ref=left($4,120), rts_at=coalesce(rts_at, $5), rts_error='', updated_at=$5 WHERE id=$1`, id, f.Carrier, f.TrackingNumber,
		orDefault(f.LabelRef, f.ExternalID), now)
	return err
}

// setRTSQueued records a ready-to-ship request waiting for the channel (a transient failure left it to the job):
// the order link shows it pending (rts_requested_at, rts_pending) with why (rts_error) until it is ready to ship.
func setRTSQueued(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET rts_requested_at=coalesce(rts_requested_at, $3), rts_error=left($2,480),
		updated_at=$3 WHERE id=$1 AND rts_at IS NULL`, id, msg, now)
	return err
}

// setRTSFailed ends a queued request that cannot succeed (refused, or retries exhausted): no longer pending, the
// error stays for the owner (who may ask again).
func setRTSFailed(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET rts_requested_at=NULL, rts_error=left($2,480), updated_at=$3
		WHERE id=$1 AND rts_at IS NULL`, id, msg, now)
	return err
}

func setOrderLinkFulfilled(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET fulfillment_pushed_at=$2, fulfillment_error='', fulfillment_retry_at=NULL,
		updated_at=$2 WHERE id=$1`, id, now)
	return err
}

// markFulfillmentDue records that owletly owes the channel a shipment of a merchant-shipped order (dispatched, or
// its tracking changed): due until pushed, retried by the tick (catch-up) from fulfillment_retry_at.
func markFulfillmentDue(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, now time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE connect.order_links SET fulfillment_due_at=coalesce(fulfillment_due_at, $2), fulfillment_retry_at=$2,
		fulfillment_error='', updated_at=$2 WHERE order_id=$1 AND NOT fulfilled_by_channel AND fulfillment_pushed_at IS NULL`, orderID, now)
	return tag.RowsAffected() > 0, err
}

// setFulfillmentRetry records why a due fulfillment was not pushed and when the tick tries again (nil = not by
// itself: a refusal the owner fixes, e.g. with a new tracking number, which marks it due again).
func setFulfillmentRetry(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string, retryAt *time.Time, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET fulfillment_error=left($2,480), fulfillment_retry_at=$3, updated_at=$4
		WHERE id=$1 AND fulfillment_pushed_at IS NULL AND fulfillment_due_at IS NOT NULL`, id, msg, retryAt, now)
	return err
}

// clearFulfillmentDue drops a due fulfillment that has nothing to send (no tracking; the channel ships it).
func clearFulfillmentDue(ctx context.Context, tx pgx.Tx, id uuid.UUID, msg string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE connect.order_links SET fulfillment_due_at=NULL, fulfillment_retry_at=NULL, fulfillment_error=left($2,480),
		updated_at=$3 WHERE id=$1 AND fulfillment_pushed_at IS NULL`, id, msg, now)
	return err
}

// dueFulfillments are a connection's fulfillments owed to the channel whose retry time has come, oldest first.
func dueFulfillments(ctx context.Context, tx pgx.Tx, connID uuid.UUID, now time.Time, limit int) ([]OrderLink, error) {
	return db.AllOrEmpty(ctx, tx, scanOrderLink, `SELECT `+orderLinkCols+` FROM connect.order_links WHERE connection_id=$1 AND fulfillment_due_at IS NOT NULL
		AND fulfillment_pushed_at IS NULL AND fulfillment_retry_at <= $2 AND order_id IS NOT NULL
		ORDER BY fulfillment_due_at, id LIMIT $3`, connID, now, limit)
}

// rearmFulfillments makes every due fulfillment of a connection eligible now (resume, ops un-kill, "Sync now").
func rearmFulfillments(ctx context.Context, tx pgx.Tx, connID uuid.UUID, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE connect.order_links SET fulfillment_retry_at=$2, updated_at=$2 WHERE connection_id=$1
		AND fulfillment_due_at IS NOT NULL AND fulfillment_pushed_at IS NULL`, connID, now)
	return tag.RowsAffected(), err
}

// rearmSourcing makes every confirmed, unplaced sourcing order of a connection eligible now.
func rearmSourcing(ctx context.Context, tx pgx.Tx, connID uuid.UUID, now time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE connect.sourcing_orders SET place_retry_at=$2 WHERE connection_id=$1 AND status='confirmed'`, connID, now)
	return tag.RowsAffected(), err
}

type catchUpRow struct {
	TenantID, ConnectionID uuid.UUID
	Kind                   string
}

// catchUpDue lists the connections with fulfillments or sourcing orders to retry now (SECURITY DEFINER, ids only).
func catchUpDue(ctx context.Context, tx pgx.Tx, now time.Time, limit int) ([]catchUpRow, error) {
	return db.All(ctx, tx, func(row pgx.Row) (r catchUpRow, err error) {
		err = row.Scan(&r.TenantID, &r.ConnectionID, &r.Kind)
		return r, err
	}, `SELECT tenant_id, connection_id, kind FROM connect.catchup_due($1, $2)`, now, limit)
}

func listOrderLinks(ctx context.Context, tx pgx.Tx, connID *uuid.UUID, state string, limit int) ([]OrderLink, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return db.AllOrEmpty(ctx, tx, scanOrderLink, `SELECT `+orderLinkCols+` FROM connect.order_links WHERE ($1::uuid IS NULL OR connection_id = $1)
		AND ($2 = '' OR state = $2) ORDER BY created_at DESC, id DESC LIMIT $3`, connID, state, limit)
}
