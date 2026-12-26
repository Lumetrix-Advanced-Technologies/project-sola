// Package ikit holds the small shared toolkit every integration kind uses:
// the adapter Config, a typed factory registry, webhook HMAC helpers and the
// common errors. Kind packages (courier, wallet, ...) import ikit; the Hub
// (package integrations) imports the kinds. Owned by Platform.
package ikit

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// SimulatorName is the registry name of every kind's simulator.
const SimulatorName = "simulator"

// Config is passed to adapter factories.
type Config struct {
	Name        string            // provider name, e.g. "steadfast"
	Credentials map[string]string // live adapters only; NEVER log these
	BaseURL     string            // override the provider endpoint (sandbox)
	HTTP        *http.Client      // shared client with timeouts
	Clock       clock.Clock
	Log         *slog.Logger
	// WebhookSecret signs/verifies simulator webhooks (dev only).
	WebhookSecret string
}

// ClockOrReal is c.Clock, or the real clock when none is set.
func (c Config) ClockOrReal() clock.Clock {
	if c.Clock == nil {
		return clock.Real{}
	}
	return c.Clock
}

// NameOr is c.Name, or def when none is set (a simulator answers as SimulatorName).
func (c Config) NameOr(def string) string {
	if c.Name == "" {
		return def
	}
	return c.Name
}

// Failures are the errors a simulator was told to answer per operation (its FailWith), guarded by the simulator's
// own mutex.
type Failures map[string]error

// Set makes op fail with err until it is cleared with nil.
func (f Failures) Set(op string, err error) {
	if err == nil {
		delete(f, op)
		return
	}
	f[op] = err
}

// SignedJSON is v as a simulator's webhook: its JSON body, and the headers with the body's signature
// (SignatureHeader, SignHex) when secret is set.
func SignedJSON(secret string, v any) ([]byte, http.Header) {
	body, _ := json.Marshal(v)
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	if secret != "" {
		h.Set(SignatureHeader, "sha256="+SignHex(secret, body))
	}
	return body, h
}

// BaseOr is the provider endpoint: the credential base_url (an operator's override), else BaseURL (sandbox,
// tests), else def; without a trailing slash.
func (c Config) BaseOr(def string) string {
	if b := strings.TrimSpace(c.Credentials["base_url"]); b != "" {
		return strings.TrimRight(b, "/")
	}
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return def
}

// TakaMinor parses an amount a Bangladeshi provider sends in taka (a JSON number or a decimal string) into poisha (0
// when it is neither).
func TakaMinor(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x*100 + 0.5)
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil {
			return int64(f*100 + 0.5)
		}
	case json.Number:
		f, _ := x.Float64()
		return int64(f*100 + 0.5)
	}
	return 0
}

// Cred returns a credential or an integration_not_configured error.
func (c Config) Cred(key string) (string, error) {
	v := strings.TrimSpace(c.Credentials[key])
	if v == "" {
		return "", NotConfigured(c.Name, "missing credential "+key)
	}
	return v, nil
}

// WithDefaults returns creds with every key of defaults that creds leaves unset or blank filled in (a copy; creds
// itself is never changed). The hub fills a live adapter's platform fields this way (Hub.platformDefaults).
func WithDefaults(creds, defaults map[string]string) map[string]string {
	if len(defaults) == 0 {
		return creds
	}
	out := make(map[string]string, len(creds)+len(defaults))
	for k, v := range creds {
		out[k] = v
	}
	for k, v := range defaults {
		if strings.TrimSpace(out[k]) == "" && v != "" {
			out[k] = v
		}
	}
	return out
}

// Masked returns credentials with values masked (for ops display / logs).
func (c Config) Masked() map[string]string {
	out := make(map[string]string, len(c.Credentials))
	for k, v := range c.Credentials {
		out[k] = Mask(v)
	}
	return out
}

// Mask hides all but the last 4 characters.
func Mask(v string) string {
	if len(v) <= 4 {
		return strings.Repeat("•", len(v))
	}
	return strings.Repeat("•", 8) + v[len(v)-4:]
}

// NotConfigured is the error for a provider without credentials/adapter.
func NotConfigured(provider, detail string) error {
	return apperr.Unprocessable("integration_not_configured", fmt.Sprintf("integration %s is not configured: %s", provider, detail))
}

// ErrUnavailable wraps provider outages (timeouts, 5xx). Callers may retry.
var ErrUnavailable = errors.New("integration unavailable")

// Unavailable wraps cause as a retryable provider outage.
func Unavailable(provider string, cause error) error {
	return fmt.Errorf("%s: %w: %v", provider, ErrUnavailable, cause)
}

// Factory builds a kind's adapter P from its config.
type Factory[P any] func(cfg Config) (P, error)

// Registry is a name → factory map for one kind. Safe for concurrent use.
type Registry[F any] struct {
	mu sync.RWMutex
	m  map[string]F
}

// NewRegistry is a kind's registry with its simulator registered (under SimulatorName); the live adapters register
// themselves in their files' init.
func NewRegistry[F any](simulator F) *Registry[F] {
	r := &Registry[F]{}
	r.Register(SimulatorName, simulator)
	return r
}

// Register adds a factory (panics on duplicates: a programming error).
func (r *Registry[F]) Register(name string, f F) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m == nil {
		r.m = map[string]F{}
	}
	if _, dup := r.m[name]; dup {
		panic("integrations: adapter registered twice: " + name)
	}
	r.m[name] = f
}

// Lookup finds a factory.
func (r *Registry[F]) Lookup(name string) (F, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	f, ok := r.m[name]
	return f, ok
}

// Names lists registered adapter names.
func (r *Registry[F]) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.m))
	for k := range r.m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// SignHex returns hex(HMAC-SHA256(secret, body)).
func SignHex(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hex.EncodeToString(m.Sum(nil))
}

// VerifyHex checks sig (hex, optional "sha256=" prefix) in constant time.
func VerifyHex(secret string, body []byte, sig string) bool {
	sig = strings.TrimPrefix(strings.TrimSpace(sig), "sha256=")
	got, err := hex.DecodeString(sig)
	if err != nil || len(got) == 0 {
		return false
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hmac.Equal(got, m.Sum(nil))
}

// SignatureHeader is used by every simulator webhook.
const SignatureHeader = "X-Owletly-Signature"

// LastDigit returns the last ASCII digit in s (0 when none). Simulators use
// it to derive deterministic outcomes from phone numbers.
func LastDigit(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] >= '0' && s[i] <= '9' {
			return int(s[i] - '0')
		}
	}
	return 0
}

// DefaultHTTPClient is the shared outbound client (10s timeout).
func DefaultHTTPClient() *http.Client { return &http.Client{Timeout: 10 * time.Second} }
