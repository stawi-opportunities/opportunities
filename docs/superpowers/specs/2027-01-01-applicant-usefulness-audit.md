# Stawi CV applicant usefulness audit and working backlog

**Date:** 2027-01-01
**Audited release:** Stawi CV matching `v8.3.54`
**Document status:** Living document — work through items iteratively to completion.
**Related roadmap:** [`2026-12-29-placement-engine-roadmap.md`](2026-12-29-placement-engine-roadmap.md)
**Execution sequencing:** [`../../roadmap/execution-plan.md`](../../roadmap/execution-plan.md) and [`../../roadmap/backlog.md`](../../roadmap/backlog.md) now own the roadmap work train order. The reconciliation table in `execution-plan.md` maps every AU item to its roadmap coverage or marks it as an extension, so the two backlogs are not worked as separate queues.

This document records the applicant-usefulness audit answers, the verification queries used, and the prioritized work items that remain between the current product and a genuinely useful, simple, placement-focused Stawi CV.

## How to use this document

- Each item has an ID (`AU-01`…), priority, impact on applicants, current evidence, what is already in place, acceptance criteria, and verification queries/steps.
- Work items in priority order unless a dependency demands otherwise.
- Update `Status` in the tracker table and add PR/release/verification links as each item lands.
- Do not close an item until its acceptance criteria are met **in production**, not only in tests.
- Keep new items appended with the next `AU-` id; keep this document as the single source of truth for the audit backlog.

### Status legend

| Status | Meaning |
|---|---|
| `[ ] Open` | Not started |
| `[~] In progress` | Actively being implemented |
| `[!] Blocked` | Waiting on operator, external, or architectural dependency |
| `[x] Done` | Implemented, released, and live-verified |

## Current baseline (what is already live)

Verified in production at `v8.3.54`:

- **Discovery and matching:** placement roadmap, job-fit keyword evidence (`v8.3.34`…), one-job-per-notification alerts (`v8.3.47`/`#510`), structured grounded fit explanations (`v8.3.50`), active-job limit and single pending recommendation (`v8.3.49`).
- **Tracker:** unified Stawi CV application tracker for Stawi Hire + external applications, source labels, candidate stages, external opened vs confirmed submission, notes, reminders, timeline, account export/delete (`v8.3.51`).
- **Follow-up and interview/offer:** opt-in reminder settings, snooze/done/response/dismiss controls, grounded follow-up drafts, interview capture, up to two timezone-aware interview reminders, grounded interview brief, offer capture and negotiation guidance (`v8.3.52`).
- **Reminder delivery and automation:** durable `application_notification_outbox` delivered through the Notification Service, retries/dedupe/suppression/quiet hours, LLM-grounded follow-up drafts from in-system events with deterministic fallback, periodic job-closure sweep (`v8.3.53`).
- **Outcome and application foundations:** idempotent outcome event ledger + projection, internal admin outcome metrics endpoint, consent-first adapter-based application submission foundations (`pkg/applyengine`) with Stawi CV internal submit path, ATS assisted-prepare adapters and external deeplink (`v8.3.54`).
- **Connected email:** shared Mailbox Service `v0.4.0` with generic IMAP/SMTP, credentials stored as secret settings in the Settings Service, read-only scopes, derived `email_application_signals` and candidate confirm/ignore UI.
- **Safety boundaries:** Stawi Hire has no mailbox data; Stawi CV never stores provider tokens, mailbox passwords or full mailbox bodies; no autonomous email sending; no fabricated skills/experience; external ATS submission is consent-first and never claims false success.

## Audit queries

Re-run these before closing any item. They are intentionally cheap and deterministic.

### Code and configuration checks

