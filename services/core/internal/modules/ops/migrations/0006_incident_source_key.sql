-- owletly ops 0006: a module's incident is opened once per caller key (public beta C7, contracts.Incidents).
--
-- A module that opens an incident from a job (the autopilot's anomaly stop) passes a key; a retry of that job after
-- the incident was opened finds the same incident instead of opening a second one. source_key is the module and the
-- caller's key ("pilot:anomaly:<policy>:<pause>"); NULL for an operator's, a kill switch's or a seed's incident.
ALTER TABLE ops.incident_meta ADD COLUMN source_key text CHECK (source_key IS NULL OR length(source_key) <= 300);
CREATE UNIQUE INDEX incident_meta_source_key_idx ON ops.incident_meta (source_key) WHERE source_key IS NOT NULL;
