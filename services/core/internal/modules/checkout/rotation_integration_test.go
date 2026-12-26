package checkout_test

import (
	"testing"

	"github.com/patihash/owletly/core/internal/modules/checkout"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-1001: rotating OWLETLY_LINK_SECRET with the old secret in OWLETLY_LINK_SECRET_PREVIOUS keeps the checkout links
// sent before it working: the shopper's link opens and submits, the link the console shows again (re-derived with
// the new secret, so not the token fingerprinted at issue) opens too, and so does the order's status link. A second
// rotation keeps the re-shown link while its secret is listed; a secret that is no longer listed opens nothing.
// Before, every outstanding checkout link died at a rotation.
func TestLinkSurvivesSecretRotation(t *testing.T) {
	const (
		secretB = "new-link-secret-after-the-rotation-00000"
		secretC = "third-link-secret-after-a-second-rotation"
	)
	h := setup(t)
	_, sent := h.issue(t, h.cart(cl(h.hoodie, 1)))
	id := h.linkID(t, sent)
	secretA := checkout.LinkSecretForTest(h.mod)
	rotate := func(current string, previous ...string) {
		checkout.RotateLinkSecretForTest(h.mod, current, previous...)
	}
	open := func(token string, want int) {
		t.Helper()
		if rec := h.pub(t, "GET", "/links/"+token, nil); rec.Code != want {
			t.Fatalf("open %s…: %d %s, want %d", token[:8], rec.Code, rec.Body.String(), want)
		}
	}

	rotate(secretB, secretA)
	open(sent, 200)
	shown := tokenOf(h.detail(t, id).URL)
	if shown == "" || shown == sent {
		t.Fatalf("the console must show the link with the new secret's token: %q", shown)
	}
	open(shown, 200)
	res := testkit.StatusJSON[checkout.SubmitResult](t, h.pub(t, "POST", "/links/"+sent+"/submit", goodSubmit()), 201)
	if rec := h.pub(t, "GET", "/orders/"+res.PublicStatusToken+"/status", nil); rec.Code != 200 {
		t.Fatalf("status link after the rotation: %d %s", rec.Code, rec.Body.String())
	}
	open(shown, 200) // a used link keeps leading to its order
	open(sent, 200)

	rotate(secretC, secretB) // A is no longer listed
	open(shown, 200)
	if rec := h.pub(t, "GET", "/links/"+sent, nil); rec.Code != 404 || code(rec) != "link_not_found" {
		t.Fatalf("a link of a secret that is no longer listed: %d %s", rec.Code, code(rec))
	}
	rotate(secretC)
	if rec := h.pub(t, "GET", "/links/"+shown, nil); rec.Code != 404 || code(rec) != "link_not_found" {
		t.Fatalf("the previous secret dropped: %d %s", rec.Code, code(rec))
	}
	open(tokenOf(h.detail(t, id).URL), 200)
}
