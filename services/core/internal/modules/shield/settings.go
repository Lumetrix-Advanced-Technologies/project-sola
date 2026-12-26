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
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/settings"
)

// Settings are the shield module settings. The SRS-2 keys and defaults are
// binding (kb/architecture/fraud-scoring.md §4); the rest are operational
// tunables (contract §4 rule 4: nothing an operator may need to tune is a
// constant). Cross-field rules JSON Schema cannot express are checked by
// Validate.
type Settings struct {
	// --- SRS-2 base rate and evidence (fraud-scoring §3, §4)
	PriorRefusalRate     float64 `json:"prior_refusal_rate" xmin:"0" xmax:"1" default:"0.18" doc:"SRS-2 μ0: market prior refusal rate for customers without evidence (0 < μ0 < 1)."`
	PriorStrength        float64 `json:"prior_strength" max:"1000" xmin:"0" default:"6" doc:"SRS-2 k: pseudo-observations behind the prior (base rate and confidence)."`
	LocalWeight          float64 `json:"local_weight" min:"1" max:"10" default:"1.5" doc:"Weight of the merchant's own delivered/refused orders (≥ 1)."`
	HalfLifeDays         float64 `json:"half_life_days" max:"3650" xmin:"0" default:"180" doc:"Network evidence half-life (days)."`
	NetworkMaxAgeDays    int     `json:"network_max_age_days" min:"30" max:"3650" default:"730" doc:"Network outcomes older than this are ignored and purged."`
	MinMerchants         int     `json:"min_merchants" min:"2" max:"100" default:"2" doc:"k-threshold: other merchants' data counts only from ≥ this many distinct other merchants (privacy)."`
	NetworkParticipation bool    `json:"network_participation" default:"true" doc:"Give-to-get: contribute outcomes to and receive signals from the Owletly network."`
	// NetworkShareWooCommerce: the merchant shows the Owletly network notice on its own WooCommerce shop, so that
	// shop's orders may reach the network (P2v; every other platform channel stays merchant-local, D-746).
	NetworkShareWooCommerce bool `json:"network_share_woocommerce" default:"false" doc:"Your own WooCommerce shop shows the Owletly fraud-check notice to buyers (the snippet of GET /v1/shield/network-notice, in its current version), so its cash-on-delivery outcomes may be shared with the network. Orders from Shopify, Daraz, Amazon, the Meta catalog, Whop, Google and other platforms are never shared (their terms); they count in your own history only."`
	// NetworkNoticeVersion is the shopper fraud-check notice version recorded as current (D-1686; global only): an
	// order reaches the network only when its shopper was shown this version ("" = none recorded: nothing is shared).
	NetworkNoticeVersion string `json:"network_notice_version" max:"32" pattern:"^([0-9a-z][0-9a-z.-]{0,31})?$" global:"true" default:"" doc:"The shopper fraud-check notice version recorded as current (kb/legal/drafts/shopper-page-footer.md §3, D-1686): an order reaches the network only when its shopper was shown this version on Owletly's pages (or on a WooCommerce shop with network_share_woocommerce). Empty = no notice recorded: nothing is shared. Set by Owletly's team to the version the shopper pages show (GET /v1/shield/network-notice: shown_version) once that text is approved."`
	// --- adjustments
	BlacklistPointsPerReport    int     `json:"blacklist_points_per_report" min:"0" max:"100" default:"20" doc:"BLACKLISTED points per verified reporting merchant."`
	BlacklistPointsCap          int     `json:"blacklist_points_cap" min:"0" max:"100" default:"40" doc:"BLACKLISTED cap."`
	BlacklistHardRuleReports    int     `json:"blacklist_hard_rule_reports" min:"1" max:"100" default:"2" doc:"Reports from this many merchants force advance fee."`
	BlacklistEvidenceWindowDays int     `json:"blacklist_evidence_window_days" min:"1" max:"3650" default:"90" doc:"A report is verified when its cited refusal happened within this many days."`
	BlacklistReportTTLDays      int     `json:"blacklist_report_ttl_days" min:"1" max:"3650" default:"365" doc:"Reports expire after this many days."`
	VelocityWindowHours         int     `json:"velocity_window_hours" min:"1" max:"720" default:"24" doc:"Velocity window (hours)."`
	VelocityFreeOrders          int     `json:"velocity_free_orders" min:"0" max:"1000" default:"2" doc:"Orders in the window that add no points."`
	VelocityPointsPerOrder      int     `json:"velocity_points_per_order" min:"0" max:"100" default:"8" doc:"VELOCITY points per order beyond the free ones."`
	VelocityPointsCap           int     `json:"velocity_points_cap" min:"0" max:"100" default:"24" doc:"VELOCITY cap."`
	HighValueThresholdMinor     int64   `json:"high_value_threshold_minor" min:"0" max:"10000000000" default:"500000" doc:"HIGH_VALUE_NEW applies to new customers when the amount due exceeds this (paisa). 500000 = ৳5,000."`
	HighValueNewPoints          int     `json:"high_value_new_points" min:"0" max:"100" default:"10" doc:"HIGH_VALUE_NEW points."`
	PoorAddressThreshold        float64 `json:"poor_address_threshold" min:"0" max:"1" default:"0.5" doc:"POOR_ADDRESS applies when address quality q is below this."`
	PoorAddressPoints           int     `json:"poor_address_points" min:"0" max:"100" default:"8" doc:"POOR_ADDRESS points."`
	LoyalMinDelivered           int     `json:"loyal_min_delivered" min:"1" max:"1000" default:"3" doc:"LOYAL_CUSTOMER needs this many delivered orders with you and no refusals."`
	LoyalPoints                 int     `json:"loyal_points" min:"-100" max:"0" default:"-10" doc:"LOYAL_CUSTOMER points (≤ 0)."`
	NewCustomerEvidence         float64 `json:"new_customer_evidence" max:"1000" xmin:"0" default:"1" doc:"A customer is new while D + R is below this."`
	// --- DEVICE_REUSE (srs-2.1, beta D6, fraud-scoring §3.8; scored only where shield.device_reuse is on)
	DeviceReuseWindowHours    int `json:"device_reuse_window_hours" min:"1" max:"720" default:"168" doc:"DEVICE_REUSE (shield.device_reuse on): the window, in hours, in which the order's device is looked up across other phone numbers. At most 720 (the device code is kept 30 days)."`
	DeviceReuseMinPhones      int `json:"device_reuse_min_phones" min:"2" max:"100" default:"2" doc:"DEVICE_REUSE applies when the order's device placed orders with at least this many other phone numbers in the window (k-threshold; ≥ 2)."`
	DeviceReusePointsPerPhone int `json:"device_reuse_points_per_phone" min:"0" max:"100" default:"5" doc:"DEVICE_REUSE points for the first qualifying phone number and each one beyond it."`
	DeviceReusePointsCap      int `json:"device_reuse_points_cap" min:"0" max:"100" default:"15" doc:"DEVICE_REUSE cap."`
	// --- calibration (fraud-scoring §9)
	CalibrationWindowDays int `json:"calibration_window_days" min:"7" max:"730" default:"90" doc:"Calibration snapshots label the cash-on-delivery orders that finished in this many trailing days."`
	CalibrationMinLabels  int `json:"calibration_min_labels" min:"1" max:"1000000" default:"400" doc:"Labelled orders a calibration snapshot needs before it is ready: the evidence a change of the scoring weights needs (fraud-scoring §9)."`
	// --- decision
	LowThreshold      int    `json:"low_threshold" min:"1" max:"99" default:"30" doc:"Scores below this are auto-approved."`
	HighThreshold     int    `json:"high_threshold" min:"2" max:"100" default:"70" doc:"Scores at or above this require an advance fee (must be > low_threshold)."`
	NewCustomerPolicy string `json:"new_customer_policy" enum:"auto,voice,advance" default:"auto" doc:"Minimum treatment for new customers (a floor; never lowers a decision)."`
	// --- advance fee (fraud-scoring §10–11)
	AdvanceFeeMode             string   `json:"advance_fee_mode" enum:"delivery_charge,percent" default:"delivery_charge" doc:"delivery_charge: collect the delivery charge; percent: a share of the order total."`
	DefaultDeliveryChargeMinor int64    `json:"default_delivery_charge_minor" min:"0" max:"10000000" default:"12000" doc:"Advance when the order has no delivery charge (paisa). 12000 = ৳120."`
	AdvanceFeePercent          int64    `json:"advance_fee_percent" min:"1" max:"100" default:"10" doc:"Percent of the order total (percent mode)."`
	AdvanceFeeRoundToMinor     int64    `json:"advance_fee_round_to_minor" min:"1" max:"10000000" default:"1000" doc:"Round the fee UP to a multiple of this (paisa). 1000 = ৳10."`
	AdvanceFeeCapMinor         int64    `json:"advance_fee_cap_minor" min:"0" max:"1000000000" default:"0" doc:"Maximum advance fee (paisa); 0 = no cap besides the order total."`
	AdvanceFeeTTLHours         int      `json:"advance_fee_ttl_hours" min:"1" max:"720" default:"24" doc:"Hours the customer has to pay the advance."`
	AdvanceFeeReminderHours    int      `json:"advance_fee_reminder_hours" min:"0" max:"720" default:"6" doc:"Send one reminder this many hours after the request (0 = none)."`
	AdvanceFeeExpiredAction    string   `json:"advance_fee_expired_action" enum:"manual_review,cancel" default:"manual_review" doc:"When the advance is not paid in time: manual_review (default, D-046) or cancel (merchant opt-in)."`
	DispatchSLAHours           int      `json:"dispatch_sla_hours" min:"1" max:"720" default:"48" doc:"Advance-paid orders must be dispatched within this many hours (alert)."`
	WalletProvider             string   `json:"wallet_provider" default:"bkash" doc:"DEPRECATED (wallet kind): only advance fees requested before the move to online payments (2026-12-02) still use it. New advance fees are collected through online payments with the providers enabled under Payments (Bangladesh: bKash)."`
	WalletProvidersOffered     []string `json:"wallet_providers_offered" min:"1" unique:"true" default:"bkash" doc:"DEPRECATED (wallet kind): wallets offered on the payment page of advance fees requested before 2026-12-02. New advance fees offer the online payment providers enabled under Payments."`
	AdvanceMessage             string   `json:"advance_message" max:"500" default:"" doc:"Custom text of the advance-fee message ({amount} and {order} are replaced). Empty = neutral default."`
	SendAdvanceLink            bool     `json:"send_advance_link" default:"true" doc:"Send the advance-fee payment link to the customer through owlKEEPER (contracts.Messenger). Turn off if another flow sends it."`
	// CollectPrepayment is off by default: payments owns online prepayment (pay-first checkout, ADR-0021); the legacy
	// wallet path is opt-in.
	CollectPrepayment bool `json:"collect_prepayment" default:"false" doc:"LEGACY wallet prepayment (off by default since online payments, ADR-0021, collect prepayments before the order is confirmed): when the customer chose to pay by wallet (the order's payment_method is prepaid) and money is still due, request the full amount through the advance-fee flow before the order can ship, whatever the risk score. Turn on together with checkout's legacy_wallet_methods. Off: such orders are scored like COD and the courier collects what is due. An order confirmed already fully paid is approved as PREPAID either way."`
	// --- advance-fee rules (kb/legal/bangladesh-payments-and-bkash.md §5; country-locked: bounds apply to BD
	// workspaces only, see compliance.go). Added 2026-12-02. Defaults (legal research §5, verified_by_advisor: false):
	// A7 refund within 3 days (Bangladesh Bank PSD Circular 10/2023 as reported; ≤ 10 by DCOG ৩.৫.১), A8 72 h after
	// force majeure (৩.৪.৪), A10 bKash refund window 60 days, A3 10 % cap for goods not ready to ship (৩.২.১০).
	AdvanceRefundOnCancel          bool   `json:"advance_refund_on_cancel" default:"true" doc:"Refund a paid advance automatically, in full and to the original payment, when its order is cancelled (Bangladesh: Digital Commerce Operation Guidelines 2021 ৩.৫.১ require the refund; off = refund it by hand before advance_refund_due_days)."`
	AdvanceRefundDueDays           int    `json:"advance_refund_due_days" min:"1" max:"30" default:"3" doc:"Days within which an advance owed back to the shopper must be refunded (cancelled order, late or duplicate payment). Bangladesh: 1–10 (DCOG ৩.৫.১), default 3 (Bangladesh Bank PSD Circular 10/2023 as reported; not verified by an adviser)."`
	AdvanceRefundForceMajeureHours int    `json:"advance_refund_force_majeure_hours" min:"1" max:"240" default:"72" doc:"Hours within which the advance is refunded when the order is cancelled for force majeure or out of stock. Bangladesh: at most 72 (DCOG ৩.৪.৪)."`
	AdvanceRefundWindowDays        int    `json:"advance_refund_window_days" min:"1" max:"365" default:"60" doc:"bKash refunds a payment only within this many days of it (bKash refund documentation: 60). Older advances are refunded outside Owletly (runbook)."`
	AdvanceFeeGoodsReadyToShip     bool   `json:"advance_fee_goods_ready_to_ship" default:"true" doc:"The goods you sell are in Bangladesh and ready to hand to a courier within 48 hours. Off: advances are capped at advance_fee_cap_percent_not_ready % of the goods value (DCOG ৩.২.১০) and checkout no longer offers paying in full online first. An order with a pre-order line is always capped and never paid first."`
	AdvanceFeeCapPercentNotReady   int64  `json:"advance_fee_cap_percent_not_ready" min:"0" max:"100" default:"10" doc:"Maximum advance, in % of the goods value, for goods not ready to ship (advance_fee_goods_ready_to_ship off, or a pre-order line). Bangladesh: at most 10 (DCOG ৩.২.১০)."`
	MerchantIdentityType           string `json:"merchant_identity_type" enum:",trade_licence,tin,bin,vat_enlistment,ubid,dbid,pra" default:"" doc:"Kind of the business identity number shown to shoppers on the advance-fee page (Bangladesh: DCOG ৩.১.১২ requires one)."`
	MerchantIdentityNumber         string `json:"merchant_identity_number" max:"40" default:"" doc:"The business identity number shown to shoppers (trade licence, TIN, BIN, UBID, DBID or PRA)."`
	ComplaintContact               string `json:"complaint_contact" max:"120" default:"" doc:"Where shoppers complain (phone or e-mail), shown on the advance-fee page; complaints are answered within 72 hours (DCOG ৩.৪.১–৩.৪.২)."`
	// --- voice confirmation (fraud-scoring §10)
	VoiceMaxAttempts          int        `json:"voice_max_attempts" min:"1" max:"10" default:"3" doc:"Call attempts before voice_exhausted_action."`
	VoiceRetryIntervalMinutes int        `json:"voice_retry_interval_minutes" min:"5" max:"1440" default:"30" doc:"Minutes between call attempts."`
	VoiceQuietHours           QuietHours `json:"voice_quiet_hours" doc:"No calls between start and end (tenant local time); calls are deferred to the window end."`
	VoiceExhaustedAction      string     `json:"voice_exhausted_action" enum:"advance_fee,manual_review,cancel" default:"advance_fee" doc:"After the last inconclusive call: advance_fee (default), manual_review or cancel (merchant opt-in)."`
	VoiceLanguage             string     `json:"voice_language" enum:"bn,en" default:"bn" doc:"Language of the voice script."`
	VoiceResultPollSeconds    int        `json:"voice_result_poll_seconds" min:"10" max:"3600" default:"90" doc:"Ask the telephony gateway for the result this long after placing a call (fallback when no webhook arrives)."`
	VoiceResultMaxPolls       int        `json:"voice_result_max_polls" min:"1" max:"50" default:"5" doc:"Result polls per call before it is treated as failed."`
	VoiceMaxDurationSeconds   int        `json:"voice_max_duration_seconds" min:"30" max:"900" default:"120" doc:"Maximum call length."`
	TelephonyProvider         string     `json:"telephony_provider" default:"gateway" doc:"Telephony adapter."`
	MerchantName              string     `json:"merchant_name" max:"80" default:"" doc:"Name spoken in the call disclosure and used in messages (empty = 'your shop'); the advance-fee page and its seller disclosure show the workspace's name when empty (the business owner is the seller, D-587)."`
	Timezone                  string     `json:"timezone" min:"1" max:"64" default:"Asia/Dhaka" doc:"IANA time zone for quiet hours (default Asia/Dhaka)."`
	// --- courier telemetry (fraud-scoring §3.2)
	CourierHistoryProviders     []string `json:"courier_history_providers" unique:"true" default:"" doc:"Couriers asked for customer history (empty = enabled_couriers)."`
	CourierHistoryTimeoutMS     int      `json:"courier_history_timeout_ms" min:"100" max:"10000" default:"2500" doc:"Timeout per courier history lookup."`
	CourierHistoryCacheTTLHours int      `json:"courier_history_cache_ttl_hours" min:"0" max:"720" default:"24" doc:"Cache courier history per phone for this long (0 = no cache)."`
	AddressBrainFallback        bool     `json:"address_brain_fallback" default:"true" doc:"Ask owletly-brain for the district when the local gazetteer does not recognise it."`
	// --- dispatch
	DefaultCourier           string   `json:"default_courier" default:"steadfast" doc:"Courier for automatic bookings."`
	EnabledCouriers          []string `json:"enabled_couriers" min:"1" unique:"true" default:"steadfast,pathao,redx" doc:"Couriers merchants may book with."`
	DispatchOn               string   `json:"dispatch_on" enum:"booking,pickup" default:"booking" doc:"When the order becomes dispatched: at booking (default) or when the courier picks the parcel up (bookings stay cancellable)."`
	DefaultParcelWeightGrams int      `json:"default_parcel_weight_grams" min:"50" max:"50000" default:"500" doc:"Parcel weight sent to the courier."`
	TrackingPollMinutes      int      `json:"tracking_poll_minutes" min:"5" max:"1440" default:"60" doc:"Poll the courier for parcel status this often (webhooks update sooner)."`
	TrackingMaxDays          int      `json:"tracking_max_days" min:"1" max:"90" default:"14" doc:"Stop polling a parcel after this many days."`
	TrackingMaxFailures      int      `json:"tracking_max_failures" min:"1" max:"100" default:"6" doc:"Consecutive tracking failures before a parcel is flagged for manual follow-up."`
	CourierReturnStatus      string   `json:"courier_return_status" enum:"refused,returned" default:"refused" doc:"Order status for a courier return without a reason (refused at the door is the usual COD case)."`
	// --- reporting
	SavingsReturnCostMinor int64 `json:"savings_return_cost_minor" min:"0" max:"10000000" default:"15000" doc:"Average cost of one refused parcel (two-way delivery + handling) for the savings estimate, in minor units of the workspace currency (paisa for BDT, cents for AUD)."`
	// --- webhooks & credentials
	WebhookBaseURL string      `json:"webhook_base_url" max:"300" pattern:"^https?://" doc:"Public base URL of owletly-core for provider callbacks (/hooks/shield/...)."`
	Credentials    Credentials `json:"credentials"`
}

