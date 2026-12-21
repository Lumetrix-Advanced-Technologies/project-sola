package payments_test

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // AWS SNS SignatureVersion 1 is SHA1withRSA
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations"
	"github.com/patihash/owletly/core/internal/integrations/payment"
	"github.com/patihash/owletly/core/internal/modules/payments"
	"github.com/patihash/owletly/core/internal/platform/app"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/money"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// BUG-0501: bKash's API v2 in the payments module. The API is a platform setting (credentials.bkash.api_version,
// operator-only; v1.2.0-beta stays the default); in simulator mode it selects the bkash simulator's v2 view, live the v2
// adapter; the payer's approval executes the payment and never takes a hold (ConfirmOnly); and the workspace's IPN
// listener verifies bKash's AWS SNS messages against its own topic before anything is read.

func bkashCreds(rec *httptest.ResponseRecorder, t *testing.T) map[string]any {
	t.Helper()
	sv := testkit.JSON[payments.SettingsView](t, rec)
	bk, _ := sv.Credentials["bkash"].(map[string]any)
	return bk
}

func TestBkashAPIVersionIsAPlatformSetting(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")
	h.enable(t, bd, "bkash")
	owner := h.owner(t, bd)
	// the merchant can never pick the API: an operator-only platform setting
	problem(t, h.do(t, "PUT", "/v1/payments/settings", owner, map[string]any{"credentials": map[string]any{"bkash": map[string]any{
		"api_version": payment.BkashAPIV2}}}), 403, "setting_operator_only")
	// the IPN topic is the merchant's (bKash gives it for the merchant's wallet); only an SNS topic ARN is accepted
	topic := "arn:aws:sns:ap-southeast-1:354285753755:bpt_01823072645"
	if rec := h.do(t, "PUT", "/v1/payments/settings", owner, map[string]any{"credentials": map[string]any{"bkash": map[string]any{
		"ipn_topic_arn": "https://example.com/not-a-topic"}}}); rec.Code < 400 {
		t.Fatalf("a topic that is no SNS ARN was stored: %d %s", rec.Code, rec.Body.String())
	}
	rec := h.do(t, "PUT", "/v1/payments/settings", owner, map[string]any{"credentials": map[string]any{"bkash": map[string]any{"ipn_topic_arn": topic}}})
	testkit.Status(t, rec, 200)
	bk := bkashCreds(rec, t)
	if bk["api_version"] != payment.BkashAPIV1 || bk["api_validated"] != true || bk["ipn_topic_arn"] != topic ||
		!strings.HasSuffix(fmt.Sprint(bk["ipn_url"]), "/hooks/payments/bkash/ipn/"+bd.String()) {
		t.Fatalf("settings view (default API): %+v", bk)
	}
	// the operator switches the platform to v2 (global layer): the view says it is not validated yet
	h.setGlobal(t, map[string]any{"credentials": map[string]any{"bkash": map[string]any{"api_version": payment.BkashAPIV2}}})
	rec = h.do(t, "GET", "/v1/payments/settings", owner, nil)
	testkit.Status(t, rec, 200)
	if bk := bkashCreds(rec, t); bk["api_version"] != payment.BkashAPIV2 || bk["api_validated"] != false {
		t.Fatalf("settings view (v2): %+v", bk)
	}
	// a merchant form round trip that sends the API back unchanged is no change
	testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", owner, map[string]any{"credentials": map[string]any{"bkash": map[string]any{
		"api_version": payment.BkashAPIV2, "ipn_topic_arn": topic}}}), 200)

	// simulator mode: the v2 view takes the payment, the approval executes it (a sale: captured)
	a, err := h.port.CreatePayment(h.ctx, bd, h.request(125000, "BDT", "bkash"))
	if err != nil {
		t.Fatal(err)
	}
	tok := simToken(t, a.NextAction)
	p, _ := h.env.Deps.Integr.Payment(payment.NameBkash, nil)
	sim, _ := payment.AsSimulator(p)
	if v, err := sim.Session(tok); err != nil || v.API != payment.BkashAPIV2 {
		t.Fatalf("the simulator session is not a v2 payment: %+v %v", v, err)
	}
	h.complete(t, tok, payment.OutcomeApprove)
	if got, err := h.port.GetAttempt(h.ctx, bd, a.ID); err != nil || got.Status != contracts.PaymentCaptured || got.AmountCaptured != money.BDT(125000) {
		t.Fatalf("v2 checkout: %+v %v", got, err)
	}

	// cancelling an open v2 attempt: bKash cannot cancel a payment the payer may still approve, so Owletly closes it
	// after pulling it, and an approval that comes later is never executed (no money moves after Owletly gave up)
	b, err := h.port.CreatePayment(h.ctx, bd, h.request(5000, "BDT", "bkash"))
	if err != nil {
		t.Fatal(err)
	}
	if c, err := h.port.CancelAttempt(h.ctx, bd, b.ID, "customer changed their mind"); err != nil || c.Status != contracts.PaymentCancelled {
		t.Fatalf("cancel: %+v %v", c, err)
	}
	h.complete(t, simToken(t, b.NextAction), payment.OutcomeApprove)
	if remote, err := p.Retrieve(h.ctx, h.attempt(t, bd, b.ID).ProviderRef); err != nil || remote.Status != payment.StatusAuthorised || remote.AmountCaptured.Minor != 0 {
		t.Fatalf("an approval after the cancellation was executed: %+v %v", remote, err)
	}
	if got, _ := h.port.GetAttempt(h.ctx, bd, b.ID); got.Status != contracts.PaymentCancelled {
		t.Fatalf("cancelled attempt: %+v", got)
	}
	// the IPN listener does not exist in simulator mode (real bKash never reaches a simulated deployment)
	testkit.Status(t, h.do(t, "POST", "/hooks/payments/bkash/ipn/"+bd.String(), "", map[string]any{}), 404)
}

