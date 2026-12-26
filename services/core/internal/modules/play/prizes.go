package play

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// ------------------------------------------------------------------------------------------------
// prizes
// ------------------------------------------------------------------------------------------------

// ListPrizes returns a campaign's prizes.
func (s *service) ListPrizes(ctx context.Context, tenantID, campaignID uuid.UUID) ([]Prize, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	var ps []Prize
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		if _, err := s.st.getCampaign(ctx, tx, campaignID, false); err != nil {
			return err
		}
		var err error
		ps, err = s.st.listPrizes(ctx, tx, campaignID, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	var c Campaign
	s.decorate(&c, ps, cfg, s.now())
	if ps == nil {
		ps = []Prize{}
	}
	return ps, nil
}

// AddPrize adds a prize to a campaign that has not ended.
func (s *service) AddPrize(ctx context.Context, tenantID, campaignID uuid.UUID, in PrizeInput) (Prize, error) {
	if err := in.Normalise(""); err != nil {
		return Prize{}, err
	}
	if err := s.checkGift(ctx, tenantID, "", in.GiftProductID); err != nil {
		return Prize{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Prize{}, err
	}
	now := s.now()
	var p Prize
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.getCampaign(ctx, tx, campaignID, true)
		if err != nil {
			return err
		}
		if c.Status == StatusEnded {
			return errCampaignEnded.WithMessage("prizes cannot be added to an ended campaign")
		}
		n, err := s.st.countPrizes(ctx, tx, campaignID)
		if err != nil {
			return err
		}
		if n >= maxPrizesPerCampaign {
			return apperr.Unprocessable("too_many_prizes", fmt.Sprintf("a campaign holds at most %d prizes", maxPrizesPerCampaign))
		}
		p = newPrize(campaignID, in, n, now)
		if err := s.st.insertPrize(ctx, tx, tenantID, p); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, "play.prize.created", "play.prize", p.ID, nil, p)
	})
	if err != nil {
		return Prize{}, err
	}
	ps := []Prize{p}
	var c Campaign
	s.decorate(&c, ps, cfg, now)
	return ps[0], nil
}

// UpdatePrize edits a prize. The economics (type, value, minimum order, validity, gift, cap) freeze after the first award:
// existing vouchers and the audit trail must keep meaning what they meant.
func (s *service) UpdatePrize(ctx context.Context, tenantID, campaignID, prizeID uuid.UUID, p PrizePatch) (Prize, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Prize{}, err
	}
	if p.GiftProductID.Set && !p.GiftProductID.Null {
		if err := s.checkGift(ctx, tenantID, "", &p.GiftProductID.Val); err != nil {
			return Prize{}, err
		}
	}
	now := s.now()
	var out Prize
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.getCampaign(ctx, tx, campaignID, true)
		if err != nil {
			return err
		}
		if c.Status == StatusEnded {
			return errCampaignEnded.WithMessage("prizes of an ended campaign cannot be edited")
		}
		pr, err := s.st.getPrize(ctx, tx, campaignID, prizeID, true)
		if err != nil {
			return err
		}
		before := pr
		economics := p.Type != nil || p.Value != nil || p.MinOrderMinor != nil || p.ValidityDays.Set || p.GiftProductID.Set || p.MaxDiscountMinor.Set
		if p.Label != nil {
			pr.Label = strings.TrimSpace(*p.Label)
		}
		if p.LabelBN != nil {
			pr.LabelBN = strings.TrimSpace(*p.LabelBN)
		}
		if p.Type != nil {
			pr.Type = *p.Type
		}
		if p.Value != nil {
			pr.Value = *p.Value
		}
		if p.Weight != nil {
			pr.Weight = *p.Weight
		}
		if p.MaxAwards.Set {
			pr.MaxAwards = p.MaxAwards.Ptr()
		}
		if p.MinOrderMinor != nil {
			pr.MinOrderMinor = *p.MinOrderMinor
		}
		if p.ValidityDays.Set {
			pr.ValidityDays = p.ValidityDays.Ptr()
		}
		if p.GiftProductID.Set {
			pr.GiftProductID = p.GiftProductID.Ptr()
		}
		if p.MaxDiscountMinor.Set {
			pr.MaxDiscountMinor = p.MaxDiscountMinor.Ptr()
		}
		if p.CostMinor.Set {
			pr.CostMinor = p.CostMinor.Ptr()
		}
		if p.Color != nil {
			pr.Color = *p.Color
		}
		if p.SortOrder != nil {
			pr.SortOrder = *p.SortOrder
		}
		if p.Active != nil {
			pr.Active = *p.Active
		}
		if err := pr.validate(""); err != nil {
			return err
		}
		if economics && before.AwardedCount > 0 && economicsChanged(before, pr) {
			return apperr.Unprocessable("prize_locked", "this prize was already awarded: its type and terms are frozen; deactivate it and add a new prize")
		}
		pr.UpdatedAt = now
		if err := s.st.updatePrize(ctx, tx, pr); err != nil {
			return err
		}
		out = pr
		return s.auditTx(ctx, tx, "play.prize.updated", "play.prize", prizeID, before, pr)
	})
	if err != nil {
		return Prize{}, err
	}
	ps := []Prize{out}
	var c Campaign
	s.decorate(&c, ps, cfg, now)
	return ps[0], nil
}

func economicsChanged(a, b Prize) bool {
	eqI := func(x, y *int64) bool { return (x == nil && y == nil) || (x != nil && y != nil && *x == *y) }
	eqN := func(x, y *int) bool { return (x == nil && y == nil) || (x != nil && y != nil && *x == *y) }
	eqU := func(x, y *uuid.UUID) bool { return (x == nil && y == nil) || (x != nil && y != nil && *x == *y) }
	return a.Type != b.Type || a.Value != b.Value || a.MinOrderMinor != b.MinOrderMinor || !eqN(a.ValidityDays, b.ValidityDays) ||
		!eqU(a.GiftProductID, b.GiftProductID) || !eqI(a.MaxDiscountMinor, b.MaxDiscountMinor)
}

// DeletePrize removes a prize nobody has been awarded; otherwise deactivate it.
func (s *service) DeletePrize(ctx context.Context, tenantID, campaignID, prizeID uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.getCampaign(ctx, tx, campaignID, true)
		if err != nil {
			return err
		}
		if c.Status == StatusEnded {
			return errCampaignEnded.WithMessage("prizes of an ended campaign cannot be removed")
		}
		pr, err := s.st.getPrize(ctx, tx, campaignID, prizeID, true)
		if err != nil {
			return err
		}
		if pr.AwardedCount > 0 {
			return apperr.Conflict("prize_has_history", "this prize was already awarded; deactivate it (active=false) instead of deleting")
		}
		if err := s.st.deletePrize(ctx, tx, prizeID); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, "play.prize.deleted", "play.prize", prizeID, pr, nil)
	})
}
