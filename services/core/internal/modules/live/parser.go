package live

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The comment parser is pure (no I/O): it turns one live comment into an intent (claim, price question or
// nothing), product code candidates, a quantity and size/colour hints. Resolution against the catalog and the
// product's variants happens in the service (resolve.go) because it needs ports.
//
// Supported forms (Bangla digits are converted first):
//
//	codes      A12 · #A12 · a12 · A 12 · A-12 (configurable regex per session or setting)
//	quantity   x2 · ×2 · 2x · 2 · 2ta · 2 ta · ২টা · 2 pcs · qty 2 · duita · দুইটা · two
//	size       S M L XL XXL 2XL 3XL · free size · size 40 · 4Y · 6M (kids)
//	colour     black/kalo/কালো, red/lal/লাল, … (English, Banglish, Bangla)
//	questions  price? · dam koto · কত · ache? · available?  → IntentPrice (reply with the price, never lock)
//	keywords   nibo, chai, want, done, confirm, …         → claim the session's current product without a code
//	negation   na, না, not, don't, cancel                   → never a claim

// LiveIntent is one of the intents below.
type LiveIntent = string

// Intents.
const (
	IntentClaim LiveIntent = "claim"
	IntentPrice LiveIntent = "price"
	IntentNone  LiveIntent = "none"
)

// DefaultCodePattern matches a 1–3 letter prefix, an optional separator and 1–4 digits ("A12", "A-12", "a 12").
// Every capture group is concatenated into the code; boundaries (no letter/digit right before, no digit right
// after) are enforced by the scanner for any pattern.
const DefaultCodePattern = `(?i)#?([a-z]{1,3})[ \t]*[-–_.]?[ \t]*([0-9]{1,4})`

// DefaultClaimKeywords mark a code-less claim of the product currently on screen (and override question words).
var DefaultClaimKeywords = []string{
	"nibo", "nebo", "nimu", "nilam", "nichi", "nite chai", "lagbe", "chai", "dao", "rakhen", "rakhun", "book", "booked",
	"confirm", "confirmed", "done", "order", "want", "buy",
	"নিবো", "নেবো", "নিব", "নিলাম", "নিতে চাই", "লাগবে", "চাই", "রাখুন", "কনফার্ম", "অর্ডার", "ডান", "বুক",
}

// DefaultPriceKeywords mark a price or availability question.
var DefaultPriceKeywords = []string{
	"price", "prize", "dam", "daam", "dham", "koto", "kto", "rate", "how much", "cost", "ache", "ase", "available",
	"stock", "avail", "দাম", "কত", "কতো", "প্রাইস", "আছে", "এভেইলেবল", "স্টক",
}

var negationWords = map[string]bool{
	"na": true, "না": true, "not": true, "no": true, "nah": true, "dont": true, "cancel": true, "বাদ": true,
	"nibona": true, "lagbena": true, "chaina": true, "নিবোনা": true, "লাগবেনা": true, "চাইনা": true,
}

// Parsed is the parser output (stored as live.comments.parsed).
type Parsed struct {
	Intent      LiveIntent `json:"intent"`
	Code        string     `json:"code,omitempty"`  // best candidate (compact form)
	Codes       []string   `json:"codes,omitempty"` // every candidate, best first
	Qty         int        `json:"qty,omitempty"`   // explicit quantity (0 = not given)
	QtyExplicit bool       `json:"qty_explicit,omitempty"`
	Size        string     `json:"size,omitempty"`
	Color       string     `json:"color,omitempty"`
	Numbers     []int      `json:"numbers,omitempty"` // bare numbers: a size (40) or a quantity, decided against variants
	Keyword     string     `json:"keyword,omitempty"` // claim keyword that matched
	Question    bool       `json:"question,omitempty"`
	Negated     bool       `json:"negated,omitempty"`
	Language    string     `json:"language,omitempty" ts:"'bn' | 'en'"` // bn | en (reply language for "auto")
}

// ParseOptions tune the parser (per session / tenant settings).
type ParseOptions struct {
	CodePattern   *regexp.Regexp // nil = DefaultCodePattern
	ClaimKeywords []string       // nil = DefaultClaimKeywords
	PriceKeywords []string       // nil = DefaultPriceKeywords
}

var defaultCodeRe = regexp.MustCompile(DefaultCodePattern)

// ErrBadPattern is returned for unusable code patterns.
var ErrBadPattern = errors.New("invalid code pattern")

// CompileCodePattern compiles a merchant code regex ("" = default). RE2 guarantees linear time, so a pattern can
// never hang the worker; patterns that match the empty string or are too long are rejected.
func CompileCodePattern(p string) (*regexp.Regexp, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return defaultCodeRe, nil
	}
	if len(p) > 200 {
		return nil, ErrBadPattern
	}
	re, err := regexp.Compile(p)
	if err != nil {
		return nil, ErrBadPattern
	}
	if re.MatchString("") {
		return nil, ErrBadPattern
	}
	return re, nil
}

