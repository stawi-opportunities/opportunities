# Platform audit and roadmap to 5/5

Read-only audit of `stawi-opportunities/opportunities` at commit `649df741` (1 Jan 2027), plus the live catalogue on `api.stawi.org`, checked on 1 Jan 2027.

These documents are the committed form of the platform audit and the **Roadmap to 5/5**. They are written so any coding agent (Cursor, Claude Code, Codex, and others) can pick up the work. **Work items live in [backlog.md](backlog.md).**

Related living docs that this audit does not replace:

- [Applicant usefulness audit](../superpowers/specs/2027-01-01-applicant-usefulness-audit.md)
- [Placement engine roadmap](../superpowers/specs/2026-12-29-placement-engine-roadmap.md)
- [Matching pipeline](../ops/matching-pipeline.md)
- [Outcome metrics](../ops/outcome-metrics.md)
- [Connected email](../ops/connected-email.md)

## How to use these docs

1. Read this overview and the scorecard.
2. Read [audit.md](audit.md) for findings, code evidence, and gaps.
3. Read [roadmap-to-5.md](roadmap-to-5.md) for phases, exit criteria, the score table, and risks.
4. Read [outcome-evidence.md](outcome-evidence.md) before any outcome, ATS, or mailbox work.
5. Read [trust-signals.md](trust-signals.md) and [pricing.md](pricing.md) before trust, refund, or pricing work.
6. Read [execution-plan.md](execution-plan.md) for the streamlined train order, first PRs, owner gates, and the reconciliation with the earlier `AU-01`…`AU-15` audit backlog.
7. Pick the next open item in [backlog.md](backlog.md). One item is one pull request unless the item says otherwise.
8. Follow [AGENTS.md](../../AGENTS.md) before touching Go.

Status legend for backlog items:

| Status | Meaning |
|---|---|
| `[ ] Open` | Not started |
| `[~] In progress` | Actively being implemented |
| `[!] Blocked` | Waiting on an operator, external, or architectural dependency |
| `[x] Done` | Shipped; acceptance criteria met |

When you ship an item, update its status in `backlog.md` and add the PR link.

## Markings used in these docs

- **Exists** means the behaviour is in the current code or a cited live check.
- **Proposed** means a design or threshold that is not built yet. Targets marked proposed are for Peter to confirm.
- **Estimate** means a planning figure, not a measurement.
- **Inference** means a conclusion drawn from the evidence, not a measured fact.
- Figures from the matching eval are the last recorded measurement, not a live one. The eval README says the snapshot may be older than today's catalogue.

## Verdict

The platform is a strong, careful job discovery and matching engine, but it is not yet a placement system. It collects, dedupes and expires listings automatically, matches CVs with explainable rules, and is honest about what it does not do. What it sells today is access: more matches, fit scores, alerts and how-to-apply text. It does not carry a seeker through to an application and a verified outcome, so it cannot yet prove, or charge for, results.

The biggest obstacle to placement is supply and coverage, not ranking. In the committed matching eval, the matches shown are almost always right, yet 29 of 41 sample CVs see no match at all. Live, Uganda has 363 open jobs against Kenya's 3,199. A seeker will gladly pay for results only once the system reliably produces interviews, and can show that it did.

## Scorecard

| Area | Score | Why |
|---|---|---|
| Matching quality | 3 / 5 | Precise when it shows a match (precision@3 0.95), but 29 of 41 eval CVs get an empty shortlist. |
| Automation | 3 / 5 | Crawl, dedupe, expiry, embedding and digests run unattended; applying and the Managed plan's applications do not. |
| Fairness | 3 / 5 | Explainable rules and consented talent pool, but no bias audit, no exposure balancing, English-only UI. |
| Outcome tracking | 2 / 5 | Outcome ledger exists, but Hire milestones sync only when the seeker opens the tracker, and external outcomes are self-reported. |
| Monetisation fit | 2 / 5 | Sells access (matches, alerts, how-to-apply) by the month; nothing is priced on interviews or hires. |
| Trust and safety | 3 / 5 | Fee, pyramid-scheme and phone-only ads are held for review; 3 scam flags hide a listing; 14-day refund. No scam classifier. |
| Engineering | 3 / 5 | 788 test files and a real matching eval; many database locks, some bare goroutines, and in-process tickers for periodic sweeps. |

