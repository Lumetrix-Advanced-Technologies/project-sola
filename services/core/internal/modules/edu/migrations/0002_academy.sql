-- owlEDU academy: GLOBAL content (courses → lessons, authored by the Owletly team) and PER-USER progress
-- (per workspace, tenant RLS).
--
-- Access pattern of the global content tables (documented in kb/architecture/modules/edu.md §4):
--   * no tenant_id: one academy for every workspace;
--   * RLS ENABLED and FORCED, so the runtime role owletly_app is always subject to the policies below;
--   * read_published: any transaction may SELECT published rows (a lesson only while its course is published);
--     workspace requests run in InTenantTx and therefore never see drafts;
--   * platform_all: every command (SELECT drafts, INSERT, UPDATE, DELETE) only with app.bypass_rls = 'on', i.e.
--     inside db.InPlatformTx, which edu uses only behind the ops control plane (platform administrators, the
--     contracts.Academy port) and in the starter installer. A workspace transaction cannot write content even
--     though the migration runner grants owletly_app DML on the schema.

CREATE TABLE edu.courses (
  id           uuid PRIMARY KEY,
  slug         text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9][a-z0-9-]{1,79}$'),
  product      text NOT NULL CHECK (product IN ('owletly','erp','keeper','live','edu','xr','payments')),
  difficulty   text NOT NULL DEFAULT 'beginner' CHECK (difficulty IN ('beginner','intermediate','advanced')),
  title_en     text NOT NULL CHECK (length(title_en) BETWEEN 1 AND 160),
  title_bn     text NOT NULL CHECK (length(title_bn) BETWEEN 1 AND 160),
  summary_en   text NOT NULL DEFAULT '' CHECK (length(summary_en) <= 600),
  summary_bn   text NOT NULL DEFAULT '' CHECK (length(summary_bn) <= 600),
  position     int  NOT NULL DEFAULT 0,
  status       text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','published')),
  source       text NOT NULL DEFAULT 'authored' CHECK (source IN ('starter','authored')),
  published_at timestamptz,
  created_at   timestamptz NOT NULL,
  updated_at   timestamptz NOT NULL,
  updated_by   text NOT NULL DEFAULT ''
);
CREATE INDEX courses_order_idx ON edu.courses (position, created_at, id);

CREATE TABLE edu.lessons (
  id           uuid PRIMARY KEY,
  course_id    uuid NOT NULL REFERENCES edu.courses (id) ON DELETE CASCADE,
  slug         text NOT NULL UNIQUE CHECK (slug ~ '^[a-z0-9][a-z0-9-]{1,79}$'),
  position     int  NOT NULL DEFAULT 0,
  product      text NOT NULL CHECK (product IN ('owletly','erp','keeper','live','edu','xr','payments')),
  contexts     text[] NOT NULL DEFAULT '{}',
  difficulty   text NOT NULL DEFAULT 'beginner' CHECK (difficulty IN ('beginner','intermediate','advanced')),
  title_en     text NOT NULL CHECK (length(title_en) BETWEEN 1 AND 160),
  title_bn     text NOT NULL CHECK (length(title_bn) BETWEEN 1 AND 160),
  summary_en   text NOT NULL DEFAULT '' CHECK (length(summary_en) <= 600),
  summary_bn   text NOT NULL DEFAULT '' CHECK (length(summary_bn) <= 600),
  body_en      text NOT NULL CHECK (length(body_en) BETWEEN 1 AND 40000),
  body_bn      text NOT NULL CHECK (length(body_bn) BETWEEN 1 AND 40000),
  minutes      int  NOT NULL CHECK (minutes BETWEEN 1 AND 120),
  quiz         jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(quiz) = 'array'),
  status       text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','published')),
  source       text NOT NULL DEFAULT 'authored' CHECK (source IN ('starter','authored')),
  published_at timestamptz,
  created_at   timestamptz NOT NULL,
  updated_at   timestamptz NOT NULL,
  updated_by   text NOT NULL DEFAULT ''
);
CREATE INDEX lessons_course_idx ON edu.lessons (course_id, position, id);
CREATE INDEX lessons_product_idx ON edu.lessons (product) WHERE status = 'published';

-- Which built-in starter academy version was installed (one row).
CREATE TABLE edu.content_state (
  id                int PRIMARY KEY CHECK (id = 1),
  starter_version   int NOT NULL DEFAULT 0,
  starter_installed timestamptz,
  updated_at        timestamptz NOT NULL
);

ALTER TABLE edu.courses ENABLE ROW LEVEL SECURITY;
ALTER TABLE edu.courses FORCE ROW LEVEL SECURITY;
CREATE POLICY read_published ON edu.courses FOR SELECT USING (status = 'published');
CREATE POLICY platform_all ON edu.courses
  USING (current_setting('app.bypass_rls', true) = 'on')
  WITH CHECK (current_setting('app.bypass_rls', true) = 'on');

