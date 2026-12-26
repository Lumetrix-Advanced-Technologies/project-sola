package ikit

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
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

// NewRequest builds r; its error is the body's encoding or http.NewRequestWithContext's (a malformed URL).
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
		return nil, err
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
// the client's transport error as the client returned it: a *url.Error, whose text names the URL (adapters whose URLs
// carry a secret pass it through RedactURL).
func Do(client *http.Client, req *http.Request, limit int64) (Response, error) {
	if client == nil {
		client = DefaultHTTPClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	b, rerr := io.ReadAll(io.LimitReader(resp.Body, limit))
	return Response{Status: resp.StatusCode, Header: resp.Header, Body: b, ReadErr: rerr}, nil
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
