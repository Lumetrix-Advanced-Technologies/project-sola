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
