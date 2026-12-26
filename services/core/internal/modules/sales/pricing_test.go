package sales

import (
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/seed"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func ps(inclusive bool) pricingSettings {
	return pricingSettings{VATInclusive: inclusive, InsideDhakaMinor: 7000, OutsideDhakaMinor: 13000, InsideDhakaDistricts: []string{"Dhaka"}}
}

func line(price int64, q int64, disc int64, bp int64) priceLineInput {
	return priceLineInput{ProductID: uuid.New(), SKU: "SKU", Name: "Item", Qty: qty.Int(q), UnitPrice: price, Discount: disc,
		TaxRateBP: bp, Tracked: true}
}

func i64(v int64) *int64 { return &v }

func TestComputePricing(t *testing.T) {
	tests := []struct {
		name string
		in   pricingInput
		// expectations
		items, subtotal, discount, tax, delivery, total int64
		zone                                            string
		lineTax                                         []int64
		lineTotal                                       []int64
	}{
		{
			name:  "VAT-exempt COD inside Dhaka",
			in:    pricingInput{Lines: []priceLineInput{line(120000, 2, 0, 0)}, District: "Dhaka", Settings: ps(true)},
			items: 240000, subtotal: 240000, tax: 0, delivery: 7000, total: 247000, zone: ZoneInsideDhaka,
			lineTax: []int64{0}, lineTotal: []int64{240000},
		},
		{
			name:  "outside Dhaka charge",
			in:    pricingInput{Lines: []priceLineInput{line(99900, 1, 0, 0)}, District: "Sylhet", Settings: ps(true)},
			items: 99900, subtotal: 99900, delivery: 13000, total: 112900, zone: ZoneOutsideDhaka,
			lineTax: []int64{0}, lineTotal: []int64{99900},
		},
		{
			// 15% inclusive: 115000 contains 15000 VAT exactly
			name:  "VAT 15% inclusive",
			in:    pricingInput{Lines: []priceLineInput{line(115000, 1, 0, 1500)}, District: "Dhaka", Settings: ps(true)},
			items: 115000, subtotal: 100000, tax: 15000, delivery: 7000, total: 122000, zone: ZoneInsideDhaka,
			lineTax: []int64{15000}, lineTotal: []int64{100000},
		},
		{
			// 15% exclusive: on top
			name:  "VAT 15% exclusive",
			in:    pricingInput{Lines: []priceLineInput{line(100000, 1, 0, 1500)}, District: "Dhaka", Settings: ps(false)},
			items: 100000, subtotal: 100000, tax: 15000, delivery: 7000, total: 122000, zone: ZoneInsideDhaka,
			lineTax: []int64{15000}, lineTotal: []int64{100000},
		},
		{
			// banker's rounding per line: 5% of 1010 = 50.5 → 50 (half to even); 5% of 1030 = 51.5 → 52
			name: "banker's rounding at line level (exclusive)",
			in: pricingInput{Lines: []priceLineInput{line(1010, 1, 0, 500), line(1030, 1, 0, 500)}, District: "Khulna",
				Settings: ps(false)},
			items: 2040, subtotal: 2040, tax: 102, delivery: 13000, total: 15142, zone: ZoneOutsideDhaka,
			lineTax: []int64{50, 52}, lineTotal: []int64{1010, 1030},
		},
		{
			// inclusive 7.5%: 1075 contains 75 exactly; 1000 contains 69.767 → 70
			name: "inclusive 7.5% rounding",
			in: pricingInput{Lines: []priceLineInput{line(1075, 1, 0, 750), line(1000, 1, 0, 750)}, District: "Dhaka",
				Settings: ps(true)},
			items: 2075, subtotal: 1930, tax: 145, delivery: 7000, total: 9075, zone: ZoneInsideDhaka,
			lineTax: []int64{75, 70}, lineTotal: []int64{1000, 930},
		},
		{
			// order discount 300 allocated 2:1 → 200 / 100; VAT exclusive 10% on taxable 1800 / 900
			name: "order discount allocated before VAT",
			in: pricingInput{Lines: []priceLineInput{line(2000, 1, 0, 1000), line(1000, 1, 0, 1000)}, ManualDiscount: 300,
				District: "Dhaka", Settings: ps(false)},
			items: 3000, subtotal: 3000, discount: 300, tax: 270, delivery: 7000, total: 9970, zone: ZoneInsideDhaka,
			lineTax: []int64{180, 90}, lineTotal: []int64{2000, 1000},
		},
		{
			name:  "line discount",
			in:    pricingInput{Lines: []priceLineInput{line(50000, 3, 10000, 0)}, District: "Dhaka", Settings: ps(true)},
			items: 140000, subtotal: 140000, delivery: 7000, total: 147000, zone: ZoneInsideDhaka,
			lineTax: []int64{0}, lineTotal: []int64{140000},
		},
		{
			name: "free delivery threshold reached after discounts",
			in: pricingInput{Lines: []priceLineInput{line(300000, 1, 0, 0)}, ManualDiscount: 10000, District: "Rajshahi",
				Settings: pricingSettings{VATInclusive: true, InsideDhakaMinor: 7000, OutsideDhakaMinor: 13000, FreeDeliveryOverMinor: 290000}},
			items: 300000, subtotal: 300000, discount: 10000, delivery: 0, total: 290000, zone: ZoneOutsideDhaka,
			lineTax: []int64{0}, lineTotal: []int64{300000},
		},
		{
			name: "free delivery threshold not reached",
			in: pricingInput{Lines: []priceLineInput{line(300000, 1, 0, 0)}, ManualDiscount: 10001, District: "Rajshahi",
				Settings: pricingSettings{VATInclusive: true, InsideDhakaMinor: 7000, OutsideDhakaMinor: 13000, FreeDeliveryOverMinor: 290000}},
			items: 300000, subtotal: 300000, discount: 10001, delivery: 13000, total: 302999, zone: ZoneOutsideDhaka,
			lineTax: []int64{0}, lineTotal: []int64{300000},
		},
		{
			name: "voucher free delivery and voucher discount",
			in: pricingInput{Lines: []priceLineInput{line(100000, 1, 0, 0)}, VoucherDiscount: 10000, FreeDelivery: true,
				District: "Dhaka", Settings: ps(true)},
			items: 100000, subtotal: 100000, discount: 10000, delivery: 0, total: 90000, zone: ZoneInsideDhaka,
			lineTax: []int64{0}, lineTotal: []int64{100000},
		},
		{
			name: "staff delivery override",
			in: pricingInput{Lines: []priceLineInput{line(100000, 1, 0, 0)}, DeliveryOverride: i64(5000), District: "Sylhet",
				Settings: ps(true)},
			items: 100000, subtotal: 100000, delivery: 5000, total: 105000, zone: ZoneOutsideDhaka,
			lineTax: []int64{0}, lineTotal: []int64{100000},
		},
		{
			name:  "fractional quantity (kg) rounds half-even",
			in:    pricingInput{Lines: []priceLineInput{{ProductID: uuid.New(), Qty: qty.MustParse("1.5"), UnitPrice: 333}}, District: "Dhaka", Settings: ps(true)},
			items: 500, subtotal: 500, delivery: 7000, total: 7500, zone: ZoneInsideDhaka, // 499.5 → 500 (half to even)
			lineTax: []int64{0}, lineTotal: []int64{500},
		},
		{
			name:  "empty draft has no delivery charge",
			in:    pricingInput{District: "Dhaka", Settings: ps(true)},
			zone:  ZoneInsideDhaka,
			total: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := computePricing(tc.in)
			must.NoErr(t, err, "computePricing")
			got := []int64{p.ItemsTotal, p.Subtotal, p.Discount, p.Tax, p.Delivery, p.Total}
			want := []int64{tc.items, tc.subtotal, tc.discount, tc.tax, tc.delivery, tc.total}
			names := []string{"items", "subtotal", "discount", "tax", "delivery", "total"}
			for i := range got {
				if got[i] != want[i] {
					t.Errorf("%s = %d, want %d", names[i], got[i], want[i])
				}
			}
			if p.Zone != tc.zone {
				t.Errorf("zone = %s, want %s", p.Zone, tc.zone)
			}
			for i, l := range p.Lines {
				if i < len(tc.lineTax) && l.Tax != tc.lineTax[i] {
					t.Errorf("line %d tax = %d, want %d", i, l.Tax, tc.lineTax[i])
				}
				if i < len(tc.lineTotal) && l.LineTotal != tc.lineTotal[i] {
					t.Errorf("line %d total = %d, want %d", i, l.LineTotal, tc.lineTotal[i])
				}
			}
			// invariants: total identity and discount allocation
			if p.Total != p.Subtotal-p.Discount+p.Tax+p.Delivery {
				t.Errorf("total identity broken: %+v", p)
			}
			var alloc int64
			for _, l := range p.Lines {
				alloc += l.OrderDiscount
				if l.PriceRule == "" {
					t.Error("price rule must default to base")
				}
			}
			if alloc != p.Discount {
				t.Errorf("allocated %d of discount %d", alloc, p.Discount)
			}
			if tc.in.Settings.VATInclusive && p.Total != p.ItemsTotal-p.Discount+p.Delivery {
				t.Errorf("inclusive VAT must not change what the customer pays: %+v", p)
			}
		})
	}
}

