package ikit

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/platform/clock"
)

func TestConfigDefaults(t *testing.T) {
	if _, ok := (Config{}).ClockOrReal().(clock.Real); !ok {
		t.Fatal("no clock: want the real one")
	}
	fixed := clock.NewFixed(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if got := (Config{Clock: fixed}).ClockOrReal(); got != fixed {
		t.Fatalf("set clock replaced: %v", got)
	}
	if got := (Config{}).NameOr(SimulatorName); got != SimulatorName {
		t.Fatalf("no name: %q", got)
	}
	if got := (Config{Name: "pathao"}).NameOr(SimulatorName); got != "pathao" {
		t.Fatalf("set name replaced: %q", got)
	}
}

func TestFailuresSet(t *testing.T) {
	f := Failures{}
	boom := errors.New("boom")
	f.Set("create", boom)
	if f["create"] != boom {
		t.Fatalf("set: %v", f)
	}
	f.Set("create", nil)
	if _, ok := f["create"]; ok || len(f) != 0 {
		t.Fatalf("cleared: %v", f)
	}
}

func TestNewJSONRequest(t *testing.T) {
	req, err := NewJSONRequest(context.Background(), "POST", "https://example.test/x", map[string]int{"a": 1})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(req.Body)
	if string(b) != `{"a":1}` || req.Header.Get("Content-Type") != "application/json" || req.Method != "POST" {
		t.Fatalf("with a body: %s %q %s", b, req.Header.Get("Content-Type"), req.Method)
	}
	req, err = NewJSONRequest(context.Background(), "GET", "https://example.test/x", nil)
	if err != nil || req.Body != nil || req.Header.Get("Content-Type") != "" {
		t.Fatalf("without: %v %v %q", err, req.Body, req.Header.Get("Content-Type"))
	}
	if _, err := NewJSONRequest(context.Background(), "POST", "https://example.test/x", func() {}); err == nil {
		t.Fatal("a value JSON cannot encode was sent")
	}
}

func TestSignedJSON(t *testing.T) {
	body, h := SignedJSON("s3cret", map[string]string{"id": "c1"})
	if string(body) != `{"id":"c1"}` || h.Get("Content-Type") != "application/json" || h.Get(SignatureHeader) != "sha256="+SignHex("s3cret", body) {
		t.Fatalf("signed: %s %v", body, h)
	}
	if _, h := SignedJSON("", 1); h.Get(SignatureHeader) != "" {
		t.Fatalf("no secret, no signature: %v", h)
	}
}
