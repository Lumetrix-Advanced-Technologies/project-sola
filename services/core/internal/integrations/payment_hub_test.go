package integrations

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// spyBuilds counts constructions of a live payment adapter registered only for these tests: simulator mode must
// never construct one (ADR-0012, ADR-0021 Confirmation).
var spyBuilds atomic.Int64

const spyName = "spylive"

func init() {
	payment.Adapters.Register(spyName, func(cfg ikit.Config) (payment.Provider, error) {
		spyBuilds.Add(1)
		return payment.NewSimulator(cfg, payment.SimOptions{}), nil // stands in for a live client
	})
}

const hubSecret = "hub-test-link-secret-0000000000000000000"

var hubTenant = uuid.MustParse("0192f0aa-0000-7000-8000-0000000000aa")

func hubPayReq(t *testing.T, ref, cur string) payment.PaymentRequest {
	t.Helper()
	k, err := payment.IdempotencyKey(hubTenant, payment.PurposeOrderPrepayment, ref, 1, "")
	if err != nil {
		t.Fatal(err)
	}
	return payment.PaymentRequest{IdempotencyKey: k, TenantID: hubTenant, Owner: payment.OwnerPayments,
		Purpose: payment.PurposeOrderPrepayment, Reference: ref, Amount: money.New(150000, cur),
		ReturnURL: "https://shop.test/return", CancelURL: "https://shop.test/cancel"}
}

func TestHubPaymentSimulatorModeNeverBuildsLiveClients(t *testing.T) {
	before := spyBuilds.Load()
	h := NewHub(Options{Mode: config.ModeSimulator, WebhookSecret: hubSecret, PublicBaseURL: "http://localhost:5175/"})
	liveCreds := map[string]string{payment.CredSecretKey: "sk_live_should_never_be_used", payment.CredLiveEnabled: "true",
		payment.CredAppKey: "k", payment.CredAppSecret: "s", payment.CredUsername: "u", payment.CredPassword: "p"}
	for _, name := range []string{payment.NameStripe, payment.NameBkash, spyName, "", ikit.SimulatorName} {
		p, err := h.Payment(name, liveCreds)
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		if _, err := payment.AsSimulator(p); err != nil || p.Mode() != payment.ModeSimulator {
			t.Fatalf("%q resolved to %T (mode %s) in simulator mode", name, p, p.Mode())
		}
		again, _ := h.Payment(name, nil)
		if again != p {
			t.Fatalf("%q: simulator instances must be cached per name", name)
		}
	}
	if n := spyBuilds.Load() - before; n != 0 {
		t.Fatalf("simulator mode constructed %d live clients", n)
	}
	// each simulator mimics its provider
	bk, _ := h.Payment(payment.NameBkash, nil)
	st, _ := h.Payment(payment.NameStripe, nil)
	if bk.Capabilities().Recurring || !bk.Capabilities().ConfirmRequired || !st.Capabilities().Recurring || !st.Capabilities().Connect {
		t.Fatalf("capabilities bkash %+v stripe %+v", bk.Capabilities(), st.Capabilities())
	}
	// hosted TEST page on OWLETLY_PUBLIC_BASE_URL
	a, err := st.CreatePayment(context.Background(), hubPayReq(t, "hub-1", "USD"))
	if err != nil || !strings.HasPrefix(a.NextAction.URL, "http://localhost:5175"+payment.SimPagePath) {
		t.Fatalf("attempt %+v %v", a, err)
	}
	// the token verifies with the hub secret and names the instance
	tok := a.NextAction.URL[strings.Index(a.NextAction.URL, payment.SimPagePath)+len(payment.SimPagePath):]
	if info, err := payment.ParseSimToken(h.WebhookSecret(), tok); err != nil || info.Provider != payment.NameStripe || info.TenantID != hubTenant {
		t.Fatalf("token %+v %v", info, err)
	}
	var kind *KindInfo
	for _, k := range h.Kinds() {
		if k.Kind == KindPayment {
			kind = &k
		}
	}
	if kind == nil || kind.Owner != "payments" || !slices.Contains(kind.Adapters, payment.NameStripe) ||
		!slices.Contains(kind.Adapters, payment.NameBkash) || !slices.Contains(kind.Adapters, ikit.SimulatorName) {
		t.Fatalf("payment kind %+v", kind)
	}
}

