package gateway

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/patihash/owletly/telephony-gateway/internal/ari"
	"github.com/patihash/owletly/telephony-gateway/internal/speech"
)

// fakeAsterisk plays Asterisk and the customer's phone, as the softphone of deploy/voice/tests does: the customer's
// behaviour is written in the dialled number (the digits after +8801711, zeros dropped; 7 never answers, 8 is busy,
// 9 answers and stays silent, 4 hangs up after the first prompt; otherwise the keys pressed, one after each pause).
type fakeAsterisk struct {
	t       *testing.T
	media   func(sound string) ([]byte, error) // reads a prompt as Asterisk would
	playFor time.Duration                      // how long every prompt "plays"

	mu           sync.Mutex
	events       chan ari.Event
	streamErrs   int // Events fails this many times first
	originates   []ari.Originate
	plays        map[string][]string // channel → media played
	hangups      []string
	stopped      []string
	silences     int
	trunkMissing bool
	originateErr error
	calls        map[string]*fakeCall
	streams      []*fakeStream
}

type fakeCall struct {
	id      string
	keys    string
	gen     int         // bumped by every Play: a pause timer of an older prompt never presses
	idle    *time.Timer // the pause after a prompt, after which the customer presses the next key
	playing string
	gone    bool
}

func newFakeAsterisk(t *testing.T) *fakeAsterisk {
	return &fakeAsterisk{t: t, playFor: 20 * time.Millisecond, events: make(chan ari.Event, 1024), plays: map[string][]string{},
		calls: map[string]*fakeCall{}}
}

func (f *fakeAsterisk) emit(ev ari.Event) { f.events <- ev }

func (f *fakeAsterisk) Originate(_ context.Context, o ari.Originate) (ari.Channel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.originates = append(f.originates, o)
	if f.originateErr != nil {
		return ari.Channel{}, f.originateErr
	}
	number := strings.TrimSuffix(strings.TrimPrefix(o.Endpoint, "PJSIP/"), "@trunk")
	keys := ""
	if len(number) > 8 {
		keys = strings.ReplaceAll(number[8:], "0", "")
	}
	c := &fakeCall{id: o.ChannelID, keys: keys}
	f.calls[c.id] = c
	ch := &ari.Channel{ID: o.ChannelID, State: "Ringing"}
	go func() {
		f.emit(ari.Event{Type: ari.EvChannelStateChange, Channel: ch})
		switch {
		case strings.HasPrefix(keys, "7"): // rings until Asterisk's ring timeout: no answer (cause 19)
			time.Sleep(max(time.Duration(o.Timeout)*time.Second, 300*time.Millisecond))
			f.destroy(c, 19)
		case strings.HasPrefix(keys, "8"):
			f.destroy(c, 17)
		default:
			f.emit(ari.Event{Type: ari.EvStasisStart, Channel: &ari.Channel{ID: c.id, State: "Up"}})
		}
	}()
	return *ch, nil
}

func (f *fakeAsterisk) destroy(c *fakeCall, cause int) {
	f.mu.Lock()
	if c.gone {
		f.mu.Unlock()
		return
	}
	c.gone = true
	if c.idle != nil {
		c.idle.Stop()
	}
	f.mu.Unlock()
	f.emit(ari.Event{Type: ari.EvChannelHangup, Cause: cause, Channel: &ari.Channel{ID: c.id}})
	f.emit(ari.Event{Type: ari.EvStasisEnd, Channel: &ari.Channel{ID: c.id}})
	f.emit(ari.Event{Type: ari.EvChannelDestroyed, Cause: cause, Channel: &ari.Channel{ID: c.id}})
}

