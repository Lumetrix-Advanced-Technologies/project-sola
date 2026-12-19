package contracts

import (
	"testing"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

func hasField(err error, field string) bool {
	ae, ok := apperr.As(err)
	if !ok {
		return false
	}
	for _, f := range ae.Fields {
		if f.Field == field {
			return true
		}
	}
	return false
}

// BUG-0490: an address outside Bangladesh needs a city, not one of the 64 districts; a Bangladeshi address (country BD
// or none) still needs its district, and reads exactly as before.
func TestAddressValidateAndStringByCountry(t *testing.T) {
	bd := Address{Line1: "House 12, Road 5", Area: "Dhanmondi", District: "Dhaka", PostCode: "1205"}
	if err := bd.Validate("shipping_address"); err != nil {
		t.Fatalf("BD: %v", err)
	}
	if got := bd.String(); got != "House 12, Road 5, Dhanmondi, Dhaka, 1205" {
		t.Fatalf("BD string = %q", got)
	}
	if err := (Address{Line1: "House 12", Country: "BD"}).Validate("a"); !hasField(err, "a.district") {
		t.Fatalf("BD without a district: %v", err)
	}
	au := Address{Line1: "1 George Street", Line2: "Level 3", City: "Sydney", Region: "NSW", PostCode: "2000", Country: "AU"}
	if err := au.Validate("shipping_address"); err != nil {
		t.Fatalf("AU: %v", err)
	}
	if au.IsBangladeshi() || !bd.IsBangladeshi() {
		t.Fatal("IsBangladeshi")
	}
	if got := au.String(); got != "1 George Street, Level 3, Sydney, NSW, 2000, AU" {
		t.Fatalf("AU string = %q", got)
	}
	err := (Address{Line1: "1 George Street", Country: "AU"}).Validate("shipping_address")
	if !hasField(err, "shipping_address.city") || hasField(err, "shipping_address.district") {
		t.Fatalf("AU without a city: %v", err)
	}
	// an address typed before the international form (a district instead of a city) is still accepted
	if err := (Address{Line1: "1 George Street", District: "Sydney", Country: "AU"}).Validate("a"); err != nil {
		t.Fatalf("AU with a district: %v", err)
	}
}