// ---- tokens -----------------------------------------------------------------------------------

type tokKind uint8

const (
	tWord tokKind = iota
	tNum
	tSym
)

type token struct {
	kind       tokKind
	text       string // ASCII-lowercased
	start, end int    // byte offsets in the normalised text
	used       bool
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.Is(unicode.M, r) }

func isAlnum(r rune) bool { return isWordRune(r) || unicode.IsDigit(r) }

// tokenize splits s into words (runs of letters + combining marks; ASCII and non-ASCII letters split so "2টা"
// gives "2" + "টা"), numbers (ASCII digit runs) and single symbols.
func tokenize(s string) []token {
	var out []token
	i := 0
	for i < len(s) {
		r, w := utf8.DecodeRuneInString(s[i:])
		switch {
		case unicode.IsSpace(r):
			i += w
		case r >= '0' && r <= '9':
			j := i
			for j < len(s) && s[j] >= '0' && s[j] <= '9' {
				j++
			}
			out = append(out, token{kind: tNum, text: s[i:j], start: i, end: j})
			i = j
		case isWordRune(r):
			ascii := r < utf8.RuneSelf
			j := i + w
			for j < len(s) {
				r2, w2 := utf8.DecodeRuneInString(s[j:])
				if !isWordRune(r2) || (unicode.IsLetter(r2) && (r2 < utf8.RuneSelf) != ascii) {
					break
				}
				j += w2
			}
			out = append(out, token{kind: tWord, text: s[i:j], start: i, end: j})
			i = j
		default:
			out = append(out, token{kind: tSym, text: s[i : i+w], start: i, end: i + w})
			i += w
		}
	}
	return out
}

// normalizeText converts Bangla (and Arabic-Indic) digits to ASCII and returns the text plus an ASCII-only
// lowercase copy with identical byte offsets.
func normalizeText(text string) (string, string) {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		switch {
		case r >= '০' && r <= '৯':
			b.WriteRune('0' + (r - '০'))
		case r >= '٠' && r <= '٩':
			b.WriteRune('0' + (r - '٠'))
		case r == '‌' || r == '‍' || r == '️': // zero-width joiners, emoji variation selector
		default:
			b.WriteRune(r)
		}
	}
	s := b.String()
	lb := []byte(s)
	for i, c := range lb {
		if c >= 'A' && c <= 'Z' {
			lb[i] = c + 32
		}
	}
	return s, string(lb)
}

// ---- dictionaries -----------------------------------------------------------------------------

var qtySuffixes = map[string]bool{"pcs": true, "pc": true, "piece": true, "pieces": true, "psc": true, "ps": true,
	"ta": true, "ti": true, "to": true, "টা": true, "টি": true, "খানা": true, "পিস": true, "x": true}

var numberWords = map[string]int{
	"ekta": 1, "ekti": 1, "akta": 1, "one": 1, "একটা": 1, "একটি": 1,
	"duita": 2, "duto": 2, "duta": 2, "duiti": 2, "two": 2, "দুইটা": 2, "দুটো": 2, "দুটা": 2, "দুইটি": 2, "দুটি": 2,
	"tinta": 3, "teenta": 3, "tinti": 3, "three": 3, "তিনটা": 3, "তিনটি": 3,
	"charta": 4, "charti": 4, "four": 4, "চারটা": 4, "চারটি": 4,
	"pachta": 5, "panchta": 5, "pachti": 5, "five": 5, "পাঁচটা": 5, "পাঁচটি": 5,
}

// number words that need a following "ta"/"টা" ("dui ta", "tin ta").
var numberStems = map[string]int{"ek": 1, "dui": 2, "tin": 3, "teen": 3, "char": 4, "pach": 5, "panch": 5,
	"এক": 1, "দুই": 2, "তিন": 3, "চার": 4, "পাঁচ": 5}

