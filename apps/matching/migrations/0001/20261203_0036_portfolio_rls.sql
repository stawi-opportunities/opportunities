-- Row-level security for candidate_portfolio_items (the table and its
-- columns come from portfolio.Item through AutoMigrate; gorm cannot declare
-- policies). See pkg/portfolio/repository.go.
--
-- A transaction reads and writes only the rows of the profile bound with
-- set_config('stawi.portfolio_owner', <profile id>, true). Two scopes bound
-- with set_config('stawi.portfolio_scope', ..., true) reach every row:
-- 'service' reads only (the Hire ATS view of an applicant who consented,
-- photo serving behind a signed URL, admin review); 'admin' reads and
-- updates (moderation: mark and soft-delete). Neither scope inserts or hard
-- deletes. No binding: no rows. FORCE applies the policies to the table
-- owner too; superusers and BYPASSRLS roles are never subject to RLS, so the
-- runtime role must be neither. Each setting is read once per query (scalar
-- subqueries become InitPlans). Idempotent.
ALTER TABLE candidate_portfolio_items ENABLE ROW LEVEL SECURITY;
ALTER TABLE candidate_portfolio_items FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS candidate_portfolio_items_read ON candidate_portfolio_items;
CREATE POLICY candidate_portfolio_items_read ON candidate_portfolio_items
    AS PERMISSIVE FOR SELECT TO PUBLIC
    USING (
        profile_id = (SELECT nullif(current_setting('stawi.portfolio_owner', true), ''))
        OR (SELECT coalesce(current_setting('stawi.portfolio_scope', true), '') IN ('service', 'admin'))
    );
DROP POLICY IF EXISTS candidate_portfolio_items_insert ON candidate_portfolio_items;
CREATE POLICY candidate_portfolio_items_insert ON candidate_portfolio_items
    AS PERMISSIVE FOR INSERT TO PUBLIC
    WITH CHECK (profile_id = (SELECT nullif(current_setting('stawi.portfolio_owner', true), '')));
DROP POLICY IF EXISTS candidate_portfolio_items_update ON candidate_portfolio_items;
CREATE POLICY candidate_portfolio_items_update ON candidate_portfolio_items
    AS PERMISSIVE FOR UPDATE TO PUBLIC
    USING (
        profile_id = (SELECT nullif(current_setting('stawi.portfolio_owner', true), ''))
        OR (SELECT coalesce(current_setting('stawi.portfolio_scope', true), '') = 'admin')
    )
    WITH CHECK (
        profile_id = (SELECT nullif(current_setting('stawi.portfolio_owner', true), ''))
        OR (SELECT coalesce(current_setting('stawi.portfolio_scope', true), '') = 'admin')
    );
DROP POLICY IF EXISTS candidate_portfolio_items_delete ON candidate_portfolio_items;
CREATE POLICY candidate_portfolio_items_delete ON candidate_portfolio_items
    AS PERMISSIVE FOR DELETE TO PUBLIC
    USING (profile_id = (SELECT nullif(current_setting('stawi.portfolio_owner', true), '')));
