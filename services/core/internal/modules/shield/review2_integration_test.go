package shield_test

// Regression tests from the second independent adversarial review of the shield module
// (2026-11-27, continuing the interrupted 2026-11-22 review whose findings are R1–R9 in
// review_integration_test.go). Each test failed against the code before its fix; the bug
// log is in kb/architecture/modules/shield.md ("Review findings").

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/modules/shield"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// publishOutcome publishes sales.order.<delivered|refused> for a fresh order of tenant.
func (h *harness) publishOutcome(t *testing.T, tenant uuid.UUID, phone string, status contracts.OrderStatus, at time.Time) uuid.UUID {
	t.Helper()
	oid := uuid.New()
	data := map[string]any{"order_id": oid, "status": status, "snapshot": contracts.OrderSnapshot{ID: oid,
		Customer: contracts.Customer{Phone: phone}}}
	switch status {
	case contracts.StatusDelivered:
		data["delivered_at"] = at
	case contracts.StatusRefused:
		data["refused_at"] = at
	}
	h.publish(t, tenant, "sales.order."+string(status), oid.String(), data)
	return oid
}

// simulateAs runs POST /v1/shield/simulate for tenant (owner) and returns the decoded body.
func (h *harness) simulateAs(t *testing.T, tenant uuid.UUID, body map[string]any) map[string]any {
	t.Helper()
	rec := h.env.Do(t, "POST", "/v1/shield/simulate", h.env.TokenFor(t, tenant, uuid.New(), "owner"), body)
	testkit.Status(t, rec, 200)
	return testkit.JSON[map[string]any](t, rec)
}

// R10: a workspace that does not share with the network (network_participation = false) read
// other merchants' outcomes through POST /simulate {"settings": {"network_participation": true}}:
// the what-if settings decided participation, bypassing give-to-get (fraud-scoring §3.1, §12).
func TestReview2SimulateCannotWidenNetworkAccess(t *testing.T) {
	h := newHarness(t)
	A := h.env.Tenant
	B, C := testkit.NewTenant(t, h.env.DB), testkit.NewTenant(t, h.env.DB)
	const phone = "+8801711000410" // simulator courier: no history
	now := h.env.Clock.Now()
	h.publishOutcome(t, B, phone, contracts.StatusRefused, now)
	h.publishOutcome(t, C, phone, contracts.StatusRefused, now)
	req := map[string]any{"phone": phone, "amount_minor": 150000, "evidence": map[string]any{"q": 0.8}}
	derivedR := func(m map[string]any) float64 { return m["derived"].(map[string]any)["R"].(float64) }
	if r := derivedR(h.simulateAs(t, A, req)); r != 2 {
		t.Fatalf("setup: participating A sees R=%v, want 2", r)
	}

	h.setSettings(t, A, map[string]any{"network_participation": false})
	if r := derivedR(h.simulateAs(t, A, req)); r != 0 {
		t.Fatalf("non-participating A sees network R=%v", r)
	}
	req["settings"] = map[string]any{"network_participation": true}
	got := h.simulateAs(t, A, req)
	if r := derivedR(got); r != 0 {
		t.Fatalf("what-if settings widened network access: R=%v (%s)", r, mustJSON(t, got["assessment"].(map[string]any)["inputs"]))
	}
	// a simulation may still narrow access (participating tenant simulating "off")
	h.setSettings(t, A, map[string]any{"network_participation": true})
	req["settings"] = map[string]any{"network_participation": false}
	if r := derivedR(h.simulateAs(t, A, req)); r != 0 {
		t.Fatalf("what-if network_participation=false still read the network: R=%v", r)
	}
}

