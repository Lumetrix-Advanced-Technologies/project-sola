package notify

import (
	"reflect"
	"strings"
	"testing"
)

// The automatic triage rules (D-1127): area, kind, severity with its explicit rules, routing, similarity, duplicates.

func TestClassifyAreaFromPageThenText(t *testing.T) {
	cases := []struct {
		app, page, text string
		area, source    string
	}{
		{"console", "https://app.owletly.com/sales/orders/0193", "The total is off", "sales", "page"},
		{"console", "/stock/products/new", "Saving does nothing", "stock", "page"},
		{"console", "/apps/channels", "Daraz keeps disconnecting", "connect", "page"},
		{"console", "/orders/123", "freezes", "sales", "page"}, // an older path
		{"console", "/", "My bKash payment page shows nothing", "payments", "text"},
		{"console", "/settings", "Shopify sync is stuck", "connect", "text"}, // settings: the words say more
		{"console", "/settings", "The page looks odd", "identity", "page"},
		{"console", "/settings", "Cannot invite a member", "identity", "text"},
		{"console", "", "Nothing in particular", AreaGeneral, "none"},
		{"ops", "/feedback", "The board is slow", "ops", "page"},
		{"checkout", "/l/abc", "Pay button", "checkout", "page"},
		{"console", "/", "অর্ডার সেভ করলে আটকে যায়", "sales", "text"},
	}
	for _, c := range cases {
		got := classify(classifyInput{Text: c.text, App: c.app, PageURL: c.page, ReportedKind: "bug", ReportedSeverity: "normal"}, nil)
		if got.Area != c.area || got.AreaSource != c.source {
			t.Errorf("%q on %s%s: area %s (%s), want %s (%s)", c.text, c.app, c.page, got.Area, got.AreaSource, c.area, c.source)
		}
	}
}

func TestClassifyKind(t *testing.T) {
	cases := []struct{ text, reported, want string }{
		{"The order page freezes after I click save", "bug", "bug"},
		{"How do I export my orders to Excel?", "idea", "question"},
		{"It would be nice to print labels in bulk", "idea", "idea"},
		{"Love the new inbox, thank you!", "idea", "praise"},
		{"Thanks, but the invoice total is wrong", "idea", "bug"},
		{"Love it, please add a dark mode for the invoice", "idea", "idea"},
		{"কিভাবে স্টক আপডেট করব?", "idea", "question"},
		{"পেমেন্ট পেজ কাজ করছে না", "idea", "bug"},
		{"ধন্যবাদ, দারুণ কাজ", "bug", "praise"},
		{"Where is the button? It does not work", "bug", "bug"},
		{"Just a note", "idea", "idea"}, // nothing tells: the tester's choice stands
		{"Just a note", "", "other"},
	}
	for _, c := range cases {
		got := classify(classifyInput{Text: c.text, ReportedKind: c.reported, App: "console"}, nil)
		if got.Kind != c.want {
			t.Errorf("%q (tester: %s): kind %s, want %s", c.text, c.reported, got.Kind, c.want)
		}
	}
}

func TestSeverityRules(t *testing.T) {
	cases := []struct {
		text, kind, sev string
		want            string
		reasons         []string
	}{
		// data loss, money, security, a blocked flow → high (explicit rules)
		{"All my orders from yesterday disappeared", "bug", "normal", "high", []string{"data_loss"}},
		{"bKash charged the shopper twice", "bug", "normal", "high", []string{"money"}},
		{"The total shows ৳1,250 instead of ৳1,200", "bug", "normal", "high", []string{"money"}},
		{"I can see another shop's customers in my contacts", "bug", "normal", "high", []string{"security"}},
		{"I cannot log in since this morning", "bug", "normal", "high", []string{"blocked"}},
		{"অর্ডার সেভ করতে পারছি না, আটকে আছে", "bug", "normal", "high", []string{"blocked"}},
		// the tester's "Blocks my work" stays a blocker
		{"Cannot save a product", "bug", "blocker", "blocker", []string{"reported_blocker", "blocked"}},
		// an ordinary problem keeps the tester's severity
		{"The button colour is a bit off", "bug", "normal", "normal", nil},
		// ideas, questions and praise are low — unless they raise security
		{"It would be nice to add a payment reminder", "idea", "low", "low", nil},
		{"Can other merchants see my customers? Is it possible?", "idea", "low", "high", []string{"security"}},
		{"Thanks, the refund flow is great", "idea", "low", "low", nil},
		// a code like 5000 is not an HTTP 500
		{"The label printer cuts 5000 labels", "bug", "normal", "normal", nil},
	}
	for _, c := range cases {
		got := classify(classifyInput{Text: c.text, ReportedKind: c.kind, ReportedSeverity: c.sev, App: "console"}, nil)
		if got.Severity != c.want || !reflect.DeepEqual(nilIfEmpty(got.Reasons), c.reasons) {
			t.Errorf("%q: %s %v, want %s %v", c.text, got.Severity, got.Reasons, c.want, c.reasons)
		}
	}
}

