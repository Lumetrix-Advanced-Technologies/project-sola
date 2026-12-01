package pulse

import "testing"

// Known provider fees replace the gateway_fee_bps estimate for the money they cover; the rest is still estimated;
// a provider keeps its fee when the money is refunded.
func TestGatewayFeeFromOnlinePayments(t *testing.T) {
	cfg := defaultCfg(t) // gateway_fee_bps 150
	base := EconInput{Status: "pending_verification", TotalMinor: 100000}
	cases := []struct {
		name string
		in   func(EconInput) EconInput
		want int64
	}{
		{"no money", func(i EconInput) EconInput { return i }, 0},
		{"prepaid, fee unknown: estimate", func(i EconInput) EconInput { i.PrepaidMinor = 100000; return i }, 1500},
		{"online fee known", func(i EconInput) EconInput {
			i.PrepaidMinor, i.OnlineNetMinor, i.OnlineFeeMinor, i.OnlineFeeCoveredMinor = 100000, 100000, 1850, 100000
			return i
		}, 1850},
		{"online before sales caught up", func(i EconInput) EconInput {
			i.OnlineNetMinor, i.OnlineFeeMinor, i.OnlineFeeCoveredMinor = 100000, 1850, 100000
			return i
		}, 1850},
		{"online fee plus an estimated advance", func(i EconInput) EconInput {
			i.PrepaidMinor, i.OnlineNetMinor, i.OnlineFeeMinor, i.OnlineFeeCoveredMinor = 120000, 100000, 1850, 100000
			return i
		}, 1850 + 300},
		{"refunded: the fee stays", func(i EconInput) EconInput {
			i.OnlineNetMinor, i.OnlineFeeMinor, i.OnlineFeeCoveredMinor = 0, 1850, 100000
			return i
		}, 1850},
	}
	for _, c := range cases {
		e := ComputeEconomics(c.in(base), cfg)
		if e.GatewayFee != c.want {
			t.Errorf("%s: gateway fee %d, want %d", c.name, e.GatewayFee, c.want)
		}
		if e.NetProfit != -e.GatewayFee {
			t.Errorf("%s: net profit %d does not carry the fee", c.name, e.NetProfit)
		}
	}
	c := costRow{Online: map[string]onlineFact{
		"a1":         {Captured: 100000, Refunded: 20000, Fee: ptr[int64](1850)},
		"a2":         {Captured: 5000, Lost: 5000},
		"dispute:d1": {},
	}}
	if net, fees, covered := c.onlineTotals(); net != 80000 || fees != 1850 || covered != 100000 {
		t.Fatalf("totals %d %d %d", net, fees, covered)
	}
}