func TestHubPaymentLiveMode(t *testing.T) {
	h := NewHub(Options{Mode: config.ModeLive})
	before := spyBuilds.Load()
	if _, err := h.Payment(spyName, nil); err != nil || spyBuilds.Load() != before+1 {
		t.Fatalf("live mode must build the registered adapter: %v", err)
	}
	if _, err := h.Payment(ikit.SimulatorName, nil); err == nil {
		t.Fatal("live mode resolved the payment simulator")
	}
	if _, err := h.Payment("nonexistent", map[string]string{"k": "v"}); err == nil {
		t.Fatal("live mode resolved a missing adapter")
	}
	st, err := h.Payment(payment.NameStripe, map[string]string{payment.CredSecretKey: "sk_test_123"})
	if err != nil || st.Mode() != payment.ModeTest || st.Name() != payment.NameStripe {
		t.Fatalf("stripe test mode: %v", err)
	}
	if _, err := payment.AsSimulator(st); err == nil {
		t.Fatal("live mode returned a simulator for stripe")
	}
	if _, err := h.Payment(payment.NameStripe, map[string]string{payment.CredSecretKey: "sk_live_123"}); !errors.Is(err, payment.ErrLiveGated) {
		t.Fatalf("live stripe key without live_enabled: %v", err)
	}
	if _, err := h.Payment(payment.NameStripe, nil); err == nil {
		t.Fatal("stripe without credentials")
	}
	bk, err := h.Payment(payment.NameBkash, map[string]string{payment.CredAppKey: "k", payment.CredAppSecret: "s",
		payment.CredUsername: "u", payment.CredPassword: "p"})
	if err != nil || bk.Mode() != payment.ModeTest || bk.Capabilities().AuthCapture {
		t.Fatalf("bkash sandbox: %v", err)
	}
	if _, err := h.Payment(payment.NameBkash, map[string]string{payment.CredAppKey: "k", payment.CredAppSecret: "s",
		payment.CredUsername: "u", payment.CredPassword: "p", payment.CredMode: "live"}); !errors.Is(err, payment.ErrLiveGated) {
		t.Fatalf("live bkash without live_enabled: %v", err)
	}
}

// hookSink is a fake owletly-core receiving simulator webhooks on /hooks/<owner>/simulator.
type hookSink struct {
	mu     sync.Mutex
	paths  []string
	events []payment.Event
	status int
}

