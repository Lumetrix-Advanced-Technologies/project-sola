-- notify 0071 (2026-12-11, D-1127 "feedback sorting is automatic in-app"): every report is triaged by Owletly itself —
-- area, kind, severity (explicit rules), the owning team's queue, duplicates and clusters of similar reports from
-- local text similarity (no external AI, nothing leaves the server), context, the tester's in-app acknowledgement and
-- updates, escalation of high-severity clusters to the on-call alert channel. Module doc: kb/architecture/modules/
-- notify.md §3 "Automatic triage". Numbered apart from notify's own sequence (parallel work; forward-only, gaps allowed).
--
-- Access patterns:
--   * feedback: unchanged tenant RLS (platform.enable_tenant_rls); the triage job, ops and the escalation read and
--     write it in platform transactions (app.bypass_rls), a member in their workspace's transaction (RLS).
--   * feedback_clusters: platform-only (a cluster groups similar reports across workspaces). RLS forced with a
--     bypass-only policy, like suppressions: a workspace transaction can neither read nor write a cluster (tested).

-- kinds gain "praise"; the status flow gains fixed and released (new → triaged → in_progress → fixed → released;
-- resolved | wont_fix | duplicate close a report without a release)
ALTER TABLE notify.feedback DROP CONSTRAINT feedback_kind_check;
ALTER TABLE notify.feedback ADD CONSTRAINT feedback_kind_check CHECK (kind IN ('bug','idea','question','praise','other'));
ALTER TABLE notify.feedback DROP CONSTRAINT feedback_status_check;
ALTER TABLE notify.feedback ADD CONSTRAINT feedback_status_check
  CHECK (status IN ('new','triaged','in_progress','fixed','released','resolved','wont_fix','duplicate'));

CREATE TABLE notify.feedback_clusters (
  id                  uuid PRIMARY KEY,
  title               text NOT NULL CHECK (length(title) BETWEEN 1 AND 200),
  area                text NOT NULL DEFAULT '' CHECK (length(area) <= 40),
  kind                text NOT NULL CHECK (kind IN ('bug','idea','question','praise','other')),
  severity            text NOT NULL CHECK (severity IN ('low','normal','high','blocker')),
  severity_reasons    text[] NOT NULL DEFAULT '{}',
  team                text NOT NULL DEFAULT '' CHECK (length(team) <= 40),
  status              text NOT NULL DEFAULT 'triaged'
                      CHECK (status IN ('new','triaged','in_progress','fixed','released','resolved','wont_fix','duplicate')),
  reports             int  NOT NULL DEFAULT 0 CHECK (reports >= 0),
  reporters           int  NOT NULL DEFAULT 0 CHECK (reporters >= 0),
  workspaces          int  NOT NULL DEFAULT 0 CHECK (workspaces >= 0),
  duplicates          int  NOT NULL DEFAULT 0 CHECK (duplicates >= 0),
  assignee            text NOT NULL DEFAULT '' CHECK (length(assignee) <= 200),
  bug_ref             text NOT NULL DEFAULT '' CHECK (bug_ref = '' OR bug_ref ~ '^BUG-[0-9]{4,5}$'),
  note                text NOT NULL DEFAULT '' CHECK (length(note) <= 2000),
  released_in         text NOT NULL DEFAULT '' CHECK (length(released_in) <= 64),
  -- a human override (area, kind, severity, team or title) pins them: automatic triage never changes them again and
  -- new members inherit them
  overridden_by       text NOT NULL DEFAULT '',
  overridden_at       timestamptz,
  escalated_severity  text NOT NULL DEFAULT '' CHECK (escalated_severity IN ('','high','blocker')),
  escalated_at        timestamptz,
  digested_at         timestamptz,
  first_seen          timestamptz NOT NULL,
  last_seen           timestamptz NOT NULL,
  created_at          timestamptz NOT NULL,
  updated_at          timestamptz NOT NULL
);
CREATE INDEX feedback_clusters_open_idx ON notify.feedback_clusters (status, last_seen DESC);
CREATE INDEX feedback_clusters_digest_idx ON notify.feedback_clusters (created_at) WHERE digested_at IS NULL;
ALTER TABLE notify.feedback_clusters ENABLE ROW LEVEL SECURITY;
ALTER TABLE notify.feedback_clusters FORCE ROW LEVEL SECURITY;
CREATE POLICY platform_all ON notify.feedback_clusters
  USING (current_setting('app.bypass_rls', true) = 'on')
  WITH CHECK (current_setting('app.bypass_rls', true) = 'on');

ALTER TABLE notify.feedback
  -- what the tester chose in the dialog; kind and severity above are the triaged values
  ADD COLUMN reported_kind     text NOT NULL DEFAULT '' CHECK (length(reported_kind) <= 16),
  ADD COLUMN reported_severity text NOT NULL DEFAULT '' CHECK (length(reported_severity) <= 16),
  ADD COLUMN area              text NOT NULL DEFAULT '' CHECK (length(area) <= 40),
  ADD COLUMN team              text NOT NULL DEFAULT '' CHECK (length(team) <= 40),
  ADD COLUMN severity_reasons  text[] NOT NULL DEFAULT '{}',
  ADD COLUMN cluster_id        uuid REFERENCES notify.feedback_clusters (id) ON DELETE SET NULL,
  ADD COLUMN duplicate_of      uuid,
  ADD COLUMN similarity        real NOT NULL DEFAULT 0 CHECK (similarity >= 0 AND similarity <= 1),
  -- pending: not triaged yet · auto: Owletly's rules · human: an operator overrode it
  ADD COLUMN triage_source     text NOT NULL DEFAULT 'pending' CHECK (triage_source IN ('pending','auto','human')),
  -- app version, the server's build, the tester's recent failed calls and script errors (codes, request ids, routes;
  -- never a query string or a body), the workspace's recent failed background jobs
  ADD COLUMN context           jsonb NOT NULL DEFAULT '{}'::jsonb CHECK (octet_length(context::text) <= 16384),
  ADD COLUMN auto_triaged_at   timestamptz,
  ADD COLUMN fixed_at          timestamptz,
  ADD COLUMN released_at       timestamptz,
  ADD COLUMN released_in       text NOT NULL DEFAULT '' CHECK (length(released_in) <= 64),
  -- the tester's in-app updates: the latest one (received, in_progress, fixed, released, resolved, wont_fix,
  -- duplicate) and when they last opened their reports
  ADD COLUMN tester_update     text NOT NULL DEFAULT '' CHECK (length(tester_update) <= 16),
  ADD COLUMN tester_update_at  timestamptz,
  ADD COLUMN tester_seen_at    timestamptz;

-- reports sent before automatic triage keep what the tester chose and are picked up by the triage sweep
SET LOCAL app.bypass_rls = 'on'; -- the backfill touches every workspace (RLS is forced, also for the table owner)
UPDATE notify.feedback SET reported_kind = kind, reported_severity = severity, tester_update = 'received',
  tester_update_at = created_at, tester_seen_at = created_at;

CREATE INDEX feedback_cluster_idx ON notify.feedback (cluster_id, created_at) WHERE cluster_id IS NOT NULL;
CREATE INDEX feedback_pending_idx ON notify.feedback (created_at) WHERE auto_triaged_at IS NULL;
CREATE INDEX feedback_unread_idx ON notify.feedback (tenant_id, user_id) WHERE tester_update_at IS NOT NULL;
