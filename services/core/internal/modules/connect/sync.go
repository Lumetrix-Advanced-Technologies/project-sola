package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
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
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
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

// --- orders -------------------------------------------------------------------------------------------------------

const maxOrderPages = 5

// PullOrders imports channel orders created or updated since the cursor.
func (s *service) PullOrders(ctx context.Context, tid, connID uuid.UUID, trigger string) error {
	c, err := s.connFor(ctx, tid, connID)
	if err != nil {
		return err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	// the next poll is scheduled even when this one is skipped (stream off, no orders.read): the tick must not
	// re-enqueue such a connection every 30 seconds
	_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		return setNextPoll(ctx, tx, c.ID, "next_orders_poll_at", s.now().Add(time.Duration(cfg.OrdersPollSeconds)*time.Second))
	})
	if err := s.gate(ctx, tid, c, commerce.CapOrdersRead, c.Settings.Sync.Orders); err != nil {
		return err
	}
	r := s.startRun(tid, c, RunOrders, trigger)
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return s.finish(ctx, r, err, nil)
	}
	var cursor string
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		cursor, err = getCursor(ctx, tx, c.ID, "orders")
		return err
	}); err != nil {
		return s.finish(ctx, r, err, nil)
	}
	imported, more := 0, false
	for page := 0; page < maxOrderPages; page++ {
		pg, err := p.ListOrders(ctx, commerce.OrderQuery{Cursor: commerce.Cursor(cursor), Limit: 50})
		if err != nil {
			return s.finish(ctx, r, err, map[string]any{"imported": imported})
		}
		more = pg.HasMore
		for _, o := range pg.Items {
			created, err := s.applyExternalOrder(ctx, tid, c, o)
			if err != nil {
				if streamError(err) {
					// not this order's fault (a module paused by ops, a dependency down, a timeout): stop before the
					// cursor moves past this page, so nothing the channel changed is lost (2026-12-05 review: a
					// cancellation that met a killed sales module was counted as an item failure and skipped for good)
					return s.finish(ctx, r, err, map[string]any{"imported": imported})
				}
				s.orderFailed(ctx, r, o, err)
				continue
			}
			r.ItemsOK++
			if created {
				imported++
			}
		}
		if string(pg.Next) != cursor {
			cursor = string(pg.Next)
			if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return setCursor(ctx, tx, tid, c.ID, "orders", cursor, s.now()) }); err != nil {
				return s.finish(ctx, r, err, nil)
			}
		}
		if !pg.HasMore {
			break
		}
	}
	if more { // a backlog larger than one run: continue now instead of waiting for the next poll
		_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			return s.enqueue(ctx, tx, tid, JobPullOrders, connJob{ConnectionID: c.ID, Trigger: trigger},
				"connect:orders-more:"+c.ID.String()+":"+digestHex([]byte(cursor))[:16], time.Time{})
		})
	}
	// P2h: gateways' settlement reports (adapters that offer them), at most every payouts poll interval
	if _, ok := p.(commerce.SettlementReporter); ok && s.d.Flags.Enabled(ctx, tid, FlagSettlementReports) && s.settlementsDue(ctx, tid, c, cfg) {
		if serr := s.PullSettlements(ctx, tid, c, p); serr != nil {
			s.d.Log.Warn("connect: settlement reports not pulled", "connection", c.ID, "code", apperr.From(serr).Code)
		}
	}
	// orders whose status change (or import) failed for a reason that may pass: pulled again and re-applied
	resynced, rerr := s.retryOrderSyncs(ctx, tid, c, p, 20)
	if rerr != nil && streamError(rerr) {
		return s.finish(ctx, r, rerr, map[string]any{"imported": imported, "more": more})
	}
	return s.finish(ctx, r, nil, map[string]any{"imported": imported, "more": more, "resynced": resynced})
}

// orderRef names an order in run errors: the channel's order number and its id (2026-12-05: webhook runs named the
// raw external id only).
func orderRef(o commerce.ExternalOrder) string {
	if o.Number != "" && o.Number != o.ExternalID {
		return o.Number + " (" + o.ExternalID + ")"
	}
	return o.ExternalID
}

// streamError reports an error that is not the order's fault and should stop a stream instead of being counted as a
// failed item: a module paused by a kill switch (503 module_killed, D-064), a dependency unavailable or throttled,
// a timeout or a cancelled run.
func streamError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	if _, ok := commerce.RetryAfterOf(err); ok {
		return true
	}
	e := apperr.From(err)
	return e.Code == "module_killed" || e.Kind == apperr.KindUnavailable || e.Kind == apperr.KindRateLimited
}

// retryOrderSyncs pulls again the imported orders whose last status sync failed (status_sync_error) and the failed
// imports whose error may pass (dependency errors), and re-applies them. Returns how many succeeded; a stream error
// stops it.
func (s *service) retryOrderSyncs(ctx context.Context, tid uuid.UUID, c Connection, p commerce.Provider, limit int) (int, error) {
	var due []OrderLink
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		due, err = orderLinksToResync(ctx, tx, c.ID, s.now(), limit)
		return err
	}); err != nil || len(due) == 0 {
		return 0, err
	}
	n := 0
	for _, l := range due {
		o, err := p.GetOrder(ctx, l.ExternalOrderID)
		if err != nil {
			if apperr.IsNotFound(err) {
				_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return clearStatusSyncError(ctx, tx, l.ID, s.now()) })
				continue
			}
			if streamError(err) || commerce.IsRetryable(err) {
				return n, err
			}
			continue
		}
		if _, err := s.applyExternalOrder(ctx, tid, c, o); err != nil {
			if streamError(err) {
				return n, err
			}
			continue
		}
		n++
	}
	return n, nil
}

// applyExternalOrder imports a new channel order or applies changes to one already imported. It reports whether a
// sales order was created.
func (s *service) applyExternalOrder(ctx context.Context, tid uuid.UUID, c Connection, o commerce.ExternalOrder) (bool, error) {
	if err := o.Validate(); err != nil {
		s.recordOrderFailure(ctx, tid, c, o, "invalid_order", err.Error())
		return false, apperr.Unprocessable("invalid_order", err.Error())
	}
	var link OrderLink
	var known bool
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		link, known, err = orderLinkByExternal(ctx, tx, c.ID, o.ExternalID, false)
		return err
	}); err != nil {
		return false, err
	}
	if known && link.OrderID != nil {
		err := s.syncOrderStatus(ctx, tid, c, link, o)
		s.markStatusSync(ctx, tid, link, err)
		return false, err
	}
	if !known && o.Test {
		// a test order (Shopify Bogus Gateway / test mode): never imported, no stock, no money (2026-12-05 review)
		now := s.now()
		return false, s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			return upsertOrderLink(ctx, tx, tid, OrderLink{ConnectionID: c.ID, ExternalOrderID: o.ExternalID, ExternalNumber: o.Number,
				State: "skipped", ExternalStatus: o.Status, PaymentStatus: o.PaymentStatus, PlatformCollected: o.PlatformCollected,
				FulfilledByChannel: o.FulfilledByChannel, TotalMinor: o.Total.Minor, Currency: o.Currency, PlacedAt: &o.PlacedAt,
				PaymentMethod: o.PaymentMethod, SkipReason: "test_order"}, now)
		})
	}
	if !known {
		// one history policy for every platform (the simulator included): open orders placed up to 30 days before
		// the connection are imported; orders already closed before it (or older) never are
		if ok, why := commerce.ImportableHistory(o, c.ConnectedAt); !ok {
			now := s.now()
			return false, s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
				return upsertOrderLink(ctx, tx, tid, OrderLink{ConnectionID: c.ID, ExternalOrderID: o.ExternalID, ExternalNumber: o.Number,
					State: "skipped", ExternalStatus: o.Status, PaymentStatus: o.PaymentStatus, PlatformCollected: o.PlatformCollected,
					FulfilledByChannel: o.FulfilledByChannel, TotalMinor: o.Total.Minor, Currency: o.Currency, PlacedAt: &o.PlacedAt,
					PaymentMethod: o.PaymentMethod, SkipReason: why}, now)
			})
		}
	}
	if known && link.State == "skipped" && link.SkipReason != "" {
		return false, nil // history left out once stays out
	}
	if o.Status == commerce.OrderCancelled || o.Status == commerce.OrderRefunded {
		// cancelled before owletly saw it: nothing to reserve or book
		now := s.now()
		return false, s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			return upsertOrderLink(ctx, tx, tid, OrderLink{ConnectionID: c.ID, ExternalOrderID: o.ExternalID, ExternalNumber: o.Number,
				State: "skipped", ExternalStatus: o.Status, PaymentStatus: o.PaymentStatus, PlatformCollected: o.PlatformCollected,
				FulfilledByChannel: o.FulfilledByChannel, TotalMinor: o.Total.Minor, Currency: o.Currency, PlacedAt: &o.PlacedAt,
				PaymentMethod: o.PaymentMethod}, now)
		})
	}
	return s.importOrder(ctx, tid, c, o)
}

