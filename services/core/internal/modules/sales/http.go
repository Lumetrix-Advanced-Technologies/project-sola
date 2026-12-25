package sales

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/addressform"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

// routes mounts /v1/sales. Every route is permissioned; the tenant always
// comes from the credential.
func (m *Module) routes(r chi.Router) {
	r.Use(httpx.RequireTenant)
	read := httpx.Require(PermRead)
	manage := httpx.Require(PermOrderManage)
	move := httpx.Require(PermOrderTransition)
	ret := httpx.Require(PermReturnManage)

	r.With(read).Get("/meta", httpx.H(m.meta))
	r.With(read).Get("/stats", httpx.H(m.stats))
	r.With(read).Get("/settings/shipping", httpx.H(m.getShipping))
	r.With(httpx.Require(PermSettings)).Put("/settings/shipping", httpx.H(m.putShipping))
	r.With(manage).Post("/quote", httpx.H(m.quote))

	r.With(read).Get("/orders", httpx.H(m.listOrders))
	r.With(manage).Post("/orders", httpx.H(m.createOrder))
	r.With(read).Get("/orders/by-number/{number}", httpx.H(m.getOrderByNumber))
	r.With(read).Get("/orders/{id}", httpx.H(m.getOrder))
	r.With(manage).Patch("/orders/{id}", httpx.H(m.updateOrder))
	r.With(manage).Put("/orders/{id}/lines", httpx.H(m.replaceLines))
	r.With(manage).Post("/orders/{id}/confirm", httpx.H(m.confirmOrder))
	r.With(manage).Post("/orders/{id}/cancel", httpx.H(m.cancelOrder))
	r.With(manage).Post("/orders/{id}/recalculate", httpx.H(m.recalculateOrder))
	r.With(move).Post("/orders/{id}/transition", httpx.H(m.transitionOrder))
	r.With(move).Post("/orders/{id}/tracking", httpx.H(m.attachTracking))

	r.With(read).Get("/returns", httpx.H(m.listReturns))
	r.With(ret).Post("/returns", httpx.H(m.createReturn))
	r.With(read).Get("/returns/{id}", httpx.H(m.getReturn))
	r.With(ret).Patch("/returns/{id}", httpx.H(m.updateReturn))
	r.With(ret).Post("/returns/{id}/receive", httpx.H(m.receiveReturn))
	r.With(ret).Post("/returns/{id}/refund", httpx.H(m.refundReturn))
	r.With(ret).Post("/returns/{id}/reject", httpx.H(m.rejectReturn))
}

// --- request bodies ---------------------------------------------------------------

// LineInput is one requested order line. Prices always come from the catalog;
// expected_unit_price_minor (optional) is the price the customer was shown —
// a mismatch is 422 price_changed instead of silently charging another price.
type LineInput struct {
	ProductID              uuid.UUID  `json:"product_id"`
	Qty                    qty.Qty    `json:"qty"`
	DiscountMinor          int64      `json:"discount_minor"`
	ExpectedUnitPriceMinor *int64     `json:"expected_unit_price_minor"`
	WarehouseID            *uuid.UUID `json:"warehouse_id"`
	Note                   string     `json:"note"`
}

func toLineRequests(in []LineInput, currency string) []lineRequest {
	out := make([]lineRequest, len(in))
	for i, l := range in {
		out[i] = lineRequest{ProductID: l.ProductID, Qty: l.Qty, DiscountMinor: l.DiscountMinor, WarehouseID: l.WarehouseID, Note: l.Note}
		if l.ExpectedUnitPriceMinor != nil {
			// in the order's currency, or (none named: the console never sends one) in the line's own price currency,
			// which resolveLines fills in; a BDT default refused every shown price of an AUD product (BUG-0490)
			a := money.Amount{Minor: *l.ExpectedUnitPriceMinor, Currency: strings.ToUpper(strings.TrimSpace(currency))}
			out[i].ExpectedUnitPrice = &a
		}
	}
	return out
}

