# Platform audit

Findings from the read-only audit of commit `649df741` (1 Jan 2027). Scores and the verdict are in [README.md](README.md). Path checks against current `main` are in [path-verification.md](path-verification.md).

## How the pipeline works today

1. **Jobs come in.** Crawlers and connectors (`apps/crawler`, `pkg/connectors`, `pkg/recipe`) accept structured listings only (`pkg/crawlaccept/accept.go`). Employer posts from Stawi Hire and the self-serve post-job flow go through `pkg/jobqueue/employer_post.go`. Duplicates merge on a hard key (`pkg/domain/dedupe.go`, `pkg/jobqueue/identity.go`). Crawl cadence adapts to source freshness (`pkg/freshness/scheduler.go`). Listings expire when unseen for 7 days and missed by 2 crawls, or unseen for 30 days (`pkg/jobqueue/expire.go`, `DefaultExpiryPolicy`).

2. **Scam and quality checks.** Ads that ask the applicant to pay a fee, recruit for pyramid schemes, or give only a phone number are stored hidden for a moderator (`pkg/crawlaccept/hold.go`, `HoldReason`). Moderators and posters are notified through an outbox (`pkg/postreview/postreview.go`). Signed-in users can flag listings, and 3 open scam flags hide one (`pkg/domain/flag.go`, `apps/api/cmd/flags_admin.go`).

3. **Seekers come in.** CV upload and LLM sectioning run as queued jobs (`apps/matching/service/business/cvupload`). A matching persona combines CV qualifications, stated preferences and a chat digest (`pkg/placement/summary.go`, `persona.go`), and is embedded into `candidate_match_indexes`.

4. **Matching and ranking.** pgvector retrieval, then seeker fit rules: location, language, seniority and occupation blocks, with title and semantic similarity blended and calibrated (`pkg/matching/fit.go`, `Fit`). The 70% show floor applies. Matches are generated when the seeker refreshes or a paid digest runs (`pkg/matching/invoke.go`). Live fan-out of new listings (Path A) is off by default in code, though the matching-pipeline doc says production turns it on.

5. **Explanation and feedback.** Each match carries a one-line reason (`matchWhy` in `fit.go`) and a structured explanation of met requirements and gaps (`pkg/matching/explanation.go`, `BuildFitExplanation`). Seekers vote Good match or Not for me; repeated wrong-location votes quietly reduce on-site roles in that country, visibly and reversibly (`pkg/matching/location_nudge.go`).

6. **Notifications.** Paid alerts name one strong match (fit at least 85%), and digests run on Trustage (`apps/matching/service/alerts/alerts.go`, `definitions/trustage`). Free seekers get at most one delayed teaser every 48 hours. Channel routing for WhatsApp and SMS exists (`pkg/notify/channels.go`), but WhatsApp is built and switched off (`docs/ops/whatsapp-owner-checklist.md`).

7. **Applying.** On Stawi Hire jobs, seekers apply in the platform (`ApplyToJob`). The consent-first apply engine submits only to Stawi jobs and only after explicit confirmation; external and third-party ATS jobs get a prepared pack and the official link (`pkg/applyengine`, `docs/ops/auto-apply.md`). There is no background auto-apply.

8. **Employer handoff and outcomes.** Stawi Hire tracks applied, screen, interview, offer and hired with append-only stage history (`apps/ats/service/models/stages.go`). The seeker-side outcome ledger records applied, interview, offer and hired, marked platform-confirmed or candidate-reported (`pkg/applications/outcome_models.go`). Connected email can suggest stage updates from employer replies (`pkg/emailinsight`).

## Strengths

