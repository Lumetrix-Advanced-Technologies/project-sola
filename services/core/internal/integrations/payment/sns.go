package payment

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // AWS SNS SignatureVersion 1 is SHA1withRSA; version 2 (SHA256) is preferred when sent
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/apperr"
)

// AWS SNS message verification for bKash's Instant Payment Notification (IPN): bKash publishes its IPN to an AWS SNS
// topic per merchant wallet (developer.bka.sh/page/instant-payment-notification), and SNS signs every message. Verified
// here, BEFORE anything in the message is used (security.md §4), the way AWS's own validators do it:
//
//  1. the signing certificate URL is https on sns.<region>.amazonaws.com(.cn) and names a .pem; it is fetched over TLS
//     (the host's certificate is checked by the HTTP client) and cached;
//  2. the signature (SignatureVersion 1: SHA1withRSA, 2: SHA256withRSA) covers the canonical string of the message's
//     fields in AWS's order;
//  3. the message is at most snsTolerance old;
//  4. its TopicArn is the one the workspace configured (ipn_topic_arn): any AWS account can publish validly signed SNS
//     messages to its own topics, so the signature alone proves nothing about bKash. No topic configured = refused.
//
// One exception to 4 (2026-12-19): a subscription confirmation is the one message bKash's provisioning sends, often
// before the merchant has the topic ARN to enter. holdSNSSubscription verifies 1 to 3 for it (and that its confirmation
// URL is for its own topic) WITHOUT the pin, so the owner can keep it and confirm it once the merchant saves that topic;
// nothing is confirmed or trusted on the way.
//
// Added 2026-12-18 (BUG-0501). bKash's sample shows Message as a JSON object; SNS sends it as a string, and only a
// string can be verified, so an object is refused (to be confirmed in the sandbox run).

// snsTolerance is how old a message may be (SNS retries a failed delivery for about an hour by default).
const snsTolerance = time.Hour

// SNSConfirmTTL is how long an SNS subscription confirmation can still be confirmed: AWS documents its token as valid
// for two days (SNS API reference, Subscribe). A held confirmation older than that needs a new one from bKash.
const SNSConfirmTTL = 48 * time.Hour

var (
	snsHostRe  = regexp.MustCompile(`^sns\.[a-z0-9-]+\.amazonaws\.com(\.cn)?$`)
	snsTopicRe = regexp.MustCompile(`^arn:aws(-cn)?:sns:[a-z0-9-]+:[0-9]{12}:[A-Za-z0-9_-]{1,256}$`)
)

// ValidSNSTopicARN reports whether s is an AWS SNS topic ARN (settings validation).
func ValidSNSTopicARN(s string) bool { return snsTopicRe.MatchString(s) }

// snsMessage is an SNS HTTP(S) delivery.
type snsMessage struct {
	Type             string          `json:"Type"`
	MessageID        string          `json:"MessageId"`
	Token            string          `json:"Token"`
	TopicArn         string          `json:"TopicArn"`
	Subject          *string         `json:"Subject"`
	RawMessage       json.RawMessage `json:"Message"`
	Timestamp        string          `json:"Timestamp"`
	SignatureVersion string          `json:"SignatureVersion"`
	Signature        string          `json:"Signature"`
	SigningCertURL   string          `json:"SigningCertURL"`
	SigningCertURL2  string          `json:"SigningCertUrl"` // older deliveries
	SubscribeURL     string          `json:"SubscribeURL"`
	message          string
}

// isSNS reports whether a webhook body is an SNS delivery (its header, or its envelope).
func isSNS(body []byte, h http.Header) bool {
	if h != nil && h.Get("x-amz-sns-message-type") != "" {
		return true
	}
	var probe struct {
		Type, TopicArn, Signature string
	}
	return json.Unmarshal(body, &probe) == nil && probe.Type != "" && probe.TopicArn != "" && probe.Signature != ""
}

// snsCerts caches signing certificates' public keys by URL (they rotate rarely).
var snsCerts = struct {
	sync.Mutex
	m map[string]snsCert
}{m: map[string]snsCert{}}

type snsCert struct {
	key *rsa.PublicKey
	at  time.Time
}

const snsCertTTL = 24 * time.Hour

