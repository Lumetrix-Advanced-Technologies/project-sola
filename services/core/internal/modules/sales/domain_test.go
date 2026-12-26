package sales

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

func TestManifestIsValid(t *testing.T) {
	m := New().Manifest()
	if err := module.ValidateManifest(m); err != nil {
		t.Fatalf("manifest invalid: %v", err)
	}
	sch, err := jsonschemax.Compile("settings/sales", m.Settings.Schema)
	if err != nil {
		t.Fatalf("settings schema: %v", err)
	}
	if err := sch.Validate(m.Settings.Defaults); err != nil {
		t.Fatalf("defaults do not satisfy the schema: %v", err)
	}
	// every default is declared, every declared property has a default
	props := m.Settings.Schema["properties"].(map[string]any)
	for k := range m.Settings.Defaults {
		if _, ok := props[k]; !ok {
			t.Errorf("default %q is not in the schema", k)
		}
	}
	for k := range props {
		if _, ok := m.Settings.Defaults[k]; !ok {
			t.Errorf("schema property %q has no default", k)
		}
	}
	// spec-mandated defaults
	want := map[string]any{"order_prefix": "SO", "delivery_charge_inside_dhaka_minor": 7000, "delivery_charge_outside_dhaka_minor": 13000,
		"free_delivery_over_minor": 0, "vat_inclusive": true, "default_tax_bps": 0, "order_reservation_ttl_minutes": 2880,
		"auto_cancel_unverified_hours": 72}
	for k, v := range want {
		if m.Settings.Defaults[k] != v {
			t.Errorf("default %s = %v, want %v", k, m.Settings.Defaults[k], v)
		}
	}
	// action input schemas compile
	for _, a := range m.Actions {
		if _, err := jsonschemax.Compile("actions/"+a.Key, a.InputSchema); err != nil {
			t.Errorf("action %s schema: %v", a.Key, err)
		}
	}
	// every status event is published, every published type is valid
	for _, s := range contracts.OrderStatuses {
		if s == contracts.StatusDraft {
			continue
		}
		found := false
		for _, p := range m.Publishes {
			found = found || p == s.EventType()
		}
		if !found {
			t.Errorf("Publishes lacks %s", s.EventType())
		}
	}
	for _, p := range m.Publishes {
		if !events.ValidType(p) {
			t.Errorf("invalid event type %q", p)
		}
		if p == "sales.order.confirmed" {
			t.Error("sales.order.confirmed must not exist (D-047)")
		}
	}
	// Consumes ⇔ subscriptions (ops shows Consumes; the relay runs Subscriptions)
	consumes := map[string]bool{}
	for _, c := range m.Consumes {
		consumes[c] = true
	}
	subscribed := map[string]bool{}
	for _, sub := range (&Module{}).subscriptions() {
		for _, typ := range sub.Types {
			subscribed[typ] = true
			if !consumes[typ] {
				t.Errorf("subscription %s handles %s, which Manifest.Consumes does not list", sub.Name, typ)
			}
		}
	}
	for c := range consumes {
		if !subscribed[c] {
			t.Errorf("Manifest.Consumes lists %s but no subscription handles it", c)
		}
	}
	perms := map[string]bool{}
	for _, p := range m.Permissions {
		perms[p.Key] = true
	}
	for _, k := range []string{PermRead, PermOrderManage, PermOrderTransition, PermReturnManage} {
		if !perms[k] {
			t.Errorf("permission %s missing", k)
		}
	}
}

func TestSettingsSchemaRejectsBadValues(t *testing.T) {
	sch := jsonschemax.MustCompile("settings/sales", New().Manifest().Settings.Schema)
	bad := []map[string]any{
		{"order_prefix": "so"},
		{"order_prefix": "TOO-LONG-PREFIX"},
		{"delivery_charge_inside_dhaka_minor": -1},
		{"default_tax_bps": 10001},
		{"verification_mode": "yolo"},
		{"auto_cancel_statuses": []any{"dispatched"}},
		{"unknown_key": true},
	}
	for _, b := range bad {
		if err := sch.Validate(b); err == nil {
			t.Errorf("schema accepted %v", b)
		}
	}
}

