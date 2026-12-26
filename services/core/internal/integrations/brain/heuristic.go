// Owned by module closer. Consumers must not edit; request changes from the owner.

package brain

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Heuristic is the local, deterministic fallback brain (no I/O). It is
// deliberately simple: language by Unicode range + a Banglish lexicon, BD
// phone extraction, keyword intents with conversation context
// (context.awaiting / previous_intent, like owletly-brain), template replies
// grounded only in the given facts (owletly-brain's facts schema: flat keys
// plus nested "product" / "order"), hashed embeddings and a template Bengali
// voice script.
type Heuristic struct{}

// NewHeuristic returns the fallback brain.
func NewHeuristic() *Heuristic { return &Heuristic{} }

var banglishWords = map[string]bool{
	"ami": true, "apni": true, "apnar": true, "amar": true, "koto": true, "dam": true, "daam": true, "ache": true,
	"ase": true, "chai": true, "korbo": true, "nibo": true, "nebo": true, "kinbo": true, "vai": true, "bhai": true,
	"apu": true, "kemon": true, "taka": true, "tk": true, "dilam": true, "din": true, "den": true, "hobe": true,
	"kobe": true, "pabo": true, "na": true, "ji": true, "jee": true, "thik": true, "kivabe": true,
	"ekta": true, "duita": true, "ta": true, "bolen": true, "bolben": true, "achen": true, "bhaiya": true,
	"lagbe": true, "korte": true, "kore": true, "dite": true, "parben": true, "salam": true, "er": true,
	"koren": true, "korun": true, "dhonnobad": true, "kothay": true, "ekhon": true, "ar": true,
}

var (
	bdPhoneRe = regexp.MustCompile(`(?:\+?88)?0?1[3-9]\d{8}`)
	// product codes like A2, A12, #A12, DT-12, P102b (canonical: no separators, upper case, as owletly-brain)
	codeRe      = regexp.MustCompile(`(?i)(?:^|[^a-z0-9#])#?([a-z]{1,3})-?(\d{1,5})([a-z]?)(?:[^a-z0-9]|$)`)
	qtyRe       = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(\d{1,3})\s*(?:ta|ti|to|pcs|pc|piece|pieces|টা|টি)(?:[^a-z0-9]|$)|(?:qty|quantity|পরিমাণ)\s*[:=]?\s*(\d{1,3})`)
	namedSizeRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])([2-5]xl|xxxl|xxl|xl|xs)(?:[^a-z0-9]|$)`)
	cuedSizeRe  = regexp.MustCompile(`(?i)(?:size|saiz|সাইজ)\s*(?:holo|hocche|is|ta|টা)?\s*[:=\-]?\s*([sml]|[2-5]xl|xxxl|xxl|xl|xs|\d{2})(?:[^a-z0-9]|$)|(?:^|[^a-z0-9])([sml]|\d{2})\s*(?:size|saiz|সাইজ)`)
	addrCueRe   = regexp.MustCompile(`(?i)\b(road|rd|house|flat|bari|basha|thana|upazila|sector|block|lane|para|bazar|village|gram|holding|avenue|r/a)\b|রোড|বাড়ি|বাসা|থানা|উপজেলা|গ্রাম|সেক্টর|ব্লক`)
	wordSplitRe = regexp.MustCompile(`[^\p{L}\p{N}]+`)
)

var codeExcludedPrefixes = map[string]bool{"x": true, "tk": true, "ta": true, "ti": true, "to": true, "pc": true, "pcs": true,
	"no": true, "rs": true, "bdt": true, "rd": true, "h": true, "s": true, "m": true, "l": true, "xl": true, "xs": true, "xxl": true,
	"v": true, "vs": true, "am": true, "pm": true, "kg": true, "gm": true, "cm": true, "mm": true, "in": true, "st": true, "nd": true,
	"rd2": true, "th": true, "ft": true}

var districts = map[string]string{
	"dhaka": "Dhaka", "ঢাকা": "Dhaka", "chattogram": "Chattogram", "chittagong": "Chattogram", "ctg": "Chattogram",
	"চট্টগ্রাম": "Chattogram", "sylhet": "Sylhet", "সিলেট": "Sylhet", "rajshahi": "Rajshahi", "রাজশাহী": "Rajshahi",
	"khulna": "Khulna", "খুলনা": "Khulna", "barishal": "Barishal", "barisal": "Barishal", "বরিশাল": "Barishal",
	"rangpur": "Rangpur", "রংপুর": "Rangpur", "mymensingh": "Mymensingh", "ময়মনসিংহ": "Mymensingh",
	"gazipur": "Gazipur", "গাজীপুর": "Gazipur", "narayanganj": "Narayanganj", "নারায়ণগঞ্জ": "Narayanganj",
	"cumilla": "Cumilla", "comilla": "Cumilla", "কুমিল্লা": "Cumilla", "bogura": "Bogura", "bogra": "Bogura",
	"বগুড়া": "Bogura", "cox's bazar": "Cox's Bazar", "coxsbazar": "Cox's Bazar", "jessore": "Jashore", "jashore": "Jashore",
	"tangail": "Tangail", "টাঙ্গাইল": "Tangail", "noakhali": "Noakhali", "নোয়াখালী": "Noakhali", "feni": "Feni", "ফেনী": "Feni",
	"pabna": "Pabna", "পাবনা": "Pabna", "dinajpur": "Dinajpur", "দিনাজপুর": "Dinajpur", "kushtia": "Kushtia", "কুষ্টিয়া": "Kushtia",
}