var sizeWords = map[string]string{"xs": "XS", "s": "S", "m": "M", "l": "L", "xl": "XL", "xxl": "XXL", "xxxl": "XXXL",
	"small": "S", "medium": "M", "large": "L", "free": "FREE", "freesize": "FREE"}

var sizePrefixes = map[string]bool{"size": true, "sz": true, "saiz": true, "সাইজ": true, "মাপ": true}

var kidSizeUnits = map[string]string{"y": "Y", "yr": "Y", "yrs": "Y", "year": "Y", "years": "Y", "m": "M", "mo": "M",
	"month": "M", "months": "M"}

// colorWords maps English, Banglish and Bangla colour words (and seed abbreviations) to a canonical English name.
var colorWords = map[string]string{
	"black": "black", "blk": "black", "kalo": "black", "kala": "black", "কালো": "black",
	"white": "white", "wht": "white", "sada": "white", "shada": "white", "সাদা": "white",
	"red": "red", "lal": "red", "লাল": "red",
	"blue": "blue", "nil": "blue", "neel": "blue", "নীল": "blue",
	"navy": "navy", "nvy": "navy",
	"green": "green", "grn": "green", "sobuj": "green", "shobuj": "green", "সবুজ": "green",
	"yellow": "yellow", "holud": "yellow", "হলুদ": "yellow",
	"pink": "pink", "golapi": "pink", "গোলাপি": "pink",
	"maroon": "maroon", "mrn": "maroon", "meroon": "maroon", "মেরুন": "maroon",
	"purple": "purple", "beguni": "purple", "বেগুনি": "purple",
	"orange": "orange", "komola": "orange", "কমলা": "orange",
	"grey": "grey", "gray": "grey", "chai rong": "grey", "ছাই": "grey",
	"brown": "brown", "badami": "brown", "বাদামি": "brown",
	"beige": "beige", "bge": "beige",
	"peach": "peach", "pch": "peach",
	"mint": "mint", "mnt": "mint",
	"cream": "cream", "ক্রিম": "cream",
	"gold": "gold", "golden": "gold", "sonali": "gold", "সোনালি": "gold",
	"silver": "silver", "rupali": "silver", "রুপালি": "silver",
}

// CanonicalColor maps a colour word or abbreviation to its canonical English name ("" when unknown).
func CanonicalColor(s string) string {
	_, l := normalizeText(strings.TrimSpace(s))
	return colorWords[l]
}

var banglishMarkers = map[string]bool{"ta": true, "koto": true, "dam": true, "daam": true, "nibo": true, "nebo": true,
	"ache": true, "ase": true, "chai": true, "lagbe": true, "dao": true, "bhai": true, "apu": true, "vai": true,
	"duita": true, "ekta": true, "tinta": true, "kalo": true, "lal": true, "dite": true, "parben": true}

// ---- parse ------------------------------------------------------------------------------------

type codeMatch struct {
	code       string
	start, end int
	tight      bool
}

// Parse parses one comment.
func Parse(text string, opts ParseOptions) Parsed {
	s, lower := normalizeText(text)
	toks := tokenize(lower)
	p := Parsed{Intent: IntentNone, Language: detectLanguage(lower, toks)}

	// 1. explicit quantities (before codes, so "x2" is never read as code X2)
	p.Qty, p.QtyExplicit = extractQty(toks)

	// 2. code candidates (skipping spans consumed by quantity markers)
	re := opts.CodePattern
	if re == nil {
		re = defaultCodeRe
	}
	matches := findCodes(s, re, toks, re == defaultCodeRe)
	if len(matches) > 0 {
		slices.SortStableFunc(matches, func(a, b codeMatch) int {
			if a.tight != b.tight {
				if a.tight {
					return -1
				}
				return 1
			}
			return 0
		})
		for _, m := range matches {
			if !slices.Contains(p.Codes, m.code) {
				p.Codes = append(p.Codes, m.code)
			}
		}
		p.Code = p.Codes[0]
		markUsed(toks, matches[0].start, matches[0].end)
	}

	// 3. keywords, questions, negation (phrase match on the lowercase text with word boundaries)
	claimKW := opts.ClaimKeywords
	if claimKW == nil {
		claimKW = DefaultClaimKeywords
	}
	priceKW := opts.PriceKeywords
	if priceKW == nil {
		priceKW = DefaultPriceKeywords
	}
	if kw, ok := findPhrase(lower, claimKW); ok {
		p.Keyword = kw
		markPhrase(toks, lower, kw)
	}
	if kw, ok := findPhrase(lower, priceKW); ok {
		p.Question = true
		markPhrase(toks, lower, kw)
	}
	if strings.ContainsAny(lower, "?？") {
		p.Question = true
	}
	for i := range toks {
		t := &toks[i]
		if t.used || t.kind != tWord {
			continue
		}
		if negationWords[t.text] {
			p.Negated = true
			t.used = true
		}
	}
	// "don't" tokenizes as don ' t
	if strings.Contains(lower, "don't") || strings.Contains(lower, "don’t") || strings.Contains(lower, "do not") {
		p.Negated = true
	}

	// 4. sizes, colours, bare numbers
	extractAttributes(toks, lower, &p)

	// 5. intent: questions never lock stock; a claim keyword with a code wins over a question mark
	// ("A12 nibo?"), a keyword without a code does not ("order korbo kivabe?" is a question).
	claimSignal := p.Code != "" || p.Keyword != "" || p.QtyExplicit
	_, priceWord := findPhrase(lower, priceKW)
	switch {
	case p.Negated && !p.Question:
		p.Intent = IntentNone
	case p.Question && (p.Keyword == "" || p.Code == ""):
		p.Intent = IntentPrice
	case claimSignal:
		p.Intent = IntentClaim
	default:
		p.Intent = IntentNone
	}
	if p.Intent == IntentPrice && p.Code == "" && p.Keyword == "" && !priceWord {
		// a bare "?" without a code or a price word is chatter ("ki obostha?"), not a price question
		p.Intent = IntentNone
	}
	return p
}

