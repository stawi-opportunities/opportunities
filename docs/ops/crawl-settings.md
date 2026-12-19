# Crawl settings

Every crawl knob, where it lives today and whether an operator can change it from the admin UI. Production values come from `deployment.manifests-platform/domains/opportunities/{crawler,worker,frontier-worker,api,matching}/release.yaml`. A dash means the manifest does not set the variable, so the product default applies.

## How settings resolve

The registry of admin-editable knobs is `pkg/crawlsettings/definitions.go`. Each `Def` declares the key, the env var that sets it today, the default, bounds, the processes that read it (`Consumers`), when a change applies (`Apply`) and whether the change needs an explicit confirmation (`Confirm`).

A consuming process resolves each registered knob in this order (`pkg/crawlsettings/provider.go`):

1. The admin override: a row in the `crawl_settings` table on the crawl database (`pkg/crawlsettings/store.go`, migrated from `pkg/repository/migrate.go`).
2. The env var, if it parses and is within the Def's bounds.
3. The Def default.

An override is validated against the Def when it is written (`Service.Set`) and again when it is read. An invalid stored row is logged and skipped. If the database cannot be read, the process keeps its last snapshot, or runs on env and defaults if it never loaded one.

An env value that does not parse or is outside a Def's bounds stops the consumer at start-up (`Provider.EnvError`), like any other invalid env: it never runs silently on the default instead of the deployed value. Where the old config comment says "0 disables" (`CRAWL_RUN_STUCK_MAX_ATTEMPTS`, `INFERENCE_MAX_CONCURRENCY`, `EMBEDDING_MAX_CONCURRENCY`), the Def's minimum is 0, so that meaning is kept. Every value the production manifests set today is within bounds (checked 2026-11-30: `CRAWL_SLICE_MAX_SECONDS=600`, `RECIPE_BACKFILL_LIMIT=1`, `RECIPE_SAMPLE_COUNT=2`, `POSTGRES_CONCURRENCY=4`, `HOW_TO_APPLY_UNPEELED_MODE=publish`, and the rest).

Every consumer pod (crawler, worker, frontier-worker) writes the values it resolved, after every refresh, to `crawl_settings_effective`, one row per component and pod (`pkg/crawlsettings/effective.go`; rows of pods gone for a day are pruned). The api cannot see the workers' env, so `GET /admin/settings` shows each consumer's reported value next to the override, with the number of pods reporting and a disagreement flag when they run different values (a rollout in progress). Actions whose safety depends on the policy in force (the expiry preview and release) use the value every fresh worker pod agrees on; they are refused while no pod reported in the last 5 minutes or the pods disagree.

A reset keeps the row as a tombstone (`cleared`), so versions only go up: an editor holding a version from before a reset gets a conflict, not a silent overwrite.

Besides the three mode switches, a change that loosens a breaker or staleness rule beyond its default needs a confirmation too (`Def.ConfirmWhen`, 428 without `confirm=true`): expiry `min_age`, `max_age`, `interval` below the default; expiry `max_fraction`, `max_rows`, `min_rows`, `max_total` above it; reconcile `grace`, `missed_passes` below and `max_fraction`, `max_rows`, `min_rows` above; `crawl.host_interval` below the default; `inference.max_concurrency=0` (no limit). Expiry `missed_runs` below the default needs a confirmation too. Some limits no confirmation can pass: `max_fraction` at most 0.5, `min_rows` at most 50 and at most `max_rows` (reconcile and expiry; the workers also clamp `min_rows` to `max_rows`), reconcile `grace` at least 12h, expiry `min_age` at least 72h, expiry `max_age` 0 (rule off) or at least 168h. So the share cap holds for any source that would lose more than `min_rows` (at most 50) listings: a sweep can hide at most `min_rows - 1` listings of a small source regardless of share, and never more than `max_rows`.

A reset falls back to the consumer's env value, which the api cannot see, or the default. Resetting a safety knob (`Confirm` or `ConfirmWhen`) therefore always asks for a confirmation, and the 428 message names what the change does.

Restart knobs are reported with the value the process loaded at start-up (`Provider.FreezeStartup`), so "in force" means what runs, and the recipe test-run applies the crawler's actual pass threshold. Until a worker has read the store once (database unreachable at boot), its reconcile and expiry run in `dry_run`; reconcile and expiry policies are read from one snapshot.

- **Admin (live)**: the consumer reads the value on each use. The provider refreshes the overrides every 30s (`DefaultRefreshInterval`), so a change takes effect within 30s and needs no restart.
- **Admin (restart)**: the value sizes something built at start-up, such as a worker pool, a semaphore, the host limiter or the run lease. It is read when the process starts, so a change applies at the next pod restart or rollout. The crawler applies these in `apps/crawler/cmd/settings.go` (`applyRestartSettings`), the worker in `apps/worker/cmd/settings.go` and the frontier worker in `apps/frontier-worker/cmd/settings.go`.
- **Deploy-only**: env var only, changed through the release manifest. These are safety boundaries, credentials, network targets, or wiring that has to match another system.

Every `Set` and `Reset` writes an `admin_audit_log` row (`pkg/adminaudit/audit.go`) in the same transaction as the override, with the actor, the before and after values, and a reason. Writes use optimistic versioning (`ExpectedVersion`). The three `Confirm` switches (`how_to_apply.unpeeled_mode`, `reconcile.mode`, `expiry.mode`) are refused without `Confirmed=true`, because each can hide or expose listings in bulk.

Registered: 41 knobs, 23 live and 18 restart.

## 1. Env vars by process

### Crawler (`apps/crawler/config/config.go`)

