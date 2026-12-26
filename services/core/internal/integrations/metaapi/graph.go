package metaapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
)

// DefaultBase is the Graph API host.
const DefaultBase = "https://graph.facebook.com"

// Proof is a call's appsecret_proof: hex HMAC-SHA256(app secret, access token).
func Proof(secret, token string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(token))
	return hex.EncodeToString(m.Sum(nil))
}

// Endpoint resolves an adapter's Graph API base and version: override (Config.BaseURL: a sandbox, tests) wins over the
// configured base, which defaults to DefaultBase; the version defaults to def. A base or version that does not pass
// ValidGraphBase / ValidGraphVersion is integration_not_configured for provider (example: what a version looks like).
func Endpoint(provider, base, override, version, def, example string) (string, string, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if override != "" {
		base = strings.TrimRight(override, "/")
	}
	if base == "" {
		base = DefaultBase
	}
	if version = strings.TrimSpace(version); version == "" {
		version = def
	}
	if !ValidGraphBase(base) {
		return "", "", ikit.NotConfigured(provider, "graph_api_base must be an https URL")
	}
	if !ValidGraphVersion(version) {
		return "", "", ikit.NotConfigured(provider, "graph_api_version must look like "+example)
	}
	return base, version, nil
}

// GraphError is the error member of a Graph API error envelope ({"error": {...}}).
type GraphError struct {
	Message      string `json:"message"`
	Type         string `json:"type"`
	Code         int    `json:"code"`
	ErrorSubcode int    `json:"error_subcode"`
	UserMsg      string `json:"error_user_msg"`
	FBTraceID    string `json:"fbtrace_id"`
}

// DecodeGraphError reads body's Graph error envelope (a zero GraphError when there is none).
func DecodeGraphError(body []byte) GraphError {
	var env struct {
		Error GraphError `json:"error"`
	}
	_ = json.Unmarshal(body, &env)
	return env.Error
}

// Detail names e for provider: "provider: message (code c/subcode, trace t)", with the HTTP status text of status
// when the envelope carries no message (and no subcode or trace when it has none).
func (e GraphError) Detail(provider string, status int) string {
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		msg = http.StatusText(status)
	}
	detail := fmt.Sprintf("%s: %s (code %d", provider, msg, e.Code)
	if e.ErrorSubcode != 0 {
		detail += fmt.Sprintf("/%d", e.ErrorSubcode)
	}
	if e.FBTraceID != "" {
		detail += ", trace " + e.FBTraceID
	}
	return detail + ")"
}

var graphVersionRe = regexp.MustCompile(`^v[0-9]{1,2}\.[0-9]{1,2}$`)

// ValidGraphVersion reports whether v looks like a Graph API version ("v21.0").
func ValidGraphVersion(v string) bool { return graphVersionRe.MatchString(v) }

// ValidGraphBase reports whether base is an acceptable Graph API base URL: https, or http only for loopback hosts
// (tests, local mocks).
func ValidGraphBase(base string) bool {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.User != nil {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		if host == "localhost" {
			return true
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return true
		}
	}
	return false
}