func TestComputePricingRejects(t *testing.T) {
	tests := []struct {
		name string
		in   pricingInput
		code string
	}{
		{"zero qty", pricingInput{Lines: []priceLineInput{line(100, 0, 0, 0)}, Settings: ps(true)}, "invalid"},
		{"line discount above amount", pricingInput{Lines: []priceLineInput{line(100, 1, 101, 0)}, Settings: ps(true)}, "invalid"},
		{"order discount above items", pricingInput{Lines: []priceLineInput{line(100, 1, 0, 0)}, ManualDiscount: 101, Settings: ps(true)}, "invalid"},
		{"negative discount", pricingInput{Lines: []priceLineInput{line(100, 1, 0, 0)}, ManualDiscount: -1, Settings: ps(true)}, "invalid"},
		{"bad tax rate", pricingInput{Lines: []priceLineInput{line(100, 1, 0, 10001)}, Settings: ps(true)}, "invalid"},
		{"negative override", pricingInput{Lines: []priceLineInput{line(100, 1, 0, 0)}, DeliveryOverride: i64(-5), Settings: ps(true)}, "invalid"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := computePricing(tc.in)
			if err == nil {
				t.Fatal("expected an error")
			}
			if e := apperr.From(err); e.Status() != 400 && e.Status() != 422 {
				t.Fatalf("status %d (%v)", e.Status(), err)
			}
		})
	}
}

