package sales

// International delivery (BUG-0490, founders' default of 2026-12-18, under D-1097): the workspace's country pack picks
// how its orders are addressed and charged for delivery.
//
//   - Bangladesh (countrypack.AddressBDDistrict / DeliveryBDZones): unchanged — one of the 64 districts, the inside /
//     outside Dhaka charges set by the Owletly team, a Bangladeshi mobile required to confirm.
//   - Every other country (AddressInternational / DeliveryMerchantShipping): an international address (country, two
//     lines, city, state / region, postcode; a city is required, not a district), an optional phone in E.164, and the
//     merchant's own shipping — a flat rate per order (shipping_flat_rate_minor), free once free_delivery_over_minor is
//     reached, pickup when pickup_enabled (no charge, no address needed), to ship_to_countries. The merchant sets
//     these itself (GET / PUT /v1/sales/settings/shipping, permission sales.settings.manage).

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/addressform"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// PermSettings lets a workspace set its own shipping (merchant shipping only; Bangladesh's zones stay operator-set).
const PermSettings = "sales.settings.manage"

// deliveryModel is the workspace's address and delivery model (Settings.delivery), read from its country pack through
// contracts.Workspace. Without identity (tests, tools) it is Bangladesh's, the platform's default pack (as checkout's
// pack lookup). When identity is there but the profile cannot be read, unread says so: reads go on with Bangladesh's
// model, but nothing is priced or validated with it (pricing would charge an Australian order the Dhaka zones, the very
// symptom of BUG-0490), so create, quote, edits and re-prices answer 503 workspace_unavailable until it can be read.
type deliveryModel struct {
	address  string // countrypack.AddressBDDistrict | AddressInternational
	delivery string // countrypack.DeliveryBDZones | DeliveryMerchantShipping
	country  string // the workspace's country
	currency string // the workspace's operating currency ("" unknown)
	unread   error  // the profile could not be read (503 workspace_unavailable); nil when the model is known
}

func bdDelivery() deliveryModel {
	return deliveryModel{address: countrypack.AddressBDDistrict, delivery: countrypack.DeliveryBDZones, country: countrypack.DefaultCountry}
}

// applyDelivery loads the workspace's delivery model into cfg.
func (s *service) applyDelivery(ctx context.Context, tenantID uuid.UUID, cfg *Settings) {
	cfg.delivery = bdDelivery()
	ws, err := ports.Get[contracts.Workspace](s.d.Ports)
	if err != nil {
		return
	}
	p, err := ws.Profile(ctx, tenantID)
	if err != nil {
		s.d.Log.Warn("sales: workspace profile unavailable; orders cannot be priced until it is", "tenant_id", tenantID, "err", err)
		cfg.delivery.unread = apperr.Unavailable("workspace_unavailable",
			"the workspace's address and delivery model could not be read; try again").Wrap(err)
		return
	}
	if p.Pack.AddressModel == "" { // a profile built without the models (an older fake): the pack of its country
		p.Pack = countrypack.ForTenant(p.Country, p.Currency)
	}
	cfg.delivery = deliveryModel{address: p.Pack.AddressModel, delivery: p.Pack.DeliveryModel, country: p.Pack.Country, currency: p.Pack.Currency}
}

// merchantShipping reports the merchant's own shipping (outside Bangladesh) instead of the Dhaka zones.
func (d deliveryModel) merchantShipping() bool {
	return d.delivery == countrypack.DeliveryMerchantShipping
}

// international reports the international address (city instead of district, optional phone in E.164).
func (d deliveryModel) international() bool { return d.address == countrypack.AddressInternational }

// phoneRequired: a Bangladeshi order is confirmed only with the customer's mobile (couriers call, shield checks it);
// outside Bangladesh the phone is optional (founders' default of 2026-12-18).
func (d deliveryModel) phoneRequired() bool { return !d.international() }

// defaultCountry is the country of an address that names none: the workspace's own outside Bangladesh, BD otherwise
// (as before).
func (d deliveryModel) defaultCountry() string {
	if d.international() && d.country != "" {
		return d.country
	}
	return countrypack.DefaultCountry
}

// normAddressFor is normAddress with the workspace's default country.
func normAddressFor(cfg Settings, a contracts.Address) contracts.Address {
	if strings.TrimSpace(a.Country) == "" && !a.IsZero() {
		a.Country = cfg.delivery.defaultCountry()
	}
	return normAddress(a)
}

