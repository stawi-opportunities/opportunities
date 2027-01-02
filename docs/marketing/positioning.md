# Stawi CV: positioning and messaging

Status: adopted for the public site (stawicv.com), 2026-11-29.
Owner of the facts: this file. Each product claim below names the code that
makes it true. If the code changes, change this file and the copy together.

The product name comes from `ui/data/brand.json` (`name`: "Stawi CV", two
words, CV in capitals). Content strings write `{brand}`; templates read the
config. Never hard-code the name or the host.

## 1. Who it is for

Job seekers everywhere, at every level: from cooks, drivers, farm workers and
house helps to graduates and senior professionals. Many search on a phone,
often on a data budget, and apply to many adverts a week. We never present the
product as being for one country or continent; a page that names countries
names them because the jobs, or the ways to pay, are there. Secondary:
students looking for scholarships, and small firms and founders looking for
tenders and funding.

## 2. Their pains

What the research and the market say (sources at the end):

1. **Listings are scattered.** Jobs are spread across a dozen boards, company
   sites, newspapers and hundreds of WhatsApp and Telegram groups. Adverts are
   buried between messages and disappear before people can act on them.
2. **Fake jobs and scams.** Fake adverts copying real employers (supermarkets,
   hospitals, tax authorities) ask for "registration" or "processing" fees,
   documents, or lure people abroad. Warnings from employers and fact-checkers
   are constant.
3. **Expired and duplicate listings.** The same advert is reposted for weeks
   after it closed; people waste applications and data on dead jobs.
4. **Not knowing which jobs fit.** Hundreds of adverts, no way to tell which
   ones they have a real chance at.
5. **No time to search every day.** Good jobs fill fast; checking every source
   daily is a job in itself.
6. **Missing deadlines.** Public-sector and NGO adverts close within one or
   two weeks; people hear about them too late.
7. **Unclear how to apply.** "Send your CV and cover letter to ... quoting
   reference ..." is hidden in long descriptions; applications get rejected
   for missing a step.
8. **CVs rejected by ATS.** Banks, telcos, NGOs and multinationals screen CVs
   by software; a CV in two columns or without the job's words is never read.

## 3. What the product actually does (verified)

