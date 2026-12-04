# sola-core

The Owletly backend ([owletly.com](https://owletly.com)). Go modular monolith (`github.com/patihash/sola/core`): one
binary serving the HTTP API and running background workers, built from independent **modules**. `sola-core`, the
module path, module ids, schemas and the `SOLA_` settings prefix are internal identifiers kept from the code name
(D-664); everything people see (manifest names, problem titles, notices, invoices, demo logins) says Owletly
(contract §1). The binding rules are in
[`kb/architecture/00-architecture-contract.md`](../../kb/architecture/00-architecture-contract.md); this
page is the practical guide.

```
cmd/sola-core/            HTTP API + workers   (--role=all|api|worker, --migrate)
cmd/sola/                 CLI: migrate up|status · seed · modules [--json] · outbox status · jobs list
internal/platform/        app, config, db, httpx, auth, rbac, tenancy, events, jobs, settings, flags,
                          audit, cache, money, qty, ids, clock, telemetry, ports, module, migrate, seed,
                          countrypack (per-market defaults and payment rails, ADR-0019/0021), testkit
internal/contracts/       cross-module ports + shared DTOs (each file names its owner)
internal/integrations/    courier · wallet · telephony · channel · ads · brain · payment (interface + simulator + hub)
internal/modules/<id>/    one directory per module;  internal/modules/all/all.go registers them
```

```bash
make up && make migrate && make seed && make run      # from the repo root
make test                                             # unit + integration (needs `make up`)
go run ./cmd/sola modules                             # what is registered, with capabilities
```

---

## How to build a module

You own `internal/modules/<id>/` (plus the contracts file / integration kind your module owns). You never
edit another module's directory, and you never import another module's package.

### 1. Lifecycle in one paragraph

`app` builds `module.Deps`, registers every manifest's settings schema and flags, then calls `Init` on
each module **in topological `DependsOn` order**, registers `Subscriptions()` as durable consumers
`<id>__<name>`, and mounts routers. Optional capabilities are discovered by type assertion:

| Implement | Mounted / used as |
|---|---|
| `Routes(r chi.Router)` | `/v1/<id>/…` — authenticated, tenant from the credential, module guard (403 `module_disabled` / 503 `module_killed`), `Idempotency-Key` on POST |
| `PublicRoutes(r chi.Router)` | `/public/v1/<id>/…` — no auth, per-IP rate limit, global kill switch, `Idempotency-Key` |
| `Hooks(r chi.Router)` | `/hooks/<id>/…` — provider webhooks; **you** verify signatures (`ikit` HMAC helpers) |
| `Subscriptions() []events.Subscription` | event consumers (worker role) |
| `RunAction(ctx, module.ActionCall) (any, error)` | ops actions declared in the manifest |
| `Health(ctx) module.Health` | ops module list / health |
| `Start(ctx) error` | background loop in the worker role (return when ctx is cancelled) |
| `Seed(ctx, d, tenantID) error` | `sola seed` demo data for tenant `dhaka-threads` (idempotent!) |

The `ops` module is special: its `Routes` are mounted at `/ops/v1` and require a platform admin.

### 2. Manifest, Init and capabilities (`module.go`)

The example module is `notes` (replace with your id). Everything an operator may tune is a **setting,
flag or action** in the manifest — the ops console renders and edits them generically.

```go
package notes

import (
    "context"
    "embed"
    "io/fs"
    "time"

    "github.com/go-chi/chi/v5"

    "github.com/patihash/sola/core/internal/platform/events"
    "github.com/patihash/sola/core/internal/platform/jobs"
    "github.com/patihash/sola/core/internal/platform/module"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

type Module struct {
    d   *module.Deps
    svc *service
}

func New() module.Module { return &Module{} }

func (m *Module) Manifest() module.Manifest {
    return module.Manifest{
        ID: "notes", Product: "erp", Name: "owlERP · Notes", Tagline: "Shared notes",  // Product + Color: contract §1
        Color: "#228041", Version: "0.1.0", Tier: module.TierCore,
        DependsOn: []string{"identity"},
        Permissions: []module.Permission{             // "<id>.<entity>.<verb>"; *.read → every role (viewer)
            {Key: "notes.note.read", Description: "Read notes"},
            {Key: "notes.note.write", Description: "Create notes"},
        },
        Settings: module.SettingsSpec{                 // JSON Schema; writes are validated; defaults must pass
            Schema: map[string]any{
                "type": "object", "additionalProperties": false,
                "properties": map[string]any{
                    "max_notes": map[string]any{"type": "integer", "minimum": 1, "maximum": 10000},
                },
            },
            Defaults: map[string]any{"max_notes": 500},
        },
        Flags:   []module.FlagSpec{{Key: "notes.markdown", Description: "Render markdown", Default: false}},
        Actions: []module.ActionSpec{{Key: "notes.purge", Title: "Purge notes", Description: "Delete all notes",
            Dangerous: true, Scope: module.ScopeTenant,
            InputSchema: map[string]any{"type": "object", "additionalProperties": false}}},
        Publishes: []string{"notes.note.created"},     // "<id>.<entity>.<past_tense_verb>"
        Consumes:  []string{"sales.order.confirmed"},
        Metrics:   []string{"notes_created_total"},
    }
}

func (m *Module) Migrations() fs.FS { return migrationsFS } // embed.FS with a migrations/ dir is fine

func (m *Module) Init(_ context.Context, d *module.Deps) error {
    m.d = d                                             // d.Log is already tagged module=notes
    m.svc = &service{d: d, created: d.Metrics.Counter("notes", "created_total", "Notes created")}
    d.Jobs.Register("notes.reindex", m.svc.reindex, jobs.WithMaxAttempts(5), jobs.WithTimeout(time.Minute))
    d.Jobs.Register("notes.cleanup", m.svc.cleanup)
    d.Jobs.Every("notes.cleanup", time.Hour)            // periodic: one occurrence per kind cluster-wide
    // provide a port (only if your module owns a contracts file), e.g. books:
    //   ports.ProvideAs[contracts.Ledger](d.Ports, "books", m.svc)
    return nil                                          // Init must not block or start goroutines (use Start)
}

func (m *Module) Routes(r chi.Router) { m.routes(r) }   // see http.go below

func (m *Module) Subscriptions() []events.Subscription {
    return []events.Subscription{{
        Name:    "on_order_confirmed",                  // consumer "notes__on_order_confirmed"
        Types:   []string{"sales.order.confirmed"},     // also "sales.order.*" or "sales.>"
        Handler: m.svc.onOrderConfirmed,
        // MaxAttempts: 8 (default) before dead-lettering
    }}
}

func (m *Module) RunAction(ctx context.Context, call module.ActionCall) (any, error) {
    // The platform already validated Input against InputSchema, enforced Confirm and audits the call.
    return m.svc.purge(ctx, *call.TenantID)              // tenant-scoped action → TenantID is set
}
```

Register it with **one line** in `internal/modules/all/all.go`.

### 3. Migration (`migrations/0001_init.sql`)

Files are `NNNN_description.sql`, applied once each in its own transaction, forward-only (never edit an
applied file — add `0002_…`). Tenant tables: `tenant_id uuid NOT NULL` right after `id`, then enrol RLS.

```sql
CREATE SCHEMA IF NOT EXISTS notes;

CREATE TABLE notes.notes (
  id          uuid PRIMARY KEY,                 -- UUIDv7 from ids.New()
  tenant_id   uuid NOT NULL,
  title       text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
  amount_minor bigint NOT NULL DEFAULT 0,       -- money: minor units + currency, never floats
  currency    char(3) NOT NULL DEFAULT 'BDT',
  created_at  timestamptz NOT NULL,
  updated_at  timestamptz NOT NULL
);
CREATE INDEX notes_tenant_created_idx ON notes.notes (tenant_id, created_at, id);
SELECT platform.enable_tenant_rls('notes.notes');   -- ENABLE + FORCE RLS, policy tenant_isolation
-- optional: CREATE TRIGGER t_upd BEFORE UPDATE ON notes.notes FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();
```

The runner grants the runtime role `sola_app` DML on your schema automatically. The runtime pool runs
`SET ROLE sola_app` (no superuser, no BYPASSRLS), so **a query outside `InTenantTx` sees zero rows**.

### 4. Store + service (`store.go`, `service.go`)

`d.DB.InTenantTx(ctx, tenantID, fn)` is the only way to touch tenant data. Publish events, enqueue jobs and
write audit records **inside the same transaction** so they exist iff your write commits.

```go
type service struct {
    d       *module.Deps
    created *prometheus.CounterVec
}

type Note struct {
    ID        uuid.UUID `json:"id"`
    Title     string    `json:"title"`
    CreatedAt time.Time `json:"created_at"`
}

func (s *service) Create(ctx context.Context, tenantID uuid.UUID, title string) (Note, error) {
    if strings.TrimSpace(title) == "" {
        return Note{}, apperr.Invalid("invalid note", apperr.Field("title", "required", "title is required"))
    }
    var cfg struct{ MaxNotes int `json:"max_notes"` }
    if err := s.d.Settings.Decode(ctx, tenantID, "notes", &cfg); err != nil { // defaults ⊕ global ⊕ tenant
        return Note{}, err
    }
    n := Note{ID: ids.New(), Title: title, CreatedAt: s.d.Clock.Now()}  // use d.Clock, not time.Now
    err := s.d.DB.InTenantTx(ctx, tenantID, func(tx pgx.Tx) error {
        var count int
        if err := tx.QueryRow(ctx, `SELECT count(*) FROM notes.notes`).Scan(&count); err != nil {
            return err                                   // RLS already limits rows to tenantID
        }
        if count >= cfg.MaxNotes {
            return apperr.Unprocessable("note_limit", "note limit reached") // → 422 problem+json
        }
        if _, err := tx.Exec(ctx, `INSERT INTO notes.notes (id, tenant_id, title, created_at, updated_at)
            VALUES ($1,$2,$3,$4,$4)`, n.ID, tenantID, n.Title, n.CreatedAt); err != nil {
            return err                                   // unique violation → 409 automatically
        }
        evt, err := events.New(tenantID, "notes.note.created", n.ID.String(), n)
        if err != nil {
            return err
        }
        if err := s.d.Bus.PublishTx(ctx, tx, evt); err != nil {          // outbox, same tx
            return err
        }
        if _, err := s.d.Jobs.EnqueueTx(ctx, tx, jobs.Job{Kind: "notes.reindex",
            Payload: jobs.MustJSON(map[string]any{"note_id": n.ID}), UniqueKey: "reindex:" + n.ID.String()}); err != nil {
            return err                                   // TenantID defaults to the tx's tenant
        }
        return s.d.Audit.Record(ctx, tx, audit.Entry{Action: "notes.note.created", Resource: "notes.note",
            ResourceID: n.ID.String(), After: n})       // actor/IP/request id come from ctx
    })
    if err == nil {
        s.created.WithLabelValues().Inc()
    }
    return n, err
}

func (s *service) onOrderConfirmed(ctx context.Context, e events.Event) error {
    var data struct{ OrderID uuid.UUID `json:"order_id"` }
    if err := e.Decode(&data); err != nil {
        return events.Permanent(err)                    // dead-letter now; retrying won't help
    }
    // Handlers are at-least-once (inbox dedupes per consumer, but make side effects idempotent).
    return s.d.DB.InTenantTx(ctx, e.TenantID, func(tx pgx.Tx) error { /* ... */ return nil })
}

func (s *service) reindex(ctx context.Context, j jobs.Job) error {
    var p struct{ NoteID uuid.UUID `json:"note_id"` }
    if err := j.Decode(&p); err != nil {
        return jobs.Permanent(err)                      // → dead
    }
    // return jobs.RetryAfter(err, 30*time.Second) to choose the delay; plain errors back off exponentially
    return s.d.DB.InTenantTx(ctx, *j.TenantID, func(tx pgx.Tx) error { return nil })
}
```

Using another module: resolve its port **at call time** (it may initialise after you):

```go
ledger, err := ports.Get[contracts.Ledger](s.d.Ports)   // error when no module provides the port
if err != nil { return apperr.Unavailable("books_unavailable", "ledger not available") }
id, err := ledger.Post(ctx, tenantID, contracts.JournalEntryInput{ /* ... */ })
```

Feature flags: `s.d.Flags.Enabled(ctx, tenantID, "notes.markdown")`. Integrations:
`p, err := s.d.Integr.Courier("steadfast", creds)` (simulator unless `SOLA_INTEGRATIONS_MODE=live`).

Markets and payments ([ADR-0021](../../kb/adr/0021-payment-providers.md)): never branch on a country code. Ask
identity for the tenant's profile and use its country pack:

```go
ws, _ := ports.Get[contracts.Workspace](s.d.Ports)
prof, err := ws.Profile(ctx, tenantID)                 // Country, Currency, Timezone, Plan, Status, Pack
name := prof.Pack.DefaultCheckoutProvider()             // "bkash" in BD, "stripe" elsewhere
p, err := s.d.Integr.Payment(name, creds)               // kind payment; simulator unless live
if !p.Capabilities().Recurring { /* degrade: pay link per cycle */ }
key, _ := payment.IdempotencyKey(tenantID, payment.PurposeOrderPrepayment, ref, attempt, "")
```

Payment adapters verify webhooks before parsing (`ParseWebhook`); unsigned providers (bKash) return a hint and
you pull (`Retrieve` / `Capture`, D-057). A payment is never accepted on a client redirect.
Money: `money.Amount{Minor, Currency}` — `Add`/`Sub` fail on currency mismatch, `Percent(1500)` = 15 % with
banker's rounding, `Format()` = `৳1,23,456.78`. Phones: `contracts.NormalizePhone` → E.164;
cross-tenant keys use `contracts.PhoneHMAC(d.Config.PIIPepper, e164)`.

### 5. HTTP handlers (`http.go`)

Handlers return `error`; `httpx.H` renders it as RFC 9457 `application/problem+json` with a `code` (problem
`type` `urn:owletly:problem:<code>`).
The tenant always comes from the credential.

```go
func (m *Module) routes(r chi.Router) {
    r.With(httpx.Require("notes.note.read")).Get("/notes", httpx.H(m.list))
    r.With(httpx.Require("notes.note.write")).Post("/notes", httpx.H(m.create))   // owner implies every permission
}

func (m *Module) create(w http.ResponseWriter, r *http.Request) error {
    tid, err := httpx.TenantID(r.Context())             // or httpx.MustPrincipal(ctx).TenantID
    if err != nil {
        return err
    }
    var in struct{ Title string `json:"title"` }
    if err := httpx.Decode(r, &in); err != nil {        // unknown fields → 400, 1 MiB cap
        return err
    }
    n, err := m.svc.Create(r.Context(), tid, in.Title)
    if err != nil {
        return err
    }
    return httpx.Created(w, n)                          // snake_case JSON
}

func (m *Module) list(w http.ResponseWriter, r *http.Request) error {
    limit, cursor, err := httpx.PageParams(r)           // ?limit= (50, max 200) & ?cursor=
    if err != nil {
        return err
    }
    var after struct {
        At time.Time `json:"a"`
        ID uuid.UUID `json:"i"`
    }
    hasCursor, err := httpx.DecodeCursor(cursor, &after) // malformed → 400 invalid_cursor
    if err != nil {
        return err
    }
    tid, _ := httpx.TenantID(r.Context())
    rows, err := m.svc.List(r.Context(), tid, hasCursor, after.At, after.ID, limit+1) // fetch limit+1
    if err != nil {
        return err
    }
    return httpx.OK(w, httpx.NewPage(rows, limit, func(n Note) any {
        return map[string]any{"a": n.CreatedAt, "i": n.ID}
    }))                                                 // {"data": [...], "next_cursor": "..."|null}
}
```

Public routes that resolve a tenant themselves (signed link, webhook payload) must call
`httpx.CheckModuleFor(r.Context(), tenantID)` to honour enablement and kill switches.

### 6. Tests (`*_test.go`) with `testkit`

Integration tests run against a throw-away database per test (`SOLA_TEST_DATABASE_URL`; skipped when
unset). `make test` sets it. Use an external test package (`package notes_test`).

```go
func TestCreateNote(t *testing.T) {
    mod := notes.New()
    env := testkit.New(t, mod)                          // DB + migrations + Deps + Init + router + tenant

    // admin holds every notes.* permission; "sales" would NOT (it only gets crm/sales/closer/checkout/live.*)
    rec := env.Do(t, "POST", "/v1/notes/notes", env.Token(t, "admin"), map[string]any{"title": "call Rahim"})
    testkit.Status(t, rec, 201)
    n := testkit.JSON[notes.Note](t, rec)

    if rec := env.Do(t, "POST", "/v1/notes/notes", env.Token(t, "viewer"), map[string]any{"title": "x"}); rec.Code != 403 {
        t.Fatalf("viewer wrote a note: %d", rec.Code)
    }
    env.Drain(t)                                        // deliver outbox events to subscriptions now
    env.RunJobs(t)                                      // run due jobs now
    env.Clock.Advance(time.Hour)                        // Fixed clock: retries/backoff/periodic jobs
    env.RunJobs(t)

    other := testkit.NewTenant(t, env.DB)               // RLS: another tenant sees nothing
    rec = env.Do(t, "GET", "/v1/notes/notes", env.TokenFor(t, other, ids.New(), "owner"), nil)
    if page := testkit.JSON[httpx.Page[notes.Note]](t, rec); len(page.Data) != 0 {
        t.Fatal("tenant leak")
    }
    _ = n
}
```

- Dependencies not passed to `testkit.New` are not registered — fake their ports:
  `ports.Replace[contracts.Ledger](env.Deps.Ports, fakeLedger{})` (before the code under test calls `ports.Get`).
- Lower level: `testkit.NewDB(t, mods...)`, `testkit.NewDeps(t, db, testkit.WithConfig(...))`,
  `testkit.InitModules(t, deps)`, `testkit.DrainOutbox(t, deps)`, `testkit.RunJobs(t, deps)`.
- Integration simulators: `sim, _ := courier.AsSimulator(p)` then inspect `sim.Parcels()`;
  telephony outcomes depend on the callee's last digit (see `integrations/telephony/simulator.go`).
- Payment simulators: `sim, _ := payment.AsSimulator(p)`, then drive the hosted TEST page with
  `sim.Complete(ctx, token, payment.OutcomeApprove)`, and `sim.Renew`, `sim.Dispute`, `sim.Payout`,
  `sim.CompleteOnboarding`, `sim.FailWith`. Webhooks are recorded (`sim.Deliveries()`) unless you route them:
  `env.Deps.Integr.SetPaymentDeliverer(fn)` (e.g. into `env.Handler` with an httptest recorder) — the running
  server posts them to `/hooks/<owner>/simulator` on itself.
- Tokens: `env.Token(t, roles...)` (synthetic user; default owner), `env.PlatformAdminToken(t)`.
  With `identity` registered, log in for real via `/public/v1/identity/auth/login` after `seed.Run`.
- A complete working reference module lives in `internal/platform/testkit/testmod` (with its tests in
  `internal/platform/{db,events,jobs,httpx}`).
- `SOLA_TEST_KEEP_DB=1` keeps the database for inspection; `SOLA_TEST_VERBOSE=1` prints platform logs.

### 7. Checklist before you push

- [ ] Manifest lists every permission, setting, flag, action, published/consumed event and metric.
- [ ] Every tenant table has `tenant_id` + `platform.enable_tenant_rls`; no cross-schema SQL.
- [ ] Writes + `PublishTx` + `EnqueueTx` + `Audit.Record` in one `InTenantTx`.
- [ ] Handlers use `httpx.Require`; errors are `apperr` values with stable snake_case codes.
- [ ] Event payloads documented in `kb/architecture/event-catalog.md`; module doc in `kb/architecture/modules/<id>.md`.
- [ ] `go vet ./...`, `gofmt`, `make test` green; bugs found go to `kb/logbook/bugs.md`.
- [ ] A new **payment** adapter (ADR-0021) lists its capabilities, signature scheme, idempotency header,
      settlement report format and the country packs that offer it, and ships a fake-server test suite plus
      forged / expired / replayed webhook tests; live credentials stay gated by `live_enabled`.

## Platform notes

- **Identity / auth.** JWT HS256 (`sub`, `tid`, `roles`, `pa`; 12 h default) or `Authorization: Bearer sola_sk_…`
  API keys (sha256 stored). The identity module re-checks membership + roles per request (30 s cache), so role
  changes and disables apply quickly. Role → permission grants are computed from every manifest
  (`internal/platform/rbac`): viewer = every `*.read|list|view|export`, accountant `books.*`, sales
  `crm.* sales.* closer.* checkout.* live.*`, warehouse `stock.* shield.dispatch.*`, marketer `pulse.* play.* try.*`,
  admin everything except `identity.owner.*`, owner everything.
- **Events.** In-process delivery when `SOLA_NATS_URL` is empty; otherwise JetStream stream `SOLA`
  (`sola.>`), durable pull consumers `<module>__<name>` (new consumers start at new messages). Retries with
  exponential backoff, dead letters in `platform.inbox` (`status='dead'`), replay via `Relay.Replay`.
- **Jobs.** `platform.jobs`, `SELECT … FOR UPDATE SKIP LOCKED`; statuses pending → running → done | failed | dead;
  `UniqueKey` dedupes active jobs; `Every` keeps one occurrence per kind; stale running jobs are reaped after 15 min.
- **Idempotency.** `Idempotency-Key` on POST: same key + same request replays the stored response
  (`Idempotent-Replayed: true`) for 24 h; same key + different body → 422 `idempotency_key_reused`.
- **Probes.** `/healthz` liveness, `/readyz` (postgres, nats, redis critical when configured; brain advisory), `/metrics`.