var colors = map[string]string{
	"red": "red", "লাল": "red", "lal": "red", "blue": "blue", "নীল": "blue", "nil": "blue", "black": "black",
	"কালো": "black", "kalo": "black", "white": "white", "সাদা": "white", "sada": "white", "green": "green",
	"সবুজ": "green", "sobuj": "green", "pink": "pink", "গোলাপি": "pink", "golapi": "pink", "yellow": "yellow", "হলুদ": "yellow",
	"holud": "yellow", "maroon": "maroon", "merun": "maroon", "navy": "navy", "grey": "grey", "gray": "grey", "ash": "grey",
	"orange": "orange", "komola": "orange", "purple": "purple", "beguni": "purple", "brown": "brown", "golden": "golden",
}

var sizeWords = map[string]string{"small": "S", "medium": "M", "large": "L", "choto": "S", "majhari": "M", "boro": "L"}

var numberWords = map[string]int{"ekta": 1, "ekti": 1, "one": 1, "duita": 2, "duto": 2, "duti": 2, "two": 2, "tinta": 3,
	"tinti": 3, "three": 3, "charta": 4, "four": 4, "pachta": 5, "five": 5, "একটা": 1, "একটি": 1, "দুইটা": 2, "দুটো": 2, "দুটি": 2, "তিনটা": 3}

var (
	yesWords = []string{"ha", "haa", "hya", "hae", "ji", "jee", "jii", "yes", "yeah", "yep", "ok", "okay", "confirm", "confirmed",
		"thik ache", "done", "sure", "korun", "koren", "kore din", "হ্যাঁ", "হা", "জি", "জ্বি", "ঠিক আছে", "কনফার্ম", "করেন", "করুন"}
	noWords = []string{"na", "no", "nah", "nope", "lagbe na", "thak", "cancel", "না", "লাগবে না", "থাক", "বাতিল"}
)

type intentRule struct {
	intent string
	words  []string
}

// Ordered by priority (first match wins, except weak confirmations — see Understand).
var intentRules = []intentRule{
	{IntentHumanHandoff, []string{"human", "agent", "manush", "মানুষ", "representative", "call me", "kotha bolte", "manager", "owner"}},
	{IntentCancelOrder, []string{"cancel", "batil", "বাতিল", "lagbe na", "লাগবে না"}},
	{IntentComplaint, []string{"complain", "complaint", "problem", "kharap", "খারাপ", "অভিযোগ", "fraud", "damaged", "vul", "ভুল", "wrong", "chera", "ছেঁড়া", "refund", "fake"}},
	{IntentOrderStatus, []string{"status", "tracking", "kobe pabo", "কবে পাব", "delivery kobe", "parcel kothay", "where is my", "order kothay", "pai nai", "পাইনি"}},
	{IntentConfirmOrder, []string{"confirm", "কনফার্ম", "thik ache", "ঠিক আছে", "yes", "ji", "জি", "হ্যাঁ", "ha", "okay", "ok"}},
	{IntentOrderIntent, []string{"order", "অর্ডার", "nibo", "nebo", "নিব", "নেব", "kinbo", "কিনব", "buy", "chai", "চাই", "lagbe", "লাগবে", "pathan", "pathaben"}},
	{IntentPriceInquiry, []string{"price", "dam", "daam", "দাম", "koto", "কত", "cost", "rate", "taka", "টাকা", "prize"}},
	{IntentAvailability, []string{"available", "stock", "ache", "আছে", "ase", "pawa jabe", "পাওয়া যাবে", "hobe"}},
	{IntentGreeting, []string{"hi", "hello", "hey", "salam", "assalamu", "assalamualaikum", "আসসালামু", "সালাম", "হ্যালো", "good morning", "nomoskar"}},
	{IntentProductInquiry, []string{"details", "detail", "fabric", "material", "size", "color", "colour", "ki ache", "collection", "picture", "pic", "chobi", "ছবি", "new", "notun", "eta", "eita"}},
	{IntentSmalltalk, []string{"thanks", "thank you", "dhonnobad", "ধন্যবাদ", "how are you", "kemon achen", "কেমন আছেন", "bye", "allah hafez"}},
}

var weakConfirm = map[string]bool{"ji": true, "জি": true, "ha": true, "ok": true, "okay": true, "yes": true, "হ্যাঁ": true}

