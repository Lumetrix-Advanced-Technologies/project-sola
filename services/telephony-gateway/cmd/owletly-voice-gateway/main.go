// Command owletly-voice-gateway is Owletly's telephony gateway: the HTTP service owletly-core's telephony "gateway"
// adapter calls to place Bengali confirmation calls, driving Asterisk over ARI (services/telephony-gateway/README.md,
// kb/runbooks/voice.md).
//
//	owletly-voice-gateway            serve (configuration from the environment, internal/gateway/config.go)
//	owletly-voice-gateway check      validate the configuration and exit
//	owletly-voice-gateway health     GET /healthz on the local listener (the container's health check)
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/patihash/owletly/telephony-gateway/internal/ari"
	"github.com/patihash/owletly/telephony-gateway/internal/gateway"
	"github.com/patihash/owletly/telephony-gateway/internal/speech"
)

var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "owletly-voice-gateway:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cfg, err := gateway.FromEnv(os.LookupEnv)
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "health":
		return health(cfg.Listen)
	case "check":
		if err == nil {
			fmt.Println("configuration ok")
		}
		return err
	case "", "serve":
	default:
		return fmt.Errorf("unknown command %q (serve, check, health)", cmd)
	}
	if err != nil {
		return err
	}
	level := slog.LevelInfo
	if cfg.LogVerbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})).With("service", "owletly-voice-gateway")

	client, err := ari.New(cfg.ARIURL, cfg.ARIUser, cfg.ARIPassword, cfg.App, nil)
	if err != nil {
		return err
	}
	tts, err := speech.FromNames(cfg.TTS, speech.Brain{URL: cfg.BrainURL, APIKey: cfg.BrainKey, Voice: cfg.BrainVoice}, speech.Espeak{Bin: cfg.EspeakBin})
	if err != nil {
		return err
	}
	store, err := gateway.OpenStore(cfg.StateDir, cfg.Retention, time.Now)
	if err != nil {
		return err
	}
	gw, err := gateway.New(cfg, gateway.Options{Engine: gateway.ARIEngine{Client: client}, TTS: tts, Store: store, Log: log})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := gw.Start(context.Background()); err != nil {
		return err
	}

	srv := &http.Server{Addr: cfg.Listen, Handler: gw.Handler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 32 << 10}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("voice gateway listening", "version", version, "addr", cfg.Listen, "tts", tts.Name(), "quiet_hours", cfg.Quiet.String(),
		"allowed_prefixes", cfg.AllowedPrefixes, "max_duration_s", int(cfg.MaxDuration.Seconds()))
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("voice gateway stopping: no new calls, waiting for the calls in progress", "drain_s", int(cfg.Drain.Seconds()))
	gw.Stop() // the API keeps answering polls (GET /calls) while calls drain
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func health(listen string) error {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	c := &http.Client{Timeout: 2 * time.Second}
	resp, err := c.Get("http://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz: HTTP %d", resp.StatusCode)
	}
	return nil
}
