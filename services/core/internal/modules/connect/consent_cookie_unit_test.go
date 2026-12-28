package connect

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
)

// EDGE-12 (hosting-topology.md): the binding cookie is expired with the attributes it was set with, taken from the
// state's redirect URI (bindScope, as newBindCookie does), never from r.TLS or the request path, which a
// TLS-terminating load balancer or a path-rewriting proxy changes.
func TestExpireBindCookieKeepsTheSetAttributes(t *testing.T) {
	for _, c := range []struct {
		name, redirect, reqPath string
		tls                     bool
		path                    string
		secure                  bool
		same                    http.SameSite
	}{
		{"https callback behind a TLS-terminating LB", "https://api.example.com" + CallbackPath, "/internal" + CallbackPath, false, CallbackPath, true, http.SameSiteNoneMode},
		{"callback on a prefixed path", "https://pay.example.com/connect-api" + CallbackPath, CallbackPath, false, "/connect-api" + CallbackPath, true, http.SameSiteNoneMode},
		{"http development callback", "http://localhost:8080" + CallbackPath, CallbackPath, false, CallbackPath, false, http.SameSiteLaxMode},
		{"unknown state, plain request", "", "/x" + CallbackPath, false, CallbackPath, false, http.SameSiteLaxMode},
		{"unknown state over TLS", "", CallbackPath, true, CallbackPath, true, http.SameSiteNoneMode},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", c.reqPath, nil)
			if c.tls {
				r.TLS = &tls.ConnectionState{}
			} else {
				r.TLS = nil
			}
			rec := httptest.NewRecorder()
			expireBindCookie(rec, r, "owletly_connect_0123456789abcdef", c.redirect)
			cs := rec.Result().Cookies()
			if len(cs) != 1 {
				t.Fatalf("cookies %v", rec.Header().Values("Set-Cookie"))
			}
			got := cs[0]
			if got.Name != "owletly_connect_0123456789abcdef" || got.MaxAge >= 0 || !got.HttpOnly || got.Path != c.path ||
				got.Secure != c.secure || got.SameSite != c.same {
				t.Fatalf("expiry %+v, want path %s secure %v samesite %v", got, c.path, c.secure, c.same)
			}
			// the same scope as the cookie Start set for this redirect URI
			if c.redirect != "" {
				b, _, err := newBindCookie("state-value", c.redirect, stateTTL)
				if err != nil || b.path != got.Path || b.secure != got.Secure {
					t.Fatalf("set %+v vs expired %+v (%v)", b, got, err)
				}
			}
		})
	}
}

// takeBindCookie only reads: the name hashes the state, and nothing is written before the state resolves.
func TestTakeBindCookieReadsOnly(t *testing.T) {
	r := httptest.NewRequest("GET", CallbackPath, nil)
	name := bindCookieName(hashState("s1"))
	r.AddCookie(&http.Cookie{Name: name, Value: "nonce"})
	if n, v := takeBindCookie(r, "s1"); n != name || v != "nonce" {
		t.Fatalf("got %q %q", n, v)
	}
	if n, v := takeBindCookie(r, "s2"); n != "" || v != "" {
		t.Fatalf("another state's cookie: %q %q", n, v)
	}
	if n, _ := takeBindCookie(r, ""); n != "" {
		t.Fatal("empty state")
	}
}
