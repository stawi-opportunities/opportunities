# Trust signals along the way

Signals from the roadmap, with the phase that ships them. These are **proposed** product signals unless a row describes something that already exists.

| Signal | Phase | Who sees it | How it is measured |
|---|---|---|---|
| Matches with "why you matched" reasons, visible to free seekers | 0 | Seekers | Share of visible matches with a reason |
| Employer-verified: the seeker's tracker shows the milestone as reported by the employer's own ATS, with the ATS name and date | 0 to 1 | Seekers, employers | Share of milestones with `ats_reported` evidence; time from ATS change to ledger |
| Two-source verified: shown when the ATS and the seeker's email independently agree; the public stats publish a separate count | 1 to 2 | Seekers, public | Share of ATS-confirmed milestones also corroborated by email; conflict rate |
| Detected interview invitations marked "from your email" with confirm | 0 to 1 | Seekers | Detection precision on labelled sample; confirmation rate |
| Data controls: connected mailboxes, grants, export, delete | 1 | Seekers | Export and delete requests completed |
| Public transparency page | 2 | Public | Daily refresh; figures reconcile with ledger and billing |
| Interview Pass refund promise | 2 | Seekers | Refund rate; refunds issued automatically |
| Scam-job guarantee | 2 | Seekers | Confirmed scam applications refunded within SLA |
| Verified-employer badges | 2 | Seekers, employers | Share of Hire employers verified; badge revocations |
| Published fairness report | 2 | Public | Group gaps and exposure gaps per period |
| Hire stories with consent | 2 | Public | Consent records kept for every story |
| Independent verification and SLAs | 3 | Public, employers | Review findings; SLA compliance |

## Signals already present today

From the audit, these trust signals already exist:

- Named employers, real apply links, and scam holds for fee, pyramid-scheme and phone-only ads.
- 3 open scam flags hide a listing.
- A 14-day no-questions refund whether or not the seeker found a job (`ui/content/refunds.md`).
- Explainable match reasons for seekers who can see a shortlist.
- Consent-first apply and an opt-in talent pool.

Gaps the roadmap closes: free seekers cannot see match reasons today because they see no shortlist; Hire milestones are not labelled as employer-verified in a pushed stream; there is no public transparency page, scam classifier, or verified-employer badge.

Phase exit lists of shipped signals are in [roadmap-to-5.md](roadmap-to-5.md). Money and public counts use only corroborated and undisputed ATS-confirmed outcomes, as defined in [outcome-evidence.md](outcome-evidence.md).
