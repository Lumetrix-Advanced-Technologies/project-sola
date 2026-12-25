package commerce

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Optional capabilities added for the alpha's Phase 2 (2026-12-07; alpha-plan §5 P2g, P2h, P2k). Discovered by type
// assertion on a Provider, like LocationLister and WebhookRegistrar.

// --- P2k: WooCommerce self-serve connect (NEW-22, CF-17) --------------------------------------------------------

// VerificationPlace is where a one-time shop verification code was put.
type VerificationPlace struct {
	Where string `json:"where"` // what the shop's administrator opens to read the code
	Ref   string `json:"ref"`   // the adapter's handle to remove it
}

// ShopVerifier puts a one-time code where only the shop's own administrators can read it, so the person who started
// the connection in owletly proves they also run the shop (a consent link approved by someone else's shop owner never
// attaches that shop). WooCommerce: the name of a disabled webhook (WooCommerce → Settings → Advanced → Webhooks).
type ShopVerifier interface {
	PlaceVerificationCode(ctx context.Context, code, notifyURL string) (VerificationPlace, error)
	RemoveVerificationCode(ctx context.Context, place VerificationPlace) error
}

// NewVerificationCode returns an 8-digit one-time code (crypto/rand).
func NewVerificationCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(100_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%08d", n.Int64()), nil
}

// VerificationWebhookName is the name of the disabled WooCommerce webhook carrying the code.
func VerificationWebhookName(code string) string { return "Owletly verification code " + code }

// PlaceVerificationCode implements ShopVerifier: a DISABLED webhook (it never delivers anything) named with the code.
func (p *wooProvider) PlaceVerificationCode(ctx context.Context, code, notifyURL string) (VerificationPlace, error) {
	target := strings.TrimSpace(notifyURL)
	if !strings.HasPrefix(target, "https://") {
		target = "https://owletly.invalid/verification" // never called: the webhook is disabled
	}
	var created wooWebhook
	if _, err := p.call(ctx, http.MethodPost, wooAPIPath+"/webhooks", nil, map[string]any{"name": VerificationWebhookName(code),
		"topic": "order.created", "delivery_url": target, "status": "disabled"}, &created); err != nil {
		return VerificationPlace{}, err
	}
	// Where never contains the code: it is shown to the person in owletly, who must read the code in the shop
	return VerificationPlace{Where: "WooCommerce → Settings → Advanced → Webhooks: the webhook named “Owletly verification code …”",
		Ref: created.ID.String()}, nil
}

// RemoveVerificationCode deletes the verification webhook.
func (p *wooProvider) RemoveVerificationCode(ctx context.Context, place VerificationPlace) error {
	if strings.TrimSpace(place.Ref) == "" {
		return nil
	}
	_, err := p.call(ctx, http.MethodDelete, wooAPIPath+"/webhooks/"+url.PathEscape(place.Ref), url.Values{"force": {"true"}}, nil, nil)
	return err
}

// --- P2g: cancelling the order that lost the last unit (NEW-10, CF-18) ------------------------------------------

// OrderCanceller cancels an order on the channel as the seller (the buyer is refunded by the channel where it
// collected the money). Only for channels where a seller cancellation carries no penalty does connect call it
// without the owner's approval.
type OrderCanceller interface {
	CancelOrder(ctx context.Context, externalOrderID, reason string) error
}

