# Public transparency snapshot (P2-02)

The public transparency page at `/transparency/` shows a daily, aggregate-only
snapshot of verified outcomes, recorded refunds and removed scam listings.
The figures come from the real outcome ledger, the checkout ledger and
moderation state. Small groups are suppressed before the snapshot is stored,
so withheld raw values never reach the database row or the public API.

## Endpoints

| Surface | Auth | Purpose |
|---|---|---|
| `GET /transparency` (matching) | public | Serves only the latest stored snapshot, or `{"published":false}` when none exists. Never reads raw ledger rows and contains no PII. |
| `POST /_admin/transparency/snapshot` (matching) | admin / Trustage service auth | Computes the current trailing-window aggregate, suppresses small cells, upserts the day's snapshot row and returns the published `{"published":true,"snapshot":{…}}` payload. |

The Trustage definition is `definitions/trustage/transparency-snapshot.json`
(`opportunities.transparency.snapshot`, daily at `0 3 * * *` UTC, service
auth). The crawler's setup Job renders and syncs every top-level definition
in `definitions/trustage/`; no in-process goroutine or ticker is added.
Overlapping or retried fires are idempotent: writes are an upsert on the
unique `snapshot_date` index, with no database locks.

## Schema

`public_transparency_snapshots` (`pkg/transparency/models.go`, added to the
matching setup Job's `migrate.Models()`):

- `id` (`domain.BaseModel` xid primary key), `snapshot_date` (UTC date,
  unique index), `generated_at`, `window_days`, `suppression_threshold`;
- `payload` (jsonb): the exact already-suppressed public snapshot served by
  `GET /transparency`;
- `created_at`, `updated_at`, `deleted_at` from the shared product
  `domain.BaseModel` (not tenanted, so no fail-closed RLS policy hides the
  global snapshot from the public read path).

One row per UTC day. A retry on the same day replaces that day's row.

## Metric definitions and exact sources

The reporting window is trailing 30 days ending at `generated_at`
(`window_start` / `window_end` are included in the payload).

### Verified interviews and hires

Source: `application_outcome_milestones` joined to `application_outcome_states`.
Only milestones that are:

- `outcome` = `interview` or `hired`;
- `status = 'active'`, `counted = true`, `disputed = false`;
- belonging to a state that is not disputed (`COALESCE(states.disputed,false) = false`);
- `first_occurred_at` inside `[window_start, window_end]`.

Legacy `platform_confirmed` is normalized to `ats_reported` on read.

| Payload field | Included verification levels |
|---|---|
| `interviews.ats_confirmed` / `hires.ats_confirmed` | `ats_reported` + `corroborated` (undisputed, counted) |
| `interviews.two_source_verified` / `hires.two_source_verified` | `corroborated` only (a subset of `ats_confirmed`) |
| `interviews.email_only` / `hires.email_only` | `email_detected` + `email_confirmed` only; always separate, never added to verified figures |

`candidate_reported`, disputed milestones, cancelled interviews and retracted
evidence do not count toward any public figure. Email-only outcomes appear
only in the separately labelled email-only figure.

### Median time to interview

Source: the same filtered milestones, restricted to:
`outcome = 'interview'`, verification `ats_reported` or `corroborated`,
undisputed, active/counted, with `applications_outcome_states.applied_at` not
null and before `first_occurred_at`. Duration is
`first_occurred_at - applied_at` in days; the median across the samples is
rounded to two decimals. It is published only when the ATS-confirmed
interview count is publishable and there are at least `k` timing samples.

### Refund rate

Source: `candidate_checkouts` (the product checkout ledger recorded by
`pkg/billing`).

- Denominator (`refunds.paid_checkouts`): checkouts with `paid_at` in the
  window and `status IN ('paid','refunded')`.
- Numerator (`refunds.refunded`): those with a recorded refund:
  `status = 'refunded'` (full refund recorded by the refund path) or
  `refund_state IN ('partial','full')` (refund signal or lifecycle refund
  recorded for the payment).
- Rate (`refunds.rate`): numerator / denominator, rounded to four decimals
  (0..1), in the public payload.

Scope limitation: this is the real refund data recorded in the matching
checkout ledger (`candidate_checkouts`), which covers payments recorded there
— seeker plans, the CV ATS report and job-post purchases settled through the
same ledger. It is not a direct query of an external billing credit-note
export; if a refund was issued by support outside the recorded paths it is not
included until recorded in the checkout ledger. The page states the scope as
"paid checkouts in the window" and does not claim to be all billing activity.

### Scam listings removed

Source: `opportunities`. Counts listings hidden as scams in the window:

- `hidden = true` and `updated_at` in the window;
- `hidden_reason` matching the same recorded removal predicate as
  `moderation.ScamService.Metrics`:
  `moderation: scam%`, `flag_resolved_hide%`, or `scam flag threshold`.

These are the same listings counted by the moderation scam metrics endpoint.

## Small-group suppression (k-anonymity, k = 5)

`pkg/transparency/suppression.go` applies suppression before persistence:

- A count is published when it is `0` or `>= k`. A non-zero count below `k`
  is `{"suppressed":true}` with no `value` field. Zero is shown as
  `{"value":0,"suppressed":false}` because it represents no one.
- **Complementary suppression:** `ats_confirmed` is
  `ats_reported + corroborated`. It is withheld whenever either component is
  withheld (or itself below `k`), so the ATS-only count cannot be recovered by
  subtracting `two_source_verified` from the total.
- **Median:** withheld when the ATS-confirmed interview headline is withheld,
  when timing samples are below `k`, or when there are no samples.
- **Refund rate:** withheld when the paid basis is below `k`. When the paid
  basis is publishable, zero refunds are published (`rate: 0`); a non-zero
  refunded count below `k` withholds both the refunded count and the rate so
  the small group cannot be inferred from the published paid count.
- **Email-only counts** and **scam listings removed** use the same count rule.
- The persisted `payload` contains only suppressed values; raw aggregate
  values are computed in memory and never stored or returned by the admin
  response.

## Privacy

The snapshot has no candidate, application, employer, listing slug, mailbox
or contact identifiers. It is aggregate counts and rates only. Account
deletion hard-deletes outcome rows, so deleted candidates naturally drop out
of future snapshots; the daily snapshot is point-in-time and not retroactively
edited. See `ui/content/privacy.md` for the public privacy statement and
`ui/content/transparency.md` for the public methodology copy.

## Deployment note

- No new environment variables are required.
- The new `public_transparency_snapshots` table is created by the matching
  setup Job's AutoMigrate (`apps/matching/service/migrate`); re-run the
  matching setup Job as usual on deploy.
- `definitions/trustage/transparency-snapshot.json` must ship in the crawler's
  `TRUSTAGE_WORKFLOWS_DIR` ConfigMap and the crawler setup Job must re-run to
  sync the daily schedule. This is the existing Trustage workflow sync path;
  no deployment-repository change is made by this PR. The Trustage service
  auth host `opportunities-matching.<namespace>.svc` is already required by
  existing matching workflows.
- The public read route is `GET /transparency` on matching (exposed through
  the existing `/matching` gateway prefix); no gateway change is needed.

## Limitations / follow-ups

- The 30-day window and `k = 5` threshold are package defaults
  (`DefaultWindowDays`, `DefaultSuppressionThreshold`), not yet operator
  configurable.
- There are no materialised rollups yet (AU-15): the daily pass aggregates
  directly from the ledger/billing/moderation tables; revisit if volume makes
  the daily pass expensive.
- Refund figures are scoped to `candidate_checkouts` as documented above, not
  a billing credit-note export.
- The snapshot is computed at the daily fire time (`0 3 * * *` UTC), not
  exactly at midnight; `window_start`/`window_end` make the exact interval
  explicit.
- The public page is client-rendered from the public API; without JavaScript
  it shows the methodology and a notice rather than live figures.

## Tests

- `pkg/transparency/suppression_test.go`: table-driven suppression,
  complementary suppression, zero handling, median/refund threshold rules and
  JSON omission of withheld values.
- `pkg/transparency/transparency_integration_test.go` (`-tags integration`):
  seeds real outcome ledger rows via `applications.OutcomeStore.Record`,
  checkout rows and moderation rows, reconciles the aggregate with them, and
  verifies the persisted/upserted snapshot and end-to-end suppression.
- `apps/matching/service/admin/v1/transparency_test.go` and
  `apps/matching/service/http/v1/transparency_test.go`: admin refresh and
  public read handlers, unpublished state and error mapping.
- `pkg/trustagedefs/transparency_test.go`: daily Trustage definition, target
  path and service auth.
- `ui/app/src/api/transparency.test.ts` and
  `ui/app/src/pages/__tests__/Transparency.test.tsx`: API normalization and
  page states (published, suppressed, unpublished, error/retry, email-only
  separation).