```bash
cd /home/bwire/code/stawi.opportunities/opportunities

# Active-job limit / pending recommendation exposure
rg -n "active_jobs_in_use|active_job_limit|pending_recommendation" \
  ui/app/src apps/matching/service --glob '!**/*_test.go'

# Gmail/Microsoft provider enablement and OAuth settings keys
rg -n "MAILBOX_OAUTH_PROVIDERS|ProviderOAuthKey|LoadProviderOAuthCredentials|provider.*oauth" \
  apps/matching pkg ui/app/src --glob '!**/*_test.go'

# Email-signal notification wiring
rg -n "email_application_signals|emailinsight|EmailSignal" \
  apps/matching pkg/emailinsight --glob '!**/*_test.go' | grep -iE "notif|outbox|send|remind"

# Stawi Hire milestone / interview projection and async stream
rg -n "ListMyApplications|source_ref|interview|milestone|AtsService" \
  apps/matching/service/http/v1 pkg/applications --glob '!**/*_test.go'

# Auto-apply modes and external adapters
rg -n "ModeAutoSubmit|ModeAssistedPrepare|ModeExternalDeeplink|ATSAdapter|ExternalAdapter" \
  pkg/applyengine apps/matching --glob '!**/*_test.go'

# Follow-up / interview generation grounding paths
rg -n "follow-up-draft|Complete\(|ProbeSender|ground|fact|model" \
  pkg/applications apps/matching/service/http/v1 --glob '!**/*_test.go'
```

### Live production checks

```bash
# Release, pods, migrations
kubectl -n prod-opportunities get deploy,hr,pods -l app.kubernetes.io/name=opportunities-matching
kubectl -n prod-opportunities get jobs | grep matching-migration

# Worker startup / errors
kubectl -n prod-opportunities logs -l app.kubernetes.io/name=opportunities-matching --since=10m \
  | grep -iE "reminder-delivery|job-closure-sweep|email-insight|FATAL|ERROR"

# Mailbox / settings prerequisites
kubectl -n prod-platform get deploy,hr service-mailbox
kubectl -n prod-platform get deploy service-settings

# Application tables (schema presence)
kubectl -n prod-datastore exec pg-products-1 -c postgres -- psql -d opportunities_matching -c "
select
  to_regclass('public.application_notification_outbox') as outbox,
  to_regclass('public.application_outcome_events') as outcome_events,
  to_regclass('public.application_outcome_states') as outcome_states,
  to_regclass('public.application_submit_preferences') as submit_prefs,
  to_regclass('public.application_submission_attempts') as submit_attempts,
  to_regclass('public.application_submission_events') as submit_events,
  to_regclass('public.email_application_signals') as email_signals,
  to_regclass('public.candidate_recommendations') as recommendations;
"

# Reminder/outbox backlog summary (read-only)
kubectl -n prod-datastore exec pg-products-1 -c postgres -- psql -d opportunities_matching -c "
select status, count(*) from application_notification_outbox group by 1 order by 2 desc;
"

# Email insight queue summary (read-only)
kubectl -n prod-datastore exec pg-products-1 -c postgres -- psql -d opportunities_matching -c "
select status, count(*) from email_application_signals group by 1 order by 2 desc;
"

# Public auth boundary (expect 401)
curl -sS -o /dev/null -w '%{http_code}\n' https://api.stawi.org/matching/me/email
```

### Item-level verification rule

Every closed item must include in its update:
1. PR link and release tag/image digest.
2. Live verification command output summary.
3. Explicit note of remaining limitations (if any), or “none”.

## Tracker