// channelRemittedTax is the tax the channel collects and remits itself on an order (Amazon marketplace facilitator):
// recorded on the order link and the sales order's marketplace source, never booked as the merchant's.
func channelRemittedTax(o commerce.ExternalOrder) int64 {
	if !o.TaxRemittedByChannel {
		return 0
	}
	return max(o.ChannelRemittedTax.Minor, 0)
}

// markStatusSync records the outcome of a known order's status sync on its link: a failure is kept
// (status_sync_error) and the order is pulled again by retryOrderSyncs; a success clears it.
func (s *service) markStatusSync(ctx context.Context, tid uuid.UUID, link OrderLink, err error) {
	if err == nil && link.StatusSyncError == "" {
		return
	}
	now := s.now()
	ctx = context.WithoutCancel(ctx)
	_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if err == nil {
			return clearStatusSyncError(ctx, tx, link.ID, now)
		}
		e := apperr.From(err)
		msg := e.Message
		if e.Kind == apperr.KindInternal {
			msg = "internal error"
		}
		return setStatusSyncError(ctx, tx, link.ID, cleanText(e.Code+": "+msg, 480), now)
	})
}

func (s *service) recordOrderFailure(ctx context.Context, tid uuid.UUID, c Connection, o commerce.ExternalOrder, code, msg string) {
	now := s.now()
	_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		return upsertOrderLink(ctx, tx, tid, OrderLink{ConnectionID: c.ID, ExternalOrderID: cleanText(o.ExternalID, 150), ExternalNumber: cleanText(o.Number, 80),
			State: "failed", ExternalStatus: o.Status, PaymentStatus: o.PaymentStatus, PlatformCollected: o.PlatformCollected,
			FulfilledByChannel: o.FulfilledByChannel, TotalMinor: o.Total.Minor, Currency: o.Currency, ImportError: code + ": " + msg, PlacedAt: &o.PlacedAt,
			PaymentMethod: o.PaymentMethod, TaxMinor: o.Tax.Minor, FeeMinor: o.ChannelFee.Minor, ChannelRemittedTaxMinor: channelRemittedTax(o)}, now)
	})
}

// resolveLines maps channel lines to linked owletly products (by external variant id, then an exact SKU match,
// which also creates the link). Unlinked variants are recorded as unmatched links for the owner.
func (s *service) resolveLines(ctx context.Context, tid uuid.UUID, c Connection, o commerce.ExternalOrder) ([]contracts.ImportLine, []string, error) {
	cat, _ := ports.Get[contracts.Catalog](s.d.Ports)
	var out []contracts.ImportLine
	var missing []string
	now := s.now()
	for _, l := range o.Lines {
		var link Link
		var ok bool
		if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			var err error
			link, ok, err = linkByVariant(ctx, tx, c.ID, l.ExternalVariantID)
			return err
		}); err != nil {
			return nil, nil, err
		}
		if (!ok || link.Status != LinkLinked) && cat != nil && strings.TrimSpace(l.SKU) != "" {
			if p, err := cat.GetProductBySKU(ctx, tid, strings.TrimSpace(l.SKU)); err == nil && p.VariantCount == 0 {
				pid := p.ID
				price := l.UnitPrice.Minor
				if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
					nl, err := upsertLink(ctx, tx, tid, Link{ConnectionID: c.ID, ExternalListingID: l.ExternalListingID, ExternalVariantID: l.ExternalVariantID,
						ExternalSKU: l.SKU, ExternalTitle: l.Title, ExternalPriceMinor: &price, Currency: o.Currency, ProductID: &pid,
						Status: LinkLinked, MatchMethod: MatchSKU, PushDirty: true}, true, now)
					link, ok = nl, err == nil
					return err
				}); err != nil {
					return nil, nil, err
				}
			}
		}
		if !ok || link.Status != LinkLinked || link.ProductID == nil {
			missing = append(missing, l.ExternalVariantID)
			if !ok && l.ExternalVariantID != "" {
				price := l.UnitPrice.Minor
				_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
					_, err := upsertLink(ctx, tx, tid, Link{ConnectionID: c.ID, ExternalListingID: orDefault(l.ExternalListingID, l.ExternalVariantID),
						ExternalVariantID: l.ExternalVariantID, ExternalSKU: l.SKU, ExternalTitle: l.Title, ExternalPriceMinor: &price,
						Currency: o.Currency, Status: LinkUnmatched}, false, now)
					return err
				})
			}
			continue
		}
		out = append(out, contracts.ImportLine{ProductID: *link.ProductID, Qty: qty.Int(l.Quantity),
			UnitPrice: money.New(l.UnitPrice.Minor, o.Currency), Discount: money.New(l.Discount.Minor, o.Currency),
			WarehouseID: c.Settings.WarehouseID, Note: cleanText(l.Title, 200),
			ChannelHeld: link.ChannelHeld}) // P2l: FBA / FBD lines ship from the channel's stock, never the merchant's
	}
	return out, missing, nil
}

