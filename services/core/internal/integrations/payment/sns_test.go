package payment

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // SNS SignatureVersion 1 is SHA1withRSA
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// BUG-0501: bKash's Instant Payment Notification comes from AWS SNS (developer.bka.sh/page/instant-payment-notification),
// signed by SNS. These tests sign SNS messages with a test key whose certificate is served from an SNS-looking URL
// (snsTestTransport: nothing leaves the process) and pin what verifySNS accepts: AWS's canonical string for both
// SignatureVersion 1 and 2, the configured topic only, a fresh timestamp, an SNS-hosted certificate, a string Message.

var snsTestKey = sync.OnceValues(func() (*rsa.PrivateKey, []byte) {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "sns.amazonaws.com"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		panic(err)
	}
	return k, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
})

const (
	snsTestTopic   = "arn:aws:sns:ap-southeast-1:354285753755:bpt_01823072645"
	snsTestCertURL = "https://sns.ap-southeast-1.amazonaws.com/SimpleNotificationService-owletlytest.pem"
)

// snsTestTransport serves the signing certificate and answers subscription confirmations (recorded).
type snsTestTransport struct {
	mu        sync.Mutex
	got       []string
	certCalls int
}

func (s *snsTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, r.URL.String())
	body, status := "", http.StatusNotFound
	switch {
	case r.URL.String() == snsTestCertURL:
		s.certCalls++
		_, cert := snsTestKey()
		body, status = string(cert), http.StatusOK
	case r.URL.Host == "sns.ap-southeast-1.amazonaws.com" && r.URL.Query().Get("Action") == "ConfirmSubscription":
		body, status = "<ConfirmSubscriptionResponse/>", http.StatusOK
	case strings.HasSuffix(r.URL.Path, "-down.pem"): // SNS itself failing
		status = http.StatusServiceUnavailable
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: r}, nil
}

// signSNS returns m signed with the test key (SignatureVersion from m, default "1").
func signSNS(t *testing.T, m map[string]any) []byte {
	t.Helper()
	k, _ := snsTestKey()
	if m["SignatureVersion"] == nil {
		m["SignatureVersion"] = "1"
	}
	if m["SigningCertURL"] == nil {
		m["SigningCertURL"] = snsTestCertURL
	}
	var msg snsMessage
	raw, _ := json.Marshal(m)
	must.NoErr(t, json.Unmarshal(raw, &msg))
	_ = json.Unmarshal(msg.RawMessage, &msg.message)
	var sig []byte
	var err error
	if m["SignatureVersion"] == "2" {
		d := sha256.Sum256([]byte(msg.canonical()))
		sig, err = rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, d[:])
	} else {
		d := sha1.Sum([]byte(msg.canonical())) //nolint:gosec // SNS SignatureVersion 1
		sig, err = rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA1, d[:])
	}
	must.NoErr(t, err)
	m["Signature"] = base64.StdEncoding.EncodeToString(sig)
	out, _ := json.Marshal(m)
	return out
}

func ipnNotification(at time.Time, message string) map[string]any {
	return map[string]any{"Type": "Notification", "MessageId": "20d48143-6af4-571d-b7cb-d211e6a2ac69", "TopicArn": snsTestTopic,
		"Message": message, "Timestamp": at.UTC().Format("2006-01-02T15:04:05.000Z"),
		"UnsubscribeURL": "https://sns.ap-southeast-1.amazonaws.com/?Action=Unsubscribe&SubscriptionArn=" + snsTestTopic + ":ddc1"}
}

// the regular payment payload of bKash's IPN page, as SNS sends it (Message is a JSON string)
const ipnPayment = `{"dateTime":"20261218122246","debitMSISDN":"8801700000001","creditOrganizationName":"Org 01","creditShortCode":"01929918***",` +
	`"trxID":"4J420ANOXC","transactionStatus":"Completed","transactionType":"1003","amount":"100","currency":"BDT",` +
	`"transactionReference":"Test_Payment","merchantInvoiceNumber":"0192f0aa-1111-7000-8000-000000000001"}`

