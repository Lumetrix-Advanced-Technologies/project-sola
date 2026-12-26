package commerce

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Shared helpers of the live adapters (shopify.go, woocommerce.go, daraz.go). They sit in a shopify* file only
// because each adapter engineer owns their platform's file prefix; every live adapter in this package uses them.
// Nothing here logs or returns a credential.

// liveMaxBody caps what a live adapter reads from a platform response.
const liveMaxBody = 8 << 20

// liveClock returns now from the config clock (tests pin it).
func liveClock(cfg Config) func() time.Time {
	if cfg.Clock != nil {
		c := cfg.Clock
		return func() time.Time { return c.Now().UTC() }
	}
	return func() time.Time { return time.Now().UTC() }
}

// liveHTTP returns the client for a platform's fixed API host (not for merchant-supplied URLs: those use
// SafeHTTPClient).
func liveHTTP(cfg Config) *http.Client {
	if cfg.HTTP != nil {
		return cfg.HTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}

// --- money ------------------------------------------------------------------------------------------------------

// decimalMinor parses a platform decimal ("1299.50", "1,299.5", "12", "-3.10", "1099.0000") into minor units of
// currency. Digits beyond the currency's exponent are rounded half to even (WooCommerce may store 4 decimals). An
// empty string is zero. Never a float.
func decimalMinor(s, currency string) (money.Amount, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", ""))
	cur := strings.ToUpper(strings.TrimSpace(currency))
	if s == "" || s == "null" {
		return money.New(0, cur), nil
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return money.Amount{}, fmt.Errorf("invalid amount %q", truncate(s, 40))
	}
	n, ok := money.RatMinor(r, cur)
	if !ok {
		return money.Amount{}, fmt.Errorf("amount %q out of range", truncate(s, 40))
	}
	return money.New(n, cur), nil
}

// mustMinor is decimalMinor for display-only fields: an unparsable amount becomes zero.
func mustMinor(s, currency string) money.Amount {
	a, err := decimalMinor(s, currency)
	if err != nil {
		return money.New(0, currency)
	}
	return a
}

// minorDecimal formats minor units as a plain decimal string ("1299.50"; "-3.10"; "1200" for zero-exponent
// currencies), the format every platform accepts for prices.
func minorDecimal(a money.Amount) string { return lvDecimal(a.Minor, a.Currency) }

// flexString decodes a JSON string, number, boolean or null into a string (Daraz returns "price": 32 in one API and
// "price": "106.00" in another; WooCommerce ids are numbers, ours are strings).
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		*f = ""
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	if b[0] == '{' || b[0] == '[' {
		*f = ""
		return nil
	}
	*f = flexString(string(b))
	return nil
}

func (f flexString) String() string { return strings.TrimSpace(string(f)) }

// --- order hygiene ----------------------------------------------------------------------------------------------

