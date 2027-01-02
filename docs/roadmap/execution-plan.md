# Streamlined execution plan — from working product to usable, robust placement

**Status:** proposed delivery sequencing for the [roadmap to 5/5](roadmap-to-5.md) and [agent backlog](backlog.md). No product claims or thresholds change here; proposed targets remain proposed until Peter confirms them.
**Baseline:** `main` at `23f4510d` (the roadmap commit). The backlog contains **45 items** (`P0-01`…`P0-15`, `P1-01`…`P1-15`, `P2-01`…`P2-08`, `P3-01`…`P3-07`).

## Single aligned view

- **Work items and status:** [backlog.md](backlog.md) only (45 roadmap items). Status links live there.
- **Sequencing, owner gates, deferred work:** this file (all 45 items are placed in Trains 0–3 below).
- **Applicant audit detail and non-overlapping extensions:** [the AU-01…AU-15 audit](../superpowers/specs/2027-01-01-applicant-usefulness-audit.md), reconciled item-by-item in section 4 below.
- No second queue: every AU item either maps to roadmap items or is an explicit extension scheduled in a train here.

## 1. What the roadmap says, in one paragraph

Stawi CV already discovers, deduplicates and explains jobs well, and the applicant product now has a tracker, follow-up/interview/offer workflow, reminders, mailbox insights and consent-first apply foundations. The new audit says the limiting problem is no longer the tracker surface: it is **supply/coverage** (29 of 41 eval CVs get no match), **outcome evidence that only syncs on tracker reads**, **free seekers seeing no matches/reasons**, and **engineering debt** (locks, bare goroutines, in-process periodic tickers). The 45-item backlog fixes those across four phases, but doing items in numeric order or starting Phase 2/3 monetisation before the outcome loop and coverage exist would produce claims we cannot verify.

## 2. Streamlining principles

1. **Usable before expansive.** Get the seeker journey to a truthful, low-effort, observable end-to-end loop first: see a credible match → understand why → apply/prepare → outcome automatically recorded → notified.
2. **Outcome loop is the spine.** Hire events + mailbox evidence must reach one ledger automatically, with evidence levels and idempotent dedupe, before refunds, success fees, public stats or affiliate rewards can be built.
3. **Trust fixes are not deferred.** Honest plans/alert copy, free shortlist with reasons, and data controls are small and unlock trust immediately.
4. **Robustness is a gate, not cleanup later.** Do not allowlist our own recent violations. Fix locks and periodic workers in the first train, then keep CI guards green.
5. **Supply is a parallel workstream.** Coverage cannot be fixed by ranking changes; sourcing for Uganda/Tanzania/Rwanda and empty occupations starts early and runs alongside engineering.
6. **One PR per backlog item** per [AGENTS.md](../../AGENTS.md); group items into review/merge trains only to avoid shipping half-wired vertical slices or leaving unstable dependencies on `main`.
7. **Defer monetisation/fairness public reporting until the ledger and coverage are trustworthy.** P2/P3 work starts only after the usability gate below.

## 3. Immediate findings from studying the new docs against current `main`

These need action before or alongside the first backlog items:

