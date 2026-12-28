package gateway

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// brainScript is owletly-brain's /v1/voice/script shape (voice.py build_call_script): greeting → identity_check →
// read_order → confirm_address → confirm_order → closings, keys 1 yes / 2 no / 3 agent.
func brainScript() []ScriptTurn {
	yesNo := func() *Expect {
		return &Expect{DTMF: map[string]string{"1": "yes", "2": "no", "3": "agent"}, TimeoutS: 6, MaxRetries: 1}
	}
	return []ScriptTurn{
		{ID: "greeting", Kind: "say", Text: "আসসালামু আলাইকুম। Rong Bazar থেকে আপনার অর্ডার কনফার্ম করার জন্য এটি একটি স্বয়ংক্রিয় কল।",
			SSML: `<speak xml:lang="bn-BD">আসসালামু আলাইকুম। <break time="300ms"/> Rong Bazar থেকে আপনার অর্ডার কনফার্ম করার জন্য এটি একটি স্বয়ংক্রিয় কল।</speak>`,
			Next: map[string]string{"default": "identity_check"}},
		{ID: "identity_check", Kind: "ask", Text: "আমি কি Rahim-এর সাথে কথা বলছি? হ্যাঁ হলে ১ চাপুন, না হলে ২ চাপুন।", Expect: yesNo(),
			Next:     map[string]string{"yes": "read_order", "no": "closing_wrong_person", "agent": "closing_agent", "no_input": "closing_no_response"},
			Reprompt: "দুঃখিত, আপনার উত্তর বুঝতে পারিনি।"},
		{ID: "read_order", Kind: "say", Text: "আপনার অর্ডার নম্বর DT-1। সর্বমোট ১,৫০০ টাকা।", SSML: "<speak>সর্বমোট এক হাজার পাঁচশো টাকা।</speak>",
			Next: map[string]string{"default": "confirm_address"}},
		{ID: "confirm_address", Kind: "ask", Text: "ঠিকানা সঠিক হলে ১ চাপুন, ভুল হলে ২ চাপুন।", Expect: yesNo(),
			Next:     map[string]string{"yes": "confirm_order", "no": "closing_address_change", "agent": "closing_agent", "no_input": "closing_no_response"},
			Reprompt: "দুঃখিত, আপনার উত্তর বুঝতে পারিনি।"},
		{ID: "confirm_order", Kind: "ask", Text: "নিশ্চিত করতে ১ চাপুন, বাতিল করতে ২ চাপুন।", Expect: yesNo(),
			Next:     map[string]string{"yes": "closing_confirmed", "no": "closing_cancelled", "agent": "closing_agent", "no_input": "closing_no_response"},
			Reprompt: "দুঃখিত, আপনার উত্তর বুঝতে পারিনি।"},
		{ID: "closing_confirmed", Kind: "end", Text: "ধন্যবাদ! আপনার অর্ডার নিশ্চিত করা হয়েছে।", Outcome: "confirmed"},
		{ID: "closing_cancelled", Kind: "end", Text: "আপনার অর্ডার বাতিল করা হয়েছে।", Outcome: "cancelled"},
		{ID: "closing_address_change", Kind: "end", Text: "আমাদের প্রতিনিধি ঠিকানার জন্য যোগাযোগ করবেন।", Outcome: "address_change"},
		{ID: "closing_wrong_person", Kind: "end", Text: "দুঃখিত, বিরক্ত করার জন্য।", Outcome: "wrong_person"},
		{ID: "closing_agent", Kind: "end", Text: "আমাদের প্রতিনিধি শীঘ্রই কল করবেন।", Outcome: "agent"},
		{ID: "closing_no_response", Kind: "end", Text: "আমরা পরে আবার কল করব।", Outcome: "no_response"},
	}
}

// linearTurns is owletly-core's heuristic script (integrations/brain/heuristic.go).
var linearTurns = []string{"আসসালামু আলাইকুম Rahim, Rong Bazar থেকে একটি স্বয়ংক্রিয় কল।", "আপনার ১,৫০০ টাকার অর্ডারটি Mirpur ঠিকানায় পাঠানো হবে।",
	"অর্ডার নিশ্চিত করতে ১ চাপুন, বাতিল করতে ২ চাপুন, আমাদের প্রতিনিধির সাথে কথা বলতে ৩ চাপুন।"}

