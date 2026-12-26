// Package tenancy owns tenants (platform.tenants), per-tenant module
// enablement (platform.tenant_modules) and kill switches
// (platform.kill_switches). The HTTP module guard calls Check on every
// /v1/{module} request.
//
// Semantics:
//   - A new tenant gets every registered module enabled.
//   - A module with no tenant_modules row (added after the tenant was
//     created) counts as enabled.
//   - A kill switch is global (tenant NULL) or per tenant; either kills.
//     Killed → 503 module_killed. Disabled → 403 module_disabled.
package tenancy

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/clock"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/ids"
)

// Tenant statuses.
const (
	StatusActive    = "active"
	StatusSuspended = "suspended"
	StatusArchived  = "archived"
)

// Tenant is a customer workspace.
type Tenant struct {
	ID        uuid.UUID      `json:"id"`
	Slug      string         `json:"slug"`
	Name      string         `json:"name"`
	Status    string         `json:"status" ts:"TenantStatus | (string & {})"`
	Country   string         `json:"country"`
	Currency  string         `json:"currency"`
	Timezone  string         `json:"timezone"`
	Locale    string         `json:"locale"`
	Plan      string         `json:"plan"`
	Metadata  map[string]any `json:"metadata" ts:"?"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
}

// NewTenant is the input to CreateTenant.
type NewTenant struct {
	ID       uuid.UUID // optional; generated when Nil
	Slug     string
	Name     string
	Country  string // default BD
	Currency string // default BDT
	Timezone string // default Asia/Dhaka
	Locale   string // default bn-BD
	Plan     string // default trial
}

// KillSwitch is an engaged kill switch.
type KillSwitch struct {
	ID        uuid.UUID  `json:"id"`
	ModuleID  string     `json:"module_id"`
	TenantID  *uuid.UUID `json:"tenant_id"`
	Reason    string     `json:"reason"`
	EngagedBy string     `json:"engaged_by"`
	EngagedAt time.Time  `json:"engaged_at"`
}

// ModuleCount is enablement totals for one module across tenants.
type ModuleCount struct {
	Enabled  int `json:"enabled"`
	Disabled int `json:"disabled"`
}

// Store implements tenancy operations.
type Store struct {
	db      *db.DB
	clk     clock.Clock
	modules []string
	ttl     time.Duration

	mu    sync.RWMutex
	state *snapshot
	// onWrite is told when this process changed what the guard reads (platform/cachesync tells the others).
	onWrite func()
}

// snapshot caches kill switches and disabled modules for the guard.
type snapshot struct {
	exp      time.Time
	killed   map[string]map[uuid.UUID]bool // module -> tenant (Nil = global)
	disabled map[uuid.UUID]map[string]bool // tenant -> module
	status   map[uuid.UUID]string          // tenant -> status (only non-active tracked)
}

// DefaultTTL bounds cross-process staleness of guard decisions when a change is not announced (platform/cachesync).
const DefaultTTL = 5 * time.Second

// NewStore builds a Store. modules is every registered module id (enabled on
// tenant creation).
func NewStore(database *db.DB, clk clock.Clock, modules []string, ttl time.Duration) *Store {
	if clk == nil {
		clk = clock.Real{}
	}
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	return &Store{db: database, clk: clk, modules: append([]string(nil), modules...), ttl: ttl}
}

// SetModules replaces the list of known module ids.
func (s *Store) SetModules(modules []string) {
	s.mu.Lock()
	s.modules = append([]string(nil), modules...)
	s.mu.Unlock()
}

// ModuleIDs returns the known module ids.
func (s *Store) ModuleIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.modules...)
}

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)

// ValidSlug reports whether slug is acceptable (lowercase, digits, dashes).
func ValidSlug(slug string) bool { return slugRe.MatchString(slug) }

// CreateTenant creates a tenant with all modules enabled.
func (s *Store) CreateTenant(ctx context.Context, in NewTenant) (Tenant, error) {
	var t Tenant
	err := s.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var err error
		t, err = s.CreateTenantTx(ctx, tx, in)
		return err
	})
	return t, err
}

// CreateTenantTx is CreateTenant inside a platform transaction.
func (s *Store) CreateTenantTx(ctx context.Context, tx pgx.Tx, in NewTenant) (Tenant, error) {
	in.Slug = strings.ToLower(strings.TrimSpace(in.Slug))
	in.Name = strings.TrimSpace(in.Name)
	var fes []apperr.FieldError
	if !ValidSlug(in.Slug) {
		fes = append(fes, apperr.Field("slug", "invalid_slug", "use 2-63 lowercase letters, digits or dashes"))
	}
	if in.Name == "" || len(in.Name) > 200 {
		fes = append(fes, apperr.Field("name", "required", "name is required (max 200 chars)"))
	}
	if len(fes) > 0 {
		return Tenant{}, apperr.Invalid("invalid tenant", fes...)
	}
	if in.ID == uuid.Nil {
		in.ID = ids.New()
	}
	def := func(v, d string) string {
		if strings.TrimSpace(v) == "" {
			return d
		}
		return v
	}
	now := s.clk.Now()
	t := Tenant{
		ID: in.ID, Slug: in.Slug, Name: in.Name, Status: StatusActive,
		Country: strings.ToUpper(def(in.Country, "BD")), Currency: strings.ToUpper(def(in.Currency, "BDT")),
		Timezone: def(in.Timezone, "Asia/Dhaka"), Locale: def(in.Locale, "bn-BD"), Plan: def(in.Plan, "trial"),
		Metadata: map[string]any{}, CreatedAt: now, UpdatedAt: now,
	}
	_, err := tx.Exec(ctx, `INSERT INTO platform.tenants (id, slug, name, status, country, currency, timezone, locale, plan, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$10)`,
		t.ID, t.Slug, t.Name, t.Status, t.Country, t.Currency, t.Timezone, t.Locale, t.Plan, now)
	if err != nil {
		if apperr.IsConflict(err) {
			return Tenant{}, apperr.Conflict("slug_taken", fmt.Sprintf("tenant slug %q is taken", t.Slug))
		}
		return Tenant{}, err
	}
	for _, m := range s.ModuleIDs() {
		if _, err := tx.Exec(ctx, `INSERT INTO platform.tenant_modules (tenant_id, module_id, enabled, updated_by, updated_at)
			VALUES ($1,$2,true,'system:provisioning',$3) ON CONFLICT DO NOTHING`, t.ID, m, now); err != nil {
			return Tenant{}, err
		}
	}
	s.Invalidate()
	return t, nil
}

const tenantCols = `id, slug::text, name, status, country, currency, timezone, locale, plan, metadata, created_at, updated_at`

func scanTenant(row pgx.Row) (Tenant, error) {
	var t Tenant
	err := row.Scan(&t.ID, &t.Slug, &t.Name, &t.Status, &t.Country, &t.Currency, &t.Timezone, &t.Locale, &t.Plan, &t.Metadata, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Tenant{}, apperr.NotFound("tenant", nil)
	}
	return t, err
}

// GetTenant loads a tenant by id.
//
// Inside a caller's transaction (db.WithTx) the row is read through it: platform.tenants has no row-level
// security, and opening a second transaction there waits for a second pool connection — under load every request
// holds one and waits for another, and the pool deadlocks until the requests time out. Found by the E2E suite
// (2026-12-02): sales prices an order inside its transaction and asks books for the workspace's tax regime, which
// reads the workspace profile (identity → GetTenant); 12 concurrent checkout submits all hung for 60 s.
func (s *Store) GetTenant(ctx context.Context, id uuid.UUID) (Tenant, error) {
	var t Tenant
	read := func(tx pgx.Tx) error {
		var err error
		t, err = scanTenant(tx.QueryRow(ctx, `SELECT `+tenantCols+` FROM platform.tenants WHERE id=$1`, id))
		return err
	}
	if tx, _, ok := db.Ambient(ctx); ok {
		return t, read(tx)
	}
	err := s.db.InPlatformReadTx(ctx, read)
	return t, err
}

// TenantBySlug loads a tenant by slug.
func (s *Store) TenantBySlug(ctx context.Context, slug string) (Tenant, error) {
	var t Tenant
	err := s.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		var err error
		t, err = scanTenant(tx.QueryRow(ctx, `SELECT `+tenantCols+` FROM platform.tenants WHERE slug=$1`, strings.ToLower(slug)))
		return err
	})
	return t, err
}

// ListTenants returns tenants ordered by creation (oldest first), with a
// keyset cursor on id (UUIDv7 = time ordered). q filters by slug/name.
func (s *Store) ListTenants(ctx context.Context, q string, limit int, after uuid.UUID) ([]Tenant, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []Tenant
	err := s.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+tenantCols+` FROM platform.tenants
			WHERE ($1 = '' OR slug::text ILIKE '%' || $1 || '%' OR name ILIKE '%' || $1 || '%')
			  AND id > $2
			ORDER BY id LIMIT $3`, q, after, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			t, err := scanTenant(rows)
			if err != nil {
				return err
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	return out, err
}

// TenantPatch updates selected tenant fields (nil = unchanged).
type TenantPatch struct {
	Name     *string        `json:"name"`
	Status   *string        `json:"status"`
	Plan     *string        `json:"plan"`
	Timezone *string        `json:"timezone"`
	Locale   *string        `json:"locale"`
	Metadata map[string]any `json:"metadata"`
}

// UpdateTenant applies p and returns before/after.
func (s *Store) UpdateTenant(ctx context.Context, id uuid.UUID, p TenantPatch) (before, after Tenant, err error) {
	err = s.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		before, after, err = s.UpdateTenantTx(ctx, tx, id, p)
		return err
	})
	return
}

// UpdateTenantTx is UpdateTenant inside a platform transaction.
func (s *Store) UpdateTenantTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, p TenantPatch) (before, after Tenant, err error) {
	before, err = scanTenant(tx.QueryRow(ctx, `SELECT `+tenantCols+` FROM platform.tenants WHERE id=$1 FOR UPDATE`, id))
	if err != nil {
		return
	}
	after = before
	if p.Name != nil {
		after.Name = strings.TrimSpace(*p.Name)
	}
	if p.Status != nil {
		switch *p.Status {
		case StatusActive, StatusSuspended, StatusArchived:
			after.Status = *p.Status
		default:
			err = apperr.Invalid("invalid status", apperr.Field("status", "invalid", "active|suspended|archived"))
			return
		}
	}
	if p.Plan != nil {
		after.Plan = *p.Plan
	}
	if p.Timezone != nil {
		if _, lerr := time.LoadLocation(*p.Timezone); lerr != nil {
			err = apperr.Invalid("invalid timezone", apperr.Field("timezone", "invalid", lerr.Error()))
			return
		}
		after.Timezone = *p.Timezone
	}
	if p.Locale != nil {
		after.Locale = *p.Locale
	}
	if p.Metadata != nil {
		after.Metadata = p.Metadata
	}
	after.UpdatedAt = s.clk.Now()
	_, err = tx.Exec(ctx, `UPDATE platform.tenants SET name=$2, status=$3, plan=$4, timezone=$5, locale=$6, metadata=$7, updated_at=$8 WHERE id=$1`,
		id, after.Name, after.Status, after.Plan, after.Timezone, after.Locale, after.Metadata, after.UpdatedAt)
	s.Invalidate()
	return
}

// Modules returns module -> enabled for a tenant (all known modules).
func (s *Store) Modules(ctx context.Context, tenantID uuid.UUID) (map[string]bool, error) {
	out := map[string]bool{}
	for _, m := range s.ModuleIDs() {
		out[m] = true
	}
	err := s.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT module_id, enabled FROM platform.tenant_modules WHERE tenant_id=$1`, tenantID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m string
			var en bool
			if err := rows.Scan(&m, &en); err != nil {
				return err
			}
			out[m] = en
		}
		return rows.Err()
	})
	return out, err
}