ALTER TABLE edu.lessons ENABLE ROW LEVEL SECURITY;
ALTER TABLE edu.lessons FORCE ROW LEVEL SECURITY;
CREATE POLICY read_published ON edu.lessons FOR SELECT USING (
  status = 'published' AND EXISTS (SELECT 1 FROM edu.courses c WHERE c.id = course_id AND c.status = 'published'));
CREATE POLICY platform_all ON edu.lessons
  USING (current_setting('app.bypass_rls', true) = 'on')
  WITH CHECK (current_setting('app.bypass_rls', true) = 'on');

ALTER TABLE edu.content_state ENABLE ROW LEVEL SECURITY;
ALTER TABLE edu.content_state FORCE ROW LEVEL SECURITY;
CREATE POLICY platform_all ON edu.content_state
  USING (current_setting('app.bypass_rls', true) = 'on')
  WITH CHECK (current_setting('app.bypass_rls', true) = 'on');

-- ---------------------------------------------------------------------------------------------
-- Per-user progress (tenant-owned, forced RLS). user_id is the identity user (no FK across schemas).
-- ---------------------------------------------------------------------------------------------

CREATE TABLE edu.progress (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL,
  user_id         uuid NOT NULL,
  lesson_id       uuid NOT NULL REFERENCES edu.lessons (id) ON DELETE CASCADE,
  course_id       uuid NOT NULL,
  status          text NOT NULL CHECK (status IN ('started','completed')),
  started_at      timestamptz NOT NULL,
  completed_at    timestamptz,
  quiz_attempts   int  NOT NULL DEFAULT 0 CHECK (quiz_attempts >= 0),
  quiz_best_score int  CHECK (quiz_best_score BETWEEN 0 AND 100),
  quiz_passed     boolean NOT NULL DEFAULT false,
  quiz_passed_at  timestamptz,
  created_at      timestamptz NOT NULL,
  updated_at      timestamptz NOT NULL,
  UNIQUE (tenant_id, user_id, lesson_id),
  CHECK ((status = 'completed') = (completed_at IS NOT NULL))
);
CREATE INDEX progress_user_idx ON edu.progress (tenant_id, user_id, updated_at);
CREATE INDEX progress_lesson_idx ON edu.progress (lesson_id);
SELECT platform.enable_tenant_rls('edu.progress');

-- Every quiz attempt (answers as submitted, score), for the learner's history and the dangerous reset action.
CREATE TABLE edu.quiz_attempts (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL,
  user_id     uuid NOT NULL,
  lesson_id   uuid NOT NULL REFERENCES edu.lessons (id) ON DELETE CASCADE,
  answers     jsonb NOT NULL,
  correct     int  NOT NULL CHECK (correct >= 0),
  total       int  NOT NULL CHECK (total >= 1),
  score       int  NOT NULL CHECK (score BETWEEN 0 AND 100),
  passed      boolean NOT NULL,
  created_at  timestamptz NOT NULL
);
CREATE INDEX quiz_attempts_user_idx ON edu.quiz_attempts (tenant_id, user_id, lesson_id, created_at);
SELECT platform.enable_tenant_rls('edu.quiz_attempts');

-- A course counts as completed once (edu.course.completed is published exactly once per user and course).
CREATE TABLE edu.course_completions (
  tenant_id    uuid NOT NULL,
  user_id      uuid NOT NULL,
  course_id    uuid NOT NULL REFERENCES edu.courses (id) ON DELETE CASCADE,
  completed_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, user_id, course_id)
);
SELECT platform.enable_tenant_rls('edu.course_completions');

-- Learning days in the workspace's time zone (streaks).
CREATE TABLE edu.activity_days (
  tenant_id uuid NOT NULL,
  user_id   uuid NOT NULL,
  day       date NOT NULL,
  lessons   int  NOT NULL DEFAULT 0,
  PRIMARY KEY (tenant_id, user_id, day)
);
SELECT platform.enable_tenant_rls('edu.activity_days');

-- Tips a learner dismissed ("not now"): they no longer appear as contextual tips.
CREATE TABLE edu.tip_dismissals (
  tenant_id    uuid NOT NULL,
  user_id      uuid NOT NULL,
  lesson_id    uuid NOT NULL REFERENCES edu.lessons (id) ON DELETE CASCADE,
  dismissed_at timestamptz NOT NULL,
  PRIMARY KEY (tenant_id, user_id, lesson_id)
);
SELECT platform.enable_tenant_rls('edu.tip_dismissals');
