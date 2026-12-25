package gateway

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/patihash/owletly/telephony-gateway/internal/ari"
	"github.com/patihash/owletly/telephony-gateway/internal/speech"
)

var (
	errHangup   = errors.New("the customer hung up")
	errDeadline = errors.New("maximum call duration reached")
)

// linearKeys are the keys of a plain list of turns (owletly-core's heuristic script and its fallback: "press 1 to
// confirm, press 2 to cancel, or press 3 to speak to a representative"): the same keys as owletly-brain's structured
// script (1 yes, 2 no, 3 a person; BUG-1508), so a customer's 3 means one thing whichever script the call read.
var linearKeys = map[string]string{"1": OutcomeConfirmed, "2": OutcomeDeclined, "3": OutcomeAgent}

// thanks closes a plain list of turns once the customer answered.
var thanks = map[string]string{"bn": "ধন্যবাদ।", "en": "Thank you."}

type prompt struct {
	token   string
	sound   string // the file Asterisk plays (sound:<path>)
	seconds float64
}

// run is one call in progress. Its goroutine owns everything here but events (fed by the dispatcher).
type run struct {
	g          *Gateway
	id         string
	req        CallRequest
	maxDur     time.Duration
	events     chan ari.Event
	originated atomic.Bool
	closeOnce  sync.Once
	done       chan struct{}

	prompts  map[string]prompt
	seq      int
	gone     bool // the channel is destroyed (no hangup needed)
	cause    int
	digits   strings.Builder
	played   []string
	spoken   float64
	tts      string // the providers that spoke the prompts
	answered time.Time
	callCtx  context.Context // ends at the maximum duration
}

func (r *run) deliver(ev ari.Event) {
	select {
	case r.events <- ev:
	case <-r.done:
	default:
		r.g.log.Warn("voice: event queue full, event dropped", "call", r.id, "type", ev.Type)
	}
}

// start launches a call admitted by POST /calls.
func (g *Gateway) start(rec record) {
	maxDur := g.cfg.MaxDuration
	if s := rec.Request.MaxDurationSec; s > 0 && time.Duration(s)*time.Second < maxDur {
		maxDur = max(time.Duration(s)*time.Second, 20*time.Second)
	}
	r := &run{g: g, id: rec.Call.ID, req: rec.Request, maxDur: maxDur, events: make(chan ari.Event, 256), done: make(chan struct{}),
		prompts: map[string]prompt{}}
	g.mu.Lock()
	g.active[r.id] = r
	g.mu.Unlock()
	g.calls.Add(1)
	go func() {
		defer g.calls.Done()
		defer func() {
			g.mu.Lock()
			delete(g.active, r.id)
			g.mu.Unlock()
			tokens := make([]string, 0, len(r.prompts))
			for _, p := range r.prompts {
				tokens = append(tokens, p.token)
			}
			g.dropMedia(tokens)
			close(r.done)
		}()
		r.execute()
	}()
}

