-- Crawl-plane capability SQL: only what the gorm models cannot express.
-- Tables, columns, indexes and CHECK constraints come from the models
-- (repository.Models) through AutoMigrate, which runs before this file.
-- Every statement is idempotent: the setup Job re-runs it safely.

-- job_ingest_events is an append-only ledger. The guard lets exactly one
-- thing through: a DELETE of a row older than 90 days in a transaction that
-- set stawi.retention_sweep = 'on' (the crawler's retention sweep, see
-- pkg/repository/retention.go). gorm has no triggers.
CREATE OR REPLACE FUNCTION ingest_events_guard() RETURNS trigger AS $body$
BEGIN
    IF TG_OP = 'DELETE' AND current_setting('stawi.retention_sweep', true) = 'on' THEN
        -- 90 days as a fixed number of seconds, the unit the sweep uses
        -- (a calendar interval shifts by an hour across DST time zones).
        IF OLD.occurred_at < now() - interval '7776000 seconds' THEN
            RETURN OLD;
        END IF;
    END IF;
    RAISE EXCEPTION '% is append-only: % is not allowed', TG_TABLE_NAME, TG_OP;
END;
$body$ LANGUAGE plpgsql;

CREATE OR REPLACE TRIGGER job_ingest_events_append_only
    BEFORE UPDATE OR DELETE ON job_ingest_events
    FOR EACH ROW EXECUTE FUNCTION ingest_events_guard();
CREATE OR REPLACE TRIGGER job_ingest_events_no_truncate
    BEFORE TRUNCATE ON job_ingest_events
    FOR EACH STATEMENT EXECUTE FUNCTION ingest_events_guard();

-- crawl_signals: 7-day per-source crawl health, read by the scheduler and
-- the sources admin API, refreshed by refresh_crawl_signals(). gorm has no
-- materialized views.
CREATE MATERIALIZED VIEW IF NOT EXISTS crawl_signals AS
WITH crawls AS (
    SELECT source_id, count(*) FILTER (WHERE started_at >= now()-interval '7 days') AS crawls_7d
    FROM crawl_jobs GROUP BY source_id
), queued AS (
    SELECT source_id,
           count(*) FILTER (WHERE created_at >= now()-interval '7 days') AS variants_7d,
           count(*) FILTER (WHERE created_at >= now()-interval '7 days' AND status='processed') AS accepted_7d,
           max(created_at) FILTER (WHERE created_at >= now()-interval '7 days') AS last_new_variant_at
    FROM job_ingest_queue GROUP BY source_id
), rejected AS (
    SELECT source_id, count(*) AS rejected_7d FROM job_ingest_events
    WHERE event_type='rejected' AND occurred_at >= now()-interval '7 days' GROUP BY source_id
)
SELECT s.id AS source_id, COALESCE(c.crawls_7d,0) AS crawls_7d,
       COALESCE(q.variants_7d,0) AS variants_7d, COALESCE(q.accepted_7d,0) AS accepted_7d,
       COALESCE(r.rejected_7d,0) AS rejected_7d, q.last_new_variant_at
FROM sources s LEFT JOIN crawls c ON c.source_id=s.id
LEFT JOIN queued q ON q.source_id=s.id LEFT JOIN rejected r ON r.source_id=s.id;
-- REFRESH ... CONCURRENTLY needs a unique index on the view.
CREATE UNIQUE INDEX IF NOT EXISTS crawl_signals_source_id_idx ON crawl_signals (source_id);
CREATE OR REPLACE FUNCTION refresh_crawl_signals() RETURNS void LANGUAGE sql AS $body$
            REFRESH MATERIALIZED VIEW CONCURRENTLY crawl_signals
        $body$;