// R11: PUT /v1/shield/settings let a merchant point owletly-core at any host — credentials.*.base_url
// (the telephony gateway even over plain http, e.g. the cloud metadata endpoint or an internal
// service) and webhook_base_url — so the server made requests (with credentials) to tenant-chosen
// URLs: SSRF (security.md §4 "base URLs from configuration, never from request data"; pulse D-194).
func TestReview2ProviderURLsAreOperatorOnly(t *testing.T) {
	h := newHarness(t)
	for _, patch := range []map[string]any{
		{"credentials": map[string]any{"gateway": map[string]any{"base_url": "http://169.254.169.254/latest/meta-data"}}},
		{"credentials": map[string]any{"bkash": map[string]any{"base_url": "https://internal.example/bkash"}}},
		{"webhook_base_url": "https://evil.example"},
		{"webhook_base_url": map[string]any{"x": 1}}, // not a string: refused, never compared with ==
	} {
		rec := h.do(t, "PUT", "/v1/shield/settings", patch)
		if rec.Code != 403 || !strings.Contains(rec.Body.String(), "setting_operator_only") {
			t.Fatalf("tenant wrote %s: %d %s", mustJSON(t, patch), rec.Code, rec.Body.String())
		}
	}
	layer, _ := h.env.Deps.Settings.Get(h.ctx, &h.env.Tenant, "shield")
	if _, ok := layer["webhook_base_url"]; ok {
		t.Fatalf("operator-only key stored in the tenant layer: %+v", layer)
	}
	// secrets stay merchant-writable, and echoing the current URL back (a settings form) is fine
	rec := h.do(t, "PUT", "/v1/shield/settings", map[string]any{"webhook_base_url": "http://localhost:8080",
		"credentials": map[string]any{"gateway": map[string]any{"api_key": "gw-key-0123456789", "webhook_secret": "whsec-0123456789"}}})
	testkit.Status(t, rec, 200)
	// the operator (global layer, ops console) still configures provider endpoints
	if _, err := h.env.Deps.Settings.Set(h.ctx, nil, "shield", map[string]any{
		"credentials": map[string]any{"gateway": map[string]any{"base_url": "https://voice.owletly.example"}}}, "ops"); err != nil {
		t.Fatal(err)
	}
	v := testkit.JSON[map[string]any](t, h.do(t, "GET", "/v1/shield/settings", nil))
	gw := v["credentials"].(map[string]any)["gateway"].(map[string]any)
	if gw["base_url"] != "https://voice.owletly.example" || gw["api_key"] == "gw-key-0123456789" {
		t.Fatalf("effective gateway credentials %+v", gw)
	}
}

// R12: a report past blacklist_report_ttl_days stopped counting but stayed "active" in the
// merchant's table (and in the network until the daily purge): the merchant could never report the
// customer again — POST /blacklist returned the dead report (or 409 on the reused network id).
func TestReview2ExpiredReportCanBeFiledAgain(t *testing.T) {
	h := newHarness(t)
	mod := findShield(t, h)
	A := h.env.Tenant
	const phone = "+8801711000420"
	req := map[string]any{"phone": phone, "amount_minor": 150000, "evidence": map[string]any{"q": 0.8}}
	blacklisted := func() bool { return strings.Contains(mustJSON(t, h.simulateAs(t, A, req)), `"BLACKLISTED"`) }
	file := func() shield.BlacklistReport {
		rec := h.do(t, "POST", "/v1/shield/blacklist", map[string]any{"phone": phone, "reason_code": "fake_order"})
		testkit.Status(t, rec, 201)
		r := testkit.JSON[shield.BlacklistReport](t, rec)
		if _, err := mod.RunAction(h.ctx, actionCall(shield.ActVerifyReport, &A, map[string]any{"report_id": r.ID})); err != nil {
			t.Fatal(err)
		}
		return r
	}
	r1 := file()
	if !blacklisted() {
		t.Fatal("setup: verified report does not count")
	}
	h.env.Clock.Advance(366 * 24 * time.Hour) // past blacklist_report_ttl_days (365); no purge has run yet
	if blacklisted() {
		t.Fatal("expired report still counts")
	}
	r2 := file()
	if r2.ID == r1.ID || r2.Status != "active" || !r2.ExpiresAt.After(h.env.Clock.Now()) {
		t.Fatalf("re-report after expiry returned %+v (first %s)", r2, r1.ID)
	}
	if !blacklisted() {
		t.Fatal("the new report does not count")
	}
	page := testkit.JSON[httpx.Page[shield.BlacklistReport]](t, h.do(t, "GET", "/v1/shield/blacklist", nil))
	st := map[uuid.UUID]string{}
	for _, r := range page.Data {
		st[r.ID] = r.Status
	}
	if st[r1.ID] != "expired" || st[r2.ID] != "active" {
		t.Fatalf("report statuses %v", st)
	}
	// an expired report can no longer be withdrawn or verified
	if rec := h.do(t, "POST", "/v1/shield/blacklist/"+r1.ID.String()+"/withdraw", nil); rec.Code != 409 {
		t.Fatalf("withdraw of an expired report: %d", rec.Code)
	}
}

