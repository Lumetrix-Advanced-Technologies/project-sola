package notify

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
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
	"github.com/patihash/owletly/core/internal/platform/jobs"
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

// --- suppressions, bounces, receipts, unsubscribe ------------------------------------------------------------------

func TestBouncesComplaintsAndStopReplies(t *testing.T) {
	h := newHarness(t)
	s := h.m.svc
	n := notifier{s}
	_, _ = n.Notify(h.ctx, uuid.Nil, contracts.Notice{Template: TplGeneric, Audience: contracts.NoticeEmail, Email: "Ghost@Example.com",
		Data: map[string]string{"title": "T", "body": "B"}})
	h.env.RunJobs(t, JobDeliver)
	first := h.messages()[0]
	if err := s.applyBounce(h.ctx, messaging.BounceReport{Kind: messaging.BounceHard, Recipient: "ghost@example.com", Status: "5.1.1",
		Diagnostic: "user unknown", MessageRef: first.ID.String()}); err != nil {
		t.Fatal(err)
	}
	_, _ = n.Notify(h.ctx, uuid.Nil, contracts.Notice{Template: TplGeneric, Audience: contracts.NoticeEmail, Email: "ghost@example.com",
		Data: map[string]string{"title": "T2", "body": "B"}, DedupeKey: "second"})
	ms := h.messages()
	if ms[0].Status != StatusBounced || ms[1].Status != StatusSuppressed || ms[1].StatusReason != "hard_bounce" {
		t.Fatalf("bounce %+v", ms)
	}
	// the suppression list holds no address in clear
	var hints []string
	_ = h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		rows, _ := tx.Query(h.ctx, `SELECT address_hint || address_hash FROM notify.suppressions`)
		defer rows.Close()
		for rows.Next() {
			var x string
			_ = rows.Scan(&x)
			hints = append(hints, x)
		}
		return nil
	})
	if len(hints) != 1 || strings.Contains(hints[0], "ghost@") {
		t.Fatalf("suppressions %v", hints)
	}
	// a STOP reply through the simulator's signed hook suppresses the number; START lifts it
	post := func(body []byte, sig string) int {
		return h.env.Do(t, "POST", "/hooks/notify/sms/simulator", "", body, "X-Owletly-Signature", sig).Code
	}
	stop, _ := json.Marshal(messaging.SimulatorReceipt{From: "+8801711000555", Text: "stop"})
	if code := post(stop, "sha256=00"); code != 401 {
		t.Fatalf("forged hook %d", code)
	}
	if code := post(stop, s.tr.smsSim.Sign(stop)); code != 204 {
		t.Fatalf("stop hook %d", code)
	}
	if _, sup, _ := suppressedFor(h, ChannelSMS, "+8801711000555"); !sup {
		t.Fatal("STOP not applied")
	}
	start, _ := json.Marshal(messaging.SimulatorReceipt{From: "01711000555", Text: "START"})
	if code := post(start, s.tr.smsSim.Sign(start)); code != 204 {
		t.Fatalf("start hook %d", code)
	}
	if _, sup, _ := suppressedFor(h, ChannelSMS, "+8801711000555"); sup {
		t.Fatal("START not applied")
	}
	// a delivery receipt for a sent SMS
	_, _, _ = s.sendNow(h.ctx, outgoing{Channel: ChannelSMS, Template: TplTest, Recipient: "+8801711000556", Data: map[string]string{"server": "sim"}}, time.Second)
	var smsMsg Message
	for _, m := range h.messages() {
		if m.Channel == ChannelSMS {
			smsMsg = m
		}
	}
	if smsMsg.Status != StatusSimulated {
		t.Fatalf("simulated sms %+v", smsMsg)
	}
	delivered, _ := json.Marshal(messaging.SimulatorReceipt{ProviderRef: smsMsg.ProviderRef, Status: messaging.SMSDelivered})
	failed, _ := json.Marshal(messaging.SimulatorReceipt{ProviderRef: smsMsg.ProviderRef, Status: messaging.SMSFailed, Error: "absent subscriber"})
	for _, b := range [][]byte{delivered, failed} {
		if code := post(b, s.tr.smsSim.Sign(b)); code != 204 {
			t.Fatalf("receipt %d", code)
		}
	}
	for _, m := range h.messages() {
		if m.ID == smsMsg.ID && m.Status != StatusDelivered {
			t.Fatalf("a late failure must not overwrite delivered: %+v", m)
		}
	}
	if rec := h.env.Do(t, "POST", "/hooks/notify/sms/twilio", "", "x=1"); rec.Code != 404 {
		t.Fatalf("unconfigured provider hook %d", rec.Code)
	}
}

