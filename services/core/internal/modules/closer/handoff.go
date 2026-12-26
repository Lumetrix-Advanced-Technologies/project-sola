package closer

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
)

// ---------------------------------------------------------------------------------------------
// Missing details, handoff triggers, language
// ---------------------------------------------------------------------------------------------

// MissingFields lists what the agent must still ask, in asking order. Size and
// colour come first (per cart line), then quantity (only when askQty), then
// the customer's name, phone and address (only when needContact: in-chat
// orders or "collect before link").
func MissingFields(c ConvContext, askQty, needContact bool) []string {
	var out []string
	add := func(f string) {
		for _, x := range out {
			if x == f {
				return
			}
		}
		out = append(out, f)
	}
	for _, l := range c.Cart {
		if l.NeedsSize() {
			add("size")
		}
		if l.NeedsColor() {
			add("color")
		}
		if askQty && !l.QtyGiven {
			add("quantity")
		}
	}
	if needContact {
		if strings.TrimSpace(c.Name) == "" {
			add("name")
		}
		if c.Phone == "" {
			add("phone")
		}
		if c.Address == nil || strings.TrimSpace(c.Address.Line1) == "" || strings.TrimSpace(c.Address.District) == "" {
			add("address")
		}
	}
	return out
}

// HandoffDecision is the outcome of the pre-reply handoff checks.
type HandoffDecision struct {
	Handoff bool
	Reason  string
	Detail  string
}

// handoffCheck applies the handoff triggers (ai.md §4.4 and the module spec):
// explicit keywords, human_handoff / complaint intents, low confidence N times
// in a row, negative sentiment twice, unknown twice, the AI-turn budget.
// It also updates the streak counters in c.
func handoffCheck(c *ConvContext, u brain.Understanding, text string, cfg Settings) HandoffDecision {
	lower := strings.ToLower(text)
	for _, k := range cfg.HandoffKeywords {
		k = strings.ToLower(strings.TrimSpace(k))
		if k != "" && containsKeyword(lower, k) {
			return HandoffDecision{true, HandoffCustomerRequest, "keyword:" + k}
		}
	}
	switch u.Intent {
	case brain.IntentHumanHandoff:
		return HandoffDecision{true, HandoffCustomerRequest, "intent"}
	case brain.IntentComplaint:
		if u.Confidence >= cfg.MinConfidence {
			return HandoffDecision{true, HandoffComplaint, "intent"}
		}
	}
	if u.Sentiment.Label == "negative" {
		c.NegativeStreak++
	} else {
		c.NegativeStreak = 0
	}
	if c.NegativeStreak >= 2 {
		return HandoffDecision{true, HandoffComplaint, "negative_sentiment"}
	}
	if u.Confidence < cfg.MinConfidence {
		c.LowConfidenceStreak++
	} else {
		c.LowConfidenceStreak = 0
	}
	if u.Intent == brain.IntentUnknown {
		c.UnknownStreak++
	} else {
		c.UnknownStreak = 0
	}
	if cfg.LowConfidenceHandoffAfter > 0 && c.LowConfidenceStreak >= cfg.LowConfidenceHandoffAfter {
		return HandoffDecision{true, HandoffLowConfidence, "low_confidence"}
	}
	if c.UnknownStreak >= 2 {
		return HandoffDecision{true, HandoffLowConfidence, "unknown_twice"}
	}
	if cfg.MaxAITurnsBeforeHandoff > 0 && c.AITurns >= cfg.MaxAITurnsBeforeHandoff {
		return HandoffDecision{true, HandoffPolicy, "max_ai_turns"}
	}
	if c.GuardrailRejections >= 2 {
		return HandoffDecision{true, HandoffPolicy, "guardrail_rejections"}
	}
	return HandoffDecision{}
}

// containsKeyword matches k as a whole word for Latin text, as a substring for Bengali script.
func containsKeyword(lower, k string) bool {
	if !isLatin(k) {
		return strings.Contains(lower, k)
	}
	idx := 0
	for {
		i := strings.Index(lower[idx:], k)
		if i < 0 {
			return false
		}
		start, end := idx+i, idx+i+len(k)
		before := start == 0 || !isWordByte(lower[start-1])
		after := end == len(lower) || !isWordByte(lower[end])
		if before && after {
			return true
		}
		idx = start + 1
	}
}

