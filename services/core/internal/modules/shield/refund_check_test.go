package shield

import (
	"testing"
	"time"
)

// BUG-0503: a pending refund is looked at again at doubling intervals, never more than refundCheckMax apart, so a
// refund payments keeps retrying is followed for refundCheckFor with a few dozen checks, not one per minute.
func TestRefundCheckDelay(t *testing.T) {
	for n, want := range map[int]time.Duration{0: 15 * time.Minute, 1: 30 * time.Minute, 2: time.Hour, 4: 4 * time.Hour, 5: 6 * time.Hour, 500: 6 * time.Hour} {
		if got := refundCheckDelay(n); got != want {
			t.Errorf("check %d: %v, want %v", n, got, want)
		}
	}
	total, n := refundCheckFirst, 0
	for total < refundCheckFor {
		n++
		total += refundCheckDelay(n)
	}
	if n > 40 {
		t.Fatalf("%d checks to follow a refund for %v", n, refundCheckFor)
	}
}
