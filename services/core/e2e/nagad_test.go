package e2e

import (
	"strings"
	"testing"
)

// TestNagadIsOwletlysSubscriptionRailOnly (founders, 2026-12-07: "Nagad only for our subscriptions"; Nagad was a
// first-class shopper rail next to bKash from 2026-12-02): the demo (BD) workspace's payment providers list bKash and
// no Nagad, Nagad cannot be enabled, the checkout page offers cash on delivery and bKash only and refuses a Nagad
// submit. Paying an Owletly invoice by Nagad and the revenue under the Nagad settlement account stay
// (TestTaxAndRevenue); the advance page is TestAdvanceFeeThroughPayments/nagad_refused.
func TestNagadIsOwletlysSubscriptionRailOnly(t *testing.T) {
	e := E2E(t)
	provs, pr := e.Providers(t, e.Owner)
	bk := provs["bkash"]
	Check(t, pr, bk.Get("available").Bool() && bk.Get("enabled").Bool() && bk.Get("ready").Bool() && bk.Get("default").Bool(),
		"bKash is the available, enabled, ready default Bangladeshi provider: %s", bk)
	_, listed := provs["nagad"]
	Check(t, pr, !listed, "Nagad is listed as a shopper rail")
	e.Owner.Post(t, "/v1/payments/providers/nagad/enable", nil).Expect(t, 404)

	p := e.NewProduct(t, ProductSpec{Label: "Shalwar", ListPrice: 135000, Cost: 50000, Qty: 5})
	token := e.StaffLink(t, []Line{{p.ID, 1}}, "")
	page := e.Public.Get(t, "/public/v1/checkout/links/"+token).Expect(t, 200)
	var methods []string
	for _, o := range page.J.Get("payment.options").Arr() {
		methods = append(methods, o.Get("method").Str())
	}
	Eq(t, page, "the BD checkout methods", strings.Join(methods, ","), "cod,online:bkash")
	Eq(t, page, "cash on delivery stays the default", page.J.Get("payment.default").Str(), "cod")
	e.Public.Post(t, "/public/v1/checkout/links/"+token+"/submit",
		SubmitBody(NewCustomer("Nagad "+strings.ToUpper(e.RunID), 3), []Line{{p.ID, 1}}, "online:nagad", "")).Expect(t, 400)
}
