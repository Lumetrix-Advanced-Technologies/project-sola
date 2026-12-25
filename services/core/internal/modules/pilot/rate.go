package pilot

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/patihash/owletly/core/internal/platform/cache"
)

// The execution rate (task C7): the execute job runs a workspace's action at most at actionRate (cache.Rate per
// workspace and action) and the whole platform's autopilot at most at globalRate, a ceiling over every workspace, so a
// flood of source events or a runaway rule cannot hammer the modules' commands, the couriers or the customers. A job
// over either rate is not an error and does not use up an attempt: it is scheduled again when its bucket has a token
// (runExecute), and the proposal stays queued. The anomaly stop (anomaly.go) is the other half: it pauses an action
// whose day is unusual, whatever its rate.
var (
	actionRate = cache.Rate{Limit: 30, Per: time.Minute, Burst: 10}
	globalRate = cache.Rate{Limit: 600, Per: time.Minute, Burst: 100}
)

// errRateLimited: the job runs again after retryAfter.
type errRateLimited struct {
	scope      string // "action" or "global"
	retryAfter time.Duration
}

func (e *errRateLimited) Error() string {
	return fmt.Sprintf("pilot: the %s execution rate is reached; again in %s", e.scope, e.retryAfter)
}

// takeRate takes one execution token of the workspace's action, then one of the global ceiling. Without a cache (or
// when it fails) the execution goes ahead: the limits are a brake, the anomaly stop and the policies' own limits the
// guard.
func (s *service) takeRate(ctx context.Context, tenantID uuid.UUID, action string) error {
	if s.d.Cache == nil {
		return nil
	}
	for _, b := range []struct {
		scope, key string
		rate       cache.Rate
	}{
		{"action", "pilot:exec:" + tenantID.String() + ":" + action, actionRate},
		{"global", "pilot:exec:global", globalRate},
	} {
		d, err := cache.RateLimit(ctx, s.d.Cache, b.key, b.rate)
		if err != nil {
			s.d.Log.Warn("pilot: the execution rate could not be read; running", "scope", b.scope, "err", err)
			continue
		}
		if !d.Allowed {
			wait := d.RetryAfter
			if wait < time.Second {
				wait = time.Second
			}
			return &errRateLimited{scope: b.scope, retryAfter: wait}
		}
	}
	return nil
}
