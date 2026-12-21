package play_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/play"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

type page[T any] struct {
	Data       []T     `json:"data"`
	NextCursor *string `json:"next_cursor"`
}

func TestCampaignCRUD(t *testing.T) {
	h := setup(t)
	c := api[campaignView](h, "POST", "/campaigns", map[string]any{"kind": "scratch_card", "name": "  Eid Scratch ", "name_bn": "ঈদ স্ক্র্যাচ",
		"budget_minor": 5_000_000, "max_plays_per_contact": 2,
		"eligibility": map[string]any{"new_customers_only": true, "tags_any": []string{"Winter"}},
		"theme":       map[string]any{"primary": "#CA8A04", "title": "Scratch & win"}}, 201)
	if c.Status != "draft" || c.Phase != "draft" || c.Name != "Eid Scratch" || c.BudgetMinor == nil || *c.BudgetMinor != 5_000_000 ||
		c.Version != 1 || !c.Eligibility.NewCustomersOnly || len(c.Eligibility.TagsAny) != 1 || c.Eligibility.TagsAny[0] != "winter" {
		t.Fatalf("created: %+v", c)
	}

	got := api[campaignView](h, "GET", "/campaigns/"+c.ID.String(), nil, 200)
	if got.ID != c.ID || got.Prizes == nil && len(got.Prizes) != 0 {
		t.Fatalf("get: %+v", got)
	}

	// PATCH: edit, null the budget (unlimited), optimistic lock
	p := api[campaignView](h, "PATCH", "/campaigns/"+c.ID.String(), map[string]any{"name": "Eid Scratch 2026", "budget_minor": nil, "version": 1}, 200)
	if p.Name != "Eid Scratch 2026" || p.BudgetMinor != nil || p.Version != 2 {
		t.Fatalf("patched: %+v", p)
	}
	h.problem("PATCH", "/v1/play/campaigns/"+c.ID.String(), h.owner, map[string]any{"name": "stale", "version": 1}, 409, "version_conflict")
	h.problem("PATCH", "/v1/play/campaigns/"+c.ID.String(), h.owner, map[string]any{"name": ""}, 400, "validation_failed")
	h.problem("PATCH", "/v1/play/campaigns/"+c.ID.String(), h.owner, map[string]any{"bogus": 1}, 400, "")
	// draft kind may change; ends_at in the past may not be set
	if k := api[campaignView](h, "PATCH", "/campaigns/"+c.ID.String(), map[string]any{"kind": "spin_wheel"}, 200); k.Kind != "spin_wheel" {
		t.Fatalf("kind: %+v", k)
	}
	h.problem("PATCH", "/v1/play/campaigns/"+c.ID.String(), h.owner,
		map[string]any{"ends_at": h.env.Clock.Now().Add(-time.Hour).Format(time.RFC3339)}, 400, "validation_failed")

	// list with filters and keyset pagination
	for i := 0; i < 3; i++ {
		h.advance(time.Minute)
		h.campaign(map[string]any{"name": fmt.Sprintf("Extra %d", i)})
	}
	all := api[page[campaignView]](h, "GET", "/campaigns?limit=3", nil, 200)
	if len(all.Data) != 3 || all.NextCursor == nil {
		t.Fatalf("page 1: %d next=%v", len(all.Data), all.NextCursor)
	}
	rest := api[page[campaignView]](h, "GET", "/campaigns?limit=3&cursor="+*all.NextCursor, nil, 200)
	if len(rest.Data) != 1 || rest.NextCursor != nil {
		t.Fatalf("page 2: %d", len(rest.Data))
	}
	seen := map[uuid.UUID]bool{}
	for _, x := range append(all.Data, rest.Data...) {
		if seen[x.ID] {
			t.Fatalf("campaign %s listed twice", x.ID)
		}
		seen[x.ID] = true
	}
	if n := len(api[page[campaignView]](h, "GET", "/campaigns?status=active", nil, 200).Data); n != 0 {
		t.Fatalf("active filter: %d", n)
	}
	if n := len(api[page[campaignView]](h, "GET", "/campaigns?kind=scratch_card", nil, 200).Data); n != 0 {
		t.Fatalf("kind filter: %d", n)
	}
	h.problem("GET", "/v1/play/campaigns?limit=0", h.owner, nil, 400, "")

	// delete a draft that never ran
	api[struct{}](h, "DELETE", "/campaigns/"+c.ID.String(), nil, 204)
	h.problem("GET", "/v1/play/campaigns/"+c.ID.String(), h.owner, nil, 404, "not_found")
	h.problem("GET", "/v1/play/campaigns/not-a-uuid", h.owner, nil, 400, "")
}

