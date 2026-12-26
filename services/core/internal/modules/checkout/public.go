package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/addressform"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/linktoken"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
	"github.com/patihash/owletly/core/internal/platform/taxpack"
)

// Sample districts used to price the two delivery zones for the page (sales decides the real zone at
// quote and order time from its own inside_dhaka_districts setting; the page re-quotes per district).
const (
	insideSampleDistrict  = "Dhaka"
	outsideSampleDistrict = "Chattogram"
	maxVariantQuotes      = 24
)

// reqMeta is what the HTTP layer knows about the caller.
type reqMeta struct {
	IP        string
	UserAgent string
}

// ---------------------------------------------------------------------------------------------------
// Public DTOs (snake_case JSON; money as <name>_minor + currency)
// ---------------------------------------------------------------------------------------------------

// PublicLink is the response of GET /public/v1/checkout/links/{token}.
type PublicLink struct {
	Link     PublicLinkMeta `json:"link"`
	Merchant PublicMerchant `json:"merchant"`
	// Site is the shop's own content for the page's footer: its legal name, address, contacts, identity number and the
	// policies it published, and which of them the shopper agrees to before paying online (BUG-0600). Absent when the
	// shop gave none of it.
	Site      *PublicSite     `json:"site,omitempty"`
	Lines     []PublicLine    `json:"lines,omitempty"`
	Totals    *PublicTotals   `json:"totals,omitempty"`
	Delivery  *PublicDelivery `json:"delivery,omitempty"`
	QuoteErr  *PublicProblem  `json:"quote_error,omitempty"`
	Districts []District      `json:"districts,omitempty"`
	Divisions []Division      `json:"divisions,omitempty"`
	// AddressForm is how the page asks for the address (the workspace's country pack) and Shipping the merchant's
	// shipping outside Bangladesh (instead of Delivery's Dhaka zones). Added 2026-12-18 (BUG-0490).
	AddressForm *PublicAddressForm `json:"address_form,omitempty"`
	Shipping    *PublicShipping    `json:"shipping,omitempty"`
	Payment     *PublicPayment     `json:"payment,omitempty"`
	Prefill     *PublicPrefill     `json:"prefill,omitempty"`
	Rules       *PublicRules       `json:"rules,omitempty"`
	Submitted   *SubmittedInfo     `json:"submitted,omitempty"`
	Advance     *PublicAdvance     `json:"advance,omitempty"`
	Status      *PublicStatus      `json:"status,omitempty"`
}

// PublicLinkMeta describes the link itself.
type PublicLinkMeta struct {
	Purpose          LinkPurpose `json:"purpose"`
	Kind             LinkKind    `json:"kind"`
	State            string      `json:"state" ts:"LinkState"`
	Channel          string      `json:"channel" ts:"LinkChannel"`
	ExpiresAt        time.Time   `json:"expires_at"`
	ExpiresInSeconds int64       `json:"expires_in_seconds"`
}

// PublicMerchant is the store header of the page: the shared shopper-page header (contracts.PublicMerchant), which
// try and play pages carry too through the Links port's MerchantBrand extension (BUG-0625).
type PublicMerchant = contracts.PublicMerchant

// PublicProblem is a non-fatal problem while pricing (the page can still render).
type PublicProblem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// PublicVariant is a size/colour the customer may pick for a template line.
type PublicVariant struct {
	ProductID  uuid.UUID         `json:"product_id"`
	SKU        string            `json:"sku"`
	Name       string            `json:"name"`
	Attributes map[string]string `json:"attributes,omitempty"`
	Available  bool              `json:"available"`
	PreOrder   bool              `json:"pre_order,omitempty"` // sold ahead of stock (PublicPayment.OnlineBlockedForPreOrder; BUG-1012)
}

// PublicLine is one cart line with its live quote.
type PublicLine struct {
	ProductID       uuid.UUID         `json:"product_id"`
	SKU             string            `json:"sku,omitempty"`
	Name            string            `json:"name"`
	NameBN          string            `json:"name_bn,omitempty"`
	ImageURL        string            `json:"image_url,omitempty"`
	Unit            string            `json:"unit,omitempty"`
	Variant         string            `json:"variant,omitempty"`
	Attributes      map[string]string `json:"attributes,omitempty"`
	Qty             qty.Qty           `json:"qty"`
	MaxQty          qty.Qty           `json:"max_qty"`
	Editable        bool              `json:"editable"`
	Currency        string            `json:"currency"`
	UnitPriceMinor  int64             `json:"unit_price_minor"`
	ListPriceMinor  int64             `json:"list_price_minor"`
	LineTotalMinor  int64             `json:"line_total_minor"`
	PriceRule       string            `json:"price_rule,omitempty"`
	PriceDetail     string            `json:"price_detail,omitempty"`
	EventName       string            `json:"event_name,omitempty"`
	ValidUntil      *time.Time        `json:"valid_until,omitempty"`
	Available       bool              `json:"available"`
	PreOrder        bool              `json:"pre_order"`
	VariantRequired bool              `json:"variant_required,omitempty"`
	Unavailable     string            `json:"unavailable_reason,omitempty"`
	Variants        []PublicVariant   `json:"variants,omitempty"`
}

// PublicTotals are the items-only totals shown before a district is chosen. DiscountMinor is the order-level
// discount staff gave on a draft order (a cart link has none before a voucher is quoted).
type PublicTotals struct {
	Currency      string `json:"currency"`
	ItemCount     int64  `json:"item_count"`
	ItemsMinor    int64  `json:"items_minor"`
	DiscountMinor int64  `json:"discount_minor"`
}

// PublicDelivery are the delivery charges per zone for this cart.
type PublicDelivery struct {
	Currency          string `json:"currency"`
	InsideDhakaMinor  int64  `json:"inside_dhaka_minor"`
	OutsideDhakaMinor int64  `json:"outside_dhaka_minor"`
}

// PublicAddressForm is how the page asks for the address (founders' default of 2026-12-18 for BUG-0490): Bangladesh's
// district list (the page's districts / divisions, a Bangladeshi mobile required), or, for a workspace outside
// Bangladesh, the international address — country, line1, line2, city, region, post_code — validated per country where
// the platform knows the rules (Countries: one entry per country the merchant ships to, the workspace's first;
// Australia lists its states and asks for a 4-digit postcode), with an optional phone.
type PublicAddressForm struct {
	Model         string              `json:"model" ts:"'bd_district' | 'international'"` // bd_district | international
	Country       string              `json:"country"`                                    // the default country
	PhoneRequired bool                `json:"phone_required"`
	Countries     []addressform.Rules `json:"countries,omitempty"`
}

// PublicShipping is the merchant's shipping on an international page (BUG-0490): what shipping this cart costs (the
// merchant's flat rate per order, 0 once FreeOverMinor is reached), and pickup when the shop offers it (free). A
// draft-order link keeps the method staff chose (Method).
type PublicShipping struct {
	Currency           string                   `json:"currency"`
	ShipMinor          int64                    `json:"ship_minor"`
	FreeOverMinor      int64                    `json:"free_over_minor"` // 0 = no threshold
	Pickup             bool                     `json:"pickup"`
	PickupInstructions string                   `json:"pickup_instructions,omitempty"`
	Method             contracts.DeliveryMethod `json:"method,omitempty"` // draft-order link: ship | pickup, fixed ("" = the customer chooses)
}

// PaymentOption is one choice in the payment picker.
type PaymentOption struct {
	Method  string  `json:"method" ts:"PaymentChoice"` // what the submit body sends: cod | online:<provider> | bkash | nagad (legacy)
	Kind    PayKind `json:"kind"`                      // cod | online (pay now through owletly payments) | advance (legacy shield advance flow)
	Label   string  `json:"label"`
	LabelBN string  `json:"label_bn"`
	// Online choices only.
	Provider string `json:"provider,omitempty"` // payments provider: bkash | nagad | stripe | sslcommerz
	Channel  string `json:"channel,omitempty"`  // the country-pack checkout method it serves: bkash | card
	Mode     string `json:"mode,omitempty"`     // simulator | test | live (the page shows a TEST badge unless live)
	// Note says who the shopper pays when the provider's page carries a gateway's brand (SSLCommerz: the shop, directly;
	// card details are entered only on the gateway's page). Added 2026-12-03 (card contingency).
	Note   string `json:"note,omitempty"`
	NoteBN string `json:"note_bn,omitempty"`
}

// PublicPayment lists what the customer may pick.
type PublicPayment struct {
	Default string          `json:"default" ts:"PaymentChoice"`
	Options []PaymentOption `json:"options"`
	// OnlineBlockedForPreOrder: the online (pay now) options are not for a cart with a pre-order line (PublicLine /
	// PublicVariant pre_order): the country allows only a small advance for goods not ready to ship (Bangladesh, DCOG
	// 2021 ৩.২.১০), so the page offers cash on delivery for such a cart and the submit refuses online with 422
	// prepayment_not_for_pre_order. Added 2026-12-18 (BUG-1012). A merchant who says its goods are not ready to ship
	// (shield's advance_fee_goods_ready_to_ship off) is offered no online option at all there, so this is then false.
	OnlineBlockedForPreOrder bool `json:"online_blocked_for_pre_order,omitempty"`
}

// option returns the offered choice for method m.
func (p *PublicPayment) option(m string) (PaymentOption, bool) {
	if p == nil {
		return PaymentOption{}, false
	}
	for _, o := range p.Options {
		if o.Method == m {
			return o, true
		}
	}
	return PaymentOption{}, false
}

// offersCOD reports whether cash on delivery is among the choices (the fallback after a failed online payment).
func (p *PublicPayment) offersCOD() bool {
	_, ok := p.option(PayCOD)
	return ok
}

// PublicAddressHint is the saved address, masked (an international one: its city, region and country).
type PublicAddressHint struct {
	Line1Hint string `json:"line1_hint,omitempty"`
	Area      string `json:"area,omitempty"`
	District  string `json:"district,omitempty"`
	Division  string `json:"division,omitempty"`
	City      string `json:"city,omitempty"`
	Region    string `json:"region,omitempty"`
	Country   string `json:"country,omitempty"`
}

// PublicPrefill is what is known about the customer, masked: a forwarded link must not reveal a phone or street.
type PublicPrefill struct {
	Name        string             `json:"name,omitempty"`
	PhoneMasked string             `json:"phone_masked,omitempty"`
	HasPhone    bool               `json:"has_phone"`
	Address     *PublicAddressHint `json:"address,omitempty"`
	HasAddress  bool               `json:"has_address"`
}