- Clean, structured ingestion with dedupe, adaptive recrawl and expiry, so seekers waste less time and data on dead or repeated adverts.
- Matching is deterministic, testable and explainable: fit rules in `pkg/matching/fit.go`, reasons in `explanation.go`, score breakdowns stored for operators (`pkg/matching/score.go`, `Result`).
- A real offline eval with 41 African CVs, hard rules written independently of the matcher, and regression thresholds (`tests/eval/matching`).
- Seeker feedback loops back into matching, with row-level security on votes and privacy-preserving exports (`docs/ops/matching-pipeline.md`, Match feedback).
- Scam holds tuned for East African informal ads, including Swahili phrases such as lipa ada (`pkg/crawlaccept/hold.go`).
- Consent is designed in: auto-apply needs opt-in and confirmation per attempt; employers can add talent only if the seeker opted in (`apps/ats/service/business/interviews.go`, `AddTalent`).
- Privacy basics: account export and delete cover outcomes and auto-apply tables; the privacy policy says profiles are not shared with employers without the seeker's action.
- Payments fit the market in part: mobile money in KES, UGX, NGN and GHS at the day's rate (`ui/data/plans.json`, `mobileMoney`), and a 14-day no-questions refund (`ui/content/refunds.md`).
- Scheduling of digests, crawl maintenance, billing reconcile and feedback sweeps is on Trustage (`definitions/trustage`).

## Weaknesses

- Coverage is low: 29 of 41 eval CVs get nothing, and Uganda, Tanzania and Rwanda supply is small.
- Free seekers see no shortlist at all (`ui/data/free_tier.json`, `visibleMatches` 0), only a count capped at 6 and a delayed teaser, so they cannot judge match quality before paying.
- Most applications leave the platform to external sites, so their outcomes are only known if the seeker reports them.
- Hire milestones reach the outcome ledger only when the seeker lists their tracker (`syncHireApplications` in `apps/matching/service/http/v1/me_tracker.go`). **Inference:** a seeker who never opens the tracker leaves employer-confirmed interviews and hires unrecorded.
- The Managed plan (US$97 a month, "Our team applies for you") has no staff workflow in the repo that the audit could find: no queue of Managed subscribers, no record of applications made by staff. **Inference:** fulfilment is manual and outside the system, so it cannot be measured.
- No automatic scam classifier; detection relies on regex holds and user flags (`docs/marketing/positioning.md` says so).
- The UI ships English only (`ui/app/src/i18n/strings.ts`), while the WhatsApp assistant supports Swahili.
- Plans promise "Your best 2 matches, the moment they appear", but alerts and digests are capped at one match (`pkg/matching/receipts.go`, `PaidAlertMaxMatches = 1`).

## Fairness in detail

| Question | What the code does | Assessment |
|---|---|---|
| Bias in ranking | No gender, age or photo fields on candidate profiles. Ranking uses embeddings of the CV text (`pkg/placement/summary.go`, `buildQualifications` embeds up to 6,000 characters of CV), which can carry school names, graduation years and names. | **Inference:** proxy bias is possible and unmeasured. No fairness evaluation exists. |
| Location | `LocationFit` blocks on-site roles outside accepted countries; unknown location lowers fit by 10% (`fit.go`). | Sensible and seeker-controlled, including relocation and avoid lists. |
| Language | `LanguageFit` blocks postings in languages the seeker does not work in, but treats Swahili as workable for KE, TZ and UG seekers (`fit.go`, `homeLanguages`). | Good local judgement. |
| Explaining matches | One-line Why plus requirements met and gaps (`explanation.go`). | Strong for seekers; free seekers cannot see it because they see no shortlist. |
| Equal exposure | No exposure, impression or diversity logic found in `pkg/matching`. | Popular listings and active seekers are not balanced; employers get no fairness guarantee. |
| Spam applying | Stawi Hire limits a candidate to 20 applications per hour (`apps/ats/service/business/applications.go`, `ApplyRateLimit`). | Adequate for on-platform applies; external applies are not visible. |
| Discriminatory ads | Gender markers like `(m/w/d)` are stripped only for dedupe (`pkg/domain/dedupe.go`). No check found for ads that restrict by gender, age, tribe or religion. | Gap for fairness to seekers. |
| Employer consistency | Post review holds suspicious posts for moderators (`pkg/jobqueue/employer_post.go`). Paid posts buy visibility time, not ranking in matches, as far as the audit found. | Reasonable; moderator decisions are not audited for consistency in code. |
| Privacy and consent | Talent pool is opt-in and re-checked on add; feedback RLS; export and delete. | Good. |
| East Africa fit | Mobile money supported; WhatsApp and Swahili assistant built but off; English-only UI. | Partial. |

## Willingness to pay for results