| Finding | Why it matters | Streamlined action |
|---|---|---|
| `pkg/reminders/closure.go` uses `FOR UPDATE OF a SKIP LOCKED`; `pkg/applications/outcome_store.go` uses `pg_advisory_xact_lock` + `SELECT … FOR UPDATE`. | The new AGENTS.md says **no database locks of any kind**; the roadmap's Phase 0/1 makes lock elimination a scored exit. | Fix the newly added reminder/closure lock and outcome-store lock in the first train; add CI guard only after fixing new sites so they are not frozen into the allowlist. |
| Reminder-delivery and job-closure workers were added as in-process repeating background work in matching. | The rule is periodic work on Trustage registered idempotently at setup; P1-14 makes ticker count zero. | Move reminder delivery / closure sweep to Trustage schedules (or event-driven frame queue consumers) in the first hardening train; avoid expanding in-process tickers meanwhile. |
| Email-derived insights stop at tracker stage updates; they do not write the outcome ledger. | Outcome tracking remains `platform_confirmed`/`candidate_reported` only; mailbox is not yet evidence. | First outcome train: `P0-05` → `P0-09` → `P0-15` → `P1-04` → `P1-05`. |
| Stawi Hire stage changes are pull-only (`syncHireApplications` on tracker open). | Employer-confirmed milestones are lost if the seeker never opens the tracker; no automatic outcomes. | First outcome train in parallel: `P0-06` → `P0-07` → `P0-08` → `P0-14`. |
| `ui/data/free_tier.json` still has `visibleMatches: 0`; free seekers see no shortlist/reasons. | This is the biggest trust/activation blocker in the applicant product, but it reverses a recorded owner decision. | Confirm the free-tier change with the owner, then ship `P0-11` + `P1-15` early as one UX train (implementation PRs may stay separate). |
| Plans/marketing promise “best 2 matches” while `PaidAlertMaxMatches = 1`; docs still say top-3. | Broken promise erodes trust and is cheap to fix. | Do `P0-12` immediately using the copy-fix direction; raising the cap waits for an owner pricing decision. |
| Production mailbox: `MAILBOX_SERVICE_URI` is configured; provider OAuth (`MAILBOX_OAUTH_PROVIDERS`) is empty, so only IMAP/SMTP is exposed. Forwarding bridge is not built. | Email coverage is limited until operator OAuth secrets are present; forwarding stays off. | Record `P0-10` finding, keep provider OAuth as an operator dependency; do not block engineering on it. |
| Supply is thin in UG/TZ/RW and empty occupations; eval snapshot is old. | No amount of matching polish creates interviews where listings do not exist. | Rerun baseline (`P0-01`) and start `P1-08` sourcing discovery in parallel from week 1; keep `P2-07` for after supply work. |
| `P0-11` asks for a free shortlist, but `ui/data/free_tier.json` records a **2026-12-09 owner decision** that free seekers get no automatic matching (`visibleMatches: 0`). `P0-12` also offers a choice (change copy or change `PaidAlertMaxMatches`). | These are product/pricing decisions, not purely engineering cleanup. Implementing them silently would reverse an owner decision or change plan value. | Treat `P0-11` and the chosen direction of `P0-12` as **owner-confirmation gates** before coding them. The copy-fix direction in `P0-12` needs no pricing decision and can ship immediately. |
| The repo now has two overlapping applicant backlogs: roadmap `P0/P1/...` items and the earlier `AU-01`…`AU-15` audit backlog. | Agents could work the same gap twice, or skip an applicant-critical gap that neither list clearly owns. | Reconcile them explicitly in section 4; roadmap backlog stays the execution source, and the AU audit keeps detailed acceptance criteria and non-overlapping extensions. |

## 4. Reconciliation with the applicant audit backlog (`AU-01`…`AU-15`)

[`docs/roadmap/backlog.md`](backlog.md) is the execution source for work items. The [applicant usefulness audit](../superpowers/specs/2027-01-01-applicant-usefulness-audit.md) remains the detailed acceptance checklist and owns gaps the new roadmap does not cover. Do not run both lists as independent queues:

- If an AU item maps to roadmap items, work the roadmap item(s) and use the AU item for detail/verification until the combined outcome is live.
- If an AU item is an **extension**, schedule it only in the train shown below; it is not part of the core roadmap exit until folded into a roadmap item or promoted by the maintainer.
- If the roadmap does not mention an applicant-critical capability, keep it visible here rather than silently dropping it.

