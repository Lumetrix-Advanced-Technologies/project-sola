// Owned by module shield. Consumers must not edit; request changes from the owner.

package wallet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// bKash tokenized checkout (v1.2.0-beta). Credentials: app_key, app_secret, username, password,
// base_url (optional; sandbox https://tokenized.sandbox.bka.sh/v1.2.0-beta). The id_token is cached per
// app key. The customer is redirected to bkashURL; bKash sends them back to CallbackURL with
// ?paymentID=&status=success|failure|cancel, after which shield calls ExecutePayment server-side.
type bkash struct {
	cfg  ikit.Config
	base string
	clk  clock.Clock
}

var bkashTokens = struct {
	sync.Mutex
	m map[string]bkashToken
}{m: map[string]bkashToken{}}

type bkashToken struct {
	id  string
	exp time.Time
}

func init() {
	Adapters.Register("bkash", func(cfg ikit.Config) (Provider, error) {
		// the credential api_version picks the API: v1.2.0-beta (this file, the default) or v2 (bkash_v2.go, BUG-0501)
		switch v := strings.TrimSpace(cfg.Credentials["api_version"]); v {
		case "", BkashAPIV1:
		case BkashAPIV2:
			return newBkashV2(cfg)
		default:
			return nil, ikit.NotConfigured("bkash", "api_version must be "+BkashAPIV1+" or "+BkashAPIV2+", not "+v)
		}
		for _, k := range []string{"app_key", "app_secret", "username", "password"} {
			if _, err := cfg.Cred(k); err != nil {
				return nil, err
			}
		}
		clk := cfg.ClockOrReal()
		return &bkash{cfg: cfg, base: cfg.BaseOr("https://tokenized.pay.bka.sh/v1.2.0-beta"), clk: clk}, nil
	})
}

func (b *bkash) Name() string { return "bkash" }

func (b *bkash) token(ctx context.Context) (string, error) {
	// keyed by every credential (hashed): a token is only reused by the credentials that obtained it
	c := b.cfg.Credentials
	sum := sha256.Sum256([]byte(strings.Join([]string{b.base, c["app_key"], c["app_secret"], c["username"], c["password"]}, "\x00")))
	key := hex.EncodeToString(sum[:])
	bkashTokens.Lock()
	t, ok := bkashTokens.m[key]
	bkashTokens.Unlock()
	if ok && b.clk.Now().Before(t.exp) {
		return t.id, nil
	}
	var out struct {
		IDToken       string `json:"id_token"`
		ExpiresIn     int64  `json:"expires_in"`
		StatusCode    string `json:"statusCode"`
		StatusMessage string `json:"statusMessage"`
	}
	hdr := map[string]string{"username": b.cfg.Credentials["username"], "password": b.cfg.Credentials["password"]}
	in := map[string]string{"app_key": b.cfg.Credentials["app_key"], "app_secret": b.cfg.Credentials["app_secret"]}
	if err := call(ctx, b.cfg.HTTP, "bkash", http.MethodPost, b.base+"/tokenized/checkout/token/grant", hdr, in, &out); err != nil {
		return "", err
	}
	if out.IDToken == "" {
		return "", ikit.NotConfigured("bkash", "token grant failed: "+out.StatusMessage)
	}
	life := time.Duration(max(out.ExpiresIn, 600)) * time.Second
	bkashTokens.Lock()
	bkashTokens.m[key] = bkashToken{id: out.IDToken, exp: b.clk.Now().Add(life - 5*time.Minute)}
	bkashTokens.Unlock()
	return out.IDToken, nil
}

func (b *bkash) auth(ctx context.Context) (map[string]string, error) {
	tok, err := b.token(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]string{"Authorization": tok, "X-App-Key": b.cfg.Credentials["app_key"]}, nil
}

// bkashPayment is the common shape of create/execute/query responses.
type bkashPayment struct {
	PaymentID             string `json:"paymentID"`
	BkashURL              string `json:"bkashURL"`
	TrxID                 string `json:"trxID"`
	TransactionStatus     string `json:"transactionStatus"`
	Amount                any    `json:"amount"`
	Currency              string `json:"currency"`
	MerchantInvoiceNumber string `json:"merchantInvoiceNumber"`
	PayerReference        string `json:"payerReference"`
	PaymentExecuteTime    string `json:"paymentExecuteTime"`
	StatusCode            string `json:"statusCode"`
	StatusMessage         string `json:"statusMessage"`
}

