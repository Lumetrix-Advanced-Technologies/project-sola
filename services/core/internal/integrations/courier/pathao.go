// Owned by module shield. Consumers must not edit; request changes from the owner.

package courier

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// Pathao Courier merchant API (aladdin). Credentials: client_id, client_secret, username, password,
// store_id, webhook_secret, base_url (optional; sandbox https://courier-api-sandbox.pathao.com).
// Access tokens are cached per client id until shortly before expiry. Pathao has no public cancel API
// (ErrUnsupported). Webhooks carry the shared secret in X-PATHAO-Signature (not an HMAC): shield pulls
// Track before acting (D-057).
type pathao struct {
	cfg  ikit.Config
	base string
	clk  clock.Clock
}

var pathaoTokens = struct {
	sync.Mutex
	m map[string]pathaoToken
}{m: map[string]pathaoToken{}}

type pathaoToken struct {
	token string
	exp   time.Time
}

func init() {
	Adapters.Register("pathao", func(cfg ikit.Config) (Provider, error) {
		for _, k := range []string{"client_id", "client_secret", "username", "password", "store_id"} {
			if _, err := cfg.Cred(k); err != nil {
				return nil, err
			}
		}
		clk := cfg.ClockOrReal()
		return &pathao{cfg: cfg, base: cfg.BaseOr("https://api-hermes.pathao.com"), clk: clk}, nil
	})
}

func (p *pathao) Name() string { return "pathao" }

func (p *pathao) token(ctx context.Context) (string, error) {
	// keyed by every credential (hashed): a token is only reused by the credentials that obtained it
	c := p.cfg.Credentials
	sum := sha256.Sum256([]byte(strings.Join([]string{p.base, c["client_id"], c["client_secret"], c["username"], c["password"]}, "\x00")))
	key := hex.EncodeToString(sum[:])
	pathaoTokens.Lock()
	t, ok := pathaoTokens.m[key]
	pathaoTokens.Unlock()
	if ok && p.clk.Now().Before(t.exp) {
		return t.token, nil
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	in := map[string]string{"client_id": p.cfg.Credentials["client_id"], "client_secret": p.cfg.Credentials["client_secret"],
		"username": p.cfg.Credentials["username"], "password": p.cfg.Credentials["password"], "grant_type": "password"}
	if err := call(ctx, p.cfg.HTTP, "pathao", http.MethodPost, p.base+"/aladdin/api/v1/issue-token", nil, in, &out); err != nil {
		return "", err
	}
	if out.AccessToken == "" {
		return "", ikit.NotConfigured("pathao", "no access token issued")
	}
	life := time.Duration(max(out.ExpiresIn, 600)) * time.Second
	pathaoTokens.Lock()
	pathaoTokens.m[key] = pathaoToken{token: out.AccessToken, exp: p.clk.Now().Add(life - 5*time.Minute)}
	pathaoTokens.Unlock()
	return out.AccessToken, nil
}

func (p *pathao) auth(ctx context.Context) (map[string]string, error) {
	tok, err := p.token(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]string{"Authorization": "Bearer " + tok}, nil
}

// pathaoStatus normalises Pathao order_status / order_status_slug values.
func pathaoStatus(st string) string {
	s := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(st), " ", "_"))
	switch s {
	case "pending", "pickup_requested", "assigned_for_pickup", "pickup_failed":
		return StatusPending
	case "picked":
		return StatusPickedUp
	case "delivered":
		return StatusDelivered
	case "partial_delivery", "partial_delivered":
		return StatusPartialDelivered
	case "return", "returned", "paid_return":
		return StatusReturned
	case "on_hold", "hold":
		return StatusHold
	case "pickup_cancelled", "cancelled":
		return StatusCancelled
	case "":
		return ""
	}
	return StatusInTransit // at the sorting hub, in transit, last-mile hub, assigned for delivery, delivery failed (retried)
}

func (p *pathao) CreateParcel(ctx context.Context, req ParcelRequest) (Parcel, error) {
	hdr, err := p.auth(ctx)
	if err != nil {
		return Parcel{}, notReached(err) // the token grant never books
	}
	weight := float64(max(req.WeightGrams, 500)) / 1000
	in := map[string]any{"store_id": p.cfg.Credentials["store_id"], "merchant_order_id": req.MerchantRef, "recipient_name": req.RecipientName,
		"recipient_phone": localPhone(req.RecipientPhone), "recipient_address": req.Address, "delivery_type": 48, "item_type": 2,
		"special_instruction": req.Note, "item_quantity": max(req.ItemQuantity, 1), "item_weight": weight,
		"amount_to_collect": req.CODAmountMinor / 100, "item_description": req.ItemDescription}
	var out struct {
		Code int `json:"code"`
		Data struct {
			ConsignmentID   string `json:"consignment_id"`
			MerchantOrderID string `json:"merchant_order_id"`
			OrderStatus     string `json:"order_status"`
			DeliveryFee     any    `json:"delivery_fee"`
		} `json:"data"`
		Message string `json:"message"`
	}
	if err := call(ctx, p.cfg.HTTP, "pathao", http.MethodPost, p.base+"/aladdin/api/v1/orders", hdr, in, &out); err != nil {
		return Parcel{}, err
	}
	if out.Data.ConsignmentID == "" {
		return Parcel{}, apperr.Unprocessable("courier_rejected", "pathao: "+orDash(out.Message))
	}
	return Parcel{Provider: "pathao", MerchantRef: req.MerchantRef, TrackingID: out.Data.ConsignmentID, ConsignmentID: out.Data.ConsignmentID,
		Status: orStatus(pathaoStatus(out.Data.OrderStatus), StatusPending), FeeMinor: ikit.TakaMinor(out.Data.DeliveryFee), Currency: "BDT", CreatedAt: p.clk.Now()}, nil
}

