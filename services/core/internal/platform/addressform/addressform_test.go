package addressform

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

func codes(fes []apperr.FieldError) string {
	var out []string
	for _, f := range fes {
		out = append(out, f.Field+":"+f.Code)
	}
	return strings.Join(out, ",")
}

// BUG-0490: Australia is validated against its state list and 4-digit postcode (founders' default); a state may be
// given by code or name and is stored as its code.
func TestAustralianAddress(t *testing.T) {
	a, fes := Normalize(Input{Line1: " 1  George   Street ", Line2: "Level 3", City: "Sydney", Region: "new south wales", PostCode: "2000"},
		"AU", []string{"AU"}, "address")
	if len(fes) != 0 {
		t.Fatalf("valid AU address refused: %s", codes(fes))
	}
	if a.Country != "AU" || a.Line1 != "1 George Street" || a.Line2 != "Level 3" || a.City != "Sydney" || a.Region != "NSW" || a.PostCode != "2000" {
		t.Fatalf("normalised = %+v", a)
	}
	if a.District != "" || a.Division != "" || a.IsBangladeshi() {
		t.Fatalf("an AU address carries no Bangladeshi geography: %+v", a)
	}
	for _, c := range []struct {
		in   Input
		want string
	}{
		{Input{Line1: "1 George St", City: "Sydney", Region: "NSW", PostCode: "200"}, "address.post_code:invalid_postcode"},
		{Input{Line1: "1 George St", City: "Sydney", Region: "NSW", PostCode: "20000"}, "address.post_code:invalid_postcode"},
		{Input{Line1: "1 George St", City: "Sydney", Region: "NSW", PostCode: "2OOO"}, "address.post_code:invalid_postcode"},
		{Input{Line1: "1 George St", City: "Sydney", Region: "NSW"}, "address.post_code:required"},
		{Input{Line1: "1 George St", City: "Sydney", Region: "Dhaka", PostCode: "2000"}, "address.region:unknown_region"},
		{Input{Line1: "1 George St", City: "Sydney", PostCode: "2000"}, "address.region:required"},
		{Input{Line1: "1", City: "", Region: "VIC", PostCode: "3000"}, "address.line1:required,address.city:required"},
		{Input{Country: "NZ", Line1: "1 Queen St", City: "Auckland", PostCode: "1010"}, "address.country:not_shipped"},
		{Input{Country: "XX", Line1: "1 Queen St", City: "Auckland", Region: "VIC", PostCode: "3000"}, "address.country:invalid"},
		// a name is not cut to a code: "New Zealand" is not NE (Niger)
		{Input{Country: "New Zealand", Line1: "1 Queen St", City: "Auckland", PostCode: "1010"}, "address.country:invalid"},
	} {
		if _, fes := Normalize(c.in, "AU", []string{"AU"}, "address"); codes(fes) != c.want {
			t.Errorf("%+v: %s, want %s", c.in, codes(fes), c.want)
		}
	}
}

// A country without known rules: free-text region and postcode, both optional; a postcode of letters, digits, spaces
// and dashes; the country must be one shipped to (empty list = any).
func TestGenericCountry(t *testing.T) {
	a, fes := Normalize(Input{Country: "gb", Line1: "10 Downing Street", City: "London", PostCode: "sw1a 2aa"}, "AU", nil, "address")
	if len(fes) != 0 || a.Country != "GB" || a.PostCode != "SW1A 2AA" || a.Region != "" {
		t.Fatalf("GB = %+v %s", a, codes(fes))
	}
	if _, fes := Normalize(Input{Country: "US", Line1: "1 Main St", City: "Springfield", PostCode: "62701$"}, "US", nil, ""); codes(fes) != "post_code:invalid_postcode" {
		t.Fatalf("bad generic postcode: %s", codes(fes))
	}
	if _, fes := Normalize(Input{Line1: "1 Main St", City: "Springfield"}, "", nil, "address"); codes(fes) != "address.country:required" {
		t.Fatalf("no country: %s", codes(fes))
	}
	r := RulesFor("us")
	if r.Known || r.Country != "US" || r.CallingCode != "1" || r.RegionRequired || r.PostcodeRequired || len(r.Regions) != 0 {
		t.Fatalf("US rules = %+v", r)
	}
}

func TestRulesAreWellFormed(t *testing.T) {
	au := RulesFor("au")
	if !au.Known || len(au.Regions) != 8 || !au.RegionRequired || !au.PostcodeRequired || au.CallingCode != "61" {
		t.Fatalf("AU rules = %+v", au)
	}
	au.Regions[0].Code = "XXX"
	if RulesFor("AU").Regions[0].Code != "ACT" {
		t.Fatal("RulesFor returned the shared slice")
	}
	for cc, r := range known {
		if r.Country != cc || r.CityLabel == "" || r.RegionLabel == "" || r.PostcodeLabel == "" {
			t.Errorf("%s: incomplete rules %+v", cc, r)
		}
		if _, err := regexp.Compile(r.PostcodePattern); err != nil || (r.PostcodeExample != "" && !regexp.MustCompile(r.PostcodePattern).MatchString(r.PostcodeExample)) {
			t.Errorf("%s: postcode pattern %q / example %q", cc, r.PostcodePattern, r.PostcodeExample)
		}
		if p, err := NormalizePhone(cc, r.PhoneExample); r.PhoneExample != "" && (err != nil || !strings.HasPrefix(p, "+"+r.CallingCode)) {
			t.Errorf("%s: example phone %q → %q %v", cc, r.PhoneExample, p, err)
		}
		if !slices.IsSortedFunc(r.Regions, func(a, b Region) int { return strings.Compare(a.Code, b.Code) }) {
			t.Errorf("%s: regions not sorted by code", cc)
		}
	}
	for cc := range callingCodes {
		if !validCountry(cc) {
			t.Errorf("calling code for invalid country %q", cc)
		}
	}
}

// Phones outside Bangladesh are E.164: the international form for any country, the national form where the platform
// knows the calling code; Bangladesh keeps contracts.NormalizePhone.
func TestNormalizePhone(t *testing.T) {
	ok := []struct{ country, raw, want string }{
		{"AU", "0412 345 678", "+61412345678"},
		{"AU", "+61 412 345 678", "+61412345678"},
		{"AU", "0061-412-345-678", "+61412345678"},
		{"AU", "(02) 9374 4000", "+61293744000"},
		{"AU", "+44 20 7946 0958", "+442079460958"}, // a number from abroad is kept as given
		{"US", "(212) 555-0100", "+12125550100"},
		{"US", "1 212 555 0100", "+12125550100"},
		{"GB", "020 7946 0958", "+442079460958"},
		{"KE", "+254 712 345678", "+254712345678"}, // no national form known: the international form works
		{"BD", "01712345678", "+8801712345678"},
		{"", "+8801712345678", "+8801712345678"},
	}
	for _, c := range ok {
		if got, err := NormalizePhone(c.country, c.raw); err != nil || got != c.want {
			t.Errorf("%s %q = %q %v, want %q", c.country, c.raw, got, err, c.want)
		}
	}
	bad := []struct{ country, raw string }{
		{"AU", "0412 345 67"}, {"AU", "+61 412 345 6789"}, {"AU", "phone"}, {"AU", "+0412345678"}, {"AU", "12"},
		{"KE", "0712 345678"}, // national form of a country whose calling code is not known
		{"BD", "+61412345678"}, {"US", "+1 212 555 01000"},
	}
	for _, c := range bad {
		if got, err := NormalizePhone(c.country, c.raw); err == nil {
			t.Errorf("%s %q accepted as %q", c.country, c.raw, got)
		}
	}
}