func (s *service) importOrder(ctx context.Context, tid uuid.UUID, c Connection, o commerce.ExternalOrder) (bool, error) {
	orders, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil {
		return false, err
	}
	lines, missing, err := s.resolveLines(ctx, tid, c, o)
	if err != nil {
		return false, err
	}
	if len(missing) > 0 {
		msg := "listings not linked to Owletly products: " + strings.Join(missing, ", ")
		s.recordOrderFailure(ctx, tid, c, o, "unlinked_listing", cleanText(msg, 400))
		return false, apperr.Unprocessable("unlinked_listing", msg)
	}
	// PaymentMethod: how the buyer pays the channel (a Daraz COD order: "cod" — Daraz collects it; sales then owes the
	// merchant nothing from the buyer and shows what the channel owes, 2026-12-05)
	ref := contracts.MarketplaceRef{ConnectionID: c.ID, Platform: c.Platform, ExternalOrderID: o.ExternalID, ExternalNumber: o.Number,
		PlatformCollected: o.PlatformCollected, FulfilledByChannel: o.FulfilledByChannel, PaymentMethod: buyerMethod(o),
		NoticeVersion: cleanText(o.NoticeVersion, 32)} // what the buyer was shown of Owletly's fraud-check notice (D-1686)
	in := contracts.ImportOrderInput{Source: ref, Customer: contracts.Customer{Name: o.Customer.Name, Phone: o.Customer.Phone, Email: o.Customer.Email},
		ShippingAddress: toAddress(o.ShippingAddress), Lines: lines, Currency: o.Currency, DeliveryFee: money.New(o.Shipping.Minor, o.Currency),
		Discount: money.New(o.Discount.Minor, o.Currency), Notes: cleanText(o.Note, 500), PlacedAt: o.PlacedAt}
	switch {
	case o.TaxRemittedByChannel:
		// the channel collects and remits the tax itself (Amazon marketplace facilitator): the order is imported net of
		// it and untaxed; the amount is only recorded (2026-12-05 review: it was booked as the merchant's VAT output)
		in.TaxRemittedByChannel = true
		in.Source.ChannelRemittedTaxMinor = channelRemittedTax(o)
	case o.Tax.Minor > 0: // the channel's own tax, kept as charged (sales tax lines; the order total equals the channel's)
		in.Tax, in.TaxInclusive = money.New(o.Tax.Minor, o.Currency), o.TaxInclusive()
	}
	if o.Customer.Masked {
		in.Customer = contracts.Customer{Name: cleanText(o.Customer.Name, 120)}
	}
	paid := channelPaid(o)
	pref := paymentRef(c, o.ExternalID)
	if paid {
		in.Payment = &contracts.OrderPayment{DedupeKey: paymentKey(pref), Kind: contracts.OrderPaymentPrepaid,
			Method: c.Platform, Reference: pref, Amount: money.New(o.Total.Minor, o.Currency), ReceivedAt: o.UpdatedAt}
	}
	res, err := orders.ImportOrder(ctx, tid, in)
	if err != nil {
		s.recordOrderFailure(ctx, tid, c, o, apperr.From(err).Code, apperr.From(err).Message)
		return false, err
	}
	now := s.now()
	oid := res.Order.ID
	link := OrderLink{ConnectionID: c.ID, ExternalOrderID: o.ExternalID, ExternalNumber: o.Number, OrderID: &oid, State: "imported",
		ExternalStatus: o.Status, PaymentStatus: o.PaymentStatus, PlatformCollected: o.PlatformCollected, FulfilledByChannel: o.FulfilledByChannel,
		TotalMinor: res.Order.Totals.Total.Minor, Currency: res.Order.Currency, PlacedAt: &o.PlacedAt, PaymentMethod: o.PaymentMethod,
		TaxMinor: res.Order.Totals.Tax.Minor, FeeMinor: o.ChannelFee.Minor, PaymentRef: pref, ChannelRemittedTaxMinor: channelRemittedTax(o)}
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		if err := upsertOrderLink(ctx, tx, tid, link, now); err != nil {
			return err
		}
		// a payout posted before this order imported (a failed import fixed later) already paid it out
		if err := settleFromPostedPayouts(ctx, tx, c.ID, o.ExternalID, now); err != nil {
			return err
		}
		if !res.Created {
			return nil
		}
		return s.publish(ctx, tx, tid, contracts.EventConnectOrderImport, oid.String(), contracts.OrderImportedEvent{ConnectionID: c.ID,
			Platform: c.Platform, OrderID: oid, OrderNumber: res.Order.Number, ExternalOrderID: o.ExternalID, ExternalNumber: o.Number,
			TotalMinor: res.Order.Totals.Total.Minor, Currency: res.Order.Currency, PlatformCollected: o.PlatformCollected,
			FulfilledByChannel: o.FulfilledByChannel, Oversold: res.Oversold})
	}); err != nil {
		return false, err
	}
	if res.Created { // P2l: the channel's own count of the stock it holds goes down with the order
		if err := s.takeChannelStock(ctx, tid, c, o); err != nil {
			s.d.Log.Warn("connect: channel-held stock not lowered", "connection", c.ID, "code", apperr.From(err).Code)
		}
	}
	if paid {
		s.recordBooksPayment(ctx, tid, c, o, oid, pref, o.Total.Minor)
		s.bookOrderFee(ctx, tid, c, o)
	}
	// imported already partly refunded (or reduced) on the channel: the order and its money go down with it
	if err := s.applyChannelReduction(ctx, tid, c, o); err != nil {
		s.d.Log.Warn("connect: channel reduction not applied yet (retried by the status sync)", "connection", c.ID, "code", apperr.From(err).Code)
	}
	for _, pid := range res.Oversold {
		if err := s.oversellGuard(ctx, tid, pid, &c.ID, &oid, "import",
			fmt.Sprintf("%s order %s could not be reserved: not enough stock", c.Platform, orDefault(o.Number, o.ExternalID))); err != nil {
			s.d.Log.Error("connect: oversell guard failed", "connection", c.ID, "err", err)
		}
		// P2g (NEW-10): who keeps the last unit, and the losing order's cancellation (lastunit.go)
		if err := s.contestLastUnit(ctx, tid, c, o, oid, pid); err != nil {
			s.d.Log.Error("connect: last-unit decision failed", "connection", c.ID, "code", apperr.From(err).Code)
		}
	}
	// the channel's state may already be ahead of "ready" (a re-import after a failure)
	if res.Created && o.Status != commerce.OrderPaid && o.Status != commerce.OrderPending && o.Status != commerce.OrderProcessing {
		var nl OrderLink
		_ = s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			nl, _, err = orderLinkByExternal(ctx, tx, c.ID, o.ExternalID, false)
			return err
		})
		nl.ExternalStatus = ""
		_ = s.syncOrderStatus(ctx, tid, c, nl, o)
	}
	return res.Created, nil
}

// buyerMethod is how the buyer pays the channel, normalised: cash on delivery is "cod" whatever the channel calls it
// (Shopify "Cash on Delivery (COD)", WooCommerce "cod", Daraz COD orders with payment_status cod).
func buyerMethod(o commerce.ExternalOrder) string {
	m := strings.ToLower(strings.TrimSpace(o.PaymentMethod))
	if o.PaymentStatus == commerce.PaymentCOD || m == "cod" || strings.Contains(m, "cash on delivery") || strings.Contains(m, "cash_on_delivery") {
		return "cod"
	}
	return cleanText(m, 40)
}

// paymentRef is the reference of the money a channel collected for an order (books payment reference):
// "<platform>:<connection tag>:<external order id>". The connection tag (12 hex digits of the connection id's
// SHA-256) keeps two shops of one platform apart: WooCommerce order ids are per-site counters, so two stores in one
// workspace both have an order #1500 (2026-12-05 review: the second store's money matched the first one's payment).
// Order links imported before run 5 keep the reference they were booked under (OrderLink.PaymentRef, legacy
// "<platform>:<external order id>").
func paymentRef(c Connection, ext string) string {
	return c.Platform + ":" + digestHex([]byte(c.ID.String()))[:12] + ":" + ext
}

// linkPaymentRef is the reference an order link's money is booked under.
func linkPaymentRef(c Connection, l OrderLink) string {
	if l.PaymentRef != "" {
		return l.PaymentRef
	}
	return paymentRef(c, l.ExternalOrderID)
}

// paymentKey is the sales dedupe key of that money: the key sales derives from books' echo
// (books.payment.recorded → "<method>:<external_ref>"), so recording it from both sides counts it once.
func paymentKey(ref string) string {
	return contracts.PayPlatform + ":" + ref
}

func toAddress(a commerce.Address) contracts.Address {
	if cc := strings.ToUpper(cleanText(a.Country, 2)); cc != "" && cc != "BD" {
		// an order from outside Bangladesh keeps the international address as the channel gave it (BUG-0490): its
		// own second line, city and state / region, never a Bangladeshi district or division
		return contracts.Address{Line1: cleanText(a.Line1, 300), Line2: cleanText(a.Line2, 300), Area: cleanText(a.Area, 120),
			City: cleanText(orDefault(a.City, a.District), 120), Region: cleanText(a.Region, 80), PostCode: cleanText(a.PostCode, 20), Country: cc}
	}
	district := orDefault(a.District, a.City)
	line := strings.TrimSpace(strings.Join(nonEmpty(a.Line1, a.Line2), ", "))
	return contracts.Address{Line1: cleanText(line, 300), Area: cleanText(orDefault(a.Area, a.City), 120), District: cleanText(district, 80),
		Division: cleanText(a.Region, 80), PostCode: cleanText(a.PostCode, 20), Country: strings.ToUpper(cleanText(a.Country, 2))}
}

