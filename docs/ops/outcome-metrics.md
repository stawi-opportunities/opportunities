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
  - stores source, channel, job source, current outcome, fused verification,
    `applied_at`, first response/interview/offer timestamps, terminal outcome,
    `job_closed_at`, last event id/time/revision, and the `disputed`,
    `conflict_reason` and `provisional` flags for conflict handling;
  - stage corrections replace the current outcome without double counting;
    reached milestones keep their first timestamps. A move out of a terminal
    outcome is recorded as `correction`.
- **`application_outcome_milestones`**
  - one row per `(application_id, outcome)` milestone (unique index), with the
    fused `fused_verification`, status (`active`, `cancelled`, `retracted`),
    `disputed`/`dispute_reason`, `counted`, `cancelled_at`, occurrence bounds
    and a `version` column for optimistic compare-and-set updates.
- **`application_outcome_evidence`**
  - one row per independent source item, unique by `evidence_key`: provider +
    connection + external event id for ATS, or mailbox connection + message id
    for email; candidate reports and corrections use their stable ledger
    dedupe key;
  - stores the source evidence level (`candidate_reported`, `email_detected`,
    `email_confirmed`, `ats_reported`, or explicit `corroborated`), source
    identifiers, `active`/`retracted` status and a `version` column. Confirming
    a detected email upgrades the same row; weaker replays never lower it.

No employer-private fields (notes, scores, team comments, other applicants)
are part of either table or of the metrics response.

## Recording

`applications.OutcomeStore.Record` runs in a transaction and uses optimistic
compare-and-set on the state row's `last_event_id` (and on the milestone and
evidence `version` columns) instead of advisory or row locks. It deduplicates
by `dedupe_key` and no-ops when the outcome, verification and source are
unchanged, so retries and idempotent replays do not create duplicate metric
events. Interview/offer recordings use stable keys (`interview:<id>`,
`offer:<id>`), job closure uses `job_closed:<application_id>`.

Fusion recomputes each milestone's level from its active evidence: independent
ATS and email agreement becomes `corroborated`, two events from one family (or
two emails) never corroborate, and a weaker item never lowers a stronger level.
Different stages at different times are normal progression. ATS and email
disagreeing on the same occurrence time marks both milestones `disputed`, pauses
money/public counts, and keeps the ATS outcome as the provisional seeker stage.
An interview cancellation is its own event and removes the interview from
counted milestones unless a later interview reschedules it. A retraction is a
correction event that marks the targeted evidence retracted and recomputes the
milestone level; older events remain ledger history. Existing production
ledger rows are backfilled idempotently by migration
`20270102_0039_outcome_evidence_fusion.sql`.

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

## Public transparency snapshot

The public transparency page (`/transparency/`, `GET /transparency` on
matching) publishes a daily, suppressed aggregate of verified interviews and
hires (ATS-confirmed and two-source verified, with email-only separately
labelled), median time to interview, recorded refund rate and removed scam
listings. See [transparency.md](transparency.md) for the exact source tables,
metric definitions, k=5 suppression rules and the Trustage definition.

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
  metrics, candidate isolation, ATS+email fusion to corroborated, duplicate
  replay once, out-of-order history, weaker-after-stronger non-downgrade,
  email-only vs ATS verified counts, conflict disputed/ATS provisional,
  cancellation/reschedule and retraction recomputation.
- `apps/matching/service/http/v1/me_outcome_integration_test.go`: tracker API
  transitions for external and Stawi Hire, corrections, platform vs reported
  verification, sync replay dedupe. `me_tracker_evidence_integration_test.go`
  also covers fused milestone/evidence levels and candidate-safe conflict
  visibility.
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
