package checkout

import (
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/addressform"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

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
