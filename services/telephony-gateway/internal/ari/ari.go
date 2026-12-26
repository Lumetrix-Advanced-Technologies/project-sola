// Package ari is the small part of Asterisk's REST Interface the voice gateway uses: originate a call into the
// gateway's Stasis application, play audio on it, hang it up, and read the application's event stream (channel
// state, DTMF, playback, hangup). Asterisk 22 LTS; https://docs.asterisk.org/Configuration/Interfaces/Asterisk-REST-Interface-ARI/
package ari

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/patihash/owletly/telephony-gateway/internal/ws"
)

// ErrNotFound is a 404 from ARI (no such channel, playback or endpoint).
var ErrNotFound = errors.New("ari: not found")

// Client talks to one Asterisk.
type Client struct {
	base *url.URL // http://voice-asterisk:8088
	user string
	pass string
	app  string
	http *http.Client
}

// New builds a client for the Stasis application app.
func New(baseURL, user, pass, app string, hc *http.Client) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("ari: base URL must be http(s)://host:port, not %q", baseURL)
	}
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	return &Client{base: u, user: user, pass: pass, app: app, http: hc}, nil
}

// App is the Stasis application name.
func (c *Client) App() string { return c.app }

// Channel is the part of an ARI channel the gateway reads.
type Channel struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"` // Down, Ringing, Up, ...
}

// Playback is the part of an ARI playback the gateway reads.
type Playback struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	TargetURI string `json:"target_uri"` // channel:<id>
}

// Event is one message of the event stream.
type Event struct {
	Type        string    `json:"type"`
	Application string    `json:"application"`
	Channel     *Channel  `json:"channel,omitempty"`
	Playback    *Playback `json:"playback,omitempty"`
	Digit       string    `json:"digit,omitempty"`
	Cause       int       `json:"cause,omitempty"`
	CauseTxt    string    `json:"cause_txt,omitempty"`
	Args        []string  `json:"args,omitempty"`
}

// Event types the gateway acts on.
const (
	EvStasisStart        = "StasisStart"
	EvStasisEnd          = "StasisEnd"
	EvChannelStateChange = "ChannelStateChange"
	EvChannelDtmf        = "ChannelDtmfReceived"
	EvChannelHangup      = "ChannelHangupRequest"
	EvChannelDestroyed   = "ChannelDestroyed"
	EvPlaybackStarted    = "PlaybackStarted"
	EvPlaybackFinished   = "PlaybackFinished"
)

