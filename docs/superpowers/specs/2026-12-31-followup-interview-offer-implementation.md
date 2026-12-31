# Follow-up and interview/offer workflow implementation (Phase 3/4 slice)

Date: 2026-12-31
Scope: Stawi CV candidate tracker (`apps/matching`, `pkg/applications`, `pkg/seekerdata`, `ui/app`).

## Implemented

- Candidate reminder settings (opt-in/out, default off): `GET/PATCH /me/applications/reminder-settings`.
  Enabling follow-up reminders suggests one pending reminder per eligible confirmed application
  at applied date + delay (default 7 days; past dates move to next day). Opting out cancels pending
  follow-up reminders.
- Reminder lifecycle: kinds `followup` and `interview`; snooze (default 3 days), done,
  `already_followed_up`, `mark_response` (stops other pending follow-ups), dismiss, cancel.
  Stage changes stop pending follow-up reminders; platform Stawi Hire milestone sync also stops them.
  Up to two active reminders per interview.
- Grounded follow-up draft on explicit request: `POST /me/applications/{id}/follow-up-draft`.
  Uses only the application role/employer/applied date/source and optional candidate context;
  returns facts and missing facts; persisted in `application_drafts` and editable via
  `PATCH /me/applications/{id}/drafts/{draft_id}`. Nothing is auto-sent.
- Interviews: `GET/POST /me/applications/{id}/interviews` and
  `PATCH /me/applications/{id}/interviews/{iid}` capture stage type, scheduled time (UTC),
  IANA timezone, location, meeting link, notes, status. Timezone-aware pre-interview reminders
  (up to 2 offsets, e.g. 24h and 1h) are created only when the candidate opted in; rescheduling
  shifts/replaces them; cancelling/completing stops them.
- Grounded interview brief on explicit request only: `POST /me/applications/{id}/interview-prep`.
  Deterministic (no LLM dependency) from the stored job posting, application snapshot and
  candidate profile/CV fields. Facts are sourced; likely questions/evaluation areas are labelled
  inference; STAR outlines cite real profile evidence with explicit gap notes/placeholders where
  evidence is missing. Persisted in `interview_preps`; feedback/close supported.
- Offer workflow: `GET/PUT /me/applications/{id}/offer` captures components only in the `offer`
  stage; `POST /me/applications/{id}/offer-guidance` generates deterministic guidance/script with
  a not-legal/financial-advice disclaimer and no invented market data; `POST .../offer-drafts`
  creates accept/negotiate/decline drafts. No auto-send.
- Account export includes reminder settings, extended reminders, drafts, interviews, prep briefs,
  offers/guidance and application timeline events. Account delete erases the new tables and
  existing notes/reminders/attachments; timeline events remain in the existing append-only audit
  ledger by design (consistent with existing account delete policy).
- Schema golden updated (`tests/schema/testdata/product.schema`).

## Deliberate limitations / follow-ups

- Generation is deterministic template/retrieval logic, not an LLM call. It never fabricates
  facts, but wording is simpler than an LLM-generated brief.
- Employer research is limited to the stored job posting/application snapshot; no external
  company website fetch/cached snapshot exists yet.
- Follow-up drafts use application facts and optional candidate-entered context; they do not
  automatically quote a matched mailbox thread, although matched email signals remain available in
  the existing email insights surface.
- Stawi Hire interview logistics/events are not yet projected from the ATS; candidates can record
  interview details manually for either source (D5 data path is supported).
- Stopping reminders on "job closed" depends on the application/stage or platform sync updating;
  a dedicated job-closure sweep is not part of this slice.
- Append-only `application_events` are exported but not deleted (existing ledger policy).
- Reminder delivery transport (push/email/WhatsApp outbox sweep) is not added here; this slice
  owns scheduling metadata and candidate actions. Existing notification infrastructure can later
  read pending reminders.