| Env | Default | Consumer / effect | Prod | Status |
|---|---|---|---|---|
| `HOW_TO_APPLY_BACKFILL_LIMIT` | 25 | Rows peeled per backfill tick (`how_to_apply.backfill_limit`, 1..200) | - | Admin (live) |
| `HOW_TO_APPLY_BACKFILL_CONCURRENCY` | 2 | Rows a tick peels at once (`how_to_apply.backfill_concurrency`, 1..16) | - | Admin (live) |
| `HOW_TO_APPLY_BACKFILL_INTERVAL` | 1m | Pause between in-process backfill ticks; 0 pauses the loop without a restart (`how_to_apply.backfill_interval`, 0s..24h) | - | Admin (live) |
| `CRAWL_SLICE_MAX_PAGES` | 50 | Pages per crawl slice (`crawl.slice_max_pages`, 1..500) | - | Admin (live) |
| `CRAWL_WORLDWIDE_SHARE` | 10 | Percent of the jobs outside Africa kept from the sources that used to keep African jobs only (`crawl.worldwide_share`, 0..100; `pkg/opening`, crawl-framework.md "Every country, opened gradually"). Above the default needs a confirmation | - | Admin (live) |
| `CRAWL_OVERDUE_BATCH` | 25 | Sources per overdue catch-up sweep, both the HTTP route and the in-process loop (`crawl.overdue_batch`, 1..500) | - | Admin (live) |
| `RECIPE_BACKFILL_LIMIT` | 25 | Recipe-less sources queued for generation per tick (`recipe.backfill_limit`, 0..500) | 1 | Admin (live) |
| `CRAWL_SLICE_MAX_SECONDS` | 120 | Wall-clock budget of a slice; also raises the run lease floor (`crawl.slice_max_seconds`, 10..900) | 600 | Admin (restart) |
| `CRAWL_HOST_INTERVAL` | 1s | Minimum spacing between two requests to one host, shared by all sources (`crawl.host_interval`, 250ms..60s) | 1s | Admin (restart) |
| `CRAWL_RUN_WATCHDOG_BATCH` | 50 | Lapsed runs one watchdog sweep re-drives (`crawl.run_watchdog_batch`) | - | Admin (restart) |
| `CRAWL_RUN_STUCK_MAX_ATTEMPTS` | 5 | Re-drives before a run fails as stuck (`crawl.run_stuck_max_attempts`, 1..50; 0 is no longer accepted) | - | Admin (restart) |
| `INGEST_MAX_PENDING` | 100000 | Backpressure: crawls pause at this many pending ingest rows (`crawl.ingest_max_pending`; also frontier worker) | - | Admin (restart) |
| `INGEST_MAX_OLDEST_AGE` | 30m | Backpressure: crawls pause while the oldest pending row is older (`crawl.ingest_max_oldest_age`; also frontier worker) | - | Admin (restart) |
| `RECIPE_REGEN_REJECT_RATE` | 0.5 | Reject rate that queues a source for a new recipe (`recipe.regen_reject_rate`) | - | Admin (restart) |
| `RECIPE_REGEN_MIN_PAGES` | 20 | Pages crawled before the reject rate counts (`recipe.regen_min_pages`) | - | Admin (restart) |
| `RECIPE_PASS_THRESHOLD` | 0.8 | Share of sample pages a generated recipe must pass (`recipe.pass_threshold`). The recipe editor's test-run uses a separate hard-coded 0.8; see section 7 | - | Admin (restart) |
| `RECIPE_SAMPLE_COUNT` | 4 | Detail pages recipe generation validates against (`recipe.sample_count`, 1..20) | 2 | Admin (restart) |
| `INFERENCE_MAX_CONCURRENCY` | 2 | Simultaneous chat calls per process (`inference.max_concurrency`, 1..64; also frontier worker) | 2 | Admin (restart) |
| `CRAWL_RUN_LEASE_TTL_SEC` | 300 | Per-source run lease | 900 | Deploy-only: it must stay above the slice and below the `crawler-events` consumer `ack_wait` (1200s) set in `EVENTS_QUEUE_URL`. `EffectiveRunLeaseTTLSec` already raises it to slice + 60s, and the slice maximum of 900s keeps that floor at 960s, below the ack wait |
| `RECIPE_MAX_GEN_ATTEMPTS` | 3 | Generation attempts per recipe (`recipe.NewGenerator`) | - | Deploy-only: each attempt is several LLM calls. Candidate for a future restart setting |
| `RECIPE_MAX_REGEN_FAILURES` | - | Removed: it had no consumer. A failed regeneration flags the source for tuning after `RECIPE_MAX_GEN_ATTEMPTS`, as a first generation does | - | Removed |
| `HTTP_TIMEOUT_SEC` | 20 | Client-level timeout of the public fetch client (`httpx.NewPublicClient`) | - | Deploy-only: sized together with the slice budget and the per-host limiter. Candidate restart setting |
| `INFERENCE_TIMEOUT_SEC` | 120 | Timeout of one LLM call | 120 | Deploy-only: depends on the gateway and model behind `INFERENCE_BASE_URL` |
| `INFERENCE_PRIORITY` | 10 | vLLM scheduling priority of crawl chat calls | - | Deploy-only: only meaningful with matching vLLM configuration |
| `INFERENCE_PRIORITY_ENABLED` | false | Sends the priority to vLLM | - | Deploy-only: must match vLLM `--scheduling-policy=priority`, or requests fail |
| `INFERENCE_MAX_OUTPUT_TOKENS` | 8192 | `max_tokens` cap | - | Deploy-only: a property of the model |
| `INFERENCE_CONTEXT_TOKENS` | 0 | Model context length | 16384 | Deploy-only: a property of the model |
| `HOW_TO_APPLY_INLINE` | false | Synchronous peel for every accepted listing during crawl | - | Deploy-only: under crawl volume it floods the shared GPU and starves user-facing chat and matching (v8.1.7, #222) |
| `RECIPE_ENABLED` | true | Prefer active recipes over connectors | - | Deploy-only: switches the whole crawl path. Not an operational tuning knob |
| `USER_AGENT` | `opportunities-bot/2.0 (+https://stawicv.com)` | Identity on every crawl fetch | `opportunities-bot/2.0 (+https://${OPPORTUNITIES_HOST})` | Deploy-only: how site owners identify the bot (with a contact URL); robots.txt Crawl-delay groups match on it |
| `USAJOBS_API_KEY`, `USAJOBS_CONTACT_EMAIL` | empty | USAJOBS Search API key and the email registered with it (developer.usajobs.gov). Recipes name the key by reference (`{{secret:usajobs_api_key}}`); the client sends it to `https://data.usajobs.gov` only, with the email as User-Agent on those requests (USAJOBS requires it) | - (owner registers) | Deploy-only secret (cluster secret, never seeds or recipes). Unset: a USAJOBS source sends nothing and waits in `authorization_pending` |
| `SEEDS_DIR` | /seeds | Seed directory read by the setup Job | - | Deploy-only: a path in the image |
| `OPPORTUNITY_KINDS_DIR` | /etc/opportunity-kinds | Kinds registry mount | - | Deploy-only: a mount path |
| `INFERENCE_PROVIDER`, `INFERENCE_BASE_URL`, `INFERENCE_MODEL` | empty | Chat back-end for recipes and peel | custom, `http://ai-gateway.${ENV}-ai.svc.cluster.local`, stawi-chat | Deploy-only: network target and cost |
| `INFERENCE_API_KEY` | empty | Chat credential | - | Deploy-only: secret |
| `EMBEDDING_PROVIDER`, `EMBEDDING_BASE_URL`, `EMBEDDING_MODEL`, `EMBEDDING_DIMENSIONS`, `EMBEDDING_INPUT_TYPE` | empty / 0 | Embedding back-end | - | Deploy-only: network target and model; dimensions must match the `vector(1024)` column |
| `EMBEDDING_API_KEY` | empty | Embedding credential | - | Deploy-only: secret |
| `RERANK_BASE_URL`, `RERANK_MODEL`, `RERANK_DIALECT` | empty | Unused by the crawler; kept for parity | - | Deploy-only: network target |
| `RERANK_API_KEY` | empty | Unused by the crawler | - | Deploy-only: secret |
| `UNBLOCKER_PROXY_URL`, `UNBLOCKER_CA_CERT`, `UNBLOCKER_TIMEOUT_SEC` | empty / 60 | Proxy fallback for blocked fetches | - | Deploy-only: the URL carries credentials and points at a paid network target. PR #275 removes these |
| `SCRAPEDO_TOKEN`, `SCRAPEDO_RENDER`, `SCRAPEDO_SUPER`, `SCRAPEDO_GEOCODE` | empty / false | scrape.do unblocker | - | Deploy-only: secret and per-request cost. PR #275 removes these |
| `REDIRECT_SERVICE_URI`, `REDIRECT_PUBLIC_BASE_URL` | empty | Tracked apply links | - | Deploy-only: network targets |
| `PRODUCT_DATABASE_URL` | empty | Product database (how-to-apply backfill) | secret `db-credentials-matching` | Deploy-only: credentials |
| `TRUSTAGE_URL` | empty | Trustage endpoint | `http://service-trustage.${ENV}-operations.svc` | Deploy-only: Trustage wiring |
| `TRUSTAGE_WORKFLOWS_DIR`, `WORKFLOW_NAMESPACE` | /workflows, empty | Workflow sync | - | Deploy-only: Trustage wiring |
| `TRUSTAGE_WORKFLOW_AUTH` | service | How workflow steps authenticate | service | Deploy-only: Trustage wiring. `admin_token` would store a secret in Trustage |
| `CRAWL_BASE_URL` | derived | URL Trustage calls for per-source crawls | `http://opportunities-crawler.${ENV}-opportunities.svc` | Deploy-only: Trustage wiring |
| `SOURCE_SCHEDULES_ENABLED` | true | Per-source Trustage schedule sync | true | Deploy-only: Trustage wiring; switches the scheduling model |
| `ADMIN_SERVICE_CALLERS` | service_trustage | Service names allowed on admin routes | service_trustage | Deploy-only: authorization, and must match the Trustage token hook |
| `ADMIN_TOKEN` | empty | Shared admin secret | secret `opportunities-admin` | Deploy-only: secret |
| `INTERNAL_OVERDUE_INTERVAL` | 15m | In-process overdue sweep; 0 disables | 15m | Deploy-only: decides at start whether the loop is registered (`service.BackgroundLoops`) |
| `RETENTION_INTERVAL` | 1h | In-process retention sweep; 0 disables | - | Deploy-only: loop registration, as above |
| `ANALYTICS_BASE_URL`, `ANALYTICS_ORG`, `ANALYTICS_USERNAME` | empty / default | OpenObserve | - | Deploy-only: network target |
| `ANALYTICS_PASSWORD` | empty | OpenObserve credential | - | Deploy-only: secret |
| `CONTENT_ORIGIN`, `CLOUDFLARE_ZONE_ID` | CDN origin / empty | Cache purge | - | Deploy-only: network target |
| `CLOUDFLARE_API_TOKEN` | empty | Cache purge credential | - | Deploy-only: secret |
| Frame base (`DATABASE_URL`, `DATABASE_MAX_OPEN_CONNECTIONS`, `NATS_URL`, `EVENTS_QUEUE_*`, `OAUTH2_*`, `MIGRATION_PATH`, `SERVICE_NAME`, `OPENTELEMETRY_*`, `FRAME_DEBUG_ENDPOINTS`) | Frame | Datastore, queue, auth, telemetry | set | Deploy-only: credentials, network targets and platform wiring |

### Worker (`apps/worker/config/config.go`)

| Env | Default | Consumer / effect | Prod | Status |
|---|---|---|---|---|
| `HOW_TO_APPLY_UNPEELED_MODE` | hold | What an unpeeled listing's public description shows: hold, excerpt or publish (`how_to_apply.unpeeled_mode`, Confirm) | publish | Admin (live) |
| `RECONCILE_MODE` | enforce | enforce, dry_run or off (`reconcile.mode`, Confirm) | - (see note) | Admin (live) |
| `RECONCILE_GRACE` | 48h | Unseen-since margin (`reconcile.grace`, 0s..720h) | - | Admin (live) |
| `RECONCILE_MAX_FRACTION` | 0.3 | Breaker share (`reconcile.max_fraction`) | - | Admin (live) |
| `RECONCILE_MAX_ROWS` | 500 | Breaker rows (`reconcile.max_rows`) | - | Admin (live) |
| `RECONCILE_MIN_ROWS` | 5 | Breaker floor (`reconcile.min_rows`) | - | Admin (live) |
| `RECONCILE_MISSED_PASSES` | 2 | Consecutive complete passes that must miss a listing (`reconcile.missed_passes`) | - | Admin (live) |
| `RETENTION_EXPIRE_MODE` | enforce | enforce, dry_run or off (`expiry.mode`, Confirm) | - | Admin (live) |
| `RETENTION_EXPIRE_INTERVAL` | 1h | Pause between sweeps (`expiry.interval`, 1m..24h) | - | Admin (live) |
| `RETENTION_EXPIRE_MIN_AGE` | 168h | Minimum unseen age (`expiry.min_age`) | - | Admin (live) |
| `RETENTION_EXPIRE_MISSED_RUNS` | 2 | Completed untruncated crawls that must miss a listing (`expiry.missed_runs`) | - | Admin (live) |
| `RETENTION_EXPIRE_MAX_AGE` | 720h | Unseen age that expires a listing whatever its history, if its source is healthy or has been paused as long; 0 disables (`expiry.max_age`) | - | Admin (live) |
| `RETENTION_EXPIRE_MAX_FRACTION` | 0.3 | Breaker share (`expiry.max_fraction`) | - | Admin (live) |
| `RETENTION_EXPIRE_MAX_ROWS` | 500 | Breaker rows (`expiry.max_rows`) | - | Admin (live) |
| `RETENTION_EXPIRE_MIN_ROWS` | 5 | Breaker floor (`expiry.min_rows`) | - | Admin (live) |
| `RETENTION_EXPIRE_MAX_TOTAL` | 1000 | Listings one sweep may hide across all sources (`expiry.max_total`) | - | Admin (live) |
| `POSTGRES_BATCH_SIZE` | 100 | Ingest rows per claim (`worker.batch_size`) | - | Admin (restart) |
| `POSTGRES_CONCURRENCY` | 8 | Ingest rows processed at once; also bounds product DB connections (`worker.concurrency`) | 4 | Admin (restart) |
| `POSTGRES_MAX_ATTEMPTS` | 10 | Attempts before an ingest row is dead-lettered (`worker.max_attempts`) | - | Admin (restart) |
| `EMBEDDING_MAX_CONCURRENCY` | 4 | Simultaneous embedding calls (`worker.embedding_max_concurrency`, 1..64; 0 is no longer accepted) | - | Admin (restart) |
| `POSTGRES_POLL_INTERVAL` | 1s | Idle poll of the ingest queue | - | Deploy-only: not registered; rarely tuned |
| `POSTGRES_LEASE` | 2m | Ingest claim lease | - | Deploy-only: correctness coupling. `minFollowupDelay` (`pkg/jobqueue/catalog.go:78`) must exceed the ingest lease plus commit time |
| `PRODUCT_DATABASE_URL` | empty | Product database | secret | Deploy-only: credentials |
| `EMBEDDING_PROVIDER`, `EMBEDDING_BASE_URL`, `EMBEDDING_MODEL`, `EMBEDDING_DIMENSIONS`, `EMBEDDING_INPUT_TYPE` | empty / 1024 | Embedding back-end | custom, ai-gateway, stawi-embed, 1024 | Deploy-only: network target, model and cost; dimensions must match `vector(1024)` |
| `EMBEDDING_API_KEY` | empty | Credential | - | Deploy-only: secret |
| `WORKER_EMBED_QUEUE_URL`, `WORKER_EMBED_SUBSCRIBE_URL`, `MATCHING_FANOUT_QUEUE_URL`, `EMPLOYER_LISTING_QUEUE_URL` | empty | Queues | NATS URLs | Deploy-only: queue URLs |
| Frame base (`DATABASE_URL`, `NATS_URL`, `DATABASE_MAX_OPEN_CONNECTIONS`, ...) | Frame | Datastore and queue | set | Deploy-only |

Note on `RECONCILE_MODE`: the worker manifest leaves it unset, and its comment says the v8.1.8 default is `dry_run` (#221). On main the default is `enforce` (changed in #252, `fix(catalog): take closed listings down by default`). The image tag running in production decides which default applies. Set an explicit value, in the manifest or as an admin override, so the default does not change silently on the next upgrade.

### Frontier worker (`apps/frontier-worker/config/config.go`)

| Env | Default | Consumer / effect | Prod | Status |
|---|---|---|---|---|
| `DEQUEUE_BATCH` | 5 | URLs one tick claims (`frontier.dequeue_batch`) | 5 | Admin (restart) |
| `MAX_ATTEMPTS` | 5 | Fetch attempts per URL (`frontier.max_attempts`) | 5 | Admin (restart) |
| `IDLE_TICK_SECONDS` | 5 | Idle poll (`frontier.idle_tick_seconds`) | 5 | Admin (restart) |
| `INGEST_MAX_PENDING`, `INGEST_MAX_OLDEST_AGE` | 100000 / 30m | Backpressure (shared keys with the crawler) | - | Admin (restart) |
| `INFERENCE_MAX_CONCURRENCY` | 2 | Chat semaphore (shared key with the crawler) | 2 | Admin (restart) |
| `USER_AGENT` | `StawiBot/1.0 (+https://stawi.org)` | Fetch identity | `opportunities-bot/2.0 (+https://${OPPORTUNITIES_HOST})` | Deploy-only: the bot's identity. The code default differs from the crawler's; production sets both to the same value |
| `HTTP_TIMEOUT_SEC` | 20 | Per-URL fetch timeout | - | Deploy-only |
| `HOW_TO_APPLY_INLINE` | false | Inline peel | - | Deploy-only: GPU flooding, as for the crawler |
| `INFERENCE_PROVIDER`, `INFERENCE_BASE_URL`, `INFERENCE_MODEL`, `INFERENCE_MAX_OUTPUT_TOKENS`, `INFERENCE_CONTEXT_TOKENS`, `INFERENCE_TIMEOUT_SEC`, `INFERENCE_PRIORITY`, `INFERENCE_PRIORITY_ENABLED` | as crawler | Chat back-end | custom, ai-gateway, stawi-chat, -, 16384, 120, -, - | Deploy-only: network target, model and cost |
| `INFERENCE_API_KEY` | empty | Credential | - | Deploy-only: secret |
| `UNBLOCKER_*`, `SCRAPEDO_*` | as crawler | Unblocker | - | Deploy-only: credentials and cost; removed by #275 |
| `OPPORTUNITY_KINDS_DIR` | /etc/opportunity-kinds | Kinds registry | - | Deploy-only |
| Frame base | Frame | Datastore and queue | set | Deploy-only |

### API (`apps/api/cmd/main.go`, `apiConfig`): crawl-related only

| Env | Default | Consumer / effect | Prod | Status |
|---|---|---|---|---|
| `SOURCE_ADMIN_ENABLED` | false | Registers `/admin/sources/*`, the recipe editor routes and flag triage | false | Deploy-only: it gates a whole API surface and needs the crawl database. Production sets false, so the production api does not serve the source and recipe routes in sections 4 and 6 today |
| `HTTP_TIMEOUT_SEC` | 15 | Source verifier probes (reachability, dry runs) | - | Deploy-only |
| `USER_AGENT` | `opportunities-bot/2.0 (+https://stawicv.com)` | Verifier identity on probes and dry runs (the crawler's honest identity) | - | Deploy-only: the honest identity site owners see |
| `DATABASE_URL` | empty | Datastore | secret | Deploy-only: credentials |
| `CRAWL_DATABASE_URL` | empty | The admin surface's crawl database (sources, recipes, runs, settings, audit, catalog commands); `DATABASE_URL` is then the catalog. Empty: one database | unset | Deploy-only: credentials |
| `MATCHING_ADMIN_URL` | empty | In-cluster matching root for the re-fan/retire tool (operator JWT forwarded) | unset | Deploy-only: network target |
| `ADMIN_TENANT_ID` / `ADMIN_PARTITION_ID` | empty | The operator tenancy (the Stawi CV partition): only owners and admins issued for it pass the admin gate. Required when `SOURCE_ADMIN_ENABLED=true` (the api refuses to start without them) | unset | Deploy-only: the authorization boundary itself |
| `ADMIN_KETO_NAMESPACE` / `ADMIN_KETO_OBJECT` / `ADMIN_KETO_PERMISSION` | `service_opportunities` / unset / `crawl_operate` | The mandatory crawl-operator check: the profile must hold `crawl_operate` on `service_opportunities:<ADMIN_TENANT_ID>/<ADMIN_PARTITION_ID>`, which tenancy gives the partition's owners and admins. `ADMIN_KETO_OBJECT` is optional and, if set, must be that path (the api refuses to start otherwise). With the admin surface on, the api refuses to start without the namespace and permission or without a Keto authorizer | set | Deploy-only: the authorization policy itself |

Search, cache, Valkey, R2 and analytics settings in `apiConfig` are not crawl knobs and are left out.

### Matching (`apps/matching/config/config.go`): re-fan and retire only

| Env | Default | Consumer / effect | Prod | Status |
|---|---|---|---|---|
| `MATCHING_REFANOUT_MAX_BATCH` | 500 | Upper bound on one re-fan call's `limit` | - | Deploy-only: a safety ceiling on the admin operation itself. The operator chooses each call's `limit` below it; raising the ceiling from the same UI that runs the operation would defeat it |
| `MATCHING_REFANOUT_RATE_PER_SEC` | 50 | Publishes per second | - | Deploy-only: protects the fan-out consumer; same reasoning |
| `MATCHING_RETIRE_MAX_BATCH` | 50 | Listings evaluated per retire call | - | Deploy-only: same reasoning |
| `MATCHING_RETIRE_MAX_PER_CALL` | 1000 | Breaker on matches retired per call | - | Deploy-only: a breaker; same reasoning |
| `MATCHING_RETIRE_MAX_CALL_SECONDS` | 20 | Time budget of one retire call | - | Deploy-only: bounded by the proxy and HTTP timeouts |
| `MATCHING_REFANOUT_PUBLISH_URI` | empty | Queue re-fan publishes to | - | Deploy-only: queue URL |

These are not in the registry: `pkg/crawlsettings` consumers are the crawler, worker and frontier worker only.

## 2. Deploy-only, and why

| Area | Where | Why it is never admin-editable |
|---|---|---|
| robots.txt Crawl-delay | `CRAWL_HONOUR_CRAWL_DELAY` (default true; crawler and frontier-worker, `pkg/robots`) | robots.txt does not gate crawling (owner's decision, 2026-12-09); it is read only for its Crawl-delay, a politeness hint that spaces requests to the host. Turning it off would crawl faster than a site asks, so it is never added to the registry. Off only for tests against local fixtures |
| Opt-out list | `crawl_opt_outs` (`pkg/optout`), admin page Opt-outs, `/admin/opt-outs` | Not a setting: an owner-managed list of sites that asked us to stop. Every entry is audited and records who asked and when. See crawl-framework.md, "Opt-out requests" |
| SSRF guard | `pkg/connectors/httpx/publicclient.go` (`NewPublicClient`, `isPublicAddr`, `publicOnlyControl`) | A dialer that only connects to public addresses, checked after DNS resolution on the exact address dialled, so DNS rebinding and redirects to internal hosts are refused. It has no knob, and none should be added |
| Host blocklist | `pkg/sourceverify/blocklist.go` (`BlockedHosts`, `IsBlockedHost`, `IsBlockedURL`) | Stops the platform crawling its own domains and large social, search and developer hosts. Code-reviewed list |
| Crawl identity | `USER_AGENT` (crawler, frontier worker, api verifier) | The honest identity site owners see (with a contact URL); robots.txt Crawl-delay groups match on it |
| Secrets | `ADMIN_TOKEN`, `INFERENCE_API_KEY`, `EMBEDDING_API_KEY`, `RERANK_API_KEY`, `CLOUDFLARE_API_TOKEN`, `ANALYTICS_PASSWORD`, `SCRAPEDO_*`, `UNBLOCKER_*`, `CHECKOUT_INTERNAL_TOKEN`, `ADMIN_SHARED_SECRET`, every `*_TOKEN`, `*_PASSWORD` and `*_API_KEY` | Credentials stay in Kubernetes secrets. The settings table is readable by every crawl-plane process and is audited in plain JSON |
| Datastores and queues | `DATABASE_URL`, `PRODUCT_DATABASE_URL`, `NATS_URL`, `EVENTS_QUEUE_URL`, `WORKER_EMBED_*`, `MATCHING_FANOUT_QUEUE_URL`, `EMPLOYER_LISTING_QUEUE_URL`, `MATCHING_REFANOUT_PUBLISH_URI` | Network targets and credentials. Consumer `ack_wait` values in the queue URLs are also coupled to the run lease |
| Trustage wiring | `TRUSTAGE_*`, `WORKFLOW_NAMESPACE`, `CRAWL_BASE_URL`, `ADMIN_SERVICE_CALLERS`, `SOURCE_SCHEDULES_ENABLED` | Must match Trustage's deployment, token hook and workflow definitions |
| Inference and embedding back-ends | `INFERENCE_PROVIDER`, `INFERENCE_BASE_URL`, `INFERENCE_MODEL`, `INFERENCE_TIMEOUT_SEC`, `INFERENCE_MAX_OUTPUT_TOKENS`, `INFERENCE_CONTEXT_TOKENS`, `INFERENCE_PRIORITY*`, `EMBEDDING_*`, `RERANK_*` | Network targets, model choice and cost. Embedding dimensions are tied to the `vector(1024)` column |
| Loop registration | `INTERNAL_OVERDUE_INTERVAL`, `RETENTION_INTERVAL` | Read once to decide whether the loop exists in the process (`service.BackgroundLoops`) |
| Crawl-path switches | `RECIPE_ENABLED`, `HOW_TO_APPLY_INLINE` | `RECIPE_ENABLED` changes the extraction path for every source. `HOW_TO_APPLY_INLINE` floods the shared GPU |
| Correctness couplings | `CRAWL_RUN_LEASE_TTL_SEC`, `POSTGRES_LEASE` | Lease and ack-wait ordering; see the tables above |
| Paths and mounts | `SEEDS_DIR`, `OPPORTUNITY_KINDS_DIR`, `TRUSTAGE_WORKFLOWS_DIR`, `MIGRATION_PATH` | Image layout |
| Matching admin-op ceilings | `MATCHING_REFANOUT_*`, `MATCHING_RETIRE_*` | Ceilings of the operation the admin UI runs |

## 3. Pending pull requests

Neither PR is on main. Nothing below is registered.

### PR #267 destination enrichment (branch `feat/destination-enrichment`, worktree `opps-destination`)

The env vars are in `apps/crawler/config/config.go` on that branch. All of them are read once at start into `destination.RunnerConfig` and `destination.Policy` (`apps/crawler/cmd/main.go:797-816` on the branch), so today every one behaves like a restart value. Register them in `pkg/crawlsettings` when #267 merges. For the "live" ones, pass functions to the runner (the pattern `HowToApplyBackfillDeps.LimitFn`, `ConcurrencyFn` and `IntervalFn` already uses), and always register the loop so that interval 0 pauses it instead of needing a restart to re-enable it.

| Env | Default | Recommendation |
|---|---|---|
| `DESTINATION_ENRICH_INTERVAL` | 1m | Admin (live); 0 pauses. Bounds 0s..24h |
| `DESTINATION_ENRICH_BATCH` | 20 | Admin (live) |
| `DESTINATION_ENRICH_CONCURRENCY` | 4 | Admin (live), read per tick |
| `DESTINATION_BACKFILL_PER_TICK` | 20 | Admin (live) |
| `DESTINATION_REQUEUE_PER_TICK` | 100 | Admin (live) |
| `DESTINATION_RECHECK` | 72h | Admin (live) |
| `DESTINATION_LLM_MAX_PER_TICK` | 2 | Admin (live). GPU budget; 0 disables LLM extraction |
| `DESTINATION_REWRITE_APPLY_URL` | true | Admin (live) with `Confirm`: it changes public apply URLs in bulk |
| `DESTINATION_HTTP_TIMEOUT_SEC` | 15 | Admin (restart): the client is built at start |
| `DESTINATION_HOST_INTERVAL` | 0s (inherit `CRAWL_HOST_INTERVAL`) | Admin (restart): it sizes a limiter. Bounds 0s or at least 250ms, matching `crawl.host_interval`. robots.txt Crawl-delay can only lengthen it |
| `DESTINATION_MAX_HOPS` | 5 | Deploy-only: a safety bound on following redirects across arbitrary hosts |
| `DESTINATION_MAX_SHORTENERS` | 2 | Deploy-only: same reason |

### #275 crawler fetch (merged)

| Env | Default | Status |
|---|---|---|
| `CRAWL_HONOUR_CRAWL_DELAY` (was `CRAWL_RESPECT_ROBOTS` until 2026-12-09) | true | Deploy-only. Never registered and never editable. Off only for tests against local fixtures |
| `RETENTION_EXPIRE_CLOSED_GRACE` | 336h | Admin (live) as `expiry.closed_grace`: how long a source the opt-out list closed (without stopping it) waits before its listings are parked; confirm below the default, 0 disables. Parked closed sources are listed at `GET /admin/ops/expiry/closed` and released with `POST /admin/ops/expiry/closed/{source_id}/release` |

#275 also removed `UNBLOCKER_PROXY_URL`, `UNBLOCKER_CA_CERT`, `UNBLOCKER_TIMEOUT_SEC` and `SCRAPEDO_*` (the rows above describe the pre-#275 config).

## 4. Per-source fields (`pkg/domain/models.go`, `Source`)

Admin routes are in `apps/api/cmd/sources_admin.go`; the production api has `SOURCE_ADMIN_ENABLED=false` (section 1). `PUT /admin/sources/{id}` accepts only `updateSourceRequest`. Status changes go through the lifecycle endpoints.

| Field (column) | How it changes |
|---|---|
| `name`, `country`, `language`, `priority` | PUT |
| `crawl_interval_sec` | PUT, minimum 60. A change re-syncs the source's Trustage schedule. The scheduler floors it at 12h (`MinCrawlIntervalHours`, `apps/crawler/service/source_schedules.go:71`) and turns anything of 24h or more into one run a day (`source_schedules.go:91`), so values below 43200 behave as 12h |
| `kinds` | PUT; each kind is validated against the registry |
| `required_attributes_by_kind` | PUT |
| `auto_approve` | PUT |
| `extraction_prompt_extension` | PUT, at most 4096 bytes |
| `listing_path` | PUT. This is the definite listing page that recipe generation learns from |
| `frontier_enabled` | PUT. Moves the source to the URL-frontier path |
| `status` | `POST .../verify`, `approve` (verified to active, or a paused discovered source pending review to active), `reject` (needs a reason), `pause`, `resume`, `stop` (sets disabled and records `last_stopped_at` and `last_stopped_by`), `start` (disabled to active), `DELETE` (soft-disables; `?hard=true` deletes). The crawler admin API also has `/admin/sources/pause`, `/enable` and `/stop` |
| `approved_at`, `approved_by`, `rejection_reason`, `last_stopped_at`, `last_stopped_by` | Written by the lifecycle endpoints |
| `extraction_recipe` | The recipe editor (section 6) |
| Per-source rate limit | The recipe's `pagination.delay_ms`. It can only lengthen the global per-host spacing `CRAWL_HOST_INTERVAL` (`minInterval` in `pkg/recipe/politeness.go`) |
| Per-source page cap | The recipe's `pagination.max_pages`. Unset means `DefaultMaxPages` (200); it never exceeds `MaxPagesCeiling` (2000) (`pkg/recipe/executor.go:33-34`) |
| `type`, `base_url` | Not editable: they form the identity (unique index `idx_source_type_url`). To change one, create a new source and stop the old one |
| `config` | Not editable through the API |
| `health_score`, `consecutive_failures` | System: the page-completed handler. `DegradeAfterFailures` moves a source to degraded |
| `score`, `next_crawl_at`, `last_seen_at` | System: the scheduler and crawl results. `POST .../rescore` recomputes the score; `POST .../crawl` dispatches a crawl now |
| `min_interval_minutes`, `max_interval_minutes` | Column defaults (15 and 10080). No API writes them |
| `needs_tuning`, `needs_tuning_at` | System: recipe generation and regeneration |
| `last_verified_at`, `last_verify_status`, `verification_report` | System: the verifier |
| `quality_window_start`, `quality_window_days`, `quality_validated`, `quality_flagged` | System: the quality window. Trustage `quality-window-reset` resets it |

## 5. Seeds (`pkg/seeds/loader.go`, `seeds/**/*.json`)

The crawler's setup Job loads every `.json` file under `SEEDS_DIR`: `seeds/africa/*.json`, `seeds/mena/`, `apis.json`, `global.json`, `scholarships-daad.json` and `workday_sites.json`. Each entry is inserted only if no source with the same `(type, base_url)` exists (`repo.InsertIfAbsent`). Existing rows are never updated, so operator edits survive every reload. A stock recipe is attached only to a source that has never had one (no active recipe and no history). After the first load, change a source through the admin UI. Editing the seed file changes only fresh installs.

| Seed field | Source column | Notes |
|---|---|---|
| `source_type` | `type` | Must be a known engine type |
| `base_url` | `base_url` | Identity with `type` |
| `name` | `name` | |
| `country` | `country` | |
| `language` | `language` | Lower-cased; blank means `en` |
| `region` | none | Read but not stored |
| `crawl_interval_sec` | `crawl_interval_sec` | Values between 1 and 43199 are raised to 43200 (12h) |
| `priority` | `priority` | `low`, `normal`, `hot` or `high`, `urgent` |
| `status` | `status` | `active` (the default), `paused`, `pending` or `degraded`. A board that was excluded before 2026-12-09 is seeded `paused`, for review |
| `kinds` | `kinds` | Blank means `["job"]`; validated against the registry |
| `required_attributes_by_kind` | `required_attributes_by_kind` | Blank means `{}` |
| `recipe` | `extraction_recipe` (via the recipe repository) | Stock recipe under `definitions/stock-recipes/`, or matched by host |
| `listing_path` | `listing_path` | |

The loader also sets `health_score=1.0`, `config={}` and `next_crawl_at=now` on insert.

## 6. Recipe fields (`pkg/recipe/recipe.go`)

Recipes are edited through the recipe editor (`apps/api/cmd/recipes_admin.go`):

- `GET /admin/sources/{id}/recipe` returns the active recipe.
- `GET .../recipes` returns the version history.
- `PUT .../recipe` validates the recipe with `Recipe.Validate` and stores it as a new version.
- `POST .../recipe/test` runs the recipe against sample pages.
- `POST .../recipe/generate` asks for a generated recipe.
- `POST .../recipe/rollback` re-activates an earlier version.

| Field | Values | Meaning |
|---|---|---|
| `acquisition` | `api`, `structured_data`, `selectors` | How records are obtained |
| `kind.mode` (`fixed`, `path`) | `source_default`, `fixed`, `by_path` | How the opportunity kind is chosen |
| `list.mode` | `api`, `sitemap`, `structured_data`, `selector` | How detail URLs or records are listed |
| `list.endpoint`, `method`, `params`, `headers` | | The listing request. Headers are sent on list and detail fetches |
| `list.items_path`, `item_selector`, `link` | | Where items and links are found |
| `list.link_pattern` | substring | Harvests same-host anchors containing it; preferred over CSS cards for HTML boards |
| `list.tenants` | board tokens | One source covering a multi-tenant ATS; `{tenant}` in the endpoint; api mode only |
| `list.pagination.mode` | `none`, `page_param`, `cursor`, `next_link` | Pagination style, with `param`, `cursor` and `next` extractors |
| `list.pagination.max_pages` | 1..2000 | Per-source page cap per pass (unset means 200). Reaching it marks the crawl truncated |
| `list.pagination.first_page` | int, default 1 | 0 for 0-based APIs |
| `list.pagination.delay_ms` | ms | Per-source pacing; can only slow the host below `CRAWL_HOST_INTERVAL` |
| `detail.record_source` | `api`, `json_ld`, `next_data`, `microdata`, `html` | Where detail fields come from |
| `detail.*` fields | `title`, `description`, `issuing_entity`, `apply_url` (required for every kind), `location_text`, `anchor_country`, `remote`, `posted_at`, `deadline`, `amount_min`, `amount_max`, `currency`, `categories`, `company_logo_url`, `company_profile`, `attributes{}` | Each is a `FieldExtractor`: `from`, `json_path`, `microdata`, `selector`, `xpath`, `attr`, `meta`, `const`, `prefix`, `required` |
| `transform` (per field) | `trim`, `lower`, `collapse_ws`, `html_to_text`, `absolute_url`, `parse_money`, `parse_date` | Applied in order; unknown names fail validation |
| `version`, `generated_at`, `model`, `sample_urls`, `sample_hashes`, `pass_rate` | | Metadata, written by generation and versioning |

## 7. Hard-coded constants that act as knobs

| Constant | File:line | Value | Recommendation |
|---|---|---|---|
| `DefaultMaxPages` | `pkg/recipe/executor.go:33` | 200 | Keep. Per-source caps belong in the recipe's `max_pages` |
| `MaxPagesCeiling` | `pkg/recipe/executor.go:34` | 2000 | Keep. A safety ceiling on one pass; raising it is a reviewed code change |
| `sitemapBatch` | `pkg/recipe/executor.go:443` | 25 | Keep. Internal batching |
| `DefaultHostInterval` | `pkg/recipe/politeness.go:12` | 1s | Keep. Fallback only; `CRAWL_HOST_INTERVAL` is the setting |
| Recipe editor pass threshold | `apps/api/cmd/recipes_admin.go` (`passThresh`) | `recipe.pass_threshold` | Done: the test-run applies the crawler's value (its report, else the override, else 0.8), so test-runs and generation agree |
| `NeedsTuningTTL` | `apps/crawler/service/recipe_backfill_handler.go:22` | 7 days | Candidate for a live setting (recipe retry cooldown) |
| Recipe backfill source list cap | `apps/crawler/service/recipe_backfill_handler.go:58` | 1000 | Fix in code. Beyond 1000 active and degraded sources, the rest are never considered; page through the list instead of adding a setting |
| `OverdueSlack` | `apps/crawler/service/source_crawl_handler.go:133` | 1h | Keep. It must exceed the per-source cron jitter so the sweep never races a healthy tick |
| `MinCrawlIntervalHours` | `apps/crawler/service/source_schedules.go:71` | 12 | Keep, but unify. The same 12h floor is repeated at `apps/crawler/service/page_completed_handler.go:112` and `pkg/seeds/loader.go:192`, and the three must agree |
| `DegradeAfterFailures` | `apps/crawler/service/page_completed_handler.go:38` | 5 | Candidate for a live setting |
| `CrawlStallThreshold` | `apps/crawler/service/crawl_watchdog.go:28` | 3h | Candidate. The right threshold depends on fleet size |
| `outageEscalation` | `apps/crawler/service/how_to_apply_backfill.go:243` | 1h | Keep. Alerting behaviour |
| `backfillMaxBackoff` | `apps/crawler/service/how_to_apply_backfill.go:248` | 30m | Keep |
| `retentionFirstDelayMax` | `apps/crawler/service/retention_loop.go:18` | 10m | Keep. Replica de-synchronisation |
| `expiryFirstDelayMax` | `apps/worker/service/catalog_expiry.go:21` | 5m | Keep. Replica de-synchronisation |
| `backlogStaleAfter`, `backlogAlertEvery` | `apps/worker/service/catalog_commands.go:23,26` | 30m, 10m | Keep. Alerting |
| `DefaultMaxUnavailable` | `pkg/howtoapply/backfill.go:85` | 10 | Keep |
| `unavailableSkip` | `pkg/howtoapply/backfill.go:89` | 15 minutes | Keep |
| How-to-apply `DefaultMaxAttempts` | `pkg/howtoapply/backfill.go:93` | 5 | Candidate for a live setting. Given-up rows can already be retried from the admin UI |
| How-to-apply `failureCooldown` | `pkg/howtoapply/backfill.go:97` | 1 hour | Keep. It is a SQL interval literal; making it a setting needs a parameterised query |
| How-to-apply `leaseDuration` | `pkg/howtoapply/backfill.go:102` | 15m | Keep. Correctness: it must outlast a peel that waits for an inference slot |
| `MinPeelRunes` and the backfill `minRunes` default | `pkg/jobqueue/peel.go:83`, `pkg/howtoapply/backfill.go:152` | 80 | Keep. The ingest and backfill paths must agree, and the backlog partial index repeats the backlog clauses |
| `excerptRunes` | `pkg/jobqueue/peel.go:86` | 280 | Keep. Only applies in `excerpt` mode |
| `commandDeferDelay` | `pkg/jobqueue/catalog.go:73` | 30s | Keep |
| `minFollowupDelay` | `pkg/jobqueue/catalog.go:78` | 10m | Keep. Correctness: it must exceed the ingest lease plus commit time |
| `DefaultExpiryPolicy` | `pkg/jobqueue/expire.go:70` | 7d, 2 runs, 30d, 0.3, 500, 5, 1000 | Keep, as the fallback for zero fields. Keep it in step with the `expiry.*` Def defaults |
| `DefaultRetentionPolicy` | `pkg/repository/retention.go:30` | Processed queue 30d, terminal queue 90d, events 90d, crawl jobs and runs 90d, frontier 90d, done commands 30d; batch 5000, at most 200 batches | Keep. Data retention is a policy decision. Events cannot go below `minEventRetention` (`retention.go:50`, 90d), which mirrors the database guard `ingest_events_guard()` |
| `staleLeaseSeconds` (frontier) | `pkg/frontier/postgres.go:330` | 900 | Keep. Correctness: it must exceed the 6m per-URL deadline |
| Host-state defaults | `pkg/frontier/politeness.go:51,54` | 1-minute window, concurrency 1 | Keep |
| `leaseSliceMarginSec` | `apps/crawler/config/config.go:279` | 60 | Keep |
| `RetireRuleVersion` | `pkg/matching/retire.go:17` | `fit-2026-11` | Keep. It is a version tag, not a knob |

## 8. Operations in the admin UI

Every route below is on the api under `/admin/*` (the SPA calls `https://<api host>/opportunities/admin/*`; wired when
`SOURCE_ADMIN_ENABLED=true`). The gate (`apps/api/cmd/admin_gate.go`) admits only a token the api verified itself
(Frame's verified-token claims) that carries the owner or admin role and a profile, was issued for the operator tenancy
(`ADMIN_TENANT_ID` / `ADMIN_PARTITION_ID`, the Stawi CV partition), and whose profile holds the crawl-operator
permission in Keto: `service_opportunities:<tenant>/<partition>#crawl_operate` (Keto down: 503).

Access comes from being an owner or admin of the Stawi CV partition. Tenancy registers the `service_opportunities`
namespace and maps `crawl_operate` to the owner and admin roles (members, viewers and operators do not get it), so
giving someone crawl access means giving them the owner or admin role on the Stawi CV partition through the normal
tenancy access screens, and removing that role removes the access. There is no separate grant and no hand-written
Keto tuple. A token keeps the roles it was issued with, so a role change shows in the admin UI after the operator
signs in again; the Keto check follows the change on the next request.

Moderators review posts held for review and nothing else. The `moderator` role on the Stawi CV partition (given under
Users & settings) maps to `service_opportunities#moderation_manage`, which owners and admins also hold.
`requireModerator` admits a verified token with the moderator, owner or admin role, issued for the operator tenancy,
whose profile holds `moderation_manage` there in Keto. A moderator's `GET /admin/opportunities` lists the held posts
only (whatever the query); `GET /admin/opportunities/{slug}`, `DELETE` (reject) and `POST .../unhide` (release) work
on a held post only (refused with 403 otherwise, checked in the change's transaction). Every other route stays
owner/admin only. The alert contacts told of a hold are set in the `stawi_cv` wizard (OpportunitiesAdminService on the
api, `moderation_manage`); `POST_REVIEW_MODERATOR_CONTACT_IDS` is used only while there are none.

Every change is written to `admin_audit_log` with the operator, the time, the values before and after, and the
operator's reason: a top-level `"reason"` in the JSON body (or `?reason=` on DELETE; definitions take `?reason=` only,
their body is never touched). A change to the crawl database (sources, recipes, crawl runs, frontier, catalog commands,
settings) commits in one transaction with its audit row: no row, no change. A change applied elsewhere (catalog
listings, R2 definitions, matching re-fan) first writes an `intent` row and is refused if it cannot, then writes an
`outcome` row. The log is append-only: a trigger refuses UPDATE, DELETE and TRUNCATE, and the api's own crawl-database
role (`opportunities_api_crawl`) may only insert and read it; the migration role owns the table.

The api role's grants (`pkg/repository/api_role_grants.go`) are applied by every crawler setup run, after the
migrations, and only when the role exists. The setup owns the role's privileges exactly: in one transaction it revokes
everything the role holds on the crawl schema's tables, views, sequences and functions (those the setup role owns), the
schema's CREATE and the database's CREATE and TEMPORARY, then grants the list. A privilege granted by hand is gone after
the next setup run. A role the database operator creates after a setup run gets its grants at the next setup run, so
recovery is "re-run the setup Job". The integration test `TestAdminStoreCallsRunAsTheAPIRole` runs every admin store
call under `SET LOCAL ROLE opportunities_api_crawl` and probes every privilege kind on every listed table (granted:
usable; not granted: refused), so a store call that reaches a table without a grant fails CI.

| Operation | Route | Notes |
|---|---|---|
| Runtime settings | `GET /admin/settings`, `PUT /admin/settings/{key}` (`value`, `expected_version`, `confirm`, `reason`), `DELETE /admin/settings/{key}?expected_version=` | Values are validated against the Def's bounds. `Confirm` switches answer 428 without `confirm=true`. A stale `expected_version` answers 409. The setting and its audit row commit in one transaction |
| Source health | `GET /admin/sources/health?ids=` | The latest run's status and error code (`authorization_pending` and `opted_out` included), the 7-day runs, failures and yield, and active listings from the catalog |
| Dry-run verify | `POST /admin/sources/{id}/dry-run` (saved source), `POST /admin/sources/dry-run` (type and base URL, before create) | Up to 5 pages, server side (`pkg/sourcedryrun`). It refuses non-http(s), blocklisted, non-public (including NAT64, 6to4, Teredo, TEST-NETs, 240/4) and non-80/443 targets before contacting them, and every request and redirect hop is held to the same ports and checked against the opt-out list (a site that asked us to stop is never fetched; robots.txt is read for Crawl-delay only). Returns sample listings, field completeness and reject reasons |
| Crawl limits | `PUT /admin/sources/{id}/crawl-limits` (`delay_ms`, `max_pages`) | Writes a new recipe version, so it can be rolled back |
| Catalogue re-fan and retire | `POST /admin/ops/refanout?…` | Forwarded to matching `POST /_admin/matches/refanout` (`MATCHING_ADMIN_URL`) with the operator's own JWT. Run with `dry_run=true` first to see `would_retire`; applying needs `confirm=true` |
| How-to-apply backlog | `GET /admin/ops/how-to-apply`, `POST /admin/ops/how-to-apply/retry-given-up` | Pending, stale, legacy and given-up counts, and given-up rows by the reason their last peel failed (`given_up_by_reason`: `unavailable`, `all_segments_picked`, `unparseable_answer`, `model_error`, `empty_description`, `unknown` for rows given up before reasons were kept). The retry returns up to 1000 of the newest given-up rows to the backlog. The crawler setup Job also runs a one-time audited retry campaign (`HOW_TO_APPLY_RETRY_GIVEN_UP_*`; it needs `PRODUCT_DATABASE_URL` on the setup Job). The rate is controlled by the `how_to_apply.*` settings |
| Reconcile breaker | `GET /admin/ops/catalog-commands?status=dead&kind=reconcile_source`, `POST /admin/ops/catalog-commands/{id}/release` | A release calls `Store.ForceReconcile`, which re-queues the command with the breaker bypassed. The grace period and the missed-passes rule still apply |
| Expiry breaker | `GET /admin/ops/expiry/preview`, `POST /admin/ops/expiry/{source_id}/release` | The preview measures read-only, without the sweep locks (it never makes the worker skip a source), with the policy the worker reported it is running (refused, 409 `worker_policy_unknown`, without a report from the last 5 minutes). A release expires one source now with the breaker bypassed. The staleness rules still apply, `jobqueue.ReleaseCeiling` (10000) caps it, and expiry mode must be `enforce` |
| Opt-out list | `GET /admin/opt-outs`, `POST /admin/opt-outs` (`kind` domain, brand or url_prefix; `value`; `requested_at` YYYY-MM-DD; `reason`, required: who asked and how), `DELETE /admin/opt-outs/{id}?reason=` | Adding stops every source on the site in the same audited transaction; every crawl-plane fetch refuses the site within 30 s. Removing does not restart its sources |
| Audit log | `GET /admin/audit?resource_type=&resource_id=&actor=&action=&before=` | Newest first; `next_before` pages back |
