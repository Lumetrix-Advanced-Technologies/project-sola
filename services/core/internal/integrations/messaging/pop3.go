package messaging

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"time"
)

// BounceReader drains the bounce mailbox (bounces@<domain>, the VERP envelope sender of every message) over POP3:
// each message is handed to handle and deleted only when handle returns nil. POP3 needs no library and keeps the
// mail server free of any custom hook (docker-mailserver's Dovecot serves it with ENABLE_POP3=1 on the private
// network only).
type BounceReader struct {
	cfg     ServerConfig
	timeout time.Duration
	dialer  func(ctx context.Context, network, addr string) (net.Conn, error)
	roots   *x509.CertPool
}

// NewBounceReader builds the reader (timeout bounds one whole session, default 60 s).
func NewBounceReader(cfg ServerConfig, timeout time.Duration) (*BounceReader, error) {
	if !cfg.Configured() {
		return nil, ErrNotConfigured
	}
	if timeout <= 0 {
		timeout = time.Minute
	}
	r := &BounceReader{cfg: cfg, timeout: timeout, dialer: (&net.Dialer{Timeout: 10 * time.Second}).DialContext}
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("messaging: pop3 ca_file: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		pool.AppendCertsFromPEM(pem)
		r.roots = pool
	}
	return r, nil
}

// WithRoots replaces the trusted certificate pool (tests).
func (r *BounceReader) WithRoots(p *x509.CertPool) *BounceReader { r.roots = p; return r }

type pop3Conn struct {
	conn net.Conn
	tp   *textproto.Conn
}

func (c *pop3Conn) cmd(format string, args ...any) (string, error) {
	if err := c.tp.PrintfLine(format, args...); err != nil {
		return "", err
	}
	line, err := c.tp.ReadLine()
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(line, "+OK") {
		return strings.TrimSpace(strings.TrimPrefix(line, "+OK")), nil
	}
	return "", fmt.Errorf("pop3: %s: %s", strings.Fields(format + " ")[0], line)
}

// Drain fetches up to max messages (oldest first), calls handle for each and deletes the handled ones. It returns
// how many were handled. A handle error keeps that message for the next run and continues with the next one.
func (r *BounceReader) Drain(ctx context.Context, max int, handle func(raw []byte) error) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	conn, err := r.dialer(ctx, "tcp", r.cfg.Addr())
	if err != nil {
		return 0, fmt.Errorf("pop3: connect %s: %w", r.cfg.Addr(), err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	tlsCfg := &tls.Config{ServerName: r.cfg.ServerName, MinVersion: tls.VersionTLS12, RootCAs: r.roots}
	if r.cfg.TLS == TLSImplicit {
		tc := tls.Client(conn, tlsCfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return 0, fmt.Errorf("pop3: tls: %w", err)
		}
		conn = tc
	}
	c := &pop3Conn{conn: conn, tp: textproto.NewConn(conn)}
	defer func() { _ = c.tp.Close() }()
	greet, err := c.tp.ReadLine()
	if err != nil || !strings.HasPrefix(greet, "+OK") {
		return 0, fmt.Errorf("pop3: greeting %q: %v", greet, err)
	}
	if r.cfg.TLS == TLSStartTLS {
		if _, err := c.cmd("STLS"); err != nil {
			return 0, fmt.Errorf("pop3: STLS is required: %w", err)
		}
		tc := tls.Client(conn, tlsCfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			return 0, fmt.Errorf("pop3: tls: %w", err)
		}
		c = &pop3Conn{conn: tc, tp: textproto.NewConn(tc)}
	}
	if _, err := c.cmd("USER %s", r.cfg.Username); err != nil {
		return 0, err
	}
	if _, err := c.cmd("PASS %s", r.cfg.Password); err != nil {
		return 0, errors.New("pop3: login refused")
	}
	stat, err := c.cmd("STAT")
	if err != nil {
		return 0, err
	}
	count := 0
	if f := strings.Fields(stat); len(f) > 0 {
		count, _ = strconv.Atoi(f[0])
	}
	if max > 0 && count > max {
		count = max
	}
	handled := 0
	for i := 1; i <= count; i++ {
		if _, err := c.cmd("RETR %d", i); err != nil {
			return handled, err
		}
		raw, err := c.tp.ReadDotBytes()
		if err != nil {
			return handled, fmt.Errorf("pop3: retr %d: %w", i, err)
		}
		if herr := handle(raw); herr != nil {
			continue
		}
		if _, err := c.cmd("DELE %d", i); err != nil {
			return handled, err
		}
		handled++
	}
	// QUIT commits the deletions (RFC 1939 UPDATE state)
	if _, err := c.cmd("QUIT"); err != nil {
		return handled, err
	}
	return handled, nil
}
