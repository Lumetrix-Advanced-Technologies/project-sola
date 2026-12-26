package payments_test

import (
	"crypto/md5" //nolint:gosec // SSLCommerz's IPN scheme, reproduced to sign test IPNs
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// The Bangladesh card contingency (D-585 / D-586, founders 2026-12-03): SSLCommerz on the merchant's own store,
// DORMANT until the operator switch payments.bd_card_contingency is on, Bangladeshi workspaces only.

const flagContingency = "payments.bd_card_contingency"

func contains(list []contracts.PaymentProviderStatus, name string) (contracts.PaymentProviderStatus, bool) {
	for _, p := range list {
		if p.Name == name {
			return p, true
		}
	}
	return contracts.PaymentProviderStatus{}, false
}

func TestCardContingencyIsDormantByDefault(t *testing.T) {
	h := newHarness(t)
	bd, au := h.tenant(t, "BD"), h.tenant(t, "AU")

	defaults := map[string]bool{}
	for _, f := range h.mod.Manifest().Flags {
		defaults[f.Key] = f.Default
	}
	if v, ok := defaults[flagContingency]; !ok || v {
		t.Fatalf("%s must exist and default OFF (%v, %v)", flagContingency, v, ok)
	}
	if v, ok := defaults["payments.provider.sslcommerz.enabled"]; !ok || !v {
		t.Fatal("sslcommerz has its own kill switch (on = allowed, like every provider)")
	}

	// Bangladesh: listed after bKash, unavailable because the contingency is off; nothing else changed
	ps, err := h.port.ListProviders(h.ctx, bd)
	must.NoErr(t, err)
	sc, ok := contains(ps, "sslcommerz")
	if !ok || sc.Available || sc.Enabled || sc.Default || sc.Reason != contracts.PaymentReasonContingencyOff || len(sc.Methods) != 1 ||
		sc.Methods[0] != "card" || sc.RefundMode != contracts.PaymentRefundModeAPI || ps[0].Name != "bkash" || ps[1].Name != "sslcommerz" {
		t.Fatalf("BD providers %+v", ps)
	}
	for _, p := range ps {
		if p.Name == "bkash" && !(p.Available && p.Enabled && p.Ready) {
			t.Fatalf("the wallets are unchanged: %+v", p)
		}
	}
	// elsewhere it does not exist at all
	aps, _ := h.port.ListProviders(h.ctx, au)
	if _, ok := contains(aps, "sslcommerz"); ok {
		t.Fatalf("AU must never see sslcommerz: %+v", aps)
	}

	// nothing can switch it on from the merchant side while the operator switch is off
	rec := h.do(t, "POST", "/v1/payments/providers/sslcommerz/enable", h.owner(t, bd), nil)
	testkit.Problem(t, rec, 422, "provider_unavailable")
	if !strings.Contains(rec.Body.String(), "contingency") {
		t.Fatalf("the refusal names the contingency: %s", rec.Body.String())
	}
	testkit.Problem(t, h.do(t, "PUT", "/v1/payments/settings", h.owner(t, bd), map[string]any{"credentials": map[string]any{"sslcommerz": map[string]any{
		"store_id": "shop01", "store_passwd": "shop01@ssl"}}}), 422, "provider_unavailable")
	testkit.Problem(t, h.do(t, "PUT", "/v1/payments/settings", h.owner(t, bd), map[string]any{"providers_enabled": []string{"bkash", "sslcommerz"}}), 422, "provider_unavailable")
	_, err = h.port.CreatePayment(h.ctx, bd, h.request(125000, "BDT", "sslcommerz"))
	if !errors.Is(err, contracts.ErrProviderUnavailable) || apperr.From(err).Meta["reason"] != contracts.PaymentReasonContingencyOff {
		t.Fatalf("dormant sslcommerz payment: %v", err)
	}
	testkit.Problem(t, h.do(t, "POST", "/v1/payments/providers/sslcommerz/enable", h.owner(t, au), nil), 422, "provider_unavailable")

	// the merchant's settings show the dormant store block in Bangladesh only
	bv := testkit.JSON[payments.SettingsView](t, h.do(t, "GET", "/v1/payments/settings", h.owner(t, bd), nil))
	scv, ok := bv.Credentials["sslcommerz"].(map[string]any)
	if !ok || scv["available"] != false || bv.Pack.Contingency || len(bv.Pack.Gated) != 1 || bv.Pack.Gated[0] != "sslcommerz" {
		t.Fatalf("BD settings view %+v", bv)
	}
	av := testkit.JSON[payments.SettingsView](t, h.do(t, "GET", "/v1/payments/settings", h.owner(t, au), nil))
	if _, ok := av.Credentials["sslcommerz"]; ok || len(av.Pack.Gated) != 0 {
		t.Fatalf("AU settings view %+v", av)
	}
	if h.count(t, bd, `SELECT count(*) FROM payments.provider_accounts WHERE provider = 'sslcommerz'`) != 0 {
		t.Fatal("no provider account while dormant")
	}
}

func TestCardContingencyOnSimulator(t *testing.T) {
	h := newHarness(t)
	bd, bd2, au := h.tenant(t, "BD"), h.tenant(t, "BD"), h.tenant(t, "AU")
	h.setFlag(t, &bd, flagContingency, true) // per workspace: only bd

	if ps, _ := h.port.ListProviders(h.ctx, bd2); func() bool { p, _ := contains(ps, "sslcommerz"); return p.Available }() {
		t.Fatal("the switch is per workspace: bd2 still dormant")
	}
	ps, _ := h.port.ListProviders(h.ctx, bd)
	sc, _ := contains(ps, "sslcommerz")
	if !sc.Available || sc.Enabled || sc.Reason != contracts.PaymentReasonDisabled || !sc.Ready || sc.Default {
		t.Fatalf("contingency on, not yet enabled by the merchant: %+v", sc)
	}

	// the merchant connects its own store: base_url stays operator-only, the password is masked
	owner := h.owner(t, bd)
	testkit.Problem(t, h.do(t, "PUT", "/v1/payments/settings", owner, map[string]any{"credentials": map[string]any{"sslcommerz": map[string]any{
		"store_id": "shop01", "store_passwd": "shop01@ssl", "base_url": "https://evil.example"}}}), 403, "setting_operator_only")
	rec := h.do(t, "PUT", "/v1/payments/settings", owner, map[string]any{"credentials": map[string]any{"sslcommerz": map[string]any{
		"store_id": "shop01", "store_passwd": "shop01@ssl", "channels": "auto"}}})
	testkit.Status(t, rec, 200)
	if strings.Contains(rec.Body.String(), "shop01@ssl") || !strings.Contains(rec.Body.String(), "shop01") {
		t.Fatalf("store_passwd must be masked: %s", rec.Body.String())
	}
	h.enable(t, bd, "sslcommerz")
	ps, _ = h.port.ListProviders(h.ctx, bd)
	if sc, _ = contains(ps, "sslcommerz"); !sc.Available || !sc.Enabled || !sc.Ready || sc.Default || ps[0].Name != "bkash" {
		t.Fatalf("enabled: %+v", ps)
	}
	list := testkit.JSON[providersResp](t, h.do(t, "GET", "/v1/payments/providers", owner, nil))
	if v := providerOf(t, list.Data, "sslcommerz"); !v.Contingency || v.Capabilities == nil || v.Capabilities.SignedWebhooks || !v.Capabilities.RefundPartial {
		t.Fatalf("provider view %+v", v)
	}
	// AU never sees it, switch or no switch
	h.setFlag(t, &au, flagContingency, true)
	if aps, _ := h.port.ListProviders(h.ctx, au); func() bool { _, ok := contains(aps, "sslcommerz"); return ok }() {
		t.Fatal("AU must never see sslcommerz")
	}
	testkit.Problem(t, h.do(t, "POST", "/v1/payments/providers/sslcommerz/enable", h.owner(t, au), nil), 422, "provider_unavailable")

	// approve: the shopper pays on the (TEST) hosted page; the hint is pulled; captured with SSLCommerz's fee
	a := h.pay(t, bd, 125000, "BDT", "sslcommerz")
	if a.Provider != "sslcommerz" || a.Status != contracts.PaymentRequiresAction || a.Mode != contracts.PaymentModeSimulator {
		t.Fatalf("attempt %+v", a)
	}
	page := h.complete(t, simToken(t, a.NextAction), payment.OutcomeApprove)
	if page.Provider != "sslcommerz" || len(page.Methods) == 0 || page.Methods[0] != "card" {
		t.Fatalf("TEST page %+v", page)
	}
	d := h.attempt(t, bd, a.ID)
	if d.Status != contracts.PaymentCaptured || d.Fee == nil || d.Fee.Minor != 3125 || d.PaymentMethod == nil || d.PaymentMethod.Type != "card" ||
		d.RefundMode != contracts.PaymentRefundModeAPI || len(h.events(t, bd, contracts.EventPaymentCaptured)) != 1 {
		t.Fatalf("captured %+v", d)
	}
	if len(d.Webhooks) == 0 || d.Webhooks[0].Verified {
		t.Fatalf("an SSLCommerz notification is a hint, never verified: %+v", d.Webhooks)
	}
	// decline → failed
	a2, _ := h.port.CreatePayment(h.ctx, bd, h.request(5000, "BDT", "sslcommerz"))
	h.complete(t, simToken(t, a2.NextAction), payment.OutcomeDecline)
	if g, _ := h.port.GetAttempt(h.ctx, bd, a2.ID); g.Status != contracts.PaymentFailed || g.FailureCode != "card_declined" {
		t.Fatalf("decline %+v", g)
	}
	// expire → expired (no void API: pulled first)
	a3, _ := h.port.CreatePayment(h.ctx, bd, h.request(5000, "BDT", "sslcommerz"))
	h.action(t, bd, payments.ActionExpireAttempts, map[string]any{"as_of": a3.ExpiresAt.Add(1e9).UTC().Format("2006-01-02T15:04:05Z")})
	if g, _ := h.port.GetAttempt(h.ctx, bd, a3.ID); g.Status != contracts.PaymentExpired {
		t.Fatalf("expire %+v", g)
	}
	// below SSLCommerz's minimum (10.00 BDT): refused, the shopper keeps the other methods
	if _, err := h.port.CreatePayment(h.ctx, bd, h.request(999, "BDT", "sslcommerz")); !apperr.HasCode(err, "amount_out_of_range") {
		t.Fatalf("below the minimum: %v", err)
	}

	// refund: initiated (pending), completed when the reconcile job asks SSLCommerz for its status
	r, err := h.port.Refund(h.ctx, bd, a.ID, money.New(25000, "BDT"), "size exchange")
	if err != nil || r.Status != contracts.PaymentRefundPending {
		t.Fatalf("refund %+v %v", r, err)
	}
	if len(h.events(t, bd, contracts.EventPaymentRefunded)) != 0 {
		t.Fatal("no refunded event before SSLCommerz reports it done")
	}
	if _, err := h.port.Refund(h.ctx, bd, a.ID, money.New(100, "BDT"), "again"); !errors.Is(err, contracts.ErrRefundInProgress) {
		t.Fatalf("one pending refund at a time: %v", err)
	}
	h.action(t, bd, payments.ActionReconcile, map[string]any{"provider": "sslcommerz"})
	g, _ := h.port.GetAttempt(h.ctx, bd, a.ID)
	if g.Status != contracts.PaymentPartiallyRefunded || g.AmountRefunded.Minor != 25000 || len(h.events(t, bd, contracts.EventPaymentRefunded)) != 1 {
		t.Fatalf("after reconcile %+v", g)
	}

	// kill switch: new card payments stop; the contingency switch off again: dormant, started money still refundable
	h.setFlag(t, nil, "payments.provider.sslcommerz.enabled", false)
	if _, err := h.port.CreatePayment(h.ctx, bd, h.request(5000, "BDT", "sslcommerz")); !errors.Is(err, contracts.ErrProviderDisabled) {
		t.Fatalf("killed: %v", err)
	}
	h.setFlag(t, nil, "payments.provider.sslcommerz.enabled", true)
	h.setFlag(t, &bd, flagContingency, false)
	if _, err := h.port.CreatePayment(h.ctx, bd, h.request(5000, "BDT", "sslcommerz")); !errors.Is(err, contracts.ErrProviderUnavailable) {
		t.Fatalf("switched off: %v", err)
	}
	ps, _ = h.port.ListProviders(h.ctx, bd)
	if sc, _ = contains(ps, "sslcommerz"); sc.Available || sc.Reason != contracts.PaymentReasonContingencyOff {
		t.Fatalf("dormant again %+v", sc)
	}
	_, err = h.port.Refund(h.ctx, bd, a.ID, money.New(10000, "BDT"), "goodwill")
	must.NoErr(t, err, "a payment taken under the contingency stays refundable")
	// a merchant form round trip that still lists sslcommerz is not refused; the wallets keep working
	testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", owner, map[string]any{"providers_enabled": []string{"bkash", "sslcommerz"}}), 200)
	testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", owner, map[string]any{"credentials": map[string]any{"sslcommerz": map[string]any{
		"store_id": "shop01", "store_passwd": "••••••••", "mode": "test", "channels": "auto"}}}), 200)
	testkit.Problem(t, h.do(t, "PUT", "/v1/payments/settings", owner, map[string]any{"credentials": map[string]any{"sslcommerz": map[string]any{
		"store_id": "shop02"}}}), 422, "provider_unavailable")
	testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", owner, map[string]any{"credentials": map[string]any{"sslcommerz": map[string]any{
		"store_id": nil, "store_passwd": nil}}}), 200) // clearing the store is always allowed
	_, err = h.port.CreatePayment(h.ctx, bd, h.request(5000, "BDT", "bkash"))
	must.NoErr(t, err, "bKash unaffected")
}

