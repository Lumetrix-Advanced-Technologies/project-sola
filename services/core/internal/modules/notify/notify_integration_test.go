package notify

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/modules/identity"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/countrypack"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/ports"
	"github.com/patihash/owletly/core/internal/platform/testkit"
)

// --- fakes -----------------------------------------------------------------------------------------------------

// fakeMailer is a "real" mail server (Real() true) that records what it accepted.
type fakeMailer struct {
	mu   sync.Mutex
	sent []messaging.Email
	fail error
}

func (f *fakeMailer) Name() string { return "smtp" }
func (f *fakeMailer) Real() bool   { return true }
func (f *fakeMailer) Send(_ context.Context, e messaging.Email) (messaging.SendResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return messaging.SendResult{}, f.fail
	}
	if _, _, err := messaging.BuildMIME(e); err != nil {
		return messaging.SendResult{}, err
	}
	f.sent = append(f.sent, e)
	return messaging.SendResult{Transport: "smtp", MessageID: e.MessageID}, nil
}

func (f *fakeMailer) all() []messaging.Email {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]messaging.Email(nil), f.sent...)
}

// fakeWorkspace stands in for identity's contracts.Workspace.
type fakeWorkspace struct {
	mu     sync.Mutex
	owners map[uuid.UUID][]contracts.WorkspaceUser
}

func (w *fakeWorkspace) Profile(_ context.Context, tid uuid.UUID) (contracts.WorkspaceProfile, error) {
	return contracts.WorkspaceProfile{TenantID: tid, Name: "Dhaka Threads", Slug: "dhaka-threads", Country: "BD", Currency: "BDT",
		Timezone: "Asia/Dhaka", Locale: "en", Plan: "alpha", Status: "active", Pack: countrypack.ForTenant("BD", "BDT")}, nil
}

func (w *fakeWorkspace) Owners(_ context.Context, tid uuid.UUID) ([]contracts.WorkspaceUser, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]contracts.WorkspaceUser(nil), w.owners[tid]...), nil
}

type fakeChat struct {
	mu    sync.Mutex
	posts []string
}

func (c *fakeChat) Name() string { return "telegram" }
func (c *fakeChat) Post(_ context.Context, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.posts = append(c.posts, text)
	return nil
}

type harness struct {
	t   *testing.T
	ctx context.Context
	env *testkit.Env
	m   *Module
	ws  *fakeWorkspace
}

func newHarness(t *testing.T, extra ...module.Module) *harness {
	t.Helper()
	m := NewWithConfig(messaging.Config{}).(*Module)
	env := testkit.New(t, append(extra, m)...)
	h := &harness{t: t, ctx: context.Background(), env: env, m: m, ws: &fakeWorkspace{owners: map[uuid.UUID][]contracts.WorkspaceUser{}}}
	if !ports.Has[contracts.Workspace](env.Deps.Ports) {
		ports.ProvideAs[contracts.Workspace](env.Deps.Ports, "test", h.ws)
	}
	return h
}

func (h *harness) owner(tid uuid.UUID, email string) uuid.UUID {
	id := uuid.New()
	h.ws.mu.Lock()
	h.ws.owners[tid] = append(h.ws.owners[tid], contracts.WorkspaceUser{ID: id, Name: "Owner " + email[:3], Email: email})
	h.ws.mu.Unlock()
	return id
}

func (h *harness) publish(tid uuid.UUID, typ string, data any) events.Event {
	h.t.Helper()
	ev := events.MustNew(tid, typ, "s", data)
	if err := h.env.DB.InTenantTx(h.ctx, tid, func(tx pgx.Tx) error { return h.env.Deps.Bus.PublishTx(h.ctx, tx, ev) }); err != nil {
		h.t.Fatal(err)
	}
	h.env.Drain(h.t)
	return ev
}