| ID | Status | Priority | Area | Summary |
|---|---|---|---|---|
| AU-01 | `[!] Blocked` | P0 | Connected email | Enable Gmail/Microsoft OAuth in production |
| AU-02 | `[~] In progress` | P0 | Email insight | Notify candidates about actionable email signals |
| AU-03 | `[~] In progress` | P0 | Stawi Hire | Live milestone/interview projection + candidate booking |
| AU-04 | `[~] In progress` | P0 | Applications | Tailored application pack + document versioning |
| AU-05 | `[ ] Open` | P1 | Auto-apply | External ATS submission connectors beyond assisted links |
| AU-06 | `[ ] Open` | P1 | Discovery UX | Dedicated Active Jobs list and prepare-progress hook |
| AU-07 | `[~] In progress` | P1 | Follow-up | Richer event-grounded follow-up quality/thread context |
| AU-08 | `[ ] Open` | P1 | Interview/offer | LLM-assisted interview prep and employer research cache |
| AU-09 | `[~] In progress` | P1 | Notifications | WhatsApp templates + candidate timezone quiet hours |
| AU-10 | `[ ] Open` | P1 | Closure sweep | Live ATS closure checks and catalog freshness |
| AU-11 | `[~] In progress` | P1 | Outcomes | Feed outcomes back into matching/eligibility; verify external outcomes |
| AU-12 | `[~] In progress` | P1 | Auto-apply UX | Finish reviewable auto-apply flow and answer/document checklist |
| AU-13 | `[~] In progress` | P2 | Fit evidence | Recompute legacy explanations; evaluation set + optional LLM wording |
| AU-14 | `[ ] Open` | P2 | Operations | Alerts/dashboards for outbox, workers, mailbox sync and email insight |
| AU-15 | `[~] In progress` | P2 | Metrics scale | Scheduled outcome rollups / materialized aggregates |

## P0 — adoption and core usefulness blockers

### AU-01 — Enable Gmail/Microsoft OAuth in production

- **Status:** `[!] Blocked` on operator-supplied OAuth client secrets; P0-10 production state is recorded (IMAP/SMTP only, forwarding off).
- **Priority:** P0.
- **Applicant impact:** Most applicants use Gmail or Outlook. Today only IMAP/SMTP app-password connections are exposed, which is high-friction and impossible for some accounts. Without provider OAuth, the connected-email feature cannot become mainstream.
- **Current evidence:**
  - Mailbox Service reads provider OAuth client credentials from Settings Service secret settings:
    - `module=mailbox, object=provider, object_id=gmail|microsoft, name=oauth`, JSON `{"client_id":"…","client_secret":"…"}`.
  - Matching exposes provider buttons only when `MAILBOX_OAUTH_PROVIDERS` lists them.
  - Production currently shows IMAP/SMTP only.
  - Callback/redirect URIs are `https://api.stawi.org/mailbox/oauth/gmail/callback` and `/mailbox/oauth/microsoft/callback` by default.
- **Already ready:** generic Mailbox Service OAuth code, provider adapters, settings storage, read-only scopes, PKCE/state handling, sync worker, candidate UI.
- **Acceptance criteria:**
  - Operator creates the Gmail/Microsoft secret settings in Settings Service (root/platform partition) and verifies `ResolveSecret` works from `service-mailbox`.
  - Set `MAILBOX_OAUTH_PROVIDERS=gmail,microsoft` (or whichever are configured) on matching deployment.
  - `/me/email` reports the providers; UI shows OAuth buttons alongside IMAP/SMTP.
  - Live end-to-end connect, sync and disconnect verified with a test Gmail and Microsoft mailbox.
  - Secrets never appear in logs, exported account data, or Stawi CV rows.
- **Verification queries/steps:**
  - `kubectl -n prod-platform get deploy service-mailbox -o yaml | grep -A20 'MAILBOX_MICROSOFT\|MAILBOX_GMAIL'` (should contain no client secrets).
  - Matching env shows `MAILBOX_OAUTH_PROVIDERS`.
  - Live `/matching/me/email` UI/provider list check; Mailbox Service startup logs provider availability; successful OAuth callback and sync.

### AU-02 — Notify candidates about actionable email signals

