package tamper

import (
	"bytes"
	"encoding/base64"
	"testing"
)

// Every length of a MAC, every value of its last bytes: the tampered encoding never decodes to the same bytes (what
// writing "zz" over the end did for about one token in a thousand).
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
		}
	}
	if At("xAx", 1) != "xBx" || At("xzx", 1) != "xAx" {
		t.Fatal("At")
	}
}