// CreateOrderInput is POST /v1/sales/orders and POST /v1/sales/quote.
type CreateOrderInput struct {
	Channel                     contracts.Channel  `json:"channel"`
	ContactID                   *uuid.UUID         `json:"contact_id"`
	Customer                    contracts.Customer `json:"customer"`
	ShippingAddress             contracts.Address  `json:"shipping_address"`
	Lines                       []LineInput        `json:"lines"`
	Currency                    string             `json:"currency"`
	DiscountMinor               int64              `json:"discount_minor"`
	DeliveryChargeOverrideMinor *int64             `json:"delivery_charge_override_minor"`
	PaymentMethod               string             `json:"payment_method"` // cod | prepaid | partial | bkash | nagad | card | bank
	PrepaidMinor                int64              `json:"prepaid_minor"`
	Notes                       string             `json:"notes"`
	Source                      Source             `json:"source"`
	VoucherCode                 string             `json:"voucher_code"`
	IdempotencyKey              string             `json:"idempotency_key"`
	Submit                      bool               `json:"submit"` // confirm immediately (→ pending_verification)
	// DeliveryMethod: ship (default) | pickup (outside Bangladesh, when the shop offers pickup; BUG-0490).
	DeliveryMethod string `json:"delivery_method"`
	// BranchID: the branch the order is taken for (default: the workspace's default branch; beta B1).
	BranchID *uuid.UUID `json:"branch_id"`
}

func (in CreateOrderInput) toCreate() createInput {
	src := in.Source
	src.POSSaleID = nil // counter sales are rung up by pos through the Orders port, never through this API (B3)
	return createInput{IdempotencyKey: in.IdempotencyKey, Channel: in.Channel, ContactID: in.ContactID, Customer: in.Customer,
		ShippingAddress: in.ShippingAddress, Lines: toLineRequests(in.Lines, in.Currency), Currency: in.Currency,
		DeliveryOverride: in.DeliveryChargeOverrideMinor, ManualDiscount: in.DiscountMinor, PaymentMethod: in.PaymentMethod,
		PrepaidMinor: in.PrepaidMinor, Notes: in.Notes, Source: src, VoucherCode: in.VoucherCode, Submit: in.Submit,
		DeliveryMethod: in.DeliveryMethod, BranchID: in.BranchID}
}

// UpdateOrderInput is PATCH /v1/sales/orders/{id} (absent fields unchanged).
type UpdateOrderInput struct {
	Customer                    *contracts.Customer `json:"customer"`
	ShippingAddress             *contracts.Address  `json:"shipping_address"`
	Notes                       *string             `json:"notes"`
	DiscountMinor               *int64              `json:"discount_minor"`
	DeliveryChargeOverrideMinor *int64              `json:"delivery_charge_override_minor"`
	ClearDeliveryOverride       bool                `json:"clear_delivery_override"`
	VoucherCode                 *string             `json:"voucher_code"`
	PaymentMethod               *string             `json:"payment_method"`
	Channel                     *contracts.Channel  `json:"channel"`
	DeliveryMethod              *string             `json:"delivery_method"` // ship | pickup (outside Bangladesh, BUG-0490)
	Reason                      string              `json:"reason"`
	Version                     *int                `json:"version"`
}

// ReplaceLinesInput is PUT /v1/sales/orders/{id}/lines.
type ReplaceLinesInput struct {
	Lines   []LineInput `json:"lines"`
	Version *int        `json:"version"`
}

// TransitionInput is POST /v1/sales/orders/{id}/transition (and the body of confirm/cancel).
type TransitionInput struct {
	To         contracts.OrderStatus `json:"to"`
	Reason     string                `json:"reason"`
	Version    *int                  `json:"version"`
	Courier    string                `json:"courier"`     // optional with to=dispatched
	TrackingID string                `json:"tracking_id"` // optional with to=dispatched
}

// ReasonInput is the optional body of confirm/cancel/reject.
type ReasonInput struct {
	Reason  string `json:"reason"`
	Version *int   `json:"version"`
}

// TrackingInput is POST /v1/sales/orders/{id}/tracking.
type TrackingInput struct {
	Courier    string `json:"courier"`
	TrackingID string `json:"tracking_id"`
}

// decodeOptional decodes a JSON body when there is one (confirm/cancel may be
// bodiless). It reads the body first, so an empty chunked body (Content-Length
// unknown) is accepted too.
func decodeOptional(r *http.Request, dst any) error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, httpx.MaxBodyBytes+1))
	if err != nil {
		return apperr.BadRequest("invalid_body", "could not read the request body")
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	return httpx.DecodeBytes(b, dst)
}

// --- orders -----------------------------------------------------------------------------

