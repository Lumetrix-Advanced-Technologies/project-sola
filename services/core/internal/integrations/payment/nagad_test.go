package payment

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/integrations/wallet"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// The Nagad payment adapter (ADR-0021 step 4) wraps the wallet kind's Nagad client. The RSA round trip of that
// client is tested in integrations/wallet; these tests prove the wrapper's gates (mode, live, endpoints), its state
// mapping, that a callback is only a hint (D-057) and that refunds are refused (Nagad has no refund API).

type fakeNagadWallet struct {
	created  []wallet.PaymentRequest
	verify   wallet.Payment
	parsed   []byte
	createFn func(wallet.PaymentRequest) (wallet.Payment, error)
}

func (f *fakeNagadWallet) Name() string { return "nagad" }
func (f *fakeNagadWallet) CreatePayment(_ context.Context, req wallet.PaymentRequest) (wallet.Payment, error) {
	f.created = append(f.created, req)
	if f.createFn != nil {
		return f.createFn(req)
	}
	return wallet.Payment{Provider: "nagad", ID: "NGD-REF-1", MerchantRef: req.MerchantRef, Status: wallet.StatusInitiated,
		AmountMinor: req.AmountMinor, Currency: "BDT", RedirectURL: "https://sandbox.mynagad.com/check-out/NGD-REF-1"}, nil
}
func (f *fakeNagadWallet) ExecutePayment(ctx context.Context, id string) (wallet.Payment, error) {
	return f.Verify(ctx, id)
}
func (f *fakeNagadWallet) Verify(_ context.Context, id string) (wallet.Payment, error) {
	p := f.verify
	p.ID = id
	return p, nil
}
func (f *fakeNagadWallet) Refund(context.Context, wallet.RefundRequest) (wallet.Refund, error) {
	return wallet.Refund{}, apperr.Unprocessable("refund_unsupported", "Nagad refunds are made from the Nagad merchant panel")
}
func (f *fakeNagadWallet) ParseWebhook(body []byte, _ http.Header) (wallet.WebhookEvent, error) {
	f.parsed = body
	q, _ := url.ParseQuery(string(body))
	st := wallet.StatusFailed
	if q.Get("status") == "Success" {
		st = wallet.StatusCompleted
	}
	return wallet.WebhookEvent{PaymentID: q.Get("payment_ref_id"), Status: st, Currency: "BDT"}, nil
}

func nagadKeys(t *testing.T) (priv, pub string) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	pb, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pk), base64.StdEncoding.EncodeToString(pb)
}

func TestNagadAdapterGates(t *testing.T) {
	priv, pub := nagadKeys(t)
	creds := func(extra map[string]string) map[string]string {
		m := map[string]string{CredMerchantID: "683002007104225", CredMerchantNumber: "01711428036", CredMerchantPrivateKey: priv,
			CredPGPublicKey: pub}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	f, ok := Adapters.Lookup(NameNagad)
	if !ok {
		t.Fatal("nagad payment adapter is not registered")
	}
	build := func(m map[string]string) (Provider, error) {
		return f(ikit.Config{Name: NameNagad, Credentials: m, Clock: clock.NewFixed(time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC))})
	}
	p, err := build(creds(nil))
	if err != nil {
		t.Fatalf("test mode with complete credentials: %v", err)
	}
	if p.Name() != NameNagad || p.Mode() != ModeTest {
		t.Fatalf("name/mode = %s/%s", p.Name(), p.Mode())
	}
	caps := p.Capabilities()
	if caps.ConfirmRequired || caps.Void || caps.RefundPartial || !caps.ManualRefunds || caps.Recurring || caps.SignedWebhooks || !caps.HostedCheckout ||
		!caps.SupportsCurrency("BDT") || caps.SupportsCurrency("USD") || len(caps.Methods) != 1 || caps.Methods[0] != "nagad" {
		t.Fatalf("capabilities %+v", caps)
	}
	// live money is gated (ADR-0021): live without live_enabled is refused
	if _, err := build(creds(map[string]string{CredMode: ModeLive})); !errors.Is(err, ErrLiveGated) {
		t.Fatalf("live without live_enabled: %v", err)
	}
	if p, err := build(creds(map[string]string{CredMode: ModeLive, CredLiveEnabled: "true"})); err != nil || p.Mode() != ModeLive {
		t.Fatalf("live with live_enabled: %v", err)
	}
	if _, err := build(creds(map[string]string{CredMode: "prod"})); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("unknown mode: %v", err)
	}
	if _, err := build(creds(map[string]string{CredBaseURL: NagadProductionURL})); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("production endpoint in test mode: %v", err)
	}
	if _, err := build(map[string]string{CredMerchantID: "1"}); !apperr.HasCode(err, "integration_not_configured") {
		t.Fatalf("missing keys: %v", err)
	}
	// the private key is a secret: masked like every other secret credential
	if m := MaskCredentials(creds(nil)); m[CredMerchantPrivateKey] == priv || m[CredMerchantID] != "683002007104225" {
		t.Fatalf("masking %+v", m)
	}
}