func nonEmpty(xs ...string) []string {
	var out []string
	for _, x := range xs {
		if strings.TrimSpace(x) != "" {
			out = append(out, strings.TrimSpace(x))
		}
	}
	return out
}

// recordBooksPayment books the channel-collected money: Dr the connection's clearing account / Cr customer advances
// (applied to the invoice when it is issued). Idempotent by reference; failures are retried by the next sync.
func (s *service) recordBooksPayment(ctx context.Context, tid uuid.UUID, c Connection, o commerce.ExternalOrder, orderID uuid.UUID, ref string, amount int64) {
	inv, err := ports.Get[contracts.Invoicing](s.d.Ports)
	if err != nil {
		return
	}
	code := c.ClearingAccountCode
	if code == "" {
		if code, err = s.ensureClearing(ctx, tid, c); err != nil {
			s.d.Log.Warn("connect: clearing account unavailable; payment not booked yet", "connection", c.ID, "code", apperr.From(err).Code)
			return
		}
		_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE connect.connections SET clearing_account_code=$2 WHERE id=$1`, c.ID, code)
			return err
		})
	}
	_, err = inv.RecordPayment(ctx, tid, contracts.PaymentInput{OrderID: &orderID, Amount: money.New(amount, o.Currency),
		Method: contracts.PayPlatform, Reference: ref, ReceivedAt: orTime(o.UpdatedAt, s.now()),
		Memo: "Collected by " + c.Platform + " for order " + orDefault(o.Number, o.ExternalID), AccountCode: code})
	if err != nil {
		s.d.Log.Warn("connect: books payment not recorded", "connection", c.ID, "code", apperr.From(err).Code)
		return
	}
	_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		l, ok, err := orderLinkByExternal(ctx, tx, c.ID, o.ExternalID, true)
		if err != nil || !ok {
			return err
		}
		return setOrderLinkPayment(ctx, tx, l.ID, s.now())
	})
}

func orTime(t, d time.Time) time.Time {
	if t.IsZero() {
		return d
	}
	return t
}

// statusPath is the owletly walk for a channel status (each step a valid transition from the previous one).
func statusPath(ext string) []contracts.OrderStatus {
	switch ext {
	case commerce.OrderShipped:
		return []contracts.OrderStatus{contracts.StatusDispatched}
	case commerce.OrderDelivered:
		return []contracts.OrderStatus{contracts.StatusDispatched, contracts.StatusDelivered}
	case commerce.OrderReturned:
		return []contracts.OrderStatus{contracts.StatusDispatched, contracts.StatusReturned}
	}
	return nil
}

// syncOrderStatus applies a channel order's payment and status changes to its owletly order.
func (s *service) syncOrderStatus(ctx context.Context, tid uuid.UUID, c Connection, link OrderLink, o commerce.ExternalOrder) error {
	orders, err := ports.Get[contracts.Orders](s.d.Ports)
	if err != nil || link.OrderID == nil {
		return err
	}
	oid := *link.OrderID
	pref := linkPaymentRef(c, link)
	// 1. money first: a channel that collected never leaves a cash-on-delivery due behind (sales.platformCollected).
	// The amount is the order as imported less what connect already took off it (applyChannelReduction): a channel
	// that lowers an order (Daraz cancelled items) reports the lowered total, which the reduction accounts for.
	if channelPaid(o) && !link.PaymentRecorded {
		amount := o.Total.Minor
		if link.TotalMinor > 0 {
			amount = link.TotalMinor - link.ReducedMinor
		}
		if _, err := orders.RecordPayment(ctx, tid, oid, contracts.OrderPayment{DedupeKey: paymentKey(pref),
			Kind: contracts.OrderPaymentPrepaid, Method: c.Platform, Reference: pref,
			Amount: money.New(amount, o.Currency), ReceivedAt: orTime(o.UpdatedAt, s.now())}); err != nil &&
			!apperr.HasCode(err, "currency_mismatch") {
			return err
		}
		if link.PaymentRef == "" {
			_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return setOrderLinkPaymentRef(ctx, tx, link.ID, pref, s.now()) })
		}
		s.recordBooksPayment(ctx, tid, c, o, oid, pref, amount)
	}
	if channelPaid(o) && o.ChannelFee.Minor > 0 && link.FeeEntryID == nil {
		s.bookOrderFee(ctx, tid, c, o)
	}
	// 1b. the channel lowered the order after import (items it cancelled, a partial refund): the order (or its
	// invoice) and the recorded money go down with it, before any dispatch commits the cancelled items' stock. An
	// invoice the dispatch has not issued yet does not hold the status back: the sync is retried until it is credited.
	rerr := s.applyChannelReduction(ctx, tid, c, o)
	if rerr != nil && !apperr.HasCode(rerr, "order_not_invoiced") {
		return rerr
	}
	// 2. status
	cur, err := orders.GetOrder(ctx, tid, oid)
	if err != nil {
		return err
	}
	switch o.Status {
	case commerce.OrderCancelled, commerce.OrderRefunded:
		switch {
		case cur.Status.PreDispatch():
			if _, err := orders.Transition(ctx, tid, oid, contracts.StatusCancelled, "cancelled on "+c.Platform); err != nil {
				return err
			}
		case cur.Status == contracts.StatusDispatched:
			if _, err := orders.Transition(ctx, tid, oid, contracts.StatusReturned, "refunded on "+c.Platform); err != nil {
				return err
			}
		}
	default:
		// the channel ships its own orders; a shipment owletly booked is already dispatched here
		if !o.FulfilledByChannel && o.Status == commerce.OrderShipped {
			break
		}
		for _, to := range statusPath(o.Status) {
			if cur.Status == to || cur.Status.Terminal() {
				continue
			}
			if !contracts.CanTransition(cur.Status, to) {
				continue
			}
			if to == contracts.StatusDispatched {
				for _, f := range o.Fulfillments {
					if f.TrackingNumber != "" {
						_ = orders.AttachTracking(ctx, tid, oid, cleanText(orDefault(f.Carrier, c.Platform), 60), cleanText(f.TrackingNumber, 120))
						break
					}
				}
			}
			next, err := orders.Transition(ctx, tid, oid, to, string(o.Status)+" on "+c.Platform)
			if err != nil {
				return err
			}
			cur = next
		}
	}
	// 3. the channel paid the buyer back (cancelled, refunded, returned or failed delivery, before or after a payout):
	// the recorded channel payment is refunded out of the clearing account (2026-12-05 review: a Daraz order
	// returned with its money refunded left the whole total as refund due and a customer advance)
	if o.PlatformCollected && o.PaymentStatus == commerce.PaymentRefunded {
		if err := s.refundChannelMoney(ctx, tid, c, o); err != nil {
			return err
		}
	}
	now := s.now()
	if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		// closed_at: when the channel order reached a final status (the marketplace retention counts from it)
		_, err := tx.Exec(ctx, `UPDATE connect.order_links SET external_status=$2, payment_status=$3, last_synced_at=$4, updated_at=$4,
			closed_at=CASE WHEN $2 IN ('delivered','cancelled','returned','refunded') THEN coalesce(closed_at, $4) END
			WHERE id=$1`, link.ID, o.Status, o.PaymentStatus, now)
		return err
	}); err != nil {
		return err
	}
	return rerr // a credit still waiting for the invoice: recorded as the link's status_sync_error and retried
}

// RetryImports re-pulls the channel orders whose import failed (after the owner linked the listings).
func (s *service) RetryImports(ctx context.Context, tid, connID uuid.UUID) (int, error) {
	c, err := s.connFor(ctx, tid, connID)
	if err != nil {
		return 0, err
	}
	if err := s.gate(ctx, tid, c, commerce.CapOrdersRead, c.Settings.Sync.Orders); err != nil {
		return 0, err
	}
	var failed []OrderLink
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		failed, err = listOrderLinks(ctx, tx, &c.ID, "failed", 100)
		return err
	}); err != nil {
		return 0, err
	}
	if len(failed) == 0 {
		return 0, nil
	}
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, l := range failed {
		o, err := p.GetOrder(ctx, l.ExternalOrderID)
		if err != nil {
			continue
		}
		if created, err := s.applyExternalOrder(ctx, tid, c, o); err == nil && created {
			n++
		}
	}
	return n, nil
}

// --- inventory ----------------------------------------------------------------------------------------------------

// schedulePush enqueues a debounced inventory push for a connection: one job per debounce bucket, so a change that
// arrives while a push runs lands in the next bucket's job (never lost).
func (s *service) schedulePush(ctx context.Context, tx pgx.Tx, tid, connID uuid.UUID, debounce time.Duration) error {
	now := s.now()
	runAt := now
	bucket := now.Unix()
	if debounce > 0 {
		b := now.UnixNano() / int64(debounce)
		bucket = b
		runAt = time.Unix(0, (b+1)*int64(debounce)).UTC()
	}
	return s.enqueue(ctx, tx, tid, JobPushInventory, connJob{ConnectionID: connID, Trigger: TriggerEvent, Bucket: bucket},
		fmt.Sprintf("connect:push:%s:%d", connID, bucket), runAt)
}

// ProductsChanged marks every linked listing of the products dirty and schedules the pushes.
func (s *service) ProductsChanged(ctx context.Context, tid uuid.UUID, productIDs []uuid.UUID) error {
	if len(productIDs) == 0 {
		return nil
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	pids := uniqueIDs(productIDs)
	debounce := cfg.debounce()
	if debounce > 0 && s.lastUnitsReached(ctx, tid, pids) {
		debounce = 0 // P2g: sold out (or down to the safety buffer) — every channel at once, in this one transaction
	}
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		conns, err := markDirtyProducts(ctx, tx, pids, s.now())
		if err != nil {
			return err
		}
		for _, cid := range conns {
			if err := s.schedulePush(ctx, tx, tid, cid, debounce); err != nil {
				return err
			}
		}
		return nil
	})
}

// PushInventory pushes dirty links (all linked listings when all is set) of a connection.
func (s *service) PushInventory(ctx context.Context, tid, connID uuid.UUID, trigger string, all bool) error {
	c, err := s.connFor(ctx, tid, connID)
	if err != nil {
		return err
	}
	if err := s.gate(ctx, tid, c, commerce.CapInventoryWrite, c.Settings.Sync.Inventory); err != nil {
		return err
	}
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	if all {
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			_, err := markDirtyConnection(ctx, tx, c.ID, s.now())
			return err
		}); err != nil {
			return err
		}
	}
	var links []Link
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		links, err = dirtyLinks(ctx, tx, c.ID, cfg.MaxPushPerMinute)
		return err
	}); err != nil {
		return err
	}
	if len(links) == 0 {
		return nil
	}
	inv, err := ports.Get[contracts.Inventory](s.d.Ports)
	if err != nil {
		return err
	}
	r := s.startRun(tid, c, RunInventory, trigger)
	pids := make([]uuid.UUID, 0, len(links))
	for _, l := range links {
		pids = append(pids, *l.ProductID)
	}
	type target struct {
		link Link
		loc  string
		qty  int64
	}
	var targets []target
	// P2g (NEW-10): a slower channel never gets a product's last units — its safety buffer is withheld from it
	safety := map[uuid.UUID]int64{}
	if c.withholdsSafetyBuffer() {
		if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			var err error
			safety, err = safetyBuffers(ctx, tx, pids)
			return err
		}); err != nil {
			return s.finish(ctx, r, err, nil)
		}
	}
	buffer := func(l Link) qty.Qty { return s.bufferOf(l, c).Add(qty.Int(safety[*l.ProductID])) }
	if len(c.Settings.LocationMap) == 0 {
		avail, err := inv.AvailableMany(ctx, tid, pids, c.Settings.WarehouseID)
		if err != nil {
			return s.finish(ctx, r, err, nil)
		}
		for _, l := range links { // the default location (DefaultLocationID, else the channel's primary one)
			targets = append(targets, target{link: l, loc: c.Settings.DefaultLocationID, qty: pushQty(avail[*l.ProductID], buffer(l), l.MaxQty, l.Paused)})
		}
	} else {
		locs := make([]string, 0, len(c.Settings.LocationMap))
		for k := range c.Settings.LocationMap {
			locs = append(locs, k)
		}
		sort.Strings(locs)
		shown := map[uuid.UUID]map[uuid.UUID]qty.Qty{} // warehouse → product → available, for the default location
		for _, loc := range locs {
			wh := c.Settings.LocationMap[loc]
			avail, err := inv.AvailableMany(ctx, tid, pids, &wh)
			if err != nil {
				return s.finish(ctx, r, err, nil)
			}
			shown[wh] = avail
			for _, l := range links {
				targets = append(targets, target{link: l, loc: loc, qty: pushQty(avail[*l.ProductID], buffer(l), l.MaxQty, l.Paused)})
			}
		}
		// NEW-37 (D-1118, CF-19): one explicit default location also gets stock — the warehouses no mapped location
		// shows (the default warehouse when set), never a quantity another location already shows
		if def := c.Settings.DefaultLocationID; def != "" {
			if _, mapped := c.Settings.LocationMap[def]; !mapped {
				avail, err := inv.AvailableMany(ctx, tid, pids, c.Settings.WarehouseID)
				if err != nil {
					return s.finish(ctx, r, err, nil)
				}
				for _, l := range links {
					a := avail[*l.ProductID]
					if c.Settings.WarehouseID == nil { // every warehouse: minus what the mapped locations show
						for _, m := range shown {
							a = a.Sub(m[*l.ProductID])
						}
					}
					targets = append(targets, target{link: l, loc: def, qty: pushQty(a, buffer(l), l.MaxQty, l.Paused)})
				}
			}
		}
	}
	if !all && len(c.Settings.LocationMap) == 0 {
		// event-driven push: a quantity the channel already shows (e.g. a reservation committed at dispatch moves
		// on-hand and reserved together) is not sent again. The reconcile (all) always re-sends.
		kept := targets[:0]
		for _, t := range targets {
			l := t.link
			if l.LastPushedQty != nil && l.LastPushError == "" && *l.LastPushedQty == qty.Int(t.qty) {
				if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
					return linkPushed(ctx, tx, l.ID, qty.Int(t.qty), l.UpdatedAt, s.now())
				}); err != nil {
					return err
				}
				continue
			}
			kept = append(kept, t)
		}
		targets = kept
		if len(targets) == 0 {
			s.pushAgainIfDirty(ctx, tid, c, links, cfg)
			return nil
		}
	}
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return s.finish(ctx, r, err, nil)
	}
	ups := make([]commerce.InventoryUpdate, len(targets))
	for i, t := range targets {
		ups[i] = commerce.InventoryUpdate{ExternalVariantID: t.link.ExternalVariantID, InventoryItemID: t.link.InventoryItemID, LocationID: t.loc, Available: t.qty}
	}
	res, err := p.SetInventory(ctx, ups)
	if err != nil {
		if commerce.IsRetryable(err) { // the links stay dirty: the retried job pushes them
			return s.finish(ctx, r, err, nil)
		}
		res = make([]commerce.InventoryResult, len(ups))
		for i := range ups {
			res[i] = commerce.InventoryResult{ExternalVariantID: ups[i].ExternalVariantID, Error: apperr.From(err).Message, Permanent: true}
		}
	}
	byVariant := map[string]commerce.InventoryResult{}
	for _, x := range res {
		if prev, seen := byVariant[x.ExternalVariantID]; !seen || prev.Error == "" {
			byVariant[x.ExternalVariantID] = x
		}
	}
	now := s.now()
	var failed []Link
	pushed := map[uuid.UUID]int64{}
	for _, t := range targets {
		pushed[t.link.ID] += t.qty
	}
	done := map[uuid.UUID]bool{}
	for _, t := range targets {
		if done[t.link.ID] {
			continue
		}
		done[t.link.ID] = true
		x, ok := byVariant[t.link.ExternalVariantID]
		if !ok {
			x = commerce.InventoryResult{Error: "no result from the channel"}
		}
		if x.ChannelHeld && x.Error == "" { // the channel holds this stock (FBA): mark the link, never push to it again
			r.ItemsOK++
			held := true
			if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
				return setLinkMeta(ctx, tx, t.link.ID, linkMeta{ChannelHeld: &held}, now)
			}); err != nil {
				return s.finish(ctx, r, err, nil)
			}
			continue
		}
		if x.Error == "" {
			r.ItemsOK++
			q := qty.Int(pushed[t.link.ID])
			if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return linkPushed(ctx, tx, t.link.ID, q, t.link.UpdatedAt, now) }); err != nil {
				return s.finish(ctx, r, err, nil)
			}
			continue
		}
		code := "push_failed"
		if x.Permanent {
			code = "push_refused"
		}
		r.itemFailed(t.link.ExternalVariantID, apperr.Unprocessable(code, x.Error))
		var n int
		if err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			var err error
			n, err = linkPushFailed(ctx, tx, t.link.ID, x.Error, x.Permanent, now)
			return err
		}); err != nil {
			return s.finish(ctx, r, err, nil)
		}
		if (x.Permanent || n >= cfg.PushFailuresBeforeGuard) && !t.link.Paused {
			l := t.link
			l.LastPushError = x.Error
			if x.Permanent {
				l.PausedReason = "push_failed"
			} else {
				l.PausedReason = "push"
			}
			failed = append(failed, l)
		}
	}
	// a push the channel refuses (for good, or again and again) pauses THAT listing and alerts the owner; only an
	// oversell at import pauses the product on every channel
	for _, l := range failed {
		if err := s.pauseFailedLink(ctx, tid, c, l, fmt.Sprintf("stock could not be pushed to %s listing %s: %s", c.Platform, l.ExternalVariantID, l.LastPushError)); err != nil {
			s.d.Log.Error("connect: pausing a failed listing failed", "connection", c.ID, "err", err)
		}
	}
	ferr := s.finish(ctx, r, nil, map[string]any{"pushed": r.ItemsOK, "failed": r.ItemsFailed})
	// more dirty links than one batch: continue in a minute (max_push_per_minute)
	if len(links) >= cfg.MaxPushPerMinute {
		_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
			return s.enqueue(ctx, tx, tid, JobPushInventory, connJob{ConnectionID: c.ID, Trigger: TriggerSchedule},
				fmt.Sprintf("connect:push:%s:next:%d", c.ID, now.Unix()/60), now.Add(time.Minute))
		})
	} else {
		s.pushAgainIfDirty(ctx, tid, c, links, cfg)
	}
	return ferr
}

// pushAgainIfDirty queues another push when a link of this batch was marked dirty again while the batch ran (a
// reservation, a release or the oversell guard landed after its quantity was read): linkPushed kept it dirty, and
// the push its change scheduled may have been folded into this very job (same debounce bucket, deduped while
// running). Without it the channel kept a stale, higher quantity until the reconcile (BUG found by E2E TestConnect).
func (s *service) pushAgainIfDirty(ctx context.Context, tid uuid.UUID, c Connection, links []Link, cfg Settings) {
	if len(links) == 0 {
		return
	}
	ids := make([]uuid.UUID, len(links))
	for i, l := range links {
		ids[i] = l.ID
	}
	_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var again bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM connect.listing_links WHERE id = ANY($1) AND push_dirty
			AND status = 'linked' AND NOT channel_held)`, ids).Scan(&again); err != nil || !again {
			return err
		}
		now := s.now()
		return s.enqueue(ctx, tx, tid, JobPushInventory, connJob{ConnectionID: c.ID, Trigger: TriggerEvent},
			fmt.Sprintf("connect:push:%s:again:%d", c.ID, now.UnixNano()), now.Add(cfg.debounce()))
	})
}

