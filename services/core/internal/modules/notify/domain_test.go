package notify

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
	"github.com/patihash/owletly/core/internal/platform/module"
	"github.com/patihash/owletly/core/internal/platform/telemetry"
)

func TestQuietUntil(t *testing.T) {
	dhaka := clock.Dhaka
	at := func(h, m int) time.Time { return time.Date(2026, 12, 7, h, m, 0, 0, dhaka) }
	cases := []struct {
		now        time.Time
		start, end string
		quiet      bool
		until      time.Time
	}{
		{at(23, 30), "22:00", "09:00", true, time.Date(2026, 12, 8, 9, 0, 0, 0, dhaka)},
		{at(2, 0), "22:00", "09:00", true, at(9, 0)},
		{at(9, 0), "22:00", "09:00", false, time.Time{}},
		{at(21, 59), "22:00", "09:00", false, time.Time{}},
		{at(13, 15), "13:00", "14:00", true, at(14, 0)},
		{at(14, 0), "13:00", "14:00", false, time.Time{}},
		{at(3, 0), "22:00", "22:00", false, time.Time{}},
		{at(3, 0), "bad", "09:00", false, time.Time{}},
	}
	for i, c := range cases {
		until, quiet := quietUntil(c.now.UTC(), dhaka, c.start, c.end)
		if quiet != c.quiet || (quiet && !until.Equal(c.until)) {
			t.Errorf("case %d: got %v %v, want %v %v", i, quiet, until, c.quiet, c.until)
		}
	}
}

func TestHoldForQuietAndWants(t *testing.T) {
	p := DefaultPreferences()
	if holdForQuiet(templates[TplInviteUser], ChannelEmail, p) || holdForQuiet(templates[TplPhoneCode], ChannelSMS, p) {
		t.Fatal("account messages are never held")
	}
	if !holdForQuiet(templates[TplSyncFailed], ChannelSMS, p) || holdForQuiet(templates[TplSyncFailed], ChannelEmail, p) {
		t.Fatal("SMS held, email not (by default)")
	}
	if holdForQuiet(templates[TplOversell], ChannelSMS, p) {
		t.Fatal("urgent alerts break through when the member allows it")
	}
	p.UrgentBypass = false
	if !holdForQuiet(templates[TplOversell], ChannelSMS, p) {
		t.Fatal("urgent alerts wait when the member says so")
	}
	p.QuietHours.Email = true
	if !holdForQuiet(templates[TplPastDue], ChannelEmail, p) || holdForQuiet(templates[TplPrivacyCompleted], ChannelEmail, p) {
		t.Fatal("quiet email holds alerts and billing only")
	}
	p.QuietHours.Enabled = false
	if holdForQuiet(templates[TplSyncFailed], ChannelSMS, p) {
		t.Fatal("quiet hours off")
	}

	d := DefaultPreferences()
	if !d.wants(ChannelEmail, CatAlerts) || !d.wants(ChannelEmail, CatAccount) || d.wants(ChannelSMS, CatAlerts) {
		t.Fatal("defaults: email on, SMS off")
	}
	d.Email.Alerts, d.SMS.Alerts, d.SMSPhone = false, true, "+8801711000123"
	if d.wants(ChannelEmail, CatAlerts) || d.wants(ChannelSMS, CatAlerts) {
		t.Fatal("opt-out honoured; SMS needs a verified phone")
	}
	now := time.Now()
	d.SMSPhoneVerifiedAt = &now
	if !d.wants(ChannelSMS, CatAlerts) || d.wants(ChannelSMS, CatPrivacy) || !d.wants(ChannelEmail, CatAccount) {
		t.Fatal("verified SMS alerts; account mail is mandatory")
	}
}