| Capability | True today | Evidence |
|---|---|---|
| Collects listings from job boards and some employer sites, on a 12-hour cycle (adaptive) | Yes | `seeds/**` (BrighterMonday KE/UG, Jobberman NG/GH, MyJobMag, Careers24 ...), `pkg/freshness/scheduler.go` |
| Does **not** read WhatsApp or Telegram | Correct, and a selling point | `pkg/sourceverify/blocklist.go` blocks social sources |
| Merges duplicates | Yes | `pkg/normalize/normalize.go` hard key |
| Takes down listings that close or vanish from their source | Yes (unseen 7 days, or past deadline) | `apps/crawler/service/retention_expire.go`; job pages 410 after the deadline (`functions/_lib/detail.ts`) |
| Every listing names who offers it and links to the real application | Yes (title, description, issuer and apply URL required) | `pkg/opportunity/verify.go`, `pkg/crawlaccept/accept.go` |
| Scam handling | Partial: user flags; 3 open flags hide a listing; admin triage. **No automatic scam classifier.** | `apps/api/cmd/flags_admin.go`, `pkg/domain/flag.go` |
| Matches jobs to the CV, 70% fit floor | Yes; on request (refresh, rematch) only for subscribers, new listings in the background for everyone | `pkg/matching/free_shortlist.go`, `invoke.go`, `apps/matching/service/http/me/v1/handlers.go` |
| Free: top matches on the dashboard (shipped `visibleMatches` 1, allowed 1 to 3), each with its fit reason and structured explanation when available; no fit score or direct apply URL; search every job yourself; further matches only as a count **capped at 6** | Yes, server-enforced; locked matches and their reasons never reach the client | `ui/data/free_tier.json`, `pkg/freetier`, `pkg/matching/free_shortlist.go`, `pkg/matching/fit_reason.go`, `apps/matching/service/http/v1/me_opportunities.go` |
| Free: no match alerts or digests; at most one sample strong match (fit >= 85%) per 48 h, 48 h after it was found, with the count of more strong matches; 10 saved jobs; no fit score, no apply URL | Yes, server-enforced | `apps/matching/service/alerts/alerts.go`, `me_saved_jobs.go`, `me_opportunities.go` |
| Paid: every match, fit score, how-to-apply text, alerts with the strongest new match (fit >= 85%, nothing sent when none qualify; on by default, can be turned off in Settings), digests twice daily/daily/weekly (same one-job cap), unlimited saves | Yes | `me_apply.go`, `alerts.go`, `pkg/matching/receipts.go`, `pkg/matching/digest_schedule.go` |
| Plans on sale | Starter (US$11 a month) and Managed (US$97 a month: everything in Starter, and the team applies for the subscriber) | `ui/data/plans.json` `offers.subscriptions`, `pkg/billing/catalog.go` `OfferedPlans` |
| Dedicated agent, priority alerts, auto-apply, interview prep | **No** | `Priority` is never read; `MeAgent` never filled; auto-apply off |
| US$7 ATS report: score /100 on 5 parts, priority fixes with a reason, keyword fit vs matched jobs (shortlist only for an unpaid buyer), emailed | Yes | `apps/matching/service/http/v1/ats_report.go`, `pkg/cv/scorer.go`, `pkg/cv/fixes.go` |
| ATS report rewrites (before/after) | **No** (`AttachRewrites` never called) | |
| Free CV ATS score | **No.** The free tool is the job-fit check (paste a job advert) | `apps/matching/service/http/v1/tools.go` |
| Payment | Hosted checkout (provider-neutral copy: the payment provider may change), US dollar prices. Kenya, Nigeria, Ghana, Uganda: mobile money in the local currency at the day's rate while the live capability says it collects there, or card in USD; elsewhere card in USD, with a rough local amount shown beside it | `ui/data/plans.json` `mobileMoney`, `pkg/fx`, `pkg/billing/pricing.go`, `payment_gateway.go` |
| Renewal | Card plans renew every month until cancelled; mobile money pays one month at a time (a pass bought before subscriptions still ends on its date); CV reports and job posts are paid once | `apps/matching/service/http/v1/billing_subscription.go` |
| Alert channels | **Email only** (WhatsApp/Telegram/SMS flags exist but nothing sends) | `pkg/notify` |
| Localisation | English only, so no hreflang | `ui/app/src/i18n/strings.ts` |
| Scholarships, tenders, funding, deals | Pages exist; only jobs and scholarships (DAAD) have seeded sources | `seeds/**`. Do not promise volume for tenders, funding, deals |
| Apply links are public | Yes: anyone signed in can open the employer page from a public job page | `OpportunityDetail.tsx`; the paywall is the how-to-apply text and the matches, not the link |

## 4. Pain → free → paid

The rule: the pain the page names is the one the payment removes. Free proves
the product solved it for *this* user (their CV, their matches); paying removes
the limit.

| Pain | Free shows it is solved (limited) | Paid gives the full relief |
|---|---|---|
| Not knowing which jobs fit | Top match(es) on the dashboard with the reason each fits, one sample strong match every 2 days, and "N more matches are waiting" | Starter: every match above 70%, each with a fit score |
| No time to search daily | One sample match at most every 2 days, 2 days after members | Your best match the moment it appears and a digest twice daily, daily or weekly |
| Missing deadlines | Closing date and days left on every listing; closed adverts removed | Alerts the day a match appears, not 2 days later, while the advert is still open |
| Unclear how to apply | Apply button to the employer's page | How to apply: the email steps, contacts and portal notes pulled out of the advert |
| CV rejected by ATS | Free job-fit check for one advert; free guide | US$7 ATS report: why the CV is filtered out and what to fix first |
| Scattered listings | Free, always: one list, every country page, search | (not sold; acquisition) |
| Scams, expired, duplicates | Free, always: named employer, real apply link, duplicates merged, closed adverts removed, flagging | (not sold; trust) |
| Too many saved jobs to track | 10 saved jobs | Unlimited saved jobs |

