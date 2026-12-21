// Owned by module shield. Consumers must not edit; request changes from the owner.

package wallet

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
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

// Nagad online payment gateway (check-out API v-0.2.0). Credentials: merchant_id, merchant_number,
// merchant_private_key (PKCS#8, PEM or base64), pg_public_key (X.509, PEM or base64), server_ip (optional),
// base_url (optional; sandbox http://sandbox.mynagad.com:10080/remote-payment-gateway-1.0).
// Sensitive data is RSA-encrypted with Nagad's public key and signed SHA256withRSA with the merchant key.
// The payment id shield stores is Nagad's paymentReferenceId. Nagad has no execute step (Verify is
// authoritative) and refunds are made from the Nagad merchant panel.
type nagad struct {
	cfg        ikit.Config
	base       string
	clk        clock.Clock
	merchantID string
	priv       *rsa.PrivateKey
	pub        *rsa.PublicKey
}

// nagadCreated remembers created payments per idempotency key (Nagad rejects a re-used order id).
var nagadCreated = struct {
	sync.Mutex
	m map[string]Payment
}{m: map[string]Payment{}}

func init() {
	Register("nagad", func(cfg ikit.Config) (Provider, error) {
		mid, err := cfg.Cred("merchant_id")
		if err != nil {
			return nil, err
		}
		privRaw, err := cfg.Cred("merchant_private_key")
		if err != nil {
			return nil, err
		}
		pubRaw, err := cfg.Cred("pg_public_key")
		if err != nil {
			return nil, err
		}
		priv, err := parsePrivateKey(privRaw)
		if err != nil {
			return nil, ikit.NotConfigured("nagad", "merchant_private_key: "+err.Error())
		}
		pub, err := parsePublicKey(pubRaw)
		if err != nil {
			return nil, ikit.NotConfigured("nagad", "pg_public_key: "+err.Error())
		}
		clk := cfg.Clock
		if clk == nil {
			clk = clock.Real{}
		}
		return &nagad{cfg: cfg, base: baseURL(cfg.BaseURL, cfg.Credentials["base_url"], "https://api.mynagad.com"), clk: clk,
			merchantID: mid, priv: priv, pub: pub}, nil
	})
}

func keyDER(raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "-----") {
		b, _ := pem.Decode([]byte(raw))
		if b == nil {
			return nil, fmt.Errorf("invalid PEM")
		}
		return b.Bytes, nil
	}
	return base64.StdEncoding.DecodeString(raw)
}

func parsePrivateKey(raw string) (*rsa.PrivateKey, error) {
	der, err := keyDER(raw)
	if err != nil {
		return nil, err
	}
	if k, err := x509.ParsePKCS8PrivateKey(der); err == nil {
		if rk, ok := k.(*rsa.PrivateKey); ok {
			return rk, nil
		}
		return nil, fmt.Errorf("not an RSA key")
	}
	return x509.ParsePKCS1PrivateKey(der)
}

func parsePublicKey(raw string) (*rsa.PublicKey, error) {
	der, err := keyDER(raw)
	if err != nil {
		return nil, err
	}
	k, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, err
	}
	rk, ok := k.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("not an RSA key")
	}
	return rk, nil
}

func (n *nagad) Name() string { return "nagad" }

func (n *nagad) hdr() map[string]string {
	ip := orDefault(n.cfg.Credentials["server_ip"], "127.0.0.1")
	return map[string]string{"X-KM-Api-Version": "v-0.2.0", "X-KM-IP-V4": ip, "X-KM-Client-Type": "PC_WEB"}
}

// seal encrypts v for Nagad and signs it with the merchant key.
func (n *nagad) seal(v any) (string, string, error) {
	plain, err := json.Marshal(v)
	if err != nil {
		return "", "", err
	}
	enc, err := rsa.EncryptPKCS1v15(rand.Reader, n.pub, plain)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(plain)
	sig, err := rsa.SignPKCS1v15(rand.Reader, n.priv, crypto.SHA256, sum[:])
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(enc), base64.StdEncoding.EncodeToString(sig), nil
}

