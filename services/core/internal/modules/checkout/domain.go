package checkout

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/addressform"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// ModuleID is checkout's module id.
const ModuleID = "checkout"

// Permissions.
const (
	PermRead       = "checkout.read"
	PermLinkManage = "checkout.link.manage"
	// PermSettings lets a workspace change the checkout settings it owns (merchantSettingKeys): today the
	// "Powered by owletly" line, which D-587 makes a merchant setting (default on, the merchant may turn it off).
	PermSettings = "checkout.settings.manage"
)

// FlagVouchers lets customers type a owletly play voucher code on the page.
const FlagVouchers = "checkout.vouchers"

// Actions.
const (
	ActionRevokeLink = "checkout.revoke_link"
	ActionPurge      = "checkout.purge_expired_links"
)

// LinkPurpose is one of the link purposes (the contracts constants, re-exported for readability) below.
type LinkPurpose = string

// Link purposes (the contracts constants, re-exported for readability).
const (
	PurposeCheckout     LinkPurpose = contracts.LinkCheckout
	PurposeLiveCheckout LinkPurpose = contracts.LinkLiveCheckout
	PurposeAdvanceFee   LinkPurpose = contracts.LinkAdvanceFee
	PurposeOrderStatus  LinkPurpose = contracts.LinkOrderStatus
)

// Purposes lists every purpose.
var Purposes = []string{PurposeCheckout, PurposeLiveCheckout, PurposeAdvanceFee, PurposeOrderStatus}

// ValidPurpose reports whether p is a known link purpose.
func ValidPurpose(p string) bool {
	for _, x := range Purposes {
		if x == p {
			return true
		}
	}
	return false
}

// LinkKind is one of the constants below.
type LinkKind = string

// Link kinds (checkout.links.kind).
const (
	KindOrder LinkKind = "order" // tied to an existing order (advance fee, order status, draft-order confirmation)
	KindCart  LinkKind = "cart"  // prefilled cart, the order is created on submit
)

// Link states, derived from the row and the clock (never stored).
const (
	StateOpen      = "open"
	StateSubmitted = "submitted"
	StateExpired   = "expired"
	StateRevoked   = "revoked"
)

// SubmissionOutcome is one of the constants below.
type SubmissionOutcome = string

// Submission outcomes (checkout.submissions.outcome).
const (
	OutcomeCreated  SubmissionOutcome = "order_created"
	OutcomeUpdated  SubmissionOutcome = "order_updated"
	OutcomeRejected SubmissionOutcome = "rejected"
)

// Customer-facing next actions on the status endpoint.
const (
	NextNone       = "none"
	NextAwaitCall  = "await_call"
	NextPayAdvance = "pay_advance"
	// NextAdvanceExpired: the order still waits for an advance fee but the payment request lapsed (shield's
	// advance_fee_expired_action applies: the shop reviews the order, asks again or cancels). Nothing to pay now.
	NextAdvanceExpired = "advance_expired"
)

// CustomerStage is one of the customer-facing stages (a simplification of the order lifecycle for the status page) below.
type CustomerStage = string

// Customer-facing stages (a simplification of the order lifecycle for the status page).
const (
	StageReceived        CustomerStage = "received"
	StageVerifying       CustomerStage = "verifying"
	StageAwaitingPayment CustomerStage = "awaiting_payment"
	StageConfirmed       CustomerStage = "confirmed"
	StageShipped         CustomerStage = "shipped"
	StageDelivered       CustomerStage = "delivered"
	StageReturned        CustomerStage = "returned"
	StageCancelled       CustomerStage = "cancelled"
)

// Input hygiene limits (not tunables: they bound what we store).
const (
	minNameLen     = 2
	maxNameLen     = 120
	minAddressLen  = 5
	maxAddressLen  = 300
	maxAreaLen     = 120
	maxNoteLen     = 500
	maxVoucherLen  = 64
	maxReasonLen   = 300
	maxUserAgent   = 300
	maxRefLen      = 200
	maxCartQtyUnit = 1_000_000
)