// ChannelID is the channel an event is about: its channel, or the channel a playback targets.
func (e Event) ChannelID() string {
	if e.Channel != nil {
		return e.Channel.ID
	}
	if e.Playback != nil {
		return strings.TrimPrefix(e.Playback.TargetURI, "channel:")
	}
	return ""
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values, body any, out any) error {
	u := *c.base
	u.Path = c.base.Path + "/ari" + path
	u.RawQuery = q.Encode()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.user, c.pass)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("ari: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode >= 300:
		return fmt.Errorf("ari: %s %s: HTTP %d: %s", method, path, resp.StatusCode, firstLine(raw))
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func firstLine(b []byte) string {
	s := strings.TrimSpace(string(b))
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// Originate is POST /channels: dial endpoint and, once it answers, hand the channel to the Stasis application.
type Originate struct {
	ChannelID string            // the gateway's own id, so every event of the call names it
	Endpoint  string            // PJSIP/<number>@trunk
	CallerID  string            // "" = the trunk's default
	Timeout   int               // seconds of ringing before Asterisk gives up
	AppArgs   string            // passed back in StasisStart
	Variables map[string]string // channel variables and functions set at creation (TIMEOUT(absolute))
}

// Originate places the call.
func (c *Client) Originate(ctx context.Context, o Originate) (Channel, error) {
	q := url.Values{"endpoint": {o.Endpoint}, "app": {c.app}, "channelId": {o.ChannelID}, "timeout": {strconv.Itoa(o.Timeout)}}
	if o.AppArgs != "" {
		q.Set("appArgs", o.AppArgs)
	}
	if o.CallerID != "" {
		q.Set("callerId", o.CallerID)
	}
	var body any
	if len(o.Variables) > 0 {
		body = map[string]any{"variables": o.Variables}
	}
	var ch Channel
	err := c.do(ctx, http.MethodPost, "/channels", q, body, &ch)
	return ch, err
}

// Play starts playing media (sound:<uri>, ...) on a channel under playbackID.
func (c *Client) Play(ctx context.Context, channelID, playbackID string, media ...string) error {
	q := url.Values{"media": {strings.Join(media, ",")}, "playbackId": {playbackID}}
	return c.do(ctx, http.MethodPost, "/channels/"+url.PathEscape(channelID)+"/play", q, nil, nil)
}

// Silence plays line silence on a channel until the next playback (which suspends it): RTP keeps flowing while the
// gateway waits for a key, so NAT bindings and the far end's media timers stay alive.
func (c *Client) Silence(ctx context.Context, channelID string) error {
	return c.do(ctx, http.MethodPost, "/channels/"+url.PathEscape(channelID)+"/silence", nil, nil, nil)
}

// StopPlayback stops a playback (barge-in); a playback that already finished is not an error.
func (c *Client) StopPlayback(ctx context.Context, playbackID string) error {
	err := c.do(ctx, http.MethodDelete, "/playbacks/"+url.PathEscape(playbackID), nil, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// Hangup hangs a channel up (normal clearing); a channel already gone is not an error.
func (c *Client) Hangup(ctx context.Context, channelID string) error {
	err := c.do(ctx, http.MethodDelete, "/channels/"+url.PathEscape(channelID), url.Values{"reason": {"normal"}}, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// GetChannel reads a channel (ErrNotFound once it is gone).
func (c *Client) GetChannel(ctx context.Context, channelID string) (Channel, error) {
	var ch Channel
	err := c.do(ctx, http.MethodGet, "/channels/"+url.PathEscape(channelID), nil, nil, &ch)
	return ch, err
}

// Endpoint is the part of an ARI endpoint the gateway reads.
type Endpoint struct {
	Technology string `json:"technology"`
	Resource   string `json:"resource"`
	State      string `json:"state"` // online, offline, unknown
}

// GetEndpoint reads tech/resource (PJSIP/trunk): ErrNotFound when it is not configured.
func (c *Client) GetEndpoint(ctx context.Context, tech, resource string) (Endpoint, error) {
	var e Endpoint
	err := c.do(ctx, http.MethodGet, "/endpoints/"+url.PathEscape(tech)+"/"+url.PathEscape(resource), nil, nil, &e)
	return e, err
}

// Ping reads /asterisk/ping (Asterisk is up and ARI answers).
func (c *Client) Ping(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/asterisk/ping", nil, nil, nil)
}

// Events opens the application's event stream.
func (c *Client) Events(ctx context.Context) (*EventStream, error) {
	u := *c.base
	u.Scheme = map[string]string{"http": "ws", "https": "wss"}[c.base.Scheme]
	u.Path = c.base.Path + "/ari/events"
	u.RawQuery = url.Values{"app": {c.app}, "subscribeAll": {"false"}}.Encode()
	req, _ := http.NewRequest(http.MethodGet, "http://x", nil)
	req.SetBasicAuth(c.user, c.pass)
	conn, err := ws.Dial(ctx, u.String(), http.Header{"Authorization": {req.Header.Get("Authorization")}})
	if err != nil {
		return nil, fmt.Errorf("ari: events: %w", err)
	}
	return &EventStream{c: conn}, nil
}

// EventStream is an open event stream.
type EventStream struct{ c *ws.Conn }

// Next returns the next event.
func (s *EventStream) Next() (Event, error) {
	for {
		raw, err := s.c.ReadMessage()
		if err != nil {
			return Event{}, err
		}
		var ev Event
		if err := json.Unmarshal(raw, &ev); err != nil || ev.Type == "" {
			continue // not an event: ignored
		}
		return ev, nil
	}
}

// Close closes the stream.
func (s *EventStream) Close() error { return s.c.Close() }