**The free shortlist and count.** Free seekers see their top matches on the
dashboard, each with the fit reason (and structured fit explanation when one
was persisted); the shipped `visibleMatches` is 1, within the allowed 1 to 3
(`ui/data/free_tier.json`, `pkg/freetier`). This reverses the recorded
2026-12-09 decision that set `visibleMatches` to 0, as directed by the owner
through roadmap P0-11/P1-15. Free seekers still get no on-demand matching:
`GET /candidates/match` runs no search and answers `subscription_required`
(while returning the stored free shortlist rows with reasons), and
`POST /api/me/matches/refresh` answers `subscription_required`.

The server sends the locked count capped at `lockedPreview` (6), so the true
message is "your top N matches, M more waiting (M ≤ 6)". Copy must not imply a
total. Locked matches and their reasons never reach the client (only a count),
and saved/applied rows that link to a locked match lose the link and reason.
Owner decision: raise `lockedPreview` or send the real total (`pkg/freetier`)
if "X matches found" is wanted; the strongest paywall is the real number.

**Managed.** On sale beside Starter (owner decision 2026-12-19), US$97 a
month: everything in Starter, and our team applies for the subscriber to at
least 1 to 2 suitable opportunities as they show up. People do the work, so
never call it automatic, and never promise an interview, a job or a number
per week. Every place that sells a subscription shows exactly these two
(`ui/data/plans.json` `offers.subscriptions`, equal to
`billing.OfferedPlans()`); never a third option. Helping by phone is said
only once `ui/data/brand.json` has a `supportPhone`.

## 5. Messages

**Headline (home, H1):** Jobs that fit your CV, without the search.

**Subhead:** Stawi CV gathers jobs from job boards and employers around
the world, removes the duplicates and closed adverts, and shows you the ones
that fit.

**Brand line (OG image and footer):** Jobs around the world, checked every
morning. / Good work, close to home.

**Value props (home "minus the worst parts"):**
1. One list, not fifty groups.
2. No closed adverts.
3. A named employer, every time. You never pay us to apply.
4. Know why your CV is rejected (US$7 ATS report).

**Words to use:** fit, your CV, match, closing date, how to apply, named
employer, US$, renews monthly until you cancel.
**Words to avoid:** AI (as a selling word), curated, verified, guaranteed,
unlimited discovery, priority, agent, mobile money, rewrites, "every job in
the world", any wording that makes the product about one region (checked by
`ui/e2e/unit/worldwide-copy.test.ts`).

## 6. Objection handling

| Objection | Answer (as on /pricing/ and /faq/) |
|---|---|
| Why pay when browsing is free? | Browsing shows everything, but you have to search. Free shows your top match with the reason it fits; Starter does the searching: every match above 70% with a fit score, your best 2 alerts the moment they appear instead of one sample match 2 days later, and the exact steps to apply. |
| Is it a scam itself? / Will I be charged again? | Card on a secure hosted checkout. A card plan renews every month until cancelled from the dashboard; mobile money pays one month at a time; CV reports and job posts are paid once. |
| Are the jobs real? | From established job boards and employer sites, not forwarded chats; named employer and real apply link required; closed adverts removed; flag anything that asks for money. No check catches every fake (honest). |
| Will anyone ask me to pay for a job? | Not through Stawi CV, and a real employer never will. |
| Price | Starter is US$11 a month for every match above 70% and your best 2 alerts; Managed is US$97 a month; US$7 for the ATS report, once, no plan. Prices in USD; the bank converts. |
| Do you apply for me? | On Managed, our team does. Otherwise you apply yourself: on Stawi CV for jobs employers post here, on the employer's site for the rest. |
| Can employers post jobs? | Yes, self-serve at /post-job/: first post free for 7 days, paid posts where paid posting is open. Job posts never show contacts; applicants are never asked for money. |