func TestCampaignCreateValidation(t *testing.T) {
	h := setup(t)
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"unknown kind", map[string]any{"kind": "lottery", "name": "x"}},
		{"missing name", map[string]any{"kind": "spin_wheel"}},
		{"negative budget", map[string]any{"kind": "spin_wheel", "name": "x", "budget_minor": -5}},
		{"bad prize", map[string]any{"kind": "spin_wheel", "name": "x", "prizes": []map[string]any{{"label": "x", "type": "percent_off", "value": 99999, "weight": 1}}}},
		{"ends before it starts", map[string]any{"kind": "spin_wheel", "name": "x", "starts_at": "2030-01-02T00:00:00Z", "ends_at": "2030-01-01T00:00:00Z"}},
	} {
		rec := h.do("POST", "/v1/play/campaigns", h.owner, tc.body)
		if rec.Code != 400 || testkit.ProblemCode(rec) != "validation_failed" {
			t.Errorf("%s: %d %s", tc.name, rec.Code, rec.Body)
		}
	}
	rec := h.do("POST", "/v1/play/campaigns", h.owner, map[string]any{"kind": "spin_wheel", "name": "x",
		"prizes": []map[string]any{{"label": "x", "type": "percent_off", "value": 99999, "weight": 1}}})
	if !strings.Contains(rec.Body.String(), "prizes[0].value") {
		t.Errorf("nested field path missing: %s", rec.Body)
	}
	if n := len(api[page[campaignView]](h, "GET", "/campaigns", nil, 200).Data); n != 0 {
		t.Fatalf("a failed create left %d campaigns behind", n)
	}
}

func TestActivationNeedsAPrizeSomeoneCanWin(t *testing.T) {
	h := setup(t)
	c := api[campaignView](h, "POST", "/campaigns", map[string]any{"kind": "spin_wheel", "name": "Lifecycle"}, 201)
	id := c.ID.String()
	h.problem("POST", "/v1/play/campaigns/"+id+"/activate", h.owner, nil, 422, "no_prizes")
	api[play.Prize](h, "POST", "/campaigns/"+id+"/prizes", nothing(10), 201)
	h.problem("POST", "/v1/play/campaigns/"+id+"/activate", h.owner, nil, 422, "no_winning_prize")
	api[play.Prize](h, "POST", "/campaigns/"+id+"/prizes", amountOff("৳50 off", 5000, 10), 201)
	if a := h.activate(c.ID); a.Status != "active" {
		t.Fatalf("activate: %+v", a)
	}
}

