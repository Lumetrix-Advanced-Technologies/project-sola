// Owned by module shield. Consumers must not edit; request changes from the owner.

package wallet

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// bKash tokenized checkout v2 (BUG-0501). Written on 2026-12-18 from bKash's PUBLIC developer documentation
// (developer.bka.sh, pages dated 2026-09-29) WITHOUT a sandbox run: it is selected only by the credential
// api_version=v2, and v1.2.0-beta (bkash.go) stays the default until the run in kb/runbooks/accounts-and-secrets.md
// ("bKash v2: what the sandbox run must confirm") has passed.
//
// What v2 adds over v1.2.0-beta: Auth & Capture (a payment created with intent "authorization" and executed after the
// payer's approval only holds the amount; the merchant captures all or part of it once, or voids it; an untouched hold
// lapses), the Refund Status API (every refund made on a payment), refresh tokens, and the error envelope
// {internalCode, externalCode, errorMessageEn}. Field names moved to paymentId / trxId / bkashURL.
//
// Documented (and pinned by the contract tests in bkash_v2_test.go): grant-token, refresh-token, payment/create,
// payment/execute, query/payment, refund/payment/transaction, refund/payment/status, their bodies and answers.
// NOT documented on the public pages (assumed here, to be confirmed in the sandbox): the capture and void paths and
// bodies, the transaction status of a voided or lapsed hold, the production base URL, and whether v1.2.0-beta
// paymentIDs can be executed, queried and refunded through v2.
type bkashV2 struct {
	cfg  ikit.Config
	base string
	clk  clock.Clock
}

// bKash v2 endpoints. The production URL is not on the public pages (they show the sandbox only): it follows v1's host.
const (
	BkashAPIV1           = "v1.2.0-beta"
	BkashAPIV2           = "v2"
	BkashV2SandboxURL    = "https://tokenized.sandbox.bka.sh/v2/tokenized-checkout"
	BkashV2ProductionURL = "https://tokenized.pay.bka.sh/v2/tokenized-checkout" // UNCONFIRMED (sandbox run)
)

// v2 paths under the base URL. Capture and void are not on the public pages: named after the documented
// /payment/create and /payment/execute (UNCONFIRMED, sandbox run).
const (
	bkV2Grant        = "/auth/grant-token"
	bkV2Refresh      = "/auth/refresh-token"
	bkV2Create       = "/payment/create"
	bkV2Execute      = "/payment/execute"
	bkV2Query        = "/query/payment"
	bkV2Capture      = "/payment/capture" // UNCONFIRMED
	bkV2Void         = "/payment/void"    // UNCONFIRMED
	bkV2Refund       = "/refund/payment/transaction"
	bkV2RefundStatus = "/refund/payment/status"
)

// bKash allows Grant and Refresh Token at most twice an hour per app (more blocks the app for an hour): one token per
// credential set is kept for the whole process and renewed with its refresh token five minutes before it expires
// (bKash: refresh between the 50th and 55th minute). Each entry has its own lock, so concurrent callers wait for one
// renewal instead of each asking for a token.
var bkashV2Tokens = struct {
	sync.Mutex
	m map[string]*bkashV2Token
}{m: map[string]*bkashV2Token{}}

type bkashV2Token struct {
	mu         sync.Mutex
	id         string
	exp        time.Time
	refresh    string
	refreshExp time.Time
}

func newBkashV2(cfg ikit.Config) (Provider, error) {
	for _, k := range []string{"app_key", "app_secret", "username", "password"} {
		if _, err := cfg.Cred(k); err != nil {
			return nil, err
		}
	}
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	base := baseURL(cfg.BaseURL, cfg.Credentials["base_url"], BkashV2ProductionURL)
	if strings.Contains(base, "/"+BkashAPIV1) {
		return nil, ikit.NotConfigured("bkash", "api_version v2 needs a v2 base URL (…/v2/tokenized-checkout), not a v1.2.0-beta one")
	}
	return &bkashV2{cfg: cfg, base: base, clk: clk}, nil
}

func (b *bkashV2) Name() string { return "bkash" }