func (n *nagad) open(sensitive string, dst any) error {
	enc, err := base64.StdEncoding.DecodeString(sensitive)
	if err != nil {
		return err
	}
	plain, err := rsa.DecryptPKCS1v15(rand.Reader, n.priv, enc)
	if err != nil {
		return err
	}
	return json.Unmarshal(plain, dst)
}

func (n *nagad) dhakaNow() string {
	loc, err := time.LoadLocation("Asia/Dhaka")
	if err != nil {
		loc = time.FixedZone("BDT", 6*3600)
	}
	return n.clk.Now().In(loc).Format("20060102150405")
}

// orderID derives Nagad's ≤ 20-char alphanumeric order id from the idempotency key.
func nagadOrderID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "OWL" + strings.ToUpper(hex.EncodeToString(sum[:8]))
}

func (n *nagad) CreatePayment(ctx context.Context, req PaymentRequest) (Payment, error) {
	key := n.merchantID + "|" + orDefault(req.IdempotencyKey, req.MerchantRef)
	nagadCreated.Lock()
	if p, ok := nagadCreated.m[key]; ok {
		nagadCreated.Unlock()
		return p, nil
	}
	nagadCreated.Unlock()
	orderID := nagadOrderID(key)
	challenge := make([]byte, 20)
	_, _ = rand.Read(challenge)
	dt := n.dhakaNow()
	sens, sig, err := n.seal(map[string]string{"merchantId": n.merchantID, "datetime": dt, "orderId": orderID, "challenge": hex.EncodeToString(challenge)})
	if err != nil {
		return Payment{}, err
	}
	var initOut struct {
		SensitiveData string `json:"sensitiveData"`
		Signature     string `json:"signature"`
		Reason        string `json:"reason"`
		Message       string `json:"message"`
	}
	initURL := fmt.Sprintf("%s/api/dfs/check-out/initialize/%s/%s?locale=EN", n.base, url.PathEscape(n.merchantID), orderID)
	in := map[string]string{"accountNumber": n.cfg.Credentials["merchant_number"], "dateTime": dt, "sensitiveData": sens, "signature": sig}
	if err := call(ctx, n.cfg.HTTP, "nagad", http.MethodPost, initURL, n.hdr(), in, &initOut); err != nil {
		return Payment{}, err
	}
	if initOut.SensitiveData == "" {
		return Payment{}, apperr.Unprocessable("wallet_rejected", "nagad: "+orDefault(initOut.Message, initOut.Reason))
	}
	var session struct {
		PaymentReferenceID string `json:"paymentReferenceId"`
		Challenge          string `json:"challenge"`
	}
	if err := n.open(initOut.SensitiveData, &session); err != nil || session.PaymentReferenceID == "" {
		return Payment{}, ikit.Unavailable("nagad", fmt.Errorf("cannot read the initialize response: %v", err))
	}
	sens, sig, err = n.seal(map[string]string{"merchantId": n.merchantID, "orderId": orderID, "currencyCode": "050",
		"amount": amountString(req.AmountMinor), "challenge": session.Challenge})
	if err != nil {
		return Payment{}, err
	}
	var done struct {
		Status      string `json:"status"`
		CallBackURL string `json:"callBackUrl"`
		Message     string `json:"message"`
	}
	in = map[string]string{"sensitiveData": sens, "signature": sig, "merchantCallbackURL": req.CallbackURL}
	if err := call(ctx, n.cfg.HTTP, "nagad", http.MethodPost, n.base+"/api/dfs/check-out/complete/"+url.PathEscape(session.PaymentReferenceID),
		n.hdr(), in, &done); err != nil {
		return Payment{}, err
	}
	if !strings.EqualFold(done.Status, "Success") || done.CallBackURL == "" {
		return Payment{}, apperr.Unprocessable("wallet_rejected", "nagad: "+orDefault(done.Message, done.Status))
	}
	p := Payment{Provider: "nagad", ID: session.PaymentReferenceID, MerchantRef: req.MerchantRef, Status: StatusInitiated,
		AmountMinor: req.AmountMinor, Currency: orDefault(req.Currency, "BDT"), PayerPhone: req.PayerPhone, RedirectURL: done.CallBackURL,
		CreatedAt: n.clk.Now()}
	nagadCreated.Lock()
	nagadCreated.m[key] = p
	nagadCreated.Unlock()
	return p, nil
}

