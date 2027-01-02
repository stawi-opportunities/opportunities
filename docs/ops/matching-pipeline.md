# Matching pipeline (production)

**Product model (2026-08):** **invoke-only** matching with a **quality floor**. Match rows are not monetized by count; paid plans differ by **daily invoke ceilings** and **digest cadence**.

## Paths

| Path | Trigger | Action | User notification |
|------|---------|--------|-------------------|
| **A FanOut** | Opportunity embed succeeds | Reverse-KNN → score → `candidate_matches` | `Send` when match alerts are on (`domain.MatchAlertsOn`) |
| **C Index-only** | Persona/CV embedding event | Upsert `candidate_match_indexes` only — **no auto gap-fill** | None |
| **MatchInvoke** (`user_refresh`) | `POST /me/matches/refresh` (“Find matches”) | Shared `MatchInvoke` KNN + score ≥ floor → upsert | In-app only (no every-match email) |
| **MatchInvoke** (`digest`) | Trustage paid match-digest cron | `MatchInvoke` then at most **one unseen** match with receipts | Always `Send` (`matches.digest`) when ≥1 eligible |
| **Preference / profile** | Preferences updated | May refresh vectors/index; matches wait for next invoke | — |
| **Weekly jobs digest** | Trustage free re-engagement | Market summary (not personalized MatchInvoke) | `weekly_jobs.digest` |
| **CV stale** | Trustage cron | Nudge for old CV | Always `Send` (`cv.stale_nudge`) |

### Defaults

| Path | Default | Notes |
|------|---------|--------|
| **Path A** | **OFF** (`MATCHING_FANOUT_ENABLED=false`) | Kill-switch may stay for emergency re-enable; not the product default |
| **Path C** | **Index-only** | Consumer still runs; does **not** write match rows on embed |
| **Match generation** | **User refresh + digest only** | Single entry point: `matching.MatchInvoke` |

### Matching persona (candidate side)

Every chat turn rebuilds a **Matching persona v1** document:

1. **Intent** — rolling conversation digest (user turns, not full transcript)
2. **Preferences** — structured fields (role, markets, salary, types)
3. **Qualifications** — CV / skills

Stored on `candidate_placement_profiles` (`summary_text`, `conversation_digest`).  
Embedded into `candidate_match_indexes` with `rerank_text` for stage-2 / invoke scoring.

**Dual-writer rule:** persona embeds (`source=persona`) own the index. Thin async CV-field embeds (`source=cv_fields`) cannot overwrite when `rerank_text` is set.

**Rule:** matching never sends email/SMS itself. Delivery uses the same
constructs as **service-profile**:

1. `connection.NewServiceClient` → `notificationv1connect.NotificationServiceClient`
2. Build `notificationv1.Notification` with `Template`, `Payload` (`structpb`),
   `Recipient` (`ContactLink` with `ProfileType` + `ProfileId`), `OutBound`,
   `AutoRelease`
3. `NotificationService.Send` and drain the stream (`pkg/notify.Send`)

Domain events on the matching bus remain for analytics/bridges only.

Default UX: **invoke on demand; digest on schedule**. Real-time every-match
send is on for subscribers until they turn it off in Settings → “Instant
match alerts” (`domain.MatchAlertsOn`: `match_alerts` and
`match_alerts_chosen_at`), and only applies if Path A (or another live
generator) is enabled.

## Scoring

All invoke paths use the same cosine term (`CosineFromPGDistance` / blend weights):

- Cosine 0.60, Skills 0.15, Geo 0.15, Salary 0.10, Stale −0.10  
- Floor: `MATCHING_MIN_SCORE` (default **0.70** / 70% display)  
- **No plan match-row caps** — feed shows all active matches above the floor  
- Legacy overflow / daily-weekly cap columns may exist in schema but are **not** product monetization

## MatchInvoke & invoke limits

| Reason | Source | Consumes daily invoke budget? | Notification |
|--------|--------|-------------------------------|--------------|
| `user_refresh` | `POST /me/matches/refresh` | Yes | No |
| `digest` | Admin / Trustage paid digest | No | Yes (at most one unseen) |
| `onboard_seed` (optional) | Post-index seed | Yes (or counts as free daily) | No |

| Tier | Default invokes / UTC day | Env |
|------|---------------------------|-----|
| Free (unpaid) | **1** | `MATCHING_INVOKE_LIMIT_FREE` |
| Starter | **30** | `MATCHING_INVOKE_LIMIT_STARTER` |
| Managed | **100** | `MATCHING_INVOKE_LIMIT_MANAGED` |

Exceeded user-facing invoke → `rate_limited` (no KNN). Digest invokes never
decrement the user budget.

