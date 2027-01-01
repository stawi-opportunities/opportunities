-- Map the legacy platform_confirmed verification value to the ats_reported
-- evidence level on both outcome tables. The recorder also normalizes legacy
-- input on read/write, so this backfill is idempotent and safe to re-run.
UPDATE application_outcome_events
   SET verification = 'ats_reported'
 WHERE verification = 'platform_confirmed';

UPDATE application_outcome_states
   SET verification = 'ats_reported'
 WHERE verification = 'platform_confirmed';
