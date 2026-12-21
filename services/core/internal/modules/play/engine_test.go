package play_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/modules/play"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type gameState struct {
	State          string `json:"state"`
	CanPlay        bool   `json:"can_play"`
	PlaysRemaining int    `json:"plays_remaining"`
	Segments       []struct {
		ID    uuid.UUID `json:"id"`
		Label string    `json:"label"`
	} `json:"segments"`
	Result *playResult `json:"result"`
}

func (h *harness) game(token string, headers ...string) gameState {
	h.t.Helper()
	rec := h.publicGame(token, headers...)
	testkit.Status(h.t, rec, 200)
	return testkit.JSON[gameState](h.t, rec)
}

func (h *harness) prizesOf(c campaignView) []play.Prize {
	h.t.Helper()
	return api[struct{ Data []play.Prize }](h, "GET", "/campaigns/"+c.ID.String()+"/prizes", nil, 200).Data
}

func (h *harness) stats(c campaignView) play.CampaignStats {
	h.t.Helper()
	return api[play.CampaignStats](h, "GET", "/campaigns/"+c.ID.String()+"/stats", nil, 200)
}

// Plays run concurrently: the stock of a limited prize is never over-awarded, whatever the interleaving.
func TestStockIsNeverOverAwardedUnderConcurrency(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil,
		prizeSpec{"label": "৳200 off", "type": "amount_off", "value": 20000, "weight": 1000000, "max_awards": 3},
		nothing(1))
	const players = 24
	tokens := make([]string, players)
	for i := range tokens {
		tokens[i] = h.link(c.ID, h.person(fmt.Sprintf("P%d", i)).ID).Token
	}
	var wg sync.WaitGroup
	var won, nothingWon, failed atomic.Int32
	for _, tok := range tokens {
		wg.Add(1)
		go func(tok string) {
			defer wg.Done()
			rec := h.publicPlay(tok)
			if rec.Code != 200 {
				failed.Add(1)
				t.Errorf("play failed: %d %s", rec.Code, rec.Body)
				return
			}
			var r playResult
			_ = json.Unmarshal(rec.Body.Bytes(), &r)
			if r.Outcome == "win" {
				won.Add(1)
			} else {
				nothingWon.Add(1)
			}
		}(tok)
	}
	wg.Wait()
	if won.Load() != 3 || nothingWon.Load() != players-3 || failed.Load() != 0 {
		t.Fatalf("wins=%d nothing=%d failed=%d, want 3 / %d / 0", won.Load(), nothingWon.Load(), failed.Load(), players-3)
	}
	ps := h.prizesOf(c)
	if ps[0].AwardedCount != 3 || ps[0].Available || ps[1].AwardedCount != players-3 {
		t.Fatalf("counters: %+v", ps)
	}
	st := h.stats(c)
	if st.Plays != players || st.Wins != 3 || st.Vouchers.Issued != 3 || st.Distribution[0].Remaining == nil || *st.Distribution[0].Remaining != 0 {
		t.Fatalf("stats: %+v", st)
	}
	// every voucher code is unique
	codes := map[string]bool{}
	for _, v := range api[page[play.Voucher]](h, "GET", "/vouchers?limit=100", nil, 200).Data {
		if codes[v.Code] {
			t.Fatalf("duplicate code %s", v.Code)
		}
		codes[v.Code] = true
	}
	if len(codes) != 3 {
		t.Fatalf("%d vouchers", len(codes))
	}
}

func TestOneLinkPlaysOnceEvenWhenHammered(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil, amountOff("৳50 off", 5000, 1))
	l := h.link(c.ID, h.person("Rina").ID)
	var wg sync.WaitGroup
	var ok, conflict atomic.Int32
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := h.publicPlay(l.Token)
			switch {
			case rec.Code == 200:
				ok.Add(1)
			case rec.Code == 409 && testkit.ProblemCode(rec) == "already_played":
				conflict.Add(1)
			default:
				t.Errorf("unexpected %d %s", rec.Code, rec.Body)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 1 || conflict.Load() != 9 {
		t.Fatalf("ok=%d conflict=%d", ok.Load(), conflict.Load())
	}
	if st := h.stats(c); st.Plays != 1 || st.Vouchers.Issued != 1 {
		t.Fatalf("stats: %+v", st)
	}
}

