-- Row-level security for candidate_match_feedback (the table and its
-- columns come from matching.MatchFeedbackRecord through AutoMigrate; gorm
-- cannot declare policies). See pkg/matching/feedback.go.
--
-- A transaction reads and writes only the rows of the candidate bound with
-- set_config('stawi.feedback_candidate', <id>, true). The service scope
-- (set_config('stawi.feedback_scope', 'service', true)) reads every row for
-- aggregates and the eval export and can write, change or delete none: only
-- the SELECT policy admits it (WITH CHECK never applies to DELETE, so the
-- write policies are separate). Neither setting: no rows. FORCE applies the
-- policies to the table owner too; superusers and BYPASSRLS roles are never
-- subject to RLS, so the runtime role must be neither for them to bind (the
-- queries also filter by candidate_id themselves). Each setting is read once
-- per query (scalar subqueries become InitPlans). Idempotent.
ALTER TABLE candidate_match_feedback ENABLE ROW LEVEL SECURITY;
ALTER TABLE candidate_match_feedback FORCE ROW LEVEL SECURITY;
DROP POLICY IF EXISTS candidate_match_feedback_read ON candidate_match_feedback;
CREATE POLICY candidate_match_feedback_read ON candidate_match_feedback
    AS PERMISSIVE FOR SELECT TO PUBLIC
    USING (
        candidate_id = (SELECT nullif(current_setting('stawi.feedback_candidate', true), ''))
        OR (SELECT coalesce(current_setting('stawi.feedback_scope', true), '') = 'service')
    );
DROP POLICY IF EXISTS candidate_match_feedback_insert ON candidate_match_feedback;
CREATE POLICY candidate_match_feedback_insert ON candidate_match_feedback
    AS PERMISSIVE FOR INSERT TO PUBLIC
    WITH CHECK (candidate_id = (SELECT nullif(current_setting('stawi.feedback_candidate', true), '')));
DROP POLICY IF EXISTS candidate_match_feedback_update ON candidate_match_feedback;
CREATE POLICY candidate_match_feedback_update ON candidate_match_feedback
    AS PERMISSIVE FOR UPDATE TO PUBLIC
    USING (candidate_id = (SELECT nullif(current_setting('stawi.feedback_candidate', true), '')))
    WITH CHECK (candidate_id = (SELECT nullif(current_setting('stawi.feedback_candidate', true), '')));
DROP POLICY IF EXISTS candidate_match_feedback_delete ON candidate_match_feedback;
CREATE POLICY candidate_match_feedback_delete ON candidate_match_feedback
    AS PERMISSIVE FOR DELETE TO PUBLIC
    USING (candidate_id = (SELECT nullif(current_setting('stawi.feedback_candidate', true), '')));