// v2Answer is the common part of every v2 answer: an error comes as externalCode / errorMessageEn (the grant as
// statusCode / statusMessage).
type v2Answer struct {
	InternalCode   string `json:"internalCode"`
	ExternalCode   string `json:"externalCode"`
	ErrorMessageEn string `json:"errorMessageEn"`
	StatusCode     string `json:"statusCode"`
	StatusMessage  string `json:"statusMessage"`
}

// v2Err is a request bKash answered with an error code (it was processed: never "maybe sent").
type v2Err struct {
	Code, Internal, Message string
	HTTP                    int
}

func (e *v2Err) Error() string {
	return fmt.Sprintf("bkash: %s (code %s)", orDefault(e.Message, "request refused"), orDefault(e.Code, strconv.Itoa(e.HTTP)))
}

// asV2Err returns the bKash error code of err ("" when bKash did not answer with one).
func asV2Err(err error) (*v2Err, bool) {
	var e *v2Err
	ok := errors.As(err, &e)
	return e, ok
}

// rejected turns a bKash error answer into the wallet kind's typed refusal (wallet_rejected, final).
func (e *v2Err) rejected() error {
	return apperr.Unprocessable("wallet_rejected", e.Error()).WithMeta("provider_code", e.Code).Wrap(e)
}

// post sends one v2 call. Like call (httpjson.go): a transport error before the request left is a plain outage, one
// after it may have reached bKash is marked sent (sentErr); 5xx are sent outages, 429 a plain one, 401/403 credentials.
// Unlike call it reads the body of a 4xx too, where v2 puts its error envelope; an error envelope (on any status) is a
// *v2Err, and code 503 ("System is undergoing maintenance") a plain outage (nothing was processed).
func (b *bkashV2) post(ctx context.Context, path string, hdr map[string]string, in, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.base+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	client := b.cfg.HTTP
	if client == nil {
		client = ikit.DefaultHTTPClient()
	}
	if err := ctx.Err(); err != nil {
		return ikit.Unavailable("bkash", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		if notSent(err) {
			return ikit.Unavailable("bkash", err)
		}
		return sentErr{ikit.Unavailable("bkash", err)}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode >= 500:
		return sentErr{ikit.Unavailable("bkash", fmt.Errorf("HTTP %d", resp.StatusCode))}
	case resp.StatusCode == http.StatusTooManyRequests:
		return ikit.Unavailable("bkash", fmt.Errorf("HTTP %d", resp.StatusCode))
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ikit.NotConfigured("bkash", fmt.Sprintf("credentials rejected (HTTP %d)", resp.StatusCode))
	}
	var ans v2Answer
	jsonErr := json.Unmarshal(body, &ans)
	// v2 answers errors as externalCode / errorMessageEn; the token calls (and, in case, v1-style answers) as
	// statusCode / statusMessage
	code, msg := strings.TrimSpace(ans.ExternalCode), ans.ErrorMessageEn
	if code == "" {
		code, msg = strings.TrimSpace(ans.StatusCode), ans.StatusMessage
	}
	if jsonErr == nil && code != "" && code != "0000" {
		if code == "503" {
			return ikit.Unavailable("bkash", fmt.Errorf("maintenance: %s", msg))
		}
		return &v2Err{Code: code, Internal: ans.InternalCode, Message: msg, HTTP: resp.StatusCode}
	}
	if resp.StatusCode >= 400 {
		return &v2Err{Code: "", Message: fmt.Sprintf("bKash refused the request (HTTP %d)", resp.StatusCode), HTTP: resp.StatusCode}
	}
	if jsonErr != nil { // a 2xx we cannot read: it may say the call was executed
		return sentErr{ikit.Unavailable("bkash", fmt.Errorf("unexpected response: %w", jsonErr))}
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return sentErr{ikit.Unavailable("bkash", fmt.Errorf("unexpected response: %w", err))}
		}
	}
	return nil
}

// tokenKey keys the token cache by every credential (hashed): a token is only reused by the credentials that got it.
func (b *bkashV2) tokenKey() string {
	c := b.cfg.Credentials
	sum := sha256.Sum256([]byte(strings.Join([]string{b.base, c["app_key"], c["app_secret"], c["username"], c["password"]}, "\x00")))
	return hex.EncodeToString(sum[:])
}