// CancelOrder implements OrderCanceller (WooCommerce). Moving a paid order to "cancelled" refunds nobody in
// WooCommerce (the gateway keeps the money), so a paid order (date_paid set, not cash on delivery) is first refunded
// through its payment gateway — POST /orders/{id}/refunds {amount: what is not refunded yet, api_refund: true} — and
// only then set to cancelled (the shop restocks and emails the buyer). A gateway that cannot refund through the API
// is ErrUnsupported: the order is left as it is and the owner cancels and refunds it in the shop. Idempotent: a
// retry refunds only what is still unrefunded, and an order already cancelled is done.
func (p *wooProvider) CancelOrder(ctx context.Context, externalOrderID, reason string) error {
	id := strings.TrimSpace(externalOrderID)
	if id == "" {
		return ErrNotFound
	}
	path := wooAPIPath + "/orders/" + url.PathEscape(id)
	var cur wooOrder
	if _, err := p.call(ctx, http.MethodGet, path, nil, nil, &cur); err != nil {
		return err
	}
	status := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(cur.Status)), "wc-")
	if status == "cancelled" {
		return nil
	}
	o := cur.order()
	paid := cur.DatePaidGMT != nil && strings.TrimSpace(*cur.DatePaidGMT) != ""
	if due := o.Total.Minor - o.Refunded.Minor; paid && o.PaymentMethod != "cod" && status != "refunded" && due > 0 {
		if err := p.refundOrder(ctx, path, map[string]any{"amount": minorDecimal(money.New(due, o.Currency)),
			"reason": lvClean("Owletly: "+reason, 200), "api_refund": true, "api_restock": false}); err != nil {
			return err
		}
	}
	body := map[string]any{"status": "cancelled"}
	if _, err := p.call(ctx, http.MethodPut, path, nil, body, nil); err != nil {
		return err
	}
	_, _ = p.call(ctx, http.MethodPost, wooAPIPath+"/orders/"+url.PathEscape(id)+"/notes", nil,
		map[string]any{"note": "Cancelled by Owletly: " + lvClean(reason, 300), "customer_note": false}, nil)
	return nil
}

// refundOrder creates a gateway refund of an order (POST {orderPath}/refunds). WooCommerce reports a gateway that
// cannot refund (no API refunds, or the gateway refused) as HTTP 500 woocommerce_rest_cannot_create_order_refund,
// which is an answer, not an outage: it becomes ErrUnsupported with the shop's message. Other failures map like call.
func (p *wooProvider) refundOrder(ctx context.Context, orderPath string, body map[string]any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return apperr.Internal(fmt.Errorf("woocommerce: encode refund: %w", err))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.base+orderPath+"/refunds", bytes.NewReader(b))
	if err != nil {
		return apperr.Internal(fmt.Errorf("woocommerce: build request"))
	}
	req.SetBasicAuth(p.ck, p.cs)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.http.Do(req)
	if err != nil {
		if cerr := req.Context().Err(); cerr != nil {
			return cerr
		}
		return ikit.Unavailable(PlatformWooCommerce, errors.New("request failed"))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, liveMaxBody))
	var e wooError
	_ = json.Unmarshal(raw, &e)
	switch {
	case resp.StatusCode < 300:
		return nil
	case strings.Contains(e.Code, "refund"):
		return ErrUnsupported.WithMessage("WooCommerce could not refund the buyer through the order's payment gateway (%s)",
			platformMessage(cmp.Or(e.Message, e.Code)))
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests:
		return ikit.Unavailable(PlatformWooCommerce, fmt.Errorf("HTTP %d", resp.StatusCode))
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrUnauthorized
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound.WithMessage("the WooCommerce order does not exist")
	}
	return unprocessable("woo_error", "WooCommerce refused the refund: "+cmp.Or(e.Message, "HTTP "+strconv.Itoa(resp.StatusCode)))
}

// CancelOrder implements OrderCanceller (Shopify orderCancel: refund to the original payment, restock, notify the
// buyer; reason INVENTORY).
func (p *shopifyProvider) CancelOrder(ctx context.Context, externalOrderID, reason string) error {
	var d struct {
		OrderCancel *struct {
			OrderCancelUserErrors []shopifyUserError `json:"orderCancelUserErrors"`
		} `json:"orderCancel"`
	}
	if err := p.gql(ctx, `mutation owletlyOrderCancel($orderId: ID!, $staffNote: String) {
	orderCancel(orderId: $orderId, reason: INVENTORY, refund: true, restock: true, notifyCustomer: true, staffNote: $staffNote) {
		orderCancelUserErrors { field message code }
	}
}`, map[string]any{"orderId": shopifyGID("Order", externalOrderID), "staffNote": lvClean("Owletly: "+reason, 255)}, &d); err != nil {
		return err
	}
	if d.OrderCancel == nil {
		return unprocessable("shopify_bad_response", "Shopify did not answer the cancellation")
	}
	return shopifyUserErrors(d.OrderCancel.OrderCancelUserErrors)
}

