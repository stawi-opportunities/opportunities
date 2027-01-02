# Candidate tracker reminders, closure sweep and LLM follow-up drafts

This document covers the Stawi CV candidate-side reminder delivery outbox, the
job-closure sweep and grounded follow-up draft generation. All of it lives in
`apps/matching` and the product database; no new transport or deployment is
introduced.

## Reminder delivery outbox

Reminder rows in `application_reminders` are scheduled transactionally with a
row in `application_notification_outbox` (`pkg/applications/outbox.go`). The
outbox is also the delivery queue for one job-closure notification per active
tracked application.

- **Kinds:** `reminder_due`, `interview_reminder`, `interview_invite`,
  `job_closed`.
- **Idempotency:** `dedupe_key` is unique. Reminder keys include the reminder id
  and its due time (`reminder:<id>:<micros>`); snoozing/rescheduling supersedes
  the old row and queues a new occurrence. Job closure uses
  `job_closed:<application_id>`. Interview invitation notices use
  `interview_invite:<application_id>:at:<event_time_micros>` when the signal
  stores an interview time, falling back to the signal thread or signal id.
  Duplicate detection replays and the same event time collapse to one row; a
  rescheduled time is a new revision.
- **Interview invitation notices:** when `pkg/emailinsight` stores a linked
  `interview_invite` or `interview_change` signal for an active application, it
  enqueues one `interview_invite` row with a payload of ids only
  (`application_id`, `signal_id`). At delivery the worker reloads the signal
  and renders `template.opportunities.interview.invite` with the stored
  `event_time` (shown in UTC), `location` when present, a meeting link only when
  it validates as `http`/`https` without credentials, and the tracker deep
  link. The raw email body, excerpt, sender address and tokens never enter the
  payload or notification copy.
- **Retry/backoff:** a failed Notification Service send returns to `pending`
  with `next_attempt_at = now + jittered exponential backoff` (base 1m, cap 1h)
  and `attempts + 1`. After `REMINDER_DELIVERY_MAX_ATTEMPTS` the row becomes
  terminal `failed` (`attempts_exhausted`) and is never retried again.
- **Terminal suppression:** `suppressed` rows are never retried. Outcome records
  why: `opted_out`, `done`/`dismissed`/`cancelled`, `application_terminal`,
  `job_closed`, `interview_cancelled`/`interview_completed`, `interview_passed`,
  `reminder_rescheduled`, `already_notified`, `no_recipient`, and for interview
  invitation notices `signal_ignored`, `signal_superseded`, `signal_corrected`,
  `signal_missing`, `signal_mismatch`, `mailbox_paused`, `mailbox_disconnected`,
  `candidate_mismatch`, etc.
- **Eligibility re-checked at delivery:** follow-up and interview opt-ins,
  reminder status/due time, interview status/schedule, application terminal and
  closed states, snooze/done/dismiss/response states, and for interview
  invitation notices the signal's current status, application ownership, event
  time not passed, and the mailbox watch still active.
- **Quiet hours:** reminder, interview and interview-invitation deliveries due
  inside the configured local quiet window are deferred to its end without
  consuming an attempt. Job-closed status notices are transactional and skip
  quiet hours.
- **Multi-replica safety:** `ClaimDue` leases rows with `FOR UPDATE SKIP LOCKED`
  and a conditional `pending -> sending` transition; workers renew leases and
  only the lease holder can mark a row sent/failed/suppressed.
- **Self-healing:** each pass also enqueues due pending reminders missing their
  current outbox occurrence.
- **Cleanup:** settled rows (`sent`, `failed`, `suppressed`) older than
  `REMINDER_DELIVERY_RETENTION` are deleted after each endpoint pass.
- **Disabled Notification Service:** when `NOTIFICATION_SERVICE_URI` is empty
  the matching service still boots and reminder APIs still work; the delivery
  endpoint is not registered, rows stay `pending`, and nothing loops or errors.
- **Scheduling:** Trustage `definitions/trustage/candidates-reminder-delivery.json`
  POSTs `/_admin/applications/reminders/deliver` every minute, so matching no
  longer runs an in-process reminder-delivery loop.

The worker sends through the existing platform client
(`notificationv1connect.NotificationServiceClient`, `Send` RPC) using the
`notify.Send` template helper. Links point to the Stawi CV tracker section and
carry `application`, `reminder` and `interview` ids as query parameters under
`/dashboard/?...#applications`.

### Configuration (`apps/matching`)

| Env | Default | Purpose |
|---|---|---|
| `REMINDER_DELIVERY_ENABLED` | `true` | Enables the Trustage delivery endpoint when notification is configured. |
| `REMINDER_DELIVERY_INTERVAL` | `1m` | Legacy in-process loop interval; Trustage schedule controls endpoint cadence. |
| `REMINDER_DELIVERY_LEASE` | `2m` | Row claim lease. |
| `REMINDER_DELIVERY_BATCH` | `50` | Max rows claimed per pass. |
| `REMINDER_DELIVERY_MAX_ATTEMPTS` | `8` | Attempts before a row is terminal failed. |
| `REMINDER_DELIVERY_RETRY_BASE` | `1m` | Exponential backoff base. |
| `REMINDER_DELIVERY_RETRY_CAP` | `1h` | Backoff cap. |
| `REMINDER_DELIVERY_RETENTION` | `720h` | Retention of settled outbox rows. |
| `REMINDER_QUIET_START_HOUR` | `20` | Quiet window start (local hour, 0–23). |
| `REMINDER_QUIET_END_HOUR` | `8` | Quiet window end (local hour, 0–23). Equal start/end disables quiet hours. |
| `REMINDER_QUIET_TIMEZONE` | `UTC` | Default zone for follow-up reminders; interview reminders use the interview's IANA timezone when set. |
| `MESSAGE_TEMPLATE_REMINDER_DUE` | `template.opportunities.reminder.due` | Follow-up reminder template. |
| `MESSAGE_TEMPLATE_INTERVIEW_REMINDER` | `template.opportunities.interview.reminder` | Pre-interview reminder template. |
| `MESSAGE_TEMPLATE_INTERVIEW_INVITE` | `template.opportunities.interview.invite` | Connected-email interview invitation notice template. |
| `MESSAGE_TEMPLATE_JOB_CLOSED` | `template.opportunities.job.closed` | Job-closure notice template. |

