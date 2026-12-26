package brain

import (
	"context"
	"encoding/json"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHeuristicUnderstandTable(t *testing.T) {
	h := NewHeuristic()
	ctx := context.Background()
	cases := []struct {
		name     string
		text     string
		context  map[string]any
		intent   string
		codes    []string
		size     string
		qty      int
		phone    string
		district string
	}{
		{name: "banglish price with code", text: "A2 er dam koto?", intent: IntentPriceInquiry, codes: []string{"A2"}},
		{name: "bengali price", text: "এটার দাম কত?", intent: IntentPriceInquiry},
		{name: "greeting", text: "Assalamu alaikum", intent: IntentGreeting},
		{name: "order with size and qty", text: "A6 M size 2ta nibo", intent: IntentOrderIntent, codes: []string{"A6"}, size: "M", qty: 2},
		{name: "weak yes plus order is an order", text: "ji, order korbo", intent: IntentOrderIntent},
		{name: "yes while awaiting confirmation", text: "ha", context: map[string]any{"awaiting": "confirmation"}, intent: IntentConfirmOrder},
		{name: "no while awaiting confirmation", text: "na thak", context: map[string]any{"awaiting": "confirmation"}, intent: IntentCancelOrder},
		{name: "bare size when asked", text: "XL", context: map[string]any{"awaiting": "size"}, intent: IntentOrderIntent, size: "XL"},
		{name: "bare letter size when asked", text: "m", context: map[string]any{"awaiting": "size"}, intent: IntentOrderIntent, size: "M"},
		{name: "bare quantity when asked", text: "3", context: map[string]any{"awaiting": "quantity"}, intent: IntentOrderIntent, qty: 3},
		{name: "phone when asked", text: "01711500001", context: map[string]any{"awaiting": "phone"}, intent: IntentProvidePhone, phone: "+8801711500001"},
		{name: "bengali digits phone", text: "আমার নম্বর ০১৮১১৫০০০০২", intent: IntentProvidePhone, phone: "+8801811500002"},
		{name: "address", text: "House 12, Road 5, Dhanmondi, Dhaka", intent: IntentProvideAddress, district: "Dhaka"},
		{name: "address when asked without cue", text: "Mirpur 10 Dhaka", context: map[string]any{"awaiting": "address"}, intent: IntentProvideAddress, district: "Dhaka"},
		{name: "handoff", text: "manush er sathe kotha bolte chai", intent: IntentHumanHandoff},
		{name: "complaint", text: "product ta kharap, chera", intent: IntentComplaint},
		{name: "status", text: "amar parcel kothay? kobe pabo", intent: IntentOrderStatus},
		{name: "cancel", text: "order ta cancel koren", intent: IntentCancelOrder},
		{name: "bare code", text: "A12", intent: IntentProductInquiry, codes: []string{"A12"}},
		{name: "no code from taka amount", text: "tk 500 er moddhe ki ache", codes: []string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			u, err := h.Understand(ctx, UnderstandRequest{Text: c.text, Context: c.context})
			must.NoErr(t, err)
			if c.intent != "" && u.Intent != c.intent {
				t.Errorf("intent = %s, want %s", u.Intent, c.intent)
			}
			if c.codes != nil && strings.Join(u.Entities.ProductCodes, ",") != strings.Join(c.codes, ",") {
				t.Errorf("codes = %v, want %v", u.Entities.ProductCodes, c.codes)
			}
			if c.size != "" && u.Entities.Size != c.size {
				t.Errorf("size = %q, want %q", u.Entities.Size, c.size)
			}
			if c.qty != 0 && (u.Entities.Quantity == nil || *u.Entities.Quantity != c.qty) {
				t.Errorf("qty = %v, want %d", u.Entities.Quantity, c.qty)
			}
			if c.phone != "" && u.Entities.Phone != c.phone {
				t.Errorf("phone = %q, want %q", u.Entities.Phone, c.phone)
			}
			if c.district != "" && u.Entities.District != c.district {
				t.Errorf("district = %q, want %q", u.Entities.District, c.district)
			}
		})
	}
}

// "Welcome to Dhaka Threads Ltd.." reached shoppers of every shop whose name ends in a full stop.
func TestHeuristicGreetingShopNameEndingInAFullStop(t *testing.T) {
	h := NewHeuristic()
	for name, want := range map[string]string{"Dhaka Threads Ltd.": "Welcome to Dhaka Threads Ltd. How", "Dhaka Threads": "Welcome to Dhaka Threads. How"} {
		r, _ := h.Reply(context.Background(), ReplyRequest{Intent: IntentGreeting, Language: LangEnglish, Persona: map[string]any{"shop_name": name}, Message: "hello"})
		if !strings.Contains(r.Text, want) || strings.Contains(r.Text, "..") {
			t.Errorf("greeting for %q = %q, want %q", name, r.Text, want)
		}
		for _, lang := range []string{LangBengali, LangBanglish} {
			r, _ := h.Reply(context.Background(), ReplyRequest{Intent: IntentGreeting, Language: lang, Persona: map[string]any{"shop_name": name}})
			if strings.Contains(r.Text, "..") {
				t.Errorf("%s greeting for %q = %q", lang, name, r.Text)
			}
		}
	}
}