func TestCampaignLifecycleTransitions(t *testing.T) {
	h := setup(t)
	c := h.campaign(nil)
	id := c.ID.String()

	h.problem("POST", "/v1/play/campaigns/"+id+"/pause", h.owner, nil, 409, "invalid_transition") // draft cannot pause
	a := h.activate(c.ID)
	if a.Status != "active" || a.StartedAt == nil || a.Phase != "live" {
		t.Fatalf("activated: %+v", a)
	}
	h.problem("POST", "/v1/play/campaigns/"+id+"/activate", h.owner, nil, 409, "invalid_transition")

	p := api[campaignView](h, "POST", "/campaigns/"+id+"/pause", nil, 200)
	if p.Status != "paused" || p.Phase != "paused" {
		t.Fatalf("paused: %+v", p)
	}
	r := h.activate(c.ID) // resume
	if r.Status != "active" || r.StartedAt == nil || !r.StartedAt.Equal(*a.StartedAt) {
		t.Fatalf("resumed: %+v (started %v → %v)", r, a.StartedAt, r.StartedAt)
	}
	h.env.Drain(t)
	if n := h.eventCount(play.EventCampaignStarted); n != 1 {
		t.Fatalf("started events after resume: %d (want 1: resuming is not a new start)", n)
	}

	e := api[campaignView](h, "POST", "/campaigns/"+id+"/end", nil, 200)
	if e.Status != "ended" || e.EndedAt == nil || e.Phase != "ended" {
		t.Fatalf("ended: %+v", e)
	}
	h.problem("POST", "/v1/play/campaigns/"+id+"/end", h.owner, nil, 409, "invalid_transition")
	h.problem("POST", "/v1/play/campaigns/"+id+"/activate", h.owner, nil, 409, "invalid_transition")
	h.problem("PATCH", "/v1/play/campaigns/"+id, h.owner, map[string]any{"name": "late"}, 409, "campaign_ended")
	h.problem("POST", "/v1/play/campaigns/"+id+"/prizes", h.owner, nothing(1), 409, "campaign_ended")
	h.problem("DELETE", "/v1/play/campaigns/"+id, h.owner, nil, 409, "campaign_not_deletable")
	ev := h.eventsOf(play.EventCampaignEnded)
	if len(ev) != 1 || ev[0]["kind"] != "spin" || ev[0]["game_kind"] != "spin_wheel" || ev[0]["campaign_id"] != id {
		t.Fatalf("ended event: %v", ev)
	}

	// a draft that is ended before it ever ran announces nothing (no started/ended pair to balance)
	d := h.campaign(nil)
	api[campaignView](h, "POST", "/campaigns/"+d.ID.String()+"/end", nil, 200)
	if n := h.eventCount(play.EventCampaignEnded); n != 1 {
		t.Fatalf("ended events: %d", n)
	}
}

func TestActivationNeedsADrawablePrizeAndRunningWindow(t *testing.T) {
	h := setup(t)
	// all prizes inactive or without weight → nothing to draw
	c := h.campaign(nil, prizeSpec{"label": "Off", "type": "nothing", "weight": 10, "active": false}, prizeSpec{"label": "Zero", "type": "nothing", "weight": 0})
	h.problem("POST", "/v1/play/campaigns/"+c.ID.String()+"/activate", h.owner, nil, 422, "no_prizes")
	// a scheduled campaign activates but has not "started": no event until the window opens
	soon := h.env.Clock.Now().Add(2 * time.Hour)
	s := h.campaign(map[string]any{"starts_at": soon.Format(time.RFC3339), "ends_at": soon.Add(24 * time.Hour).Format(time.RFC3339)})
	a := h.activate(s.ID)
	if a.Status != "active" || a.Phase != "scheduled" || a.StartedAt != nil {
		t.Fatalf("scheduled: %+v", a)
	}
	if n := h.eventCount(play.EventCampaignStarted); n != 0 {
		t.Fatalf("started event before the window: %d", n)
	}
}

