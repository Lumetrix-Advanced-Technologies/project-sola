// Owned by module shield. Consumers must not edit; request changes from the owner.

package courier

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// RedX open API. Credentials: access_token, pickup_store_id, webhook_token (put into the callback URL as
// ?token=...; shield forwards it in HookTokenHeader), base_url (optional; sandbox
// https://sandbox.redx.com.bd/v1.0.0-beta). RedX has no customer-history endpoint (ErrUnsupported).
type redx struct {
	cfg  ikit.Config
	base string
	tok  string
	clk  clock.Clock
}

func init() {
	Adapters.Register("redx", func(cfg ikit.Config) (Provider, error) {
		tok, err := cfg.Cred("access_token")
		if err != nil {
			return nil, err
		}
		clk := cfg.ClockOrReal()
		return &redx{cfg: cfg, base: cfg.BaseOr("https://openapi.redx.com.bd/v1.0.0-beta"), tok: tok, clk: clk}, nil
	})
}

func (r *redx) Name() string { return "redx" }

func (r *redx) hdr() map[string]string {
	return map[string]string{"API-ACCESS-TOKEN": "Bearer " + r.tok}
}

// redxStatus normalises RedX parcel statuses.
func redxStatus(st string) string {
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "pickup-pending", "ready-for-pickup":
		return StatusPending
	case "picked-up", "pickup-completed":
		return StatusPickedUp
	case "delivered":
		return StatusDelivered
	case "partial-delivered", "partially-delivered":
		return StatusPartialDelivered
	case "returned", "return-completed", "returned-to-merchant":
		return StatusReturned
	case "agent-hold", "hold":
		return StatusHold
	case "cancelled", "rejected":
		return StatusCancelled
	case "":
		return ""
	}
	return StatusInTransit // ready-for-delivery, delivery-in-progress, agent-returning, agent-area-change, ...
}

// areaID resolves a RedX delivery area for a district (first area of the district).
func (r *redx) areaID(ctx context.Context, district string) (int64, string, error) {
	var out struct {
		Areas []struct {
			ID   int64  `json:"id"`
			Name string `json:"name"`
		} `json:"areas"`
	}
	if err := call(ctx, r.cfg.HTTP, "redx", http.MethodGet, r.base+"/areas?district_name="+url.QueryEscape(district), r.hdr(), nil, &out); err != nil {
		return 0, "", err
	}
	if len(out.Areas) == 0 {
		return 0, "", apperr.Unprocessable("courier_rejected", "redx: no delivery area for district "+district)
	}
	return out.Areas[0].ID, out.Areas[0].Name, nil
}

func (r *redx) CreateParcel(ctx context.Context, req ParcelRequest) (Parcel, error) {
	areaID, areaName, err := r.areaID(ctx, orDash(req.District))
	if err != nil {
		return Parcel{}, notReached(err) // the area lookup never books
	}
	in := map[string]any{"customer_name": req.RecipientName, "customer_phone": localPhone(req.RecipientPhone), "delivery_area": areaName,
		"delivery_area_id": areaID, "customer_address": req.Address, "merchant_invoice_id": req.MerchantRef,
		"cash_collection_amount": strconv.FormatFloat(taka(req.CODAmountMinor), 'f', 2, 64), "parcel_weight": max(req.WeightGrams, 500),
		"instruction": req.Note, "value": strconv.FormatFloat(taka(req.CODAmountMinor), 'f', 2, 64)}
	if sid := strings.TrimSpace(r.cfg.Credentials["pickup_store_id"]); sid != "" {
		in["pickup_store_id"] = sid
	}
	var out struct {
		TrackingID string `json:"tracking_id"`
	}
	if err := call(ctx, r.cfg.HTTP, "redx", http.MethodPost, r.base+"/parcel", r.hdr(), in, &out); err != nil {
		return Parcel{}, err
	}
	if out.TrackingID == "" {
		return Parcel{}, apperr.Unprocessable("courier_rejected", "redx: no tracking id returned")
	}
	return Parcel{Provider: "redx", MerchantRef: req.MerchantRef, TrackingID: out.TrackingID, ConsignmentID: out.TrackingID,
		Status: StatusPending, Currency: "BDT", CreatedAt: r.clk.Now()}, nil
}

func (r *redx) Track(ctx context.Context, trackingID string) (Tracking, error) {
	var out struct {
		Parcel struct {
			Status         string `json:"status"`
			DeliveryCharge any    `json:"charge"`
			CashCollection any    `json:"cash_collection_amount"`
			UpdatedAt      string `json:"updated_at"`
		} `json:"parcel"`
	}
	if err := call(ctx, r.cfg.HTTP, "redx", http.MethodGet, r.base+"/parcel/info/"+url.PathEscape(trackingID), r.hdr(), nil, &out); err != nil {
		return Tracking{}, err
	}
	st := redxStatus(out.Parcel.Status)
	at := parseTime(out.Parcel.UpdatedAt, r.clk.Now())
	tr := Tracking{TrackingID: trackingID, Status: st, UpdatedAt: at, DeliveryFeeMinor: ikit.TakaMinor(out.Parcel.DeliveryCharge)}
	if st != "" {
		tr.Events = []TrackEvent{{Status: st, At: at, Note: out.Parcel.Status}}
	}
	if st == StatusDelivered {
		tr.CODCollectedMinor = ikit.TakaMinor(out.Parcel.CashCollection)
	}
	return tr, nil
}

func (r *redx) CancelParcel(ctx context.Context, trackingID string) (Tracking, error) {
	in := map[string]any{"entity_type": "parcel-tracking-id", "entity_id": trackingID,
		"update_details": map[string]any{"property_name": "status", "new_value": "cancelled", "reason": "cancelled by merchant"}}
	// out is nil: the answer is never read, so an empty 2xx (a 204) stays a cancel, not call's unreadable outage
	if err := call(ctx, r.cfg.HTTP, "redx", http.MethodPatch, r.base+"/parcels", r.hdr(), in, nil); err != nil {
		if apperr.From(err).Code == "courier_rejected" {
			return Tracking{}, apperr.Unprocessable("parcel_not_cancellable", "redx refused to cancel the parcel (probably picked up)")
		}
		return Tracking{}, err
	}
	now := r.clk.Now()
	return Tracking{TrackingID: trackingID, Status: StatusCancelled, UpdatedAt: now, Events: []TrackEvent{{Status: StatusCancelled, At: now}}}, nil
}

func (r *redx) CustomerHistory(context.Context, string) (History, error) {
	return History{}, ErrUnsupported
}

func (r *redx) ParseStatusWebhook(body []byte, h http.Header) (StatusUpdate, error) {
	if !tokenEqual(h.Get(HookTokenHeader), r.cfg.Credentials["webhook_token"]) {
		return StatusUpdate{}, apperr.Unauthorized("invalid redx callback token")
	}
	var in struct {
		TrackingNumber string `json:"tracking_number"`
		Timestamp      string `json:"timestamp"`
		Status         string `json:"status"`
		Invoice        string `json:"invoice_number"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return StatusUpdate{}, apperr.BadRequest("invalid_payload", err.Error())
	}
	if in.TrackingNumber == "" {
		return StatusUpdate{}, apperr.BadRequest("invalid_payload", fmt.Sprintf("tracking_number missing (status %q)", in.Status))
	}
	return StatusUpdate{TrackingID: in.TrackingNumber, MerchantRef: in.Invoice, Status: redxStatus(in.Status), At: parseTime(in.Timestamp, r.clk.Now())}, nil
}
