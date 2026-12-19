// Package addressform is the international address of the country packs (countrypack.AddressInternational, BUG-0490,
// founders' default of 2026-12-18): the address a shopper outside Bangladesh gives at checkout — country, two address
// lines, city, state / region, postcode and an optional phone — with per-country rules where the platform knows them
// and generic limits everywhere else. Owned by Platform. Pure data and functions: no I/O, safe for concurrent use.
//
// Bangladesh is not here: its addresses keep the district list of the checkout module and contracts.NormalizePhone.
//
// # Adding a country's rules
//
// Add a Rules literal to known (regions as a closed list when the post office has one, the postcode pattern, labels
// and an example phone), its calling code to callingCodes when it is not there yet, and a row to addressform_test.go.
// Nothing is stored per country: an address typed before the rules existed stays as it was.
package addressform

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
)

// Input limits (not tunables: they bound what is stored).
const (
	MinLine1Len = 3
	MaxLineLen  = 200
	MaxCityLen  = 120
	MaxRegion   = 80
	MaxPostcode = 12
)

// Region is one entry of a closed state / region list.
type Region struct {
	Code string `json:"code"` // what is stored on the address ("NSW")
	Name string `json:"name"` // "New South Wales"
}

// Rules are what the page shows and the server checks for one country.
type Rules struct {
	Country string `json:"country"` // ISO 3166-1 alpha-2
	// Known: the platform knows this country's rules (closed region list, postcode format); otherwise the generic
	// limits apply (free-text region, optional postcode of letters, digits, spaces and dashes).
	Known            bool     `json:"known"`
	CityLabel        string   `json:"city_label"`   // "Suburb / town" (AU), "City" elsewhere
	RegionLabel      string   `json:"region_label"` // "State / territory" (AU), "State / province / region" elsewhere
	Regions          []Region `json:"regions,omitempty"`
	RegionRequired   bool     `json:"region_required"`
	PostcodeLabel    string   `json:"postcode_label"`
	PostcodePattern  string   `json:"postcode_pattern,omitempty"` // an anchored regular expression the page may apply
	PostcodeRequired bool     `json:"postcode_required"`
	PostcodeExample  string   `json:"postcode_example,omitempty"`
	CallingCode      string   `json:"calling_code,omitempty"`  // "61": a national phone number is read in this country
	PhoneExample     string   `json:"phone_example,omitempty"` // "0412 345 678"
}