func (h *harness) post(key string, body any, auth string) (*http.Response, Call, problem) {
	h.t.Helper()
	raw, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, h.api.URL+"/calls", bytes.NewReader(raw))
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var c Call
	var p problem
	if resp.StatusCode < 300 {
		_ = json.Unmarshal(b, &c)
	} else {
		_ = json.Unmarshal(b, &p)
	}
	return resp, c, p
}

func (h *harness) place(to string, script []ScriptTurn, turns []string) Call {
	h.t.Helper()
	ref := "order-" + to + ":voice:1"
	resp, c, p := h.post(ref, CallRequest{Ref: ref, To: to, Language: "bn", Script: script, Turns: turns,
		CallbackURL: h.hooks.srv.URL + "/hooks/shield/telephony", MaxDurationSec: 120}, "Bearer "+testKey)
	if resp.StatusCode != http.StatusCreated || c.Status != StatusQueued || !strings.HasPrefix(c.ID, "ovc-") || c.Ref != ref {
		h.t.Fatalf("place %s: HTTP %d %+v %+v", to, resp.StatusCode, c, p)
	}
	return c
}

func (h *harness) get(id string) Call {
	h.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, h.api.URL+"/calls/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var c Call
	_ = json.NewDecoder(resp.Body).Decode(&c)
	return c
}

// final waits for the call's signed result webhook and checks GET /calls agrees with it.
func (h *harness) final(id string) Call {
	h.t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case b := <-h.hooks.arrived:
			var c Call
			if err := json.Unmarshal(b, &c); err != nil {
				h.t.Fatal(err)
			}
			if c.ID != id {
				continue
			}
			if !Final(c.Status) {
				h.t.Fatalf("webhook with a non-final status %s", c.Status)
			}
			if got := h.get(id); got.Status != c.Status || got.Outcome != c.Outcome || got.DTMF != c.DTMF {
				h.t.Fatalf("GET /calls %+v disagrees with the webhook %+v", got, c)
			}
			return c
		case <-deadline:
			h.t.Fatalf("no result webhook for %s (now %+v)", id, h.get(id))
		}
	}
}

// The customer walks owletly-brain's script with keys; each path ends in the outcome core maps: confirmed (1 1 1),
// declined (1 1 2), address change (1 2), a person (3), wrong person (2). Keys are recorded in order, and every
// prompt was fetched by "Asterisk" from the gateway's media URL.
func TestScriptPathsEndInTheirOutcomes(t *testing.T) {
	h := newHarness(t, nil)
	cases := []struct {
		to, outcome, dtmf string
		played            []string
	}{
		{"+8801711000111", OutcomeConfirmed, "111", []string{"greeting", "identity_check", "read_order", "confirm_address", "confirm_order", "closing_confirmed"}},
		{"+8801711000112", OutcomeDeclined, "112", []string{"greeting", "identity_check", "read_order", "confirm_address", "confirm_order", "closing_cancelled"}},
		{"+8801711000012", OutcomeAddressChanged, "12", []string{"greeting", "identity_check", "read_order", "confirm_address", "closing_address_change"}},
		{"+8801711000003", OutcomeAgent, "3", []string{"greeting", "identity_check", "closing_agent"}},
		{"+8801711000002", OutcomeWrongPerson, "2", []string{"greeting", "identity_check", "closing_wrong_person"}},
	}
	for _, c := range cases {
		call := h.place(c.to, brainScript(), nil)
		got := h.final(call.ID)
		if got.Status != StatusCompleted || got.Outcome != c.outcome || got.DTMF != c.dtmf || !reflect.DeepEqual(got.Played, c.played) ||
			got.AnsweredAt == nil || got.EndedAt == nil || got.SpokenSec <= 0 || got.TTS != "fake" || got.Provider != Provider {
			t.Errorf("%s: %+v", c.to, got)
		}
	}
	// the SSML's words were spoken (numbers as words), the text where there is no SSML
	joined := strings.Join(h.tts.texts, "\n")
	if !strings.Contains(joined, "সর্বমোট এক হাজার পাঁচশো টাকা।") || !strings.Contains(joined, "আমি কি Rahim-এর সাথে কথা বলছি?") {
		t.Fatalf("spoken: %s", joined)
	}
	h.ast.mu.Lock()
	silences := h.ast.silences
	h.ast.mu.Unlock()
	if silences == 0 {
		t.Fatal("no line silence while waiting for a key")
	}
	if _, hangups := h.ast.counts(); hangups < len(cases) {
		t.Fatalf("the gateway hung up %d calls of %d", hangups, len(cases))
	}
	// every prompt was a file in the media directory Asterisk reads; none is left once the calls ended
	h.ast.mu.Lock()
	played := h.ast.plays
	h.ast.mu.Unlock()
	for _, media := range played {
		for _, m := range media {
			if !strings.HasPrefix(m, "sound:"+h.cfg.MediaDir+"/") {
				t.Fatalf("played %s, not a file of the media directory", m)
			}
		}
	}
	h.eventually("the prompts are removed", func() bool { left, _ := filepath.Glob(filepath.Join(h.cfg.MediaDir, "*")); return len(left) == 0 })
}

