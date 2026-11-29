-- Product capability SQL: only what the gorm models cannot express.
-- Tables, columns (including the pgvector and generated search_tsv
-- columns), indexes (including HNSW and partial ones) and CHECK constraints
-- come from the models (migrate.Models) through AutoMigrate, which runs
-- before this file. Every statement is idempotent: the setup Job re-runs it.

-- The event tables are append-only ledgers. gorm has no triggers.
CREATE OR REPLACE FUNCTION append_only_guard() RETURNS trigger AS $body$
            BEGIN
                RAISE EXCEPTION '% is append-only: % is not allowed', TG_TABLE_NAME, TG_OP;
            END;
            $body$ LANGUAGE plpgsql;

CREATE OR REPLACE TRIGGER candidate_match_events_append_only
    BEFORE UPDATE OR DELETE ON candidate_match_events
    FOR EACH ROW EXECUTE FUNCTION append_only_guard();
CREATE OR REPLACE TRIGGER candidate_match_events_no_truncate
    BEFORE TRUNCATE ON candidate_match_events
    FOR EACH STATEMENT EXECUTE FUNCTION append_only_guard();
CREATE OR REPLACE TRIGGER application_events_append_only
    BEFORE UPDATE OR DELETE ON application_events
    FOR EACH ROW EXECUTE FUNCTION append_only_guard();
CREATE OR REPLACE TRIGGER application_events_no_truncate
    BEFORE TRUNCATE ON application_events
    FOR EACH STATEMENT EXECUTE FUNCTION append_only_guard();
CREATE OR REPLACE TRIGGER engagement_events_append_only
    BEFORE UPDATE OR DELETE ON engagement_events
    FOR EACH ROW EXECUTE FUNCTION append_only_guard();
CREATE OR REPLACE TRIGGER engagement_events_no_truncate
    BEFORE TRUNCATE ON engagement_events
    FOR EACH STATEMENT EXECUTE FUNCTION append_only_guard();
CREATE OR REPLACE TRIGGER match_run_events_append_only
    BEFORE UPDATE OR DELETE ON match_run_events
    FOR EACH ROW EXECUTE FUNCTION append_only_guard();
CREATE OR REPLACE TRIGGER match_run_events_no_truncate
    BEFORE TRUNCATE ON match_run_events
    FOR EACH STATEMENT EXECUTE FUNCTION append_only_guard();

-- Optional BM25 ranking for the jobs API (lakebase_text, Neon Lakebase
-- Search only). The index uses a custom access method gorm cannot declare;
-- without the extension the API ranks with ts_rank on search_tsv.
DO $mig$
BEGIN
  BEGIN
    EXECUTE 'CREATE EXTENSION IF NOT EXISTS lakebase_text';
    IF to_regclass('public.opportunities_search_bm25') IS NULL THEN
      EXECUTE 'CREATE INDEX opportunities_search_bm25 ON opportunities
                 USING lakebase_bm25 (search_tsv) WITH (default_limit = 50)';
    END IF;
  EXCEPTION WHEN others THEN
    RAISE NOTICE 'lakebase_text BM25 index skipped: %', SQLERRM;
  END;
END
$mig$;
