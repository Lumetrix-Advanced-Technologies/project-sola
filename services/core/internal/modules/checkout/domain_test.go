package checkout

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/seed"
)

func TestManifestIsValid(t *testing.T) {
	m := New().Manifest()
	if err := module.ValidateManifest(m); err != nil {
		t.Fatalf("manifest invalid: %v", err)
	}
	sch, err := jsonschemax.Compile("settings/checkout", m.Settings.Schema)
	if err != nil {
		t.Fatalf("settings schema: %v", err)
	}
	if err := sch.Validate(m.Settings.Defaults); err != nil {
		t.Fatalf("defaults do not satisfy the schema: %v", err)
	}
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
	// spec-mandated settings and defaults
	want := map[string]any{"link_ttl_hours": 72, "allow_qty_edit": true, "max_qty_per_line": 10, "require_address_area": false, "public_base_url": "",
		"show_powered_by": true} // D-587: the "Powered by owletly" footer is on by default, the merchant may turn it off
	for k, v := range want {
		if m.Settings.Defaults[k] != v {
			t.Errorf("default %s = %v, want %v", k, m.Settings.Defaults[k], v)
		}
	}
	// Bangladesh: cash on delivery and bKash (Nagad: Owletly's own subscriptions only, founders 2026-12-07); card elsewhere
	if pm, _ := m.Settings.Defaults["payment_methods"].([]any); len(pm) != 3 || pm[0] != "cod" || pm[1] != "bkash" || pm[2] != "card" {
		t.Errorf("payment_methods default = %v", m.Settings.Defaults["payment_methods"])
	}
	// every setting key decodes into the Settings struct (a typo in a json tag would silently drop a tunable)
	for k := range props {
		found := false
		for _, f := range []string{"link_ttl_hours", "order_status_ttl_hours", "advance_fee_link_ttl_hours", "max_link_ttl_hours", "allow_qty_edit",
			"max_qty_per_line", "max_cart_lines", "payment_methods", "require_address_area", "public_base_url", "link_path_prefix", "merchant_name",
			"logo_color", "show_powered_by", "submit_attempts_per_hour", "quote_requests_per_hour", "status_poll_seconds", "purge_after_days",
			"legacy_wallet_methods", "online_hold_grace_minutes"} {
			if f == k {
				found = true
			}
		}
		if !found {
			t.Errorf("setting %q is not covered by this test's key list (add it, and to the Settings struct)", k)
		}
	}
	// schema rejects garbage
	for name, bad := range map[string]map[string]any{
		"unknown key":      {"nope": 1},
		"ttl zero":         {"link_ttl_hours": 0},
		"no payment":       {"payment_methods": []any{}},
		"unknown payment":  {"payment_methods": []any{"paypal"}},
		"grace too long":   {"online_hold_grace_minutes": 5000},
		"duplicate":        {"payment_methods": []any{"cod", "cod"}},
		"bad base url":     {"public_base_url": "javascript:alert(1)"},
		"bad path":         {"link_path_prefix": "/a b"},
		"bad colour":       {"logo_color": "orange"},
		"qty too high":     {"max_qty_per_line": 100000},
		"negative purge":   {"purge_after_days": -1},
		"poll too fast":    {"status_poll_seconds": 0},
		"attempts zero":    {"submit_attempts_per_hour": 0},
		"ttl cap too high": {"max_link_ttl_hours": 99999},
	} {
		merged := map[string]any{}
		for k, v := range m.Settings.Defaults {
			merged[k] = v
		}
		for k, v := range bad {
			merged[k] = v
		}
		if err := sch.Validate(merged); err == nil {
			t.Errorf("%s: schema accepted %v", name, bad)
		}
	}
	for _, a := range m.Actions {
		if _, err := jsonschemax.Compile("actions/"+a.Key, a.InputSchema); err != nil {
			t.Errorf("action %s schema: %v", a.Key, err)
		}
	}
	// spec: permissions, flag, actions
	perms := map[string]bool{}
	for _, p := range m.Permissions {
		perms[p.Key] = true
	}
	if !perms["checkout.read"] || !perms["checkout.link.manage"] || !perms["checkout.settings.manage"] || len(perms) != 3 {
		t.Errorf("permissions = %v", perms)
	}
	if len(m.Flags) != 1 || m.Flags[0].Key != "checkout.vouchers" {
		t.Errorf("flags = %+v", m.Flags)
	}
	acts := map[string]bool{}
	for _, a := range m.Actions {
		acts[a.Key] = true
	}
	if !acts["checkout.revoke_link"] || !acts["checkout.purge_expired_links"] {
		t.Errorf("actions = %v", acts)
	}
}

