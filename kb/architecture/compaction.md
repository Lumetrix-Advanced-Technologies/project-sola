# Compaction — the line-of-code reduction without a change in behaviour

> Status: Living · Owner: Platform · Created 2026-12-26 (batch K0: the proof and the baseline); K6 (the splits, the
> guards and the result, §10 and §11) 2026-12-26; F4 (the round-1 follow-ups, §12) 2026-12-26; F5 (the integration
> defects R2's review found, §15) 2026-12-27; R3 (the console's pages, §16) 2026-12-27; R4 (the test harnesses, the
> new budgets and round 2's result, §17) 2026-12-27; F6 (the defects round 2 found, §18) 2026-12-27 · Decision: D-1695 (the
> founder, 2026-12-22), [ADR-0033](../adr/0033-compaction-and-code-budgets.md) · Branch: `feat/compaction`, stacked on
> `feat/beta-ai` (every beta feature, phases 1-5) · Proof: `services/core/internal/modules/all/apishape_test.go`,
> `apishape_source_test.go` (with `apishape_follow_test.go` and `apishape_shapes_test.go` since K6),
> `apishape_events_test.go`, `apishape_http_test.go` (with `apishape_handlers_test.go`), `apishape_errors_test.go`,
> `apishape_config_test.go`, `apishape_answers_integration_test.go` and `testdata/apishape/`;
> `packages/sdk/scripts/api-surface.ts`, `packages/sdk/api-surface.txt`, `packages/ui/api-surface.txt` and the two
> `src/api-surface.test.ts`; `packages/sdk/scripts/api-requests.ts`, `packages/sdk/api-requests.txt` and
> `src/api-requests.test.ts`; `services/brain/tests/test_api_shape.py` and `tests/data/api_shape.json`;
> `services/telephony-gateway/internal/gateway/apishape_test.go` and `testdata/apishape.txt` · Measuring:
> `scripts/compaction/measure.sh`, `scripts/compaction/finders.sh`, `knip.json`, `.jscpd.json` · Guards (K6):
> `scripts/compaction/budget.sh`, `scripts/compaction/budget.txt`, `.golangci.yml`, `.github/workflows/ci.yml` (job
> `compaction`, the Go jobs' lint steps)

## 1. The goal

The founder asked on 2026-12-22 (D-1695) for a massive reduction of the lines of code "without it affecting the
system". The target is **25-35 % of the hand-written code**, measured as in §4 against the baseline of §5.

Generated code does not count. It lives in clearly marked generated paths, starts with a header naming the command that
regenerates it, has a CI check that it is up to date (a test that regenerates and compares), and is excluded from the
line counts, from jscpd and from knip. Generating code that was written by hand (the SDK's mirrors of the Go types are
the largest case, §7) is a reduction only under those four conditions.

## 2. The rules

1. **No change in behaviour.** Every route, method, status code, JSON key and its type, error code, setting key and
   schema, event subject and payload, migration, permission, SDK public type and console behaviour stays exactly as it
   is. The snapshots of §3 are the proof: from batch K1 on they must not change (§3.6 says what each one leaves to
   the test suites). A batch that changes one has a bug,
   unless the batch only fixes the snapshot tool itself and says so explicitly in its report.
2. **Migrations are never edited or deleted** (they are checksummed; `migrations.txt` of §3.1 lists every checksum).
3. **Tests are kept.** A test is deleted only when the code it tested is deleted as dead, or merged into a table test
   that covers the same cases. An assertion is never weakened to make a refactor pass.
4. **Delete and share before abstracting.** A kit must make each call site shorter *and* clearer; a small generic
   function, not reflection-heavy magic.
5. **Comments**: those that restate the code go; those that say why stay, with every KB and decision reference.
6. **The KB follows the code**: when a file a document names moves, the document changes in the same batch (the KB
   consistency tests in `internal/modules/all` stay green).
7. **Every batch reports** its scc numbers before and after (§4), the snapshots unchanged, and the test suites green:
   `golock.sh test -p 2 -count=1 ./...` from `services/core` (with the test database, so `TestAPIShapeAnswers` of
   §3.1 runs), `npm test` and `npm run typecheck` per workspace, `npm run lint`, and for the brain `pytest` and
   `ruff check`.

## 3. The proof

### 3.1 The API-shape snapshot (Go)

`TestAPIShape` (`internal/modules/all/apishape_test.go`) builds the server's wiring the way `owletly-core` does
(`app.BuildDeps`, `app.InitModules` over every module of `all.go`) on a database pool that never connects: `Init` must
not touch the database, so the test needs no database and runs in every `go test ./...`. It writes nine files under
`testdata/apishape/` and fails on any difference, printing the lines that differ under the route (or other block) they
belong to. Each file starts with its regenerate command; regenerate only with the explicit flag:

```bash
cd services/core && go test ./internal/modules/all -run TestAPIShape -update
```

| File | What it pins | How it is read |
|---|---|---|
| `routes.txt` | Every route of the real router (`app.NewHandler`): method, path, module, mount (`v1`, `ops`, `public`, `hooks`, `root`), the permission its own middleware requires (`perm=`), every other refusal of that middleware (`refuse=403:platform_admin_required`, `refuse=no_tenant:403:tenant_required`) and the headers it sets (`header=Cache-Control:no-store`, rate-limit buckets) | Each module's routes are walked with chi; each middleware is run alone in front of a stub with three callers (a workspace member holding no permission, the same person without a workspace, nobody), so no handler runs. The module routers and `app.NewHandler` must list the same routes (a check of the tool itself) |
| `handlers.txt` | For every route of the real router, what its handler reads and answers: query, form and other parameters by name (read with `Get`, `Has` or by indexing the `url.Values`: `r.URL.Query()["product_id"]`), request headers (with those `r.BasicAuth`, `r.UserAgent` and `r.Referer` read) and cookies (`r.Cookie`), the request body's JSON shape (`httpx.Decode`), every success answer with its status and JSON shape (`201 {…}`, `204`, `200 {data:[…],next_cursor:?string}`), raw bodies, redirects and the response headers with the content type, and (`!` lines) **every problem the handler can build**, one per line: `409:sku_taken`, `404:not_found`, `field:lines[?].qty:invalid` (a field error of 400 `validation_failed`, `?` where the name is computed). A shape of 100 characters or more is written once at the end of the file under a name taken from its content (`S930541de = {…}`), so a type many routes share reads once and renaming a Go type changes nothing | The handler is found from the router itself: the function value chi holds or, for `httpx.H`, the `HandlerFunc` it wraps (read from the closure; the closure is recognised by its source line, wherever the compiler inlined `H`), then mapped to its declaration or function literal. The source analysis (`apishape_http_test.go` over `apishape_source_test.go`) follows the handler into every function it hands the `ResponseWriter`, the request, its parameters, the body's bytes (`body, err := readBody(r)`) or a literal built from them (`payment.WebhookInput{Body: body, Header: r.Header.Clone()}`, `commerce.WebhookRequest`) to, an interface method into each of its implementations (the class hierarchy analysis of the problems below), and into a handler a factory returns (`m.setDraftStatus(draftApproved)(w, r)`), binding each parameter to the caller's argument and each type parameter to the call's type argument. So the reads a provider adapter makes of what the hook hands it count as the route's: `< header Stripe-Signature` under both Stripe hooks, the `X-Shopify-*` and `X-WC-Webhook-*` headers under `POST /hooks/connect/{platform}`, the IPN's `< form tran_id` and `verify_sign` (a form body parsed with `url.ParseQuery`) under the SSLCommerz hook. The problems (`apishape_errors_test.go`) are collected over every function the handler reaches, through every call and every function value it names, an interface method of a core interface to every method of that name on a type with the interface's methods (class hierarchy analysis by name): each `apperr` constructor with its status and code, each `apperr.Error` and `FieldError` literal, each package variable holding one (a sentinel), a code that is a parameter taken from each caller's argument; solved to a fixed point |
| `manifests.json` | Every manifest: settings schema **and** defaults, permissions, flags, actions with input schemas, publishes, consumes, integrations, metrics, tier, version, dependencies | `Manifest()`; every list in its declaration order (ops and the identity roles endpoint serve it in that order) |
| `roles.txt` | The role → permission map identity stamps on callers | `rbac.Build` over every declared permission |
| `subscriptions.txt` | Every durable consumer `<module>__<name>` with its types and attempts | `Subscriptions()` |
| `migrations.txt` | Every migration file (platform first, then each module) with its SHA-256 | `migrate.Load` |
| `events.txt` | Every event type a manifest publishes or the source emits: NATS subject, declaring modules, the consumers whose patterns match, and the JSON shape of every payload the source emits for it (`key?` = omitempty, `key?z` = omitzero, `key?ez` = both, `?type` = may be null; the members of an embedded struct promoted as encoding/json does, the shallowest of several with one name winning, at one depth the only tagged one; a type with its own `MarshalJSON` in the source by what that method marshals, `money.Amount` as `{currency:string,minor:int}`, `httpx.Page[T]` with its `T`; one outside the source by name: `uuid.UUID`, `time.Time`) | Static analysis (`apishape_source_test.go`, `apishape_events_test.go`): every non-test package is type-checked with `go/types` over the compiler's export data (standard library only); each value handed to `events.New` / `events.MustNew` is followed through every wrapper that passes the type and the payload on, through function results (also the first of several: `evt, err := fn(…)`, with `fn` a function literal a caller passes), struct fields (lists of pending events, each literal pairing its own type and payload), closures, comma-ok assignments, ranges and lookups over literals and concatenations, to where the type is a constant. A type built from an enum (`contracts.OrderStatus.EventType()` = `"sales.order." + string(s)`) stands for every value of the enum that a manifest declares |
| `errors.txt` | Every problem code the Go source can answer with, by status (`409 sku_taken`), and every field-error code (`field invalid_phone`) | Every constant code handed to an `apperr` constructor or set in an `apperr.Error` literal anywhere outside the tests, plus the constructors' fixed codes; a flat set (the per-route view is `handlers.txt`) |
| `config.txt` | The environment contract: every `OWLETLY_*` name the non-test source holds as a constant, and what `config.FromLookup` (the server's configuration) and `messaging.FromLookup` (mail, SMS and team-chat transports) make of the environment: from an empty one (dev) and from `OWLETLY_ENV=prod` alone, every variable looked up (`<`), every field and derived value (`=`, `Config`'s methods without arguments: `APIBaseURL()`, `Disposable()` …) and every validation error (`!`); then per variable looked up, set to `probe`, `1` and an https URL in turn, the fields and errors that differ from the base. A variable only such a probe makes the reader look up (`OWLETLY_SMTP_PASSWORD` once `OWLETLY_SMTP_URL` is set) is probed on top of it | The two readers run over a recording lookup; values are printed by reflection (exported fields, maps by key, `time.Duration` and `netip.Prefix` as text). A renamed variable, a changed default, a dropped parse or validation rule changes the file |

`TestAPIShapeAnswers` (`apishape_answers_integration_test.go`) adds `answers.txt`, what the **running** server answers:
the source gives a slice as `[T]` whether it is nil (JSON `null`) or empty (`[]`), and only running the code tells the
two apart (a dropped `if out == nil { out = []T{} }` reads the same in `handlers.txt`). It needs the test database
(`OWLETLY_TEST_DATABASE_URL`; CI's Go job has it, `golock.sh` sets it; skipped without) and builds every module over a
migrated throw-away database (`testkit.New`, on its fixed clock, so the seeded data never ages). Every GET route is
called on the real router by the caller its mount takes (a workspace owner on `/v1`, the platform operator on `/ops/v1`
with an `X-Ops-Reason`, which the break-glass reads of a workspace's data require; nobody on `/public`, `/hooks` and
the root), in three phases: `empty`, a workspace just signed up (every list empty); `seeded`, the demo shop after
`owletly seed`; and `branches`, the demo shop's `/v1/stock` and `/v1/pos` routes again with `stock.branch_transfers`
and `stock.branch_pricing` on (both off by default, so `seeded` answers their routes with 403 `feature_disabled`).
In each phase:

1. every GET route without a path parameter is called bare, and the items of every list it answers are kept (every
   page);
2. the routes that need query parameters are called with those the items of a list fill, once per distinct set
   (`queryFills`, written at the head of `answers.txt`; phase `… query`): `stock-levels`, `available` and `quote` with
   each product's `product_id`, `lookup` with each product's SKU, `search` with each product's name,
   `/v1/crm/identities` with each conversation's `channel` and `external_thread_id`, the general ledger with each
   account's `account_code`, and `/v1/connect/sourcing/offers` with each connection's `connection_id` and `q=shirt`;
   with nothing to fill them from (the empty workspace) they are called bare;
3. every GET route with one path parameter is called once for each value the list above it gave (its items' `id`),
   or the list and field `idSources` names (also at the head of the file; phase `… ids`): `/ops/v1/modules/{id}/…`
   from `manifest.id`, `/ops/v1/flags/{key}` from `key`, `/v1/shield/orders/{order_id}` from the assessments'
   `order_id`, `/v1/sales/orders/by-number/{number}` from the orders' `number`, `/v1/stock/barcodes/{barcode}` from
   the products' `barcode`.

Each answer is written as its status, content type, number of calls and JSON skeleton, merged over the calls: the kind
of every value (`null`, `bool`, `number`, `string`, `[]` for an empty array, `[…]` merged over the elements, `{key:…}`
with `key?` for a key some objects lack, `<id>` for the members of a map keyed by ids, `a|b` when both were seen), or
`code=…` for a problem, or `raw` for a body that is not JSON. Checked at K0: dropping closer's `out = []QuickReply{}`
turns `GET /v1/closer/quick-replies` `empty 200 … {data:[]}` into `{data:null}` and fails it. Regenerate with
`golock.sh test ./internal/modules/all -run TestAPIShapeAnswers -update` (from `services/core`).

Limits, by design and named so nobody mistakes them for proof (§3.6 says what covers each):

* A permission a handler checks itself (`httpx.Check`) is not in `routes.txt`. The facts of `handlers.txt` are the
  union over every path through the handler, not per branch. A value computed at run time is written `?`; the test
  logs each such place. At K0 six in the success answers (the MCP endpoint's and the OAuth endpoints' statuses, taken
  from the error, and three content types taken from the stored file) and 60 codes or field names in the problems
  (field names built with `fmt.Sprintf` or from a caller's prefix keep their constant parts: `lines[?].qty`).
* The problems of `handlers.txt` over-approximate: a problem built on a path the request never takes still counts,
  and an interface call reaches every method of that name whose type has the interface's methods. A call through a
  function-typed variable or field (not a function value the handler names) is not followed. Not listed per route:
  the codes `apperr.From` derives from driver errors (`not_found` from no rows, `already_exists`,
  `reference_invalid`, `constraint_violation`, `retry`, `forbidden`, `timeout`, `canceled`) and 500 `internal`, which
  any route touching the database can answer.
* The reads of `handlers.txt` over-approximate the same way: a route that calls an interface method lists what any
  implementation reads (every payment provider's headers and form fields under each payment and billing hook that
  calls `payment.Provider.ParseWebhook`), so the snapshot pins that a read stays, not which provider makes it. A field
  the handler's literal leaves out is not read where the adapter reads it directly (`payment.WebhookInput{Query: q}`
  has no body, so billing's wallet callbacks list no IPN form field). A `decode` line, though, can be a body that was
  never handed on: a function the adapter passes the unset field to (`isSNS(in.Body, in.Header)`, followed for its
  header) and a decode of what an earlier decode produced (`parseIPN`'s message) still count, so billing's
  `GET`/`POST /hooks/billing/bkash` and `/nagad` list the SNS envelope and the bKash IPN shapes though their
  callbacks carry only a query. A `decode` line can also be a body the adapter fetches itself (the OAuth callbacks'
  token exchange). Neither hides a read; both over-approximate, as the union over every path does. Which provider reads which header or field, and what it does with it, is left to the adapter
  suites (`integrations/payment/*_test.go`, `integrations/commerce/*_test.go`, `integrations/messaging`) and the hook
  suites (`payments/security_test.go`, `payments/bkash_v2_test.go`, `billing/stripe_integration_test.go`,
  `connect/connect_integration_test.go`, `shield/dispatch_integration_test.go`, `notify/sms_replay_integration_test.go`), §3.6.
  `TestAPIShapeHandlerInputs` pins the tool itself on these cases.
* **Fixed in the tool at K2** (no snapshot changed): the source loader did not record `types.Info.Instances`, so the
  binding of a generic callee's type parameters to the call's type arguments (`substFor`) found nothing and a value
  typed by a type parameter read `?`. The loader now records them, and a value of a type parameter that the followed
  call binds to a type that is not an interface is shaped by that type (`boundTypeParam`: the result `httpx.Call`
  gets from its `fn`, the body `httpx.Apply` decodes); a parameter is still followed into the caller's argument, so a
  map literal handed to `httpx.Reply` keeps its keys. The K1 tree gives the same nine files with and without the fix.
* `answers.txt` calls GET routes only. Of the 367 GET routes at K0, **299 have a success skeleton** in at least one
  phase; the other 68 are listed here by name, so nobody reads `answers.txt` as pinning their success answers (their
  shape is in `handlers.txt`, their run in the module suites, §3.6):
  * **5 answer a body that is not JSON** (status and content type pinned, not the body): `GET /oauth/authorize` and
    `GET /public/v1/notify/unsubscribe` (400 `text/html` without their query), `GET /v1/billing/invoices/{id}/document`
    and `GET /v1/books/invoices/{id}/print` (`application/pdf`), `GET /v1/live/sessions/{id}/stream`
    (`text/event-stream`).
  * **15 answer only a problem**, in every phase: the provider handshakes and callbacks, which need the provider's
    signed query (`GET /hooks/billing/bkash` and `/hooks/billing/nagad` 404, `/hooks/closer/meta`,
    `/hooks/closer/whatsapp` and `/hooks/live/meta` 403 `verification_failed`, `/hooks/shield/bkash/callback` and
    `/hooks/shield/nagad/callback` 400 `invalid_callback`); the consent and OAuth returns, which need a state a write
    minted (`GET /public/v1/closer/meta/consent` and `/public/v1/connect/oauth/callback` 400 `invalid_state`,
    `/public/v1/connect/simulator/consent` 400 `unknown_platform`, `/public/v1/payments/stripe/oauth` 400
    `stripe_link_state_invalid`); `GET /mcp` (405: the MCP endpoint answers POST); `GET /ops/v1/kb` (503
    `kb_unavailable`: no brain in the test); `GET /v1/connect/sourcing/offers` (422 `sourcing_unavailable`: no seeded
    connection can source); `GET /v1/payments/providers/stripe/status` (404: the demo shop has no Stripe account).
  * **48 are never called.** Two path parameters (8): `GET /ops/v1/tenants/{tid}/connect/connections/{cid}` and its
    `/dead-letters`, `/order-links`, `/runs` and `/webhooks`, `GET /public/v1/checkout/links/{token}/policies/{kind}`,
    `GET /v1/closer/messages/{id}/attachments/{n}`, `GET /v1/connect/connections/{id}/listings/{product_id}`. A
    wildcard (1): `GET /ops/v1/kb/*`. A token or code a write mints or a message carries, which no list answers (17):
    `GET /public/v1/billing/document/{token}`, `/public/v1/billing/pay/{token}`, `/public/v1/billing/return/{token}`,
    `/public/v1/checkout/links/{token}`, `/public/v1/checkout/orders/{token}/status`,
    `/public/v1/closer/meta/data-deletion/{code}`, `/public/v1/connect/l/{slug}`,
    `/public/v1/identity/privacy/exports/{id}/download`, `/public/v1/payments/return/{token}`,
    `/public/v1/payments/return/{token}/status`, `/public/v1/payments/sim/{token}`, `/public/v1/pilot/decide/{token}`,
    `/public/v1/pilot/stop/{token}`, `/public/v1/play/games/{token}`, `/public/v1/shield/advance/{token}`,
    `/public/v1/shield/advance/{token}/return`, `/public/v1/try/experiences/{token}`. One path parameter whose list is
    empty in the seeded shop or is not the route above it (22): `GET /ops/v1/edu/lessons/{lid}`,
    `/ops/v1/feedback/{fid}`, `/ops/v1/feedback/{fid}/screenshot`, `/v1/books/bank-statement-lines/{id}/suggestions`,
    `/v1/connect/links/{id}/channel-stock/history`, `/v1/connect/listing-drafts/{id}`, `/v1/connect/listing-jobs/{id}`,
    `/v1/connect/payouts/{id}`, `/v1/connect/privacy/{id}/export`, `/v1/connect/products/{product_id}/safety-buffer`,
    `/v1/connect/webhook-deliveries/{id}`, `/v1/connect/webhook-endpoints/{id}`,
    `/v1/connect/webhook-endpoints/{id}/deliveries`, `/v1/edu/lessons/{ref}`, `/v1/identity/oauth/requests/{id}`,
    `/v1/live/comments/{id}`, `/v1/notify/feedback/{id}/screenshot`, `/v1/payments/settlements/{id}`,
    `/v1/pilot/approvals/{id}`, `/v1/pilot/proposals/{id}`, `/v1/pulse/orders/{id}/economics`,
    `/v1/stock/transfers/{id}` (the seed makes no transfer).

  The answers of writes (POST, PUT, PATCH, DELETE) are pinned by their shape in `handlers.txt`, not by a run; where a
  write answers the same type as a detail GET (a created contact, an updated order), the detail answers of the seeded
  shop pin its arrays. Only the query parameters of `queryFills` are sent: the other filters a list route takes
  (`?state=`, `?branch_id=` …) are pinned by name in `handlers.txt`, their effect by the module suites.
* The headers `*http.Request`'s accessors read are recorded as if read with `r.Header.Get`: `r.BasicAuth` as
  `header Authorization` (`POST /oauth/token` and `/oauth/revoke`, client_secret_basic), `r.UserAgent` as
  `header User-Agent` (checkout's, play's and try's `metaOf`, notify's feedback), `r.Referer` as `header Referer`;
  `r.Cookie` as `cookie NAME`. What they do with the value (that Basic credentials are percent-decoded, that the
  user agent is stored with the consent or the evidence) is left to the module suites. Not recorded: `r.ContentLength`
  (an empty-body check, not a header read by name), `r.RemoteAddr` and `r.TLS` (the connection, not the request).
* Cookies are pinned only in part: connect's consent callback (`GET /public/v1/connect/oauth/callback`,
  `takeBindCookie` in `connect/consent.go`) is listed as `cookie ?`, since the name is computed (`owletly_connect_`
  and a hash of the state), and `http.SetCookie` (the name, `HttpOnly`, `SameSite`, `Path`) is recorded nowhere. The
  module suites assert the cookie and its attributes (`connect_integration_test.go`, `minors_integration_test.go`),
  §3.6.
* `config.txt` covers the two readers of the environment; the few variables read elsewhere (`cmd/owletly`'s
  `OWLETLY_LOG_FORMAT` and `OWLETLY_SIM_STATE_DIR`, notify's `OWLETLY_ALERT_TELEGRAM_*`) are in its name list only.
* Where an event type is computed at run time and cannot be followed, the payload shapes are pinned under
  `<module>.* (a type named at run time)` instead. At K0 only pilot's red-team probe (synthetic events); all 186
  published types have their own payload lines, sales' order-status and return events included.
* A code computed at run time is not in `errors.txt` (27 such calls at K0; the test logs the count); most of them are
  resolved per route in `handlers.txt` from the callers' arguments.

### 3.2 The SDK and UI public surface

`packages/sdk/scripts/api-surface.ts` compiles a package's sources (tests left out) the way
`tsc --declaration --emitDeclarationOnly` does, into memory instead of a temporary directory (the same output, nothing
to clean up), type-checks the emitted declarations on their own and prints every export of every entry point in
`package.json` `exports` (for the SDK `.`, `./react` and each `./modules/*`), **structurally**: a type by its members
(sorted, inherited ones included), a function by its signatures (parameter types only: names are not API), a value by
its type, members a library declares (React's HTML attributes) as one line with a digest (of their types, every
union's members sorted since K5, §8.6). A type an entry point exports is referred to by its name (its own description
is where it is exported); every other type, a module's private
`type Opts = Omit<RequestOptions, 'body' | 'query'>`, the `ToastApi` that `useToast()` returns, a mapped or inline
type, is written out where it is used, member by member, however deep (a type met again inside itself as `<Name>`), and
union members are sorted. So two ways of writing the same type print the same (one shared `Opts` instead of 23 private
copies, `Pick<…>` for `Omit<…>`), and a change inside a private type shows wherever it reaches the surface (checked at
K0: `ToastApi.toast` returning `void`, or `dismiss` taking a second parameter, fails the test). `src/api-surface.test.ts`
in `packages/sdk` and `packages/ui` fails on any difference:

```bash
npm test -w @owletly/sdk && npm test -w @owletly/ui   # the check
npm run api-surface -w @owletly/sdk                   # regenerate (only when the surface is meant to change)
npm run api-surface -w @owletly/ui
```

The surface pins types and signatures, not what the functions do with them. `packages/sdk/scripts/api-requests.ts`
pins that in `packages/sdk/api-requests.txt` (`src/api-requests.test.ts` fails on any difference). It reads from the
types every exported function whose first parameter is an `OwletlyClient` (a module object's member such as
`crm.createContact`, or a top-level export such as `streamLiveSession`; React hooks left out) and every member of an
exported `…Keys` object (the query keys the console invalidates by), and calls each with a recording client: `min`
with the required arguments only, `all` with every one (one call when nothing is optional). An argument is a probe: it
prints as `{name}`, gives `{name.key}` for a member read and spreads into the members its declared type has (an array
argument is `[one probe]`). Written per call: every client method called with its arguments (method, path, body,
query and options; `{res}` for what the client answered) and what the function returned or threw. A changed path, a
dropped `idempotencyKey: true`, a renamed query key, a body built differently, `{ ...opts, x }` turned into
`{ x, ...opts }` or a key a `…Keys` function returns all print differently (checked at K0: `upsertContact` posting to
`/v1/crm/contacts`, and `createOrder` without `idempotencyKey: true`, fail it). 972 functions at K0, 1,791 calls (the head of the file).
Regenerate with `npm run api-requests -w @owletly/sdk`. Not called: the functions a result holds
(`createVisitTracker`'s `track`), the SDK's pure helpers (`toMinor`, `parseConnectReturn` …; their own tests, §3.6)
and the UI package, which makes no request.

### 3.3 The brain and the telephony gateway

`services/brain/tests/test_api_shape.py` pins the brain's API in `tests/data/api_shape.json`: the OpenAPI document
(every route, parameter, request and response model and status code; the release number left out), the route table
with each route's dependencies (the API-key guard is a dependency, so OpenAPI does not show it), the JSON shape of the
answers without a response model (`/healthz`, `/readyz`, `/v1/info`, read from a test client), and the problem document
with the status → code map. The brain's own variables (`OWLETLY_*`, the providers' keys) are cleared while the shape is
taken, so a developer's shell gives the same snapshot as CI. Regenerate with
`cd services/brain && OWLETLY_UPDATE_API_SHAPE=1 .venv/bin/python -m pytest tests/test_api_shape.py`.

`services/telephony-gateway/internal/gateway/apishape_test.go` pins the gateway's in `testdata/apishape.txt`: the
routes, the JSON shapes of the call request, the call (the answers and the result webhook), the problem and the state
file, every answer (status with its problem code or its value), the headers read and written, the result webhook's
headers, every environment variable the configuration reads, the errors of an empty environment and the defaults.
Regenerate with `cd services/telephony-gateway && go test ./internal/gateway -run TestAPIShape -update`.

### 3.4 What else proves it

**The demo data** (added at K3, when the seeders moved onto the seed kit of §8.5). `TestSeedData`
(`internal/modules/all/seeddata_integration_test.go`, with the test database) runs `owletly seed` (`seed.Run`) over a
migrated database with every module, the demo tenant created first with a fixed id so that the seeders' own ids (UUIDv5
of the tenant and a key) are the same on every run, and writes `testdata/apishape/seeddata.txt`: every table with its
row count and a digest of its rows, and the rows themselves for the tables of at most 40 rows. A row is its
`row_to_json` text with what differs from run to run masked: random ids (a uuid of a version other than 5), timestamps
of the wall clock (the stores stamp `updated_at` with the real clock; the seeders' data follows the fixed clock),
password hashes, sealed credentials and their hints, link tokens and token hashes, keyed phone hashes, the clearing
account code books derives from a connection's random id, and the rows naming the simulated sales channels, whose shop
ids, buyers and order numbers the commerce simulator draws at random (counted, not compared: 21 of the rows written
out). The seed then runs a second time and must change nothing: a table it changed fails the test (and is written
after the first run's, to show what). At K3 it changed four (`platform.audit_log` +2, `platform.outbox` +5,
`stock.low_stock_flags` 1 → 6 and a reorder rule's `triggered`), pinned as they were until F4 fixed them (BUG-1537,
§12). Regenerate with
`golock.sh test ./internal/modules/all -run TestSeedData -update` (from `services/core`).

The module test suites (unit and integration, 640 Go test files at K0), the console, ops, checkout, site and demo
suites, the brain's pytest suite, the KB consistency tests and the deploy tests (`deploy/prod/tests/run.sh`) all stay
green, with no assertion weakened (§2.3).

### 3.5 The console's behaviour

The web apps (`apps/console`, `apps/ops`, `apps/checkout`, `apps/demo`, `apps/site`; 124,594 code lines outside their
tests at K0, 153,614 with them) have no snapshot of their own: **their own test suites are the proof of the console's
behaviour** (`npm test -w @owletly/<app>`, 204 test files at K0), together with what the apps stand on, which the
snapshots do pin: the SDK's types (`api-surface.txt`), the requests it sends and the query keys it invalidates by
(`api-requests.txt`), the UI kit's surface (`packages/ui/api-surface.txt`) and every server answer of §3.1. A batch that
changes an app (console `problem.tsx`, `lib/queries.ts`, §7) keeps every test of that app, with no assertion weakened,
and adds a test where it merges code no test covers.

### 3.6 What each snapshot leaves to the suites

| Behaviour | Pinned by | Left to |
|---|---|---|
| A route's success shape | `handlers.txt` (static), `answers.txt` (GETs, run) | the module's integration tests (writes run) |
| `null` versus `[]` | `answers.txt` (the 299 GET routes with a success skeleton, §3.1: empty, seeded and with the branch features on) | the module's integration tests (the answers of writes, and the 68 GET routes §3.1 names) |
| A route's problems | `handlers.txt` `!` lines (per route), `errors.txt` (flat) | the module's tests (which branch answers which); `routes.txt` (middleware) |
| A provider webhook's inputs (the signature and event headers, the IPN's form fields, the callback query) | `handlers.txt` (per route, the union over the adapters it can reach, §3.1) | the adapter suites (`integrations/payment`, `integrations/commerce`, `integrations/messaging`): which provider reads which |
| Headers read through `*http.Request`'s accessors (`BasicAuth`, `UserAgent`, `Referer`) | `handlers.txt` (`header Authorization`, `header User-Agent`, `header Referer`, §3.1) | the module suites: what the value is used for (`identity`'s OAuth client authentication, the consent and evidence records of `checkout`, `play` and `try`, `notify`'s feedback) |
| Cookies (connect's consent cookie: name, `HttpOnly`, `SameSite`, `Path`) | `handlers.txt` (`cookie ?`: that the callback reads one, not its name) | `connect_integration_test.go`, `minors_integration_test.go` |
| The environment | `config.txt` (`config`, `messaging`) | `cmd/owletly`'s and notify's own tests |
| The demo data (`owletly seed`) | `seeddata.txt` (§3.4: every table's rows, counted and digested; a second run changes nothing) | the seeders' own tests (`*/seed*_test.go`): what the demo shows; the simulated channels' rows |
| The SDK | `api-surface.txt` (types), `api-requests.txt` (requests, query keys) | the SDK's tests (pure helpers, the client itself) |
| The console and the other apps | §3.5 | their own suites |

## 4. The method

**Measuring.** scc 3.7.0 (`~/go/bin/scc`), the **Code** column (lines that are neither blank nor comment), over the files
git tracks or would track (`git ls-files -co --exclude-standard`, so build output and ignored scratch directories never
count), per area:

| Area | Files |
|---|---|
| Go | `services/core` and `services/telephony-gateway`, `*.go`; tests are `*_test.go` |
| TypeScript | each workspace (`apps/console`, `apps/ops`, `packages/sdk`, `apps/checkout`, `packages/ui`, `apps/demo`, `apps/site`), `*.ts`, `*.tsx`, `*.js`, `*.mjs`; tests are `*.test.ts(x)`, anything under a `test/` directory and the SDK's snapshot tooling (`packages/sdk/scripts`, §3.2: run only by its tests, so it counts with them and the SDK's own code stays at its baseline) |
| Python | `services/brain`, `*.py`; tests are under `tests/` |
| Excluded everywhere | generated files (`*.generated.ts`, and every future generated path, §1), `testdata/`, the snapshots (`api-surface.txt`, `api-requests.txt`) |

`scripts/compaction/measure.sh` prints every area (files, lines, code) in this way; every batch runs it before and
after. Since K6, `scripts/compaction/budget.sh` checks the same figures against the budgets of
`scripts/compaction/budget.txt` in CI (§10.5). For one area by hand, for example the Go code outside the tests:

```bash
git ls-files -co --exclude-standard -- services/core | grep '\.go$' | grep -v '_test\.go$' \
  | tr '\n' '\0' | xargs -0 ~/go/bin/scc --no-cocomo --no-complexity -f csv
```

**The finders**, all local, run by `scripts/compaction/finders.sh` (one count each; the reports in a directory it names):
`deadcode ./...` and `deadcode -test ./...`, `staticcheck ./...` (from `services/core` and from
`services/telephony-gateway`), knip from the repository root (`knip.json`), jscpd per language (`.jscpd.json`:
TypeScript and TSX counting only those two formats, Go, Python), and for the brain `ruff check .` and `vulture src tests`.
`knip.json` and `.jscpd.json` exclude the generated paths, `testdata` and the snapshots (knip.json no `testdata`, which
holds no file knip reads: knip's own hint, 2026-12-29); every new generated path is added to them and to `measure.sh`.

**The order of attack** is by yield and risk: first what the finders prove dead (deletions need no kit), then the
repeated shapes of §7 one shape per batch (a kit, every call site moved, the old copies deleted), then the generated SDK
types, then jscpd's remaining clones and the tests that merge into table tests. Each batch ends with the snapshots
unchanged and its numbers in its report.

## 5. The baseline at K0

Measured on 2026-12-26 on `feat/compaction` at `1d471cf`, before K0's own files (§4's method; code lines):

| Area | Files | Lines | Code | Tests: files | Tests: code |
|---|---|---|---|---|---|
| Go `services/core` | 703 | 273,818 | **230,643** | 640 | 137,044 |
| Go `services/telephony-gateway` | 15 | 3,313 | **2,861** | 7 | 1,734 |
| TS `apps/console` | 492 | 94,399 | **85,231** | 122 | 17,268 |
| TS `apps/ops` | 127 | 30,268 | **27,035** | 44 | 6,841 |
| TS `packages/sdk` | 30 | 18,567 | **12,966** | 20 | 2,620 |
| TS `apps/checkout` | 68 | 7,567 | **6,293** | 21 | 2,162 |
| TS `packages/ui` | 54 | 7,262 | **6,088** | 20 | 2,691 |
| TS `apps/demo` | 22 | 5,902 | **4,466** | 11 | 1,922 |
| TS `apps/site` | 13 | 1,975 | **1,569** | 6 | 827 |
| Python `services/brain` | 35 | 13,911 | **12,894** | 27 | 6,121 |

Totals (code): Go 233,504 (tests 138,778), TypeScript 143,648 (tests 34,331), Python 12,894 (tests 6,121): **390,046**
hand-written lines outside the tests, **569,276** with them. The target of §1 is therefore 97,500 to 136,500 lines
outside the tests, or 142,300 to 199,200 with them.

K0 itself adds only the proof and the measuring: Go core tests +3,542 code lines (the seven `apishape` test files and
the snapshot's exemption in `reserved_domains_test.go`; the snapshots are `testdata`), the gateway's snapshot test
+374, the SDK's snapshot tooling +591 in `packages/sdk/scripts` (counted with the SDK's tests, §4), three short tests
(two in `packages/sdk`, one in `packages/ui`: +18 and +6), the brain's snapshot test +109, and `scripts/compaction`
(outside every area). After K0 (`measure.sh`): Go core tests 140,586, gateway tests 2,108, `packages/sdk` tests 3,229,
`packages/ui` tests 2,697, brain tests 6,230; every area outside the tests unchanged (`packages/sdk` 12,966).

For comparison, the figures of 2026-12-22 at `dev` `5ceae12` (the founder's brief; per workspace with its tests): Go
243,324 (tests 128,940), TypeScript 146,333 (console 82,027, ops 29,444, sdk 15,595, checkout 7,251, ui 7,165, demo
3,833, site 1,018; tests 30,747), Python 13,165. Phases 3-5 have grown the console and ops since.

## 6. What the finders report at K0

| Finder | Count at K0 | Where |
|---|---|---|
| `deadcode ./...` | 127 unreachable functions | 49 of them in `platform/testkit` (reached by tests only); the rest across `integrations` (simulator `AsSimulator` helpers, signing helpers), `contracts` and the modules (stock 6, crm 4, closer 4, billing 4, pilot 3) |
| `deadcode -test ./...` | 44 | also unreachable from any test: the first candidates for deletion (stock 6, closer 6, ids 4, books 3, billing 3) |
| `staticcheck ./...` (`services/core`) | 58 | U1000 unused 35, SA4006 unused value 8, SA1019 deprecated 4, S1021 4, SA4000 3, S1016 2, S1017 1, ST1018 1; `services/telephony-gateway`: 1 |
| knip | 176 unused exports, 221 unused exported types, 13 unused files (178 and 223 before `knip.json` left out the two generated brand files) | console 205 and ops 102 of the exports and types, demo 34, checkout 24, site 17, `deploy/web` 10, ui 5; the unused files are the `deploy/prod/load` k6 scripts and the status page stylesheet (entry points knip does not know: false positives), `apps/ops/src/panels/index.ts`, `apps/site/src/entry.ts`, the n8n app's `index.js` and `deploy/eslint.config.js`; also 22 unlisted dependencies (`lucide-react` in checkout, `@owletly/demo` in three apps) and 3 unused ones (`recharts` in console and ops, `react-dom` in the SDK) |
| jscpd, TypeScript + TSX | 317 clones (TSX 245, TS 72), 3,327 duplicated lines | jscpd also scans each `.tsx` as JavaScript (69 more clones; its summary line, 386 clones and 4,627 lines, counts all four formats): count TypeScript and TSX only |
| jscpd, Go | 819 clones, 7,361 duplicated lines (2 %); 456 clones, 4,364 lines outside the tests | 821 with K0's own test files (`finders.sh`; two of them between the core's and the gateway's snapshot tests, separate Go modules) |
| jscpd, Python | 6 clones, 65 lines | |
| ruff | 0 | `ruff check .` passes |
| vulture | 47 at the default 60 % confidence (`src tests`), 0 at 80 % | |

The counts after K6 are in §11; §10.5 says what jscpd's limit of 1,000 lines per file left out of these.

## 7. The repeated shapes

Measured at K0 (`wc -l` lines; code lines by scc where given):

| Shape | Copies | Lines | Code |
|---|---|---|---|
| `modules/*/http.go` (routes, handlers, decode and respond) | 20 | 13,582 | 12,242 |
| `modules/*/service.go` | 20 | 18,093 | 15,777 |
| `modules/*/store.go` (row scanning, `pgx` boilerplate) | 20 | 13,907 | 11,871 |
| `modules/*/domain.go` | 20 | 12,602 | 10,016 |
| `modules/*/seed.go` (demo data) | 18 | 6,909 | 6,098 |
| `modules/*/settings.go` (schema, defaults, decode) | 16 | 5,409 | 4,387 |
| `modules/*/events.go` (payload structs, publish wrappers) | 15 | 5,075 | 4,395 |
| `modules/*/module.go` (manifest, wiring) | 20 | 4,707 | 3,777 |
| `modules/*/*_integration_test.go` | 283 | 74,816 | |
| `stock/service*.go` (`service.go` alone: 1,547) | 4 | 5,210 | |
| console `*/problem.tsx` (problem-code → message maps) | 10 | 1,305 | |
| console `*/lib/queries.ts` (query keys and hooks) | 13 | 1,188 | |
| SDK `src/modules/*.ts` (hand-mirrored Go types and calls) | 23 | 17,746 | |

The SDK modules mirror the Go request and response types by hand; generating them from the Go source (under the four
conditions of §1) is the largest single reduction, and the surface snapshot of §3.2 proves the generated types equal
the hand-written ones.

## 8. The shared kits

### 8.1 The handler kit (K2)

`platform/httpx/handle.go` holds the shapes the modules' handlers repeat. A handler stays a named method of its module
(the K0 snapshot finds it by name, and the KB names handlers), and its body calls one of them:

| Helper | Reads, in this order | Answers |
|---|---|---|
| `Call(w, r, fn)` | the tenant | 200 `fn(ctx, tid)` |
| `CallID(w, r, fn)` | the tenant, `{id}` | 200 `fn(ctx, tid, id)`: a get by id (404 from `fn`) or an action on it |
| `DoID(w, r, fn)` | the tenant, `{id}` | 204 once `fn(ctx, tid, id)` succeeds |
| `Apply(w, r, status, fn)` | the tenant, the JSON body as an `In` | `status` `fn(ctx, tid, in)` |
| `ApplyID(w, r, status, fn)` | the tenant, `{id}`, the body | `status` `fn(ctx, tid, id, in)` |
| `Decoded(w, r, status, fn)` | the body (no tenant: a public form, or a service that reads the caller from ctx) | `status` `fn(ctx, in)` |
| `CallList(w, r, fn)` | the tenant | 200 `{"data": fn(ctx, tid)}` (`List[T]`, `ListOf`: `null` for a nil slice, as the map literals did) |
| `ListPage(w, r, fn, cursorOf)` | the tenant, `?limit=` and `?cursor=` (`PageAfter`) | 200 one keyset page: `fn` fetches `limit+1` rows after the cursor |

and the pieces for a handler that does more: `TenantAndID`, `PageAfter[C]` (nil on the first page), `DecodeOptional`
(no body, `Content-Length` 0, leaves the input as it is), and the tails `Reply` (200 or the error), `ReplyStatus` and
`Done` (204 or the error). The order of the reads is the hand-written handlers' order, so a request wrong in two ways
meets the same first problem; whatever a module checks between reading and calling goes in `fn`, a function literal
then. A handler whose order differs (identity's user list reads the page before the tenant, crm's task list refuses an
API key before the page, checkout's link list hands `List` the bare limit) or that sets something on the response
before it answers (connect's binding cookie, identity's `NoReplay`) keeps its own body, using the pieces.

At K2 the first half of the modules (billing to notify, alphabetically) use the kit; the code lines of their `http.go`
(scc) went from 5,848 to 3,948 (billing 534 → 376, books 1,009 → 615, checkout 392 → 287, closer 724 → 535, connect
769 → 585, crm 976 → 485, edu 145 → 111, identity 366 → 290, live 600 → 355, notify 333 → 309), with every snapshot of
§3 unchanged.


K2b moved the other half (ops to try) onto it, with three more pieces for the shapes those handlers repeat: `After[C]`
(a `?cursor=` decoded into a `C`, nil on the first page, for the lists that read their filter between the page
parameters and the cursor, the order they had), `ReplyPage(w, rows, limit, err, cursorOf)` (one keyset page of rows
fetched as `limit+1`, or the error) and `CreatedUnless(replayed)` (201, or 200 for a create an idempotency key
replayed: pos sales and returns, play and try links, ops kill switches). The code lines of their `http.go` went from
6,393 to 4,846 (ops 969 → 831, payments 597 → 463, pilot 292 → 268, play 425 → 307, pos 392 → 248, pulse 429 → 358,
sales 646 → 470, shield 944 → 753, stock 1,360 → 895, try 339 → 253). The same tails in the modules' other handler files
(`return httpx.Reply(w, v, err)` for `if err != nil { return err }; return httpx.OK(w, v)`, `Done`, `ListOf`,
`ReplyPage`) were folded too, only where the answered value is a plain variable (an expression of it could do work, or
panic, on the error path). Kept as they were, because the snapshot reads them: ops's `optionalBody` (it reads
`Content-Type`, though both of its branches answer the same), pilot's `{id}` that is not a uuid (404, not 400) and its
optional bodies read only with a known `Content-Length`.

### 8.2 The database kit (K2b)

`platform/db` has three shapes the stores and services repeat:

| Helper | In place of |
|---|---|
| `db.All(ctx, tx, scan, sql, args…)` | `rows, err := tx.Query(…)`, `defer rows.Close()`, `var out []T`, a loop scanning each row and `return out, rows.Err()`: nil when there is no row, as `var out []T` was |
| `db.AllOrEmpty(…)` | the same loop over `out := []T{}`: an empty list, not nil (a JSON list of none stays `[]` where it was `[]`) |
| `db.Column[T]` | the scan of a one-column row (`var id uuid.UUID; rows.Scan(&id)`) |
| `db.TenantRead(ctx, d, tid, fn)`, `db.TenantWrite(…)` | `var x T` set inside an `InTenantReadTx` / `InTenantTx` closure: fn returns the value |

A loop that scans fields in place becomes a scan literal with named results, `func(row pgx.Row) (p T, err error) {
err = row.Scan(&p.A, &p.B); return p, err }` (not `return p, row.Scan(…)`: Go does not order the read of `p` before the
call). Only the exact shapes were moved (119 loops, 116 transactions); a loop that does more per row (a map, a
callback, a computed field) stays a loop. The helpers take a `pgx.Tx`, not an interface of the core: the snapshot's
error analysis resolves a call of a core interface's method to every core method of that name (class hierarchy by
name, §3.1), and a `Querier` interface with a `Query` method gave every route reaching it audit's `400 invalid_cursor`.

### 8.3 The link token (K2b)

checkout, play and try carried the same 166-line `token.go` (D-056, the public link token), differing only in the key
domain of its labels and the text of two errors nobody reads (they are compared, then mapped to a problem). It is
`platform/linktoken` now: `NewSigner(domain, secret, previous…)`, `Token`, `Derives`, `Verify`, `Hash`, `Matches`; each
module's `newSigner` (in its `service.go`) signs in its own domain. `TestTokensAreTheModulesOwn` pins, for each domain,
the token the module issued before the move, byte for byte, so every link already sent keeps opening; checkout's and
try's token tests are one file there, with `TestTokenOfAnotherDomain` for the domain separation.

### 8.4 The settings kit (K3)

Every module wrote its settings three times: the `Settings` struct it decodes into, a JSON Schema literal (often with
a page of small helpers: `intProp`, `strP`, `secret` …) and a defaults map, all keyed by the same names. Since K3 a
setting is declared once, as a field of the struct: the json tag is its key, the Go type its schema type, and the
field's other tags its limits, description and default. `settings.Describe[T](options…)`
(`platform/settings/describe.go`, whose comment lists the tags) reads them into the schema and the defaults, and
`module.SettingsOf[Settings](options…)` gives the manifest's `SettingsSpec`:

```go
MaxCartLines int `json:"max_cart_lines" min:"1" max:"100" default:"30" doc:"Most distinct products on one link."`
```

A struct is an object with `additionalProperties: false`, a slice an array, a map an object of its values
(`map[string]any` of anything), a pointer its element; `min`/`max` are the bounds of the field's kind (value, length,
items, properties), `elem.` tags its items or values, `required:"true"` fields make the object's `required` list in
field order. What tags cannot say is an option, kept next to the manifest in the module's `settingsSpec()`:

| Option | For | Examples |
|---|---|---|
| `Merge(path, keywords)` | a keyword whose value the code computes or also uses | the providers a country pack knows (payments, shield's courier lists), the Meta API checks (closer, pulse), a limit the code enforces too (closer's 24-hour window, play's code lengths, ops's audit floor), the sealed length of a secret (payments), a pattern from another package |
| `Node(path, schema)` | a node tags cannot describe | `taxpack.OverridesSchema()` (books), the reply templates in two languages (live), the feedback teams (notify), the provider credentials map (shield), the tax rule per issuer country (billing) |
| `Default(path, value)` | a default the code builds or shares | an integration's pin (Graph API versions and bases), a list another file uses (live's keywords, identity's sign-up countries), billing's plan catalogue, module catalogue, pricing v2 and token meter |
| `Include[X]()` | settings another struct of the module declares | connect's `openSettings`, books' `noticeSettings` |

The rule for a value written as text in a tag: a literal of the module itself (an enum member, a default number) is
written out, and the API-shape snapshot pins it; a value the code computes, takes from another package or enforces as
well (a bound, a regular expression it compiles) stays linked through an option, so the two cannot drift. Billing's
code patterns are text in its tags, so `TestSchemaCodePatternsAreTheValidators` checks them against `planCodeRe` and
`catalogCodeRe`. `settings.DefaultsOf[T]()` is T with its defaults (crm's and ops's fallbacks when the store cannot be
read; a fresh value each call, since `json.Unmarshal` reuses a slice's array), `settings.Read[T]` a module's typed read
where it had no fallbacks of its own. The per-module fallbacks after a read (`if cfg.X <= 0 { cfg.X = 15 }`) stay: they
also repair stored layers that predate a limit, which a decode over the defaults would not. Tests that compiled the
schema or mutated the defaults read them from the manifest (`New().Manifest().Settings`, or the module's
`settingsSpec()`), each call a fresh map.

The settings schemas and defaults of `manifests.json` are byte for byte those of K0 (no snapshot changed). Code lines
of the modules' `settings.go` (scc): 4,382 → 2,993; with the schema code in other files (billing's ten sub-schemas,
crm's, stock's and identity's in `module.go`, identity's `oauth.go`, connect's `open_platform.go`) the modules lose
1,850 lines to the settings kit and 75 to the seed kit (§8.5), and the two kits add 342 (`describe.go`, `demo.go`,
`module.SettingsOf`): Go core outside the tests 224,720 → 223,137; its tests 140,978 → 141,334 (`TestSeedData`, the
kits' tests).

### 8.5 The seed kit (K3)

`platform/seed/demo.go` holds what the seeders repeated: `seed.ID(namespace, tenant, parts…)` (the UUIDv5 of
"<tenant>:<part>:<part>", the shape of every tenant-scoped demo id; shield's ids, which `fmt.Sprint` joins without
separators, and ops's, which have no tenant, keep their own), `seed.Hash` and `seed.Jitter` (FNV-1a, the demo data's
"randomness"), crm's demo contacts as the other seeders find them (`seed.Phone`, `seed.PSID`, `seed.IGSID`,
`seed.ContactID` in `seed.CRMNamespace`: ten modules had copied the phone formula, books and stock crm's namespace) and
`seed.FillSettings` (the demo shop's settings, only the keys a workspace has not set: checkout, try). `TestDemoKeys`
pins that each helper gives the value the formula it replaced gave, and `TestSeedData` (§3.4) that the seeded database
is the same: every table, row for row.

### 8.6 The console and ops kits (K5)

What every console module wrote out for itself now lives once, in two entries of `@owletly/ui` (separate entries, like
`./markdown`, so the checkout and the site that import the main entry never load the SDK or React Query) and in the
console's own `src/lib` and `src/shell`:

| Kit | Where | Replaces |
|---|---|---|
| The problem kit: `problemNotice(words)`, `fieldError`, `fieldLabel`, `sentence`, `isNotFound` | `@owletly/ui/problem` | the inline error block, the field-error lookup and the label and sentence helpers of the 11 `problem.tsx` copies (closer's `components/ProblemNotice.tsx` included) |
| The query kit: `usePagedQuery`, `usePagedRows`, `useCursorList`, `pagingProps`, `useInvalidate` | `@owletly/ui/query` | the five `useCursorList` copies (books, crm's `shared/paging.ts`, payments, shield, connect), 18 hand-written `useInfiniteQuery` calls, 32 DataTable "Load more" prop triples, four invalidate-everything hooks |
| `useMe`, `hasPermission`, `usePermissions`, `NO_PERMISSION` | `apps/console/src/lib/me.ts` | the 11 permission copies (`*/lib/permissions.ts`, `*/lib/access.ts`) and 14 more `/me` reads with the same options |
| `AreaFrame`, `AreaTabs`, `AreaNav`, `AreaCrumb` | `apps/console/src/shell/AreaFrame.tsx` | the page frames and tab bars of play, live, stock, shield, payments, pulse and try; the bar of crm, sales, books and developer |
| `useDebounced`, `useFilterParams`, `useParamState`, `useSearchBox` | `apps/console/src/lib/hooks.ts` | books' `lib/hooks.ts`, crm's `shared/hooks.ts` and six private `useDebounced` copies |
| `hasBengali`, `Bn` | `apps/console/src/lib/bengali.tsx` | six `hasBengali` copies and the identical `Bn` of play, live and stock (crm's, shield's and books' differ and stay) |

**The problem kit.** A module keeps its own words: the code → sentence map and its `problemMessage`, whose order of
checks differs per module (crm answers 403 before its map, connect after it). `problemNotice({ message, label, text,
fields, detail, extra })` builds the module's `<ProblemNotice>` from them: `label` names a field in the list (default
`fieldLabel`; null lists the messages alone, as connect and payments did), `text` words one field error (default the
server's message; crm, books and connect make it a sentence, pulse uses its field codes), `fields: false` leaves the
list out (developer), `detail: false` never quotes the server's detail (connect, payments, developer, closer) and
`extra` adds lines under the list (stock's shortages). `handledFields` (the fields shown next to their inputs) now works
in every module. A module's own `fieldLabel` is the kit's after a rewrite of its paths (`prizes[0]` → "Prize 1",
`lines.0` → "Line 1", pulse's plain names). closer's `fieldError` (exact paths, the server's words) and pulse's (its
field codes) stay their own.

**The query kit.** `usePagedQuery(key, (client, cursor, signal) => …, options)` is the infinite query over a cursor
list (`next_cursor`, the next page's cursor; `null` first), `usePagedRows` adds the loaded rows flattened (`rows`), and
`useCursorList` the growing list books, crm, sales and developer read (`rows`, `hasMore`, `loadMore`, under the key
plus `"pages"`); its stale time is the one given (none: stale at once, as crm's copy had it), books keeps its 30 s with
a one-line wrapper. `{...pagingProps(list)}` gives a DataTable its "Load more" props from either.

**The frames.** `AreaFrame` is the page (the area's style, the header, the tabs, an optional filter row, the body) and
`AreaTabs` the tab bar inside the header that keeps the current tab in view on phones; the classes that paint a tab in
the area's colour are passed as literals (`ring`, `underline`, `iconTone`), so Tailwind still sees them, and each
module's `PlayPage`, `StockPage` … is a few lines over them. `AreaNav` is the bar under the header with room for
controls at its end (crm, sales, books with `linkClassName="focus-visible:underline"`, developer). closer's bar
differs in its focus style and margins and stays its own.

**Smaller shares where jscpd showed copies.** stock's branch and warehouse cards (`components/PlaceCard.tsx`) and its
row menu (`MoreMenu` in `components/bits.tsx`); billing's module and plan pickers (`components/ChangeParts.tsx`: the
callouts, "what changes when", the wallet choice, the test-mode note and the idempotency key per selection); closer's
channel marks (crm's `ChannelGlyph`); the Bangla / English switch (`shell/LangSwitch.tsx`, Settings → Notifications
and the Autopilot pages); in ops, the founders' approval of the v1 catalogue and of pricing v2 (`pages/pricing/
ApprovalParts.tsx`: the status card and the save dialog) and the academy's course and lesson pages
(`AcademyItemFrame` and `useReorder` in `pages/academy/parts.tsx`).

**What the console shows differently** (no test changed; each one a copy that had drifted):

* the status line under a problem (`HTTP 422, validation_failed: …`) wraps a long word in every module (`break-words`,
  books' and pulse's copies had it);
* crm no longer quotes the server's detail when it only repeats the sentence above it in lower case (the other copies
  compared both forms);
* stock's and shield's `handledFields` also cover the bracketed paths their APIs send (`lines[0].qty` under `lines`),
  so a line error already shown at its input is not listed twice;
* the permission checks and the `/me` reads are the same function in every module: `*.read` still counted only where it
  counted (`usePermissions({ anyRead: false })` in crm, sales, closer and books) until F4 made every screen follow the
  server's rule (BUG-1545, §12).

The module permission tests (stock, shield, pulse, payments, connect, crm, books) are now one table test with all their
cases (`src/lib/me.test.ts`); the kits have their own (`packages/ui/src/problem/problem.test.tsx`,
`packages/ui/src/query/query.test.tsx`).

**The UI surface.** `packages/ui/api-surface.txt` gains the two entries. Its digests of library members (`… 277
members from AriaAttributes … #…`) changed with them although no type did: the tool wrote a library union's members
in the order the checker first met them, and the new entries' imports (the SDK, React Query) moved that order. The tool
now sorts them (`libraryText` in `packages/sdk/scripts/api-surface.ts`), a fix of the tool itself: both snapshots were
regenerated, and the SDK's differs from K4 only in two such digests.

Code lines (`measure.sh`): `apps/console` 84,956 → 83,149 (its tests 17,234 → 17,217); `apps/ops` 27,006 → 26,971;
`packages/ui` 6,088 → 6,241 (the kits; its tests 2,697 → 2,845); the console's `problem.tsx` copies 1,380 → 630 lines,
`lib/queries.ts` 1,143 → 978, the permission files 649 → 341, the area frames 732 → 300. jscpd (TypeScript and TSX):
316 clones and 3,308 duplicated lines → 212 and 1,858; outside the tests 210 → 106.

## 9. The generated SDK (K4)

`services/core/cmd/gen-sdk` writes the request and response types of `@owletly/sdk` from the Go types the API reads
and answers: `packages/sdk/src/generated/<module>.generated.ts`, one file per SDK module (23 files), each starting
with the header that names the command. Each module (`src/modules/<module>.ts`) re-exports its file
(`export type * from '../generated/<module>.generated'`) and keeps only what Go cannot say: the client functions, the
query keys, the helpers, query-parameter types, template-literal types and the views a module keeps deliberately
looser (ops's `TenantBilling`, `RevenueReport`, `ContingencyTenant`; identity's `Tenant`; pos's `Address`). The
client functions stay written by hand: their paths, query building and options are not uniform enough to generate,
and `api-requests.txt` (§3.2) pins them.

```bash
cd services/core && go run ./cmd/gen-sdk           # rewrite the generated files
cd services/core && go run ./cmd/gen-sdk -check    # exit 1 when one is not current
```

The check is `TestGeneratedSDKIsCurrent` (in `go test ./...`) and a step of its own in the Go job of `ci.yml`.
`*.generated.ts` is already outside the line counts, jscpd and knip (§4).

**What it reads.** `go list -export -deps ./internal/...`, then every package under `internal/` type-checked from
source (one object per type across packages, doc comments at hand: they become the JSDoc). `spec.go` lists per SDK
module the Go types its file declares, one line per package: `<package>: <name> …`, `<TS name>=<Go name>` where the
names differ, `in <package>: …` for request bodies. A Go type two modules list under one name is declared by the first
and re-exported by the other; a named struct the spec does not list is written out where it is used, and a struct met
again inside itself has to be listed.

**The rules** (`render.go`), as `encoding/json` writes the value: string, bool and the numbers as such; `time.Time` →
`Timestamp`, `uuid.UUID` → `ID`, `money.Amount` → `MoneyValue`, `httpx.Page[T]` → `Page<T>` (all from `../types`);
`qty.Qty`, `books.Date`, `books.Rate` → `string` (a request may send a quantity as `number | string`); crm's
`Optional[T]`, play's `Opt[T]` and try's `opt[T]` → `T | null`; `json.RawMessage` and `any` → `unknown`; `[]byte` →
`string`; a map → `Record<string, V>`; a slice → `T[]`; a pointer → `T | null`, except where `omitempty` leaves it out
(never null: an optional `T`); `omitempty` / `omitzero` → optional; embedded structs promoted as encoding/json does
(an embedded struct the spec lists is written by name: `Tax & { … }`). A type with its own `MarshalJSON` or
`MarshalText` must be in the `custom` table with its wire form, or generation fails. In a request (`in`) every member
is optional (it decodes as the zero value) and a pointer is not null.

**Enums.** A string type with constants is written as a union of their values: a defined type
(`contracts.OrderStatus`) or, for the constants that were untyped, an alias declared with them (`type ClosureStatus =
string`, its constants typed `ClosureStatus`). An alias is the same type as `string`, so no conversion, no JSON and no
snapshot changes (the API-shape analysis reads through it); K4 added 168 such aliases above the constant groups the
code already had, and typed the struct fields with them. An alias the spec does not list is written out as its union.
Where Go has no constants for the values (they are literals in the code), the field's tag names the TypeScript union
the module keeps.

**The `ts` tag**, for what the Go type cannot say: `ts:"-"` leaves the member out (bookkeeping the console never reads:
`tenant_id`, `created_by`, `attempts` …), `ts:"?"` optional (a member the hand-written type marked optional, kept),
`ts:"!"` required (a request member the server insists on), `ts:"null"` adds null (a nil slice the server writes as
null; a member a request may clear), anything else is the TypeScript type (`ts:"'pilot' | (string & {})"`,
`ts:"true"`, `ts:"Partial<Record<LimitKey, number>>"`); a name in it is a generated type or one the module declares by
hand, imported from there. 810 fields carry one.

**The surface.** `api-surface.txt` was regenerated; it differs from K0 only where the hand-written type was wrong:

| Type | Was | Is | Why |
|---|---|---|---|
| billing `PayProvider` | `holder?: 'lumetrix'` | (no `holder`) | `Holder` is `json:"-"`: never sent (review 2026-12-08, B-01) |
| identity `ApiKey` | no `scopes`, `created_by_key` | `scopes: ApiKeyScope[]`, `created_by_key?: string` | the same Go type as developer's `ScopedApiKey`, which had them |
| `Address` (closer, shield, stock), identity `CompanyAddress`, crm `ContactAddress` (and crm `AddressInput`, `UpsertContactInput.address`, built from it) | no `city`, `line2`, `region` | `city?`, `line2?`, `region?` | stale copies of the international address; sales's copy had them |
| books `WorkspaceTaxView.drift[]` | `Tax & { in_regime; locked; regime_rate_bps }` | plus `confidence?`, `scheduled_from?`, `scheduled_rate_bps?` | the same Go type as `codes[]`, which had them |
| ops `Overview.system` | `SystemStatus` | `sysinfo.Report` written out (components, info, status, uptime) | the overview sends the system report, not the system page's view |
| ops `ReleaseResult.kill_switch` | `KillSwitch \| null` (the ops view) | `tenancy.KillSwitch` written out | the release answers the bare kill switch (no scope, no incident) |

Every web workspace typechecks and its tests pass; five fixtures in three console tests and one in the SDK lost the `holder`
member `PayProvider` never had. Code lines (`measure.sh`): `packages/sdk` 12,966 → 4,727; Go core outside the tests
223,137 → 224,518 (`cmd/gen-sdk` 1,199, the aliases and their comments the rest); its tests 141,334 → 141,540
(`cmd/gen-sdk/gen_test.go`); every API-shape snapshot of §3 unchanged.

## 10. The splits and the guards (K6)

### 10.1 No hand-written file over 800 lines

At the start of K6, 122 hand-written files were longer than 800 lines: 99 Go, 17 TypeScript, 6 Python, 29 of them
tests; the longest `integrations/payment/simulator.go` (2,302), `modules/stock/service_inventory.go` (2,254) and
`integrations/commerce/shopify.go` (2,018). Each is split along its own seams, nearly always the section comments it
already had, into 192 new files (158 Go, 24 TypeScript, 10 Python). The longest hand-written file is now 800 lines
(`e2e/card_contingency_test.go`: one 789-line scenario); the data and generated files have no exemption to use. Shell
is not in the rule (`deploy/prod/tests/run.sh` is 3,219 lines).

| Kind | How it was split | For example |
|---|---|---|
| Go | Top-level declarations moved as text, comments and all, by line ranges at the file's section comments; the imports each file no longer uses dropped; `gofmt`. One package, so nothing outside it sees a difference; no declaration renamed or changed | `shopify.go` → `shopify_auth.go`, `shopify_catalog.go`, `shopify_orders.go`, `shopify_webhooks.go`; stock's `service_inventory.go` → `service_operations.go`, `service_moves.go`, `service_reservations.go`, `service_commit.go`; checkout's `public.go` → `public_types.go`, `public_view.go`, `public_quote.go`, `public_submit.go`; a test file into the scenarios it holds (`tokens_integration_test.go` → `tokens_api_integration_test.go`, `tokens_plans_integration_test.go`) |
| TypeScript | The same, with `export` added only to what the rest or another file uses; every importer of a moved export imports it from its new file (no re-export facades); a page's sections into a folder beside it | ops `RevenuePage.tsx` → `pages/revenue/TotalBand.tsx`, `Holders.tsx`; `lib/connectReads.ts` → `connectJson.ts`, `connectConnections.ts`, `connectRuns.ts`; `SchemaForm.tsx` → `SchemaNodes.tsx`; the POS copy into `copyEn.ts` and `copyBn.ts` |
| Python | Sibling modules; each importer imports a name from the module that defines it; a name a test monkeypatches stays in the module the test patches (`scorecard.vet_model_text`), a lazy import inside a function follows the name (`speech_set` reads `synth_world`) | `reply.py` → `reply_facts.py`, `reply_templates.py`, `guardrail.py`, `prompting.py` (`reply.py` keeps the LLM path and the quality checks); `synth.py` → `synth_world.py`; `scorecard.py` → `scorecard_understand.py`, `scorecard_markdown.py`; `speech_eval.py` → `speech_set.py`; `tests/test_reply.py` → `test_reply_quality.py` |

`kb/product/tools/prd_docx.py` (the Word edition of PRD v2) keeps the Markdown parsing and the build, and
`prd_docx_word.py` the Word side. python-docx is not installed here, so the split is proven by running both versions
against a recording stand-in for python-docx over `prd-v2.md`: the 34,555 calls into it are the same, argument for
argument.

The tests moved with the code they test, their helpers beside them; no test was deleted or weakened. The test fixtures
the split test files share live in a test directory (`apps/ops/src/test/connectFixtures.tsx`,
`apps/console/src/modules/connect/test/pagesFixtures.ts`), so they count with the tests (§4). One test changed what it
reads, not what it asserts: the demo's recorder check (`apps/demo/scripts/lib/quotes.test.ts`) reads the checkout form's
source as `CheckoutForm.tsx` and the `CheckoutParts.tsx` its line rows and payment choices moved to.

### 10.2 The proof

Every snapshot of §3 is the same after K6: `TestAPIShape` (the nine files), `TestAPIShapeAnswers`, `TestSeedData`, the
SDK's surface and requests, the UI kit's surface, the brain's `api_shape.json` and the gateway's `apishape.txt`. The
snapshot finds every handler by name wherever its file now is, and the source tests that read a file by name
(`ops/privacy_retention_test.go`'s retention constants, the demo's recorder check) still find what they look for. Every
suite passes: `golock.sh test -p 2 -count=1 ./...` (with the test database), console 978 tests, ops 410, checkout 185,
UI 184, SDK 177, demo 162, site 54, the brain's 949 (`pytest`), `ruff check` and `ruff format --check`, `npm run lint`,
every workspace's `typecheck`, the KB consistency tests.

### 10.3 Clones merged on the way

golangci-lint's `dupl` (§10.5) found four clones of 150 tokens or more. Three are merged: shield's lists of calls and of
advance payments build the same filtered, keyset-paged query (`filteredList` in `shield/store.go`; the SQL text is the
same), two bKash test harnesses of payments (`newBkashTestHarness` in `bkash_refund_lost_test.go`) and sales' dispatched
COD order of two tests (`dispatchedCODOrder`). The fourth, two of ops' route tables, is alike in shape only and carries
a `//nolint:dupl` that says so. In ops, `lib/connect.ts` held a private copy of the nine defensive JSON readers of
`lib/connectReads.ts`: both read them from `lib/connectJson.ts` now.

### 10.4 The KB

Where a document named the file a moved declaration lived in, it names the new one: the codebase tour's pointers and
its check script (`onboarding/codebase-tour.md` §5: checkout's `Submit` and `place` in `public_submit.go`, sales'
`confirmTx`, `reserve` and `autoApprove` in `confirm.go`), the retention schedule (shield's `eraseContact` and the history
cache in `store_reports.go`, the jobs' `Prune` in `jobs_ops.go`), the event catalogue (`TokenBucketEvent` and
`TokenBalanceEvent` in `tokens_grants.go`), Meta's window rule (`OutboundRule` in closer's `window.go`), play's draw
(`DrawPrize` in `draw.go`), ADR-0021's Stripe webhook test (`stripe_webhook_test.go`), the e2e runbook's helpers, the
demo runbook and README (`capture.ts`, `records.ts`), connect's test list, the AI-models runbook and the brain's README
(`guardrail.py`).

### 10.5 The guards

[ADR-0033](../adr/0033-compaction-and-code-budgets.md) decides them; CI runs them on every pull request and push.

| Guard | Where | Set at K6 |
|---|---|---|
| Code budget per area | `scripts/compaction/budget.sh loc` against `budget.txt`: scc's code lines of every area `measure.sh` prints (§4), each with and without its tests | the figures of §11; an area fails above its budget plus 2 %, and an area without a budget fails; lowered at R4 to round 2's figures (§17.4) |
| File length | `budget.sh files`: every Go, TypeScript, JavaScript and Python file git tracks or would track, generated files, `testdata` and `tests/data` aside | 800 lines |
| Line width | `budget.sh width`: the hand-written TypeScript and TSX lines of `apps` and `packages` wider than 240 columns (characters), generated files aside | added in R3 (§16.3): 318, the count at R3 (319 before it); it may only go down |
| knip | `budget.sh knip` (`knip.json`) | exports 0, types 0, files 12, unlisted 23, dependencies 0, devDependencies 0 (the files and unlisted imports are entry points and imports knip does not see; `budget.txt` lists them); since F4 files 0 and unlisted 0 (§12) |
| jscpd | `budget.sh jscpd` (`.jscpd.json`, per language as `finders.sh` counts) | TypeScript and TSX 225 clones, Go 916, Python 6; at R4 205, 491 and 6 (§17.4) |
| golangci-lint | `/.golangci.yml`, the Go and voice jobs | `dupl` 150 tokens (its default); `gocyclo` over 128 outside the tests (the most complex function, billing's `PricingSettings.validate`, is 128; 154 functions outside the tests are over the default of 30) |
| unused | `staticcheck -checks U1000` in the Go and voice jobs | 0 in both Go modules |
| The generated SDK | `go run ./cmd/gen-sdk -check` and `TestGeneratedSDKIsCurrent` (K4, §9) | current |

```bash
scripts/compaction/budget.sh                     # all five checks (loc, files, width, knip, jscpd); any of them by name
BUDGETS=/tmp/budget.txt scripts/compaction/budget.sh loc   # try a changed budget file
cd services/core && go run github.com/golangci/golangci-lint/cmd/golangci-lint@v1.64.8 run ./...
cd services/core && go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 -checks U1000 ./...
```

A budget goes down with the code: the batch that deletes lines lowers its area's budget in the same change. Raising a
budget, the file limit or a threshold is a reviewed change of `budget.txt` or `.golangci.yml` with its reason.

Two findings about the tools themselves:

* `unused` is not run through golangci-lint: version 1.64.8 (the one installed here, and the last of v1) reads the
  export data of packages built by Go 1.27 as missing, so every linter that needs types fails on every import
  (`undefined: pgx`). `dupl` and `gocyclo` read syntax only and run; `unused` runs as staticcheck's U1000, the analyser
  golangci-lint wraps.
* jscpd leaves out files of more than 1,000 lines (its `maxLines`). Before K6 that was 57 files (47 Go): the counts of
  §6 and §8.6 did not see their clones. Counted without the limit, the tree before K6 had 914 Go clones and 227 in
  TypeScript; after K6, with every file under 800 lines, 916 and 225. The budget is the second pair: from now on the
  limit leaves nothing out.

### 10.6 The numbers of K6

Code lines (`measure.sh`) before and after K6. Each split repeats the package clause and the imports in every new
file; that is all of the growth:

| Area | Before K6 | After K6 | Tests before | Tests after |
|---|---|---|---|---|
| Go `services/core` | 224,518 | 225,862 | 141,540 | 141,870 |
| Go `services/telephony-gateway` | 2,859 | 2,859 | 2,108 | 2,108 |
| TS `apps/console` | 83,149 | 83,242 | 17,217 | 17,235 |
| TS `apps/ops` | 26,971 | 27,117 | 6,824 | 6,884 |
| TS `packages/sdk` | 4,727 | 4,727 | 3,230 | 3,230 |
| TS `apps/checkout` | 6,284 | 6,302 | 2,155 | 2,155 |
| TS `packages/ui` | 6,241 | 6,255 | 2,845 | 2,846 |
| TS `apps/demo` | 4,465 | 4,502 | 1,923 | 1,925 |
| TS `apps/site` | 1,568 | 1,568 | 827 | 827 |
| Python `services/brain` | 12,886 | 12,873 | 6,230 | 6,218 |

## 11. The result (K0 to K6)

Hand-written code lines (scc's Code column, §4; generated files, `testdata` and the snapshots excluded) at the K0
baseline (§5) and after K6:

| Area | K0 | After K6 | Change | Tests at K0 | Tests after K6 |
|---|---|---|---|---|---|
| Go `services/core` | 230,643 | 225,862 | −4,781 (−2.1 %) | 137,044 | 141,870 |
| Go `services/telephony-gateway` | 2,861 | 2,859 | −2 (−0.1 %) | 1,734 | 2,108 |
| TS `apps/console` | 85,231 | 83,242 | −1,989 (−2.3 %) | 17,268 | 17,235 |
| TS `apps/ops` | 27,035 | 27,117 | +82 (+0.3 %) | 6,841 | 6,884 |
| TS `packages/sdk` | 12,966 | 4,727 | −8,239 (−63.5 %) | 2,620 | 3,230 |
| TS `apps/checkout` | 6,293 | 6,302 | +9 (+0.1 %) | 2,162 | 2,155 |
| TS `packages/ui` | 6,088 | 6,255 | +167 (+2.7 %) | 2,691 | 2,846 |
| TS `apps/demo` | 4,466 | 4,502 | +36 (+0.8 %) | 1,922 | 1,925 |
| TS `apps/site` | 1,569 | 1,568 | −1 (−0.1 %) | 827 | 827 |
| Python `services/brain` | 12,894 | 12,873 | −21 (−0.2 %) | 6,121 | 6,218 |

By language, outside the tests: Go 233,504 → 228,721 (−2.0 %), TypeScript 143,648 → 133,713 (−6.9 %), Python 12,894 →
12,873 (−0.2 %). **In total 390,046 → 375,307 code lines outside the tests (−14,739, −3.8 %)**; the tests grew from
179,230 to 185,298 (+6,068: the snapshots of K0, the kits' and the generator's own tests, `TestSeedData`, the split
test files' headers), so with them 569,276 → 560,605 (−8,671, −1.5 %). Of the reduction outside the tests, 8,239 lines
are the SDK's types, now generated (`packages/sdk/src/generated/`, 23 files and 8,239 code lines, outside every count
under the four conditions of §1).

**Against the target.** 3.8 % is far from the 25-35 % of §1 (97,500 to 136,500 lines outside the tests). K0 to K6 took
the shapes that could be proven route by route with little risk: the dead code, the handlers, the settings, the seeders,
the SDK's types, the console's problem, query and frame kits, and the splits. What is left is where a reduction of that
size has to come from, under the same snapshots and now against the budgets of §10.5: the modules' `service.go`,
`store.go` and `domain.go` (§7: about 37,700 code lines at K0), the integration tests (74,816 lines in 283 files at K0)
that repeat their harnesses, and jscpd's 916 Go and 225 TypeScript clones.

What the finders report after K6, against K0 (§6):

| Finder | K0 | After K6 |
|---|---|---|
| `deadcode ./...` (core) | 127 | 75: 47 in `platform/testkit` (reached by tests only), the rest small platform helpers (`pdf` 5, `ports` 3, `vault` 2, `integrations/channel` 2 …) |
| `deadcode -test ./...` (core) | 44 | 0 |
| `staticcheck ./...` | 58 (core), 1 (gateway) | 20 (core), 0 (gateway); U1000 0 |
| knip | 176 unused exports, 221 unused types, 13 files, 22 unlisted, 3 unused dependencies | 0, 0, 12 files, 23 unlisted (the extra one is `CheckoutParts.tsx`'s `lucide-react`, moved from `CheckoutForm.tsx`), 0 |
| jscpd, TypeScript + TSX | 317 clones, 3,327 duplicated lines (files over 1,000 lines unread, §10.5) | 225 clones, 1,952 lines |
| jscpd, Go | 819 clones, 7,361 lines (the same limit) | 916 clones, 7,824 lines (every file read) |
| jscpd, Python | 6 clones, 65 lines | 6, 65 |
| ruff | 0 | 0 |
| vulture (60 %) | 47 | 45 |
| golangci-lint `dupl` (150 tokens), `gocyclo` (over 30, outside the tests) | not run | 0 (§10.3); 154 |

## 12. Round-1 follow-ups (F4)

The bugs round 1 logged as first reported, each fixed with a regression test or kept open as a tool limit written
here. No route, JSON key, setting, event or migration changed; the snapshots that changed did so because a bug was
fixed, and say so below.

| Bug | What F4 did | The proof |
|---|---|---|
| BUG-1545 | The console's permission rule is the server's: `hasPermission` matches each held pattern as `rbac.Match` does (`*`, the key, a trailing `*` as a prefix, a leading `*.` as a suffix), on every screen. `*.read` now grants `books.reports.read` and the crm, sales, closer and books screens, which it did not; `usePermissions({ anyRead })` is gone | `platform/rbac/testdata/match.json`: one table of cases that `TestMatchCases` (Go) and `apps/console/src/lib/me.test.ts` both run; the console test also checks every role of `roles.txt` against every declared permission of `manifests.json` |
| BUG-1535, BUG-1538 | The tamper tests changed a token's last two characters, which in unpadded base64 carry only part of a byte: about one token in a thousand stayed valid. `testkit/tamper.Symbol` changes the second-to-last character, which always carries six bits of its own, in billing's document token, the simulator's token (payments and `integrations/payment`), the Stripe link state, pilot's approval and stop links, notify's unsubscribe token and checkout's link token (`tamper.At`) | `tamper_test.go`: every MAC length from 1 to 33 bytes, every byte value |
| BUG-1537 | `owletly seed` run twice changes nothing: the stock seeder evaluates reorder and season alerts only on a pass that wrote stock data (the other seeders had moved the stock since); books' seeder provisions without an audit row when nothing changed (`provisionBooks`, the action still audits every run); edu's seeder installs the starter academy only when its version is not installed | `TestSeedData` fails on any table the second run changes; `seeddata.txt` lost its second-run section (14 lines), the first run's tables are unchanged |
| BUG-1539 | Settings → Workspace shows the plan from billing's subscription (`plan_name`), and only to the roles that see billing (owner, admin, accountant); `/me` has no plan | `SettingsPage.test.tsx` |
| BUG-1541 | Flow B has its own provider constants (`contracts.PaymentProvider*`); the union gains `nagad`, which a payment row of a merchant's Nagad account still carries. SSLCommerz stays apart on purpose (the SDK's `SSLCommerzProviderName` and `AnyProviderName`). The SDK's surface changed by that one member (`api-surface.txt`, 5 lines) | `TestGeneratedSDKIsCurrent`, `api-surface.test.ts` |
| BUG-1532, BUG-1548 | `lucide-react` is a dependency of checkout; `@owletly/demo` an optional peer dependency of console, ops and checkout (only the demo build resolves it, and the production web image installs without `apps/demo`: a dev dependency would pull the demo's tree into its build stage). The n8n and Zapier apps are knip workspaces of their own, so their listed dependencies count | knip `unlisted` 0 (budget 23 → 0) |
| BUG-1533 | `knip.json` declares the entry points knip did not know: the k6 scenarios, `deploy/eslint.config.js`, the status page's stylesheet, the site's `src/entry.ts` (k6's own modules are not npm packages: `ignoreDependencies`) | knip `files` 0 (budget 12 → 0) |
| BUG-1534 | knip read the console's `frames.test.ts` glob of every `.tsx` file (`import.meta.glob`, `?raw`) as an import of each module whole, so it checked the exports of none of the console's 353 `.tsx` files. The test reads the files from the disk now; the 115 exports and types knip then reported were used only in their own file and lost their `export` | knip `exports` and `types` 0 over the files it now reads |
| BUG-1549 | `name_casing_scan.py` formatted; the brain's `make lint` (CI) checks `kb/product/tools` as well | `ruff format --check` |
| BUG-1550 | The six comments name the files their symbols moved to | |
| BUG-1526, BUG-1528 | Already fixed in the tool (BUG-1527, BUG-1529; §3.1) | `TestAPIShapeHandlerInputs` |

Still open, as limits of the tools:

* **knip and dynamic imports** (BUG-1534). A module loaded with `import()` (React's `lazy`, react-router's `lazy`, a
  lazy helper) counts as used whole, and a package's entry points are its public API: 182 of the 805 source files
  of the apps and packages, every lazily loaded page among them, have their exports unchecked. Planting an unused
  export in each file and running knip is how the count was taken.
* **golangci-lint 1.64.8 and Go 1.27** (BUG-1546, §10.5): `unused` runs as staticcheck's U1000 until golangci-lint v2
  can be installed.

## 13. Round 2: the Go clones (R1)

R1 worked down jscpd's Go report from the largest clone family, folding each repeated shape into one typed helper
next to the code that uses it, or into `platform` when three or more modules share it. No route, code, JSON key,
setting, event, migration, permission, SDK type or console screen changed: every snapshot of §3 is as it was.

| Where | What it holds now |
|---|---|
| `platform/httpx` | the handler heads `TenantPage`, `TenantAndParam`, `TenantAndBody`, `TenantIDAndBody`, `TenantIDAndOptionalBody`, `TenantAndQueryUUID` / `Bool` / `Int` and `TenantAnd` (the tenant, then a read of it: `tid, cfg, err := httpx.TenantAnd(r, m.svc.settings)`); `ApplyIDOptional`, `Reason`, `ReadBody`, `MemWriter`, `CallerUserID` |
| `platform/db` | `PlatformRead` / `PlatformWrite` (§8.2's pair over platform transactions), `Savepoint`, `AmbientRead`; every transaction whose closure only set one variable from one call returns it (54 more) |
| `platform/module`, `events`, `telemetry`, `config`, `settings`, `money`, `incidents` | `ObjectSchema`, `PingDB`, `NotInitialised`, `ActionCall.TenantScoped`; `events.Publish`; `telemetry.Inc`; `config.PublicBase` and `DeriveHost`; `settings.KeepMasked`; `money.DivRoundHalfEven`, `RatMinor`, `ASCIIDigits`; `incidents.Scan(row, extra…)`, which ops' incident list reads its two `incident_meta` columns through |
| `contracts` | `TrainingOptedIn`, `TrainingQuery.Bounded` and `Args` (the `$1` to `$5` of the three training sources' pages), `MerchantOf`, `ContactArchived` |
| `integrations/ikit`, `metaapi` | `NewRegistry` and `Factory[P]` (each kind's `Adapters`, which the hub resolves from directly), `Failures`, `NewJSONRequest`, `SignedJSON`, `SignTimestamped` / `CheckTimestamped`, the simulators' state-file helpers; `metaapi.GraphError` (`DecodeGraphError`, `Detail`), `ValidGraphVersion`, `ValidGraphBase` for ads, channel and the Meta catalog |
| `platform/testkit` | `Start` (a test's own `Deps` with a live hub), `Env.Expect`, `ExpectProblem`, `SignUp`, `Login`, `Seed`, `Settle`, `Publish`, `DeliverPaymentHooks`, `MergeSettings`; `StatusJSON`, `Problem`; the outbox readers (`OutboxOf`, `OutboxData`, `OutboxWhere`, `OutboxEvents`, `DataOf`, `CountType`, `Event`); `OwnerDB`, `OwnerConn`, `PlatformScalar`, `TenantScalar`, `PlatformColumn`; `EmptyDB`, `MigrationsBefore`, `MigrateModule`; `ZoneWorkspace`; the `Catalog` and `Contacts` fakes that sales, checkout, try and play embed, each keeping its own oddities as methods of its own |

Three tests became table tests in `internal/modules/all` (`TestMetaSecretsClearedByMigration` of closer, live and
pulse; `TestTenantTablesReferenceTenants` of billing and payments; `TestSettingsSchemasCoverTheirDefaults` of the
manifests' generic checks), and notify's `TestQuietUntil`, a copy of clock's, went.

Kept as they were, because the snapshot reads them: a query parameter read through a slice of names (payments'
`bkashRefs` and `nagadRefs` as one helper turned their `< query paymentRefId` into `< query ?`), and a JSON decode
moved out of a handler (`< decode`), so pulse's, shield's and payments' settings previews each keep their merge.

jscpd's Go report went from 916 clones (7,824 duplicated lines) to 536 (3,881); scc's code lines of `go core` from
225,907 to 223,819 and of `go core tests` from 141,920 to 139,757.

## 14. Round 2: the integrations (R2)

R2 took `internal/integrations` (the hub, the eleven kind packages, `ikit` and `metaapi`): the adapters' and the
simulators' shared scaffolding went into an adapter kit and a simulator kit, and every live adapter and simulator that
repeated it now uses them. No route, code, JSON key, setting, event, migration, permission, SDK type or console screen
changed: every snapshot of §3 is as it was.

### 14.1 The proof: the wire golden files

Before an adapter's transport changed, its wire behaviour was recorded, and every later step had to reproduce it byte
for byte:

| Golden files | What they pin | Regenerate |
|---|---|---|
| `internal/integrations/testdata/wire/*.txt` (21), written by `wire_test.go` and its scenarios `wire_courier_test.go`, `wire_wallet_test.go` (with the telephony gateway), `wire_meta_test.go`, `wire_payment_test.go`, `wire_messaging_test.go` | each live adapter driven through its operations on a recording transport with scripted answers: every request as the adapter built it (method, URL, every header, the body and its length) and what the operation returned (its value as JSON, or its error with the problem a caller answers, its meta and whether it is retryable or rate-limited); every error class (400 to 503, a transport error, an unreadable answer) on a representative call; for the channel adapters' `FetchMedia` also answers whose connection drops part way (`cutOff`) and bodies at and past the read limits, each on the download the adapter actually makes (WhatsApp's is the lookaside URL its media metadata names, with the Bearer token; Messenger's and Instagram's the attachment's URL); a body over 1 KiB is written as its length and its first 64 bytes; for Steadfast, bKash v1 and v2 and Nagad a 2xx whose body never arrives or is empty, an outcome nobody knows since F5 (§15). Steadfast, Pathao, RedX, bKash v1.2.0-beta and v2 (with the token refresh), Nagad, the telephony gateway, Meta ads (insights and the Conversions API), Messenger, Instagram, WhatsApp, closer's onboarding graph, Stripe (with Connect OAuth), SSLCommerz, the four SMS routes and the two chat forwarders | `go test ./internal/integrations -run TestWire -update-wire` |
| `internal/integrations/commerce/testdata/wire/*.txt` (61), written by `commerce/wire_record_test.go` | every request the commerce contract tests' fake platforms receive, as received (sorted: some tests send concurrently): the eight platforms, their OAuth and webhook flows. The contract tests assert what the adapters do with the answers | `go test ./internal/integrations/commerce -update-wire` |

Random values are masked (PKCE verifiers, Shopify idempotency keys, WooCommerce webhook secrets, Nagad's RSA-sealed
fields, a test on the real clock); process-wide token caches (bKash, Pathao) are keyed by a base URL unique to each run.
The last matching answer wins, so a one-shot answer (`once`, `broken`, `cutOff`) added before a standing one (`on`)
for the same path is never given; `golden` fails on a one-shot answer no request took (`TestWireOneShotOrder`). That
check found three scenarios that tested something other than their name, each now recorded again on the code before
R2 and reproduced by the code after it: WhatsApp's media scenarios answered on the attachment's URL, which WhatsApp
never fetches, and the Meta ads campaigns and the onboarding graph's pages read one page where they meant two.

### 14.2 The adapter kit

| Where | What |
|---|---|
| `ikit/http.go` | `Request` (JSON, form or raw body, `Accept`, headers set after the body's content type), `NewRequest`, `BasicAuth` (the HTTP Basic `Authorization` value, as `SetBasicAuth` sets it), `Do` (sends through the Config's client and reads at most a limit; the transport error is the client's own, the read error is `Response.ReadErr`), `RedactURL` (the transport error without the URL that carries a token or a signed query), since F5 (§15) `SafeURLError` and `SafeURL` (what `NewRequest` and `Do` quote of a URL: its query values and userinfo masked) and `Response.Unreadable` (a 2xx cut off or empty), `Outage` (5xx and 429 → retryable, 401 and 403 → integration_not_configured, where a kind treats them alike) |
| `ikit.Config` | `BaseOr` (the credential base_url, else the Config's override, else the default: couriers and wallets), `TakaMinor` (a taka amount as a number or a string, in poisha) |
| `metaapi` | `Endpoint` (a Graph adapter's base and version: override, configured, default, both checked), `Proof` (appsecret_proof) for ads, the channel adapters, closer's onboarding graph and the Meta catalog |

On the kit: the couriers' and the wallets' `call` (the wallets' with `send`, which keeps the not-sent / maybe-sent
distinction of BUG-1002 for bKash v2's `post` too), the telephony gateway, Meta ads (one `send` for insights and the
Conversions API), the channel adapters and the onboarding graph (the debug_token call keeps its own headers), Stripe's
`call` and Connect OAuth, SSLCommerz's `call`, the commerce transports (`liveDo` and the new `liveSend` for Shopify,
WooCommerce and Daraz; the WooCommerce refund; `OAuth2.token`; `lvHTTP` for Amazon, Whop, Google, AliExpress and the
Meta catalog, whose `lvRequest` is now `ikit.Request` and whose `lvResponse` is `liveResponse`), the messaging routes'
calls (`messaging/sms.go`'s `do` and `doOK`: build, send, read 64 KiB, and the 300-or-more check where a route
does no more; each route keeps its own transport error text, the chat forwarders' without the URL that is their
secret), the channel adapters' `FetchMedia` (the error envelope still read to 64 KiB, the media to 16 MB and one byte)
and the hub's simulator deliverer. `ikit.NewJSONRequest` (R1) went: `NewRequest` replaces it. SSLCommerz keeps its own
`redactTransport`: its texts differ from `RedactURL`'s (a timeout reads "timeout", a URL inside the inner error is
replaced), and the Graph adapters' text reaches clients (closer stores a failed send's error text on the message), so
neither can take the other's.

Merged on the way: in commerce, `minorDecimal` is `lvDecimal`, `decimalMinor` rounds with `money.RatMinor` (the
same half-to-even rounding), `lvAbs` is `abs64`, `closedOrder` is `Closed`, `proofOf` is `metaapi.Proof`, and
`FromResponse` (used by `liveDo` only) is the unexported `rateLimited`; in payment, the one-off rails' seven Flow A and
settlement refusals are one embedded `oneOff`, the mode and endpoint choice of bKash, Nagad and SSLCommerz is
`railMode` / `railBase`, and bKash and Nagad map a wallet payment with one `fromWallet`.

Paths changed only where nothing can reach them or nobody sees them. A request body that cannot be encoded (every
adapter encodes maps and structs of strings and numbers) is reported as the request that could not be built, except
on `liveSend` and the WooCommerce refund, which keep their texts (`<platform>: encode request: <json's error>`,
`woocommerce: encode refund: …`; `TestLiveSendEncodeErrorText`); Shopify's token call, which used to ignore that error
and send an empty body, now answers `shopify: encode request` too. The text of an internal error's cause (logged,
never answered: `apperr.Internal`) is `<platform>: build request` for every commerce transport on `liveSend`: Daraz's
token call said "build token request" and Shopify's "token request". The build error itself is never wrapped: on a malformed URL it is a `*url.Error` that prints the URL, and Daraz's carries
`access_token` and `sign` (`TestDarazMalformedBaseDoesNotLeakToken`). `FetchMedia` with no client set uses the kit's
default client instead of failing, and reads an error answer's body past 64 KiB before cutting it there.

Kept as it was, and reported for its own fix (F5, §15): the couriers' `call` and the wallets' `call` (bKash
v1.2.0-beta and Nagad; bKash v2's `post` decodes every 2xx and already answers a sent outage) read a 2xx whose body
never arrived as an empty answer: Steadfast refuses the parcel with "no detail" and tracks an empty status, and a bKash
v1 refund or a Nagad verify reads as failed although the wallet may have acted. The wire golden files pinned it, so the
fix changed them on purpose.

### 14.3 The simulator kit

| Where | What |
|---|---|
| `ikit/sim.go` | `AsSimulator[S]` (every kind's `AsSimulator` is one line), `ParseSigned` (a simulator webhook's signature check and decode: courier, wallet, telephony) |
| `ikit/statefile.go` | `StateLock`: the cross-process lock of a simulator's state files with the purge handling of BUG-0997 (the lock file at the path replaced after the directory was emptied), which the payment and the commerce simulators each implemented; `OpenLockFile`, `ReopenLockFile`, `SameFile`, `LockFile` and `UnlockFile` are inside it now |

The kits' own tests are `ikit/kit_test.go`.

### 14.4 The numbers

scc's code lines (§4) of `internal/integrations` outside the tests, before and after R2:

| Package | Before | After |
|---|---|---|
| `commerce` | 13,756 | 13,565 |
| `payment` | 7,305 | 7,165 |
| `channel` | 2,218 | 2,132 |
| `brain` | 1,678 | 1,678 |
| `messaging` | 1,656 | 1,608 |
| `wallet` | 1,502 | 1,439 |
| `courier` | 1,067 | 1,018 |
| `ads` | 883 | 822 |
| `telephony` | 406 | 387 |
| `hub.go` | 379 | 375 |
| `metaapi` | 309 | 338 |
| `ikit` | 294 | 468 |
| **total** | **31,453** | **30,995 (−458, −1.5 %)** |

The tests grew from 17,350 to 18,821 code lines (the wire scenarios and the kits' tests; the golden files are
`testdata`, outside every count). `measure.sh`: `go core` 223,819 → 223,361, `go core tests` 139,757 → 141,228.

**Against the target.** The batch asked for at least 20 % (about 6,300 lines); R2 reached 1.5 %. What R1 had not
already shared (`ikit`'s registry, failures, signatures, state-file helpers and `metaapi`'s Graph errors, §13) was
small: jscpd finds 47 clones (381 lines) in the whole of `integrations`, tests included, and at 25 tokens and 3 lines
1,455 duplicated lines outside the tests, mostly pairs of three to ten lines that differ in one field or one error.
The rest is each provider's own wire mapping (request bodies, decode structs, status and error tables that differ per
provider and are pinned by the golden files), the contract types (`commerce/types.go`, `payment/provider.go`), the
profiles and marketplace tables, and the simulators' domain behaviour (the payment simulator's sessions, renewals,
disputes and retention; the commerce simulator's accounts, orders, payouts and persistence), which modules' tests and
the TEST pages rely on. A cut of 20 % there means removing or rewriting behaviour, not scaffolding. Left for a later
round, each with its own proof: the payment simulator's lock-and-flush sequences (77 explicit unlocks; a deferred
form changes which error paths deliver queued webhooks, so each needs its own golden first), the process-wide token
caches of bKash v1, bKash v2 and Pathao, the brain client's transport (its `http.Client` is built inside `brain.New`,
so it needs an injectable transport before a wire golden can pin it), and SNS's certificate and confirmation fetches.

## 15. Round 2: the integration defects (F5)

R2's review confirmed three defects in `internal/integrations` that its wire golden files had pinned as they were
(§14.2). F5 fixed them, re-recorded the golden files to the corrected outcome on purpose, and searched the package for
any other error or log line that could carry a key, a token or a secret from a URL or a header. No route, code, JSON
key, setting, event, migration, permission, SDK type or console screen changed: the API-shape snapshots of §3 are as
they were.

| Defect | The fix | Tests |
|---|---|---|
| **S3, money.** The wallets' `call` (bKash v1.2.0-beta, Nagad) and the couriers' `call` read a 2xx whose body did not arrive (cut off before it, `Response.ReadErr`) or was empty as an empty answer: a bKash v1 refund the wallet may have executed read as a failed refund, which invited a second refund; a Nagad verify as a failed payment; a Steadfast booking as refused ("no detail") and a track as no status | `ikit.Response.Unreadable` (the answer was cut off, or empty). On a 2xx that must carry an answer, the wallets' `call` and bKash v2's `post` answer it as a sent outage (`sentErr`, `maybeSent`), so a refund is `refund_outcome_unknown` (the payment kind's pending manual refund `provider_outcome_unknown`: never sent again, settled in the merchant's panel, or by Refund Status on v2) and a verify a retryable outage; a bKash v1 execute whose answer was lost is settled by the payment query at once, as v2's already was. The couriers' `call` answers it as a retryable outage (`ikit.ErrUnavailable`; a booking carries the merchant ref, which makes it idempotent at the courier) on every call that decodes its answer, which reaches beyond the booking and the track: an empty 2xx to a Steadfast or Pathao customer history (once zero deliveries, cached as fresh history) is an outage that shield shows as a degraded provider, an empty Pathao token grant (once `integration_not_configured`, "no access token issued") and an empty RedX area lookup (once `courier_rejected`, "no delivery area") are outages too. A RedX cancel never reads its answer and passes no `out`, so a 204 or an empty 200 is still a cancel | `wallet` `TestAnswerThatCannotBeReadIsNeverAnOutcome` and the cut-off and empty cases of `TestCallTellsWhetherTheRequestMayHaveBeenSent`; `courier` `TestAnswerThatCannotBeReadIsAnOutage` and `TestEmptyAnswerOnlyFailsCallsThatReadIt` (a RedX cancel answered 204 or an empty 200 is a cancel; a Steadfast and a Pathao history answered so are outages); payments `TestBkashRefundWhoseAnswerCannotBeReadIsNeverSentAgain` (live bKash v1 against a fake: the refund is handed to the merchant, sent once, never recorded as failed; the execute is captured by the query); `ikit` `TestUnreadable`; golden scenarios "… cut off before its body", "… cut off part way", "… answered with an empty body", "ExecutePayment answer cut off (the query answers)", "ExecutePayment unanswered (5xx, the query answers)" and "ExecutePayment transport error after sending (the query answers)" in `wallet-bkash`, `wallet-bkash-v2`, `wallet-nagad` and `courier-steadfast` |
| **S3.** A request that could not be built (a malformed base URL) failed with `http.NewRequest`'s `*url.Error`, whose text is the whole URL: Daraz's carries the seller's `access_token` and `sign`. R2 had already stopped `liveSend` wrapping it; the kit itself still handed it to every other adapter | `ikit.NewRequest` and `ikit.Do` mask the URL a `*url.Error` quotes (`ikit.SafeURLError`, `ikit.SafeURL`: the userinfo, every query value and the fragment become `REDACTED`; the scheme, host, path and the query's keys stay, so the error still names the call). The userinfo runs to the last `@` after the scheme wherever it sits, so a password with an unescaped `/`, `?`, `#` or `@` cannot escape the mask (an `@` in a path or query costs the error the text before it); with no `://` before that `@` (a base URL missing its `//`, `user:pass@host/x`, which `http.NewRequest` accepts) it runs from the start, and the transport's detail, which quotes the user name as the scheme (`unsupported protocol scheme "user"`), becomes a fixed `malformed URL (no "//" after the scheme)`: such a URL is never sent. A URL that does not parse keeps only its scheme and loses the parser's detail: `url.Parse` quotes its input without the fragment, and the detail quotes the authority it choked on (`invalid port ":pa" after host`). A transport error keeps its type, its cause and `Timeout()` | `ikit` `TestSafeURL` (passwords with `/`, `?`, `#`, a space and a bad escape, through `url.Parse` and `NewRequest`; a URL without `//` through `Do`), `TestDo`; `commerce` `TestDarazMalformedBaseDoesNotLeakToken` now also writes each error to a log line and greps it |
| **S4.** Alpha SMS's status poll takes `api_key` in the query, and its transport error quoted the URL, so notify's "sms status poll failed" warning wrote the key into the logs | messaging's `do` masks its client's error (`SafeURLError`), and a request it cannot build goes through the route's failure text too, so a chat forwarder whose URL is the secret (the Telegram bot token in the path, the Slack webhook) never quotes it | `messaging` `TestAlphaSMSPollErrorNeverCarriesTheAPIKey` (the error and the log line notify writes; SMTP and POP3 URLs that do not parse, with a `/`, `?` or `#` in the password, and ones that parse with the password's leading digits as the port, or with no `//`, through `Validate`; a Telegram and a Slack URL that do not parse); golden `messaging-alphasms` ("GET transport error") |

Found by the search: `messaging.ParseServerURL` quoted an unparsable SMTP or POP3 URL with its password
(`OWLETLY_SMTP_URL`, `OWLETLY_BOUNCE_URL`; `Validate` refuses the start with it, so it reached the startup log), and now
quotes neither the URL nor the parser's detail ("not a URL (percent-encode any '/', '?', '#' or '@' in the user name or
password)"). Its port error quoted the port, and a password that starts with digits before an unescaped `/`, `?` or `#`
parses (`smtp://owletly:1234567/abc@mail.test` is host `owletly`, port `1234567`): above 65535 the error put the start of
the password in the startup log, within 1–65535 the URL was silently read as the wrong server. `ParseServerURL` now
refuses any URL with an `@` that `url.Parse` did not take as the end of the user name and password, and any URL with
an `@` left in its path, query or fragment (a user name that is an e-mail address with a password holding an unescaped
`/`, `?` or `#`: `smtp://a@b.test:1234/x@mail.test` parses as user `a`, host `b.test`, port 1234; third review),
("the user name or password is not where a URL expects it", before anything quotes a part of the URL; an `@` elsewhere,
in a `ca_file` path, is percent-encoded as `%40`), and its port error quotes nothing ("bad port (want 1-65535)").
`SafeURL` starts its mask after a `://` only when it follows a scheme at the very start, so a password that itself
holds `://` is masked too. Such a URL was
already wrong; it now stops the start in `Validate` instead of pointing the mailer at the user name. Fixed the same way as the kit: SNS's subscription confirmation quoted its `Token` on a transport
error (`TestSNSSubscriptionURL`), and the brain client returned its URL's build and transport errors unmasked (the brain
key is a header, but `OWLETLY_BRAIN_URL` is not validated and its fallback logs the error). Already safe, and left so:
the Graph adapters, Meta ads and the onboarding graph drop the URL (`RedactURL`), SSLCommerz its own way
(`redactTransport`: `store_passwd`), the commerce transports never quote the request (`liveDo`, `lvHTTP`, the
WooCommerce refund), the chat forwarders' transport errors, and every token carried in a header (the client never
quotes a header). One golden line changed beyond the three defects: Stripe's retrieve transport error now reads
`expand%5B%5D=REDACTED`, since every query value is masked whatever its name (a list of secret names would miss the
next provider's).

scc's code lines (§4), before and after F5: `internal/integrations` outside the tests 30,995 → 31,085 (+90: the kit's
masking and `Unreadable`, the v1 execute's query, `ParseServerURL`'s misread userinfo), its tests 18,821 → 19,122;
payments' tests 6,792 → 6,849. `measure.sh`: `go core` 223,361 → 223,451, `go core tests` 141,228 → 141,586.

## 16. Round 2: the console's pages (R3)

R3 took the pages of `apps/console` and `apps/ops`: every page shape that three or more screens wrote out for themselves
is one typed component now, in `@owletly/ui` when both apps use it, else in the app's own kit, and every copy that could
move without a change in what it does moved onto it. No test changed; every suite is green (console 1,032 tests and ops
412 with the kits' own, UI 190, SDK 177, checkout 185, demo 162, site 54), as are `typecheck`, `npm run lint` and the
four builds. The kits' tests: `packages/ui/src/components/kits.test.tsx`, the console's `src/lib/kits.test.tsx`,
`src/lib/chart.test.tsx` and `src/lib/combobox.test.tsx`, ops' `src/components/kits.test.tsx`. The SDK's snapshots (`api-surface.txt`,
`api-requests.txt`) are as they were; the UI kit's `api-surface.txt` only gains the new exports (regenerated, nothing
else in it changed).

### 16.1 The kits

| Kit | Where | What it is | Call sites |
|---|---|---|---|
| `FormDialog` | `@owletly/ui` (`components/Dialog.tsx`) | the create, edit and confirm dialog: the body, Cancel and the submit button (`submitLabel`, `pending`, `submitDisabled`, `tone`, `submitIcon`, `cancelLabel`, `cancelTone`, `onCancel`, `lockCancel`). `form` keeps each dialog's Enter: `true` (default) the button is the form's own submit button (`form={id}`), so Enter submits exactly when the button would; `"detached"` the body is a form whose button is not its submit button (Enter submits only where the browser lets a form without one); `false` a plain body, only the button submits. `ConfirmDialog` is a `FormDialog` now (detached, as it was) | 67 (26 form, 19 detached, 22 plain) |
| `TextField`, `TextareaField`, `SelectField`, `fieldOf` | `@owletly/ui` (`components/form.tsx`) | a control in its `Field` in one element. The field takes `label`, `help`, `error`, `required`, `id`, `inline`, `labelAside` and `fieldClassName`; everything else, `className` and `disabled` too, goes to the control (105 of the 107 disabled fields wrote `disabled` on the control, whose label is not dimmed; a field greyed out whole is still `<Field disabled>`) | 361 (one in the UI kit's own two-step set-up) |
| `SectionCard` | `@owletly/ui` (`components/Card.tsx`) | a `Card` with its `CardHeader` (when it has a title, description or actions) and its `CardBody` (`headerClassName`, `bodyClassName`) | 153 |
| `TitledSection` | ops `components/QueryState.tsx` | a page section labelled by its `SectionTitle` (`anchor` is the section's own id) | 34 |
| `UnsavedBar` | ops `pages/pricing/ApprovalParts.tsx` | the bar under an edited price table (the v1 catalogue and pricing v2) | 2 |
| `BackLink` | console `shell/AreaFrame.tsx` | "← Orders" in the console's three looks (`crumb`, `quiet`, `record`), and the local `Back` and `BackLink` copies of crm, sales and connect | 30 |
| `useNow` | console `lib/hooks.ts` | the clock that ticks while a page shows it: six copies (closer, connect, live, shield, stock, settings); each caller names its interval | 15 |
| `toDhakaLocalInput`, `fromDhakaLocalInput` | console `lib/zone.ts` | live's and play's identical datetime-local helpers | 10 |
| `useCombobox` | console `lib/combobox.ts` | the search-as-you-type picker's state and ARIA (`bind(items, onPick)` gives the input's and each option's props): live's product search, stock's product picker and the supplier picker, which open on focus, stop at the list's ends and pick on mouse-down. Sales' and crm's pickers wrap round and pick on click, so they keep their own | 3 |
| `FilterCell` | console books `components/controls.tsx` | a list filter's small label over its control | 16 |
| `RequiredMark`, `FieldsetError` | `@owletly/ui` (`components/form.tsx`), not exported | the asterisk and the fieldset error that `Field` and the schema form wrote out three and four times | 6 |
| `useChartWidth`, `ChartToggle`, `ChartTable` | console `lib/chart.tsx` | the charts' frame: the width a chart draws at (`min`; `initial`, `measure` on mount for pulse, `watch` to observe the new element after the table view for billing), the "Show as table" switch (`ring`: the area's focus ring) and the table view (`caption`, `head`: the first column left-aligned, the figures right-aligned, `maxHeight`). Checkout's, pulse's, shield's and billing's daily charts; ops' `MonthlyColumns` keeps its own (the kit would have to move into `@owletly/ui`) | 4 |
| `CodeInput` | `@owletly/ui` (`twostep/TwoStep.tsx`), not exported | the six-digit code box of the sign-in step and the set-up | 2 |

The call sites moved by codemods over the TypeScript syntax tree, not by hand: each moved a site only when the result
did the same (a dialog whose Cancel or submit button carried anything else, whose body was not one form or one element,
or whose form submitted something other than its button stayed a `Dialog`: 33 with a footer do), kept every attribute's
text, and skipped any site whose new line would pass 240 columns or that came out no shorter. A check over every changed
file compared its multi-line template literals before and after (re-indenting moves code, never a string).

**What the console shows differently:** nothing. The forms of the converted dialogs have a generated id instead of their
own (`account-form`), which nothing referred to but their own button; the five whose form only prevented its submit
(ops' incident, tenant and app-credential dialogs) have a plain body, which behaves the same.

### 16.2 The numbers

| Area | Before R3 | After R3 | Tests before | Tests after |
|---|---|---|---|---|
| TS `apps/console` | 83,242 | 81,672 (−1,570, −1.9 %) | 17,266 | 17,463 |
| TS `apps/ops` | 27,117 | 26,690 (−427, −1.6 %) | 6,884 | 6,914 |
| TS `packages/ui` | 6,255 | 6,315 (+60: the kits) | 2,846 | 2,899 |

The console and ops together: 110,359 → 108,362 code lines (−1,997, −1.8 %); with the UI kit, −1,937. The UI kit's code
is above its budget of §10.5 (6,255) and inside its margin (6,381): the shared kits live there (§16.3), and its budget can
only go down, so it stays at 6,255 until the kit loses as much elsewhere. jscpd's TypeScript clones (the budget's count,
§10.5): 225 → 208.

**Against the target.** The batch asked for at least 10 % (about 11,000 lines); R3 reached 1.8 %. The shapes with three
or more copies were the dialogs, the fields, the cards, the titled sections, the back links, the clocks, three of the
pickers and books' filter cells: K5 had already folded the problem, query, permission and frame shapes (§8.6), and what
jscpd still finds in the two apps outside the tests is 119 clones of 1,343 lines, 97 of them pairs under 15 lines that
differ in their words or one class (after the review's round, §16.3, 117 clones of 1,210 lines: all of them shared would
take about 1 % more). The rest is each screen's own content: its columns, its copy, its layout and its logic. A
formatter is no lever either: prettier at 200 columns makes the console longer (82,282 code lines where it then had
81,852), so the apps are already about as dense as a formatter writes them. What the first round left, and what became
of it (§16.3): the charts' frame is shared (four of its five copies). Not shared, and why: sales' and crm's pickers (two
copies that differ from each other and from `useCombobox`: they wrap round, pick on click, name their options by
position, close 150 and 120 ms after a blur, and sales' steps back from a product's variants on Esc and Backspace; one
hook would need four switches for two call sites) and try's (always open); the charts' axis maxima (their steps differ);
the form drawers (33 drawers, two of them forms, whose footers differ); the 33 dialogs whose footer differs (17 change
it with a step, the rest carry a third button, a link or a body that is not one element); the fields whose one-element
form would pass 240 columns; and 94 fields that moved in the first round with a layout no formatter writes, back in
their `Field` (§16.3).

### 16.3 The review's round

The review of R3 found no change in behaviour and four problems; this round answers each.

1. **The target.** Missed, as §16.2 says: 1.8 % against at least 10 %. The round shared what the first one left where a
   kit makes each call site shorter and clearer and the code shorter in all: the charts' frame (`lib/chart.tsx`, four
   copies; the fifth, ops' `MonthlyColumns`, would need the kit in `@owletly/ui`, which is the next point's problem).
   Connect's and pilot's queue cards (two identical copies of 25 lines) were tried and put back: the shared card made
   both call sites shorter and the console 9 lines longer. The rest of §16.2's list was surveyed and left, with the
   reason given there. What jscpd still finds in the two apps outside their tests is 117 clones of 1,210 duplicated
   lines (about 1 % of their 108,362 code lines), so no amount of sharing reaches 10 %; the lines left are each screen's
   own. The other levers would change what the founder's rule protects: collapsing JSX text children onto one line saves
   about 2,900 lines and shares nothing (layout only, which R3 does not do: point 4), and rewriting screens
   as data (columns, forms from schemas) changes their markup. Whether the 25–35 % goal applies to the web apps is the
   founder's to decide (§16.2).
2. **The UI kit's budget.** `packages/ui` is 6,315 code lines against its budget of 6,255 (+60, +1.0 %), inside the 2 %
   margin, and no budget was raised. The kits that both apps use (`FormDialog`, the field kit, `SectionCard`,
   `RequiredMark`, `FieldsetError`: about 140 lines) have to live in the shared package: a copy in each app is the
   duplication R3 removes, and they take about 2,000 lines out of the apps. This round took 23 lines out of the UI kit
   itself (`FormDialog` lost `footerStart` and `submitIconEnd`, which no dialog used; the two-step forms share their code
   box, `CodeInput`); jscpd finds one clone of five lines in the whole kit outside its tests, so sharing inside it has no
   more to give. What could take
   the rest is deleting the kit's public exports that nothing in the repository uses (`Divider`, `VisuallyHidden`,
   `CardFooter`, `OWL_STATES`, `resolveProduct`: about 25 lines), which changes its `api-surface.txt` and is left for R4
   to decide. R4 keeps the kit's budget at 6,255 and lowers the console's and ops'.
3. **The 240-column ceiling.** Five of the lines the first round wrote were new lines over 240 columns: three
   `SectionCard`s with their children on their opening line (checkout's "Day by day" and "By channel", shield's "Where
   the probability came from"), whose children now sit on their own line, and two imports (closer's broadcast detail,
   ops' system page), now one name per line as the repository writes a long import. The other lines the review counted
   were over 240 columns before R3 and are two columns shorter now (their element lost a level of nesting). Counted over
   the hand-written TypeScript of `apps` and `packages`: 319 lines over 240 columns before R3, 318 after. `budget.sh
   width` (§10.5, `wide-lines 240 318` in `budget.txt`) now fails when the count grows, in CI too.
4. **The layout of 94 fields.** The first round wrote 94 fields with the field's props on the tag line and the control's
   below it (`<SelectField label=… error=…` then `value=…` one per line), a layout no formatter writes, where the kit's
   one-prop-per-line form was no shorter than the `Field` it replaced. They are back in their `Field` and control, as
   before R3 (a codemod checked each against the file at the batch's start; five by hand). Four ops files are formatted
   by prettier at its defaults (80 columns, double quotes): R3's edits in them are now written that way too (merged onto
   their own text with `git merge-file`), which leaves `RevenuePage.tsx`, `TaxPage.tsx`, `revenue/Holders.tsx` and
   `tax/TaxCollected.tsx` each shorter than before R3.

### 16.4 The second review

The second review found no change in behaviour and no defect; it left three things open, answered here.

1. **The target** is still missed, and sharing cannot reach it. jscpd at a finer grain than its budget's (30 tokens and
   3 lines, a kit for every three-line repeat) finds about 3,400 duplicated lines in the two apps outside their tests
   (TSX 3,218, TypeScript 212; its "javascript" row reads the same TSX files a second time): were every one of them shared
   at no cost, the console and ops would lose about 3 % more, not the 8 % the target still needs. The one shape the
   finders do not see, the mutations' `onSuccess` (a toast, a refresh of the list, a close), was surveyed too: of 282
   `useOwletlyMutation` calls, 58 do only that, in 289 lines, and a helper that wrote each in one line would save about
   230 lines before its own code and imports; the rest each do something of their own. The target is the founder's and
   the orchestrator's to restate (§16.2); R3 stops at 1.8 %.
2. **The UI kit's budget** is still 60 lines over, inside its margin. Its own code has nothing more to share (jscpd at
   30 tokens finds four repeats of four or five lines: the owl's drawing, a schema-form field, the two-step forms), and the
   only lever left, deleting its unused public exports, changes its `api-surface.txt` (§3), so it is R4's decision.
3. **The charts' width after the table view.** Checkout's, pulse's and shield's daily charts observe the element they
   mounted with; after "Show as table" and back the chart is a new element nobody observes, so it keeps the width it
   had and no longer follows the window until the page remounts. It did so before R3 too (only billing's copy observed
   again), so R3 kept it: the fix is `watch: table` at the three call sites of `useChartWidth`, a change in behaviour for
   a bug batch, reported for the logbook.

## 17. Round 2: the test harnesses, the new budgets and the result (R4)

R4 took the tests: the Go integration tests (327 `*_integration_test.go` files, 67,827 code lines before R4) and the
console's test fixtures, then measured round 2 as a whole and lowered the budgets of §10.5 to what it left. No route,
code, JSON key, setting, event, migration, permission or SDK type changed: `TestAPIShape` (the nine files),
`TestAPIShapeAnswers`, `TestSeedData`, the SDK's `api-surface.txt` and `api-requests.txt`, the brain's `api_shape.json`
and the gateway's `apishape.txt` are as they were. The UI kit's `api-surface.txt` lost the nine lines of five exports
nothing used (§17.3), and one console behaviour changed on purpose, the bug of §16.4 point 3 (§17.3). No test was
deleted or skipped and no assertion weakened: 2,441 test functions before, 2,442 after (the kit's own), every `t.Run`
and every `Skip` as it was.

### 17.1 The Go tests

The module harnesses (`newHarness`, `setup`, `newWorld`, `newTestEnv` …) already held each module's database, tenant,
tokens, fakes and wiring since round 1 and R1 (§13): what the tests still repeated was the lines around every call.

| Kit | Where | What it replaces | Sites |
|---|---|---|---|
| `must.NoErr(t, err)`, `must.NoErr(t, err, "step")` | `platform/testkit/must` (imports only `testing`, so the platform's and the integrations' tests can use it too, like `tamper`) | `if err != nil { t.Fatal(err) }` and `if err != nil { t.Fatalf("step: %v", err) }`, in all their forms: `if err := f(); err != nil { … }` becomes `must.NoErr(t, f())`, and `if _, err := f(); err != nil { … }` becomes `_, err := f()` and `must.NoErr(t, err)` | 2,187 calls in 463 files |
| `Env.Expect` (R1) | `platform/testkit/env.go` | `rec := env.Do(t, …)` followed by `testkit.Status(t, rec, want)` | 79 |
| `testkit.Data[T](t, rec)` | `platform/testkit/env.go` | ``testkit.JSON[struct { Data []T `json:"data"` }](t, rec).Data``, the list of a list answer | 77 |
| `Env.MergeSettings` (R1) | `platform/testkit/env.go` | closer's, shield's and pulse's own get, merge and set of their settings layer | 3 |

The call sites moved by a codemod over the type-checked syntax tree (`golang.org/x/tools/go/packages`), not by hand,
and only where the new line does exactly what the old ones did: the error is of the interface type `error` (a nil
pointer of a concrete error type would be a non-nil `error` in `NoErr`), the test value is a `testing.TB` (or a field
holding one, `h.t`), the message is `t.Fatal(err)` itself or a literal `"<step>: %v"` with no other verb (`NoErr`
writes `t.Fatalf("%s: %v", step, err)`, the same text), no comment sits inside the replaced lines, and `NoErr` marks
itself a helper, so the failure is reported at the same line. Where an `if _, err := …` became two statements, the `err`
it declares must not change what a later line of the block reads: a later `err` that meant a variable of an outer
scope keeps the site as it was, and an `err` already declared in the block is assigned only when every later read of
it is a `must.NoErr` right after an assignment of it. `Expect` moved a pair only when its `Status` checked the same
recorder with the same test value; where the recorder was read again it is still assigned, and where it was assigned
again before any read, the assignment went (staticcheck's count is 20 before and after, none of them in a changed
line). `go vet`, `gofmt` and the whole suite (`golock.sh test -p 2 -count=1 ./...`, with the test database) pass.

Kept as they were: every check that says more than "no error" (`t.Fatalf("pay url %q: %v", payURL, err)`, a check of
`rec.Code` with its own message: 284 of them, whose text names the scenario), and the scenario preludes. A survey of
the first lines of every test found no prelude that a helper would make clearer: the most repeated are two lines
(`h := newHarness(t)` and `tid := h.tenant("BD", "BDT")`, 32 tests), and jscpd at 40 tokens and 5 lines finds 2,177
duplicated lines in all the Go tests, mostly such two- to four-line openings of scenarios that then differ. The
modules' fakes of `contracts.Workspace` (twelve) and `contracts.Orders` (nine) were measured too: each answers what its
own tests need (one country, a map of countries, a time zone, an error; values or pointers, sorted or not), so a shared
fake would take about as many lines at the call sites as it saves in the fakes.

### 17.2 The console's test fixtures

* `src/test/harness.tsx`: the one harness of the console's page tests (`fakeAuth`, `me`, `fakeApi`, `renderAt`), which
  `modules/connect/test/harness.tsx` and `modules/payments/test/harness.tsx` were two copies of (69 test and fixture
  files import it now). It is connect's copy, whose `me` also answers `branch_ids` (null unless a test narrows the
  session) and whose `fakeApi` also records the `credentials` of a call; the console reads the session's branches with
  `branchScopeOf`, which treats an absent and a null `branch_ids` alike, so no page the payments copy served sees a
  difference.
* `OWNER` (every permission) lives in the harness; 28 test files and connect's page fixtures had their own copy.
* `modules/sales/test/fixtures.ts`: `salesMeta(settings)`, the sales meta three tests wrote out in full (the order
  branch, currency and international order tests).
* The point-of-sale till's offline-queue test renders through the file's own `renderTill`, which it had copied inline.

The rest of what jscpd finds in the console's tests (954 duplicated lines at 35 tokens) is pairs of record fixtures
whose fields differ (a subscription with or without its next invoice, an advance paid by bKash or by Nagad): sharing
them means a base fixture and a list of overrides per test, about as long as the copy.

### 17.3 The two changes the batch was allowed

* **The UI kit's unused exports.** `Divider`, `VisuallyHidden`, `CardFooter`, `OWL_STATES` and `resolveProduct` were
  exported by `@owletly/ui` and imported by no workspace (a repository-wide search over `apps`, `packages`,
  `integrations`, `deploy` and `kb`). They are deleted, a removal of unused surface: `api-surface.txt` lost their nine
  lines (regenerated with `npm run api-surface -w @owletly/ui`, nothing else in it changed). The two tests that read
  them keep their assertions: `brand.test.tsx` lists the owl's states itself and checks `PRODUCTS.play.id`, which is
  what `resolveProduct('play')` returned; the override scan (`overrides.test.ts`) no longer lists `CardFooter` among the
  components that own their display.
* **The charts' width after the table view (the one change in behaviour, §16.4 point 3).** Checkout's and pulse's daily
  charts and shield's refusal trend pass their table switch to `useChartWidth` (`watch: table`), as billing's token
  chart did: after "Show as table" and back, the chart is a new element, and it is observed again, so it follows the
  window instead of keeping the width it had until the page remounted. Regression test:
  `apps/console/src/lib/chartWidth.test.tsx` (each of the three charts follows a resize after the table view; it fails
  on the code before R4).

### 17.4 The numbers

R4 itself (`measure.sh`, before and after the batch):

| Area | Before R4 | After R4 |
|---|---|---|
| Go `services/core` | 223,453 | 223,471 (+18: `testkit/must` and `testkit.Data`) |
| Go `services/core` tests | 141,589 | 137,883 (−3,706, −2.6 %); the 327 integration test files 67,827 → 65,559 (−2,268, −3.3 %) |
| TS `apps/console` tests | 17,463 | 17,353 (−110, with the chart test's 45 lines added) |
| TS `packages/ui` | 6,315 | 6,289 (−26) |

Round 2 (F4, R1, R2, F5, R3, R4) per area, from the tree round 1 left (§11, the merge `800a1c4`) to the tree after R4,
with the K0 baseline of §5:

| Area | K0 | After round 1 | After round 2 | Round 2 | Tests after round 1 | Tests after round 2 |
|---|---|---|---|---|---|---|
| Go `services/core` | 230,643 | 225,862 | 223,471 | −2,391 (−1.1 %) | 141,874 | 137,883 (−3,991) |
| Go `services/telephony-gateway` | 2,861 | 2,859 | 2,859 | 0 | 2,116 | 2,116 |
| TS `apps/console` | 85,231 | 83,242 | 81,672 | −1,570 (−1.9 %) | 17,235 | 17,353 (+118) |
| TS `apps/ops` | 27,035 | 27,117 | 26,690 | −427 (−1.6 %) | 6,884 | 6,914 (+30) |
| TS `packages/sdk` | 12,966 | 4,727 | 4,727 | 0 | 3,230 | 3,230 |
| TS `apps/checkout` | 6,293 | 6,302 | 6,302 | 0 | 2,155 | 2,155 |
| TS `packages/ui` | 6,088 | 6,255 | 6,289 | +34 (+0.5 %) | 2,846 | 2,899 (+53) |
| TS `apps/demo` | 4,466 | 4,502 | 4,502 | 0 | 1,925 | 1,925 |
| TS `apps/site` | 1,569 | 1,568 | 1,568 | 0 | 827 | 827 |
| Python `services/brain` | 12,894 | 12,873 | 12,873 | 0 | 6,258 | 6,258 |

By language, outside the tests: Go 233,504 (K0) → 228,721 (round 1) → 226,330; TypeScript 143,648 → 133,713 →
131,750; Python 12,894 → 12,873 → 12,873. **In total 390,046 code lines outside the tests at K0, 375,307 after round 1
and 370,953 after round 2: −4,354 in round 2 (−1.2 %), −19,093 against K0 (−4.9 %).** The tests: 179,230 at K0,
185,350 after round 1, 181,560 after round 2 (−3,790 in round 2); with them 569,276 → 560,657 → 552,513 (−16,763
against K0, −2.9 %).

What the finders report after round 2, against §11's after K6:

| Finder | After K6 | After round 2 |
|---|---|---|
| `deadcode ./...` (core) | 75 | 122: 94 in `platform/testkit` and its packages (`testmod`, `tamper`, `must`), reached by tests only (R1 moved the shared test helpers there, §13), and the 28 small platform helpers as before |
| `deadcode -test ./...` (core) | 0 | 0 |
| `staticcheck ./...` | 20 (core), 0 (gateway) | 20, 0; U1000 0 |
| knip | 0 exports, 0 types, 12 files, 23 unlisted, 0 dependencies | 0 in every count (files and unlisted since F4, §12) |
| jscpd, TypeScript + TSX | 225 clones, 1,952 lines | 205 clones, 1,711 lines (92 outside the tests) |
| jscpd, Go | 916 clones, 7,824 lines | 491 clones, 3,541 lines (274 outside the tests) |
| jscpd, Python | 6, 65 | 6, 65 |
| ruff, vulture (60 %) | 0, 45 | 0, 45 |
| golangci-lint `dupl`, `gocyclo` | 0 | 0 |

**The budgets** (`scripts/compaction/budget.txt`) are lowered to these figures: `go core` 225,862 → 223,471, `go core
tests` 141,870 → 137,883, `ts apps/console` 83,242 → 81,672, `ts apps/ops` 27,117 → 26,690, `jscpd ts` 225 → 205,
`jscpd go` 916 → 491; the areas that did not move keep theirs (equal to their figures). Six areas are above their
budgets and inside the 2 % margin, and keep their budgets, which only go down: the gateway's tests (2,116 of 2,108), the
console's tests (17,353 of 17,235), ops' tests (6,914 of 6,884), the UI kit (6,289 of 6,255, the shared kits of R3,
§16.3) and its tests (2,899 of 2,846, 1.9 % over: the next test the kit gains has to come with as many lines taken out),
and the brain's tests (6,258 of 6,218).

### 17.5 Against the target

Round 2 took 4,354 code lines out of the code outside the tests and 3,790 out of the tests; with round 1 the code
outside the tests is 4.9 % below K0, against the 25-35 % of §1. Every batch of round 2 reported the same finding from
its side (§14.4, §16.2 to §16.4, §17.1, §17.2): the repetition the finders and the surveys see is shared, and what is
left is each module's, each provider's and each screen's own behaviour, pinned by the snapshots and the suites. A
reduction of the target's size needs a decision that changes what the founder's rule protects (the screens rewritten as
data, a formatter's layout, modules or features removed), or a restated target, which is the founder's and the
orchestrator's to make.

## 18. Round 2's defects (F6)

F6 fixed the open defects round 2 found, money first, each with a regression test that fails on the code before it. No
route, code, JSON key, setting, event, migration, permission or SDK type changed: `TestAPIShape` (the nine files),
`TestAPIShapeAnswers` and `TestSeedData` are as they were. The wire golden files of R2 (§14) were re-recorded where an
adapter's outcome changed, on purpose; every change is an added scenario or an added line, no recorded line changed.

| Defect | The fix | Tests |
|---|---|---|
| **BUG-1565, S3, money.** A courier booking whose answer was lost failed as an outage and left nothing: the next booking was refused by Steadfast (the invoice taken) or, under the next ref, booked the parcel twice | The couriers' `call` marks an outage after the request may have reached the courier (a transport error once sent, `ikit.NotSent` false; a 5xx; a 2xx that cannot be read): `courier.BookingUnknown`; not a refused connection, a 429, Pathao's token grant or RedX's area lookup. Shield records such a booking as a shipment that holds the order's place (booked, no tracking code, courier status `booking_unknown`, needs attention) and settles it with the courier's lookup by merchant ref (`courier.ParcelFinder`: the simulator, Steadfast's `status_by_invoice`) from a settle job and every later booking of the order: the parcel found, or a booking under the same ref when the courier has none. Where the lookup cannot tell (Pathao and RedX have none; Steadfast's gives no tracking code), an operator cancels it after checking the courier's panel, which clears its needs-attention flag. The settling write locks the row (one settlement wins; a loser's other parcel, or the parcel found for a booking cancelled meanwhile, is cancelled at the courier; a settlement whose write fails cancels nothing), a booking under the ref that fails is looked up once more (Steadfast refuses a ref another settlement took), a parcel booked at settlement collects the COD due then, a courier disabled since is never asked, and the settle job is queued only for a courier with a lookup. The order's cancel closes the booking by the same lookup (no parcel: the shipment cancelled; a parcel: cancelled at the courier, then here) or leaves it in the attention queue with a note (`shield.md` §3) | shield `TestBookingWhoseAnswerWasLostIsSettledByTheCourier`, `TestBookingWhoseOutcomeIsUnknownIsSettledByAnOperator`, `TestBookingTheCourierFindsWithoutItsTrackingCodeIsLeftToAnOperator`, `TestSettledBookingCollectsTheCODOfItsParcel`, `TestOverlappingSettlementsSettleTheBookingOnce` (found, booked now, a taken ref refused), `TestSettlementRefusedAfterAnotherBookedTheRefAnswersThatParcel`, `TestSettlementWhoseWriteFailsKeepsTheParcelItFound`, `TestBookingCancelledWhileItIsSettledStaysCancelled`, `TestCancelledOrderClosesItsUnknownBooking`, `TestUnknownBookingWithADisabledCourierIsLeftToAnOperator`; courier `TestBookingUnknownOnlyWhenTheRequestMayHaveReachedTheCourier`; golden `courier-steadfast` ("FindParcel …"), `courier-pathao` (the booking's 502 and the token grant's), the added line "reached the courier: a booking's outcome is unknown" under every booking outage |
| **BUG-1567, S3, money.** Stripe and SSLCommerz took a 2xx cut off part way as a whole answer: a Stripe refund cut off after `succeeded` was made, an SSLCommerz refund cut off after `failed` refused | `resp.Unreadable()` on their 2xx paths: Stripe's is a retryable outage (its idempotency key answers the retry); SSLCommerz's refund a pending `provider_outcome_unknown`, which payments hands to the merchant as it does bKash's, and its reads an outage | payments `TestSSLCommerzRefundWhoseAnswerCannotBeReadIsNeverSentAgain`; golden `payment-stripe`, `payment-sslcommerz` |
| **BUG-1566.** messaging's `do` dropped the read error: an SMS whose 2xx answer was cut off was a temporary failure, sent again on the next route | `do` answers a 2xx it cannot read as `answerLost`; every SMS route answers it as accepted with `messaging.NoteAnswerLost` (notify records it `sent`, the note its status reason), a chat post as posted | notify `TestSMSWhoseAnswerWasLostIsSentOnce`; golden `messaging-*` |
| **BUG-1554.** The signed-token parsers took non-canonical base64 (a padding bit set) as the same token | `base64.RawURLEncoding.Strict()` in billing, payments (return token, Stripe link state), pilot, notify (unsubscribe), shield (advance token) and the payment simulator; shield's advance signature is compared as the lower-case hex it is written in (an upper-case or `sha256=` spelling was an alias too) | `tamper.Alias` and `tamper.Aliases` (their own test in `TestSymbolAlwaysChangesTheDecodedBytes`) in each parser's test, and shield `TestAdvanceTokenHasOneSpelling` |
| **BUG-1557.** Books' quiet provision wrote no audit row for a pass that only opened a new fiscal year's periods | `addPeriods` counts what it inserted; the quiet pass audits whenever it wrote | books `TestQuietProvisionAuditsWhatItWrote` |
| **BUG-1556.** Three console comments said "exported for the tests" of symbols F4 made file-local | dropped, with `recoveryMessage`'s, whose export serves the sign-up, reset and verify pages as well as `ForgotPage.test.tsx`, so "for the tests" was only part of why (the comment restated the export) | comments only |

BUG-1575 (the UI kit's tests at 2,899 of a budget of 2,846, inside the 2 % margin) needed no action: F6 changed no test
of the kit.

scc's code lines (§4), before and after F6: `go core` 223,471 → 223,724 (+253: the lookup, the record of a booking whose
outcome is unknown, the lost answers' handling), `go core tests` 137,883 → 138,271 (+388); every TypeScript and Python
area as it was.
