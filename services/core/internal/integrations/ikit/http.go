package ikit

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"syscall"
)

// The adapter kit's transport (compaction R2): every live adapter builds its calls with NewRequest and sends them with
// Do, then maps the answer to its kind's errors itself (the mapping is each provider's own, and the wire golden tests,
// integrations/wire_test.go, pin it).

// JSONType and FormType are the request bodies' content types.
const (
	JSONType = "application/json"
	FormType = "application/x-www-form-urlencoded"
)

// Request is one call of a live adapter. The body is JSON (JSON set), a form (Form set, even empty) or raw (Body);
// Content-Type follows the body (ContentType names a raw one), then Accept, then Header are set (canonical names).
type Request struct {
	Method, URL string
	JSON        any
	Form        url.Values
	Body        []byte
	ContentType string
	Accept      string
	Header      map[string]string
}

// NewRequest builds r; its error is the body's encoding or http.NewRequestWithContext's (a malformed URL, quoted with
// its secrets masked: SafeURLError).
func NewRequest(ctx context.Context, r Request) (*http.Request, error) {
	var body io.Reader
	ct := r.ContentType
	switch {
	case r.JSON != nil:
		b, err := json.Marshal(r.JSON)
		if err != nil {
			return nil, err
		}
		body, ct = bytes.NewReader(b), JSONType
	case r.Form != nil:
		body, ct = strings.NewReader(r.Form.Encode()), FormType
	case r.Body != nil:
		body = bytes.NewReader(r.Body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, r.URL, body)
	if err != nil {
		return nil, SafeURLError(err)
	}
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	if r.Accept != "" {
		req.Header.Set("Accept", r.Accept)
	}
	for k, v := range r.Header {
		req.Header.Set(k, v)
	}
	return req, nil
}

// BasicAuth is the Authorization value of HTTP Basic for user and password (what http.Request.SetBasicAuth sets).
func BasicAuth(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}

// Response is an answer as Do read it: at most the limit's bytes of the body, and the read's error when reading
// failed part way (Body holds what arrived).
type Response struct {
	Status  int
	Header  http.Header
	Body    []byte
	ReadErr error
}

// Do sends req through client (DefaultHTTPClient when nil) and reads at most limit bytes of the answer. Its error is
// the client's transport error, a *url.Error whose URL has its query and userinfo masked (SafeURLError); an adapter
// whose path is a secret, or whose error text reaches clients, drops the URL with RedactURL.
func Do(client *http.Client, req *http.Request, limit int64) (Response, error) {
	if client == nil {
		client = DefaultHTTPClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return Response{}, SafeURLError(err)
	}
	defer resp.Body.Close()
	b, rerr := io.ReadAll(io.LimitReader(resp.Body, limit))
	return Response{Status: resp.StatusCode, Header: resp.Header, Body: b, ReadErr: rerr}, nil
}

// Unreadable is why a 2xx answer that must carry a body cannot be read as one: its body did not arrive whole (ReadErr,
// a connection dropped part way) or is empty. The provider may have acted on the call, so its caller reads it as an
// outcome it does not know (a wallet's sent outage, a courier's outage), never as a success or a refusal. nil when the
// body arrived.
func (r Response) Unreadable() error {
	switch {
	case r.ReadErr != nil:
		return fmt.Errorf("the answer was cut off: %w", r.ReadErr)
	case len(r.Body) == 0:
		return errors.New("the answer was empty")
	}
	return nil
}

// NotSent reports whether a transport error came before the request could reach the provider: the name did not
// resolve, the connection could not be made (refused, or a dial timeout) or the TLS handshake failed. Anything else
// (a timeout, a reset or EOF while waiting for the answer, a cancelled context) may have come after the provider
// received the request. A caller whose call is not idempotent sends again only what NotSent says never left.
func NotSent(err error) bool {
	var dns *net.DNSError
	var op *net.OpError
	var cert *tls.CertificateVerificationError
	var unknownCA x509.UnknownAuthorityError
	var hostname x509.HostnameError
	return errors.As(err, &dns) || errors.Is(err, syscall.ECONNREFUSED) || (errors.As(err, &op) && op.Op == "dial") ||
		errors.As(err, &cert) || errors.As(err, &unknownCA) || errors.As(err, &hostname)
}

// SafeURLError masks the secrets of the URL a *url.Error quotes (building or sending a request fails with one, and its
// text names the URL): Daraz signs every call with access_token and sign in the query, Alpha SMS takes api_key there
// and SNS a subscription Token. A transport error's URL takes SafeURL's form. A URL that does not parse keeps only its
// scheme, and the parser's detail goes too: url.Parse quotes its input without the fragment, so a password with an
// unescaped '#' leaves no '@' to find, and the detail quotes the authority it choked on (`invalid port ":pa" after
// host` is the start of a password with an unescaped '/'). Any other error is returned as it is.
func SafeURLError(err error) error {
	ue, ok := err.(*url.Error)
	if !ok {
		return err
	}
	if ue.Op == "parse" {
		safe := "REDACTED"
		if m := urlScheme.FindStringIndex(ue.URL); m != nil {
			safe = ue.URL[:m[1]] + safe
		}
		return &url.Error{Op: ue.Op, URL: safe, Err: errMalformedURL}
	}
	if safe := SafeURL(ue.URL); safe != ue.URL {
		cause := ue.Err
		if strings.HasPrefix(safe, "REDACTED@") {
			// no "://" before the userinfo: what parsed as the scheme is the user name, and the transport's detail quotes
			// it (`unsupported protocol scheme "owletly"`); such a URL is never sent, so no cause is lost
			cause = errNoAuthority
		}
		return &url.Error{Op: ue.Op, URL: safe, Err: cause}
	}
	return err
}

var (
	errMalformedURL = errors.New("malformed URL (percent-encode any '/', '?', '#' or '@' in its user name or password)")
	errNoAuthority  = errors.New(`malformed URL (no "//" after the scheme)`)
)

// SafeURL is raw with its userinfo, every query value and the fragment replaced by REDACTED; the scheme, the host,
// the path and the query's keys stay, so an error still says which call failed (a URL whose path is the secret, a chat
// webhook's, is dropped with RedactURL instead). The userinfo runs to the last '@' after the scheme wherever it sits,
// not to the authority's end as url.Parse reads it, so a password with an unescaped '/', '?', '#' or '@' cannot escape
// the mask; with no "://" before that '@' (a base URL missing its "//") it runs from the start. An '@' in a path or
// query costs the error the text before it, never a secret.
// urlScheme is a scheme and its "://" at the start of a URL (RFC 3986 §3.1).
var urlScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)

