package play

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// vouchersPort is play's implementation of contracts.Vouchers. Every method joins the caller's
// transaction when ctx carries one (db.WithTx), so a redemption commits or rolls back with the order.
type vouchersPort struct{ s *service }

var _ contracts.Vouchers = vouchersPort{}

// quote cache: Validate remembers what it quoted so Redeem can report a discount (Redeem receives no
// subtotal). Best effort; the exact applied discount arrives later on the sales order events.
const quoteCacheTTL = 7 * 24 * time.Hour

type cachedQuote struct {
	DiscountMinor int64 `json:"d"`
}

func quoteKey(tenantID, voucherID uuid.UUID) string {
	return quoteCachePrefix + tenantID.String() + ":" + voucherID.String()
}

func (s *service) rememberQuote(ctx context.Context, tenantID, voucherID uuid.UUID, discount int64) {
	if s.d.Cache == nil {
		return
	}
	b, _ := json.Marshal(cachedQuote{DiscountMinor: discount})
	_ = s.d.Cache.Set(ctx, quoteKey(tenantID, voucherID), b, quoteCacheTTL)
}

func (s *service) recallQuote(ctx context.Context, tenantID uuid.UUID, v Voucher) int64 {
	if s.d.Cache != nil {
		if b, ok, err := s.d.Cache.Get(ctx, quoteKey(tenantID, v.ID)); err == nil && ok {
			var q cachedQuote
			if json.Unmarshal(b, &q) == nil {
				return q.DiscountMinor
			}
		}
	}
	if v.Type == PrizeAmountOff {
		return v.Value
	}
	return 0
}

func typedVoucherErr(err error) error {
	if errors.Is(err, errVoucherMissing) {
		return contracts.ErrVoucherNotFound
	}
	return err
}

// Validate implements contracts.Vouchers: prices the voucher without consuming it. Typed failures, in
// order: not found (unknown or voided), already redeemed, expired, wrong customer, minimum order.
func (p vouchersPort) Validate(ctx context.Context, tenantID uuid.UUID, in contracts.VoucherCheck) (contracts.VoucherQuote, error) {
	s := p.s
	code := NormalizeCode(in.Code)
	if !ValidCodeShape(code) {
		return contracts.VoucherQuote{}, contracts.ErrVoucherNotFound
	}
	now := s.now()
	var v Voucher
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		v, err = s.st.getVoucherByCode(ctx, tx, code, false, now)
		return typedVoucherErr(err)
	}); err != nil {
		return contracts.VoucherQuote{}, err
	}
	if err := v.CheckUsable(now, in.ContactID, in.Subtotal); err != nil {
		return contracts.VoucherQuote{}, err
	}
	disc, free := v.Quote(in.Subtotal)
	s.rememberQuote(ctx, tenantID, v.ID, disc.Minor)
	return contracts.VoucherQuote{Code: v.Code, Type: v.Type, Discount: disc, FreeDelivery: free, GiftProductID: v.GiftProductID,
		ExpiresAt: v.ExpiresAt, CampaignID: v.CampaignID}, nil
}

// Redeem implements contracts.Vouchers: consumes the voucher for orderID. Idempotent for the same order;
// another order gets ErrVoucherUsed. The row lock makes two simultaneous redemptions mutually exclusive.
func (p vouchersPort) Redeem(ctx context.Context, tenantID uuid.UUID, code string, orderID uuid.UUID) error {
	s := p.s
	code = NormalizeCode(code)
	if !ValidCodeShape(code) {
		return contracts.ErrVoucherNotFound
	}
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		now := s.now()
		v, err := s.st.getVoucherByCode(ctx, tx, code, true, now)
		if err != nil {
			return typedVoucherErr(err)
		}
		switch {
		case v.VoidedAt != nil:
			return contracts.ErrVoucherNotFound
		case v.RedeemedAt != nil:
			if v.OrderID != nil && *v.OrderID == orderID {
				return nil // idempotent replay
			}
			return contracts.ErrVoucherUsed
		case !now.Before(v.ExpiresAt):
			return contracts.ErrVoucherExpired
		}
		discount := s.recallQuote(ctx, tenantID, v)
		if err := s.st.redeemVoucher(ctx, tx, v.ID, orderID, &discount, now); err != nil {
			return err
		}
		return s.publish(ctx, tx, tenantID, EventVoucherRedeemed, v.ID, voucherRedeemedEvent{VoucherID: v.ID, OrderID: orderID,
			DiscountMinor: discount, Currency: v.Currency, CampaignID: v.CampaignID, ContactID: v.ContactID})
	})
	switch {
	case err == nil:
		s.redeemed.WithLabelValues("ok").Inc()
	case errors.Is(err, contracts.ErrVoucherUsed), errors.Is(err, contracts.ErrVoucherExpired), errors.Is(err, contracts.ErrVoucherNotFound):
		s.redeemed.WithLabelValues(err.Error()).Inc()
	}
	return err
}

