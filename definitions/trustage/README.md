# Trustage workflows

These definitions schedule crawler maintenance, ATS maintenance sweeps,
outbox drains and candidate notifications. They call live PostgreSQL-backed
service endpoints; no workflow publishes job snapshots or maintains a
secondary jobs store.

Crawler workflows cover overdue-source recovery, per-source schedule
reconciliation, crawl-run/watchdog recovery, source health and quality, and
recipe backfill (for deterministic extraction recipes — not crawl-time AI
stubs). ATS workflows cover workspace cleanup, post expiry/reminders, posting
payment reconciliation/refunds and the bounded outbox/stage-outbox drain.
Candidate workflows cover CV freshness and **configurable** match/job digests.

**Matching is invoke-only** — match generation runs via explicit `MatchInvoke`
(user refresh and digest paths), not continuous fan-out. Paid digests send at
most **one** unseen match per fire (notification receipts suppress repeats).

### Digest schedules (summaries to users)

| Definition | Default cron (UTC) | Audience |
|------------|--------------------|----------|
| `candidates-matches-weekly-digest.json` | `0 * * * *` hourly | Paid / trial (a paused plan gets the free digest) |
| `candidates-weekly-jobs-digest.json` | `0 8 * * *` daily | Unpaid (re-engagement) |

Match digest cron is **hourly** so `DIGEST_TIMEZONE` **twice_daily** windows
(local hours `[8,10)` and `[17,19)`) work for all zones; the matching service
filters recipients server-side. Each user's `last_digest_at` bounds how often
they are emailed — at least 20h apart for daily, 6.5 days for weekly, 6h for
twice_daily — and the send is claimed (last_digest_at stamped) before it goes out, so the hourly fires, overlapping runs and step retries never send a repeat. The unpaid jobs digest uses the same gate. A narrower cron (e.g. `30 8,17 * * *` UTC-only)
misses evening windows when user TZ ≠ UTC.

**Wall-clock schedule** — edit each definition’s `schedules[].cron_expr` and
`timezone` (synced into Trustage by the crawler migration job). Examples:

- Hourly (preferred for multi-zone twice_daily): `"cron_expr": "0 * * * *"`
- Daily 09:00 Nairobi: `"cron_expr": "0 9 * * *"`, `"timezone": "Africa/Nairobi"`
- Weekly Mondays only: `"cron_expr": "0 9 * * 1"`

**Who receives each fire** is controlled by user prefs + matching env:

| Env | Default | Meaning |
|-----|---------|---------|
| `DIGEST_DEFAULT_CADENCE` | `auto` | `auto` / `twice_daily` / `daily` / `weekly` request mode |
| `DIGEST_WEEKLY_WEEKDAY` | `monday` | Under `auto`, weekly users fire only on this weekday |
| `DIGEST_TIMEZONE` | `UTC` | Local zone for weekday + twice_daily windows |

Paid match digest cadence (`email_digest`): **`off` \| `twice_daily` \| `daily` \| `weekly`**.

Users set cadence under Settings → Notifications (`PUT /me/notifications`).
Weekly summary toggle and email channel also gate delivery. Optional body
`{"cadence":"weekly"}` (or `twice_daily` / `daily`) forces that mode for one sweep.

### Matching maintenance sweeps

These endpoints each run one bounded pass; overlapping fires are safe through
the existing outbox leases, conditional claims and unique dedupe keys, and
failures answer 502 for Trustage retry.

| Definition | Default cron (UTC) | Target |
|------------|--------------------|--------|
| `matches-alert-outbox-sweep.json` | `* * * * *` | Expire closed pending recommendations, deliver due match-alert outbox rows and delete settled rows past retention (`POST /_admin/matches/alerts/sweep`) |
| `candidates-placement-reembed-sweep.json` | `* * * * *` | Drain queued placement persona re-embeds and delete settled outbox rows (`POST /_admin/candidates/placement-reembed/sweep`) |
| `candidates-reembed-sweep.json` | `* * * * *` | Rebuild stale seeker match vectors in the current embedding format; persona-owned vectors go to the placement re-embed outbox (`POST /_admin/candidates/reembed/sweep`; endpoint registered only when `CANDIDATE_REEMBED_ENABLED=true` with an embedder and DB) |
| `candidates-cv-structure-reaper.json` | `*/5 * * * *` | Fail stale CV sectioning jobs and purge finished jobs/attempts past retention (`POST /_admin/cv/structure/reap`) |
| `candidates-reminder-delivery.json` | `* * * * *` | Deliver due reminder/job-closed notifications (`POST /_admin/applications/reminders/deliver`) |
| `candidates-job-closure-sweep.json` | `*/5 * * * *` | Sweep tracked applications whose linked job closed/expired/withdrawn (`POST /_admin/applications/job-closure-sweep`) |

### Match feedback

| Definition | Default cron (UTC) | Target |
|------------|--------------------|--------|
| `matches-feedback-sweep.json` | `43 * * * *` hourly | Lapsed location nudges cleared and the seekers matched again; "other" feedback text older than 12 months cleared |

### Post review

