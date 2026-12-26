package play

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/linktoken"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

type service struct {
	d    *module.Deps
	st   store
	sign *linktoken.Signer

	played   *prometheus.CounterVec
	issued   *prometheus.CounterVec
	redeemed *prometheus.CounterVec
	rejected *prometheus.CounterVec
}

func newService(d *module.Deps) *service {
	return &service{
		d: d, sign: newSigner(d.Config.LinkSecret, d.Config.LinkSecretPrevious...),
		played:   d.Metrics.Counter(ModuleID, "games_played_total", "Games played by kind and outcome", "kind", "outcome"),
		issued:   d.Metrics.Counter(ModuleID, "vouchers_issued_total", "Vouchers issued by type", "type"),
		redeemed: d.Metrics.Counter(ModuleID, "vouchers_redeemed_total", "Voucher redemptions by result", "result"),
		rejected: d.Metrics.Counter(ModuleID, "plays_rejected_total", "Play attempts rejected by reason", "reason"),
	}
}

func (s *service) now() time.Time { return s.d.Clock.Now() }

// auditTx records a staff/ops mutation inside the business transaction.
func (s *service) auditTx(ctx context.Context, tx pgx.Tx, action, resource string, id uuid.UUID, before, after any) error {
	return s.d.Audit.Record(ctx, tx, audit.Entry{Action: action, Resource: resource, ResourceID: id.String(), Before: before, After: after})
}

// decorate fills the derived fields of a campaign and its prizes.
func (s *service) decorate(c *Campaign, prizes []Prize, cfg Settings, now time.Time) {
	c.Phase = c.PhaseAt(now)
	cm := cfg.costModel()
	for i := range prizes {
		prizes[i].ExpectedCostMinor = prizes[i].ExpectedCost(cm)
		prizes[i].Available = prizes[i].Active && prizes[i].Weight > 0 && !prizes[i].Exhausted()
	}
	if prizes != nil {
		c.Prizes = prizes
	}
}

// ------------------------------------------------------------------------------------------------
// ports used lazily (never inside a transaction: they take their own connection)
// ------------------------------------------------------------------------------------------------

func (s *service) contacts() (contracts.Contacts, error) {
	c, err := ports.Get[contracts.Contacts](s.d.Ports)
	if err != nil {
		return nil, errCRMUnavailable
	}
	return c, nil
}

// merchant is the seller header of the game page (BUG-0625): checkout's (contracts.MerchantBrand), so the page shows
// the same shop and the same "Powered by owletly" choice as the shop's checkout. Without checkout (or when it fails)
// the workspace's name with the footer shown: only a paid plan's explicit choice hides it (B-08), never a missing answer.
func (s *service) merchant(ctx context.Context, tenantID uuid.UUID) contracts.PublicMerchant {
	if lp, err := ports.Get[contracts.Links](s.d.Ports); err == nil {
		if mb, ok := lp.(contracts.MerchantBrand); ok {
			m, err := mb.PublicMerchant(ctx, tenantID)
			if err == nil {
				return m
			}
			s.d.Log.Warn("play: checkout's merchant header unavailable; using the workspace name", "err", err)
		}
	}
	name := ""
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if p, err := ws.Profile(ctx, tenantID); err == nil {
			name = p.Name
		}
	}
	return contracts.FallbackMerchant(name)
}

// checkGift verifies a gift product exists when owletly stock is installed (the check is skipped without it).
func (s *service) checkGift(ctx context.Context, tenantID uuid.UUID, prefix string, id *uuid.UUID) error {
	if id == nil {
		return nil
	}
	cat, err := ports.Get[contracts.Catalog](s.d.Ports)
	if err != nil {
		return nil
	}
	if _, err := cat.GetProduct(ctx, tenantID, *id); err != nil {
		if apperr.IsNotFound(err) {
			return apperr.Invalid("validation failed", apperr.Field(prefix+"gift_product_id", "not_found", "no such product in the catalog"))
		}
		return err
	}
	return nil
}

