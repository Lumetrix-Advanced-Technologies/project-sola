package messaging

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"os"
	"strings"
	"time"
)

// SMTPMailer submits mail to Owletly's own mail server (submission port 587 with STARTTLS, or 465 implicit TLS).
// The mail server signs with DKIM and delivers to the recipient's server (its own queue retries delivery); this
// client only needs the submission to be accepted. A 5xx reply is a PermanentError, anything else (4xx, network,
// timeout) is temporary and the notify job retries it.
type SMTPMailer struct {
	cfg     ServerConfig
	timeout time.Duration
	dialer  func(ctx context.Context, network, addr string) (net.Conn, error)
	roots   *x509.CertPool
}

// NewSMTPMailer builds the client. timeout bounds one whole submission (default 30 s).
func NewSMTPMailer(cfg ServerConfig, timeout time.Duration) (*SMTPMailer, error) {
	if !cfg.Configured() {
		return nil, ErrNotConfigured
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	m := &SMTPMailer{cfg: cfg, timeout: timeout, dialer: (&net.Dialer{Timeout: 10 * time.Second}).DialContext}
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("messaging: smtp ca_file: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("messaging: smtp ca_file holds no PEM certificate")
		}
		m.roots = pool
	}
	return m, nil
}

// WithRoots replaces the trusted certificate pool (tests).
func (m *SMTPMailer) WithRoots(p *x509.CertPool) *SMTPMailer { m.roots = p; return m }

// Name implements Mailer.
func (m *SMTPMailer) Name() string { return "smtp" }

// Real implements Mailer.
func (m *SMTPMailer) Real() bool { return true }

// Server describes the endpoint without secrets.
func (m *SMTPMailer) Server() string { return m.cfg.Redacted() }

func (m *SMTPMailer) tlsConfig() *tls.Config {
	return &tls.Config{ServerName: m.cfg.ServerName, MinVersion: tls.VersionTLS12, RootCAs: m.roots}
}

// Send implements Mailer.
func (m *SMTPMailer) Send(ctx context.Context, e Email) (SendResult, error) {
	raw, msgID, err := BuildMIME(e)
	if err != nil {
		return SendResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, m.timeout)
	defer cancel()
	conn, err := m.dialer(ctx, "tcp", m.cfg.Addr())
	if err != nil {
		return SendResult{}, fmt.Errorf("smtp: connect %s: %w", m.cfg.Addr(), err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	// a cancelled context closes the connection, so a stuck server never blocks the worker past the timeout
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if m.cfg.TLS == TLSImplicit {
		tc := tls.Client(conn, m.tlsConfig())
		if err := tc.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return SendResult{}, fmt.Errorf("smtp: tls: %w", err)
		}
		conn = tc
	}
	c, err := smtp.NewClient(conn, m.cfg.ServerName)
	if err != nil {
		_ = conn.Close()
		return SendResult{}, classifySMTP("greeting", err)
	}
	defer func() { _ = c.Close() }()
	if err := c.Hello(m.cfg.HELO); err != nil {
		return SendResult{}, classifySMTP("ehlo", err)
	}
	if m.cfg.TLS == TLSStartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return SendResult{}, errors.New("smtp: the server does not offer STARTTLS (required; set tls=none only for a local catcher)")
		}
		if err := c.StartTLS(m.tlsConfig()); err != nil {
			return SendResult{}, fmt.Errorf("smtp: starttls: %w", err)
		}
	}
	if m.cfg.Username != "" {
		// smtp.PlainAuth refuses to send the password unless the connection is TLS (or the host is localhost)
		if err := c.Auth(smtp.PlainAuth("", m.cfg.Username, m.cfg.Password, m.cfg.ServerName)); err != nil {
			return SendResult{}, classifySMTP("auth", err)
		}
	}
	if err := c.Mail(e.envelopeFrom()); err != nil {
		return SendResult{}, classifySMTP("mail from", err)
	}
	if err := c.Rcpt(e.To.Address); err != nil {
		return SendResult{}, classifySMTP("rcpt to", err)
	}
	w, err := c.Data()
	if err != nil {
		return SendResult{}, classifySMTP("data", err)
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return SendResult{}, classifySMTP("data", err)
	}
	if err := w.Close(); err != nil {
		return SendResult{}, classifySMTP("data end", err)
	}
	_ = c.Quit()
	return SendResult{Transport: "smtp", MessageID: msgID}, nil
}

// classifySMTP maps a server reply to a PermanentError (5xx) or a temporary error (4xx, network).
func classifySMTP(step string, err error) error {
	var te *textproto.Error
	if errors.As(err, &te) {
		if te.Code >= 500 && te.Code < 600 {
			// 530/535 (authentication) are configuration problems, retrying later is right once fixed: temporary
			if te.Code == 530 || te.Code == 534 || te.Code == 535 || te.Code == 538 {
				return fmt.Errorf("smtp: %s: %d %s", step, te.Code, te.Msg)
			}
			return &PermanentError{Code: fmt.Sprint(te.Code), Message: step + ": " + firstLine(te.Msg)}
		}
		return fmt.Errorf("smtp: %s: %d %s", step, te.Code, firstLine(te.Msg))
	}
	return fmt.Errorf("smtp: %s: %w", step, err)
}

func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}
