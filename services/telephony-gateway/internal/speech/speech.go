// Package speech renders the script's turns to the 8 kHz audio the gateway plays (text-to-speech).
//
// Providers, tried in the order OWLETLY_VOICE_TTS names them (default "brain,espeak"):
//
//	brain    owletly-brain's POST /v1/tts (OWLETLY_BRAIN_URL, OWLETLY_BRAIN_API_KEY): the Bangla voice the brain is
//	         configured with (OWLETLY_BRAIN_TTS_PROVIDER: Owletly's self-hosted speech server, ai.md §8, ADR-0032). It
//	         answers 501 while it has none, or for a language its voice does not speak: the next provider then speaks.
//	         The call records which voice it was ("brain:selfhosted", from the brain's X-Owletly-TTS-Provider).
//	espeak   espeak-ng in the gateway's image, offline, with its Bengali (bn) and English voices: robotic but
//	         intelligible, and always there, so a call never fails for want of a voice.
//
// The audio is the provider's WAV, mixed down to mono and resampled to 8 kHz 16-bit (Rate).
package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// ErrUnavailable means a provider cannot speak (not configured, or this language): the chain tries the next.
var ErrUnavailable = errors.New("speech: provider unavailable")

// ErrUnreachable (with ErrUnavailable) means the provider could not be reached or did not answer in time: a Session
// stops asking it for the rest of the call (BUG-1512).
var ErrUnreachable = errors.New("speech: provider unreachable")

// MaxText bounds one turn's text in characters (a script turn is one or two sentences).
const MaxText = 1200

// Prompt is one piece of text to speak; SSML (W3C 1.1, as owletly-brain writes it) wins over Text where a provider
// reads it.
type Prompt struct {
	Text     string
	SSML     string
	Language string // bn | en
}

// Synth renders a prompt to 8 kHz mono samples.
type Synth interface {
	Name() string
	Synthesize(ctx context.Context, p Prompt) ([]int16, error)
}

var (
	breakRe = regexp.MustCompile(`(?i)<break[^>]*/?>`)
	tagRe   = regexp.MustCompile(`<[^>]*>`)
	spaceRe = regexp.MustCompile(`[ \t\r\n]+`)
)

// PlainText is what a provider without SSML speaks: the SSML's words (numbers already spelled out by owletly-brain),
// a pause for every <break/>, entities decoded; or Text when there is no SSML.
func PlainText(p Prompt) string {
	s := p.Text
	if strings.TrimSpace(p.SSML) != "" {
		s = breakRe.ReplaceAllString(p.SSML, ", ")
		s = tagRe.ReplaceAllString(s, " ")
		s = html.UnescapeString(s)
	}
	s = strings.TrimSpace(spaceRe.ReplaceAllString(s, " "))
	s = strings.Trim(s, ", ")
	if r := []rune(s); len(r) > MaxText {
		s = string(r[:MaxText])
	}
	return s
}

// namedSynth is a provider that says which voice behind it spoke (Brain: the brain's own provider).
type namedSynth interface {
	synthesizeNamed(ctx context.Context, p Prompt) ([]int16, string, error)
}

func speak(ctx context.Context, s Synth, p Prompt) ([]int16, string, error) {
	if n, ok := s.(namedSynth); ok {
		return n.synthesizeNamed(ctx, p)
	}
	out, err := s.Synthesize(ctx, p)
	return out, s.Name(), err
}

// Chain tries each provider in turn; the first that speaks wins.
type Chain []Synth

// Name lists the providers.
func (c Chain) Name() string {
	names := make([]string, len(c))
	for i, s := range c {
		names[i] = s.Name()
	}
	return strings.Join(names, ",")
}

// Synthesize implements Synth.
func (c Chain) Synthesize(ctx context.Context, p Prompt) ([]int16, error) {
	out, _, err := c.synthesize(ctx, p)
	return out, err
}

