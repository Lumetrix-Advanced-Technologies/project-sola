# edu — owlEDU · the Owletly merchant academy

> Module id `edu` · product **owlEDU** (`edu`, colour `#1D85C4`) · tier `suite` · version 0.1.0 · depends on `identity`
> Decisions: D-661 (rebrand), D-662 (product map), D-663 (owlEDU is a merchant academy), D-664 (rename depth) · ADR-0023 (to be written)
> Code: `services/core/internal/modules/edu` · port `internal/contracts/academy.go` · ops routes `internal/modules/ops/edu.go` · SDK `packages/sdk/src/modules/edu.ts`

## 1. Purpose

owlEDU teaches business owners and their teams to run their shop on Owletly: short guided lessons (3-7 minutes) in
**Bangla and English**, product-specific **contextual tips** on the screens where people work (the inbox, orders,
products, live sessions, payments, books), short **quizzes graded on the server**, and **progress per person** with
learning streaks.

The content is **global**: the Owletly team writes it once for every workspace from the ops console. Every member of a
workspace (any role, viewers included) can learn; each person's progress is their own and stays inside the workspace.

## 2. Manifest summary

| Field | Value |
|---|---|
| Permissions | `edu.read`: open the academy, take lessons and quizzes, keep your own progress (ends in `.read`, so **every role** holds it). `edu.manage`: authoring by the Owletly team; it is checked nowhere inside a workspace (owners and admins who hold it by role grants gain nothing); authoring needs a platform administrator with the ops permission `ops.edu.manage` on `/ops/v1/edu` |
| Settings | `default_language` (`bn` \| `en`, default `bn`), `show_tips` (default true), `quiz_pass_percent` (50-100, default 60), `auto_install_starter` (global, default true) |
| Flags | `edu.tips` (contextual tips, default on), `edu.quizzes` (quizzes shown and graded, default on) |
| Actions | `edu.reseed_starter_content` {overwrite?} (global): install / refresh the built-in starter academy · `edu.reset_user_progress` {user_id} (tenant, **dangerous**): delete one member's learning history in the workspace |
| Publishes | `edu.lesson.completed`, `edu.course.completed` |
| Consumes | none |
| Metrics | `edu_lessons_completed_total`, `edu_courses_completed_total`, `edu_quiz_attempts_total{result}`, `edu_tips_served_total` |

`edu` is in every default billing plan (`billing` settings, `coreModules`), so a plan change never switches the academy
off; an operator can still disable it per workspace.

## 3. Domain model

- **Course**: slug, product (`owletly | erp | keeper | live | edu | xr | payments`), difficulty
  (`beginner | intermediate | advanced`), title and summary in `en` and `bn`, position, status (`draft | published`),
  source (`starter | authored`).