## 7. Calls to action per page

| Page | Primary CTA | Secondary |
|---|---|---|
| Home | Get Started | Post a job (employers) |
| /jobs/, country, category, kind lists | Create my free account (CTA band, signed out) | Filters |
| Job page | Apply on {host} (sign in) | How to apply (members) |
| Pricing | Choose Starter | Get my ATS report; Create my free account |
| Dashboard locked matches | See plans and upgrade | — |
| How-to-apply lock | Subscribe | Sign in |
| Guide: fake jobs | Browse open jobs | Get matched to your CV |
| Guide: ATS CV | Get my ATS report | See plans |
| FAQ | Email support | — |

Recommended copy for the locked-matches prompt (component owned by the
candidate-app redesign, #236): heading "{n} more jobs match your CV", body
"Free shows your top matches. Starter unlocks every one, with a fit score and
the steps to apply, and alerts you the day new matches appear instead of 2
days later." (body already in `free.lockedBody`), button "Unlock all my
matches".

## 8. Email subject lines

| Template | Subject |
|---|---|
| matches.ready (paid alert) | A new job matches your CV: {title} |
| matches.free (free alert) | New jobs that match your CV / "N new jobs match your CV. See them all" |
| matches.digest | N new jobs that fit your CV |
| weekly_jobs.digest (free) | New jobs this week in {country}. See which fit your CV |
| cv.stale_nudge | Is your CV up to date? An old CV gets weaker matches |
| cv.ats_report | owned by the host/brand rename (PR A) |

## 9. SEO

Titles are `seoTitle` in front matter (≤ 60 characters with " · Stawi CV"),
descriptions ≤ 155. Job pages build theirs in `functions/_lib/job-page.ts`
(`seoTitle`: company dropped before the title is cut, brand always kept).

| Page | Title |
|---|---|
| Home | Find your next job, anywhere in the world · Stawi CV |
| /jobs/ | Latest jobs, checked daily · Stawi CV |
| /l/<country>/ | e.g. Jobs in Germany · Stawi CV (the older pages add "matched to your CV") |
| /categories/<slug>/ | e.g. Data and analytics jobs, local and remote · Stawi CV |
| /scholarships/ | Scholarships and fellowships, open now · Stawi CV |
| /tenders/ | Tenders and RFPs, open now · Stawi CV |
| /funding/ | Grants and funding calls, open now · Stawi CV |
| /deals/ | Deals for job seekers and small businesses · Stawi CV |
| Job page | {Title} at {Company} · Stawi CV |
| /pricing/ | Pricing: see every job that fits your CV · Stawi CV |
| /faq/ | FAQ: matches, plans, payment and safety · Stawi CV |
| /about/ | About us: how we find and check jobs · Stawi CV |
| /guides/fake-job-scams/ | How to spot a fake job offer · Stawi CV |
| /guides/ats-friendly-cv/ | How to write a CV that passes ATS · Stawi CV |

Indexing rules: canonical = the page on `baseURL` (https://stawicv.com/);
search, filtered, paged and empty list pages are `noindex, follow`
(`functions/_lib/build.ts`); closed listings are 410 + noindex without
JobPosting; app, auth and shell pages are noindex and out of the sitemap.

## Sources

- Nation Africa, "How online scammers are targeting Kenyan job seekers".
- AllAfrica, Quickmart, KURA and Huduma Kenya fake recruitment warnings, 2025.
- Africa Check, fake Huduma Kenya and "KSh1,000 daily" job scam fact-checks.
- K24, "KRA warns Kenyans over fake recruitment advertisements".
- The Citizen (SA), "These WhatsApp groups are offering hope to SA job seekers" (≈850 groups).
- The Guardian Nigeria, on aggregation platforms in a fragmented job market.
- AFP fact-check, "Job seekers in Africa easy prey for online scammers" (2022).
