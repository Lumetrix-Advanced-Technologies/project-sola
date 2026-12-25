package shield_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/integrations/courier"
	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/telephony"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// Beta A13: owletly-brain's script on Owletly's gateway ends some answered calls in results no automated retry or
// approval should act on — the customer asked for a person (key 3), the person who answered is not the customer, or
// the customer confirmed but wants another address the call could not take down (no speech recognition yet). Each
// leaves the order in voice confirmation, waiting in the manual queue with the reason; nothing is approved or called
// again.
func TestAnsweredCallsThatNeedTheShopWaitForStaff(t *testing.T) {
	h := newHarness(t)
	sf := h.courierSim(t, "steadfast")
	tel := h.phoneSim(t)
	placed := func(phone string) (contracts.OrderSnapshot, string) {
		t.Helper()
		sf.SetHistory(phone, courier.History{Delivered: 6, Returned: 4}) // score 32: voice
		o := h.newOrder(t, phone, 150000, 12000)
		h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
		h.settle(t)
		v := h.view(t, o.ID)
		if len(v.Calls) != 1 || v.Calls[0].ProviderCallID == nil {
			t.Fatalf("%s: no call placed: %+v", phone, v.Calls)
		}
		return o, *v.Calls[0].ProviderCallID
	}
	deliver := func(body []byte) {
		t.Helper()
		sig := "sha256=" + ikit.SignHex(h.env.Deps.Integr.WebhookSecret(), body)
		testkit.Status(t, testkit.Do(t, h.env.Handler, "POST", "/hooks/shield/telephony", "", jsonRaw(body), ikit.SignatureHeader, sig), 200)
	}
	cases := []struct {
		phone, outcome, want string
	}{
		{"+8801711000631", telephony.OutcomeAgent, "speak to someone from the shop"},
		{"+8801711000632", telephony.OutcomeWrongPerson, "not the customer"},
		{"+8801711000633", telephony.OutcomeAddressChanged, "asked to change the delivery address"},
	}
	for _, c := range cases {
		o, callID := placed(c.phone)
		// what Owletly's gateway posts: completed, the script's outcome, the keys, no address (no speech recognition)
		body, _ := json.Marshal(telephony.Call{ID: callID, Status: telephony.StatusCompleted, Outcome: c.outcome, DTMF: "13", DurationSec: 41})
		deliver(body)
		v := h.view(t, o.ID)
		if h.orders.status(o.ID) != contracts.StatusVoiceConfirming || v.Verification.State != shield.StManualReview ||
			v.Verification.ReviewReason == nil || !strings.Contains(*v.Verification.ReviewReason, c.want) {
			t.Errorf("%s: order %s, verification %s (%v)", c.outcome, h.orders.status(o.ID), v.Verification.State, v.Verification.ReviewReason)
		}
		h.advance(t, 2*time.Hour) // no retry is scheduled and no poll changes it
		if n := len(h.view(t, o.ID).Calls); n != 1 {
			t.Errorf("%s: %d calls placed, want 1", c.outcome, n)
		}
	}
	// a confirmation with a corrected address still approves and applies it (the simulator's speech result)
	sf.SetHistory("+8801711000636", courier.History{Delivered: 6, Returned: 4})
	adr := h.newOrder(t, "+8801711000636", 150000, 12000)
	h.orderEvent(t, adr, contracts.StatusPendingVerification, nil)
	h.settle(t)
	h.advance(t, 2*time.Minute)
	if st := h.orders.status(adr.ID); st != contracts.StatusReadyForDispatch {
		t.Fatalf("a corrected address on the call: order is %s", st)
	}
	_ = tel
}

