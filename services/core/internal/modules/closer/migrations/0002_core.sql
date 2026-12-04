-- owletly closer: AI sales agent + omnichannel inbox (tenant tables, forced RLS) and the cross-tenant webhook
-- routing table (RLS enabled with no policies; SECURITY DEFINER access only, like shield.hook_routes).
-- Conventions: data-model.md §3 (tenant_id after id, tenant-leading indexes, text+CHECK enums, no cross-schema FKs).

-- ---------------------------------------------------------------------------------------------
-- Channel accounts: the Meta page / Instagram account / WhatsApp phone number a tenant connected.
-- ---------------------------------------------------------------------------------------------
CREATE TABLE closer.channel_accounts (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id),
  channel           text NOT NULL CHECK (channel IN ('messenger','instagram','whatsapp')),
  account_id        text NOT NULL CHECK (length(account_id) BETWEEN 1 AND 128), -- page id / IG account id / WA phone_number_id
  name              text NOT NULL DEFAULT '',
  status            text NOT NULL DEFAULT 'connected' CHECK (status IN ('connected','disconnected','needs_attention')),
  detail            text NOT NULL DEFAULT '',
  verify_token_hash text NOT NULL DEFAULT '',  -- sha256(meta_verify_token) at connect time (GET hub.verify_token check)
  last_webhook_at   timestamptz,
  connected_at      timestamptz,
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, channel, account_id)
);
SELECT platform.enable_tenant_rls('closer.channel_accounts');
CREATE TRIGGER channel_accounts_touch BEFORE UPDATE ON closer.channel_accounts
  FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();
COMMENT ON TABLE closer.channel_accounts IS 'Meta page / IG account / WA phone number connected by the tenant; mirrored into closer.channel_routes for webhook routing.';

-- Webhook routing: provider account → tenant. Meta posts one webhook per app without our tenant id.
CREATE TABLE closer.channel_routes (
  channel           text NOT NULL,
  account_id        text NOT NULL,
  tenant_id         uuid NOT NULL,
  verify_token_hash text NOT NULL DEFAULT '',
  active            boolean NOT NULL DEFAULT true,
  updated_at        timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (channel, account_id)
);
CREATE INDEX channel_routes_token_idx ON closer.channel_routes (verify_token_hash) WHERE active AND verify_token_hash <> '';
ALTER TABLE closer.channel_routes ENABLE ROW LEVEL SECURITY; -- no policies: owletly_app sees nothing; functions only
REVOKE ALL ON closer.channel_routes FROM PUBLIC;

-- Claim (or refresh) a route for p_tenant. Returns false when another tenant already owns the account.
CREATE FUNCTION closer.route_claim(p_channel text, p_account text, p_tenant uuid, p_token_hash text)
RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE owner uuid;
BEGIN
  SELECT tenant_id INTO owner FROM closer.channel_routes WHERE channel = p_channel AND account_id = p_account FOR UPDATE;
  IF owner IS NOT NULL AND owner <> p_tenant THEN
    -- an inactive route of another tenant may be taken over (the page moved to a new merchant)
    IF EXISTS (SELECT 1 FROM closer.channel_routes WHERE channel = p_channel AND account_id = p_account AND active) THEN
      RETURN false;
    END IF;
  END IF;
  INSERT INTO closer.channel_routes (channel, account_id, tenant_id, verify_token_hash, active, updated_at)
  VALUES (p_channel, p_account, p_tenant, coalesce(p_token_hash, ''), true, now())
  ON CONFLICT (channel, account_id) DO UPDATE
    SET tenant_id = EXCLUDED.tenant_id, verify_token_hash = EXCLUDED.verify_token_hash, active = true, updated_at = now();
  RETURN true;
END $$;

-- Deactivate a route owned by p_tenant (idempotent).
CREATE FUNCTION closer.route_release(p_channel text, p_account text, p_tenant uuid)
RETURNS void
LANGUAGE sql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  UPDATE closer.channel_routes SET active = false, updated_at = now()
   WHERE channel = p_channel AND account_id = p_account AND tenant_id = p_tenant
$$;

-- Resolve the tenant of an active route (NULL = unknown account).
CREATE FUNCTION closer.route_lookup(p_channel text, p_account text)
RETURNS uuid
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT tenant_id FROM closer.channel_routes WHERE channel = p_channel AND account_id = p_account AND active
$$;

-- Webhook subscription handshake: is p_hash = sha256(hub.verify_token) the token of any active route?
CREATE FUNCTION closer.verify_token_known(p_hash text)
RETURNS boolean
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
  SELECT p_hash <> '' AND EXISTS (SELECT 1 FROM closer.channel_routes WHERE verify_token_hash = p_hash AND active)
