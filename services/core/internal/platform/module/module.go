// Package module defines the module system (contract §4): the Manifest every
// module declares, the Module interface, the optional capability interfaces
// discovered by type assertion, the Registry (topological DependsOn order)
// and Deps, the platform services handed to Init.
//
// A module lives in internal/modules/<id>/ and exposes `func New() module.Module`.
// It is registered exactly once in internal/modules/all/all.go.
//
// Why Deps lives here: Deps references db, events, jobs, settings, flags,
// audit, ports, integrations, cache, clock, config and telemetry. None of
// those packages import `module`, so placing Deps here (next to Module.Init,
// which takes it) cannot create an import cycle. httpx, app and testkit
// import `module`; `module` never imports them.
package module

import (
	"context"
	"encoding/json"
	"io/fs"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/patihash/owletly/core/internal/platform/apperr"
	"github.com/patihash/owletly/core/internal/platform/audit"
	"github.com/patihash/owletly/core/internal/platform/db"
	"github.com/patihash/owletly/core/internal/platform/events"
	"github.com/patihash/owletly/core/internal/platform/settings"
)

// Tier is one of the tiers below.
type Tier = string

// Tiers.
const (
	TierPlatform  Tier = "platform"  // identity, ops — always on, exempt from tenant enablement
	TierCore      Tier = "core"      // books, stock, crm, sales
	TierSuite     Tier = "suite"     // closer, checkout, shield, live, pulse, edu
	TierExtension Tier = "extension" // try, play
)

// ActionScope is one of the action scopes below.
type ActionScope = string

// Action scopes.
const (
	ScopeTenant ActionScope = "tenant" // ActionCall.TenantID is required
	ScopeGlobal ActionScope = "global" // ActionCall.TenantID is nil
)

// Health statuses.
const (
	HealthOK       = "ok"
	HealthDegraded = "degraded"
	HealthDown     = "down"
)

// Permission is an RBAC permission a module checks with httpx.Require.
// Keys are "<module>.<entity>.<verb>" (e.g. "books.journal.post"). Verbs
// ending in "read"/"list"/"view" are granted to the viewer role.
type Permission struct {
	Key         string `json:"key"`
	Description string `json:"description"`
}

// SettingsSpec is a module's runtime-tunable settings contract. Schema is a
// JSON Schema (draft 2020-12) for the whole settings object; Defaults must
// satisfy it. Ops edits settings globally or per tenant; every write is
// validated against Schema.
type SettingsSpec struct {
	Schema   map[string]any `json:"schema" ts:"JsonSchema"`
	Defaults map[string]any `json:"defaults"`
}

// FlagSpec declares a feature flag "<module>.<name>".
type FlagSpec struct {
	Key         string `json:"key"`
	Description string `json:"description"`
	Default     bool   `json:"default"`
}

// ActionSpec declares an ops-invokable action "<module>.<verb_noun>".
// InputSchema (JSON Schema, may be nil) is validated before RunAction is
// called. Dangerous actions require ActionCall.Confirm == true.
type ActionSpec struct {
	Key         string         `json:"key"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema,omitempty" ts:"JsonSchema"`
	Dangerous   bool           `json:"dangerous"`
	Scope       ActionScope    `json:"scope"` // "tenant" | "global"
}

