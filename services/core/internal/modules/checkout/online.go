package checkout

// Pay-first checkout (online prepayment, ADR-0021 Flow B).
//
// The payment choices on the page follow the workspace's country pack (contracts.Workspace → Pack: Bangladesh =
// cash on delivery + bKash + Nagad — plus card through the merchant's own SSLCommerz store while the operator's card
// contingency switch is on, D-585 / D-586 — elsewhere = card) filtered by the store's payment_methods setting; an online
// method is offered only when a payments provider serving it is available, enabled and ready (contracts.Payments.
// ListProviders), as "online:<provider>" — in Bangladesh the shopper chooses bKash or Nagad (both first-class,
// founders' decision 2026-12-02; the order records the chosen provider, the attempt is opened with it).
//
// Submitting "online:<provider>" on a cart link:
//
//  1. prices through sales (never client totals), holds the stock (reservation "checkout:<link id>", TTL = the
//     payment attempt's lifetime + online_hold_grace_minutes; a live link keeps its own stock lock) and creates the
//     order as a DRAFT adopting that hold — all in the submit transaction, with the link marked used;
//  2. after the commit, opens a payment attempt (contracts.Payments.CreatePayment, purpose order_prepayment, ref
//     the order, amount = the order total, return URL = the order's tracking page, idempotency key
//     "checkout:<order id>:<attempt number>") and answers next_action {type: pay_online, payment_url};
//  3. payments.payment.captured → the capture is recorded on the order (Orders.RecordPayment, the dedupe key sales'
//     own consumer uses), the hold is pinned and the order is confirmed (→ pending_verification, already paid, so
//     shield short-circuits it to PREPAID / auto-approve) in one transaction;
//  4. payments.payment.failed / expired / cancelled → the hold is released and the order waits: POST …/pay opens a
//     new attempt (the hold is taken again), POST …/cod switches it to cash on delivery when the store offers COD.
//
// A payment is never accepted on the customer's redirect: only the payments events (verified webhooks / pulls)
// move the order. Everything is idempotent: the submit is replay-safe, attempts are keyed by number, consumers act
// only on the current attempt and on the row's state, and a capture always records the money.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/ports"
)

// PayKind is one of the payment option kinds below.
type PayKind = string

// Payment option kinds.
const (
	PayKindCOD     PayKind = "cod"
	PayKindOnline  PayKind = "online"
	PayKindAdvance PayKind = "advance" // legacy: shield's advance-fee flow collects it after the order is placed
)

// Next actions of a pay-first order.
const (
	NextPayOnline     = "pay_online"
	NextPaymentFailed = "payment_failed"
	NextPaid          = "paid"
)

// OnlineState is one of the constants below.
type OnlineState = string

// Online payment states (checkout.online_payments.state).
const (
	OnlineAwaiting  OnlineState = "awaiting_payment"
	OnlinePaid      OnlineState = "paid"
	OnlineFailed    OnlineState = "failed"
	OnlineCOD       OnlineState = "cod_fallback"
	OnlineReview    OnlineState = "needs_review" // money captured but the order could not be confirmed (stock gone, order cancelled)
	OnlineCancelled OnlineState = "cancelled"    // the order was cancelled before it was paid
)

// payments.* events checkout consumes.
var paymentEvents = []string{contracts.EventPaymentCaptured, contracts.EventPaymentFailed, contracts.EventPaymentExpired,
	contracts.EventPaymentCancelled}

const (
	subOnlinePayment  = "online_payment"
	refTypeOrder      = "sales.order"
	defaultAttemptTTL = 30 // minutes, when payments' attempt_ttl_minutes cannot be read
)

var (
	errNotOnline = apperr.Unprocessable("not_an_online_payment", "this order is not paid online")
	errNoCOD     = apperr.Unprocessable("cod_not_available", "cash on delivery is not available for this store")
	errPaidOnce  = apperr.Conflict("already_paid", "this order has already been paid")
	// errCardSiteIncomplete: a new SSLCommerz card attempt while the shop's pages no longer carry what SSLCommerz's
	// website review lists (BUG-0600); the attempt fails as "unavailable" and the shopper may pay on delivery instead.
	errCardSiteIncomplete = apperr.Unprocessable("provider_unavailable",
		"paying by card is not possible right now: the shop's details and policies are incomplete (pay on delivery instead)")
)

// onlinePayment is a row of checkout.online_payments.
type onlinePayment struct {
	ID             uuid.UUID
	TenantID       uuid.UUID
	LinkID         uuid.UUID
	OrderID        uuid.UUID
	Provider       string
	Method         string
	ReservationRef string
	OwnReservation bool
	AmountMinor    int64
	Currency       string
	State          string
	AttemptNo      int
	AttemptID      *uuid.UUID
	PaidAttemptID  *uuid.UUID
	FailureCode    string
	ReturnURL      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	PaidAt         *time.Time
	ConfirmedAt    *time.Time
}

// PublicOnlinePayment is the online prepayment of a pay-first order on the status page (no PII, no card data).
type PublicOnlinePayment struct {
	State        OnlineState `json:"state"`    // awaiting_payment | paid | failed | cod_fallback | needs_review | cancelled
	Provider     string      `json:"provider"` // bkash | nagad | stripe
	Method       string      `json:"method"`   // bkash | nagad | card
	Mode         string      `json:"mode,omitempty"`
	AmountMinor  int64       `json:"amount_minor"`
	Currency     string      `json:"currency"`
	Attempts     int         `json:"attempts"`
	FailureCode  string      `json:"failure_code,omitempty"`
	CanRetry     bool        `json:"can_retry"`
	CODAvailable bool        `json:"cod_available"`
}

// --- ports ----------------------------------------------------------------------------------------------------

func (s *service) payments() (contracts.Payments, bool) {
	p, err := ports.Get[contracts.Payments](s.d.Ports)
	return p, err == nil
}

func (s *service) inventory() (contracts.Inventory, bool) {
	i, err := ports.Get[contracts.Inventory](s.d.Ports)
	return i, err == nil
}

// pack is the workspace's country pack (contracts.Workspace); the default pack (Bangladesh) when identity is not
// reachable, which is also what a workspace without a country gets.
func (s *service) pack(ctx context.Context, tenantID uuid.UUID) countrypack.Pack {
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if p, err := ws.Profile(ctx, tenantID); err == nil {
			return p.Pack
		}
	}
	return countrypack.For("")
}

