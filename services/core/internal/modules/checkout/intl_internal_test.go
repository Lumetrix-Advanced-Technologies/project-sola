package checkout

import (
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// BUG-0490: the international customer block. The phone is optional; a saved international address is kept when the
// address is left blank (as in Bangladesh), a saved Bangladeshi one is not (it cannot ship under an AU form); pickup
// needs no address; and the Bangladeshi rules (district, required mobile, area) never apply.
func TestNormalizeInternationalCustomer(t *testing.T) {
	cfg := Settings{PaymentMethods: []string{"cod", "card"}, RequireAddressArea: true}
	form := addressForm{International: true, Country: "AU", ShipTo: []string{"AU"}, Pickup: true}
	in := customerInput{Name: "Olivia Brown", Form: form,
		Address: submitAddress{Line1: "1 George St", City: "Sydney", Region: "VIC", PostCode: "3000"}}
	got, err := normalizeCustomer(in, cfg, false, saved{})
	if err != nil || got.Phone != "" || got.Address.Country != "AU" || got.Address.Region != "VIC" || got.Address.Area != "" ||
		got.Pickup || got.deliveryMethod() != contracts.DeliveryShip {
		t.Fatalf("AU customer = %+v %v", got, err)
	}

	saved1 := contracts.Address{Line1: "5 Pitt St", City: "Sydney", Region: "NSW", PostCode: "2000", Country: "AU"}
	got, err = normalizeCustomer(customerInput{Form: form}, cfg, false, saved{Name: "Olivia Brown", Phone: "+61412345678", Address: &saved1})
	if err != nil || got.Address != saved1 || got.Phone != "+61412345678" {
		t.Fatalf("saved AU address = %+v %v", got, err)
	}
	bdSaved := contracts.Address{Line1: "House 12", District: "Dhaka", Country: "BD"}
	_, err = normalizeCustomer(customerInput{Form: form}, cfg, false, saved{Name: "Olivia Brown", Address: &bdSaved})
	if ae, ok := apperr.As(err); !ok || len(ae.Fields) == 0 || ae.Fields[0].Field != "address.line1" {
		t.Fatalf("a saved Bangladeshi address under an AU form: %v", err)
	}

	got, err = normalizeCustomer(customerInput{Name: "Olivia Brown", Form: form, DeliveryMethod: "PICKUP"}, cfg, false, saved{})
	if err != nil || !got.Pickup || !got.Address.IsZero() || got.deliveryMethod() != contracts.DeliveryPickup {
		t.Fatalf("pickup = %+v %v", got, err)
	}
	form.Pickup = false
	_, err = normalizeCustomer(customerInput{Name: "Olivia Brown", Form: form, DeliveryMethod: "pickup"}, cfg, false, saved{})
	if ae, ok := apperr.As(err); !ok || ae.Fields[0].Field != "delivery_method" || ae.Fields[0].Code != "not_available" {
		t.Fatalf("pickup not offered: %v", err)
	}
	_, err = normalizeCustomer(customerInput{Name: "Olivia Brown", Form: form, Phone: "not a phone", Address: in.Address}, cfg, false, saved{})
	if ae, ok := apperr.As(err); !ok || len(ae.Fields) != 1 || ae.Fields[0].Field != "phone" || ae.Fields[0].Code != "invalid_phone" {
		t.Fatalf("bad phone: %v", err)
	}
}
