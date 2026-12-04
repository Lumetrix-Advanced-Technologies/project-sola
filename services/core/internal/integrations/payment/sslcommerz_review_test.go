package payment

import (
	"context"
	"crypto/md5" //nolint:gosec // SSLCommerz's IPN scheme, reproduced from its official library
	"encoding/hex"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/money"
)

// Adversarial review of the SSLCommerz adapter (2026-12-03).

// TestSSLCommerzModeAndHostAgree: live mode never talks to the sandbox (a sandbox validation of a test card would be
// recorded as a real payment and the merchant would ship goods for no money), and test mode never talks to the live
// host — whatever the case or trailing slash of an operator's base_url override. Before the review only the exact
// string "https://securepay.sslcommerz.com" was refused in test mode, and live mode accepted the sandbox host.
func TestSSLCommerzModeAndHostAgree(t *testing.T) {
	creds := func(kv ...string) map[string]string {
		m := map[string]string{CredStoreID: sslStore, CredStorePasswd: sslPasswd}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	refused := map[string]map[string]string{
		"live mode on the sandbox":            creds(CredMode, "live", CredLiveEnabled, "true", CredBaseURL, SSLCommerzSandboxURL),
		"live mode on the sandbox, slash":     creds(CredMode, "live", CredLiveEnabled, "true", CredBaseURL, SSLCommerzSandboxURL+"/"),
		"live mode on the sandbox, case":      creds(CredMode, "live", CredLiveEnabled, "true", CredBaseURL, "https://SANDBOX.sslcommerz.com"),
		"live mode on the sandbox, path":      creds(CredMode, "live", CredLiveEnabled, "true", CredBaseURL, "https://sandbox.sslcommerz.com/v4"),
		"test mode on the live host, case":    creds(CredBaseURL, "https://SecurePay.SSLCommerz.com"),
		"test mode on the live host, path":    creds(CredBaseURL, "https://securepay.sslcommerz.com/x"),
		"test mode on the live host, port":    creds(CredBaseURL, "https://securepay.sslcommerz.com:443"),
		"sandbox mode alias on the live host": creds(CredMode, "sandbox", CredBaseURL, SSLCommerzLiveURL),
	}
	for name, c := range refused {
		_, err := newSSLCommerz(ikit.Config{Name: NameSSLCommerz, Credentials: c})
		if e, ok := apperr.As(err); !ok || e.Code != "integration_not_configured" {
			t.Fatalf("%s: want integration_not_configured, got %v", name, err)
		}
	}
	// the documented pairs still work, and an operator's own test endpoint (a fake, a proxy) is not refused
	for name, c := range map[string]map[string]string{
		"test on the sandbox":   creds(CredBaseURL, SSLCommerzSandboxURL),
		"live on the live host": creds(CredMode, "live", CredLiveEnabled, "true", CredBaseURL, SSLCommerzLiveURL+"/"),
		"test on a fake":        creds(CredBaseURL, "http://127.0.0.1:9999"),
	} {
		if _, err := newSSLCommerz(ikit.Config{Name: NameSSLCommerz, Credentials: c}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// TestSSLCommerzRefundWithoutReference: when SSLCommerz accepted a refund but its answer (with refund_ref_id) was lost,
// a retry with the same refund_trans_id answers "processing" WITHOUT refund_ref_id (research §5.7). The refund can then
// never be polled: the adapter says so (FailureCode RefundReferenceLost) instead of a plain pending refund that payments
// would re-send forever.
func TestSSLCommerzRefundWithoutReference(t *testing.T) {
	ctx := context.Background()
	f, p := newFakeSSL(t)
	att := uuid.New()
	tr := SSLCommerzTranID(att)
	f.paid(tr, "V7", 125000, 3125)
	k := key(t, PurposeOrderPrepayment, att.String(), 1, "refund-1")
	for _, st := range []string{"processing", "success"} {
		f.refund = map[string]any{"APIConnect": "DONE", "bank_tran_id": "BTXV7", "status": st, "errorReason": ""}
		r, err := p.Refund(ctx, RefundRequest{PaymentID: tr, Amount: money.New(125000, "BDT"), IdempotencyKey: k})
		if err != nil || r.Status != RefundPending || r.ID != "" || r.FailureCode != RefundReferenceLost {
			t.Fatalf("%s without refund_ref_id: %+v %v", st, r, err)
		}
	}
	// with the reference it stays an ordinary pending refund
	f.refund = map[string]any{"APIConnect": "DONE", "bank_tran_id": "BTXV7", "status": "success", "refund_ref_id": "59bd63fea5455"}
	if r, err := p.Refund(ctx, RefundRequest{PaymentID: tr, Amount: money.New(125000, "BDT"), IdempotencyKey: k}); err != nil ||
		r.Status != RefundPending || r.ID != "59bd63fea5455" || r.FailureCode != "" {
		t.Fatalf("with reference: %+v %v", r, err)
	}
}

// librarySign is verify_sign exactly as SSLCommerz's official PHP library computes it (SSLCommerz_hash_verify): every
// key of verify_key THAT IS PRESENT in the post, plus store_passwd = md5(password), ksort, key=value joined by "&", md5.
func librarySign(form url.Values, passwd string) string {
	m := map[string]string{}
	for _, k := range strings.Split(form.Get("verify_key"), ",") {
		if form.Has(k) {
			m[k] = form.Get(k)
		}
	}
	pw := md5.Sum([]byte(passwd)) //nolint:gosec // the library's scheme
	m["store_passwd"] = hex.EncodeToString(pw[:])
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + m[k]
	}
	sum := md5.Sum([]byte(strings.Join(parts, "&"))) //nolint:gosec // the library's scheme
	return hex.EncodeToString(sum[:])
}

// TestSSLCommerzIPNSignatureMatchesTheLibrary: SSLCommerz's verify_key may list a field the IPN does not carry (an
// empty optional field); the official library skips such keys. Before the review the adapter signed them as "key=",
// so a genuine IPN was refused with 401 (only a hint is lost — the reconcile job and the browser return still pull —
// but confirmation waited up to five minutes).
func TestSSLCommerzIPNSignatureMatchesTheLibrary(t *testing.T) {
	_, p := newFakeSSL(t)
	tr := SSLCommerzTranID(uuid.New())
	f := url.Values{"tran_id": {tr}, "val_id": {"V1"}, "amount": {"1250.00"}, "status": {"VALID"}, "store_id": {sslStore},
		"currency": {"BDT"}, "value_b": {""}}
	f.Set("verify_key", "amount,bank_tran_id,currency,status,store_id,tran_id,val_id,value_a,value_b")
	f.Set("verify_sign", librarySign(f, sslPasswd))
	ev, err := p.ParseWebhook(WebhookInput{Body: []byte(f.Encode())})
	if err != nil || ev.Verified || ev.AttemptID != tr || ev.NextStep != NextStepRetrieve {
		t.Fatalf("a genuine IPN signed like the official library: %+v %v", ev, err)
	}
	// still refused when signed with another password or tampered
	f.Set("verify_sign", librarySign(f, "guess"))
	if _, err := p.ParseWebhook(WebhookInput{Body: []byte(f.Encode())}); err == nil {
		t.Fatal("forged IPN accepted")
	}
	f.Set("verify_sign", librarySign(f, sslPasswd))
	f.Set("amount", "1.00")
	if _, err := p.ParseWebhook(WebhookInput{Body: []byte(f.Encode())}); err == nil {
		t.Fatal("tampered IPN accepted")
	}
	// a field listed but absent cannot be smuggled in afterwards either: adding it changes the signed string
	f.Set("amount", "1250.00")
	f.Set("bank_tran_id", "BTX1")
	if _, err := p.ParseWebhook(WebhookInput{Body: []byte(f.Encode())}); err == nil {
		t.Fatal("a listed field added after signing was accepted")
	}
}
