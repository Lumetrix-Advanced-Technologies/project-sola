package connect

import (
	"context"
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
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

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
	cursor, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) (string, error) {
		return getCursor(ctx, tx, c.ID, "orders")
	})
	if err != nil {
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
	failed, err := db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) ([]OrderLink, error) {
		return listOrderLinks(ctx, tx, &c.ID, "failed", 100)
	})
	if err != nil {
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
