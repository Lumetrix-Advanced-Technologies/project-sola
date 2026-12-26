package integrations

import (
	"context"
	"testing"

	"github.com/patihash/owletly/core/internal/integrations/brain"
	"github.com/patihash/owletly/core/internal/integrations/telephony"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

func TestHubSimulatorModeCachesInstances(t *testing.T) {
	h := NewHub(Options{Mode: config.ModeSimulator})
	a, err := h.Courier("steadfast", nil)
	must.NoErr(t, err)
	b, _ := h.Courier("steadfast", nil)
	if a != b {
		t.Fatal("simulator instances must be cached per kind+name so tests can inspect them")
	}
	for _, f := range []func() (any, error){
		func() (any, error) { return h.Wallet("bkash", nil) },
		func() (any, error) { return h.Telephony("", nil) },
		func() (any, error) { return h.Channel("messenger", nil) },
		func() (any, error) { return h.Ads("meta", nil) },
	} {
		if p, err := f(); err != nil || p == nil {
			t.Fatalf("resolve: %v", err)
		}
	}
	if len(h.Kinds()) != 8 { // + commerce (ADR-0025)
		t.Fatal("kinds")
	}
}

func TestHubLiveModeWithoutAdapter(t *testing.T) {
	h := NewHub(Options{Mode: config.ModeLive})
	if _, err := h.Courier("nonexistent", map[string]string{"k": "v"}); err == nil {
		t.Fatal("live mode resolved a missing adapter")
	}
	if _, err := h.Courier("simulator", nil); err == nil {
		t.Fatal("live mode resolved the simulator")
	}
}

func TestTelephonySimulatorOutcomeByLastDigit(t *testing.T) {
	h := NewHub(Options{})
	p, _ := h.Telephony("", nil)
	sim, err := telephony.AsSimulator(p)
	must.NoErr(t, err)
	ctx := context.Background()
	want := map[string]string{"+8801712345671": telephony.OutcomeConfirmed, "+8801712345675": telephony.OutcomeDeclined,
		"+8801712345676": telephony.OutcomeAddressChanged}
	for phone, outcome := range want {
		c, err := p.PlaceCall(ctx, telephony.CallRequest{Ref: "r" + phone, To: phone, Language: "bn"})
		must.NoErr(t, err)
		got, err := p.GetCall(ctx, c.ID)
		if err != nil || got.Outcome != outcome {
			t.Errorf("%s: outcome %q (%v), want %q", phone, got.Outcome, err, outcome)
		}
	}
	again, _ := p.PlaceCall(ctx, telephony.CallRequest{Ref: "r+8801712345671", To: "+8801712345671"})
	if len(sim.Calls()) != 3 || again.ID == "" {
		t.Fatalf("PlaceCall must be idempotent per Ref: %d calls", len(sim.Calls()))
	}
}

func TestBrainHeuristicFallback(t *testing.T) {
	h := NewHub(Options{}) // no OWLETLY_BRAIN_URL → heuristics only
	b := h.Brain()
	if err := b.Health(context.Background()); err == nil {
		t.Fatal("Health should report not configured")
	}
	u, err := b.Understand(context.Background(), brain.UnderstandRequest{Text: "আমার নম্বর ০১৭১২৩৪৫৬৭৮, দাম কত?"})
	must.NoErr(t, err)
	if u.Language != brain.LangBengali || u.Entities.Phone != "+8801712345678" {
		t.Fatalf("understanding %+v", u)
	}
	if brain.DetectLanguage("hello, is this available?") != brain.LangEnglish {
		t.Fatal("english")
	}
	if brain.DetectLanguage("apu dam koto?") != brain.LangBanglish {
		t.Fatal("banglish")
	}
	r, err := b.Reply(context.Background(), brain.ReplyRequest{Intent: "greeting", Language: brain.LangBengali})
	if err != nil || r.Text == "" {
		t.Fatalf("reply %+v %v", r, err)
	}
}