func (s *service) bufferOf(l Link, c Connection) qty.Qty {
	if l.BufferQty != nil {
		return *l.BufferQty
	}
	return qty.Int(c.Settings.DefaultBuffer)
}

// pauseFailedLink pauses one listing the channel keeps refusing (push 0 is not sent: the channel refuses the
// listing) and opens an alert for the owner (source push_failed for a permanent refusal, push for repeated
// failures). The product's other listings keep selling.
func (s *service) pauseFailedLink(ctx context.Context, tid uuid.UUID, c Connection, l Link, detail string) error {
	now := s.now()
	source := l.PausedReason
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		cur, err := getLink(ctx, tx, l.ID)
		if err != nil {
			return err
		}
		if cur.Paused {
			return nil
		}
		cur.Paused, cur.PausedReason, cur.PausedAt, cur.PushDirty = true, source, &now, false
		if err := updateLink(ctx, tx, &cur, now); err != nil {
			return err
		}
		ev := contracts.ListingEvent{LinkID: cur.ID, ConnectionID: c.ID, Platform: c.Platform, ProductID: cur.ProductID,
			ExternalListingID: cur.ExternalListingID, ExternalVariantID: cur.ExternalVariantID, Reason: source}
		if err := s.publish(ctx, tx, tid, contracts.EventConnectListingPause, cur.ID.String(), ev); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, tid, contracts.EventConnectPushFailed, cur.ID.String(), ev); err != nil {
			return err
		}
		lid := cur.ID
		pid := uuid.Nil
		if cur.ProductID != nil {
			pid = *cur.ProductID
		}
		return insertAlert(ctx, tx, tid, Alert{ID: ids.New(), ProductID: pid, ConnectionID: &c.ID, LinkID: &lid, Source: source,
			Detail: cleanText(detail, 500), LinksPaused: 1, CreatedAt: now})
	})
}