Unpaid subscription still maps to free entitlements even if `plan_id` was set
at onboard. Paid period end without rebill demotes to free
(`FinalizeExpiredPaidAccess` in billing reconcile).

## Coverage recovery (automatic widening)

When a match run leaves an empty or thin shortlist (`< 3` matches),
`MatchInvoke` consults `pkg/matching/widen.go` and applies only the automatic
widenings that preserve the seeker's stated location/remote eligibility —
`remote` roles for an on-site-only seeker, and one-level seniority widenings
(`level_below` / `level_above`). The `nearby` and `onsite` widenings remain
opt-in offers from the empty state / `POST /me/matches/widen`: silently
showing roles in another country or on-site roles to a remote-only seeker
would override an eligibility choice and fail the precision/glaring eval
gates.

Automatic widen recovery still runs through `Fit`: the show floor, location,
language, occupation and eligibility gates reject occupations below the title
floor or other fields, and impossible seniority gaps stay blocked. Widened
rows keep `metadata.fit.why` and `metadata.fit.explanation` (P1-15
why-you-matched), record their applied kinds in `metadata.widened.kinds`, and
count against the same daily/weekly caps; they are ordinary matches for
not-for-me suppression, digests and alerts. An explicit `widen` invoke is
never widened again automatically. The eval (`tests/eval/matching`) reports
`empty_rate`, `widen_cases` and `widen_matches` next to precision/glaring, and
gates a deterministic feedback-derived fixture at <=30% empty without false
positives (`TestFeedbackFixture_WidenRecoversCoverageWithoutFalsePositives`).

## Digests

| Audience | Definition | Content |
|----------|------------|---------|
| Paid / trial | `candidates-matches-weekly-digest` | After `MatchInvoke(digest)`, email the **highest-scoring unseen** match (cap one); notification **receipts** suppress repeats |
| Free (and paused plans) | `candidates-weekly-jobs-digest` | Market / jobs summary (not personalized match rows) |

**Paid cadence** (`email_digest` on profile, Settings → Notifications):

| Value | Behavior (under `DIGEST_DEFAULT_CADENCE=auto`) |
|-------|--------------------------------------------------|
| `off` | No match digests |
| `twice_daily` | Local hours **[8,10)** and **[17,19)** (`DIGEST_TIMEZONE`) |
| `daily` | Every digest run that reaches the user |
| `weekly` | Only on `DIGEST_WEEKLY_WEEKDAY` in `DIGEST_TIMEZONE` |

`PUT /me/notifications` normalizes cadence via `matching.NormalizeDigestCadence`
(accepts `twice_daily`, `twice-daily`, `bidaily`, etc.). Weekly summary toggle
and email channel also gate delivery.

Trustage match-digest cron should fire **at least hourly** so twice_daily
windows work across timezones (see `definitions/trustage/README.md`).

## Match feedback