// Idempotency-Key makes a retried tap replay the stored response instead of hitting "already played".
func TestRetriedPlayReplaysTheStoredResult(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil, amountOff("৳50 off", 5000, 1))
	l := h.link(c.ID, h.person("Rina").ID)
	first := h.publicPlay(l.Token, "Idempotency-Key", "tap-1")
	testkit.Status(t, first, 200)
	again := h.publicPlay(l.Token, "Idempotency-Key", "tap-1")
	testkit.Status(t, again, 200)
	if again.Header().Get("Idempotent-Replayed") != "true" || again.Body.String() != first.Body.String() {
		t.Fatalf("replay: %q\n%s\nvs\n%s", again.Header().Get("Idempotent-Replayed"), again.Body, first.Body)
	}
	if st := h.stats(c); st.Plays != 1 {
		t.Fatalf("plays: %d", st.Plays)
	}
}

func TestCampaignBudgetGatesExpensivePrizes(t *testing.T) {
	h := setup(t)
	// ৳300 of expected-cost budget; the ৳100 prize dominates the weights
	c := h.liveCampaign(map[string]any{"budget_minor": 30000},
		prizeSpec{"label": "৳100 off", "type": "amount_off", "value": 10000, "weight": 1000000},
		nothing(1))
	for i := 0; i < 8; i++ {
		r := h.mustPlay(h.link(c.ID, h.person(fmt.Sprintf("P%d", i)).ID).Token)
		wantWin := i < 3
		if (r.Outcome == "win") != wantWin {
			t.Fatalf("play %d: outcome %s (budget allows exactly 3 awards)", i, r.Outcome)
		}
	}
	cv := api[campaignView](h, "GET", "/campaigns/"+c.ID.String(), nil, 200)
	if cv.SpentMinor != 30000 || cv.PlaysCount != 8 || cv.AwardsCount != 3 {
		t.Fatalf("counters: spent=%d plays=%d awards=%d", cv.SpentMinor, cv.PlaysCount, cv.AwardsCount)
	}
	st := h.stats(c)
	if st.Cost.BudgetUsedBP == nil || *st.Cost.BudgetUsedBP != 10000 || st.Cost.ExpectedSpentMinor != 30000 || st.Cost.BudgetMinor == nil {
		t.Fatalf("cost stats: %+v", st.Cost)
	}
	// the audit of the last play says why the expensive prize was not drawable
	plays := api[page[play.Play]](h, "GET", "/plays?campaign_id="+c.ID.String()+"&limit=1", nil, 200).Data
	if len(plays) != 1 || len(plays[0].Audit.Excluded) != 1 || plays[0].Audit.Excluded[0].Reason != play.ExclBudget || len(plays[0].Audit.Candidates) != 1 {
		t.Fatalf("audit of the last play: %+v", plays)
	}
	if plays[0].Audit.BudgetRemainingMinor == nil || *plays[0].Audit.BudgetRemainingMinor != 0 {
		t.Fatalf("recorded budget: %+v", plays[0].Audit)
	}
	// the wheel no longer shows the unaffordable segment; the page says what is left
	g := h.game(h.link(c.ID, h.person("Late").ID).Token)
	if len(g.Segments) != 1 || g.Segments[0].Label != "Try again" || g.State != "ready" {
		t.Fatalf("game after the budget ran out: %+v", g)
	}
	// raising the budget brings the prize back
	api[campaignView](h, "PATCH", "/campaigns/"+c.ID.String(), map[string]any{"budget_minor": 40000}, 200)
	if g := h.game(h.link(c.ID, h.person("Later").ID).Token); len(g.Segments) != 2 {
		t.Fatalf("segments after raising the budget: %+v", g.Segments)
	}
	// budget 0 = only free prizes; null = unlimited
	api[campaignView](h, "PATCH", "/campaigns/"+c.ID.String(), map[string]any{"budget_minor": 0}, 200)
	if g := h.game(h.link(c.ID, h.person("Zero").ID).Token); len(g.Segments) != 1 {
		t.Fatalf("segments with a zero budget: %+v", g.Segments)
	}
	api[campaignView](h, "PATCH", "/campaigns/"+c.ID.String(), map[string]any{"budget_minor": nil}, 200)
	if g := h.game(h.link(c.ID, h.person("Free").ID).Token); len(g.Segments) != 2 {
		t.Fatalf("segments with an unlimited budget: %+v", g.Segments)
	}
}

