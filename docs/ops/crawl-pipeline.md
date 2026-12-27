# Crawl pipeline

One durable processing boundary: **PostgreSQL**. Crawl never writes `opportunities` directly.

## Flow

```text
Trustage per-source schedule
  → POST /admin/sources/{id}/crawl  (backpressure admitter)
  → crawl.requests.v1
  → apps/crawler  (resumable crawl_runs slice)
       structured connector | recipe | schema.org
  → pkg/crawlaccept  (prepare → verify → normalize → pack)
  → job_ingest_queue
  → apps/worker  (claim, merge, ack)
  → opportunities + opportunity_sources
  → apps/api search / detail
```

Optional branch: source with `frontier_enabled` enqueues detail URLs; **apps/frontier-worker** fetches each URL and extracts schema.org JobPosting JSON-LD only (no AI stubs).

## What counts as a storable job

`pkg/crawlaccept` + `definitions/opportunity-kinds/job.yaml`:

| Field | Rule |
|-------|------|
| title | non-empty |
| description | ≥ 50 bytes, or ≥ 25 characters for a job (one-line informal ads) |
| issuing_entity | optional for jobs (informal ads often name no employer); required by the other kinds |
| apply_url | non-empty (never invent source base URL) |

Rejections are written to the append-only ingest events ledger; they do not enter the queue.

## Structured extract paths

| Path | Package / service |
|------|-------------------|
| JSON APIs | engine `api` + recipe (`pkg/recipe` / stock recipes) |
| ATS | engines `workday`, `smartrecruiters_api`, `oracle_orc` |
| Advert PDFs | engine `pdf_adverts` (`pkg/connectors/pdfadverts`, profiles as data) |
| Sitemap + JobPosting JSON-LD | `pkg/connectors/sitemapcrawler` |
| HTML JSON-LD | engine `schema_org` (`pkg/connectors/structured`) |
| HTML list+detail | engine `generic_html` + recipe |
| Recipes | `pkg/recipe` + `recipeconn` when an active recipe exists |
| Spec YAML | R2 `definitions/connector/*` |

There is **no** universal AI connector and **no** crawl-time LLM enrichment of URL stubs.

## Backpressure

- `INGEST_MAX_PENDING` — hard outstanding queue ceiling (advisory-locked)
- `INGEST_MAX_OLDEST_AGE` — stop admitting when the oldest unfinished item is too old
- Frontier dequeue respects the same limits

When admission closes, a crawl run **yields** after the current page; the run watchdog resumes later. Ingest keys are idempotent.

## Processing (worker)

Workers claim with `FOR UPDATE SKIP LOCKED` and a bounded lease. One transaction:

1. Resolve `opportunity_identities.hard_key`; a posting never seen before
   joins the live canonical owning its cross-source dedupe key
   (`opportunity_dedupe_keys`: kind, employer, title, city or place,
   country) unless that canonical already has a listing from the same
   source (a second opening there). Countries are stored as ISO-3166
   alpha-2 codes: the extractor's country, a country the location text
   names, the source's country, then (only when nothing else says) a single
   city or state guess; ambiguous places ("Cambridge, MA", "Georgia") stay
   unset. Listings with a placeholder employer ("Confidential", "Our
   client"), a vague place ("Multiple locations", "Africa", "Work from
   home") or remote with no country get no dedupe key and never merge.
   A board that joins a canonical never rewrites its title, apply link or
   country; the creating board's values stand.

   **Not retroactive.** Duplicates that already exist are not merged, and a
   canonical created before dedupe keys existed only registers its key the
   next time one of its boards sights it (until then a second board's
   listing becomes a separate canonical). The setup Job's catalog fixture
   normalises stored countries (names and invalid codes to ISO-2, clearing
   what resolves to nothing) but does not merge listings. A posting whose
   title or place changes retires the key it registered; keys written before
   `hard_key` was recorded are adopted on the next sighting.
2. Upsert `opportunities`
3. Upsert `opportunity_sources` lineage
4. Refresh visibility (`hidden` if no active lineage)
5. Ack queue row + append event

Failures use bounded exponential retry, then `dead`.

## How-to-apply peel

Application instructions are paywalled: they belong in `opportunities.how_to_apply`, not the public description. A model call ("peel") separates them. Crawl does not peel inline (`HOW_TO_APPLY_INLINE=false`, crawler and frontier-worker); the crawler's backfill peels stored rows at a bounded rate.

**How a peel works.** The description is cut into segments (paragraphs, list items, headings, lines) without changing a byte. The model is shown their plain text, numbered, and answers only with the numbers of the segments that are application instructions (`{"how_to_apply":[4,5]}`, `max_tokens` 256). Those segments, verbatim, become `how_to_apply`; the rest, verbatim, stay public, with HTML re-balanced and emptied blocks removed. The model never rewrites the text, so it cannot invent or drop details. Text with no sign of instructions (no apply wording in the languages the boards use, no e-mail address, no link) is marked `none` without a model call. The old prompt had the model write the whole description back as JSON: about 2,000 output tokens a row, which held the peel near 6 rows/min on the in-cluster model.

**What an unpeeled listing shows** — `HOW_TO_APPLY_UNPEELED_MODE` on the worker:

| Mode | Public description until peeled | Exposure |
|------|---------------------------------|----------|
| `hold` (code default) | a short placeholder; the raw text waits in the private `description_raw` | none |
| `excerpt` | the opening ~280 characters as plain text | instructions near the top can leak |
| `publish` | the raw text | instructions are public until peeled |

Current decision: deploy with `publish`, and switch to `hold` once the backlog is near zero: `GET /admin/how-to-apply/backlog` on the crawler admin port (`{pending, stale, legacy, total}`), the `howtoapply.backlog.rows` gauge, or `backlog_total` in the tick log. The legacy backlog is the reason. In `hold`, every older row that was never peeled switches to the placeholder on its next recrawl. In `publish` new listings join the legacy backlog, so it never reaches exactly zero; switch when `legacy` stays below what one tick drains (the limit), so the placeholder is up for a minute at most.

**Edits.** A peeled row keeps its peeled description. A peel records a fingerprint of the text it read (`attributes.how_to_apply_peel_src`). When the same source sends a new content hash, the row is re-peeled only if the text differs from that fingerprint: a hash moved by the title, location or dates leaves the peel as it is. A real edit goes to `description_raw`, the row is marked `stale`, and the backfill re-peels stale rows first (in `publish` mode the edit is shown at once). Rows peeled before fingerprints existed are re-peeled once on their next hash change. A row whose peel fails 5 times on its content (an unusable or empty answer, a 400) is marked `failed` and leaves the backlog. Failures that are not about the row cost it nothing. These are the endpoint being down, 429/5xx after retries, 401/403/404/408, a timeout or a slot wait, and they are counted as `unavailable`.
- A row that comes back unavailable is set aside for 15 minutes so other rows get their turn.
- Two different unavailable rows in one tick, or one auth/config error, make the tick an **outage**. The tick stops, and the in-process loop backs off: the wait doubles from the interval, up to 30 minutes, until the endpoint answers.
- A row that is unavailable on 10 ticks in a row that were not outages counts as one content failure. This covers a prompt that can never be served.

**Alerts.**
- `howtoapply.peel.unavailable{reason}` counts unavailable peels by reason: `transport`, `rate_or_5xx`, `auth_or_config` or `cancelled`. Page on any increase of `reason="auth_or_config"`. It means a bad `INFERENCE_API_KEY` or model, or a gateway route; waiting will not fix it. Each one is also logged at Error with its HTTP status.
- The loop logs `inference unavailable for over an hour` at Error once an outage lasts more than an hour. Alert on that log line too.

**Rate.** The crawler runs the backfill in-process every `HOW_TO_APPLY_BACKFILL_INTERVAL` (default `1m`, `0` disables it). A tick whose verdicts (`peeled` and `none`) and failures fill the limit starts the next one at once, so a backlog drains back to back. Each tick logs `took` and `rows_per_min`. A row too short to peel (under 80 characters after trimming whitespace, measured the same way in SQL and Go) is published and marked `none`; it costs no model call and does not count toward an immediate re-run. The Trustage tick (`definitions/trustage/how-to-apply-backfill.json`, every 15 min) also runs; it passes no limit, so the env governs.
- `HOW_TO_APPLY_BACKFILL_LIMIT` (default 50) sets the rows per tick.
- `HOW_TO_APPLY_BACKFILL_CONCURRENCY` (default 1; prod sets 3) sets the rows in flight per tick, one below the inference cap so recipe generation keeps a slot.
- `INFERENCE_MAX_CONCURRENCY` (crawler default 2, kept low since #260 shares the GPU with user-facing matching; prod sets 4) caps the model calls per process. The in-cluster vLLM runs 8 sequences at once (`--max-num-seqs=8`), shared with the other services.

Rows are claimed with a 15-minute lease, renewed every 5 minutes while the peel runs (including while it waits for an inference slot), so the loop, the Trustage tick and replicas never peel the same row. Each replica is capped separately, so N crawler replicas can hold N × `INFERENCE_MAX_CONCURRENCY` model calls. Lower the concurrency if user-facing chat or matching slows down.

**Rollout order.** Deploy and run the matching setup Job first. Its AutoMigrate adds `description_raw` and the backlog index from the opportunities model. Then deploy the crawler, which runs the backfill. Deploy the worker, which starts holding listings, last. If the worker has to go first, pause the backfill (the Trustage schedule and `HOW_TO_APPLY_BACKFILL_INTERVAL=0`) until the crawler is updated. An older backfill does not know `description_raw`. The placeholder is too short for it to select, and the new code treats any row that still has raw text as unpeeled.

## Taking closed listings down

Two worker paths hide a listing whose source stopped showing it. Both deactivate the source's lineage, so a later observation brings the listing back, and an opportunity is hidden only when it has no active source left. A listing hidden for another reason (moderation) keeps that reason.

**Full-crawl reconciliation** (`reconcile_source` catalog commands). When a crawl is vouched for as a complete pass of the board (pagination ended naturally, nothing skipped), the crawler records a reconcile request. The worker deactivates lineage missed by `RECONCILE_MISSED_PASSES` (2) consecutive complete passes and unseen for `RECONCILE_GRACE` (48h). `RECONCILE_MODE` is `enforce` by default (`dry_run` records the would-deactivate counts in `catalog_commands.last_error`, `off` supersedes). Dry-run commands already processed are not replayed when enforcing starts; each new command measures the catalog as it is then. An unpaginated listing, HTML or API, is never a complete pass: feed APIs answer with the newest N postings (Jobicy's `count=50`), so a listing missing from the response may still be live. Frontier sources never reconcile.

**Retention expiry** (worker loop `catalog-expiry`, every `RETENTION_EXPIRE_INTERVAL`, 1h). Most boards never give a complete pass, so this sweep is the takedown for them. A listing is expired when it is unseen for `RETENTION_EXPIRE_MIN_AGE` (7 days) and the source's last `RETENTION_EXPIRE_MISSED_RUNS` (2) completed, untruncated crawl runs (`crawl_runs.truncated` empty: the run saw the whole board; a page-capped, unpaginated or newest-N run does not count) that observed listings all started after it was last seen, or when it is unseen for `RETENTION_EXPIRE_MAX_AGE` (30 days; 0 disables) whatever the crawl history, but only for a healthy source (active, not flagged for tuning, no consecutive crawl failures; a blocked or degraded source is not aged out) or for a source that has stayed paused as long (no crawl run in that time: nobody checks its listings any more). Such a source drains like a retired one: the oldest `RETENTION_EXPIRE_MAX_ROWS` listings per sweep, past the breaker's share limit. Only the max-age rule applies to frontier sources (known URLs are not re-fetched) and to sources with no crawl history. A source that is blocked (its runs observe nothing) or not being crawled expires nothing under the first rule. `RETENTION_EXPIRE_MODE`: `enforce` (default), `dry_run`, `off`.

**Blast-radius breaker.** Both paths refuse to hide more than `*_MAX_ROWS` (500) of a source's listings, or at least `*_MIN_ROWS` (5) and over `*_MAX_FRACTION` (30%) of them, at once. A parked reconcile is recorded dead and alerted on; re-queue it with ForceReconcile after checking the crawl. A parked expiry logs `catalog expiry: sweep parked` at ERROR and is retried next sweep; to let a reviewed sweep through, raise `RETENTION_EXPIRE_MAX_*` for one interval. A global per-sweep cap, `RETENTION_EXPIRE_MAX_TOTAL` (1000), stops a sweep (ERROR log) before it hides more across all sources; the rest waits for the next sweep.

**Moderator hides survive crawls.** A listing hidden with any `hidden_reason` other than the catalogue's own (`smoke-test source`, `not observed in latest full crawl`, `not seen on its source for too long`, `source stopped...`) stays hidden when the source re-observes it; lineage-derived hides are undone by a fresh observation.

## Storage

`job_ingest_events` is a plain append-only PostgreSQL table (no automatic retention or compression; revisit with pg_partman if volume warrants). Mutable queue and serving tables are ordinary PostgreSQL.

Raw HTTP bodies are parsed in memory and discarded. Only queue payloads, canonical rows, lineage, and operational events persist.
