package sales

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// --- confirm (draft → pending_verification) ---------------------------------------

// confirmPricing says how confirmTx treats the draft's prices.
type confirmPricing int

const (
	confirmKeepPrices confirmPricing = iota // keep the agreed unit prices; refresh unit costs (reprice_on_confirm = false)
	confirmRequote                          // re-quote prices (and costs) from the catalog (reprice_on_confirm = true)
	confirmJustPriced                       // priced a moment ago in the same transaction (create with submit)
)

// confirmTx validates, (re)prices, redeems the voucher, reserves stock and moves
// a draft to pending_verification — all inside the caller's transaction (port
// calls join it via db.WithTx, so a failure leaves nothing behind).
func (s *service) confirmTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o *Order, reason string,
	actor audit.Actor, pricingMode confirmPricing, at *time.Time) error {
	reprice := pricingMode == confirmRequote
	if o.Status != contracts.StatusDraft {
		return contracts.CheckTransition(o.Status, contracts.StatusPendingVerification)
	}
	if len(o.Lines) == 0 {
		return apperr.Unprocessable("order_empty", "add at least one line before confirming")
	}
	// outside Bangladesh the phone is optional (BUG-0490); a counter sale is paid and handed over at once (B3)
	if o.Customer.Phone == "" && cfg.delivery.phoneRequired() && !o.counterSale() {
		return apperr.Invalid("phone required", apperr.Field("customer.phone", "required", "a phone number is required to confirm a COD order"))
	}
	if !o.pickup() && !o.counterSale() { // a pickup order is collected, a counter sale handed over: no shipping address
		if err := o.ShippingAddress.Validate("shipping_address"); err != nil {
			return err
		}
	}
	if reprice && !o.seeding {
		reqs := make([]lineRequest, 0, len(o.Lines))
		for _, l := range storedLineInputs(o.Lines, o.GiftProductID) {
			reqs = append(reqs, lineRequest{ProductID: l.ProductID, Qty: l.Qty, DiscountMinor: l.Discount, WarehouseID: l.WarehouseID, Note: l.Note})
		}
		sv := &storedVoucher{Code: o.VoucherCode, Discount: o.VoucherDiscountMinor, FreeDelivery: o.voucherFreeDelivery, Gift: o.GiftProductID}
		lines, cur, err := s.resolveLines(ctx, tenantID, cfg, priceRequest{Currency: o.Currency, Lines: reqs,
			Branch: pricingBranch(o.Channel, o.BranchID)})
		if err != nil {
			return err
		}
		if pricesChanged(storedLineInputs(o.Lines, o.GiftProductID), lines) {
			sv = nil // a percent voucher's discount depends on the prices: validate it afresh
		}
		pr, err := s.priceResolved(ctx, tenantID, cfg, lines, cur, priceRequest{ManualDiscount: o.ManualDiscountMinor,
			DeliveryOverride: o.DeliveryChargeOverrideMinor, District: o.ShippingAddress.District, Pickup: o.pickup(), VoucherCode: o.VoucherCode,
			ContactID: o.ContactID, Paid: o.PaidMinor}, sv)
		if err != nil {
			return err
		}
		applyPricing(o, pr)
		if err := s.st.replaceLines(ctx, tx, tenantID, o.ID, o.Lines, s.now()); err != nil {
			return err
		}
	} else if pricingMode == confirmKeepPrices && !o.seeding {
		// spec: unit cost is taken from the catalog at confirmation, even when prices are kept
		if changed, err := s.refreshUnitCosts(ctx, tenantID, o); err != nil {
			return err
		} else if changed {
			if err := s.st.replaceLines(ctx, tx, tenantID, o.ID, o.Lines, s.now()); err != nil {
				return err
			}
		}
	}
	if o.VoucherCode != "" && !o.VoucherRedeemed {
		vs, err := s.vouchers(ctx, tenantID)
		if err != nil {
			return err
		}
		if err := vs.Redeem(ctx, tenantID, o.VoucherCode, o.ID); err != nil {
			return voucherError(err)
		}
		o.VoucherRedeemed = true
	}
	switch {
	case o.ReservationStatus == ResAdopted:
		// a live lock (or another hold) already reserves the stock
	case o.seeding && !o.seedHold:
		// demo history: stock levels are seeded as they are today; never reserve for the past
	case o.seeding:
		if err := savepoint(ctx, tx, func() error { return s.reserve(ctx, tenantID, cfg, o, reservationRefFor(o.ID)) }); err != nil {
			s.d.Log.Info("sales seed: open demo order left without a reservation", "order", o.Number, "err", err)
			o.ReservationRef, o.ReservationStatus = "", ResNone
		}
	default:
		if err := s.reserve(ctx, tenantID, cfg, o, reservationRefFor(o.ID)); err != nil {
			return err
		}
	}
	o.PaymentMethod = derivePaymentMethod(o.PaymentMethod, o.PaidMinor, o.TotalMinor)
	now := s.now()
	if at != nil {
		now = *at
	}
	o.ConfirmedAt = &now
	if err := s.applyTransition(ctx, tx, tenantID, o, contracts.StatusPendingVerification, reason, actor, false, now); err != nil {
		return err
	}
	approve, err := s.autoApprove(ctx, tx, cfg)
	if err != nil {
		return err
	}
	why := "auto_approved"
	if o.counterSale() { // paid and handed over at the counter (B3): nothing to verify, whatever verification_mode says
		approve, why = true, "counter_sale"
	}
	if !o.seeding && approve { // the seeder drives demo statuses explicitly
		if err := s.applyTransition(ctx, tx, tenantID, o, contracts.StatusReadyForDispatch, why, audit.System("sales"), false, now); err != nil {
			return err
		}
	}
	return s.scheduleSweep(ctx, tx, tenantID)
}

