// Package flags implements feature flags: manifest defaults, overridable
// globally and per tenant (platform.feature_flags). Resolution order:
// tenant override > global override > manifest default.
//
//	if d.Flags.Enabled(ctx, tenantID, "books.multi_currency") { ... }
package flags

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
)

// DefaultTTL bounds cross-process staleness when a change is not announced (platform/cachesync announces them).
const DefaultTTL = 10 * time.Second

// Def is a declared flag.
type Def struct {
	Key         string `json:"key"`
	Module      string `json:"module"`
	Description string `json:"description"`
	Default     bool   `json:"default"`
}

// State is a flag as seen for one scope.
type State struct {
	Def
	Global    *bool `json:"global"`    // global override, if any
	Tenant    *bool `json:"tenant"`    // tenant override, if any (only when a tenant was asked)
	Effective bool  `json:"effective"` // resolved value
}

// Store resolves flags.
type Store struct {
	db   *db.DB
	clk  clock.Clock
	ttl  time.Duration
	log  *slog.Logger
	mu   sync.RWMutex
	defs map[string]Def
	// cache: scope (uuid.Nil = global) -> key -> enabled
	cache map[uuid.UUID]scopeEntry
	// gen counts invalidations: a read that began before an invalidation must not store what it read (it may be
	// the value the write just replaced), or the stale value would be served until the TTL ran out.
	gen uint64
	// onWrite is told about every change this process made (platform/cachesync tells the other processes).
	onWrite func(scope uuid.UUID, all bool)
}

// testHookLoaded, when set (tests only), runs after a scope was read from the database and before it is cached.
var testHookLoaded func()

type scopeEntry struct {
	vals map[string]bool
	exp  time.Time
}

// NewStore builds a Store.
func NewStore(database *db.DB, clk clock.Clock, log *slog.Logger, ttl time.Duration) *Store {
	if clk == nil {
		clk = clock.Real{}
	}
	if log == nil {
		log = slog.Default()
	}
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &Store{db: database, clk: clk, ttl: ttl, log: log, defs: map[string]Def{}, cache: map[uuid.UUID]scopeEntry{}}
}

// Register declares a flag (from a manifest).
func (s *Store) Register(d Def) {
	s.mu.Lock()
	s.defs[d.Key] = d
	s.mu.Unlock()
}

// Defs lists declared flags sorted by key.
func (s *Store) Defs() []Def {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Def, 0, len(s.defs))
	for _, d := range s.defs {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// Enabled resolves key for tenantID (uuid.Nil = global scope only).
// Unknown flags are false (and logged). Lookup errors fall back to the
// default so a DB hiccup never flips behaviour unexpectedly.
func (s *Store) Enabled(ctx context.Context, tenantID uuid.UUID, key string) bool {
	s.mu.RLock()
	def, ok := s.defs[key]
	s.mu.RUnlock()
	if !ok {
		s.log.Warn("flags: unknown flag", "key", key)
		return false
	}
	if tenantID != uuid.Nil {
		tv, err := s.scope(ctx, tenantID)
		if err != nil {
			s.log.Error("flags: load tenant overrides", "err", err)
			return def.Default
		}
		if v, ok := tv[key]; ok {
			return v
		}
	}
	gv, err := s.scope(ctx, uuid.Nil)
	if err != nil {
		s.log.Error("flags: load global overrides", "err", err)
		return def.Default
	}
	if v, ok := gv[key]; ok {
		return v
	}
	return def.Default
}

func (s *Store) scope(ctx context.Context, tenant uuid.UUID) (map[string]bool, error) {
	now := s.clk.Now()
	s.mu.RLock()
	e, ok := s.cache[tenant]
	gen := s.gen
	s.mu.RUnlock()
	if ok && now.Before(e.exp) {
		return e.vals, nil
	}
	vals := map[string]bool{}
	read := func(tx pgx.Tx) error {
		var rows pgx.Rows
		var err error
		if tenant == uuid.Nil {
			rows, err = tx.Query(ctx, `SELECT key, enabled FROM platform.feature_flags WHERE tenant_id IS NULL`)
		} else {
			rows, err = tx.Query(ctx, `SELECT key, enabled FROM platform.feature_flags WHERE tenant_id = $1`, tenant)
		}
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			var v bool
			if err := rows.Scan(&k, &v); err != nil {
				return err
			}
			vals[k] = v
		}
		return rows.Err()
	}
	// Inside a caller's transaction read through it (feature_flags has no RLS): a second pool connection here
	// deadlocks the pool under load (db.Ambient). Platform transactions may hold uncommitted flag writes: not cached.
	cacheIt := true
	var err error
	if tx, platform, ok := db.Ambient(ctx); ok {
		err, cacheIt = read(tx), !platform
	} else {
		err = s.db.InPlatformReadTx(ctx, read)
	}
	if err != nil {
		return nil, err
	}
	if testHookLoaded != nil {
		testHookLoaded()
	}
	if cacheIt {
		s.mu.Lock()
		// Found by the E2E suite (2026-12-02, an operator's per-tenant kill switch not taking effect): a consumer
		// read the scope just before ops committed a flag change and cached it just after ops invalidated, so the
		// old value was served for the whole TTL. Only a read that saw no invalidation meanwhile may be cached.
		if s.gen == gen {
			s.cache[tenant] = scopeEntry{vals: vals, exp: now.Add(s.ttl)}
		}
		s.mu.Unlock()
	}
	return vals, nil
}