$$;

REVOKE ALL ON FUNCTION closer.route_claim(text, text, uuid, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION closer.route_release(text, text, uuid) FROM PUBLIC;
REVOKE ALL ON FUNCTION closer.route_lookup(text, text) FROM PUBLIC;
REVOKE ALL ON FUNCTION closer.verify_token_known(text) FROM PUBLIC;
-- EXECUTE for owletly_app is granted by the migration runner (GRANT EXECUTE ON ALL FUNCTIONS IN SCHEMA closer).

-- ---------------------------------------------------------------------------------------------
-- Per-tenant agent state (tenant-wide autopilot pause, brain degradation latch).
-- ---------------------------------------------------------------------------------------------
CREATE TABLE closer.agent_state (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id) UNIQUE,
  autopilot_paused boolean NOT NULL DEFAULT false,
  paused_reason    text NOT NULL DEFAULT '',
  paused_by        text NOT NULL DEFAULT '',
  paused_at        timestamptz,
  brain_degraded   boolean NOT NULL DEFAULT false,
  brain_degraded_at timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now()
);
SELECT platform.enable_tenant_rls('closer.agent_state');
CREATE TRIGGER agent_state_touch BEFORE UPDATE ON closer.agent_state
  FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();

-- ---------------------------------------------------------------------------------------------
-- Conversations (one per contact × channel × account thread).
-- ---------------------------------------------------------------------------------------------
CREATE TABLE closer.conversations (
  id                 uuid PRIMARY KEY,
  tenant_id          uuid NOT NULL REFERENCES platform.tenants(id),
  contact_id         uuid,                                   -- crm contact (no FK, D-048)
  channel            text NOT NULL CHECK (channel IN ('messenger','instagram','whatsapp')),
  account_id         text NOT NULL DEFAULT '',              -- page / IG account / WA number ('sandbox' for the console simulator)
  external_thread_id text NOT NULL CHECK (length(external_thread_id) BETWEEN 1 AND 128), -- PSID / IGSID / wa_id
  sandbox            boolean NOT NULL DEFAULT false,         -- "Try the agent": always the simulator provider
  customer_name      text NOT NULL DEFAULT '',
  status             text NOT NULL DEFAULT 'open' CHECK (status IN ('open','pending','closed')),
  assignee_user_id   uuid,
  autopilot          boolean NOT NULL DEFAULT true,
  stage              text NOT NULL DEFAULT 'browsing' CHECK (stage IN ('browsing','quoting','collecting_details',
                       'awaiting_confirmation','checkout_sent','ordered','support','handoff')),
  context            jsonb NOT NULL DEFAULT '{}'::jsonb,     -- cart, collected details, last_intent, ai_turns, streaks
  ad_referral        jsonb,                                  -- {ad_id, campaign_id, source, ref, ...} of the first inbound
  source             text NOT NULL DEFAULT 'organic' CHECK (source IN ('organic','ad','live_reply','comment','broadcast')),
  language           text NOT NULL DEFAULT '',
  handoff_reason     text,
  handed_off_at      timestamptz,
  outcome            text CHECK (outcome IN ('ordered','abandoned','resolved','handed_off')),
  order_id           uuid,                                   -- latest order placed from this conversation (sales, no FK)
  last_message_at    timestamptz,
  last_inbound_at    timestamptz,                            -- Meta 24-hour customer-service window
  last_outbound_at   timestamptz,
  unread_count       int NOT NULL DEFAULT 0 CHECK (unread_count >= 0),
  closed_at          timestamptz,
  turn_lease_until   timestamptz,                            -- serialises agent turns per conversation (no lock held across I/O)
  version            int NOT NULL DEFAULT 1,
  created_at         timestamptz NOT NULL DEFAULT now(),
  updated_at         timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, channel, account_id, external_thread_id),
  UNIQUE (tenant_id, id) -- composite FK target (FK checks bypass RLS; stock.md §4)
);
SELECT platform.enable_tenant_rls('closer.conversations');
CREATE TRIGGER conversations_touch BEFORE UPDATE ON closer.conversations
  FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();