func toASCIIDigits(s string) string {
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

// DetectLanguage returns bn | en | banglish | mixed.
func DetectLanguage(text string) string {
	var bn, latin int
	for _, r := range text {
		switch {
		case r >= 0x0980 && r <= 0x09FF:
			bn++
		case r < 128 && unicode.IsLetter(r):
			latin++
		}
	}
	if bn == 0 && latin == 0 {
		return LangBanglish
	}
	total := float64(bn + latin)
	if float64(bn)/total >= 0.8 {
		return LangBengali
	}
	if float64(bn)/total > 0.2 {
		return LangMixed
	}
	hits := 0
	for _, w := range wordSplitRe.Split(strings.ToLower(text), -1) {
		if banglishWords[w] {
			hits++
		}
	}
	if hits > 0 {
		return LangBanglish
	}
	return LangEnglish
}

// ExtractPhone returns the first BD mobile number as E.164 (+8801XXXXXXXXX) or "".
func ExtractPhone(text string) string {
	t := toASCIIDigits(text)
	t = strings.NewReplacer(" ", "", "-", "", ".", "", "(", "", ")", "").Replace(t)
	m := bdPhoneRe.FindString(t)
	if m == "" {
		return ""
	}
	digits := strings.TrimPrefix(m, "+")
	digits = strings.TrimPrefix(digits, "88")
	if !strings.HasPrefix(digits, "0") {
		digits = "0" + digits
	}
	if len(digits) != 11 {
		return ""
	}
	return "+88" + digits
}

// ExtractProductCodes returns canonical product codes ("A2", "A12B") in order of appearance.
func ExtractProductCodes(text string) []string {
	norm := bdPhoneRe.ReplaceAllString(toASCIIDigits(text), " ")
	out := []string{}
	seen := map[string]bool{}
	// overlapping matches: scan with a sliding start because the regex consumes the delimiter
	for i := 0; i < len(norm); {
		loc := codeRe.FindStringSubmatchIndex(norm[i:])
		if loc == nil {
			break
		}
		prefix := strings.ToLower(norm[i+loc[2] : i+loc[3]])
		digits := norm[i+loc[4] : i+loc[5]]
		suffix := norm[i+loc[6] : i+loc[7]]
		next := i + loc[5]
		if next <= i {
			next = i + 1
		}
		i = next
		if codeExcludedPrefixes[prefix] {
			continue
		}
		code := strings.ToUpper(prefix + digits + suffix)
		if !seen[code] {
			seen[code] = true
			out = append(out, code)
		}
	}
	return out
}

// lookupTerm returns the value of the earliest term (by position in text) found.
func lookupTerm(table map[string]string, lower string, tokens map[string]bool) string {
	best, bestPos := "", -1
	for w, v := range table {
		if isASCII(w) && !strings.Contains(w, " ") && !tokens[w] {
			continue
		}
		pos := strings.Index(lower, w)
		if pos < 0 {
			continue
		}
		if bestPos < 0 || pos < bestPos || (pos == bestPos && v < best) {
			best, bestPos = v, pos
		}
	}
	return best
}

func containsWord(lower string, words []string, tokens map[string]bool) bool {
	for _, w := range words {
		if strings.Contains(w, " ") || !isASCII(w) {
			if strings.Contains(lower, w) {
				return true
			}
			continue
		}
		if tokens[w] {
			return true
		}
	}
	return false
}

func matchedWords(lower string, words []string, tokens map[string]bool) []string {
	var out []string
	for _, w := range words {
		if containsWord(lower, []string{w}, tokens) {
			out = append(out, w)
		}
	}
	return out
}

func isASCII(s string) bool {
	for _, r := range s {
		if r >= 128 {
			return false
		}
	}
	return true
}

func ctxString(c map[string]any, key string) string {
	if c == nil {
		return ""
	}
	if s, ok := c[key].(string); ok {
		return strings.ToLower(strings.TrimSpace(s))
	}
	return ""
}

// extractSize finds a size: named sizes anywhere (XL, XXL, 2XL), single letters
// and numbers only with a "size" cue or when the agent asked for a size.
func extractSize(lower string, tokens map[string]bool, awaitingSize bool) string {
	if m := cuedSizeRe.FindStringSubmatch(lower); m != nil {
		v := m[1]
		if v == "" {
			v = m[2]
		}
		return strings.ToUpper(v)
	}
	if m := namedSizeRe.FindStringSubmatch(lower); m != nil {
		return strings.ToUpper(m[1])
	}
	for w, v := range sizeWords {
		if tokens[w] {
			return v
		}
	}
	if awaitingSize {
		for _, w := range []string{"s", "m", "l"} {
			if tokens[w] {
				return strings.ToUpper(w)
			}
		}
		for t := range tokens {
			if n, err := strconv.Atoi(t); err == nil && n >= 26 && n <= 56 {
				return t
			}
		}
	}
	return ""
}

func extractQuantity(lower string, tokens map[string]bool, awaitingQty bool) *int {
	if m := qtyRe.FindStringSubmatch(lower); m != nil {
		v := m[1]
		if v == "" {
			v = m[2]
		}
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return &n
		}
	}
	for w, n := range numberWords {
		if (isASCII(w) && tokens[w]) || (!isASCII(w) && strings.Contains(lower, w)) {
			n := n
			return &n
		}
	}
	if awaitingQty {
		for t := range tokens {
			if n, err := strconv.Atoi(t); err == nil && n > 0 && n < 100 {
				return &n
			}
		}
	}
	return nil
}