func TestDailyBudgetIsSharedAcrossCampaignsAndResetsAtDhakaMidnight(t *testing.T) {
	h := setup(t)
	h.setSettings(map[string]any{"max_daily_budget_minor": 20000})
	pr := []prizeSpec{{"label": "৳100 off", "type": "amount_off", "value": 10000, "weight": 1000000}, nothing(1)}
	a, b := h.liveCampaign(map[string]any{"name": "A"}, pr...), h.liveCampaign(map[string]any{"name": "B"}, pr...)
	wins := func() int {
		n := 0
		for i := 0; i < 4; i++ {
			for _, c := range []campaignView{a, b} {
				if h.mustPlay(h.link(c.ID, h.person(fmt.Sprintf("%s%d", c.Name, i)).ID).Token).Outcome == "win" {
					n++
				}
			}
		}
		return n
	}
	if n := wins(); n != 2 {
		t.Fatalf("day 1: %d awards across both campaigns, the daily cap allows exactly 2", n)
	}
	ov := api[play.OverviewStats](h, "GET", "/stats", nil, 200)
	if ov.SpentTodayMin != 20000 || ov.DailyBudget != 20000 || ov.PlaysToday != 8 || ov.WinsToday != 2 || ov.Campaigns["active"] != 2 {
		t.Fatalf("overview: %+v", ov)
	}
	// 10:00 Dhaka → next morning: a new day, a fresh allowance
	h.advance(24 * time.Hour)
	if n := wins(); n != 2 {
		t.Fatalf("day 2: %d awards", n)
	}
	// concurrently, too: the advisory lock keeps the cap exact across campaigns
	h.advance(24 * time.Hour)
	var wg sync.WaitGroup
	var won atomic.Int32
	for i := 0; i < 12; i++ {
		tok := h.link([]campaignView{a, b}[i%2].ID, h.person(fmt.Sprintf("C%d", i)).ID).Token
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := h.publicPlay(tok); r.Code == 200 && strings.Contains(r.Body.String(), `"outcome":"win"`) {
				won.Add(1)
			}
		}()
	}
	wg.Wait()
	if won.Load() != 2 {
		t.Fatalf("concurrent day 3: %d awards, want exactly 2", won.Load())
	}
}

func TestAuditTrailReplaysEveryPlay(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(map[string]any{"max_plays_per_contact": 5})
	l := h.link(c.ID, h.person("Rina").ID)
	for i := 0; i < 5; i++ {
		h.mustPlay(l.Token)
	}
	plays := api[page[play.Play]](h, "GET", "/plays?campaign_id="+c.ID.String(), nil, 200).Data
	if len(plays) != 5 {
		t.Fatalf("%d plays", len(plays))
	}
	for _, p := range plays {
		var sum int64
		for _, cand := range p.Audit.Candidates {
			sum += int64(cand.Weight)
		}
		if !p.VerifiedFair || p.Audit.Replay() != *p.PrizeID || sum != p.Audit.TotalWeight || p.Audit.Roll < 0 || p.Audit.Roll >= sum || p.Audit.Algo != play.AuditAlgo {
			t.Fatalf("play %s is not replayable: %+v", p.ID, p.Audit)
		}
		if (p.Outcome == "win") != (p.VoucherID != nil) || p.LinkID == nil || p.ContactID == nil {
			t.Fatalf("play record: %+v", p)
		}
	}
	// filters
	if n := len(api[page[play.Play]](h, "GET", "/plays?outcome=win", nil, 200).Data); n != int(h.stats(c).Wins) {
		t.Fatalf("win filter: %d", n)
	}
	h.problem("GET", "/v1/play/plays?outcome=maybe", h.owner, nil, 400, "validation_failed")
	if n := len(api[page[play.Play]](h, "GET", "/plays?contact_id="+uuid.NewString(), nil, 200).Data); n != 0 {
		t.Fatalf("contact filter: %d", n)
	}
	// stored audit is tamper-evident to a human: the roll recorded with each play is what produced the prize
	var rolls []int64
	for _, p := range plays {
		rolls = append(rolls, p.Audit.Roll)
	}
	distinct := map[int64]bool{}
	for _, r := range rolls {
		distinct[r] = true
	}
	if len(distinct) < 2 {
		t.Fatalf("five plays rolled the same number: %v", rolls)
	}
}

