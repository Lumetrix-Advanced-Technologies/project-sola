package shield_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/shield"
)

// BUG-1001: an advance's pay link and the return link of a payment started before OWLETLY_LINK_SECRET was rotated
// keep working while the old secret is listed in OWLETLY_LINK_SECRET_PREVIOUS: the shopper who comes back through
// payments' surviving return link lands on shield's return page (signed with the old secret) and sees the advance
// paid. New links are signed with the new secret; once the old secret is dropped its links are a 404. Before, the
// shopper was redirected to a dead advance page.
func TestAdvanceLinkSurvivesRotation(t *testing.T) {
	h := newPayHarness(t)
	o, token := h.advanceOrder(t, "+8801711000471", 250000, 12500)
	start := h.payWith(t, token, "bkash") // the attempt's return link is signed with the old secret

	sh := findShield(t, h.harness)
	const rotated = "new-link-secret-after-the-rotation-00000"
	shield.RotateLinkSecretForTest(sh, rotated, h.env.Deps.Config.LinkSecret)

	if pv := h.publicView(t, token); pv.Status != "awaiting_payment" || pv.OrderNumber != o.Number {
		t.Fatalf("the pay link after the rotation: %+v", pv)
	}
	page := h.complete(t, start, payment.OutcomeApprove)
	rec := h.env.Do(t, "GET", pathOf(t, page.RedirectURL), "", nil) // payments' return page
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || !strings.Contains(loc, "/public/v1/shield/advance/sa1.") ||
		!strings.Contains(loc, "/return?") {
		t.Fatalf("payments return: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	rec = h.env.Do(t, "GET", pathOf(t, rec.Header().Get("Location")), "", nil)
	if rec.Code != http.StatusFound || !strings.Contains(rec.Header().Get("Location"), "payment=paid") {
		t.Fatalf("shield's return page after the rotation: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if adv := h.view(t, o.ID).Advances[0]; adv.Status != shield.PayPaid || adv.Unallocated {
		t.Fatalf("advance %+v", adv)
	}

	shield.RotateLinkSecretForTest(sh, rotated) // the old secret dropped: its links are dead, like any forged link
	if rec := h.env.Do(t, "GET", "/public/v1/shield/advance/"+token, "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("a link of a secret that is no longer listed: %d", rec.Code)
	}
}
