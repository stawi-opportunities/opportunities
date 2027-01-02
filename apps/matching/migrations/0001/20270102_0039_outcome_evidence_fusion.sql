-- Backfill per-milestone evidence rows and fused levels from the existing
-- outcome ledger. New writes maintain these tables transactionally; this
-- migration makes every pre-existing ledger milestone visible to fusion.
-- Idempotent: unique keys and ON CONFLICT DO NOTHING make the setup Job safe
-- to retry.

INSERT INTO application_outcome_milestones
  (milestone_id, candidate_id, application_id, outcome, fused_verification,
   status, disputed, dispute_reason, counted, cancelled_at,
   first_occurred_at, latest_occurred_at, version, created_at, updated_at)
SELECT
  'mig_' || md5(application_id || ':' || outcome),
  min(candidate_id),
  application_id,
  outcome,
  CASE
    WHEN bool_or(verification = 'ats_reported')
     AND bool_or(verification IN ('email_detected', 'email_confirmed'))
      THEN 'corroborated'
    ELSE COALESCE((
      SELECT CASE e2.verification
        WHEN 'corroborated' THEN 'corroborated'
        WHEN 'ats_reported' THEN 'ats_reported'
        WHEN 'platform_confirmed' THEN 'ats_reported'
        WHEN 'email_confirmed' THEN 'email_confirmed'
        WHEN 'email_detected' THEN 'email_detected'
        ELSE 'candidate_reported'
      END
      FROM application_outcome_events e2
      WHERE e2.application_id = e.application_id
        AND e2.outcome = e.outcome
      ORDER BY CASE e2.verification
        WHEN 'corroborated' THEN 5
        WHEN 'ats_reported' THEN 4
        WHEN 'platform_confirmed' THEN 4
        WHEN 'email_confirmed' THEN 3
        WHEN 'email_detected' THEN 2
        ELSE 1
      END DESC
      LIMIT 1
    ), 'candidate_reported')
  END,
  'active',
  false,
  '',
  true,
  NULL,
  min(occurred_at),
  max(occurred_at),
  0,
  now(),
  now()
FROM application_outcome_events e
WHERE outcome IS NOT NULL
  AND outcome <> ''
  AND outcome <> 'interview_cancelled'
GROUP BY application_id, outcome
ON CONFLICT (application_id, outcome) DO NOTHING;

INSERT INTO application_outcome_evidence
  (evidence_id, evidence_key, candidate_id, application_id, outcome,
   verification, source_kind, source, provider, connection_id,
   external_event_id, mailbox_connection_id, mailbox_message_id,
   source_event_id, status, occurred_at, recorded_at, updated_at, version)
SELECT
  'mig_' || event_id,
  'migrated:' || dedupe_key,
  candidate_id,
  application_id,
  outcome,
  CASE verification
    WHEN 'platform_confirmed' THEN 'ats_reported'
    WHEN 'corroborated' THEN 'corroborated'
    WHEN 'ats_reported' THEN 'ats_reported'
    WHEN 'email_confirmed' THEN 'email_confirmed'
    WHEN 'email_detected' THEN 'email_detected'
    ELSE 'candidate_reported'
  END,
  CASE
    WHEN verification IN ('corroborated', 'ats_reported', 'platform_confirmed') THEN 'ats'
    WHEN verification IN ('email_detected', 'email_confirmed') THEN 'email'
    ELSE 'candidate'
  END,
  source,
  CASE
    WHEN verification IN ('corroborated', 'ats_reported', 'platform_confirmed')
         OR source = 'stawi_hire' THEN 'stawi_hire'
    WHEN verification IN ('email_detected', 'email_confirmed') THEN 'mailbox'
    ELSE ''
  END,
  CASE
    WHEN verification IN ('corroborated', 'ats_reported', 'platform_confirmed')
         OR source = 'stawi_hire' THEN 'default'
    WHEN verification IN ('email_detected', 'email_confirmed') THEN 'default'
    ELSE ''
  END,
  CASE
    WHEN verification IN ('corroborated', 'ats_reported', 'platform_confirmed')
         OR source = 'stawi_hire' THEN dedupe_key
    ELSE ''
  END,
  CASE
    WHEN verification IN ('email_detected', 'email_confirmed') THEN 'default'
    ELSE ''
  END,
  CASE
    WHEN verification IN ('email_detected', 'email_confirmed') THEN dedupe_key
    ELSE ''
  END,
  event_id,
  'active',
  occurred_at,
  recorded_at,
  recorded_at,
  0
FROM application_outcome_events
WHERE outcome IS NOT NULL
  AND outcome <> ''
  AND outcome <> 'interview_cancelled'
ON CONFLICT (evidence_key) DO NOTHING;

UPDATE application_outcome_states s
   SET verification = m.fused_verification
  FROM application_outcome_milestones m
 WHERE m.application_id = s.application_id
   AND m.outcome = s.current_outcome
   AND s.current_outcome <> ''
   AND m.status = 'active'
   AND m.counted
   AND s.verification <> m.fused_verification;