// No key at all: the question, the reprompt, the question again, then the no-response closing (unclear).
func TestScriptWithoutAnswerRepromptsThenEndsUnclear(t *testing.T) {
	h := newHarness(t, nil)
	call := h.place("+8801711000009", brainScript(), nil)
	got := h.final(call.ID)
	want := []string{"greeting", "identity_check", "identity_check", "identity_check", "closing_no_response"} // ask, reprompt, ask
	if got.Status != StatusCompleted || got.Outcome != OutcomeUnclear || got.DTMF != "" || !reflect.DeepEqual(got.Played, want) {
		t.Fatalf("%+v", got)
	}
}

// A plain list of turns (core's heuristic script): read, then one key; 1/2/3 confirm, cancel, a person (the brain's
// keys, BUG-1508); no key twice is unclear.
func TestPlainTurns(t *testing.T) {
	h := newHarness(t, nil)
	for to, want := range map[string]string{"+8801711000001": OutcomeConfirmed, "+8801711000003": OutcomeAgent,
		"+8801711000002": OutcomeDeclined, "+8801711000009": OutcomeUnclear, "+8801711000005": OutcomeUnclear} {
		call := h.place(to, nil, linearTurns)
		got := h.final(call.ID)
		if got.Status != StatusCompleted || got.Outcome != want {
			t.Errorf("%s: %+v", to, got)
		}
		wantPlayed := []string{"turn-0", "turn-1", "turn-2", "thanks"}
		if want == OutcomeUnclear { // silent (9), or a key the list does not offer (5) twice
			wantPlayed = []string{"turn-0", "turn-1", "turn-2", "turn-2"}
		}
		if !reflect.DeepEqual(got.Played, wantPlayed) {
			t.Errorf("%s played %v", to, got.Played)
		}
	}
}

// Calls that are never answered: busy, ringing out, the engine refusing the originate, no voice for the prompts.
func TestUnansweredAndFailedCalls(t *testing.T) {
	h := newHarness(t, nil)
	if got := h.final(h.place("+8801711000008", brainScript(), nil).ID); got.Status != StatusBusy || got.HangupCause != 17 || got.Outcome != "" {
		t.Errorf("busy: %+v", got)
	}
	if got := h.final(h.place("+8801711000007", brainScript(), nil).ID); got.Status != StatusNoAnswer || got.HangupCause != 19 || got.DurationSec != 0 {
		t.Errorf("no answer: %+v", got)
	}
	h.ast.mu.Lock()
	h.ast.originateErr = errors.New("ari: POST /channels: HTTP 500")
	h.ast.mu.Unlock()
	if got := h.final(h.place("+8801711000011", brainScript(), nil).ID); got.Status != StatusFailed || got.Reason != "originate_failed" {
		t.Errorf("originate: %+v", got)
	}
	h.ast.mu.Lock()
	h.ast.originateErr = nil
	h.ast.mu.Unlock()
	h.tts.mu.Lock()
	h.tts.fail = true
	h.tts.mu.Unlock()
	n, _ := h.ast.counts()
	if got := h.final(h.place("+8801711000021", brainScript(), nil).ID); got.Status != StatusFailed || got.Reason != "tts_failed" {
		t.Errorf("tts: %+v", got)
	}
	if m, _ := h.ast.counts(); m != n {
		t.Fatal("a call without its prompts was dialled")
	}
}