// oversellGuard pauses the product's listings on every channel (auto_pause_on_oversell) and alerts the owner.
func (s *service) oversellGuard(ctx context.Context, tid, productID uuid.UUID, connID, orderID *uuid.UUID, source, detail string) error {
	cfg, err := s.settings(ctx, tid)
	if err != nil {
		return err
	}
	now := s.now()
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		links, err := linksForProducts(ctx, tx, []uuid.UUID{productID})
		if err != nil {
			return err
		}
		conns := map[uuid.UUID]Connection{}
		paused := 0
		for i := range links {
			l := &links[i]
			c, ok := conns[l.ConnectionID]
			if !ok {
				if c, err = getConn(ctx, tx, l.ConnectionID, false); err != nil {
					return err
				}
				conns[c.ID] = c
			}
			auto := cfg.AutoPauseOnOversell
			if c.Settings.AutoPauseOnOversell != nil {
				auto = *c.Settings.AutoPauseOnOversell
			}
			if !auto || l.Paused || c.Status == StatusDisconnected {
				continue
			}
			l.Paused, l.PausedReason, l.PausedAt, l.PushDirty = true, "oversell", &now, true
			if err := updateLink(ctx, tx, l, now); err != nil {
				return err
			}
			paused++
			pid := productID
			if err := s.publish(ctx, tx, tid, contracts.EventConnectListingPause, l.ID.String(), contracts.ListingEvent{LinkID: l.ID,
				ConnectionID: l.ConnectionID, Platform: c.Platform, ProductID: &pid, ExternalListingID: l.ExternalListingID,
				ExternalVariantID: l.ExternalVariantID, Reason: "oversell"}); err != nil {
				return err
			}
		}
		for cid, c := range conns {
			if c.Status == StatusActive {
				if err := s.schedulePush(ctx, tx, tid, cid, 0); err != nil { // paused → 0 now, no debounce
					return err
				}
			}
		}
		a := Alert{ID: ids.New(), ProductID: productID, ConnectionID: connID, OrderID: orderID, Source: source, Detail: detail,
			LinksPaused: paused, CreatedAt: now}
		if err := insertAlert(ctx, tx, tid, a); err != nil {
			return err
		}
		return s.publish(ctx, tx, tid, contracts.EventConnectOversell, a.ID.String(), contracts.OversellEvent{AlertID: a.ID,
			ProductID: productID, ConnectionID: connID, OrderID: orderID, Source: source, LinksPaused: paused, Detail: cleanText(detail, 300)})
	})
}