func TestNormPhoneLocaleMoneyHost(t *testing.T) {
	for in, want := range map[string]string{"01711000123": "+8801711000123", "+880 1711-000123": "+8801711000123",
		"০১৭১১০০০১২৩": "+8801711000123", "+61 412 345 678": "+61412345678"} {
		if got, err := normPhone(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"12345", "+0123456789", "+61abc", "", "+1"} {
		if _, err := normPhone(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if countryOfPhone("+8801711000123") != "BD" || countryOfPhone("+61412345678") != "AU" || countryOfPhone("+447700900000") != "default" {
		t.Fatal("countryOfPhone")
	}
	if localeFor("", "bn-BD") != "bn" || localeFor("en", "bn") != "en" || localeFor("", "") != "en" {
		t.Fatal("localeFor")
	}
	if formatMinor(150000, "bdt") != "BDT 1,500.00" || formatMinor(5, "AUD") != "AUD 0.05" || formatMinor(123456789, "BDT") != "BDT 1,234,567.89" {
		t.Fatalf("formatMinor %q", formatMinor(123456789, "BDT"))
	}
	if deriveHost("https://pay.owletly.com", "app", "x") != "https://app.owletly.com" ||
		deriveHost("https://pay.staging.owletly.com:8443", "ops", "x") != "https://ops.staging.owletly.com:8443" ||
		deriveHost("http://localhost:5175", "app", "http://localhost:5173") != "http://localhost:5173" {
		t.Fatal("deriveHost")
	}
	if excerpt("a  b\n c", 10) != "a b c" || excerpt(strings.Repeat("ক", 20), 5) != "কককক…" {
		t.Fatal("excerpt")
	}
	if clip("আমি", 4) != "আ" {
		t.Fatalf("clip cut a rune: %q", clip("আমি", 4))
	}
}

// sample data that satisfies every template's Required keys.
func sampleData() map[string]string {
	return map[string]string{"name": "Mina", "email": "mina@example.com", "workspace": "Dhaka Threads", "temporary_password": "Pw-123-secret",
		"code": "424242", "platform": "shopify", "kind": "orders_pull", "error_code": "timeout", "failures": "3", "display_name": "Shop",
		"number": "OWL-BD-2026-000001", "amount": "BDT 1,500.00", "title": "Hello", "body": "World", "text": "It broke",
		"feedback_id": "f1", "open": "2", "date": "2026-12-07", "status_label": "resolved", "links_paused": "2",
		"action_url": "https://app.owletly.com/apps/channels", "security_email": "security@owletly.com", "server": "smtp",
		"locked_until": "2026-12-08 14:05 UTC",
		// shield's advance refunds (BUG-0503)
		"due": "5 Dec 2026, 16:00", "order": "DT-000123",
		// automatic feedback triage (feedback_templates.go)
		"severity": "HIGH", "team": "owlKEEPER", "area": "Orders and sales", "cluster_id": "c1", "message": "Thanks, we got your report.",
		"excerpt": "It broke", "reasons": "money", "reports": "3", "workspaces": "2", "app": "console", "app_version": "v0.7.0",
		"page": "/sales/orders", "short_ref": "0000c1",
		// the autopilot's approval request (C5)
		"expires": "26 Dec 2026, 10:00",
		// the autopilot's digest and anomaly stop (C6, C7)
		"done": "4", "failed": "0", "refused": "1", "waiting": "2", "suggested": "0", "dry_run": "9", "would_act": "6", "would_approve": "3",
		"pending": "2", "stop_url": "https://api.owletly.com/public/v1/pilot/stop/x.y", "what": "31 times today, against about 4 a day"}
}

// The autopilot's digest (C6) is not urgent, so quiet hours hold it; it carries the stop link in the email and the SMS
// and the paused actions when there are some. The anomaly stop's notice (C7) is urgent.
func TestPilotDigestAndAnomalyTemplates(t *testing.T) {
	dg, an := templates[TplPilotDigest], templates[TplPilotAnomaly]
	if dg.Urgent || !an.Urgent || !contains(dg.Channels, ChannelSMS) || !contains(an.Channels, ChannelSMS) {
		t.Fatalf("digest urgent %v, anomaly urgent %v", dg.Urgent, an.Urgent)
	}
	for _, loc := range []string{"en", "bn"} {
		in := renderInput{Locale: loc, Workspace: "Dhaka Threads"}
		d := sampleData()
		plain, err := dg.render(d, in, false)
		if err != nil {
			t.Fatal(err)
		}
		d["paused"], d["paused_bn"], d["lines"] = "Confirm an order", "অর্ডার নিশ্চিত করা", "- Confirm an order, BDT 1,200.00: done"
		full, err := dg.render(d, in, false)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(plain.Text, d["stop_url"]) || !strings.Contains(plain.SMS, d["stop_url"]) || strings.Contains(plain.Text, "Confirm an order") ||
			!strings.Contains(full.Text, map[string]string{"en": "Confirm an order", "bn": "অর্ডার নিশ্চিত করা"}[loc]) {
			t.Errorf("%s digest:\n%s\n---\n%s", loc, plain.Text, full.Text)
		}
	}
}

func TestEveryTemplateRendersInBothLanguagesWithoutLeaks(t *testing.T) {
	for _, id := range TemplateIDs() {
		tp := templates[id]
		for _, loc := range []string{"en", "bn"} {
			in := renderInput{Locale: loc, Workspace: "Dhaka Threads", UnsubscribeURL: "https://api.owletly.com/public/v1/notify/unsubscribe?t=x"}
			full, err := tp.render(sampleData(), in, false)
			if err != nil {
				t.Fatalf("%s/%s: %v", id, loc, err)
			}
			stored, err := tp.render(sampleData(), in, true)
			if err != nil {
				t.Fatalf("%s/%s redacted: %v", id, loc, err)
			}
			all := strings.ToLower(full.Subject + full.Text + full.HTML + full.SMS)
			if strings.Contains(all, "patihash") || strings.Contains(all, "<no value>") {
				t.Errorf("%s/%s leaks patiHash or a missing key", id, loc)
			}
			for _, sec := range tp.Secrets {
				v := sampleData()[sec]
				if !strings.Contains(full.Text+full.SMS, v) {
					t.Errorf("%s/%s: secret %s missing from the sent copy", id, loc, sec)
				}
				if strings.Contains(stored.Subject+stored.Text+stored.HTML+stored.SMS, v) {
					t.Errorf("%s/%s: secret %s in the stored copy", id, loc, sec)
				}
			}
			// a capability link (Links) never in the stored copy, and the copy that is sent exactly the full one (BUG-1416)
			links := map[string]string{}
			for _, k := range tp.Links {
				v := sampleData()[k]
				links[k] = v
				if v == "" || !strings.Contains(full.Text+full.SMS, v) {
					t.Errorf("%s/%s: link %s missing from the sent copy", id, loc, k)
				}
				if strings.Contains(stored.Subject+stored.Text+stored.HTML+stored.SMS, v) {
					t.Errorf("%s/%s: link %s in the stored copy", id, loc, k)
				}
			}
			if len(links) > 0 {
				if sent := stored.withLinks(links); sent != full {
					t.Errorf("%s/%s: the stored copy with its links is not the full copy:\n%+v\n%+v", id, loc, sent, full)
				}
			}
			// an owner reads that they own the workspace; a member reached by id (an admin) that they are a member
			if tp.Category == CatAlerts || tp.Category == CatBilling || tp.Category == CatPrivacy {
				mem, err := tp.render(sampleData(), renderInput{Locale: loc, Workspace: "Dhaka Threads", Member: true}, false)
				if err != nil {
					t.Fatal(err)
				}
				own := map[string]string{"en": "because you own Dhaka Threads", "bn": "Dhaka Threads-এর মালিক"}[loc]
				member := map[string]string{"en": "because you are a member of Dhaka Threads", "bn": "Dhaka Threads-এর একজন সদস্য"}[loc]
				if contains(tp.Channels, ChannelEmail) && (!strings.Contains(full.Text, own) || strings.Contains(mem.Text, own) || !strings.Contains(mem.Text, member)) {
					t.Errorf("%s/%s: footer for an owner %q, for a member %q", id, loc, full.Text, mem.Text)
				}
			}
			for _, ch := range tp.Channels {
				if ch == ChannelEmail && (full.Subject == "" || !strings.Contains(full.Text, signOff) || !strings.Contains(full.HTML, "Owletly")) {
					t.Errorf("%s/%s: email incomplete", id, loc)
				}
				if ch == ChannelSMS && full.SMS == "" {
					t.Errorf("%s/%s: no SMS text", id, loc)
				}
			}
			if optOutable(tp.Category) != strings.Contains(full.HTML, "unsubscribe?t=x") && contains(tp.Channels, ChannelEmail) {
				t.Errorf("%s/%s: unsubscribe link must appear exactly for optional categories", id, loc)
			}
		}
	}
}

// BUG-0503: a refund handed to the merchant says where to make it (the provider's merchant panel, then Payments), in
// every language and on SMS, and never the "Refund to the customer" button that cannot refund it.
func TestAdvanceRefundDueManualCopy(t *testing.T) {
	tp := templates[TplAdvanceRefundDue]
	for _, loc := range []string{"en", "bn"} {
		d := sampleData()
		d["manual"] = "Nagad"
		in := renderInput{Locale: loc, Workspace: "Dhaka Threads", UnsubscribeURL: "https://api.owletly.com/public/v1/notify/unsubscribe?t=x"}
		manual, err := tp.render(d, in, false)
		if err != nil {
			t.Fatalf("%s: %v", loc, err)
		}
		plain, err := tp.render(sampleData(), in, false)
		if err != nil {
			t.Fatalf("%s: %v", loc, err)
		}
		if !strings.Contains(manual.Text, "Nagad") || !strings.Contains(manual.SMS, "Nagad") || strings.Contains(manual.Text, "Refund to the customer") ||
			strings.Contains(manual.Text+manual.SMS, "<no value>") || !strings.Contains(plain.Text, "Refund to the customer") || strings.Contains(plain.SMS, "Nagad") {
			t.Fatalf("%s: manual %q / %q; plain %q", loc, manual.Text, manual.SMS, plain.Text)
		}
	}
}

// BUG-1002: a refund handed to the merchant after Owletly asked a provider with a refund API (bKash) and lost the
// answer may already be made. Its copy says so and to look in the panel before refunding, in every language, on the
// subject and on SMS — never "Refund the full amount in your bKash merchant panel" outright, which refunds twice.
func TestAdvanceRefundDueAnswerLostCopy(t *testing.T) {
	tp := templates[TplAdvanceRefundDue]
	want := map[string][]string{
		"en": {"may already have refunded the customer", "Look for the refund in your bKash merchant panel before you refund anything",
			"If it is there, confirm it under Payments", "If it is not, refund the full amount there by 5 Dec 2026, 16:00"},
		"bn": {"হয়তো গ্রাহককে টাকা ফেরত দিয়ে ফেলেছে", "কিছু ফেরত দেওয়ার আগে আপনার bKash মার্চেন্ট প্যানেলে ফেরতটি খুঁজে দেখুন",
			"সেখানে থাকলে Payments-এর Refunds-এ", "না থাকলে সেখান থেকে পুরো টাকা ফেরত দিন, 5 Dec 2026, 16:00-এর মধ্যে"},
	}
	sms := map[string]string{"en": "Check your bKash panel before refunding", "bn": "ফেরত দেওয়ার আগে আপনার bKash প্যানেল দেখুন"}
	subject := map[string]string{"en": "Check a refund of BDT 1,500.00", "bn": "ফেরত হয়েছে কি না দেখুন"}
	for _, loc := range []string{"en", "bn"} {
		in := renderInput{Locale: loc, Workspace: "Dhaka Threads", UnsubscribeURL: "https://api.owletly.com/public/v1/notify/unsubscribe?t=x"}
		d := sampleData()
		d["manual"], d["lost"] = "bKash", "1"
		lost, err := tp.render(d, in, false)
		if err != nil {
			t.Fatalf("%s: %v", loc, err)
		}
		for _, w := range want[loc] {
			if !strings.Contains(lost.Text, w) {
				t.Errorf("%s: body lacks %q: %q", loc, w, lost.Text)
			}
		}
		if !strings.Contains(lost.SMS, sms[loc]) || !strings.Contains(lost.Subject, subject[loc]) {
			t.Errorf("%s: SMS %q / subject %q", loc, lost.SMS, lost.Subject)
		}
		nagad := map[string]string{"en": "Refund the full amount in your bKash merchant panel", "bn": "আপনার bKash মার্চেন্ট প্যানেল থেকে পুরো টাকা ফেরত দিন"}
		if strings.Contains(lost.Text, nagad[loc]) || strings.Contains(lost.Text, "Refund to the customer") || strings.Contains(lost.Text+lost.SMS, "<no value>") {
			t.Errorf("%s: an answer-lost refund told to refund outright: %q", loc, lost.Text)
		}
		// a provider without a refund API (Nagad) keeps "refund it in the panel"
		delete(d, "lost")
		d["manual"] = "Nagad"
		manual, err := tp.render(d, in, false)
		if err != nil {
			t.Fatalf("%s: %v", loc, err)
		}
		if strings.Contains(manual.Text, want[loc][0]) || strings.Contains(manual.Subject, subject[loc]) || strings.Contains(manual.SMS, sms[loc]) {
			t.Errorf("%s: a Nagad refund read as answer-lost: %q", loc, manual.Text)
		}
	}
}

// BUG-1002: shield's refund_due names the provider's refund mode; an event without it (before 2026-12-19) is read as
// answer-lost unless its provider has no refund API (Nagad).
func TestAdvanceRefundAnswerLost(t *testing.T) {
	for _, c := range []struct {
		mode, provider string
		want           bool
	}{
		{"api", "bkash", true}, {"api", "sslcommerz", true}, {"manual", "nagad", false}, {"manual", "bkash", false},
		{"", "bkash", true}, {"", "sslcommerz", true}, {"", "Nagad", false}, {"", "", true},
	} {
		if got := (advanceRefundPayload{RefundMode: c.mode, Provider: c.provider}).answerLost(); got != c.want {
			t.Errorf("mode %q provider %q: lost %v, want %v", c.mode, c.provider, got, c.want)
		}
	}
}

func contains(xs []string, v string) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

func TestTemplateEscapesDataAndRejectsUnsafeLinks(t *testing.T) {
	d := sampleData()
	d["title"], d["body"], d["action_url"] = `<script>alert(1)</script>`, "a\n\nb <img src=x onerror=1>", "javascript:alert(1)"
	r, err := templates[TplGeneric].render(d, renderInput{Locale: "en"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(r.HTML, "<script>") || strings.Contains(r.HTML, "<img") || strings.Contains(r.HTML, "javascript:") {
		t.Fatalf("unescaped HTML: %s", r.HTML)
	}
	if strings.Contains(r.Text, "javascript:") {
		t.Fatal("unsafe action URL in the text part")
	}
	delete(d, "title")
	if _, err := templates[TplGeneric].render(d, renderInput{Locale: "en"}, false); err == nil {
		t.Fatal("missing required data accepted")
	}
}

func TestSettingsDefaultsMatchSchema(t *testing.T) {
	sch, err := jsonschemax.Compile("notify-settings", settingsSpec().Schema)
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(settingsSpec().Defaults); err != nil {
		t.Fatalf("defaults do not satisfy the schema: %v", err)
	}
	var s Settings
	if err := decodeDefaults(&s); err != nil || s.Email.FromAddress != "no-reply@owletly.com" || s.MaxAttempts != 8 || len(s.SMSRoutes["BD"]) != 3 {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestSniffImage(t *testing.T) {
	if sniffImage([]byte("\x89PNG\r\n\x1a\nrest")) != "image/png" || sniffImage([]byte("\xff\xd8\xff\xe0")) != "image/jpeg" ||
		sniffImage([]byte("RIFF\x00\x00\x00\x00WEBPVP8 ")) != "image/webp" || sniffImage([]byte("<svg>")) != "" || sniffImage(nil) != "" {
		t.Fatal("sniffImage")
	}
}

func testService(t *testing.T, clk clock.Clock) *service {
	t.Helper()
	c := config.Default()
	c.Env, c.PublicAPIURL = config.EnvTest, "https://api.owletly.test"
	d := &module.Deps{Config: c, Clock: clk, Metrics: telemetry.New()}
	return newService(d, &transports{})
}

func TestUnsubscribeTokens(t *testing.T) {
	clk := clock.NewFixed(time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC))
	s := testService(t, clk)
	tid, uid := uuid.New(), uuid.New()
	link := s.unsubscribeURL(tid, uid, CatAlerts, ChannelEmail)
	if !strings.HasPrefix(link, "https://api.owletly.test/public/v1/notify/unsubscribe?t=") {
		t.Fatalf("link %s", link)
	}
	tok := strings.SplitN(link, "?t=", 2)[1]
	u, err := s.parseUnsubscribe(tok)
	if err != nil || u.TenantID != tid || u.UserID != uid || u.Category != CatAlerts || u.Channel != ChannelEmail {
		t.Fatalf("%+v %v", u, err)
	}
	// tampering with the payload or the signature fails
	if _, err := s.parseUnsubscribe("x" + tok); err == nil {
		t.Fatal("tampered payload accepted")
	}
	// a different character in the signature's last full symbol (writing "AA" over the end left about one token in a
	// thousand unchanged: a flaky test)
	sig := []byte(tok)
	if sig[len(sig)-2] == 'A' {
		sig[len(sig)-2] = 'B'
	} else {
		sig[len(sig)-2] = 'A'
	}
	if _, err := s.parseUnsubscribe(string(sig)); err == nil {
		t.Fatal("tampered signature accepted")
	}
	// another server's secret
	c2 := testService(t, clk)
	c2.linkKeys = [][]byte{[]byte("other")}
	if _, err := c2.parseUnsubscribe(tok); err == nil {
		t.Fatal("token of another key accepted")
	}
	clk.Advance(181 * 24 * time.Hour)
	if _, err := s.parseUnsubscribe(tok); err == nil {
		t.Fatal("expired token accepted")
	}
	// account mail is not opt-out-able
	l2 := s.unsubscribeURL(tid, uid, CatAccount, ChannelEmail)
	clk.Set(time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC))
	if _, err := s.parseUnsubscribe(strings.SplitN(l2, "?t=", 2)[1]); err == nil {
		t.Fatal("account category accepted")
	}
}

// BUG-1001: an unsubscribe link mailed before OWLETLY_LINK_SECRET was rotated keeps working while the old secret is
// listed in OWLETLY_LINK_SECRET_PREVIOUS; new links are signed with the new secret, and a link of a secret that is
// no longer listed is refused like a forged one.
func TestUnsubscribeLinkSurvivesRotation(t *testing.T) {
	clk := clock.NewFixed(time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC))
	withSecrets := func(current string, previous ...string) *service {
		c := config.Default()
		c.Env, c.PublicAPIURL = config.EnvTest, "https://api.owletly.test"
		c.LinkSecret, c.LinkSecretPrevious = current, previous
		return newService(&module.Deps{Config: c, Clock: clk, Metrics: telemetry.New()}, &transports{})
	}
	const a, b = "old-link-secret-before-the-rotation-0000", "new-link-secret-after-the-rotation-00000"
	tid, uid := uuid.New(), uuid.New()
	tokenOf := func(s *service) string {
		return strings.SplitN(s.unsubscribeURL(tid, uid, CatAlerts, ChannelEmail), "?t=", 2)[1]
	}
	old := tokenOf(withSecrets(a))
	rotated := withSecrets(b, a, b, "") // the current secret and empty entries are not keys twice
	if len(rotated.linkKeys) != 2 {
		t.Fatalf("keys = %d, want 2", len(rotated.linkKeys))
	}
	if u, err := rotated.parseUnsubscribe(old); err != nil || u.TenantID != tid || u.UserID != uid {
		t.Fatalf("an old link after the rotation: %+v %v", u, err)
	}
	cur := tokenOf(rotated)
	if _, err := withSecrets(b).parseUnsubscribe(cur); err != nil {
		t.Fatalf("new links must be signed with the new secret: %v", err)
	}
	if _, err := withSecrets(a).parseUnsubscribe(cur); err == nil {
		t.Fatal("a new link verified with the old secret alone")
	}
	if _, err := withSecrets(b).parseUnsubscribe(old); err == nil {
		t.Fatal("the old secret dropped: its link must be refused")
	}
}

type fakeResolver struct {
	mx   []*net.MX
	txt  map[string][]string
	host map[string][]string
	ptr  map[string][]string
}

func (f fakeResolver) LookupMX(context.Context, string) ([]*net.MX, error) { return f.mx, nil }
func (f fakeResolver) LookupTXT(_ context.Context, n string) ([]string, error) {
	if v, ok := f.txt[n]; ok {
		return v, nil
	}
	return nil, errors.New("nxdomain")
}
func (f fakeResolver) LookupHost(_ context.Context, h string) ([]string, error) {
	return f.host[h], nil
}
func (f fakeResolver) LookupAddr(_ context.Context, a string) ([]string, error) { return f.ptr[a], nil }

func TestMailDNSCheck(t *testing.T) {
	r := fakeResolver{mx: []*net.MX{{Host: "mail.owletly.com.", Pref: 10}},
		txt: map[string][]string{"owletly.com": {"google-site-verification=x", "v=spf1 mx -all"},
			"owl1._domainkey.owletly.com": {"v=DKIM1; k=rsa; p=MIIB"}, "_dmarc.owletly.com": {"v=DMARC1; p=none"},
			"_mta-sts.owletly.com": {"v=STSv1; id=20261207"}, "_smtp._tls.owletly.com": {"v=TLSRPTv1; rua=mailto:tls@owletly.com"}},
		host: map[string][]string{"mail.owletly.com": {"203.0.113.7"}}, ptr: map[string][]string{"203.0.113.7": {"mail.owletly.com."}}}
	out := mailDNSCheck(context.Background(), r, "owletly.com", "owl1")
	if out["ok"] != true {
		t.Fatalf("all present: %+v", out)
	}
	r.ptr = map[string][]string{"203.0.113.7": {"vps-123.provider.net."}}
	delete(r.txt, "_dmarc.owletly.com")
	out = mailDNSCheck(context.Background(), r, "owletly.com", "owl1")
	bad := map[string]bool{}
	for _, c := range out["checks"].([]DNSCheck) {
		if !c.OK {
			bad[c.Record] = true
		}
	}
	if out["ok"] != false || !bad["PTR"] || !bad["DMARC"] || len(bad) != 2 {
		t.Fatalf("want PTR and DMARC failing: %v", bad)
	}
}

// The feedback digest sends at its hour or a later run within the catch-up hours (the hourly job drifts past the exact
// hour), never before it and never wrapped past midnight into the next Dhaka date.
func TestFeedbackDigestWindow(t *testing.T) {
	for _, c := range []struct {
		hour, at int
		want     bool
	}{
		{10, 10, true}, {11, 10, true}, {12, 10, true}, {13, 10, false}, {9, 10, false},
		{23, 23, true}, {0, 23, false}, {1, 23, false}, {22, 23, false},
	} {
		if got := inDigestWindow(c.hour, c.at); got != c.want {
			t.Errorf("hour %d, digest at %d: %v, want %v", c.hour, c.at, got, c.want)
		}
	}
}
