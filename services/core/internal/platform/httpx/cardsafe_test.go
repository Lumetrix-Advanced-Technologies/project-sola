package httpx

import (
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// cardSpansExhaustive is the first port of the card finder (BUG-0443), kept as the reference the linear cardSpans
// must agree with: from each digit group it tries every span to the end of the run, longest first.
func cardSpansExhaustive(s string) [][2]int {
	type group struct{ from, to int }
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
				if ok && len(d) >= cardDigitsMin && len(d) <= cardDigitsMax && luhnValid(d) {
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

// BUG-0443 (review): the linear card finder masks exactly what the exhaustive search masks, on random mixes of digit
// groups, separators, letters and real test card numbers written the ways people type them.
func TestCardSpansMatchesTheExhaustiveSearch(t *testing.T) {
	rng := rand.New(rand.NewPCG(443, 2026))
	pieces := []string{
		"4111111111111111", "4111 1111 1111 1111", "4111-1111-1111-1111", "5555555555554444", "5555 5555 5555 4444",
		"378282246310005", "3782 822463 10005", "6011111111111117", "4000056655665556", "4242424242424242",
		" ", " ", "-", "-", "  ", "--", "/", "x", "ORD-", "%",
	}
	matchedCases := 0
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
		s := b.String()
		want := cardSpansExhaustive(s)
		if got := cardSpans(s); !reflect.DeepEqual(got, want) {
			t.Fatalf("cardSpans(%q) = %v, want %v", s, got, want)
		}
		if len(want) > 0 {
			matchedCases++
		}
	}
	if matchedCases < 400 { // the cases must exercise masking, not only its absence
		t.Fatalf("only %d of 4000 random cases held a card-like number", matchedCases)
	}
}

// BUG-0443 (review): RedactPath runs on every request, unauthenticated and unrouted ones too (three times on a 404:
// route_not_found detail, problem instance, access log), so its card scan must be linear in the path. The first port
// was cubic in the digit groups: a 4 KiB path of "1 1 1 …" cost it 8 s of CPU. Here 256 KiB paths (no Luhn-valid
// span anywhere, the worst case) and a 128 KiB unrouted URL must each finish well inside a deadline that is generous
// for a loaded machine (the linear scan takes tens of milliseconds) yet below what a super-linear scan needs at these
// sizes: both the cubic first port and a quadratic one (prefix sums, but every span end still tried) miss it.
func TestRedactPathIsLinear(t *testing.T) {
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
	for name, p := range map[string]string{
		"space groups": "/v1/x/" + strings.Repeat("1 ", 1<<17) + "/end",
		"dash groups":  "/v1/x/" + strings.Repeat("1-", 1<<17) + "1 x/end", // the space keeps it from being a {token}
		"one long run": "/v1/x/" + strings.Repeat("1", 1<<18) + " x/end",
		"short groups": "/v1/x/" + strings.Repeat("123456 ", 1<<15) + "/end",
	} {
		var got string
		within(name, func() { got = RedactPath(p) })
		if got != p {
			t.Fatalf("%s: RedactPath changed a path without a card number", name)
		}
	}

	h := NewRouter(RouterConfig{Log: slog.New(slog.NewJSONHandler(io.Discard, nil))})
	rec := httptest.NewRecorder()
	within("unrouted GET", func() {
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/unknown/"+strings.Repeat("1%20", 1<<15)+"x/4111%201111%201111%201111", nil))
	})
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "/{card}") || leaksCard(rec.Body.String()) {
		t.Fatalf("unrouted GET: %d %.200s", rec.Code, rec.Body)
	}
}