// R13: date-only from/to on GET /stats and GET /assessments were UTC midnights and "to" excluded
// its own day, so a Dhaka merchant's "today" (00:00–06:00 local is the previous UTC day) lost or
// gained six hours and from=to=<day> was rejected outright (400 "from must be before to").
func TestReview2DateFiltersUseTheTenantDay(t *testing.T) {
	h := newHarness(t)
	h.env.Clock.Advance(16 * time.Hour) // 2026-11-18 20:00 UTC = 2026-11-19 02:00 in Asia/Dhaka
	o := h.newOrder(t, "+8801711000432", 150000, 12000)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)
	stats := func(q string) shield.Stats {
		rec := h.do(t, "GET", "/v1/shield/stats?"+q, nil)
		testkit.Status(t, rec, 200)
		return testkit.JSON[shield.Stats](t, rec)
	}
	if st := stats("from=2026-11-19&to=2026-11-19"); st.Assessed != 1 {
		t.Fatalf("local day 19 Nov: assessed %d (window %s – %s)", st.Assessed, st.From, st.To)
	}
	if st := stats("from=2026-11-18&to=2026-11-18"); st.Assessed != 0 {
		t.Fatalf("local day 18 Nov: assessed %d", st.Assessed)
	}
	page := testkit.JSON[httpx.Page[shield.Assessment]](t, h.do(t, "GET", "/v1/shield/assessments?from=2026-11-19&to=2026-11-19", nil))
	if len(page.Data) != 1 {
		t.Fatalf("assessments of local day 19 Nov: %d", len(page.Data))
	}
	// RFC 3339 instants are used as given (half-open [from, to))
	if st := stats("from=2026-11-18T20:00:00Z&to=2026-11-18T20:00:01Z"); st.Assessed != 1 {
		t.Fatalf("instant window: %d", st.Assessed)
	}
}

// R14: the runbook answer to a late advance payment is "reinstate (override) or refund", but
// reinstating left the payment unallocated: the courier was booked for the full total (the customer
// paid the advance twice), no dispatch SLA ran and the advance still showed as one to refund.
func TestReview2ReinstatingALatePaymentAppliesIt(t *testing.T) {
	h := newHarness(t)
	o, _ := h.advanceOrder(t, "+8801711000443", 250000, 12500) // advance 13000 (bKash payment created)
	h.advance(t, 25*time.Hour)                                 // expired → manual_review
	v := h.view(t, o.ID)
	if v.Verification.State != shield.StManualReview || v.Advances[0].Status != shield.PayExpired {
		t.Fatalf("setup: %s %s", v.Verification.State, v.Advances[0].Status)
	}
	late := *v.Advances[0].ProviderPaymentID
	if _, err := h.walletSim(t, "bkash").ExecutePayment(h.ctx, late); err != nil {
		t.Fatal(err)
	}
	rec := h.env.Do(t, "GET", "/hooks/shield/bkash/callback?paymentID="+late+"&status=success", "", nil, "Accept", "application/json")
	testkit.Status(t, rec, 200)
	if got := testkit.JSON[map[string]string](t, rec); got["status"] != "unallocated" {
		t.Fatalf("late payment: %+v", got)
	}
	rec = h.do(t, "POST", "/v1/shield/orders/"+o.ID.String()+"/override", map[string]any{"decision": "auto_approve", "reason": "paid late, reinstated"})
	testkit.Status(t, rec, 200)
	v = h.view(t, o.ID)
	if a := v.Advances[0]; a.Unallocated || a.Status != shield.PayPaid || v.Verification.AdvancePaidAt == nil {
		t.Fatalf("reinstated order: advance %+v, verification %+v", a, v.Verification)
	}
	rec = h.do(t, "POST", "/v1/shield/shipments", map[string]any{"order_id": o.ID})
	testkit.Status(t, rec, 201)
	if sh := testkit.JSON[shield.Shipment](t, rec); sh.CODAmountMinor != 250000-13000 {
		t.Fatalf("COD after a reinstated advance: %d, want %d", sh.CODAmountMinor, 250000-13000)
	}
}

