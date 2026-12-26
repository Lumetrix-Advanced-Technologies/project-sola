package messaging

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testEmail() Email {
	return Email{From: mail.Address{Name: "Owletly", Address: "no-reply@owletly.com"},
		To:           mail.Address{Name: "মিনা", Address: "mina@example.com"},
		EnvelopeFrom: "bounces+0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b@owletly.com",
		Subject:      "আপনার Owletly আমন্ত্রণ", Text: "Hello Mina\nLine two", HTML: "<p>Hello Mina</p>",
		MessageID: "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b@owletly.com",
		Headers:   map[string]string{"List-Unsubscribe": "<https://api.owletly.com/u>", "List-Unsubscribe-Post": "List-Unsubscribe=One-Click"}}
}

func TestBuildMIMEIsValidMultipartWithEncodedHeaders(t *testing.T) {
	raw, id, err := BuildMIME(testEmail())
	if err != nil {
		t.Fatal(err)
	}
	if id != "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b@owletly.com" {
		t.Fatalf("message id %q", id)
	}
	if strings.Contains(string(raw), "\n") && strings.Count(string(raw), "\r\n") != strings.Count(string(raw), "\n") {
		t.Fatal("bare LF in message")
	}
	msg, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	dec := new(mime.WordDecoder)
	subj, err := dec.DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || subj != "আপনার Owletly আমন্ত্রণ" {
		t.Fatalf("subject %q %v", subj, err)
	}
	to, err := msg.Header.AddressList("To")
	if err != nil || to[0].Name != "মিনা" || to[0].Address != "mina@example.com" {
		t.Fatalf("to %+v %v", to, err)
	}
	if msg.Header.Get("List-Unsubscribe-Post") != "List-Unsubscribe=One-Click" || msg.Header.Get("Message-Id") != "<"+id+">" {
		t.Fatalf("headers %v", msg.Header)
	}
	mt, params, _ := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if mt != "multipart/alternative" {
		t.Fatalf("content type %s", mt)
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	var types []string
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(p) // multipart decodes quoted-printable
		types = append(types, p.Header.Get("Content-Type"))
		if strings.HasPrefix(p.Header.Get("Content-Type"), "text/plain") && !strings.Contains(string(b), "Line two") {
			t.Fatalf("text part %q", b)
		}
	}
	if len(types) != 2 {
		t.Fatalf("parts %v", types)
	}
}

func TestEmailValidateRefusesHeaderInjection(t *testing.T) {
	for name, mut := range map[string]func(*Email){
		"subject":  func(e *Email) { e.Subject = "hi\r\nBcc: x@y.z" },
		"header":   func(e *Email) { e.Headers = map[string]string{"X-A": "a\nb"} },
		"reserved": func(e *Email) { e.Headers = map[string]string{"Bcc": "x@y.z"} },
		"to":       func(e *Email) { e.To.Address = "not an address" },
		"body":     func(e *Email) { e.Text, e.HTML = "", "" },
	} {
		e := testEmail()
		mut(&e)
		if err := e.Validate(); err == nil || !IsPermanent(err) {
			t.Errorf("%s: want a permanent validation error, got %v", name, err)
		}
	}
}

