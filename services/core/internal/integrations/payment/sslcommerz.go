package payment

import (
	"context"
	"crypto/md5" //nolint:gosec // SSLCommerz's IPN verify_sign scheme is MD5; it is a cheap filter, never proof (D-057)
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// SSLCommerz (API v4) as a payment adapter: the Bangladesh CARD CONTINGENCY of D-585 / D-586 (founders, 2026-12-03),
// built DORMANT. Research: kb/architecture/integrations/sslcommerz.md (section numbers below refer to it).
//
// Owletly's role (founders 2026-12-03, binding; D-587): Owletly is software for the business owner. The shopper pays on
// SSLCommerz's hosted page under the MERCHANT's own store (store_id / store_passwd from the merchant's own Merchant
// Enrollment Form); SSLCommerz settles to the merchant's own bank account. Owletly never receives, holds, pools or
// forwards the money and takes no cut: there is no application fee, split or payout here (none exists in the API).
//
// Dormancy: the adapter exists in every build, but payments offers it only to Bangladeshi workspaces and only while
// the operator switch payments.bd_card_contingency is on (countrypack: a GATED checkout provider). Flow A (Owletly's own
// subscription) never runs through a merchant's store.
//
// Calls (raw HTTPS, §4–§5; credentials travel as form fields or query parameters, so no URL of this adapter is ever
// logged and transport errors are stripped of their URL):
//
//	CreatePayment   POST {base}/gwprocess/v4/api.php (form)          → GatewayPageURL (https on the configured host)
//	Retrieve        GET  {base}/validator/api/merchantTransIDvalidationAPI.php?tran_id=…   (query by transaction id)
//	                GET  {base}/validator/api/validationserverAPI.php?val_id=…            (Order Validation API)
//	Refund          GET  {base}/validator/api/merchantTransIDvalidationAPI.php?bank_tran_id=…&refund_trans_id=…
//	RefundStatus    GET  {base}/validator/api/merchantTransIDvalidationAPI.php?refund_ref_id=…
//
// Verify before trusting (D-057, §12): an IPN or a browser return NEVER changes state. The ONLY way an attempt
// becomes captured is Retrieve: the transaction query by tran_id finds a VALID / VALIDATED transaction and the
// Order Validation API, called with this tenant's credentials, confirms it — tran_id equal to the attempt's,
// currency BDT and the initiation amount (currency_type / currency_amount) equal to the settlement amount. The
// payments module then compares that amount with its own stored attempt (ErrAmountMismatch otherwise). The IPN's
// verify_sign (MD5 keyed by md5(store_passwd), from SSLCommerz's official library, §5.4.1) is checked as a cheap
// filter — a forged or mis-signed IPN is refused with 401 — but even a correctly signed IPN is only a hint
// (Event.Verified false, NextStep retrieve): MD5 with no timestamp or nonce does not stop replay.
//
// Identity: one Owletly attempt = one tran_id = "S" + the attempt UUID in Crockford base32 (27 characters ≤ 30, §6.3).
// Attempt.ID = PaymentID = tran_id (queries are by tran_id: one tran_id may carry several tries on the hosted page,
// and the IPN carries tran_id, not the session key); ChargeID = bank_tran_id (needed for refunds); the session key is
// kept in Metadata only. A repeated CreatePayment for the same attempt reuses the tran_id (SSLCommerz has no
// idempotency header; a second session under the same tran_id is harmless because only a validated transaction for
// that tran_id and amount is ever accepted).
//
// Capabilities: no auth/capture and no void (no API), refunds by API including partial refunds (§5.7: a unique
// refund_trans_id, derived here from the idempotency key; the refund is PENDING until RefundStatus reports
// "refunded"; "cancelled" is treated as a failed refund, §5.7), no settlement or dispute API (payouts and chargebacks
// surface in the merchant panel and the bank statement), BDT only (10.00 – 500,000.00 per transaction, §6.1),
// 3-D Secure on the hosted page. Hosted redirect only: Owletly never embeds "Easy Checkout" (PCI SAQ A, §10).
//
// Credentials (the merchant's own; tenant settings of payments): store_id, store_passwd (secret), mode test (default,
// sandbox host) | live (refused unless live_enabled=true, the ADR-0021 gate), base_url (operator-only override),
// multi_card_name (set by payments from the merchant's channel choice: "" = every channel the store has), ipn_url
// (set by payments from its operator-only return_base_url).
type sslcommerzProvider struct {
	base        *url.URL
	storeID     string
	storePasswd string
	mode        string
	multiCard   string
	ipnURL      string
	clk         clock.Clock
	http        *http.Client
}

// NameSSLCommerz is the SSLCommerz adapter (Bangladesh card contingency, dormant; D-585 / D-586).
const NameSSLCommerz = "sslcommerz"

// SSLCommerz credential keys (in addition to CredMode, CredBaseURL, CredLiveEnabled).
const (
	CredStoreID       = "store_id"
	CredStorePasswd   = "store_passwd" // secret
	CredMultiCardName = "multi_card_name"
	CredIPNURL        = "ipn_url"
)

// SSLCommerz hosts (§4).
const (
	SSLCommerzSandboxURL = "https://sandbox.sslcommerz.com"
	SSLCommerzLiveURL    = "https://securepay.sslcommerz.com"

	sslSandboxHost = "sandbox.sslcommerz.com"
	sslLiveHost    = "securepay.sslcommerz.com"
)

// SSLCommerz paths (§4).
const (
	sslSessionPath    = "/gwprocess/v4/api.php"
	sslValidationPath = "/validator/api/validationserverAPI.php"
	sslQueryPath      = "/validator/api/merchantTransIDvalidationAPI.php"
)

// SSLCommerzCardsOnly is the multi_card_name value that limits the hosted page to Visa, Mastercard and Amex (§7).
const SSLCommerzCardsOnly = "visacard,mastercard,amexcard"

// Per-transaction limits in paisa (§6.1).
const (
	SSLCommerzMinMinor int64 = 1_000      // 10.00 BDT
	SSLCommerzMaxMinor int64 = 50_000_000 // 500,000.00 BDT
)

// sslAmountInRange refuses an amount outside SSLCommerz's per-transaction range before any call (§6.1).
func sslAmountInRange(minor int64) error {
	if minor < SSLCommerzMinMinor || minor > SSLCommerzMaxMinor {
		return apperr.Unprocessable("amount_out_of_range", "card payments through SSLCommerz take 10.00 to 500,000.00 BDT per transaction").
			WithMeta("min_minor", SSLCommerzMinMinor).WithMeta("max_minor", SSLCommerzMaxMinor)
	}
	return nil
}

// bdTime is Bangladesh Standard Time (UTC+6, no daylight saving): SSLCommerz reports tran_date in local time.
var bdTime = time.FixedZone("BST", 6*3600)

func sslcommerzCapabilities() Capabilities {
	return Capabilities{AuthCapture: false, ConfirmRequired: false, Void: false, Recurring: false, ThreeDS: true,
		RefundPartial: true, ManualRefunds: false, RefundIdempotent: true, Settlements: false, SignedWebhooks: false, Connect: false,
		HostedCheckout: true, Methods: []string{"card"}, Currencies: []string{"BDT"}}
}

func init() { Register(NameSSLCommerz, newSSLCommerz) }

func newSSLCommerz(cfg ikit.Config) (Provider, error) {
	get := func(k string) string { return strings.TrimSpace(cfg.Credentials[k]) }
	c := ParseCredentials(cfg.Credentials)
	mode := ModeTest
	switch c.Mode {
	case "", ModeTest, "sandbox":
	case ModeLive:
		mode = ModeLive
	default:
		return nil, ikit.NotConfigured("payment.sslcommerz", "mode must be test or live")
	}
	if mode == ModeLive && !c.LiveEnabled {
		return nil, ErrLiveGated
	}
	storeID, passwd := get(CredStoreID), get(CredStorePasswd)
	if storeID == "" || passwd == "" {
		return nil, ikit.NotConfigured("payment.sslcommerz", "store_id and store_passwd are required")
	}
	if len(storeID) > 30 || len(passwd) > 30 {
		return nil, ikit.NotConfigured("payment.sslcommerz", "store_id and store_passwd are at most 30 characters")
	}
	raw := orStr(c.BaseURL, strings.TrimRight(cfg.BaseURL, "/"))
	if raw == "" {
		raw = SSLCommerzSandboxURL
		if mode == ModeLive {
			raw = SSLCommerzLiveURL
		}
	}
	base, err := url.Parse(raw)
	if err != nil || base.Host == "" || (base.Scheme != "https" && base.Scheme != "http") || base.RawQuery != "" {
		return nil, ikit.NotConfigured("payment.sslcommerz", "base_url must be an absolute https URL")
	}
	// the mode and SSLCommerz's own hosts must agree, whatever the case, port or path of an operator's override: test
	// mode never calls the live host, and live mode never the sandbox — a sandbox validation of a test card would be
	// recorded as a real payment (review 2026-12-03)
	switch host := strings.ToLower(base.Hostname()); {
	case mode == ModeTest && host == sslLiveHost:
		return nil, ikit.NotConfigured("payment.sslcommerz", "the live host needs mode live")
	case mode == ModeLive && host == sslSandboxHost:
		return nil, ikit.NotConfigured("payment.sslcommerz", "live mode cannot use the sandbox host")
	}
	if base.Scheme == "http" && mode == ModeLive {
		return nil, ikit.NotConfigured("payment.sslcommerz", "live calls need https")
	}
	base.Path = strings.TrimRight(base.Path, "/")
	if mc := get(CredMultiCardName); mc != "" && !validMultiCard(mc) {
		return nil, ikit.NotConfigured("payment.sslcommerz", "multi_card_name must be comma-separated gateway keys")
	}
	ipn := get(CredIPNURL)
	if ipn != "" {
		if err := validURL("ipn_url", ipn, true); err != nil || len(ipn) > 255 {
			return nil, ikit.NotConfigured("payment.sslcommerz", "ipn_url must be an absolute http(s) URL of at most 255 characters")
		}
	}
	clk := cfg.Clock
	if clk == nil {
		clk = clock.Real{}
	}
	hc := cfg.HTTP
	if hc == nil {
		hc = ikit.DefaultHTTPClient()
	}
	return &sslcommerzProvider{base: base, storeID: storeID, storePasswd: passwd, mode: mode, multiCard: get(CredMultiCardName),
		ipnURL: ipn, clk: clk, http: hc}, nil
}

func validMultiCard(s string) bool {
	if len(s) > 255 {
		return false
	}
	for _, k := range strings.Split(s, ",") {
		if k == "" || len(k) > 40 {
			return false
		}
		for _, r := range k {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') {
				return false
			}
		}
	}
	return true
}

