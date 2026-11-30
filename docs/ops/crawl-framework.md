# Crawl framework — onboarding sources

Contract for adding coverage:

> **Onboarding a new source is a DATA change (recipe / seed / stock recipe), not a new Go package.**  
> Prefer free structured data (JSON API recipe, sitemap + JobPosting JSON-LD) before HTML recipes.

## Extract policy

**Structured only.** Incomplete records fail `pkg/crawlaccept` and are not stored.

| Prefer | Mechanism |
|--------|-----------|
| 1. Official JSON API | Engine type `api` + **recipe** (`acquisition: "api"`) or stock recipe |
| 2. Sitemap of job URLs | Engine type `sitemap` — detail pages should expose schema.org JobPosting |
| 3. JobPosting JSON-LD | Engine type `schema_org` |
| 4. Stable HTML listing + detail | Engine type `generic_html` + **recipe** |
| 5. Declarative feed/spec | R2 connector YAML under `definitions/connector/` |

LLM is for **recipe generation** (optional ops path), not for live job inventing.

## Politeness and honesty

The crawler takes no shortcuts round a site's signals:

- **Identity.** Every request sends only the crawler's own User-Agent
  (`USER_AGENT`, `opportunities-bot/2.0 (+https://stawicv.com)`). There is
  no browser emulation, no headless browser and no unblocker or proxy
  fallback. A site that blocks the honest bot is not crawled.
- **robots.txt.** Every crawler, frontier-worker and admin fetch checks the
  host's robots.txt first (`pkg/robots`: RFC 9309 groups, `*` and `$`,
  path plus query), cached per host for 24h (`CRAWL_RESPECT_ROBOTS`,
  default on). robots.txt itself is fetched paced on the host limiter.
- **Terms.** Boards whose terms forbid automated collection are refused at
  the HTTP client for every caller (`pkg/crawlpolicy`: Jobberman and
  BrighterMonday, every domain), and their seeds insert paused.
- **Pacing.** One request per host per `CRAWL_HOST_INTERVAL` (1s), raised
  per recipe with `delay_ms` (ReliefWeb 2s).
- **robots.txt exemptions.** None. A narrow exemption for ReliefWeb's API
  (`api.reliefweb.int`, only with the approved `appname=stawicv`) was
  approved by the owner on 2026-11-30 but is not implemented: the change
  was refused by the coding agent's permission check and waits on an
  explicit permission grant. Until then the ReliefWeb sources wait as
  `robots_disallowed`.

### Waiting and failing sources

| State (error code) | Cause | Effect |
|---|---|---|
| `authorization_pending` | API answers 401/403 (key or appname not approved) | no health decay or needs_tuning; rechecked every 6h |
| `robots_disallowed` | robots.txt closes the URLs | same as above |
| `terms_forbidden` | the board's terms forbid crawling | same as above |
| `robots_unreachable` | robots.txt answers 5xx/429 or does not answer | a failure: health decays, degrade after 5 |

Every crawl that is not a success (a wait or a failure) adds to the
source's `unproductive_runs`; a success resets it. The waiting state
(`waiting_state`, `waiting_since`) always describes the latest crawl: any
other outcome (failure, tuning, success) ends it, and entering a state from
any other starts its clock afresh. After 28 unproductive runs (about a week
at the 6h recheck) a waiting source is demoted to `degraded` so it shows in
health reporting.

`authorization_pending` is only a 401, or a 403 whose body names the
credential (ReliefWeb's "You are not using an approved appname", an invalid
API key); any other 403 (a WAF or block page) is an ordinary failure.

`last_seen_at` (the sitemap lastmod cutoff) only moves after a finished,
untruncated pass that saw listings (`pass_ended` on the page-completed
event), never mid-run, after a failure or after an empty pass.

**Takedown of closed sources.** An active or degraded source that robots.txt
or its terms have closed (`robots_disallowed`, `terms_forbidden`) for
`RETENTION_EXPIRE_CLOSED_GRACE` (default 14 days) has the listings last
seen before its wait began taken down by the worker's expiry sweep, up to
`RETENTION_EXPIRE_MAX_ROWS` of the oldest per sweep (no fraction breaker:
the whole board is expected to go). Paused and disabled sources are never
affected: the four terms-forbidden boards (Jobberman, BrighterMonday) are
paused so their listings stay until their deadlines, per the owner.

Within a sitemap, only robots.txt and the root sitemaps can close a host: a
leaf or sub-sitemap that robots.txt or terms close is skipped and the pass
is truncated. The sitemap connector names the leaf it is reading by URL, so
a pass resumes in the right leaf when the index changes (and is truncated
when that leaf has gone).

**Frontier.** A URL whose source is paused or stopped, or that robots.txt or
terms close, is deferred (back to pending later, no attempt spent), never
dropped.

**MaxAge and incremental sources.** A source whose latest completed pass was
incremental (sitemap lastmod cutoff) is exempt from the 30-day MaxAge rule:
its unchanged listings are not re-read, so their `last_seen_at` does not
move although they are still listed.

**robots.txt groups** match the crawler's product token
(`opportunities-bot`), not any substring of the User-Agent.

**Redirects and identity.** Every redirect hop is checked against the terms
deny list, and callers (recipes, connectors) cannot set `User-Agent` or
`Sec-*` headers: the client drops them and `Recipe.Validate` rejects them.

## Engines only (code)

