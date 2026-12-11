package identity

import (
	"net/http"

	"github.com/patihash/owletly/core/internal/platform/module"
)

// SetMetadataHTTPClient replaces the client OAuth client metadata documents are fetched with (tests: an httptest TLS
// server on 127.0.0.1, which the SSRF-guarded client would refuse).
func SetMetadataHTTPClient(m module.Module, c *http.Client) { m.(*Module).svc.cimdHTTP = c }

// ChallengeKey is the cache key of a sign-in challenge token (tests store one directly).
func ChallengeKey(token string) string { return challengeKey(token) }