// QuietHours is a local-time window during which no call is placed.
type QuietHours struct {
	Start string `json:"start" pattern:"^([01][0-9]|2[0-3]):[0-5][0-9]$" required:"true" default:"21:00"` // "21:00"
	End   string `json:"end" pattern:"^([01][0-9]|2[0-3]):[0-5][0-9]$" required:"true" default:"09:00"`   // "09:00"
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

// AdvanceMode is one of the enumerations below.
type AdvanceMode = string

// Enumerations.
const (
	PolicyAuto    = "auto"
	PolicyVoice   = "voice"
	PolicyAdvance = "advance"

	FeeModeDeliveryCharge AdvanceMode = "delivery_charge"
	FeeModePercent        AdvanceMode = "percent"
	FeeModeManual         AdvanceMode = "manual" // override with an explicit amount
	// FeeModePrepayment: the whole amount due of an order the customer chose to pay by wallet (collect_prepayment).
	FeeModePrepayment AdvanceMode = "prepayment"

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

func secret(desc string) map[string]any {
	return map[string]any{"type": "string", "maxLength": 8192, "writeOnly": true, "format": "password", "description": desc}
}

func credObject(props map[string]any) map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "properties": props}
}

// settingsSpec is the manifest's settings: Settings, with the providers the code knows, the dev webhook base and the
// providers' credentials (a map per provider, every secret write-only).
func settingsSpec() module.SettingsSpec {
	enum := func(ss []string) map[string]any { return map[string]any{"enum": anySlice(ss)} }
	return module.SettingsOf[Settings](
		settings.Merge("wallet_provider", enum(walletProviders)), settings.Merge("wallet_providers_offered[]", enum(walletProviders)),
		settings.Merge("telephony_provider", enum(telephonyProviders)),
		settings.Merge("courier_history_providers[]", enum(courierProviders)), settings.Merge("default_courier", enum(courierProviders)),
		settings.Merge("enabled_couriers[]", enum(courierProviders)),
		settings.Default("webhook_base_url", devWebhookBaseURL),
		settings.Node("credentials", map[string]any{"type": "object", "additionalProperties": false, "description": "Provider credentials (write-only; masked in responses).",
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
			}}),
		settings.Default("credentials", map[string]any{}))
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
