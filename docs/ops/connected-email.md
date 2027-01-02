# Connected email insights (Stawi CV)

## Production status (verified 2 Jan 2027)

- **Matching toggle:** the `prod-opportunities` matching deployment has
  `MAILBOX_SERVICE_URI=http://service-mailbox.prod-platform.svc`, so the
  connected-email settings/API and mailbox insight worker are enabled.
- **Provider OAuth:** `MAILBOX_OAUTH_PROVIDERS` is empty in production.
  Gmail/Microsoft OAuth buttons are therefore hidden and only IMAP/SMTP
  connections are available until an operator stores the provider OAuth client
  secrets in the Settings Service and sets `MAILBOX_OAUTH_PROVIDERS=gmail,microsoft`
  (blocked in roadmap item AU-01).
- **Mailbox Service:** `prod-platform/service-mailbox` is running and available.
- **Forwarding aliases:** stay off. The inbound forwarding bridge does not exist
  in this repository or deployment, so no forwarding alias intake is enabled.

Stawi CV consumes the shared **Mailbox Service** (`antinvestor/service-mailbox`, API `mailbox.v1`) to surface
application updates from a candidate's own mailbox. Stawi CV never stores provider OAuth tokens, app passwords or
full email bodies. Stawi Hire (`apps/ats`) has no access to the Mailbox Service or to derived email signals.

## Candidate feature

Settings → **Email** (`ui/app/src/components/settings/SettingsEmail.tsx`) lets a signed-in candidate:

- connect an IMAP/SMTP mailbox with an app-specific password (Fastmail, iCloud, Yahoo, Zoho presets + custom host;
  optional SMTP details are verified but never used to send);
- connect Gmail/Microsoft through the provider consent flow when an operator enables those providers;
- view connected addresses, provider scopes, read-only consumer grants, last sync and connection errors;
- pause/resume checking, rotate the app password/server settings, revoke Stawi CV's grant, or disconnect (which
  wipes the stored mailbox credentials and revokes access);
- review, confirm (optionally correcting the application stage) or ignore application updates detected from email; detected email outcomes also show one-tap confirm/correct controls on the tracker evidence row, and corrections are recorded in the outcome ledger.

All settings/actions are proxied through `apps/matching` under `/me/email*` with candidate JWT auth:
`GET /me/email`, `POST /me/email/connect/imap`, `POST /me/email/connect/oauth`,
`PUT /me/email/connections/{id}/credentials`, `POST /me/email/connections/{id}/pause|resume`,
`DELETE /me/email/connections/{id}`, `DELETE /me/email/grants/{id}`,
`POST /me/email/signals/{id}/confirm|correct|ignore`.

## Background worker

`pkg/emailinsight.Worker` runs inside `apps/matching` as one of its `pkg/background` loops (no extra deployment or
Trustage definition):

1. Claims due rows from `email_mailbox_watches` with a lease (`lease_until`), so multiple matching replicas never
   process the same connection concurrently.
2. Calls `MailboxService.ListEvents` for that profile/connection after the stored `event_cursor`.
3. For `message.received`/`message.updated`: checks idempotency (`email_application_signals` unique by
   candidate/connection/message), fetches message metadata, applies a cheap application-relevance gate, and only then
   fetches the body and calls the configured AI classifier.
4. The classifier gets only that single message (bounded body) and the candidate's own application cards. It returns
   strict JSON with signal kind, confidence, linked `application_id`, stage suggestion and a short excerpt; email
   content is treated as untrusted data.
   The classifier's `application_id` is then validated/overridden by deterministic linking against the candidate's
   real applications: thread continuity, derived sender-domain match (never raw sender in evidence), role-title
   similarity, employer name and timing after the application. Ambiguous or insufficient evidence leaves the signal
   unlinked (fail closed). `link_method`, `link_confidence` and derived `link_evidence` (booleans/scores/counts and
   unlinked reason; no raw sender, body or excerpt) are stored on the signal.
5. Signals are stored in `email_application_signals` with provenance and confidence, never the full body. Per-kind
   confidence thresholds (proposed fixture-tuned defaults layered over `EMAIL_INSIGHT_MIN_CONFIDENCE`) decide whether
   a signal is stored. High confidence (default ≥0.90), linked updates with an empty seeker stage are applied once
   automatically; other signals stay `suggested` for candidate confirmation. `message.deleted` supersedes
   still-suggested signals.
   A linked `interview_invite` or `interview_change` signal on an active application also queues one
   `interview_invite` notice through `application_notification_outbox` (deduped per application and interview
   event revision/thread/signal). The existing reminder delivery worker renders
   `template.opportunities.interview.invite` with the signal's `event_time` (UTC), `location` when present, a
   validated `http`/`https` `meeting_link`, and the tracker deep link; it never includes the raw body, excerpt,
   sender address or tokens, and suppresses ignored/superseded/corrected signals, terminal or closed applications,
   paused/disconnected mailboxes, and past interviews.