// The maximum duration cuts a call that is still talking; a customer who hangs up mid-script ends unclear.
func TestMaxDurationAndHangUp(t *testing.T) {
	h := newHarness(t, nil)
	h.ast.setPlayFor(400 * time.Millisecond)
	h.gw.cfg.MaxDuration = 600 * time.Millisecond // below the 20 s floor a request may ask for: the gateway's own cap
	got := h.final(h.place("+8801711000009", brainScript(), nil).ID)
	if got.Status != StatusCompleted || got.Outcome != OutcomeUnclear || got.Reason != "max_duration" || got.DurationSec > 2 {
		t.Fatalf("max duration: %+v", got)
	}
	h.gw.cfg.MaxDuration = 20 * time.Second
	h.ast.setPlayFor(20 * time.Millisecond)
	got = h.final(h.place("+8801711000004", brainScript(), nil).ID)
	if got.Status != StatusCompleted || got.Outcome != OutcomeUnclear || got.Reason != "hung_up" || got.HangupCause != 16 || len(got.Played) != 1 {
		t.Fatalf("hung up: %+v", got)
	}
}

// The API's refusals: authentication, the Idempotency-Key, validation (E.164, the allowed prefixes, a callback
// host outside the allow-list, a script naming a missing turn), quiet hours, caps, and an engine without a trunk.
func TestAPIRefusals(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.CallbackHosts = []string{"127.0.0.1"}
		c.MaxPerNumber = 2
		c.Quiet, _ = ParseQuietHours("21:00-09:00", dhaka())
	})
	ok := CallRequest{To: "+8801711000111", Turns: linearTurns}
	auth := "Bearer " + testKey
	check := func(name string, key string, body any, auth string, status int, code string) {
		t.Helper()
		resp, _, p := h.post(key, body, auth)
		if resp.StatusCode != status || p.Code != code {
			t.Errorf("%s: HTTP %d %+v, want %d %s", name, resp.StatusCode, p, status, code)
		}
	}
	check("no key", "k1", ok, "", 401, "unauthorized")
	check("wrong key", "k1", ok, "Bearer "+strings.Repeat("x", 40), 401, "unauthorized")
	check("no idempotency key", "", ok, auth, 400, "idempotency_key_required")
	check("not e164", "k2", CallRequest{To: "01711000111", Turns: linearTurns}, auth, 400, "invalid_request")
	check("abroad", "k3", CallRequest{To: "+447700900123", Turns: linearTurns}, auth, 400, "invalid_request")
	check("bd landline", "k3", CallRequest{To: "+88029550000", Turns: linearTurns}, auth, 400, "invalid_request")
	check("language", "k4", CallRequest{To: "+8801711000111", Language: "fr", Turns: linearTurns}, auth, 400, "invalid_request")
	check("no script", "k5", CallRequest{To: "+8801711000111"}, auth, 400, "invalid_request")
	check("callback host", "k6", CallRequest{To: "+8801711000111", Turns: linearTurns, CallbackURL: "https://evil.example/hook"}, auth, 400, "invalid_request")
	check("callback creds", "k6", CallRequest{To: "+8801711000111", Turns: linearTurns, CallbackURL: "http://u:p@127.0.0.1/hook"}, auth, 400, "invalid_request")
	bad := brainScript()
	bad[0].Next = map[string]string{"default": "nowhere"}
	check("dangling next", "k7", CallRequest{To: "+8801711000111", Script: bad}, auth, 400, "invalid_request")
	bad = brainScript()
	bad[1].Expect.DTMF["12"] = "yes"
	check("two-digit key", "k7", CallRequest{To: "+8801711000111", Script: bad}, auth, 400, "invalid_request")

	// quiet hours: 21:30 in Dhaka (15:30 UTC) is inside 21:00-09:00; the answer says when they end (09:00 = 03:00 UTC)
	h.setNow(time.Date(2026, 12, 26, 15, 30, 0, 0, time.UTC))
	resp, _, p := h.post("k8", ok, auth)
	if resp.StatusCode != 422 || p.Code != "quiet_hours" || p.RetryAt != "2026-12-27T03:00:00Z" {
		t.Fatalf("quiet hours: %d %+v", resp.StatusCode, p)
	}
	h.setNow(time.Date(2026, 12, 26, 6, 0, 0, 0, time.UTC)) // 12:00 in Dhaka

	// a trunk is required
	h.ast.mu.Lock()
	h.ast.trunkMissing = true
	h.ast.mu.Unlock()
	check("no trunk", "k9", ok, auth, 503, "trunk_not_configured")
	h.ast.mu.Lock()
	h.ast.trunkMissing = false
	h.ast.mu.Unlock()

	// per-number cap: two calls to one number in 24 hours, the third is refused
	for i, key := range []string{"n1", "n2"} {
		resp, c, _ := h.post(key, CallRequest{To: "+8801711000009", Turns: linearTurns}, auth)
		if resp.StatusCode != 201 {
			t.Fatalf("call %d: %d", i, resp.StatusCode)
		}
		h.eventually("the call ends", func() bool { return Final(h.get(c.ID).Status) })
	}
	resp, _, p = h.post("n3", CallRequest{To: "+8801711000009", Turns: linearTurns}, auth)
	if resp.StatusCode != 429 || p.Code != "callee_limit" || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("callee limit: %d %+v", resp.StatusCode, p)
	}
	// ... but a retry of an accepted call is answered with that call, whatever the caps say
	resp, again, _ := h.post("n1", CallRequest{To: "+8801711000009", Turns: linearTurns}, auth)
	if resp.StatusCode != 200 || again.Ref != "n1" || !Final(again.Status) {
		t.Fatalf("idempotent retry: %d %+v", resp.StatusCode, again)
	}
}