- **Lesson**: belongs to one course; slug (unique across lessons), position, product tag (defaults to the course's),
  `contexts[]` (screen ids where it is a tip), difficulty, title / summary / **markdown body** in both languages,
  estimated minutes (1-120), optional **quiz** (up to 10 multiple-choice questions, 2-6 options each, the answer key
  and bilingual explanations stored with the question), status, source.
- A lesson is visible to workspaces only when **both** it and its course are published.
- **Progress** (per tenant, user, lesson): `started` → `completed`, quiz attempts, best score, passed.
  A passed quiz (score ≥ `quiz_pass_percent`) completes the lesson. Completing is idempotent.
- **Course completion**: recorded once per user and course when every published lesson is completed
  (`edu.course_completions`); lessons added later make the course "in progress" again but the completion stays.
- **Streak**: learning days (opening, a quiz attempt or completing a lesson) in the workspace's time zone
  (`contracts.Workspace` profile, Asia/Dhaka fallback); the current streak counts while the last day is today or
  yesterday.
- **Tips**: up to 3 lessons the member has not started, completed or dismissed, for a product and a screen context:
  lessons tagged with the context first, then beginner before advanced, then course and lesson order. A context with
  no match falls back to the product's lessons.

## 4. Data and the global-content access pattern

Schema `edu` (migrations `0001_schema.sql`, `0002_academy.sql`).

| Table | Tenant? | Access |
|---|---|---|
| `edu.courses`, `edu.lessons` | **global** (no `tenant_id`) | RLS **enabled and forced**. Policy `read_published` (SELECT only): published rows (a lesson only while its course is published). Policy `platform_all` (every command): only with `app.bypass_rls = 'on'` |
| `edu.content_state` | global | `platform_all` only: installed starter version |
| `edu.progress`, `edu.quiz_attempts`, `edu.course_completions`, `edu.activity_days`, `edu.tip_dismissals` | tenant | `platform.enable_tenant_rls` (forced `tenant_isolation`) |

Why this is safe, like shield's network tables (§4 of `shield.md`) but readable:

- Workspace requests run in `db.InTenantTx` / `InTenantReadTx`: the policies let them **read published content only**
  and **never write** it (an INSERT fails with a row-level-security violation; UPDATE / DELETE match zero rows),
  even though the migration runner grants `owletly_app` DML on the schema. Tested in
  `TestContentRLSAndDrafts`.
- Content is written only inside `db.InPlatformTx` (`app.bypass_rls = on`), which edu uses in exactly two places: the
  `contracts.Academy` port (called by ops for platform administrators) and the starter installer (action, seed, worker
  start). Every write is audited in the same transaction (`platform.audit_log`, tenant NULL, actions
  `edu.course.*`, `edu.lesson.*`, `edu.starter.installed`).
- Tenant progress references `edu.lessons` with a foreign key (`ON DELETE CASCADE`); foreign-key checks bypass RLS, so
  a workspace can record progress on a published lesson it can see. Deleting a lesson or course that has progress is
  refused (`409 has_progress`): unpublish it instead.
- Quiz answer keys are stored with the lesson (`quiz` jsonb) and are stripped before any workspace response
  (`publicQuiz`); grading happens on the server (`gradeQuiz`). Tested in `TestPublicQuizHidesAnswers` and
  `TestLearnerFlow`.

## 5. API

### 5.1 Workspace (`/v1/edu`, every endpoint needs `edu.read`)

| Method | Path | Notes |
|---|---|---|
| GET | `/courses` | `{data: Course[], settings}`: published courses with lessons, with the member's progress |
| GET | `/courses/{ref}` | course + `lesson_list` (no bodies); `ref` = id or slug |
| GET | `/lessons/{ref}` | lesson with `body_en`, `body_bn`, `quiz` (no answers; empty while `edu.quizzes` is off), `progress`, prev / next |
| POST | `/lessons/{ref}/start` | idempotent; counts today for the streak |
| POST | `/lessons/{ref}/complete` | idempotent (`already_completed`); may complete the course |
| POST | `/lessons/{ref}/quiz` | `{answers: {question_id: option_id}}` (every question) → score, per-question correct option and explanation; a pass completes the lesson. 403 `quizzes_disabled`, 422 `no_quiz` |
| POST | `/lessons/{ref}/dismiss` | hide a lesson from tips (204) |
| GET | `/progress` | the member's summary: totals, minutes, quizzes passed, streak, per-course progress, recent, next lesson, settings |
| GET | `/tips?product=&context=&limit=` | 1-3 unread lessons; `{enabled: false, data: []}` when `show_tips` is off or flag `edu.tips` is off |

Progress endpoints need a person: API keys get `403 user_required`.

### 5.2 Authoring (`/ops/v1/edu`, ops control plane)

Mounted by the ops module (platform administrators only); `ops.edu.read` for reads (read-only operators have it),
`ops.edu.manage` for writes. ops calls `contracts.Academy`; 503 `edu_unavailable` without the edu module.

| Method | Path | Notes |
|---|---|---|
| GET | `/courses` | every course, drafts included, with lesson counts |
| POST | `/courses` | create (draft unless `status: published`); 409 `slug_taken` |
| PUT | `/courses/order` | `{course_ids}`: every course exactly once |
| GET | `/courses/{cid}` | `{course, lessons}` with bodies and answer keys |
| PATCH | `/courses/{cid}` | partial update; `status` publishes / unpublishes |
| DELETE | `/courses/{cid}` | 409 `has_progress` |
| POST | `/courses/{cid}/lessons` | create a lesson at the end of the course |
| PUT | `/courses/{cid}/lessons/order` | `{lesson_ids}` |
| GET / PATCH / DELETE | `/lessons/{lid}` | one lesson |
| GET | `/stats` | platform-wide counts (courses, lessons, learners, workspaces, completions, quiz attempts, per lesson); no tenant or user ids |
| POST | `/starter` | `{overwrite}`: install / refresh the starter academy |

**Why ops routes and not `/v1/edu` routes behind `RequirePlatformAdmin`:** `/v1/{module}` routes require a workspace
for non-platform-tier modules (`ModuleGuard` answers `403 tenant_required` to tenant-less platform administrators),
and authoring global content is a platform action, not a workspace one. The contract (§4 rule 1, §11) puts operator
tooling in the ops control plane and cross-module calls behind `internal/contracts`; this matches the existing
`ops → contracts.Billing.Revenue` pattern. Like `Billing.Revenue`, the `Academy` port's methods take no `tenantID`
and the caller (ops) authorises.

## 6. Ports and integrations

- Provides `contracts.Academy` (authoring, for ops).
- Uses `contracts.Workspace` (identity) for the time zone (streaks) and the demo owners (seed); falls back to the
  tenancy record and Asia/Dhaka.
- No external integrations.

## 7. Events

| Type | Subject | Payload | When |
|---|---|---|---|
| `edu.lesson.completed` | lesson id | `{user_id, lesson_id, lesson_slug, course_id, course_slug, product, minutes, quiz_passed, completed_at}` | once per user and lesson, in the completing transaction (complete or a passed quiz) |
| `edu.course.completed` | course id | `{user_id, course_id, course_slug, product, lessons, completed_at}` | once per user and course, when every published lesson is completed |

Demo progress written by `owletly seed` publishes no events.

## 8. The starter academy

`starter_content.go` (`StarterVersion` 1): 9 courses, 31 lessons, every one in English and Bangla, 13 with a quiz:

1. Getting started with Owletly (owletly): dashboard tour, shop profile (the shop is the seller; the "Powered by
   owletly" footer can be turned off), team roles, first product and order.
2. owlERP Books: VAT and Mushak basics (erp): how a sale is recorded (COD as a courier receivable), VAT status,
   Mushak-6.3 contents and Mushak-6.7 credit notes, month-end checklist.
3. owlERP Stock (erp): products, variants and chat codes; reservations; seasonal and event pricing (Eid, Puja,
   Boishakh, winter); reorder rules before the rush.
4. owlKEEPER, your AI shopkeeper that never sleeps (keeper): channels, autopilot and handoff, the agent speaks for
   your shop, why it never invents a price.
5. COD safety with owlERP Shield (erp): risk scores, Bangla voice confirmation, advance fees under the Digital
   Commerce Operation Guidelines 2021 (as researched in `kb/legal`, not legal advice), courier dispatch and returns.
6. Getting paid: bKash and Nagad (payments): money goes straight to the merchant (no cut), bKash and Nagad setup,
   refunds.
7. owlLIVE (live): preparing a live, comment codes, after the live.
8. owlXR (xr): assets, sharing try-on links.
9. Reading your profit dashboard (erp): net realized profit, ad attribution.

Installation: `edu.reseed_starter_content` (or `POST /ops/v1/edu/starter`), `owletly seed`, and every worker at start
when `auto_install_starter` is on and the installed version is older than `StarterVersion`. Missing rows are created
(published); existing starter rows change only with `overwrite` (text restored, status and order kept); rows created in
ops (`source = authored`) are never touched. Tax and legal lessons describe what the product does and point to an
adviser; thresholds that change with the budget are deliberately not quoted.

## 9. Operations

- Empty academy (health `degraded`, note "the academy is empty"): run `edu.reseed_starter_content`.
- A wrong lesson: fix it in ops (`PATCH /ops/v1/edu/lessons/{id}`), or unpublish it; the change is live immediately.
- A member wants a fresh start: `edu.reset_user_progress {user_id}` in that workspace (dangerous, audited).
- Turn tips off for one workspace: flag `edu.tips` (tenant override) or setting `show_tips`.

## 10. Security and privacy

- Workspaces cannot read drafts or write content (RLS, §4); authoring is platform-admin only and audited.
- Progress is per user per workspace under forced tenant RLS; the same user in two workspaces has two histories.
- Ops statistics are counts only (no tenant or user ids).
- Answer keys never leave the server through `/v1/edu`.

## 11. Testing

- Unit (`domain_test.go`): manifest, starter content validity (≥ 6 courses, ≥ 24 lessons, both languages, no old brand
  name), quiz grading and validation, answer stripping, streaks, tip ranking, `user_required`.
- DB integration (`edu_integration_test.go`): idempotent starter install and overwrite, the learner flow (lesson,
  wrong and right quiz, completion events once, course completion, summary, streak across days), tips with start /
  dismiss and both flags and the setting, per-user and per-tenant progress RLS and the reset action, global-content
  RLS and drafts, ops authoring authz (workspace owner refused, read-only operator read-only, platform admin end to
  end, reorder, `has_progress`, audit rows).

## 12. Known limitations and open questions

- No owner / team view of staff learning progress yet (a `GET /v1/edu/team` behind an owner permission is a natural
  next step).
- No rich media in lessons beyond markdown (images would need an asset store).
- The event catalog (`kb/architecture/event-catalog.md`) and the contract's module tier table (§4) still need the edu
  rows (KB owner).
- Lesson UI paths (for example "Payments → Providers") follow the current console navigation and must be checked when
  the console's navigation changes.

## 13. Change history

- 2026-12-03 v0.1.0: module created with the Owletly rebrand (D-661..D-664).
