package integrations

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/telephony"
	"github.com/patihash/owletly/core/internal/integrations/wallet"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The wallet and telephony adapters' wire transcripts (wire_test.go).

func wireWallet(t *testing.T, w *wire, name string, creds map[string]string, base string) wallet.Provider {
	t.Helper()
	f, ok := wallet.Adapters.Lookup(name)
	if !ok {
		t.Fatalf("no wallet adapter %s", name)
	}
	cfg := w.cfg(name, creds)
	cfg.BaseURL = base
	p, err := f(cfg)
	must.NoErr(t, err)
	return p
}

var wireWalletPayment = wallet.PaymentRequest{IdempotencyKey: "owletly:t1:advance_fee:SO-42:1", MerchantRef: "SO-42:advance:1",
	AmountMinor: 12000, Currency: "BDT", PayerPhone: "+8801712345678", CallbackURL: "https://pay.owletly.test/cb/bkash"}

func TestWireWallet(t *testing.T) {
	ctx := context.Background()
	creds := func() map[string]string {
		return map[string]string{"app_key": "bk-app", "app_secret": "bk-secret", "username": "bk-user", "password": "bk-pass"}
	}

	t.Run("bkash", func(t *testing.T) {
		w := newWire(t)
		p := wireWallet(t, w, "bkash", creds(), "https://bkash.wire/"+w.run()+"/v1.2.0-beta")
		w.on("POST", "/token/grant", 200, `{"statusCode":"0000","statusMessage":"Successful","id_token":"bk-id-token","token_type":"Bearer","expires_in":3600,"refresh_token":"bk-refresh"}`)
		w.on("POST", "/checkout/create", 200, `{"statusCode":"0000","statusMessage":"Successful","paymentID":"TR0011ON1565154754797","bkashURL":"https://sandbox.payment.bkash.com/?paymentId=TR0011ON1565154754797","callbackURL":"https://pay.owletly.test/cb/bkash","amount":"120.00","intent":"sale","currency":"BDT","transactionStatus":"Initiated","merchantInvoiceNumber":"SO-42:advance:1"}`)
		w.do("CreatePayment (with the token grant)", func() (any, error) { return p.CreatePayment(ctx, wireWalletPayment) })
		w.once("POST", "/checkout/create", 200, `{"statusCode":"2004","statusMessage":"Invalid amount"}`)
		w.do("CreatePayment refused in the body", func() (any, error) { return p.CreatePayment(ctx, wireWalletPayment) })
		w.on("POST", "/checkout/execute", 200, `{"statusCode":"0000","statusMessage":"Successful","paymentID":"TR0011ON1565154754797","trxID":"6H7801QFYM","transactionStatus":"Completed","amount":"120.00","currency":"BDT","intent":"sale","paymentExecuteTime":"2026-12-20T15:30:00:000 GMT+0600","merchantInvoiceNumber":"SO-42:advance:1","payerReference":"01712345678"}`)
		w.do("ExecutePayment", func() (any, error) { return p.ExecutePayment(ctx, "TR0011ON1565154754797") })
		w.on("POST", "/payment/status", 200, `{"statusCode":"0000","paymentID":"TR0011ON1565154754797","trxID":"6H7801QFYM","transactionStatus":"Completed","amount":"120.00","currency":"BDT","merchantInvoiceNumber":"SO-42:advance:1"}`)
		w.once("POST", "/checkout/execute", 200, `{"statusCode":"2062","statusMessage":"The payment has already been completed"}`)
		w.do("ExecutePayment already executed (the query answers)", func() (any, error) { return p.ExecutePayment(ctx, "TR0011ON1565154754797") })
		w.cutOff("POST", "/checkout/execute", 200, ``)
		w.do("ExecutePayment answer cut off (the query answers)", func() (any, error) { return p.ExecutePayment(ctx, "TR0011ON1565154754797") })
		w.once("POST", "/checkout/execute", 500, ``)
		w.do("ExecutePayment unanswered (5xx, the query answers)", func() (any, error) { return p.ExecutePayment(ctx, "TR0011ON1565154754797") })
		w.broken("POST", "/checkout/execute")
		w.do("ExecutePayment transport error after sending (the query answers)", func() (any, error) {
			return p.ExecutePayment(ctx, "TR0011ON1565154754797")
		})
		w.do("Verify", func() (any, error) { return p.Verify(ctx, "TR0011ON1565154754797") })
		w.on("POST", "/payment/refund", 200, `{"statusCode":"0000","originalTrxID":"6H7801QFYM","refundTrxID":"6H7901QFZ0","transactionStatus":"Completed","amount":"50.00","currency":"BDT"}`)
		w.do("Refund", func() (any, error) {
			return p.Refund(ctx, wallet.RefundRequest{PaymentID: "TR0011ON1565154754797", AmountMinor: 5000, Reason: "advance returned"})
		})
		for _, code := range []string{"2071", "2023", "2011"} {
			w.once("POST", "/payment/refund", 200, `{"statusCode":"`+code+`","statusMessage":"refused `+code+`"}`)
			w.do("Refund refused "+code, func() (any, error) {
				return p.Refund(ctx, wallet.RefundRequest{PaymentID: "TR0011ON1565154754797", AmountMinor: 5000, SKU: "order_prepayment"})
			})
		}
		w.once("POST", "/payment/refund", 200, `{"errorCode":"2071","errorMessage":"Refund after 60 days not allowed"}`)
		w.do("Refund refused (older error fields)", func() (any, error) {
			return p.Refund(ctx, wallet.RefundRequest{PaymentID: "TR0011ON1565154754797", AmountMinor: 5000})
		})
		w.once("POST", "/payment/refund", 502, ``)
		w.do("Refund answer lost (5xx)", func() (any, error) {
			return p.Refund(ctx, wallet.RefundRequest{PaymentID: "TR0011ON1565154754797", AmountMinor: 5000})
		})
		w.broken("POST", "/payment/refund")
		w.do("Refund transport error after sending", func() (any, error) {
			return p.Refund(ctx, wallet.RefundRequest{PaymentID: "TR0011ON1565154754797", AmountMinor: 5000})
		})
		// A 2xx whose answer cannot be read (cut off before or part way through its body, or empty) may say bKash executed
		// the refund: its outcome is unknown, never a failed refund that invites a second one (compaction F5; until F5 the
		// first and the last read as a failed refund).
		w.cutOff("POST", "/payment/refund", 200, ``)
		w.do("Refund answer cut off before its body", func() (any, error) {
			return p.Refund(ctx, wallet.RefundRequest{PaymentID: "TR0011ON1565154754797", AmountMinor: 5000})
		})
		w.cutOff("POST", "/payment/refund", 200, `{"statusCode":"00`)
		w.do("Refund answer cut off part way", func() (any, error) {
			return p.Refund(ctx, wallet.RefundRequest{PaymentID: "TR0011ON1565154754797", AmountMinor: 5000})
		})
		w.once("POST", "/payment/refund", 200, ``)
		w.do("Refund answered with an empty body", func() (any, error) {
			return p.Refund(ctx, wallet.RefundRequest{PaymentID: "TR0011ON1565154754797", AmountMinor: 5000})
		})
		wireStatusErrors(w, "POST", "/payment/status", func() (any, error) { return p.Verify(ctx, "TR0011ON1565154754797") })
		w.do("ParseWebhook", func() (any, error) {
			return p.ParseWebhook([]byte(`{"paymentID":"TR0011ON1565154754797","trxID":"6H7801QFYM","transactionStatus":"Completed","amount":"120.00","currency":"BDT","merchantInvoiceNumber":"SO-42:advance:1"}`), nil)
		})
		w.golden("wallet-bkash")
	})

	t.Run("bkash v2", func(t *testing.T) {
		w := newWire(t)
		c := creds()
		c["api_version"] = wallet.BkashAPIV2
		p := wireWallet(t, w, "bkash", c, "https://bkash.wire/"+w.run()+"/v2/tokenized-checkout")
		w.on("POST", "/auth/grant-token", 200, `{"statusCode":"0000","statusMessage":"Successful","id_token":"v2-id-token","token_type":"Bearer","expires_in":"3600","refresh_token":"v2-refresh"}`)
		w.on("POST", "/payment/create", 200, `{"paymentId":"TR00117B1758111111111","bkashURL":"https://sandbox.payment.bkash.com/?paymentId=TR00117B1758111111111","amount":"120","intent":"authorization","currency":"BDT","transactionStatus":"Initiated","merchantInvoiceNumber":"SO-42:advance:1"}`)
		req := wireWalletPayment
		req.Intent = wallet.IntentAuthorization
		w.do("CreatePayment authorization (with the token grant)", func() (any, error) { return p.CreatePayment(ctx, req) })
		w.once("POST", "/payment/create", 400, `{"internalCode":"BIG-2004","externalCode":"2004","errorMessageEn":"Invalid Amount"}`)
		w.do("CreatePayment refused", func() (any, error) { return p.CreatePayment(ctx, req) })
		w.on("POST", "/payment/execute", 200, `{"paymentId":"TR00117B1758111111111","trxId":"CIK10R1O5X","transactionStatus":"Authorized","amount":"120","currency":"BDT","intent":"authorization","merchantInvoiceNumber":"SO-42:advance:1","payerAccount":"01712345678","verificationStatus":"Complete"}`)
		w.do("ExecutePayment (a hold)", func() (any, error) { return p.ExecutePayment(ctx, "TR00117B1758111111111") })
		w.on("POST", "/query/payment", 200, `{"paymentId":"TR00117B1758111111111","trxId":"CIK10R1O5X","transactionStatus":"Completed","amount":"120","capturedAmount":"100","currency":"BDT","merchantInvoice":"SO-42:advance:1","maxRefundableAmount":"100","verificationStatus":"Complete"}`)
		w.once("POST", "/payment/execute", 200, `{"externalCode":"2117","errorMessageEn":"Payment execution already been called before"}`)
		w.do("ExecutePayment already executed", func() (any, error) { return p.ExecutePayment(ctx, "TR00117B1758111111111") })
		w.once("POST", "/payment/execute", 500, ``)
		w.do("ExecutePayment unanswered (the query answers)", func() (any, error) { return p.ExecutePayment(ctx, "TR00117B1758111111111") })
		hc := p.(wallet.HoldCapturer)
		w.on("POST", "/payment/capture", 200, `{"paymentId":"TR00117B1758111111111","trxId":"CIK10R1O5X","transactionStatus":"Completed","capturedAmount":"100","amount":"120"}`)
		w.do("CapturePayment part", func() (any, error) { return hc.CapturePayment(ctx, "TR00117B1758111111111", 10000) })
		w.once("POST", "/payment/capture", 200, `{"externalCode":"2119","errorMessageEn":"Already captured"}`)
		w.do("CapturePayment again", func() (any, error) { return hc.CapturePayment(ctx, "TR00117B1758111111111", 0) })
		w.on("POST", "/payment/void", 200, `{"paymentId":"TR00117B1758111111111","transactionStatus":"Voided","amount":"120"}`)
		w.do("VoidPayment", func() (any, error) { return hc.VoidPayment(ctx, "TR00117B1758111111111") })
		w.once("POST", "/query/payment", 200, `{"externalCode":"2002","errorMessageEn":"Invalid Payment ID"}`)
		w.do("Verify unknown payment", func() (any, error) { return p.Verify(ctx, "TR00117B1758111111111") })
		w.once("POST", "/query/payment", 200, `{"externalCode":"503","errorMessageEn":"System is undergoing maintenance"}`)
		w.do("Verify during maintenance", func() (any, error) { return p.Verify(ctx, "TR00117B1758111111111") })
		w.on("POST", "/refund/payment/transaction", 200, `{"originalTrxId":"CIK10R1O5X","refundTrxId":"CIK20R2O5Y","refundTransactionStatus":"Completed","refundAmount":"50","completedTime":"2026-12-20T15:30:00:555 GMT+0600"}`)
		w.do("Refund", func() (any, error) {
			return p.Refund(ctx, wallet.RefundRequest{PaymentID: "TR00117B1758111111111", AmountMinor: 5000, Reason: "returned"})
		})
		w.once("POST", "/refund/payment/transaction", 200, `{"externalCode":"2071","errorMessageEn":"Refund after 60 days not allowed"}`)
		w.do("Refund refused", func() (any, error) {
			return p.Refund(ctx, wallet.RefundRequest{PaymentID: "TR00117B1758111111111", AmountMinor: 5000})
		})
		w.broken("POST", "/refund/payment/transaction")
		w.do("Refund transport error after sending", func() (any, error) {
			return p.Refund(ctx, wallet.RefundRequest{PaymentID: "TR00117B1758111111111", AmountMinor: 5000})
		})
		// as v1's: an answer that cannot be read is a sent outage, the refund's outcome unknown
		w.cutOff("POST", "/refund/payment/transaction", 200, ``)
		w.do("Refund answer cut off before its body", func() (any, error) {
			return p.Refund(ctx, wallet.RefundRequest{PaymentID: "TR00117B1758111111111", AmountMinor: 5000})
		})
		w.on("POST", "/refund/payment/status", 200, `{"originalTrxId":"CIK10R1O5X","refundTransactions":[{"refundTrxId":"CIK20R2O5Y","refundTransactionStatus":"Completed","refundAmount":"50","completedTime":"2026-12-20T15:30:00:555 GMT+0600"},{"refundTrxId":"CIK30R3O5Z","refundTransactionStatus":"Failed","refundAmount":"10"}]}`)
		w.do("Refunds", func() (any, error) {
			return p.(wallet.RefundLister).Refunds(ctx, "TR00117B1758111111111", "CIK10R1O5X")
		})
		wireStatusErrors(w, "POST", "/query/payment", func() (any, error) { return p.Verify(ctx, "TR00117B1758111111111") })
		w.do("ParseWebhook", func() (any, error) {
			return p.ParseWebhook([]byte(`{"paymentId":"TR00117B1758111111111","trxId":"CIK10R1O5X","transactionStatus":"Completed","amount":"120"}`), nil)
		})
		w.golden("wallet-bkash-v2")
	})

	t.Run("bkash v2 token refresh", func(t *testing.T) {
		w := newWire(t)
		c := creds()
		c["api_version"] = wallet.BkashAPIV2
		p := wireWallet(t, w, "bkash", c, "https://bkash.wire/"+w.run()+"/v2/tokenized-checkout")
		w.on("POST", "/auth/grant-token", 200, `{"statusCode":"0000","id_token":"v2-id-1","expires_in":3600,"refresh_token":"v2-refresh-1"}`)
		w.on("POST", "/query/payment", 200, `{"paymentId":"TR1","transactionStatus":"Initiated","verificationStatus":"Incomplete","amount":"5"}`)
		w.do("Verify (grant)", func() (any, error) { return p.Verify(ctx, "TR1") })
		w.clk.Advance(time.Hour)
		w.on("POST", "/auth/refresh-token", 200, `{"statusCode":"0000","id_token":"v2-id-2","expires_in":3600,"refresh_token":"v2-refresh-2"}`)
		w.do("Verify after the token expired (refresh)", func() (any, error) { return p.Verify(ctx, "TR1") })
		w.golden("wallet-bkash-v2-refresh")
	})

	t.Run("nagad", func(t *testing.T) {
		w := newWire(t)
		merchant, _ := rsa.GenerateKey(rand.Reader, 2048)
		gateway, _ := rsa.GenerateKey(rand.Reader, 2048)
		privDER, _ := x509.MarshalPKCS8PrivateKey(merchant)
		pubDER, _ := x509.MarshalPKIXPublicKey(&gateway.PublicKey)
		p := wireWallet(t, w, "nagad", map[string]string{"merchant_id": "683002007104225", "merchant_number": "01711111111",
			"merchant_private_key": base64.StdEncoding.EncodeToString(privDER), "pg_public_key": base64.StdEncoding.EncodeToString(pubDER),
			"server_ip": "10.0.0.7"}, "https://nagad.wire")
		w.mask(`"(sensitiveData|signature)":"[^"]*"`).mask(`OWL[0-9A-F]{16}`)
		session, _ := json.Marshal(map[string]string{"paymentReferenceId": "MDEyMjAxNTMwNDU0OS42ODMwMDIwMDcxMDQyMjUuT1dM", "challenge": "c0ffee"})
		//lint:ignore SA1019 Nagad seals its answers with PKCS #1 v1.5 (wallet/nagad.go)
		sealed, _ := rsa.EncryptPKCS1v15(rand.Reader, &merchant.PublicKey, session)
		w.on("POST", "/check-out/initialize/", 200, `{"sensitiveData":"`+base64.StdEncoding.EncodeToString(sealed)+`","signature":"sig"}`)
		w.on("POST", "/check-out/complete/", 200, `{"status":"Success","callBackUrl":"https://sandbox-ssl.mynagad.com/check-out/MDEy"}`)
		req := wireWalletPayment
		req.IdempotencyKey = w.run()
		w.do("CreatePayment", func() (any, error) { return p.CreatePayment(ctx, req) })
		w.do("CreatePayment again (remembered)", func() (any, error) { return p.CreatePayment(ctx, req) })
		w.on("GET", "/verify/payment/", 200, `{"merchantId":"683002007104225","orderId":"OWL0123456789ABCDEF","paymentRefId":"MDEy","amount":"120","clientMobileNo":"017****5678","issuerPaymentRefNo":"7AB3XYZ","status":"Success","statusCode":"000"}`)
		w.do("Verify", func() (any, error) { return p.Verify(ctx, "MDEy") })
		w.do("ExecutePayment", func() (any, error) { return p.ExecutePayment(ctx, "MDEy") })
		w.do("Refund", func() (any, error) { return p.Refund(ctx, wallet.RefundRequest{PaymentID: "MDEy", AmountMinor: 100}) })
		wireStatusErrors(w, "GET", "/verify/payment/", func() (any, error) { return p.Verify(ctx, "MDEy") })
		// an answer that cannot be read is an outage (retried), never a failed payment (compaction F5)
		w.cutOff("GET", "/verify/payment/", 200, ``)
		w.do("Verify answer cut off before its body", func() (any, error) { return p.Verify(ctx, "MDEy") })
		w.once("GET", "/verify/payment/", 200, ``)
		w.do("Verify answered with an empty body", func() (any, error) { return p.Verify(ctx, "MDEy") })
		w.do("ParseWebhook (query form)", func() (any, error) {
			return p.ParseWebhook([]byte(`merchant=683002007104225&order_id=OWL1&payment_ref_id=MDEy&status=Success`), nil)
		})
		w.golden("wallet-nagad")
	})
}

