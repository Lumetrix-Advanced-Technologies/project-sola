package speech_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/patihash/owletly/telephony-gateway/internal/speech"
)

func tone(freq float64, rate int, seconds float64, amp float64) []int16 {
	n := int(float64(rate) * seconds)
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(amp * math.Sin(2*math.Pi*freq*float64(i)/float64(rate)))
	}
	return out
}

func crossings(s []int16) int {
	n := 0
	for i := 1; i < len(s); i++ {
		if (s[i-1] < 0) != (s[i] < 0) {
			n++
		}
	}
	return n
}

func rms(s []int16) float64 {
	sum := 0.0
	for _, v := range s {
		sum += float64(v) * float64(v)
	}
	return math.Sqrt(sum / float64(len(s)))
}

func TestWAVRoundTripAndStreamedHeader(t *testing.T) {
	in := tone(440, 8000, 0.5, 10000)
	b := speech.EncodeWAV(in, 8000)
	out, rate, err := speech.DecodeWAV(b)
	if err != nil || rate != 8000 || len(out) != len(in) || out[100] != in[100] {
		t.Fatalf("round trip: rate %d, %d samples, %v", rate, len(out), err)
	}
	// espeak-ng --stdout cannot seek back: its RIFF and data sizes are 0x7FFFFFFF / 0xFFFFFFFF
	streamed := append([]byte(nil), b...)
	binary.LittleEndian.PutUint32(streamed[40:], 0xFFFFFFFF)
	if out, _, err := speech.DecodeWAV(streamed); err != nil || len(out) != len(in) {
		t.Fatalf("streamed header: %d samples, %v", len(out), err)
	}
	if _, _, err := speech.DecodeWAV([]byte("ID3 not a wav at all")); err == nil {
		t.Fatal("an MP3 was decoded")
	}
}

// Stereo is mixed down; 8-bit and float WAVs decode to the same scale.
func TestDecodeWAVFormats(t *testing.T) {
	hdr := func(format, channels, bits uint16, rate uint32, data []byte) []byte {
		b := []byte("RIFF\x00\x00\x00\x00WAVEfmt ")
		b = binary.LittleEndian.AppendUint32(b, 16)
		b = binary.LittleEndian.AppendUint16(b, format)
		b = binary.LittleEndian.AppendUint16(b, channels)
		b = binary.LittleEndian.AppendUint32(b, rate)
		b = binary.LittleEndian.AppendUint32(b, rate*uint32(channels*bits/8))
		b = binary.LittleEndian.AppendUint16(b, channels*bits/8)
		b = binary.LittleEndian.AppendUint16(b, bits)
		b = append(b, "LIST\x04\x00\x00\x00abcd"...) // an extra chunk is skipped
		b = append(b, "data"...)
		b = binary.LittleEndian.AppendUint32(b, uint32(len(data)))
		return append(b, data...)
	}
	var stereo []byte
	stereo = binary.LittleEndian.AppendUint16(stereo, uint16(int16(1000)))
	stereo = binary.LittleEndian.AppendUint16(stereo, uint16(int16(3000)))
	if s, rate, err := speech.DecodeWAV(hdr(1, 2, 16, 22050, stereo)); err != nil || rate != 22050 || len(s) != 1 || s[0] != 2000 {
		t.Fatalf("stereo %v %d %v", s, rate, err)
	}
	if s, _, err := speech.DecodeWAV(hdr(1, 1, 8, 8000, []byte{128, 255, 0})); err != nil || s[0] != 0 || s[1] != 127*256 || s[2] != -128*256 {
		t.Fatalf("8-bit %v %v", s, err)
	}
	f := binary.LittleEndian.AppendUint32(nil, math.Float32bits(0.5))
	if s, _, err := speech.DecodeWAV(hdr(3, 1, 32, 16000, f)); err != nil || s[0] != 16384 {
		t.Fatalf("float %v %v", s, err)
	}
	if _, _, err := speech.DecodeWAV(hdr(2, 1, 4, 8000, []byte{1, 2})); err == nil {
		t.Fatal("ADPCM accepted")
	}
	// G.711 as Asterisk records it and a trunk carries it
	if s, _, err := speech.DecodeWAV(hdr(7, 1, 8, 8000, []byte{0xFF, 0x7F, 0x80, 0x00})); err != nil || s[0] != 0 || s[1] != 0 || s[2] != 32124 || s[3] != -32124 {
		t.Fatalf("µ-law %v %v", s, err)
	}
	if s, _, err := speech.DecodeWAV(hdr(6, 1, 8, 8000, []byte{0xD5, 0x55, 0xAA, 0x2A})); err != nil || s[0] != 8 || s[1] != -8 || s[2] != 32256 || s[3] != -32256 {
		t.Fatalf("A-law %v %v", s, err)
	}
}

