-- The opportunities api's own crawl-database role (opportunities_api_crawl,
-- provisioned by the deployment) gets exactly what the admin surface needs.
-- It owns nothing: the migration role owns every table, so the api can
-- neither drop the append-only trigger on admin_audit_log nor change or
-- delete its rows (INSERT and SELECT only there). Skipped where the role
-- does not exist (dev, tests). Idempotent. A table added later needs its
-- grant added here.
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
