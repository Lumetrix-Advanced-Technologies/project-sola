package seed

import (
	"fmt"
	"hash/fnv"
	"testing"

	"github.com/google/uuid"
)

// The shared helpers give the values the seeders derived on their own before compaction K3 (the ids of rows a
// first seed wrote must be found by the next one).
func TestDemoKeys(t *testing.T) {
	tid := uuid.MustParse("0a0b0c0d-0000-4000-8000-000000000001")
	ns := uuid.MustParse("6f1b3c9e-4d0a-5b7e-9c21-5a1e5d0c7a11")
	for name, c := range map[string]struct{ got, want uuid.UUID }{
		"kind and number": {ID(ns, tid, "sales-order", 7), uuid.NewSHA1(ns, []byte(fmt.Sprintf("%s:sales-order:%d", tid, 7)))},
		"kind and key":    {ID(ns, tid, "live-session", "ended-1"), uuid.NewSHA1(ns, []byte(tid.String()+":live-session:ended-1"))},
		"one part":        {ID(ns, tid, "subscription"), uuid.NewSHA1(ns, []byte(tid.String()+":subscription"))},
		"three parts":     {ID(ns, tid, "try-session", "a", 2), uuid.NewSHA1(ns, []byte(fmt.Sprintf("%s:try-session:%s:%d", tid, "a", 2)))},
		"crm contact":     {ContactID(tid, 7), uuid.NewSHA1(CRMNamespace, []byte(fmt.Sprintf("%s:contact:%02d", tid, 7)))},
	} {
		if c.got != c.want {
			t.Errorf("%s: %s, want %s", name, c.got, c.want)
		}
	}
	for n, want := range map[int]string{1: "+8801711500001", 2: "+8801811500002", 6: "+8801311500006", 7: "+8801711500007", 40: "+8801511500040"} {
		if got := Phone(n); got != want {
			t.Errorf("Phone(%d) = %s, want %s", n, got, want)
		}
	}
	if PSID(1) != "2400007310007919" || IGSID(1) != "1784140000104729" {
		t.Errorf("PSID(1) = %s, IGSID(1) = %s", PSID(1), IGSID(1))
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte("order-12"))
	if Hash("order-12") != h.Sum32() || Jitter("order-12", 7) != int(h.Sum32()%7) {
		t.Errorf("Hash %d, Jitter %d", Hash("order-12"), Jitter("order-12", 7))
	}
}
