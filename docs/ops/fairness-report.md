# Fairness report — first publication (2 Jan 2027)

**Status: Insufficient data / no gaps measurable yet.**

This is the first published fairness report for P2-03. It reports the
methodology and the truthful measurement status; it does **not** claim live
gaps.

## Measured status

- **Live production groups/gaps:** **not measurable yet / insufficient
  data.** No production aggregate query was available while preparing this
  report, and the stored model has no school-tier attribute. The report
  endpoint returns `status: "insufficient_data"` with the summary prefix
  **"Insufficient data / no gaps measurable yet"** whenever suppression or
  coverage prevents a measurement. The public page `/fairness/` renders that
  live status from the real aggregate query; it never fills gaps with invented
  numbers.
- **School tier:** no tier field exists in `candidate_profiles` or
  `education_history`; tiers are never inferred from institution names. All
  profiles bucket as `unknown` (0% tier coverage). No school-tier gap can be
  claimed.
- **Graduation year band:** derived only from structured education-history
  completion years; missing/unparseable values bucket explicitly as
  `unknown`. Coverage depends on how many seekers have structured dates.
- **Occupations:** derived from stored target/current title (normalized like
  the matching supply-gap report).
- **Outcome evidence:** the headline verified interview rate uses only fused
  `ats_reported` or `corroborated`, active, counted, undisputed interview
  milestones. Email-only interviews are shown separately only where
  suppression allows, never added to the headline. `candidate_reported` is not
  counted.

Methodology, definitions, reference rule, k>=5 suppression, complementary
suppression, mitigation policy and deployment notes are in
[fairness-audit.md](fairness-audit.md).

## What was verified in CI (synthetic fixture only)

The deterministic synthetic fixture (`tests/eval/fairness/fixture.json`) is
not live data. Its invented numbers exercise the pipeline and verify:

- a 4-seeker group is withheld and complementary suppression removes every
  cell and pooled occupation row for its occupation;
- a synthetic match gap of exactly -5.00 percentage points is not flagged
  (strictly >5 threshold), while a +8.33-point verified-interview gap and
  occupation gaps of +17.27 and +34.17 points are flagged;
- email-only interview evidence (5 of 12 applications in one synthetic group)
  is reported separately and excluded from the 6/12 verified headline;
- exposure gap calculation flags a synthetic 60.00-point comparable-listing
  gap, reports a balanced 0.00-point cell, and suppresses a 4-exposure cell;
- four deterministic mitigation candidates are produced with `applied=false`,
  `requires_human_review=true` and `status=candidate_review`;
- the JSON report is deterministic, includes methodology, coverage,
  limitations and coverage statuses, and contains no synthetic candidate or
  listing identifiers.

Run it with `make eval-fairness` or
`go test ./tests/eval/fairness -count=1`.

## Next live step

Deploy this branch, then fetch `GET /_admin/fairness/report?days=90` (and the
public `/public/fairness-report`) against production aggregates. Until enough
groups meet `k>=5` and verified interview evidence exists, the report remains
**"Insufficient data / no gaps measurable yet"**. Capturing a defensible
school-tier source, and improving title-derived occupation coverage, are the
open data follow-ups tracked in the backlog item.