func (p *sslcommerzProvider) Name() string               { return NameSSLCommerz }
func (p *sslcommerzProvider) Mode() string               { return p.mode }
func (p *sslcommerzProvider) Capabilities() Capabilities { return sslcommerzCapabilities() }

// --- identifiers -------------------------------------------------------------------------------------------------

// crockford is Crockford's base32 alphabet (no I, L, O, U), unpadded.
var crockford = base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding)

// SSLCommerzTranID is the tran_id of a Owletly attempt: "S" + the attempt UUID in Crockford base32 (27 characters;
// SSLCommerz allows 30). Reversible with ParseSSLCommerzTranID.
func SSLCommerzTranID(attempt uuid.UUID) string { return "S" + crockford.EncodeToString(attempt[:]) }

// ParseSSLCommerzTranID returns the attempt UUID of a tran_id built by SSLCommerzTranID.
func ParseSSLCommerzTranID(tranID string) (uuid.UUID, bool) {
	if len(tranID) != 27 || tranID[0] != 'S' {
		return uuid.Nil, false
	}
	b, err := crockford.DecodeString(tranID[1:])
	if err != nil || len(b) != 16 {
		return uuid.Nil, false
	}
	id, err := uuid.FromBytes(b)
	if err != nil || SSLCommerzTranID(id) != tranID {
		return uuid.Nil, false
	}
	return id, true
}

