package try_test

import (
	"testing"

	"github.com/patihash/owletly/core/internal/modules/try"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-1001: a share link sent before OWLETLY_LINK_SECRET was rotated keeps opening while the old secret is listed in
// OWLETLY_LINK_SECRET_PREVIOUS; the link the console shows again (re-derived with the new secret, so not the token
// fingerprinted at issue) opens too, also after the old secret is dropped, when the old token stops working.
func TestShareLinkSurvivesSecretRotation(t *testing.T) {
	h := setup(t)
	l := h.shareLink(t, h.hoodie.ID, nil)
	old := try.LinkSecretForTest(h.mod)
	const rotated = "new-link-secret-after-the-rotation-00000"
	try.RotateLinkSecretForTest(h.mod, rotated, old)

	if rec := h.experience(t, l.Token); rec.Code != 200 {
		t.Fatalf("the link sent before the rotation: %d %s", rec.Code, rec.Body.String())
	}
	shown := testkit.StatusJSON[try.ShareLink](t, h.api(t, "admin", "GET", "/share-links/"+l.ID.String(), nil), 200)
	if shown.Token == "" || shown.Token == l.Token {
		t.Fatalf("the console must show the link with the new secret's token: %+v", shown)
	}
	if rec := h.experience(t, shown.Token); rec.Code != 200 {
		t.Fatalf("the link shown again after the rotation: %d %s", rec.Code, rec.Body.String())
	}

	try.RotateLinkSecretForTest(h.mod, rotated) // the old secret dropped
	testkit.Problem(t, h.experience(t, l.Token), 404, "link_not_found")
	if rec := h.experience(t, shown.Token); rec.Code != 200 {
		t.Fatalf("the re-derived link after the old secret was dropped: %d %s", rec.Code, rec.Body.String())
	}
}
