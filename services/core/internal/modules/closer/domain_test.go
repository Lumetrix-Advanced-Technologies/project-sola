package closer

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/seed"
)

func TestSettingsDefaultsValidateAgainstSchema(t *testing.T) {
	s, err := jsonschemax.Compile("closer/settings", settingsSpec().Schema)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	raw, _ := json.Marshal(settingsSpec().Defaults)
	if err := s.ValidateJSON(raw); err != nil {
		t.Fatalf("defaults do not validate: %v", err)
	}
	// every default key is declared and every declared key has a default
	props := settingsSpec().Schema["properties"].(map[string]any)
	for k := range settingsSpec().Defaults {
		if _, ok := props[k]; !ok {
			t.Errorf("default %q is not in the schema", k)
		}
	}
	for k := range props {
		if _, ok := settingsSpec().Defaults[k]; !ok {
			t.Errorf("schema property %q has no default", k)
		}
	}
	// a decoded Settings carries every key (json tags match)
	var cfg Settings
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if !cfg.AutopilotDefault || cfg.PersonaName != "" || cfg.MaxAITurnsBeforeHandoff != 12 || cfg.MinConfidence != 0.45 ||
		!reflect.DeepEqual(cfg.ReplyLanguages, []string{"bn", "en"}) || cfg.DefaultLanguage != "bn" || cfg.GraphAPIVersion != "v26.0" || !cfg.ReengageOnSeasonStart {
		t.Fatalf("decoded defaults: %+v", cfg)
	}
	// secrets are write-only; Owletly's own Meta app secret and verify token are no settings at all (D-1676)
	for _, k := range []string{"meta_page_access_token", "whatsapp_access_token"} {
		if props[k].(map[string]any)["writeOnly"] != true {
			t.Errorf("%s must be writeOnly", k)
		}
	}
	for _, k := range []string{"meta_app_secret", "meta_verify_token"} {
		if _, ok := props[k]; ok {
			t.Errorf("%s is still a setting", k)
		}
	}
	bad, _ := json.Marshal(map[string]any{"graph_api_version": "21"})
	if s.ValidateJSON(bad) == nil {
		t.Error("graph_api_version 21 accepted")
	}
}

func TestManifestIsComplete(t *testing.T) {
	m := New().Manifest()
	if m.ID != ModuleID || len(m.Permissions) != 4 {
		t.Fatalf("manifest: %+v", m)
	}
	keys := map[string]bool{}
	for _, a := range m.Actions {
		keys[a.Key] = true
		if a.InputSchema == nil {
			t.Errorf("action %s has no input schema", a.Key)
		} else if _, err := jsonschemax.Compile("a/"+a.Key, a.InputSchema); err != nil {
			t.Errorf("action %s schema: %v", a.Key, err)
		}
	}
	for _, k := range []string{ActionPauseAll, ActionResumeAll, ActionReprocess, ActionBroadcast, ActionTestChannel} {
		if !keys[k] {
			t.Errorf("action %s missing", k)
		}
	}
	for _, a := range m.Actions {
		if a.Key == ActionPauseAll && !a.Dangerous {
			t.Error("pause_autopilot_all must be dangerous")
		}
	}
	flags := map[string]bool{}
	for _, f := range m.Flags {
		flags[f.Key] = true
	}
	for _, f := range []string{FlagAutopilot, FlagVoiceNotes, FlagImageMatch, FlagBroadcasts} {
		if !flags[f] {
			t.Errorf("flag %s missing", f)
		}
	}
	pub := strings.Join(m.Publishes, ",")
	for _, e := range []string{EvConversationAttributed, EvConversationHandedOff, EvConversationStarted, EvQuoteSent} {
		if !strings.Contains(pub, e) {
			t.Errorf("publishes lacks %s", e)
		}
	}
	if !strings.Contains(strings.Join(m.Consumes, ","), EvSeasonStarting) {
		t.Error("consumes lacks stock.season.starting")
	}
}