// sslRefundTransID derives the refund_trans_id from the refund's idempotency key: the same refund retried sends the
// same id (SSLCommerz answers "processing — initiated already"), a different refund never collides.
func sslRefundTransID(idemKey string) string {
	sum := sha256.Sum256([]byte("owletly/sslcommerz/refund/v1|" + idemKey))
	return "R" + crockford.EncodeToString(sum[:16])
}

// --- amounts -----------------------------------------------------------------------------------------------------

// formatBDT renders paisa as SSLCommerz's decimal (10,2).
func formatBDT(minor int64) string { return fmt.Sprintf("%d.%02d", minor/100, minor%100) }

// parseBDT parses an SSLCommerz decimal ("100", "98.88", "103.00", "5.5") into paisa exactly (never floats). Digits
// beyond the second decimal must be zeros.
func parseBDT(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("empty amount")
	}
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" || len(whole) > 12 || strings.Trim(whole, "0123456789") != "" || strings.Trim(frac, "0123456789") != "" {
		return 0, fmt.Errorf("invalid amount %q", s)
	}
	if len(frac) > 2 {
		if strings.Trim(frac[2:], "0") != "" {
			return 0, fmt.Errorf("amount %q has more than two decimals", s)
		}
		frac = frac[:2]
	}
	for len(frac) < 2 {
		frac += "0"
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, err
	}
	f, _ := strconv.ParseInt(frac, 10, 64)
	return w*100 + f, nil
}

// --- transport -----------------------------------------------------------------------------------------------------

// errSSLMismatch: the validation answer does not belong to this attempt (another tran_id, a non-BDT currency, an
// initiation amount other than the settled amount). Nothing is applied.
var errSSLMismatch = apperr.Unprocessable("amount_mismatch", "sslcommerz: the validated transaction does not match the attempt")

// redactTransport strips the request URL (it carries store_passwd in the query string) from a transport error.
func redactTransport(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		msg := ue.Op + " request failed"
		if ue.Timeout() {
			msg += ": timeout"
		} else if ue.Err != nil {
			msg += ": " + strings.ReplaceAll(ue.Err.Error(), ue.URL, "<url>")
		}
		return errors.New(msg)
	}
	return errors.New("request failed")
}

func (p *sslcommerzProvider) endpoint(path string) string {
	u := *p.base
	u.Path = p.base.Path + path
	return u.String()
}