// segmentMembership is an optional capability of the crm port (contracts.Contacts does not expose segments
// yet): when the provider implements it, segment_id eligibility is enforced.
type segmentMembership interface {
	InSegment(ctx context.Context, tenantID, contactID, segmentID uuid.UUID) (bool, error)
}

// checkEligibility applies a campaign's eligibility rules to a contact.
func (s *service) checkEligibility(ctx context.Context, tenantID uuid.UUID, e Eligibility, c contracts.Contact) error {
	if c.Blocked || c.Lifecycle == "blocked" {
		return errNotEligible.WithMessage("this customer is blocked")
	}
	if e.NewCustomersOnly && c.Lifecycle == "customer" {
		return errNotEligible.WithMessage("this campaign is for new customers only")
	}
	if len(e.TagsAny) > 0 {
		have := map[string]bool{}
		for _, t := range c.Tags {
			have[NormalizeTag(t)] = true
		}
		ok := false
		for _, t := range e.TagsAny {
			if have[t] {
				ok = true
				break
			}
		}
		if !ok {
			return errNotEligible.WithMessage("this customer does not match the campaign's audience")
		}
	}
	if e.SegmentID != nil {
		cp, err := s.contacts()
		if err != nil {
			return err
		}
		if sm, ok := cp.(segmentMembership); ok {
			in, err := sm.InSegment(ctx, tenantID, c.ID, *e.SegmentID)
			if err != nil {
				return err
			}
			if !in {
				return errNotEligible.WithMessage("this customer is not in the campaign's segment")
			}
		}
	}
	return nil
}

// ------------------------------------------------------------------------------------------------
// campaigns
// ------------------------------------------------------------------------------------------------

func newPrize(campaignID uuid.UUID, in PrizeInput, index int, now time.Time) Prize {
	p := Prize{ID: ids.New(), CampaignID: campaignID, Label: in.Label, LabelBN: in.LabelBN, Type: in.Type, Value: in.Value, Weight: in.Weight,
		MaxAwards: in.MaxAwards, MinOrderMinor: in.MinOrderMinor, ValidityDays: in.ValidityDays, GiftProductID: in.GiftProductID,
		MaxDiscountMinor: in.MaxDiscountMinor, CostMinor: in.CostMinor, Color: in.Color, SortOrder: (index + 1) * 10, Active: true,
		CreatedAt: now, UpdatedAt: now}
	if in.SortOrder != nil {
		p.SortOrder = *in.SortOrder
	}
	if in.Active != nil {
		p.Active = *in.Active
	}
	return p
}

// CreateCampaign creates a draft campaign (with its prizes when given).
func (s *service) CreateCampaign(ctx context.Context, tenantID uuid.UUID, in CampaignInput, by *uuid.UUID) (Campaign, error) {
	now := s.now()
	if err := in.Normalise(now); err != nil {
		return Campaign{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Campaign{}, err
	}
	for i, p := range in.Prizes {
		if err := s.checkGift(ctx, tenantID, fmt.Sprintf("prizes[%d].", i), p.GiftProductID); err != nil {
			return Campaign{}, err
		}
	}
	c := Campaign{ID: ids.New(), Kind: in.Kind, Name: in.Name, NameBN: in.NameBN, Status: StatusDraft, StartsAt: in.StartsAt, EndsAt: in.EndsAt,
		BudgetMinor: in.BudgetMinor, Currency: in.Currency, MaxPlaysPerContact: *in.MaxPlaysPerContact, Eligibility: *in.Eligibility,
		Theme: *in.Theme, Version: 1, CreatedBy: by, CreatedAt: now, UpdatedAt: now}
	prizes := make([]Prize, len(in.Prizes))
	for i, pi := range in.Prizes {
		prizes[i] = newPrize(c.ID, pi, i, now)
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if err := s.st.insertCampaign(ctx, tx, tenantID, c); err != nil {
			return err
		}
		for _, p := range prizes {
			if err := s.st.insertPrize(ctx, tx, tenantID, p); err != nil {
				return err
			}
		}
		return s.auditTx(ctx, tx, "play.campaign.created", "play.campaign", c.ID, nil, c)
	})
	if err != nil {
		return Campaign{}, err
	}
	s.decorate(&c, prizes, cfg, now)
	return c, nil
}