func suppressedFor(h *harness, channel, addr string) (string, bool, error) {
	var reason string
	var sup bool
	err := h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		var err error
		reason, sup, err = h.m.svc.st.suppressed(h.ctx, tx, channel, addressHash(h.m.svc.pepper, channel, normAddr(channel, addr)), h.env.Clock.Now())
		return err
	})
	return reason, sup, err
}

func TestUnsubscribeLinkTurnsCategoryOff(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	uid := h.owner(tid, "unsub@example.com")
	link := h.m.svc.unsubscribeURL(tid, uid, CatBilling, ChannelEmail)
	u, _ := url.Parse(link)
	path := u.Path + "?" + u.RawQuery
	rec := h.env.Do(t, "GET", path, "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "<form method=\"post\"") || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("page %d %s", rec.Code, rec.Body)
	}
	v, _ := h.m.svc.preferencesView(h.ctx, tid, uid)
	if !v.Email.Billing {
		t.Fatal("GET must not change anything")
	}
	if rec := h.env.Do(t, "POST", path, "", "List-Unsubscribe=One-Click", "Content-Type", "application/x-www-form-urlencoded"); rec.Code != 200 {
		t.Fatalf("one-click %d %s", rec.Code, rec.Body)
	}
	v, _ = h.m.svc.preferencesView(h.ctx, tid, uid)
	if v.Email.Billing || !v.Email.Alerts {
		t.Fatalf("prefs %+v", v.Email)
	}
	if rec := h.env.Do(t, "POST", path+"x", "", nil); rec.Code != 400 {
		t.Fatalf("tampered %d", rec.Code)
	}
	h.publish(tid, "billing.subscription.past_due", map[string]any{"subscription_id": uuid.New(), "currency": "BDT", "amount_minor": 1000})
	for _, m := range h.messages() {
		if m.Template == TplPastDue {
			t.Fatalf("opted out of billing email: %+v", m)
		}
	}
}

// --- feedback ----------------------------------------------------------------------------------------------------

var png = append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 64)...)

