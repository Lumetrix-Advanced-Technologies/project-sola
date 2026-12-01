// Package ports is the typed service locator for cross-module ports
// (contract §7). Providers register an implementation keyed by the port's
// interface type during Init; consumers resolve it — lazily, at call time,
// when the provider is not one of their declared DependsOn modules.
//
//	// stock.Init:
//	ports.Provide[contracts.Inventory](d.Ports, svc)
//	// sales, at call time:
//	inv, err := ports.Get[contracts.Inventory](d.Ports)
package ports

import (
	"fmt"
	"reflect"
	"sort"
	"sync"

	"github.com/patihash/sola/core/internal/platform/apperr"
)

// Registry maps a port type to its implementation. Safe for concurrent use.
type Registry struct {
	mu sync.RWMutex
	m  map[reflect.Type]entry
}

type entry struct {
	impl     any
	provider string
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{m: map[reflect.Type]entry{}} }

// Provide registers impl as the implementation of T. Providing the same
// port twice panics (a programming error caught at startup).
func Provide[T any](r *Registry, impl T) { ProvideAs[T](r, "", impl) }

// ProvideAs is Provide recording which module provides the port (for ops).
func ProvideAs[T any](r *Registry, provider string, impl T) {
	t := reflect.TypeFor[T]()
	if any(impl) == nil {
		panic(fmt.Sprintf("ports: nil implementation for %v", t))
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.m[t]; dup {
		panic(fmt.Sprintf("ports: %v provided twice", t))
	}
	r.m[t] = entry{impl: impl, provider: provider}
}

// Replace registers or overrides T (tests: swap a real port for a fake).
func Replace[T any](r *Registry, impl T) {
	t := reflect.TypeFor[T]()
	r.mu.Lock()
	r.m[t] = entry{impl: impl, provider: "replace"}
	r.mu.Unlock()
}

// Get resolves T. The error is apperr 503 port_unavailable when no module
// provides it (e.g. provider module not registered).
func Get[T any](r *Registry) (T, error) {
	t := reflect.TypeFor[T]()
	r.mu.RLock()
	e, ok := r.m[t]
	r.mu.RUnlock()
	if !ok {
		var zero T
		return zero, apperr.Unavailable("port_unavailable", fmt.Sprintf("port %v is not provided by any registered module", t))
	}
	return e.impl.(T), nil
}

// MustGet resolves T or panics.
func MustGet[T any](r *Registry) T {
	v, err := Get[T](r)
	if err != nil {
		panic(err)
	}
	return v
}

// Has reports whether T is provided.
func Has[T any](r *Registry) bool {
	_, err := Get[T](r)
	return err == nil
}

// Lazy returns a resolver func for T to keep in a struct and call when needed.
func Lazy[T any](r *Registry) func() (T, error) {
	return func() (T, error) { return Get[T](r) }
}

// Info describes a provided port.
type Info struct {
	Port     string `json:"port"`
	Provider string `json:"provider"`
}

// List returns all provided ports, sorted by name (ops display).
func (r *Registry) List() []Info {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Info, 0, len(r.m))
	for t, e := range r.m {
		out = append(out, Info{Port: t.String(), Provider: e.provider})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}
