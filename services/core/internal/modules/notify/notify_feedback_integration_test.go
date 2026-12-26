package notify

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/contracts"
	"github.com/patihash/owletly/core/internal/integrations/messaging"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/jobs"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/testkit"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// --- suppressions, bounces, receipts, unsubscribe ------------------------------------------------------------------

func TestBouncesComplaintsAndStopReplies(t *testing.T) {
	h := newHarness(t)
	s := h.m.svc
	n := notifier{s}
	_, _ = n.Notify(h.ctx, uuid.Nil, contracts.Notice{Template: TplGeneric, Audience: contracts.NoticeEmail, Email: "Ghost@Example.com",
		Data: map[string]string{"title": "T", "body": "B"}})
	h.env.RunJobs(t, JobDeliver)
	first := h.messages()[0]
	must.NoErr(t, s.applyBounce(h.ctx, messaging.BounceReport{Kind: messaging.BounceHard, Recipient: "ghost@example.com", Status: "5.1.1",
		Diagnostic: "user unknown", MessageRef: first.ID.String()}))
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
		must.NoErr(t, h.m.svc.runDigest(h.ctx, jobs.Job{}))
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
