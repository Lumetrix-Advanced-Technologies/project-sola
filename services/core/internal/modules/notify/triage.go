package notify

import (
	"math"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Automatic feedback triage (D-1127, 2026-12-11: "feedback sorting is automatic in-app", no named sorter). This file
// is pure: the rules that classify a report (area, kind, severity, the owning team) and the local text similarity
// that finds duplicates and clusters. Nothing here calls a model or leaves the server (no external AI; testers' text
// stays on Owletly's own servers, D-746). The job, the clusters and ops' board are in triage_service.go.
//
// Severity rules (explicit, tested; kb/architecture/modules/notify.md §3.1):
//
//	security   any kind but praise: someone else's data, a leak, a hack, a permission bypass        → at least high
//	data_loss  a problem report: records lost, deleted, disappeared                                    → at least high
//	money      a problem report: a wrong charge, total or refund, bKash / Nagad, tokens, payouts       → at least high
//	blocked    a problem report: the person cannot continue (cannot log in, save, a crash, a 500)      → at least high
//	reported_blocker   the tester chose "Blocks my work" on a problem report                            → blocker
//	widespread  (cluster) as many different testers as feedback.widespread_reporters report it         → at least high
//
// Otherwise a problem keeps the tester's severity (normal by default); ideas, questions and praise are low.

// Team is one of the constants below.
type Team = string

// Teams: the owning team queues, by product family (packages/ui brand MODULE_PRODUCT). Who sits in each team, its
// queue address and its on-call address are settings (feedback.teams); the teams name them (D-1127).
const (
	TeamPlatform Team = "platform"
	TeamKeeper   Team = "keeper"
	TeamERP      Team = "erp"
	TeamEDU      Team = "edu"
	TeamLive     Team = "live"
	TeamXR       Team = "xr"
)

// FeedbackTeams lists every team.
var FeedbackTeams = []string{TeamPlatform, TeamKeeper, TeamERP, TeamEDU, TeamLive, TeamXR}

var teamLabels = map[string][2]string{
	TeamPlatform: {"Owletly platform", "Owletly প্ল্যাটফর্ম"},
	TeamKeeper:   {"owlKEEPER", "owlKEEPER"},
	TeamERP:      {"owlERP", "owlERP"},
	TeamEDU:      {"owlEDU", "owlEDU"},
	TeamLive:     {"owlLIVE", "owlLIVE"},
	TeamXR:       {"owlXR", "owlXR"},
}

type areaInfo struct {
	Team string
	EN   string
	BN   string
}

// AreaGeneral is a report about nothing in particular (the home page, no page, no telling words).
const AreaGeneral = "general"

// feedbackAreas: the module or page a report is about, its team and its name for testers.
var feedbackAreas = map[string]areaInfo{
	"sales":     {TeamKeeper, "Orders and sales", "অর্ডার ও বিক্রি"},
	"crm":       {TeamKeeper, "Contacts and deals", "কন্টাক্ট ও ডিল"},
	"closer":    {TeamKeeper, "Chat inbox and AI replies", "চ্যাট ইনবক্স ও AI উত্তর"},
	"play":      {TeamKeeper, "Campaigns and vouchers", "ক্যাম্পেইন ও ভাউচার"},
	"checkout":  {TeamKeeper, "Checkout and order pages", "চেকআউট ও অর্ডার পেজ"},
	"books":     {TeamERP, "Books and invoices", "হিসাব ও ইনভয়েস"},
	"stock":     {TeamERP, "Products and stock", "পণ্য ও স্টক"},
	"shield":    {TeamERP, "Fraud check (Shield)", "প্রতারণা যাচাই (Shield)"},
	"pulse":     {TeamERP, "Reports", "রিপোর্ট"},
	"connect":   {TeamPlatform, "Apps and channels", "অ্যাপ ও চ্যানেল"},
	"payments":  {TeamPlatform, "Payments", "পেমেন্ট"},
	"billing":   {TeamPlatform, "Plan, billing and tokens", "প্ল্যান, বিল ও টোকেন"},
	"identity":  {TeamPlatform, "Sign-in, team and roles", "সাইন-ইন, টিম ও ভূমিকা"},
	"notify":    {TeamPlatform, "Email, SMS and notifications", "ইমেইল, SMS ও নোটিফিকেশন"},
	"developer": {TeamPlatform, "Developer tools", "ডেভেলপার টুল"},
	"ops":       {TeamPlatform, "Ops console", "ops কনসোল"},
	"edu":       {TeamEDU, "Academy (owlEDU)", "একাডেমি (owlEDU)"},
	"live":      {TeamLive, "Live selling (owlLIVE)", "লাইভ বিক্রি (owlLIVE)"},
	"try":       {TeamXR, "Try-on (owlXR)", "ট্রাই-অন (owlXR)"},
	AreaGeneral: {TeamPlatform, "Owletly in general", "সাধারণভাবে Owletly"},
}

// FeedbackAreas lists every area id, sorted.
func FeedbackAreas() []string {
	out := make([]string, 0, len(feedbackAreas))
	for a := range feedbackAreas {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

// areaLabel is the area's name for people ("Orders and sales"); loc "bn" gives Bangla.
func areaLabel(area, loc string) string {
	a, ok := feedbackAreas[area]
	if !ok {
		a = feedbackAreas[AreaGeneral]
	}
	if loc == "bn" {
		return a.BN
	}
	return a.EN
}

// teamLabel is the team's name ("owlKEEPER").
func teamLabel(team, loc string) string {
	l, ok := teamLabels[team]
	if !ok {
		l = teamLabels[TeamPlatform]
	}
	if loc == "bn" {
		return l[1]
	}
	return l[0]
}

// teamFor routes an area to its team: the settings' routing first (feedback.routing), then the product family.
func teamFor(area string, routing map[string]string) string {
	if t := routing[area]; oneOf(t, FeedbackTeams) {
		return t
	}
	if a, ok := feedbackAreas[area]; ok {
		return a.Team
	}
	return TeamPlatform
}

// pathAreas maps a console path's first segment to its area (the console's module routes, plus older paths).
var pathAreas = map[string]string{
	"sales": "sales", "orders": "sales", "returns": "sales",
	"crm": "crm", "contacts": "crm", "deals": "crm",
	"closer": "closer", "inbox": "closer", "chat": "closer",
	"play": "play", "campaigns": "play", "vouchers": "play",
	"checkout": "checkout",
	"books":    "books", "invoices": "books",
	"stock": "stock", "products": "stock", "inventory": "stock",
	"shield": "shield",
	"pulse":  "pulse", "reports": "pulse",
	"apps": "connect", "channels": "connect", "connect": "connect",
	"payments": "payments",
	"billing":  "billing",
	"settings": "identity", "login": "identity", "oauth": "identity", "team": "identity",
	"developer": "developer",
	"edu":       "edu", "academy": "edu",
	"live":          "live",
	"try":           "try",
	"notifications": "notify",
}

// areaFromPage gives the area of the page the tester was on ("" when it says nothing: the home page, an unknown path).
func areaFromPage(app, pageURL string) string {
	switch app {
	case "ops":
		return "ops"
	case "checkout":
		return "checkout"
	case "api":
		return "developer"
	}
	p := pageURL
	if u, err := url.Parse(pageURL); err == nil {
		p = u.Path
	}
	for _, seg := range strings.Split(strings.ToLower(p), "/") {
		if seg == "" {
			continue
		}
		return pathAreas[seg] // the first segment decides
	}
	return ""
}

// areaTerms: words that tie a report to an area (English, Bangla and Banglish; matched at the start of a word).
var areaTerms = map[string][]string{
	"sales":     {"order", "orders", "sale", "return", "delivery", "courier", "অর্ডার", "ডেলিভারি", "কুরিয়ার"},
	"stock":     {"stock", "inventory", "product", "sku", "warehouse", "purchase order", "variant", "স্টক", "পণ্য", "প্রোডাক্ট"},
	"connect":   {"channel", "shopify", "daraz", "woocommerce", "woo ", "facebook page", "instagram", "marketplace", "amazon", "sync", "চ্যানেল", "দারাজ", "ফেসবুক"},
	"closer":    {"chat", "inbox", "messenger", "whatsapp", "ai reply", "ai chat", "chatbot", "bot ", "bots ", "broadcast", "চ্যাট", "মেসেজ", "ইনবক্স"},
	"shield":    {"fraud", "fake order", "courier ratio", "risk score", "blacklist", "advance fee", "confirmation call", "ফেক", "প্রতারণা"},
	"payments":  {"bkash", "nagad", "payment", "settlement", "payout", "card", "sslcommerz", "বিকাশ", "নগদ", "পেমেন্ট"},
	"billing":   {"subscription", "plan", "token", "tokens", "upgrade", "my bill", "billing", "সাবস্ক্রিপশন", "প্ল্যান", "টোকেন"},
	"books":     {"invoice", "ledger", "journal", "vat", "tax", "bank statement", "accounting", "হিসাব", "ভ্যাট", "ইনভয়েস"},
	"crm":       {"contact", "deal ", "deals ", "pipeline", "lead ", "leads ", "customer list", "কন্টাক্ট", "কাস্টমার"},
	"pulse":     {"reports page", "sales report", "analytics", "funnel", "chart"},
	"play":      {"campaign", "voucher", "coupon", "spin the wheel", "ক্যাম্পেইন", "ভাউচার"},
	"edu":       {"lesson", "course", "quiz", "academy", "লেসন", "কোর্স"},
	"identity":  {"login", "log in", "sign in", "password", "two step", "2fa", "otp", "invite", "member", "role", "permission", "লগইন", "পাসওয়ার্ড"},
	"notify":    {"email", "sms", "notification", "ইমেইল", "নোটিফিকেশন"},
	"checkout":  {"checkout", "payment link", "pay page", "order page", "চেকআউট"},
	"developer": {"api key", "webhook", "mcp ", "api "},
	"live":      {"live selling", "livestream", "live stream", "লাইভ"},
	"try":       {"try on", "try-on", "ar view", "ট্রাই"},
}

// areaFromText scores the areas the words name; the best wins only when it is clearly ahead.
func areaFromText(n normText) (string, []string) {
	type sc struct {
		area string
		n    int
	}
	var all []sc
	for area, terms := range areaTerms {
		if c := n.count(terms); c > 0 {
			all = append(all, sc{area, c})
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].n > all[j].n || (all[i].n == all[j].n && all[i].area < all[j].area) })
	named := make([]string, 0, len(all))
	for _, s := range all {
		named = append(named, s.area)
	}
	if len(all) == 0 || (len(all) > 1 && all[1].n == all[0].n) {
		return "", named
	}
	return all[0].area, named
}

// kindTerms score each kind (each matching term counts once).
var kindTerms = map[string][]string{
	"bug": {"error", "bug", "broken", "doesnt work", "does not work", "not working", "isnt working", "stopped working", "fail",
		"crash", "wrong", "cant", "cannot", "can not", "unable", "stuck", "freez", "froze", "hang", "blank", "white screen",
		"500 ", "404 ", "timeout", "timed out", "too slow", "slow", "lost", "deleted", "disappear", "missing", "glitch", "issue",
		"problem", "incorrect", "twice", "nothing happens", "not load", "doesnt load", "wont",
		"কাজ করছে না", "কাজ করে না", "সমস্যা", "ভুল", "এরর", "ত্রুটি", "আটকে", "হচ্ছে না", "পারছি না", "দেখাচ্ছে না", "হারিয়ে", "মুছে"},
	"question": {"how do", "how can", "how to", "how does", "where is", "where can", "where do", "what is", "what does",
		"can i", "is it possible", "is there a way", "do i need", "should i", "kivabe",
		"কিভাবে", "কীভাবে", "কোথায়", "কি করে", "কী করে", "কি ভাবে"},
	"idea": {"would be nice", "would be great", "would love", "please add", "add a", "add an", "could you add", "can you add",
		"feature", "suggest", "wish", "it would help", "option to", "should have", "should be able", "allow", "let me",
		"idea", "request", "improve", "better if",
		"চাই", "যোগ করুন", "যোগ করলে", "থাকলে ভালো", "হলে ভালো", "পরামর্শ"},
	"praise": {"love", "great", "awesome", "amazing", "excellent", "thank", "thanks", "nice work", "good job", "well done",
		"easy to use", "helpful", "brilliant", "perfect",
		"ধন্যবাদ", "দারুণ", "চমৎকার", "ভালো লাগ", "অসাধারণ"},
}

// kind weights: a problem's words weigh most, then a question's and an idea's, praise least; the tester's own choice
// adds reportedPrior.
var kindWeights = map[string]float64{"bug": 2, "question": 1.5, "idea": 1.5, "praise": 1}

const reportedPrior = 1.5

// kindOrder breaks ties: a problem first.
var kindOrder = []string{"bug", "question", "idea", "praise"}

func kindOf(n normText, raw, reported string) string {
	score := map[string]float64{}
	for k, terms := range kindTerms {
		score[k] = float64(n.count(terms)) * kindWeights[k]
	}
	if strings.ContainsAny(raw, "?？") {
		score["question"]++
	}
	if score["praise"] > 0 && (score["bug"] > 0 || score["idea"] > 0) {
		score["praise"] = 0 // "thanks, but …" / "love it, please add …": the rest of the sentence decides
	}
	matched := false
	for _, k := range kindOrder {
		matched = matched || score[k] > 0
	}
	if !matched {
		if oneOf(reported, FeedbackKinds) {
			return reported
		}
		return "other"
	}
	if _, ok := score[reported]; ok {
		score[reported] += reportedPrior
	}
	best := kindOrder[0]
	for _, k := range kindOrder[1:] {
		if score[k] > score[best] {
			best = k
		}
	}
	return best
}

type severityRule struct {
	reason  string
	anyKind bool // applies to every kind except praise (else only to problem reports)
	terms   []string
}

var severityRules = []severityRule{
	{"security", true, []string{"security", "hack", "leak", "exposed", "someone else", "somebody else", "another shop", "another store",
		"another merchant", "another workspace", "other workspace", "other shop", "other merchant", "other people", "wrong account",
		"without permission", "unauthori", "phishing", "xss", "injection", "password visible", "password shown", "see other",
		"নিরাপত্তা", "হ্যাক", "অন্য দোকান", "অন্যের", "অন্য কারো", "ফাঁস"}},
	{"data_loss", false, []string{"lost", "data loss", "deleted", "disappear", "vanish", "wiped", "erased", "overwrit", "gone",
		"missing orders", "orders missing", "orders are missing", "missing products", "missing data",
		"হারিয়ে", "মুছে", "উধাও", "গায়েব"}},
	{"money", false, []string{"charged", "double charge", "overcharg", "refund", "payment", "paid", "money", "taka", "tk ", "bdt ",
		"bkash", "nagad", "payout", "settlement", "wrong total", "wrong amount", "wrong price", "balance", "invoice total", "token",
		"টাকা", "পেমেন্ট", "বিকাশ", "নগদ", "দাম", "রিফান্ড", "চার্জ"}},
	{"blocked", false, []string{"blocked", "blocks", "blocking", "stuck", "cant continue", "cannot continue", "cant proceed",
		"cant log", "cannot log", "cant sign", "cannot sign", "cant login", "unable to", "wont let me", "doesnt load",
		"does not load", "wont load", "not loading", "blank page", "white screen", "crash", "500 ", "nothing happens",
		"cant save", "cannot save", "cant create", "cannot create", "cant open", "cannot open",
		"আটকে", "পারছি না", "ঢুকতে", "লোড হচ্ছে না", "খুলছে না"}},
}

var sevRank = map[string]int{"": -1, "low": 0, "normal": 1, "high": 2, "blocker": 3}

func maxSeverity(a, b string) string {
	if sevRank[b] > sevRank[a] {
		return b
	}
	return a
}

func severityOf(n normText, raw, kind, reported string) (string, []string) {
	var reasons []string
	base := "low"
	if kind == "bug" || kind == "other" {
		base = "normal"
		if oneOf(reported, FeedbackSeverities) {
			base = reported
		}
	}
	if kind != "bug" && kind != "other" && reported == "blocker" {
		base = "high" // the tester said it blocks their work, but wrote a question or an idea
	}
	if base == "blocker" {
		reasons = append(reasons, "reported_blocker")
	}
	sev := base
	for _, r := range severityRules {
		if kind == "praise" || (!r.anyKind && kind != "bug" && kind != "other") {
			continue
		}
		hit := n.count(r.terms) > 0
		if r.reason == "money" && strings.ContainsAny(raw, "৳$") {
			hit = true
		}
		if hit {
			reasons = append(reasons, r.reason)
			sev = maxSeverity(sev, "high")
		}
	}
	return sev, reasons
}

// classifyInput is what the rules read.
type classifyInput struct {
	Text             string
	ReportedKind     string
	ReportedSeverity string
	App              string
	PageURL          string
}

// classification is the rules' answer.
type classification struct {
	Kind       string
	Severity   string
	Reasons    []string
	Area       string
	AreaSource string   // page | text | none
	TextAreas  []string // the areas the words name, best first (context for people)
	Team       string
}

// classify triages one report. routing (feedback.routing) may send an area to another team.
func classify(in classifyInput, routing map[string]string) classification {
	n := normalize(in.Text)
	raw := strings.ToLower(in.Text)
	c := classification{}
	c.Kind = kindOf(n, raw, in.ReportedKind)
	c.Severity, c.Reasons = severityOf(n, raw, c.Kind, in.ReportedSeverity)
	page := areaFromPage(in.App, in.PageURL)
	text, named := areaFromText(n)
	c.TextAreas = named
	switch {
	case page != "" && page != "identity":
		c.Area, c.AreaSource = page, "page"
	case text != "":
		c.Area, c.AreaSource = text, "text" // the home page or settings: the words say more
	case page != "":
		c.Area, c.AreaSource = page, "page"
	default:
		c.Area, c.AreaSource = AreaGeneral, "none"
	}
	c.Team = teamFor(c.Area, routing)
	return c
}

// --- text: normalisation, features, similarity ------------------------------------------------------------------

var (
	screenSuffixRe = regexp.MustCompile(`\s*\(screen \d{2,5}x\d{2,5}\)\s*$`) // what the console's dialog appends
	urlRe          = regexp.MustCompile(`https?://\S+`)
	emailRe        = regexp.MustCompile(`[^\s@<>]+@[^\s@<>]+\.[^\s@<>]+`)
	longDigitsRe   = regexp.MustCompile(`[0-9০-৯][0-9০-৯\s-]{5,}[0-9০-৯]`) // phone and order numbers: never features
)

// cleanText drops what the dialog appends (the screen size) and folds whitespace.
func cleanText(s string) string {
	return strings.Join(strings.Fields(screenSuffixRe.ReplaceAllString(s, "")), " ")
}

// normText is a report's text folded for matching: lower case, no apostrophes, every run of non-letters a single
// space, padded with spaces so " term" finds a word start.
type normText struct{ s string }

// banglaFold gives Bengali text one canonical form (review 2026-12-11): the nukta letters ড় ঢ় য় become the base letter +
// nukta (U+09DC, U+09DD and U+09DF are Unicode composition exclusions, so this is both NFC and NFD; keyboards and pasted
// text produce either), a khanda ta written with a zero-width joiner becomes ৎ, and other zero-width joiners inside a word
// are dropped (they only shape the glyphs). Terms and text are folded alike.
var banglaFold = strings.NewReplacer("\u09a4\u09cd\u200d", "\u09ce", "\u09dc", "\u09a1\u09bc", "\u09dd", "\u09a2\u09bc",
	"\u09df", "\u09af\u09bc", "\u200d", "", "\u200c", "")

func normalize(s string) normText {
	s = banglaFold.Replace(cleanText(s))
	s = urlRe.ReplaceAllString(s, " ")
	s = emailRe.ReplaceAllString(s, " ")
	s = longDigitsRe.ReplaceAllString(s, " ")
	s = strings.ToLower(s)
	s = strings.NewReplacer("'", "", "’", "", "`", "").Replace(s)
	var b strings.Builder
	space := true
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return normText{" " + strings.TrimSpace(b.String()) + " "}
}

// count is how many of terms start a word in the text (each term once).
func (n normText) count(terms []string) int {
	c := 0
	for _, t := range terms {
		if strings.Contains(n.s, " "+banglaFold.Replace(t)) {
			c++
		}
	}
	return c
}

var stopwords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`a an and or but is are was were be been being it its this that these those i im me my we our
		you your he she they them their to of in on at for with from by as when after before then so if not no do does did
		have has had can could will would should there here what which who whom how why where just also very please hi hello
		hey owletly the am again still now get got any some all one too more most only than into out up down over about
		আমি আমার আমরা আমাদের এই সেই এটা ওটা এটি সেটি যে কি কী না হয় হয়েছে এবং ও আর তে করে করতে জন্য থেকে একটি একটা কিন্তু তবে
		যখন তখন দিয়ে সব আছে নেই হলে`) {
		m[w] = true
	}
	return m
}()