func TestSMTPMailerStartTLSAuthAndClassification(t *testing.T) {
	cert, pool := testCert(t)
	srv := newFakeSMTP(t, &cert, "no-reply@owletly.com", "s3cret")
	cfg, err := ParseServerURL("smtp://no-reply%40owletly.com@127.0.0.1:"+strconv.Itoa(srv.port())+"?server_name=mail.test&helo=core.test", "smtp")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Password = "s3cret"
	m, err := NewSMTPMailer(cfg, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	m.WithRoots(pool)
	res, err := m.Send(context.Background(), testEmail())
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	got := srv.mails()
	if len(got) != 1 || got[0].To != "mina@example.com" || got[0].From != "bounces+0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b@owletly.com" {
		t.Fatalf("server got %+v", got)
	}
	if !srv.sawTLS || srv.authUser != "no-reply@owletly.com" || res.MessageID == "" {
		t.Fatalf("tls %v auth %q res %+v", srv.sawTLS, srv.authUser, res)
	}

	e := testEmail()
	e.To.Address = "reject@example.com"
	if _, err := m.Send(context.Background(), e); !IsPermanent(err) {
		t.Fatalf("550 must be permanent, got %v", err)
	}
	e.To.Address = "temp@example.com"
	if _, err := m.Send(context.Background(), e); err == nil || IsPermanent(err) {
		t.Fatalf("451 must be temporary, got %v", err)
	}
	// a wrong password is a configuration problem: temporary (retried once fixed), never permanent
	cfg.Password = "wrong"
	m2, _ := NewSMTPMailer(cfg, 5*time.Second)
	m2.WithRoots(pool)
	if _, err := m2.Send(context.Background(), testEmail()); err == nil || IsPermanent(err) {
		t.Fatalf("535 must be temporary, got %v", err)
	}
}

func TestSMTPMailerRefusesServerWithoutStartTLSAndUntrustedCert(t *testing.T) {
	plain := newFakeSMTP(t, nil, "", "")
	cfg, _ := ParseServerURL("smtp://127.0.0.1:"+strconv.Itoa(plain.port()), "smtp")
	m, _ := NewSMTPMailer(cfg, 3*time.Second)
	if _, err := m.Send(context.Background(), testEmail()); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("want STARTTLS required, got %v", err)
	}
	if len(plain.mails()) != 0 {
		t.Fatal("mail sent over a plain connection")
	}
	// tls=none (a local catcher such as Mailpit) works without TLS and without a login
	cfg2, _ := ParseServerURL("smtp://127.0.0.1:"+strconv.Itoa(plain.port())+"?tls=none", "smtp")
	m2, _ := NewSMTPMailer(cfg2, 3*time.Second)
	if _, err := m2.Send(context.Background(), testEmail()); err != nil || len(plain.mails()) != 1 {
		t.Fatalf("tls=none: %v %d", err, len(plain.mails()))
	}
	// an untrusted certificate fails the handshake
	cert, _ := testCert(t)
	srv := newFakeSMTP(t, &cert, "", "")
	cfg3, _ := ParseServerURL("smtp://127.0.0.1:"+strconv.Itoa(srv.port())+"?server_name=mail.test", "smtp")
	m3, _ := NewSMTPMailer(cfg3, 3*time.Second)
	if _, err := m3.Send(context.Background(), testEmail()); err == nil || len(srv.mails()) != 0 {
		t.Fatalf("untrusted certificate accepted: %v", err)
	}
}

func TestParseServerURLAndValidate(t *testing.T) {
	s, err := ParseServerURL("smtps://u%40mail.example:pw@mail.owletly.com", "smtp")
	if err != nil || s.Port != 465 || s.TLS != TLSImplicit || s.Username != "u@mail.example" || s.Password != "pw" || s.ServerName != "mail.owletly.com" {
		t.Fatalf("%+v %v", s, err)
	}
	if strings.Contains(s.Redacted(), "pw") {
		t.Fatal("password in Redacted")
	}
	if _, err := ParseServerURL("http://x", "smtp"); err == nil {
		t.Fatal("http accepted")
	}
	p, _ := ParseServerURL("pop3s://b%40owletly.com@mail:995", "pop3")
	if p.TLS != TLSImplicit || p.Username != "b@owletly.com" {
		t.Fatalf("%+v", p)
	}
	env := map[string]string{EnvSMTPURL: "smtp://localhost:51025?tls=none", EnvAndroidURL: "http://sms-gateway:8085",
		EnvAndroidUser: "u", EnvAndroidPassword: "Zq9-secret-Pw"}
	c := FromLookup(func(k string) string { return env[k] })
	if err := c.Validate("dev", "simulator"); err == nil || !strings.Contains(err.Error(), EnvAndroidWebhookKey) {
		t.Fatalf("missing webhook key not reported: %v", err)
	}
	env[EnvAndroidWebhookKey] = "k"
	c = FromLookup(func(k string) string { return env[k] })
	if err := c.Validate("dev", "simulator"); err != nil {
		t.Fatalf("dev config: %v", err)
	}
	err = c.Validate("prod", "live")
	if err == nil || !strings.Contains(err.Error(), "tls=none") || !strings.Contains(err.Error(), "alpha only") {
		t.Fatalf("prod live: %v", err)
	}
	if err := c.Validate("prod", "simulator"); err == nil || strings.Contains(err.Error(), "alpha only") {
		t.Fatalf("prod alpha must refuse only tls=none: %v", err)
	}
	if strings.Contains(c.Validate("prod", "live").Error(), env[EnvAndroidPassword]) {
		t.Fatal("secret in error")
	}
	if got := c.SMSConfigured(); len(got) != 1 || got[0] != ProviderAndroid {
		t.Fatalf("configured %v", got)
	}
}

