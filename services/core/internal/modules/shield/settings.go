package shield

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
)

// Settings are the shield module settings. The SRS-2 keys and defaults are
// binding (kb/architecture/fraud-scoring.md §4); the rest are operational
// tunables (contract §4 rule 4: nothing an operator may need to tune is a
// constant). Cross-field rules JSON Schema cannot express are checked by
// Validate.
type Settings struct {
	// --- SRS-2 base rate and evidence (fraud-scoring §3, §4)
	PriorRefusalRate     float64 `json:"prior_refusal_rate"`
	PriorStrength        float64 `json:"prior_strength"`
	LocalWeight          float64 `json:"local_weight"`
	HalfLifeDays         float64 `json:"half_life_days"`
	NetworkMaxAgeDays    int     `json:"network_max_age_days"`
	MinMerchants         int     `json:"min_merchants"`
	NetworkParticipation bool    `json:"network_participation"`
	// NetworkShareWooCommerce: the merchant shows the Owletly network notice on its own WooCommerce shop, so that
	// shop's orders may reach the network (P2v; every other platform channel stays merchant-local, D-746).
	NetworkShareWooCommerce bool `json:"network_share_woocommerce"`
	// NetworkNoticeVersion is the shopper fraud-check notice version recorded as current (D-1686; global only): an
	// order reaches the network only when its shopper was shown this version ("" = none recorded: nothing is shared).
	NetworkNoticeVersion string `json:"network_notice_version"`
	// --- adjustments
	BlacklistPointsPerReport    int     `json:"blacklist_points_per_report"`
	BlacklistPointsCap          int     `json:"blacklist_points_cap"`
	BlacklistHardRuleReports    int     `json:"blacklist_hard_rule_reports"`
	BlacklistEvidenceWindowDays int     `json:"blacklist_evidence_window_days"`
	BlacklistReportTTLDays      int     `json:"blacklist_report_ttl_days"`
	VelocityWindowHours         int     `json:"velocity_window_hours"`
	VelocityFreeOrders          int     `json:"velocity_free_orders"`
	VelocityPointsPerOrder      int     `json:"velocity_points_per_order"`
	VelocityPointsCap           int     `json:"velocity_points_cap"`
	HighValueThresholdMinor     int64   `json:"high_value_threshold_minor"`
	HighValueNewPoints          int     `json:"high_value_new_points"`
	PoorAddressThreshold        float64 `json:"poor_address_threshold"`
	PoorAddressPoints           int     `json:"poor_address_points"`
	LoyalMinDelivered           int     `json:"loyal_min_delivered"`
	LoyalPoints                 int     `json:"loyal_points"`
	NewCustomerEvidence         float64 `json:"new_customer_evidence"`
	// --- DEVICE_REUSE (srs-2.1, beta D6, fraud-scoring §3.8; scored only where shield.device_reuse is on)
	DeviceReuseWindowHours    int `json:"device_reuse_window_hours"`
	DeviceReuseMinPhones      int `json:"device_reuse_min_phones"`
	DeviceReusePointsPerPhone int `json:"device_reuse_points_per_phone"`
	DeviceReusePointsCap      int `json:"device_reuse_points_cap"`
	// --- calibration (fraud-scoring §9)
	CalibrationWindowDays int `json:"calibration_window_days"`
	CalibrationMinLabels  int `json:"calibration_min_labels"`
	// --- decision
	LowThreshold      int    `json:"low_threshold"`
	HighThreshold     int    `json:"high_threshold"`
	NewCustomerPolicy string `json:"new_customer_policy"`
	// --- advance fee (fraud-scoring §10–11)
	AdvanceFeeMode             string   `json:"advance_fee_mode"`
	DefaultDeliveryChargeMinor int64    `json:"default_delivery_charge_minor"`
	AdvanceFeePercent          int64    `json:"advance_fee_percent"`
	AdvanceFeeRoundToMinor     int64    `json:"advance_fee_round_to_minor"`
	AdvanceFeeCapMinor         int64    `json:"advance_fee_cap_minor"`
	AdvanceFeeTTLHours         int      `json:"advance_fee_ttl_hours"`
	AdvanceFeeReminderHours    int      `json:"advance_fee_reminder_hours"`
	AdvanceFeeExpiredAction    string   `json:"advance_fee_expired_action"`
	DispatchSLAHours           int      `json:"dispatch_sla_hours"`
	WalletProvider             string   `json:"wallet_provider"`
	WalletProvidersOffered     []string `json:"wallet_providers_offered"`
	AdvanceMessage             string   `json:"advance_message"`
	SendAdvanceLink            bool     `json:"send_advance_link"`
	CollectPrepayment          bool     `json:"collect_prepayment"`
	// --- advance-fee rules (kb/legal/bangladesh-payments-and-bkash.md §5; country-locked: bounds apply to BD
	// workspaces only, see compliance.go). Added 2026-12-02.
	AdvanceRefundOnCancel          bool   `json:"advance_refund_on_cancel"`
	AdvanceRefundDueDays           int    `json:"advance_refund_due_days"`
	AdvanceRefundForceMajeureHours int    `json:"advance_refund_force_majeure_hours"`
	AdvanceRefundWindowDays        int    `json:"advance_refund_window_days"`
	AdvanceFeeGoodsReadyToShip     bool   `json:"advance_fee_goods_ready_to_ship"`
	AdvanceFeeCapPercentNotReady   int64  `json:"advance_fee_cap_percent_not_ready"`
	MerchantIdentityType           string `json:"merchant_identity_type"`
	MerchantIdentityNumber         string `json:"merchant_identity_number"`
	ComplaintContact               string `json:"complaint_contact"`
	// --- voice confirmation (fraud-scoring §10)
	VoiceMaxAttempts          int        `json:"voice_max_attempts"`
	VoiceRetryIntervalMinutes int        `json:"voice_retry_interval_minutes"`
	VoiceQuietHours           QuietHours `json:"voice_quiet_hours"`
	VoiceExhaustedAction      string     `json:"voice_exhausted_action"`
	VoiceLanguage             string     `json:"voice_language"`
	VoiceResultPollSeconds    int        `json:"voice_result_poll_seconds"`
	VoiceResultMaxPolls       int        `json:"voice_result_max_polls"`
	VoiceMaxDurationSeconds   int        `json:"voice_max_duration_seconds"`
	TelephonyProvider         string     `json:"telephony_provider"`
	MerchantName              string     `json:"merchant_name"`
	Timezone                  string     `json:"timezone"`
	// --- courier telemetry (fraud-scoring §3.2)
	CourierHistoryProviders     []string `json:"courier_history_providers"`
	CourierHistoryTimeoutMS     int      `json:"courier_history_timeout_ms"`
	CourierHistoryCacheTTLHours int      `json:"courier_history_cache_ttl_hours"`
	AddressBrainFallback        bool     `json:"address_brain_fallback"`
	// --- dispatch
	DefaultCourier           string   `json:"default_courier"`
	EnabledCouriers          []string `json:"enabled_couriers"`
	DispatchOn               string   `json:"dispatch_on"`
	DefaultParcelWeightGrams int      `json:"default_parcel_weight_grams"`
	TrackingPollMinutes      int      `json:"tracking_poll_minutes"`
	TrackingMaxDays          int      `json:"tracking_max_days"`
	TrackingMaxFailures      int      `json:"tracking_max_failures"`
	CourierReturnStatus      string   `json:"courier_return_status"`
	// --- reporting
	SavingsReturnCostMinor int64 `json:"savings_return_cost_minor"`
	// --- webhooks & credentials
	WebhookBaseURL string      `json:"webhook_base_url"`
	Credentials    Credentials `json:"credentials"`
}