func SafeURL(raw string) string {
	const redacted = "REDACTED"
	if at := strings.LastIndexByte(raw, '@'); at >= 0 {
		// the mask starts after the scheme's "://" only when that "://" follows a scheme at the very start; otherwise
		// ("user:pass@host/x", which http.NewRequest accepts, or a password that itself holds "://") all of it may be
		// userinfo (third review)
		start := 0
		if m := urlScheme.FindStringIndex(raw[:at]); m != nil {
			start = m[1]
		}
		raw = raw[:start] + redacted + raw[at:]
	}
	s, frag, hasFrag := strings.Cut(raw, "#")
	s, query, hasQuery := strings.Cut(s, "?")
	if hasQuery {
		pairs := strings.Split(query, "&")
		for i, p := range pairs {
			if k, _, ok := strings.Cut(p, "="); ok {
				pairs[i] = k + "=" + redacted
			} else if p != "" {
				pairs[i] = redacted
			}
		}
		s += "?" + strings.Join(pairs, "&")
	}
	if hasFrag {
		s += "#"
		if frag != "" {
			s += redacted
		}
	}
	return s
}

// RedactURL drops the URL from a transport error (it may carry an appsecret_proof, a token or a signed query).
func RedactURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s request failed: %w", ue.Op, ue.Err)
	}
	return err
}

// Outage maps the statuses every kind treats alike: 5xx and 429 are a retryable outage of provider (ErrUnavailable),
// 401 and 403 rejected credentials (integration_not_configured, named notConfigured); nil for any other status.
func Outage(provider, notConfigured string, status int) error {
	switch {
	case status >= 500 || status == http.StatusTooManyRequests:
		return Unavailable(provider, fmt.Errorf("HTTP %d", status))
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return NotConfigured(notConfigured, fmt.Sprintf("credentials rejected (HTTP %d)", status))
	}
	return nil
}
