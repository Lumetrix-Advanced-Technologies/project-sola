package module

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/patihash/owletly/core/internal/platform/events"
)

// Registry holds modules in topological DependsOn order (dependencies first).
type Registry struct {
	order []Module
	byID  map[string]Module
}

// Options tune registry construction.
type Options struct {
	// IgnoreMissingDeps drops DependsOn edges to modules that are not
	// registered instead of failing. testkit uses it so a module can be
	// tested without its dependencies (ports are faked instead).
	IgnoreMissingDeps bool
}

// NewRegistry validates manifests and sorts mods topologically. It fails on
// duplicate ids, invalid manifests, missing dependencies and cycles.
func NewRegistry(mods ...Module) (*Registry, error) { return NewRegistryWith(Options{}, mods...) }

// NewRegistryWith is NewRegistry with options.
func NewRegistryWith(opts Options, mods ...Module) (*Registry, error) {
	byID := make(map[string]Module, len(mods))
	ids := make([]string, 0, len(mods))
	var errs []error
	for _, m := range mods {
		if m == nil {
			errs = append(errs, errors.New("module: nil module"))
			continue
		}
		man := m.Manifest()
		if err := ValidateManifest(man); err != nil {
			errs = append(errs, err)
			continue
		}
		if _, dup := byID[man.ID]; dup {
			errs = append(errs, fmt.Errorf("module %q registered twice", man.ID))
			continue
		}
		byID[man.ID] = m
		ids = append(ids, man.ID)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	deps := make(map[string][]string, len(ids))
	for _, id := range ids {
		for _, dep := range byID[id].Manifest().DependsOn {
			if _, ok := byID[dep]; !ok {
				if opts.IgnoreMissingDeps {
					continue
				}
				errs = append(errs, fmt.Errorf("module %q depends on %q, which is not registered", id, dep))
				continue
			}
			deps[id] = append(deps[id], dep)
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	order, err := TopoSort(ids, deps)
	if err != nil {
		return nil, err
	}
	r := &Registry{byID: byID}
	for _, id := range order {
		r.order = append(r.order, byID[id])
	}
	return r, nil
}

// MustRegistry is NewRegistry that panics (static module lists).
func MustRegistry(mods ...Module) *Registry {
	r, err := NewRegistry(mods...)
	if err != nil {
		panic(err)
	}
	return r
}

// TopoSort orders ids so that every id comes after its deps. Among nodes that
// are ready at the same time the input order is kept (deterministic). A cycle
// is reported with its path, e.g. "a -> b -> a".
func TopoSort(ids []string, deps map[string][]string) ([]string, error) {
	pos := make(map[string]int, len(ids))
	for i, id := range ids {
		pos[id] = i
	}
	indeg := make(map[string]int, len(ids))
	dependents := map[string][]string{}
	for _, id := range ids {
		for _, d := range deps[id] {
			if _, ok := pos[d]; !ok {
				return nil, fmt.Errorf("module %q depends on unknown %q", id, d)
			}
			indeg[id]++
			dependents[d] = append(dependents[d], id)
		}
	}
	var ready []string
	for _, id := range ids {
		if indeg[id] == 0 {
			ready = append(ready, id)
		}
	}
	out := make([]string, 0, len(ids))
	for len(ready) > 0 {
		sort.SliceStable(ready, func(i, j int) bool { return pos[ready[i]] < pos[ready[j]] })
		n := ready[0]
		ready = ready[1:]
		out = append(out, n)
		for _, m := range dependents[n] {
			indeg[m]--
			if indeg[m] == 0 {
				ready = append(ready, m)
			}
		}
	}
	if len(out) != len(ids) {
		return nil, fmt.Errorf("module dependency cycle: %s", findCycle(ids, deps))
	}
	return out, nil
}

func findCycle(ids []string, deps map[string][]string) string {
	const (
		white = iota
		grey
		black
	)
	color := map[string]int{}
	var stack []string
	var found []string
	var visit func(string) bool
	visit = func(n string) bool {
		color[n] = grey
		stack = append(stack, n)
		for _, d := range deps[n] {
			if color[d] == grey {
				for i, s := range stack {
					if s == d {
						found = append(append([]string{}, stack[i:]...), d)
						return true
					}
				}
			}
			if color[d] == white && visit(d) {
				return true
			}
		}
		stack = stack[:len(stack)-1]
		color[n] = black
		return false
	}
	for _, id := range ids {
		if color[id] == white && visit(id) {
			return strings.Join(found, " -> ")
		}
	}
	return "unknown"
}

// Modules returns modules in topological order (dependencies first).
func (r *Registry) Modules() []Module { return append([]Module(nil), r.order...) }

// Get returns the module with id.
func (r *Registry) Get(id string) (Module, bool) {
	m, ok := r.byID[id]
	return m, ok
}

// IDs returns module ids in topological order.
func (r *Registry) IDs() []string {
	out := make([]string, len(r.order))
	for i, m := range r.order {
		out[i] = m.Manifest().ID
	}
	return out
}

// Manifests returns every manifest in topological order.
func (r *Registry) Manifests() []Manifest {
	out := make([]Manifest, len(r.order))
	for i, m := range r.order {
		out[i] = m.Manifest()
	}
	return out
}

// Manifest returns one module's manifest.
func (r *Registry) Manifest(id string) (Manifest, bool) {
	m, ok := r.byID[id]
	if !ok {
		return Manifest{}, false
	}
	return m.Manifest(), true
}

// Action finds an action spec by key across all modules.
func (r *Registry) Action(key string) (Module, ActionSpec, bool) {
	for _, m := range r.order {
		for _, a := range m.Manifest().Actions {
			if a.Key == key {
				return m, a, true
			}
		}
	}
	return nil, ActionSpec{}, false
}

// Capabilities reports which optional interfaces a module implements.
type Capabilities struct {
	Router        bool `json:"router"`
	PublicRouter  bool `json:"public_router"`
	HookRouter    bool `json:"hook_router"`
	Subscriber    bool `json:"subscriber"`
	ActionRunner  bool `json:"action_runner"`
	HealthChecker bool `json:"health_checker"`
	Starter       bool `json:"starter"`
	Seeder        bool `json:"seeder"`
	Migrations    bool `json:"migrations"`
}

// CapabilitiesOf inspects m.
func CapabilitiesOf(m Module) Capabilities {
	_, router := m.(Router)
	_, pub := m.(PublicRouter)
	_, hook := m.(HookRouter)
	_, sub := m.(Subscriber)
	_, act := m.(ActionRunner)
	_, hc := m.(HealthChecker)
	_, st := m.(Starter)
	_, sd := m.(Seeder)
	return Capabilities{Router: router, PublicRouter: pub, HookRouter: hook, Subscriber: sub, ActionRunner: act,
		HealthChecker: hc, Starter: st, Seeder: sd, Migrations: m.Migrations() != nil}
}

var (
	idRe     = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}$`)
	keyRe    = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_*]*)+$`)
	semverRe = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$`)
	colorRe  = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
)

// ValidateManifest checks naming rules: every permission, flag, action and
// published event is prefixed with the module id.
func ValidateManifest(m Manifest) error {
	var errs []error
	bad := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("manifest %q: "+format, append([]any{m.ID}, args...)...))
	}
	if !idRe.MatchString(m.ID) {
		bad("id must match %s", idRe)
	}
	if m.Name == "" {
		bad("name is required")
	}
	if m.Product == "" {
		bad("product is required")
	}
	if !semverRe.MatchString(m.Version) {
		bad("version %q is not semver", m.Version)
	}
	if m.Color != "" && !colorRe.MatchString(m.Color) {
		bad("color %q is not #RRGGBB", m.Color)
	}
	switch m.Tier {
	case TierPlatform, TierCore, TierSuite, TierExtension:
	default:
		bad("tier %q must be platform|core|suite|extension", m.Tier)
	}
	prefix := m.ID + "."
	seen := map[string]bool{}
	check := func(kind, key string) {
		if !strings.HasPrefix(key, prefix) || !keyRe.MatchString(key) {
			bad("%s %q must look like %s<name>", kind, key, prefix)
		}
		if seen[kind+key] {
			bad("%s %q declared twice", kind, key)
		}
		seen[kind+key] = true
	}
	for _, p := range m.Permissions {
		check("permission", p.Key)
	}
	for _, f := range m.Flags {
		check("flag", f.Key)
	}
	for _, a := range m.Actions {
		check("action", a.Key)
		if a.Scope != ScopeTenant && a.Scope != ScopeGlobal {
			bad("action %q scope must be tenant|global", a.Key)
		}
		if a.Title == "" {
			bad("action %q needs a title", a.Key)
		}
	}
	for _, t := range m.Publishes {
		if !events.ValidType(t) || !strings.HasPrefix(t, prefix) {
			bad("published event %q must be %s<entity>.<past_tense_verb>", t, prefix)
		}
	}
	for _, d := range m.DependsOn {
		if d == m.ID {
			bad("depends on itself")
		}
	}
	return errors.Join(errs...)
}