// --- live mode: a fake bKash v2 and AWS SNS ---------------------------------------------------------------------

type fakeBkashV2Live struct {
	mu       sync.Mutex
	calls    []string
	bodies   []map[string]string
	payments map[string]*struct{ status, amount, invoice, trx string }
	approved map[string]bool
}

func (f *fakeBkashV2Live) count(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == path {
			n++
		}
	}
	return n
}

func (f *fakeBkashV2Live) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v2/tokenized-checkout")
	var in map[string]string
	_ = json.NewDecoder(r.Body).Decode(&in)
	f.calls, f.bodies = append(f.calls, path), append(f.bodies, in)
	reply := func(v any) { w.Header().Set("Content-Type", "application/json"); _ = json.NewEncoder(w).Encode(v) }
	if path == "/auth/grant-token" {
		reply(map[string]any{"statusCode": "0000", "id_token": "IDT-live", "refresh_token": "RT", "expires_in": 3600})
		return
	}
	p := f.payments[in["paymentId"]]
	if path != "/payment/create" && p == nil {
		reply(map[string]any{"externalCode": "2002", "errorMessageEn": "Invalid Payment ID"})
		return
	}
	view := func(id string) map[string]any {
		ver := map[bool]string{true: "Complete", false: "Incomplete"}[f.approved[id]]
		out := map[string]any{"paymentId": id, "transactionStatus": p.status, "amount": p.amount, "currency": "BDT", "intent": "sale",
			"merchantInvoice": p.invoice, "verificationStatus": ver}
		if p.trx != "" {
			out["trxId"], out["payerAccount"] = p.trx, "01711500001"
		}
		return out
	}
	switch path {
	case "/payment/create":
		id := fmt.Sprintf("TR0011live%d", len(f.payments)+1)
		f.payments[id] = &struct{ status, amount, invoice, trx string }{"Initiated", in["amount"], in["merchantInvoiceNumber"], ""}
		reply(map[string]any{"paymentId": id, "bkashURL": "https://sandbox.payment.bkash.com/?paymentId=" + id, "transactionStatus": "Initiated",
			"amount": in["amount"], "currency": "BDT", "intent": in["intent"], "merchantInvoiceNumber": in["merchantInvoiceNumber"]})
	case "/payment/execute":
		if p.status != "Initiated" || !f.approved[in["paymentId"]] {
			reply(map[string]any{"externalCode": "2056", "errorMessageEn": "Invalid Payment State"})
			return
		}
		p.status, p.trx = "Completed", "DJ67LIVE"
		reply(view(in["paymentId"]))
	case "/query/payment":
		reply(view(in["paymentId"]))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

const ipnTopic = "arn:aws:sns:ap-southeast-1:354285753755:bpt_01929918365"
const ipnCertURL = "https://sns.ap-southeast-1.amazonaws.com/SimpleNotificationService-payments-test.pem"

// fakeSNS signs SNS deliveries (AWS's canonical string, SignatureVersion 1) and serves their certificate and
// subscription confirmations through the hub's HTTP client; everything else goes to the fake bKash.
type fakeSNS struct {
	key       *rsa.PrivateKey
	cert      []byte
	next      http.RoundTripper
	mu        sync.Mutex
	confirmed []string
}

// fakeSNSKey is one signing key for the whole test process: the adapter caches signing certificates by URL
// (process-wide), so every fakeSNS must serve the same certificate at ipnCertURL.
var fakeSNSKey = sync.OnceValues(func() (*rsa.PrivateKey, []byte) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "sns.amazonaws.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		panic(err)
	}
	return k, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
})

