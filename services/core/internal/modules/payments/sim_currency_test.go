package payments

import (
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// BUG-0463: a TEST page whose session carries no amount is in its owner's currency, never money's BDT default: the
// merchant's pages in the workspace's currency (else its pack's), billing's in the pack's billing currency (USD when the
// pack names none), and XXX (no currency) when the workspace is unknown or names no currency at all.
func TestSimCurrency(t *testing.T) {
	au := &contracts.WorkspaceProfile{Currency: "AUD", Pack: countrypack.Pack{Currency: "AUD", BillingCurrency: "AUD"}}
	packOnly := &contracts.WorkspaceProfile{Pack: countrypack.Pack{Currency: "NZD"}}
	bare := &contracts.WorkspaceProfile{}
	for _, c := range []struct {
		prof  *contracts.WorkspaceProfile
		owner string
		want  string
	}{
		{au, payment.OwnerPayments, "AUD"},
		{au, "", "AUD"},
		{au, payment.OwnerBilling, "AUD"},
		{packOnly, payment.OwnerPayments, "NZD"},
		{packOnly, payment.OwnerBilling, "USD"},
		{bare, payment.OwnerPayments, noCurrency},
		{nil, payment.OwnerPayments, noCurrency},
		{nil, payment.OwnerBilling, noCurrency},
	} {
		if got := simCurrency(c.prof, c.owner); got != c.want {
			t.Errorf("%+v %q: %q, want %q", c.prof, c.owner, got, c.want)
		}
	}
}