// workspaceName is the business owner's workspace name (contracts.Workspace), the seller shown on the shopper's page
// when the store has no merchant_name of its own; "" when identity is not reachable.
func (s *service) workspaceName(ctx context.Context, tenantID uuid.UUID) string {
	if ws, err := ports.Get[contracts.Workspace](s.d.Ports); err == nil {
		if p, err := ws.Profile(ctx, tenantID); err == nil {
			return strings.TrimSpace(p.Name)
		}
	}
	return ""
}

// --- payment choices ------------------------------------------------------------------------------------------

var choiceLabels = map[string][2]string{
	PayCOD:                          {"Cash on delivery", "ক্যাশ অন ডেলিভারি"},
	PayKindOnline + ":" + PayBkash:  {"Pay now with bKash", "এখনই বিকাশে পেমেন্ট করুন"},
	PayKindOnline + ":" + PayNagad:  {"Pay now with Nagad", "এখনই নগদে পেমেন্ট করুন"},
	PayKindOnline + ":" + PayCard:   {"Pay now by card (Visa / Mastercard)", "এখনই কার্ডে পেমেন্ট করুন (ভিসা / মাস্টারকার্ড)"},
	PayKindAdvance + ":" + PayBkash: {"Pay in advance with bKash", "বিকাশে অগ্রিম পেমেন্ট"},
	PayKindAdvance + ":" + PayNagad: {"Pay in advance with Nagad", "নগদে অগ্রিম পেমেন্ট"},
}

// paidToNotes tell the shopper who they pay (D-587: the business owner is the seller and is paid directly; the
// platform never receives the money): shown under an online choice whose provider page carries a gateway's brand
// rather than the shop's. Shopper copy never names the software vendor (owletly appears to shoppers at most as the
// optional "Powered by owletly" footer, which the merchant can turn off).
var paidToNotes = map[string][2]string{
	"sslcommerz": {"You pay the shop directly on SSLCommerz's secure page. You enter your card details only there, never on this page.",
		"আপনি SSLCommerz-এর নিরাপদ পেজে সরাসরি দোকানকে পেমেন্ট করবেন। কার্ডের তথ্য শুধু সেখানেই দেবেন, এই পেজে কখনো নয়।"},
}

func labelFor(kind, method string) (string, string) {
	key := method
	if kind != PayKindCOD {
		key = kind + ":" + method
	}
	if l, ok := choiceLabels[key]; ok {
		return l[0], l[1]
	}
	return "Pay with " + method, "Pay with " + method
}

// usableProviders maps a checkout method to the payments provider that can take it now for the tenant (available
// in the pack, enabled, ready; the pack default first).
func (s *service) usableProviders(ctx context.Context, tenantID uuid.UUID) map[string]contracts.PaymentProviderStatus {
	out := map[string]contracts.PaymentProviderStatus{}
	pay, ok := s.payments()
	if !ok {
		return out
	}
	ps, err := pay.ListProviders(ctx, tenantID)
	if err != nil {
		s.d.Log.Warn("checkout: payment providers unavailable; online payment not offered", "err", err)
		return out
	}
	for _, p := range ps {
		if !p.Available || !p.Enabled || !p.Ready {
			continue
		}
		for _, m := range p.Methods {
			if cur, taken := out[m]; !taken || (p.Default && !cur.Default) {
				out[m] = p
			}
		}
	}
	return out
}

// paymentChoices are the payment options of a cart link: the country pack's checkout methods (default first)
// that payment_methods allows — online ones only through a usable payments provider, and not where the merchant's
// goods are not ready to ship (payFirstNeedsReadyGoods), wallets without one only as the legacy advance choice
// (legacy_wallet_methods) — and cash on delivery as a last resort when nothing else is left (a store must always be
// able to take an order).
func (s *service) paymentChoices(ctx context.Context, tenantID uuid.UUID, cfg Settings) *PublicPayment {
	pack := s.pack(ctx, tenantID)
	usable := s.usableProviders(ctx, tenantID)
	// the merchant says its goods are not ready to ship: nothing is paid in full online first (BUG-1012)
	notReady := payFirstNeedsReadyGoods(pack) && !s.goodsReadyToShip(ctx, tenantID)
	p := &PublicPayment{Options: []PaymentOption{}}
	add := func(o PaymentOption) {
		if _, dup := p.option(o.Method); !dup {
			p.Options = append(p.Options, o)
		}
	}
	cod := func() {
		l, bn := labelFor(PayKindCOD, PayCOD)
		add(PaymentOption{Method: PayCOD, Kind: PayKindCOD, Label: l, LabelBN: bn})
	}
	// SSLCommerz's website review binds the page its payment is offered on: its card only once the shop's pages carry
	// everything the review lists (BUG-0600; read only when the provider is usable at all)
	var siteReady *bool
	cardSiteReady := func() bool {
		if siteReady == nil {
			ok := s.cardSiteReady(ctx, tenantID)
			siteReady = &ok
		}
		return *siteReady
	}
	legacy := func(m string) {
		l, bn := labelFor(PayKindAdvance, m)
		add(PaymentOption{Method: m, Kind: PayKindAdvance, Label: l, LabelBN: bn})
	}
	// the pack's methods, then its dormant contingency methods (Bangladesh: card through the merchant's own SSLCommerz
	// store, D-585 / D-586) — those only ever through a usable provider, which payments reports only while the
	// operator's contingency switch is on
	methods := append(slices.Clone(pack.CheckoutMethods), pack.CheckoutMethodsGated...)
	for i, m := range methods {
		gated := i >= len(pack.CheckoutMethods)
		if !cfg.allows(m) || (gated && slices.Contains(pack.CheckoutMethods, m)) {
			continue
		}
		if m == PayCOD {
			cod()
			continue
		}
		if prov, ok := usable[m]; ok {
			if notReady {
				continue // not the legacy choice instead either: shield sends a prepayment above its cap to review
			}
			if prov.Name == countrypack.ProviderSSLCommerz && !cardSiteReady() {
				continue // the shop's setup checklist (console) says what is missing
			}
			l, bn := labelFor(PayKindOnline, m)
			o := PaymentOption{Method: PayOnlinePrefix + prov.Name, Kind: PayKindOnline, Label: l, LabelBN: bn, Provider: prov.Name,
				Channel: m, Mode: prov.Mode}
			if n, ok := paidToNotes[prov.Name]; ok {
				o.Note, o.NoteBN = n[0], n[1]
			}
			add(o)
		} else if !gated && cfg.LegacyWalletMethods && IsAdvanceMethod(m) {
			legacy(m)
		}
	}
	if len(p.Options) == 0 && cfg.allows(PayCOD) {
		cod()
	}
	if len(p.Options) == 0 {
		return p
	}
	// a cart with a pre-order line is never paid in full online here (BUG-1012)
	p.OnlineBlockedForPreOrder = payFirstNeedsReadyGoods(pack) && slices.ContainsFunc(p.Options, func(o PaymentOption) bool { return o.Kind == PayKindOnline })
	p.Default = p.Options[0].Method
	if d := pack.DefaultCheckoutMethod(); d == PayCOD && p.offersCOD() {
		p.Default = PayCOD
	}
	return p
}