func (p *pathao) Track(ctx context.Context, trackingID string) (Tracking, error) {
	hdr, err := p.auth(ctx)
	if err != nil {
		return Tracking{}, err
	}
	var out struct {
		Data struct {
			ConsignmentID string `json:"consignment_id"`
			OrderStatus   string `json:"order_status"`
			Slug          string `json:"order_status_slug"`
			UpdatedAt     string `json:"updated_at"`
			DeliveryFee   any    `json:"delivery_fee"`
			Collected     any    `json:"collected_amount"`
		} `json:"data"`
	}
	if err := call(ctx, p.cfg.HTTP, "pathao", http.MethodGet, p.base+"/aladdin/api/v1/orders/"+url.PathEscape(trackingID)+"/info", hdr, nil, &out); err != nil {
		return Tracking{}, err
	}
	st := pathaoStatus(orStatus(out.Data.Slug, out.Data.OrderStatus))
	at := parseTime(out.Data.UpdatedAt, p.clk.Now())
	tr := Tracking{TrackingID: trackingID, Status: st, UpdatedAt: at, DeliveryFeeMinor: ikit.TakaMinor(out.Data.DeliveryFee)}
	if st != "" {
		tr.Events = []TrackEvent{{Status: st, At: at, Note: out.Data.OrderStatus}}
	}
	if st == StatusDelivered {
		tr.CODCollectedMinor = ikit.TakaMinor(out.Data.Collected)
	}
	return tr, nil
}

func (p *pathao) CancelParcel(context.Context, string) (Tracking, error) {
	return Tracking{}, ErrUnsupported
}

// CustomerHistory asks Pathao's customer success-rate endpoint (merchant API).
func (p *pathao) CustomerHistory(ctx context.Context, phone string) (History, error) {
	hdr, err := p.auth(ctx)
	if err != nil {
		return History{}, err
	}
	var out struct {
		Data struct {
			Customer struct {
				Total      int `json:"total_delivery"`
				Successful int `json:"successful_delivery"`
			} `json:"customer"`
		} `json:"data"`
	}
	err = call(ctx, p.cfg.HTTP, "pathao", http.MethodPost, p.base+"/aladdin/api/v1/user/success", hdr, map[string]string{"phone": localPhone(phone)}, &out)
	if apperr.IsNotFound(err) {
		return History{}, ErrUnsupported
	}
	if err != nil {
		return History{}, err
	}
	c := out.Data.Customer
	return History{Provider: "pathao", Phone: phone, Total: c.Total, Delivered: c.Successful, Returned: max(c.Total-c.Successful, 0), FetchedAt: p.clk.Now()}, nil
}

func (p *pathao) ParseStatusWebhook(body []byte, h http.Header) (StatusUpdate, error) {
	want := p.cfg.Credentials["webhook_secret"]
	if !tokenEqual(h.Get("X-PATHAO-Signature"), want) && !tokenEqual(h.Get(HookTokenHeader), want) {
		return StatusUpdate{}, apperr.Unauthorized("invalid pathao webhook signature")
	}
	var in struct {
		ConsignmentID   string `json:"consignment_id"`
		MerchantOrderID string `json:"merchant_order_id"`
		OrderStatus     string `json:"order_status"`
		Event           string `json:"event"`
		UpdatedAt       string `json:"updated_at"`
		Collected       any    `json:"collected_amount"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return StatusUpdate{}, apperr.BadRequest("invalid_payload", err.Error())
	}
	st := in.OrderStatus
	if st == "" && strings.HasPrefix(in.Event, "order.") {
		st = strings.TrimPrefix(in.Event, "order.")
	}
	if in.ConsignmentID == "" {
		return StatusUpdate{}, apperr.BadRequest("invalid_payload", fmt.Sprintf("consignment_id missing (event %q)", in.Event))
	}
	return StatusUpdate{TrackingID: in.ConsignmentID, MerchantRef: in.MerchantOrderID, Status: pathaoStatus(st),
		At: parseTime(in.UpdatedAt, p.clk.Now()), CODCollectedMinor: ikit.TakaMinor(in.Collected)}, nil
}
