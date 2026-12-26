package commerce

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/platform/money"
)

// Normalised types every adapter maps into (ADR-0025 §1). JSON uses snake_case; money is money.Amount.

// Cursor is an opaque pagination / sync position chosen by the adapter ("" = from the beginning). connect stores
// it per connection and stream and passes it back unchanged.
type Cursor string

// Page is one page of results; Next is the cursor to continue from (also returned when !HasMore, so a sync can
// resume from the last position later).
type Page[T any] struct {
	Items   []T    `json:"items"`
	Next    Cursor `json:"next"`
	HasMore bool   `json:"has_more"`
}

// AccountInfo describes the connected shop / seller account.
type AccountInfo struct {
	ExternalID string `json:"external_id"`
	Name       string `json:"name"`
	Domain     string `json:"domain,omitempty"`
	Currency   string `json:"currency,omitempty"`
	Country    string `json:"country,omitempty"`
	Timezone   string `json:"timezone,omitempty"`
}

// Listing statuses.
const (
	ListingActive   = "active"
	ListingPaused   = "paused" // not purchasable (draft / inactive / out of stock override)
	ListingDraft    = "draft"
	ListingArchived = "archived"
)

// Image is a listing image (public https URL).
type Image struct {
	URL string `json:"url"`
	Alt string `json:"alt,omitempty"`
}

// Variant is one purchasable unit of a listing (a size/colour; a listing without options has one variant).
type Variant struct {
	ExternalID      string            `json:"external_id"`
	InventoryItemID string            `json:"inventory_item_id,omitempty"` // Shopify inventory item, Amazon FNSKU, ...
	SKU             string            `json:"sku,omitempty"`
	Barcode         string            `json:"barcode,omitempty"` // GTIN / EAN / UPC
	Title           string            `json:"title,omitempty"`
	Options         map[string]string `json:"options,omitempty"`
	Price           money.Amount      `json:"price"`
	CompareAt       *money.Amount     `json:"compare_at,omitempty"`
	Available       *int64            `json:"available,omitempty"` // channel-side quantity when the platform reports it
	// ChannelHeld: the channel holds this variant's stock in its own warehouse (Amazon FBA, Daraz FBD). owletly
	// never pushes a quantity to it (the channel's count is the truth there).
	ChannelHeld bool `json:"channel_held,omitempty"`
}