// extractQty finds an explicit quantity marker and marks its tokens used. The first marker wins.
func extractQty(toks []token) (int, bool) {
	adjacent := func(a, b token) bool { return a.end == b.start }
	for i := range toks {
		t := toks[i]
		if t.used {
			continue
		}
		switch t.kind {
		case tWord:
			// x2 / × 2 / qty 2
			if (t.text == "x" || t.text == "qty" || t.text == "quantity" || t.text == "পরিমাণ") && i+1 < len(toks) &&
				toks[i+1].kind == tNum && len(toks[i+1].text) <= 3 && !(i+2 < len(toks) && adjacent(toks[i+1], toks[i+2]) && toks[i+2].kind == tWord) {
				if t.text == "x" && i > 0 && adjacent(toks[i-1], t) && toks[i-1].kind == tWord {
					continue // part of a word
				}
				n, _ := strconv.Atoi(toks[i+1].text)
				if n > 0 {
					toks[i].used, toks[i+1].used = true, true
					return n, true
				}
			}
			if n, ok := numberWords[t.text]; ok {
				toks[i].used = true
				return n, true
			}
			if n, ok := numberStems[t.text]; ok && i+1 < len(toks) && toks[i+1].kind == tWord &&
				(toks[i+1].text == "ta" || toks[i+1].text == "টা" || toks[i+1].text == "ti" || toks[i+1].text == "টি") {
				toks[i].used, toks[i+1].used = true, true
				return n, true
			}
		case tSym:
			if (t.text == "×" || t.text == "*") && i+1 < len(toks) && toks[i+1].kind == tNum && len(toks[i+1].text) <= 3 {
				n, _ := strconv.Atoi(toks[i+1].text)
				if n > 0 {
					toks[i].used, toks[i+1].used = true, true
					return n, true
				}
			}
		case tNum:
			if len(t.text) > 3 || (i > 0 && adjacent(toks[i-1], t) && toks[i-1].kind == tWord) {
				continue // part of a code ("a12") or too long
			}
			if i+1 < len(toks) && toks[i+1].kind == tWord && qtySuffixes[toks[i+1].text] {
				suf := toks[i+1]
				// "2x" must not be followed by a number ("2x2" is handled by the x rule on the next pass)
				if suf.text == "x" && i+2 < len(toks) && toks[i+2].kind == tNum {
					continue
				}
				// the suffix must end the word: "2টাকা" (2 taka) is a price, not a quantity
				if suf.text == "x" && !adjacent(t, suf) {
					continue
				}
				n, _ := strconv.Atoi(t.text)
				if n > 0 {
					toks[i].used, toks[i+1].used = true, true
					return n, true
				}
			}
		}
	}
	return 0, false
}

func overlapsUsed(toks []token, start, end int) bool {
	for _, t := range toks {
		if t.used && t.start < end && start < t.end {
			return true
		}
	}
	return false
}

