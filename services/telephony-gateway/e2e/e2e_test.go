// Package e2e drives the real voice gateway (deploy/voice/compose.voice.yml with deploy/voice/tests/compose.e2e.yml:
// Asterisk, owletly-voice-gateway and a softphone on a private network) over its HTTP API, as owletly-core does.
// deploy/voice/tests/e2e.sh starts the stack and sets the variables; without OWLETLY_VOICE_E2E_URL every test skips.
//
//	OWLETLY_VOICE_E2E_URL            the gateway's API (http://127.0.0.1:18070)
//	OWLETLY_VOICE_E2E_API_KEY        its bearer key
//	OWLETLY_VOICE_E2E_WEBHOOK_SECRET the secret it signs results with
//	OWLETLY_VOICE_E2E_HOOK_LISTEN    where this test receives the webhooks (0.0.0.0:18071)
//	OWLETLY_VOICE_E2E_HOOK_URL       the same, as the gateway's container reaches it (http://host.docker.internal:18071)
//	OWLETLY_VOICE_E2E_SOFTPHONE      the softphone's container (its recordings are read back with docker exec)
package e2e

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/telephony-gateway/internal/gateway"
	"github.com/patihash/owletly/telephony-gateway/internal/speech"
)

type env struct {
	url, key, secret, hookListen, hookURL, softphone string
}

func setup(t *testing.T) env {
	t.Helper()
	e := env{url: os.Getenv("OWLETLY_VOICE_E2E_URL"), key: os.Getenv("OWLETLY_VOICE_E2E_API_KEY"), secret: os.Getenv("OWLETLY_VOICE_E2E_WEBHOOK_SECRET"),
		hookListen: os.Getenv("OWLETLY_VOICE_E2E_HOOK_LISTEN"), hookURL: os.Getenv("OWLETLY_VOICE_E2E_HOOK_URL"), softphone: os.Getenv("OWLETLY_VOICE_E2E_SOFTPHONE")}
	if e.url == "" {
		t.Skip("OWLETLY_VOICE_E2E_URL is not set: run deploy/voice/tests/e2e.sh")
	}
	return e
}

// sink receives the gateway's result webhooks and keeps those whose signature verifies.
type sink struct {
	mu      sync.Mutex
	secret  string
	results map[string]gateway.Call
	forged  int
}

func (s *sink) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Header.Get(gateway.SignatureHeader) != gateway.Sign(s.secret, buf.Bytes()) {
		s.forged++
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var c gateway.Call
	if err := json.Unmarshal(buf.Bytes(), &c); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	s.results[c.ID] = c
	_, _ = w.Write([]byte(`{"status":"ok"}`))
}

func (s *sink) result(id string) (gateway.Call, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.results[id]
	return c, ok
}

func listen(t *testing.T, e env) *sink {
	t.Helper()
	s := &sink{secret: e.secret, results: map[string]gateway.Call{}}
	ln, err := net.Listen("tcp", e.hookListen)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return s
}

func (e env) post(t *testing.T, req gateway.CallRequest) gateway.Call {
	t.Helper()
	b, _ := json.Marshal(req)
	r, _ := http.NewRequest(http.MethodPost, e.url+"/calls", bytes.NewReader(b))
	r.Header.Set("Authorization", "Bearer "+e.key)
	r.Header.Set("Idempotency-Key", req.Ref)
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var c gateway.Call
	_ = json.NewDecoder(resp.Body).Decode(&c)
	if resp.StatusCode != http.StatusCreated || c.ID == "" {
		t.Fatalf("POST /calls %s: HTTP %d %+v", req.To, resp.StatusCode, c)
	}
	return c
}

func (e env) waitReady(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for {
		resp, err := http.Get(e.url + "/readyz")
		if err == nil {
			var out map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&out)
			resp.Body.Close()
			if resp.StatusCode == 200 && out["trunk"] != "not_configured" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the gateway is not ready: %v", err)
		}
		time.Sleep(time.Second)
	}
}

