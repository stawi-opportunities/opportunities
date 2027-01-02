# Application outcome metrics pipeline

Stawi CV records candidate-side application outcomes as a durable, idempotent
event ledger plus a one-row-per-application projection. It sits beside the
existing unified tracker (`applications`, `application_events`) and adds only
two tables.

## Schema

- **`application_outcome_events`** (`pkg/applications/outcome_models.go`)
  - append-only outcome/milestone ledger with unique `dedupe_key`;
  - fields: `candidate_id`, `application_id`, `event_type`, `outcome`,
    `previous_outcome`, `verification`, `source`, `channel`, `job_source`,
    `actor`, `occurred_at`, `recorded_at`, minimal JSON `data`.
  - event types: `applied`, `stage_changed`, `correction`,
    `interview_recorded`, `offer_recorded`, `outcome_recorded`,
    `employer_milestone`, `job_closed`.
  - outcomes: `applied`, `in_review`, `interview`, `offer`, `hired`,
    `not_selected`, `withdrawn`, plus the job-closure marker `job_closed`.
  - verification: the five evidence levels `candidate_reported`,
    `email_detected`, `email_confirmed`, `ats_reported` (authenticated Stawi
    Hire or connected ATS milestone) and `corroborated` (independent ATS and
    email agreement). Legacy `platform_confirmed` values are normalized and
    migrated to `ats_reported`.
- **`application_outcome_states`**
  - one row per `application_id`, updated in place by the recorder;
  - stores source, channel, job source, current outcome, verification,
    `applied_at`, first response/interview/offer timestamps, terminal outcome,
    `job_closed_at`, and last event id/time.
  - stage corrections replace the current outcome without double counting;
    reached milestones keep their first timestamps. A move out of a terminal
    outcome is recorded as `correction`.

No employer-private fields (notes, scores, team comments, other applicants)
are part of either table or of the metrics response.

## Recording

`applications.OutcomeStore.Record` runs in a transaction and uses optimistic
compare-and-set on the state row's `last_event_id` instead of advisory or row
locks. It deduplicates by `dedupe_key` and no-ops when the outcome,
verification and source are unchanged, so retries and idempotent replays do not
create duplicate metric events. Interview/offer recordings use stable keys
(`interview:<id>`, `offer:<id>`), job closure uses `job_closed:<application_id>`

Hook points:

- external application created/confirmed and candidate stage corrections
  (`pkg/applications`, `me_tracker.go`, legacy `me_applications.go`);
- Stawi Hire candidate-visible milestones synced during tracker list
  (`syncHireApplications`, `ats_reported`);
- email insight linked interviews, offers and rejections
  (`emailinsight/worker.go`, `emailinsight/service.go`, `email_detected` or
  `email_confirmed`);
- candidate-recorded interviews and offers (`me_tracker_followup.go`);
- job closure sweep (`pkg/reminders/closure.go`) records `job_closed` and sets
  `job_closed_at` without changing the current outcome;
- auto-apply internal submission (`AutoApplyInternalSubmitter`) records
  `applied` as `ats_reported` via the Stawi Hire apply contract.

## Metrics query and admin endpoint

`applications.OutcomeStore.Metrics(ctx, since, until)` aggregates the state
table in Go and returns:

- window (`days`, `since`, `until`);
- funnel counts: applications, applied, response, interview, offer, hired,
  job_closed (reached-at-least-once milestones plus current hired);
- current outcomes and verified-vs-reported counts;
- conversion rates: response, interview, offer, hire, verified hire, reported
  hire (over applied applications);
- time-to-response and time-to-interview (samples, average days, median days);
- per-source summaries (`external`, `stawi_hire`) and flat breakdown rows by
  `(source, outcome, verification)`.

Admin endpoint (existing `RequireAdmin` pattern):

```http
GET /_admin/applications/outcomes/metrics?days=30
```

`days` must be `1..365`, default `30`. Response contains aggregates only: no
candidate identifiers, application ids, employer notes or per-person rows.

## Privacy, ownership and account lifecycle

- Candidate tracker reads/writes keep their existing ownership checks
  (`candidate_id = authenticated profile`). The admin endpoint is admin-gated
  and returns only aggregate counters.
- Account export includes `application_outcome_events` and
  `application_outcome_states`.
- Account delete hard-deletes both tables for the seeker (alongside existing
  tracker children); aggregate query counts then naturally drop the deleted
  candidate.

## Tests

- `pkg/applications/outcome_integration_test.go`: idempotent events, duplicate
  retries, stage transitions, terminal correction without double counting,
  job closure marker, source/verification breakdown, conversion rates and time
  metrics, candidate isolation.
- `apps/matching/service/http/v1/me_outcome_integration_test.go`: tracker API
  transitions for external and Stawi Hire, corrections, platform vs reported
  verification, sync replay dedupe.
- `apps/matching/service/admin/v1/outcomes_test.go`: admin handler auth-side
  query parsing, aggregate payload, error mapping.
- `pkg/reminders/closure_integration_test.go`: closure sweep records one
  idempotent `job_closed` outcome event and state marker.
- `apps/matching/service/http/v1/me_account_integration_test.go`: export
  includes and delete removes outcome rows for the seeker only.

## Limitations / follow-ups

- External placements remain candidate-reported unless a future integration
  verifies them; reporting keeps verified and self-reported separate.
- Aggregates are computed from the projection in application code; if volume
  grows, the query can move to SQL rollups/materialised views without changing
  the event contract.
- Time metrics measure candidate-visible / recorded transitions, not employer
  internal timestamps (which never cross the boundary).
