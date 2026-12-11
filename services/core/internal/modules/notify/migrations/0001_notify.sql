-- notify: Owletly's own email and SMS (P2-12, A-27) and the in-app feedback (A-19). Module doc:
-- kb/architecture/modules/notify.md.
--
-- Access patterns:
--   * messages, feedback, feedback_screenshots: tenant RLS (platform.enable_tenant_rls). tenant_id may be NULL for a
--     platform row (an operator's invitation, the team's feedback copy, an operator's own feedback): the policy never
--     matches NULL, so only db.InPlatformTx (app.bypass_rls = on: the job worker, the receipts hooks, ops through
--     contracts.FeedbackDesk) sees those rows. A workspace transaction can neither read nor write them.
--   * preferences: tenant RLS, one row per (workspace, member).
--   * suppressions: platform-wide (an address that bounced is dead for every workspace); RLS forced with a
--     bypass-only policy, like edu's global content. Addresses are stored as an HMAC (OWLETLY_PII_PEPPER) plus a
--     masked hint, never in clear.
CREATE SCHEMA IF NOT EXISTS notify;

CREATE TABLE notify.messages (
  id                uuid PRIMARY KEY,
  tenant_id         uuid,
  channel           text NOT NULL CHECK (channel IN ('email','sms')),
  template          text NOT NULL CHECK (length(template) BETWEEN 1 AND 64),
  category          text NOT NULL CHECK (category IN ('account','alerts','billing','privacy','feedback','team')),
  locale            text NOT NULL DEFAULT 'en' CHECK (locale IN ('en','bn')),
  recipient         text NOT NULL CHECK (length(recipient) BETWEEN 3 AND 320),
  recipient_hash    text NOT NULL,
  recipient_user_id uuid,
  subject           text NOT NULL DEFAULT '' CHECK (length(subject) <= 300),
  body_text         text NOT NULL DEFAULT '' CHECK (length(body_text) <= 20000),
  body_html         text NOT NULL DEFAULT '' CHECK (length(body_html) <= 60000),
  status            text NOT NULL CHECK (status IN ('queued','sending','sent','delivered','failed','suppressed','skipped',
                                                     'simulated','bounced','complained')),
  status_reason     text NOT NULL DEFAULT '' CHECK (length(status_reason) <= 300),
  provider          text NOT NULL DEFAULT '',
  provider_ref      text NOT NULL DEFAULT '',
  segments          int  NOT NULL DEFAULT 0,
  attempts          int  NOT NULL DEFAULT 0,
  dedupe_key        text CHECK (dedupe_key IS NULL OR length(dedupe_key) BETWEEN 1 AND 200),
  not_before        timestamptz,
  source_event      text NOT NULL DEFAULT '',
  created_at        timestamptz NOT NULL,
  updated_at        timestamptz NOT NULL,
  sent_at           timestamptz,
  delivered_at      timestamptz
);
-- one message per (workspace or platform, channel, dedupe key): event redeliveries and retries never send twice
CREATE UNIQUE INDEX messages_dedupe_idx ON notify.messages
  (coalesce(tenant_id, '00000000-0000-0000-0000-000000000000'::uuid), channel, dedupe_key) WHERE dedupe_key IS NOT NULL;
CREATE INDEX messages_tenant_idx ON notify.messages (tenant_id, created_at DESC, id DESC);
CREATE INDEX messages_ref_idx ON notify.messages (provider, provider_ref) WHERE provider_ref <> '';
CREATE INDEX messages_poll_idx ON notify.messages (provider, sent_at) WHERE status = 'sent';
CREATE INDEX messages_created_idx ON notify.messages (created_at);
SELECT platform.enable_tenant_rls('notify.messages');

CREATE TABLE notify.suppressions (
  id           uuid PRIMARY KEY,
  channel      text NOT NULL CHECK (channel IN ('email','sms')),
  address_hash text NOT NULL,
  address_hint text NOT NULL,
  reason       text NOT NULL CHECK (reason IN ('hard_bounce','complaint','unsubscribe','manual','invalid')),
  detail       text NOT NULL DEFAULT '' CHECK (length(detail) <= 300),
  created_by   text NOT NULL DEFAULT '',
  created_at   timestamptz NOT NULL,
  expires_at   timestamptz,
  UNIQUE (channel, address_hash)
);
ALTER TABLE notify.suppressions ENABLE ROW LEVEL SECURITY;
ALTER TABLE notify.suppressions FORCE ROW LEVEL SECURITY;
CREATE POLICY platform_all ON notify.suppressions
  USING (current_setting('app.bypass_rls', true) = 'on')
  WITH CHECK (current_setting('app.bypass_rls', true) = 'on');

CREATE TABLE notify.preferences (
  id                    uuid PRIMARY KEY,
  tenant_id             uuid NOT NULL,
  user_id               uuid NOT NULL,
  email_alerts          boolean NOT NULL DEFAULT true,
  email_billing         boolean NOT NULL DEFAULT true,
  email_privacy         boolean NOT NULL DEFAULT true,
  email_feedback        boolean NOT NULL DEFAULT true,
  sms_alerts            boolean NOT NULL DEFAULT false,
  sms_billing           boolean NOT NULL DEFAULT false,
  sms_phone             text NOT NULL DEFAULT '',
  sms_phone_verified_at timestamptz,
  pending_phone         text NOT NULL DEFAULT '',
  pending_code_hash     text NOT NULL DEFAULT '',
  pending_expires_at    timestamptz,
  pending_attempts      int NOT NULL DEFAULT 0,
  quiet_enabled         boolean NOT NULL DEFAULT true,
  quiet_start           text NOT NULL DEFAULT '' CHECK (quiet_start = '' OR quiet_start ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
  quiet_end             text NOT NULL DEFAULT '' CHECK (quiet_end = '' OR quiet_end ~ '^([01][0-9]|2[0-3]):[0-5][0-9]$'),
  quiet_email           boolean NOT NULL DEFAULT false,
  urgent_bypass         boolean NOT NULL DEFAULT true,
  locale                text NOT NULL DEFAULT '' CHECK (locale IN ('','en','bn')),
  created_at            timestamptz NOT NULL,
  updated_at            timestamptz NOT NULL,
  UNIQUE (tenant_id, user_id)
);
SELECT platform.enable_tenant_rls('notify.preferences');

CREATE TABLE notify.feedback (
  id           uuid PRIMARY KEY,
  tenant_id    uuid,
  user_id      uuid NOT NULL,
  user_name    text NOT NULL DEFAULT '' CHECK (length(user_name) <= 200),
  user_email   text NOT NULL DEFAULT '' CHECK (length(user_email) <= 320),
  kind         text NOT NULL CHECK (kind IN ('bug','idea','question','other')),
  severity     text NOT NULL CHECK (severity IN ('low','normal','high','blocker')),
  text         text NOT NULL CHECK (length(text) BETWEEN 1 AND 5000),
  page_url     text NOT NULL DEFAULT '' CHECK (length(page_url) <= 500),
  app          text NOT NULL CHECK (app IN ('console','ops','checkout','api')),
  app_version  text NOT NULL DEFAULT '' CHECK (length(app_version) <= 64),
  locale       text NOT NULL DEFAULT '' CHECK (length(locale) <= 16),
  user_agent   text NOT NULL DEFAULT '' CHECK (length(user_agent) <= 300),
  status       text NOT NULL DEFAULT 'new' CHECK (status IN ('new','triaged','in_progress','resolved','wont_fix','duplicate')),
  assignee     text NOT NULL DEFAULT '' CHECK (length(assignee) <= 200),
  bug_ref      text NOT NULL DEFAULT '' CHECK (bug_ref = '' OR bug_ref ~ '^BUG-[0-9]{4,5}$'),
  triage_note  text NOT NULL DEFAULT '' CHECK (length(triage_note) <= 2000),
  triaged_by   text NOT NULL DEFAULT '',
  triaged_at   timestamptz,
  forwarded_at timestamptz,
  created_at   timestamptz NOT NULL,
  updated_at   timestamptz NOT NULL
);
CREATE INDEX feedback_created_idx ON notify.feedback (created_at DESC, id DESC);
CREATE INDEX feedback_status_idx ON notify.feedback (status, created_at DESC);
CREATE INDEX feedback_user_idx ON notify.feedback (tenant_id, user_id, created_at DESC);
SELECT platform.enable_tenant_rls('notify.feedback');

CREATE TABLE notify.feedback_screenshots (
  id           uuid PRIMARY KEY REFERENCES notify.feedback (id) ON DELETE CASCADE,
  tenant_id    uuid,
  content_type text NOT NULL CHECK (content_type IN ('image/png','image/jpeg','image/webp')),
  size_bytes   int  NOT NULL CHECK (size_bytes > 0),
  data         bytea NOT NULL,
  created_at   timestamptz NOT NULL
);
SELECT platform.enable_tenant_rls('notify.feedback_screenshots');