| AU item | Roadmap coverage | Disposition |
|---|---|---|
| AU-01 Gmail/Microsoft OAuth | `P0-10` records production state; enablement is operator work | Blocked on operator secrets; keep as production dependency, not an engineering blocker for other items. |
| AU-02 Actionable email-signal notifications | `P0-09`, `P0-15`, `P1-04`, `P1-05` cover ledger write, tracker visibility, confirm/correct and interview notices | Partial overlap; extend `P1-05`/outbox routing to the other material signal kinds (offer, rejection, assessment, recruiter request) or keep AU-02 as the acceptance list. |
| AU-03 Live Hire projection + candidate booking | `P0-06`, `P0-07`, `P0-08`, `P0-14` cover automatic candidate-visible milestones | Partial overlap; **candidate interview booking/reschedule/cancel from Stawi CV is not in the roadmap backlog** and stays as an AU-03 extension in Train 2. |
| AU-04 Tailored application pack + versioning | `P1-06` covers prepared pack for assisted external applications | Partial overlap; explicit job-tailored CV/note generation and document versioning/export-delete are not specified in the roadmap backlog. Fold into `P1-06` or keep as AU-04 extension in Train 2. |
| AU-05 External submission connectors | Not covered by `P1-03` (that item is for incoming outcome events, not submission) | Separate extension. Keep assisted/deeplink behaviour; only official API/partner connectors, no browser automation. Defer past the usable core (Train 3). |
| AU-06 Active Jobs list + prepare hook | Not explicit; adjacent to `P0-11`, `P1-15`, `P1-06` | Keep as AU-06 extension in Train 2 after free shortlist and `P1-06`. |
| AU-07 Follow-up thread context | Not explicit | Train 2 quality increment after the email/ATS outcome streams are unified. |
| AU-08 LLM interview prep + employer research cache | Not explicit | Train 2 quality increment; no external research cache until trust/privacy rules exist. |
| AU-09 WhatsApp templates + local quiet hours | `P1-09` covers WhatsApp/Swahili enablement | Partial overlap; timezone-aware quiet hours and approved notification templates are not explicit in the roadmap and should be folded into `P1-09` or kept as AU-09 in Train 2. |
| AU-10 Live ATS closure checks | Not explicit; `P0-06`/`P0-07` events may carry closure, and `P1-14` owns sweep scheduling | Keep as AU-10 follow-up to `P0-07`; `P1-14` schedules the sweep, AU-10 defines live ATS verification. |
| AU-11 Outcome feedback loop + external verification | `P1-02`, `P1-03`, `P2-07` cover fusion, external events and feedback-derived eval cases | Partial overlap; do not feed outcomes into ranking until fused evidence is live. Keep external-verification UX as an extension only if needed before `P1-03`. |
| AU-12 Auto-apply UX completion | `P1-06` covers assisted apply; `AU-04`/`AU-05` feed the flow | Fold review/consent UI into `P1-06`; keep connector-dependent parts with AU-04/AU-05. |
| AU-13 Fit evidence recompute/eval | `P1-15` covers why-you-matched on visible matches; `P2-07` covers feedback eval | Partial overlap; legacy recompute/optional LLM wording is a Train 2/3 extension after `P1-15`. |
| AU-14 Ops observability/alerts | Not explicit in roadmap backlog (only `P0-01` recording) | Prerequisite for trustworthy live verification; schedule in Train 1/2 alongside workers and closure sweep, not after monetisation. |
| AU-15 Outcome metric rollups | `P0-01` records current coverage; `P2-02` needs aggregates for public stats | Defer materialised rollups until outcome volume justifies them; keep raw-ledger reconciliation before any public figure. |

## 5. Streamlined work trains

Each train is a merge order, not a single PR. Items keep their backlog IDs and statuses.

### Train 0 — Truth, foundations and immediate debt (start now, 1–2 weeks)

**Goal:** no new bad patterns; honest copy/free visibility; baselines known; production facts recorded.

1. **Rework before allowlist (blocking debt; explicit dependency-order exception):**
   - Replace `pkg/reminders/closure.go` row locks and `pkg/applications/outcome_store.go` advisory/row locks with unique constraints/conditional updates (first slice of `P1-12`; concurrency tests). These are recent additions and should be fixed **before** `P0-02` freezes the allowlist.
   - Move reminder-delivery and closure-sweep periodic loops to Trustage schedules or event-driven consumers (first slice of `P1-14`).
   - `P0-01` record the exact lock/goroutine/ticker inventory and run the fresh matching eval + current outcome coverage.
   - `P0-02` CI guards once the new reminder/closure/outcome sites are clean; allowlist only pre-existing legacy sites.
2. **Baseline and check:**
   - `P0-10` record production mailbox setting and provider status; keep forwarding off until inbound bridge exists.
   - `P0-13` re-check public `/opportunities/healthz` response and remove header echo if observed.