func TestSeveralPlaysPerContact(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(map[string]any{"max_plays_per_contact": 3}, amountOff("৳50 off", 5000, 1))
	rina := h.person("Rina")
	l := h.link(c.ID, rina.ID)
	for i, want := range []int{2, 1, 0} {
		g := h.game(l.Token)
		if g.State != "ready" || g.PlaysRemaining != 3-i {
			t.Fatalf("before play %d: %+v", i, g)
		}
		if r := h.mustPlay(l.Token); r.PlaysRemaining != want {
			t.Fatalf("play %d: remaining %d, want %d", i, r.PlaysRemaining, want)
		}
	}
	h.problem("POST", "/public/v1/play/games/"+l.Token+"/play", "", nil, 409, "already_played")
	if g := h.game(l.Token); g.State != "already_played" || g.Result == nil || g.Result.VoucherCode == nil {
		t.Fatalf("after the last play: %+v", g)
	}
	if st := h.stats(c); st.Plays != 3 || st.UniqueContacts != 1 || st.Vouchers.Issued != 3 {
		t.Fatalf("stats: %+v", st)
	}
	// re-issuing hands back the same link, so asking for another one does not buy more plays
	if again := api[linkView](h, "POST", "/campaigns/"+c.ID.String()+"/links", map[string]any{"contact_id": rina.ID}, 200); again.Token != l.Token {
		t.Fatalf("a new link was minted for a contact who already has a live one")
	}
}

func TestPublicPageStatesFollowTheCampaignWindow(t *testing.T) {
	h := setup(t)
	now := h.env.Clock.Now()
	c := h.campaign(map[string]any{"starts_at": now.Add(time.Hour).Format(time.RFC3339), "ends_at": now.Add(5 * time.Hour).Format(time.RFC3339)},
		amountOff("৳50 off", 5000, 1))
	l := h.link(c.ID, h.person("Rina").ID)
	late := h.link(c.ID, h.person("Late").ID) // links outlive the campaign window so winners can still see their prize
	state := func() string { return h.game(l.Token).State }

	if state() != "inactive" { // a draft is not shown as upcoming
		t.Fatalf("draft: %s", state())
	}
	h.activate(c.ID)
	if state() != "not_started" {
		t.Fatalf("scheduled: %s", state())
	}
	h.problem("POST", "/public/v1/play/games/"+l.Token+"/play", "", nil, 409, "campaign_not_started")

	h.advance(2 * time.Hour)
	if g := h.game(l.Token); g.State != "ready" || !g.CanPlay {
		t.Fatalf("open: %+v", g)
	}
	api[campaignView](h, "POST", "/campaigns/"+c.ID.String()+"/pause", nil, 200)
	if state() != "inactive" {
		t.Fatalf("paused: %s", state())
	}
	h.problem("POST", "/public/v1/play/games/"+l.Token+"/play", "", nil, 409, "campaign_not_active")
	h.activate(c.ID)

	r := h.mustPlay(l.Token)
	// the window closes (the tick has not run yet): still unplayable, and the winner keeps seeing their prize
	h.advance(4 * time.Hour)
	if g := h.game(l.Token); g.State != "already_played" || g.Result == nil || *g.Result.VoucherCode != *r.VoucherCode {
		t.Fatalf("after the window: %+v", g)
	}
	// someone who never played sees the campaign as ended
	if g := h.game(late.Token); g.State != "ended" || g.CanPlay {
		t.Fatalf("a latecomer: %+v", g)
	}
	h.problem("POST", "/public/v1/play/games/"+late.Token+"/play", "", nil, 409, "campaign_ended")
}