// One Idempotency-Key is one call: the same key again (even with a re-rendered script) answers that call and dials
// nothing; the key for another number is a conflict. Concurrency is capped.
func TestIdempotencyAndConcurrency(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.MaxConcurrent = 1 })
	h.ast.setPlayFor(150 * time.Millisecond)
	auth := "Bearer " + testKey
	req := CallRequest{Ref: "o1:voice:1", To: "+8801711000111", Script: brainScript()}
	resp, first, _ := h.post("o1:voice:1", req, auth)
	if resp.StatusCode != 201 {
		t.Fatalf("first: %d", resp.StatusCode)
	}
	req.Script[0].Text = "আসসালামু আলাইকুম, আবার।" // the brain phrased it again
	resp, second, _ := h.post("o1:voice:1", req, auth)
	if resp.StatusCode != 200 || second.ID != first.ID {
		t.Fatalf("retry: %d %+v", resp.StatusCode, second)
	}
	resp, _, p := h.post("o1:voice:1", CallRequest{Ref: "o1:voice:1", To: "+8801711000112", Script: brainScript()}, auth)
	if resp.StatusCode != 409 || p.Code != "idempotency_conflict" {
		t.Fatalf("conflict: %d %+v", resp.StatusCode, p)
	}
	resp, _, p = h.post("o2:voice:1", CallRequest{To: "+8801711000111", Script: brainScript()}, auth)
	if resp.StatusCode != 429 || p.Code != "busy" {
		t.Fatalf("second line: %d %+v", resp.StatusCode, p)
	}
	h.eventually("the call ends", func() bool { return Final(h.get(first.ID).Status) })
	if n, _ := h.ast.counts(); n != 1 {
		t.Fatalf("%d originates for one key", n)
	}
}

