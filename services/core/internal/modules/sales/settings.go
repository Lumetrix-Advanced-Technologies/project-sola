package sales

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// Settings are the sales module settings (manifest schema below; ops edits them
// globally or per tenant). Every runtime-tunable behaviour lives here.
type Settings struct {
	OrderPrefix                     string   `json:"order_prefix"`
	ReturnPrefix                    string   `json:"return_prefix"`
	NumberDigits                    int      `json:"number_digits"`
	DeliveryChargeInsideDhakaMinor  int64    `json:"delivery_charge_inside_dhaka_minor"`
	DeliveryChargeOutsideDhakaMinor int64    `json:"delivery_charge_outside_dhaka_minor"`
	InsideDhakaDistricts            []string `json:"inside_dhaka_districts"`
	FreeDeliveryOverMinor           int64    `json:"free_delivery_over_minor"`
	VATInclusive                    bool     `json:"vat_inclusive"`
	DefaultTaxBPS                   int64    `json:"default_tax_bps"`
	OrderReservationTTLMinutes      int      `json:"order_reservation_ttl_minutes"`
	AutoCancelUnverifiedHours       int      `json:"auto_cancel_unverified_hours"`
	AutoCancelStatuses              []string `json:"auto_cancel_statuses"`
	AutoCancelDraftHours            int      `json:"auto_cancel_draft_hours"`
	VerificationMode                string   `json:"verification_mode"`
	RepriceOnConfirm                bool     `json:"reprice_on_confirm"`
	MaxLinesPerOrder                int      `json:"max_lines_per_order"`
	MaxLineQty                      int64    `json:"max_line_qty"`
	AllowManualDiscounts            bool     `json:"allow_manual_discounts"`
	RestockCourierReturns           bool     `json:"restock_courier_returns"`
	// MarketplaceCODVerification: a marketplace order the merchant ships and the buyer pays on delivery (neither
	// collected nor fulfilled by the channel, e.g. a WooCommerce COD order) waits in pending_verification for
	// shield's COD checks like any COD order; channel-prepaid and channel-fulfilled orders skip them. Added 2026-12-04.
	MarketplaceCODVerification bool `json:"marketplace_cod_verification"`
	// Merchant shipping: how a workspace outside Bangladesh charges delivery (countrypack.DeliveryMerchantShipping,
	// founders' default of 2026-12-18, BUG-0490): a flat rate per order, free once free_delivery_over_minor is reached,
	// optional pickup, to the countries in ship_to_countries (empty = the workspace's own country). The merchant sets
	// them (PUT /v1/sales/settings/shipping, shipping.go); a Bangladeshi workspace ignores them and keeps its courier
	// zones above.
	ShippingFlatRateMinor int64    `json:"shipping_flat_rate_minor"`
	PickupEnabled         bool     `json:"pickup_enabled"`
	PickupInstructions    string   `json:"pickup_instructions"`
	ShipToCountries       []string `json:"ship_to_countries"`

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

// settingsDefaults are the manifest defaults (validated against settingsSchema at startup and in tests).
func settingsDefaults() map[string]any {
	return map[string]any{
		"order_prefix":                        "SO",
		"return_prefix":                       "RET",
		"number_digits":                       6,
		"delivery_charge_inside_dhaka_minor":  7000,
		"delivery_charge_outside_dhaka_minor": 13000,
		"inside_dhaka_districts":              []any{"Dhaka", "ঢাকা"},
		"free_delivery_over_minor":            0,
		"vat_inclusive":                       true,
		"default_tax_bps":                     0,
		"order_reservation_ttl_minutes":       2880,
		"auto_cancel_unverified_hours":        72,
		"auto_cancel_statuses":                []any{"pending_verification", "voice_confirming"}, // advance_required: merchant decides (D-046)
		"auto_cancel_draft_hours":             168,
		"verification_mode":                   VerifyShield,
		"reprice_on_confirm":                  true,
		"max_lines_per_order":                 100,
		"marketplace_cod_verification":        true,
		"max_line_qty":                        1000,
		"allow_manual_discounts":              true,
		"restock_courier_returns":             true,
		"shipping_flat_rate_minor":            0,
		"pickup_enabled":                      false,
		"pickup_instructions":                 "",
		"ship_to_countries":                   []any{},
	}
}

func intProp(min, max int, desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": min, "maximum": max, "description": desc}
}

var settingsSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"properties": map[string]any{
		"order_prefix": map[string]any{"type": "string", "pattern": "^[A-Z][A-Z0-9]{0,9}$",
			"description": "Order number prefix: SO → SO-2026-000123 (per-tenant, per-year series)."},
		"return_prefix": map[string]any{"type": "string", "pattern": "^[A-Z][A-Z0-9]{0,9}$",
			"description": "Return number prefix: RET → RET-2026-000001."},
		"number_digits": intProp(4, 10, "Zero-padded digits of the running number."),
		"delivery_charge_inside_dhaka_minor": intProp(0, 10_000_000,
			"Delivery charge (paisa) when the shipping district is in inside_dhaka_districts. 7000 = ৳70."),
		"delivery_charge_outside_dhaka_minor": intProp(0, 10_000_000,
			"Delivery charge (paisa) for every other district. 13000 = ৳130."),
		"inside_dhaka_districts": map[string]any{"type": "array", "maxItems": 64, "uniqueItems": true,
			"items":       map[string]any{"type": "string", "minLength": 1, "maxLength": 80},
			"description": "Districts charged the inside-Dhaka rate (case-insensitive; ' district'/' city' suffixes ignored)."},
		"free_delivery_over_minor": intProp(0, 1_000_000_000,
			"Free delivery when items total after discounts reaches this amount (minor units: paisa in Bangladesh); 0 = off. Outside Bangladesh it is the merchant's free-shipping threshold (PUT /v1/sales/settings/shipping)."),
		"vat_inclusive": map[string]any{"type": "boolean",
			"description": "Catalog prices include VAT (true) or VAT is added on top (false)."},
		"default_tax_bps": intProp(0, 10000,
			"VAT rate in basis points for products without their own rate (0 = VAT-exempt; 1500 = 15%)."),
		"order_reservation_ttl_minutes": intProp(0, 43200,
			"Stock reservation lifetime from confirmation (minutes; 0 = until dispatch/cancel). Default 2 days."),
		"auto_cancel_unverified_hours": intProp(0, 720,
			"Cancel orders still unverified this many hours after confirmation (statuses in auto_cancel_statuses; 0 = off). Orders with money paid are never auto-cancelled."),
		"auto_cancel_statuses": map[string]any{"type": "array", "uniqueItems": true,
			"items":       map[string]any{"type": "string", "enum": []any{"pending_verification", "voice_confirming", "advance_required"}},
			"description": "Which unverified statuses the stale-order sweep may cancel. advance_required is opt-in: by default the merchant reviews orders whose advance fee was not paid (D-046)."},
		"auto_cancel_draft_hours": intProp(0, 8760, "Cancel abandoned drafts after this many hours (0 = keep forever)."),
		"verification_mode": map[string]any{"type": "string", "enum": []any{VerifyShield, VerifyAutoApprove, VerifyManual},
			"description": "shield: wait for owlERP Shield (auto-approve when shield is not installed); auto_approve: skip verification; manual: staff verify every order."},
		"reprice_on_confirm": map[string]any{"type": "boolean",
			"description": "Re-quote draft prices from the catalog when the order is confirmed (seasonal prices may have changed)."},
		"max_lines_per_order": intProp(1, 500, "Maximum lines on one order."),
		"marketplace_cod_verification": map[string]any{"type": "boolean",
			"description": "Marketplace orders the merchant ships and the buyer pays cash on delivery (e.g. WooCommerce COD) go through owlERP Shield's COD checks like any COD order; orders the channel collected or ships itself skip them."},
		"max_line_qty": intProp(1, 1_000_000, "Maximum quantity on one line."),
		"allow_manual_discounts": map[string]any{"type": "boolean",
			"description": "Allow staff/API to set line and order discounts (vouchers are always allowed when enabled)."},
		"restock_courier_returns": map[string]any{"type": "boolean",
			"description": "Courier returns (order → returned) are recorded as restockable returns."},
		"shipping_flat_rate_minor": intProp(0, 10_000_000,
			"Outside Bangladesh: shipping charged per order, in the workspace currency's minor unit (1000 = 10.00); 0 = free shipping. Free once free_delivery_over_minor is reached. Bangladeshi workspaces use the inside / outside Dhaka charges instead."),
		"pickup_enabled": map[string]any{"type": "boolean",
			"description": "Outside Bangladesh: customers may collect their order instead of having it shipped (no charge)."},
		"pickup_instructions": map[string]any{"type": "string", "maxLength": 300,
			"description": "Outside Bangladesh: where and when customers collect a pickup order (shown at checkout)."},
		"ship_to_countries": map[string]any{"type": "array", "maxItems": 60, "uniqueItems": true,
			"items":       map[string]any{"type": "string", "pattern": "^[A-Z]{2}$"},
			"description": "Outside Bangladesh: the countries the shop ships to (ISO 3166-1 alpha-2). Empty = the workspace's own country only."},
	},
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