// µ-law halves a recording and keeps speech: every 16-bit value comes back within G.711's step, and the WAV written
// with it decodes to the same samples.
func TestMuLawWAV(t *testing.T) {
	var in []int16
	for v := -32768; v <= 32767; v += 13 {
		in = append(in, int16(v))
	}
	for _, v := range in {
		back := int(speech.MuLawDecode(speech.MuLawEncode(v)))
		if d := back - int(v); d > 1100 || d < -1100 || (int(v) > -100 && int(v) < 100 && (d > 8 || d < -8)) {
			t.Fatalf("µ-law %d → %d", v, back)
		}
	}
	if speech.MuLawEncode(0) != 0xFF || speech.MuLawEncode(32767) != 0x80 || speech.MuLawEncode(-32768) != 0x00 {
		t.Fatal("µ-law reference values")
	}
	odd := in[:1001]
	b := speech.EncodeMuLawWAV(odd, 8000)
	if len(b) != 58+1001+1 {
		t.Fatalf("size %d", len(b))
	}
	out, rate, err := speech.DecodeWAV(b)
	if err != nil || rate != 8000 || len(out) != len(odd) || out[500] != speech.MuLawDecode(speech.MuLawEncode(odd[500])) {
		t.Fatalf("µ-law WAV: rate %d, %d samples, %v", rate, len(out), err)
	}
}

// testdata/brain_tts_simulator.wav is owletly-brain's /v1/tts answer with its TTS simulator (services/brain
// tests/test_speech.py writes the same bytes and checks this file): the brain provider plays it at 8 kHz and names the
// voice behind the brain.
func TestBrainSimulatorFixture(t *testing.T) {
	wav, err := os.ReadFile(filepath.Join("testdata", "brain_tts_simulator.wav"))
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("X-Owletly-TTS-Provider", "simulator")
		_, _ = w.Write(wav)
	}))
	defer srv.Close()
	chain := speech.Chain{speech.Brain{URL: srv.URL, Voice: "bn-female"}, fakeSynth{n: 1}}
	out, who, err := speech.SynthesizeWith(context.Background(), chain, speech.Prompt{Text: "ধন্যবাদ, ভালো থাকবেন।", Language: "bn"})
	if err != nil || who != "brain:simulator" || body["voice"] != "bn-female" {
		t.Fatalf("%s %v %v", who, err, body)
	}
	src, rate, _ := speech.DecodeWAV(wav)
	if rate != 16000 || len(out) != len(src)/2 || speech.VoicedSeconds(out, speech.Rate, 300) < 0.5 {
		t.Fatalf("rate %d: %d samples from %d, %.2fs voiced", rate, len(out), len(src), speech.VoicedSeconds(out, speech.Rate, 300))
	}
	// a provider name the gateway does not trust is left out
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("X-Owletly-TTS-Provider", "Some Voice\r\nX: y")
		_, _ = w.Write(wav)
	})
	if _, who, err := speech.SynthesizeWith(context.Background(), speech.Brain{URL: srv.URL}, speech.Prompt{Text: "x", Language: "bn"}); err != nil || who != "brain" {
		t.Fatalf("%s %v", who, err)
	}
}

// 22.05 kHz speech (espeak-ng) goes down to the 8 kHz the trunk carries: a 1 kHz tone keeps its pitch and loudness,
// and a 6 kHz one (above the new 4 kHz Nyquist frequency) is filtered out instead of folding back as a 2 kHz alias.
func TestResampleKeepsSpeechAndRemovesAliases(t *testing.T) {
	in := tone(1000, 22050, 1, 10000)
	out := speech.Resample(in, 22050, 8000)
	if len(out) != 8000 {
		t.Fatalf("%d samples", len(out))
	}
	if c := crossings(out[200:7800]); c < 1890 || c > 1910 { // 1 kHz over 0.95 s = 1900 crossings
		t.Fatalf("1 kHz became %d crossings", c)
	}
	if r := rms(out[200:7800]); math.Abs(r-7071) > 400 {
		t.Fatalf("1 kHz level %f", r)
	}
	alias := speech.Resample(tone(6000, 22050, 1, 10000), 22050, 8000)
	if r := rms(alias[200:7800]); r > 300 {
		t.Fatalf("6 kHz folded into the output at RMS %f", r)
	}
	if up := speech.Resample(tone(300, 8000, 0.1, 8000), 8000, 16000); len(up) != 1600 {
		t.Fatalf("up-sampling %d", len(up))
	}
}

