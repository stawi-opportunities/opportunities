# Engineering baseline inventory

**Recorded:** 2 Jan 2027, after P1-12 lock removal, P0-03/P0-04 managed background work and the first P1-14 Trustage slice.
**Recorded on:** `6862cadd` (working tree of the P0-02 guard PR).
**Source:** exact non-test scan by `tests/engineering/guards_test.go`; comments stripped, string literals retained so SQL clauses are counted. The machine-readable allowlist is [engineering-guard-allowlist.json](engineering-guard-allowlist.json).

## Counts

| Category | Constructs | Files |
|---|---:|---:|
| Database locks (`pg_advisory*`, `FOR UPDATE`, `SKIP LOCKED`, `clause.Locking`) | 58 | 23 |
| Bare goroutines (`go` statements) | 8 | 5 |
| In-process tickers (`time.NewTicker` / `time.Tick`) | 25 | 21 |

The audit recorded about 63 lock uses (16 advisory calls), about 12 bare goroutines and 26 periodic tickers. The scanner totals here are construct occurrences, so a `FOR UPDATE SKIP LOCKED` pair counts as two; remaining sites are the legacy inventory in the allowlist, not new approvals.

## Database locks by file

| File | Count |
|---|---:|
| `apps/ats/service/repository/post.go` | 1 |
| `apps/ats/service/repository/post_credit.go` | 2 |
| `apps/ats/service/repository/post_draft.go` | 2 |
| `apps/ats/service/repository/workspace.go` | 4 |
| `apps/calendar/service/repository/reserve.go` | 1 |
| `pkg/applications/outbox.go` | 2 |
| `pkg/candidatestore/cv_structure_jobs.go` | 1 |
| `pkg/candidatestore/seeker_profile.go` | 1 |
| `pkg/crawlsettings/store.go` | 1 |
| `pkg/destination/store.go` | 5 |
| `pkg/frontier/postgres.go` | 5 |
| `pkg/howtoapply/backfill.go` | 2 |
| `pkg/jobqueue/catalog.go` | 3 |
| `pkg/jobqueue/employer.go` | 3 |
| `pkg/jobqueue/identity.go` | 1 |
| `pkg/jobqueue/peel.go` | 1 |
| `pkg/jobqueue/store.go` | 5 |
| `pkg/leasedoutbox/leasedoutbox.go` | 2 |
| `pkg/portfolio/repository.go` | 1 |
| `pkg/repository/candidate.go` | 11 |
| `pkg/repository/candidate_billing.go` | 2 |
| `pkg/savedjobs/store.go` | 1 |
| `pkg/whatsappbot/process.go` | 1 |

## Bare goroutines by file

| File | Count |
|---|---:|
| `cmd/embed-backfill/main.go` | 3 |
| `cmd/how-to-apply-backfill/main.go` | 2 |
| `pkg/sourcediscovery/ats.go` | 1 |
| `pkg/sourcediscovery/employer.go` | 1 |
| `pkg/sourceverify/dispatcher.go` | 1 |

## In-process tickers by file

| File | Count |
|---|---:|
| `apps/ats/cmd/main.go` | 4 |
| `apps/ats/service/business/worker.go` | 1 |
| `apps/calendar/service/business/sync.go` | 1 |
| `apps/crawler/service/internal_overdue.go` | 1 |
| `apps/frontier-worker/cmd/main.go` | 1 |
| `apps/matching/cmd/whatsapp.go` | 1 |
| `apps/matching/service/alerts/alerts.go` | 1 |
| `apps/matching/service/business/cvupload/structure.go` | 2 |
| `apps/matching/service/http/v1/session_store.go` | 1 |
| `apps/matching/service/matching/v1/candidate_reembed.go` | 1 |
| `apps/worker/service/catalog_commands.go` | 1 |
| `apps/worker/service/employer_listing.go` | 1 |
| `apps/worker/service/postgres_processor.go` | 1 |
| `apps/worker/service/reembed.go` | 1 |
| `cmd/embed-backfill/main.go` | 1 |
| `cmd/how-to-apply-backfill/main.go` | 1 |
| `pkg/analytics/client.go` | 1 |
| `pkg/crawlsettings/provider.go` | 1 |
| `pkg/definitions/r2.go` | 1 |
| `pkg/howtoapply/backfill.go` | 1 |
| `pkg/placement/reembed.go` | 1 |

## Matching eval baseline

The last recorded matching eval baseline is in [`tests/eval/matching/baseline.json`](../../tests/eval/matching/baseline.json) and [`baseline-main.json`](../../tests/eval/matching/baseline-main.json), measured on the committed 29 Nov 2026 catalogue snapshot. Recorded metrics from `docs/roadmap/README.md`:

- Precision@3: 0.95; precision@10: 0.931; strict precision@3: 0.154; coverage@3: 0.163; glaring wrong matches in top 10: 0; location OK in top 10: 0.966.
- 29 of 41 eval CVs have an empty shortlist.

A fresh catalogue snapshot + AI-gateway eval rerun is still required to close P0-01; the local cache has the older snapshot and no `EVAL_AI_BASE_URL` is configured in this checkout. Run:

```sh
make eval-matching-snapshot PRODUCT_DATABASE_URL=... EVAL_CATALOGUE=~/.cache/stawi-eval/catalogue-20270102.csv.gz
make eval-matching EVAL_CATALOGUE=~/.cache/stawi-eval/catalogue-20270102.csv.gz EVAL_AI_BASE_URL=...
```

Do not overwrite the committed baseline silently; store the report internally and record the new numbers here.

## Outcome coverage baseline

Read from production `GET /_admin/applications/outcomes/metrics?days=30` on 2 Jan 2027 (`prod-opportunities` matching, `v8.3.54`):

```json
{"funnel":{"applications":0,"applied":0,"response":0,"interview":0,"offer":0,"hired":0,"job_closed":0},"current_outcomes":{},"verified_vs_reported":{},"breakdowns":[],"by_source":[]}
```

Direct database check confirmed `application_outcome_states = 0`, `application_outcome_events = 0`, `applications = 0`. Outcome coverage is therefore zero at baseline; P0-07/P0-09 and their tests must prove the loop before any live metric is claimed.