// --- P2h: gateways' settlement reports (NEW-12) -------------------------------------------------------------------

// Settlement report line types (amounts signed: positive = owed to the merchant).
const (
	SettlementSale       = "sale"
	SettlementRefund     = "refund"
	SettlementFee        = "fee"
	SettlementAdjustment = "adjustment"
)

// SettlementLine is one line of a gateway's settlement report.
type SettlementLine struct {
	ExternalOrderID string       `json:"external_order_id,omitempty"`
	Type            string       `json:"type"`
	Amount          money.Amount `json:"amount"` // signed
	Description     string       `json:"description,omitempty"`
}

// SettlementReport is one settlement a payment gateway paid the merchant (a bKash or SSLCOMMERZ app on Shopify, a
// WooCommerce gateway), listing the orders it covers. Net = sum of the lines.
type SettlementReport struct {
	ExternalID string           `json:"external_id"`
	Currency   string           `json:"currency"`
	SettledAt  time.Time        `json:"settled_at"`
	Lines      []SettlementLine `json:"lines"`
}

// Net is the sum of the report's lines.
func (r SettlementReport) Net() int64 {
	n := int64(0)
	for _, l := range r.Lines {
		n += l.Amount.Minor
	}
	return n
}

// SettlementReporter lists the gateway settlement reports a connection's payments settled through (adapters where
// the gateway has an API; the owner imports a CSV otherwise). Reports are returned oldest first after since.
type SettlementReporter interface {
	ListSettlementReports(ctx context.Context, since time.Time) ([]SettlementReport, error)
}

// --- simulator ---------------------------------------------------------------------------------------------------

// simVerification is a code the simulator "shop admin" shows.
type simVerification struct {
	code, ref string
	at        time.Time
	seq       uint64 // placement order: the fake clock often gives two placements the same time
}

// PlaceVerificationCode implements ShopVerifier for the simulator (every key-grant platform: WooCommerce).
func (p *simProvider) PlaceVerificationCode(_ context.Context, code, _ string) (VerificationPlace, error) {
	if p.profile.Auth != AuthKeyGrant {
		return VerificationPlace{}, ErrUnsupported
	}
	a, err := p.begin("verify", "")
	if err != nil {
		return VerificationPlace{}, err
	}
	defer p.s.mu.Unlock()
	a.seq++
	ref := fmt.Sprintf("%s-VC-%d", a.id, a.seq)
	p.s.verifySeq++
	p.s.verifications[key(a.platform, a.id)] = simVerification{code: code, ref: ref, at: p.s.now(), seq: p.s.verifySeq}
	return VerificationPlace{Where: "the simulated shop's admin (TEST): Settings → Advanced → Webhooks, “Owletly verification code …”", Ref: ref}, nil
}

// RemoveVerificationCode implements ShopVerifier for the simulator.
func (p *simProvider) RemoveVerificationCode(_ context.Context, place VerificationPlace) error {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	k := key(p.profile.Platform, p.acct)
	if v, ok := p.s.verifications[k]; ok && v.ref == place.Ref {
		delete(p.s.verifications, k)
	}
	return nil
}

// SimVerificationCode is what the simulated shop's admin shows (TEST pages and tests): the current verification
// code of a simulated account ("" when none).
func (s *Simulator) SimVerificationCode(platform, account string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.verifications[key(platform, account)].code
}