func TestSegments(t *testing.T) {
	cases := []struct {
		text  string
		enc   string
		parts int
	}{
		{"", "gsm7", 0},
		{strings.Repeat("a", 160), "gsm7", 1},
		{strings.Repeat("a", 161), "gsm7", 2},
		{strings.Repeat("a", 306), "gsm7", 2},
		{strings.Repeat("a", 307), "gsm7", 3},
		{strings.Repeat("€", 80), "gsm7", 1}, // extension: 2 septets each
		{strings.Repeat("€", 81), "gsm7", 2},
		{"আপনার কোড ১২৩৪৫৬", "ucs2", 1},
		{strings.Repeat("ক", 70), "ucs2", 1},
		{strings.Repeat("ক", 71), "ucs2", 2},
		{strings.Repeat("ক", 134), "ucs2", 2},
		{strings.Repeat("ক", 135), "ucs2", 3},
		{strings.Repeat("😀", 35), "ucs2", 1}, // surrogate pairs
		{strings.Repeat("😀", 36), "ucs2", 2},
	}
	for _, c := range cases {
		enc, n := Segments(c.text)
		if enc != c.enc || n != c.parts {
			t.Errorf("%q: got %s/%d, want %s/%d", c.text[:min(len(c.text), 12)], enc, n, c.enc, c.parts)
		}
	}
}

const dsnHard = "From: MAILER-DAEMON@mail.owletly.com\r\n" +
	"To: bounces+0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b@owletly.com\r\n" +
	"Subject: Undelivered Mail Returned to Sender\r\n" +
	"MIME-Version: 1.0\r\n" +
	"Content-Type: multipart/report; report-type=delivery-status; boundary=\"B1\"\r\n\r\n" +
	"--B1\r\nContent-Type: text/plain\r\n\r\nThis is the mail system.\r\n\r\n" +
	"--B1\r\nContent-Type: message/delivery-status\r\n\r\n" +
	"Reporting-MTA: dns; mail.owletly.com\r\nArrival-Date: Mon, 7 Dec 2026 10:00:00 +0000\r\n\r\n" +
	"Final-Recipient: rfc822; Ghost@Example.com\r\nOriginal-Recipient: rfc822;ghost@example.com\r\nAction: failed\r\n" +
	"Status: 5.1.1\r\nDiagnostic-Code: smtp; 550 5.1.1 <ghost@example.com>: Recipient address\r\n rejected: User unknown\r\n\r\n" +
	"--B1\r\nContent-Type: text/rfc822-headers\r\n\r\n" +
	"From: Owletly <no-reply@owletly.com>\r\nTo: ghost@example.com\r\nMessage-ID: <0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b@owletly.com>\r\n\r\n" +
	"--B1--\r\n"

const dsnDelayedNoVERP = "To: bounces@owletly.com\r\nMIME-Version: 1.0\r\n" +
	"Content-Type: multipart/report; report-type=delivery-status; boundary=B2\r\n\r\n" +
	"--B2\r\nContent-Type: message/delivery-status\r\n\r\nReporting-MTA: dns; x\r\n\r\n" +
	"Final-Recipient: rfc822; slow@example.org\r\nAction: delayed\r\nStatus: 4.4.1\r\n\r\n" +
	"--B2\r\nContent-Type: message/rfc822\r\n\r\nMessage-ID: <11111111-2222-7333-8444-555555555555@owletly.com>\r\nTo: slow@example.org\r\n\r\nbody\r\n" +
	"--B2--\r\n"

const arfComplaint = "To: bounces@owletly.com\r\nMIME-Version: 1.0\r\n" +
	"Content-Type: multipart/report; report-type=feedback-report; boundary=B3\r\n\r\n" +
	"--B3\r\nContent-Type: text/plain\r\n\r\nA complaint\r\n" +
	"--B3\r\nContent-Type: message/feedback-report\r\n\r\nFeedback-Type: abuse\r\nUser-Agent: x/1\r\nVersion: 1\r\n" +
	"Original-Rcpt-To: annoyed@example.net\r\n\r\n" +
	"--B3\r\nContent-Type: message/rfc822\r\n\r\nMessage-ID: <22222222-2222-7333-8444-555555555555@owletly.com>\r\nTo: annoyed@example.net\r\n\r\nhi\r\n" +
	"--B3--\r\n"