func bkashStatus(s string) string {
	switch strings.ToLower(s) {
	case "completed":
		return StatusCompleted
	case "initiated", "inprogress", "authorized", "pending authorized":
		return StatusInitiated
	case "cancelled":
		return StatusCancelled
	case "expired":
		return StatusExpired
	case "refunded":
		return StatusRefunded
	}
	return StatusFailed
}

func (b *bkash) toPayment(p bkashPayment) Payment {
	out := Payment{Provider: "bkash", ID: p.PaymentID, MerchantRef: p.MerchantInvoiceNumber, Status: bkashStatus(p.TransactionStatus),
		AmountMinor: ikit.TakaMinor(p.Amount), Currency: orDefault(p.Currency, "BDT"), PayerPhone: p.PayerReference, TrxID: p.TrxID,
		RedirectURL: p.BkashURL, CreatedAt: b.clk.Now()}
	if out.Status == StatusFailed {
		out.FailureCode = orDefault(p.StatusCode, "failed")
	}
	if out.Status == StatusCompleted {
		t := b.clk.Now()
		out.CompletedAt = &t
	}
	return out
}

func (b *bkash) CreatePayment(ctx context.Context, req PaymentRequest) (Payment, error) {
	hdr, err := b.auth(ctx)
	if err != nil {
		return Payment{}, err
	}
	payer := strings.TrimPrefix(req.PayerPhone, "+88")
	if payer == "" {
		payer = req.MerchantRef
	}
	in := map[string]string{"mode": "0011", "payerReference": payer, "callbackURL": req.CallbackURL, "amount": amountString(req.AmountMinor),
		"currency": orDefault(req.Currency, "BDT"), "intent": orDefault(req.Intent, "sale"), "merchantInvoiceNumber": req.MerchantRef}
	var out bkashPayment
	if err := call(ctx, b.cfg.HTTP, "bkash", http.MethodPost, b.base+"/tokenized/checkout/create", hdr, in, &out); err != nil {
		return Payment{}, err
	}
	if out.PaymentID == "" || (out.StatusCode != "" && out.StatusCode != "0000") {
		return Payment{}, apperr.Unprocessable("wallet_rejected", "bkash: "+orDefault(out.StatusMessage, "payment not created"))
	}
	p := b.toPayment(out)
	p.Status, p.AmountMinor, p.Currency = StatusInitiated, req.AmountMinor, orDefault(req.Currency, "BDT")
	return p, nil
}

func (b *bkash) ExecutePayment(ctx context.Context, paymentID string) (Payment, error) {
	hdr, err := b.auth(ctx)
	if err != nil {
		return Payment{}, err
	}
	var out bkashPayment
	if err := call(ctx, b.cfg.HTTP, "bkash", http.MethodPost, b.base+"/tokenized/checkout/execute", hdr, map[string]string{"paymentID": paymentID}, &out); err != nil {
		if maybeSent(err) { // the execute may have run and its answer was lost: the query settles it (as v2's)
			if p, qerr := b.Verify(ctx, paymentID); qerr == nil && p.Status != StatusInitiated {
				return p, nil
			}
		}
		return Payment{}, err
	}
	if out.PaymentID == "" { // e.g. already executed: the query is authoritative
		return b.Verify(ctx, paymentID)
	}
	return b.toPayment(out), nil
}

func (b *bkash) Verify(ctx context.Context, paymentID string) (Payment, error) {
	hdr, err := b.auth(ctx)
	if err != nil {
		return Payment{}, err
	}
	var out bkashPayment
	if err := call(ctx, b.cfg.HTTP, "bkash", http.MethodPost, b.base+"/tokenized/checkout/payment/status", hdr, map[string]string{"paymentID": paymentID}, &out); err != nil {
		return Payment{}, err
	}
	if out.PaymentID == "" {
		out.PaymentID = paymentID
	}
	return b.toPayment(out), nil
}