// call performs one request: GET with q as the query string, or POST with q form-encoded. out is decoded from JSON.
func (p *sslcommerzProvider) call(ctx context.Context, method, path string, q url.Values, out any) error {
	q.Set("store_id", p.storeID)
	q.Set("store_passwd", p.storePasswd)
	u := p.endpoint(path)
	var body io.Reader
	if method == http.MethodGet {
		u += "?" + q.Encode()
	} else {
		body = strings.NewReader(q.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return ikit.Unavailable("sslcommerz", errors.New("cannot build the request"))
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return ikit.Unavailable("sslcommerz", redactTransport(err))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return ikit.Unavailable("sslcommerz", fmt.Errorf("HTTP %d", resp.StatusCode))
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ikit.NotConfigured("payment.sslcommerz", fmt.Sprintf("credentials or IP rejected (HTTP %d)", resp.StatusCode))
	case resp.StatusCode != http.StatusOK:
		return ErrRejected.WithMessage("sslcommerz: HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return ikit.Unavailable("sslcommerz", errors.New("unexpected response (not JSON)"))
	}
	return nil
}

// apiConnect maps the APIConnect field of the query, refund and refund-status answers (§5.6): DONE is the only
// success; FAILED / INACTIVE are configuration problems (credentials, inactive store), INVALID_REQUEST is ours.
func apiConnect(v string) error {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "DONE":
		return nil
	case "FAILED":
		return ikit.NotConfigured("payment.sslcommerz", "store authentication failed (APIConnect FAILED)")
	case "INACTIVE":
		return ikit.NotConfigured("payment.sslcommerz", "the store or its API user is inactive (APIConnect INACTIVE)")
	case "":
		return ikit.Unavailable("sslcommerz", errors.New("answer without APIConnect"))
	}
	return ErrRejected.WithMessage("sslcommerz: request refused (APIConnect %s)", truncateStr(v, 40))
}

func truncateStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// --- payments --------------------------------------------------------------------------------------------------------

type sslSession struct {
	Status         string `json:"status"`
	FailedReason   string `json:"failedreason"`
	SessionKey     string `json:"sessionkey"`
	GatewayPageURL string `json:"GatewayPageURL"`
}

// CreatePayment implements Provider: opens a hosted session under the merchant's store (§5.1).
func (p *sslcommerzProvider) CreatePayment(ctx context.Context, req PaymentRequest) (Attempt, error) {
	caps := sslcommerzCapabilities()
	if err := validatePayment(req, caps); err != nil {
		return Attempt{}, err
	}
	if req.CaptureMethod == CaptureManual {
		return Attempt{}, notSupported(NameSSLCommerz, "authorise-only payments")
	}
	attemptID, err := uuid.Parse(req.Reference)
	if err != nil {
		return Attempt{}, apperr.Invalid("invalid payment request", apperr.Field("reference", "invalid", "sslcommerz needs the attempt UUID as the reference"))
	}
	if err := sslAmountInRange(req.Amount.Minor); err != nil {
		return Attempt{}, err
	}
	tranID := SSLCommerzTranID(attemptID)
	f := url.Values{}
	f.Set("total_amount", formatBDT(req.Amount.Minor))
	f.Set("currency", "BDT")
	f.Set("tran_id", tranID)
	f.Set("success_url", req.ReturnURL)
	f.Set("fail_url", req.ReturnURL) // a failure is pulled, never recorded as a cancellation
	f.Set("cancel_url", orStr(req.CancelURL, req.ReturnURL))
	if p.ipnURL != "" {
		f.Set("ipn_url", p.ipnURL)
	}
	if p.multiCard != "" {
		f.Set("multi_card_name", p.multiCard)
	}
	f.Set("emi_option", "0")
	f.Set("shipping_method", "NO")
	f.Set("product_category", "general")
	f.Set("product_profile", "general")
	names, items := sslProducts(req)
	f.Set("product_name", names)
	f.Set("num_of_item", strconv.Itoa(items))
	// the shopper as the merchant knows them (data minimisation: nothing is invented; §15 Q-S4)
	set := func(k, v string, n int) {
		if v = strings.TrimSpace(v); v != "" {
			f.Set(k, truncateStr(v, n))
		}
	}
	set("cus_name", orStr(req.Payer.Name, "Customer"), 50)
	set("cus_email", req.Payer.Email, 50)
	set("cus_phone", req.Payer.Phone, 20)
	f.Set("cus_country", "Bangladesh")
	f.Set("value_a", req.Reference) // echoed back; informational only (trusted only as validated)
	var s sslSession
	if err := p.call(ctx, http.MethodPost, sslSessionPath, f, &s); err != nil {
		return Attempt{}, err
	}
	if !strings.EqualFold(s.Status, "SUCCESS") || strings.TrimSpace(s.GatewayPageURL) == "" {
		return Attempt{}, ErrRejected.WithMessage("sslcommerz did not open a payment session").WithMeta("provider_status", truncateStr(s.Status, 20))
	}
	if !p.ownPage(s.GatewayPageURL) {
		return Attempt{}, ErrRejected.WithMessage("sslcommerz returned a payment page outside its configured host")
	}
	now := p.clk.Now().UTC()
	a := Attempt{Provider: NameSSLCommerz, Mode: p.mode, ID: tranID, PaymentID: tranID, Reference: req.Reference,
		Status: StatusRequiresAction, Amount: money.New(req.Amount.Minor, "BDT"), AmountCaptured: money.Zero("BDT"),
		AmountRefunded: money.Zero("BDT"), NextAction: NextAction{Type: NextActionRedirect, URL: s.GatewayPageURL},
		Metadata: simMeta(req.TenantID, req.Owner, req.Purpose, req.Reference, req.Metadata), CreatedAt: now}
	if s.SessionKey != "" {
		a.Metadata["sslcommerz_sessionkey"] = truncateStr(s.SessionKey, 50)
	}
	if !req.ExpiresAt.IsZero() {
		exp := req.ExpiresAt.UTC()
		a.ExpiresAt = &exp
	}
	return a, nil
}

// ownPage reports whether a GatewayPageURL is on the configured SSLCommerz host with its scheme (no open redirect).
func (p *sslcommerzProvider) ownPage(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return false
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && p.base.Scheme == "http") {
		return false
	}
	return strings.EqualFold(u.Host, p.base.Host)
}

// sslProducts names the goods for SSLCommerz's page (comma-separated, ≤ 255) and counts the items.
func sslProducts(req PaymentRequest) (string, int) {
	clean := func(s string) string {
		s = strings.Map(func(r rune) rune {
			if r == ',' || r < 0x20 {
				return ' '
			}
			return r
		}, s)
		return strings.TrimSpace(s)
	}
	if len(req.LineItems) == 0 {
		return truncateStr(orStr(clean(req.Description), "Order"), 255), 1
	}
	var names []string
	n := 0
	for _, li := range req.LineItems {
		names = append(names, clean(li.Name))
		n += int(min(li.Quantity, 1_000_000))
	}
	return truncateStr(strings.Join(names, ","), 255), max(n, 1)
}