func TestPrizeEditingRules(t *testing.T) {
	h := setup(t)
	c := h.campaign(nil)
	id := c.ID.String()
	ps := api[struct{ Data []play.Prize }](h, "GET", "/campaigns/"+id+"/prizes", nil, 200).Data
	if len(ps) != 4 || ps[0].Label != "10% off" || ps[0].ExpectedCostMinor != 25000 || !ps[0].Available || ps[3].Type != "nothing" || ps[3].ExpectedCostMinor != 0 {
		t.Fatalf("prizes: %+v", ps)
	}
	if ps[0].SortOrder >= ps[1].SortOrder {
		t.Fatalf("display order %d %d", ps[0].SortOrder, ps[1].SortOrder)
	}

	// before any award everything is editable
	pid := ps[0].ID.String()
	u := api[play.Prize](h, "PATCH", "/campaigns/"+id+"/prizes/"+pid, map[string]any{"value": 1500, "weight": 40, "max_awards": 5, "label": "15% off"}, 200)
	if u.Value != 1500 || u.Weight != 40 || u.MaxAwards == nil || *u.MaxAwards != 5 || u.Label != "15% off" {
		t.Fatalf("edited: %+v", u)
	}
	if u := api[play.Prize](h, "PATCH", "/campaigns/"+id+"/prizes/"+pid, map[string]any{"max_awards": nil}, 200); u.MaxAwards != nil {
		t.Fatalf("null max_awards: %+v", u)
	}
	h.problem("PATCH", "/v1/play/campaigns/"+id+"/prizes/"+pid, h.owner, map[string]any{"type": "percent_off", "value": 0}, 400, "validation_failed")

	// play until the 15% prize is awarded at least once: weight it overwhelmingly
	for _, o := range ps[1:] { // deterministic: only the 15% prize can come up
		api[play.Prize](h, "PATCH", "/campaigns/"+id+"/prizes/"+o.ID.String(), map[string]any{"weight": 0}, 200)
	}
	h.activate(c.ID)
	l := h.link(c.ID, h.person("Rina").ID)
	if r := h.mustPlay(l.Token); r.Prize == nil || r.Prize.ID.String() != pid {
		t.Fatalf("expected the overwhelming prize, got %+v", r.Prize)
	}

	// after an award its terms are frozen; weights, stock, labels, colour, active stay editable
	h.problem("PATCH", "/v1/play/campaigns/"+id+"/prizes/"+pid, h.owner, map[string]any{"value": 2000}, 422, "prize_locked")
	h.problem("PATCH", "/v1/play/campaigns/"+id+"/prizes/"+pid, h.owner, map[string]any{"min_order_minor": 5}, 422, "prize_locked")
	h.problem("PATCH", "/v1/play/campaigns/"+id+"/prizes/"+pid, h.owner, map[string]any{"type": "amount_off", "value": 500}, 422, "prize_locked")
	if u := api[play.Prize](h, "PATCH", "/campaigns/"+id+"/prizes/"+pid, map[string]any{"weight": 10, "color": "#F26B0F", "cost_minor": 1234, "active": true}, 200); u.Weight != 10 || u.ExpectedCostMinor != 1234 || u.AwardedCount != 1 {
		t.Fatalf("soft edit after award: %+v", u)
	}
	h.problem("DELETE", "/v1/play/campaigns/"+id+"/prizes/"+pid, h.owner, nil, 409, "prize_has_history")
	// an unawarded prize can be deleted; deleting twice is a 404
	other := ps[1].ID.String()
	api[struct{}](h, "DELETE", "/campaigns/"+id+"/prizes/"+other, nil, 204)
	h.problem("DELETE", "/v1/play/campaigns/"+id+"/prizes/"+other, h.owner, nil, 404, "not_found")
	h.problem("PATCH", "/v1/play/campaigns/"+id+"/prizes/"+uuid.NewString(), h.owner, map[string]any{"weight": 1}, 404, "not_found")
	// a prize of another campaign is not reachable through this one
	c2 := h.campaign(nil)
	h.problem("PATCH", "/v1/play/campaigns/"+c2.ID.String()+"/prizes/"+pid, h.owner, map[string]any{"weight": 1}, 404, "not_found")
}

