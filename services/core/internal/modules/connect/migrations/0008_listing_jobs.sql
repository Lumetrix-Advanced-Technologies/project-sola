-- owletly connect 0008 (follow-up 2026-12-04): the AI listing writer as a job. Generating drafts for several products
-- (or with an LLM) runs in the background with progress the console polls; one product with the deterministic
-- writer stays synchronous. Progress is saved after every product, so a retried job resumes where it stopped.
CREATE TABLE connect.listing_jobs (
  id               uuid PRIMARY KEY,
  tenant_id        uuid NOT NULL REFERENCES platform.tenants(id),
  status           text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','succeeded','partial','failed')),
  product_ids      uuid[] NOT NULL CHECK (cardinality(product_ids) BETWEEN 1 AND 50),
  connection_ids   uuid[] NOT NULL CHECK (cardinality(connection_ids) BETWEEN 1 AND 20),
  languages        text[] NOT NULL,
  tone             text NOT NULL DEFAULT '' CHECK (tone IN ('','neutral','friendly','premium')),
  total            int NOT NULL CHECK (total >= 1),
  done             int NOT NULL DEFAULT 0 CHECK (done >= 0),
  failed           int NOT NULL DEFAULT 0 CHECK (failed >= 0),
  drafts           int NOT NULL DEFAULT 0 CHECK (drafts >= 0),
  done_product_ids uuid[] NOT NULL DEFAULT '{}', -- finished products (written or failed): a retry skips them
  errors           jsonb NOT NULL DEFAULT '[]'::jsonb CHECK (jsonb_typeof(errors) = 'array'), -- [{product_id, code, message}]
  provider         text NOT NULL DEFAULT '',
  created_by       text NOT NULL DEFAULT '' CHECK (length(created_by) <= 200),
  created_at       timestamptz NOT NULL,
  started_at       timestamptz,
  finished_at      timestamptz,
  updated_at       timestamptz NOT NULL
);
CREATE INDEX listing_jobs_tenant_idx ON connect.listing_jobs (tenant_id, created_at DESC);
SELECT platform.enable_tenant_rls('connect.listing_jobs');
COMMENT ON TABLE connect.listing_jobs IS 'AI listing writer jobs: products × connections × languages drafted in the background, with progress';