// LinkSource records where a link came from (all optional).
type LinkSource struct {
	ConversationID string     `json:"conversation_id,omitempty"`
	LiveSessionID  *uuid.UUID `json:"live_session_id,omitempty"`
	AdID           string     `json:"ad_id,omitempty"`
	PostID         string     `json:"post_id,omitempty"`
	CampaignID     string     `json:"campaign_id,omitempty"`
	Note           string     `json:"note,omitempty"`
	// Sandbox: a test link (contracts.LinkInput.Sandbox), left out of stats unless asked for.
	Sandbox bool `json:"sandbox,omitempty"`
}

// Link is a row of checkout.links.
type Link struct {
	ID             uuid.UUID
	TenantID       uuid.UUID
	TokenHash      string
	Kind           string
	Purpose        string
	OrderID        *uuid.UUID
	ParentLinkID   *uuid.UUID
	Cart           []contracts.CartLine
	ContactID      *uuid.UUID
	Channel        contracts.Channel
	Source         LinkSource
	ReservationRef string
	AmountMinor    *int64
	Currency       string
	ExpiresAt      time.Time
	OpenedAt       *time.Time
	LastOpenedAt   *time.Time
	OpenCount      int
	SubmittedAt    *time.Time
	RevokedAt      *time.Time
	RevokeReason   string
	ExpiredAt      *time.Time
	Uses           int
	MaxUses        int
	CreatedBy      string
	Seeded         bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// State derives the link state at now. Revocation wins over everything; a completed link stays
// "submitted" after its expiry (it still leads to the order status); otherwise expiry decides.
func (l Link) State(now time.Time) string {
	switch {
	case l.RevokedAt != nil:
		return StateRevoked
	case l.SubmittedAt != nil || l.Uses >= l.MaxUses:
		return StateSubmitted
	case !now.Before(l.ExpiresAt):
		return StateExpired
	}
	return StateOpen
}

// Active reports whether the link can still be used for its purpose (open and not exhausted).
func (l Link) Active(now time.Time) bool { return l.State(now) == StateOpen }

// Submittable reports whether the public submit endpoint applies to this link.
func (l Link) Submittable() bool {
	return l.Purpose == PurposeCheckout || l.Purpose == PurposeLiveCheckout
}

// Info converts to the cross-module view.
func (l Link) Info() contracts.LinkInfo {
	info := contracts.LinkInfo{ID: l.ID, TenantID: l.TenantID, Purpose: l.Purpose, OrderID: l.OrderID, ContactID: l.ContactID,
		Channel: l.Channel, ConversationID: l.Source.ConversationID, LiveSessionID: l.Source.LiveSessionID,
		ReservationRef: l.ReservationRef, Cart: l.Cart, ExpiresAt: l.ExpiresAt, OpenedAt: l.OpenedAt, SubmittedAt: l.SubmittedAt}
	if l.AmountMinor != nil {
		info.Amount = &money.Amount{Minor: *l.AmountMinor, Currency: l.Currency}
	}
	return info
}

// ---------------------------------------------------------------------------------------------------
// Text hygiene and masking
// ---------------------------------------------------------------------------------------------------

// cleanText trims, collapses whitespace runs, drops control characters and truncates to max runes (the
// separating spaces count: the result is never longer than max, and never ends with a space).
func cleanText(s string, max int) string {
	var b strings.Builder
	space := false
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if n >= max {
			break
		}
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			continue
		}
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			if n+1 >= max { // the separator and at least one more rune must fit
				break
			}
			b.WriteByte(' ')
			n++
		}
		space = false
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// maskPhone renders an E.164 BD number as "01•••••5678" (first two and last four digits).
func maskPhone(e164 string) string {
	local := contracts.LocalPhone(e164)
	if len(local) < 7 {
		return strings.Repeat("•", len(local))
	}
	return local[:2] + strings.Repeat("•", len(local)-6) + local[len(local)-4:]
}