func nagadStatus(s string) string {
	switch strings.ToLower(s) {
	case "success":
		return StatusCompleted
	case "initiated", "ready", "inprogress", "in_progress":
		return StatusInitiated
	case "cancelled", "aborted":
		return StatusCancelled
	case "expired":
		return StatusExpired
	case "refunded":
		return StatusRefunded
	}
	return StatusFailed
}

// ExecutePayment: Nagad completes on its side; the verification call is authoritative.
func (n *nagad) ExecutePayment(ctx context.Context, paymentID string) (Payment, error) {
	return n.Verify(ctx, paymentID)
}

func (n *nagad) Verify(ctx context.Context, paymentID string) (Payment, error) {
	var out struct {
		MerchantID         string `json:"merchantId"`
		OrderID            string `json:"orderId"`
		PaymentRefID       string `json:"paymentRefId"`
		Amount             any    `json:"amount"`
		ClientMobileNo     string `json:"clientMobileNo"`
		IssuerPaymentRefNo string `json:"issuerPaymentRefNo"`
		Status             string `json:"status"`
		StatusCode         string `json:"statusCode"`
		IssuerPaymentTime  string `json:"issuerPaymentDateTime"`
	}
	if err := call(ctx, n.cfg.HTTP, "nagad", http.MethodGet, n.base+"/api/dfs/verify/payment/"+url.PathEscape(paymentID), n.hdr(), nil, &out); err != nil {
		return Payment{}, err
	}
	if out.MerchantID != "" && out.MerchantID != n.merchantID {
		return Payment{}, apperr.Unprocessable("wallet_rejected", "nagad: payment belongs to another merchant")
	}
	p := Payment{Provider: "nagad", ID: paymentID, MerchantRef: out.OrderID, Status: nagadStatus(out.Status), AmountMinor: parseMinor(out.Amount),
		Currency: "BDT", PayerPhone: out.ClientMobileNo, TrxID: out.IssuerPaymentRefNo, CreatedAt: n.clk.Now()}
	if p.Status == StatusFailed {
		p.FailureCode = orDefault(out.StatusCode, "failed")
	}
	if p.Status == StatusCompleted {
		t := n.clk.Now()
		p.CompletedAt = &t
	}
	return p, nil
}

func (n *nagad) Refund(context.Context, RefundRequest) (Refund, error) {
	return Refund{}, apperr.Unprocessable("refund_unsupported", "Nagad refunds are made from the Nagad merchant panel; record it there")
}

// ParseWebhook parses Nagad's redirect/notification parameters (JSON body or query-string form). Not signed:
// shield always verifies the payment with Verify before acting.
func (n *nagad) ParseWebhook(body []byte, _ http.Header) (WebhookEvent, error) {
	var in map[string]any
	if json.Unmarshal(body, &in) != nil {
		q, err := url.ParseQuery(string(body))
		if err != nil {
			return WebhookEvent{}, apperr.BadRequest("invalid_payload", "unreadable notification")
		}
		in = map[string]any{}
		for k := range q {
			in[k] = q.Get(k)
		}
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := in[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	id := str("payment_ref_id", "paymentRefId", "paymentReferenceId")
	if id == "" {
		return WebhookEvent{}, apperr.BadRequest("invalid_payload", "payment_ref_id is required")
	}
	return WebhookEvent{PaymentID: id, MerchantRef: str("order_id", "orderId"), Status: nagadStatus(str("status")), Currency: "BDT"}, nil
}