func TestParseBounce(t *testing.T) {
	r, err := ParseBounce([]byte(dsnHard))
	if err != nil || len(r) != 1 {
		t.Fatalf("%v %+v", err, r)
	}
	if r[0].Kind != BounceHard || r[0].Recipient != "ghost@example.com" || r[0].Status != "5.1.1" ||
		r[0].MessageRef != "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b" || !strings.Contains(r[0].Diagnostic, "User unknown") {
		t.Fatalf("hard: %+v", r[0])
	}
	r, err = ParseBounce([]byte(dsnDelayedNoVERP))
	if err != nil || len(r) != 1 || r[0].Kind != BounceSoft || r[0].MessageRef != "11111111-2222-7333-8444-555555555555" {
		t.Fatalf("delayed: %v %+v", err, r)
	}
	r, err = ParseBounce([]byte(arfComplaint))
	if err != nil || len(r) != 1 || r[0].Kind != BounceComplaint || r[0].Recipient != "annoyed@example.net" ||
		r[0].MessageRef != "22222222-2222-7333-8444-555555555555" {
		t.Fatalf("complaint: %v %+v", err, r)
	}
	if _, err := ParseBounce([]byte("Subject: Out of office\r\n\r\nI am away")); !errors.Is(err, ErrNotAReport) {
		t.Fatalf("auto-reply: %v", err)
	}
	for _, c := range []struct{ action, status, kind string }{{"failed", "5.7.1", BouncePolicy}, {"failed", "5.2.2", BounceSoft},
		{"delivered", "2.0.0", ""}, {"failed", "", BounceHard}, {"failed", "4.4.7", BounceSoft}} {
		if got := classifyBounce(c.action, c.status); got != c.kind {
			t.Errorf("%s %s: %q want %q", c.action, c.status, got, c.kind)
		}
	}
}

func TestBounceReaderDrainsAndDeletesOnlyHandled(t *testing.T) {
	cert, pool := testCert(t)
	srv := newFakePOP3(t, &cert, []string{dsnHard, "Subject: junk\r\n\r\n.leading dot line\r\nx\r\n", arfComplaint})
	cfg, _ := ParseServerURL("pop3://bounces%40owletly.com@127.0.0.1:"+strconv.Itoa(srv.port())+"?server_name=mail.test", "pop3")
	cfg.Password = "secret"
	r, err := NewBounceReader(cfg, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	r.WithRoots(pool)
	var seen []string
	n, err := r.Drain(context.Background(), 10, func(raw []byte) error {
		seen = append(seen, string(raw))
		if strings.Contains(string(raw), "junk") {
			if !strings.Contains(string(raw), "\n.leading dot line") {
				t.Errorf("dot-stuffing not undone: %q", raw)
			}
			return errors.New("keep it")
		}
		return nil
	})
	if err != nil || n != 2 || len(seen) != 3 {
		t.Fatalf("drained %d seen %d err %v", n, len(seen), err)
	}
	if left := srv.remaining(); len(left) != 1 || !strings.Contains(left[0], "junk") {
		t.Fatalf("left %d", len(left))
	}
	cfg.Password = "wrong"
	r2, _ := NewBounceReader(cfg, 5*time.Second)
	r2.WithRoots(pool)
	if _, err := r2.Drain(context.Background(), 10, func([]byte) error { return nil }); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("bad login: %v", err)
	}
}

func TestSSLWirelessAdapter(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		switch got["msisdn"] {
		case "8801711000111":
			_, _ = w.Write([]byte(`{"status":"FAILED","status_code":4025,"error_message":"Invalid","smsinfo":[{"sms_status":"INVALID","status_message":"Invalid Mobile No"}]}`))
		case "8801711000222":
			_, _ = w.Write([]byte(`{"status":"FAILED","status_code":4001,"error_message":"Insufficient balance"}`))
		default:
			_, _ = w.Write([]byte(`{"status":"SUCCESS","status_code":200,"smsinfo":[{"sms_status":"SUCCESS","reference_id":"REF-9","csms_id":"x"}]}`))
		}
	}))
	defer srv.Close()
	p := NewSSLWireless(SSLWirelessConfig{APIToken: "tok", SID: "OWLETLY", URL: srv.URL}, nil)
	id := "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b"
	res, err := p.Send(context.Background(), SMS{ID: id, To: "+8801711000123", Text: "কোড ১২৩"})
	if err != nil || res.ProviderRef != "REF-9" || res.Status != SMSAccepted || res.Segments != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if got["api_token"] != "tok" || got["sid"] != "OWLETLY" || got["msisdn"] != "8801711000123" || len(got["csms_id"]) != 20 {
		t.Fatalf("request %+v", got)
	}
	if _, err := p.Send(context.Background(), SMS{ID: id, To: "+8801711000111", Text: "x"}); !IsPermanent(err) {
		t.Fatalf("INVALID must be permanent: %v", err)
	}
	if _, err := p.Send(context.Background(), SMS{ID: id, To: "+8801711000222", Text: "x"}); err == nil || IsPermanent(err) {
		t.Fatalf("balance must be temporary: %v", err)
	}
}