// salesPaymentMethod is the payment method the order is created with: the provider of an online choice (sales
// stores it as prepaid by that provider), else the choice itself.
func salesPaymentMethod(o PaymentOption) string {
	if o.Kind == PayKindOnline {
		return o.Provider
	}
	return o.Method
}

// holdTTL is how long a pay-first order holds its stock: the payment attempt's lifetime (payments' effective
// attempt_ttl_minutes, read-only; 30 when payments is not there) plus online_hold_grace_minutes.
func (s *service) holdTTL(ctx context.Context, tenantID uuid.UUID, cfg Settings) time.Duration {
	var p struct {
		AttemptTTLMinutes int `json:"attempt_ttl_minutes"`
	}
	ttl := defaultAttemptTTL
	if err := s.d.Settings.Decode(ctx, tenantID, "payments", &p); err == nil && p.AttemptTTLMinutes > 0 {
		ttl = p.AttemptTTLMinutes
	}
	return time.Duration(ttl+max(cfg.OnlineHoldGraceMinutes, 0)) * time.Minute
}

// --- submit ---------------------------------------------------------------------------------------------------

// placeOnline creates the draft order of a pay-first submit inside the submit transaction: the stock is held first
// (a live link keeps its lock), then the order is created as a draft adopting that hold.
func (s *service) placeOnline(ctx context.Context, orders contracts.Orders, l Link, picks []pickedLine, cust customerDetails,
	contactID *uuid.UUID, opt PaymentOption, hold time.Duration) (contracts.OrderSnapshot, string, bool, error) {
	ref, own := l.ReservationRef, false
	if ref == "" {
		if inv, ok := s.inventory(); ok {
			lines, err := s.holdLines(ctx, l.TenantID, picks)
			if err != nil {
				return contracts.OrderSnapshot{}, "", false, err
			}
			if len(lines) > 0 {
				ref, own = "checkout:"+l.ID.String(), true
				if _, err := inv.Reserve(ctx, l.TenantID, contracts.ReserveRequest{Ref: ref, Lines: lines, TTL: hold}); err != nil {
					return contracts.OrderSnapshot{}, "", false, err
				}
			}
		}
	}
	in, opts := quoteInput(l, picks, cust.Address.District, salesPaymentMethod(opt), cust.VoucherCode)
	in.DeliveryMethod = cust.deliveryMethod()
	opts.ReservationRef = ref
	in.IdempotencyKey = "checkout:" + l.ID.String()
	in.ContactID = contactID
	in.Customer = contracts.Customer{Name: cust.Name, Phone: cust.Phone}
	in.ShippingAddress = cust.Address
	in.Notes = cust.Note
	in.Submit = false // a draft until the payment is captured
	snap, err := orders.CreateOrderWith(ctx, l.TenantID, in, opts)
	return snap, ref, own, err
}

// errPrepayPreOrder refuses paying online in full for a cart with a pre-order line where the country forbids it
// (PublicPayment.OnlineBlockedForPreOrder, BUG-1012).
var errPrepayPreOrder = apperr.Unprocessable("prepayment_not_for_pre_order",
	"Pre-order items cannot be paid in full in advance. Choose cash on delivery; the shop may ask a small advance.")

// payFirstNeedsReadyGoods reports whether the workspace's country forbids taking the full price online before
// delivery for goods not ready to ship: Bangladesh allows at most 10 % of the goods value in advance for them (DCOG
// 2021 ৩.২.১০; D-541, D-1472). Goods are not ready when the merchant says so (goodsReadyToShip: no online choice at
// all) or when a line is a pre-order (no stock to ship yet: not for that cart, PublicPayment.OnlineBlockedForPreOrder),
// the same reading as shield's capped advances (advanceRules.readyToShip, BUG-0502). Pay-first collects the whole
// price, which cannot be capped, so it is not offered for them (BUG-1012).
func payFirstNeedsReadyGoods(pack countrypack.Pack) bool {
	return pack.Code == countrypack.CodeBD
}

// shieldModuleID owns the merchant's ready-to-ship attestation (read-only here, like payments' attempt TTL).
const shieldModuleID = "shield"

// goodsReadyToShip is the merchant's attestation that its goods are in the country and ready to hand to a courier
// (shield's advance_fee_goods_ready_to_ship; on when shield is not installed, as shield's default). Settings that
// cannot be read count as not ready: the stricter reading only withholds pay-first, cash on delivery still orders.
func (s *service) goodsReadyToShip(ctx context.Context, tenantID uuid.UUID) bool {
	var sh struct {
		Ready *bool `json:"advance_fee_goods_ready_to_ship"`
	}
	if err := s.d.Settings.Decode(ctx, tenantID, shieldModuleID, &sh); err != nil {
		if apperr.IsNotFound(err) {
			return true
		}
		s.d.Log.Warn("checkout: shield settings unavailable; online payment not offered", "err", err)
		return false
	}
	return sh.Ready == nil || *sh.Ready
}

// hasPreOrder reports whether one of picks is a pre-order (no stock to ship yet), as the catalog quotes it now.
func (s *service) hasPreOrder(ctx context.Context, tenantID uuid.UUID, picks []pickedLine) (bool, error) {
	cat, err := s.catalog()
	if err != nil {
		return false, err
	}
	for _, p := range picks {
		if p.Qty <= 0 {
			continue
		}
		q, err := cat.QuotePrice(ctx, tenantID, p.ProductID, s.now())
		if err != nil {
			if apperr.IsNotFound(err) {
				continue // a removed product is refused when the order is placed
			}
			return false, err
		}
		if q.PreOrder {
			return true, nil
		}
	}
	return false, nil
}

