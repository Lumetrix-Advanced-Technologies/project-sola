package courier

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

func build(t *testing.T, name string, creds map[string]string) Provider {
	t.Helper()
	f, ok := Adapters.Lookup(name)
	if !ok {
		t.Fatalf("%s not registered", name)
	}
	p, err := f(ikit.Config{Name: name, Credentials: creds, Clock: clock.NewFixed(time.Date(2026, 11, 20, 4, 0, 0, 0, time.UTC))})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return p
}

func TestSteadfastAdapter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Api-Key") != "k" || r.Header.Get("Secret-Key") != "s" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "POST" && r.URL.Path == "/create_order":
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in["recipient_phone"] != "01711000003" || in["cod_amount"].(float64) != 1380 || in["invoice"] != "DT-1" {
				t.Errorf("create body %+v", in)
			}
			_, _ = w.Write([]byte(`{"status":200,"consignment":{"consignment_id":1424107,"invoice":"DT-1","tracking_code":"15BAEB8A","status":"in_review"}}`))
		case r.URL.Path == "/status_by_trackingcode/15BAEB8A":
			_, _ = w.Write([]byte(`{"status":200,"delivery_status":"delivered"}`))
		case r.URL.Path == "/fraud_check/01711000003":
			_, _ = w.Write([]byte(`{"total_parcels":10,"total_delivered":7,"total_cancelled":3}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	p := build(t, "steadfast", map[string]string{"api_key": "k", "secret_key": "s", "webhook_token": "tok", "base_url": srv.URL})
	ctx := context.Background()
	parcel, err := p.CreateParcel(ctx, ParcelRequest{MerchantRef: "DT-1", RecipientPhone: "+8801711000003", Address: "x", CODAmountMinor: 138000})
	if err != nil || parcel.TrackingID != "15BAEB8A" || parcel.ConsignmentID != "1424107" || parcel.Status != StatusPending {
		t.Fatalf("create %+v %v", parcel, err)
	}
	tr, err := p.Track(ctx, "15BAEB8A")
	if err != nil || tr.Status != StatusDelivered {
		t.Fatalf("track %+v %v", tr, err)
	}
	h, err := p.CustomerHistory(ctx, "+8801711000003")
	if err != nil || h.Delivered != 7 || h.Returned != 3 || h.Total != 10 {
		t.Fatalf("history %+v %v", h, err)
	}
	if _, err := p.CancelParcel(ctx, "15BAEB8A"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("cancel: %v", err)
	}
	body := []byte(`{"notification_type":"delivery_status","consignment_id":1424107,"invoice":"DT-1","status":"cancelled","updated_at":"2026-11-20 10:00:00"}`)
	if _, err := p.ParseStatusWebhook(body, http.Header{"Authorization": {"Bearer nope"}}); err == nil {
		t.Fatal("wrong token accepted")
	}
	up, err := p.ParseStatusWebhook(body, http.Header{"Authorization": {"Bearer tok"}})
	if err != nil || up.TrackingID != "1424107" || up.Status != StatusReturned || up.Signed {
		t.Fatalf("webhook %+v %v", up, err)
	}
	// a server error is a retryable outage, credentials errors are configuration problems
	bad := build(t, "steadfast", map[string]string{"api_key": "x", "secret_key": "y", "base_url": srv.URL})
	if _, err := bad.Track(ctx, "15BAEB8A"); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("bad creds: %v", err)
	}
	f, _ := Adapters.Lookup("steadfast")
	if _, err := f(ikit.Config{Name: "steadfast"}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("missing creds: %v", err)
	}
}

func TestPathaoAdapter(t *testing.T) {
	var grants int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/aladdin/api/v1/issue-token" {
			atomic.AddInt32(&grants, 1)
			_, _ = w.Write([]byte(`{"access_token":"AT","expires_in":432000}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer AT" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/aladdin/api/v1/orders":
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in["amount_to_collect"].(float64) != 1500 || in["store_id"] != "77" {
				t.Errorf("order body %+v", in)
			}
			_, _ = w.Write([]byte(`{"code":200,"data":{"consignment_id":"DL121224VS8TTJ","merchant_order_id":"DT-2","order_status":"Pending","delivery_fee":80}}`))
		case "/aladdin/api/v1/orders/DL121224VS8TTJ/info":
			_, _ = w.Write([]byte(`{"data":{"consignment_id":"DL121224VS8TTJ","order_status":"Return","order_status_slug":"Return","updated_at":"2026-11-20 12:00:00"}}`))
		case "/aladdin/api/v1/user/success":
			_, _ = w.Write([]byte(`{"data":{"customer":{"total_delivery":9,"successful_delivery":6}}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	creds := map[string]string{"client_id": "c", "client_secret": "cs", "username": "u@x", "password": "p", "store_id": "77",
		"webhook_secret": "whs", "base_url": srv.URL}
	p := build(t, "pathao", creds)
	ctx := context.Background()
	parcel, err := p.CreateParcel(ctx, ParcelRequest{MerchantRef: "DT-2", RecipientPhone: "+8801711000004", Address: "x", CODAmountMinor: 150000})
	if err != nil || parcel.TrackingID != "DL121224VS8TTJ" || parcel.FeeMinor != 8000 {
		t.Fatalf("create %+v %v", parcel, err)
	}
	if tr, err := p.Track(ctx, "DL121224VS8TTJ"); err != nil || tr.Status != StatusReturned {
		t.Fatalf("track %+v %v", tr, err)
	}
	if h, err := build(t, "pathao", creds).CustomerHistory(ctx, "+8801711000004"); err != nil || h.Delivered != 6 || h.Returned != 3 {
		t.Fatalf("history %+v %v", h, err)
	}
	if n := atomic.LoadInt32(&grants); n != 1 {
		t.Fatalf("token not cached across adapter instances: %d grants", n)
	}
	up, err := p.ParseStatusWebhook([]byte(`{"consignment_id":"DL121224VS8TTJ","event":"order.delivered","updated_at":"2026-11-20 12:00:00"}`),
		http.Header{"X-Pathao-Signature": {"whs"}})
	if err != nil || up.Status != StatusDelivered {
		t.Fatalf("webhook %+v %v", up, err)
	}
	if _, err := p.ParseStatusWebhook([]byte(`{}`), http.Header{}); err == nil {
		t.Fatal("unsigned pathao webhook accepted")
	}
}

func TestRedXAdapter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("API-ACCESS-TOKEN") != "Bearer RT" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.URL.Path == "/areas":
			if r.URL.Query().Get("district_name") != "Dhaka" {
				t.Errorf("area query %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"areas":[{"id":1,"name":"Mohammadpur(Dhaka)"}]}`))
		case r.URL.Path == "/parcel" && r.Method == "POST":
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			if in["cash_collection_amount"] != "1500.00" || in["delivery_area_id"].(float64) != 1 {
				t.Errorf("parcel body %+v", in)
			}
			_, _ = w.Write([]byte(`{"tracking_id":"20A312TU9V5L"}`))
		case r.URL.Path == "/parcel/info/20A312TU9V5L":
			_, _ = w.Write([]byte(`{"parcel":{"status":"delivery-in-progress"}}`))
		case r.URL.Path == "/parcels" && r.Method == "PATCH":
			_, _ = w.Write([]byte(`{"success":true}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	p := build(t, "redx", map[string]string{"access_token": "RT", "webhook_token": "wt", "base_url": srv.URL})
	ctx := context.Background()
	parcel, err := p.CreateParcel(ctx, ParcelRequest{MerchantRef: "DT-3", RecipientPhone: "+8801711000005", Address: "x", District: "Dhaka", CODAmountMinor: 150000})
	if err != nil || parcel.TrackingID != "20A312TU9V5L" {
		t.Fatalf("create %+v %v", parcel, err)
	}
	if tr, err := p.Track(ctx, parcel.TrackingID); err != nil || tr.Status != StatusInTransit {
		t.Fatalf("track %+v %v", tr, err)
	}
	if tr, err := p.CancelParcel(ctx, parcel.TrackingID); err != nil || tr.Status != StatusCancelled {
		t.Fatalf("cancel %+v %v", tr, err)
	}
	if _, err := p.CustomerHistory(ctx, "+8801711000005"); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("history: %v", err)
	}
	body := []byte(`{"tracking_number":"20A312TU9V5L","timestamp":"2026-11-20T10:00:00Z","status":"delivered","invoice_number":"DT-3"}`)
	if _, err := p.ParseStatusWebhook(body, http.Header{}); err == nil {
		t.Fatal("redx callback without token accepted")
	}
	up, err := p.ParseStatusWebhook(body, http.Header{HookTokenHeader: {"wt"}})
	if err != nil || up.Status != StatusDelivered || up.MerchantRef != "DT-3" {
		t.Fatalf("webhook %+v %v", up, err)
	}
}

func TestStatusMaps(t *testing.T) {
	for in, want := range map[string]string{"in_review": StatusPending, "hold": StatusHold, "delivered_approval_pending": StatusDelivered,
		"partial_delivered": StatusPartialDelivered, "cancelled": StatusReturned, "unknown": ""} {
		if got := steadfastStatus(in); got != want {
			t.Errorf("steadfast %s → %s want %s", in, got, want)
		}
	}
	for in, want := range map[string]string{"Pickup_Requested": StatusPending, "Picked": StatusPickedUp, "At_the_Sorting_HUB": StatusInTransit,
		"Delivered": StatusDelivered, "Partial_Delivery": StatusPartialDelivered, "Paid_Return": StatusReturned, "Pickup_Cancelled": StatusCancelled} {
		if got := pathaoStatus(in); got != want {
			t.Errorf("pathao %s → %s want %s", in, got, want)
		}
	}
	for in, want := range map[string]string{"pickup-pending": StatusPending, "ready-for-delivery": StatusInTransit, "delivered": StatusDelivered,
		"returned": StatusReturned, "agent-hold": StatusHold, "cancelled": StatusCancelled} {
		if got := redxStatus(in); got != want {
			t.Errorf("redx %s → %s want %s", in, got, want)
		}
	}
	if !strings.HasPrefix(localPhone("+8801711000003"), "017") {
		t.Fatal("local phone")
	}
}

func TestSimulatorDeterminism(t *testing.T) {
	clk := clock.NewFixed(time.Date(2026, 11, 18, 4, 0, 0, 0, time.UTC))
	s := NewSimulator(ikit.Config{Name: "steadfast", Clock: clk, WebhookSecret: "sec"})
	ctx := context.Background()
	for phone, want := range map[string][2]int{"+8801711000000": {0, 0}, "+8801711000002": {12, 0}, "+8801711000003": {13, 1},
		"+8801711000007": {6, 4}, "+8801711000008": {3, 7}, "+8801711000009": {2, 8}} {
		h, _ := s.CustomerHistory(ctx, phone)
		if h.Delivered != want[0] || h.Returned != want[1] {
			t.Errorf("history %s = %d/%d want %v", phone, h.Delivered, h.Returned, want)
		}
	}
	p, err := s.CreateParcel(ctx, ParcelRequest{MerchantRef: "R1", RecipientPhone: "+8801711000009", Address: "a", District: "Dhaka", CODAmountMinor: 100})
	if err != nil || p.FeeMinor != 6000 {
		t.Fatalf("parcel %+v %v", p, err)
	}
	again, _ := s.CreateParcel(ctx, ParcelRequest{MerchantRef: "R1", RecipientPhone: "+8801711000009", Address: "a"})
	if again.TrackingID != p.TrackingID {
		t.Fatal("not idempotent per merchant ref")
	}
	s.LoseBookingAnswers(true) // a lost answer is lost for a taken ref too (BUG-1565, fourth review)
	if _, err := s.CreateParcel(ctx, ParcelRequest{MerchantRef: "R1", RecipientPhone: "+8801711000009", Address: "a"}); !BookingUnknown(err) || len(s.Parcels()) != 1 {
		t.Fatalf("a lost answer for a taken ref: %v, %d parcels", err, len(s.Parcels()))
	}
	clk.Advance(37 * time.Hour)
	// another instance (restart) tracks the same self-describing id
	other := NewSimulator(ikit.Config{Name: "steadfast", Clock: clk})
	tr, err := other.Track(ctx, p.TrackingID)
	if err != nil || tr.Status != StatusReturned || tr.Reason != ReasonRefused || tr.ReturnFeeMinor != 6000 {
		t.Fatalf("decoded track %+v %v", tr, err)
	}
	if _, err := s.CancelParcel(ctx, p.TrackingID); !apperr.HasCode(err, "parcel_not_cancellable") {
		t.Fatalf("cancel after delivery attempt: %v", err)
	}
	body, h, _ := s.StatusWebhook(p.TrackingID, StatusDelivered)
	if up, err := s.ParseStatusWebhook(body, h); err != nil || !up.Signed {
		t.Fatalf("signed webhook %+v %v", up, err)
	}
}
