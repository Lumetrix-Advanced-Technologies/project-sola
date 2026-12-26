package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// The sync engine (ADR-0025 §2). Every stream runs as a SKIP LOCKED job per connection:
//
//   orders    pull since the cursor (+ webhooks as hints) → contracts.Orders.ImportOrder (idempotent), status
//             changes, channel-collected payments (sales + books through the clearing account), cancellations
//   inventory owletly leads stock: available − buffer (capped by max, 0 while paused) pushed to every linked
//             listing, debounced after stock changes and reconciled periodically
//   catalog   pull → links by SKU, then barcode, then a proposed title match the owner confirms; push (publish)
//             owletly products when catalog_source = owletly
//   payouts   pull → books: Dr bank, Dr fees / shipping / refunds, Cr the connection's clearing account
//
// Gate per run: connection active, not killed by ops (per connection) or by the platform flag, the capability
// declared, the stream's sync toggle on, not rate limited. A throttled call defers the job (jobs.RetryAfter) and
// records the connection's rate-limit state; failures count towards failures_before_error.

var errSkip = errors.New("connect: sync skipped")

// gate decides whether a stream may run now.
func (s *service) gate(ctx context.Context, tid uuid.UUID, c Connection, need commerce.Capability, toggle bool) error {
	switch {
	case c.Status != StatusActive, c.OpsKilled, !toggle, !s.platformEnabled(ctx, tid, c.Platform):
		return errSkip
	}
	if need != "" {
		has := false
		for _, x := range c.Capabilities {
			has = has || commerce.Capability(x) == need
		}
		if !has {
			return errSkip
		}
	}
	if c.RateLimitedUntil != nil && c.RateLimitedUntil.After(s.now()) {
		return jobs.RetryAfter(apperr.RateLimited("channel rate limit"), c.RateLimitedUntil.Sub(s.now())+time.Second)
	}
	return nil
}

// run records one sync run and the connection's health; it turns provider throttling into a job delay.
type runRec struct {
	SyncRun
	tid  uuid.UUID
	conn Connection
	// itemErrs keeps the first item failures (code + message) so a failed or partial run says why (2026-12-05: a
	// run whose items all failed was stored as failed / items_failed with no error text).
	itemErrs []runItemError
}

