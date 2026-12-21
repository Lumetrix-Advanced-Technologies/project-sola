package checkout

// International checkout (BUG-0490, founders' default of 2026-12-18 under D-1097: built complete, behind the country
// pack). A workspace whose pack uses the international address (every pack but Bangladesh's) gets a page that asks for
// country, two address lines, city, state / region, postcode and an optional phone, validated per country where the
// platform knows the rules (internal/platform/addressform; Australia: its states and a 4-digit postcode), and that
// prices the merchant's own shipping (sales' contracts.Shipping: flat rate per order, free-over threshold, pickup)
// instead of the inside / outside Dhaka zones. Bangladesh is unchanged.

import (
	"context"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/addressform"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// form is the page's address model for a workspace and, outside Bangladesh, the merchant's shipping policy (sales).
// When sales cannot say, the workspace's own country is shipped to and pickup is not offered.
func (s *service) form(ctx context.Context, tenantID uuid.UUID) (addressForm, contracts.ShippingPolicy) {
	pack := s.pack(ctx, tenantID)
	if pack.UsesDistricts() {
		return addressForm{Country: pack.Country}, contracts.ShippingPolicy{Model: pack.DeliveryModel, Country: pack.Country,
			Currency: pack.Currency, ShipTo: []string{pack.Country}}
	}
	pol := contracts.ShippingPolicy{Model: countrypack.DeliveryMerchantShipping, Country: pack.Country, Currency: pack.Currency,
		ShipTo: []string{pack.Country}, FlatRate: money.New(0, pack.Currency)}
	if sh, err := ports.Get[contracts.Shipping](s.d.Ports); err == nil {
		if p, err := sh.ShippingPolicy(ctx, tenantID); err == nil {
			pol = p
		} else {
			s.d.Log.Warn("checkout: shipping policy unavailable; shipping to the workspace's country, no pickup", "tenant_id", tenantID, "err", err)
		}
	}
	if len(pol.ShipTo) == 0 {
		pol.ShipTo = []string{pack.Country}
	}
	return addressForm{International: true, Country: pack.Country, ShipTo: pol.ShipTo, Pickup: pol.Pickup}, pol
}

// publicForm is the page's view of an address model.
func publicForm(f addressForm) *PublicAddressForm {
	if !f.International {
		return &PublicAddressForm{Model: countrypack.AddressBDDistrict, Country: orDefault(f.Country, countrypack.DefaultCountry), PhoneRequired: true}
	}
	out := &PublicAddressForm{Model: countrypack.AddressInternational, Country: f.Country}
	for _, cc := range f.ShipTo {
		out.Countries = append(out.Countries, addressform.RulesFor(cc))
	}
	return out
}