// ObjectSchema is the JSON Schema of an action's input: an object of props with no other member, required naming the
// members it must have (none when empty).
func ObjectSchema(required []any, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "additionalProperties": false, "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// NotInitialised is the Health of a module asked before its Init ran.
func NotInitialised() Health {
	return Health{Status: HealthDown, Details: map[string]any{"error": "not initialised"}}
}

// PingDB records the database in a Health's details: "ok", or the error of a ping that did not answer within 2 s
// (false: the module is down).
func PingDB(ctx context.Context, database *db.DB, details map[string]any) bool {
	pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := database.Ping(pctx); err != nil {
		details["db"] = err.Error()
		return false
	}
	details["db"] = "ok"
	return true
}

// Manifest describes a module (contract §4). Everything an operator may need
// to tune at runtime must be a setting, flag or action declared here.
type Manifest struct {
	ID           string       `json:"id"`      // "books" — lowercase, stable; used in URLs, schemas, events
	Product      string       `json:"product"` // brand product: "owletly" | "erp" | "keeper" | "live" | "edu" | "xr"
	Name         string       `json:"name"`    // display: "owlERP · Books"
	Tagline      string       `json:"tagline"`
	Color        string       `json:"color"`   // brand hex
	Version      string       `json:"version"` // semver of the module
	Tier         Tier         `json:"tier"`    // platform | core | suite | extension
	DependsOn    []string     `json:"depends_on"`
	Permissions  []Permission `json:"permissions"`
	Settings     SettingsSpec `json:"settings"`
	Flags        []FlagSpec   `json:"flags"`
	Actions      []ActionSpec `json:"actions"`
	Publishes    []string     `json:"publishes"`    // event types this module emits
	Consumes     []string     `json:"consumes"`     // event types it subscribes to
	Integrations []string     `json:"integrations"` // e.g. "courier.steadfast"
	Metrics      []string     `json:"metrics"`      // metric names it exports
}

// Module is implemented by every module.
type Module interface {
	Manifest() Manifest
	// Migrations returns the module's migration files (NNNN_name.sql) or nil.
	// Either an fs rooted at the migrations dir, or an embed.FS containing a
	// "migrations/" directory (the runner descends into it automatically).
	Migrations() fs.FS
	// Init wires the module: register jobs, provide ports, build services.
	// Called once, in topological DependsOn order. Must not block.
	Init(ctx context.Context, d *Deps) error
}

// Router is mounted at /v1/{id} (authenticated, tenant-scoped, module guard).
// The ops module's Router is mounted at /ops/v1 instead (platform admins only).
type Router interface{ Routes(r chi.Router) }

// PublicRouter is mounted at /public/v1/{id} (no auth; per-IP rate limited).
type PublicRouter interface{ PublicRoutes(r chi.Router) }

// HookRouter is mounted at /hooks/{id} (provider webhooks; the module
// verifies signatures itself; per-IP rate limited).
type HookRouter interface{ Hooks(r chi.Router) }

// Subscriber declares event subscriptions. Each subscription becomes a
// durable consumer named "<module>__<name>".
type Subscriber interface {
	Subscriptions() []events.Subscription
}

// ActionRunner executes ops-invokable actions declared in Manifest.Actions.
// The platform validates Input against the action's InputSchema, enforces
// Confirm for dangerous actions and audits the call before invoking it.
type ActionRunner interface {
	RunAction(ctx context.Context, call ActionCall) (any, error)
}

// HealthChecker reports module health for ops and /readyz details.
type HealthChecker interface {
	Health(ctx context.Context) Health
}

// Starter runs background loops in the worker role. Start must return when
// ctx is cancelled (it may block until then).
type Starter interface {
	Start(ctx context.Context) error
}

// Seeder inserts idempotent demo data for a tenant (`owletly seed`). Seeders run
// after the identity seed, in topological order.
type Seeder interface {
	Seed(ctx context.Context, d *Deps, tenantID uuid.UUID) error
}

// LiveGate is one condition a module needs before a deployment leaves the integration simulators for live mode
// (`owletly alpha graduate`, kb/runbooks/alpha.md). Gates are evaluated with the configuration graduation runs with
// (the live one). A failing Blocking gate refuses graduation; a non-blocking one is reported.
type LiveGate struct {
	Key      string `json:"key"`
	Module   string `json:"module"`
	Title    string `json:"title"`
	OK       bool   `json:"ok"`
	Blocking bool   `json:"blocking"`
	Detail   string `json:"detail,omitempty"`
}

// LiveGater reports a module's live gates (optional capability, discovered by type assertion).
type LiveGater interface {
	LiveGates(ctx context.Context) []LiveGate
}

// AlphaPurger removes a module's PLATFORM-WIDE simulator-only data once every workspace is gone (optional
// capability; `owletly alpha graduate`): rows without a tenant that the alpha's made-up data produced, such as the
// shared fraud network, invoice number sequences or accounts left without a workspace. Tenant rows are deleted with
// their workspace. PurgeAlpha(ctx, false) is called only after EVERY workspace was deleted (graduation refuses while
// any workspace would stay); dryRun counts only. It returns counts per kind of row.
type AlphaPurger interface {
	PurgeAlpha(ctx context.Context, dryRun bool) (map[string]int64, error)
}

// LiveEpochStarter brings a module's PLATFORM-WIDE state into the live epoch (optional capability; ADR-0026 §1): it
// runs once, the moment a database becomes live — the first migrate of a fresh data plane born live (app.Migrate, in
// the transaction that writes the epoch marker, on the owner connection, before any module is initialised) and a
// completed in-place graduation (`owletly alpha graduate --confirm`, in the transaction of the run-once marker). It
// must work from tx alone (no Deps) and be idempotent. It returns counts per kind of change, which graduation reports
// and audits. Example: shield switches shield.network_sharing off unless the shopper notice the pages show is recorded
// as current (D-1686).
type LiveEpochStarter interface {
	StartLiveEpoch(ctx context.Context, tx pgx.Tx) (map[string]int64, error)
}

// ActionCall is one invocation of a manifest action.
type ActionCall struct {
	Key      string          `json:"key"`
	TenantID *uuid.UUID      `json:"tenant_id,omitempty"` // required when the action's Scope is "tenant"
	Input    json.RawMessage `json:"input,omitempty"`
	Actor    audit.Actor     `json:"actor"`
	Confirm  bool            `json:"confirm"`
}

// TenantScoped is the workspace of an action that runs per workspace (400 tenant_required for a call without one),
// and ctx with the call's actor, so the module's own audit names whoever invoked it.
func (c ActionCall) TenantScoped(ctx context.Context) (context.Context, uuid.UUID, error) {
	if c.TenantID == nil {
		return ctx, uuid.Nil, apperr.BadRequest("tenant_required", "this action runs per workspace; pass tenant_id")
	}
	if c.Actor.Type != "" {
		ctx = audit.WithActor(ctx, c.Actor)
	}
	return ctx, *c.TenantID, nil
}

// DecodeInput unmarshals Input into dst (no-op when Input is empty).
func (c ActionCall) DecodeInput(dst any) error {
	if len(c.Input) == 0 {
		return nil
	}
	return json.Unmarshal(c.Input, dst)
}

// Health is a module health report.
type Health struct {
	Status  string         `json:"status" ts:"HealthStatus"` // ok | degraded | down
	Details map[string]any `json:"details,omitempty"`
}

// SettingsOf is the SettingsSpec a module's settings struct T declares in its fields' tags (settings.Describe).
func SettingsOf[T any](opts ...settings.Option) SettingsSpec {
	schema, defaults := settings.Describe[T](opts...)
	return SettingsSpec{Schema: schema, Defaults: defaults}
}
