# Agent-ready backlog

Source of work for coding agents, and the **only** place item status is tracked. Read [README.md](README.md), [execution-plan.md](execution-plan.md), and [AGENTS.md](../../AGENTS.md) first.

[execution-plan.md](execution-plan.md) is the single aligned view across this 45-item backlog and the earlier `AU-01`…`AU-15` [applicant audit](../superpowers/specs/2027-01-01-applicant-usefulness-audit.md): every AU item is mapped to roadmap coverage or explicitly marked as a non-overlapping extension there. Do not run the AU audit as a second work queue.

Pick the next train in [execution-plan.md](execution-plan.md), then the first eligible item whose dependencies are done. One item is one pull request unless the item says otherwise. When you ship an item, set its status to `[x] Done` and add the PR link here; use `[~] In progress` with the PR link while code is open but not yet live-verified.

Status: `[ ] Open` · `[~] In progress` · `[!] Blocked` · `[x] Done`

Proposed thresholds stay proposed until Peter confirms them. Estimates stay estimates.

Hard rules for every item that touches Go: no ad-hoc goroutines or tickers; periodic work on Trustage registered idempotently at setup; no database locks (no advisory locks, no `SELECT FOR UPDATE`); portable GORM with idempotency keys and conditional updates. Load [golang-patterns](https://github.com/pitabwire/agents/tree/main/skills/golang-patterns) and [testing-go](https://github.com/pitabwire/agents/tree/main/skills/testing-go) before touching Go.

---

## Phase 0 — Foundations and measurement

### P0-01 — Record baselines

- **Status:** `[!] Blocked` — engineering inventory (0 database locks, 0 bare goroutines, 16 documented frame-managed/CLI ticker sites) and the zero outcome baseline at v8.3.54 are recorded in [engineering-inventory.md](engineering-inventory.md); the fresh matching-eval rerun remains blocked on a fresh catalogue snapshot and `EVAL_AI_BASE_URL`.
- **Phase:** 0
- **Goal:** Publish internal baselines for matching, engineering counts, and outcome coverage.
- **Acceptance criteria:**
  - Matching eval rerun on a fresh catalogue snapshot; report stored internally, not as a silent overwrite of committed baselines unless the eval workflow says to update them.
  - Exact counts of advisory locks, row locks, bare goroutines, and periodic tickers in non-test code.
  - Current outcome coverage recorded from `GET /_admin/applications/outcomes/metrics`.
- **Files / packages:** `tests/eval/matching`, `docs/ops/outcome-metrics.md`, inventory notes under `docs/roadmap/`
- **Dependencies:** none
- **Metric it moves:** Engineering (measurement); Outcome tracking (measurement)

### P0-02 — CI guards for new locks, goroutines, and tickers

- **Status:** `[x] Done` — PR [#533](https://github.com/stawi-opportunities/opportunities/pull/533); CI guard enforces per-file/per-category counts, `locks` and `goroutines` allowlists are `{}` after P1-13/P1-14, and the remaining tickers are the documented inventory.
- **Phase:** 0
- **Goal:** Fail CI when new database locks, bare goroutines, or in-process periodic tickers are added.
- **Acceptance criteria:**
  - CI fails on a new `pg_advisory*` call, `FOR UPDATE`, `SKIP LOCKED`, or GORM `clause.Locking` in non-test code, with an allowlist of today's known sites.
  - CI fails on a new bare `go` statement or `time.NewTicker` / `time.Tick` in non-test code outside the allowlist.
  - Allowlist is the inventory from P0-01.
- **Files / packages:** `.github/workflows`, a small checker under `scripts/` or `tests/`
- **Dependencies:** P0-01
- **Metric it moves:** Engineering

### P0-03 — Frame-manage crawler boot reconcile

- **Status:** `[x] Done` — PR [#529](https://github.com/stawi-opportunities/opportunities/pull/529); released in v8.3.57, crawler boot reconcile is frame-managed and the crawler pod/setup health is verified live.
- **Phase:** 0
- **Goal:** Remove the detached boot reconcile goroutine in the crawler.
- **Acceptance criteria:**
  - `apps/crawler/cmd/main.go` no longer starts `go func()` for boot reconcile.
  - Reconcile runs as frame-managed background work or a Trustage schedule registered at setup.
  - Crawler startup is not blocked by a slow Trustage, matching the current intent.
- **Files / packages:** `apps/crawler/cmd/main.go`, `pkg/background`, `definitions/trustage`
- **Dependencies:** P0-02
- **Metric it moves:** Engineering

### P0-04 — Frame-manage definition, memconfig, and analytics refresh

- **Status:** `[x] Done` — PR [#530](https://github.com/stawi-opportunities/opportunities/pull/530); released in v8.3.57, definition/memconfig/analytics refreshes run as frame-managed loops and the affected services are healthy live.
- **Phase:** 0
- **Goal:** Move background refresh goroutines and their tickers into frame-managed work.
- **Acceptance criteria:**
  - `pkg/definitions/r2.go`, `pkg/memconfig/memconfig.go`, and `pkg/analytics/client.go` no longer start bare goroutines or unmanaged tickers.
  - Refresh still happens; tests cover start and shutdown.
- **Files / packages:** `pkg/definitions/r2.go`, `pkg/memconfig/memconfig.go`, `pkg/analytics/client.go`, `pkg/background`
- **Dependencies:** P0-02
- **Metric it moves:** Engineering

### P0-05 — Evidence levels and normalised ATS-event shape

- **Status:** `[x] Done` — PR [#526](https://github.com/stawi-opportunities/opportunities/pull/526); released in v8.3.57, the five evidence levels and normalised ATS event shape are live and the backfill migrations applied in production.
- **Phase:** 0
- **Goal:** Define the five evidence levels and the normalised ATS-event shape so later adapters do not change the ledger.
- **Acceptance criteria:**
  - `pkg/applications/outcome_models.go` defines `candidate_reported`, `email_detected`, `email_confirmed`, `ats_reported`, and `corroborated`.
  - Existing `platform_confirmed` records map to `ats_reported`.
  - Normalised ATS-event fields match [outcome-evidence.md](outcome-evidence.md).
  - Proposed confidence defaults are stored as proposed, not as live money rules.
- **Files / packages:** `pkg/applications/outcome_models.go`, `pkg/applications/outcome_store.go`, `docs/ops/outcome-metrics.md`
- **Dependencies:** none
- **Metric it moves:** Outcome tracking

### P0-06 — Outbox Hire stage changes

- **Status:** `[x] Done` — PR [#532](https://github.com/stawi-opportunities/opportunities/pull/532); released in v8.3.57, ATS `ats_application_stage_outbox` and `ats_applications.stage_revision` exist and the ATS migration verification Job passed live.
- **Phase:** 0
- **Goal:** Write a candidate-visible outcome event in the same `Transition` as the Hire stage change.
- **Acceptance criteria:**
  - `applicationRepository.Transition` writes an outbox row with the seeker-visible payload only.
  - Employer notes and internal scores stay in the ATS.
  - Only applications the seeker applied to, or consented to discovery for, are enqueued.
  - No advisory lock and no `SELECT FOR UPDATE`.
- **Files / packages:** `apps/ats/service/repository/application.go`, `apps/ats/service/business/applications.go`, `apps/ats/service/models`
- **Dependencies:** P0-05
- **Metric it moves:** Outcome tracking

### P0-07 — Publish and consume Hire stage changes

- **Status:** `[x] Done` — PR [#544](https://github.com/stawi-opportunities/opportunities/pull/544); released in v8.3.57, NATS stream `svc_opp_app_stage` (1 consumer) and matching stage consumer are live, with the ATS publisher and dead-letter wiring configured.
- **Phase:** 0
- **Goal:** Stream Hire stage changes into the seeker outcome ledger within 5 minutes, without a tracker read.
- **Acceptance criteria:**
  - Publisher follows the `FrameListingPublisher` outbox-and-revision pattern.
  - Proposed subject `svc.opportunities.ats.application.stage_changed.v1` (or the name chosen in P0-05) is registered.
  - Matching consumer records the event with an idempotent dedupe key.
  - Duplicate replay writes each milestone once.
  - Frame consumer has retries and a dead-letter path.
- **Files / packages:** `apps/ats/service/business/listing_publisher.go`, new publisher/consumer, `pkg/events`, `apps/matching`, `pkg/applications`
- **Dependencies:** P0-06
- **Metric it moves:** Outcome tracking; Automation

### P0-08 — Keep tracker pull as idempotent fallback

- **Status:** `[x] Done` — PR [#549](https://github.com/stawi-opportunities/opportunities/pull/549); released in v8.3.57, tracker fallback remains idempotent with the shared stage dedupe key.
- **Phase:** 0
- **Goal:** Keep `syncHireApplications` only as a fallback while the stream is introduced.
- **Acceptance criteria:**
  - Tracker list still fills gaps if the stream missed an event.
  - Fallback uses the same dedupe keys as the stream, so a later stream delivery does not duplicate the milestone.
- **Files / packages:** `apps/matching/service/http/v1/me_tracker.go`, `pkg/applications`
- **Dependencies:** P0-07
- **Metric it moves:** Outcome tracking

### P0-09 — Write email signals to the outcome ledger

- **Status:** `[x] Done` — PR [#534](https://github.com/stawi-opportunities/opportunities/pull/534); released in v8.3.57, tracked email signals write ledger evidence and the live outcome metrics endpoint answers 200.
- **Phase:** 0
- **Goal:** Detected and confirmed email interviews, offers, and rejections become ledger evidence.
- **Acceptance criteria:**
  - `maybeAutoApply` and `ConfirmSignal` call `OutcomeStore.Record` with a dedupe key per signal.
  - Unconfirmed linked signals record `email_detected`; confirmed signals record `email_confirmed`.
  - Retries do not double count.
  - Tracker behaviour stays: auto-apply still sets a stage only when the seeker has not set one.
- **Files / packages:** `pkg/emailinsight/worker.go`, `pkg/emailinsight/service.go`, `pkg/applications`
- **Dependencies:** P0-05
- **Metric it moves:** Outcome tracking; Automation

### P0-10 — Confirm mailbox integration in production

- **Status:** `[x] Done` — production state recorded in [connected-email.md](../ops/connected-email.md): `MAILBOX_SERVICE_URI` is configured, `MAILBOX_OAUTH_PROVIDERS` is empty (IMAP/SMTP only), and forwarding stays off until the inbound bridge exists.
- **Phase:** 0
- **Goal:** Know whether mailbox intake is on in production, and enable forwarding aliases once the inbound bridge exists.
- **Acceptance criteria:**
  - Record whether `MAILBOX_SERVICE_URI` and `MAILBOX_OAUTH_PROVIDERS` are set in production.
  - Forwarding aliases stay off until the inbound bridge exists.
- **Files / packages:** `docs/ops/connected-email.md`, matching config; cluster access required
- **Dependencies:** none (operator / cluster)
- **Metric it moves:** Outcome tracking

### P0-11 — Show free seekers their top matches with reasons

- **Status:** `[x] Done` — PR [#541](https://github.com/stawi-opportunities/opportunities/pull/541); released in v8.3.57, free shortlist visibility (1-3) with fit reasons is live and server-enforced.
- **Phase:** 0
- **Goal:** Free seekers can see their top 1 to 3 matches and the fit reason.
- **Acceptance criteria:**
  - `ui/data/free_tier.json` and `pkg/freetier` allow a free shortlist of 1 to 3 matches.
  - Each visible match shows the fit reason.
  - Server enforcement matches the UI.
  - Positioning and pricing copy are updated with the code (`docs/marketing/positioning.md`).
- **Files / packages:** `ui/data/free_tier.json`, `pkg/freetier`, matching handlers, `ui/app`, `docs/marketing/positioning.md`
- **Dependencies:** none
- **Metric it moves:** Trust and safety; Matching quality (visibility)

### P0-12 — Align the "best 2 matches" promise with what is sent

- **Status:** `[x] Done` — PR [#523](https://github.com/stawi-opportunities/opportunities/pull/523); released in v8.3.57, plan/site copy matches the shipped one-match alert behavior.
- **Phase:** 0
- **Goal:** Plan copy and delivery agree.
- **Acceptance criteria:**
  - Either copy no longer promises two matches, or `PaidAlertMaxMatches` is raised and alerts/digests send that many.
  - `ui/data/plans.json`, site copy, and `pkg/notify/catalog.go` match the code.
  - Stale "top-3" wording in `definitions/trustage/README.md` and `docs/ops/matching-pipeline.md` is corrected to the shipped cap.
- **Files / packages:** `pkg/matching/receipts.go`, `ui/data/plans.json`, `ui/content`, `pkg/notify/catalog.go`, `definitions/trustage/README.md`, `docs/ops/matching-pipeline.md`
- **Dependencies:** none
- **Metric it moves:** Trust and safety

### P0-13 — Re-check public healthz for header echo

- **Status:** `[x] Done` — live re-check on 2 Jan 2027: `GET https://api.stawi.org/opportunities/healthz` returns HTTP 200 JSON probe (`opportunities-api` health, database healthy) with no client-IP/header echo; the routing fix is live.
- **Phase:** 0
- **Goal:** Confirm the public `/opportunities/healthz` response, and stop any request-header echo.
- **Acceptance criteria:**
  - Live or local public healthz response is recorded.
  - If the body or headers echo client IP or Cloudflare headers, that echo is removed.
  - Probe behaviour stays suitable for Kubernetes.
- **Files / packages:** API / Frame health wiring; see [path-verification.md](path-verification.md)
- **Dependencies:** none
- **Metric it moves:** Trust and safety; Engineering

### P0-14 — Employer-verified label on Stawi Hire milestones

- **Status:** `[x] Done` — PR [#551](https://github.com/stawi-opportunities/opportunities/pull/551); released in v8.3.57, Stawi Hire milestones render as employer-verified with ATS source/date.
- **Phase:** 0
- **Goal:** The seeker's tracker shows Hire milestones as reported by the employer's ATS, with the ATS name and date.
- **Acceptance criteria:**
  - Hire-sourced milestones display as employer-verified / `ats_reported`.
  - Email-only or self-reported milestones are not labelled employer-verified.
- **Files / packages:** `apps/matching/service/http/v1/me_tracker.go`, `ui/app` tracker
- **Dependencies:** P0-07
- **Metric it moves:** Trust and safety; Outcome tracking

### P0-15 — Show email-detected interviews in the tracker

- **Status:** `[x] Done` — PR [#540](https://github.com/stawi-opportunities/opportunities/pull/540); released in v8.3.57, email-detected interviews are visible in the tracker with their evidence level.
- **Phase:** 0
- **Goal:** A seeker sees detected interview invitations marked as detected from email.
- **Acceptance criteria:**
  - Tracker shows the verification level.
  - Detected interviews are labelled as detected from email.
  - Ledger rows from P0-09 are visible to the seeker.
- **Files / packages:** `ui/app` tracker, `pkg/emailinsight`, `apps/matching/service/http/v1`
- **Dependencies:** P0-09
- **Metric it moves:** Trust and safety; Outcome tracking

---

## Phase 1 — Close the loop

### P1-01 — Mailbox linking quality and labelled sample

- **Status:** `[!] Blocked` — PR [#559](https://github.com/stawi-opportunities/opportunities/pull/559) released in v8.3.57: deterministic linking, persisted link method/confidence/evidence, per-kind thresholds and the synthetic 320-email harness are live. The real ≥300-email human-labelled sample is not available, so ≥90% production precision is not claimed; see [email-insight-eval.md](../ops/email-insight-eval.md).
- **Phase:** 1
- **Goal:** Measure and raise mailbox interview-detection precision.
- **Acceptance criteria:**
  - Deterministic linking: sender domain, thread continuity, role title similarity, timing after the application; link method stored.
  - Labelled sample of at least 300 job emails.
  - Precision and recall reported per kind; confidence thresholds tuned per kind.
  - Interview detection precision at least 90% on that sample (proposed Phase 1 exit).
- **Files / packages:** `pkg/emailinsight`
- **Dependencies:** P0-09, P0-10
- **Metric it moves:** Outcome tracking

### P1-02 — Fuse ATS and email evidence

- **Status:** `[x] Done` — PR [#552](https://github.com/stawi-opportunities/opportunities/pull/552); released in v8.3.57, per-milestone evidence fusion, conflict/dispute handling and unique/CAS keys are live; migration verification passed and outcome metrics answers 200.
- **Phase:** 1
- **Goal:** One fused evidence level per application and milestone, with conflict handling.
- **Acceptance criteria:**
  - Fusion rules and conflict table in [outcome-evidence.md](outcome-evidence.md) are implemented.
  - Unique keys and conditional updates; no advisory lock in `OutcomeStore.Record`.
  - Duplicate replay writes each milestone once.
  - Every ledger milestone has a fused evidence level.
- **Files / packages:** `pkg/applications/outcome_store.go`, `pkg/applications/outcome_models.go`
- **Dependencies:** P0-07, P0-09
- **Metric it moves:** Outcome tracking

### P1-03 — External ATS adapter pilot

- **Status:** `[!] Blocked` — two consenting external ATS employers and provider credentials are required before the pilot can start.
- **Phase:** 1
- **Goal:** Pilot a generic normalised ATS-event adapter with consenting employers.
- **Acceptance criteria:**
  - Two providers piloted, chosen from Greenhouse, Lever, Workable, SmartRecruiters and BambooHR according to what those employers use.
  - Employer consent and revocation stored.
  - Signature or credential checks; stale replays rejected.
  - Unlinked events go to the seeker, not guessed.
  - Providers without webhooks are pulled on a Trustage schedule registered at setup.
- **Files / packages:** new adapter package, `pkg/applyengine` (link only), `apps/matching`, `definitions/trustage`
- **Dependencies:** P0-05, P0-07; consenting employers
- **Metric it moves:** Outcome tracking

### P1-04 — Seeker confirm and correct prompts

- **Status:** `[x] Done` — PR [#543](https://github.com/stawi-opportunities/opportunities/pull/543); released in v8.3.57, one-tap confirm/correct prompts and ledger corrections are live; WhatsApp prompts remain gated by P1-09.
- **Phase:** 1
- **Goal:** Seekers can confirm or correct detected outcomes in the app and on WhatsApp.
- **Acceptance criteria:**
  - One-tap confirm or correct prompt.
  - Corrections recorded in the ledger.
  - WhatsApp path stays off until WhatsApp is enabled (P1-09).
- **Files / packages:** `ui/app`, `pkg/emailinsight`, matching HTTP, WhatsApp assistant when on
- **Dependencies:** P0-15
- **Metric it moves:** Outcome tracking; Trust and safety

### P1-05 — Interview invitation notices

- **Status:** `[x] Done` — PR [#550](https://github.com/stawi-opportunities/opportunities/pull/550); released in v8.3.57, interview-invitation notices use stored time/location/link and all new templates were ensured live after restart.
- **Phase:** 1
- **Goal:** Tell the seeker promptly about detected interview invitations, with time, place, and link.
- **Acceptance criteria:**
  - Notice uses `event_time`, `location`, and `meeting_link` already stored on the signal.
  - Delivery uses existing notification paths; no bare goroutine.
- **Files / packages:** `pkg/emailinsight`, `pkg/notify`, matching alerts/outbox
- **Dependencies:** P0-09
- **Metric it moves:** Automation; Trust and safety

### P1-06 — Assisted apply for external jobs

- **Status:** `[x] Done` — PR [#548](https://github.com/stawi-opportunities/opportunities/pull/548); released in v8.3.57, assisted apply pack, deadline reminders and conditional hear-back prompt are live with no background auto-apply.
- **Phase:** 1
- **Goal:** External applications get a prepared pack, deadline reminders, and a "did you hear back?" prompt when neither an ATS event nor an email signal arrives.
- **Acceptance criteria:**
  - Uses `pkg/applyengine`; no background auto-apply.
  - Prompt fires only when no ATS event and no email signal arrived.
- **Files / packages:** `pkg/applyengine`, `pkg/reminders`, tracker UI
- **Dependencies:** P0-07, P0-09
- **Metric it moves:** Automation; Outcome tracking

### P1-07 — Managed-plan workbench

- **Status:** `[x] Done` — PR [#539](https://github.com/stawi-opportunities/opportunities/pull/539); released in v8.3.57, Managed workbench and `managed_app_records` are live; the proposed 1-business-day measurement begins with live fulfilment volume.
- **Phase:** 1
- **Goal:** Record Managed-plan fulfilment in the system.
- **Acceptance criteria:**
  - Queue of Managed subscribers.
  - Staff-made applications recorded with actor staff.
  - Outcomes tracked like any other application.
  - Staff record an application within 1 business day (proposed automation exit; measure after launch).
- **Files / packages:** `apps/matching`, admin UI, `pkg/applications`
- **Dependencies:** P0-05
- **Metric it moves:** Automation; Monetisation fit

### P1-08 — East Africa and empty-occupation supply

- **Status:** `[~] In progress` — Work.co.ug, Work.tz, WorkRwanda and the Uganda HCM portal were added with tested recipes in PR [#547](https://github.com/stawi-opportunities/opportunities/pull/547) and released in v8.3.57; the `TestSupplementCatalogue` coverage measurement still needs the eval catalogue/gateway environment before the ≤45% target can be claimed.
- **Phase:** 1
- **Goal:** Raise coverage by adding sources, not by weakening fit rules.
- **Acceptance criteria:**
  - New sources chosen with `GET /_admin/matches/supply-gaps`.
  - Each source measured with `TestSupplementCatalogue` before seeding.
  - Focus: Uganda, Tanzania, Rwanda, and eval occupations with no supply (nurses, pharmacist, farm manager, electrician, teacher).
  - Eval empty-shortlist rate at most 45% after this work (proposed Phase 1 exit).
- **Files / packages:** `seeds/`, `pkg/recipe`, `tests/eval/matching`, crawl admin
- **Dependencies:** sourcing capacity
- **Metric it moves:** Matching quality

### P1-09 — WhatsApp, Swahili assistant, and Swahili UI start

- **Status:** `[!] Blocked` — PR [#554](https://github.com/stawi-opportunities/opportunities/pull/554) released in v8.3.57: Swahili UI strings and language switch are live. WhatsApp/Meta enablement remains operator-blocked on Meta verification, template approval, credentials and production flags.
- **Phase:** 1
- **Goal:** Turn on built WhatsApp and Swahili assistant paths, and start Swahili UI strings.
- **Acceptance criteria:**
  - Owner checklist in `docs/ops/whatsapp-owner-checklist.md` completed, including Meta verification.
  - WhatsApp and Swahili assistant on.
  - First Swahili UI strings landed in `ui/app/src/i18n/strings.ts`.
- **Files / packages:** WhatsApp matching paths, `ui/app/src/i18n/strings.ts`, `docs/ops/whatsapp-owner-checklist.md`
- **Dependencies:** Meta verification (operator)
- **Metric it moves:** Fairness; Automation

### P1-10 — Hold discriminatory ads before publishing

- **Status:** `[x] Done` — PR [#531](https://github.com/stawi-opportunities/opportunities/pull/531); released in v8.3.57, discriminatory-hold reasons reuse the hidden-for-review path and are live.
- **Phase:** 1
- **Goal:** Moderators see ads that restrict by gender, age, tribe, or religion before publishing.
- **Acceptance criteria:**
  - Such ads are held, with a reason visible to moderators.
  - Holds reuse the existing hidden-for-review path where possible.
- **Files / packages:** `pkg/crawlaccept`, `pkg/jobqueue`, admin moderation
- **Dependencies:** none
- **Metric it moves:** Fairness; Trust and safety

### P1-11 — Data controls page

- **Status:** `[x] Done` — PR [#537](https://github.com/stawi-opportunities/opportunities/pull/537); released in v8.3.57 and live-verified with mailbox/grant listing, export and revoke/delete behavior.
- **Phase:** 1
- **Goal:** Seekers can see connected mailboxes, grants, export, and delete.
- **Acceptance criteria:**
  - Page lists connected mailboxes and grants.
  - One-click export works.
  - Disconnect and delete still revoke access.
- **Files / packages:** `ui/app/src/components/settings/SettingsEmail.tsx`, matching `/me/email*`
- **Dependencies:** P0-10
- **Metric it moves:** Trust and safety

### P1-12 — Replace outcome-store and matching locks

- **Status:** `[x] Done` — PRs [#524](https://github.com/stawi-opportunities/opportunities/pull/524), [#525](https://github.com/stawi-opportunities/opportunities/pull/525), [#542](https://github.com/stawi-opportunities/opportunities/pull/542) and [#558](https://github.com/stawi-opportunities/opportunities/pull/558); released in v8.3.57, outcome-store and matching writes are lock-free with concurrency tests and zero remaining locks.
- **Phase:** 1
- **Goal:** Remove advisory and row locks from outcome recording and matching writes.
- **Acceptance criteria:**
  - `pkg/applications/outcome_store.go`, `pkg/matching/feedback.go`, `pkg/matching/location_nudge.go`, and related matching lock sites use unique constraints, idempotent inserts, and conditional updates.
  - Concurrency integration tests prove no duplicate milestones or lost updates.
- **Files / packages:** `pkg/applications`, `pkg/matching`
- **Dependencies:** P0-02, P1-02
- **Metric it moves:** Engineering

### P1-13 — Replace remaining locks

- **Status:** `[x] Done` — PR [#558](https://github.com/stawi-opportunities/opportunities/pull/558); released in v8.3.57, the engineering guard reports `locks: {}` with live migrations applied.
- **Phase:** 1
- **Goal:** Bring advisory and row locks to zero.
- **Acceptance criteria:**
  - Remaining sites from the P0-01 inventory, including `pkg/jobqueue`, `pkg/frontier`, `pkg/leasedoutbox`, ATS repositories, and others, no longer take database locks.
  - Each replacement has a concurrency test.
  - CI allowlist from P0-02 is empty for locks.
- **Files / packages:** remaining files in the P0-01 inventory
- **Dependencies:** P1-12
- **Metric it moves:** Engineering

### P1-14 — Move periodic sweeps to Trustage

- **Status:** `[x] Done` — PRs [#544](https://github.com/stawi-opportunities/opportunities/pull/544), [#553](https://github.com/stawi-opportunities/opportunities/pull/553) and [#555](https://github.com/stawi-opportunities/opportunities/pull/555); released in v8.3.57, Trustage verifies all 31 workflows ACTIVE and executing with service auth, bare goroutines are zero, and the 16 remaining ticker sites are documented frame-managed background loops or CLI heartbeats.
- **Phase:** 1
- **Goal:** Periodic work runs on Trustage, not in-process tickers.
- **Acceptance criteria:**
  - ATS post expiry, payment polling, alert outbox draining, and other periodic sweeps from the inventory run as Trustage schedules registered idempotently at setup, or as Frame queue consumers where the work is event-driven.
  - In-process periodic tickers outside frame-managed queue consumers are gone.
  - Bare goroutine count is zero.
- **Files / packages:** `apps/ats/cmd/main.go`, `apps/matching/service/alerts/alerts.go`, `definitions/trustage`, remaining ticker sites
- **Dependencies:** P0-03, P0-04, P0-02
- **Metric it moves:** Engineering; Automation

### P1-15 — Why-you-matched on every visible match

- **Status:** `[x] Done` — PR [#541](https://github.com/stawi-opportunities/opportunities/pull/541); released in v8.3.57, visible matches (including the free shortlist) include a grounded fit reason.
- **Phase:** 1
- **Goal:** Every visible match, including free ones, shows why the seeker matched.
- **Acceptance criteria:**
  - 100% of visible matches show a reason.
  - Free shortlist from P0-11 is included.
- **Files / packages:** `ui/app`, matching explanation payloads
- **Dependencies:** P0-11
- **Metric it moves:** Fairness; Trust and safety

---

## Phase 2 — Prove results

### P2-01 — Interview Pass pilot

- **Status:** `[!] Blocked` — legal review of seeker pricing in Kenya/Uganda and the P1-03 outcome foundation remain pending; not launched early.
- **Phase:** 2
- **Goal:** Pilot a local-currency Interview Pass in Kenya and Uganda with automatic refunds.
- **Acceptance criteria:**
  - Price in local currency, paid by mobile money.
  - Automatic refund when no undisputed `ats_reported` or corroborated interview is recorded in 30 days.
  - Email-only or self-reported interviews never withhold the refund.
  - Open dispute delays the decision by at most 7 days; unresolved disputes refund the seeker.
  - 14-day no-questions refund kept.
  - Refunds reconciled with billing credit notes.
  - Legal review of seeker pricing in Kenya and Uganda completed before launch.
- **Files / packages:** `pkg/billing`, matching billing HTTP, `ui/data/plans.json`, outcome ledger
- **Dependencies:** P1-01, P1-02, P1-03; legal review
- **Metric it moves:** Monetisation fit; Trust and safety

### P2-02 — Public transparency page

- **Status:** `[x] Done` — PR [#564](https://github.com/stawi-opportunities/opportunities/pull/564); released in v8.3.57, the daily suppressed snapshot, public `/transparency` API, `/transparency/` page and Trustage `opportunities.transparency.snapshot` workflow are live; a snapshot was generated and served with real zero figures and withheld median.
- **Phase:** 2
- **Goal:** Publish ATS-confirmed and two-source verified outcomes, with small-group suppression.
- **Acceptance criteria:**
  - Page shows ATS-confirmed and two-source verified interviews and hires, median time to interview, refund rate, and scam listings removed.
  - Figures come from aggregate queries with small-group suppression.
  - Email-only outcomes, if shown, are a separately labelled figure.
  - Page updated daily by a Trustage schedule registered at setup.
  - Figures reconcile with ledger and billing.
- **Files / packages:** public site, matching admin aggregates, `definitions/trustage`
- **Dependencies:** P1-02
- **Metric it moves:** Trust and safety; Monetisation fit

### P2-03 — Fairness audit and report

- **Status:** `[~] In progress` — PR [#565](https://github.com/stawi-opportunities/opportunities/pull/565); released as matching v8.3.58 and live-verified (`GET /public/fairness-report` and `/_admin/fairness/report` return 200; `/fairness/` is live). Aggregate metrics, exposure, k>=5 suppression, >5pp human-review candidates and the CI fixture are live; the live report truthfully shows `insufficient_data` because school tier is unavailable and no exposure cell meets the suppression threshold, so live gaps are not claimed yet.
- **Phase:** 2
- **Goal:** Measure match and interview rates by proxy groups, and exposure across comparable listings.
- **Acceptance criteria:**
  - Aggregate-only measurement by graduation year band, school tier, and occupation.
  - Exposure measurement across comparable listings.
  - Mitigations where gaps exceed 5 points.
  - First fairness report published.
  - Fairness eval can run in CI.
- **Files / packages:** `tests/eval`, matching metrics, public report
- **Dependencies:** P1-02
- **Metric it moves:** Fairness

### P2-04 — Scam classifier

- **Status:** `[~] In progress` — PR [#545](https://github.com/stawi-opportunities/opportunities/pull/545); released in v8.3.57 with deterministic fixture thresholds, but the live 95% fee-ask recall and 24-hour removal SLA remain unmeasured claims.
- **Phase:** 2
- **Goal:** Combine regex holds, user flags, and source reputation into a scam classifier.
- **Acceptance criteria:**
  - Classifier uses `pkg/crawlaccept/hold.go`, flags, and source reputation.
  - At least 95% of fee-asking ads held before publishing (proposed 5/5 exit).
  - Confirmed scam listings removed within 24 hours of the first report (proposed).
- **Files / packages:** `pkg/crawlaccept`, `pkg/domain/flag.go`, moderation
- **Dependencies:** none beyond current holds and flags
- **Metric it moves:** Trust and safety

### P2-05 — Verified-employer badges

- **Status:** `[x] Done` — PR [#556](https://github.com/stawi-opportunities/opportunities/pull/556); released in v8.3.57, verified-employer badges and revocation are live, and the ATS->matching employer-standing internal endpoint answered 200 with the service-ats token.
- **Phase:** 2
- **Goal:** Badge employers that pass verification checks.
- **Acceptance criteria:**
  - Badge shown to seekers and employers.
  - Revocation path exists.
- **Files / packages:** Hire / ATS employer profile, public listing UI
- **Dependencies:** P2-04
- **Metric it moves:** Trust and safety

### P2-06 — Scam-job guarantee

- **Status:** `[~] In progress` — PR [#562](https://github.com/stawi-opportunities/opportunities/pull/562); released in v8.3.57, the sweep/endpoints and tables are live and the `invoice_refund` grant was verified live (billing answers domain 404, not permission denied). No live confirmed-scam refund case has occurred yet, and SLA publication waits on P3-06.
- **Phase:** 2
- **Goal:** Refund the seeker's plan payment for the month if they applied through Stawi CV to a listing later confirmed as a scam.
- **Acceptance criteria:**
  - Refund issued automatically when the listing is confirmed as a scam and the seeker applied through Stawi CV.
  - Handling time meets the published SLA once P3-06 exists; until then, record the time.
- **Files / packages:** billing refunds, flags/moderation, applications
- **Dependencies:** P2-04
- **Metric it moves:** Trust and safety

### P2-07 — Matching coverage without losing precision

- **Status:** `[~] In progress` — PR [#563](https://github.com/stawi-opportunities/opportunities/pull/563); released in v8.3.57 with automatic widen recovery and a deterministic <=30% fixture gate, while the real production eval on the 2026-11-29 snapshot is still 29/41 empty pending P1-08 supply and a refreshed catalogue snapshot.
- **Phase:** 2
- **Goal:** Improve coverage while keeping precision thresholds.
- **Acceptance criteria:**
  - Uses widen suggestions (`pkg/matching/widen.go`) and feedback-derived eval cases.
  - Eval empty-shortlist rate at most 30% (proposed Phase 2 exit).
  - Precision and glaring-match CI thresholds stay in place.
- **Files / packages:** `pkg/matching`, `tests/eval/matching`
- **Dependencies:** P1-08
- **Metric it moves:** Matching quality

### P2-08 — Hire stories with consent

- **Status:** `[x] Done` — PR [#560](https://github.com/stawi-opportunities/opportunities/pull/560); released in v8.3.57, consent-first hire stories with withdrawal/revocation are live; `/public/hire-stories` answered 200 (`stories: []`) and `/stories/` is live, with no story possible without an active consent record.
- **Phase:** 2
- **Goal:** Publish hire stories only with written seeker consent.
- **Acceptance criteria:**
  - Consent record kept for every story.
  - No story without that record.
- **Files / packages:** public site, consent storage
- **Dependencies:** P1-02
- **Metric it moves:** Trust and safety

---

## Phase 3 — Scale outcome pricing

### P3-01 — Employer success fees

- **Status:** `[ ] Open`
- **Phase:** 3
- **Goal:** Charge employers once per verified hire that has stood for 30 days.
- **Acceptance criteria:**
  - Fee only when the hire is `ats_reported` or corroborated and has stood for 30 days.
  - Charged to employers, not seekers.
  - Idempotency key `hire:{application}`; at most one charge per application.
  - Retracted hires reverse unpaid fees; paid fees reverse as credit notes.
- **Files / packages:** `apps/ats` billing emitter, billing, outcome ledger
- **Dependencies:** P2-01, P1-03
- **Metric it moves:** Monetisation fit

### P3-02 — Further external ATS providers

- **Status:** `[ ] Open`
- **Phase:** 3
- **Goal:** Add providers through the same normalised adapter as employers request them.
- **Acceptance criteria:**
  - New provider is a translator onto the normalised event shape.
  - At least two external ATS providers live (5/5 outcome exit; Phase 1 pilots count if still live).
- **Files / packages:** external ATS adapter
- **Dependencies:** P1-03
- **Metric it moves:** Outcome tracking

### P3-03 — Affiliate growth on verified outcomes

- **Status:** `[ ] Open`
- **Phase:** 3
- **Goal:** Pay referrers only on invoices that survive the refund window, and outcome bonuses only on verified interviews or hires.
- **Acceptance criteria:**
  - Paid-invoice commissions from `svc.billingevents.invoice.paid`, reversed on `credit_note.issued`.
  - Commissions held until the refund window closes.
  - Outcome bonus once per referred seeker, only for undisputed `ats_reported` or corroborated interview or hire, after the 30-day dispute window.
  - Referral terms published.
- **Files / packages:** billing events, `antinvestor/service-affiliate` integration
- **Dependencies:** P2-01; affiliate service live
- **Metric it moves:** Monetisation fit

### P3-04 — Independent verification

- **Status:** `[ ] Open`
- **Phase:** 3
- **Goal:** Invite an independent reviewer or university career office to check published outcome and fairness numbers against anonymised aggregates.
- **Acceptance criteria:**
  - Review findings published.
  - Reviewer sees anonymised aggregates only.
- **Files / packages:** transparency page, fairness report
- **Dependencies:** P2-02, P2-03
- **Metric it moves:** Trust and safety

### P3-05 — Coverage and fairness targets

- **Status:** `[ ] Open`
- **Phase:** 3
- **Goal:** Meet the proposed 5/5 matching and fairness exits.
- **Acceptance criteria:**
  - Empty-shortlist rate at most 20% on a refreshed eval of at least 100 CVs.
  - Exposure balancing if gaps remain.
  - Full Swahili UI.
  - Match-rate and interview-rate gaps under 5 percentage points, or explained and mitigated.
- **Files / packages:** `pkg/matching`, `seeds/`, `ui/app/src/i18n`, eval
- **Dependencies:** P2-03, P2-07, P1-09
- **Metric it moves:** Matching quality; Fairness

### P3-06 — Publish and meet SLAs

- **Status:** `[ ] Open`
- **Phase:** 3
- **Goal:** Publish moderation and refund handling times, and meet them.
- **Acceptance criteria:**
  - SLAs published.
  - Measured handling times meet the published SLAs.
- **Files / packages:** public site, moderation, billing refunds
- **Dependencies:** P2-02, P2-06
- **Metric it moves:** Trust and safety

### P3-07 — Hold 5/5 on live data

- **Status:** `[ ] Open`
- **Phase:** 3
- **Goal:** Every category meets its 5/5 exit criteria on live data for at least two consecutive months.
- **Acceptance criteria:**
  - Each category's proposed exit criteria in [roadmap-to-5.md](roadmap-to-5.md) measured on live data.
  - Two consecutive months at those exits.
- **Files / packages:** metrics, transparency page, eval
- **Dependencies:** P3-01 through P3-06
- **Metric it moves:** all categories
