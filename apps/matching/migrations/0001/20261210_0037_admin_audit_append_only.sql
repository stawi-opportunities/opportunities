-- admin_audit_log is append-only in the product database too: the setup
-- Job's catalog repairs (pkg/catalogquality) record their before and after
-- values here, beside the rows they change. gorm has no triggers.
-- Idempotent; the same guard as the crawl database's
-- (apps/crawler/migrations/0001/20261201_0027_admin_audit_append_only.sql).
CREATE OR REPLACE FUNCTION admin_audit_log_guard() RETURNS trigger AS $body$
BEGIN
    RAISE EXCEPTION '% is append-only: % is not allowed', TG_TABLE_NAME, TG_OP;
END;
$body$ LANGUAGE plpgsql;

CREATE OR REPLACE TRIGGER admin_audit_log_append_only
    BEFORE UPDATE OR DELETE ON admin_audit_log
    FOR EACH ROW EXECUTE FUNCTION admin_audit_log_guard();
CREATE OR REPLACE TRIGGER admin_audit_log_no_truncate
    BEFORE TRUNCATE ON admin_audit_log
    FOR EACH STATEMENT EXECUTE FUNCTION admin_audit_log_guard();