func TestVoucherDiscountIsCappedAtItems(t *testing.T) {
	p, err := computePricing(pricingInput{Lines: []priceLineInput{line(1000, 1, 0, 0)}, VoucherDiscount: 5000, Settings: ps(true), District: "Dhaka"})
	must.NoErr(t, err)
	if p.Discount != 1000 || p.Total != 7000 {
		t.Fatalf("voucher not capped: %+v", p)
	}
}

func TestPaidAndDue(t *testing.T) {
	p, err := computePricing(pricingInput{Lines: []priceLineInput{line(100000, 1, 0, 0)}, Paid: 7000, Settings: ps(true), District: "Dhaka"})
	must.NoErr(t, err)
	if p.Paid != 7000 || p.Due != 100000 {
		t.Fatalf("paid/due = %d/%d", p.Paid, p.Due)
	}
}

func TestTaxSummary(t *testing.T) {
	lines := []Line{
		{TaxRateBP: 1500, AmountMinor: 115000, TaxMinor: 15000},
		{TaxRateBP: 1500, AmountMinor: 23000, TaxMinor: 3000},
		{TaxRateBP: 0, AmountMinor: 5000},
	}
	got := taxSummary(lines, true)
	if len(got) != 2 || got[0].Code != "VAT15" || got[0].BaseMinor != 120000 || got[0].TaxMinor != 18000 || got[1].Code != "VAT0" {
		t.Fatalf("summary = %+v", got)
	}
}

func TestSeedPlan(t *testing.T) {
	plan := seedPlan()
	if len(plan) < 55 || len(plan) > 70 {
		t.Fatalf("plan has %d orders, want ≈60", len(plan))
	}
	counts := map[contracts.OrderStatus]int{}
	for i, it := range plan {
		counts[it.Final]++
		if i > 0 && it.Age > plan[i-1].Age {
			t.Fatalf("plan not oldest-first at %d", i)
		}
		if it.Age > 90*24*3600*1e9 {
			t.Fatalf("order %d older than 90 days", i)
		}
		if it.Final == contracts.StatusRefused && !seedCustomers[it.Customer].Risky {
			t.Errorf("refusal %d on a regular customer", i)
		}
		// every step of the path is allowed by the binding state machine
		prev := contracts.StatusDraft
		for _, st := range seedPath(it) {
			if !contracts.CanTransition(prev, st) {
				t.Errorf("order %d: %s → %s not allowed", i, prev, st)
			}
			prev = st
		}
		if prev != it.Final {
			t.Errorf("order %d path ends at %s, want %s", i, prev, it.Final)
		}
		if !it.Channel.Valid() {
			t.Errorf("order %d: invalid channel %q", i, it.Channel)
		}
	}
	done := counts[contracts.StatusDelivered] + counts[contracts.StatusRefused] + counts[contracts.StatusReturned]
	rate := float64(counts[contracts.StatusDelivered]) / float64(done)
	if rate < 0.74 || rate > 0.82 {
		t.Errorf("delivered rate %.2f, want ≈0.78", rate)
	}
	for _, st := range []contracts.OrderStatus{contracts.StatusDraft, contracts.StatusPendingVerification, contracts.StatusVoiceConfirming,
		contracts.StatusAdvanceRequired, contracts.StatusReadyForDispatch, contracts.StatusDispatched, contracts.StatusCancelled} {
		if counts[st] == 0 {
			t.Errorf("no seeded order in %s", st)
		}
	}
	seen, risky := map[string]bool{}, 0
	for _, c := range seedCustomers {
		if _, err := contracts.NormalizePhone(c.Phone); err != nil {
			t.Errorf("seed phone %s invalid: %v", c.Phone, err)
		}
		if seen[c.Phone] {
			t.Errorf("seed phone %s used twice", c.Phone)
		}
		seen[c.Phone] = true
		if c.Risky {
			risky++
		}
	}
	// crm's coordination key (crm.md §4.1): contact NN → +880 <op> 115000 NN
	for n, want := range map[int]string{1: "+8801711500001", 2: "+8801811500002", 6: "+8801311500006", 34: "+8801511500034"} {
		if got := seed.Phone(n); got != want {
			t.Errorf("seed.Phone(%d) = %s, want %s", n, got, want)
		}
	}
	if risky != 4 {
		t.Errorf("risky customers = %d, want 4", risky)
	}
}