func TestVerifySNS(t *testing.T) {
	now := time.Date(2026, 12, 18, 6, 0, 0, 0, time.UTC)
	snsCerts.Lock()
	clear(snsCerts.m) // another test may have cached the test certificate already
	snsCerts.Unlock()
	tr := &snsTestTransport{}
	client := &http.Client{Transport: tr}
	ctx := context.Background()
	for _, v := range []string{"1", "2"} {
		m := ipnNotification(now.Add(-time.Minute), ipnPayment)
		m["SignatureVersion"] = v
		got, err := verifySNS(ctx, client, signSNS(t, m), snsTestTopic, now)
		if err != nil || got.message != ipnPayment || got.Type != "Notification" {
			t.Fatalf("signature version %s: %+v %v", v, got, err)
		}
	}
	if tr.certCalls != 1 {
		t.Fatalf("the signing certificate was fetched %d times (cached by URL)", tr.certCalls)
	}
	reject := func(name string, body []byte, topic string, want error) {
		t.Helper()
		if _, err := verifySNS(ctx, client, body, topic, now); !errors.Is(err, want) {
			t.Fatalf("%s: %v, want %v", name, err, want)
		}
	}
	good := signSNS(t, ipnNotification(now, ipnPayment))
	reject("another topic", good, "arn:aws:sns:ap-southeast-1:111111111111:someone_else", ErrInvalidSignature)
	reject("no topic configured", good, "", ErrInvalidSignature)
	tampered := bytes.Replace(good, []byte(`\"amount\":\"100\"`), []byte(`\"amount\":\"999\"`), 1)
	if bytes.Equal(tampered, good) {
		t.Fatal("the tampering did not apply")
	}
	reject("a changed amount", tampered, snsTestTopic, ErrInvalidSignature)
	reject("an old message", signSNS(t, ipnNotification(now.Add(-2*time.Hour), ipnPayment)), snsTestTopic, ErrSignatureExpired)
	foreign := ipnNotification(now, ipnPayment)
	foreign["SigningCertURL"] = "https://attacker.example.com/SimpleNotificationService-x.pem"
	reject("a certificate off SNS", signSNS(t, foreign), snsTestTopic, ErrInvalidSignature)
	plain := ipnNotification(now, ipnPayment)
	plain["SigningCertURL"] = "http://sns.ap-southeast-1.amazonaws.com/SimpleNotificationService-x.pem"
	reject("a certificate over http", signSNS(t, plain), snsTestTopic, ErrInvalidSignature)
	// bKash's page shows Message as an object; SNS signs a string, and an object cannot be verified (sandbox run)
	obj := ipnNotification(now, "")
	obj["Message"] = map[string]any{"trxID": "4J420ANOXC"}
	reject("an object Message", signSNS(t, obj), snsTestTopic, ErrInvalidSignature)
	unknown := ipnNotification(now, ipnPayment)
	unknown["SignatureVersion"] = "3"
	reject("an unknown signature version", signSNS(t, unknown), snsTestTopic, ErrInvalidSignature)
	reject("not SNS at all", []byte(`{"paymentID":"TR0011"}`), snsTestTopic, ErrInvalidSignature)
	// review of BUG-0501: a certificate path the SNS host does not have is a forgery (401, never retried); only SNS
	// failing (5xx) is an outage worth a redelivery
	missing := ipnNotification(now, ipnPayment)
	missing["SigningCertURL"] = "https://sns.ap-southeast-1.amazonaws.com/SimpleNotificationService-nosuchcert.pem"
	reject("a certificate the SNS host does not have", signSNS(t, missing), snsTestTopic, ErrInvalidSignature)
	down := ipnNotification(now, ipnPayment)
	down["SigningCertURL"] = "https://sns.ap-southeast-1.amazonaws.com/SimpleNotificationService-down.pem"
	if _, err := verifySNS(ctx, client, signSNS(t, down), snsTestTopic, now); !IsRetryable(err) || errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("SNS answering 503 for its certificate: %v (want retryable)", err)
	}
	for _, u := range tr.got {
		if !strings.HasPrefix(u, "https://sns.ap-southeast-1.amazonaws.com/") {
			t.Fatalf("verifySNS fetched %s", u)
		}
	}
}