// recording reads what the softphone heard on a call to number.
func (e env) recording(t *testing.T, number string) []int16 {
	t.Helper()
	if e.softphone == "" {
		t.Skip("OWLETLY_VOICE_E2E_SOFTPHONE is not set")
	}
	var out []byte
	var err error
	for i := 0; i < 10; i++ { // MixMonitor closes the file just after the hangup
		out, err = exec.Command("docker", "exec", e.softphone, "cat", "/run/softphone/rec/"+strings.TrimPrefix(number, "+")+".wav").Output()
		if err == nil && len(out) > 44 {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("recording of %s: %v", number, err)
	}
	s, rate, err := speech.DecodeWAV(out)
	if err != nil || rate != 8000 {
		t.Fatalf("recording of %s: rate %d, %v", number, rate, err)
	}
	return s
}

// scriptJSON is owletly-brain's script for a sample order: build_call_script's turns, written by
// services/brain's `python -m owletly_brain.voice` equivalent (README.md "Tests" shows the command).
//
//go:embed testdata/brain_script.json
var scriptJSON string

// brainScript is owletly-brain's script for a sample order (build_call_script), as owletly-core passes it.
func brainScript() []gateway.ScriptTurn {
	var turns []gateway.ScriptTurn
	if err := json.Unmarshal([]byte(scriptJSON), &turns); err != nil {
		panic(err)
	}
	return turns
}

// The gateway places real SIP calls through Asterisk to the softphone (which authenticates it with the trunk login),
// plays the Bangla script rendered by espeak-ng, reads the softphone's keys (RFC 4733 DTMF) and delivers each result
// as a signed webhook: confirmed, declined and the plain three-turn script; busy and an unanswered call end without
// an outcome. What the softphone heard is the script: seconds of speech, not silence.
func TestCallsThroughTheSoftphone(t *testing.T) {
	e := setup(t)
	hooks := listen(t, e)
	e.waitReady(t)
	cb := e.hookURL + "/hooks/shield/telephony"
	heuristic := plainScript
	run := time.Now().Format("150405")
	cases := []struct {
		to      string
		script  bool
		status  string
		outcome string
		dtmf    string
	}{
		{"+8801711000111", true, gateway.StatusCompleted, gateway.OutcomeConfirmed, "111"},
		{"+8801711000112", true, gateway.StatusCompleted, gateway.OutcomeDeclined, "112"},
		{"+8801711000001", false, gateway.StatusCompleted, gateway.OutcomeConfirmed, "1"},
		{"+8801711000008", true, gateway.StatusBusy, "", ""},
	}
	ids := map[string]string{}
	for _, c := range cases {
		req := gateway.CallRequest{Ref: "e2e-" + run + ":" + c.to, To: c.to, Language: "bn", CallbackURL: cb, MaxDurationSec: 150}
		if c.script {
			req.Script = brainScript()
		} else {
			req.Turns = heuristic
		}
		ids[c.to] = e.post(t, req).ID
	}
	deadline := time.Now().Add(4 * time.Minute)
	for _, c := range cases {
		var got gateway.Call
		for {
			var ok bool
			if got, ok = hooks.result(ids[c.to]); ok {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: no signed result webhook", c.to)
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Logf("%s: %s/%s dtmf %q, %ds, %.1fs spoken, played %v, cause %d, tts %s", c.to, got.Status, got.Outcome, got.DTMF, got.DurationSec,
			got.SpokenSec, got.Played, got.HangupCause, got.TTS)
		if got.Status != c.status || got.Outcome != c.outcome || got.DTMF != c.dtmf {
			t.Errorf("%s: %+v", c.to, got)
			continue
		}
		if c.status != gateway.StatusCompleted {
			continue
		}
		if got.TTS != "espeak" || got.SpokenSec < 5 || got.DurationSec < 5 {
			t.Errorf("%s: too little of the script was played: %+v", c.to, got)
		}
		rec := e.recording(t, c.to)
		heard := speech.VoicedSeconds(rec, 8000, 300)
		t.Logf("%s: the softphone heard %.1fs of speech", c.to, heard)
		if heard < 0.5*got.SpokenSec {
			t.Errorf("%s: the softphone heard %.1fs of speech for %.1fs of script", c.to, heard, got.SpokenSec)
		}
		// deploy/voice/tests/e2e.sh record: this call becomes the committed recorded call (testdata/recorded-call)
		if dir := os.Getenv("OWLETLY_VOICE_E2E_RECORD_DIR"); dir != "" && !c.script {
			if err := writeRecordedCall(dir, got, rec, heuristic, time.Now()); err != nil {
				t.Fatal(err)
			}
			t.Logf("%s: recorded call written to %s", c.to, dir)
		}
	}
	if hooks.forged != 0 {
		t.Fatalf("%d webhooks with a bad signature", hooks.forged)
	}
}

// Nobody answers: Asterisk's ring timeout ends the call (no_answer, Q.850 cause 19 or the like) and the result is
// delivered all the same.
func TestUnansweredCall(t *testing.T) {
	e := setup(t)
	hooks := listen(t, e)
	e.waitReady(t)
	c := e.post(t, gateway.CallRequest{Ref: "e2e-noanswer-" + time.Now().Format("150405"), To: "+8801711000007", Language: "bn",
		Turns: []string{"অর্ডার নিশ্চিত করতে ১ চাপুন।"}, CallbackURL: e.hookURL + "/hooks/shield/telephony"})
	deadline := time.Now().Add(90 * time.Second)
	for {
		if got, ok := hooks.result(c.ID); ok {
			if got.Status != gateway.StatusNoAnswer || got.AnsweredAt != nil {
				t.Fatalf("%+v", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no result webhook")
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// The gateway speaks with owletly-brain's voice (OWLETLY_VOICE_TTS=brain,espeak; deploy/voice/tests/e2e.sh starts the
// brain on the host with its TTS simulator, then recreates the gateway): the prompts are the brain's /v1/tts answers,
// the call records which voice spoke ("brain:simulator") and the softphone hears it. Skipped unless
// OWLETLY_VOICE_E2E_BRAIN_TTS=1 (the suite's second phase).
func TestCallWithTheBrainVoice(t *testing.T) {
	e := setup(t)
	if os.Getenv("OWLETLY_VOICE_E2E_BRAIN_TTS") != "1" {
		t.Skip("OWLETLY_VOICE_E2E_BRAIN_TTS is not 1: the gateway speaks with espeak-ng in this phase")
	}
	hooks := listen(t, e)
	e.waitReady(t)
	to := "+8801711000001"
	c := e.post(t, gateway.CallRequest{Ref: "e2e-brain-" + time.Now().Format("150405"), To: to, Language: "bn", Turns: plainScript,
		CallbackURL: e.hookURL + "/hooks/shield/telephony", MaxDurationSec: 120})
	deadline := time.Now().Add(2 * time.Minute)
	var got gateway.Call
	for {
		var ok bool
		if got, ok = hooks.result(c.ID); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no signed result webhook")
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("%s: %s/%s dtmf %q, %ds, %.1fs spoken, tts %s", to, got.Status, got.Outcome, got.DTMF, got.DurationSec, got.SpokenSec, got.TTS)
	if got.Status != gateway.StatusCompleted || got.Outcome != gateway.OutcomeConfirmed || got.DTMF != "1" || got.TTS != "brain:simulator" {
		t.Fatalf("%+v", got)
	}
	if heard := speech.VoicedSeconds(e.recording(t, to), 8000, 300); heard < 0.5*got.SpokenSec || got.SpokenSec < 2 {
		t.Fatalf("the softphone heard %.1fs of the brain's voice for %.1fs of script", heard, got.SpokenSec)
	}
}