6. The cursor advances only after an event is successfully handled. Failures leave the cursor in place, release the
   lease and set a bounded retry backoff (30s–15m) with `last_error_code`.
7. Confirm/correct prompts in the app come from tracker evidence rows and Settings → Email. A correction sets the
   real tracker stage, marks the signal corrected and records a `correction` event at `candidate_reported` level;
   weaker corrections do not overwrite a stronger ATS-reported ledger projection. WhatsApp prompt delivery is wired
   through a gated `pkg/emailinsight` prompt channel that stays off until P1-09 enables it.

A mailbox connection that is paused, errored, disconnected or has no active grant is not polled. On disconnect or
grant revoke the local watch stops; `GET /me/email` reconciles local watches with what the Mailbox Service reports.

## Configuration (`apps/matching`)

| Env | Default | Purpose |
|---|---|---|
| `MAILBOX_SERVICE_URI` | empty | In-cluster shared Mailbox Service, e.g. `http://service-mailbox.prod-platform.svc`. Empty disables the email UI/worker gracefully. |
| `MAILBOX_OAUTH_PROVIDERS` | empty | Comma-separated OAuth providers enabled on the Mailbox Service (`gmail,microsoft`) for the consent buttons. The Mailbox Service still owns the OAuth client secrets. |
| `EMAIL_INSIGHT_ENABLED` | `true` | Enables the background consumer when `MAILBOX_SERVICE_URI` and AI inference are configured. |
| `EMAIL_INSIGHT_INTERVAL` | `2m` | Poll interval per watch (event cursor is persisted). |
| `EMAIL_INSIGHT_LEASE` | `5m` | Watch claim lease for multi-replica safety. |
| `EMAIL_INSIGHT_BATCH` | `10` | Watches processed per pass. |
| `EMAIL_INSIGHT_EVENT_LIMIT` | `100` | Events requested per ListEvents page. |
| `EMAIL_INSIGHT_MAX_PAGES` | `5` | Pages drained per watch per pass; if still more, next poll is 10s later. |
| `EMAIL_INSIGHT_MIN_CONFIDENCE` | `0.45` | Global floor; signals below this confidence are dropped. Per-kind thresholds in `pkg/emailinsight/thresholds.go` apply above it; see [email-insight-eval.md](email-insight-eval.md). |
| `EMAIL_INSIGHT_AUTO_APPLY_THRESHOLD` | `0.90` | Minimum confidence for automatic application of a linked stage when the seeker has not set one. |
| `EMAIL_INSIGHT_BACKFILL_DAYS` | `90` | Mailbox backfill window requested on connect. |
| `MESSAGE_TEMPLATE_INTERVIEW_INVITE` | `template.opportunities.interview.invite` | Connected-email interview invitation notice template (synced by setup). |

## Authorization and permissions

- The `opportunities-matching` service account needs the Mailbox Service audience `https://api.stawi.org/mailbox`
  and least-privilege `service_mailbox` permissions: `connection_manage`, `consumer_grant_manage`, `message_view`,
  `message_stream_consume`, `profile_data_manage` (no `draft_manage`, `forwarding_ingest` or `sync_run`). See the
  `service-authentication` tenancy migration `20261231_01_matching_mailbox_grants.sql` and deployment release env
  `MAILBOX_SERVICE_URI` / requested audience `/mailbox`.
- Every connection-specific call verifies the Mailbox Service connection's `profile_id` matches the signed-in
  candidate before proxying; the service token can reach all connections under Stawi CV's consumer grant, so the
  candidate check is enforced in `pkg/emailinsight.Service`.
- Consumer scopes requested by Stawi CV are read-only: `mailbox.connections.read`, `mailbox.messages.read`,
  `mailbox.events.consume`. No draft/send scope is requested.

## Privacy, export and deletion

- Stawi CV stores only derived `email_application_signals` (kind, confidence, short excerpt, structured fields,
  provenance, link method/confidence and derived link evidence with no raw sender/body) and `email_mailbox_watches`
  (connection ids/cursors). Full messages stay in the Mailbox Service's short-lived encrypted cache.
- Settings → **Privacy & data** (`ui/app/src/components/settings/SettingsPrivacy.tsx`) lists connected mailboxes
  and grants with safe metadata only, and hosts the one-click account export and delete confirmation flow.
- Account export includes `email_signals` and a safe `mailbox` block with connection/grant metadata (no tokens,
  passwords or bodies).
- Account delete calls `MailboxService.DeleteProfileData` for the profile (erasing connections, grants, cached
  messages/drafts/events) before local rows are erased. If the Mailbox Service cannot be reached the delete is
  refused with 503 so no mailbox linkage is orphaned; retrying is safe.
- `EMAIL_INSIGHT_ENABLED=false` pauses the worker while keeping local signals/UI; operators can also pause/disable
  through the Mailbox Service's own sync controls.
