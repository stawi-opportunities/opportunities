# Scam classifier (P2-04)

Deterministic, explainable scam scoring for job ads. It combines the existing
text holds (`pkg/crawlaccept/hold.go`), user scam flags (`pkg/domain/flag.go`)
and source reputation. No model, randomness or hidden policy is involved:
every score is the sum of listed reason points, and the reasons are stored
with the listing for moderators.

## Signals and weights

| Signal | Code | Points |
|---|---|---|
| Applicant asked to pay (registration/processing/interview/training/uniform/placement/medical fees, `lipa ada`, `tuma …`, `pay …`) | `fee` | 60 |
| Pyramid / network-marketing recruitment | `mlm` | 70 |
| Phone number with no job detail | `phone_only` | 35 |
| Each unresolved distinct user scam flag (capped at 3 flags = 60) | `user_flags` | 20 |
| Informal classifieds source (`sources.informal`) | `source_informal` | 15 |
| Source status blocked/disabled/rejected (other non-active lifecycle states 10) | `source_status` | 25 / 10 |
| Source quality window flagged ratio ≥ 50% (≥ 25% gives 15; needs at least 5 validated+flagged) | `source_quality_flagged` | 25 / 15 |
| Source flagged for tuning | `source_needs_tuning` | 10 |
| Other removed scam listings from the same source (≥3 gives 25) | `source_removed_listings` | 15 / 25 |
| Other flagged listings from the same source (≥5 gives 20, ≥2 gives 10) | `source_flagged_listings` | 5 / 10 / 20 |

Verdicts: `remove` at 90+ points, `hold` at 35+ points or any text signal,
otherwise `clean`. At crawl accept time, scam text only holds in the screened
population (informal source, employerless/placeholder company, or a source
with a reputation signal ≥ 15); a named company's job that handles fees
(credit officer, bursar, clearance agent) is not content-held.

The classifier is a decision aid, not a final legal verdict: it holds (never
destroys) pre-publish ads and leaves reasons visible to moderators. A false
positive can be released through the existing held-review path.

## Holds and removals

- **Before publishing:** `crawlaccept.Accept` records the assessment under the
  internal `moderation` attribute in `attributes` (`moderation.assessment`) and
  sets `hidden_reason` to `held: suspected scam (<reason>)` as before.
- **On a scam flag:** `POST /opportunities/{slug}/flag` runs the stored
  listing through the classifier. If the verdict is `remove`, the listing is
  hidden immediately with a deterministic reason such as
  `moderation: scam classifier (score=95; fee,user_flags:1,source_informal)`.
  The legacy three-distinct-scam-flag rule still hides a listing as
  `moderation: scam flag threshold (flags=3; score=60)`.
- **Periodic safety net:** Trustage runs
  `definitions/trustage/moderation-scam-sweep.json` every 5 minutes against
  `POST /_admin/moderation/scam-sweep` on matching. One bounded pass removes
  live listings with unresolved scam flags whose classification confirms a
  scam or that still meet the three-flag threshold. No goroutine or ticker is
  added; the write is a conditional update on `hidden = false`.
- **Moderator hide:** `POST /admin/flags/{id}/resolve` with `action: hide`
  records a removal record and appends `handling_seconds` to the audit
  outcome.

## Recorded data and handling time

Removals store `moderation.removal` in the listing's internal attributes:
action, handled_by (`scam_classifier`, `scam_flag_threshold`, `operator`),
operator id when applicable, deterministic reason, `handled_at`,
`first_reported_at` (earliest scam flag for the listing), `handling_seconds`,
and the flag count. The public API strips the `moderation` attribute; admin
opportunity detail keeps it for moderators/operators.

`GET /_admin/moderation/scam/metrics?days=30` (matching admin surface)
summarises recorded removals: count, count with handling time, count within
the proposed 24-hour target, max/average handling seconds, and by actor. It
reports only recorded rows; zeros mean no recorded removals in the window,
not a live-catalogue guarantee.

## Labels and proposed targets