// QuietHours is a local-time window during which no call is placed.
type QuietHours struct {
	Start string `json:"start"` // "21:00"
	End   string `json:"end"`   // "09:00"
}

// Credentials are per-provider secrets (masked in every API response).
type Credentials map[string]map[string]string

// Provider returns the credentials of provider (nil when not configured).
func (c Credentials) Provider(name string) map[string]string {
	if c == nil {
		return nil
	}
	m := c[name]
	if len(m) == 0 {
		return nil
	}
	return m
}

// Enumerations.
const (
	PolicyAuto    = "auto"
	PolicyVoice   = "voice"
	PolicyAdvance = "advance"

	FeeModeDeliveryCharge = "delivery_charge"
	FeeModePercent        = "percent"
	FeeModeManual         = "manual" // override with an explicit amount
	// FeeModePrepayment: the whole amount due of an order the customer chose to pay by wallet (collect_prepayment).
	FeeModePrepayment = "prepayment"

	ActionManualReview = "manual_review"
	ActionCancel       = "cancel"
	ActionAdvanceFee   = "advance_fee"

	DispatchOnBooking = "booking"
	DispatchOnPickup  = "pickup"
)

// Known providers (settings enums).
var (
	courierProviders = []string{"steadfast", "pathao", "redx"}
	// walletProviders are the DEPRECATED wallet kind's providers (advance fees requested before 2026-12-02 finish on
	// it). New advance fees go through payments, whose country pack offers no Nagad since 2026-12-07 (founders: "Nagad
	// only for our subscriptions"); the default offer below is bKash only and migration 0007 removed Nagad from stored
	// offers, so "nagad" here only lets an old advance that was started with Nagad finish.
	walletProviders    = []string{"bkash", "nagad"}
	telephonyProviders = []string{"gateway"}
)