// Listing is a product as the channel shows it.
type Listing struct {
	ExternalID  string    `json:"external_id"`
	Title       string    `json:"title"`
	Description string    `json:"description,omitempty"`
	Status      string    `json:"status"`
	Images      []Image   `json:"images,omitempty"`
	Variants    []Variant `json:"variants"`
	URL         string    `json:"url,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
	// Issues are the channel's review findings on the listing (Google Merchant Center disapprovals, Meta catalog
	// rejections): connect stores them on the listing links and shows them to the owner.
	Issues []ListingIssue `json:"issues,omitempty"`
}

// IssueSeverity is one of the listing issue severities below.
type IssueSeverity = string

// Listing issue severities.
const (
	IssueDisapproved IssueSeverity = "disapproved" // the listing is not shown
	IssueDemoted     IssueSeverity = "demoted"     // shown with reduced reach
	IssueWarning     IssueSeverity = "warning"     // informational
)

// ListingIssue is one channel finding on a listing (or one of its variants).
type ListingIssue struct {
	ExternalVariantID string        `json:"external_variant_id,omitempty"` // "" = the whole listing
	Code              string        `json:"code"`
	Severity          IssueSeverity `json:"severity"` // IssueDisapproved | IssueDemoted | IssueWarning
	Attribute         string        `json:"attribute,omitempty"`
	Message           string        `json:"message"`
	Resolution        string        `json:"resolution,omitempty"`
	Countries         []string      `json:"countries,omitempty"`
}

// ListingQuery pages through the channel's listings.
type ListingQuery struct {
	Cursor       Cursor
	Limit        int
	UpdatedSince *time.Time
}

// VariantInput is a variant to create or update. Ref is owletly's product id (stored as a metafield / seller SKU
// where the platform allows) so a retried create finds the existing variant.
type VariantInput struct {
	ExternalID string            `json:"external_id,omitempty"`
	Ref        string            `json:"ref"`
	SKU        string            `json:"sku"`
	Barcode    string            `json:"barcode,omitempty"`
	Title      string            `json:"title,omitempty"`
	Options    map[string]string `json:"options,omitempty"`
	Price      money.Amount      `json:"price"`
	CompareAt  *money.Amount     `json:"compare_at,omitempty"`
	Quantity   *int64            `json:"quantity,omitempty"` // initial available (nil = leave to the inventory push)
	// Attributes are channel-specific SKU attributes (Daraz package_weight / package_length, colour family, ...).
	Attributes map[string]string `json:"attributes,omitempty"`
	// CheckoutURL is this variant's own landing link (added 2026-12-04): platforms with a landing link (Meta catalog,
	// Google) prefer it over ListingInput.CheckoutURL, so a buyer who picked a size lands on that size.
	CheckoutURL string `json:"checkout_url,omitempty"`
}

// ListingInput creates (ExternalID "") or updates a listing. Ref is owletly's template / standalone product id.
type ListingInput struct {
	ExternalID  string         `json:"external_id,omitempty"`
	Ref         string         `json:"ref"`
	Title       string         `json:"title"`
	Description string         `json:"description,omitempty"`
	Status      string         `json:"status,omitempty"` // default active
	Images      []Image        `json:"images,omitempty"`
	Variants    []VariantInput `json:"variants"`
	// CheckoutURL is the product's landing / offsite checkout link: the shop's owletly checkout link for the
	// product (connect fills it for platforms whose Profile.LandingLink is set: Meta catalog, Google Merchant Center).
	CheckoutURL string `json:"checkout_url,omitempty"`
	// Category is the channel's category id for this product (Daraz primary category, Google product category, Meta
	// category); "" = the adapter keeps the listing's current category (and cannot create a product that needs one).
	Category string `json:"category,omitempty"`
	// Attributes are channel-specific product attributes (Daraz brand / warranty_type / short_description, Amazon
	// asin, Google condition, ...); keys follow the channel's own names. The AI listing writer may fill them.
	Attributes map[string]string `json:"attributes,omitempty"`
}

// Validate checks the input shape (adapters may add platform limits).
func (in ListingInput) Validate() error {
	if strings.TrimSpace(in.Title) == "" {
		return errors.New("listing title is required")
	}
	if len(in.Variants) == 0 {
		return errors.New("a listing needs at least one variant")
	}
	seen := map[string]bool{}
	for i, v := range in.Variants {
		if strings.TrimSpace(v.SKU) == "" && strings.TrimSpace(v.Ref) == "" {
			return fmt.Errorf("variants[%d]: sku or ref is required", i)
		}
		if v.Price.Minor < 0 {
			return fmt.Errorf("variants[%d]: price must not be negative", i)
		}
		k := v.Ref + "|" + v.SKU
		if seen[k] {
			return fmt.Errorf("variants[%d]: duplicate variant", i)
		}
		seen[k] = true
	}
	return nil
}

// InventoryUpdate sets the available quantity of an external variant at a channel location ("" = the default
// location). Available is never negative.
type InventoryUpdate struct {
	ExternalVariantID string `json:"external_variant_id"`
	InventoryItemID   string `json:"inventory_item_id,omitempty"`
	LocationID        string `json:"location_id,omitempty"`
	Available         int64  `json:"available"`
}

// InventoryResult is the outcome of one update (Error "" = applied).
type InventoryResult struct {
	ExternalVariantID string `json:"external_variant_id"`
	Available         int64  `json:"available"`
	Error             string `json:"error,omitempty"`
	Permanent         bool   `json:"permanent,omitempty"` // the channel refused it for good (unknown variant, listing removed)
	// ChannelHeld: the channel holds this variant's stock (Amazon FBA): nothing was written; connect marks the link
	// and stops pushing to it.
	ChannelHeld bool `json:"channel_held,omitempty"`
}

// InventoryLevel is channel-held stock (inventory.read, e.g. Amazon FBA).
type InventoryLevel struct {
	ExternalVariantID string    `json:"external_variant_id"`
	LocationID        string    `json:"location_id,omitempty"`
	Available         int64     `json:"available"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// Order statuses (normalised).
const (
	OrderPending    = "pending"    // placed, not paid / not confirmed yet
	OrderPaid       = "paid"       // paid on the channel (or COD confirmed), ready to fulfil
	OrderProcessing = "processing" // packed / ready to ship
	OrderShipped    = "shipped"
	OrderDelivered  = "delivered"
	OrderCancelled  = "cancelled"
	OrderReturned   = "returned"
	OrderRefunded   = "refunded"
)

// Payment statuses (normalised).
const (
	PaymentPending  = "pending"
	PaymentPaid     = "paid"
	PaymentCOD      = "cod" // collected on delivery (by the channel's logistics or the merchant's courier)
	PaymentRefunded = "refunded"
	PaymentPartRef  = "partially_refunded"
)

// Customer is the buyer as the channel shares it (minimised: Masked when the platform withholds PII).
type Customer struct {
	ExternalID     string `json:"external_id,omitempty"`
	Name           string `json:"name,omitempty"`
	Email          string `json:"email,omitempty"`
	Phone          string `json:"phone,omitempty"`
	MarketingOptIn bool   `json:"marketing_opt_in"`
	Masked         bool   `json:"masked"` // PII withheld (Amazon without the restricted role, ...)
}

// Address is a shipping address as the channel gives it.
type Address struct {
	Name       string `json:"name,omitempty"`
	Line1      string `json:"line1,omitempty"`
	Line2      string `json:"line2,omitempty"`
	Area       string `json:"area,omitempty"`
	City       string `json:"city,omitempty"`
	District   string `json:"district,omitempty"`
	Region     string `json:"region,omitempty"`
	PostCode   string `json:"post_code,omitempty"`
	Country    string `json:"country,omitempty"` // ISO 3166-1 alpha-2
	Phone      string `json:"phone,omitempty"`
	IsComplete bool   `json:"-"`
}

// ExternalLine is one order line.
type ExternalLine struct {
	ExternalLineID    string       `json:"external_line_id"`
	ExternalListingID string       `json:"external_listing_id,omitempty"`
	ExternalVariantID string       `json:"external_variant_id"`
	SKU               string       `json:"sku,omitempty"`
	Title             string       `json:"title,omitempty"`
	Quantity          int64        `json:"quantity"`
	UnitPrice         money.Amount `json:"unit_price"`
	Discount          money.Amount `json:"discount"` // total line discount
}

// Fulfillment is a shipment of (part of) an order.
type Fulfillment struct {
	ExternalID      string `json:"external_id"`
	ExternalOrderID string `json:"external_order_id"`
	Status          string `json:"status"` // pending | shipped | delivered | cancelled
	Carrier         string `json:"carrier,omitempty"`
	TrackingNumber  string `json:"tracking_number,omitempty"`
	TrackingURL     string `json:"tracking_url,omitempty"`
	ByChannel       bool   `json:"by_channel"` // the channel's own logistics shipped it
	// LabelRef is the channel's shipping-label / package reference (Daraz package id) for the owner to print the
	// label in the seller centre.
	LabelRef  string    `json:"label_ref,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// ExternalOrder is an order placed on a channel.
type ExternalOrder struct {
	ExternalID    string `json:"external_id"`
	Number        string `json:"number"`
	Status        string `json:"status"`
	PaymentStatus string `json:"payment_status"`
	// PaymentMethod as the channel names it ("shopify_payments", "cod", "daraz_wallet", ...).
	PaymentMethod string `json:"payment_method,omitempty"`
	// PlatformCollected: the channel collects (or collected) the buyer's money; owletly records it, never holds it.
	PlatformCollected bool           `json:"platform_collected"`
	Currency          string         `json:"currency"`
	Lines             []ExternalLine `json:"lines"`
	Shipping          money.Amount   `json:"shipping"`
	Discount          money.Amount   `json:"discount"` // order-level discount
	Tax               money.Amount   `json:"tax"`
	Total             money.Amount   `json:"total"`
	// ChannelFee is what the channel keeps from this order's money before it reaches the merchant's balance (Whop's
	// per-payment fee, Shopify Payments transaction fees when the order reports them). connect books it per order
	// (Dr platform fees / Cr the connection's clearing account) once the money is recorded. A payout that reports the
	// same fee again must carry it as a PayoutFee line with this order's ExternalOrderID (connect nets it out).
	ChannelFee      money.Amount `json:"channel_fee"`
	Customer        Customer     `json:"customer"`
	ShippingAddress Address      `json:"shipping_address"`
	// FulfilledByChannel: the channel ships it (FBA, Daraz delivery); owletly does not book a courier.
	FulfilledByChannel bool          `json:"fulfilled_by_channel"`
	Fulfillments       []Fulfillment `json:"fulfillments,omitempty"`
	Note               string        `json:"note,omitempty"`
	CancelReason       string        `json:"cancel_reason,omitempty"`
	PlacedAt           time.Time     `json:"placed_at"`
	UpdatedAt          time.Time     `json:"updated_at"`
	// Test: the channel marks it a test order (Shopify order.test: Bogus Gateway, test mode, development stores).
	// connect never imports one (2026-12-05 review: test orders reserved stock and booked revenue).
	Test bool `json:"test,omitempty"`
	// LinesIncomplete: the adapter could not read every line of the order (Validate refuses it; nothing is balanced
	// into shipping or discount to make a partial order add up).
	LinesIncomplete bool `json:"lines_incomplete,omitempty"`
	// TaxRemittedByChannel: the order's tax is collected and remitted by the marketplace (Amazon marketplace
	// facilitator / deemed-supplier tax). It is not the merchant's tax and never reaches the merchant: Tax is 0, the
	// amounts (lines, shipping, Total) exclude it and ChannelRemittedTax records it (RemitTax). connect imports such
	// an order untaxed (2026-12-05 review: US sales tax was booked as the merchant's VAT output and the withheld
	// amount was expensed again from the payout).
	TaxRemittedByChannel bool `json:"tax_remitted_by_channel,omitempty"`
	// NoticeVersion is the Owletly shopper fraud-check notice version the buyer was shown at the channel's checkout
	// (WooCommerce: order meta _owletly_network_notice_version, written by the snippet of GET /v1/shield/network-notice;
	// D-1686). "" = no record.
	NoticeVersion      string       `json:"notice_version,omitempty"`
	ChannelRemittedTax money.Amount `json:"channel_remitted_tax,omitempty"`
	// Refunded is what the channel has paid back to the buyer so far (cumulative; partial and full refunds), when the
	// channel reports it (Shopify totalRefundedSet, WooCommerce refunds, Whop refunded_amount). 0 = none or not
	// reported. connect books the part not booked yet against the connection's clearing account (2026-12-05 review:
	// partial refunds were never booked and stayed in clearing).
	Refunded money.Amount `json:"refunded,omitempty"`
}

// RemitTax marks the order's tax as the channel's to collect and remit (the order is outside the merchant's own tax,
// even without any tax on it) and takes it out of the amounts the merchant is owed. A tax added on top (exclusive)
// leaves the lines as they are; a tax inside the prices (inclusive) is taken out of the lines and the shipping in
// proportion to their amounts (largest remainder). Idempotent; a tax that does not fit the amounts is left as the
// merchant's.
func (o *ExternalOrder) RemitTax() {
	if o.TaxRemittedByChannel {
		return
	}
	tax := o.Tax.Minor
	cur := o.Currency
	if tax <= 0 {
		o.TaxRemittedByChannel, o.ChannelRemittedTax = true, money.New(0, cur)
		return
	}
	if !o.TaxInclusive() {
		o.Total = money.New(max(o.Total.Minor-tax, 0), cur)
	} else {
		weights := make([]int64, 0, len(o.Lines)+1)
		sum := int64(0)
		for _, l := range o.Lines {
			w := max(l.UnitPrice.Minor*l.Quantity-l.Discount.Minor, 0)
			weights = append(weights, w)
			sum += w
		}
		weights = append(weights, max(o.Shipping.Minor, 0))
		sum += max(o.Shipping.Minor, 0)
		if sum < tax {
			return
		}
		parts, err := money.New(tax, cur).Allocate(weights...)
		if err != nil {
			return
		}
		for i := range o.Lines {
			l := &o.Lines[i]
			share := parts[i].Minor
			if share == 0 || l.Quantity <= 0 {
				continue
			}
			gross := l.UnitPrice.Minor*l.Quantity - share // what the line sells for without the tax, before its discount
			unit := (gross + l.Quantity - 1) / l.Quantity
			l.UnitPrice = money.New(unit, cur)
			l.Discount = money.New(l.Discount.Minor+unit*l.Quantity-gross, cur)
		}
		o.Shipping = money.New(o.Shipping.Minor-parts[len(parts)-1].Minor, cur)
		if o.Total.Minor > 0 {
			o.Total = money.New(o.Total.Minor-tax, cur)
		}
	}
	o.TaxRemittedByChannel, o.ChannelRemittedTax, o.Tax = true, money.New(tax, cur), money.New(0, cur)
}

// Validate checks that the order adds up (lines − discount + shipping + tax = total, when the channel reports a
// total) and has the identifiers connect needs.
func (o ExternalOrder) Validate() error {
	if strings.TrimSpace(o.ExternalID) == "" {
		return errors.New("order without external id")
	}
	if len(o.Lines) == 0 {
		return errors.New("order without lines")
	}
	if o.LinesIncomplete {
		return errors.New("the channel returned only part of the order's lines")
	}
	sum := int64(0)
	for i, l := range o.Lines {
		if l.Quantity <= 0 {
			return fmt.Errorf("lines[%d]: quantity must be positive", i)
		}
		if strings.TrimSpace(l.ExternalVariantID) == "" && strings.TrimSpace(l.SKU) == "" {
			return fmt.Errorf("lines[%d]: variant id or sku required", i)
		}
		if l.UnitPrice.Minor < 0 || l.Discount.Minor < 0 {
			return fmt.Errorf("lines[%d]: negative amount", i)
		}
		sum += l.UnitPrice.Minor*l.Quantity - l.Discount.Minor
	}
	if o.Total.Minor > 0 {
		want := sum - o.Discount.Minor + o.Shipping.Minor + o.Tax.Minor
		if want != o.Total.Minor && sum-o.Discount.Minor+o.Shipping.Minor != o.Total.Minor { // tax-inclusive channels
			return fmt.Errorf("order total %d does not add up (lines %d − discount %d + shipping %d + tax %d)",
				o.Total.Minor, sum, o.Discount.Minor, o.Shipping.Minor, o.Tax.Minor)
		}
	}
	if o.Tax.Minor < 0 || o.ChannelFee.Minor < 0 {
		return errors.New("tax and channel fee must not be negative")
	}
	if o.Total.Minor > 0 && o.ChannelFee.Minor > o.Total.Minor {
		return fmt.Errorf("channel fee %d exceeds the order total %d", o.ChannelFee.Minor, o.Total.Minor)
	}
	return nil
}

// TaxInclusive reports whether the channel's line prices include the order's tax (lines − discount + shipping =
// total): tax-inclusive channels report the tax they contain; exclusive ones add it on top.
func (o ExternalOrder) TaxInclusive() bool {
	if o.Tax.Minor <= 0 || o.Total.Minor <= 0 {
		return true
	}
	sum := int64(0)
	for _, l := range o.Lines {
		sum += l.UnitPrice.Minor*l.Quantity - l.Discount.Minor
	}
	return sum-o.Discount.Minor+o.Shipping.Minor == o.Total.Minor
}

// OrderQuery lists orders created or updated after the cursor.
type OrderQuery struct {
	Cursor Cursor
	Limit  int
}

// FulfillmentInput marks (part of) an order shipped. Ref makes it idempotent (a retry returns the same fulfillment).
type FulfillmentInput struct {
	ExternalOrderID string   `json:"external_order_id"`
	LineIDs         []string `json:"line_ids,omitempty"` // empty = every unfulfilled line
	Carrier         string   `json:"carrier"`
	TrackingNumber  string   `json:"tracking_number"`
	TrackingURL     string   `json:"tracking_url,omitempty"`
	NotifyCustomer  bool     `json:"notify_customer"`
	Ref             string   `json:"ref"`
}

// PayoutType is one of the payout line types below.
type PayoutType = string

// Payout line types.
const (
	PayoutSale       PayoutType = "sale"       // order money collected by the channel (gross)
	PayoutRefund     PayoutType = "refund"     // money returned to a buyer (negative)
	PayoutFee        PayoutType = "fee"        // commission / payment processing (negative)
	PayoutShipping   PayoutType = "shipping"   // shipping fees the channel charged the seller (negative)
	PayoutAdjustment PayoutType = "adjustment" // anything else (signed)
)

// PayoutLine is one settlement line. Amount is signed: positive = owed to the merchant.
type PayoutLine struct {
	Type            string       `json:"type"`
	ExternalOrderID string       `json:"external_order_id,omitempty"`
	Amount          money.Amount `json:"amount"`
	Description     string       `json:"description,omitempty"`
}

// Payout statuses.
const (
	PayoutScheduled = "scheduled"
	PayoutInTransit = "in_transit"
	PayoutPaidOut   = "paid"
	PayoutFailed    = "failed"
)

// Payout is a settlement from the channel to the merchant's bank. Fees, Shipping and Refunds are positive
// magnitudes; Net = Gross − Fees − Shipping − Refunds + Adjustments.
type Payout struct {
	ExternalID  string       `json:"external_id"`
	Status      string       `json:"status"`
	Currency    string       `json:"currency"`
	Gross       money.Amount `json:"gross"`
	Fees        money.Amount `json:"fees"`
	Shipping    money.Amount `json:"shipping"`
	Refunds     money.Amount `json:"refunds"`
	Adjustments money.Amount `json:"adjustments"` // signed
	Net         money.Amount `json:"net"`
	PeriodStart *time.Time   `json:"period_start,omitempty"`
	PeriodEnd   *time.Time   `json:"period_end,omitempty"`
	PaidAt      *time.Time   `json:"paid_at,omitempty"`
	Lines       []PayoutLine `json:"lines,omitempty"`
}

// Validate checks the payout arithmetic and currencies.
func (p Payout) Validate() error {
	if strings.TrimSpace(p.ExternalID) == "" {
		return errors.New("payout without external id")
	}
	cur := strings.ToUpper(p.Currency)
	for name, a := range map[string]money.Amount{"gross": p.Gross, "fees": p.Fees, "shipping": p.Shipping, "refunds": p.Refunds, "net": p.Net} {
		if a.Currency != "" && strings.ToUpper(a.Currency) != cur {
			return fmt.Errorf("payout %s in %s, payout in %s", name, a.Currency, cur)
		}
		if name != "net" && a.Minor < 0 {
			return fmt.Errorf("payout %s must not be negative", name)
		}
	}
	if want := p.Gross.Minor - p.Fees.Minor - p.Shipping.Minor - p.Refunds.Minor + p.Adjustments.Minor; want != p.Net.Minor {
		return fmt.Errorf("payout net %d ≠ gross %d − fees %d − shipping %d − refunds %d + adjustments %d",
			p.Net.Minor, p.Gross.Minor, p.Fees.Minor, p.Shipping.Minor, p.Refunds.Minor, p.Adjustments.Minor)
	}
	return nil
}

// PayoutQuery lists payouts after the cursor.
type PayoutQuery struct {
	Cursor Cursor
	Limit  int
}

// SourcingOffer is a supplier product (AliExpress dropshipping).
type SourcingOffer struct {
	ExternalID   string       `json:"external_id"`
	Title        string       `json:"title"`
	Description  string       `json:"description,omitempty"`
	Images       []Image      `json:"images,omitempty"`
	Supplier     string       `json:"supplier,omitempty"`
	Price        money.Amount `json:"price"`
	ShippingCost money.Amount `json:"shipping_cost"`
	ShipsFrom    string       `json:"ships_from,omitempty"`
	DeliveryDays int          `json:"delivery_days,omitempty"`
	Variants     []Variant    `json:"variants,omitempty" ts:"-"`
	URL          string       `json:"url,omitempty"`
}

// OfferQuery searches supplier offers.
type OfferQuery struct {
	Text   string
	Cursor Cursor
	Limit  int
}

// SourcingOrderInput places a dropship order with the supplier. Ref makes it idempotent.
type SourcingOrderInput struct {
	OfferID         string  `json:"offer_id"`
	VariantID       string  `json:"variant_id,omitempty"`
	Quantity        int64   `json:"quantity"`
	ShippingAddress Address `json:"shipping_address"`
	Ref             string  `json:"ref"`
	Note            string  `json:"note,omitempty"`
}

// SourcingOrder is a supplier order.
type SourcingOrder struct {
	ExternalID     string       `json:"external_id"`
	Status         string       `json:"status"` // placed | paid | shipped | delivered | cancelled
	Total          money.Amount `json:"total"`
	Carrier        string       `json:"carrier,omitempty"`
	TrackingNumber string       `json:"tracking_number,omitempty"`
	UpdatedAt      time.Time    `json:"updated_at"`
}

// Webhook topics (normalised).
const (
	TopicOrderCreated     = "order.created"
	TopicOrderUpdated     = "order.updated"
	TopicOrderCancelled   = "order.cancelled"
	TopicListingUpdated   = "listing.updated"
	TopicListingDeleted   = "listing.deleted"
	TopicInventoryUpdated = "inventory.updated"
	TopicPayoutCreated    = "payout.created"
	TopicAppUninstalled   = "app.uninstalled"
	// Privacy / compliance (Shopify mandatory webhooks, GDPR-style requests).
	TopicCustomerDataRequest = "customer.data_request"
	TopicCustomerRedact      = "customer.redact"
	TopicShopRedact          = "shop.redact"
)

// WebhookEvent is a verified webhook, normalised. It is a HINT: connect pulls ObjectID again before acting.
type WebhookEvent struct {
	ID         string    `json:"id"` // the platform's event / delivery id (idempotency)
	Platform   string    `json:"platform"`
	Topic      string    `json:"topic"`
	AccountID  string    `json:"account_id"` // routes the event to the connection
	ObjectID   string    `json:"object_id,omitempty"`
	OccurredAt time.Time `json:"occurred_at"`
	Verified   bool      `json:"verified"`
}