func TestPrizeCountLimitAndGiftValidation(t *testing.T) {
	h := setup(t)
	c := h.campaign(nil, nothing(1))
	id := c.ID.String()
	for i := 1; i < 24; i++ {
		api[play.Prize](h, "POST", "/campaigns/"+id+"/prizes", nothing(1), 201)
	}
	h.problem("POST", "/v1/play/campaigns/"+id+"/prizes", h.owner, nothing(1), 422, "too_many_prizes")

	// gift products are checked against the catalog when owletly stock is installed
	gift := ids.New()
	ports.Replace[contracts.Catalog](h.env.Deps.Ports, fakeCatalog{known: map[uuid.UUID]bool{gift: true}})
	c2 := h.campaign(nil, nothing(1))
	good := prizeSpec{"label": "Free socks", "type": "gift_product", "gift_product_id": gift, "value": 4500, "weight": 5}
	if p := api[play.Prize](h, "POST", "/campaigns/"+c2.ID.String()+"/prizes", good, 201); p.GiftProductID == nil || *p.GiftProductID != gift || p.ExpectedCostMinor != 4500 {
		t.Fatalf("gift prize: %+v", p)
	}
	bad := prizeSpec{"label": "Ghost", "type": "gift_product", "gift_product_id": ids.New(), "weight": 5}
	rec := h.do("POST", "/v1/play/campaigns/"+c2.ID.String()+"/prizes", h.owner, bad)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "gift_product_id") {
		t.Fatalf("unknown gift: %d %s", rec.Code, rec.Body)
	}
	// ... and inline at creation, with the nested path
	rec = h.do("POST", "/v1/play/campaigns", h.owner, map[string]any{"kind": "spin_wheel", "name": "x", "prizes": []prizeSpec{bad}})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "prizes[0].gift_product_id") {
		t.Fatalf("unknown gift at create: %d %s", rec.Code, rec.Body)
	}
}

func TestRBAC(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil, amountOff("৳50 off", 5000, 1)) // every play wins
	h.mustPlay(h.link(c.ID, h.person("Rina").ID).Token)
	vouchers := api[page[play.Voucher]](h, "GET", "/vouchers", nil, 200).Data
	if len(vouchers) != 1 || strings.Contains(vouchers[0].Code, "•") {
		t.Fatalf("owner must see full codes: %+v", vouchers)
	}
	full := vouchers[0].Code

	viewer, marketer, sales := h.env.Token(t, "viewer"), h.env.Token(t, "marketer"), h.env.Token(t, "sales")
	// viewers read everything but see masked codes and cannot mutate
	for _, path := range []string{"/v1/play/campaigns", "/v1/play/plays", "/v1/play/vouchers", "/v1/play/stats", "/v1/play/meta", "/v1/play/campaigns/" + c.ID.String() + "/stats"} {
		if rec := h.do("GET", path, viewer, nil); rec.Code != 200 {
			t.Errorf("viewer GET %s: %d %s", path, rec.Code, rec.Body)
		}
	}
	rec := h.do("GET", "/v1/play/vouchers", viewer, nil)
	if strings.Contains(rec.Body.String(), full) || !strings.Contains(rec.Body.String(), "•") {
		t.Fatalf("viewer saw a voucher code: %s", rec.Body)
	}
	h.problem("GET", "/v1/play/vouchers?code="+full, viewer, nil, 403, "code_search_forbidden") // no oracle to rebuild masked codes
	rec = h.do("GET", "/v1/play/vouchers/"+vouchers[0].ID.String(), viewer, nil)
	if strings.Contains(rec.Body.String(), full) {
		t.Fatalf("viewer saw a voucher code on the detail endpoint: %s", rec.Body)
	}
	for _, m := range []struct{ method, path string }{
		{"POST", "/v1/play/campaigns"}, {"PATCH", "/v1/play/campaigns/" + c.ID.String()}, {"DELETE", "/v1/play/campaigns/" + c.ID.String()},
		{"POST", "/v1/play/campaigns/" + c.ID.String() + "/pause"}, {"POST", "/v1/play/campaigns/" + c.ID.String() + "/prizes"},
		{"POST", "/v1/play/campaigns/" + c.ID.String() + "/links"}, {"POST", "/v1/play/vouchers/" + vouchers[0].ID.String() + "/void"},
	} {
		if rec := h.do(m.method, m.path, viewer, map[string]any{}); rec.Code != 403 {
			t.Errorf("viewer %s %s: %d", m.method, m.path, rec.Code)
		}
	}
	// marketers manage; they also see full codes
	if rec := h.do("GET", "/v1/play/vouchers", marketer, nil); !strings.Contains(rec.Body.String(), full) {
		t.Errorf("marketer cannot see codes: %s", rec.Body)
	}
	if rec := h.do("POST", "/v1/play/campaigns", marketer, map[string]any{"kind": "spin_wheel", "name": "By marketer"}); rec.Code != 201 {
		t.Errorf("marketer create: %d %s", rec.Code, rec.Body)
	}
	// sales agents hold no play.campaign.manage
	if rec := h.do("POST", "/v1/play/campaigns", sales, map[string]any{"kind": "spin_wheel", "name": "x"}); rec.Code != 403 {
		t.Errorf("sales create: %d", rec.Code)
	}
	if rec := h.do("GET", "/v1/play/campaigns", "", nil); rec.Code != 401 {
		t.Errorf("anonymous: %d", rec.Code)
	}
	var meta struct {
		CanSeeCodes bool `json:"can_see_codes"`
	}
	if err := json.Unmarshal(h.do("GET", "/v1/play/meta", viewer, nil).Body.Bytes(), &meta); err != nil || meta.CanSeeCodes {
		t.Errorf("meta for viewer: %+v %v", meta, err)
	}
}

