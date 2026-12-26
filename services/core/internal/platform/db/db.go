// Package db wraps a pgxpool with Owletly's tenant-isolation rules (contract §5).
//
// # Why SET ROLE
//
// The docker "owletly" user is a SUPERUSER, and superusers always bypass
// row-level security (even FORCE ROW LEVEL SECURITY). The migration runner
// therefore connects as the owner and creates a NOLOGIN role "owletly_app"
// (NOSUPERUSER NOBYPASSRLS). Every runtime connection opened by Open runs
// `SET ROLE owletly_app` in AfterConnect, so RLS policies really apply.
//
// # How modules touch data
//
//   - InTenantTx / InTenantReadTx: the ONLY way modules read/write tenant data.
//     Sets app.tenant_id (transaction-local); RLS limits every query to that tenant.
//   - InPlatformTx: sets app.bypass_rls=on. Platform/ops code only.
//   - Pool(): raw pool escape hatch for migrations/tests ONLY. Queries outside a
//     tenant tx see ZERO tenant rows (RLS default-deny).
package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// AppRole is the runtime role (RLS-enforced) every pool connection assumes.
const AppRole = "owletly_app"

// DB is the runtime database handle.
type DB struct {
	pool *pgxpool.Pool
	role string
	log  *slog.Logger
}

// Options tune Open.
type Options struct {
	// Role to SET after connecting. Default AppRole; set Admin=true for none.
	Role string
	// Admin opens a connection that keeps the login role (migrations only).
	Admin bool
	// MaxConns caps the pool (default: pgx default, i.e. max(4, NumCPU)).
	MaxConns int32
	// MinConns keeps warm connections.
	MinConns int32
	// AppName is reported in pg_stat_activity.
	AppName string
	Log     *slog.Logger
}

// Open connects a runtime pool whose connections run `SET ROLE owletly_app`.
func Open(ctx context.Context, url string, opts Options) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("db: parse url: %w", err)
	}
	role := opts.Role
	if role == "" && !opts.Admin {
		role = AppRole
	}
	if opts.Admin {
		role = ""
	}
	if opts.MaxConns > 0 {
		cfg.MaxConns = opts.MaxConns
	}
	if opts.MinConns > 0 {
		cfg.MinConns = opts.MinConns
	}
	app := opts.AppName
	if app == "" {
		app = "owletly-core"
	}
	cfg.ConnConfig.RuntimeParams["application_name"] = app
	cfg.ConnConfig.RuntimeParams["timezone"] = "UTC"
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
		// Scan timestamptz as UTC (pgx defaults to time.Local), so API
		// timestamps are consistent whether they came from Go or the DB.
		c.TypeMap().RegisterType(&pgtype.Type{Name: "timestamptz", OID: pgtype.TimestamptzOID,
			Codec: &pgtype.TimestamptzCodec{ScanLocation: time.UTC}})
		if role == "" {
			return nil
		}
		_, err := c.Exec(ctx, "SET ROLE "+pgx.Identifier{role}.Sanitize())
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("db: connect: %w", err)
	}
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	d := &DB{pool: pool, role: role, log: log}
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := d.Ping(pctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("db: ping: %w", err)
	}
	return d, nil
}

// Wrap adopts an existing pool (tests). The caller is responsible for role setup.
func Wrap(pool *pgxpool.Pool, role string, log *slog.Logger) *DB {
	if log == nil {
		log = slog.Default()
	}
	return &DB{pool: pool, role: role, log: log}
}

// Pool returns the raw pool. ESCAPE HATCH — migrations/tests only. Module code
// must use InTenantTx / InTenantReadTx.
func (d *DB) Pool() *pgxpool.Pool { return d.pool }

// Role returns the role connections assume ("" for admin pools).
func (d *DB) Role() string { return d.role }

// Ping checks connectivity.
func (d *DB) Ping(ctx context.Context) error { return d.pool.Ping(ctx) }

// Close closes the pool.
func (d *DB) Close() { d.pool.Close() }

// TxFunc is the callback run inside a transaction.
type TxFunc func(tx pgx.Tx) error

type txKey struct{}

type txState struct {
	tx       pgx.Tx
	tenantID uuid.UUID
	platform bool
	mu       sync.Mutex
	after    []func()
}

// AfterCommit registers fn to run once the transaction ctx carries (see WithTx) has COMMITTED; it never runs when
// that transaction rolls back. It reports false (and does not register fn) when ctx carries no transaction opened
// by this package: the caller then runs fn itself after its own commit.
//
// 2026-12-05 review: books bumped its report cache epoch "after commit" when its own function returned, but a caller
// (connect posting a payout inside its transaction) had not committed yet; a report computed in between was cached
// under the new epoch with the old figures.
func AfterCommit(ctx context.Context, fn func()) bool {
	st, ok := ctx.Value(txKey{}).(*txState)
	if !ok || st == nil {
		return false
	}
	st.mu.Lock()
	st.after = append(st.after, fn)
	st.mu.Unlock()
	return true
}