// SetModuleEnabled enables/disables a module for a tenant.
func (s *Store) SetModuleEnabled(ctx context.Context, tenantID uuid.UUID, moduleID string, enabled bool, by string) error {
	return s.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		return s.SetModuleEnabledTx(ctx, tx, tenantID, moduleID, enabled, by)
	})
}

// SetModuleEnabledTx is SetModuleEnabled inside a platform transaction.
func (s *Store) SetModuleEnabledTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, moduleID string, enabled bool, by string) error {
	if !s.known(moduleID) {
		return apperr.NotFound("module", moduleID)
	}
	_, err := tx.Exec(ctx, `INSERT INTO platform.tenant_modules (tenant_id, module_id, enabled, updated_by, updated_at)
		VALUES ($1,$2,$3,$4,$5)
		ON CONFLICT (tenant_id, module_id) DO UPDATE SET enabled=EXCLUDED.enabled, updated_by=EXCLUDED.updated_by, updated_at=EXCLUDED.updated_at`,
		tenantID, moduleID, enabled, by, s.clk.Now())
	s.Invalidate()
	return err
}

func (s *Store) known(moduleID string) bool {
	for _, m := range s.ModuleIDs() {
		if m == moduleID {
			return true
		}
	}
	return false
}

// EnablementCounts returns per-module enabled/disabled tenant counts.
func (s *Store) EnablementCounts(ctx context.Context) (map[string]ModuleCount, error) {
	out := map[string]ModuleCount{}
	var total int
	err := s.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform.tenants WHERE status <> 'archived'`).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT tm.module_id, count(*) FILTER (WHERE NOT tm.enabled)
			FROM platform.tenant_modules tm JOIN platform.tenants t ON t.id = tm.tenant_id
			WHERE t.status <> 'archived' GROUP BY tm.module_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		disabled := map[string]int{}
		for rows.Next() {
			var m string
			var n int
			if err := rows.Scan(&m, &n); err != nil {
				return err
			}
			disabled[m] = n
		}
		for _, m := range s.ModuleIDs() {
			out[m] = ModuleCount{Enabled: total - disabled[m], Disabled: disabled[m]}
		}
		return rows.Err()
	})
	return out, err
}

// Kill engages a kill switch (tenantID nil = global).
func (s *Store) Kill(ctx context.Context, moduleID string, tenantID *uuid.UUID, reason, by string) (KillSwitch, error) {
	var ks KillSwitch
	err := s.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var err error
		ks, err = s.KillTx(ctx, tx, moduleID, tenantID, reason, by)
		return err
	})
	return ks, err
}

// KillTx is Kill inside a platform transaction.
func (s *Store) KillTx(ctx context.Context, tx pgx.Tx, moduleID string, tenantID *uuid.UUID, reason, by string) (KillSwitch, error) {
	if !s.known(moduleID) {
		return KillSwitch{}, apperr.NotFound("module", moduleID)
	}
	ks := KillSwitch{ID: ids.New(), ModuleID: moduleID, TenantID: tenantID, Reason: reason, EngagedBy: by, EngagedAt: s.clk.Now()}
	err := tx.QueryRow(ctx, `INSERT INTO platform.kill_switches (id, module_id, tenant_id, reason, engaged_by, engaged_at)
		VALUES ($1,$2,$3,$4,$5,$6)
		ON CONFLICT ON CONSTRAINT kill_switches_scope_uq DO UPDATE SET reason=EXCLUDED.reason, engaged_by=EXCLUDED.engaged_by, engaged_at=EXCLUDED.engaged_at
		RETURNING id`, ks.ID, ks.ModuleID, ks.TenantID, ks.Reason, ks.EngagedBy, ks.EngagedAt).Scan(&ks.ID)
	s.Invalidate()
	return ks, err
}

// Revive releases a kill switch (tenantID nil = global). Returns false if none was engaged.
func (s *Store) Revive(ctx context.Context, moduleID string, tenantID *uuid.UUID) (bool, error) {
	var n int64
	err := s.db.InPlatformTx(ctx, func(tx pgx.Tx) error {
		var err error
		n, err = s.ReviveTx(ctx, tx, moduleID, tenantID)
		return err
	})
	return n > 0, err
}

// ReviveTx is Revive inside a platform transaction; returns rows removed.
func (s *Store) ReviveTx(ctx context.Context, tx pgx.Tx, moduleID string, tenantID *uuid.UUID) (int64, error) {
	var tag interface{ RowsAffected() int64 }
	var err error
	if tenantID == nil {
		tag, err = tx.Exec(ctx, `DELETE FROM platform.kill_switches WHERE module_id=$1 AND tenant_id IS NULL`, moduleID)
	} else {
		tag, err = tx.Exec(ctx, `DELETE FROM platform.kill_switches WHERE module_id=$1 AND tenant_id=$2`, moduleID, *tenantID)
	}
	s.Invalidate()
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// KillSwitches lists engaged switches (moduleID "" = all).
func (s *Store) KillSwitches(ctx context.Context, moduleID string) ([]KillSwitch, error) {
	var out []KillSwitch
	err := s.db.InPlatformReadTx(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, module_id, tenant_id, reason, engaged_by, engaged_at FROM platform.kill_switches
			WHERE ($1 = '' OR module_id = $1) ORDER BY engaged_at DESC`, moduleID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k KillSwitch
			if err := rows.Scan(&k.ID, &k.ModuleID, &k.TenantID, &k.Reason, &k.EngagedBy, &k.EngagedAt); err != nil {
				return err
			}
			out = append(out, k)
		}
		return rows.Err()
	})
	return out, err
}