// stem trims common English endings (orders → order, freezes / freezing → freez); other scripts are left as written.
func stem(w string) string {
	for _, r := range w {
		if r > unicode.MaxASCII {
			return w
		}
	}
	switch {
	case len(w) > 4 && strings.HasSuffix(w, "ies"):
		w = w[:len(w)-3] + "y"
	case len(w) > 5 && strings.HasSuffix(w, "ing"):
		w = w[:len(w)-3]
	case len(w) > 4 && strings.HasSuffix(w, "ed"):
		w = w[:len(w)-2]
	case len(w) > 4 && (strings.HasSuffix(w, "ses") || strings.HasSuffix(w, "xes") || strings.HasSuffix(w, "zes") ||
		strings.HasSuffix(w, "ches") || strings.HasSuffix(w, "shes")):
		w = w[:len(w)-2]
	case len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss"):
		w = w[:len(w)-1]
	}
	if len(w) >= 4 && strings.HasSuffix(w, "e") {
		w = w[:len(w)-1]
	}
	return w
}

// features are a report's words (stemmed, no stop words) and the character trigrams of those words.
type features struct {
	tokens map[string]int
	grams  map[string]struct{}
	norm   float64
}

func featuresOf(text string) features {
	n := normalize(text)
	f := features{tokens: map[string]int{}, grams: map[string]struct{}{}}
	var kept []string
	for _, w := range strings.Fields(n.s) {
		if stopwords[w] || utf8.RuneCountInString(w) < 2 {
			continue
		}
		w = stem(w)
		f.tokens[w]++
		kept = append(kept, w)
	}
	rs := []rune(" " + strings.Join(kept, " ") + " ")
	for i := 0; i+3 <= len(rs); i++ {
		f.grams[string(rs[i:i+3])] = struct{}{}
	}
	for _, c := range f.tokens {
		f.norm += float64(c * c)
	}
	f.norm = math.Sqrt(f.norm)
	return f
}