| Definition | Default cron (UTC) | Target |
|------------|--------------------|--------|
| `posts-review-notices.json` | `*/2 * * * *` | Moderators (matching `POST_REVIEW_MODERATOR_CONTACT_IDS`) told of each free post held for review, through service-notification (matching `POST /_admin/posts/review-notices/drain`; 503 when notification is unconfigured) |
| `moderation-scam-sweep.json` | `*/5 * * * *` | One bounded pass of the deterministic scam classifier over live listings with unresolved scam flags (matching `POST /_admin/moderation/scam-sweep`): removes confirmed scams and records reasons, scores and handling time from the first report |
| `moderation-scam-guarantee.json` | `*/5 * * * *` | One bounded pass of the scam-job guarantee (matching `POST /_admin/moderation/scam-guarantee/sweep`): processes due cases, refunds eligible seekers' current monthly plan payment via billing, retries queued/transient cases, revokes retracted decisions and records handling time |

### Transparency

| Definition | Default cron (UTC) | Target |
|------------|--------------------|--------|
| `transparency-snapshot.json` | `0 3 * * *` daily | Compute, suppress and upsert the daily public transparency snapshot from the outcome ledger, checkout ledger and moderation state (`POST /_admin/transparency/snapshot`). One synchronous pass per fire; idempotent on the UTC snapshot date. See `docs/ops/transparency.md` |

### Billing

Plans by card are monthly subscriptions in service-billing. Plans by mobile
money are paid **one month at a time** through hosted checkout: nothing renews
on its own. Holders can buy the next month in the last 7 days (it starts when
the current one ends); `billing-pass-reminders.json` emails them 3 days before the end and
once it has ended. Cancelling only turns those reminders off.

| Static definition | Schedule | Target |
|-------------------|----------|--------|
| `billing-reconcile.json` | `*/2 * * * *` | Pending checkout activation; failed checkouts re-polled for 24h (late payments); expired passes ended |
| `billing-pass-reminders.json` | `17 * * * *` | Pass "ends in 3 days" and "has ended" emails, once per pass period |
| `fx-rates-refresh.json` | `23 16 * * *` | The day's exchange rates fetched, checked against a second source and stored (matching `POST /_admin/billing/rates/refresh`). Local prices stop 72 hours after the last good rate |

The rest of this section describes service-billing's recurring
subscriptions (plans paid by card).

**Per-entity Trustage one-shots** created by service-billing — **no bulk scans**.

#### Renewals (`billing.subscription.renew.{subscriptionId}`)

| When | What billing does |
|------|-------------------|
| First successful pay | Ensure one-shot at `periodEnd − lead` |
| COF success | Re-arm for next period |
| COF failure | Re-arm at next dunning slot (`0,24,72,168`h) |
| Soft cancel | Finalize one-shot at `periodEnd` |
| Max attempts / hard cancel | **Archive** workflow |

Fire → `POST …/subscriptions/{id}/renew` (that sub only).

#### Settlement (`billing.invoice.settle.{invoiceId}`)

| When | What billing does |
|------|-------------------|
| Checkout opens | Ensure first poll (~2m; configurable) |
| Session not completed | Re-arm next delay (`2,5,15,30,60,120`m) |
| Settled / paid / voided | **Archive** workflow |
| Max attempts | **Archive** (stop polling) |

Fire → `POST …/invoices/{id}/settle` (that invoice only).

| Static definition | Schedule | Target |
|-------------------|----------|--------|
| `billing-reconcile.json` | `*/2 * * * *` | Matching pending **product** checkout activation |
| `billing-settle.json` | *(none)* | Doc-only; real settle workflows are dynamic per invoice |

Dunning renew: `BILLING_RENEWAL_RETRY_DELAYS_HOURS` / `BILLING_RENEWAL_MAX_ATTEMPTS`.  
Settle polls: `BILLING_SETTLEMENT_RETRY_DELAYS_MINUTES` / `BILLING_SETTLEMENT_MAX_ATTEMPTS`.  
Saved-card (COF) renewals need a card rail that charges saved cards; none is configured (Flutterwave is retired), so renewals send the payer to the hosted checkout page.

### ATS sweeps and outbox drain

The ATS (`opportunities-ats`) has no in-process periodic tickers. These
definitions call bounded admin endpoints that return JSON summaries and answer
502 on failure so Trustage retries; overlapping runs are idempotent through
outbox leases, optimistic versions and claimed activations.

| Static definition | Schedule (UTC) | Target |
|-------------------|----------------|--------|
| `ats-workspace-sweep.json` | `*/5 * * * *` | Remove abandoned workspace-create partitions and reservations (`POST /_admin/workspaces/sweep`) |
| `ats-post-expiry-sweep.json` | `*/5 * * * *` | Purge expired drafts, close expired posts, purge abandoned unpaid posts and queue expiring-post reminders (`POST /_admin/posts/expiry-sweep`) |
| `ats-post-payments-reconcile.json` | `* * * * *` | Confirm pending and paid-unapplied posting checkouts and apply credits (`POST /_admin/posts/payments/reconcile`) |
| `ats-post-refunds-sweep.json` | `*/10 * * * *` | Complete recorded posting refunds and apply full checkout refunds (`POST /_admin/posts/refunds/sweep`) |
| `ats-outbox-drain.json` | `* * * * *` | Drain notification outbox and application stage-outbox rows in bounded batches (`POST /_admin/outbox/drain`) |

