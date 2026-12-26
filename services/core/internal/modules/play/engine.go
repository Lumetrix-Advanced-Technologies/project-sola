package play

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/linktoken"
)

// clientMeta is what the public handler knows about the requester (never stored raw).
type clientMeta struct {
	IP        string
	UserAgent string
}

// fingerprint is a tenant-scoped, peppered hash of IP + user agent. It correlates plays from one device
// (abuse limits) without storing either value, and cannot be linked across tenants.
func (s *service) fingerprint(tenantID uuid.UUID, m clientMeta) string {
	if m.IP == "" && m.UserAgent == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(s.d.Config.PIIPepper))
	mac.Write([]byte("play/device/v1|" + tenantID.String() + "|" + m.IP + "|" + m.UserAgent))
	return hex.EncodeToString(mac.Sum(nil))
}

// ------------------------------------------------------------------------------------------------
// token → link
// ------------------------------------------------------------------------------------------------

// verifyToken checks signature and expiry and maps failures onto the public errors.
func (s *service) verifyToken(token string) (linktoken.Parsed, error) {
	p, err := s.sign.Verify(token, s.now())
	switch {
	case err == nil:
		return p, nil
	case errors.Is(err, linktoken.ErrExpired):
		return p, errLinkExpired
	}
	return linktoken.Parsed{}, errLinkNotFound
}

// resolveLink verifies a token, honours module enablement / kill switches for its tenant and returns the
// link row checked against the token's fingerprint.
func (s *service) loadLink(ctx context.Context, tx pgx.Tx, tp linktoken.Parsed, token string) (Link, error) {
	l, err := s.st.getLink(ctx, tx, tp.LinkID, false)
	if err != nil {
		return Link{}, err
	}
	// the token issued, or the same link re-derived under a listed secret (shown again after a rotation, BUG-1001)
	if !linktoken.Matches(token, l.TokenHash) && !s.sign.Derives(token, l.ID, tp.TenantID, l.ExpiresAt) {
		return Link{}, errLinkNotFound
	}
	if l.RevokedAt != nil {
		return Link{}, errLinkRevoked
	}
	if !s.now().Before(l.ExpiresAt) {
		return Link{}, errLinkExpired
	}
	return l, nil
}

// hit counts one play attempt against the link's hourly budget (fails open when the cache is down).
func (s *service) hit(ctx context.Context, tenantID, linkID uuid.UUID, limit int) error {
	if limit <= 0 || s.d.Cache == nil {
		return nil
	}
	n, err := s.d.Cache.Incr(ctx, fmt.Sprintf("play:attempts:%s:%s", tenantID, linkID), time.Hour)
	if err != nil {
		s.d.Log.Warn("play: attempt counter unavailable; allowing request", "err", err)
		return nil
	}
	if n > int64(limit) {
		return apperr.RateLimited("too many attempts on this link; please try again later").WithMeta("retry_after", 3600)
	}
	return nil
}

// limitsFor computes the spendable amounts left for campaign c (campaign budget, tenant daily budget).
func (s *service) limitsFor(ctx context.Context, tx pgx.Tx, c Campaign, cfg Settings, now time.Time) (Limits, error) {
	lim := Limits{Budget: c.BudgetRemaining()}
	if cfg.MaxDailyBudgetMinor > 0 {
		spent, err := s.st.spentSince(ctx, tx, cfg.dayStart(now))
		if err != nil {
			return lim, err
		}
		left := max(cfg.MaxDailyBudgetMinor-spent, 0)
		lim.Daily = &left
	}
	return lim, nil
}

// ------------------------------------------------------------------------------------------------
// the public game view
// ------------------------------------------------------------------------------------------------

// Game states returned to the page.
const (
	StateReady         = "ready"
	StateAlreadyPlayed = "already_played"
	StateNotStarted    = "not_started"
	StateEnded         = "ended"
	StateInactive      = "inactive"
	StateExhausted     = "exhausted"
	StateDisabled      = "game_disabled"
)

// gameView is the data behind GET /public/v1/play/games/{token}.
type gameView struct {
	Settings       Settings
	Merchant       contracts.PublicMerchant // the seller header (BUG-0625)
	Campaign       Campaign
	Segments       []Prize // what the wheel / card can currently land on, in display order
	State          string
	PlaysUsed      int
	PlaysRemaining int
	Last           *playedResult
}

