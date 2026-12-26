package live

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/qty"
)

func TestManifestIsValidAndDefaultsSatisfySchema(t *testing.T) {
	m := New().Manifest()
	if err := module.ValidateManifest(m); err != nil {
		t.Fatal(err)
	}
	sch, err := jsonschemax.Compile("settings/live", m.Settings.Schema)
	if err != nil {
		t.Fatal(err)
	}
	// round-trip through JSON like the settings store does
	b, _ := json.Marshal(m.Settings.Defaults)
	var defaults map[string]any
	_ = json.Unmarshal(b, &defaults)
	if err := sch.Validate(defaults); err != nil {
		t.Fatalf("defaults do not satisfy the schema: %v", err)
	}
	// every schema property has a default (the ops console renders them all)
	props := m.Settings.Schema["properties"].(map[string]any)
	for k := range props {
		if _, ok := m.Settings.Defaults[k]; !ok {
			t.Errorf("setting %s has no default", k)
		}
	}
	// spec-named settings exist with the spec defaults
	if defaults["lock_ttl_minutes"].(float64) != 15 || defaults["max_qty_per_comment"].(float64) != 5 || defaults["reply_publicly"] != false {
		t.Fatalf("spec defaults: %v", defaults)
	}
	for _, bad := range []map[string]any{
		{"lock_ttl_minutes": 0}, {"max_qty_per_comment": 1000}, {"reply_language": "fr"}, {"reply_on": []any{"spam"}},
		{"private_reply_template": map[string]any{"bn": "x"}}, {"unknown": 1},
	} {
		merged := map[string]any{}
		for k, v := range defaults {
			merged[k] = v
		}
		for k, v := range bad {
			merged[k] = v
		}
		if sch.Validate(merged) == nil {
			t.Errorf("schema accepted %v", bad)
		}
	}
	// actions are all implemented by RunAction (unknown keys are rejected there)
	keys := map[string]bool{}
	for _, a := range m.Actions {
		keys[a.Key] = true
	}
	for _, k := range []string{ActionEndSession, ActionReleaseExpiredClaim, ActionReplayComments} {
		if !keys[k] {
			t.Errorf("action %s missing", k)
		}
	}
	// publishes are the catalog's live.* names
	for _, e := range m.Publishes {
		if !strings.HasPrefix(e, "live.session.") && !strings.HasPrefix(e, "live.lock.") {
			t.Errorf("event %s is not in the event catalog §3.10", e)
		}
	}
}

func TestDefaultTemplatesRender(t *testing.T) {
	var cfg Settings
	b, _ := json.Marshal(settingsSpec().Defaults)
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{ReplyClaimed, ReplyClaimedNoURL, ReplyDuplicate, ReplyOutOfStock, ReplyPrice, ReplyNeedsVariant, ReplyUnknownCode, "public"} {
		for _, lang := range []string{"bn", "en"} {
			if cfg.template(kind, lang) == "" {
				t.Errorf("no %s template for %s", lang, kind)
			}
		}
	}
	if !cfg.repliesTo(ReplyClaimedNoURL) || cfg.repliesTo(ReplyUnknownCode) {
		t.Fatal("reply_on defaults")
	}
}

