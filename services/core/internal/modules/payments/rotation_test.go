package payments_test

import (
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-0479: after OWLETLY_LINK_SECRET is rotated with the old secret in OWLETLY_LINK_SECRET_PREVIOUS, a shopper who
// left for the provider's page before the rotation still comes back through a working return link; a link of a
// secret that is not listed stays a 404, and new attempts get links of the new secret.
func TestReturnLinksSurviveALinkSecretRotation(t *testing.T) {
	oldSecret := "old-link-secret-before-the-rotation-0000"
	mod := payments.New().(*payments.Module)
	env := testkit.NewWith(t, []module.Module{mod}, []testkit.Option{testkit.WithConfig(func(c *config.Config) {
		c.LinkSecret, c.LinkSecretPrevious = "new-link-secret-after-the-rotation-00000", []string{oldSecret}
	})})
	h := wire(t, env, mod)
	bd := h.tenant(t, "BD")
	a, err := h.port.CreatePayment(h.ctx, bd, h.request(125000, "BDT", ""))
	if err != nil {
		t.Fatal(err)
	}
	_, q := redirectQuery(t, h.do(t, "GET", payments.ReturnPathForTest(oldSecret, bd, a.ID), "", nil))
	if q.Get("status") != contracts.PaymentRequiresAction {
		t.Fatalf("an old return link after the rotation: %v", q)
	}
	_, q = redirectQuery(t, h.do(t, "GET", payments.ReturnPathForTest(env.Deps.Config.LinkSecret, bd, a.ID), "", nil))
	if q.Get("status") != contracts.PaymentRequiresAction {
		t.Fatalf("a new return link: %v", q)
	}
	problem(t, h.do(t, "GET", payments.ReturnPathForTest(strings.Repeat("x", 40), bd, a.ID), "", nil), 404, "not_found")
}