// --- catalog ------------------------------------------------------------------------------------------------------

// PullCatalog reads the channel's listings and links them: SKU, then barcode, then a proposed title match.
func (s *service) PullCatalog(ctx context.Context, tid, connID uuid.UUID, trigger string) error {
	c, err := s.connFor(ctx, tid, connID)
	if err != nil {
		return err
	}
	if err := s.gate(ctx, tid, c, commerce.CapCatalogRead, c.Settings.Sync.Catalog); err != nil {
		return err
	}
	r := s.startRun(tid, c, RunCatalogPull, trigger)
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return s.finish(ctx, r, err, nil)
	}
	cat, _ := ports.Get[contracts.Catalog](s.d.Ports)
	counts := map[string]int{}
	cursor := commerce.Cursor("")
	for page := 0; page < 20; page++ {
		pg, err := p.ListListings(ctx, commerce.ListingQuery{Cursor: cursor, Limit: 100})
		if err != nil {
			return s.finish(ctx, r, err, map[string]any{"links": counts})
		}
		for _, l := range pg.Items {
			for _, v := range l.Variants {
				status, err := s.linkVariant(ctx, tid, c, cat, l, v)
				if err != nil {
					r.itemFailed(v.ExternalID, err)
					continue
				}
				r.ItemsOK++
				counts[status]++
			}
		}
		if !pg.HasMore || pg.Next == cursor {
			break
		}
		cursor = pg.Next
	}
	if counts[LinkLinked] > 0 {
		_ = s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error { return s.schedulePush(ctx, tx, tid, c.ID, 0) })
	}
	return s.finish(ctx, r, nil, map[string]any{"links": counts})
}

// linkVariant records one channel variant and matches it when it is not linked yet.
func (s *service) linkVariant(ctx context.Context, tid uuid.UUID, c Connection, cat contracts.Catalog, l commerce.Listing, v commerce.Variant) (string, error) {
	now := s.now()
	price := v.Price.Minor
	base := Link{ConnectionID: c.ID, ExternalListingID: l.ExternalID, ExternalVariantID: v.ExternalID, InventoryItemID: v.InventoryItemID,
		ExternalSKU: cleanText(v.SKU, 120), ExternalBarcode: cleanText(v.Barcode, 64), ExternalTitle: cleanText(strings.TrimSpace(l.Title+" "+variantTitle(v)), 300),
		ExternalPriceMinor: &price, Currency: strings.ToUpper(v.Price.Currency), ChannelStatus: l.Status, Status: LinkUnmatched}
	var existing Link
	var ok bool
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		existing, ok, err = linkByVariant(ctx, tx, c.ID, v.ExternalID)
		return err
	}); err != nil {
		return "", err
	}
	setLink := !ok || existing.Status == LinkUnmatched
	if setLink && cat != nil {
		switch {
		case base.ExternalSKU != "":
			if p, err := cat.GetProductBySKU(ctx, tid, base.ExternalSKU); err == nil && p.VariantCount == 0 {
				base.ProductID, base.Status, base.MatchMethod, base.PushDirty = &p.ID, LinkLinked, MatchSKU, true
			}
		}
		if base.ProductID == nil && base.ExternalBarcode != "" {
			if p, err := cat.GetProductByCode(ctx, tid, base.ExternalBarcode); err == nil && p.VariantCount == 0 && p.Barcode == base.ExternalBarcode {
				base.ProductID, base.Status, base.MatchMethod, base.PushDirty = &p.ID, LinkLinked, MatchBarcode, true
			}
		}
		if base.ProductID == nil && c.Settings.CatalogSource == CatalogChannel && c.Settings.CreateMissingProducts && base.ExternalSKU != "" {
			imgs := []string{}
			for _, im := range l.Images {
				if strings.HasPrefix(im.URL, "https://") {
					imgs = append(imgs, im.URL)
				}
			}
			if p, err := cat.CreateProduct(ctx, tid, contracts.NewProduct{SKU: base.ExternalSKU, Name: cleanText(base.ExternalTitle, 200),
				Description: cleanText(l.Description, 2000), Barcode: base.ExternalBarcode, Images: imgs,
				BasePrice: priceIn(price, orDefault(base.Currency, c.Currency)), Attributes: v.Options}); err == nil {
				base.ProductID, base.Status, base.MatchMethod, base.PushDirty = &p.ID, LinkLinked, MatchCreated, true
			}
		}
		if base.ProductID == nil && base.ExternalTitle != "" {
			if ps, err := cat.SearchProducts(ctx, tid, l.Title, 1); err == nil && len(ps) == 1 && ps[0].VariantCount == 0 {
				base.ProductID, base.Status, base.MatchMethod = &ps[0].ID, LinkProposed, MatchTitle
			}
		}
	}
	meta := linkMeta{Issues: issuesFor(l, v.ExternalID)}
	prof, _ := commerce.ProfileOf(c.Platform)
	if v.ChannelHeld || prof.Has(commerce.CapInventoryRead) { // platforms that report channel stock set it both ways
		held := v.ChannelHeld
		meta.ChannelHeld = &held
	}
	if v.ChannelHeld && v.Available != nil { // P2l: the channel's own count of the stock it holds
		meta.ChannelQty = v.Available
	}
	var out Link
	err := s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		var err error
		if out, err = upsertLink(ctx, tx, tid, base, setLink, now); err != nil {
			return err
		}
		if err := setLinkMeta(ctx, tx, out.ID, meta, now); err != nil {
			return err
		}
		if setLink && out.Status == LinkLinked {
			return s.publish(ctx, tx, tid, contracts.EventConnectListingLink, out.ID.String(), contracts.ListingEvent{LinkID: out.ID,
				ConnectionID: c.ID, Platform: c.Platform, ProductID: out.ProductID, ExternalListingID: out.ExternalListingID,
				ExternalVariantID: out.ExternalVariantID, Reason: out.MatchMethod})
		}
		return nil
	})
	return out.Status, err
}

// issuesFor returns the listing's issues that concern one variant (or the whole listing); never nil.
func issuesFor(l commerce.Listing, variantID string) []commerce.ListingIssue {
	out := []commerce.ListingIssue{}
	for _, is := range l.Issues {
		if is.ExternalVariantID == "" || is.ExternalVariantID == variantID {
			out = append(out, is)
		}
	}
	return out
}