// SynthesizeWith renders p and names the provider that spoke (the first in a Chain that could).
func SynthesizeWith(ctx context.Context, s Synth, p Prompt) ([]int16, string, error) {
	if c, ok := s.(Chain); ok {
		return c.synthesize(ctx, p)
	}
	return speak(ctx, s, p)
}

func (c Chain) synthesize(ctx context.Context, p Prompt) ([]int16, string, error) {
	var errs []error
	for _, s := range c {
		out, who, err := speak(ctx, s, p)
		if err == nil && len(out) > 0 {
			return out, who, nil
		}
		if err == nil {
			err = errors.New("no audio")
		}
		errs = append(errs, fmt.Errorf("%s: %w", s.Name(), err))
	}
	if len(errs) == 0 {
		return nil, "", errors.New("speech: no provider configured (OWLETLY_VOICE_TTS)")
	}
	return nil, "", errors.Join(errs...)
}

// Session renders the prompts of one call (BUG-1512). The providers before the chain's last share one budget: none
// is asked after it ran out, and one that could not be reached or did not answer in time (ErrUnreachable, a passed
// deadline) is not asked again for this call. So owletly-brain accepting connections but never answering delays a
// call by at most the budget (and never a request's full timeout per prompt): the last provider, espeak-ng in the
// image (offline), then speaks every remaining prompt. The last provider is never skipped.
type Session struct {
	chain Chain
	until time.Time
	skip  []bool
	now   func() time.Time
}

// NewSession starts a call's rendering with s (a Chain, or one provider) and the budget of the providers before the
// last.
func NewSession(s Synth, budget time.Duration) *Session {
	c, ok := s.(Chain)
	if !ok {
		c = Chain{s}
	}
	return &Session{chain: c, until: time.Now().Add(budget), skip: make([]bool, len(c)), now: time.Now}
}

// Synthesize renders p and names the provider that spoke.
func (s *Session) Synthesize(ctx context.Context, p Prompt) ([]int16, string, error) {
	var errs []error
	last := len(s.chain) - 1
	for i, prov := range s.chain {
		if s.skip[i] {
			continue
		}
		pctx, cancel := ctx, context.CancelFunc(func() {})
		if i < last {
			if !s.now().Before(s.until) {
				s.skip[i] = true
				errs = append(errs, fmt.Errorf("%s: skipped for this call: the speech budget is spent", prov.Name()))
				continue
			}
			pctx, cancel = context.WithDeadline(ctx, s.until)
		}
		out, who, err := speak(pctx, prov, p)
		late := pctx.Err() != nil
		cancel()
		if err == nil && len(out) > 0 {
			return out, who, nil
		}
		if err == nil {
			err = errors.New("no audio")
		}
		if i < last && (late || errors.Is(err, ErrUnreachable) || errors.Is(err, context.DeadlineExceeded)) {
			s.skip[i] = true // a hanging or unreachable provider is not asked again on this call
		}
		errs = append(errs, fmt.Errorf("%s: %w", prov.Name(), err))
	}
	if len(errs) == 0 {
		return nil, "", errors.New("speech: no provider configured (OWLETLY_VOICE_TTS)")
	}
	return nil, "", errors.Join(errs...)
}

// Espeak runs espeak-ng (text on stdin, WAV on stdout: no shell, no argument built from the text).
type Espeak struct {
	Bin    string            // default "espeak-ng"
	Voices map[string]string // language → voice (default bn → bn, en → en-gb)
	Speed  int               // words per minute (default 150: a little slower than espeak's 175 for the phone)
}

// Name implements Synth.
func (Espeak) Name() string { return "espeak" }

