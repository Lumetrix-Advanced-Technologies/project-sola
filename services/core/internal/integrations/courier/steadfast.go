// Owned by module shield. Consumers must not edit; request changes from the owner.

package courier

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// Steadfast Courier (packzy) API v1. Credentials: api_key, secret_key, webhook_token (Bearer token
// Steadfast sends with status webhooks), base_url (optional). Steadfast has no cancel-before-pickup
// API (ErrUnsupported: cancel in the Steadfast panel). Webhooks are token-authenticated, not signed:
// shield pulls Track before acting (D-057).
type steadfast struct {
	cfg    ikit.Config
	base   string
	key    string
	secret string
	clk    clock.Clock
}

func init() {
	Adapters.Register("steadfast", func(cfg ikit.Config) (Provider, error) {
		key, err := cfg.Cred("api_key")
		if err != nil {
			return nil, err
		}
		secret, err := cfg.Cred("secret_key")
		if err != nil {
			return nil, err
		}
		clk := cfg.ClockOrReal()
		return &steadfast{cfg: cfg, base: cfg.BaseOr("https://portal.packzy.com/api/v1"), key: key, secret: secret, clk: clk}, nil
	})
}

func (s *steadfast) Name() string { return "steadfast" }

func (s *steadfast) hdr() map[string]string {
	return map[string]string{"Api-Key": s.key, "Secret-Key": s.secret}
}

// steadfastStatus normalises Steadfast delivery_status values.
func steadfastStatus(st string) string {
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "in_review", "pending":
		return StatusPending
	case "hold":
		return StatusHold
	case "delivered", "delivered_approval_pending":
		return StatusDelivered
	case "partial_delivered", "partial_delivered_approval_pending":
		return StatusPartialDelivered
	case "cancelled", "cancelled_approval_pending":
		return StatusReturned // delivery cancelled after pickup: the parcel comes back to the merchant
	case "unknown", "unknown_approval_pending", "":
		return ""
	}
	return StatusInTransit
}

func (s *steadfast) CreateParcel(ctx context.Context, req ParcelRequest) (Parcel, error) {
	in := map[string]any{"invoice": req.MerchantRef, "recipient_name": req.RecipientName, "recipient_phone": localPhone(req.RecipientPhone),
		"recipient_address": req.Address, "cod_amount": taka(req.CODAmountMinor), "note": req.Note, "item_description": req.ItemDescription,
		"total_lot": max(req.ItemQuantity, 1), "delivery_type": 0}
	var out struct {
		Status      int    `json:"status"`
		Message     string `json:"message"`
		Consignment struct {
			ConsignmentID any    `json:"consignment_id"`
			Invoice       string `json:"invoice"`
			TrackingCode  string `json:"tracking_code"`
			Status        string `json:"status"`
			CreatedAt     string `json:"created_at"`
		} `json:"consignment"`
	}
	if err := call(ctx, s.cfg.HTTP, "steadfast", http.MethodPost, s.base+"/create_order", s.hdr(), in, &out); err != nil {
		return Parcel{}, err
	}
	if out.Status != 200 || out.Consignment.TrackingCode == "" {
		return Parcel{}, apperr.Unprocessable("courier_rejected", "steadfast: "+orDash(out.Message))
	}
	now := s.clk.Now()
	return Parcel{Provider: "steadfast", MerchantRef: req.MerchantRef, TrackingID: out.Consignment.TrackingCode,
		ConsignmentID: idString(out.Consignment.ConsignmentID), Status: orStatus(steadfastStatus(out.Consignment.Status), StatusPending),
		Currency: "BDT", CreatedAt: parseTime(out.Consignment.CreatedAt, now)}, nil
}