func (b *bkash) Refund(ctx context.Context, req RefundRequest) (Refund, error) {
	trxID, hdr, err := bkashRefundable(ctx, b, req.PaymentID)
	if err != nil {
		return Refund{}, err
	}
	var out struct {
		RefundTrxID       string `json:"refundTrxID"`
		TransactionStatus string `json:"transactionStatus"`
		StatusCode        string `json:"statusCode"`
		StatusMessage     string `json:"statusMessage"`
		ErrorCode         string `json:"errorCode"` // older gateways answer errors as errorCode / errorMessage
		ErrorMessage      string `json:"errorMessage"`
	}
	in := map[string]string{"paymentID": req.PaymentID, "trxID": trxID, "amount": amountString(req.AmountMinor), "sku": orDefault(req.SKU, "advance"), "reason": req.Reason}
	if err := call(ctx, b.cfg.HTTP, "bkash", http.MethodPost, b.base+"/tokenized/checkout/payment/refund", hdr, in, &out); err != nil {
		if maybeSent(err) {
			// bKash may have executed it, and its refund call takes no idempotency key (it allows up to 10 partial
			// refunds per payment): never retryable, or a retry could refund twice (BUG-1002). The cause is kept as text
			// only, so the chain no longer says ikit.ErrUnavailable.
			return Refund{}, ErrRefundOutcomeUnknown.Wrap(errors.New(err.Error()))
		}
		return Refund{}, err
	}
	st := StatusFailed
	if strings.EqualFold(out.TransactionStatus, "Completed") {
		st = StatusCompleted
	} else if err := bkashRefundErr(orDefault(out.StatusCode, out.ErrorCode), orDefault(out.StatusMessage, out.ErrorMessage)); err != nil {
		return Refund{}, err
	}
	return Refund{ID: out.RefundTrxID, PaymentID: req.PaymentID, AmountMinor: req.AmountMinor, Status: st, At: b.clk.Now()}, nil
}

// bkashAPI is what a refund asks of either bKash API.
type bkashAPI interface {
	Verify(ctx context.Context, paymentID string) (Payment, error)
	auth(ctx context.Context) (map[string]string, error)
}

// bkashRefundable is the transaction a refund of the payment names (one it has; 422 payment_not_refundable otherwise)
// and the header of the refund call.
func bkashRefundable(ctx context.Context, b bkashAPI, paymentID string) (trxID string, hdr map[string]string, err error) {
	p, err := b.Verify(ctx, paymentID)
	if err != nil {
		return "", nil, err
	}
	if p.TrxID == "" {
		return "", nil, apperr.Unprocessable("payment_not_refundable", "bkash: payment has no transaction")
	}
	hdr, err = b.auth(ctx)
	return p.TrxID, hdr, err
}

// bkashRefundErr turns the error code bKash answers a refund with (HTTP 200; research bangladesh-payments-and-bkash.md
// §3.6) into a state the operator can act on (BUG-0505: before, every refusal was a bare failed refund, refund_failed,
// with no next step). Refunds only: on an execute, 2023 is the payer's balance. Both are final (Unprocessable, never
// retried by itself): the operator acts, then refunds again or records an off-platform refund. nil: no error code (a
// refund bKash did not complete for no stated reason stays a failed Refund).
func bkashRefundErr(code, msg string) error {
	switch code = strings.TrimSpace(code); code {
	case "", "0000":
		return nil
	case "2071": // "Refund after %s days not allowed": the same rule as shield's own check (shield compliance.go)
		return apperr.Unprocessable("refund_window_closed", "bkash: the payment is past bKash's 60-day refund window; refund the shopper "+
			"outside Owletly and record it (kb/runbooks/payments.md, advance fee refunds)").WithMeta("provider_code", code)
	case "2023": // "Insufficient Balance": bKash pays refunds from the merchant's collection balance
		return apperr.Unprocessable("insufficient_provider_balance", "bkash: the merchant's bKash collection balance is too low for this "+
			"refund; add funds to the bKash merchant account, then refund again").WithMeta("provider_code", code)
	}
	return apperr.Unprocessable("wallet_rejected", "bkash: "+orDefault(msg, "the refund was refused")+" (code "+code+")").WithMeta("provider_code", code)
}

// ParseWebhook parses a bKash notification. bKash tokenized checkout callbacks are not signed:
// the event is a hint only and shield always queries the payment (Verify) before acting.
func (b *bkash) ParseWebhook(body []byte, _ http.Header) (WebhookEvent, error) {
	var in struct {
		PaymentID         string `json:"paymentID"`
		PaymentIDAlt      string `json:"paymentId"`
		TrxID             string `json:"trxID"`
		TransactionStatus string `json:"transactionStatus"`
		Amount            any    `json:"amount"`
		Currency          string `json:"currency"`
		Invoice           string `json:"merchantInvoiceNumber"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return WebhookEvent{}, apperr.BadRequest("invalid_payload", err.Error())
	}
	id := orDefault(in.PaymentID, in.PaymentIDAlt)
	if id == "" {
		return WebhookEvent{}, apperr.BadRequest("invalid_payload", "paymentID is required")
	}
	return WebhookEvent{PaymentID: id, MerchantRef: in.Invoice, Status: bkashStatus(in.TransactionStatus), TrxID: in.TrxID,
		AmountMinor: ikit.TakaMinor(in.Amount), Currency: orDefault(in.Currency, "BDT")}, nil
}

func orDefault(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}