3. **Applicant truth fixes:**
   - `P0-12` **copy-fix direction** can ship immediately: make plans/site/docs promise what is actually sent (one match), or choose raising `PaidAlertMaxMatches` only after an owner pricing decision.
   - `P0-11` show free seekers top 1–3 matches with fit reasons — **owner-confirmation gate** because it reverses the recorded 2026-12-09 decision; include `P1-15` so free matches never ship without reasons.
4. **Evidence foundation:**
   - `P0-05` define evidence levels (`candidate_reported`, `email_detected`, `email_confirmed`, `ats_reported`, `corroborated`) and normalised ATS-event shape; map existing `platform_confirmed` to `ats_reported`.

**First five actionable PRs:**
1. `P0-12` honest alert copy (copy direction only).
2. First slice of `P1-12`: lock-free `OutcomeStore.Record` + concurrency tests.
3. First slice of `P1-14`: Trustage/frame-managed reminder-delivery and closure-sweep loops.
4. `P0-01` baseline/inventory + `P0-02` CI guards (allowlist only legacy sites).
5. `P0-05` evidence levels + normalised ATS-event shape.

In parallel, start `P0-06` (once `P0-05` design is agreed) and `P1-08` sourcing research. Defer `P0-11` coding until the owner confirms reversing the free-tier decision.

**Exit gate:** CI blocks new locks/goroutines/tickers; no new lock/ticker debt from reminder/closure work; fresh baselines recorded; copy honest; free shortlist visible with reasons (if approved); evidence model merged.

### Train 1 — Close the outcome loop (core automation, 2–4 weeks)

**Goal:** outcomes reach the ledger automatically from both sources, idempotently, with seeker-visible evidence and notifications.

1. **Stawi Hire event stream**
   - `P0-06` transaction outbox in `applicationRepository.Transition` (seeker-visible payload only).
   - `P0-07` publisher/consumer stream to matching with idempotent dedupe, retries, dead-letter path; no locks.
   - `P0-08` keep tracker pull as idempotent fallback with shared dedupe keys.
   - `P0-14` employer-verified (`ats_reported`) labels on Stawi Hire milestones.
2. **Mailbox-to-ledger**
   - `P0-09` write `email_detected`/`email_confirmed` evidence from `maybeAutoApply` and `ConfirmSignal` with per-signal dedupe.
   - `P0-15` show email-detected interviews in tracker with verification label.
   - `P1-04` one-tap confirm/correct prompts in app (WhatsApp path waits for P1-09).
   - `P1-05` prompt interview invitation notices using stored `event_time`, `location`, `meeting_link`.
3. **Fusion and lock-free outcome store**
   - `P1-02` fuse ATS + email evidence per application/milestone, conflict table, conditional updates; unique constraints replace the outcome-store advisory lock.
   - Finish `P1-12` remaining matching locks (`feedback.go`, `location_nudge.go`, etc.) with concurrency tests.
4. **Quality measurement**
   - `P1-01` deterministic linking (sender domain, thread, role, timing), labelled sample of ≥300 emails, per-kind confidence thresholds; start once `P0-09` PR is in review.

**Exit gate:** Hire milestone reaches ledger within 5 minutes without tracker read; email-detected interview appears in ledger/tracker with level; duplicate replay writes once; `P0-09`/`P0-07` tests prove idempotency; no advisory/row locks in outcome path; no new in-process periodic tickers.

### Train 2 — Applicant completeness and operational reliability (2–4 weeks)

**Goal:** applicants can finish external applications with help, see data controls, receive timely notices; system runs on approved patterns and holds discriminatory ads.

1. **External application help & managed fulfilment**
   - `P1-06` assisted apply for external jobs: pack, deadline reminders, “did you hear back?” prompt only when neither ATS nor email event arrived; no background auto-apply.
   - `P1-07` Managed-plan workbench: subscriber queue, staff-made applications with actor staff, outcomes tracked like any other.
2. **Trust and controls**
   - `P1-11` data controls page (connected mailboxes/grants/export/delete; reuse existing Settings Email/account controls).
   - `P1-10` hold discriminatory ads before publishing, reusing hidden-for-review path.
   - `P2-04` scam classifier (can start in parallel once Phase 0 sanity checks are green; trust/safety is core, not a growth feature).
