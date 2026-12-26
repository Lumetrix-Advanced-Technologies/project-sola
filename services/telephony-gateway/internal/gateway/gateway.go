package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/patihash/owletly/telephony-gateway/internal/ari"
	"github.com/patihash/owletly/telephony-gateway/internal/speech"
)

// Engine is the SIP engine as the gateway uses it (Asterisk's ARI; a fake in the tests).
type Engine interface {
	Originate(ctx context.Context, o ari.Originate) (ari.Channel, error)
	Play(ctx context.Context, channelID, playbackID string, media ...string) error
	StopPlayback(ctx context.Context, playbackID string) error
	Silence(ctx context.Context, channelID string) error
	Hangup(ctx context.Context, channelID string) error
	GetChannel(ctx context.Context, channelID string) (ari.Channel, error)
	GetEndpoint(ctx context.Context, tech, resource string) (ari.Endpoint, error)
	Ping(ctx context.Context) error
	Events(ctx context.Context) (Stream, error)
}

// Stream is an open event stream.
type Stream interface {
	Next() (ari.Event, error)
	Close() error
}

// ARIEngine adapts an ari.Client.
type ARIEngine struct{ *ari.Client }

// Events implements Engine.
func (e ARIEngine) Events(ctx context.Context) (Stream, error) { return e.Client.Events(ctx) }

// Gateway is the service.
type Gateway struct {
	cfg   Config
	eng   Engine
	tts   speech.Synth
	store *Store
	log   *slog.Logger
	now   func() time.Time
	hc    *http.Client // webhooks

	admit    sync.Mutex // one admission at a time: idempotency, caps and creation are one step
	mu       sync.Mutex
	active   map[string]*run // by call id (= the Asterisk channel id)
	ready    atomic.Bool
	stopping atomic.Bool

	ctx    context.Context
	cancel context.CancelFunc
	calls  sync.WaitGroup
	bg     sync.WaitGroup
	// webhookBackoff is the wait before each retry of a webhook (tests shorten it).
	webhookBackoff []time.Duration
}

// Options are the gateway's collaborators.
type Options struct {
	Engine Engine
	TTS    speech.Synth
	Store  *Store
	Log    *slog.Logger
	Now    func() time.Time
	HTTP   *http.Client
}