func markUsed(toks []token, start, end int) {
	for i := range toks {
		if toks[i].start < end && start < toks[i].end {
			toks[i].used = true
		}
	}
}

// findCodes scans s with re, enforcing boundaries and skipping matches over quantity markers.
// strict (the default pattern) also rejects spaced candidates whose prefix reads as an ordinary word
// ("hey 65", "dam 650", "ok 2"); a merchant's own pattern is trusted as written.
func findCodes(s string, re *regexp.Regexp, toks []token, strict bool) []codeMatch {
	var out []codeMatch
	pos := 0
	for pos < len(s) && len(out) < 8 {
		loc := re.FindStringSubmatchIndex(s[pos:])
		if loc == nil {
			break
		}
		start, end := pos+loc[0], pos+loc[1]
		reject := end == start
		if !reject && start > 0 {
			r, _ := utf8.DecodeLastRuneInString(s[:start])
			reject = isAlnum(r)
		}
		if !reject && end < len(s) {
			r, _ := utf8.DecodeRuneInString(s[end:])
			reject = unicode.IsDigit(r)
		}
		if !reject {
			reject = overlapsUsed(toks, start, end)
		}
		var raw strings.Builder
		if !reject {
			if re.NumSubexp() == 0 {
				raw.WriteString(s[start:end])
			} else {
				for g := 1; g <= re.NumSubexp(); g++ {
					if a, b := loc[2*g], loc[2*g+1]; a >= 0 && b >= a {
						raw.WriteString(s[pos+a : pos+b])
					}
				}
			}
		}
		code := NormalizeCode(raw.String())
		tight := !strings.ContainsAny(s[start:end], " \t")
		if !reject && !tight && (spacedFalsePositive(code) || (strict && spacedWord(code))) {
			reject = true // "M 2", "XL 3": a size and a number, not code M2; "hey 65": a word and a number
		}
		if reject || code == "" || len(code) > 24 {
			_, w := utf8.DecodeRuneInString(s[start:])
			if w == 0 {
				w = 1
			}
			pos = start + w
			continue
		}
		out = append(out, codeMatch{code: code, start: start, end: end, tight: tight})
		pos = end
	}
	return out
}

// spacedFalsePositive reports a spaced code candidate whose letter prefix is really a size, colour or
// quantity word ("M 2", "XL 3", "x 2", "qty 2").
func spacedFalsePositive(code string) bool {
	i := 0
	for i < len(code) && code[i] >= 'A' && code[i] <= 'Z' {
		i++
	}
	letters := strings.ToLower(code[:i])
	if letters == "" {
		return false
	}
	_, size := sizeWords[letters]
	_, color := colorWords[letters]
	_, unit := kidSizeUnits[letters]
	return size || color || unit || qtySuffixes[letters] || letters == "qty" || letters == "no"
}

// spacedChatWords are common two-letter chat words that, followed by a space and a number, are not a code.
var spacedChatWords = map[string]bool{
	"hi": true, "ok": true, "ki": true, "ar": true, "er": true, "ei": true, "oi": true, "ta": true, "to": true,
	"re": true, "is": true, "it": true, "in": true, "on": true, "at": true, "of": true, "me": true, "my": true,
	"we": true, "so": true, "go": true, "do": true, "be": true, "by": true, "up": true, "or": true, "an": true,
	"am": true, "pm": true, "tk": true, "rs": true, "vi": true, "bh": true, "ji": true, "ha": true, "jo": true,
}

// spacedWord reports a spaced default-pattern candidate whose letters form a word rather than a code
// prefix: three letters ("hey 65", "dam 650") or a common two-letter chat word ("ok 2", "tk 500").
// "A 12" and "AB 12" stay codes; "HEY65" / "HEY-65" written tight still are.
func spacedWord(code string) bool {
	i := 0
	for i < len(code) && code[i] >= 'A' && code[i] <= 'Z' {
		i++
	}
	letters := strings.ToLower(code[:i])
	return len(letters) >= 3 || spacedChatWords[letters]
}

// findPhrase reports the first phrase of list found in lower at word boundaries (multi-word phrases allowed).
func findPhrase(lower string, list []string) (string, bool) {
	for _, kw := range list {
		_, k := normalizeText(strings.TrimSpace(kw))
		if k == "" {
			continue
		}
		from := 0
		for from < len(lower) {
			i := strings.Index(lower[from:], k)
			if i < 0 {
				break
			}
			i += from
			j := i + len(k)
			okL := i == 0
			if !okL {
				r, _ := utf8.DecodeLastRuneInString(lower[:i])
				okL = !isAlnum(r)
			}
			okR := j == len(lower)
			if !okR {
				r, _ := utf8.DecodeRuneInString(lower[j:])
				okR = !isAlnum(r)
			}
			if okL && okR {
				return kw, true
			}
			from = i + 1
		}
	}
	return "", false
}