// holdLines are the lines to hold for picks: pre-order lines hold nothing (sales never reserves them either).
func (s *service) holdLines(ctx context.Context, tenantID uuid.UUID, picks []pickedLine) ([]contracts.ReserveLine, error) {
	cat, err := s.catalog()
	if err != nil {
		return nil, err
	}
	var out []contracts.ReserveLine
	for _, p := range picks {
		if p.Qty <= 0 {
			continue
		}
		q, err := cat.QuotePrice(ctx, tenantID, p.ProductID, s.now())
		if err != nil && !apperr.IsNotFound(err) {
			return nil, err
		}
		if err == nil && q.PreOrder {
			continue
		}
		out = append(out, contracts.ReserveLine{ProductID: p.ProductID, Qty: p.Qty})
	}
	return out, nil
}

// --- attempts -------------------------------------------------------------------------------------------------

// ensureAttempt makes sure a pay-first order has a payment attempt to send the customer to: the current one while
// it is open (or already paid), else — when the order has none yet, or retry and the last one closed — a new one
// with the next number. It returns the row and the attempt (nil when there is none: the row is failed or done).
func (s *service) ensureAttempt(ctx context.Context, tenantID, orderID uuid.UUID, cfg Settings, retry bool) (onlinePayment, *contracts.PaymentAttempt, error) {
	pay, ok := s.payments()
	if !ok {
		return onlinePayment{}, nil, apperr.Unavailable("payments_unavailable", "online payments are not available right now")
	}
	row, found, err := s.onlineFor(ctx, tenantID, orderID)
	if err != nil || !found {
		if err == nil {
			err = errNotOnline
		}
		return row, nil, err
	}
	if row.State != OnlineAwaiting && !(retry && row.State == OnlineFailed) {
		return row, nil, nil
	}
	if row.AttemptID != nil {
		a, err := pay.GetAttempt(ctx, tenantID, *row.AttemptID)
		if err != nil {
			return row, nil, err
		}
		if contracts.PaymentStatusOpen(a.Status) || contracts.PaymentStatusPaid(a.Status) || !retry {
			return row, &a, nil
		}
	}
	// a new attempt (or the in-flight one, same number = same idempotency key)
	var n int
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, found, err := s.st.onlineByOrder(ctx, tx, orderID, true)
		if err != nil || !found {
			return err
		}
		if cur.State != OnlineAwaiting && cur.State != OnlineFailed {
			row = cur
			return nil
		}
		if cur.AttemptID != nil || cur.AttemptNo == 0 || cur.State == OnlineFailed {
			cur.AttemptNo++
		}
		n = cur.AttemptNo
		cur.AttemptID, cur.State, cur.FailureCode = nil, OnlineAwaiting, ""
		if cur.OwnReservation && n > 1 { // the hold was released when the last attempt closed: take it again
			if err := s.retake(db.WithTx(ctx, tx), tx, tenantID, cur, s.holdTTL(ctx, tenantID, cfg)); err != nil {
				return err
			}
		}
		row = cur
		return s.st.updateOnline(ctx, tx, &cur, s.now())
	})
	if err != nil || n == 0 {
		return row, nil, err
	}
	orders, err := s.orders()
	if err != nil {
		return row, nil, err
	}
	o, err := orders.GetOrder(ctx, tenantID, orderID)
	if err != nil {
		return row, nil, err
	}
	if o.Status != contracts.StatusDraft {
		return row, nil, nil
	}
	due := o.Totals.Due
	if !due.IsPositive() {
		return row, nil, nil // nothing left to pay (recorded meanwhile)
	}
	var a contracts.PaymentAttempt
	if retry && row.Provider == countrypack.ProviderSSLCommerz && !s.cardSiteReady(ctx, tenantID) {
		// the card is paid again only while the shop's pages still carry what SSLCommerz's review lists, as when it was
		// offered (BUG-0600): a policy withdrawn or a detail cleared since the order fails the new attempt instead
		err = errCardSiteIncomplete
	} else {
		a, err = pay.CreatePayment(ctx, tenantID, contracts.PaymentRequest{Purpose: contracts.PaymentPurposeOrderPrepayment, RefType: refTypeOrder,
			RefID: orderID, Amount: due, Description: "Order " + o.Number,
			Customer:  contracts.PaymentCustomer{Name: o.Customer.Name, Phone: o.Customer.Phone, Email: o.Customer.Email},
			ReturnURL: row.ReturnURL, CancelURL: row.ReturnURL, Provider: row.Provider,
			IdempotencyKey: fmt.Sprintf("checkout:%s:%d", orderID, n)})
	}
	if err != nil {
		code := "payment_unavailable"
		if ae, ok := apperr.As(err); ok {
			code = ae.Code
		}
		s.d.Log.Warn("checkout: could not open the online payment", "order", orderID, "attempt", n, "err", err)
		if ferr := s.closeOnline(ctx, tenantID, orderID, nil, n, code); ferr != nil {
			return row, nil, ferr
		}
		row.State, row.FailureCode = OnlineFailed, code
		return row, nil, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, found, err := s.st.onlineByOrder(ctx, tx, orderID, true)
		if err != nil || !found {
			return err
		}
		if cur.AttemptNo == n && cur.AttemptID == nil {
			id := a.ID
			cur.AttemptID = &id
			if err := s.st.updateOnline(ctx, tx, &cur, s.now()); err != nil {
				return err
			}
		}
		row = cur
		return nil
	})
	if err != nil {
		return row, nil, err
	}
	if contracts.PaymentStatusFinal(a.Status) && !contracts.PaymentStatusPaid(a.Status) { // declined at once
		if err := s.closeOnline(ctx, tenantID, orderID, &a.ID, n, orDefault(a.FailureCode, "payment_"+a.Status)); err != nil {
			return row, nil, err
		}
		row.State, row.FailureCode = OnlineFailed, orDefault(a.FailureCode, "payment_"+a.Status)
	}
	return row, &a, nil
}

// retake holds the stock of an online order again (its hold was released when an attempt closed). A hold that is
// still active is kept as is; an insufficient stock answers 422 insufficient_stock.
func (s *service) retake(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, row onlinePayment, ttl time.Duration) error {
	inv, ok := s.inventory()
	if !ok || row.ReservationRef == "" {
		return nil
	}
	r, err := inv.GetReservation(ctx, tenantID, row.ReservationRef)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	switch r.Status {
	case contracts.ReservationActive, contracts.ReservationCommitted:
		return nil
	case contracts.ReservationExpired:
		return nil // sales learnt it from stock.reservation.expired and reserves for the order itself on confirm
	}
	lines := make([]contracts.ReserveLine, 0, len(r.Lines))
	for _, l := range r.Lines {
		wh := l.WarehouseID
		lines = append(lines, contracts.ReserveLine{ProductID: l.ProductID, WarehouseID: &wh, Qty: l.Qty})
	}
	if len(lines) == 0 {
		return nil
	}
	return savepoint(ctx, tx, func() error {
		_, err := inv.Reserve(ctx, tenantID, contracts.ReserveRequest{Ref: row.ReservationRef, Lines: lines, TTL: ttl})
		return err
	})
}

