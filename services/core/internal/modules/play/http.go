package play

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/httpx"
)

// routes mounts the authenticated tenant API at /v1/play. Reads need play.read, every mutation (and
// seeing full voucher codes) play.campaign.manage.
func (m *Module) routes(r chi.Router) {
	read := httpx.Require(PermRead)
	manage := httpx.Require(PermManage)

	r.With(read).Get("/meta", httpx.H(m.meta))
	r.With(read).Get("/stats", httpx.H(m.overview))

	r.With(read).Get("/campaigns", httpx.H(m.listCampaigns))
	r.With(manage).Post("/campaigns", httpx.H(m.createCampaign))
	r.With(read).Get("/campaigns/{id}", httpx.H(m.getCampaign))
	r.With(manage).Patch("/campaigns/{id}", httpx.H(m.updateCampaign))
	r.With(manage).Delete("/campaigns/{id}", httpx.H(m.deleteCampaign))
	r.With(manage).Post("/campaigns/{id}/activate", httpx.H(m.transition(ActionActivate)))
	r.With(manage).Post("/campaigns/{id}/pause", httpx.H(m.transition(ActionPause)))
	r.With(manage).Post("/campaigns/{id}/end", httpx.H(m.transition(ActionEnd)))
	r.With(read).Get("/campaigns/{id}/stats", httpx.H(m.campaignStats))
	r.With(read).Post("/campaigns/{id}/simulate", httpx.H(m.simulateCampaign))

	r.With(read).Get("/campaigns/{id}/prizes", httpx.H(m.listPrizes))
	r.With(manage).Post("/campaigns/{id}/prizes", httpx.H(m.addPrize))
	r.With(manage).Patch("/campaigns/{id}/prizes/{prizeId}", httpx.H(m.updatePrize))
	r.With(manage).Delete("/campaigns/{id}/prizes/{prizeId}", httpx.H(m.deletePrize))

	r.With(manage).Post("/campaigns/{id}/links", httpx.H(m.issueLink))
	r.With(manage).Post("/links/{id}/revoke", httpx.H(m.revokeLink))

	r.With(read).Get("/plays", httpx.H(m.listPlays))
	r.With(read).Get("/vouchers", httpx.H(m.listVouchers))
	r.With(read).Get("/vouchers/{id}", httpx.H(m.getVoucher))
	r.With(manage).Post("/vouchers/{id}/void", httpx.H(m.voidVoucher))
}

// campaignDetail is a single-campaign response: unlike list rows it always carries "prizes" (possibly empty).
type campaignDetail struct {
	Campaign
	Prizes []Prize `json:"prizes"`
}

func detail(c Campaign) campaignDetail {
	ps := c.Prizes
	if ps == nil {
		ps = []Prize{}
	}
	return campaignDetail{Campaign: c, Prizes: ps}
}

func tenantOf(r *http.Request) (uuid.UUID, error) { return httpx.TenantID(r.Context()) }

// userOf returns the acting user id (nil for API keys).
func userOf(r *http.Request) *uuid.UUID {
	p, ok := httpx.PrincipalFrom(r.Context())
	if !ok || p.UserID == uuid.Nil {
		return nil
	}
	id := p.UserID
	return &id
}

// canSeeCodes reports whether the caller may see full voucher codes (bearer secrets).
func canSeeCodes(r *http.Request) bool {
	p, ok := httpx.PrincipalFrom(r.Context())
	return ok && p.Can(PermManage)
}

func (v Voucher) masked() Voucher {
	orig := v.Code
	v.Code, v.DisplayCode = MaskCode(orig), MaskCode(orig)
	return v
}

// ---- meta & overview ---------------------------------------------------------------------------