func anySlice(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// settingsDefaults are the manifest defaults (validated against settingsSchema in tests).
func settingsDefaults() map[string]any {
	return map[string]any{
		"prior_refusal_rate":             0.18,
		"prior_strength":                 6,
		"local_weight":                   1.5,
		"half_life_days":                 180,
		"network_max_age_days":           730,
		"min_merchants":                  2,
		"network_participation":          true,
		"network_share_woocommerce":      false,
		"network_notice_version":         "",
		"blacklist_points_per_report":    20,
		"blacklist_points_cap":           40,
		"blacklist_hard_rule_reports":    2,
		"blacklist_evidence_window_days": 90,
		"blacklist_report_ttl_days":      365,
		"velocity_window_hours":          24,
		"velocity_free_orders":           2,
		"velocity_points_per_order":      8,
		"velocity_points_cap":            24,
		"high_value_threshold_minor":     500000,
		"high_value_new_points":          10,
		"poor_address_threshold":         0.5,
		"poor_address_points":            8,
		"loyal_min_delivered":            3,
		"loyal_points":                   -10,
		"new_customer_evidence":          1,
		"device_reuse_window_hours":      168,
		"device_reuse_min_phones":        2,
		"device_reuse_points_per_phone":  5,
		"device_reuse_points_cap":        15,
		"calibration_window_days":        90,
		"calibration_min_labels":         400,
		"low_threshold":                  30,
		"high_threshold":                 70,
		"new_customer_policy":            PolicyAuto,

		"advance_fee_mode":              FeeModeDeliveryCharge,
		"default_delivery_charge_minor": 12000,
		"advance_fee_percent":           10,
		"advance_fee_round_to_minor":    1000,
		"advance_fee_cap_minor":         0,
		"advance_fee_ttl_hours":         24,
		"advance_fee_reminder_hours":    6,
		"advance_fee_expired_action":    ActionManualReview,
		"dispatch_sla_hours":            48,
		"wallet_provider":               "bkash",
		"wallet_providers_offered":      []any{"bkash"},
		"advance_message":               "",
		"send_advance_link":             true,
		"collect_prepayment":            false, // ADR-0021: payments owns online prepayment (pay-first checkout); legacy wallet path opt-in

		// advance-fee rules (legal research §5, verified_by_advisor: false): A7 refund within 3 days (Bangladesh Bank PSD
		// Circular 10/2023 as reported; ≤ 10 by DCOG ৩.৫.১), A8 72 h after force majeure (৩.৪.৪), A10 bKash refund
		// window 60 days, A3 10 % cap for goods not ready to ship (৩.২.১০)
		"advance_refund_on_cancel":           true,
		"advance_refund_due_days":            3,
		"advance_refund_force_majeure_hours": 72,
		"advance_refund_window_days":         60,
		"advance_fee_goods_ready_to_ship":    true,
		"advance_fee_cap_percent_not_ready":  10,
		"merchant_identity_type":             "",
		"merchant_identity_number":           "",
		"complaint_contact":                  "",

		"voice_max_attempts":           3,
		"voice_retry_interval_minutes": 30,
		"voice_quiet_hours":            map[string]any{"start": "21:00", "end": "09:00"},
		"voice_exhausted_action":       ActionAdvanceFee,
		"voice_language":               "bn",
		"voice_result_poll_seconds":    90,
		"voice_result_max_polls":       5,
		"voice_max_duration_seconds":   120,
		"telephony_provider":           "gateway",
		"merchant_name":                "",
		"timezone":                     "Asia/Dhaka",

		"courier_history_providers":       []any{},
		"courier_history_timeout_ms":      2500,
		"courier_history_cache_ttl_hours": 24,
		"address_brain_fallback":          true,

		"default_courier":             "steadfast",
		"enabled_couriers":            []any{"steadfast", "pathao", "redx"},
		"dispatch_on":                 DispatchOnBooking,
		"default_parcel_weight_grams": 500,
		"tracking_poll_minutes":       60,
		"tracking_max_days":           14,
		"tracking_max_failures":       6,
		"courier_return_status":       "refused",

		"savings_return_cost_minor": 15000,

		"webhook_base_url": devWebhookBaseURL,
		"credentials":      map[string]any{},
	}
}

func intP(min, max int64, desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": min, "maximum": max, "description": desc}
}

func numP(min, max float64, desc string) map[string]any {
	return map[string]any{"type": "number", "minimum": min, "maximum": max, "description": desc}
}

func secret(desc string) map[string]any {
	return map[string]any{"type": "string", "maxLength": 8192, "writeOnly": true, "format": "password", "description": desc}
}

func credObject(props map[string]any) map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "properties": props}
}

