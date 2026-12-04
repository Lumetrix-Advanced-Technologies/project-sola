package closer

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/patihash/owletly/core/internal/integrations/brain"
)

// Core-side reply guardrail (ai.md §4.3 point 4, defence in depth): owletly-brain
// already validates LLM output against the facts; closer re-checks the text it
// is about to send. Every URL must be one closer issued (facts.checkout_url /
// persona links), every currency amount must equal a *_minor value in the
// facts, and every phone number must be one the facts carry. A violation
// replaces the reply with the deterministic template for the same intent.

var (
	urlRe = regexp.MustCompile(`https?://[^\s<>"')\]]+`)
	// an amount next to a currency marker: ৳1,450 · Tk 1450 · 1,450 taka · ১৪৫০ টাকা · BDT 1450.50
	amountRe = regexp.MustCompile(`(?i)(?:৳|tk\.?|taka|bdt|টাকা)\s*([0-9০-৯][0-9০-৯,]*(?:\.[0-9০-৯]{1,2})?)|([0-9০-৯][0-9০-৯,]*(?:\.[0-9০-৯]{1,2})?)\s*(?:৳|tk\b|taka|bdt|টাকা)`)
)

func asciiDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '০' && r <= '৯' {
			b.WriteRune('0' + (r - '০'))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// collectAllowed walks facts and returns every *_minor amount, every URL and every phone-like string.
func collectAllowed(v any, key string, amounts map[int64]bool, urls map[string]bool, phones map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, vv := range x {
			collectAllowed(vv, k, amounts, urls, phones)
		}
	case []any:
		for _, vv := range x {
			collectAllowed(vv, key, amounts, urls, phones)
		}
	case []map[string]any:
		for _, vv := range x {
			collectAllowed(vv, key, amounts, urls, phones)
		}
	case int64:
		if strings.HasSuffix(key, "_minor") {
			amounts[x] = true
		}
	case int:
		if strings.HasSuffix(key, "_minor") {
			amounts[int64(x)] = true
		}
	case float64:
		if strings.HasSuffix(key, "_minor") {
			amounts[int64(x)] = true
		}
	case string:
		if strings.HasPrefix(x, "http://") || strings.HasPrefix(x, "https://") {
			urls[x] = true
		}
		if p := brain.ExtractPhone(x); p != "" {
			phones[p] = true
		}
	}
}

// CheckReply returns the guardrail violations of text against facts (empty = safe).
func CheckReply(text string, facts map[string]any) []string {
	amounts, urls, phones := map[int64]bool{}, map[string]bool{}, map[string]bool{}
	collectAllowed(facts, "", amounts, urls, phones)
	var out []string
	for _, u := range urlRe.FindAllString(text, -1) {
		u = strings.TrimRight(u, ".,!?;:।")
		ok := false
		for allowed := range urls {
			if u == allowed || strings.HasPrefix(allowed, u) && len(u) > len("https://x") {
				ok = true
			}
		}
		if !ok {
			out = append(out, "url:"+truncate(u, 60))
		}
	}
	for _, m := range amountRe.FindAllStringSubmatch(text, -1) {
		raw := m[1]
		if raw == "" {
			raw = m[2]
		}
		raw = strings.ReplaceAll(asciiDigits(raw), ",", "")
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			continue
		}
		minor := int64(math.Round(f * 100))
		if !amounts[minor] {
			out = append(out, "amount:"+raw)
		}
	}
	if p := brain.ExtractPhone(text); p != "" && !phones[p] {
		out = append(out, "phone")
	}
	return out
}
