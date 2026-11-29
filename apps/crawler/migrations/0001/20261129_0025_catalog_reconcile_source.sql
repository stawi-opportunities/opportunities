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

