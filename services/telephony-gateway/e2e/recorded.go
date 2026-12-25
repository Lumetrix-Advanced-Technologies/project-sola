package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	"github.com/patihash/owletly/telephony-gateway/internal/gateway"
	"github.com/patihash/owletly/telephony-gateway/internal/speech"
)

// plainScript is owletly-core's heuristic script for a sample order (a plain list of turns: read in order, the last
// asks for one key) as it was when the recorded-call fixture was made (2026-12-26, the customer pressed 1). Its last
// turn still offers 3 for an address change: core's script now offers 3 for a person, the key owletly-brain's script
// gives it (BUG-1508), and a re-recording of the fixture picks that wording up with the audio; the fixture and this
// text change together, never one without the other.
var plainScript = []string{"আসসালামু আলাইকুম রহিম, রং বাজার থেকে একটি স্বয়ংক্রিয় কল।", "আপনার এক হাজার পাঁচশো টাকার অর্ডারটি মিরপুর ঠিকানায় পাঠানো হবে।",
	"অর্ডার নিশ্চিত করতে ১ চাপুন, বাতিল করতে ২ চাপুন, ঠিকানা পরিবর্তন করতে ৩ চাপুন।"}

// thanksBN is what the gateway says once a plain script is answered (internal/gateway's thanks).
const thanksBN = "ধন্যবাদ।"

// RecordedCall is testdata/recorded-call/transcript.json: one real call through the softphone, what was said by whom,
// and the recording beside it (call.wav). owletly-brain scores a recogniser against it (speech_eval transcribe).
type RecordedCall struct {
	Kind      string     `json:"kind"`
	Version   int        `json:"version"`
	Recorded  string     `json:"recorded"`
	By        string     `json:"by"`
	Note      string     `json:"note"`
	Call      CallResult `json:"call"`
	Recording struct {
		File          string  `json:"file"`
		Format        string  `json:"format"`
		Seconds       float64 `json:"seconds"`
		VoicedSeconds float64 `json:"voiced_seconds"`
		SHA256        string  `json:"sha256"`
	} `json:"recording"`
	Turns []RecordedTurn `json:"turns"`
}

// CallResult is the gateway's result for the call without what ties it to the run (id, reference, times).
type CallResult struct {
	Provider    string   `json:"provider"`
	To          string   `json:"to"`
	Status      string   `json:"status"`
	Outcome     string   `json:"outcome"`
	DTMF        string   `json:"dtmf"`
	DurationSec int      `json:"duration_sec"`
	HangupCause int      `json:"hangup_cause"`
	Played      []string `json:"played"`
	SpokenSec   float64  `json:"spoken_sec"`
	TTS         string   `json:"tts"`
}

// RecordedTurn is one turn of the call: Owletly's prompt (turn id and text) or the customer's key.
type RecordedTurn struct {
	Speaker string `json:"speaker"` // owletly | customer
	Turn    string `json:"turn,omitempty"`
	Text    string `json:"text,omitempty"`
	DTMF    string `json:"dtmf,omitempty"`
}

// writeRecordedCall writes the fixture: the softphone's recording as G.711 µ-law (what the line carried, half the
// size of 16-bit PCM) and its transcript. The call record keeps no number, reference or timestamps of the run.
func writeRecordedCall(dir string, c gateway.Call, rec []int16, turns []string, at time.Time) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return err
	}
	wav := speech.EncodeMuLawWAV(rec, speech.Rate)
	if err := writeFile(filepath.Join(dir, "call.wav"), wav); err != nil {
		return err
	}
	sum := sha256.Sum256(wav)
	out := RecordedCall{Kind: "owletly-recorded-call", Version: 1, Recorded: at.Format("2006-01-02"),
		By:   "deploy/voice/tests/e2e.sh record: owletly-voice-gateway and Asterisk calling the softphone of deploy/voice/tests/compose.e2e.yml on a private network",
		Note: "a made-up order, no trunk and no real number; the voice is espeak-ng's Bengali voice (the gateway's fallback while owletly-brain has none)"}
	out.Call = CallResult{Provider: c.Provider, To: c.To + " (softphone test number)", Status: c.Status, Outcome: c.Outcome, DTMF: c.DTMF,
		DurationSec: c.DurationSec, HangupCause: c.HangupCause, Played: c.Played, SpokenSec: c.SpokenSec, TTS: c.TTS}
	out.Recording.File, out.Recording.Format = "call.wav", "WAV, G.711 µ-law, 8 kHz mono (as the line carried it)"
	out.Recording.Seconds = math.Round(speech.Seconds(rec)*100) / 100
	out.Recording.VoicedSeconds = math.Round(speech.VoicedSeconds(rec, speech.Rate, 300)*100) / 100
	out.Recording.SHA256 = hex.EncodeToString(sum[:])
	text := func(id string) string {
		if id == "thanks" {
			return thanksBN
		}
		var i int
		if _, err := fmt.Sscanf(id, "turn-%d", &i); err == nil && i >= 0 && i < len(turns) {
			return turns[i]
		}
		return ""
	}
	for i, id := range c.Played {
		if id == "thanks" && c.DTMF != "" {
			out.Turns = append(out.Turns, RecordedTurn{Speaker: "customer", DTMF: c.DTMF})
		}
		if i > 0 && c.Played[i-1] == id {
			continue // a question asked again
		}
		out.Turns = append(out.Turns, RecordedTurn{Speaker: "owletly", Turn: id, Text: text(id)})
	}
	b, err := json.MarshalIndent(out, "", " ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, "transcript.json"), append(b, '\n'))
}

// writeFile writes a fixture readable by all, whatever the umask of the run (e2e.sh keeps its secrets 0600).
func writeFile(path string, b []byte) error {
	if err := os.WriteFile(path, b, 0o644); err != nil {
		return err
	}
	return os.Chmod(path, 0o644)
}