func (f *fakeAsterisk) Play(_ context.Context, channelID, playbackID string, media ...string) error {
	f.mu.Lock()
	c := f.calls[channelID]
	if c == nil || c.gone {
		f.mu.Unlock()
		return ari.ErrNotFound
	}
	f.plays[channelID] = append(f.plays[channelID], media...)
	if c.idle != nil {
		c.idle.Stop()
	}
	c.gen++
	gen := c.gen
	c.playing = playbackID
	n := len(f.plays[channelID])
	playFor := f.playFor
	f.mu.Unlock()
	for _, m := range media {
		b, err := f.media(strings.TrimPrefix(m, "sound:"))
		if err != nil || !strings.HasPrefix(string(b), "RIFF") {
			f.t.Errorf("media %s not readable: %v", m, err)
		}
	}
	go func() {
		time.Sleep(playFor)
		f.mu.Lock()
		if c.gone || c.gen != gen {
			f.mu.Unlock()
			return
		}
		c.playing = ""
		f.mu.Unlock()
		f.emit(ari.Event{Type: ari.EvPlaybackFinished, Playback: &ari.Playback{ID: playbackID, State: "done", TargetURI: "channel:" + channelID}})
		if strings.HasPrefix(c.keys, "4") && n == 1 { // hangs up after the first prompt
			f.destroy(c, 16)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if c.gen != gen || strings.HasPrefix(c.keys, "9") || c.keys == "" || strings.HasPrefix(c.keys, "4") {
			return
		}
		c.idle = time.AfterFunc(3*playFor, func() { // the line went quiet: the question was asked
			f.mu.Lock()
			if c.gone || c.gen != gen || c.keys == "" {
				f.mu.Unlock()
				return
			}
			k := c.keys[:1]
			c.keys = c.keys[1:]
			f.mu.Unlock()
			f.emit(ari.Event{Type: ari.EvChannelDtmf, Digit: k, Channel: &ari.Channel{ID: c.id}})
		})
	}()
	return nil
}

// counts are the originates and hangups so far.
func (f *fakeAsterisk) counts() (originates, hangups int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.originates), len(f.hangups)
}

func (f *fakeAsterisk) setPlayFor(d time.Duration) {
	f.mu.Lock()
	f.playFor = d
	f.mu.Unlock()
}

func (f *fakeAsterisk) StopPlayback(_ context.Context, playbackID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, playbackID)
	for _, c := range f.calls {
		if c.playing == playbackID {
			c.playing = ""
		}
	}
	return nil
}

func (f *fakeAsterisk) Silence(_ context.Context, channelID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.silences++
	if c := f.calls[channelID]; c == nil || c.gone {
		return ari.ErrNotFound
	}
	return nil
}

func (f *fakeAsterisk) Hangup(_ context.Context, channelID string) error {
	f.mu.Lock()
	f.hangups = append(f.hangups, channelID)
	c := f.calls[channelID]
	f.mu.Unlock()
	if c != nil {
		go f.destroy(c, 16)
	}
	return nil
}

func (f *fakeAsterisk) GetChannel(_ context.Context, id string) (ari.Channel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.calls[id]; c != nil && !c.gone {
		return ari.Channel{ID: id, State: "Up"}, nil
	}
	return ari.Channel{}, ari.ErrNotFound
}

func (f *fakeAsterisk) GetEndpoint(context.Context, string, string) (ari.Endpoint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.trunkMissing {
		return ari.Endpoint{}, ari.ErrNotFound
	}
	return ari.Endpoint{Technology: "PJSIP", Resource: "trunk", State: "online"}, nil
}

func (f *fakeAsterisk) Ping(context.Context) error { return nil }

func (f *fakeAsterisk) Events(context.Context) (Stream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.streamErrs > 0 {
		f.streamErrs--
		return nil, errors.New("connection refused")
	}
	s := &fakeStream{f: f, closed: make(chan struct{})}
	f.streams = append(f.streams, s)
	return s, nil
}

// drop cuts the current event stream (Asterisk restarted, the network blinked).
func (f *fakeAsterisk) drop() {
	f.mu.Lock()
	s := f.streams[len(f.streams)-1]
	f.mu.Unlock()
	s.Close()
}

// vanish forgets a channel without an event (it ended while the stream was down).
func (f *fakeAsterisk) vanish(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if c := f.calls[id]; c != nil {
		c.gone = true
		if c.idle != nil {
			c.idle.Stop()
		}
	}
}

type fakeStream struct {
	f      *fakeAsterisk
	once   sync.Once
	closed chan struct{}
}

func (s *fakeStream) Next() (ari.Event, error) {
	select {
	case ev := <-s.f.events:
		return ev, nil
	case <-s.closed:
		return ari.Event{}, io.EOF
	}
}

func (s *fakeStream) Close() error {
	s.once.Do(func() { close(s.closed) })
	return nil
}

// fakeTTS speaks every prompt as 0.1 s of a tone, and remembers what it was asked to say.
type fakeTTS struct {
	mu    sync.Mutex
	texts []string
	fail  bool
}