// Bangla text matches its terms in either Unicode form of the nukta letters (য় ড় ঢ়: one precomposed code point, or the
// base letter + nukta, which keyboards and pasted text both produce), and a zero-width joiner never splits a word
// (review 2026-12-11, S3: BUG: "হারিয়ে" typed with U+09DF missed the data_loss rule and stayed normal).
func TestBanglaTermsMatchInEitherUnicodeForm(t *testing.T) {
	precomposed := "\u0986\u09ae\u09be\u09b0 \u0985\u09b0\u09cd\u09a1\u09be\u09b0 \u09b9\u09be\u09b0\u09bf\u09df\u09c7 \u0997\u09c7\u099b\u09c7"
	decomposed := "\u0986\u09ae\u09be\u09b0 \u0985\u09b0\u09cd\u09a1\u09be\u09b0 \u09b9\u09be\u09b0\u09bf\u09af\u09bc\u09c7 \u0997\u09c7\u099b\u09c7"
	for _, text := range []string{precomposed, decomposed} {
		got := classify(classifyInput{Text: text, ReportedKind: "bug", ReportedSeverity: "normal", App: "console"}, nil)
		if got.Severity != "high" || !reflect.DeepEqual(nilIfEmpty(got.Reasons), []string{"data_loss"}) {
			t.Errorf("%q: %s %v, want high [data_loss]", text, got.Severity, got.Reasons)
		}
	}
	// "কোথায়" in both forms, and the precomposed ড় of "ছাড়"
	for _, pair := range [][2]string{
		{"\u0985\u09b0\u09cd\u09a1\u09be\u09b0 \u0995\u09cb\u09a5\u09be\u09df?", "\u0985\u09b0\u09cd\u09a1\u09be\u09b0 \u0995\u09cb\u09a5\u09be\u09af\u09bc?"},
		{"\u099b\u09be\u09dc", "\u099b\u09be\u09a1\u09bc"},
	} {
		if a, b := normalize(pair[0]).s, normalize(pair[1]).s; a != b {
			t.Errorf("the two forms normalise differently: %q vs %q", a, b)
		}
	}
	if n := normalize("\u0989\u09a4\u09cd\u200d\u09aa\u09be\u09a6\u09a8"); strings.Count(strings.TrimSpace(n.s), " ") != 0 {
		t.Errorf("a zero-width joiner split the word: %q", n.s)
	}
}

func nilIfEmpty(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return s
}

func TestRoutingToTeams(t *testing.T) {
	for area, team := range map[string]string{"sales": TeamKeeper, "closer": TeamKeeper, "checkout": TeamKeeper, "stock": TeamERP,
		"shield": TeamERP, "books": TeamERP, "connect": TeamPlatform, "billing": TeamPlatform, "ops": TeamPlatform, "edu": TeamEDU,
		"live": TeamLive, "try": TeamXR, AreaGeneral: TeamPlatform, "unknown": TeamPlatform} {
		if got := teamFor(area, nil); got != team {
			t.Errorf("%s → %s, want %s", area, got, team)
		}
	}
	// the settings' routing wins; an unknown team there is ignored
	if got := teamFor("shield", map[string]string{"shield": TeamKeeper}); got != TeamKeeper {
		t.Fatalf("routing override: %s", got)
	}
	if got := teamFor("shield", map[string]string{"shield": "nobody"}); got != TeamERP {
		t.Fatalf("bad routing accepted: %s", got)
	}
	c := classify(classifyInput{Text: "Courier ratio check is wrong", App: "console", PageURL: "/shield", ReportedKind: "bug"}, map[string]string{"shield": TeamKeeper})
	if c.Team != TeamKeeper {
		t.Fatalf("classify routing %+v", c)
	}
	if teamLabel(TeamKeeper, "en") != "owlKEEPER" || areaLabel("sales", "bn") != "অর্ডার ও বিক্রি" || areaLabel("nope", "en") != "Owletly in general" {
		t.Fatal("labels")
	}
}

func TestSimilarityClustersAndDuplicates(t *testing.T) {
	sim := func(a, b string) float64 { return similarity(featuresOf(a), featuresOf(b)) }
	same := sim("The order page freezes after I click save", "The order page freezes after I click save!!\n\n(screen 1280x720)")
	if same < 0.99 {
		t.Fatalf("identical reports (the dialog's screen size aside): %.3f", same)
	}
	reworded := sim("The order page freezes after I click save", "The order page freezes when I press save")
	if reworded < 0.45 || reworded >= 0.85 {
		t.Fatalf("reworded report should cluster, not duplicate: %.3f", reworded)
	}
	other := sim("The order page freezes after I click save", "Cannot log in after the password reset")
	if other >= 0.2 {
		t.Fatalf("unrelated reports: %.3f", other)
	}
	bangla := sim("অর্ডার সেভ করলে পেজ আটকে যায়", "অর্ডার পেজ সেভ করলে আটকে যাচ্ছে")
	if bangla < 0.45 {
		t.Fatalf("Bangla rewording: %.3f", bangla)
	}
	// numbers that could be a phone or an order are never features
	if f := featuresOf("Call me on 01711-234567 about order 100023456"); f.tokens["01711"] != 0 || f.tokens["100023456"] != 0 {
		t.Fatalf("digits kept: %v", f.tokens)
	}
	if sim("", "anything") != 0 {
		t.Fatal("empty text")
	}
}