func TestVoicedSeconds(t *testing.T) {
	s := append(make([]int16, 8000), tone(500, 8000, 2, 6000)...) // 1 s of silence, 2 s of tone
	if v := speech.VoicedSeconds(s, 8000, 300); math.Abs(v-2) > 0.05 {
		t.Fatalf("voiced %f", v)
	}
}

func TestPlainTextReadsTheSSMLsWords(t *testing.T) {
	p := speech.Prompt{Text: "সর্বমোট ১,৫০০ টাকা", SSML: `<speak version="1.1" xml:lang="bn-BD">আপনার অর্ডার নম্বর <say-as interpret-as="characters">DT-1</say-as>। <break time="300ms"/> সর্বমোট এক হাজার পাঁচশো টাকা &amp; ধন্যবাদ</speak>`}
	if got := speech.PlainText(p); got != "আপনার অর্ডার নম্বর DT-1 । , সর্বমোট এক হাজার পাঁচশো টাকা & ধন্যবাদ" {
		t.Fatalf("plain %q", got)
	}
	if got := speech.PlainText(speech.Prompt{Text: "  Press 1\nto confirm "}); got != "Press 1 to confirm" {
		t.Fatalf("text %q", got)
	}
	long := speech.PlainText(speech.Prompt{Text: strings.Repeat("আ", speech.MaxText+50)})
	if n := len([]rune(long)); n != speech.MaxText {
		t.Fatalf("long text kept %d characters", n)
	}
}

// espeak-ng is run without a shell: the text goes in on stdin (a text starting with "-" is not an option), the voice
// follows the language, and the 22.05 kHz WAV comes back at 8 kHz.
func TestEspeakRunsTheBinaryWithTheTextOnStdin(t *testing.T) {
	dir := t.TempDir()
	fixture := filepath.Join(dir, "out.wav")
	if err := os.WriteFile(fixture, speech.EncodeWAV(tone(700, 22050, 0.5, 9000), 22050), 0o600); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "espeak-ng")
	script := "#!/bin/sh\nprintf '%s ' \"$@\" > " + filepath.Join(dir, "args") + "\ncat > " + filepath.Join(dir, "stdin") + "\ncat " + fixture + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	e := speech.Espeak{Bin: bin}
	out, err := e.Synthesize(context.Background(), speech.Prompt{Text: "-v en অর্ডার নিশ্চিত করতে ১ চাপুন", Language: "bn"})
	if err != nil || len(out) != 4000 {
		t.Fatalf("%d samples, %v", len(out), err)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	stdin, _ := os.ReadFile(filepath.Join(dir, "stdin"))
	if string(args) != "-v bn -s 150 --stdout " || string(stdin) != "-v en অর্ডার নিশ্চিত করতে ১ চাপুন" {
		t.Fatalf("args %q stdin %q", args, stdin)
	}
	if _, err := e.Synthesize(context.Background(), speech.Prompt{Text: "x", Language: "fr"}); !errors.Is(err, speech.ErrUnavailable) {
		t.Fatalf("unknown language: %v", err)
	}
}