// messages returns every message (platform read), oldest first.
func (h *harness) messages() []Message {
	h.t.Helper()
	var out []Message
	err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(h.ctx, `SELECT `+msgCols+` FROM notify.messages ORDER BY created_at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			m, err := scanMessage(rows)
			if err != nil {
				return err
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func (h *harness) setSettings(mut func(map[string]any)) {
	h.t.Helper()
	cur, err := h.env.Deps.Settings.Get(h.ctx, nil, ModuleID)
	if err != nil {
		h.t.Fatal(err)
	}
	if cur == nil {
		cur = map[string]any{}
	}
	mut(cur)
	if _, err := h.env.Deps.Settings.Set(h.ctx, nil, ModuleID, cur, "test"); err != nil {
		h.t.Fatal(err)
	}
}

func byStatus(ms []Message, channel, status string) int {
	n := 0
	for _, m := range ms {
		if m.Channel == channel && m.Status == status {
			n++
		}
	}
	return n
}

// --- invitations ------------------------------------------------------------------------------------------------

// TestInvitationEmailedThroughIdentity: identity's operator creation sends the one-time password by email when a
// real mail server is configured; the password is in the email, never in notify's stored copy, never in identity's
// answer. When the server refuses, identity falls back to showing it once (A-27 option 1).
func TestInvitationEmailedThroughIdentity(t *testing.T) {
	h := newHarness(t, identity.New())
	mailer := &fakeMailer{}
	h.m.svc.tr.mailer = mailer
	invoke := func(email string) map[string]any {
		res, err := h.env.Deps.Platform.Registry.Invoke(h.ctx, module.ActionCall{Key: identity.ActionCreatePlatformAdmin,
			Input: json.RawMessage(`{"email":"` + email + `","name":"Rafi"}`), Confirm: true, Actor: audit.System("test")}, nil)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(res)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return out
	}
	out := invoke("rafi@lumetrix.example")
	if out["invitation_sent"] != true || out["temporary_password"] != nil {
		t.Fatalf("identity answer %v", out)
	}
	sent := mailer.all()
	if len(sent) != 1 || sent[0].To.Address != "rafi@lumetrix.example" || !strings.Contains(sent[0].Text, "One-time password: ") {
		t.Fatalf("emails %+v", sent)
	}
	pw := strings.TrimSpace(strings.SplitN(strings.SplitN(sent[0].Text, "One-time password: ", 2)[1], "\n", 2)[0])
	// MAIL FROM is the From mailbox itself (no-reply@): the mail server's sender-spoof protection lets core's login send
	// only as no-reply@, and an address extension (VERP bounces+<id>@) is refused under it; a bounce finds its message
	// by the original Message-ID instead (2026-12-07)
	if len(pw) < 12 || sent[0].EnvelopeFrom != "" || !strings.HasSuffix(sent[0].MessageID, "@owletly.com") {
		t.Fatalf("password %q envelope %q id %q", pw, sent[0].EnvelopeFrom, sent[0].MessageID)
	}
	ms := h.messages()
	if len(ms) != 1 || ms[0].Status != StatusSent || ms[0].TenantID != nil || strings.Contains(ms[0].BodyText+ms[0].BodyHTML, pw) ||
		!strings.Contains(ms[0].BodyText, "••••••") {
		t.Fatalf("stored message must be redacted: %+v", ms)
	}
	// the mail server refuses: the operator sees the password instead
	mailer.fail = errors.New("connection refused")
	out = invoke("second@lumetrix.example")
	if out["invitation_sent"] != false || out["temporary_password"] == nil || out["temporary_password"] == "" {
		t.Fatalf("fallback answer %v", out)
	}
	if ms := h.messages(); byStatus(ms, ChannelEmail, StatusFailed) != 1 {
		t.Fatalf("the failed attempt is recorded: %+v", ms)
	}
}

// TestInvitationWithoutMailServerKeepsShowingPasswords: with the simulator (dev, test, a server without SMTP) and
// with the setting off, invitations are not "sent": identity keeps today's behaviour.
func TestInvitationWithoutMailServerKeepsShowingPasswords(t *testing.T) {
	h := newHarness(t)
	inv := invitations{h.m.svc}
	res, err := inv.SendInvitation(h.ctx, h.env.Tenant, contracts.Invitation{Kind: contracts.InvitationWorkspaceUser,
		Email: "tester@example.com", Name: "T", WorkspaceName: "Dhaka Threads", TemporaryPassword: "x-secret-x"})
	if err != nil || res.Sent {
		t.Fatalf("simulator must not count as sent: %+v %v", res, err)
	}
	h.m.svc.tr.mailer = &fakeMailer{}
	h.setSettings(func(m map[string]any) { m["deliver_invitations"] = false })
	if res, _ := inv.SendInvitation(h.ctx, h.env.Tenant, contracts.Invitation{Kind: contracts.InvitationWorkspaceUser,
		Email: "tester@example.com", WorkspaceName: "W", TemporaryPassword: "x"}); res.Sent {
		t.Fatal("deliver_invitations=false must not send")
	}
	h.setSettings(func(m map[string]any) { m["deliver_invitations"] = true })
	res, err = inv.SendInvitation(h.ctx, h.env.Tenant, contracts.Invitation{Kind: contracts.InvitationTwoStepReset, Email: "op@example.com", Name: "Op"})
	if err != nil || !res.Sent {
		t.Fatalf("two-step reset notice: %+v %v", res, err)
	}
}

// --- alerts from events -----------------------------------------------------------------------------------------

func TestConnectAlertsReachOwnersOnceWithPreferences(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	a := h.owner(tid, "aa@example.com")
	h.owner(tid, "bb@example.com")
	alert := uuid.New()
	ev := h.publish(tid, contracts.EventConnectOversell, contracts.OversellEvent{AlertID: alert, ProductID: uuid.New(), LinksPaused: 2, Detail: "Order #12 had no stock."})
	if n := h.env.RunJobs(t, JobDeliver); n != 2 {
		t.Fatalf("delivery jobs run %d", n)
	}
	ms := h.messages()
	if len(ms) != 2 || byStatus(ms, ChannelEmail, StatusSimulated) != 2 {
		t.Fatalf("messages %+v", ms)
	}
	if !strings.Contains(ms[0].Subject, "Dhaka Threads") || !strings.Contains(ms[0].BodyText, "2 channel(s)") ||
		!strings.Contains(ms[0].BodyText, "/apps/channels") || !strings.Contains(ms[0].BodyHTML, "unsubscribe?t=") {
		t.Fatalf("content %q / %q", ms[0].Subject, ms[0].BodyText)
	}
	// a redelivered event sends nothing new
	if err := h.m.svc.onConnectAlert(h.ctx, ev); err != nil {
		t.Fatal(err)
	}
	if len(h.messages()) != 2 {
		t.Fatal("duplicate alert")
	}
	// owner A turns alert emails off: the next alert reaches B only
	if rec := h.env.Do(t, "PUT", "/v1/notify/preferences", h.env.TokenFor(t, tid, a, "owner"), map[string]any{"email": map[string]any{"alerts": false}}); rec.Code != 200 {
		t.Fatalf("put prefs %d %s", rec.Code, rec.Body)
	}
	h.publish(tid, contracts.EventConnectOversell, contracts.OversellEvent{AlertID: uuid.New(), ProductID: uuid.New(), LinksPaused: 1})
	ms = h.messages()
	if len(ms) != 3 || ms[2].Recipient != "bb@example.com" {
		t.Fatalf("after opt-out %+v", ms)
	}
	// sync failures alert once at the threshold (3), then once a day per connection
	conn := uuid.New()
	for i := 1; i <= 5; i++ {
		h.publish(tid, contracts.EventConnectSyncFailed, contracts.SyncFailedEvent{ConnectionID: conn, Platform: "shopify", Kind: "orders_pull", ErrorCode: "timeout", Failures: i})
	}
	// A opted out of alert emails: only B receives the one sync alert of the day
	if got := len(h.messages()) - 3; got != 1 {
		t.Fatalf("sync alerts %d", got)
	}
	// billing: an open BDT invoice is announced; a Stripe-mirrored one is not
	docEN, docBN := "https://api.example.test/public/v1/billing/document/tok?lang=en", "https://api.example.test/public/v1/billing/document/tok?lang=bn"
	h.publish(tid, "billing.invoice.issued", map[string]any{"invoice_id": uuid.New(), "number": "OWL-BD-2026-000007", "rail": "bkash",
		"status": "open", "currency": "BDT", "amount_minor": 150000, "due_at": time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC),
		"document_url": docEN, "document_urls": map[string]string{"bn": docBN, "en": docEN}})
	h.publish(tid, "billing.invoice.issued", map[string]any{"invoice_id": uuid.New(), "number": "OWL-INT-2026-000001", "rail": "stripe", "status": "open", "currency": "USD", "amount_minor": 900})
	var inv []Message
	for _, m := range h.messages() {
		if m.Template == TplInvoiceIssued {
			inv = append(inv, m)
		}
	}
	if len(inv) != 2 || !strings.Contains(inv[0].Subject, "BDT 1,500.00") || !strings.Contains(inv[0].BodyText, "/billing") {
		t.Fatalf("invoice mails %+v", inv)
	}
	// E13: the Mushak-6.3 PDF links of a Bangladesh invoice are in the invoice e-mail itself, both languages, HTML-safe
	for _, m := range inv {
		if !strings.Contains(m.BodyText, "Mushak-6.3") || !strings.Contains(m.BodyText, docEN) || !strings.Contains(m.BodyText, docBN) ||
			!strings.Contains(m.BodyHTML, "document/tok?lang=bn") {
			t.Fatalf("document links missing from the invoice mail %q", m.BodyText)
		}
	}
}

// TestShieldRefundAlertsOncePerDeadline (BUG-0503): shield's refund clock reaches the owners. A refund Owletly makes
// itself says nothing; one to make by hand is told once per advance and deadline (redeliveries and repeated
// refund_due events add nothing), again when the automatic refund was refused, again for each payments refund that
// failed later or waits for the merchant (manual: the provider's merchant panel), and an overdue refund once, urgently.
func TestShieldRefundAlertsOncePerDeadline(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	h.owner(tid, "aa@example.com")
	adv, order := uuid.New(), uuid.New()
	due := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	ev := map[string]any{"advance_fee_id": adv, "order_id": order, "order_number": "DT-000042", "amount_minor": 12000, "currency": "BDT",
		"due_at": due, "reason": "order cancelled: out of stock", "automatic": true, "rail": "payments", "provider": "bkash"}
	of := func(tpl string) []Message {
		var out []Message
		for _, m := range h.messages() {
			if m.Template == tpl {
				out = append(out, m)
			}
		}
		return out
	}
	h.publish(tid, evAdvanceRefundDue, ev)
	if n := len(h.messages()); n != 0 {
		t.Fatalf("automatic refund told the owner: %d", n)
	}
	ev["automatic"] = false
	h.publish(tid, evAdvanceRefundDue, ev)
	h.publish(tid, evAdvanceRefundDue, ev) // published again (a redelivered cancellation)
	ms := of(TplAdvanceRefundDue)
	if len(ms) != 1 || !strings.Contains(ms[0].Subject, "BDT 120.00") || !strings.Contains(ms[0].Subject, "5 Dec 2026, 16:00") ||
		!strings.Contains(ms[0].BodyText, "DT-000042") || !strings.Contains(ms[0].BodyText, "out of stock") ||
		!strings.Contains(ms[0].BodyText, "/shield/orders/"+order.String()) {
		t.Fatalf("refund due %+v", ms)
	}
	ev["failure_code"] = "refund_window_closed"
	h.publish(tid, evAdvanceRefundDue, ev)
	h.publish(tid, evAdvanceRefundDue, ev)
	if ms = of(TplAdvanceRefundDue); len(ms) != 2 || !strings.Contains(ms[1].BodyText, "could not refund") || !strings.Contains(ms[1].BodyText, "refund window closed") {
		t.Fatalf("refused refund %+v", ms)
	}
	// a refund payments answered as pending and that failed later (shield's refund check names the payments refund):
	// news even after an earlier refusal, once per payments refund
	ev["failure_code"], ev["payment_refund_id"] = "refund_failed", uuid.NewString()
	h.publish(tid, evAdvanceRefundDue, ev)
	h.publish(tid, evAdvanceRefundDue, ev)
	if ms = of(TplAdvanceRefundDue); len(ms) != 3 || !strings.Contains(ms[2].BodyText, "could not refund") || !strings.Contains(ms[2].BodyText, "(refund failed)") {
		t.Fatalf("refund failed after pending %+v", ms)
	}
	// a refund handed to the merchant by a provider without a refund API (Nagad): refunded in the provider's merchant
	// panel, then confirmed under Payments — not "Owletly could not refund … choose Refund to the customer"
	ev["failure_code"], ev["payment_refund_id"], ev["provider"], ev["refund_mode"] = "refund_manual_required", uuid.NewString(), "nagad", "manual"
	h.publish(tid, evAdvanceRefundDue, ev)
	h.publish(tid, evAdvanceRefundDue, ev)
	if ms = of(TplAdvanceRefundDue); len(ms) != 4 || !strings.Contains(ms[3].BodyText, "Refund the full amount in your Nagad merchant panel by 5 Dec 2026, 16:00") ||
		!strings.Contains(ms[3].BodyText, "confirm it under Payments") || strings.Contains(ms[3].BodyText, "could not refund") ||
		strings.Contains(ms[3].BodyText, "Refund to the customer") || !strings.Contains(ms[3].BodyText, "DT-000042") {
		t.Fatalf("manual refund %+v", ms)
	}
	// BUG-1002: one handed over by a provider WITH a refund API, whose answer (bKash) or reference (SSLCommerz) was
	// lost: the provider may have made it, so the owners look in the panel first and are never told to refund outright
	// (a second refund). An event without refund_mode (before 2026-12-19) reads the same unless its provider is Nagad
	for i, c := range []struct{ provider, mode, label string }{{"bkash", "api", "bKash"}, {"sslcommerz", "", "SSLCommerz"}} {
		ev["payment_refund_id"], ev["provider"], ev["refund_mode"] = uuid.NewString(), c.provider, c.mode
		h.publish(tid, evAdvanceRefundDue, ev)
		h.publish(tid, evAdvanceRefundDue, ev)
		ms = of(TplAdvanceRefundDue)
		if len(ms) != 5+i {
			t.Fatalf("%s: answer-lost refunds told %d times", c.provider, len(ms))
		}
		m := ms[4+i]
		if !strings.HasPrefix(m.Subject, "Check a refund of BDT 120.00") || !strings.Contains(m.BodyText, c.label+" may already have refunded the customer") ||
			!strings.Contains(m.BodyText, "Look for the refund in your "+c.label+" merchant panel before you refund anything") ||
			!strings.Contains(m.BodyText, "If it is not, refund the full amount there by 5 Dec 2026, 16:00") ||
			strings.Contains(m.BodyText, "Refund the full amount in your") || strings.Contains(m.BodyText, "Refund to the customer") ||
			!strings.Contains(m.BodyText, "DT-000042") {
			t.Fatalf("%s: answer-lost refund %q / %q", c.provider, m.Subject, m.BodyText)
		}
	}
	delete(ev, "payment_refund_id")
	delete(ev, "provider")
	delete(ev, "refund_mode")
	delete(ev, "automatic")
	delete(ev, "failure_code")
	h.publish(tid, evAdvanceRefundOverdue, ev)
	h.publish(tid, evAdvanceRefundOverdue, ev)
	od := of(TplAdvanceRefundOverdue)
	if len(od) != 1 || !strings.HasPrefix(od[0].Subject, "Overdue") || !templates[TplAdvanceRefundOverdue].Urgent {
		t.Fatalf("overdue %+v", od)
	}
	// a new deadline (a late payment applied, then owed back again) is a new alert; nothing without one
	ev["due_at"] = due.Add(72 * time.Hour)
	h.publish(tid, evAdvanceRefundOverdue, ev)
	delete(ev, "due_at")
	h.publish(tid, evAdvanceRefundOverdue, ev)
	if n := len(of(TplAdvanceRefundOverdue)); n != 2 {
		t.Fatalf("overdue alerts %d", n)
	}
}

func TestQuietHoursPhoneVerificationAndUrgentAlerts(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	uid := h.owner(tid, "own@example.com")
	tok := h.env.TokenFor(t, tid, uid, "owner")
	// SMS toggles need a verified number
	if rec := h.env.Do(t, "PUT", "/v1/notify/preferences", tok, map[string]any{"sms": map[string]any{"alerts": true}}); rec.Code != 409 {
		t.Fatalf("unverified sms: %d %s", rec.Code, rec.Body)
	}
	rec := h.env.Do(t, "POST", "/v1/notify/preferences/phone", tok, map[string]any{"phone": "01711000123"})
	if rec.Code != 202 || !strings.Contains(rec.Body.String(), `"simulated":true`) || strings.Contains(rec.Body.String(), "01711000123") {
		t.Fatalf("start phone %d %s", rec.Code, rec.Body)
	}
	sms := h.m.svc.tr.smsSim.Sent()
	if len(sms) != 1 || sms[0].To != "+8801711000123" {
		t.Fatalf("code sms %+v", sms)
	}
	code := strings.TrimSuffix(strings.SplitN(strings.TrimPrefix(sms[0].Text, "Owletly code: "), ".", 2)[0], ".")
	for _, m := range h.messages() {
		if strings.Contains(m.BodyText, code) {
			t.Fatal("the code is stored")
		}
	}
	if rec := h.env.Do(t, "POST", "/v1/notify/preferences/phone/verify", tok, map[string]any{"code": "000000"}); rec.Code != 400 {
		t.Fatalf("wrong code %d", rec.Code)
	}
	if rec := h.env.Do(t, "POST", "/v1/notify/preferences/phone/verify", tok, map[string]any{"code": code}); rec.Code != 200 {
		t.Fatalf("verify %d %s", rec.Code, rec.Body)
	}
	if rec := h.env.Do(t, "PUT", "/v1/notify/preferences", tok, map[string]any{"sms": map[string]any{"alerts": true}}); rec.Code != 200 {
		t.Fatalf("sms on %d %s", rec.Code, rec.Body)
	}
	// 23:30 Dhaka: a sync failure SMS waits until 09:00, its email goes now; an oversell SMS breaks through
	h.env.Clock.Set(time.Date(2026, 11, 18, 17, 30, 0, 0, time.UTC))
	h.publish(tid, contracts.EventConnectSyncFailed, contracts.SyncFailedEvent{ConnectionID: uuid.New(), Platform: "daraz", Kind: "inventory_push", ErrorCode: "x", Failures: 3})
	h.publish(tid, contracts.EventConnectOversell, contracts.OversellEvent{AlertID: uuid.New(), ProductID: uuid.New(), LinksPaused: 1})
	h.env.RunJobs(t, JobDeliver)
	var held, urgent *Message
	for _, m := range h.messages() {
		m := m
		if m.Channel == ChannelSMS && m.Template == TplSyncFailed {
			held = &m
		}
		if m.Channel == ChannelSMS && m.Template == TplOversell {
			urgent = &m
		}
	}
	want := time.Date(2026, 11, 19, 3, 0, 0, 0, time.UTC) // 09:00 Dhaka
	if held == nil || held.Status != StatusQueued || held.NotBefore == nil || !held.NotBefore.Equal(want) || held.Attempts != 0 {
		t.Fatalf("held sms %+v", held)
	}
	if urgent == nil || urgent.Status != StatusSimulated {
		t.Fatalf("urgent sms %+v", urgent)
	}
	h.env.Clock.Set(want.Add(time.Minute))
	h.env.RunJobs(t, JobDeliver)
	for _, m := range h.messages() {
		if m.ID == held.ID && m.Status != StatusSimulated {
			t.Fatalf("after quiet hours %+v", m)
		}
	}
	// the code request is rate limited (3 per hour; one was used above, a day ago)
	tok = h.env.TokenFor(t, tid, uid, "owner")
	for i := 0; i < 3; i++ {
		h.env.Do(t, "POST", "/v1/notify/preferences/phone", tok, map[string]any{"phone": "01711000124"})
	}
	if rec := h.env.Do(t, "POST", "/v1/notify/preferences/phone", tok, map[string]any{"phone": "01711000124"}); rec.Code != 429 {
		t.Fatalf("code rate limit %d", rec.Code)
	}
}

// --- retries, limits, kill switches --------------------------------------------------------------------------------

func TestRetriesThenFailurePublishesEvent(t *testing.T) {
	h := newHarness(t)
	n := notifier{h.m.svc}
	if _, err := n.Notify(h.ctx, uuid.Nil, contracts.Notice{Template: TplGeneric, Audience: contracts.NoticeEmail, Email: "x@tempfail.test",
		Data: map[string]string{"title": "T", "body": "B"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Notify(h.ctx, uuid.Nil, contracts.Notice{Template: TplGeneric, Audience: contracts.NoticeEmail, Email: "y@bounce.test",
		Data: map[string]string{"title": "T", "body": "B"}}); err != nil {
		t.Fatal(err)
	}
	h.env.RunJobs(t, JobDeliver)
	ms := h.messages()
	var temp, perm Message
	for _, m := range ms {
		if m.Recipient == "x@tempfail.test" {
			temp = m
		} else {
			perm = m
		}
	}
	if perm.Status != StatusFailed || temp.Status != StatusQueued || temp.Attempts != 1 || !strings.Contains(temp.StatusReason, "try again") {
		t.Fatalf("after one run: temp %+v perm %+v", temp, perm)
	}
	for i := 0; i < 10; i++ {
		h.env.Clock.Advance(2 * time.Hour)
		h.env.RunJobs(t, JobDeliver)
	}
	for _, m := range h.messages() {
		if m.Recipient == "x@tempfail.test" && (m.Status != StatusFailed || m.Attempts != 8) {
			t.Fatalf("after retries %+v", m)
		}
	}
	var failed int
	_ = h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM platform.outbox WHERE type=$1`, EventMessageFailed).Scan(&failed)
	})
	if failed != 2 {
		t.Fatalf("notify.message.failed events %d", failed)
	}
	// an operator retries recent failures: never account messages
	res, err := h.m.svc.retryFailed(h.ctx, 48*time.Hour, "", true)
	if err != nil || res["would_requeue"] != 2 {
		t.Fatalf("retry dry run %v %v", res, err)
	}
}