func TestFeedbackSubmitScreenshotForwardTriage(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	uid := uuid.New()
	tok := h.env.TokenFor(t, tid, uid, "sales")
	chat := &fakeChat{}
	h.m.svc.tr.chat = append(h.m.svc.tr.chat, chat)
	rec := h.env.Do(t, "POST", "/v1/notify/feedback", tok, map[string]any{"text": "The order page freezes after <b>save</b>", "severity": "high",
		"app": "console", "app_version": "v0.7.0", "page_url": "https://app.owletly.com/orders/123"})
	if rec.Code != 201 {
		t.Fatalf("submit %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	shot := "/v1/notify/feedback/" + created.ID.String() + "/screenshot"
	if rec := h.env.Do(t, "PUT", shot, tok, []byte("<svg onload=alert(1)>")); rec.Code != 400 {
		t.Fatalf("svg accepted %d", rec.Code)
	}
	if rec := h.env.Do(t, "PUT", shot, h.env.TokenFor(t, tid, uuid.New(), "owner"), png); rec.Code != 404 {
		t.Fatalf("someone else's report %d", rec.Code)
	}
	if rec := h.env.Do(t, "PUT", shot, tok, png); rec.Code != 204 {
		t.Fatalf("screenshot %d %s", rec.Code, rec.Body)
	}
	if rec := h.env.Do(t, "PUT", shot, tok, png); rec.Code != 409 {
		t.Fatalf("second screenshot %d", rec.Code)
	}
	if rec := h.env.Do(t, "GET", shot, tok, nil); rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("get screenshot %d %v", rec.Code, rec.Header())
	}
	if rec := h.env.Do(t, "GET", "/v1/notify/feedback", tok, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "freezes") ||
		strings.Contains(rec.Body.String(), "user_agent\":\"Go") {
		t.Fatalf("my feedback %d %s", rec.Code, rec.Body)
	}
	// API keys cannot send feedback; validation
	if rec := h.env.Do(t, "POST", "/v1/notify/feedback", tok, map[string]any{"text": "", "app": "console"}); rec.Code != 400 {
		t.Fatalf("empty text %d", rec.Code)
	}
	// forwarding: one team email + the chat (after the automatic triage, which queues it)
	h.env.RunJobs(t, JobTriageFeedback)
	h.env.RunJobs(t, JobForwardFeedback)
	h.env.RunJobs(t, JobDeliver)
	var fwd *Message
	for _, m := range h.messages() {
		m := m
		if m.Template == TplFeedbackForward {
			fwd = &m
		}
	}
	if fwd == nil || fwd.Recipient != "support@owletly.com" || fwd.TenantID != nil || !strings.Contains(fwd.BodyText, "freezes") ||
		!strings.Contains(fwd.BodyHTML, "&lt;b&gt;save&lt;/b&gt;") {
		t.Fatalf("forward %+v", fwd)
	}
	if len(chat.posts) != 1 || !strings.Contains(chat.posts[0], "high") {
		t.Fatalf("chat %v", chat.posts)
	}
	h.env.RunJobs(t, JobForwardFeedback)
	if len(chat.posts) != 1 {
		t.Fatal("forwarded twice")
	}
	// ops: list, triage (BUG ref), notify the author
	d := desk{h.m.svc}
	p, err := d.ListFeedback(h.ctx, contracts.FeedbackQuery{Status: []string{"triaged"}})
	if err != nil || len(p.Data) != 1 || !p.Data[0].HasScreenshot {
		t.Fatalf("ops list %+v %v", p, err)
	}
	_ = h.env.DB.InPlatformTx(h.ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `UPDATE notify.feedback SET user_email='tester@example.com', user_name='Tester'`)
		return err
	})
	bad := "BUG-1"
	if _, err := d.TriageFeedback(h.ctx, created.ID, contracts.FeedbackTriage{BugRef: &bad}); err == nil {
		t.Fatal("bad bug ref accepted")
	}
	st, ref := "resolved", "BUG-0612"
	res, err := h.env.Deps.Platform.Registry.Invoke(h.ctx, module.ActionCall{Key: ActionFeedbackTriage, Actor: audit.System("ops-test"),
		Input: json.RawMessage(`{"feedback_id":"` + created.ID.String() + `","status":"` + st + `","bug_ref":"` + ref + `","note":"Fixed in v0.7.1","notify_submitter":true}`)}, nil)
	if err != nil {
		t.Fatalf("triage action %v", err)
	}
	if b, _ := json.Marshal(res); !strings.Contains(string(b), "BUG-0612") {
		t.Fatalf("triage result %s", b)
	}
	var upd *Message
	for _, m := range h.messages() {
		m := m
		if m.Template == TplFeedbackResolved {
			upd = &m
		}
	}
	if upd == nil || upd.Recipient != "tester@example.com" || !strings.Contains(upd.BodyText, "Fixed in v0.7.1") {
		t.Fatalf("author update %+v", upd)
	}
	list, err := h.env.Deps.Platform.Registry.Invoke(h.ctx, module.ActionCall{Key: ActionFeedbackList, Actor: audit.System("ops-test"), Input: json.RawMessage(`{}`)}, nil)
	if b, _ := json.Marshal(list); err != nil || !strings.Contains(string(b), "resolved") {
		t.Fatalf("list action %s %v", b, err)
	}
	if sh, err := d.FeedbackScreenshot(h.ctx, created.ID); err != nil || sh.ContentType != "image/png" {
		t.Fatalf("ops screenshot %v", err)
	}
	// the daily digest goes out once, at the configured hour (10:00 Dhaka = the test epoch)
	h.env.Do(t, "POST", "/v1/notify/feedback", tok, map[string]any{"text": "second", "app": "console"})
	for i := 0; i < 2; i++ {
		if err := h.m.svc.runDigest(h.ctx, jobs.Job{}); err != nil {
			t.Fatal(err)
		}
	}
	digests := 0
	for _, m := range h.messages() {
		if m.Template == TplFeedbackDigest {
			digests++
		}
	}
	if digests != 1 {
		t.Fatalf("digests %d", digests)
	}
}

