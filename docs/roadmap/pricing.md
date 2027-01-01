# Pricing, outcome progression, and legal notes

Current prices and the audit's willingness-to-pay notes are also summarised in [audit.md](audit.md). Outcome confidence levels are defined in [outcome-evidence.md](outcome-evidence.md).

## What is sold today

| Offer | Price | Tied to |
|---|---|---|
| Stawi CV Starter | US$11 / month | Access: all matches, fit scores, alerts, how-to-apply |
| Stawi CV Managed | US$97 / month | A service: the team applies to 1 or 2 suitable opportunities; no interview or job promised |
| Stawi CV ATS report | US$7 once | A CV critique |
| Employer job post | First free for 7 days; US$7 for 14 days or US$13 a month | Listing time |

Source in repo: `ui/data/plans.json`. Mobile money is listed for KE, NG, GH and UG at the day's rate. The 14-day no-questions refund is in `ui/content/refunds.md` and applies whether or not the seeker found work.

Competitor prices recorded by the audit:

| Offer | Price | Tied to |
|---|---|---|
| BrighterMonday Kenya CV services | KES 390 a week, KES 910 a month, KES 2,600 for 3 months | CV tools |
| LinkedIn Premium Career | From US$39.99 a month | Insights, InMail, top-applicant signals |
| Fuzu premium (Business Daily, older article) | About KSh 999 a month | Competitor ranking and premium features |

Competitor prices come from brightermonday.co.ke/account/cv-services, premium.linkedin.com/careers/career and businessdailyafrica.com; the Fuzu figure is from an older article and may have changed.

Today the seeker pays monthly for access. The terms say the platform does not promise an interview or a job (`ui/content/terms.md`). Plans still promise "Your best 2 matches, the moment they appear", while alerts and digests are capped at one match (`PaidAlertMaxMatches = 1`).

## Outcome-based pricing progression

| Stage | Pricing | Outcome confidence needed | Guardrails |
|---|---|---|---|
| Today | Starter US$11 and Managed US$97 a month, sold as access | None | 14-day no-questions refund |
| Phase 1 | Same prices, plus visible proof: matches with reasons and detected outcomes | Ledger fuses Hire, external ATS and email outcomes | Show outcome stats only when sample sizes are large enough |
| Phase 2 | Interview Pass pilot: small local-currency fee, refunded if no ATS-confirmed or corroborated interview in 30 days | Detection precision at least 90%, at least 50% of applications covered by ATS or mailbox | Keep the 14-day refund; cap refunds exposure; only undisputed `ats_reported` or corroborated interviews withhold a refund |
| Phase 3 | Employer success fee per verified hire; seeker plans priced on results | `ats_reported` or corroborated hires that stand for 30 days | Success fees charged to employers, not seekers; disputes resolved from the ledger |

Phase 2 detection-precision and coverage figures, and the 30-day windows, are **proposed**.

## Legal notes

Kenya: the Labour Institutions (Private Employment Agencies) Regulations, Legal Notice 110 of 2016, say agencies charge their principals, meaning employers, for recruitment and placement.

Uganda: the ILO summary of the Employment (Recruitment of Ugandan Migrant Workers) Regulations 2021 says migrant workers may be charged an administrative fee of up to UGX 20,000, and placement fees only after a contract is signed. The audit could not read the Ugandan rules for domestic recruitment, so whether a seeker fee is allowed there is unverified.

**Inference:** keep seeker charges framed as tools or subscriptions with refunds, put success fees on employers, and get local legal advice before launch.

**Inference:** job seekers in Kenya are used to not paying for placement itself, so a seeker fee has to feel like a tool or service, and outcome pricing fits better on the employer side or as a refund promise.

## Interview Pass (proposed)

The seeker pays a small fee, for example the local-currency equivalent of US$3 to US$5 by mobile money (**estimate**), for 30 days of full matching, assisted applications and WhatsApp delivery. If no ATS-confirmed or corroborated interview is recorded within 30 days, the fee is refunded automatically or credited to the next month. A verified hire can optionally unlock a small thank-you tier, but the core promise is interviews, which the platform can influence more directly than hires.

- Count an interview only when it is `ats_reported` by Stawi Hire or a connected external ATS, or corroborated by ATS and email, with no open dispute. Email-only evidence is shown to the seeker but does not withhold a refund.
- Keep the 14-day no-questions refund alongside it.
- Measure interview rate per paid seeker from the outcome ledger, split by verified and reported, and publish it as a trust signal.
- **Inference:** this needs the outcome loop fixed first, otherwise refunds would be driven by missing data rather than missing interviews.

Interview Pass refund rule from the evidence ladder: only an undisputed `ats_reported` or corroborated interview within 30 days stops the automatic refund. Email-only or self-reported interviews never cause a seeker to lose the refund. An open dispute delays the decision by at most 7 days; if unresolved, the seeker is refunded.

## Affiliate growth

The affiliate service (`antinvestor/service-affiliate`) can credit referrers from billing events `svc.billingevents.invoice.paid` and reverse them on `credit_note.issued`. Hold referral commissions until the referred payment's refund window closes, and pay any outcome bonus only when the referred seeker has an undisputed `ats_reported` or corroborated interview or hire. Publish the referral terms so seekers can see that rewards follow real results.

Paying referrers only after the referred seeker's refund window closes, and rewarding referrals only for ATS-confirmed or corroborated interviews, would keep growth tied to real results.

## Employer success fees (Phase 3, proposed)

Employers pay a fee per hire only when it is `ats_reported` or corroborated and has stood for 30 days. Charge once per application. Reuse the `hire:{application}` idempotency key. Production Hire billing refs today use the prefix `result_hire` (`result_hire_{job}_{application}`); see [path-verification.md](path-verification.md). An email-only offer or hire is never billed.
