package closer

import (
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
)

// BUG-1037: the demo inbox told customers an order was "confirmed" right after they said yes, and rendered the
// statuses before ready_for_dispatch as "confirmed and being verified". An order is confirmed only at
// ready_for_dispatch (D-796, BUG-0821); before that the live agent says it was received, and so must the seed.
func TestSeedNeverCallsAnUnverifiedOrderConfirmed(t *testing.T) {
	claims := []string{"confirmed", "confirm hoyeche", "কনফার্ম হয়েছে", "কনফার্ম হয়ে গেছে"}
	claim := func(text string) string {
		low := strings.ToLower(text)
		for _, c := range claims {
			if strings.Contains(low, c) {
				return c
			}
		}
		return ""
	}
	langs := []string{brain.LangBengali, brain.LangBanglish, brain.LangEnglish}
	unverified := []contracts.OrderStatus{contracts.StatusPendingVerification, contracts.StatusVoiceConfirming, contracts.StatusAdvanceRequired}
	for _, st := range unverified {
		for _, lang := range langs {
			if c := claim(readableStatus(lang, st)); c != "" {
				t.Errorf("readableStatus(%s, %s) = %q says %q", lang, st, readableStatus(lang, st), c)
			}
		}
	}
	for _, sc := range seedConversations() {
		for _, l := range sc.lines {
			if l.from == "c" || !l.orderOnly {
				continue
			}
			// the agent's line right after the customer's yes, and {status} for an order still being verified
			for _, st := range unverified {
				text := strings.ReplaceAll(l.text, "{status}", readableStatus(sc.lang, st))
				if c := claim(text); c != "" {
					t.Errorf("%s: %q says %q of an order in %s", sc.key, text, c, st)
				}
			}
		}
	}
}