// pin removes the TTL of an online order's own hold once the order is confirmed (Release + Reserve TTL 0 on the same
// ref inside the caller's transaction, like live's lock conversion): from then on the order holds its stock like any
// confirmed order. A released hold is taken again (insufficient stock fails the confirmation); an expired one is
// left to sales (it reserves for the order itself).
func (s *service) pin(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, row onlinePayment) error {
	inv, ok := s.inventory()
	if !ok || !row.OwnReservation || row.ReservationRef == "" {
		return nil
	}
	r, err := inv.GetReservation(ctx, tenantID, row.ReservationRef)
	if err != nil {
		if apperr.IsNotFound(err) {
			return nil
		}
		return err
	}
	if r.Status == contracts.ReservationExpired || r.Status == contracts.ReservationCommitted {
		return nil
	}
	lines := make([]contracts.ReserveLine, 0, len(r.Lines))
	for _, l := range r.Lines {
		wh := l.WarehouseID
		lines = append(lines, contracts.ReserveLine{ProductID: l.ProductID, WarehouseID: &wh, Qty: l.Qty})
	}
	if len(lines) == 0 {
		return nil
	}
	return savepoint(ctx, tx, func() error {
		if r.Status == contracts.ReservationActive {
			if err := inv.Release(ctx, tenantID, row.ReservationRef); err != nil {
				return err
			}
		}
		_, err := inv.Reserve(ctx, tenantID, contracts.ReserveRequest{Ref: row.ReservationRef, Lines: lines, TTL: 0})
		return err
	})
}

// release frees an online order's own hold (the attempt closed without money); idempotent.
func (s *service) release(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, row onlinePayment) {
	inv, ok := s.inventory()
	if !ok || !row.OwnReservation || row.ReservationRef == "" {
		return
	}
	if err := savepoint(ctx, tx, func() error { return inv.Release(ctx, tenantID, row.ReservationRef) }); err != nil && !apperr.IsNotFound(err) {
		s.d.Log.Warn("checkout: could not release an online order's stock hold", "ref", row.ReservationRef, "err", err)
	}
}

// closeOnline marks the current attempt (number n, or attempt id) of an awaiting order failed and releases its hold.
func (s *service) closeOnline(ctx context.Context, tenantID, orderID uuid.UUID, attemptID *uuid.UUID, n int, code string) error {
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		row, found, err := s.st.onlineByOrder(ctx, tx, orderID, true)
		if err != nil || !found || row.State != OnlineAwaiting {
			return err
		}
		current := (attemptID != nil && row.AttemptID != nil && *row.AttemptID == *attemptID) || (n > 0 && row.AttemptNo == n)
		if !current {
			return nil // an older attempt closed: the current one decides
		}
		row.State, row.FailureCode = OnlineFailed, truncateRunes(code, 60)
		if attemptID != nil && row.AttemptID == nil {
			row.AttemptID = attemptID
		}
		s.release(db.WithTx(ctx, tx), tx, tenantID, row)
		if err := s.st.updateOnline(ctx, tx, &row, s.now()); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "checkout.online_payment.failed", Resource: "checkout.online_payment",
			ResourceID: row.ID.String(), After: map[string]any{"order_id": orderID, "attempt_no": row.AttemptNo, "failure_code": row.FailureCode},
			At: s.now(), Actor: audit.System("checkout")})
	})
}

// --- payments events --------------------------------------------------------------------------------------------

// onPaymentEvent moves a pay-first order on its payment's outcome.
func (s *service) onPaymentEvent(ctx context.Context, e events.Event) error {
	var p contracts.PaymentEvent
	if err := e.Decode(&p); err != nil {
		return events.Permanent(errBadPayload(e.Type))
	}
	if p.RefType != refTypeOrder || p.Purpose != contracts.PaymentPurposeOrderPrepayment || p.RefID == uuid.Nil || p.AttemptID == uuid.Nil {
		return nil
	}
	ctx = audit.WithActor(ctx, audit.System("checkout"))
	if e.Type == contracts.EventPaymentCaptured {
		return s.confirmPaid(ctx, e.TenantID, p)
	}
	code := strings.TrimPrefix(e.Type, "payments.payment.")
	if p.FailureCode != "" {
		code = p.FailureCode
	} else {
		code = "payment_" + code
	}
	return s.closeOnline(ctx, e.TenantID, p.RefID, &p.AttemptID, 0, code)
}

