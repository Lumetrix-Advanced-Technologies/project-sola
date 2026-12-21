package closer_test

import (
	"strings"
	"testing"
	"unicode"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/modules/closer"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

func bengaliLetters(s string) int {
	n := 0
	for _, r := range s {
		if unicode.In(r, unicode.Bengali) && unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

// Regressions from the UI review (2026-12-01): Banglish is answered in Bengali script by default (brand
// guidelines §10.2); the checkout-link turn states the total and points to the link instead of asking for an
// in-chat confirmation; sandbox links are marked; audience preview is a read; broadcasts name their author.
func TestUIReviewCloserRegressions(t *testing.T) {
	h := newHarness(t)
	const ch, user = "messenger", "psid-ui-1"
	r := h.sandbox(t, ch, user, "A2 er dam koto?", map[string]any{"name": "Rahim"})
	m := reply(t, r)
	if bengaliLetters(m.Body) < 10 || strings.Contains(m.Body, "er dam") {
		t.Fatalf("Banglish should be answered in Bengali script: %q (inbound %v, conv %q)", m.Body, *r.Inbound.Language, r.Conversation.Language)
	}
	h.sandbox(t, ch, user, "A2 M size black 1 ta nibo")
	h.sandbox(t, ch, user, "01711500001")
	r = h.sandbox(t, ch, user, "House 12, Road 5, Dhanmondi, Dhaka")
	m = reply(t, r)
	if r.CheckoutURL == "" || !strings.Contains(m.Body, r.CheckoutURL) || !strings.Contains(m.Body, "৳") {
		t.Fatalf("link turn without link or total: %q", m.Body)
	}
	for _, q := range []string{"কনফার্ম করে দেব", "confirm kore dibo", "Shall I confirm"} {
		if strings.Contains(m.Body, q) {
			t.Fatalf("link turn asks for an in-chat confirmation (in_chat_order is off): %q", m.Body)
		}
	}
	if len(h.links.issued) != 1 || !h.links.issued[0].Sandbox {
		t.Fatalf("sandbox link not marked: %+v", h.links.issued)
	}

	// audience preview is a read (closer.read)
	rec := h.env.Do(t, "POST", "/v1/closer/broadcasts/audience-preview", h.env.Token(t, "viewer"),
		map[string]any{"kind": "contacts", "contact_ids": []uuid.UUID{uuid.New()}})
	testkit.Status(t, rec, 200)
	// a terse 1–5000 message no more
	rec = h.env.Do(t, "POST", "/v1/closer/broadcasts", h.env.Token(t, "admin"), map[string]any{"name": "Empty",
		"audience": map[string]any{"kind": "contacts", "contact_ids": []uuid.UUID{}}, "channel": "any", "body": "hi"})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "pick between 1 and") {
		t.Fatalf("empty contacts audience: %d %s", rec.Code, rec.Body.String())
	}
	rec = h.env.Do(t, "POST", "/v1/closer/broadcasts", h.env.Token(t, "admin"), map[string]any{"name": "Named",
		"audience": map[string]any{"kind": "contacts", "contact_ids": []uuid.UUID{uuid.New()}}, "channel": "any", "body": "hi"})
	testkit.Status(t, rec, 201)
	if b := testkit.JSON[closer.Broadcast](t, rec); !strings.HasPrefix(b.CreatedBy, "user:") || !strings.HasSuffix(b.CreatedBy, ")") {
		t.Fatalf("created_by without a name: %q", b.CreatedBy)
	}
}