CREATE INDEX conversations_inbox_idx ON closer.conversations (tenant_id, last_message_at DESC NULLS LAST, id DESC);
CREATE INDEX conversations_status_idx ON closer.conversations (tenant_id, status, last_message_at DESC NULLS LAST);
CREATE INDEX conversations_contact_idx ON closer.conversations (tenant_id, contact_id, last_message_at DESC NULLS LAST);
CREATE INDEX conversations_assignee_idx ON closer.conversations (tenant_id, assignee_user_id) WHERE assignee_user_id IS NOT NULL;
CREATE INDEX conversations_name_trgm_idx ON closer.conversations USING gin (customer_name gin_trgm_ops);
COMMENT ON COLUMN closer.conversations.context IS 'Agent working memory: {cart[], candidates[], focus, name, phone, address, district, last_intent, awaiting, ai_turns, unknown_streak, negative_streak, ...}. Never moved by the LLM directly (ai.md §3.3).';

-- ---------------------------------------------------------------------------------------------
-- Messages (high volume: monthly partitions when > ~50M rows, data-model §6).
-- ---------------------------------------------------------------------------------------------
CREATE TABLE closer.messages (
  id                  uuid PRIMARY KEY,
  tenant_id           uuid NOT NULL REFERENCES platform.tenants(id),
  conversation_id     uuid NOT NULL,
  channel             text NOT NULL,
  direction           text NOT NULL CHECK (direction IN ('in','out')),
  sender              text NOT NULL CHECK (sender IN ('customer','ai','human','system')),
  sender_user_id      uuid,
  type                text NOT NULL DEFAULT 'text' CHECK (type IN ('text','image','audio','video','file','sticker','location',
                        'buttons','template','link','comment','system')),
  body                text NOT NULL DEFAULT '',
  attachments         jsonb NOT NULL DEFAULT '[]'::jsonb,
  payload             jsonb,                                  -- buttons / template params / postback payload
  intent              text,
  confidence          real,
  entities            jsonb,
  language            text,
  provider            text,                                   -- simulator | messenger | ... | core-heuristic / owletly-brain for AI text
  provider_message_id text,
  status              text NOT NULL CHECK (status IN ('received','queued','sent','delivered','read','failed')),
  error               text,
  reply_to_message_id uuid,                                   -- AI reply → the inbound it answers (idempotent turns)
  idempotency_key     text,                                   -- Messenger port / notifications / broadcasts
  flags               text[] NOT NULL DEFAULT '{}',           -- stt_unavailable, image_unmatched, guardrail_fallback, ...
  created_at          timestamptz NOT NULL DEFAULT now(),
  updated_at          timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT messages_conversation_fk FOREIGN KEY (tenant_id, conversation_id) REFERENCES closer.conversations(tenant_id, id)
);
SELECT platform.enable_tenant_rls('closer.messages');
CREATE TRIGGER messages_touch BEFORE UPDATE ON closer.messages
  FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();
CREATE UNIQUE INDEX messages_inbound_provider_uidx ON closer.messages (tenant_id, channel, provider_message_id)
  WHERE direction = 'in' AND provider_message_id IS NOT NULL;
CREATE INDEX messages_outbound_provider_idx ON closer.messages (tenant_id, channel, provider_message_id)
  WHERE direction = 'out' AND provider_message_id IS NOT NULL;
CREATE UNIQUE INDEX messages_ai_reply_uidx ON closer.messages (tenant_id, reply_to_message_id)
  WHERE sender = 'ai' AND reply_to_message_id IS NOT NULL;
CREATE UNIQUE INDEX messages_idempotency_uidx ON closer.messages (tenant_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX messages_conversation_idx ON closer.messages (tenant_id, conversation_id, created_at DESC, id DESC);
CREATE INDEX messages_body_trgm_idx ON closer.messages USING gin (body gin_trgm_ops);
COMMENT ON TABLE closer.messages IS 'Chat messages (PII: customer text). Not published per item (D-063). Retention: tenant setting, default 2 years (security.md §6.3).';

-- ---------------------------------------------------------------------------------------------
-- Quick replies (canned answers for human agents).
-- ---------------------------------------------------------------------------------------------
CREATE TABLE closer.quick_replies (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id),
  shortcut    text NOT NULL CHECK (shortcut ~ '^[a-z0-9][a-z0-9_-]{0,39}$'),
  title       text NOT NULL CHECK (length(title) BETWEEN 1 AND 120),
  body        text NOT NULL CHECK (length(body) BETWEEN 1 AND 2000),
  language    text NOT NULL DEFAULT '' CHECK (language IN ('','bn','en','banglish')),
  tags        text[] NOT NULL DEFAULT '{}',
  usage_count int NOT NULL DEFAULT 0,
  created_by  text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, shortcut)
);
SELECT platform.enable_tenant_rls('closer.quick_replies');
CREATE TRIGGER quick_replies_touch BEFORE UPDATE ON closer.quick_replies
  FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();