// InTx reports whether ctx carries a transaction opened by this package (see WithTx).
func InTx(ctx context.Context) bool {
	st, ok := ctx.Value(txKey{}).(*txState)
	return ok && st != nil
}

func (st *txState) committed() {
	st.mu.Lock()
	fns := st.after
	st.after = nil
	st.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// WithTx returns a context carrying tx so that nested InTenantTx calls for
// the SAME tenant (e.g. a port call into another module) join the enclosing
// transaction instead of opening a new one. Opt-in:
//
//	d.DB.InTenantTx(ctx, tid, func(tx pgx.Tx) error {
//	    ctx := db.WithTx(ctx, tx) // cross-module port calls now share this tx
//	    ...
//	})
//
// Only works for transactions opened by this package (the tenant is tracked).
func WithTx(ctx context.Context, tx pgx.Tx) context.Context {
	if st, ok := tx.(*trackedTx); ok {
		return context.WithValue(ctx, txKey{}, st.state)
	}
	return ctx
}

// trackedTx lets WithTx recover which tenant a tx belongs to.
type trackedTx struct {
	pgx.Tx
	state *txState
}

func track(tx pgx.Tx, tenantID uuid.UUID, platform bool) *trackedTx {
	t := &trackedTx{Tx: tx}
	t.state = &txState{tx: t, tenantID: tenantID, platform: platform}
	return t
}

// Ambient returns the transaction ctx carries (see WithTx), whatever its scope, and whether it is a platform
// (RLS-bypassing) transaction.
//
// It exists for reads of platform tables WITHOUT row-level security (platform.module_settings,
// platform.feature_flags) that code needs while it already holds a business transaction: opening a second
// transaction there waits for a second pool connection, and under load every request holds one connection
// and waits for another — the pool deadlocks until the requests time out (found by the E2E suite: 12
// concurrent checkout submits on a 12-connection pool all hung for 60 s on "settings: load sales: db: begin").
// Reading through the ambient transaction needs no extra connection. Tables with RLS must not be read this
// way (the ambient transaction may be scoped to a tenant).
func Ambient(ctx context.Context) (tx pgx.Tx, platform bool, ok bool) {
	st, ok := ctx.Value(txKey{}).(*txState)
	if !ok || st == nil {
		return nil, false, false
	}
	return st.tx, st.platform, true
}

// AmbientRead runs read in the caller's transaction when ctx carries one (Ambient), else in a platform read
// transaction: a read of a table without RLS (settings, flags, kill switches) that a caller's port call makes inside
// its own transaction, where waiting for a second pool connection deadlocks the pool under load. cacheable is false
// for a platform transaction, which may hold writes it has not committed.
func (d *DB) AmbientRead(ctx context.Context, read TxFunc) (cacheable bool, err error) {
	if tx, platform, ok := Ambient(ctx); ok {
		return !platform, read(tx)
	}
	return true, d.InPlatformReadTx(ctx, read)
}

func joinable(ctx context.Context, tenantID uuid.UUID, platform bool) (pgx.Tx, bool) {
	st, ok := ctx.Value(txKey{}).(*txState)
	if !ok || st == nil {
		return nil, false
	}
	if platform && st.platform {
		return st.tx, true
	}
	if !platform && !st.platform && st.tenantID == tenantID {
		return st.tx, true
	}
	return nil, false
}

// ErrNoTenant is returned when InTenantTx is called with uuid.Nil.
var ErrNoTenant = errors.New("db: tenant id required")

// InTenantTx runs fn in a read-write transaction scoped to tenantID via RLS.
// The transaction commits if fn returns nil and rolls back otherwise.
func (d *DB) InTenantTx(ctx context.Context, tenantID uuid.UUID, fn TxFunc) error {
	return d.tenantTx(ctx, tenantID, pgx.TxOptions{}, fn)
}

// readOnly are the options of every read transaction: READ ONLY at REPEATABLE READ, so a read that composes several
// statements (an order view: verification, then its calls) is one consistent snapshot. At READ COMMITTED each
// statement took a new snapshot and a commit landing between two of them showed half of it (BUG: a voice call next
// to a verification still "voice_pending"). A read-only REPEATABLE READ transaction never fails with a serialization
// error; read-write transactions keep READ COMMITTED.
var readOnly = pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}

// InTenantReadTx is InTenantTx with a READ ONLY transaction that reads one snapshot (REPEATABLE READ).
func (d *DB) InTenantReadTx(ctx context.Context, tenantID uuid.UUID, fn TxFunc) error {
	return d.tenantTx(ctx, tenantID, readOnly, fn)
}

// TenantRead runs fn in InTenantReadTx and returns what fn returns, in place of a variable outside the closure that
// the closure sets: `return db.TenantRead(ctx, s.d.DB, tid, func(tx pgx.Tx) ([]Order, error) { return s.st.list(ctx,
// tx, f) })`. The value is fn's even when fn fails, as such a variable was.
func TenantRead[T any](ctx context.Context, d *DB, tenantID uuid.UUID, fn func(tx pgx.Tx) (T, error)) (T, error) {
	return valueOf(fn, func(f TxFunc) error { return d.InTenantReadTx(ctx, tenantID, f) })
}