// genericPostcode is the postcode check where the platform knows no rule: letters, digits, spaces and dashes.
var genericPostcode = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9 -]{0,10}[A-Za-z0-9])?$`)

// known are the countries whose rules the platform knows (founders' default: Australia's state list and 4-digit
// postcode).
var known = map[string]Rules{
	"AU": {
		Country: "AU", Known: true, CityLabel: "Suburb / town", RegionLabel: "State / territory",
		Regions: []Region{
			{"ACT", "Australian Capital Territory"}, {"NSW", "New South Wales"}, {"NT", "Northern Territory"},
			{"QLD", "Queensland"}, {"SA", "South Australia"}, {"TAS", "Tasmania"}, {"VIC", "Victoria"},
			{"WA", "Western Australia"},
		},
		RegionRequired: true, PostcodeLabel: "Postcode", PostcodePattern: `^[0-9]{4}$`, PostcodeRequired: true,
		PostcodeExample: "2000", CallingCode: "61", PhoneExample: "0412 345 678",
	},
}

// postcodeRE are the known countries' postcode patterns, compiled once.
var postcodeRE = func() map[string]*regexp.Regexp {
	m := map[string]*regexp.Regexp{}
	for cc, r := range known {
		if r.PostcodePattern != "" {
			m[cc] = regexp.MustCompile(r.PostcodePattern)
		}
	}
	return m
}()

// callingCode is a country's international calling code and how its national numbers are written.
type callingCode struct {
	code  string
	trunk string // the national trunk prefix dropped in the international form ("0"; "1" in the NANP; "" none)
	nsn   [2]int // national significant number length range (0 = the E.164 limits only)
}

// callingCodes cover the countries with INTL defaults (countrypack) plus Bangladesh's neighbours shoppers type most;
// any other country's shoppers give their number in the international form (+ and the country code).
var callingCodes = map[string]callingCode{
	"AU": {"61", "0", [2]int{9, 9}}, "NZ": {"64", "0", [2]int{8, 10}}, "US": {"1", "1", [2]int{10, 10}},
	"CA": {"1", "1", [2]int{10, 10}}, "GB": {"44", "0", [2]int{9, 10}}, "IE": {"353", "0", [2]int{7, 9}},
	"DE": {"49", "0", [2]int{6, 13}}, "FR": {"33", "0", [2]int{9, 9}}, "NL": {"31", "0", [2]int{9, 9}},
	"ES": {"34", "", [2]int{9, 9}}, "IT": {"39", "", [2]int{6, 11}}, "SG": {"65", "", [2]int{8, 8}},
	"MY": {"60", "0", [2]int{8, 10}}, "TH": {"66", "0", [2]int{8, 9}}, "HK": {"852", "", [2]int{8, 8}},
	"JP": {"81", "0", [2]int{9, 10}}, "IN": {"91", "0", [2]int{10, 10}}, "AE": {"971", "0", [2]int{8, 9}},
}

// RulesFor returns the rules for a country (upper-cased; unknown countries get the generic rules).
func RulesFor(country string) Rules {
	cc := strings.ToUpper(strings.TrimSpace(country))
	if r, ok := known[cc]; ok {
		r.Regions = slices.Clone(r.Regions)
		return r
	}
	r := Rules{Country: cc, CityLabel: "City", RegionLabel: "State / province / region", PostcodeLabel: "Postcode / ZIP"}
	if c, ok := callingCodes[cc]; ok {
		r.CallingCode = c.code
	}
	return r
}

// Input is the international address block of a checkout submit (before validation).
type Input struct {
	Country  string
	Line1    string
	Line2    string
	City     string
	Region   string
	PostCode string
}

// Normalize validates an international address for a country the merchant ships to and returns it cleaned, the
// region as its code where the country has a closed list ("new south wales" → "NSW"), the postcode upper-cased. An
// empty Country is defaultCountry. shipTo lists the countries shipped to; empty = any. Field errors use the path
// prefix (e.g. "address") so a page can mark every wrong field at once.
func Normalize(in Input, defaultCountry string, shipTo []string, prefix string) (contracts.Address, []apperr.FieldError) {
	var fes []apperr.FieldError
	f := func(name string) string {
		if prefix == "" {
			return name
		}
		return prefix + "." + name
	}
	// the code as given, never cut to two letters ("New Zealand" is not NE, Niger)
	cc := strings.ToUpper(clean(in.Country, 60))
	if cc == "" {
		cc = strings.ToUpper(strings.TrimSpace(defaultCountry))
	}
	switch {
	case cc == "":
		fes = append(fes, apperr.Field(f("country"), "required", "choose your country"))
	case len(cc) != 2 || !validCountry(cc):
		fes = append(fes, apperr.Field(f("country"), "invalid", "choose your country"))
	case len(shipTo) > 0 && !slices.Contains(shipTo, cc):
		fes = append(fes, apperr.Field(f("country"), "not_shipped", "this shop does not ship to that country"))
	}
	if len(cc) != 2 {
		cc = "" // not stored: the field error above asks for the country
	}
	r := RulesFor(cc)
	out := contracts.Address{Country: cc, Line1: clean(in.Line1, MaxLineLen), Line2: clean(in.Line2, MaxLineLen),
		City: clean(in.City, MaxCityLen), Region: clean(in.Region, MaxRegion), PostCode: clean(in.PostCode, MaxPostcode)}
	if utf8.RuneCountInString(out.Line1) < MinLine1Len {
		fes = append(fes, apperr.Field(f("line1"), "required", "enter your street address"))
	}
	if out.City == "" {
		fes = append(fes, apperr.Field(f("city"), "required", "enter your "+strings.ToLower(r.CityLabel)))
	}
	switch {
	case out.Region == "" && r.RegionRequired:
		fes = append(fes, apperr.Field(f("region"), "required", "choose your "+strings.ToLower(r.RegionLabel)))
	case out.Region != "" && len(r.Regions) > 0:
		code, ok := r.region(out.Region)
		if !ok {
			fes = append(fes, apperr.Field(f("region"), "unknown_region", "choose your "+strings.ToLower(r.RegionLabel)))
		}
		out.Region = code
	}
	out.PostCode = strings.ToUpper(out.PostCode)
	switch {
	case out.PostCode == "" && r.PostcodeRequired:
		fes = append(fes, apperr.Field(f("post_code"), "required", "enter your "+strings.ToLower(r.PostcodeLabel)))
	case out.PostCode != "" && r.PostcodePattern != "" && !postcodeRE[r.Country].MatchString(out.PostCode):
		fes = append(fes, apperr.Field(f("post_code"), "invalid_postcode", postcodeHint(r)))
	case out.PostCode != "" && r.PostcodePattern == "" && !genericPostcode.MatchString(out.PostCode):
		fes = append(fes, apperr.Field(f("post_code"), "invalid_postcode", "use letters, digits, spaces and dashes only"))
	}
	return out, fes
}

func postcodeHint(r Rules) string {
	if r.Country == "AU" {
		return "enter a 4-digit postcode"
	}
	if r.PostcodeExample != "" {
		return "enter a postcode like " + r.PostcodeExample
	}
	return "check the postcode"
}

// region resolves a region code or name (case-insensitive) on the closed list.
func (r Rules) region(v string) (string, bool) {
	for _, x := range r.Regions {
		if strings.EqualFold(v, x.Code) || strings.EqualFold(v, x.Name) {
			return x.Code, true
		}
	}
	return "", false
}

// ErrInvalidPhone is returned by NormalizePhone for a number it cannot read.
var ErrInvalidPhone = errors.New("addressform: invalid phone number")

// NormalizePhone reads a shopper's phone number for an address in country and returns it in E.164 form. In
// Bangladesh ("" or "BD") it is contracts.NormalizePhone (a Bangladeshi mobile). Elsewhere it accepts the
// international form ("+61 412 345 678", "0061 …") for any country, and the national form ("0412 345 678") of a
// country whose calling code the platform knows; spaces, dashes, dots and parentheses are ignored.
func NormalizePhone(country, raw string) (string, error) {
	cc := strings.ToUpper(strings.TrimSpace(country))
	if cc == "" || cc == "BD" {
		return contracts.NormalizePhone(raw)
	}
	var b strings.Builder
	plus := false
	for _, ch := range strings.TrimSpace(raw) {
		switch {
		case ch >= '0' && ch <= '9':
			b.WriteRune(ch)
		case ch == '+' && b.Len() == 0 && !plus:
			plus = true
		case ch == ' ' || ch == '-' || ch == '.' || ch == '(' || ch == ')' || ch == ' ' || ch == '\t':
		default:
			return "", ErrInvalidPhone
		}
	}
	d := b.String()
	if !plus && strings.HasPrefix(d, "00") {
		d, plus = d[2:], true
	}
	if !plus {
		c, ok := callingCodes[cc]
		if !ok {
			return "", ErrInvalidPhone // the country code is needed to read it
		}
		if c.trunk != "" && strings.HasPrefix(d, c.trunk) { // NANP area codes never start with 1, national numbers never with 0
			d = d[len(c.trunk):]
		}
		if c.nsn[0] > 0 && (len(d) < c.nsn[0] || len(d) > c.nsn[1]) {
			return "", ErrInvalidPhone
		}
		d = c.code + d
	}
	if len(d) < 8 || len(d) > 15 || d[0] == '0' {
		return "", ErrInvalidPhone
	}
	// a number of the address's own country, when the platform knows it: its national length too
	if c, ok := callingCodes[cc]; ok && c.nsn[0] > 0 && strings.HasPrefix(d, c.code) {
		if n := len(d) - len(c.code); n < c.nsn[0] || n > c.nsn[1] {
			return "", ErrInvalidPhone
		}
	}
	return "+" + d, nil
}

// clean trims, collapses whitespace runs, drops control characters and truncates to max runes.
func clean(s string, max int) string {
	var b strings.Builder
	n, space := 0, false
	for _, r := range strings.TrimSpace(s) {
		if n >= max {
			break
		}
		switch {
		case unicode.IsControl(r):
			continue
		case unicode.IsSpace(r):
			space = true
			continue
		}
		if space && b.Len() > 0 {
			if n+1 >= max {
				break
			}
			b.WriteByte(' ')
			n++
		}
		space = false
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// validCountry reports an officially assigned ISO 3166-1 alpha-2 code.
func validCountry(cc string) bool { return countrypack.Valid(cc) }
