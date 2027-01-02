-- admin_audit_log is append-only in the ATS database too: moderator
-- revocations of employer verification write their audit row in the same
-- transaction as the change. gorm has no triggers. Idempotent; the same guard
-- as the crawl and product databases.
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