// --- live adapter against a fake SSLCommerz -------------------------------------------------------------------------

const (
	sslStoreID = "shop01"
	sslPasswd  = "shop01@ssl"
)

type fakeSSLCommerz struct {
	mu      sync.Mutex
	host    string
	paid    map[string]map[string]any // tran_id → validation answer
	refunds map[string]string         // refund_ref_id → status
	calls   []string
	// byTrans: refund_trans_id → refund_ref_id of refunds already initiated; like SSLCommerz, a repeated initiation
	// answers "processing" WITHOUT refund_ref_id (research §5.7). loseReplies: the next n initiations are recorded but
	// answered with HTTP 502 (the answer is lost on the way back). Added by the review 2026-12-03.
	byTrans     map[string]string
	loseReplies int
	// unreadable: the next initiation is recorded and answered 200 with an answer that cannot be read: "cut" (the
	// whole answer, then the connection drops before the length it announced) or "empty" (BUG-1567)
	unreadable  string
	initiations int // refund initiation calls (bank_tran_id + refund_trans_id)
	// multiCard records the multi_card_name of every session created (the channels the hosted page is limited to;
	// "" = every channel of the store), so a test can see what the channels setting resolved to.
	multiCard []string
}

func (f *fakeSSLCommerz) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = r.ParseForm()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	if r.Form.Get("store_id") != sslStoreID || r.Form.Get("store_passwd") != sslPasswd {
		_ = json.NewEncoder(w).Encode(map[string]any{"APIConnect": "FAILED"})
		return
	}
	var out any
	switch {
	case r.URL.Path == "/gwprocess/v4/api.php":
		f.multiCard = append(f.multiCard, r.PostForm.Get("multi_card_name"))
		out = map[string]any{"status": "SUCCESS", "sessionkey": "SK" + r.PostForm.Get("tran_id"),
			"GatewayPageURL": "http://" + f.host + "/gwprocess/v4/gw.php?Q=PAY&SESSIONKEY=SK"}
	case r.URL.Path == "/validator/api/validationserverAPI.php":
		out = map[string]any{"status": "INVALID_TRANSACTION"}
		for _, v := range f.paid {
			if v["val_id"] == r.Form.Get("val_id") {
				out = v
			}
		}
	case r.Form.Get("tran_id") != "":
		els := []map[string]any{}
		if v, ok := f.paid[r.Form.Get("tran_id")]; ok {
			els = append(els, map[string]any{"tran_id": v["tran_id"], "val_id": v["val_id"], "status": "VALID"})
		}
		out = map[string]any{"APIConnect": "DONE", "no_of_trans_found": len(els), "element": els}
	case r.Form.Get("bank_tran_id") != "":
		f.initiations++
		if f.byTrans == nil {
			f.byTrans = map[string]string{}
		}
		if _, again := f.byTrans[r.Form.Get("refund_trans_id")]; again {
			out = map[string]any{"APIConnect": "DONE", "status": "processing", "errorReason": "The refund has been initiated already",
				"bank_tran_id": r.Form.Get("bank_tran_id")}
			break
		}
		ref := "RR" + r.Form.Get("refund_trans_id")[1:9]
		f.refunds[ref] = "processing"
		f.byTrans[r.Form.Get("refund_trans_id")] = ref
		if f.loseReplies > 0 {
			f.loseReplies--
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		out = map[string]any{"APIConnect": "DONE", "status": "success", "refund_ref_id": ref, "bank_tran_id": r.Form.Get("bank_tran_id")}
		lost := f.unreadable
		f.unreadable = ""
		switch lost {
		case "cut":
			b, _ := json.Marshal(out)
			cutOff(w, string(b))
			return
		case "empty":
			w.WriteHeader(http.StatusOK)
			return
		}
	case r.Form.Get("refund_ref_id") != "":
		out = map[string]any{"APIConnect": "DONE", "status": f.refunds[r.Form.Get("refund_ref_id")], "refund_ref_id": r.Form.Get("refund_ref_id")}
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (f *fakeSSLCommerz) markPaid(tranID string, amount string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paid[tranID] = map[string]any{"status": "VALID", "tran_id": tranID, "val_id": "VAL" + tranID[1:10], "amount": amount, "store_amount": "1218.75",
		"currency": "BDT", "currency_type": "BDT", "currency_amount": amount, "bank_tran_id": "BANK" + tranID[1:10], "card_brand": "MASTER",
		"card_no": "512345XXXXXX0008", "risk_level": "0", "tran_date": "2026-12-03 12:00:00", "APIConnect": "DONE"}
}

func (f *fakeSSLCommerz) settleRefunds() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k := range f.refunds {
		f.refunds[k] = "refunded"
	}
}

// ipn builds an SSLCommerz IPN body signed with password (verify_sign over verify_key, the official library's scheme).
func ipn(fields map[string]string, password string) string {
	v := url.Values{}
	keys := []string{}
	for k, x := range fields {
		v.Set(k, x)
		keys = append(keys, k)
	}
	sort.Strings(keys)
	v.Set("verify_key", strings.Join(keys, ","))
	pw := md5.Sum([]byte(password)) //nolint:gosec
	all := append(keys, "store_passwd")
	sort.Strings(all)
	parts := []string{}
	for _, k := range all {
		val := v.Get(k)
		if k == "store_passwd" {
			val = hex.EncodeToString(pw[:])
		}
		parts = append(parts, k+"="+val)
	}
	sum := md5.Sum([]byte(strings.Join(parts, "&"))) //nolint:gosec
	v.Set("verify_sign", hex.EncodeToString(sum[:]))
	return v.Encode()
}

func newSSLLiveHarness(t *testing.T) (*harness, *fakeSSLCommerz, uuid.UUID) {
	t.Helper()
	mod := payments.New().(*payments.Module)
	database := testkit.NewDB(t, mod)
	env := testkit.Start(t, database, testkit.NewDeps(t, database, testkit.WithIntegrationsMode(config.ModeLive)))
	h := wire(t, env, mod)
	fake := &fakeSSLCommerz{paid: map[string]map[string]any{}, refunds: map[string]string{}}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	fake.host = strings.TrimPrefix(srv.URL, "http://")
	bd := h.tenant(t, "BD")
	h.setFlag(t, nil, flagContingency, true)
	// the operator sets the endpoint (base_url is operator-only); the merchant its own store
	_, err := h.env.Deps.Settings.Set(h.ctx, &bd, payments.ModuleID, map[string]any{"credentials": map[string]any{"sslcommerz": map[string]any{
		"store_id": sslStoreID, "store_passwd": sslPasswd, "base_url": srv.URL, "mode": "test"}}}, "ops")
	must.NoErr(t, err)
	h.enable(t, bd, "sslcommerz")
	return h, fake, bd
}

// capturedSSL is newSSLLiveHarness with a BDT payment of 1,250.00 captured through SSLCommerz from a verified IPN.
func capturedSSL(t *testing.T) (*harness, *fakeSSLCommerz, uuid.UUID, contracts.PaymentAttempt) {
	t.Helper()
	h, fake, bd := newSSLLiveHarness(t)
	a := h.pay(t, bd, 125000, "BDT", "sslcommerz")
	tranID := payment.SSLCommerzTranID(a.ID)
	fake.markPaid(tranID, "1250.00")
	req := httptest.NewRequest(http.MethodPost, "/hooks/payments/sslcommerz", strings.NewReader(ipn(map[string]string{"tran_id": tranID,
		"status": "VALID", "store_id": sslStoreID}, sslPasswd)))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.env.Handler.ServeHTTP(rec, req)
	if g := h.attempt(t, bd, a.ID); rec.Code != 200 || g.Status != contracts.PaymentCaptured {
		t.Fatalf("captured first: %d %+v", rec.Code, g.Attempt)
	}
	return h, fake, bd, a
}

// channels "auto" (the default) follows Owletly's direct bKash alone: cards only while bKash can take the workspace's
// payments, every channel of the store once it cannot. Nagad is not a shopper rail (D-1120), so a workspace's stored
// Nagad credentials never keep the page on cards — the rule read "bKash or Nagad … once both are off" until 2026-12-07.
func TestSSLCommerzAutoChannelsFollowBkashOnly(t *testing.T) {
	h, fake, bd := newSSLLiveHarness(t)
	lastChannels := func(t *testing.T, want string, step string) {
		t.Helper()
		if _, err := h.port.CreatePayment(h.ctx, bd, h.request(125000, "BDT", "sslcommerz")); err != nil {
			t.Fatalf("%s: %v %+v", step, err, apperr.From(err).Fields)
		}
		fake.mu.Lock()
		defer fake.mu.Unlock()
		if got := fake.multiCard[len(fake.multiCard)-1]; got != want {
			t.Fatalf("%s: multi_card_name %q, want %q", step, got, want)
		}
	}
	set := func(t *testing.T, creds map[string]any) { // merges into the workspace layer (Set replaces the whole layer)
		t.Helper()
		cur, err := h.env.Deps.Settings.Get(h.ctx, &bd, payments.ModuleID)
		must.NoErr(t, err)
		have, _ := cur["credentials"].(map[string]any)
		if have == nil {
			have = map[string]any{}
		}
		for prov, v := range creds {
			one, _ := have[prov].(map[string]any)
			if one == nil {
				one = map[string]any{}
			}
			for k, val := range v.(map[string]any) {
				one[k] = val
			}
			have[prov] = one
		}
		cur["credentials"] = have
		if _, err := h.env.Deps.Settings.Set(h.ctx, &bd, payments.ModuleID, cur, "ops"); err != nil {
			t.Fatal(err)
		}
	}
	// no bKash credentials: bKash is not ready, so the store's every channel (cards and the wallets SSLCommerz carries)
	lastChannels(t, "", "bKash not set up")
	// the merchant's bKash is complete and enabled: cards only
	set(t, map[string]any{"bkash": map[string]any{"app_key": "bk-app", "app_secret": "bk-secret", "username": "merchant01", "password": "bk-pass"}})
	lastChannels(t, payment.SSLCommerzCardsOnly, "bKash usable")
	// complete Nagad credentials (left from before 2026-12-07) change nothing while bKash works …
	set(t, map[string]any{"nagad": map[string]any{"merchant_id": "683002007104225", "merchant_number": "01711000000",
		"merchant_private_key": "MIIEvQIBADANBgkq-test", "pg_public_key": "MIIBIjANBgkq-test"}})
	lastChannels(t, payment.SSLCommerzCardsOnly, "bKash usable, Nagad credentials stored")
	// … and never count once bKash is off: the operator kills bKash (the contingency's step 1) → every channel
	h.setFlag(t, &bd, "payments.provider.bkash.enabled", false)
	lastChannels(t, "", "bKash killed, Nagad credentials stored")
	// an explicit choice ignores the wallet state either way
	set(t, map[string]any{"sslcommerz": map[string]any{"channels": "cards"}})
	lastChannels(t, payment.SSLCommerzCardsOnly, "channels cards")
	set(t, map[string]any{"sslcommerz": map[string]any{"channels": "all"}})
	h.setFlag(t, &bd, "payments.provider.bkash.enabled", true)
	lastChannels(t, "", "channels all, bKash back")
}

func TestSSLCommerzLiveVerifiesEveryNotification(t *testing.T) {
	h, fake, bd := newSSLLiveHarness(t)
	ps, _ := h.port.ListProviders(h.ctx, bd)
	if sc, _ := contains(ps, "sslcommerz"); !sc.Ready || !sc.Enabled || sc.Mode != contracts.PaymentModeTest {
		t.Fatalf("live adapter in test mode, ready: %+v", sc)
	}
	a, err := h.port.CreatePayment(h.ctx, bd, h.request(125000, "BDT", "sslcommerz"))
	if err != nil {
		t.Fatalf("%v %+v", err, apperr.From(err).Fields)
	}
	tranID := payment.SSLCommerzTranID(a.ID)
	if a.NextAction.Type != contracts.PaymentNextRedirect || !strings.HasPrefix(a.NextAction.URL, "http://"+fake.host+"/gwprocess/") {
		t.Fatalf("hosted page %+v", a.NextAction)
	}
	hook := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/hooks/payments/sslcommerz", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.env.Handler.ServeHTTP(rec, req)
		return rec
	}
	fields := map[string]string{"tran_id": tranID, "val_id": "VAL" + tranID[1:10], "amount": "1250.00", "status": "VALID", "store_id": sslStoreID,
		"currency": "BDT", "card_no": "512345XXXXXX0008"}
	open := func() {
		t.Helper()
		if g, _ := h.port.GetAttempt(h.ctx, bd, a.ID); g.Status != contracts.PaymentRequiresAction || len(h.events(t, bd, contracts.EventPaymentCaptured)) != 0 {
			t.Fatalf("state changed without a validated payment: %+v", g)
		}
	}
	// forged (another password) and unsigned IPNs: 401, nothing recorded
	if rec := hook(ipn(fields, "guess")); rec.Code != http.StatusUnauthorized {
		t.Fatalf("forged IPN: %d %s", rec.Code, rec.Body.String())
	}
	if rec := hook("tran_id=" + tranID + "&status=VALID"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unsigned IPN: %d", rec.Code)
	}
	open()
	// correctly signed but SSLCommerz has no such paid transaction: pulled, nothing changes
	if rec := hook(ipn(fields, sslPasswd)); rec.Code != 200 {
		t.Fatalf("signed IPN: %d %s", rec.Code, rec.Body.String())
	}
	open()
	// SSLCommerz validates a different amount: the attempt is not paid (amount mismatch)
	fake.markPaid(tranID, "1.00")
	hook(ipn(fields, sslPasswd))
	open()
	// an IPN for something that is not ours is acknowledged and ignored
	other := map[string]string{"tran_id": payment.SSLCommerzTranID(uuid.New()), "status": "VALID", "store_id": sslStoreID}
	if rec := hook(ipn(other, sslPasswd)); rec.Code != 200 || !strings.Contains(rec.Body.String(), "ignored") {
		t.Fatalf("unknown tran_id: %d %s", rec.Code, rec.Body.String())
	}

	// SSLCommerz now validates the right amount
	fake.markPaid(tranID, "1250.00")
	g := h.attempt(t, bd, a.ID)
	if g.ProviderRef != tranID {
		t.Fatalf("provider_ref is the tran_id: %s", g.ProviderRef)
	}
	// the replayed IPN now pulls a validated payment: captured once, with SSLCommerz's fee and the bank's id
	for i := 0; i < 2; i++ {
		if rec := hook(ipn(fields, sslPasswd)); rec.Code != 200 {
			t.Fatalf("IPN %d: %d", i, rec.Code)
		}
	}
	g = h.attempt(t, bd, a.ID)
	if g.Status != contracts.PaymentCaptured || g.Fee == nil || g.Fee.Minor != 3125 || g.ProviderChargeID != "BANK"+tranID[1:10] ||
		g.PaymentMethod == nil || g.PaymentMethod.Brand != "mastercard" || g.PaymentMethod.Last4 != "0008" || len(h.events(t, bd, contracts.EventPaymentCaptured)) != 1 {
		t.Fatalf("captured %+v", g.Attempt)
	}
	for _, w := range g.Webhooks {
		if w.Verified {
			t.Fatalf("no SSLCommerz notification is ever verified: %+v", w)
		}
	}

	// refund through the API: pending until SSLCommerz reports it refunded
	r, err := h.port.Refund(h.ctx, bd, a.ID, money.New(125000, "BDT"), "cancelled order")
	if err != nil || r.Status != contracts.PaymentRefundPending {
		t.Fatalf("refund %+v %v", r, err)
	}
	h.action(t, bd, payments.ActionReconcile, map[string]any{"provider": "sslcommerz"})
	if g, _ := h.port.GetAttempt(h.ctx, bd, a.ID); g.Status != contracts.PaymentCaptured {
		t.Fatalf("still processing at SSLCommerz: %+v", g)
	}
	fake.settleRefunds()
	h.action(t, bd, payments.ActionReconcile, map[string]any{"provider": "sslcommerz"})
	if g, _ := h.port.GetAttempt(h.ctx, bd, a.ID); g.Status != contracts.PaymentRefunded || g.AmountRefunded.Minor != 125000 {
		t.Fatalf("refunded %+v", g)
	}
	// credentials never leave the server
	rec := h.do(t, "GET", "/v1/payments/settings", h.owner(t, bd), nil)
	if strings.Contains(rec.Body.String(), sslPasswd) {
		t.Fatal("store_passwd leaked in the settings view")
	}
}