3. **Reach**
   - `P1-09` enable WhatsApp + Swahili assistant and land first Swahili UI strings when Meta verification/owner checklist is ready; otherwise ship Swahili strings independently.
   - `P1-08` sourcing for Uganda/Tanzania/Rwanda and empty occupations (parallel sourcing track, measured with `TestSupplementCatalogue`; do not weaken fit rules).
4. **Engineering burn-down**
   - `P0-03`/`P0-04` frame-manage crawler boot reconcile and refresh loops.
   - `P1-13` replace remaining lock sites with unique constraints/conditional updates + concurrency tests.
   - `P1-14` move remaining periodic sweeps (ATS post expiry, payment polling, alert outbox, reminders/closure) to Trustage schedules or frame queue consumers; bare goroutine count to zero.

**Exit gate:** external assisted apply, managed workbench, data controls and discriminatory-ad holds live; WhatsApp/Swahili path unblocked or explicitly operator-blocked; lock/goroutine/ticker counts at zero or documented exceptions; sourcing progress measured against eval coverage.

### Train 3 — Prove results and grow (only after Trains 0–2 exit)

1. `P1-03` external ATS adapter pilot (two consenting providers; signature/consent/revocation; stale replay rejection; unlinked events to seeker).
2. `P2-07` matching coverage while holding precision (after `P1-08` supply).
3. `P2-01` Interview Pass + legal review (requires fused `ats_reported`/corroborated evidence).
4. `P2-02` public transparency page (scheduled aggregation; only verified outcomes headline).
5. `P2-03` fairness audit/report and `P2-08` consented hire stories.
6. `P2-05` verified-employer badges and `P2-06` scam-job guarantee.
7. Phase 3 items only after Phase 2 exits: `P3-01` employer success fees, `P3-02` more ATS providers, `P3-03` affiliate outcome bonuses, `P3-04` independent verification, `P3-05` coverage/fairness targets, `P3-06` SLAs, `P3-07` hold 5/5.

## 6. Explicitly deferred from the "usable and robust" milestone

Do **not** start these while Trains 0–2 are open; they depend on data or trust foundations and would distract from applicant usefulness:

- `P2-01` Interview Pass (needs fused outcome evidence + legal review).
- `P2-02` public transparency page (needs ≥2 months trustworthy ledger and suppression rules).
- `P2-03` fairness report / `P3-04` independent verification / `P3-07` 5/5 hold (need long-window live data).
- `P2-05` verified-employer badges and `P2-06` scam guarantee (after classifier/trust pipeline).
- `P2-08` hire stories (consent data not yet collected).
- `P3-01` employer success fees, `P3-02` further ATS providers, `P3-03` affiliate growth, `P3-05` long-term coverage/fairness, `P3-06` SLAs.

`P1-07` Managed workbench and `P1-03` external ATS pilot are deferred to Train 2/3 respectively, because they need staff workflow/consenting employers; they are not blockers to a usable seeker-facing core.

AU-only workflow extensions (booking, tailored document versions, active-jobs list, follow-up/prep polish, external submission connectors, live closure checks, metric rollups) are not part of the core backlog unless folded into an owning roadmap item; they are listed in section 4 so they are neither lost nor mistaken for duplicate roadmap work.

## 7. Parallel tracks and ordering summary