// Results are delivered signed (HMAC-SHA256 over the exact body), retried after a failure, and given up after a
// refusal (core polls GET /calls then). The script's personal data is not kept after the call.
func TestWebhookSignatureRetryAndDataMinimisation(t *testing.T) {
	h := newHarness(t, nil)
	h.hooks.mu.Lock()
	h.hooks.fails = 2
	h.hooks.mu.Unlock()
	call := h.place("+8801711000111", brainScript(), nil)
	h.final(call.ID)
	rec, _ := h.gw.store.get(call.ID)
	if rec.Webhook.Attempts != 3 || rec.Webhook.DeliveredAt == nil || rec.Request.Script != nil || rec.Request.Turns != nil {
		t.Fatalf("record %+v", rec.Webhook)
	}
	body := h.hooks.bodies[len(h.hooks.bodies)-1]
	m := hmac.New(sha256.New, []byte(testSecret))
	m.Write(body)
	if Sign(testSecret, body) != "sha256="+hex.EncodeToString(m.Sum(nil)) {
		t.Fatal("signature is not HMAC-SHA256 hex")
	}

	h.hooks.mu.Lock()
	h.hooks.status = http.StatusUnauthorized
	h.hooks.mu.Unlock()
	call = h.place("+8801711000112", brainScript(), nil)
	h.eventually("the webhook is given up", func() bool { r, _ := h.gw.store.get(call.ID); return r.Webhook.GaveUp })
	if r, _ := h.gw.store.get(call.ID); r.Webhook.Attempts != 1 {
		t.Fatalf("a refused webhook was retried: %+v", r.Webhook)
	}
}

// A restart: the store keeps calls (idempotency survives), a call cut mid-way ends failed (gateway_restart) and its
// result is delivered; old settled records are purged.
func TestRestartRecoveryAndRetention(t *testing.T) {
	dir := t.TempDir()
	h := newHarness(t, func(c *Config) { c.StateDir = dir })
	done := h.place("+8801711000111", brainScript(), nil)
	h.final(done.ID)
	// a call the previous process was in the middle of
	cut := record{Call: Call{Provider: Provider, ID: "ovc-cut", Ref: "o9:voice:1", To: "+8801711000111", Status: StatusRinging, QueuedAt: h.clock()},
		Key: "o9:voice:1", Hash: "x", Request: CallRequest{To: "+8801711000111", Turns: linearTurns, CallbackURL: h.hooks.srv.URL + "/hooks/shield/telephony"}}
	b, _ := json.Marshal(cut)
	if err := os.WriteFile(filepath.Join(dir, "ovc-cut.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	h.gw.Stop()

	h2 := &harness{t: t, ast: newFakeAsterisk(t), tts: h.tts, hooks: h.hooks, now: h.clock()}
	store, err := OpenStore(dir, 7*24*time.Hour, h2.clock)
	if err != nil {
		t.Fatal(err)
	}
	h2.start(h.cfg, store)
	got := h2.final("ovc-cut")
	if got.Status != StatusFailed || got.Reason != "gateway_restart" {
		t.Fatalf("cut call: %+v", got)
	}
	if r, _ := store.get("ovc-cut"); r.Request.Turns != nil {
		t.Fatal("the cut call's turns were kept")
	}
	resp, again, _ := h2.post("order-+8801711000111:voice:1", CallRequest{Ref: "order-+8801711000111:voice:1", To: "+8801711000111", Script: brainScript()}, "Bearer "+testKey)
	if resp.StatusCode != 200 || again.ID != done.ID {
		t.Fatalf("idempotency after a restart: %d %+v", resp.StatusCode, again)
	}
	info, _ := os.Stat(filepath.Join(dir, done.ID+".json"))
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("record mode %v", info.Mode().Perm())
	}
	// the hook server has the cut call's result once final returns, but the gateway marks it delivered only after the
	// answer comes back: wait for that mark, or the purge may run first and keep the record (a CI flake, 2026-12-26)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if r, _ := store.get("ovc-cut"); r.Webhook.DeliveredAt != nil || r.Webhook.GaveUp {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the cut call's result was never marked delivered")
		}
	}
	h2.setNow(h2.clock().Add(8 * 24 * time.Hour))
	if n := store.purge(); n != 2 {
		t.Fatalf("purged %d", n)
	}
	if _, err := os.Stat(filepath.Join(dir, done.ID+".json")); !os.IsNotExist(err) {
		t.Fatal("a purged record's file is still there")
	}
}

