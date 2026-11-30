-- First grants of the opportunities api's own crawl-database role
-- (opportunities_api_crawl). Superseded: the full grant list lives in
-- pkg/repository/api_role_grants.go and is applied on EVERY setup run
-- (repository.Migrate), because a migration file runs once: a role created
-- after this file was applied (IF EXISTS skipped it) would otherwise never get
-- its grants. Kept, unchanged in effect, because applied files are recorded;
-- add new grants in api_role_grants.go, not here.
DO $grants$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'opportunities_api_crawl') THEN
        GRANT USAGE ON SCHEMA public TO opportunities_api_crawl;
        GRANT SELECT, INSERT, UPDATE, DELETE ON
            sources, source_recipes, crawl_runs, url_frontier, catalog_commands, crawl_settings
            TO opportunities_api_crawl;
        GRANT SELECT ON
            crawl_jobs, crawl_settings_effective, job_ingest_queue, job_ingest_events, crawl_signals
            TO opportunities_api_crawl;
        GRANT SELECT, INSERT ON admin_audit_log TO opportunities_api_crawl;
        REVOKE UPDATE, DELETE, TRUNCATE ON admin_audit_log FROM opportunities_api_crawl;
    END IF;
END
$grants$;
