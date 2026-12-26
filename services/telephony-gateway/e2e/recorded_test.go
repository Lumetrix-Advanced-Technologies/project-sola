package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/patihash/owletly/telephony-gateway/internal/gateway"
	"github.com/patihash/owletly/telephony-gateway/internal/speech"
)

// The committed recorded call (testdata/recorded-call, written by deploy/voice/tests/e2e.sh record) is one real call
// through the softphone: a small µ-law recording of speech, not silence, and a transcript that says what was played,
// in order, and which key the customer pressed. It needs no running stack.
func TestRecordedCallFixture(t *testing.T) {
	dir := filepath.Join("testdata", "recorded-call")
	raw, err := os.ReadFile(filepath.Join(dir, "transcript.json"))
	if err != nil {
		t.Fatal(err)
	}
	var rc RecordedCall
	if err := json.Unmarshal(raw, &rc); err != nil {
		t.Fatal(err)
	}
	wav, err := os.ReadFile(filepath.Join(dir, rc.Recording.File))
	if err != nil {
		t.Fatal(err)
	}
	if len(wav) > 400<<10 {
		t.Fatalf("the recording is %d bytes: keep the fixture small (one short call, µ-law)", len(wav))
	}
	sum := sha256.Sum256(wav)
	if hex.EncodeToString(sum[:]) != rc.Recording.SHA256 || wav[20] != 7 {
		t.Fatal("call.wav is not the µ-law recording the transcript describes")
	}
	s, rate, err := speech.DecodeWAV(wav)
	if err != nil || rate != speech.Rate || math.Abs(speech.Seconds(s)-rc.Recording.Seconds) > 0.02 {
		t.Fatalf("recording: rate %d, %.2fs (transcript %.2fs), %v", rate, speech.Seconds(s), rc.Recording.Seconds, err)
	}
	c := rc.Call
	if rc.Kind != "owletly-recorded-call" || c.Status != gateway.StatusCompleted || c.Outcome != gateway.OutcomeConfirmed || c.DTMF != "1" ||
		c.Provider != gateway.Provider || c.TTS == "" || len(c.Played) == 0 {
		t.Fatalf("call %+v", c)
	}
	if voiced := speech.VoicedSeconds(s, speech.Rate, 300); voiced < 0.5*c.SpokenSec || voiced < 5 || math.Abs(voiced-rc.Recording.VoicedSeconds) > 0.05 {
		t.Fatalf("%.1fs of speech heard for %.1fs played", voiced, c.SpokenSec)
	}
	var said, keys []string
	for _, turn := range rc.Turns {
		switch turn.Speaker {
		case "owletly":
			if turn.Text == "" {
				t.Fatalf("turn %s has no text", turn.Turn)
			}
			said = append(said, turn.Text)
		case "customer":
			keys = append(keys, turn.DTMF)
		default:
			t.Fatalf("speaker %q", turn.Speaker)
		}
	}
	want := append(append([]string(nil), plainScript...), thanksBN)
	if len(said) != len(want) || len(keys) != 1 || keys[0] != "1" || rc.Turns[len(rc.Turns)-2].Speaker != "customer" {
		t.Fatalf("turns %+v", rc.Turns)
	}
	for i := range want {
		if said[i] != want[i] {
			t.Fatalf("turn %d: %q, played %q", i, said[i], want[i])
		}
	}
}
