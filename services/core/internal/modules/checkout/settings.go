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
	"github.com/patihash/owletly/core/internal/platform/settings"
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

// IsAdvanceMethod reports whether m is a legacy advance (wallet) method.
func IsAdvanceMethod(m string) bool { return m == PayBkash }

// Settings are the checkout module settings (schema and defaults in the field tags; ops edits them globally or per
// tenant). Every runtime-tunable behaviour lives here, nothing is hard-coded in the service.
type Settings struct {
	LinkTTLHours           int      `json:"link_ttl_hours" min:"1" max:"8760" default:"72" doc:"How long a checkout link stays valid when the issuer does not ask for a specific lifetime (live stock-lock links always use the lock's lifetime). Default 72 h."`
	OrderStatusTTLHours    int      `json:"order_status_ttl_hours" min:"1" max:"8760" default:"720" doc:"Lifetime of the order-status (tracking) link handed to the customer after checkout. Default 30 days."`
	AdvanceFeeLinkTTLHours int      `json:"advance_fee_link_ttl_hours" min:"1" max:"8760" default:"24" doc:"Lifetime of an advance-fee payment link when owlERP Shield does not pass one. Default 24 h."`
	MaxLinkTTLHours        int      `json:"max_link_ttl_hours" min:"1" max:"8760" default:"2160" doc:"Hard cap on any link lifetime, whatever the issuer asks for. Default 90 days."`
	AllowQtyEdit           bool     `json:"allow_qty_edit" default:"true" doc:"Let the customer change quantities (and remove lines) on the checkout page. Off: the cart is fixed."`
	MaxQtyPerLine          int      `json:"max_qty_per_line" min:"1" max:"1000" default:"10" doc:"Highest quantity a customer can enter for one line (a cart that already holds more keeps its own quantity as the limit)."`
	MaxCartLines           int      `json:"max_cart_lines" min:"1" max:"100" default:"30" doc:"Most distinct products on one link."`
	PaymentMethods         []string `json:"payment_methods" ts:"PaymentMethod[]" min:"1" unique:"true" elem.enum:"cod,bkash,card" default:"cod,bkash,card" doc:"Payment choices the store allows, filtered by the workspace's country pack (Bangladesh: cash on delivery and bKash; elsewhere: card). cod = cash on delivery; bkash / card = pay online now through Owletly payments (the store's own bKash merchant account, Stripe account) once that provider is set up under Payments; without a ready provider, bkash = pay in advance through the owlERP Shield advance-fee flow, only with legacy_wallet_methods."`
	RequireAddressArea     bool     `json:"require_address_area" default:"false" doc:"Make the area / thana field mandatory (couriers deliver better with it)."`
	PublicBaseURL          string   `json:"public_base_url" max:"300" pattern:"^(https?://[^\\s/]+/?)?$" default:"" doc:"Origin of the public checkout app used in links, e.g. https://pay.owletly.com or the shop's own domain. Empty = the platform default (OWLETLY_PUBLIC_BASE_URL)."`
	LinkPathPrefix         string   `json:"link_path_prefix" max:"40" pattern:"^(/[A-Za-z0-9_-]+)?$" default:"/o" doc:"Path the checkout app serves links under; the link is <base>/<prefix>/<token>. Default /o."`
	MerchantName           string   `json:"merchant_name" max:"120" default:"" doc:"Store name shown at the top of the checkout page (the seller). Empty = the workspace's name: the business owner is always presented as the seller (D-587)."`
	// LogoColor is empty by default: shopper pages stay neutral ink on mist, never owl teal (brand §9, D-587).
	LogoColor string `json:"logo_color" pattern:"^(#[0-9A-Fa-f]{6})?$" default:"" doc:"The shop's brand colour (hex) for the store avatar, buttons and accents of its checkout pages. Empty (default) = neutral ink on mist: shopper pages never wear Owletly's colours (D-587)."`
	// ShowPoweredBy shows the small "Powered by owletly" line at the foot of shopper pages (D-587: default on, the
	// merchant may turn it off; Owletly never appears to shoppers as the seller).
	ShowPoweredBy         bool `json:"show_powered_by" default:"true" doc:"Show a small \"Powered by Owletly\" line at the foot of your checkout pages. Your shop is always the seller. Only a paid plan can turn it off (founders, B-08); on the free plan, a trial or the alpha it is always shown." ts:"?"`
	SubmitAttemptsPerHour int  `json:"submit_attempts_per_hour" min:"1" max:"1000" default:"20" doc:"Most submit attempts per link and client IP per hour (stops form-stuffing bots; honest retries stay far below it; another holder of the link cannot use up the customer's budget)."`
	QuoteRequestsPerHour  int  `json:"quote_requests_per_hour" min:"1" max:"10000" default:"120" doc:"Most live price-preview requests per link and client IP per hour."`
	StatusPollSeconds     int  `json:"status_poll_seconds" min:"2" max:"300" default:"5" doc:"How often the order-status page should re-poll while shield is still deciding (returned as poll_after_seconds)."`
	PurgeAfterDays        int  `json:"purge_after_days" min:"0" max:"3650" default:"90" doc:"Delete unused expired/revoked links this many days after they died (links that produced a submission are kept as a dispute record). 0 = never."`
	// LegacyWalletMethods offers bkash / nagad as "pay in advance" choices collected by shield's advance-fee flow
	// (order created as prepaid, shield's collect_prepayment requests the money) where no online provider serves
	// the method. Off by default since online payments (ADR-0021) took over prepayment.
	LegacyWalletMethods bool `json:"legacy_wallet_methods" default:"false" doc:"Also offer bKash as a 'pay in advance' choice collected by the owlERP Shield advance-fee flow where online payments do not serve it (turn on together with shield's collect_prepayment). Off: online payments only."`
	// OnlineHoldGraceMinutes is added to the payment attempt's lifetime (payments' attempt_ttl_minutes) for the
	// stock reservation of a pay-first order, so a capture at the last second still finds the stock held.
	OnlineHoldGraceMinutes int `json:"online_hold_grace_minutes" min:"0" max:"1440" default:"15" doc:"Minutes added to the online payment's lifetime for the stock held while the customer pays (pay-first checkout)."`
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

// settings loads the effective settings for a tenant (defaults ⊕ global ⊕ tenant).
func (s *service) settings(ctx context.Context, tenantID uuid.UUID) (Settings, error) {
	return settings.Read[Settings](ctx, s.d.Settings, tenantID, ModuleID)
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
