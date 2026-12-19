package httpx

import "strings"

// Card numbers in paths (ADR-0021 §8 and Confirmation; security §8; BUG-0443). Owletly never receives card numbers,
// but anyone can put one in a URL (GET /v1/<module>/x/4111111111111111). RedactPath masks such numbers in every
// module's paths before the access log, problem+json "instance" and platform.idempotency_keys.path see them. The
// payments module additionally refuses card-like paths and queries (400 card_data_rejected, its own cardsafe.go).

// cardDigitsMin / cardDigitsMax bound a PAN (ISO/IEC 7812: 13–19 digits).
const (
	cardDigitsMin = 13
	cardDigitsMax = 19
)

// luhnValid reports whether digits (ASCII 0–9 only) pass the Luhn check.
func luhnValid(digits []byte) bool {
	sum, double := 0, false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// countDigits counts the ASCII digits in s.
func countDigits(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if isDigit(s[i]) {
			n++
		}
	}
	return n
}

// cardSpans finds card-like numbers in s, returning [start, end) byte offsets: 13–19 digits passing the Luhn check,
// written either as one unbroken digit run, or as groups of 1–6 digits separated by single spaces or dashes (the way
// people type card numbers). Digits glued to letters count too: over-masking a log line is harmless. Longer digit
// runs are not searched inside, so long numeric ids do not trigger it. (The loose mode of payments' cardSpansMode.)
//
// It runs in time linear in len(s): RedactPath calls it on every request, unauthenticated and unrouted ones too, so a
// URL of thousands of "1 1 1 …" groups must not cost more than reading it (BUG-0443 review: the first port tried every
// span from each group to the end of the run, cubic in the number of groups).
func cardSpans(s string) [][2]int { return CardSpans(s) }

// CardSpans is the card finder (cardSpans) for the payments module's card hygiene, which refuses card-like paths and
// queries before authentication and redacts its logs with it: one linear implementation for both (BUG-1035: payments
// kept its own cubic copy after this one was made linear).
func CardSpans(s string) [][2]int {
	type group struct{ from, to int }
	var out [][2]int
	var groups []group
	n := len(s)
	for i := 0; i < n; {
		if !isDigit(s[i]) {
			i++
			continue
		}
		groups = groups[:0]
		j := i
		for j < n {
			k := j
			for k < n && isDigit(s[k]) {
				k++
			}
			groups = append(groups, group{j, k})
			if k+1 < n && (s[k] == ' ' || s[k] == '-') && isDigit(s[k+1]) {
				j = k + 1
				continue
			}
			j = k
			break
		}
		// From each group, keep the longest Luhn-valid span of 13–19 digits (grouped: every group 1–6 digits). A
		// span only grows, so the walk stops at 19 digits, at most 19 groups (a group holds at least one digit), or
		// at the first group too long for a grouped number: constant work per group.
		var d [cardDigitsMax]byte
		for a := 0; a < len(groups); {
			matched, nd := -1, 0
			for b := a; b < len(groups); b++ {
				w := groups[b].to - groups[b].from
				if nd+w > cardDigitsMax || (b > a && (w > 6 || groups[a].to-groups[a].from > 6)) {
					break
				}
				nd += copy(d[nd:], s[groups[b].from:groups[b].to])
				if nd >= cardDigitsMin && luhnValid(d[:nd]) {
					matched = b
				}
			}
			if matched >= 0 {
				out = append(out, [2]int{groups[a].from, groups[matched].to})
				a = matched + 1
				continue
			}
			a++
		}
		i = j
	}
	return out
}

// maskCards replaces every card-like number in s with "{card}".
func maskCards(s string) string {
	if countDigits(s) < cardDigitsMin {
		return s
	}
	spans := cardSpans(s)
	if len(spans) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, sp := range spans {
		b.WriteString(s[last:sp[0]])
		b.WriteString("{card}")
		last = sp[1]
	}
	b.WriteString(s[last:])
	return b.String()
}
