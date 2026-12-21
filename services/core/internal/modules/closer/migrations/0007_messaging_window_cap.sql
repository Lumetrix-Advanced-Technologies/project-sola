-- closer, 2026-12-05 review: messaging_window_hours is capped at Meta's 24-hour customer-service window (the schema
-- allowed up to 168). A stored layer holding a wider value would make every later write of the layer fail
-- validation, so it is brought down to 24 here (the module also ignores anything above 24 when it reads the setting).
UPDATE platform.module_settings
   SET data = jsonb_set(data, '{messaging_window_hours}', '24'::jsonb),
       version = version + 1, updated_by = 'migration:closer/0007_messaging_window_cap', updated_at = now()
 WHERE module_id = 'closer'
   AND jsonb_typeof(data -> 'messaging_window_hours') = 'number'
   AND (data ->> 'messaging_window_hours')::numeric > 24;