func TestDeliveryZone(t *testing.T) {
	inside := []string{"Dhaka", "ঢাকা"}
	tests := []struct {
		district string
		want     string
	}{
		{"Dhaka", ZoneInsideDhaka},
		{"dhaka", ZoneInsideDhaka},
		{" Dhaka District ", ZoneInsideDhaka},
		{"Dhaka City", ZoneInsideDhaka},
		{"ঢাকা", ZoneInsideDhaka},
		{"Gazipur", ZoneOutsideDhaka},
		{"Chattogram", ZoneOutsideDhaka},
		{"", ZoneOutsideDhaka},
	}
	for _, tc := range tests {
		if got := deliveryZone(tc.district, inside); got != tc.want {
			t.Errorf("deliveryZone(%q) = %s, want %s", tc.district, got, tc.want)
		}
	}
}

func TestTaxCode(t *testing.T) {
	for bp, want := range map[int64]string{0: "VAT0", 1500: "VAT15", 750: "VAT7.5", 500: "VAT5", 1525: "VAT15.25"} {
		if got := taxCode(bp); got != want {
			t.Errorf("taxCode(%d) = %s, want %s", bp, got, want)
		}
	}
}

func TestDerivePaymentMethod(t *testing.T) {
	tests := []struct {
		req         string
		paid, total int64
		want        string
	}{
		{"", 0, 1000, PayCOD},
		{"cod", 0, 1000, PayCOD},
		{"bkash", 0, 1000, PayPrepaid},
		{"bkash", 1000, 1000, PayPrepaid},
		{"cod", 200, 1000, PayPartial},
		{"partial", 0, 1000, PayPartial},
		{"prepaid", 1200, 1000, PayPrepaid},
	}
	for _, tc := range tests {
		if got := derivePaymentMethod(tc.req, tc.paid, tc.total); got != tc.want {
			t.Errorf("derivePaymentMethod(%q,%d,%d) = %s, want %s", tc.req, tc.paid, tc.total, got, tc.want)
		}
	}
}

func TestNumbering(t *testing.T) {
	if got := formatNumber(seriesName("SO", 2026), 123, 6); got != "SO-2026-000123" {
		t.Fatalf("got %s", got)
	}
	if got := formatNumber(seriesName("RET", 2027), 1, 4); got != "RET-2027-0001" {
		t.Fatalf("got %s", got)
	}
}

func TestReturnStateMachine(t *testing.T) {
	ok := [][2]string{{ReturnRequested, ReturnReceived}, {ReturnRequested, ReturnRejected}, {ReturnReceived, ReturnRefunded}}
	bad := [][2]string{{ReturnRequested, ReturnRefunded}, {ReturnReceived, ReturnRejected}, {ReturnRefunded, ReturnRequested},
		{ReturnRejected, ReturnReceived}}
	for _, p := range ok {
		if !canReturnTransition(p[0], p[1]) {
			t.Errorf("%s → %s should be allowed", p[0], p[1])
		}
	}
	for _, p := range bad {
		if canReturnTransition(p[0], p[1]) {
			t.Errorf("%s → %s should be rejected", p[0], p[1])
		}
	}
}

func TestLineRefund(t *testing.T) {
	// 3 × ৳500 = 1500, line discount 0, order discount share 150, VAT inclusive: refund 2/3 of 1350 = 900
	l := Line{Qty: qty.Int(3), AmountMinor: 150000, OrderDiscountMinor: 15000, TaxMinor: 0}
	got, err := lineRefund(l, qty.Int(2), true, "BDT")
	if err != nil || got != 90000 {
		t.Fatalf("refund = %d, %v; want 90000", got, err)
	}
	// VAT exclusive adds the line's VAT: (1500 − 150 + 202.5→202) × 1/3
	l = Line{Qty: qty.Int(3), AmountMinor: 150000, OrderDiscountMinor: 15000, TaxMinor: 20250}
	got, _ = lineRefund(l, qty.Int(1), false, "BDT")
	if got != 51750 {
		t.Fatalf("exclusive refund = %d, want 51750", got)
	}
}