func newFakeSNS(t *testing.T, next http.RoundTripper) *fakeSNS {
	t.Helper()
	k, cert := fakeSNSKey()
	return &fakeSNS{key: k, cert: cert, next: next}
}

func (f *fakeSNS) RoundTrip(r *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(r.URL.Hostname(), ".amazonaws.com") {
		return f.next.RoundTrip(r)
	}
	resp := func(code int, body []byte) *http.Response {
		return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(body)), Header: http.Header{}, Request: r}
	}
	switch {
	case r.URL.String() == ipnCertURL:
		return resp(200, f.cert), nil
	case r.URL.Query().Get("Action") == "ConfirmSubscription":
		f.mu.Lock()
		f.confirmed = append(f.confirmed, r.URL.Query().Get("TopicArn"))
		f.mu.Unlock()
		return resp(200, []byte("<ConfirmSubscriptionResponse/>")), nil
	}
	return resp(404, nil), nil
}

// sign returns m as SNS delivers it, signed with key (another key = a forgery).
func (f *fakeSNS) sign(t *testing.T, key *rsa.PrivateKey, m map[string]string) []byte {
	t.Helper()
	m["SignatureVersion"], m["SigningCertURL"] = "1", ipnCertURL
	order := []string{"Message", "MessageId", "Subject", "Timestamp", "TopicArn", "Type"}
	if m["Type"] == "SubscriptionConfirmation" {
		order = []string{"Message", "MessageId", "SubscribeURL", "Timestamp", "Token", "TopicArn", "Type"}
	}
	var b strings.Builder
	for _, k := range order {
		if v, ok := m[k]; ok {
			b.WriteString(k + "\n" + v + "\n")
		}
	}
	d := sha1.Sum([]byte(b.String())) //nolint:gosec // SNS SignatureVersion 1
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA1, d[:])
	if err != nil {
		t.Fatal(err)
	}
	m["Signature"] = base64.StdEncoding.EncodeToString(sig)
	out, _ := json.Marshal(m)
	return out
}

