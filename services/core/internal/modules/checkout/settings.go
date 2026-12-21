package checkout

import (
	"context"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// Payment methods of the payment_methods setting (the countrypack checkout methods).
// "cod" is cash on delivery. "bkash" and "card" are paid online, now, through owletly payments (the merchant's own
// bKash merchant account, Stripe connected account; ADR-0021) when the tenant's country pack offers them and a
// payments provider serving them is ready: the page shows them as "online:<provider>". Without a ready provider
// "bkash" can still be the LEGACY "pay in advance" choice collected by shield's advance-fee flow
// (legacy_wallet_methods; enable it together with shield's collect_prepayment). "nagad" is not a checkout method
// any more (founders, 2026-12-07: "Nagad only for our subscriptions"; it was one from 2026-12-02): the constant stays
// for labels of payments made before.
const (
	PayCOD   = "cod"
	PayBkash = "bkash"
	PayNagad = "nagad"
	PayCard  = "card"
)

// PayOnlinePrefix starts an online payment choice on the page and in the submit body: "online:bkash".
const PayOnlinePrefix = "online:"

// AllPaymentMethods is the closed set of the payment_methods setting.
var AllPaymentMethods = []string{PayCOD, PayBkash, PayCard}

// walletMethods are the legacy advance-fee wallets (shield's advance flow).
var walletMethods = []string{PayBkash}

// IsAdvanceMethod reports whether m is a legacy advance (wallet) method.
func IsAdvanceMethod(m string) bool { return m == PayBkash }

// OnlineProvider returns the payments provider of an online choice ("online:bkash" → "bkash", true).
func OnlineProvider(m string) (string, bool) {
	p, ok := strings.CutPrefix(m, PayOnlinePrefix)
	return p, ok && p != ""
}

// Settings are the checkout module settings (manifest schema below; ops edits them globally or per
// tenant). Every runtime-tunable behaviour lives here, nothing is hard-coded in the service.
type Settings struct {
	LinkTTLHours           int      `json:"link_ttl_hours"`
	OrderStatusTTLHours    int      `json:"order_status_ttl_hours"`
	AdvanceFeeLinkTTLHours int      `json:"advance_fee_link_ttl_hours"`
	MaxLinkTTLHours        int      `json:"max_link_ttl_hours"`
	AllowQtyEdit           bool     `json:"allow_qty_edit"`
	MaxQtyPerLine          int      `json:"max_qty_per_line"`
	MaxCartLines           int      `json:"max_cart_lines"`
	PaymentMethods         []string `json:"payment_methods"`
	RequireAddressArea     bool     `json:"require_address_area"`
	PublicBaseURL          string   `json:"public_base_url"`
	LinkPathPrefix         string   `json:"link_path_prefix"`
	MerchantName           string   `json:"merchant_name"`
	LogoColor              string   `json:"logo_color"`
	// ShowPoweredBy shows the small "Powered by owletly" line at the foot of shopper pages (D-587: default on, the
	// merchant may turn it off; Owletly never appears to shoppers as the seller).
	ShowPoweredBy         bool `json:"show_powered_by"`
	SubmitAttemptsPerHour int  `json:"submit_attempts_per_hour"`
	QuoteRequestsPerHour  int  `json:"quote_requests_per_hour"`
	StatusPollSeconds     int  `json:"status_poll_seconds"`
	PurgeAfterDays        int  `json:"purge_after_days"`
	// LegacyWalletMethods offers bkash / nagad as "pay in advance" choices collected by shield's advance-fee flow
	// (order created as prepaid, shield's collect_prepayment requests the money) where no online provider serves
	// the method. Off by default since online payments (ADR-0021) took over prepayment.
	LegacyWalletMethods bool `json:"legacy_wallet_methods"`
	// OnlineHoldGraceMinutes is added to the payment attempt's lifetime (payments' attempt_ttl_minutes) for the
	// stock reservation of a pay-first order, so a capture at the last second still finds the stock held.
	OnlineHoldGraceMinutes int `json:"online_hold_grace_minutes"`
}

// TTL returns the default lifetime for a link purpose, before the caller's override and the cap.
func (s Settings) defaultTTL(purpose string) time.Duration {
	h := s.LinkTTLHours
	switch purpose {
	case PurposeOrderStatus:
		h = s.OrderStatusTTLHours
	case PurposeAdvanceFee:
		h = s.AdvanceFeeLinkTTLHours
	}
	return time.Duration(h) * time.Hour
}

// ttlFor applies the caller's TTL (0 = purpose default) and the max_link_ttl_hours cap.
func (s Settings) ttlFor(purpose string, requested time.Duration) time.Duration {
	ttl := requested
	if ttl <= 0 {
		ttl = s.defaultTTL(purpose)
	}
	if limit := time.Duration(s.MaxLinkTTLHours) * time.Hour; limit > 0 && ttl > limit {
		ttl = limit
	}
	return ttl
}

// Allows reports whether the page may offer payment method m.
func (s Settings) allows(m string) bool { return slices.Contains(s.PaymentMethods, m) }

// defaultMethod is the pre-selected payment method: cod when enabled, else the first enabled one.
func (s Settings) defaultMethod() string {
	if s.allows(PayCOD) || len(s.PaymentMethods) == 0 {
		return PayCOD
	}
	return s.PaymentMethods[0]
}

// pathPrefix returns the normalised link path ("/o").
func (s Settings) pathPrefix() string {
	p := "/" + strings.Trim(strings.TrimSpace(s.LinkPathPrefix), "/")
	if p == "/" {
		return ""
	}
	return p
}

func settingsDefaults() map[string]any {
	return map[string]any{
		"link_ttl_hours":             72,
		"order_status_ttl_hours":     720,
		"advance_fee_link_ttl_hours": 24,
		"max_link_ttl_hours":         2160,
		"allow_qty_edit":             true,
		"max_qty_per_line":           10,
		"max_cart_lines":             30,
		"payment_methods":            []any{PayCOD, PayBkash, PayCard},
		"require_address_area":       false,
		"public_base_url":            "",
		"link_path_prefix":           "/o",
		"merchant_name":              "",
		"logo_color":                 "", // none: shopper pages stay neutral ink on mist, never owl teal (brand §9, D-587)
		"show_powered_by":            true,
		"submit_attempts_per_hour":   20,
		"quote_requests_per_hour":    120,
		"status_poll_seconds":        5,
		"purge_after_days":           90,
		"legacy_wallet_methods":      false,
		"online_hold_grace_minutes":  15,
	}
}

func intProp(min, max int, desc string) map[string]any {
	return map[string]any{"type": "integer", "minimum": min, "maximum": max, "description": desc}
}

var settingsSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"properties": map[string]any{
		"link_ttl_hours": intProp(1, 8760,
			"How long a checkout link stays valid when the issuer does not ask for a specific lifetime (live stock-lock links always use the lock's lifetime). Default 72 h."),
		"order_status_ttl_hours": intProp(1, 8760,
			"Lifetime of the order-status (tracking) link handed to the customer after checkout. Default 30 days."),
		"advance_fee_link_ttl_hours": intProp(1, 8760,
			"Lifetime of an advance-fee payment link when owlERP Shield does not pass one. Default 24 h."),
		"max_link_ttl_hours": intProp(1, 8760,
			"Hard cap on any link lifetime, whatever the issuer asks for. Default 90 days."),
		"allow_qty_edit": map[string]any{"type": "boolean",
			"description": "Let the customer change quantities (and remove lines) on the checkout page. Off: the cart is fixed."},
		"max_qty_per_line": intProp(1, 1000,
			"Highest quantity a customer can enter for one line (a cart that already holds more keeps its own quantity as the limit)."),
		"max_cart_lines": intProp(1, 100, "Most distinct products on one link."),
		"payment_methods": map[string]any{"type": "array", "minItems": 1, "uniqueItems": true,
			"items":       map[string]any{"type": "string", "enum": []any{PayCOD, PayBkash, PayCard}},
			"description": "Payment choices the store allows, filtered by the workspace's country pack (Bangladesh: cash on delivery and bKash; elsewhere: card). cod = cash on delivery; bkash / card = pay online now through Owletly payments (the store's own bKash merchant account, Stripe account) once that provider is set up under Payments; without a ready provider, bkash = pay in advance through the owlERP Shield advance-fee flow, only with legacy_wallet_methods."},
		"require_address_area": map[string]any{"type": "boolean",
			"description": "Make the area / thana field mandatory (couriers deliver better with it)."},
		"public_base_url": map[string]any{"type": "string", "maxLength": 300, "pattern": "^(https?://[^\\s/]+/?)?$",
			"description": "Origin of the public checkout app used in links, e.g. https://pay.owletly.com or the shop's own domain. Empty = the platform default (OWLETLY_PUBLIC_BASE_URL)."},
		"link_path_prefix": map[string]any{"type": "string", "maxLength": 40, "pattern": "^(/[A-Za-z0-9_-]+)?$",
			"description": "Path the checkout app serves links under; the link is <base>/<prefix>/<token>. Default /o."},
		"merchant_name": map[string]any{"type": "string", "maxLength": 120,
			"description": "Store name shown at the top of the checkout page (the seller). Empty = the workspace's name: the business owner is always presented as the seller (D-587)."},
		"logo_color": map[string]any{"type": "string", "pattern": "^(#[0-9A-Fa-f]{6})?$",
			"description": "The shop's brand colour (hex) for the store avatar, buttons and accents of its checkout pages. Empty (default) = neutral ink on mist: shopper pages never wear Owletly's colours (D-587)."},
		"show_powered_by": map[string]any{"type": "boolean",
			"description": "Show a small \"Powered by Owletly\" line at the foot of your checkout pages. Your shop is always the seller. Only a paid plan can turn it off (founders, B-08); on the free plan, a trial or the alpha it is always shown."},
		"submit_attempts_per_hour": intProp(1, 1000,
			"Most submit attempts per link and client IP per hour (stops form-stuffing bots; honest retries stay far below it; another holder of the link cannot use up the customer's budget)."),
		"quote_requests_per_hour": intProp(1, 10000,
			"Most live price-preview requests per link and client IP per hour."),
		"status_poll_seconds": intProp(2, 300,
			"How often the order-status page should re-poll while shield is still deciding (returned as poll_after_seconds)."),
		"purge_after_days": intProp(0, 3650,
			"Delete unused expired/revoked links this many days after they died (links that produced a submission are kept as a dispute record). 0 = never."),
		"legacy_wallet_methods": map[string]any{"type": "boolean",
			"description": "Also offer bKash as a 'pay in advance' choice collected by the owlERP Shield advance-fee flow where online payments do not serve it (turn on together with shield's collect_prepayment). Off: online payments only."},
		"online_hold_grace_minutes": intProp(0, 1440,
			"Minutes added to the online payment's lifetime for the stock held while the customer pays (pay-first checkout)."),
	},
}

