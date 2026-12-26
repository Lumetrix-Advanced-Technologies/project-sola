-- owletly closer 0013 (2026-12-25, beta D5; D-746, D-1685, D-1693): training provenance and consent on conversations and
-- messages. Forward-only.
--
-- provenance is where the content came from (contracts.ConversationProvenance / MessageProvenance): 'owletly' for
-- Owletly's own sandbox ("Try the agent"), 'meta' or 'whatsapp' for every conversation that came through Meta's
-- messaging platforms, 'model:<writer>' for an AI reply a model Owletly does not run wrote (CF-06), 'unknown' when
-- nothing says (fail closed). It is not `source`, which already means how the chat was acquired (organic, ad, ...).
-- training_consent is 'never' for anything not first-party, 'withheld' for first-party content written while the
-- workspace had not opted in, 'granted' when it had (flag closer.training_opt_in and the owner's consent in
-- closer.training_consents).
--
-- The CHECKs hold the rule in the database too: consent exists only on first-party rows, and a conversation outside the
-- sandbox is never first-party. The defaults fail closed ('unknown', 'never'): a row written by a path that sets
-- neither can never reach the training export.
--
-- Backfill: nobody can have opted in before this release (the consent table is new), so every first-party row is
-- 'withheld' and every platform row 'never' (D-746). A historic sandbox chat counts as first-party even if an API key
-- drove it (nothing recorded which); being withheld for good (consent is written once), it can never be exported. The SQL mirrors the Go helpers in internal/contracts/provenance.go.
ALTER TABLE closer.conversations
  ADD COLUMN provenance text NOT NULL DEFAULT 'unknown' CHECK (provenance ~ '^[a-z][a-z0-9_:.-]{0,60}$'),
  ADD COLUMN training_consent text NOT NULL DEFAULT 'never' CHECK (training_consent IN ('never','withheld','granted'));
ALTER TABLE closer.messages
  ADD COLUMN provenance text NOT NULL DEFAULT 'unknown' CHECK (provenance ~ '^[a-z][a-z0-9_:.-]{0,60}$'),
  ADD COLUMN training_consent text NOT NULL DEFAULT 'never' CHECK (training_consent IN ('never','withheld','granted'));

SET LOCAL app.bypass_rls = 'on'; -- the backfill touches every tenant (RLS is forced, also for the table owner)
UPDATE closer.conversations
   SET provenance = CASE WHEN sandbox THEN 'owletly'
                         WHEN channel IN ('messenger','instagram') THEN 'meta'
                         WHEN channel = 'whatsapp' THEN 'whatsapp'
                         ELSE 'unknown' END,
       training_consent = CASE WHEN sandbox THEN 'withheld' ELSE 'never' END;
-- A message's writer (contracts.MessageWriterProvenance): an AI reply's provider, unless it is one Owletly runs
-- (templates, heuristics, closer's own fixed replies, the self-hosted model); once a message was delivered its provider
-- column names the channel it went out on (simulator, messenger, instagram, whatsapp), so such a reply's writer is no
-- longer known ('model:unknown'). A "human" message without a sender_user_id came from an API key or an OAuth / MCP
-- client, not a person ('model:api').
UPDATE closer.messages m
   SET provenance = CASE WHEN m.sender = 'ai' AND coalesce(m.provider, '') NOT IN ('template','core-template','core-heuristic','closer','selfhosted','human')
                         THEN 'model:' || CASE WHEN coalesce(m.provider, '') IN ('simulator','sandbox','messenger','instagram','whatsapp') THEN 'unknown'
                                               WHEN coalesce(m.provider, '') ~ '^[a-z0-9_.-]{1,50}$' THEN m.provider ELSE 'unknown' END
                         WHEN m.sender = 'human' AND m.sender_user_id IS NULL THEN 'model:api'
                         ELSE c.provenance END
  FROM closer.conversations c
 WHERE c.tenant_id = m.tenant_id AND c.id = m.conversation_id;
UPDATE closer.messages SET training_consent = 'withheld' WHERE provenance = 'owletly';

ALTER TABLE closer.conversations
  ADD CONSTRAINT conversations_training_first_party CHECK ((provenance = 'owletly') = (training_consent <> 'never')),
  ADD CONSTRAINT conversations_platform_never_first_party CHECK (sandbox OR provenance <> 'owletly');
ALTER TABLE closer.messages
  ADD CONSTRAINT messages_training_first_party CHECK ((provenance = 'owletly') = (training_consent <> 'never'));
-- the export reads consented first-party rows per workspace in time order (contracts.TrainingSource)
CREATE INDEX messages_training_idx ON closer.messages (tenant_id, created_at, id) WHERE training_consent = 'granted';
COMMENT ON COLUMN closer.messages.provenance IS 'Where the content came from (beta D5): owletly (sandbox), meta, whatsapp, model:<writer>, unknown. Not the acquisition source.';
COMMENT ON COLUMN closer.messages.training_consent IS 'never (not first-party) | withheld | granted (the workspace had opted in to closer.training_opt_in when it was written).';

-- The owner's consent (terms of service §9.6; beta D5): one row per workspace, written only by PUT
-- /v1/closer/training-consent (a signed-in owner, never an API key), in the same transaction as its audit row
-- closer.training_consent.updated. It is not a module setting on purpose (review of D5a): ops' generic settings
-- writes, and a platform-wide layer, must not be able to opt a workspace in. No row = not opted in.
CREATE TABLE closer.training_consents (
  tenant_id  uuid PRIMARY KEY REFERENCES platform.tenants(id),
  opted_in   boolean NOT NULL DEFAULT false,
  updated_by text NOT NULL DEFAULT '',   -- the owner's audit actor (user:<id>)
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
SELECT platform.enable_tenant_rls('closer.training_consents');
CREATE TRIGGER training_consents_touch BEFORE UPDATE ON closer.training_consents
  FOR EACH ROW EXECUTE FUNCTION platform.touch_updated_at();