func TestBkashV2LiveCheckoutAndIPN(t *testing.T) {
	fake := &fakeBkashV2Live{payments: map[string]*struct{ status, amount, invoice, trx string }{}, approved: map[string]bool{}}
	srv := httptest.NewTLSServer(fake)
	t.Cleanup(srv.Close)
	sns := newFakeSNS(t, srv.Client().Transport)
	mod := payments.New().(*payments.Module)
	database := testkit.NewDB(t, mod)
	d := testkit.NewDeps(t, database)
	clk := testkit.Clock(d)
	d.Integr = integrations.NewHub(integrations.Options{Mode: config.ModeLive, WebhookSecret: d.Config.LinkSecret, Clock: clk, Log: d.Log,
		HTTP: &http.Client{Transport: sns}})
	testkit.InitModules(t, d)
	env := &testkit.Env{DB: database, Deps: d, Clock: clk, Tenant: testkit.NewTenant(t, database), Handler: app.NewHandler(d, nil)}
	h := wire(t, env, mod)
	bd := h.tenant(t, "BD")
	if _, err := h.env.Deps.Settings.Set(h.ctx, &bd, payments.ModuleID, map[string]any{"credentials": map[string]any{"bkash": map[string]any{
		"app_key": "app-key-v2-live", "app_secret": "app-secret", "username": "merchant", "password": "pw", "base_url": srv.URL + "/v2/tokenized-checkout",
		"mode": "test", "api_version": payment.BkashAPIV2, "ipn_topic_arn": ipnTopic}}}, "ops"); err != nil {
		t.Fatal(err)
	}
	h.enable(t, bd, "bkash")
	a, err := h.port.CreatePayment(h.ctx, bd, h.request(49900, "BDT", "bkash"))
	if err != nil || a.NextAction.Type != contracts.PaymentNextRedirect {
		t.Fatalf("create: %+v %v", a, err)
	}
	if fake.count("/payment/create") != 1 || fake.bodies[1]["intent"] != "sale" || fake.bodies[1]["merchantInvoiceNumber"] != a.ID.String() {
		t.Fatalf("create call: %v %+v", fake.calls, fake.bodies)
	}
	// the payer approves on bKash's page; its (unsigned) callback makes Owletly execute the payment once
	ref := h.attempt(t, bd, a.ID).ProviderRef
	fake.mu.Lock()
	fake.approved[ref] = true
	fake.mu.Unlock()
	testkit.Status(t, h.do(t, "GET", "/hooks/payments/bkash?paymentID="+ref+"&status=success&signature=s1", "", nil), 200)
	if got, _ := h.port.GetAttempt(h.ctx, bd, a.ID); got.Status != contracts.PaymentCaptured || got.AmountCaptured != money.BDT(49900) ||
		fake.count("/payment/execute") != 1 {
		t.Fatalf("after the callback: %+v (executes %d)", got, fake.count("/payment/execute"))
	}

	ipn := "/hooks/payments/bkash/ipn/" + bd.String()
	post := func(body []byte, typ string) *httptest.ResponseRecorder {
		return h.do(t, "POST", ipn, "", json.RawMessage(body), "x-amz-sns-message-type", typ, "Content-Type", "text/plain; charset=UTF-8")
	}
	now := clk.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	// the subscription confirmation is verified, then confirmed with a GET of its SNS URL
	sub := sns.sign(t, sns.key, map[string]string{"Type": "SubscriptionConfirmation", "MessageId": "165545c9", "Token": "2336412f",
		"TopicArn": ipnTopic, "Message": "You have chosen to subscribe to the topic " + ipnTopic + ".", "Timestamp": now,
		"SubscribeURL": "https://sns.ap-southeast-1.amazonaws.com/?Action=ConfirmSubscription&TopicArn=" + url.QueryEscape(ipnTopic) + "&Token=2336412f"})
	testkit.Status(t, post(sub, "SubscriptionConfirmation"), 200)
	if len(sns.confirmed) != 1 || sns.confirmed[0] != ipnTopic {
		t.Fatalf("subscription confirmations: %v", sns.confirmed)
	}
	// a completed payment names the attempt (merchantInvoiceNumber) and is pulled
	msg := `{"dateTime":"20261218122852","debitMSISDN":"8801711500001","trxID":"DJ67LIVE","transactionStatus":"Completed","transactionType":"10004246",` +
		`"amount":"499.00","currency":"BDT","merchantInvoiceNumber":"` + a.ID.String() + `"}`
	note := map[string]string{"Type": "Notification", "MessageId": "20d48143-6af4", "TopicArn": ipnTopic, "Message": msg, "Timestamp": now}
	queries := fake.count("/query/payment")
	rec := post(sns.sign(t, sns.key, note), "Notification")
	testkit.Status(t, rec, 200)
	if !strings.Contains(rec.Body.String(), "processed") || fake.count("/query/payment") <= queries {
		t.Fatalf("the IPN was not pulled: %s (queries %d → %d)", rec.Body.String(), queries, fake.count("/query/payment"))
	}
	if again := post(sns.sign(t, sns.key, note), "Notification"); !strings.Contains(again.Body.String(), "duplicate") {
		t.Fatalf("an SNS redelivery: %s", again.Body.String())
	}
	trail := h.attempt(t, bd, a.ID).Webhooks
	verified := false
	for _, w := range trail {
		verified = verified || (w.Verified && w.EventID == "sns:20d48143-6af4")
	}
	if !verified {
		t.Fatalf("the IPN is not on the attempt's webhook trail: %+v", trail)
	}
	// forgeries: another signing key, another topic, a plain callback body; and a workspace without a topic
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	forged := map[string]string{"Type": "Notification", "MessageId": "f1", "TopicArn": ipnTopic, "Message": msg, "Timestamp": now}
	testkit.Status(t, post(sns.sign(t, other, forged), "Notification"), 401)
	foreign := map[string]string{"Type": "Notification", "MessageId": "f2", "TopicArn": "arn:aws:sns:ap-southeast-1:111111111111:bpt_x", "Message": msg, "Timestamp": now}
	testkit.Status(t, post(sns.sign(t, sns.key, foreign), "Notification"), 401)
	unconfigured := h.tenant(t, "BD")
	rec = h.do(t, "POST", "/hooks/payments/bkash/ipn/"+unconfigured.String(), "", json.RawMessage(sns.sign(t, sns.key, map[string]string{
		"Type": "Notification", "MessageId": "f3", "TopicArn": ipnTopic, "Message": msg, "Timestamp": now})), "x-amz-sns-message-type", "Notification")
	testkit.Status(t, rec, 404) // no IPN topic: no listener
	testkit.Status(t, h.do(t, "POST", ipn, "", map[string]any{"paymentID": ref, "transactionStatus": "Completed"}), 401)
	testkit.Status(t, h.do(t, "POST", "/hooks/payments/bkash/ipn/not-a-workspace", "", map[string]any{}), 404)
	testkit.Status(t, h.do(t, "POST", "/hooks/payments/bkash/ipn/"+uuid.Nil.String(), "", map[string]any{}), 404)

	// BUG-0501: the payer's own return (bKash's callbackURL is the return URL) executes an approved v2 payment once,
	// whether bKash names it paymentID (documented) or paymentId (v2's answers' spelling)
	for i, param := range []string{"paymentID", "paymentId"} {
		b, err := h.port.CreatePayment(h.ctx, bd, h.request(int64(10000+i), "BDT", "bkash"))
		if err != nil {
			t.Fatal(err)
		}
		bref := h.attempt(t, bd, b.ID).ProviderRef
		fake.mu.Lock()
		fake.approved[bref] = true
		fake.mu.Unlock()
		executes := fake.count("/payment/execute")
		_, q := redirectQuery(t, h.do(t, "GET", payments.ReturnPathForTest(h.env.Deps.Config.LinkSecret, bd, b.ID)+"?"+param+"="+bref+
			"&status=success&signature=s2", "", nil))
		if got, _ := h.port.GetAttempt(h.ctx, bd, b.ID); q.Get("status") != contracts.PaymentCaptured || got.Status != contracts.PaymentCaptured ||
			fake.count("/payment/execute") != executes+1 {
			t.Fatalf("return with %s: %v %+v (executes %d → %d)", param, q, got, executes, fake.count("/payment/execute"))
		}
	}
}
