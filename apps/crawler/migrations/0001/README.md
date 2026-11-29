# Crawl database (crawler setup Job)

The gorm models in `repository.Models()` own the crawl-plane schema: tables,
columns, indexes (including partial indexes) and CHECK constraints. A fresh
database sets itself up from them through AutoMigrate.

This directory's SQL runs after AutoMigrate and holds only what gorm cannot
express: the append-only guard on `job_ingest_events` and the `crawl_signals`
materialized view with its refresh function. `tests/schema` pins the
resulting schema.

The product catalog (`opportunities`, candidates, matching) is not here; it
migrates via `apps/matching`.