// sslTransaction is one transaction as the query by tran_id (element[]) or the validation API reports it.
type sslTransaction struct {
	APIConnect     string `json:"APIConnect"`
	Status         string `json:"status"`
	TranID         string `json:"tran_id"`
	ValID          string `json:"val_id"`
	TranDate       string `json:"tran_date"`
	Amount         string `json:"amount"`
	StoreAmount    string `json:"store_amount"`
	Currency       string `json:"currency"`
	BankTranID     string `json:"bank_tran_id"`
	CardType       string `json:"card_type"`
	CardNo         string `json:"card_no"`
	CardBrand      string `json:"card_brand"`
	CardIssuerCC   string `json:"card_issuer_country_code"`
	CurrencyType   string `json:"currency_type"`
	CurrencyAmount string `json:"currency_amount"`
	RiskLevel      string `json:"risk_level"`
	RiskTitle      string `json:"risk_title"`
	Error          string `json:"error"`
	ValueA         string `json:"value_a"`
	ValidatedOn    string `json:"validated_on"`
	// ElementRaw is the query by tran_id's element[] (one entry per try under the tran_id).
	ElementRaw json.RawMessage `json:"element"`
}

func paidSSL(status string) bool {
	s := strings.ToUpper(strings.TrimSpace(status))
	return s == "VALID" || s == "VALIDATED"
}

// query runs the transaction query by tran_id (§5.6).
func (p *sslcommerzProvider) query(ctx context.Context, tranID string) ([]sslTransaction, error) {
	var out sslTransaction
	if err := p.call(ctx, http.MethodGet, sslQueryPath, url.Values{"tran_id": {tranID}, "v": {"1"}, "format": {"json"}}, &out); err != nil {
		return nil, err
	}
	if err := apiConnect(out.APIConnect); err != nil {
		return nil, err
	}
	var els []sslTransaction
	if len(out.ElementRaw) > 0 && string(out.ElementRaw) != "null" {
		if err := json.Unmarshal(out.ElementRaw, &els); err != nil {
			var one sslTransaction // some answers carry a single object
			if json.Unmarshal(out.ElementRaw, &one) != nil {
				return nil, ikit.Unavailable("sslcommerz", errors.New("unexpected transaction query answer"))
			}
			els = []sslTransaction{one}
		}
	}
	// keep only transactions of this tran_id (the answer is about tran_id; anything else is ignored)
	return slices.DeleteFunc(els, func(e sslTransaction) bool { return e.TranID != "" && e.TranID != tranID }), nil
}

// validate calls the Order Validation API for val_id and checks the answer belongs to tranID (§5.5).
func (p *sslcommerzProvider) validate(ctx context.Context, tranID, valID string) (sslTransaction, error) {
	if valID == "" || len(valID) > 50 {
		return sslTransaction{}, errSSLMismatch.WithMessage("sslcommerz: a paid transaction without a valid val_id")
	}
	var v sslTransaction
	if err := p.call(ctx, http.MethodGet, sslValidationPath, url.Values{"val_id": {valID}, "v": {"1"}, "format": {"json"}}, &v); err != nil {
		return sslTransaction{}, err
	}
	if v.APIConnect != "" {
		if err := apiConnect(v.APIConnect); err != nil {
			return sslTransaction{}, err
		}
	}
	if !paidSSL(v.Status) {
		return v, nil // INVALID_TRANSACTION or anything else: not paid
	}
	amount, err := parseBDT(v.Amount)
	if err != nil {
		return sslTransaction{}, errSSLMismatch.WithMessage("sslcommerz: the validated amount is unreadable")
	}
	switch {
	case v.TranID != tranID:
		return sslTransaction{}, errSSLMismatch.WithMessage("sslcommerz: the validated transaction belongs to another tran_id")
	case !strings.EqualFold(v.Currency, "BDT"):
		return sslTransaction{}, errSSLMismatch.WithMessage("sslcommerz: the validated transaction is not settled in BDT")
	case v.CurrencyType != "" && !strings.EqualFold(v.CurrencyType, "BDT"):
		return sslTransaction{}, errSSLMismatch.WithMessage("sslcommerz: the transaction was initiated in another currency")
	}
	if v.CurrencyAmount != "" {
		ca, err := parseBDT(v.CurrencyAmount)
		if err != nil || ca != amount {
			return sslTransaction{}, errSSLMismatch.WithMessage("sslcommerz: the initiation amount differs from the settled amount")
		}
	}
	return v, nil
}

// paidTransaction finds the validated transaction of tranID (nil when none is paid) and the query's elements.
func (p *sslcommerzProvider) paidTransaction(ctx context.Context, tranID string) (*sslTransaction, []sslTransaction, error) {
	els, err := p.query(ctx, tranID)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range els {
		if !paidSSL(e.Status) {
			continue
		}
		v, err := p.validate(ctx, tranID, e.ValID)
		if err != nil {
			return nil, els, err
		}
		if paidSSL(v.Status) {
			return &v, els, nil
		}
	}
	return nil, els, nil
}

// cardMethod is the display data of the method used: brand and last four only (card_no arrives masked, §10).
func cardMethod(t sslTransaction) *PaymentMethod {
	pm := &PaymentMethod{Type: "card"}
	switch strings.ToUpper(strings.TrimSpace(t.CardBrand)) {
	case "VISA":
		pm.Brand = "visa"
	case "MASTER", "MASTERCARD":
		pm.Brand = "mastercard"
	case "AMEX":
		pm.Brand = "amex"
	case "MOBILE BANKING":
		pm.Type = "mobile_banking"
	case "IB":
		pm.Type = "internet_banking"
	default:
		pm.Brand = strings.ToLower(truncateStr(strings.TrimSpace(t.CardBrand), 20))
	}
	if pm.Type == "card" {
		digits := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, t.CardNo)
		if len(digits) >= 4 && len(t.CardNo) >= 4 && strings.Trim(t.CardNo[len(t.CardNo)-4:], "0123456789") == "" {
			pm.Last4 = digits[len(digits)-4:]
		}
	}
	return pm
}