func TestExhaustedCampaignRefusesWithoutConsumingAPlay(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil, prizeSpec{"label": "Last one", "type": "amount_off", "value": 5000, "weight": 1, "max_awards": 1})
	first := h.link(c.ID, h.person("First").ID)
	second := h.link(c.ID, h.person("Second").ID)
	if r := h.mustPlay(first.Token); r.Outcome != "win" {
		t.Fatalf("first: %+v", r)
	}
	if g := h.game(second.Token); g.State != "exhausted" || g.CanPlay || len(g.Segments) != 0 {
		t.Fatalf("exhausted page: %+v", g)
	}
	h.problem("POST", "/public/v1/play/games/"+second.Token+"/play", "", nil, 409, "campaign_exhausted")
	st := h.stats(c)
	if st.Plays != 1 || st.Wins != 1 {
		t.Fatalf("a refused play was recorded: %+v", st)
	}
	// restocking brings the campaign back, and the refused contact can still play
	ps := h.prizesOf(c)
	api[play.Prize](h, "PATCH", "/campaigns/"+c.ID.String()+"/prizes/"+ps[0].ID.String(), map[string]any{"max_awards": 2}, 200)
	if r := h.mustPlay(second.Token); r.Outcome != "win" {
		t.Fatalf("after restock: %+v", r)
	}
}

func TestLinkFailuresAreUniform(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil, amountOff("৳50 off", 5000, 1))
	l := h.link(c.ID, h.person("Rina").ID)

	for name, tok := range map[string]string{
		"garbage":   "not-a-token",
		"empty-ish": strings.Repeat("A", len(l.Token)),
		"tampered":  l.Token[:len(l.Token)-1] + map[bool]string{true: "B", false: "A"}[l.Token[len(l.Token)-1] == 'A'],
	} {
		for _, rec := range []*httptest.ResponseRecorder{h.publicGame(tok), h.publicPlay(tok)} {
			if rec.Code != 404 || testkit.ProblemCode(rec) != "link_not_found" {
				t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
			}
		}
	}
	h.advance(73 * time.Hour)
	for _, rec := range []*httptest.ResponseRecorder{h.publicGame(l.Token), h.publicPlay(l.Token)} {
		if rec.Code != 404 || testkit.ProblemCode(rec) != "link_expired" {
			t.Errorf("expired: %d %s", rec.Code, rec.Body)
		}
	}
}

func TestKillSwitchAndModuleDisableStopPublicPlay(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil, amountOff("৳50 off", 5000, 1))
	l := h.link(c.ID, h.person("Rina").ID)
	tenancy := h.env.Deps.Platform.Tenancy
	if err := tenancy.SetModuleEnabled(t.Context(), h.env.Tenant, "play", false, "test"); err != nil {
		t.Fatal(err)
	}
	for _, rec := range []*httptest.ResponseRecorder{h.publicGame(l.Token), h.publicPlay(l.Token)} {
		if rec.Code != 403 || testkit.ProblemCode(rec) != "module_disabled" {
			t.Errorf("disabled: %d %s", rec.Code, rec.Body)
		}
	}
	if err := tenancy.SetModuleEnabled(t.Context(), h.env.Tenant, "play", true, "test"); err != nil {
		t.Fatal(err)
	}
	tid := h.env.Tenant
	if _, err := tenancy.Kill(t.Context(), "play", &tid, "incident", "test"); err != nil {
		t.Fatal(err)
	}
	if rec := h.publicPlay(l.Token); rec.Code != 503 || testkit.ProblemCode(rec) != "module_killed" {
		t.Errorf("killed: %d %s", rec.Code, rec.Body)
	}
	if _, err := tenancy.Revive(t.Context(), "play", &tid); err != nil {
		t.Fatal(err)
	}
	h.mustPlay(l.Token)
}