// Set writes an override (nil tenantID = global).
func (s *Store) Set(ctx context.Context, tenantID *uuid.UUID, key string, enabled bool, updatedBy string) error {
	err := s.db.InPlatformTx(ctx, func(tx pgx.Tx) error { return s.SetTx(ctx, tx, tenantID, key, enabled, updatedBy) })
	s.invalidate(tenantID) // again after the commit: a read between SetTx and the commit saw the old value
	return err
}

// SetTx is Set inside a platform transaction (audit atomically).
func (s *Store) SetTx(ctx context.Context, tx pgx.Tx, tenantID *uuid.UUID, key string, enabled bool, updatedBy string) error {
	s.mu.RLock()
	_, ok := s.defs[key]
	s.mu.RUnlock()
	if !ok {
		return apperr.NotFound("flag", key)
	}
	_, err := tx.Exec(ctx, `INSERT INTO platform.feature_flags (key, tenant_id, enabled, updated_by, updated_at)
		VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT ON CONSTRAINT feature_flags_scope_uq
		DO UPDATE SET enabled = EXCLUDED.enabled, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`,
		key, tenantID, enabled, updatedBy, s.clk.Now())
	s.invalidate(tenantID)
	if err != nil {
		return fmt.Errorf("flags: set %s: %w", key, err)
	}
	return nil
}

// Clear removes an override (nil tenantID = global).
func (s *Store) Clear(ctx context.Context, tenantID *uuid.UUID, key string) error {
	err := s.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if tenantID == nil {
			_, err := tx.Exec(ctx, `DELETE FROM platform.feature_flags WHERE key=$1 AND tenant_id IS NULL`, key)
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM platform.feature_flags WHERE key=$1 AND tenant_id=$2`, key, *tenantID)
		return err
	})
	s.invalidate(tenantID)
	return err
}

func (s *Store) invalidate(tenantID *uuid.UUID) {
	scope := uuid.Nil
	if tenantID != nil {
		scope = *tenantID
	}
	s.ForgetCached(scope)
	s.told(scope, false)
}

// Invalidate drops all cached overrides.
func (s *Store) Invalidate() {
	s.ForgetAll()
	s.told(uuid.Nil, true)
}

func (s *Store) told(scope uuid.UUID, all bool) {
	s.mu.RLock()
	fn := s.onWrite
	s.mu.RUnlock()
	if fn != nil {
		fn(scope, all)
	}
}

// ForgetCached drops the cached overrides of one scope (uuid.Nil = global) without telling anyone: another process
// wrote them (platform/cachesync).
func (s *Store) ForgetCached(scope uuid.UUID) {
	s.mu.Lock()
	s.gen++
	delete(s.cache, scope)
	s.mu.Unlock()
}

// ForgetAll drops every cached override without telling anyone (platform/cachesync).
func (s *Store) ForgetAll() {
	s.mu.Lock()
	s.gen++
	s.cache = map[uuid.UUID]scopeEntry{}
	s.mu.Unlock()
}

// OnWrite registers fn, called after this process changed overrides (scope uuid.Nil = global; all = every scope):
// platform/cachesync passes it on to the other processes.
func (s *Store) OnWrite(fn func(scope uuid.UUID, all bool)) {
	s.mu.Lock()
	s.onWrite = fn
	s.mu.Unlock()
}

// List returns every declared flag with overrides for the scope
// (tenantID nil = global view).
func (s *Store) List(ctx context.Context, tenantID *uuid.UUID) ([]State, error) {
	gv, err := s.scope(ctx, uuid.Nil)
	if err != nil {
		return nil, err
	}
	var tv map[string]bool
	if tenantID != nil {
		if tv, err = s.scope(ctx, *tenantID); err != nil {
			return nil, err
		}
	}
	var out []State
	for _, d := range s.Defs() {
		st := State{Def: d, Effective: d.Default}
		if v, ok := gv[d.Key]; ok {
			v := v
			st.Global = &v
			st.Effective = v
		}
		if tv != nil {
			if v, ok := tv[d.Key]; ok {
				v := v
				st.Tenant = &v
				st.Effective = v
			}
		}
		out = append(out, st)
	}
	return out, nil
}