// settings loads the effective settings for a tenant (defaults ⊕ global ⊕ tenant).
func (s *service) settings(ctx context.Context, tenantID uuid.UUID) (Settings, error) {
	var cfg Settings
	if err := s.d.Settings.Decode(ctx, tenantID, ModuleID, &cfg); err != nil {
		return Settings{}, err
	}
	return cfg, nil
}

// merchantSettingKeys are the checkout settings a workspace changes itself (PUT /v1/checkout/settings, permission
// checkout.settings.manage). D-587: the "Powered by owletly" line is a merchant setting, on by default, that the
// merchant can turn off. Every other key stays operator-only (ops settings).
var merchantSettingKeys = []string{"show_powered_by"}

// UpdateMerchantSettings writes the workspace layer of the merchant-owned checkout settings (validated against the
// module schema by the settings store) and audits the change. Values must be set explicitly: a boolean for
// show_powered_by (null is refused, so the stored choice is always visible in the layer).
func (s *service) UpdateMerchantSettings(ctx context.Context, tenantID uuid.UUID, patch map[string]any) (Settings, error) {
	if len(patch) == 0 {
		return Settings{}, apperr.Invalid("empty update", apperr.Field("body", "required", "send at least one setting"))
	}
	keys := make([]string, 0, len(patch))
	for k, v := range patch {
		if !slices.Contains(merchantSettingKeys, k) {
			return Settings{}, apperr.Forbidden("setting_operator_only", k+" can only be changed by the Owletly team")
		}
		if _, ok := v.(bool); !ok {
			return Settings{}, apperr.Invalid("invalid checkout settings", apperr.Field(k, "invalid", "must be true or false"))
		}
		keys = append(keys, k)
	}
	// B-08 (founders, 2026-12-07): only a paid plan may hide "Powered by Owletly"; on the free plan, a trial or the
	// alpha plan it is always shown
	if off, _ := patch["show_powered_by"].(bool); !off {
		if paid, plan := s.paidPlan(ctx, tenantID); !paid {
			return Settings{}, apperr.Forbidden("paid_plan_required", "hiding \"Powered by Owletly\" needs a paid Owletly plan").
				WithMeta("setting", "show_powered_by").WithMeta("plan", plan)
		}
	}
	sort.Strings(keys)
	before, err := s.settings(ctx, tenantID)
	if err != nil {
		return Settings{}, err
	}
	layer, err := s.d.Settings.Get(ctx, &tenantID, ModuleID)
	if err != nil {
		return Settings{}, err
	}
	next := make(map[string]any, len(layer)+len(patch))
	for k, v := range layer {
		next[k] = v
	}
	for k, v := range patch {
		next[k] = v
	}
	actor := audit.ActorFrom(ctx)
	if _, err := s.d.Settings.Set(ctx, &tenantID, ModuleID, next, actor.String()); err != nil {
		return Settings{}, err
	}
	after, err := s.settings(ctx, tenantID)
	if err != nil {
		return Settings{}, err
	}
	tid := tenantID
	if err := s.d.Audit.RecordStandalone(ctx, audit.Entry{TenantID: &tid, Actor: actor, Action: "checkout.settings.updated",
		Resource: "checkout.settings", ResourceID: tenantID.String(),
		Before: map[string]any{"keys": keys, "show_powered_by": before.ShowPoweredBy},
		After:  map[string]any{"keys": keys, "show_powered_by": after.ShowPoweredBy}, At: s.now()}); err != nil {
		return Settings{}, err
	}
	return after, nil
}