// GetCampaign returns a campaign with its prizes.
func (s *service) GetCampaign(ctx context.Context, tenantID, id uuid.UUID) (Campaign, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Campaign{}, err
	}
	var c Campaign
	var prizes []Prize
	err = s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if c, err = s.st.getCampaign(ctx, tx, id, false); err != nil {
			return err
		}
		prizes, err = s.st.listPrizes(ctx, tx, id, false)
		return err
	})
	if err != nil {
		return Campaign{}, err
	}
	s.decorate(&c, prizes, cfg, s.now())
	if c.Prizes == nil {
		c.Prizes = []Prize{}
	}
	return c, nil
}

// ListCampaigns lists campaigns newest first (keyset pagination: fetch limit+1).
func (s *service) ListCampaigns(ctx context.Context, tenantID uuid.UUID, f campaignFilter, limit int) ([]Campaign, error) {
	var out []Campaign
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		out, err = s.st.listCampaigns(ctx, tx, f, limit)
		return err
	})
	now := s.now()
	for i := range out {
		out[i].Phase = out[i].PhaseAt(now)
	}
	return out, err
}

// UpdateCampaign edits a campaign definition. Ended campaigns are immutable; the kind can only change in draft.
func (s *service) UpdateCampaign(ctx context.Context, tenantID, id uuid.UUID, p CampaignPatch) (Campaign, error) {
	now := s.now()
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Campaign{}, err
	}
	var out Campaign
	var prizes []Prize
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.getCampaign(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if c.Status == StatusEnded {
			return errCampaignEnded.WithMessage("an ended campaign cannot be edited")
		}
		if p.Version != nil && *p.Version != c.Version {
			return apperr.Conflict("version_conflict", fmt.Sprintf("campaign changed (now version %d); reload and retry", c.Version))
		}
		before := c
		if p.Kind != nil && *p.Kind != c.Kind {
			if c.Status != StatusDraft {
				return apperr.Unprocessable("kind_locked", "the game kind can only change while the campaign is a draft")
			}
			c.Kind = *p.Kind
		}
		if p.Name != nil {
			c.Name = strings.TrimSpace(*p.Name)
		}
		if p.NameBN != nil {
			c.NameBN = strings.TrimSpace(*p.NameBN)
		}
		endsChanged := false
		if p.StartsAt.Set {
			c.StartsAt = p.StartsAt.Ptr()
		}
		if p.EndsAt.Set {
			c.EndsAt = p.EndsAt.Ptr()
			endsChanged = c.EndsAt != nil
		}
		if p.BudgetMinor.Set {
			c.BudgetMinor = p.BudgetMinor.Ptr()
		}
		if p.MaxPlaysPerContact != nil {
			c.MaxPlaysPerContact = *p.MaxPlaysPerContact
		}
		if p.Eligibility != nil {
			c.Eligibility = *p.Eligibility
		}
		if p.Theme != nil {
			c.Theme = *p.Theme
		}
		fe := validateCampaignShape(c.Kind, c.Name, c.NameBN, c.Currency, c.BudgetMinor, c.MaxPlaysPerContact, c.StartsAt, c.EndsAt)
		if endsChanged && !c.EndsAt.After(now) {
			fe.add("ends_at", "in_past", "ends_at must be in the future")
		}
		if err := c.Eligibility.Validate("eligibility."); err != nil {
			fe = append(fe, apperr.From(err).Fields...)
		}
		if err := c.Theme.Validate("theme."); err != nil {
			fe = append(fe, apperr.From(err).Fields...)
		}
		if err := fe.err(); err != nil {
			return err
		}
		c.UpdatedAt = now
		if err := s.st.updateCampaignDef(ctx, tx, c); err != nil {
			return err
		}
		c.Version++
		if c.Status != StatusDraft && (endsChanged || p.StartsAt.Set) {
			if err := s.scheduleTick(ctx, tx, tenantID, c.StartsAt, c.EndsAt); err != nil {
				return err
			}
		}
		if prizes, err = s.st.listPrizes(ctx, tx, id, false); err != nil {
			return err
		}
		out = c
		return s.auditTx(ctx, tx, "play.campaign.updated", "play.campaign", id, before, c)
	})
	if err != nil {
		return Campaign{}, err
	}
	s.decorate(&out, prizes, cfg, now)
	return out, nil
}

