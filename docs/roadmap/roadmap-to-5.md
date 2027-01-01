# Roadmap to 5/5

The plan runs in four phases over about 12 months (**estimate**, assuming a small team of 3 to 5 engineers plus sourcing and moderation capacity). It closes the outcome loop first, because every later promise, including outcome pricing, refunds, affiliate payouts and public stats, depends on knowing what happened after a match. Outcome detection uses two complementary sources: ATS event streams from Stawi Hire and, later, from external ATS systems that consenting employers connect, plus the mailbox service. Either source can record an outcome on its own, and agreement between them gives the strongest evidence. Engineering-rule fixes start in Phase 0 so later work is built on portable, lock-free code.

**What 5/5 means here.** A 5 means the category meets measurable exit criteria on live data, not just that the code exists. Targets below are **proposed** thresholds for Peter to confirm; they are estimates, not measurements.

Agent-ready items, with ids, files, and acceptance criteria, are in [backlog.md](backlog.md). Outcome design is in [outcome-evidence.md](outcome-evidence.md).

## What 5/5 means in each category

| Category | Now | 5/5 exit criteria (proposed) |
|---|---|---|
| Matching quality | 3 | On a refreshed eval of at least 100 CVs across KE, UG and other markets: empty-shortlist rate at most 20% (now 29 of 41, about 71%), precision@3 at least 0.90, precision@10 at least 0.88, glaring wrong matches in top 10 at most 2%, strict precision@3 at least 0.60. Live seeker feedback: not-for-me rate at most 15%. |
| Automation | 3 | At least 90% of new listings matched to eligible seekers within 1 hour without a refresh. At least 80% of employer responses (interviews, offers, rejections, hires) that reached the ledger were recorded automatically from ATS events or the mailbox, without the seeker typing them. Managed-plan applications recorded by staff in the system within 1 business day. Every periodic job on Trustage. |
| Fairness | 3 | Match-rate and interview-rate gaps between audited proxy groups under 5 percentage points, or explained and mitigated. Exposure gap between comparable listings under 10%. 100% of matches show a reason, and seekers can ask why a job did not match. Discriminatory ads held before publishing. Swahili UI shipped. |
| Outcome tracking | 2 | Hire stage changes in the outcome ledger within 5 minutes; external ATS webhooks within 15 minutes. At least 70% of active seekers' applications covered by Stawi Hire, a connected external ATS or an opted-in mailbox. At least two external ATS providers live. Mailbox interview detection precision at least 90% on a labelled sample. Every outcome carries a verification level and confidence; zero duplicate milestones; conflicts between ATS and email under 3%, with 95% resolved within 7 days. |
| Monetisation fit | 2 | At least one live outcome-backed offer with automatic refunds. Interview rate and refund rate published. Employer success-fee option live. Prices shown in local currency with mobile money. |
| Trust and safety | 3 | Confirmed scam listings removed within 24 hours of the first report, and at least 95% of fee-asking ads held before publishing. Public transparency page live. Verified-employer badges. Scam-job guarantee honoured automatically. |
| Engineering | 3 | 0 advisory or row locks, 0 bare goroutines, 0 in-process periodic tickers outside frame-managed queue consumers, enforced by CI checks. Matching eval and fairness eval run in CI. |

## Score path by phase

Scores after each phase are **estimates** of what the phase's exit metrics should support.

| Category | Now | Phase 0 | Phase 1 | Phase 2 | Phase 3 |
|---|---|---|---|---|---|
| Matching quality | 3 | 3 | 4 | 4 | 5 |
| Automation | 3 | 3 | 4 | 5 | 5 |
| Fairness | 3 | 3 | 4 | 4 | 5 |
| Outcome tracking | 2 | 4 | 4 | 5 | 5 |
| Monetisation fit | 2 | 2 | 3 | 4 | 5 |
| Trust and safety | 3 | 4 | 4 | 5 | 5 |
| Engineering | 3 | 4 | 5 | 5 | 5 |

Using ATS streams and the mailbox together moves outcome tracking to 4 already in Phase 0, when Stawi Hire events and email signals first reach the ledger, and brings both outcome tracking and automation to 5 in Phase 2. The current scores are unchanged because the two sources are not yet fused.

## Timeline

| Phase | When (estimate) | Focus |
|---|---|---|
| Phase 0: Foundations and measurement | Weeks 1 to 4 | Baselines, Stawi Hire event stream, mailbox-to-ledger link, evidence ladder, engineering inventory and CI guards, first trust fixes |
| Phase 1: Close the loop | Months 2 to 3 | Evidence fusion, external ATS adapter pilot, mailbox detection quality, supply for East Africa, WhatsApp and Swahili, locks and goroutines to zero |
| Phase 2: Prove results | Months 4 to 6 | Interview Pass pilot, fairness audit and report, scam classifier, employer verification, public stats |
| Phase 3: Scale outcome pricing | Months 7 to 12 | Employer success fees, affiliate growth on verified outcomes, third-party verification, coverage and fairness targets |