// runItemError is one failed item of a run (detail.item_errors; ids and error text only, never buyer data).
type runItemError struct {
	Ref     string `json:"ref,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
	// OrderLinkID: the order link of a failed order (state failed: retried, or dismissed from the orders tab)
	OrderLinkID string `json:"order_link_id,omitempty"`
}

const maxRunItemErrors = 5

// itemFailed counts a failed item and keeps its error (the first maxRunItemErrors).
func (r *runRec) itemFailed(ref string, err error) {
	r.ItemsFailed++
	if err == nil || len(r.itemErrs) >= maxRunItemErrors {
		return
	}
	e := apperr.From(err)
	msg := e.Message
	if e.Kind == apperr.KindInternal {
		msg = "internal error"
	}
	r.itemErrs = append(r.itemErrs, runItemError{Ref: cleanText(ref, 150), Code: e.Code, Message: cleanText(msg, 300)})
}

// orderFailed is itemFailed for a channel order: named by its number and id (orderRef) and, once connect recorded
// the failure, by its order link (2026-12-05 review: webhook runs named the raw external order id only).
func (s *service) orderFailed(ctx context.Context, r *runRec, o commerce.ExternalOrder, err error) {
	n := len(r.itemErrs)
	r.itemFailed(orderRef(o), err)
	if len(r.itemErrs) == n {
		return
	}
	_ = s.d.DB.InTenantReadTx(ctx, r.tid, func(tx pgx.Tx) error {
		l, ok, err := orderLinkByExternal(ctx, tx, r.conn.ID, o.ExternalID, false)
		if err == nil && ok {
			r.itemErrs[n].OrderLinkID = l.ID.String()
		}
		return err
	})
}

func (s *service) startRun(tid uuid.UUID, c Connection, kind, trigger string) *runRec {
	if trigger == "" {
		trigger = TriggerSchedule
	}
	return &runRec{SyncRun: SyncRun{ID: ids.New(), ConnectionID: c.ID, Kind: kind, Trigger: trigger, StartedAt: s.now()}, tid: tid, conn: c}
}

// finish stores the run; err nil = succeeded (partial when items failed). It returns the error the job should
// return (nil, jobs.RetryAfter or the original error).
func (s *service) finish(ctx context.Context, r *runRec, err error, detail map[string]any) error {
	now := s.now()
	r.FinishedAt = &now
	var rl *time.Time
	ok := err == nil
	switch {
	case err == nil && r.ItemsFailed > 0 && r.ItemsOK == 0:
		r.Status = "failed"
		ok = false
	case err == nil && r.ItemsFailed > 0:
		r.Status = "partial"
	case err == nil:
		r.Status = "succeeded"
	default:
		r.ErrorCode, r.Error = apperr.From(err).Code, apperr.From(err).Message
		if d, isRL := commerce.RetryAfterOf(err); isRL {
			r.Status = "rate_limited"
			t := now.Add(d)
			rl = &t
		} else {
			r.Status = "failed"
		}
	}
	if len(r.itemErrs) > 0 {
		if detail == nil {
			detail = map[string]any{}
		}
		detail["item_errors"] = r.itemErrs
	}
	if detail != nil {
		r.Detail, _ = json.Marshal(detail)
	}
	if (r.Status == "failed" || r.Status == "partial") && r.Error == "" && r.ItemsFailed > 0 {
		// the run itself worked but items failed: say which and why (the first item's error)
		total := r.ItemsOK + r.ItemsFailed
		r.Error = fmt.Sprintf("%d of %d items failed", r.ItemsFailed, total)
		if len(r.itemErrs) > 0 {
			first := r.itemErrs[0]
			r.Error += ": " + strings.TrimSpace(first.Code+" "+first.Message)
			if first.Ref != "" {
				r.Error += " (" + first.Ref + ")"
			}
			if r.Status == "failed" {
				r.ErrorCode = first.Code
			}
		}
	}
	if r.Status == "failed" && r.ErrorCode == "" {
		r.ErrorCode = "items_failed"
	}
	// the run is recorded even when the job's context is done (timeout, shutdown): every statement below runs on a
	// context that is not cancelled with it, bounded on its own (2026-12-05 review: insertRun ran on the expired
	// context, so a timed-out run left no row, no failure count and no sync_failed event)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	cfg, _ := s.settings(ctx, r.tid)
	derr := s.d.DB.InTenantTx(ctx, r.tid, func(tx pgx.Tx) error {
		if err := insertRun(ctx, tx, r.tid, r.SyncRun); err != nil {
			return err
		}
		if r.Status == "rate_limited" { // throttling is not a failure of the connection
			_, err := tx.Exec(ctx, `UPDATE connect.connections SET rate_limited_until=$2 WHERE id=$1`, r.ConnectionID, rl)
			return err
		}
		failures, err := recordOutcome(ctx, tx, r.ConnectionID, ok, r.ErrorCode, r.Error, nil, now)
		if err != nil || ok {
			return err
		}
		if err := s.publish(ctx, tx, r.tid, contracts.EventConnectSyncFailed, r.ConnectionID.String(), contracts.SyncFailedEvent{
			ConnectionID: r.ConnectionID, Platform: r.conn.Platform, Kind: r.Kind, ErrorCode: r.ErrorCode, Failures: failures}); err != nil {
			return err
		}
		if r.ErrorCode == commerce.ErrUnauthorized.Code {
			return s.markError(ctx, tx, r.tid, r.conn, "reconnect_required", "the channel refused the credentials; reconnect it")
		}
		if failures >= cfg.FailuresBeforeError {
			return s.markError(ctx, tx, r.tid, r.conn, "too_many_failures", fmt.Sprintf("%d syncs failed in a row", failures))
		}
		return nil
	})
	if derr != nil {
		s.d.Log.Error("connect: could not record a sync run", "connection", r.ConnectionID, "err", derr)
	}
	if err == nil {
		return nil
	}
	if d, isRL := commerce.RetryAfterOf(err); isRL {
		return jobs.RetryAfter(err, d)
	}
	if apperr.HasCode(err, commerce.ErrUnauthorized.Code) {
		return jobs.Permanent(err) // retrying cannot help: the owner reconnects
	}
	return err
}

// connFor loads a connection for a job (nil, errSkip when gone).
func (s *service) connFor(ctx context.Context, tid, id uuid.UUID) (Connection, error) {
	c, err := s.getConnection(ctx, tid, id)
	if apperr.IsNotFound(err) {
		return c, errSkip
	}
	return c, err
}

// --- fulfillment ----------------------------------------------------------------------------------------------------

// PushFulfillment sends owletly's shipment (courier + tracking) back to the channel order. The order link keeps the
// fulfillment due until it is pushed (markFulfillmentDue at dispatch): a paused or killed connection, a platform
// switched off or a channel outage only postpone it (fulfillment_error says why, fulfillment_retry_at when the tick's
// catch-up tries again; 2026-12-05 review: a skipped or dead push job was lost and the channel never got the
// tracking). Courier and tracking come from the sales order when the caller has none (catch-up).
func (s *service) PushFulfillment(ctx context.Context, tid, orderID uuid.UUID, courier, tracking string) error {
	var link OrderLink
	var ok bool
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		link, ok, err = orderLinkByOrder(ctx, tx, orderID)
		return err
	}); err != nil || !ok {
		return err
	}
	if link.FulfillmentPushedAt != nil {
		return nil
	}
	now := s.now()
	note := func(msg string, retryAt *time.Time) { // recorded even when the job's context is done
		nctx := context.WithoutCancel(ctx)
		_ = s.d.DB.InTenantTx(nctx, tid, func(tx pgx.Tx) error {
			return setFulfillmentRetry(nctx, tx, link.ID, msg, retryAt, s.now())
		})
	}
	if link.FulfilledByChannel {
		if link.FulfillmentDueAt != nil {
			_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return clearFulfillmentDue(ctx, tx, link.ID, "", now) })
		}
		return nil
	}
	if tracking == "" {
		if orders, err := ports.Get[contracts.Orders](s.d.Ports); err == nil {
			if o, err := orders.GetOrder(ctx, tid, orderID); err == nil {
				courier, tracking = o.Courier, o.TrackingID
			}
		}
	}
	if tracking == "" { // nothing to tell the channel (yet): a tracking attached later marks it due again
		if link.FulfillmentDueAt != nil {
			_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
				return clearFulfillmentDue(ctx, tx, link.ID, "no tracking number to send", now)
			})
		}
		return nil
	}
	c, err := s.connFor(ctx, tid, link.ConnectionID)
	if err != nil {
		return err
	}
	if c.Status == StatusDisconnected {
		note("connection disconnected: the shipment was not sent to "+c.Platform, nil)
		return nil
	}
	if err := s.gate(ctx, tid, c, commerce.CapFulfillmentWrite, c.Settings.Sync.Fulfillment); err != nil {
		if errors.Is(err, errSkip) { // kept due: the tick tries again (and at once on resume / un-kill / "Sync now")
			at := now.Add(fulfillmentWait)
			note("waiting: "+s.notSyncingReason(ctx, tid, c, commerce.CapFulfillmentWrite, c.Settings.Sync.Fulfillment), &at)
			return nil
		}
		if d, ok := commerce.RetryAfterOf(err); ok {
			at := now.Add(d)
			note("waiting: the channel's rate limit", &at)
		}
		return err
	}
	r := s.startRun(tid, c, RunFulfillment, TriggerEvent)
	p, err := s.provider(ctx, tid, c)
	if err == nil {
		_, err = p.CreateFulfillment(ctx, commerce.FulfillmentInput{ExternalOrderID: link.ExternalOrderID, Carrier: courier,
			TrackingNumber: tracking, NotifyCustomer: true, Ref: "owletly:" + orderID.String()})
	}
	if err != nil {
		e := apperr.From(err)
		msg := cleanText(e.Code+": "+e.Message, 480)
		switch d, rl := commerce.RetryAfterOf(err); {
		case rl:
			at := now.Add(d)
			note(msg, &at)
		case commerce.IsRetryable(err) || e.Kind == apperr.KindInternal || e.Kind == apperr.KindUnavailable:
			at := now.Add(fulfillmentRetry)
			note(msg, &at)
		case apperr.HasCode(err, commerce.ErrUnauthorized.Code): // credentials: sent once the owner reconnects
			at := now.Add(fulfillmentRetry)
			note("waiting: "+msg, &at)
			_ = s.finish(ctx, r, err, map[string]any{"order_id": orderID})
			return jobs.Permanent(err)
		default: // refused for good (unknown order, invalid tracking): the owner fixes it
			note(msg, nil)
			_ = s.finish(ctx, r, err, map[string]any{"order_id": orderID})
			return jobs.Permanent(err)
		}
		return s.finish(ctx, r, err, map[string]any{"order_id": orderID})
	}
	r.ItemsOK = 1
	nctx := context.WithoutCancel(ctx)
	_ = s.d.DB.InTenantTx(nctx, tid, func(tx pgx.Tx) error { return setOrderLinkFulfilled(nctx, tx, link.ID, s.now()) })
	return s.finish(ctx, r, nil, map[string]any{"carrier": courier})
}

// fulfillmentWait / fulfillmentRetry: when a due fulfillment is tried again while the connection does not sync, and
// after a transient failure (the push job's own retries come first).
const (
	fulfillmentWait  = 5 * time.Minute
	fulfillmentRetry = 10 * time.Minute
)

// notSyncingReason says in words why gate skipped a stream.
func (s *service) notSyncingReason(ctx context.Context, tid uuid.UUID, c Connection, need commerce.Capability, toggle bool) string {
	switch {
	case c.Status == StatusPaused:
		return "the connection is paused"
	case c.Status == StatusError:
		return "the connection needs attention (" + orDefault(c.LastErrorCode, "error") + ")"
	case c.Status != StatusActive:
		return "the connection is " + c.Status
	case c.OpsKilled:
		return "operations stopped this connection"
	case !s.platformEnabled(ctx, tid, c.Platform):
		return c.Platform + " is switched off on Owletly"
	case !toggle:
		return "this sync is switched off in the connection's settings"
	}
	return "the channel does not support " + string(need)
}

// CatchUp retries a connection's due work (job connect.catch_up, queued by the tick): fulfillments owed to the
// channel and confirmed sourcing orders not placed yet.
func (s *service) CatchUp(ctx context.Context, tid, connID uuid.UUID, kind string) error {
	now := s.now()
	switch kind {
	case "fulfillment":
		due, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) ([]OrderLink, error) {
			return dueFulfillments(ctx, tx, connID, now, 50)
		})
		if err != nil {
			return err
		}
		var retryErr error
		for _, l := range due {
			err := s.PushFulfillment(ctx, tid, *l.OrderID, "", "")
			if err == nil || errors.Is(err, errSkip) {
				continue
			}
			if _, rl := commerce.RetryAfterOf(err); rl {
				return err // the rest waits for the channel's rate limit (their retry time is unchanged)
			}
			if !jobs.IsPermanent(err) && retryErr == nil {
				retryErr = err // recorded on its link; the others still run
			}
		}
		return retryErr
	case "sourcing":
		var ids []uuid.UUID
		if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT id FROM connect.sourcing_orders WHERE connection_id=$1 AND status='confirmed'
				AND place_retry_at <= $2 ORDER BY place_retry_at, id LIMIT 50`, connID, now)
			if err != nil {
				return err
			}
			ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
			return err
		}); err != nil {
			return err
		}
		return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			for _, id := range ids { // the place job owns the retries (dead jobs do not hold the unique key)
				if err := s.enqueue(ctx, tx, tid, JobPlaceSourcing, map[string]any{"sourcing_order_id": id}, "connect:source:place:"+id.String(), time.Time{}); err != nil {
					return err
				}
			}
			return nil
		})
	}
	return jobs.Permanent(fmt.Errorf("connect: unknown catch-up kind %q", kind))
}

var _ = db.WithTx
