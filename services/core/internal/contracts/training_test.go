package contracts

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/ports"
)

type optIn map[uuid.UUID]bool

func (o optIn) TrainingOptIn(_ context.Context, tid uuid.UUID) bool { return o[tid] }

func TestTrainingOptedIn(t *testing.T) {
	in, out := uuid.New(), uuid.New()
	reg := ports.NewRegistry()
	if TrainingOptedIn(context.Background(), reg, in) {
		t.Fatal("no TrainingPolicy (closer not installed): never opted in")
	}
	ports.Provide[TrainingPolicy](reg, optIn{in: true})
	if !TrainingOptedIn(context.Background(), reg, in) || TrainingOptedIn(context.Background(), reg, out) {
		t.Fatal("the policy's answer is not the one asked")
	}
}

func TestTrainingQueryBounded(t *testing.T) {
	for _, tc := range []struct{ in, want int }{{0, MaxTrainingPage}, {-1, MaxTrainingPage}, {MaxTrainingPage + 1, MaxTrainingPage}, {7, 7}} {
		if got := (TrainingQuery{Limit: tc.in}).Bounded().Limit; got != tc.want {
			t.Errorf("limit %d → %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestTrainingQueryArgs(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	q := TrainingQuery{Since: now, Until: now.Add(time.Hour), AfterAt: now.Add(time.Minute), AfterID: uuid.New()}
	got := q.Args()
	if len(got) != 5 || got[0] != q.Since || got[1] != q.Until || got[2] != q.AfterAt || got[3] != q.AfterID || got[4] != MaxTrainingPage {
		t.Fatalf("args %v", got)
	}
}