-- ---------------------------------------------------------------------------------------------
-- Broadcasts (opt-in marketing / re-engagement) and their recipients.
-- ---------------------------------------------------------------------------------------------
CREATE TABLE closer.broadcasts (
  id                uuid PRIMARY KEY,
  tenant_id         uuid NOT NULL REFERENCES platform.tenants(id),
  name              text NOT NULL CHECK (length(name) BETWEEN 1 AND 160),
  segment_id        uuid,                                    -- crm segment (resolved through a port when crm offers one)
  audience          jsonb NOT NULL DEFAULT '{}'::jsonb,      -- {kind: past_buyers|contacts|conversations|segment, ...}
  channel           text NOT NULL CHECK (channel IN ('any','messenger','instagram','whatsapp')), -- any = each recipient's latest channel
  template_name     text NOT NULL DEFAULT '',                -- approved WhatsApp template (required outside 24h)
  template_language text NOT NULL DEFAULT '',
  template_params   jsonb NOT NULL DEFAULT '[]'::jsonb,
  body              text NOT NULL DEFAULT '',
  scheduled_at      timestamptz,
  status            text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','scheduled','sending','sent','cancelled','failed')),
  stats             jsonb NOT NULL DEFAULT '{}'::jsonb,
  source            text NOT NULL DEFAULT 'manual' CHECK (source IN ('manual','season_start')),
  source_ref        text,                                    -- idempotency of automatic drafts, e.g. season:<product>:<date>
  created_by        text NOT NULL DEFAULT '',
  started_at        timestamptz,
  finished_at       timestamptz,
  version           int NOT NULL DEFAULT 1,
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  CHECK (body <> '' OR template_name <> ''),
  UNIQUE (tenant_id, id)
);
SELECT platform.enable_tenant_rls('closer.broadcasts');
CREATE TRIGGER broadcasts_touch BEFORE UPDATE ON closer.broadcasts
  FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();
CREATE UNIQUE INDEX broadcasts_source_ref_uidx ON closer.broadcasts (tenant_id, source_ref) WHERE source_ref IS NOT NULL;
CREATE INDEX broadcasts_list_idx ON closer.broadcasts (tenant_id, created_at DESC, id DESC);

CREATE TABLE closer.broadcast_recipients (
  id              uuid PRIMARY KEY,
  tenant_id       uuid NOT NULL REFERENCES platform.tenants(id),
  broadcast_id    uuid NOT NULL,
  contact_id      uuid NOT NULL,
  conversation_id uuid,
  status          text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','sent','failed','skipped')),
  skip_reason     text,                                      -- no_opt_in | blocked | no_identity | outside_window | ...
  message_id      uuid,
  error           text,
  sent_at         timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, broadcast_id, contact_id),
  CONSTRAINT broadcast_recipients_fk FOREIGN KEY (tenant_id, broadcast_id) REFERENCES closer.broadcasts(tenant_id, id)
);
SELECT platform.enable_tenant_rls('closer.broadcast_recipients');
CREATE TRIGGER broadcast_recipients_touch BEFORE UPDATE ON closer.broadcast_recipients
  FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();
CREATE INDEX broadcast_recipients_pending_idx ON closer.broadcast_recipients (tenant_id, broadcast_id, status);

-- ---------------------------------------------------------------------------------------------
-- Purchases: who bought what (from sales.order.* events) — the "past buyers" audience.
-- ---------------------------------------------------------------------------------------------
CREATE TABLE closer.purchases (
  id          uuid PRIMARY KEY,
  tenant_id   uuid NOT NULL REFERENCES platform.tenants(id),
  contact_id  uuid NOT NULL,
  order_id    uuid NOT NULL,
  product_id  uuid NOT NULL,
  parent_product_id uuid,
  category_id uuid,
  category    text NOT NULL DEFAULT '',
  status      text NOT NULL DEFAULT 'active' CHECK (status IN ('active','void')),
  ordered_at  timestamptz NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now(),
  UNIQUE (tenant_id, order_id, product_id)
);
SELECT platform.enable_tenant_rls('closer.purchases');
CREATE TRIGGER purchases_touch BEFORE UPDATE ON closer.purchases
  FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();
CREATE INDEX purchases_category_idx ON closer.purchases (tenant_id, category_id) WHERE status = 'active';
CREATE INDEX purchases_product_idx ON closer.purchases (tenant_id, product_id) WHERE status = 'active';
CREATE INDEX purchases_contact_idx ON closer.purchases (tenant_id, contact_id);