func (s *hookSink) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	ev, err := payment.ParseSimulatorWebhook(payment.SimulatorWebhookKey(hubSecret), payment.WebhookInput{Body: body, Header: r.Header}, time.Now())
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paths = append(s.paths, r.Method+" "+r.URL.Path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	s.events = append(s.events, ev)
	if s.status != 0 {
		w.WriteHeader(s.status)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func TestHubPaymentSimulatorDeliversToSelf(t *testing.T) {
	ctx := context.Background()
	sink := &hookSink{}
	srv := httptest.NewServer(sink)
	defer srv.Close()
	h := NewHub(Options{Mode: config.ModeSimulator, WebhookSecret: hubSecret, SelfURL: srv.URL + "/"})
	p, _ := h.Payment(payment.NameStripe, nil)
	sim, _ := payment.AsSimulator(p)
	a, err := p.CreatePayment(ctx, hubPayReq(t, "hub-2", "AUD"))
	if err != nil {
		t.Fatal(err)
	}
	tok := a.NextAction.URL[strings.Index(a.NextAction.URL, payment.SimPagePath)+len(payment.SimPagePath):]
	if _, err := sim.Complete(ctx, tok, payment.OutcomeApprove); err != nil {
		t.Fatal(err)
	}
	sink.mu.Lock()
	if len(sink.paths) != 1 || sink.paths[0] != "POST /hooks/payments/simulator" || len(sink.events) != 1 ||
		sink.events[0].Type != payment.EventPaymentSucceeded || sink.events[0].AttemptID != a.ID {
		t.Fatalf("delivered %v %+v", sink.paths, sink.events)
	}
	sink.status = http.StatusInternalServerError
	sink.mu.Unlock()
	if d := sim.Deliveries(); d[0].Status != payment.DeliveryDelivered {
		t.Fatalf("delivery %+v", d[0])
	}
	// a failing owner marks the delivery failed (redeliverable)
	a2, _ := p.CreatePayment(ctx, hubPayReq(t, "hub-3", "AUD"))
	tok2 := a2.NextAction.URL[strings.Index(a2.NextAction.URL, payment.SimPagePath)+len(payment.SimPagePath):]
	_, _ = sim.Complete(ctx, tok2, payment.OutcomeDecline)
	if d := sim.Deliveries(); d[1].Status != payment.DeliveryFailed || !strings.Contains(d[1].Error, "HTTP 500") {
		t.Fatalf("failed delivery %+v", d[1])
	}

	// SetPaymentDeliverer overrides existing and future simulators; nil restores the default
	var got []string
	h.SetPaymentDeliverer(func(_ context.Context, owner string, _ []byte, _ http.Header) error {
		got = append(got, owner)
		return nil
	})
	if err := sim.Redeliver(ctx, sim.Deliveries()[1].ID); err != nil || len(got) != 1 || got[0] != payment.OwnerPayments {
		t.Fatalf("override: %v %v", got, err)
	}
	bk, _ := h.Payment(payment.NameBkash, nil)
	bsim, _ := payment.AsSimulator(bk)
	b, _ := bk.CreatePayment(ctx, hubPayReq(t, "hub-4", "BDT"))
	_, _ = bsim.Complete(ctx, b.NextAction.URL[strings.Index(b.NextAction.URL, payment.SimPagePath)+len(payment.SimPagePath):], payment.OutcomeApprove)
	if len(got) != 2 {
		t.Fatalf("future simulators use the override: %v", got)
	}
	h.SetPaymentDeliverer(nil)
	sink.mu.Lock()
	sink.status = 0
	n := len(sink.paths)
	sink.mu.Unlock()
	if err := sim.Redeliver(ctx, sim.Deliveries()[1].ID); err != nil {
		t.Fatal(err)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.paths) != n+1 {
		t.Fatal("nil must restore delivery to SelfURL")
	}
}

func TestHubPaymentSimulatorWithoutSelfURLRecordsOnly(t *testing.T) {
	h := NewHub(Options{WebhookSecret: hubSecret})
	p, _ := h.Payment(payment.NameStripe, nil)
	sim, _ := payment.AsSimulator(p)
	a, _ := p.CreatePayment(context.Background(), hubPayReq(t, "hub-5", "USD"))
	_, _ = sim.Complete(context.Background(), a.NextAction.URL[strings.Index(a.NextAction.URL, payment.SimPagePath)+len(payment.SimPagePath):], payment.OutcomeApprove)
	if d := sim.Deliveries(); len(d) != 1 || d[0].Status != payment.DeliveryRecorded {
		t.Fatalf("deliveries %+v", d)
	}
	if !strings.HasPrefix(a.NextAction.URL, config.Default().PublicBaseURL+payment.SimPagePath) {
		t.Fatalf("default TEST page base: %s", a.NextAction.URL)
	}
}

// BUG-0861: a restart (every deploy) lost the payment simulators' state, so payments could not refund a TEST payment
// captured before it (not_found: "refund it by hand"). In simulator mode they keep it in the hub's SimStateDir;
// live mode never writes there.
func TestHubPaymentSimulatorStateAcrossRestarts(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	h1 := NewHub(Options{Mode: config.ModeSimulator, WebhookSecret: hubSecret, SimStateDir: dir})
	p1, _ := h1.Payment(payment.NameStripe, nil)
	sim, _ := payment.AsSimulator(p1)
	a, err := p1.CreatePayment(ctx, hubPayReq(t, "hub-restart", "USD"))
	if err != nil {
		t.Fatal(err)
	}
	tok := a.NextAction.URL[strings.Index(a.NextAction.URL, payment.SimPagePath)+len(payment.SimPagePath):]
	if v, err := sim.Complete(ctx, tok, payment.OutcomeApprove); err != nil || v.Status != payment.StatusCaptured {
		t.Fatalf("approve %+v %v", v, err)
	}
	if sim.StateFile() != filepath.Join(dir, "payment", payment.NameStripe+".json") {
		t.Fatalf("state file %q", sim.StateFile())
	}
	if err := h1.Close(); err != nil {
		t.Fatal(err)
	}

	h2 := NewHub(Options{Mode: config.ModeSimulator, WebhookSecret: hubSecret, SimStateDir: dir})
	t.Cleanup(func() { _ = h2.Close() })
	p2, _ := h2.Payment(payment.NameStripe, nil)
	if got, err := p2.Retrieve(ctx, a.ID); err != nil || got.Status != payment.StatusCaptured {
		t.Fatalf("captured attempt after the restart %+v %v", got, err)
	}
	rk, err := payment.IdempotencyKey(hubTenant, payment.PurposeOrderPrepayment, "hub-restart", 1, "refund-1")
	if err != nil {
		t.Fatal(err)
	}
	if r, err := p2.Refund(ctx, payment.RefundRequest{PaymentID: a.ID, Amount: money.New(50000, "USD"), IdempotencyKey: rk}); err != nil || r.Status != payment.RefundSucceeded {
		t.Fatalf("refund after the restart %+v %v", r, err)
	}

	liveDir := t.TempDir()
	live := NewHub(Options{Mode: config.ModeLive, SimStateDir: liveDir})
	if _, err := live.Payment(spyName, nil); err != nil {
		t.Fatal(err)
	}
	if err := live.Close(); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(liveDir); len(entries) != 0 {
		t.Fatalf("live mode wrote simulator state: %v", entries)
	}
}

func TestHubPaymentDelivererRejectsBadOwner(t *testing.T) {
	d := httpDeliverer(http.DefaultClient, "http://127.0.0.1:1")
	if err := d(context.Background(), "../ops", nil, http.Header{}); err == nil {
		t.Fatal("path traversal owner accepted")
	}
}

func TestSelfURL(t *testing.T) {
	for addr, want := range map[string]string{
		":8080": "http://127.0.0.1:8080", "0.0.0.0:9000": "http://127.0.0.1:9000", "[::]:8080": "http://127.0.0.1:8080",
		"core:8080": "http://core:8080", "127.0.0.1:8081": "http://127.0.0.1:8081", "": "", "8080": "",
	} {
		if got := SelfURL(addr); got != want {
			t.Errorf("SelfURL(%q) = %q, want %q", addr, got, want)
		}
	}
	if FromConfig(config.Default(), nil, nil).opts.SelfURL != "http://127.0.0.1:8080" {
		t.Fatal("FromConfig derives SelfURL from OWLETLY_HTTP_ADDR")
	}
}
