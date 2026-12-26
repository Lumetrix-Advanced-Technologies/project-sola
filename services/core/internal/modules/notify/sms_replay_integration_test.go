package notify

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// Phase-1 review gap (2026-12-07): the Android gateway's signed callbacks were accepted any number of times inside
// their ±5 minute window, so a captured STOP could be replayed after the person had replied START. The nonce store
// (replayedCallback) acknowledges a repeat without applying it.
func TestSMSCallbackReplayIsIgnored(t *testing.T) {
	h := newHarness(t)
	s := h.m.svc
	const key = "android-webhook-key-for-tests"
	s.tr.receipts[messaging.ProviderAndroid] = messaging.NewAndroid(messaging.AndroidConfig{WebhookKey: key}, nil)
	ts := strconv.FormatInt(h.env.Clock.Now().Unix(), 10)
	android := func(word string) (body []byte, sig string) {
		body, _ = json.Marshal(map[string]any{"event": "sms:received",
			"payload": map[string]any{"phoneNumber": "+8801711000777", "message": word}})
		return body, messaging.AndroidSign(key, body, ts)
	}
	post := func(body []byte, sig string) int {
		return h.env.Do(t, "POST", "/hooks/notify/sms/android", "", body, "X-Signature", sig, "X-Timestamp", ts).Code
	}
	stop, stopSig := android("STOP")
	if code := post(stop, stopSig); code != 204 {
		t.Fatalf("stop %d", code)
	}
	if _, sup, _ := suppressedFor(h, ChannelSMS, "+8801711000777"); !sup {
		t.Fatal("STOP not applied")
	}
	start, startSig := android("START")
	if code := post(start, startSig); code != 204 {
		t.Fatalf("start %d", code)
	}
	if _, sup, _ := suppressedFor(h, ChannelSMS, "+8801711000777"); sup {
		t.Fatal("START not applied")
	}
	// the captured STOP, replayed inside its signature's window: acknowledged (the gateway must not retry) but ignored
	if code := post(stop, stopSig); code != 204 {
		t.Fatalf("replayed stop %d", code)
	}
	if _, sup, _ := suppressedFor(h, ChannelSMS, "+8801711000777"); sup {
		t.Fatal("a replayed STOP was applied again")
	}
	// review 2026-12-08: the gateway's hex signature verifies in any letter case, so the same capture with the
	// signature upper-cased must be the same callback for the nonce store (it was a "new" one before)
	if strings.ToUpper(stopSig) == stopSig {
		t.Fatal("test needs a signature with hex letters")
	}
	if code := post(stop, strings.ToUpper(stopSig)); code != 204 {
		t.Fatalf("replayed stop, upper-case signature %d", code)
	}
	if _, sup, _ := suppressedFor(h, ChannelSMS, "+8801711000777"); sup {
		t.Fatal("a replayed STOP with an upper-cased signature was applied again")
	}
	// review 2026-12-11: the identity was every provider's signature header together, so the same capture with a
	// header the gateway never verifies added (another provider's signature) was a "new" callback again. Only what
	// the receiving provider verified identifies a callback now.
	for _, extra := range [][2]string{{"X-Twilio-Signature", "anything"}, {"X-Owletly-Signature", "sha256=00"}} {
		if code := h.env.Do(t, "POST", "/hooks/notify/sms/android", "", stop, "X-Signature", stopSig, "X-Timestamp", ts, extra[0], extra[1]).Code; code != 204 {
			t.Fatalf("replayed stop with %s %d", extra[0], code)
		}
		if _, sup, _ := suppressedFor(h, ChannelSMS, "+8801711000777"); sup {
			t.Fatalf("a replayed STOP with an unverified %s header was applied again", extra[0])
		}
	}
	// a forged signature never reaches the nonce store (and stays 401)
	if code := post(stop, "00"); code != 401 {
		t.Fatalf("forged %d", code)
	}
	// the simulator's signed receipts are covered too
	sim, _ := json.Marshal(messaging.SimulatorReceipt{From: "+8801711000778", Text: "stop"})
	simPost := func() int {
		return h.env.Do(t, "POST", "/hooks/notify/sms/simulator", "", sim, "X-Owletly-Signature", s.tr.smsSim.Sign(sim)).Code
	}
	if code := simPost(); code != 204 {
		t.Fatalf("sim stop %d", code)
	}
	must.NoErr(t, s.unsuppressOptOut(h.ctx, "+8801711000778"))
	if code := simPost(); code != 204 {
		t.Fatalf("sim replay %d", code)
	}
	if _, sup, _ := suppressedFor(h, ChannelSMS, "+8801711000778"); sup {
		t.Fatal("a replayed simulator STOP was applied again")
	}
	// the simulator signs the body only: a timestamp or another signature header added does not make it new
	if code := h.env.Do(t, "POST", "/hooks/notify/sms/simulator", "", sim, "X-Owletly-Signature", s.tr.smsSim.Sign(sim),
		"X-Timestamp", ts, "X-Signature", "ab").Code; code != 204 {
		t.Fatalf("sim replay with extra headers %d", code)
	}
	if _, sup, _ := suppressedFor(h, ChannelSMS, "+8801711000778"); sup {
		t.Fatal("a replayed simulator STOP with unverified headers was applied again")
	}
}
