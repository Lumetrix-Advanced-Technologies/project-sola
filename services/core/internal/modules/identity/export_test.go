package identity

import (
	"net/http"
	"time"

	"github.com/patihash/owletly/core/internal/platform/module"
)

// SetMetadataHTTPClient replaces the client OAuth client metadata documents are fetched with (tests: an httptest TLS
// server on 127.0.0.1, which the SSRF-guarded client would refuse).
func SetMetadataHTTPClient(m module.Module, c *http.Client) { m.(*Module).svc.cimdHTTP = c }

// ChallengeKey is the cache key of a sign-in challenge token (tests store one directly).
func ChallengeKey(token string) string { return challengeKey(token) }

// WaitBackground waits for the work the public recovery endpoints finish after answering (the lookup and the
// emailed link of /forgot, /resend-verification and a sign-up), so a test can read what was sent.
func WaitBackground(m module.Module) { m.(*Module).svc.bg.Wait() }

// PasswordLockFor is how long the n-th wrong password of a series locks password sign-in (lockout.go, beta E6).
func PasswordLockFor(n int) time.Duration { return passwordLockFor(n) }