// playedResult is a finished play with its prize and voucher (for the page and for returning visitors).
type playedResult struct {
	Play    Play
	Prize   *Prize
	Voucher *Voucher
}

// ViewGame resolves a link for the public page.
func (s *service) ViewGame(ctx context.Context, token string, meta clientMeta) (gameView, error) {
	tp, err := s.verifyToken(token)
	if err != nil {
		return gameView{}, err
	}
	if err := httpx.CheckModuleFor(ctx, tp.TenantID); err != nil {
		return gameView{}, err
	}
	cfg, err := s.settings(ctx, tp.TenantID)
	if err != nil {
		return gameView{}, err
	}
	fp := s.fingerprint(tp.TenantID, meta)
	now := s.now()
	v := gameView{Settings: cfg}
	var link Link
	err = s.d.DB.InTenantReadTx(ctx, tp.TenantID, func(tx pgx.Tx) error {
		var err error
		if link, err = s.loadLink(ctx, tx, tp, token); err != nil {
			return err
		}
		if v.Campaign, err = s.st.getCampaign(ctx, tx, link.CampaignID, false); err != nil {
			return err
		}
		prizes, err := s.st.listPrizes(ctx, tx, link.CampaignID, false)
		if err != nil {
			return err
		}
		lim, err := s.limitsFor(ctx, tx, v.Campaign, cfg, now)
		if err != nil {
			return err
		}
		cands, _ := BuildCandidates(prizes, cfg.costModel(), lim)
		for _, c := range cands {
			v.Segments = append(v.Segments, c.Prize)
		}
		if v.PlaysUsed, err = s.st.countPlays(ctx, tx, link.CampaignID, link.ContactID, fp); err != nil {
			return err
		}
		if v.PlaysUsed > 0 {
			p, ok, err := s.st.lastPlay(ctx, tx, link.CampaignID, link.ContactID, fp)
			if err != nil {
				return err
			}
			if ok {
				v.Last = &playedResult{Play: p}
				if p.PrizeID != nil {
					for i := range prizes {
						if prizes[i].ID == *p.PrizeID {
							pr := prizes[i]
							v.Last.Prize = &pr
						}
					}
				}
				if p.VoucherID != nil {
					vv, err := s.st.getVoucher(ctx, tx, *p.VoucherID, false, now)
					if err != nil && !errors.Is(err, errVoucherMissing) {
						return err
					}
					if err == nil {
						v.Last.Voucher = &vv
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return gameView{}, err
	}
	if link.OpenedAt == nil {
		if err := s.d.DB.InTenantTx(ctx, tp.TenantID, func(tx pgx.Tx) error { return s.st.markLinkOpened(ctx, tx, link.ID, now) }); err != nil {
			s.d.Log.Warn("play: could not record link open", "err", err)
		}
	}
	v.Campaign.Phase = v.Campaign.PhaseAt(now)
	v.Merchant = s.merchant(ctx, tp.TenantID)
	v.PlaysRemaining = max(v.Campaign.MaxPlaysPerContact-v.PlaysUsed, 0)
	switch phase := v.Campaign.PhaseAt(now); {
	case v.PlaysRemaining == 0:
		v.State = StateAlreadyPlayed
	case phase == PhaseEnded:
		v.State = StateEnded
	case phase == PhaseScheduled:
		v.State = StateNotStarted
	case phase != PhaseLive:
		v.State = StateInactive
	case !s.d.Flags.Enabled(ctx, tp.TenantID, flagForKind(v.Campaign.Kind)):
		v.State = StateDisabled
	case len(v.Segments) == 0:
		v.State = StateExhausted
	default:
		v.State = StateReady
	}
	return v, nil
}

// ------------------------------------------------------------------------------------------------
// the play
// ------------------------------------------------------------------------------------------------

// playOutcome is the committed result of one play.
type playOutcome struct {
	Settings       Settings
	Campaign       Campaign
	Play           Play
	Prize          Prize
	Voucher        *Voucher
	Segments       []Prize
	PlaysRemaining int
}

// Play runs one game for the link's player. Everything that decides the outcome happens inside ONE
// transaction that holds the campaign row lock (FOR UPDATE): per-player limits, stock, budgets, the
// weighted draw (crypto/rand) and the writes (prize stock, spend, play, voucher, events). The client only
// animates to the returned result.
func (s *service) Play(ctx context.Context, token string, meta clientMeta) (playOutcome, error) {
	out, err := s.play(ctx, token, meta, CryptoIntn)
	if err != nil {
		s.rejected.WithLabelValues(rejectReason(err)).Inc()
		return playOutcome{}, err
	}
	outcome := OutcomeNothing
	if out.Voucher != nil {
		outcome = OutcomeWin
		s.issued.WithLabelValues(out.Voucher.Type).Inc()
	}
	s.played.WithLabelValues(out.Campaign.Kind, outcome).Inc()
	return out, nil
}

func rejectReason(err error) string {
	if e, ok := apperr.As(err); ok {
		return e.Code
	}
	return "error"
}

func (s *service) play(ctx context.Context, token string, meta clientMeta, intn IntnFunc) (playOutcome, error) {
	tp, err := s.verifyToken(token)
	if err != nil {
		return playOutcome{}, err
	}
	tenantID := tp.TenantID
	if err := httpx.CheckModuleFor(ctx, tenantID); err != nil {
		return playOutcome{}, err
	}
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return playOutcome{}, err
	}
	if err := s.hit(ctx, tenantID, tp.LinkID, cfg.MaxPlayAttemptsPerLinkPerHour); err != nil {
		return playOutcome{}, err
	}

	// Pre-flight (read-only): what the link points at. The ports below take their own connections, so
	// they run before the write transaction opens.
	var link Link
	var pre Campaign
	if err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if link, err = s.loadLink(ctx, tx, tp, token); err != nil {
			return err
		}
		pre, err = s.st.getCampaign(ctx, tx, link.CampaignID, false)
		return err
	}); err != nil {
		return playOutcome{}, err
	}
	if !s.d.Flags.Enabled(ctx, tenantID, flagForKind(pre.Kind)) {
		return playOutcome{}, errGameDisabled
	}
	if link.ContactID == nil && !cfg.AllowAnonymousPlay {
		return playOutcome{}, errContactRequired
	}
	if link.ContactID != nil && pre.Eligibility.needsContact() {
		cp, err := s.contacts()
		if err != nil {
			return playOutcome{}, err
		}
		contact, err := cp.GetContact(ctx, tenantID, *link.ContactID)
		if err != nil {
			return playOutcome{}, err
		}
		if err := s.checkEligibility(ctx, tenantID, pre.Eligibility, contact); err != nil {
			return playOutcome{}, err
		}
	}
	fp := s.fingerprint(tenantID, meta)

	var res playOutcome
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		now := s.now()
		// 1. lock order: campaign → link → (tenant daily budget) → prizes. Plays on one campaign serialise here.
		c, err := s.st.getCampaign(ctx, tx, link.CampaignID, true)
		if err != nil {
			return err
		}
		if err := c.ErrorIfNotPlayable(now); err != nil {
			return err
		}
		l, err := s.st.getLink(ctx, tx, link.ID, true)
		if err != nil {
			return err
		}
		if l.RevokedAt != nil {
			return errLinkRevoked
		}
		if !now.Before(l.ExpiresAt) {
			return errLinkExpired
		}
		// 2. per-player and per-device limits
		used, err := s.st.countPlays(ctx, tx, c.ID, l.ContactID, fp)
		if err != nil {
			return err
		}
		if used >= c.MaxPlaysPerContact {
			return errAlreadyPlayed
		}
		if cfg.MaxPlaysPerDevicePerDay > 0 {
			n, err := s.st.countPlaysByDeviceSince(ctx, tx, fp, now.Add(-24*time.Hour))
			if err != nil {
				return err
			}
			if n >= cfg.MaxPlaysPerDevicePerDay {
				return apperr.RateLimited("too many plays from this device today; please try again tomorrow").WithMeta("retry_after", 3600)
			}
		}
		// 3. candidates within stock and budgets
		if cfg.MaxDailyBudgetMinor > 0 {
			if err := s.st.lockDaily(ctx, tx, tenantID); err != nil {
				return err
			}
		}
		prizes, err := s.st.listPrizes(ctx, tx, c.ID, true)
		if err != nil {
			return err
		}
		lim, err := s.limitsFor(ctx, tx, c, cfg, now)
		if err != nil {
			return err
		}
		cands, excl := BuildCandidates(prizes, cfg.costModel(), lim)
		d, err := DrawPrize(cands, intn)
		if err != nil {
			return err
		}
		win := cands[d.Index]
		// 4. apply: stock, spend, voucher, play, link
		took, err := s.st.takePrize(ctx, tx, win.Prize.ID, now)
		if err != nil {
			return err
		}
		if !took {
			return errExhausted // cannot happen under the campaign lock; never over-award if it does
		}
		prizeWon := win.Prize
		prizeWon.AwardedCount++
		if err := s.st.applyPlayToCampaign(ctx, tx, c.ID, win.Cost, prizeWon.GivesVoucher(), now); err != nil {
			return err
		}
		playID := ids.New()
		p := Play{ID: playID, CampaignID: c.ID, LinkID: &l.ID, ContactID: l.ContactID, PrizeID: &prizeWon.ID, Outcome: OutcomeNothing,
			ExpectedCostMinor: win.Cost, Currency: c.Currency, PlayedAt: now, Audit: newAudit(cands, excl, d, lim)}
		var v *Voucher
		if prizeWon.GivesVoucher() {
			vv, err := s.issueVoucher(ctx, tx, tenantID, cfg, c, prizeWon, l.ContactID, playID, now)
			if err != nil {
				return err
			}
			v = &vv
			p.VoucherID, p.Outcome = &vv.ID, OutcomeWin
		}
		if err := s.st.insertPlay(ctx, tx, tenantID, p, fp); err != nil {
			return err
		}
		if err := s.st.bumpLinkPlayed(ctx, tx, l.ID, now); err != nil {
			return err
		}
		// 5. events (same transaction)
		if err := s.publish(ctx, tx, tenantID, EventGamePlayed, playID, gamePlayedEvent{PlayID: playID, CampaignID: c.ID, ContactID: l.ContactID,
			PrizeID: &prizeWon.ID, Outcome: p.Outcome, VoucherID: p.VoucherID, Kind: kindEvent(c.Kind)}); err != nil {
			return err
		}
		if v != nil {
			if err := s.publish(ctx, tx, tenantID, EventVoucherIssued, v.ID, s.voucherIssuedPayload(*v)); err != nil {
				return err
			}
			if err := s.scheduleTick(ctx, tx, tenantID, &v.ExpiresAt); err != nil {
				return err
			}
		}
		c.PlaysCount++
		c.SpentMinor += win.Cost
		if v != nil {
			c.AwardsCount++
		}
		visible := make([]Prize, 0, len(cands))
		for _, cd := range cands {
			visible = append(visible, cd.Prize)
		}
		res = playOutcome{Settings: cfg, Campaign: c, Play: p, Prize: prizeWon, Voucher: v, Segments: visible,
			PlaysRemaining: max(c.MaxPlaysPerContact-used-1, 0)}
		return nil
	})
	if err != nil {
		return playOutcome{}, err
	}
	res.Play.VerifiedFair = res.Play.Audit.Replay() == res.Prize.ID
	return res, nil
}