func markPhrase(toks []token, lower, kw string) {
	_, k := normalizeText(strings.TrimSpace(kw))
	if i := strings.Index(lower, k); i >= 0 {
		markUsed(toks, i, i+len(k))
	}
}

// extractAttributes reads sizes, colours and bare numbers from unused tokens.
func extractAttributes(toks []token, lower string, p *Parsed) {
	adjacent := func(a, b token) bool { return a.end == b.start }
	// two-word colours first
	for _, two := range []string{"navy blue", "sky blue", "off white", "chai rong"} {
		if strings.Contains(lower, two) && p.Color == "" {
			switch two {
			case "navy blue":
				p.Color = "navy"
			case "sky blue":
				p.Color = "sky blue"
			case "off white":
				p.Color = "off white"
			case "chai rong":
				p.Color = "grey"
			}
			if i := strings.Index(lower, two); i >= 0 {
				markUsed(toks, i, i+len(two))
			}
		}
	}
	for i := 0; i < len(toks); i++ {
		t := &toks[i]
		if t.used {
			continue
		}
		switch t.kind {
		case tWord:
			if sizePrefixes[t.text] && i+1 < len(toks) && !toks[i+1].used && p.Size == "" {
				nx := &toks[i+1]
				if nx.kind == tNum && i+2 < len(toks) && adjacent(*nx, toks[i+2]) && toks[i+2].kind == tWord {
					p.Size = nx.text + strings.ToUpper(toks[i+2].text) // size 2xl / size 4y
					if u, ok := kidSizeUnits[toks[i+2].text]; ok {
						p.Size = nx.text + u
					}
					t.used, nx.used, toks[i+2].used = true, true, true
				} else {
					p.Size = strings.ToUpper(nx.text)
					if sw, ok := sizeWords[nx.text]; ok {
						p.Size = sw
					}
					t.used, nx.used = true, true
				}
				continue
			}
			if t.text == "free" && i+1 < len(toks) && toks[i+1].text == "size" && p.Size == "" {
				p.Size = "FREE"
				t.used, toks[i+1].used = true, true
				continue
			}
			if sw, ok := sizeWords[t.text]; ok && p.Size == "" && t.text != "free" {
				if len(t.text) == 1 && i > 0 && adjacent(toks[i-1], *t) && (toks[i-1].text == "'" || toks[i-1].text == "’") {
					continue // "it's", "let's"
				}
				p.Size = sw
				t.used = true
				continue
			}
			if c, ok := colorWords[t.text]; ok && p.Color == "" {
				p.Color = c
				t.used = true
				continue
			}
		case tNum:
			n, err := strconv.Atoi(t.text)
			if err != nil || len(t.text) > 4 {
				continue
			}
			// 2xl / 3xl, 4y / 6m (kids)
			if i+1 < len(toks) && adjacent(*t, toks[i+1]) && toks[i+1].kind == tWord && !toks[i+1].used {
				u := toks[i+1].text
				if u == "xl" && n >= 2 && n <= 5 && p.Size == "" {
					p.Size = strings.Repeat("X", n) + "L"
					t.used, toks[i+1].used = true, true
					continue
				}
				if k, ok := kidSizeUnits[u]; ok && p.Size == "" && n > 0 && n <= 36 {
					p.Size = t.text + k
					t.used, toks[i+1].used = true, true
					continue
				}
			}
			if i > 0 && adjacent(toks[i-1], *t) && toks[i-1].kind == tWord {
				continue // tail of an unrecognised code-like word
			}
			if n > 0 && len(p.Numbers) < 4 {
				p.Numbers = append(p.Numbers, n)
				t.used = true
			}
		}
	}
}

// detectLanguage returns "bn" when the comment uses Bangla script or common Banglish words, else "en".
func detectLanguage(lower string, toks []token) string {
	for _, r := range lower {
		if r >= 0x0980 && r <= 0x09FF {
			return "bn"
		}
	}
	for _, t := range toks {
		if t.kind == tWord && banglishMarkers[t.text] {
			return "bn"
		}
	}
	return "en"
}
