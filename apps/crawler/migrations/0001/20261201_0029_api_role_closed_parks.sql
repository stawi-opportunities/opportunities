-- closed_source_parks (#275) for the api's crawl role: list and release
-- parked closed sources. The authoritative, re-applied-every-setup grant list
-- is pkg/repository/api_role_grants.go; this file only covers databases set
-- up by the migration files alone. Idempotent; skipped without the role.
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'opportunities_api_crawl') THEN
        GRANT SELECT, UPDATE ON closed_source_parks TO opportunities_api_crawl;
    END IF;
END
$grants$;
