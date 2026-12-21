-- owletly payments 0011 (2026-12-19, review of BUG-0501): bKash API v2 behind the operator setting
-- credentials.bkash.api_version.
--
-- provider_api: the provider API an attempt was created on, so a payment is always queried, executed, captured, voided
-- and refunded through the API that created it, whatever the setting says later (an operator's switch applies to new
-- payments only; whether bKash's v2 accepts v1.2.0-beta paymentIDs is unknown). NULL = the provider's only or default
-- API: bKash v1.2.0-beta for every attempt made before this migration (v2 did not exist before 2026-12-18).
ALTER TABLE payments.attempts ADD COLUMN provider_api text
  CHECK (provider_api IS NULL OR provider_api ~ '^[a-z0-9][a-z0-9._-]{0,39}$');

-- ipn_subscriptions: the bKash IPN subscription confirmations (AWS SNS) of a workspace's listener. bKash's support sets IPN
-- up, which sends the one-time confirmation, often before the merchant has the topic ARN to enter. A confirmation whose
-- SNS signature checked out but whose topic the workspace has not saved is kept here as pending; it is confirmed when
-- the merchant saves that topic (within two days of sent_at: SNS's token lifetime), and the settings view shows the
-- subscription's state. One row per workspace, provider and topic (a resend replaces the pending one); at most a few
-- pending rows per workspace (the service deletes the oldest), since anyone can subscribe the public listener URL to a
-- topic of their own. Nothing here is trusted: a row only remembers a signed SNS confirmation URL for its topic.
CREATE TABLE payments.ipn_subscriptions (
  id           uuid PRIMARY KEY,
  tenant_id    uuid NOT NULL REFERENCES platform.tenants(id),
  provider     text NOT NULL CHECK (provider IN ('bkash')),
  topic_arn    text NOT NULL CHECK (length(topic_arn) BETWEEN 1 AND 400),
  confirm_url  text NOT NULL CHECK (length(confirm_url) BETWEEN 1 AND 2000),
  message_id   text NOT NULL CHECK (length(message_id) BETWEEN 1 AND 255),
  sent_at      timestamptz NOT NULL,   -- SNS's timestamp of the confirmation
  status       text NOT NULL CHECK (status IN ('pending','confirmed','failed')),
  error        text CHECK (error IS NULL OR length(error) <= 500),
  confirmed_at timestamptz,
  created_at   timestamptz NOT NULL,
  updated_at   timestamptz NOT NULL,
  UNIQUE (tenant_id, provider, topic_arn)
);
CREATE INDEX ipn_subscriptions_tenant_idx ON payments.ipn_subscriptions (tenant_id, provider, updated_at DESC);
SELECT platform.enable_tenant_rls('payments.ipn_subscriptions');
