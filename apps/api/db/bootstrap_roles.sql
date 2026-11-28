-- Run as the local bootstrap administrator in the target database via psql.
-- Existing roles retain their passwords. Only the migrator creates schema objects.
\set ON_ERROR_STOP on
BEGIN;
SELECT format('CREATE ROLE %I LOGIN', role_name)
FROM (VALUES ('clinicops_migrator'), ('clinicops_app')) AS roles(role_name)
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = role_name)
\gexec
GRANT CONNECT, CREATE ON DATABASE :"DBNAME" TO clinicops_migrator;
GRANT CONNECT ON DATABASE :"DBNAME" TO clinicops_app;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT USAGE, CREATE ON SCHEMA public TO clinicops_migrator;
GRANT USAGE ON SCHEMA public TO clinicops_app;
COMMIT;