var timeOfDay = map[string]any{"type": "string", "pattern": "^([01][0-9]|2[0-3]):[0-5][0-9]$"}

var settingsSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"properties": map[string]any{
		"prior_refusal_rate": map[string]any{"type": "number", "exclusiveMinimum": 0, "exclusiveMaximum": 1,
			"description": "SRS-2 μ0: market prior refusal rate for customers without evidence (0 < μ0 < 1)."},
		"prior_strength": map[string]any{"type": "number", "exclusiveMinimum": 0, "maximum": 1000,
			"description": "SRS-2 k: pseudo-observations behind the prior (base rate and confidence)."},
		"local_weight":              numP(1, 10, "Weight of the merchant's own delivered/refused orders (≥ 1)."),
		"half_life_days":            map[string]any{"type": "number", "exclusiveMinimum": 0, "maximum": 3650, "description": "Network evidence half-life (days)."},
		"network_max_age_days":      intP(30, 3650, "Network outcomes older than this are ignored and purged."),
		"min_merchants":             intP(2, 100, "k-threshold: other merchants' data counts only from ≥ this many distinct other merchants (privacy)."),
		"network_participation":     map[string]any{"type": "boolean", "description": "Give-to-get: contribute outcomes to and receive signals from the Owletly network."},
		"network_share_woocommerce": map[string]any{"type": "boolean", "description": "Your own WooCommerce shop shows the Owletly fraud-check notice to buyers (the snippet of GET /v1/shield/network-notice, in its current version), so its cash-on-delivery outcomes may be shared with the network. Orders from Shopify, Daraz, Amazon, the Meta catalog, Whop, Google and other platforms are never shared (their terms); they count in your own history only."},
		"network_notice_version": map[string]any{"type": "string", "maxLength": 32, "pattern": "^([0-9a-z][0-9a-z.-]{0,31})?$", "x-global-only": true,
			"description": "The shopper fraud-check notice version recorded as current (kb/legal/drafts/shopper-page-footer.md §3, D-1686): an order reaches the network only when its shopper was shown this version on Owletly's pages (or on a WooCommerce shop with network_share_woocommerce). Empty = no notice recorded: nothing is shared. Set by Owletly's team to the version the shopper pages show (GET /v1/shield/network-notice: shown_version) once that text is approved."},

		"blacklist_points_per_report":    intP(0, 100, "BLACKLISTED points per verified reporting merchant."),
		"blacklist_points_cap":           intP(0, 100, "BLACKLISTED cap."),
		"blacklist_hard_rule_reports":    intP(1, 100, "Reports from this many merchants force advance fee."),
		"blacklist_evidence_window_days": intP(1, 3650, "A report is verified when its cited refusal happened within this many days."),
		"blacklist_report_ttl_days":      intP(1, 3650, "Reports expire after this many days."),
		"velocity_window_hours":          intP(1, 720, "Velocity window (hours)."),
		"velocity_free_orders":           intP(0, 1000, "Orders in the window that add no points."),
		"velocity_points_per_order":      intP(0, 100, "VELOCITY points per order beyond the free ones."),
		"velocity_points_cap":            intP(0, 100, "VELOCITY cap."),
		"high_value_threshold_minor":     intP(0, 100_000_000_00, "HIGH_VALUE_NEW applies to new customers when the amount due exceeds this (paisa). 500000 = ৳5,000."),
		"high_value_new_points":          intP(0, 100, "HIGH_VALUE_NEW points."),
		"poor_address_threshold":         numP(0, 1, "POOR_ADDRESS applies when address quality q is below this."),
		"poor_address_points":            intP(0, 100, "POOR_ADDRESS points."),
		"loyal_min_delivered":            intP(1, 1000, "LOYAL_CUSTOMER needs this many delivered orders with you and no refusals."),
		"loyal_points":                   intP(-100, 0, "LOYAL_CUSTOMER points (≤ 0)."),
		"new_customer_evidence": map[string]any{"type": "number", "exclusiveMinimum": 0, "maximum": 1000,
			"description": "A customer is new while D + R is below this."},
		"device_reuse_window_hours":     intP(1, 720, "DEVICE_REUSE (shield.device_reuse on): the window, in hours, in which the order's device is looked up across other phone numbers. At most 720 (the device code is kept 30 days)."),
		"device_reuse_min_phones":       intP(2, 100, "DEVICE_REUSE applies when the order's device placed orders with at least this many other phone numbers in the window (k-threshold; ≥ 2)."),
		"device_reuse_points_per_phone": intP(0, 100, "DEVICE_REUSE points for the first qualifying phone number and each one beyond it."),
		"device_reuse_points_cap":       intP(0, 100, "DEVICE_REUSE cap."),
		"calibration_window_days":       intP(7, 730, "Calibration snapshots label the cash-on-delivery orders that finished in this many trailing days."),
		"calibration_min_labels":        intP(1, 1_000_000, "Labelled orders a calibration snapshot needs before it is ready: the evidence a change of the scoring weights needs (fraud-scoring §9)."),
		"low_threshold":                 intP(1, 99, "Scores below this are auto-approved."),
		"high_threshold":                intP(2, 100, "Scores at or above this require an advance fee (must be > low_threshold)."),
		"new_customer_policy": map[string]any{"type": "string", "enum": []any{PolicyAuto, PolicyVoice, PolicyAdvance},
			"description": "Minimum treatment for new customers (a floor; never lowers a decision)."},

		"advance_fee_mode": map[string]any{"type": "string", "enum": []any{FeeModeDeliveryCharge, FeeModePercent},
			"description": "delivery_charge: collect the delivery charge; percent: a share of the order total."},
		"default_delivery_charge_minor": intP(0, 10_000_000, "Advance when the order has no delivery charge (paisa). 12000 = ৳120."),
		"advance_fee_percent":           intP(1, 100, "Percent of the order total (percent mode)."),
		"advance_fee_round_to_minor":    intP(1, 10_000_000, "Round the fee UP to a multiple of this (paisa). 1000 = ৳10."),
		"advance_fee_cap_minor":         intP(0, 1_000_000_000, "Maximum advance fee (paisa); 0 = no cap besides the order total."),
		"advance_fee_ttl_hours":         intP(1, 720, "Hours the customer has to pay the advance."),
		"advance_fee_reminder_hours":    intP(0, 720, "Send one reminder this many hours after the request (0 = none)."),
		"advance_fee_expired_action": map[string]any{"type": "string", "enum": []any{ActionManualReview, ActionCancel},
			"description": "When the advance is not paid in time: manual_review (default, D-046) or cancel (merchant opt-in)."},
		"dispatch_sla_hours": intP(1, 720, "Advance-paid orders must be dispatched within this many hours (alert)."),
		"wallet_provider": map[string]any{"type": "string", "enum": anySlice(walletProviders),
			"description": "DEPRECATED (wallet kind): only advance fees requested before the move to online payments (2026-12-02) still use it. New advance fees are collected through online payments with the providers enabled under Payments (Bangladesh: bKash)."},
		"wallet_providers_offered": map[string]any{"type": "array", "uniqueItems": true, "minItems": 1,
			"items": map[string]any{"type": "string", "enum": anySlice(walletProviders)}, "description": "DEPRECATED (wallet kind): wallets offered on the payment page of advance fees requested before 2026-12-02. New advance fees offer the online payment providers enabled under Payments."},
		"collect_prepayment": map[string]any{"type": "boolean",
			"description": "LEGACY wallet prepayment (off by default since online payments, ADR-0021, collect prepayments before the order is confirmed): when the customer chose to pay by wallet (the order's payment_method is prepaid) and money is still due, request the full amount through the advance-fee flow before the order can ship, whatever the risk score. Turn on together with checkout's legacy_wallet_methods. Off: such orders are scored like COD and the courier collects what is due. An order confirmed already fully paid is approved as PREPAID either way."},
		"advance_refund_on_cancel": map[string]any{"type": "boolean",
			"description": "Refund a paid advance automatically, in full and to the original payment, when its order is cancelled (Bangladesh: Digital Commerce Operation Guidelines 2021 ৩.৫.১ require the refund; off = refund it by hand before advance_refund_due_days)."},
		"advance_refund_due_days":            intP(1, 30, "Days within which an advance owed back to the shopper must be refunded (cancelled order, late or duplicate payment). Bangladesh: 1–10 (DCOG ৩.৫.১), default 3 (Bangladesh Bank PSD Circular 10/2023 as reported; not verified by an adviser)."),
		"advance_refund_force_majeure_hours": intP(1, 240, "Hours within which the advance is refunded when the order is cancelled for force majeure or out of stock. Bangladesh: at most 72 (DCOG ৩.৪.৪)."),
		"advance_refund_window_days":         intP(1, 365, "bKash refunds a payment only within this many days of it (bKash refund documentation: 60). Older advances are refunded outside Owletly (runbook)."),
		"advance_fee_goods_ready_to_ship": map[string]any{"type": "boolean",
			"description": "The goods you sell are in Bangladesh and ready to hand to a courier within 48 hours. Off: advances are capped at advance_fee_cap_percent_not_ready % of the goods value (DCOG ৩.২.১০) and checkout no longer offers paying in full online first. An order with a pre-order line is always capped and never paid first."},
		"advance_fee_cap_percent_not_ready": intP(0, 100, "Maximum advance, in % of the goods value, for goods not ready to ship (advance_fee_goods_ready_to_ship off, or a pre-order line). Bangladesh: at most 10 (DCOG ৩.২.১০)."),
		"merchant_identity_type": map[string]any{"type": "string", "enum": []any{"", "trade_licence", "tin", "bin", "vat_enlistment", "ubid", "dbid", "pra"},
			"description": "Kind of the business identity number shown to shoppers on the advance-fee page (Bangladesh: DCOG ৩.১.১২ requires one)."},
		"merchant_identity_number": map[string]any{"type": "string", "maxLength": 40, "description": "The business identity number shown to shoppers (trade licence, TIN, BIN, UBID, DBID or PRA)."},
		"complaint_contact":        map[string]any{"type": "string", "maxLength": 120, "description": "Where shoppers complain (phone or e-mail), shown on the advance-fee page; complaints are answered within 72 hours (DCOG ৩.৪.১–৩.৪.২)."},
		"send_advance_link": map[string]any{"type": "boolean",
			"description": "Send the advance-fee payment link to the customer through owlKEEPER (contracts.Messenger). Turn off if another flow sends it."},
		"advance_message": map[string]any{"type": "string", "maxLength": 500,
			"description": "Custom text of the advance-fee message ({amount} and {order} are replaced). Empty = neutral default."},

		"voice_max_attempts":           intP(1, 10, "Call attempts before voice_exhausted_action."),
		"voice_retry_interval_minutes": intP(5, 1440, "Minutes between call attempts."),
		"voice_quiet_hours": map[string]any{"type": "object", "additionalProperties": false, "required": []any{"start", "end"},
			"properties":  map[string]any{"start": timeOfDay, "end": timeOfDay},
			"description": "No calls between start and end (tenant local time); calls are deferred to the window end."},
		"voice_exhausted_action": map[string]any{"type": "string", "enum": []any{ActionAdvanceFee, ActionManualReview, ActionCancel},
			"description": "After the last inconclusive call: advance_fee (default), manual_review or cancel (merchant opt-in)."},
		"voice_language":             map[string]any{"type": "string", "enum": []any{"bn", "en"}, "description": "Language of the voice script."},
		"voice_result_poll_seconds":  intP(10, 3600, "Ask the telephony gateway for the result this long after placing a call (fallback when no webhook arrives)."),
		"voice_result_max_polls":     intP(1, 50, "Result polls per call before it is treated as failed."),
		"voice_max_duration_seconds": intP(30, 900, "Maximum call length."),
		"telephony_provider":         map[string]any{"type": "string", "enum": anySlice(telephonyProviders), "description": "Telephony adapter."},
		"merchant_name":              map[string]any{"type": "string", "maxLength": 80, "description": "Name spoken in the call disclosure and used in messages (empty = 'your shop'); the advance-fee page and its seller disclosure show the workspace's name when empty (the business owner is the seller, D-587)."},
		"timezone":                   map[string]any{"type": "string", "minLength": 1, "maxLength": 64, "description": "IANA time zone for quiet hours (default Asia/Dhaka)."},

		"courier_history_providers": map[string]any{"type": "array", "uniqueItems": true,
			"items": map[string]any{"type": "string", "enum": anySlice(courierProviders)}, "description": "Couriers asked for customer history (empty = enabled_couriers)."},
		"courier_history_timeout_ms":      intP(100, 10000, "Timeout per courier history lookup."),
		"courier_history_cache_ttl_hours": intP(0, 720, "Cache courier history per phone for this long (0 = no cache)."),
		"address_brain_fallback":          map[string]any{"type": "boolean", "description": "Ask owletly-brain for the district when the local gazetteer does not recognise it."},

		"default_courier": map[string]any{"type": "string", "enum": anySlice(courierProviders), "description": "Courier for automatic bookings."},
		"enabled_couriers": map[string]any{"type": "array", "uniqueItems": true, "minItems": 1,
			"items": map[string]any{"type": "string", "enum": anySlice(courierProviders)}, "description": "Couriers merchants may book with."},
		"dispatch_on": map[string]any{"type": "string", "enum": []any{DispatchOnBooking, DispatchOnPickup},
			"description": "When the order becomes dispatched: at booking (default) or when the courier picks the parcel up (bookings stay cancellable)."},
		"default_parcel_weight_grams": intP(50, 50000, "Parcel weight sent to the courier."),
		"tracking_poll_minutes":       intP(5, 1440, "Poll the courier for parcel status this often (webhooks update sooner)."),
		"tracking_max_days":           intP(1, 90, "Stop polling a parcel after this many days."),
		"tracking_max_failures":       intP(1, 100, "Consecutive tracking failures before a parcel is flagged for manual follow-up."),
		"courier_return_status": map[string]any{"type": "string", "enum": []any{"refused", "returned"},
			"description": "Order status for a courier return without a reason (refused at the door is the usual COD case)."},

		"savings_return_cost_minor": intP(0, 10_000_000, "Average cost of one refused parcel (two-way delivery + handling) for the savings estimate, in minor units of the workspace currency (paisa for BDT, cents for AUD)."),

		"webhook_base_url": map[string]any{"type": "string", "pattern": "^https?://", "maxLength": 300,
			"description": "Public base URL of owletly-core for provider callbacks (/hooks/shield/...)."},
		"credentials": map[string]any{"type": "object", "additionalProperties": false, "description": "Provider credentials (write-only; masked in responses).",
			"properties": map[string]any{
				"steadfast": credObject(map[string]any{"api_key": secret("Steadfast Api-Key"), "secret_key": secret("Steadfast Secret-Key"),
					"webhook_token": secret("Bearer token Steadfast sends with webhooks"), "base_url": map[string]any{"type": "string", "pattern": "^https://"}}),
				"pathao": credObject(map[string]any{"client_id": secret("Pathao client id"), "client_secret": secret("Pathao client secret"),
					"username": secret("Pathao merchant login email"), "password": secret("Pathao merchant password"),
					"store_id": map[string]any{"type": "string", "maxLength": 40}, "webhook_secret": secret("Pathao webhook secret"),
					"base_url": map[string]any{"type": "string", "pattern": "^https://"}}),
				"redx": credObject(map[string]any{"access_token": secret("RedX API access token"), "pickup_store_id": map[string]any{"type": "string", "maxLength": 40},
					"webhook_token": secret("Token expected in the RedX callback URL"), "base_url": map[string]any{"type": "string", "pattern": "^https://"}}),
				"bkash": credObject(map[string]any{"app_key": secret("bKash app key"), "app_secret": secret("bKash app secret"),
					"username": secret("bKash username"), "password": secret("bKash password"), "base_url": map[string]any{"type": "string", "pattern": "^https://"}}),
				"nagad": credObject(map[string]any{"merchant_id": map[string]any{"type": "string", "maxLength": 40}, "merchant_number": map[string]any{"type": "string", "maxLength": 20},
					"merchant_private_key": secret("Merchant RSA private key (PEM or base64 PKCS#8)"), "pg_public_key": secret("Nagad PG public key (PEM or base64)"),
					"base_url": map[string]any{"type": "string", "pattern": "^https://"}}),
				"gateway": credObject(map[string]any{"base_url": map[string]any{"type": "string", "pattern": "^https?://"}, "api_key": secret("Gateway API key"),
					"webhook_secret": secret("HMAC secret for result webhooks"), "caller_id": map[string]any{"type": "string", "maxLength": 20}}),
			}},
	},
}

