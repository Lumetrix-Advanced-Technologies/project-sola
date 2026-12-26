package shield

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit/tamper"
)

// An advance's pay link has one spelling (BUG-1554): the payload spelled otherwise in base64 (the same bytes), the
// signature in upper-case hex or with a "sha256=" prefix (the same MAC) is a 404, as a forged one is.
func TestAdvanceTokenHasOneSpelling(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	s := &service{d: &module.Deps{Config: config.Config{LinkSecret: "advance-link-secret-0123456789abcdef"}, Clock: clock.NewFixed(now)}}
	want := advanceToken{TenantID: uuid.New(), AdvanceID: uuid.New(), Exp: now.Add(time.Hour).Unix()}
	tok := s.signAdvanceToken(want)
	if got, err := s.parseAdvanceToken(tok); err != nil || got != want {
		t.Fatalf("parse %+v %v", got, err)
	}
	payload, sig, _ := strings.Cut(strings.TrimPrefix(tok, advanceTokenPrefix), ".")
	bad := []string{
		advanceTokenPrefix + payload + "." + strings.ToUpper(sig),
		advanceTokenPrefix + payload + ".sha256=" + sig,
		advanceTokenPrefix + payload + ". " + sig,
		advanceTokenPrefix + payload + "." + tamper.Symbol(sig),
	}
	if alias, ok := tamper.Alias(payload); ok {
		bad = append(bad, advanceTokenPrefix+alias+"."+sig)
	}
	if strings.ToUpper(sig) == sig {
		t.Fatalf("signature %q has no letters", sig)
	}
	for _, b := range bad {
		if _, err := s.parseAdvanceToken(b); !apperr.IsNotFound(err) {
			t.Errorf("accepted %q: %v", b, err)
		}
	}
}