// normPhoneFor normalises a customer phone: a Bangladeshi mobile for a Bangladeshi workspace (unchanged), an E.164
// number elsewhere, read in the address's country (else the workspace's).
func normPhoneFor(cfg Settings, addrCountry, raw, field string) (string, error) {
	if !cfg.delivery.international() {
		e164, err := contracts.NormalizePhone(raw)
		if err != nil {
			return "", apperr.Invalid("invalid phone number", apperr.Field(field, "invalid_phone", "enter a Bangladesh mobile number like 01712345678"))
		}
		return e164, nil
	}
	cc := strings.ToUpper(strings.TrimSpace(addrCountry))
	if cc == "" {
		cc = cfg.delivery.country
	}
	e164, err := addressform.NormalizePhone(cc, raw)
	if err != nil {
		return "", apperr.Invalid("invalid phone number", apperr.Field(field, "invalid_phone",
			"enter a phone number with its country code, like +61 412 345 678"))
	}
	return e164, nil
}

// pickupRequested validates a requested delivery method: "" / "ship" ships, "pickup" is collected by the customer and
// exists only under merchant shipping with pickup_enabled.
func pickupRequested(cfg Settings, method, field string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "", contracts.DeliveryShip, "delivery", "shipping":
		return false, nil
	case contracts.DeliveryPickup:
		if !cfg.delivery.merchantShipping() || !cfg.PickupEnabled {
			return false, apperr.Unprocessable("pickup_unavailable", "this shop does not offer pickup").WithMeta("field", field)
		}
		return true, nil
	}
	return false, fieldErr(field, "invalid", "delivery_method is ship or pickup")
}

// pickup reports an order the customer collects (merchant shipping): every re-price keeps it.
func (o *Order) pickup() bool { return o.DeliveryZone == ZonePickup }

// deliveryMethodOf is the contract's delivery method of an order.
func deliveryMethodOf(o *Order) string {
	if o.pickup() {
		return contracts.DeliveryPickup
	}
	return contracts.DeliveryShip
}

// shipTo are the countries a merchant ships to: its own country first, then the ones it added (sorted).
func shipTo(cfg Settings) []string {
	own := cfg.delivery.country
	out := []string{own}
	if !cfg.delivery.merchantShipping() {
		return out
	}
	extra := []string{}
	for _, c := range cfg.ShipToCountries {
		if c = strings.ToUpper(strings.TrimSpace(c)); countrypack.Valid(c) && c != own && !slices.Contains(extra, c) {
			extra = append(extra, c)
		}
	}
	slices.Sort(extra)
	return append(out, extra...)
}

// shippingPolicy is the workspace's delivery policy (contracts.Shipping). 503 workspace_unavailable while the
// workspace's model cannot be read: a guessed Bangladesh policy would make checkout offer an Australian shopper
// Bangladesh as the only country (and refuse their address as not shipped to).
func (s *service) shippingPolicy(ctx context.Context, tenantID uuid.UUID) (contracts.ShippingPolicy, error) {
	cfg, err := s.settings(ctx, tenantID)
	if err != nil {
		return contracts.ShippingPolicy{}, err
	}
	if err := cfg.delivery.unread; err != nil {
		return contracts.ShippingPolicy{}, err
	}
	cur := cfg.delivery.currency
	if cur == "" {
		cur = money.DefaultCurrency
	}
	p := contracts.ShippingPolicy{Model: cfg.delivery.delivery, Country: cfg.delivery.country, Currency: cur, ShipTo: shipTo(cfg),
		FreeOver: money.New(cfg.FreeDeliveryOverMinor, cur)}
	if cfg.delivery.merchantShipping() {
		p.FlatRate = money.New(cfg.ShippingFlatRateMinor, cur)
		// at most 300 characters (the schema's maxLength); cleanText counts bytes
		p.Pickup, p.PickupInstructions = cfg.PickupEnabled, cleanText(cfg.PickupInstructions, 1200)
	}
	return p, nil
}

// shippingPort implements contracts.Shipping for checkout.
type shippingPort struct{ s *service }

var _ contracts.Shipping = shippingPort{}

// ShippingPolicy implements contracts.Shipping (read-only: answers while sales is killed, as GetOrder does).
func (p shippingPort) ShippingPolicy(ctx context.Context, tenantID uuid.UUID) (contracts.ShippingPolicy, error) {
	return p.s.shippingPolicy(ctx, tenantID)
}