// Understand implements Client. Context keys (as owletly-brain): previous_intent,
// awaiting (phone|address|confirmation|cancel_confirmation|quantity|size|color|name), language.
func (h *Heuristic) Understand(_ context.Context, req UnderstandRequest) (Understanding, error) {
	text := strings.TrimSpace(req.Text)
	norm := strings.Join(strings.Fields(toASCIIDigits(text)), " ")
	lower := strings.ToLower(norm)
	tokens := map[string]bool{}
	for _, w := range wordSplitRe.Split(lower, -1) {
		if w != "" {
			tokens[w] = true
		}
	}
	awaiting := ctxString(req.Context, "awaiting")
	u := Understanding{Language: DetectLanguage(text), NormalizedText: norm, Intent: IntentUnknown, Confidence: 0.3,
		Entities: Entities{ProductCodes: []string{}}, Sentiment: Sentiment{Label: "neutral"}, Provider: ProviderHeuristic}
	if req.LocaleHint != "" && u.Language == LangBanglish && req.LocaleHint == LangEnglish {
		u.Language = LangEnglish
	}
	u.Entities.Phone = ExtractPhone(text)
	withoutPhone := bdPhoneRe.ReplaceAllString(norm, " ")
	u.Entities.ProductCodes = ExtractProductCodes(withoutPhone)
	u.Entities.Quantity = extractQuantity(strings.ToLower(withoutPhone), tokens, awaiting == "quantity")
	u.Entities.Size = extractSize(lower, tokens, awaiting == "size")
	u.Entities.Color = lookupTerm(colors, lower, tokens)
	u.Entities.District = lookupTerm(districts, lower, tokens)
	if addrCueRe.MatchString(norm) || (awaiting == "address" && len(tokens) >= 2 && u.Entities.Phone == "") {
		u.Entities.Address = strings.TrimSpace(bdPhoneRe.ReplaceAllString(norm, ""))
	}

	var matched []string
	for _, rule := range intentRules {
		if containsWord(lower, rule.words, tokens) {
			matched = append(matched, rule.intent)
		}
	}
	if len(matched) > 0 {
		u.Intent, u.Confidence = matched[0], 0.6
		// "ji, order korbo" — a weak yes is not a confirmation when a stronger intent is present
		// and nothing is awaiting confirmation.
		if u.Intent == IntentConfirmOrder && awaiting != "confirmation" && awaiting != "cancel_confirmation" {
			strong := false
			for _, w := range matchedWords(lower, intentRules[4].words, tokens) {
				if !weakConfirm[w] {
					strong = true
				}
			}
			if !strong && len(matched) > 1 {
				u.Intent = matched[1]
			}
		}
	}
	// context: the agent asked a question
	switch awaiting {
	case "confirmation", "cancel_confirmation":
		if containsWord(lower, noWords, tokens) && u.Intent != IntentOrderStatus && u.Intent != IntentComplaint {
			u.Intent, u.Confidence = IntentCancelOrder, 0.7
			if awaiting == "cancel_confirmation" { // "na" to "cancel?" = keep the order
				u.Intent, u.Confidence = IntentSmalltalk, 0.6
			}
		} else if containsWord(lower, yesWords, tokens) && (u.Intent == IntentConfirmOrder || u.Intent == IntentUnknown ||
			u.Intent == IntentOrderIntent || u.Intent == IntentSmalltalk || u.Intent == IntentGreeting) {
			u.Intent, u.Confidence = IntentConfirmOrder, 0.85
		}
	case "size", "color", "quantity":
		if (u.Entities.Size != "" || u.Entities.Color != "" || u.Entities.Quantity != nil) &&
			(u.Intent == IntentUnknown || u.Intent == IntentAvailability || u.Intent == IntentProductInquiry || u.Intent == IntentConfirmOrder) {
			u.Intent, u.Confidence = IntentOrderIntent, 0.75
		}
	case "phone":
		if u.Entities.Phone != "" && u.Intent != IntentCancelOrder && u.Intent != IntentComplaint {
			u.Intent, u.Confidence = IntentProvidePhone, 0.85
		}
	case "address":
		if u.Entities.Address != "" && (u.Intent == IntentUnknown || u.Intent == IntentProductInquiry || u.Intent == IntentAvailability ||
			u.Intent == IntentGreeting || u.Intent == IntentConfirmOrder) {
			u.Intent, u.Confidence = IntentProvideAddress, 0.75
		}
	}
	switch {
	case u.Entities.Address != "" && (u.Intent == IntentUnknown || u.Intent == IntentProductInquiry):
		u.Intent, u.Confidence = IntentProvideAddress, 0.55
	case u.Entities.Phone != "" && (u.Intent == IntentUnknown || len(tokens) <= 3):
		u.Intent, u.Confidence = IntentProvidePhone, 0.7
	case u.Intent == IntentUnknown && len(u.Entities.ProductCodes) > 0:
		u.Intent, u.Confidence = IntentProductInquiry, 0.55
	case u.Intent == IntentUnknown && (u.Entities.Size != "" || u.Entities.Color != "") && ctxString(req.Context, "previous_intent") != "":
		u.Intent, u.Confidence = IntentAvailability, 0.5
	}
	if u.Intent == IntentComplaint {
		u.Sentiment = Sentiment{Label: "negative", Score: -0.6}
	} else if tokens["thanks"] || tokens["dhonnobad"] || strings.Contains(lower, "ধন্যবাদ") {
		u.Sentiment = Sentiment{Label: "positive", Score: 0.6}
	}
	return u, nil
}

// --- replies -----------------------------------------------------------------------------------

func factString(f map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := f[k]; ok && v != nil {
			if _, isMap := v.(map[string]any); isMap {
				continue
			}
			if _, isList := v.([]any); isList {
				continue
			}
			if s := strings.TrimSpace(fmt.Sprint(v)); s != "" {
				return s
			}
		}
	}
	return ""
}

func factMinor(f map[string]any, key string) (int64, bool) {
	switch v := f[key].(type) {
	case int:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		return int64(v), true
	case string:
		n, err := strconv.ParseInt(v, 10, 64)
		return n, err == nil
	}
	return 0, false
}

func factBool(f map[string]any, keys ...string) (bool, bool) {
	for _, k := range keys {
		if b, ok := f[k].(bool); ok {
			return b, true
		}
	}
	return false, false
}