// Validate checks the rules JSON Schema cannot express (fraud-scoring §4).
func (s Settings) Validate() error {
	var fes []apperr.FieldError
	if s.LowThreshold >= s.HighThreshold {
		fes = append(fes, apperr.Field("low_threshold", "invalid", "low_threshold must be below high_threshold"))
	}
	if s.PriorRefusalRate <= 0 || s.PriorRefusalRate >= 1 {
		fes = append(fes, apperr.Field("prior_refusal_rate", "invalid", "must be strictly between 0 and 1"))
	}
	if s.PriorStrength <= 0 || s.HalfLifeDays <= 0 || s.NewCustomerEvidence <= 0 || s.AdvanceFeeRoundToMinor <= 0 {
		fes = append(fes, apperr.Field("settings", "invalid", "prior_strength, half_life_days, new_customer_evidence and advance_fee_round_to_minor must be > 0"))
	}
	if s.LoyalPoints > 0 {
		fes = append(fes, apperr.Field("loyal_points", "invalid", "must be ≤ 0"))
	}
	if s.MinMerchants < 2 {
		fes = append(fes, apperr.Field("min_merchants", "invalid", "must be ≥ 2 (privacy)"))
	}
	if s.DeviceReuseMinPhones < 2 {
		fes = append(fes, apperr.Field("device_reuse_min_phones", "invalid", "must be ≥ 2"))
	}
	if s.DeviceReuseWindowHours < 1 || time.Duration(s.DeviceReuseWindowHours)*time.Hour > contracts.DeviceKeyRetention {
		fes = append(fes, apperr.Field("device_reuse_window_hours", "invalid", "must be between 1 and 720 (the device code is kept 30 days)"))
	}
	if _, err := time.LoadLocation(s.Timezone); err != nil {
		fes = append(fes, apperr.Field("timezone", "invalid", "unknown time zone"))
	}
	if !contains(s.EnabledCouriers, s.DefaultCourier) {
		fes = append(fes, apperr.Field("default_courier", "invalid", "default_courier must be one of enabled_couriers"))
	}
	if len(fes) > 0 {
		return apperr.Invalid("invalid shield settings", fes...)
	}
	return nil
}

