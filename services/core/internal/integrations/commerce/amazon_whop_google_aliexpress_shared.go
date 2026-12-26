package commerce

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Helpers shared by the live adapters in amazon*.go, whop*.go, google*.go and aliexpress*.go (ADR-0025 §3).
// Every identifier here carries the lv ("live") prefix so it never collides with another adapter's helpers in
// this package. Nothing here logs: request URLs can carry tokens (AliExpress signs access_token into the query),
// so errors name the platform and the HTTP status only.

// lvMaxBody caps what an adapter reads from one response (a platform answering with more is broken or hostile).
const lvMaxBody = 8 << 20

// lvHTTP is an adapter's outbound HTTP client.
type lvHTTP struct {
	platform string
	client   *http.Client
	clk      clock.Clock
}

func newLVHTTP(platform string, cfg ikit.Config) lvHTTP {
	h := lvHTTP{platform: platform, client: cfg.HTTP, clk: cfg.Clock}
	if h.client == nil {
		h.client = ikit.DefaultHTTPClient()
	}
	if h.clk == nil {
		h.clk = clock.Real{}
	}
	return h
}

func (h lvHTTP) now() time.Time { return h.clk.Now().UTC() }

// lvRequest is one outbound call.
type lvRequest struct {
	Method      string
	URL         string
	Header      http.Header
	Body        []byte
	ContentType string
}

// lvResponse is a read response.
type lvResponse struct {
	Status int
	Header http.Header
	Body   []byte
}

// jsonBody makes body, as JSON, the request's body (none when body is nil).
func (in *lvRequest) jsonBody(body any) error {
	if body == nil {
		return nil
	}
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	in.Body, in.ContentType = b, "application/json"
	return nil
}

// doJSON sends in with body as its JSON and decodes a 2xx answer into out (nothing when out is nil or the answer
// empty); any other status is refused's error.
func (h lvHTTP) doJSON(ctx context.Context, in lvRequest, body, out any, refused func(lvResponse) error) error {
	if err := in.jsonBody(body); err != nil {
		return err
	}
	r, err := h.do(ctx, in)
	if err != nil {
		return err
	}
	if r.Status < 200 || r.Status > 299 {
		return refused(r)
	}
	if out == nil || len(r.Body) == 0 {
		return nil
	}
	return lvDecode(h.platform, r.Body, out)
}

// do sends the request. A transport failure is a retryable outage whose message never contains the URL.
func (h lvHTTP) do(ctx context.Context, in lvRequest) (lvResponse, error) {
	var body io.Reader
	if in.Body != nil {
		body = bytes.NewReader(in.Body)
	}
	req, err := http.NewRequestWithContext(ctx, in.Method, in.URL, body)
	if err != nil {
		return lvResponse{}, fmt.Errorf("%s: building the request failed", h.platform)
	}
	for k, vs := range in.Header {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	if in.ContentType != "" {
		req.Header.Set("Content-Type", in.ContentType)
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "application/json")
	}
	resp, err := h.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return lvResponse{}, ctx.Err()
		}
		return lvResponse{}, ikit.Unavailable(h.platform, errors.New("request failed"))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, lvMaxBody+1))
	if err != nil {
		return lvResponse{}, ikit.Unavailable(h.platform, errors.New("reading the response failed"))
	}
	if len(b) > lvMaxBody {
		return lvResponse{}, apperr.Unprocessable("channel_bad_response", h.platform+" answered with an oversized body")
	}
	return lvResponse{Status: resp.StatusCode, Header: resp.Header, Body: b}, nil
}

