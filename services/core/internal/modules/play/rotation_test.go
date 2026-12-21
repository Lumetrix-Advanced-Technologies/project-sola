package play_test

import (
	"testing"

	"github.com/patihash/owletly/core/internal/modules/play"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-1001: a game link sent before OWLETLY_LINK_SECRET was rotated keeps opening while the old secret is listed in
// OWLETLY_LINK_SECRET_PREVIOUS; issuing it again after the rotation hands out the same link (re-derived with the new
// secret, so not the token fingerprinted at issue), which keeps working once the old secret is dropped.
func TestGameLinkSurvivesSecretRotation(t *testing.T) {
	h := setup(t)
	m, _ := h.env.Deps.Platform.Registry.Get("play")
	c := h.liveCampaign(nil)
	rina := h.person("Rina")
	sent := h.link(c.ID, rina.ID)
	const rotated = "new-link-secret-after-the-rotation-00000"
	play.RotateLinkSecretForTest(m, rotated, play.LinkSecretForTest(m))

	testkit.Status(t, h.publicGame(sent.Token), 200)
	rec := h.do("POST", "/v1/play/campaigns/"+c.ID.String()+"/links", h.owner, map[string]any{"contact_id": rina.ID})
	testkit.Status(t, rec, 200)
	again := testkit.JSON[linkView](t, rec)
	if !again.Reused || again.ID != sent.ID || again.Token == sent.Token {
		t.Fatalf("re-issued after the rotation: %+v (sent %+v)", again, sent)
	}
	testkit.Status(t, h.publicGame(again.Token), 200)

	play.RotateLinkSecretForTest(m, rotated) // the old secret dropped
	h.problem("GET", "/public/v1/play/games/"+sent.Token, "", nil, 404, "link_not_found")
	testkit.Status(t, h.publicGame(again.Token), 200)
}
