package ikit

import (
	"errors"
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

func TestSignedJSON(t *testing.T) {
	body, h := SignedJSON("s3cret", map[string]string{"id": "c1"})
	if string(body) != `{"id":"c1"}` || h.Get("Content-Type") != "application/json" || h.Get(SignatureHeader) != "sha256="+SignHex("s3cret", body) {
		t.Fatalf("signed: %s %v", body, h)
	}
	if _, h := SignedJSON("", 1); h.Get(SignatureHeader) != "" {
		t.Fatalf("no secret, no signature: %v", h)
	}
}