// Retrieve implements Provider: the authoritative state of an attempt (query by tran_id, then the Order Validation
// API for a paid transaction). id is the tran_id.
func (p *sslcommerzProvider) Retrieve(ctx context.Context, id string) (Attempt, error) {
	if _, ok := ParseSSLCommerzTranID(id); !ok {
		return Attempt{}, apperr.NotFound("sslcommerz transaction", nil)
	}
	paid, els, err := p.paidTransaction(ctx, id)
	if err != nil {
		return Attempt{}, err
	}
	a := Attempt{Provider: NameSSLCommerz, Mode: p.mode, ID: id, PaymentID: id, AmountCaptured: money.Zero("BDT"),
		AmountRefunded: money.Zero("BDT"), NextAction: NextAction{Type: NextActionNone}, Status: StatusRequiresAction}
	if ref, ok := ParseSSLCommerzTranID(id); ok {
		a.Reference = ref.String()
	}
	if paid != nil {
		amount, _ := parseBDT(paid.Amount) // checked by validate
		a.Status = StatusCaptured
		a.Amount, a.AmountCaptured = money.New(amount, "BDT"), money.New(amount, "BDT")
		a.ChargeID = truncateStr(paid.BankTranID, 80)
		a.PaymentMethod = cardMethod(*paid)
		if sa, err := parseBDT(paid.StoreAmount); err == nil && sa <= amount {
			fee := money.New(amount-sa, "BDT") // SSLCommerz's own figure for this payment (settled net, no payout report)
			a.Fee = &fee
		}
		if t, err := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(paid.TranDate), bdTime); err == nil {
			at := t.UTC()
			a.CapturedAt = &at
		}
		a.Metadata = map[string]string{"risk_level": truncateStr(paid.RiskLevel, 2), "risk_title": truncateStr(paid.RiskTitle, 50),
			"card_issuer_country": truncateStr(paid.CardIssuerCC, 2)}
		if n := countPaid(els); n > 1 {
			a.Metadata["sslcommerz_paid_transactions"] = strconv.Itoa(n) // more than one paid try under one tran_id: investigate
		}
		return a, nil
	}
	if len(els) == 0 {
		return a, nil // the shopper has not tried yet
	}
	// no paid transaction: the latest try decides; PENDING (or anything unknown) keeps the attempt open
	pending, failed, cancelled, expired := false, false, false, false
	reason := ""
	for _, e := range els {
		switch strings.ToUpper(strings.TrimSpace(e.Status)) {
		case "PENDING":
			pending = true
		case "FAILED":
			failed, reason = true, e.Error
		case "CANCELLED":
			cancelled = true
		case "EXPIRED", "UNATTEMPTED":
			expired = true
		default:
			pending = true
		}
	}
	switch {
	case pending:
	case failed:
		a.Status, a.FailureCode, a.FailureMessage = StatusFailed, "declined", truncateStr(reason, 200)
	case cancelled:
		a.Status, a.FailureCode = StatusFailed, "customer_cancelled"
	case expired:
		a.Status = StatusExpired
	}
	return a, nil
}

func countPaid(els []sslTransaction) int {
	n := 0
	for _, e := range els {
		if paidSSL(e.Status) {
			n++
		}
	}
	return n
}

// Capture implements Provider: SSLCommerz captures on the hosted page, so Capture is a Retrieve (idempotent).
func (p *sslcommerzProvider) Capture(ctx context.Context, req CaptureRequest) (Attempt, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Attempt{}, err
	}
	if req.Amount != nil {
		return Attempt{}, notSupported(NameSSLCommerz, "partial capture")
	}
	return p.Retrieve(ctx, req.ID)
}

// Void implements Provider: no session cancellation API (sessions expire at SSLCommerz).
func (p *sslcommerzProvider) Void(context.Context, VoidRequest) (Attempt, error) {
	return Attempt{}, notSupported(NameSSLCommerz, "void")
}

type sslRefundAnswer struct {
	APIConnect  string `json:"APIConnect"`
	BankTranID  string `json:"bank_tran_id"`
	TransID     string `json:"trans_id"`
	RefundRefID string `json:"refund_ref_id"`
	Status      string `json:"status"`
	ErrorReason string `json:"errorReason"`
	InitiatedOn string `json:"initiated_on"`
	RefundedOn  string `json:"refunded_on"`
}