func TestHeuristicReplyIsGroundedInFacts(t *testing.T) {
	h := NewHeuristic()
	ctx := context.Background()
	r, _ := h.Reply(ctx, ReplyRequest{Intent: IntentPriceInquiry, Language: LangBanglish, Facts: map[string]any{
		"product_name": "Fleece Hoodie", "product_code": "A2", "price_minor": 145000, "in_stock": true, "sizes": []any{"M", "L"}}})
	for _, want := range []string{"Fleece Hoodie (A2)", "৳1,450", "M, L", "Stock e ache"} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("price reply %q lacks %q", r.Text, want)
		}
	}
	r, _ = h.Reply(ctx, ReplyRequest{Intent: IntentPriceInquiry, Language: LangEnglish})
	if strings.Contains(r.Text, "৳") {
		t.Fatalf("reply stated a price without facts: %q", r.Text)
	}
	r, _ = h.Reply(ctx, ReplyRequest{Intent: IntentOrderIntent, Language: LangBengali, Facts: map[string]any{"missing": []any{"size", "phone"}}})
	if !strings.Contains(r.Text, "সাইজ") || !strings.Contains(r.Text, "মোবাইল নম্বর") {
		t.Fatalf("missing fields not asked: %q", r.Text)
	}
	r, _ = h.Reply(ctx, ReplyRequest{Intent: IntentOrderIntent, Language: LangEnglish, Facts: map[string]any{
		"missing": []any{}, "order": map[string]any{"items": []any{map[string]any{"name": "Hoodie", "quantity": 2, "size": "M"}}, "total_minor": 300000}}})
	if !strings.Contains(r.Text, "2 × Hoodie (M)") || !strings.Contains(r.Text, "৳3,000") || !strings.Contains(r.Text, "confirm") {
		t.Fatalf("summary: %q", r.Text)
	}
	r, _ = h.Reply(ctx, ReplyRequest{Intent: IntentConfirmOrder, Language: LangBanglish, Facts: map[string]any{
		"order_number": "SO-2026-000001", "status": "pending_verification", "total_minor": 300000}})
	if !strings.Contains(r.Text, "SO-2026-000001") || !strings.Contains(r.Text, "৳3,000") || strings.Contains(r.Text, "confirm hoyeche") {
		t.Fatalf("confirm: %q", r.Text)
	}
	r, _ = h.Reply(ctx, ReplyRequest{Intent: IntentOrderStatus, Language: LangEnglish, Facts: map[string]any{
		"order": map[string]any{"number": "SO-1", "status": "dispatched", "tracking_id": "TRK1", "courier": "steadfast"}}})
	if !strings.Contains(r.Text, "courier") || !strings.Contains(r.Text, "TRK1") {
		t.Fatalf("status: %q", r.Text)
	}
	if formatTaka(145050) != "৳1,450.50" || formatTaka(12345600) != "৳1,23,456" {
		t.Fatalf("formatTaka: %s %s", formatTaka(145050), formatTaka(12345600))
	}
}

// BUG-0821: the customer's "yes" on an order still in shield's checks was answered "Your order … is confirmed",
// although verification may still cancel it or require an advance. It is received; confirmed comes at
// ready_for_dispatch (D-796). The fallback says what the brain's template says.
func TestHeuristicConfirmOrderBeforeVerification(t *testing.T) {
	h := NewHeuristic()
	claims := []string{"is confirmed", "কনফার্ম হয়েছে", "confirm hoyeche"}
	reply := func(lang, status string) string {
		t.Helper()
		r, err := h.Reply(context.Background(), ReplyRequest{Intent: IntentConfirmOrder, Language: lang, Facts: map[string]any{
			"order": map[string]any{"number": "SO-1042", "status": status, "total_minor": 176000}}})
		must.NoErr(t, err)
		if !strings.Contains(r.Text, "SO-1042") || !strings.Contains(r.Text, "৳1,760") {
			t.Fatalf("%s/%s lost the order number or total: %q", lang, status, r.Text)
		}
		return r.Text
	}
	for _, lang := range []string{LangBengali, LangBanglish, LangEnglish} {
		for _, status := range []string{"pending_verification", "voice_confirming", "advance_required"} {
			text := reply(lang, status)
			for _, c := range claims {
				if strings.Contains(text, c) {
					t.Errorf("%s/%s claims the order is confirmed: %q", lang, status, text)
				}
			}
			if !strings.Contains(text, "পেয়েছি") && !strings.Contains(text, "peyechi") && !strings.Contains(text, "received") {
				t.Errorf("%s/%s does not say the order was received: %q", lang, status, text)
			}
		}
		for _, status := range []string{"ready_for_dispatch", "dispatched", "delivered"} {
			if text := reply(lang, status); !strings.Contains(text, claims[0]) && !strings.Contains(text, claims[1]) && !strings.Contains(text, claims[2]) {
				t.Errorf("%s/%s does not say confirmed: %q", lang, status, text)
			}
		}
	}
}

