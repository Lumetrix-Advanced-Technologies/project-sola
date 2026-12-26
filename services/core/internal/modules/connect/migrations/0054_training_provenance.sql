-- owletly connect 0054 (2026-12-25, beta D5; D-746, D-1685, D-1693): training provenance and consent on AI listing
-- drafts. Forward-only.
--
-- provenance is where the draft's content came from (contracts.ListingDraftProvenance): the platform its product's
-- facts were imported from (a product created from a channel listing, match_method 'created'; a product of a connection
-- whose catalog the channel leads, catalog_source 'channel'; a supplier offer, product attribute "source"), else
-- 'model:<writer>' when a model Owletly does not run wrote it (CF-06: never trained on another model's output), else
-- 'owletly' (Owletly's templates or its self-hosted model writing from the merchant's own product). training_consent
-- is 'never' for anything not first-party, 'withheld' for a first-party draft written while the workspace had not
-- opted in, 'granted' when it had (closer's flag closer.training_opt_in and the owner's consent row in closer.training_consents). Consent is written
-- once with the draft and never re-derived, so a draft written before this release can never be consented.
--
-- Backfill (platform → never, D-746), failing closed: a draft written before this release is labelled with the
-- platform of a listing link on its product itself when there is one, else 'model:<writer>' when a model Owletly does
-- not run wrote it, else 'unknown'. It is never labelled 'owletly': the Go rule (connect/training.go productPlatform)
-- also follows the links on the product's variants and the supplier attribute, and both live in stock's schema, which
-- a connect migration does not read. So no historic draft can pass as first-party; none could ever be consented
-- anyway (consent is written once, and nobody had opted in before this release).
ALTER TABLE connect.listing_drafts
  ADD COLUMN provenance text NOT NULL DEFAULT 'unknown' CHECK (provenance ~ '^[a-z][a-z0-9_:.-]{0,60}$'),
  ADD COLUMN training_consent text NOT NULL DEFAULT 'never' CHECK (training_consent IN ('never','withheld','granted'));

SET LOCAL app.bypass_rls = 'on'; -- the backfill touches every tenant (RLS is forced, also for the table owner)
UPDATE connect.listing_drafts d
   SET provenance = coalesce(
         (SELECT c.platform FROM connect.listing_links l JOIN connect.connections c ON c.id = l.connection_id
           WHERE l.tenant_id = d.tenant_id AND l.product_id = d.product_id
             AND (l.match_method = 'created' OR coalesce(c.settings->>'catalog_source', 'owletly') = 'channel')
           ORDER BY l.created_at LIMIT 1),
         CASE WHEN d.provider IN ('template','core-template','core-heuristic','closer','selfhosted','human') THEN 'unknown'
              WHEN d.provider ~ '^[a-z0-9_.-]{1,50}$' THEN 'model:' || d.provider
              ELSE 'model:unknown' END);

ALTER TABLE connect.listing_drafts
  ADD CONSTRAINT listing_drafts_training_first_party CHECK ((provenance = 'owletly') = (training_consent <> 'never'));
-- the export reads consented first-party drafts per workspace in time order (contracts.TrainingSource)
CREATE INDEX listing_drafts_training_idx ON connect.listing_drafts (tenant_id, created_at, id) WHERE training_consent = 'granted';