// A failed message with a capability link is never re-sent by the operator retry: the link was dropped when it
// failed, so the copy would carry its placeholder (F2 review of BUG-1416).
func TestRetryFailedSkipsMessagesWithLinks(t *testing.T) {
	h := newHarness(t)
	n := notifier{h.m.svc}
	if _, err := n.Notify(h.ctx, h.env.Tenant, contracts.Notice{Template: TplGeneric, Audience: contracts.NoticeEmail, Email: "g@bounce.test",
		Data: map[string]string{"title": "T", "body": "B"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Notify(h.ctx, h.env.Tenant, contracts.Notice{Template: TplPilotApproval, Audience: contracts.NoticeEmail, Email: "p@bounce.test",
		Data: map[string]string{"workspace": "Dhaka Threads", "title": "Confirm an order", "amount": "BDT 1,200.00", "expires": "26 Dec 2026, 10:00",
			"action_url": "https://api.example.test/public/v1/pilot/decide/tok"}}); err != nil {
		t.Fatal(err)
	}
	h.env.RunJobs(t, JobDeliver)
	for _, m := range h.messages() {
		if m.Status != StatusFailed || m.links != nil {
			t.Fatalf("after the bounce %+v (links %v)", m, m.links)
		}
	}
	if lt := linkTemplates(); !slices.Contains(lt, TplPilotApproval) || !slices.Contains(lt, TplPilotDigest) || slices.Contains(lt, TplGeneric) {
		t.Fatalf("link templates %v", lt)
	}
	res, err := h.m.svc.retryFailed(h.ctx, 48*time.Hour, "", false)
	if err != nil || res["requeued"] != 1 {
		t.Fatalf("retry %v %v", res, err)
	}
	for _, m := range h.messages() {
		if want := map[string]string{TplGeneric: StatusQueued, TplPilotApproval: StatusFailed}[m.Template]; m.Status != want {
			t.Fatalf("%s after the retry: %s, want %s", m.Template, m.Status, want)
		}
	}
	h.m.svc.tr.mailSim.Reset()
	h.env.Clock.Advance(time.Minute)
	h.env.RunJobs(t, JobDeliver)
	if sent := h.m.svc.tr.mailSim.To("p@bounce.test"); len(sent) != 0 {
		t.Fatalf("a pilot approval re-sent: %s", sent[0].Text)
	}
}

func TestRateLimitAndChannelPauseDoNotBurnAttempts(t *testing.T) {
	h := newHarness(t)
	h.setSettings(func(m map[string]any) {
		m["limits"] = map[string]any{"email_per_recipient_per_hour": 1}
	})
	n := notifier{h.m.svc}
	for i := 0; i < 2; i++ {
		if _, err := n.Notify(h.ctx, uuid.Nil, contracts.Notice{Template: TplGeneric, Audience: contracts.NoticeEmail, Email: "same@example.com",
			Data: map[string]string{"title": "T", "body": "B"}, DedupeKey: "k" + string(rune('0'+i))}); err != nil {
			t.Fatal(err)
		}
	}
	h.env.RunJobs(t, JobDeliver)
	ms := h.messages()
	if byStatus(ms, ChannelEmail, StatusSimulated) != 1 || ms[1].Status != StatusQueued || ms[1].StatusReason != "rate_limited" || ms[1].Attempts != 0 || ms[1].NotBefore == nil {
		t.Fatalf("rate limited %+v", ms)
	}
	h.env.Clock.Advance(time.Hour + time.Minute)
	h.env.RunJobs(t, JobDeliver)
	if byStatus(h.messages(), ChannelEmail, StatusSimulated) != 2 {
		t.Fatal("deferred message not sent after the window")
	}
	// the email kill switch holds new messages without spending attempts, and releases them
	if err := h.env.Deps.Flags.Set(h.ctx, nil, FlagEmail, false, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Notify(h.ctx, uuid.Nil, contracts.Notice{Template: TplGeneric, Audience: contracts.NoticeEmail, Email: "other@example.com",
		Data: map[string]string{"title": "T", "body": "B"}}); err != nil {
		t.Fatal(err)
	}
	ms = h.messages()
	if last := ms[len(ms)-1]; last.Status != StatusSkipped || last.StatusReason != "channel_off" {
		t.Fatalf("created while off: %+v", last)
	}
	if err := h.env.Deps.Flags.Set(h.ctx, nil, FlagEmail, true, "test"); err != nil {
		t.Fatal(err)
	}
	// a message queued before the switch went off waits for it
	if _, err := n.Notify(h.ctx, uuid.Nil, contracts.Notice{Template: TplGeneric, Audience: contracts.NoticeEmail, Email: "third@example.com",
		Data: map[string]string{"title": "T", "body": "B"}}); err != nil {
		t.Fatal(err)
	}
	_ = h.env.Deps.Flags.Set(h.ctx, nil, FlagEmail, false, "test")
	h.env.RunJobs(t, JobDeliver)
	ms = h.messages()
	if last := ms[len(ms)-1]; last.Status != StatusQueued || last.StatusReason != "channel_paused" || last.Attempts != 0 {
		t.Fatalf("paused %+v", last)
	}
	_ = h.env.Deps.Flags.Set(h.ctx, nil, FlagEmail, true, "test")
	h.env.Clock.Advance(pausedDelay + time.Second)
	h.env.RunJobs(t, JobDeliver)
	ms = h.messages()
	if last := ms[len(ms)-1]; last.Status != StatusSimulated {
		t.Fatalf("released %+v", last)
	}
	// the module kill switch refuses new work
	if _, err := h.env.Deps.Platform.Tenancy.Kill(h.ctx, ModuleID, nil, "test", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Notify(h.ctx, uuid.Nil, contracts.Notice{Template: TplGeneric, Audience: contracts.NoticeEmail, Email: "k@example.com",
		Data: map[string]string{"title": "T", "body": "B"}}); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("killed module accepted work: %v", err)
	}
}
