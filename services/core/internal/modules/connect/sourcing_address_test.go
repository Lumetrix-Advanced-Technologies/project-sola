package connect

import (
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/commerce"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// BUG-0490: a dropshipped order of a workspace outside Bangladesh reaches the supplier with its own city, region and
// second line; a Bangladeshi order is mapped as before (city from the upazila / district, region from the division).
func TestCommerceAddressOfInternationalOrders(t *testing.T) {
	au := toCommerceAddress(contracts.OrderSnapshot{Customer: contracts.Customer{Name: "Olivia Brown"},
		ShippingAddress: contracts.Address{Line1: "1 George Street", Line2: "Level 3", City: "Sydney", Region: "NSW", PostCode: "2000", Country: "AU"}})
	if au.City != "Sydney" || au.Region != "NSW" || au.Line2 != "Level 3" || au.Country != "AU" || au.PostCode != "2000" {
		t.Fatalf("AU = %+v", au)
	}
	bd := toCommerceAddress(contracts.OrderSnapshot{ShippingAddress: contracts.Address{Line1: "House 12", Upazila: "Dhanmondi", District: "Dhaka",
		Division: "Dhaka"}})
	if bd.City != "Dhanmondi" || bd.Region != "Dhaka" || bd.District != "Dhaka" || bd.Country != "BD" || bd.Line2 != "" {
		t.Fatalf("BD = %+v", bd)
	}
}

// BUG-0490: a channel order shipped outside Bangladesh is imported with its international address (second line, city,
// state / region), never as a Bangladeshi district and division; a Bangladeshi one (or one without a country) is
// imported as before.
func TestImportedAddressOfInternationalOrders(t *testing.T) {
	au := toAddress(commerce.Address{Line1: "1 George Street", Line2: "Level 3", City: "Sydney", Region: "NSW", PostCode: "2000", Country: "au"})
	if au != (contracts.Address{Line1: "1 George Street", Line2: "Level 3", City: "Sydney", Region: "NSW", PostCode: "2000", Country: "AU"}) {
		t.Fatalf("AU = %+v", au)
	}
	must.NoErr(t, au.Validate("shipping_address"), "AU import does not validate")
	bd := toAddress(commerce.Address{Line1: "House 12", Line2: "Road 5", City: "Dhanmondi", District: "Dhaka", Region: "Dhaka"})
	if bd.Line1 != "House 12, Road 5" || bd.District != "Dhaka" || bd.Division != "Dhaka" || bd.Area != "Dhanmondi" || bd.City != "" || bd.Line2 != "" {
		t.Fatalf("BD = %+v", bd)
	}
}
