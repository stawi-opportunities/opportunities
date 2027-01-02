# Fairness audit and report

P2-03 adds an aggregate-only fairness audit over real product tables and a
public report surface. The methodology version is `fairness-v1`. The first
published report is in [fairness-report.md](fairness-report.md); its live
status is **Insufficient data / no gaps measurable yet** because school tier
is not stored and production group coverage has not been established. The
deterministic CI fixture is synthetic and never presented as live data.

## Surfaces

- Admin aggregate read: `GET /_admin/fairness/report?days=90`
  (`RequireAdmin`, same auth pattern as the outcome metrics endpoint).
- Public aggregate read: `GET /public/fairness-report?days=90`, rendered by
  the `/fairness/` page (`ui/content/fairness/_index.md`,
  `FairnessReportPage.tsx`). Both surfaces return the same suppressed report.
- Deterministic eval: `make eval-fairness` or
  `go test ./tests/eval/fairness -count=1`. It runs in ordinary CI with no
  database or external service.

`days` is `1..365`, default `90`. Responses are `Cache-Control: no-store`
because the report is computed on request from live aggregate tables. The
public and admin payloads contain no candidate ids, application ids, listing
ids, school names, contact details or free text.

## Proxy groups and missing data

The audit uses only attributes that exist in stored data. It never invents a
sensitive attribute or derives one from free text.

| Dimension | Source | Derivation | Honest limitation |
|---|---|---|---|
| `graduation_year_band` | `candidate_profiles.education_history` jsonb | Latest four-digit year in structured `end_date` (or `endDate`/`graduation_year`/`completion_year`) across rows; bands `through-2009`, `2010-2014`, `2015-2019`, `2020-2024`, `2025-plus`, explicit `unknown`. Free-text `education`, `start_date` and `present` are ignored. | Coverage depends on structured education history; missing values remain in `unknown`. Coverage buckets are withheld when any bucket or total has fewer than 5 seekers. |
| `school_tier` | Not stored | No tier is derived or guessed from school names. Every profile is bucketed as `unknown`. | 0% tier coverage. The report says `unknown_only` and no school-tier gap is measurable yet. This is a data-model gap, not a zero finding. |
| `occupation` | `candidate_profiles.target_job_title`, else `current_title`, else first `preferred_roles` entry | Same normalization as the matching supply-gap report (`matching.NormalizeOccupation`): lower case, drop parentheses and leading seniority words. Missing titles bucket as `(unknown)`. | Occupation is a coarse title-derived key, not a curated occupation taxonomy. |

## Metric definitions

**Match rate** (`match_rate`) is the share of seeker profiles in a group ×
occupation cell with at least one visible match in the window. The cohort is
non-deleted `candidate_profiles` created by the window end; a visible match is
a `candidate_matches` row created in the window with status not `overflow`,
`dismissed` or `retired`, effective score
`COALESCE(rerank_score, score) >= matching.ShortlistFloor(MATCHING_MIN_SCORE)`,
joined to a live listing (`status = active`, not hidden, deadline not passed at
report time), and excluding the seeker's `not_for_me` feedback.

**Verified interview rate** (`verified_interview_rate`) is the headline
interview metric. The denominator is applications whose
`COALESCE(applied_at, created_at)` falls in the window. The numerator is
applications with an active, counted, undisputed `interview` milestone in
`application_outcome_milestones` whose `fused_verification` is
`ats_reported` or `corroborated` (P1-02 fused evidence), first occurred by the
window end, and whose application state is not disputed. Email-only evidence
(`email_detected` / `email_confirmed`) is reported separately as
`email_only_interview` and is never added to the headline. `candidate_reported`
evidence is not counted.

**Exposure** (`exposure`) measures visible match exposures on live listings
within the window, grouped into comparable cells by normalized listing
occupation (`matching.NormalizeOccupation` on `opportunities.title`), listing
seniority (lower-case `opportunities.seniority`, else `unknown`) and location
(`remote`, else upper-case country, else `unknown`). The exposure gap is
`(max listing share - min listing share) * 100` within a cell. No listing id
or title is returned.

## Reference, gaps and mitigations

