package payment

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/patihash/owletly/core/internal/integrations/ikit"
	"github.com/patihash/owletly/core/internal/platform/clock"
)

// requireFileIDs skips a test of the inode-number stamp on a platform without them (the 2-second window stays there).
func requireFileIDs(t *testing.T) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "probe")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := fileID(fi); !ok {
		t.Skip("no inode numbers on this platform")
	}
}

// countStateReads counts the simulator's reads of its state files for the rest of the test.
func countStateReads(t *testing.T) *atomic.Int64 {
	t.Helper()
	var n atomic.Int64
	orig := readStateFile
	readStateFile = func(path string) ([]byte, fileStamp, *os.File, error) {
		n.Add(1)
		return orig(path)
	}
	t.Cleanup(func() { readStateFile = orig })
	return &n
}

// BUG-0998: a section right after this process's own write knows the file is its own (the version's inode, held open)
// and neither reads nor hashes it again: before, every Retrieve or TEST page view for 2 seconds after any write read
// and hashed the whole file (2.2 ms at 1,500 sessions against 11 µs idle). Another process's write is still read at
// once, however recent.
func TestSimulatorStateOwnWriteIsNotReread(t *testing.T) {
	requireFileIDs(t)
	ctx := context.Background()
	dir := t.TempDir()
	clk := clock.NewFixed(time.Date(2026, 12, 13, 4, 0, 0, 0, time.UTC))
	api, _ := stateSim(t, ikit.SimulatorName, dir, clk)
	cli, _ := stateSim(t, ikit.SimulatorName, dir, clk)
	reads := countStateReads(t)
	a, err := api.CreatePayment(ctx, payReq(t, "own-1", 1000, "BDT"))
	if err != nil {
		t.Fatal(err)
	}
	if n := reads.Load(); n != 0 {
		t.Fatalf("the writing section read the file %d times", n)
	}
	for range 100 {
		if got, err := api.Retrieve(ctx, a.ID); err != nil || got.Status != StatusRequiresAction {
			t.Fatalf("retrieve %+v %v", got, err)
		}
	}
	if n := reads.Load(); n != 0 {
		t.Fatalf("100 retrieves right after its own write read the file %d times", n)
	}
	// the other process reads that write once, then its own write is the first process's next read
	if v, err := cli.Complete(ctx, tokenOf(t, a), OutcomeApprove); err != nil || v.Status != StatusCaptured {
		t.Fatalf("the other process completes it %+v %v", v, err)
	}
	if n := reads.Load(); n != 1 {
		t.Fatalf("the other process read the file %d times, want 1", n)
	}
	for i := range 100 {
		if got, _ := api.Retrieve(ctx, a.ID); got.Status != StatusCaptured {
			t.Fatalf("retrieve %d after the other process's write %+v", i, got)
		}
	}
	if n := reads.Load(); n != 2 {
		t.Fatalf("the first process read the other's write %d times, want once", n-1)
	}
}

// BUG-0998: two versions of the same size written within the same mtime tick still have different stamps while the
// first is pinned: each write renames a new file into place, and the pinned one keeps its inode number from being
// given to the next.
func TestStateFileStampsTellSameSizeWritesApart(t *testing.T) {
	requireFileIDs(t)
	p := filepath.Join(t.TempDir(), "state.json")
	s := &Simulator{}
	defer func() {
		if s.store.pin != nil {
			_ = s.store.pin.Close()
		}
	}()
	for i := range 200 {
		v := []byte{'{', byte('a' + i%26), '}'}
		if err := ikit.WriteAtomic(p, v); err != nil {
			t.Fatal(err)
		}
		if i > 0 && stampOf(p) == s.store.stamp {
			t.Fatalf("write %d has the stamp of the pinned version before it (%+v)", i, s.store.stamp)
		}
		b, st, f, err := readStateFile(p)
		if err != nil || string(b) != string(v) || st != stampOf(p) {
			t.Fatalf("read %q %+v %v", b, st, err)
		}
		s.pinLocked(f, st)
		if s.store.pin == nil {
			t.Fatal("the version read is not pinned")
		}
	}
}