`pkg/crawlaccept/testdata/scam_fixtures.json` is the labelled fixture set:
25 fee-asking ads (including Swahili `lipa ada` / `lipeni ada` / `tuma … kwa …`
phrases) and 24 legitimate fee-mentioning jobs. The current test result is
25/25 fee-asking ads held (100%, the proposed floor is 95%) and 0/24 false
positives. This is a fixture measurement, not a live-catalogue measurement;
a live precision/recall figure still needs a labelled sample from production
flags and moderator decisions.

## Scam-job guarantee (P2-06)

When a listing is confirmed as a scam, seekers who applied to it through Stawi
CV (a confirmed/submitted `applications` row linked to the listing's
`canonical_id`, including Stawi Hire and external applications submitted from
Stawi CV) are refunded their current month's plan payment automatically:

- **Trigger:** a moderator hide from a scam flag (`flag_resolved_hide` with a
  recorded `moderation.removal` action), the classifier or three-flag threshold
  (`moderation: scam…` / `scam flag threshold`), or a previously confirmed
  listing found by the guarantee sweep. The API process records pending cases
  on confirmation; matching's `moderation.scam-sweep` hook and the Trustage
  guarantee sweep (`definitions/trustage/moderation-scam-guarantee.json`,
  every 5 minutes) process them.
- **Eligibility:** an active paid monthly plan (`starter`/`managed`/legacy
  `pro`), with the paid period covering the confirmation time, and a located
  paid billing invoice for that month. Unconfirmed/opened tracker rows (never
  submitted), non-applicants, applicants with no current plan payment, lapsed
  plans, and non-catalogue `external:` IDs are not refunded. A seeker's single
  monthly invoice is refunded at most once even if they applied to several
  confirmed scam listings; later cases are marked `covered`.
- **Refund path:** `pkg/scamguarantee` calls service-billing
  `BillingService.RefundInvoicePayment` (`pkg/billing.ConnectBilling.RefundInvoice`)
  with `reference = scam_guarantee:refund:<hash(seeker, invoice)>` (billing's
  idempotency key), omitting amount to refund everything refundable on the
  invoice. Current-month subscription invoices are located from the checkout
  ledger, falling back to billing invoice history for auto-renewed
  subscriptions; one-month passes use the current pass checkout. A successful
  provider refund marks a case `refunded`; a queued/in-process result is
  `refund_queued` and rechecked with the same reference until billing reports
  `successful` (or `failed`). No completed refund is ever fabricated.
- **Idempotency:** cases have a unique key
  `scam_guarantee:case:<listing>:<application>`; claim leases and conditional
  updates (no database locks) prevent concurrent double processing. Repeated
  confirmations and retries never create a second case or double-refund.
- **Revocation/retraction:** if the listing is unhidden or its hidden reason no
  longer confirms a scam before a refund request is sent, pending cases become
  `revoked` and no refund is issued. A refund already accepted by billing
  cannot be retracted through the available contract.
- **Visibility:** `GET /_admin/moderation/scam-guarantee/cases` (optional
  `status`, `slug`, `limit`) and
  `GET /_admin/moderation/scam-guarantee/metrics?days=30` expose cases,
  statuses and recorded handling time to admins;
  `POST /_admin/moderation/scam-guarantee/sweep` is the bounded Trustage sweep.
  `scam_guarantee_cases` stores listing, seeker, application, payment/invoice,
  refund/credit-note refs, reason, confirmation time, handling seconds, status
  and idempotency key.
- **Handling time / SLA:** `handling_seconds` is recorded from confirmation
  (`moderation.removal.handled_at`, falling back to the listing update time)
  to the latest request/completion/terminal resolution. No SLA is published
  here; P3-06 defines the published moderation/refund SLAs.
- **Operator prerequisite:** the refund uses service-billing's existing
  `RefundInvoicePayment` contract. With `BILLING_SUBSCRIPTIONS_URI` /
  `BILLING_TENANT_ID` / `BILLING_PARTITION_ID` configured on matching,
  refunds run automatically. Without the billing client, cases stay `pending`
  with the located payment reference and an explicit error (never a completed
  claim). Paid plan checkouts with no billing invoice (legacy hosted checkout
  paths) or permanent billing errors are marked `manual_required`; support
  must refund those through the original payment rail and reconcile the
  billing invoice/credit note out of band.