// similarity is 0.6 × the cosine of the word counts + 0.4 × the Jaccard index of the trigrams: words catch the same
// report written differently, trigrams catch spelling, inflection (Bangla) and typos. 0 … 1.
func similarity(a, b features) float64 {
	if a.norm == 0 || b.norm == 0 {
		return 0
	}
	dot := 0.0
	for t, ca := range a.tokens {
		dot += float64(ca * b.tokens[t])
	}
	cos := dot / (a.norm * b.norm)
	inter := 0
	for g := range a.grams {
		if _, ok := b.grams[g]; ok {
			inter++
		}
	}
	union := len(a.grams) + len(b.grams) - inter
	jac := 0.0
	if union > 0 {
		jac = float64(inter) / float64(union)
	}
	s := 0.6*cos + 0.4*jac
	if s > 1 {
		s = 1
	}
	return math.Round(s*1000) / 1000
}

// thresholds of the matching (settings feedback.*_percent).
type thresholds struct {
	Cluster   float64 // join a cluster
	Duplicate float64 // a near-copy of an earlier report
	CrossArea float64 // join a cluster of another area
}

// candidate is an open report another report may join.
type candidate struct {
	ID        string
	ClusterID string
	UserID    string
	Area      string
	Kind      string
	feat      features
	CreatedAt int64 // unix seconds
}

