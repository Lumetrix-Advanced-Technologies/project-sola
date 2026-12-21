// Package settings stores module settings (platform.module_settings) and
// computes effective values:
//
//	effective = manifest defaults ⊕ global override ⊕ tenant override   (deep merge)
//
// Objects merge recursively; arrays and scalars replace; a JSON null in an
// override removes the key (falls back to the layer below). Every write is
// validated against the module's manifest JSON Schema (on the merged result).
// Reads are served from a small TTL cache that is invalidated on write in
// this process (other processes converge within the TTL).
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/jsonschemax"
)

// DefaultTTL bounds cross-process staleness of cached settings.
const DefaultTTL = 10 * time.Second

// Spec is a module's settings contract (from its manifest).
type Spec struct {
	Schema   map[string]any `json:"schema"`
	Defaults map[string]any `json:"defaults"`
	compiled *jsonschemax.Schema
}

// Store reads and writes module settings.
type Store struct {
	db    *db.DB
	clk   clock.Clock
	ttl   time.Duration
	mu    sync.RWMutex
	specs map[string]*Spec
	cache map[cacheKey]cacheEntry
	// gen counts invalidations: a read that began before an invalidation must not store what it read (it may be
	// the layer the write just replaced), or the stale layer would be served until the TTL ran out.
	gen uint64
}

// testHookLoaded, when set (tests only), runs after a layer was read from the database and before it is cached.
var testHookLoaded func()

type cacheKey struct {
	module string
	tenant uuid.UUID // uuid.Nil = global layer
}

type cacheEntry struct {
	layer map[string]any // the stored override layer (nil = none)
	exp   time.Time
}

// NewStore builds a Store. ttl <= 0 uses DefaultTTL.
func NewStore(database *db.DB, clk clock.Clock, ttl time.Duration) *Store {
	if clk == nil {
		clk = clock.Real{}
	}
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &Store{db: database, clk: clk, ttl: ttl, specs: map[string]*Spec{}, cache: map[cacheKey]cacheEntry{}}
}

// Register declares a module's schema and defaults (called by the platform
// for every manifest at startup). Defaults must satisfy the schema.
func (s *Store) Register(moduleID string, schema, defaults map[string]any) error {
	sch, err := jsonschemax.Compile("settings/"+moduleID, schema)
	if err != nil {
		return fmt.Errorf("settings: %s: %w", moduleID, err)
	}
	if defaults == nil {
		defaults = map[string]any{}
	}
	defaults, err = cloneJSON(defaults)
	if err != nil {
		return fmt.Errorf("settings: %s defaults: %w", moduleID, err)
	}
	if err := sch.Validate(defaults); err != nil {
		return fmt.Errorf("settings: %s defaults do not satisfy schema: %w", moduleID, err)
	}
	s.mu.Lock()
	s.specs[moduleID] = &Spec{Schema: schema, Defaults: defaults, compiled: sch}
	s.mu.Unlock()
	return nil
}

// Spec returns a module's registered spec.
func (s *Store) Spec(moduleID string) (Spec, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sp, ok := s.specs[moduleID]
	if !ok {
		return Spec{}, false
	}
	return *sp, true
}

// Modules lists modules with registered specs.
func (s *Store) Modules() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.specs))
	for k := range s.specs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (s *Store) spec(moduleID string) (*Spec, error) {
	s.mu.RLock()
	sp, ok := s.specs[moduleID]
	s.mu.RUnlock()
	if !ok {
		return nil, apperr.NotFound("settings for module", moduleID)
	}
	return sp, nil
}

// Effective returns defaults ⊕ global ⊕ tenant for moduleID.
// tenantID uuid.Nil returns defaults ⊕ global.
func (s *Store) Effective(ctx context.Context, tenantID uuid.UUID, moduleID string) (map[string]any, error) {
	sp, err := s.spec(moduleID)
	if err != nil {
		return nil, err
	}
	global, err := s.layer(ctx, moduleID, uuid.Nil)
	if err != nil {
		return nil, err
	}
	out := DeepMerge(sp.Defaults, global)
	if tenantID != uuid.Nil {
		tl, err := s.layer(ctx, moduleID, tenantID)
		if err != nil {
			return nil, err
		}
		out = DeepMerge(out, tl)
	}
	return out, nil
}