// Synthesize implements Synth.
func (e Espeak) Synthesize(ctx context.Context, p Prompt) ([]int16, error) {
	text := PlainText(p)
	if text == "" {
		return nil, errors.New("empty prompt")
	}
	voices := e.Voices
	if voices == nil {
		voices = map[string]string{"bn": "bn", "en": "en-gb"}
	}
	voice, ok := voices[p.Language]
	if !ok {
		return nil, fmt.Errorf("%w: no espeak voice for %q", ErrUnavailable, p.Language)
	}
	bin := e.Bin
	if bin == "" {
		bin = "espeak-ng"
	}
	speed := e.Speed
	if speed == 0 {
		speed = 150
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-v", voice, "-s", fmt.Sprint(speed), "--stdout")
	cmd.Stdin = strings.NewReader(text)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("espeak-ng: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return toRate(out.Bytes())
}

func toRate(wav []byte) ([]int16, error) {
	s, rate, err := DecodeWAV(wav)
	if err != nil {
		return nil, err
	}
	if rate < 4000 || rate > 192000 {
		return nil, fmt.Errorf("speech: sample rate %d", rate)
	}
	return Resample(s, rate, Rate), nil
}

// Brain calls owletly-brain's POST /v1/tts.
type Brain struct {
	URL    string // OWLETLY_BRAIN_URL (http://brain:8090)
	APIKey string // OWLETLY_BRAIN_API_KEY
	Voice  string // OWLETLY_VOICE_TTS_VOICE: a voice of the brain's speech server ("" = its default)
	HTTP   *http.Client
}

// Name implements Synth.
func (Brain) Name() string { return "brain" }

var providerRe = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// Synthesize implements Synth: ssml when the prompt has it (exactly one of text or ssml, as the brain requires).
func (b Brain) Synthesize(ctx context.Context, p Prompt) ([]int16, error) {
	out, _, err := b.synthesizeNamed(ctx, p)
	return out, err
}

func (b Brain) synthesizeNamed(ctx context.Context, p Prompt) ([]int16, string, error) {
	out, provider, err := b.synthesize(ctx, p)
	name := b.Name()
	if providerRe.MatchString(provider) {
		name += ":" + provider
	}
	return out, name, err
}

func (b Brain) synthesize(ctx context.Context, p Prompt) ([]int16, string, error) {
	if b.URL == "" {
		return nil, "", fmt.Errorf("%w: OWLETLY_BRAIN_URL is not set", ErrUnavailable)
	}
	body := map[string]any{"language": p.Language}
	if b.Voice != "" {
		body["voice"] = b.Voice
	}
	if strings.TrimSpace(p.SSML) != "" {
		body["ssml"] = p.SSML
	} else {
		body["text"] = p.Text
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(b.URL, "/")+"/v1/tts", bytes.NewReader(raw))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "audio/wav")
	if b.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+b.APIKey)
	}
	hc := b.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w: %v", ErrUnavailable, ErrUnreachable, err)
	}
	defer resp.Body.Close()
	audio, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, "", err
	}
	switch {
	case resp.StatusCode == http.StatusNotImplemented:
		return nil, "", fmt.Errorf("%w: owletly-brain has no voice for %q (501)", ErrUnavailable, p.Language)
	case resp.StatusCode != http.StatusOK:
		return nil, "", fmt.Errorf("owletly-brain /v1/tts: HTTP %d", resp.StatusCode)
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.Contains(ct, "wav") && !bytes.HasPrefix(audio, []byte("RIFF")) {
		return nil, "", fmt.Errorf("owletly-brain /v1/tts answered %q: the gateway plays WAV only", ct)
	}
	out, err := toRate(audio)
	return out, strings.ToLower(resp.Header.Get("X-Owletly-TTS-Provider")), err
}

// FromNames builds the chain OWLETLY_VOICE_TTS names.
func FromNames(names string, brain Brain, espeak Espeak) (Chain, error) {
	var c Chain
	for _, n := range strings.Split(names, ",") {
		switch strings.TrimSpace(n) {
		case "":
		case "brain":
			c = append(c, brain)
		case "espeak":
			c = append(c, espeak)
		default:
			return nil, fmt.Errorf("speech: unknown provider %q in OWLETLY_VOICE_TTS (brain, espeak)", n)
		}
	}
	if len(c) == 0 {
		return nil, errors.New("speech: OWLETLY_VOICE_TTS names no provider")
	}
	return c, nil
}