## Live catalogue, 1 Jan 2027

| Facet | Open jobs |
|---|---|
| All jobs | 107,738 |
| Kenya | 3,199 |
| Uganda | 363 |
| Rwanda | 185 |
| Tanzania | 109 |

Counts come from `GET https://api.stawi.org/opportunities/api/search` with `kind=job`. The country facet shows the US at 33,878, Nigeria at 9,480 and South Africa at 8,092. East Africa outside Kenya is thin, which caps how many local seekers matching can serve.

A re-check of those live URLs while committing these docs, on 1 Jan 2027, received Cloudflare error 1033 from this environment. The figures above remain the audit's recorded measurement.

## Matching eval: precise but sparse

| Metric (41 CVs) | Before fit rules | Current baseline |
|---|---|---|
| Precision@3 | 0.106 | 0.95 |
| Precision@10 | 0.076 | 0.931 |
| Glaring wrong matches in top 10 | 0.885 | 0 |
| Location OK in top 10 | 0.293 | 0.966 |
| Coverage@3 | 1 | 0.163 |
| Strict precision@3 (empty slots count as misses) | 0.106 | 0.154 |
| CVs with an empty shortlist | 0 | 29 |

Source: `tests/eval/matching/baseline-main.json` and `baseline.json`. The fit rules removed almost every bad match, and the cost was coverage. The eval README says some cases (nurses, pharmacist, farm manager, electrician, teacher) had no supply in the November 2026 snapshot, so sourcing, not matching, is the fix for them. The snapshot may be older than today's catalogue, so treat these figures as the last recorded measurement, not a live one.

## What 5/5 means

A 5 means the category meets measurable exit criteria on live data, not just that the code exists. Targets in the roadmap are **proposed** thresholds for Peter to confirm; they are estimates, not measurements.

The plan runs in four phases over about 12 months (**estimate**, assuming a small team of 3 to 5 engineers plus sourcing and moderation capacity). It closes the outcome loop first, because every later promise, including outcome pricing, refunds, affiliate payouts and public stats, depends on knowing what happened after a match. Outcome detection uses two complementary sources: ATS event streams from Stawi Hire and, later, from external ATS systems that consenting employers connect, plus the mailbox service. Either source can record an outcome on its own, and agreement between them gives the strongest evidence. Engineering-rule fixes start in Phase 0 so later work is built on portable, lock-free code.

## Document map

| Doc | Contents |
|---|---|
| [audit.md](audit.md) | Pipeline, strengths, weaknesses, fairness, willingness to pay, engineering, gaps |
| [roadmap-to-5.md](roadmap-to-5.md) | Phases, exit criteria, score path, timeline, risks |
| [outcome-evidence.md](outcome-evidence.md) | Two-source outcome design: ATS stage events plus `antinvestor/service-mailbox` and `pkg/emailinsight` |
| [trust-signals.md](trust-signals.md) | Trust signals by phase |
| [pricing.md](pricing.md) | Current prices, outcome-pricing progression, legal notes, Interview Pass |
| [backlog.md](backlog.md) | Agent-ready work items, ordered for one PR at a time |
| [execution-plan.md](execution-plan.md) | Streamlined work trains, first PRs, owner gates, and reconciliation with the AU audit backlog |
| [path-verification.md](path-verification.md) | Code-path check against current `main` at `649df741` |

Agent instructions, including Go hard rules, are in [AGENTS.md](../../AGENTS.md).

## Sources cited by the audit

- [stawi-opportunities/opportunities](https://github.com/stawi-opportunities/opportunities)
- [Stawi CV pricing](https://stawicv.com/pricing/)
- [BrighterMonday Kenya CV services](https://www.brightermonday.co.ke/account/cv-services)
- [LinkedIn Premium Career](https://premium.linkedin.com/careers/career)
- [Fuzu premium pricing, older article](https://www.businessdailyafrica.com/bd/corporate/technology/start-up-that-links-employers-with-job-seekers-comes-of-age--6138126)
- [Kenya private employment agencies regulations](https://kenyalaw.org/akn/ke/act/ln/2016/110/eng@2022-12-31)
