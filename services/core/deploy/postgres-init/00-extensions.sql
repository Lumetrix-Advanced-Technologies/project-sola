-- Owletly dev/test database bootstrap. Runs once, on first start of an empty volume
-- (mounted into /docker-entrypoint-initdb.d by the root docker-compose.yml).
--
-- Extensions are created in template1 as well so every database created later
-- (e.g. throw-away test databases made by testkit.NewDB) inherits them.

\connect template1
CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS pg_trgm;

\connect owletly
CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- Runtime role used by owletly-core after connecting (SET ROLE owletly_app).
-- The migration runner also creates it idempotently; doing it here too keeps
-- a fresh volume usable by tools that connect before the first migration.
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'owletly_app') THEN
    CREATE ROLE owletly_app NOLOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE;
  END IF;
END $$;
GRANT owletly_app TO owletly;