// FindParcel implements ParcelFinder with GET /status_by_invoice/{invoice}: Steadfast answers the delivery status of
// the parcel booked under the invoice (the merchant ref), not its tracking code, so the parcel found has TrackingID "".
// An unknown invoice is a 404 (BUG-1565).
func (s *steadfast) FindParcel(ctx context.Context, req ParcelRequest) (Parcel, error) {
	var out struct {
		Status         int    `json:"status"`
		DeliveryStatus string `json:"delivery_status"`
	}
	err := call(ctx, s.cfg.HTTP, "steadfast", http.MethodGet, s.base+"/status_by_invoice/"+url.PathEscape(req.MerchantRef), s.hdr(), nil, &out)
	if apperr.IsNotFound(err) || err == nil && out.Status == http.StatusNotFound {
		return Parcel{}, ErrNoParcel
	}
	if err != nil {
		return Parcel{}, err
	}
	if out.Status != http.StatusOK {
		return Parcel{}, ikit.Unavailable("steadfast", fmt.Errorf("status_by_invoice answered status %d", out.Status))
	}
	return Parcel{Provider: "steadfast", MerchantRef: req.MerchantRef, Status: orStatus(steadfastStatus(out.DeliveryStatus), StatusPending),
		Currency: "BDT"}, nil
}

func (s *steadfast) Track(ctx context.Context, trackingID string) (Tracking, error) {
	var out struct {
		Status         int    `json:"status"`
		DeliveryStatus string `json:"delivery_status"`
	}
	if err := call(ctx, s.cfg.HTTP, "steadfast", http.MethodGet, s.base+"/status_by_trackingcode/"+url.PathEscape(trackingID), s.hdr(), nil, &out); err != nil {
		return Tracking{}, err
	}
	now := s.clk.Now()
	st := steadfastStatus(out.DeliveryStatus)
	tr := Tracking{TrackingID: trackingID, Status: st, UpdatedAt: now}
	if st != "" {
		tr.Events = []TrackEvent{{Status: st, At: now, Note: out.DeliveryStatus}}
	}
	return tr, nil
}

func (s *steadfast) CancelParcel(context.Context, string) (Tracking, error) {
	return Tracking{}, ErrUnsupported
}

// CustomerHistory uses Steadfast's merchant fraud-check endpoint (delivered vs cancelled parcels of a phone
// across Steadfast). Endpoint availability depends on the merchant account; a 404 is treated as unsupported.
func (s *steadfast) CustomerHistory(ctx context.Context, phone string) (History, error) {
	var out map[string]any
	err := call(ctx, s.cfg.HTTP, "steadfast", http.MethodGet, s.base+"/fraud_check/"+url.PathEscape(localPhone(phone)), s.hdr(), nil, &out)
	if apperr.IsNotFound(err) {
		return History{}, ErrUnsupported
	}
	if err != nil {
		return History{}, err
	}
	num := func(keys ...string) int {
		for _, k := range keys {
			if v, ok := out[k].(float64); ok {
				return int(v)
			}
		}
		return 0
	}
	h := History{Provider: "steadfast", Phone: phone, Delivered: num("total_delivered", "delivered", "success"),
		Returned: num("total_cancelled", "cancelled", "returned"), FetchedAt: s.clk.Now()}
	h.Total = max(num("total_parcels", "total"), h.Delivered+h.Returned)
	return h, nil
}

// ParseStatusWebhook verifies the Bearer token and parses a delivery_status notification.
func (s *steadfast) ParseStatusWebhook(body []byte, h http.Header) (StatusUpdate, error) {
	want := s.cfg.Credentials["webhook_token"]
	if !tokenEqual(h.Get("Authorization"), want) && !tokenEqual(h.Get(HookTokenHeader), want) {
		return StatusUpdate{}, apperr.Unauthorized("invalid steadfast webhook token")
	}
	var in struct {
		Type          string `json:"notification_type"`
		ConsignmentID any    `json:"consignment_id"`
		Invoice       string `json:"invoice"`
		TrackingCode  string `json:"tracking_code"`
		Status        string `json:"status"`
		CODAmount     any    `json:"cod_amount"`
		UpdatedAt     string `json:"updated_at"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return StatusUpdate{}, apperr.BadRequest("invalid_payload", err.Error())
	}
	ref := in.TrackingCode
	if ref == "" && in.ConsignmentID != nil {
		ref = idString(in.ConsignmentID)
	}
	return StatusUpdate{TrackingID: ref, MerchantRef: in.Invoice, Status: steadfastStatus(in.Status),
		At: parseTime(in.UpdatedAt, s.clk.Now()), CODCollectedMinor: ikit.TakaMinor(in.CODAmount)}, nil
}

func orDash(s string) string {
	if s == "" {
		return "no detail"
	}
	return s
}

func orStatus(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

var _ = time.Second
