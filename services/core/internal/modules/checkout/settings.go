package checkout

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Payment methods a customer can choose on the page. "cod" is cash on delivery; "bkash" and "nagad" are
// advance payments whose collection runs through shield's advance-fee flow (see the module doc, §6).
const (
	PayCOD   = "cod"
	PayBkash = "bkash"
	PayNagad = "nagad"
)

// AllPaymentMethods is the closed set the page can offer.
var AllPaymentMethods = []string{PayCOD, PayBkash, PayNagad}

// IsAdvanceMethod reports whether m is an advance (wallet) method.
func IsAdvanceMethod(m string) bool { return m == PayBkash || m == PayNagad }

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
	SubmitAttemptsPerHour  int      `json:"submit_attempts_per_hour"`
	QuoteRequestsPerHour   int      `json:"quote_requests_per_hour"`
	StatusPollSeconds      int      `json:"status_poll_seconds"`
	PurgeAfterDays         int      `json:"purge_after_days"`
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
		"payment_methods":            []any{PayCOD, PayBkash, PayNagad},
		"require_address_area":       false,
		"public_base_url":            "",
		"link_path_prefix":           "/o",
		"merchant_name":              "",
		"logo_color":                 "#F26B0F",
		"submit_attempts_per_hour":   20,
		"quote_requests_per_hour":    120,
		"status_poll_seconds":        5,
		"purge_after_days":           90,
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
			"Lifetime of an advance-fee payment link when sola shield does not pass one. Default 24 h."),
		"max_link_ttl_hours": intProp(1, 8760,
			"Hard cap on any link lifetime, whatever the issuer asks for. Default 90 days."),
		"allow_qty_edit": map[string]any{"type": "boolean",
			"description": "Let the customer change quantities (and remove lines) on the checkout page. Off: the cart is fixed."},
		"max_qty_per_line": intProp(1, 1000,
			"Highest quantity a customer can enter for one line (a cart that already holds more keeps its own quantity as the limit)."),
		"max_cart_lines": intProp(1, 100, "Most distinct products on one link."),
		"payment_methods": map[string]any{"type": "array", "minItems": 1, "uniqueItems": true,
			"items":       map[string]any{"type": "string", "enum": []any{PayCOD, PayBkash, PayNagad}},
			"description": "Payment choices on the page. cod = cash on delivery; bkash / nagad = pay in advance (collected by the sola shield advance-fee flow)."},
		"require_address_area": map[string]any{"type": "boolean",
			"description": "Make the area / thana field mandatory (couriers deliver better with it)."},
		"public_base_url": map[string]any{"type": "string", "maxLength": 300, "pattern": "^(https?://[^\\s/]+/?)?$",
			"description": "Origin of the public checkout app used in links, e.g. https://pay.example.com. Empty = the platform default (SOLA_PUBLIC_BASE_URL)."},
		"link_path_prefix": map[string]any{"type": "string", "maxLength": 40, "pattern": "^(/[A-Za-z0-9_-]+)?$",
			"description": "Path the checkout app serves links under; the link is <base>/<prefix>/<token>. Default /o."},
		"merchant_name": map[string]any{"type": "string", "maxLength": 120,
			"description": "Store name shown at the top of the checkout page. Empty shows a neutral heading."},
		"logo_color": map[string]any{"type": "string", "pattern": "^#[0-9A-Fa-f]{6}$",
			"description": "Brand colour of the store avatar on the page (hex)."},
		"submit_attempts_per_hour": intProp(1, 1000,
			"Most submit attempts per link and client IP per hour (stops form-stuffing bots; honest retries stay far below it; another holder of the link cannot use up the customer's budget)."),
		"quote_requests_per_hour": intProp(1, 10000,
			"Most live price-preview requests per link and client IP per hour."),
		"status_poll_seconds": intProp(2, 300,
			"How often the order-status page should re-poll while shield is still deciding (returned as poll_after_seconds)."),
		"purge_after_days": intProp(0, 3650,
			"Delete unused expired/revoked links this many days after they died (links that produced a submission are kept as a dispute record). 0 = never."),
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