// The brain gets SSML (or text) with its API key; a 501 (no TTS provider yet) hands over to the next provider.
func TestBrainAndTheChainFallBack(t *testing.T) {
	var body map[string]any
	configured := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/tts" || r.Header.Get("Authorization") != "Bearer bk" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body = nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !configured {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusNotImplemented)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(speech.EncodeWAV(tone(400, 16000, 0.25, 8000), 16000))
	}))
	defer srv.Close()
	brain := speech.Brain{URL: srv.URL, APIKey: "bk"}
	fallback := fakeSynth{n: 800}
	chain, err := speech.FromNames("brain, espeak", brain, speech.Espeak{})
	if err != nil || chain.Name() != "brain,espeak" {
		t.Fatalf("chain %v %v", chain, err)
	}
	chain = speech.Chain{brain, fallback}
	p := speech.Prompt{Text: "t", SSML: "<speak>s</speak>", Language: "bn"}
	out, err := chain.Synthesize(context.Background(), p)
	if err != nil || len(out) != 800 || body["ssml"] != "<speak>s</speak>" || body["text"] != nil || body["language"] != "bn" {
		t.Fatalf("fallback: %d %v %v", len(out), err, body)
	}
	configured = true
	out, err = chain.Synthesize(context.Background(), speech.Prompt{Text: "only text", Language: "en"})
	if err != nil || len(out) != 2000 || body["text"] != "only text" {
		t.Fatalf("brain: %d %v %v", len(out), err, body)
	}
	if _, err := (speech.Chain{speech.Brain{}}).Synthesize(context.Background(), p); err == nil {
		t.Fatal("an unconfigured chain spoke")
	}
	if _, err := speech.FromNames("brain,festival", brain, speech.Espeak{}); err == nil {
		t.Fatal("unknown provider accepted")
	}
}

type fakeSynth struct{ n int }

func (fakeSynth) Name() string { return "fake" }
func (f fakeSynth) Synthesize(context.Context, speech.Prompt) ([]int16, error) {
	return make([]int16, f.n), nil
}

// BUG-1512: owletly-brain accepting connections but never answering delays a call's rendering by at most the
// session's budget, not a request timeout per prompt: a provider that hung or could not be reached is not asked again
// on the call, and the last provider (espeak-ng in the image) speaks the remaining prompts. A brain that answers 501
// for one prompt is still asked for the next (it may speak another language).
func TestASessionStopsAskingAHangingBrain(t *testing.T) {
	var hits atomic.Int32
	release := make(chan struct{})
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer hang.Close()
	defer close(release)
	prompts := func(s *speech.Session) time.Duration {
		t.Helper()
		start := time.Now()
		for i := range 12 {
			out, who, err := s.Synthesize(context.Background(), speech.Prompt{Text: fmt.Sprint("turn ", i), Language: "bn"})
			if err != nil || len(out) != 800 || who != "fake" {
				t.Fatalf("prompt %d: %d %q %v", i, len(out), who, err)
			}
		}
		return time.Since(start)
	}
	// the request's own timeout (the brain's client: 20 s in production) ends the first ask; no prompt asks again
	brain := speech.Brain{URL: hang.URL, HTTP: &http.Client{Timeout: 200 * time.Millisecond}}
	if took := prompts(speech.NewSession(speech.Chain{brain, fakeSynth{n: 800}}, time.Minute)); took > 2*time.Second || hits.Load() != 1 {
		t.Fatalf("12 prompts took %s and asked the hanging brain %d times", took, hits.Load())
	}
	// the budget ends an ask that has no timeout of its own, and nothing after it waits
	hits.Store(0)
	brain = speech.Brain{URL: hang.URL, HTTP: &http.Client{}}
	if took := prompts(speech.NewSession(speech.Chain{brain, fakeSynth{n: 800}}, 300*time.Millisecond)); took > 2*time.Second || hits.Load() != 1 {
		t.Fatalf("12 prompts took %s and asked the hanging brain %d times", took, hits.Load())
	}
	// an unreachable brain (nothing listens): asked once
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	if took := prompts(speech.NewSession(speech.Chain{speech.Brain{URL: gone.URL}, fakeSynth{n: 800}}, time.Minute)); took > 2*time.Second {
		t.Fatalf("an unreachable brain: %s", took)
	}
	// 501 (no voice for this language) is an answer, not a hang: the brain is asked for every prompt
	var asked atomic.Int32
	none := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusNotImplemented)
	}))
	defer none.Close()
	prompts(speech.NewSession(speech.Chain{speech.Brain{URL: none.URL}, fakeSynth{n: 800}}, time.Minute))
	if asked.Load() != 12 {
		t.Fatalf("a brain answering 501 was asked %d times, want 12", asked.Load())
	}
	// the last provider is never skipped, whatever the budget
	if out, _, err := speech.NewSession(fakeSynth{n: 800}, 0).Synthesize(context.Background(), speech.Prompt{Text: "x"}); err != nil || len(out) != 800 {
		t.Fatalf("the only provider was skipped: %v", err)
	}
}
