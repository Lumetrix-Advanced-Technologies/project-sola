package integrations

import (
	"context"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The payment adapters' wire transcripts (wire_test.go): Stripe (with Connect OAuth) and SSLCommerz. bKash and Nagad
// wrap the wallet kind's clients, whose transcripts are wire_wallet_test.go's.

var wireTenant = uuid.MustParse("0193f4a0-0000-7000-8000-000000000042")

func wirePayment(t *testing.T, w *wire, name string, creds map[string]string) payment.Provider {
	t.Helper()
	f, ok := payment.Adapters.Lookup(name)
	if !ok {
		t.Fatalf("no payment adapter %s", name)
	}
	p, err := f(w.cfg(name, creds))
	must.NoErr(t, err)
	return p
}

func wireKey(t *testing.T, purpose, ref, op string) string {
	k, err := payment.IdempotencyKey(wireTenant, purpose, ref, 1, op)
	must.NoErr(t, err)
	return k
}

func TestWirePayment(t *testing.T) {
	ctx := context.Background()

	t.Run("stripe", func(t *testing.T) {
		w := newWire(t)
		p := wirePayment(t, w, payment.NameStripe, map[string]string{payment.CredSecretKey: "sk_test_wire", "account_id": "acct_1Wire"})
		req := payment.PaymentRequest{IdempotencyKey: wireKey(t, payment.PurposeOrderPrepayment, "SO-42", ""), TenantID: wireTenant,
			Owner: payment.OwnerPayments, Purpose: payment.PurposeOrderPrepayment, Reference: "att_42", Amount: money.New(2500, "USD"),
			Description: "Order SO-42", Payer: payment.Payer{Name: "Rahim", Email: "rahim@example.test"},
			LineItems: []payment.LineItem{{Name: "Panjabi", Quantity: 2, UnitAmount: money.New(1250, "USD")}},
			ReturnURL: "https://shop.owletly.test/pay/return", CancelURL: "https://shop.owletly.test/pay/cancel"}
		w.on("POST", "/v1/checkout/sessions", 200, `{"id":"cs_test_1","object":"checkout.session","url":"https://checkout.stripe.com/c/pay/cs_test_1","status":"open","payment_status":"unpaid","amount_total":2500,"currency":"usd","client_reference_id":"att_42","payment_intent":"pi_1","metadata":{"owletly_ref":"att_42"},"expires_at":1798290000,"created":1798200000}`)
		w.do("CreatePayment", func() (any, error) { return p.CreatePayment(ctx, req) })
		manual := req
		manual.CaptureMethod = payment.CaptureManual
		manual.LineItems = nil
		w.do("CreatePayment manual capture", func() (any, error) { return p.CreatePayment(ctx, manual) })
		w.on("GET", "/v1/checkout/sessions/cs_test_1", 200, `{"id":"cs_test_1","status":"complete","payment_status":"paid","amount_total":2500,"currency":"usd","payment_intent":{"id":"pi_1","status":"succeeded","amount":2500,"amount_received":2500,"currency":"usd","latest_charge":{"id":"ch_1","amount_refunded":0,"payment_method_details":{"type":"card","card":{"brand":"visa","last4":"4242","exp_month":12,"exp_year":2030}},"balance_transaction":{"amount":2500,"fee":103,"net":2397,"currency":"usd"}}}}`)
		w.do("Retrieve a session", func() (any, error) { return p.Retrieve(ctx, "cs_test_1") })
		w.on("GET", "/v1/payment_intents/pi_1", 200, `{"id":"pi_1","status":"requires_capture","amount":2500,"amount_capturable":2500,"currency":"usd","metadata":{"owletly_ref":"att_42"}}`)
		w.do("Retrieve a payment intent", func() (any, error) { return p.Retrieve(ctx, "pi_1") })
		w.on("POST", "/v1/payment_intents/pi_1/capture", 200, `{"id":"pi_1","status":"succeeded","amount":2500,"amount_received":2000,"currency":"usd"}`)
		part := money.New(2000, "USD")
		w.do("Capture part", func() (any, error) {
			return p.Capture(ctx, payment.CaptureRequest{ID: "pi_1", Amount: &part, IdempotencyKey: wireKey(t, payment.PurposeOrderPrepayment, "SO-42", "capture")})
		})
		w.on("POST", "/v1/payment_intents/pi_1/cancel", 200, `{"id":"pi_1","status":"canceled","amount":2500,"currency":"usd"}`)
		w.on("POST", "/v1/checkout/sessions/cs_test_1/expire", 200, `{"id":"cs_test_1","status":"expired","amount_total":2500,"currency":"usd"}`)
		w.do("Void", func() (any, error) {
			return p.Void(ctx, payment.VoidRequest{ID: "pi_1", Reason: "requested_by_customer", IdempotencyKey: wireKey(t, payment.PurposeOrderPrepayment, "SO-42", "void")})
		})
		w.on("POST", "/v1/refunds", 200, `{"id":"re_1","object":"refund","amount":500,"currency":"usd","status":"succeeded","payment_intent":"pi_1","created":1798200000}`)
		w.do("Refund", func() (any, error) {
			return p.Refund(ctx, payment.RefundRequest{PaymentID: "pi_1", Amount: money.New(500, "USD"), Reason: "requested_by_customer",
				IdempotencyKey: wireKey(t, payment.PurposeOrderPrepayment, "SO-42", "refund-1"), Metadata: map[string]string{"note": "size"}})
		})
		w.on("GET", "/v1/payouts", 200, `{"data":[{"id":"po_1","status":"paid","amount":2397,"currency":"usd","arrival_date":1798300000,"created":1798250000}],"has_more":false}`)
		w.on("GET", "/v1/balance_transactions", 200, `{"data":[{"id":"txn_1","type":"charge","amount":2500,"fee":103,"net":2397,"currency":"usd","source":{"id":"ch_1","payment_intent":"pi_1"}}],"has_more":false}`)
		w.do("ListSettlements", func() (any, error) {
			return p.ListSettlements(ctx, payment.SettlementQuery{From: wireEpoch.AddDate(0, 0, -7), To: wireEpoch, Limit: 10})
		})
		w.on("POST", "/v1/customers", 200, `{"id":"cus_1","name":"Dhaka Threads","email":"owner@dhakathreads.test","created":1798200000,"invoice_settings":{"footer":"BIN 000"}}`)
		w.do("CreateCustomer", func() (any, error) {
			return p.CreateCustomer(ctx, payment.CustomerRequest{IdempotencyKey: wireKey(t, payment.PurposeCustomer, "ws-1", ""), TenantID: wireTenant,
				Reference: "ws-1", Name: "Dhaka Threads", Email: "owner@dhakathreads.test", InvoiceFooter: "BIN 000"})
		})
		w.on("POST", "/v1/customers/cus_1", 200, `{"id":"cus_1","created":1798200000,"invoice_settings":{"footer":"BIN 111"}}`)
		w.do("UpdateCustomer", func() (any, error) {
			return p.UpdateCustomer(ctx, payment.UpdateCustomerRequest{CustomerID: "cus_1", InvoiceFooter: "BIN 111"})
		})
		price := payment.Price{Code: "growth", Name: "Growth", Amount: money.New(2900, "USD"), Interval: payment.IntervalMonth}
		w.do("CreateSubscriptionCheckout", func() (any, error) {
			return p.CreateSubscriptionCheckout(ctx, payment.SubscriptionCheckoutRequest{IdempotencyKey: wireKey(t, payment.PurposeSubscription, "ws-1", ""),
				TenantID: wireTenant, Owner: payment.OwnerBilling, Reference: "sub-ws-1", CustomerID: "cus_1", Price: price, TrialDays: 14,
				SuccessURL: "https://app.owletly.test/billing/ok", CancelURL: "https://app.owletly.test/billing", TaxRateIDs: []string{"txr_1"}})
		})
		w.on("GET", "/v1/subscriptions/sub_1", 200, `{"id":"sub_1","customer":"cus_1","status":"active","current_period_start":1798200000,"current_period_end":1800800000,"items":{"data":[{"price":{"id":"price_1","unit_amount":2900,"currency":"usd","recurring":{"interval":"month","interval_count":1}}}]},"metadata":{"owletly_plan":"growth"}}`)
		w.do("RetrieveSubscription", func() (any, error) { return p.RetrieveSubscription(ctx, "sub_1") })
		w.on("POST", "/v1/subscriptions/sub_1", 200, `{"id":"sub_1","customer":"cus_1","status":"active","cancel_at_period_end":true}`)
		w.on("DELETE", "/v1/subscriptions/sub_1", 200, `{"id":"sub_1","customer":"cus_1","status":"canceled","canceled_at":1798290000}`)
		w.do("CancelSubscription at period end", func() (any, error) {
			return p.CancelSubscription(ctx, payment.CancelSubscriptionRequest{ID: "sub_1", AtPeriodEnd: true, IdempotencyKey: wireKey(t, payment.PurposeSubscription, "ws-1", "cancel")})
		})
		w.do("CancelSubscription now", func() (any, error) {
			return p.CancelSubscription(ctx, payment.CancelSubscriptionRequest{ID: "sub_1", IdempotencyKey: wireKey(t, payment.PurposeSubscription, "ws-1", "cancel-now")})
		})
		w.on("POST", "/v1/billing_portal/sessions", 200, `{"id":"bps_1","url":"https://billing.stripe.com/p/session/bps_1"}`)
		w.do("CustomerPortal", func() (any, error) {
			return p.CustomerPortal(ctx, payment.PortalRequest{CustomerID: "cus_1", ReturnURL: "https://app.owletly.test/billing"})
		})
		for _, c := range []struct {
			status int
			body   string
		}{{400, `{"error":{"type":"invalid_request_error","code":"parameter_invalid_integer","message":"Invalid integer: abc","param":"amount"}}`},
			{401, `{"error":{"type":"invalid_request_error","message":"Invalid API Key provided"}}`},
			{402, `{"error":{"type":"card_error","code":"card_declined","decline_code":"insufficient_funds","message":"Your card has insufficient funds."}}`},
			{403, `{"error":{"code":"account_invalid","message":"no access"}}`},
			{404, `{"error":{"type":"invalid_request_error","code":"resource_missing","message":"No such payment_intent"}}`},
			{409, `{"error":{"type":"idempotency_error","message":"Keys for idempotent requests can only be used with the same parameters"}}`},
			{429, `{"error":{"code":"rate_limit"}}`}, {500, ``}, {200, `not json`}} {
			w.once("GET", "/v1/payment_intents/pi_1", c.status, c.body)
			w.do("Retrieve answered "+c.body, func() (any, error) { return p.Retrieve(ctx, "pi_1") })
		}
		w.broken("GET", "/v1/payment_intents/pi_1")
		w.do("Retrieve transport error", func() (any, error) { return p.Retrieve(ctx, "pi_1") })
		// BUG-1567: a 2xx that did not arrive whole is an outage, even when what arrived decodes
		w.cutOff("GET", "/v1/payment_intents/pi_1", 200, `{"id":"pi_1","status":"succeeded","amount":2500,"currency":"usd"}`)
		w.do("Retrieve answer cut off part way", func() (any, error) { return p.Retrieve(ctx, "pi_1") })
		w.once("GET", "/v1/payment_intents/pi_1", 200, ``)
		w.do("Retrieve answered with an empty body", func() (any, error) { return p.Retrieve(ctx, "pi_1") })
		w.cutOff("POST", "/v1/refunds", 200, `{"id":"re_2","object":"refund","amount":500,"currency":"usd","status":"succeeded","payment_intent":"pi_1","created":1798200000}`)
		w.do("Refund answer cut off part way (retried with its idempotency key)", func() (any, error) {
			return p.Refund(ctx, payment.RefundRequest{PaymentID: "pi_1", Amount: money.New(500, "USD"), Reason: "requested_by_customer",
				IdempotencyKey: wireKey(t, payment.PurposeOrderPrepayment, "SO-42", "refund-2")})
		})
		w.golden("payment-stripe")
	})

	t.Run("stripe connect oauth", func(t *testing.T) {
		w := newWire(t)
		p := wirePayment(t, w, payment.NameStripe, map[string]string{payment.CredSecretKey: "sk_test_platform"})
		l, ok := p.(payment.AccountLinker)
		if !ok {
			t.Skip("stripe has no AccountLinker")
		}
		w.on("POST", "/oauth/token", 200, `{"stripe_user_id":"acct_1Linked","livemode":false,"scope":"read_write","token_type":"bearer"}`)
		w.do("CompleteOAuth", func() (any, error) { return l.CompleteOAuth(ctx, "ac_code") })
		w.once("POST", "/oauth/token", 400, `{"error":"invalid_grant","error_description":"Authorization code does not exist"}`)
		w.do("CompleteOAuth used code", func() (any, error) { return l.CompleteOAuth(ctx, "ac_code") })
		w.once("POST", "/oauth/token", 200, `{"stripe_user_id":"acct_1Linked","livemode":true}`)
		w.do("CompleteOAuth live account on a test key", func() (any, error) { return l.CompleteOAuth(ctx, "ac_code2") })
		w.broken("POST", "/oauth/token")
		w.do("CompleteOAuth transport error", func() (any, error) { return l.CompleteOAuth(ctx, "ac_code3") })
		w.golden("payment-stripe-oauth")
	})

	t.Run("sslcommerz", func(t *testing.T) {
		w := newWire(t)
		p := wirePayment(t, w, payment.NameSSLCommerz, map[string]string{"store_id": "owlet6789", "store_passwd": "owlet6789@ssl",
			"ipn_url": "https://core.owletly.test/hooks/payments/sslcommerz"})
		attempt := uuid.MustParse("0193f4a0-0000-7000-8000-0000000000a3")
		tran := payment.SSLCommerzTranID(attempt)
		req := payment.PaymentRequest{IdempotencyKey: wireKey(t, payment.PurposeOrderPrepayment, "SO-43", ""), TenantID: wireTenant,
			Owner: payment.OwnerPayments, Purpose: payment.PurposeOrderPrepayment, Reference: attempt.String(), Amount: money.New(150000, "BDT"),
			Description: "Order SO-43", Payer: payment.Payer{Name: "Rahim", Email: "rahim@example.test", Phone: "+8801712345678"},
			LineItems: []payment.LineItem{{Name: "Jamdani", Quantity: 1, UnitAmount: money.New(150000, "BDT")}},
			ReturnURL: "https://shop.owletly.test/pay/return"}
		w.on("POST", "/gwprocess/v4/api.php", 200, `{"status":"SUCCESS","failedreason":"","sessionkey":"SK1","GatewayPageURL":"https://sandbox.sslcommerz.com/EasyCheckOut/testcde1"}`)
		w.do("CreatePayment", func() (any, error) { return p.CreatePayment(ctx, req) })
		w.once("POST", "/gwprocess/v4/api.php", 200, `{"status":"FAILED","failedreason":"Store Credential Error Or Store is De-active"}`)
		w.do("CreatePayment refused", func() (any, error) { return p.CreatePayment(ctx, req) })
		w.once("POST", "/gwprocess/v4/api.php", 200, `{"status":"SUCCESS","GatewayPageURL":"https://evil.test/pay"}`)
		w.do("CreatePayment with a foreign page", func() (any, error) { return p.CreatePayment(ctx, req) })
		w.on("GET", "tran_id=", 200, `{"APIConnect":"DONE","no_of_trans_found":1,"element":[{"val_id":"VAL1","status":"VALID","tran_date":"2026-12-20 15:30:00","tran_id":"`+tran+`","amount":"1500.00","store_amount":"1462.50","bank_tran_id":"BT1","card_type":"VISA-Dutch Bangla","currency":"BDT","risk_level":"0","risk_title":"Safe"}]}`)
		w.on("GET", "/validator/api/validationserverAPI.php", 200, `{"status":"VALID","tran_date":"2026-12-20 15:30:00","tran_id":"`+tran+`","val_id":"VAL1","amount":"1500.00","store_amount":"1462.50","currency":"BDT","bank_tran_id":"BT1","card_type":"VISA-Dutch Bangla","card_no":"432155XXXXXX6789","card_brand":"VISA","risk_level":"0","APIConnect":"DONE","value_a":"`+attempt.String()+`"}`)
		w.do("Retrieve", func() (any, error) { return p.Retrieve(ctx, tran) })
		w.on("GET", "refund_amount=", 200, `{"APIConnect":"DONE","status":"success","bank_tran_id":"BT1","trans_id":"`+tran+`","refund_ref_id":"RR1"}`)
		w.do("Refund", func() (any, error) {
			return p.Refund(ctx, payment.RefundRequest{PaymentID: tran, Amount: money.New(50000, "BDT"), Reason: "size",
				IdempotencyKey: wireKey(t, payment.PurposeOrderPrepayment, "SO-43", "refund-1")})
		})
		w.once("GET", "refund_amount=", 200, `{"APIConnect":"DONE","status":"failed","errorReason":"not allowed"}`)
		w.do("Refund refused", func() (any, error) {
			return p.Refund(ctx, payment.RefundRequest{PaymentID: tran, Amount: money.New(50000, "BDT"),
				IdempotencyKey: wireKey(t, payment.PurposeOrderPrepayment, "SO-43", "refund-2")})
		})
		w.on("GET", "refund_ref_id=", 200, `{"APIConnect":"DONE","status":"refunded","bank_tran_id":"BT1","tran_id":"`+tran+`","refund_ref_id":"RR1","initiated_on":"2026-12-20 16:00:00","refunded_on":"2026-12-21 10:00:00"}`)
		if rq, ok := p.(payment.RefundQuerier); ok {
			w.do("RefundStatus", func() (any, error) { return rq.RefundStatus(ctx, "RR1") })
		}
		for _, st := range []int{401, 403, 404, 429, 500} {
			w.once("GET", "tran_id=", st, ``)
			w.do("Retrieve answered HTTP "+strconv.Itoa(st), func() (any, error) { return p.Retrieve(ctx, tran) })
		}
		w.once("GET", "tran_id=", 200, `{"APIConnect":"INACTIVE"}`)
		w.do("Retrieve inactive store", func() (any, error) { return p.Retrieve(ctx, tran) })
		w.once("GET", "tran_id=", 200, `<html>`)
		w.do("Retrieve unreadable", func() (any, error) { return p.Retrieve(ctx, tran) })
		w.broken("GET", "/validator/api/merchantTransIDvalidationAPI.php")
		w.do("Retrieve transport error", func() (any, error) { return p.Retrieve(ctx, tran) })
		// BUG-1567: a refund whose 2xx answer did not arrive whole may have been initiated: pending, its outcome unknown
		// (payments hands it to the merchant); a read whose answer did not arrive whole is an outage
		w.cutOff("GET", "refund_amount=", 200, `{"APIConnect":"DONE","status":"failed","errorReason":"not allowed"}`)
		w.do("Refund answer cut off part way", func() (any, error) {
			return p.Refund(ctx, payment.RefundRequest{PaymentID: tran, Amount: money.New(50000, "BDT"),
				IdempotencyKey: wireKey(t, payment.PurposeOrderPrepayment, "SO-43", "refund-3")})
		})
		w.once("GET", "refund_amount=", 200, ``)
		w.do("Refund answered with an empty body", func() (any, error) {
			return p.Refund(ctx, payment.RefundRequest{PaymentID: tran, Amount: money.New(50000, "BDT"),
				IdempotencyKey: wireKey(t, payment.PurposeOrderPrepayment, "SO-43", "refund-4")})
		})
		w.cutOff("GET", "tran_id=", 200, `{"APIConnect":"DONE","no_of_trans_found":0,"element":[]}`)
		w.do("Retrieve answer cut off part way", func() (any, error) { return p.Retrieve(ctx, tran) })
		w.golden("payment-sslcommerz")
	})
}