// Release implements contracts.Vouchers: frees a voucher redeemed by orderID. Idempotent; a voucher that
// is not (or no longer) redeemed by that order is left alone.
func (p vouchersPort) Release(ctx context.Context, tenantID uuid.UUID, code string, orderID uuid.UUID) error {
	s := p.s
	code = NormalizeCode(code)
	if !ValidCodeShape(code) {
		return contracts.ErrVoucherNotFound
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		now := s.now()
		v, err := s.st.getVoucherByCode(ctx, tx, code, true, now)
		if err != nil {
			return typedVoucherErr(err)
		}
		return s.releaseLocked(ctx, tx, tenantID, v, orderID, now)
	})
}

// releaseLocked frees v (already locked) when orderID holds it; otherwise it is a no-op.
func (s *service) releaseLocked(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, v Voucher, orderID uuid.UUID, now time.Time) error {
	if v.RedeemedAt == nil || v.OrderID == nil || *v.OrderID != orderID {
		return nil
	}
	if err := s.st.releaseVoucher(ctx, tx, v.ID, now); err != nil {
		return err
	}
	s.redeemed.WithLabelValues("released").Inc()
	return s.publish(ctx, tx, tenantID, EventVoucherReleased, v.ID, voucherReleasedEvent{VoucherID: v.ID, OrderID: orderID, CampaignID: v.CampaignID})
}

// GetVoucher implements contracts.Vouchers.
func (p vouchersPort) GetVoucher(ctx context.Context, tenantID, voucherID uuid.UUID) (contracts.VoucherInfo, error) {
	s := p.s
	now := s.now()
	var v Voucher
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		v, err = s.st.getVoucher(ctx, tx, voucherID, false, now)
		return typedVoucherErr(err)
	})
	if err != nil {
		return contracts.VoucherInfo{}, err
	}
	return v.info(now), nil
}

// ContactVouchers implements contracts.Vouchers.
func (p vouchersPort) ContactVouchers(ctx context.Context, tenantID, contactID uuid.UUID) ([]contracts.VoucherInfo, error) {
	s := p.s
	now := s.now()
	var vs []Voucher
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		vs, err = s.st.activeVouchersOfContact(ctx, tx, contactID, now)
		return err
	}); err != nil {
		return nil, err
	}
	out := make([]contracts.VoucherInfo, 0, len(vs))
	for _, v := range vs {
		out = append(out, v.info(now))
	}
	return out, nil
}

// IssueGameLink implements contracts.Vouchers.
func (p vouchersPort) IssueGameLink(ctx context.Context, tenantID uuid.UUID, in contracts.GameLinkInput) (contracts.GameLink, error) {
	ttlHours := 0
	if in.TTL > 0 {
		ttlHours = int((in.TTL + time.Hour - 1) / time.Hour)
	}
	l, err := p.s.IssueLink(ctx, tenantID, in.CampaignID, IssueLinkInput{ContactID: in.ContactID, TTLHours: ttlHours}, ViaPort, nil)
	if err != nil {
		return contracts.GameLink{}, err
	}
	return contracts.GameLink{ID: l.ID, CampaignID: l.CampaignID, URL: l.URL, Token: l.Token, ExpiresAt: l.ExpiresAt}, nil
}

// ActiveCampaigns implements contracts.Vouchers: live campaigns whose game kind is switched on.
func (p vouchersPort) ActiveCampaigns(ctx context.Context, tenantID uuid.UUID) ([]contracts.GameCampaign, error) {
	s := p.s
	var cs []Campaign
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		cs, err = s.st.activeCampaigns(ctx, tx)
		return err
	}); err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]contracts.GameCampaign, 0, len(cs))
	for _, c := range cs {
		if c.PhaseAt(now) != PhaseLive || !s.d.Flags.Enabled(ctx, tenantID, flagForKind(c.Kind)) {
			continue
		}
		out = append(out, contracts.GameCampaign{ID: c.ID, Kind: c.Kind, Name: c.Name, NameBN: c.NameBN, EndsAt: c.EndsAt})
	}
	return out, nil
}

// ------------------------------------------------------------------------------------------------
// staff API: vouchers
// ------------------------------------------------------------------------------------------------