// CancelOrder implements OrderCanceller for the simulator (the channel restores its count, refunds a paid order).
func (p *simProvider) CancelOrder(ctx context.Context, externalOrderID, _ string) error {
	if p.profile.Platform == PlatformAmazon {
		return ErrUnsupported // Amazon: the seller cancels in Seller Central (the owner approves, then cancels by hand)
	}
	_, err := p.SimulateOrderStatus(ctx, externalOrderID, OrderCancelled)
	return err
}

// ListSettlementReports implements SettlementReporter for the simulator: every platform that collects the buyer's
// money through a gateway (store platforms) settles its paid orders through a simulated gateway, one report per
// SimulateGatewaySettlement call.
func (p *simProvider) ListSettlementReports(_ context.Context, since time.Time) ([]SettlementReport, error) {
	if p.profile.Kind != "store" {
		return nil, ErrUnsupported
	}
	a, err := p.begin("settlements", CapOrdersRead)
	if err != nil {
		return nil, err
	}
	defer p.s.mu.Unlock()
	var out []SettlementReport
	for _, r := range p.s.settlements[key(a.platform, a.id)] {
		if r.SettledAt.After(since) {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SettledAt.Before(out[j].SettledAt) })
	return out, nil
}

// SimulateGatewaySettlement records a gateway settlement report for the account (TEST lever and tests): lines as
// given (a sale, its fee, a refund...).
func (p *simProvider) SimulateGatewaySettlement(externalID string, lines []SettlementLine) (SettlementReport, error) {
	a, err := p.begin("simulate_settlement", "")
	if err != nil {
		return SettlementReport{}, err
	}
	defer p.s.mu.Unlock()
	if strings.TrimSpace(externalID) == "" {
		a.seq++
		externalID = fmt.Sprintf("%s-ST-%d", a.id, a.seq)
	}
	r := SettlementReport{ExternalID: externalID, Currency: a.currency, SettledAt: p.s.now(), Lines: lines}
	for i := range r.Lines {
		if r.Lines[i].Amount.Currency == "" {
			r.Lines[i].Amount.Currency = a.currency
		}
	}
	k := key(a.platform, a.id)
	p.s.settlements[k] = append(p.s.settlements[k], r)
	return r, nil
}

// SimGatewaySettler is the simulator's settlement lever (type-asserted by connect's simulate endpoint and tests).
type SimGatewaySettler interface {
	SimulateGatewaySettlement(externalID string, lines []SettlementLine) (SettlementReport, error)
}

var (
	_ ShopVerifier       = (*wooProvider)(nil)
	_ OrderCanceller     = (*wooProvider)(nil)
	_ OrderCanceller     = (*shopifyProvider)(nil)
	_ ShopVerifier       = (*simProvider)(nil)
	_ OrderCanceller     = (*simProvider)(nil)
	_ SettlementReporter = (*simProvider)(nil)
	_ SimGatewaySettler  = (*simProvider)(nil)
)

// SimVerificationCodeByShop is SimVerificationCode for the simulated account of a shop domain (the TEST shop admin
// and tests know the shop, not the simulated account id).
func (s *Simulator) SimVerificationCodeByShop(platform, shop string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	shop = strings.ToLower(strings.TrimSpace(shop))
	for k, v := range s.verifications {
		if a, ok := s.accounts[k]; ok && a.platform == platform && strings.EqualFold(a.shop, shop) {
			return v.code
		}
	}
	return ""
}

// SimLatestVerificationCode is the verification code placed most recently on any simulated account of the platform
// (tests that do not know the simulated account id).
func (s *Simulator) SimLatestVerificationCode(platform string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var best uint64
	code := ""
	for k, v := range s.verifications {
		if strings.HasPrefix(k, platform+"/") && v.seq >= best {
			best, code = v.seq, v.code
		}
	}
	return code
}

// SimLocationAvailable is the quantity last set for a variant at one channel location (tests of the location mapping,
// NEW-37): ok false when nothing was ever set there.
func (s *Simulator) SimLocationAvailable(platform, account, variant, location string) (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.locAvail[key(platform, account)+"|"+variant+"|"+location]
	return v, ok
}