func TestBestMatchRules(t *testing.T) {
	th := thresholds{Cluster: 0.45, Duplicate: 0.85, CrossArea: 0.70}
	mk := func(id, user, area, kind, text string, at int64) candidate {
		return candidate{ID: id, ClusterID: "c-" + id, UserID: user, Area: area, Kind: kind, feat: featuresOf(text), CreatedAt: at}
	}
	self := mk("new", "u1", "sales", "bug", "The order page freezes when I press save", 1000)
	cands := []candidate{
		mk("a", "u2", "sales", "bug", "Cannot log in after the password reset", 900),
		mk("b", "u2", "sales", "bug", "The order page freezes after I click save", 900),
		mk("c", "u3", "sales", "idea", "The order page freezes after I click save", 900), // another kind
	}
	m := bestMatch(self, cands, th)
	if m.Candidate == nil || m.Candidate.ID != "b" || m.Duplicate {
		t.Fatalf("cluster match %+v", m)
	}
	// a near-copy is a duplicate
	if m := bestMatch(mk("n2", "u9", "sales", "bug", "The order page freezes after I click save.", 1000), cands, th); m.Candidate == nil || !m.Duplicate {
		t.Fatalf("duplicate %+v", m)
	}
	// the same person repeating themselves within a day is a duplicate at a lower similarity
	rep := mk("n3", "u2", "sales", "bug", "Order page freezes when pressing save again", 1000)
	if m := bestMatch(rep, cands, th); m.Candidate == nil || !m.Duplicate {
		t.Fatalf("same person %+v (%.3f)", m, m.Similarity)
	}
	// another area needs a much closer text
	far := mk("n4", "u9", "stock", "bug", "The order page freezes when I press save", 1000)
	if m := bestMatch(far, cands, th); m.Candidate == nil {
		t.Fatalf("a very close text joins across areas: %+v", m)
	}
	loose := mk("n5", "u9", "stock", "bug", "Saving freezes the page", 1000)
	if m := bestMatch(loose, cands, th); m.Candidate != nil {
		t.Fatalf("a loose text joined another area: %+v", m)
	}
	// nothing similar: a new cluster
	if m := bestMatch(mk("n6", "u9", "sales", "bug", "Courier label prints blank", 1000), cands, th); m.Candidate != nil {
		t.Fatalf("unexpected match %+v", m)
	}
}

func TestTesterMessagesBothLanguages(t *testing.T) {
	en := testerMessage("received", "bug", "high", "sales", TeamKeeper, "", "en")
	if !strings.Contains(en, "Orders and sales") || !strings.Contains(en, "owlKEEPER") || !strings.Contains(en, "on-call") {
		t.Fatalf("en ack %q", en)
	}
	bn := testerMessage("received", "bug", "normal", "sales", TeamKeeper, "", "bn")
	if !strings.Contains(bn, "অর্ডার ও বিক্রি") || strings.Contains(bn, "অন-কল") {
		t.Fatalf("bn ack %q", bn)
	}
	if !strings.Contains(testerMessage("released", "bug", "high", "sales", TeamKeeper, "v0.7.1", "en"), "v0.7.1") {
		t.Fatal("release version")
	}
	for _, code := range []string{"received", "in_progress", "fixed", "released", "resolved", "wont_fix", "duplicate"} {
		for _, kind := range []string{"bug", "idea", "question", "praise", "other"} {
			for _, loc := range []string{"en", "bn"} {
				m := testerMessage(code, kind, "normal", "stock", TeamERP, "", loc)
				if m == "" || strings.Contains(strings.ToLower(m), "patihash") || strings.Contains(m, "owletly") {
					t.Fatalf("%s/%s/%s: %q", code, kind, loc, m)
				}
			}
		}
	}
	if testerUpdateFor("triaged") != "" || testerUpdateFor("fixed") != "fixed" {
		t.Fatal("updates")
	}
}

func TestScrubKeepsContextFreeOfPersonalData(t *testing.T) {
	got := scrub("send to rahim@example.com failed for +8801711234567 at step 3", 200)
	if strings.Contains(got, "rahim@") || strings.Contains(got, "1711234567") || !strings.Contains(got, "[email]") || !strings.Contains(got, "[number]") {
		t.Fatalf("scrub %q", got)
	}
	if r := routeOf("https://app.owletly.com/sales/orders/12345678?q=rahim#x"); r != "/sales/orders/#" {
		t.Fatalf("route %q", r)
	}
}
