package ikit

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// The simulator kit (compaction R2): what every kind's simulator does alike. The state-file helpers of the
// simulators that keep state on disk are in statefile.go; Failures (FailWith) is in ikit.go.

// AsSimulator returns p as the kind's simulator type S (tests, the owners' simulator endpoints), or an error naming
// the kind when p is a live adapter.
func AsSimulator[S any](kind string, p any) (S, error) {
	s, ok := p.(S)
	if !ok {
		return s, errors.New(kind + ": provider is not a simulator")
	}
	return s, nil
}

// ParseSigned reads a simulator webhook (SignedJSON's): the body's X-Owletly-Signature is verified when secret is set
// (401 otherwise; signed reports it was), then the body is decoded into v (400 invalid_payload).
func ParseSigned(secret string, body []byte, h http.Header, v any) (signed bool, err error) {
	if secret != "" {
		if !VerifyHex(secret, body, h.Get(SignatureHeader)) {
			return false, apperr.Unauthorized("invalid webhook signature")
		}
		signed = true
	}
	if err := json.Unmarshal(body, v); err != nil {
		return signed, apperr.BadRequest("invalid_payload", err.Error())
	}
	return signed, nil
}
