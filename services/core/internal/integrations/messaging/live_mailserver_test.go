package messaging

import (
	"context"
	"net/mail"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
)

// TestLiveMailServer runs against a real docker-mailserver started by deploy/mail/test/live.sh (skipped otherwise):
// SMTP submission with STARTTLS and a login, DKIM signing by the server, the server's sender-spoof protection (core's
// no-reply@ login may send only as no-reply@: another address and a VERP extension are refused, 2026-12-07), bounces
// returned to no-reply@ and tied to their message by the original Message-ID, the POP3S bounce reader, and a 5xx
// refusal mapped to a PermanentError.
func TestLiveMailServer(t *testing.T) {
	smtpURL, popURL := os.Getenv("OWLETLY_TEST_LIVE_SMTP_URL"), os.Getenv("OWLETLY_TEST_LIVE_POP3_URL")
	if smtpURL == "" || popURL == "" {
		t.Skip("set by deploy/mail/test/live.sh")
	}
	domain := os.Getenv("OWLETLY_TEST_LIVE_DOMAIN")
	sc, err := ParseServerURL(smtpURL, "smtp")
	must.NoErr(t, err)
	sc.Password = os.Getenv("OWLETLY_TEST_LIVE_SMTP_PASSWORD")
	pc, err := ParseServerURL(popURL, "pop3")
	must.NoErr(t, err)
	pc.Password = os.Getenv("OWLETLY_TEST_LIVE_POP3_PASSWORD")
	m, err := NewSMTPMailer(sc, 30*time.Second)
	must.NoErr(t, err)
	ref := uuid.NewString()
	// sent to no-reply@ itself (the mailbox the bounce reader drains), with MAIL FROM no-reply@ (EnvelopeFrom empty)
	e := Email{From: mail.Address{Name: "Owletly", Address: "no-reply@" + domain}, To: mail.Address{Address: "no-reply@" + domain},
		Subject: "আপনার Owletly পরীক্ষা " + ref[:8], Text: "Hello from the live test",
		HTML: "<p>Hello</p>", MessageID: ref + "@" + domain, Headers: map[string]string{"Auto-Submitted": "auto-generated"}}
	_, err = m.Send(context.Background(), e)
	must.NoErr(t, err, "submission")
	// sender-spoof protection: the no-reply@ login can send neither as another mailbox nor with a VERP extension
	for _, forged := range []string{"security@" + domain, "no-reply+" + ref + "@" + domain} {
		f := e
		f.EnvelopeFrom = forged
		if _, err := m.Send(context.Background(), f); err == nil || !IsPermanent(err) {
			t.Fatalf("MAIL FROM %s as no-reply@ was not refused: %v", forged, err)
		}
	}
	// a mailbox that does not exist: the server accepts the submission, then returns a delivery status notification
	// to the envelope sender (no-reply@), which the bounce reader parses into a hard bounce tied to the message by
	// its original Message-ID
	ref2 := uuid.NewString()
	bad := e
	bad.To.Address = "nobody-" + ref2[:8] + "@" + domain
	bad.MessageID = ref2 + "@" + domain
	if _, err := m.Send(context.Background(), bad); err != nil && !IsPermanent(err) {
		t.Fatalf("unknown mailbox: %v", err)
	}
	r, err := NewBounceReader(pc, time.Minute)
	must.NoErr(t, err)
	var got string
	var dsn []BounceReport
	deadline := time.Now().Add(90 * time.Second)
	for (got == "" || dsn == nil) && time.Now().Before(deadline) {
		_, err := r.Drain(context.Background(), 50, func(raw []byte) error {
			if reps, err := ParseBounce(raw); err == nil {
				dsn = reps
				return nil
			}
			if strings.Contains(string(raw), ref) {
				got = string(raw)
			}
			return nil
		})
		must.NoErr(t, err, "pop3")
		if got == "" || dsn == nil {
			time.Sleep(2 * time.Second)
		}
	}
	if got == "" {
		t.Fatal("the message never reached the no-reply@ mailbox")
	}
	if len(dsn) != 1 || dsn[0].Kind != BounceHard || dsn[0].MessageRef != ref2 || !strings.HasPrefix(dsn[0].Recipient, "nobody-") {
		t.Fatalf("bounce report %+v", dsn)
	}
	msg, err := mail.ReadMessage(strings.NewReader(got))
	must.NoErr(t, err)
	sig := msg.Header.Get("Dkim-Signature")
	if !strings.Contains(sig, "d="+domain) || !strings.Contains(sig, "s=owl1") {
		t.Fatalf("not DKIM-signed by the server: %q\n%s", sig, got[:min(len(got), 1500)])
	}
	if msg.Header.Get("Message-Id") != "<"+ref+"@"+domain+">" {
		t.Fatalf("message id %q", msg.Header.Get("Message-Id"))
	}
	t.Logf("delivered, DKIM %s", sig[:min(len(sig), 80)])
}