// The event stream reconnects; a call whose channel ended while it was down ends instead of waiting forever.
func TestEventStreamReconnects(t *testing.T) {
	h := newHarness(t, nil)
	h.ast.setPlayFor(2 * time.Second)
	call := h.place("+8801711000111", brainScript(), nil)
	h.eventually("the call is answered", func() bool { return h.get(call.ID).AnsweredAt != nil })
	h.ast.mu.Lock()
	h.ast.streamErrs = 2
	h.ast.mu.Unlock()
	h.ast.vanish(call.ID)
	h.ast.drop()
	got := h.final(call.ID)
	if got.Status != StatusCompleted || got.Outcome != OutcomeUnclear || got.Reason != "hung_up" {
		t.Fatalf("%+v", got)
	}
	if !h.gw.Ready() {
		t.Fatal("not reconnected")
	}
}

func TestQuietHours(t *testing.T) {
	q, err := ParseQuietHours("21:00-09:00", dhaka())
	if err != nil {
		t.Fatal(err)
	}
	at := func(h, m int) time.Time { return time.Date(2026, 12, 26, h, m, 0, 0, dhaka()) }
	for _, c := range []struct {
		t    time.Time
		in   bool
		ends time.Time
	}{{at(20, 59), false, time.Time{}}, {at(21, 0), true, at(9, 0).AddDate(0, 0, 1)}, {at(3, 0), true, at(9, 0)}, {at(9, 0), false, time.Time{}}} {
		in, ends := q.Inside(c.t)
		if in != c.in || !ends.Equal(c.ends) {
			t.Errorf("%s: %v until %s", c.t, in, ends)
		}
	}
	day, _ := ParseQuietHours("13:00-14:00", time.UTC)
	if in, _ := day.Inside(time.Date(2026, 1, 1, 13, 30, 0, 0, time.UTC)); !in {
		t.Fatal("a window inside one day")
	}
	for _, off := range []string{"", "off", "00:00-00:00"} {
		q, err := ParseQuietHours(off, time.UTC)
		if in, _ := q.Inside(time.Now()); err != nil || in || !q.Off() {
			t.Errorf("%q: %v", off, err)
		}
	}
	for _, bad := range []string{"21-09", "25:00-09:00", "21:00"} {
		if _, err := ParseQuietHours(bad, time.UTC); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestConfigFromEnv(t *testing.T) {
	env := map[string]string{"OWLETLY_VOICE_GATEWAY_API_KEY": testKey, "OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET": testSecret,
		"OWLETLY_VOICE_ARI_PASSWORD": "ari-password-0123456789", "OWLETLY_VOICE_GATEWAY_CALLER_ID": "+8809610000000",
		"OWLETLY_VOICE_QUIET_HOURS": "22:00-08:00", "OWLETLY_VOICE_MAX_DURATION_SECONDS": "240", "OWLETLY_VOICE_ALLOWED_PREFIXES": "+8801, +8809",
		"OWLETLY_VOICE_DIAL_FORMAT": "national", "OWLETLY_VOICE_STATE_DIR": "", "OWLETLY_VOICE_TTS_VOICE": "bn-female"}
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	c, err := FromEnv(lookup)
	if err != nil {
		t.Fatal(err)
	}
	if c.Quiet.String() != "22:00-08:00" || c.MaxDuration != 240*time.Second || !reflect.DeepEqual(c.AllowedPrefixes, []string{"+8801", "+8809"}) ||
		c.StateDir != "" || c.CallerID != "+8809610000000" || c.TTS != "brain,espeak" || c.BrainVoice != "bn-female" {
		t.Fatalf("%+v", c)
	}
	g := &Gateway{cfg: c}
	if e := g.endpoint("+8801711000111"); e != "PJSIP/01711000111@trunk" {
		t.Fatalf("national dial string %s", e)
	}
	g.cfg.DialFormat = "e164"
	if e := g.endpoint("+8801711000111"); e != "PJSIP/+8801711000111@trunk" {
		t.Fatalf("e164 dial string %s", e)
	}
	// OWLETLY_VOICE_CALLBACK_HOSTS takes hosts and origins (compose passes owletly-core's OWLETLY_PUBLIC_API_URL)
	env["OWLETLY_VOICE_CALLBACK_HOSTS"] = "api.owletly.com, https://core.example.net/, http://hooks.example.org:8443"
	c, err = FromEnv(lookup)
	if err != nil || !reflect.DeepEqual(c.CallbackHosts, []string{"api.owletly.com", "core.example.net", "hooks.example.org:8443"}) {
		t.Fatalf("callback hosts %q %v", c.CallbackHosts, err)
	}
	g.cfg = c
	for raw, ok := range map[string]bool{"https://core.example.net/hooks/shield/telephony": true, "https://api.owletly.com/hooks/x": true,
		"http://hooks.example.org:8443/hooks": true, "https://hooks.example.org/hooks": false, "https://evil.example.net/hooks": false} {
		if err := g.checkCallback(raw); (err == nil) != ok {
			t.Errorf("checkCallback(%q) = %v", raw, err)
		}
	}
	for _, bad := range []string{"https://core.example.net/api", "ftp://core.example.net", "https://u@core.example.net", "https://"} {
		env["OWLETLY_VOICE_CALLBACK_HOSTS"] = bad
		if _, err := FromEnv(lookup); err == nil || !strings.Contains(err.Error(), "OWLETLY_VOICE_CALLBACK_HOSTS") {
			t.Errorf("OWLETLY_VOICE_CALLBACK_HOSTS=%q accepted: %v", bad, err)
		}
	}
	delete(env, "OWLETLY_VOICE_CALLBACK_HOSTS")
	for k, v := range map[string]string{"OWLETLY_VOICE_GATEWAY_API_KEY": "short", "OWLETLY_VOICE_ARI_PASSWORD": "", "OWLETLY_VOICE_MEDIA_DIR": "media", "OWLETLY_VOICE_QUIET_HOURS": "late",
		"OWLETLY_VOICE_MAX_DURATION_SECONDS": "5", "OWLETLY_VOICE_ALLOWED_PREFIXES": "", "OWLETLY_VOICE_GATEWAY_WEBHOOK_SECRET": testKey,
		"OWLETLY_VOICE_TTS_VOICE": "a voice; rm -rf"} {
		old := env[k]
		env[k] = v
		if _, err := FromEnv(lookup); err == nil {
			t.Errorf("%s=%q accepted", k, v)
		}
		env[k] = old
	}
	if maskPhone("+8801711000111") != "+88017******11" {
		t.Fatal(maskPhone("+8801711000111"))
	}
}

// owletly-brain's real script (the e2e fixture, build_call_script's turns as core passes them) is a valid request,
// and every turn's kind is inferred the brain's way: the closings end, the questions ask.
func TestBrainScriptFixtureIsAValidRequest(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "e2e", "testdata", "brain_script.json"))
	if err != nil {
		t.Fatal(err)
	}
	var script []ScriptTurn
	if err := json.Unmarshal(b, &script); err != nil {
		t.Fatal(err)
	}
	g := &Gateway{cfg: testConfig()}
	req := CallRequest{To: "+8801711000111", Language: "bn", Script: script}
	if err := g.validate(&req); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]string{}
	for _, turn := range script {
		turn.Kind = "" // as if the brain had sent no kind
		kinds[turn.ID] = turn.kind()
	}
	if kinds["greeting"] != "say" || kinds["identity_check"] != "ask" || kinds["closing_confirmed"] != "end" || kinds["read_order"] != "say" {
		t.Fatalf("kinds %v", kinds)
	}
}