// Decode unmarshals the effective settings into dst (a pointer to a struct
// with json tags).
func (s *Store) Decode(ctx context.Context, tenantID uuid.UUID, moduleID string, dst any) error {
	eff, err := s.Effective(ctx, tenantID, moduleID)
	if err != nil {
		return err
	}
	b, err := json.Marshal(eff)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

// Get returns the stored override layer (nil tenantID = global). Missing
// layer returns an empty map.
func (s *Store) Get(ctx context.Context, tenantID *uuid.UUID, moduleID string) (map[string]any, error) {
	if _, err := s.spec(moduleID); err != nil {
		return nil, err
	}
	l, err := s.layer(ctx, moduleID, deref(tenantID))
	if err != nil {
		return nil, err
	}
	if l == nil {
		l = map[string]any{}
	}
	return l, nil
}

func deref(p *uuid.UUID) uuid.UUID {
	if p == nil {
		return uuid.Nil
	}
	return *p
}

func (s *Store) layer(ctx context.Context, moduleID string, tenant uuid.UUID) (map[string]any, error) {
	k := cacheKey{moduleID, tenant}
	now := s.clk.Now()
	s.mu.RLock()
	ce, ok := s.cache[k]
	gen := s.gen
	s.mu.RUnlock()
	if ok && now.Before(ce.exp) {
		return cloneMap(ce.layer), nil
	}
	var raw []byte
	read := func(tx pgx.Tx) error {
		var q string
		var args []any
		if tenant == uuid.Nil {
			q, args = `SELECT data FROM platform.module_settings WHERE module_id=$1 AND tenant_id IS NULL`, []any{moduleID}
		} else {
			q, args = `SELECT data FROM platform.module_settings WHERE module_id=$1 AND tenant_id=$2`, []any{moduleID, tenant}
		}
		err := tx.QueryRow(ctx, q, args...).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	// Inside a caller's transaction (db.WithTx) read through it: a second pool connection here deadlocks the
	// pool under load (module_settings has no RLS, so any transaction may read it; see db.Ambient). A platform
	// transaction may have written settings it has not committed yet, so its reads are not cached.
	cacheIt := true
	var err error
	if tx, platform, ok := db.Ambient(ctx); ok {
		err, cacheIt = read(tx), !platform
	} else {
		err = s.db.InPlatformReadTx(ctx, read)
	}
	if err != nil {
		return nil, fmt.Errorf("settings: load %s: %w", moduleID, err)
	}
	var l map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &l); err != nil {
			return nil, fmt.Errorf("settings: decode %s: %w", moduleID, err)
		}
	}
	if testHookLoaded != nil {
		testHookLoaded()
	}
	if cacheIt {
		s.mu.Lock()
		if s.gen == gen { // no write invalidated the layer while it was read (see Store.gen; E2E suite 2026-12-02)
			s.cache[k] = cacheEntry{layer: l, exp: now.Add(s.ttl)}
		}
		s.mu.Unlock()
	}
	return cloneMap(l), nil
}

// Validate checks that writing values at the given scope would produce a
// valid effective document, without writing.
func (s *Store) Validate(ctx context.Context, tenantID *uuid.UUID, moduleID string, values map[string]any) error {
	sp, err := s.spec(moduleID)
	if err != nil {
		return err
	}
	values, err = cloneJSON(values)
	if err != nil {
		return apperr.Invalid("settings must be a JSON object: " + err.Error())
	}
	var merged map[string]any
	if tenantID == nil {
		merged = DeepMerge(sp.Defaults, values)
	} else {
		global, err := s.layer(ctx, moduleID, uuid.Nil)
		if err != nil {
			return err
		}
		merged = DeepMerge(DeepMerge(sp.Defaults, global), values)
	}
	return sp.compiled.Validate(merged)
}