func factList(f map[string]any, key string) []string {
	switch v := f[key].(type) {
	case []string:
		return v
	case []any:
		var out []string
		for _, x := range v {
			if s := strings.TrimSpace(fmt.Sprint(x)); s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		var out []string
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out
	}
	return nil
}

func factMaps(f map[string]any, key string) []map[string]any {
	switch v := f[key].(type) {
	case []map[string]any:
		return v
	case []any:
		var out []map[string]any
		for _, x := range v {
			if m, ok := x.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	return nil
}

// FormatTaka renders paisa as ৳1,23,456 (Indian grouping; paisa shown only when not whole).
func FormatTaka(minor int64) string { return formatTaka(minor) }

func formatTaka(minor int64) string {
	neg := minor < 0
	if neg {
		minor = -minor
	}
	whole, frac := minor/100, minor%100
	d := strconv.FormatInt(whole, 10)
	if len(d) > 3 {
		head, tail := d[:len(d)-3], d[len(d)-3:]
		var parts []string
		for len(head) > 2 {
			parts = append([]string{head[len(head)-2:]}, parts...)
			head = head[:len(head)-2]
		}
		if head != "" {
			parts = append([]string{head}, parts...)
		}
		d = strings.Join(parts, ",") + "," + tail
	}
	s := "৳" + d
	if frac != 0 {
		s += fmt.Sprintf(".%02d", frac)
	}
	if neg {
		s = "-" + s
	}
	return s
}

// replyLang maps mixed → bn (customers writing Bengali script read Bengali).
func replyLang(l string) string {
	switch l {
	case LangBengali, LangEnglish, LangBanglish:
		return l
	case LangMixed:
		return LangBengali
	}
	return LangBanglish
}

type factView struct {
	raw     map[string]any
	product map[string]any
	order   map[string]any
}

func newFactView(f map[string]any) factView {
	if f == nil {
		f = map[string]any{}
	}
	merge := func(nested string, skip string) map[string]any {
		out := map[string]any{}
		if m, ok := f[nested].(map[string]any); ok {
			for k, v := range m {
				out[k] = v
			}
		}
		for k, v := range f {
			if k != skip {
				out[k] = v
			}
		}
		return out
	}
	return factView{raw: f, product: merge("product", ""), order: merge("order", "product")}
}

func joinList(items []string, lang string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	and := map[string]string{LangEnglish: " and ", LangBengali: " ও ", LangBanglish: " ar "}[lang]
	return strings.Join(items[:len(items)-1], ", ") + and + items[len(items)-1]
}

var missingText = map[string]map[string]string{
	LangEnglish:  {"name": "name", "phone": "phone number", "address": "full delivery address (house, road, area, district)", "size": "size", "color": "colour", "quantity": "quantity"},
	LangBengali:  {"name": "নাম", "phone": "মোবাইল নম্বর", "address": "সম্পূর্ণ ঠিকানা (বাসা, রোড, এলাকা, জেলা)", "size": "সাইজ", "color": "কালার", "quantity": "পরিমাণ"},
	LangBanglish: {"name": "naam", "phone": "mobile number", "address": "full address (basha, road, area, district)", "size": "size", "color": "color", "quantity": "koyta lagbe"},
}

// confirmedStatus are the statuses at which an order is confirmed (D-796: confirmed = ready_for_dispatch). Before it the
// customer's "yes" is received, not a confirmation: shield may still cancel the order or require an advance (BUG-0821;
// the brain's reply.py template says the same).
var confirmedStatus = map[string]bool{"ready_for_dispatch": true, "dispatched": true, "shipped": true, "in_transit": true, "delivered": true}

var statusText = map[string]map[string]string{
	LangEnglish: {"draft": "is being prepared", "pending_verification": "is being verified", "voice_confirming": "is waiting for your confirmation call",
		"advance_required": "needs an advance payment before dispatch", "ready_for_dispatch": "is packed and ready for dispatch",
		"dispatched": "has been handed to the courier", "delivered": "has been delivered", "refused": "was not accepted at delivery",
		"returned": "has been returned to us", "cancelled": "has been cancelled"},
	LangBengali: {"draft": "তৈরি হচ্ছে", "pending_verification": "যাচাই করা হচ্ছে", "voice_confirming": "আপনার কনফার্মেশন কলের অপেক্ষায়",
		"advance_required": "পাঠানোর আগে অগ্রিম পেমেন্ট দরকার", "ready_for_dispatch": "প্যাক করা হয়েছে, পাঠানোর জন্য প্রস্তুত",
		"dispatched": "কুরিয়ারে দেওয়া হয়েছে", "delivered": "ডেলিভারি হয়েছে", "refused": "ডেলিভারির সময় গ্রহণ করা হয়নি",
		"returned": "ফেরত এসেছে", "cancelled": "বাতিল করা হয়েছে"},
	LangBanglish: {"draft": "ready kora hocche", "pending_verification": "verify kora hocche", "voice_confirming": "apnar confirmation call er opekkhay",
		"advance_required": "pathanor age advance payment lagbe", "ready_for_dispatch": "pack kora hoyeche, dispatch er jonno ready",
		"dispatched": "courier e deya hoyeche", "delivered": "delivery hoye geche", "refused": "delivery te receive kora hoy nai",
		"returned": "ferot esheche", "cancelled": "cancel kora hoyeche"},
}

func pick(lang, bn, banglish, en string) string {
	switch lang {
	case LangBengali:
		return bn
	case LangEnglish:
		return en
	}
	return banglish
}

func (fv factView) label() string {
	name := factString(fv.product, "product_name", "name", "title")
	code := factString(fv.product, "product_code", "code", "sku")
	switch {
	case name != "" && code != "":
		return name + " (" + code + ")"
	case name != "":
		return name
	}
	return code
}

func (fv factView) summary(lang string) string {
	var lines []string
	for _, it := range factMaps(fv.order, "items") {
		name := factString(it, "name", "product_name")
		if name == "" {
			continue
		}
		q := ""
		if n, ok := factMinor(it, "quantity"); ok {
			q = pick(lang, fmt.Sprintf("%dটি ", n), fmt.Sprintf("%d ta ", n), fmt.Sprintf("%d × ", n))
		}
		var variant []string
		for _, k := range []string{"size", "color"} {
			if v := factString(it, k); v != "" {
				variant = append(variant, v)
			}
		}
		line := q + name
		if len(variant) > 0 {
			line += " (" + strings.Join(variant, ", ") + ")"
		}
		lines = append(lines, line)
	}
	total, hasTotal := factMinor(fv.order, "total_minor")
	if len(lines) == 0 && !hasTotal {
		return ""
	}
	text := ""
	if len(lines) > 0 {
		text = pick(lang, "অর্ডার: ", "Order: ", "Order summary: ") + joinList(lines, lang)
	}
	if hasTotal {
		t := pick(lang, "মোট "+formatTaka(total), "total "+formatTaka(total), "total "+formatTaka(total))
		if d, ok := factMinor(fv.order, "delivery_charge_minor"); ok {
			t += pick(lang, " (ডেলিভারি চার্জ "+formatTaka(d)+" সহ)", " (delivery charge "+formatTaka(d)+" soho)", " (incl. delivery "+formatTaka(d)+")")
		}
		if text == "" {
			text = t
		} else {
			text += " — " + t
		}
	}
	return text + pick(lang, "।", ".", ".")
}

func (fv factView) missing() []string {
	var out []string
	for _, m := range factList(fv.raw, "missing") {
		if _, ok := missingText[LangEnglish][m]; ok {
			out = append(out, m)
		}
	}
	return out
}

func (fv factView) nextStep(lang string) string {
	missing := fv.missing()
	if len(missing) == 0 {
		return pick(lang, "অর্ডারটি কনফার্ম করে দেব?", "Order ta confirm kore dibo?", "Shall I confirm the order?")
	}
	var names []string
	for _, m := range missing {
		names = append(names, missingText[lang][m])
	}
	items := joinList(names, lang)
	return pick(lang, "এখন আপনার "+items+" দিন।", "Ekhon apnar "+items+" din.", "Please also send your "+items+".")
}

func (fv factView) productSentences(lang string) []string {
	var parts []string
	label := fv.label()
	price, hasPrice := factMinor(fv.product, "price_minor")
	if sp, ok := factMinor(fv.product, "sale_price_minor"); ok {
		price, hasPrice = sp, true
	}
	switch {
	case hasPrice && label != "":
		parts = append(parts, pick(lang, label+" এর দাম "+formatTaka(price)+"।", label+" er dam "+formatTaka(price)+".", label+" costs "+formatTaka(price)+"."))
	case hasPrice:
		parts = append(parts, pick(lang, "দাম "+formatTaka(price)+"।", "Dam "+formatTaka(price)+".", "The price is "+formatTaka(price)+"."))
	}
	if lp, ok := factMinor(fv.product, "list_price_minor"); ok && hasPrice && lp > price {
		parts = append(parts, pick(lang, "নিয়মিত দাম "+formatTaka(lp)+"।", "Regular dam "+formatTaka(lp)+".", "Regular price "+formatTaka(lp)+"."))
	}
	if ev := factString(fv.product, "event_name"); ev != "" && hasPrice {
		parts = append(parts, pick(lang, "("+ev+" অফার)", "("+ev+" offer)", "("+ev+" offer)"))
	}
	if sizes := factList(fv.product, "sizes"); len(sizes) > 0 {
		parts = append(parts, pick(lang, "সাইজ: ", "Size: ", "Sizes: ")+strings.Join(sizes, ", ")+pick(lang, "।", ".", "."))
	}
	if cs := factList(fv.product, "colors"); len(cs) > 0 {
		parts = append(parts, pick(lang, "কালার: ", "Color: ", "Colours: ")+strings.Join(cs, ", ")+pick(lang, "।", ".", "."))
	}
	if pre, ok := factBool(fv.product, "pre_order"); ok && pre {
		parts = append(parts, pick(lang, "এটি প্রি-অর্ডারে পাওয়া যাচ্ছে।", "Eta pre-order e pawa jacche.", "It's available as a pre-order."))
	} else if in, ok := factBool(fv.product, "in_stock", "available"); ok {
		if in {
			parts = append(parts, pick(lang, "স্টকে আছে।", "Stock e ache.", "It's in stock."))
		} else {
			parts = append(parts, pick(lang, "দুঃখিত, এখন স্টকে নেই।", "Sorry, ekhon stock e nei.", "Sorry, it's out of stock right now."))
		}
	}
	return parts
}

// Reply implements Client. Prices, stock, links and order facts are stated only when present in Facts.
func (h *Heuristic) Reply(_ context.Context, req ReplyRequest) (Reply, error) {
	fv := newFactView(req.Facts)
	lang := replyLang(req.Language)
	who := factString(fv.raw, "customer_name")
	shop := factString(req.Persona, "shop_name")
	if shop == "" {
		shop = factString(fv.raw, "shop_name")
	}
	msg := strings.ToLower(req.Message)
	sp := func(s string) string {
		if s == "" {
			return ""
		}
		return " " + s
	}
	num := ""
	if n := factString(fv.order, "order_number", "number"); n != "" {
		num = " " + n
	}
	status := strings.ToLower(factString(fv.order, "status", "order_status"))
	var text string
	switch req.Intent {
	case IntentGreeting:
		word := pick(lang, "হ্যালো", "Hello", "Hello")
		if strings.Contains(msg, "salam") || strings.Contains(msg, "সালাম") || strings.Contains(msg, "assalam") {
			word = pick(lang, "ওয়ালাইকুম আসসালাম", "Walaikum assalam", "Wa alaikum assalam")
		}
		welcome := ""
		if shop != "" {
			stop := "." // a shop name that already ends a sentence ("Dhaka Threads Ltd.") takes no second full stop
			if strings.HasSuffix(shop, ".") || strings.HasSuffix(shop, "!") || strings.HasSuffix(shop, "?") {
				stop = ""
			}
			welcome = pick(lang, " "+shop+"-এ আপনাকে স্বাগতম।", " "+shop+" e apnake swagotom.", " Welcome to "+shop+stop)
		}
		text = word + sp(who) + "!" + welcome + pick(lang, " কীভাবে সাহায্য করতে পারি?", " Kivabe help korte pari?", " How can I help you today?")
	case IntentSmalltalk:
		text = pick(lang, "অনেক ধন্যবাদ"+sp(who)+"! অর্ডার করতে চাইলে বা কোনো তথ্য লাগলে জানাবেন।",
			"Onek dhonnobad"+sp(who)+"! Order korte chaile ba kono info lagle janaben.",
			"Thank you so much! Let me know if you'd like to order or need any details.")
	case IntentPriceInquiry, IntentProductInquiry, IntentAvailability:
		parts := fv.productSentences(lang)
		if len(parts) == 0 {
			var opts []string
			for _, p := range factMaps(fv.raw, "products") {
				label := factString(p, "name", "product_name")
				if c := factString(p, "code", "product_code"); c != "" {
					label += " (" + c + ")"
				}
				if pm, ok := factMinor(p, "price_minor"); ok {
					label += " " + formatTaka(pm)
				}
				opts = append(opts, label)
			}
			if len(opts) > 0 {
				parts = append(parts, pick(lang, "এগুলো পাওয়া যাচ্ছে: ", "Egulo pawa jacche: ", "Here's what we have: ")+strings.Join(opts, "; ")+pick(lang, "।", ".", "."))
			}
		}
		if len(parts) == 0 {
			text = pick(lang, "কোন প্রোডাক্টটি দেখছেন? প্রোডাক্ট কোড বা একটি স্ক্রিনশট পাঠান, এখনই দাম জানাচ্ছি।",
				"Kon product ta dekhchen? Product code ba ekta screenshot pathan, ekhoni dam janacchi.",
				"Which product are you looking at? Send the product code or a screenshot and I'll check the price right away.")
		} else {
			text = strings.Join(parts, " ") + " " + pick(lang, "অর্ডার করতে চাইলে জানাবেন।", "Order korte chaile janaben.", "Let me know if you'd like to order.")
		}
	case IntentOrderIntent:
		parts := []string{pick(lang, "চমৎকার পছন্দ"+sp(who)+"!", "Darun choice"+sp(who)+"!", "Great choice!")}
		if s := fv.summary(lang); s != "" {
			parts = append(parts, s)
		}
		if url := factString(fv.raw, "checkout_url"); url != "" {
			parts = append(parts, pick(lang, "এই লিংক থেকে অর্ডারটি কনফার্ম করুন: "+url, "Ei link theke order ta confirm korun: "+url, "Please confirm your order here: "+url))
		} else {
			parts = append(parts, fv.nextStep(lang))
		}
		text = strings.Join(parts, " ")
	case IntentProvidePhone, IntentProvideAddress:
		parts := []string{pick(lang, "ধন্যবাদ, নোট করে নিয়েছি।", "Dhonnobad, note kore nilam.", "Thank you, noted.")}
		if s := fv.summary(lang); s != "" && len(fv.missing()) == 0 {
			parts = append(parts, s)
		}
		if url := factString(fv.raw, "checkout_url"); url != "" {
			parts = append(parts, pick(lang, "এই লিংক থেকে অর্ডারটি কনফার্ম করুন: "+url, "Ei link theke order ta confirm korun: "+url, "Please confirm your order here: "+url))
		} else {
			parts = append(parts, fv.nextStep(lang))
		}
		text = strings.Join(parts, " ")
	case IntentConfirmOrder:
		if num != "" && status != "" && status != "draft" && status != "cancelled" && status != "canceled" {
			tot := ""
			if t, ok := factMinor(fv.order, "total_minor"); ok {
				tot = pick(lang, ", মোট "+formatTaka(t), ", total "+formatTaka(t), ", total "+formatTaka(t))
			}
			st, known := statusText[lang][status]
			switch {
			case confirmedStatus[status]:
				text = pick(lang, "আপনার অর্ডার"+num+" কনফার্ম হয়েছে"+tot+"। পাঠানোর সাথে সাথে জানিয়ে দেব। ধন্যবাদ!",
					"Apnar order"+num+" confirm hoyeche"+tot+". Pathanor sathe sathe janiye dibo. Dhonnobad!",
					"Your order"+num+" is confirmed"+tot+". We'll let you know as soon as it ships. Thank you!")
			case status == "pending_verification": // not confirmed yet (BUG-0821): received, confirmed after the check
				text = pick(lang, "আপনার অর্ডার"+num+" পেয়েছি"+tot+"। ছোট একটি যাচাইয়ের পর কনফার্ম করে জানিয়ে দেব। ধন্যবাদ!",
					"Apnar order"+num+" peyechi"+tot+". Chhoto ekta check er por confirm kore janiye dibo. Dhonnobad!",
					"We've received your order"+num+tot+". We'll confirm it after a quick check and let you know. Thank you!")
			case known: // received, and what happens before it is confirmed (a call, an advance) or what happened
				text = pick(lang, "আপনার অর্ডার"+num+" পেয়েছি"+tot+"; অর্ডারটি "+st+"। ধন্যবাদ!",
					"Apnar order"+num+" peyechi"+tot+"; order ta "+st+". Dhonnobad!",
					"We've received your order"+num+tot+"; it "+st+". Thank you!")
			default:
				text = pick(lang, "আপনার অর্ডার"+num+" পেয়েছি"+tot+"। কনফার্ম হলেই জানিয়ে দেব। ধন্যবাদ!",
					"Apnar order"+num+" peyechi"+tot+". Confirm hole janiye dibo. Dhonnobad!",
					"We've received your order"+num+tot+". We'll let you know once we confirm it. Thank you!")
			}
		} else {
			text = pick(lang, "কনফার্ম করার জন্য ধন্যবাদ! অর্ডারটি প্রসেস করা হচ্ছে।", "Confirm korar jonno dhonnobad! Order ta process kora hocche.",
				"Thank you for confirming! We're processing your order.")
		}
	case IntentCancelOrder:
		switch status {
		case "cancelled":
			text = pick(lang, "আপনার অর্ডার"+num+" বাতিল করা হয়েছে।", "Apnar order"+num+" cancel kora hoyeche.", "Your order"+num+" has been cancelled.")
		case "dispatched", "delivered":
			text = pick(lang, "আপনার অর্ডার"+num+" ইতিমধ্যে পাঠানো হয়ে গেছে, আমাদের একজন প্রতিনিধি যোগাযোগ করবেন।",
				"Apnar order"+num+" already pathano hoye geche, amader ekjon representative jogajog korben.",
				"Your order"+num+" has already left our warehouse; a team member will contact you.")
		default:
			text = pick(lang, "বুঝতে পেরেছি। অর্ডার"+num+" বাতিলের অনুরোধ পেয়েছি।", "Bujhte perechi. Order"+num+" cancel er request peyechi.",
				"Understood. We've received your request to cancel order"+num+".")
		}
	case IntentOrderStatus:
		if st, ok := statusText[lang][status]; ok {
			parts := []string{pick(lang, "আপনার অর্ডার"+num+" "+st+"।", "Apnar order"+num+" "+st+".", "Your order"+num+" "+st+".")}
			if tid := factString(fv.order, "tracking_id"); tid != "" {
				c := factString(fv.order, "courier")
				parts = append(parts, strings.TrimSpace(c+" tracking ID: "+tid))
			}
			text = strings.Join(parts, " ")
		} else {
			text = pick(lang, "আপনার অর্ডার নম্বর বা যে মোবাইল নম্বর দিয়ে অর্ডার করেছেন সেটি দিন।",
				"Apnar order number ba je mobile number diye order korechen seta din.",
				"Please share your order number or the phone number you ordered with.")
		}
	case IntentComplaint:
		text = pick(lang, "এমন অভিজ্ঞতার জন্য আমরা সত্যিই দুঃখিত। প্রোডাক্টের একটি ছবি ও অর্ডার নম্বর পাঠান, আমাদের টিম দ্রুত সমাধান করবে।",
			"Emon ovigotar jonno amra sotti dukkhito. Product er ekta chobi ar order number pathan, amader team druto somadhan korbe.",
			"We're really sorry about this. Please send a photo of the product and your order number — our team will sort it out quickly.")
	case IntentHumanHandoff:
		text = pick(lang, "অবশ্যই, এখনই আমাদের একজন প্রতিনিধির সাথে যুক্ত করে দিচ্ছি।", "Obosshoi, ekhoni amader ekjon representative er sathe connect kore dicchi.",
			"Sure, I'm connecting you with a team member now.")
		if hours := factString(fv.raw, "support_hours"); hours != "" {
			text += pick(lang, " আমাদের টিম "+hours+" সময়ে অ্যাক্টিভ থাকে।", " Amader team "+hours+" active thake.", " Our team is available "+hours+".")
		}
	default:
		text = pick(lang, "দুঃখিত, ঠিক বুঝতে পারিনি। দাম, স্টক, ডেলিভারি বা অর্ডার নিয়ে জানতে চাইলে লিখুন।",
			"Sorry, thik bujhte pari nai. Dam, stock, delivery ba order niye jante chaile likhun.",
			"Sorry, I didn't quite get that. You can ask me about price, stock or delivery, or place an order.")
	}
	return Reply{Text: strings.TrimSpace(text), Provider: ProviderHeuristic, Language: lang}, nil
}

// EmbedDim matches owletly-brain (contract §9).
const EmbedDim = 384

// Embed implements Client with L2-normalised hashed bag-of-words vectors
// (useful for dev search; not semantically comparable to real embeddings).
func (h *Heuristic) Embed(_ context.Context, texts []string) (Embeddings, error) {
	out := Embeddings{Model: "core-hash-384", Dim: EmbedDim, Vectors: make([][]float32, len(texts))}
	for i, t := range texts {
		v := make([]float32, EmbedDim)
		for _, w := range wordSplitRe.Split(strings.ToLower(toASCIIDigits(t)), -1) {
			if w == "" {
				continue
			}
			hs := fnv.New32a()
			_, _ = hs.Write([]byte(w))
			x := hs.Sum32()
			sign := float32(1)
			if x&1 == 1 {
				sign = -1
			}
			v[int(x>>1)%EmbedDim] += sign
		}
		var norm float64
		for _, x := range v {
			norm += float64(x * x)
		}
		if norm > 0 {
			n := float32(math.Sqrt(norm))
			for j := range v {
				v[j] /= n
			}
		}
		out.Vectors[i] = v
	}
	return out, nil
}

// VoiceScript implements Client with a fixed Bengali (or English) template. Its keys mean what owletly-brain's
// structured script's keys mean (owletly_brain.voice DTMF: 1 yes, 2 no, 3 a person; BUG-1508), so a customer hears the
// same choice whether or not the brain answered; key 3 puts the order in the shop's manual call queue.
func (h *Heuristic) VoiceScript(_ context.Context, req VoiceScriptRequest) (VoiceScript, error) {
	o := req.Order
	name := factString(o, "customer_name", "name")
	merchant := factString(o, "merchant_name", "shop_name")
	addr := factString(o, "address", "address_line")
	total := ""
	if m, ok := factMinor(o, "total_minor"); ok {
		total = formatTaka(m)
	}
	var turns []string
	if req.Language == LangEnglish {
		turns = []string{
			strings.TrimSpace(fmt.Sprintf("Hello %s, this is an automated call from %s.", name, merchant)),
			strings.TrimSpace(fmt.Sprintf("We received your order of %s, to be delivered to %s.", total, addr)),
			"Press 1 to confirm, press 2 to cancel, or press 3 to speak to a representative.",
		}
	} else {
		turns = []string{
			strings.TrimSpace(fmt.Sprintf("আসসালামু আলাইকুম %s, %s থেকে একটি স্বয়ংক্রিয় কল।", name, merchant)),
			strings.TrimSpace(fmt.Sprintf("আপনার %s টাকার অর্ডারটি %s ঠিকানায় পাঠানো হবে।", strings.TrimPrefix(total, "৳"), addr)),
			"অর্ডার নিশ্চিত করতে ১ চাপুন, বাতিল করতে ২ চাপুন, আমাদের প্রতিনিধির সাথে কথা বলতে ৩ চাপুন।",
		}
	}
	var ssml strings.Builder
	ssml.WriteString(`<speak>`)
	for _, t := range turns {
		ssml.WriteString("<p>" + escapeXML(t) + `</p><break time="400ms"/>`)
	}
	ssml.WriteString(`</speak>`)
	return VoiceScript{Turns: turns, SSML: ssml.String()}, nil
}

func escapeXML(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

// Health implements Client (the heuristic is always available locally).
func (h *Heuristic) Health(context.Context) error { return nil }
