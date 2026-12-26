package ws_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/patihash/owletly/telephony-gateway/internal/ws"
	"github.com/patihash/owletly/telephony-gateway/internal/ws/wstest"
)

func TestAcceptKeyIsRFC6455s(t *testing.T) {
	// RFC 6455 §1.3's worked example
	if got := ws.AcceptKey("dGhlIHNhbXBsZSBub25jZQ=="); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("accept %q", got)
	}
}

// The client reads text messages (small, 16-bit and 64-bit lengths, fragmented), answers a ping with a masked pong
// carrying the same payload, and returns ErrClosed after answering the server's close.
func TestClientReadsFramesAnswersPingsAndClose(t *testing.T) {
	big := bytes.Repeat([]byte("a"), 70_000)
	mid := bytes.Repeat([]byte("b"), 300)
	pong := make(chan []byte, 1)
	closed := make(chan []byte, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Basic dTpw" || r.URL.Query().Get("app") != "owletly-voice" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		c, err := wstest.Upgrade(w, r)
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.WriteText([]byte(`{"type":"StasisStart"}`))
		_ = c.WriteText(mid)
		_ = c.WriteText(big)
		_ = c.WriteFrame(false, ws.OpText, []byte("frag-"))
		_ = c.WriteFrame(true, ws.OpPing, []byte("hb"))
		_ = c.WriteFrame(true, ws.OpContinuation, []byte("ment"))
		op, p, masked, err := c.ReadFrame()
		if err == nil && op == ws.OpPong && masked {
			pong <- p
		}
		_ = c.WriteFrame(true, ws.OpClose, []byte{0x03, 0xE8})
		if op, p, masked, err := c.ReadFrame(); err == nil && op == ws.OpClose && masked {
			closed <- p
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ari/events?app=owletly-voice"
	if _, err := ws.Dial(ctx, url, nil); err == nil {
		t.Fatal("a refused handshake must fail")
	}
	c, err := ws.Dial(ctx, url, http.Header{"Authorization": {"Basic dTpw"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range [][]byte{[]byte(`{"type":"StasisStart"}`), mid, big, []byte("frag-ment")} {
		got, err := c.ReadMessage()
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("message of %d bytes: got %d bytes, %v", len(want), len(got), err)
		}
	}
	if _, err := c.ReadMessage(); !errors.Is(err, ws.ErrClosed) {
		t.Fatalf("after the close frame: %v", err)
	}
	if p := <-pong; string(p) != "hb" {
		t.Fatalf("pong payload %q", p)
	}
	if p := <-closed; !bytes.Equal(p, []byte{0x03, 0xE8}) {
		t.Fatalf("close payload %v", p)
	}
}

func TestDialRefusesBadInput(t *testing.T) {
	ctx := context.Background()
	if _, err := ws.Dial(ctx, "http://127.0.0.1:1/x", nil); err == nil {
		t.Fatal("http scheme accepted")
	}
	if _, err := ws.Dial(ctx, "ws://127.0.0.1:1/x", http.Header{"X": {"a\r\nInjected: 1"}}); err == nil {
		t.Fatal("unreachable or injected header accepted")
	}
	// a server that is not a websocket server
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	defer srv.Close()
	if _, err := ws.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil); err == nil {
		t.Fatal("HTTP 200 accepted as a handshake")
	}
}