// ListVouchers lists vouchers newest first (fetch limit+1 for the next page).
func (s *service) ListVouchers(ctx context.Context, tenantID uuid.UUID, f voucherFilter, limit int) ([]Voucher, error) {
	if f.Status != "" && f.Status != VoucherActive && f.Status != VoucherRedeemed && f.Status != VoucherExpired && f.Status != VoucherVoided {
		return nil, apperr.Invalid("validation failed", apperr.Field("status", "invalid", "status must be active, redeemed, expired or voided"))
	}
	f.Code = NormalizeCode(f.Code)
	now := s.now()
	var out []Voucher
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listVouchers(ctx, tx, f, now, limit)
		return err
	})
	return out, err
}

// GetVoucherAdmin returns one voucher for staff.
func (s *service) GetVoucherAdmin(ctx context.Context, tenantID, id uuid.UUID) (Voucher, error) {
	now := s.now()
	var v Voucher
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		v, err = s.st.getVoucher(ctx, tx, id, false, now)
		if errors.Is(err, errVoucherMissing) {
			return apperr.NotFound("voucher", id)
		}
		return err
	})
	return v, err
}

// VoidVoucher cancels an unredeemed voucher (idempotent). A redeemed voucher cannot be voided: cancel the
// order (which releases it) first.
func (s *service) VoidVoucher(ctx context.Context, tenantID, id uuid.UUID, reason string, by *uuid.UUID) (Voucher, error) {
	reason = strings.TrimSpace(reason)
	if runeLen(reason) > 200 {
		return Voucher{}, apperr.Invalid("validation failed", apperr.Field("reason", "too_long", "reason must be at most 200 characters"))
	}
	now := s.now()
	var out Voucher
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		v, err := s.st.getVoucher(ctx, tx, id, true, now)
		if errors.Is(err, errVoucherMissing) {
			return apperr.NotFound("voucher", id)
		}
		if err != nil {
			return err
		}
		if v.VoidedAt != nil {
			out = v
			return nil
		}
		if v.RedeemedAt != nil {
			return apperr.Conflict("voucher_redeemed", "this voucher is redeemed by an order; cancel the order first")
		}
		if err := s.st.voidVoucher(ctx, tx, id, reason, by, now); err != nil {
			return err
		}
		out = v
		out.VoidedAt, out.VoidReason, out.Status = &now, reason, VoucherVoided
		return s.auditTx(ctx, tx, "play.voucher.voided", "play.voucher", id, map[string]any{"status": v.Status},
			map[string]any{"status": VoucherVoided, "reason": reason})
	})
	return out, err
}

// expiryResult reports one expiry sweep.
type expiryResult struct {
	DryRun     bool        `json:"dry_run"`
	Expired    int         `json:"expired"`
	VoucherIDs []uuid.UUID `json:"voucher_ids"`
}

const expiryBatch = 500

// sweepExpired announces vouchers whose expiry passed (play.voucher.expired, once each). Vouchers expire
// by the clock on their own — nothing is blocked until this runs; the sweep exists so consumers hear about
// it and stats can count them. campaignID narrows the sweep.
func (s *service) sweepExpired(ctx context.Context, tenantID uuid.UUID, campaignID *uuid.UUID, dryRun bool) (expiryResult, error) {
	res := expiryResult{DryRun: dryRun, VoucherIDs: []uuid.UUID{}}
	for {
		var batch []Voucher
		err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
			now := s.now()
			var err error
			if batch, err = s.st.expiredUnnotified(ctx, tx, now, campaignID, expiryBatch, !dryRun); err != nil {
				return err
			}
			if dryRun {
				res.Expired, err = s.st.countExpiredUnnotified(ctx, tx, now, campaignID)
				return err
			}
			if len(batch) == 0 {
				return nil
			}
			idsList := make([]uuid.UUID, len(batch))
			for i, v := range batch {
				idsList[i] = v.ID
				if err := s.publish(ctx, tx, tenantID, EventVoucherExpired, v.ID, voucherExpiredEvent{VoucherID: v.ID, CampaignID: v.CampaignID}); err != nil {
					return err
				}
			}
			return s.st.markExpiryNotified(ctx, tx, idsList, now)
		})
		if err != nil {
			return res, err
		}
		for _, v := range batch {
			res.VoucherIDs = append(res.VoucherIDs, v.ID)
		}
		if dryRun {
			return res, nil // Expired is the full count; VoucherIDs is the first page
		}
		res.Expired += len(batch)
		if len(batch) < expiryBatch {
			return res, nil
		}
	}
}
