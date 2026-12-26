package tamper

import (
	"bytes"
	"encoding/base64"
	"testing"
)

// Every length of a MAC, every value of its last bytes: the tampered encoding never decodes to the same bytes (what
// writing "zz" over the end did for about one token in a thousand), and the alias always does.
func TestSymbolAlwaysChangesTheDecodedBytes(t *testing.T) {
	for n := 1; n <= 33; n++ {
		for v := 0; v < 256; v++ {
			raw := bytes.Repeat([]byte{byte(v)}, n)
			enc := base64.RawURLEncoding.EncodeToString(raw)
			if len(enc) < 2 {
				continue
			}
			got, err := base64.RawURLEncoding.DecodeString(Symbol(enc))
			if err == nil && bytes.Equal(got, raw) {
				t.Fatalf("%d bytes of %#x: %q and %q decode alike", n, v, enc, Symbol(enc))
			}
			// Alias is the same bytes spelled otherwise, which the strict decoder refuses; a length without padding
			// bits has none (BUG-1554)
			alias, ok := Alias(enc)
			if ok != (n%3 != 0) {
				t.Fatalf("%d bytes: alias %v", n, ok)
			}
			if !ok {
				continue
			}
			if got, err := base64.RawURLEncoding.DecodeString(alias); err != nil || !bytes.Equal(got, raw) || alias == enc {
				t.Fatalf("%d bytes of %#x: %q is not a lenient alias of %q", n, v, alias, enc)
			}
			if _, err := base64.RawURLEncoding.Strict().DecodeString(alias); err == nil {
				t.Fatalf("%d bytes of %#x: the strict decoder took %q", n, v, alias)
			}
		}
	}
	if a := Aliases("sa1.AB.ABCD.ABC"); len(a) != 3 || a[0] != "sa0.AB.ABCD.ABC" || a[1] != "sa1.AA.ABCD.ABC" || a[2] != "sa1.AB.ABCD.ABD" {
		t.Fatalf("Aliases: %q", a)
	}
	if At("xAx", 1) != "xBx" || At("xzx", 1) != "xAx" {
		t.Fatal("At")
	}
}
