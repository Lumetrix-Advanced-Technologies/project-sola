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