Seekers rate a match on the shortlist card or the listing page's fit panel:
**Good match** or **Not for me**, with an optional reason (wrong level, wrong
field, wrong location, pay, already applied, other + ≤140 chars). Endpoints:
[API reference](../api-reference.md#candidate-surface-appsmatching).

**Storage.** `candidate_match_feedback`, one row per (candidate, listing),
last vote wins (`matching.MatchFeedbackRecord`, `matching.FeedbackStore`).
The row keeps the match id and score the vote was cast on and the listing's
on-site country.

**Row-level security.** The table has `FORCE ROW LEVEL SECURITY` and one
policy per command (`apps/matching/migrations/0001/20261130_0035_match_feedback_rls.sql`):
a transaction sees and writes only the rows of the candidate bound with
`set_config('stawi.feedback_candidate', <id>, true)`; the service scope
(`stawi.feedback_scope = service`) reads every row (metrics, export, supply
gaps) and cannot insert, update or delete any; an unbound transaction sees nothing. Both settings are
transaction-local, so they are safe behind a transaction-mode pooler. The
policy binds only roles that are not superuser and not `BYPASSRLS`; every
query also filters by candidate itself. `TestFeedback_RLSIsolation` proves it
as a non-superuser role.

**Used at once.**

- `not_for_me` leaves the listing out of the matches feed (`GET
  /me/opportunities?filter=matches`, and the all feed unless saved or
  applied), the paid match digest, the free weekly jobs digest and every
  match alert (`alerts.Dispatcher` filters at delivery, so an alert queued
  for the free-tier delay before the vote leaves it out too). The legacy
  `GET /candidates/match` response is not filtered (the app does not use it).
  Undo (`DELETE`) or a later `good` vote brings it back.
- **Free tier: no paywall leak.** The free visible set is the top N matches
  by rank with rejected (and dismissed) ones included: a rejected match
  keeps its slot and is simply not shown, so a locked match never moves up
  into view, and undo restores exactly the same set. The locked "N more
  matches" count still counts rejected locked listings, so it never changes
  when one is rejected and gives no hint which listings are locked. When
  every visible match is rejected the shortlist reads as empty
  (`Store.HasShownMatch` with the visible window; paid seekers count their
  whole shortlist), and the empty state and its first-match promise work as
  before. Fan-out decides whether a new match keeps that promise over the
  same window (`Store.OnShortlist`): a paid seeker who rejected many
  higher-ranked matches still gets the promised email.
- **Location nudge (conservative).** `wrong_location` on on-site listings in
  one country, twice (different listings, within 180 days), adds that
  country to `candidate_profiles.match_avoid_countries` (at most 5). The
  seeker profile then blocks on-site listings only in avoided countries
  (`SeekerProfile.AvoidCountries`, `LocationFit`). Remote listings, listings
  in several or no resolvable countries, and countries the seeker states as
  home or acceptable are never affected. The list is recomputed from the
  votes on every change (serialised per seeker), so undo takes it back, and
  `match_avoid_until` records when its votes leave the window: after that
  the list is ignored until the next vote recomputes it. The seeker is told
  ("We'll show fewer on-site roles in Germany") only about countries the
  nudge actually applies to.
- **The nudge is visible and reversible.** The shortlist and the empty
  state show "Fewer on-site roles in Germany" with a Reset
  (`GET`/`DELETE /me/location-nudge`; the empty state also returns
  `avoid_countries`). A reset clears the list and stamps
  `match_avoid_reset_at`: only votes cast after it count again.
- **Every change re-matches.** When the effective list changes — a vote or
  an undo sets or clears a country, the seeker resets it, or the hourly
  `POST /_admin/matches/feedback/sweep` (`definitions/trustage/matches-feedback-sweep.json`)
  clears a lapsed one — the seeker is matched again (`Deps.RematchAfterNudge`,
  on the worker pool after a vote): untouched on-site matches in a newly
  avoided country are retired (marked `retired_by: location_nudge`), the
  nudge's earlier retirements come back (only through the nudge: the
  operator's `UnretireListings` leaves them alone; never one the fit-rule Retirer has
  retired since; recent ones only up to the weekly budget, the rest parked
  as overflow), and a gap-fill run
  (`location_nudge`, not counted against the refresh budget) finds listings
  the old list kept out. The change and the retire/restore are durable:
  every change stamps `candidate_profiles.match_avoid_dirty_at` in the same
  transaction; the apply runs under the per-seeker feedback lock and reads
  the list in its own transaction, and the mark it read is cleared only
  after the gap-fill has succeeded too, so the hourly sweep re-runs any
  profile still marked after 10 minutes. The sweep applies the reason-text
  retention first and runs every step even when one fails (502 so Trustage
  retries).
- **Every reader leaves "not for me" out:** the matches feed, `/api/me/matches`
  (`ListByCandidate`), the paid ATS report's matched jobs, the free
  shortlist (as above: the slot stays, the listing is not shown), both
  digests and every alert.
- **Fail behaviour, one rule:** when the vote lookup fails, nothing is sent
  now (fail closed), and `matching.feedback.lookup_failed{path}` (alerts,
  fanout, weekly_jobs_digest, matches_digest — the digest reads the votes on
  their own first, so only a vote-lookup failure is counted) counts it; an OpenObserve
  alert on it lives in the deploy repo. A rejected listing reaching the seeker breaks a promise
  they can see; a held-back notification loses nothing for good — a queued
  alert is retried with backoff, an immediate one is covered by the digest,
  a digest run is retried next fire, and fan-out reads the vote before it
  claims the first-match promise (only for a candidate who would get an
  alert at all). A first-match alert dropped because every listing in it
  was rejected gives the promise back. Other reasons change no
  preference (no reliable direction for level/field; pay data is sparse;
  already-applied means the match was right).

**Metrics.** OTel counters `matching.feedback.votes{vote,reason,source}`,
`matching.feedback.undos` and `matching.shortlist.items_served`: feedback
rate = votes / items served; not-for-me rate by reason = votes{vote=not_for_me,
reason} / votes. From the database, per window:

```
curl -H "X-Admin-Token: $ADMIN_SHARED_SECRET" "$MATCHING/_admin/matches/feedback/metrics?days=30"
```

returns votes, voters, `feedback_rate` (shortlist matches found in the window
that got a vote), `not_for_me_rate` and `not_for_me_by_reason`.

**Eval workflow.** Export anonymised cases and grade the matcher against them
next to the 41 CVs:

```
curl -H "X-Admin-Token: $ADMIN_SHARED_SECRET" -H "X-Export-Salt: $SALT" \
  "$MATCHING/_admin/matches/feedback/export?days=180" > ~/.cache/stawi-eval/feedback-cases.jsonl
make eval-matching EVAL_AI_BASE_URL=... EVAL_FEEDBACK_CASES=~/.cache/stawi-eval/feedback-cases.jsonl
```

Each line is one seeker: matcher features (titles, seniority band, years,
skills, industry, home/accepted/avoided countries, remote preference,
languages; scrubbed of emails, phone numbers and "at <employer>"), listing
ids and labels (`relevant` for good and for "already applied",
`not_relevant` otherwise). No name, contact, CV text or free-text reason
leaves the database; `case_id` is an HMAC of the candidate id under a random
salt (send the same `X-Export-Salt` header to keep ids stable between
exports; a `salt` query parameter is refused so it never lands in access
logs). A case is written only when at least 5 exported seekers share its
occupation and home country (small-group suppression, `matching.MinGroupSize`;
not a formal k-anonymity guarantee over every feature); the
`X-Export-Suppressed` header counts the rest. Keep the file out of the
repository. See `tests/eval/matching/README.md`.

**Supply gaps.** Seekers with an empty or thin shortlist, grouped by
occupation and country, worst first (no seeker named; groups under 5
seekers are never shown and `min_seekers` cannot go below 5):

```
curl -H "X-Admin-Token: $ADMIN_SHARED_SECRET" "$MATCHING/_admin/matches/supply-gaps?thin=3&min_seekers=5"
```

Sourcing reads it to decide which boards to add next.

## Deploy env

### Matching

| Env | Default | Purpose |
|-----|---------|---------|
| `NOTIFICATION_SERVICE_URI` | — | service-notification base URL |
| `NOTIFICATION_SERVICE_WORKLOAD_API_TARGET_PATH` | `/ns/notifications/sa/service-notification` | SPIFFE path (profile-style) |
| `MESSAGE_TEMPLATE_MATCHES_READY` | `template.opportunities.matches.ready` | Per-match alert template |
| `MESSAGE_TEMPLATE_MATCHES_DIGEST` | `template.opportunities.matches.digest` | Paid match digest |
| `MESSAGE_TEMPLATE_WEEKLY_JOBS_DIGEST` | `template.opportunities.weekly_jobs.digest` | Free jobs summary |
| `MESSAGE_TEMPLATE_CV_STALE_NUDGE` | `template.opportunities.cv.stale_nudge` | CV freshness |
| `MESSAGE_TEMPLATE_ATS_REPORT` | `template.opportunities.cv.ats_report` | Paid ATS report email |
| `MESSAGE_TEMPLATE_REMINDER_DUE` | `template.opportunities.reminder.due` | Candidate follow-up reminder |
| `MESSAGE_TEMPLATE_INTERVIEW_REMINDER` | `template.opportunities.interview.reminder` | Candidate interview reminder |
| `MESSAGE_TEMPLATE_JOB_CLOSED` | `template.opportunities.job.closed` | Tracked-job closure notice |
| `REMINDER_DELIVERY_*`, `REMINDER_QUIET_*`, `JOB_CLOSURE_SWEEP_*` | see `docs/ops/candidate-reminders.md` | Reminder outbox delivery and closure sweep knobs |