func TestNagadAdapterMapsTheWalletClient(t *testing.T) {
	ctx := context.Background()
	fw := &fakeNagadWallet{}
	n := &nagadProvider{w: fw, mode: ModeTest, clk: clock.NewFixed(time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC))}
	tenant := uuid.New()
	key, _ := IdempotencyKey(tenant, PurposeAdvanceFee, uuid.NewString(), 1, "")
	req := PaymentRequest{IdempotencyKey: key, TenantID: tenant, Owner: OwnerPayments, Purpose: PurposeAdvanceFee, Reference: "att-1",
		Amount: money.BDT(12000), Payer: Payer{Phone: "+8801711000003"}, ReturnURL: "https://core.example/public/v1/payments/return/x"}
	a, err := n.CreatePayment(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if a.Status != StatusRequiresAction || a.NextAction.Type != NextActionRedirect || a.NextAction.URL == "" || a.Reference != "att-1" ||
		len(fw.created) != 1 || fw.created[0].CallbackURL != req.ReturnURL || fw.created[0].AmountMinor != 12000 {
		t.Fatalf("create %+v / %+v", a, fw.created)
	}
	usd := req
	usd.Amount = money.New(1000, "USD")
	if _, err := n.CreatePayment(ctx, usd); !errors.Is(err, ErrCurrencyUnsupported) {
		t.Fatalf("USD: %v", err)
	}
	fw.createFn = func(wallet.PaymentRequest) (wallet.Payment, error) {
		return wallet.Payment{}, apperr.Unprocessable("wallet_rejected", "nagad: merchant inactive")
	}
	if _, err := n.CreatePayment(ctx, req); !errors.Is(err, ErrRejected) {
		t.Fatalf("rejection: %v", err)
	}
	// verify decides; completed = captured (no execute step on Nagad)
	at := time.Date(2026, 12, 2, 9, 5, 0, 0, time.UTC)
	fw.verify = wallet.Payment{Status: wallet.StatusCompleted, AmountMinor: 12000, Currency: "BDT", TrxID: "NGDTRX1", PayerPhone: "+8801711000003", CompletedAt: &at}
	got, err := n.Retrieve(ctx, "NGD-REF-1")
	if err != nil || got.Status != StatusCaptured || got.AmountCaptured.Minor != 12000 || got.ChargeID != "NGDTRX1" ||
		got.PaymentMethod == nil || got.PaymentMethod.Type != "nagad" || got.PaymentMethod.Last4 != "0003" {
		t.Fatalf("retrieve %+v %v", got, err)
	}
	capKey, _ := IdempotencyKey(tenant, PurposeAdvanceFee, "ref", 1, "capture")
	if c, err := n.Capture(ctx, CaptureRequest{ID: "NGD-REF-1", IdempotencyKey: capKey}); err != nil || c.Status != StatusCaptured {
		t.Fatalf("capture = verify: %+v %v", c, err)
	}
	for st, want := range map[string]string{wallet.StatusCancelled: StatusFailed, wallet.StatusExpired: StatusExpired,
		wallet.StatusFailed: StatusFailed, wallet.StatusRefunded: StatusRefunded, wallet.StatusInitiated: StatusRequiresAction} {
		fw.verify = wallet.Payment{Status: st, AmountMinor: 12000, Currency: "BDT"}
		if got, _ := n.Retrieve(ctx, "NGD-REF-1"); got.Status != want {
			t.Errorf("%s → %s, want %s", st, got.Status, want)
		}
	}
	// no void, no refund API: refunds are made in the Nagad merchant panel
	if _, err := n.Void(ctx, VoidRequest{ID: "x", IdempotencyKey: capKey}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("void: %v", err)
	}
	if _, err := n.Refund(ctx, RefundRequest{PaymentID: "NGD-REF-1", Amount: money.BDT(12000), IdempotencyKey: capKey}); !errors.Is(err, ErrNotSupported) {
		t.Fatalf("refund: %v", err)
	}
	// an unsigned redirect callback is only a hint: retrieve before acting (D-057)
	ev, err := n.ParseWebhook(WebhookInput{Query: url.Values{"payment_ref_id": {"NGD-REF-1"}, "status": {"Success"}}})
	if err != nil || ev.Verified || ev.NextStep != NextStepRetrieve || ev.PaymentID != "NGD-REF-1" || ev.Type != EventPaymentSucceeded {
		t.Fatalf("callback %+v %v", ev, err)
	}
}

func TestNagadSimulatorMimicsNagad(t *testing.T) {
	sim := NewSimulator(ikit.Config{Name: NameNagad, WebhookSecret: "test-secret"}, SimOptions{PublicBaseURL: "http://localhost:5174"})
	if c := sim.Capabilities(); c.ConfirmRequired || len(c.Methods) != 1 || c.Methods[0] != "nagad" || !c.SupportsCurrency("BDT") {
		t.Fatalf("simulator capabilities %+v", c)
	}
}