| Engine type | Go role |
|-------------|---------|
| `api` | Requires recipe — executed by `pkg/recipe.Executor` |
| `schema_org` | JSON-LD JobPosting extract |
| `sitemap` | Sitemap walk + structured detail |
| `generic_html` | Requires recipe for list+detail |
| `workday` / `smartrecruiters_api` | ATS engines |

There are **no** site-specific packages. Public APIs ship as **stock recipes** under `definitions/stock-recipes/` and attach by seed `recipe` field, host match, or admin create.

## Recipes (generic engine + per-source data)

```text
per source  →  RECIPE JSON on the source row  (or stock recipe name)
                    │
                    ▼
              pkg/recipe Executor
              api | sitemap | html-listing
```

Field extraction vocabulary:  
`json_ld`, `next_data`, `microdata`, `selector`, `xpath`, `meta`, `record`, `const`, `page_url`, `tenant`  
plus transforms (`trim`, `absolute_url`, `parse_date`, …).

Multi-tenant ATS boards: **one** source with a tenant list in the recipe — do not mint one source per company board.

## Method selection

```text
1. Official JSON API?     → type api + recipe (or stock recipe)
2. Sitemap of jobs?       → type sitemap
3. Detail JSON-LD?        → type schema_org
4. Stable HTML only?      → type generic_html + recipe
5. None of the above?     → do not crawl until a recipe exists
```

Never invent apply URLs from the board homepage. Never emit title-empty URL stubs.

## Seeds

`seeds/**/*.json` load in the crawler setup Job (`bootstrap` step) into `sources`, insert-only: a seed whose `(source_type, base_url)` already exists (deleted rows included) changes nothing, so operator edits survive every release. `source_type` must be an engine (`api`, `schema_org`, `sitemap`, `generic_html`, `workday`, `smartrecruiters_api`). Optional `"recipe": "remoteok"` installs a stock recipe on a source that has never had a recipe. A seed error fails the setup Job.

**Editing a seed never changes an existing source.** That includes a seed that sets `"status": "paused"` to stop a hostile board: it only stops sources inserted from now on. To pause, retune (kinds, priority, interval, name) or delete a source that already exists, use the admin API (the sources endpoints in `apps/api/cmd/sources_admin.go`; crawler `/admin/*` calls take `ADMIN_TOKEN`), then change the seed too so a fresh environment matches. Seeds are the starting state of a new environment, not desired state.

### Setup steps

The crawler setup Job registers two Frame steps: `migrate` (GORM schema) and `bootstrap` (Trustage workflow sync, then seeds). Matching's `bootstrap` step is its catalog data fixture (`catalogfix`) and notification templates.

- Job args `["migrate"]` (legacy), `["setup"]` and an unset task list run every step.
- **Naming steps skips the others.** `setup migrate` or `FRAME_SETUP_TASKS=migrate` runs only the schema step: no seeds, no Trustage workflow sync, no catalog fixture. Use it only for a schema-only run, and run a full `setup` afterwards (or when a release changes seeds, workflows or the fixture).

### Re-crawl freshness (embed and fan-out)

A re-observed listing is re-embedded, and so re-fanned-out to matching, only when its embedding may be stale. The embed job carries a freshness key (`jobqueue.FreshnessKey`: the content hash plus kind, country, amount_max and posted_at to the day) and `SetEmbedding` stores it in `opportunities.embedded_content_hash` only after the vector is written. The next observation skips the embed only if that stored key equals its own and the embedding exists and the listing is live. A lost publish, a crash or an embed that exhausted its retries therefore never leaves a changed listing stale: the key still differs and the next crawl embeds it again. The lineage `content_hash` (`opportunity_sources`) is unrelated to this decision.

Because an unchanged listing is never re-fanned, a change to the matching rules does not reach existing listings by itself. Re-fan the catalogue on demand with `POST /_admin/matches/refanout` (runbook: [Re-fan the catalogue after a matching rule change](matching-pipeline.md#re-fan-the-catalogue-after-a-matching-rule-change)).

- Rows embedded before the column existed have no key and re-embed once on their next crawl.
- `embed-backfill -stale` re-embeds active rows whose embedding is missing, whose key is NULL, or whose key's content-hash part differs from the newest active lineage hash. Right after the column is introduced that is the whole corpus; use it for repair. Default `embed-backfill` still fills only NULL embeddings, `-force` re-embeds everything.
- The content hash alone covers externalID, title, company, location and description; the extra fields in the key are what make a change of kind, country, amount_max or posted_at (by day) re-embed and re-fan-out.
- The embedding model is not stored per row: switching `EMBEDDING_MODEL` needs `embed-backfill -force`.

## Admin

Create source → choose engine → optional stock recipe → verify/approve → test extract → crawl.  
Recipe tab: edit JSON, live dry-run, activate, history/rollback, queue AI generate.

## Trustage maintenance

| Workflow | Purpose |
|----------|---------|
| per-source crawl schedule | Dispatch crawl |
| source-crawl-overdue | Catch-up |
| crawl-runs-sweep | Resume/fail stuck runs |
| crawl-watchdog | Stall detection |
| sources-recipe-backfill | Queue recipe generation for HTML boards |

## Related

- [crawl-pipeline.md](./crawl-pipeline.md)
- [first-deploy-runbook.md](./first-deploy-runbook.md)
- [capacity-planning.md](./capacity-planning.md)