// PublicRules are the constraints the page applies client-side (the server enforces them again).
type PublicRules struct {
	AllowQtyEdit       bool `json:"allow_qty_edit"`
	MaxQtyPerLine      int  `json:"max_qty_per_line"`
	RequireAddressArea bool `json:"require_address_area"`
	VouchersEnabled    bool `json:"vouchers_enabled"`
	MinAddressLength   int  `json:"min_address_length"`
	MinNameLength      int  `json:"min_name_length"`
	// DeviceCheck: the page makes, keeps and sends its device code (beta D6) — only where shield scores it
	// (contracts.FlagShieldDeviceReuse on for the workspace); off, the page neither creates nor sends one.
	DeviceCheck bool `json:"device_check" ts:"?"`
}

// SubmittedInfo is returned for a link that already produced an order.
type SubmittedInfo struct {
	OrderNumber       string            `json:"order_number"`
	PublicStatusToken string            `json:"public_status_token,omitempty"`
	StatusURL         string            `json:"status_url,omitempty"`
	Outcome           SubmissionOutcome `json:"outcome"`
	SubmittedAt       time.Time         `json:"submitted_at"`
}

// PublicAdvance describes an advance-fee link.
type PublicAdvance struct {
	AmountMinor int64    `json:"amount_minor"`
	Currency    string   `json:"currency"`
	Methods     []string `json:"methods" ts:"PaymentMethod[]"`
	Paid        bool     `json:"paid"`
}

