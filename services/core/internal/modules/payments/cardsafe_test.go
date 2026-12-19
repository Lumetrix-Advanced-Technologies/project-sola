package payments

import (
	"bytes"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// cardSpansModeExhaustive is payments' first card finder (BUG-1035), kept as the reference the linear search must
// agree with in both modes: from each digit group it tries every span to the end of the run, longest first, and in
// strict mode skips the match when it is glued to a letter.
func cardSpansModeExhaustive(s string, strict bool) [][2]int {
	type group struct{ from, to int }
	isLetter := func(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' }
	isDigit := func(c byte) bool { return c >= '0' && c <= '9' }
	luhn := func(digits []byte) bool {
		sum, double := 0, false
		for i := len(digits) - 1; i >= 0; i-- {
			d := int(digits[i] - '0')
			if double {
				if d *= 2; d > 9 {
					d -= 9
				}
			}
			sum += d
			double = !double
		}
		return sum%10 == 0
	}
	var out [][2]int
	n := len(s)
	for i := 0; i < n; {
		if !isDigit(s[i]) {
			i++
			continue
		}
		var groups []group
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
		for a := 0; a < len(groups); {
			matched := -1
			for b := len(groups) - 1; b >= a && matched < 0; b-- {
				var d []byte
				ok := true
				for g := a; g <= b; g++ {
					d = append(d, s[groups[g].from:groups[g].to]...)
					ok = ok && (b == a || groups[g].to-groups[g].from <= 6)
				}
				if ok && len(d) >= 13 && len(d) <= 19 && luhn(d) {
					matched = b
				}
			}
			if matched >= 0 {
				from, to := groups[a].from, groups[matched].to
				if !strict || ((from == 0 || !isLetter(s[from-1])) && (to >= n || !isLetter(s[to]))) {
					out = append(out, [2]int{from, to})
				}
				a = matched + 1
				continue
			}
			a++
		}
		i = j
	}
	return out
}

// BUG-1035: the linear search finds exactly what the exhaustive one found, in the loose (redaction) and the strict
// (refusal) mode, on random mixes of digit groups, separators, letters glued to numbers and real test card numbers
// written the ways people type them, and on the cases of TestCardDetection.
func TestCardSpansMatchesTheExhaustiveSearch(t *testing.T) {
	rng := rand.New(rand.NewPCG(1035, 2026))
	pieces := []string{
		"4111111111111111", "4111 1111 1111 1111", "4111-1111-1111-1111", "5555555555554444", "5555 5555 5555 4444",
		"378282246310005", "3782 822463 10005", "6011111111111117", "4000056655665556", "4242424242424242",
		" ", " ", "-", "-", "  ", "--", "/", "x", "TR0011ON", "pi_", "_", "=", "&", "ORD-", "%",
	}
	fixed := []string{
		"4111111111111111", "4111 1111 1111 1111", "4111-1111-1111-1111", "paid with 4242424242424242 yesterday",
		"card:6011111111111117.", "4000 0566 5566 5556", "4111111111111112", "123456789012", "41111111111111111111111",
		"01a2319e-1907-7691-9c67-7d4be1007f1c", "12345678-1234-1234-1234-123456789012", "1234 5678",
		"paymentID=TR0011ON4111111111111111&status=success", "pi_4111111111111111", "sim_abc4111111111111111xyz",
		"paymentID=4111111111111111", "/v1/payments/attempts/4111-1111-1111-1111", "x=4111 1111 1111 1111&y=1",
		"a 4111 1111 1111 1111 b 5555555555554444 c",
	}
	matched := map[bool]int{}
	check := func(s string) {
		t.Helper()
		for _, strict := range []bool{false, true} {
			want := cardSpansModeExhaustive(s, strict)
			if got := cardSpansMode(s, strict); !reflect.DeepEqual(got, want) {
				t.Fatalf("cardSpansMode(%q, strict=%v) = %v, want %v", s, strict, got, want)
			}
			if len(want) > 0 {
				matched[strict]++
			}
		}
	}
	for _, s := range fixed {
		check(s)
	}
	for c := 0; c < 4000; c++ {
		var b strings.Builder
		for p := rng.IntN(12); p >= 0; p-- {
			if rng.IntN(3) == 0 {
				b.WriteString(pieces[rng.IntN(len(pieces))])
				continue
			}
			for d := rng.IntN(20); d >= 0; d-- { // a digit run of 1–20 digits
				b.WriteByte(byte('0' + rng.IntN(10)))
			}
		}
		check(b.String())
	}
	if matched[false] < 400 || matched[true] < 300 { // the cases must exercise matching in both modes, not only its absence
		t.Fatalf("too few random cases held a card-like number: %v", matched)
	}
}

// BUG-1035: refuseCardPaths runs on every payments route before authentication (/hooks/payments/*, /public/v1/
// payments/*), and the redacting logger on every string payments logs, so their card scan must be linear in the
// input. The first version was cubic in the digit groups: a 4 KiB query of "1+1+1…" cost about 5.6 s of CPU, 8 KiB
// about 45 s. Here 128–256 KiB inputs (no Luhn-valid span anywhere, the worst case) must each finish well inside a
// deadline that is generous for a loaded machine (the linear scan takes milliseconds), and a card number after them
// is still refused or redacted.
func TestRefuseCardPathsIsLinear(t *testing.T) {
	const deadline = 3 * time.Second
	within := func(name string, f func()) {
		t.Helper()
		done := make(chan struct{})
		start := time.Now()
		go func() { f(); close(done) }()
		select {
		case <-done:
			t.Logf("%s: %v", name, time.Since(start))
		case <-time.After(deadline):
			t.Fatalf("%s took over %v: the card scan is not linear", name, deadline)
		}
	}
	reached := false
	h := refuseCardPaths(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
	}))
	serve := func(target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec
	}
	for name, target := range map[string]string{
		"plus groups in the query":  "/hooks/payments/bkash?x=" + strings.Repeat("1+", 1<<17) + "x",
		"dash groups in the query":  "/public/v1/payments/pay/x?y=" + strings.Repeat("1-", 1<<17) + "1+x",
		"space groups in the path":  "/public/v1/payments/" + strings.Repeat("1%20", 1<<15) + "x",
		"short groups in the query": "/hooks/payments/stripe?x=" + strings.Repeat("123456+", 1<<15) + "x",
	} {
		reached = false
		var rec *httptest.ResponseRecorder
		within(name, func() { rec = serve(target) })
		if rec.Code != http.StatusOK || !reached {
			t.Fatalf("%s: refused a request without a card number (%d)", name, rec.Code)
		}
		sep := "&"
		if !strings.Contains(target, "?") {
			sep = "?"
		}
		reached = false
		within(name+" then a card", func() { rec = serve(target + sep + "pan=4111+1111+1111+1111") })
		if rec.Code != http.StatusBadRequest || reached || !strings.Contains(rec.Body.String(), "card_data_rejected") {
			t.Fatalf("%s: a card number after the groups was not refused (%d)", name, rec.Code)
		}
	}

	long := strings.Repeat("1 ", 1<<17)
	var got string
	within("redactCards", func() { got = redactCards(long + "x 4111 1111 1111 1111") })
	if got != long+"x [card redacted]" {
		t.Fatalf("redactCards: %.80q…", got[len(got)-80:])
	}
	var buf bytes.Buffer
	l := newRedactingLogger(slog.New(slog.NewJSONHandler(&buf, nil)))
	within("redacting logger", func() { l.Info(long, "detail", long+"5555555555554444", "err", strings.Repeat("1-", 1<<17)) })
	if strings.Contains(buf.String(), "5555555555554444") || !strings.Contains(buf.String(), "[card redacted]") {
		t.Fatal("redacting logger: the card number was not redacted")
	}
}