// TestVoiceGatewayEndToEnd: the whole chain on the real gateway (deploy/voice/tests/e2e.sh: Asterisk,
// owletly-voice-gateway and a softphone on a private network; skipped without OWLETLY_VOICE_E2E_URL). Integrations in
// live mode with only the platform credentials of Owletly's voice gateway, so the workspace (no telephony settings of
// its own) calls through it; owletly-brain answers with its structured Bangla script (the committed fixture of
// build_call_script). The softphone answers yes, yes, yes with DTMF, the gateway posts the signed result to this
// core's /hooks/shield/telephony, and applyCallResult approves the order: ready for dispatch. A second customer
// answers yes, yes, no: cancelled.
func TestVoiceGatewayEndToEnd(t *testing.T) {
	url := os.Getenv("OWLETLY_VOICE_E2E_URL")
	if url == "" {
		t.Skip("OWLETLY_VOICE_E2E_URL is not set: run deploy/voice/tests/e2e.sh")
	}
	fixture, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "telephony-gateway", "e2e", "testdata", "brain_script.json"))
	if err != nil {
		t.Fatalf("owletly-brain's script fixture: %v", err)
	}
	brainSrv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/voice/script" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"language":"bn","xml_lang":"bn-BD","ssml":"","turns":` + string(fixture) + `}`))
	}), ReadHeaderTimeout: 5 * time.Second}
	bl, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = brainSrv.Serve(bl) }()
	t.Cleanup(func() { _ = brainSrv.Close() })

	env := testkit.NewWith(t, []module.Module{shield.New()}, []testkit.Option{testkit.WithIntegrationsMode(config.ModeLive)})
	pc := config.PlatformCredentials{Voice: config.VoiceGateway{URL: url, APIKey: os.Getenv("OWLETLY_VOICE_E2E_API_KEY"),
		WebhookSecret: os.Getenv("OWLETLY_VOICE_E2E_WEBHOOK_SECRET"), CallerID: os.Getenv("OWLETLY_VOICE_E2E_CALLER_ID")}}
	env.Deps.Integr.SetPlatformCredentials(pc)
	env.Deps.Integr.SetBrain(brain.New("http://"+bl.Addr().String(), 3*time.Second, env.Deps.Log, brain.WithLiveData(true)))

	// this core's webhook endpoint, where the gateway's container reaches it (host.docker.internal)
	hl, err := net.Listen("tcp", os.Getenv("OWLETLY_VOICE_E2E_CORE_HOOK_LISTEN"))
	if err != nil {
		t.Fatal(err)
	}
	hookSrv := &http.Server{Handler: env.Handler, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = hookSrv.Serve(hl) }()
	t.Cleanup(func() { _ = hookSrv.Close() })

	h := &harness{env: env, orders: newFakeOrders(), msgr: &fakeMessenger{}, contacts: &fakeContacts{byID: map[uuid.UUID]contracts.Contact{}},
		ctx: context.Background()}
	ports.Replace[contracts.Orders](env.Deps.Ports, h.orders)
	ports.Replace[contracts.Messenger](env.Deps.Ports, h.msgr)
	ports.Replace[contracts.Contacts](env.Deps.Ports, h.contacts)
	harnessDefaults(t, h) // automated voice on, as once a trunk exists (the shipped default stays off, D-1683)
	h.setSettings(t, env.Tenant, map[string]any{"courier_history_providers": []any{}, "new_customer_policy": shield.PolicyVoice,
		"webhook_base_url": os.Getenv("OWLETLY_VOICE_E2E_CORE_HOOK_URL"), "voice_language": "bn",
		"voice_quiet_hours": map[string]any{"start": "00:00", "end": "00:00"}, "merchant_name": "রং বাজার"})

	confirm := h.newOrder(t, "+8801711000111", 150000, 12000) // the softphone presses 1 1 1
	decline := h.newOrder(t, "+8801711000112", 90000, 12000)  // 1 1 2
	for _, o := range []contracts.OrderSnapshot{confirm, decline} {
		h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	}
	h.settle(t) // places both calls through the gateway
	for _, o := range []contracts.OrderSnapshot{confirm, decline} {
		v := h.view(t, o.ID)
		if h.orders.status(o.ID) != contracts.StatusVoiceConfirming || len(v.Calls) != 1 || v.Calls[0].Provider != telephony.NameGateway ||
			v.Calls[0].ProviderCallID == nil || !strings.HasPrefix(*v.Calls[0].ProviderCallID, "ovc-") {
			t.Fatalf("%s: the call did not go through Owletly's gateway: order %s, %+v, verification %s: %v", o.Customer.Phone, h.orders.status(o.ID), v.Calls, v.Verification.State, deref(v.Verification.ReviewReason))
		}
		if !strings.Contains(string(v.Calls[0].Script), "আমি কি") { // the brain's structured Bangla script was sent
			t.Fatalf("script %s", v.Calls[0].Script)
		}
	}
	deadline := time.Now().Add(4 * time.Minute)
	for h.orders.status(confirm.ID) == contracts.StatusVoiceConfirming || h.orders.status(decline.ID) == contracts.StatusVoiceConfirming {
		if time.Now().After(deadline) {
			t.Fatalf("no result applied: %s / %s", h.orders.status(confirm.ID), h.orders.status(decline.ID))
		}
		time.Sleep(time.Second)
	}
	for _, c := range []struct {
		o      contracts.OrderSnapshot
		status contracts.OrderStatus
		call   string
		dtmf   string
	}{{confirm, contracts.StatusReadyForDispatch, shield.CallConfirmed, "111"}, {decline, contracts.StatusCancelled, shield.CallDeclined, "112"}} {
		v := h.view(t, c.o.ID)
		call := v.Calls[0]
		if h.orders.status(c.o.ID) != c.status || call.Status != c.call || call.DTMF == nil || *call.DTMF != c.dtmf || call.DurationS == nil || *call.DurationS < 10 {
			t.Errorf("%s: order %s, call %+v", c.o.Customer.Phone, h.orders.status(c.o.ID), call)
		}
		t.Logf("%s: order %s, call %s, keys %s, %ds", c.o.Customer.Phone, h.orders.status(c.o.ID), call.Status, *call.DTMF, *call.DurationS)
	}
	if n := len(h.outbox(t, env.Tenant, shield.EvVoiceCallCompleted)); n != 2 {
		t.Fatalf("%d voice_call.completed events, want 2", n)
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