func (m *Module) meta(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	cfg, err := m.svc.settings(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{
		"kinds":         []string{KindSpinWheel, KindScratchCard},
		"statuses":      []string{StatusDraft, StatusActive, StatusPaused, StatusEnded},
		"prize_types":   []string{PrizePercentOff, PrizeAmountOff, PrizeFreeDelivery, PrizeGiftProduct, PrizeNothing},
		"settings":      cfg,
		"code_alphabet": codeAlphabet,
		"flags": map[string]bool{
			FlagSpinWheel:   m.deps.Flags.Enabled(r.Context(), tid, FlagSpinWheel),
			FlagScratchCard: m.deps.Flags.Enabled(r.Context(), tid, FlagScratchCard),
		},
		"can_see_codes": canSeeCodes(r),
	})
}

func (m *Module) overview(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	o, err := m.svc.Overview(r.Context(), tid)
	if err != nil {
		return err
	}
	return httpx.OK(w, o)
}

// ---- campaigns ---------------------------------------------------------------------------------

func (m *Module) listCampaigns(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	f := campaignFilter{Status: r.URL.Query().Get("status"), Kind: r.URL.Query().Get("kind")}
	var after pageKey
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	if has {
		f.After = &after
	}
	rows, err := m.svc.ListCampaigns(r.Context(), tid, f, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(c Campaign) any { return pageKey{At: c.CreatedAt, ID: c.ID} }))
}

func (m *Module) createCampaign(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	var in CampaignInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	c, err := m.svc.CreateCampaign(r.Context(), tid, in, userOf(r))
	if err != nil {
		return err
	}
	return httpx.Created(w, detail(c))
}

func (m *Module) getCampaign(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r, "id")
	if err != nil {
		return err
	}
	c, err := m.svc.GetCampaign(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, detail(c))
}

func (m *Module) updateCampaign(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r, "id")
	if err != nil {
		return err
	}
	var in CampaignPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	c, err := m.svc.UpdateCampaign(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, detail(c))
}

func (m *Module) deleteCampaign(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r, "id")
	if err != nil {
		return err
	}
	if err := m.svc.DeleteCampaign(r.Context(), tid, id); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

func (m *Module) transition(action string) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		tid, id, err := tenantAndID(r, "id")
		if err != nil {
			return err
		}
		c, err := m.svc.Transition(r.Context(), tid, id, action)
		if err != nil {
			return err
		}
		return httpx.OK(w, detail(c))
	}
}

func (m *Module) campaignStats(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r, "id")
	if err != nil {
		return err
	}
	st, err := m.svc.CampaignStats(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, st)
}

// maxTenantSimulationN caps the console's simulation (the ops action allows maxSimulationN): a read-only
// role can run it, so it stays a sub-second draw.
const maxTenantSimulationN = 100000

// simulateCampaign is POST /campaigns/{id}/simulate {n?, respect_limits?}: the same Monte-Carlo fairness
// check as the ops action play.simulate_distribution, for the merchant's console. Writes nothing.
func (m *Module) simulateCampaign(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r, "id")
	if err != nil {
		return err
	}
	var in struct {
		N             int  `json:"n"`
		RespectLimits bool `json:"respect_limits"`
	}
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	if in.N == 0 {
		in.N = 10000
	}
	if in.N < 1 || in.N > maxTenantSimulationN {
		return apperr.Invalid("validation failed", apperr.Field("n", "out_of_range", "n must be between 1 and 100000"))
	}
	res, err := m.svc.Simulate(r.Context(), tid, id, in.N, in.RespectLimits)
	if err != nil {
		return err
	}
	return httpx.OK(w, res)
}

func tenantAndID(r *http.Request, param string) (uuid.UUID, uuid.UUID, error) {
	tid, err := tenantOf(r)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	id, err := httpx.URLParamUUID(r, param)
	return tid, id, err
}

// ---- prizes ------------------------------------------------------------------------------------

func (m *Module) listPrizes(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r, "id")
	if err != nil {
		return err
	}
	ps, err := m.svc.ListPrizes(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, map[string]any{"data": ps})
}

func (m *Module) addPrize(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r, "id")
	if err != nil {
		return err
	}
	var in PrizeInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	p, err := m.svc.AddPrize(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.Created(w, p)
}