// Refund implements Provider (§5.7): initiates a (partial) refund of the attempt's validated transaction. The refund
// is PENDING until RefundStatus reports it refunded; a retry with the same idempotency key sends the same
// refund_trans_id (SSLCommerz answers "processing": initiated already).
func (p *sslcommerzProvider) Refund(ctx context.Context, req RefundRequest) (Refund, error) {
	if err := requireKey(req.IdempotencyKey); err != nil {
		return Refund{}, err
	}
	if !strings.EqualFold(req.Amount.Currency, "BDT") || req.Amount.Minor <= 0 {
		return Refund{}, apperr.Invalid("invalid refund", apperr.Field("amount", "invalid", "a positive BDT amount"))
	}
	paid, _, err := p.paidTransaction(ctx, req.PaymentID)
	if err != nil {
		return Refund{}, err
	}
	if paid == nil || paid.BankTranID == "" {
		return Refund{}, ErrInvalidState.WithMessage("sslcommerz: no validated payment to refund for %s", truncateStr(req.PaymentID, 30))
	}
	captured, _ := parseBDT(paid.Amount)
	if req.Amount.Minor > captured {
		return Refund{}, apperr.Invalid("invalid refund", apperr.Field("amount", "invalid", "at most the captured amount"))
	}
	remarks := strings.TrimSpace(req.Reason)
	if remarks == "" {
		remarks = "Refund by the merchant"
	}
	q := url.Values{"bank_tran_id": {paid.BankTranID}, "refund_trans_id": {sslRefundTransID(req.IdempotencyKey)},
		"refund_amount": {formatBDT(req.Amount.Minor)}, "refund_remarks": {truncateStr(remarks, 255)}, "v": {"1"}, "format": {"json"}}
	if ref := strings.TrimSpace(req.Metadata["owletly_refund"]); ref != "" {
		q.Set("refe_id", truncateStr(ref, 50))
	}
	var ra sslRefundAnswer
	if err := p.call(ctx, http.MethodGet, sslQueryPath, q, &ra); err != nil {
		return Refund{}, err
	}
	if err := apiConnect(ra.APIConnect); err != nil {
		return Refund{}, err
	}
	r := Refund{ID: truncateStr(ra.RefundRefID, 50), PaymentID: req.PaymentID, Amount: money.New(req.Amount.Minor, "BDT"),
		Reason: req.Reason, CreatedAt: p.clk.Now().UTC()}
	switch strings.ToLower(strings.TrimSpace(ra.Status)) {
	case "success", "processing":
		r.Status = RefundPending
		if r.ID == "" {
			// accepted (or initiated already by a try whose answer was lost) but without the reference the status query
			// needs: it can never be polled, so payments hands it to the merchant (review 2026-12-03)
			r.FailureCode = RefundReferenceLost
		}
	case "failed":
		r.Status, r.FailureCode = RefundFailed, "provider_refused"
	default:
		return Refund{}, ikit.Unavailable("sslcommerz", fmt.Errorf("unexpected refund status %q", truncateStr(ra.Status, 20)))
	}
	return r, nil
}

// RefundReferenceLost is the FailureCode of a PENDING refund the provider accepted without returning its refund
// reference (SSLCommerz: a retry of a refund whose first answer was lost answers "processing — initiated already"
// without refund_ref_id, research §5.7). The refund can never be polled: payments hands it to the merchant to confirm
// from the provider's panel (a manual refund) instead of re-sending it forever. Added 2026-12-03 (review).
const RefundReferenceLost = "provider_reference_lost"

// RefundQuerier is implemented by providers whose refunds stay pending until the provider reports them done
// (SSLCommerz): payments polls a pending refund that has a provider refund id with RefundStatus instead of sending it
// again. Added 2026-12-03 (card contingency).
type RefundQuerier interface {
	RefundStatus(ctx context.Context, refundID string) (Refund, error)
}

// AsRefundQuerier returns p's refund-status operation when it has one.
func AsRefundQuerier(p Provider) (RefundQuerier, bool) {
	q, ok := p.(RefundQuerier)
	return q, ok
}

// RefundStatus implements RefundQuerier (§5.7): refunded → succeeded, processing → pending, cancelled → failed
// (SSLCommerz's description of "cancelled" is evidently a copy error; the money is treated as not refunded).
func (p *sslcommerzProvider) RefundStatus(ctx context.Context, refundID string) (Refund, error) {
	refundID = strings.TrimSpace(refundID)
	if refundID == "" || len(refundID) > 50 {
		return Refund{}, apperr.NotFound("sslcommerz refund", nil)
	}
	var ra sslRefundAnswer
	if err := p.call(ctx, http.MethodGet, sslQueryPath, url.Values{"refund_ref_id": {refundID}, "v": {"1"}, "format": {"json"}}, &ra); err != nil {
		return Refund{}, err
	}
	if err := apiConnect(ra.APIConnect); err != nil {
		return Refund{}, err
	}
	r := Refund{ID: refundID, CreatedAt: p.clk.Now().UTC()}
	switch strings.ToLower(strings.TrimSpace(ra.Status)) {
	case "refunded":
		r.Status = RefundSucceeded
	case "processing", "":
		r.Status = RefundPending
	case "cancelled":
		r.Status, r.FailureCode = RefundFailed, "provider_cancelled"
	default:
		r.Status = RefundPending
	}
	return r, nil
}

// --- notifications -------------------------------------------------------------------------------------------------

// sslVerifySign computes SSLCommerz's verify_sign over the fields listed in verify_key (§5.4.1, from the official
// library): every listed key PRESENT in the post with its posted value (the library skips a listed key the post does
// not carry; review 2026-12-03 — signing it as "key=" refused genuine IPNs), plus store_passwd = md5(store password),
// sorted by key, joined as key=value with "&" (values not URL-encoded), MD5 hex.
func sslVerifySign(form url.Values, storePasswd string) string {
	keys := map[string]string{}
	for _, k := range strings.Split(form.Get("verify_key"), ",") {
		if k = strings.TrimSpace(k); k != "" && k != "store_passwd" && form.Has(k) {
			keys[k] = form.Get(k)
		}
	}
	pw := md5.Sum([]byte(storePasswd)) //nolint:gosec // SSLCommerz's scheme
	keys["store_passwd"] = hex.EncodeToString(pw[:])
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	parts := make([]string, len(names))
	for i, k := range names {
		parts[i] = k + "=" + keys[k]
	}
	sum := md5.Sum([]byte(strings.Join(parts, "&"))) //nolint:gosec // SSLCommerz's scheme
	return hex.EncodeToString(sum[:])
}