// ShippingSettings is GET / PUT /v1/sales/settings/shipping: the workspace's delivery model and, under merchant
// shipping, what the merchant charges. Editable is false for a Bangladeshi workspace (its zones are operator-set).
type ShippingSettings struct {
	Model              countrypack.DeliveryModel `json:"model"`    // bd_zones | merchant_shipping
	Country            string                    `json:"country"`  // the workspace's country
	Currency           string                    `json:"currency"` // the amounts' currency (the workspace's)
	Editable           bool                      `json:"editable"`
	FlatRateMinor      int64                     `json:"shipping_flat_rate_minor"`
	FreeOverMinor      int64                     `json:"free_delivery_over_minor"`
	PickupEnabled      bool                      `json:"pickup_enabled"`
	PickupInstructions string                    `json:"pickup_instructions"`
	ShipToCountries    []string                  `json:"ship_to_countries"` // own country first
	// Bangladesh's zones, for display (operator-set).
	InsideDhakaMinor  int64 `json:"delivery_charge_inside_dhaka_minor"`
	OutsideDhakaMinor int64 `json:"delivery_charge_outside_dhaka_minor"`
}

func shippingSettingsOf(cfg Settings) ShippingSettings {
	pol := ShippingSettings{Model: cfg.delivery.delivery, Country: cfg.delivery.country, Currency: cfg.delivery.currency,
		Editable: cfg.delivery.merchantShipping(), FreeOverMinor: cfg.FreeDeliveryOverMinor, ShipToCountries: shipTo(cfg),
		InsideDhakaMinor: cfg.DeliveryChargeInsideDhakaMinor, OutsideDhakaMinor: cfg.DeliveryChargeOutsideDhakaMinor}
	if pol.Currency == "" {
		pol.Currency = money.DefaultCurrency
	}
	if pol.Editable {
		pol.FlatRateMinor, pol.PickupEnabled, pol.PickupInstructions = cfg.ShippingFlatRateMinor, cfg.PickupEnabled, cfg.PickupInstructions
	}
	return pol
}

// DeliveryCharge is what the workspace charges for delivery, by its country pack's model (GET /v1/sales/stats,
// BUG-0490): Bangladesh's inside / outside Dhaka charges (bd_zones, set by the Owletly team) or, elsewhere, the
// merchant's own shipping (merchant_shipping: flat rate per order, free-over threshold, pickup; set on the console's
// Checkout links page). Only the model's own amounts are sent; Model is "" and nothing is stated while the workspace's
// model cannot be read.
type DeliveryCharge struct {
	Model    string `json:"model" ts:"? '' | 'bd_zones' | 'merchant_shipping'"` // bd_zones | merchant_shipping | "" (unknown)
	Currency string `json:"currency" ts:"?"`                                    // the amounts' currency (the workspace's)
	// bd_zones
	InsideDhakaMinor  *int64 `json:"inside_dhaka_minor,omitempty"`
	OutsideDhakaMinor *int64 `json:"outside_dhaka_minor,omitempty"`
	// merchant_shipping
	FlatRateMinor *int64 `json:"shipping_flat_rate_minor,omitempty"`
	FreeOverMinor *int64 `json:"free_delivery_over_minor,omitempty"` // 0 = no threshold
	PickupEnabled *bool  `json:"pickup_enabled,omitempty"`
}

func deliveryChargeOf(cfg Settings) DeliveryCharge {
	if cfg.delivery.unread != nil {
		return DeliveryCharge{}
	}
	pol := shippingSettingsOf(cfg)
	dc := DeliveryCharge{Model: pol.Model, Currency: pol.Currency}
	if cfg.delivery.merchantShipping() {
		dc.FlatRateMinor, dc.FreeOverMinor, dc.PickupEnabled = &pol.FlatRateMinor, &pol.FreeOverMinor, &pol.PickupEnabled
	} else {
		dc.InsideDhakaMinor, dc.OutsideDhakaMinor = &pol.InsideDhakaMinor, &pol.OutsideDhakaMinor
	}
	return dc
}

// merchantShippingKeys are the sales settings a workspace under merchant shipping sets itself.
var merchantShippingKeys = []string{"shipping_flat_rate_minor", "free_delivery_over_minor", "pickup_enabled", "pickup_instructions",
	"ship_to_countries"}