func TestIssueLinkRules(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil)
	id := c.ID.String()
	rina := h.person("Rina")

	// anonymous links are off by default
	h.problem("POST", "/v1/play/campaigns/"+id+"/links", h.owner, map[string]any{}, 422, "contact_required")
	h.problem("POST", "/v1/play/campaigns/"+id+"/links", h.owner, map[string]any{"contact_id": ids.New()}, 404, "not_found")
	h.problem("POST", "/v1/play/campaigns/"+id+"/links", h.owner, map[string]any{"contact_id": rina.ID, "ttl_hours": 100000}, 400, "validation_failed")

	l1 := h.link(c.ID, rina.ID)
	// re-issuing hands out the same live link (200, same token): no link spam per contact
	rec := h.do("POST", "/v1/play/campaigns/"+id+"/links", h.owner, map[string]any{"contact_id": rina.ID})
	testkit.Status(t, rec, 200)
	l2 := testkit.JSON[linkView](t, rec)
	if !l2.Reused || l2.Token != l1.Token || l2.ID != l1.ID {
		t.Fatalf("re-issue: %+v vs %+v", l2, l1)
	}
	// ... but a different contact gets their own, and an expired link is replaced
	if other := h.link(c.ID, h.person("Karim").ID); other.Token == l1.Token {
		t.Fatal("two contacts share a link")
	}
	h.advance(73 * time.Hour)
	if l3 := h.link(c.ID, rina.ID); l3.Token == l1.Token || l3.ID == l1.ID {
		t.Fatalf("expired link was reused: %+v", l3)
	}

	// link lifetime: the setting's default (72 h) unless asked; independent of the campaign window, so a winner
	// who comes back after the campaign ended can still open the link and read their prize
	end := h.env.Clock.Now().Add(10 * time.Hour)
	short := h.liveCampaign(map[string]any{"ends_at": end.Format(time.RFC3339)})
	if l := h.link(short.ID, h.person("Tania").ID); l.ExpiresAt.Sub(h.env.Clock.Now()) != 72*time.Hour {
		t.Fatalf("default ttl: %v", l.ExpiresAt.Sub(h.env.Clock.Now()))
	}
	if l := api[linkView](h, "POST", "/campaigns/"+id+"/links", map[string]any{"contact_id": h.person("Nila").ID, "ttl_hours": 5}, 201); l.ExpiresAt.Sub(h.env.Clock.Now()) != 5*time.Hour {
		t.Fatalf("ttl: %v", l.ExpiresAt.Sub(h.env.Clock.Now()))
	}

	// ended campaigns issue no links
	api[campaignView](h, "POST", "/campaigns/"+id+"/end", nil, 200)
	h.problem("POST", "/v1/play/campaigns/"+id+"/links", h.owner, map[string]any{"contact_id": h.person("Late").ID}, 409, "campaign_ended")
}