func isWordByte(b byte) bool { return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' }

func isLatin(s string) bool {
	for _, r := range s {
		if r >= 128 {
			return false
		}
	}
	return true
}

// ReplyLanguage chooses the reply language: the customer's detected language
// when the tenant replies in it ("mixed" reads Bengali script), else the
// conversation's language, else the tenant default.
func ReplyLanguage(detected, conversation string, allowed []string, fallback string) string {
	ok := func(l string) bool {
		for _, a := range allowed {
			if a == l {
				return true
			}
		}
		return len(allowed) == 0 && (l == brain.LangBengali || l == brain.LangEnglish || l == brain.LangBanglish)
	}
	if detected == brain.LangMixed {
		detected = brain.LangBengali
	}
	// brand guidelines §10.2: Banglish in → Bengali script out when the merchant does not reply in Banglish
	if !ok(brain.LangBanglish) && ok(brain.LangBengali) {
		if detected == brain.LangBanglish {
			detected = brain.LangBengali
		}
		if conversation == brain.LangBanglish {
			conversation = brain.LangBengali
		}
	}
	for _, l := range []string{detected, conversation, fallback} {
		if l != "" && ok(l) {
			return l
		}
	}
	if len(allowed) > 0 {
		return allowed[0]
	}
	return brain.LangBanglish
}

// CaptureName returns a plausible customer name from a reply to "what is your
// name?" (1–5 words of letters, no digits), or "".
func CaptureName(text string) string {
	t := strings.TrimSpace(text)
	for _, p := range []string{"amar nam", "amar naam", "my name is", "name:", "naam:", "nam:", "আমার নাম", "i am", "ami"} {
		if strings.HasPrefix(strings.ToLower(t), p) {
			t = strings.TrimSpace(t[len(p):])
			break
		}
	}
	t = strings.Trim(t, " .,!।:-")
	words := strings.Fields(t)
	if len(words) == 0 || len(words) > 5 || len([]rune(t)) > 60 {
		return ""
	}
	for _, r := range t {
		if unicode.IsDigit(r) {
			return ""
		}
		if !(unicode.IsLetter(r) || unicode.IsSpace(r) || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Mc, r) || r == '.' || r == '\'' || r == '-') {
			return ""
		}
	}
	return t
}

// BuildAddress turns captured text + district into a courier address.
func BuildAddress(text, district string) *contracts.Address {
	text = strings.TrimSpace(text)
	if text == "" && district == "" {
		return nil
	}
	return &contracts.Address{Line1: text, District: district, Country: "BD"}
}

// matchVariant selects the variants matching size/colour (case-insensitive;
// empty = any). It returns every match so callers can ask when ambiguous.
func matchVariant(variants []contracts.Product, size, color string) []contracts.Product {
	var out []contracts.Product
	for _, v := range variants {
		vs, vc := strings.TrimSpace(v.Attributes["size"]), strings.TrimSpace(v.Attributes["color"])
		if vc == "" {
			vc = strings.TrimSpace(v.Attributes["colour"])
		}
		if size != "" && !strings.EqualFold(vs, size) {
			continue
		}
		if color != "" && !strings.EqualFold(vc, color) {
			continue
		}
		out = append(out, v)
	}
	return out
}

// variantOptions lists the distinct sizes and colours of variants (input order).
func variantOptions(variants []contracts.Product) (sizes, colors []string) {
	seenS, seenC := map[string]bool{}, map[string]bool{}
	for _, v := range variants {
		if s := strings.TrimSpace(v.Attributes["size"]); s != "" && !seenS[strings.ToUpper(s)] {
			seenS[strings.ToUpper(s)] = true
			sizes = append(sizes, s)
		}
		c := strings.TrimSpace(v.Attributes["color"])
		if c == "" {
			c = strings.TrimSpace(v.Attributes["colour"])
		}
		if c != "" && !seenC[strings.ToLower(c)] {
			seenC[strings.ToLower(c)] = true
			colors = append(colors, c)
		}
	}
	sortSizes(sizes)
	return sizes, colors
}

var sizeRank = map[string]int{"XXS": 1, "XS": 2, "S": 3, "M": 4, "L": 5, "XL": 6, "XXL": 7, "2XL": 7, "XXXL": 8, "3XL": 8, "4XL": 9, "FREE": 10}

// sortSizes orders sizes as customers expect: XS < S < M < L < XL < XXL, numeric
// sizes ascending (38, 40, 42), anything else after them in input order.
func sortSizes(sizes []string) {
	key := func(s string) (int, float64) {
		u := strings.ToUpper(strings.TrimSpace(s))
		if r, ok := sizeRank[u]; ok {
			return 0, float64(r)
		}
		var f float64
		if _, err := fmt.Sscanf(u, "%g", &f); err == nil {
			return 1, f
		}
		return 2, 0
	}
	sort.SliceStable(sizes, func(i, j int) bool {
		gi, vi := key(sizes[i])
		gj, vj := key(sizes[j])
		if gi != gj {
			return gi < gj
		}
		return vi < vj
	})
}

// recentInboundWithin trims the per-contact inbound timestamps to the last
// minute and reports whether a new one stays within limit per minute.
func recentInboundWithin(c *ConvContext, now time.Time, limit int) bool {
	cut := now.Add(-time.Minute)
	kept := c.RecentInbound[:0]
	for _, t := range c.RecentInbound {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	c.RecentInbound = append(kept, now)
	return limit <= 0 || len(c.RecentInbound) <= limit
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
