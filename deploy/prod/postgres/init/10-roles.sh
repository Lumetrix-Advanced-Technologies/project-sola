#!/bin/bash
# Owletly production database bootstrap (BUG-0015, D-055, security.md §3.4). Runs ONCE, as the container superuser, on
# an empty data volume (the postgres image's /docker-entrypoint-initdb.d). Passwords come from the container env
# (deploy/prod/.env, gen-secrets.sh); nothing here is a secret.
#
#   postgres            superuser: break-glass only, never used by an application
#   owletly_owner       LOGIN, owns the database and every schema it migrates; NOT superuser, no CREATEROLE/CREATEDB
#   owletly_app         NOLOGIN, NOBYPASSRLS: the runtime role every pool connection SET ROLEs to (RLS applies)
#   owletly_app_login   LOGIN, member of owletly_app only, owns nothing: OWLETLY_DATABASE_URL of api and worker
#   owletly_backup      LOGIN, pg_read_all_data + BYPASSRLS: pg_dump of every tenant's rows (read-only)
#   owletly_monitor     LOGIN, pg_monitor: postgres-exporter (plus column grants from deploy/prod/postgres/grants.sh)
#
# The extensions the migrations use are created here by the superuser, so the non-superuser owner's
# `CREATE EXTENSION IF NOT EXISTS` finds them. owletly_app exists before the first migration, so the migrator (no
# CREATEROLE) does not need to create it.
set -euo pipefail

for v in OWLETLY_DB_OWNER_PASSWORD OWLETLY_DB_APP_PASSWORD OWLETLY_DB_BACKUP_PASSWORD OWLETLY_DB_MONITOR_PASSWORD; do
  if [ -z "${!v:-}" ]; then echo "10-roles.sh: $v is not set (run deploy/prod/gen-secrets.sh)" >&2; exit 1; fi
done

psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname postgres \
  -v owner_pw="$OWLETLY_DB_OWNER_PASSWORD" -v app_pw="$OWLETLY_DB_APP_PASSWORD" \
  -v backup_pw="$OWLETLY_DB_BACKUP_PASSWORD" -v monitor_pw="$OWLETLY_DB_MONITOR_PASSWORD" <<'SQL'
CREATE ROLE owletly_owner LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD :'owner_pw';
CREATE ROLE owletly_app NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS;
CREATE ROLE owletly_app_login LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS
  IN ROLE owletly_app PASSWORD :'app_pw';
CREATE ROLE owletly_backup LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION BYPASSRLS
  IN ROLE pg_read_all_data PASSWORD :'backup_pw';
CREATE ROLE owletly_monitor LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS
  IN ROLE pg_monitor PASSWORD :'monitor_pw';
-- the migrator grants owletly_app on the schemas it creates; as a member it skips migrate.EnsureRole's GRANT
GRANT owletly_app TO owletly_owner;
-- the platform's SECURITY DEFINER helpers (payments, connect, …) are created with `SET app.bypass_rls = 'on'`; since
-- PostgreSQL 15 a NON-superuser may only put a custom parameter into a function's SET clause with this grant (found by
-- the 2026-12-07 rehearsal: in dev the migrator is a superuser and never needed it)
GRANT SET ON PARAMETER app.bypass_rls TO owletly_owner;
-- no other custom parameter goes into a function's SET clause (platform 0004_audit_prune sets owletly.audit_prune with
-- set_config in its body instead, BUG-0132). services/core/internal/modules/all TestMigrationsApplyAsNonSuperuserOwner
-- reads this file and applies every migration as an owner with exactly these grants and extensions.
-- runaway statements and lock queues end instead of piling up (security.md §2.7); a job that needs longer sets its own
ALTER ROLE owletly_app_login SET statement_timeout = '60s';
ALTER ROLE owletly_app_login SET lock_timeout = '15s';
ALTER ROLE owletly_backup SET statement_timeout = 0;
ALTER ROLE owletly_monitor SET statement_timeout = '10s';
CREATE DATABASE owletly OWNER owletly_owner;
REVOKE ALL ON DATABASE owletly FROM PUBLIC;
GRANT CONNECT ON DATABASE owletly TO owletly_app;
GRANT CONNECT ON DATABASE owletly TO owletly_backup, owletly_monitor;
SQL

psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname owletly <<'SQL'
CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS pg_trgm;
CREATE EXTENSION IF NOT EXISTS btree_gist;
CREATE EXTENSION IF NOT EXISTS pg_stat_statements;
-- nobody but the owner creates objects in public (PostgreSQL 15+ already says so; explicit for clarity)
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
SQL

echo "10-roles.sh: roles owletly_owner, owletly_app, owletly_app_login, owletly_backup, owletly_monitor and database owletly created"