type v2TokenAnswer struct {
	v2Answer
	IDToken      string `json:"id_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    any    `json:"expires_in"` // documented as a string, sampled as a number
	TokenType    string `json:"token_type"`
}

func (b *bkashV2) token(ctx context.Context) (string, error) {
	key := b.tokenKey()
	bkashV2Tokens.Lock()
	t, ok := bkashV2Tokens.m[key]
	if !ok {
		t = &bkashV2Token{}
		bkashV2Tokens.m[key] = t
	}
	bkashV2Tokens.Unlock()
	t.mu.Lock()
	defer t.mu.Unlock()
	now := b.clk.Now()
	if t.id != "" && now.Before(t.exp) {
		return t.id, nil
	}
	c := b.cfg.Credentials
	hdr := map[string]string{"username": c["username"], "password": c["password"]}
	var out v2TokenAnswer
	err := errors.New("no refresh token")
	if t.refresh != "" && now.Before(t.refreshExp) {
		err = b.post(ctx, bkV2Refresh, hdr, map[string]string{"app_key": c["app_key"], "app_secret": c["app_secret"],
			"refresh_token": t.refresh}, &out)
		if err != nil && errors.Is(err, ikit.ErrUnavailable) {
			return "", err // an outage: never spend a grant on it (two token calls an hour)
		}
	}
	if err != nil || out.IDToken == "" {
		out = v2TokenAnswer{}
		if err := b.post(ctx, bkV2Grant, hdr, map[string]string{"app_key": c["app_key"], "app_secret": c["app_secret"]}, &out); err != nil {
			if e, ok := asV2Err(err); ok {
				return "", ikit.NotConfigured("bkash", "token grant failed: "+e.Error())
			}
			return "", err
		}
	}
	if out.IDToken == "" {
		return "", ikit.NotConfigured("bkash", "token grant failed: "+orDefault(out.StatusMessage, "no id_token"))
	}
	life := time.Duration(max(anyInt(out.ExpiresIn), 600)) * time.Second
	t.id, t.exp = out.IDToken, now.Add(life-5*time.Minute)
	if out.RefreshToken != "" { // bKash: a refresh token lasts 30 days; a day less, to be safe
		t.refresh, t.refreshExp = out.RefreshToken, now.Add(29*24*time.Hour)
	}
	return t.id, nil
}

func anyInt(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	}
	return 0
}

// auth is the header of every payment call: the id_token as sent in bKash's samples (no "Bearer " prefix) and the app
// key.
func (b *bkashV2) auth(ctx context.Context) (map[string]string, error) {
	tok, err := b.token(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]string{"Authorization": tok, "X-App-Key": b.cfg.Credentials["app_key"]}, nil
}

// v2Payment is the common shape of create / execute / query / capture / void answers.
type v2Payment struct {
	v2Answer
	PaymentID           string `json:"paymentId"`
	PaymentIDAlt        string `json:"paymentID"`
	BkashURL            string `json:"bkashURL"`
	BkashURLAlt         string `json:"bKashURL"` // the field table's spelling
	TrxID               string `json:"trxId"`
	TransactionStatus   string `json:"transactionStatus"`
	VerificationStatus  string `json:"verificationStatus"`
	Amount              any    `json:"amount"`
	CapturedAmount      any    `json:"capturedAmount"` // UNCONFIRMED (capture's answer)
	Currency            string `json:"currency"`
	Intent              string `json:"intent"`
	MerchantInvoice     string `json:"merchantInvoiceNumber"`
	MerchantInvoiceAlt  string `json:"merchantInvoice"` // query's spelling
	PayerReference      string `json:"payerReference"`
	PayerAccount        string `json:"payerAccount"`
	MaxRefundableAmount any    `json:"maxRefundableAmount"`
}

func (p v2Payment) id() string { return orDefault(p.PaymentID, p.PaymentIDAlt) }

// bkashV2Status maps v2's transactionStatus: Initiated (created, or approved and not executed yet), Authorized (an
// executed authorisation: held), Completed (executed sale, or captured authorisation), and the statuses the public
// pages do not list for a released or lapsed hold (Voided / Cancelled / Expired: UNCONFIRMED spellings). v1.2.0-beta's
// "Pending Authorized" (not executed yet) stays open as on v1: read as failed it would close an attempt whose money may
// still be taken (pinned by TestBkashV2StatusMap).
func bkashV2Status(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "completed", "captured":
		return StatusCompleted
	case "initiated", "inprogress", "pending authorized":
		return StatusInitiated
	case "authorized", "authorised":
		return StatusAuthorized
	case "voided", "void", "released":
		return StatusVoided
	case "cancelled", "canceled":
		return StatusCancelled
	case "expired":
		return StatusExpired
	case "refunded":
		return StatusRefunded
	}
	return StatusFailed
}

func (b *bkashV2) toPayment(p v2Payment) Payment {
	out := Payment{Provider: "bkash", ID: p.id(), MerchantRef: orDefault(p.MerchantInvoice, p.MerchantInvoiceAlt),
		Status: bkashV2Status(p.TransactionStatus), AmountMinor: parseMinor(p.Amount), Currency: orDefault(p.Currency, "BDT"),
		PayerPhone: orDefault(p.PayerAccount, p.PayerReference), TrxID: p.TrxID, RedirectURL: orDefault(p.BkashURL, p.BkashURLAlt),
		CreatedAt: b.clk.Now(), Intent: strings.ToLower(strings.TrimSpace(p.Intent)), CapturedMinor: parseMinor(p.CapturedAmount),
		AwaitingPayer: strings.EqualFold(strings.TrimSpace(p.VerificationStatus), "Incomplete"), MaxRefundableMinor: parseMinor(p.MaxRefundableAmount)}
	if out.Status == StatusFailed {
		out.FailureCode = orDefault(p.ExternalCode, "failed")
	}
	if out.Status == StatusCompleted {
		t := b.clk.Now()
		out.CompletedAt = &t
	}
	return out
}

// payErr maps a v2 error answer of a payment call: an unknown paymentId is not found, the rest a final refusal.
func payErr(err error) error {
	e, ok := asV2Err(err)
	if !ok {
		return err
	}
	if e.Code == "2002" { // Invalid Payment ID
		return apperr.NotFound("bkash payment", nil)
	}
	return e.rejected()
}

func (b *bkashV2) CreatePayment(ctx context.Context, req PaymentRequest) (Payment, error) {
	intent := orDefault(req.Intent, IntentSale)
	if intent != IntentSale && intent != IntentAuthorization {
		return Payment{}, apperr.Invalid("invalid payment", apperr.Field("intent", "invalid", "sale | authorization"))
	}
	hdr, err := b.auth(ctx)
	if err != nil {
		return Payment{}, err
	}
	payer := strings.TrimPrefix(req.PayerPhone, "+88")
	if payer == "" {
		payer = req.MerchantRef
	}
	in := map[string]string{"payerReference": payer, "callbackURL": req.CallbackURL, "amount": amountString(req.AmountMinor),
		"currency": orDefault(req.Currency, "BDT"), "intent": intent, "merchantInvoiceNumber": req.MerchantRef}
	var out v2Payment
	if err := b.post(ctx, bkV2Create, hdr, in, &out); err != nil {
		if e, ok := asV2Err(err); ok {
			return Payment{}, e.rejected()
		}
		return Payment{}, err
	}
	if out.id() == "" || orDefault(out.BkashURL, out.BkashURLAlt) == "" {
		return Payment{}, apperr.Unprocessable("wallet_rejected", "bkash: payment not created")
	}
	p := b.toPayment(out)
	p.Status, p.AmountMinor, p.Currency, p.Intent = StatusInitiated, req.AmountMinor, orDefault(req.Currency, "BDT"), intent
	return p, nil
}

// ExecutePayment executes a payment the payer approved: a sale is Completed, an authorisation Authorized (held). bKash
// executes a paymentId once: an answer that it was executed already (2062 / 2117 / 2068) or no answer at all is settled
// by the query, which is authoritative.
func (b *bkashV2) ExecutePayment(ctx context.Context, paymentID string) (Payment, error) {
	hdr, err := b.auth(ctx)
	if err != nil {
		return Payment{}, err
	}
	var out v2Payment
	if err := b.post(ctx, bkV2Execute, hdr, map[string]string{"paymentId": paymentID}, &out); err != nil {
		if e, ok := asV2Err(err); ok {
			switch e.Code {
			case "2062", "2068", "2117": // already executed
				return b.Verify(ctx, paymentID)
			}
			return Payment{}, payErr(err)
		}
		if maybeSent(err) { // bKash: when execute does not answer, query the payment
			if p, qerr := b.Verify(ctx, paymentID); qerr == nil && p.Status != StatusInitiated {
				return p, nil
			}
		}
		return Payment{}, err
	}
	if out.id() == "" {
		return b.Verify(ctx, paymentID)
	}
	return b.toPayment(out), nil
}

func (b *bkashV2) Verify(ctx context.Context, paymentID string) (Payment, error) {
	hdr, err := b.auth(ctx)
	if err != nil {
		return Payment{}, err
	}
	var out v2Payment
	if err := b.post(ctx, bkV2Query, hdr, map[string]string{"paymentId": paymentID}, &out); err != nil {
		return Payment{}, payErr(err)
	}
	if out.id() == "" {
		out.PaymentID = paymentID
	}
	return b.toPayment(out), nil
}

// CapturePayment implements HoldCapturer. bKash's documented rule for capture (and void): when it does not answer,
// send the same call again until it does; a second capture of a processed authorisation answers 2119, settled by the
// query. The body and path are UNCONFIRMED (sandbox run).
func (b *bkashV2) CapturePayment(ctx context.Context, paymentID string, amountMinor int64) (Payment, error) {
	in := map[string]string{"paymentId": paymentID}
	if amountMinor > 0 {
		in["amount"] = amountString(amountMinor)
	}
	return b.holdCall(ctx, bkV2Capture, paymentID, in)
}

// VoidPayment implements HoldCapturer (UNCONFIRMED path and body, sandbox run).
func (b *bkashV2) VoidPayment(ctx context.Context, paymentID string) (Payment, error) {
	return b.holdCall(ctx, bkV2Void, paymentID, map[string]string{"paymentId": paymentID})
}

func (b *bkashV2) holdCall(ctx context.Context, path, paymentID string, in map[string]string) (Payment, error) {
	hdr, err := b.auth(ctx)
	if err != nil {
		return Payment{}, err
	}
	var out v2Payment
	if err := b.post(ctx, path, hdr, in, &out); err != nil {
		if e, ok := asV2Err(err); ok && (e.Code == "2119" || e.Code == "2062" || e.Code == "2068" || e.Code == "2069") {
			return b.Verify(ctx, paymentID) // processed already (captured, voided or cancelled): the query says how
		}
		return Payment{}, payErr(err) // an outage stays retryable: bKash says to send capture / void again
	}
	if out.id() == "" || out.TransactionStatus == "" {
		return b.Verify(ctx, paymentID)
	}
	return b.toPayment(out), nil
}

// v2Refund is one refund as Refund and Refund Status answer it.
type v2Refund struct {
	v2Answer
	OriginalTrxID     string `json:"originalTrxId"`
	RefundTrxID       string `json:"refundTrxId"`
	TransactionStatus string `json:"refundTransactionStatus"`
	RefundAmount      any    `json:"refundAmount"`
	CompletedTime     string `json:"completedTime"`
}

// Refund implements Provider: POST refund/payment/transaction with the payment's trxId (from the query). Like v1, the
// call takes no idempotency key (up to 10 refunds a payment): an answer lost after the call may have reached bKash is
// ErrRefundOutcomeUnknown (BUG-1002); the payment kind then asks Refunds (Refund Status) before handing it to a person.
func (b *bkashV2) Refund(ctx context.Context, req RefundRequest) (Refund, error) {
	p, err := b.Verify(ctx, req.PaymentID)
	if err != nil {
		return Refund{}, err
	}
	if p.TrxID == "" {
		return Refund{}, apperr.Unprocessable("payment_not_refundable", "bkash: payment has no transaction")
	}
	hdr, err := b.auth(ctx)
	if err != nil {
		return Refund{}, err
	}
	in := map[string]string{"paymentId": req.PaymentID, "trxId": p.TrxID, "refundAmount": amountString(req.AmountMinor),
		"sku": orDefault(req.SKU, "advance"), "reason": orDefault(req.Reason, "refund")}
	var out v2Refund
	if err := b.post(ctx, bkV2Refund, hdr, in, &out); err != nil {
		if e, ok := asV2Err(err); ok {
			if rerr := bkashRefundErr(e.Code, e.Message); rerr != nil {
				return Refund{}, rerr
			}
			return Refund{}, e.rejected()
		}
		if maybeSent(err) {
			return Refund{}, ErrRefundOutcomeUnknown.Wrap(errors.New(err.Error()))
		}
		return Refund{}, err
	}
	st := StatusFailed
	if strings.EqualFold(out.TransactionStatus, "Completed") {
		st = StatusCompleted
	}
	amt := parseMinor(out.RefundAmount)
	if amt == 0 {
		amt = req.AmountMinor
	}
	return Refund{ID: out.RefundTrxID, PaymentID: req.PaymentID, AmountMinor: amt, Status: st, At: b.clk.Now()}, nil
}

// Refunds implements RefundLister (Refund Status: every refund made on the payment, newest bKash's order).
func (b *bkashV2) Refunds(ctx context.Context, paymentID, trxID string) ([]Refund, error) {
	hdr, err := b.auth(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		v2Answer
		OriginalTrxID      string     `json:"originalTrxId"`
		RefundTransactions []v2Refund `json:"refundTransactions"`
	}
	if err := b.post(ctx, bkV2RefundStatus, hdr, map[string]string{"paymentId": paymentID, "trxId": trxID}, &out); err != nil {
		if e, ok := asV2Err(err); ok {
			return nil, e.rejected()
		}
		return nil, err
	}
	refunds := make([]Refund, 0, len(out.RefundTransactions))
	for _, r := range out.RefundTransactions {
		st := StatusFailed
		if strings.EqualFold(r.TransactionStatus, "Completed") {
			st = StatusCompleted
		}
		refunds = append(refunds, Refund{ID: r.RefundTrxID, PaymentID: paymentID, AmountMinor: parseMinor(r.RefundAmount), Status: st,
			At: parseBkashTime(r.CompletedTime)})
	}
	return refunds, nil
}

// parseBkashTime reads bKash's "2026-09-20T14:47:03:555 GMT+0600" (milliseconds after a colon, the zone optional);
// zero when it cannot.
func parseBkashTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	date, zone, _ := strings.Cut(s, " GMT")
	if len(date) > 19 {
		date = date[:19] // drop ":555"
	}
	loc := time.FixedZone("BST", 6*3600)
	if zone != "" {
		if z, err := time.Parse("-0700", strings.TrimSpace(zone)); err == nil {
			loc = z.Location()
		}
	}
	t, err := time.ParseInLocation("2006-01-02T15:04:05", date, loc)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}

// ParseWebhook parses the payer's callback as a JSON body: unsigned, a hint only (the payment kind always queries;
// bKash's IPN is a separate, signed AWS SNS message handled by the payment kind, D-057).
func (b *bkashV2) ParseWebhook(body []byte, _ http.Header) (WebhookEvent, error) {
	var in struct {
		PaymentID         string `json:"paymentId"`
		PaymentIDAlt      string `json:"paymentID"`
		TrxID             string `json:"trxId"`
		TrxIDAlt          string `json:"trxID"`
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
		return WebhookEvent{}, apperr.BadRequest("invalid_payload", "paymentId is required")
	}
	return WebhookEvent{PaymentID: id, MerchantRef: in.Invoice, Status: bkashV2Status(in.TransactionStatus), TrxID: orDefault(in.TrxID, in.TrxIDAlt),
		AmountMinor: parseMinor(in.Amount), Currency: orDefault(in.Currency, "BDT")}, nil
}