// balanceOrder makes a channel order add up the way ExternalOrder.Validate checks it: when lines − discount +
// shipping (+ tax) differ from the channel's total, a shortfall becomes order discount (shipping discounts, platform
// vouchers the channel does not allocate to lines) and an excess becomes shipping (fee lines, tips, surcharges the
// buyer paid). The channel's total stays authoritative; nothing is invented.
func balanceOrder(o *ExternalOrder) {
	if o.Total.Minor <= 0 {
		return
	}
	sum := int64(0)
	for _, l := range o.Lines {
		sum += l.UnitPrice.Minor*l.Quantity - l.Discount.Minor
	}
	excl := sum - o.Discount.Minor + o.Shipping.Minor + o.Tax.Minor
	incl := sum - o.Discount.Minor + o.Shipping.Minor
	if excl == o.Total.Minor || incl == o.Total.Minor {
		return
	}
	want := excl
	if o.Tax.Minor > 0 && abs64(incl-o.Total.Minor) < abs64(excl-o.Total.Minor) {
		want = incl // tax-inclusive prices
	}
	diff := o.Total.Minor - want
	if diff < 0 {
		o.Discount = money.New(o.Discount.Minor-diff, o.Currency)
	} else {
		o.Shipping = money.New(o.Shipping.Minor+diff, o.Currency)
	}
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// skipHistory reports an order that was already closed before the connection's first scan began: that history
// moved stock and money outside owletly and is never imported (re-reading it at a scan boundary included). An order
// that closes after the connection started flows normally.
func (s scanCursor) skipHistory(o ExternalOrder) bool {
	if !Closed(o.Status) || s.ClosedBefore.IsZero() {
		return false
	}
	at := o.UpdatedAt
	if at.IsZero() {
		at = o.PlacedAt
	}
	return at.Before(s.ClosedBefore)
}

// --- sync cursor ------------------------------------------------------------------------------------------------

// Live order and payout scans page through objects modified at or after Since in a STABLE order (id / creation
// date), so an object modified during the scan never shifts an unread one off a page. When a scan ends, the next
// one starts from min(MaxSeen, ScanStart − overlap): MaxSeen is in the platform's clock (anything modified during
// the scan is at or after it, whatever the clock skew) and the overlap covers search-index lag. Re-reading the
// boundary objects is harmless (connect imports idempotently).
type scanCursor struct {
	V         int       `json:"v"`
	Since     time.Time `json:"since"`
	ScanStart time.Time `json:"scan_start"`
	MaxSeen   time.Time `json:"max_seen,omitempty"`
	Page      string    `json:"page,omitempty"`    // platform page token: GraphQL cursor, page number or offset
	Initial   bool      `json:"initial,omitempty"` // first scan of the connection (payouts before it are skipped)
	Hold      time.Time `json:"hold,omitempty"`    // oldest unsettled object seen (payouts): the next scan starts there
	// ClosedBefore is when the connection's first scan began: orders already closed before it are history.
	ClosedBefore time.Time `json:"closed_before,omitempty"`
	// QuerySince is the lower bound a multi-page scan queries with when it differs from Since (the payout recheck
	// window), kept so every page of one scan runs the same query.
	QuerySince time.Time `json:"query_since,omitempty"`
}

const (
	scanCursorVersion = 1
	scanOverlap       = 10 * time.Minute
	// initialOrderLookback bounds the first backfill (open orders of the last 30 days).
	initialOrderLookback = 30 * 24 * time.Hour
)

// openScan decodes a cursor; an empty or foreign cursor (e.g. a simulator cursor) starts a first backfill.
func openScan(c Cursor, now time.Time, lookback time.Duration) scanCursor {
	var s scanCursor
	if c != "" {
		if b, err := base64.RawURLEncoding.DecodeString(string(c)); err == nil && json.Unmarshal(b, &s) == nil &&
			s.V == scanCursorVersion && !s.Since.IsZero() {
			if s.ScanStart.IsZero() {
				s.ScanStart = now
			}
			return s
		}
	}
	return scanCursor{V: scanCursorVersion, Since: now.Add(-lookback).UTC().Truncate(time.Second), ScanStart: now, Initial: true,
		ClosedBefore: now.UTC()}
}

func (s scanCursor) encode() Cursor {
	b, _ := json.Marshal(s)
	return Cursor(base64.RawURLEncoding.EncodeToString(b))
}

// see records an object's modification time.
func (s *scanCursor) see(t time.Time) {
	if !t.IsZero() && t.After(s.MaxSeen) {
		s.MaxSeen = t.UTC()
	}
}

// hold keeps the next scan from moving past an object that is not settled yet (a scheduled payout).
func (s *scanCursor) hold(t time.Time) {
	if !t.IsZero() && (s.Hold.IsZero() || t.Before(s.Hold)) {
		s.Hold = t.UTC()
	}
}

// more continues the current scan at the next page.
func (s scanCursor) more(page string) Cursor {
	s.Page = page
	return s.encode()
}

// done ends the scan: the next poll starts a new one.
func (s scanCursor) done(now time.Time) Cursor {
	next := s.Since
	if !s.MaxSeen.IsZero() {
		cand := s.MaxSeen
		if lim := s.ScanStart.Add(-scanOverlap); lim.Before(cand) {
			cand = lim
		}
		if cand.After(next) {
			next = cand
		}
	}
	if !s.Hold.IsZero() && s.Hold.Before(next) {
		next = s.Hold
	}
	return scanCursor{V: scanCursorVersion, Since: next.UTC(), ScanStart: now, ClosedBefore: s.ClosedBefore}.encode()
}

// --- HTTP -------------------------------------------------------------------------------------------------------

// liveResponse is a read platform response.
type liveResponse struct {
	Status int
	Header http.Header
	Body   []byte
}

// liveDo sends req and reads the response. Transport failures and 5xx become ikit.Unavailable (retryable), 429 (and
// 503 with Retry-After) a *RateLimitError; every other status is returned for the adapter to classify. Error
// messages never contain the request (its URL may carry a signed query).
func liveDo(client *http.Client, req *http.Request, platform string, now time.Time) (liveResponse, error) {
	resp, err := ikit.Do(client, req, liveMaxBody)
	if err != nil {
		// never the *url.Error itself: its text carries the full request URL, and Daraz signs every call with
		// access_token=… in the query (2026-12-05 review: a cancelled Daraz call wrote the seller's token into
		// platform.jobs.last_error and the logs)
		if cerr := req.Context().Err(); cerr != nil {
			return liveResponse{}, cerr
		}
		if errors.Is(err, context.Canceled) {
			return liveResponse{}, context.Canceled
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return liveResponse{}, context.DeadlineExceeded
		}
		return liveResponse{}, ikit.Unavailable(platform, errors.New("request failed"))
	}
	if resp.ReadErr != nil {
		return liveResponse{}, ikit.Unavailable(platform, errors.New("response unreadable"))
	}
	if rl := rateLimited(platform, resp.Status, resp.Header, now); rl != nil {
		return liveResponse{}, rl
	}
	if resp.Status >= 500 {
		return liveResponse{}, ikit.Unavailable(platform, fmt.Errorf("HTTP %d", resp.Status))
	}
	return liveResponse{Status: resp.Status, Header: resp.Header, Body: resp.Body}, nil
}

// liveSend builds r and sends it through liveDo (a request that cannot be built is a bug: an internal error). The
// build error is dropped, not wrapped: on a malformed URL it is a *url.Error naming the URL, and Daraz's carries
// access_token and sign in the query (TestDarazMalformedBaseDoesNotLeakToken). A JSON body that cannot be encoded
// keeps its cause (json's error names a Go type, never a value).
func liveSend(ctx context.Context, client *http.Client, platform string, now time.Time, r ikit.Request) (liveResponse, error) {
	req, err := ikit.NewRequest(ctx, r)
	if err != nil {
		if _, jerr := json.Marshal(r.JSON); r.JSON != nil && jerr != nil {
			return liveResponse{}, apperr.Internal(fmt.Errorf("%s: encode request: %w", platform, jerr))
		}
		return liveResponse{}, apperr.Internal(fmt.Errorf("%s: build request", platform))
	}
	return liveDo(client, req, platform, now)
}

// platformMessage shortens a platform error message for an apperr (never echo whole bodies).
func platformMessage(s string) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		n := 200
		for n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		s = s[:n]
	}
	return s
}

// newIdempotencyKey is a random UUIDv4 (Shopify @idempotent keys).
func newIdempotencyKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// unprocessable is a merchant-fixable platform refusal.
func unprocessable(code, msg string) error { return apperr.Unprocessable(code, platformMessage(msg)) }