func TestIssueLinkNeedsCRM(t *testing.T) {
	env := testkit.New(t, play.New()) // no crm module and no fake: the contacts port is missing
	owner := env.Token(t, "owner")
	rec := env.Do(t, "POST", "/v1/play/campaigns", owner, map[string]any{"kind": "spin_wheel", "name": "x", "prizes": []prizeSpec{amountOff("৳50 off", 5000, 1)}})
	testkit.Status(t, rec, 201)
	c := testkit.JSON[campaignView](t, rec)
	testkit.Status(t, env.Do(t, "POST", "/v1/play/campaigns/"+c.ID.String()+"/activate", owner, nil), 200)
	rec = env.Do(t, "POST", "/v1/play/campaigns/"+c.ID.String()+"/links", owner, map[string]any{"contact_id": ids.New()})
	if rec.Code != 503 || testkit.ProblemCode(rec) != "crm_unavailable" {
		t.Fatalf("without crm: %d %s", rec.Code, rec.Body)
	}
}

func TestEligibility(t *testing.T) {
	h := setup(t)
	vip := h.person("Vip", "VIP", "winter")
	plain := h.person("Plain")
	buyer := h.person("Buyer")
	h.contacts.update(buyer.ID, func(c *contracts.Contact) { c.Lifecycle = "customer" })
	blocked := h.person("Blocked")
	h.contacts.update(blocked.ID, func(c *contracts.Contact) { c.Blocked = true })

	issue := func(c campaignView, who contracts.Contact) (int, string) {
		rec := h.do("POST", "/v1/play/campaigns/"+c.ID.String()+"/links", h.owner, map[string]any{"contact_id": who.ID})
		return rec.Code, testkit.ProblemCode(rec)
	}
	open := h.liveCampaign(nil)
	if code, _ := issue(open, plain); code != 201 {
		t.Fatalf("open campaign: %d", code)
	}
	if code, pc := issue(open, blocked); code != 422 || pc != "not_eligible" {
		t.Fatalf("blocked contact: %d %s", code, pc)
	}

	tagged := h.liveCampaign(map[string]any{"eligibility": map[string]any{"tags_any": []string{"VIP", "eid"}}})
	if code, _ := issue(tagged, vip); code != 201 {
		t.Fatalf("tag match: %d", code)
	}
	if code, pc := issue(tagged, plain); code != 422 || pc != "not_eligible" {
		t.Fatalf("tag mismatch: %d %s", code, pc)
	}

	fresh := h.liveCampaign(map[string]any{"eligibility": map[string]any{"new_customers_only": true}})
	if code, _ := issue(fresh, plain); code != 201 {
		t.Fatalf("new customer: %d", code)
	}
	if code, pc := issue(fresh, buyer); code != 422 || pc != "not_eligible" {
		t.Fatalf("existing customer: %d %s", code, pc)
	}

	// the same rules apply at play time: a contact who becomes a customer after getting the link is refused
	late := h.person("Late")
	l := h.link(fresh.ID, late.ID)
	h.contacts.update(late.ID, func(c *contracts.Contact) { c.Lifecycle = "customer" })
	h.problem("POST", "/public/v1/play/games/"+l.Token+"/play", "", nil, 422, "not_eligible")
	// ... and a failed eligibility check consumes nothing
	if st := api[play.CampaignStats](h, "GET", "/campaigns/"+fresh.ID.String()+"/stats", nil, 200); st.Plays != 0 {
		t.Fatalf("plays after refusal: %d", st.Plays)
	}

	// segments: enforced when the crm port exposes membership, silently not enforceable otherwise
	seg := ids.New()
	segCampaign := h.liveCampaign(map[string]any{"eligibility": map[string]any{"segment_id": seg}})
	if code, _ := issue(segCampaign, plain); code != 201 {
		t.Fatalf("segment without crm capability: %d", code)
	}
	members := fakeSegments{fakeContacts: h.contacts, members: map[uuid.UUID]bool{vip.ID: true}}
	ports.Replace[contracts.Contacts](h.env.Deps.Ports, members)
	if code, _ := issue(segCampaign, vip); code != 201 {
		t.Fatalf("segment member: %d", code)
	}
	if code, pc := issue(segCampaign, buyer); code != 422 || pc != "not_eligible" {
		t.Fatalf("segment non-member: %d %s", code, pc)
	}
}