// issueVoucher creates the voucher of a won prize with a fresh, unique, human-friendly code.
func (s *service) issueVoucher(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, cfg Settings, c Campaign, p Prize,
	contactID *uuid.UUID, playID uuid.UUID, now time.Time) (Voucher, error) {
	days := cfg.DefaultVoucherValidityDays
	if p.ValidityDays != nil {
		days = *p.ValidityDays
	}
	v := Voucher{ID: ids.New(), ContactID: contactID, CampaignID: c.ID, PrizeID: &p.ID, PlayID: &playID, Type: p.Type,
		MinOrderMinor: p.MinOrderMinor, MaxDiscountMinor: p.MaxDiscountMinor, GiftProductID: p.GiftProductID, Currency: c.Currency,
		IssuedAt: now, ExpiresAt: now.Add(time.Duration(days) * 24 * time.Hour), CreatedAt: now}
	switch p.Type { // value is the discount for percent_off / amount_off; gift_product's value is its cost, not a discount
	case PrizePercentOff, PrizeAmountOff:
		v.Value = p.Value
	}
	for attempt := 0; attempt < 8; attempt++ {
		code, err := GenerateCode(cfg.VoucherCodeLength)
		if err != nil {
			return Voucher{}, apperr.Internal(err)
		}
		v.Code = code
		ok, err := s.st.insertVoucher(ctx, tx, tenantID, v)
		if err != nil {
			return Voucher{}, err
		}
		if ok {
			v.DisplayCode, v.Status = FormatCode(code), VoucherActive
			return v, nil
		}
	}
	return Voucher{}, apperr.Internal(errors.New("play: could not allocate a unique voucher code"))
}