## Phase 0: Foundations and measurement (weeks 1 to 4)

Work items:

- Baselines: rerun the matching eval on a fresh catalogue snapshot, count locks, goroutines and tickers exactly, and record current outcome coverage from `GET /_admin/applications/outcomes/metrics`.
- Stream Hire stage changes to the outcome ledger: add an outbox row in `applicationRepository.Transition` (`apps/ats/service/repository/application.go`), publish through a Frame queue like `FrameListingPublisher`, and consume in matching, instead of syncing on tracker reads (`syncHireApplications` in `apps/matching/service/http/v1/me_tracker.go`).
- Define the normalised ATS-event shape and the five evidence levels in `pkg/applications/outcome_models.go`, mapping existing `platform_confirmed` records to `ats_reported`, so external ATS adapters can be added without changing the ledger.
- Write email signals to the outcome ledger: add `email_detected` and `email_confirmed` verification levels, and call `OutcomeStore.Record` from `maybeAutoApply` and `ConfirmSignal` (`pkg/emailinsight`).
- Confirm whether the mailbox integration is enabled in production, and enable forwarding aliases once the inbound bridge exists.
- Show free seekers their top 1 to 3 matches with the fit reason (`ui/data/free_tier.json`, `pkg/freetier`).
- Fix the "best 2 matches" copy or raise `PaidAlertMaxMatches` (`pkg/matching/receipts.go`). Stop `/opportunities/healthz` echoing request headers.
- Engineering: inventory every lock, bare goroutine and ticker; add CI checks that fail on new ones; move the detached crawler boot reconcile (`apps/crawler/cmd/main.go`) and background refresh goroutines (`pkg/definitions/r2.go`, `pkg/memconfig/memconfig.go`, `pkg/analytics/client.go`) into frame-managed work.

Dependencies: cluster access to confirm production settings; no product dependency.

Done when: Hire outcomes reach the ledger within 5 minutes without a tracker read; email-detected interviews appear in the ledger with a verification level; duplicate replay tests write each milestone once; baselines published internally; CI blocks new locks, goroutines and tickers.

Trust signals shipped: employer-verified label on Stawi Hire milestones; free seekers see real matches with reasons; a seeker sees detected interview invitations in their tracker marked as detected from email; the "best 2 matches" promise matches what is sent.

## Phase 1: Close the loop (months 2 to 3)

Work items:

- Mailbox detection quality: deterministic application and employer linking, a labelled sample of at least 300 job emails to measure precision and recall per kind, and confidence thresholds tuned per kind.
- Fuse ATS and email evidence per application and milestone, with conflict handling, using unique keys and conditional updates.
- Build the generic external ATS-event adapter and pilot it with a few consenting employers. Pilot two providers, chosen from Greenhouse, Lever, Workable, SmartRecruiters and BambooHR according to what those employers use. Pull from any provider without webhooks on a Trustage schedule.
- Seeker confirmation prompts in the app and on WhatsApp; corrections recorded in the ledger.
- Interview invitation notices to the seeker with time, place and link.
- Assisted apply for external jobs: prepared packs, deadline reminders, and a "did you hear back?" prompt when neither an ATS event nor an email signal arrives (`pkg/applyengine`).
- Managed-plan workbench: subscriber queue, staff-made applications recorded with actor staff, outcomes tracked like any other.
- Supply: add sources for Uganda, Tanzania, Rwanda and the eval's empty occupations, guided by `GET /_admin/matches/supply-gaps`; test new sources with `TestSupplementCatalogue` before seeding.
- Turn on WhatsApp and the Swahili assistant (`docs/ops/whatsapp-owner-checklist.md`), and start Swahili UI strings (`ui/app/src/i18n/strings.ts`).
- Moderator check for ads restricting by gender, age, tribe or religion, before publishing.
- Engineering: replace advisory and row locks with unique constraints, idempotent inserts and conditional updates (portable GORM); move periodic sweeps such as ATS post expiry, payment polling and alert outbox draining to Trustage schedules registered at setup, or to frame queue consumers where they are event-driven. Target: locks from about 63 uses to 0, bare goroutines from about 12 to 0, periodic tickers from 26 to 0.

Dependencies: Phase 0 ledger wiring and Hire stream; consenting employers for the external ATS pilot; Meta verification for WhatsApp; sourcing capacity.

Done when: mailbox interview detection precision at least 90% on the labelled sample; at least two external ATS providers piloted; at least 50% of active seekers' applications covered by ATS events or an opted-in mailbox; every ledger milestone has a fused evidence level; eval empty-shortlist rate at most 45%; engineering counts at zero.

