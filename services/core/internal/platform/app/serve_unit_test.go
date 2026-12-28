package app

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/patihash/owletly/core/internal/platform/config"
	"github.com/patihash/owletly/core/internal/platform/httpx"
	"github.com/patihash/owletly/core/internal/platform/sysinfo"
	"github.com/patihash/owletly/core/internal/platform/telemetry"
)

// serveApp is an App with just what ServeHTTP needs (no database): the probes, the metrics and a router with Root and
// one application route.
func serveApp(t *testing.T, cfg config.Config) *App {
	t.Helper()
	cfg.HTTPAddr = "127.0.0.1:0"
	if cfg.ShutdownTimeout == 0 {
		cfg.ShutdownTimeout = 5 * time.Second
	}
	a := &App{Config: cfg, Role: RoleAPI, Log: slog.New(slog.DiscardHandler), Metrics: telemetry.New(),
		System: sysinfo.New(sysinfo.Info{Version: "test", Env: "test", Role: RoleAPI}), inited: true}
	r := chi.NewRouter()
	a.Root(r)
	r.Get("/v1/thing", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "thing") })
	a.handler = r
	return a
}

// start runs ServeHTTP and returns the listeners' addresses, the cancel func (SIGTERM) and a channel with ServeHTTP's
// result (read it at most once; the cleanup waits for ServeHTTP to return either way).
func start(t *testing.T, a *App) (map[string]string, context.CancelFunc, <-chan error) {
	t.Helper()
	addrs := make(chan map[string]string, 1)
	a.listening = func(m map[string]string) { addrs <- m }
	ctx, cancel := context.WithCancel(context.Background())
	done, result := make(chan struct{}), make(chan error, 1)
	go func() {
		result <- a.ServeHTTP(ctx)
		close(done)
	}()
	select {
	case m := <-addrs:
		t.Cleanup(func() {
			cancel()
			<-done
		})
		return m, cancel, result
	case <-done:
		t.Fatalf("ServeHTTP: %v", <-result)
	case <-time.After(5 * time.Second):
		t.Fatal("ServeHTTP did not listen")
	}
	return nil, nil, nil
}

func get(t *testing.T, addr, path string) (int, string) {
	t.Helper()
	c := &http.Client{Timeout: 3 * time.Second}
	res, err := c.Get("http://" + addr + path)
	if err != nil {
		return 0, err.Error()
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// EDGE-5 (hosting-topology.md): with OWLETLY_ADMIN_ADDR, /readyz and /metrics are served only on the admin listener; the
// public listener keeps /healthz (an external load balancer's liveness check) and the API.
func TestAdminListenerServesTheProbes(t *testing.T) {
	a := serveApp(t, config.Config{AdminAddr: "127.0.0.1:0"})
	addrs, _, _ := start(t, a)
	pub, adm := addrs["http"], addrs["admin"]
	if pub == "" || adm == "" || pub == adm {
		t.Fatalf("listeners %v", addrs)
	}
	for _, c := range []struct {
		addr, path string
		want       int
	}{
		{pub, "/healthz", 200}, {pub, "/v1/thing", 200}, {pub, "/readyz", 404}, {pub, "/metrics", 404},
		{adm, "/healthz", 200}, {adm, "/readyz", 200}, {adm, "/metrics", 200}, {adm, "/v1/thing", 404},
	} {
		if code, body := get(t, c.addr, c.path); code != c.want {
			t.Errorf("%s%s: %d %s, want %d", c.addr, c.path, code, body, c.want)
		}
	}
	if _, body := get(t, adm, "/metrics"); !strings.Contains(body, "go_goroutines") {
		t.Errorf("admin /metrics is not the Prometheus registry: %.200s", body)
	}
}

// Unset (the default), everything stays on the one listener, as before.
func TestWithoutAdminAddrTheProbesStayOnTheListener(t *testing.T) {
	a := serveApp(t, config.Config{})
	addrs, _, _ := start(t, a)
	if len(addrs) != 1 {
		t.Fatalf("listeners %v, want the public one only", addrs)
	}
	for _, p := range []string{"/healthz", "/readyz", "/metrics", "/v1/thing"} {
		if code, body := get(t, addrs["http"], p); code != 200 {
			t.Errorf("%s: %d %s", p, code, body)
		}
	}
}

// EDGE-11: on SIGTERM /readyz answers 503 "draining" for OWLETLY_DRAIN_DELAY while requests are still served; then
// the listeners close and ServeHTTP returns cleanly.
func TestShutdownDrainsBeforeClosing(t *testing.T) {
	const delay = 600 * time.Millisecond
	a := serveApp(t, config.Config{AdminAddr: "127.0.0.1:0", DrainDelay: delay})
	addrs, cancel, done := start(t, a)
	if code, _ := get(t, addrs["admin"], "/readyz"); code != 200 {
		t.Fatalf("ready before the shutdown: %d", code)
	}
	began := time.Now()
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for !a.Draining() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	code, body := get(t, addrs["admin"], "/readyz")
	if code != 503 || !strings.Contains(body, `"status":"draining"`) {
		t.Fatalf("/readyz while draining: %d %s", code, body)
	}
	if code, _ := get(t, addrs["http"], "/v1/thing"); code != 200 {
		t.Fatalf("a request while draining: %d", code)
	}
	if code, _ := get(t, addrs["http"], "/healthz"); code != 200 {
		t.Fatalf("liveness while draining: %d", code)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeHTTP: %v", err)
		}
		if el := time.Since(began); el < delay {
			t.Fatalf("shut down after %s, before the drain delay %s", el, delay)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeHTTP did not return after the drain")
	}
	if code, _ := get(t, addrs["http"], "/healthz"); code != 0 {
		t.Fatalf("the listener still answers after the shutdown: %d", code)
	}
}

// Without a drain delay the shutdown starts at once, as before, and /readyz never claimed readiness meanwhile.
func TestShutdownWithoutDrainDelay(t *testing.T) {
	a := serveApp(t, config.Config{})
	_, cancel, done := start(t, a)
	began := time.Now()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeHTTP: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ServeHTTP did not return")
	}
	if el := time.Since(began); el > time.Second {
		t.Fatalf("took %s without a drain delay", el)
	}
	if !a.Draining() {
		t.Fatal("not marked draining")
	}
}

// A port that is taken fails ServeHTTP at once (before, ListenAndServe failed in a goroutine).
func TestAdminListenerPortInUse(t *testing.T) {
	a := serveApp(t, config.Config{AdminAddr: "127.0.0.1:0"})
	addrs, _, _ := start(t, a)
	b := serveApp(t, config.Config{AdminAddr: addrs["admin"]})
	err := b.ServeHTTP(context.Background())
	if err == nil || !strings.Contains(err.Error(), "admin listener") {
		t.Fatalf("ServeHTTP on a taken admin port: %v", err)
	}
}

// config and httpx agree on the client-IP headers (config validates OWLETLY_CLIENT_IP_HEADER, httpx reads it).
func TestClientIPHeadersAgree(t *testing.T) {
	if !slices.Equal(config.ClientIPHeaders, httpx.ClientIPHeaders) {
		t.Fatalf("config %v, httpx %v", config.ClientIPHeaders, httpx.ClientIPHeaders)
	}
}