func TestDeviceLimitStopsLinkFarming(t *testing.T) {
	h := setup(t)
	h.setSettings(map[string]any{"max_plays_per_device_per_day": 2})
	c := h.liveCampaign(nil, amountOff("৳50 off", 5000, 1))
	play := func(name, ua string) *httptest.ResponseRecorder {
		return h.publicPlay(h.link(c.ID, h.person(name).ID).Token, "User-Agent", ua)
	}
	testkit.Status(t, play("A", "phone-1"), 200)
	testkit.Status(t, play("B", "phone-1"), 200)
	rec := play("C", "phone-1")
	if rec.Code != 429 || testkit.ProblemCode(rec) != "rate_limited" {
		t.Fatalf("third play from one device: %d %s", rec.Code, rec.Body)
	}
	testkit.Status(t, play("D", "phone-2"), 200) // another device is fine
	if st := h.stats(c); st.Plays != 3 {
		t.Fatalf("plays: %d", st.Plays)
	}
	h.advance(25 * time.Hour) // the window slides
	testkit.Status(t, play("E", "phone-1"), 200)
	h.setSettings(map[string]any{"max_plays_per_device_per_day": 0}) // 0 = off
	for i := 0; i < 5; i++ {
		testkit.Status(t, play(fmt.Sprintf("F%d", i), "phone-1"), 200)
	}
}

func TestLinkAttemptThrottle(t *testing.T) {
	h := setup(t)
	h.setSettings(map[string]any{"max_play_attempts_per_link_per_hour": 3})
	c := h.liveCampaign(nil, amountOff("৳50 off", 5000, 1))
	l := h.link(c.ID, h.person("Rina").ID)
	h.mustPlay(l.Token)
	for i := 0; i < 2; i++ {
		h.problem("POST", "/public/v1/play/games/"+l.Token+"/play", "", nil, 409, "already_played")
	}
	h.problem("POST", "/public/v1/play/games/"+l.Token+"/play", "", nil, 429, "rate_limited")
	// reading the page is never throttled
	h.game(l.Token)
}

func TestAnonymousPlay(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil, amountOff("৳50 off", 5000, 1))
	id := c.ID.String()
	h.problem("POST", "/v1/play/campaigns/"+id+"/links", h.owner, map[string]any{}, 422, "contact_required")
	h.setSettings(map[string]any{"allow_anonymous_play": true})
	shared := api[linkView](h, "POST", "/campaigns/"+id+"/links", map[string]any{}, 201)
	again := api[linkView](h, "POST", "/campaigns/"+id+"/links", map[string]any{}, 201) // shareable links are not deduplicated
	if shared.Token == again.Token {
		t.Fatal("two shareable links with one token")
	}
	// each device plays once on the shared link
	phone1 := func(rec func(string, ...string) *httptest.ResponseRecorder) *httptest.ResponseRecorder {
		return rec(shared.Token, "User-Agent", "phone-1")
	}
	testkit.Status(t, phone1(h.publicPlay), 200)
	if rec := h.publicPlay(shared.Token, "User-Agent", "phone-1"); rec.Code != 409 || testkit.ProblemCode(rec) != "already_played" { // same device
		t.Fatalf("same device again: %d %s", rec.Code, rec.Body)
	}
	if rec := h.publicPlay(shared.Token, "User-Agent", "phone-2"); rec.Code != 200 {
		t.Fatalf("second device: %d %s", rec.Code, rec.Body)
	}
	// phone-1 sees its own result again, phone-2's is not leaked to it
	g1 := h.game(shared.Token, "User-Agent", "phone-1")
	if g1.State != "already_played" || g1.Result == nil {
		t.Fatalf("phone-1: %+v", g1)
	}
	if g3 := h.game(shared.Token, "User-Agent", "phone-3"); g3.State != "ready" || g3.Result != nil {
		t.Fatalf("a fresh device sees someone else's result: %+v", g3)
	}
	// the vouchers are bearer vouchers: any customer can use them
	vs := api[page[play.Voucher]](h, "GET", "/vouchers", nil, 200).Data
	if len(vs) != 2 || vs[0].ContactID != nil {
		t.Fatalf("vouchers: %+v", vs)
	}
	// turning anonymous play off later stops playing on shared links
	h.setSettings(map[string]any{"allow_anonymous_play": false})
	rec := h.publicPlay(shared.Token, "User-Agent", "phone-9")
	if rec.Code != 422 || testkit.ProblemCode(rec) != "contact_required" {
		t.Fatalf("anonymous play switched off: %d %s", rec.Code, rec.Body)
	}
}

