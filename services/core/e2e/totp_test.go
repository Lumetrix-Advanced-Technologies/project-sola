package e2e

import (
	"testing"
	"time"
)

// The operator of a production copy signs in with two-step login: the suite computes the RFC 6238 code itself (no
// stack needed for this check; the RFC's SHA-1 vectors, last six digits).
func TestTOTPCodeRFC6238(t *testing.T) {
	const secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ" // base32 of "12345678901234567890"
	for at, want := range map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 20000000000: "353130"} {
		got, err := totpCode(secret, time.Unix(at, 0))
		if err != nil || got != want {
			t.Errorf("T=%d: %q %v, want %q", at, got, err, want)
		}
	}
	if _, err := totpCode("not base32!", time.Now()); err == nil {
		t.Error("a malformed secret was accepted")
	}
}

// On a copy of the production stack owletly-core's links name the public origins (https://pay.<domain>), not the
// suite's base URL: the suite follows them on its base URL, and stops at a web app's page (no stack needed).
func TestCorePathFollowsPublicLinks(t *testing.T) {
	e := &Env{Cfg: Config{BaseURL: "http://127.0.0.1:18081"}}
	for in, want := range map[string]struct {
		path string
		core bool
	}{
		"http://127.0.0.1:18081/public/v1/billing/pay/tok":                       {"/public/v1/billing/pay/tok", true},
		"https://pay.owletly.test:18443/public/v1/payments/return/r?cancelled=1": {"/public/v1/payments/return/r?cancelled=1", true},
		"https://api.owletly.test:18443/hooks/shield/courier/steadfast":          {"/hooks/shield/courier/steadfast", true},
		"/v1/sales/orders": {"/v1/sales/orders", true},
		"https://pay.owletly.test:18443/o/tok?payment=paid": {"/o/tok?payment=paid", false},
		"http://localhost:5175/o/tok?payment=paid":          {"/o/tok?payment=paid", false},
	} {
		if p, core := e.corePath(in); p != want.path || core != want.core {
			t.Errorf("corePath(%q) = %q %v, want %q %v", in, p, core, want.path, want.core)
		}
	}
}