// DeleteCampaign removes a draft campaign that was never played (anything else must be ended instead).
func (s *service) DeleteCampaign(ctx context.Context, tenantID, id uuid.UUID) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.getCampaign(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if c.PlaysCount > 0 || c.StartedAt != nil || c.Status == StatusActive {
			return apperr.Conflict("campaign_not_deletable", "only a draft campaign that never ran can be deleted; end it instead")
		}
		if err := s.st.deleteCampaign(ctx, tx, id); err != nil {
			return err
		}
		return s.auditTx(ctx, tx, "play.campaign.deleted", "play.campaign", id, c, nil)
	})
}

// Campaign lifecycle actions.
const (
	ActionActivate = "activate"
	ActionPause    = "pause"
	ActionEnd      = "end"
)

// Transition activates, pauses or ends a campaign.
func (s *service) Transition(ctx context.Context, tenantID, id uuid.UUID, action string) (Campaign, error) {
	now := s.now()
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return Campaign{}, err
	}
	if action == ActionActivate { // the flag lookup takes its own connection: do it before the transaction
		pre, err := s.GetCampaign(ctx, tenantID, id)
		if err != nil {
			return Campaign{}, err
		}
		if !s.d.Flags.Enabled(ctx, tenantID, flagForKind(pre.Kind)) {
			return Campaign{}, errGameDisabled.WithMessage("%s games are switched off for this workspace (flag %s)", pre.Kind, flagForKind(pre.Kind))
		}
	}
	var out Campaign
	var prizes []Prize
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		c, err := s.st.getCampaign(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if prizes, err = s.st.listPrizes(ctx, tx, id, false); err != nil {
			return err
		}
		from := c.Status
		var started, ended bool
		switch action {
		case ActionActivate:
			if from != StatusDraft && from != StatusPaused {
				return apperr.Conflict("invalid_transition", fmt.Sprintf("cannot activate a %s campaign", from))
			}
			if c.EndsAt != nil && !now.Before(*c.EndsAt) {
				return errCampaignEnded.WithMessage("ends_at has passed; move it before activating")
			}
			drawable, winnable := drawablePrizes(prizes)
			if !drawable {
				return apperr.Unprocessable("no_prizes", "add at least one active prize with a weight above zero and stock left")
			}
			if !winnable {
				return apperr.Unprocessable("no_winning_prize", "a campaign where nobody can win is pointless: add a prize that gives a voucher")
			}
			c.Status = StatusActive
			if c.StartedAt == nil && (c.StartsAt == nil || !now.Before(*c.StartsAt)) {
				c.StartedAt, started = &now, true
			}
		case ActionPause:
			if from != StatusActive {
				return apperr.Conflict("invalid_transition", fmt.Sprintf("cannot pause a %s campaign", from))
			}
			c.Status = StatusPaused
		case ActionEnd:
			if from == StatusEnded {
				return apperr.Conflict("invalid_transition", "the campaign has already ended")
			}
			c.Status, c.EndedAt = StatusEnded, &now
			ended = c.StartedAt != nil
		default:
			return apperr.BadRequest("invalid_action", "unknown campaign action")
		}
		if err := s.st.setCampaignStatus(ctx, tx, id, c.Status, c.StartedAt, c.EndedAt, now); err != nil {
			return err
		}
		c.Version++
		c.UpdatedAt = now
		if started {
			if err := s.publish(ctx, tx, tenantID, EventCampaignStarted, id, campaignEvent{CampaignID: id, Kind: kindEvent(c.Kind),
				GameKind: c.Kind, Name: c.Name}); err != nil {
				return err
			}
		}
		if ended {
			if err := s.publish(ctx, tx, tenantID, EventCampaignEnded, id, campaignEvent{CampaignID: id, Kind: kindEvent(c.Kind),
				GameKind: c.Kind, Name: c.Name, PlaysCount: c.PlaysCount, AwardsCount: c.AwardsCount, SpentMinor: c.SpentMinor,
				Currency: c.Currency}); err != nil {
				return err
			}
		}
		if action == ActionActivate {
			if err := s.scheduleTick(ctx, tx, tenantID, c.StartsAt, c.EndsAt); err != nil {
				return err
			}
		}
		out = c
		return s.auditTx(ctx, tx, "play.campaign."+action, "play.campaign", id, map[string]any{"status": from}, map[string]any{"status": c.Status})
	})
	if err != nil {
		return Campaign{}, err
	}
	s.decorate(&out, prizes, cfg, now)
	return out, nil
}

