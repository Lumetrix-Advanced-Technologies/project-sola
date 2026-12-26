// Package sysinfo describes the running process and checks its dependencies
// (db, nats, redis, brain) for /readyz and GET /ops/v1/system.
package sysinfo

import (
	"context"
	"runtime"
	"sort"
	"sync"
	"time"
)

// Status is one of the status values below.
type Status = string

// Status values.
const (
	StatusOK       Status = "ok"
	StatusDegraded Status = "degraded"
	StatusDown     Status = "down"
	StatusDisabled Status = "disabled" // dependency not configured (e.g. no NATS URL)
)

// Info is static process information.
type Info struct {
	Service   string    `json:"service"`
	Version   string    `json:"version"`
	GoVersion string    `json:"go_version"`
	Env       string    `json:"env"`
	Role      string    `json:"role"`
	StartedAt time.Time `json:"started_at"`
}

// Probe checks one dependency. Critical probes make readiness fail.
type Probe struct {
	Name     string
	Critical bool
	Check    func(ctx context.Context) error // nil = not configured (reported as disabled)
}

// Component is one probe's result.
type Component struct {
	Status    Status `json:"status"`
	Critical  bool   `json:"critical"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

// Report is the aggregated result.
type Report struct {
	Status        string               `json:"status" ts:"HealthStatus"` // ok | degraded | down
	Info          Info                 `json:"info"`
	UptimeSeconds int64                `json:"uptime_seconds"`
	Components    map[string]Component `json:"components"`
}

// Checker runs probes.
type Checker struct {
	info   Info
	mu     sync.RWMutex
	probes []Probe
}

// New returns a Checker for info (StartedAt defaults to now).
func New(info Info) *Checker {
	if info.StartedAt.IsZero() {
		info.StartedAt = time.Now().UTC()
	}
	if info.GoVersion == "" {
		info.GoVersion = runtime.Version()
	}
	if info.Service == "" {
		info.Service = "owletly-core"
	}
	return &Checker{info: info}
}

// Info returns process info.
func (c *Checker) Info() Info { return c.info }

// SetRole records the process role (api|worker|all|cli).
func (c *Checker) SetRole(role string) {
	c.mu.Lock()
	c.info.Role = role
	c.mu.Unlock()
}

// Add registers a probe (replacing one with the same name).
func (c *Checker) Add(p Probe) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range c.probes {
		if c.probes[i].Name == p.Name {
			c.probes[i] = p
			return
		}
	}
	c.probes = append(c.probes, p)
}

// Check runs all probes concurrently with a per-probe timeout.
func (c *Checker) Check(ctx context.Context) Report {
	c.mu.RLock()
	probes := append([]Probe(nil), c.probes...)
	info := c.info
	c.mu.RUnlock()
	sort.Slice(probes, func(i, j int) bool { return probes[i].Name < probes[j].Name })
	r := Report{Status: StatusOK, Info: info, UptimeSeconds: int64(time.Since(info.StartedAt).Seconds()), Components: map[string]Component{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range probes {
		if p.Check == nil {
			r.Components[p.Name] = Component{Status: StatusDisabled, Critical: p.Critical}
			continue
		}
		wg.Add(1)
		go func(p Probe) {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			start := time.Now()
			err := p.Check(pctx)
			comp := Component{Status: StatusOK, Critical: p.Critical, LatencyMS: time.Since(start).Milliseconds()}
			if err != nil {
				comp.Status = StatusDown
				comp.Error = err.Error()
			}
			mu.Lock()
			r.Components[p.Name] = comp
			mu.Unlock()
		}(p)
	}
	wg.Wait()
	for _, comp := range r.Components {
		if comp.Status != StatusDown {
			continue
		}
		if comp.Critical {
			r.Status = StatusDown
		} else if r.Status == StatusOK {
			r.Status = StatusDegraded
		}
	}
	return r
}
