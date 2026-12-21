package payments

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
)

// Card-data hygiene (ADR-0021 §8 and Confirmation; SAQ A): Owletly never receives card numbers, but a shopper or a
// merchant can still type one into a free-text field (refund reason, description, a URL). Everything payments
// logs passes through redactingHandler, free text it stores or forwards passes through redactCards, and its
// routes refuse card-like path segments before the platform access log records them.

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

// cardSpans finds card-like numbers, returning [start, end) byte offsets: 13–19 digits passing the Luhn check,
// written either as one unbroken digit run, or as groups of 1–6 digits separated by single spaces or dashes (the
// way people type card numbers). Longer digit runs are not searched inside, so ids, UUIDs and tokens do not
// trigger it; phone numbers rarely do (over-redaction in logs is acceptable).
func cardSpans(s string) [][2]int { return cardSpansMode(s, false) }

// cardSpansMode is cardSpans; strict skips numbers glued to a letter (provider ids such as bKash's
// "TR0011ON1565154754797" or base64 tokens), for refusing requests where a false positive would break a
// legitimate callback. Redaction uses the loose mode: over-masking a log line is harmless.
func cardSpansMode(s string, strict bool) [][2]int {
	type group struct{ from, to int }
	isLetter := func(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_' }
	isDigit := func(c byte) bool { return c >= '0' && c <= '9' }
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
		digitsOf := func(a, b int) []byte {
			var d []byte
			for g := a; g <= b; g++ {
				d = append(d, s[groups[g].from:groups[g].to]...)
			}
			return d
		}
		for a := 0; a < len(groups); {
			matched := -1
			for b := len(groups) - 1; b >= a; b-- {
				d := digitsOf(a, b)
				if len(d) < cardDigitsMin || len(d) > cardDigitsMax {
					continue
				}
				if b > a { // grouped: every group 1–6 digits
					okGroups := true
					for g := a; g <= b; g++ {
						if groups[g].to-groups[g].from > 6 {
							okGroups = false
						}
					}
					if !okGroups {
						continue
					}
				}
				if luhnValid(d) {
					matched = b
					break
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

// containsCardNumber reports whether s holds a card-like number.
func containsCardNumber(s string) bool { return len(cardSpans(s)) > 0 }

// looksLikeCardParam is the strict check for paths and query strings.
func looksLikeCardParam(s string) bool { return len(cardSpansMode(s, true)) > 0 }

// redactCards replaces every card-like number in s with "[card redacted]".
func redactCards(s string) string {
	spans := cardSpans(s)
	if len(spans) == 0 {
		return s
	}
	var b strings.Builder
	last := 0
	for _, sp := range spans {
		b.WriteString(s[last:sp[0]])
		b.WriteString("[card redacted]")
		last = sp[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// containsCardInJSON walks a decoded JSON value for card-like strings.
func containsCardInJSON(v any) bool {
	switch t := v.(type) {
	case string:
		return containsCardNumber(t)
	case map[string]any:
		for k, x := range t {
			if containsCardNumber(k) || containsCardInJSON(x) {
				return true
			}
		}
	case []any:
		for _, x := range t {
			if containsCardInJSON(x) {
				return true
			}
		}
	}
	return false
}

// redactingHandler is a slog.Handler that redacts card-like numbers from the message and every string-ish
// attribute (also inside groups and error values) before the record reaches the real handler.
type redactingHandler struct{ next slog.Handler }

// newRedactingLogger wraps l (nil → slog.Default()).
func newRedactingLogger(l *slog.Logger) *slog.Logger {
	if l == nil {
		l = slog.Default()
	}
	if _, ok := l.Handler().(redactingHandler); ok {
		return l
	}
	return slog.New(redactingHandler{next: l.Handler()})
}

func (h redactingHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.next.Enabled(ctx, l)
}

func (h redactingHandler) Handle(ctx context.Context, r slog.Record) error {
	nr := slog.NewRecord(r.Time, r.Level, redactCards(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		nr.AddAttrs(redactAttr(a))
		return true
	})
	return h.next.Handle(ctx, nr)
}

func (h redactingHandler) WithAttrs(as []slog.Attr) slog.Handler {
	out := make([]slog.Attr, len(as))
	for i, a := range as {
		out[i] = redactAttr(a)
	}
	return redactingHandler{next: h.next.WithAttrs(out)}
}

func (h redactingHandler) WithGroup(name string) slog.Handler {
	return redactingHandler{next: h.next.WithGroup(name)}
}

func redactAttr(a slog.Attr) slog.Attr {
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, redactCards(v.String()))
	case slog.KindGroup:
		g := v.Group()
		out := make([]any, 0, len(g))
		for _, x := range g {
			out = append(out, redactAttr(x))
		}
		return slog.Group(a.Key, out...)
	case slog.KindAny:
		switch x := v.Any().(type) {
		case error:
			return slog.String(a.Key, redactCards(x.Error()))
		case []byte:
			return slog.String(a.Key, redactCards(string(x)))
		default:
			if s, ok := x.(interface{ String() string }); ok {
				return slog.String(a.Key, redactCards(s.String()))
			}
		}
		return slog.Attr{Key: a.Key, Value: v}
	}
	return slog.Attr{Key: a.Key, Value: v}
}

// refuseCardPaths answers 400 card_data_rejected for any request whose path or query carries a card-like
// number, and rewrites the shared request URL first so the platform access log (which logs the path) never
// records the number. Mounted on every payments router.
func refuseCardPaths(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q, _ := url.QueryUnescape(r.URL.RawQuery)
		if looksLikeCardParam(r.URL.Path) || looksLikeCardParam(q) {
			// r.URL is shared with the outer request the access log reads (WithContext copies are shallow)
			r.URL.Path = redactCards(r.URL.Path)
			r.URL.RawPath = ""
			r.URL.RawQuery = ""
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"urn:owletly:problem:card_data_rejected","title":"Bad Request","status":400,` +
				`"code":"card_data_rejected","detail":"card numbers are never accepted by Owletly; pay on the provider's page"}`))
			return
		}
		next.ServeHTTP(w, r)
	})
}