func TestWireTelephony(t *testing.T) {
	ctx := context.Background()
	w := newWire(t)
	f, _ := telephony.Adapters.Lookup(telephony.NameGateway)
	p, err := f(w.cfg(telephony.NameGateway, map[string]string{telephony.CredBaseURL: "https://voice.wire/v1/", telephony.CredAPIKey: "gw-key",
		telephony.CredWebhookSecret: "gw-secret", telephony.CredCallerID: "+8809600000000"}))
	must.NoErr(t, err)
	call := telephony.CallRequest{Ref: "conf:SO-42:1", To: "+8801712345678", Language: "bn", Turns: []string{"আসসালামু আলাইকুম", "1 চাপুন"},
		CallbackURL: "https://core.owletly.test/hooks/shield/telephony", MaxDurationSec: 90}
	w.on("POST", "/calls", 200, `{"id":"call_123","status":"queued","queued_at":"2026-12-20T09:30:00Z"}`)
	w.do("PlaceCall", func() (any, error) { return p.PlaceCall(ctx, call) })
	w.once("POST", "/calls", 200, `{"status":"queued"}`)
	w.do("PlaceCall without an id", func() (any, error) { return p.PlaceCall(ctx, call) })
	w.on("GET", "/calls/", 200, `{"id":"call_123","status":"completed","outcome":"confirmed","dtmf":"1","duration_sec":38}`)
	w.do("GetCall", func() (any, error) { return p.GetCall(ctx, "call_123") })
	wireStatusErrors(w, "POST", "/calls", func() (any, error) { return p.PlaceCall(ctx, call) })
	body := []byte(`{"id":"call_123","status":"completed","outcome":"declined"}`)
	w.do("ParseResultWebhook", func() (any, error) {
		return p.ParseResultWebhook(body, http.Header{"X-Signature": {"sha256=" + ikit.SignHex("gw-secret", body)}})
	})
	w.do("ParseResultWebhook bad signature", func() (any, error) {
		return p.ParseResultWebhook(body, http.Header{"X-Owletly-Signature": {"sha256=00"}})
	})
	w.golden("telephony-gateway")
}