func TestLinkState(t *testing.T) {
	now := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Hour), now.Add(time.Hour)
	rev := past
	sub := past
	cases := []struct {
		name string
		l    Link
		want string
	}{
		{"fresh", Link{ExpiresAt: future, MaxUses: 1}, StateOpen},
		{"expired", Link{ExpiresAt: past, MaxUses: 1}, StateExpired},
		{"expires exactly now", Link{ExpiresAt: now, MaxUses: 1}, StateExpired},
		{"revoked beats everything", Link{ExpiresAt: past, RevokedAt: &rev, SubmittedAt: &sub, MaxUses: 1}, StateRevoked},
		{"submitted stays submitted after expiry", Link{ExpiresAt: past, SubmittedAt: &sub, Uses: 1, MaxUses: 1}, StateSubmitted},
		{"used up", Link{ExpiresAt: future, Uses: 1, MaxUses: 1}, StateSubmitted},
		{"multi-use with uses left", Link{ExpiresAt: future, Uses: 1, MaxUses: 3}, StateOpen},
	}
	for _, c := range cases {
		if got := c.l.State(now); got != c.want {
			t.Errorf("%s: state = %s, want %s", c.name, got, c.want)
		}
	}
}

func TestPickLines(t *testing.T) {
	a, b, c, tpl, variant := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	base := []contracts.CartLine{{ProductID: a, Qty: qty.Int(1)}, {ProductID: b, Qty: qty.Int(2)}}
	edit := lineRule{AllowEdit: true, MaxQty: qty.Int(10)}
	locked := lineRule{AllowEdit: false, MaxQty: qty.Int(10)}
	none := func(_, _ uuid.UUID) (bool, error) { return false, nil }
	isVariant := func(v, t uuid.UUID) (bool, error) { return v == variant && t == tpl, nil }
	boom := func(_, _ uuid.UUID) (bool, error) { return false, errors.New("catalog down") }
	p := func(id uuid.UUID, n int64) reqLine { return reqLine{ProductID: id, Qty: qty.Int(n)} }

	cases := []struct {
		name     string
		base     []contracts.CartLine
		req      []reqLine
		rule     lineRule
		isVar    func(v, t uuid.UUID) (bool, error)
		wantQty  []int64 // qty per kept line, in base order
		wantProd []uuid.UUID
		errCode  string // apperr code ("" = ok)
		errField string
	}{
		{"empty request keeps the cart", base, nil, edit, none, []int64{1, 2}, []uuid.UUID{a, b}, "", ""},
		{"empty request on a locked link", base, nil, locked, none, []int64{1, 2}, []uuid.UUID{a, b}, "", ""},
		{"change a quantity", base, []reqLine{p(a, 3), p(b, 2)}, edit, none, []int64{3, 2}, []uuid.UUID{a, b}, "", ""},
		{"request order does not matter", base, []reqLine{p(b, 5), p(a, 1)}, edit, none, []int64{1, 5}, []uuid.UUID{a, b}, "", ""},
		{"remove a line by leaving it out", base, []reqLine{p(b, 2)}, edit, none, []int64{2}, []uuid.UUID{b}, "", ""},
		{"quantity at the limit", base, []reqLine{p(a, 10), p(b, 2)}, edit, none, []int64{10, 2}, []uuid.UUID{a, b}, "", ""},
		{"quantity over the limit", base, []reqLine{p(a, 11), p(b, 2)}, edit, none, nil, nil, "validation_failed", "lines[0].qty"},
		{"zero quantity", base, []reqLine{p(a, 0), p(b, 2)}, edit, none, nil, nil, "validation_failed", "lines[0].qty"},
		{"negative quantity", base, []reqLine{p(a, -1)}, edit, none, nil, nil, "validation_failed", "lines[0].qty"},
		{"product not on the link", base, []reqLine{p(c, 1)}, edit, none, nil, nil, "validation_failed", "lines[0].product_id"},
		{"nil product", base, []reqLine{{Qty: qty.Int(1)}}, edit, none, nil, nil, "validation_failed", "lines[0].product_id"},
		{"same product twice", base, []reqLine{p(a, 1), p(a, 1)}, edit, none, nil, nil, "validation_failed", "lines[1].product_id"},
		{"more lines than the link has", base, []reqLine{p(a, 1), p(b, 1), p(c, 1)}, edit, none, nil, nil, "validation_failed", "lines"},
		{"locked link: same quantities are fine", base, []reqLine{p(a, 1), p(b, 2)}, locked, none, []int64{1, 2}, []uuid.UUID{a, b}, "", ""},
		{"locked link: quantity change", base, []reqLine{p(a, 2), p(b, 2)}, locked, none, nil, nil, "qty_edit_disabled", ""},
		{"locked link: removing a line", base, []reqLine{p(a, 1)}, locked, none, nil, nil, "qty_edit_disabled", ""},
		{"cart quantity above the setting keeps its own ceiling",
			[]contracts.CartLine{{ProductID: a, Qty: qty.Int(12)}}, []reqLine{p(a, 12)}, edit, none, []int64{12}, []uuid.UUID{a}, "", ""},
		{"cart quantity above the setting cannot grow", []contracts.CartLine{{ProductID: a, Qty: qty.Int(12)}}, []reqLine{p(a, 13)}, edit, none, nil, nil, "validation_failed", "lines[0].qty"},
		{"pick a variant of a template line", []contracts.CartLine{{ProductID: tpl, Qty: qty.Int(1)}, {ProductID: b, Qty: qty.Int(1)}},
			[]reqLine{p(variant, 2), p(b, 1)}, edit, isVariant, []int64{2, 1}, []uuid.UUID{variant, b}, "", ""},
		{"a variant of something else", base, []reqLine{p(variant, 1)}, edit, isVariant, nil, nil, "validation_failed", "lines[0].product_id"},
		{"catalog failure while checking variants", base, []reqLine{p(c, 1)}, edit, boom, nil, nil, "internal_error", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := pickLines(c.base, c.req, c.rule, c.isVar)
			if c.errCode != "" {
				if err == nil {
					t.Fatalf("want error %s, got %+v", c.errCode, got)
				}
				ae := apperr.From(err)
				if c.errCode == "internal_error" {
					if ae.Kind != apperr.KindInternal {
						t.Fatalf("err = %v, want internal", err)
					}
					return
				}
				if ae.Code != c.errCode {
					t.Fatalf("code = %s (%v), want %s", ae.Code, err, c.errCode)
				}
				if c.errField != "" {
					found := false
					for _, f := range ae.Fields {
						found = found || f.Field == c.errField
					}
					if !found {
						t.Fatalf("fields = %+v, want one on %s", ae.Fields, c.errField)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(got) != len(c.wantQty) {
				t.Fatalf("got %d lines, want %d", len(got), len(c.wantQty))
			}
			for i := range got {
				if got[i].Qty != qty.Int(c.wantQty[i]) || got[i].ProductID != c.wantProd[i] {
					t.Errorf("line %d = %s × %s, want %s × %d", i, got[i].ProductID, got[i].Qty, c.wantProd[i], c.wantQty[i])
				}
			}
		})
	}
}

func TestMergeCart(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	l := func(p uuid.UUID, q int64, v string) contracts.CartLine {
		return contracts.CartLine{ProductID: p, Qty: qty.Int(q), Variant: v}
	}
	got, err := mergeCart([]contracts.CartLine{l(a, 1, "M"), l(b, 2, ""), l(a, 2, "m"), l(a, 1, "L")}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Qty != qty.Int(3) || got[0].Variant != "M" || got[1].ProductID != b || got[2].Variant != "L" {
		t.Fatalf("merge = %+v", got)
	}
	for name, in := range map[string][]contracts.CartLine{
		"empty":        nil,
		"nil product":  {l(uuid.Nil, 1, "")},
		"zero qty":     {l(a, 0, "")},
		"negative qty": {l(a, -1, "")},
		"huge qty":     {{ProductID: a, Qty: qty.Int(maxCartQtyUnit + 1)}},
	} {
		if _, err := mergeCart(in, 10); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	var many []contracts.CartLine
	for i := 0; i < 4; i++ {
		many = append(many, l(uuid.New(), 1, ""))
	}
	if _, err := mergeCart(many, 3); err == nil {
		t.Error("more lines than max_cart_lines accepted")
	}
}

func TestNormalizeCustomer(t *testing.T) {
	cfg := Settings{PaymentMethods: []string{"cod", "bkash"}, RequireAddressArea: false}
	ok := customerInput{Name: "  Nusrat   Jahan ", Phone: "০১৭১২৩৪৫৬৭৮", Address: submitAddress{Line1: "House 12, Road 5", Area: "Dhanmondi", District: "dhaka district"},
		PaymentMethod: "BKASH", Note: "ring\x00 twice"}

	t.Run("happy path", func(t *testing.T) {
		got, err := normalizeCustomer(ok, cfg, true, saved{})
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != "Nusrat Jahan" || got.Phone != "+8801712345678" || got.Address.District != "Dhaka" || got.Address.Division != "Dhaka" ||
			got.Address.Country != "BD" || got.PaymentMethod != "bkash" || got.Note != "ring twice" {
			t.Fatalf("normalised = %+v", got)
		}
	})

	cases := []struct {
		name   string
		mut    func(*customerInput)
		cfg    Settings
		fields []string
		code   string
	}{
		{"missing name", func(i *customerInput) { i.Name = " " }, cfg, []string{"name"}, ""},
		{"one letter name", func(i *customerInput) { i.Name = "A" }, cfg, []string{"name"}, ""},
		{"missing phone", func(i *customerInput) { i.Phone = "" }, cfg, []string{"phone"}, ""},
		{"landline", func(i *customerInput) { i.Phone = "029876543" }, cfg, []string{"phone"}, ""},
		{"foreign number", func(i *customerInput) { i.Phone = "+14155550123" }, cfg, []string{"phone"}, ""},
		{"short address", func(i *customerInput) { i.Address.Line1 = "H 1" }, cfg, []string{"address.line1"}, ""},
		{"missing district", func(i *customerInput) { i.Address.District = "" }, cfg, []string{"address.district"}, ""},
		{"made-up district", func(i *customerInput) { i.Address.District = "Atlantis" }, cfg, []string{"address.district"}, ""},
		{"area required", func(i *customerInput) { i.Address.Area = "" }, Settings{PaymentMethods: cfg.PaymentMethods, RequireAddressArea: true}, []string{"address.area"}, ""},
		{"payment not offered", func(i *customerInput) { i.PaymentMethod = "nagad" }, cfg, []string{"payment_method"}, ""},
		{"voucher while disabled", func(i *customerInput) { i.VoucherCode = "WELCOME10" }, cfg, nil, "vouchers_disabled"},
		{"everything wrong at once", func(i *customerInput) { *i = customerInput{PaymentMethod: "card"} }, cfg,
			[]string{"name", "phone", "address.line1", "address.district", "payment_method"}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := ok
			c.mut(&in)
			_, err := normalizeCustomer(in, c.cfg, false, saved{})
			if err == nil {
				t.Fatal("want an error")
			}
			ae := apperr.From(err)
			if c.code != "" {
				if ae.Code != c.code {
					t.Fatalf("code = %s, want %s", ae.Code, c.code)
				}
				return
			}
			if ae.Code != "validation_failed" {
				t.Fatalf("code = %s, want validation_failed", ae.Code)
			}
			got := map[string]bool{}
			for _, f := range ae.Fields {
				got[f.Field] = true
			}
			for _, f := range c.fields {
				if !got[f] {
					t.Errorf("no field error on %s (have %+v)", f, ae.Fields)
				}
			}
			if len(got) != len(c.fields) {
				t.Errorf("field errors = %+v, want exactly %v", ae.Fields, c.fields)
			}
		})
	}

	t.Run("blank fields fall back to the saved contact", func(t *testing.T) {
		addr := contracts.Address{Line1: "Flat 4B, Green Road", Area: "Farmgate", District: "Dhaka"}
		got, err := normalizeCustomer(customerInput{}, cfg, false, saved{Name: "Farhana Akter", Phone: "+8801711500001", Address: &addr})
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != "Farhana Akter" || got.Phone != "+8801711500001" || got.Address.Line1 != "Flat 4B, Green Road" || got.Address.District != "Dhaka" ||
			got.PaymentMethod != "cod" {
			t.Fatalf("fallback = %+v", got)
		}
	})
	t.Run("typed values beat the saved contact", func(t *testing.T) {
		addr := contracts.Address{Line1: "Flat 4B, Green Road", District: "Dhaka"}
		got, err := normalizeCustomer(ok, cfg, false, saved{Name: "Someone Else", Phone: "+8801911111111", Address: &addr})
		if err != nil || got.Name == "Someone Else" || got.Phone != "+8801712345678" || got.Address.Line1 != "House 12, Road 5" {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
	t.Run("voucher when enabled", func(t *testing.T) {
		in := ok
		in.VoucherCode = " welcome 10 "
		got, err := normalizeCustomer(in, cfg, true, saved{})
		if err != nil || got.VoucherCode != "welcome10" {
			t.Fatalf("got %+v, %v", got, err)
		}
	})
	t.Run("default payment is cod, or the first enabled method", func(t *testing.T) {
		in := ok
		in.PaymentMethod = ""
		got, _ := normalizeCustomer(in, cfg, false, saved{})
		if got.PaymentMethod != "cod" {
			t.Fatalf("default = %s", got.PaymentMethod)
		}
		got, err := normalizeCustomer(in, Settings{PaymentMethods: []string{"nagad"}}, false, saved{})
		if err != nil || got.PaymentMethod != "nagad" {
			t.Fatalf("no cod: default = %s, %v", got.PaymentMethod, err)
		}
	})
}

func TestDistricts(t *testing.T) {
	if len(Districts) != 64 {
		t.Fatalf("districts = %d, want 64", len(Districts))
	}
	ids := map[string]bool{}
	byDiv := map[string]int{}
	for _, d := range Districts {
		if d.ID == "" || d.Name == "" || d.NameBN == "" || DivisionName(d.Division) == "" {
			t.Errorf("incomplete district %+v", d)
		}
		if ids[d.ID] {
			t.Errorf("duplicate id %s", d.ID)
		}
		ids[d.ID] = true
		byDiv[d.Division]++
	}
	want := map[string]int{"dhaka": 13, "chattogram": 11, "rajshahi": 8, "khulna": 10, "barishal": 6, "sylhet": 4, "rangpur": 8, "mymensingh": 4}
	for k, v := range want {
		if byDiv[k] != v {
			t.Errorf("division %s has %d districts, want %d", k, byDiv[k], v)
		}
	}
	if len(Divisions) != 8 {
		t.Errorf("divisions = %d", len(Divisions))
	}
	lookups := map[string]string{
		"Dhaka": "Dhaka", "dhaka": "Dhaka", " DHAKA ": "Dhaka", "ঢাকা": "Dhaka", "Dhaka District": "Dhaka", "Dhaka City": "Dhaka", "ঢাকা জেলা": "Dhaka",
		"Chittagong": "Chattogram", "চট্টগ্রাম": "Chattogram", "Comilla": "Cumilla", "Barisal": "Barishal", "Bogra": "Bogura", "Jessore": "Jashore",
		"cox-s-bazar": "Cox's Bazar", "Cox's Bazar": "Cox's Bazar", "Coxs Bazar": "Cox's Bazar", "cox bazar": "Cox's Bazar", "Jhalakathi": "Jhalokathi",
		"Maulvibazar": "Moulvibazar", "Netrakona": "Netrokona", "Chapai Nawabganj": "Chapainawabganj", "Narayanganj": "Narayanganj",
	}
	for in, want := range lookups {
		d, ok := LookupDistrict(in)
		if !ok || d.Name != want {
			t.Errorf("LookupDistrict(%q) = %q, %v; want %q", in, d.Name, ok, want)
		}
	}
	for _, bad := range []string{"", "  ", "Atlantis", "Dhaka Division 9", "১২৩"} {
		if d, ok := LookupDistrict(bad); ok {
			t.Errorf("LookupDistrict(%q) = %q, want no match", bad, d.Name)
		}
	}
	// every district resolves from its own id, English and Bangla names
	for _, d := range Districts {
		for _, k := range []string{d.ID, d.Name, d.NameBN} {
			if got, ok := LookupDistrict(k); !ok || got.ID != d.ID {
				t.Errorf("district %s does not resolve from %q (got %q, %v)", d.ID, k, got.ID, ok)
			}
		}
	}
}

func TestMasking(t *testing.T) {
	for in, want := range map[string]string{"+8801712345678": "01•••••5678", "+8801911500007": "01•••••0007", "": ""} {
		if got := maskPhone(in); got != want {
			t.Errorf("maskPhone(%q) = %q, want %q", in, got, want)
		}
	}
	if got := maskLine1("House 12, Road 5"); got != "Hous•••" {
		t.Errorf("maskLine1 = %q", got)
	}
	if got := maskLine1("ঢাকা বাসা ১২"); got != "ঢাকা•••" {
		t.Errorf("maskLine1 (bangla) = %q", got)
	}
	if got := maskLine1("H1"); got != "••" {
		t.Errorf("maskLine1 short = %q", got)
	}
	if strings.Contains(maskPhone("+8801712345678"), "712345") {
		t.Error("masked phone leaks middle digits")
	}
}

func TestCleanText(t *testing.T) {
	cases := map[string]string{
		"  a   b\t c ": "a b c", "x\x00y": "xy", "\x07bell": "bell", "": "", "   ": "", "line1\nline2": "line1 line2",
	}
	for in, want := range cases {
		if got := cleanText(in, 100); got != want {
			t.Errorf("cleanText(%q) = %q, want %q", in, got, want)
		}
	}
	if n := len([]rune(cleanText(strings.Repeat("ক", 500), 120))); n != 120 {
		t.Errorf("rune truncation = %d, want 120", n)
	}
}

func TestClientClass(t *testing.T) {
	for ua, want := range map[string]string{
		"Mozilla/5.0 (Linux; Android 13; SM-A135F) AppleWebKit/537.36 Mobile Safari/537.36":                      "mobile",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15":                            "mobile",
		"Mozilla/5.0 (Linux; Android 12) [FB_IAB/MESSENGER;FBAV/430.0.0.0.0]":                                    "mobile",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120 Safari/537": "desktop",
		"": "desktop",
	} {
		if got := clientClass(ua); got != want {
			t.Errorf("clientClass(%q) = %s, want %s", ua, got, want)
		}
	}
}

func TestCustomerStageAndNextAction(t *testing.T) {
	type row struct {
		status contracts.OrderStatus
		stage  string
		next   string
		poll   int
	}
	for _, r := range []row{
		{contracts.StatusDraft, StageReceived, NextNone, 5},
		{contracts.StatusPendingVerification, StageVerifying, NextNone, 5},
		{contracts.StatusVoiceConfirming, StageVerifying, NextAwaitCall, 5},
		{contracts.StatusAdvanceRequired, StageAwaitingPayment, NextPayAdvance, 5},
		{contracts.StatusReadyForDispatch, StageConfirmed, NextNone, 60},
		{contracts.StatusDispatched, StageShipped, NextNone, 120},
		{contracts.StatusDelivered, StageDelivered, NextNone, 0},
		{contracts.StatusRefused, StageReturned, NextNone, 0},
		{contracts.StatusReturned, StageReturned, NextNone, 0},
		{contracts.StatusCancelled, StageCancelled, NextNone, 0},
	} {
		if got := customerStage(r.status); got != r.stage {
			t.Errorf("stage(%s) = %s, want %s", r.status, got, r.stage)
		}
		if got := nextActionType(r.status); got != r.next {
			t.Errorf("next(%s) = %s, want %s", r.status, got, r.next)
		}
		if got := pollAfter(r.status, 5); got != r.poll {
			t.Errorf("poll(%s) = %d, want %d", r.status, got, r.poll)
		}
	}
	// every contract status maps to a stage (a new status must not fall through silently)
	for _, s := range contracts.OrderStatuses {
		if customerStage(s) == "" {
			t.Errorf("status %s has no customer stage", s)
		}
	}
}

func TestPlanLink(t *testing.T) {
	cfg := Settings{MaxCartLines: 3}
	pid, oid := uuid.New(), uuid.New()
	cart := []contracts.CartLine{{ProductID: pid, Qty: qty.Int(1)}}
	money1 := func(n int64) *money.Amount { return &money.Amount{Minor: n, Currency: "BDT"} }
	cases := []struct {
		name  string
		in    contracts.LinkInput
		want  string // kind
		field string // expected invalid field
	}{
		{"default purpose is checkout", contracts.LinkInput{Cart: cart}, KindCart, ""},
		{"checkout cart", contracts.LinkInput{Purpose: PurposeCheckout, Cart: cart}, KindCart, ""},
		{"checkout draft order", contracts.LinkInput{Purpose: PurposeCheckout, OrderID: &oid}, KindOrder, ""},
		{"checkout needs something", contracts.LinkInput{Purpose: PurposeCheckout}, "", "cart"},
		{"cart and order together", contracts.LinkInput{Purpose: PurposeCheckout, Cart: cart, OrderID: &oid}, "", "order_id"},
		{"live needs a cart", contracts.LinkInput{Purpose: PurposeLiveCheckout, OrderID: &oid}, "", "cart"},
		{"live cart", contracts.LinkInput{Purpose: PurposeLiveCheckout, Cart: cart, ReservationRef: "live:1"}, KindCart, ""},
		{"advance fee", contracts.LinkInput{Purpose: PurposeAdvanceFee, OrderID: &oid, Amount: money1(7000)}, KindOrder, ""},
		{"advance fee without amount", contracts.LinkInput{Purpose: PurposeAdvanceFee, OrderID: &oid}, "", "amount"},
		{"advance fee zero amount", contracts.LinkInput{Purpose: PurposeAdvanceFee, OrderID: &oid, Amount: money1(0)}, "", "amount"},
		{"advance fee without order", contracts.LinkInput{Purpose: PurposeAdvanceFee, Amount: money1(1)}, "", "order_id"},
		{"order status", contracts.LinkInput{Purpose: PurposeOrderStatus, OrderID: &oid}, KindOrder, ""},
		{"order status without order", contracts.LinkInput{Purpose: PurposeOrderStatus}, "", "order_id"},
		{"unknown purpose", contracts.LinkInput{Purpose: "admin_login", Cart: cart}, "", "purpose"},
		{"negative ttl", contracts.LinkInput{Cart: cart, TTL: -time.Second}, "", "ttl"},
		{"unknown channel", contracts.LinkInput{Cart: cart, Channel: "telegram"}, "", "channel"},
		{"too many lines", contracts.LinkInput{Cart: []contracts.CartLine{{ProductID: uuid.New(), Qty: qty.Int(1)}, {ProductID: uuid.New(), Qty: qty.Int(1)},
			{ProductID: uuid.New(), Qty: qty.Int(1)}, {ProductID: uuid.New(), Qty: qty.Int(1)}}}, "", "cart"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, err := planLink(c.in, cfg)
			if c.field != "" {
				if err == nil {
					t.Fatalf("want an error on %s, got %+v", c.field, p)
				}
				ae := apperr.From(err)
				found := false
				for _, f := range ae.Fields {
					found = found || f.Field == c.field
				}
				if !found {
					t.Fatalf("fields = %+v, want %s", ae.Fields, c.field)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if p.Kind != c.want {
				t.Fatalf("kind = %s, want %s", p.Kind, c.want)
			}
		})
	}
	p, _ := planLink(contracts.LinkInput{Cart: cart}, cfg)
	if p.Channel != contracts.ChannelWeb {
		t.Errorf("default channel = %s", p.Channel)
	}
	p, _ = planLink(contracts.LinkInput{Purpose: PurposeLiveCheckout, Cart: cart}, cfg)
	if p.Channel != contracts.ChannelLiveStream {
		t.Errorf("live default channel = %s", p.Channel)
	}
}

func TestSettingsTTLAndURL(t *testing.T) {
	cfg := Settings{LinkTTLHours: 72, OrderStatusTTLHours: 720, AdvanceFeeLinkTTLHours: 24, MaxLinkTTLHours: 100, LinkPathPrefix: "/o"}
	cases := []struct {
		purpose string
		req     time.Duration
		want    time.Duration
	}{
		{PurposeCheckout, 0, 72 * time.Hour},
		{PurposeLiveCheckout, 0, 72 * time.Hour},
		{PurposeLiveCheckout, 10 * time.Minute, 10 * time.Minute},
		{PurposeAdvanceFee, 0, 24 * time.Hour},
		{PurposeOrderStatus, 0, 100 * time.Hour}, // 720 h capped by max_link_ttl_hours
		{PurposeCheckout, 1000 * time.Hour, 100 * time.Hour},
	}
	for _, c := range cases {
		if got := cfg.ttlFor(c.purpose, c.req); got != c.want {
			t.Errorf("ttlFor(%s, %s) = %s, want %s", c.purpose, c.req, got, c.want)
		}
	}
	for in, want := range map[string]string{"/o": "/o", "o": "/o", "/pay/": "/pay", "": "", "/": ""} {
		if got := (Settings{LinkPathPrefix: in}).pathPrefix(); got != want {
			t.Errorf("pathPrefix(%q) = %q, want %q", in, got, want)
		}
	}
	if got := (Settings{PaymentMethods: []string{"bkash", "nagad"}}).defaultMethod(); got != "bkash" {
		t.Errorf("defaultMethod = %s", got)
	}
}

func TestInitials(t *testing.T) {
	for in, want := range map[string]string{"Dhaka Threads": "DT", "dhaka threads ltd": "DT", "Owletly": "O", "": "", "  ": "", "ঢাকা থ্রেডস": "ঢথ", "A-B C": "AC"} {
		if got := initials(in); got != want {
			t.Errorf("initials(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRevokeMetricReasonIsBounded(t *testing.T) {
	if metricReason("superseded") != "superseded" || metricReason("customer asked for a different size") != "other" {
		t.Fatal("metric reasons must collapse free text")
	}
}

func TestSeedIDsAreDeterministic(t *testing.T) {
	tn := uuid.MustParse("0192f39e-0000-7000-8000-000000000001")
	if SeedLinkID(tn, "a") != SeedLinkID(tn, "a") || SeedLinkID(tn, "a") == SeedLinkID(tn, "b") || SeedLinkID(tn, "a") == SeedLinkID(uuid.New(), "a") {
		t.Fatal("seed link ids must be a pure function of (tenant, key)")
	}
	if got := seed.Phone(7); got != "+8801711500007" {
		t.Errorf("seed.Phone(7) = %s", got)
	}
	if got := seed.Phone(2); got != "+8801811500002" {
		t.Errorf("seed.Phone(2) = %s", got)
	}
	if got := seed.Phone(13); got != "+8801711500013" {
		t.Errorf("seed.Phone(13) = %s", got)
	}
	if _, err := contracts.NormalizePhone(seed.Phone(35)); err != nil {
		t.Errorf("demo phone is not a valid BD number: %v", err)
	}
}