// lvStatusError maps a non-2xx response to the commerce error contract (provider.go): 429 (and 503 with
// Retry-After) → *RateLimitError, 401 → ErrUnauthorized, 403 → a permission error the owner fixes, 404 →
// ErrNotFound, 5xx → retryable outage, other 4xx → apperr 4xx with the platform's (sanitised) message.
// fallback is the wait when the platform sends no Retry-After (≤ 0 = 2 s).
func lvStatusError(platform string, r lvResponse, now time.Time, fallback time.Duration, msg string) error {
	if r.Status >= 200 && r.Status < 300 {
		return nil
	}
	if r.Status == http.StatusTooManyRequests || (r.Status == http.StatusServiceUnavailable && r.Header.Get("Retry-After") != "") {
		d := ParseRetryAfter(r.Header.Get("Retry-After"), now)
		if d <= 0 {
			d = fallback
		}
		if d <= 0 {
			d = 2 * time.Second
		}
		return &RateLimitError{Platform: platform, RetryAfter: min(d, MaxRetryAfter)}
	}
	switch {
	case r.Status == http.StatusUnauthorized:
		return ErrUnauthorized
	case r.Status == http.StatusForbidden:
		return apperr.Unprocessable("channel_forbidden", platform+" refused the operation (a missing permission or role)"+lvSuffix(msg))
	case r.Status == http.StatusNotFound:
		return ErrNotFound
	case r.Status >= 500:
		return ikit.Unavailable(platform, fmt.Errorf("HTTP %d", r.Status))
	}
	return apperr.Unprocessable("channel_rejected", platform+" rejected the request (HTTP "+fmt.Sprint(r.Status)+")"+lvSuffix(msg))
}

func lvSuffix(msg string) string {
	if msg = lvClean(msg, 200); msg == "" {
		return ""
	}
	return ": " + msg
}

// lvClean trims s to n bytes on a rune boundary and drops control characters (platform messages end up in
// owner-facing errors and run records).
func lvClean(s string, n int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

// lvDecode parses a JSON body into v (a malformed body is the platform's fault, never retried blindly).
func lvDecode(platform string, body []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return apperr.Unprocessable("channel_bad_response", platform+" answered with an unreadable body")
	}
	return nil
}

// lvNotConfigured is the error of a live adapter built without the credentials it needs (live use refuses).
func lvNotConfigured(platform, detail string) error {
	return ikit.NotConfigured(lvKind+"."+platform, detail)
}

// lvKind is the integration kind's name in error messages (mirrors integrations.KindCommerce).
const lvKind = "commerce"

// --- money --------------------------------------------------------------------------------------------------------

var lvDecimalRe = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)

// lvMinor converts a decimal string ("12.34", "-0.5", "1e2") to minor units of currency, rounding half to even
// when the platform sends more digits than the currency has (Amazon fee lines carry up to 4). "" is 0.
func lvMinor(dec, currency string) (int64, error) {
	s := strings.TrimSpace(dec)
	if s == "" {
		return 0, nil
	}
	if !lvDecimalRe.MatchString(s) {
		return 0, fmt.Errorf("invalid amount %q", lvClean(s, 40))
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return 0, fmt.Errorf("invalid amount %q", lvClean(s, 40))
	}
	v, ok := money.RatMinor(r, currency)
	if !ok {
		return 0, money.ErrOverflow
	}
	return v, nil
}

// lvWhole parses a count a platform may send as 100, "100" or 100.0 (rounded half to even; false when unreadable).
func lvWhole(s string) (int64, bool) {
	v, err := lvMinor(s, "JPY") // JPY has no minor digits: the value itself, rounded
	return v, err == nil && strings.TrimSpace(s) != ""
}

// lvAmount is lvMinor as a money.Amount.
func lvAmount(dec, currency string) (money.Amount, error) {
	v, err := lvMinor(dec, currency)
	if err != nil {
		return money.Amount{}, err
	}
	return money.New(v, currency), nil
}

