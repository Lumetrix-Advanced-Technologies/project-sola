package play_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/modules/play"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The whole customer journey: staff creates and activates a campaign, issues a link to a contact, the
// customer opens it and plays, sees the same result again, and cannot play twice.
func TestPlayFlowEndToEnd(t *testing.T) {
	h := setup(t)
	c := h.liveCampaign(nil)
	if c.Status != "active" || c.Phase != "live" || c.StartedAt == nil || len(c.Prizes) != 4 {
		t.Fatalf("campaign after activate: %+v", c)
	}
	alice := h.person("Alice")
	l := h.link(c.ID, alice.ID)
	if !strings.HasPrefix(l.URL, "http://localhost:5175/play/") || !strings.HasSuffix(l.URL, l.Token) {
		t.Fatalf("link url: %s", l.URL)
	}

	// the page config: segments in order, no weights / stock leaked
	rec := h.publicGame(l.Token)
	testkit.Status(t, rec, 200)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("game page cacheable: %v", rec.Header())
	}
	for _, leak := range []string{"weight", "awarded_count", "max_awards", "spent_minor", "budget", "cost"} {
		if strings.Contains(rec.Body.String(), leak) {
			t.Fatalf("public game leaks %q: %s", leak, rec.Body.String())
		}
	}
	var game struct {
		State          string `json:"state"`
		CanPlay        bool   `json:"can_play"`
		PlaysRemaining int    `json:"plays_remaining"`
		Segments       []struct {
			ID    string `json:"id"`
			Index int    `json:"index"`
			Label string `json:"label"`
		} `json:"segments"`
		Campaign struct {
			Kind string `json:"kind"`
		} `json:"campaign"`
		Result any `json:"result"`
	}
	must.NoErr(t, json.Unmarshal(rec.Body.Bytes(), &game))
	if game.State != "ready" || !game.CanPlay || game.PlaysRemaining != 1 || len(game.Segments) != 4 || game.Result != nil || game.Campaign.Kind != "spin_wheel" {
		t.Fatalf("game: %+v", game)
	}
	for i, s := range game.Segments {
		if s.Index != i {
			t.Fatalf("segment %d has index %d", i, s.Index)
		}
	}

	// play
	res := h.mustPlay(l.Token)
	if res.Prize == nil || res.PlaysRemaining != 0 || res.SegmentIndex < 0 || res.SegmentIndex >= 4 || game.Segments[res.SegmentIndex].ID != res.Prize.ID.String() {
		t.Fatalf("play result: %+v", res)
	}
	wantWin := res.Prize.Type != "nothing"
	if wantWin != (res.VoucherCode != nil) || wantWin != (res.ExpiresAt != nil) || (res.Outcome == "win") != wantWin {
		t.Fatalf("voucher/outcome mismatch: %+v", res)
	}
	if res.VoucherCode != nil && (len(*res.VoucherCode) != 8 || !play.ValidCodeShape(*res.VoucherCode)) {
		t.Fatalf("bad voucher code %q", *res.VoucherCode)
	}

	// second play is refused; the page now shows the same result
	h.problem("POST", "/public/v1/play/games/"+l.Token+"/play", "", nil, 409, "already_played")
	rec = h.publicGame(l.Token)
	testkit.Status(t, rec, 200)
	var again struct {
		State   string     `json:"state"`
		CanPlay bool       `json:"can_play"`
		Result  playResult `json:"result"`
	}
	must.NoErr(t, json.Unmarshal(rec.Body.Bytes(), &again))
	if again.State != "already_played" || again.CanPlay || again.Result.PlayID != res.PlayID || str(again.Result.VoucherCode) != str(res.VoucherCode) {
		t.Fatalf("revisit: %+v want play %s", again, res.PlayID)
	}

	// stats and the audit trail agree
	st := api[play.CampaignStats](h, "GET", "/campaigns/"+c.ID.String()+"/stats", nil, 200)
	if st.Plays != 1 || st.UniqueContacts != 1 || st.Links.Issued != 1 || st.Links.Opened != 1 || st.Links.Played != 1 {
		t.Fatalf("stats: %+v", st)
	}
	plays := api[struct {
		Data []play.Play `json:"data"`
	}](h, "GET", "/plays?campaign_id="+c.ID.String(), nil, 200)
	if len(plays.Data) != 1 || !plays.Data[0].VerifiedFair || plays.Data[0].Audit.Algo != play.AuditAlgo {
		t.Fatalf("plays: %+v", plays.Data)
	}

	// events: played always; issued only for a win; no event carries a voucher code
	h.env.Drain(t)
	if h.eventCount(play.EventGamePlayed) != 1 || h.eventCount(play.EventCampaignStarted) != 1 {
		t.Fatalf("events: played=%d started=%d", h.eventCount(play.EventGamePlayed), h.eventCount(play.EventCampaignStarted))
	}
	if wantWin {
		if h.eventCount(play.EventVoucherIssued) != 1 {
			t.Fatalf("issued events: %d", h.eventCount(play.EventVoucherIssued))
		}
		for _, typ := range []string{play.EventVoucherIssued, play.EventGamePlayed} {
			for _, e := range h.eventsOf(typ) {
				b, _ := json.Marshal(e)
				if strings.Contains(string(b), *res.VoucherCode) {
					t.Fatalf("%s leaks the voucher code: %s", typ, b)
				}
			}
		}
	}
}
