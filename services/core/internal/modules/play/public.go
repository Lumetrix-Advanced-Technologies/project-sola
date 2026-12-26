package play

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// publicRoutes mounts the unauthenticated game API at /public/v1/play. The tenant comes from the signed
// link token (never from the URL or body); every response is private and uncacheable.
func (m *Module) publicRoutes(r chi.Router) {
	r.Use(noStore)
	r.Get("/games/{token}", httpx.H(m.publicGame))
	r.Post("/games/{token}/play", httpx.H(m.publicPlay))
}

func noStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		next.ServeHTTP(w, r)
	})
}

func metaOf(r *http.Request) clientMeta {
	return clientMeta{IP: httpx.ClientIP(r.Context()), UserAgent: r.UserAgent()}
}

// ---- wire types --------------------------------------------------------------------------------

// PublicPrize is a wheel segment / scratch outcome as the page sees it. Weights, stock and costs are
// never exposed.
type PublicPrize struct {
	ID               uuid.UUID `json:"id"`
	Index            int       `json:"index"` // position on the wheel; the client animates to the winner's index
	Label            string    `json:"label"`
	LabelBN          string    `json:"label_bn"`
	Type             PrizeType `json:"type"`
	Value            int64     `json:"value"` // percent_off: basis points; amount_off: minor units
	MinOrderMinor    int64     `json:"min_order_minor"`
	MaxDiscountMinor *int64    `json:"max_discount_minor,omitempty"`
	ValidityDays     int       `json:"validity_days"`
	Color            string    `json:"color"`
}

// PublicCampaign is the page's campaign header.
type PublicCampaign struct {
	ID       uuid.UUID    `json:"id"`
	Kind     CampaignKind `json:"kind"`
	Name     string       `json:"name"`
	NameBN   string       `json:"name_bn"`
	StartsAt *time.Time   `json:"starts_at"`
	EndsAt   *time.Time   `json:"ends_at"`
	Theme    Theme        `json:"theme"`
}

// PublicVoucher is the customer's voucher. The code is a bearer secret shown to the link holder only.
type PublicVoucher struct {
	Code          string                `json:"code"`
	DisplayCode   string                `json:"display_code"`
	Type          contracts.VoucherType `json:"type"`
	Value         int64                 `json:"value"`
	MinOrderMinor int64                 `json:"min_order_minor"`
	Currency      string                `json:"currency"`
	ExpiresAt     time.Time             `json:"expires_at"`
}

// PublicResult is the outcome of a play (and what a returning visitor sees again).
type PublicResult struct {
	PlayID       uuid.UUID      `json:"play_id"`
	Outcome      PlayOutcome    `json:"outcome"`
	Prize        *PublicPrize   `json:"prize"`
	SegmentIndex int            `json:"segment_index"` // index of the prize in the segments list, -1 when it is not shown any more
	VoucherCode  *string        `json:"voucher_code,omitempty"`
	ExpiresAt    *time.Time     `json:"expires_at,omitempty"`
	Voucher      *PublicVoucher `json:"voucher,omitempty"`
	PlayedAt     time.Time      `json:"played_at"`
}

// PublicGame is GET /public/v1/play/games/{token}.
type PublicGame struct {
	// Merchant is the seller header, the same one the shop's checkout pages show (name, colour and the "Powered by
	// owletly" footer choice, BUG-0625); campaign.theme's brand_name, logo_url and primary override it on this page.
	Merchant       contracts.PublicMerchant `json:"merchant" ts:"?"`
	Campaign       PublicCampaign           `json:"campaign"`
	Segments       []PublicPrize            `json:"segments"`
	State          string                   `json:"state" ts:"GameState"`
	CanPlay        bool                     `json:"can_play"`
	PlaysRemaining int                      `json:"plays_remaining"`
	Result         *PublicResult            `json:"result,omitempty"`
}

// PublicPlay is POST /public/v1/play/games/{token}/play.
type PublicPlay struct {
	PublicResult
	PlaysRemaining int `json:"plays_remaining"`
}

func (s *service) publicPrize(p Prize, index int, cfg Settings) PublicPrize {
	days := cfg.DefaultVoucherValidityDays
	if p.ValidityDays != nil {
		days = *p.ValidityDays
	}
	val := int64(0)
	if p.Type == PrizePercentOff || p.Type == PrizeAmountOff {
		val = p.Value
	}
	return PublicPrize{ID: p.ID, Index: index, Label: p.Label, LabelBN: p.LabelBN, Type: p.Type, Value: val, MinOrderMinor: p.MinOrderMinor,
		MaxDiscountMinor: p.MaxDiscountMinor, ValidityDays: days, Color: p.Color}
}

func indexOf(segs []Prize, id uuid.UUID) int {
	for i, p := range segs {
		if p.ID == id {
			return i
		}
	}
	return -1
}

func (s *service) publicResult(play Play, prize *Prize, v *Voucher, segs []Prize, cfg Settings) PublicResult {
	r := PublicResult{PlayID: play.ID, Outcome: play.Outcome, SegmentIndex: -1, PlayedAt: play.PlayedAt}
	if prize != nil {
		idx := indexOf(segs, prize.ID)
		pp := s.publicPrize(*prize, max(idx, 0), cfg)
		r.Prize, r.SegmentIndex = &pp, idx
	}
	if v != nil {
		code := v.Code
		exp := v.ExpiresAt
		r.VoucherCode, r.ExpiresAt = &code, &exp
		r.Voucher = &PublicVoucher{Code: v.Code, DisplayCode: FormatCode(v.Code), Type: v.Type, Value: v.Value, MinOrderMinor: v.MinOrderMinor,
			Currency: v.Currency, ExpiresAt: v.ExpiresAt}
	}
	return r
}

// ---- handlers ----------------------------------------------------------------------------------

func (m *Module) publicGame(w http.ResponseWriter, r *http.Request) error {
	v, err := m.svc.ViewGame(r.Context(), chi.URLParam(r, "token"), metaOf(r))
	if err != nil {
		return err
	}
	c := v.Campaign
	out := PublicGame{
		Merchant: v.Merchant,
		Campaign: PublicCampaign{ID: c.ID, Kind: c.Kind, Name: c.Name, NameBN: c.NameBN, StartsAt: c.StartsAt, EndsAt: c.EndsAt, Theme: c.Theme},
		Segments: make([]PublicPrize, 0, len(v.Segments)),
		State:    v.State, CanPlay: v.State == StateReady, PlaysRemaining: v.PlaysRemaining,
	}
	for i, p := range v.Segments {
		out.Segments = append(out.Segments, m.svc.publicPrize(p, i, v.Settings))
	}
	if v.Last != nil {
		res := m.svc.publicResult(v.Last.Play, v.Last.Prize, v.Last.Voucher, v.Segments, v.Settings)
		out.Result = &res
	}
	return httpx.OK(w, out)
}

func (m *Module) publicPlay(w http.ResponseWriter, r *http.Request) error {
	o, err := m.svc.Play(r.Context(), chi.URLParam(r, "token"), metaOf(r))
	if err != nil {
		return err
	}
	prize := o.Prize
	return httpx.OK(w, PublicPlay{PublicResult: m.svc.publicResult(o.Play, &prize, o.Voucher, o.Segments, o.Settings), PlaysRemaining: o.PlaysRemaining})
}