// confirmPaid records a captured online payment on the order and confirms the draft (→ pending_verification,
// already paid) in one transaction. Money is always recorded; when the order cannot be confirmed (stock gone, the
// order was cancelled meanwhile) the row is flagged needs_review for the merchant (refund or confirm by hand).
func (s *service) confirmPaid(ctx context.Context, tenantID uuid.UUID, p contracts.PaymentEvent) error {
	orders, err := s.orders()
	if err != nil {
		return err
	}
	amt := p.AmountCaptured
	if amt.Minor <= 0 {
		amt = p.Amount
	}
	return s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		row, found, err := s.st.onlineByOrder(ctx, tx, p.RefID, true)
		if err != nil || !found {
			return err
		}
		if row.PaidAttemptID != nil && *row.PaidAttemptID == p.AttemptID {
			return nil // duplicate delivery
		}
		tctx := db.WithTx(ctx, tx)
		var snap contracts.OrderSnapshot
		err = savepoint(tctx, tx, func() error {
			var err error
			snap, err = orders.RecordPayment(tctx, tenantID, row.OrderID, contracts.OrderPayment{DedupeKey: "payments:" + p.AttemptID.String(),
				Kind: contracts.OrderPaymentPrepaid, Method: p.Provider, Reference: p.AttemptID.String(), Amount: amt, ReceivedAt: s.now()})
			return err
		})
		if err != nil {
			if !isClientError(err) {
				return err
			}
			return s.flagReview(ctx, tx, &row, p.AttemptID, codeOf(err))
		}
		now := s.now()
		switch {
		case row.State == OnlinePaid || row.State == OnlineReview || row.State == OnlineCOD:
			// a second capture, or one after the customer switched to cash on delivery: the money is recorded on
			// the order (paid / refund_due tell the merchant); nothing to confirm
			return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "checkout.online_payment.extra_capture", Resource: "checkout.online_payment",
				ResourceID: row.ID.String(), After: map[string]any{"order_id": row.OrderID, "attempt_id": p.AttemptID, "state": row.State}, At: now})
		case snap.Status == contracts.StatusCancelled:
			return s.flagReview(ctx, tx, &row, p.AttemptID, "order_cancelled")
		case snap.Status != contracts.StatusDraft: // confirmed some other way meanwhile (staff)
			row.State, row.PaidAttemptID, row.PaidAt = OnlinePaid, &p.AttemptID, &now
			return s.st.updateOnline(ctx, tx, &row, now)
		}
		err = savepoint(tctx, tx, func() error {
			if err := s.pin(tctx, tx, tenantID, row); err != nil {
				return err
			}
			_, err := orders.Transition(tctx, tenantID, row.OrderID, contracts.StatusPendingVerification, "paid online ("+p.Provider+")")
			return err
		})
		if err != nil {
			if !isClientError(err) {
				return err
			}
			s.d.Log.Warn("checkout: a paid online order could not be confirmed", "order", row.OrderID, "err", err)
			return s.flagReview(ctx, tx, &row, p.AttemptID, codeOf(err))
		}
		row.State, row.PaidAttemptID, row.PaidAt, row.ConfirmedAt, row.FailureCode = OnlinePaid, &p.AttemptID, &now, &now, ""
		if err := s.st.updateOnline(ctx, tx, &row, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "checkout.online_payment.paid", Resource: "checkout.online_payment",
			ResourceID: row.ID.String(), After: map[string]any{"order_id": row.OrderID, "attempt_id": p.AttemptID, "amount_minor": amt.Minor,
				"currency": amt.Currency}, At: now})
	})
}

func (s *service) flagReview(ctx context.Context, tx pgx.Tx, row *onlinePayment, attemptID uuid.UUID, code string) error {
	now := s.now()
	row.State, row.PaidAttemptID, row.PaidAt, row.FailureCode = OnlineReview, &attemptID, &now, truncateRunes(code, 60)
	if err := s.st.updateOnline(ctx, tx, row, now); err != nil {
		return err
	}
	return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "checkout.online_payment.needs_review", Resource: "checkout.online_payment",
		ResourceID: row.ID.String(), After: map[string]any{"order_id": row.OrderID, "attempt_id": attemptID, "reason": row.FailureCode}, At: now})
}

// onlineOrderCancelled closes the online payment of an order cancelled before it was paid: the open attempt is
// cancelled at payments (best effort; a capture racing it is recorded by confirmPaid and flagged for review).
func (s *service) onlineOrderCancelled(ctx context.Context, tenantID, orderID uuid.UUID) error {
	var attempt *uuid.UUID
	err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		row, found, err := s.st.onlineByOrder(ctx, tx, orderID, true)
		if err != nil || !found || (row.State != OnlineAwaiting && row.State != OnlineFailed) {
			return err
		}
		if row.State == OnlineAwaiting {
			attempt = row.AttemptID
		}
		row.State = OnlineCancelled
		return s.st.updateOnline(ctx, tx, &row, s.now())
	})
	if err != nil || attempt == nil {
		return err
	}
	if pay, ok := s.payments(); ok {
		if _, err := pay.CancelAttempt(ctx, tenantID, *attempt, "order cancelled"); err != nil && !errors.Is(err, contracts.ErrPaymentNotCancellable) &&
			!apperr.IsNotFound(err) {
			s.d.Log.Warn("checkout: could not cancel the payment of a cancelled order", "order", orderID, "err", err)
		}
	}
	return nil
}

// --- public: status, retry, cash on delivery --------------------------------------------------------------------

// fillOnline adds the online payment of a pay-first order to its status: while the order is a draft the next action
// is the payment (pay_online, payment_failed, paid).
func (s *service) fillOnline(ctx context.Context, tenantID uuid.UUID, o contracts.OrderSnapshot, cfg Settings, st *PublicStatus) {
	row, found, err := s.onlineFor(ctx, tenantID, o.ID)
	if err != nil || !found {
		return
	}
	pay := s.paymentChoices(ctx, tenantID, cfg)
	pub := &PublicOnlinePayment{State: row.State, Provider: row.Provider, Method: row.Method, AmountMinor: row.AmountMinor, Currency: row.Currency,
		Attempts: row.AttemptNo, FailureCode: row.FailureCode}
	st.Payment = pub
	if o.Status != contracts.StatusDraft {
		return
	}
	var a *contracts.PaymentAttempt
	var attemptErr error // why the open attempt could not be read (nil: read, or none on record)
	if row.State == OnlineAwaiting {
		if row.AttemptID == nil { // the attempt was never opened (the process stopped after the submit): open it now
			// a refusal before the row was read (payments missing) returns no row: keep the one we have
			if r, got, err := s.ensureAttempt(ctx, tenantID, o.ID, cfg, false); r.ID != uuid.Nil {
				row, a, attemptErr = r, got, err
			}
		} else if p, ok := s.payments(); ok {
			got, err := p.GetAttempt(ctx, tenantID, *row.AttemptID)
			if err == nil {
				a = &got
			}
			attemptErr = err
		}
		pub.State, pub.Attempts, pub.FailureCode = row.State, row.AttemptNo, row.FailureCode
	}
	if a != nil {
		pub.Mode, pub.AmountMinor, pub.Currency = a.Mode, a.Amount.Minor, a.Amount.Currency
	}
	retryable := row.State == OnlineFailed || (a != nil && contracts.PaymentStatusFinal(a.Status) && !contracts.PaymentStatusPaid(a.Status))
	// cash on delivery stays on offer for as long as the order is unpaid, also while an attempt is open: ChooseCOD
	// cancels that attempt first (BUG-0456: it used to appear only once the attempt had failed or expired, so a
	// shopper who decided not to pay online waited up to the attempt's TTL for the fallback). Not while payments does
	// not answer for the attempt on record: ChooseCOD could not cancel it either, so the button would only lead to an
	// error. An attempt payments no longer knows is closed, so ChooseCOD goes ahead and the button stays.
	unreadable := row.AttemptID != nil && a == nil && attemptErr != nil && !apperr.IsNotFound(attemptErr)
	cod := pay.offersCOD() && (row.State == OnlineFailed || (row.State == OnlineAwaiting && !unreadable))
	pub.CanRetry = retryable
	na := NextAction{Provider: row.Provider}
	switch {
	case row.State == OnlinePaid || row.State == OnlineReview || (a != nil && contracts.PaymentStatusPaid(a.Status)):
		na.Type = NextPaid
		st.Stage = StageReceived
	case retryable || a == nil:
		pub.CODAvailable = cod
		na.Type, na.FailureCode, na.CanRetry, na.CODAvailable = NextPaymentFailed, orDefault(row.FailureCode, "payment_"+statusOf(a)), true, cod
		if na.FailureCode == "payment_" {
			na.FailureCode = "payment_unavailable"
		}
		pub.FailureCode = na.FailureCode
		st.Stage = StageAwaitingPayment
	default:
		pub.CODAvailable = cod
		amt := a.Amount.Minor
		na.Type, na.PaymentURL, na.AmountMinor, na.Currency, na.ExpiresAt = NextPayOnline, a.NextAction.URL, &amt, a.Amount.Currency, a.ExpiresAt
		na.CODAvailable = cod
		st.Stage = StageAwaitingPayment
	}
	st.NextAction = na
}

