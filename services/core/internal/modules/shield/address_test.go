package shield

import (
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
)

func TestAddressQualityBDv1(t *testing.T) {
	for _, c := range []struct {
		name  string
		a     contracts.Address
		note  string
		brain string
		q     float64
		dist  string
	}{
		{"missing", contracts.Address{}, "", "", 0, ""},
		{"complete dhaka", contracts.Address{Line1: "House 23, Road 7/A", Area: "Dhanmondi", District: "Dhaka"}, "", "", 0.9, "Dhaka"},
		{"complete with landmark", contracts.Address{Line1: "House 9, near Gulshan 2 circle mosque", Area: "Gulshan 2", Upazila: "Gulshan", District: "Dhaka"}, "", "", 1.0, "Dhaka"},
		{"delivery note counts", contracts.Address{Line1: "Road 11, House 62", Area: "Banani", District: "Dhaka"}, "Call before delivery", "", 1.0, "Dhaka"},
		{"district only", contracts.Address{District: "Sylhet"}, "", "", 0.4, "Sylhet"},
		{"bangla district", contracts.Address{Line1: "বাসা ১২, রোড ৫", District: "চট্টগ্রাম"}, "", "", 0.6, "Chattogram"},
		{"old spelling + upazila", contracts.Address{Line1: "Holding 18", Upazila: "Bogura Sadar", District: "Bogra"}, "", "", 0.9, "Bogura"},
		{"district in text", contracts.Address{Line1: "Station Road, Tongi Bazar, Gazipur"}, "", "", 1.0, "Gazipur"},
		{"vague", contracts.Address{Line1: "amar basar kase"}, "", "", 0, ""},
		{"brain fallback", contracts.Address{Line1: "Shibbari mor"}, "", "Khulna", 0.5, "Khulna"},
	} {
		aq := AssessAddress(c.a, c.note, c.brain)
		if aq.Q != c.q || aq.District != c.dist || aq.Parser != AddressParserVersion {
			t.Errorf("%s: q=%.2f district=%q (%+v), want q=%.2f district=%q", c.name, aq.Q, aq.District, aq, c.q, c.dist)
		}
	}
}

func TestParseAddressText(t *testing.T) {
	fb := contracts.Address{Line1: "old", District: "Dhaka", Division: "Dhaka", Country: "BD"}
	a, ok := parseAddressText("House 12, Road 5, Dhanmondi, Dhaka", fb)
	if !ok || a.Line1 != "House 12, Road 5" || a.Area != "Dhanmondi" || a.District != "Dhaka" || a.Division != "Dhaka" {
		t.Fatalf("parsed %+v ok=%v", a, ok)
	}
	a, ok = parseAddressText("Flat 3B, Agrabad", fb)
	if !ok || a.District != "Dhaka" || a.Area != "Agrabad" {
		t.Fatalf("district fallback %+v ok=%v", a, ok)
	}
	if _, ok := parseAddressText(" , ", fb); ok {
		t.Fatal("empty text parsed")
	}
	if !needsBrain(contracts.Address{Line1: "somewhere"}) || needsBrain(contracts.Address{District: "Feni"}) || needsBrain(contracts.Address{}) {
		t.Fatal("needsBrain")
	}
	// BUG-0490: an international address has no district to guess; it never goes to the brain
	if needsBrain(contracts.Address{Line1: "1 George Street", City: "Sydney", Region: "NSW", PostCode: "2000", Country: "AU"}) {
		t.Fatal("needsBrain for an Australian address")
	}
}