func TestStageMachine(t *testing.T) {
	cases := []struct {
		from, to string
		ok       bool
	}{
		{StageBrowsing, StageQuoting, true},
		{StageQuoting, StageCollecting, true},
		{StageCollecting, StageAwaitingConfirmation, true},
		{StageAwaitingConfirmation, StageOrdered, true},
		{StageCheckoutSent, StageOrdered, true},
		{StageHandoff, StageQuoting, false}, // only a human releases a handoff
		{StageHandoff, StageBrowsing, true},
		{StageOrdered, StageSupport, true},
		{StageSupport, StageAwaitingConfirmation, false},
		{StageQuoting, StageQuoting, true},
		{"bogus", "bogus", false},
		{StageBrowsing, "bogus", false},
	}
	for _, c := range cases {
		if got := CanMoveStage(c.from, c.to); got != c.ok {
			t.Errorf("CanMoveStage(%s→%s) = %v, want %v", c.from, c.to, got, c.ok)
		}
	}
	for _, s := range Stages {
		if !ValidStage(s) {
			t.Errorf("stage %s invalid", s)
		}
	}
}

func TestOutboundRule(t *testing.T) {
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	beforeRetirement := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	recent := now.Add(-2 * time.Hour)
	old := now.Add(-3 * 24 * time.Hour)
	ancient := now.Add(-10 * 24 * time.Hour)
	oldThen := beforeRetirement.Add(-3 * 24 * time.Hour)
	cases := []struct {
		name             string
		ch, purpose      string
		kind             OutboundKind
		window, template bool
		last             *time.Time
		at               time.Time
		mode, tag        string
		refused          string // a word the refusal must explain
	}{
		{"inside window anything", "whatsapp", contracts.PurposeMarketing, OutboundAutomated, true, false, &recent, now, ModeFree, "", ""},
		{"inside window messenger ai", "messenger", contracts.PurposeTransactional, OutboundAutomated, true, false, &recent, now, ModeFree, "", ""},
		{"inside window messenger order update", "messenger", contracts.PurposeTransactional, OutboundOrderUpdate, true, false, &recent, now, ModeFree, "", ""},
		{"wa outside needs template", "whatsapp", contracts.PurposeTransactional, OutboundHuman, false, false, &old, now, "", "", "template"},
		{"wa order update outside needs template", "whatsapp", contracts.PurposeTransactional, OutboundOrderUpdate, false, false, &old, now, "", "", "template"},
		{"wa outside with template", "whatsapp", contracts.PurposeMarketing, OutboundAutomated, false, true, &old, now, ModeTemplate, "", ""},
		{"wa human outside with template", "whatsapp", contracts.PurposeTransactional, OutboundHuman, false, true, &ancient, now, ModeTemplate, "", ""},
		{"messenger marketing outside refused", "messenger", contracts.PurposeMarketing, OutboundAutomated, false, false, &old, now, "", "", "marketing"},
		{"messenger marketing template refused", "messenger", contracts.PurposeMarketing, OutboundAutomated, false, true, &old, now, "", "", "marketing"},
		{"messenger human within 7 days", "messenger", contracts.PurposeTransactional, OutboundHuman, false, false, &old, now, ModeTag, TagHumanAgent, ""},
		{"instagram human within 7 days", "instagram", contracts.PurposeTransactional, OutboundHuman, false, false, &old, now, ModeTag, TagHumanAgent, ""},
		{"human after 7 days refused", "instagram", contracts.PurposeTransactional, OutboundHuman, false, false, &ancient, now, "", "", "7 days"},
		{"messenger human after 7 days refused", "messenger", contracts.PurposeTransactional, OutboundHuman, false, false, &ancient, now, "", "", "7 days"},
		{"human with no inbound refused", "messenger", contracts.PurposeTransactional, OutboundHuman, false, false, nil, now, "", "", "7 days"},
		{"automated transactional refused (no post-purchase tag)", "messenger", contracts.PurposeTransactional, OutboundAutomated, false, false, &old, now, "", "", "Messenger accepts only a person's reply"},
		{"automated within 7 days is still not human", "instagram", contracts.PurposeTransactional, OutboundAutomated, false, false, &old, now, "", "", "person"},
		{"order update after Meta retired the tag refused", "messenger", contracts.PurposeTransactional, OutboundOrderUpdate, false, false, &ancient, now, "", "", "POST_PURCHASE_UPDATE"},
		{"order update before retirement tagged", "messenger", contracts.PurposeTransactional, OutboundOrderUpdate, false, false, &oldThen, beforeRetirement, ModeTag, TagPostPurchase, ""},
		{"instagram never had the post-purchase tag", "instagram", contracts.PurposeTransactional, OutboundOrderUpdate, false, false, &oldThen, beforeRetirement, "", "", "Order updates on Instagram"},
	}
	for _, c := range cases {
		mode, tag, err := OutboundRule(c.ch, c.purpose, c.kind, c.window, c.template, c.last, c.at)
		if c.refused != "" {
			if err == nil || !errors.Is(err, contracts.ErrOutsideMessagingWindow) || !strings.Contains(err.Error(), c.refused) {
				t.Errorf("%s: err = %v, want outside_messaging_window explaining %q", c.name, err, c.refused)
			}
			if mode != "" || tag != "" {
				t.Errorf("%s: a refusal must not choose a mode (%s,%s)", c.name, mode, tag)
			}
			continue
		}
		if err != nil || mode != c.mode || tag != c.tag {
			t.Errorf("%s: got (%s,%s,%v) want (%s,%s)", c.name, mode, tag, err, c.mode, c.tag)
		}
	}
	if WindowOpen(nil, now, 24) || !WindowOpen(&recent, now, 24) || WindowOpen(&old, now, 24) || WindowOpen(&recent, now, 1) {
		t.Fatal("WindowOpen")
	}
	// Meta's 24 hours is a ceiling: a wider setting never keeps the window open (2026-12-05 review: 168 was allowed)
	thirty := now.Add(-30 * time.Hour)
	if WindowOpen(&old, now, 100) || WindowOpen(&thirty, now, 48) || WindowOpen(&thirty, now, 168) {
		t.Fatal("a messaging window wider than Meta's 24 hours was honoured")
	}
}