// SSLCommerzIPNTranID reads the tran_id of an IPN body (routing only; nothing else in it is trusted).
func SSLCommerzIPNTranID(body []byte) string {
	q, err := url.ParseQuery(string(body))
	if err != nil {
		return ""
	}
	t := strings.TrimSpace(q.Get("tran_id"))
	if _, ok := ParseSSLCommerzTranID(t); !ok {
		return ""
	}
	return t
}

// ParseWebhook implements Provider for the IPN (a form POST, §5.4). The verify_sign is checked BEFORE anything is
// used (a missing or wrong signature, or another store's store_id → 401) — and even then the event is only a hint:
// Verified false, NextStep retrieve (the owner pulls Retrieve, D-057).
func (p *sslcommerzProvider) ParseWebhook(in WebhookInput) (Event, error) {
	form, err := url.ParseQuery(string(in.Body))
	if err != nil || len(in.Body) == 0 {
		return Event{}, apperr.BadRequest("invalid_payload", "sslcommerz: the IPN must be a form-encoded body")
	}
	sig := strings.ToLower(strings.TrimSpace(form.Get("verify_sign")))
	if sig == "" || strings.TrimSpace(form.Get("verify_key")) == "" {
		return Event{}, ErrInvalidSignature.WithMessage("sslcommerz: unsigned IPN")
	}
	if subtle.ConstantTimeCompare([]byte(sig), []byte(sslVerifySign(form, p.storePasswd))) != 1 {
		return Event{}, ErrInvalidSignature.WithMessage("sslcommerz: IPN signature mismatch")
	}
	if sid := strings.TrimSpace(form.Get("store_id")); sid != "" && sid != p.storeID {
		return Event{}, ErrInvalidSignature.WithMessage("sslcommerz: IPN for another store")
	}
	return sslcommerzHint(p.mode, form, p.clk.Now())
}

// sslcommerzHint turns IPN fields into an unverified hint for tran_id (the simulator reuses it).
func sslcommerzHint(mode string, form url.Values, now time.Time) (Event, error) {
	tranID := strings.TrimSpace(form.Get("tran_id"))
	if _, ok := ParseSSLCommerzTranID(tranID); !ok {
		return Event{}, apperr.BadRequest("invalid_payload", "sslcommerz: tran_id is missing or not an Owletly transaction")
	}
	st := strings.ToUpper(strings.TrimSpace(form.Get("status")))
	ev := Event{Type: EventPaymentFailed, ProviderType: "ipn." + truncateStr(strings.ToLower(st), 20), Provider: NameSSLCommerz, Mode: mode,
		Verified: false, NextStep: NextStepRetrieve, CreatedAt: now, AttemptID: tranID, PaymentID: tranID,
		Reference: truncateStr(form.Get("value_a"), 100), Status: StatusFailed}
	switch st {
	case "VALID", "VALIDATED":
		ev.Type, ev.Status = EventPaymentSucceeded, StatusCaptured
	case "CANCELLED":
		ev.FailureCode = "customer_cancelled"
	case "EXPIRED", "UNATTEMPTED":
		ev.Type, ev.Status = EventPaymentExpired, StatusExpired
	case "FAILED":
		ev.FailureCode = "declined"
	default:
		ev.Type, ev.Status = EventPaymentAuthorised, StatusRequiresAction
	}
	return ev, nil
}

// ListSettlements implements Provider: no settlement API (merchant panel "Accounting"; books reconciles the bank).
func (p *sslcommerzProvider) ListSettlements(context.Context, SettlementQuery) ([]Settlement, error) {
	return nil, notSupported(NameSSLCommerz, "settlement reports")
}

// CreateCustomer implements Provider (not supported: Flow B only).
func (p *sslcommerzProvider) CreateCustomer(context.Context, CustomerRequest) (Customer, error) {
	return Customer{}, notSupported(NameSSLCommerz, "customers")
}

// UpdateCustomer implements Provider (not supported).
func (p *sslcommerzProvider) UpdateCustomer(context.Context, UpdateCustomerRequest) (Customer, error) {
	return Customer{}, notSupported(NameSSLCommerz, "customers")
}

// CreateSubscriptionCheckout implements Provider (not supported: Owletly's subscriptions never use a merchant's store).
func (p *sslcommerzProvider) CreateSubscriptionCheckout(context.Context, SubscriptionCheckoutRequest) (Attempt, error) {
	return Attempt{}, notSupported(NameSSLCommerz, "subscriptions")
}

// RetrieveSubscription implements Provider (not supported).
func (p *sslcommerzProvider) RetrieveSubscription(context.Context, string) (Subscription, error) {
	return Subscription{}, notSupported(NameSSLCommerz, "subscriptions")
}

// CancelSubscription implements Provider (not supported).
func (p *sslcommerzProvider) CancelSubscription(context.Context, CancelSubscriptionRequest) (Subscription, error) {
	return Subscription{}, notSupported(NameSSLCommerz, "subscriptions")
}

// CustomerPortal implements Provider (not supported).
func (p *sslcommerzProvider) CustomerPortal(context.Context, PortalRequest) (PortalSession, error) {
	return PortalSession{}, notSupported(NameSSLCommerz, "customer portal")
}
