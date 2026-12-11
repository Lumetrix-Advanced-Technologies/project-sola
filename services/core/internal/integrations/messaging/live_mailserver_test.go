package messaging

import (
	"context"
	"net/mail"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestLiveMailServer runs against a real docker-mailserver started by deploy/mail/test/live.sh (skipped otherwise):
// SMTP submission with STARTTLS and a login, DKIM signing by the server, VERP delivery of bounces+<id>@ into the
// bounces mailbox, the POP3S bounce reader, and a 5xx refusal mapped to a PermanentError.
func TestLiveMailServer(t *testing.T) {
	smtpURL, popURL := os.Getenv("OWLETLY_TEST_LIVE_SMTP_URL"), os.Getenv("OWLETLY_TEST_LIVE_POP3_URL")
	if smtpURL == "" || popURL == "" {
		t.Skip("set by deploy/mail/test/live.sh")
	}
	domain := os.Getenv("OWLETLY_TEST_LIVE_DOMAIN")
	sc, err := ParseServerURL(smtpURL, "smtp")
	if err != nil {
		t.Fatal(err)
	}
	sc.Password = os.Getenv("OWLETLY_TEST_LIVE_SMTP_PASSWORD")
	pc, err := ParseServerURL(popURL, "pop3")
	if err != nil {
		t.Fatal(err)
	}
	pc.Password = os.Getenv("OWLETLY_TEST_LIVE_POP3_PASSWORD")
	m, err := NewSMTPMailer(sc, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ref := uuid.NewString()
	e := Email{From: mail.Address{Name: "Owletly", Address: "no-reply@" + domain}, To: mail.Address{Address: "bounces+" + ref + "@" + domain},
		EnvelopeFrom: "bounces+" + ref + "@" + domain, Subject: "আপনার Owletly পরীক্ষা " + ref[:8], Text: "Hello from the live test",
		HTML: "<p>Hello</p>", MessageID: ref + "@" + domain, Headers: map[string]string{"Auto-Submitted": "auto-generated"}}
	if _, err := m.Send(context.Background(), e); err != nil {
		t.Fatalf("submission: %v", err)
	}
	// a mailbox that does not exist: the server accepts the submission, then returns a delivery status notification
	// to the VERP envelope sender, which the bounce reader parses into a hard bounce tied to the message
	ref2 := uuid.NewString()
	bad := e
	bad.To.Address = "nobody-" + ref2[:8] + "@" + domain
	bad.EnvelopeFrom, bad.MessageID = "bounces+"+ref2+"@"+domain, ref2+"@"+domain
	if _, err := m.Send(context.Background(), bad); err != nil && !IsPermanent(err) {
		t.Fatalf("unknown mailbox: %v", err)
	}
	r, err := NewBounceReader(pc, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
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
		if err != nil {
			t.Fatalf("pop3: %v", err)
		}
		if got == "" || dsn == nil {
			time.Sleep(2 * time.Second)
		}
	}
	if got == "" {
		t.Fatal("the message never reached the bounces mailbox (VERP delivery)")
	}
	if len(dsn) != 1 || dsn[0].Kind != BounceHard || dsn[0].MessageRef != ref2 || !strings.HasPrefix(dsn[0].Recipient, "nobody-") {
		t.Fatalf("bounce report %+v", dsn)
	}
	msg, err := mail.ReadMessage(strings.NewReader(got))
	if err != nil {
		t.Fatal(err)
	}
	sig := msg.Header.Get("Dkim-Signature")
	if !strings.Contains(sig, "d="+domain) || !strings.Contains(sig, "s=owl1") {
		t.Fatalf("not DKIM-signed by the server: %q\n%s", sig, got[:min(len(got), 1500)])
	}
	if msg.Header.Get("Message-Id") != "<"+ref+"@"+domain+">" {
		t.Fatalf("message id %q", msg.Header.Get("Message-Id"))
	}
	t.Logf("delivered, DKIM %s", sig[:min(len(sig), 80)])
}