func TestGameKindFlags(t *testing.T) {
	h := setup(t)
	scratch := h.campaign(map[string]any{"kind": "scratch_card", "name": "Scratch"}, amountOff("৳50 off", 5000, 1))
	spin := h.liveCampaign(map[string]any{"name": "Spin"}, amountOff("৳50 off", 5000, 1))
	l := h.link(spin.ID, h.person("Rina").ID)

	h.setFlag(play.FlagSpinWheel, false)
	if g := h.game(l.Token); g.State != "game_disabled" || g.CanPlay {
		t.Fatalf("switched off: %+v", g)
	}
	h.problem("POST", "/public/v1/play/games/"+l.Token+"/play", "", nil, 422, "game_disabled")
	// the other kind is unaffected; new activations of the disabled kind are refused
	if a := h.activate(scratch.ID); a.Status != "active" {
		t.Fatalf("scratch: %+v", a)
	}
	draft := h.campaign(map[string]any{"name": "Spin 2"})
	h.problem("POST", "/v1/play/campaigns/"+draft.ID.String()+"/activate", h.owner, nil, 422, "game_disabled")
	h.setFlag(play.FlagSpinWheel, true)
	h.mustPlay(l.Token)
	h.setFlag(play.FlagScratchCard, false)
	if g := h.game(h.link(scratch.ID, h.person("Karim").ID).Token); g.State != "game_disabled" {
		t.Fatalf("scratch switched off: %+v", g)
	}
}

func TestVoucherTermsFollowSettingsAndPrize(t *testing.T) {
	h := setup(t)
	h.setSettings(map[string]any{"default_voucher_validity_days": 3, "voucher_code_length": 10})
	now := h.env.Clock.Now()
	c := h.liveCampaign(nil, amountOff("৳50 off", 5000, 1))
	r := h.mustPlay(h.link(c.ID, h.person("Rina").ID).Token)
	if len(*r.VoucherCode) != 10 || !r.ExpiresAt.Equal(now.Add(72*time.Hour)) {
		t.Fatalf("settings ignored: code %q expires %v", *r.VoucherCode, r.ExpiresAt)
	}
	// a prize's own validity beats the default
	c2 := h.liveCampaign(nil, prizeSpec{"label": "Long", "type": "amount_off", "value": 5000, "weight": 1, "validity_days": 30})
	r2 := h.mustPlay(h.link(c2.ID, h.person("Karim").ID).Token)
	if !r2.ExpiresAt.Equal(now.Add(30 * 24 * time.Hour)) {
		t.Fatalf("prize validity ignored: %v", r2.ExpiresAt)
	}
	// the public page tells the customer the terms before they play
	g := struct {
		Segments []struct {
			Type          string `json:"type"`
			Value         int64  `json:"value"`
			MinOrderMinor int64  `json:"min_order_minor"`
			ValidityDays  int    `json:"validity_days"`
		} `json:"segments"`
	}{}
	rec := h.publicGame(h.link(c2.ID, h.person("Nila").ID).Token)
	if err := json.Unmarshal(rec.Body.Bytes(), &g); err != nil || len(g.Segments) != 1 || g.Segments[0].Value != 5000 || g.Segments[0].ValidityDays != 30 {
		t.Fatalf("terms on the page: %s", rec.Body)
	}
}