func (*fakeTTS) Name() string { return "fake" }

func (f *fakeTTS) Synthesize(_ context.Context, p speech.Prompt) ([]int16, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return nil, errors.New("no voice")
	}
	f.texts = append(f.texts, speech.PlainText(p))
	s := make([]int16, 800)
	for i := range s {
		s[i] = int16((i % 16) * 1000)
	}
	return s, nil
}

// harness is a gateway with the fake Asterisk, an HTTP server for its API and media, and a webhook receiver.
type harness struct {
	t     *testing.T
	gw    *Gateway
	ast   *fakeAsterisk
	tts   *fakeTTS
	api   *httptest.Server
	hooks *hookSink
	cfg   Config
	now   time.Time
	nowMu sync.Mutex
}

type hookSink struct {
	mu      sync.Mutex
	secret  string
	bodies  [][]byte
	fails   int // answer 500 this many times first
	status  int // when not 0, answer this status always
	srv     *httptest.Server
	arrived chan []byte
}

func newHookSink(secret string) *hookSink {
	h := &hookSink{secret: secret, arrived: make(chan []byte, 64)}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		h.mu.Lock()
		defer h.mu.Unlock()
		if r.Header.Get(SignatureHeader) != Sign(h.secret, b) || r.URL.Path != "/hooks/shield/telephony" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if h.status != 0 {
			w.WriteHeader(h.status)
			return
		}
		if h.fails > 0 {
			h.fails--
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		h.bodies = append(h.bodies, b)
		h.arrived <- b
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	return h
}

const (
	testKey    = "core-api-key-0123456789abcdef0123456789"
	testSecret = "webhook-secret-0123456789abcdef01234567"
)

func testConfig() Config {
	c := Defaults()
	c.APIKey, c.WebhookSecret, c.ARIPassword = testKey, testSecret, "ari-password-0123456789"
	c.Quiet = QuietHours{Loc: dhaka()} // off unless a test sets it
	c.RingTimeout, c.InputTimeout, c.MaxDuration, c.Drain = 300*time.Millisecond, 150*time.Millisecond, 20*time.Second, time.Second
	c.StateDir = ""
	return c
}

// withMedia gives a test configuration its own media directory.
func withMedia(t *testing.T, c *Config) { c.MediaDir = filepath.Join(t.TempDir(), "media") }

func newHarness(t *testing.T, mutate func(*Config)) *harness {
	t.Helper()
	cfg := testConfig()
	withMedia(t, &cfg)
	if mutate != nil {
		mutate(&cfg)
	}
	h := &harness{t: t, ast: newFakeAsterisk(t), tts: &fakeTTS{}, hooks: newHookSink(cfg.WebhookSecret), now: time.Date(2026, 12, 26, 6, 0, 0, 0, time.UTC)}
	t.Cleanup(h.hooks.srv.Close)
	store, err := OpenStore(cfg.StateDir, cfg.Retention, h.clock)
	if err != nil {
		t.Fatal(err)
	}
	h.start(cfg, store)
	return h
}

func (h *harness) start(cfg Config, store *Store) {
	h.t.Helper()
	h.cfg = cfg
	h.ast.media = func(sound string) ([]byte, error) {
		if !strings.HasPrefix(sound, cfg.MediaDir+"/") {
			return nil, errors.New("outside the media directory")
		}
		return os.ReadFile(sound + ".wav")
	}
	gw, err := New(cfg, Options{Engine: h.ast, TTS: h.tts, Store: store, Now: h.clock, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		h.t.Fatal(err)
	}
	gw.webhookBackoff = []time.Duration{20 * time.Millisecond, 20 * time.Millisecond, 20 * time.Millisecond}
	api := httptest.NewServer(gw.Handler())
	h.gw, h.api = gw, api
	if err := gw.Start(context.Background()); err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { gw.Stop(); api.Close() })
	h.eventually("the event stream connects", gw.Ready)
}

func (h *harness) clock() time.Time {
	h.nowMu.Lock()
	defer h.nowMu.Unlock()
	return h.now
}

func (h *harness) setNow(t time.Time) {
	h.nowMu.Lock()
	h.now = t
	h.nowMu.Unlock()
}

func (h *harness) eventually(what string, ok func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
