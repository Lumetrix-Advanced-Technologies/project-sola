package shield

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
)

// Courier payouts (POST /v1/shield/settlements): what the courier paid out for the parcels it delivered.

// SettlementInput records a courier payout: one shield.parcel.settled per delivered parcel.
type SettlementInput struct {
	Courier      string             `json:"courier" ts:"! CourierProvider"`
	SettlementID string             `json:"settlement_id" ts:"!"`
	SettledAt    *time.Time         `json:"settled_at"`
	BankRef      string             `json:"bank_ref"`
	Parcels      []SettlementParcel `json:"parcels" ts:"!"`
}

// SettlementParcel is one parcel of a payout.
type SettlementParcel struct {
	TrackingCode     string `json:"tracking_code" ts:"!"`
	CODFeeMinor      int64  `json:"cod_fee_minor" ts:"!"`
	DeliveryFeeMinor *int64 `json:"delivery_fee_minor,omitempty"`
}

// SettlementResult reports what a payout settled.
type SettlementResult struct {
	Settled  int      `json:"settled"`
	Skipped  []string `json:"skipped"`
	NetMinor int64    `json:"net_minor"`
	Currency string   `json:"currency"`
}

func (s *service) recordSettlement(ctx context.Context, tenantID uuid.UUID, in SettlementInput) (SettlementResult, error) {
	var fes []apperr.FieldError
	if !contains(courierProviders, in.Courier) {
		fes = append(fes, apperr.Field("courier", "invalid", "unknown courier"))
	}
	if sid := strings.TrimSpace(in.SettlementID); sid == "" || len(sid) > 80 {
		fes = append(fes, apperr.Field("settlement_id", "required", "settlement_id (≤ 80 chars) is required"))
	}
	if len(in.Parcels) == 0 || len(in.Parcels) > 500 {
		fes = append(fes, apperr.Field("parcels", "invalid", "1–500 parcels"))
	}
	for i, p := range in.Parcels {
		if p.CODFeeMinor < 0 || (p.DeliveryFeeMinor != nil && *p.DeliveryFeeMinor < 0) || strings.TrimSpace(p.TrackingCode) == "" {
			fes = append(fes, apperr.Field(fmt.Sprintf("parcels[%d]", i), "invalid", "tracking_code required, fees ≥ 0"))
		}
	}
	if len(fes) > 0 {
		return SettlementResult{}, apperr.Invalid("invalid settlement", fes...)
	}
	at := s.now()
	if in.SettledAt != nil {
		at = in.SettledAt.UTC()
	}
	res := SettlementResult{Skipped: []string{}, Currency: "BDT"}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		for _, p := range in.Parcels {
			sh, err := s.st.shipmentByTracking(ctx, tx, in.Courier, strings.TrimSpace(p.TrackingCode))
			if err != nil {
				if apperr.IsNotFound(err) {
					res.Skipped = append(res.Skipped, p.TrackingCode+": unknown parcel")
					continue
				}
				return err
			}
			if sh.Status != ShipDelivered || sh.SettlementID != nil {
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: %s%s", p.TrackingCode, sh.Status, map[bool]string{true: ", already settled"}[sh.SettlementID != nil]))
				continue
			}
			fee := p.CODFeeMinor
			if p.DeliveryFeeMinor != nil {
				sh.DeliveryFeeMinor = *p.DeliveryFeeMinor
			}
			collected := sh.CODAmountMinor
			if sh.CODCollectedMinor != nil {
				collected = *sh.CODCollectedMinor
			}
			net := collected - sh.DeliveryFeeMinor - fee
			sid := strings.TrimSpace(in.SettlementID)
			sh.SettlementID, sh.SettledAt, sh.CODFeeMinor = &sid, &at, &fee
			if err := s.st.updateShipment(ctx, tx, &sh, s.now()); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, tenantID, EvParcelSettled, sh.OrderID.String(), parcelSettledEvent{SettlementID: sid, ParcelID: sh.ID,
				OrderID: sh.OrderID, Courier: sh.Courier, TrackingID: p.TrackingCode, Currency: sh.Currency, CODAmountMinor: collected,
				DeliveryFeeMinor: sh.DeliveryFeeMinor, CODFeeMinor: fee, NetMinor: net, SettledAt: at, BankRef: in.BankRef}); err != nil {
				return err
			}
			res.Settled++
			res.NetMinor += net
			res.Currency = sh.Currency
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "shield.settlement.recorded", Resource: "shield.settlement", ResourceID: in.SettlementID,
			After: map[string]any{"courier": in.Courier, "settled": res.Settled, "net_minor": res.NetMinor, "skipped": len(res.Skipped)}})
	})
	return res, err
}