func variantTitle(v commerce.Variant) string {
	if v.Title == "" || strings.EqualFold(v.Title, "default") || strings.EqualFold(v.Title, "default title") {
		return ""
	}
	return "(" + v.Title + ")"
}

// Publish pushes owletly products (templates with their variants, or standalone products) to a channel and links
// the listings it returns (catalog_source owletly; catalog.write).
func (s *service) Publish(ctx context.Context, tid, connID uuid.UUID, productIDs []uuid.UUID, trigger string) (int, error) {
	c, err := s.connFor(ctx, tid, connID)
	if err != nil {
		if errors.Is(err, errSkip) {
			return 0, apperr.NotFound("connection", connID)
		}
		return 0, err
	}
	if err := s.gate(ctx, tid, c, commerce.CapCatalogWrite, c.Settings.Sync.Catalog); err != nil {
		if errors.Is(err, errSkip) {
			return 0, apperr.Unprocessable("publish_unavailable", "this connection cannot publish now (paused, switched off, catalog sync off or no catalog.write)")
		}
		return 0, err
	}
	if c.Settings.CatalogSource == CatalogChannel {
		return 0, apperr.Unprocessable("catalog_led_by_channel", "this connection's catalog is led by the channel (catalog_source channel)")
	}
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return 0, err
	}
	inv, _ := ports.Get[contracts.Inventory](s.d.Ports)
	r := s.startRun(tid, c, RunCatalogPush, trigger)
	p, err := s.provider(ctx, tid, c)
	if err != nil {
		return 0, s.finish(ctx, r, err, nil)
	}
	published := 0
	var lastErr error
	for _, pid := range uniqueIDs(productIDs) {
		if err := s.publishOne(ctx, tid, c, p, cat, inv, pid); err != nil {
			r.itemFailed(pid.String(), err)
			lastErr = err
			if commerce.IsRetryable(err) {
				return published, s.finish(ctx, r, err, nil)
			}
			continue
		}
		r.ItemsOK++
		published++
	}
	if err := s.finish(ctx, r, nil, map[string]any{"published": published}); err != nil {
		return published, err
	}
	if published == 0 && lastErr != nil {
		return 0, lastErr
	}
	return published, nil
}

func (s *service) publishOne(ctx context.Context, tid uuid.UUID, c Connection, p commerce.Provider, cat contracts.Catalog, inv contracts.Inventory, pid uuid.UUID) error {
	prod, err := cat.GetProduct(ctx, tid, pid)
	if err != nil {
		return err
	}
	if prod.ParentID != nil { // a variant: publish its template
		if prod, err = cat.GetProduct(ctx, tid, *prod.ParentID); err != nil {
			return err
		}
	}
	vars := []contracts.Product{prod}
	if prod.VariantCount > 0 {
		if vars, err = cat.ListVariants(ctx, tid, prod.ID); err != nil {
			return err
		}
	}
	if len(vars) == 0 {
		return apperr.Unprocessable("nothing_to_publish", prod.SKU+" has no active variant")
	}
	ids := make([]uuid.UUID, len(vars))
	for i, v := range vars {
		ids[i] = v.ID
	}
	var avail map[uuid.UUID]qty.Qty
	if inv != nil {
		avail, _ = inv.AvailableMany(ctx, tid, ids, c.Settings.WarehouseID)
	}
	existing := map[uuid.UUID]Link{}
	listingID := ""
	if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
		ls, err := linksForProducts(ctx, tx, ids)
		for _, l := range ls {
			if l.ConnectionID == c.ID {
				existing[*l.ProductID] = l
				listingID = l.ExternalListingID
			}
		}
		return err
	}); err != nil {
		return err
	}
	in := commerce.ListingInput{ExternalID: listingID, Ref: prod.ID.String(), Title: prod.Name, Description: prod.Description}
	cl, err := s.channelListing(ctx, tid, c.ID, prod.ID)
	if err != nil {
		return err
	}
	in.Category, in.Attributes = cl.Category, cl.Attributes
	for _, im := range prod.Images {
		if strings.HasPrefix(im, "https://") {
			in.Images = append(in.Images, commerce.Image{URL: im})
		}
	}
	for _, v := range vars {
		q, err := cat.QuotePrice(ctx, tid, v.ID, s.now())
		price := v.BasePrice
		if err == nil {
			price = q.Price
		}
		l := existing[v.ID]
		n := pushQty(avail[v.ID], s.bufferOf(l, c), l.MaxQty, l.Paused)
		vi := commerce.VariantInput{ExternalID: l.ExternalVariantID, Ref: v.ID.String(), SKU: v.SKU, Barcode: v.Barcode,
			Title: variantLabel(v), Options: v.Attributes, Price: price, Quantity: &n, Attributes: cl.VariantAttributes[v.ID.String()]}
		in.Variants = append(in.Variants, vi)
	}
	var landing landingRow
	if prof, _ := commerce.ProfileOf(c.Platform); prof.LandingLink { // stable landing links (landing.go)
		landing, _ = s.landingURLs(ctx, tid, c, prod.ID, &in)
	}
	if w := s.listingWriter(); w != nil { // owletly AI listing writer (listing_ai.go), reviewed by the owner
		if d, err := w.Draft(ctx, tid, c.Platform, in); err == nil {
			in = d
		}
	}
	listing, err := p.UpsertListing(ctx, in)
	if err != nil {
		return err
	}
	s.landingPublished(ctx, tid, landing, listing.ExternalID)
	bySKU := map[string]commerce.Variant{}
	for _, v := range listing.Variants {
		bySKU[v.SKU] = v
	}
	now := s.now()
	return s.d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
		for i, v := range vars {
			ev, ok := bySKU[v.SKU]
			if !ok && i < len(listing.Variants) {
				ev = listing.Variants[i]
			}
			if ev.ExternalID == "" {
				continue
			}
			pid := v.ID
			price := ev.Price.Minor
			pushed := qty.Int(*in.Variants[i].Quantity)
			nl, err := upsertLink(ctx, tx, tid, Link{ConnectionID: c.ID, ExternalListingID: listing.ExternalID, ExternalVariantID: ev.ExternalID,
				InventoryItemID: ev.InventoryItemID, ExternalSKU: ev.SKU, ExternalBarcode: ev.Barcode, ExternalTitle: cleanText(listing.Title+" "+variantTitle(ev), 300),
				ExternalPriceMinor: &price, Currency: strings.ToUpper(ev.Price.Currency), ChannelStatus: listing.Status, ProductID: &pid,
				Status: LinkLinked, MatchMethod: MatchPublished, LastPushedQty: &pushed, LastPushedAt: &now}, true, now)
			if err != nil {
				return err
			}
			meta := linkMeta{Issues: issuesFor(listing, ev.ExternalID)}
			if ev.ChannelHeld {
				held := true
				meta.ChannelHeld = &held
			}
			if err := setLinkMeta(ctx, tx, nl.ID, meta, now); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, tid, contracts.EventConnectListingLink, nl.ID.String(), contracts.ListingEvent{LinkID: nl.ID,
				ConnectionID: c.ID, Platform: c.Platform, ProductID: &pid, ExternalListingID: nl.ExternalListingID,
				ExternalVariantID: nl.ExternalVariantID, Reason: MatchPublished}); err != nil {
				return err
			}
		}
		return nil
	})
}

func variantLabel(p contracts.Product) string {
	if len(p.Attributes) == 0 {
		return "Default"
	}
	keys := make([]string, 0, len(p.Attributes))
	for k := range p.Attributes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, p.Attributes[k])
	}
	return strings.Join(parts, " / ")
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
		var due []OrderLink
		if err := s.d.DB.InTenantReadTx(ctx, tid, func(tx pgx.Tx) error {
			var err error
			due, err = dueFulfillments(ctx, tx, connID, now, 50)
			return err
		}); err != nil {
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
