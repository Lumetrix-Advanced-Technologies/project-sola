package payments

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// The country's ready-to-ship rule for an order prepayment taken by staff or an API client (POST /v1/payments/attempts,
// the "send a payment link" API; BUG-1085, BUG-1100). Bangladesh allows at most 10 % of the goods value in advance
// for goods not ready to ship (DCOG 2021 ৩.২.১০; D-541, D-1472): checkout refuses pay-first for such a cart
// (prepayment_not_for_pre_order, BUG-1012) and shield caps its advance (advanceRules.readyToShip, BUG-0502), but this
// path still collected the whole price. Goods are not ready when a line is a pre-order (OrderSnapshot.HasPreOrder:
// no stock to ship yet) or when the merchant says so (shield's advance_fee_goods_ready_to_ship off). The three
// readings are kept the same: the pre-order code and message are checkout's, the attestation is read as checkout
// reads it (shield's setting, read-only; on when shield is not installed; unreadable counts as not ready).

// shieldModuleID owns the merchant's ready-to-ship attestation.
const shieldModuleID = "shield"

// errPrepayPreOrder refuses the full price in advance for an order with a pre-order line (checkout's code and wording).
var errPrepayPreOrder = apperr.Unprocessable("prepayment_not_for_pre_order",
	"Pre-order items cannot be paid in full in advance. Choose cash on delivery; the shop may ask a small advance.")

// errPrepayNotReady refuses the full price in advance while the merchant says its goods are not ready to ship.
var errPrepayNotReady = apperr.Unprocessable("prepayment_not_for_goods_not_ready",
	"The shop's goods are not ready to ship (Shield: advance fee, goods ready to ship), so the full price cannot be taken in advance: "+
		"collect cash on delivery, or let Shield ask the capped advance.")

// prepaymentAllowed answers the country's ready-to-ship rule for an order prepayment of o: nil where the country has
// no such rule or the goods are ready, else the 422 the caller returns.
func (s *service) prepaymentAllowed(ctx context.Context, tenantID uuid.UUID, o contracts.OrderSnapshot) error {
	prof, err := s.profile(ctx, tenantID)
	if err != nil {
		return err // never guess the country: the rule withholds money, so an unknown country is not waved through
	}
	if prof.Pack.Code != countrypack.CodeBD {
		return nil
	}
	if o.HasPreOrder {
		return errPrepayPreOrder
	}
	var sh struct {
		Ready *bool `json:"advance_fee_goods_ready_to_ship"`
	}
	if err := s.d.Settings.Decode(ctx, tenantID, shieldModuleID, &sh); err != nil {
		if apperr.IsNotFound(err) {
			return nil // shield not installed: its default (ready)
		}
		s.d.Log.Warn("payments: shield settings unavailable; order prepayment not offered", "err", err)
		return apperr.Unavailable("settings_unavailable", "the shop's ready-to-ship attestation cannot be read right now; try again")
	}
	if sh.Ready != nil && !*sh.Ready {
		return errPrepayNotReady
	}
	return nil
}
