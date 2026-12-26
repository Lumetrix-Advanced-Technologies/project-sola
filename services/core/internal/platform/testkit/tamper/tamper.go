// Package tamper changes a signed token in a test so that the change always counts. It imports nothing, so the tests
// of every package can use it (the integrations' too, which cannot import testkit).
package tamper

// Symbol returns s with its second-to-last character replaced by another base64url character. In unpadded base64 the
// last character can carry only part of a byte, which a lenient decoder ignores: writing "zz" or "AA" over the end of
// a token left about one in a thousand unchanged, a flaky test (BUG-1535, BUG-1538). The second-to-last character
// always carries six bits of its own, so another one always decodes to other bytes.
func Symbol(s string) string { return At(s, len(s)-2) }

// At returns s with the character at i replaced by another base64url character: 'A', or 'B' where it was 'A'.
func At(s string, i int) string {
	c := "A"
	if s[i] == 'A' {
		c = "B"
	}
	return s[:i] + c + s[i+1:]
}

const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

// Alias returns another spelling of s (unpadded base64url) that a lenient decoder reads as the same bytes: the last
// character with its lowest padding bit flipped. A strict decoder refuses it; a signed token must have one spelling
// (BUG-1554). ok is false when s has no padding bits (its length is a multiple of four), so it has no alias.
func Alias(s string) (alias string, ok bool) {
	n := len(s)
	if n%4 == 0 || n%4 == 1 {
		return s, false
	}
	i := 0
	for i < len(alphabet) && alphabet[i] != s[n-1] {
		i++
	}
	if i == len(alphabet) {
		return s, false
	}
	return s[:n-1] + string(alphabet[i^1]), true
}

// Aliases returns, for each "."-separated part of tok that has an Alias, tok with that part spelled otherwise.
func Aliases(tok string) []string {
	var out []string
	for start := 0; start <= len(tok); {
		end := start
		for end < len(tok) && tok[end] != '.' {
			end++
		}
		if a, ok := Alias(tok[start:end]); ok {
			out = append(out, tok[:start]+a+tok[end:])
		}
		start = end + 1
	}
	return out
}
