-- owletly sales 0012 (2026-12-25, beta D5; D-746, D-1685, D-1693): training provenance and consent on orders.
-- Forward-only.
--
-- provenance is where the order's content came from (contracts.OrderProvenance): the platform of a connected channel it
-- was imported from (shopify, daraz, woocommerce, ...; 'marketplace' without the reference), 'meta' or 'whatsapp' for
-- an order taken in a Meta conversation or live session, else 'owletly' (web, checkout links, POS, manual). It is not
-- the `source` jsonb (where the order was taken: conversation, live session, checkout link, marketplace reference).
-- training_consent is 'never' for anything not first-party, 'withheld' for a first-party order taken while the workspace
-- had not opted in, 'granted' when it had (closer's flag closer.training_opt_in and the owner's consent row in
-- closer.training_consents, asked through contracts.TrainingPolicy). The defaults fail closed; the CHECK keeps consent off every platform order.
--
-- Backfill: nobody can have opted in before this release, so every first-party order is 'withheld' and every
-- platform order 'never' (D-746). The SQL mirrors contracts.OrderProvenance.
ALTER TABLE sales.orders
  ADD COLUMN provenance text NOT NULL DEFAULT 'unknown' CHECK (provenance ~ '^[a-z][a-z0-9_:.-]{0,60}$'),
  ADD COLUMN training_consent text NOT NULL DEFAULT 'never' CHECK (training_consent IN ('never','withheld','granted'));

SET LOCAL app.bypass_rls = 'on'; -- the backfill touches every tenant (RLS is forced, also for the table owner)
UPDATE sales.orders
   SET provenance = CASE
         WHEN jsonb_typeof(source -> 'marketplace') = 'object' THEN
           CASE WHEN coalesce(source #>> '{marketplace,platform}', '') ~ '^[a-z][a-z0-9_]{1,40}$' THEN source #>> '{marketplace,platform}'
                ELSE 'marketplace' END
         WHEN channel = 'marketplace' THEN 'marketplace'
         WHEN channel IN ('messenger','instagram','live_stream') THEN 'meta'
         WHEN channel = 'whatsapp' THEN 'whatsapp'
         ELSE 'owletly' END;
UPDATE sales.orders SET training_consent = 'withheld' WHERE provenance = 'owletly';

ALTER TABLE sales.orders
  ADD CONSTRAINT orders_training_first_party CHECK ((provenance = 'owletly') = (training_consent <> 'never'));
-- the export reads consented first-party orders per workspace in time order (contracts.TrainingSource)
CREATE INDEX orders_training_idx ON sales.orders (tenant_id, created_at, id) WHERE training_consent = 'granted';
COMMENT ON COLUMN sales.orders.provenance IS 'Where the order came from for the training programme (beta D5): owletly, meta, whatsapp, or the platform it was imported from. Not the source jsonb.';
COMMENT ON COLUMN sales.orders.training_consent IS 'never (not first-party) | withheld | granted (the workspace had opted in to closer.training_opt_in when the order was taken).';