func TestMissingFields(t *testing.T) {
	addr := &contracts.Address{Line1: "House 5, Road 2", District: "Dhaka"}
	sized := CartLine{Sizes: []string{"M", "L"}, Colors: []string{"Black", "Maroon"}}
	cases := []struct {
		name        string
		c           ConvContext
		askQty      bool
		needContact bool
		want        []string
	}{
		{"empty cart, link only", ConvContext{}, false, false, nil},
		{"size then colour first", ConvContext{Cart: []CartLine{sized}}, false, true, []string{"size", "color", "name", "phone", "address"}},
		{"single colour is implicit", ConvContext{Cart: []CartLine{{Sizes: []string{"M"}, Size: "M", Colors: []string{"Black"}}}}, false, false, nil},
		{"quantity when asked", ConvContext{Cart: []CartLine{{Qty: 1}}}, true, false, []string{"quantity"}},
		{"quantity given", ConvContext{Cart: []CartLine{{Qty: 2, QtyGiven: true}}}, true, false, nil},
		{"address needs district", ConvContext{Name: "Rahim", Phone: "+8801711500001", Address: &contracts.Address{Line1: "Road 2"}}, false, true, []string{"address"}},
		{"complete", ConvContext{Name: "Rahim", Phone: "+8801711500001", Address: addr, Cart: []CartLine{{Sizes: []string{"M"}, Size: "M"}}}, true, true, []string{"quantity"}},
	}
	for _, c := range cases {
		if got := MissingFields(c.c, c.askQty, c.needContact); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func TestHandoffCheck(t *testing.T) {
	cfg := Settings{MinConfidence: 0.45, LowConfidenceHandoffAfter: 2, MaxAITurnsBeforeHandoff: 12,
		HandoffKeywords: []string{"human", "manager", "মানুষ"}}
	u := func(intent string, conf float64, sentiment string) brain.Understanding {
		return brain.Understanding{Intent: intent, Confidence: conf, Sentiment: brain.Sentiment{Label: sentiment}}
	}
	cases := []struct {
		name   string
		ctx    ConvContext
		u      brain.Understanding
		text   string
		reason string
	}{
		{"keyword whole word", ConvContext{}, u(brain.IntentSmalltalk, 0.9, ""), "I want a human please", HandoffCustomerRequest},
		{"keyword not inside a word", ConvContext{}, u(brain.IntentSmalltalk, 0.9, ""), "humane society", ""},
		{"bengali keyword substring", ConvContext{}, u(brain.IntentSmalltalk, 0.9, ""), "একজন মানুষের সাথে কথা বলব", HandoffCustomerRequest},
		{"handoff intent", ConvContext{}, u(brain.IntentHumanHandoff, 0.8, ""), "x", HandoffCustomerRequest},
		{"confident complaint", ConvContext{}, u(brain.IntentComplaint, 0.8, ""), "x", HandoffComplaint},
		{"unsure complaint is not handed off alone", ConvContext{}, u(brain.IntentComplaint, 0.3, ""), "x", ""},
		{"second negative message", ConvContext{NegativeStreak: 1}, u(brain.IntentSmalltalk, 0.9, "negative"), "x", HandoffComplaint},
		{"second low confidence", ConvContext{LowConfidenceStreak: 1}, u(brain.IntentPriceInquiry, 0.2, ""), "x", HandoffLowConfidence},
		{"first low confidence", ConvContext{}, u(brain.IntentPriceInquiry, 0.2, ""), "x", ""},
		{"unknown twice", ConvContext{UnknownStreak: 1}, u(brain.IntentUnknown, 0.6, ""), "x", HandoffLowConfidence},
		{"turn budget", ConvContext{AITurns: 12}, u(brain.IntentPriceInquiry, 0.9, ""), "x", HandoffPolicy},
		{"guardrail rejections", ConvContext{GuardrailRejections: 2}, u(brain.IntentPriceInquiry, 0.9, ""), "x", HandoffPolicy},
	}
	for _, c := range cases {
		cc := c.ctx
		d := handoffCheck(&cc, c.u, c.text, cfg)
		if d.Reason != c.reason || d.Handoff != (c.reason != "") {
			t.Errorf("%s: got %+v want %q", c.name, d, c.reason)
		}
	}
	// streaks reset on a confident, known, neutral message
	cc := ConvContext{LowConfidenceStreak: 1, UnknownStreak: 1, NegativeStreak: 1}
	handoffCheck(&cc, u(brain.IntentPriceInquiry, 0.9, "neutral"), "A2 koto", cfg)
	if cc.LowConfidenceStreak+cc.UnknownStreak+cc.NegativeStreak != 0 {
		t.Fatalf("streaks not reset: %+v", cc)
	}
}

func TestReplyLanguage(t *testing.T) {
	all := []string{"bn", "en", "banglish"}
	cases := []struct {
		detected, conv string
		allowed        []string
		fallback, want string
	}{
		{"en", "", all, "banglish", "en"},
		{"mixed", "", all, "banglish", "bn"},
		{"en", "bn", []string{"bn", "banglish"}, "banglish", "bn"},
		{"en", "", []string{"bn", "banglish"}, "banglish", "banglish"},
		{"", "", nil, "", "banglish"},
		{"fr", "", []string{"en"}, "", "en"},
		// brand guidelines §10.2 (UI review 2026-12-01): Banglish → Bengali script unless banglish is allowed
		{"banglish", "en", []string{"bn", "en"}, "bn", "bn"},
		{"", "banglish", []string{"bn", "en"}, "bn", "bn"},
		{"banglish", "", []string{"en"}, "en", "en"},
		{"banglish", "", all, "bn", "banglish"},
	}
	for _, c := range cases {
		if got := ReplyLanguage(c.detected, c.conv, c.allowed, c.fallback); got != c.want {
			t.Errorf("ReplyLanguage(%q,%q,%v,%q) = %q want %q", c.detected, c.conv, c.allowed, c.fallback, got, c.want)
		}
	}
}

func TestCaptureName(t *testing.T) {
	cases := map[string]string{
		"Rahim Uddin":             "Rahim Uddin",
		"amar nam Karim":          "Karim",
		"My name is Nadia Islam.": "Nadia Islam",
		"আমার নাম সুমাইয়া": "সুমাইয়া",
		"01711500001":     "",
		"House 12 Road 5": "",
		"":                "",
		"a b c d e f":     "",
		"price koto? A2":  "",
	}
	for in, want := range cases {
		if got := CaptureName(in); got != want {
			t.Errorf("CaptureName(%q) = %q want %q", in, got, want)
		}
	}
}

func TestVariantHelpers(t *testing.T) {
	v := func(size, color string) contracts.Product {
		return contracts.Product{ID: uuid.New(), Attributes: map[string]string{"size": size, "color": color}}
	}
	vs := []contracts.Product{v("XL", "Black"), v("L", "Black"), v("M", "Maroon"), v("M", "Black")}
	sizes, colors := variantOptions(vs)
	if !reflect.DeepEqual(sizes, []string{"M", "L", "XL"}) || !reflect.DeepEqual(colors, []string{"Black", "Maroon"}) {
		t.Fatalf("options: %v %v", sizes, colors)
	}
	if m := matchVariant(vs, "m", "black"); len(m) != 1 || m[0].ID != vs[3].ID {
		t.Fatalf("match m/black: %v", m)
	}
	if m := matchVariant(vs, "M", ""); len(m) != 2 {
		t.Fatalf("match M: %d", len(m))
	}
	if m := matchVariant(vs, "XL", "Maroon"); len(m) != 0 {
		t.Fatalf("XL maroon should not exist")
	}
	num := []string{"44", "38", "42", "Free", "40"}
	sortSizes(num)
	if !reflect.DeepEqual(num, []string{"Free", "38", "40", "42", "44"}) {
		t.Fatalf("numeric sizes: %v", num)
	}
	l := CartLine{ProductID: uuid.New()}
	if l.SellableID() != l.ProductID {
		t.Fatal("sellable without variant")
	}
	vid := uuid.New()
	l.VariantID = &vid
	if l.SellableID() != vid {
		t.Fatal("sellable with variant")
	}
}

func TestRecentInboundRateLimit(t *testing.T) {
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	c := ConvContext{RecentInbound: []time.Time{now.Add(-2 * time.Minute), now.Add(-30 * time.Second), now.Add(-10 * time.Second)}}
	if !recentInboundWithin(&c, now, 3) {
		t.Fatal("3 in the last minute must pass a limit of 3")
	}
	if len(c.RecentInbound) != 3 {
		t.Fatalf("old entries not trimmed: %v", c.RecentInbound)
	}
	if recentInboundWithin(&c, now, 3) {
		t.Fatal("4th message in a minute must be limited")
	}
	if !recentInboundWithin(&c, now, 0) {
		t.Fatal("0 = no limit")
	}
}

func TestGuardrail(t *testing.T) {
	facts := map[string]any{"price_minor": int64(185000), "order": map[string]any{"total_minor": int64(197000)},
		"checkout_url": "https://shop.example/o/abc", "phone": "01711500001"}
	cases := []struct {
		text string
		ok   bool
	}{
		{"Fleece Hoodie ৳1,850. Total ৳1,970 with delivery.", true},
		{"Dam 1850 taka", true},
		{"Dam ১৮৫০ টাকা", true},
		{"Special price ৳1,500 only today!", false},
		{"Order here: https://shop.example/o/abc", true},
		{"Pay at https://evil.example/pay", false},
		{"Call us at 01811500002", false},
		{"We will call 01711500001", true},
		{"Size M available", true},
	}
	for _, c := range cases {
		v := CheckReply(c.text, facts)
		if (len(v) == 0) != c.ok {
			t.Errorf("CheckReply(%q) = %v, want ok=%v", c.text, v, c.ok)
		}
	}
}

func TestSearchQueryAndKeywords(t *testing.T) {
	if q := searchQuery("Bhai fleece hoodie er dam koto? A2", []string{"A2"}); q != "fleece hoodie" {
		t.Fatalf("searchQuery = %q", q)
	}
	if q := searchQuery("koto?", nil); q != "" {
		t.Fatalf("chatter only: %q", q)
	}
	if !containsKeyword("talk to a manager", "manager") || containsKeyword("managerial", "manager") {
		t.Fatal("containsKeyword")
	}
}

func TestBusinessHours(t *testing.T) {
	b := BusinessHours{Enabled: true, Timezone: "Asia/Dhaka", Days: []string{"sat", "sun", "mon", "tue", "wed", "thu"}, Open: "10:00", Close: "20:00"}
	dhaka, _ := time.LoadLocation("Asia/Dhaka")
	cases := []struct {
		at   time.Time
		open bool
	}{
		{time.Date(2026, 11, 21, 11, 0, 0, 0, dhaka), true},  // Saturday 11:00
		{time.Date(2026, 11, 21, 20, 0, 0, 0, dhaka), false}, // closing time is exclusive
		{time.Date(2026, 11, 20, 12, 0, 0, 0, dhaka), false}, // Friday
		{time.Date(2026, 11, 22, 9, 59, 0, 0, dhaka), false},
	}
	for _, c := range cases {
		if got := b.IsOpen(c.at); got != c.open {
			t.Errorf("IsOpen(%s) = %v", c.at, got)
		}
	}
	night := BusinessHours{Enabled: true, Timezone: "Asia/Dhaka", Days: []string{"fri"}, Open: "18:00", Close: "02:00"}
	if !night.IsOpen(time.Date(2026, 11, 20, 23, 0, 0, 0, dhaka)) {
		t.Error("overnight window")
	}
	if (BusinessHours{}).IsOpen(time.Now()) != true {
		t.Error("disabled hours are always open")
	}
	if d := b.Describe(); d != "10:00–20:00, Sat–Thu" {
		t.Errorf("Describe = %q", d)
	}
}

func TestCatalogHandoffReason(t *testing.T) {
	for in, want := range map[string]string{HandoffManual: HandoffPolicy, HandoffComplaint: HandoffComplaint, "x": HandoffPolicy,
		HandoffLowConfidence: HandoffLowConfidence} {
		if got := catalogHandoffReason(in); got != want {
			t.Errorf("%s → %s want %s", in, got, want)
		}
	}
}

func TestSeedKeysMatchCRMCoordination(t *testing.T) {
	// crm.md §4.1: contact 1 → +8801711500001, PSID/IGSID formulas, wa_id = phone digits
	if p := seed.Phone(1); p != "+8801711500001" {
		t.Fatal(p)
	}
	if p := seed.Phone(8); p != "+8801811500008" {
		t.Fatal(p)
	}
	if id := seedExternalID("messenger", 9); id != "24"+"00007310071271" {
		t.Fatal(id)
	}
	if id := seedExternalID("instagram", 9); len(id) != 16 || !strings.HasPrefix(id, "17841") {
		t.Fatal(id)
	}
	if id := seedExternalID("whatsapp", 21); id != "8801815000021"[0:0]+strings.TrimPrefix(seed.Phone(21), "+") {
		t.Fatal(id)
	}
	if len(seedConversations()) < 12 {
		t.Fatal("the demo inbox needs at least 12 conversations")
	}
	ads := 0
	for _, c := range seedConversations() {
		if c.referral != nil {
			ads++
		}
		if !ValidChannel(c.channel) || !ValidStage(c.stage) {
			t.Errorf("%s: bad channel/stage", c.key)
		}
	}
	if ads == 0 {
		t.Error("no ad-referral conversation")
	}
}

// D-587: the agent speaks for the shop. An empty persona_name (the default) or a legacy vendor default becomes
// "<shop> assistant"; a merchant's own name is kept.
func TestPersonaNameSpeaksForTheShop(t *testing.T) {
	for _, c := range []struct{ configured, shop, want string }{
		{"", "Dhaka Threads", "Dhaka Threads assistant"},
		{"  ", "Dhaka Threads", "Dhaka Threads assistant"},
		{"Owletly", "Dhaka Threads", "Dhaka Threads assistant"},
		{"owletly", "Dhaka Threads", "Dhaka Threads assistant"},
		{"Nodi", "Dhaka Threads", "Nodi"},
		{"", "", "Shop assistant"},
	} {
		if got := personaName(c.configured, c.shop); got != c.want {
			t.Errorf("personaName(%q, %q) = %q, want %q", c.configured, c.shop, got, c.want)
		}
	}
	if msg := testMessage(personaName("", "Dhaka Threads")); strings.Contains(msg, "owl") || strings.Contains(msg, "Owletly") {
		t.Fatalf("test message names the vendor: %q", msg)
	}
}