func TestHTTPClientSTTAndVoiceTurns(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/stt":
			var in map[string]any
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &in)
			if in["audio_base64"] == "" || in["language"] != "bn" {
				w.WriteHeader(400)
				return
			}
			_, _ = io.WriteString(w, `{"text":"ami A2 nibo","language":"banglish","confidence":0.9,"provider":"test"}`)
		case "/v1/voice/script":
			_, _ = io.WriteString(w, `{"turns":[{"id":"intro","text":"Hello","ssml":"<s>Hello</s>"},{"id":"confirm","text":"Press 1"}],"ssml":"<speak/>","language":"bn","xml_lang":"bn-BD"}`)
		case "/v1/understand":
			_, _ = io.WriteString(w, `{"language":"bn","normalized_text":"x","intent":"complaint","confidence":0.8,"entities":{"product_codes":[]},"sentiment":"negative","sentiment_score":-0.7,"language_confidence":0.9,"alternatives":[]}`)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := New(srv.URL, 2*time.Second, nil)
	tr, err := c.Transcribe(context.Background(), TranscribeRequest{Audio: []byte("ogg")})
	if err != nil || tr.Text != "ami A2 nibo" {
		t.Fatalf("stt: %v %+v", err, tr)
	}
	vs, err := c.VoiceScript(context.Background(), VoiceScriptRequest{Language: "bn"})
	if err != nil || len(vs.Turns) != 2 || vs.Turns[0] != "Hello" || vs.TurnDetails[1].ID != "confirm" {
		t.Fatalf("voice turns must decode owletly-brain objects: %+v %v", vs, err)
	}
	u, err := c.Understand(context.Background(), UnderstandRequest{Text: "x"})
	if err != nil || u.Provider != ProviderBrain || u.Sentiment.Label != "negative" || u.Sentiment.Score != -0.7 {
		t.Fatalf("understand: %+v", u)
	}

	notImpl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotImplemented)
		_, _ = io.WriteString(w, `{"code":"provider_not_configured"}`)
	}))
	defer notImpl.Close()
	if _, err := New(notImpl.URL, time.Second, nil).Transcribe(context.Background(), TranscribeRequest{Audio: []byte("x")}); err != ErrSTTUnavailable {
		t.Fatalf("501 → ErrSTTUnavailable, got %v", err)
	}
	if _, err := New("", time.Second, nil).Transcribe(context.Background(), TranscribeRequest{Audio: []byte("x")}); err != ErrSTTUnavailable {
		t.Fatalf("no URL → ErrSTTUnavailable, got %v", err)
	}
	var plain VoiceScript
	if err := json.Unmarshal([]byte(`{"turns":["a","b"],"ssml":"s"}`), &plain); err != nil || len(plain.Turns) != 2 {
		t.Fatalf("string turns: %+v %v", plain, err)
	}
}

// BUG-1508: core's fallback script (the heuristic, used when owletly-brain does not answer) gives the keys the meaning
// owletly-brain's structured script gives them (owletly_brain.voice: 1 yes, 2 no, 3 a person), in the same words, so a
// customer's 3 never means "change the address" on one call and "a person" on the next.
func TestFallbackVoiceScriptKeysMatchTheBrains(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "brain", "src", "owletly_brain", "voice.py"))
	must.NoErr(t, err)
	brainPy := string(src)
	if !strings.Contains(brainPy, `DTMF = {"1": "yes", "2": "no", "3": "agent"}`) {
		t.Fatal("owletly-brain's DTMF map moved: align core's fallback script with it")
	}
	h := NewHeuristic()
	for lang, phrase := range map[string]string{"bn": "আমাদের প্রতিনিধির সাথে কথা বলতে ৩ চাপুন।", "en": "press 3 to speak to a representative."} {
		vs, err := h.VoiceScript(context.Background(), VoiceScriptRequest{Language: lang, Order: map[string]any{"customer_name": "Rahim"}})
		if err != nil || len(vs.Turns) == 0 {
			t.Fatalf("%s: %v %v", lang, vs, err)
		}
		last := vs.Turns[len(vs.Turns)-1]
		if !strings.Contains(last, phrase) || !strings.Contains(brainPy, phrase) {
			t.Errorf("%s: core's key prompt %q and the brain's do not both say %q", lang, last, phrase)
		}
		if strings.Contains(last, "address") || strings.Contains(last, "ঠিকানা") {
			t.Errorf("%s: key prompt still offers an address change: %q", lang, last)
		}
	}
}