The crawler migration job renders and synchronizes every top-level JSON
definition in this directory through Trustage. Definitions and their schedules
are idempotent: an unchanged definition is skipped, a changed one becomes the
next version and replaces the active one. `examples/` holds documentation-only
definitions that are never synced (`billing-settle.json`: real settle
workflows are created per invoice by service-billing).

## Rendering

Definitions are templates. Before syncing, the crawler (`pkg/trustagedefs`):

- replaces `${NAMESPACE}` with `WORKFLOW_NAMESPACE`, else `POD_NAMESPACE`, else
  the pod's service-account namespace. Any other `${...}` fails the migration
  Job: Trustage only expands `{{ payload/metadata/vars }}` templates, so a
  literal `${...}` would be sent verbatim.
- sets the authentication of every `http.request` step from
  `TRUSTAGE_WORKFLOW_AUTH`, replacing whatever the file declares.

The per-source crawl workflows the crawler creates at runtime
(`opportunities.source.crawl.<id>`) use the same auth mode. Existing schedules
whose auth differs (for example ones created before steps carried auth) are
archived and recreated by the next reconcile.

## Authentication

`TRUSTAGE_WORKFLOW_AUTH=service` (default, recommended). Each step declares
`"auth": {"mode": "service"}` and Trustage attaches its own short-lived OAuth2
service token. Nothing secret is stored in Trustage. Requirements:

- Trustage: `TRUSTAGE_SERVICE_AUTH_HOSTS` lists
  `opportunities-matching.<namespace>.svc`,
  `opportunities-crawler.<namespace>.svc` and
  `opportunities-ats.<namespace>.svc`, and Trustage's OAuth2 client requests
  audiences that include the matching (`/matching`), crawler
  (`/opportunities-crawler`) and ATS (`/ats`) resource audiences.
- Trustage v0.6.4 attaches its token only to steps that declare
  `auth: {mode: service}` (rendering adds it to every step) **and** whose host
  is in `TRUSTAGE_SERVICE_AUTH_HOSTS`; any other step fails with
  `SERVICE_AUTH_HOST_NOT_ALLOWED`.
- matching, crawler and ATS: OAuth2/JWT verification enabled. `/_admin/*`
  (matching and ATS) and `/admin/*` (crawler) accept a verified token only when
  it carries the `internal` role, a `service_name` listed in
  `ADMIN_SERVICE_CALLERS` (default `service_trustage`, the name of Trustage's
  tenancy service account, which the token hook emits as `service_name`), and
  the app's own `OAUTH2_RESOURCE_AUDIENCE` in `aud`. An empty
  `ADMIN_SERVICE_CALLERS` accepts no service tokens.

**Confused deputy.** In service mode, Trustage's token is what authorises
the call, not the workflow's author. Anyone who can create or activate a
Trustage workflow can make Trustage call any host in
`TRUSTAGE_SERVICE_AUTH_HOSTS` with that token, which includes the
opportunities admin endpoints (crawl control, digests, billing reconcile).
Required mitigations:

- Only platform service accounts hold Trustage workflow-create/activate
  permissions (`workflow_manage` on `service_trustage`); no end user or
  partner account may.
- `TRUSTAGE_SERVICE_AUTH_HOSTS` lists exactly
  `opportunities-matching.<namespace>.svc`,
  `opportunities-crawler.<namespace>.svc` and
  `opportunities-ats.<namespace>.svc` for opportunities, never a wildcard
  or a broader host.
- `ADMIN_SERVICE_CALLERS` stays `service_trustage` (no other service), and the admin
  routes stay unrouted at the edge.

`TRUSTAGE_WORKFLOW_AUTH=admin_token` (fallback). Each step sends
`X-Admin-Token: <ADMIN_TOKEN>` (crawler env). Matching's and ATS's
`ADMIN_SHARED_SECRET` must hold the same value. Trustage stores the token in
plain text in its workflow rows, so rotating it means changing the secret and
re-running the crawler migration Job (definitions change, so new versions are
synced).

In admin_token mode the token must be at least 16 bytes (after trimming);
the crawler, matching and ATS refuse to start with a blank or shorter
`ADMIN_TOKEN` / `ADMIN_SHARED_SECRET`. The same confused-deputy property
applies: any Trustage workflow author can read the stored token.

Admin routes also still accept a Bearer JWT with the `admin` role.

## Rollout order

Deploy the Trustage settings above (service-auth hosts and token audiences)
**before** the crawler version that renders `auth: {mode: service}` runs its
migration Job or reconciles per-source schedules. Otherwise every rendered
step fails with `SERVICE_AUTH_HOST_NOT_ALLOWED` or 401/403. The migration
Job also needs the namespace (`WORKFLOW_NAMESPACE`, `POD_NAMESPACE` or the
service-account token mount) and a writable `/tmp` (an emptyDir under a
read-only root filesystem) to render into.
