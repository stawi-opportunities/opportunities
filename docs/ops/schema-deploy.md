# Schema deploys: preconditions

The schema comes from the gorm models (AutoMigrate) plus one capability SQL
file per database; `tests/schema` pins what a fresh database gets. On an
existing database, AutoMigrate creates any model index that is missing, and
it does so without CONCURRENTLY. On a large live table such as
`opportunities`, `job_ingest_queue` or `job_ingest_events`, that blocks writes
for the whole build.

## Before the release after v8.1.8 (frame v3.0.5, schema from models)

1. Deploy only after **v8.1.8's matching setup Job has completed**. It builds
   the indexes the models now declare; until it has, they may be missing.
2. Run these read-only checks on **both** prod databases. Each must return
   no rows:

   ```sh
   scripts/schema-precheck-sql.sh crawl   | psql "$CRAWL_DATABASE_URL"
   scripts/schema-precheck-sql.sh product | psql "$PRODUCT_DATABASE_URL"
   ```

   The script prints:
   - `SELECT name FROM migrations WHERE applied_at IS NULL`, which finds
     pending migrations;
   - a query listing every index name in `tests/schema/testdata/<db>.schema`
     that is absent from `pg_indexes`.

   If an index is missing, build it by hand with `CREATE INDEX CONCURRENTLY`,
   using the definition from the recorded schema, before deploying.
3. Then run the setup Jobs and roll the apps.

Apply the same check to any later release that adds an index to a model of a
large table.