// Set replaces the override layer at scope (nil tenantID = global) in its
// own platform transaction. Returns the new effective settings for the scope.
func (s *Store) Set(ctx context.Context, tenantID *uuid.UUID, moduleID string, values map[string]any, updatedBy string) (map[string]any, error) {
	err := s.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		return s.SetTx(ctx, tx, tenantID, moduleID, values, updatedBy)
	})
	s.invalidate(moduleID, deref(tenantID))
	if err != nil {
		return nil, err
	}
	return s.Effective(ctx, deref(tenantID), moduleID)
}

// SetTx is Set inside the caller's transaction (so ops can audit atomically).
// The tx must be a platform transaction (InPlatformTx).
func (s *Store) SetTx(ctx context.Context, tx pgx.Tx, tenantID *uuid.UUID, moduleID string, values map[string]any, updatedBy string) error {
	if err := s.Validate(ctx, tenantID, moduleID, values); err != nil {
		return err
	}
	// Explicit nulls are stored on purpose: at read time they remove the key
	// from the layer below (e.g. a tenant un-setting a global override).
	b, err := json.Marshal(values)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO platform.module_settings (module_id, tenant_id, data, updated_by, updated_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT ON CONSTRAINT module_settings_scope_uq
		DO UPDATE SET data = EXCLUDED.data, updated_by = EXCLUDED.updated_by,
		              updated_at = EXCLUDED.updated_at, version = platform.module_settings.version + 1`,
		moduleID, tenantID, b, updatedBy, s.clk.Now())
	s.invalidate(moduleID, deref(tenantID))
	if err != nil {
		return fmt.Errorf("settings: write %s: %w", moduleID, err)
	}
	return nil
}

// Reset deletes the override layer at scope.
func (s *Store) Reset(ctx context.Context, tenantID *uuid.UUID, moduleID string) error {
	if _, err := s.spec(moduleID); err != nil {
		return err
	}
	err := s.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		if tenantID == nil {
			_, err := tx.Exec(ctx, `DELETE FROM platform.module_settings WHERE module_id=$1 AND tenant_id IS NULL`, moduleID)
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM platform.module_settings WHERE module_id=$1 AND tenant_id=$2`, moduleID, *tenantID)
		return err
	})
	s.invalidate(moduleID, deref(tenantID))
	return err
}

// Overrides lists which tenants override moduleID (ops display).
func (s *Store) Overrides(ctx context.Context, moduleID string) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := s.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tenant_id FROM platform.module_settings WHERE module_id=$1 AND tenant_id IS NOT NULL ORDER BY updated_at DESC`, moduleID)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	})
	return out, err
}

// Invalidate drops cached layers (all modules when moduleID == "").
func (s *Store) Invalidate(moduleID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen++
	for k := range s.cache {
		if moduleID == "" || k.module == moduleID {
			delete(s.cache, k)
		}
	}
}

func (s *Store) invalidate(moduleID string, tenant uuid.UUID) {
	s.mu.Lock()
	s.gen++
	delete(s.cache, cacheKey{moduleID, tenant})
	s.mu.Unlock()
}

// DeepMerge returns base ⊕ over: nested objects merge recursively, arrays
// and scalars from over replace, and a nil value in over deletes the key.
// Inputs are not modified.
func DeepMerge(base, over map[string]any) map[string]any {
	out := cloneMap(base)
	if out == nil {
		out = map[string]any{}
	}
	for k, v := range over {
		if v == nil {
			delete(out, k)
			continue
		}
		if vm, ok := v.(map[string]any); ok {
			if bm, ok := out[k].(map[string]any); ok {
				out[k] = DeepMerge(bm, vm)
				continue
			}
			out[k] = cloneMap(vm)
			continue
		}
		out[k] = v
	}
	return out
}

func cloneMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if vm, ok := v.(map[string]any); ok {
			out[k] = cloneMap(vm)
			continue
		}
		if va, ok := v.([]any); ok {
			cp := make([]any, len(va))
			copy(cp, va)
			out[k] = cp
			continue
		}
		out[k] = v
	}
	return out
}

// cloneJSON normalises a Go map into plain JSON types (float64 numbers, []any).
func cloneJSON(m map[string]any) (map[string]any, error) {
	if m == nil {
		return map[string]any{}, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}