// paidPlan reports whether the workspace pays for a plan (contracts.Billing: a plan with a price, active or in
// dunning). A trial, the free plan, the operator-managed alpha plan, or no billing module at all is not paid. It
// returns the plan code for the refusal's details.
func (s *service) paidPlan(ctx context.Context, tenantID uuid.UUID) (bool, string) {
	b, err := ports.Get[contracts.Billing](s.d.Ports)
	if err != nil {
		return false, ""
	}
	sub, err := b.Subscription(ctx, tenantID)
	if err != nil {
		s.d.Log.Warn("checkout: billing subscription unavailable; treating the plan as unpaid", "tenant_id", tenantID, "err", err)
		return false, ""
	}
	switch sub.Status {
	case contracts.SubscriptionActive, contracts.SubscriptionPastDue, contracts.SubscriptionGrace:
		return sub.Amount.Minor > 0, sub.Plan
	}
	return false, sub.Plan
}

// showPoweredBy is the footer a shopper page shows (B-08): the merchant's choice when its plan is paid, always on
// otherwise — a workspace that hid it and then left its paid plan shows it again.
func (s *service) showPoweredBy(ctx context.Context, tenantID uuid.UUID, cfg Settings) bool {
	if cfg.ShowPoweredBy {
		return true
	}
	paid, _ := s.paidPlan(ctx, tenantID)
	return !paid
}

// baseURL is the public origin for links: the tenant setting, else the platform default.
func (s *service) baseURL(cfg Settings) string {
	b := strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/")
	if b == "" {
		b = strings.TrimRight(strings.TrimSpace(s.d.Config.PublicBaseURL), "/")
	}
	return b
}

// linkURL renders the public URL of a token.
func (s *service) linkURL(cfg Settings, token string) string {
	return s.baseURL(cfg) + cfg.pathPrefix() + "/" + token
}