// New builds a gateway.
func New(cfg Config, o Options) (*Gateway, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if o.Engine == nil || o.TTS == nil || o.Store == nil {
		return nil, errors.New("gateway: engine, speech and store are required")
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.HTTP == nil {
		o.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	return &Gateway{cfg: cfg, eng: o.Engine, tts: o.TTS, store: o.Store, log: o.Log, now: o.Now, hc: o.HTTP,
		active:         map[string]*run{},
		webhookBackoff: []time.Duration{2 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute}}, nil
}

// Start recovers the store (calls a restart interrupted end as failed; undelivered webhooks are sent again), then
// keeps the ARI event stream open until ctx ends.
func (g *Gateway) Start(ctx context.Context) error {
	if err := g.clearMedia(); err != nil {
		return fmt.Errorf("voice: media directory %s: %w", g.cfg.MediaDir, err)
	}
	g.ctx, g.cancel = context.WithCancel(ctx)
	for _, r := range g.store.list(func(r *record) bool { return !Final(r.Call.Status) }) {
		_ = g.eng.Hangup(g.ctx, r.Call.ID) // the channel of a call cut by a restart, if Asterisk still has it
		g.finish(r.Call.ID, nil, StatusFailed, "", "gateway_restart", 0)
	}
	for _, r := range g.store.list(func(r *record) bool {
		return Final(r.Call.Status) && r.Request.CallbackURL != "" && r.Webhook.DeliveredAt == nil && !r.Webhook.GaveUp
	}) {
		g.deliverAsync(r.Call.ID)
	}
	g.bg.Add(2)
	go func() { defer g.bg.Done(); g.eventLoop() }()
	go func() { defer g.bg.Done(); g.housekeeping() }()
	return nil
}

// Stop refuses new calls, waits up to the drain time for calls in progress, then cuts the rest.
func (g *Gateway) Stop() {
	g.stopping.Store(true)
	done := make(chan struct{})
	go func() { g.calls.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(g.cfg.Drain):
	}
	g.cancel()
	g.calls.Wait()
	g.bg.Wait()
}

// Ready reports whether ARI's event stream is connected (no call can be placed without it).
func (g *Gateway) Ready() bool { return g.ready.Load() }

func (g *Gateway) eventLoop() {
	backoff := 500 * time.Millisecond
	for g.ctx.Err() == nil {
		st, err := g.eng.Events(g.ctx)
		if err != nil {
			g.ready.Store(false)
			g.log.Warn("voice: ARI event stream unavailable", "err", err)
			select {
			case <-g.ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, 10*time.Second)
			continue
		}
		backoff = 500 * time.Millisecond
		g.ready.Store(true)
		g.log.Info("voice: ARI event stream connected")
		g.resync()
		stop := context.AfterFunc(g.ctx, func() { _ = st.Close() })
		for {
			ev, err := st.Next()
			if err != nil {
				break
			}
			g.dispatch(ev)
		}
		stop()
		_ = st.Close()
		g.ready.Store(false)
	}
}

// resync: events missed while the stream was down. A call whose channel is gone ends as if it had hung up.
func (g *Gateway) resync() {
	g.mu.Lock()
	runs := make([]*run, 0, len(g.active))
	for _, r := range g.active {
		runs = append(runs, r)
	}
	g.mu.Unlock()
	for _, r := range runs {
		if !r.originated.Load() {
			continue
		}
		if _, err := g.eng.GetChannel(g.ctx, r.id); errors.Is(err, ari.ErrNotFound) {
			r.deliver(ari.Event{Type: ari.EvChannelDestroyed, Channel: &ari.Channel{ID: r.id}})
		}
	}
}

func (g *Gateway) dispatch(ev ari.Event) {
	id := ev.ChannelID()
	g.mu.Lock()
	r := g.active[id]
	g.mu.Unlock()
	if r == nil {
		if g.cfg.LogVerbose {
			g.log.Debug("voice: event for no active call", "type", ev.Type, "channel", id)
		}
		return
	}
	r.deliver(ev)
}

func (g *Gateway) housekeeping() {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if n := g.store.purge(); n > 0 {
			g.log.Info("voice: call records past their retention removed", "count", n)
		}
		select {
		case <-g.ctx.Done():
			return
		case <-t.C:
		}
	}
}

// --- media -----------------------------------------------------------------------------------------------------

func newToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// putMedia writes a prompt's WAV into the media directory and returns its token and the sound Asterisk plays
// (the path without its extension: Asterisk picks the format by the file it finds). Asterisk mounts the directory
// read-only; nothing else can read it, and a prompt is removed when its call ends.
func (g *Gateway) putMedia(wav []byte) (token, sound string, err error) {
	token = newToken()
	path := filepath.Join(g.cfg.MediaDir, token+".wav")
	if err := os.WriteFile(path, wav, 0o644); err != nil { // world-readable: Asterisk runs as another user
		return "", "", err
	}
	return token, strings.TrimSuffix(path, ".wav"), nil
}

func (g *Gateway) dropMedia(tokens []string) {
	for _, t := range tokens {
		if err := os.Remove(filepath.Join(g.cfg.MediaDir, t+".wav")); err != nil && !errors.Is(err, os.ErrNotExist) {
			g.log.Warn("voice: a prompt could not be removed", "err", err)
		}
	}
}

// clearMedia removes every prompt left by a previous process (its calls ended with the restart).
func (g *Gateway) clearMedia() error {
	if err := os.MkdirAll(g.cfg.MediaDir, 0o755); err != nil {
		return err
	}
	files, _ := filepath.Glob(filepath.Join(g.cfg.MediaDir, "*.wav"))
	for _, f := range files {
		_ = os.Remove(f)
	}
	return nil
}

func newCallID() string { return "ovc-" + newToken() }

// endpoint is the dial string of a number on the trunk.
func (g *Gateway) endpoint(to string) string {
	dial := to
	if g.cfg.DialFormat == "national" && strings.HasPrefix(to, "+880") {
		dial = "0" + strings.TrimPrefix(to, "+880")
	}
	return "PJSIP/" + dial + "@" + g.cfg.Trunk
}