func (m *Module) updatePrize(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r, "id")
	if err != nil {
		return err
	}
	pid, err := httpx.URLParamUUID(r, "prizeId")
	if err != nil {
		return err
	}
	var in PrizePatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	p, err := m.svc.UpdatePrize(r.Context(), tid, id, pid, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, p)
}

func (m *Module) deletePrize(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r, "id")
	if err != nil {
		return err
	}
	pid, err := httpx.URLParamUUID(r, "prizeId")
	if err != nil {
		return err
	}
	if err := m.svc.DeletePrize(r.Context(), tid, id, pid); err != nil {
		return err
	}
	return httpx.NoContent(w)
}

// ---- links -------------------------------------------------------------------------------------

func (m *Module) issueLink(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r, "id")
	if err != nil {
		return err
	}
	var in IssueLinkInput
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	l, err := m.svc.IssueLink(r.Context(), tid, id, in, ViaAPI, userOf(r))
	if err != nil {
		return err
	}
	if l.Reused {
		return httpx.OK(w, l)
	}
	return httpx.Created(w, l)
}

// ---- plays & vouchers --------------------------------------------------------------------------

func (m *Module) listPlays(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	f := playFilter{Outcome: r.URL.Query().Get("outcome")}
	if f.CampaignID, err = httpx.QueryUUID(r, "campaign_id"); err != nil {
		return err
	}
	if f.ContactID, err = httpx.QueryUUID(r, "contact_id"); err != nil {
		return err
	}
	if f.Outcome != "" && f.Outcome != OutcomeWin && f.Outcome != OutcomeNothing {
		return apperr.Invalid("validation failed", apperr.Field("outcome", "invalid", "outcome must be win or nothing"))
	}
	var after pageKey
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	if has {
		f.After = &after
	}
	rows, err := m.svc.ListPlays(r.Context(), tid, f, limit+1)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(p Play) any { return pageKey{At: p.PlayedAt, ID: p.ID} }))
}

func (m *Module) listVouchers(w http.ResponseWriter, r *http.Request) error {
	tid, err := tenantOf(r)
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	f := voucherFilter{Status: r.URL.Query().Get("status"), Code: strings.TrimSpace(r.URL.Query().Get("code"))}
	if f.Code != "" && !canSeeCodes(r) {
		// an exact-match search would let a read-only role rebuild the masked codes character by character
		return apperr.Forbidden("code_search_forbidden", "searching by voucher code needs "+PermManage)
	}
	if f.CampaignID, err = httpx.QueryUUID(r, "campaign_id"); err != nil {
		return err
	}
	if f.ContactID, err = httpx.QueryUUID(r, "contact_id"); err != nil {
		return err
	}
	var after pageKey
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	if has {
		f.After = &after
	}
	rows, err := m.svc.ListVouchers(r.Context(), tid, f, limit+1)
	if err != nil {
		return err
	}
	if !canSeeCodes(r) {
		for i := range rows {
			rows[i] = rows[i].masked()
		}
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(v Voucher) any { return pageKey{At: v.CreatedAt, ID: v.ID} }))
}

func (m *Module) getVoucher(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r, "id")
	if err != nil {
		return err
	}
	v, err := m.svc.GetVoucherAdmin(r.Context(), tid, id)
	if err != nil {
		return err
	}
	if !canSeeCodes(r) {
		v = v.masked()
	}
	return httpx.OK(w, v)
}

func (m *Module) voidVoucher(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r, "id")
	if err != nil {
		return err
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength != 0 {
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
	}
	v, err := m.svc.VoidVoucher(r.Context(), tid, id, in.Reason, userOf(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, v)
}

func (m *Module) revokeLink(w http.ResponseWriter, r *http.Request) error {
	tid, id, err := tenantAndID(r, "id")
	if err != nil {
		return err
	}
	l, err := m.svc.RevokeLink(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, l)
}
