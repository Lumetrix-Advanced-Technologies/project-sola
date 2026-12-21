package payments_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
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

// Review of BUG-0501 (2026-12-19): the operator's bKash API pin cannot be dropped by the merchant; each payment keeps
// the API it was made on after a switch; and the IPN's subscription confirmation that bKash's provisioning sends before
// the merchant has the topic is held and confirmed once the topic is saved.

// setTenantBkash merges kv into the tenant layer's credentials.bkash as the operator does (the ops settings editor).
func setTenantBkash(t *testing.T, h *harness, tenant uuid.UUID, kv map[string]any) {
	t.Helper()
	layer, err := h.env.Deps.Settings.Get(h.ctx, &tenant, payments.ModuleID)
	if err != nil {
		t.Fatal(err)
	}
	creds, _ := layer["credentials"].(map[string]any)
	if creds == nil {
		creds = map[string]any{}
	}
	bk, _ := creds["bkash"].(map[string]any)
	if bk == nil {
		bk = map[string]any{}
	}
	for k, v := range kv {
		bk[k] = v
	}
	creds["bkash"], layer["credentials"] = bk, creds
	if _, err := h.env.Deps.Settings.Set(h.ctx, &tenant, payments.ModuleID, layer, "ops"); err != nil {
		t.Fatal(err)
	}
}

func tenantBkashLayer(t *testing.T, h *harness, tenant uuid.UUID) map[string]any {
	t.Helper()
	layer, err := h.env.Deps.Settings.Get(h.ctx, &tenant, payments.ModuleID)
	if err != nil {
		t.Fatal(err)
	}
	creds, _ := layer["credentials"].(map[string]any)
	bk, _ := creds["bkash"].(map[string]any)
	return bk
}

// Problem 3 of the review: checkMerchantPatch let null through for every operator-only credential, and the merge then
// deleted the tenant layer's key, so a merchant could undo the operator's per-workspace API pin (a lab override, or a
// workspace kept on v1.2.0-beta while the platform moves to v2).
func TestBkashAPIPinCannotBeDroppedByTheMerchant(t *testing.T) {
	h := newHarness(t)
	bd := h.tenant(t, "BD")
	h.enable(t, bd, "bkash")
	owner := h.owner(t, bd)
	h.setGlobal(t, map[string]any{"credentials": map[string]any{"bkash": map[string]any{"api_version": payment.BkashAPIV2}}})
	setTenantBkash(t, h, bd, map[string]any{"api_version": payment.BkashAPIV1}) // this workspace stays on v1.2.0-beta
	for name, patch := range map[string]map[string]any{
		"null":                   {"credentials": map[string]any{"bkash": map[string]any{"api_version": nil}}},
		"the bKash object":       {"credentials": map[string]any{"bkash": nil}},
		"the credentials object": {"credentials": nil},
	} {
		rec := h.do(t, "PUT", "/v1/payments/settings", owner, patch)
		if rec.Code != 403 || !strings.Contains(rec.Body.String(), "setting_operator_only") {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
	if v := tenantBkashLayer(t, h, bd)["api_version"]; v != payment.BkashAPIV1 {
		t.Fatalf("the operator's pin is gone: %v", v)
	}
	// the merchant's own bKash fields are still its to change, and the pin stays
	topic := "arn:aws:sns:ap-southeast-1:354285753755:bpt_01823072645"
	rec := h.do(t, "PUT", "/v1/payments/settings", owner, map[string]any{"credentials": map[string]any{"bkash": map[string]any{"ipn_topic_arn": topic}}})
	testkit.Status(t, rec, 200)
	if bk := bkashCreds(rec, t); bk["api_version"] != payment.BkashAPIV1 || bk["ipn_topic_arn"] != topic {
		t.Fatalf("after the merchant's save: %+v", bk)
	}

	// a workspace without a pin of its own: a round trip of today's value is no change (never written into its layer,
	// so it follows the platform when the operator moves it), and null is no change either
	other := h.tenant(t, "BD")
	h.enable(t, other, "bkash")
	mine := h.owner(t, other)
	testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", mine, map[string]any{"credentials": map[string]any{"bkash": map[string]any{
		"api_version": payment.BkashAPIV2}}}), 200)
	if _, pinned := tenantBkashLayer(t, h, other)["api_version"]; pinned {
		t.Fatal("a form round trip pinned the platform's API into the workspace's layer")
	}
	testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", mine, map[string]any{"credentials": map[string]any{"bkash": map[string]any{
		"api_version": nil}}}), 200)
	h.setGlobal(t, map[string]any{"credentials": map[string]any{"bkash": map[string]any{"api_version": payment.BkashAPIV1}}})
	rec = h.do(t, "GET", "/v1/payments/settings", mine, nil)
	testkit.Status(t, rec, 200)
	if bk := bkashCreds(rec, t); bk["api_version"] != payment.BkashAPIV1 {
		t.Fatalf("the workspace does not follow the platform: %+v", bk)
	}
}

