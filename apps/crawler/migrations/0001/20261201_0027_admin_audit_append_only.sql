-- admin_audit_log is append-only: the record of who changed what in the
-- admin surface must not be edited or removed, by the api or anyone else
-- with the table's grants. gorm has no triggers. Idempotent.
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