// drawablePrizes reports whether any prize can be drawn right now, and whether any of those gives a voucher.
func drawablePrizes(prizes []Prize) (drawable, winnable bool) {
	for _, p := range prizes {
		if p.Active && p.Weight > 0 && !p.Exhausted() {
			drawable = true
			winnable = winnable || p.GivesVoucher()
		}
	}
	return drawable, winnable
}

// pauseAll pauses every active campaign of the tenant (ops kill-switch style action).
func (s *service) pauseAll(ctx context.Context, tenantID uuid.UUID) ([]uuid.UUID, error) {
	return db.TenantWrite(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]uuid.UUID, error) {
		return s.st.pauseAllActive(ctx, tx, s.now())
	})
}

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

// ------------------------------------------------------------------------------------------------
// links
// ------------------------------------------------------------------------------------------------

// IssueLinkInput asks for a public play link.
type IssueLinkInput struct {
	ContactID *uuid.UUID `json:"contact_id"`
	TTLHours  int        `json:"ttl_hours"`
}

// IssuedLink is an issued (or re-issued) link.
type IssuedLink struct {
	ID         uuid.UUID  `json:"id"`
	CampaignID uuid.UUID  `json:"campaign_id"`
	ContactID  *uuid.UUID `json:"contact_id,omitempty"`
	URL        string     `json:"url"`
	Token      string     `json:"token"`
	ExpiresAt  time.Time  `json:"expires_at"`
	Reused     bool       `json:"reused"`
}

// IssueLink issues a signed play link for a contact (idempotent: an unexpired link of the same contact and
// campaign is returned again) or, with allow_anonymous_play, a shareable one.
func (s *service) IssueLink(ctx context.Context, tenantID, campaignID uuid.UUID, in IssueLinkInput, via string, by *uuid.UUID) (IssuedLink, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return IssuedLink{}, err
	}
	if in.TTLHours < 0 || in.TTLHours > 720 {
		return IssuedLink{}, apperr.Invalid("validation failed", apperr.Field("ttl_hours", "out_of_range", "ttl_hours must be between 1 and 720"))
	}
	if in.ContactID == nil && !cfg.AllowAnonymousPlay {
		return IssuedLink{}, errContactRequired
	}
	now := s.now()
	c, err := s.GetCampaign(ctx, tenantID, campaignID)
	if err != nil {
		return IssuedLink{}, err
	}
	if c.PhaseAt(now) == PhaseEnded {
		return IssuedLink{}, errCampaignEnded
	}
	var contactID *uuid.UUID
	if in.ContactID != nil {
		cp, err := s.contacts()
		if err != nil {
			return IssuedLink{}, err
		}
		contact, err := cp.GetContact(ctx, tenantID, *in.ContactID)
		if err != nil {
			return IssuedLink{}, err
		}
		if err := s.checkEligibility(ctx, tenantID, c.Eligibility, contact); err != nil {
			return IssuedLink{}, err
		}
		contactID = &contact.ID // the surviving contact when the id was merged away
	}
	ttl := cfg.linkTTL()
	if in.TTLHours > 0 {
		ttl = time.Duration(in.TTLHours) * time.Hour
	}
	// The link is deliberately NOT capped by the campaign window: after the campaign ends it still opens, shows
	// the customer's own prize and voucher code, and refuses to play (state "ended" / "already_played").
	exp := now.Add(ttl).Truncate(time.Second)
	var out IssuedLink
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		if contactID != nil {
			if l, ok, err := s.st.findLiveLink(ctx, tx, campaignID, *contactID, now); err != nil {
				return err
			} else if ok {
				tok := s.sign.Token(l.ID, tenantID, l.ExpiresAt)
				// the token issued, or the same link re-derived after an OWLETLY_LINK_SECRET rotation (BUG-1001)
				if linktoken.Matches(tok, l.TokenHash) || s.sign.Derives(tok, l.ID, tenantID, l.ExpiresAt) {
					out = IssuedLink{ID: l.ID, CampaignID: campaignID, ContactID: l.ContactID, URL: s.linkURL(cfg, tok), Token: tok,
						ExpiresAt: l.ExpiresAt, Reused: true}
					return nil
				}
			}
		}
		l := Link{ID: ids.New(), CampaignID: campaignID, ContactID: contactID, ExpiresAt: exp, IssuedVia: via, CreatedBy: by, CreatedAt: now}
		tok := s.sign.Token(l.ID, tenantID, exp)
		l.TokenHash = linktoken.Hash(tok)
		if err := s.st.insertLink(ctx, tx, tenantID, l); err != nil {
			return err
		}
		out = IssuedLink{ID: l.ID, CampaignID: campaignID, ContactID: contactID, URL: s.linkURL(cfg, tok), Token: tok, ExpiresAt: exp}
		return s.auditTx(ctx, tx, "play.link.issued", "play.link", l.ID, nil,
			map[string]any{"campaign_id": campaignID, "contact_id": contactID, "expires_at": exp, "via": via})
	})
	return out, err
}