func TestAlphaSMSAdapterSendAndPoll(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/sendsms":
			_ = r.ParseForm()
			if r.PostForm.Get("api_key") != "k" {
				_, _ = w.Write([]byte(`{"error":403,"msg":"Invalid API key"}`))
				return
			}
			if r.PostForm.Get("to") != "8801711000123" || r.PostForm.Get("sender_id") != "Owletly" {
				t.Errorf("form %v", r.PostForm)
			}
			_, _ = w.Write([]byte(`{"error":0,"msg":"Request successfully submitted","data":{"request_id":4711}}`))
		case strings.HasPrefix(r.URL.Path, "/report/request/4711"):
			_, _ = w.Write([]byte(`{"error":0,"msg":"Success","data":{"request_id":4711,"request_status":"Complete","recipients":[{"number":"8801711000123","charge":"0.25","status":"Delivered"}]}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	p := NewAlphaSMS(AlphaSMSConfig{APIKey: "k", SenderID: "Owletly", URL: srv.URL}, nil)
	res, err := p.Send(context.Background(), SMS{ID: "x", To: "+8801711000123", Text: "hi"})
	if err != nil || res.ProviderRef != "4711" {
		t.Fatalf("%+v %v", res, err)
	}
	rc, err := p.Poll(context.Background(), "4711")
	if err != nil || rc.Status != SMSDelivered {
		t.Fatalf("%+v %v", rc, err)
	}
	bad := NewAlphaSMS(AlphaSMSConfig{APIKey: "nope", URL: srv.URL}, nil)
	if _, err := bad.Send(context.Background(), SMS{ID: "x", To: "+8801711000123", Text: "hi"}); !IsPermanent(err) {
		t.Fatalf("bad key must be permanent: %v", err)
	}
}

// Compaction F5 (R2's review): Alpha SMS's status poll takes the API key in the query, and a transport error quoted
// the URL, so notify's "sms status poll failed" warning wrote the key into the logs. The error, and the log line notify
// writes with it, carry the URL with its query masked; so does an SMTP URL that does not parse (its password), and a
// chat forwarder's URL that does not parse is never quoted.
func TestAlphaSMSPollErrorNeverCarriesTheAPIKey(t *testing.T) {
	const key = "alpha-k3y-s3cret"
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close() // connection refused
	var log bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&log, nil))
	_, err := NewAlphaSMS(AlphaSMSConfig{APIKey: key, URL: closed.URL}, nil).Poll(context.Background(), "4711")
	if err == nil || !strings.Contains(err.Error(), "/report/request/4711/?api_key=REDACTED") {
		t.Fatalf("poll error: %v", err)
	}
	logger.Warn("notify: sms status poll failed", "provider", ProviderAlphaSMS, "err", err) // notify/receipts.go's line
	// an SMTP or bounce URL that does not parse quotes neither itself nor the parser's detail: a password with an
	// unescaped '/', '?' or '#' (R2's review) would otherwise reach the startup log whole or in part
	var cfgErrs []string
	for _, pw := range []string{"a/" + key, "a?" + key, "a#" + key} {
		_, smtpErr := ParseServerURL("smtp://owl3tly:"+pw+"@mail.test:587", "smtp")
		_, popErr := ParseServerURL("pop3s://owl3tly:"+pw+"@mail.test", "pop3")
		_, hostErr := ParseServerURL("smtp://owl3tly:"+key+"@mail host:587", "smtp")
		for _, e := range []error{smtpErr, popErr, hostErr} {
			if e == nil || !strings.HasPrefix(e.Error(), "not a URL") {
				t.Fatalf("%q: %v", pw, e)
			}
			cfgErrs = append(cfgErrs, e.Error())
		}
	}
	// R2's second review: a password that starts with digits before the unescaped '/', '?' or '#' parses, as host
	// "owl3tly" and its digits as the port, and the port error quoted them; within 1-65535 it was silently misread. Any
	// '@' that url.Parse did not take as the end of the userinfo is refused before a part of the URL is quoted, and so
	// is a URL missing its "//" (whose scheme is the user name)
	const digits = "1234567"
	for _, raw := range []string{"smtp://owl3tly:" + digits + "/" + key + "@mail.test:587", "smtp://owl3tly:1234/" + key + "@mail.test:587",
		"smtp://owl3tly:12?" + key + "@mail.test", "pop3s://owl3tly:995#" + key + "@mail.test", "owl3tly:" + key + "@mail.test:587",
		// a user name that is an e-mail address: url.Parse takes its '@' as the end of the userinfo (third review)
		"smtp://noreply@owletly.com:1234/" + key + "@smtp.mail.test", "smtp://a@b.test:1234?" + key + "@mail.test",
		"smtp://a@b.test:1234#" + key + "@mail.test"} {
		s, e := ParseServerURL(raw, "smtp")
		if !errors.Is(e, errMisreadUserinfo) || s != (ServerConfig{}) {
			t.Fatalf("%q: %+v %v", raw, s, e)
		}
		cfgErrs = append(cfgErrs, e.Error())
	}
	if _, e := ParseServerURL("smtp://mail.test:99999", "smtp"); e == nil || e.Error() != "bad port (want 1-65535)" {
		t.Fatalf("a bad port is refused without quoting it: %v", e)
	}
	if s, e := ParseServerURL("smtp://mail.test?ca_file=/etc/ssl/ca%40mail.test", "smtp"); e != nil || s.CAFile != "/etc/ssl/ca@mail.test" {
		t.Fatalf("an escaped '@' outside the userinfo: %+v %v", s, e)
	}
	c := FromLookup(func(k string) string {
		return map[string]string{EnvSMTPURL: "smtp://owl3tly:a/" + key + "@mail.test:587", EnvBounceURL: "pop3://owl3tly:" + digits + "/" + key + "@mail.test"}[k]
	})
	verr := c.Validate("prod", "live")
	if verr == nil || !strings.Contains(verr.Error(), errMisreadUserinfo.Error()) || !strings.Contains(verr.Error(), errNotAServerURL.Error()) {
		t.Fatalf("Validate accepted malformed server URLs: %v", verr)
	}
	logger.Warn("messaging: config", "err", verr)
	cfgErrs = append(cfgErrs, verr.Error())
	// a chat forwarder's URL is its secret (the bot token in the path, the Slack webhook): one that cannot even be
	// built is the forwarder's own "request failed", never the URL
	var chatErrs []string
	for _, f := range ChatForwarders(FeedbackForwardConfig{TelegramBotToken: key, TelegramChatID: "1", TelegramURL: "https://bad host",
		SlackWebhookURL: "https://bad host/services/" + key}, nil) {
		cerr := f.Post(context.Background(), "hi")
		if cerr == nil || cerr.Error() != f.Name()+": request failed" {
			t.Fatalf("%s: %v", f.Name(), cerr)
		}
		chatErrs = append(chatErrs, cerr.Error())
	}
	for _, got := range append(append([]string{err.Error(), log.String()}, cfgErrs...), chatErrs...) {
		if strings.Contains(got, key) || strings.Contains(got, "owl3tly") || strings.Contains(got, "12345") {
			t.Fatalf("the key leaks: %s", got)
		}
	}
}

func TestTwilioAdapterAndSignedCallbacks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, _ := r.BasicAuth()
		_ = r.ParseForm()
		if u != "AC1" || p != "tok" || r.URL.Path != "/2010-04-01/Accounts/AC1/Messages.json" {
			w.WriteHeader(401)
			return
		}
		if r.PostForm.Get("To") == "+61400000000" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"code":21211,"message":"The 'To' number is not valid"}`))
			return
		}
		if r.PostForm.Get("StatusCallback") != "https://api.owletly.com/hooks/notify/sms/twilio" || r.PostForm.Get("From") != "Owletly" {
			t.Errorf("form %v", r.PostForm)
		}
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"sid":"SM1","status":"queued","num_segments":"1"}`))
	}))
	defer srv.Close()
	cb := "https://api.owletly.com/hooks/notify/sms/twilio"
	p := NewTwilio(TwilioConfig{AccountSID: "AC1", AuthToken: "tok", From: "Owletly", URL: srv.URL}, nil, cb)
	res, err := p.Send(context.Background(), SMS{ID: "x", To: "+61412345678", Text: "hi"})
	if err != nil || res.ProviderRef != "SM1" || res.Segments != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := p.Send(context.Background(), SMS{ID: "x", To: "+61400000000", Text: "hi"}); !IsPermanent(err) {
		t.Fatalf("21211 must be permanent: %v", err)
	}
	form := url.Values{"MessageSid": {"SM1"}, "MessageStatus": {"delivered"}, "To": {"+61412345678"}}
	body := []byte(form.Encode())
	req := httptest.NewRequest("POST", cb, nil)
	req.Header.Set("X-Twilio-Signature", TwilioSignature("tok", cb, form))
	rcs, err := p.ParseReceipts(req, body, time.Now())
	if err != nil || len(rcs) != 1 || rcs[0].Status != SMSDelivered || rcs[0].ProviderRef != "SM1" {
		t.Fatalf("%+v %v", rcs, err)
	}
	req.Header.Set("X-Twilio-Signature", TwilioSignature("other", cb, form))
	if _, err := p.ParseReceipts(req, body, time.Now()); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("forged callback: %v", err)
	}
}

func TestAndroidAdapterAndWebhooks(t *testing.T) {
	var got map[string]any
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		u, p, _ := r.BasicAuth()
		if u != "sms" || p != "pw" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/messages" {
			w.WriteHeader(404) // an older app: only /message
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		if got["id"] == "dup" {
			w.WriteHeader(409)
			return
		}
		w.WriteHeader(202)
		_, _ = w.Write([]byte(`{"id":"` + got["id"].(string) + `","state":"Pending","recipients":[{"phoneNumber":"+8801711000123","state":"Pending"}]}`))
	}))
	defer srv.Close()
	p := NewAndroid(AndroidConfig{URL: srv.URL, Username: "sms", Password: "pw", WebhookKey: "wk", SIM: 2}, nil)
	res, err := p.Send(context.Background(), SMS{ID: "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", To: "+8801711000123", Text: "hi"})
	if err != nil || res.ProviderRef != "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b" || calls != 2 {
		t.Fatalf("%+v %v calls %d", res, err, calls)
	}
	if got["simNumber"].(float64) != 2 || got["withDeliveryReport"] != true || got["textMessage"].(map[string]any)["text"] != "hi" {
		t.Fatalf("request %+v", got)
	}
	if res, err := p.Send(context.Background(), SMS{ID: "dup", To: "+8801711000123", Text: "hi"}); err != nil || res.Status != SMSAccepted {
		t.Fatalf("409 duplicate: %+v %v", res, err)
	}
	now := time.Unix(1_800_000_000, 0)
	ts := strconv.FormatInt(now.Unix(), 10)
	body := []byte(`{"deviceId":"d","event":"sms:delivered","id":"e1","webhookId":"w","payload":{"messageId":"0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b","phoneNumber":"+8801711000123","deliveredAt":"2027-01-15T08:00:00Z"}}`)
	req := httptest.NewRequest("POST", "/hooks/notify/sms/android", nil)
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Signature", AndroidSign("wk", body, ts))
	rcs, err := p.ParseReceipts(req, body, now)
	if err != nil || len(rcs) != 1 || rcs[0].Status != SMSDelivered || rcs[0].MessageID != "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b" {
		t.Fatalf("%+v %v", rcs, err)
	}
	if _, err := p.ParseReceipts(req, body, now.Add(10*time.Minute)); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("stale timestamp accepted: %v", err)
	}
	stop := []byte(`{"event":"sms:received","payload":{"messageId":"m","phoneNumber":"+8801711000123","message":"STOP"}}`)
	req.Header.Set("X-Signature", AndroidSign("wk", stop, ts))
	rcs, err = p.ParseReceipts(req, stop, now)
	if err != nil || len(rcs) != 1 || rcs[0].Inbound == nil || rcs[0].Inbound.Text != "STOP" {
		t.Fatalf("inbound %+v %v", rcs, err)
	}
}

func TestSMSSimulator(t *testing.T) {
	s := NewSMSSimulator([]byte("k"))
	if _, err := s.Send(context.Background(), SMS{ID: "a", To: "+8801711000000", Text: "x"}); !IsPermanent(err) {
		t.Fatal("0000 must fail permanently")
	}
	if _, err := s.Send(context.Background(), SMS{ID: "a", To: "+8801711009999", Text: "x"}); err == nil || IsPermanent(err) {
		t.Fatal("9999 must fail temporarily")
	}
	res, err := s.Send(context.Background(), SMS{ID: "0190a1b2-c3d4-7e5f-8a9b-0c1d2e3f4a5b", To: "+8801711000123", Text: "x"})
	if err != nil || res.Status != SMSDelivered || len(s.Sent()) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	body, _ := json.Marshal(SimulatorReceipt{ProviderRef: res.ProviderRef, Status: SMSFailed, Error: "x"})
	req := httptest.NewRequest("POST", "/", nil)
	req.Header.Set("X-Owletly-Signature", s.Sign(body))
	if rcs, err := s.ParseReceipts(req, body, time.Now()); err != nil || rcs[0].Status != SMSFailed {
		t.Fatalf("%+v %v", rcs, err)
	}
	req.Header.Set("X-Owletly-Signature", "sha256=00")
	if _, err := s.ParseReceipts(req, body, time.Now()); !errors.Is(err, ErrBadSignature) {
		t.Fatal("forged receipt accepted")
	}
}

func TestChatForwarders(t *testing.T) {
	var paths []string
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		if strings.Contains(r.URL.Path, "bad") {
			w.WriteHeader(403)
		}
	}))
	defer srv.Close()
	if len(ChatForwarders(FeedbackForwardConfig{}, nil)) != 0 {
		t.Fatal("forwarders without configuration")
	}
	fw := ChatForwarders(FeedbackForwardConfig{TelegramBotToken: "123:abc", TelegramChatID: "-100", TelegramURL: srv.URL,
		SlackWebhookURL: srv.URL + "/services/x"}, srv.Client())
	if len(fw) != 2 {
		t.Fatalf("%d forwarders", len(fw))
	}
	for _, f := range fw {
		if err := f.Post(context.Background(), "bug <!channel> & more"); err != nil {
			t.Fatalf("%s: %v", f.Name(), err)
		}
	}
	if paths[0] != "/bot123:abc/sendMessage" || bodies[0]["chat_id"] != "-100" || bodies[0]["parse_mode"] != nil {
		t.Fatalf("telegram %v %v", paths[0], bodies[0])
	}
	if bodies[1]["text"] != "bug &lt;!channel&gt; &amp; more" {
		t.Fatalf("slack text not escaped: %v", bodies[1]["text"])
	}
	bad := ChatForwarders(FeedbackForwardConfig{TelegramBotToken: "bad", TelegramChatID: "1", TelegramURL: srv.URL}, srv.Client())
	if err := bad[0].Post(context.Background(), "x"); err == nil || !IsPermanent(err) || strings.Contains(err.Error(), "bad/") {
		t.Fatalf("403: %v", err)
	}
}

// Review 2026-12-08: the replay key of a verified callback is its canonical signature, so a capture re-sent in a form
// that still verifies (hex in another letter case, Twilio parameters in another order) is the same callback.
func TestCallbackIdentityIsCanonical(t *testing.T) {
	now := time.Unix(1_765_000_000, 0)
	ts := strconv.FormatInt(now.Unix(), 10)
	body := []byte(`{"event":"sms:received","payload":{"phoneNumber":"+8801711000777","message":"STOP"}}`)
	sig := AndroidSign("k", body, ts)
	req := func(h ...string) *http.Request {
		r := httptest.NewRequest("POST", "/hooks/notify/sms/android", nil)
		for i := 0; i+1 < len(h); i += 2 {
			r.Header.Set(h[i], h[i+1])
		}
		return r
	}
	upper := strings.ToUpper(sig)
	if !AndroidSignatureOK("k", body, ts, upper, now) {
		t.Fatal("precondition: the gateway's signature verifies in upper case")
	}
	a, b := CallbackIdentity(ProviderAndroid, req("X-Signature", sig, "X-Timestamp", ts)), CallbackIdentity(ProviderAndroid, req("X-Signature", upper, "X-Timestamp", ts))
	if a == "" || a != b {
		t.Fatalf("letter case changed the identity: %q vs %q", a, b)
	}
	if CallbackIdentity(ProviderAndroid, req("X-Signature", AndroidSign("k", []byte(`{}`), ts), "X-Timestamp", ts)) == a {
		t.Fatal("two different callbacks share an identity")
	}
	// review 2026-12-11: a header the provider does not verify (another provider's signature) leaves the identity alone
	if c := CallbackIdentity(ProviderAndroid, req("X-Signature", sig, "X-Timestamp", ts, "X-Twilio-Signature", "x", "X-Owletly-Signature", "sha256=00")); c != a {
		t.Fatalf("an unverified header changed the identity: %q vs %q", c, a)
	}
	// Twilio signs the sorted parameters: a reordered body verifies with the same signature and is the same callback
	form := url.Values{"MessageSid": {"SM1"}, "MessageStatus": {"delivered"}}
	tsig := TwilioSignature("tok", "https://api.example.com/hooks/notify/sms/twilio", form)
	if !twilioSignatureOK("tok", "https://api.example.com/hooks/notify/sms/twilio", form, tsig) {
		t.Fatal("precondition: twilio signature")
	}
	tw := CallbackIdentity(ProviderTwilio, req("X-Twilio-Signature", tsig))
	if tw == "" || CallbackIdentity(ProviderTwilio, req()) != "" || CallbackIdentity(ProviderAndroid, req("X-Twilio-Signature", tsig)) != "" {
		t.Fatal("twilio identity / unsigned request / another provider's header")
	}
	if CallbackIdentity(ProviderTwilio, req("X-Twilio-Signature", tsig, "X-Signature", "ab", "X-Timestamp", ts)) != tw {
		t.Fatal("headers Twilio does not sign changed its identity")
	}
	sim := NewSMSSimulator([]byte("k"))
	ss := CallbackIdentity(ProviderSimulator, req("X-Owletly-Signature", sim.Sign(body)))
	if ss == "" || CallbackIdentity(ProviderSimulator, req("X-Owletly-Signature", sim.Sign(body), "X-Timestamp", ts)) != ss {
		t.Fatal("simulator identity / a timestamp it does not sign")
	}
	if CallbackIdentity("sslwireless", req("X-Signature", sig)) != "" {
		t.Fatal("a provider without callbacks has no identity (the body is the key)")
	}
}