func statusOf(a *contracts.PaymentAttempt) string {
	if a == nil {
		return ""
	}
	return a.Status
}

// orderForToken resolves a status-capable token (tracking link, used checkout link, advance link) to its order.
func (s *service) orderForToken(ctx context.Context, token string) (resolved, uuid.UUID, error) {
	r, err := s.resolve(ctx, token, resolveOpts{AllowSubmitted: true, UsedAfterExpiry: true})
	if err != nil {
		return r, uuid.Nil, err
	}
	l := r.Link
	ok := l.OrderID != nil && (l.Purpose == PurposeOrderStatus || (l.Submittable() && l.State(s.now()) == StateSubmitted))
	if !ok {
		return r, uuid.Nil, errLinkNotFound
	}
	return r, *l.OrderID, nil
}

// RetryOnline answers POST /public/v1/checkout/orders/{token}/pay: a new payment attempt for a pay-first order whose
// last one failed (the open one when there is one); the status carries next_action pay_online.
func (s *service) RetryOnline(ctx context.Context, token string, meta reqMeta) (PublicStatus, error) {
	r, orderID, err := s.orderForToken(ctx, token)
	if err != nil {
		return PublicStatus{}, err
	}
	if err := s.hit(ctx, "pay", r.Link, meta, r.Cfg.SubmitAttemptsPerHour); err != nil {
		return PublicStatus{}, err
	}
	ctx = audit.WithActor(ctx, audit.Actor{Type: audit.ActorSystem, ID: "checkout-link:" + r.Link.ID.String(), Name: "customer via checkout link"})
	row, _, err := s.ensureAttempt(ctx, r.Link.TenantID, orderID, r.Cfg, true)
	if err != nil && (!isClientError(err) || errors.Is(err, errNotOnline) || apperr.HasCode(err, "insufficient_stock")) {
		return PublicStatus{}, err
	}
	if row.State == OnlineCOD {
		return PublicStatus{}, apperr.Conflict("cod_chosen", "this order is paid on delivery")
	}
	return s.statusFor(ctx, r.Link.TenantID, orderID, r.Cfg)
}

// ChooseCOD answers POST /public/v1/checkout/orders/{token}/cod: the customer gives up paying online and takes cash
// on delivery (only when the store offers it). The open attempt is cancelled first; a capture that won the race
// keeps the order paid instead.
func (s *service) ChooseCOD(ctx context.Context, token string, meta reqMeta) (PublicStatus, error) {
	r, orderID, err := s.orderForToken(ctx, token)
	if err != nil {
		return PublicStatus{}, err
	}
	tenantID, cfg := r.Link.TenantID, r.Cfg
	if err := s.hit(ctx, "cod", r.Link, meta, cfg.SubmitAttemptsPerHour); err != nil {
		return PublicStatus{}, err
	}
	ctx = audit.WithActor(ctx, audit.Actor{Type: audit.ActorSystem, ID: "checkout-link:" + r.Link.ID.String(), Name: "customer via checkout link"})
	row, found, err := s.onlineFor(ctx, tenantID, orderID)
	if err != nil {
		return PublicStatus{}, err
	}
	if !found {
		return PublicStatus{}, errNotOnline
	}
	switch row.State {
	case OnlineCOD:
		return s.statusFor(ctx, tenantID, orderID, cfg) // idempotent
	case OnlinePaid, OnlineReview:
		return PublicStatus{}, errPaidOnce
	case OnlineCancelled:
		return PublicStatus{}, apperr.Unprocessable("order_cancelled", "this order was cancelled")
	}
	if !s.paymentChoices(ctx, tenantID, cfg).offersCOD() {
		return PublicStatus{}, errNoCOD
	}
	pay, ok := s.payments()
	if ok && row.AttemptID != nil {
		a, err := pay.CancelAttempt(ctx, tenantID, *row.AttemptID, "customer chose cash on delivery")
		switch {
		case err == nil:
		case errors.Is(err, contracts.ErrPaymentNotCancellable) && contracts.PaymentStatusPaid(a.Status):
			if err := s.confirmPaid(ctx, tenantID, eventOf(a)); err != nil {
				return PublicStatus{}, err
			}
			return PublicStatus{}, errPaidOnce
		case errors.Is(err, contracts.ErrPaymentNotCancellable), apperr.IsNotFound(err):
			// already closed: nothing to stop
		default:
			return PublicStatus{}, err
		}
	}
	orders, err := s.orders()
	if err != nil {
		return PublicStatus{}, err
	}
	err = s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
		cur, found, err := s.st.onlineByOrder(ctx, tx, orderID, true)
		if err != nil || !found {
			return err
		}
		if cur.State == OnlineCOD {
			return nil
		}
		if cur.State == OnlinePaid || cur.State == OnlineReview {
			return errPaidOnce
		}
		tctx := db.WithTx(ctx, tx)
		if cur.OwnReservation {
			if err := s.retake(tctx, tx, tenantID, cur, s.holdTTL(ctx, tenantID, cfg)); err != nil {
				return err
			}
		}
		if _, err := orders.SetPaymentMethod(tctx, tenantID, orderID, PayCOD, "customer chose cash on delivery after the online payment"); err != nil {
			return err
		}
		if err := s.pin(tctx, tx, tenantID, cur); err != nil {
			return err
		}
		if _, err := orders.Transition(tctx, tenantID, orderID, contracts.StatusPendingVerification, "customer chose cash on delivery"); err != nil {
			return err
		}
		now := s.now()
		cur.State, cur.ConfirmedAt = OnlineCOD, &now
		if err := s.st.updateOnline(ctx, tx, &cur, now); err != nil {
			return err
		}
		return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "checkout.online_payment.cod_fallback", Resource: "checkout.online_payment",
			ResourceID: cur.ID.String(), After: map[string]any{"order_id": orderID, "attempts": cur.AttemptNo}, At: now})
	})
	if err != nil {
		return PublicStatus{}, err
	}
	return s.statusFor(ctx, tenantID, orderID, cfg)
}

