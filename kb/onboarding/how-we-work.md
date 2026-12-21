# Onboarding — How we work

> Status: **Living** · Owner: Architecture · Created 2026-12-18 · Last reviewed 2026-12-19 · Checked against the
> repository on 2026-12-18 (branch `feat/alpha`, `.github/`, `Makefile`, `package.json`, `.env.example`, `git log`,
> the pull requests and their CI runs) · Start page: [onboarding](README.md) · Companions: [first tasks](first-tasks.md),
> [cheat sheet](cheat-sheet.md)
> Goal: the habits and commands you need to change Owletly safely. Every section links to the detailed document; when
> this page and that document disagree, the detailed document wins and this page is fixed.

Contents (day one: §2 to §5; first week: the rest): 1 The rules · 2 Branches and pull requests · 3 Commits · 4 CI,
and the same gate on your machine · 5 What "done" means: the pull-request checklist · 6 Code style · 7 Security and
privacy · 8 The founders' standing decisions · 9 Writing in the KB · 10 Who owns what

---

## 1. The rules

The standing rules (tenancy, one schema per module, no cross-module imports, the outbox, migrations, money, secrets,
dependencies and the founders' decisions) are one table, in the [start page](README.md) §5; where each shows in the
code is the [codebase tour](codebase-tour.md) §8. The binding source is the
[architecture contract](../architecture/00-architecture-contract.md), which changes only through an ADR. Reviewers
check all of them.

Two quick self-checks before you push Go code:

```bash
cd services/core
# no module imports another module (only internal/modules/all may); prints nothing when clean
grep -rn '"github.com/patihash/owletly/core/internal/modules/' internal --include=*.go | grep -v '_test.go' | grep -v '^internal/modules/all/'
# no applied migration was edited (needs `make up` and a migrated dev database)
go run ./cmd/owletly migrate verify
```

## 2. Branches and pull requests

* **`master` is the default branch.** Work happens on topic branches named `<type>/<kebab-topic>`, with the prefixes
  already in use: `feat/` for product changes, bug fixes included (`feat/owletly-connect`, `feat/alpha`), and `chore/`
  for maintenance such as a rename (`chore/rename-sola-to-owletly`). For a bug: `feat/bug-NNNN-short-topic`.
* **Branch from the newest integration branch.** On 2026-12-18 that is `feat/alpha`: PR #5 (`feat/alpha`) is stacked
  on #4 (`feat/owletly-connect`), which is stacked on #3 (`chore/rename-sola-to-owletly`, base `master`). Until they
  merge, `master` lags behind. Check before you branch:

  ```bash
  git fetch origin
  gh pr list --state open                      # what is open, and on which base
  git switch -c feat/bug-NNNN-short-topic origin/feat/alpha
  ```

* **CI runs on every push** to `master`, `main` and `feat/**`, and on every pull request. A `chore/` branch gets CI
  only once its pull request is open, so open a draft early.
* **Stacked pull requests** set their base to the branch below and say so on the first line ("Stacked on #4 … Merge #3,
  then #4, then this."). They are merged in order; the merges so far are titled `Merge PR #N: <title>`.
* **The description.** The repository has no pull-request template and no `CODEOWNERS` file yet (`.github/` holds
  `dependabot.yml`, `scripts/` and `workflows/`), so use these four sections. The existing pull requests (#3 to #5)
  have `## Summary` and `## Test plan`; `## Why` and `## Reviewer notes` are what reviewers ask for:
  * `## Summary`: what changed, grouped by area;
  * `## Why`: the bug, decision or request behind it;
  * `## Reviewer notes`: deliberate choices, known gaps, what looks odd but is intended;
  * `## Test plan`: checkboxes naming the exact commands and their results; an unticked box is honest.

  Then paste the checklist of §5. A worked example is in [first tasks](first-tasks.md) §2, step 10.
* **Review.** Your lead names the reviewer of your first pull request ([start page](README.md) §1). Answer each
  comment with a new commit, not a force-push.
* **One pull request, one purpose.** Do not mix a fix with an unrelated refactor or a mass rename (BUG-0651 shows how a
  sweep is planned separately).

## 3. Commits

Read the last few messages with `git log` for the voice. The form:

```text
<area>: <what changed, lower case, no full stop> (BUG-NNNN when it fixes one)

<Why it was needed and what changed, in plain sentences wrapped at about
72 characters. Name the BUG-, D- and ADR- ids it touches.>

Verified: <the exact commands you ran and their result>.
```

* **Area** is a module (`billing:`), an app or path (`deploy/web:`), `kb:`, `demo:`, `pricing:`, or a version for a
  release round (`v0.7.1: …`).
* **End with a `Verified:` line**: the commands, with counts where they help (`go test ./...` and its package count,
  `make e2e` and its scenario count, brain pytest and ruff, root typecheck and lint). The release commits show the form
  (`git log -1 941f731`, `git log -1 43ef7e8`); not every older commit has one, but yours should.
* Commits written with an AI assistant end with a `Co-Authored-By:` trailer naming it, as the history shows.
* **One logical change per commit.** The large release commits in the history come from orchestrated rounds; do not
  copy their size.
* Run `git status` before `git add`. Never commit `.env`, binaries (`services/core/tmp/`, `services/core/bin/`), logs or
  `.playwright-mcp/`; [`.gitignore`](../../.gitignore) covers them, but check. Do not rewrite history that others have
  pulled.

## 4. CI, and the same gate on your machine

[`ci.yml`](../../.github/workflows/ci.yml) runs four jobs on every pull request ([deploy runbook §8](../runbooks/deploy.md)):

| Job | What it runs | It fails when |
|---|---|---|
| Go (core) | `docker compose up -d --wait`, `gofmt -l .`, `go vet ./...`, `go test -p 2 -timeout 30m ./...` with Postgres, Redis and NATS, `govulncheck` | a file is not gofmt-clean, vet complains, a unit or integration test fails, a known vulnerability is reachable |
| Python (brain) | `make test PY=python` in `services/brain`: `ruff check`, `ruff format --check`, `pytest` (Python 3.12) | lint, format or a test fails |
| TypeScript | `npm ci`, `npm run typecheck`, `npm run lint`, `npx eslint --max-warnings=0 deploy`, the official app scaffold tests, `npm test`, `npm run build`, and the alpha console build without Meta's origins | a type error, any ESLint warning, a failing vitest test, a broken build |
| Deploy configs | `deploy/prod/tests/run.sh`, `deploy/web/validate.sh`, actionlint, every GitHub Action pinned by commit SHA | a deploy script or config is wrong, a workflow does not lint, an action is pinned by tag |

On 2026-12-18 the Go job took about 10 minutes and the TypeScript job 4 to 5 on GitHub's runner (`gh run view`). The last runs on
`feat/alpha` that day were red (govulncheck, `npm test`). Before you read a red check as yours, look at the base
branch's latest run, `gh run list --branch feat/alpha --limit 3`, and ask your lead which failures are known.

`release.yml` (tag `v*`) runs CI, then builds and signs the four images; `deploy-alpha.yml` is a manual deploy. You do
not touch either for a normal change.

**The day-one gate**, for every small change: the narrow checks for what you touched, then let CI run the rest. The
copy-paste version is the [cheat sheet](cheat-sheet.md) §5.

```bash
cd services/core
gofmt -l ./internal/modules/<id>                 # prints nothing (`make fmt` rewrites)
go vet ./internal/modules/<id>/...
go test -p 2 ./internal/modules/<id>/...         # with OWLETLY_TEST_DATABASE_URL set, or the database tests skip
go test ./internal/modules/all/ -run 'TestKB|TestGFM|TestReadme|TestModuleIndex|TestModuleDocs'   # if you touched kb/
cd ../.. && npm run typecheck && npm run lint && npm test -w @owletly/console   # if you touched apps/ or packages/
git diff --check                                 # before every commit: no whitespace errors
```

**The full gate**, when a change crosses modules or touches the platform, `deploy/` or the brain:

```bash
make test                                        # every Go package, unit and integration, as CI runs it (needs `make up`)
make brain-test                                  # if you touched services/brain: ruff check, ruff format --check, pytest
npm test && npm run build                        # every web workspace
make prod-test && make prod-validate-web         # if you touched deploy/ (needs docker)
```

**Not in CI:** the end-to-end suite runs against a running stack. Run it when your change crosses modules
(an order, a payment, an event another module consumes): `make e2e`, or one scenario with
`make e2e E2E_RUN=TestQuoteToCash` ([e2e runbook](../runbooks/e2e.md)).

## 5. What "done" means: the pull-request checklist

This is the one checklist. Copy it into your pull request's description and tick it honestly. It contains the KB
index's review checklist ([kb/README.md §5](../README.md)).

```markdown
- [ ] Tests: domain logic has unit tests; database code has a `testkit` integration test, including "another tenant sees nothing"; frontend logic has vitest tests
- [ ] A fixed bug has a regression test that fails without the fix and names `BUG-NNNN`
- [ ] The day-one gate is green locally for every language touched, and CI is green (or its known failures are named)
- [ ] Bugs found while working are logged in `logbook/bugs.md` (or reported, during an open fix round)
- [ ] Contract clause changed or significant decision made → ADR + decision-log row present
- [ ] KB updated (module doc / data model / event catalog / runbook / `.env.example`) in this PR
- [ ] `changelog.md` updated under `[Unreleased]`
- [ ] No secrets, real customer data or production identifiers in code, tests, fixtures or docs
```

What each line asks for:

* **Tests.** Unit tests for state machines, pricing, scoring and parsers; integration tests with `testkit` for
  anything that touches the database ([services/core/README.md §6](../../services/core/README.md)).
* **Bug log.** Take the "Next free number" at the end of the index (§4 of the log), fill every field of the §7
  template (the root cause one level below the symptom) and add the index row. For an existing entry, set its status
  in the entry and in the index row, and add a dated `* **Note (YYYY-MM-DD):**` line naming the fix and the test.
  Entries are append-only; never delete one ([kb/README.md §4.3](../README.md)).
* **Decisions.** A choice someone could reasonably have made differently gets a row in the
  [decision log](../decisions/decision-log.md): `D-NNN · date · decision · rationale · link · owner`, the next number
  after the last row, append-only (a reversal is a new row that says "supersedes D-NNN"). A significant choice, or
  any change to the contract, gets an MADR ADR from [`adr/0000-template.md`](../adr/0000-template.md) (next free
  number in [kb/README.md §3](../README.md), `status: "proposed"` in the pull request, `accepted` on merge, immutable
  afterwards) plus its decision-log row ([kb/README.md §4.1, §4.2](../README.md)).
* **Who writes the two logs.** You edit `logbook/bugs.md` and `decisions/decision-log.md` in your own pull request.
  The one exception: while an orchestrated fix round is open, its orchestrator is the only writer of those two files
  (D-1536), so you report your entries to it (the bug's fields, or the decision row) and it appends them. Ask your
  lead whether a round is open; one was open on `feat/alpha` on 2026-12-18.
* **Docs.** In the same pull request: the module doc for changed behaviour, the data model for a new table, the
  event catalog for a new event, the module doc's settings section for a new setting, flag or action, a runbook for a
  changed operation, `.env.example` for a new environment variable ([kb/README.md §5](../README.md) has the table).
* **Changelog.** One line under `## [Unreleased]` in [`changelog.md`](../changelog.md), in the right group (`Added`,
  `Changed`, `Fixed`, `Security` …), the area in parentheses, with a link to the bug, decision or ADR
  ([kb/README.md §4.5](../README.md)).
* **Clean data.** Placeholder people use reserved domains (`*.test`, `*.example`, `example.com`), like the seed's
  `owner@dhakathreads.test`. Tests count too; guards fail on an address at a domain someone may own in the console
  (`apps/console/src/reservedDomains.test.ts`), ops (`apps/ops/src/test/reservedDomains.test.ts`), the shared packages
  (`packages/ui/src/reservedDomains.test.ts`, ui and sdk) and owletly-core
  (`services/core/internal/modules/all/reserved_domains_test.go`, which also refuses test hosts under `shop.com`).

For Go code, also read the "Checklist before you push" in
[`services/core/README.md`](../../services/core/README.md#7-checklist-before-you-push).

## 6. Code style

| Language | Formatter and linters | House conventions | Detail |
|---|---|---|---|
| Go (`services/core`) | `gofmt` (tabs), `go vet`, `govulncheck` | Module layout `module.go`, `domain.go`, `store.go`, `service.go`, `http.go`, `events.go`, `migrations/`. Errors are `apperr` values with stable snake_case codes, answered as RFC 9457 problem JSON. Handlers check permissions with `httpx.Require("<module>.<thing>.<verb>")`. Parameterised SQL only. UUIDv7 ids made in Go. Time from the injected `clock.Clock`. Logs with `log/slog`. | [services/core/README.md](../../services/core/README.md), [contract §4, §10, §13](../architecture/00-architecture-contract.md) |
| Python (`services/brain`) | `ruff check` and `ruff format` (line length 110, Python 3.12, rule sets E, F, W, I, UP, B, SIM, RUF, C4, PIE) | Type hints everywhere; pytest; the rule-based fallback must work offline with no API key. | [`pyproject.toml`](../../services/brain/pyproject.toml), [services/brain/README.md](../../services/brain/README.md), [ai.md](../architecture/ai.md) |
| TypeScript and React (`apps/*`, `packages/*`) | `tsc --noEmit` (strict, `noUncheckedIndexedAccess`, `noUnusedLocals`, `verbatimModuleSyntax`), ESLint with zero warnings (typescript-eslint, react-hooks, inline `type` imports, unused names start with `_`), vitest | React 19, Vite, Tailwind CSS v4, TanStack Query. Apps call owletly-core through the typed client `@owletly/sdk` and build screens from `@owletly/ui`. Motion stays off under reduced motion. | [`tsconfig.base.json`](../../tsconfig.base.json), [`eslint.config.js`](../../eslint.config.js), [ADR-0016](../adr/0016-frontend-react-vite-three-apps.md), [motion](../brand/motion.md) |
| SQL migrations | two-space indent | snake_case, plural table names, `text` plus `CHECK` instead of `ENUM`, units in names (`_minor`, `_ms`, `_days`), `COMMENT ON` for anything not obvious, tenant-leading indexes. | [data-model.md §3](../architecture/data-model.md) (C1 to C20) |
| Markdown (`kb/`) | the KB checks in §9 | §9 | [kb/README.md §4.7](../README.md) |

All files: UTF-8, LF line endings, a final newline, no trailing spaces outside Markdown
([`.editorconfig`](../../.editorconfig)). API JSON is `snake_case`; lists paginate with `?limit=` and `?cursor=`
([ADR-0015](../adr/0015-rest-json-api-conventions.md)).

## 7. Security and privacy

* **The tenant comes from the credential**, never from the URL or the body ([contract §10](../architecture/00-architecture-contract.md)).
* **Verify, then parse.** Provider webhooks are signature-checked (HMAC-SHA256, constant-time compare) before parsing;
  public links are signed and expire ([security.md §4](../architecture/security.md)).
* **Phones** are normalised to E.164 by `contracts.NormalizePhone`. Cross-tenant data is keyed by `phone_hmac` (HMAC
  with `OWLETLY_PII_PEPPER`), never a plain hash ([ADR-0010](../adr/0010-phone-pseudonymisation-hmac.md), [security.md §5](../architecture/security.md)).
* **Third-party tokens and secrets are sealed** by `internal/platform/vault` and never returned to a client, logged or
  put in an event ([contract §8](../architecture/00-architecture-contract.md)).
* **Card details never reach Owletly**: hosted provider pages only.
* **Customer text and an LLM:** only when the workspace allows it; names, phones and addresses are masked first
  (D-058, [security.md §8.3](../architecture/security.md)).
* **Logs are redacted:** phones show the last four digits; full addresses, message bodies, credentials, JWTs and link
  tokens are never logged ([security.md §6.4](../architecture/security.md)).
* **Secret scanning** (gitleaks on every pull request) is required by [security.md §11](../architecture/security.md)
  but `ci.yml` does not run it yet: read your staged diff (`git diff --cached`) before every commit.
* **Tax and legal:** nothing in the repository is tax or legal advice. Rates are configuration marked
  `verified_by_adviser: false`; never present them as verified ([legal research](../legal/README.md)).
* **Found a security hole?** Log it as a bug; cross-tenant exposure or a control that does not work is **S1**: drop
  other work ([bug log §1](../logbook/bugs.md)). If it reached production, open an incident
  ([incident response](../runbooks/incident-response.md)).

## 8. The founders' standing decisions

D-587 (Owletly never holds buyer money), D-746 (no platform-sourced data for AI training), D-1120 (Nagad only for
Owletly's own subscriptions) and D-1081 (how the name is written) bind every design, screen and line of copy. They are
rows of the rules table in the [start page](README.md) §5, with their sources; search the
[decision log](../decisions/decision-log.md) for the id to read the full row. Also binding: the alpha runs on the
production system in simulator mode and graduates to live later
([ADR-0026](../adr/0026-alpha-on-production-and-sovereign-stack.md)).

## 9. Writing in the KB

The KB is code: it lives in the monorepo, changes in the same pull request and is served read-only in the ops console
([ADR-0020](../adr/0020-knowledge-base-as-code.md)). The conventions are in [kb/README.md §4](../README.md); in short:

* **Start every page** with the title and a status line:
  `> Status: **Living** · Owner: <team> · Created YYYY-MM-DD · …`. Status is **Binding** (changes need an ADR),
  **Living** (kept current by its owner) or **Historical** (kept for reference). ADRs use the MADR front matter instead.
* **Voice:** plain English, short sentences, British spelling (behaviour, colour, catalogue, organise). Write for the
  reader who arrives during an incident: exact commands, exact names, no "TBD" without an owner.
* **Identifiers:** `ADR-NNNN`, `D-NNN`, `BUG-NNNN`, `INC-NNNN`, section references `file.md §N`. Dates are ISO
  (`2026-12-18`) and Asia/Dhaka calendar days. Money in prose is `৳1,234.50`, with minor units where precision matters.
* **Links are relative**, so they work on GitHub, in an IDE and in the ops console.
* **Tables must render on GitHub:** every row has the header's cell count, a pipe inside code is escaped as `\|`, and a
  blank line follows the table.
* **Diagrams** are Mermaid `flowchart`, `sequenceDiagram` or `stateDiagram-v2` only, labels on one line, no `;` or `#`
  inside a block (D-060).
* **Append-only records** are never rewritten: the decision log, the bug log, past changelog entries and accepted
  ADR bodies. They keep the names they were written with (for example "Sola").
* **Generated files:** edit the source. `owletly PRD v2.docx` is generated from [`product/prd-v2.md`](../product/prd-v2.md).
* **A new KB file** gets a row in the map in [kb/README.md §2](../README.md) in the same pull request.
* **No secrets, real customer data or production identifiers**: the KB ships inside container images.

The table, ADR-citation and module-index checks are tests; run them after editing the KB:

```bash
cd services/core && go test ./internal/modules/all/ -run 'TestKB|TestGFM|TestReadme|TestModuleIndex|TestModuleDocs'
cd ../.. && npm test -w @owletly/ui -- kb-diagrams      # every Mermaid block parses (D-060)
```

Links and event names are still checked by hand ([kb/README.md §7](../README.md)): click every link you added.

## 10. Who owns what

* **Owners and where to ask:** [start page](README.md) §1 (your contacts), §8 and §9, and the full table in
  [kb/README.md §6](../README.md). The contract belongs to Platform and changes only through an ADR; a module's
  directory and document belong to its team; a port file in `internal/contracts/` belongs to the module that provides
  it (methods may be added, never renamed, contract §7).
* **AI agents in an orchestrated round** own disjoint files and report bugs and decisions to the orchestrator, which
  writes the bug log and the decision log (D-1536), so two agents never edit those files at once. People follow the
  same rule while a round is open (§5).
* **Not sure why something is the way it is?** Ask the history first:
  `git log --format='%h %an %ad %s' --date=short -- <path>`.
