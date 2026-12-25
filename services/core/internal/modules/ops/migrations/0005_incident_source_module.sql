-- owletly ops 0005: an incident a module opened through the Incidents port (public beta C7, contracts.Incidents).
--
-- The autopilot's anomaly stop (module pilot) pauses an action and opens an ops incident for the operators to look
-- at; ops.incident_meta records it with source 'module' (the incident's module_id names the module). Opening goes
-- through ops' own code (audited ops.incident.opened, the ops.incident.opened event), never a module writing
-- platform.incidents itself.
ALTER TABLE ops.incident_meta DROP CONSTRAINT incident_meta_source_check;
ALTER TABLE ops.incident_meta ADD CONSTRAINT incident_meta_source_check
  CHECK (source IN ('manual', 'kill_switch', 'seed', 'module'));