// TenantWrite is TenantRead over InTenantTx (read-write; committed when fn succeeds).
func TenantWrite[T any](ctx context.Context, d *DB, tenantID uuid.UUID, fn func(tx pgx.Tx) (T, error)) (T, error) {
	return valueOf(fn, func(f TxFunc) error { return d.InTenantTx(ctx, tenantID, f) })
}

// PlatformRead is TenantRead over InPlatformReadTx (a read across tenants: the jobs, ops and routing).
func PlatformRead[T any](ctx context.Context, d *DB, fn func(tx pgx.Tx) (T, error)) (T, error) {
	return valueOf(fn, func(f TxFunc) error { return d.InPlatformReadTx(ctx, f) })
}

// PlatformWrite is TenantRead over InPlatformTx (read-write across tenants; committed when fn succeeds).
func PlatformWrite[T any](ctx context.Context, d *DB, fn func(tx pgx.Tx) (T, error)) (T, error) {
	return valueOf(fn, func(f TxFunc) error { return d.InPlatformTx(ctx, f) })
}

func valueOf[T any](fn func(tx pgx.Tx) (T, error), run func(TxFunc) error) (T, error) {
	var v T
	err := run(func(tx pgx.Tx) error {
		var err error
		v, err = fn(tx)
		return err
	})
	return v, err
}

func (d *DB) tenantTx(ctx context.Context, tenantID uuid.UUID, opts pgx.TxOptions, fn TxFunc) error {
	if tenantID == uuid.Nil {
		return ErrNoTenant
	}
	if tx, ok := joinable(ctx, tenantID, false); ok {
		return fn(tx)
	}
	var t *trackedTx
	err := d.run(ctx, opts, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", tenantID.String()); err != nil {
			return fmt.Errorf("db: set tenant: %w", err)
		}
		t = track(tx, tenantID, false)
		return fn(t)
	})
	if err == nil && t != nil {
		t.state.committed()
	}
	return err
}

// InPlatformTx runs fn with RLS bypassed (app.bypass_rls=on). PLATFORM/OPS
// CODE ONLY: cross-tenant reads, tenant provisioning, relays, job workers.
func (d *DB) InPlatformTx(ctx context.Context, fn TxFunc) error {
	if tx, ok := joinable(ctx, uuid.Nil, true); ok {
		return fn(tx)
	}
	var t *trackedTx
	err := d.run(ctx, pgx.TxOptions{}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.bypass_rls', 'on', true)"); err != nil {
			return fmt.Errorf("db: set bypass: %w", err)
		}
		t = track(tx, uuid.Nil, true)
		return fn(t)
	})
	if err == nil && t != nil {
		t.state.committed()
	}
	return err
}

// InPlatformReadTx is InPlatformTx with a READ ONLY transaction that reads one snapshot (REPEATABLE READ).
func (d *DB) InPlatformReadTx(ctx context.Context, fn TxFunc) error {
	return d.run(ctx, readOnly, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.bypass_rls', 'on', true)"); err != nil {
			return fmt.Errorf("db: set bypass: %w", err)
		}
		return fn(track(tx, uuid.Nil, true))
	})
}

// run executes fn in a transaction and commits it when fn returns nil. Every other way out of fn rolls it back and
// releases the connection: an error, a panic, and runtime.Goexit (a test's t.Fatal inside fn, BUG-0517), which
// neither returns an error nor panics — without the rollback its connection stayed acquired and closing the pool
// waited forever.
func (d *DB) run(ctx context.Context, opts pgx.TxOptions, fn TxFunc) (err error) {
	tx, err := d.pool.BeginTx(ctx, opts)
	if err != nil {
		return fmt.Errorf("db: begin: %w", err)
	}
	returned := false
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			panic(p)
		}
		if err != nil || !returned {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}()
	err = fn(tx)
	returned = true
	if err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("db: commit: %w", err)
	}
	return nil
}

// CurrentTenant returns the tenant a transaction is scoped to (uuid.Nil for
// platform transactions or foreign transactions).
func CurrentTenant(tx pgx.Tx) uuid.UUID {
	if t, ok := tx.(*trackedTx); ok && !t.state.platform {
		return t.state.tenantID
	}
	return uuid.Nil
}

// Savepoint runs fn inside a SAVEPOINT of tx: when fn fails the savepoint is rolled back, so tx stays usable (a
// failed port call of another module joining the transaction through WithTx cannot poison it), and fn's error is
// returned.
func Savepoint(ctx context.Context, tx pgx.Tx, fn func() error) error {
	sp, err := Unwrap(tx).Begin(ctx)
	if err != nil {
		return err
	}
	if ferr := fn(); ferr != nil {
		_ = sp.Rollback(ctx)
		return ferr
	}
	return sp.Commit(ctx)
}

// Unwrap returns the underlying pgx.Tx of a tracked transaction.
func Unwrap(tx pgx.Tx) pgx.Tx {
	if t, ok := tx.(*trackedTx); ok {
		return t.Tx
	}
	return tx
}