// R15: a reminder job that runs late (worker backlog, kill switch released) messaged the customer
// to pay an advance whose link had already expired.
func TestReview2NoReminderAfterExpiry(t *testing.T) {
	h := newHarness(t)
	o, _ := h.advanceOrder(t, "+8801711000453", 150000, 12000)
	before := h.msgr.count()
	h.advance(t, 25*time.Hour) // reminder (6 h) and expiry (24 h) are both overdue
	if n := h.msgr.count(); n != before {
		t.Fatalf("reminder sent after expiry: %d messages (%+v)", n-before, h.msgr.sent[len(h.msgr.sent)-1])
	}
	if a := h.view(t, o.ID).Advances[0]; a.RemindedAt != nil || a.Status != shield.PayExpired {
		t.Fatalf("advance %s reminded_at=%v", a.Status, a.RemindedAt)
	}
}

// R16: masked credentials always showed the last 4 characters, so a short secret (a Pathao
// merchant password, a 6–8 character token) was mostly revealed to every shield.read holder.
func TestReview2ShortSecretsAreFullyMasked(t *testing.T) {
	h := newHarness(t)
	rec := h.do(t, "PUT", "/v1/shield/settings", map[string]any{"credentials": map[string]any{
		"pathao": map[string]any{"password": "hunter22", "client_secret": "cs-0123456789abcdef"}}})
	testkit.Status(t, rec, 200)
	body := h.do(t, "GET", "/v1/shield/settings", nil, "viewer").Body.String()
	if strings.Contains(body, "er22") || strings.Contains(body, "hunter") {
		t.Fatalf("short secret revealed: %s", body[strings.Index(body, `"credentials"`):])
	}
	if !strings.Contains(body, "cdef") { // a long secret keeps its last 4 as a recognisable hint
		t.Fatalf("long secret hint missing: %s", body[strings.Index(body, `"credentials"`):])
	}
	// the masked value sent back still keeps the stored secret
	pw := testkit.JSON[map[string]any](t, h.do(t, "GET", "/v1/shield/settings", nil))["credentials"].(map[string]any)["pathao"].(map[string]any)["password"]
	testkit.Status(t, h.do(t, "PUT", "/v1/shield/settings", map[string]any{"credentials": map[string]any{"pathao": map[string]any{"password": pw}}}), 200)
	layer, _ := h.env.Deps.Settings.Get(h.ctx, &h.env.Tenant, "shield")
	if got := layer["credentials"].(map[string]any)["pathao"].(map[string]any)["password"]; got != "hunter22" {
		t.Fatalf("masked round trip stored %v", got)
	}
}

// R18: an override to voice_confirm while the verification waited for its next attempt (retry_wait)
// restarted the attempt count but placed no call: the job of attempt n+1 already existed with the
// same unique key, so the "restart" ran only at the old retry time (same class as R1).
func TestReview2VoiceOverrideCallsNow(t *testing.T) {
	h := newHarness(t)
	const phone = "+8801711000467" // courier 6/4 → voice; callee never answers
	o := h.newOrder(t, phone, 150000, 12000)
	h.orderEvent(t, o, contracts.StatusPendingVerification, nil)
	h.settle(t)                 // call 1
	h.advance(t, 2*time.Minute) // no answer → retry_wait, attempt 2 due in 30 min
	if v := h.view(t, o.ID); v.Verification.State != shield.StRetryWait {
		t.Fatalf("setup: %s", v.Verification.State)
	}
	rec := h.do(t, "POST", "/v1/shield/orders/"+o.ID.String()+"/override", map[string]any{"decision": "voice_confirm", "reason": "customer asked us to call again"})
	testkit.Status(t, rec, 200)
	h.settle(t) // no clock change
	if n := h.callsTo(t, phone); n != 2 {
		t.Fatalf("voice override placed no call now: %d calls", n)
	}
	h.advance(t, 31*time.Minute) // the old attempt-2 job is a no-op
	v := h.view(t, o.ID)
	seen := map[int]bool{}
	for _, c := range v.Calls {
		if seen[c.Attempt] {
			t.Fatalf("attempt %d placed twice: %+v", c.Attempt, v.Calls)
		}
		seen[c.Attempt] = true
	}
}

var _ = shield.ModuleID