// maskLine1 keeps only the first few characters of a street address so a forwarded link does not
// reveal where the customer lives ("House 12, Road 5" → "Hous•••").
func maskLine1(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	r := []rune(s)
	keep := 4
	if len(r) <= keep {
		return strings.Repeat("•", len(r))
	}
	return string(r[:keep]) + "•••"
}

// clientClass classifies a User-Agent as "mobile" or "desktop" (event checkout.link.opened).
func clientClass(ua string) string {
	l := strings.ToLower(ua)
	for _, m := range []string{"mobi", "android", "iphone", "ipad", "fban", "fbav", "instagram", "whatsapp"} {
		if strings.Contains(l, m) {
			return "mobile"
		}
	}
	return "desktop"
}

// normRef is the single normalisation of a reference that is matched again later (reservation_ref by the
// one-link-per-lock reuse, RevokeLinksFor and the live.lock.* consumers; conversation_id by closer and try on
// the lifecycle events). It only trims surrounding space: a value that cannot be stored exactly as given
// (too long, control characters) is refused instead of being silently changed into one that never matches.
func normRef(field, s string) (string, error) {
	s = strings.TrimSpace(s)
	bad := utf8.RuneCountInString(s) > maxRefLen || !utf8.ValidString(s)
	for _, r := range s {
		if unicode.IsControl(r) {
			bad = true
			break
		}
	}
	if bad {
		return "", apperr.Invalid("invalid reference", apperr.Field(field, "invalid",
			fmt.Sprintf("at most %d characters, no control characters", maxRefLen)))
	}
	return s, nil
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// ---------------------------------------------------------------------------------------------------
// Customer-facing order status
// ---------------------------------------------------------------------------------------------------

// customerStage maps the order lifecycle (contract §7) onto the stage shown to the customer.
func customerStage(s contracts.OrderStatus) string {
	switch s {
	case contracts.StatusDraft:
		return StageReceived
	case contracts.StatusPendingVerification, contracts.StatusVoiceConfirming:
		return StageVerifying
	case contracts.StatusAdvanceRequired:
		return StageAwaitingPayment
	case contracts.StatusReadyForDispatch:
		return StageConfirmed
	case contracts.StatusDispatched:
		return StageShipped
	case contracts.StatusDelivered:
		return StageDelivered
	case contracts.StatusRefused, contracts.StatusReturned:
		return StageReturned
	case contracts.StatusCancelled:
		return StageCancelled
	}
	return StageReceived
}

// nextActionType is what the customer should do now: wait for shield's call, pay the advance fee, or nothing.
func nextActionType(s contracts.OrderStatus) string {
	switch s {
	case contracts.StatusVoiceConfirming:
		return NextAwaitCall
	case contracts.StatusAdvanceRequired:
		return NextPayAdvance
	}
	return NextNone
}

// pollAfter is how long the page should wait before asking again: shield decides asynchronously, so
// every non-terminal pre-dispatch status is polled quickly, later statuses slowly, terminal ones never.
func pollAfter(s contracts.OrderStatus, fast int) int {
	switch {
	case s.Terminal():
		return 0
	case s == contracts.StatusDispatched:
		return 120
	case s == contracts.StatusReadyForDispatch:
		return 60
	}
	return fast
}

// ---------------------------------------------------------------------------------------------------
// Cart lines: what a customer may change
// ---------------------------------------------------------------------------------------------------

// reqLine is one line of a submit/quote request.
type reqLine struct {
	ProductID         uuid.UUID `json:"product_id" ts:"!"`
	Qty               qty.Qty   `json:"qty" ts:"!"`
	ExpectedUnitPrice *int64    `json:"expected_unit_price_minor,omitempty"` // the price the customer was shown
}

// lineRule bounds what a customer can do to the cart.
type lineRule struct {
	AllowEdit bool
	MaxQty    qty.Qty // max_qty_per_line
}

// pickedLine is one resolved line: the link's cart line plus the customer's choice.
type pickedLine struct {
	Index             int // position of Base in the link's lines (a draft order's line index)
	Base              contracts.CartLine
	ProductID         uuid.UUID // the base product, or one of its variants chosen on the page
	Qty               qty.Qty
	ExpectedUnitPrice *int64
}

// lineMax is the highest quantity allowed for a cart line.
func lineMax(base contracts.CartLine, rule lineRule) qty.Qty {
	if base.Qty > rule.MaxQty {
		return base.Qty
	}
	return rule.MaxQty
}

// pickLines applies a request to the link's cart. The customer can only change what the merchant put
// on the link: lines are matched to cart lines by product (or by a variant of a template product,
// decided by isVariantOf), quantities are bounded by lineRule, removal is "leave the line out" and
// at least one line must remain. An empty request keeps the cart as it is.
func pickLines(base []contracts.CartLine, req []reqLine, rule lineRule,
	isVariantOf func(variant, template uuid.UUID) (bool, error)) ([]pickedLine, error) {
	if len(req) == 0 {
		out := make([]pickedLine, len(base))
		for i, b := range base {
			out[i] = pickedLine{Index: i, Base: b, ProductID: b.ProductID, Qty: b.Qty}
		}
		return out, nil
	}
	if len(req) > len(base) {
		return nil, apperr.Invalid("invalid lines", apperr.Field("lines", "too_many", "more lines than the link contains"))
	}
	picked := make([]*pickedLine, len(base))
	for i, rl := range req {
		f := fmt.Sprintf("lines[%d]", i)
		if rl.ProductID == uuid.Nil {
			return nil, apperr.Invalid("invalid lines", apperr.Field(f+".product_id", "required", "product_id is required"))
		}
		if rl.Qty.Raw() <= 0 {
			return nil, apperr.Invalid("invalid lines", apperr.Field(f+".qty", "invalid", "quantity must be positive; leave the line out to remove it"))
		}
		bi := -1
		for j, b := range base { // exact product first
			if picked[j] == nil && b.ProductID == rl.ProductID {
				bi = j
				break
			}
		}
		if bi < 0 && isVariantOf != nil { // then a variant chosen for a template line
			for j, b := range base {
				if picked[j] != nil {
					continue
				}
				ok, err := isVariantOf(rl.ProductID, b.ProductID)
				if err != nil {
					return nil, err
				}
				if ok {
					bi = j
					break
				}
			}
		}
		if bi < 0 {
			for _, p := range picked {
				if p != nil && p.ProductID == rl.ProductID {
					return nil, apperr.Invalid("invalid lines", apperr.Field(f+".product_id", "duplicate", "this product appears twice"))
				}
			}
			return nil, apperr.Invalid("invalid lines", apperr.Field(f+".product_id", "not_in_link", "this product is not part of the link"))
		}
		b := base[bi]
		if !rule.AllowEdit && rl.Qty != b.Qty {
			return nil, apperr.Unprocessable("qty_edit_disabled", "quantities cannot be changed on this link").
				WithMeta("field", f+".qty")
		}
		if max := lineMax(b, rule); rl.Qty > max {
			return nil, apperr.Invalid("invalid lines", apperr.Field(f+".qty", "out_of_range",
				fmt.Sprintf("at most %s per line", max.String())))
		}
		picked[bi] = &pickedLine{Index: bi, Base: b, ProductID: rl.ProductID, Qty: rl.Qty, ExpectedUnitPrice: rl.ExpectedUnitPrice}
	}
	var out []pickedLine
	for _, p := range picked {
		if p == nil {
			if !rule.AllowEdit {
				return nil, apperr.Unprocessable("qty_edit_disabled", "lines cannot be removed on this link")
			}
			continue
		}
		out = append(out, *p)
	}
	if len(out) == 0 {
		return nil, apperr.Invalid("invalid lines", apperr.Field("lines", "required", "at least one line is required"))
	}
	return out, nil
}

// mergeCart validates and merges the cart of a new link: positive quantities, no nil products, one line
// per (product, variant label) with quantities added together.
func mergeCart(lines []contracts.CartLine, maxLines int) ([]contracts.CartLine, error) {
	type key struct {
		p uuid.UUID
		v string
	}
	var out []contracts.CartLine
	idx := map[key]int{}
	for i, l := range lines {
		f := fmt.Sprintf("cart[%d]", i)
		if l.ProductID == uuid.Nil {
			return nil, apperr.Invalid("invalid cart", apperr.Field(f+".product_id", "required", "product_id is required"))
		}
		if l.Qty.Raw() <= 0 {
			return nil, apperr.Invalid("invalid cart", apperr.Field(f+".qty", "invalid", "quantity must be positive"))
		}
		if l.Qty > qty.Int(maxCartQtyUnit) {
			return nil, apperr.Invalid("invalid cart", apperr.Field(f+".qty", "out_of_range", "quantity is too large"))
		}
		l.Variant = cleanText(l.Variant, 80)
		k := key{l.ProductID, strings.ToLower(l.Variant)}
		if j, ok := idx[k]; ok {
			out[j].Qty += l.Qty
			continue
		}
		idx[k] = len(out)
		out = append(out, l)
	}
	if len(out) == 0 {
		return nil, apperr.Invalid("invalid cart", apperr.Field("cart", "required", "a checkout link needs at least one line"))
	}
	if len(out) > maxLines {
		return nil, apperr.Invalid("invalid cart", apperr.Field("cart", "too_many", fmt.Sprintf("at most %d lines per link", maxLines)))
	}
	return out, nil
}

// ---------------------------------------------------------------------------------------------------
// Customer details
// ---------------------------------------------------------------------------------------------------

// submitAddress is the address block of a submit request: Bangladesh's (line1, area, upazila, district) or, for a
// workspace outside Bangladesh, the international address (country, line1, line2, city, region, post_code; BUG-0490).
type submitAddress struct {
	Line1    string `json:"line1"`
	Line2    string `json:"line2"`
	Area     string `json:"area"`
	Upazila  string `json:"upazila"`
	District string `json:"district"`
	City     string `json:"city"`
	Region   string `json:"region"`
	PostCode string `json:"post_code"`
	Country  string `json:"country"`
}

// blank reports a block without any address field (the customer keeps the saved address).
func (a submitAddress) blank() bool {
	return strings.TrimSpace(a.Line1+a.Line2+a.City+a.Region+a.PostCode+a.Country+a.District) == ""
}

// addressForm is how a link's page asks for the address: the workspace's country pack (Bangladesh's districts, or
// the international address) and, outside Bangladesh, the merchant's shipping policy (sales' contracts.Shipping).
type addressForm struct {
	International bool
	Country       string   // the workspace's country: the default of the address's country
	ShipTo        []string // international: the countries the merchant ships to (own first)
	Pickup        bool     // international: the customer may collect the order instead
}

// keeps reports whether a saved address (the draft's, or the contact's default) can be kept on this page: in
// Bangladesh any saved address (as before); outside Bangladesh only an international address in a country the merchant
// ships to (a Bangladeshi address on file cannot be shipped under an Australian form, BUG-0490).
func (f addressForm) keeps(a *contracts.Address) bool {
	switch {
	case a == nil || a.IsZero():
		return false
	case !f.International:
		return true
	}
	return !a.IsBangladeshi() && (len(f.ShipTo) == 0 || slices.Contains(f.ShipTo, strings.ToUpper(strings.TrimSpace(a.Country))))
}

// customerInput is the customer block of a submit request (before validation).
type customerInput struct {
	Name          string
	Phone         string
	Address       submitAddress
	Note          string
	PaymentMethod string
	VoucherCode   string
	// Offered are the payment choices the page offers for this link (country pack, payment_methods, online
	// providers); nil = the payment_methods setting alone (pure validation in unit tests, draft-order links).
	Offered *PublicPayment
	// Form is the page's address model (zero = Bangladesh's districts); DeliveryMethod is ship ("") or pickup.
	Form           addressForm
	DeliveryMethod string
}

// customerDetails is the validated, normalised result.
type customerDetails struct {
	Name          string
	Phone         string // E.164; "" outside Bangladesh when the customer gave none (optional there)
	Address       contracts.Address
	Note          string
	PaymentMethod string
	VoucherCode   string
	Pickup        bool // the customer collects the order (no address)
	// International: the page asked for the international address (Form.International): the phone is optional.
	International bool
}

// deliveryMethod is the contract's delivery method of the details.
func (c customerDetails) deliveryMethod() string {
	if c.Pickup {
		return contracts.DeliveryPickup
	}
	return contracts.DeliveryShip
}

// saved is what the link's contact already has on file; blank request fields fall back to it so a
// returning customer can confirm without retyping (and without the page ever receiving the full phone).
type saved struct {
	Name    string
	Phone   string // E.164
	Address *contracts.Address
	// DeliveryMethod is a draft order's own (staff chose it; confirming keeps it): "" for a cart link.
	DeliveryMethod string
}

// normalizeCustomer validates the customer block. Field errors are collected so the page can mark every
// wrong field at once.
func normalizeCustomer(in customerInput, cfg Settings, vouchersOn bool, fb saved) (customerDetails, error) {
	var fes []apperr.FieldError
	out := customerDetails{}

	out.Name = cleanText(in.Name, maxNameLen)
	if out.Name == "" {
		out.Name = cleanText(fb.Name, maxNameLen)
	}
	if utf8.RuneCountInString(out.Name) < minNameLen {
		fes = append(fes, apperr.Field("name", "required", "enter your name"))
	}

	if in.Form.International {
		var afes []apperr.FieldError
		out.International = true
		out.Phone, out.Address, out.Pickup, afes = normalizeInternational(in, fb)
		fes = append(fes, afes...)
	} else {
		fes = append(fes, normalizeBangladeshi(in, cfg, fb, &out)...)
	}

	out.Note = cleanText(in.Note, maxNoteLen)

	pm := strings.ToLower(strings.TrimSpace(in.PaymentMethod))
	switch {
	case in.Offered != nil:
		if pm == "" {
			pm = in.Offered.Default
		}
		if _, ok := in.Offered.option(pm); !ok {
			fes = append(fes, apperr.Field("payment_method", "not_available", "this payment method is not available"))
		}
	default:
		if pm == "" {
			pm = cfg.defaultMethod()
		}
		if !cfg.allows(pm) {
			fes = append(fes, apperr.Field("payment_method", "not_available", "this payment method is not available"))
		}
	}
	out.PaymentMethod = pm

	if v := cleanText(in.VoucherCode, maxVoucherLen); v != "" {
		if !vouchersOn {
			return customerDetails{}, apperr.Unprocessable("vouchers_disabled", "voucher codes are not accepted on this store")
		}
		out.VoucherCode = strings.ReplaceAll(v, " ", "")
	}

	if len(fes) > 0 {
		return customerDetails{}, apperr.Invalid("please check the highlighted fields", fes...)
	}
	return out, nil
}

// normalizeBangladeshi validates the phone and address of a Bangladeshi workspace (unchanged by BUG-0490): a
// Bangladeshi mobile (required unless one is on file) and one of the 64 districts; blank address fields keep the
// saved address.
func normalizeBangladeshi(in customerInput, cfg Settings, fb saved, out *customerDetails) []apperr.FieldError {
	var fes []apperr.FieldError
	switch raw := strings.TrimSpace(in.Phone); {
	case raw != "":
		p, err := contracts.NormalizePhone(raw)
		if err != nil {
			fes = append(fes, apperr.Field("phone", "invalid_phone", "enter a Bangladesh mobile number like 01712345678"))
		}
		out.Phone = p
	case fb.Phone != "":
		out.Phone = fb.Phone
	default:
		fes = append(fes, apperr.Field("phone", "required", "enter your mobile number"))
	}
	if strings.TrimSpace(in.DeliveryMethod) != "" && !strings.EqualFold(strings.TrimSpace(in.DeliveryMethod), contracts.DeliveryShip) {
		fes = append(fes, apperr.Field("delivery_method", "not_available", "orders are delivered by courier"))
	}

	a := in.Address
	a.Line1 = cleanText(a.Line1, maxAddressLen)
	a.District = cleanText(a.District, 80)
	if a.Line1 == "" && a.District == "" && fb.Address != nil { // keep the saved address
		out.Address = *fb.Address
		// ... completed by what the customer did type (a store that requires the area asks for it on top)
		if v := cleanText(a.Area, maxAreaLen); v != "" {
			out.Address.Area = v
		}
		if v := cleanText(a.Upazila, maxAreaLen); v != "" {
			out.Address.Upazila = v
		}
		if v := cleanText(a.PostCode, 10); v != "" {
			out.Address.PostCode = v
		}
		if d, ok := LookupDistrict(out.Address.District); ok {
			out.Address.District, out.Address.Division = d.Name, DivisionName(d.Division)
		}
	} else {
		if utf8.RuneCountInString(a.Line1) < minAddressLen {
			fes = append(fes, apperr.Field("address.line1", "required", "enter your house, road and village / locality"))
		}
		d, ok := LookupDistrict(a.District)
		if !ok {
			code, msg := "unknown_district", "choose your district"
			if a.District == "" {
				code = "required"
			}
			fes = append(fes, apperr.Field("address.district", code, msg))
		}
		out.Address = contracts.Address{Line1: a.Line1, Area: cleanText(a.Area, maxAreaLen), Upazila: cleanText(a.Upazila, maxAreaLen),
			District: d.Name, Division: DivisionName(d.Division), PostCode: cleanText(a.PostCode, 10), Country: "BD"}
	}
	if cfg.RequireAddressArea && out.Address.Area == "" {
		fes = append(fes, apperr.Field("address.area", "required", "enter your area / thana"))
	}
	return fes
}

// normalizeInternational validates the phone, delivery method and address of a workspace outside Bangladesh
// (countrypack.AddressInternational, founders' default of 2026-12-18, BUG-0490): the phone is optional and read in
// E.164 (the address's country, else the workspace's); a pickup order needs no address; otherwise the international
// address, validated per country where the platform knows the rules (Australia: state list, 4-digit postcode), in a
// country the merchant ships to. Blank address fields keep the saved address (as in Bangladesh).
func normalizeInternational(in customerInput, fb saved) (phone string, addr contracts.Address, pickup bool, fes []apperr.FieldError) {
	switch strings.ToLower(strings.TrimSpace(in.DeliveryMethod)) {
	case "", contracts.DeliveryShip:
	case contracts.DeliveryPickup:
		if in.Form.Pickup {
			pickup = true
		} else {
			fes = append(fes, apperr.Field("delivery_method", "not_available", "this shop does not offer pickup"))
		}
	default:
		fes = append(fes, apperr.Field("delivery_method", "invalid", "choose shipping or pickup"))
	}
	a := in.Address
	switch {
	case pickup: // collected: no address is asked for or kept
	case a.blank() && in.Form.keeps(fb.Address):
		addr = *fb.Address
	default:
		var afes []apperr.FieldError
		addr, afes = addressform.Normalize(addressform.Input{Country: a.Country, Line1: a.Line1, Line2: a.Line2, City: a.City,
			Region: a.Region, PostCode: a.PostCode}, in.Form.Country, in.Form.ShipTo, "address")
		fes = append(fes, afes...)
	}
	switch raw := strings.TrimSpace(in.Phone); {
	case raw != "":
		cc := addr.Country
		if cc == "" {
			cc = in.Form.Country
		}
		p, err := addressform.NormalizePhone(cc, raw)
		if err != nil {
			fes = append(fes, apperr.Field("phone", "invalid_phone", "enter your phone number with its country code, like +61 412 345 678"))
		}
		phone = p
	default:
		phone = fb.Phone // optional outside Bangladesh
	}
	return phone, addr, pickup, fes
}