// validSNSURL checks that raw is an https URL on an SNS host (the signing certificate, the subscription URL).
func validSNSURL(raw string) (*url.URL, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !snsHostRe.MatchString(strings.ToLower(u.Hostname())) {
		return nil, false
	}
	return u, true
}

func snsSigningKey(ctx context.Context, client *http.Client, certURL string, now time.Time) (*rsa.PublicKey, error) {
	u, ok := validSNSURL(certURL)
	if !ok || !strings.HasSuffix(u.Path, ".pem") {
		return nil, ErrInvalidSignature.WithMessage("the SNS signing certificate URL is not an AWS SNS one")
	}
	snsCerts.Lock()
	c, hit := snsCerts.m[certURL]
	snsCerts.Unlock()
	if hit && now.Sub(c.at) < snsCertTTL {
		return c.key, nil
	}
	if client == nil {
		client = ikit.DefaultHTTPClient()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, ikit.Unavailable("aws-sns", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode >= 500: // SNS is down: retryable, SNS sends the message again
		return nil, ikit.Unavailable("aws-sns", fmt.Errorf("signing certificate: HTTP %d", resp.StatusCode))
	case resp.StatusCode != http.StatusOK: // no such certificate on the SNS host: a forgery, never a retry (401)
		return nil, ErrInvalidSignature.WithMessage("the SNS signing certificate URL answers HTTP %d", resp.StatusCode)
	}
	blk, _ := pem.Decode(raw)
	if blk == nil {
		return nil, ErrInvalidSignature.WithMessage("the SNS signing certificate cannot be read")
	}
	cert, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return nil, ErrInvalidSignature.WithMessage("the SNS signing certificate cannot be read")
	}
	key, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, ErrInvalidSignature.WithMessage("the SNS signing certificate has no RSA key")
	}
	snsCerts.Lock()
	if len(snsCerts.m) > 64 { // a bound: certificates rotate rarely
		clear(snsCerts.m)
	}
	snsCerts.m[certURL] = snsCert{key: key, at: now}
	snsCerts.Unlock()
	return key, nil
}

// canonical is the string SNS signs: name/value lines in AWS's order (Subject only when the message has one).
func (m snsMessage) canonical() string {
	var b strings.Builder
	add := func(k, v string) { b.WriteString(k + "\n" + v + "\n") }
	add("Message", m.message)
	add("MessageId", m.MessageID)
	if m.Type == "Notification" {
		if m.Subject != nil {
			add("Subject", *m.Subject)
		}
		add("Timestamp", m.Timestamp)
		add("TopicArn", m.TopicArn)
		add("Type", m.Type)
		return b.String()
	}
	add("SubscribeURL", m.SubscribeURL)
	add("Timestamp", m.Timestamp)
	add("Token", m.Token)
	add("TopicArn", m.TopicArn)
	add("Type", m.Type)
	return b.String()
}

// verifySNS verifies an SNS delivery against topic and returns it. Every failure is ErrInvalidSignature (401: the
// sender must not take it as delivered), except an outage fetching the certificate (retryable: SNS sends it again).
func verifySNS(ctx context.Context, client *http.Client, body []byte, topic string, now time.Time) (snsMessage, error) {
	var m snsMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return snsMessage{}, ErrInvalidSignature.WithMessage("not an SNS message")
	}
	if strings.TrimSpace(topic) == "" {
		return snsMessage{}, ErrInvalidSignature.WithMessage("no IPN topic is configured (ipn_topic_arn): bKash IPN is refused")
	}
	if m.TopicArn != topic { // checked before the certificate is fetched: a foreign topic costs nothing
		return snsMessage{}, ErrInvalidSignature.WithMessage("the SNS message is not from the configured IPN topic")
	}
	return verifySNSMessage(ctx, client, m, now)
}

// holdSNSSubscription verifies an SNS subscription confirmation for a topic the owner does not trust yet (none
// configured, or another one): the signature, the age and that its confirmation URL is an SNS one for its own topic.
// It confirms nothing; anything but a subscription confirmation is ErrInvalidSignature.
func holdSNSSubscription(ctx context.Context, client *http.Client, body []byte, now time.Time) (snsMessage, error) {
	var m snsMessage
	if err := json.Unmarshal(body, &m); err != nil || m.Type != "SubscriptionConfirmation" {
		return snsMessage{}, ErrInvalidSignature.WithMessage("not an SNS subscription confirmation")
	}
	if !ValidSNSTopicARN(m.TopicArn) {
		return snsMessage{}, ErrInvalidSignature.WithMessage("the SNS subscription confirmation names no SNS topic")
	}
	return verifySNSMessage(ctx, client, m, now)
}