func TestPlaysAreIsolatedPerTenant(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil, amountOff("৳50 off", 5000, 1))
	l := h.link(c.ID, h.person("Rina").ID)
	h.mustPlay(l.Token)

	other := testkit.NewTenant(t, h.env.DB)
	tok := h.env.TokenFor(t, other, uuid.New(), "owner")
	for _, path := range []string{"/v1/play/campaigns", "/v1/play/plays", "/v1/play/vouchers"} {
		rec := h.do("GET", path, tok, nil)
		testkit.Status(t, rec, 200)
		if var_ := testkit.JSON[page[json.RawMessage]](t, rec); len(var_.Data) != 0 {
			t.Errorf("%s leaks %d rows across tenants", path, len(var_.Data))
		}
	}
	h.problem("GET", "/v1/play/campaigns/"+c.ID.String(), tok, nil, 404, "not_found")
	h.problem("POST", "/v1/play/campaigns/"+c.ID.String()+"/pause", tok, nil, 404, "not_found")
	h.problem("GET", "/v1/play/campaigns/"+c.ID.String()+"/stats", tok, nil, 404, "not_found")
	// a runtime-role query outside a tenant transaction sees nothing at all (forced RLS)
	var n int
	if err := h.env.DB.Pool().QueryRow(t.Context(), `SELECT count(*) FROM play.campaigns`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("RLS default-deny: %d rows, err %v", n, err)
	}
}

func TestRevokeLink(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil, amountOff("৳50 off", 5000, 1))
	rina := h.person("Rina")
	l := h.link(c.ID, rina.ID)
	kept := h.link(c.ID, h.person("Karim").ID)
	viewer := h.env.Token(t, "viewer")

	h.problem("POST", "/v1/play/links/"+l.ID.String()+"/revoke", viewer, nil, 403, "")
	h.problem("POST", "/v1/play/links/"+uuid.NewString()+"/revoke", h.owner, nil, 404, "not_found")
	first := api[play.Link](h, "POST", "/links/"+l.ID.String()+"/revoke", nil, 200)
	if first.RevokedAt == nil {
		t.Fatalf("revoked: %+v", first)
	}
	if again := api[play.Link](h, "POST", "/links/"+l.ID.String()+"/revoke", nil, 200); !again.RevokedAt.Equal(*first.RevokedAt) {
		t.Fatal("revoking twice moved the timestamp")
	}
	h.problem("GET", "/public/v1/play/games/"+l.Token, "", nil, 404, "link_revoked")
	h.problem("POST", "/public/v1/play/games/"+l.Token+"/play", "", nil, 404, "link_revoked")
	h.mustPlay(kept.Token) // other links are untouched
	// a revoked link is replaced, not reused, when the contact is issued one again
	again := api[linkView](h, "POST", "/campaigns/"+c.ID.String()+"/links", map[string]any{"contact_id": rina.ID}, 201)
	if again.ID == l.ID || again.Token == l.Token {
		t.Fatalf("revoked link handed out again: %+v", again)
	}
}

func TestLinkURLFollowsSettings(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil, amountOff("৳50 off", 5000, 1))
	rina := h.person("Rina")
	l := h.link(c.ID, rina.ID)
	if want := "http://localhost:5175/play/" + l.Token; l.URL != want {
		t.Fatalf("default url %s, want %s", l.URL, want)
	}
	h.setSettings(map[string]any{"public_base_url": "https://play.dhakathreads.example/", "link_path_prefix": "/g"})
	again := api[linkView](h, "POST", "/campaigns/"+c.ID.String()+"/links", map[string]any{"contact_id": rina.ID}, 200)
	if want := "https://play.dhakathreads.example/g/" + l.Token; again.URL != want || again.Token != l.Token {
		t.Fatalf("configured url %s, want %s", again.URL, want)
	}
	h.setSettings(map[string]any{"public_base_url": "https://play.dhakathreads.example/", "link_path_prefix": ""}) // a write replaces the tenant layer
	if u := api[linkView](h, "POST", "/campaigns/"+c.ID.String()+"/links", map[string]any{"contact_id": rina.ID}, 200).URL; u != "https://play.dhakathreads.example/"+l.Token {
		t.Fatalf("empty prefix: %s", u)
	}
	if _, err := h.env.Deps.Settings.Set(context.Background(), ptrTo(h.env.Tenant), play.ModuleID, map[string]any{"link_path_prefix": "play/x y"}, "test"); err == nil {
		t.Fatal("a malformed prefix was accepted")
	}
}