// --- a bKash serving both APIs on one host, like bKash's own layout -----------------------------------------------

type fakeBkashBoth struct {
	mu       sync.Mutex
	calls    []string // "<v1|v2> <path>"
	payments map[string]*struct {
		api, status, amount, invoice, trx string
		approved                          bool
		refunds                           []map[string]string
	}
	seq int
}

func (f *fakeBkashBoth) count(call string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == call {
			n++
		}
	}
	return n
}

func (f *fakeBkashBoth) approve(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.payments[id].approved = true
}

func (f *fakeBkashBoth) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var in map[string]string
	_ = json.NewDecoder(r.Body).Decode(&in)
	reply := func(v any) { w.Header().Set("Content-Type", "application/json"); _ = json.NewEncoder(w).Encode(v) }
	api, path := "", r.URL.Path
	switch {
	case strings.HasPrefix(path, "/"+payment.BkashAPIV1+"/"):
		api, path = "v1", strings.TrimPrefix(path, "/"+payment.BkashAPIV1)
	case strings.HasPrefix(path, "/v2/tokenized-checkout/"):
		api, path = "v2", strings.TrimPrefix(path, "/v2/tokenized-checkout")
	default:
		w.WriteHeader(http.StatusNotFound)
		return
	}
	f.calls = append(f.calls, api+" "+path)
	id := in["paymentID"]
	if api == "v2" {
		id = in["paymentId"]
	}
	p := f.payments[id]
	create := path == "/tokenized/checkout/create" || path == "/payment/create"
	grant := strings.HasSuffix(path, "/token/grant") || path == "/auth/grant-token"
	if !create && !grant && (p == nil || p.api != api) { // a payment of the other API is unknown here
		w.WriteHeader(http.StatusNotFound)
		return
	}
	switch api + " " + path {
	case "v1 /tokenized/checkout/token/grant":
		reply(map[string]any{"id_token": "tok-v1", "expires_in": 3600, "statusCode": "0000"})
	case "v2 /auth/grant-token":
		reply(map[string]any{"statusCode": "0000", "id_token": "tok-v2", "refresh_token": "RT", "expires_in": 3600})
	case "v1 /tokenized/checkout/create", "v2 /payment/create":
		f.seq++
		id = fmt.Sprintf("TR%s%04d", strings.ToUpper(api), f.seq)
		f.payments[id] = &struct {
			api, status, amount, invoice, trx string
			approved                          bool
			refunds                           []map[string]string
		}{api: api, status: "Initiated", amount: in["amount"], invoice: in["merchantInvoiceNumber"]}
		if api == "v1" {
			reply(map[string]any{"paymentID": id, "bkashURL": "https://sandbox.payment.bkash.com/?paymentId=" + id, "amount": in["amount"],
				"currency": "BDT", "transactionStatus": "Initiated", "merchantInvoiceNumber": in["merchantInvoiceNumber"], "statusCode": "0000"})
			return
		}
		reply(map[string]any{"paymentId": id, "bkashURL": "https://sandbox.payment.bkash.com/?paymentId=" + id, "transactionStatus": "Initiated",
			"amount": in["amount"], "currency": "BDT", "intent": "sale", "merchantInvoiceNumber": in["merchantInvoiceNumber"]})
	case "v1 /tokenized/checkout/execute", "v2 /payment/execute":
		if p.status == "Initiated" && p.approved {
			p.status, p.trx = "Completed", "TRX"+id
		}
		fallthrough
	case "v1 /tokenized/checkout/payment/status", "v2 /query/payment":
		if api == "v1" {
			reply(map[string]any{"paymentID": id, "trxID": p.trx, "transactionStatus": p.status, "amount": p.amount, "currency": "BDT",
				"payerReference": "01711500001", "merchantInvoiceNumber": p.invoice, "statusCode": "0000"})
			return
		}
		ver := map[bool]string{true: "Complete", false: "Incomplete"}[p.approved]
		out := map[string]any{"paymentId": id, "transactionStatus": p.status, "amount": p.amount, "currency": "BDT", "intent": "sale",
			"merchantInvoice": p.invoice, "verificationStatus": ver}
		if p.trx != "" {
			out["trxId"], out["payerAccount"] = p.trx, "01711500001"
		}
		reply(out)
	case "v1 /tokenized/checkout/payment/refund":
		rf := fmt.Sprintf("RFV1%d", len(p.refunds)+1)
		p.refunds = append(p.refunds, map[string]string{"id": rf})
		reply(map[string]any{"originalTrxID": in["trxID"], "refundTrxID": rf, "transactionStatus": "Completed", "amount": in["amount"],
			"currency": "BDT", "statusCode": "0000"})
	case "v2 /refund/payment/transaction":
		rf := map[string]string{"refundTrxId": fmt.Sprintf("RFV2%d", len(p.refunds)+1), "refundTransactionStatus": "Completed",
			"refundAmount": in["refundAmount"], "completedTime": "2026-12-19T10:00:01:000 GMT+0600"}
		p.refunds = append(p.refunds, rf)
		reply(map[string]any{"originalTrxId": p.trx, "refundTrxId": rf["refundTrxId"], "refundTransactionStatus": "Completed",
			"refundAmount": in["refundAmount"], "currency": "BDT", "completedTime": rf["completedTime"]})
	case "v2 /refund/payment/status":
		reply(map[string]any{"originalTrxId": p.trx, "refundTransactions": append([]map[string]string{}, p.refunds...)})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// Problem 4 of the review: the live adapter took the API from today's setting, so after an operator's switch a payment
// made on v1.2.0-beta was executed, queried and refunded through v2 (whether v2 knows v1 paymentIDs is unknown), while the
// simulator kept each payment's API and hid it. Now each attempt records the API it was made on (provider_api) and is
// always operated through it; the switch applies to new payments only, in both directions.
func TestBkashAttemptKeepsItsAPIAfterASwitch(t *testing.T) {
	fake := &fakeBkashBoth{payments: map[string]*struct {
		api, status, amount, invoice, trx string
		approved                          bool
		refunds                           []map[string]string
	}{}}
	srv := httptest.NewTLSServer(fake)
	t.Cleanup(srv.Close)
	mod := payments.New().(*payments.Module)
	database := testkit.NewDB(t, mod)
	d := testkit.NewDeps(t, database)
	clk := testkit.Clock(d)
	d.Integr = integrations.NewHub(integrations.Options{Mode: config.ModeLive, WebhookSecret: d.Config.LinkSecret, Clock: clk, Log: d.Log,
		HTTP: srv.Client()})
	testkit.InitModules(t, d)
	env := &testkit.Env{DB: database, Deps: d, Clock: clk, Tenant: testkit.NewTenant(t, database), Handler: app.NewHandler(d, nil)}
	h := wire(t, env, mod)
	bd := h.tenant(t, "BD")
	// the operator's endpoint override is written for v1.2.0-beta; it serves v2 payments on the same host
	setTenantBkash(t, h, bd, map[string]any{"app_key": "app-key-switch", "app_secret": "app-secret", "username": "merchant", "password": "pw",
		"base_url": srv.URL + "/" + payment.BkashAPIV1, "mode": "test"})
	h.enable(t, bd, "bkash")
	stored := func(id uuid.UUID, api string) {
		t.Helper()
		if n := h.count(t, bd, `SELECT count(*) FROM payments.attempts WHERE id = $1 AND provider_api = $2`, id, api); n != 1 {
			t.Fatalf("attempt %s does not record API %s", id, api)
		}
	}
	callback := func(ref string) {
		t.Helper()
		testkit.Status(t, h.do(t, "GET", "/hooks/payments/bkash?paymentID="+ref+"&status=success", "", nil), 200)
	}

	a, err := h.port.CreatePayment(h.ctx, bd, h.request(49900, "BDT", "bkash"))
	if err != nil {
		t.Fatal(err)
	}
	stored(a.ID, payment.BkashAPIV1)
	refA := h.attempt(t, bd, a.ID).ProviderRef
	// the operator moves the workspace to v2 while the shopper is still on bKash's page
	setTenantBkash(t, h, bd, map[string]any{"api_version": payment.BkashAPIV2})
	b, err := h.port.CreatePayment(h.ctx, bd, h.request(25000, "BDT", "bkash"))
	if err != nil {
		t.Fatal(err)
	}
	stored(b.ID, payment.BkashAPIV2)
	refB := h.attempt(t, bd, b.ID).ProviderRef
	if fake.count("v1 /tokenized/checkout/create") != 1 || fake.count("v2 /payment/create") != 1 {
		t.Fatalf("creates: %v", fake.calls)
	}

	// the v1 payment is executed, pulled and refunded through v1.2.0-beta, the v2 one through v2
	fake.approve(refA)
	callback(refA)
	if got, _ := h.port.GetAttempt(h.ctx, bd, a.ID); got.Status != contracts.PaymentCaptured || fake.count("v1 /tokenized/checkout/execute") != 1 {
		t.Fatalf("the v1 payment after the switch: %+v (calls %v)", got, fake.calls)
	}
	fake.approve(refB)
	callback(refB)
	if got, _ := h.port.GetAttempt(h.ctx, bd, b.ID); got.Status != contracts.PaymentCaptured || fake.count("v2 /payment/execute") != 1 {
		t.Fatalf("the v2 payment: %+v (calls %v)", got, fake.calls)
	}
	if r, err := h.port.Refund(h.ctx, bd, a.ID, money.New(10000, "BDT"), "size"); err != nil || r.Status != contracts.PaymentRefundSucceeded ||
		fake.count("v1 /tokenized/checkout/payment/refund") != 1 {
		t.Fatalf("refund of the v1 payment: %+v %v (calls %v)", r, err, fake.calls)
	}
	// and back: the operator returns the workspace to v1.2.0-beta; the v2 payment stays a v2 payment
	setTenantBkash(t, h, bd, map[string]any{"api_version": payment.BkashAPIV1})
	if r, err := h.port.Refund(h.ctx, bd, b.ID, money.New(5000, "BDT"), "late"); err != nil || r.Status != contracts.PaymentRefundSucceeded ||
		fake.count("v2 /refund/payment/transaction") != 1 {
		t.Fatalf("refund of the v2 payment after switching back: %+v %v (calls %v)", r, err, fake.calls)
	}
	queries := fake.count("v2 /query/payment")
	testkit.Status(t, h.do(t, "POST", "/v1/payments/attempts/"+b.ID.String()+"/sync", h.owner(t, bd), nil), 200)
	if fake.count("v2 /query/payment") <= queries {
		t.Fatalf("the v2 payment was not pulled through v2: %v", fake.calls)
	}
	for _, c := range fake.calls {
		if strings.HasPrefix(c, "v2 ") && slices.Contains([]string{"/tokenized/checkout/execute", "/tokenized/checkout/payment/status"}, strings.TrimPrefix(c, "v2 ")) {
			t.Fatalf("a v1 path on v2: %s", c)
		}
	}
	// a new payment uses today's API again
	c, err := h.port.CreatePayment(h.ctx, bd, h.request(1000, "BDT", "bkash"))
	if err != nil {
		t.Fatal(err)
	}
	stored(c.ID, payment.BkashAPIV1)
}

// Problem 1 of the review: bKash's provisioning sends the IPN's one-time SNS subscription confirmation, often before the
// merchant has the topic ARN to save; the listener refused it (no topic: 404), so the subscription was never confirmed
// and no IPN ever came, with nothing to show why. Now a signed confirmation is held and confirmed when the merchant saves
// its topic, and the settings view says where the subscription stands.
func TestBkashIPNConfirmationBeforeItsTopic(t *testing.T) {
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
	workspace := func(topic string) uuid.UUID {
		t.Helper()
		id := h.tenant(t, "BD")
		kv := map[string]any{"app_key": "app-key-ipn", "app_secret": "app-secret", "username": "merchant", "password": "pw",
			"base_url": srv.URL + "/v2/tokenized-checkout", "mode": "test", "api_version": payment.BkashAPIV2}
		if topic != "" {
			kv["ipn_topic_arn"] = topic
		}
		setTenantBkash(t, h, id, kv)
		h.enable(t, id, "bkash")
		return id
	}
	state := func(id uuid.UUID) map[string]any {
		t.Helper()
		rec := h.do(t, "GET", "/v1/payments/settings", h.owner(t, id), nil)
		testkit.Status(t, rec, 200)
		st, _ := bkashCreds(rec, t)["ipn_subscription"].(map[string]any)
		return st
	}
	save := func(id uuid.UUID, topic string) {
		t.Helper()
		testkit.Status(t, h.do(t, "PUT", "/v1/payments/settings", h.owner(t, id), map[string]any{"credentials": map[string]any{"bkash": map[string]any{
			"ipn_topic_arn": topic}}}), 200)
	}
	post := func(id uuid.UUID, body []byte, typ string) *httptest.ResponseRecorder {
		return h.do(t, "POST", "/hooks/payments/bkash/ipn/"+id.String(), "", json.RawMessage(body), "x-amz-sns-message-type", typ,
			"Content-Type", "text/plain; charset=UTF-8")
	}
	confirmation := func(key *rsa.PrivateKey, topic, token string) []byte {
		return sns.sign(t, key, map[string]string{"Type": "SubscriptionConfirmation", "MessageId": "sub-" + token, "Token": token,
			"TopicArn": topic, "Message": "You have chosen to subscribe to the topic " + topic + ".",
			"Timestamp":    clk.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
			"SubscribeURL": "https://sns.ap-southeast-1.amazonaws.com/?Action=ConfirmSubscription&TopicArn=" + url.QueryEscape(topic) + "&Token=" + token})
	}
	confirmed := func() []string {
		sns.mu.Lock()
		defer sns.mu.Unlock()
		return append([]string(nil), sns.confirmed...)
	}

	bd := workspace("")
	if st := state(bd); st["status"] != "off" {
		t.Fatalf("before anything: %+v", st)
	}
	// bKash sets IPN up before the merchant has the topic: the confirmation is verified and held, not confirmed
	rec := post(bd, confirmation(sns.key, ipnTopic, "tok1"), "SubscriptionConfirmation")
	testkit.Status(t, rec, 200)
	if !strings.Contains(rec.Body.String(), "held") || len(confirmed()) != 0 {
		t.Fatalf("held: %s (confirmed %v)", rec.Body.String(), confirmed())
	}
	if st := state(bd); st["status"] != "held" || st["topic_arn"] != ipnTopic || st["expires_at"] == nil {
		t.Fatalf("the view while held: %+v", st)
	}
	// a forged confirmation is refused and nothing is held for it; a notification still finds no listener
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	testkit.Status(t, post(bd, confirmation(other, "arn:aws:sns:ap-southeast-1:111111111111:bpt_forged", "tokf"), "SubscriptionConfirmation"), 401)
	if n := h.count(t, bd, `SELECT count(*) FROM payments.ipn_subscriptions WHERE topic_arn LIKE '%bpt_forged'`); n != 0 {
		t.Fatalf("a forged confirmation was held (%d)", n)
	}
	note := func(id string) []byte {
		return sns.sign(t, sns.key, map[string]string{"Type": "Notification", "MessageId": id, "TopicArn": ipnTopic,
			"Message": `{"trxID":"DJ67X","transactionStatus":"Completed","amount":"10","currency":"BDT"}`, "Timestamp": clk.Now().UTC().Format("2006-01-02T15:04:05.000Z")})
	}
	testkit.Status(t, post(bd, note("n0"), "Notification"), 404)

	// the merchant saves a mistyped topic: nothing is confirmed, and the view says the confirmation names another topic
	save(bd, "arn:aws:sns:ap-southeast-1:354285753755:bpt_typo")
	if st := state(bd); st["status"] != "other_topic" || st["topic_arn"] != ipnTopic || len(confirmed()) != 0 {
		t.Fatalf("a mistyped topic: %+v (confirmed %v)", st, confirmed())
	}
	// the merchant saves the topic bKash gave: the held confirmation is confirmed, once
	save(bd, ipnTopic)
	if got := confirmed(); len(got) != 1 || got[0] != ipnTopic {
		t.Fatalf("confirmations: %v", got)
	}
	if st := state(bd); st["status"] != "confirmed" || st["confirmed_at"] == nil {
		t.Fatalf("the view once confirmed: %+v", st)
	}
	save(bd, ipnTopic)
	if len(confirmed()) != 1 {
		t.Fatalf("saving again confirmed it again: %v", confirmed())
	}
	testkit.Status(t, post(bd, note("n1"), "Notification"), 200) // IPN flows now

	// the topic saved first (the order the runbook used to require): confirmed at once, and the view shows it
	first := workspace(ipnTopic)
	if st := state(first); st["status"] != "awaiting_confirmation" {
		t.Fatalf("a saved topic before its confirmation: %+v", st)
	}
	testkit.Status(t, post(first, confirmation(sns.key, ipnTopic, "tok2"), "SubscriptionConfirmation"), 200)
	if st := state(first); st["status"] != "confirmed" || len(confirmed()) != 2 {
		t.Fatalf("confirmed at once: %+v (confirmed %v)", st, confirmed())
	}

	// SNS's token lasts two days: a confirmation held longer is not confirmed, and the view says to ask bKash again
	late := workspace("")
	testkit.Status(t, post(late, confirmation(sns.key, ipnTopic, "tok3"), "SubscriptionConfirmation"), 200)
	clk.Advance(payment.SNSConfirmTTL + time.Hour)
	save(late, ipnTopic)
	if st := state(late); st["status"] != "expired" || len(confirmed()) != 2 {
		t.Fatalf("an expired confirmation: %+v (confirmed %v)", st, confirmed())
	}
	// anyone can subscribe the public listener to topics of their own: only a few confirmations are kept
	for i := range 7 {
		topic := fmt.Sprintf("arn:aws:sns:ap-southeast-1:222222222222:spam_%d", i)
		testkit.Status(t, post(late, confirmation(sns.key, topic, fmt.Sprintf("spam%d", i)), "SubscriptionConfirmation"), 200)
		clk.Advance(time.Second)
	}
	if n := h.count(t, late, `SELECT count(*) FROM payments.ipn_subscriptions WHERE status <> 'confirmed'`); n != 5 {
		t.Fatalf("held confirmations kept: %d", n)
	}
}
