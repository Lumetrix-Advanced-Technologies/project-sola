-- owletly closer 0014 (2026-12-26, beta phase-5 follow-ups; BUG-1483): the delivery channel of an outbound message in
-- its own column. Forward-only.
--
-- closer.messages.provider names who wrote a message's text (an AI reply's writer: template, core-template, closer,
-- selfhosted, ...; "human" for a person; the channel's id for an inbound message). Until now a send overwrote it with
-- the channel the message went out on (simulator, messenger, instagram, whatsapp), so an AI reply's writer was lost
-- once it was delivered: anything reading the column later saw the channel. The send now writes delivery_provider and
-- leaves provider alone. Rows sent before this release keep the channel in provider (their writer is not recoverable:
-- the 0013 backfill already labelled such a delivered AI reply 'model:unknown', fail closed); delivery_provider is
-- filled from it for them.
SET LOCAL app.bypass_rls = 'on'; -- the backfill touches every tenant (RLS is forced, also for the table owner)
ALTER TABLE closer.messages ADD COLUMN delivery_provider text;
UPDATE closer.messages SET delivery_provider = provider
 WHERE direction = 'out' AND status <> 'queued' AND provider IN ('simulator','sandbox','messenger','instagram','whatsapp');
COMMENT ON COLUMN closer.messages.provider IS
  'Who wrote the text (an AI reply''s writer, "human", or the channel of an inbound message); never overwritten by a send (BUG-1483)';
COMMENT ON COLUMN closer.messages.delivery_provider IS 'The channel provider an outbound message was handed to (simulator, messenger, instagram, whatsapp)';
