package pilot

import (
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/ids"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit/tamper"
)

// An approver's link token (task C5): signed with the link secret, verified with the previous secrets after a
// rotation, refused once tampered, signed with an unknown secret, or past its expiry; deterministic, so a retried
// notification sends the same link.
func TestDecideTokenSignedRotatedAndExpiring(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	svc := func(secret string, previous ...string) *service {
		return &service{d: &module.Deps{Config: config.Config{LinkSecret: secret, LinkSecretPrevious: previous}, Clock: clock.NewFixed(now)}}
	}
	old := svc("old-link-secret-0123456789abcdef")
	tid, link := ids.New(), ids.New()
	exp := now.Add(ApprovalTTL)
	tok := old.decideToken(tid, link, exp)
	if tok != old.decideToken(tid, link, exp) || len(tok) > 100 || strings.ContainsAny(tok, "/+=") {
		t.Fatalf("token %q: deterministic, short and URL-safe", tok)
	}
	if gt, gl, ok := old.parseToken(tok, now); !ok || gt != tid || gl != link {
		t.Fatalf("parse %v %v %v", gt, gl, ok)
	}
	// after a rotation the old link still works; a link signed with another secret never does
	if _, _, ok := svc("new-link-secret-0123456789abcdef", "old-link-secret-0123456789abcdef").parseToken(tok, now); !ok {
		t.Fatal("a rotation broke the links already sent")
	}
	if _, _, ok := svc("other-secret-0123456789abcdefghij").parseToken(tok, now); ok {
		t.Fatal("a token signed with another secret was accepted")
	}
	// expired, tampered, malformed
	if _, _, ok := old.parseToken(tok, exp); ok {
		t.Fatal("an expired token was accepted")
	}
	p, sig, _ := strings.Cut(tok, ".")
	flip := func(s string) string {
		b := []byte(s)
		if b[3] == 'A' {
			b[3] = 'B'
		} else {
			b[3] = 'A'
		}
		return string(b)
	}
	// a non-canonical spelling of either part decodes to the same bytes but is not the token (BUG-1554)
	aliases := tamper.Aliases(tok)
	if len(aliases) != 2 {
		t.Fatalf("aliases of %q: %q", tok, aliases)
	}
	for _, bad := range append(aliases, flip(p)+"."+sig, p+"."+flip(sig), p, "", "a.b", p+"."+sig+"x", strings.Repeat("A", 300)) {
		if _, _, ok := old.parseToken(bad, now); ok {
			t.Errorf("accepted %q", bad)
		}
	}
	// a token naming another workspace is another signature
	if other := old.decideToken(ids.New(), link, exp); other == tok {
		t.Fatal("the workspace is not in the token")
	}
}

// Every catalogue action has its Bangla title for the approval request.
func TestApprovalRequestCopyCoversTheCatalogue(t *testing.T) {
	for _, a := range catalogue {
		if titleBN[a.Code] == "" {
			t.Errorf("%s has no Bangla title", a.Code)
		}
	}
	if len(titleBN) != len(catalogue) {
		t.Errorf("titleBN has %d entries for %d actions", len(titleBN), len(catalogue))
	}
}