func TestSNSSubscriptionURL(t *testing.T) {
	ok := "https://sns.ap-southeast-1.amazonaws.com/?Action=ConfirmSubscription&TopicArn=" + url.QueryEscape(snsTestTopic) + "&Token=2336412f"
	_, err := subscribeURL(ok, snsTestTopic)
	must.NoErr(t, err, "a confirmation for the topic")
	for _, bad := range []string{
		"https://sns.ap-southeast-1.amazonaws.com/?Action=ConfirmSubscription&TopicArn=arn:aws:sns:ap-southeast-1:111111111111:x&Token=t",
		"https://sns.ap-southeast-1.amazonaws.com/?Action=Unsubscribe&TopicArn=" + url.QueryEscape(snsTestTopic) + "&Token=t",
		"https://sns.ap-southeast-1.amazonaws.com/?Action=ConfirmSubscription&TopicArn=" + url.QueryEscape(snsTestTopic),
		"https://evil.example.com/?Action=ConfirmSubscription&TopicArn=" + url.QueryEscape(snsTestTopic) + "&Token=t",
		"https://sns.ap-southeast-1.amazonaws.com.evil.example/?Action=ConfirmSubscription&TopicArn=" + url.QueryEscape(snsTestTopic) + "&Token=t",
		"https://sns.ap-southeast-1.amazonaws.com:8443/?Action=ConfirmSubscription&TopicArn=" + url.QueryEscape(snsTestTopic) + "&Token=t",
	} {
		if _, err := subscribeURL(bad, snsTestTopic); !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("%s: %v", bad, err)
		}
	}
	// a confirmation that fails on the way never quotes the subscription Token (compaction F5)
	failing := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("connection reset by peer") })}
	if err := confirmSNSSubscription(context.Background(), failing, ok, snsTestTopic); !IsRetryable(err) || strings.Contains(err.Error(), "2336412f") ||
		!strings.Contains(err.Error(), "Token=REDACTED") {
		t.Fatalf("a failed confirmation: %v", err)
	}
	for arn, want := range map[string]bool{snsTestTopic: true, "arn:aws-cn:sns:cn-north-1:123456789012:t_1": true,
		"arn:aws:sqs:ap-southeast-1:354285753755:q": false, "arn:aws:sns:ap-southeast-1:3542:t": false, "": false} {
		if ValidSNSTopicARN(arn) != want {
			t.Fatalf("ValidSNSTopicARN(%q) != %v", arn, want)
		}
	}
}

// Review of BUG-0501: bKash's provisioning sends the IPN's subscription confirmation, often before the merchant has the
// topic ARN to enter. holdSNSSubscription verifies it without the topic pin (signature, age, a confirmation URL on SNS
// for the message's own topic) so the owner can keep it; it refuses everything else, and confirms nothing.
func TestHoldSNSSubscription(t *testing.T) {
	now := time.Date(2026, 12, 18, 6, 0, 0, 0, time.UTC)
	tr := &snsTestTransport{}
	client := &http.Client{Transport: tr}
	ctx := context.Background()
	topic := "arn:aws:sns:ap-southeast-1:354285753755:bpt_01929918365"
	sub := func(topic, urlTopic string, at time.Time) map[string]any {
		return map[string]any{"Type": "SubscriptionConfirmation", "MessageId": "165545c9", "Token": "2336412f", "TopicArn": topic,
			"Message":      "You have chosen to subscribe to the topic " + topic + ".",
			"SubscribeURL": "https://sns.ap-southeast-1.amazonaws.com/?Action=ConfirmSubscription&TopicArn=" + url.QueryEscape(urlTopic) + "&Token=2336412f",
			"Timestamp":    at.UTC().Format("2006-01-02T15:04:05.000Z")}
	}
	m, err := holdSNSSubscription(ctx, client, signSNS(t, sub(topic, topic, now)), now)
	if err != nil || m.TopicArn != topic || !strings.Contains(m.SubscribeURL, "Action=ConfirmSubscription") {
		t.Fatalf("a confirmation for a topic nobody configured: %+v %v", m, err)
	}
	for name, body := range map[string][]byte{
		"a notification":                       signSNS(t, ipnNotification(now, ipnPayment)),
		"a confirmation URL for another topic": signSNS(t, sub(topic, "arn:aws:sns:ap-southeast-1:111111111111:other", now)),
		"an old confirmation":                  signSNS(t, sub(topic, topic, now.Add(-2*time.Hour))),
		"not SNS":                              []byte(`{"Type":"SubscriptionConfirmation"}`),
	} {
		if _, err := holdSNSSubscription(ctx, client, body, now); err == nil {
			t.Fatalf("%s was held", name)
		}
	}
	forged := sub(topic, topic, now)
	raw := signSNS(t, forged)
	raw = bytes.Replace(raw, []byte("Token=2336412f"), []byte("Token=99999999"), 1)
	if _, err := holdSNSSubscription(ctx, client, raw, now); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("a confirmation with a changed URL: %v", err)
	}
	for _, u := range tr.got {
		if strings.Contains(u, "Action=ConfirmSubscription") {
			t.Fatalf("holding confirmed a subscription: %s", u)
		}
	}
}
