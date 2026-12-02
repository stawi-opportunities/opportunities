-- seed_retirements (#290) for the api's crawl role: the expiry preview and
-- the closed-source release read it to tell a seed-retired source (its
-- listings drain) from an operator-paused one. The authoritative,
-- re-applied-every-setup grant list is pkg/repository/api_role_grants.go;
-- this file only covers databases set up by the migration files alone.
-- Idempotent; skipped without the role or the table.
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'opportunities_api_crawl')
       AND to_regclass('public.seed_retirements') IS NOT NULL THEN
        GRANT SELECT ON seed_retirements TO opportunities_api_crawl;
    END IF;
END
$grants$;
