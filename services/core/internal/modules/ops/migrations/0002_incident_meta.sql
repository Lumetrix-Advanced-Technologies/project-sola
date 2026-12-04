-- owletly ops 0002: control-plane metadata the platform tables do not carry.
--
-- ops.incident_meta annotates platform.incidents rows (one row per incident ops
-- touched): whether the incident is a DRAFT auto-opened by a kill switch
-- (setting auto_incident_on_kill_switch) and which switch opened it, so the
-- release can append to the same incident's timeline.
--
-- Not a tenant-owned table: incidents are platform records (tenant optional),
-- read and written only by ops inside db.InPlatformTx. target_tenant_id is the
-- tenant of a per-tenant kill switch (NULL = global switch / no switch).
CREATE TABLE ops.incident_meta (
  incident_id        uuid PRIMARY KEY REFERENCES platform.incidents(id) ON DELETE CASCADE,
  draft              boolean     NOT NULL DEFAULT false,
  source             text        NOT NULL DEFAULT 'manual' CHECK (source IN ('manual', 'kill_switch', 'seed')),
  kill_switch_module text        NOT NULL DEFAULT '',
  target_tenant_id   uuid        REFERENCES platform.tenants(id) ON DELETE SET NULL,
  created_at         timestamptz NOT NULL,
  updated_at         timestamptz NOT NULL
);
CREATE INDEX incident_meta_kill_switch_idx ON ops.incident_meta (kill_switch_module, target_tenant_id)
  WHERE kill_switch_module <> '';
CREATE INDEX incident_meta_draft_idx ON ops.incident_meta (incident_id) WHERE draft;
