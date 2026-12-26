// Owned by module shield. Consumers must not edit; request changes from the owner.

package wallet

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"syscall"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// call performs a JSON request (5xx / transport → ikit.ErrUnavailable; 401/403 → integration_not_configured). An outage
// after the request may have reached the provider is also marked sent (maybeSent), and so is a 2xx whose answer
// cannot be read: a caller whose call is not idempotent (a refund) must not simply send it again (BUG-1002).
func call(ctx context.Context, client *http.Client, provider, method, url string, hdr map[string]string, in, out any) error {
	resp, err := send(ctx, client, provider, ikit.Request{Method: method, URL: url, JSON: in, Accept: ikit.JSONType, Header: hdr})
	if err != nil {
		return err
	}
	switch {
	case resp.Status >= 500: // the provider got it and may have acted on it before failing
		return sentErr{ikit.Unavailable(provider, fmt.Errorf("HTTP %d", resp.Status))}
	case resp.Status == http.StatusNotFound:
		return apperr.NotFound(provider+" payment", nil)
	}
	if err := ikit.Outage(provider, provider, resp.Status); err != nil { // 429: throttled, refused before it was processed (RFC 6585)
		return err
	}
	if resp.Status >= 400 {
		return apperr.Unprocessable("wallet_rejected", fmt.Sprintf("%s rejected the request (HTTP %d)", provider, resp.Status))
	}
	if out == nil {
		return nil
	}
	// a 2xx we cannot read (cut off, empty, not JSON) may say the call was executed: never a zero answer, which a
	// refund reads as failed and a verify as a failed payment (compaction F5)
	if err := resp.Unreadable(); err != nil {
		return sentErr{ikit.Unavailable(provider, err)}
	}
	if err := json.Unmarshal(resp.Body, out); err != nil {
		return sentErr{ikit.Unavailable(provider, fmt.Errorf("unexpected response: %w", err))}
	}
	return nil
}

// send sends one call and reads its answer (1 MiB). A transport error before the request left is a plain outage, one
// after it may have reached the provider is marked sent (sentErr).
func send(ctx context.Context, client *http.Client, provider string, r ikit.Request) (ikit.Response, error) {
	req, err := ikit.NewRequest(ctx, r)
	if err != nil {
		return ikit.Response{}, err
	}
	if err := ctx.Err(); err != nil { // given up before it was sent: nothing reached the provider
		return ikit.Response{}, ikit.Unavailable(provider, err)
	}
	resp, err := ikit.Do(client, req, 1<<20)
	if err != nil {
		if notSent(err) {
			return ikit.Response{}, ikit.Unavailable(provider, err)
		}
		return ikit.Response{}, sentErr{ikit.Unavailable(provider, err)}
	}
	return resp, nil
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