// refreshUnitCosts re-reads every line's unit cost from the catalog (COGS /
// margin snapshot at confirmation). A cost the catalog cannot give keeps the
// previous snapshot. Reports whether any line changed.
func (s *service) refreshUnitCosts(ctx context.Context, tenantID uuid.UUID, o *Order) (bool, error) {
	cat, err := s.catalog()
	if err != nil {
		return false, err
	}
	coster, ok := cat.(unitCoster)
	if !ok {
		return false, nil
	}
	changed := false
	for i := range o.Lines {
		c, err := coster.UnitCost(ctx, tenantID, o.Lines[i].ProductID)
		if err != nil || c.Minor < 0 || (c.Currency != "" && !strings.EqualFold(c.Currency, o.Currency)) {
			continue
		}
		if cur := o.Lines[i].UnitCostMinor; cur == nil || *cur != c.Minor {
			v := c.Minor
			o.Lines[i].UnitCostMinor = &v
			changed = true
		}
	}
	return changed, nil
}

// autoApprove reports whether a just-confirmed order skips verification:
// always in auto_approve mode; in shield mode when no module provides
// contracts.Risk or shield is disabled for the tenant (otherwise orders would
// wait for a verifier that never comes and be auto-cancelled). Business
// modules may not read platform enablement (module.Deps.Platform), so sales
// mirrors it from ops.module.enabled/disabled events (sales.peer_modules);
// no record = enabled. A KILLED shield does not auto-approve: its consumers
// resume when the switch is released.
func (s *service) autoApprove(ctx context.Context, tx pgx.Tx, cfg Settings) (bool, error) {
	switch cfg.VerificationMode {
	case VerifyAutoApprove:
		return true, nil
	case VerifyShield:
		if !ports.Has[contracts.Risk](s.d.Ports) {
			return true, nil
		}
		on, err := s.st.peerModuleEnabled(ctx, tx, "shield")
		if err != nil {
			return false, err
		}
		return !on, nil
	}
	return false, nil
}

// reserveLines are the lines that hold stock (tracked, not pre-order).
func reserveLines(o *Order) []contracts.ReserveLine {
	var out []contracts.ReserveLine
	for _, l := range o.Lines {
		if !l.Tracked || l.PreOrder {
			continue
		}
		out = append(out, contracts.ReserveLine{ProductID: l.ProductID, WarehouseID: l.WarehouseID, Qty: l.Qty})
	}
	return out
}

// reserve holds stock for the order under ref (no-op when nothing is stock-tracked).
func (s *service) reserve(ctx context.Context, tenantID uuid.UUID, cfg Settings, o *Order, ref string) error {
	lines := reserveLines(o)
	if len(lines) == 0 {
		o.ReservationRef, o.ReservationStatus = "", ResNone
		return nil
	}
	inv, err := s.inventory()
	if err != nil {
		return err
	}
	res, err := inv.Reserve(ctx, tenantID, contracts.ReserveRequest{Ref: ref, Lines: lines, TTL: cfg.reservationTTL(),
		AllowNegative: o.allowNegative && o.counterSale()})
	if err != nil {
		return err
	}
	if res.Ref != "" {
		ref = res.Ref
	}
	o.ReservationRef, o.ReservationStatus = ref, ResActive
	return nil
}

// rereserve swaps the reservation of a confirmed order after its lines changed.
func (s *service) rereserve(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, o *Order) error {
	if err := s.releaseReservation(ctx, tx, tenantID, o); err != nil {
		return err
	}
	return s.reserve(ctx, tenantID, cfg, o, fmt.Sprintf("%s:r%d", reservationRefFor(o.ID), o.Version+1))
}

// releaseReservation frees the order's reservation (idempotent; a reservation
// already gone is fine). The call runs in a savepoint so a failed provider
// statement cannot poison the business transaction.
func (s *service) releaseReservation(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, o *Order) error {
	if o.ReservationRef == "" || (o.ReservationStatus != ResActive && o.ReservationStatus != ResAdopted && o.ReservationStatus != ResExpired) {
		return nil
	}
	inv, err := s.inventory()
	if err != nil {
		return err
	}
	err = savepoint(ctx, tx, func() error { return inv.Release(ctx, tenantID, o.ReservationRef) })
	if err != nil && !apperr.IsNotFound(err) {
		return err
	}
	o.ReservationStatus = ResReleased
	return nil
}