// scheduleTick enqueues this tenant's time-driven sweep: at the next full hour, and at the given instants
// when they are sooner (campaign start / end). Unique per run time, so repeated calls cost nothing.
func (s *service) scheduleTick(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, hints ...*time.Time) error {
	now := s.now()
	runs := []time.Time{now.Truncate(time.Hour).Add(time.Hour)}
	for _, h := range hints {
		if h != nil && h.After(now) && h.Before(runs[0]) {
			runs = append(runs, h.Truncate(time.Second).Add(time.Second))
		}
	}
	tid := tenantID
	for _, at := range runs {
		if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: JobTick, TenantID: &tid, RunAt: at,
			UniqueKey: fmt.Sprintf("%s:%s:%s", JobTick, tenantID, at.UTC().Format("200601021504")), Payload: jobs.MustJSON(map[string]any{})}); err != nil {
			return err
		}
	}
	return nil
}

// ------------------------------------------------------------------------------------------------
// plays (staff view)
// ------------------------------------------------------------------------------------------------

// ListPlays lists plays newest first (fetch limit+1 for the next page).
func (s *service) ListPlays(ctx context.Context, tenantID uuid.UUID, f playFilter, limit int) ([]Play, error) {
	return db.TenantRead(ctx, s.d.DB, tenantID, func(tx pgx.Tx) ([]Play, error) {
		return s.st.listPlays(ctx, tx, f, limit)
	})
}

// RevokeLink invalidates a play link (idempotent): the customer's page answers "link revoked" from then on.
// Plays and vouchers already made stay valid.
func (s *service) RevokeLink(ctx context.Context, tenantID, linkID uuid.UUID) (Link, error) {
	now := s.now()
	var out Link
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		l, err := s.st.getLink(ctx, tx, linkID, true)
		if err != nil {
			if errors.Is(err, errLinkNotFound) {
				return apperr.NotFound("link", linkID)
			}
			return err
		}
		out = l
		if l.RevokedAt != nil {
			return nil
		}
		if err := s.st.revokeLink(ctx, tx, linkID, now); err != nil {
			return err
		}
		out.RevokedAt = &now
		return s.auditTx(ctx, tx, "play.link.revoked", "play.link", linkID, nil, map[string]any{"campaign_id": l.CampaignID, "contact_id": l.ContactID})
	})
	return out, err
}

// newSigner is the link signer of play's key domain (platform/linktoken, D-056): a checkout or try token never opens a game.
func newSigner(secret string, previous ...string) *linktoken.Signer {
	return linktoken.NewSigner("play", secret, previous...)
}
