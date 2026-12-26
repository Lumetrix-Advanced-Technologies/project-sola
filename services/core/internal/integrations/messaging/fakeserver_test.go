package messaging

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"fmt"
	"github.com/patihash/owletly/core/internal/platform/testkit/must"
	"math/big"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"
)

// testCert returns a self-signed certificate for "mail.test" and a pool trusting it.
func testCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must.NoErr(t, err)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "mail.test"},
		DNSNames: []string{"mail.test"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	must.NoErr(t, err)
	leaf, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}

// fakeSMTP is a tiny submission server: STARTTLS (when cert is set), AUTH PLAIN, MAIL, RCPT, DATA. Recipients
// containing "reject" get 550 5.1.1, "temp" get 451 4.3.0.
type fakeSMTP struct {
	ln       net.Listener
	cert     *tls.Certificate
	user     string
	pass     string
	mu       sync.Mutex
	got      []fakeMail
	sawTLS   bool
	authUser string
}

type fakeMail struct {
	From, To string
	Data     string
}

func newFakeSMTP(t *testing.T, cert *tls.Certificate, user, pass string) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must.NoErr(t, err)
	s := &fakeSMTP{ln: ln, cert: cert, user: user, pass: pass}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *fakeSMTP) port() int { return s.ln.Addr().(*net.TCPAddr).Port }

func (s *fakeSMTP) mails() []fakeMail {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]fakeMail(nil), s.got...)
}

func (s *fakeSMTP) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	tp := textproto.NewConn(c)
	_ = tp.PrintfLine("220 mail.test ESMTP")
	inTLS, authed := false, false
	var from, to string
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.Fields(line + " ")[0])
		switch cmd {
		case "EHLO", "HELO":
			ext := []string{"250-mail.test"}
			if s.cert != nil && !inTLS {
				ext = append(ext, "250-STARTTLS")
			}
			ext = append(ext, "250-AUTH PLAIN", "250 8BITMIME")
			for _, l := range ext {
				_ = tp.PrintfLine("%s", l)
			}
		case "STARTTLS":
			_ = tp.PrintfLine("220 go ahead")
			tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{*s.cert}})
			if err := tc.Handshake(); err != nil {
				return
			}
			c, inTLS = tc, true
			s.mu.Lock()
			s.sawTLS = true
			s.mu.Unlock()
			tp = textproto.NewConn(c)
		case "AUTH":
			f := strings.Fields(line)
			if len(f) < 3 {
				_ = tp.PrintfLine("501 syntax")
				continue
			}
			raw, _ := base64.StdEncoding.DecodeString(f[2])
			parts := strings.Split(string(raw), "\x00")
			if len(parts) == 3 && parts[1] == s.user && parts[2] == s.pass {
				authed = true
				s.mu.Lock()
				s.authUser = parts[1]
				s.mu.Unlock()
				_ = tp.PrintfLine("235 2.7.0 ok")
			} else {
				_ = tp.PrintfLine("535 5.7.8 bad credentials")
			}
		case "MAIL":
			if s.user != "" && !authed {
				_ = tp.PrintfLine("530 5.7.0 authentication required")
				continue
			}
			from = line[strings.IndexByte(line, '<')+1 : strings.IndexByte(line, '>')]
			_ = tp.PrintfLine("250 ok")
		case "RCPT":
			to = strings.Trim(line[8:], ":<> ")
			switch {
			case strings.Contains(to, "reject"):
				_ = tp.PrintfLine("550 5.1.1 no such user")
			case strings.Contains(to, "temp"):
				_ = tp.PrintfLine("451 4.3.0 try later")
			default:
				_ = tp.PrintfLine("250 ok")
			}
		case "DATA":
			_ = tp.PrintfLine("354 go")
			data, err := tp.ReadDotBytes()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.got = append(s.got, fakeMail{From: from, To: to, Data: string(data)})
			s.mu.Unlock()
			_ = tp.PrintfLine("250 2.0.0 queued")
		case "RSET", "NOOP":
			_ = tp.PrintfLine("250 ok")
		case "QUIT":
			_ = tp.PrintfLine("221 bye")
			return
		default:
			_ = tp.PrintfLine("502 unknown")
		}
	}
}

// fakePOP3 serves a fixed mailbox over plain POP3 (STLS when cert is set); DELE is committed on QUIT.
type fakePOP3 struct {
	ln      net.Listener
	cert    *tls.Certificate
	mu      sync.Mutex
	box     []string
	deleted []int
}

func newFakePOP3(t *testing.T, cert *tls.Certificate, box []string) *fakePOP3 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must.NoErr(t, err)
	s := &fakePOP3{ln: ln, cert: cert, box: box}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return s
}

func (s *fakePOP3) port() int { return s.ln.Addr().(*net.TCPAddr).Port }

func (s *fakePOP3) remaining() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.box...)
}

func (s *fakePOP3) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	tp := textproto.NewConn(c)
	_ = tp.PrintfLine("+OK ready")
	marked := map[int]bool{}
	for {
		line, err := tp.ReadLine()
		if err != nil {
			return
		}
		f := strings.Fields(line)
		switch strings.ToUpper(f[0]) {
		case "STLS":
			_ = tp.PrintfLine("+OK begin TLS")
			tc := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{*s.cert}})
			if err := tc.Handshake(); err != nil {
				return
			}
			c = tc
			tp = textproto.NewConn(c)
		case "USER":
			_ = tp.PrintfLine("+OK")
		case "PASS":
			if len(f) > 1 && f[1] == "secret" {
				_ = tp.PrintfLine("+OK logged in")
			} else {
				_ = tp.PrintfLine("-ERR auth")
			}
		case "STAT":
			s.mu.Lock()
			_ = tp.PrintfLine("+OK %d 0", len(s.box))
			s.mu.Unlock()
		case "RETR":
			var n int
			_, _ = fmt.Sscan(f[1], &n)
			s.mu.Lock()
			msg := s.box[n-1]
			s.mu.Unlock()
			_ = tp.PrintfLine("+OK")
			w := tp.DotWriter()
			bw := bufio.NewWriter(w)
			_, _ = bw.WriteString(msg)
			_ = bw.Flush()
			_ = w.Close()
		case "DELE":
			var n int
			_, _ = fmt.Sscan(f[1], &n)
			marked[n] = true
			_ = tp.PrintfLine("+OK")
		case "QUIT":
			s.mu.Lock()
			var keep []string
			for i, m := range s.box {
				if !marked[i+1] {
					keep = append(keep, m)
				} else {
					s.deleted = append(s.deleted, i+1)
				}
			}
			s.box = keep
			s.mu.Unlock()
			_ = tp.PrintfLine("+OK bye")
			return
		default:
			_ = tp.PrintfLine("-ERR")
		}
	}
}