// BUG-0490: outside Bangladesh the merchant's own shipping prices delivery — a flat rate per order whatever the
// district says, free over the threshold, nothing for pickup — and never the Dhaka zones. Under the Dhaka zones a
// pickup request changes nothing (the service refuses it before pricing).
func TestMerchantShippingPricing(t *testing.T) {
	ms := pricingSettings{VATInclusive: true, InsideDhakaMinor: 7000, OutsideDhakaMinor: 13000, InsideDhakaDistricts: []string{"Dhaka"},
		MerchantShipping: true, FlatRateMinor: 995, FreeDeliveryOverMinor: 10000}
	cases := []struct {
		name            string
		in              pricingInput
		delivery, total int64
		zone            string
	}{
		{"flat rate", pricingInput{Lines: []priceLineInput{line(4500, 1, 0, 0)}, Settings: ms}, 995, 5495, ZoneShipping},
		{"a district changes nothing", pricingInput{Lines: []priceLineInput{line(4500, 1, 0, 0)}, District: "Dhaka", Settings: ms}, 995, 5495, ZoneShipping},
		{"free over the threshold", pricingInput{Lines: []priceLineInput{line(4500, 3, 0, 0)}, Settings: ms}, 0, 13500, ZoneShipping},
		{"pickup is free", pricingInput{Lines: []priceLineInput{line(4500, 1, 0, 0)}, Pickup: true, Settings: ms}, 0, 4500, ZonePickup},
		{"staff override wins", pricingInput{Lines: []priceLineInput{line(4500, 1, 0, 0)}, Pickup: true, DeliveryOverride: i64(300), Settings: ms}, 300, 4800, ZonePickup},
		{"free-delivery voucher", pricingInput{Lines: []priceLineInput{line(4500, 1, 0, 0)}, FreeDelivery: true, Settings: ms}, 0, 4500, ZoneShipping},
		{"no threshold", pricingInput{Lines: []priceLineInput{line(4500, 3, 0, 0)}, Settings: func() pricingSettings { s := ms; s.FreeDeliveryOverMinor = 0; return s }()}, 995, 14495, ZoneShipping},
		{"Dhaka zones ignore pickup", pricingInput{Lines: []priceLineInput{line(4500, 1, 0, 0)}, Pickup: true, District: "Dhaka", Settings: ps(true)}, 7000, 11500, ZoneInsideDhaka},
	}
	for _, c := range cases {
		p, err := computePricing(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if p.Delivery != c.delivery || p.Total != c.total || p.Zone != c.zone {
			t.Errorf("%s: delivery %d total %d zone %s, want %d %d %s", c.name, p.Delivery, p.Total, p.Zone, c.delivery, c.total, c.zone)
		}
	}
}

// Stock B7: counter sales and orders keyed in for a branch are priced at their branch; the online channels never are.
func TestPricingBranch(t *testing.T) {
	b := uuid.MustParse("00000000-0000-7000-8000-0000000000b1")
	for _, ch := range contracts.Channels {
		got := pricingBranch(ch, b)
		want := ch == contracts.ChannelPOS || ch == contracts.ChannelManual
		if (got != nil) != want || (got != nil && *got != b) {
			t.Errorf("pricingBranch(%s) = %v, want branch %v", ch, got, want)
		}
	}
	if pricingBranch(contracts.ChannelPOS, uuid.Nil) != nil {
		t.Error("a nil branch prices nothing at a branch")
	}
}
