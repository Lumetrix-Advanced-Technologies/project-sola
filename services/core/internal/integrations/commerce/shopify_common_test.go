package commerce

// Unit tests of the helpers shared by the live adapters (shopify_common.go).

import (
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/money"
)

func TestLiveDecimalMinorAndFormat(t *testing.T) {
	for _, tc := range []struct {
		in, cur string
		want    int64
	}{
		{"1299.50", "BDT", 129950}, {"1,299.5", "BDT", 129950}, {"12", "BDT", 1200}, {"-3.10", "BDT", -310}, {"", "BDT", 0},
		{"1099.0000", "BDT", 109900}, {"10.125", "BDT", 1012}, {"10.135", "BDT", 1014}, {"-10.125", "BDT", -1012},
		{"1500", "JPY", 1500}, {"1.2345", "KWD", 1234}, {"0.005", "USD", 0}, {"0.015", "USD", 2},
	} {
		got, err := decimalMinor(tc.in, tc.cur)
		if err != nil || got.Minor != tc.want || got.Currency != tc.cur {
			t.Errorf("decimalMinor(%q, %s) = %v, %v; want %d", tc.in, tc.cur, got, err, tc.want)
		}
	}
	for _, bad := range []string{"12a", "1e400x", "--1"} {
		if _, err := decimalMinor(bad, "BDT"); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, tc := range []struct {
		a    money.Amount
		want string
	}{{money.BDT(129950), "1299.50"}, {money.BDT(5), "0.05"}, {money.BDT(-310), "-3.10"}, {money.New(1500, "JPY"), "1500"}, {money.New(1234, "KWD"), "1.234"}} {
		if got := minorDecimal(tc.a); got != tc.want {
			t.Errorf("minorDecimal(%v) = %q, want %q", tc.a, got, tc.want)
		}
	}
}

func TestLiveBalanceOrder(t *testing.T) {
	line := func(unit, qty, disc int64) ExternalLine {
		return ExternalLine{ExternalVariantID: "v", Quantity: qty, UnitPrice: money.BDT(unit), Discount: money.BDT(disc)}
	}
	// a fee line the channel adds to the total becomes shipping (the buyer paid it)
	o := ExternalOrder{ExternalID: "1", Currency: "BDT", Lines: []ExternalLine{line(50000, 2, 10000)}, Shipping: money.BDT(6000), Total: money.BDT(98000)}
	balanceOrder(&o)
	if o.Shipping.Minor != 8000 || o.Validate() != nil {
		t.Fatalf("fee: %+v %v", o, o.Validate())
	}
	// an unallocated discount becomes order discount
	o = ExternalOrder{ExternalID: "1", Currency: "BDT", Lines: []ExternalLine{line(85050, 1, 0)}, Shipping: money.BDT(6000), Total: money.BDT(85050)}
	balanceOrder(&o)
	if o.Discount.Minor != 6000 || o.Validate() != nil {
		t.Fatalf("discount: %+v", o)
	}
	// tax-inclusive totals are left alone
	o = ExternalOrder{ExternalID: "1", Currency: "BDT", Lines: []ExternalLine{line(10000, 1, 0)}, Tax: money.BDT(1500), Total: money.BDT(10000)}
	balanceOrder(&o)
	if o.Discount.Minor != 0 || o.Shipping.Minor != 0 {
		t.Fatalf("inclusive: %+v", o)
	}
}

func TestLiveScanCursor(t *testing.T) {
	now := time.Date(2026, 12, 4, 6, 0, 0, 0, time.UTC)
	sc := openScan("", now, 30*24*time.Hour)
	if !sc.Initial || !sc.Since.Equal(now.Add(-30*24*time.Hour)) || !sc.ScanStart.Equal(now) {
		t.Fatalf("fresh %+v", sc)
	}
	if bad := openScan("not-a-cursor", now, time.Hour); !bad.Initial || !bad.Since.Equal(now.Add(-time.Hour)) {
		t.Fatalf("foreign cursor %+v", bad)
	}
	sc.see(now.Add(-time.Minute)) // modified during the scan window
	next := openScan(sc.done(now.Add(time.Minute)), now, 0)
	if next.Initial || !next.Since.Equal(now.Add(-scanOverlap)) || !next.ScanStart.Equal(now.Add(time.Minute)) {
		t.Fatalf("overlap: %+v", next)
	}
	old := openScan("", now, time.Hour)
	old.see(now.Add(-50 * time.Minute))
	if n := openScan(old.done(now), now, 0); !n.Since.Equal(now.Add(-50 * time.Minute)) {
		t.Fatalf("max seen: %+v", n)
	}
	idle := openScan("", now, time.Hour) // nothing seen: no progress (the platform clock is unknown)
	if n := openScan(idle.done(now), now, 0); !n.Since.Equal(now.Add(-time.Hour)) {
		t.Fatalf("idle: %+v", n)
	}
	held := openScan("", now, 48*time.Hour)
	held.see(now.Add(-time.Hour))
	held.hold(now.Add(-30 * time.Hour)) // an unsettled payout keeps the scan there
	if n := openScan(held.done(now), now, 0); !n.Since.Equal(now.Add(-30 * time.Hour)) {
		t.Fatalf("hold: %+v", n)
	}
	// history: closed before the first scan began is never imported, whatever later scan re-reads it
	hist := openScan(next.encode(), now, 0)
	if !hist.ClosedBefore.Equal(now) ||
		!hist.skipHistory(ExternalOrder{Status: OrderDelivered, UpdatedAt: now.Add(-time.Second)}) ||
		hist.skipHistory(ExternalOrder{Status: OrderDelivered, UpdatedAt: now.Add(time.Second)}) ||
		hist.skipHistory(ExternalOrder{Status: OrderPaid, UpdatedAt: now.Add(-time.Hour)}) {
		t.Fatalf("history rule %+v", hist)
	}
	cont := openScan(sc.more("page-2"), now.Add(time.Hour), 0)
	if cont.Page != "page-2" || !cont.Initial || !cont.ScanStart.Equal(now) {
		t.Fatalf("continue: %+v", cont)
	}
}

func TestShopifyCODDetection(t *testing.T) {
	for g, want := range map[string]bool{"Cash on Delivery (COD)": true, "cod": true, "cash_on_delivery": true, "Barcode Pay": false,
		"manual": false, "shopify_payments": false, "bKash": false} {
		if shopifyCOD([]string{g}) != want {
			t.Errorf("%q: want %v", g, want)
		}
	}
}