// verifySNSMessage checks a parsed SNS delivery's type, signature and age (and a subscription confirmation's URL against
// the message's own topic, which the caller has pinned or is about to hold).
func verifySNSMessage(ctx context.Context, client *http.Client, m snsMessage, now time.Time) (snsMessage, error) {
	switch m.Type {
	case "Notification", "SubscriptionConfirmation", "UnsubscribeConfirmation":
	default:
		return snsMessage{}, ErrInvalidSignature.WithMessage("unknown SNS message type")
	}
	if err := json.Unmarshal(m.RawMessage, &m.message); err != nil {
		return snsMessage{}, ErrInvalidSignature.WithMessage("the SNS Message is not a string, so it cannot be verified")
	}
	ts, err := time.Parse(time.RFC3339Nano, m.Timestamp)
	if err != nil {
		return snsMessage{}, ErrInvalidSignature.WithMessage("the SNS message has no valid timestamp")
	}
	if d := now.Sub(ts); d > snsTolerance || d < -5*time.Minute {
		return snsMessage{}, ErrSignatureExpired
	}
	var h crypto.Hash
	switch m.SignatureVersion {
	case "1":
		h = crypto.SHA1
	case "2":
		h = crypto.SHA256
	default:
		return snsMessage{}, ErrInvalidSignature.WithMessage("unknown SNS signature version")
	}
	sig, err := base64.StdEncoding.DecodeString(m.Signature)
	if err != nil || len(sig) == 0 {
		return snsMessage{}, ErrInvalidSignature
	}
	certURL := m.SigningCertURL
	if certURL == "" {
		certURL = m.SigningCertURL2
	}
	key, err := snsSigningKey(ctx, client, certURL, now)
	if err != nil {
		return snsMessage{}, err
	}
	var digest []byte
	if h == crypto.SHA1 {
		d := sha1.Sum([]byte(m.canonical())) //nolint:gosec // SNS SignatureVersion 1
		digest = d[:]
	} else {
		d := sha256.Sum256([]byte(m.canonical()))
		digest = d[:]
	}
	if err := rsa.VerifyPKCS1v15(key, h, digest, sig); err != nil {
		return snsMessage{}, ErrInvalidSignature
	}
	if m.Type == "SubscriptionConfirmation" {
		if _, err := subscribeURL(m.SubscribeURL, m.TopicArn); err != nil {
			return snsMessage{}, err
		}
	}
	return m, nil
}

// subscribeURL checks an SNS subscription confirmation URL: an SNS host, Action=ConfirmSubscription, the configured
// topic (the confirmation is a GET Owletly makes, so it must never go anywhere else).
func subscribeURL(raw, topic string) (*url.URL, error) {
	u, ok := validSNSURL(raw)
	if !ok || u.Query().Get("Action") != "ConfirmSubscription" || u.Query().Get("TopicArn") != topic || u.Query().Get("Token") == "" {
		return nil, ErrInvalidSignature.WithMessage("the SNS subscription URL is not an AWS SNS confirmation for the configured topic")
	}
	return u, nil
}

// confirmSNSSubscription GETs a verified subscription confirmation URL.
func confirmSNSSubscription(ctx context.Context, client *http.Client, raw, topic string) error {
	u, err := subscribeURL(raw, topic)
	if err != nil {
		return err
	}
	if client == nil {
		client = ikit.DefaultHTTPClient()
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return ikit.Unavailable("aws-sns", ikit.SafeURLError(err)) // never the subscription Token in the URL
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode == http.StatusOK:
		return nil
	case resp.StatusCode >= 500:
		return ikit.Unavailable("aws-sns", fmt.Errorf("subscription confirmation: HTTP %d", resp.StatusCode))
	}
	return apperr.Unprocessable("webhook_subscription_refused", fmt.Sprintf("AWS SNS refused the subscription confirmation (HTTP %d)", resp.StatusCode))
}