Trust signals shipped: "Detected from your email" labels with confirm buttons; two-source verified label when ATS and email agree; employer-verified label for connected external ATS employers; "why you matched" on every visible match, including free ones; a data controls page listing connected mailboxes, grants and a one-click export; scam and discriminatory-ad holds visible to moderators with reasons.

## Phase 2: Prove results (months 4 to 6)

Work items:

- Interview Pass pilot in Kenya and Uganda, priced in local currency and paid by mobile money, with automatic refund when no undisputed `ats_reported` or corroborated interview is recorded in 30 days.
- Public transparency page: ATS-confirmed and two-source verified interviews and hires, median time to interview, refund rate, scam listings removed, all from aggregate queries with small-group suppression.
- Fairness audit: match and interview rates by proxy groups such as graduation year band, school tier and occupation, measured in aggregate only; exposure measurement across comparable listings; mitigations where gaps exceed 5 points.
- Scam classifier combining the regex holds (`pkg/crawlaccept/hold.go`), user flags and source reputation; verified-employer badges for employers that pass checks.
- Scam-job guarantee: if a seeker applied through Stawi CV to a listing later confirmed as a scam, refund the seeker's plan payment for that month.
- Matching: improve coverage without losing precision, using widen suggestions (`pkg/matching/widen.go`) and feedback-derived eval cases.

Dependencies: Phase 1 outcome coverage and detection precision; legal review of seeker pricing in Kenya and Uganda.

Done when: outcome tracking and automation meet their 5/5 exit criteria; no money or public figure is based on email-only or self-reported outcomes; Interview Pass refunds run automatically and are reconciled with billing credit notes; transparency page live and updated daily by a Trustage schedule; first fairness report published; eval empty-shortlist rate at most 30%.

Trust signals shipped: public transparency page split into employer-verified and two-source verified counts, Interview Pass refund promise, scam-job guarantee, verified-employer badges, published fairness report, hire stories only with written seeker consent.

## Phase 3: Scale outcome pricing (months 7 to 12)

Work items:

- Employer success fees on Stawi Hire and connected external ATS systems: employers pay a fee per hire only when it is `ats_reported` or corroborated and has stood for 30 days, which fits Kenya's rule that agencies charge their principals. Reuse the `hire:{application}` idempotency key.
- Add further external ATS providers through the same normalised adapter as employers request them.
- Affiliate growth through `antinvestor/service-affiliate`, paying referrers only on paid invoices that survive the refund window and, for outcome bonuses, on `ats_reported` or corroborated interviews.
- Third-party or community verification: invite an independent reviewer or university career office to check the published outcome and fairness numbers against anonymised aggregates.
- Coverage and fairness targets: empty-shortlist rate at most 20%, exposure balancing if gaps remain, full Swahili UI.
- Service levels: publish moderation and refund handling times, and meet them.

Dependencies: Phase 2 pilot results; employer demand on Stawi Hire; affiliate service live.

Done when: every category meets its 5/5 exit criteria on live data for at least two consecutive months.

Trust signals shipped: independent verification statement, published SLAs, outcome-based employer pricing, referral rewards tied to verified outcomes.

## Top risks and mitigations

| Risk | Mitigation |
|---|---|
| Local job supply stays thin, so coverage targets are missed | Use supply-gap data to choose sources; measure each new source before seeding; add employer posts through Hire. |
| Few seekers connect a mailbox, so outcome coverage stays low | ATS events cover applications to connected employers without a mailbox. Offer forwarding aliases, explain the privacy limits clearly, and add WhatsApp "did you hear back?" prompts as a fallback. |
| Classifier mistakes create false interviews and wrong refunds | Labelled evaluation, verified-sender and link checks, seeker confirmation, and money decisions only on ATS-confirmed or corroborated outcomes. |
| External ATS employers are slow to connect, or send forged or mislinked events | The mailbox still covers those applications. Verify webhook signatures, store employer consent and revocation, and send uncertain links to the seeker. A disputed milestone pauses money and public counts. |
| Employers inflate or retract hires | Require hires to stand for 30 days before a success fee, show the seeker every employer-reported outcome, and reverse retracted outcomes through corrections and credit notes. |
| Seekers distrust mailbox access | Read-only scopes, job-mail-only analysis, short body cache, visible grants, disconnect and delete. |
| Outcome pricing conflicts with local rules on charging seekers | Legal review in Kenya and Uganda; employer-side success fees; refunds rather than penalties. |
| Removing locks introduces races | Replace each lock with a unique constraint or conditional update plus idempotency keys, and prove it with concurrency integration tests. |
| Raising coverage lowers precision | Keep eval thresholds for precision and glaring matches in CI while coverage improves. |