// match is the best candidate for a report.
type match struct {
	Candidate  *candidate
	Similarity float64
	Duplicate  bool
}

func kindsCompatible(a, b string) bool {
	return a == b || a == "other" || b == "other"
}

func areasCompatible(a, b string) bool {
	return a == b || a == "" || b == "" || a == AreaGeneral || b == AreaGeneral
}

// bestMatch finds the most similar open report: same kind, same area (another area only above CrossArea). A near-copy
// (Duplicate) — or the same person repeating themselves within a day above the cluster threshold — is a duplicate.
func bestMatch(self candidate, cands []candidate, th thresholds) match {
	var best match
	for i := range cands {
		c := &cands[i]
		if c.ID == self.ID || !kindsCompatible(self.Kind, c.Kind) {
			continue
		}
		s := similarity(self.feat, c.feat)
		need := th.Cluster
		if !areasCompatible(self.Area, c.Area) {
			need = th.CrossArea
		}
		if s < need || s <= best.Similarity {
			continue
		}
		best = match{Candidate: c, Similarity: s}
	}
	if best.Candidate != nil {
		c := best.Candidate
		samePerson := c.UserID == self.UserID && abs64(self.CreatedAt-c.CreatedAt) <= 24*3600
		best.Duplicate = best.Similarity >= th.Duplicate || (samePerson && best.Similarity >= th.Cluster+0.15)
	}
	return best
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// --- the tester's messages ------------------------------------------------------------------------------------

var severityWords = map[string][2]string{
	"low": {"low", "কম"}, "normal": {"normal", "সাধারণ"}, "high": {"high", "উচ্চ"}, "blocker": {"urgent", "জরুরি"},
}

func severityWord(sev, loc string) string {
	w, ok := severityWords[sev]
	if !ok {
		w = severityWords["normal"]
	}
	if loc == "bn" {
		return w[1]
	}
	return w[0]
}

// testerMessage is the in-app update (and the acknowledgement email's text) in the tester's language.
func testerMessage(code, kind, severity, area, team, releasedIn, loc string) string {
	a, t := areaLabel(area, loc), teamLabel(team, loc)
	bn := loc == "bn"
	pick := func(en, bnText string) string {
		if bn {
			return bnText
		}
		return en
	}
	switch code {
	case "received":
		switch kind {
		case "idea":
			return pick("Thanks for the idea. It is on the "+t+" team's list for "+a+".",
				"আইডিয়ার জন্য ধন্যবাদ। "+a+"-এর জন্য এটি "+t+" টিমের তালিকায় যোগ হয়েছে।")
		case "question":
			return pick("Thanks for your question about "+a+". The "+t+" team has it and will answer you.",
				a+" নিয়ে প্রশ্নের জন্য ধন্যবাদ। "+t+" টিম এটি পেয়েছে এবং আপনাকে উত্তর দেবে।")
		case "praise":
			return pick("Thank you for the kind words. We passed them on to the "+t+" team.",
				"সুন্দর কথার জন্য ধন্যবাদ। আমরা এটি "+t+" টিমের কাছে পৌঁছে দিয়েছি।")
		}
		msg := pick("Thanks, we got your report. Owletly sorted it as a problem in "+a+" ("+severityWord(severity, loc)+" priority) and passed it to the "+t+" team.",
			"ধন্যবাদ, আপনার রিপোর্ট আমরা পেয়েছি। Owletly এটিকে "+a+"-এর একটি সমস্যা হিসেবে সাজিয়েছে ("+severityWord(severity, loc)+" অগ্রাধিকার) এবং "+t+" টিমকে দিয়েছে।")
		if sevRank[severity] >= sevRank["high"] {
			msg += pick(" The on-call engineer was alerted.", " অন-কল ইঞ্জিনিয়ারকে জানানো হয়েছে।")
		}
		return msg + pick(" You will see updates here, and we will tell you when it is fixed.", " আপডেট এখানেই দেখবেন; ঠিক হলে আমরা জানাব।")
	case "triaged", "in_progress":
		return pick("The "+t+" team is working on your report.", t+" টিম আপনার রিপোর্ট নিয়ে কাজ করছে।")
	case "fixed":
		return pick("Good news: what you reported is fixed. The fix reaches you with the next Owletly update.",
			"সুখবর: আপনার জানানো সমস্যাটি ঠিক করা হয়েছে। Owletly-র পরের আপডেটে এটি আপনার কাছে পৌঁছাবে।")
	case "released":
		v, vbn := "", ""
		if releasedIn != "" {
			v, vbn = " in "+releasedIn, " ("+releasedIn+")"
		}
		return pick("The fix is live"+v+". Reload Owletly to get it, and tell us if anything still looks wrong.",
			"সমাধানটি চালু হয়েছে"+vbn+"। পেতে Owletly রিলোড করুন; এখনো কিছু ভুল মনে হলে জানাবেন।")
	case "resolved":
		return pick("Your report was resolved.", "আপনার রিপোর্টের সমাধান হয়েছে।")
	case "wont_fix":
		return pick("We looked into your report and will not change this for now.", "আমরা রিপোর্টটি দেখেছি; আপাতত এটি বদলানো হবে না।")
	case "duplicate":
		return pick("Your report was merged with an earlier one about the same thing; you will hear when it is fixed.",
			"একই বিষয়ের আগের একটি রিপোর্টের সাথে এটি যুক্ত করা হয়েছে; ঠিক হলে আমরা জানাব।")
	}
	return ""
}

// testerUpdateFor is the in-app update a status change gives the tester ("" for none: new, triaged).
func testerUpdateFor(status string) string {
	switch status {
	case "in_progress", "fixed", "released", "resolved", "wont_fix", "duplicate":
		return status
	}
	return ""
}

// --- context hygiene --------------------------------------------------------------------------------------------

var phoneRe = regexp.MustCompile(`\+?[0-9০-৯][0-9০-৯ ()-]{6,}[0-9০-৯]`)

// scrub keeps a short technical string (an error message, a job's last error) free of addresses and numbers that
// could be a person's: emails, phone numbers and long digit runs become placeholders, the rest is clipped.
func scrub(s string, n int) string {
	s = emailRe.ReplaceAllString(s, "[email]")
	s = phoneRe.ReplaceAllString(s, "[number]")
	s = strings.Join(strings.Fields(s), " ")
	return clip(s, n)
}

// routeOf keeps a path only (no scheme, host, query or fragment) and replaces long numbers in it.
func routeOf(s string) string {
	if u, err := url.Parse(s); err == nil {
		s = u.Path
	}
	return clip(longDigitsRe.ReplaceAllString(s, "#"), 200)
}
