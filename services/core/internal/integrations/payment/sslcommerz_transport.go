package payment

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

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
	r := ikit.Request{Method: method, URL: p.endpoint(path), Accept: ikit.JSONType}
	if method == http.MethodGet {
		r.URL += "?" + q.Encode()
	} else {
		r.Form = q
	}
	req, err := ikit.NewRequest(ctx, r)
	if err != nil {
		return ikit.Unavailable("sslcommerz", errors.New("cannot build the request"))
	}
	resp, err := ikit.Do(p.http, req, 1<<20)
	if err != nil {
		return ikit.Unavailable("sslcommerz", redactTransport(err))
	}
	switch {
	case resp.Status == http.StatusTooManyRequests || resp.Status >= 500:
		return ikit.Unavailable("sslcommerz", fmt.Errorf("HTTP %d", resp.Status))
	case resp.Status == http.StatusUnauthorized || resp.Status == http.StatusForbidden:
		return ikit.NotConfigured("payment.sslcommerz", fmt.Sprintf("credentials or IP rejected (HTTP %d)", resp.Status))
	case resp.Status != http.StatusOK:
		return ErrRejected.WithMessage("sslcommerz: HTTP %d", resp.Status)
	}
	if err := resp.Unreadable(); err != nil {
		return answerLost{ikit.Unavailable("sslcommerz", err)}
	}
	if err := json.Unmarshal(resp.Body, out); err != nil {
		return ikit.Unavailable("sslcommerz", errors.New("unexpected response (not JSON)"))
	}
	return nil
}

// answerLost is the outage of a 2xx whose answer did not arrive whole (ikit.Response.Unreadable: cut off, even when
// what arrived decodes, or empty): SSLCommerz may have acted on the call. A read is retried; a refund is
// RefundOutcomeUnknown (BUG-1567).
type answerLost struct{ error }

func (e answerLost) Unwrap() error { return e.error }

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
