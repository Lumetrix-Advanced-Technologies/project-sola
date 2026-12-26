// Package ws is a minimal WebSocket client (RFC 6455): enough for Asterisk's ARI event stream, which the server
// writes and the client only reads. The client answers pings and closes cleanly; it sends no data messages. No
// third-party dependency: the gateway's supply chain is the Go standard library.
package ws

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6455 §4.2.2 fixes SHA-1 for the handshake accept value; it protects nothing
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// GUID is RFC 6455's handshake constant.
const GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// MaxMessage bounds one message (an ARI event is a few kilobytes).
const MaxMessage = 1 << 20

// Opcodes.
const (
	OpContinuation = 0x0
	OpText         = 0x1
	OpBinary       = 0x2
	OpClose        = 0x8
	OpPing         = 0x9
	OpPong         = 0xA
)

// ErrClosed is returned by ReadMessage after the server closed the connection.
var ErrClosed = errors.New("ws: connection closed")

// Conn is a client connection.
type Conn struct {
	c   net.Conn
	br  *bufio.Reader
	wmu sync.Mutex
}

// AcceptKey is the Sec-WebSocket-Accept value for a Sec-WebSocket-Key.
func AcceptKey(key string) string {
	h := sha1.Sum([]byte(key + GUID)) //nolint:gosec // see the import
	return base64.StdEncoding.EncodeToString(h[:])
}

// Dial opens a ws:// or wss:// URL with extra request headers (for example Authorization).
func Dial(ctx context.Context, rawURL string, header http.Header) (*Conn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	host := u.Host
	switch u.Scheme {
	case "ws":
		if u.Port() == "" {
			host = net.JoinHostPort(u.Hostname(), "80")
		}
	case "wss":
		if u.Port() == "" {
			host = net.JoinHostPort(u.Hostname(), "443")
		}
	default:
		return nil, fmt.Errorf("ws: unsupported scheme %q", u.Scheme)
	}
	var d net.Dialer
	nc, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}
	if u.Scheme == "wss" {
		tc := tls.Client(nc, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
		if err := tc.HandshakeContext(ctx); err != nil {
			_ = nc.Close()
			return nil, err
		}
		nc = tc
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = nc.SetDeadline(dl)
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		_ = nc.Close()
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(raw)
	var b strings.Builder
	fmt.Fprintf(&b, "GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n", u.RequestURI(), u.Host)
	fmt.Fprintf(&b, "Sec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n", key)
	for k, vs := range header {
		for _, v := range vs {
			if strings.ContainsAny(k+v, "\r\n") {
				_ = nc.Close()
				return nil, errors.New("ws: header with a line break")
			}
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	b.WriteString("\r\n")
	if _, err := io.WriteString(nc, b.String()); err != nil {
		_ = nc.Close()
		return nil, err
	}
	br := bufio.NewReader(nc)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet, URL: u})
	if err != nil {
		_ = nc.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = nc.Close()
		return nil, fmt.Errorf("ws: handshake answered HTTP %d", resp.StatusCode)
	}
	if !strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") || resp.Header.Get("Sec-WebSocket-Accept") != AcceptKey(key) {
		_ = nc.Close()
		return nil, errors.New("ws: handshake not accepted")
	}
	_ = nc.SetDeadline(time.Time{})
	return &Conn{c: nc, br: br}, nil
}

// ReadMessage returns the next text or binary message, answering pings on the way. After a close frame it answers
// the close and returns ErrClosed.
func (c *Conn) ReadMessage() ([]byte, error) {
	var msg []byte
	started := false
	for {
		fin, op, payload, err := c.readFrame()
		if err != nil {
			return nil, err
		}
		switch op {
		case OpPing:
			if err := c.writeFrame(OpPong, payload); err != nil {
				return nil, err
			}
			continue
		case OpPong:
			continue
		case OpClose:
			_ = c.writeFrame(OpClose, payload)
			_ = c.c.Close()
			return nil, ErrClosed
		case OpText, OpBinary:
			if started {
				return nil, errors.New("ws: new message inside a fragmented one")
			}
			started = true
			msg = append(msg[:0], payload...)
		case OpContinuation:
			if !started {
				return nil, errors.New("ws: continuation without a message")
			}
			msg = append(msg, payload...)
		default:
			return nil, fmt.Errorf("ws: unknown opcode %#x", op)
		}
		if len(msg) > MaxMessage {
			return nil, errors.New("ws: message too large")
		}
		if fin {
			return msg, nil
		}
	}
}

func (c *Conn) readFrame() (fin bool, op byte, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(c.br, h[:]); err != nil {
		return
	}
	fin, op = h[0]&0x80 != 0, h[0]&0x0F
	if h[0]&0x70 != 0 {
		return false, 0, nil, errors.New("ws: reserved bits set")
	}
	masked := h[1]&0x80 != 0
	n := uint64(h[1] & 0x7F)
	switch n {
	case 126:
		var ext [2]byte
		if _, err = io.ReadFull(c.br, ext[:]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err = io.ReadFull(c.br, ext[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(ext[:])
	}
	if n > MaxMessage {
		return false, 0, nil, errors.New("ws: frame too large")
	}
	var mask [4]byte
	if masked { // servers must not mask (RFC 6455 §5.1); tolerated
		if _, err = io.ReadFull(c.br, mask[:]); err != nil {
			return
		}
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(c.br, payload); err != nil {
		return
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i%4]
		}
	}
	return fin, op, payload, nil
}

// writeFrame sends one masked frame (clients must mask, RFC 6455 §5.3).
func (c *Conn) writeFrame(op byte, payload []byte) error {
	if len(payload) > 125 && op >= OpClose {
		payload = payload[:125]
	}
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	buf := []byte{0x80 | op}
	switch n := len(payload); {
	case n < 126:
		buf = append(buf, 0x80|byte(n))
	case n <= 0xFFFF:
		buf = append(buf, 0x80|126, byte(n>>8), byte(n))
	default:
		buf = append(buf, 0x80|127)
		buf = binary.BigEndian.AppendUint64(buf, uint64(n))
	}
	buf = append(buf, mask[:]...)
	for i, b := range payload {
		buf = append(buf, b^mask[i%4])
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_ = c.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := c.c.Write(buf)
	return err
}

// Close sends a normal close frame and closes the connection.
func (c *Conn) Close() error {
	_ = c.writeFrame(OpClose, []byte{0x03, 0xE8}) // 1000 normal closure
	return c.c.Close()
}