- **Status:** `[~] In progress` — P0-09/P0-15/P1-04/P1-05 released in v8.3.57; actionable email signals are in the ledger, tracker and interview notices, remaining signal-kind routing is follow-up.
- **Priority:** P0.
- **Applicant impact:** Interview invites, assessments, offers, recruiter requests and rejections arriving by email are classified and shown in Settings/email UI, but the candidate is not proactively notified. Unless they keep opening the email settings screen, they can miss time-sensitive messages.
- **Current evidence:**
  - `pkg/emailinsight/worker.go` stores `email_application_signals`, auto-applies selected high-confidence updates, and exposes confirm/ignore handlers.
  - Notification outbox emits `reminder_due`, `interview_reminder`, `job_closed`, and (P1-05, PR [#550](https://github.com/stawi-opportunities/opportunities/pull/550)) linked `interview_invite` notices; other actionable email signals are not yet routed into it.
  - Roadmap C18 requires material/actionable email signal notifications with dedupe against platform/thread events.
- **Already ready:** derived signals with kind/confidence/excerpt/provenance, candidate confirm/ignore API/UI, notification outbox + Notification Service client.
- **Acceptance criteria:**
  - Material actionable signals enqueue one candidate notification through the existing outbox (no direct sends elsewhere), with dedupe against Stawi Hire/platform events and same thread/same signal.
  - Suppress low-confidence, unlinked, acknowledgement/newsletter/unrelated, superseded, candidate-ignored, and already-notified signals; respect terminal/opt-out/paused states.
  - Deep link to the tracker/application/email signal decision; concise copy; no raw mailbox body, no fabricated content.
  - Quiet hours/retry/suppression behavior matches reminder outbox; tests cover dedupe, suppression, ownership isolation and safe copy.
- **Verification:**
  - Create a test signal in integration tests; observe outbox row and notification dispatch; no duplicate on redelivery.
  - Production SQL: actionable signal counts vs outbox rows; worker log shows no send loops.

### AU-03 — Live Stawi Hire milestone/interview projection and candidate interview booking

- **Status:** `[~] In progress` — P0-06/P0-07/P0-08/P0-14 released in v8.3.57 (stage outbox/stream, fallback dedupe and employer-verified labels live); candidate interview booking/reschedule remains an extension.
- **Priority:** P0.
- **Applicant impact:** Stawi Hire employer pipeline is still not a real-time event source for Stawi CV. Candidate tracker milestone sync is pull/read-path based, and Stawi Hire interview scheduling is not projected into candidate interview reminders/prep. Applicants can have stale status or must manually record interviews for Stawi Hire jobs, while candidate interview booking remains disconnected from the candidate product.
- **Current evidence:**
  - `me_tracker.go` / `pkg/applications/tracker.go` sync candidate-visible Stawi Hire milestones via `AtsService.ListMyApplications`/`source_ref`; no async employer event stream.
  - Follow-up/interview implementation docs note: “Stawi Hire interview logistics are not projected from ATS yet; manual recording works for both sources.”
  - Roadmap contract requires candidate-visible milestone events and interview booking contract (Stawi Hire owns employer scheduling; Stawi CV owns candidate booking/prep).
- **Already ready:** unified tracker stage model, interview capture/reminders/prep, outcome pipeline, source_ref link, Stawi Hire isolation/privacy.
- **Acceptance criteria:**
  - Stawi Hire emits minimal candidate-visible milestone/interview events (applied/review/interview/offer/rejected/hired; interview id/slots/location) to Stawi CV idempotently; no employer-private data.
  - Tracker updates automatically and emits notifications via existing outbox when material.
  - Candidate can view and book/reschedule/cancel Stawi Hire interviews in Stawi CV; booking contract updates Stawi Hire/calendar; reminders/prep trigger from the real event.
  - Pull sync remains as reconciliation; no duplicate events/notifications.
- **Verification:** end-to-end integration test from ATS employer action → Stawi CV event/tracker → notification/prep; live smoke with test job; SQL checks on timeline/outbox.

### AU-04 — Tailored application pack with document versioning

- **Status:** `[~] In progress` — P1-06 assisted apply pack released in v8.3.57; document versioning/tailored CV variants remain an extension.
- **Priority:** P0.
- **Applicant impact:** Candidates still must write a job-specific CV/cover letter themselves. Auto-apply currently uses stored profile/CV data and does not generate/track job-specific documents; this is the biggest remaining effort reduction gap in the placement funnel.
- **Current evidence:**
  - Auto-apply limitations: “Tailored generated document versioning is left for a follow-up slice.”
  - Existing CV tools cover general CV editing/ATS reports, not a job-specific application pack with save/edit/version history in the apply flow.
  - Roadmap B1–B2/B8 requires job-specific CV + cover note grounded in real evidence, candidate review/edit, document selection recorded in application snapshot.
- **Already ready:** job snapshot selection, candidate profile/CV data, LLM extraction/gateway, tracker `documents_used`/metadata direction, application outcome/timeline, explicit-only generation principle.
- **Acceptance criteria:**
  - On explicit candidate action, generate a job-tailored CV/application note (and optional gap note) grounded strictly in stored profile/CV and job facts, with post-generation entity verification; no invented employers/dates/skills/metrics.
  - Candidate can edit/save versions and choose which documents to submit; versions are persisted with provenance, privacy-scoped, included in export/delete.
  - Application snapshot/tracker records documents used; Stawi Hire receives only the chosen submission payload; external applications let candidate download/use the pack.
  - Never auto-send or auto-submit without explicit confirmation; no LLM call on passive page view.
- **Verification:** grounding/fabrication tests (missing facts, counterfactual names/dates), versioning/ownership tests, export/delete tests, UI tests for generate/edit/choose/submit; live smoke.

## P1 — quality, conversion and workflow gaps

### AU-05 — External ATS submission connectors beyond assisted links

- **Status:** `[ ] Open` — extension deferred; assisted/explicit apply only, official provider APIs required for any future connector.
- **Priority:** P1 (depends on AU-04 for document pack and legal/provider review).
- **Applicant impact:** External Greenhouse/Lever/Workable/Ashby/SmartRecruiters/Workday jobs currently end in assisted-prepare/deeplink plans; the applicant still fills every external form manually. “Automatic application” is only true for internal Stawi CV/Hire jobs today.
- **Current evidence:** `pkg/applyengine` supports `assisted_prepare` and `external_deeplink` for external ATS, explicitly no server-side submit, credentials, scraping or browser automation.
- **Already ready:** adapter registry/contract, target detection, consent/preferences, idempotent idempotency-keyed attempts/events, honest status modes, internal submit path.
- **Acceptance criteria:**
  - Extend adapter contract where an official public API/partner integration exists, with per-adapter capabilities, auth/consent model, field mapping and status polling; otherwise keep explicit unsupported/assisted outcome.
  - Candidate answers/attachment checklist and deterministic preview before submit; no third-party password storage, no browser/bot bypass, no fake success.
  - Rate limits, idempotency, audit trail, retries/failure states, consent revocation and document selection integrated with AU-04.
- **Verification:** adapter contract tests, sandbox integration where available, consent/idempotency/ownership tests; live pilot only after legal/provider approval.

### AU-06 — Dedicated Active Jobs list and prepare-progress hook

- **Status:** `[ ] Open` — extension; active-job limit and single pending recommendation are live, dedicated Active Jobs list UX is not built.
- **Priority:** P1.
- **Applicant impact:** Candidate can see `active_jobs_in_use` and limit in Settings → Job search, but there is no prominent Active Jobs list on the main dashboard showing each active job, next action, and one-click free-slot action. Saving/preparing a job can fill the limit without a clear path to manage it. Roadmap A3a asks for active-jobs list and explanation; prepare-application release hook is missing because no prepare endpoint exists.
- **Current evidence:** Active-job preference/API and settings UI exist; tracker/application create exists; no dedicated dashboard list found in audit grep; limitations note “No prepare-application endpoint exists yet; release hooks cover save/apply/stage/feedback/dismiss now.”
- **Already ready:** `candidate_recommendations`, active job counting, saved/applications data, notifications, unified tracker.
- **Acceptance criteria:**
  - Primary dashboard / matches area shows one pending recommendation (when any) and an Active Jobs section with each job, status/next action, and release/archive action; slot usage is obvious.
  - Candidate can raise limit from the blocked action with clear explanation; lowering never hides/deletes active jobs.
  - Add “Prepare application” action/endpoint that records intent/progress and releases pending recommendation into active jobs (without generating documents until explicit action per AU-04).
- **Verification:** UI/e2e tests for slot limit, pending card, release path, raise limit; backend tests for prepare/release/idempotency.

### AU-07 — Follow-up quality: thread context and event-grounded personalization

- **Status:** `[~] In progress` — grounded event follow-up drafts baseline is live; richer thread context remains an extension.
- **Priority:** P1.
- **Applicant impact:** Follow-up drafts are LLM-grounded now and safe, but do not quote/reference the matched mailbox thread automatically; conservative grounding may reject unusual wording and fall back to deterministic text. Applicants may still edit heavily for context-rich follow-ups.
- **Current evidence:** `pkg/applications` / `apps/matching/service/http/v1` follow-up path and `docs/ops/candidate-reminders.md`; implementation limitation states no automatic matched mailbox thread quoting, candidate context supported.
- **Already ready:** in-system event timeline, derived email signals/excerpts, LLM gateway, grounding validator, deterministic fallback, provenance/model fields, candidate edit/copy.
- **Acceptance criteria:**
  - Build a concise, privacy-safe event summary (application created/confirmed/stage changes, employer milestones, interview/offer, prior follow-up, job closure, linked email signals) and optionally include candidate-approved thread excerpt/context; never whole mailbox.
  - Improve grounding repair/validation so legitimate candidate/employer names and role wording pass while hallucinated facts still fail closed; keep deterministic fallback.
  - Candidate can regenerate with additional context; provenance clearly shows which facts were used; tests cover prompt/grounding/fallback and no PII leakage.
- **Verification:** prompt snapshot tests, adversarial prompt-injection/hallucination tests, LLM-unavailable fallback, live draft quality sample on representative applications.

### AU-08 — LLM-assisted interview prep and employer research cache

- **Status:** `[ ] Open` — extension; grounded interview briefs baseline is live, LLM prep/employer research cache is not built.
- **Priority:** P1.
- **Applicant impact:** Interview briefs and offer guidance are deterministic/template-based and limited to stored job/application/profile data. They are grounded and useful, but less tailored and less employer-aware than the rest of the product; no external website research cache exists.
- **Current evidence:** Follow-up/interview implementation docs: deterministic generation, no LLM dependency; employer research limited to stored job posting/application snapshot.
- **Already ready:** interview capture/interview prep tables, explicit-only trigger, candidate profile/CV and job snapshot, LLM gateway/grounding patterns from follow-up.
- **Acceptance criteria:**
  - Keep explicit-only trigger and storage of generated brief with provenance/model; add LLM wording pass over structured grounded facts (facts vs inference clearly separated), with deterministic fallback and missing-evidence markers.
  - Optionally cache public employer website/company profile research with provenance/expiry and source links; never treat untrusted web text as instructions; no scraping of private pages.
  - Offer guidance retains disclaimer, no invented salary ranges, grounded accept/negotiate/decline drafts, no auto-send.
- **Verification:** grounding/fabrication/browser prompt-injection tests; structured schema tests; UI snapshot tests; live sample review.

### AU-09 — Notification channel coverage: WhatsApp templates and candidate timezone quiet hours

- **Status:** `[~] In progress` — Swahili UI and language switch released in v8.3.57; WhatsApp templates and delivery remain operator-blocked under P1-09.
- **Priority:** P1.
- **Applicant impact:** New reminder/interview/job-closed notifications use email/text paths; no approved WhatsApp Meta templates for these notices, so WhatsApp-first candidates may miss them. Follow-up quiet hours default to configured UTC rather than candidate-local timezone, risking odd-hour messages.
- **Current evidence:** `docs/ops/candidate-reminders.md` limitations: email/text template parts, no new WhatsApp Meta approval; quiet-hour timezone default `UTC` for follow-ups, interview timezone only for interview reminders.
- **Already ready:** notification outbox/dedupe/retry/quiet-hour engine, interview timezone capture, notification service routing, template sync catalog.
- **Acceptance criteria:**
  - Add/configure approved WhatsApp templates for reminder due, interview reminder and job closed (with fallback to SMS/email where unavailable), updated catalog/docs/tests.
  - Store/use candidate timezone preference (or infer from profile/country/timezone) for quiet hours and local render times; explicit user control in settings; tests for DST/timezone edge cases.
  - Notification delivery remains deduped/idempotent across channels; no duplicate email+SMS+WhatsApp unless candidate preference requests it.
- **Verification:** template sync/setup logs, provider template approval IDs, timezone unit tests, live test profile delivery.

### AU-10 — Job-closure sweep: live ATS checks and catalog freshness

- **Status:** `[ ] Open` — extension; P0-06/P0-07 stream and P1-14 closure sweep are live, direct live ATS closure queries are not built.
- **Priority:** P1.
- **Applicant impact:** Job-closure sweep relies on the `opportunities` catalog; Stawi Hire jobs resolve via catalog and are not queried live from ATS. If catalog stale, candidate may keep an application/reminder active for a closed role or miss a closure notice.
- **Current evidence:** `pkg/reminders.ClosureSweep` uses catalog `opportunities` row/status/deadline/ended semantics; limitation notes no live ATS query.
- **Acceptance criteria:**
  - For Stawi Hire jobs, resolve live job state through ATS/catalog sync (or consume listing-closed event) before closure decision; respect catalog fallback and terminal/idempotency guards.
  - Bounded batching, no duplicate timeline events/notifications, no false closure for external rows without linked live opportunity.
  - Observability: sweep lag/failures logged and counted (tie to AU-14).
- **Verification:** integration tests for stale catalog vs live ATS closed; job closed/expired/withdrawn; active-slot release; no duplicate notices.

### AU-11 — Close the outcome loop and verify external outcomes

- **Status:** `[~] In progress` — P1-02 fusion and P2-07 feedback-derived eval cases released in v8.3.57; feeding outcomes into ranking/external verification remains an extension.
- **Priority:** P1.
- **Applicant impact:** Outcome events/metrics are recorded/reportable, but do not yet influence match quality, alert eligibility or coaching/fit ranking. External outcomes are candidate-reported only; there is no verification workflow, so placement analytics and future personalization can be noisy.
- **Current evidence:** `pkg/applications` outcome ledger/projection and internal admin metrics endpoint; admin aggregate queries in application code; external outcome verification limited to candidate reports.
- **Acceptance criteria:**
  - Define feedback loop from outcomes (response/interview/offer/hire/rejection) into matching/alert eligibility evaluation (offline eval first, safe online use later).
  - Add optional external outcome verification flow (candidate evidence/offer letter or confirmation link) with privacy-safe status/verification without requiring employer integration; never block candidate tracker updates on verification.
  - Metrics/test cohort dashboards expose conversion/time-to-response by source/channel/verification; add eval tests preventing noisy feedback loops.
- **Verification:** event idempotency/correction tests, verification flow tests, metric recomputation tests; documented rollout metrics.

### AU-12 — Auto-apply UX completion

- **Status:** `[~] In progress` — P1-06 assisted apply flow released in v8.3.57; full review/consent UX and external connectors remain partial.
- **Priority:** P1.
- **Applicant impact:** Existing `AutoApplyAssist` is minimal and collapsed by default; candidates cannot yet review a full application pack, answer missing application questions, choose documents/versions, or compare submission outcomes in a polished flow. External posts stop at deeplink.
- **Current evidence:** `pkg/applyengine` foundation and minimal UI; limitations: no background loop, explicit confirmation every time, tailored document versioning deferred.
- **Acceptance criteria:**
  - Add step-by-step review/preview: target/mode, required documents, profile answers, missing info, consent acknowledgment, explicit confirm; editable preferences saved.
  - Integrate AU-04 document versions and AU-05 connector modes; show honest status timeline (prepared/submitted/linked/external deeplink).
  - No auto-submit without explicit consent; clear fallback to manual/assisted path; accessible/responsive UI and e2e coverage.
- **Verification:** UI tests for modes/consent/error/retry, backend integration for idempotent attempts/events, live smoke.

## P2 — scale, quality and operations

### AU-13 — Fit explanations: legacy recompute, evaluation set and optional LLM wording

- **Status:** `[~] In progress` — P1-15 grounded reasons and P2-07 eval released in v8.3.57; legacy recompute/optional LLM wording remains an extension.
- **Priority:** P2.
- **Applicant impact:** Legacy matches keep one-line reason fallback until recomputed; deterministic explanation wording may feel mechanical, and there is no offline evaluation set to guard hallucination/quality regressions when wording changes.
- **Acceptance criteria:** background/idempotent recompute for legacy matches; offline eval set of job/candidate pairs with expected strengths/hard vs soft gaps; optional LLM wording pass only over structured facts with grounding checks; feedback capture on explanation usefulness.
- **Verification:** recompute metrics, eval fixtures/snapshots, hallucination tests, live spot-check.

### AU-14 — Operations observability and alerts

- **Status:** `[ ] Open` — extension; P0-01 inventory and outcome metrics are live, full alerting/dashboard rollups are not built.
- **Priority:** P2.
- **Applicant impact:** Silent failure modes (outbox backlog, repeated delivery errors, email insight worker stuck, mailbox sync failure, closure sweep lag) can degrade usefulness without operators noticing.
- **Acceptance criteria:** metrics/logs/alerts for reminder outbox pending/oldest/failed, notification send failures, closure sweep last success/lag, mailbox sync failures, email insight cursor/classification failures; dashboards/runbook links; no PII/secrets in logs.
- **Verification:** inject failures in test/local; alerts/metrics visible; runbook updated.

### AU-15 — Outcome metrics scale and rollups

- **Status:** `[~] In progress` — P2-02 daily transparent snapshot released in v8.3.57 and P2-03 fairness report released in matching v8.3.58 (live report shows insufficient_data/no exposure cells yet); materialized rollups remain deferred until volume justifies them.
- **Priority:** P2.
- **Applicant impact:** Application-code aggregation over `application_outcome_states` may slow as candidate/application volume grows; slow/failed metrics can hide placement progress.
- **Acceptance criteria:** scheduled or materialized aggregate projections by day/source/outcome/verification with incremental refresh; bounded admin query latency; backfill/reconcile tests.
- **Verification:** load test/query plan checks, aggregate reconciliation against raw ledger.

## Dependencies and suggested order

1. **AU-01** (operator OAuth credentials) — unblocks mainstream email usefulness.
2. **AU-02**, **AU-03** — timely candidate awareness and live Hire integration.
3. **AU-04** — tailored application pack (effort reduction), then **AU-05** external connectors and **AU-12** auto-apply UX.
4. **AU-06**, **AU-07**, **AU-08**, **AU-09** — daily UX polish and conversion quality.
5. **AU-10**, **AU-11** — operational correctness and outcome learning loop.
6. **AU-13**, **AU-14**, **AU-15** — long-term quality/scale/operations.