func testSettings(t *testing.T) Settings {
	t.Helper()
	var cfg Settings
	b, _ := json.Marshal(settingsSpec().Defaults)
	if err := json.Unmarshal(b, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestRenderReply(t *testing.T) {
	cfg := testSettings(t)
	now := time.Date(2026, 11, 18, 14, 0, 0, 0, time.UTC) // 20:00 Dhaka
	claim := &Claim{Status: ClaimLocked, CheckoutURL: "https://pay.example/c/abc", CreatedAt: now, ExpiresAt: now.Add(15 * time.Minute),
		Qty: qty.Int(2), UnitPriceMinor: 185000, Currency: "BDT"}
	base := Comment{AuthorName: "Nusrat Jahan", Parsed: Parsed{Language: "en"}, ReplyKind: ReplyClaimed,
		replyCtx: replyContext{Product: "Fleece Hoodie", ProductBN: "ফ্লিস হুডি", Variant: "M", Code: "A2", PriceMinor: 185000, Currency: "BDT",
			Qty: 2, Minutes: 15}}

	r, skip := renderReply(cfg, base, claim, now)
	if skip != "" || !strings.Contains(r.Text, "Hi Nusrat!") || !strings.Contains(r.Text, "Fleece Hoodie (M) × 2") ||
		!strings.Contains(r.Text, "৳3,700") || !strings.Contains(r.Text, "before 20:15") || r.Link != claim.CheckoutURL ||
		!strings.Contains(r.Text, claim.CheckoutURL) {
		t.Fatalf("en claimed: %q %s", r.Text, skip)
	}
	bn := base
	bn.Parsed.Language = "bn"
	r, _ = renderReply(cfg, bn, claim, now)
	if !strings.Contains(r.Text, "ফ্লিস হুডি") || !strings.Contains(r.Text, "২০:১৫") && !strings.Contains(r.Text, "20:15") {
		t.Fatalf("bn claimed: %q", r.Text)
	}
	// forced language
	cfg2 := cfg
	cfg2.ReplyLanguage = "en"
	if r, _ := renderReply(cfg2, bn, claim, now); !strings.Contains(r.Text, "Hi Nusrat") {
		t.Fatalf("forced en: %q", r.Text)
	}
	// the claim ended before the reply ran → no message with a dead link
	ended := *claim
	ended.Status = ClaimExpired
	if _, skip := renderReply(cfg, base, &ended, now); skip != "claim_not_open" {
		t.Fatalf("dead link reply: %s", skip)
	}
	if _, skip := renderReply(cfg, base, claim, now.Add(16*time.Minute)); skip != "claim_not_open" {
		t.Fatalf("expired link reply: %s", skip)
	}
	// price reply needs a price
	pq := base
	pq.ReplyKind = ReplyPrice
	if r, skip := renderReply(cfg, pq, nil, now); skip != "" || !strings.Contains(r.Text, "Fleece Hoodie: ৳1,850. Comment A2 to buy!") {
		t.Fatalf("price: %q %s", r.Text, skip)
	}
	pq.replyCtx.PriceMinor = 0
	if _, skip := renderReply(cfg, pq, nil, now); skip != "no_price" {
		t.Fatalf("price without price: %s", skip)
	}
	// anonymous viewer, no product name
	anon := base
	anon.AuthorName, anon.ReplyKind = "", ReplyOutOfStock
	anon.replyCtx.Product = ""
	if r, _ := renderReply(cfg, anon, nil, now); !strings.Contains(r.Text, "Sorry there, A2") {
		t.Fatalf("anon: %q", r.Text)
	}
	// duplicate re-sends the open claim's link with the claim's quantity
	dup := base
	dup.ReplyKind = ReplyDuplicate
	if r, skip := renderReply(cfg, dup, claim, now); skip != "" || !strings.Contains(r.Text, claim.CheckoutURL) {
		t.Fatalf("dup: %q %s", r.Text, skip)
	}
	if got := renderPublic(cfg, base); got != "✅ Nusrat, A2 is locked for you — check your inbox!" {
		t.Fatalf("public: %q", got)
	}
}

func TestConversionBP(t *testing.T) {
	for _, tc := range []struct{ conv, claims, want int }{{0, 0, 0}, {1, 3, 3333}, {2, 3, 6667}, {3, 3, 10000}, {1, 8, 1250}} {
		if got := conversionBP(tc.conv, tc.claims); got != tc.want {
			t.Errorf("%d/%d = %d, want %d", tc.conv, tc.claims, got, tc.want)
		}
	}
}

func TestVideoKeysAndCodeLookup(t *testing.T) {
	if got := videoKeys("1029_5550001"); len(got) != 2 || got[1] != "5550001" {
		t.Fatal(got)
	}
	if got := videoKeys("17841400000000"); len(got) != 1 {
		t.Fatal(got)
	}
	if videoKeys("  ") != nil {
		t.Fatal("blank")
	}
	if got := codeLookupKeys("A12"); len(got) != 2 || got[1] != "A-12" {
		t.Fatal(got)
	}
	if got := codeLookupKeys("123"); len(got) != 1 {
		t.Fatal(got)
	}
	if !IsLiveRef(ReservationRef(uuid.New())) || IsLiveRef("order:1") {
		t.Fatal("refs")
	}
}

func TestStreamCursorAndFeedState(t *testing.T) {
	now := time.Date(2026, 11, 18, 4, 0, 0, 123456789, time.UTC)
	c := encodeStreamCursor(now)
	got, ok, err := decodeStreamCursor(c)
	if err != nil || !ok || !got.Equal(now) {
		t.Fatalf("round trip %v %v %v", got, ok, err)
	}
	if _, ok, err := decodeStreamCursor(""); ok || err != nil {
		t.Fatal("empty cursor")
	}
	for _, bad := range []string{"abc", "-5", "0"} {
		if _, _, err := decodeStreamCursor(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	fs := newFeedState(now)
	if !fs.fresh("c:1", 1, now.Add(time.Second)) || fs.fresh("c:1", 1, now.Add(time.Second)) || !fs.fresh("c:1", 2, now.Add(2*time.Second)) {
		t.Fatal("dedupe by id + rev")
	}
	if !fs.cursor.Equal(now.Add(2 * time.Second)) {
		t.Fatal("cursor follows the newest change")
	}
	fs.fresh("c:2", 1, now.Add(time.Minute))
	fs.prune()
	if _, ok := fs.sent["c:1"]; ok {
		t.Fatal("old entries pruned")
	}
	if _, ok := fs.sent["c:2"]; !ok {
		t.Fatal("recent entries kept")
	}
}

func TestBroker(t *testing.T) {
	b := newBroker()
	tid, sid := uuid.New(), uuid.New()
	ch, cancel := b.subscribe(tid, sid)
	b.notify(tid, sid)
	b.notify(tid, sid) // coalesced, never blocks
	select {
	case <-ch:
	default:
		t.Fatal("no wake-up")
	}
	b.notify(tid, uuid.New())
	select {
	case <-ch:
		t.Fatal("woken by another session")
	default:
	}
	if b.connections() != 1 {
		t.Fatal("connections")
	}
	cancel()
	if b.connections() != 0 {
		t.Fatal("unsubscribe")
	}
	var nilBroker *broker
	nilBroker.notify(tid, sid) // safe
}

func TestSettingsHelpers(t *testing.T) {
	cfg := testSettings(t)
	ttl := 7
	if cfg.lockTTL(Session{}) != 15*time.Minute || cfg.lockTTL(Session{LockTTLMinutes: &ttl}) != 7*time.Minute {
		t.Fatal("lock ttl")
	}
	if cfg.grace() != time.Minute {
		t.Fatal("grace")
	}
	opts, err := cfg.parseOptions(Session{CodePattern: "("})
	if err == nil || opts.CodePattern != defaultCodeRe {
		t.Fatal("a broken session pattern must fall back to the default and report the error")
	}
	opts, err = cfg.parseOptions(Session{CodePattern: `(?i)(p)(\d+)`})
	if err != nil || Parse("p7", opts).Code != "P7" {
		t.Fatal("session pattern")
	}
}

func TestPermanentSendError(t *testing.T) {
	cases := map[error]bool{
		errStop:                             false, // plain errors (network) retry
		apperr.Unavailable("x", "down"):     false,
		contracts.ErrNoChannelIdentity:      true,
		contracts.ErrOutsideMessagingWindow: true,
		apperr.Invalid("bad"):               true,
	}
	for err, want := range cases {
		if permanentSendError(err) != want {
			t.Errorf("%v", err)
		}
	}
}