func (r *run) execute() {
	g, ctx := r.g, r.g.ctx
	if err := r.render(ctx); err != nil {
		g.log.Error("voice: the script could not be rendered", "call", r.id, "err", err)
		g.finish(r.id, r, StatusFailed, "", "tts_failed", 0)
		return
	}
	ring := g.cfg.RingTimeout
	vars := map[string]string{"TIMEOUT(absolute)": strconv.Itoa(int((ring + r.maxDur).Seconds()) + 15)} // Asterisk's own backstop
	from := r.req.From
	if from == "" {
		from = g.cfg.CallerID
	}
	if _, err := g.eng.Originate(ctx, ari.Originate{ChannelID: r.id, Endpoint: g.endpoint(r.req.To), CallerID: from,
		Timeout: int(ring.Seconds()), AppArgs: r.id, Variables: vars}); err != nil {
		g.log.Error("voice: originate failed", "call", r.id, "err", err)
		g.finish(r.id, r, StatusFailed, "", "originate_failed", 0)
		return
	}
	r.originated.Store(true) // from here a reconnected event stream checks the channel still exists (resync)
	_, _ = g.store.update(r.id, func(rec *record) { rec.Call.Status = StatusRinging })
	g.log.Info("voice: calling", "call", r.id, "to", maskPhone(r.req.To))

	ringing := time.NewTimer(ring + 15*time.Second) // Asterisk ends an unanswered call itself; this is the backstop
	defer ringing.Stop()
wait:
	for {
		select {
		case ev := <-r.events:
			switch ev.Type {
			case ari.EvStasisStart:
				break wait
			case ari.EvChannelDestroyed:
				g.finish(r.id, r, causeStatus(ev.Cause), "", "", ev.Cause)
				return
			}
		case <-ringing.C:
			_ = g.eng.Hangup(ctx, r.id)
			g.finish(r.id, r, StatusNoAnswer, "", "ring_timeout", 0)
			return
		case <-ctx.Done():
			_ = g.eng.Hangup(context.Background(), r.id)
			g.finish(r.id, r, StatusFailed, "", "gateway_stopped", 0)
			return
		}
	}
	r.answered = g.now()
	at := r.answered
	_, _ = g.store.update(r.id, func(rec *record) { rec.Call.AnsweredAt = &at })
	callCtx, cancel := context.WithTimeout(ctx, r.maxDur)
	defer cancel()
	r.callCtx = callCtx

	var outcome string
	var err error
	if len(r.req.Script) > 0 {
		outcome, err = r.converseScript()
	} else {
		outcome, err = r.converseTurns()
	}
	reason := ""
	switch {
	case errors.Is(err, errDeadline):
		reason = "max_duration"
	case errors.Is(err, errHangup):
		if outcome == "" {
			reason = "hung_up"
		}
	case err != nil && ctx.Err() != nil:
		reason = "gateway_stopped"
	case err != nil:
		g.log.Error("voice: call control failed", "call", r.id, "err", err)
		reason = "engine_error"
	}
	if outcome == "" {
		outcome = OutcomeUnclear
	}
	r.hangup()
	g.finish(r.id, r, StatusCompleted, outcome, reason, r.cause)
}