// Location returns the tenant time zone (Asia/Dhaka on error).
func (s Settings) Location() *time.Location {
	if loc, err := time.LoadLocation(s.Timezone); err == nil {
		return loc
	}
	loc, _ := time.LoadLocation("Asia/Dhaka")
	if loc == nil {
		return time.FixedZone("Asia/Dhaka", 6*3600)
	}
	return loc
}

// HistoryProviders are the couriers asked for customer history.
func (s Settings) HistoryProviders() []string {
	if len(s.CourierHistoryProviders) > 0 {
		return s.CourierHistoryProviders
	}
	return s.EnabledCouriers
}

// Hash fingerprints the scoring-relevant settings (credentials excluded) for
// the assessment snapshot; the platform does not expose the settings row
// version to modules (platform request).
func (s Settings) Hash() string {
	c := s
	c.Credentials = nil
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// settings loads and validates the effective settings for a tenant.
func (s *service) settings(ctx context.Context, tenantID uuid.UUID) (Settings, error) {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		return Settings{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Settings{}, apperr.Unprocessable("invalid_settings", fmt.Sprintf("shield settings are invalid for this workspace: %v", apperr.From(err).Fields))
	}
	cfg.Timezone = strings.TrimSpace(cfg.Timezone)
	cfg.WebhookBaseURL = webhookBase(cfg.WebhookBaseURL, s.d.Config)
	return cfg, nil
}

// devWebhookBaseURL is webhook_base_url's default: owletly-core on a developer's machine.
const devWebhookBaseURL = "http://localhost:8080"

// webhookBase is the origin shield's callback and shopper URLs start with (the advance page, its payment callbacks,
// the voice gateway's result webhook): the setting, except that a prod server left at the development default uses
// owletly-core's public API origin (config.APIBaseURL, https://api.<domain>; BUG-1511). Otherwise every result
// webhook and every advance link of a fresh install would point at localhost inside the caller's own container.
func webhookBase(setting string, c config.Config) string {
	if strings.TrimRight(strings.TrimSpace(setting), "/") == devWebhookBaseURL && c.Env == config.EnvProd {
		if u := strings.TrimRight(c.APIBaseURL(), "/"); u != "" {
			return u
		}
	}
	return setting
}

// maskedCredentials renders configured credentials with secrets masked.
func maskedCredentials(c Credentials) map[string]map[string]string {
	out := map[string]map[string]string{}
	for p, kv := range c {
		m := map[string]string{}
		for k, v := range kv {
			switch k {
			case "base_url", "store_id", "pickup_store_id", "merchant_id", "merchant_number", "caller_id":
				m[k] = v
			default:
				m[k] = maskSecret(v)
			}
		}
		out[p] = m
	}
	return out
}

// maskSecret hides a secret. Only a long secret (≥ 16 characters) keeps its last 4 as a hint, so at
// most a quarter of it is ever shown; shorter ones (passwords, short tokens) are fully masked.
func maskSecret(v string) string {
	r := []rune(v)
	if len(r) < 16 {
		return strings.Repeat("•", 8)
	}
	return strings.Repeat("•", 8) + string(r[len(r)-4:])
}