// UpdateShippingSettings writes the workspace layer of the merchant's shipping settings (validated again by the
// settings store against the module schema) and audits the change. A Bangladeshi workspace is refused (422
// shipping_operator_set): its inside / outside Dhaka charges stay with the Owletly team. While the workspace's model
// cannot be read it is 503 workspace_unavailable, never Bangladesh's refusal.
func (s *service) UpdateShippingSettings(ctx context.Context, tenantID uuid.UUID, patch map[string]any) (ShippingSettings, error) {
	before, err := s.settings(ctx, tenantID)
	if err != nil {
		return ShippingSettings{}, err
	}
	if err := before.delivery.unread; err != nil {
		return ShippingSettings{}, err
	}
	if !before.delivery.merchantShipping() {
		return ShippingSettings{}, apperr.Unprocessable("shipping_operator_set",
			"delivery charges in Bangladesh are the inside / outside Dhaka rates set by the Owletly team")
	}
	if len(patch) == 0 {
		return ShippingSettings{}, apperr.Invalid("empty update", apperr.Field("body", "required", "send at least one setting"))
	}
	clean := map[string]any{}
	var fes []apperr.FieldError
	for k, v := range patch {
		if !slices.Contains(merchantShippingKeys, k) {
			return ShippingSettings{}, apperr.Forbidden("setting_operator_only", k+" can only be changed by the Owletly team")
		}
		switch k {
		case "shipping_flat_rate_minor", "free_delivery_over_minor":
			n, ok := v.(float64)
			if !ok || n != float64(int64(n)) || n < 0 || n > 1_000_000_000 || (k == "shipping_flat_rate_minor" && n > 10_000_000) {
				fes = append(fes, apperr.Field(k, "invalid", "a whole amount in minor units, 0 or more"))
				continue
			}
			clean[k] = int64(n)
		case "pickup_enabled":
			b, ok := v.(bool)
			if !ok {
				fes = append(fes, apperr.Field(k, "invalid", "must be true or false"))
				continue
			}
			clean[k] = b
		case "pickup_instructions":
			str, ok := v.(string)
			if !ok || len([]rune(strings.TrimSpace(str))) > 300 {
				fes = append(fes, apperr.Field(k, "invalid", "at most 300 characters"))
				continue
			}
			clean[k] = cleanText(str, 1200)
		case "ship_to_countries":
			list, ok := v.([]any)
			if !ok || len(list) > 60 {
				fes = append(fes, apperr.Field(k, "invalid", "a list of at most 60 country codes"))
				continue
			}
			codes := []any{}
			seen := map[string]bool{}
			for i, x := range list {
				c, _ := x.(string)
				c = strings.ToUpper(strings.TrimSpace(c))
				if !countrypack.Valid(c) {
					fes = append(fes, apperr.Field(k+"["+strconv.Itoa(i)+"]", "invalid_country", "an ISO 3166-1 alpha-2 country code, e.g. AU, NZ"))
					continue
				}
				if c != before.delivery.country && !seen[c] {
					seen[c] = true
					codes = append(codes, c)
				}
			}
			slices.SortFunc(codes, func(a, b any) int { return strings.Compare(a.(string), b.(string)) })
			clean[k] = codes
		}
	}
	if len(fes) > 0 {
		return ShippingSettings{}, apperr.Invalid("invalid shipping settings", fes...)
	}
	layer, err := s.d.Settings.Get(ctx, &tenantID, ModuleID)
	if err != nil {
		return ShippingSettings{}, err
	}
	next := make(map[string]any, len(layer)+len(clean))
	for k, v := range layer {
		next[k] = v
	}
	keys := make([]string, 0, len(clean))
	for k, v := range clean {
		next[k] = v
		keys = append(keys, k)
	}
	slices.Sort(keys)
	actor := audit.ActorFrom(ctx)
	if _, err := s.d.Settings.Set(ctx, &tenantID, ModuleID, next, actor.String()); err != nil {
		return ShippingSettings{}, err
	}
	after, err := s.settings(ctx, tenantID)
	if err != nil {
		return ShippingSettings{}, err
	}
	tid := tenantID
	if err := s.d.Audit.RecordStandalone(ctx, audit.Entry{TenantID: &tid, Actor: actor, Action: "sales.shipping_settings.updated",
		Resource: "sales.settings", ResourceID: tenantID.String(), Before: map[string]any{"keys": keys, "shipping": shippingSettingsOf(before)},
		After: map[string]any{"keys": keys, "shipping": shippingSettingsOf(after)}, At: s.now()}); err != nil {
		return ShippingSettings{}, err
	}
	return shippingSettingsOf(after), nil
}