// eventOf turns an attempt into the payload confirmPaid needs (a capture that won a race with a cancellation).
func eventOf(a contracts.PaymentAttempt) contracts.PaymentEvent {
	return contracts.PaymentEvent{AttemptID: a.ID, Number: a.Number, Purpose: a.Purpose, RefType: a.RefType, RefID: a.RefID, Provider: a.Provider,
		Mode: a.Mode, Status: a.Status, Amount: a.Amount, AmountCaptured: a.AmountCaptured, AmountRefunded: a.AmountRefunded}
}

// --- helpers --------------------------------------------------------------------------------------------------

// isClientError reports a deterministic refusal (4xx apperr) as opposed to an outage or a bug.
func isClientError(err error) bool {
	ae, ok := apperr.As(err)
	if !ok {
		return false
	}
	switch ae.Kind {
	case apperr.KindInvalid, apperr.KindUnprocessable, apperr.KindNotFound, apperr.KindConflict, apperr.KindForbidden:
		return true
	}
	return false
}

func codeOf(err error) string {
	if ae, ok := apperr.As(err); ok && ae.Code != "" {
		return ae.Code
	}
	return "confirm_failed"
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

// savepoint runs fn inside a SAVEPOINT of tx: on error the savepoint is rolled back (the transaction stays usable)
// and fn's error returned.
func savepoint(ctx context.Context, tx pgx.Tx, fn func() error) error {
	sp, err := db.Unwrap(tx).Begin(ctx)
	if err != nil {
		return err
	}
	if ferr := fn(); ferr != nil {
		_ = sp.Rollback(ctx)
		return ferr
	}
	return sp.Commit(ctx)
}

// onlineFor reads the online payment of an order.
func (s *service) onlineFor(ctx context.Context, tenantID, orderID uuid.UUID) (onlinePayment, bool, error) {
	var row onlinePayment
	var found bool
	err := s.d.DB.InTenantReadTx(ctx, tenantID, func(tx pgx.Tx) error {
		var err error
		row, found, err = s.st.onlineByOrder(ctx, tx, orderID, false)
		return err
	})
	return row, found, err
}

// newOnline is the row of a pay-first submit.
func newOnline(l Link, snap contracts.OrderSnapshot, opt PaymentOption, ref string, own bool, returnURL string, now time.Time) onlinePayment {
	cur := snap.Totals.Total.Currency
	if cur == "" {
		cur = orDefault(snap.Currency, money.DefaultCurrency)
	}
	return onlinePayment{ID: ids.New(), TenantID: l.TenantID, LinkID: l.ID, OrderID: snap.ID, Provider: opt.Provider, Method: orDefault(opt.Channel, opt.Provider),
		ReservationRef: ref, OwnReservation: own, AmountMinor: snap.Totals.Total.Minor, Currency: strings.ToUpper(cur), State: OnlineAwaiting,
		ReturnURL: returnURL, CreatedAt: now, UpdatedAt: now}
}

// --- store ----------------------------------------------------------------------------------------------------

const onlineCols = `id, tenant_id, link_id, order_id, provider, method, reservation_ref, own_reservation, amount_minor, currency, state,
	attempt_no, attempt_id, paid_attempt_id, failure_code, return_url, created_at, updated_at, paid_at, confirmed_at`

func scanOnline(row pgx.Row) (onlinePayment, error) {
	var o onlinePayment
	err := row.Scan(&o.ID, &o.TenantID, &o.LinkID, &o.OrderID, &o.Provider, &o.Method, &o.ReservationRef, &o.OwnReservation, &o.AmountMinor,
		&o.Currency, &o.State, &o.AttemptNo, &o.AttemptID, &o.PaidAttemptID, &o.FailureCode, &o.ReturnURL, &o.CreatedAt, &o.UpdatedAt,
		&o.PaidAt, &o.ConfirmedAt)
	return o, err
}

func (store) insertOnline(ctx context.Context, tx pgx.Tx, o onlinePayment) error {
	_, err := tx.Exec(ctx, `INSERT INTO checkout.online_payments (`+onlineCols+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)`,
		o.ID, o.TenantID, o.LinkID, o.OrderID, o.Provider, o.Method, o.ReservationRef, o.OwnReservation, o.AmountMinor, o.Currency, o.State,
		o.AttemptNo, o.AttemptID, o.PaidAttemptID, o.FailureCode, o.ReturnURL, o.CreatedAt, o.UpdatedAt, o.PaidAt, o.ConfirmedAt)
	return err
}

func (store) onlineByOrder(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, forUpdate bool) (onlinePayment, bool, error) {
	q := `SELECT ` + onlineCols + ` FROM checkout.online_payments WHERE order_id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	o, err := scanOnline(tx.QueryRow(ctx, q, orderID))
	if errors.Is(err, pgx.ErrNoRows) {
		return o, false, nil
	}
	return o, err == nil, err
}

func (store) updateOnline(ctx context.Context, tx pgx.Tx, o *onlinePayment, now time.Time) error {
	o.UpdatedAt = now
	_, err := tx.Exec(ctx, `UPDATE checkout.online_payments SET state = $2, attempt_no = $3, attempt_id = $4, paid_attempt_id = $5,
		failure_code = $6, updated_at = $7, paid_at = $8, confirmed_at = $9 WHERE id = $1`,
		o.ID, o.State, o.AttemptNo, o.AttemptID, o.PaidAttemptID, o.FailureCode, o.UpdatedAt, o.PaidAt, o.ConfirmedAt)
	return err
}

// onlineStateCounts counts pay-first orders by state (stats).
func (store) onlineStateCounts(ctx context.Context, tx pgx.Tx, from, to time.Time) (map[string]int64, error) {
	rows, err := tx.Query(ctx, `SELECT state, count(*) FROM checkout.online_payments WHERE created_at >= $1 AND created_at < $2 GROUP BY state`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var st string
		var n int64
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}