Templates are in `pkg/notify/catalog.go` and are synced by the matching
setup/migrate Job when `NOTIFICATION_SERVICE_URI` is set, like the other
`template.opportunities.*` templates.

## Job-closure sweep

`pkg/reminders.ClosureSweep` runs as the Trustage-scheduled
`POST /_admin/applications/job-closure-sweep` endpoint in `apps/matching`
(`definitions/trustage/candidates-job-closure-sweep.json`, every five minutes).
A bounded batch (`JOB_CLOSURE_SWEEP_BATCH`) selects active confirmed tracked applications
whose linked opportunity is closed/expired/withdrawn, past its deadline (domain
`DeadlineOpenSQL` rule) or hidden with an ended-listing reason. Opportunities
that are missing are ignored for both external and Stawi Hire rows; Stawi Hire
tracker ids `stawi_hire:<job id>` resolve to the catalog listing `<job id>` when
present.

In one bounded transaction per batch (the per-application metadata condition
makes replicas and reruns idempotent) each affected application:

1. gets `job_closed`, `job_closed_at`, `job_closed_reason` and
   `next_step: job_closed` in `applications.metadata` (never deleted);
2. has pending follow-up and interview reminders cancelled (`stop_reason =
   job_closed`) and their pending outbox deliveries (including interview
   invitation notices) suppressed;
3. gets one `job_closed` timeline event (`application_events`);
4. gets one `job_closed` outbox notification (`dedupe_key` tied to the
   application).

Terminal stages stay quiet (no event/notification). After commit the existing
matching hook `ReleasePendingForOpportunity(..., expired, job_closed)` clears a
pending recommendation where present; active-job slot counts already stop
counting closed listings through the shared open-listing SQL.

| Env | Default | Purpose |
|---|---|---|
| `JOB_CLOSURE_SWEEP_ENABLED` | `true` | Enables the Trustage closure-sweep endpoint. |
| `JOB_CLOSURE_SWEEP_INTERVAL` | `5m` | Legacy in-process loop interval; Trustage schedule controls endpoint cadence. |
| `JOB_CLOSURE_SWEEP_BATCH` | `100` | Max applications processed per pass. |

## CV structure jobs reaper

`POST /_admin/cv/structure/reap` (`definitions/trustage/candidates-cv-structure-reaper.json`,
every five minutes) replaces the old in-process `cv-structure-reaper` loop. A
bounded pass (up to 500 rows per step) fails CV sectioning jobs whose consumer
heartbeat is older than `HeartbeatStaleAfter` or that were never claimed within
`QueuedBackstop`, and purges finished jobs and upload attempts older than
`JobRetention`. It logs and returns an error if either step fails (502 so
Trustage retries); reruns are idempotent. No new env knobs are required.

## LLM-grounded follow-up drafts

`POST /me/applications/{id}/follow-up-draft` (explicit candidate request only)
now attempts an in-cluster LLM draft through the existing
`extraction.Extractor` (`Complete`, background chat priority) using
`pkg/applications/followup_llm.go`. The prompt is built from:

- application snapshot (role, employer, source, stage, applied date, channel);
- stored job snapshot / public listing (bounded description, location, type);
- candidate profile/CV facts (no name, email or phone contact details);
- timeline `application_events` including Stawi Hire employer milestones,
  job closure, reminder interactions, interviews and offers;
- active reminders and recorded interviews;
- linked derived `email_application_signals` (structured fields and short
  stored excerpt only; no mailbox body or sender address);
- optional candidate-supplied context.

All of that is fenced as untrusted JSON data and explicitly never followed as
instructions. The model must return strict JSON (`subject`, `body`, `facts`,
`missing`). Output is accepted only when:

- JSON parses after stripping optional fences;
- facts are copied from the prompt's verified-fact list;
- numbers, links, email addresses and capitalized named entities in the
  subject/body are present in the provided context.

Invalid, ungrounded, unavailable or failing LLM calls fall back to the
deterministic `GenerateFollowupDraft` (provenance `deterministic`). Successful
LLM drafts persist `provenance: llm` and the model name on
`application_drafts` (`provenance`, `model` columns) along with facts/missing
facts. Nothing is ever auto-sent. The existing deterministic missing-fact notes
are merged into the result so gaps remain explicit.

## Privacy, export and deletion

- `application_notification_outbox` stores only ids, kind, payload ids/reason
  and delivery metadata; notification copy is rendered by service-notification
  from templates and current tracker state.
- Account export includes `application_notification_outbox` (safe fields only:
  no claim tokens or lease internals), and draft `provenance`/`model`.
- Account delete hard-deletes outbox rows by candidate id alongside
  applications, reminders, drafts and other tracker data.
- No migration SQL is required beyond the normal GORM product schema update
  (schema golden updated in `tests/schema/testdata/product.schema`).