| Order | Track | Items | Notes |
|---|---|---|---|
| 0 | **Foundations & truth** | `P0-01`, `P0-02` (after new violations fixed), `P0-05`, `P0-10`, `P0-11` (owner gate), `P0-12`, `P0-13`, `P1-15` | Some can run in parallel: copy/healthz/baseline independent; evidence model blocks outcome work. |
| 1 | **Hire outcome stream** | `P0-06`, `P0-07`, `P0-08`, `P0-14` | Sequential; `P0-08` can be in same train, not left indefinitely. |
| 1 | **Email outcome stream** | `P0-09`, `P0-15`, `P1-04`, `P1-05`, `P1-01` | Overlaps with Hire stream only via `P0-05`/`P1-02`; file ownership mostly separate. |
| 1 | **Fusion & lock-free** | `P1-02`, `P1-12` | Needs both streams; replace outcome-store lock first. |
| 2 | **Applicant help/trust** | `P1-06`, `P1-07`, `P1-11`, `P1-10`, `P2-04`, `P1-09` | Parallel with engineering burn-down; `P1-09` waits on Meta/owner checklist for WhatsApp part. |
| 2 | **Supply/reach** | `P1-08` | Start source research immediately; merge only measured, tested sources. |
| 2 | **Engineering burn-down** | `P0-03`, `P0-04`, `P1-13`, `P1-14` | `P0-03`/`P0-04` early; `P1-14` includes recently added reminder/closure periodic loops. |
| 3 | **Proof & growth** | `P1-03`, `P2-*`, `P3-*` | Gated on Train 0–2 exit criteria and operator/legal dependencies. |

### Item count sanity
- Phase 0: 15 items; Phase 1: 15; Phase 2: 8; Phase 3: 7; total 45.
- **Usable/robust core (Trains 0–2):** 31 Phase 0/1 items plus `P2-04` (selected trust fix) and the non-monetisation share of Phase 1; all other Phase 2/3 items explicitly deferred above.
- Do not let the 15 Phase 1 items become a serial queue: the three lanes above execute in parallel except where `P1-02` joins `P0-07` + `P0-09`.

## 8. Operator/external dependencies to track separately

These cannot be completed by code alone; keep them visible in weekly planning but do not block engineering work that does not depend on them:

| Dependency | Blocks | Owner/status |
|---|---|---|
| Gmail/Microsoft OAuth client secrets in Settings Service + `MAILBOX_OAUTH_PROVIDERS` | Mainstream mailbox coverage (`P0-10`/`P1-01` usefulness) | Operator; currently provider OAuth empty, only IMAP/SMTP visible |
| Mailbox inbound forwarding bridge | Forwarding aliases for seekers without OAuth/IMAP | Engineering (not in this repo) |
| WhatsApp Meta template approval + owner checklist | `P1-09` WhatsApp delivery | Operator/Meta |
| Two consenting external ATS employers + provider credentials | `P1-03` external ATS pilot, `P3-02` | Business/partnerships |
| Legal review of seeker pricing in Kenya/Uganda | `P2-01` Interview Pass | Legal/operator |
| Sourcing capacity/time | `P1-08` supply and eval coverage | Sourcing/ops |
| Fresh catalogue snapshot for eval | `P0-01` baseline accuracy | Ops/cluster access |

## 9. Definition of "fully functionally usable and robust" (gate before Phase 2/3)

The applicant system is considered functionally usable and robust when all of these are true on live data:

1. **Discovery trust:** a free seeker can see 1–3 matches with fit reasons (subject to the owner confirming the free-tier change); paid/free copy matches actual alert caps; `P0-11`, `P0-12`, `P1-15` live.
2. **Apply path:** seeker can use Stawi CV/Hire apply end-to-end, external jobs get assisted pack/reminder prompts, and Managed plan work is recorded in-system (`P1-06`, `P1-07`).
3. **Outcome evidence:** Hire stage changes reach the outcome ledger within 5 minutes without tracker reads; email-detected/confirmed outcomes are recorded with evidence level, visible to the seeker, and duplicate replays write once (`P0-06`–`P0-09`, `P0-14`, `P0-15`, `P1-02`).
4. **Reliability:** no advisory/row locks in outcome/reminder paths; no new locks/goroutines/tickers; periodic sweeps on Trustage or frame consumers; CI guards active (`P0-02`, `P1-12`–`P1-14`; P0-03/04 as applicable).
5. **Trust/data controls:** connected mailbox/grants/export/delete page live; discriminatory ads held; scam classifier operational; copy promises verified (`P1-10`, `P1-11`, `P2-04`).
6. **Coverage:** fresh eval baseline recorded, supply sourcing underway with measured improvement; targets explicitly tracked (not necessarily final 20% until Phase 3).

Only then should the team scale Phase 2 monetisation/fairness/public-proof work. This keeps the next work focused on making the product **useful and truthful for applicants first**, with robustness built into the same trains.