// TestFeedbackAndMessagesAreIsolatedByRLS: workspace B never sees workspace A's reports, screenshots or delivery log;
// platform rows (no workspace) are invisible to every workspace transaction.
func TestFeedbackAndMessagesAreIsolatedByRLS(t *testing.T) {
	h := newHarness(t)
	a, b := h.env.Tenant, testkit.NewTenant(t, h.env.DB)
	ua := uuid.New()
	tokA := h.env.TokenFor(t, a, ua, "owner")
	rec := h.env.Do(t, "POST", "/v1/notify/feedback", tokA, map[string]any{"text": "secret plans", "app": "console"})
	var created struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	h.env.Do(t, "PUT", "/v1/notify/feedback/"+created.ID.String()+"/screenshot", tokA, png)
	h.owner(a, "a-owner@example.com")
	h.publish(a, contracts.EventConnectOversell, contracts.OversellEvent{AlertID: uuid.New(), ProductID: uuid.New()})
	h.env.RunJobs(t)

	tokB := h.env.TokenFor(t, b, ua, "owner") // even the same person id in another workspace
	if rec := h.env.Do(t, "GET", "/v1/notify/feedback", tokB, nil); strings.Contains(rec.Body.String(), "secret plans") {
		t.Fatal("feedback leaked across workspaces")
	}
	if rec := h.env.Do(t, "GET", "/v1/notify/feedback/"+created.ID.String()+"/screenshot", tokB, nil); rec.Code != 404 {
		t.Fatalf("screenshot across workspaces %d", rec.Code)
	}
	if rec := h.env.Do(t, "GET", "/v1/notify/messages", tokB, nil); rec.Code != 200 || strings.Contains(rec.Body.String(), "a-owner@") {
		t.Fatalf("delivery log leaked %d %s", rec.Code, rec.Body)
	}
	if rec := h.env.Do(t, "GET", "/v1/notify/messages", tokA, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "a-owner@") {
		t.Fatalf("own delivery log %d %s", rec.Code, rec.Body)
	}
	// in A's own transaction, the platform rows (the team's copy of the report) stay invisible
	var visible, platformRows int
	_ = h.env.DB.InTenantReadTx(h.ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FILTER (WHERE tenant_id IS NULL), count(*) FROM notify.messages`).Scan(&platformRows, &visible)
	})
	var all int
	_ = h.env.DB.InPlatformReadTx(h.ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(h.ctx, `SELECT count(*) FROM notify.messages WHERE tenant_id IS NULL`).Scan(&all)
	})
	if platformRows != 0 || all == 0 || visible == 0 {
		t.Fatalf("RLS: tenant sees %d platform rows (platform has %d), %d own", platformRows, all, visible)
	}
	// a workspace transaction cannot write a platform row
	err := h.env.DB.InTenantTx(h.ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(h.ctx, `INSERT INTO notify.suppressions (id, channel, address_hash, address_hint, reason, created_at)
			VALUES ($1,'email','h','x','manual',now())`, uuid.New())
		return err
	})
	if err == nil {
		t.Fatal("a workspace transaction wrote the platform suppression list")
	}
}

func TestAuthorization(t *testing.T) {
	h := newHarness(t)
	tid := h.env.Tenant
	if rec := h.env.Do(t, "GET", "/v1/notify/messages", h.env.Token(t, "viewer"), nil); rec.Code != 403 {
		t.Fatalf("viewer reads the delivery log: %d", rec.Code)
	}
	if rec := h.env.Do(t, "GET", "/v1/notify/messages", h.env.Token(t, "admin"), nil); rec.Code != 200 {
		t.Fatalf("admin %d", rec.Code)
	}
	if rec := h.env.Do(t, "GET", "/v1/notify/preferences", h.env.PlatformAdminToken(t), nil); rec.Code != 403 {
		t.Fatalf("operator without workspace %d", rec.Code)
	}
	// an operator (no workspace) may send feedback from ops; it is a platform row
	if rec := h.env.Do(t, "POST", "/v1/notify/feedback", h.env.PlatformAdminToken(t), map[string]any{"text": "ops bug", "app": "ops"}); rec.Code != 201 {
		t.Fatalf("operator feedback %d %s", rec.Code, rec.Body)
	}
	if rec := h.env.Do(t, "GET", "/v1/notify/preferences", "", nil); rec.Code != 401 {
		t.Fatalf("anonymous %d", rec.Code)
	}
	if rec := h.env.Do(t, "PUT", "/v1/notify/preferences", h.env.TokenFor(t, tid, uuid.New(), "viewer"),
		map[string]any{"quiet_hours": map[string]any{"start": "25:00", "end": "07:00"}}); rec.Code != 400 {
		t.Fatalf("bad quiet hours %d", rec.Code)
	}
	if rec := h.env.Do(t, "PUT", "/v1/notify/preferences", h.env.TokenFor(t, tid, uuid.New(), "viewer"),
		map[string]any{"quiet_hours": map[string]any{"start": "21:00", "end": "07:00"}, "locale": "bn"}); rec.Code != 200 {
		t.Fatalf("every member manages their own preferences %d %s", rec.Code, rec.Body)
	}
	// the feedback switch
	_ = h.env.Deps.Flags.Set(h.ctx, nil, FlagFeedback, false, "test")
	if rec := h.env.Do(t, "POST", "/v1/notify/feedback", h.env.Token(t, "owner"), map[string]any{"text": "x", "app": "console"}); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("feedback off %d", rec.Code)
	}
}

func TestPurgeAlphaLiveGatesAndRetention(t *testing.T) {
	h := newHarness(t)
	n := notifier{h.m.svc}
	_, _ = n.Notify(h.ctx, uuid.Nil, contracts.Notice{Template: TplGeneric, Audience: contracts.NoticeEmail, Email: "op@example.com",
		Data: map[string]string{"title": "T", "body": "B"}})
	_, _ = h.m.svc.suppressAddr(h.ctx, ChannelEmail, "x@example.com", "manual", "", nil)
	h.env.RunJobs(t, JobDeliver)
	counts, err := h.m.PurgeAlpha(h.ctx, true)
	if err != nil || counts["platform_messages"] != 1 || counts["suppressions"] != 1 {
		t.Fatalf("dry run %v %v", counts, err)
	}
	if _, err := h.m.PurgeAlpha(h.ctx, false); err != nil || len(h.messages()) != 0 {
		t.Fatalf("purge %v", err)
	}
	gates := h.m.LiveGates(h.ctx)
	if len(gates) != 3 || !gates[0].OK || !gates[0].Blocking || gates[1].OK {
		t.Fatalf("gates %+v", gates)
	}
	h.m.svc.tr.cfg.Android.URL = "http://sms-gateway:8085"
	if g := h.m.LiveGates(h.ctx)[0]; g.OK {
		t.Fatal("android gateway must block going live")
	}
	// retention: delivery records older than messages_days go
	_, _ = n.Notify(h.ctx, uuid.Nil, contracts.Notice{Template: TplGeneric, Audience: contracts.NoticeEmail, Email: "op2@example.com",
		Data: map[string]string{"title": "T", "body": "B"}})
	h.env.RunJobs(t, JobDeliver)
	h.env.Clock.Advance(181 * 24 * time.Hour)
	res, err := h.m.svc.maintain(h.ctx, 0, false)
	if err != nil || res.Messages != 1 || len(h.messages()) != 0 {
		t.Fatalf("retention %+v %v", res, err)
	}
}