// commitReservation turns the reservation into an outgoing move at dispatch;
// an expired/missing reservation is re-created (TTL 0) and committed.
func (s *service) commitReservation(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, o *Order, forced bool) error {
	if o.Seeded && o.ReservationStatus == ResNone {
		return nil // demo history: no stock effects (see seed.go)
	}
	lines := reserveLines(o)
	if len(lines) == 0 && o.ReservationRef == "" {
		return nil
	}
	inv, err := s.inventory()
	if err != nil {
		return err
	}
	if o.ReservationRef != "" && (o.ReservationStatus == ResActive || o.ReservationStatus == ResAdopted) {
		err = savepoint(ctx, tx, func() error { return inv.Commit(ctx, tenantID, o.ReservationRef) })
		if err == nil {
			o.ReservationStatus = ResCommitted
			return nil
		}
		if !apperr.IsNotFound(err) && !apperr.HasCode(err, "reservation_expired") && !apperr.HasCode(err, "reservation_not_active") {
			return err
		}
	}
	if o.ReservationStatus == ResCommitted {
		return nil
	}
	if len(lines) == 0 {
		return nil
	}
	ref := fmt.Sprintf("%s:d%d", reservationRefFor(o.ID), o.Version+1)
	err = savepoint(ctx, tx, func() error {
		if _, err := inv.Reserve(ctx, tenantID, contracts.ReserveRequest{Ref: ref, Lines: lines}); err != nil {
			return err
		}
		return inv.Commit(ctx, tenantID, ref)
	})
	if err != nil {
		if forced {
			s.d.Log.Warn("sales: forced dispatch without stock commit", "order", o.ID, "err", err)
			return nil
		}
		return err
	}
	o.ReservationRef, o.ReservationStatus = ref, ResCommitted
	return nil
}

// savepoint runs fn inside a SAVEPOINT of tx; on error it rolls back to the
// savepoint (keeping tx usable) and returns fn's error.
func savepoint(ctx context.Context, tx pgx.Tx, fn func() error) error {
	sp, err := db.Unwrap(tx).Begin(ctx)
	if err != nil {
		return err
	}
	if ferr := fn(); ferr != nil {
		_ = sp.Rollback(ctx)
		return ferr
	}
	return sp.Commit(ctx)
}

// auditOrder is the PII-free audit representation of an order.
func auditOrder(o Order) map[string]any {
	return map[string]any{"number": o.Number, "status": o.Status, "channel": o.Channel, "total_minor": o.TotalMinor,
		"currency": o.Currency, "lines": len(o.Lines), "version": o.Version}
}

// pricingFingerprint summarises everything pricing can change on an order
// (used to tell whether a recalculation changed anything).
func pricingFingerprint(o *Order) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d|%d|%d|%d|%d|%d|%s", o.SubtotalMinor, o.DiscountMinor, o.TaxMinor, o.DeliveryChargeMinor, o.TotalMinor,
		o.ItemsTotalMinor, o.DeliveryZone)
	for _, l := range o.Lines {
		fmt.Fprintf(&b, "|%s:%s:%d:%d:%d:%d", l.ProductID, l.Qty, l.UnitPriceMinor, l.TaxRateBP, l.TaxMinor, l.LineTotalMinor)
	}
	return b.String()
}

// RecalcResult is the result of the sales.recalculate_order action.
type RecalcResult struct {
	OrderID          uuid.UUID             `json:"order_id"`
	Number           string                `json:"number"`
	Status           contracts.OrderStatus `json:"status"`
	Changed          bool                  `json:"changed"`
	TotalBeforeMinor int64                 `json:"total_before_minor"`
	TotalAfterMinor  int64                 `json:"total_after_minor"`
	Version          int                   `json:"version"`
}

// recalculate re-prices a draft from the catalog, or re-applies the current
// delivery/VAT settings to a confirmed, not-yet-dispatched order (stored unit
// prices are kept: the customer agreed to them). Dispatched and closed orders
// are invoiced and cannot change.
func (s *service) recalculate(ctx context.Context, tenantID, id uuid.UUID) (RecalcResult, error) {
	before, err := s.get(ctx, tenantID, id)
	if err != nil {
		return RecalcResult{}, err
	}
	if !before.Status.PreDispatch() {
		return RecalcResult{}, errNotEditable
	}
	o, err := s.update(ctx, tenantID, id, orderPatch{reprice: true, Reason: "recalculated"})
	if err != nil {
		return RecalcResult{}, err
	}
	return RecalcResult{OrderID: o.ID, Number: o.Number, Status: o.Status, Changed: o.Version != before.Version,
		TotalBeforeMinor: before.TotalMinor, TotalAfterMinor: o.TotalMinor, Version: o.Version}, nil
}
