package integrations

import (
	"context"
	"net/http"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The courier adapters' wire transcripts (wire_test.go).

func wireCourier(t *testing.T, w *wire, name string, creds map[string]string) courier.Provider {
	t.Helper()
	f, ok := courier.Adapters.Lookup(name)
	if !ok {
		t.Fatalf("no courier adapter %s", name)
	}
	cfg := w.cfg(name, creds)
	cfg.BaseURL = "https://" + name + ".wire/" + w.run()
	p, err := f(cfg)
	must.NoErr(t, err)
	return p
}

var wireParcel = courier.ParcelRequest{MerchantRef: "SO-2026-000042", RecipientName: "Rahim Uddin", RecipientPhone: "+8801712345678",
	Address: "House 12, Road 5, Dhanmondi", Area: "Dhanmondi", District: "Dhaka", CODAmountMinor: 138050, Currency: "BDT",
	WeightGrams: 750, ItemDescription: "Panjabi x2", ItemQuantity: 2, Note: "call before delivery"}

// wireStatusErrors answers op's path with every error class an adapter maps.
func wireStatusErrors(w *wire, method, path string, op func() (any, error)) {
	for _, c := range []struct {
		status int
		body   string
	}{{400, `{"message":"invalid recipient phone","errors":{"phone":["bad"]}}`}, {401, `{"message":"Unauthenticated."}`},
		{403, `{"message":"forbidden"}`}, {404, `{"message":"not found"}`}, {409, `{"error":"duplicate"}`},
		{422, `{"code":"quiet_hours","retry_at":"2026-12-20T15:00:00Z"}`}, {429, `{"message":"slow down"}`},
		{500, `{"message":"boom"}`}, {503, ``}, {200, `not json`}} {
		w.once(method, path, c.status, c.body)
		w.do(method+" answered "+http.StatusText(c.status), op)
	}
	w.broken(method, path)
	w.do(method+" transport error", op)
}

func TestWireCourier(t *testing.T) {
	ctx := context.Background()

	t.Run("steadfast", func(t *testing.T) {
		w := newWire(t)
		p := wireCourier(t, w, "steadfast", map[string]string{"api_key": "sf-key", "secret_key": "sf-secret", "webhook_token": "sf-hook"})
		w.on("POST", "", 200, `{"status":200,"message":"Consignment has been created successfully.","consignment":{"consignment_id":1424107,"invoice":"SO-2026-000042","tracking_code":"15BAEB8A","status":"in_review","created_at":"2026-12-20T09:30:00.000000Z"}}`)
		w.do("CreateParcel", func() (any, error) { return p.CreateParcel(ctx, wireParcel) })
		w.once("POST", "", 200, `{"status":400,"message":"The invoice has already been taken."}`)
		w.do("CreateParcel refused in the body", func() (any, error) { return p.CreateParcel(ctx, wireParcel) })
		w.on("GET", "", 200, `{"status":200,"delivery_status":"delivered_approval_pending"}`)
		w.do("Track", func() (any, error) { return p.Track(ctx, "15BAEB8A") })
		w.do("CancelParcel", func() (any, error) { return p.CancelParcel(ctx, "15BAEB8A") })
		w.once("GET", "", 200, `{"total_parcels":12,"total_delivered":9,"total_cancelled":3}`)
		w.do("CustomerHistory", func() (any, error) { return p.CustomerHistory(ctx, "+8801712345678") })
		w.once("GET", "", 404, `{}`)
		w.do("CustomerHistory unsupported", func() (any, error) { return p.CustomerHistory(ctx, "+8801712345678") })
		wireStatusErrors(w, "GET", "", func() (any, error) { return p.Track(ctx, "15BAEB8A") })
		wireStatusErrors(w, "POST", "", func() (any, error) { return p.CreateParcel(ctx, wireParcel) })
		// A 2xx whose answer cannot be read (cut off, empty) is an outage: Steadfast may have booked the parcel, which an
		// empty answer read as refused ("no detail"), and a track read as no status (compaction F5).
		w.cutOff("POST", "", 200, ``)
		w.do("CreateParcel answer cut off before its body", func() (any, error) { return p.CreateParcel(ctx, wireParcel) })
		w.once("POST", "", 200, ``)
		w.do("CreateParcel answered with an empty body", func() (any, error) { return p.CreateParcel(ctx, wireParcel) })
		w.cutOff("GET", "", 200, ``)
		w.do("Track answer cut off before its body", func() (any, error) { return p.Track(ctx, "15BAEB8A") })
		w.cutOff("GET", "", 200, `{"status":200,"delivery_st`)
		w.do("Track answer cut off part way", func() (any, error) { return p.Track(ctx, "15BAEB8A") })
		// BUG-1565: the lookup that settles a booking whose answer was lost (status_by_invoice: the status, no tracking code)
		find := func() (any, error) { return p.(courier.ParcelFinder).FindParcel(ctx, wireParcel) }
		w.once("GET", "/status_by_invoice/", 200, `{"status":200,"delivery_status":"in_review"}`)
		w.do("FindParcel", find)
		w.once("GET", "/status_by_invoice/", 404, `{"status":404,"message":"Consignment not found"}`)
		w.do("FindParcel of an invoice never booked", find)
		w.once("GET", "/status_by_invoice/", 200, `{"status":404,"message":"Consignment not found"}`)
		w.do("FindParcel of an invoice never booked (in the body)", find)
		w.once("GET", "/status_by_invoice/", 500, `{"message":"boom"}`)
		w.do("FindParcel during an outage", find)
		w.do("ParseStatusWebhook", func() (any, error) {
			return p.ParseStatusWebhook([]byte(`{"notification_type":"delivery_status","consignment_id":1424107,"invoice":"SO-2026-000042","status":"delivered","cod_amount":"1380.50","updated_at":"2026-12-21 10:00:00"}`),
				http.Header{"Authorization": {"Bearer sf-hook"}})
		})
		w.do("ParseStatusWebhook bad token", func() (any, error) {
			return p.ParseStatusWebhook([]byte(`{}`), http.Header{"Authorization": {"Bearer nope"}})
		})
		w.golden("courier-steadfast")
	})

	t.Run("pathao", func(t *testing.T) {
		w := newWire(t)
		p := wireCourier(t, w, "pathao", map[string]string{"client_id": "pa-id", "client_secret": "pa-secret", "username": "pa@shop.test",
			"password": "pa-pass", "store_id": "77", "webhook_secret": "pa-hook"})
		w.on("POST", "issue-token", 200, `{"token_type":"Bearer","expires_in":432000,"access_token":"pa-access","refresh_token":"pa-refresh"}`)
		w.on("POST", "/orders", 200, `{"message":"Order Created Successfully","type":"success","code":200,"data":{"consignment_id":"DL121224VS8TTJ","merchant_order_id":"SO-2026-000042","order_status":"Pending","delivery_fee":80}}`)
		w.do("CreateParcel (with the token grant)", func() (any, error) { return p.CreateParcel(ctx, wireParcel) })
		w.on("GET", "", 200, `{"code":200,"data":{"consignment_id":"DL121224VS8TTJ","order_status":"Delivered","order_status_slug":"delivered","updated_at":"2026-12-21 10:00:00","delivery_fee":80,"collected_amount":"1380.50"}}`)
		w.do("Track", func() (any, error) { return p.Track(ctx, "DL121224VS8TTJ") })
		w.do("CancelParcel", func() (any, error) { return p.CancelParcel(ctx, "DL121224VS8TTJ") })
		w.on("POST", "/user/success", 200, `{"data":{"customer":{"total_delivery":10,"successful_delivery":7}}}`)
		w.do("CustomerHistory", func() (any, error) { return p.CustomerHistory(ctx, "+8801712345678") })
		wireStatusErrors(w, "GET", "", func() (any, error) { return p.Track(ctx, "DL121224VS8TTJ") })
		// a token grant that fails never books: not an unknown booking (BUG-1565), unlike the booking's own outage
		w.once("POST", "/orders", 502, ``)
		w.do("CreateParcel answered Bad Gateway", func() (any, error) { return p.CreateParcel(ctx, wireParcel) })
		pt := wireCourier(t, w, "pathao", map[string]string{"client_id": "pa-id", "client_secret": "pa-secret", "username": "pa@shop.test",
			"password": "pa-pass", "store_id": "77", "webhook_secret": "pa-hook"})
		w.once("POST", "issue-token", 502, ``)
		w.do("CreateParcel whose token grant failed", func() (any, error) { return pt.CreateParcel(ctx, wireParcel) })
		w.do("ParseStatusWebhook", func() (any, error) {
			return p.ParseStatusWebhook([]byte(`{"consignment_id":"DL121224VS8TTJ","merchant_order_id":"SO-2026-000042","event":"order.delivered","updated_at":"2026-12-21T10:00:00Z","collected_amount":1380.5}`),
				http.Header{"X-Pathao-Signature": {"pa-hook"}})
		})
		w.golden("courier-pathao")
	})

	t.Run("redx", func(t *testing.T) {
		w := newWire(t)
		p := wireCourier(t, w, "redx", map[string]string{"access_token": "rx-token", "pickup_store_id": "9", "webhook_token": "rx-hook"})
		w.on("GET", "", 200, `{"areas":[{"id":1,"name":"Dhanmondi","post_code":1209,"division_name":"Dhaka","zone_id":1}]}`)
		w.on("POST", "", 200, `{"tracking_id":"21A427TU4BN3R"}`)
		w.do("CreateParcel", func() (any, error) { return p.CreateParcel(ctx, wireParcel) })
		w.once("GET", "", 200, `{"parcel":{"tracking_id":"21A427TU4BN3R","status":"delivered","charge":60,"cash_collection_amount":"1380.50","updated_at":"2026-12-21T10:00:00.000Z"}}`)
		w.do("Track", func() (any, error) { return p.Track(ctx, "21A427TU4BN3R") })
		w.on("PATCH", "", 200, `{"success":true,"message":"Parcel status updated"}`)
		w.do("CancelParcel", func() (any, error) { return p.CancelParcel(ctx, "21A427TU4BN3R") })
		w.once("PATCH", "", 400, `{"message":"parcel already picked"}`)
		w.do("CancelParcel after pickup", func() (any, error) { return p.CancelParcel(ctx, "21A427TU4BN3R") })
		w.do("CustomerHistory", func() (any, error) { return p.CustomerHistory(ctx, "+8801712345678") })
		wireStatusErrors(w, "POST", "", func() (any, error) { return p.CreateParcel(ctx, wireParcel) })
		w.do("ParseStatusWebhook", func() (any, error) {
			return p.ParseStatusWebhook([]byte(`{"tracking_number":"21A427TU4BN3R","timestamp":"2026-12-21T10:00:00Z","status":"delivered","invoice_number":"SO-2026-000042"}`),
				http.Header{courier.HookTokenHeader: {"rx-hook"}})
		})
		w.golden("courier-redx")
	})
}