- **Reference:** within each occupation and proxy dimension, the reference is
  the publishable cell with the largest seeker count; ties break
  alphabetically by group name. For the occupation dimension, the reference is
  the publishable occupation with the largest seeker count; ties break
  alphabetically. This is a descriptive comparator, not a causal baseline.
- **Gap:** `cell rate - reference rate` in percentage points, rounded to two
  decimals. A gap triggers a mitigation candidate when its absolute value is
  **strictly greater than 5.0 percentage points** (the roadmap proposal; a gap
  of exactly 5.0 is not flagged). Exposure cells use the same threshold.
- **Mitigation candidates:** every flagged gap produces a deterministic
  candidate review record (`status: candidate_review`, `applied: false`,
  `requires_human_review: true`) with a stable id, the metric, dimension,
  group/occupation/cell, reference, gap, threshold and an action describing
  the review. Kinds are `match_rate_gap_review`,
  `verified_interview_gap_review` and `exposure_gap_review`. Nothing changes
  ranking, match order, listing exposure, fetch ordering or outcomes
  automatically; a human must review and, if appropriate, ship a separate
  change with its own evidence.

## Suppression and complementary suppression

`k = 5`, applied consistently:

- A proxy cell is publishable only with at least 5 distinct seekers, cohort
  denominator at least 5, and any positive count (matched seekers, matched or
  email-only interviews) at least 5. Interview rates also require at least 5
  applications and at least 5 distinct applicants. Otherwise the whole cell is
  omitted.
- If any graduation-band or school-tier cell in an occupation is withheld,
  **every** cell for that occupation and its pooled occupation row are
  omitted across all dimensions. This prevents inferring a withheld cell from
  another dimension or from the pooled row. No totals, margins or suppressed
  counts are published.
- Coverage buckets are published only when the total and every non-zero bucket
  meet `k`; otherwise the status is `withheld_small_groups` with no counts.
- Exposure cells are published only with at least 5 exposures, at least 5
  distinct seekers and at least 2 listings. No listing identities or margins
  are published.
- Admin and public responses use the same suppression; neither has a
  raw-cell mode.

## Report status

`status` is `measured` only when at least one proxy cell is published, at
least one peer gap comparison exists and at least one exposure cell is
published. Otherwise `status` is `insufficient_data` and `summary` starts with
**"Insufficient data / no gaps measurable yet:"** plus the unmet reasons.
Limitations are always included; the school-tier limitation is permanent until
the profile model captures a defensible tier field.

## Deployment notes

- **Schema:** no new tables, columns, indexes or migrations. The report reads
  existing `candidate_profiles`, `candidate_matches`, `opportunities`,
  `application_outcome_states`, `application_outcome_milestones` and, through
  the existing feedback RLS service scope, `candidate_match_feedback`
  (`matching.InFeedbackServiceScope`, a read-only transaction helper).
- **Env:** no new environment variables. The match shortlist floor uses the
  existing `MATCHING_MIN_SCORE` (through `matching.ShortlistFloor`).
- **Trustage:** no new schedule. The report is computed on request; if a
  cached/scheduled publication is wanted later, add a Trustage schedule that
  calls the same aggregate computation rather than an in-process ticker.
- **Routing/auth:** admin route is under `/_admin/` (existing admin auth);
  public route is `/public/fairness-report` under the matching service, same
  pattern as `/public/hire-stories`. The UI page is a Vite island at `/fairness/`
  built by the normal `make ui-build` pipeline.
- **No locks/goroutines:** fairness reads are plain read-only queries in one
  read-only transaction; no advisory locks, `FOR UPDATE`, bare goroutines or
  tickers are added.

## Honest limitations

- School tier is unavailable; only graduation-year bands and occupation can be
  audited today.
- Graduation-year bands depend on structured education history and may have
  low coverage; small buckets remain explicitly suppressed/withheld.
- Match rate uses live listing liveness at report time, so a listing that
  expired after the window is not counted as visible.
- Interview evidence is candidate-side outcome ledger evidence; coverage
  depends on Stawi Hire events, connected ATS/mailbox evidence and the seeker
  applying. Missing evidence is not a zero outcome.
- Exposure is visible match exposures; there is no separate raw job-page
  impression table in this slice.
- The committed fairness eval fixture is synthetic; passing it proves metric,
  suppression and report-format logic only, not any live rate or gap.