| Offer | Price | Tied to |
|---|---|---|
| Stawi CV Starter | US$11 / month | Access: all matches, fit scores, alerts, how-to-apply |
| Stawi CV Managed | US$97 / month | A service: the team applies to 1 or 2 suitable opportunities; no interview or job promised |
| Stawi CV ATS report | US$7 once | A CV critique |
| Employer job post | First free for 7 days; US$7 for 14 days or US$13 a month | Listing time |
| BrighterMonday Kenya CV services | KES 390 a week, KES 910 a month, KES 2,600 for 3 months | CV tools |
| LinkedIn Premium Career | From US$39.99 a month | Insights, InMail, top-applicant signals |
| Fuzu premium (Business Daily, older article) | About KSh 999 a month | Competitor ranking and premium features |

Competitor prices come from brightermonday.co.ke/account/cv-services, premium.linkedin.com/careers/career and businessdailyafrica.com; the Fuzu figure is from an older article and may have changed. Kenya's Labour Institutions (Private Employment Agencies) Regulations, Legal Notice 110 of 2016, say agencies charge their principals, meaning employers, for placement. **Inference:** job seekers in Kenya are used to not paying for placement itself, so a seeker fee has to feel like a tool or service, and outcome pricing fits better on the employer side or as a refund promise.

- Today the seeker pays monthly for access, and the pricing page says neither plan promises an interview or a job.
- The outcome ledger could support outcome pricing, but only for Stawi Hire applications, and only when the seeker opens the tracker.
- Trust signals are good: named employers, real apply links, scam holds, and a 14-day refund whether or not the seeker found a job.
- **Inference:** a seeker in Kampala or Nairobi would gladly pay for a small, local-currency price, payment by mobile money, delivery on WhatsApp, applications done or made easy for them, and a clear promise such as "interview or your money back".

Further pricing, legal notes, and the proposed Interview Pass are in [pricing.md](pricing.md).

## Engineering and Peter's rules

- Tests: 788 test files against 744 source files, 183 of them integration tests, plus the matching eval and CI workflows. See [path-verification.md](path-verification.md) for a recount on the same commit.
- Database locks: about 63 lock uses across 31 files, including 16 advisory-lock calls. Examples: `pg_advisory_xact_lock` in `pkg/applications/outcome_store.go`, `pkg/matching/feedback.go`, `pkg/jobqueue/identity.go` and `apps/ats/service/repository/workspace.go`; `FOR UPDATE SKIP LOCKED` in `pkg/jobqueue/store.go`, `pkg/frontier/postgres.go` and `pkg/leasedoutbox`.
- Bare goroutines: about 12 in non-test code, for example `apps/crawler/cmd/main.go` line 701 (detached boot reconcile), `pkg/definitions/r2.go`, `pkg/memconfig/memconfig.go` and `pkg/analytics/client.go`. The discovery ones in `pkg/sourcediscovery` are bounded worker pools.
- Periodic tickers: 26 in non-test code. Many run inside frame-managed background loops (`pkg/background`), such as the alert outbox (`apps/matching/service/alerts/alerts.go`) and ATS post expiry and payment polling (`apps/ats/cmd/main.go`). They are managed, but they are in-process schedules rather than Trustage.
- Observability: Prometheus matching metrics (`pkg/matching/metrics.go`), feedback and outcome metrics endpoints, and OpenObserve alerts.
- Minor: the public `/opportunities/healthz` response echoes request headers, including client IP and Cloudflare headers. See [path-verification.md](path-verification.md): current Frame and matching handlers do not echo headers, and the live URL was not re-observed from this environment.

Hard rules for new work are in [AGENTS.md](../../AGENTS.md): no ad-hoc goroutines or tickers; periodic work on Trustage; no database locks.

## Biggest gaps blocking fair, automatic, paid-for-results placement

1. Not enough relevant local jobs, and low match coverage. Most eval seekers get an empty shortlist, and Uganda has about a ninth of Kenya's listings.
2. No closed loop from match to application to verified outcome. External applications leave the platform, Hire outcomes sync only on tracker reads, and the Managed plan's work is not recorded in code.
3. Pricing sells access, not results, and the free tier hides the very matches that would prove value.
4. Fairness is unmeasured: no bias audit of embeddings, no exposure balancing, no filter for discriminatory ads.
5. Local reach is limited while WhatsApp, SMS and Swahili stay switched off or unbuilt.
