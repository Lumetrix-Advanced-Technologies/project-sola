// Owned by module shield. Consumers must not edit; request changes from the owner.

package wallet

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// call performs a JSON request (5xx / transport → ikit.ErrUnavailable; 401/403 → integration_not_configured). An outage
// after the request may have reached the provider is also marked sent (maybeSent): a caller whose call is not
// idempotent (a refund) must not simply send it again (BUG-1002).
func call(ctx context.Context, client *http.Client, provider, method, url string, hdr map[string]string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if client == nil {
		client = ikit.DefaultHTTPClient()
	}
	if err := ctx.Err(); err != nil { // given up before it was sent: nothing reached the provider
		return ikit.Unavailable(provider, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		if notSent(err) {
			return ikit.Unavailable(provider, err)
		}
		return sentErr{ikit.Unavailable(provider, err)}
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode >= 500: // the provider got it and may have acted on it before failing
		return sentErr{ikit.Unavailable(provider, fmt.Errorf("HTTP %d", resp.StatusCode))}
	case resp.StatusCode == http.StatusTooManyRequests: // throttled: refused before it was processed (RFC 6585)
		return ikit.Unavailable(provider, fmt.Errorf("HTTP %d", resp.StatusCode))
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ikit.NotConfigured(provider, fmt.Sprintf("credentials rejected (HTTP %d)", resp.StatusCode))
	case resp.StatusCode == http.StatusNotFound:
		return apperr.NotFound(provider+" payment", nil)
	case resp.StatusCode >= 400:
		return apperr.Unprocessable("wallet_rejected", fmt.Sprintf("%s rejected the request (HTTP %d)", provider, resp.StatusCode))
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil { // a 2xx we cannot read: it may say the call was executed
		return sentErr{ikit.Unavailable(provider, fmt.Errorf("unexpected response: %w", err))}
	}
	return nil
}

// sentErr marks an outage (ikit.ErrUnavailable, still matched by errors.Is) that came after the request may have
// reached the provider: a timeout or a connection dropped while waiting for the answer, a 5xx, or an answer that
// cannot be read. The provider may have executed it (BUG-1002).
type sentErr struct{ error }

func (e sentErr) Unwrap() error { return e.error }

// maybeSent reports whether a failed call may have reached the provider (call marked it sentErr).
func maybeSent(err error) bool {
	var s sentErr
	return errors.As(err, &s)
}

// notSent reports whether a transport error came before the request could reach the provider: the name did not
// resolve, the connection could not be made (refused, or a dial timeout) or the TLS handshake failed. Anything else
// (a timeout, a reset or EOF while waiting for the answer, a cancelled context) may have come after the provider
// received the request.
func notSent(err error) bool {
	var dns *net.DNSError
	var op *net.OpError
	var cert *tls.CertificateVerificationError
	var unknownCA x509.UnknownAuthorityError
	var hostname x509.HostnameError
	return errors.As(err, &dns) || errors.Is(err, syscall.ECONNREFUSED) || (errors.As(err, &op) && op.Op == "dial") ||
		errors.As(err, &cert) || errors.As(err, &unknownCA) || errors.As(err, &hostname)
}

// amountString renders minor units as the wallet's decimal string ("120.00").
func amountString(minor int64) string { return strconv.FormatFloat(float64(minor)/100, 'f', 2, 64) }

// parseMinor parses a decimal taka amount (string or number) into minor units.
func parseMinor(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x*100 + 0.5)
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
			return int64(f*100 + 0.5)
		}
	}
	return 0
}

func baseURL(cfgBase, cred, def string) string {
	if b := strings.TrimSpace(cred); b != "" {
		return strings.TrimRight(b, "/")
	}
	if cfgBase != "" {
		return strings.TrimRight(cfgBase, "/")
	}
	return def
}
