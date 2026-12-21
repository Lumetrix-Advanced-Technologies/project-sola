package shield

import "testing"

// An answered confirmation call covers 2 minutes; each started minute after that is one call_extra_minute (ADR-0027 §2).
func TestCallExtraMinutes(t *testing.T) {
	for dur, want := range map[int]int64{0: 0, 38: 0, 120: 0, 121: 1, 180: 1, 181: 2, 300: 3, 3600: 58} {
		if got := callExtraMinutes(dur); got != want {
			t.Errorf("callExtraMinutes(%d) = %d, want %d", dur, got, want)
		}
	}
	for status, want := range map[string]bool{CallAnswered: true, CallConfirmed: true, CallDeclined: true, CallNoAnswer: false,
		CallFailed: false, CallQueued: false, CallRinging: false} {
		if callAnswered(status) != want {
			t.Errorf("callAnswered(%s) != %v", status, want)
		}
	}
}