// TestSSLCommerzReturnByFormPost: SSLCommerz sends the payer back with a browser form POST; the return endpoint
// accepts it, never trusts the posted body and redirects (303) after a pull.
func TestSSLCommerzReturnByFormPost(t *testing.T) {
	h, fake, bd := newSSLLiveHarness(t)
	a := h.pay(t, bd, 125000, "BDT", "sslcommerz")
	tranID := payment.SSLCommerzTranID(a.ID)
	// the return URL payments gave SSLCommerz (success_url) is its own public return link
	ret := payments.ReturnPathForTest(h.env.Deps.Config.LinkSecret, bd, a.ID)
	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.env.Handler.ServeHTTP(rec, req)
		return rec
	}
	// a forged "VALID" post changes nothing: SSLCommerz has no paid transaction
	_, q := redirectQuery(t, post(ret, "tran_id="+tranID+"&status=VALID&amount=1250.00"))
	if q.Get("status") != contracts.PaymentRequiresAction {
		t.Fatalf("forged return: %v", q)
	}
	fake.markPaid(tranID, "1250.00")
	_, q = redirectQuery(t, post(ret, "status=FAILED"))
	if q.Get("status") != contracts.PaymentCaptured {
		t.Fatalf("the pull decides, not the posted status: %v", q)
	}
}