// hangup ends the channel and waits briefly for Asterisk to confirm.
func (r *run) hangup() {
	if r.gone {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.g.eng.Hangup(ctx, r.id); err != nil {
		r.g.log.Warn("voice: hangup failed", "call", r.id, "err", err)
		return
	}
	for {
		select {
		case ev := <-r.events:
			r.ended(ev) // the cause, when the network gave one
			if r.gone {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

// render speaks every prompt of the call before it is placed: no customer waits for a synthesiser.
// speechBudget is what the providers before the last (owletly-brain's voice) may take over one call's prompts, and
// renderTimeout bounds the whole rendering (BUG-1512): a brain that accepts connections but never answers delays the
// dial by at most the budget, then espeak-ng speaks the rest, while the call holds one of the concurrency slots.
const (
	speechBudget  = 30 * time.Second
	renderTimeout = 2 * time.Minute
)

func (r *run) render(ctx context.Context) error {
	lang := r.req.Language
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	sess := speech.NewSession(r.g.tts, speechBudget)
	add := func(key string, p speech.Prompt) error {
		s, who, err := sess.Synthesize(ctx, p)
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		if !strings.Contains(","+r.tts+",", ","+who+",") {
			r.tts = strings.TrimPrefix(r.tts+","+who, ",")
		}
		token, sound, err := r.g.putMedia(speech.EncodeWAV(s, speech.Rate))
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		r.prompts[key] = prompt{token: token, sound: sound, seconds: speech.Seconds(s)}
		return nil
	}
	if len(r.req.Script) > 0 {
		for _, t := range r.req.Script {
			if err := add(t.ID, speech.Prompt{Text: t.Text, SSML: t.SSML, Language: lang}); err != nil {
				return err
			}
			if t.Reprompt != "" {
				if err := add(t.ID+"#reprompt", speech.Prompt{Text: t.Reprompt, Language: lang}); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for i, t := range r.req.Turns {
		if err := add(turnKey(i), speech.Prompt{Text: t, Language: lang}); err != nil {
			return err
		}
	}
	return add("thanks", speech.Prompt{Text: thanks[lang], Language: lang})
}

func turnKey(i int) string { return "turn-" + strconv.Itoa(i) }

// play plays one prompt. With bargeIn a key stops it and is returned.
func (r *run) play(key string, bargeIn bool) (string, error) {
	p, ok := r.prompts[key]
	if !ok {
		return "", fmt.Errorf("no prompt %q", key)
	}
	r.seq++
	pid := fmt.Sprintf("%s-p%d", r.id, r.seq)
	if err := r.g.eng.Play(r.g.ctx, r.id, pid, "sound:"+p.sound); errors.Is(err, ari.ErrNotFound) {
		return "", errHangup // the channel went before its hangup event arrived
	} else if err != nil {
		return "", err
	}
	r.played = append(r.played, strings.TrimSuffix(key, "#reprompt"))
	started := time.Now()
	guard := time.NewTimer(time.Duration(p.seconds*float64(time.Second)) + 10*time.Second) // a lost PlaybackFinished
	defer guard.Stop()
	heard := func() { r.spoken += math.Min(time.Since(started).Seconds(), p.seconds) }
	for {
		select {
		case ev := <-r.events:
			switch ev.Type {
			case ari.EvPlaybackFinished:
				if ev.Playback != nil && ev.Playback.ID == pid {
					r.spoken += p.seconds
					return "", nil
				}
			case ari.EvChannelDtmf:
				if bargeIn && keyRe.MatchString(ev.Digit) {
					_ = r.g.eng.StopPlayback(r.g.ctx, pid)
					heard()
					return ev.Digit, nil
				}
			default:
				if r.ended(ev) {
					heard()
					return "", errHangup
				}
			}
		case <-guard.C:
			heard()
			return "", nil
		case <-r.callCtx.Done():
			heard()
			return "", r.ctxErr()
		}
	}
}

// waitKey waits for one key, playing line silence meanwhile (a line without RTP sounds dead to the far end).
func (r *run) waitKey(timeout time.Duration) (string, error) {
	if err := r.g.eng.Silence(r.g.ctx, r.id); errors.Is(err, ari.ErrNotFound) {
		return "", errHangup
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	for {
		select {
		case ev := <-r.events:
			if ev.Type == ari.EvChannelDtmf && keyRe.MatchString(ev.Digit) {
				return ev.Digit, nil
			}
			if r.ended(ev) {
				return "", errHangup
			}
		case <-t.C:
			return "", nil
		case <-r.callCtx.Done():
			return "", r.ctxErr()
		}
	}
}

func (r *run) ended(ev ari.Event) bool {
	switch ev.Type {
	case ari.EvChannelDestroyed:
		r.gone, r.cause = true, ev.Cause
		return true
	case ari.EvChannelHangup, ari.EvStasisEnd:
		if ev.Cause != 0 {
			r.cause = ev.Cause
		}
		return true
	}
	return false
}

func (r *run) ctxErr() error {
	if r.g.ctx.Err() != nil {
		return r.g.ctx.Err()
	}
	return errDeadline
}

func (r *run) inputTimeout(e *Expect) time.Duration {
	d := r.g.cfg.InputTimeout
	if e != nil && e.TimeoutS > 0 && time.Duration(e.TimeoutS)*time.Second < d {
		d = time.Duration(e.TimeoutS) * time.Second
	}
	return d
}

// converseScript walks owletly-brain's turns: say → next; ask → a key mapped to an answer → next[answer] (an unknown
// key or none: the reprompt and the question again, max_retries times, then next[no_input]); end → its outcome.
func (r *run) converseScript() (string, error) {
	byID := make(map[string]int, len(r.req.Script))
	for i, t := range r.req.Script {
		byID[t.ID] = i
	}
	i := 0
	for steps := 0; steps < 64; steps++ {
		t := r.req.Script[i]
		next := func(answer string) (int, bool) {
			id := t.Next[answer]
			if id == "" && answer == "default" {
				return i + 1, i+1 < len(r.req.Script)
			}
			j, ok := byID[id]
			return j, ok
		}
		switch t.kind() {
		case "end":
			if _, err := r.play(t.ID, false); err != nil && !errors.Is(err, errHangup) {
				return brainOutcome(t.Outcome), err
			}
			return brainOutcome(t.Outcome), nil
		case "say":
			if _, err := r.play(t.ID, false); err != nil {
				return "", err
			}
			j, ok := next("default")
			if !ok {
				return OutcomeUnclear, nil
			}
			i = j
		case "ask":
			answer := "no_input"
			retries, keys := 0, map[string]string(nil)
			if t.Expect != nil {
				retries, keys = min(max(t.Expect.MaxRetries, 0), 3), t.Expect.DTMF
			}
			for attempt := 0; ; attempt++ {
				key, err := r.play(t.ID, true)
				if err != nil {
					return "", err
				}
				if key == "" {
					if key, err = r.waitKey(r.inputTimeout(t.Expect)); err != nil {
						return "", err
					}
				}
				if a := keys[key]; key != "" && a != "" {
					r.digits.WriteString(key)
					answer = a
					break
				}
				if attempt >= retries {
					break
				}
				if t.Reprompt != "" {
					if _, err := r.play(t.ID+"#reprompt", false); err != nil {
						return "", err
					}
				}
			}
			j, ok := next(answer)
			if !ok {
				return OutcomeUnclear, nil
			}
			i = j
		}
	}
	return OutcomeUnclear, nil
}

// converseTurns reads a plain list of turns; the last one asks for a key, asked twice at most.
func (r *run) converseTurns() (string, error) {
	n := len(r.req.Turns)
	for i := 0; i < n-1; i++ {
		if _, err := r.play(turnKey(i), false); err != nil {
			return "", err
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		key, err := r.play(turnKey(n-1), true)
		if err != nil {
			return "", err
		}
		if key == "" {
			if key, err = r.waitKey(r.g.cfg.InputTimeout); err != nil {
				return "", err
			}
		}
		if o, ok := linearKeys[key]; ok {
			r.digits.WriteString(key)
			if _, err := r.play("thanks", false); err != nil && !errors.Is(err, errHangup) {
				return o, err
			}
			return o, nil
		}
	}
	return OutcomeUnclear, nil
}

// finish records a call's final state (r is nil for a call recovered after a restart) and sends the webhook.
func (g *Gateway) finish(id string, r *run, status, outcome, reason string, cause int) {
	now := g.now()
	rec, err := g.store.update(id, func(rec *record) {
		c := &rec.Call
		c.Status, c.Outcome, c.Reason, c.HangupCause, c.EndedAt = status, outcome, reason, cause, &now
		if status != StatusCompleted {
			c.Outcome = ""
		}
		if r != nil {
			c.DTMF = r.digits.String()
			c.Played = append([]string(nil), r.played...)
			c.SpokenSec = math.Round(r.spoken*10) / 10
			c.TTS = r.tts
			if !r.answered.IsZero() {
				c.DurationSec = int(math.Round(now.Sub(r.answered).Seconds()))
			}
		}
		// the script carried the customer's name, items and address: not kept past the call
		rec.Request.Turns, rec.Request.Script, rec.Request.SSML = nil, nil, ""
	})
	if err != nil {
		g.log.Error("voice: the call result could not be stored", "call", id, "err", err)
		return
	}
	g.log.Info("voice: call ended", "call", id, "status", rec.Call.Status, "outcome", rec.Call.Outcome, "reason", reason,
		"duration_s", rec.Call.DurationSec, "cause", cause)
	if rec.Request.CallbackURL != "" {
		g.deliverAsync(id)
	}
}