// lvDecimal renders minor units as a plain decimal string for a platform ("12.34", "-0.05", JPY "1200").
func lvDecimal(minor int64, currency string) string {
	exp := money.Exponent(currency)
	neg := minor < 0
	u := uint64(minor)
	if neg {
		u = uint64(-minor)
	}
	digits := fmt.Sprint(u)
	if exp > 0 {
		for len(digits) <= exp {
			digits = "0" + digits
		}
		digits = digits[:len(digits)-exp] + "." + digits[len(digits)-exp:]
	}
	if neg {
		return "-" + digits
	}
	return digits
}

// lvSplitLine turns a line total into a whole unit price and the discount that makes unit × qty − discount equal
// the total exactly (platforms report line totals that do not always divide by the quantity).
func lvSplitLine(total, qty int64) (unit, discount int64) {
	if qty <= 0 {
		return total, 0
	}
	if total <= 0 {
		return 0, 0
	}
	unit = (total + qty - 1) / qty
	return unit, unit*qty - total
}

// lvAbs is |v|.
func lvAbs(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// --- cursors, times, text -----------------------------------------------------------------------------------------

// lvEncodeCursor packs adapter state into an opaque cursor (base64url JSON).
func lvEncodeCursor(v any) Cursor {
	b, _ := json.Marshal(v)
	return Cursor(base64.RawURLEncoding.EncodeToString(b))
}

// lvDecodeCursor unpacks a cursor written by lvEncodeCursor ("" leaves v untouched). A cursor that does not
// decode is refused (connect then restarts the stream from its default window).
func lvDecodeCursor(c Cursor, v any) error {
	if strings.TrimSpace(string(c)) == "" {
		return nil
	}
	b, err := base64.RawURLEncoding.DecodeString(string(c))
	if err != nil || json.Unmarshal(b, v) != nil {
		return apperr.BadRequest("invalid_cursor", "the sync cursor is not one this channel wrote")
	}
	return nil
}

var lvTimeLayouts = []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05.000Z0700",
	"2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"}

// lvTime parses the timestamp shapes platforms send (zero time when absent or unreadable).
func lvTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, l := range lvTimeLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// lvTimePtr is lvTime as a pointer (nil for zero).
func lvTimePtr(s string) *time.Time {
	t := lvTime(s)
	if t.IsZero() {
		return nil
	}
	return &t
}

var lvTagRe = regexp.MustCompile(`(?s)<[^>]*>`)

// lvStripHTML turns a platform's HTML description into plain text of at most n bytes.
func lvStripHTML(s string, n int) string {
	s = lvTagRe.ReplaceAllString(s, " ")
	s = strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'").Replace(s)
	return lvClean(s, n)
}

// lvKeepGrant carries what a token refresh does not return (account, shop, platform extras) from the old grant.
func lvKeepGrant(old, fresh Grant) Grant {
	if fresh.AccountID == "" {
		fresh.AccountID = old.AccountID
	}
	if fresh.AccountName == "" {
		fresh.AccountName = old.AccountName
	}
	if fresh.ShopDomain == "" {
		fresh.ShopDomain = old.ShopDomain
	}
	if len(fresh.Scopes) == 0 {
		fresh.Scopes = old.Scopes
	}
	if len(old.Extra) > 0 {
		merged := make(map[string]string, len(old.Extra)+len(fresh.Extra))
		for k, v := range old.Extra {
			merged[k] = v
		}
		for k, v := range fresh.Extra {
			merged[k] = v
		}
		fresh.Extra = merged
	}
	return fresh
}

// lvRateWait is the wait a token bucket of rate requests per second implies (x-amzn-RateLimit-Limit).
func lvRateWait(rate float64) time.Duration {
	if rate <= 0 || math.IsNaN(rate) || math.IsInf(rate, 0) {
		return 0
	}
	return min(time.Duration(math.Ceil(1/rate))*time.Second, MaxRetryAfter)
}

// lvLimit clamps a requested page size into [1, max] (def when ≤ 0).
func lvLimit(n, def, max int) int {
	if n <= 0 {
		n = def
	}
	if n > max {
		n = max
	}
	if n < 1 {
		n = 1
	}
	return n
}