// Invalidate drops the guard snapshot (next check reloads) after a change this process made, and announces it.
func (s *Store) Invalidate() {
	s.ForgetCached()
	s.mu.RLock()
	fn := s.onWrite
	s.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

// ForgetCached drops the guard snapshot without telling anyone: another process changed it (platform/cachesync).
func (s *Store) ForgetCached() {
	s.mu.Lock()
	s.state = nil
	s.mu.Unlock()
}

// OnWrite registers fn, called after this process changed kill switches, module enablement or a tenant's status:
// platform/cachesync passes it on to the other processes (a kill switch then holds in the worker at once too).
func (s *Store) OnWrite(fn func()) {
	s.mu.Lock()
	s.onWrite = fn
	s.mu.Unlock()
}

func (s *Store) snap(ctx context.Context) (*snapshot, error) {
	now := s.clk.Now()
	s.mu.RLock()
	st := s.state
	s.mu.RUnlock()
	if st != nil && now.Before(st.exp) {
		return st, nil
	}
	st = &snapshot{exp: now.Add(s.ttl), killed: map[string]map[uuid.UUID]bool{}, disabled: map[uuid.UUID]map[string]bool{}, status: map[uuid.UUID]string{}}
	read := func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT module_id, coalesce(tenant_id, '00000000-0000-0000-0000-000000000000'::uuid) FROM platform.kill_switches`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var m string
			var t uuid.UUID
			if err := rows.Scan(&m, &t); err != nil {
				rows.Close()
				return err
			}
			if st.killed[m] == nil {
				st.killed[m] = map[uuid.UUID]bool{}
			}
			st.killed[m][t] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT tenant_id, module_id FROM platform.tenant_modules WHERE NOT enabled`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var t uuid.UUID
			var m string
			if err := rows.Scan(&t, &m); err != nil {
				rows.Close()
				return err
			}
			if st.disabled[t] == nil {
				st.disabled[t] = map[string]bool{}
			}
			st.disabled[t][m] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT id, status FROM platform.tenants WHERE status <> 'active'`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t uuid.UUID
			var stt string
			if err := rows.Scan(&t, &stt); err != nil {
				return err
			}
			st.status[t] = stt
		}
		return rows.Err()
	}
	// Ports call IsKilled (module.Deps.RefuseIfKilled) inside their callers' transactions: read through the
	// ambient transaction instead of waiting for a second pool connection, which deadlocks the pool under load
	// (db.Ambient; these platform tables have no RLS). A platform transaction may hold uncommitted switch
	// changes: its reads are not cached.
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
	if cacheIt {
		s.mu.Lock()
		s.state = st
		s.mu.Unlock()
	}
	return st, nil
}

// IsKilled reports whether moduleID is killed globally or for tenantID.
func (s *Store) IsKilled(ctx context.Context, tenantID uuid.UUID, moduleID string) (bool, error) {
	st, err := s.snap(ctx)
	if err != nil {
		return false, err
	}
	k := st.killed[moduleID]
	return k[uuid.Nil] || (tenantID != uuid.Nil && k[tenantID]), nil
}

// IsEnabled reports whether moduleID is enabled for tenantID.
func (s *Store) IsEnabled(ctx context.Context, tenantID uuid.UUID, moduleID string) (bool, error) {
	st, err := s.snap(ctx)
	if err != nil {
		return false, err
	}
	return !st.disabled[tenantID][moduleID], nil
}

// TenantStatus returns the cached status of a tenant ("active" if unknown).
func (s *Store) TenantStatus(ctx context.Context, tenantID uuid.UUID) (string, error) {
	st, err := s.snap(ctx)
	if err != nil {
		return "", err
	}
	if v, ok := st.status[tenantID]; ok {
		return v, nil
	}
	return StatusActive, nil
}

// Check returns nil when tenantID may use moduleID, else an apperr:
// 503 module_killed, 403 module_disabled, 403 tenant_suspended.
// skipEnablement exempts platform-tier modules from the enablement check.
func (s *Store) Check(ctx context.Context, tenantID uuid.UUID, moduleID string, skipEnablement bool) error {
	killed, err := s.IsKilled(ctx, tenantID, moduleID)
	if err != nil {
		return err
	}
	if killed {
		return apperr.Unavailable("module_killed", fmt.Sprintf("module %s is temporarily disabled by operations", moduleID))
	}
	if tenantID == uuid.Nil {
		return nil
	}
	if status, err := s.TenantStatus(ctx, tenantID); err != nil {
		return err
	} else if status != StatusActive {
		return apperr.Forbidden("tenant_"+status, "tenant is "+status)
	}
	if skipEnablement {
		return nil
	}
	en, err := s.IsEnabled(ctx, tenantID, moduleID)
	if err != nil {
		return err
	}
	if !en {
		return apperr.Forbidden("module_disabled", fmt.Sprintf("module %s is not enabled for this workspace", moduleID))
	}
	return nil
}