func TestEventPayloadHasNoPII(t *testing.T) {
	s := &service{d: &module.Deps{}}
	cid := uuid.New()
	now := time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC)
	o := &Order{ID: uuid.New(), Number: "SO-2026-000001", Status: contracts.StatusPendingVerification, Channel: contracts.ChannelMessenger,
		ContactID: &cid, Customer: contracts.Customer{Name: "Nusrat Jahan", Phone: "+8801711000101", Email: "n@example.com"},
		ShippingAddress: contracts.Address{Line1: "House 12, Road 7", Area: "Dhanmondi", District: "Dhaka", Country: "BD"},
		Currency:        "BDT", Notes: "call me at 01711000101", VoucherCode: "SECRET-CODE", CreatedAt: now, Version: 2,
		Lines: []Line{{ID: uuid.New(), ProductID: uuid.New(), SKU: "PJ-12-M", Name: "Panjabi", Qty: qty.Int(1), UnitPriceMinor: 250000,
			AmountMinor: 250000, LineTotalMinor: 250000}}}
	o.finalize()
	from := contracts.StatusDraft
	ev := s.buildOrderEvent(o, &from, "confirmed", audit.System("sales"), nil)
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"Nusrat", "1711000101", "n@example.com", "House 12", "Dhanmondi", "SECRET-CODE", "call me"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("event payload leaks %q: %s", leak, b)
		}
	}
	if !ev.VoucherApplied || ev.Snapshot.ShippingAddress.District != "Dhaka" || ev.Snapshot.Number != o.Number {
		t.Errorf("payload lost non-PII facts: %+v", ev.Snapshot)
	}
}

func TestCleanTextKeepsUTF8(t *testing.T) {
	s := strings.Repeat("ডেলিভারি ", 40) // 3-byte runes
	for _, max := range []int{1, 2, 5, 100, 199, 200, 1000} {
		got := cleanText(s, max)
		if len(got) > max || !utf8.ValidString(got) {
			t.Fatalf("cleanText(max=%d) = %d bytes, valid=%v", max, len(got), utf8.ValidString(got))
		}
	}
	if got := cleanText("  ok  ", 10); got != "ok" {
		t.Fatalf("trim: %q", got)
	}
	if got := cleanText("a\xffb", 10); !utf8.ValidString(got) {
		t.Fatalf("invalid input kept: %q", got)
	}
}

func TestDecodeOptional(t *testing.T) {
	mk := func(body string, length int64) *http.Request {
		r := httptest.NewRequest("POST", "/x", strings.NewReader(body))
		r.ContentLength = length
		return r
	}
	var in ReasonInput
	for _, r := range []*http.Request{mk("", 0), mk("", -1), mk("  \n", -1)} {
		if err := decodeOptional(r, &in); err != nil {
			t.Fatalf("empty body: %v", err)
		}
	}
	if err := decodeOptional(mk(`{"reason":"late"}`, -1), &in); err != nil || in.Reason != "late" {
		t.Fatalf("chunked body: %v %q", err, in.Reason)
	}
	if err := decodeOptional(mk(`{"bogus":1}`, 11), &in); err == nil {
		t.Fatal("unknown field accepted")
	}
}

// A platform-collected order closed without delivery: the channel pays its buyer back, the merchant owes no refund
// (2026-12-05 review: a returned Daraz prepaid order showed its whole total as refund due).
func TestPlatformCollectedOrderNeverShowsRefundDue(t *testing.T) {
	for _, collected := range []bool{true, false} {
		o := Order{Status: contracts.StatusReturned, TotalMinor: 106000, PaidMinor: 106000,
			Source: Source{Marketplace: &contracts.MarketplaceRef{Platform: "daraz", PlatformCollected: collected}}}
		o.finalize()
		want := int64(106000)
		if collected {
			want = 0
		}
		if o.RefundDueMinor != want {
			t.Fatalf("platform_collected=%v: refund due %d, want %d", collected, o.RefundDueMinor, want)
		}
	}
}