func (m *Module) createOrder(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in CreateOrderInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	o, err := m.svc.create(r.Context(), tid, in.toCreate())
	if err != nil {
		return err
	}
	return httpx.Created(w, o)
}

func (m *Module) quote(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in CreateOrderInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	o, err := m.svc.quote(r.Context(), tid, in.toCreate())
	if err != nil {
		return err
	}
	return httpx.OK(w, o)
}

// parseDateParam accepts a business date (YYYY-MM-DD, a day of loc: the workspace's zone, BUG-1043) or RFC 3339.
// endOfDay moves a date to the next midnight (exclusive upper bound).
func parseDateParam(r *http.Request, name string, endOfDay bool, loc *time.Location) (*time.Time, error) {
	v := strings.TrimSpace(r.URL.Query().Get(name))
	if v == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return &t, nil
	}
	t, err := clock.ParseDateIn(v, loc)
	if err != nil {
		return nil, apperr.Invalid("invalid date", apperr.Field(name, "invalid_date", "use YYYY-MM-DD or an RFC 3339 timestamp"))
	}
	if endOfDay {
		t = t.AddDate(0, 0, 1)
	}
	return &t, nil
}

// platformParamRe is a commerce platform id (connect's profiles: shopify, woocommerce, daraz, meta_catalog, ...).
var platformParamRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,40}$`)

func (m *Module) listOrders(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	f := orderFilter{Channel: strings.TrimSpace(q.Get("channel")), Q: strings.TrimSpace(q.Get("q")), Limit: limit + 1}
	for _, st := range strings.Split(q.Get("status"), ",") {
		if st = strings.TrimSpace(st); st == "" {
			continue
		}
		if !contracts.OrderStatus(st).Valid() {
			return apperr.Invalid("invalid status", apperr.Field("status", "invalid", fmt.Sprintf("unknown order status %q", st)))
		}
		f.Statuses = append(f.Statuses, st)
	}
	if f.Channel != "" && !contracts.Channel(f.Channel).Valid() {
		return apperr.Invalid("invalid channel", apperr.Field("channel", "invalid", fmt.Sprintf("unknown channel %q", f.Channel)))
	}
	if f.ContactID, err = httpx.QueryUUID(r, "contact_id"); err != nil {
		return err
	}
	// marketplace orders by channel: ?platform=daraz (source.marketplace.platform), ?connection_id=<connect connection>
	if f.Platform = strings.ToLower(strings.TrimSpace(q.Get("platform"))); f.Platform != "" && !platformParamRe.MatchString(f.Platform) {
		return apperr.Invalid("invalid platform", apperr.Field("platform", "invalid", "a channel platform such as shopify or daraz"))
	}
	if f.ConnectionID, err = httpx.QueryUUID(r, "connection_id"); err != nil {
		return err
	}
	if f.BranchID, err = httpx.QueryUUID(r, "branch_id"); err != nil {
		return err
	}
	_, _, loc := m.svc.statsFrame(r.Context(), tid) // the dashboard's business days: the workspace's (BUG-1043)
	if f.From, err = parseDateParam(r, "from", false, loc); err != nil {
		return err
	}
	if f.To, err = parseDateParam(r, "to", true, loc); err != nil {
		return err
	}
	var after orderCursor
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	if has {
		f.After = &after
	}
	rows, err := m.svc.list(r.Context(), tid, f)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(o Order) any { return orderCursor{At: o.CreatedAt, ID: o.ID} }))
}

func (m *Module) getOrder(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	o, err := m.svc.get(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, o)
}

func (m *Module) getOrderByNumber(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	o, err := m.svc.getByNumber(r.Context(), tid, chi.URLParam(r, "number"))
	if err != nil {
		return err
	}
	o, err = m.svc.get(r.Context(), tid, o.ID) // with history
	if err != nil {
		return err
	}
	return httpx.OK(w, o)
}

func (m *Module) updateOrder(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var in UpdateOrderInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	o, err := m.svc.update(r.Context(), tid, id, orderPatch{Customer: in.Customer, ShippingAddress: in.ShippingAddress,
		Notes: in.Notes, DiscountMinor: in.DiscountMinor, DeliveryOverride: in.DeliveryChargeOverrideMinor,
		ClearDeliveryOverr: in.ClearDeliveryOverride, VoucherCode: in.VoucherCode, PaymentMethod: in.PaymentMethod,
		Channel: in.Channel, DeliveryMethod: in.DeliveryMethod, Reason: in.Reason, ExpectedVersion: in.Version})
	if err != nil {
		return err
	}
	return httpx.OK(w, o)
}

func (m *Module) replaceLines(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var in ReplaceLinesInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	o, err := m.svc.updateLines(r.Context(), tid, id, toLineRequests(in.Lines, ""), in.Version)
	if err != nil {
		return err
	}
	return httpx.OK(w, o)
}

func (m *Module) confirmOrder(w http.ResponseWriter, r *http.Request) error {
	return m.moveTo(w, r, contracts.StatusPendingVerification, "confirmed")
}

func (m *Module) cancelOrder(w http.ResponseWriter, r *http.Request) error {
	return m.moveTo(w, r, contracts.StatusCancelled, "cancelled")
}

func (m *Module) moveTo(w http.ResponseWriter, r *http.Request, to contracts.OrderStatus, defReason string) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var in ReasonInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	o, err := m.svc.transition(r.Context(), tid, id, to, orDefault(in.Reason, defReason), transitionOpts{Expected: in.Version, Merchant: true})
	if err != nil {
		return err
	}
	return httpx.OK(w, o)
}

func (m *Module) transitionOrder(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var in TransitionInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	if in.To == "" {
		return fieldErr("to", "required", "target status is required")
	}
	o, err := m.svc.transition(r.Context(), tid, id, in.To, in.Reason, transitionOpts{Expected: in.Version,
		Courier: in.Courier, TrackingID: in.TrackingID, Merchant: true})
	if err != nil {
		return err
	}
	return httpx.OK(w, o)
}

func (m *Module) attachTracking(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var in TrackingInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	o, err := m.svc.attachTracking(r.Context(), tid, id, in.Courier, in.TrackingID, true)
	if err != nil {
		return err
	}
	return httpx.OK(w, o)
}

func (m *Module) recalculateOrder(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	if _, err := m.svc.recalculate(r.Context(), tid, id); err != nil {
		return err
	}
	o, err := m.svc.get(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, o)
}

// --- returns ------------------------------------------------------------------------------

// CreateReturnInput is POST /v1/sales/returns.
type CreateReturnInput struct {
	OrderID     uuid.UUID           `json:"order_id"`
	Lines       []returnLineRequest `json:"lines"` // empty = every unit still returnable
	Reason      string              `json:"reason"`
	Restock     *bool               `json:"restock"`
	RefundMinor *int64              `json:"refund_minor"`
	Notes       string              `json:"notes"`
}

// ReturnActionInput is the body of receive/refund/reject.
type ReturnActionInput struct {
	Restock     *bool  `json:"restock"`      // receive
	RefundMinor *int64 `json:"refund_minor"` // refund
	Reason      string `json:"reason"`       // reject
	Version     *int   `json:"version"`
}

func (m *Module) createReturn(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var in CreateReturnInput
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	ret, err := m.svc.createReturn(r.Context(), tid, createReturnInput{OrderID: in.OrderID, Lines: in.Lines, Reason: in.Reason,
		Restock: in.Restock, RefundMinor: in.RefundMinor, Notes: in.Notes})
	if err != nil {
		return err
	}
	return httpx.Created(w, ret)
}

func (m *Module) listReturns(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	limit, cursor, err := httpx.PageParams(r)
	if err != nil {
		return err
	}
	f := returnFilter{State: strings.TrimSpace(r.URL.Query().Get("state")), Limit: limit + 1}
	if f.State != "" {
		if _, ok := returnTransitions[f.State]; !ok {
			return apperr.Invalid("invalid state", apperr.Field("state", "invalid", fmt.Sprintf("unknown return state %q", f.State)))
		}
	}
	if f.OrderID, err = httpx.QueryUUID(r, "order_id"); err != nil {
		return err
	}
	var after orderCursor
	has, err := httpx.DecodeCursor(cursor, &after)
	if err != nil {
		return err
	}
	if has {
		f.After = &after
	}
	rows, err := m.svc.listReturns(r.Context(), tid, f)
	if err != nil {
		return err
	}
	return httpx.OK(w, httpx.NewPage(rows, limit, func(x Return) any { return orderCursor{At: x.CreatedAt, ID: x.ID} }))
}

func (m *Module) getReturn(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	ret, err := m.svc.getReturn(r.Context(), tid, id)
	if err != nil {
		return err
	}
	return httpx.OK(w, ret)
}

func (m *Module) updateReturn(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var in returnPatch
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	ret, err := m.svc.updateReturn(r.Context(), tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, ret)
}

func (m *Module) returnAction(w http.ResponseWriter, r *http.Request, fn func(tid, id uuid.UUID, in ReturnActionInput) (Return, error)) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.URLParamUUID(r, "id")
	if err != nil {
		return err
	}
	var in ReturnActionInput
	if err := decodeOptional(r, &in); err != nil {
		return err
	}
	ret, err := fn(tid, id, in)
	if err != nil {
		return err
	}
	return httpx.OK(w, ret)
}

func (m *Module) receiveReturn(w http.ResponseWriter, r *http.Request) error {
	return m.returnAction(w, r, func(tid, id uuid.UUID, in ReturnActionInput) (Return, error) {
		return m.svc.receiveReturn(r.Context(), tid, id, in.Restock, in.Version)
	})
}

func (m *Module) refundReturn(w http.ResponseWriter, r *http.Request) error {
	return m.returnAction(w, r, func(tid, id uuid.UUID, in ReturnActionInput) (Return, error) {
		return m.svc.refundReturn(r.Context(), tid, id, in.RefundMinor, in.Version)
	})
}

func (m *Module) rejectReturn(w http.ResponseWriter, r *http.Request) error {
	return m.returnAction(w, r, func(tid, id uuid.UUID, in ReturnActionInput) (Return, error) {
		return m.svc.rejectReturn(r.Context(), tid, id, in.Reason, in.Version)
	})
}

// --- dashboard & metadata -----------------------------------------------------------------

func (m *Module) stats(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	branchID, err := httpx.QueryUUID(r, "branch_id") // B2: one branch's dashboard; a scoped caller's own by default
	if err != nil {
		return err
	}
	st, err := m.svc.stats(r.Context(), tid, branchID)
	if err != nil {
		return err
	}
	return httpx.OK(w, st)
}

// Meta is GET /v1/sales/meta: what the console needs to render order screens.
type Meta struct {
	Statuses       []contracts.OrderStatus                           `json:"statuses"`
	Transitions    map[contracts.OrderStatus][]contracts.OrderStatus `json:"transitions"`
	Channels       []contracts.Channel                               `json:"channels"`
	PaymentMethods []string                                          `json:"payment_methods"`
	ReturnStates   map[string][]string                               `json:"return_states"`
	Settings       MetaSettings                                      `json:"settings"`
	Features       map[string]bool                                   `json:"features"`
}

// MetaSettings are the pricing-relevant settings shown in order entry.
type MetaSettings struct {
	OrderPrefix                     string   `json:"order_prefix"`
	DeliveryChargeInsideDhakaMinor  int64    `json:"delivery_charge_inside_dhaka_minor"`
	DeliveryChargeOutsideDhakaMinor int64    `json:"delivery_charge_outside_dhaka_minor"`
	InsideDhakaDistricts            []string `json:"inside_dhaka_districts"`
	FreeDeliveryOverMinor           int64    `json:"free_delivery_over_minor"`
	VATInclusive                    bool     `json:"vat_inclusive"`
	DefaultTaxBPS                   int64    `json:"default_tax_bps"`
	VerificationMode                string   `json:"verification_mode"`
	AllowManualDiscounts            bool     `json:"allow_manual_discounts"`
	MaxLinesPerOrder                int      `json:"max_lines_per_order"`
	// Country-locked tax (added 2026-12-02): the workspace's regime (BD_VAT, AU_GST, UNCONFIGURED; "" = unknown),
	// the tax's name (VAT, GST, "" when not configured), whether tax is computed at all, and warnings to show.
	TaxRegime   string   `json:"tax_regime"`
	TaxName     string   `json:"tax_name"`
	TaxComputed bool     `json:"tax_computed"`
	TaxWarnings []string `json:"tax_warnings"`
	// The workspace's address and delivery model (added 2026-12-18, BUG-0490): bd_district + bd_zones in Bangladesh
	// (the Dhaka charges above), international + merchant_shipping elsewhere (the merchant's shipping below; districts
	// do not apply, a city does, the phone is optional); "" while the workspace's model cannot be read.
	AddressModel          string   `json:"address_model"`
	DeliveryModel         string   `json:"delivery_model"`
	ShippingFlatRateMinor int64    `json:"shipping_flat_rate_minor"`
	PickupEnabled         bool     `json:"pickup_enabled"`
	ShipToCountries       []string `json:"ship_to_countries"`
	// AddressCountries are the address rules of each country shipped to (international model only; the console's
	// address form labels its fields and offers Australia's states from them), as checkout's page gets them.
	AddressCountries []addressform.Rules `json:"address_countries,omitempty"`
}

func (m *Module) meta(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	cfg, err := m.svc.settings(r.Context(), tid)
	if err != nil {
		return err
	}
	_, vouchersErr := m.svc.vouchers(r.Context(), tid)
	ship := shippingSettingsOf(cfg)
	addressModel, deliveryModel := cfg.delivery.address, cfg.delivery.delivery
	var rules []addressform.Rules
	switch {
	case cfg.delivery.unread != nil: // not known: never Bangladesh's guessed model (creating an order answers 503 until it is)
		addressModel, deliveryModel, ship.ShipToCountries = "", "", []string{}
	case cfg.delivery.international():
		for _, cc := range ship.ShipToCountries {
			rules = append(rules, addressform.RulesFor(cc))
		}
	}
	return httpx.OK(w, Meta{
		Statuses: contracts.OrderStatuses, Transitions: contracts.AllowedTransitions, Channels: contracts.Channels,
		PaymentMethods: []string{PayCOD, PayPrepaid, PayPartial}, ReturnStates: returnTransitions,
		Settings: MetaSettings{OrderPrefix: cfg.OrderPrefix, DeliveryChargeInsideDhakaMinor: cfg.DeliveryChargeInsideDhakaMinor,
			DeliveryChargeOutsideDhakaMinor: cfg.DeliveryChargeOutsideDhakaMinor, InsideDhakaDistricts: cfg.InsideDhakaDistricts,
			FreeDeliveryOverMinor: cfg.FreeDeliveryOverMinor, VATInclusive: cfg.VATInclusive, DefaultTaxBPS: cfg.DefaultTaxBPS,
			VerificationMode: cfg.VerificationMode, AllowManualDiscounts: cfg.AllowManualDiscounts, MaxLinesPerOrder: cfg.MaxLinesPerOrder,
			TaxRegime: cfg.tax.Regime.Code, TaxName: cfg.tax.taxLabel(), TaxComputed: !cfg.tax.Forbidden, TaxWarnings: cfg.tax.warnings(),
			AddressModel: addressModel, DeliveryModel: deliveryModel, ShippingFlatRateMinor: ship.FlatRateMinor,
			PickupEnabled: ship.PickupEnabled, ShipToCountries: ship.ShipToCountries, AddressCountries: rules},
		Features: map[string]bool{
			"returns":  m.deps.Flags.Enabled(r.Context(), tid, FlagReturns),
			"vouchers": vouchersErr == nil,
		},
	})
}

// getShipping is GET /v1/sales/settings/shipping: the workspace's delivery model and, outside Bangladesh, the shipping
// the merchant charges (BUG-0490). 503 workspace_unavailable while the model cannot be read: Bangladesh's guessed
// answer (bd_zones, not editable) would hide an Australian merchant's shipping form.
func (m *Module) getShipping(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	cfg, err := m.svc.settings(r.Context(), tid)
	if err != nil {
		return err
	}
	if err := cfg.delivery.unread; err != nil {
		return err
	}
	return httpx.OK(w, shippingSettingsOf(cfg))
}

// putShipping is PUT /v1/sales/settings/shipping (sales.settings.manage): the merchant sets its own shipping
// (shipping_flat_rate_minor, free_delivery_over_minor, pickup_enabled, pickup_instructions, ship_to_countries). 422
// shipping_operator_set for a Bangladeshi workspace; any other key is 403 setting_operator_only.
func (m *Module) putShipping(w http.ResponseWriter, r *http.Request) error {
	tid, err := httpx.TenantID(r.Context())
	if err != nil {
		return err
	}
	var patch map[string]any
	if err := httpx.Decode(r, &patch); err != nil {
		return err
	}
	if err := m.deps.RefuseIfKilled(r.Context(), tid); err != nil {
		return err
	}
	out, err := m.svc.UpdateShippingSettings(r.Context(), tid, patch)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}
