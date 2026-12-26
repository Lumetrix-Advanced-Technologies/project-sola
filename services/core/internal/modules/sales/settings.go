package sales

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Settings are the sales module settings (schema and defaults in the field tags; ops edits them
// globally or per tenant). Every runtime-tunable behaviour lives here.
type Settings struct {
	OrderPrefix                     string   `json:"order_prefix" pattern:"^[A-Z][A-Z0-9]{0,9}$" default:"SO" doc:"Order number prefix: SO → SO-2026-000123 (per-tenant, per-year series)."`
	ReturnPrefix                    string   `json:"return_prefix" pattern:"^[A-Z][A-Z0-9]{0,9}$" default:"RET" doc:"Return number prefix: RET → RET-2026-000001."`
	NumberDigits                    int      `json:"number_digits" min:"4" max:"10" default:"6" doc:"Zero-padded digits of the running number."`
	DeliveryChargeInsideDhakaMinor  int64    `json:"delivery_charge_inside_dhaka_minor" min:"0" max:"10000000" default:"7000" doc:"Delivery charge (paisa) when the shipping district is in inside_dhaka_districts. 7000 = ৳70."`
	DeliveryChargeOutsideDhakaMinor int64    `json:"delivery_charge_outside_dhaka_minor" min:"0" max:"10000000" default:"13000" doc:"Delivery charge (paisa) for every other district. 13000 = ৳130."`
	InsideDhakaDistricts            []string `json:"inside_dhaka_districts" max:"64" unique:"true" elem.min:"1" elem.max:"80" default:"Dhaka,ঢাকা" doc:"Districts charged the inside-Dhaka rate (case-insensitive; ' district'/' city' suffixes ignored)."`
	FreeDeliveryOverMinor           int64    `json:"free_delivery_over_minor" min:"0" max:"1000000000" default:"0" doc:"Free delivery when items total after discounts reaches this amount (minor units: paisa in Bangladesh); 0 = off. Outside Bangladesh it is the merchant's free-shipping threshold (PUT /v1/sales/settings/shipping)."`
	VATInclusive                    bool     `json:"vat_inclusive" default:"true" doc:"Catalog prices include VAT (true) or VAT is added on top (false)."`
	DefaultTaxBPS                   int64    `json:"default_tax_bps" min:"0" max:"10000" default:"0" doc:"VAT rate in basis points for products without their own rate (0 = VAT-exempt; 1500 = 15%)."`
	OrderReservationTTLMinutes      int      `json:"order_reservation_ttl_minutes" min:"0" max:"43200" default:"2880" doc:"Stock reservation lifetime from confirmation (minutes; 0 = until dispatch/cancel). Default 2 days."`
	AutoCancelUnverifiedHours       int      `json:"auto_cancel_unverified_hours" min:"0" max:"720" default:"72" doc:"Cancel orders still unverified this many hours after confirmation (statuses in auto_cancel_statuses; 0 = off). Orders with money paid are never auto-cancelled."`
	// AutoCancelStatuses leaves advance_required out by default: the merchant decides (D-046).
	AutoCancelStatuses    []string `json:"auto_cancel_statuses" unique:"true" elem.enum:"pending_verification,voice_confirming,advance_required" default:"pending_verification,voice_confirming" doc:"Which unverified statuses the stale-order sweep may cancel. advance_required is opt-in: by default the merchant reviews orders whose advance fee was not paid (D-046)."`
	AutoCancelDraftHours  int      `json:"auto_cancel_draft_hours" min:"0" max:"8760" default:"168" doc:"Cancel abandoned drafts after this many hours (0 = keep forever)."`
	VerificationMode      string   `json:"verification_mode" enum:"shield,auto_approve,manual" default:"shield" doc:"shield: wait for owlERP Shield (auto-approve when shield is not installed); auto_approve: skip verification; manual: staff verify every order."`
	RepriceOnConfirm      bool     `json:"reprice_on_confirm" default:"true" doc:"Re-quote draft prices from the catalog when the order is confirmed (seasonal prices may have changed)."`
	MaxLinesPerOrder      int      `json:"max_lines_per_order" min:"1" max:"500" default:"100" doc:"Maximum lines on one order."`
	MaxLineQty            int64    `json:"max_line_qty" min:"1" max:"1000000" default:"1000" doc:"Maximum quantity on one line."`
	AllowManualDiscounts  bool     `json:"allow_manual_discounts" default:"true" doc:"Allow staff/API to set line and order discounts (vouchers are always allowed when enabled)."`
	RestockCourierReturns bool     `json:"restock_courier_returns" default:"true" doc:"Courier returns (order → returned) are recorded as restockable returns."`
	// MarketplaceCODVerification: a marketplace order the merchant ships and the buyer pays on delivery (neither
	// collected nor fulfilled by the channel, e.g. a WooCommerce COD order) waits in pending_verification for
	// shield's COD checks like any COD order; channel-prepaid and channel-fulfilled orders skip them. Added 2026-12-04.
	MarketplaceCODVerification bool `json:"marketplace_cod_verification" default:"true" doc:"Marketplace orders the merchant ships and the buyer pays cash on delivery (e.g. WooCommerce COD) go through owlERP Shield's COD checks like any COD order; orders the channel collected or ships itself skip them."`
	// Merchant shipping: how a workspace outside Bangladesh charges delivery (countrypack.DeliveryMerchantShipping,
	// founders' default of 2026-12-18, BUG-0490): a flat rate per order, free once free_delivery_over_minor is reached,
	// optional pickup, to the countries in ship_to_countries (empty = the workspace's own country). The merchant sets
	// them (PUT /v1/sales/settings/shipping, shipping.go); a Bangladeshi workspace ignores them and keeps its courier
	// zones above.
	ShippingFlatRateMinor int64    `json:"shipping_flat_rate_minor" min:"0" max:"10000000" default:"0" doc:"Outside Bangladesh: shipping charged per order, in the workspace currency's minor unit (1000 = 10.00); 0 = free shipping. Free once free_delivery_over_minor is reached. Bangladeshi workspaces use the inside / outside Dhaka charges instead."`
	PickupEnabled         bool     `json:"pickup_enabled" default:"false" doc:"Outside Bangladesh: customers may collect their order instead of having it shipped (no charge)."`
	PickupInstructions    string   `json:"pickup_instructions" max:"300" default:"" doc:"Outside Bangladesh: where and when customers collect a pickup order (shown at checkout)."`
	ShipToCountries       []string `json:"ship_to_countries" max:"60" unique:"true" elem.pattern:"^[A-Z]{2}$" default:"" doc:"Outside Bangladesh: the countries the shop ships to (ISO 3166-1 alpha-2). Empty = the workspace's own country only."`

	// tax is the workspace's country-locked tax position (tax.go; not a setting).
	tax salesTax
	// delivery is the workspace's country-pack address and delivery model (shipping.go; not a setting).
	delivery deliveryModel
}

func (s Settings) pricing() pricingSettings {
	return pricingSettings{VATInclusive: s.VATInclusive, InsideDhakaMinor: s.DeliveryChargeInsideDhakaMinor,
		OutsideDhakaMinor: s.DeliveryChargeOutsideDhakaMinor, InsideDhakaDistricts: s.InsideDhakaDistricts,
		FreeDeliveryOverMinor: s.FreeDeliveryOverMinor, RoundingMode: s.tax.roundingMode(), RateCode: s.tax.rateCode,
		MerchantShipping: s.delivery.merchantShipping(), FlatRateMinor: s.ShippingFlatRateMinor}
}

func (s Settings) reservationTTL() time.Duration {
	return time.Duration(s.OrderReservationTTLMinutes) * time.Minute
}

// settings loads the effective settings for a tenant (defaults ⊕ global ⊕ tenant).
func (s *service) settings(ctx context.Context, tenantID uuid.UUID) (Settings, error) {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		return Settings{}, err
	}
	if cfg.OrderPrefix == "" {
		cfg.OrderPrefix = "SO"
	}
	if cfg.ReturnPrefix == "" {
		cfg.ReturnPrefix = "RET"
	}
	if cfg.NumberDigits == 0 {
		cfg.NumberDigits = 6
	}
	if cfg.MaxLinesPerOrder == 0 {
		cfg.MaxLinesPerOrder = 100
	}
	if cfg.MaxLineQty == 0 {
		cfg.MaxLineQty = 1000
	}
	if cfg.VerificationMode == "" {
		cfg.VerificationMode = VerifyShield
	}
	s.applyTax(ctx, tenantID, &cfg)
	s.applyDelivery(ctx, tenantID, &cfg)
	return cfg, nil
}