// NextAction tells the customer what to do now.
type NextAction struct {
	// Type: none | await_call | pay_advance | advance_expired | pay_online (go to payment_url, the provider's
	// hosted page; or switch to cash on delivery with POST …/cod when cod_available, which cancels the open
	// attempt) | payment_failed (retry with POST …/pay, or switch to cash on delivery with POST …/cod when
	// cod_available) | paid (the payment was received; the order is being confirmed — keep polling)
	Type        string     `json:"type" ts:"NextActionType"`
	PaymentURL  string     `json:"payment_url,omitempty"`
	AmountMinor *int64     `json:"amount_minor,omitempty"`
	Currency    string     `json:"currency,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	// Online payments only.
	Provider     string `json:"provider,omitempty"`
	FailureCode  string `json:"failure_code,omitempty"`
	CanRetry     bool   `json:"can_retry,omitempty"`
	CODAvailable bool   `json:"cod_available,omitempty"`
}

// PublicOrderLine is an order line as the customer sees it.
type PublicOrderLine struct {
	ProductID      uuid.UUID `json:"product_id"`
	SKU            string    `json:"sku,omitempty"`
	Name           string    `json:"name"`
	Qty            qty.Qty   `json:"qty"`
	UnitPriceMinor int64     `json:"unit_price_minor"`
	LineTotalMinor int64     `json:"line_total_minor"`
}

// PublicOrderTotals are the money totals of an order.
type PublicOrderTotals struct {
	Currency      string `json:"currency"`
	ItemCount     int64  `json:"item_count"`
	ItemsMinor    int64  `json:"items_minor"`
	DiscountMinor int64  `json:"discount_minor"`
	TaxMinor      int64  `json:"tax_minor"`
	TaxIncluded   bool   `json:"tax_included"`
	// TaxLabel names the tax of the workspace's country-locked regime ("VAT" in Bangladesh, "GST" in Australia, ""
	// where no regime is configured and no tax is computed). Added 2026-12-02.
	TaxLabel      string `json:"tax_label"`
	DeliveryMinor int64  `json:"delivery_minor"`
	TotalMinor    int64  `json:"total_minor"`
	PaidMinor     int64  `json:"paid_minor"`
	DueMinor      int64  `json:"due_minor"`
}

// Tracking is the courier hand-over, once there is one.
type Tracking struct {
	Courier    string `json:"courier"`
	TrackingID string `json:"tracking_id"`
}

// PublicStatus is the response of GET /public/v1/checkout/orders/{status_token}/status.
type PublicStatus struct {
	OrderNumber      string                `json:"order_number"`
	Status           contracts.OrderStatus `json:"status"`
	Stage            CustomerStage         `json:"stage"`
	NextAction       NextAction            `json:"next_action"`
	PollAfterSeconds int                   `json:"poll_after_seconds"`
	PaymentMethod    string                `json:"payment_method"`
	Totals           PublicOrderTotals     `json:"totals"`
	Lines            []PublicOrderLine     `json:"lines"`
	DeliveryDistrict string                `json:"delivery_district,omitempty"`
	// Outside Bangladesh (BUG-0490): how the order reaches the customer (ship | pickup) and the city / region / country
	// it ships to (no street).
	DeliveryMethod  contracts.DeliveryMethod `json:"delivery_method,omitempty"`
	DeliveryCity    string                   `json:"delivery_city,omitempty"`
	DeliveryRegion  string                   `json:"delivery_region,omitempty"`
	DeliveryCountry string                   `json:"delivery_country,omitempty"`
	Tracking        *Tracking                `json:"tracking,omitempty"`
	Payment         *PublicOnlinePayment     `json:"payment,omitempty"` // the online prepayment of a pay-first order
	PlacedAt        time.Time                `json:"placed_at"`
	UpdatedAt       time.Time                `json:"updated_at"`
}

// SubmitRequest is the body of POST /public/v1/checkout/links/{token}/submit.
type SubmitRequest struct {
	Name          string        `json:"name"`
	Phone         string        `json:"phone"`
	Address       submitAddress `json:"address"`
	Lines         []reqLine     `json:"lines"`
	PaymentMethod string        `json:"payment_method" ts:"PaymentChoice"`
	VoucherCode   string        `json:"voucher_code"`
	Note          string        `json:"note"`
	// DeliveryMethod: ship (default) | pickup — outside Bangladesh, when the shop offers pickup (BUG-0490).
	DeliveryMethod contracts.DeliveryMethod `json:"delivery_method"`
	// AcceptTerms: the shopper ticked the (unchecked) box agreeing to the shop's published terms, refund and privacy
	// policies (PublicSite.ConsentPolicies). Required to pay online while the shop publishes any of them; recorded with
	// the order (BUG-0600).
	AcceptTerms bool `json:"accept_terms"`
	// AcceptedPolicies are the versions of those policies the page showed (PublicSite.Policies). Paying online they
	// must be the ones published now (409 policies_changed otherwise): the record names the text the shopper saw.
	AcceptedPolicies []PolicyVersion `json:"accepted_policies,omitempty"`
	// NetworkNoticeVersion is the shopper fraud-check notice the page showed (contracts.ShopperNoticeVersion; D-1686),
	// recorded on the order's consent: shield shares the order with the Owletly network only when it names the version
	// recorded as current. Optional; a version the pages never showed is not recorded.
	NetworkNoticeVersion string `json:"network_notice_version,omitempty"`
	// DeviceKey is the page's random device code (beta D6; apps/checkout lib/deviceKey.ts, 32 lowercase hex characters).
	// Never stored: only its pseudonym (contracts.DeviceHMAC), on the order's consent, and only when the page showed a
	// notice version that names it. Optional; any other value is ignored.
	DeviceKey string `json:"device_key,omitempty"`
}

// SubmitResult is the response of a successful submit.
type SubmitResult struct {
	OrderNumber       string                `json:"order_number"`
	PublicStatusToken string                `json:"public_status_token"`
	StatusURL         string                `json:"status_url"`
	Status            contracts.OrderStatus `json:"status"`
	Stage             CustomerStage         `json:"stage"`
	NextAction        NextAction            `json:"next_action"`
	Totals            PublicOrderTotals     `json:"totals"`
	Outcome           string                `json:"outcome" ts:"'order_created' | 'order_updated'"`
	Replayed          bool                  `json:"replayed"`
	Payment           *PublicOnlinePayment  `json:"payment,omitempty"` // pay-first orders: the online payment
}

// QuoteRequest is the body of POST /public/v1/checkout/links/{token}/quote. It has the shape of the submit
// body so a page can send the same form state to both; the quote reads only lines, address.district (Bangladesh),
// delivery_method (elsewhere), payment_method and voucher_code, and never stores or validates the personal fields
// (name, phone, note, the rest of the address).
type QuoteRequest = SubmitRequest

// PublicQuote is a priced preview of what the customer is about to order.
type PublicQuote struct {
	Lines          []PublicOrderLine `json:"lines"`
	Totals         PublicOrderTotals `json:"totals"`
	DeliveryKnown  bool              `json:"delivery_known"`
	District       string            `json:"district,omitempty"`
	VoucherApplied bool              `json:"voucher_applied"`
	PaymentMethod  string            `json:"payment_method" ts:"PaymentChoice"`
	// DeliveryMethod outside Bangladesh: ship | pickup (delivery is known without an address: the flat rate). BUG-0490.
	DeliveryMethod contracts.DeliveryMethod `json:"delivery_method,omitempty"`
}

// ---------------------------------------------------------------------------------------------------
// Resolving a token
// ---------------------------------------------------------------------------------------------------

type resolveOpts struct {
	MarkOpen       bool
	Meta           reqMeta
	AllowSubmitted bool // return a used link instead of treating it as an error
	SkipGuard      bool // port callers: the calling module's own guard applies
	// UsedAfterExpiry lets a used link through after its token's lifetime (the public checkout endpoints: a used
	// link keeps leading to its order, module doc §3.1). The port keeps the contract: an expired token is an error.
	UsedAfterExpiry bool
}

type resolved struct {
	Link Link
	Cfg  Settings
}

// verifyToken checks signature and expiry. expired reports a correctly signed token whose lifetime is over: its
// link id and tenant are still authentic (the MAC covers them), so the row may be read to tell a used link, which
// keeps leading to its order, from a dead one. Every other failure is the opaque link_not_found.
func (s *service) verifyToken(token string) (p linktoken.Parsed, expired bool, err error) {
	p, err = s.sign.Verify(token, s.now())
	switch {
	case err == nil:
		return p, false, nil
	case errors.Is(err, linktoken.ErrExpired):
		return p, true, nil
	}
	return linktoken.Parsed{}, false, errLinkNotFound
}

// usedLinkUntil is how long a used link keeps answering after its token expired: as long as the tracking link
// issued at that moment lives (order_status_ttl_hours from the submission, capped like every lifetime).
func usedLinkUntil(l Link, cfg Settings) time.Time {
	at := l.ExpiresAt
	if l.SubmittedAt != nil {
		at = *l.SubmittedAt
	}
	return at.Add(cfg.ttlFor(PurposeOrderStatus, 0))
}

// resolve verifies a token, honours module enablement / kill switches for its tenant, loads the row (RLS
// scoped) and applies revocation / expiry. Opens are recorded here, in the same transaction.
func (s *service) resolve(ctx context.Context, token string, o resolveOpts) (resolved, error) {
	tp, tokenExpired, err := s.verifyToken(token)
	if err != nil {
		return resolved{}, err
	}
	if tokenExpired && !o.UsedAfterExpiry {
		return resolved{}, errLinkExpired
	}
	if !o.SkipGuard {
		if err := httpx.CheckModuleFor(ctx, tp.TenantID); err != nil {
			return resolved{}, err
		}
	}
	cfg, err := s.settings(ctx, tp.TenantID)
	if err != nil {
		return resolved{}, err
	}
	var l Link
	body := func(tx pgx.Tx) error {
		var err error
		if l, err = s.st.getLink(ctx, tx, tp.LinkID, false); err != nil {
			return err
		}
		// the token issued (its stored fingerprint), or the same link re-derived under a listed secret: a link shown
		// again after an OWLETLY_LINK_SECRET rotation carries the new secret's token (BUG-1001)
		if l.TenantID != tp.TenantID || !(linktoken.Matches(token, l.TokenHash) || s.sign.Derives(token, l.ID, l.TenantID, l.ExpiresAt)) {
			return errLinkNotFound
		}
		now := s.now()
		if tokenExpired && (l.State(now) != StateSubmitted || !now.Before(usedLinkUntil(l, cfg))) {
			return errLinkExpired // only a used link outlives its token, and only for a tracking link's lifetime
		}
		switch l.State(now) {
		case StateRevoked:
			return errLinkRevoked
		case StateExpired:
			return errLinkExpired
		case StateSubmitted:
			if !o.AllowSubmitted {
				return apperr.Conflict("link_used", "this link has already been used")
			}
		}
		if o.MarkOpen {
			first, err := s.st.markOpened(ctx, tx, l.ID, now, openThrottle)
			if err != nil {
				return err
			}
			if first {
				s.opens.WithLabelValues(l.Purpose).Inc()
				l.OpenedAt = &now
				return s.publish(ctx, tx, tp.TenantID, EventLinkOpened, l.ID, linkOpenedData{linkContext: contextOf(l), JTI: l.ID, eventPurpose: purposeOf(l.Purpose),
					Channel: string(l.Channel), OpenedAt: now, UserAgentClass: clientClass(o.Meta.UserAgent)})
			}
		}
		return nil
	}
	if o.MarkOpen {
		err = s.d.DB.InTenantTx(ctx, tp.TenantID, body)
	} else {
		err = s.d.DB.InTenantReadTx(ctx, tp.TenantID, body)
	}
	if err != nil {
		return resolved{}, err
	}
	return resolved{Link: l, Cfg: cfg}, nil
}

// hit counts one request against the hourly budget of a link for one client (security.md §9: "link jti + IP"). The
// budget is per client so that whoever else holds the link (forwarded, posted in a group) cannot burn it and lock the
// customer out of their own checkout; the platform's per-IP limit on /public/v1 bounds what one client can do across
// links. Fails open when the cache is down.
func (s *service) hit(ctx context.Context, what string, l Link, meta reqMeta, limit int) error {
	if limit <= 0 || s.d.Cache == nil {
		return nil
	}
	n, err := s.d.Cache.Incr(ctx, fmt.Sprintf("checkout:%s:%s:%s:%s", l.TenantID, l.ID, what, meta.IP), time.Hour)
	if err != nil {
		s.d.Log.Warn("checkout: rate counter unavailable; allowing request", "err", err)
		return nil
	}
	if n > int64(limit) {
		return apperr.RateLimited("too many attempts on this link; please try again later").WithMeta("retry_after", 3600)
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------
// GET link
// ---------------------------------------------------------------------------------------------------

func initials(name string) string { return contracts.MerchantInitials(name) }

// merchant is the page's store header: the seller is the business owner (D-587, founders 2026-12-03) — the store's own
// merchant_name, else the workspace's name (contracts.Workspace), so a store that never set a name is still presented
// as the seller instead of an anonymous heading. Neutral ("") only when identity cannot say.
func (s *service) merchant(ctx context.Context, tenantID uuid.UUID, cfg Settings) PublicMerchant {
	name := strings.TrimSpace(cfg.MerchantName)
	if name == "" {
		name = s.workspaceName(ctx, tenantID)
	}
	return PublicMerchant{Name: name, Initials: initials(name), LogoColor: cfg.LogoColor, ShowPoweredBy: s.showPoweredBy(ctx, tenantID, cfg)}
}

// rules are the page's client-side constraints for this link (allow_qty_edit is what applies to this link, not
// only the store setting: draft-order and stock-lock links are fixed).
func (s *service) rules(ctx context.Context, l Link, cfg Settings) *PublicRules {
	return &PublicRules{AllowQtyEdit: lineRuleFor(l, cfg).AllowEdit, MaxQtyPerLine: cfg.MaxQtyPerLine, RequireAddressArea: cfg.RequireAddressArea,
		VouchersEnabled: s.d.Flags.Enabled(ctx, l.TenantID, FlagVouchers) && l.Kind == KindCart, MinAddressLength: minAddressLen, MinNameLength: minNameLen,
		DeviceCheck: s.deviceCheck(ctx, l.TenantID)}
}

// PublicView builds the checkout page payload and records the open.
func (s *service) PublicView(ctx context.Context, token string, meta reqMeta) (PublicLink, error) {
	r, err := s.resolve(ctx, token, resolveOpts{MarkOpen: true, Meta: meta, AllowSubmitted: true, UsedAfterExpiry: true})
	if err != nil {
		return PublicLink{}, err
	}
	l, cfg := r.Link, r.Cfg
	now := s.now()
	out := PublicLink{
		Link: PublicLinkMeta{Purpose: l.Purpose, Kind: l.Kind, State: l.State(now), Channel: string(l.Channel), ExpiresAt: l.ExpiresAt,
			ExpiresInSeconds: max64(int64(l.ExpiresAt.Sub(now).Seconds()), 0)},
		Merchant: s.merchant(ctx, l.TenantID, cfg),
		Site:     s.publicSite(ctx, l.TenantID), // every shopper page carries the shop's own content (BUG-0600)
	}
	switch {
	case l.Submittable() && out.Link.State == StateSubmitted:
		info, err := s.submittedInfo(ctx, l, cfg)
		if err != nil {
			return PublicLink{}, err
		}
		out.Submitted = info
		if l.OrderID != nil {
			if st, err := s.statusFor(ctx, l.TenantID, *l.OrderID, cfg); err == nil {
				out.Status = &st
			}
		}
	case l.Purpose == PurposeOrderStatus:
		st, err := s.statusFor(ctx, l.TenantID, *l.OrderID, cfg)
		if err != nil {
			return PublicLink{}, err
		}
		out.Status = &st
	case l.Purpose == PurposeAdvanceFee:
		out.Advance = &PublicAdvance{AmountMinor: deref64(l.AmountMinor), Currency: l.Currency, Methods: s.advanceMethods(ctx, l.TenantID),
			Paid: l.State(now) == StateSubmitted}
		if st, err := s.statusFor(ctx, l.TenantID, *l.OrderID, cfg); err == nil {
			out.Status = &st
		}
	default: // a cart or a draft order to confirm
		f, pol := s.form(ctx, l.TenantID)
		out.AddressForm = publicForm(f)
		if !f.International { // outside Bangladesh the page asks for an international address instead (BUG-0490)
			out.Districts, out.Divisions = Districts, Divisions
		}
		if l.Kind == KindCart { // a draft is confirmed with the payment method staff agreed (Orders cannot change it)
			out.Payment = s.paymentChoices(ctx, l.TenantID, cfg)
		}
		out.Rules = s.rules(ctx, l, cfg)
		out.Prefill = s.prefillFor(ctx, l, f)
		if err := s.fillOrderable(ctx, l, cfg, f, pol, &out); err != nil {
			return PublicLink{}, err
		}
	}
	return out, nil
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func deref64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

// advanceMethods are the providers an advance fee can be paid with: since 2026-12-02 shield collects it through
// online payments (ADR-0021 step 4), so these are the payments providers the workspace can take a payment with now
// (its country pack's, enabled and ready; Bangladesh: bKash), the pack default first. They do not depend on payment_methods (how the customer may pay the ORDER): a COD-only store still
// collects shield's advance. shield's payment page (/public/v1/shield/advance/{token}) has the authoritative list.
// Without online payments (not installed) the legacy wallets are listed: only advances requested before the move
// (deprecated wallet kind) can still be paid then.
func (s *service) advanceMethods(ctx context.Context, tenantID uuid.UUID) []string {
	if _, ok := s.payments(); ok {
		usable := s.usableProviders(ctx, tenantID)
		out := []string{}
		for _, m := range []string{PayBkash, PayCard} { // a provider serves one method; keep a stable order
			if p, ok := usable[m]; ok && !slices.Contains(out, p.Name) {
				if p.Default {
					out = append([]string{p.Name}, out...)
				} else {
					out = append(out, p.Name)
				}
			}
		}
		return out
	}
	var out []string
	for _, m := range AllPaymentMethods {
		if IsAdvanceMethod(m) {
			out = append(out, m)
		}
	}
	return out
}

// prefillFor returns the masked details known about the customer (link contact, else the draft order).
func (s *service) prefillFor(ctx context.Context, l Link, f addressForm) *PublicPrefill {
	sv := s.savedDetails(ctx, l)
	if !f.keeps(sv.Address) { // outside Bangladesh: not a Bangladeshi address, nor one in a country not shipped to (BUG-0490)
		sv.Address = nil
	}
	if sv.Name == "" && sv.Phone == "" && sv.Address == nil {
		return &PublicPrefill{}
	}
	p := &PublicPrefill{Name: sv.Name, HasPhone: sv.Phone != "", HasAddress: sv.Address != nil}
	if sv.Phone != "" {
		p.PhoneMasked = maskPhone(sv.Phone)
	}
	if a := sv.Address; a != nil {
		hint := &PublicAddressHint{Line1Hint: maskLine1(a.Line1), Area: a.Area}
		if !a.IsBangladeshi() { // an international address: its city, region and country (BUG-0490)
			hint.City, hint.Region, hint.Country, hint.District = a.City, a.Region, a.Country, a.District
			p.Address = hint
			return p
		}
		if d, ok := LookupDistrict(a.District); ok {
			hint.District, hint.Division = d.Name, DivisionName(d.Division)
		} else {
			hint.District = a.District
		}
		p.Address = hint
	}
	return p
}

// savedDetails is what the link's contact (or the draft order) already has on file. Errors degrade to "nothing known".
func (s *service) savedDetails(ctx context.Context, l Link) saved {
	var sv saved
	if l.Kind == KindOrder && l.OrderID != nil {
		if orders, err := s.orders(); err == nil {
			if o, err := orders.GetOrder(ctx, l.TenantID, *l.OrderID); err == nil {
				sv.Name, sv.Phone, sv.DeliveryMethod = o.Customer.Name, o.Customer.Phone, o.DeliveryMethod
				if !o.ShippingAddress.IsZero() {
					a := o.ShippingAddress
					sv.Address = &a
				}
			}
		}
	}
	if l.ContactID != nil {
		if crm, ok := s.contacts(); ok {
			if c, err := crm.GetContact(ctx, l.TenantID, *l.ContactID); err == nil {
				if sv.Name == "" {
					sv.Name = c.Name
				}
				if sv.Phone == "" {
					sv.Phone = c.Phone
				}
				if sv.Address == nil && c.DefaultAddress != nil && !c.DefaultAddress.IsZero() {
					a := *c.DefaultAddress
					sv.Address = &a
				}
			}
		}
	}
	return sv
}

// fillOrderable fills lines, totals and delivery rules for a cart link or a draft-order link. A cart is priced live
// from the catalog; a draft order shows its own prices, line discounts, order discount and delivery charge, because
// confirming it keeps them (sales re-prices a draft from its stored lines when the address changes).
func (s *service) fillOrderable(ctx context.Context, l Link, cfg Settings, f addressForm, pol contracts.ShippingPolicy, out *PublicLink) error {
	rule := lineRuleFor(l, cfg)
	base, draft, orderErr, err := s.baseLines(ctx, l)
	if err != nil {
		return err
	}
	cat, err := s.catalog()
	if err != nil {
		return err
	}
	var draftLines []PublicOrderLine
	if draft != nil {
		draftLines = orderLines(*draft)
	}
	now := s.now()
	orderable := orderErr == nil
	var items int64
	var count int64
	cur := ""
	mixed := false // a line priced in another currency than the first: never summed (money.Amount rule)
	for i, cl := range base {
		pl := PublicLine{ProductID: cl.ProductID, Variant: cl.Variant, Qty: cl.Qty, MaxQty: lineMax(cl, rule), Editable: rule.AllowEdit}
		if !rule.AllowEdit {
			pl.MaxQty = cl.Qty
		}
		p, err := cat.GetProduct(ctx, l.TenantID, cl.ProductID)
		if err != nil {
			if !apperr.IsNotFound(err) {
				return err
			}
			pl.Unavailable, orderable = "product_removed", false
			pl.Name = "Unavailable item"
			out.Lines = append(out.Lines, pl)
			continue
		}
		q, err := cat.QuotePrice(ctx, l.TenantID, cl.ProductID, now)
		if err != nil {
			if !apperr.IsNotFound(err) {
				return err
			}
			pl.Unavailable, orderable = "product_removed", false
			out.Lines = append(out.Lines, pl)
			continue
		}
		pl.SKU, pl.Name, pl.NameBN, pl.Unit, pl.Attributes = p.SKU, p.Name, p.NameBN, p.Unit, p.Attributes
		if len(p.Images) > 0 {
			pl.ImageURL = p.Images[0]
		}
		pl.Currency = q.Price.Currency
		pl.UnitPriceMinor, pl.ListPriceMinor = q.Price.Minor, q.ListPrice.Minor
		if pl.ListPriceMinor == 0 {
			pl.ListPriceMinor = q.Price.Minor
		}
		pl.PriceRule, pl.PriceDetail, pl.EventName, pl.ValidUntil, pl.PreOrder = q.Rule, q.Detail, q.EventName, q.ValidUntil, q.PreOrder
		if lt, err := q.Price.MulQty(cl.Qty); err == nil {
			pl.LineTotalMinor = lt.Minor
		}
		if draft != nil && i < len(draftLines) { // the price the customer confirms is the draft's
			pl.Currency, pl.UnitPriceMinor, pl.LineTotalMinor = draft.Currency, draftLines[i].UnitPriceMinor, draftLines[i].LineTotalMinor
			if pl.ListPriceMinor < pl.UnitPriceMinor {
				pl.ListPriceMinor = pl.UnitPriceMinor
			}
			pl.PriceRule, pl.PriceDetail, pl.EventName, pl.ValidUntil = "", "", "", nil
		}
		if pl.Currency == "" {
			pl.Currency = money.DefaultCurrency
		}
		if cur == "" {
			cur = pl.Currency
		}
		sameCurrency := pl.Currency == cur
		if !sameCurrency {
			mixed, orderable = true, false
		}
		pl.Available = p.Active && (q.Available || q.PreOrder)
		if p.VariantCount > 0 {
			pl.VariantRequired, pl.Available = true, false
			pl.Variants = s.variantsOf(ctx, cat, l.TenantID, p, now)
			pl.Unavailable = "variant_required"
			// the line price is the template's; the real price is that of the variant the customer picks
		} else if !pl.Available {
			pl.Unavailable = "unavailable"
		}
		if !pl.Available && !pl.VariantRequired {
			orderable = false
		}
		if pl.VariantRequired {
			orderable = false // totals need a concrete variant; the page re-quotes after the pick
		}
		if sameCurrency {
			items += pl.LineTotalMinor
		}
		count += cl.Qty.Whole()
		out.Lines = append(out.Lines, pl)
	}
	if cur == "" {
		cur = money.DefaultCurrency
	}
	out.Totals = &PublicTotals{Currency: cur, ItemCount: count, ItemsMinor: items}
	if draft != nil {
		out.Totals.DiscountMinor = draft.Totals.Discount.Minor
	}
	if f.International {
		// the merchant's shipping, not the Dhaka zones (BUG-0490), even before the cart can be priced (a variant still to
		// pick): the page offers pickup from it and the quote, not this page, prices the cart once it can
		out.Shipping = policyShipping(pol, draft, items-out.Totals.DiscountMinor)
	}
	if orderErr != nil {
		out.QuoteErr = orderErr
		return nil
	}
	if mixed {
		out.QuoteErr = &PublicProblem{Code: "currency_mismatch", Message: "the items on this link are priced in different currencies; ask the seller for a new link"}
		return nil
	}
	if !orderable {
		return nil
	}
	orders, err := s.orders()
	if err != nil {
		out.QuoteErr = &PublicProblem{Code: "orders_unavailable", Message: "prices are not available right now"}
		return nil
	}
	if f.International { // what this cart costs to ship, as sales prices it
		if err := s.shippingFor(ctx, orders, l, cfg, base, draft, out.Shipping); err != nil {
			out.QuoteErr = problemOf(err)
		}
		return nil
	}
	if draft != nil {
		inside, errIn := s.draftDelivery(ctx, orders, l, *draft, insideSampleDistrict)
		outside, errOut := s.draftDelivery(ctx, orders, l, *draft, outsideSampleDistrict)
		if errIn != nil || errOut != nil {
			e := errIn
			if e == nil {
				e = errOut
			}
			out.QuoteErr = problemOf(e)
			return nil
		}
		out.Delivery = &PublicDelivery{Currency: draft.Currency, InsideDhakaMinor: inside, OutsideDhakaMinor: outside}
		return nil
	}
	in, opts := quoteInput(l, pickedFromBase(base), "", cfg.defaultMethod(), "")
	inside, errIn := quoteWithDistrict(ctx, orders, l.TenantID, in, opts, insideSampleDistrict)
	outside, errOut := quoteWithDistrict(ctx, orders, l.TenantID, in, opts, outsideSampleDistrict)
	if errIn != nil || errOut != nil {
		e := errIn
		if e == nil {
			e = errOut
		}
		out.QuoteErr = problemOf(e)
		return nil
	}
	out.Delivery = &PublicDelivery{Currency: inside.Currency, InsideDhakaMinor: inside.Totals.Delivery.Minor, OutsideDhakaMinor: outside.Totals.Delivery.Minor}
	return nil
}

// policyShipping is the merchant's shipping on an international page from its policy alone (no quote): the flat rate (0
// once itemsAfterDiscount reaches the free-over threshold) and pickup when the shop offers it. A draft order shows its
// own charge and keeps the method staff chose. It is on the page whether or not the cart can be priced yet, so a cart
// with a variant still to pick is offered pickup too (BUG-0490).
func policyShipping(pol contracts.ShippingPolicy, draft *contracts.OrderSnapshot, itemsAfterDiscount int64) *PublicShipping {
	sh := &PublicShipping{Currency: pol.Currency, ShipMinor: pol.FlatRate.Minor, FreeOverMinor: pol.FreeOver.Minor, Pickup: pol.Pickup,
		PickupInstructions: pol.PickupInstructions}
	if sh.FreeOverMinor > 0 && itemsAfterDiscount >= sh.FreeOverMinor {
		sh.ShipMinor = 0
	}
	if draft != nil {
		sh.Currency, sh.Method = draft.Currency, orDefault(draft.DeliveryMethod, contracts.DeliveryShip)
		sh.Pickup, sh.ShipMinor = sh.Method == contracts.DeliveryPickup, 0
		if !sh.Pickup {
			sh.ShipMinor = draft.Totals.Delivery.Minor
		}
	}
	return sh
}

// shippingFor prices what a cart that can be ordered costs to ship (sales' flat rate, 0 once free, a free-delivery
// voucher aside) into sh, the page's policyShipping; a draft order already shows its own charge.
func (s *service) shippingFor(ctx context.Context, orders contracts.Orders, l Link, cfg Settings, base []contracts.CartLine,
	draft *contracts.OrderSnapshot, sh *PublicShipping) error {
	if draft != nil {
		return nil
	}
	in, opts := quoteInput(l, pickedFromBase(base), "", cfg.defaultMethod(), "")
	in.DeliveryMethod = contracts.DeliveryShip
	q, err := orders.QuoteOrder(ctx, l.TenantID, in, opts)
	if err != nil {
		return err
	}
	sh.Currency, sh.ShipMinor = q.Currency, q.Totals.Delivery.Minor
	return nil
}

// draftDelivery is the delivery charge of a draft order shipped to district. contracts.Orders cannot re-quote an
// existing order, so the draft's lines are priced again for that district; but when the draft's own charge is not
// what sales computes for its current address (staff waived or set it, a free-delivery voucher), sales keeps that
// charge wherever the order goes, and so does the page.
func (s *service) draftDelivery(ctx context.Context, orders contracts.Orders, l Link, d contracts.OrderSnapshot, district string) (int64, error) {
	own := d.ShippingAddress.District
	if district == "" || strings.EqualFold(district, own) {
		return d.Totals.Delivery.Minor, nil
	}
	in, opts := quoteInput(l, pickedFromBase(linesOfOrder(d)), "", d.PaymentMethod, "")
	if own != "" {
		cur, err := quoteWithDistrict(ctx, orders, l.TenantID, in, opts, own)
		if err != nil {
			return 0, err
		}
		if cur.Totals.Delivery.Minor != d.Totals.Delivery.Minor {
			return d.Totals.Delivery.Minor, nil // a fixed charge: not the computed one
		}
	}
	there, err := quoteWithDistrict(ctx, orders, l.TenantID, in, opts, district)
	if err != nil {
		return 0, err
	}
	return there.Totals.Delivery.Minor, nil
}

// draftTotals are a draft order's totals with the delivery charge for district ("" = its current address).
func (s *service) draftTotals(ctx context.Context, orders contracts.Orders, l Link, d contracts.OrderSnapshot, district string) (PublicOrderTotals, error) {
	t := s.totals(ctx, l.TenantID, d)
	delivery, err := s.draftDelivery(ctx, orders, l, d, district)
	if err != nil {
		return t, err
	}
	diff := delivery - t.DeliveryMinor
	t.DeliveryMinor, t.TotalMinor, t.DueMinor = delivery, t.TotalMinor+diff, max(t.DueMinor+diff, 0)
	return t, nil
}

func linesOfOrder(o contracts.OrderSnapshot) []contracts.CartLine {
	base := make([]contracts.CartLine, 0, len(o.Lines))
	for _, ln := range o.Lines {
		base = append(base, contracts.CartLine{ProductID: ln.ProductID, Qty: ln.Qty})
	}
	return base
}

func quoteWithDistrict(ctx context.Context, orders contracts.Orders, tenantID uuid.UUID, in contracts.CreateOrderInput,
	opts contracts.CreateOrderOptions, district string) (contracts.OrderSnapshot, error) {
	in.ShippingAddress = contracts.Address{District: district}
	return orders.QuoteOrder(ctx, tenantID, in, opts)
}

func problemOf(err error) *PublicProblem {
	if ae, ok := apperr.As(err); ok {
		return &PublicProblem{Code: ae.Code, Message: ae.Message}
	}
	return &PublicProblem{Code: "quote_unavailable", Message: "prices are not available right now"}
}

// variantsOf lists the sizes/colours of a template line (price and availability per variant, capped).
func (s *service) variantsOf(ctx context.Context, cat contracts.Catalog, tenantID uuid.UUID, p contracts.Product, at time.Time) []PublicVariant {
	vs, err := cat.ListVariants(ctx, tenantID, p.ID)
	if err != nil {
		return nil
	}
	out := make([]PublicVariant, 0, len(vs))
	for i, v := range vs {
		pv := PublicVariant{ProductID: v.ID, SKU: v.SKU, Name: v.Name, Attributes: v.Attributes, Available: v.Active}
		if i < maxVariantQuotes {
			if q, err := cat.QuotePrice(ctx, tenantID, v.ID, at); err == nil {
				pv.Available, pv.PreOrder = v.Active && (q.Available || q.PreOrder), q.PreOrder
			}
		}
		out = append(out, pv)
	}
	return out
}

// baseLines are the lines the link offers: its cart, or the lines of the draft order it confirms (then the draft
// is returned too: its prices are the ones that count). For an order link the third return value is a page-level
// problem (order no longer a draft, order gone, no phone).
func (s *service) baseLines(ctx context.Context, l Link) ([]contracts.CartLine, *contracts.OrderSnapshot, *PublicProblem, error) {
	if l.Kind == KindCart {
		return l.Cart, nil, nil, nil
	}
	orders, err := s.orders()
	if err != nil {
		return nil, nil, nil, err
	}
	o, err := orders.GetOrder(ctx, l.TenantID, *l.OrderID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil, nil, &PublicProblem{Code: "order_not_found", Message: "this order no longer exists"}, nil
		}
		return nil, nil, nil, err
	}
	base := linesOfOrder(o)
	if o.Status != contracts.StatusDraft {
		return base, &o, &PublicProblem{Code: "order_not_draft", Message: "this order has already been confirmed"}, nil
	}
	if o.Customer.Phone == "" && s.pack(ctx, l.TenantID).UsesDistricts() {
		return base, &o, &PublicProblem{Code: errOrderPhoneMissing.Code, Message: errOrderPhoneMissing.Message}, nil
	}
	return base, &o, nil, nil
}

// errOrderPhoneMissing: a draft-order link can change the shipping address (Orders.UpdateShippingAddress) but
// not the customer (contracts.Orders has no customer update), and sales confirms no Bangladeshi order without a
// phone. So a Bangladeshi draft without a phone cannot be confirmed through its link; staff must add the phone first.
// Outside Bangladesh the phone is optional (BUG-0490): sales confirms such a draft without one.
var errOrderPhoneMissing = &apperr.Error{Kind: apperr.KindUnprocessable, Code: "order_phone_missing",
	Message: "this order has no phone number yet; the seller has to add it before it can be confirmed here"}

func pickedFromBase(base []contracts.CartLine) []pickedLine {
	out := make([]pickedLine, len(base))
	for i, b := range base {
		out[i] = pickedLine{Index: i, Base: b, ProductID: b.ProductID, Qty: b.Qty}
	}
	return out
}

// quoteInput builds the sales quote/create input for picked lines.
func quoteInput(l Link, picks []pickedLine, district, payment, voucher string) (contracts.CreateOrderInput, contracts.CreateOrderOptions) {
	lines := make([]contracts.OrderLineInput, len(picks))
	for i, p := range picks {
		lines[i] = contracts.OrderLineInput{ProductID: p.ProductID, Qty: p.Qty}
	}
	// the link's contact prices contact-bound vouchers (play wins) like the submit does; place() replaces it
	// with the contact crm resolves for the phone the customer typed
	in := contracts.CreateOrderInput{Channel: orderChannel(l), Lines: lines, PaymentMethod: payment, ContactID: l.ContactID,
		ShippingAddress: contracts.Address{District: district}, Source: orderSource(l)}
	return in, contracts.CreateOrderOptions{VoucherCode: voucher, CampaignID: l.Source.CampaignID}
}

func orderChannel(l Link) contracts.Channel {
	if l.Channel.Valid() {
		return l.Channel
	}
	return contracts.ChannelWeb
}

func orderSource(l Link) contracts.OrderSource {
	id := l.ID
	return contracts.OrderSource{ConversationID: l.Source.ConversationID, LiveSessionID: l.Source.LiveSessionID, CheckoutLinkID: &id,
		AdID: l.Source.AdID, PostID: l.Source.PostID}
}

// lineRuleFor is what the customer may change on a link's lines. Only a plain cart link is editable (and only
// when allow_qty_edit is on): a draft-order link confirms the order as staff typed it, and a link backed by a
// stock reservation (a live lock) sells exactly what the reservation holds, because sales adopts that
// reservation instead of reserving again (CreateOrderOptions.ReservationRef) and commits it as is at dispatch.
func lineRuleFor(l Link, cfg Settings) lineRule {
	return lineRule{AllowEdit: cfg.AllowQtyEdit && l.Kind == KindCart && l.ReservationRef == "", MaxQty: qty.Int(int64(cfg.MaxQtyPerLine))}
}

// ---------------------------------------------------------------------------------------------------
// Quote
// ---------------------------------------------------------------------------------------------------

// pickedForRequest resolves a request against the link's lines (variant swaps go through the catalog).
func (s *service) pickedForRequest(ctx context.Context, l Link, cfg Settings, base []contracts.CartLine, req []reqLine) ([]pickedLine, error) {
	rule := lineRuleFor(l, cfg)
	var cat contracts.Catalog
	isVariantOf := func(variant, template uuid.UUID) (bool, error) {
		if l.Kind != KindCart || l.ReservationRef != "" { // a stock lock holds exactly the products on the link
			return false, nil
		}
		if cat == nil {
			c, err := s.catalog()
			if err != nil {
				return false, err
			}
			cat = c
		}
		p, err := cat.GetProduct(ctx, l.TenantID, variant)
		if err != nil {
			if apperr.IsNotFound(err) {
				return false, nil
			}
			return false, err
		}
		return p.ParentID != nil && *p.ParentID == template, nil
	}
	return pickLines(base, req, rule, isVariantOf)
}

// Quote prices what the customer is about to order (no side effects, no stock held).
func (s *service) Quote(ctx context.Context, token string, req QuoteRequest, meta reqMeta) (PublicQuote, error) {
	r, err := s.resolve(ctx, token, resolveOpts{UsedAfterExpiry: true})
	if err != nil {
		return PublicQuote{}, err
	}
	l, cfg := r.Link, r.Cfg
	if !l.Submittable() {
		return PublicQuote{}, apperr.Unprocessable("link_purpose_mismatch", "this link cannot be priced")
	}
	if err := s.hit(ctx, "quote", l, meta, cfg.QuoteRequestsPerHour); err != nil {
		return PublicQuote{}, err
	}
	base, draft, problem, err := s.baseLines(ctx, l)
	if err != nil {
		return PublicQuote{}, err
	}
	if problem != nil {
		return PublicQuote{}, apperr.Unprocessable(problem.Code, problem.Message)
	}
	picks, err := s.pickedForRequest(ctx, l, cfg, base, req.Lines)
	if err != nil {
		return PublicQuote{}, err
	}
	pm := strings.ToLower(strings.TrimSpace(req.PaymentMethod))
	salesMethod := pm
	if draft != nil {
		pm = draft.PaymentMethod // fixed: confirming a draft keeps its payment method
	} else {
		pay := s.paymentChoices(ctx, l.TenantID, cfg)
		if pm == "" {
			pm = pay.Default
		}
		opt, ok := pay.option(pm)
		if !ok {
			return PublicQuote{}, apperr.Invalid("invalid payment method", apperr.Field("payment_method", "not_available", "this payment method is not available"))
		}
		salesMethod = salesPaymentMethod(opt)
	}
	voucher := cleanText(req.VoucherCode, maxVoucherLen)
	if voucher != "" {
		if !s.d.Flags.Enabled(ctx, l.TenantID, FlagVouchers) {
			return PublicQuote{}, apperr.Unprocessable("vouchers_disabled", "voucher codes are not accepted on this store")
		}
		if l.Kind != KindCart {
			return PublicQuote{}, apperr.Unprocessable("voucher_not_applicable", "a voucher cannot be added to an existing order")
		}
		voucher = strings.ReplaceAll(voucher, " ", "")
	}
	f, _ := s.form(ctx, l.TenantID)
	method, err := quoteMethod(f, req.DeliveryMethod, draft)
	if err != nil {
		return PublicQuote{}, err
	}
	orders, err := s.orders()
	if err != nil {
		return PublicQuote{}, err
	}
	if f.International { // the merchant's shipping is known without an address: no district, no zone (BUG-0490)
		if draft != nil {
			return PublicQuote{Lines: orderLines(*draft), Totals: s.totals(ctx, l.TenantID, *draft), DeliveryKnown: true, PaymentMethod: pm,
				DeliveryMethod: method}, nil
		}
		in, opts := quoteInput(l, picks, "", salesMethod, voucher)
		in.DeliveryMethod = method
		snap, err := orders.QuoteOrder(ctx, l.TenantID, in, opts)
		if err != nil {
			return PublicQuote{}, err
		}
		return PublicQuote{Lines: orderLines(snap), Totals: s.totals(ctx, l.TenantID, snap), DeliveryKnown: true, VoucherApplied: voucher != "",
			PaymentMethod: pm, DeliveryMethod: method}, nil
	}
	district := ""
	if d, ok := LookupDistrict(req.Address.District); ok {
		district = d.Name
	} else if strings.TrimSpace(req.Address.District) != "" {
		return PublicQuote{}, apperr.Invalid("invalid district", apperr.Field("address.district", "unknown_district", "choose your district"))
	}
	if draft != nil { // the draft as staff typed it (its lines are fixed), shipped to the chosen district
		t, err := s.draftTotals(ctx, orders, l, *draft, district)
		if err != nil {
			return PublicQuote{}, err
		}
		shown := district
		if shown == "" {
			shown = draft.ShippingAddress.District
		}
		if shown == "" {
			t = withoutDelivery(t)
		}
		return PublicQuote{Lines: orderLines(*draft), Totals: t, DeliveryKnown: shown != "", District: shown, PaymentMethod: pm}, nil
	}
	in, opts := quoteInput(l, picks, district, salesMethod, voucher)
	snap, err := orders.QuoteOrder(ctx, l.TenantID, in, opts)
	if err != nil {
		return PublicQuote{}, err
	}
	// sales refuses an invalid or non-qualifying code (voucher_* 422), so a priced quote with a code means it
	// applied, including free-delivery and gift vouchers, which change no discount
	t := s.totals(ctx, l.TenantID, snap)
	if district == "" {
		t = withoutDelivery(t)
	}
	return PublicQuote{Lines: orderLines(snap), Totals: t, DeliveryKnown: district != "", District: district,
		VoucherApplied: voucher != "", PaymentMethod: pm}, nil
}

// quoteMethod is the delivery method a quote prices: outside Bangladesh ship or pickup (when the shop offers it; a draft
// keeps its own), in Bangladesh always the courier (delivery_method must be empty or ship).
func quoteMethod(f addressForm, requested string, draft *contracts.OrderSnapshot) (string, error) {
	m := strings.ToLower(strings.TrimSpace(requested))
	switch {
	case f.International && draft != nil:
		return orDefault(draft.DeliveryMethod, contracts.DeliveryShip), nil
	case m == "" || m == contracts.DeliveryShip:
		if f.International {
			return contracts.DeliveryShip, nil
		}
		return "", nil
	case m == contracts.DeliveryPickup && f.International && f.Pickup:
		return contracts.DeliveryPickup, nil
	}
	return "", apperr.Invalid("invalid delivery method", apperr.Field("delivery_method", "not_available", "this delivery method is not available"))
}

// withoutDelivery takes delivery out of quote totals while no district is chosen (delivery_known false): sales
// prices an address without a district at the outside-Dhaka rate, which the customer has not chosen yet, so
// the quote shows items, discount and tax only and the page asks for the district.
func withoutDelivery(t PublicOrderTotals) PublicOrderTotals {
	t.TotalMinor -= t.DeliveryMinor
	t.DueMinor = max(t.DueMinor-t.DeliveryMinor, 0)
	t.DeliveryMinor = 0
	return t
}

// ---------------------------------------------------------------------------------------------------
// Submit
// ---------------------------------------------------------------------------------------------------

// Submit validates the customer's details, creates (or confirms) the order and issues the status link.
func (s *service) Submit(ctx context.Context, token string, req SubmitRequest, meta reqMeta) (SubmitResult, error) {
	r, err := s.resolve(ctx, token, resolveOpts{Meta: meta, AllowSubmitted: true, UsedAfterExpiry: true})
	if err != nil {
		return SubmitResult{}, err
	}
	l, cfg := r.Link, r.Cfg
	tenantID := l.TenantID
	if !l.Submittable() {
		return SubmitResult{}, apperr.Unprocessable("link_purpose_mismatch", "this link cannot be submitted")
	}
	if err := s.hit(ctx, "submit", l, meta, cfg.SubmitAttemptsPerHour); err != nil {
		return SubmitResult{}, err
	}
	vouchersOn := s.d.Flags.Enabled(ctx, tenantID, FlagVouchers)
	sv := s.savedDetails(ctx, l)
	pmIn := req.PaymentMethod
	var offered *PublicPayment
	if l.Kind == KindOrder {
		pmIn = "" // a draft keeps the payment method staff agreed; a choice sent anyway is not validated (set below)
	} else {
		offered = s.paymentChoices(ctx, tenantID, cfg)
	}
	f, _ := s.form(ctx, tenantID)
	method := req.DeliveryMethod
	if l.Kind == KindOrder && f.International { // a draft keeps the delivery method staff chose, like its payment method
		method = orDefault(sv.DeliveryMethod, contracts.DeliveryShip)
		f.Pickup = method == contracts.DeliveryPickup
	}
	cust, err := normalizeCustomer(customerInput{Name: req.Name, Phone: req.Phone, Address: req.Address, Note: req.Note,
		PaymentMethod: pmIn, VoucherCode: req.VoucherCode, Offered: offered, Form: f, DeliveryMethod: method}, cfg, vouchersOn, sv)
	if err != nil {
		return SubmitResult{}, err // field errors: the customer fixes them and retries; not a recorded rejection
	}
	choice, _ := offered.option(cust.PaymentMethod)
	online := choice.Kind == PayKindOnline && l.Kind == KindCart
	var hold time.Duration
	if online {
		hold = s.holdTTL(ctx, tenantID, cfg)
	}
	// optional outside Bangladesh: a phone-less submission is replayed to whoever holds the link, which then also sees
	// the order on GET (the used link's status block, module doc §12)
	phoneHMAC := s.phoneFingerprint(cust.Phone)

	if l.State(s.now()) == StateSubmitted {
		return s.replay(ctx, l, cfg, phoneHMAC)
	}
	// paying online, the shopper first agrees to the shop's published terms, refund and privacy policies (the unchecked
	// box, BUG-0600): the versions the page showed, which must be the ones published now, are recorded with the order
	var agreed []PolicyVersion
	if online || req.AcceptTerms {
		site, err := s.loadSite(ctx, tenantID)
		if err != nil {
			return SubmitResult{}, err
		}
		switch now := site.consent(); {
		case len(now) == 0: // nothing to agree to
		case !req.AcceptTerms:
			if online {
				return SubmitResult{}, errConsentRequired()
			}
		case sameConsent(req.AcceptedPolicies, now):
			agreed = now
		case online:
			return SubmitResult{}, errPoliciesChanged(now)
		default: // cash on delivery, ticked anyway but naming other versions: the order goes ahead without a consent
		}
	}

	orders, err := s.orders()
	if err != nil {
		return SubmitResult{}, err
	}
	base, draft, problem, err := s.baseLines(ctx, l)
	if err != nil {
		return SubmitResult{}, err
	}
	if draft != nil {
		cust.PaymentMethod = draft.PaymentMethod // what the order is paid with is what the dispute record says
	}
	if problem != nil {
		return s.reject(ctx, l, cust, meta, apperr.Unprocessable(problem.Code, problem.Message))
	}
	picks, err := s.pickedForRequest(ctx, l, cfg, base, req.Lines)
	if err != nil {
		return SubmitResult{}, err
	}
	if cust.VoucherCode != "" && l.Kind != KindCart {
		return SubmitResult{}, apperr.Unprocessable("voucher_not_applicable", "a voucher cannot be added to an existing order")
	}
	if err := s.checkExpectedPrices(ctx, tenantID, picks, draft); err != nil {
		return s.reject(ctx, l, cust, meta, err)
	}
	if online && offered.OnlineBlockedForPreOrder {
		// the whole price online for goods not ready to ship: not where the country caps the advance (BUG-1012); refused
		// before anything is held or created
		if pre, err := s.hasPreOrder(ctx, tenantID, picks); err != nil {
			return SubmitResult{}, err
		} else if pre {
			return s.reject(ctx, l, cust, meta, errPrepayPreOrder.WithMeta("cod_available", offered.offersCOD()))
		}
	}
	contactID := s.resolveContact(ctx, l, cust)

	actx := audit.WithActor(ctx, audit.Actor{Type: audit.ActorSystem, ID: "checkout-link:" + l.ID.String(), Name: "customer via checkout link"})
	// Resolved BEFORE the transaction: the workspace profile is read on its own pool connection, and a port call
	// made while this transaction holds one starves the pool under a burst of submits (every connection held by an
	// outer transaction waiting for an inner one) — found by the e2e inventory race, 2026-12-02.
	taxLabel := s.taxLabel(ctx, tenantID)
	var res SubmitResult
	var replay bool
	var orderID uuid.UUID
	err = s.d.DB.InTenantTx(actx, tenantID, func(tx pgx.Tx) error {
		tctx := db.WithTx(actx, tx) // sales joins this transaction: the order exists iff the link is marked used
		cur, err := s.st.getLink(tctx, tx, l.ID, true)
		if err != nil {
			return err
		}
		now := s.now()
		switch cur.State(now) {
		case StateRevoked:
			return errLinkRevoked
		case StateExpired:
			return errLinkExpired
		case StateSubmitted:
			replay = true
			return nil
		}
		var snap contracts.OrderSnapshot
		var outcome, holdRef string
		var ownHold bool
		if online {
			snap, holdRef, ownHold, err = s.placeOnline(tctx, orders, cur, picks, cust, contactID, choice, hold)
			outcome = OutcomeCreated
		} else {
			snap, outcome, err = s.place(tctx, orders, cur, picks, cust, contactID, choice)
		}
		if err != nil {
			return err
		}
		if outcome == OutcomeUpdated {
			cust.PaymentMethod = snap.PaymentMethod // the confirmed draft's own method
		}
		sub := Submission{ID: ids.New(), LinkID: cur.ID, Outcome: outcome, OrderID: &snap.ID, OrderNumber: snap.Number, PhoneHMAC: phoneHMAC,
			PaymentMethod: cust.PaymentMethod, IP: meta.IP, UserAgent: truncateRunes(meta.UserAgent, maxUserAgent),
			Payload: shownPayload(snap, cust, meta, cur), SubmittedAt: now}
		if err := s.st.insertSubmission(tctx, tx, tenantID, sub); err != nil {
			return err
		}
		// the consent belongs to the order: it exists iff the order does. Written when the shopper agreed to policies or
		// the page showed the fraud-check notice (D-1686: its version is what lets shield share the order)
		if notice := shownNotice(req.NetworkNoticeVersion); len(agreed) > 0 || notice != "" {
			if agreed == nil {
				agreed = []PolicyVersion{}
			}
			if err := s.st.insertConsent(tctx, tx, tenantID, Consent{ID: ids.New(), LinkID: cur.ID, SubmissionID: &sub.ID, OrderID: &snap.ID,
				Context: ConsentCheckout, PaymentMethod: cust.PaymentMethod, Policies: agreed, NetworkNoticeVersion: notice,
				deviceHMAC: s.shownDevice(tctx, tenantID, notice, req.DeviceKey), IP: meta.IP, UserAgent: sub.UserAgent, CreatedAt: now}); err != nil {
				return err
			}
		}
		if err := s.st.completeLink(tctx, tx, cur.ID, &snap.ID, now); err != nil {
			return err
		}
		stat, err := s.issueTx(tctx, tx, tenantID, cfg, contracts.LinkInput{Purpose: PurposeOrderStatus, OrderID: &snap.ID, ContactID: contactID,
			Channel: cur.Channel}, issueOpts{ParentID: &cur.ID, Actor: "system:checkout"})
		if err != nil {
			return err
		}
		if err := s.publish(tctx, tx, tenantID, EventSubmissionReceived, sub.ID, submissionData{linkContext: contextOf(cur), SubmissionID: sub.ID, LinkJTI: cur.ID,
			eventPurpose: purposeOf(cur.Purpose), Channel: string(cur.Channel), OrderID: &snap.ID, Outcome: outcome, PaymentMethod: cust.PaymentMethod, At: now}); err != nil {
			return err
		}
		if err := s.publish(tctx, tx, tenantID, EventLinkCompleted, cur.ID, linkCompletedData{linkContext: contextOf(cur), JTI: cur.ID, eventPurpose: purposeOf(cur.Purpose), OrderID: &snap.ID,
			Channel: string(cur.Channel), Outcome: outcome, OpenedAt: cur.OpenedAt, At: now}); err != nil {
			return err
		}
		if err := s.d.Audit.Record(tctx, tx, audit.Entry{Action: "checkout.link.submitted", Resource: "checkout.link", ResourceID: cur.ID.String(),
			After: map[string]any{"order_id": snap.ID, "order_number": snap.Number, "outcome": outcome, "payment_method": cust.PaymentMethod}, At: now}); err != nil {
			return err
		}
		tok := s.sign.Token(stat.Link.ID, tenantID, stat.Link.ExpiresAt)
		res = SubmitResult{OrderNumber: snap.Number, PublicStatusToken: tok, StatusURL: s.linkURL(cfg, tok), Status: snap.Status,
			Stage: customerStage(snap.Status), NextAction: NextAction{Type: nextActionType(snap.Status)}, Totals: totalsLabelled(snap, taxLabel), Outcome: outcome}
		if online {
			orderID = snap.ID
			return s.st.insertOnline(tctx, tx, newOnline(cur, snap, choice, holdRef, ownHold, res.StatusURL, now))
		}
		return nil
	})
	if replay {
		return s.replay(ctx, l, cfg, phoneHMAC)
	}
	if err != nil {
		if isBusinessRejection(err) {
			return s.reject(ctx, l, cust, meta, err)
		}
		return SubmitResult{}, err
	}
	s.submits.WithLabelValues(res.Outcome).Inc()
	if online { // the order exists (a draft holding its stock): open the payment and send the customer to it
		if _, _, err := s.ensureAttempt(actx, tenantID, orderID, cfg, false); err != nil {
			s.d.Log.Warn("checkout: online payment not opened at submit; the status page offers a retry", "order", orderID, "err", err)
		}
		if st, err := s.statusFor(ctx, tenantID, orderID, cfg); err == nil {
			res.Status, res.Stage, res.NextAction, res.Totals, res.Payment = st.Status, st.Stage, st.NextAction, st.Totals, st.Payment
		}
	}
	return res, nil
}

// isBusinessRejection reports errors that mean "the order system said no" (as opposed to our own failure
// or a dead link, which are not submissions worth recording).
func isBusinessRejection(err error) bool {
	ae, ok := apperr.As(err)
	if !ok {
		return false
	}
	switch ae.Code {
	case errLinkExpired.Code, errLinkRevoked.Code, errLinkNotFound.Code:
		return false
	}
	switch ae.Kind {
	case apperr.KindInvalid, apperr.KindConflict, apperr.KindUnprocessable, apperr.KindNotFound:
		return true
	}
	return false
}

// place creates the order (cart links) or confirms the draft (order links) inside the submit transaction.
func (s *service) place(ctx context.Context, orders contracts.Orders, l Link, picks []pickedLine, cust customerDetails,
	contactID *uuid.UUID, choice PaymentOption) (contracts.OrderSnapshot, string, error) {
	if l.Kind == KindOrder {
		o, err := orders.GetOrder(ctx, l.TenantID, *l.OrderID)
		if err != nil {
			return o, "", err
		}
		if o.Status != contracts.StatusDraft {
			return o, "", apperr.Unprocessable("order_not_draft", "this order has already been confirmed")
		}
		if o.Customer.Phone == "" && !cust.International { // optional outside Bangladesh (BUG-0490)
			return o, "", errOrderPhoneMissing
		}
		if !cust.Pickup { // a pickup draft is collected: no address to confirm
			if o, err = orders.UpdateShippingAddress(ctx, l.TenantID, o.ID, cust.Address, "customer confirmed the address on the checkout page"); err != nil {
				return o, "", err
			}
		}
		o, err = orders.Transition(ctx, l.TenantID, o.ID, contracts.StatusPendingVerification, "customer confirmed via checkout link")
		return o, OutcomeUpdated, err
	}
	method := cust.PaymentMethod
	if choice.Method != "" {
		method = salesPaymentMethod(choice)
	}
	in, opts := quoteInput(l, picks, cust.Address.District, method, cust.VoucherCode)
	in.DeliveryMethod = cust.deliveryMethod()
	opts.ReservationRef = l.ReservationRef // a live link adopts its stock lock instead of reserving twice
	in.IdempotencyKey = "checkout:" + l.ID.String()
	in.ContactID = contactID
	in.Customer = contracts.Customer{Name: cust.Name, Phone: cust.Phone}
	in.ShippingAddress = cust.Address
	in.Notes = cust.Note
	in.Submit = true
	snap, err := orders.CreateOrderWith(ctx, l.TenantID, in, opts)
	return snap, OutcomeCreated, err
}

// checkExpectedPrices rejects a submit whose page showed a price that has since changed (seasonal prices flip at
// midnight). The price that counts is the catalog's for a cart, and the draft's own line price for a draft order
// (confirming it keeps that price).
func (s *service) checkExpectedPrices(ctx context.Context, tenantID uuid.UUID, picks []pickedLine, draft *contracts.OrderSnapshot) error {
	var cat contracts.Catalog
	for i, p := range picks {
		if p.ExpectedUnitPrice == nil {
			continue
		}
		if draft != nil {
			if p.Index < 0 || p.Index >= len(draft.Lines) {
				continue
			}
			if want := draft.Lines[p.Index].UnitPrice.Minor; want != *p.ExpectedUnitPrice {
				return apperr.Unprocessable("price_changed", "the price of an item changed while you were checking out").
					WithMeta("product_id", p.ProductID).WithMeta("unit_price_minor", want).WithMeta("line", i)
			}
			continue
		}
		if cat == nil {
			c, err := s.catalog()
			if err != nil {
				return err
			}
			cat = c
		}
		q, err := cat.QuotePrice(ctx, tenantID, p.ProductID, s.now())
		if err != nil {
			if apperr.IsNotFound(err) {
				return apperr.Unprocessable("product_unavailable", "an item on this page is no longer sold")
			}
			return err
		}
		if q.Price.Minor != *p.ExpectedUnitPrice {
			return apperr.Unprocessable("price_changed", "the price of an item changed while you were checking out").
				WithMeta("product_id", p.ProductID).WithMeta("unit_price_minor", q.Price.Minor).WithMeta("line", i)
		}
	}
	return nil
}

// resolveContact links the submission to a CRM contact: the link's contact (merged by phone when it had
// none), else the contact for the phone. crm problems never block an order.
func (s *service) resolveContact(ctx context.Context, l Link, c customerDetails) *uuid.UUID {
	crm, ok := s.contacts()
	if !ok || !strings.HasPrefix(c.Phone, "+880") {
		// no phone (optional outside Bangladesh) or an international one: crm keys contacts by a Bangladeshi mobile
		// (contracts.NormalizePhone), so the order keeps the customer snapshot and the link's own contact (BUG-0490)
		return l.ContactID
	}
	if l.ContactID != nil {
		ct, err := crm.GetContact(ctx, l.TenantID, *l.ContactID)
		switch {
		case err != nil:
			s.d.Log.Warn("checkout: link contact lookup failed", "err", err)
		case ct.Phone == c.Phone:
			id := ct.ID
			return &id
		case ct.Phone == "" && len(ct.Identities) > 0:
			id0 := ct.Identities[0]
			merged, err := crm.UpsertByChannelIdentity(ctx, l.TenantID, id0.Channel, id0.ExternalID,
				contracts.Profile{Name: c.Name, Phone: c.Phone, AccountID: id0.AccountID})
			if err == nil {
				id := merged.ID
				return &id
			}
			s.d.Log.Warn("checkout: could not attach the phone to the chat contact", "err", err)
		}
	}
	addr := c.Address
	ct, err := crm.UpsertByPhone(ctx, l.TenantID, contracts.UpsertContactInput{Phone: c.Phone, Name: c.Name, Address: &addr, Source: orderChannel(l)})
	if err != nil {
		s.d.Log.Warn("checkout: contact upsert failed; the order keeps the customer snapshot only", "err", err)
		return l.ContactID
	}
	id := ct.ID
	return &id
}

// shownPayload is what the dispute record keeps: lines, prices and totals as ordered, the district and the
// payment choice; no phone number, no street address, no name.
func shownPayload(snap contracts.OrderSnapshot, cust customerDetails, meta reqMeta, l Link) json.RawMessage {
	b, _ := json.Marshal(map[string]any{
		"lines": orderLines(snap), "totals": totalsOf(snap), "district": cust.Address.District, "payment_method": cust.PaymentMethod,
		"delivery_method": cust.deliveryMethod(), "city": cust.Address.City, "region": cust.Address.Region, "country": cust.Address.Country,
		"voucher_used": cust.VoucherCode != "", "note_present": cust.Note != "", "client": clientClass(meta.UserAgent),
		"link_purpose": l.Purpose, "order_status": snap.Status,
	})
	return b
}

// reject records a refused submission (own transaction; the order transaction rolled back) and returns err.
func (s *service) reject(ctx context.Context, l Link, cust customerDetails, meta reqMeta, err error) (SubmitResult, error) {
	code := "rejected"
	if ae, ok := apperr.As(err); ok {
		code = ae.Code
	}
	now := s.now()
	payload, _ := json.Marshal(map[string]any{"district": cust.Address.District, "payment_method": cust.PaymentMethod, "voucher_used": cust.VoucherCode != "",
		"delivery_method": cust.deliveryMethod(), "city": cust.Address.City, "region": cust.Address.Region, "country": cust.Address.Country,
		"client": clientClass(meta.UserAgent), "link_purpose": l.Purpose, "message": rejectMessage(err)})
	sub := Submission{ID: ids.New(), LinkID: l.ID, Outcome: OutcomeRejected, RejectCode: code, PaymentMethod: cust.PaymentMethod, IP: meta.IP,
		UserAgent: truncateRunes(meta.UserAgent, maxUserAgent), Payload: payload, SubmittedAt: now,
		PhoneHMAC: s.phoneFingerprint(cust.Phone)}
	rerr := s.d.DB.InTenantTx(ctx, l.TenantID, func(tx pgx.Tx) error {
		if err := s.st.insertSubmission(ctx, tx, l.TenantID, sub); err != nil {
			return err
		}
		return s.publish(ctx, tx, l.TenantID, EventSubmissionReceived, sub.ID, submissionData{linkContext: contextOf(l), SubmissionID: sub.ID, LinkJTI: l.ID, eventPurpose: purposeOf(l.Purpose),
			Channel: string(l.Channel), Outcome: OutcomeRejected, RejectCode: code, PaymentMethod: cust.PaymentMethod, At: now})
	})
	if rerr != nil {
		s.d.Log.Warn("checkout: could not record a rejected submission", "err", rerr, "link", l.ID)
	} else {
		s.submits.WithLabelValues(OutcomeRejected).Inc()
	}
	return SubmitResult{}, err
}

func rejectMessage(err error) string {
	if ae, ok := apperr.As(err); ok {
		return truncateRunes(ae.Message, 300)
	}
	return ""
}

// phoneFingerprint is the submission's phone_hmac: "" when the customer gave no phone (optional outside Bangladesh,
// BUG-0490), never the fingerprint of an empty number (which every phone-less submission would share).
func (s *service) phoneFingerprint(e164 string) string {
	if e164 == "" {
		return ""
	}
	return contracts.PhoneHMAC(s.d.Config.PIIPepper, e164)
}

// replay answers a submit on a link that already produced an order: the same customer (same phone) gets
// the same answer (flaky networks, double taps); anyone else gets 409 link_used. An order placed without a phone
// (outside Bangladesh, BUG-0490) has no fingerprint to compare, so whoever holds the link gets its answer.
func (s *service) replay(ctx context.Context, l Link, cfg Settings, phoneHMAC string) (SubmitResult, error) {
	var sub Submission
	var statusLink Link
	var haveStatus bool
	err := s.d.DB.InTenantReadTx(ctx, l.TenantID, func(tx pgx.Tx) error {
		var ok bool
		var err error
		if sub, ok, err = s.st.acceptedSubmission(ctx, tx, l.ID); err != nil || !ok {
			if err == nil {
				err = apperr.Conflict("link_used", "this link has already been used")
			}
			return err
		}
		orderID := sub.OrderID
		if orderID == nil {
			orderID = l.OrderID
		}
		statusLink, haveStatus, err = s.st.liveStatusLink(ctx, tx, l.ID, orderID, s.now())
		return err
	})
	if err != nil {
		return SubmitResult{}, err
	}
	if sub.PhoneHMAC != "" && sub.PhoneHMAC != phoneHMAC {
		return SubmitResult{}, apperr.Conflict("link_used", "this link has already been used")
	}
	res := SubmitResult{OrderNumber: sub.OrderNumber, Outcome: sub.Outcome, Replayed: true, NextAction: NextAction{Type: NextNone}}
	if haveStatus {
		tok := s.sign.Token(statusLink.ID, l.TenantID, statusLink.ExpiresAt)
		res.PublicStatusToken, res.StatusURL = tok, s.linkURL(cfg, tok)
	}
	if sub.OrderID != nil {
		if st, err := s.statusFor(ctx, l.TenantID, *sub.OrderID, cfg); err == nil {
			res.Status, res.Stage, res.NextAction, res.Totals, res.Payment = st.Status, st.Stage, st.NextAction, st.Totals, st.Payment
		}
	}
	return res, nil
}

// submittedInfo is the "already ordered" block of GET link.
func (s *service) submittedInfo(ctx context.Context, l Link, cfg Settings) (*SubmittedInfo, error) {
	info := &SubmittedInfo{}
	err := s.d.DB.InTenantReadTx(ctx, l.TenantID, func(tx pgx.Tx) error {
		sub, ok, err := s.st.acceptedSubmission(ctx, tx, l.ID)
		if err != nil {
			return err
		}
		if ok {
			info.OrderNumber, info.Outcome, info.SubmittedAt = sub.OrderNumber, sub.Outcome, sub.SubmittedAt
		} else if l.SubmittedAt != nil {
			info.SubmittedAt = *l.SubmittedAt
		}
		orderID := l.OrderID
		if ok && sub.OrderID != nil {
			orderID = sub.OrderID
		}
		st, found, err := s.st.liveStatusLink(ctx, tx, l.ID, orderID, s.now())
		if err != nil {
			return err
		}
		if found {
			tok := s.sign.Token(st.ID, l.TenantID, st.ExpiresAt)
			info.PublicStatusToken, info.StatusURL = tok, s.linkURL(cfg, tok)
		}
		return nil
	})
	return info, err
}

// ---------------------------------------------------------------------------------------------------
// Order status
// ---------------------------------------------------------------------------------------------------

// OrderStatus answers GET /public/v1/checkout/orders/{status_token}/status.
func (s *service) OrderStatus(ctx context.Context, token string) (PublicStatus, error) {
	r, err := s.resolve(ctx, token, resolveOpts{AllowSubmitted: true, UsedAfterExpiry: true})
	if err != nil {
		return PublicStatus{}, err
	}
	l := r.Link
	ok := l.OrderID != nil && (l.Purpose == PurposeOrderStatus || l.Purpose == PurposeAdvanceFee ||
		(l.Submittable() && l.State(s.now()) == StateSubmitted))
	if !ok {
		return PublicStatus{}, errLinkNotFound
	}
	return s.statusFor(ctx, l.TenantID, *l.OrderID, r.Cfg)
}

// statusFor builds the customer-facing status of an order.
func (s *service) statusFor(ctx context.Context, tenantID, orderID uuid.UUID, cfg Settings) (PublicStatus, error) {
	orders, err := s.orders()
	if err != nil {
		return PublicStatus{}, err
	}
	o, err := orders.GetOrder(ctx, tenantID, orderID)
	if err != nil {
		if apperr.IsNotFound(err) {
			return PublicStatus{}, errLinkNotFound
		}
		return PublicStatus{}, err
	}
	st := PublicStatus{OrderNumber: o.Number, Status: o.Status, Stage: customerStage(o.Status), PollAfterSeconds: pollAfter(o.Status, cfg.StatusPollSeconds),
		PaymentMethod: o.PaymentMethod, Totals: s.totals(ctx, tenantID, o), Lines: orderLines(o), DeliveryDistrict: o.ShippingAddress.District,
		PlacedAt: o.CreatedAt, UpdatedAt: o.UpdatedAt, NextAction: NextAction{Type: nextActionType(o.Status)}}
	if a := o.ShippingAddress; !a.IsBangladeshi() || o.DeliveryMethod == contracts.DeliveryPickup {
		st.DeliveryMethod, st.DeliveryCity, st.DeliveryRegion, st.DeliveryCountry = o.DeliveryMethod, a.City, a.Region, a.Country
	}
	if o.ConfirmedAt != nil {
		st.PlacedAt = *o.ConfirmedAt
	}
	if o.TrackingID != "" {
		st.Tracking = &Tracking{Courier: o.Courier, TrackingID: o.TrackingID}
	}
	if st.NextAction.Type == NextPayAdvance {
		s.fillAdvance(ctx, tenantID, orderID, cfg, &st.NextAction)
	}
	s.fillOnline(ctx, tenantID, o, cfg, &st)
	return st, nil
}

// fillAdvance adds the payment link and amount of the order's live advance-fee link (issued by shield). When
// every advance link of the order has lapsed (expired, revoked or used without the order moving on) the
// action becomes advance_expired: there is nothing the customer can pay; shield's advance_fee_expired_action
// hands the order to the shop. No link at all yet means shield is still issuing it: pay_advance without a URL
// (the page polls).
func (s *service) fillAdvance(ctx context.Context, tenantID, orderID uuid.UUID, cfg Settings, na *NextAction) {
	var ls []Link
	var any int
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		if ls, err = s.st.activeByRef(ctx, tx, refFilter{OrderID: &orderID, Purposes: []string{PurposeAdvanceFee}}, s.now(), false); err != nil || len(ls) > 0 {
			return err
		}
		any, err = s.st.linkCountFor(ctx, tx, orderID, []string{PurposeAdvanceFee})
		return err
	})
	if err != nil {
		return
	}
	if len(ls) == 0 {
		if any > 0 {
			na.Type = NextAdvanceExpired
		}
		return
	}
	l := ls[0]
	na.PaymentURL = s.linkURL(cfg, s.sign.Token(l.ID, tenantID, l.ExpiresAt))
	na.AmountMinor, na.Currency = l.AmountMinor, l.Currency
	exp := l.ExpiresAt
	na.ExpiresAt = &exp
}

func orderLines(o contracts.OrderSnapshot) []PublicOrderLine {
	out := make([]PublicOrderLine, 0, len(o.Lines))
	for _, ln := range o.Lines {
		total := ln.LineTotal.Minor
		if sub, err := ln.Line.Subtotal(); err == nil {
			total = sub.Minor
		}
		out = append(out, PublicOrderLine{ProductID: ln.ProductID, SKU: ln.SKU, Name: ln.Name, Qty: ln.Qty, UnitPriceMinor: ln.UnitPrice.Minor, LineTotalMinor: total})
	}
	return out
}

// totals are totalsOf with the workspace's tax label (the regime of its country pack, taxpack: tax is country-locked).
// It reads the workspace profile through a port (its own DB connection): never call it inside a transaction — use
// taxLabel before the transaction and totalsLabelled inside.
func (s *service) totals(ctx context.Context, tenantID uuid.UUID, o contracts.OrderSnapshot) PublicOrderTotals {
	return totalsLabelled(o, s.taxLabel(ctx, tenantID))
}

// taxLabel names the tax of the workspace's country-locked regime ("VAT", "GST", "" when unconfigured).
func (s *service) taxLabel(ctx context.Context, tenantID uuid.UUID) string {
	return taxpack.For(s.pack(ctx, tenantID).Country).TaxName
}

// totalsLabelled is totalsOf with a tax label resolved beforehand (pure: safe inside a transaction).
func totalsLabelled(o contracts.OrderSnapshot, taxLabel string) PublicOrderTotals {
	t := totalsOf(o)
	t.TaxLabel = taxLabel
	return t
}

func totalsOf(o contracts.OrderSnapshot) PublicOrderTotals {
	var items, count int64
	for _, l := range orderLines(o) {
		items += l.LineTotalMinor
		count += l.Qty.Whole()
	}
	t := o.Totals
	cur := o.Currency
	if cur == "" {
		cur = money.DefaultCurrency
	}
	return PublicOrderTotals{Currency: cur, ItemCount: count, ItemsMinor: items, DiscountMinor: t.Discount.Minor, TaxMinor: t.Tax.Minor,
		TaxIncluded: items-t.Discount.Minor+t.Delivery.Minor == t.Total.Minor, DeliveryMinor: t.Delivery.Minor, TotalMinor: t.Total.Minor,
		PaidMinor: t.Paid.Minor, DueMinor: t.Due.Minor}
}