**Template registration:** catalog in `pkg/notify/catalog.go`. Setup/migrate Job
(`DO_SETUP=true` + `NOTIFICATION_SERVICE_URI`) runs
`notify.EnsureFromConfig` so missing templates are created via
`TemplateSave`. See `definitions/notification-templates/README.md`.
| `MATCHING_FANOUT_ENABLED` | **`false`** | Path A consumer (invoke-only product default) |
| `MATCHING_REFANOUT_MAX_BATCH` | `500` | Max listings per `/_admin/matches/refanout` call |
| `CANDIDATE_REEMBED_ENABLED` | **`false`** | Rebuild pre-Qwen seeker vectors ([migration](#embedding-format-migration-qwen-documents-and-queries)) |
| `CANDIDATE_REEMBED_BATCH` / `_INTERVAL` | `32` / `30s` | Seekers per Trustage pass / legacy loop interval (schedule controls cadence) |
| `MATCHING_REFANOUT_RATE_PER_SEC` | `50` | Re-fan publish rate limit |
| `MATCHING_REFANOUT_PUBLISH_URI` | fan-out queue URI | Queue URI re-fan publishes to |
| `OPPORTUNITY_FANOUT_QUEUE_URI` | mem://… | NATS workqueue for fan-out jobs |
| `OPPORTUNITY_FANOUT_QUEUE_NAME` | subject | Subject / register ref |
| `CANDIDATE_EMBEDDING_QUEUE_URI` | — | Path C index consumer |
| `MATCHING_CANDIDATE_CHANGE_ENABLED` | `true` | Path C consumer on/off (index-only when on) |
| `MATCHING_MIN_SCORE` | **`0.70`** | Quality floor for new index rows + invoke |
| `MATCHING_INVOKE_LIMIT_FREE` | **`1`** | Free daily `user_refresh` budget |
| `MATCHING_INVOKE_LIMIT_STARTER` | **`30`** | Starter daily invoke ceiling |
| `MATCHING_INVOKE_LIMIT_MANAGED` | **`100`** | Managed daily invoke ceiling |
| `DIGEST_DEFAULT_CADENCE` | `auto` | Request mode: `auto` / `twice_daily` / `daily` / `weekly` |
| `DIGEST_WEEKLY_WEEKDAY` | `monday` | Under auto, weekly users fire this weekday |
| `DIGEST_TIMEZONE` | `UTC` | Local zone for weekday + twice_daily windows |
| `DIGEST_TWICE_DAILY_MORNING_START` | `8` | twice_daily morning window start (local hour) |
| `DIGEST_TWICE_DAILY_MORNING_END` | `10` | morning end (exclusive) |
| `DIGEST_TWICE_DAILY_EVENING_START` | `17` | evening window start |
| `DIGEST_TWICE_DAILY_EVENING_END` | `19` | evening end (exclusive) |
| `PUBLIC_SITE_URL` | — | Links in notification payloads |
| `PLANS_URL` | production pricing URL | Free weekly-jobs digest CTA |

### Worker

| Env | Purpose |
|-----|---------|
| `WORKER_EMBED_QUEUE_URL` | Opportunity embed queue |
| `MATCHING_FANOUT_QUEUE_URL` | Publish `OpportunityFanOutV1` after embed (only useful if Path A is on) |
| `REEMBED_ENABLED` | Rebuild listing vectors older than the current format, **off by default** ([migration](#embedding-format-migration-qwen-documents-and-queries)) |
| `REEMBED_BATCH` / `REEMBED_INTERVAL` | Listings per tick (64, one request, max 128) / tick (15s) |

If `MATCHING_FANOUT_QUEUE_URL` is unset, embeds still work but Path A is not
fed. Path A is **off by default** — production invoke-only setups do not need
live fan-out. To re-enable Path A, set **both** worker `MATCHING_FANOUT_QUEUE_URL`
and matching `OPPORTUNITY_FANOUT_QUEUE_URI` to the same workqueue **and**
`MATCHING_FANOUT_ENABLED=true`.

Path A and Path C flags are **independent** (`MATCHING_FANOUT_ENABLED` vs
`MATCHING_CANDIDATE_CHANGE_ENABLED`). Path C index updates do not generate
matches.

## Re-fan the catalogue after a matching rule change

Since #255 an unchanged re-crawl of a listing skips the embed job and so its
fan-out (see "Re-crawl freshness" in `crawl-framework.md`). Changing the
matching rules (seeker fit rules in `pkg/matching/fit.go`, scoring) therefore
never reaches listings already in the catalogue. Re-fan them in bulk with
`POST /_admin/matches/refanout` on the matching service.

What it does: pages through live listings (status `active`, `hidden=false`,
embedding present, deadline not passed) in `canonical_id` order and publishes
the same `OpportunityFanOutV1` event the embed worker publishes, with
`replay=true`. The Path A consumer re-runs `FanOut` under the current rules.
Embeddings are not recomputed.

**A replay is refresh-only and budget-neutral**, by design:

- It only **raises** the score of matches that already exist and are still
  `new`. It never inserts new match rows, so it cannot consume the weekly cap,
  surface unalerted matches in the app or digest, or crowd out genuinely new
  jobs. Newly-fitting pairs appear through normal fan-out, refresh or digest.
- It never **retires** matches that no longer fit (the upsert is
  score-monotonic; dismissed/applied/viewed rows are untouched). Retiring
  stale matches after a tightening rule change is a separate, explicit pass:
  see "Retire matches that no longer fit" below.
- It writes no per-match events, so it does not count toward the daily cap
  (which counts `generated` events), and it sends no alert and no
  `candidate.matches.ready` event. Candidates are never notified.
- Re-running is idempotent; two operators running at once only double-publish
  the same events, which the consumer handles harmlessly.

Availability: the route is registered with the Path A consumer, so it
**returns 404 when `MATCHING_FANOUT_ENABLED=false`** (or the fan-out queue URI
is unset). Prod sets `MATCHING_FANOUT_ENABLED=true` (`release.yaml` in
deployment.manifests, `opportunities-matching`), so it is available there.
Auth: `X-Admin-Token` (the `opportunities-admin` secret, key `ADMIN_TOKEN`), an
admin JWT, or an allowed service caller.

Query parameters (all optional): `kind`, `posted_since`, `seen_since` (RFC3339
or `YYYY-MM-DD`; `seen_since` filters `last_seen_at`), `after_id` (cursor),
`limit`, `dry_run=true` (counts, publishes nothing). Publishes are limited to
`MATCHING_REFANOUT_RATE_PER_SEC` (default 50) and the batch is clamped to
`rate x 25 s` and `MATCHING_REFANOUT_MAX_BATCH` (default 500), so one call stays
under Frame's 30 s HTTP write timeout (50/s gives 500 per ~10 s call).

Response: `{"ok":true,"scanned":500,"published":500,"next_after_id":"<id>","done":false}`.
Pass `next_after_id` as `after_id` until `done` is true. If a publish fails the
call stops with HTTP 502 and `next_after_id` is the last listing actually
published; call again with it to resume. Cancelling (Ctrl-C) stops after the
current publish; the last cursor is the resume point.

```sh
kubectl -n prod-opportunities port-forward svc/opportunities-matching 8080:80 &
TOKEN=$(kubectl -n prod-opportunities get secret opportunities-admin -o jsonpath='{.data.ADMIN_TOKEN}' | base64 -d)
URL=http://localhost:8080/_admin/matches/refanout

# Optional: preview the first page.
curl -s -XPOST -H "X-Admin-Token: $TOKEN" "$URL?dry_run=true"

# Re-fan everything (add &kind=job or &seen_since=2026-11-01 to narrow).
after=""
while :; do
  r=$(curl -sf -XPOST -H "X-Admin-Token: $TOKEN" "$URL?after_id=$after") || { echo "failed after $after"; break; }
  echo "$r"
  [ "$(echo "$r" | jq -r .done)" = true ] && break
  after=$(echo "$r" | jq -r .next_after_id)
done
```

Between batches watch the `svc_opp_fanout` stream backlog (consumer
`matching-fanout`, `ack_wait=300s`, `max_ack_pending=4`) and the
`opportunity_fanout: path A complete` logs; pause the loop or lower
`MATCHING_REFANOUT_RATE_PER_SEC` if the backlog grows. If
`OPPORTUNITY_FANOUT_QUEUE_URI` is a subscription-only URI, set
`MATCHING_REFANOUT_PUBLISH_URI` to a publishable URI for the same queue
(default: the same value).

## Retire matches that no longer fit

After a tightening rule change a re-fan-out cannot remove matches the old rules
let through. `POST /_admin/matches/refanout?retire=true&kind=job` (same route, auth and
cursor as above; **`kind` is required**, since fit rules are calibrated per kind) hides them. Accuracy over volume: a candidate should see fewer,
right matches.

**What gets retired.** For each live listing in the page, every existing match
with `status='new'` whose candidate now **fails** the current fit rules: the
same `matching.Fit` path live fan-out uses (`seekerFitsForFanOut`: location,
language, seniority, occupation blocks, semantic floor, and fit score below
`max(candidate min_score, ShowFloor 0.70)`). Its status becomes **`retired`**.

**What is never touched:**

- anything but `status='new'`: `viewed`, `applying`, `applied`, `dismissed`,
  `overflow` (and already `retired`) rows are left alone;
- a `new` row with `viewed_at`, `applied_at` or `dismissed_at` set (the
  candidate opened or acted on it), re-checked in the `UPDATE` itself so a
  candidate acting mid-pass wins;
- candidates **without a usable seeker profile** (fit rules cannot run), and
  candidates with no embedded `candidate_match_indexes` row;
- listings whose facts cannot be read (counted as `skipped`);
- a below-floor *score* is acted on only when the title signal was actually
  computed, or there are genuinely no titles to compare (seeker or listing has
  none). With no title scorer configured, or the embedder down, only hard rule
  blocks retire, so a semantic-only score never retires anything.

It **never inserts** a match, publishes **no** fan-out event, sends no alert or
`candidate.matches.ready`, writes no match event and touches no daily/weekly
budget. It is synchronous (the response carries the counts), so it does not use
the fan-out queue.

**`retired` semantics.** Hidden from every candidate-facing read, exactly like
`dismissed`/`overflow`: the app `/me/matches` list (even `?status=retired`) and
detail/view/dismiss (404), the unified opportunity feed, the free shortlist (no
slot, not in the locked count), email digests (top and unseen), the ATS report,
and the weekly cap count (`CountNonOverflowThisWeek`), so a retired match does
not use up the candidate's weekly allowance. Replay and refresh never revive or overwrite it, so a retire pass is not
undone in the same sweep. **Live fan-out and gap-fill do revive it**: they write
a match only when it passes the current fit rules and floor and the candidate's
caps, so a candidate whose CV or preferences later changed sees the listing
again (status back to `new`; `metadata.retired` is kept and
`metadata.revived = {at, was_score}` added). An over-cap (`overflow`) write does not revive.
Status is a plain text column: no schema change.

**Audit.** `candidate_matches.metadata.retired` =
`{at, rule, reason, fit_score, score_before, floor, semantic, title_sim,
has_title, calibration{...}}`. `rule` is `matching.RetireRuleVersion`
(`fit-2026-11`; bump it when fit rules change); `reason` is the blocking rule
(`location`, `language`, `seniority`, `occupation`, `semantic`) or
`below_floor`. Find them:
`SELECT candidate_id, opportunity_id, metadata->'retired' FROM candidate_matches WHERE status='retired'`.

**Reverse it (rule rollback or a bad pass).** `POST ...refanout?unretire=true`
sets still-untouched `retired` rows (no viewed/applied/dismissed timestamp) of the
page's listings back to `new` (no alert), moves the record to
`metadata.unretired = {at, was, parked_overflow}` and drops `metadata.retired`.
The weekly budget is re-checked on restore, counted like the live cap
(non-overflow, non-retired rows of the last 7 days vs the candidate's
`weekly_cap`): best scores are restored first and the excess is parked as
`overflow` (`parked_overflow` in the response; `would_park_overflow` on a dry
run). Rows older than a week are outside that window and always restored. No
daily-cap check is needed (the daily cap counts `generated` events and a restore
writes none). Restored `new` matches are ordinary matches again: the next digest
may include them (they have no receipt) as it would any other unseen match. It
takes the same `kind`, `posted_since`, `seen_since`, `after_id`, `limit` scope
and `dry_run=true` (reports `would_unretire`). Like the retire pass it walks
*live* listings; retired matches on expired/closed listings stay retired (they
are invisible anyway). A plain re-run of the replay does **not** restore them.

**Safety.** `dry_run=true` returns `would_retire` and `per_listing` totals and
changes nothing. Always dry-run a page (or the whole catalogue) first. A
breaker caps retirements per call: `MATCHING_RETIRE_MAX_PER_CALL` (default
1000); when hit the response has `cap_hit:true`, `done:false` and the cursor
stays before the unfinished listing, so the next call resumes it (a dry run
honours the breaker too). Listings per call are limited by
`MATCHING_RETIRE_MAX_BATCH` (default 50; each loads seeker profiles and may
embed titles). `MATCHING_RETIRE_MAX_CALL_SECONDS` (default 20) is an in-process
time budget: the call stops between listings once it is spent, returns
`time_budget_hit:true`, `done:false` and the resume cursor (always at least one
listing per call). A dry run that exceeds the breaker inside one listing moves
the cursor past it and sets `truncated:true` (that listing's `would_retire` is a
lower bound). Response fields: `retire`, `scanned`, `evaluated`, `retired` /
`would_retire`, `skipped`, `cap_hit`, `truncated`, `time_budget_hit`, `per_listing`, `next_after_id`, `done`.

```sh
# Preview, then apply, walking the whole catalogue (retire only after the
# replay above so rules and scores are current).
after=""
while :; do
  r=$(curl -sf -XPOST -H "X-Admin-Token: $TOKEN" "$URL?retire=true&kind=job&dry_run=true&after_id=$after") || break
  echo "$r" | jq -c '{scanned,evaluated,would_retire,cap_hit,next_after_id,done}'
  [ "$(echo "$r" | jq -r .done)" = true ] && break
  after=$(echo "$r" | jq -r .next_after_id)
done
# Apply: same loop without dry_run=true. Undo: replace retire=true with unretire=true.
```

## Embedding format migration (Qwen documents and queries)

Listings are embedded without the old E5 `passage:` prefix
(`opportunities.embedding_version` = 2) and seekers with the Qwen query
instruction (`candidate_match_indexes.embedding_version` = 2). Older vectors
are rebuilt by two bounded loops, **off by default** so no pod running an
older release can write the old format over a rebuilt vector:

1. Roll out the release (matching first: its setup Job adds the columns, then
   the worker).
2. Once **every** worker and matching pod runs it, set `REEMBED_ENABLED=true`
   on the worker and `CANDIDATE_REEMBED_ENABLED=true` on matching.
   - Worker: `REEMBED_BATCH` listings (default 64, one embedding request) per
     `REEMBED_INTERVAL` (15s), leased per replica, about 25 minutes for 7k
     listings. An embedder outage (transport error, 401/403/404, 429, 5xx)
     pauses the loop without counting against listings; a listing whose
     input the embedder rejects (400/413/422) five times keeps its old vector
     (`embedding_attempts`).
   - Matching: `CANDIDATE_REEMBED_BATCH` seekers (32) per Trustage fire
     (`definitions/trustage/candidates-reembed-sweep.json`, every minute;
     `CANDIDATE_REEMBED_ENABLED` must be true and an embedder configured),
     leased per replica (`reembed_leased_until`), rebuilt from the current
     profile; `embedded_at` is not touched, so current matches stay current.
     `CANDIDATE_REEMBED_INTERVAL` is the legacy loop interval and no longer
     schedules work.
     Persona-owned vectors (`rerank_text` set) are queued to the placement
     re-embed outbox instead and rebuilt from the persona (marked `-2` while
     queued). Candidates without a seeker profile, or whose own input the
     embedder rejects (a rejected batch is retried one seeker at a time),
     are marked `-1` and rebuilt by their next refresh or CV upload.
3. When the worker logs `reembed: backfill drained`, or
   `SELECT count(*) FROM opportunities WHERE hidden = false AND status = 'active'
   AND embedding_version < 2 AND embedding_attempts < 5` returns 0, re-fan the
   catalogue and retire what no longer fits: the replay of
   [Re-fan the catalogue](#re-fan-the-catalogue-after-a-matching-rule-change),
   then `refanout?retire=true` as in
   [Retire matches](#retire-matches-that-no-longer-fit). Matches written while
   the catalogue mixed both formats are then rescored on the new vectors.

## Periodic matching sweeps (Trustage)

Matching registers no in-process ticker for these sweeps. Trustage calls the
admin endpoints on the schedules in `definitions/trustage/` (UTC); each call
runs one bounded synchronous pass, returns a JSON summary, and answers 502 on
pass failure so Trustage retries. Overlapping fires are safe through the
existing leases, conditional claims and unique dedupe keys.

| Definition | Endpoint | Cadence | Work per pass |
|---|---|---|---|
| `matches-alert-outbox-sweep.json` | `POST /_admin/matches/alerts/sweep` | every minute | Expire up to 100 closed pending recommendations, deliver up to 500 due `match_alert_outbox` rows (batches of 100, preserving lease/dedupe/retry/quiet-hour semantics) and delete settled rows older than 30 days |
| `candidates-placement-reembed-sweep.json` | `POST /_admin/candidates/placement-reembed/sweep` | every minute | Drain up to 50 queued `placement_reembed_outbox` rows with leased claims and delete settled rows older than 30 days |
| `candidates-reembed-sweep.json` | `POST /_admin/candidates/reembed/sweep` | every minute | Rebuild up to `CANDIDATE_REEMBED_BATCH` (max 128) stale seeker vectors; persona-owned vectors are queued to the placement re-embed outbox. Endpoint is registered only when `CANDIDATE_REEMBED_ENABLED=true` and an embedder/DB are configured |
| `candidates-cv-structure-reaper.json` | `POST /_admin/cv/structure/reap` | every five minutes | Fail up to 500 stale `cv_structure_jobs` (dead heartbeat or unclaimed past the 24h backstop) and purge up to 500 finished jobs and old upload attempts past retention |

The reminder-delivery and job-closure sweeps have their own definitions and
are documented in [candidate-reminders.md](candidate-reminders.md).

Remaining frame-managed loops in `apps/matching/cmd/main.go` (not moved by
this slice): the per-replica chat session-end loop (in-memory session store),
WhatsApp assistant session purge, email-insight mailbox polling, and the R2
definitions cache refresh. They are reported for the next P1-14 slice.

## Reliability notes

- Fan-out stream uses **workqueue** retention so brief matching restarts do not
  drop messages (unlike interest retention) — relevant only when Path A is on.
- Fan-out `ack_wait=300s`, `max_ack_pending=4` — bounds concurrent reverse-KNN.
- Publish failure after embed is non-fatal; user refresh / digest recover via
  `MatchInvoke`.
- Upsert is score-monotonic and terminal-safe (dismissed/applied preserved).
- Digest receipts prevent re-sending the same match IDs in later digests.
- Nil notification client degrades to logged skip (matching still boots).

## Candidate outcome metrics and auto-apply

- **Outcome metrics:** `application_outcome_events` (idempotent ledger) and
  `application_outcome_states` (per-application projection) record candidate
  and platform-confirmed outcomes; admin aggregate query at
  `GET /_admin/applications/outcomes/metrics`. See
  `docs/ops/outcome-metrics.md`.
- **Auto-apply foundations:** consent-first adapter pipeline in
  `pkg/applyengine`, candidate APIs under `/me/applications/auto-apply/*` and a
  minimal job-page preview/confirm hook. See `docs/ops/auto-apply.md`.
