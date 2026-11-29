-- catalog_commands gains reconcile_source (F26): the crawler records that a
-- source completed a full crawl; the dual-DB worker deactivates, on the
-- product database, the listings that crawl did not observe.
--
-- GORM adds the cutoff_at column (CatalogCommandRecord) but never alters an
-- existing named CHECK constraint, so the kind list is widened here.

SET LOCAL lock_timeout = '10s';

ALTER TABLE catalog_commands DROP CONSTRAINT IF EXISTS catalog_commands_kind_valid;
ALTER TABLE catalog_commands ADD CONSTRAINT catalog_commands_kind_valid
    CHECK (kind IN ('deactivate_source', 'reconcile_source'));

-- The reconcile command waits on (and counts the dead items of) its own
-- crawl: source_id + crawl_run_id over the unfinished and dead rows. Partial,
-- so it is small (processed rows are the bulk of the table) and quick to build.
CREATE INDEX IF NOT EXISTS idx_job_ingest_queue_source_run_open
    ON job_ingest_queue (source_id, crawl_run_id)
    WHERE status IN ('pending', 'retry', 'processing', 'dead');
